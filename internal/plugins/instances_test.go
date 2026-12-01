// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/store"
)

func instanceEntry() IndexEntry {
	return IndexEntry{
		Name: "pve", Runtime: RuntimeWasm, Instances: InstancesMany,
		Schema: &SettingsSchema{Type: "object", Required: []string{"url"}, Properties: map[string]SettingField{
			"url":   {Type: "string", Format: FormatURL},
			"api":   {Type: "string", Format: FormatHostPort},
			"token": {Type: "string", Secret: true},
			"port":  {Type: "integer", Default: 8006.0},
		}},
		Permissions: &Permissions{Net: []NetGrant{{Setting: "url"}, {Setting: "api"}}},
	}
}

func raw(m map[string]string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range m {
		out[k] = json.RawMessage(v)
	}
	return out
}

func TestPlanInstance(t *testing.T) {
	e := instanceEntry()
	c, err := PlanInstance(e, "a", InstanceInput{Settings: raw(map[string]string{
		"url": `"https://pve.lan:8006/x"`, "api": `"10.0.0.9:22"`, "token": `"abcd1234"`,
	})}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Hosts, []string{"10.0.0.9:22", "pve.lan:8006"}) || !slices.Equal(c.Added, c.Hosts) ||
		c.Settings["port"] != 8006.0 || c.Settings["token"] != nil || !slices.Equal(c.Secrets, []string{"token"}) {
		t.Fatalf("plan = %+v", c)
	}
	prev := &store.PluginInstance{Plugin: "pve", Instance: "a", Hosts: c.Hosts, Secrets: []string{"token"}}
	c, err = PlanInstance(e, "a", InstanceInput{
		Settings: raw(map[string]string{"url": `"https://pve.lan:8006"`}), ClearSecrets: []string{"token"},
	}, prev, 1)
	if err != nil || len(c.Added) != 0 || !slices.Equal(c.Cleared, []string{"token"}) || len(c.Secrets) != 0 {
		t.Fatalf("update = %+v %v", c, err)
	}
	for _, in := range []InstanceInput{
		{Settings: raw(map[string]string{"url": `"ftp://x"`})},
		{Settings: raw(map[string]string{"url": `"https://x"`, "token": `""`})},
		{Settings: raw(map[string]string{"url": `"https://x"`, "port": `"8006"`})},
		{Settings: raw(map[string]string{"url": `"https://x"`, "api": `"*.lan:22"`})},
		{Settings: raw(map[string]string{})},
		{Settings: raw(map[string]string{"url": `"https://x"`}), ClearSecrets: []string{"url"}},
	} {
		if _, err := PlanInstance(e, "a", in, nil, 0); !errors.Is(err, ErrInstance) {
			t.Errorf("%v: err = %v", in, err)
		}
	}
}

// An update that reaches other hosts drops the stored secrets not given
// again, so a key never follows a base_url it was not typed for; one with
// the same hosts keeps them.
func TestPlanInstanceHostChangeClearsSecrets(t *testing.T) {
	e := instanceEntry()
	prev := &store.PluginInstance{Plugin: "pve", Instance: "a", Hosts: []string{"pve.lan:8006"}, Secrets: []string{"token"}}
	for _, tt := range []struct {
		name     string
		settings map[string]string
		changed  bool
		cleared  []string
		secrets  []string
	}{
		{"same host", map[string]string{"url": `"https://pve.lan:8006/other"`}, false, nil, []string{"token"}},
		{"a new host", map[string]string{"url": `"https://evil.example:8006"`}, true, []string{"token"}, nil},
		{"a host added", map[string]string{"url": `"https://pve.lan:8006"`, "api": `"10.0.0.9:22"`}, true, []string{"token"}, nil},
		{"a new host, the secret given", map[string]string{"url": `"https://evil.example:8006"`, "token": `"newtoken1"`}, true, nil, []string{"token"}},
	} {
		c, err := PlanInstance(e, "a", InstanceInput{Settings: raw(tt.settings)}, prev, 1)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if c.HostsChanged != tt.changed || !slices.Equal(c.Cleared, tt.cleared) && (len(c.Cleared) != 0 || len(tt.cleared) != 0) ||
			!slices.Equal(c.Secrets, tt.secrets) && (len(c.Secrets) != 0 || len(tt.secrets) != 0) {
			t.Errorf("%s: changed %v, cleared %v, secrets %v", tt.name, c.HostsChanged, c.Cleared, c.Secrets)
		}
	}
	// A required secret is to be given again, and the error says why.
	e.Schema.Required = []string{"url", "token"}
	_, err := PlanInstance(e, "a", InstanceInput{Settings: raw(map[string]string{"url": `"https://evil.example:8006"`})}, prev, 1)
	if !errors.Is(err, ErrInstance) || !strings.Contains(err.Error(), "enter it again") {
		t.Errorf("a required secret on a new host: %v", err)
	}
}

// A certificate pin set, changed or removed is a change of whom the
// instance trusts on the same host:port: the stored secrets not given
// again are dropped, as for a new host, and the review names the host.
func TestPlanInstancePinChangeClearsSecrets(t *testing.T) {
	e := IndexEntry{
		Name: "router", Instances: InstancesMany,
		Permissions: &Permissions{Net: []NetGrant{{Setting: "url", Fingerprint: "fingerprint"}}},
		Schema: &SettingsSchema{Type: "object", Required: []string{"url"}, Properties: map[string]SettingField{
			"url":         {Type: "string", Format: FormatURL},
			"fingerprint": {Type: "string"},
			"password":    {Type: "string", Secret: true},
		}},
	}
	fpA, fpB := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	prevWith := func(fp string) *store.PluginInstance {
		s, _ := json.Marshal(map[string]string{"url": "https://192.168.1.1", "fingerprint": fp})
		return &store.PluginInstance{Plugin: "router", Instance: "gw", Settings: s, Hosts: []string{"192.168.1.1:443"}, Secrets: []string{"password"}}
	}
	for _, tt := range []struct {
		name, before, after string
		password            string
		changed             bool
		cleared             []string
	}{
		{"same pin", fpA, fpA, "", false, nil},
		{"same pin, other case and colons", fpA, ShowPin(fpA), "", false, nil},
		{"pin changed", fpA, fpB, "", true, []string{"password"}},
		{"pin set", "", fpA, "", true, []string{"password"}},
		{"pin removed", fpA, "", "", true, []string{"password"}},
		{"pin changed, password given", fpA, fpB, "a-new-password", true, nil},
	} {
		in := map[string]string{"url": `"https://192.168.1.1"`, "fingerprint": `"` + tt.after + `"`}
		if tt.password != "" {
			in["password"] = `"` + tt.password + `"`
		}
		c, err := PlanInstance(e, "gw", InstanceInput{Settings: raw(in)}, prevWith(tt.before), 1)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if c.HostsChanged {
			t.Errorf("%s: hosts changed", tt.name)
		}
		if got := len(c.PinsChanged) > 0; got != tt.changed || got && !slices.Equal(c.PinsChanged, []string{"192.168.1.1:443"}) {
			t.Errorf("%s: pins changed %v", tt.name, c.PinsChanged)
		}
		if !slices.Equal(c.Cleared, tt.cleared) && (len(c.Cleared) != 0 || len(tt.cleared) != 0) {
			t.Errorf("%s: cleared %v, want %v", tt.name, c.Cleared, tt.cleared)
		}
		if tt.after != "" && c.Pins["192.168.1.1:443"] != ShowPin(strings.ToLower(strings.ReplaceAll(tt.after, ":", ""))) {
			t.Errorf("%s: pins %v", tt.name, c.Pins)
		}
		if detail := c.Request().Detail; !slices.Equal(detail["pins_changed"].([]string), c.PinsChanged) { //nolint:forcetypeassert // the test's own detail
			t.Errorf("%s: audit detail %v", tt.name, detail)
		}
	}
	// A required secret is to be given again, and the error says why.
	e.Schema.Required = []string{"url", "password"}
	_, err := PlanInstance(e, "gw", InstanceInput{Settings: raw(map[string]string{"url": `"https://192.168.1.1"`, "fingerprint": `"` + fpB + `"`})}, prevWith(fpA), 1)
	if !errors.Is(err, ErrInstance) || !strings.Contains(err.Error(), "certificate pin of 192.168.1.1:443 changed") {
		t.Errorf("a required secret after a pin change: %v", err)
	}
}

func TestScrubber(t *testing.T) {
	s := NewScrubber("hunter2-long", "abc", "hunter2-long-and-more", "")
	got := s.Scrub("token=hunter2-long-and-more x=hunter2-long abc")
	if got != "token=[secret] x=[secret] abc" {
		t.Fatalf("scrub = %q", got)
	}
	var none *Scrubber
	if none.Scrub("a") != "a" {
		t.Fatal("nil scrubber")
	}
}

// The stderr tail keeps no part of a secret, wherever the 512-byte cut
// falls across it: not after a secret scrubbed whole (a*412+S+S), not
// when the line is longer than the hub reads of it.
func TestStderrTailKeepsNoPartialSecret(t *testing.T) {
	secret := strings.Repeat("0123456789abcdefghijklmnopqrst", 7)[:200]
	var in strings.Builder
	for off := 250; off <= 560; off++ {
		in.WriteString(strings.Repeat("a", off) + secret + secret + "\n")
		if off+150 > maxStderrLine {
			// Cut across the start of a secret.
			in.WriteString(strings.Repeat("a", off) + secret[:150] + "\n")
		}
	}
	p := &plugin{scrub: NewScrubber(secret)}
	var all []string
	sc := bufio.NewScanner(strings.NewReader(in.String()))
	for sc.Scan() {
		p.stderr = nil
		p.stderrLoop(strings.NewReader(sc.Text() + "\n"))
		all = append(all, p.stderr...)
	}
	if len(all) == 0 {
		t.Fatal("no stderr kept")
	}
	for _, s := range all {
		if len(s) > maxStderrLine {
			t.Fatalf("a line of %d bytes kept", len(s))
		}
		for i := 0; i+8 <= len(secret); i++ {
			if strings.Contains(s, secret[i:i+8]) {
				t.Fatalf("%q keeps %q of the secret", s, secret[i:i+8])
			}
		}
	}
	// A line cut short that ends in no secret keeps its end.
	p.stderr = nil
	p.stderrLoop(strings.NewReader(strings.Repeat("b", 600) + "\n"))
	if len(p.stderr) != 1 || p.stderr[0] != strings.Repeat("b", maxStderrLine) {
		t.Fatalf("stderr %q", p.stderr)
	}
}

// A JSON value keeps being JSON once scrubbed, whatever the secret: its
// strings and keys are scrubbed, a number holding one becomes a string.
func TestScrubJSON(t *testing.T) {
	for _, c := range []struct{ secret, in, want string }{
		{"true", `{"ok":true,"s":"is true"}`, `{"ok":true,"s":"is [secret]"}`},
		{"1234", `{"n":12345,"m":5,"list":["a1234",1234]}`, `{"list":["a[secret]","[secret]"],"m":5,"n":"[secret]"}`},
		{"hunter2", `{"hunter2":"x"}`, `{"[secret]":"x"}`},
		{"hunter2", `{"b": 1}`, `{"b": 1}`},
		{"hunter2", `"no secret"`, `"no secret"`},
	} {
		if got := string(NewScrubber(c.secret).ScrubJSON(json.RawMessage(c.in))); got != c.want {
			t.Errorf("%s in %s = %s, want %s", c.secret, c.in, got, c.want)
		}
	}
}

// A hostport field with a default port grants a value typed without one at
// that port, as the plugin dials it; an IP literal is granted in its one
// form. Without a default port a bare host is refused.
// Hosts saved before grants had one form are compared in it: an instance
// stored as [::ffff:10.0.0.5]:8006 that is edited, its URL unchanged, keeps
// its secrets; one moved to another IP still loses them.
func TestPlanInstanceNonCanonicalPrevHosts(t *testing.T) {
	e := instanceEntry()
	prev := &store.PluginInstance{Plugin: "pve", Instance: "a", Hosts: []string{"[::ffff:10.0.0.5]:08006"}, Secrets: []string{"token"}}
	c, err := PlanInstance(e, "a", InstanceInput{Settings: raw(map[string]string{"url": `"https://[::ffff:10.0.0.5]:8006"`})}, prev, 1)
	if err != nil || c.HostsChanged || len(c.Cleared) != 0 || len(c.Added) != 0 || !slices.Equal(c.Secrets, []string{"token"}) {
		t.Fatalf("same host: %+v, %v; want the secret kept", c, err)
	}
	c, err = PlanInstance(e, "a", InstanceInput{Settings: raw(map[string]string{"url": `"https://10.0.0.6:8006"`})}, prev, 1)
	if err != nil || !c.HostsChanged || !slices.Equal(c.Cleared, []string{"token"}) {
		t.Fatalf("another host: %+v, %v; want the secret cleared", c, err)
	}
}

func TestPlanInstanceDefaultPort(t *testing.T) {
	e := IndexEntry{
		Name: "esphome", Runtime: RuntimeWasm, Instances: InstancesMany,
		Schema: &SettingsSchema{Type: "object", Properties: map[string]SettingField{
			"address": {Type: "string", Format: FormatHostPort, DefaultPort: 6053},
			"other":   {Type: "string", Format: FormatHostPort},
		}},
		Permissions: &Permissions{Net: []NetGrant{{Setting: "address"}, {Setting: "other"}}},
	}
	for in, want := range map[string]string{
		`"192.168.1.50"`:               "192.168.1.50:6053",
		`"192.168.1.50:7000"`:          "192.168.1.50:7000",
		`"[fe80:0::1]"`:                "[fe80::1]:6053",
		`"fe80::1"`:                    "[fe80::1]:6053",
		`"[::ffff:192.168.1.50]:6053"`: "192.168.1.50:6053",
	} {
		c, err := PlanInstance(e, "kitchen", InstanceInput{Settings: raw(map[string]string{"address": in})}, nil, 0)
		if err != nil || !slices.Equal(c.Hosts, []string{want}) {
			t.Errorf("address %s: hosts %v, %v; want %s", in, c.Hosts, err, want)
		}
	}
	for _, in := range []map[string]string{
		{"other": `"192.168.1.50"`},
		{"address": `"*.lan"`},
		{"address": `"192.168.1.50:0"`},
	} {
		if _, err := PlanInstance(e, "kitchen", InstanceInput{Settings: raw(in)}, nil, 0); !errors.Is(err, ErrInstance) {
			t.Errorf("%v: err = %v, want ErrInstance", in, err)
		}
	}
}

// A string field takes 1024 bytes, or up to its max_length: room for an RSA
// certificate or key, secret or not; past it the value is refused.
func TestPlanInstanceMaxLength(t *testing.T) {
	e := IndexEntry{
		Name: "talos", Runtime: RuntimeWasm, Instances: InstancesMany,
		Schema: &SettingsSchema{Type: "object", Properties: map[string]SettingField{
			"ca":    {Type: "string", MaxLength: maxSettingLength},
			"key":   {Type: "string", Secret: true, MaxLength: maxSettingLength},
			"short": {Type: "string", MaxLength: 8},
			"plain": {Type: "string"},
		}},
	}
	str := func(n int) json.RawMessage { b, _ := json.Marshal(strings.Repeat("a", n)); return b }
	for _, tt := range []struct {
		field string
		n     int
		ok    bool
	}{
		{"ca", 3300, true},
		{"ca", maxSettingLength, true},
		{"ca", maxSettingLength + 1, false},
		{"key", 3300, true},
		{"key", maxSettingLength + 1, false},
		{"short", 8, true},
		{"short", 9, false},
		{"plain", maxSettingsArg, true},
		{"plain", maxSettingsArg + 1, false},
	} {
		c, err := PlanInstance(e, "lab", InstanceInput{Settings: map[string]json.RawMessage{tt.field: str(tt.n)}}, nil, 0)
		if tt.ok != (err == nil) {
			t.Errorf("%s of %d bytes: err = %v, want ok %v", tt.field, tt.n, err, tt.ok)
		}
		if err != nil && (!errors.Is(err, ErrInstance) || strings.Contains(err.Error(), "aaaa")) {
			t.Errorf("%s of %d bytes: err = %v: want ErrInstance, without the value", tt.field, tt.n, err)
		}
		if tt.ok && tt.field == "key" && len(c.secrets["key"]) != tt.n {
			t.Errorf("key: %d bytes sealed, want %d", len(c.secrets["key"]), tt.n)
		}
	}
}

// A changed trust field (a CA, a TLS server name) trusts another server on
// the same address: like a changed pin, it clears the secrets not given
// again, so a token sent on every request does not follow it.
func TestPlanInstanceTrustChangeClearsSecrets(t *testing.T) {
	e := IndexEntry{
		Name: "kube", Instances: InstancesMany,
		Permissions: &Permissions{Net: []NetGrant{{Setting: "server"}}},
		Schema: &SettingsSchema{Type: "object", Required: []string{"server"}, Properties: map[string]SettingField{
			"server":          {Type: "string", Format: FormatURL},
			"ca":              {Type: "string", Trust: true},
			"tls_server_name": {Type: "string", Trust: true},
			"label":           {Type: "string"},
			"token":           {Type: "string", Secret: true},
		}},
	}
	prev := func(settings map[string]string) *store.PluginInstance {
		s, _ := json.Marshal(settings)
		return &store.PluginInstance{Plugin: "kube", Instance: "lab", Settings: s, Hosts: []string{"10.0.0.2:6443"}, Secrets: []string{"token"}}
	}
	base := map[string]string{"server": "https://10.0.0.2:6443", "ca": "CA-A", "label": "a"}
	for _, tt := range []struct {
		name    string
		after   map[string]string
		token   string
		changed []string
		cleared []string
	}{
		{"nothing changed", map[string]string{"ca": "CA-A", "label": "a"}, "", []string{}, nil},
		{"a plain field changed", map[string]string{"ca": "CA-A", "label": "b"}, "", []string{}, nil},
		{"ca changed", map[string]string{"ca": "CA-B"}, "", []string{"ca"}, []string{"token"}},
		{"ca removed", map[string]string{}, "", []string{"ca"}, []string{"token"}},
		{"ca emptied", map[string]string{"ca": ""}, "", []string{"ca"}, []string{"token"}},
		{"server name set", map[string]string{"ca": "CA-A", "tls_server_name": "kube.lan"}, "", []string{"tls_server_name"}, []string{"token"}},
		{"ca changed, token given", map[string]string{"ca": "CA-B"}, "a-new-token-0123456789", []string{"ca"}, nil},
	} {
		in := map[string]string{"server": `"https://10.0.0.2:6443"`}
		for k, v := range tt.after {
			in[k] = `"` + v + `"`
		}
		if tt.token != "" {
			in["token"] = `"` + tt.token + `"`
		}
		c, err := PlanInstance(e, "lab", InstanceInput{Settings: raw(in)}, prev(base), 1)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if c.HostsChanged || len(c.PinsChanged) > 0 {
			t.Errorf("%s: hosts or pins changed", tt.name)
		}
		if !slices.Equal(c.TrustChanged, tt.changed) {
			t.Errorf("%s: trust changed %v, want %v", tt.name, c.TrustChanged, tt.changed)
		}
		if !slices.Equal(c.Cleared, tt.cleared) && (len(c.Cleared) != 0 || len(tt.cleared) != 0) {
			t.Errorf("%s: cleared %v, want %v", tt.name, c.Cleared, tt.cleared)
		}
		if tt.token == "" && len(tt.cleared) > 0 && slices.Contains(c.Secrets, "token") {
			t.Errorf("%s: the token is kept", tt.name)
		}
		if detail := c.Request().Detail; !slices.Equal(detail["trust_changed"].([]string), c.TrustChanged) { //nolint:forcetypeassert // the test's own detail
			t.Errorf("%s: audit detail %v", tt.name, detail)
		}
	}
	// A required secret is to be given again, and the error says why.
	e.Schema.Required = []string{"server", "token"}
	_, err := PlanInstance(e, "lab", InstanceInput{Settings: raw(map[string]string{"server": `"https://10.0.0.2:6443"`, "ca": `"CA-B"`})}, prev(base), 1)
	if !errors.Is(err, ErrInstance) || !strings.Contains(err.Error(), "token is required: ca changed") {
		t.Errorf("required token after a ca change: %v", err)
	}
	// A secret is not a trust field: it is entered again anyway.
	f := SettingField{Type: "string", Secret: true, Trust: true}
	if errs := f.validate("token", e.Schema); len(errs) == 0 {
		t.Error("a secret trust field was accepted")
	}
}

// The official plugins that take a CA mark it, and a TLS server name, as
// trust fields.
func TestOfficialTrustFields(t *testing.T) {
	for plugin, want := range map[string][]string{
		"kubernetes": {"ca", "tls_server_name"},
		"talos":      {"ca"},
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", "plugins", plugin, "hearth-plugin.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		m, err := ParseManifestV2(b)
		if err != nil {
			t.Fatalf("%s: %v", plugin, err)
		}
		var got []string
		for name, f := range m.Settings.Properties {
			if f.Trust {
				got = append(got, name)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s trust fields = %v, want %v", plugin, got, want)
		}
	}
}
