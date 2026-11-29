// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gvart/hearth/pkg/sdk"
)

const (
	// staleAfter drops entries of Pi-hole's network table not seen for
	// longer: Pi-hole keeps them for a year by default.
	staleAfter = 30 * 24 * time.Hour
	// maxDevices and maxAddresses lift the API's defaults (10 devices, 3
	// addresses each), within the 1 MiB an http host call's answer may be.
	maxDevices   = 1000
	maxAddresses = 8
	// maxErrMsg clips what a server says in its error body, which goes
	// into an error.
	maxErrMsg = 256
	// sidHeader carries the session ID.
	sidHeader = "X-FTL-SID"
	// callGap spaces the plugin's http calls: the hub stops a WASM plugin
	// that makes more than 10 host calls in a second.
	callGap = 150 * time.Millisecond
)

// doer makes an HTTP request: sdk.HTTP, the hub's http host function in
// WASM.
type doer func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error)

// pacer spaces calls at least gap apart, across every instance: they share
// the module and its host-call budget.
type pacer struct {
	mu   sync.Mutex
	gap  time.Duration
	last time.Time
}

func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d := time.Until(p.last.Add(p.gap)); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	p.last = time.Now()
	return nil
}

// client talks to one Pi-hole v6 over its REST API (/api). Each operation
// logs in with the password (an app password is best), does its requests
// and logs out, so it holds none of Pi-hole's limited API sessions between
// them. The password and the session ID are never put in an error.
type client struct {
	base     *url.URL
	password string
	do       doer
	pace     *pacer
	now      func() time.Time
}

// newClient returns a client for the Pi-hole web server at rawURL, e.g.
// http://pi.hole (the API is under /api; /admin and /api are taken off).
// An empty password is for a Pi-hole without one.
func newClient(rawURL, password string, do doer, pace *pacer) (*client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("the Pi-hole URL does not parse")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("the Pi-hole URL %q: want http(s)://host[:port]", rawURL)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the Pi-hole URL: no user, query or fragment; the password is its own setting")
	}
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), "/api")
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), "/admin")
	u.RawPath = ""
	return &client{base: u, password: password, do: do, pace: pace, now: time.Now}, nil
}

// session runs fn with a session open, logged out after; with no password,
// with none.
func (c *client) session(ctx context.Context, fn func(sid string) error) error {
	sid := ""
	if c.password != "" {
		var err error
		if sid, err = c.login(ctx); err != nil {
			return err
		}
		defer c.logout(ctx, sid)
	}
	return fn(sid)
}

// host is one host Pi-hole knows, as the network import takes it.
type host = sdk.NetworkHost

// hosts reads Pi-hole's network table (the hosts seen in the last 30 days)
// and its active DHCP leases.
func (c *client) hosts(ctx context.Context) ([]host, error) {
	var (
		devs   devicesResponse
		leases leasesResponse
	)
	err := c.session(ctx, func(sid string) error {
		q := url.Values{"max_devices": {fmt.Sprint(maxDevices)}, "max_addresses": {fmt.Sprint(maxAddresses)}}
		if err := c.call(ctx, "GET", "/api/network/devices?"+q.Encode(), sid, nil, &devs); err != nil {
			return fmt.Errorf("pi-hole network devices: %w", err)
		}
		if err := c.call(ctx, "GET", "/api/dhcp/leases", sid, nil, &leases); err != nil {
			return fmt.Errorf("pi-hole dhcp leases: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	now := c.now()
	var out []host
	for _, d := range devs.Devices {
		if h, ok := d.host(now); ok {
			out = append(out, h)
		}
	}
	for _, l := range leases.Leases {
		if l.Expires != 0 && l.Expires < now.Unix() {
			continue
		}
		out = append(out, host{MAC: l.HWAddr, IP: l.IP, Name: l.Name, Lease: true})
	}
	return out, nil
}

// device is an entry of GET /api/network/devices.
type device struct {
	HWAddr    string  `json:"hwaddr"`
	LastQuery int64   `json:"lastQuery"`
	MACVendor *string `json:"macVendor"`
	IPs       []struct {
		IP       string  `json:"ip"`
		Name     *string `json:"name"`
		LastSeen int64   `json:"lastSeen"`
	} `json:"ips"`
}

type devicesResponse struct {
	Devices []device `json:"devices"`
}

// host is d as a network host: its most recently seen IPv4 address, that
// address's name (else the newest name of any address), seen at its last
// query or address sighting, whichever is later. A device with no IPv4
// address, or seen more than staleAfter ago, is none.
func (d device) host(now time.Time) (host, bool) {
	var (
		h        host
		lastIP   int64 = -1
		nameSeen int64 = -1
		ipName   string
	)
	for _, a := range d.IPs {
		name := ""
		if a.Name != nil {
			name = *a.Name
		}
		if name != "" && a.LastSeen > nameSeen {
			h.Name, nameSeen = name, a.LastSeen
		}
		if !strings.Contains(a.IP, ".") || strings.Contains(a.IP, ":") {
			continue // not IPv4
		}
		if a.LastSeen > lastIP {
			h.IP, lastIP, ipName = a.IP, a.LastSeen, name
		}
	}
	if h.IP == "" {
		return host{}, false
	}
	if ipName != "" {
		h.Name = ipName
	}
	seen := max(d.LastQuery, lastIP)
	if seen <= 0 || now.Sub(time.Unix(seen, 0)) > staleAfter {
		return host{}, false
	}
	h.MAC, h.Seen = d.HWAddr, seen
	if d.MACVendor != nil {
		h.Vendor = *d.MACVendor
	}
	return h, true
}

// lease is an entry of GET /api/dhcp/leases.
type lease struct {
	Expires int64  `json:"expires"`
	Name    string `json:"name"`
	HWAddr  string `json:"hwaddr"`
	IP      string `json:"ip"`
}

type leasesResponse struct {
	Leases []lease `json:"leases"`
}

// stats is what the plugin shows of a Pi-hole: whether it blocks, and
// today's queries (GET /api/stats/summary and /api/dns/blocking).
type stats struct {
	// Blocking is on, off, failed or unknown.
	Blocking string
	// Timer is the seconds until blocking changes back, if a timer runs.
	Timer          float64
	Queries        float64
	Blocked        float64
	PercentBlocked float64
	Clients        float64
	Domains        float64
}

type summaryResponse struct {
	Queries struct {
		Total          float64 `json:"total"`
		Blocked        float64 `json:"blocked"`
		PercentBlocked float64 `json:"percent_blocked"`
	} `json:"queries"`
	Clients struct {
		Active float64 `json:"active"`
	} `json:"clients"`
	Gravity struct {
		DomainsBeingBlocked float64 `json:"domains_being_blocked"`
	} `json:"gravity"`
}

// blockingResponse is GET and POST /api/dns/blocking's answer: blocking is
// "enabled", "disabled", "failed" or "unknown" (a boolean in some docs'
// examples: both are read).
type blockingResponse struct {
	Blocking any      `json:"blocking"`
	Timer    *float64 `json:"timer"`
}

func (b blockingResponse) word() string {
	switch v := b.Blocking.(type) {
	case bool:
		if v {
			return "on"
		}
		return "off"
	case string:
		switch v {
		case "enabled":
			return "on"
		case "disabled":
			return "off"
		case "failed":
			return "failed"
		}
	}
	return "unknown"
}

// stats reads the summary and the blocking state.
func (c *client) stats(ctx context.Context) (stats, error) {
	var (
		sum summaryResponse
		blk blockingResponse
	)
	err := c.session(ctx, func(sid string) error {
		if err := c.call(ctx, "GET", "/api/stats/summary", sid, nil, &sum); err != nil {
			return fmt.Errorf("pi-hole summary: %w", err)
		}
		if err := c.call(ctx, "GET", "/api/dns/blocking", sid, nil, &blk); err != nil {
			return fmt.Errorf("pi-hole blocking: %w", err)
		}
		return nil
	})
	if err != nil {
		return stats{}, err
	}
	s := stats{
		Blocking: blk.word(), Queries: sum.Queries.Total, Blocked: sum.Queries.Blocked,
		PercentBlocked: sum.Queries.PercentBlocked, Clients: sum.Clients.Active, Domains: sum.Gravity.DomainsBeingBlocked,
	}
	if blk.Timer != nil {
		s.Timer = *blk.Timer
	}
	return s, nil
}

// setBlocking turns blocking on or off; off for seconds, then back on, if
// seconds > 0. It returns the state Pi-hole answers with.
func (c *client) setBlocking(ctx context.Context, on bool, seconds int) (string, error) {
	body := map[string]any{"blocking": on, "timer": nil}
	if seconds > 0 {
		body["timer"] = seconds
	}
	b, _ := json.Marshal(body) // a map of a bool and a number: it encodes
	var res blockingResponse
	err := c.session(ctx, func(sid string) error {
		if err := c.call(ctx, "POST", "/api/dns/blocking", sid, b, &res); err != nil {
			return fmt.Errorf("pi-hole set blocking: %w", err)
		}
		return nil
	})
	return res.word(), err
}

type authResponse struct {
	Session struct {
		Valid bool   `json:"valid"`
		SID   string `json:"sid"`
	} `json:"session"`
}

// login opens a session and returns its ID.
func (c *client) login(ctx context.Context) (string, error) {
	body, _ := json.Marshal(map[string]string{"password": c.password}) // a map of strings: it encodes
	var res authResponse
	if err := c.call(ctx, "POST", "/api/auth", "", body, &res); err != nil {
		return "", fmt.Errorf("pi-hole login: %w", err)
	}
	if !res.Session.Valid || res.Session.SID == "" {
		return "", errors.New("pi-hole login: no session (two-factor authentication on? use an app password)")
	}
	return res.Session.SID, nil
}

// logout ends the session sid, freeing its API seat. A failure only
// leaves the session to time out.
func (c *client) logout(ctx context.Context, sid string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	_ = c.call(ctx, "DELETE", "/api/auth", sid, nil, nil)
}

// apiError is Pi-hole's error body.
type apiError struct {
	Error struct {
		Key     string `json:"key"`
		Message string `json:"message"`
	} `json:"error"`
}

// call sends one request and decodes a 2xx JSON response into out (if not
// nil). Errors name the status and Pi-hole's error key and message, never
// the request.
func (c *client) call(ctx context.Context, method, path, sid string, body []byte, out any) error {
	ref, err := url.Parse(path)
	if err != nil {
		return err
	}
	u := *c.base
	u.Path = strings.TrimSuffix(u.Path, "/") + ref.Path
	u.RawQuery = ref.RawQuery
	req := sdk.HTTPRequest{Method: method, URL: u.String(), Header: map[string]string{"Accept": "application/json"}, Body: body}
	if body != nil {
		req.Header["Content-Type"] = "application/json"
	}
	if sid != "" {
		req.Header[sidHeader] = sid
	}
	if err := c.pace.wait(ctx); err != nil {
		return err
	}
	resp, err := c.do(ctx, req)
	if err != nil {
		// Its error may name the URL, never a header: no session ID.
		return fmt.Errorf("cannot reach %s: %w", c.base.Host, err)
	}
	if resp.Status/100 != 2 {
		var e apiError
		_ = json.Unmarshal(resp.Body, &e)
		msg := fmt.Sprintf("HTTP %d", resp.Status)
		if e.Error.Key != "" {
			msg += ": " + clip(e.Error.Key, maxErrMsg)
			if e.Error.Message != "" {
				msg += ": " + clip(e.Error.Message, maxErrMsg)
			}
		}
		if resp.Status == 401 && path == "/api/auth" && method == "POST" {
			msg += " (wrong password?)"
		}
		return errors.New(msg)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// clip returns s cut to at most n bytes, never inside a UTF-8 character.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
