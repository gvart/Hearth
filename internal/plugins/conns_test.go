// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/tetratelabs/wazero/api"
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
