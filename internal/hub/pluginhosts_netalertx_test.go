// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/discovery"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// The hosts the official NetAlertX plugin answers (as its own tests show
// it does: no archived device, no Internet node, no placeholder name) merge
// as the built-in import did: its names replace a scan's, a host without
// one keeps the scan's, and every host is listed under the netalertx
// source, in one network.import entry naming the instance.
func TestNetAlertXPluginHostsMerge(t *testing.T) {
	ctx := t.Context()
	st := newTestStore(t)
	if _, err := st.NetworkHosts().RecordScan(ctx, time.Now().Add(-time.Minute), time.Hour, []store.NetworkHost{
		{MAC: "2c:cf:67:12:34:56", IP: "192.168.20.171", Hostname: "raspberrypi.local"},
		{MAC: "3c:2e:f9:00:00:03", IP: "192.168.20.70", Hostname: "macbook.local"},
	}); err != nil {
		t.Fatal(err)
	}
	f := &fakeHostsPlugins{
		running: []plugins.Manifest{{
			Name: "netalertx", Kinds: []string{plugins.PluginKindIntegration, plugins.PluginKindDiscoverySource},
			Instances: []plugins.RunInstance{{ID: "lan"}},
		}},
		hosts: map[string][]plugins.DiscoveredHost{"netalertx/lan": {
			{MAC: "2c:cf:67:12:34:56", IP: "192.168.20.171", Name: "pi5", Vendor: "Raspberry Pi Trading Ltd", Seen: time.Now().Unix()},
			{MAC: "3c:2e:f9:00:00:03", IP: "192.168.20.70", Vendor: "Apple, Inc."},
		}},
	}
	im := discovery.NewImporter(discovery.ImportConfig{
		Dynamic: PluginHostSources{Plugins: f}.Sources, Hosts: st.NetworkHosts(), Policy: policy.New(st.Audit()),
	})
	if err := im.Import(ctx); err != nil {
		t.Fatal(err)
	}
	hosts, err := st.NetworkHosts().List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]store.NetworkHost{}
	for _, h := range hosts {
		got[h.MAC] = h
	}
	if h := got["2c:cf:67:12:34:56"]; h.Hostname != "pi5" || h.HostnameSource != store.SourceNetAlertX ||
		strings.Join(h.Sources, ",") != "netalertx,scan" {
		t.Errorf("scanned host = %+v; want its NetAlertX name, sources netalertx and scan", h)
	}
	if h := got["3c:2e:f9:00:00:03"]; h.Hostname != "macbook.local" || strings.Join(h.Sources, ",") != "netalertx,scan" {
		t.Errorf("host without a NetAlertX name = %+v; want the scan's name kept", h)
	}
	entries, err := st.Audit().List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Action != string(policy.NetworkImport) || entries[0].Target != "plugin:netalertx/lan" {
		t.Errorf("audit = %+v; want one network.import entry naming the instance", entries)
	}
}
