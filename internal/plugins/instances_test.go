// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"encoding/json"
	"errors"
	"slices"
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
