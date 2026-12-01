// SPDX-License-Identifier: Apache-2.0

package sdk

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// TLSConfig is how DialTLS checks the server. With none of CA and
// Fingerprint set, the system's roots check it.
type TLSConfig struct {
	// ServerName is the name the certificate must hold; empty is the
	// address's host.
	ServerName string `json:"server_name,omitempty"`
	// ALPN are the protocols offered, such as h2; ALPN(conn) says which
	// the server chose.
	ALPN []string `json:"alpn,omitempty"`
	// CA is PEM: the roots that check the server instead of the system's.
	CA string `json:"ca,omitempty"`
	// Fingerprint pins the server's certificate by its SHA-256, in hex.
	Fingerprint string `json:"fingerprint,omitempty"`
	// ClientCert and ClientKey name the secret settings fields of
	// instance Instance that hold a client certificate and its key (PEM,
	// or the base64 of PEM, as a talosconfig or a kubeconfig holds them):
	// the handshake presents that certificate. Set both or neither. In a
	// WASM plugin the hub reads the two secrets itself and presents them
	// only to a host that instance's settings grant: the plugin names the
	// fields, never sends a key.
	Instance   string `json:"instance,omitempty"`
	ClientCert string `json:"client_cert,omitempty"`
	ClientKey  string `json:"client_key,omitempty"`
}

// Dial opens a TCP connection to addr, host:port (protocol 2). In a WASM
// plugin the hub dials it, if the manifest's net grants, or a grant of one
// of its instances' settings, allow addr: the dial is decided and audited,
// and the connection carries at most 8 MiB a second each way. In an exec
// plugin it is a plain dial. Reads wait for the hub without holding up the
// plugin's other work: pings and commands are answered meanwhile.
func (p *Plugin) Dial(ctx context.Context, addr string) (net.Conn, error) {
	return p.dial(ctx, addr, nil)
}

// DialTLS opens a TLS connection to addr (protocol 2), checked as cfg
// says. In a WASM plugin the hub does the handshake: the module sees plain
// bytes, and never a key.
func (p *Plugin) DialTLS(ctx context.Context, addr string, cfg TLSConfig) (net.Conn, error) {
	return p.dial(ctx, addr, &cfg)
}

// ALPN is the protocol the server of c, a connection of DialTLS, chose:
// empty if none.
func ALPN(c net.Conn) string {
	switch t := c.(type) {
	case *tls.Conn:
		return t.ConnectionState().NegotiatedProtocol
	case *hostConn:
		return t.alpn
	}
	return ""
}

// yieldEvery and yieldFor: Go on WASM has no preemption, so the loop that
// answers the hub runs only when every other goroutine waits. Parking for
// yieldFor at most every yieldEvery lets it answer pings on time
// (plugin-ecosystem.md §3, Spike results).
const (
	yieldEvery = 2 * time.Millisecond
	yieldFor   = 100 * time.Microsecond
)

var lastYield atomic.Int64

// Yield lets the plugin answer the hub: a loop that works for long without
// reading a connection calls it often, such as once per item it decodes.
// It parks for 100 µs, at most once every 2 ms, and returns at once
// otherwise. Connections of Dial yield in Read on their own.
func Yield() {
	now := time.Now().UnixNano()
	if now-lastYield.Load() < int64(yieldEvery) {
		return
	}
	time.Sleep(yieldFor)
	lastYield.Store(time.Now().UnixNano())
}

// connRouter holds the connections the hub dialled for the plugin, and
// hands each its io events.
type connRouter struct {
	mu sync.Mutex
	m  map[int]*hostConn
}

func (r *connRouter) remove(id int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.m, id)
}

// event hands an io event to its connection.
func (r *connRouter) event(m message) {
	r.mu.Lock()
	c := r.m[m.Conn]
	r.mu.Unlock()
	if c != nil {
		c.event(m)
	}
}

// closeAll ends every connection, once Serve returns.
func (r *connRouter) closeAll() {
	r.mu.Lock()
	list := r.m
	r.m = nil
	r.mu.Unlock()
	for _, c := range list {
		c.end(net.ErrClosed)
	}
}

// Results of the hub's net.read and net.write besides a count.
const (
	rawUnknown = -1
	rawEOF     = -2
	rawFailed  = -3
	rawBusy    = -4
)

// readAhead is how much a Read asks the hub for at once.
const readAhead = 64 << 10

// hostConn is a connection the hub holds for a WASM plugin: a net.Conn.
// Like a net.Conn, it takes one Read at a time.
type hostConn struct {
	id     int
	addr   string
	router *connRouter

	opened chan struct{}
	// signal wakes a Read waiting for the hub.
	signal chan struct{}

	// ahead is what a raw read took beyond what its Read asked for: reads
	// go to the hub in readAhead chunks, whatever the caller's buffer.
	ahead []byte
	chunk []byte

	mu       sync.Mutex
	alpn     string
	err      error
	open     bool
	closed   bool
	readDL   time.Time
	writeDL  time.Time
	closeOne sync.Once
}

// event applies an io event: open, readable, eof or error.
func (c *hostConn) event(m message) {
	switch m.Event {
	case "open":
		c.mu.Lock()
		if !c.open {
			c.open, c.alpn = true, m.ALPN
			close(c.opened)
		}
		c.mu.Unlock()
	case "error":
		c.end(fmt.Errorf("sdk: connection to %s: %s", c.addr, m.Error))
	}
	c.wake()
}

func (c *hostConn) wake() {
	select {
	case c.signal <- struct{}{}:
	default:
	}
}

// end fails c with err: a Read or a Write returns it from now on.
func (c *hostConn) end(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	if !c.open {
		c.open = true
		close(c.opened)
	}
	c.mu.Unlock()
	c.wake()
}

// wait waits for the hub to signal c, until deadline if set.
func (c *hostConn) wait(deadline time.Time) error {
	if deadline.IsZero() {
		<-c.signal
		return nil
	}
	d := time.Until(deadline)
	if d <= 0 {
		return os.ErrDeadlineExceeded
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-c.signal:
		return nil
	case <-t.C:
		return os.ErrDeadlineExceeded
	}
}

// Read implements net.Conn: it copies what the hub read ahead, and waits
// for the hub's readable event when there is nothing yet.
func (c *hostConn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if len(c.ahead) > 0 {
		n := copy(b, c.ahead)
		c.ahead = c.ahead[n:]
		return n, nil
	}
	if c.chunk == nil {
		c.chunk = make([]byte, readAhead)
	}
	for {
		c.mu.Lock()
		closed, dl := c.closed, c.readDL
		c.mu.Unlock()
		if closed {
			return 0, net.ErrClosed
		}
		n := rawRead(c.id, c.chunk)
		switch {
		case n > 0:
			got := copy(b, c.chunk[:n])
			c.ahead = c.chunk[got:n]
			Yield()
			return got, nil
		case n == rawBusy:
			// Over the hub's calls a second: a moment, and again.
			time.Sleep(time.Millisecond)
			continue
		case n == rawEOF:
			return 0, io.EOF
		case n == rawFailed, n == rawUnknown:
			return 0, c.failure()
		}
		if err := c.wait(dl); err != nil {
			return 0, err
		}
	}
}

// failure is why c failed.
func (c *hostConn) failure() error {
	// The hub's error event, which says why, may still be on its way: such
	// as a TLS 1.3 server refusing the client certificate after the
	// handshake.
	deadline := time.Now().Add(failureWait)
	for {
		c.mu.Lock()
		err := c.err
		c.mu.Unlock()
		if err != nil {
			return err
		}
		if c.wait(deadline) != nil {
			return fmt.Errorf("sdk: connection to %s failed", c.addr)
		}
	}
}

// failureWait is how long a failed connection waits for the hub to say
// why.
const failureWait = 200 * time.Millisecond

// Write implements net.Conn: the hub queues what it takes at once; when it
// has as much as it takes queued, Write waits a moment and tries again.
func (c *hostConn) Write(b []byte) (int, error) {
	done := 0
	for done < len(b) {
		c.mu.Lock()
		closed, dl := c.closed, c.writeDL
		c.mu.Unlock()
		if closed {
			return done, net.ErrClosed
		}
		n := rawWrite(c.id, b[done:])
		switch {
		case n > 0:
			done += int(n)
			continue
		case n == rawBusy:
			if !dl.IsZero() && time.Now().After(dl) {
				return done, os.ErrDeadlineExceeded
			}
			time.Sleep(time.Millisecond)
			continue
		}
		return done, c.failure()
	}
	Yield()
	return done, nil
}

// Close implements net.Conn.
func (c *hostConn) Close() error {
	var err error
	c.closeOne.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		c.router.remove(c.id)
		err = closeHostConn(c.id)
		c.wake()
	})
	return err
}

// hostAddr is the address of a connection the hub holds.
type hostAddr string

func (a hostAddr) Network() string { return "tcp" }
func (a hostAddr) String() string  { return string(a) }

// LocalAddr implements net.Conn: the hub's end is not the plugin's to know.
func (c *hostConn) LocalAddr() net.Addr { return hostAddr("hub") }

// RemoteAddr implements net.Conn: the address dialled.
func (c *hostConn) RemoteAddr() net.Addr { return hostAddr(c.addr) }

// SetDeadline implements net.Conn.
func (c *hostConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDL, c.writeDL = t, t
	c.mu.Unlock()
	c.wake()
	return nil
}

// SetReadDeadline implements net.Conn.
func (c *hostConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDL = t
	c.mu.Unlock()
	c.wake()
	return nil
}

// SetWriteDeadline implements net.Conn.
func (c *hostConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDL = t
	c.mu.Unlock()
	return nil
}

// ErrNoProtocol2 is a Dial in a session of protocol 1: the plugin's
// manifest must be of format 2.
var ErrNoProtocol2 = errors.New("sdk: connections need protocol 2: a manifest of format 2")
