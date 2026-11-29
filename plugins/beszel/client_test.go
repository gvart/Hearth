// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gvart/hearth/plugins/beszel/beszelmock"
)

func serve(t *testing.T, m http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	return srv.URL
}

func newClient(t *testing.T, m *beszelmock.Server, password string) *Client {
	t.Helper()
	c, err := NewClient(serve(t, m)+"/", beszelmock.Email, password, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.gap = 0
	return c
}

func TestSystems(t *testing.T) {
	m := beszelmock.New(beszelmock.Email, beszelmock.Password)
	got, err := newClient(t, m, beszelmock.Password).Systems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Systems) != 3 || got.Total != 3 {
		t.Fatalf("systems = %+v; want 3", got)
	}
	want := System{
		ID: "a1b2c3d4e5f6g7h", Name: "pi5", Host: "192.168.20.171", Status: StatusUp,
		CPU: 7.5, Memory: 41.2, Disk: 63, Uptime: 864000, AgentVersion: "0.18.0",
	}
	if got.Systems[0] != want {
		t.Errorf("system = %+v; want %+v", got.Systems[0], want)
	}
	if got.Systems[2].Status != StatusDown {
		t.Errorf("down system = %+v", got.Systems[2])
	}
}

func TestSystemsPages(t *testing.T) {
	m := beszelmock.New(beszelmock.Email, beszelmock.Password)
	var many []map[string]any
	for i := range 7 {
		s := beszelmock.Systems()[0]
		s["id"], s["name"] = fmt.Sprintf("id%013d", i), fmt.Sprintf("host-%d", i)
		many = append(many, s)
	}
	m.SetSystems(many)
	m.SetMaxPerPage(3)
	got, err := newClient(t, m, beszelmock.Password).Systems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Systems) != 7 || got.Systems[6].Name != "host-6" || m.Lists() != 3 {
		t.Errorf("systems = %+v in %d pages; want all 7 over 3 pages", got, m.Lists())
	}
}

func TestSystemsErrors(t *testing.T) {
	tests := []struct {
		name     string
		password string
		body     string
		want     string
	}{
		{name: "wrong password", password: "nope", want: "beszel login: HTTP 400: Failed to authenticate. (wrong email or password?)"},
		{name: "malformed", password: beszelmock.Password, body: `{"page":1,"items":[{`, want: "decode response"},
		{name: "wrong shape", password: beszelmock.Password, body: `{"page":1,"items":{"id":"x"}}`, want: "decode response"},
		{name: "html", password: beszelmock.Password, body: `<html>login</html>`, want: "decode response"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := beszelmock.New(beszelmock.Email, beszelmock.Password)
			if tt.body != "" {
				m.SetBody(tt.body)
			}
			_, err := newClient(t, m, tt.password).Systems(t.Context())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v; want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), tt.password) {
				t.Errorf("error %q holds the password", err)
			}
		})
	}
}

// A server that never answers fails the read when its context ends; the
// error holds neither the password nor the token.
func TestSystemsTimeout(t *testing.T) {
	m := beszelmock.New(beszelmock.Email, beszelmock.Password)
	release := make(chan struct{})
	defer close(release)
	m.Hang(release)
	c := newClient(t, m, beszelmock.Password)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Systems(ctx)
	if err == nil {
		t.Fatal("no error from a server that never answers")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v; want the context's deadline", took)
	}
	if strings.Contains(err.Error(), beszelmock.Password) {
		t.Errorf("error %q holds the password", err)
	}
}

func TestNewClient(t *testing.T) {
	for _, tt := range []struct{ url, email, password string }{
		{"ftp://x", "e", "p"},
		{"http://", "e", "p"},
		{"http://u:p@x", "e", "p"},
		{"http://x?a=b", "e", "p"},
		{"http://x", "", "p"},
		{"http://x", "e", ""},
		{"", "e", "p"},
	} {
		c, err := NewClient(tt.url, tt.email, tt.password, nil)
		if err == nil {
			t.Errorf("NewClient(%q, %q) = nil error", tt.url, tt.email)
			continue
		}
		if c != nil {
			t.Errorf("NewClient(%q) = a client and %v", tt.url, err)
		}
	}
	if _, err := NewClient("http://u:secret-pw@x", "e", "p", nil); err == nil || strings.Contains(err.Error(), "secret-pw") {
		t.Errorf("err = %v; want refused without the URL's password", err)
	}
	c, err := NewClient("http://beszel.lan:8090/api/", "e", "secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.URL(); got != "http://beszel.lan:8090" {
		t.Errorf("URL = %q", got)
	}
}

// page is a listing page of n systems that claims totalPages pages.
func page(n, totalPages int) string {
	items := make([]string, n)
	for i := range items {
		items[i] = fmt.Sprintf(`{"id":"s%08d","name":"n%08d","status":"up"}`, i, i)
	}
	return `{"page":1,"perPage":200,"totalItems":-1,"totalPages":` + strconv.Itoa(totalPages) +
		`,"items":[` + strings.Join(items, ",") + `]}`
}

// A page is cut at the page size the plugin asked for, whatever the server
// sends.
func TestSystemsPageCappedAtPerPage(t *testing.T) {
	m := beszelmock.New(beszelmock.Email, beszelmock.Password)
	m.SetBody(page(2000, 1))
	got, err := newClient(t, m, beszelmock.Password).Systems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Systems) != perPage {
		t.Errorf("systems = %d; want the %d asked for", len(got.Systems), perPage)
	}
}

// A server that never stops paging is read only until the plugin holds the
// most devices the hub takes: the rest are counted, not kept.
func TestSystemsTotalCapped(t *testing.T) {
	m := beszelmock.New(beszelmock.Email, beszelmock.Password)
	var many []map[string]any
	for i := range 700 {
		s := beszelmock.Systems()[0]
		s["id"], s["name"] = fmt.Sprintf("id%013d", i), fmt.Sprintf("host-%03d", i)
		many = append(many, s)
	}
	m.SetSystems(many)
	got, err := newClient(t, m, beszelmock.Password).Systems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Systems) != maxSystems || got.Total != 700 || m.Lists() != 2 {
		t.Errorf("%d systems of %d in %d pages; want %d of 700 in 2", len(got.Systems), got.Total, m.Lists(), maxSystems)
	}
	m.SetBody(page(200, 1_000_000))
	got, err = newClient(t, m, beszelmock.Password).Systems(t.Context())
	if err != nil || len(got.Systems) != maxSystems {
		t.Fatalf("endless pages: %d systems, %v; want %d", len(got.Systems), err, maxSystems)
	}
}

// A redirect is not followed: it would carry the email and password to
// another host.
func TestNoRedirect(t *testing.T) {
	var leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), beszelmock.Password) || r.Header.Get("Authorization") != "" {
			leaked.Add(1)
		}
		leaked.Add(1)
	}))
	t.Cleanup(other.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", other.URL+"/api/collections/users/auth-with-password")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirect.Close)
	c, err := NewClient(redirect.URL, beszelmock.Email, beszelmock.Password, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Systems(t.Context()); err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Errorf("err = %v; want the redirect refused", err)
	}
	if n := leaked.Load(); n != 0 {
		t.Errorf("the redirect target got %d requests; want none", n)
	}
}

// Names are cut to what the hub takes, on a character boundary, and made
// valid UTF-8: a name the hub refuses would stop the plugin.
func TestClip(t *testing.T) {
	long := strings.Repeat("é", 100) // 200 bytes
	if got := clip(long); len(got) > maxField || !strings.HasPrefix(long, got) || len(got) != 128 {
		t.Errorf("clip = %d bytes", len(got))
	}
	if got := clip(" a\xffb "); got != "ab" {
		t.Errorf("clip = %q", got)
	}
}
