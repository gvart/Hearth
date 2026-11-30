// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gvart/hearth/pkg/sdk"
)

const (
	// perPage is the page size of a systems listing; items a page holds
	// beyond it are not read. 200 systems fit well within the 1 MiB a
	// response of the http host function may hold.
	perPage = 200
	// maxSystems is the most systems a read keeps: the hub takes at most
	// 256 devices from a plugin. A read stops paging once it has them.
	maxSystems = 256
	// maxField caps a name or other text Beszel reports: the hub takes
	// names of at most 128 bytes.
	maxField = 128
	// callGap is the least time between two requests, of any instance:
	// the hub stops a module that makes more than 10 host calls a second.
	callGap = 150 * time.Millisecond
)

// Statuses of a system, as Beszel names them.
const (
	StatusUp      = "up"
	StatusDown    = "down"
	StatusPaused  = "paused"
	StatusPending = "pending"
)

// System is one system Beszel monitors.
type System struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Host is the address Beszel reaches the system's agent at: an IP
	// address or a hostname.
	Host string `json:"host"`
	// Status is StatusUp, StatusDown, StatusPaused or StatusPending.
	Status string `json:"status"`
	// CPU, Memory and Disk are percentages in use; Disk is the root
	// filesystem.
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memory"`
	Disk   float64 `json:"disk"`
	// Uptime is in seconds.
	Uptime       uint64 `json:"uptime"`
	AgentVersion string `json:"agent_version"`
}

// doFunc makes one HTTP request: sdk.HTTP, the hub's http host function in
// WASM.
type doFunc func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error)

// Client reads one Beszel hub, over Beszel's PocketBase REST API. It only
// reads.
//
// Each read logs in as a Beszel user with its email and password
// (POST /api/collections/users/auth-with-password) and lists the systems
// that user can see (GET /api/collections/systems/records). A read-only
// Beszel user is enough. The password and the auth token are never logged
// or put in an error.
type Client struct {
	base     *url.URL
	email    string
	password string
	do       doFunc
	// pace spaces its requests and those of the other instances; nil
	// leaves them unspaced.
	pace *pacer
}

// pacer keeps requests at least gap apart.
type pacer struct {
	gap time.Duration

	mu   sync.Mutex
	next time.Time
}

// wait returns once a request may be sent, or when ctx is done.
func (p *pacer) wait(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	now := time.Now()
	at := now
	if p.next.After(now) {
		at = p.next
	}
	p.next = at.Add(p.gap)
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(at.Sub(now)):
		return nil
	}
}

// NewClient returns a client for the Beszel hub at rawURL, e.g.
// http://beszel.lan:8090, logging in as email with password. A nil do
// uses sdk.HTTP.
func NewClient(rawURL, email, password string, do doFunc) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("beszel url: not a URL")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("beszel url: want http(s)://host[:port]")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("beszel url: no user, query or fragment; the password has a field of its own")
	}
	if email == "" || password == "" {
		return nil, errors.New("beszel: an email and a password are required")
	}
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), "/api")
	if do == nil {
		do = sdk.HTTP
	}
	return &Client{base: u, email: email, password: password, do: do}, nil
}

// URL is the Beszel hub's URL: it holds no secret.
func (c *Client) URL() string { return c.base.String() }

// record is a record of the systems collection, as the API returns it.
type record struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Host   string `json:"host"`
	Status string `json:"status"`
	Info   struct {
		Uptime       uint64  `json:"u"`
		CPU          float64 `json:"cpu"`
		MemPct       float64 `json:"mp"`
		DiskPct      float64 `json:"dp"`
		AgentVersion string  `json:"v"`
	} `json:"info"`
}

// listResponse is a page of a listing: its totalPages, totalItems and at
// most perPage items.
type listResponse struct {
	TotalPages int
	TotalItems int
	Items      []record
}

// decode reads a page from r. It decodes the items one at a time and stops
// at perPage of them, so a page holding more costs no more memory than
// perPage items.
func (p *listResponse) decode(r io.Reader) error {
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
		case "totalPages":
			if err := dec.Decode(&p.TotalPages); err != nil {
				return err
			}
		case "totalItems":
			if err := dec.Decode(&p.TotalItems); err != nil {
				return err
			}
		case "items":
			if err := delim(dec, '['); err != nil {
				return err
			}
			for dec.More() {
				if len(p.Items) == perPage {
					return nil // the rest of the page is not read
				}
				var rec record
				if err := dec.Decode(&rec); err != nil {
					return err
				}
				p.Items = append(p.Items, rec)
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

// Listing is what a read found: the systems, at most maxSystems, sorted by
// name, and how many Beszel has in all.
type Listing struct {
	Systems []System
	Total   int
}

// Systems logs in and returns the systems the user can see, by name, the
// first maxSystems of them.
func (c *Client) Systems(ctx context.Context) (Listing, error) {
	token, err := c.login(ctx)
	if err != nil {
		return Listing{}, err
	}
	var out Listing
	for page := 1; ; page++ {
		q := url.Values{
			"page":    {strconv.Itoa(page)},
			"perPage": {strconv.Itoa(perPage)},
			"sort":    {"name"},
			"fields":  {"id,name,host,status,info"},
		}
		var res listResponse
		if err := c.request(ctx, http.MethodGet, "/api/collections/systems/records", q, token, nil, res.decode); err != nil {
			return Listing{}, fmt.Errorf("beszel systems: %w", err)
		}
		out.Total = max(res.TotalItems, len(out.Systems)+len(res.Items))
		for _, r := range res.Items {
			if len(out.Systems) == maxSystems {
				break
			}
			out.Systems = append(out.Systems, System{
				ID: clip(r.ID), Name: clip(r.Name), Host: clip(r.Host), Status: clip(r.Status),
				CPU: pct(r.Info.CPU), Memory: pct(r.Info.MemPct), Disk: pct(r.Info.DiskPct),
				Uptime: r.Info.Uptime, AgentVersion: clip(r.Info.AgentVersion),
			})
		}
		if page >= res.TotalPages || len(res.Items) == 0 || len(out.Systems) == maxSystems {
			break
		}
	}
	return out, nil
}

// clip trims s, makes it valid UTF-8 and cuts it to maxField bytes on a
// character boundary.
func clip(s string) string {
	s = strings.ToValidUTF8(strings.TrimSpace(s), "")
	for len(s) > maxField {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s
}

// pct clamps a percentage to 0..100.
func pct(v float64) float64 { return min(max(v, 0), 100) }

// login authenticates as the user and returns its token.
func (c *Client) login(ctx context.Context) (string, error) {
	body, err := json.Marshal(map[string]string{"identity": c.email, "password": c.password})
	if err != nil {
		return "", fmt.Errorf("beszel login: %w", err)
	}
	var res struct {
		Token string `json:"token"`
	}
	if err := c.request(ctx, http.MethodPost, "/api/collections/users/auth-with-password", nil, "", body, jsonInto(&res)); err != nil {
		return "", fmt.Errorf("beszel login: %w", err)
	}
	if res.Token == "" {
		return "", errors.New("beszel login: no token in the response")
	}
	return res.Token, nil
}

// apiError is PocketBase's error body.
type apiError struct {
	Status  int    `json:"status"`
	Message string `json:"message"`
}

// jsonInto returns a decode function for request that unmarshals into out.
func jsonInto(out any) func(io.Reader) error {
	return func(r io.Reader) error { return json.NewDecoder(r).Decode(out) }
}

// request sends one request, paced, and hands a 2xx response to decode.
// Errors name the status and PocketBase's message, never the request: it
// holds the password or the token.
func (c *Client) request(ctx context.Context, method, path string, q url.Values, token string, body []byte, decode func(io.Reader) error) error {
	if err := c.pace.wait(ctx); err != nil {
		return err
	}
	u := *c.base
	u.Path = strings.TrimSuffix(u.Path, "/") + path
	u.RawQuery = q.Encode()
	header := map[string]string{"Accept": "application/json"}
	if body != nil {
		header["Content-Type"] = "application/json"
	}
	if token != "" {
		// PocketBase takes the token as is, without a scheme.
		header["Authorization"] = token
	}
	resp, err := c.do(ctx, sdk.HTTPRequest{Method: method, URL: u.String(), Header: header, Body: body})
	if err != nil {
		// The URL holds no secret: the token goes in a header, the
		// password in the body.
		return err
	}
	if resp.Status/100 != 2 {
		var e apiError
		_ = json.Unmarshal(resp.Body, &e)
		msg := fmt.Sprintf("HTTP %d", resp.Status)
		if e.Message != "" {
			msg += ": " + clip(e.Message)
		}
		if token == "" && body != nil && resp.Status == http.StatusBadRequest {
			msg += " (wrong email or password?)"
		}
		return errors.New(msg)
	}
	if err := decode(bytes.NewReader(resp.Body)); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
