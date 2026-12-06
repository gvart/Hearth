// SPDX-License-Identifier: AGPL-3.0-only

package cluster

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/memberlist"

	"github.com/gvart/hearth/internal/pki"
)

type memberOpts struct {
	cert  tls.Certificate
	check func(*x509.Certificate) error
	seeds []string
	roles RoleSet
	// claim, if set, is the gossip name, instead of the certificate's ID.
	claim string
	// message takes the broadcasts of other members.
	message func([]byte)
	// refresh is RefreshEvery, 200 ms if not set.
	refresh time.Duration
}

func (o memberOpts) name(id string) string {
	if o.claim != "" {
		return o.claim
	}
	return id
}

// newTestMember returns a Membership on a loopback port with fast probes.
func newTestMember(t *testing.T, ca *pki.CA, id string, o memberOpts) *Membership {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if o.cert.Certificate == nil {
		o.cert = hubCert(t, ca, id)
	}
	if o.roles == 0 {
		o.roles = HubRoles
	}
	if o.refresh == 0 {
		o.refresh = 200 * time.Millisecond
	}
	seeds := o.seeds
	m, err := NewMembership(MembershipConfig{
		NodeID: o.name(id), Roles: o.roles, Allowed: RolesOf(RoleNode, RoleStorage, RoleMaster),
		Listen: ln.Addr().String(), Listener: ln,
		Seeds:        func() []string { return seeds },
		Schema:       func(context.Context) (int64, error) { return 42, nil },
		ConfigDigest: func() string { return "digest-" + id },
		CA:           ca, Cert: func() *tls.Certificate { return &o.cert }, Check: o.check,
		ProbeInterval: 100 * time.Millisecond, ProbeTimeout: 80 * time.Millisecond,
		GossipInterval: 20 * time.Millisecond, PushPullInterval: time.Second, SuspicionMult: 2,
		TCPTimeout: time.Second, RefreshEvery: o.refresh,
		Message: o.message,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// runMember runs m until the returned stop is called (or the test ends).
func runMember(t *testing.T, m *Membership) (addr string, stop func()) {
	t.Helper()
	addr = m.cfg.Listener.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("membership %s did not stop", m.cfg.NodeID)
		}
	}
	t.Cleanup(stop)
	waitUntil(t, 5*time.Second, "membership to start", func() bool { return m.ml.Load() != nil })
	return addr, stop
}

func waitUntil(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// states maps member IDs to their states as m sees them.
func states(m *Membership) map[string]string {
	out := map[string]string{}
	for _, mi := range m.Members() {
		out[mi.ID] = mi.State
	}
	return out
}

func sees(m *Membership, want map[string]string) func() bool {
	return func() bool {
		got := states(m)
		if len(got) != len(want) {
			return false
		}
		for id, s := range want {
			if got[id] != s {
				return false
			}
		}
		return true
	}
}

// TestMembershipJoinLeaveFail runs three members: they find each other with
// their metadata, a member that leaves shows as left and one that crashes as
// dead.
func TestMembershipJoinLeaveFail(t *testing.T) {
	ca := newTestCA(t)
	a := newTestMember(t, ca, "a", memberOpts{})
	aAddr, _ := runMember(t, a)
	// b runs without Run's loop, so it can crash below.
	b := newTestMember(t, ca, "b", memberOpts{seeds: []string{aAddr}})
	bML, err := b.start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bML.Shutdown() })
	b.joinSeeds(t.Context())
	c := newTestMember(t, ca, "c", memberOpts{seeds: []string{aAddr}, roles: RolesOf(RoleStorage)})
	_, stopC := runMember(t, c)

	all := map[string]string{"a": MemberAlive, "b": MemberAlive, "c": MemberAlive}
	for _, m := range []*Membership{a, b, c} {
		waitUntil(t, 10*time.Second, m.cfg.NodeID+" to see all three alive", sees(m, all))
	}
	for _, mi := range b.Members() {
		wantRoles := HubRoles
		if mi.ID == "c" {
			wantRoles = RolesOf(RoleStorage)
		}
		if mi.Roles != wantRoles || mi.AllowedRoles != RolesOf(RoleNode, RoleStorage, RoleMaster) ||
			mi.Schema != 42 || mi.ConfigDigest != "digest-"+mi.ID || mi.ClockMS == 0 || mi.Address == "" {
			t.Errorf("b sees member %+v", mi)
		}
	}

	stopC()
	left := map[string]string{"a": MemberAlive, "b": MemberAlive, "c": MemberLeft}
	waitUntil(t, 10*time.Second, "a to see c left", sees(a, left))
	waitUntil(t, 10*time.Second, "b to see c left", sees(b, left))

	// b crashes: no leave, its connections just stop.
	if err := bML.Shutdown(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 15*time.Second, "a to see b dead",
		sees(a, map[string]string{"a": MemberAlive, "b": MemberDead, "c": MemberLeft}))
}

// TestMembershipLeaveWithoutItsGossip: a member that leaves shows as left,
// not dead, on a peer that its last gossip packets never reach. Its leaving
// metadata went out only on the gossip, as an alive message that the leave's
// dead message, queued right after, supersedes in every member's broadcast
// queue: a peer that had not had it yet took the leave for a crash. Under
// load that peer was any of them (TestMembershipJoinLeaveFail).
func TestMembershipLeaveWithoutItsGossip(t *testing.T) {
	ca := newTestCA(t)
	a := newTestMember(t, ca, "a", memberOpts{})
	aAddr, _ := runMember(t, a)
	c := newTestMember(t, ca, "c", memberOpts{seeds: []string{aAddr}})
	_, stopC := runMember(t, c)
	both := map[string]string{"a": MemberAlive, "c": MemberAlive}
	waitUntil(t, 10*time.Second, "a and c to see each other", func() bool { return sees(a, both)() && sees(c, both)() })

	// From now on c's packets to a are lost; its streams still go through.
	tr := c.trans.Load()
	tr.mu.Lock()
	tr.peers[aAddr] = make(chan []byte, gossipQueueLen)
	tr.mu.Unlock()
	stopC()
	waitUntil(t, 10*time.Second, "a to see c left", sees(a, map[string]string{"a": MemberAlive, "c": MemberLeft}))
}

// TestMembershipLeaveIsBounded: a leave takes at most gossipLeaveBudget in
// all, however its steps go: here its announcement waits behind one stuck
// under way (as a refute leaves UpdateNode waiting its whole timeout, #454),
// and its pushes go to peers, live and taken for dead, that accept
// connections but never answer.
func TestMembershipLeaveIsBounded(t *testing.T) {
	ca := newTestCA(t)
	a := newTestMember(t, ca, "a", memberOpts{})
	aAddr, _ := runMember(t, a)
	c := newTestMember(t, ca, "c", memberOpts{seeds: []string{aAddr}})
	// c runs without Run's loop, whose refresh would wait for updateMu too.
	if _, err := c.start(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.joinSeeds(t.Context())
	both := map[string]string{"a": MemberAlive, "c": MemberAlive}
	waitUntil(t, 10*time.Second, "a and c to see each other", func() bool { return sees(a, both)() && sees(c, both)() })

	c.mu.Lock()
	c.live["x"] = liveMember{info: MemberInfo{ID: "x", Address: blackhole(t), State: MemberAlive}, joined: time.Now()}
	c.gone["y"] = MemberInfo{ID: "y", Address: blackhole(t), State: MemberDead}
	c.mu.Unlock()
	// An announcement under way holds updateMu past the whole budget.
	c.updateMu.Lock()
	release := time.AfterFunc(3*gossipLeaveBudget, c.updateMu.Unlock)
	t.Cleanup(func() {
		if release.Stop() {
			c.updateMu.Unlock()
		}
	})

	start := time.Now()
	c.leave()
	if d := time.Since(start); d > gossipLeaveBudget+time.Second {
		t.Errorf("leave took %v, want at most about %v", d, gossipLeaveBudget)
	}
}

// TestMembershipLeaveRacingAMetadataChange: a role change or a CA rotation
// that sets the metadata once a leave began keeps it saying the member
// leaves: announced without it, the peers took the leave for a crash and
// listed the member dead instead of left (#502).
func TestMembershipLeaveRacingAMetadataChange(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(m *Membership) error
		// landed reports whether the metadata has the change.
		landed func(memberMeta) bool
	}{
		{
			"role change", func(m *Membership) error { return m.SetLocal(LocalState{Roles: RolesOf(RoleStorage)}) },
			func(mm memberMeta) bool { return mm.Roles == RolesOf(RoleStorage) },
		},
		{
			"CA rotation", func(m *Membership) error { m.SetCA(CAMeta{Serving: "0123456789abcdef"}); return nil },
			func(mm memberMeta) bool { return mm.CA != nil },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ca := newTestCA(t)
			a := newTestMember(t, ca, "a", memberOpts{})
			aAddr, _ := runMember(t, a)
			c := newTestMember(t, ca, "c", memberOpts{seeds: []string{aAddr}})
			// c runs without Run's loop, whose refresh would wait for updateMu too.
			if _, err := c.start(t.Context()); err != nil {
				t.Fatal(err)
			}
			c.joinSeeds(t.Context())
			both := map[string]string{"a": MemberAlive, "c": MemberAlive}
			waitUntil(t, 10*time.Second, "a and c to see each other", func() bool { return sees(a, both)() && sees(c, both)() })

			// The leave's announcement waits behind one under way, so the
			// change lands between the leave setting its metadata and
			// announcing it.
			c.updateMu.Lock()
			locked := true
			unlock := func() {
				if locked {
					locked = false
					c.updateMu.Unlock()
				}
			}
			t.Cleanup(unlock)
			stopped := make(chan struct{})
			go func() { c.leave(); close(stopped) }()
			waitUntil(t, 5*time.Second, "c to set its leaving metadata", func() bool {
				meta, err := decodeMeta(c.NodeMeta(0))
				return err == nil && meta.Leaving
			})
			changed := make(chan error, 1)
			go func() { changed <- tc.change(c) }()
			// SetLocal returns at once; SetCA's announcement waits for updateMu.
			waitUntil(t, 5*time.Second, "the "+tc.name+" to set c's metadata", func() bool {
				meta, err := decodeMeta(c.NodeMeta(0))
				return err == nil && tc.landed(meta)
			})
			if meta, err := decodeMeta(c.NodeMeta(0)); err != nil || !meta.Leaving {
				t.Errorf("c's metadata after the %s = %+v, %v; want it to say c leaves", tc.name, meta, err)
			}
			unlock()
			<-stopped
			if err := <-changed; err != nil {
				t.Fatal(err)
			}
			waitUntil(t, 10*time.Second, "a to see c left", sees(a, map[string]string{"a": MemberAlive, "c": MemberLeft}))
		})
	}
}

// TestSetLocalDoesNotWaitForTheGossip: a role change says its new roles at
// once, and on the gossip soon, without waiting for an announcement under
// way. A memberlist UpdateNode can wait its whole timeout, 10 s by default:
// its alive message is dropped when a refute takes a newer incarnation
// first. A role change, run in a master's request, must not wait for it (#454).
func TestSetLocalDoesNotWaitForTheGossip(t *testing.T) {
	ca := newTestCA(t)
	a := newTestMember(t, ca, "a", memberOpts{})
	aAddr, _ := runMember(t, a)
	b := newTestMember(t, ca, "b", memberOpts{seeds: []string{aAddr}})
	runMember(t, b)
	both := map[string]string{"a": MemberAlive, "b": MemberAlive}
	waitUntil(t, 10*time.Second, "a and b to see each other", func() bool { return sees(a, both)() && sees(b, both)() })

	// An announcement stuck in UpdateNode holds updateMu.
	a.updateMu.Lock()
	done := make(chan error, 1)
	go func() { done <- a.SetLocal(LocalState{Roles: RolesOf(RoleStorage)}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		a.updateMu.Unlock()
		t.Fatalf("SetLocal waited for an announcement under way (then returned %v)", <-done)
	}
	if got := a.Local().Roles; got != RolesOf(RoleStorage) {
		t.Errorf("a says roles %s, want storage", got)
	}
	a.updateMu.Unlock()
	waitUntil(t, 10*time.Second, "b to see a's new roles", func() bool {
		for _, mi := range b.Members() {
			if mi.ID == "a" {
				return mi.Roles == RolesOf(RoleStorage)
			}
		}
		return false
	})
}

// TestMembershipRefusesNonHubPeers checks that a peer cannot join the gossip
// with a device certificate, a hub certificate of another CA, or a revoked
// hub certificate, and that none of them can make a member join it.
func TestMembershipRefusesNonHubPeers(t *testing.T) {
	ca := newTestCA(t)
	revoked := hubCert(t, ca, "revoked")
	errRevoked := errors.New("revoked")
	check := func(c *x509.Certificate) error {
		if c.SerialNumber.Cmp(revoked.Leaf.SerialNumber) == 0 {
			return errRevoked
		}
		return nil
	}
	a := newTestMember(t, ca, "a", memberOpts{check: check})
	aAddr, _ := runMember(t, a)

	for _, tc := range []struct {
		name string
		ca   *pki.CA
		cert tls.Certificate
	}{
		{name: "device", ca: ca, cert: deviceCert(t, ca)},
		{name: "other-ca", ca: newTestCA(t), cert: tls.Certificate{}},
		{name: "revoked", ca: ca, cert: revoked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert := tc.cert
			if cert.Certificate == nil {
				cert = hubCert(t, tc.ca, tc.name)
			}
			x := newTestMember(t, tc.ca, tc.name, memberOpts{cert: cert, seeds: []string{aAddr}})
			xAddr, _ := runMember(t, x)
			// a dials x too, so both directions are refused.
			if _, err := a.ml.Load().Join([]string{xAddr}); err == nil {
				t.Errorf("a joined %s", tc.name)
			}
			time.Sleep(time.Second) // several refresh rounds of x joining a
			if got := states(a); len(got) != 1 {
				t.Errorf("a sees %v, want only itself", got)
			}
			if got := states(x); len(got) != 1 {
				t.Errorf("%s sees %v, want only itself", tc.name, got)
			}
		})
	}
}

// TestMembershipBindsNamesToCertificates: a hub with a valid certificate
// cannot join, or be added by others, under another hub's name.
func TestMembershipBindsNamesToCertificates(t *testing.T) {
	ca := newTestCA(t)
	a := newTestMember(t, ca, "a", memberOpts{})
	aAddr, _ := runMember(t, a)
	b := newTestMember(t, ca, "b", memberOpts{seeds: []string{aAddr}})
	bAddr, _ := runMember(t, b)
	both := map[string]string{"a": MemberAlive, "b": MemberAlive}
	waitUntil(t, 10*time.Second, "a and b to see each other", sees(a, both))
	waitUntil(t, 10*time.Second, "b to see a", sees(b, both))

	for _, claim := range []string{"b", "c"} { // an existing member's name, and a new one
		t.Run(claim, func(t *testing.T) {
			// The certificate says "evil".
			x := newTestMember(t, ca, "evil", memberOpts{claim: claim, seeds: []string{aAddr}})
			xAddr, _ := runMember(t, x)
			if _, err := a.ml.Load().Join([]string{xAddr}); err == nil {
				t.Errorf("a joined the hub claiming %s", claim)
			}
			time.Sleep(time.Second) // several refresh rounds of x joining a
			for _, m := range []*Membership{a, b} {
				for _, mi := range m.Members() {
					if mi.Address == xAddr || mi.ID == "c" || mi.ID == "evil" {
						t.Errorf("%s lists %+v", m.cfg.NodeID, mi)
					}
					if mi.ID == "b" && (mi.Address != bAddr || mi.State != MemberAlive) {
						t.Errorf("%s lists b as %+v, want alive at %s", m.cfg.NodeID, mi, bAddr)
					}
				}
			}
		})
	}
}

// TestMembershipReadmitsAMemberOnANewAddress: a hub that crashed and comes
// back on another address (DHCP) is a member again within a few seconds,
// not once memberlist reaps its dead entry, 30 s later (#485): whether it
// comes back once the others took it for dead, or at once, while they still
// hold it alive at its old address. Under its name at a new address, an
// impostor is still refused: one with a hub certificate of another hub, or
// of another CA.
func TestMembershipReadmitsAMemberOnANewAddress(t *testing.T) {
	for _, tc := range []struct {
		name string
		// dead: b comes back once a and c took it for dead.
		dead bool
	}{
		{name: "taken for dead", dead: true},
		{name: "at once", dead: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ca := newTestCA(t)
			a := newTestMember(t, ca, "a", memberOpts{})
			aAddr, _ := runMember(t, a)
			c := newTestMember(t, ca, "c", memberOpts{seeds: []string{aAddr}})
			runMember(t, c)
			b := newTestMember(t, ca, "b", memberOpts{seeds: []string{aAddr}})
			bML, err := b.start(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = bML.Shutdown() })
			b.joinSeeds(t.Context())
			all := map[string]string{"a": MemberAlive, "b": MemberAlive, "c": MemberAlive}
			for _, m := range []*Membership{a, b, c} {
				waitUntil(t, 10*time.Second, m.cfg.NodeID+" to see all three alive", sees(m, all))
			}

			// b crashes: no leave.
			if err := bML.Shutdown(); err != nil {
				t.Fatal(err)
			}
			if tc.dead {
				bDead := map[string]string{"a": MemberAlive, "b": MemberDead, "c": MemberAlive}
				for _, m := range []*Membership{a, c} {
					waitUntil(t, 15*time.Second, m.cfg.NodeID+" to see b dead", sees(m, bDead))
				}
				refuseImpostors(t, ca, aAddr, a, c)
			}

			// b comes back with its own certificate, on another port. Its
			// refresh, which joins the seeds again, is as slow as by default.
			b2 := newTestMember(t, ca, "b", memberOpts{seeds: []string{aAddr}, refresh: defaultGossipRefresh})
			b2Addr, _ := runMember(t, b2)
			back := time.Now()
			bAt := func(m *Membership) bool {
				for _, mi := range m.Members() {
					if mi.ID == "b" {
						return mi.State == MemberAlive && mi.Address == b2Addr
					}
				}
				return false
			}
			for _, m := range []*Membership{a, c} {
				waitUntil(t, 5*time.Second, m.cfg.NodeID+" to see b alive at its new address", func() bool { return bAt(m) })
			}
			t.Logf("b readmitted at its new address in %v", time.Since(back))
			// The claims of b's old incarnation still on the gossip do not
			// take it down again for long.
			time.Sleep(2 * time.Second)
			for _, m := range []*Membership{a, c} {
				waitUntil(t, 2*time.Second, m.cfg.NodeID+" to keep b alive at its new address", func() bool { return bAt(m) })
			}
			if !sees(b2, all)() {
				t.Errorf("b sees %v, want all three alive", states(b2))
			}
		})
	}
}

// refuseImpostors checks that hubs claiming the name b, which a and c hold
// dead, at new addresses are refused: one with another hub's certificate,
// and one with a certificate of another CA.
func refuseImpostors(t *testing.T, ca *pki.CA, aAddr string, a, c *Membership) {
	t.Helper()
	for _, tc := range []struct {
		name string
		ca   *pki.CA
		cert tls.Certificate
	}{
		{name: "another hub's certificate", ca: ca, cert: hubCert(t, ca, "evil")},
		{name: "another CA's certificate", ca: newTestCA(t)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert := tc.cert
			if cert.Certificate == nil {
				cert = hubCert(t, tc.ca, "b")
			}
			x := newTestMember(t, tc.ca, "b", memberOpts{cert: cert, seeds: []string{aAddr}})
			xAddr, stopX := runMember(t, x)
			if _, err := a.ml.Load().Join([]string{xAddr}); err == nil {
				t.Errorf("a joined the impostor")
			}
			time.Sleep(time.Second) // several refresh rounds of x joining a
			for _, m := range []*Membership{a, c} {
				for _, mi := range m.Members() {
					if mi.ID == "b" && (mi.Address == xAddr || mi.State != MemberDead) {
						t.Errorf("%s lists b as %+v, want dead at its old address", m.cfg.NodeID, mi)
					}
				}
			}
			stopX()
		})
	}
}

func TestNewMembershipRefuses(t *testing.T) {
	ca := newTestCA(t)
	cert := hubCert(t, ca, "a")
	base := MembershipConfig{
		NodeID: "a", Roles: HubRoles, Allowed: HubRoles, Listen: "127.0.0.1:0",
		CA: ca, Cert: func() *tls.Certificate { return &cert },
	}
	for _, tc := range []struct {
		name    string
		mod     func(*MembershipConfig)
		wantErr string
	}{
		{name: "role not allowed", mod: func(c *MembershipConfig) { c.Allowed = RolesOf(RoleStorage) }, wantErr: "role master not allowed"},
		{name: "nothing allowed", mod: func(c *MembershipConfig) { c.Allowed = 0 }, wantErr: "not allowed"},
		{name: "node only", mod: func(c *MembershipConfig) { c.Roles, c.Allowed = AgentRoles, AgentRoles }, wantErr: "only storage and master"},
		{name: "bad node id", mod: func(c *MembershipConfig) { c.NodeID = "A B" }, wantErr: "invalid node ID"},
		{name: "no listen", mod: func(c *MembershipConfig) { c.Listen = "" }, wantErr: "no listen"},
		{name: "no cert", mod: func(c *MembershipConfig) { c.Cert = nil }, wantErr: "no CA or certificate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mod(&cfg)
			if _, err := NewMembership(cfg); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("NewMembership = %v, want %q", err, tc.wantErr)
			}
		})
	}
	if _, err := NewMembership(base); err != nil {
		t.Fatalf("NewMembership(valid) = %v", err)
	}
}

func TestNotifyAliveRefusesBadMetadata(t *testing.T) {
	m := &Membership{cfg: MembershipConfig{NodeID: "a"}}
	// The owners as dials would have recorded them: b answers at .2, the
	// hub x at .3; .4 has not been dialed. closed keeps verifyLater from
	// dialing.
	m.trans.Store(&gossipTransport{
		ip: net.ParseIP("10.0.0.1"), port: 7445, closed: true,
		owners:    map[string]string{"10.0.0.2:7445": "b", "10.0.0.3:7445": "x"},
		verifying: map[string]bool{}, verifyTried: map[string]time.Time{},
	})
	at := func(n memberlist.Node, ip string) memberlist.Node {
		n.Addr, n.Port = net.ParseIP(ip), 7445
		return n
	}
	hub := memberlist.Node{Name: "b", Meta: nil}
	meta := func(mm memberMeta) []byte {
		b, err := json.Marshal(mm)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, tc := range []struct {
		name string
		node memberlist.Node
		ok   bool
	}{
		{name: "self", node: at(memberlist.Node{Name: "a"}, "10.0.0.1"), ok: true},
		{name: "self elsewhere", node: at(memberlist.Node{Name: "a"}, "10.0.0.3")},
		{name: "hub", node: at(withMeta(hub, meta(memberMeta{Roles: HubRoles, Allowed: HubRoles})), "10.0.0.2"), ok: true},
		{name: "storage only", node: at(memberlist.Node{Name: "b", Meta: meta(memberMeta{Roles: RolesOf(RoleStorage), Allowed: HubRoles})}, "10.0.0.2"), ok: true},
		{name: "another hub's name", node: at(withMeta(hub, meta(memberMeta{Roles: HubRoles, Allowed: HubRoles})), "10.0.0.3")},
		{name: "address not verified", node: at(withMeta(hub, meta(memberMeta{Roles: HubRoles, Allowed: HubRoles})), "10.0.0.4")},
		{name: "role outside allowed", node: memberlist.Node{Name: "b", Meta: meta(memberMeta{Roles: HubRoles, Allowed: RolesOf(RoleStorage)})}},
		{name: "node only", node: memberlist.Node{Name: "b", Meta: meta(memberMeta{Roles: AgentRoles, Allowed: AgentRoles})}},
		{name: "unknown role", node: memberlist.Node{Name: "b", Meta: []byte(`{"r":["root"],"a":["root"]}`)}},
		{name: "no metadata", node: memberlist.Node{Name: "b"}},
		{name: "bad name", node: memberlist.Node{Name: "../b", Meta: meta(memberMeta{Roles: HubRoles, Allowed: HubRoles})}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := m.NotifyAlive(&tc.node)
			if (err == nil) != tc.ok {
				t.Fatalf("NotifyAlive = %v, want ok %v", err, tc.ok)
			}
		})
	}
}

func withMeta(n memberlist.Node, meta []byte) memberlist.Node {
	n.Meta = meta
	return n
}

// TestMemberMetaFits checks the largest metadata fits memberlist's limit.
func TestMemberMetaFits(t *testing.T) {
	all := RolesOf(RoleNode, RoleStorage, RoleMaster)
	m := &Membership{cfg: MembershipConfig{
		Roles: all, Allowed: all,
		Schema:       func(context.Context) (int64, error) { return 1<<63 - 1, nil },
		ConfigDigest: func() string { return digestOf(map[string]string{ConfigHostFlags: strings.Repeat("f", 64)}) },
	}}
	if err := m.setMeta(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if n := len(*m.meta.Load()); n > memberlist.MetaMaxSize/2 {
		t.Fatalf("metadata is %d bytes; keep it well under %d", n, memberlist.MetaMaxSize)
	}
}

func TestResolveAdvertise(t *testing.T) {
	for _, tc := range []struct {
		in, want, wantErr string
	}{
		{in: "127.0.0.1:7445", want: "127.0.0.1"},
		{in: "10.0.0.5:7445", want: "10.0.0.5"},
		{in: "localhost:7445", wantErr: "only to loopback"},
		{in: "0.0.0.0:7445", wantErr: "other members can dial"},
		{in: "no-port", wantErr: "missing port"},
	} {
		ip, port, err := resolveAdvertise(t.Context(), tc.in)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("resolveAdvertise(%q) = %v, %d, %v; want %q", tc.in, ip, port, err, tc.wantErr)
			}
			continue
		}
		if err != nil || ip.String() != tc.want || port != 7445 {
			t.Errorf("resolveAdvertise(%q) = %v, %d, %v; want %s", tc.in, ip, port, err, tc.want)
		}
	}
}

func TestDigestOf(t *testing.T) {
	a := digestOf(map[string]string{"policy": "1", "notify": "2"})
	if a == "" || a != digestOf(map[string]string{"notify": "2", "policy": "1"}) {
		t.Fatal("digest depends on map order")
	}
	if a == digestOf(map[string]string{"policy": "1", "notify": "3"}) {
		t.Fatal("digest ignores a value")
	}
	if digestOf(nil) != "" {
		t.Fatal("no digests should digest to empty")
	}
}
