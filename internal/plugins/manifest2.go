// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/gvart/hearth/internal/policy"
)

// Manifest v2 (plugin-ecosystem.md §3) is the manifest of a hub plugin: an
// index entry's, a repo release's hearth-plugin.yaml, or a drop-in's. It
// declares the plugin's kinds, how many instances it runs, its permissions
// as atoms, the settings of an instance (a JSON Schema subset, with secret
// fields), its commands with the actors that may run them, and its UI
// (frozen in P3). A protocol 1 manifest of a hub plugin is lifted into the
// same model where it is parsed, so permissions, risk and growth apply to
// every hub plugin.

// ManifestFormat is the hub plugin manifest format this hub reads: the
// "manifest: 2" key of a hearth-plugin.yaml.
const ManifestFormat = 2

// Plugin kinds a v2 manifest may declare.
const (
	PluginKindIntegration     = "integration"
	PluginKindNotifier        = "notifier"
	PluginKindMetricsSource   = "metrics-source"
	PluginKindDiscoverySource = "discovery-source"
	PluginKindLLM             = "llm"
)

var pluginKinds = []string{
	PluginKindIntegration, PluginKindNotifier, PluginKindMetricsSource, PluginKindDiscoverySource, PluginKindLLM,
}

// How many instances a plugin runs.
const (
	// InstancesOne is one instance of the plugin, the default.
	InstancesOne = "one"
	// InstancesMany is one module instance per configured connection.
	InstancesMany = "many"
)

// Events a plugin may subscribe to.
var knownEvents = []string{"device.online", "device.offline", "device.added", "device.removed"}

// Limits of a v2 manifest.
const (
	maxSettingsFields = 64
	maxSettingText    = 512
	// maxSettingLength is the most a string field's max_length may be: room
	// for a PEM chain of RSA certificates or an RSA key.
	maxSettingLength = 16 << 10
	maxCommandArgs   = 16 << 10
	maxUI            = 64 << 10
	maxKV            = 64 << 20
	maxNetGrants     = 32
)

// commandActors are the actors a command may name.
var commandActors = []string{policy.ActorWeb, policy.ActorAutomation, policy.ActorMCP}

// Permissions are what a hub plugin may do besides reaching the hosts its
// host grants name. In an index entry, Net holds only the grants of
// settings fields: static hosts are its host grants (HostGrants).
type Permissions struct {
	// Net grants hosts: in a manifest, a static host:port or the host:port
	// an admin types into a settings field; in an entry, the latter only.
	Net []NetGrant `json:"net,omitempty" yaml:"net,omitempty"`
	// Inventory "write" reports devices and entities.
	Inventory string `json:"inventory,omitempty" yaml:"inventory,omitempty"`
	// Metrics "write" pushes samples to the built-in metrics store.
	Metrics string `json:"metrics,omitempty" yaml:"metrics,omitempty"`
	// KV is the size of the instance's key/value store, such as 256KiB.
	KV string `json:"kv,omitempty" yaml:"kv,omitempty"`
	// Events are the hub events the plugin subscribes to.
	Events []string `json:"events,omitempty" yaml:"events,omitempty"`
	// Devices "read" lists Hearth's devices: names, kinds, addresses, facts
	// and online state.
	Devices string `json:"devices,omitempty" yaml:"devices,omitempty"`
	// Notify "send" sends notifications.
	Notify string `json:"notify,omitempty" yaml:"notify,omitempty"`
	// HTTPResponse is the largest answer an http call reads, such as 8MiB:
	// default 1 MiB (defaultHTTPResponse), at most maxHTTPResponse.
	HTTPResponse string `json:"http_response,omitempty" yaml:"http_response,omitempty"`
}

// NetGrant is one host a plugin may reach: a static Host, or the host:port
// of the settings field Setting, granted per instance when it is saved.
type NetGrant struct {
	Host    string `json:"host,omitempty" yaml:"host,omitempty"`
	Setting string `json:"setting,omitempty" yaml:"setting,omitempty"`
	TLS     bool   `json:"tls,omitempty" yaml:"tls,omitempty"`
	// Fingerprint names a settings field (with Setting, of format url)
	// that may pin the certificate of the https host Setting grants: the
	// SHA-256 of its leaf certificate, an admin types in. With one set, the
	// hub checks that host's certificate against the pin instead of the
	// system's roots, for every http call to it; the plugin cannot set,
	// change or skip it.
	Fingerprint string `json:"fingerprint,omitempty" yaml:"fingerprint,omitempty"`
}

// IsZero reports whether p grants nothing.
func (p *Permissions) IsZero() bool {
	return p == nil || (len(p.Net) == 0 && p.Inventory == "" && p.Metrics == "" && p.KV == "" && len(p.Events) == 0 &&
		p.Devices == "" && p.Notify == "" && p.HTTPResponse == "")
}

// SettingsSchema is an instance's settings: a JSON Schema subset, an object
// of string, number, integer, boolean, enum and array-of-string fields.
type SettingsSchema struct {
	Type       string                  `json:"type"`
	Required   []string                `json:"required,omitempty"`
	Properties map[string]SettingField `json:"properties"`
}

// SettingField is one field of an instance's settings.
type SettingField struct {
	// Type is string, number, integer, boolean or array (of string).
	Type string `json:"type"`
	// Format is url (an http(s) URL without credentials) or hostport, for
	// a string.
	Format string `json:"format,omitempty"`
	// DefaultPort, for a hostport field, is the port of a value typed without
	// one: 192.168.1.50 grants and means 192.168.1.50:6053 for 6053.
	DefaultPort int `json:"default_port,omitempty"`
	// MaxLength, for a string field, is the longest value it takes, in
	// bytes: up to maxSettingLength, for a certificate or a key; 0 is
	// maxSettingsArg.
	MaxLength   int    `json:"max_length,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	// Secret is a credential: sealed at rest, never shown, logged or
	// audited, and handed only to the plugin.
	Secret bool `json:"secret,omitempty"`
	// Trust is a field that says whom the instance trusts to be its server,
	// such as a CA or a TLS server name: an update that changes it clears
	// the secrets not given again, as a changed certificate pin does.
	Trust bool     `json:"trust,omitempty"`
	Enum  []string `json:"enum,omitempty"`
	// Default is the value of a field the admin leaves out.
	Default any `json:"default,omitempty"`
	// VisibleIf shows the field only while other fields have these values.
	VisibleIf map[string]any `json:"visible_if,omitempty"`
	// Items is an array's item type: string.
	Items *SettingItems `json:"items,omitempty"`
}

// SettingItems is the item type of an array field.
type SettingItems struct {
	Type string `json:"type"`
}

// Setting field formats.
const (
	FormatURL      = "url"
	FormatHostPort = "hostport"
)

// fieldRE is what a settings field's name looks like.
var fieldRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`) })

// SecretFields are the names of s's secret fields, sorted.
func (s *SettingsSchema) SecretFields() []string {
	if s == nil {
		return nil
	}
	var out []string
	for name, f := range s.Properties {
		if f.Secret {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// ManifestV2 is a hub plugin's manifest, format 2.
type ManifestV2 struct {
	Manifest int    `json:"manifest"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	// Runtime is wasm or exec (exec for an official plugin or a drop-in).
	Runtime string `json:"runtime"`
	// Module is the .wasm file, or an exec plugin's program, relative to
	// the manifest.
	Module string   `json:"module"`
	Args   []string `json:"args,omitempty"`
	// Memory caps a WASM plugin's memory, in MiB.
	Memory      int             `json:"memory,omitempty"`
	Kinds       []string        `json:"kinds,omitempty"`
	Instances   string          `json:"instances,omitempty"`
	Permissions Permissions     `json:"permissions"`
	Settings    *SettingsSchema `json:"settings,omitempty"`
	Commands    []CommandSpec   `json:"commands,omitempty"`
	UI          json.RawMessage `json:"ui,omitempty"`
	// Description, Author, Homepage and License are shown before install.
	Description string `json:"description,omitempty"`
	Author      string `json:"author,omitempty"`
	Homepage    string `json:"homepage,omitempty"`
	License     string `json:"license,omitempty"`
	// Example marks a plugin that only shows how plugins work: listed and
	// installable, never suggested.
	Example bool `json:"example,omitempty"`
	// Suggest are the discovered hosts the web UI offers the plugin for.
	Suggest *Suggest `json:"suggest,omitempty"`
}

// Suggest says which hosts network discovery found the plugin suggests
// itself for, by what discovery records of a host: an mDNS service it
// answers for, or its vendor (from the MAC's OUI). It is a hint for the web
// UI's Add to <plugin> action, not a grant: no atom, no permission, and the
// instance it prefills is created as any other (plugin.instance.create).
// It needs a net: setting: grant: the field the host's address goes into.
type Suggest struct {
	// MDNS are mDNS service types, such as _esphomelib._tcp, matched
	// exactly.
	MDNS []string `json:"mdns,omitempty"`
	// Vendors are vendor names, matched case-insensitively as a part of the
	// host's vendor: Espressif matches "Espressif Inc.".
	Vendors []string `json:"vendors,omitempty"`
}

// Limits of a suggest block.
const (
	maxSuggest       = 8
	maxSuggestVendor = 64
)

// mdnsServiceRE is what an mDNS service type looks like: _name._tcp or
// _name._udp.
var mdnsServiceRE = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^_[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\._(tcp|udp)$`)
})

// validate checks s, of an entry whose permissions are p.
func (s *Suggest) validate(p *Permissions) []error {
	if s == nil {
		return nil
	}
	var errs []error
	if len(s.MDNS)+len(s.Vendors) == 0 {
		errs = append(errs, errors.New("suggest: name an mDNS service or a vendor"))
	}
	if len(s.MDNS) > maxSuggest || len(s.Vendors) > maxSuggest {
		errs = append(errs, fmt.Errorf("suggest: at most %d mDNS services and %d vendors", maxSuggest, maxSuggest))
	}
	for _, m := range s.MDNS {
		if !mdnsServiceRE().MatchString(m) {
			errs = append(errs, fmt.Errorf("suggest.mdns: %q: want a service type, such as _esphomelib._tcp", m))
		}
	}
	for _, v := range s.Vendors {
		if strings.TrimSpace(v) == "" || len(v) > maxSuggestVendor || strings.ContainsFunc(v, unicode.IsControl) {
			errs = append(errs, fmt.Errorf("suggest.vendors: %q: want 1-%d printable bytes", v, maxSuggestVendor))
		}
	}
	if hasDuplicate(s.MDNS) || hasDuplicate(s.Vendors) {
		errs = append(errs, errors.New("suggest: each service and vendor at most once"))
	}
	if p == nil || !slices.ContainsFunc(p.Net, func(g NetGrant) bool { return g.Setting != "" }) {
		errs = append(errs, errors.New("suggest: needs a net: setting: grant, the field a host's address goes into"))
	}
	return errs
}

// IsManifestV2 reports whether the YAML manifest b says it is format 2.
func IsManifestV2(b []byte) bool {
	var head struct {
		Manifest int `yaml:"manifest"`
	}
	return yaml.Unmarshal(b, &head) == nil && head.Manifest != 0
}

// ParseManifestV2 parses and checks a v2 manifest in YAML (or JSON).
// Unknown fields are refused.
func ParseManifestV2(b []byte) (ManifestV2, error) {
	if len(b) > maxManifest {
		return ManifestV2{}, fmt.Errorf("plugin manifest: larger than %d bytes", maxManifest)
	}
	var doc any
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return ManifestV2{}, fmt.Errorf("plugin manifest: %w", err)
	}
	j, err := json.Marshal(doc)
	if err != nil {
		return ManifestV2{}, fmt.Errorf("plugin manifest: %w", err)
	}
	var m ManifestV2
	dec := json.NewDecoder(bytes.NewReader(j))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return ManifestV2{}, fmt.Errorf("plugin manifest: %w", err)
	}
	if m.Manifest != ManifestFormat {
		return ManifestV2{}, fmt.Errorf("plugin manifest: format %d, this hub reads %d", m.Manifest, ManifestFormat)
	}
	if len(m.UI) > 0 {
		if m.UI, err = compactObject(m.UI, maxUI); err != nil {
			return ManifestV2{}, fmt.Errorf("plugin manifest: ui: %w", err)
		}
	}
	for i, c := range m.Commands {
		if len(c.Args) > 0 {
			if m.Commands[i].Args, err = compactObject(c.Args, maxCommandArgs); err != nil {
				return ManifestV2{}, fmt.Errorf("plugin manifest: commands.%s.args: %w", c.Name, err)
			}
		}
	}
	if m.Runtime == "" {
		m.Runtime = RuntimeWasm
	}
	if err := m.validate(); err != nil {
		return ManifestV2{}, fmt.Errorf("plugin manifest: %w", err)
	}
	return m, nil
}

// validate checks m, before the hub pins its module.
func (m ManifestV2) validate() error {
	var errs []error
	if !ValidVersion(m.Version) {
		errs = append(errs, fmt.Errorf("version %q: want a semantic version, such as 1.2.0", m.Version))
	}
	switch m.Runtime {
	case RuntimeWasm:
		if !strings.HasSuffix(m.Module, ".wasm") {
			errs = append(errs, fmt.Errorf("module %q: name the .wasm file", m.Module))
		}
	case RuntimeExec:
	default:
		errs = append(errs, fmt.Errorf("runtime %q: want wasm or exec", m.Runtime))
	}
	if m.Module == "" || strings.Contains(m.Module, "..") || strings.ContainsRune(m.Module, '\\') {
		errs = append(errs, fmt.Errorf("module %q: name the module or program, next to the manifest", m.Module))
	}
	for k, v := range map[string]string{"description": m.Description, "author": m.Author, "homepage": m.Homepage, "license": m.License} {
		if len(v) > maxIndexText {
			errs = append(errs, fmt.Errorf("%s: longer than %d bytes", k, maxIndexText))
		}
	}
	for _, g := range m.Permissions.Net {
		// The entry holds the grants of settings fields only: check its
		// static hosts here.
		if g.Host != "" && g.Setting != "" {
			errs = append(errs, errors.New("permissions.net: a grant names a host or a setting, not both"))
		} else if _, err := CheckHost(g.Host); g.Host != "" && err != nil {
			errs = append(errs, fmt.Errorf("permissions.net: %w", err))
		}
	}
	e := m.Entry()
	if err := e.RuntimeManifest("", m.Module).Validate(); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, e.validateV2()...)
	return errors.Join(errs...)
}

// compactObject is the JSON object b, compacted, if it is one of at most
// limit bytes.
func compactObject(b []byte, limit int) (json.RawMessage, error) {
	if len(b) > limit {
		return nil, fmt.Errorf("larger than %d bytes", limit)
	}
	var obj map[string]any
	if err := json.Unmarshal(b, &obj); err != nil || obj == nil {
		return nil, errors.New("want a JSON object")
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Entry is m as an index entry, before the hub pins where its module is:
// static hosts become its host grants, and the capabilities of protocol 1
// follow from its permissions and commands.
func (m ManifestV2) Entry() IndexEntry {
	e := IndexEntry{
		Name: m.Name, Version: m.Version, Runtime: m.Runtime, Memory: m.Memory, Args: m.Args,
		Description: m.Description, Author: m.Author, Homepage: m.Homepage, License: m.License,
		Commands: m.Commands, Kinds: m.Kinds, Instances: m.Instances, Schema: m.Settings, UI: m.UI,
		Protocol: 2, Example: m.Example, Suggest: m.Suggest,
	}
	perms := m.Permissions
	perms.Net = nil
	var hosts []string
	for _, g := range m.Permissions.Net {
		if g.Host != "" {
			hosts = append(hosts, g.Host)
			continue
		}
		perms.Net = append(perms.Net, g)
	}
	if len(hosts) > 0 {
		e.Host.HTTP = &HTTPGrant{Allow: hosts}
	}
	if !perms.IsZero() {
		e.Permissions = &perms
	}
	e.Capabilities = capabilitiesOf(e.Permissions, e.Commands)
	return e
}

// capabilitiesOf are the protocol 1 capabilities that permissions and
// commands make.
func capabilitiesOf(p *Permissions, commands []CommandSpec) []string {
	var caps []string
	if p != nil && p.Inventory == "write" {
		caps = append(caps, CapDiscover, CapState)
	}
	if len(commands) > 0 {
		caps = append(caps, CapCommand)
	}
	return caps
}

// validateV2 checks the fields of e that manifest v2 adds.
func (e IndexEntry) validateV2() []error {
	var errs []error
	for _, k := range e.Kinds {
		if !slices.Contains(pluginKinds, k) {
			errs = append(errs, fmt.Errorf("kinds: unknown %q (want %s)", k, strings.Join(pluginKinds, ", ")))
		}
	}
	if len(e.Kinds) > len(pluginKinds) || hasDuplicate(e.Kinds) {
		errs = append(errs, errors.New("kinds: each kind at most once"))
	}
	switch e.Instances {
	case "", InstancesOne, InstancesMany:
	default:
		errs = append(errs, fmt.Errorf("instances %q: want one or many", e.Instances))
	}
	errs = append(errs, e.Schema.validate()...)
	errs = append(errs, e.Permissions.validate(e.Schema)...)
	errs = append(errs, e.Suggest.validate(e.Permissions)...)
	// suggest is a manifest 2 field: a protocol 1 entry, which has no host
	// grants to prefill, never carries one.
	if e.Suggest != nil && e.protocol() < 2 {
		errs = append(errs, errors.New("suggest: needs protocol 2"))
	}
	if e.Permissions != nil && e.Permissions.Inventory == "write" && !slices.Contains(e.Capabilities, CapDiscover) {
		errs = append(errs, errors.New("permissions.inventory: write needs the discover capability"))
	}
	for _, c := range e.Commands {
		for _, a := range c.Actors {
			if !slices.Contains(commandActors, a) {
				errs = append(errs, fmt.Errorf("commands.%s.actors: %q (want web, automation or mcp)", c.Name, a))
			}
		}
		if hasDuplicate(c.Actors) {
			errs = append(errs, fmt.Errorf("commands.%s.actors: each actor at most once", c.Name))
		}
		if len(c.Args) > 0 {
			if _, err := compactObject(c.Args, maxCommandArgs); err != nil {
				errs = append(errs, fmt.Errorf("commands.%s.args: %w", c.Name, err))
			}
		}
		errs = append(errs, c.validateAudit()...)
		if err := c.validateTimeout(); err != nil {
			errs = append(errs, err)
		}
	}
	if len(e.UI) > 0 {
		if _, err := compactObject(e.UI, maxUI); err != nil {
			errs = append(errs, fmt.Errorf("ui: %w", err))
		}
	}
	return errs
}

func hasDuplicate(s []string) bool {
	seen := map[string]bool{}
	for _, v := range s {
		if seen[v] {
			return true
		}
		seen[v] = true
	}
	return false
}

// validate checks p against the settings it may grant hosts of.
func (p *Permissions) validate(s *SettingsSchema) []error {
	if p == nil {
		return nil
	}
	var errs []error
	if len(p.Net) > maxNetGrants {
		errs = append(errs, fmt.Errorf("permissions.net: at most %d", maxNetGrants))
	}
	for _, g := range p.Net {
		switch {
		case g.Host != "" && g.Setting != "":
			errs = append(errs, errors.New("permissions.net: a grant names a host or a setting, not both"))
		case g.Host != "":
			if _, err := CheckHost(g.Host); err != nil {
				errs = append(errs, fmt.Errorf("permissions.net: %w", err))
			}
		case g.Setting == "":
			errs = append(errs, errors.New("permissions.net: a grant names a host or a setting"))
		default:
			f, ok := s.field(g.Setting)
			switch {
			case !ok:
				errs = append(errs, fmt.Errorf("permissions.net: setting %q is not a settings field", g.Setting))
			case f.Secret:
				errs = append(errs, fmt.Errorf("permissions.net: setting %q is secret: a host it grants would be shown", g.Setting))
			case f.Type != "string" || (f.Format != FormatURL && f.Format != FormatHostPort):
				errs = append(errs, fmt.Errorf("permissions.net: setting %q: want a string of format url or hostport", g.Setting))
			case g.Fingerprint != "" && f.Format != FormatURL:
				errs = append(errs, fmt.Errorf("permissions.net: fingerprint %q: its setting %q must be of format url", g.Fingerprint, g.Setting))
			}
		}
		if g.Fingerprint == "" {
			continue
		}
		f, ok := s.field(g.Fingerprint)
		switch {
		case g.Setting == "":
			errs = append(errs, fmt.Errorf("permissions.net: fingerprint %q pins the host of a setting: name the setting", g.Fingerprint))
		case g.Fingerprint == g.Setting:
			errs = append(errs, fmt.Errorf("permissions.net: fingerprint %q: not its own setting field", g.Fingerprint))
		case !ok:
			errs = append(errs, fmt.Errorf("permissions.net: fingerprint %q is not a settings field", g.Fingerprint))
		case f.Secret || f.Type != "string":
			errs = append(errs, fmt.Errorf("permissions.net: fingerprint %q: want a string field, not secret", g.Fingerprint))
		}
	}
	for k, v := range map[string]string{"inventory": p.Inventory, "metrics": p.Metrics, "devices": p.Devices, "notify": p.Notify} {
		want := map[string]string{"inventory": "write", "metrics": "write", "devices": "read", "notify": "send"}[k]
		if v != "" && v != want {
			errs = append(errs, fmt.Errorf("permissions.%s: %q (want %s)", k, v, want))
		}
	}
	if p.KV != "" {
		if _, err := ParseSize(p.KV); err != nil {
			errs = append(errs, fmt.Errorf("permissions.kv: %w", err))
		}
	}
	if p.HTTPResponse != "" {
		if n, err := ParseSize(p.HTTPResponse); err != nil {
			errs = append(errs, fmt.Errorf("permissions.http_response: %w", err))
		} else if n > maxHTTPResponse {
			errs = append(errs, fmt.Errorf("permissions.http_response: %s is over the most a plugin may read, %d MiB", p.HTTPResponse, maxHTTPResponse>>20))
		}
	}
	for _, ev := range p.Events {
		if !slices.Contains(knownEvents, ev) {
			errs = append(errs, fmt.Errorf("permissions.events: unknown %q (want %s)", ev, strings.Join(knownEvents, ", ")))
		}
	}
	if hasDuplicate(p.Events) {
		errs = append(errs, errors.New("permissions.events: each event at most once"))
	}
	return errs
}

// field is the settings field name.
func (s *SettingsSchema) field(name string) (SettingField, bool) {
	if s == nil {
		return SettingField{}, false
	}
	f, ok := s.Properties[name]
	return f, ok
}

// validate checks s.
func (s *SettingsSchema) validate() []error {
	if s == nil {
		return nil
	}
	var errs []error
	if s.Type != "object" {
		errs = append(errs, fmt.Errorf("settings: type %q (want object)", s.Type))
	}
	if len(s.Properties) == 0 || len(s.Properties) > maxSettingsFields {
		errs = append(errs, fmt.Errorf("settings: want 1-%d properties", maxSettingsFields))
	}
	for _, r := range s.Required {
		if _, ok := s.Properties[r]; !ok {
			errs = append(errs, fmt.Errorf("settings.required: %q is not a property", r))
		}
	}
	if hasDuplicate(s.Required) {
		errs = append(errs, errors.New("settings.required: each field at most once"))
	}
	names := make([]string, 0, len(s.Properties))
	for n := range s.Properties {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		for _, err := range s.Properties[n].validate(n, s) {
			errs = append(errs, fmt.Errorf("settings.%s: %w", n, err))
		}
	}
	return errs
}

func (f SettingField) validate(name string, s *SettingsSchema) []error {
	var errs []error
	if !fieldRE().MatchString(name) {
		errs = append(errs, errors.New("a field name is 1-64 lower-case letters, digits and '_', a letter first"))
	}
	for _, t := range []string{f.Title, f.Description} {
		if len(t) > maxSettingText {
			errs = append(errs, fmt.Errorf("title or description longer than %d bytes", maxSettingText))
		}
	}
	switch f.Type {
	case "string", "number", "integer", "boolean":
		if f.Items != nil {
			errs = append(errs, errors.New("items are for an array"))
		}
	case "array":
		if f.Items == nil || f.Items.Type != "string" {
			errs = append(errs, errors.New("an array's items are strings"))
		}
	default:
		errs = append(errs, fmt.Errorf("type %q (want string, number, integer, boolean or array)", f.Type))
	}
	switch f.Format {
	case "":
	case FormatURL, FormatHostPort:
		if f.Type != "string" {
			errs = append(errs, fmt.Errorf("format %s is for a string", f.Format))
		}
	default:
		errs = append(errs, fmt.Errorf("format %q (want url or hostport)", f.Format))
	}
	if f.DefaultPort != 0 && (f.Format != FormatHostPort || f.DefaultPort < 1 || f.DefaultPort > 65535) {
		errs = append(errs, errors.New("default_port is a port, 1 to 65535, of a hostport field"))
	}
	if f.MaxLength != 0 && (f.Type != "string" || f.MaxLength < 1 || f.MaxLength > maxSettingLength) {
		errs = append(errs, fmt.Errorf("max_length is 1 to %d bytes, of a string field", maxSettingLength))
	}
	if len(f.Enum) > 0 && (f.Type != "string" || f.Secret || hasDuplicate(f.Enum)) {
		errs = append(errs, errors.New("an enum is of distinct strings, not secret"))
	}
	if f.Trust && f.Secret {
		errs = append(errs, errors.New("trust is of a plain field: a secret is entered again anyway"))
	}
	if f.Secret {
		if f.Type != "string" {
			errs = append(errs, errors.New("a secret is a string"))
		}
		if f.Default != nil {
			errs = append(errs, errors.New("a secret has no default: it would be shown"))
		}
		if f.Format != "" {
			// A format's error would quote the value.
			errs = append(errs, errors.New("a secret has no format: an error checking it would show it"))
		}
	}
	if f.Default != nil {
		if _, err := f.check(f.Default); err != nil {
			errs = append(errs, fmt.Errorf("default: %w", err))
		}
	}
	for k := range f.VisibleIf {
		if _, ok := s.Properties[k]; !ok || k == name {
			errs = append(errs, fmt.Errorf("visible_if: %q is not another field", k))
		}
	}
	return errs
}

// host is the host:port a hostport field's value s grants, checked: s with
// f's default port when it has none.
func (f SettingField) host(s string) (string, error) {
	if _, _, err := net.SplitHostPort(s); err != nil && f.DefaultPort > 0 {
		s = net.JoinHostPort(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "["), "]"), strconv.Itoa(f.DefaultPort))
	}
	return CheckHost(s)
}

// maxLength is the longest string f takes, in bytes.
func (f SettingField) maxLength() int {
	if f.MaxLength > 0 {
		return f.MaxLength
	}
	return maxSettingsArg
}

// check checks v, a JSON value, against f, and returns it normalized.
func (f SettingField) check(v any) (any, error) {
	switch f.Type {
	case "string":
		s, ok := v.(string)
		if !ok {
			return nil, errors.New("want a string")
		}
		if n := f.maxLength(); len(s) > n || strings.ContainsRune(s, 0) {
			return nil, fmt.Errorf("longer than %d bytes or holds a NUL", n)
		}
		if len(f.Enum) > 0 && !slices.Contains(f.Enum, s) {
			return nil, fmt.Errorf("want one of %s", strings.Join(f.Enum, ", "))
		}
		switch f.Format {
		case FormatURL:
			if _, err := urlHost(s); err != nil {
				return nil, err
			}
		case FormatHostPort:
			if _, err := f.host(s); err != nil {
				return nil, err
			}
		}
		return s, nil
	case "number", "integer":
		n, ok := v.(float64)
		if !ok {
			return nil, errors.New("want a number")
		}
		if f.Type == "integer" && n != float64(int64(n)) {
			return nil, errors.New("want an integer")
		}
		return n, nil
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil, errors.New("want true or false")
		}
		return b, nil
	case "array":
		list, ok := v.([]any)
		if !ok || len(list) > maxSettingsArgs {
			return nil, fmt.Errorf("want at most %d strings", maxSettingsArgs)
		}
		out := make([]any, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok || len(s) > maxSettingsArg || strings.ContainsRune(s, 0) {
				return nil, errors.New("want strings")
			}
			out = append(out, s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("type %q", f.Type)
}

// urlHost is the host:port of an http(s) URL without credentials.
func urlHost(s string) (string, error) {
	u, err := url.Parse(s)
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "":
		return "", errors.New("want an http(s) URL")
	case u.User != nil:
		return "", errors.New("a URL may not carry credentials: put them in a secret field")
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return CheckHost(net.JoinHostPort(u.Hostname(), port))
}

// ParseSize parses a size such as 256KiB, 1MiB or 4096 (bytes), up to 64
// MiB.
func ParseSize(s string) (int64, error) {
	n, unit := s, int64(1)
	for _, u := range []struct {
		suffix string
		mul    int64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"B", 1}} {
		if strings.HasSuffix(s, u.suffix) {
			n, unit = strings.TrimSuffix(s, u.suffix), u.mul
			break
		}
	}
	v, err := strconv.ParseInt(n, 10, 64)
	if err != nil || v <= 0 || v > maxKV/unit {
		return 0, fmt.Errorf("size %q: want 1B to 64MiB, such as 256KiB", s)
	}
	return v * unit, nil
}

// ParseHubEntry parses the hearth-plugin.yaml of a repo release: format 2,
// or a protocol 1 manifest lifted into the same model; WASM only. It returns
// the entry and the module the manifest names.
func ParseHubEntry(b []byte) (IndexEntry, string, error) {
	if IsManifestV2(b) {
		m, err := ParseManifestV2(b)
		if err != nil {
			return IndexEntry{}, "", err
		}
		if m.Runtime != RuntimeWasm || path.Base(m.Module) != strings.TrimPrefix(m.Module, "./") {
			return IndexEntry{}, "", fmt.Errorf("plugin manifest: module %q: a plugin from a repo is WASM only, its module an asset of the same release: %w",
				m.Module, ErrNotPlugin)
		}
		return m.Entry(), path.Base(m.Module), nil
	}
	m, err := ParseHubManifest(b)
	if err != nil {
		return IndexEntry{}, "", err
	}
	return entryOfV1(m), path.Base(m.Command), nil
}

// entryOfV1 lifts a protocol 1 manifest of a hub plugin: never its env.
func entryOfV1(m Manifest) IndexEntry {
	runtime := m.Runtime
	if runtime == "" {
		runtime = RuntimeExec
	}
	return IndexEntry{
		Name: m.Name, Version: m.Version, Runtime: runtime, SHA256: m.SHA256, Memory: m.Memory, Args: m.Args,
		Capabilities: m.Capabilities, Commands: m.Commands, Host: m.Host, Permissions: m.Permissions, Kinds: m.Kinds,
	}
}

// RuntimeManifest is what entry e runs with, a module or program at
// program relative to dir: protocol 1 until the runtime speaks 2.
func (e IndexEntry) RuntimeManifest(dir, program string) Manifest {
	m := e.Manifest(dir)
	m.Runtime, m.Command = e.Runtime, program
	if e.Runtime == RuntimeExec {
		m.Memory = 0
	}
	if !path.IsAbs(program) && !strings.HasPrefix(program, "./") {
		m.Command = "./" + program
	}
	return m
}

// auditArgTypes are the types of an argument a command may audit.
var auditArgTypes = []string{"string", "number", "integer"}

// sensitiveArgRE matches an argument name that says it is a credential.
var sensitiveArgRE = regexp.MustCompile(`(?i)(^|[_-])(pass(word|wd|phrase)?|secrets?|tokens?|keys?|api_?keys?|credentials?|auth|cookies?|pins?|otp|private)($|[_-])`)

// validateAudit checks c's audit list: each a declared string, number or
// integer argument, never one marked secret, write-only or a password, nor
// one whose name says it is a credential.
func (c CommandSpec) validateAudit() []error {
	if len(c.Audit) == 0 {
		return nil
	}
	var errs []error
	if len(c.Audit) > maxAuditArgs || hasDuplicate(c.Audit) {
		errs = append(errs, fmt.Errorf("commands.%s.audit: at most %d arguments, each once", c.Name, maxAuditArgs))
	}
	var schema struct {
		Properties map[string]struct {
			Type      any    `json:"type"`
			Format    string `json:"format"`
			Secret    bool   `json:"secret"`
			WriteOnly bool   `json:"writeOnly"`
		} `json:"properties"`
	}
	if len(c.Args) > 0 {
		// A schema that does not read has no properties: each name is refused.
		_ = json.Unmarshal(c.Args, &schema)
	}
	for _, name := range c.Audit {
		p, ok := schema.Properties[name]
		typ, _ := p.Type.(string)
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("commands.%s.audit: %q is not one of its args", c.Name, name))
		case !slices.Contains(auditArgTypes, typ):
			errs = append(errs, fmt.Errorf("commands.%s.audit: %q is not a string, number or integer", c.Name, name))
		case p.Secret || p.WriteOnly || p.Format == "password" || sensitiveArgRE.MatchString(name):
			errs = append(errs, fmt.Errorf("commands.%s.audit: %q may hold a secret, which is never audited", c.Name, name))
		}
	}
	return errs
}
