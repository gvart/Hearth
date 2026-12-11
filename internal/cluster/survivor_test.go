// SPDX-License-Identifier: AGPL-3.0-only

package cluster

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// Two hubs, one down (#587): the survivor keeps writing critical rows alone
// and hints them; three or more holders keep W = 2.

func appendAudit(ctx context.Context, m *apMember, id string) error {
	_, err := m.st.Audit().Append(ctx, store.AuditEntry{
		TS: time.Now(), ActorKind: "web", ActorID: id, Action: "admin.reauth", Decision: "allow", Result: "ok",
	})
	return err
}

func localAuditCount(t *testing.T, m *apMember) int64 {
	t.Helper()
	rows, err := m.st.ReadLocal(t.Context(), `SELECT count(*) FROM audit_log`, nil)
	if err != nil {
		t.Fatal(err)
	}
	return rows.Vals[0][0].(int64)
}

func setCrashed(an *apNet, id string, crashed bool) {
	an.mu.Lock()
	an.crashed[id] = crashed
	an.mu.Unlock()
	an.dropConns()
}

func TestWriteQuorum(t *testing.T) {
	for _, tc := range []struct {
		critical   bool
		n, holders int
		want       int
	}{
		{false, 2, 5, 1},
		{true, 1, 1, 1},
		{true, 2, 2, 1}, // two hubs: the survivor writes alone
		{true, 2, 3, 2},
		{true, 3, 3, 2},
		{true, 2, 10, 2},
	} {
		if got := writeQuorum(tc.critical, tc.n, tc.holders); got != tc.want {
			t.Errorf("writeQuorum(%v, %d, %d) = %d, want %d", tc.critical, tc.n, tc.holders, got, tc.want)
		}
	}
}

// TestTwoHubSurvivorWritesCriticalRows: with one of two hubs down, or dead
// as the write goes (gossip still has it alive), an audit entry (sharded)
// and a device ceiling (global) are written on the survivor, hinted, and
// reach the other hub once it is back.
func TestTwoHubSurvivorWritesCriticalRows(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(an *apNet, down bool)
	}{
		{"down", func(an *apNet, down bool) { an.setDown("b", down) }},
		{"dies during the write", func(an *apNet, down bool) {
			setCrashed(an, "b", down)
			if !down {
				// Back: a's suspicion of it (markSuspect) would pass in time.
				r := an.m("a").rep
				r.suspectMu.Lock()
				delete(r.suspect, "b")
				r.suspectMu.Unlock()
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			an := newAPNet(t, 0, "a", "b")
			tc.fail(an, true)
			if err := appendAudit(ctx, an.m("a"), "survivor"); err != nil {
				t.Fatalf("audit on the survivor: %v", err)
			}
			if err := an.m("a").st.DeviceCeilings().Set(ctx, "pi", []byte(`{"terminal":false}`), "user/admin", time.Now()); err != nil {
				t.Fatalf("global critical write on the survivor: %v", err)
			}
			if n := localAuditCount(t, an.m("a")); n != 1 {
				t.Fatalf("survivor holds %d audit entries, want 1", n)
			}
			if n, _ := an.m("a").hints.Count(ctx, "b"); n == 0 {
				t.Fatal("no hint kept for the hub that is down")
			}
			if n := localAuditCount(t, an.m("b")); n != 0 {
				t.Fatalf("b took %d entries while down", n)
			}
			tc.fail(an, false)
			an.m("a").rep.deliverHints(ctx)
			if n := localAuditCount(t, an.m("b")); n != 1 {
				t.Errorf("b holds %d audit entries after the hints, want 1", n)
			}
			if got := localCeiling(t, an.m("b")); got == "" {
				t.Error("the ceiling did not reach b")
			}
			if n, _ := an.m("a").hints.Count(ctx, "b"); n != 0 {
				t.Errorf("%d hints left after delivery", n)
			}
		})
	}
}

// TestThreeHubsKeepTheirQuorum: three or more holders still need two
// copies of a critical row, sharded or global.
func TestThreeHubsKeepTheirQuorum(t *testing.T) {
	for _, n := range []int{0, 2, 3} {
		ctx := t.Context()
		an := newAPNet(t, n, "a", "b", "c")
		an.setDown("b", true)
		an.setDown("c", true)
		if err := appendAudit(ctx, an.m("a"), "alone"); !errors.Is(err, store.ErrUnavailable) {
			t.Errorf("replicas %d, 1 of 3 up: audit err = %v, want ErrUnavailable", n, err)
		}
		if err := an.m("a").st.DeviceCeilings().Set(ctx, "pi", []byte(`{}`), "user/admin", time.Now()); !errors.Is(err, store.ErrUnavailable) {
			t.Errorf("replicas %d, 1 of 3 up: global err = %v, want ErrUnavailable", n, err)
		}
		if c := localAuditCount(t, an.m("a")); c != 0 {
			t.Errorf("replicas %d: a refused audit entry was written", n)
		}
		// Two of three up: written.
		an.setDown("b", false)
		if err := appendAudit(ctx, an.m("a"), "two"); err != nil {
			t.Errorf("replicas %d, 2 of 3 up: %v", n, err)
		}
	}
}

// TestSeekingSurvivorRefusesCriticalWrites: a hub that has not found its
// cluster yet (started with a peer it cannot reach) still refuses critical
// writes, two hubs or not, so a stale restarted hub is not the sole writer.
func TestSeekingSurvivorRefusesCriticalWrites(t *testing.T) {
	ctx := t.Context()
	an := newAPNet(t, 0, "a", "b")
	an.setDown("b", true)
	an.m("a").rep.seeking.Store(true)
	// view() clears seeking only on a live peer; b is down.
	if err := appendAudit(ctx, an.m("a"), "seeking"); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("audit while seeking: %v, want ErrUnavailable", err)
	}
	if c := localAuditCount(t, an.m("a")); c != 0 {
		t.Error("a refused audit entry was written")
	}
}

// TestTwoHubPartitionHeals: both hubs up but cut off from each other each
// write audit entries alone; once the split heals, the hints and
// anti-entropy give both every entry (the log is append-only: nothing is
// overwritten).
func TestTwoHubPartitionHeals(t *testing.T) {
	ctx := t.Context()
	an := newAPNet(t, 0, "a", "b")
	an.split([]string{"a"}, []string{"b"}, true)
	for i := range 4 {
		side := an.m("a")
		if i%2 == 1 {
			side = an.m("b")
		}
		if err := appendAudit(ctx, side, side.id); err != nil {
			t.Fatalf("audit on %s during the split: %v", side.id, err)
		}
	}
	if a, b := localAuditCount(t, an.m("a")), localAuditCount(t, an.m("b")); a != 2 || b != 2 {
		t.Fatalf("during the split a holds %d, b %d entries, want 2 each", a, b)
	}
	an.split([]string{"a"}, []string{"b"}, false)
	for _, id := range []string{"a", "b"} {
		an.m(id).rep.deliverHints(ctx)
	}
	for _, id := range []string{"a", "b"} {
		an.m(id).rep.antiEntropy(ctx)
	}
	for _, id := range []string{"a", "b"} {
		if n := localAuditCount(t, an.m(id)); n != 4 {
			t.Errorf("%s holds %d audit entries after the heal, want 4", id, n)
		}
	}
}

// TestTwoHubSurvivorPolicy: on the survivor of two hubs the policy engine
// audits and runs a safe action (a re-auth) and, isolated, refuses a
// dangerous one (a plugin start) with its denial audited; a survivor that
// cannot write its audit entry runs nothing.
func TestTwoHubSurvivorPolicy(t *testing.T) {
	ctx := t.Context()
	an := newAPNet(t, 0, "a", "b")
	an.setDown("b", true)
	e := policy.New(an.m("a").st.Audit())
	var isolated bool
	e.FailClosedWhen(func() bool { return isolated })
	reauth := policy.Request{ActorKind: policy.ActorWeb, ActorID: "192.0.2.1", Action: policy.AdminReauth, Target: "admin"}
	start := policy.Request{ActorKind: policy.ActorHub, ActorID: "a", Action: policy.PluginStart, Target: "demo"}
	for _, tc := range []struct {
		name     string
		isolated bool
		seeking  bool
		req      policy.Request
		ran      bool
		entries  int64 // audit entries written by the action
	}{
		{"re-auth on the survivor", false, false, reauth, true, 1},
		{"plugin start before 60 s alone", false, false, start, true, 1},
		{"plugin start once isolated", true, false, start, false, 1},
		{"re-auth once isolated", true, false, reauth, true, 1},
		{"no audit entry, no action", false, true, reauth, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolated = tc.isolated
			an.m("a").rep.seeking.Store(tc.seeking)
			defer an.m("a").rep.seeking.Store(false)
			before := localAuditCount(t, an.m("a"))
			ran := false
			err := e.Do(ctx, tc.req, func(context.Context) error { ran = true; return nil })
			if ran != tc.ran {
				t.Fatalf("ran = %v, want %v (err %v)", ran, tc.ran, err)
			}
			if tc.isolated && !tc.ran && !errors.Is(err, policy.ErrDenied) {
				t.Errorf("err = %v, want a denial", err)
			}
			if tc.seeking && err == nil {
				t.Error("an action without its audit entry succeeded")
			}
			if got := localAuditCount(t, an.m("a")) - before; got < tc.entries || (tc.entries == 0 && got != 0) {
				t.Errorf("%d audit entries written, want %d", got, tc.entries)
			}
		})
	}
}

// TestTwoRealHubsOneStops: two hubs on real gossip; one stops. The one left
// writes its audit entries, and it counts as isolated once it has reached no
// other member for IsolationBound, a stopped peer included: the isolated
// floor applies to it unchanged (#587).
func TestTwoRealHubsOneStops(t *testing.T) {
	ctx := t.Context()
	c := newAPTestCluster(t, 2,
		apSpec{"a", storageMaster, storageMaster},
		apSpec{"b", storageMaster, storageMaster},
	)
	a := c["a"]
	c["b"].stop()
	waitUntil(t, 15*time.Second, "an audit entry on a with b stopped", func() bool {
		_, err := a.st.Audit().Append(ctx, store.AuditEntry{
			TS: time.Now(), ActorKind: "web", ActorID: "192.0.2.1", Action: "admin.reauth", Decision: "allow", Result: "ok",
		})
		return err == nil
	})
	iso := a.node.isolated
	if iso.Isolated() {
		t.Fatal("isolated right after the stop")
	}
	iso.Now = func() time.Time { return time.Now().Add(IsolationBound + time.Second) }
	if !iso.Isolated() {
		t.Error("not isolated after IsolationBound alone: the floor would not apply")
	}
}

// TestTwoHoldersOfThreeHubs: the rule counts the members that hold a row,
// not the hubs. Of three hubs with one off the ring (left: a doesn't count
// it) the two left are two holders; with a master that stores nothing, the
// two storage members are the sharded rows' holders, while the global rows
// have three and keep W = 2.
func TestTwoHoldersOfThreeHubs(t *testing.T) {
	ctx := t.Context()
	t.Run("one left, one down", func(t *testing.T) {
		an := newAPNet(t, 0, "a", "b", "c")
		an.mu.Lock()
		an.unknown[[2]string{"a", "c"}] = true
		an.mu.Unlock()
		an.setDown("b", true)
		if err := appendAudit(ctx, an.m("a"), "a"); err != nil {
			t.Fatalf("audit with c off the ring and b down: %v", err)
		}
	})
	t.Run("master that stores nothing", func(t *testing.T) {
		an := newAPNet(t, 0, "a", "b", "m")
		an.mu.Lock()
		an.roles["m"] = masterOnly
		an.mu.Unlock()
		an.m("m").rep.SetLocal(false, false)
		an.setDown("b", true)
		if err := appendAudit(ctx, an.m("a"), "a"); err != nil {
			t.Fatalf("sharded audit with b down: %v", err)
		}
		set := func() error {
			return an.m("a").st.DeviceCeilings().Set(ctx, "pi", []byte(`{}`), "user/admin", time.Now())
		}
		if err := set(); err != nil {
			t.Fatalf("global write with m taking the second copy: %v", err)
		}
		an.setDown("m", true)
		if err := set(); !errors.Is(err, store.ErrUnavailable) {
			t.Fatalf("global write with 1 of 3 holders: %v, want ErrUnavailable", err)
		}
	})
}
