// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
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
	// maxAnswer is the largest answer the hub's http host function reads
	// for this plugin: its manifest's permissions.http_response.
	maxAnswer = 8 << 20
	// osPrefix is where a UniFi OS console serves the Network application.
	osPrefix = "/proxy/network"
	// maxCookies bounds the cookies a login may set that the plugin keeps.
	maxCookies = 8
)

// Controller kinds, as the settings name them.
const (
	// kindUniFiOS is a UniFi OS console (UDM, UCG, Cloud Key Gen2+, or the
	// UniFi OS Server): the Network application sits under /proxy/network.
	kindUniFiOS = "unifi_os"
	// kindClassic is a self-hosted UniFi Network application (the classic
	// controller, port 8443 by default).
	kindClassic = "classic"
	// defaultSite is the short name of the site every controller starts
	// with.
	defaultSite = "default"
)

var (
	// errBadLogin is the controller refusing the username and password, or
	// the API key.
	errBadLogin = errors.New("the controller refused the login")
	// errDenied is an endpoint the account may not use: a read-only or
	// limited admin.
	errDenied = errors.New("not allowed for this account (403)")
	// errMissing is an endpoint the controller does not have.
	errMissing = errors.New("not on this controller (404)")
	// errUnauthorized is a request the controller answered 401: an expired
	// session, or a refused API key.
	errUnauthorized = errors.New("unauthorized (401)")
)

// siteName reports whether s is a site's short name: 1 to 64 letters,
// digits, - and _.
func siteName(s string) bool {
	return s != "" && len(s) <= 64 && !strings.ContainsFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_'
	})
}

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

// conn is an instance's settings and secrets, checked.
type conn struct {
	// root is the controller's https://host:port; kind unifi_os or
	// classic; site the site's short name.
	root, kind, site string
	// key replaces the login on a UniFi OS console.
	key, user, pass string
}

// newConn checks an instance's settings as the built-in integration did.
// Its errors never quote a secret.
func newConn(rawURL, kind, site, key, user, pass string) (conn, error) {
	root, err := normalizeURL(rawURL)
	if err != nil {
		return conn{}, err
	}
	if kind == "" {
		kind = kindUniFiOS
	}
	if kind != kindUniFiOS && kind != kindClassic {
		return conn{}, errors.New("the controller kind must be unifi_os or classic")
	}
	if site = strings.TrimSpace(site); site == "" {
		site = defaultSite
	}
	if !siteName(site) {
		return conn{}, errors.New("the site must be its short name, such as default")
	}
	c := conn{root: root, kind: kind, site: site, key: strings.TrimSpace(key), user: strings.TrimSpace(user), pass: pass}
	if c.key != "" {
		switch {
		case c.kind != kindUniFiOS:
			return conn{}, errors.New("an API key is for a UniFi OS console; a self-hosted controller takes a username and password")
		case c.user != "" || c.pass != "":
			return conn{}, errors.New("give an API key or a username and password, not both")
		case len(c.key) > 255 || !printable(c.key):
			return conn{}, errors.New("the API key must be 1 to 255 characters, without spaces")
		}
		return c, nil
	}
	if c.user == "" || len(c.user) > 64 || !printable(c.user) {
		return conn{}, errors.New("give an API key, or a username of 1 to 64 characters without spaces and its password")
	}
	if c.pass == "" || len(c.pass) > 255 {
		return conn{}, errors.New("the password must be 1 to 255 characters")
	}
	return c, nil
}

func printable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f })
}

// normalizeURL returns the controller's address as https://host:port.
// There is no plain http: the login or key goes with the requests. A pasted
// address of the controller's web UI is the same controller.
func normalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", errors.New("the controller URL does not parse")
	}
	if u.Scheme == "http" {
		return "", errors.New("the controller URL must be https://: the login would cross the network in the clear")
	}
	if u.Scheme != "https" || u.Hostname() == "" {
		return "", errors.New("the controller URL must be https://host[:port]")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the controller URL must be only https://host[:port]: the login is its own settings")
	}
	switch strings.Trim(u.Path, "/") {
	case "", "manage", "network":
	default:
		return "", errors.New("the controller URL must be only https://host[:port]")
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return "https://" + net.JoinHostPort(u.Hostname(), port), nil
}

// client calls one controller's Network API. With a login it logs in on
// the first call, and again once a read when the controller no longer
// knows the session. The session cookie and CSRF token stay in its memory:
// never logged, put in an error or answered.
type client struct {
	conn
	// base is root, or root + /proxy/network on UniFi OS; host is root's
	// host:port, for errors.
	base, host string
	do         doer
	pace       *pacer

	mu sync.Mutex
	// cookie is the Cookie header's value of the session; csrf its token.
	cookie, csrf string
}

func newClient(c conn, do doer, pace *pacer) *client {
	base := c.root
	if c.kind == kindUniFiOS {
		base += osPrefix
	}
	u, _ := url.Parse(c.root) // normalized: it parses
	return &client{conn: c, base: base, host: u.Host, do: do, pace: pace}
}

// transportError is a request that got no answer: the controller may or
// may not have acted on it.
type transportError struct{ err error }

func (e *transportError) Error() string { return e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

// envelope is the Network API's answer: {"meta": {"rc": "ok"}, "data": [...]}.
type envelope struct {
	Meta struct {
		RC  string `json:"rc"`
		Msg string `json:"msg"`
	} `json:"meta"`
	// Data is decoded straight into what the caller wants, in the same pass
	// as Meta: a client list of several MiB is read once.
	Data any `json:"data"`
}

// send makes one request, paced.
func (c *client) send(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
	if err := c.pace.wait(ctx); err != nil {
		return sdk.HTTPResponse{}, err // not sent
	}
	resp, err := c.do(ctx, req)
	if err != nil {
		if strings.Contains(err.Error(), "larger than") {
			return sdk.HTTPResponse{}, fmt.Errorf("the controller's answer is larger than the %d MiB the hub reads: a site this large is not supported yet", maxAnswer>>20)
		}
		// Its error may name the host, never a header: no login.
		return sdk.HTTPResponse{}, &transportError{fmt.Errorf("cannot reach %s: %w", c.host, err)}
	}
	return resp, nil
}

// call makes one request to the site's path (such as /stat/device) and
// decodes its data into out, if not nil.
func (c *client) call(ctx context.Context, method, path string, body, out any) error {
	req := sdk.HTTPRequest{
		Method: method, URL: c.base + "/api/s/" + url.PathEscape(c.site) + path,
		Header: map[string]string{"Accept": "application/json"},
	}
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return errors.New("encode the request")
		}
		req.Body, req.Header["Content-Type"] = b, "application/json"
	}
	if c.key != "" {
		req.Header["X-API-KEY"] = c.key
	} else {
		c.mu.Lock()
		if c.cookie != "" {
			req.Header["Cookie"] = c.cookie
		}
		if c.csrf != "" {
			req.Header["X-CSRF-Token"] = c.csrf
		}
		c.mu.Unlock()
	}
	resp, err := c.send(ctx, req)
	if err != nil {
		return err
	}
	// UniFi OS rotates the CSRF token on some answers.
	if t := resp.Header["X-Updated-Csrf-Token"]; t != "" && c.key == "" && printable(t) {
		c.mu.Lock()
		c.csrf = t
		c.mu.Unlock()
	}
	var discard json.RawMessage
	env := envelope{Data: &discard}
	if out != nil {
		env.Data = out
	}
	jsonErr := json.Unmarshal(resp.Body, &env)
	var form *json.UnmarshalTypeError
	if errors.As(jsonErr, &form) {
		// Valid JSON, its data of another form: told once the answer
		// is known to be an ok one.
		jsonErr = nil
	} else {
		form = nil
	}
	if env.Meta.Msg == "api.err.NoSiteContext" {
		return fmt.Errorf("the controller has no site %q: give the site's short name, as in /network/<name>/ or /manage/site/<name>/", c.site)
	}
	switch {
	case resp.Status == 401:
		return errUnauthorized
	case resp.Status == 403:
		return errDenied
	case resp.Status == 404:
		return errMissing
	case resp.Status >= 300 && resp.Status < 400:
		return fmt.Errorf("the controller answered %d, a redirect: check the URL and whether it is a UniFi OS console", resp.Status)
	case resp.Status != 200 && env.Meta.Msg != "":
		return fmt.Errorf("the controller answered %d (%s)", resp.Status, clip(env.Meta.Msg, 64))
	case resp.Status != 200:
		return fmt.Errorf("the controller answered %d", resp.Status)
	case jsonErr != nil:
		return errors.New("the controller's answer is not the JSON it should be")
	case env.Meta.RC != "ok":
		return fmt.Errorf("the controller answered an error (%s)", clip(env.Meta.Msg, 64))
	}
	if form != nil {
		return errors.New("the controller's answer has an unexpected form")
	}
	return nil
}

// login opens a session: the UniFi OS login (/api/auth/login), or the
// classic one (/api/login).
func (c *client) login(ctx context.Context) error {
	path := "/api/login"
	if c.kind == kindUniFiOS {
		path = "/api/auth/login"
	}
	b, err := json.Marshal(map[string]any{"username": c.user, "password": c.pass})
	if err != nil {
		return errors.New("encode the login")
	}
	resp, err := c.send(ctx, sdk.HTTPRequest{
		Method: "POST", URL: c.root + path, Body: b,
		Header: map[string]string{"Content-Type": "application/json", "Accept": "application/json"},
	})
	if err != nil {
		return fmt.Errorf("log in: %w", err)
	}
	switch {
	case resp.Status == 200:
	case resp.Status == 400 || resp.Status == 401 || resp.Status == 403:
		return errBadLogin
	case resp.Status == 429:
		return errors.New("log in: the controller is limiting logins for now; Hearth tries again")
	case resp.Status == 404 || (resp.Status >= 300 && resp.Status < 400):
		if c.kind == kindUniFiOS {
			return errors.New("log in: no UniFi OS login here: is this a self-hosted controller?")
		}
		return errors.New("log in: no controller login here: is this a UniFi OS console?")
	default:
		return fmt.Errorf("log in: the controller answered %d", resp.Status)
	}
	cookie := cookieHeader(resp.Header["Set-Cookie"])
	if cookie == "" {
		return errors.New("log in: the controller set no session cookie")
	}
	csrf := resp.Header["X-Csrf-Token"]
	if !printable(csrf) {
		csrf = ""
	}
	c.mu.Lock()
	c.cookie, c.csrf = cookie, csrf
	c.mu.Unlock()
	return nil
}

// cookieHeader is the Cookie header that sends back the cookies a login
// set: the hub hands them over one a line. Their attributes are dropped,
// and a cookie that is not name=value is.
func cookieHeader(setCookie string) string {
	var out []string
	for line := range strings.SplitSeq(setCookie, "\n") {
		pair, _, _ := strings.Cut(line, ";")
		name, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if !ok || name == "" || !printable(name) || !printable(value) || strings.ContainsAny(name+value, ";,\"") {
			continue
		}
		if out = append(out, name+"="+value); len(out) == maxCookies {
			break
		}
	}
	return strings.Join(out, "; ")
}

func (c *client) loggedIn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cookie != ""
}

func (c *client) logout() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cookie, c.csrf = "", ""
}

// batch is a run of calls (one read, one action) that logs in again at
// most once between them.
type batch struct {
	c        *client
	relogged bool
}

func (c *client) batch() *batch { return &batch{c: c} }

// call makes one request. With an API key a 401 is a refused key. With a
// login, the first 401 of a batch logs in again, as the session may have
// expired; a 401 right after a login is a refusal.
func (b *batch) call(ctx context.Context, method, path string, body, out any) error {
	c := b.c
	if c.key != "" {
		err := c.call(ctx, method, path, body, out)
		if errors.Is(err, errUnauthorized) {
			return errBadLogin
		}
		return err
	}
	if !c.loggedIn() {
		if err := c.login(ctx); err != nil {
			return err
		}
		b.relogged = true
	}
	err := c.call(ctx, method, path, body, out)
	if errors.Is(err, errUnauthorized) && !b.relogged {
		b.relogged = true
		c.logout()
		if err := c.login(ctx); err != nil {
			return err
		}
		err = c.call(ctx, method, path, body, out)
	}
	if errors.Is(err, errUnauthorized) {
		c.logout()
		return errors.New("the controller refused a fresh session")
	}
	return err
}

// restartAP restarts the access point mac: one devmgr restart command.
func (c *client) restartAP(ctx context.Context, mac string) error {
	return c.batch().call(ctx, "POST", "/cmd/devmgr", map[string]any{"cmd": "restart", "mac": mac, "reboot_type": "soft"}, nil)
}

// clip returns s cut to at most n bytes, never inside a UTF-8 character. A
// controller is not trusted to bound what it sends.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
