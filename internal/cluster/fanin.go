// SPDX-License-Identifier: AGPL-3.0-only

package cluster

import (
	"errors"
	"net"
	"sync"
	"time"
)

// FanIn is a net.Listener of the connections of several listeners: the
// cluster port on the LAN and, once the hub is on its tailnet, the same
// port there (docs/tailscale.md). The membership wraps it in the cluster's
// mutual TLS like any listener, so a connection from either is
// authenticated the same way: neither is trusted for where it comes from.
type FanIn struct {
	first net.Listener
	conns chan net.Conn

	mu     sync.Mutex
	lns    []net.Listener
	closed bool
	done   chan struct{}
	wg     sync.WaitGroup
}

var _ net.Listener = (*FanIn)(nil)

// NewFanIn accepts the connections of ln, and of those Add adds later. Its
// address is ln's.
func NewFanIn(ln net.Listener) *FanIn {
	f := &FanIn{first: ln, conns: make(chan net.Conn), done: make(chan struct{})}
	_ = f.Add(ln)
	return f
}

// Add accepts ln's connections too, until the FanIn is closed, which closes
// ln. Adding to a closed FanIn closes ln and fails.
func (f *FanIn) Add(ln net.Listener) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		_ = ln.Close()
		return net.ErrClosed
	}
	f.lns = append(f.lns, ln)
	f.wg.Go(func() { f.accept(ln) })
	return nil
}

// accept hands ln's connections to Accept until ln is closed or the FanIn
// is. Another accept error (a moment out of file descriptors) is retried
// 50 ms later, as the gossip's own accept loop does. A listener closed on
// its own ends alone: the others go on.
func (f *FanIn) accept(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-f.done:
				return
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		select {
		case f.conns <- c:
		case <-f.done:
			_ = c.Close()
			return
		}
	}
}

// Accept returns the next connection of any of the listeners.
func (f *FanIn) Accept() (net.Conn, error) {
	select {
	case c := <-f.conns:
		return c, nil
	case <-f.done:
		return nil, net.ErrClosed
	}
}

// Close closes every listener and waits for their accept loops.
func (f *FanIn) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	close(f.done)
	var errs []error
	for _, ln := range f.lns {
		if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	f.mu.Unlock()
	f.wg.Wait()
	return errors.Join(errs...)
}

// Addr is the address of the first listener.
func (f *FanIn) Addr() net.Addr { return f.first.Addr() }
