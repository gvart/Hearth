// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/automation"
	"github.com/gvart/hearth/internal/policy"
)

func twoHooksYAML(url string) string {
	return `id: rb
steps:
  - id: call
    type: action
    action: {type: webhook, url: ` + url + `/hook, body: hello}
  - id: after
    type: action
    action: {type: webhook, url: ` + url + `/after, body: after}
`
}

func skipBody(version int64, step string) string {
	return fmt.Sprintf(`{"version":%d,"step":%q}`, version, step)
}

// A failed step is skipped from the API, and a run stopped for good; both
// name the run's version, and are refused once it moved on.
func TestRunbookAPISkipAndStop(t *testing.T) {
	f := newRunbookFixture(t, twoHooksYAML)
	f.fail.Store(true)
	run := f.start(t)
	got := f.await(t, run.ID, automation.RunbookFailed)
	if !got.CanSkip || got.SkipStep != "call" || got.SkipDangerous || !got.CanStop {
		t.Fatalf("failed run = %+v", got)
	}
	f.fail.Store(false)
	path := "/api/v1/runbook-runs/" + run.ID
	for _, tc := range []struct {
		op, body string
		want     int
	}{
		{"/skip", "", http.StatusBadRequest},
		{"/skip", versionBody(got.Version), http.StatusBadRequest}, // it names no step
		{"/skip", skipBody(got.Version, "after"), http.StatusConflict},
		{"/skip", skipBody(got.Version-1, "call"), http.StatusConflict},
		{"/stop", "{}", http.StatusBadRequest},
		{"/stop", versionBody(got.Version + 1), http.StatusConflict},
	} {
		if resp := f.do(t, http.MethodPost, path+tc.op, tc.body, f.cookie); resp.StatusCode != tc.want {
			t.Errorf("%s with %q = %d %s, want %d", tc.op, tc.body, resp.StatusCode, resp.body, tc.want)
		}
	}
	if resp := f.do(t, http.MethodPost, path+"/skip", skipBody(got.Version, "call"), f.cookie); resp.StatusCode != http.StatusOK {
		t.Fatalf("skip = %d %s", resp.StatusCode, resp.body)
	}
	done := f.await(t, run.ID, automation.RunbookSucceeded)
	if done.Steps[0].Status != "skipped" || f.hits.Load() != 2 {
		t.Errorf("after the skip: %+v, %d webhook calls", done.Steps[0], f.hits.Load())
	}
	// Newest first: the skip, after the two refused ones (wrong step, old
	// version), each audited with why.
	if es := f.audited(t, policy.RunbookSkip); len(es) != 3 || es[0].Result != "ok" || es[0].ActorKind != policy.ActorWeb ||
		!strings.Contains(es[1].Result, "changed since") || !strings.Contains(es[2].Result, "did not stop at step after") {
		t.Errorf("skip audit = %+v", es)
	}

	// Stopped for good: it counts as finished, and nothing resumes it.
	f.fail.Store(true)
	second := f.start(t)
	failed := f.await(t, second.ID, automation.RunbookFailed)
	path = "/api/v1/runbook-runs/" + second.ID
	resp := f.do(t, http.MethodPost, path+"/stop", versionBody(failed.Version), f.cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d %s", resp.StatusCode, resp.body)
	}
	stopped := decode[automation.RunbookRunJSON](t, resp)
	if stopped.Status != automation.RunbookStopped || stopped.FinishedAt == nil || stopped.CanStop || stopped.CanRetry || stopped.CanSkip {
		t.Errorf("stopped run = %+v", stopped)
	}
	for _, op := range []string{"/stop", "/retry", "/rollback"} {
		if resp := f.do(t, http.MethodPost, path+op, versionBody(stopped.Version), f.cookie); resp.StatusCode != http.StatusConflict {
			t.Errorf("%s of a stopped run = %d, want 409", op, resp.StatusCode)
		}
	}
	if resp := f.do(t, http.MethodPost, path+"/skip", skipBody(stopped.Version, "call"), f.cookie); resp.StatusCode != http.StatusConflict {
		t.Errorf("skip of a stopped run = %d, want 409", resp.StatusCode)
	}
	if es := f.audited(t, policy.RunbookStop); len(es) == 0 {
		t.Error("the stop was not audited")
	}
}

// Skipping a step whose own action is dangerous takes the admin password
// again: refused and audited without it, allowed with it.
func TestRunbookAPISkipDangerousNeedsThePassword(t *testing.T) {
	f := newRunbookFixture(t, func(url string) string {
		return `id: rb
steps:
  - id: wipe
    type: action
    action: {type: exec, device: pi, command: [/bin/true]}
  - id: after
    type: action
    action: {type: webhook, url: ` + url + `/after, body: after}
`
	})
	f.api.argon = testArgon
	run := f.start(t)
	// Not granted to the runbook: denied, and the run stops at it.
	got := f.await(t, run.ID, automation.RunbookFailed)
	if !got.CanSkip || !got.SkipDangerous {
		t.Fatalf("run = %+v", got)
	}
	stale := staleSession(t, f.apiFixture)
	path := "/api/v1/runbook-runs/" + run.ID + "/skip"
	resp := f.do(t, http.MethodPost, path, skipBody(got.Version, "wipe"), stale)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "reauth_required" {
		t.Fatalf("skip without the password = %d %s", resp.StatusCode, resp.body)
	}
	es := f.audited(t, policy.RunbookSkipDangerous)
	if len(es) != 1 || es[0].Decision != policy.Deny || !strings.Contains(es[0].Result, "password") {
		t.Errorf("refused skip audit = %+v", es)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/session/reauth", passwordBody(testPassword), stale); resp.StatusCode != http.StatusOK {
		t.Fatalf("reauth = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodPost, path, skipBody(got.Version, "wipe"), stale); resp.StatusCode != http.StatusOK {
		t.Fatalf("skip with the password = %d %s", resp.StatusCode, resp.body)
	}
	f.await(t, run.ID, automation.RunbookSucceeded)
	if f.hits.Load() != 1 {
		t.Errorf("webhook calls = %d, want the step after the skipped one", f.hits.Load())
	}
}
