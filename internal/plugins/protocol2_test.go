// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/seal"
	"github.com/gvart/hearth/internal/store"
)

// streamServer accepts connections that say AUTH <token> first, then
// streams a line every millisecond until the connection ends.
type streamServer struct {
	ln     net.Listener
	token  string
	mu     sync.Mutex
	authed int
	open   atomic.Int64
	// accepts counts connections.
	accepts atomic.Int64
	wg      sync.WaitGroup
}

func newStreamServer(t *testing.T, token string) *streamServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &streamServer{ln: ln, token: token}
	s.wg.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Go(func() { s.serve(c) })
		}
	})
	t.Cleanup(func() { _ = ln.Close(); s.wg.Wait() })
	return s
}

func (s *streamServer) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	s.accepts.Add(1)
	s.open.Add(1)
	defer s.open.Add(-1)
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "AUTH "+s.token {
		return
	}
	s.mu.Lock()
	s.authed++
	s.mu.Unlock()
	for i := 0; ; i++ {
		if _, err := fmt.Fprintf(c, "tick %d\n", i); err != nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func (s *streamServer) addr() string { return s.ln.Addr().String() }

func (s *streamServer) auths() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authed
}

// v2Manifest is a manifest of the protocol 2 guest, with one instance
// streaming from addr.
func v2Manifest(t *testing.T, addr string) Manifest {
	t.Helper()
	path := buildWasm(t, "./testdata/wasmv2")
	m := Manifest{
		Protocol: 2, Name: "stream", Version: "test", Runtime: RuntimeWasm, Command: "./plugin.wasm",
		Memory: 64, Dir: filepath.Dir(path), Capabilities: []string{CapDiscover, CapState, CapCommand},
	}
	for _, c := range []string{"count", "dial", "tls", "leak", "leak-output", "leak-state", "http", "spin"} {
		m.Commands = append(m.Commands, CommandSpec{Name: c, Class: policy.Read})
	}
	settings, _ := json.Marshal(map[string]string{"addr": addr})
	m.Instances = []RunInstance{{ID: "a", Settings: settings, Hosts: []string{addr}, Secrets: []string{"token"}, SecretsDigest: "1"}}
	return m
}

// v2Run is a running manager of the protocol 2 guest, its audit and its log.
type v2Run struct {
	m     *Manager
	audit *memAudit
	logs  *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func startV2(t *testing.T, secret string, o Options, manifests ...Manifest) v2Run {
	t.Helper()
	audit := &memAudit{}
	logs := &syncBuffer{}
	m, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: o,
		Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"token": secret}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = m.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	// Dynamic, as the registry's are: Reconcile restarts them.
	if errs := m.Reconcile(manifests); len(errs) > 0 {
		t.Fatal(errs)
	}
	return v2Run{m: m, audit: audit, logs: logs}
}

func v2Command(t *testing.T, m *Manager, command string, args any) (CommandResult, error) {
	t.Helper()
	req := CommandRequest{Command: command, Instance: "a"}
	if args != nil {
		req.Args, _ = json.Marshal(args)
	}
	return m.Command(t.Context(), policy.ActorWeb, "x", "stream", req)
}

// v2Options are fastOptions with a ping timeout that a loaded CI machine
// under -race keeps: the test asserts no restart, not a latency.
func v2Options() Options {
	o := fastOptions
	o.ReplyTimeout = 3 * time.Second
	o.StartTimeout = 20 * time.Second
	// Commands in a tight loop: a fast machine answers more than
	// fastOptions' 100 lines a second.
	o.MaxRate = 2000
	return o
}

// A WASM plugin of protocol 2 holding a long-lived TCP stream still
// answers pings and commands: it is never restarted as hung, and commands
// round-trip while the stream flows. Its dial is decided and audited, its
// close too, with the bytes that went through.
func TestProtocol2StreamAnswersPingsAndCommands(t *testing.T) {
	const secret = "s3cret-stream-token"
	srv := newStreamServer(t, secret)
	r := startV2(t, secret, v2Options(), v2Manifest(t, srv.addr()))
	waitFor(t, "the stream flowing", func() bool { return srv.auths() == 1 && entityState(r.m, "stream", "s", "n") != "" })
	var last int64
	deadline := time.Now().Add(2 * time.Second)
	for i := 0; time.Now().Before(deadline); i++ {
		res, err := v2Command(t, r.m, "count", nil)
		if err != nil {
			t.Fatalf("command %d while the stream flows: %v", i, err)
		}
		var d struct{ Lines int64 }
		if err := json.Unmarshal(res.Data, &d); err != nil {
			t.Fatalf("data %s: %v", res.Data, err)
		}
		if d.Lines < last {
			t.Fatalf("lines went back: %d after %d", d.Lines, last)
		}
		last = d.Lines
		if i%5 == 0 {
			if _, err := v2Command(t, r.m, "spin", nil); err != nil {
				t.Fatalf("spin: %v", err)
			}
		}
	}
	if last < 100 {
		t.Fatalf("only %d lines in 2s", last)
	}
	if s := status(r.m, "stream"); s.Restarts != 0 || s.State != StateRunning {
		t.Fatalf("status %+v: restarted while it streamed", s)
	}
	dials := r.audit.find(string(policy.PluginHostCall), "allow")
	if !strings.Contains(fmt.Sprint(auditDetails(dials)), `"host":"`+srv.addr()) {
		t.Fatalf("no audited dial of %s: %v", srv.addr(), auditDetails(dials))
	}

	// A restart closes its connections, and audits their ends.
	r.m.Reconcile(nil)
	waitFor(t, "the stream closed", func() bool { return srv.open.Load() == 0 })
	var closed bool
	for _, d := range auditDetails(r.audit.find(string(policy.PluginHostCall), "allow")) {
		if strings.Contains(d, `"function":"net.close"`) && strings.Contains(d, `"bytes_in":`) && !strings.Contains(d, `"bytes_in":0`) {
			closed = true
		}
	}
	if !closed {
		t.Fatal("no audited close with the bytes read")
	}
}

func auditDetails(entries []store.AuditEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, string(e.Detail))
	}
	return out
}

// A dial outside the plugin's grants is denied and audited; so is one of a
// plugin of protocol 1, and, once an instance's address changed, one to the
// address before.
func TestProtocol2DialOutsideGrantsDenied(t *testing.T) {
	const secret = "s3cret-dial-token"
	srv, other := newStreamServer(t, secret), newStreamServer(t, secret)
	r := startV2(t, secret, v2Options(), v2Manifest(t, srv.addr()))
	waitFor(t, "the stream flowing", func() bool { return srv.auths() == 1 })
	_, err := v2Command(t, r.m, "dial", map[string]string{"addr": other.addr()})
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("dial outside the grants: %v", err)
	}
	denied := auditDetails(r.audit.find(string(policy.PluginHostCall), "deny"))
	if len(denied) != 1 || !strings.Contains(denied[0], `"host":"`+other.addr()+`"`) {
		t.Fatalf("denials %v", denied)
	}
	if _, err := v2Command(t, r.m, "dial", map[string]string{"addr": srv.addr()}); err != nil {
		t.Fatalf("dial inside the grants: %v", err)
	}

	// The instance moves to the other server: the plugin restarts, and the
	// address before is no grant any more.
	r.m.Reconcile([]Manifest{v2Manifest(t, other.addr())})
	waitFor(t, "the other stream flowing", func() bool { return other.auths() == 1 })
	if _, err := v2Command(t, r.m, "dial", map[string]string{"addr": srv.addr()}); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("dial to the address before: %v", err)
	}
	if n := len(r.audit.find(string(policy.PluginHostCall), "deny")); n != 2 {
		t.Fatalf("%d denials, want 2", n)
	}
}

// A secret a plugin leaks never shows: not in its stderr tail (a line cut
// across it included), its error, a command's output, error or data, a
// device's state, an http error naming the URL, the hub's log or the audit
// log; nor as JSON writes it, escaped.
func TestProtocol2SecretsNeverShow(t *testing.T) {
	const secret = `s3cret-0123456789-"leaky"<token>`
	srv := newStreamServer(t, secret)
	r := startV2(t, secret, v2Options(), v2Manifest(t, srv.addr()))
	waitFor(t, "the stream flowing", func() bool { return srv.auths() == 1 })
	waitFor(t, "the stderr line", func() bool { return len(status(r.m, "stream").Stderr) > 0 })
	var shown []string
	_, err := v2Command(t, r.m, "leak", nil)
	if err == nil {
		t.Fatal("leak did not fail")
	}
	shown = append(shown, err.Error())
	res, err := v2Command(t, r.m, "leak-output", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != OutcomeUnknown {
		t.Errorf("outcome %q", res.Outcome)
	}
	shown = append(shown, res.Output, string(res.Data))
	if _, err := v2Command(t, r.m, "leak-state", nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the leaked state", func() bool { return strings.HasPrefix(entityState(r.m, "stream", "s", "n"), `"state `) })
	if st := entityState(r.m, "stream", "s", "n"); st != `"state [secret]"` {
		t.Errorf("state %s, want the secret scrubbed", st)
	}
	api, _ := json.Marshal(r.m.Plugins())
	shown = append(shown, string(api))
	// A closed port: the http call fails, and its error is audited.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := ln.Addr().String()
	_ = ln.Close()
	man := v2Manifest(t, srv.addr())
	man.Host.HTTP = &HTTPGrant{Allow: []string{closed}}
	r.m.Reconcile([]Manifest{man})
	waitFor(t, "the restarted stream", func() bool { return srv.auths() == 2 && status(r.m, "stream").State == StateRunning })
	if _, err := v2Command(t, r.m, "http", map[string]string{"addr": closed}); err == nil {
		t.Fatal("http to a closed port did not fail")
	} else {
		shown = append(shown, err.Error())
	}
	s := status(r.m, "stream")
	shown = append(shown, s.Error)
	shown = append(shown, s.Stderr...)
	if !strings.Contains(strings.Join(s.Stderr, "\n"), "[secret]") {
		t.Errorf("stderr tail %q: the secret is not scrubbed in it", s.Stderr)
	}
	r.audit.mu.Lock()
	for _, e := range r.audit.entries {
		shown = append(shown, string(e.Detail), e.Result)
	}
	r.audit.mu.Unlock()
	shown = append(shown, r.logs.String())
	for _, text := range shown {
		// A part of it too: a cut line would keep its prefix.
		escaped, _ := json.Marshal(secret)
		for _, part := range []string{secret, secret[:12], string(escaped[1 : len(escaped)-1])} {
			if strings.Contains(text, part) {
				t.Errorf("%q shows the secret", truncate(text, 300))
			}
		}
	}
}

// A secret that is also JSON, "true" or "1234", does not break the
// plugin's lines: they are scrubbed once decoded, so the plugin is never
// taken for one breaking the protocol. Its output, data and states are
// still scrubbed.
func TestProtocol2SecretLikeJSONKeepsLinesWhole(t *testing.T) {
	for _, secret := range []string{"true", "1234"} {
		t.Run(secret, func(t *testing.T) {
			srv := newStreamServer(t, secret)
			r := startV2(t, secret, v2Options(), v2Manifest(t, srv.addr()))
			waitFor(t, "the stream flowing", func() bool { return srv.auths() == 1 && entityState(r.m, "stream", "s", "n") != "" })
			for range 3 {
				if _, err := v2Command(t, r.m, "count", nil); err != nil {
					t.Fatalf("count: %v", err)
				}
			}
			res, err := v2Command(t, r.m, "leak-output", nil)
			if err != nil {
				t.Fatalf("leak-output: %v", err)
			}
			if res.Output != "token [secret]" || string(res.Data) != `{"token":"[secret]"}` {
				t.Errorf("output %q, data %s", res.Output, res.Data)
			}
			if _, err := v2Command(t, r.m, "leak-state", nil); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the leaked state", func() bool { return entityState(r.m, "stream", "s", "n") == `"state [secret]"` })
			if s := status(r.m, "stream"); s.Restarts != 0 || s.State != StateRunning {
				t.Fatalf("status %+v: restarted", s)
			}
		})
	}
}

// A plugin whose instances' secrets cannot be opened does not start: its
// error names the instance, and never a value.
func TestProtocol2UnopenableSecretsDoNotStart(t *testing.T) {
	srv := newStreamServer(t, "unused")
	audit := &memAudit{}
	m, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: v2Options(),
		Log: slog.New(slog.DiscardHandler),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return nil, errors.New("no hub CA key")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() { defer close(done); _ = m.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	m.Reconcile([]Manifest{v2Manifest(t, srv.addr())})
	waitFor(t, "the start to fail", func() bool {
		return strings.Contains(status(m, "stream").Error, "instance a: open its secrets: no hub CA key")
	})
	if srv.auths() != 0 || srv.open.Load() != 0 {
		t.Fatal("the plugin ran without its secrets")
	}
	if len(audit.find(string(policy.PluginStart), "allow")) != 0 {
		t.Fatal("a start was audited")
	}
}

// The example of protocol 2 streams from the address its instance names,
// and answers its commands, a dry run included.
func TestGoWasmStreamExample(t *testing.T) {
	const token = "example-token"
	srv := newStreamServer(t, token)
	dir := copyExample(t, "go-wasm-stream", "hearth-plugin.yaml")
	b, err := os.ReadFile(filepath.Join(dir, "hearth-plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../examples/plugins/go-wasm-stream"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	settings, _ := json.Marshal(map[string]string{"addr": srv.addr()})
	man.Instances = []RunInstance{{ID: "lab", Settings: settings, Hosts: []string{srv.addr()}, Secrets: []string{"token"}, SecretsDigest: "1"}}
	r := startV2(t, token, v2Options(), man)
	waitFor(t, "the example streaming", func() bool { return srv.auths() == 1 && entityState(r.m, "go-wasm-stream", "lab", "lines") != "" })
	cmd := func(name string, dry bool) CommandResult {
		t.Helper()
		res, err := r.m.Command(t.Context(), policy.ActorWeb, "x", "go-wasm-stream", CommandRequest{Command: name, Instance: "lab", DryRun: dry})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res
	}
	if res := cmd("lines", false); !strings.Contains(string(res.Data), `"lines":`) {
		t.Fatalf("lines: %+v", res)
	}
	if res := cmd("reconnect", true); !strings.HasPrefix(res.Output, "would drop") || srv.auths() != 1 {
		t.Fatalf("dry run: %+v, %d auths", res, srv.auths())
	}
	cmd("reconnect", false)
	waitFor(t, "the example dialling again", func() bool { return srv.auths() == 2 })
}

// tls.dial: the hub does the handshake, checking the pinned certificate,
// and the module reads plain bytes and the protocol ALPN chose; a
// certificate other than the pinned one fails the dial. Both are audited
// with their TLS mode.
func TestProtocol2TLSDialPinned(t *testing.T) {
	const secret = "s3cret-tls-token"
	srv := newStreamServer(t, secret)
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("hi")) }))
	ts.TLS = &tls.Config{NextProtos: []string{"http/1.1"}}
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	t.Cleanup(ts.Close)
	tlsAddr := ts.Listener.Addr().String()
	sum := sha256.Sum256(ts.Certificate().Raw)
	man := v2Manifest(t, srv.addr())
	man.Host.HTTP = &HTTPGrant{Allow: []string{tlsAddr}}
	r := startV2(t, secret, v2Options(), man)
	waitFor(t, "the stream flowing", func() bool { return srv.auths() == 1 })
	res, err := v2Command(t, r.m, "tls", map[string]string{"addr": tlsAddr, "fingerprint": hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "http/1.1 HTTP/1.0 200 OK" {
		t.Fatalf("output %q", res.Output)
	}
	_, err = v2Command(t, r.m, "tls", map[string]string{"addr": tlsAddr, "fingerprint": strings.Repeat("ab", 32)})
	if err == nil || !strings.Contains(err.Error(), "not the one pinned") {
		t.Fatalf("a wrong pin: %v", err)
	}
	var pinned int
	for _, d := range auditDetails(r.audit.find(string(policy.PluginHostCall), "allow")) {
		if strings.Contains(d, `"function":"tls.dial"`) && strings.Contains(d, `"tls":"fingerprint"`) {
			pinned++
		}
	}
	// A decision and an outcome for each.
	if pinned != 4 {
		t.Fatalf("%d audit entries of pinned dials, want 4", pinned)
	}
}

// What a plugin chooses for a dial, its host, TLS server name and ALPN,
// reaches the audit log scrubbed, in whatever case the secret is written:
// on a denial and on an allowed dial alike, the server name audited too.
func TestProtocol2DialAuditScrubbed(t *testing.T) {
	const secret = "S3cretHost-Tok"
	srv := newStreamServer(t, secret)
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("hi")) }))
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	t.Cleanup(ts.Close)
	tlsAddr := ts.Listener.Addr().String()
	sum := sha256.Sum256(ts.Certificate().Raw)
	man := v2Manifest(t, srv.addr())
	man.Host.HTTP = &HTTPGrant{Allow: []string{tlsAddr}}
	r := startV2(t, secret, v2Options(), man)
	waitFor(t, "the stream flowing", func() bool { return srv.auths() == 1 })
	if _, err := v2Command(t, r.m, "dial", map[string]string{"addr": secret + ".example:443"}); err == nil {
		t.Fatal("a dial outside the grants was allowed")
	}
	_, _ = v2Command(t, r.m, "tls", map[string]any{
		"addr": tlsAddr, "fingerprint": hex.EncodeToString(sum[:]), "server_name": "a." + secret, "alpn": []string{"x-" + secret},
	})
	var serverName bool
	r.audit.mu.Lock()
	defer r.audit.mu.Unlock()
	for _, e := range r.audit.entries {
		text := strings.ToLower(e.Target + " " + string(e.Detail) + " " + e.Result)
		if strings.Contains(text, strings.ToLower(secret)) {
			t.Errorf("audit entry %s %s %s shows the secret", e.Target, e.Detail, e.Result)
		}
		if strings.Contains(string(e.Detail), `"server_name":"a.[secret]"`) {
			serverName = true
		}
	}
	if !serverName {
		t.Error("no audited server name")
	}
}

// A dry run or an instance is refused where it cannot be honoured, before
// any decision: a device plugin's command, a plugin of protocol 1, an
// unknown instance, a command that declares no dry run. A dry run is never
// run for real.
func TestProtocol2RequestChecks(t *testing.T) {
	if err := CheckRequest(CommandRequest{Command: "x", DryRun: true}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("device plugin dry run: %v", err)
	}
	if err := CheckRequest(CommandRequest{Command: "x", Instance: "a"}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("device plugin instance: %v", err)
	}
	v1 := Manifest{Protocol: 1, Name: "p", Commands: []CommandSpec{{Name: "c", Class: policy.Read, DryRun: true}}}
	v2 := v1
	v2.Protocol, v2.Instances = 2, []RunInstance{{ID: "a"}}
	v2.Commands = []CommandSpec{{Name: "c", Class: policy.Read, DryRun: true}, {Name: "d", Class: policy.Read}}
	for _, c := range []struct {
		m   Manifest
		req CommandRequest
		ok  bool
	}{
		{v1, CommandRequest{Command: "c", DryRun: true}, false},
		{v1, CommandRequest{Command: "c", Instance: "a"}, false},
		{v2, CommandRequest{Command: "c", Instance: "b"}, false},
		{v2, CommandRequest{Command: "d", DryRun: true}, false},
		{v2, CommandRequest{Command: "c", Instance: "a", DryRun: true}, true},
		{v2, CommandRequest{Command: "d"}, true},
	} {
		if err := c.m.checkV2Request(c.req); (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrBadRequest)) {
			t.Errorf("protocol %d %+v: %v", c.m.Protocol, c.req, err)
		}
	}
}

// From the store to configure: an installed plugin of protocol 2 runs with
// the instances stored for it and their secrets, opened with the sealer. A
// sync that changes nothing restarts nothing; a changed address restarts it
// with the new grant only; a replaced secret restarts it too.
func TestProtocol2InstancesFromTheStore(t *testing.T) {
	ctx := t.Context()
	const token = "store-token-1"
	srv, other := newStreamServer(t, token), newStreamServer(t, token)
	b, err := os.ReadFile(buildWasm(t, "./testdata/wasmv2"))
	if err != nil {
		t.Fatal(err)
	}
	st := testStore(t)
	sealer, err := seal.New(bytes.Repeat([]byte{7}, 32), SecretSealInfo)
	if err != nil {
		t.Fatal(err)
	}
	src := newTestSource(t, st, TierCommunity)
	src.add("stream", "1.0.0", b)
	e := &src.idx.Plugins[len(src.idx.Plugins)-1]
	e.Protocol, e.Instances, e.Memory = 2, InstancesMany, 64
	e.Host = HostGrants{}
	e.Schema = &SettingsSchema{Type: "object", Required: []string{"addr"}, Properties: map[string]SettingField{
		"addr":  {Type: "string", Format: FormatHostPort},
		"token": {Type: "string", Secret: true},
	}}
	e.Permissions = &Permissions{Net: []NetGrant{{Setting: "addr"}}}
	e.Commands = nil
	for _, c := range []string{"count", "dial"} {
		e.Commands = append(e.Commands, CommandSpec{Name: c, Class: policy.Read})
	}
	entry := *e
	src.publish()
	src.install(ctx, "stream", "1.0.0")

	write := func(addr, secret string) {
		t.Helper()
		prev, ok, err := st.PluginInstances().Get(ctx, "stream", "a")
		if err != nil {
			t.Fatal(err)
		}
		var pp *store.PluginInstance
		if ok {
			pp = &prev
		}
		in := InstanceInput{Settings: map[string]json.RawMessage{"addr": json.RawMessage(strconv.Quote(addr))}}
		if secret != "" {
			in.Settings["token"] = json.RawMessage(strconv.Quote(secret))
		}
		c, err := PlanInstance(entry, "a", in, pp, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Write(ctx, st, sealer, "admin/test", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	write(srv.addr(), token)

	audit := &memAudit{}
	mgr, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: v2Options(), Log: slog.New(slog.DiscardHandler),
		Secrets: func(ctx context.Context, plugin, instance string) (map[string]string, error) {
			return OpenSecrets(ctx, st, sealer, plugin, instance)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() { defer close(done); _ = mgr.Run(mctx) }()
	t.Cleanup(func() { cancel(); <-done })
	sync := &RegistrySync{Installs: src.plan.Installs, Cache: NewModuleCache(tempDir(t)), Manager: mgr}
	starts := func() int { return len(audit.find(string(policy.PluginStart), "allow")) }

	sync.Sync(ctx)
	waitFor(t, "the stored instance streaming", func() bool { return srv.auths() == 1 && status(mgr, "stream").State == StateRunning })
	if errs := sync.Errors(); len(errs) != 0 {
		t.Fatalf("errors %v", errs)
	}
	before := starts()
	sync.Sync(ctx)
	if _, err := mgr.Command(ctx, policy.ActorWeb, "x", "stream", CommandRequest{Command: "count", Instance: "a"}); err != nil {
		t.Fatalf("after a sync that changed nothing: %v", err)
	}
	if starts() != before || srv.accepts.Load() != 1 {
		t.Fatalf("a sync that changed nothing restarted it: %d starts, %d connections", starts()-before, srv.accepts.Load())
	}

	// A new address drops the stored token: it is given again.
	write(other.addr(), token)
	sync.Sync(ctx)
	waitFor(t, "the moved instance streaming", func() bool { return other.auths() == 1 && status(mgr, "stream").State == StateRunning })
	dial := func(addr string) error {
		args, _ := json.Marshal(map[string]string{"addr": addr})
		_, err := mgr.Command(ctx, policy.ActorWeb, "x", "stream", CommandRequest{Command: "dial", Instance: "a", Args: args})
		return err
	}
	if err := dial(srv.addr()); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("dial to the address before: %v", err)
	}
	if err := dial(other.addr()); err != nil {
		t.Fatalf("dial to the address now: %v", err)
	}

	n := other.accepts.Load()
	write(other.addr(), "store-token-2")
	sync.Sync(ctx)
	waitFor(t, "a restart with the new secret", func() bool { return other.accepts.Load() > n })
}
