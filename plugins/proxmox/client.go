// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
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
	// maxMessage caps the part of an error message taken from the server.
	maxMessage = 200
	// statusNodeUnreachable is what Proxmox VE answers when the node it
	// should proxy a request to is down.
	statusNodeUnreachable = 595
)

// errBadToken is the server refusing the API token.
var errBadToken = errors.New("the server refused the API token")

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

// client calls one server's API with an API token, sent as the
// PVEAPIToken header with every request. The token is never put in an
// error.
type client struct {
	// base is the server's API, https://host:port/api2/json; host is its
	// host:port, for errors.
	base, host string
	token      string
	do         doer
	pace       *pacer
}

// newClient checks an instance's settings and returns its client.
func newClient(rawURL, token string, do doer, pace *pacer) (*client, error) {
	base, err := normalizeURL(rawURL)
	if err != nil {
		return nil, err
	}
	if token, err = normalizeToken(token); err != nil {
		return nil, err
	}
	u, _ := url.Parse(base) // normalized: it parses
	return &client{base: base + "/api2/json", host: u.Host, token: token, do: do, pace: pace}, nil
}

// normalizeURL returns the server's address as https://host:port. There is
// no plain http: the token goes with every request. The port must be typed:
// the hub grants, and pins, the host:port of the URL as typed, where no
// port is 443, while Proxmox VE serves its API on 8006.
func normalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", errors.New("the server URL does not parse")
	}
	if u.Scheme == "http" {
		return "", errors.New("the server URL must be https://: the API token would cross the network in the clear")
	}
	if u.Scheme != "https" || u.Hostname() == "" {
		return "", errors.New("the server URL must be https://host:port")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the server URL must be only https://host:port: the token is its own setting")
	}
	if path := strings.Trim(u.Path, "/"); path != "" && path != "api2/json" {
		return "", errors.New("the server URL must be only https://host:port")
	}
	port := u.Port()
	if port == "" {
		return "", errors.New("the server URL needs its port: Proxmox VE serves its API on 8006, such as https://pve.lan:8006 (type :443 for a proxy on 443)")
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", errors.New("the server URL's port must be 1 to 65535")
	}
	return "https://" + net.JoinHostPort(u.Hostname(), port), nil
}

// normalizeToken checks that raw has the form of an API token,
// user@realm!tokenid=secret, with or without the header's PVEAPIToken=
// prefix.
func normalizeToken(raw string) (string, error) {
	const form = "the API token must look like user@realm!tokenid=secret"
	token := strings.TrimPrefix(strings.TrimSpace(raw), "PVEAPIToken=")
	id, secret, ok := strings.Cut(token, "=")
	if !ok || secret == "" {
		return "", errors.New(form)
	}
	user, tokenID, ok := strings.Cut(id, "!")
	if !ok || tokenID == "" || !strings.Contains(user, "@") || len(token) > 512 {
		return "", errors.New(form)
	}
	for _, r := range token {
		if r <= ' ' || r >= 0x7f {
			return "", errors.New(form)
		}
	}
	return token, nil
}

// transportError is a request that got no answer: the server may or may
// not have acted on it.
type transportError struct{ err error }

func (e *transportError) Error() string { return e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

// statusError is an API answer other than success.
type statusError struct {
	code    int
	message string
}

func (e *statusError) Error() string {
	switch e.code {
	case 401:
		return errBadToken.Error()
	case 403:
		return "the API token lacks a privilege for this: " + e.message
	case statusNodeUnreachable:
		return "the node is unreachable"
	}
	if e.code >= 300 && e.code < 400 {
		return fmt.Sprintf("the server answered %d, a redirect: check the URL and port of its API", e.code)
	}
	if e.message != "" {
		return fmt.Sprintf("the server answered %d: %s", e.code, e.message)
	}
	return fmt.Sprintf("the server answered %d", e.code)
}

// call makes one API request and returns the body of a successful answer.
func (c *client) call(ctx context.Context, method, path string) ([]byte, error) {
	req := sdk.HTTPRequest{
		Method: method, URL: c.base + path,
		Header: map[string]string{"Authorization": "PVEAPIToken=" + c.token, "Accept": "application/json"},
	}
	if err := c.pace.wait(ctx); err != nil {
		return nil, err // not sent
	}
	resp, err := c.do(ctx, req)
	if err != nil {
		if strings.Contains(err.Error(), "larger than") {
			return nil, fmt.Errorf("the server's answer is larger than the %d MiB the hub reads", maxAnswer>>20)
		}
		// Its error may name the host, never a header: no token.
		return nil, &transportError{fmt.Errorf("cannot reach %s: %s", c.host, c.scrub(err.Error()))}
	}
	if resp.Status != 200 {
		return nil, &statusError{code: resp.Status, message: c.serverMessage(resp.Body)}
	}
	return resp.Body, nil
}

// serverMessage is what the server said went wrong, cut short and never
// carrying the token.
func (c *client) serverMessage(body []byte) string {
	var env struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &env) // an error page has no message
	msg := c.scrub(strings.TrimSpace(env.Message))
	if len(msg) > maxMessage {
		msg = clip(msg, maxMessage) + "…"
	}
	return msg
}

// scrub takes the token, and its secret alone, out of s.
func (c *client) scrub(s string) string {
	s = strings.ReplaceAll(s, c.token, "[token]")
	if _, secret, ok := strings.Cut(c.token, "="); ok {
		s = strings.ReplaceAll(s, secret, "[token]")
	}
	return s
}

// resources reads the nodes, guests and storage of the whole cluster in
// one request, which still answers when a node is down.
func (c *client) resources(ctx context.Context) ([]resource, error) {
	body, err := c.call(ctx, "GET", "/cluster/resources")
	if err != nil {
		return nil, err
	}
	return decodeResources(body)
}

// guestAction asks the node g runs on to start, stop or reboot it, and
// returns the ID of the task the server queued.
func (c *client) guestAction(ctx context.Context, g Guest, verb string) (string, error) {
	path := "/nodes/" + url.PathEscape(g.Node) + "/" + g.Kind + "/" + strconv.Itoa(g.VMID) + "/status/" + verb
	body, err := c.call(ctx, "POST", path)
	if err != nil {
		return "", err
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	var upid string
	if json.Unmarshal(body, &env) != nil || json.Unmarshal(env.Data, &upid) != nil {
		// It answered 200: the task was queued, whatever its body says.
		return "", nil
	}
	return clip(upid, maxFieldLength), nil
}

// clip returns s cut to at most n bytes, never inside a UTF-8 character. A
// server is not trusted to bound what it sends.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
