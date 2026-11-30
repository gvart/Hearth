// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// Revocation (plugin-ecosystem.md §2): each index lists the plugins it
// revokes. On every read the hub stops each installed plugin one matches,
// marks it revoked and audits plugin.revoke (actor hub). A revoked plugin can
// be removed, or replaced by a release that is not revoked; it never starts
// again. The official index may revoke any tier's module by its SHA-256; an
// index otherwise only its own plugins, by SHA-256 or by name and version.

// DefaultRefreshEvery is how often the hub reads the indexes of the
// plugins installed, for their revocations.
const DefaultRefreshEvery = 12 * time.Hour

// revokes is why idx revokes the release of plugin name, version and
// SHA-256 sum, if it does: own says the plugin is idx's own, which a
// revocation by name requires.
func (idx *Index) revokes(name, version, sum string, own bool) (string, bool) {
	for _, r := range idx.Revoked {
		if r.SHA256 != "" && r.SHA256 == sum && (own || idx.Tier == TierOfficial) {
			return r.Reason, true
		}
		if own && r.Name == name && slices.ContainsFunc(r.Versions, func(v string) bool { return CompareVersions(v, version) == 0 }) {
			return r.Reason, true
		}
	}
	return "", false
}

// Refresher reads the indexes the installed plugins need and applies their
// revocations. In a cluster one master runs it; it writes the revocation to
// the plugin's row, and every master's sync stops the plugin.
type Refresher struct {
	Sources  *Sources
	Installs Installs
	Policy   Policy
	// Revoked learns every revocation first, so this hub stops the plugin
	// even if the row cannot be written.
	Revoked *RevokedSet
	// Changed is called after a revocation, to sync at once; may be nil.
	Changed func(context.Context)
	Log     *slog.Logger
}

// Refresh reads the index of every plugin installed from one, and the
// official index whenever any plugin is installed, and applies their
// revocations. It reads nothing when none is installed.
func (r *Refresher) Refresh(ctx context.Context) {
	list, err := r.Installs.List(ctx)
	if err != nil && r.Log != nil {
		r.Log.WarnContext(ctx, "plugin index refresh: list the installed plugins", "err", err)
	}
	if len(list) == 0 {
		return
	}
	regs, err := r.Sources.Registries(ctx)
	if err != nil && r.Log != nil {
		r.Log.WarnContext(ctx, "plugin index refresh: list the indexes", "err", err)
	}
	for _, reg := range regs {
		if reg.TierName() != TierOfficial && !slices.ContainsFunc(list, func(in Installed) bool {
			return in.Kind == KindIndex && in.Source == reg.ID()
		}) {
			continue
		}
		idx, warn, err := r.Sources.Fetch(ctx, reg)
		if errors.Is(err, ErrIndexNotPublished) {
			continue
		}
		if err != nil {
			if r.Log != nil {
				r.Log.WarnContext(ctx, "plugin index refresh", "index", reg.ID(), "err", err)
			}
			continue
		}
		if warn != "" && r.Log != nil {
			r.Log.WarnContext(ctx, "plugin index refresh", "index", reg.ID(), "warning", warn)
		}
		r.Apply(ctx, reg, idx, list)
	}
}

// Apply revokes every plugin of list that reg's index idx revokes.
func (r *Refresher) Apply(ctx context.Context, reg *Registry, idx *Index, list []Installed) {
	n := 0
	for _, in := range list {
		if in.Revoked != "" {
			continue
		}
		own := in.Kind == KindIndex && in.Source == reg.ID()
		reason, ok := idx.revokes(in.Entry.Name, in.Entry.Version, in.Entry.SHA256, own)
		if !ok {
			continue
		}
		// Stopped here first: the store write and its audit entry may
		// fail, the stop may not.
		r.Revoked.Add(in.Entry.SHA256, reason)
		n++
		req := policy.Request{
			ActorKind: policy.ActorHub, ActorID: actorID, Action: policy.PluginRevoke, Target: in.Entry.Name,
			Detail: map[string]any{
				"plugin": in.Entry.Name, "version": in.Entry.Version, "sha256": in.Entry.SHA256, "tier": in.Tier,
				"source": in.Source, "index": reg.ID(), "index_serial": idx.Serial, "reason": reason,
			},
		}
		err := r.Policy.Do(ctx, req, func(ctx context.Context) error {
			return r.Installs.Revoke(ctx, in.Entry.Name, in.Entry.SHA256, reason)
		})
		if r.Log != nil {
			if err != nil {
				r.Log.WarnContext(ctx, "plugin revoked here; recording it failed", "plugin", in.Entry.Name, "err", err)
			} else {
				r.Log.WarnContext(ctx, "plugin revoked", "plugin", in.Entry.Name, "index", reg.ID(), "reason", reason)
			}
		}
	}
	if n > 0 && r.Changed != nil {
		r.Changed(ctx)
	}
}

// Run refreshes a minute after it starts, then every every, until ctx is
// done. every <= 0 never refreshes: nothing is read, and no revocation
// arrives.
func (r *Refresher) Run(ctx context.Context, every time.Duration) error {
	if every <= 0 {
		<-ctx.Done()
		return nil
	}
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		r.Refresh(ctx)
		t.Reset(every)
	}
}
