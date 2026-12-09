// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// stuckAction blocks until released, ignoring its context: an action that
// keeps a reload waiting on its run.
type stuckAction struct {
	release chan struct{}
	started chan struct{}
	once    sync.Once
}

func (*stuckAction) Describe() string      { return "never stops by itself" }
func (*stuckAction) Policy() policy.Action { return policy.AutomationLog }
func (*stuckAction) Target() Text          { return Literal("") }

func (a *stuckAction) Run(context.Context, Event) error {
	a.once.Do(func() { close(a.started) })
	<-a.release
	return nil
}

const stuckYAML = `id: stuck
triggers:
  - id: go
    type: manual
actions:
  - id: act
    type: stuck
`

// TestLocalAnswersDuringAReload: the local automations, which every agent
// stream reads on each heartbeat, are answered at once while a reload waits
// on a run that does not stop (#579), and already as the reload made them.
func TestLocalAnswersDuringAReload(t *testing.T) {
	tests := []struct {
		name string
		// keepLocal keeps the local automation in the reloaded set.
		keepLocal bool
	}{
		{name: "local automation kept", keepLocal: true},
		{name: "local automation removed", keepLocal: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			act := &stuckAction{release: make(chan struct{}), started: make(chan struct{})}
			kinds := localKinds(&fakeProbers{answer: down})
			kinds.Actions["stuck"] = func(p Params) (Action, error) { return act, p.Decode(&struct{}{}) }
			local, err := Parse("local.yaml", []byte(localDNSWatchdog), kinds)
			if err != nil {
				t.Fatal(err)
			}
			stuck, err := Parse("stuck.yaml", []byte(stuckYAML), kinds)
			if err != nil {
				t.Fatal(err)
			}
			rt := New(Config{Kinds: kinds, Policy: policy.New(&auditLog{}), Runs: &recorder{}})
			ctx, cancel := context.WithCancel(context.Background())
			rt.reconcile(ctx, []*Automation{local, stuck})
			var release sync.Once
			t.Cleanup(func() {
				release.Do(func() { close(act.release) })
				cancel()
				rt.reconcile(ctx, nil)
			})
			if err := rt.Fire(stuck.ID, "go"); err != nil {
				t.Fatal(err)
			}
			<-act.started

			var set []*Automation // the stuck automation deleted
			if tt.keepLocal {
				set = append(set, local)
			}
			reloaded := make(chan struct{})
			go func() {
				defer close(reloaded)
				rt.reconcile(ctx, set)
			}()
			time.Sleep(50 * time.Millisecond) // the reload waits on the stuck run
			select {
			case <-reloaded:
				t.Fatal("the reload did not wait for the run: the test proves nothing")
			default:
			}

			var got []*Automation
			within(t, "the local automations (heartbeat path)", 100*time.Millisecond, func() { got = rt.Local() })
			if want := len(set); len(got) != want {
				t.Fatalf("Local = %d automations, want %d", len(got), want)
			}
			if tt.keepLocal && got[0].ID != local.ID {
				t.Fatalf("Local = %s, want %s", got[0].ID, local.ID)
			}

			release.Do(func() { close(act.release) })
			within(t, "the reload", 5*time.Second, func() { <-reloaded })
			if got := rt.Local(); len(got) != len(set) {
				t.Fatalf("Local after the reload = %d automations, want %d", len(got), len(set))
			}
		})
	}
}
