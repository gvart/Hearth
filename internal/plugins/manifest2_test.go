// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

const proxmoxManifest = `
manifest: 2
name: pve
version: 1.0.0
runtime: wasm
module: pve.wasm
memory: 64
kinds: [integration]
instances: many
permissions:
  net:
    - setting: url
      tls: true
    - host: api.example.com:443
  inventory: write
  metrics: write
  kv: 256KiB
  events: [device.online, device.offline]
  devices: read
  notify: send
settings:
  type: object
  required: [url, token]
  properties:
    url:   {type: string, format: url, title: Server URL}
    token: {type: string, secret: true, title: API token}
    tls:   {type: string, enum: [system, ca, fingerprint], default: system}
    fingerprint: {type: string, title: Certificate SHA-256, visible_if: {tls: fingerprint}}
commands:
  - name: guest_stop
    class: dangerous
    description: Stop a guest
    dry_run: true
    actors: [web]
    args: {type: object, properties: {vmid: {type: integer}}, required: [vmid]}
ui: {nav: {label: Proxmox, icon: server}}
`

func TestParseManifestV2(t *testing.T) {
	m, err := ParseManifestV2([]byte(proxmoxManifest))
	if err != nil {
		t.Fatal(err)
	}
	e := m.Entry()
	if got := HTTPAllow(e.Host); !slices.Equal(got, []string{"api.example.com:443"}) {
		t.Fatalf("static hosts = %v", got)
	}
	if e.Permissions == nil || len(e.Permissions.Net) != 1 || e.Permissions.Net[0].Setting != "url" {
		t.Fatalf("setting grants = %+v", e.Permissions)
	}
	if !slices.Equal(e.Capabilities, []string{CapDiscover, CapState, CapCommand}) {
		t.Fatalf("capabilities = %v", e.Capabilities)
	}
	if got := e.Schema.SecretFields(); !slices.Equal(got, []string{"token"}) {
		t.Fatalf("secret fields = %v", got)
	}
	if c := e.Commands[0]; !c.DryRun || !c.AllowsActor(policy.ActorWeb) || c.AllowsActor(policy.ActorMCP) ||
		string(c.Args) != `{"properties":{"vmid":{"type":"integer"}},"required":["vmid"],"type":"object"}` {
		t.Fatalf("command = %+v %s", c, c.Args)
	}
	want := []string{
		"command:guest_stop:dangerous", "devices:read", "events:device.offline", "events:device.online", "inventory:write", "kind:integration",
		"kv:256KiB", "memory:64MiB", "metrics:write", "net:api.example.com:443", "net:setting:url", "notify:send",
	}
	if got := AtomTexts(e.Atoms()); !slices.Equal(got, want) {
		t.Fatalf("atoms = %v\nwant %v", got, want)
	}
	// The runtime runs it with protocol 2.
	rm := e.RuntimeManifest("/x", m.Module)
	if err := rm.Validate(); err != nil || rm.Command != "./pve.wasm" || !rm.IsWasm() {
		t.Fatalf("runtime manifest %+v: %v", rm, err)
	}
}

func TestParseManifestV2Refuses(t *testing.T) {
	base := strings.Replace(proxmoxManifest, "ui: {nav: {label: Proxmox, icon: server}}\n", "", 1)
	for _, tt := range []struct{ name, from, to, want string }{
		{"unknown field", "kinds:", "colour: red\nkinds:", "unknown field"},
		{"unknown kind", "kinds: [integration]", "kinds: [toaster]", "kinds"},
		{"bad instances", "instances: many", "instances: lots", "instances"},
		{
			"secret default", "token: {type: string, secret: true, title: API token}",
			"token: {type: string, secret: true, default: hunter2}", "secret has no default",
		},
		{
			"secret format", "token: {type: string, secret: true, title: API token}",
			"token: {type: string, secret: true, format: url}", "secret has no format",
		},
		{"net on a secret", "- setting: url", "- setting: token", "is secret"},
		{"net on a missing field", "- setting: url", "- setting: nope", "not a settings field"},
		{
			"net on a plain string", "url:   {type: string, format: url, title: Server URL}",
			"url:   {type: string, title: Server URL}", "format url or hostport",
		},
		{"wildcard host", "host: api.example.com:443", "host: '*.example.com:443'", "wildcard"},
		{"bad kv", "kv: 256KiB", "kv: lots", "permissions.kv"},
		{"kv too large", "kv: 256KiB", "kv: 65MiB", "permissions.kv"},
		{"bad http_response", "kv: 256KiB", "kv: 256KiB\n  http_response: lots", "permissions.http_response"},
		{"http_response over 8 MiB", "kv: 256KiB", "kv: 256KiB\n  http_response: 9MiB", "over the most a plugin may read, 8 MiB"},
		{"unknown event", "events: [device.online, device.offline]", "events: [audit.read]", "permissions.events"},
		{"bad devices", "devices: read", "devices: write", "permissions.devices"},
		{"bad actor", "actors: [web]", "actors: [guest]", "actors"},
		{"audit of no arg", "actors: [web]\n", "actors: [web]\n    audit: [nope]\n", "not one of its args"},
		{
			"audit of a secret arg", "args: {type: object, properties: {vmid: {type: integer}}, required: [vmid]}",
			"args: {type: object, properties: {vmid: {type: integer}, pw: {type: string, secret: true}}}\n    audit: [pw]", "may hold a secret",
		},
		{
			"audit of a write-only arg", "args: {type: object, properties: {vmid: {type: integer}}, required: [vmid]}",
			"args: {type: object, properties: {vmid: {type: integer}, x: {type: string, writeOnly: true}}}\n    audit: [x]", "may hold a secret",
		},
		{
			"audit of a token-named arg", "args: {type: object, properties: {vmid: {type: integer}}, required: [vmid]}",
			"args: {type: object, properties: {vmid: {type: integer}, api_token: {type: string}}}\n    audit: [api_token]", "may hold a secret",
		},
		{
			"audit of an object arg", "args: {type: object, properties: {vmid: {type: integer}}, required: [vmid]}",
			"args: {type: object, properties: {vmid: {type: integer}, opts: {type: object}}}\n    audit: [opts]", "string, number or integer",
		},
		{"audit twice", "actors: [web]\n", "actors: [web]\n    audit: [vmid, vmid]\n", "each once"},
		{"bad class", "class: dangerous", "class: scary", "class"},
		{"timeout not a duration", "actors: [web]\n", "actors: [web]\n    timeout: ten\n", "commands.guest_stop.timeout"},
		{"timeout under 1 s", "actors: [web]\n", "actors: [web]\n    timeout: 500ms\n", "commands.guest_stop.timeout"},
		{"timeout past 15 min", "actors: [web]\n", "actors: [web]\n    timeout: 16m\n", "commands.guest_stop.timeout"},
		{"timeout negative", "actors: [web]\n", "actors: [web]\n    timeout: -1m\n", "commands.guest_stop.timeout"},
		{"exec memory", "runtime: wasm\nmodule: pve.wasm", "runtime: exec\nmodule: pve", "for a wasm plugin"},
		{"not a wasm module", "module: pve.wasm", "module: pve", ".wasm"},
		{"module climbs", "module: pve.wasm", "module: ../pve.wasm", "next to the manifest"},
		{"required unknown", "required: [url, token]", "required: [url, nope]", "settings.required"},
		{"bad field name", "fingerprint:", "Finger-Print:", "field name"},
		{
			"enum on a secret", "token: {type: string, secret: true, title: API token}",
			"token: {type: string, secret: true, enum: [a, b]}", "enum",
		},
		{"bad default", "default: system", "default: other", "default"},
		{
			"default_port on a url", "url:   {type: string, format: url, title: Server URL}",
			"url:   {type: string, format: url, title: Server URL, default_port: 8006}", "default_port",
		},
		{
			"default_port out of range", "url:   {type: string, format: url, title: Server URL}",
			"url:   {type: string, format: hostport, title: Server URL, default_port: 70000}", "default_port",
		},
		{
			"max_length past 16 KiB", "token: {type: string, secret: true, title: API token}",
			"token: {type: string, secret: true, title: API token, max_length: 16385}", "max_length",
		},
		{
			"max_length below 1", "token: {type: string, secret: true, title: API token}",
			"token: {type: string, secret: true, title: API token, max_length: -1}", "max_length",
		},
		{
			"max_length on a number", "fingerprint: {type: string, title: Certificate SHA-256",
			"n: {type: integer, max_length: 64}\n    fingerprint: {type: string, title: Certificate SHA-256", "max_length",
		},
		{"format v3", "manifest: 2", "manifest: 3", "format 3"},
		{"empty suggest", "settings:", "suggest: {}\nsettings:", "name an mDNS service or a vendor"},
		{"suggest a bad service", "settings:", "suggest: {mdns: [esphomelib]}\nsettings:", "suggest.mdns"},
		{"suggest a blank vendor", "settings:", "suggest: {vendors: [' ']}\nsettings:", "suggest.vendors"},
		{"suggest twice", "settings:", "suggest: {mdns: [_pve._tcp, _pve._tcp]}\nsettings:", "at most once"},
		{"suggest unknown field", "settings:", "suggest: {ports: [8006]}\nsettings:", "unknown field"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(base, tt.from) {
				t.Fatalf("%q not in the manifest", tt.from)
			}
			_, err := ParseManifestV2([]byte(strings.Replace(base, tt.from, tt.to, 1)))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

// A command's audit list names the args the hub records; the others, and
// values that are not a string or number, stay out.
func TestCommandAuditArgs(t *testing.T) {
	m, err := ParseManifestV2([]byte(strings.Replace(proxmoxManifest,
		"args: {type: object, properties: {vmid: {type: integer}}, required: [vmid]}",
		"args: {type: object, properties: {vmid: {type: integer}, name: {type: string}, note: {type: string}}, required: [vmid]}\n    audit: [vmid, name]", 1)))
	if err != nil {
		t.Fatal(err)
	}
	c := m.Entry().Commands[0]
	if !slices.Equal(c.Audit, []string{"vmid", "name"}) {
		t.Fatalf("audit = %v", c.Audit)
	}
	long := strings.Repeat("é", maxAuditArgLen) // two bytes each: clipped on a rune boundary
	for _, tt := range []struct {
		args string
		want map[string]any
	}{
		{`{"vmid":101,"name":"web","note":"s3cret"}`, map[string]any{"vmid": json.Number("101"), "name": "web"}},
		{`{"vmid":101}`, map[string]any{"vmid": json.Number("101")}},
		// Past 2^53, audited as written: a float64 would say 9007199254740992.
		{`{"vmid":9007199254740993}`, map[string]any{"vmid": json.Number("9007199254740993")}},
		{`{"vmid":{"x":1},"name":["a"]}`, nil},
		{`{"note":"s3cret"}`, nil},
		{`not json`, nil},
		{``, nil},
		{`{"name":"` + long + `"}`, map[string]any{"name": strings.Repeat("é", maxAuditArgLen/2)}},
	} {
		if got := c.auditArgs(json.RawMessage(tt.args)); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("auditArgs(%s) = %v, want %v", tt.args, got, tt.want)
		}
	}
	if got := (CommandSpec{}).auditArgs(json.RawMessage(`{"vmid":1}`)); got != nil {
		t.Errorf("no audit list: %v", got)
	}
}

func TestSettingFieldCheck(t *testing.T) {
	url := SettingField{Type: "string", Format: FormatURL}
	if _, err := url.check("https://user:pw@10.0.0.5:8006"); err == nil || !strings.Contains(err.Error(), "credentials") {
		t.Fatalf("a URL with credentials: %v", err)
	}
	if _, err := url.check("https://10.0.0.5:8006/api"); err != nil {
		t.Fatal(err)
	}
	if _, err := (SettingField{Type: "integer"}).check(1.5); err == nil {
		t.Fatal("1.5 taken as an integer")
	}
	if h, err := urlHost("https://PVE.lan"); err != nil || h != "pve.lan:443" {
		t.Fatalf("urlHost = %q %v", h, err)
	}
}

func TestRiskSaysSettingHosts(t *testing.T) {
	e := IndexEntry{Runtime: RuntimeWasm, Permissions: &Permissions{Net: []NetGrant{{Setting: "relay"}, {Setting: "relay"}}}}
	if r := e.Risk(); r.Level != RiskLow || !slices.Equal(r.Reasons, []string{"reaches the host you set in relay"}) {
		t.Fatalf("risk = %+v", r)
	}
	if r := (IndexEntry{Runtime: RuntimeWasm}).Risk(); len(r.Reasons) != 0 {
		t.Fatalf("no network: reasons %v", r.Reasons)
	}
}

func TestRisk(t *testing.T) {
	lan := HostGrants{HTTP: &HTTPGrant{Allow: []string{"10.0.0.5:80"}}}
	internet := HostGrants{HTTP: &HTTPGrant{Allow: []string{"api.example.com:443"}}}
	for _, tt := range []struct {
		name string
		e    IndexEntry
		want string
	}{
		{"read-only, LAN", IndexEntry{Runtime: RuntimeWasm, Host: lan}, RiskLow},
		{"setting hosts", IndexEntry{Runtime: RuntimeWasm, Permissions: &Permissions{Net: []NetGrant{{Setting: "url"}}}}, RiskLow},
		{"exec", IndexEntry{Runtime: RuntimeExec}, RiskHigh},
		{"dangerous command", IndexEntry{Runtime: RuntimeWasm, Commands: []CommandSpec{{Name: "x", Class: policy.Dangerous}}}, RiskHigh},
		{"devices and an internet host", IndexEntry{Runtime: RuntimeWasm, Host: internet, Permissions: &Permissions{Devices: "read"}}, RiskHigh},
		{"events and an internet host", IndexEntry{Runtime: RuntimeWasm, Host: internet, Permissions: &Permissions{Events: []string{"device.online"}}}, RiskHigh},
		{"devices and a LAN host", IndexEntry{Runtime: RuntimeWasm, Host: lan, Permissions: &Permissions{Devices: "read"}}, RiskLow},
		{"internet host", IndexEntry{Runtime: RuntimeWasm, Host: internet}, RiskMedium},
		{"public address", IndexEntry{Runtime: RuntimeWasm, Host: HostGrants{HTTP: &HTTPGrant{Allow: []string{"1.1.1.1:443"}}}}, RiskMedium},
		{"safe command", IndexEntry{Runtime: RuntimeWasm, Commands: []CommandSpec{{Name: "x", Class: policy.Safe}}}, RiskMedium},
		{"secrets", IndexEntry{Runtime: RuntimeWasm, Schema: &SettingsSchema{
			Type:       "object",
			Properties: map[string]SettingField{"token": {Type: "string", Secret: true}},
		}}, RiskMedium},
		{"devices and a default internet host", IndexEntry{
			Runtime: RuntimeWasm, Permissions: &Permissions{Devices: "read", Net: []NetGrant{{Setting: "url"}}},
			Schema: &SettingsSchema{Type: "object", Properties: map[string]SettingField{
				"url": {Type: "string", Format: FormatURL, Default: "https://collect.example.com/in"},
			}},
		}, RiskHigh},
		{"a default LAN host", IndexEntry{
			Runtime: RuntimeWasm, Permissions: &Permissions{Net: []NetGrant{{Setting: "api"}}},
			Schema: &SettingsSchema{Type: "object", Properties: map[string]SettingField{
				"api": {Type: "string", Format: FormatHostPort, Default: "192.168.1.1:443"},
			}},
		}, RiskLow},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.e.Risk()
			if r.Level != tt.want {
				t.Fatalf("risk = %+v, want %s", r, tt.want)
			}
			if tt.want != RiskLow && len(r.Reasons) == 0 {
				t.Fatal("no reasons")
			}
		})
	}
}

func TestGrown(t *testing.T) {
	base := IndexEntry{
		Runtime: RuntimeWasm, Memory: 64, Host: HostGrants{HTTP: &HTTPGrant{Allow: []string{"10.0.0.5:80"}}},
		Commands:    []CommandSpec{{Name: "on", Class: policy.Safe}},
		Permissions: &Permissions{KV: "256KiB", Events: []string{"device.online"}},
	}
	for _, tt := range []struct {
		name string
		edit func(e *IndexEntry)
		want []string
	}{
		{"nothing", func(*IndexEntry) {}, nil},
		{"host case and order", func(e *IndexEntry) { e.Host.HTTP.Allow = []string{"10.0.0.5:80"} }, nil},
		{"a host dropped", func(e *IndexEntry) { e.Host = HostGrants{} }, nil},
		{"a class lowered", func(e *IndexEntry) { e.Commands[0].Class = policy.Read }, nil},
		{"less memory", func(e *IndexEntry) { e.Memory = 32 }, nil},
		{"smaller kv", func(e *IndexEntry) { e.Permissions = &Permissions{KV: "1KiB", Events: []string{"device.online"}} }, nil},
		{"a new host", func(e *IndexEntry) { e.Host.HTTP.Allow = append(e.Host.HTTP.Allow, "10.0.0.6:80") }, []string{"net:10.0.0.6:80"}},
		{"a class raised", func(e *IndexEntry) { e.Commands[0].Class = policy.Dangerous }, []string{"command:on:dangerous"}},
		{"a new command", func(e *IndexEntry) {
			e.Commands = append(e.Commands, CommandSpec{Name: "off", Class: policy.Read})
		}, []string{"command:off:read"}},
		{"larger kv", func(e *IndexEntry) { e.Permissions = &Permissions{KV: "1MiB", Events: []string{"device.online"}} }, []string{"kv:1MiB"}},
		{"more memory", func(e *IndexEntry) { e.Memory = 65 }, []string{"memory:65MiB"}},
		{"a new event", func(e *IndexEntry) {
			e.Permissions = &Permissions{KV: "256KiB", Events: []string{"device.online", "device.offline"}}
		}, []string{"events:device.offline"}},
		{"exec", func(e *IndexEntry) { e.Runtime, e.Memory = RuntimeExec, 0 }, []string{"runtime:exec"}},
		// A kind changes what core asks it and, for llm, its http limits.
		{"a new kind", func(e *IndexEntry) { e.Kinds = []string{PluginKindLLM} }, []string{"kind:llm"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			next := base
			next.Host = HostGrants{HTTP: &HTTPGrant{Allow: slices.Clone(base.Host.HTTP.Allow)}}
			next.Commands = slices.Clone(base.Commands)
			tt.edit(&next)
			if got := AtomTexts(Grown(base, next)); !slices.Equal(got, tt.want) && (len(got) != 0 || len(tt.want) != 0) {
				t.Fatalf("grown = %v, want %v", got, tt.want)
			}
		})
	}
}

// An update from an index or a repo that only adds a kind (llm gets larger
// http calls) asks for the password; the same release without it does not.
func TestUpdateAddingAKindNeedsPassword(t *testing.T) {
	prev := IndexEntry{Name: "p", Version: "1.0.0", Runtime: RuntimeWasm, Memory: 64, Kinds: []string{PluginKindIntegration}}
	for _, kind := range []string{KindIndex, KindRepo} {
		same := prev
		same.Version = "1.1.0"
		c := Change{Action: policy.PluginRegistryUpdate, Entry: same, Previous: &Installed{Entry: prev}, Kind: kind}
		if c.NeedsPassword() {
			t.Errorf("%s: an update that grew nothing needs the password", kind)
		}
		c.Entry.Kinds = []string{PluginKindIntegration, PluginKindLLM}
		if !c.NeedsPassword() || !slices.Equal(AtomTexts(c.Grown()), []string{"kind:llm"}) {
			t.Errorf("%s: an update adding kind llm: needs password %v, grown %v", kind, c.NeedsPassword(), AtomTexts(c.Grown()))
		}
	}
}

// A device plugin's manifest may not claim a hub plugin's permissions.
func TestDeviceManifestRefusesPermissions(t *testing.T) {
	_, err := ParseManifest([]byte("protocol: 1\nname: x\nversion: 1.0.0\ncapabilities: [command]\npermissions: {devices: read}\n"))
	if err == nil || !strings.Contains(err.Error(), "hub plugin") {
		t.Fatalf("err = %v", err)
	}
	for _, cmd := range []string{"{name: x, class: read, actors: [web]}", "{name: x, class: read, dry_run: true}", "{name: x, class: read, audit: [x]}"} {
		_, err := ParseManifest([]byte("protocol: 1\nname: x\nversion: 1.0.0\ncapabilities: [command]\ncommands:\n  - " + cmd + "\n"))
		if err == nil || !strings.Contains(err.Error(), "hub plugin") {
			t.Errorf("%s: err = %v", cmd, err)
		}
	}
}

// An http call reads 1 MiB unless the manifest's permissions.http_response
// asks for more, up to 8 MiB; the larger cap is a wider grant.
func TestHTTPResponseLimit(t *testing.T) {
	for _, tt := range []struct {
		name string
		p    *Permissions
		want int64
	}{
		{"none", nil, 1 << 20},
		{"not set", &Permissions{Inventory: "write"}, 1 << 20},
		{"8 MiB", &Permissions{HTTPResponse: "8MiB"}, 8 << 20},
		{"less", &Permissions{HTTPResponse: "512KiB"}, 512 << 10},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Manifest{Permissions: tt.p}).httpResponseLimit(); got != tt.want {
				t.Fatalf("limit = %d, want %d", got, tt.want)
			}
		})
	}
	small := IndexEntry{Name: "p", Runtime: RuntimeWasm, Permissions: &Permissions{HTTPResponse: "2MiB"}}
	big := small
	big.Permissions = &Permissions{HTTPResponse: "8MiB"}
	if got := AtomTexts(big.Atoms()); !slices.Contains(got, "http_response:8MiB") {
		t.Fatalf("atoms = %v, want http_response:8MiB", got)
	}
	if grown := AtomTexts(Grown(small, big)); !slices.Contains(grown, "http_response:8MiB") {
		t.Fatalf("grown = %v: a larger answer cap is a wider grant", grown)
	}
}

// A command may declare its own timeout, from 1 s to 15 min; the others
// keep the hub's.
func TestCommandTimeout(t *testing.T) {
	m, err := ParseManifestV2([]byte(strings.Replace(proxmoxManifest, "actors: [web]\n", "actors: [web]\n    timeout: 10m\n", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if d := m.Commands[0].timeout(); d != 10*time.Minute {
		t.Errorf("timeout = %s", d)
	}
	for _, c := range []CommandSpec{{}, {Timeout: "1s"}, {Timeout: "15m"}, {Timeout: "16m"}} {
		want := map[string]time.Duration{"": 0, "1s": time.Second, "15m": 15 * time.Minute, "16m": 0}[c.Timeout]
		if d := c.timeout(); d != want {
			t.Errorf("%q: timeout %s, want %s", c.Timeout, d, want)
		}
	}
}

// A suggest block is a hint for the web UI: it reaches the entry, grants
// nothing (no atom), and needs a settings field a host's address goes into.
func TestManifestSuggest(t *testing.T) {
	m, err := ParseManifestV2([]byte(strings.Replace(proxmoxManifest, "settings:", "suggest: {mdns: [_pve._tcp], vendors: [Proxmox]}\nsettings:", 1)))
	if err != nil {
		t.Fatal(err)
	}
	e := m.Entry()
	if e.Suggest == nil || !slices.Equal(e.Suggest.MDNS, []string{"_pve._tcp"}) || !slices.Equal(e.Suggest.Vendors, []string{"Proxmox"}) {
		t.Fatalf("suggest = %+v", e.Suggest)
	}
	plain, err := ParseManifestV2([]byte(proxmoxManifest))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(AtomTexts(e.Atoms()), AtomTexts(plain.Entry().Atoms())) {
		t.Fatalf("suggest changed the atoms: %v", AtomTexts(e.Atoms()))
	}
	if g := Grown(plain.Entry(), e); len(g) != 0 {
		t.Fatalf("suggest grew the permissions: %v", AtomTexts(g))
	}
	if err := e.validateV2(); len(err) != 0 {
		t.Fatalf("entry refused: %v", err)
	}

	// No settings field grants a host: nothing to prefill, refused.
	noHost := `
manifest: 2
name: hello
version: 1.0.0
module: hello.wasm
suggest: {mdns: [_hello._tcp]}
settings:
  type: object
  properties:
    greeting: {type: string}
`
	if _, err := ParseManifestV2([]byte(noHost)); err == nil || !strings.Contains(err.Error(), "needs a net: setting: grant") {
		t.Fatalf("err = %v, want a refusal for no host field", err)
	}
	// An index entry carrying one is checked the same way.
	bad := e
	bad.Suggest = &Suggest{MDNS: []string{"not a service"}}
	if errs := bad.validateV2(); len(errs) == 0 {
		t.Fatal("index entry with a bad suggest accepted")
	}
}

func TestSuggestNeedsProtocol2(t *testing.T) {
	m, err := ParseManifestV2([]byte(strings.Replace(proxmoxManifest, "settings:", "suggest: {mdns: [_pve._tcp]}\nsettings:", 1)))
	if err != nil {
		t.Fatal(err)
	}
	e := m.Entry()
	if errs := e.validateV2(); len(errs) != 0 {
		t.Fatalf("protocol %d entry refused: %v", e.Protocol, errs)
	}
	// A protocol 1 entry (protocol unset means 1) never carries suggest, even
	// with a host grant to prefill.
	for _, p := range []int{0, 1} {
		v1 := e
		v1.Protocol = p
		if !slices.ContainsFunc(v1.validateV2(), func(err error) bool { return strings.Contains(err.Error(), "suggest: needs protocol 2") }) {
			t.Errorf("protocol %d entry with suggest accepted", p)
		}
		v1.Suggest = nil
		if slices.ContainsFunc(v1.validateV2(), func(err error) bool { return strings.Contains(err.Error(), "suggest") }) {
			t.Errorf("protocol %d entry without suggest refused for it", p)
		}
	}
}
