// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// Certificate pins (permissions.net fingerprint): an admin may pin the
// certificate of the https host an instance's url setting grants, by the
// SHA-256 of its leaf certificate (DER), in hex, as `openssl x509
// -fingerprint -sha256` prints it. The hub then checks that host:port's
// certificate against the pin, and only against it, for every http call:
// a self-signed router or firewall is reached without turning
// verification off. The plugin cannot set, change or skip a pin: it comes
// from the settings an admin saved, a dangerous action asking the
// password again.

// normalizePin returns a SHA-256 fingerprint as lower-case hex, from the
// AA:BB:… form openssl prints or plain hex.
func normalizePin(raw string) (string, error) {
	fp := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), ":", ""))
	if b, err := hex.DecodeString(fp); err != nil || len(b) != sha256.Size {
		return "", errors.New("want the SHA-256 fingerprint of the certificate, as AA:BB:… (64 hex digits)")
	}
	return fp, nil
}

// settingPins are the pins settings set through grants: host:port to the
// fingerprints pinned for it. A pin of a URL that is not https, or that is
// not a fingerprint, is an error.
func settingPins(grants []NetGrant, settings map[string]any) (map[string][]string, error) {
	out := map[string][]string{}
	for _, g := range grants {
		if g.Fingerprint == "" || g.Setting == "" {
			continue
		}
		raw, _ := settings[g.Fingerprint].(string)
		if strings.TrimSpace(raw) == "" {
			continue
		}
		fp, err := normalizePin(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", g.Fingerprint, err)
		}
		v, _ := settings[g.Setting].(string)
		u, err := url.Parse(v)
		if err != nil || u.Scheme != "https" {
			return nil, fmt.Errorf("%s: a fingerprint pins the certificate of an https:// %s", g.Fingerprint, g.Setting)
		}
		h, err := urlHost(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", g.Setting, err)
		}
		if !slices.Contains(out[h], fp) {
			out[h] = append(out[h], fp)
		}
	}
	return out, nil
}

// pins are the certificate pins of the plugin's instances, by host:port.
// Several instances reaching one host each add theirs: its certificate
// must then match one of them. Settings whose pin does not read (they were
// checked when saved) pin their host to nothing that can match, so the
// host stays closed rather than open.
func (p *plugin) pins() map[string][]string {
	if p.m.Permissions == nil {
		return nil
	}
	out := map[string][]string{}
	for _, in := range p.m.Instances {
		var settings map[string]any
		if err := json.Unmarshal(in.Settings, &settings); err != nil {
			continue
		}
		got, err := settingPins(p.m.Permissions.Net, settings)
		if err != nil {
			for _, g := range p.m.Permissions.Net {
				v, _ := settings[g.Setting].(string)
				if g.Fingerprint == "" || v == "" {
					continue
				}
				if h, err := urlHost(v); err == nil && !slices.Contains(out[h], "invalid") {
					out[h] = append(out[h], "invalid")
				}
			}
			continue
		}
		for h, fps := range got {
			for _, fp := range fps {
				if !slices.Contains(out[h], fp) {
					out[h] = append(out[h], fp)
				}
			}
		}
	}
	return out
}

// ShowPin is a normalized pin as an admin reads it: AA:BB:…, as openssl
// prints it.
func ShowPin(fp string) string {
	var parts []string
	for i := 0; i+1 < len(fp); i += 2 {
		parts = append(parts, strings.ToUpper(fp[i:i+2]))
	}
	return strings.Join(parts, ":")
}

// pinsChanged are the hosts whose pins differ between before and after: a
// pin set, changed or removed. A stored instance whose settings no longer
// read pins every host it reached to something unknown.
func pinsChanged(grants []NetGrant, before []byte, after map[string][]string) []string {
	var settings map[string]any
	old, err := map[string][]string(nil), json.Unmarshal(before, &settings)
	if err == nil {
		old, err = settingPins(grants, settings)
	}
	if err != nil {
		old = map[string][]string{}
		for _, g := range grants {
			v, _ := settings[g.Setting].(string)
			if h, herr := urlHost(v); g.Fingerprint != "" && herr == nil {
				old[h] = []string{"invalid"}
			}
		}
	}
	var out []string
	for h := range maps.Keys(old) {
		if !slices.Equal(old[h], after[h]) {
			out = append(out, h)
		}
	}
	for h := range maps.Keys(after) {
		if _, ok := old[h]; !ok {
			out = append(out, h)
		}
	}
	slices.Sort(out)
	return out
}

// pinsKey is pins as a string, to tell when they changed.
func pinsKey(pins map[string][]string) string {
	var b strings.Builder
	for _, h := range slices.Sorted(maps.Keys(pins)) {
		fmt.Fprintf(&b, "%s=%s;", h, strings.Join(pins[h], ","))
	}
	return b.String()
}

// errPinMismatch is a certificate that is not the one pinned.
var errPinMismatch = errors.New("tls: the certificate is not the one pinned")

// errPinnedPlain is a plain http call to a host whose certificate is
// pinned: it would send what the pin protects in the clear.
var errPinnedPlain = errors.New("plain http to a host whose certificate is pinned")

// pinnedTLS is the tls.Config of a call to host, whose leaf certificate
// must match one of pins: the pin replaces the chain check.
func pinnedTLS(host string, pins []string) *tls.Config {
	want := make([][]byte, 0, len(pins))
	for _, p := range pins {
		if b, err := hex.DecodeString(p); err == nil && len(b) == sha256.Size {
			want = append(want, b)
		}
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: host,
		// The certificate is checked by its fingerprint, not by a CA.
		// VerifyConnection runs on resumed sessions too.
		InsecureSkipVerify: true, //nolint:gosec // checked by VerifyConnection, below
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("tls: no certificate")
			}
			got := sha256.Sum256(cs.PeerCertificates[0].Raw)
			for _, w := range want {
				if subtle.ConstantTimeCompare(got[:], w) == 1 {
					return nil
				}
			}
			return errPinMismatch
		},
	}
}
