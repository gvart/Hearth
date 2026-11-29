// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gvart/hearth/pkg/sdk"
)

const (
	// maxDevices caps the device list: a read that finds more fails, so a
	// server cannot grow the hub without bound. It is the network import's
	// limit on hosts per source (maxHostsPerSource in internal/discovery).
	// In practice the hub's 1 MiB cap on an http host call's answer comes
	// first for NetAlertX's full device rows.
	maxDevices = 4096
	// maxHostsAnswer bounds the hosts answer, under the 256 KiB the hub
	// takes as a request's result.
	maxHostsAnswer = 240 << 10
	// maxErrMsg clips what a server says in its error body, which goes
	// into an error.
	maxErrMsg = 255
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

// client reads one NetAlertX's devices over its REST API (GET /devices on
// the API server, port GRAPHQL_PORT). It only reads. The API token goes in
// the Authorization header, never the URL, and is never put in an error.
type client struct {
	base  *url.URL
	token string
	do    doer
	pace  *pacer
	now   func() time.Time
}

// newClient returns a client for the NetAlertX API server at rawURL, e.g.
// http://netalertx.lan:20212.
func newClient(rawURL, token string, do doer, pace *pacer) (*client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("the NetAlertX URL does not parse")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("the NetAlertX URL %q: want http(s)://host[:port]", rawURL)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the NetAlertX URL: no user, query or fragment; the API token is its own setting")
	}
	if token == "" {
		return nil, errors.New("an API token is required: NetAlertX refuses requests without one")
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = ""
	return &client{base: u, token: token, do: do, pace: pace, now: time.Now}, nil
}

// device is an entry of GET /devices: a row of NetAlertX's Devices table.
type device struct {
	MAC             string `json:"devMac"`
	Name            string `json:"devName"`
	LastIP          string `json:"devLastIP"`
	PrimaryIPv4     string `json:"devPrimaryIPv4"`
	Vendor          string `json:"devVendor"`
	PresentLastScan *int   `json:"devPresentLastScan"`
	Archived        *int   `json:"devIsArchived"`
	New             *int   `json:"devIsNew"`
}

// devicesResponse is the body of GET /devices.
type devicesResponse struct {
	Success bool
	Devices []device
}

// errTooMany is returned for a device list longer than maxDevices.
var errTooMany = fmt.Errorf("more than %d devices", maxDevices)

// decode reads the body from r. It decodes the devices one at a time and
// fails at the one past maxDevices.
func (res *devicesResponse) decode(r io.Reader) error {
	dec := json.NewDecoder(r)
	if err := delim(dec, '{'); err != nil {
		return err
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		switch key {
		case "success":
			if err := dec.Decode(&res.Success); err != nil {
				return err
			}
		case "devices":
			if err := delim(dec, '['); err != nil {
				return err
			}
			for dec.More() {
				if len(res.Devices) == maxDevices {
					return errTooMany
				}
				var d device
				if err := dec.Decode(&d); err != nil {
					return err
				}
				res.Devices = append(res.Devices, d)
			}
			if err := delim(dec, ']'); err != nil {
				return err
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return err
			}
		}
	}
	return delim(dec, '}')
}

// delim reads the next token of dec and fails unless it is d.
func delim(dec *json.Decoder, d json.Delim) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if t != d {
		return fmt.Errorf("want %v, got %v", d, t)
	}
	return nil
}

// host is one host NetAlertX knows, as the network import takes it.
type host = sdk.NetworkHost

// stats are what one read of the device list counts: the hosts NetAlertX
// has not archived, those present in its last scan, and those it marks new.
type stats struct {
	Devices, Online, New int
}

// read reads the device list once: every device NetAlertX has not archived
// and that has a MAC address (not its Internet node), as hosts, and their
// counts. A device present in NetAlertX's last scan counts as seen now;
// NetAlertX's own timestamps are not used, as their time zone depends on
// its version and settings.
func (c *client) read(ctx context.Context) ([]host, stats, error) {
	var res devicesResponse
	if err := c.get(ctx, "/devices", res.decode); err != nil {
		return nil, stats{}, fmt.Errorf("netalertx devices: %w", err)
	}
	if !res.Success {
		return nil, stats{}, errors.New("netalertx devices: success is false")
	}
	now := c.now().Unix()
	var (
		out []host
		st  stats
	)
	for _, d := range res.Devices {
		if is(d.Archived) {
			continue
		}
		mac, err := net.ParseMAC(strings.TrimSpace(d.MAC))
		if err != nil {
			continue // NetAlertX's Internet node, or no address at all
		}
		ip := d.LastIP
		if ip == "" {
			ip = d.PrimaryIPv4
		}
		h := host{MAC: mac.String(), IP: strings.TrimSpace(ip), Name: deviceName(d.Name), Vendor: strings.TrimSpace(d.Vendor)}
		st.Devices++
		if is(d.PresentLastScan) {
			h.Seen = now
			st.Online++
		}
		if is(d.New) {
			st.New++
		}
		out = append(out, h)
	}
	return out, st, nil
}

// is reports whether a NetAlertX flag is set (1).
func is(flag *int) bool { return flag != nil && *flag == 1 }

// deviceName returns name, or "" for the placeholders NetAlertX stores for
// a device whose name it could not find, so they never replace a real one.
func deviceName(name string) string {
	switch n := strings.TrimSpace(name); n {
	case "(unknown)", "(name not found)", "(Unknown)":
		return ""
	default:
		return n
	}
}

// apiError is NetAlertX's error body.
type apiError struct {
	Message string `json:"message"`
	Error   string `json:"error"`
}

// get sends one GET and hands a 2xx response to decode. Errors name the
// status and NetAlertX's message, clipped, never the token. The hub
// follows no redirect: one is an error like any other status.
func (c *client) get(ctx context.Context, path string, decode func(io.Reader) error) error {
	u := *c.base
	u.Path += path
	req := sdk.HTTPRequest{Method: "GET", URL: u.String(), Header: map[string]string{
		"Accept": "application/json", "Authorization": "Bearer " + c.token,
	}}
	if err := c.pace.wait(ctx); err != nil {
		return err
	}
	resp, err := c.do(ctx, req)
	if err != nil {
		if strings.Contains(err.Error(), "response larger than") {
			// The hub's cap on an http call's answer, not a network error.
			return fmt.Errorf("the answer of %s is larger than the 1 MiB the hub reads (about 1,000 devices): %w", c.base.Host, err)
		}
		// Its error may name the URL, never a header: no token.
		return fmt.Errorf("cannot reach %s: %w", c.base.Host, err)
	}
	if resp.Status/100 != 2 {
		var e apiError
		_ = json.Unmarshal(resp.Body, &e)
		msg := fmt.Sprintf("HTTP %d", resp.Status)
		if m := strings.TrimSpace(e.Message); m != "" {
			msg += ": " + clip(m, maxErrMsg)
		}
		if resp.Status == 403 || resp.Status == 401 {
			msg += " (wrong API token?)"
		}
		return errors.New(msg)
	}
	err = decode(bytes.NewReader(resp.Body))
	if errors.Is(err, errTooMany) {
		return err
	}
	if err != nil {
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
