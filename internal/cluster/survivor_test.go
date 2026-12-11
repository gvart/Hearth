// SPDX-License-Identifier: AGPL-3.0-only

package cluster

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/pki"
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
		critical             bool
		n, holders, everyone int
		want                 int
	}{
		{false, 2, 5, 5, 1},
		{true, 1, 1, 1, 1},
		{true, 2, 2, 2, 1}, // two hubs: the survivor writes alone
		{true, 2, 2, 3, 2}, // a third member, holding none of the row: W = 2
		{true, 2, 3, 3, 2},
		{true, 3, 3, 3, 2},
		{true, 2, 10, 10, 2},
	} {
		if got := writeQuorum(tc.critical, tc.n, tc.holders, tc.everyone); got != tc.want {
			t.Errorf("writeQuorum(%v, %d, %d, %d) = %d, want %d", tc.critical, tc.n, tc.holders, tc.everyone, got, tc.want)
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

// cuttableDial dials normally until cut, then refuses, and cut closes every
// connection it made: to the other end, the member crashed (no leave).
type cuttableDial struct {
	mu    sync.Mutex
	cut   bool
	conns []net.Conn
}

func (d *cuttableDial) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cut {
		return nil, fmt.Errorf("dial %s: cut", addr)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
	if err == nil {
		d.conns = append(d.conns, conn)
	}
	return conn, err
}

func (d *cuttableDial) cutAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cut = true
	for _, c := range d.conns {
		_ = c.Close()
	}
}

// TestTwoRealHubsOneStops: two hubs on real gossip; one stops cleanly (off
// the ring: it wrote at N = 1 before #587 too) or crashes (no leave: seen
// dead, still on the ring, so W = 1 is what lets the survivor write). The
// one left writes its audit entries, and it counts as isolated once it has
// reached no other member for IsolationBound: the isolated floor applies to
// it unchanged (#587).
func TestTwoRealHubsOneStops(t *testing.T) {
	for _, crash := range []bool{false, true} {
		t.Run(map[bool]string{false: "clean stop", true: "crash"}[crash], func(t *testing.T) {
			ctx := t.Context()
			ca, err := pki.LoadOrCreateCA(t.TempDir(), time.Now())
			if err != nil {
				t.Fatal(err)
			}
			dials := map[string]*cuttableDial{}
			c := map[string]*apTestNode{}
			seed := ""
			for _, id := range []string{"a", "b"} {
				tn := prepareAPTestNode(t, ca, apSpec{id, storageMaster, storageMaster})
				dials[id] = &cuttableDial{}
				tn.dial = dials[id].dial
				tn.start(t, 2, seed)
				if seed == "" {
					seed = tn.addr
				}
				c[id] = tn
			}
			for _, tn := range c {
				waitUntil(t, 10*time.Second, tn.id+" to see every member", func() bool {
					alive := 0
					for _, m := range tn.node.Membership().Members() {
						if m.State == MemberAlive {
							alive++
						}
					}
					return alive == len(c)
				})
			}
			a := c["a"]
			if crash {
				dials["a"].cutAll()
				dials["b"].cutAll()
				waitUntil(t, 15*time.Second, "a to see b dead", func() bool {
					return c["b"].memberOn(a).State == MemberDead
				})
			} else {
				c["b"].stop()
			}
			waitUntil(t, 15*time.Second, "an audit entry on a with b gone", func() bool {
				_, err := a.st.Audit().Append(ctx, store.AuditEntry{
					TS: time.Now(), ActorKind: "web", ActorID: "192.0.2.1", Action: "admin.reauth", Decision: "allow", Result: "ok",
				})
				return err == nil
			})
			if crash {
				if got := a.node.rep.view().ring.Size(); got != 2 {
					t.Errorf("ring of %d after the crash, want 2: a crashed member stays on it", got)
				}
			}
			iso := a.node.isolated
			if iso.Isolated() {
				t.Fatal("isolated right after b went")
			}
			iso.Now = func() time.Time { return time.Now().Add(IsolationBound + time.Second) }
			if !iso.Isolated() {
				t.Error("not isolated after IsolationBound alone: the floor would not apply")
			}
		})
	}
}

// TestTwoHoldersOfThreeHubs: W = 1 needs a cluster of at most two members.
// Of three hubs with one off the ring (left: a doesn't count it) the two
// left write alone; with a master that stores nothing, the third member
// keeps W = 2 for every row, sharded ones included: a survivor that reaches
// it is never isolated, so it must not write alone either.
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
		if err := appendAudit(ctx, an.m("a"), "a"); !errors.Is(err, store.ErrUnavailable) {
			t.Fatalf("sharded audit with b down and m live: %v, want ErrUnavailable", err)
		}
		if n := localAuditCount(t, an.m("a")); n != 0 {
			t.Errorf("a refused audit entry was written")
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

// TestTwoHubSplitEnrollment: in a split of two hubs, an enrollment or join
// token is used once only, by its owner: the owner writes the use alone
// (W = 1), the other side refuses it naming the owner, and after the heal
// the token is spent on both. A device's revocation taken on one side wins
// over the other side's copy on the heal (deny wins).
func TestTwoHubSplitEnrollment(t *testing.T) {
	exp := time.Now().Add(time.Hour)
	heal := func(an *apNet) {
		an.split([]string{"hub-a"}, []string{"hub-b"}, false)
		for _, id := range []string{"hub-a", "hub-b"} {
			an.m(id).rep.deliverHints(t.Context())
		}
		for _, id := range []string{"hub-a", "hub-b"} {
			an.m(id).rep.antiEntropy(t.Context())
		}
	}
	notOwner := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, store.ErrNotOwner) || !strings.Contains(err.Error(), "hub-a") {
			t.Fatalf("use on hub-b: %v, want ErrNotOwner naming hub-a", err)
		}
	}
	t.Run("enrollment token", func(t *testing.T) {
		ctx := t.Context()
		an := newAPNet(t, 0, "hub-a", "hub-b")
		if err := an.m("hub-a").st.Tokens().Create(ctx, "enroll", nil, exp); err != nil {
			t.Fatal(err)
		}
		an.split([]string{"hub-a"}, []string{"hub-b"}, true)
		if _, err := an.m("hub-a").st.Tokens().Consume(ctx, "enroll", time.Now()); err != nil {
			t.Fatalf("use on its owner during the split: %v", err)
		}
		_, err := an.m("hub-b").st.Tokens().Consume(ctx, "enroll", time.Now())
		notOwner(t, err)
		heal(an)
		if _, err := an.m("hub-a").st.Tokens().Consume(ctx, "enroll", time.Now()); !errors.Is(err, store.ErrTokenUsed) {
			t.Fatalf("use after the heal: %v, want ErrTokenUsed", err)
		}
	})
	t.Run("join token", func(t *testing.T) {
		ctx := t.Context()
		an := newAPNet(t, 0, "hub-a", "hub-b")
		if err := an.m("hub-a").st.JoinTokens().Create(ctx, "join", exp, "storage,master"); err != nil {
			t.Fatal(err)
		}
		an.split([]string{"hub-a"}, []string{"hub-b"}, true)
		if _, err := an.m("hub-a").st.JoinTokens().Use(ctx, "join", "hub-c", time.Now()); err != nil {
			t.Fatalf("use on its owner during the split: %v", err)
		}
		_, err := an.m("hub-b").st.JoinTokens().Use(ctx, "join", "hub-d", time.Now())
		notOwner(t, err)
		heal(an)
		if _, err := an.m("hub-a").st.JoinTokens().Use(ctx, "join", "hub-e", time.Now()); !errors.Is(err, store.ErrTokenUsed) {
			t.Fatalf("use after the heal: %v, want ErrTokenUsed", err)
		}
	})
	t.Run("device revocation", func(t *testing.T) {
		ctx := t.Context()
		an := newAPNet(t, 0, "hub-a", "hub-b")
		if err := an.m("hub-a").st.Devices().Upsert(ctx, device("pi", "pi")); err != nil {
			t.Fatal(err)
		}
		if err := an.m("hub-a").st.Certs().Create(ctx, "serial-1", "pi"); err != nil {
			t.Fatal(err)
		}
		an.split([]string{"hub-a"}, []string{"hub-b"}, true)
		if n, err := an.m("hub-a").st.Certs().RevokeDevice(ctx, "pi", time.Now()); err != nil || n != 1 {
			t.Fatalf("revoke on hub-a during the split = %d, %v", n, err)
		}
		// hub-b, cut off, still holds it unrevoked and writes the device again.
		if err := an.m("hub-b").st.Certs().Check(ctx, "serial-1", "pi"); err != nil {
			t.Fatalf("check on hub-b during the split: %v", err)
		}
		if err := an.m("hub-b").st.Devices().Upsert(ctx, device("pi", "pi-renamed")); err != nil {
			t.Fatal(err)
		}
		heal(an)
		for _, id := range []string{"hub-a", "hub-b"} {
			if err := an.m(id).st.Certs().Check(ctx, "serial-1", "pi"); !errors.Is(err, store.ErrCertRevoked) {
				t.Errorf("check on %s after the heal: %v, want revoked", id, err)
			}
		}
	})
}
