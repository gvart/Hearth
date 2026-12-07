// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/tetratelabs/wazero/api"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/plugins/talos/talosmock"
)

// errConn reads data, then fails with err.
type errConn struct {
	net.Conn
	data []byte
	err  error
}

func (c *errConn) Read(b []byte) (int, error) {
	if len(c.data) > 0 {
		n := copy(b, c.data)
		c.data = c.data[n:]
		return n, nil
	}
	return 0, c.err
}

func (c *errConn) Close() error { return nil }

// guestMemory is a guest's linear memory of a few bytes.
type guestMemory struct {
	api.Memory
	b []byte
}

func (m *guestMemory) Read(offset, n uint32) ([]byte, bool) {
	if uint64(offset)+uint64(n) > uint64(len(m.b)) {
		return nil, false
	}
	return m.b[offset : offset+n : offset+n], true
}

// net.read checks the guest's memory range before it takes anything: a bad
// pointer, or a capacity past the end of memory, loses no byte the hub
// read ahead; it copies at most what is buffered.
func TestHostRawReadBadPointerKeepsData(t *testing.T) {
	p := &plugin{m: Manifest{Name: "p"}, now: time.Now}
	table := newConnTable(t.Context(), p, make(chan []byte, 8))
	table.conns[1] = &hostConn{id: 1, t: table, in: []byte("hello"), room: make(chan struct{}, 1)}
	inst := &wasmInstance{conns: table}
	mem := &guestMemory{b: make([]byte, 64)}
	for _, bad := range []struct{ ptr, n uint32 }{{1 << 20, 16}, {60, 16}} {
		if got := p.hostRaw(inst, mem, false, 1, bad.ptr, bad.n); got != rawUnknown {
			t.Fatalf("read at %d of %d = %d, want unknown", bad.ptr, bad.n, got)
		}
	}
	if got := p.hostRaw(inst, mem, false, 1, 8, 32); got != 5 || string(mem.b[8:13]) != "hello" {
		t.Fatalf("read = %d, %q: the bytes were lost", got, mem.b[8:13])
	}
}

// A plugin holds 16 connections for each of its instances, at most 256:
// one module serves them all, such as an ESPHome device each. One more is
// refused, before anything is dialled.
func TestConnLimitPerInstance(t *testing.T) {
	for _, c := range []struct{ instances, want int }{{0, 16}, {1, 16}, {3, 48}, {16, 256}, {100, 256}} {
		p := &plugin{m: Manifest{Name: "p"}, now: time.Now}
		for i := range c.instances {
			p.m.Instances = append(p.m.Instances, RunInstance{ID: fmt.Sprint(i)})
		}
		if got := p.connLimit(); got != c.want {
			t.Errorf("%d instances: limit %d, want %d", c.instances, got, c.want)
		}
		table := newConnTable(t.Context(), p, make(chan []byte, 1))
		for i := range c.want {
			table.conns[i+1] = &hostConn{id: i + 1}
		}
		if _, err := table.open(hostNetDial, "10.0.0.5:6053", false, nil); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d connections open already", c.want)) {
			t.Errorf("%d instances: connection %d = %v, want refused", c.instances, c.want+1, err)
		}
	}
}

// resetConn is a TCP connection its peer reset.
func resetConn(t *testing.T) net.Conn {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	dialled, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		// Reset only once the dial returned: a reset before fails the dial.
		<-dialled
		_ = c.(*net.TCPConn).SetLinger(0)
		_ = c.Close()
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	close(dialled)
	if err != nil {
		t.Fatal(err)
	}
	<-done
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// Only a clean end of a connection is eof: a stream cut short or reset is
// an error event, and its buffer read, net.read answers failed, never eof.
func TestConnReadErrorIsNotEOF(t *testing.T) {
	for _, c := range []struct {
		name    string
		conn    func(t *testing.T) net.Conn
		data    string
		event   string
		lastRaw int32
	}{
		{"clean end", func(*testing.T) net.Conn { return &errConn{data: []byte("hi"), err: io.EOF} }, "hi", ioEOF, rawEOF},
		{"cut short", func(*testing.T) net.Conn { return &errConn{data: []byte("hi"), err: io.ErrUnexpectedEOF} }, "hi", ioError, rawFailed},
		// A reset may drop what was not read yet: nothing is sent first.
		{"reset", func(t *testing.T) net.Conn { return resetConn(t) }, "", ioError, rawFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			events := make(chan []byte, 8)
			p := &plugin{m: Manifest{Name: "p"}, now: time.Now}
			table := newConnTable(t.Context(), p, events)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			hc := &hostConn{id: 1, host: "x:1", t: table, armed: true, room: make(chan struct{}, 1), queued: make(chan struct{}, 1), cancel: cancel}
			table.conns[1] = hc
			hc.reader(ctx, c.conn(t))
			var got []string
			for len(events) > 0 {
				var m message
				_ = json.Unmarshal(<-events, &m)
				got = append(got, m.Event)
			}
			if len(got) == 0 || got[len(got)-1] != c.event {
				t.Fatalf("events %v, want the last %s", got, c.event)
			}
			buf := make([]byte, 16)
			if c.data != "" {
				if n := table.read(1, buf); int(n) != len(c.data) || string(buf[:n]) != c.data {
					t.Fatalf("read %d %q", n, buf[:max(n, 0)])
				}
			}
			if n := table.read(1, buf); n != c.lastRaw {
				t.Fatalf("read after the end = %d, want %d", n, c.lastRaw)
			}
		})
	}
}

// net.read and net.write each take maxRawCalls calls a second, counted
// apart; one more is busy, which the SDK takes as "a moment, and again",
// and the next second starts afresh. A Talos burst of 600 gRPC calls
// makes about 1,250 a second (official_talos_test.go).
func TestRawCallBudget(t *testing.T) {
	now := time.Unix(1000, 0)
	p := &plugin{m: Manifest{Name: "p"}, now: func() time.Time { return now }}
	table := newConnTable(t.Context(), p, make(chan []byte, 1))
	for i := range maxRawCalls {
		if !table.rawCall(true) {
			t.Fatalf("write %d refused", i+1)
		}
	}
	if table.rawCall(true) {
		t.Fatalf("write %d taken, want busy", maxRawCalls+1)
	}
	if !table.rawCall(false) {
		t.Fatal("a read counted against the writes")
	}
	now = now.Add(time.Second)
	if !table.rawCall(true) {
		t.Fatal("a write refused in the next second")
	}
	if maxRawCalls < 2000 {
		t.Fatalf("maxRawCalls %d: a Talos burst needs about 1,250 a second", maxRawCalls)
	}
}

// A tls.dial's client certificate: two secret fields of an instance the
// plugin runs, presented only to a host that instance grants, base64 of
// PEM or PEM; anything else is refused naming fields only, never a value.
func TestDialClientCert(t *testing.T) {
	pki, err := talosmock.NewPKI()
	if err != nil {
		t.Fatal(err)
	}
	crt, key, err := pki.Client(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	p := &plugin{
		m: Manifest{Name: "talos", Protocol: 2, Instances: []RunInstance{
			{ID: "lab", Hosts: []string{"10.0.0.2:50000"}, Secrets: []string{"crt", "key", "token"}},
			{ID: "home", Hosts: []string{"10.0.1.2:50000"}, Secrets: []string{"crt"}},
			{ID: "mapped", Hosts: []string{"[::ffff:10.0.2.2]:50000", "[FE80:0::1]:50000", "talos.lan:50000"}, Secrets: []string{"crt", "key"}},
		}},
		now: time.Now,
		opened: map[string]map[string]string{
			"lab":    {"crt": talosmock.Base64(crt), "key": talosmock.Base64(key), "token": "not-a-key"},
			"home":   {"crt": string(crt)},
			"mapped": {"crt": string(crt), "key": string(key)},
		},
	}
	values := []string{talosmock.Base64(key), talosmock.Base64(crt), string(key), "not-a-key"}
	for _, c := range []struct {
		name string
		tls  *dialTLS
		host string
		want string
	}{
		{"none", &dialTLS{}, "10.0.0.2:50000", ""},
		{"base64 of PEM", &dialTLS{Instance: "lab", ClientCert: "crt", ClientKey: "key"}, "10.0.0.2:50000", ""},
		{"the key alone", &dialTLS{Instance: "lab", ClientKey: "key"}, "10.0.0.2:50000", "needs instance, client_cert and client_key"},
		{"no instance", &dialTLS{ClientCert: "crt", ClientKey: "key"}, "10.0.0.2:50000", "needs instance"},
		{"an instance it does not run", &dialTLS{Instance: "nope", ClientCert: "crt", ClientKey: "key"}, "10.0.0.2:50000", `runs no instance "nope"`},
		{"another instance's host", &dialTLS{Instance: "lab", ClientCert: "crt", ClientKey: "key"}, "10.0.1.2:50000", "does not grant 10.0.1.2:50000"},
		{"a field that is no secret set", &dialTLS{Instance: "home", ClientCert: "crt", ClientKey: "key"}, "10.0.1.2:50000", `"key" is not a secret`},
		{"a field that is no setting", &dialTLS{Instance: "lab", ClientCert: "crt", ClientKey: "endpoint"}, "10.0.0.2:50000", `"endpoint" is not a secret`},
		{"not a key", &dialTLS{Instance: "lab", ClientCert: "crt", ClientKey: "token"}, "10.0.0.2:50000", "are not a certificate and its key"},
		// Hosts match in their one form (allowedHost), as the dial has it.
		{"a mapped IPv4 grant", &dialTLS{Instance: "mapped", ClientCert: "crt", ClientKey: "key"}, "10.0.2.2:50000", ""},
		{"an IPv6 grant", &dialTLS{Instance: "mapped", ClientCert: "crt", ClientKey: "key"}, "[fe80::1]:50000", ""},
		{"a name grant", &dialTLS{Instance: "mapped", ClientCert: "crt", ClientKey: "key"}, "talos.lan:50000", ""},
		{"a hostport not in its one form", &dialTLS{Instance: "mapped", ClientCert: "crt", ClientKey: "key"}, "[::ffff:10.0.2.2]:50000", "does not grant"},
		{"an IP a name grant has not", &dialTLS{Instance: "mapped", ClientCert: "crt", ClientKey: "key"}, "10.0.3.2:50000", "does not grant"},
	} {
		t.Run(c.name, func(t *testing.T) {
			why := p.clientCert(c.tls, c.host)
			if c.want == "" && why != "" || c.want != "" && !strings.Contains(why, c.want) {
				t.Fatalf("why = %q, want %q", why, c.want)
			}
			for _, v := range values {
				if strings.Contains(why, v) {
					t.Fatalf("the refusal shows a secret: %q", why)
				}
			}
			cfg, err := c.tls.config("10.0.0.2")
			if err != nil {
				t.Fatal(err)
			}
			if wantCert := c.want == "" && c.tls.ClientCert != ""; (len(cfg.Certificates) == 1) != wantCert {
				t.Errorf("certificates %d, want one: %v", len(cfg.Certificates), wantCert)
			}
		})
	}
}

// A dial whose client certificate is refused is denied and audited, with
// the fields and the instance it named, never a value.
func TestDialClientCertDeniedAudited(t *testing.T) {
	audit := &memAudit{}
	p := &plugin{
		m: Manifest{Name: "talos", Version: "1", Protocol: 2, Instances: []RunInstance{
			{ID: "lab", Hosts: []string{"10.0.0.2:50000"}, Secrets: []string{"crt", "key"}},
			{ID: "home", Hosts: []string{"10.0.1.2:50000"}, Secrets: []string{"crt", "key"}},
		}},
		pol: policy.New(audit), now: time.Now, log: slog.New(slog.DiscardHandler),
		opened: map[string]map[string]string{"lab": {"crt": "c-secret", "key": "k-secret"}},
		scrub:  NewScrubber("c-secret", "k-secret"),
	}
	// The other instance's host, in any form of its IP.
	for _, addr := range []string{"10.0.1.2:50000", "[::ffff:10.0.1.2]:50000"} {
		req, _ := json.Marshal(map[string]any{"addr": addr, "tls": map[string]any{
			"ca": "x", "instance": "lab", "client_cert": "crt", "client_key": "key",
		}})
		if _, err := p.host(t.Context(), &wasmInstance{}, hostTLSDial, req); !errors.Is(err, policy.ErrDenied) {
			t.Fatalf("%s: err = %v, want denied", addr, err)
		}
	}
	denied := auditDetails(audit.find(string(policy.PluginHostCall), policy.Deny))
	if len(denied) != 2 || !strings.Contains(denied[0], `"client_cert":"crt,key"`) || !strings.Contains(denied[0], `"instance":"lab"`) {
		t.Fatalf("denials %v", denied)
	}
	audit.mu.Lock()
	defer audit.mu.Unlock()
	for _, e := range audit.entries {
		if s := e.Result + string(e.Detail); strings.Contains(s, "secret") {
			t.Errorf("the audit shows a secret: %s", s)
		}
	}
}

// A server that refuses the client certificate says so after a TLS 1.3
// handshake ended on the client's side: the plugin's first write races the
// server's alert and reset. The plugin learns the alert, never a write
// error that hides it (#531).
func TestDialRefusedClientCertSaysWhy(t *testing.T) {
	pki, err := talosmock.NewPKI()
	if err != nil {
		t.Fatal(err)
	}
	other, err := talosmock.NewPKI()
	if err != nil {
		t.Fatal(err)
	}
	api, err := talosmock.New(talosmock.Options{PKI: pki})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	crt, key, err := other.Client(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(crt, key)
	if err != nil {
		t.Fatal(err)
	}
	host, _, _ := net.SplitHostPort(api.Endpoint())
	cfg, err := (&dialTLS{CA: string(pki.CAPEM), ALPN: []string{"h2"}, cert: &pair}).config(host)
	if err != nil {
		t.Fatal(err)
	}
	p := &plugin{m: Manifest{Name: "talos"}, now: time.Now}
	for i := range 50 {
		events := make(chan []byte, 8)
		table := newConnTable(t.Context(), p, events)
		ctx, cancel := context.WithCancel(t.Context())
		// The HTTP/2 preface, queued before the dial ends, as the SDK does.
		hc := &hostConn{
			id: 1, function: hostTLSDial, host: api.Endpoint(), t: table, armed: true,
			room: make(chan struct{}, 1), queued: make(chan struct{}, 1), cancel: cancel,
			out: []byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"),
		}
		poke(hc.queued)
		table.conns[1] = hc
		// The plugin goes on writing until the connection fails.
		wrote := make(chan struct{})
		go func() {
			defer close(wrote)
			for ctx.Err() == nil && table.write(1, []byte("frame")) != rawFailed {
				time.Sleep(100 * time.Microsecond)
			}
		}()
		hc.run(ctx, cfg)
		cancel()
		<-wrote
		var got []string
		for len(events) > 0 {
			var m message
			_ = json.Unmarshal(<-events, &m)
			got = append(got, m.Event+" "+m.Error)
		}
		if len(got) == 0 || !strings.Contains(got[len(got)-1], "tls: unknown certificate authority") {
			t.Fatalf("dial %d: events %q, want the server's alert", i, got)
		}
	}
}
