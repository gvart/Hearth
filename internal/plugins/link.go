// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/gvart/hearth/internal/store"
)

// Link keys (plugin-ecosystem.md §3): a device a plugin reports may carry
// keys that say which Hearth device it is (a Proxmox guest's MAC, a
// Kubernetes node's name), and the core links it in this one place: by MAC,
// then IP, then hostname. A key that two Hearth devices share links
// nothing: a wrong link is worse than none.

// Link key names.
const (
	LinkMAC      = "mac"
	LinkIP       = "ip"
	LinkHostname = "hostname"
	LinkSerial   = "serial"
	LinkK8sNode  = "k8s_node"
)

var linkKeys = []string{LinkMAC, LinkIP, LinkHostname, LinkSerial, LinkK8sNode}

// maxLinkValue bounds a link key's value.
const maxLinkValue = 128

// validLinks checks a reported device's link keys.
func validLinks(links map[string]string) error {
	for k, v := range links {
		if !slices.Contains(linkKeys, k) {
			return fmt.Errorf("unknown link key %.32q (want %s)", k, strings.Join(linkKeys, ", "))
		}
		if v == "" || len(v) > maxLinkValue {
			return fmt.Errorf("link key %s: 1 to %d bytes", k, maxLinkValue)
		}
	}
	return nil
}

// linkFacts is the part of a Hearth device's facts linking reads.
type linkFacts struct {
	Interfaces []struct {
		MAC string   `json:"mac"`
		IPs []string `json:"ips"`
	} `json:"interfaces"`
}

// Linker links plugin devices to Hearth devices: build it once per listing.
type Linker struct {
	byMAC, byIP, byHost, bySerial map[string][]string
}

// NewLinker indexes devices by the keys a plugin device links by.
func NewLinker(devices []store.Device) *Linker {
	l := &Linker{byMAC: map[string][]string{}, byIP: map[string][]string{}, byHost: map[string][]string{}, bySerial: map[string][]string{}}
	add := func(m map[string][]string, k, id string) {
		if k != "" && !slices.Contains(m[k], id) {
			m[k] = append(m[k], id)
		}
	}
	for _, d := range devices {
		var f linkFacts
		_ = json.Unmarshal(d.Facts, &f) // a device without facts links by name only
		for _, ifc := range f.Interfaces {
			add(l.byMAC, normalMAC(ifc.MAC), d.ID)
			for _, ip := range ifc.IPs {
				ip, _, _ = strings.Cut(ip, "/") // facts carry CIDR notation
				add(l.byIP, normalIP(ip), d.ID)
			}
		}
		for _, h := range linkHosts(d.Hostname) {
			add(l.byHost, h, d.ID)
		}
		add(l.bySerial, d.Labels["serial"], d.ID)
	}
	return l
}

// Link is the Hearth device links names, or "": by MAC, IP, serial (a
// device's "serial" label), then hostname or Kubernetes node name, the first
// key that names exactly one device.
func (l *Linker) Link(links map[string]string) string {
	if l == nil || len(links) == 0 {
		return ""
	}
	if id := one(l.byMAC[normalMAC(links[LinkMAC])]); id != "" {
		return id
	}
	if id := one(l.byIP[normalIP(links[LinkIP])]); id != "" {
		return id
	}
	if id := one(l.bySerial[links[LinkSerial]]); id != "" && links[LinkSerial] != "" {
		return id
	}
	var ids []string
	for _, h := range append(linkHosts(links[LinkHostname]), linkHosts(links[LinkK8sNode])...) {
		for _, id := range l.byHost[h] {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return one(ids)
}

// LinkStatuses sets the Hearth device each reported device of list links to.
func (l *Linker) LinkStatuses(list []Status) []Status {
	out := slices.Clone(list)
	for i := range out {
		devs := slices.Clone(out[i].Devices)
		for j := range devs {
			devs[j].LinkedDevice = l.Link(devs[j].Links)
		}
		out[i].Devices = devs
	}
	return out
}

func one(ids []string) string {
	if len(ids) != 1 {
		return ""
	}
	return ids[0]
}

func normalMAC(s string) string {
	s = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "-", ":"))
	if s == "00:00:00:00:00:00" {
		return ""
	}
	return s
}

func normalIP(s string) string {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || a.IsLoopback() || a.IsUnspecified() {
		return ""
	}
	return a.Unmap().String()
}

// linkHosts are the names a hostname links by: itself and its first label,
// lowercase ("pi-1.lan" links "pi-1" and "pi-1.lan").
func linkHosts(h string) []string {
	h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
	if h == "" {
		return nil
	}
	short, _, _ := strings.Cut(h, ".")
	if short == h {
		return []string{h}
	}
	return []string{h, short}
}

// HostDeviceOf is what devices.list gives of d, field by field: never its
// labels, facts beyond its addresses, or anything else it holds.
func HostDeviceOf(d store.Device, online bool) HostDevice {
	h := HostDevice{ID: d.ID, Name: d.Name, Hostname: d.Hostname, OS: d.OS, Arch: d.Arch, Online: online}
	var f linkFacts
	_ = json.Unmarshal(d.Facts, &f) // a device without facts has no addresses
	for _, ifc := range f.Interfaces {
		if mac := normalMAC(ifc.MAC); mac != "" && !slices.Contains(h.MACs, mac) {
			h.MACs = append(h.MACs, mac)
		}
		for _, ip := range ifc.IPs {
			ip, _, _ = strings.Cut(ip, "/")
			if ip = normalIP(ip); ip != "" && !slices.Contains(h.Addresses, ip) {
				h.Addresses = append(h.Addresses, ip)
			}
		}
	}
	return h
}
