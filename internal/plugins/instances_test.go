// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bufio"
	"encoding/json"
	"errors"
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
