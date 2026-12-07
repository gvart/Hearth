// SPDX-License-Identifier: AGPL-3.0-only

package cluster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/hlc"
	"github.com/gvart/hearth/internal/pki"
	"github.com/gvart/hearth/internal/store"
)

// TestCloseOwnedReadsTheNewestCopy: an approval b decided on the other
// replicas while its own copy still says pending is not expired over that
// decision: the batch reads each row's newest copy first, as the single-row
// expiry does.
func TestCloseOwnedReadsTheNewestCopy(t *testing.T) {
	ctx := t.Context()
	var link faultyLink
	var blog syncBuffer
	c := newFaultyCluster(t, 3, &link, &blog)
	b := c["b"]
	ownRows(t, b, 1)
	now := time.Now()
	for _, id := range []string{"a", "c"} {
		if _, _, err := c[id].st.ApplyLocalMutations(ctx, store.DecideApproval{
			Stamp: store.Stamp{HLC: hlc.New(now), Origin: "b"},
			ID:    "ap-0", Status: store.ApprovalApproved, By: "user/admin", At: now.UnixMilli(), Master: "b",
		}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := b.node.rep.Apply(ctx, store.CloseOwnedRows{Master: "b", Now: now.UnixMilli(), By: "b", Approvals: []string{"ap-0"}})
	if err != nil || len(res.Closed) != 0 {
		t.Fatalf("close = %+v, %v; want nothing closed", res, err)
	}
	for _, tn := range c {
		rows, err := tn.st.ReadLocal(ctx, `SELECT status FROM approvals WHERE id = 'ap-0'`, nil)
		if err != nil || len(rows.Vals) != 1 || rows.Vals[0][0] != store.ApprovalApproved {
			t.Errorf("ap-0 on %s: %v, %v; want approved", tn.id, rows.Vals, err)
		}
	}
}

// faultyConn delays each write by delay, or loses it while silent is set;
// nothing closes it, so a request on a silent one waits for its deadline.
type faultyConn struct {
	net.Conn
	delay  *atomic.Int64
	silent *atomic.Bool
}

func (c faultyConn) Write(b []byte) (int, error) {
	if c.silent.Load() {
		return len(b), nil
	}
	time.Sleep(time.Duration(c.delay.Load()))
	return c.Conn.Write(b)
}

// faultyLink is what b's connections to c do (faultyConn).
type faultyLink struct {
	delay  atomic.Int64
	silent atomic.Bool
}

// newFaultyCluster starts masters a, c and b with N replicas; b's
// connections to c go through link, and b logs to blog.
func newFaultyCluster(t *testing.T, n int, link *faultyLink, blog *syncBuffer) map[string]*apTestNode {
	t.Helper()
	ctx := t.Context()
	ca, err := pki.LoadOrCreateCA(t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var cAddr atomic.Pointer[string]
	out := map[string]*apTestNode{}
	var seed string
	for _, id := range []string{"a", "c", "b"} {
		tn := prepareAPTestNode(t, ca, apSpec{id, storageMaster, storageMaster})
		if id == "b" {
			tn.log = slog.New(slog.NewTextHandler(blog, &slog.HandlerOptions{Level: slog.LevelDebug}))
			tn.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
				if err != nil || addr != *cAddr.Load() {
					return conn, err
				}
				return faultyConn{conn, &link.delay, &link.silent}, nil
			}
		}
		tn.start(t, n, seed)
		if seed == "" {
			seed = tn.addr
		}
		if id == "c" {
			cAddr.Store(&tn.addr)
		}
		out[id] = tn
	}
	for _, tn := range out {
		waitUntil(t, 10*time.Second, tn.id+" to see every member", func() bool {
			alive := 0
			for _, m := range tn.node.Membership().Members() {
				if m.State == MemberAlive {
					alive++
				}
			}
			return alive == len(out)
		})
		if err := settled(t, "the node certificate of "+tn.id+" recorded", func() error {
			return recordNodeCert(ctx, tn, slices.Collect(maps.Values(out))...)
		}, store.ErrUnavailable); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// ownRows makes b own n tokens, n join tokens and n pending approvals.
func ownRows(t *testing.T, b *apTestNode, n int) {
	t.Helper()
	ctx := t.Context()
	exp := time.Now().Add(time.Hour)
	for i := range n {
		if err := settled(t, "b's rows created", func() error {
			if err := b.st.Tokens().Create(ctx, fmt.Sprintf("enroll-secret-%d", i), nil, exp); err != nil {
				return err
			}
			if err := b.st.JoinTokens().Create(ctx, fmt.Sprintf("join-secret-%d", i), exp, "storage"); err != nil {
				return err
			}
			return b.st.Approvals().Create(ctx, store.Approval{
				ID: fmt.Sprintf("ap-%d", i), CreatedAt: time.Now(), ExpiresAt: exp,
				ActorKind: "user", ActorID: "admin", Action: "device.reboot", Class: "dangerous",
			})
		}, store.ErrUnavailable); err != nil {
			t.Fatal(err)
		}
	}
}

// closedOn counts the rows owner owns that tn's own database holds closed:
// spent tokens and join tokens, expired approvals.
func closedOn(t *testing.T, tn *apTestNode, owner string) int {
	t.Helper()
	n := 0
	for _, q := range []string{
		`SELECT count(*) FROM tokens WHERE owner = ? AND used_at IS NOT NULL AND _deleted = 0`,
		`SELECT count(*) FROM join_tokens WHERE owner = ? AND used_at IS NOT NULL AND _deleted = 0`,
		`SELECT count(*) FROM approvals WHERE owner = ? AND status = 'expired' AND _deleted = 0`,
	} {
		rows, err := tn.st.ReadLocal(t.Context(), q, store.Values{owner})
		if err != nil {
			t.Fatal(err)
		}
		v, _ := rows.Vals[0][0].(int64)
		n += int(v)
	}
	return n
}

// TestDemoteMasterOwnedRowsAgainstASlowPeer: a master's demotion closes the
// rows it owns in one write per member, not one per row (#454): with a
// master that takes 300 ms to answer each request, 20 rows of each kind
// take about as long as 2 did. Each row is closed on every replica by the
// time the demotion returns.
func TestDemoteMasterOwnedRowsAgainstASlowPeer(t *testing.T) {
	const delay = 300 * time.Millisecond
	took := map[int]time.Duration{}
	for _, n := range []int{2, 20} {
		t.Run(fmt.Sprint(n, " rows"), func(t *testing.T) {
			var link faultyLink
			var blog syncBuffer
			c := newFaultyCluster(t, 3, &link, &blog)
			b := c["b"]
			ownRows(t, b, n)
			link.delay.Store(int64(delay))
			start := time.Now()
			if _, err := c["a"].node.Demote(t.Context(), "b", RoleMaster); err != nil {
				t.Fatalf("demote b, after %v: %v", time.Since(start), err)
			}
			took[n] = time.Since(start)
			t.Logf("demoted b owning %d rows of each kind, c answering in %v: %v", n, delay, took[n])
			for _, tn := range c {
				if got := closedOn(t, tn, "b"); got != 3*n {
					t.Errorf("%s holds %d of b's rows closed, want %d", tn.id, got, 3*n)
				}
			}
		})
	}
	if t.Failed() {
		return
	}
	// One row each way to c was 2 delays at least: 54 rows more, 32 s more
	// (38 s measured). The slack is for a loaded machine, a tenth of that.
	if took[20] > took[2]+3*time.Second {
		t.Errorf("20 rows took %v, 2 rows %v: the demotion grows with the rows", took[20], took[2])
	}
}

// TestCloseOwnedPartFails: of a batch split between b, which coordinates
// some rows, and c, which coordinates the others and does not answer, b's
// rows are closed and the batch is refused, with a log line, within the
// bound of one request. Every token counts as used here once its part may
// have taken effect, and a retry once c answers closes the rest.
func TestCloseOwnedPartFails(t *testing.T) {
	ctx := t.Context()
	var link faultyLink
	var blog syncBuffer
	c := newFaultyCluster(t, 2, &link, &blog)
	b := c["b"]
	rep := b.node.rep
	// One token b is a replica of, one only a and c are, coordinated by c.
	v := rep.view()
	var onB, onC []byte
	for i := 0; onB == nil || onC == nil; i++ {
		h := []byte{byte(i >> 8), byte(i)}
		switch v.coordinator(store.BucketOf(store.Token(fmt.Sprintf("%x", h)))) {
		case "b":
			onB = orBytes(onB, h)
		case "c":
			onC = orBytes(onC, h)
		}
	}
	exp := time.Now().Add(time.Hour).UnixMilli()
	for _, h := range [][]byte{onB, onC} {
		if err := settled(t, "b's token created", func() error {
			_, err := rep.Apply(ctx, store.CreateToken{Hash: h, Labels: `{}`, ExpiresAt: exp})
			return err
		}, store.ErrUnavailable); err != nil {
			t.Fatal(err)
		}
	}
	link.silent.Store(true)
	start := time.Now()
	_, err := rep.Apply(ctx, store.CloseOwnedRows{Master: "b", Now: time.Now().UnixMilli(), Tokens: [][]byte{onB, onC}})
	took := time.Since(start)
	if err == nil {
		t.Fatal("the batch was taken with c not answering")
	}
	t.Logf("refused in %v: %v", took, err)
	if took > 3*defaultQuickTimeout+time.Second {
		t.Errorf("refused after %v, want within %v", took, 3*defaultQuickTimeout)
	}
	if !strings.Contains(blog.String(), "close this master's rows: refused") {
		t.Error("the refusal was not logged")
	}
	spent := func(tn *apTestNode, h []byte) bool {
		rows, err := tn.st.ReadLocal(ctx, `SELECT count(*) FROM tokens WHERE hash = ? AND used_at IS NOT NULL`, store.Values{h})
		if err != nil {
			t.Fatal(err)
		}
		v, _ := rows.Vals[0][0].(int64)
		return v == 1
	}
	if !spent(b, onB) {
		t.Error("b's own part was not closed")
	}
	for _, h := range [][]byte{onB, onC} {
		if used, err := rep.uses.used(ctx, "tokens/"+fmt.Sprintf("%x", h)); err != nil || !used {
			t.Errorf("token %x not recorded as used here: %v", h, err)
		}
	}
	// Once c answers, the retry closes c's part on its replicas.
	link.silent.Store(false)
	if err := settled(t, "b's rows closed", func() error {
		_, err := b.st.CloseOwned(ctx, "b", "b", time.Now())
		return err
	}, store.ErrUnavailable, errUnreachable); err != nil {
		t.Fatal(err)
	}
	// On W = 2 members: its replicas, or a stand-in for c if b still takes
	// c as down, which then gets it in a hint.
	n := 0
	for _, tn := range c {
		if spent(tn, onC) {
			n++
		}
	}
	if n < 2 {
		t.Errorf("c's part closed on %d members after the retry, want 2", n)
	}
}

// TestCloseOwnedHalfFailedApprovals: a demotion whose batch is refused half
// way (c, which coordinates one approval, does not answer) leaves b, still a
// master, unable to approve either approval: the one its expiry reached and
// the one it may have. The expiry holds after anti-entropy, and a retry
// expires the other.
func TestCloseOwnedHalfFailedApprovals(t *testing.T) {
	ctx := t.Context()
	var link faultyLink
	var blog syncBuffer
	c := newFaultyCluster(t, 2, &link, &blog)
	b := c["b"]
	v := b.node.rep.view()
	var onB, onC string
	for i := 0; onB == "" || onC == ""; i++ {
		id := fmt.Sprint("ap-", i)
		switch v.coordinator(store.BucketOf(store.Token(id))) {
		case "b":
			onB = cmp.Or(onB, id)
		case "c":
			onC = cmp.Or(onC, id)
		}
	}
	for _, id := range []string{onB, onC} {
		if err := settled(t, "approval "+id+" created", func() error {
			return b.st.Approvals().Create(ctx, store.Approval{
				ID: id, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour),
				ActorKind: "user", ActorID: "admin", Action: "device.reboot", Class: "dangerous",
			})
		}, store.ErrUnavailable); err != nil {
			t.Fatal(err)
		}
	}
	link.silent.Store(true)
	// As CloseOwned sends it, once the rows are listed.
	half := store.CloseOwnedRows{Master: "b", Now: time.Now().UnixMilli(), By: "b", Approvals: []string{onB, onC}}
	if _, err := b.node.rep.Apply(ctx, half); err == nil {
		t.Fatal("the batch was taken with c not answering")
	}
	for _, id := range []string{onB, onC} {
		if err := b.st.Approvals().Decide(ctx, id, store.ApprovalApproved, "user/admin", time.Now()); !errors.Is(err, store.ErrApprovalClosed) {
			t.Errorf("b approved %s after its expiry was sent: %v, want ErrApprovalClosed", id, err)
		}
		if d, err := b.node.rep.OwnerDecision(ctx, id); err != nil || d != store.ApprovalExpired {
			t.Errorf("b's decision on %s = %q, %v; want expired", id, d, err)
		}
	}
	status := func(tn *apTestNode, id string) string {
		rows, err := tn.st.ReadLocal(ctx, `SELECT status FROM approvals WHERE id = ?`, store.Values{id})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows.Vals) == 0 {
			return ""
		}
		s, _ := rows.Vals[0][0].(string)
		return s
	}
	link.silent.Store(false)
	if err := settled(t, "b's rows closed", func() error {
		_, err := b.st.CloseOwned(ctx, "b", "b", time.Now())
		return err
	}, store.ErrUnavailable, errUnreachable); err != nil {
		t.Fatal(err)
	}
	for _, tn := range c {
		tn.node.rep.antiEntropy(ctx)
	}
	for _, id := range []string{onB, onC} {
		n := 0
		for _, tn := range c {
			switch st := status(tn, id); st {
			case store.ApprovalExpired:
				n++
			case "":
			default:
				t.Errorf("%s holds %s %s", tn.id, id, st)
			}
		}
		if n < 2 {
			t.Errorf("%s expired on %d members, want 2", id, n)
		}
	}
}

// orBytes returns a if it is set, else b.
func orBytes(a, b []byte) []byte {
	if a != nil {
		return a
	}
	return b
}

// TestCloseOwnedRefused: a batch over the bounds, or of another master's
// rows, is refused before anything is sent; one whose rows have too few
// live replicas is refused before anything is written.
func TestCloseOwnedRefused(t *testing.T) {
	ctx := t.Context()
	var link faultyLink
	var blog syncBuffer
	c := newFaultyCluster(t, 3, &link, &blog)
	b := c["b"]
	ownRows(t, b, 1)
	over := store.CloseOwnedRows{Master: "b", Now: time.Now().UnixMilli()}
	for i := range store.MaxCloseRows + 1 {
		over.Tokens = append(over.Tokens, []byte{byte(i >> 8), byte(i)})
	}
	for _, tc := range []struct {
		name string
		cmd  store.CloseOwnedRows
		want error
	}{
		{"over the bounds", over, store.ErrNoRoute},
		{"another master's rows", store.CloseOwnedRows{Master: "a", Now: time.Now().UnixMilli(), Tokens: [][]byte{{1}}}, store.ErrNotOwner},
	} {
		if _, err := b.node.rep.Apply(ctx, tc.cmd); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	// a and c taken as down, as when they stop answering: one replica of
	// three, two needed.
	b.node.rep.markSuspect("a")
	b.node.rep.markSuspect("c")
	if _, err := b.st.CloseOwned(ctx, "b", "b", time.Now()); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("closed with one replica of three: %v, want ErrUnavailable", err)
	}
	if got := closedOn(t, b, "b"); got != 0 {
		t.Fatalf("b closed %d rows with one replica of three, want none", got)
	}
}

// TestDemoteMasterWithAMasterNotAnswering: with a master the gossip still
// lists alive that takes what b sends and never answers, b's demotion is
// refused within a few quick timeouts and says why in its log, rather than
// waiting on it row after row (#454).
func TestDemoteMasterWithAMasterNotAnswering(t *testing.T) {
	var link faultyLink
	var blog syncBuffer
	c := newFaultyCluster(t, 3, &link, &blog)
	b := c["b"]
	ownRows(t, b, 10)
	link.silent.Store(true)
	start := time.Now()
	_, err := c["a"].node.Demote(t.Context(), "b", RoleMaster)
	took := time.Since(start)
	t.Logf("demotion with c not answering: %v after %v", err, took)
	if err == nil {
		t.Fatal("b was demoted while c, a master, holds none of its global rows")
	}
	if took > 3*defaultQuickTimeout+time.Second {
		t.Errorf("refused after %v, want within %v", took, 3*defaultQuickTimeout)
	}
	if !b.node.IsMaster() {
		t.Error("b is no master after a refused demotion")
	}
	if log := blog.String(); !strings.Contains(log, "role change refused") || !strings.Contains(log, "master c") {
		t.Error("b's log does not say why it refused its demotion")
	}
}
