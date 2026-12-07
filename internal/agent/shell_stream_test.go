// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package agent_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/agent"
	"github.com/gvart/hearth/internal/hub"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// noAudit is an audit log that keeps nothing.
type noAudit struct{}

func (noAudit) Append(context.Context, store.AuditEntry) (int64, error) { return 1, nil }

// shellGrant is ctx with policy's grant of device.shell.
func shellGrant(ctx context.Context, t *testing.T) context.Context {
	t.Helper()
	var granted context.Context
	// device.shell from the web always takes the admin password again.
	reauthed := policy.WithReauth(ctx, func(context.Context) error { return nil })
	err := policy.New(noAudit{}).Do(reauthed, policy.Request{
		ActorKind: policy.ActorWeb, ActorID: "test", Action: policy.DeviceShell, Target: "device",
	}, func(c context.Context) error {
		granted = c //nolint:fatcontext // the grant is what the test needs
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return granted
}

// TestShellDiesWithStream loses the hub with a job running: what the hub
// tears down, or a network that fails, takes the shell's whole session along.
func TestShellDiesWithStream(t *testing.T) {
	h := startRestartableHub(t, time.Second)
	id, dataDir := h.join(t)
	startAgentWith(t, agent.Config{DataDir: dataDir, Ceiling: agent.Ceiling{Shell: true}})
	granted := shellGrant(t.Context(), t)
	var sh *hub.Shell
	var err error
	waitFor(t, 5*time.Second, "agent connected", func() bool {
		sh, err = h.agents.OpenShell(granted, id, 24, 80)
		return !errors.Is(err, hub.ErrAgentNotConnected)
	})
	if err != nil {
		t.Fatalf("OpenShell = %v", err)
	}
	// Quoted: an interactive shell would take the ! for a history expansion.
	if err := sh.Write([]byte("sh -c 'sleep 300 & echo pids-$$-$!-end; wait'\n")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	re := regexp.MustCompile(`pids-(\d+)-(\d+)-end`)
	var out []byte
	for !re.Match(out) {
		b, err := sh.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v (output %q)", err, out)
		}
		out = append(out, b...)
	}
	m := re.FindSubmatch(out)
	h.stop()
	for _, b := range m[1:] {
		pid, err := strconv.Atoi(string(b))
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, 10*time.Second, "process gone after the stream was lost", func() bool {
			return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
		})
	}
}

// TestShellOverStream opens a shell on a real agent through the hub: only
// on an agent started with --allow-shell.
func TestShellOverStream(t *testing.T) {
	h := startRestartableHub(t, time.Second)
	id, dataDir := h.join(t)
	startAgentWith(t, agent.Config{DataDir: dataDir, Ceiling: agent.Ceiling{Shell: true}})
	granted := shellGrant(t.Context(), t)
	var sh *hub.Shell
	var err error
	waitFor(t, 5*time.Second, "agent connected", func() bool {
		sh, err = h.agents.OpenShell(granted, id, 24, 80)
		return !errors.Is(err, hub.ErrAgentNotConnected)
	})
	if err != nil {
		t.Fatalf("OpenShell = %v", err)
	}
	if err := sh.Write([]byte("echo over-$((40+2))\n")); err != nil {
		t.Fatal(err)
	}
	var out []byte
	for !bytes.Contains(out, []byte("over-42")) {
		b, err := sh.Read(t.Context())
		if err != nil {
			t.Fatalf("read: %v (output %q)", err, out)
		}
		out = append(out, b...)
	}
	sh.Close()
	for {
		if _, err := sh.Read(t.Context()); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if ex := sh.Exit(); ex.GetError() != "session closed" {
		t.Errorf("exit = %v, want session closed", ex)
	}

	// Without --allow-shell the hub refuses before asking.
	h2 := startRestartableHub(t, time.Second)
	id2, dataDir2 := h2.join(t)
	startAgentWith(t, agent.Config{DataDir: dataDir2, Ceiling: agent.Ceiling{Exec: []string{"/bin/sh"}}})
	waitFor(t, 5*time.Second, "agent connected", func() bool {
		_, err = h2.agents.OpenShell(granted, id2, 24, 80)
		return !errors.Is(err, hub.ErrAgentNotConnected)
	})
	if !errors.Is(err, policy.ErrBeyondCeiling) {
		t.Fatalf("shell without --allow-shell = %v, want beyond the ceiling", err)
	}
}
