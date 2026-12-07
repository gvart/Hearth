// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// Long-lived connections of a WASM plugin of protocol 2
// (plugin-ecosystem.md §3, Long-lived connections in WASM). The module
// cannot block on a socket: net.dial and tls.dial return a handle at once,
// and the hub dials, does TLS itself, and reads ahead into a buffer. When a
// buffer goes from empty to not empty the plugin is sent a readable event
// on stdin, and net.read copies what is buffered into its memory without
// ever blocking. net.write queues bytes and returns at once. The dial is
// the policy decision, audited; so is the close, with what went through.
// Reads and writes are not decided one by one: the dial granted them.

// Host functions of connections.
const (
	hostNetDial  = "net.dial"
	hostTLSDial  = "tls.dial"
	hostNetClose = "net.close"
)

// Connection limits.
const (
	// The cap is the module's, not an instance's: one module serves every
	// instance (an ESPHome device each), so it may hold maxConns times its
	// instances (one, for a plugin without any), at most maxConnsTotal, and
	// any instance's code may use all of them. At the most, with connBuffer
	// read ahead and queued each way, that is 128 MiB of buffers a plugin.
	// There is no cap across plugins.
	maxConns      = 16
	maxConnsTotal = 256
	// connBuffer is how much the hub reads ahead of a connection, and how
	// much a plugin may have queued to write.
	connBuffer = 256 << 10
	// connRate is the most bytes a second a connection carries each way:
	// the hub reads and writes no faster.
	connRate = 8 << 20
	// maxRawCalls is the most net.read, and net.write, calls a plugin may
	// make in a second; more are answered rawBusy.
	maxRawCalls = 2000
	// dialTimeout bounds a dial, TLS handshake included.
	dialTimeout = 10 * time.Second
	// writeErrGrace is how long a failed write waits for the reader to
	// read why the peer ended the connection (writer). A reset ends a read
	// at once; only a reader waiting for the plugin to read takes longer.
	writeErrGrace = time.Second
)

// Results of net.read and net.write besides a count of bytes.
const (
	rawUnknown = -1 // no such connection
	rawEOF     = -2 // the connection ended, and its buffer is empty
	rawFailed  = -3 // the connection failed, or net.write: it is closed
	rawBusy    = -4 // net.write: connBuffer bytes wait already; either: over maxRawCalls
)

// dialRequest is a net.dial or tls.dial host call's request.
type dialRequest struct {
	// Addr is host:port: one the plugin's grants allow.
	Addr string `json:"addr"`
	// TLS, for tls.dial: how the hub checks the server.
	TLS *dialTLS `json:"tls,omitempty"`
}

// dialTLS is how the hub does a tls.dial's handshake: the system's roots,
// the roots of CA (PEM), or a leaf certificate whose SHA-256 is
// Fingerprint. ServerName defaults to Addr's host; ALPN is offered, and the
// protocol negotiated sent in the open event.
type dialTLS struct {
	ServerName  string   `json:"server_name,omitempty"`
	ALPN        []string `json:"alpn,omitempty"`
	CA          string   `json:"ca,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	// Instance, ClientCert and ClientKey name a client certificate: two
	// secret fields of one of the plugin's instances, which the hub reads
	// itself and presents only to a host that instance grants
	// (clientCert). The plugin names them; it never sends a key.
	Instance   string `json:"instance,omitempty"`
	ClientCert string `json:"client_cert,omitempty"`
	ClientKey  string `json:"client_key,omitempty"`

	// cert is the client certificate they name, once checked.
	cert *tls.Certificate
}

// mode is how the handshake checks the server, for the audit.
func (t *dialTLS) mode() string {
	switch {
	case t == nil:
		return ""
	case t.Fingerprint != "":
		return "fingerprint"
	case t.CA != "":
		return "ca"
	}
	return "system"
}

// config is t's tls.Config for a dial to host.
func (t *dialTLS) config(host string) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: t.ServerName, NextProtos: t.ALPN}
	if cfg.ServerName == "" {
		cfg.ServerName = host
	}
	switch {
	case t.Fingerprint != "":
		want := strings.ToLower(strings.ReplaceAll(t.Fingerprint, ":", ""))
		if len(want) != 64 {
			return nil, fmt.Errorf("%w: tls: fingerprint: want the SHA-256 of the certificate, in hex", errHostRequest)
		}
		// The certificate is checked by its fingerprint, not by a CA.
		// VerifyConnection runs on resumed sessions too.
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("tls: no certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if hex.EncodeToString(sum[:]) != want {
				return errors.New("tls: the certificate is not the one pinned")
			}
			return nil
		}
	case t.CA != "":
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(t.CA)) {
			return nil, fmt.Errorf("%w: tls: ca: no PEM certificate", errHostRequest)
		}
		cfg.RootCAs = pool
	}
	if t.cert != nil {
		cfg.Certificates = []tls.Certificate{*t.cert}
	}
	return cfg, nil
}

// clientCert checks the client certificate t names, for a dial to
// hostport: both fields set, of an instance the plugin runs, which grants
// hostport and has both secrets set. It sets t.cert, or returns why the
// dial is refused, naming fields only, never a value.
func (p *plugin) clientCert(t *dialTLS, hostport string) string {
	if t == nil || t.ClientCert == "" && t.ClientKey == "" {
		return ""
	}
	if t.ClientCert == "" || t.ClientKey == "" || t.Instance == "" {
		return "a client certificate needs instance, client_cert and client_key"
	}
	i := slices.IndexFunc(p.m.Instances, func(in RunInstance) bool { return in.ID == t.Instance })
	if i < 0 {
		return fmt.Sprintf("it runs no instance %q", t.Instance)
	}
	in := p.m.Instances[i]
	granted := false
	for _, h := range in.Hosts {
		if n, err := allowedHost(h); err == nil && n == hostport {
			granted = true
		}
	}
	if !granted {
		// One instance's certificate never goes to another's host.
		return fmt.Sprintf("instance %s does not grant %s: its client certificate goes only to its own hosts", t.Instance, hostport)
	}
	for _, f := range []string{t.ClientCert, t.ClientKey} {
		if !slices.Contains(in.Secrets, f) {
			return fmt.Sprintf("%q is not a secret instance %s has set", f, t.Instance)
		}
	}
	p.mu.Lock()
	sec := p.opened[t.Instance]
	p.mu.Unlock()
	pair, err := tls.X509KeyPair(pemOrBase64(sec[t.ClientCert]), pemOrBase64(sec[t.ClientKey]))
	if err != nil {
		return fmt.Sprintf("secrets %s and %s of instance %s are not a certificate and its key", t.ClientCert, t.ClientKey, t.Instance)
	}
	t.cert = &pair
	return ""
}

// pemOrBase64 is s as PEM: s itself, or what it decodes to when it is the
// base64 of PEM, as a talosconfig or a kubeconfig holds a certificate.
func pemOrBase64(s string) []byte {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "-----") {
		if b, err := base64.StdEncoding.DecodeString(s); err == nil {
			return b
		}
	}
	return []byte(s)
}

// connLimit is the most connections the plugin may hold at once: maxConns
// for each of its instances, at most maxConnsTotal.
func (p *plugin) connLimit() int {
	return min(maxConns*max(1, len(p.m.Instances)), maxConnsTotal)
}

// connTable holds the connections of one run of a plugin's module: they
// end with it.
type connTable struct {
	p      *plugin
	ctx    context.Context
	events chan<- []byte
	now    func() time.Time

	mu     sync.Mutex
	next   int
	conns  map[int]*hostConn
	closed bool
	wg     sync.WaitGroup

	// readStart, reads, writeStart and writes count raw calls.
	readStart, writeStart time.Time
	reads, writes         int
}

func newConnTable(ctx context.Context, p *plugin, events chan<- []byte) *connTable {
	return &connTable{p: p, ctx: ctx, events: events, now: p.now, conns: map[int]*hostConn{}}
}

// hostConn is one connection.
type hostConn struct {
	id       int
	function string
	host     string
	// static is a host only the manifest grants: its dial is checked by
	// the address it reaches.
	static bool
	mode   string
	t      *connTable

	mu     sync.Mutex
	c      net.Conn
	in     []byte
	armed  bool
	eof    bool
	err    error
	out    []byte
	closed bool
	// room wakes the reader once the plugin read a full buffer; queued
	// the writer once the plugin queued bytes.
	room, queued chan struct{}
	opened       time.Time
	lastUse      time.Time
	bytesIn      int64
	bytesOt      int64
	cancel       context.CancelFunc
}

// event sends an io event to the plugin, unless its run ended.
func (t *connTable) event(m message) {
	m.Type = typeIO
	select {
	case t.events <- line(m):
	case <-t.ctx.Done():
	}
}

// open starts a dial of hostport with tlsc, if any: the plugin gets an
// open or an error event.
func (t *connTable) open(function, hostport string, static bool, tlsc *dialTLS) (int, error) {
	host, _, _ := net.SplitHostPort(hostport)
	var cfg *tls.Config
	if tlsc != nil {
		var err error
		if cfg, err = tlsc.config(host); err != nil {
			return 0, err
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return 0, ErrUnavailable
	}
	if limit := t.p.connLimit(); len(t.conns) >= limit {
		return 0, fmt.Errorf("net: %d connections open already", limit)
	}
	t.next++
	ctx, cancel := context.WithCancel(t.ctx)
	now := t.now()
	hc := &hostConn{
		id: t.next, function: function, host: hostport, static: static, mode: tlsc.mode(), t: t, armed: true, room: make(chan struct{}, 1), queued: make(chan struct{}, 1),
		opened: now, lastUse: now, cancel: cancel,
	}
	t.conns[hc.id] = hc
	t.wg.Go(func() { hc.run(ctx, cfg) })
	return hc.id, nil
}

// run dials, then reads ahead and writes what is queued until the
// connection ends.
func (hc *hostConn) run(ctx context.Context, cfg *tls.Config) {
	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	var (
		c   net.Conn
		err error
	)
	d := hc.t.p.dialer(hc.static, 0)
	if cfg != nil {
		c, err = (&tls.Dialer{NetDialer: d, Config: cfg}).DialContext(dctx, "tcp", hc.host)
	} else {
		c, err = d.DialContext(dctx, "tcp", hc.host)
	}
	cancel()
	if errors.Is(err, errDialRefused) {
		hc.t.p.auditRefused(ctx, hc.function, hc.host, unwrapOp(err))
	}
	if err != nil {
		hc.fail(fmt.Errorf("dial %s: %w", hc.host, unwrapOp(err)))
		return
	}
	alpn := ""
	if tc, ok := c.(*tls.Conn); ok {
		alpn = tc.ConnectionState().NegotiatedProtocol
	}
	hc.mu.Lock()
	if hc.closed {
		hc.mu.Unlock()
		_ = c.Close()
		return
	}
	hc.c = c
	hc.mu.Unlock()
	// Closing c ends the reader and the writer.
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	hc.t.event(message{Conn: hc.id, Event: ioOpen, ALPN: alpn})
	var wg sync.WaitGroup
	readEnded := make(chan struct{})
	wg.Go(func() { hc.writer(ctx, c, readEnded) })
	hc.reader(ctx, c)
	close(readEnded)
	wg.Wait()
}

// unwrapOp drops the address a net.OpError repeats.
func unwrapOp(err error) error {
	var op *net.OpError
	if errors.As(err, &op) && op.Err != nil {
		return op.Err
	}
	return err
}

// reader reads c ahead into the buffer, connBuffer at most, at connRate at
// most, and tells the plugin when there is something to read.
func (hc *hostConn) reader(ctx context.Context, c net.Conn) {
	buf := make([]byte, 32<<10)
	var bucket rateBucket
	for {
		hc.mu.Lock()
		room := connBuffer - len(hc.in)
		hc.mu.Unlock()
		if room <= 0 {
			// Full: the plugin reads, and wakes the reader.
			select {
			case <-hc.room:
				continue
			case <-ctx.Done():
				return
			}
		}
		n, err := c.Read(buf[:min(room, len(buf))])
		if n > 0 {
			hc.mu.Lock()
			signal := len(hc.in) == 0 && hc.armed
			hc.in = append(hc.in, buf[:n]...)
			hc.bytesIn += int64(n)
			hc.lastUse = hc.t.now()
			if signal {
				hc.armed = false
			}
			hc.mu.Unlock()
			if signal {
				hc.t.event(message{Conn: hc.id, Event: ioReadable})
			}
			bucket.take(ctx, n)
		}
		if err != nil {
			hc.mu.Lock()
			ended := hc.closed
			hc.mu.Unlock()
			if ended || ctx.Err() != nil {
				// The hub closed it: no event.
				return
			}
			if !errors.Is(err, io.EOF) {
				// A reset, or a TLS stream cut short, is no clean end.
				hc.fail(fmt.Errorf("read: %w", unwrapOp(err)))
				return
			}
			hc.mu.Lock()
			hc.eof = true
			hc.mu.Unlock()
			hc.t.event(message{Conn: hc.id, Event: ioEOF})
			return
		}
	}
}

// writer writes what the plugin queued to c, at connRate at most.
//
// A write fails once the peer reset the connection, and what the peer sent
// before the reset says why: in TLS 1.3 the client's handshake ends before
// the server checked its certificate, so a server refusing it sends its
// alert (tls: unknown certificate authority) after the open event, and
// then resets the connection under the plugin's first writes (#531). The
// reader reads that alert: a failed write waits for the reader to end,
// writeErrGrace at most, so that its error, the reason, comes first.
func (hc *hostConn) writer(ctx context.Context, c net.Conn, readEnded <-chan struct{}) {
	var bucket rateBucket
	for {
		hc.mu.Lock()
		b := hc.out
		hc.out = nil
		hc.mu.Unlock()
		if len(b) == 0 {
			select {
			case <-hc.queued:
				continue
			case <-ctx.Done():
				return
			}
		}
		for len(b) > 0 {
			n := min(len(b), 32<<10)
			bucket.take(ctx, n)
			if _, err := c.Write(b[:n]); err != nil {
				t := time.NewTimer(writeErrGrace)
				select {
				case <-readEnded:
				case <-t.C:
				case <-ctx.Done():
				}
				t.Stop()
				// The reader's error, if any, came first: this one is no
				// news then.
				if ctx.Err() == nil {
					hc.fail(fmt.Errorf("write: %w", unwrapOp(err)))
				}
				return
			}
			b = b[n:]
			hc.mu.Lock()
			hc.bytesOt += int64(n)
			hc.lastUse = hc.t.now()
			hc.mu.Unlock()
		}
	}
}

// fail ends hc with err: the plugin gets an error event.
func (hc *hostConn) fail(err error) {
	hc.mu.Lock()
	first := hc.err == nil && !hc.closed
	if first {
		hc.err = err
	}
	hc.mu.Unlock()
	if first {
		hc.t.event(message{Conn: hc.id, Event: ioError, Error: truncate(err.Error(), 256)})
		hc.cancel()
	}
}

// poke wakes whoever waits on ch, if anyone does.
func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// rateBucket keeps a direction of a connection under connRate.
type rateBucket struct {
	start time.Time
	n     int
}

// take counts n bytes, waiting first if the second's budget is spent.
func (b *rateBucket) take(ctx context.Context, n int) {
	now := time.Now()
	if now.Sub(b.start) >= time.Second {
		b.start, b.n = now, 0
	}
	b.n += n
	if b.n <= connRate {
		return
	}
	t := time.NewTimer(time.Second - now.Sub(b.start))
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
	b.start, b.n = time.Now(), n
}

// rawCall counts a net.read or net.write call: false once the plugin made
// more than maxRawCalls of them in a second.
func (t *connTable) rawCall(write bool) bool {
	now := t.now()
	start, count := &t.readStart, &t.reads
	if write {
		start, count = &t.writeStart, &t.writes
	}
	if now.Sub(*start) >= time.Second {
		*start, *count = now, 0
	}
	*count++
	limit := maxRawCalls
	if t.p.o.rawCalls > 0 {
		limit = t.p.o.rawCalls
	}
	return *count <= limit
}

func (t *connTable) get(id int) *hostConn {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conns[id]
}

// read copies what conn id buffered into dst: the count, 0 when nothing
// waits (the plugin then gets a readable event once something does), or
// rawEOF, rawFailed, rawUnknown. It never blocks.
func (t *connTable) read(id int, dst []byte) int32 {
	hc := t.get(id)
	if hc == nil {
		return rawUnknown
	}
	hc.mu.Lock()
	defer hc.mu.Unlock()
	if len(hc.in) == 0 {
		hc.armed = true
		switch {
		case hc.err != nil:
			return rawFailed
		case hc.eof:
			return rawEOF
		}
		return 0
	}
	full := len(hc.in) >= connBuffer
	n := copy(dst, hc.in)
	hc.in = hc.in[n:]
	if len(hc.in) == 0 {
		hc.in = nil
	}
	hc.lastUse = t.now()
	if full {
		poke(hc.room)
	}
	return int32(n) //nolint:gosec // at most connBuffer
}

// write queues src on conn id: the count queued, rawBusy if connBuffer
// bytes wait already, or rawFailed, rawUnknown. It never blocks.
func (t *connTable) write(id int, src []byte) int32 {
	hc := t.get(id)
	if hc == nil {
		return rawUnknown
	}
	hc.mu.Lock()
	defer hc.mu.Unlock()
	if hc.err != nil || hc.closed {
		return rawFailed
	}
	n := min(len(src), connBuffer-len(hc.out))
	if n <= 0 && len(src) > 0 {
		return rawBusy
	}
	hc.out = append(hc.out, src[:n]...)
	hc.lastUse = t.now()
	poke(hc.queued)
	return int32(n) //nolint:gosec // at most connBuffer
}

// close ends conn id, for reason, and audits what went through it.
func (t *connTable) close(id int, reason string) error {
	t.mu.Lock()
	hc := t.conns[id]
	delete(t.conns, id)
	t.mu.Unlock()
	if hc == nil {
		return fmt.Errorf("%w: net.close: no connection %d", errHostRequest, id)
	}
	hc.end(reason)
	return nil
}

// end closes hc and audits it: host, duration and bytes, never what went
// through.
func (hc *hostConn) end(reason string) {
	hc.mu.Lock()
	if hc.closed {
		hc.mu.Unlock()
		return
	}
	hc.closed = true
	if hc.err != nil && reason == "" {
		reason = hc.err.Error()
	}
	c := hc.c
	scrub := hc.t.p.scrubber()
	detail := map[string]any{
		"plugin": hc.t.p.m.Name, "version": hc.t.p.m.Version, "function": hostNetClose, "conn": hc.id, "host": scrub.ScrubFold(hc.host),
		"duration_ms": hc.t.now().Sub(hc.opened).Milliseconds(), "bytes_in": hc.bytesIn, "bytes_out": hc.bytesOt,
		"reason": scrub.ScrubFold(reason),
	}
	if hc.mode != "" {
		detail["tls"] = hc.mode
	}
	hc.mu.Unlock()
	hc.cancel()
	if c != nil {
		_ = c.Close()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(hc.t.ctx), 5*time.Second)
	defer cancel()
	p := hc.t.p
	_ = p.pol.Do(ctx, policy.Request{
		ActorKind: policy.ActorHub, ActorID: actorID, Action: policy.PluginHostCall,
		Target: p.m.Name + "/" + hostNetClose, Detail: detail,
	}, func(context.Context) error { return nil })
}

// closeIdle closes the connections idle for longer than idle.
func (t *connTable) closeIdle(idle time.Duration) {
	now := t.now()
	t.mu.Lock()
	var stale []int
	for id, hc := range t.conns {
		hc.mu.Lock()
		if now.Sub(hc.lastUse) > idle {
			stale = append(stale, id)
		}
		hc.mu.Unlock()
	}
	t.mu.Unlock()
	for _, id := range stale {
		if hc := t.get(id); hc != nil {
			hc.t.event(message{Conn: id, Event: ioError, Error: "idle for longer than " + idle.String()})
		}
		_ = t.close(id, "idle")
	}
}

// closeAll ends every connection, once the run ended, and waits for their
// goroutines.
func (t *connTable) closeAll() {
	t.mu.Lock()
	t.closed = true
	list := make([]*hostConn, 0, len(t.conns))
	for _, hc := range t.conns {
		list = append(list, hc)
	}
	t.conns = map[int]*hostConn{}
	t.mu.Unlock()
	for _, hc := range list {
		hc.end("the plugin stopped")
	}
	t.wg.Wait()
}

// closeRequest is net.close's request.
type closeRequest struct {
	Conn int `json:"conn"`
}

// parseDial checks a dial's request: the host:port it goes to, normalized,
// and how its TLS is done.
func parseDial(name string, req []byte) (dialRequest, string, error) {
	var dr dialRequest
	if err := json.Unmarshal(req, &dr); err != nil {
		return dialRequest{}, "", fmt.Errorf("%w: %s: %w", errHostRequest, name, err)
	}
	hostport, err := allowedHost(strings.TrimSpace(dr.Addr))
	if err != nil {
		return dialRequest{}, "", fmt.Errorf("%w: %s: addr %w", errHostRequest, name, err)
	}
	if name == hostTLSDial && dr.TLS == nil {
		dr.TLS = &dialTLS{}
	}
	if name == hostNetDial && dr.TLS != nil {
		return dialRequest{}, "", fmt.Errorf("%w: net.dial takes no tls: call tls.dial", errHostRequest)
	}
	return dr, hostport, nil
}

// janitor closes idle connections until the run ends.
func (t *connTable) janitor(idle time.Duration) {
	tick := time.NewTicker(min(idle/4, time.Minute))
	defer tick.Stop()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-tick.C:
			t.closeIdle(idle)
		}
	}
}
