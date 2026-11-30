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
	// nullSession is the session ID of an unauthenticated call: the login.
	nullSession = "00000000000000000000000000000000"
	// callGap spaces the plugin's http calls, across every instance: the
	// hub stops a WASM plugin that makes more than 10 host calls in a
	// second.
	callGap = 150 * time.Millisecond
	// maxAnswer is the largest answer the hub's http host function reads.
	maxAnswer = 1 << 20
)

// ubus status codes (libubus), as the first element of a call's result.
const (
	statusOK               = 0
	statusMethodNotFound   = 3
	statusNotFound         = 4
	statusPermissionDenied = 6
)

// JSON-RPC errors of uhttpd's ubus handler.
const (
	rpcObjectNotFound = -32000
	rpcSessionMissing = -32001
	rpcAccessDenied   = -32002
)

var (
	// errBadLogin is the router refusing the username or password.
	errBadLogin = errors.New("the router refused the username or password")
	// errDenied is a call the login's ACL does not allow.
	errDenied = errors.New("not allowed by the user's rpcd ACL")
	// errMissing is an object or method the router does not have: a package
	// that is not installed.
	errMissing = errors.New("not on this router")
	errBadJSON = errors.New("the router's answer is not valid JSON-RPC")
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

// client calls one router's ubus. It logs in on the first call, and again
// when the router no longer knows its session. The password and the
// session ID are never put in an error.
type client struct {
	// base is the router's web server, http(s)://host:port; host is its
	// host:port, for errors.
	base, host string
	user, pass string
	do         doer
	pace       *pacer

	mu  sync.Mutex
	sid string
	// denied are the object/method pairs this session was refused, even
	// after a fresh login: rpcd attaches ACLs at login, so asking again with
	// the same session changes nothing.
	denied map[string]bool
	nextID int
}

// newClient checks an instance's settings and returns its client.
func newClient(rawURL, user, pass string, do doer, pace *pacer) (*client, error) {
	base, err := normalizeURL(rawURL)
	if err != nil {
		return nil, err
	}
	user = strings.TrimSpace(user)
	if user == "" || len(user) > 64 || strings.ContainsFunc(user, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return nil, errors.New("the username must be 1 to 64 characters, without spaces")
	}
	if pass == "" || len(pass) > 255 {
		return nil, errors.New("the password must be 1 to 255 characters")
	}
	u, _ := url.Parse(base) // normalized: it parses
	return &client{base: base, host: u.Host, user: user, pass: pass, do: do, pace: pace}, nil
}

// normalizeURL returns the router's address as http(s)://host:port. A
// pasted LuCI or ubus address is the same router.
func normalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", errors.New("the router URL does not parse")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", errors.New("the router URL must be http(s)://host[:port]")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the router URL must be only http(s)://host[:port]: the login is its own settings")
	}
	path := strings.Trim(u.Path, "/")
	if path != "" && path != "ubus" && path != "cgi-bin/luci" {
		return "", errors.New("the router URL must be only http(s)://host[:port]")
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + net.JoinHostPort(u.Hostname(), port), nil
}

// rpcError is a JSON-RPC error of the ubus handler.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("ubus error %d", e.Code) }

// statusError is a ubus call that answered a status other than OK.
type statusError int

func (e statusError) Error() string { return fmt.Sprintf("ubus status %d", int(e)) }

// rawCall makes one JSON-RPC call with session sid and returns the data of
// its result, or the JSON-RPC error or ubus status it failed with.
func (c *client) rawCall(ctx context.Context, sid, object, method string, args any) (json.RawMessage, error) {
	if args == nil {
		args = struct{}{}
	}
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "call", "params": []any{sid, object, method, args},
	})
	if err != nil {
		return nil, fmt.Errorf("encode ubus call: %w", err)
	}
	if err := c.pace.wait(ctx); err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, sdk.HTTPRequest{
		Method: "POST", URL: c.base + "/ubus", Body: body,
		Header: map[string]string{"Content-Type": "application/json", "Accept": "application/json"},
	})
	if err != nil {
		if strings.Contains(err.Error(), "larger than") {
			return nil, fmt.Errorf("the router's answer is larger than the %d MiB the hub reads", maxAnswer>>20)
		}
		// Its error may name the host, never a body: no password.
		return nil, fmt.Errorf("cannot reach %s: %w", c.host, err)
	}
	switch {
	case resp.Status >= 300 && resp.Status < 400:
		if strings.HasPrefix(c.base, "http://") {
			return nil, errors.New("the router redirects to https: use an https:// URL")
		}
		return nil, fmt.Errorf("the router answered %d, a redirect", resp.Status)
	case resp.Status == 404:
		return nil, errors.New("the router has no /ubus: install uhttpd-mod-ubus (LuCI brings it)")
	case resp.Status != 200:
		return nil, fmt.Errorf("the router answered %d", resp.Status)
	}
	var env struct {
		Result []json.RawMessage `json:"result"`
		Error  *rpcError         `json:"error"`
	}
	if err := json.Unmarshal(resp.Body, &env); err != nil {
		return nil, errBadJSON
	}
	if env.Error != nil {
		return nil, env.Error
	}
	if len(env.Result) == 0 {
		return nil, errBadJSON
	}
	var status int
	if err := json.Unmarshal(env.Result[0], &status); err != nil {
		return nil, errBadJSON
	}
	if status != statusOK {
		return nil, statusError(status)
	}
	if len(env.Result) < 2 {
		return json.RawMessage("{}"), nil
	}
	return env.Result[1], nil
}

// login opens a session and returns its ID.
func (c *client) login(ctx context.Context) (string, error) {
	data, err := c.rawCall(ctx, nullSession, "session", "login", map[string]any{"username": c.user, "password": c.pass})
	var se statusError
	switch {
	case errors.As(err, &se) && int(se) == statusPermissionDenied:
		return "", errBadLogin
	case err != nil:
		return "", fmt.Errorf("log in: %w", err)
	}
	var out struct {
		Session string `json:"ubus_rpc_session"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Session == "" || len(out.Session) > 64 {
		return "", fmt.Errorf("log in: %w", errBadJSON)
	}
	return out.Session, nil
}

// session returns the current session, logging in if there is none.
func (c *client) session(ctx context.Context) (string, bool, error) {
	c.mu.Lock()
	sid := c.sid
	c.mu.Unlock()
	if sid != "" {
		return sid, false, nil
	}
	sid, err := c.login(ctx)
	if err != nil {
		return "", false, err
	}
	c.mu.Lock()
	c.sid, c.denied = sid, map[string]bool{}
	c.mu.Unlock()
	return sid, true, nil
}

// batch is a run of calls (one read, one action) that may log in again once
// between them.
type batch struct {
	c *client
	// relogged says the batch already logged in, or logged in again.
	relogged bool
}

func (c *client) batch() *batch { return &batch{c: c} }

// call calls object.method with args and decodes its data into out, if not
// nil. The first call of a batch refused with access denied logs in again,
// as the router answers so for an expired session too; after a login in the
// batch, a refusal means the session's ACL lacks the call, and the session
// remembers it. So a login whose ACL lacks several calls costs one login,
// not one per call and per read.
func (b *batch) call(ctx context.Context, object, method string, args, out any) error {
	c := b.c
	key := object + "." + method
	sid, fresh, err := c.session(ctx)
	if err != nil {
		return err
	}
	b.relogged = b.relogged || fresh
	c.mu.Lock()
	known := c.sid == sid && c.denied[key]
	c.mu.Unlock()
	if known {
		return fmt.Errorf("%s: %w", key, errDenied)
	}
	data, err := c.rawCall(ctx, sid, object, method, args)
	if isAccessDenied(err) && !b.relogged {
		b.relogged = true
		c.mu.Lock()
		if c.sid == sid {
			c.sid = ""
		}
		c.mu.Unlock()
		if sid, _, err = c.session(ctx); err != nil {
			return err
		}
		data, err = c.rawCall(ctx, sid, object, method, args)
	}
	if isAccessDenied(err) {
		c.mu.Lock()
		if c.sid == sid {
			c.denied[key] = true
		}
		c.mu.Unlock()
		return fmt.Errorf("%s: %w", key, errDenied)
	}
	if err != nil {
		var re *rpcError
		var se statusError
		if (errors.As(err, &re) && re.Code == rpcObjectNotFound) ||
			(errors.As(err, &se) && (int(se) == statusNotFound || int(se) == statusMethodNotFound)) {
			return fmt.Errorf("%s: %w", key, errMissing)
		}
		return fmt.Errorf("%s: %w", key, err)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s: the router's answer has an unexpected form", key)
	}
	return nil
}

// isAccessDenied reports whether err is the router's refusal of a session:
// unknown, expired, or lacking the call in its ACL.
func isAccessDenied(err error) bool {
	var re *rpcError
	if errors.As(err, &re) {
		return re.Code == rpcAccessDenied || re.Code == rpcSessionMissing
	}
	var se statusError
	return errors.As(err, &se) && int(se) == statusPermissionDenied
}

// restartDNS restarts dnsmasq: one rc init call.
func (c *client) restartDNS(ctx context.Context) error {
	return c.batch().call(ctx, "rc", "init", map[string]any{"name": "dnsmasq", "action": "restart"}, nil)
}

// clip returns s cut to at most n bytes, never inside a UTF-8 character.
// A router is not trusted to bound what it sends.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
