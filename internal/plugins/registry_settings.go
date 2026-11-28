// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Settings are what the operator sets of a plugin installed from a registry
// (#420), at install, at update or since: its args, and hosts added to or
// dropped from those the signed index lets it reach. A plugin with settings
// runs with its index entry changed by them, its effective entry; the hub
// shows, audits and confirms that one, never the index's alone.
type Settings struct {
	// Args replace the index entry's args when not nil; empty runs it with
	// none.
	Args *[]string `json:"args,omitempty"`
	// AddHosts are hosts, host:port, the plugin may reach besides those the
	// index grants. Each is shown before it is granted.
	AddHosts []string `json:"add_hosts,omitempty"`
	// DropHosts are hosts the index grants that the plugin may not reach.
	DropHosts []string `json:"drop_hosts,omitempty"`
}

const (
	// maxSettingsArgs bounds the args, and maxSettingsArg each one.
	maxSettingsArgs = 32
	maxSettingsArg  = 1024
)

// ErrSettings is a setting the hub refuses.
var ErrSettings = errors.New("invalid plugin settings")

// ErrSettingsUnchanged is a settings change that changes nothing.
var ErrSettingsUnchanged = errors.New("the plugin has these settings already")

// IsZero reports whether s changes nothing of an index entry.
func (s Settings) IsZero() bool {
	return s.Args == nil && len(s.AddHosts) == 0 && len(s.DropHosts) == 0
}

// hostnameRE is a DNS name: dot-separated labels of letters, digits and
// '-', none starting or ending with '-'. No wildcard.
var hostnameRE = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^(?i:[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)(\.(?i:[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?))*\.?$`)
})

// CheckHost checks a host an operator lets a plugin reach: host:port, the
// host a DNS name or an IP address, no wildcard (a grant is matched
// exactly), and returns it normalized as the http host function matches it.
func CheckHost(a string) (string, error) {
	n, err := allowedHost(strings.TrimSpace(a))
	if err != nil {
		return "", fmt.Errorf("%w: host %w", ErrSettings, err)
	}
	host, _, _ := net.SplitHostPort(n)
	if net.ParseIP(host) == nil && (len(host) > 253 || !hostnameRE().MatchString(host)) {
		return "", fmt.Errorf("%w: host %q: want a DNS name or an IP address, with no wildcard", ErrSettings, a)
	}
	return n, nil
}

// normalHosts are hosts normalized as the http host function matches them;
// one that is not host:port is kept as is.
func normalHosts(hosts []string) []string {
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		if n, err := allowedHost(h); err == nil {
			h = n
		}
		out = append(out, h)
	}
	return out
}

// Normalize checks s against e and returns it in its one form: args
// bounded, hosts checked, normalized, sorted and deduplicated, an added host
// the index grants already left out, as is a dropped host it does not grant.
// So two settings with the same effect are equal, and so are their digests.
func (s Settings) Normalize(e IndexEntry) (Settings, error) {
	var out Settings
	if s.Args != nil {
		if len(*s.Args) > maxSettingsArgs {
			return Settings{}, fmt.Errorf("%w: more than %d args", ErrSettings, maxSettingsArgs)
		}
		for _, a := range *s.Args {
			if len(a) > maxSettingsArg || strings.ContainsRune(a, 0) {
				return Settings{}, fmt.Errorf("%w: an arg is longer than %d bytes or holds a NUL", ErrSettings, maxSettingsArg)
			}
		}
		args := slices.Clone(*s.Args)
		if args == nil {
			args = []string{}
		}
		out.Args = &args
	}
	granted := normalHosts(HTTPAllow(e.Host))
	for _, h := range s.AddHosts {
		n, err := CheckHost(h)
		if err != nil {
			return Settings{}, err
		}
		if !slices.Contains(granted, n) && !slices.Contains(out.AddHosts, n) {
			out.AddHosts = append(out.AddHosts, n)
		}
	}
	for _, h := range s.DropHosts {
		n, err := allowedHost(strings.TrimSpace(h))
		if err != nil {
			return Settings{}, fmt.Errorf("%w: dropped host %w", ErrSettings, err)
		}
		if slices.Contains(granted, n) && !slices.Contains(out.DropHosts, n) {
			out.DropHosts = append(out.DropHosts, n)
		}
	}
	slices.Sort(out.AddHosts)
	slices.Sort(out.DropHosts)
	if eff := out.Apply(e); len(HTTPAllow(eff.Host)) > maxHTTPAllow {
		return Settings{}, fmt.Errorf("%w: more than %d hosts", ErrSettings, maxHTTPAllow)
	}
	return out, nil
}

// Apply is e with s applied, the entry a plugin installed with s runs: its
// manifest, and what its digest names. With no settings it is e.
func (s Settings) Apply(e IndexEntry) IndexEntry {
	if s.Args != nil {
		e.Args = slices.Clone(*s.Args)
		if len(e.Args) == 0 {
			e.Args = nil
		}
	}
	if len(s.AddHosts) == 0 && len(s.DropHosts) == 0 {
		return e
	}
	var hosts []string
	for _, h := range HTTPAllow(e.Host) {
		if n, err := allowedHost(h); err == nil && slices.Contains(s.DropHosts, n) {
			continue
		}
		hosts = append(hosts, h)
	}
	hosts = append(hosts, s.AddHosts...)
	e.Host = HostGrants{}
	if len(hosts) > 0 {
		e.Host.HTTP = &HTTPGrant{Allow: hosts}
	}
	return e
}

// equal reports whether s and o are the same settings, both normalized.
func (s Settings) equal(o Settings) bool {
	if (s.Args == nil) != (o.Args == nil) || (s.Args != nil && !slices.Equal(*s.Args, *o.Args)) {
		return false
	}
	return slices.Equal(s.AddHosts, o.AddHosts) && slices.Equal(s.DropHosts, o.DropHosts)
}

// Detail is s as a policy request's detail shows it.
func (s Settings) Detail() map[string]any {
	d := map[string]any{"added_hosts": nonNilStrings(s.AddHosts), "dropped_hosts": nonNilStrings(s.DropHosts)}
	if s.Args != nil {
		d["args"] = nonNilStrings(*s.Args)
	}
	return d
}
