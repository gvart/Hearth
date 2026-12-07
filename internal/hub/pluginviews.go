// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// Plugin views (plugin-ecosystem.md §4), the API's side: what each
// installed hub plugin declares for the web UI to draw with its own
// components, its pages and device panels (ui), with the commands their
// buttons run and how many instances it runs. Read from the cluster's
// installs only, never from an index: opening Platforms reaches no
// network. Each read is plugin.view, read, decided and audited once per
// page load; the data a section shows comes from the plugin's inventory
// (GET /api/v1/plugins) or from a read command, decided on its own.
//
//	GET /api/v1/plugin-views

// PluginViewJSON is one installed hub plugin as the web UI draws it.
type PluginViewJSON struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	// Tier is official, community or custom: shown wherever its UI is.
	Tier  string   `json:"tier"`
	Kinds []string `json:"kinds"`
	// Protocol is the plugin protocol it speaks: only protocol 2 takes an
	// instance in a command.
	Protocol int `json:"protocol"`
	// Instances is one or many.
	Instances string `json:"instances"`
	// Settings says an instance has settings to fill in; Configured is
	// how many instances it has.
	Settings   bool `json:"settings"`
	Configured int  `json:"configured"`
	// UI is the manifest's ui, as the plugin declared it: the web UI
	// checks it and draws only what it knows, as text.
	UI       json.RawMessage       `json:"ui,omitempty"`
	Commands []plugins.CommandSpec `json:"commands"`
	// Revoked is why an index withdrew it: it does not run.
	Revoked string `json:"revoked,omitempty"`
	// Permissions are its permission atoms, SettingsSchema the settings of
	// an instance, Suggest the discovered hosts its manifest suggests it
	// for, and InstanceHosts the host:port each instance reaches: what the
	// Network page's Add to <plugin> needs (a field that takes a host, and
	// whether an instance reaches it already). Never a secret.
	Permissions    []string                `json:"permissions"`
	SettingsSchema *plugins.SettingsSchema `json:"settings_schema,omitempty"`
	Suggest        *plugins.Suggest        `json:"suggest,omitempty"`
	InstanceHosts  map[string][]string     `json:"instance_hosts"`
}

// PluginViewsJSON answers GET /api/v1/plugin-views.
type PluginViewsJSON struct {
	Plugins []PluginViewJSON `json:"plugins"`
	// Partial says some installed plugins could not be read, so the list
	// may miss some: why, never a secret.
	Partial string `json:"partial,omitempty"`
}

func (a *api) pluginViewRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/plugin-views", a.auth(a.listPluginViews))
}

func (a *api) listPluginViews(w http.ResponseWriter, r *http.Request) {
	out := PluginViewsJSON{Plugins: []PluginViewJSON{}}
	req := policy.Request{
		ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: policy.PluginView, Target: "plugins",
	}
	err := a.policy.Do(r.Context(), req, func(ctx context.Context) error {
		if a.registryPlugins == nil {
			return nil
		}
		list, err := a.registryPlugins.Installs.List(ctx)
		if err != nil && len(list) == 0 {
			return err
		}
		if err != nil {
			// Some rows read, some not: answer what was read, and say so.
			a.log.WarnContext(ctx, "plugin views: some installed plugins could not be read", "err", err)
			out.Partial = "Some installed plugins could not be read; see the hub's log."
		}
		for _, in := range list {
			e := in.Effective()
			commands := e.Commands
			if commands == nil {
				commands = []plugins.CommandSpec{}
			}
			insts, err := a.store.PluginInstances().List(ctx, e.Name)
			if err != nil {
				return err
			}
			hosts := map[string][]string{}
			for _, i := range insts {
				hosts[i.Instance] = nonNilArgs(i.Hosts)
			}
			out.Plugins = append(out.Plugins, PluginViewJSON{
				Name: e.Name, Version: e.Version, Description: e.Description, Tier: in.Tier,
				Kinds: nonNilArgs(e.Kinds), Protocol: max(e.Protocol, 1), Instances: e.InstanceMode(),
				Settings: e.Schema != nil && len(e.Schema.Properties) > 0, UI: e.UI, Commands: commands,
				Configured: len(insts), Revoked: in.Revoked,
				Permissions: plugins.AtomTexts(e.Atoms()), SettingsSchema: e.Schema, Suggest: e.Suggest, InstanceHosts: hosts,
			})
		}
		return nil
	})
	if err != nil {
		a.writeActionError(w, r, "list the plugins' views", err)
		return
	}
	sort.Slice(out.Plugins, func(i, j int) bool { return out.Plugins[i].Name < out.Plugins[j].Name })
	writeJSON(w, http.StatusOK, out)
}
