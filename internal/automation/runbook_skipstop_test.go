// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

func (h *rbHarness) skip(id, step string) (RunbookRunJSON, error) {
	h.t.Helper()
	return h.rb.Skip(context.Background(), policy.ActorWeb, "10.0.0.9", id, step, runVersion(h.t, h, id))
}

func (h *rbHarness) stop(id string) (RunbookRunJSON, error) {
	h.t.Helper()
	return h.rb.Stop(context.Background(), policy.ActorWeb, "10.0.0.9", id, runVersion(h.t, h, id))
}

// webDenies is a policy that denies every class to the web UI.
var webDenies = policy.Config{Actors: map[string]map[policy.Class]policy.Mode{
	policy.ActorWeb: {policy.Read: policy.ModeDeny, policy.Safe: policy.ModeDeny, policy.Dangerous: policy.ModeDeny},
}}

// engineWith is another hub's engine, on the same store, under cfg: an
// operator's decision works on any hub.
func (h *rbHarness) engineWith(cfg policy.Config) *Runbooks {
	saved := h.cfg
	h.cfg = cfg
	defer func() { h.cfg = saved }()
	return h.engine()
}

func TestRunbookSkipFailedStepGoesOn(t *testing.T) {
	h := newRBHarness(t, threeSteps, policy.Config{})
	h.script.failNext("two", 1)
	h.run(h.rb)
	id := h.start("rb")

	run := h.await(id, RunbookFailed)
	if !run.CanSkip || run.SkipStep != "two" || run.SkipDangerous || !run.CanStop {
		t.Fatalf("can skip %v %q dangerous %v, can stop %v", run.CanSkip, run.SkipStep, run.SkipDangerous, run.CanStop)
	}
	if _, err := h.skip(id, "two"); err != nil {
		t.Fatal(err)
	}
	run = h.await(id, RunbookSucceeded)
	if got, want := h.script.calls(), []string{"one", "two", "three"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ran %v, want %v", got, want)
	}
	if s := run.Steps[1]; s.Status != stepSkipped || !strings.Contains(s.Error, "boom") {
		t.Errorf("step two = %+v, want skipped with its error kept", s)
	}
	skips := h.audited(policy.RunbookSkip)
	if len(skips) != 1 || skips[0].Decision != policy.Allow || skips[0].Target != id || skips[0].ActorID != "10.0.0.9" ||
		!strings.Contains(string(skips[0].Detail), `"step":"two"`) {
		t.Errorf("skip audit = %+v", skips)
	}
}

// A later rollback undoes the completed steps, never the skipped one.
func TestRunbookRollbackLeavesASkippedStep(t *testing.T) {
	h := newRBHarness(t, threeSteps, policy.Config{})
	h.script.failNext("two", 1)
	h.script.failNext("three", 1)
	h.run(h.rb)
	id := h.start("rb")
	h.await(id, RunbookFailed)
	if _, err := h.skip(id, "two"); err != nil {
		t.Fatal(err)
	}
	h.await(id, RunbookFailed)
	h.rollback(id)
	run := h.await(id, RunbookRolledBack)
	if got, want := h.script.calls(), []string{"one", "two", "three", "undo-one"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ran %v, want %v", got, want)
	}
	if run.Steps[1].Rollback.Status != stepPending {
		t.Errorf("rollback of the skipped step = %+v", run.Steps[1].Rollback)
	}
}

func TestRunbookSkipRefused(t *testing.T) {
	t.Run("stale version", func(t *testing.T) {
		h := newRBHarness(t, threeSteps, policy.Config{})
		h.script.failNext("two", 1)
		h.run(h.rb)
		id := h.start("rb")
		h.await(id, RunbookFailed)
		v := runVersion(t, h, id)
		if _, err := h.rb.Skip(context.Background(), policy.ActorWeb, "x", id, "two", v-1); !errors.Is(err, ErrRunbookState) {
			t.Errorf("skip at an old version: %v", err)
		}
	})
	t.Run("wrong step", func(t *testing.T) {
		h := newRBHarness(t, threeSteps, policy.Config{})
		h.script.failNext("two", 1)
		h.run(h.rb)
		id := h.start("rb")
		h.await(id, RunbookFailed)
		for _, step := range []string{"one", "three", "nope"} {
			if _, err := h.skip(id, step); !errors.Is(err, ErrRunbookState) {
				t.Errorf("skip %s: %v", step, err)
			}
		}
		if h.get(id).Status != RunbookFailed || h.script.count("three") != 0 {
			t.Error("a refused skip moved the run")
		}
	})
	t.Run("prompt step", func(t *testing.T) {
		h := newRBHarness(t, `id: rb
steps:
  - id: go
    type: prompt
    prompt: confirm
    message: Go ahead?
  - id: act
    type: action
    action: {type: script, name: act}
`, policy.Config{})
		h.run(h.rb)
		id := h.start("rb")
		h.await(id, RunbookWaiting)
		h.answer(id, "go", "no")
		run := h.await(id, RunbookFailed)
		if run.CanSkip {
			t.Error("a declined prompt offers a skip")
		}
		if _, err := h.skip(id, "go"); !errors.Is(err, ErrRunbookState) {
			t.Errorf("skip a declined prompt: %v", err)
		}
		if h.script.count("act") != 0 {
			t.Error("the gate was passed by")
		}
	})
	t.Run("run in rollback", func(t *testing.T) {
		h := newRBHarness(t, threeSteps, policy.Config{})
		h.script.failNext("three", 1)
		h.script.failNext("undo-two", 1)
		h.run(h.rb)
		id := h.start("rb")
		h.await(id, RunbookFailed)
		h.rollback(id)
		run := h.await(id, RunbookRollbackFailed)
		if run.CanSkip {
			t.Error("a run rolling back offers a skip")
		}
		for _, step := range []string{"two", "three"} {
			if _, err := h.skip(id, step); !errors.Is(err, ErrRunbookState) {
				t.Errorf("skip %s while rolling back: %v", step, err)
			}
		}
	})
	t.Run("denied by policy", func(t *testing.T) {
		h := newRBHarness(t, threeSteps, policy.Config{})
		h.script.failNext("two", 1)
		h.run(h.rb)
		id := h.start("rb")
		h.await(id, RunbookFailed)
		e := h.engineWith(webDenies)
		if _, err := e.Skip(context.Background(), policy.ActorWeb, "10.0.0.9", id, "two", runVersion(t, h, id)); !errors.Is(err, policy.ErrDenied) {
			t.Fatalf("skip under a denying policy: %v", err)
		}
		if run := h.get(id); run.Status != RunbookFailed || run.Steps[1].Status != stepFailed || h.script.count("three") != 0 {
			t.Errorf("a denied skip moved the run: %s %+v", run.Status, run.Steps[1])
		}
		if es := h.audited(policy.RunbookSkip); len(es) != 1 || es[0].Decision != policy.Deny {
			t.Errorf("denied skip audit = %+v", es)
		}
	})
}

// Skipping a step whose own action is dangerous is dangerous itself, and its
// precheck (the web UI's password again) decides it.
func TestRunbookSkipDangerousStep(t *testing.T) {
	h := newRBHarness(t, `id: rb
steps:
  - id: wipe
    type: action
    action: {type: script, name: wipe, policy: automation.exec}
  - id: after
    type: action
    action: {type: script, name: after}
`, policy.Config{})
	h.run(h.rb)
	id := h.start("rb")
	// Not granted to the runbook: denied, and the run stops at it.
	run := h.await(id, RunbookFailed)
	if s := run.Steps[0]; s.Status != stepDenied || s.Class != string(policy.Dangerous) {
		t.Fatalf("step = %+v", s)
	}
	if !run.CanSkip || !run.SkipDangerous {
		t.Fatalf("can skip %v, dangerous %v", run.CanSkip, run.SkipDangerous)
	}
	noPassword := fmt.Errorf("no password again: %w", policy.ErrDenied)
	if _, err := h.rb.Skip(policy.WithReauth(context.Background(), func(context.Context) error { return noPassword }),
		policy.ActorWeb, "10.0.0.9", id, "wipe", runVersion(t, h, id)); !errors.Is(err, noPassword) {
		t.Fatalf("skip without the password: %v", err)
	}
	if h.get(id).Status != RunbookFailed {
		t.Fatal("a refused skip moved the run")
	}
	if _, err := h.rb.Skip(policy.WithReauth(context.Background(), func(context.Context) error { return nil }),
		policy.ActorWeb, "10.0.0.9", id, "wipe", runVersion(t, h, id)); err != nil {
		t.Fatal(err)
	}
	h.await(id, RunbookSucceeded)
	if got := h.script.calls(); !reflect.DeepEqual(got, []string{"after"}) {
		t.Errorf("ran %v", got)
	}
	es := h.audited(policy.RunbookSkipDangerous)
	if len(es) != 2 || es[0].Decision != policy.Deny || es[1].Decision != policy.Allow {
		t.Errorf("dangerous skip audit = %+v", es)
	}
	if len(h.audited(policy.RunbookSkip)) != 0 {
		t.Error("a dangerous step's skip was decided as a safe one")
	}
}

// A step's skip is dangerous if its class was dangerous when the run started
// or is now, the higher of the two: a plugin that lowers its command's class
// since does not make the skip a safe one. A skip of a run that does not exist
// is audited too.
func TestRunbookSkipClassIsTheHigher(t *testing.T) {
	h := newRBHarness(t, `id: rb
steps:
  - id: one
    type: action
    action: {type: script, name: fail}
  - id: two
    type: action
    action: {type: script, name: after}
`, policy.Config{})
	h.script.failNext("fail", 1)
	h.run(h.rb)
	id := h.start("rb")
	h.await(id, RunbookFailed)
	ctx := context.Background()
	// The run recorded the step as dangerous when it started; its action
	// reads as safe now.
	run, err := h.rb.cfg.Runs.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	st, err := decodeRunbookState(run)
	if err != nil {
		t.Fatal(err)
	}
	if st.Steps[0].Class == string(policy.Dangerous) {
		t.Fatalf("the step is already dangerous: %+v", st.Steps[0])
	}
	st.Steps[0].Class = string(policy.Dangerous)
	if err := h.rb.save(ctx, &run, st); err != nil {
		t.Fatal(err)
	}
	noPassword := fmt.Errorf("no password again: %w", policy.ErrDenied)
	if _, err := h.rb.Skip(policy.WithReauth(ctx, func(context.Context) error { return noPassword }),
		policy.ActorWeb, "x", id, "one", runVersion(t, h, id)); !errors.Is(err, noPassword) {
		t.Fatalf("skip of a step recorded dangerous, without the password: %v", err)
	}
	if es := h.audited(policy.RunbookSkipDangerous); len(es) != 1 || len(h.audited(policy.RunbookSkip)) != 0 {
		t.Errorf("skip audit = %+v, want one dangerous", es)
	}

	if _, err := h.rb.Skip(policy.WithReauth(ctx, func(context.Context) error { return nil }),
		policy.ActorWeb, "x", "no-such-run", "one", 1); err == nil {
		t.Fatal("skipped a step of no run")
	}
	if missing := h.auditedOn(policy.RunbookSkipDangerous, "no-such-run"); len(missing) != 1 {
		t.Errorf("the skip of a missing run was not audited: %+v", missing)
	}
}

// operatorRefusals are the decisions a run that ended for good refuses.
func operatorRefusals(t *testing.T, h *rbHarness, id string, steps ...string) {
	t.Helper()
	ctx, v := context.Background(), runVersion(t, h, id)
	checks := map[string]error{}
	_, checks["retry"] = h.rb.Retry(ctx, policy.ActorWeb, "x", id, v)
	_, checks["rollback"] = h.rb.Rollback(ctx, policy.ActorWeb, "x", id, v)
	_, checks["stop"] = h.rb.Stop(ctx, policy.ActorWeb, "x", id, v)
	for _, s := range steps {
		// The password entered again: a dangerous step's skip asks for it.
		_, checks["skip "+s] = h.rb.Skip(policy.WithReauth(ctx, func(context.Context) error { return nil }), policy.ActorWeb, "x", id, s, v)
		_, checks["pass over "+s] = h.rb.PassOver(ctx, policy.ActorWeb, "x", id, s, v)
		_, checks["answer "+s] = h.rb.Answer(ctx, policy.ActorWeb, "x", id, s, "yes")
	}
	for what, err := range checks {
		if !errors.Is(err, ErrRunbookState) {
			t.Errorf("%s on a stopped run: %v", what, err)
		}
	}
}

// Stop during a running step cancels the step's context, on the hub running
// it, whichever hub the operator stopped it on; the run then counts as
// finished and nothing resumes it.
func TestRunbookStopCancelsTheRunningStep(t *testing.T) {
	for _, where := range []string{"this hub", "another hub"} {
		t.Run(where, func(t *testing.T) {
			h := newRBHarness(t, threeSteps, policy.Config{})
			h.script.gate("two") // never opened: only a cancel ends it
			h.run(h.rb)
			id := h.start("rb")
			eventually(t, "step two running", func() bool { return h.script.count("two") == 1 })

			on := h.rb
			if where == "another hub" {
				on = h.engine() // not running: it only changes the store
			}
			run, err := on.Stop(context.Background(), policy.ActorWeb, "10.0.0.9", id, runVersion(t, h, id))
			if err != nil {
				t.Fatal(err)
			}
			if run.Status != RunbookStopped || run.FinishedAt == nil || run.CanStop || run.CanRetry || run.CanSkip {
				t.Errorf("stopped run = %+v", run)
			}
			if s := run.Steps[1]; s.Status != stepCancelled || !strings.Contains(s.Error, "may or may not") {
				t.Errorf("step two = %+v", s)
			}
			eventually(t, "the step cancelled", func() bool {
				h.rb.mu.Lock()
				defer h.rb.mu.Unlock()
				return len(h.rb.driving) == 0
			})
			if got := h.get(id); got.Status != RunbookStopped || got.Steps[1].Status != stepCancelled {
				t.Errorf("after the cancel: %s %+v", got.Status, got.Steps[1])
			}
			if h.script.count("three") != 0 {
				t.Error("a step ran after the stop")
			}
			operatorRefusals(t, h, id, "one", "two", "three")
			// The stop, then the refused second one of operatorRefusals.
			es := h.audited(policy.RunbookStop)
			if len(es) != 2 || es[0].Decision != policy.Allow || es[0].Result != "ok" || es[0].Target != id ||
				!strings.Contains(es[1].Result, "finished") {
				t.Errorf("stop audit = %+v", es)
			}
		})
	}
}

// cancelPlugins is a plugin whose command runs until its context ends: the
// hub's plugin manager then sends the plugin the protocol's cancel.
type cancelPlugins struct {
	fakePlugins
	started, cancelled atomic.Int32
}

func (c *cancelPlugins) RunGranted(ctx context.Context, _ string, _ plugins.CommandRequest) (plugins.CommandResult, error) {
	c.started.Add(1)
	<-ctx.Done()
	if errors.Is(context.Cause(ctx), errRunStopped) {
		c.cancelled.Add(1)
	}
	return plugins.CommandResult{}, ctx.Err()
}

func TestRunbookStopCancelsAPluginCommand(t *testing.T) {
	pl := &cancelPlugins{fakePlugins: fakePlugins{classes: map[string]policy.Action{"turn_on": policy.PluginCommandSafe}}}
	h := newRBHarness(t, `id: rb
steps:
  - id: lamp
    type: action
    action: {type: plugin_command, plugin: lamp, command: turn_on}
`, policy.Config{})
	h.kinds.Actions["plugin_command"] = Actions(ActionDeps{Plugins: pl})["plugin_command"]
	h.plugins = pl
	h.rb = h.engine()
	h.run(h.rb)
	id := h.start("rb")
	eventually(t, "the command running", func() bool { return pl.started.Load() == 1 })
	if _, err := h.stop(id); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the command cancelled", func() bool { return pl.cancelled.Load() == 1 })
	if run := h.get(id); run.Status != RunbookStopped || run.Steps[0].Status != stepCancelled {
		t.Errorf("run = %s %+v", run.Status, run.Steps[0])
	}
}

func TestRunbookStopWaitingAndStoppedRuns(t *testing.T) {
	h := newRBHarness(t, `id: rb
steps:
  - id: ask
    type: prompt
    message: Name?
  - id: act
    type: action
    action: {type: script, name: act}
`, policy.Config{})
	h.run(h.rb)

	id := h.start("rb")
	h.await(id, RunbookWaiting)
	run, err := h.stop(id)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunbookStopped || run.Awaiting != "" || run.Steps[0].Status != stepCancelled {
		t.Errorf("stopped while waiting: %s awaiting %q %+v", run.Status, run.Awaiting, run.Steps[0])
	}
	operatorRefusals(t, h, id, "ask", "act")

	// Stopped at a failed step: the same.
	h2 := newRBHarness(t, threeSteps, policy.Config{})
	h2.script.failNext("two", 1)
	h2.run(h2.rb)
	id2 := h2.start("rb")
	h2.await(id2, RunbookFailed)
	if _, err := h2.rb.Stop(context.Background(), policy.ActorWeb, "x", id2, runVersion(t, h2, id2)-1); !errors.Is(err, ErrRunbookState) {
		t.Errorf("stop at an old version: %v", err)
	}
	if _, err := h2.stop(id2); err != nil {
		t.Fatal(err)
	}
	if run := h2.get(id2); run.Status != RunbookStopped || run.Steps[1].Status != stepFailed {
		t.Errorf("stopped after a failure: %s %+v", run.Status, run.Steps[1])
	}
	operatorRefusals(t, h2, id2, "two")
}

func TestRunbookStopDeniedByPolicy(t *testing.T) {
	h := newRBHarness(t, threeSteps, policy.Config{})
	h.script.failNext("two", 1)
	h.run(h.rb)
	id := h.start("rb")
	h.await(id, RunbookFailed)
	e := h.engineWith(webDenies)
	if _, err := e.Stop(context.Background(), policy.ActorWeb, "10.0.0.9", id, runVersion(t, h, id)); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("stop under a denying policy: %v", err)
	}
	if run := h.get(id); run.Status != RunbookFailed || !run.CanStop {
		t.Errorf("a denied stop changed the run: %s", run.Status)
	}
	if es := h.audited(policy.RunbookStop); len(es) != 1 || es[0].Decision != policy.Deny {
		t.Errorf("denied stop audit = %+v", es)
	}
}
