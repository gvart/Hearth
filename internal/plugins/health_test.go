// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

func TestRecordHealth(t *testing.T) {
	at := time.Unix(100, 0)
	failed := fmt.Errorf("%w: cannot reach 127.0.0.1:9", ErrCommandFailed)
	for _, tc := range []struct {
		name string
		req  CommandRequest
		res  CommandResult
		err  error
		// want is the health of instance id; nil for none recorded.
		id   string
		want *InstanceHealth
	}{
		{
			"read answered",
			CommandRequest{Command: "status", Instance: "a"},
			CommandResult{Data: json.RawMessage(`{"state":"connected"}`)},
			nil,
			"a", &InstanceHealth{Status: HealthOK, Command: "status", At: at},
		},
		{
			"read answered without data",
			CommandRequest{Command: "status", Instance: "a"},
			CommandResult{Output: "ok"},
			nil,
			"a", &InstanceHealth{Status: HealthOK, Command: "status", At: at},
		},
		{
			"read failed",
			CommandRequest{Command: "status", Instance: "a"},
			CommandResult{},
			failed,
			"a", &InstanceHealth{Status: HealthError, Error: failed.Error(), Command: "status", At: at},
		},
		{
			"data names an error",
			CommandRequest{Command: "status", Instance: "a"},
			CommandResult{Data: json.RawMessage(`{"state":"error","error":"set a credential"}`)},
			nil,
			"a", &InstanceHealth{Status: HealthError, Error: "set a credential", Command: "status", At: at},
		},
		{
			"data error not a string",
			CommandRequest{Command: "status", Instance: "a"},
			CommandResult{Data: json.RawMessage(`{"error":null}`)},
			nil,
			"a", &InstanceHealth{Status: HealthOK, Command: "status", At: at},
		},
		{
			"data a list",
			CommandRequest{Command: "status", Instance: "a"},
			CommandResult{Data: json.RawMessage(`[{"error":"row"}]`)},
			nil,
			"a", &InstanceHealth{Status: HealthOK, Command: "status", At: at},
		},
		{
			"no instance is the default",
			CommandRequest{Command: "status"},
			CommandResult{},
			nil,
			DefaultInstance, &InstanceHealth{Status: HealthOK, Command: "status", At: at},
		},
		{"a write says nothing", CommandRequest{Command: "toggle", Instance: "a"}, CommandResult{}, failed, "a", nil},
		{"a device read says nothing", CommandRequest{Command: "status", Instance: "a", Device: "d"}, CommandResult{}, failed, "a", nil},
		{"a dry run says nothing", CommandRequest{Command: "status", Instance: "a", DryRun: true}, CommandResult{}, failed, "a", nil},
		{"an undeclared command says nothing", CommandRequest{Command: "nope", Instance: "a"}, CommandResult{}, failed, "a", nil},
		{"busy says nothing", CommandRequest{Command: "status", Instance: "a"}, CommandResult{}, fmt.Errorf("%w: 8 in flight", ErrBusy), "a", nil},
		{"not running says nothing", CommandRequest{Command: "status", Instance: "a"}, CommandResult{}, ErrUnavailable, "a", nil},
		{"a caller gone says nothing", CommandRequest{Command: "status", Instance: "a"}, CommandResult{}, fmt.Errorf("plugin p command status: %w", context.Canceled), "a", nil},
		{"a read with args says nothing", CommandRequest{Command: "status", Instance: "a", Args: json.RawMessage(`{"node":"n1"}`)}, CommandResult{}, failed, "a", nil},
		{"a read with args answered says nothing", CommandRequest{Command: "status", Instance: "a", Args: json.RawMessage(`{"pod":"gone"}`)}, CommandResult{Output: "ok"}, nil, "a", nil},
		{
			"empty args are no args",
			CommandRequest{Command: "status", Instance: "a", Args: json.RawMessage(` {} `)},
			CommandResult{},
			failed,
			"a", &InstanceHealth{Status: HealthError, Error: failed.Error(), Command: "status", At: at},
		},
		{
			"null args are no args",
			CommandRequest{Command: "status", Instance: "a", Args: json.RawMessage(`null`)},
			CommandResult{},
			nil,
			"a", &InstanceHealth{Status: HealthOK, Command: "status", At: at},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &plugin{
				m:   Manifest{Name: "p", Commands: []CommandSpec{{Name: "status", Class: policy.Read}, {Name: "toggle", Class: policy.Safe}}},
				now: func() time.Time { return at },
			}
			p.recordHealth(t.Context(), tc.req, tc.res, tc.err)
			got := p.healthOf(tc.id)
			switch {
			case tc.want == nil && got != nil:
				t.Errorf("health = %+v, want none", *got)
			case tc.want != nil && got == nil:
				t.Errorf("no health, want %+v", *tc.want)
			case tc.want != nil && *got != *tc.want:
				t.Errorf("health = %+v, want %+v", *got, *tc.want)
			}
		})
	}
}

// A read whose caller's ctx ended (cancelled, or past its deadline) says
// nothing of the instance, whatever error it came back with.
func TestRecordHealthCallerCtxEnded(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer stop()
	for name, ctx := range map[string]context.Context{"cancelled": canceled, "deadline": expired} {
		p := &plugin{m: Manifest{Name: "p", Commands: []CommandSpec{{Name: "status", Class: policy.Read}}}, now: time.Now}
		p.recordHealth(ctx, CommandRequest{Command: "status", Instance: "a"}, CommandResult{}, fmt.Errorf("plugin p command status: no reply within 30s"))
		if got := p.healthOf("a"); got != nil {
			t.Errorf("%s: health = %+v, want none", name, *got)
		}
	}
}

// The last read of each instance is its health, in the plugin's status, and
// a later read that answers replaces it.
func TestInstanceHealthInStatus(t *testing.T) {
	r := newRing(map[string]string{PlacementKey("placed", "a"): "A", PlacementKey("placed", "b"): "A"}, "A")
	a, _ := startPlaced(t, "A", r, &link{to: map[string]*Manager{}})
	man := placedManifest(t)
	man.Commands = append(man.Commands, CommandSpec{Name: "status", Class: policy.Read})
	a.Reconcile([]Manifest{man})
	waitFor(t, "running", func() bool { return runningHere(a, "placed") != nil })

	health := func() map[string]*InstanceHealth {
		out := map[string]*InstanceHealth{}
		for _, s := range a.Plugins() {
			if s.Name == "placed" {
				for _, in := range s.Instances {
					out[in.ID] = in.Health
				}
			}
		}
		return out
	}
	if h := health(); h["a"] != nil || h["b"] != nil {
		t.Fatalf("health before any read = %+v, want none", h)
	}
	for _, id := range []string{"a", "b"} {
		if _, err := a.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "status", Instance: id}); err != nil {
			t.Fatalf("status %s: %v", id, err)
		}
	}
	h := health()
	if h["a"] == nil || h["a"].Status != HealthOK {
		t.Errorf("a = %+v, want ok", h["a"])
	}
	if h["b"] == nil || h["b"].Status != HealthError || h["b"].Error != "no credential" {
		t.Errorf("b = %+v, want the error its status named", h["b"])
	}
	// A failed read of a replaces its ok.
	if _, err := a.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "fail", Instance: "a"}); err == nil {
		t.Fatal("fail answered")
	}
	if got := health()["a"]; got == nil || got.Status != HealthError || got.Command != "fail" {
		t.Errorf("a after a failed read = %+v, want error from fail", got)
	}
}
