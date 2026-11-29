// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"encoding/json"
	"testing"

	"github.com/gvart/hearth/internal/store"
)

func TestLinker(t *testing.T) {
	facts := func(mac string, ips ...string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"interfaces": []any{map[string]any{"mac": mac, "ips": ips}}})
		return b
	}
	l := NewLinker([]store.Device{
		{ID: "pi", Hostname: "pi-1.lan", Facts: facts("DC:A6:32:00:00:01", "10.0.0.5/24")},
		{ID: "nas", Hostname: "nas", Facts: facts("aa:bb:cc:dd:ee:ff", "10.0.0.9/24"), Labels: map[string]string{"serial": "SN1"}},
		// Two devices share this address and name: never linked by them.
		{ID: "vm1", Hostname: "dup", Facts: facts("", "10.0.0.50/24")},
		{ID: "vm2", Hostname: "dup", Facts: facts("", "10.0.0.50/24")},
	})
	for _, tc := range []struct {
		name  string
		links map[string]string
		want  string
	}{
		{"mac, any case and separator", map[string]string{LinkMAC: "dc-a6-32-00-00-01"}, "pi"},
		{"ip", map[string]string{LinkIP: "10.0.0.9"}, "nas"},
		{"short hostname", map[string]string{LinkHostname: "pi-1"}, "pi"},
		{"k8s node name", map[string]string{LinkK8sNode: "PI-1.lan"}, "pi"},
		{"serial label", map[string]string{LinkSerial: "SN1"}, "nas"},
		{"mac first", map[string]string{LinkMAC: "aa:bb:cc:dd:ee:ff", LinkIP: "10.0.0.5"}, "nas"},
		{"shared ip falls through to the name", map[string]string{LinkIP: "10.0.0.50", LinkHostname: "pi-1"}, "pi"},
		{"shared name links nothing", map[string]string{LinkHostname: "dup"}, ""},
		{"unknown", map[string]string{LinkIP: "10.9.9.9"}, ""},
		{"loopback never", map[string]string{LinkIP: "127.0.0.1"}, ""},
		{"none", nil, ""},
	} {
		if got := l.Link(tc.links); got != tc.want {
			t.Errorf("%s: Link(%v) = %q, want %q", tc.name, tc.links, got, tc.want)
		}
	}
	out := l.LinkStatuses([]Status{{Name: "p", Devices: []Device{{ID: "g", Links: map[string]string{LinkIP: "10.0.0.5"}}}}})
	if out[0].Devices[0].LinkedDevice != "pi" {
		t.Errorf("LinkStatuses = %+v", out)
	}
}

func TestDeviceLinksValidated(t *testing.T) {
	for _, tc := range []struct {
		name string
		dev  Device
		ok   bool
	}{
		{"known keys", Device{ID: "d", Links: map[string]string{LinkMAC: "aa:bb:cc:dd:ee:ff", LinkK8sNode: "n1"}}, true},
		{"unknown key", Device{ID: "d", Links: map[string]string{"owner": "x"}}, false},
		{"empty value", Device{ID: "d", Links: map[string]string{LinkIP: ""}}, false},
		{"the hub's link", Device{ID: "d", LinkedDevice: "pi"}, false},
	} {
		if err := validDevices([]Device{tc.dev}); (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// A link key holding a secret is dropped, the device kept.
	got := scrubDevices(NewScrubber("hunter22"), []Device{{ID: "d", Links: map[string]string{LinkHostname: "hunter22.lan", LinkIP: "10.0.0.1"}}})
	if len(got) != 1 || got[0].Links[LinkHostname] != "" || got[0].Links[LinkIP] != "10.0.0.1" {
		t.Errorf("scrubbed = %+v", got)
	}
}
