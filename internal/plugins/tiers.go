// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Tiers (plugin-ecosystem.md §1). A hub plugin's tier comes from where it
// was installed from, never from the plugin: the hub records it at install.
const (
	// TierOfficial is a plugin of the official index, signed with the
	// official key compiled into the hub.
	TierOfficial = "official"
	// TierCommunity is a plugin of the community index (plugins-index/ in
	// the Hearth repo), checked by CI and signed with the community key.
	TierCommunity = "community"
	// TierCustom is anything else: a GitHub repo URL, a drop-in directory,
	// or an index the admin added. Nothing reviewed it.
	TierCustom = "custom"
)

// ValidTier reports whether t is a tier.
func ValidTier(t string) bool { return t == TierOfficial || t == TierCommunity || t == TierCustom }

// Kinds of source a hub plugin is installed from.
const (
	// KindIndex is a signed index: official, community or one the admin
	// added.
	KindIndex = "index"
	// KindRepo is a GitHub repo's release.
	KindRepo = "repo"
	// KindDropIn is a directory of <data-dir>/plugins.d on the hub's own
	// host.
	KindDropIn = "dropin"
)

// ErrReservedName is a community or custom plugin whose name an official
// one uses: it could pose as the official plugin.
var ErrReservedName = errors.New("the name is reserved for an official plugin")

// officialNames are the names of the official plugins planned
// (plugin-ecosystem.md §6), reserved whether or not the official index
// lists them yet, so a community or custom plugin cannot take one first.
var officialNames = []string{
	"anthropic", "beszel", "esphome", "hello", "kubernetes", "netalertx", "ntfy", "openai", "opnsense", "openwrt",
	"pihole", "prometheus", "proxmox", "talos", "telegram", "unifi",
}

// OfficialNames are the reserved names, sorted.
func OfficialNames() []string { return slices.Clone(officialNames) }

// CheckName refuses a plugin of tier whose name is reserved for an official
// plugin: one of officialNames, or of official, the names the official
// index lists. Names compare without case.
func CheckName(tier, name string, official []string) error {
	if tier == TierOfficial {
		return nil
	}
	n := strings.ToLower(name)
	if slices.Contains(officialNames, n) || slices.ContainsFunc(official, func(o string) bool { return strings.ToLower(o) == n }) {
		return fmt.Errorf("plugin %s: %w", name, ErrReservedName)
	}
	return nil
}
