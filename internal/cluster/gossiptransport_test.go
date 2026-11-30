// SPDX-License-Identifier: AGPL-3.0-only

package cluster

import (
	"crypto/tls"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/pki"
)

func newTestGossipTransport(t *testing.T, ca *pki.CA, id string) *gossipTransport {
	t.Helper()
	cert := hubCert(t, ca, id)
	tr, err := newGossipTransport(t.Context(), nil, "127.0.0.1:0", "", func() *tls.Certificate { return &cert },
		ca, nil, nil, time.Second, testLogger(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Shutdown() })
	return tr
}

// TestGossipTransportShutdownDeliversQueuedPackets: the packets queued
// before Shutdown reach the peer. A leave's last packets, the metadata that
// says the member leaves and its own dead message, are queued just before
// memberlist shuts the transport down: dropped, the other members took the
// leave for a crash and listed the member dead instead of left.
func TestGossipTransportShutdownDeliversQueuedPackets(t *testing.T) {
	ca := newTestCA(t)
	a, b := newTestGossipTransport(t, ca, "a"), newTestGossipTransport(t, ca, "b")
	bAddr := b.stream.Addr().String()

	const n = 10
	for i := range n {
		if _, err := a.WriteTo(fmt.Appendf(nil, "packet %d", i), bAddr); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Shutdown(); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		select {
		case p := <-b.PacketCh():
			if want := fmt.Sprintf("packet %d", i); string(p.Buf) != want {
				t.Fatalf("b got %q, want %q", p.Buf, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("b got %d of the %d packets queued before a shut down", i, n)
		}
	}
}

// TestGossipTransportClosedStreamTracksNoDial: a dial whose handshake ends
// once the stream's connections are closed (Shutdown) is closed, not tracked
// and left open past the stop, where it held a push up to its timeout.
func TestGossipTransportClosedStreamTracksNoDial(t *testing.T) {
	ca := newTestCA(t)
	a, b := newTestGossipTransport(t, ca, "a"), newTestGossipTransport(t, ca, "b")
	a.stream.closeAll()
	if c, err := a.stream.Dial(t.Context(), b.stream.Addr().String(), time.Second); !errors.Is(err, errStreamClosed) {
		if c != nil {
			_ = c.Close()
		}
		t.Fatalf("Dial after closeAll = %v, want %v", err, errStreamClosed)
	}
	a.stream.mu.Lock()
	defer a.stream.mu.Unlock()
	if n := len(a.stream.conns); n != 0 {
		t.Errorf("a tracks %d connections after closeAll, want none", n)
	}
}

// TestGossipTransportShutdownDoesNotWaitForASilentPeer: delivering what is
// queued at Shutdown is bounded: a peer that accepts connections but never
// answers the handshake does not hold the stop up (#342).
func TestGossipTransportShutdownDoesNotWaitForASilentPeer(t *testing.T) {
	ca := newTestCA(t)
	a := newTestGossipTransport(t, ca, "a")
	silent := blackhole(t)
	if _, err := a.WriteTo([]byte("packet"), silent); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := a.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > gossipFlushTimeout+2*time.Second {
		t.Errorf("Shutdown took %v with a silent peer, want about %v at most", d, gossipFlushTimeout)
	}
}
