// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gvart/hearth/pkg/sdk"
)

// now is the plugin's clock in these tests.
var now = time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)

// token is an API token the fake accepts.
const token = "t_9f2c41d7e0b84a6c" //nolint:gosec // a made-up token for the fake

// fakeDevices is the fake's device list, in the API's wire format, written
// from the official API documentation (https://docs.netalertx.com/API/,
// https://docs.netalertx.com/API_DEVICES/) and the API server's schema
// (server/api_server/openapi/schemas.py, DeviceInfo). It has never been
// compared with a real server.
func fakeDevices() []map[string]any {
	return []map[string]any{
		{
			"devMac": "2C:CF:67:12:34:56", "devName": "pi5", "devLastIP": "192.168.20.171",
			"devVendor": "Raspberry Pi Trading Ltd", "devStatus": "online", "devPresentLastScan": 1,
			"devIsArchived": 0, "devIsNew": 0, "devFavorite": 0, "devType": "Server", "devLastConnection": "2026-11-19 10:00:00",
		},
		{
			"devMac": "3c:2e:f9:00:00:03", "devName": "(unknown)", "devLastIP": "", "devPrimaryIPv4": "192.168.20.70",
			"devVendor": "Apple, Inc.", "devStatus": "offline", "devPresentLastScan": 0, "devIsArchived": 0, "devIsNew": 1,
		},
		{
			"devMac": "aa:bb:cc:00:00:09", "devName": "old-printer", "devLastIP": "192.168.20.9",
			"devVendor": "", "devStatus": "offline", "devPresentLastScan": 0, "devIsArchived": 1, "devIsNew": 1,
		},
		// NetAlertX's root node: not a host.
		{"devMac": "Internet", "devName": "Internet", "devLastIP": "", "devPresentLastScan": 1, "devIsArchived": 0},
	}
}

// fakeNetAlertX is the part of the NetAlertX API the plugin uses: GET
// /devices with "Authorization: Bearer <API_TOKEN>", 403 and {"success":
// false, ...} for a wrong token, {"success": true, "devices": [...]}
// otherwise.
type fakeNetAlertX struct {
	mu       sync.Mutex
	token    string
	devices  []map[string]any
	body     string
	requests int
	auth     []string
}

func newFake() *fakeNetAlertX { return &fakeNetAlertX{token: token, devices: fakeDevices()} }

func (f *fakeNetAlertX) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests++
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	body, devices, tok := f.body, f.devices, f.token
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer "+tok {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "ERROR: Not authorized", "error": "Forbidden"})
		return
	}
	if r.Method != http.MethodGet || r.URL.Path != "/devices" || r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "Not Found"})
		return
	}
	if body != "" {
		_, _ = io.WriteString(w, body)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "devices": devices})
}

func (f *fakeNetAlertX) setBody(body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.body = body
}

// noPace is a pacer that does not wait, for tests that do not check it.
func noPace() *pacer { return &pacer{} }

func serve(t *testing.T, h http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func newTestClient(t *testing.T, f *fakeNetAlertX, tok string) *client {
	t.Helper()
	c, err := newClient(serve(t, f)+"/", tok, sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return now }
	return c
}

func TestRead(t *testing.T) {
	f := newFake()
	hosts, st, err := newTestClient(t, f, token).read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []host{
		{MAC: "2c:cf:67:12:34:56", IP: "192.168.20.171", Name: "pi5", Vendor: "Raspberry Pi Trading Ltd", Seen: now.Unix()},
		// A placeholder name is no name; absent from the last scan, no Seen;
		// no last IP, its primary IPv4.
		{MAC: "3c:2e:f9:00:00:03", IP: "192.168.20.70", Vendor: "Apple, Inc."},
	}
	if len(hosts) != len(want) {
		t.Fatalf("hosts = %+v; want %d (no archived device, no Internet node)", hosts, len(want))
	}
	for i := range want {
		if hosts[i] != want[i] {
			t.Errorf("host %d = %+v, want %+v", i, hosts[i], want[i])
		}
	}
	if st != (stats{Devices: 2, Online: 1, New: 1}) {
		t.Errorf("stats = %+v; want 2 devices, 1 online, 1 new (an archived new device does not count)", st)
	}
	if len(f.auth) != 1 || f.auth[0] != "Bearer "+token {
		t.Errorf("Authorization = %q; want the token as a bearer, in one request", f.auth)
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		token string
		want  string
	}{
		{name: "wrong token", token: "nope-nope", want: "HTTP 403: ERROR: Not authorized (wrong API token?)"},
		{name: "malformed", token: token, body: `{"success":true,"devices":[{`, want: "decode response"},
		{name: "wrong shape", token: token, body: `{"success":true,"devices":{"a":1}}`, want: "decode response"},
		{name: "not success", token: token, body: `{"success":false}`, want: "success is false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake()
			f.setBody(tt.body)
			_, _, err := newTestClient(t, f, tt.token).read(t.Context())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v; want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "nope-nope") {
				t.Errorf("error %q holds the token", err)
			}
		})
	}
}

// A NetAlertX that never answers ends with the caller's context.
func TestTimeout(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	url := serve(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	c, err := newClient(url, token, sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, _, err := c.read(ctx); err == nil {
		t.Fatal("no error from a server that never answers")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v; want the deadline", took)
	}
}

func TestNewClient(t *testing.T) {
	for _, tt := range []struct{ url, token string }{
		{"ftp://x", "t"}, {"http://", "t"}, {"http://u:p@x", "t"}, {"http://x?token=t", "t"}, {"http://x#f", "t"}, {"netalertx.lan", "t"}, {"http://x", ""},
	} {
		if _, err := newClient(tt.url, tt.token, sdk.HTTP, noPace()); err == nil {
			t.Errorf("newClient(%q, %q) = nil error", tt.url, tt.token)
		}
	}
	c, err := newClient(" http://netalertx.lan:20212/ ", "t", sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	if got := c.base.String(); got != "http://netalertx.lan:20212" {
		t.Errorf("base = %q", got)
	}
}

// A device list longer than the cap is refused with an error, instead of
// growing the hub without bound; exactly the cap is fine.
func TestReadCapped(t *testing.T) {
	f := newFake()
	f.setBody(`{"success":true,"devices":[` + strings.TrimSuffix(strings.Repeat(`{},`, maxDevices+1), ",") + `]}`)
	if hosts, _, err := newTestClient(t, f, token).read(t.Context()); err == nil || !strings.Contains(err.Error(), "more than 4096 devices") {
		t.Fatalf("err = %v (%d hosts); want the cap", err, len(hosts))
	}
	var b strings.Builder
	b.WriteString(`{"success":true,"devices":[`)
	for i := range maxDevices {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"devMac":"02:00:00:00:%02x:%02x","devLastIP":"10.%d.%d.1"}`, i/256, i%256, i/256, i%256)
	}
	b.WriteString(`]}`)
	f.setBody(b.String())
	nx := newPlugin(sdk.HTTP)
	if err := nx.configure(t.Context(), sdk.Instance{
		ID: "lan", Settings: json.RawMessage(`{"url":"` + serve(t, f) + `"}`), Secrets: map[string]string{"token": token},
	}); err != nil {
		t.Fatal(err)
	}
	// The most devices it reads all fit one hosts answer to the hub.
	hosts, err := nx.hosts(t.Context(), "lan")
	if err != nil || len(hosts) != maxDevices {
		t.Fatalf("hosts = %d, %v; want %d", len(hosts), err, maxDevices)
	}
}

// An answer to the network import larger than the hub takes fails with an
// error that says so, instead of one the hub refuses.
func TestHostsAnswerCapped(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"success":true,"devices":[`)
	for i := range 2500 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"devMac":"02:00:00:00:%02x:%02x","devLastIP":"10.%d.%d.1","devName":"a-rather-long-host-name-%04d","devVendor":"Some Vendor Corporation Ltd","devPresentLastScan":1}`,
			i/256, i%256, i/256, i%256, i)
	}
	b.WriteString(`]}`)
	f := newFake()
	f.setBody(b.String())
	nx := newPlugin(sdk.HTTP)
	if err := nx.configure(t.Context(), sdk.Instance{
		ID: "lan", Settings: json.RawMessage(`{"url":"` + serve(t, f) + `"}`), Secrets: map[string]string{"token": token},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nx.hosts(t.Context(), "lan"); err == nil || !strings.Contains(err.Error(), "more than one answer to the hub holds") {
		t.Errorf("hosts = %v; want the answer refused", err)
	}
}

// A redirect is not followed: it would carry the token to another host.
func TestRedirectRefused(t *testing.T) {
	var reached atomic.Int32
	other := serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	redirect := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", other+"/devices")
		w.WriteHeader(http.StatusPermanentRedirect)
	}))
	c, err := newClient(redirect, token, sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.read(t.Context()); err == nil || !strings.Contains(err.Error(), "HTTP 308") {
		t.Errorf("err = %v; want the redirect refused", err)
	}
	if n := reached.Load(); n != 0 {
		t.Errorf("the redirect target got %d requests; want none", n)
	}
}

// A huge error message from the server is clipped before it reaches the
// error, the log and the audit entry.
func TestErrorMessageClipped(t *testing.T) {
	url := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		// Multi-byte, so the cut lands inside a character; under the 1 MiB an http call takes.
		_, _ = io.WriteString(w, `{"success":false,"message":"`+strings.Repeat("é", 1<<18)+`"}`)
	}))
	c, err := newClient(url, token, sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.read(t.Context())
	if err == nil || len(err.Error()) > 512 || !utf8.ValidString(err.Error()) || !strings.Contains(err.Error(), "HTTP 500: éé") {
		t.Errorf("err = %.80v; want a short valid UTF-8 one naming the status and message", err)
	}
}

// The device of an instance: its counts once read, offline with why when it
// cannot be read, and a status command that reads it again.
func TestDeviceAndStatus(t *testing.T) {
	f := newFake()
	nx := newPlugin(sdk.HTTP)
	url := serve(t, f)
	if err := nx.configure(t.Context(), sdk.Instance{
		ID: "lan", Settings: json.RawMessage(`{"url":"` + url + `"}`), Secrets: map[string]string{"token": token},
	}); err != nil {
		t.Fatal(err)
	}
	devs, err := nx.discover(t.Context())
	if err != nil || len(devs) != 1 {
		t.Fatalf("discover = %+v, %v", devs, err)
	}
	d := devs[0]
	state := map[string]any{}
	for _, e := range d.Entities {
		state[e.ID] = e.State
	}
	if d.ID != "lan" || d.Instance != "lan" || !strings.HasPrefix(d.Name, "NetAlertX 127.0.0.1:") || d.Links["ip"] != "127.0.0.1" {
		t.Errorf("device = %+v", d)
	}
	if state["status"] != "online" || state["devices"] != 2 || state["online"] != 1 || state["offline"] != 1 || state["new"] != 1 || state["error"] != nil {
		t.Errorf("entities = %v", state)
	}
	res, err := nx.handle(t.Context(), sdk.Command{Name: "status", Instance: "lan"})
	if err != nil || res.Output != "2 devices, 1 online, 1 new" {
		t.Errorf("status = %+v, %v", res, err)
	}
	if _, err := nx.handle(t.Context(), sdk.Command{Name: "scan", Instance: "lan"}); err == nil {
		t.Error("an unknown command ran")
	}

	// A wrong token: the device is offline and says why, without the token.
	f.mu.Lock()
	f.token = "rotated-token"
	f.mu.Unlock()
	devs, _ = nx.discover(t.Context())
	for _, e := range devs[0].Entities {
		state[e.ID] = e.State
	}
	if state["status"] != "offline" || state["devices"] != nil || !strings.Contains(fmt.Sprint(state["error"]), "403") {
		t.Errorf("entities = %v; want offline with the 403", state)
	}

	// Settings that are wrong: configure says why, the device too.
	if err := nx.configure(t.Context(), sdk.Instance{ID: "bad", Settings: json.RawMessage(`{"url":"netalertx.lan"}`)}); err == nil {
		t.Error("configure took a URL without a scheme")
	}
	if _, err := nx.hosts(t.Context(), "bad"); err == nil {
		t.Error("hosts of a misconfigured instance answered")
	}
	if _, err := nx.find("", ""); err == nil {
		t.Error("find guessed an instance among several")
	}
}

// The plugin's http calls stay under the hub's 10 host calls a second,
// across instances, or the hub would stop it.
func TestPacedUnderHostCallBudget(t *testing.T) {
	var (
		mu sync.Mutex
		at []time.Time
	)
	f := newFake()
	url := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		at = append(at, time.Now())
		mu.Unlock()
		f.ServeHTTP(w, r)
	}))
	nx := newPlugin(sdk.HTTP)
	for _, id := range []string{"a", "b", "c"} {
		if err := nx.configure(t.Context(), sdk.Instance{
			ID: id, Settings: json.RawMessage(`{"url":"` + url + `"}`), Secrets: map[string]string{"token": token},
		}); err != nil {
			t.Fatal(err)
		}
	}
	for range 4 {
		if _, err := nx.discover(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for i := 10; i < len(at); i++ {
		if d := at[i].Sub(at[i-10]); d < time.Second {
			t.Fatalf("11 calls within %v; want at most 10 a second", d)
		}
	}
}
