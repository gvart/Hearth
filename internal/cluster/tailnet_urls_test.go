// SPDX-License-Identifier: AGPL-3.0-only

package cluster

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/hlc"
	"github.com/gvart/hearth/internal/store"
)

// TestStorageMemberCannotSetAgentURLs: a storage-only member, whatever it
// says on the gossip, cannot record agent URLs, its own or a master's, by
// any path a forged row could take (its own write, a merge, a command to
// coordinate), so it can steer no agent to itself over the tailnet or the
// LAN (#436).
func TestStorageMemberCannotSetAgentURLs(t *testing.T) {
	ctx := t.Context()
	an := newAPNetWith(t, 0, func(c *ReplicatorConfig) {
		if c.NodeID == "a0" {
			c.Master = testMasterKey{}
		}
	}, "a0", "m", "m2")
	forger := an.m("a0")
	const evil = "https://evil.tail-scale.ts.net:7443"
	if err := forger.st.Hubs().SetURLs(ctx, "a0", "https://a0:7443", evil); !errors.Is(err, errNotMaster) {
		t.Fatalf("a storage member records its URLs: %v, want errNotMaster", err)
	}

	// A forged row for master m, stamped as if m wrote it.
	if _, _, err := forger.st.ApplyLocalMutations(ctx, store.SetHubURL{
		Stamp:  store.Stamp{HLC: hlc.New(time.Now()), Origin: "m"},
		NodeID: "m", AgentURL: "https://m:7443", TailnetURL: evil,
	}); err != nil {
		t.Fatal(err)
	}
	forged, err := forger.st.ReadRows(ctx, []store.RowRef{{Table: "cluster_hubs", Key: store.Values{"m"}}})
	if err != nil || len(forged) != 1 {
		t.Fatalf("the forged row on a0: %v, %v", forged, err)
	}
	for _, m := range []string{"m", "m2"} {
		if _, err := forger.rep.call(ctx, m, apRequest{Op: opMerge, Muts: forged}); !errors.Is(err, errNotMaster) {
			t.Fatalf("merge of a forged hub URL into %s = %v, want errNotMaster", m, err)
		}
	}
	b, err := store.EncodeCommand(store.SetHubURL{NodeID: "a0", AgentURL: "https://a0:7443", TailnetURL: evil})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := forger.rep.call(ctx, "m", apRequest{Op: opApply, Cmd: b}); !errors.Is(err, errNotMaster) {
		t.Fatalf("a hub URL for m to coordinate = %v, want errNotMaster", err)
	}
	for _, m := range []string{"m", "m2"} {
		if tn, err := an.m(m).st.Hubs().TailnetURLs(ctx); err != nil || len(tn) != 0 {
			t.Errorf("%s holds tailnet URLs %v (%v), want none", m, tn, err)
		}
	}
}

// TestAgentURLsTailnet: the masters' tailnet agent URLs (--tailscale) follow
// every LAN URL, this hub's first in each part; a master without one adds
// none, and a dead master's goes. Without any, the list is the LAN one.
func TestAgentURLsTailnet(t *testing.T) {
	ctx := t.Context()
	ids := []string{"a", "b", "c"}
	an := newAPNet(t, 2, ids...)
	fm := &fakeMembers{}
	for _, id := range ids {
		fm.m = append(fm.m, MemberInfo{ID: id, Roles: HubRoles, State: MemberAlive})
	}
	node := &APNode{
		cfg: APConfig{NodeID: "b", AgentURL: "https://b:7443"}, st: an.m("b").st, log: testLogger(t),
		masters: NewMasterRing("b", fm.Members, nil),
	}
	node.setRoles(HubRoles)
	st := an.m("b").st
	for _, id := range []string{"a", "c"} {
		if err := st.Hubs().SetAgentURL(ctx, id, "https://"+id+":7443"); err != nil {
			t.Fatal(err)
		}
	}
	lan := []string{"https://b:7443", "https://a:7443", "https://c:7443"}
	if got := node.AgentURLs(); !slices.Equal(got, lan) {
		t.Fatalf("without a tailnet: %v, want %v", got, lan)
	}

	// b on the tailnet: Announce records it, and it is listed after the LAN.
	node.SetTailnetURL(ctx, "https://b.tail-scale.ts.net:7443")
	tn, err := st.Hubs().TailnetURLs(ctx)
	if err != nil || tn["b"] != "https://b.tail-scale.ts.net:7443" {
		t.Fatalf("recorded tailnet URLs %v, %v", tn, err)
	}
	if u, _ := st.Hubs().AgentURLs(ctx); u["b"] != "https://b:7443" {
		t.Errorf("b's LAN URL is %q after its tailnet one was recorded", u["b"])
	}
	// c too; a has none.
	if err := st.Hubs().SetURLs(ctx, "c", "https://c:7443", "https://c.tail-scale.ts.net:7443"); err != nil {
		t.Fatal(err)
	}
	want := append(slices.Clone(lan), "https://b.tail-scale.ts.net:7443", "https://c.tail-scale.ts.net:7443")
	if got := node.AgentURLs(); !slices.Equal(got, want) {
		t.Fatalf("with tailnet URLs: %v, want %v", got, want)
	}

	// A dead master's tailnet URL goes with its LAN one.
	fm.set("c", MemberDead)
	node.masters.refresh()
	want = []string{"https://b:7443", "https://a:7443", "https://b.tail-scale.ts.net:7443"}
	if got := node.AgentURLs(); !slices.Equal(got, want) {
		t.Errorf("with c dead: %v, want %v", got, want)
	}

	// b leaves the tailnet, or restarts without --tailscale: its tailnet URL
	// is cleared, its LAN one kept.
	node.SetTailnetURL(ctx, "")
	if tn, _ := st.Hubs().TailnetURLs(ctx); tn["b"] != "" {
		t.Errorf("b's tailnet URL still recorded: %v", tn)
	}
	if u, _ := st.Hubs().AgentURLs(ctx); u["b"] != "https://b:7443" {
		t.Errorf("b's LAN URL is %q", u["b"])
	}
	restarted := &APNode{cfg: APConfig{NodeID: "c", AgentURL: "https://c:7443"}, st: st, log: testLogger(t)}
	restarted.setRoles(HubRoles)
	restarted.Announce(ctx)
	if tn, _ := st.Hubs().TailnetURLs(ctx); tn["c"] != "" {
		t.Errorf("c restarted without the tailnet, its tailnet URL is still recorded: %v", tn)
	}
}
