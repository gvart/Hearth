// SPDX-License-Identifier: AGPL-3.0-only

package policy

import (
	"context"
	"fmt"
)

// ErrReauthRequired refuses an action of the web actor that needs the admin
// password entered again (its rule's Reauth) when its context carries no way
// to tell whether the session did (see WithReauth): re-authentication fails
// closed. It matches ErrDenied.
var ErrReauthRequired = fmt.Errorf("the admin password was not entered again: %w", ErrDenied)

type reauthKey struct{}

// WithReauth returns ctx carrying check, which tells whether the web
// session making the requests on ctx entered the admin password again
// lately: nil if it did, an error matching ErrDenied if not. The hub's web
// API sets it once per request, from the session; Do runs it for an action
// whose rule needs re-authentication, before any Precheck and before a hold,
// so a refused request is never held.
func WithReauth(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, reauthKey{}, check)
}

// ReauthOf returns when action a needs re-authentication from the web actor.
func ReauthOf(a Action) Reauth { return rules[a].reauth }

// NeedsReauth reports whether req needs the admin password entered again:
// only ever for the web actor, by its rule, and for a rule that asks only in
// a sensitive form, when req is marked Sensitive.
func NeedsReauth(req Request) bool {
	if req.ActorKind != ActorWeb {
		return false
	}
	switch rules[req.Action].reauth {
	case ReauthAlways:
		return true
	case ReauthSensitive:
		return req.Sensitive
	}
	return false
}

// checkSessionReauth runs the re-authentication check ctx carries. A
// missing check, or one that fails without a denial, refuses.
func checkSessionReauth(ctx context.Context) error {
	check, _ := ctx.Value(reauthKey{}).(func(context.Context) error)
	if check == nil {
		return ErrReauthRequired
	}
	if err := check(ctx); err != nil {
		if isDenial(err) {
			return err
		}
		return fmt.Errorf("%w (%w)", ErrReauthRequired, err)
	}
	return nil
}
