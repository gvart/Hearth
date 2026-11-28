// SPDX-License-Identifier: AGPL-3.0-only

package agent_test

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/gvart/hearth/internal/hub"
)

const (
	rssIdle  = 60 * time.Second
	rssLimit = 25 << 20 // bytes; CLAUDE.md: the agent idles under 25 MB RSS (docs/design/agent-memory-budget.md)
)

// TestAgentIdleRSS builds the release binary (the flags of .goreleaser.yaml,
// build tags included), runs `hearth agent run` against a test hub for a
// minute and checks its resident memory stays under 25 MB. The peak (VmHWM) is
// logged, not gated: docs/design/agent-memory-budget.md.
func TestAgentIdleRSS(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc; Linux only")
	}
	if testing.Short() {
		t.Skip("takes over a minute")
	}
	t.Parallel()

	bin := filepath.Join(t.TempDir(), "hearth")
	args := append([]string{"build"}, releaseBuildFlags(t)...)
	build := exec.CommandContext(t.Context(), "go", append(args, "-o", bin, "github.com/gvart/hearth/cmd/hearth")...) //nolint:gosec // flags from the repo's .goreleaser.yaml
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	h := startRestartableHub(t, hub.DefaultHeartbeatInterval)
	id, dataDir := h.join(t)

	var stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), bin, "agent", "run", "--data-dir", dataDir)
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, "agent to connect", func() bool {
		return strings.Contains(h.logs.String(), `msg="agent connected" device_id=`+id)
	})

	time.Sleep(rssIdle)
	status, err := os.ReadFile("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/status")
	if err != nil {
		t.Fatal(err)
	}
	rss, peak := procKB(t, status, "VmRSS"), procKB(t, status, "VmHWM")
	t.Logf("agent after %v idle: VmRSS %d kB, peak VmHWM %d kB, not gated (RssAnon %d kB, RssFile %d kB)",
		rssIdle, rss, peak, procKB(t, status, "RssAnon"), procKB(t, status, "RssFile"))
	if rss*1024 >= rssLimit {
		t.Errorf("idle RSS %d kB, want < %d kB", rss, rssLimit/1024)
	}

	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("agent exited with %v after SIGINT:\n%s", err, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Errorf("agent did not exit within 5s of SIGINT")
	}
}

// releaseBuildFlags returns the go build flags of the release, read from
// .goreleaser.yaml so the test measures the binary that ships: its -tags
// (Tailscale, #409), -gcflags and the ldflags that are not templates.
func releaseBuildFlags(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Builds []struct {
			ID      string   `yaml:"id"`
			Flags   []string `yaml:"flags"`
			Ldflags []string `yaml:"ldflags"`
		} `yaml:"builds"`
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse .goreleaser.yaml: %v", err)
	}
	for _, b := range cfg.Builds {
		if b.ID != "hearth" {
			continue
		}
		if !slices.ContainsFunc(b.Flags, func(f string) bool { return strings.HasPrefix(f, "-tags=") }) {
			t.Fatalf(".goreleaser.yaml build hearth has no -tags flag: %q", b.Flags)
		}
		var ld []string
		for _, f := range b.Ldflags {
			if !strings.Contains(f, "{{") { // skip -X main.version=v{{ .Version }} and the like
				ld = append(ld, f)
			}
		}
		return append(slices.Clone(b.Flags), "-ldflags", strings.Join(ld, " "))
	}
	t.Fatal(".goreleaser.yaml has no build with id hearth")
	return nil
}

// procKB returns a "Key:   123 kB" field of /proc/<pid>/status.
func procKB(t *testing.T, status []byte, key string) int {
	t.Helper()
	sc := bufio.NewScanner(bytes.NewReader(status))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok || k != key {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), " kB"))
		if err != nil {
			t.Fatalf("parse %s: %v", key, err)
		}
		return n
	}
	t.Fatalf("%s not in /proc status", key)
	return 0
}
