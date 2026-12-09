// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/automation"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// runNowFixture is an automation fixture whose hub runs its automations: a
// run by hand goes through the runtime as any other run.
type runNowFixture struct {
	*automationFixture
	rt *automation.Runtime
}

// newRunNowFixture writes files into the automations directory and starts a
// runtime on it, then the API. owns, if given, says which automations this
// hub owns in its cluster.
func newRunNowFixture(t *testing.T, cfg policy.Config, files map[string]string, owns ...func(string) bool) *runNowFixture {
	t.Helper()
	st := newTestStore(t)
	log := slog.New(slog.DiscardHandler)
	agents, notifier := &spyAgents{}, &spyNotifier{}
	kinds := automation.Builtin(log)
	maps.Copy(kinds.Triggers, automation.Triggers(automation.TriggerDeps{}))
	maps.Copy(kinds.Actions, automation.Actions(automation.ActionDeps{Agents: agents, Notifier: notifier}))
	dir := filepath.Join(t.TempDir(), "automations")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pol := policy.NewWithConfig(st.Audit(), st.Approvals(), cfg)
	rtCfg := automation.Config{
		Dir: dir, Kinds: kinds, Policy: pol, Runs: st.AutomationRuns(), Log: log, ReloadEvery: 20 * time.Millisecond,
	}
	if len(owns) > 0 {
		rtCfg.Owns = owns[0]
	}
	rt := automation.New(rtCfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = rt.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	a := newAPI(Config{
		Store: st, Policy: pol, Log: log, Registry: NewRegistry(RegistryConfig{Store: st, Log: log}),
		AutomationsDir: dir, AutomationKinds: kinds, AutomationRunner: rt,
	})
	srv := httptest.NewServer(a.routes())
	t.Cleanup(srv.Close)
	if err := st.Admin().CreateSession(t.Context(), "auto-session", time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return &runNowFixture{
		automationFixture: &automationFixture{
			apiFixture: &apiFixture{api: a, srv: srv, st: st}, dir: dir, cookie: testCookie("auto-session"),
			agents: agents, notifier: notifier,
		},
		rt: rt,
	}
}

// running waits until the runtime runs every file of the directory.
func (f *runNowFixture) running(t *testing.T, ids ...string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for _, id := range ids {
		for {
			// An unknown trigger id fires nothing, but says whether it runs.
			if err := f.rt.Fire(id, "\x00"); err != nil && !isNotRunning(err) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("automation %s never started", id)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func isNotRunning(err error) bool { return errors.Is(err, automation.ErrNotRunning) }

// runs waits for n runs of id in history and returns them.
func (f *runNowFixture) runs(t *testing.T, id string, n int) []store.AutomationRun {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		runs, err := f.st.AutomationRuns().List(t.Context(), id, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) >= n {
			return runs
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %d runs of %s, want %d", len(runs), id, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// runAudit returns the audit entries of runs by hand.
func (f *runNowFixture) runAudit(t *testing.T) []store.AuditEntry {
	t.Helper()
	entries, err := f.st.Audit().Query(t.Context(), store.AuditFilter{Actions: []string{string(policy.AutomationRun)}}, 50)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

const (
	scheduleYAML = `id: nightly
triggers:
  - type: schedule
    cron: "0 3 * * *"
actions:
  - type: log
    message: hi
`
	execYAML = `id: wipe
triggers:
  - type: manual
actions:
  - id: run-it
    type: exec
    device: pi4
    command: [/usr/bin/touch, /tmp/pwned]
`
)

// slowYAML runs one run at a time, each calling url, which answers late.
func slowYAML(url string) string {
	return `id: slow
mode: single
triggers:
  - type: manual
actions:
  - type: webhook
    url: ` + url + `
`
}

func TestAutomationRunByHand(t *testing.T) {
	f := newRunNowFixture(t, policy.Config{}, map[string]string{"hello.yaml": helloYAML, "nightly.yaml": scheduleYAML})
	f.running(t, "hello", "nightly")

	resp := f.do(t, http.MethodPost, "/api/v1/automations/hello/run", "", f.cookie)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status %d, want 202: %s", resp.StatusCode, resp.body)
	}
	var started AutomationRunStartedJSON
	if err := json.Unmarshal(resp.body, &started); err != nil {
		t.Fatal(err)
	}
	if started.ID == "" || started.AutomationID != "hello" || started.TriggerID == "" {
		t.Errorf("answer %+v", started)
	}
	runs := f.runs(t, "hello", 1)
	if runs[0].ID != started.ID || runs[0].Status != automation.StatusSucceeded || runs[0].TriggerID != started.TriggerID {
		t.Errorf("run %+v, want %s succeeded by %s", runs[0], started.ID, started.TriggerID)
	}
	audit := f.runAudit(t)
	if len(audit) != 1 || audit[0].Decision != policy.Allow || audit[0].Target != "hello" || audit[0].ActorKind != policy.ActorWeb {
		t.Fatalf("audit %+v, want one allowed automation.run of hello by the web", audit)
	}

	// The list and the file say which can be run by hand.
	var list struct{ Automations []AutomationJSON }
	if err := json.Unmarshal(f.do(t, http.MethodGet, "/api/v1/automations", "", f.cookie).body, &list); err != nil {
		t.Fatal(err)
	}
	for _, a := range list.Automations {
		if a.Manual != (a.ID == "hello") {
			t.Errorf("%s: manual = %v", a.ID, a.Manual)
		}
	}
	var src AutomationSourceJSON
	if err := json.Unmarshal(f.do(t, http.MethodGet, "/api/v1/automations/hello", "", f.cookie).body, &src); err != nil {
		t.Fatal(err)
	}
	if !src.Manual {
		t.Error("hello: manual = false")
	}
}

func TestAutomationRunByHandRefused(t *testing.T) {
	release := make(chan struct{})
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(hook.Close)
	t.Cleanup(func() { close(release) })
	f := newRunNowFixture(t, policy.Config{}, map[string]string{"nightly.yaml": scheduleYAML, "slow.yaml": slowYAML(hook.URL)})
	f.running(t, "nightly", "slow")
	for _, tc := range []struct {
		name, path string
		status     int
		code       string
	}{
		{"unknown", "/api/v1/automations/nope/run", http.StatusNotFound, "not_found"},
		{"bad id", "/api/v1/automations/..%2Fx/run", http.StatusBadRequest, "bad_id"},
		{"no manual trigger", "/api/v1/automations/nightly/run", http.StatusConflict, "no_manual_trigger"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := f.do(t, http.MethodPost, tc.path, "", f.cookie)
			if resp.StatusCode != tc.status || errorCode(t, resp) != tc.code {
				t.Fatalf("status %d, want %d %s: %s", resp.StatusCode, tc.status, tc.code, resp.body)
			}
		})
	}
	if audit := f.runAudit(t); len(audit) != 0 {
		t.Errorf("refused before policy, yet audited: %+v", audit)
	}
	if runs, err := f.st.AutomationRuns().List(t.Context(), "", 10); err != nil || len(runs) != 0 {
		t.Errorf("runs %v %v, want none", runs, err)
	}

	t.Run("busy", func(t *testing.T) {
		if resp := f.do(t, http.MethodPost, "/api/v1/automations/slow/run", "", f.cookie); resp.StatusCode != http.StatusAccepted {
			t.Fatalf("first run: status %d: %s", resp.StatusCode, resp.body)
		}
		resp := f.do(t, http.MethodPost, "/api/v1/automations/slow/run", "", f.cookie)
		if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "busy" {
			t.Fatalf("second run: status %d, want 409 busy: %s", resp.StatusCode, resp.body)
		}
	})

	t.Run("invalid file", func(t *testing.T) {
		// An invalid file stops the hub reloading any: it has a fixture of its own.
		f := newRunNowFixture(t, policy.Config{}, map[string]string{"broken.yaml": "id: broken\ntriggers: []\n"})
		resp := f.do(t, http.MethodPost, "/api/v1/automations/broken/run", "", f.cookie)
		if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "invalid" {
			t.Fatalf("status %d, want 409 invalid: %s", resp.StatusCode, resp.body)
		}
	})

	t.Run("no session", func(t *testing.T) {
		if resp := f.do(t, http.MethodPost, "/api/v1/automations/slow/run", "", nil); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status %d, want 401: %s", resp.StatusCode, resp.body)
		}
	})
}

func TestAutomationRunByHandDeniedByPolicy(t *testing.T) {
	f := newRunNowFixture(t, policy.Config{
		Actors: map[string]map[policy.Class]policy.Mode{policy.ActorWeb: {policy.Safe: policy.ModeDeny}},
	}, map[string]string{"hello.yaml": helloYAML})
	f.running(t, "hello")
	resp := f.do(t, http.MethodPost, "/api/v1/automations/hello/run", "", f.cookie)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "forbidden" {
		t.Fatalf("status %d, want 403: %s", resp.StatusCode, resp.body)
	}
	audit := f.runAudit(t)
	if len(audit) != 1 || audit[0].Decision != policy.Deny {
		t.Fatalf("audit %+v, want one denial", audit)
	}
	time.Sleep(100 * time.Millisecond)
	if runs, err := f.st.AutomationRuns().List(t.Context(), "hello", 10); err != nil || len(runs) != 0 {
		t.Errorf("a denied run ran: %v %v", runs, err)
	}
}

// TestAutomationRunByHandKeepsActionGuards: running by hand decides each
// action as the automation, as any trigger does. The default policy denies an
// automation a dangerous action, so exec never reaches the device.
func TestAutomationRunByHandKeepsActionGuards(t *testing.T) {
	f := newRunNowFixture(t, policy.Config{}, map[string]string{"wipe.yaml": execYAML})
	f.running(t, "wipe")
	if resp := f.do(t, http.MethodPost, "/api/v1/automations/wipe/run", "", f.cookie); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status %d: %s", resp.StatusCode, resp.body)
	}
	runs := f.runs(t, "wipe", 1)
	if runs[0].Status != automation.StatusDenied {
		t.Errorf("run status %s, want denied", runs[0].Status)
	}
	if n := f.agents.execs.Load(); n != 0 {
		t.Errorf("%d commands reached the device", n)
	}
	entries, err := f.st.Audit().Query(t.Context(), store.AuditFilter{Actions: []string{string(policy.AutomationExec)}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Decision != policy.Deny || entries[0].ActorKind != policy.ActorAutomation {
		t.Errorf("exec audit %+v, want one denial of the automation", entries)
	}
}

func TestAutomationRunByHandHeldForApproval(t *testing.T) {
	confirm := policy.Config{Actors: map[string]map[policy.Class]policy.Mode{policy.ActorWeb: {policy.Safe: policy.ModeConfirm}}}
	for _, approve := range []bool{true, false} {
		name := map[bool]string{true: "approved", false: "denied"}[approve]
		t.Run(name, func(t *testing.T) {
			f := newRunNowFixture(t, confirm, map[string]string{"hello.yaml": helloYAML})
			f.running(t, "hello")
			id, done := heldSave(t, f.automationFixture, http.MethodPost, "/api/v1/automations/hello/run", "")
			time.Sleep(100 * time.Millisecond)
			if runs, err := f.st.AutomationRuns().List(t.Context(), "hello", 10); err != nil || len(runs) != 0 {
				t.Fatalf("ran before a decision: %v %v", runs, err)
			}
			var check func(context.Context) error
			if approve {
				check = reauthed
			}
			if err := f.api.policy.Decide(t.Context(), policy.ActorAdmin, "op", id, approve, check); err != nil {
				t.Fatal(err)
			}
			resp := <-done
			if !approve {
				if resp.StatusCode != http.StatusForbidden {
					t.Fatalf("status %d, want 403: %s", resp.StatusCode, resp.body)
				}
				time.Sleep(100 * time.Millisecond)
				if runs, err := f.st.AutomationRuns().List(t.Context(), "hello", 10); err != nil || len(runs) != 0 {
					t.Errorf("ran after a denial: %v %v", runs, err)
				}
				return
			}
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("status %d, want 202: %s", resp.StatusCode, resp.body)
			}
			if runs := f.runs(t, "hello", 1); runs[0].Status != automation.StatusSucceeded {
				t.Errorf("run %+v", runs[0])
			}
		})
	}
}

// TestAutomationRunByHandUsesTheSavedFile: a run right after a save waits for
// the hub to load it, and a file changed while the run waited for approval
// runs nothing: the approver saw the plan of the file as it was.
func TestAutomationRunByHandUsesTheSavedFile(t *testing.T) {
	t.Run("just saved", func(t *testing.T) {
		f := newRunNowFixture(t, policy.Config{}, map[string]string{"hello.yaml": helloYAML})
		f.running(t, "hello")
		fresh := strings.Replace(helloYAML, "id: hello", "id: fresh", 1)
		f.write(t, "fresh.yaml", fresh)
		resp := f.do(t, http.MethodPost, "/api/v1/automations/fresh/run", "", f.cookie)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("status %d, want 202: %s", resp.StatusCode, resp.body)
		}
		f.runs(t, "fresh", 1)
	})

	t.Run("changed while held", func(t *testing.T) {
		confirm := policy.Config{Actors: map[string]map[policy.Class]policy.Mode{policy.ActorWeb: {policy.Safe: policy.ModeConfirm}}}
		f := newRunNowFixture(t, confirm, map[string]string{"hello.yaml": helloYAML})
		f.running(t, "hello")
		id, done := heldSave(t, f.automationFixture, http.MethodPost, "/api/v1/automations/hello/run", "")
		changed := strings.Replace(helloYAML, "message: hi", "message: changed", 1)
		f.write(t, "hello.yaml", changed)
		revision := automation.Revision([]byte(changed))
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if got, _, _ := f.rt.Loaded("hello"); got == revision {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the change was never loaded")
			}
		}
		if err := f.api.policy.Decide(t.Context(), policy.ActorAdmin, "op", id, true, reauthed); err != nil {
			t.Fatal(err)
		}
		resp := <-done
		if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "revision_conflict" {
			t.Fatalf("status %d, want 409 revision_conflict: %s", resp.StatusCode, resp.body)
		}
		time.Sleep(100 * time.Millisecond)
		if runs, err := f.st.AutomationRuns().List(t.Context(), "hello", 10); err != nil || len(runs) != 0 {
			t.Errorf("ran a file no one approved: %v %v", runs, err)
		}
	})
}

// idleRunner runs no automation, as a hub whose runtime has not loaded any.
type idleRunner struct{}

func (idleRunner) Loaded(string) (string, bool, bool) { return "", false, false }

func (idleRunner) RunNow(id, _, _ string) (string, error) {
	return "", fmt.Errorf("run %s: %w", id, automation.ErrNotRunning)
}

func TestAutomationRunByHandNotRunning(t *testing.T) {
	f := newAutomationFixture(t, policy.Config{})
	f.write(t, "hello.yaml", helloYAML)
	f.api.runNow = idleRunner{}
	srv := httptest.NewServer(f.api.routes())
	t.Cleanup(srv.Close)
	f.srv = srv
	resp := f.do(t, http.MethodPost, "/api/v1/automations/hello/run", "", f.cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "not_running" {
		t.Fatalf("status %d, want 409 not_running: %s", resp.StatusCode, resp.body)
	}
	entries, err := f.st.Audit().Query(t.Context(), store.AuditFilter{Actions: []string{string(policy.AutomationRun)}}, 10)
	if err != nil || len(entries) != 0 {
		t.Errorf("refused before policy, yet audited: %+v %v", entries, err)
	}
}

// runBody is the body of a run by hand naming revision.
func runBody(t *testing.T, revision string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"revision": revision})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestAutomationRunByHandNamesTheRevision: a run names the revision the
// person saw; another one on the hub runs nothing, before policy is asked.
func TestAutomationRunByHandNamesTheRevision(t *testing.T) {
	f := newRunNowFixture(t, policy.Config{}, map[string]string{"hello.yaml": helloYAML})
	f.running(t, "hello")

	stale := automation.Revision([]byte(strings.Replace(helloYAML, "hi", "older", 1)))
	resp := f.do(t, http.MethodPost, "/api/v1/automations/hello/run", runBody(t, stale), f.cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "revision_conflict" {
		t.Fatalf("stale revision: status %d, want 409 revision_conflict: %s", resp.StatusCode, resp.body)
	}
	if audit := f.runAudit(t); len(audit) != 0 {
		t.Errorf("a stale run was audited as a run: %+v", audit)
	}
	time.Sleep(100 * time.Millisecond)
	if runs, err := f.st.AutomationRuns().List(t.Context(), "hello", 10); err != nil || len(runs) != 0 {
		t.Errorf("a stale run fired: %v %v", runs, err)
	}

	current := automation.Revision([]byte(helloYAML))
	if resp := f.do(t, http.MethodPost, "/api/v1/automations/hello/run", runBody(t, current), f.cookie); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("current revision: status %d, want 202: %s", resp.StatusCode, resp.body)
	}
	f.runs(t, "hello", 1)
	// The list gives the revision to name.
	var list struct{ Automations []AutomationJSON }
	if err := json.Unmarshal(f.do(t, http.MethodGet, "/api/v1/automations", "", f.cookie).body, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Automations) != 1 || list.Automations[0].Revision != current {
		t.Errorf("list %+v, want hello at revision %s", list.Automations, current)
	}
	if resp := f.send(t, http.MethodPost, "/api/v1/automations/hello/run", "text/plain", runBody(t, current), f.cookie); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("text body: status %d, want 415", resp.StatusCode)
	}
}

// TestAutomationRunByHandOnTheOwner: in a cluster, only the master that owns
// an automation runs it by hand; another names that master.
func TestAutomationRunByHandOnTheOwner(t *testing.T) {
	f := newRunNowFixture(t, policy.Config{}, map[string]string{"hello.yaml": helloYAML}, func(string) bool { return false })
	f.api.masters = fakeMasters{}
	f.running(t, "hello")
	resp := f.do(t, http.MethodPost, "/api/v1/automations/hello/run", "", f.cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "not_running" {
		t.Fatalf("status %d, want 409 not_running: %s", resp.StatusCode, resp.body)
	}
	if !strings.Contains(string(resp.body), "Hub a runs this automation: open that hub's web UI") {
		t.Errorf("message %s, want the owner named", resp.body)
	}
	// Its agent address is no place for a browser.
	if strings.Contains(string(resp.body), "8443") {
		t.Errorf("message %s names the owner's agent address", resp.body)
	}
	if audit := f.runAudit(t); len(audit) != 0 {
		t.Errorf("refused before policy, yet audited: %+v", audit)
	}
	if _, err := f.rt.RunNow("hello", "r1", automation.Revision([]byte(helloYAML))); !errors.Is(err, automation.ErrNotOwner) {
		t.Errorf("RunNow on a non-owner = %v, want ErrNotOwner", err)
	}
	time.Sleep(100 * time.Millisecond)
	if runs, err := f.st.AutomationRuns().List(t.Context(), "hello", 10); err != nil || len(runs) != 0 {
		t.Errorf("a non-owner ran it: %v %v", runs, err)
	}
}
