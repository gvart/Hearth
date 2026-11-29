// SPDX-License-Identifier: Apache-2.0

//go:build wasip1

package sdk

import (
	"context"
	"fmt"
	"net"
	"unsafe"
)

// The hub's net.read and net.write (docs/plugins.md, Protocol 2): read
// copies up to capacity bytes the hub read ahead of conn into buf, and
// never blocks; write queues n bytes of buf on conn.
//
//go:wasmimport hearth read
func hostRead(conn int32, buf unsafe.Pointer, capacity uint32) int32

//go:wasmimport hearth write
func hostWrite(conn int32, buf unsafe.Pointer, n uint32) int32

func rawRead(id int, b []byte) int32 {
	return hostRead(int32(id), unsafe.Pointer(unsafe.SliceData(b)), uint32(len(b))) //nolint:gosec // ids and lengths the hub bounds
}

func rawWrite(id int, b []byte) int32 {
	return hostWrite(int32(id), unsafe.Pointer(unsafe.SliceData(b)), uint32(len(b))) //nolint:gosec // ids and lengths the hub bounds
}

func closeHostConn(id int) error {
	return call("net.close", map[string]int{"conn": id}, nil)
}

// dial asks the hub to dial addr, and waits for its open event.
func (p *Plugin) dial(ctx context.Context, addr string, cfg *TLSConfig) (net.Conn, error) {
	if p.protocol() < 2 {
		return nil, ErrNoProtocol2
	}
	name, req := "net.dial", map[string]any{"addr": addr}
	if cfg != nil {
		name, req["tls"] = "tls.dial", cfg
	}
	var r struct {
		Conn int `json:"conn"`
	}
	if err := call(name, req, &r); err != nil {
		return nil, err
	}
	if r.Conn <= 0 {
		return nil, fmt.Errorf("sdk: %s: no connection", name)
	}
	// Added before this goroutine waits, so no event of it is missed: the
	// loop that reads them runs only once every goroutine waits.
	c := newHostConn(r.Conn, addr, &p.conns)
	p.conns.add(c)
	if err := c.waitOpen(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

func (r *connRouter) add(c *hostConn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[int]*hostConn{}
	}
	r.m[c.id] = c
}

func newHostConn(id int, addr string, r *connRouter) *hostConn {
	return &hostConn{id: id, addr: addr, router: r, opened: make(chan struct{}), signal: make(chan struct{}, 1)}
}

// waitOpen waits for the hub's dial.
func (c *hostConn) waitOpen(ctx context.Context) error {
	select {
	case <-c.opened:
	case <-ctx.Done():
		_ = c.Close()
		return fmt.Errorf("sdk: dial %s: %w", c.addr, ctx.Err())
	}
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	if err != nil {
		_ = c.Close()
	}
	return err
}
