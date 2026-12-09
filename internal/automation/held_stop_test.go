// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
	"github.com/gvart/hearth/internal/store"
)

// heldHarness runs one automation whose exec step policy holds for approval.
type heldHarness struct {
	st     *store.Store
	pol    *policy.Engine
	audit  *auditLog
	agents *fakeAgents
	runs   *recorder
	rt     *Runtime
	a      *Automation
	held   store.Approval
}

// newHeld starts the automation and fires it until its exec step is held.
func newHeld(t *testing.T) *heldHarness {
	t.Helper()
	st, err := store.Open(t.Context(), t.TempDir()+"/hearth.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := &heldHarness{st: st, audit: &auditLog{}, agents: &fakeAgents{result: &agentv1.ExecResult{}}, runs: &recorder{}}
	h.pol = policy.NewWithConfig(h.audit, st.Approvals(), policy.Config{Actors: map[string]map[policy.Class]policy.Mode{
		policy.ActorAutomation: {policy.Dangerous: policy.ModeConfirm},
	}})
	kinds := actionKinds(ActionDeps{Agents: h.agents})
	if h.a, err = Parse("test.yaml", []byte(deviceAutomation("exec", "    command: [/usr/bin/df]")), kinds); err != nil {
		t.Fatal(err)
	}
	h.rt = New(Config{Kinds: kinds, Policy: h.pol, Runs: h.runs})
	ctx, cancel := context.WithCancel(context.Background())
	h.rt.reconcile(ctx, []*Automation{h.a})
	t.Cleanup(func() {
		// Stopping withdraws a run still held.
		cancel()
		h.rt.reconcile(ctx, nil)
	})
	if err := h.rt.Fire(h.a.ID, "go"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the exec held for approval", func() bool {
		pending, err := st.Approvals().List(ctx, store.ApprovalPending, 10)
		if err != nil || len(pending) != 1 {
			return false
		}
		h.held = pending[0]
		return true
	})
	return h
}

// within fails t unless fn returns within d: what a heartbeat would wait on.
func within(t *testing.T, what string, d time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s still blocked after %s", what, d)
	}
}

// TestDeletedAutomationWithdrawsItsHeldRun deletes an automation while its
// exec step is held for approval (#579): the reload must not wait on the
// approval, and with it every agent's heartbeat, which reads the runtime's
// local automations. The hold is withdrawn, so it can no longer be approved
// (#566), and the command never runs.
func TestDeletedAutomationWithdrawsItsHeldRun(t *testing.T) {
	tests := []struct {
		name string
		set  func(h *heldHarness) []*Automation
	}{
		{name: "deleted", set: func(*heldHarness) []*Automation { return nil }},
		{name: "changed", set: func(h *heldHarness) []*Automation {
			changed := *h.a
			changed.sum[0]++
			return []*Automation{&changed}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHeld(t)
			reloaded := make(chan struct{})
			go func() {
				defer close(reloaded)
				h.rt.reconcile(t.Context(), tt.set(h))
			}()
			time.Sleep(100 * time.Millisecond) // the reload under way
			within(t, "the local automations (heartbeat path)", time.Second, func() { h.rt.Local() })
			within(t, "the reload", 5*time.Second, func() { <-reloaded })

			got, err := h.st.Approvals().Get(t.Context(), h.held.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != store.ApprovalWithdrawn {
				t.Fatalf("approval status = %s, want %s", got.Status, store.ApprovalWithdrawn)
			}
			err = h.pol.Decide(t.Context(), policy.ActorWeb, "10.0.0.1", h.held.ID, true, func(context.Context) error { return nil })
			if !errors.Is(err, store.ErrApprovalClosed) {
				t.Fatalf("approving the withdrawn request: err = %v, want %v", err, store.ErrApprovalClosed)
			}
			if n := len(h.agents.requests()); n != 0 {
				t.Fatalf("agent got %d requests, want none", n)
			}
			// The hold is closed in the audit log, as withdrawn.
			var decisions []string
			for _, e := range h.audit.all() {
				if e.Action == string(policy.AutomationExec) {
					decisions = append(decisions, e.Decision+": "+e.Result)
				}
			}
			if len(decisions) != 2 || !strings.HasPrefix(decisions[0], policy.Confirm+": ") ||
				!strings.HasPrefix(decisions[1], policy.Deny+": ") || !strings.Contains(decisions[1], "withdrawn") {
				t.Fatalf("exec audit entries = %q, want the hold, then its withdrawal", decisions)
			}
			eventually(t, "the run recorded", func() bool { return len(h.runs.all()) == 1 })
			if s := h.runs.all()[0].Status; s != StatusCancelled {
				t.Fatalf("run status = %s, want %s", s, StatusCancelled)
			}
		})
	}
}

// TestUnchangedReloadKeepsTheHeldRun reloads the same automation: its run
// keeps waiting for approval, and runs once approved.
func TestUnchangedReloadKeepsTheHeldRun(t *testing.T) {
	h := newHeld(t)
	within(t, "the reload", 5*time.Second, func() { h.rt.reconcile(t.Context(), []*Automation{h.a}) })
	got, err := h.st.Approvals().Get(t.Context(), h.held.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.ApprovalPending {
		t.Fatalf("approval status = %s, want %s", got.Status, store.ApprovalPending)
	}
	if err := h.pol.Decide(t.Context(), policy.ActorWeb, "10.0.0.1", h.held.ID, true, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the approved exec sent", func() bool { return len(h.agents.requests()) == 1 })
	eventually(t, "the run recorded", func() bool { return len(h.runs.all()) == 1 })
	if s := h.runs.all()[0].Status; s != StatusSucceeded {
		t.Fatalf("run status = %s, want %s", s, StatusSucceeded)
	}
}
