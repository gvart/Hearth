// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gvart/hearth/pkg/sdk"
)

const (
	// callGap spaces the plugin's http calls, from the end of one to the
	// start of the next: the hub stops a WASM plugin that makes more than
	// 10 host calls in a second, and the gap lets the module answer the
	// hub between calls.
	callGap = 150 * time.Millisecond
	// downFor is how long an instance whose Prometheus did not answer is
	// not asked again: queued chart reads then fail at once instead of
	// each waiting out the hub's 10 s http timeout.
	downFor = 15 * time.Second
	// maxErrMsg clips what a server says in its error body.
	maxErrMsg = 255
)

// doer makes an HTTP request: sdk.HTTP, the hub's http host function in
// WASM.
type doer func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error)

// pacer runs calls one at a time, at least gap after the previous one
// ended, across every instance: they share the module and its host-call
// budget. A call waiting its turn gives up when its context ends.
type pacer struct {
	once sync.Once
	// turn holds a token while a call runs.
	turn chan struct{}
	gap  time.Duration
	last time.Time
}

func (p *pacer) do(ctx context.Context, f func() error) error {
	p.once.Do(func() { p.turn = make(chan struct{}, 1) })
	select {
	case p.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-p.turn }()
	if d := time.Until(p.last.Add(p.gap)); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	} else if err := ctx.Err(); err != nil {
		return err
	}
	defer func() { p.last = time.Now() }()
	return f()
}

// sample is one value at one time.
type sample struct {
	T time.Time
	V float64
}

// series is a labelled time series; an instant query gives one sample.
type series struct {
	Labels  map[string]string
	Samples []sample
}

// client reads one Prometheus over its HTTP API (/api/v1/query and
// /api/v1/query_range). It only reads. A password or token goes in the
// Authorization header, never the URL, and never into an error.
type client struct {
	base *url.URL
	auth string
	do   doer
	pace *pacer
	now  func() time.Time

	mu        sync.Mutex
	downUntil time.Time
	downErr   error
}

// newClient returns a client for the Prometheus at rawURL, such as
// http://prometheus.lan:9090, with a path prefix if it has one. A username
// and password make basic auth; a token, a bearer token.
func newClient(rawURL, username, password, token string, do doer, pace *pacer) (*client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("the Prometheus URL does not parse")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("the Prometheus URL %q: want http(s)://host[:port][/prefix]", rawURL)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the Prometheus URL: no user, query or fragment; a password or token is its own setting")
	}
	c := &client{do: do, pace: pace, now: time.Now}
	switch {
	case token != "" && (username != "" || password != ""):
		return nil, errors.New("set a bearer token, or a username and password, not both")
	case token != "":
		c.auth = "Bearer " + token
	case username != "" || password != "":
		c.auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+password))
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = ""
	c.base = u
	return c, nil
}

// query evaluates q at t.
func (c *client) query(ctx context.Context, q string, t time.Time) ([]series, error) {
	return c.post(ctx, "/api/v1/query", url.Values{"query": {q}, "time": {formatTime(t)}})
}

// queryRange evaluates q from start to end every step.
func (c *client) queryRange(ctx context.Context, q string, start, end time.Time, step time.Duration) ([]series, error) {
	return c.post(ctx, "/api/v1/query_range", url.Values{
		"query": {q},
		"start": {formatTime(start)},
		"end":   {formatTime(end)},
		"step":  {strconv.FormatFloat(step.Seconds(), 'f', -1, 64)},
	})
}

func formatTime(t time.Time) string {
	return strconv.FormatFloat(float64(t.UnixMilli())/1000, 'f', 3, 64)
}

// apiResponse is the envelope of every Prometheus API answer.
type apiResponse struct {
	Status    string `json:"status"`
	ErrorType string `json:"errorType"`
	Error     string `json:"error"`
	Data      struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	} `json:"data"`
}

type apiSeries struct {
	Metric map[string]string   `json:"metric"`
	Value  []json.RawMessage   `json:"value"`  // vector: [ts, "v"]
	Values [][]json.RawMessage `json:"values"` // matrix: [[ts, "v"], ...]
}

// post sends one form POST, paced, and parses the answer. A Prometheus that
// did not answer is not asked again for downFor: the error is returned at
// once meanwhile. ctx bounds the wait for its turn; a call once started
// runs to its end, which the hub's http timeout bounds, so that one that
// times out marks its Prometheus down. Waiting gives ctx's error.
func (c *client) post(ctx context.Context, path string, v url.Values) ([]series, error) {
	if err := c.down(); err != nil {
		return nil, err
	}
	u := *c.base
	u.Path += path
	req := sdk.HTTPRequest{Method: "POST", URL: u.String(), Body: []byte(v.Encode()), Header: map[string]string{
		"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json",
	}}
	if c.auth != "" {
		req.Header["Authorization"] = c.auth
	}
	var resp sdk.HTTPResponse
	var down error
	started := false
	err := c.pace.do(ctx, func() error {
		// Again once its turn came: the read before may have found it down.
		if down = c.down(); down != nil {
			return nil
		}
		started = true
		var err error
		resp, err = c.do(context.WithoutCancel(ctx), req)
		return err
	})
	switch {
	case down != nil:
		return nil, down
	case !started && err != nil:
		return nil, err
	}
	if err != nil {
		if strings.Contains(err.Error(), "response larger than") {
			// The hub's cap on an http call's answer, not a network error.
			return nil, fmt.Errorf("the answer of %s is larger than the 1 MiB the hub reads: %w", c.base.Host, err)
		}
		// Its error may name the URL, never a header: no credential.
		err = fmt.Errorf("cannot reach %s: %w", c.base.Host, err)
		c.mu.Lock()
		c.downUntil, c.downErr = c.now().Add(downFor), err
		c.mu.Unlock()
		return nil, err
	}
	var r apiResponse
	if jerr := json.Unmarshal(resp.Body, &r); jerr != nil || r.Status == "" {
		msg := fmt.Sprintf("%s answered HTTP %d, not a Prometheus API response", c.base.Host, resp.Status)
		if resp.Status == 401 || resp.Status == 403 {
			msg += " (wrong username, password or token?)"
		}
		return nil, errors.New(msg)
	}
	if r.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s: %s", clip(r.ErrorType, maxErrMsg), clip(r.Error, maxErrMsg))
	}
	return parseResult(r.Data.ResultType, r.Data.Result)
}

// down is why the Prometheus is not asked now: the error of a read that
// found it down less than downFor ago; nil if it is asked.
func (c *client) down() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now().Before(c.downUntil) {
		return c.downErr
	}
	return nil
}

func parseResult(typ string, raw json.RawMessage) ([]series, error) {
	if typ != "vector" && typ != "matrix" {
		return nil, fmt.Errorf("prometheus: unsupported result type %q", clip(typ, 32))
	}
	var in []apiSeries
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("prometheus: decode %s: %w", typ, err)
	}
	out := make([]series, 0, len(in))
	for _, s := range in {
		pairs := s.Values
		if typ == "vector" {
			pairs = [][]json.RawMessage{s.Value}
		}
		ser := series{Labels: s.Metric, Samples: make([]sample, 0, len(pairs))}
		for _, p := range pairs {
			smp, err := parseSample(p)
			if err != nil {
				return nil, err
			}
			ser.Samples = append(ser.Samples, smp)
		}
		out = append(out, ser)
	}
	return out, nil
}

func parseSample(p []json.RawMessage) (sample, error) {
	if len(p) != 2 {
		return sample{}, errors.New("prometheus: malformed sample")
	}
	var ts float64
	var vs string
	if err := json.Unmarshal(p[0], &ts); err != nil {
		return sample{}, fmt.Errorf("prometheus: sample time: %w", err)
	}
	if err := json.Unmarshal(p[1], &vs); err != nil {
		return sample{}, fmt.Errorf("prometheus: sample value: %w", err)
	}
	v, err := strconv.ParseFloat(vs, 64)
	if err != nil {
		return sample{}, fmt.Errorf("prometheus: sample value: %w", err)
	}
	sec, frac := math.Modf(ts)
	return sample{T: time.Unix(int64(sec), int64(math.Round(frac*1e3))*int64(time.Millisecond)).UTC(), V: v}, nil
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
