// SPDX-License-Identifier: AGPL-3.0-only

package cluster

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/pki"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

var errNoReauth = fmt.Errorf("the admin password was not entered again: %w", policy.ErrDenied)

// webActor is the web UI asking.
var webActor = CAActor{Kind: policy.ActorWeb, ID: "192.0.2.7"}

// webCtx is ctx carrying the web session's re-authentication, done or not,
// as the hub's web API puts it there: policy checks it.
func webCtx(ctx context.Context, reauthed bool, called *int) context.Context {
	return policy.WithReauth(ctx, func(context.Context) error {
		if called != nil {
			*called++
		}
		if !reauthed {
			return errNoReauth
		}
		return nil
	})
}

// webCAAudit is st's audit entries of action by the web actor, as
// "decision: result".
func webCAAudit(t *testing.T, st *store.Store, action policy.Action) []string {
	t.Helper()
	entries, err := st.Audit().Query(t.Context(), store.AuditFilter{Actions: []string{string(action)}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.ActorKind == policy.ActorWeb {
			out = append(out, e.Decision+": "+e.Result)
		}
	}
	return out
}

func hasEntry(entries []string, decision, result string) bool {
	for _, e := range entries {
		if strings.HasPrefix(e, decision+": ") && strings.Contains(e, result) {
			return true
		}
	}
	return false
}

// TestAPCARotationWebActor: the web UI's rotation steps go through the
// master's policy as web, after its re-authentication: denied without it,
// or by the policy, or on an isolated master; a step another master owns is
// refused naming the owner, as an audited denial; and the owner rotates and
// finishes.
func TestAPCARotationWebActor(t *testing.T) {
	ctx := t.Context()
	a, b, c := rotationTrio(t)

	// No re-authentication: denied, audited, nothing started.
	if _, err := a.node.ChangeCAAs(webCtx(ctx, false, nil), CARequest{Op: CAOpRotate}, webActor); !errors.Is(err, errNoReauth) {
		t.Fatalf("rotate without re-auth: %v, want the re-auth denial", err)
	}
	if a.ca.Next() != nil {
		t.Fatal("a denied rotation started")
	}
	if got := webCAAudit(t, a.st, policy.ClusterCARotate); !hasEntry(got, policy.Deny, "password was not entered again") {
		t.Fatalf("audit = %q, want the re-auth denial", got)
	}

	// The policy denies the web actor's dangerous actions.
	a.node.SetCAPolicy(policy.NewWithConfig(a.st.Audit(), a.st.Approvals(), policy.Config{
		Actors: map[string]map[policy.Class]policy.Mode{policy.ActorWeb: {policy.Dangerous: policy.ModeDeny}},
	}))
	if _, err := a.node.ChangeCAAs(webCtx(ctx, true, nil), CARequest{Op: CAOpRotate}, webActor); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("rotate denied by policy: %v, want denied", err)
	}
	// An isolated master refuses before anything else.
	isolated := policy.NewWithConfig(a.st.Audit(), a.st.Approvals(), policy.Config{})
	isolated.FailClosedWhen(func() bool { return true })
	a.node.SetCAPolicy(isolated)
	calls := 0
	_, err := a.node.ChangeCAAs(webCtx(ctx, true, &calls), CARequest{Op: CAOpRotate}, webActor)
	if !errors.Is(err, policy.ErrDenied) || !strings.Contains(err.Error(), policy.ErrIsolated) || calls != 0 {
		t.Fatalf("rotate on an isolated master: %v (precheck called %d times), want the isolation denial", err, calls)
	}
	if a.ca.Next() != nil {
		t.Fatal("a denied rotation started")
	}
	prepareRotation(t, a)

	// Nothing to finish: refused, as an audited denial.
	_, err = a.node.ChangeCAAs(webCtx(ctx, true, nil), CARequest{Op: CAOpFinish}, webActor)
	if !errors.Is(err, ErrNoRotation) || !errors.Is(err, policy.ErrDenied) || CAErrorKind(err) != "no_rotation" {
		t.Fatalf("finish with no rotation: %v, want ErrNoRotation", err)
	}
	if got := webCAAudit(t, a.st, policy.ClusterCAFinish); !hasEntry(got, policy.Deny, ErrNoRotation.Error()) {
		t.Fatalf("audit = %q, want the refusal", got)
	}

	// The web UI starts it on a, which owns it.
	if _, err := a.node.ChangeCAAs(webCtx(ctx, true, nil), CARequest{Op: CAOpRotate}, webActor); err != nil {
		t.Fatal(err)
	}
	if got := webCAAudit(t, a.st, policy.ClusterCARotate); !hasEntry(got, policy.Allow, "ok") {
		t.Fatalf("audit = %q, want the rotation", got)
	}
	// The owner holds its node certificate of the new CA once the start
	// returns, recorded: a finish does not count it among the old CA's.
	certs, err := a.st.Hubs().Certs(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	newFP := pki.FingerprintHex(a.ca.Next())
	if a.node.nextCert.Load() == nil || !slices.ContainsFunc(certs, func(c store.HubCert) bool { return c.CAFP == newFP }) {
		t.Fatalf("after the start, a holds no node certificate of the new CA (certs %+v)", certs)
	}
	waitUntil(t, 5*time.Second, "b to see the rotation", func() bool { return b.node.rotationActive() })

	// b may not finish or abort it while a is alive: it names a. The
	// re-authentication comes first.
	if _, err := b.node.ChangeCAAs(webCtx(ctx, false, nil), CARequest{Op: CAOpFinish}, webActor); !errors.Is(err, errNoReauth) ||
		errors.Is(err, ErrRotationOwner) {
		t.Fatalf("finish on b without re-auth: %v, want the re-auth denial", err)
	}
	for _, op := range []string{CAOpFinish, CAOpAbort} {
		_, err := b.node.ChangeCAAs(webCtx(ctx, true, nil), CARequest{Op: op}, webActor)
		if !errors.Is(err, ErrRotationOwner) || CAErrorKind(err) != "rotation_owner" || !strings.Contains(err.Error(), "master a ") {
			t.Fatalf("%s on b: %v, want ErrRotationOwner naming a", op, err)
		}
		if strings.Contains(err.Error(), "by web/") {
			t.Errorf("%s on b: %q carries the denial's prefix", op, err)
		}
	}
	if got := webCAAudit(t, b.st, policy.ClusterCAFinish); !hasEntry(got, policy.Deny, "master a started it") {
		t.Fatalf("b's audit = %q, want the owner refusal", got)
	}
	if !a.node.rotationActive() {
		t.Fatal("a refused step moved the rotation")
	}

	waitUntil(t, 10*time.Second, "every member to hold the new CA", func() bool {
		return b.ca.HasNextKey() && b.node.nextCert.Load() != nil && c.node.nextCert.Load() != nil
	})
	if _, err := a.node.ChangeCAAs(webCtx(ctx, true, nil), CARequest{Op: CAOpFinish}, webActor); err != nil {
		t.Fatal(err)
	}
	if got := webCAAudit(t, a.st, policy.ClusterCAFinish); !hasEntry(got, policy.Allow, "ok") {
		t.Fatalf("audit = %q, want the finish", got)
	}
	// The CLI's refusals keep coming before policy, without the denial.
	if _, err := a.node.ChangeCA(ctx, CARequest{Op: CAOpAbort, Actor: "admin@test"}); !errors.Is(err, ErrNoRotation) ||
		errors.Is(err, policy.ErrDenied) {
		t.Fatalf("CLI abort with no rotation: %v, want ErrNoRotation alone", err)
	}
}
