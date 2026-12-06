// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/gvart/hearth/internal/pki"
	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
	"github.com/gvart/hearth/internal/proto/hearth/agent/v1/agentv1connect"
	"github.com/gvart/hearth/internal/store"
)

// revokeFixture is an AgentStream with the certificate recheck wired as
// NewHandler wires it, served over h2c. Each client stands in for
// requireClientCert by putting a device ID and certificate serial into the
// request context.
type revokeFixture struct {
	st     *store.Store
	reg    *Registry
	as     *AgentStream
	h      http.Handler
	events <-chan Event
	// chains are the verified client certificate chains open puts into
	// the request context, by device ID; none by default.
	chains map[string][]*x509.Certificate
}

// newRevokeFixture enrolls dev-1 (serial 0a) and dev-2 (serial 0b).
func newRevokeFixture(t *testing.T) *revokeFixture {
	t.Helper()
	st := newTestStore(t)
	for id, serial := range map[string]string{"dev-1": "0a", "dev-2": "0b"} {
		enrollDevice(t, st, id)
		if err := st.Certs().Create(t.Context(), serial, id); err != nil {
			t.Fatal(err)
		}
	}
	log := slog.New(slog.DiscardHandler)
	reg := NewRegistry(RegistryConfig{Store: st, Log: log})
	lead := &fakeLeadership{}
	lead.leader.Store(true)
	as := NewAgentStream(log, time.Second, reg)
	as.leadership = lead
	as.certs = st.Certs()
	_, h := agentv1connect.NewAgentServiceHandler(as)
	events, unsubscribe := reg.Subscribe()
	t.Cleanup(unsubscribe)
	return &revokeFixture{st: st, reg: reg, as: as, h: abortableStream(h), events: events}
}

// open starts a stream authenticated as deviceID with serial and returns it
// once the hub has welcomed it and recorded one heartbeat.
func (f *revokeFixture) open(ctx context.Context, t *testing.T, deviceID, serial string) *connect.BidiStreamForClient[agentv1.AgentMessage, agentv1.HubMessage] {
	t.Helper()
	return f.openHello(ctx, t, deviceID, serial, hello(ProtocolMajor))
}

// openHello is open with the agent saying h.
func (f *revokeFixture) openHello(ctx context.Context, t *testing.T, deviceID, serial string,
	h *agentv1.AgentMessage,
) *connect.BidiStreamForClient[agentv1.AgentMessage, agentv1.HubMessage] {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(withDeviceID(r.Context(), deviceID), serialKey{}, serial)
		if chain := f.chains[deviceID]; chain != nil {
			ctx = context.WithValue(ctx, chainKey{}, chain)
		}
		f.h.ServeHTTP(w, r.WithContext(ctx))
	}))
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	tr := &http.Transport{Protocols: new(http.Protocols)}
	tr.Protocols.SetUnencryptedHTTP2(true)
	t.Cleanup(tr.CloseIdleConnections)

	stream := agentv1connect.NewAgentServiceClient(&http.Client{Transport: tr}, srv.URL).Connect(ctx)
	if err := stream.Send(h); err != nil {
		t.Fatalf("%s: send hello: %v", deviceID, err)
	}
	// Hang up before the server closes, so a stream the hub kept open does
	// not hold up the test.
	t.Cleanup(func() { _ = stream.CloseRequest() })
	if msg, err := stream.Receive(); err != nil || msg.GetWelcome() == nil {
		t.Fatalf("%s: want Welcome, got %v, %v", deviceID, msg, err)
	}
	return stream
}

// isRevoked reports whether err is Unauthenticated with the
// CertificateRevoked detail.
func isRevoked(err error) bool {
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeUnauthenticated {
		return false
	}
	for _, d := range ce.Details() {
		if v, err := d.Value(); err == nil {
			if _, ok := v.(*agentv1.CertificateRevoked); ok {
				return true
			}
		}
	}
	return false
}

// assertStreaming checks the hub still accepts heartbeats on stream: it ends
// the stream cleanly (EOF) only once the agent hangs up.
func assertStreaming(t *testing.T, name string, stream *connect.BidiStreamForClient[agentv1.AgentMessage, agentv1.HubMessage]) {
	t.Helper()
	if err := stream.Send(heartbeat()); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("%s: send heartbeat: %v", name, err)
	}
	if err := stream.CloseRequest(); err != nil {
		t.Fatalf("%s: close request: %v", name, err)
	}
	if _, err := stream.Receive(); !errors.Is(err, io.EOF) {
		t.Errorf("%s: stream ended with %v, want EOF (still streaming)", name, err)
	}
}

func statusOf(t *testing.T, st *store.Store, id string) string {
	t.Helper()
	d, err := st.Devices().Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d.Status
}

// offlineEvents drains the events published so far and counts device.offline
// for id.
func offlineEvents(events <-chan Event, id string) int {
	n := 0
	for {
		select {
		case e := <-events:
			if e.Type == EventDeviceOffline && e.Device.ID == id {
				n++
			}
		default:
			return n
		}
	}
}

// A heartbeat on an open stream re-checks the certificate. A revocation
// written to the store by anyone (the CLI from another process, or a write
// merged from another cluster member) ends that device's stream at its next
// heartbeat and marks it offline; another device's stream is untouched.
func TestHeartbeatRecheckEndsRevokedStream(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		serial  string // dev-1's certificate on the stream
		revoke  bool
		wantEnd func(error) bool // nil: the stream continues
	}{
		{name: "revoked", serial: "0a", revoke: true, wantEnd: isRevoked},
		{name: "unknown certificate", serial: "ff", wantEnd: func(err error) bool {
			return connect.CodeOf(err) == connect.CodeUnauthenticated && !isRevoked(err)
		}},
		{name: "not revoked", serial: "0a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			f := newRevokeFixture(t)
			dev1 := f.open(ctx, t, "dev-1", tt.serial)
			dev2 := f.open(ctx, t, "dev-2", "0b")
			if tt.revoke {
				if _, err := f.st.Certs().RevokeDevice(ctx, "dev-1", time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			if got := statusOf(t, f.st, "dev-1"); got != store.StatusOnline {
				t.Fatalf("dev-1 status before the heartbeat = %s, want online", got)
			}

			if tt.wantEnd == nil {
				assertStreaming(t, "dev-1", dev1)
				if got := statusOf(t, f.st, "dev-1"); got != store.StatusOnline {
					t.Errorf("dev-1 status = %s, want online", got)
				}
			} else {
				if err := dev1.Send(heartbeat()); err != nil && !errors.Is(err, io.EOF) {
					t.Fatalf("send heartbeat: %v", err)
				}
				ended := make(chan error, 1)
				go func() {
					_, err := dev1.Receive()
					ended <- err
				}()
				var err error
				select {
				case err = <-ended:
				case <-time.After(3 * time.Second):
					_ = dev1.CloseRequest()
					t.Fatal("dev-1 stream still open after a heartbeat with a revoked certificate")
				}
				if !tt.wantEnd(err) {
					t.Fatalf("dev-1 stream ended with %v", err)
				}
				if got := statusOf(t, f.st, "dev-1"); got != store.StatusOffline {
					t.Errorf("dev-1 status = %s, want offline", got)
				}
				if n := offlineEvents(f.events, "dev-1"); n != 1 {
					t.Errorf("device.offline events for dev-1 = %d, want 1", n)
				}
			}
			assertStreaming(t, "dev-2", dev2)
			if got := statusOf(t, f.st, "dev-2"); got != store.StatusOnline {
				t.Errorf("dev-2 status = %s, want online", got)
			}
		})
	}
}

// A revoked agent that connects while it has no open stream (it lost the
// last one to a hub restart, say) is refused, and the hub marks its device
// offline then instead of leaving the persisted online status to the sweep.
// A device that still streams here keeps its status: its stream ends, and
// marks it offline, at its next heartbeat.
func TestRevokedConnectMarksOffline(t *testing.T) {
	t.Parallel()
	for _, streaming := range []bool{false, true} {
		t.Run(map[bool]string{false: "no stream", true: "streaming"}[streaming], func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			f := newRevokeFixture(t)
			ca, err := pki.LoadOrCreateCA(t.TempDir(), time.Now())
			if err != nil {
				t.Fatal(err)
			}
			leaf := issueClientCert(t, ca, "dev-1")
			if err := f.st.Certs().Create(ctx, pki.SerialString(leaf), "dev-1"); err != nil {
				t.Fatal(err)
			}
			if streaming {
				f.open(ctx, t, "dev-1", "0a")
			} else if err := f.reg.Heartbeat(ctx, "dev-1", 0); err != nil {
				t.Fatal(err)
			}
			offlineEvents(f.events, "dev-1")
			if _, err := f.st.Certs().RevokeDevice(ctx, "dev-1", time.Now()); err != nil {
				t.Fatal(err)
			}

			h := requireClientCert(f.st.Certs(), ca, slog.New(slog.DiscardHandler), f.as.revokedConnect,
				http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a revoked certificate was let through") }))
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{leaf, ca.Cert()}}}
			h.ServeHTTP(httptest.NewRecorder(), r)

			want, wantEvents := store.StatusOffline, 1
			if streaming {
				want, wantEvents = store.StatusOnline, 0
			}
			if got := statusOf(t, f.st, "dev-1"); got != want {
				t.Errorf("dev-1 status after a revoked connect = %s, want %s", got, want)
			}
			if n := offlineEvents(f.events, "dev-1"); n != wantEvents {
				t.Errorf("device.offline events for dev-1 = %d, want %d", n, wantEvents)
			}
			if got := statusOf(t, f.st, "dev-2"); got != store.StatusUnknown {
				t.Errorf("dev-2 status = %s, want unknown (untouched)", got)
			}
		})
	}
}
