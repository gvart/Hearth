// SPDX-License-Identifier: AGPL-3.0-only

package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/store"
)

// reauthActions are the actions of the web actor that ask for the admin
// password again: the 20 places in internal/hub that passed the session's
// re-authentication as a Precheck before the engine checked it, and every
// other dangerous action the web actor may take (decision 8 of
// docs/design/iam-policies.md).
var reauthActions = map[Action]Reauth{
	HubBackup:                    ReauthAlways,    // hub/backup.go
	PluginCommandDangerous:       ReauthAlways,    // hub/plugins.go, a dangerous plugin command (#511)
	DeviceRemove:                 ReauthAlways,    // hub/deviceprotoapi.go
	DeviceCommand:                ReauthAlways,    // hub/deviceprotoapi.go
	DeviceUpgrade:                ReauthAlways,    // hub/upgrade.go
	ClusterTokenCreate:           ReauthAlways,    // hub/tokens.go (hub-eligible), hub/clusterca.go (Add hub), hub/devicehub.go
	TokenRevoke:                  ReauthSensitive, // hub/tokens.go: a hub-eligible token only
	DeviceShellRecord:            ReauthAlways,    // hub/shell.go
	PluginRegistryInstall:        ReauthAlways,    // hub/pluginregistry.go (webActor)
	PluginRegistryUpdate:         ReauthSensitive, // hub/pluginregistry.go: an update that needs the password only
	PluginRegistrySettings:       ReauthAlways,    // hub/pluginregistry.go
	PluginIndexAdd:               ReauthAlways,    // hub/pluginregistry.go
	PluginIndexRemove:            ReauthAlways,    // hub/pluginregistry.go
	PluginInstanceCreate:         ReauthAlways,    // hub/plugininstances.go
	PluginInstanceUpdate:         ReauthAlways,    // hub/plugininstances.go
	DeviceRevoke:                 ReauthAlways,    // hub/webadmin.go
	MCPTokenCreate:               ReauthAlways,    // hub/webadmin.go
	MCPTokenRevoke:               ReauthAlways,    // hub/webadmin.go
	ClusterCARotate:              ReauthAlways,    // hub/clusterca.go
	ClusterCAFinish:              ReauthAlways,    // hub/clusterca.go
	ClusterCAAbort:               ReauthAlways,    // hub/clusterca.go
	ClusterPromote:               ReauthAlways,    // hub/cluster.go: to either role
	ClusterDemote:                ReauthAlways,    // hub/cluster.go
	ClusterRemove:                ReauthAlways,    // hub/cluster.go
	ConfigImport:                 ReauthAlways,    // hub/configedit.go, hub/ai.go: every write
	DeviceShell:                  ReauthAlways,    // hub/shell.go: opening a terminal
	AutomationApply:              ReauthAlways,    // hub/automations.go: before a save is held
	RunbookSkipDangerous:         ReauthAlways,    // hub/runbooks.go: skipping a dangerous step
	DeviceCapabilitiesRaise:      ReauthAlways,    // hub/capabilities.go
	PluginBinaryUpload:           ReauthAlways,    // hub/deviceplugins.go
	DevicePluginCommandDangerous: ReauthAlways,    // hub/deviceplugins.go
}

// noReauthDangerous are the dangerous actions of the web actor that ask for
// no password again, by design: each checks a password of its own.
var noReauthDangerous = map[Action]string{
	AdminSetPassword: "it checks the current password itself",
	ApprovalApprove:  "it checks the approver's password itself (Engine.Decide)",
}

// The table asks for re-authentication exactly where reauthActions says, and
// only of actions the web actor may take at all.
func TestReauthTable(t *testing.T) {
	for _, a := range Actions() {
		if got, want := ReauthOf(a), reauthActions[a]; got != want {
			t.Errorf("%s: reauth %q, want %q", a, got, want)
		}
		if ReauthOf(a) != ReauthNever && !Admits(a, ActorWeb) {
			t.Errorf("%s asks the web actor for the password, but does not admit it", a)
		}
	}
	for a := range reauthActions {
		if _, ok := ClassOf(a); !ok {
			t.Errorf("%s is not an action", a)
		}
	}
}

// Every dangerous action the web actor may take asks for the password again,
// in every form but where a password of its own decides, or a plugin update
// that grows nothing (decision 8 of docs/design/iam-policies.md).
func TestReauthEveryDangerousWebAction(t *testing.T) {
	for _, a := range Actions() {
		if class, _ := ClassOf(a); class != Dangerous || !Admits(a, ActorWeb) {
			continue
		}
		_, exempt := noReauthDangerous[a]
		switch got := ReauthOf(a); {
		case exempt && got != ReauthNever:
			t.Errorf("%s asks for the password, but is exempt: %s", a, noReauthDangerous[a])
		case exempt:
		case a == PluginRegistryUpdate && got == ReauthSensitive:
			// Only an update that grows what the plugin may do.
		case got != ReauthAlways:
			t.Errorf("%s is dangerous for the web actor and asks for the password %q, want %q", a, got, ReauthAlways)
		}
	}
	for a := range noReauthDangerous {
		if class, _ := ClassOf(a); class != Dangerous || !Admits(a, ActorWeb) {
			t.Errorf("%s is exempt but is not a dangerous web action", a)
		}
	}
}

// NeedsReauth asks only the web actor, and a sensitive-only action only in
// its sensitive form; Sensitive adds nothing to any other action.
func TestNeedsReauth(t *testing.T) {
	for _, a := range Actions() {
		for _, kind := range actorKinds {
			for _, sensitive := range []bool{false, true} {
				want := kind == ActorWeb && (reauthActions[a] == ReauthAlways || (reauthActions[a] == ReauthSensitive && sensitive))
				if got := NeedsReauth(Request{ActorKind: kind, Action: a, Sensitive: sensitive}); got != want {
					t.Errorf("NeedsReauth(%s by %s, sensitive %v) = %v, want %v", a, kind, sensitive, got, want)
				}
			}
		}
	}
}

// oldDecide is decide as it was before the engine named what decided a
// request, copied verbatim with its mode: the oracle the decisions must
// still match.
func oldDecide(c Config, req Request) (decision, reason string) {
	r, ok := rules[req.Action]
	if !ok {
		return Deny, "unknown action"
	}
	if req.ActorID == "" {
		return Deny, "anonymous actor"
	}
	if !slices.Contains(r.actors, req.ActorKind) {
		return Deny, "actor kind not allowed"
	}
	if r.fixed || slices.Contains(r.fixedFor, req.ActorKind) {
		return Allow, ""
	}
	mode, configured := oldMode(c, r.class, req.ActorKind, req.ActorID)
	switch mode {
	case ModeAllow:
		return Allow, ""
	case ModeConfirm:
		return Confirm, ""
	}
	if !configured {
		return Deny, "dangerous action not granted to this automation"
	}
	return Deny, fmt.Sprintf("%s actions by %s are denied by the policy configuration", r.class, req.ActorKind)
}

func oldMode(c Config, class Class, kind, id string) (Mode, bool) {
	if class == Dangerous && kind == ActorAutomation && slices.Contains(c.DangerousAutomations, id) {
		return ModeAllow, true
	}
	if m, ok := c.Actors[kind][class]; ok {
		return m, true
	}
	if m, ok := c.Classes[class]; ok {
		return m, true
	}
	if class == Dangerous && kind == ActorAutomation {
		return ModeDeny, false
	}
	if class == Dangerous && kind == ActorMCP {
		return ModeConfirm, false
	}
	if class == Dangerous && kind == ActorGuest {
		return ModeDeny, false
	}
	return ModeAllow, false
}

// decisionConfigs are configurations that reach every branch of mode.
func decisionConfigs() map[string]Config {
	perKind := map[string]map[Class]Mode{}
	for i, kind := range ConfigurableActors {
		modes := []Mode{ModeAllow, ModeConfirm, ModeDeny}
		perKind[kind] = map[Class]Mode{Read: modes[i%3], Safe: modes[(i+1)%3]}
	}
	return map[string]Config{
		"defaults": {},
		"allow":    uniform(ModeAllow),
		"confirm":  uniform(ModeConfirm),
		"deny":     uniform(ModeDeny),
		"actors":   {Actors: perKind, Classes: map[Class]Mode{Dangerous: ModeConfirm}},
		"grant":    {DangerousAutomations: []string{"trusted"}, Classes: map[Class]Mode{Dangerous: ModeDeny}},
		"mixed": {
			Classes:              map[Class]Mode{Safe: ModeConfirm, Dangerous: ModeDeny},
			Actors:               map[string]map[Class]Mode{ActorWeb: {Safe: ModeAllow}, ActorMCP: {Dangerous: ModeAllow}},
			DangerousAutomations: []string{"trusted"},
		},
	}
}

// Every action, by every actor kind and id, under every configuration, is
// decided as it was before: same decision, same reason. What decided it is
// named, and agrees with the decision.
func TestDecisionsUnchanged(t *testing.T) {
	kinds := append(slices.Clone(actorKinds), "bogus")
	actions := append(Actions(), "no.such.action")
	for name, cfg := range decisionConfigs() {
		e := NewWithConfig(&memAudit{}, nil, cfg)
		for _, a := range actions {
			for _, kind := range kinds {
				for _, id := range []string{"", "id", "trusted"} {
					req := Request{ActorKind: kind, ActorID: id, Action: a}
					wantD, wantR := oldDecide(cfg, req)
					gotD, gotR, by := e.Explain(req)
					if gotD != wantD || gotR != wantR {
						t.Errorf("%s: %s by %s/%q = %s %q, want %s %q", name, a, kind, id, gotD, gotR, wantD, wantR)
					}
					if by == "" {
						t.Errorf("%s: %s by %s/%q: nothing named as deciding", name, a, kind, id)
					}
				}
			}
		}
	}
}

// What decides a request is named for each step that can decide it.
func TestDecidedBy(t *testing.T) {
	cfg := Config{
		Classes:              map[Class]Mode{Safe: ModeConfirm},
		Actors:               map[string]map[Class]Mode{ActorMCP: {Dangerous: ModeDeny}},
		DangerousAutomations: []string{"trusted"},
	}
	e := NewWithConfig(&memAudit{}, nil, cfg)
	tests := []struct {
		req  Request
		want string
	}{
		{Request{ActorKind: ActorWeb, ActorID: "a", Action: "no.such"}, ByUnknownAction},
		{Request{ActorKind: ActorWeb, Action: DeviceShell}, ByAnonymous},
		{Request{ActorKind: ActorMCP, ActorID: "a", Action: DeviceShell}, ByActorKind},
		{Request{ActorKind: ActorToken, ActorID: "a", Action: DeviceEnroll}, ByFixed},
		{Request{ActorKind: ActorAutomation, ActorID: "trusted", Action: AutomationExec}, ByGrant},
		{Request{ActorKind: ActorMCP, ActorID: "a", Action: DeviceExec}, ByActorMode(ActorMCP, Dangerous)},
		{Request{ActorKind: ActorWeb, ActorID: "a", Action: TokenCreate}, ByClassMode(Safe)},
		{Request{ActorKind: ActorAutomation, ActorID: "other", Action: AutomationExec}, ByDefault(ActorAutomation, Dangerous)},
		{Request{ActorKind: ActorWeb, ActorID: "a", Action: DeviceShell}, ByAllowDefault},
	}
	for _, tt := range tests {
		if _, _, by := e.Explain(tt.req); by != tt.want {
			t.Errorf("%s by %s/%s: decided by %q, want %q", tt.req.Action, tt.req.ActorKind, tt.req.ActorID, by, tt.want)
		}
	}
}

// decidedByOf reads what decided an audit entry.
func decidedByOf(t *testing.T, e store.AuditEntry) string {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(e.Detail, &d); err != nil {
		t.Fatalf("detail of %+v: %v", e, err)
	}
	by, _ := d[DetailDecidedBy].(string)
	return by
}

// A web request for an action that needs the password again is refused,
// audited as a denial by the re-authentication floor, unless the session
// entered it: with no check on the context, a failing one (the password not
// entered again, or wrong), or one that fails without a denial.
func TestReauthFloor(t *testing.T) {
	errNotAgain := fmt.Errorf("the admin password was not entered again in the last 5m0s: %w", ErrDenied)
	errBusy := errors.New("verifier busy")
	tests := []struct {
		name  string
		check func(context.Context) error // nil: none on the context
		cause error
	}{
		{"no check on the context", nil, ErrReauthRequired},
		{"not entered again", func(context.Context) error { return errNotAgain }, errNotAgain},
		{"check failed", func(context.Context) error { return errBusy }, errBusy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			audit := &memAudit{}
			e := New(audit)
			ctx := t.Context()
			if tt.check != nil {
				ctx = WithReauth(ctx, tt.check)
			}
			ran := false
			err := e.Do(ctx, Request{ActorKind: ActorWeb, ActorID: "192.0.2.1", Action: DeviceRevoke, Target: "pi"},
				func(context.Context) error { ran = true; return nil })
			if !errors.Is(err, ErrDenied) || !errors.Is(err, tt.cause) || ran {
				t.Fatalf("Do = %v, ran %v; want a denial wrapping %v", err, ran, tt.cause)
			}
			if by := DecidedBy(err); by != ByReauth {
				t.Errorf("DecidedBy = %q, want %q", by, ByReauth)
			}
			entries := audit.all()
			if len(entries) != 1 || entries[0].Decision != Deny || !strings.Contains(entries[0].Result, "password") ||
				decidedByOf(t, entries[0]) != ByReauth {
				t.Fatalf("audit = %+v, want one denial by the re-authentication floor", entries)
			}
		})
	}
	t.Run("entered again", func(t *testing.T) {
		audit := &memAudit{}
		err := New(audit).Do(WithReauth(t.Context(), reauthed),
			Request{ActorKind: ActorWeb, ActorID: "192.0.2.1", Action: DeviceRevoke, Target: "pi"},
			func(context.Context) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		if entries := audit.all(); len(entries) != 1 || entries[0].Decision != Allow || decidedByOf(t, entries[0]) != ByAllowDefault {
			t.Fatalf("audit = %+v, want one allow by the default", entries)
		}
	})
	t.Run("other actors are never asked", func(t *testing.T) {
		asked := false
		ctx := WithReauth(t.Context(), func(context.Context) error { asked = true; return errNotAgain })
		if err := New(&memAudit{}).Do(ctx, Request{ActorKind: ActorAdmin, ActorID: "root", Action: DeviceRevoke, Target: "pi"},
			func(context.Context) error { return nil }); err != nil || asked {
			t.Fatalf("admin: %v (asked %v)", err, asked)
		}
	})
	t.Run("a dry run is refused too", func(t *testing.T) {
		audit := &memAudit{}
		err := New(audit).Do(t.Context(), Request{ActorKind: ActorWeb, ActorID: "192.0.2.1", Action: MCPTokenCreate, DryRun: true},
			func(context.Context) error { return nil })
		if !errors.Is(err, ErrReauthRequired) {
			t.Fatalf("dry run = %v, want refused", err)
		}
		if entries := audit.all(); len(entries) != 1 || entries[0].Decision != Deny || !strings.HasPrefix(entries[0].Result, DryRun) {
			t.Fatalf("audit = %+v, want one denied dry run", entries)
		}
	})
}

// A sensitive-only action asks only in its sensitive form; marking an action
// that never asks sensitive adds nothing.
func TestReauthSensitive(t *testing.T) {
	run := func(req Request) error {
		return New(&memAudit{}).Do(t.Context(), req, func(context.Context) error { return nil })
	}
	plain := Request{ActorKind: ActorWeb, ActorID: "192.0.2.1", Action: TokenRevoke, Target: "tok"}
	if err := run(plain); err != nil {
		t.Fatalf("an ordinary token's revocation: %v", err)
	}
	hub := plain
	hub.Sensitive = true
	if err := run(hub); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("a hub-eligible token's revocation = %v, want refused", err)
	}
	never := Request{ActorKind: ActorWeb, ActorID: "192.0.2.1", Action: TokenCreate, Sensitive: true}
	if err := run(never); err != nil {
		t.Fatalf("token.create marked sensitive: %v", err)
	}
}

// Re-authentication is checked before a hold: a session that did not enter
// the password again is refused at once, and no approval is created; one
// that did is held as before (#511).
func TestReauthBeforeHold(t *testing.T) {
	audit, approvals := &memAudit{}, &autoApprovals{decision: store.ApprovalApproved}
	e := NewWithConfig(audit, approvals, confirmAll(time.Minute))
	e.poll = time.Millisecond
	req := Request{ActorKind: ActorWeb, ActorID: "192.0.2.1", Action: PluginCommandDangerous, Target: "kubernetes/drain"}
	ran := false
	err := e.Do(t.Context(), req, func(context.Context) error { ran = true; return nil })
	if !errors.Is(err, ErrReauthRequired) || ran || approvals.created != 0 {
		t.Fatalf("without re-authentication: %v, ran %v, held %d; want refused and nothing held", err, ran, approvals.created)
	}
	if entries := audit.all(); len(entries) != 1 || entries[0].Decision != Deny {
		t.Fatalf("audit = %+v, want one denial", entries)
	}

	audit2, approvals2 := &memAudit{}, &autoApprovals{decision: store.ApprovalApproved}
	e2 := NewWithConfig(audit2, approvals2, confirmAll(time.Minute))
	e2.poll = time.Millisecond
	if err := e2.Do(WithReauth(t.Context(), reauthed), req, func(context.Context) error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("with re-authentication: %v, ran %v", err, ran)
	}
	entries := audit2.all()
	if approvals2.created != 1 || len(entries) != 2 || entries[0].Decision != Confirm || entries[1].Decision != Allow {
		t.Fatalf("held %d, audit = %+v; want held, then allowed", approvals2.created, entries)
	}
	if decidedByOf(t, entries[0]) != ByClassMode(Dangerous) || decidedByOf(t, entries[1]) != ByApproval {
		t.Errorf("decided by %q, then %q", decidedByOf(t, entries[0]), decidedByOf(t, entries[1]))
	}
}

// The order of the floors: a Refusal is decided before re-authentication is
// asked for, and a Precheck only after it passed.
func TestReauthOrder(t *testing.T) {
	errUndeclared := fmt.Errorf("plugin p declares no command %q: %w", "x", ErrDenied)
	asked, prechecked := false, false
	ctx := WithReauth(t.Context(), func(context.Context) error { asked = true; return ErrReauthRequired })
	precheck := func(context.Context) error { prechecked = true; return nil }

	err := New(&memAudit{}).Do(ctx, Request{
		ActorKind: ActorWeb, ActorID: "192.0.2.1", Action: PluginCommandDangerous, Refusal: errUndeclared, Precheck: precheck,
	}, func(context.Context) error { return nil })
	if !errors.Is(err, errUndeclared) || asked || prechecked || DecidedBy(err) != ByRefusal {
		t.Fatalf("refused: %v (by %q), asked %v, prechecked %v", err, DecidedBy(err), asked, prechecked)
	}

	err = New(&memAudit{}).Do(ctx, Request{
		ActorKind: ActorWeb, ActorID: "192.0.2.1", Action: PluginCommandDangerous, Precheck: precheck,
	}, func(context.Context) error { return nil })
	if !errors.Is(err, ErrReauthRequired) || !asked || prechecked {
		t.Fatalf("no password: %v, asked %v, prechecked %v", err, asked, prechecked)
	}

	err = New(&memAudit{}).Do(WithReauth(t.Context(), reauthed), Request{
		ActorKind: ActorWeb, ActorID: "192.0.2.1", Action: DeviceCapabilitiesRaise,
		Precheck: func(context.Context) error { return ErrBeyondCeiling },
	}, func(context.Context) error { return nil })
	if !errors.Is(err, ErrBeyondCeiling) || DecidedBy(err) != ByCeiling {
		t.Fatalf("beyond the ceiling: %v (by %q)", err, DecidedBy(err))
	}
}

// The engine alone names what decided an entry: a caller's detail cannot.
func TestDecidedByReserved(t *testing.T) {
	audit := &memAudit{}
	err := New(audit).Do(t.Context(), Request{
		ActorKind: ActorAdmin, ActorID: "root", Action: TokenCreate, Detail: map[string]any{DetailDecidedBy: "forged"},
	}, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range audit.all() {
		if by := decidedByOf(t, e); by != ByAllowDefault {
			t.Fatalf("decided by %q, want %q", by, ByAllowDefault)
		}
	}
}
