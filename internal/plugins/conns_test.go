// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"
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

// resetConn is a TCP connection its peer reset.
func resetConn(t *testing.T) net.Conn {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_ = c.(*net.TCPConn).SetLinger(0)
		_ = c.Close()
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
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
