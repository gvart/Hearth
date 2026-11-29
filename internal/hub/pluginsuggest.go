// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/gvart/hearth/internal/plugins"
)

// SuggestedPluginJSON is an official plugin bundled into the hub and not
// turned on yet (plugin-ecosystem.md §5, first-run suggestions): turning it
// on is an install from the index Index, which needs no network.
type SuggestedPluginJSON struct {
	Name string `json:"name"`
	// Label is what its ui calls it (nav.label), such as Pi-hole; empty if
	// it names nothing.
	Label       string `json:"label,omitempty"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	Tier        string `json:"tier"`
	Index       string `json:"index"`
}

// suggestedPlugins are the bundled official plugins no one has installed,
// examples left out (they stay in Browse): none if the installs cannot be
// read, so a suggestion never names one that is installed.
func (a *api) suggestedPlugins(ctx context.Context) []SuggestedPluginJSON {
	out := []SuggestedPluginJSON{}
	if a.pluginSources == nil || a.registryPlugins == nil {
		return out
	}
	bundled := a.pluginSources.Bundled()
	if len(bundled) == 0 {
		return out
	}
	installed, err := a.registryPlugins.Installs.List(ctx)
	if err != nil {
		return out
	}
	for _, e := range bundled {
		if e.Example || slices.ContainsFunc(installed, func(in plugins.Installed) bool { return in.Entry.Name == e.Name }) {
			continue
		}
		var ui struct {
			Nav struct {
				Label string `json:"label"`
			} `json:"nav"`
		}
		_ = json.Unmarshal(e.UI, &ui) // a ui that does not parse names nothing
		out = append(out, SuggestedPluginJSON{
			Name: e.Name, Label: strings.TrimSpace(ui.Nav.Label), Version: e.Version, Description: e.Description, Tier: plugins.TierOfficial, Index: plugins.BundledIndex,
		})
	}
	return out
}
