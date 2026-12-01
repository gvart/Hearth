// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// pinnedPlugin is a plugin whose instance a reaches srv's URL, its
// certificate pinned by fp ("" pins nothing).
func pinnedPlugin(t *testing.T, srvURL, fp string) (*plugin, *memAudit) {
	t.Helper()
	p, audit := hostPlugin(t, "router", &Permissions{Net: []NetGrant{{Setting: "url", Fingerprint: "fingerprint"}}}, HostDeps{})
	u, _ := url.Parse(srvURL)
	settings, _ := json.Marshal(map[string]string{"url": srvURL, "fingerprint": fp})
	p.m.Instances = []RunInstance{{ID: "a", Settings: settings, Hosts: []string{u.Host}}}
	p.wasm = &wasmRuntime{}
	return p, audit
}

func certPin(srv *httptest.Server, colons bool) string {
	sum := sha256.Sum256(srv.Certificate().Raw)
	h := hex.EncodeToString(sum[:])
	if !colons {
		return h
	}
	var parts []string
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, strings.ToUpper(h[i:i+2]))
	}
	return strings.Join(parts, ":")
}

// A pin an admin set replaces the chain check of that host only: the right
// pin reaches a self-signed server, a wrong one is refused and audited, no
// pin still wants a CA, and a pin never widens the hosts reached.
func TestHTTPCertificatePins(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	other := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(other.Close)
	get := func(p *plugin, u string) error {
		_, err := call(t, p, hostHTTP, map[string]any{"url": u})
		return err
	}

	t.Run("right pin, self-signed", func(t *testing.T) {
		p, _ := pinnedPlugin(t, srv.URL, certPin(srv, true))
		if err := get(p, srv.URL+"/ubus"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("wrong pin", func(t *testing.T) {
		p, audit := pinnedPlugin(t, srv.URL, strings.Repeat("ab", 32))
		err := get(p, srv.URL)
		if err == nil || !strings.Contains(err.Error(), "not the one pinned") {
			t.Fatalf("err %v, want a pin mismatch", err)
		}
		denied := audit.find(string(policy.PluginHostCall), policy.Deny)
		if len(denied) != 1 || !strings.Contains(denied[0].Result+string(denied[0].Detail), "not the one pinned") {
			t.Fatalf("denied entries %+v, want the mismatch", denied)
		}
	})
	t.Run("no pin, self-signed", func(t *testing.T) {
		p, _ := pinnedPlugin(t, srv.URL, "")
		if err := get(p, srv.URL); err == nil || !strings.Contains(err.Error(), "certificate") {
			t.Fatalf("err %v, want the CA check to refuse it", err)
		}
	})
	t.Run("pin on another host", func(t *testing.T) {
		p, audit := pinnedPlugin(t, srv.URL, certPin(srv, false))
		if err := get(p, other.URL); err == nil {
			t.Fatal("a host no instance grants was reached")
		}
		if len(audit.find(string(policy.PluginHostCall), policy.Deny)) != 1 {
			t.Fatal("the call to another host was not denied and audited")
		}
	})
	t.Run("pin changed", func(t *testing.T) {
		p, _ := pinnedPlugin(t, srv.URL, certPin(srv, false))
		if err := get(p, srv.URL); err != nil {
			t.Fatal(err)
		}
		// The admin pins another certificate: the open connection is not reused.
		settings, _ := json.Marshal(map[string]string{"url": srv.URL, "fingerprint": strings.Repeat("ab", 32)})
		p.m.Instances[0].Settings = settings
		if err := get(p, srv.URL); err == nil {
			t.Fatal("a connection checked against the old pin was reused")
		}
	})
	t.Run("plain http to the pinned host", func(t *testing.T) {
		// The plugin asks for http:// on the pinned host:port: the login
		// would cross the network in the clear, so the hub refuses it.
		p, audit := pinnedPlugin(t, srv.URL, certPin(srv, false))
		plain := "http://" + strings.TrimPrefix(srv.URL, "https://") + "/ubus"
		err := get(p, plain)
		if err == nil || !strings.Contains(err.Error(), "pinned") {
			t.Fatalf("err %v, want plain http to a pinned host refused", err)
		}
		denied := audit.find(string(policy.PluginHostCall), policy.Deny)
		if len(denied) != 1 || !strings.Contains(denied[0].Result+string(denied[0].Detail), "plain http") {
			t.Fatalf("denied entries %+v, want the plain http refusal", denied)
		}
		// Unpinned, the same plain call goes out (and fails on TLS) as before.
		p, _ = pinnedPlugin(t, srv.URL, "")
		if err := get(p, plain); err != nil && strings.Contains(err.Error(), "pinned") {
			t.Fatalf("an unpinned host was refused as pinned: %v", err)
		}
	})
	t.Run("a URL typed in another form of the same IP", func(t *testing.T) {
		// The URL as typed is not the grant's form: the transport's dial is
		// matched, pinned and dialed as the canonical host:port.
		port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
		for _, typed := range []string{"https://[::ffff:127.0.0.1]:" + port, "https://127.0.0.1:0" + port} {
			p, _ := pinnedPlugin(t, srv.URL, certPin(srv, false))
			settings, _ := json.Marshal(map[string]string{"url": typed, "fingerprint": certPin(srv, false)})
			p.m.Instances[0].Settings = settings
			if err := get(p, typed+"/ubus"); err != nil {
				t.Errorf("%s: %v", typed, err)
			}
			// Plain http to it is still refused as pinned.
			plain := "http://" + strings.TrimPrefix(typed, "https://") + "/ubus"
			if err := get(p, plain); err == nil || !strings.Contains(err.Error(), "pinned") {
				t.Errorf("%s: err %v, want plain http to a pinned host refused", plain, err)
			}
		}
	})
	t.Run("stored pin that does not read", func(t *testing.T) {
		p, _ := pinnedPlugin(t, srv.URL, "zz")
		if err := get(p, srv.URL); err == nil {
			t.Fatal("a host with a malformed pin was reached")
		}
	})
}

// Pins are checked when an instance is saved.
func TestSettingPins(t *testing.T) {
	grants := []NetGrant{{Setting: "url", Fingerprint: "fingerprint"}}
	fp := strings.Repeat("ab", 32)
	for _, c := range []struct {
		name     string
		settings map[string]any
		want     map[string][]string
		err      string
	}{
		{"none", map[string]any{"url": "https://10.0.0.1"}, map[string][]string{}, ""},
		{"https", map[string]any{"url": "https://10.0.0.1", "fingerprint": strings.ToUpper(fp)}, map[string][]string{"10.0.0.1:443": {fp}}, ""},
		{"colons", map[string]any{"url": "https://r.lan:8443", "fingerprint": "AB:" + strings.Repeat("ab:", 30) + "AB"}, map[string][]string{"r.lan:8443": {fp}}, ""},
		{"http", map[string]any{"url": "http://10.0.0.1", "fingerprint": fp}, nil, "https"},
		{"short", map[string]any{"url": "https://10.0.0.1", "fingerprint": "abcd"}, nil, "SHA-256"},
		{"not hex", map[string]any{"url": "https://10.0.0.1", "fingerprint": strings.Repeat("zz", 32)}, nil, "SHA-256"},
	} {
		got, err := settingPins(grants, c.settings)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: err %v, want %q", c.name, err, c.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if pinsKey(got) != pinsKey(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A manifest's fingerprint grant names a plain string field and pins a
// url setting.
func TestManifestFingerprintGrant(t *testing.T) {
	schema := &SettingsSchema{Type: "object", Properties: map[string]SettingField{
		"url":         {Type: "string", Format: FormatURL},
		"host":        {Type: "string", Format: FormatHostPort},
		"fingerprint": {Type: "string"},
		"token":       {Type: "string", Secret: true},
	}}
	for _, c := range []struct {
		name string
		g    NetGrant
		ok   bool
	}{
		{"url pinned", NetGrant{Setting: "url", Fingerprint: "fingerprint"}, true},
		{"hostport", NetGrant{Setting: "host", Fingerprint: "fingerprint"}, false},
		{"static host", NetGrant{Host: "10.0.0.1:443", Fingerprint: "fingerprint"}, false},
		{"secret pin", NetGrant{Setting: "url", Fingerprint: "token"}, false},
		{"missing field", NetGrant{Setting: "url", Fingerprint: "pin"}, false},
		{"itself", NetGrant{Setting: "url", Fingerprint: "url"}, false},
	} {
		errs := (&Permissions{Net: []NetGrant{c.g}}).validate(schema)
		if (len(errs) == 0) != c.ok {
			t.Errorf("%s: %v", c.name, errors.Join(errs...))
		}
	}
}
