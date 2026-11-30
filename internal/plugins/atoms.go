// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/gvart/hearth/internal/policy"
)

// Permission atoms (plugin-ecosystem.md §3): what an entry may do, one atom
// per grant, so that two releases compare as sets. An atom has a key and,
// for kv, memory and a command's class, a level: a larger kv or memory, or a
// command whose class went up, is a wider grant of the same key.
//
//	runtime:exec            a process of the hub, outside any sandbox
//	net:<host>:<port>       a static host
//	net:setting:<field>     the host:port an admin types into a field
//	net:pin:<field>         a certificate pin an admin types into a field
//	inventory:write, metrics:write, devices:read, notify:send
//	events:<name>
//	kv:<size>               the instance's key/value store
//	memory:<MiB>MiB         a WASM module's memory
//	http_response:<size>    the largest answer its http calls read, if over 1 MiB
//	command:<name>:<class>  a command and its policy class
//	kind:<kind>             a kind it declares: what core asks it, and some
//	                        limits (an llm plugin's larger http calls)

// Atom is one permission of an entry.
type Atom struct {
	// Key names the grant; Level orders the grants of one key.
	Key   string
	Level int64
	// Text is how it is shown: runtime:exec, kv:256KiB, command:stop:safe.
	Text string
}

// classLevel orders the command classes.
var classLevel = map[policy.Class]int64{policy.Read: 1, policy.Safe: 2, policy.Dangerous: 3}

// Label is what e's ui calls the plugin (ui.nav.label), such as Pi-hole:
// what the web UI names it by. Empty if its ui names nothing (or does not
// parse), and then the UI names it by its name.
func (e IndexEntry) Label() string {
	var ui struct {
		Nav struct {
			Label string `json:"label"`
		} `json:"nav"`
	}
	if json.Unmarshal(e.UI, &ui) != nil {
		return ""
	}
	return strings.TrimSpace(ui.Nav.Label)
}

// Atoms are e's permissions, sorted by key. e is the entry that runs: its
// settings applied.
func (e IndexEntry) Atoms() []Atom {
	var out []Atom
	add := func(key string, level int64, text string) {
		out = append(out, Atom{Key: key, Level: level, Text: text})
	}
	plain := func(s string) { add(s, 0, s) }
	if e.Runtime == RuntimeExec {
		plain("runtime:exec")
	} else {
		mib := int64(e.MemoryMiB())
		add("memory", mib, fmt.Sprintf("memory:%dMiB", mib))
	}
	for _, h := range normalHosts(HTTPAllow(e.Host)) {
		plain("net:" + h)
	}
	p := e.Permissions
	if p == nil {
		p = &Permissions{}
	}
	for _, g := range p.Net {
		plain("net:setting:" + g.Setting)
		if g.Fingerprint != "" {
			// A pin replaces the chain check of the host it pins.
			plain("net:pin:" + g.Fingerprint)
		}
	}
	if p.Inventory == "write" || slices.Contains(e.Capabilities, CapDiscover) || slices.Contains(e.Capabilities, CapState) {
		plain("inventory:write")
	}
	if p.Metrics != "" {
		plain("metrics:write")
	}
	if p.Devices != "" {
		plain("devices:read")
	}
	if p.Notify != "" {
		plain("notify:send")
	}
	for _, ev := range p.Events {
		plain("events:" + ev)
	}
	if p.KV != "" {
		n, _ := ParseSize(p.KV) // validated
		add("kv", n, "kv:"+p.KV)
	}
	if p.HTTPResponse != "" {
		n, _ := ParseSize(p.HTTPResponse) // validated
		add("http_response", n, "http_response:"+p.HTTPResponse)
	}
	for _, k := range e.Kinds {
		plain("kind:" + k)
	}
	for _, c := range e.Commands {
		add("command:"+c.Name, classLevel[c.Class], "command:"+c.Name+":"+string(c.Class))
	}
	slices.SortFunc(out, func(a, b Atom) int { return strings.Compare(a.Key, b.Key) })
	return slices.CompactFunc(out, func(a, b Atom) bool { return a.Key == b.Key })
}

// AtomTexts are atoms as shown.
func AtomTexts(atoms []Atom) []string {
	out := make([]string, 0, len(atoms))
	for _, a := range atoms {
		out = append(out, a.Text)
	}
	return out
}

// Grown are the atoms of next that prev does not grant: a new key, or a
// higher level of one (a larger kv or memory, a command whose class went
// up). A command that more actors may run than before is one too, shown as
// command:<name>:actors:<the new ones>. An atom dropped or lowered is never
// one: it does not prompt.
func Grown(prev, next IndexEntry) []Atom {
	had := map[string]int64{}
	for _, a := range prev.Atoms() {
		had[a.Key] = a.Level
	}
	var out []Atom
	for _, a := range next.Atoms() {
		if l, ok := had[a.Key]; !ok || a.Level > l {
			out = append(out, a)
		}
	}
	for _, c := range next.Commands {
		old, ok := prev.command(c.Name)
		if !ok {
			continue // a new command is a new atom already
		}
		var wider []string
		for _, actor := range commandActors {
			if c.AllowsActor(actor) && !old.AllowsActor(actor) {
				wider = append(wider, actor)
			}
		}
		if len(wider) > 0 {
			key := "command:" + c.Name + ":actors:" + strings.Join(wider, ",")
			out = append(out, Atom{Key: key, Text: key})
		}
	}
	return out
}

// command is e's command named name.
func (e IndexEntry) command(name string) (CommandSpec, bool) {
	i := slices.IndexFunc(e.Commands, func(c CommandSpec) bool { return c.Name == name })
	if i < 0 {
		return CommandSpec{}, false
	}
	return e.Commands[i], true
}

// Risk levels.
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// Risk is the hub's rating of an entry's permissions, with its reasons.
type Risk struct {
	Level   string   `json:"level"`
	Reasons []string `json:"reasons"`
}

// Risk rates e (plugin-ecosystem.md §3):
//   - high: the exec runtime; a dangerous command; or devices:read or events
//     together with any static internet host (a way to send the inventory out);
//   - medium: secrets, safe commands, or a static internet host;
//   - low: the rest (read-only, LAN hosts from settings).
//
// A host granted by a setting is among the reasons at any level: the
// plugin reaches the network.
//
// It resolves no name: a static host named by a DNS name, or by an address
// that is not private, loopback or link-local, is an internet host.
func (e IndexEntry) Risk() Risk {
	r := Risk{Level: RiskLow, Reasons: []string{}}
	raise := func(level, reason string) {
		if level == RiskHigh || r.Level == RiskLow {
			r.Level = level
		}
		r.Reasons = append(r.Reasons, reason)
	}
	var internet []string
	for _, h := range append(normalHosts(HTTPAllow(e.Host)), e.defaultHosts()...) {
		if InternetHost(h) && !slices.Contains(internet, h) {
			internet = append(internet, h)
		}
	}
	if e.Runtime == RuntimeExec {
		raise(RiskHigh, "runs as a process of the hub, with the hub's access: no sandbox, and its network cannot be restricted")
	}
	var dangerous, safe []string
	for _, c := range e.Commands {
		switch c.Class {
		case policy.Dangerous:
			dangerous = append(dangerous, c.Name)
		case policy.Safe:
			safe = append(safe, c.Name)
		}
	}
	if len(dangerous) > 0 {
		raise(RiskHigh, "dangerous commands: "+strings.Join(dangerous, ", "))
	}
	p := e.Permissions
	if p == nil {
		p = &Permissions{}
	}
	if len(internet) > 0 && (p.Devices != "" || len(p.Events) > 0) {
		raise(RiskHigh, "reads Hearth's devices or events and reaches internet hosts ("+strings.Join(internet, ", ")+
			"): it could send your inventory out")
	}
	if s := e.Schema.SecretFields(); len(s) > 0 {
		raise(RiskMedium, "holds secrets: "+strings.Join(s, ", "))
	}
	if len(safe) > 0 {
		raise(RiskMedium, "safe commands: "+strings.Join(safe, ", "))
	}
	if len(internet) > 0 {
		raise(RiskMedium, "reaches internet hosts: "+strings.Join(internet, ", "))
	}
	// A host an admin types into a setting is the admin's choice: it does
	// not raise the level, but it is network access, so it is said.
	var fields []string
	for _, g := range p.Net {
		if g.Setting != "" && !slices.Contains(fields, g.Setting) {
			fields = append(fields, g.Setting)
		}
	}
	if len(fields) > 0 {
		r.Reasons = append(r.Reasons, "reaches the host you set in "+strings.Join(fields, ", "))
	}
	return r
}

// defaultHosts are the hosts the defaults of e's settings grant: an
// instance that keeps them reaches them, so they count as static hosts.
func (e IndexEntry) defaultHosts() []string {
	if e.Schema == nil {
		return nil
	}
	defaults := map[string]any{}
	for name, f := range e.Schema.Properties {
		if f.Default != nil {
			defaults[name] = f.Default
		}
	}
	hosts, err := settingHosts(e, defaults)
	if err != nil {
		return nil // validated already
	}
	return hosts
}

// InternetHost reports whether hostport, host:port, names an internet
// host: a DNS name, or an address that is not private, loopback or
// link-local.
func InternetHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return true
	}
	return !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && !a.IsLinkLocalMulticast()
}
