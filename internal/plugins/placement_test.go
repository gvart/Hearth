// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// ring is a fake ring of masters: owners by placement key, and the live
// masters.
type ring struct {
	mu     sync.Mutex
	owners map[string]string
	live   map[string]bool
}

func newRing(owners map[string]string, live ...string) *ring {
	r := &ring{owners: owners, live: map[string]bool{}}
	for _, l := range live {
		r.live[l] = true
	}
	return r
}

func (r *ring) set(key, owner string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.owners[key] = owner
}

func (r *ring) kill(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.live, id)
}

// on is r as master self sees it.
func (r *ring) on(self string) Placement { return ringView{r: r, self: self} }

type ringView struct {
	r    *ring
	self string
}

func (v ringView) Self() string { return v.self }
func (v ringView) Owner(key string) string {
	v.r.mu.Lock()
	defer v.r.mu.Unlock()
	return v.r.owners[key]
}

func (v ringView) Live(id string) bool {
	v.r.mu.Lock()
	defer v.r.mu.Unlock()
	return v.r.live[id]
}

// link forwards commands to the managers of other masters, as the masters'
// link would, and records what it sent.
type link struct {
	mu   sync.Mutex
	to   map[string]*Manager
	sent []Forwarded
}

func (l *link) ForwardCommand(ctx context.Context, master string, f Forwarded) (CommandResult, error) {
	l.mu.Lock()
	l.sent = append(l.sent, f)
	m := l.to[master]
	l.mu.Unlock()
	if m == nil {
		return CommandResult{}, ErrUnavailable
	}
	return m.RunForwarded(ctx, f)
}

// placedManifest is a protocol 2 helper plugin with instances a and b.
func placedManifest(t *testing.T) Manifest {
	t.Helper()
	m := helperManifest(t, "placed", "v2")
	m.Protocol = 2
	m.Instances = []RunInstance{{ID: "a", Settings: json.RawMessage(`{}`)}, {ID: "b", Settings: json.RawMessage(`{}`)}}
	return m
}

// startPlaced runs a manager on master self of r, forwarding through l.
func startPlaced(t *testing.T, self string, r *ring, l *link) (*Manager, *memAudit) {
	t.Helper()
	audit := &memAudit{}
	m, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: fastOptions,
		Placement: r.on(self), Forwarder: l,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = m.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	l.mu.Lock()
	l.to[self] = m
	l.mu.Unlock()
	return m, audit
}

func runningHere(m *Manager, name string) []string {
	p := m.find(name)
	if p == nil || p.status().State != StateRunning {
		return nil
	}
	var ids []string
	for _, in := range p.m.Instances {
		ids = append(ids, in.ID)
	}
	return ids
}

func TestPlacementRunsOwnedInstancesOnly(t *testing.T) {
	r := newRing(map[string]string{PlacementKey("placed", "a"): "A", PlacementKey("placed", "b"): "B"}, "A", "B")
	l := &link{to: map[string]*Manager{}}
	a, _ := startPlaced(t, "A", r, l)
	b, _ := startPlaced(t, "B", r, l)
	man := placedManifest(t)
	for _, m := range []*Manager{a, b} {
		if errs := m.Reconcile([]Manifest{man}); len(errs) > 0 {
			t.Fatal(errs)
		}
	}
	waitFor(t, "a on A, b on B", func() bool {
		return slices.Equal(runningHere(a, "placed"), []string{"a"}) && slices.Equal(runningHere(b, "placed"), []string{"b"})
	})
	got := status(a, "placed").Instances
	want := []InstanceStatus{{ID: "a", Master: "A", Here: true}, {ID: "b", Master: "B"}}
	if !slices.Equal(got, want) {
		t.Errorf("instances on A = %+v, want %+v", got, want)
	}
	// Every instance is given back to a sync, not only those run here.
	if run := a.Running(); len(run) != 1 || len(run[0].Instances) != 2 {
		t.Errorf("Running = %+v, want the manifest with both instances", run)
	}
}

func TestPlacementNoInstanceRunsOnOneMaster(t *testing.T) {
	r := newRing(map[string]string{PlacementKey("placed", DefaultInstance): "B"}, "A", "B")
	l := &link{to: map[string]*Manager{}}
	a, _ := startPlaced(t, "A", r, l)
	b, _ := startPlaced(t, "B", r, l)
	man := placedManifest(t)
	man.Instances = nil
	a.Reconcile([]Manifest{man})
	b.Reconcile([]Manifest{man})
	waitFor(t, "running on B", func() bool { return status(b, "placed").State == StateRunning })
	if s := status(a, "placed"); s.State != StateElsewhere {
		t.Errorf("on A: state %s, want %s", s.State, StateElsewhere)
	}
	// A command for no instance goes where the plugin runs.
	res, err := a.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "fail"})
	if !errors.Is(err, ErrCommandFailed) {
		t.Fatalf("command on A = %+v, %v; want the plugin's failure, from B", res, err)
	}
}

// A command for no instance goes to the same master whichever master is
// asked: the only instance's; with more than one, it is refused before any
// decision.
func TestPlacementNoInstanceCommand(t *testing.T) {
	r := newRing(map[string]string{PlacementKey("placed", "a"): "A", PlacementKey("placed", "b"): "B"}, "A", "B")
	l := &link{to: map[string]*Manager{}}
	a, auditA := startPlaced(t, "A", r, l)
	b, _ := startPlaced(t, "B", r, l)
	man := placedManifest(t)
	a.Reconcile([]Manifest{man})
	b.Reconcile([]Manifest{man})
	waitFor(t, "both running", func() bool { return runningHere(a, "placed") != nil && runningHere(b, "placed") != nil })
	for _, m := range []*Manager{a, b} {
		if _, err := m.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "toggle"}); !errors.Is(err, ErrBadRequest) {
			t.Errorf("a command for no instance of two = %v, want ErrBadRequest", err)
		}
	}
	if got := auditA.find(string(policy.PluginCommandSafe), policy.Allow); len(got) != 0 {
		t.Errorf("a refused command was decided: %+v", got)
	}
	// With one instance, b on B: A forwards it there.
	one := placedManifest(t)
	one.Instances = one.Instances[1:]
	a.Reconcile([]Manifest{one})
	b.Reconcile([]Manifest{one})
	waitFor(t, "b only, on B", func() bool { return slices.Equal(runningHere(b, "placed"), []string{"b"}) })
	sent := len(l.sent)
	if res, err := a.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "toggle"}); err != nil || len(l.sent) != sent+1 {
		t.Errorf("a command for no instance of one, on A = %+v, %v, forwarded %d; want it forwarded to B", res, err, len(l.sent)-sent)
	}
}

func TestPlacementForwardsCommands(t *testing.T) {
	r := newRing(map[string]string{PlacementKey("placed", "a"): "A", PlacementKey("placed", "b"): "B"}, "A", "B")
	l := &link{to: map[string]*Manager{}}
	a, auditA := startPlaced(t, "A", r, l)
	b, auditB := startPlaced(t, "B", r, l)
	man := placedManifest(t)
	a.Reconcile([]Manifest{man})
	b.Reconcile([]Manifest{man})
	waitFor(t, "both running", func() bool { return runningHere(a, "placed") != nil && runningHere(b, "placed") != nil })

	res, err := a.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "toggle", Instance: "b"})
	if err != nil || res.Output != "toggle b" {
		t.Fatalf("command for b on A = %+v, %v; want B's answer", res, err)
	}
	// Decided and audited on A, which names B; B ran it without a decision.
	allowed := auditA.find(string(policy.PluginCommandSafe), policy.Allow)
	if len(allowed) != 2 || !strings.Contains(string(allowed[0].Detail), `"master":"B"`) {
		t.Errorf("A's audit = %+v, want the command, started and done, naming master B", allowed)
	}
	if got := auditB.find(string(policy.PluginCommandSafe), policy.Allow); len(got) != 0 {
		t.Errorf("B audited the forwarded command again: %+v", got)
	}
	if len(l.sent) != 1 || l.sent[0].Class != policy.Safe || l.sent[0].Digest != releaseDigest(man) {
		t.Errorf("forwarded %+v", l.sent)
	}
	// Its own instance runs on A, not forwarded.
	if res, err := a.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "toggle", Instance: "a"}); err != nil || res.Output != "toggle a" {
		t.Errorf("command for a on A = %+v, %v", res, err)
	}
	if len(l.sent) != 1 {
		t.Errorf("a command for a local instance was forwarded")
	}
	// An automation's command, granted by its own decision, forwards too.
	action, _ := a.CommandPolicy("placed", "toggle")
	pol := policy.NewWithConfig(&memAudit{}, nil, policy.Config{})
	var res2 CommandResult
	err = pol.Do(t.Context(), policy.Request{ActorKind: policy.ActorAutomation, ActorID: "a", Action: action}, func(ctx context.Context) error {
		var err error
		res2, err = a.RunGranted(ctx, "placed", CommandRequest{Command: "toggle", Instance: "b"})
		return err
	})
	if err != nil || res2.Output != "toggle b" {
		t.Errorf("RunGranted for b on A = %+v, %v", res2, err)
	}
	// A denied command is never forwarded.
	sent := len(l.sent)
	if _, err := a.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "nope", Instance: "b"}); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("undeclared command: %v, want denied", err)
	}
	if len(l.sent) != sent {
		t.Error("a denied command was forwarded")
	}
}

func TestPlacementFailoverMovesInstance(t *testing.T) {
	r := newRing(map[string]string{PlacementKey("placed", "a"): "A", PlacementKey("placed", "b"): "B"}, "A", "B")
	l := &link{to: map[string]*Manager{}}
	a, _ := startPlaced(t, "A", r, l)
	man := placedManifest(t)
	a.Reconcile([]Manifest{man})
	waitFor(t, "a on A", func() bool { return slices.Equal(runningHere(a, "placed"), []string{"a"}) })

	// B dies: the ring gives b to A, and the next sync starts it here.
	r.kill("B")
	if _, err := a.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "toggle", Instance: "b"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("command for b while its master is dead = %v, want unavailable", err)
	}
	r.set(PlacementKey("placed", "b"), "A")
	a.Reconcile(a.Running())
	waitFor(t, "a and b on A", func() bool { return slices.Equal(runningHere(a, "placed"), []string{"a", "b"}) })
	if res, err := a.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "toggle", Instance: "b"}); err != nil || res.Output != "toggle b" {
		t.Errorf("command for b after failover = %+v, %v", res, err)
	}
	if s := status(a, "placed").Instances; !slices.Equal(s, []InstanceStatus{{ID: "a", Master: "A", Here: true}, {ID: "b", Master: "A", Here: true}}) {
		t.Errorf("instances = %+v", s)
	}
}

func TestPlacementForwardToNonMasterRefused(t *testing.T) {
	// b's owner is not a live master: never sent.
	r := newRing(map[string]string{PlacementKey("placed", "a"): "A", PlacementKey("placed", "b"): "X"}, "A")
	l := &link{to: map[string]*Manager{}}
	a, audit := startPlaced(t, "A", r, l)
	a.Reconcile([]Manifest{placedManifest(t)})
	waitFor(t, "a on A", func() bool { return runningHere(a, "placed") != nil })
	_, err := a.Command(t.Context(), policy.ActorWeb, "admin", "placed", CommandRequest{Command: "toggle", Instance: "b"})
	if !errors.Is(err, ErrUnavailable) || len(l.sent) != 0 {
		t.Errorf("command for an instance of a dead master: %v, sent %+v", err, l.sent)
	}
	if got := audit.find(string(policy.PluginCommandSafe), policy.Allow); len(got) != 0 {
		t.Errorf("audited as allowed: %+v", got)
	}
}

func TestRunForwardedRefuses(t *testing.T) {
	r := newRing(map[string]string{PlacementKey("placed", "a"): "A", PlacementKey("placed", "b"): "B"}, "A", "B")
	l := &link{to: map[string]*Manager{}}
	a, _ := startPlaced(t, "A", r, l)
	man := placedManifest(t)
	a.Reconcile([]Manifest{man})
	waitFor(t, "a on A", func() bool { return runningHere(a, "placed") != nil })
	digest := releaseDigest(man)
	for _, tc := range []struct {
		name string
		f    Forwarded
		want error
	}{
		{"ok", Forwarded{Plugin: "placed", Request: CommandRequest{Command: "toggle", Instance: "a"}, Class: policy.Safe, Digest: digest}, nil},
		{"no such plugin", Forwarded{Plugin: "other", Request: CommandRequest{Command: "toggle"}, Class: policy.Safe, Digest: digest}, ErrNotHere},
		{"instance elsewhere", Forwarded{Plugin: "placed", Request: CommandRequest{Command: "toggle", Instance: "b"}, Class: policy.Safe, Digest: digest}, ErrNotHere},
		{"lower class", Forwarded{Plugin: "placed", Request: CommandRequest{Command: "wipe", Instance: "a"}, Class: policy.Read, Digest: digest}, policy.ErrDenied},
		{"undeclared", Forwarded{Plugin: "placed", Request: CommandRequest{Command: "nope", Instance: "a"}, Class: policy.Read, Digest: digest}, policy.ErrDenied},
		{"other release", Forwarded{Plugin: "placed", Request: CommandRequest{Command: "toggle", Instance: "a"}, Class: policy.Safe, Digest: "x"}, ErrNotHere},
		{"bad request", Forwarded{Plugin: "placed", Request: CommandRequest{Command: "../x"}, Class: policy.Safe, Digest: digest}, ErrBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.RunForwarded(t.Context(), tc.f)
			if (tc.want == nil && err != nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Errorf("RunForwarded = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestMergeRemote(t *testing.T) {
	at := time.Unix(100, 0)
	local := []Status{
		{
			Name: "p", Version: "1", State: StateRunning, Devices: []Device{{ID: "d1"}},
			Instances: []InstanceStatus{{ID: "a", Master: "A", Here: true}, {ID: "b", Master: "B"}},
		},
		{
			Name: "q", Version: "1", State: StateElsewhere, Devices: []Device{},
			Instances: []InstanceStatus{{ID: DefaultInstance, Master: "C"}},
		},
		{Name: "v1", Version: "1", State: StateRunning},
	}
	remote := map[string][]Status{
		"B": {{
			Name: "p", Version: "1", State: StateRestarting, Devices: []Device{{ID: "d1"}, {ID: "d2"}},
			// B's word on b, and what it says of a (which A runs): ignored.
			Instances: []InstanceStatus{
				{ID: "a", Master: "A", Health: &InstanceHealth{Status: HealthOK}},
				{ID: "b", Master: "B", Here: true, Health: &InstanceHealth{Status: HealthError, Error: "boom"}},
			},
		}},
		"C": {
			{Name: "q", Version: "1", State: StateRunning, StartedAt: &at, Devices: []Device{{ID: "q1"}}},
			// Not placed on C: ignored.
			{Name: "v1", Version: "1", State: StateStopped, Devices: []Device{{ID: "x"}}},
		},
	}
	if got := RemoteMasters(local); !slices.Equal(got, []string{"B", "C"}) {
		t.Errorf("RemoteMasters = %v", got)
	}
	out := MergeRemote(local, remote)
	if out[0].State != StateRunning || len(out[0].Devices) != 2 {
		t.Errorf("p = %+v: want its own state and both devices", out[0])
	}
	if out[1].State != StateRunning || out[1].StartedAt == nil || len(out[1].Devices) != 1 {
		t.Errorf("q = %+v: want C's state and device", out[1])
	}
	if out[2].State != StateRunning || len(out[2].Devices) != 0 {
		t.Errorf("v1 = %+v: want it untouched", out[2])
	}
	if h := out[0].Instances[1].Health; h == nil || h.Error != "boom" {
		t.Errorf("b's health = %+v, want B's", h)
	}
	if h := out[0].Instances[0].Health; h != nil {
		t.Errorf("a's health = %+v, want none: only A says", h)
	}
	if local[0].Instances[1].Health != nil {
		t.Error("MergeRemote changed the list it was given")
	}
}

// A notification for a notifier instance another master runs: one a
// notifier sent, or that goes back to its sender, is refused before it is
// forwarded; another plugin's is forwarded and delivered there. The
// forwarded request does not carry its sender: the kind rule each master
// enforces (prepareNotify) is what keeps a notifier from sending there.
func TestPlacementNotifyForwarded(t *testing.T) {
	r := newRing(map[string]string{PlacementKey("placed", "a"): "A", PlacementKey("placed", "b"): "B"}, "A", "B")
	l := &link{to: map[string]*Manager{}}
	a, _ := startPlaced(t, "A", r, l)
	b, _ := startPlaced(t, "B", r, l)
	man := placedManifest(t)
	man.Kinds = []string{PluginKindNotifier}
	a.Reconcile([]Manifest{man})
	b.Reconcile([]Manifest{man})
	waitFor(t, "b on B", func() bool { return slices.Equal(runningHere(b, "placed"), []string{"b"}) })
	ctx := t.Context()
	for name, sctx := range map[string]context.Context{
		"from a notifier":    sentBy(ctx, "gotify", true),
		"back to its sender": sentBy(ctx, "placed", false),
	} {
		if err := a.Notify(sctx, "placed", "b", Notification{Body: "loop"}); !errors.Is(err, ErrNotifyFromPlugin) {
			t.Errorf("%s: %v, want ErrNotifyFromPlugin", name, err)
		}
	}
	if len(l.sent) != 0 {
		t.Fatalf("a refused notification was forwarded: %+v", l.sent)
	}
	if err := a.Notify(sentBy(ctx, "beszel", false), "placed", "b", Notification{Body: "disk full"}); err != nil {
		t.Fatalf("an integration plugin's notification through B: %v", err)
	}
	if len(l.sent) != 1 || l.sent[0].Kind != typeNotify || l.sent[0].Request.Instance != "b" {
		t.Errorf("forwarded %+v, want the notify to b", l.sent)
	}
}
