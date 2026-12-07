// SPDX-License-Identifier: AGPL-3.0-only

package policy

import (
	"errors"
	"fmt"
)

// What decided a request: the rule table, a setting of the configuration,
// a built-in default, or a floor that no configuration lifts. Every decision
// Do makes names one (see DecidedBy and DetailDecidedBy); a mode set in the
// configuration is named by where it is set, as ByActorMode and ByClassMode
// say.
const (
	// ByUnknownAction denies an action the rule table does not list.
	ByUnknownAction = "table:unknown-action"
	// ByAnonymous denies a request without an actor id.
	ByAnonymous = "table:anonymous-actor"
	// ByActorKind denies an actor kind the action's rule does not admit.
	ByActorKind = "table:actor-kind"
	// ByFixed allows a fixed action (a protocol or recovery path).
	ByFixed = "table:fixed"
	// ByGrant allows a dangerous action of an automation listed in
	// dangerous_automations.
	ByGrant = "grant:dangerous_automations"
	// ByAllowDefault allows what nothing configured and no built-in default
	// holds or denies.
	ByAllowDefault = "allow-default"
	// ByScope denies a class beyond the credential's scope (WithScope).
	ByScope = "floor:scope"
	// ByIsolated denies what a master cut off from its cluster refuses.
	ByIsolated = "floor:isolated"
	// ByRefusal denies what the caller refused before asking
	// (Request.Refusal).
	ByRefusal = "floor:refusal"
	// ByReauth denies an action of the web actor whose session did not enter
	// the admin password again lately (the rule's Reauth).
	ByReauth = "floor:reauth"
	// ByCeiling denies an action beyond a device's capability ceiling.
	ByCeiling = "floor:ceiling"
	// ByPrecheck denies what the request's Precheck refused, other than the
	// ceiling.
	ByPrecheck = "floor:precheck"
	// ByApproval ends a held request: approved, denied, expired or
	// cancelled, as the result says.
	ByApproval = "approval"
)

// ByActorMode names the mode set for class under actors.<kind> in the
// configuration.
func ByActorMode(kind string, class Class) string {
	return fmt.Sprintf("rule:actors.%s.%s", kind, class)
}

// ByClassMode names the mode set for class under classes, for every actor
// kind.
func ByClassMode(class Class) string { return fmt.Sprintf("everyone:classes.%s", class) }

// ByDefault names the built-in default for class and actor kind.
func ByDefault(kind string, class Class) string { return fmt.Sprintf("default:%s.%s", kind, class) }

// DetailDecidedBy is the key, in the detail of every audit entry Do writes,
// of what decided the request (the By constants). Only the engine sets it.
const DetailDecidedBy = "decided_by"

// deniedError is a denial Do returns: its text and what it wraps are those
// of the denial, and it carries what decided it.
type deniedError struct {
	err error
	by  string
}

func (e *deniedError) Error() string { return e.err.Error() }
func (e *deniedError) Unwrap() error { return e.err }

// DecidedBy returns what decided the denial err, one of the By names, or ""
// for an error that is not a denial Do returned.
func DecidedBy(err error) string {
	if d := (*deniedError)(nil); errors.As(err, &d) {
		return d.by
	}
	return ""
}

// isDenial reports whether err turns a decision into a denial.
func isDenial(err error) bool { return errors.Is(err, ErrDenied) }
