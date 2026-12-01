// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
	"github.com/gvart/hearth/plugins/talos/talosmock"
)

// lab is a fake Talos API and the certificates of its cluster: a client
// certificate as an os:reader talosconfig holds it.
type lab struct {
	pki      *talosmock.PKI
	api      *talosmock.Server
	crt, key []byte
}

func newLab(t *testing.T) *lab {
	t.Helper()
	pki, err := talosmock.NewPKI()
	if err != nil {
		t.Fatal(err)
	}
	api, err := talosmock.New(talosmock.Options{PKI: pki, Fail: func(s string) { t.Error(s) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	crt, key, err := pki.Client(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return &lab{pki: pki, api: api, crt: crt, key: key}
}

// dialer dials as the hub does for tls.dial: the CA the plugin names checks
// the server, and the client certificate is the pair the instance's
// secrets name, here crt and key. dials counts the dials.
func dialer(crt, key []byte, dials *int) dialFunc {
	return func(ctx context.Context, addr string, cfg sdk.TLSConfig) (net.Conn, error) {
		if dials != nil {
			*dials++
		}
		if cfg.ClientCert != fieldCrt || cfg.ClientKey != fieldKey || cfg.Instance == "" {
			return nil, errors.New("the dial names no client certificate")
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(cfg.CA)) {
			return nil, errors.New("no CA")
		}
		pair, err := tls.X509KeyPair(crt, key)
		if err != nil {
			return nil, err
		}
		host, _, _ := net.SplitHostPort(addr)
		tc := &tls.Config{RootCAs: pool, ServerName: host, NextProtos: cfg.ALPN, Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
		return (&tls.Dialer{Config: tc}).DialContext(ctx, "tcp", addr)
	}
}

// configure adds instance id with the settings set, the crt and key
// secrets set.
func configure(t *testing.T, x *talos, id string, set map[string]any) error {
	t.Helper()
	b, _ := json.Marshal(set)
	return x.configure(t.Context(), sdk.Instance{ID: id, Settings: b, Secrets: map[string]string{fieldCrt: "crt-secret", fieldKey: "key-secret"}})
}

func (l *lab) plugin(t *testing.T, nodes ...string) *talos {
	t.Helper()
	x := newPlugin(dialer(l.crt, l.key, nil))
	n := []any{}
	for _, s := range nodes {
		n = append(n, s)
	}
	if err := configure(t, x, "lab", map[string]any{"endpoint": l.api.Endpoint(), "ca": talosmock.Base64(l.pki.CAPEM), "nodes": n}); err != nil {
		t.Fatal(err)
	}
	return x
}

func entity(d sdk.Device, id string) any {
	for _, e := range d.Entities {
		if e.ID == id {
			return e.State
		}
	}
	return "missing"
}

// A discover reads every node through the endpoint, as apid proxies it,
// with only read methods, and reports a node apid cannot reach offline
// without failing the others.
func TestDiscover(t *testing.T) {
	l := newLab(t)
	l.api.SetDown("10.0.0.3", true)
	x := l.plugin(t, "10.0.0.2", "10.0.0.1", "10.0.0.3")
	devs, err := x.discover(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 3 {
		t.Fatalf("devices = %+v", devs)
	}
	d := devs[0]
	if d.ID != "lab.10.0.0.1" || d.Name != "talos-10-0-0-1" || d.Instance != "lab" || d.Kind != "server" {
		t.Errorf("device = %+v", d)
	}
	if !maps(d.Links, map[string]string{"ip": "10.0.0.1", "hostname": "talos-10-0-0-1", "k8s_node": "talos-10-0-0-1"}) {
		t.Errorf("links = %v", d.Links)
	}
	for id, want := range map[string]any{
		"status": "online", "version": "v1.12.7", "health": "healthy", "services": "4 of 4", "memory": 25.9, "load": 1.5, "error": nil,
	} {
		if got := entity(d, id); got != want {
			t.Errorf("%s = %v, want %v", id, got, want)
		}
	}
	if got := entity(devs[1], "health"); got != "unhealthy" {
		t.Errorf("10.0.0.2 with a failing etcd: health %v", got)
	}
	if got, e := entity(devs[2], "status"), entity(devs[2], "error"); got != "offline" || !strings.Contains(e.(string), "no route to host") {
		t.Errorf("unreachable node: %v, %v", got, e)
	}
	calls, md := l.api.Calls()
	if !slices.Equal(calls, []string{methodVersion, methodHostname, methodServiceList, methodMemory, methodLoadAvg, methodSystemStat}) {
		t.Errorf("calls = %v", calls)
	}
	for _, m := range md {
		if !slices.Equal(m, []string{"10.0.0.2", "10.0.0.1", "10.0.0.3"}) {
			t.Errorf("nodes metadata = %v", m)
		}
	}
	// The cluster gone: the nodes it last had, offline, with why.
	l.api.Close()
	devs, _ = x.discover(t.Context())
	if len(devs) != 3 || entity(devs[0], "status") != "offline" || entity(devs[0], "error") == nil {
		t.Errorf("after the API is gone: %+v", devs)
	}
}

func maps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// Without nodes, the endpoint's own node is read.
func TestNodesDefaultToTheEndpoint(t *testing.T) {
	l := newLab(t)
	x := l.plugin(t)
	if _, err := x.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, md := l.api.Calls(); len(md) == 0 || !slices.Equal(md[0], []string{"127.0.0.1"}) {
		t.Errorf("nodes metadata = %v", md)
	}
}

// The client calls nothing outside its read allowlist, whatever it is
// asked.
func TestOnlyReadMethods(t *testing.T) {
	l := newLab(t)
	x := l.plugin(t, "10.0.0.1")
	in, _ := x.find("lab")
	for _, m := range []string{"Upgrade", "Reboot", "Shutdown", "Reset", "ApplyConfiguration", "ServiceRestart", "EtcdLeaveCluster", ""} {
		if _, err := in.c.callAt(t.Context(), l.api.Endpoint(), m); !errors.Is(err, errNotRead) {
			t.Errorf("callAt(%q) = %v, want errNotRead", m, err)
		}
	}
	if calls, _ := l.api.Calls(); len(calls) != 0 {
		t.Errorf("calls = %v", calls)
	}
}

// An endpoint that does not answer is skipped for the second; the one that
// answered is tried first next time.
func TestEndpointFallback(t *testing.T) {
	l := newLab(t)
	dials := 0
	x := newPlugin(dialer(l.crt, l.key, &dials))
	dead := "127.0.0.1:1"
	if err := configure(t, x, "lab", map[string]any{"endpoint": dead, "endpoint_2": l.api.Endpoint(), "ca": talosmock.Base64(l.pki.CAPEM), "nodes": []string{"10.0.0.1"}}); err != nil {
		t.Fatal(err)
	}
	in, _ := x.find("lab")
	if nodes, err := x.refresh(t.Context(), in); err != nil || len(nodes) != 1 {
		t.Fatalf("read = %+v, %v; want the node through the second endpoint", nodes, err)
	}
	if got := in.c.order(); got[0] != l.api.Endpoint() {
		t.Errorf("order = %v, want the endpoint that answered first", got)
	}
	l.api.Close()
	_, err := x.refresh(t.Context(), in)
	if err == nil || !strings.Contains(err.Error(), dead) || !strings.Contains(err.Error(), l.api.Endpoint()) {
		t.Errorf("err = %v, want both endpoints named", err)
	}
}

// The handshake fails, and nothing is called, when the API's certificate is
// not of the instance's CA, when the client certificate is of another
// cluster, or expired. No error holds a secret.
func TestTLSRefusals(t *testing.T) {
	l := newLab(t)
	other, err := talosmock.NewPKI()
	if err != nil {
		t.Fatal(err)
	}
	foreignCrt, foreignKey, _ := other.Client(time.Now().Add(time.Hour))
	expiredCrt, expiredKey, _ := l.pki.Client(time.Now().Add(-time.Hour))
	impostor, err := talosmock.New(talosmock.Options{PKI: l.pki, ServerPKI: other})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(impostor.Close)
	for _, tc := range []struct {
		name     string
		endpoint string
		ca       []byte
		crt, key []byte
		want     string
	}{
		{"a CA that is not the cluster's", l.api.Endpoint(), other.CAPEM, l.crt, l.key, "certificate signed by unknown authority"},
		{"an API whose certificate the CA did not sign", impostor.Endpoint(), l.pki.CAPEM, l.crt, l.key, "certificate signed by unknown authority"},
		// TLS 1.3: the API refuses the client certificate after the
		// client's side of the handshake, and HTTP/2 keeps only that the
		// connection failed; the plugin says why, the API's alert.
		{"a client certificate of another cluster", l.api.Endpoint(), l.pki.CAPEM, foreignCrt, foreignKey, "remote error: tls: unknown certificate authority"},
		{"an expired client certificate", l.api.Endpoint(), l.pki.CAPEM, expiredCrt, expiredKey, "remote error: tls: expired certificate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newPlugin(dialer(tc.crt, tc.key, nil))
			if err := configure(t, x, "lab", map[string]any{"endpoint": tc.endpoint, "ca": talosmock.Base64(tc.ca), "nodes": []string{"10.0.0.1"}}); err != nil {
				t.Fatal(err)
			}
			in, _ := x.find("lab")
			_, err := x.refresh(t.Context(), in)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			for _, s := range []string{"crt-secret", "key-secret", string(tc.key), talosmock.Base64(tc.key)} {
				if strings.Contains(err.Error(), s) {
					t.Errorf("the error holds a secret: %v", err)
				}
			}
			res := in.status()
			if b, _ := json.Marshal(res); strings.Contains(string(b), "key-secret") {
				t.Errorf("status holds a secret: %s", b)
			}
		})
	}
	if calls, _ := l.api.Calls(); len(calls) != 0 {
		t.Errorf("calls = %v; want none", calls)
	}
}

// A stalled API, a malformed message, a gRPC frame cut short and an
// oversize answer each fail the read, never the plugin.
func TestHostileAPI(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*talosmock.Server)
		want string
	}{
		{"stalled", func(s *talosmock.Server) { s.SetStall(true) }, "no answer within"},
		{"malformed message", func(s *talosmock.Server) { s.SetMalformed(true) }, "malformed Talos API response"},
		{"frame cut short", func(s *talosmock.Server) { s.SetBadFrame(true) }, "cut short"},
		{"oversize", func(s *talosmock.Server) { s.SetOversize(true) }, "larger than 8 MiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t)
			tc.set(l.api)
			x := l.plugin(t, "10.0.0.1")
			in, _ := x.find("lab")
			in.c.attempt = 500 * time.Millisecond
			_, err := x.refresh(t.Context(), in)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// A discover ends within its budget when a cluster stalls, and still
// reports the others.
func TestDiscoverBudget(t *testing.T) {
	l, stalled := newLab(t), newLab(t)
	stalled.api.SetStall(true)
	x := newPlugin(func(ctx context.Context, addr string, cfg sdk.TLSConfig) (net.Conn, error) {
		if addr == stalled.api.Endpoint() {
			return dialer(stalled.crt, stalled.key, nil)(ctx, addr, cfg)
		}
		return dialer(l.crt, l.key, nil)(ctx, addr, cfg)
	})
	x.budget = time.Second
	for id, lb := range map[string]*lab{"good": l, "stuck": stalled} {
		if err := configure(t, x, id, map[string]any{"endpoint": lb.api.Endpoint(), "ca": talosmock.Base64(lb.pki.CAPEM), "nodes": []string{"10.0.0.1"}}); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	devs, err := x.discover(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("discover took %s, budget 1s", took)
	}
	if len(devs) != 1 || devs[0].Instance != "good" {
		t.Errorf("devices = %+v", devs)
	}
	in, _ := x.find("stuck")
	if in.status().Data.(map[string]any)["state"] != stateUnavailable {
		t.Errorf("stuck status = %+v", in.status())
	}
}

// Settings that cannot work are refused at configure, naming no secret.
func TestSettings(t *testing.T) {
	l := newLab(t)
	ca := talosmock.Base64(l.pki.CAPEM)
	tooMany := []string{}
	for range maxNodes + 1 {
		tooMany = append(tooMany, "10.0.0.1")
	}
	for _, tc := range []struct {
		name string
		set  map[string]any
		want string
	}{
		{"no endpoint", map[string]any{"ca": ca}, "endpoint is required"},
		{"bad endpoint", map[string]any{"endpoint": "a b:50000", "ca": ca}, "want host or host:port"},
		{"bad port", map[string]any{"endpoint": "10.0.0.1:99999", "ca": ca}, "want host or host:port"},
		{"no CA", map[string]any{"endpoint": "10.0.0.1"}, "ca: want"},
		{"CA not a certificate", map[string]any{"endpoint": "10.0.0.1", "ca": "bm90IGEgY2VydA=="}, "ca: want"},
		{"bad node", map[string]any{"endpoint": "10.0.0.1", "ca": ca, "nodes": []string{"a b"}}, "want an address"},
		{"too many nodes", map[string]any{"endpoint": "10.0.0.1", "ca": ca, "nodes": tooMany}, "at most"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newPlugin(dialer(l.crt, l.key, nil))
			err := configure(t, x, "lab", tc.set)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if _, err := x.handle(t.Context(), sdk.Command{Name: "status", Instance: "lab"}); err == nil {
				t.Error("a command ran on an instance with bad settings")
			}
		})
	}
	// The secrets missing.
	x := newPlugin(dialer(l.crt, l.key, nil))
	b, _ := json.Marshal(map[string]any{"endpoint": "10.0.0.1", "ca": ca})
	if err := x.configure(t.Context(), sdk.Instance{ID: "lab", Settings: b}); err == nil || !strings.Contains(err.Error(), "client certificate") {
		t.Errorf("no secrets: %v", err)
	}
	// An endpoint without a port gets the Talos API's; PEM works as well
	// as the talosconfig's base64.
	x = newPlugin(dialer(l.crt, l.key, nil))
	if err := configure(t, x, "lab", map[string]any{"endpoint": "CP.lan", "ca": string(l.pki.CAPEM)}); err != nil {
		t.Fatal(err)
	}
	if in, _ := x.find("lab"); in.c.target() != "cp.lan:50000" || !slices.Equal(in.c.nodes, []string{"cp.lan"}) {
		t.Errorf("endpoint %s, nodes %v", in.c.target(), in.c.nodes)
	}
}

// The commands: status reads now; services and node show the last read.
func TestCommands(t *testing.T) {
	l := newLab(t)
	l.api.SetDown("10.0.0.3", true)
	x := l.plugin(t, "10.0.0.1", "10.0.0.3")
	res, err := x.handle(t.Context(), sdk.Command{Name: "status"})
	if err != nil || res.Output != "lab: 1 of 2 nodes answer, 1 healthy" {
		t.Fatalf("status = %+v, %v", res, err)
	}
	res, err = x.handle(t.Context(), sdk.Command{Name: "services", Device: "lab.10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	rows := res.Data.(map[string]any)["rows"].([]map[string]any)
	if len(rows) != 4 || rows[1]["service"] != "dashboard" || rows[1]["health"] != "unknown" || rows[2]["health"] != "ok" {
		t.Errorf("services = %+v", rows)
	}
	res, err = x.handle(t.Context(), sdk.Command{Name: "services"})
	if err != nil || res.Data.(map[string]any)["total"] != 5 {
		t.Errorf("every node's services = %+v, %v", res, err)
	}
	res, err = x.handle(t.Context(), sdk.Command{Name: "node", Device: "lab.10.0.0.3"})
	if err != nil || !strings.Contains(res.Output, "cannot be read") {
		t.Errorf("unreachable node card = %+v, %v", res, err)
	}
	res, err = x.handle(t.Context(), sdk.Command{Name: "node", Device: "lab.10.0.0.1"})
	if err != nil || res.Output != "talos-10-0-0-1 is healthy" {
		t.Errorf("node card = %+v, %v", res, err)
	}
	if _, err := x.handle(t.Context(), sdk.Command{Name: "node", Device: "lab.nope"}); err == nil {
		t.Error("a card of no node")
	}
	if _, err := x.handle(t.Context(), sdk.Command{Name: "upgrade"}); err == nil {
		t.Error("an unknown command ran")
	}
	if _, err := x.handle(t.Context(), sdk.Command{Name: "status", Instance: "nope"}); err == nil {
		t.Error("a command for no cluster ran")
	}
}

// node_check, which a runbook's plugin_check runs: it reads now, every
// time, and fails with why unless the node answers, runs the version asked
// and, with healthy, has every service healthy.
func TestNodeCheck(t *testing.T) {
	l := newLab(t)
	l.api.SetDown("10.0.0.3", true)
	l.api.SetVersion("10.0.0.1", "v1.12.8")
	x := l.plugin(t, "10.0.0.1", "10.0.0.2", "10.0.0.3")
	for _, tc := range []struct {
		name, args, want string
	}{
		{"version and healthy", `{"node":"10.0.0.1","version":"v1.12.8","healthy":true}`, ""},
		{"by hostname, version without v", `{"node":"talos-10-0-0-1","version":"1.12.8"}`, ""},
		{"answers", `{"node":"10.0.0.2"}`, ""},
		{"version mismatch", `{"node":"10.0.0.2","version":"v1.12.8"}`, "runs v1.12.7, not v1.12.8"},
		{"unhealthy service", `{"node":"10.0.0.2","healthy":true}`, "etcd Running unhealthy: context deadline exceeded"},
		{"unreachable", `{"node":"10.0.0.3","version":"v1.12.8"}`, "cannot be read: dial tcp"},
		{"not among the nodes", `{"node":"10.0.0.99"}`, "not among the nodes read through " + l.api.Endpoint() + " (10.0.0.1, 10.0.0.2, 10.0.0.3)"},
		{"no node", `{"version":"v1"}`, "node is required"},
		{"bad version", `{"node":"n","version":"v1 2"}`, "Talos version"},
		{"healthy not a bool", `{"node":"n","healthy":"yes"}`, "the arguments must be"},
		{"unknown field", `{"node":"n","from":"pi"}`, "the arguments must be"},
		{"no args", ``, "the arguments must be"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, _ := l.api.Calls()
			res, err := x.handle(t.Context(), sdk.Command{Name: "node_check", Args: json.RawMessage(tc.args)})
			if tc.want == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if after, _ := l.api.Calls(); len(after) == len(before) {
					t.Error("the check did not read the cluster")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("result %+v, err = %v, want %q", res, err, tc.want)
			}
		})
	}
	// The API gone: the check fails, naming the endpoint.
	l.api.Close()
	if _, err := x.handle(t.Context(), sdk.Command{Name: "node_check", Args: json.RawMessage(`{"node":"10.0.0.1"}`)}); err == nil ||
		!strings.Contains(err.Error(), "read the Talos nodes through "+l.api.Endpoint()) {
		t.Errorf("err = %v", err)
	}
}

// The healthy check is stricter than a device's health: a service with a
// health check must have passed it.
func TestStrictlyHealthy(t *testing.T) {
	running := func(id string) Service { return Service{ID: id, State: "Running", Health: healthHealthy} }
	for _, tc := range []struct {
		name string
		n    Node
		want string
	}{
		{"all healthy", Node{Healthy: true, Services: []Service{running("apid"), running("etcd")}}, ""},
		{"kubelet health not known yet", Node{Healthy: true, Services: []Service{running("apid"), {ID: "kubelet", State: "Running", Health: healthUnknown}}}, "kubelet Running unknown"},
		{"a service without a health check", Node{Healthy: true, Services: []Service{running("apid"), {ID: "dashboard", State: "Running", Health: healthUnknown}}}, ""},
		{"a service stopped", Node{Services: []Service{running("apid"), {ID: "etcd", State: "Preparing", Health: healthUnknown}}}, "etcd Preparing"},
		{"no services", Node{}, "no services reported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := strictlyHealthy(tc.n)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDecodeRejectsMalformed(t *testing.T) {
	for _, b := range [][]byte{{0x0a, 0x05, 0x01}, {0xff}} {
		if _, err := replies(b, func(meta, field) error { return nil }); !errors.Is(err, errMalformed) {
			t.Errorf("replies(%x) err = %v; want errMalformed", b, err)
		}
	}
}

func TestDeviceID(t *testing.T) {
	if got := deviceID("lab", "10.0.0.1"); got != "lab.10.0.0.1" {
		t.Errorf("deviceID = %s", got)
	}
	if got := deviceID("lab", "fd00::1"); !strings.HasPrefix(got, "talos-") || !idRE.MatchString(got) {
		t.Errorf("IPv6 deviceID = %s", got)
	}
}
