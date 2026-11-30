// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gvart/hearth/pkg/sdk"
)

const (
	// callGap spaces the plugin's http calls, across every instance: the
	// hub stops a WASM plugin that makes more than 10 host calls in a
	// second.
	callGap = 150 * time.Millisecond
	// maxAnswer is the largest answer the hub's http host function reads.
	maxAnswer = 1 << 20
)

var (
	// errBadLogin is the firewall refusing the API key or secret.
	errBadLogin = errors.New("the firewall refused the API key or secret")
	// errDenied is an endpoint the key's user has no privilege for.
	errDenied = errors.New("not allowed by the API key's privileges")
	// errMissing is an endpoint the firewall does not have: a plugin that is
	// not installed, or an older OPNsense.
	errMissing = errors.New("not on this firewall")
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
	if err := ctx.Err(); err != nil {
		return err
	}
	p.last = time.Now()
	return nil
}

// client calls one firewall's API. There is no session: every request
// carries the key and secret as HTTP basic auth. Neither is ever put in an
// error.
type client struct {
	// base is the firewall's web GUI, https://host:port; host is its
	// host:port, for errors.
	base, host string
	// auth is the Authorization header's value.
	auth string
	do   doer
	pace *pacer
}

// newClient checks an instance's settings and returns its client.
func newClient(rawURL, key, secret string, do doer, pace *pacer) (*client, error) {
	base, err := normalizeURL(rawURL)
	if err != nil {
		return nil, err
	}
	key, secret = strings.TrimSpace(key), strings.TrimSpace(secret)
	if !validCredential(key) {
		return nil, errors.New("the API key must be 1 to 255 characters, without spaces or colons")
	}
	if !validCredential(secret) {
		return nil, errors.New("the API secret must be 1 to 255 characters, without spaces or colons")
	}
	u, _ := url.Parse(base) // normalized: it parses
	return &client{
		base: base, host: u.Host, do: do, pace: pace,
		auth: "Basic " + base64.StdEncoding.EncodeToString([]byte(key+":"+secret)),
	}, nil
}

// validCredential reports whether s can go in a basic auth header as
// OPNsense reads it: it splits key:secret on every colon.
func validCredential(s string) bool {
	return s != "" && len(s) <= 255 && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f || r == ':' })
}

// normalizeURL returns the firewall's address as https://host:port. There
// is no plain http: the key and secret go with every request. A pasted web
// GUI or API address is the same firewall.
func normalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", errors.New("the firewall URL does not parse")
	}
	if u.Scheme == "http" {
		return "", errors.New("the firewall URL must be https://: the API key would cross the network in the clear")
	}
	if u.Scheme != "https" || u.Hostname() == "" {
		return "", errors.New("the firewall URL must be https://host[:port]")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the firewall URL must be only https://host[:port]: the key is its own settings")
	}
	path := strings.Trim(u.Path, "/")
	if path != "" && path != "api" && path != "ui" {
		return "", errors.New("the firewall URL must be only https://host[:port]")
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return "https://" + net.JoinHostPort(u.Hostname(), port), nil
}

// get reads path and decodes its JSON answer into out.
func (c *client) get(ctx context.Context, path string, out any) error {
	return c.call(ctx, "GET", path, out)
}

// post calls path with an empty JSON object, as the web GUI does: OPNsense
// refuses a JSON request with an empty body.
func (c *client) post(ctx context.Context, path string, out any) error {
	return c.call(ctx, "POST", path, out)
}

// transportError is a request that got no answer: the firewall may or may
// not have acted on it.
type transportError struct{ err error }

func (e *transportError) Error() string { return e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

func (c *client) call(ctx context.Context, method, path string, out any) error {
	req := sdk.HTTPRequest{
		Method: method, URL: c.base + path,
		Header: map[string]string{"Authorization": c.auth, "Accept": "application/json"},
	}
	if method == "POST" {
		req.Body = []byte("{}")
		req.Header["Content-Type"] = "application/json"
	}
	if err := c.pace.wait(ctx); err != nil {
		return err // not sent
	}
	resp, err := c.do(ctx, req)
	if err != nil {
		if strings.Contains(err.Error(), "larger than") {
			return fmt.Errorf("%s: the firewall's answer is larger than the %d MiB the hub reads", path, maxAnswer>>20)
		}
		// Its error may name the host, never a header: no key.
		return &transportError{fmt.Errorf("cannot reach %s: %w", c.host, err)}
	}
	switch {
	case resp.Status == 401:
		return errBadLogin
	case resp.Status == 403:
		return fmt.Errorf("%s: %w", path, errDenied)
	case resp.Status == 404:
		return fmt.Errorf("%s: %w", path, errMissing)
	case resp.Status >= 300 && resp.Status < 400:
		return fmt.Errorf("%s: the firewall answered %d, a redirect: check the URL and port of the web GUI", path, resp.Status)
	case resp.Status != 200:
		return fmt.Errorf("%s: the firewall answered %d", path, resp.Status)
	}
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return fmt.Errorf("%s: the firewall's answer has an unexpected form", path)
	}
	return nil
}

// restartUnbound restarts the DNS resolver. OPNsense answers "OK" once its
// configd ran the restart.
func (c *client) restartUnbound(ctx context.Context) error {
	var out struct {
		Response json.RawMessage `json:"response"`
	}
	if err := c.post(ctx, pathRestartDNS, &out); err != nil {
		return err
	}
	var text string
	if json.Unmarshal(out.Response, &text) != nil || strings.TrimSpace(text) != "OK" {
		return fmt.Errorf("%s: the firewall did not confirm the restart", pathRestartDNS)
	}
	return nil
}

// clip returns s cut to at most n bytes, never inside a UTF-8 character. A
// firewall is not trusted to bound what it sends.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
