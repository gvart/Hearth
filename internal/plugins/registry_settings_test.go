// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func args(a ...string) *[]string { return &a }

func TestCheckHost(t *testing.T) {
	for _, tt := range []struct {
		in, want string
	}{
		{"192.168.1.50:8080", "192.168.1.50:8080"},
		{"Relay.LAN:80", "relay.lan:80"},
		{" relay:443 ", "relay:443"},
		{"[2001:db8::1]:443", "[2001:db8::1]:443"},
		// An IP literal in its one form, as a dial of it is matched.
		{"[::ffff:192.168.1.50]:6053", "192.168.1.50:6053"},
		{"[fe80:0::1]:6053", "[fe80::1]:6053"},
		{"[2001:DB8:0:0::1]:443", "[2001:db8::1]:443"},
		{"relay:0080", "relay:80"},
		{"*:80", ""},
		{"*.lan:80", ""},
		{"relay.*:80", ""},
		{"relay", ""},
		{"relay:0", ""},
		{"relay:99999", ""},
		{"http://relay:80", ""},
		{"re lay:80", ""},
		{"-relay:80", ""},
		{"relay/x:80", ""},
		{"[fe80::1%eth0]:80", ""},
		{":80", ""},
	} {
		got, err := CheckHost(tt.in)
		if tt.want == "" {
			if err == nil || !errors.Is(err, ErrSettings) {
				t.Errorf("CheckHost(%q) = %q, %v; want ErrSettings", tt.in, got, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("CheckHost(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
}

func TestSettingsNormalizeAndApply(t *testing.T) {
	e := testEntry("guest", "1.0.0", "g.wasm", []byte("m"))
	e.Args = []string{"--index"}
	e.Host = HostGrants{HTTP: &HTTPGrant{Allow: []string{"192.0.2.1:80", "Hub.example:443"}}}

	if (Settings{}).Apply(e).Digest() != e.Digest() {
		t.Fatal("no settings changes the digest")
	}
	n, err := Settings{
		Args:      args("--relay", "192.168.1.50"),
		AddHosts:  []string{"relay.lan:80", "RELAY.lan:80", "192.0.2.1:80", "10.0.0.2:8080"},
		DropHosts: []string{"hub.example:443", "not.granted:1"},
	}.Normalize(e)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(n.AddHosts, []string{"10.0.0.2:8080", "relay.lan:80"}) || !slices.Equal(n.DropHosts, []string{"hub.example:443"}) {
		t.Fatalf("normalized %+v", n)
	}
	eff := n.Apply(e)
	if got := HTTPAllow(eff.Host); !slices.Equal(got, []string{"192.0.2.1:80", "10.0.0.2:8080", "relay.lan:80"}) {
		t.Fatalf("effective hosts %v", got)
	}
	if !slices.Equal(eff.Args, []string{"--relay", "192.168.1.50"}) || eff.Digest() == e.Digest() {
		t.Fatalf("effective %+v", eff)
	}
	if err := eff.Validate(); err != nil {
		t.Fatal(err)
	}
	// Settings of the same effect are equal, digests too.
	m, err := Settings{Args: args("--relay", "192.168.1.50"), AddHosts: []string{"relay.lan:80", "10.0.0.2:8080"}, DropHosts: []string{"HUB.example:443"}}.Normalize(e)
	if err != nil || m.Apply(e).Digest() != eff.Digest() {
		t.Fatalf("same settings, another digest: %+v %v", m, err)
	}

	// Narrowed to nothing: no http grant at all, still valid.
	none, err := Settings{DropHosts: []string{"192.0.2.1:80", "hub.example:443"}, Args: args()}.Normalize(e)
	if err != nil {
		t.Fatal(err)
	}
	if eff := none.Apply(e); eff.Host.HTTP != nil || eff.Args != nil || eff.Validate() != nil {
		t.Fatalf("narrowed %+v", eff)
	}
	// Extended where the index grants nothing.
	bare := e
	bare.Host = HostGrants{}
	ext, err := Settings{AddHosts: []string{"relay:80"}}.Normalize(bare)
	if err != nil || !slices.Equal(HTTPAllow(ext.Apply(bare).Host), []string{"relay:80"}) {
		t.Fatalf("extended %+v %v", ext, err)
	}

	many := make([]string, 0, maxHTTPAllow)
	for i := range maxHTTPAllow {
		many = append(many, "h"+strings.Repeat("x", i)+":80")
	}
	for name, s := range map[string]Settings{
		"wildcard":      {AddHosts: []string{"*.lan:80"}},
		"no port":       {AddHosts: []string{"relay"}},
		"bad drop":      {DropHosts: []string{"nope"}},
		"too many":      {AddHosts: many},
		"too many args": {Args: args(make([]string, maxSettingsArgs+1)...)},
		"long arg":      {Args: args(strings.Repeat("a", maxSettingsArg+1))},
		"nul arg":       {Args: args("a\x00b")},
	} {
		if _, err := s.Normalize(e); !errors.Is(err, ErrSettings) {
			t.Errorf("%s: %v, want ErrSettings", name, err)
		}
	}
}
