// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

// maxConnsH1 is the most connections an instance opens over HTTP/1.1, under
// the hub's 16, with room for a connection being replaced.
const maxConnsH1 = 12

// maxListItems is the most items a list of one resource takes, across its
// pages: a homelab cluster has far fewer.
const maxListItems = 20000

const (
	// dialGap spaces the plugin's dials and closes, across every instance:
	// the hub stops a WASM plugin that makes more than 10 host calls in a
	// second, and each is one. A dial that fails is two (the SDK closes
	// its handle at once), so the gap keeps the rate at 7.5 a second at
	// most, under the 10 of any one-second window.
	dialGap = 200 * time.Millisecond
	// requestTimeout bounds a request other than a watch: its answer's
	// headers and body.
	requestTimeout = 30 * time.Second
	// watchSeconds is how long the API server keeps a watch open before
	// the plugin watches again: under the hub's 5 minutes of an idle
	// connection.
	watchSeconds = 240
	// pageSize is the most items a list page asks for.
	pageSize = 500
	// maxObject bounds one object of a list or a watch: a larger one fails
	// the read rather than the module's memory.
	maxObject = 1 << 20
	// maxHeaderBytes caps an answer's headers.
	maxHeaderBytes = 64 << 10
	// idleTimeout closes a connection unused for this long, before the
	// hub's own 5 minutes do.
	idleTimeout = 2 * time.Minute
	// readErrWait is how long a failed request waits to learn why its
	// connection's read failed.
	readErrWait = 250 * time.Millisecond
)

// Secret settings fields: the client certificate and key the hub presents
// in the handshake (the plugin only names them), and the bearer token the
// plugin sends.
const (
	fieldCert  = "client_cert"
	fieldKey   = "client_key"
	fieldToken = "token"
)

// Errors of the client.
var (
	// ErrWriteOutcomeUnknown marks a write that was sent and never
	// answered: the cluster may have carried it out.
	ErrWriteOutcomeUnknown = errors.New("the request may have reached the cluster")
	errTooLarge            = fmt.Errorf("an object larger than %d bytes", maxObject)
)

// dialFunc dials addr with TLS as cfg says: the SDK's DialTLS, through the
// hub; tests dial on their own.
type dialFunc func(ctx context.Context, addr string, cfg sdk.TLSConfig) (net.Conn, error)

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

// pacedConn is a connection whose Close waits its turn: a close is a host
// call too. It tells its client why a read failed: HTTP/2 keeps only that
// the connection could not be set up.
type pacedConn struct {
	net.Conn
	pace   *pacer
	failed func(error)
	once   sync.Once
}

func (c *pacedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && c.failed != nil {
		c.failed(err)
	}
	return n, err
}

func (c *pacedConn) Close() error {
	var err error
	c.once.Do(func() {
		_ = c.pace.wait(context.Background())
		err = c.Conn.Close()
	})
	return err
}

// client talks to one API server: lists, watches, pod logs and the writes
// of the commands. The hub dials it and does the TLS handshake: it checks
// the server against the instance's CA (or the system's roots) and
// presents the instance's client certificate, if set. The module speaks
// HTTP/2 with prior knowledge, or HTTP/1.1, over that connection, as the
// handshake chose.
type client struct {
	// maxItems is the most items a list takes: maxListItems, but in tests.
	maxItems int
	instance string
	addr     string
	base     string
	tls      sdk.TLSConfig
	token    string
	dial     dialFunc
	pace     *pacer

	// setup serializes the first dial, which may wait its turn to dial:
	// mu is never held across it, so a status never waits for a dial.
	setup sync.Mutex
	mu    sync.Mutex
	// http is made by the first dial, which learns the protocol.
	http  *http.Client
	proto string
	// first is the connection the first dial made, handed to the transport.
	first net.Conn
	// readErr is why a connection's read failed last, at readErrAt: such as
	// a TLS 1.3 server refusing the client certificate, which the client
	// reads only after its side of the handshake is done.
	readErr   error
	readErrAt time.Time
}

// settings are an instance's plain settings.
type settings struct {
	Server        string `json:"server"`
	CA            string `json:"ca"`
	TLSServerName string `json:"tls_server_name"`
}

// newClient checks an instance's settings and secrets and returns its
// client. Nothing is dialled until the first request.
func newClient(instance string, set settings, secrets map[string]string, dial dialFunc, pace *pacer) (*client, error) {
	u, err := url.Parse(strings.TrimSpace(set.Server))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return nil, errors.New("server: want the API server's https:// URL, as the kubeconfig's cluster.server, such as https://10.0.0.2:6443")
	}
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "443"
	}
	c := &client{
		instance: instance, addr: net.JoinHostPort(strings.ToLower(host), port), dial: dial, pace: pace,
		token: strings.TrimSpace(secrets[fieldToken]), maxItems: maxListItems,
	}
	c.base = "http://" + c.addr
	c.tls = sdk.TLSConfig{ServerName: strings.TrimSpace(set.TLSServerName), ALPN: []string{"h2", "http/1.1"}}
	if strings.TrimSpace(set.CA) != "" {
		ca, err := normalizeCA(set.CA)
		if err != nil {
			return nil, err
		}
		c.tls.CA = ca
	}
	hasCert, hasKey := secrets[fieldCert] != "", secrets[fieldKey] != ""
	switch {
	case hasCert != hasKey:
		return nil, errors.New("client_cert and client_key go together: set both, as the kubeconfig's client-certificate-data and client-key-data, or neither")
	case hasCert:
		c.tls.Instance, c.tls.ClientCert, c.tls.ClientKey = instance, fieldCert, fieldKey
	case c.token == "":
		return nil, errors.New("set a credential: the token, or client_cert and client_key, of the kubeconfig's user")
	}
	if strings.ContainsAny(c.token, " \t\r\n") {
		return nil, errors.New("token: one line, as the kubeconfig's user.token")
	}
	return c, nil
}

// normalizeCA is ca as PEM: the kubeconfig's certificate-authority-data as
// it is (the base64 of PEM), or PEM. It must hold a certificate.
func normalizeCA(ca string) (string, error) {
	b := pemOrBase64(ca)
	pool := x509.NewCertPool()
	if len(b) == 0 || !pool.AppendCertsFromPEM(b) {
		return "", errors.New("ca: want the kubeconfig's certificate-authority-data, or a PEM certificate")
	}
	return string(b), nil
}

// pemOrBase64 is s as PEM: s itself, or what it decodes to when it is the
// base64 of PEM.
func pemOrBase64(s string) []byte {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "-----") {
		if b, err := base64.StdEncoding.DecodeString(s); err == nil {
			if blk, _ := pem.Decode(b); blk != nil {
				return b
			}
		}
	}
	return []byte(s)
}

func (c *client) noteReadErr(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readErr, c.readErrAt = err, time.Now()
}

// readFailure is why a connection's read failed since start, waiting up to
// readErrWait for it.
func (c *client) readFailure(ctx context.Context, start time.Time) error {
	deadline := time.Now().Add(readErrWait)
	for {
		c.mu.Lock()
		err, at := c.readErr, c.readErrAt
		c.mu.Unlock()
		if err != nil && !at.Before(start) {
			return err
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// dialPaced dials the server, paced, as a connection the transport closes
// paced too.
func (c *client) dialPaced(ctx context.Context) (net.Conn, error) {
	if err := c.pace.wait(ctx); err != nil {
		return nil, err
	}
	conn, err := c.dial(ctx, c.addr, c.tls)
	if err != nil {
		// The SDK closed the handle of a dial that failed: a host call
		// too, which takes the next turn.
		_ = c.pace.wait(context.WithoutCancel(ctx))
		return nil, err
	}
	return &pacedConn{Conn: conn, pace: c.pace, failed: c.noteReadErr}, nil
}

// httpClient is the client's HTTP client, made by a first dial that learns
// whether the server speaks HTTP/2 (one connection for every request) or
// HTTP/1.1 only (one a request in flight).
func (c *client) httpClient(ctx context.Context) (*http.Client, error) {
	c.setup.Lock()
	defer c.setup.Unlock()
	c.mu.Lock()
	hc := c.http
	c.mu.Unlock()
	if hc != nil {
		return hc, nil
	}
	conn, err := c.dialPaced(ctx)
	if err != nil {
		return nil, err
	}
	proto := sdk.ALPN(conn.(*pacedConn).Conn)
	var protocols http.Protocols
	if proto == "h2" {
		// The hub did TLS: the module speaks h2 with prior knowledge.
		protocols.SetUnencryptedHTTP2(true)
	} else {
		protocols.SetHTTP1(true)
	}
	tr := &http.Transport{
		Protocols:           &protocols,
		MaxIdleConnsPerHost: 2,
		// Over HTTP/1.1 each request holds a connection: the seven watches,
		// and a drain's evictions at once. The hub lets an instance hold 16;
		// past maxConnsH1, requests wait for one rather than fail.
		MaxConnsPerHost:        maxConnsH1,
		IdleConnTimeout:        idleTimeout,
		MaxResponseHeaderBytes: maxHeaderBytes,
		ResponseHeaderTimeout:  requestTimeout,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c.mu.Lock()
			first := c.first
			c.first = nil
			c.mu.Unlock()
			if first != nil {
				return first, nil
			}
			return c.dialPaced(ctx)
		},
	}
	if proto == "h2" {
		tr.HTTP2 = &http.HTTP2Config{MaxReceiveBufferPerConnection: 4 << 20, MaxReceiveBufferPerStream: 1 << 20}
	}
	hc = &http.Client{Transport: tr}
	c.mu.Lock()
	c.proto, c.first, c.http = proto, conn, hc
	c.mu.Unlock()
	return hc, nil
}

// close drops the client's connections.
func (c *client) close() {
	c.mu.Lock()
	hc, first := c.http, c.first
	c.first = nil
	c.mu.Unlock()
	if first != nil {
		_ = first.Close()
	}
	if hc != nil {
		hc.CloseIdleConnections()
	}
}

// protocol is the protocol the server chose: h2 or http/1.1, "" before the
// first dial.
func (c *client) protocol() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.http != nil && c.proto == "" {
		return "http/1.1"
	}
	return c.proto
}

// apiError is a non-2xx answer of the API server.
type apiError struct {
	Code    int
	Message string
}

func (e *apiError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("kubernetes API: HTTP %d", e.Code)
	}
	return fmt.Sprintf("kubernetes API: %s (HTTP %d)", e.Message, e.Code)
}

func hasCode(err error, code int) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Code == code
}

// clip cuts s to n bytes of valid UTF-8, on one line.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// do sends method path?q with body, of contentType, and returns the
// response of a 2xx answer; the caller closes its body. A write that got a
// connection and no answer, or an answer that it timed out, fails with an
// error wrapping ErrWriteOutcomeUnknown. Errors never carry the token.
func (c *client) do(ctx context.Context, method, path string, q url.Values, contentType string, body []byte) (*http.Response, error) {
	hc, err := c.httpClient(ctx)
	if err != nil {
		return nil, c.connError(err)
	}
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(httptrace.WroteRequestInfo) { sent.Store(true) },
	})
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "hearth-kubernetes/"+version)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	start := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		if why := c.readFailure(ctx, start); why != nil {
			err = why
		}
		err = c.connError(err)
		if method != http.MethodGet && sent.Load() {
			return nil, fmt.Errorf("%w: %w", err, ErrWriteOutcomeUnknown)
		}
		return nil, err
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	var st status
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if json.Unmarshal(b, &st) != nil || st.Message == "" {
		st.Message = string(b)
	}
	err = &apiError{Code: resp.StatusCode, Message: clip(st.Message, 300)}
	if method != http.MethodGet && timedOut(resp.StatusCode, st.Reason) {
		return nil, fmt.Errorf("%w: %w", err, ErrWriteOutcomeUnknown)
	}
	return nil, err
}

// connError is err of a request that got no answer, without its URL: the
// URL is the client's own http:// one, which would only confuse.
func (c *client) connError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: no answer in time: %w", c.addr, err)
	}
	return fmt.Errorf("%s: %w", c.addr, err)
}

// timedOut reports whether an answer says the API server gave up waiting
// rather than refusing: the write may still complete.
func timedOut(code int, reason string) bool {
	return code == http.StatusGatewayTimeout || reason == "Timeout" ||
		(code == http.StatusInternalServerError && reason == "ServerTimeout")
}

// limitReader fails a read past limit: it bounds what one object of a list
// or a watch may take, the decoder moving limit on after each.
type limitReader struct {
	r     io.Reader
	n     int64
	limit int64
}

func (l *limitReader) Read(b []byte) (int, error) {
	if l.n >= l.limit {
		return 0, errTooLarge
	}
	if left := l.limit - l.n; int64(len(b)) > left {
		b = b[:left]
	}
	n, err := l.r.Read(b)
	l.n += int64(n)
	return n, err
}

// allow lets the reader take maxObject bytes more: one object, past what
// the decoder holds already.
func (l *limitReader) allow() { l.limit = l.n + maxObject }

// itemFunc decodes one item of a list from dec. A type error (a field of
// an unexpected type) is returned after the item was consumed: the list
// goes on.
type itemFunc func(dec *json.Decoder) error

// list reads every item of path with each, page by page, and returns the
// list's resource version. Items are decoded one at a time, yielding, so
// that the hub's pings are answered during a long list.
func (c *client) list(ctx context.Context, path, fieldSelector string, each itemFunc) (string, int, error) {
	cont, skipped, items := "", 0, 0
	counted := func(dec *json.Decoder) error {
		// A server that never ends its pages cannot fill the module.
		if items++; items > c.maxItems {
			return fmt.Errorf("more than %d items", c.maxItems)
		}
		return each(dec)
	}
	for {
		q := url.Values{"limit": {strconv.Itoa(pageSize)}}
		if fieldSelector != "" {
			q.Set("fieldSelector", fieldSelector)
		}
		if cont != "" {
			q.Set("continue", cont)
		}
		rctx, cancel := context.WithTimeout(ctx, requestTimeout)
		resp, err := c.do(rctx, http.MethodGet, path, q, "", nil)
		if err != nil {
			cancel()
			return "", skipped, err
		}
		var meta listMeta
		var next string
		n, err := decodeList(resp.Body, &meta, counted)
		_ = resp.Body.Close()
		cancel()
		skipped += n
		if err != nil {
			return "", skipped, fmt.Errorf("list %s: %w", path, err)
		}
		next = meta.Continue
		if next == "" {
			return meta.ResourceVersion, skipped, nil
		}
		cont = next
	}
}

// decodeList decodes a list's body: its metadata into meta, and each item
// with each. It returns the number of items skipped for a type error.
func decodeList(body io.Reader, meta *listMeta, each itemFunc) (int, error) {
	lr := &limitReader{r: body, limit: maxObject}
	dec := json.NewDecoder(lr)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return 0, fmt.Errorf("not a list: %w", tokenErr(err))
	}
	skipped := 0
	for dec.More() {
		lr.allow()
		t, err := dec.Token()
		if err != nil {
			return skipped, err
		}
		key, _ := t.(string)
		switch key {
		case "metadata":
			if err := dec.Decode(meta); err != nil {
				return skipped, err
			}
		case "items":
			if t, err := dec.Token(); err != nil || t == nil {
				if err != nil {
					return skipped, err
				}
				continue // "items": null
			} else if t != json.Delim('[') {
				return skipped, errors.New("items is not an array")
			}
			for dec.More() {
				lr.allow()
				if err := each(dec); err != nil {
					var te *json.UnmarshalTypeError
					if !errors.As(err, &te) {
						return skipped, err
					}
					skipped++
				}
				sdk.Yield()
			}
			if _, err := dec.Token(); err != nil {
				return skipped, err
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return skipped, err
			}
		}
	}
	return skipped, nil
}

func tokenErr(err error) error {
	if err == nil {
		return errors.New("unexpected JSON")
	}
	return err
}

// watch streams the changes of path after resource version rv. The caller
// closes the body.
func (c *client) watch(ctx context.Context, path, rv string) (io.ReadCloser, error) {
	resp, err := c.do(ctx, http.MethodGet, path, url.Values{
		"watch":               {"1"},
		"resourceVersion":     {rv},
		"allowWatchBookmarks": {"true"},
		"timeoutSeconds":      {strconv.Itoa(watchSeconds)},
	}, "", nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// getObject decodes the object at path into v.
func (c *client) getObject(ctx context.Context, path string, v any) error {
	resp, err := c.do(ctx, http.MethodGet, path, nil, "", nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxObject)).Decode(v); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

// Content types of the writes.
const (
	mergePatch     = "application/merge-patch+json"
	strategicPatch = "application/strategic-merge-patch+json"
)

// send sends method path with a JSON body of contentType (application/json
// if empty) and drops the answer.
func (c *client) send(ctx context.Context, method, path, contentType string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if contentType == "" {
		contentType = "application/json"
	}
	resp, err := c.do(ctx, method, path, nil, contentType, b)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.Body.Close()
}

// deleteObject deletes the object at path.
func (c *client) deleteObject(ctx context.Context, path string) error {
	resp, err := c.do(ctx, http.MethodDelete, path, nil, "", nil)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.Body.Close()
}

// logs reads the last lines of a pod container's log, at most limitBytes.
func (c *client) logs(ctx context.Context, namespace, pod, container string, tailLines, limitBytes int) ([]byte, error) {
	q := url.Values{
		"tailLines":  {strconv.Itoa(tailLines)},
		"limitBytes": {strconv.Itoa(limitBytes)},
	}
	if container != "" {
		q.Set("container", container)
	}
	// The names are validated object names (validObjectName): nothing to
	// escape.
	resp, err := c.do(ctx, http.MethodGet, "/api/v1/namespaces/"+namespace+"/pods/"+pod+"/log", q, "", nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return io.ReadAll(io.LimitReader(resp.Body, int64(limitBytes)))
}
