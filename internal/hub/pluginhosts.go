// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"slices"
	"time"

	"github.com/gvart/hearth/internal/discovery"
	"github.com/gvart/hearth/internal/plugins"
)

// HostsPlugins is what PluginHostSources needs of the plugin manager.
type HostsPlugins interface {
	Running() []plugins.Manifest
	Hosts(ctx context.Context, name, instance string) ([]plugins.DiscoveredHost, error)
}

// PluginHostSources are the instances of the running discovery-source
// plugins, as sources of the network import (discovery.ImportConfig's
// Dynamic): each asked for the hosts it knows, on the master running it.
// Their hosts are recorded under the plugin's name, such as "pihole".
type PluginHostSources struct{ Plugins HostsPlugins }

// Sources implements discovery.ImportConfig's Dynamic.
func (s PluginHostSources) Sources() []discovery.Source {
	var out []discovery.Source
	for _, man := range s.Plugins.Running() {
		if !slices.Contains(man.Kinds, plugins.PluginKindDiscoverySource) {
			continue
		}
		for _, in := range man.Instances {
			out = append(out, pluginHostSource{p: s.Plugins, name: man.Name, instance: in.ID})
		}
	}
	return out
}

// pluginHostSource is one instance of a discovery-source plugin.
type pluginHostSource struct {
	p              HostsPlugins
	name, instance string
}

func (s pluginHostSource) Name() string { return s.name }

func (s pluginHostSource) Target() string { return "plugin:" + s.name + "/" + s.instance }

func (s pluginHostSource) Records(ctx context.Context) ([]discovery.Record, error) {
	hosts, err := s.p.Hosts(ctx, s.name, s.instance)
	if err != nil {
		return nil, err
	}
	out := make([]discovery.Record, 0, len(hosts))
	for _, h := range hosts {
		r := discovery.Record{MAC: h.MAC, IP: h.IP, Hostname: h.Name, Vendor: h.Vendor, Lease: h.Lease}
		if h.Seen > 0 {
			r.Seen = time.Unix(h.Seen, 0).UTC()
		}
		out = append(out, r)
	}
	return out, nil
}
