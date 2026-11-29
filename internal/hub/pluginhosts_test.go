// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/discovery"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

type fakeHostsPlugins struct {
	running []plugins.Manifest
	hosts   map[string][]plugins.DiscoveredHost
	errs    map[string]error
	asked   []string
}

func (f *fakeHostsPlugins) Running() []plugins.Manifest { return f.running }

func (f *fakeHostsPlugins) Hosts(_ context.Context, name, instance string) ([]plugins.DiscoveredHost, error) {
	f.asked = append(f.asked, name+"/"+instance)
	return f.hosts[name+"/"+instance], f.errs[name+"/"+instance]
}

// The instances of a running discovery-source plugin feed the network
// import, under the plugin's name; plugins of other kinds are never asked.
func TestPluginHostSourcesFeedTheImport(t *testing.T) {
	st := newTestStore(t)
	seen := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	f := &fakeHostsPlugins{
		running: []plugins.Manifest{
			{
				Name: "pihole", Kinds: []string{plugins.PluginKindIntegration, plugins.PluginKindDiscoverySource},
				Instances: []plugins.RunInstance{{ID: "lan"}, {ID: "vlan"}},
			},
			{Name: "hello", Kinds: []string{plugins.PluginKindIntegration}, Instances: []plugins.RunInstance{{ID: "default"}}},
			// Running but not set up: nothing to ask.
			{Name: "other", Kinds: []string{plugins.PluginKindDiscoverySource}},
		},
		hosts: map[string][]plugins.DiscoveredHost{
			"pihole/lan": {
				{MAC: "2C:CF:67:00:00:01", IP: "192.168.1.171", Name: "pi5-reverse", Vendor: "Raspberry Pi", Seen: seen.Unix()},
				{MAC: "2c:cf:67:00:00:01", IP: "192.168.1.171", Name: "pi5", Lease: true},
			},
		},
		errs: map[string]error{"pihole/vlan": errors.New("connection refused")},
	}
	im := discovery.NewImporter(discovery.ImportConfig{
		Dynamic: PluginHostSources{Plugins: f}.Sources,
		Hosts:   st.NetworkHosts(), Policy: policy.New(st.Audit()),
	})
	if err := im.Import(t.Context()); err != nil {
		t.Fatalf("Import = %v; want the instance that answered imported", err)
	}
	if !slices.Equal(f.asked, []string{"pihole/lan", "pihole/vlan"}) {
		t.Errorf("asked %v; want both pihole instances only", f.asked)
	}
	hosts, err := st.NetworkHosts().List(t.Context())
	if err != nil || len(hosts) != 1 {
		t.Fatalf("hosts = %+v, %v", hosts, err)
	}
	h := hosts[0]
	if h.MAC != "2c:cf:67:00:00:01" || h.Hostname != "pi5" || h.HostnameSource != "pihole" ||
		!slices.Equal(h.Sources, []string{"pihole"}) || h.Vendor != "Raspberry Pi" || !h.LastSeen.Equal(seen) {
		t.Errorf("host = %+v; want the lease's name, the network table's time, source pihole", h)
	}
	entries, err := st.Audit().List(t.Context(), 5)
	if err != nil || len(entries) != 1 || entries[0].Target != "plugin:pihole/lan,plugin:pihole/vlan" {
		t.Fatalf("audit = %+v, %v; want one network.import naming both instances", entries, err)
	}

	// No discovery-source plugin set up: no import, no audit entry.
	f.running = f.running[1:]
	if err := im.Import(t.Context()); err != nil {
		t.Fatal(err)
	}
	if entries, _ := st.Audit().List(t.Context(), 5); len(entries) != 1 {
		t.Errorf("audit = %d entries; want no import without a source", len(entries))
	}
}
