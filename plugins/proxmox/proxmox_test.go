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
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
	"github.com/gvart/hearth/plugins/proxmox/pvemock"
)

func noPace() *pacer { return &pacer{} }

// via makes requests with hc, as the hub's http host function would: no
// redirect followed, at most maxAnswer read. The hub, not the plugin,
// checks the certificate; a test server's client trusts its own.
func via(hc *http.Client) doer {
	return func(ctx context.Context, r sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, bytes.NewReader(r.Body))
		if err != nil {
			return sdk.HTTPResponse{}, err
		}
		for k, v := range r.Header {
			req.Header.Set(k, v)
		}
		c := *hc
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := c.Do(req)
		if err != nil {
			return sdk.HTTPResponse{}, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
		if err != nil {
			return sdk.HTTPResponse{}, err
		}
		if len(body) > maxAnswer {
			return sdk.HTTPResponse{}, errors.New("http: response larger than 1048576 bytes")
		}
		return sdk.HTTPResponse{Status: resp.StatusCode, Body: body}, nil
	}
}

// mockServer serves a fake Proxmox VE over https.
func mockServer(t *testing.T) (*httptest.Server, *pvemock.Server) {
	t.Helper()
	mock := pvemock.New(pvemock.Token)
	srv := httptest.NewTLSServer(mock)
	t.Cleanup(srv.Close)
	return srv, mock
}

// serving is a plugin of instances, each the server at its URL.
func serving(t *testing.T, do doer, urls map[string]string) *proxmox {
	t.Helper()
	x := newPlugin(do)
	x.pace = noPace()
	for id, u := range urls {
		b, _ := json.Marshal(map[string]string{"url": u})
		if err := x.configure(t.Context(), sdk.Instance{ID: id, Settings: b, Secrets: map[string]string{"token": pvemock.Token}}); err != nil {
			t.Fatal(err)
		}
	}
	return x
}

// oneServer is a plugin of one instance, rack, reading a fake server.
func oneServer(t *testing.T) (*proxmox, *pvemock.Server) {
	t.Helper()
	srv, mock := mockServer(t)
	return serving(t, via(srv.Client()), map[string]string{"rack": srv.URL}), mock
}

func run(t *testing.T, x *proxmox, name string, args any) (sdk.Result, error) {
	t.Helper()
	var raw json.RawMessage
	if args != nil {
		raw, _ = json.Marshal(args)
	}
	return x.handle(t.Context(), sdk.Command{Name: name, Instance: "rack", Args: raw})
}

func rowsOf(t *testing.T, res sdk.Result) []map[string]any {
	t.Helper()
	b, _ := json.Marshal(res.Data)
	var d struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d.Rows
}

func TestReadsNodesGuestsAndStorage(t *testing.T) {
	x, _ := oneServer(t)
	devs, err := x.discover(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range devs {
		names = append(names, d.ID+"="+d.Name)
	}
	if strings.Join(names, ",") != "rack.pve1=pve1,rack.pve2=pve2,rack.pve3=pve3" {
		t.Fatalf("devices = %v", names)
	}
	ent := map[string]any{}
	for _, e := range devs[0].Entities {
		ent[e.ID] = e.State
	}
	if ent["status"] != "online" || ent["cpu"] != 12.0 || ent["memory"] != 28.1 || ent["disk"] != 40.0 ||
		ent["uptime"] != "7d 0h" || ent["guests"] != 3 || ent["running"] != 2 || ent["error"] != nil {
		t.Errorf("pve1 = %v", ent)
	}
	if devs[0].Links["hostname"] != "pve1" || devs[0].Instance != "rack" {
		t.Errorf("pve1 links %v, instance %q", devs[0].Links, devs[0].Instance)
	}
	if st := devs[2].Entities[0].State; st != "offline" {
		t.Errorf("pve3 status = %v", st)
	}

	res, err := run(t, x, "guests", nil)
	if err != nil {
		t.Fatal(err)
	}
	var guests []string
	for _, r := range rowsOf(t, res) {
		guests = append(guests, fmt.Sprintf("%v:%v:%v:%v:%v", r["vmid"], r["kind"], r["name"], r["node"], r["status"]))
	}
	// The template (9000) is left out: it cannot run.
	want := "100:qemu:home-assistant:pve1:running,101:qemu:backup-vm:pve1:stopped,102:qemu:k3s-worker:pve2:running," +
		"200:lxc:pihole:pve1:running,201:lxc:nginx:pve2:stopped,202:lxc:gitea:pve3:unknown"
	if strings.Join(guests, ",") != want {
		t.Errorf("guests = %v", guests)
	}
	res, _ = run(t, x, "storage", nil)
	if got := rowsOf(t, res); len(got) != 5 || got[0]["name"] != "local" || got[2]["shared"] != true || got[2]["usage"] != 24.0 {
		t.Errorf("storage = %v", got)
	}
	// A node's panel: its card, and only its guests.
	res, err = x.handle(t.Context(), sdk.Command{Name: "node", Instance: "rack", Device: "rack.pve2"})
	if err != nil || !strings.Contains(fmt.Sprint(res.Data), "2, 1 running") {
		t.Errorf("node = %+v, %v", res, err)
	}
	res, _ = x.handle(t.Context(), sdk.Command{Name: "guests", Instance: "rack", Device: "rack.pve2"})
	if got := rowsOf(t, res); len(got) != 2 {
		t.Errorf("guests of pve2 = %v", got)
	}
	res, _ = x.handle(t.Context(), sdk.Command{Name: "guests", Instance: "rack", Device: "rack.gone"})
	if got := rowsOf(t, res); len(got) != 0 {
		t.Errorf("guests of no node = %v", got)
	}
	res, err = run(t, x, "status", nil)
	if err != nil || res.Output != "rack: 2 of 3 nodes online, 3 of 6 guests running" {
		t.Errorf("status = %q, %v", res.Output, err)
	}
}

func TestSettings(t *testing.T) {
	for _, tt := range []struct{ url, token, want string }{
		{"http://pve.lan:8006", pvemock.Token, "in the clear"},
		{"https://pve.lan", pvemock.Token, "needs its port"},
		{"ftp://pve.lan:8006", pvemock.Token, "https://host:port"},
		{"https://user:pw@pve.lan:8006", pvemock.Token, "only https://host:port"},
		{"https://pve.lan:8006/x", pvemock.Token, "only https://host:port"},
		{"https://pve.lan:8006?a=b", pvemock.Token, "only https://host:port"},
		{"https://pve.lan:99999", pvemock.Token, "port"},
		{"https://pve.lan:8006", "", "user@realm!tokenid=secret"},
		{"https://pve.lan:8006", "root@pam", "user@realm!tokenid=secret"},
		{"https://pve.lan:8006", "root!x=y", "user@realm!tokenid=secret"},
		{"https://pve.lan:8006", "root@pam!=y", "user@realm!tokenid=secret"},
		{"https://pve.lan:8006", "root@pam!x=a b", "user@realm!tokenid=secret"},
	} {
		_, err := newClient(tt.url, tt.token, nil, noPace())
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s %q: err = %v, want %q", tt.url, tt.token, err, tt.want)
		}
		if err != nil && tt.token != "" && strings.Contains(err.Error(), tt.token) {
			t.Errorf("%s: the error shows the token", tt.url)
		}
	}
	for _, tt := range []struct{ url, token, base string }{
		{"https://pve.lan:8006", pvemock.Token, "https://pve.lan:8006/api2/json"},
		{" https://10.0.0.5:8006/ ", "PVEAPIToken=" + pvemock.Token, "https://10.0.0.5:8006/api2/json"},
		{"https://[fd00::5]:8006/api2/json", pvemock.Token, "https://[fd00::5]:8006/api2/json"},
	} {
		c, err := newClient(tt.url, tt.token, nil, noPace())
		if err != nil || c.base != tt.base || c.token != pvemock.Token {
			t.Errorf("%s: %+v, %v", tt.url, c, err)
		}
	}
	// A plugin of a bad setting says why, on its status and as an error.
	x := newPlugin(nil)
	b, _ := json.Marshal(map[string]string{"url": "http://pve.lan:8006"})
	if err := x.configure(t.Context(), sdk.Instance{ID: "rack", Settings: b, Secrets: map[string]string{"token": pvemock.Token}}); err == nil {
		t.Error("http:// configured")
	}
	if _, err := run(t, x, "status", nil); err == nil || !strings.Contains(err.Error(), "in the clear") {
		t.Errorf("status of http:// = %v", err)
	}
}

// http:// is refused before anything is sent: the token never crosses the
// network in the clear.
func TestPlainHTTPSendsNothing(t *testing.T) {
	sent := 0
	x := serving(t, func(context.Context, sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		sent++
		return sdk.HTTPResponse{Status: 200}, nil
	}, nil)
	b, _ := json.Marshal(map[string]string{"url": "http://pve.lan:8006"})
	_ = x.configure(t.Context(), sdk.Instance{ID: "rack", Settings: b, Secrets: map[string]string{"token": pvemock.Token}})
	_, _ = x.discover(t.Context())
	_, _ = run(t, x, "start", map[string]any{"vmid": 101})
	if sent != 0 {
		t.Errorf("%d requests sent to an http:// server", sent)
	}
}

func TestBadTokenAndDenied(t *testing.T) {
	srv, _ := mockServer(t)
	x := newPlugin(via(srv.Client()))
	x.pace = noPace()
	b, _ := json.Marshal(map[string]string{"url": srv.URL})
	const bad = "hearth@pve!hub=00000000-dead-beef-0000-000000000000"
	if err := x.configure(t.Context(), sdk.Instance{ID: "rack", Settings: b, Secrets: map[string]string{"token": bad}}); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, x, "status", nil)
	if err == nil || err.Error() != "the server refused the API token" {
		t.Errorf("bad token: %v", err)
	}
	res, _ := run(t, x, "status", nil)
	if strings.Contains(fmt.Sprint(res), "dead-beef") {
		t.Errorf("status shows the token: %+v", res)
	}

	x, mock := oneServer(t)
	mock.FailWith(http.StatusForbidden, "Permission check failed (/vms, VM.Audit)")
	if _, err := run(t, x, "status", nil); err == nil || !strings.Contains(err.Error(), "lacks a privilege for this: Permission check failed (/vms, VM.Audit)") {
		t.Errorf("denied: %v", err)
	}
	mock.FailWith(statusNodeUnreachable, "no route")
	if _, err := run(t, x, "status", nil); err == nil || err.Error() != "the node is unreachable" {
		t.Errorf("node down: %v", err)
	}
}

func TestErrorsNeverCarryTheToken(t *testing.T) {
	_, secret, _ := strings.Cut(pvemock.Token, "=")
	for _, message := range []string{"bad token " + pvemock.Token, "bad secret " + secret, "header PVEAPIToken=" + pvemock.Token} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": message})
		}))
		x := serving(t, via(srv.Client()), map[string]string{"rack": srv.URL})
		_, err := run(t, x, "status", nil)
		srv.Close()
		if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "[token]") {
			t.Errorf("error = %v", err)
		}
	}
	// Nor a transport error that quotes it.
	x := serving(t, func(context.Context, sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		return sdk.HTTPResponse{}, errors.New("dial: " + pvemock.Token)
	}, map[string]string{"rack": "https://pve.lan:8006"})
	if _, err := run(t, x, "status", nil); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("transport error = %v", err)
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	hits := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	x := serving(t, via(srv.Client()), map[string]string{"rack": srv.URL})
	if _, err := run(t, x, "status", nil); err == nil || !strings.Contains(err.Error(), "a redirect") || hits != 1 {
		t.Errorf("redirect: %v, %d hits", err, hits)
	}
}

// serveBody is a plugin of one instance whose server answers body to
// every read.
func serveBody(t *testing.T, body []byte) *proxmox {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return serving(t, via(srv.Client()), map[string]string{"rack": srv.URL})
}

func resourcesBody(n int) []byte {
	var b bytes.Buffer
	b.WriteString(`{"data":[`)
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{}`)
	}
	b.WriteString(`]}`)
	return b.Bytes()
}

func TestResourcesCapsTheEntries(t *testing.T) {
	if got, err := decodeResources(resourcesBody(maxResources)); err != nil || len(got) != maxResources {
		t.Errorf("at the cap: %d entries, %v", len(got), err)
	}
	if got, err := decodeResources(resourcesBody(maxResources + 1)); err == nil {
		t.Errorf("over the cap: %d entries and no error", len(got))
	}
}

func TestResourcesOfAHostileBodyStaySmall(t *testing.T) {
	body := resourcesBody((maxAnswer - 32) / 3)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := decodeResources(body)
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Error("a body of hundreds of thousands of entries was accepted")
	}
	const limit = 32 << 20
	if got := after.TotalAlloc - before.TotalAlloc; got > limit {
		t.Errorf("reading it allocated %d MiB, want at most %d MiB", got>>20, limit>>20)
	}
}

func TestMalformedAnswers(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want int
		ok   bool
	}{
		"fields before and after": {`{"message":"x","data":[{"type":"node","node":"a"}],"success":1}`, 1, true},
		"no entries":              {`{"data":[]}`, 0, true},
		"null data":               {`{"data":null}`, 0, true},
		"no data":                 {`{"success":1}`, 0, false},
		"trailing garbage":        {`{"data":[]} x`, 0, false},
		"data is not a list":      {`{"data":{"a":1}}`, 0, false},
		"cut short":               {`{"data":[{"type":"node"}`, 0, false},
		"not JSON":                {`<html>`, 0, false},
		"entry not an object":     {`{"data":[1]}`, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			x := serveBody(t, []byte(tc.body))
			_, err := run(t, x, "status", nil)
			devs := x.devices()
			if (err == nil) != tc.ok || len(devs) != tc.want {
				t.Errorf("status = %v, %d devices", err, len(devs))
			}
		})
	}
}

func TestOddFieldsDropped(t *testing.T) {
	long := strings.Repeat("x", maxFieldLength+1)
	body := `{"data":[
		{"type":"node","node":"a","cpu":"NaN","maxmem":"1e999","mem":"odd","uptime":true},
		{"type":"node","node":"` + long + `"},
		{"type":"qemu","vmid":100,"name":"` + long + `","node":"a"},
		{"type":"qemu","vmid":-1,"name":"neg","node":"a"},
		{"type":"qemu","vmid":1.5,"name":"frac","node":"a"},
		{"type":"lxc","vmid":"200","name":"ok","node":"a","status":"running"},
		{"type":"storage","storage":"s","node":"a","content":"` + long + `"},
		{"type":"pool","pool":"p"}
	]}`
	x := serveBody(t, []byte(body))
	if _, err := run(t, x, "status", nil); err != nil {
		t.Fatal(err)
	}
	in, _ := x.find("rack")
	r := in.last
	if len(r.nodes) != 1 || r.nodes[0].CPU != 0 || r.nodes[0].MaxMem != 0 || r.nodes[0].Uptime != 1 {
		t.Errorf("nodes = %+v", r.nodes)
	}
	if len(r.guests) != 1 || r.guests[0].VMID != 200 || len(r.storage) != 0 {
		t.Errorf("guests = %+v, storage = %+v", r.guests, r.storage)
	}
	// Every number serves as JSON.
	if _, err := json.Marshal(x.devices()); err != nil {
		t.Error(err)
	}
}

func TestLenientNumbers(t *testing.T) {
	for in, want := range map[string]num{
		`1`: 1, `0`: 0, `"1"`: 1, `""`: 0, `true`: 1, `false`: 0, `null`: 0, `0.25`: 0.25, `"105"`: 105, `"odd"`: 0,
		`"NaN"`: 0, `"Inf"`: 0, `"-Inf"`: 0, `"Infinity"`: 0, `"1e999"`: 0,
	} {
		var n num
		if err := json.Unmarshal([]byte(in), &n); err != nil || n != want {
			t.Errorf("%s = %v, %v; want %v", in, n, err, want)
		}
	}
}

func TestOversizeAndTimeout(t *testing.T) {
	x := serveBody(t, append(resourcesBody(0), bytes.Repeat([]byte(" "), maxAnswer)...))
	if _, err := run(t, x, "status", nil); err == nil || !strings.Contains(err.Error(), "larger than the 8 MiB") {
		t.Errorf("oversize: %v", err)
	}
	srv, mock := mockServer(t)
	mock.SetDelay(time.Minute)
	x = serving(t, via(srv.Client()), map[string]string{"rack": srv.URL})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := x.handle(ctx, sdk.Command{Name: "status", Instance: "rack"}); err == nil || err.Error() != "no answer in time" {
		t.Errorf("timeout: %v", err)
	}
	mock.SetDelay(0)
}

func TestGuestActions(t *testing.T) {
	x, mock := oneServer(t)
	if _, err := run(t, x, "guests", nil); err != nil {
		t.Fatal(err)
	}
	res, err := run(t, x, "start", map[string]any{"vmid": 101, "kind": "qemu", "name": "backup-vm"})
	if err != nil || mock.GuestStatus(101) != "running" || res.Data.(map[string]any)["node"] != "pve1" ||
		!strings.HasPrefix(fmt.Sprint(res.Data.(map[string]any)["task"]), "UPID:pve1:") ||
		res.Output != "Proxmox accepted the start of rack/qemu/101 (backup-vm on pve1)" {
		t.Errorf("start = %+v, %v", res, err)
	}
	if _, err := run(t, x, "stop", map[string]any{"vmid": 200, "kind": "lxc", "name": "pihole"}); err != nil || mock.GuestStatus(200) != "stopped" {
		t.Errorf("stop = %v, %s", err, mock.GuestStatus(200))
	}
	if _, err := run(t, x, "reboot", map[string]any{"vmid": 100, "kind": "qemu", "name": "home-assistant"}); err != nil || mock.GuestStatus(100) != "running" {
		t.Errorf("reboot = %v", err)
	}
	// Without the row: the guest the last read saw.
	if _, err := run(t, x, "start", map[string]any{"vmid": 200}); err != nil || mock.GuestStatus(200) != "running" {
		t.Errorf("start by vmid alone = %v", err)
	}
	want := []string{
		"/api2/json/nodes/pve1/qemu/101/status/start", "/api2/json/nodes/pve1/lxc/200/status/stop",
		"/api2/json/nodes/pve1/qemu/100/status/reboot", "/api2/json/nodes/pve1/lxc/200/status/start",
	}
	if got := mock.Posts(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("posts = %v", got)
	}
	// Every action read the guest first: a GET right before each POST.
	reqs := mock.Requests()
	for i, r := range reqs {
		if r.Method == http.MethodPost && (i == 0 || reqs[i-1].Method != http.MethodGet) {
			t.Errorf("POST %s not after a fresh read", r.Path)
		}
	}
	// The server's own refusal is reported.
	if _, err := run(t, x, "stop", map[string]any{"vmid": 101, "kind": "qemu", "name": "backup-vm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, x, "stop", map[string]any{"vmid": 101, "kind": "qemu", "name": "backup-vm"}); err == nil || !strings.Contains(err.Error(), "qemu 101 not running") {
		t.Errorf("stop of a stopped guest = %v", err)
	}
}

func TestActionRefusedByAFreshRead(t *testing.T) {
	for name, change := range map[string]func(*pvemock.Server){
		"destroyed":                  func(m *pvemock.Server) { m.RemoveGuest(100) },
		"replaced by another guest":  func(m *pvemock.Server) { m.ReplaceGuest(100, "qemu", "intruder", "pve1") },
		"replaced by a container":    func(m *pvemock.Server) { m.ReplaceGuest(100, "lxc", "home-assistant", "pve1") },
		"server down":                func(m *pvemock.Server) { m.FailWith(http.StatusInternalServerError, "down") },
		"server refuses the token":   func(m *pvemock.Server) { m.FailWith(http.StatusUnauthorized, "no") },
		"server lacks the privilege": func(m *pvemock.Server) { m.FailWith(http.StatusForbidden, "no") },
	} {
		t.Run(name, func(t *testing.T) {
			x, mock := oneServer(t)
			if _, err := run(t, x, "guests", nil); err != nil {
				t.Fatal(err)
			}
			change(mock)
			_, err := run(t, x, "stop", map[string]any{"vmid": 100, "kind": "qemu", "name": "home-assistant"})
			if err == nil {
				t.Fatal("the action was sent")
			}
			if len(mock.Posts()) != 0 {
				t.Errorf("posts = %v", mock.Posts())
			}
		})
	}
	// The row's kind and name hold, whatever the last read: an action held
	// for approval while the plugin read the replacement is refused too.
	x, mock := oneServer(t)
	mock.ReplaceGuest(100, "qemu", "intruder", "pve1")
	if _, err := run(t, x, "guests", nil); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, x, "stop", map[string]any{"vmid": 100, "kind": "qemu", "name": "home-assistant"})
	if err == nil || !strings.Contains(err.Error(), `VMID 100 is now qemu "intruder"`) || len(mock.Posts()) != 0 {
		t.Errorf("stop of a replaced guest = %v, posts %v", err, mock.Posts())
	}
}

func TestActionFollowsAMigration(t *testing.T) {
	x, mock := oneServer(t)
	if _, err := run(t, x, "guests", nil); err != nil {
		t.Fatal(err)
	}
	mock.ReplaceGuest(100, "qemu", "home-assistant", "pve2")
	res, err := run(t, x, "stop", map[string]any{"vmid": 100, "kind": "qemu", "name": "home-assistant"})
	if err != nil {
		t.Fatal(err)
	}
	if d := res.Data.(map[string]any); d["node"] != "pve2" || d["moved_from"] != "pve1" {
		t.Errorf("data = %v", d)
	}
	if got := mock.Posts(); len(got) != 1 || got[0] != "/api2/json/nodes/pve2/qemu/100/status/stop" {
		t.Errorf("posts = %v", got)
	}
}

func TestUptimeText(t *testing.T) {
	for secs, want := range map[int64]string{-5: "0s", 0: "0s", 59: "59s", 61: "1m 1s", 3660: "1h 1m", 90000: "1d 1h", 604800: "7d 0h"} {
		if got := uptimeText(secs); got != want {
			t.Errorf("uptimeText(%d) = %q, want %q", secs, got, want)
		}
	}
}

func TestActionArgs(t *testing.T) {
	x, mock := oneServer(t)
	for _, args := range []any{
		nil,
		map[string]any{},
		map[string]any{"vmid": 0},
		map[string]any{"vmid": "100"},
		map[string]any{"vmid": 100, "kind": "pod"},
		map[string]any{"vmid": 999},
		map[string]any{"vmid": 999, "kind": "qemu", "name": "x"},
	} {
		if _, err := run(t, x, "start", args); err == nil {
			t.Errorf("start %v: no error", args)
		}
	}
	if len(mock.Posts()) != 0 {
		t.Errorf("posts = %v", mock.Posts())
	}
	if _, err := run(t, x, "shutdown", map[string]any{"vmid": 100}); err == nil {
		t.Error("an unknown command ran")
	}
}

// An action whose POST gets no answer cannot tell whether it ran.
func TestActionWithNoAnswerIsUnknown(t *testing.T) {
	srv, mock := mockServer(t)
	do := via(srv.Client())
	x := serving(t, func(ctx context.Context, r sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if r.Method == "POST" {
			_, _ = do(ctx, r)
			return sdk.HTTPResponse{}, errors.New("read: connection reset")
		}
		return do(ctx, r)
	}, map[string]string{"rack": srv.URL})
	res, err := run(t, x, "start", map[string]any{"vmid": 101, "kind": "qemu", "name": "backup-vm"})
	if err == nil || res.Outcome != sdk.OutcomeUnknown {
		t.Errorf("start = %+v, %v", res, err)
	}
	if mock.GuestStatus(101) != "running" {
		t.Error("the mock never saw it")
	}
}

func TestUnavailableServerKeepsItsNodesOffline(t *testing.T) {
	x, mock := oneServer(t)
	if _, err := x.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	mock.FailWith(http.StatusInternalServerError, "pveproxy is restarting")
	devs, err := x.discover(t.Context())
	if err != nil || len(devs) != 3 {
		t.Fatalf("devices = %+v, %v", devs, err)
	}
	ent := map[string]any{}
	for _, e := range devs[0].Entities {
		ent[e.ID] = e.State
	}
	if ent["status"] != "offline" || ent["cpu"] != nil || !strings.Contains(fmt.Sprint(ent["error"]), "pveproxy is restarting") {
		t.Errorf("pve1 = %v", ent)
	}
	// Its guests are not shown: what was read before may no longer be true.
	if _, err := run(t, x, "guests", nil); err == nil {
		t.Error("guests of an unavailable server")
	}
	res, _ := run(t, x, "status", nil)
	if d := res.Data.(map[string]any); d["state"] != "unavailable" || !strings.Contains(fmt.Sprint(d["stats"]), "pveproxy is restarting") {
		t.Errorf("status = %v", d)
	}
}

// Servers that do not answer hold up a discover only so long: those read
// first that answered last time, and none is started after startBy.
func TestDiscoverBudget(t *testing.T) {
	stall, stalled := mockServer(t)
	stalled.SetDelay(time.Minute)
	ok, _ := mockServer(t)
	clients := map[string]*http.Client{stall.URL: stall.Client(), ok.URL: ok.Client()}
	do := func(ctx context.Context, r sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		for u, c := range clients {
			if strings.HasPrefix(r.URL, u) {
				cctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond) // the hub's timeout, shortened
				defer cancel()
				return via(c)(cctx, r)
			}
		}
		return sdk.HTTPResponse{}, errors.New("no such host")
	}
	x := serving(t, do, map[string]string{"a1": stall.URL, "a2": stall.URL, "a3": stall.URL, "b": ok.URL})
	x.startBy = 300 * time.Millisecond
	start := time.Now()
	if _, err := x.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("the first discover took %v", d)
	}
	// Known to stall now: the server that answers goes first and is read.
	start = time.Now()
	devs, _ := x.discover(t.Context())
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("the second discover took %v", d)
	}
	n := 0
	for _, d := range devs {
		if d.Instance == "b" && d.Entities[len(d.Entities)-1].State == nil {
			n++
		}
	}
	if n != 3 {
		t.Errorf("the answering server's nodes read = %d, want 3: %+v", n, devs)
	}
}

func TestDeviceIDs(t *testing.T) {
	if got := deviceID("rack", "pve1"); got != "rack.pve1" {
		t.Errorf("deviceID = %q", got)
	}
	long := deviceID(strings.Repeat("a", 60), "pve1")
	if !idRE.MatchString(long) || !strings.HasPrefix(long, "pve-") || long == deviceID(strings.Repeat("a", 60), "pve2") {
		t.Errorf("long deviceID = %q", long)
	}
	if got := deviceID("rack", "a/b"); !idRE.MatchString(got) {
		t.Errorf("deviceID of an odd node = %q", got)
	}
}

func TestViewAnswerCap(t *testing.T) {
	var b bytes.Buffer
	b.WriteString(`{"data":[`)
	const n = 4000
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"type":"qemu","vmid":%d,"name":"%s","node":"pve1","status":"running"}`, 100+i, strings.Repeat("g", 60))
	}
	b.WriteString(`]}`)
	x := serveBody(t, b.Bytes())
	res, err := run(t, x, "guests", nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(res.Data)
	d := res.Data.(map[string]any)
	if len(data) > maxAnswerData || d["total"] != n || d["not_shown"].(int) == 0 {
		t.Errorf("guests: %d bytes, total %v, not shown %v", len(data), d["total"], d["not_shown"])
	}
}
