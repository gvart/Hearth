// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/gvart/hearth/internal/pki"
	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
	"github.com/gvart/hearth/internal/store"
)

type agentClient = connect.BidiStreamForClient[agentv1.AgentMessage, agentv1.HubMessage]

// gatedCerts is a certificate check that waits until the test opens it: a
// heartbeat whose store work is slow.
type gatedCerts struct {
	certChecker
	entered chan struct{}
	release chan struct{}
	open    func()
	calls   atomic.Int32
}

func newGatedCerts(next certChecker) *gatedCerts {
	g := &gatedCerts{certChecker: next, entered: make(chan struct{}, 256), release: make(chan struct{})}
	g.open = sync.OnceFunc(func() { close(g.release) })
	return g
}

func (g *gatedCerts) Check(ctx context.Context, serial, deviceID string) error {
	g.calls.Add(1)
	g.entered <- struct{}{}
	select {
	case <-g.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return g.certChecker.Check(ctx, serial, deviceID)
}

// waitEntered waits until a heartbeat is in the gate.
func (g *gatedCerts) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no heartbeat reached the certificate check")
	}
}

// shellHello is the Hello of an agent that allows a terminal and takes
// pushed ceilings.
func shellHello() *agentv1.AgentMessage {
	h := hello(ProtocolMajor)
	h.GetHello().ProtocolVersion.Minor = minCeilingConfigMinor
	h.GetHello().Ceiling = &agentv1.Ceiling{Shell: true}
	return h
}

func heartbeatUp(uptime time.Duration) *agentv1.AgentMessage {
	m := heartbeat()
	m.GetHeartbeat().Uptime = durationpb.New(uptime)
	return m
}

func shellEvent(ev *agentv1.ShellEvent) *agentv1.AgentMessage {
	return &agentv1.AgentMessage{Payload: &agentv1.AgentMessage_ShellEvent{ShellEvent: ev}}
}

func logLines(text string) *agentv1.AgentMessage {
	return &agentv1.AgentMessage{Payload: &agentv1.AgentMessage_LogLines{LogLines: &agentv1.LogLines{
		Id: "nobody-listens", Lines: []*agentv1.LogLine{{Text: text}},
	}}}
}

func send(t *testing.T, stream *agentClient, m *agentv1.AgentMessage) {
	t.Helper()
	if err := stream.Send(m); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("send: %v", err)
	}
}

// nextShellRequest reads the stream up to the next shell request.
func nextShellRequest(t *testing.T, stream *agentClient) *agentv1.ShellRequest {
	t.Helper()
	for {
		msg, err := stream.Receive()
		if err != nil {
			t.Fatalf("receive a shell request: %v", err)
		}
		if req := msg.GetShellRequest(); req != nil {
			return req
		}
	}
}

// openTestShell opens a terminal to dev-1, answering for the agent on
// stream. The hub's receive loop must take the agent's Started for it to
// open.
func openTestShell(ctx context.Context, t *testing.T, f *revokeFixture, stream *agentClient) *Shell {
	t.Helper()
	granted := grantShell(ctx, t, f.st)
	type opened struct {
		sh  *Shell
		err error
	}
	got := make(chan opened, 1)
	go func() {
		sh, err := f.as.agents.OpenShell(granted, "dev-1", 24, 80)
		got <- opened{sh, err}
	}()
	req := nextShellRequest(t, stream)
	if req.GetOpen() == nil {
		t.Fatalf("first shell request = %v, want open", req)
	}
	send(t, stream, shellEvent(&agentv1.ShellEvent{Id: req.GetId(), Event: &agentv1.ShellEvent_Started{
		Started: &agentv1.ShellStarted{Shell: "/bin/fake"},
	}}))
	select {
	case o := <-got:
		if o.err != nil {
			t.Fatalf("OpenShell = %v", o.err)
		}
		return o.sh
	case <-time.After(5 * time.Second):
		t.Fatal("the terminal did not open: the agent's Started waits behind a heartbeat")
		return nil
	}
}

// endOf receives on stream in the background until it ends.
func endOf(stream *agentClient) <-chan error {
	ended := make(chan error, 1)
	go func() {
		for {
			if _, err := stream.Receive(); err != nil {
				ended <- err
				return
			}
		}
	}()
	return ended
}

// Terminal output reaches the hub's reader while a heartbeat's store work
// is still in hand (#514).
func TestHeartbeatDoesNotHoldUpTerminalOutput(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f := newRevokeFixture(t)
	g := newGatedCerts(f.st.Certs())
	f.as.certs = g
	stream := f.openHello(ctx, t, "dev-1", "0a", shellHello())
	t.Cleanup(g.open)

	send(t, stream, heartbeat())
	g.waitEntered(t)
	sh := openTestShell(ctx, t, f, stream)
	if err := sh.Write([]byte("ls\n")); err != nil {
		t.Fatal(err)
	}
	req := nextShellRequest(t, stream)
	start := time.Now()
	send(t, stream, shellEvent(&agentv1.ShellEvent{Id: req.GetId(), Event: &agentv1.ShellEvent_Output{Output: []byte("echo:ls\n")}}))
	out, err := sh.Read(ctx)
	d := time.Since(start)
	if err != nil || string(out) != "echo:ls\n" {
		t.Fatalf("Read = %q, %v", out, err)
	}
	t.Logf("terminal output after %v, with a heartbeat in hand", d)
	if d > time.Second {
		t.Errorf("terminal output after %v, want under 1s", d)
	}
	select {
	case <-g.release:
		t.Fatal("the heartbeat was let through: the test proves nothing")
	default:
	}
	if n := g.calls.Load(); n != 1 {
		t.Errorf("certificate checks = %d, want 1 (the heartbeat still in hand)", n)
	}
}

// Heartbeats that come while one is in hand do not pile up: one waits, a
// newer one taking its place, and the latest is what is recorded.
func TestHeartbeatBacklogIsBounded(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f := newRevokeFixture(t)
	g := newGatedCerts(f.st.Certs())
	f.as.certs = g
	stream := f.openHello(ctx, t, "dev-1", "0a", shellHello())
	t.Cleanup(g.open)

	send(t, stream, heartbeatUp(time.Second))
	g.waitEntered(t)
	const backlog = 50
	for i := range backlog {
		send(t, stream, heartbeatUp(time.Duration(i+2)*time.Second))
	}
	// The receive loop took them all: a message sent after them is
	// delivered while the first is still in hand.
	openTestShell(ctx, t, f, stream)

	g.open()
	latest := time.Duration(backlog+1) * time.Second
	waitFor(t, "the latest heartbeat to be recorded", func() bool {
		d, err := f.st.Devices().Get(ctx, "dev-1")
		if err != nil || d.BootTime.IsZero() {
			return false
		}
		return absDuration(time.Since(d.BootTime)-latest) < bootTimeJitter
	})
	time.Sleep(100 * time.Millisecond)
	if n := g.calls.Load(); n != 2 {
		t.Errorf("heartbeats handled = %d, want 2: the one in hand and the latest", n)
	}
}

// ceilingWatch records, at each read of dev-1's ceiling, whether its stream
// was still attached.
type ceilingWatch struct {
	agents   *Agents
	mu       sync.Mutex
	attached []bool
}

func (c *ceilingWatch) Get(context.Context, string) (store.DeviceCeiling, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attached = append(c.attached, c.agents.Local("dev-1"))
	return store.DeviceCeiling{}, store.ErrNotFound
}

func (c *ceilingWatch) reads() []bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]bool(nil), c.attached...)
}

// An agent that hangs up while a heartbeat's store work is in hand: the
// stream ends only once that work is done, so none of it outlives the
// stream.
func TestStreamClosedWhileHeartbeatInHand(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f := newRevokeFixture(t)
	g := newGatedCerts(f.st.Certs())
	f.as.certs = g
	watch := &ceilingWatch{agents: f.as.agents}
	f.as.ceilings = watch
	stream := f.openHello(ctx, t, "dev-1", "0a", shellHello())
	t.Cleanup(g.open)
	waitFor(t, "the ceiling sync after the Welcome", func() bool { return len(watch.reads()) == 1 })
	const atWelcome = 1

	send(t, stream, heartbeatUp(time.Hour))
	g.waitEntered(t)
	if err := stream.CloseRequest(); err != nil {
		t.Fatal(err)
	}
	ended := endOf(stream)
	select {
	case err := <-ended:
		t.Fatalf("the stream ended with %v while its heartbeat was in hand", err)
	case <-time.After(200 * time.Millisecond):
	}
	g.open()
	select {
	case err := <-ended:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("the stream ended with %v, want EOF", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end once the heartbeat was done")
	}
	reads := watch.reads()
	if len(reads) <= atWelcome {
		t.Fatal("the heartbeat's ceiling sync never ran")
	}
	for i, attached := range reads {
		if !attached {
			t.Errorf("ceiling read %d ran after the stream was detached", i)
		}
	}
	d, err := f.st.Devices().Get(ctx, "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if absDuration(time.Since(d.BootTime)-time.Hour) > bootTimeJitter {
		t.Errorf("boot time %v: the heartbeat sent before the hang-up was not recorded", d.BootTime)
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(watch.reads()); n != len(reads) {
		t.Errorf("ceiling reads went on after the stream ended: %d, then %d", len(reads), n)
	}
}

// flowOutput sends log lines on stream every few ms, and a heartbeat after
// the first few, until the stream ends; it returns how it ended.
func flowOutput(t *testing.T, stream *agentClient) error {
	t.Helper()
	ended := endOf(stream)
	var deadline <-chan time.Time
	for i := 0; ; i++ {
		select {
		case err := <-ended:
			return err
		case <-deadline:
			_ = stream.CloseRequest()
			t.Fatal("the stream was still open 3s after the heartbeat")
		default:
		}
		_ = stream.Send(logLines("line"))
		if i == 10 {
			send(t, stream, heartbeat())
			deadline = time.After(3 * time.Second)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// A certificate revoked while the agent streams output still ends the
// stream at its next heartbeat, as before, with the same error, status,
// event and log.
func TestRevokedMidStreamWhileOutputFlows(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f := newRevokeFixture(t)
	logs := &syncBuffer{}
	f.as.log = slog.New(slog.NewTextHandler(logs, nil))
	stream := f.open(ctx, t, "dev-1", "0a")
	if _, err := f.st.Certs().RevokeDevice(ctx, "dev-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	offlineEvents(f.events, "dev-1")

	err := flowOutput(t, stream)
	if !isRevoked(err) {
		t.Fatalf("the stream ended with %v, want revoked", err)
	}
	if got := statusOf(t, f.st, "dev-1"); got != store.StatusOffline {
		t.Errorf("status = %s, want offline", got)
	}
	if n := offlineEvents(f.events, "dev-1"); n != 1 {
		t.Errorf("device.offline events = %d, want 1", n)
	}
	out := logs.String()
	if !strings.Contains(out, "agent stream ended: certificate revoked") {
		t.Errorf("no revocation in the log:\n%s", out)
	}
	for _, unwanted := range []string{"agent disconnected", "stopped reading", "receive from"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("the log says %q:\n%s", unwanted, out)
		}
	}
}

// A hub CA rotation that starts while the agent streams output ends the
// stream at its next heartbeat, as before.
func TestRotationMidStreamWhileOutputFlows(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f := newRevokeFixture(t)
	logs := &syncBuffer{}
	f.as.log = slog.New(slog.NewTextHandler(logs, nil))
	ca, err := pki.LoadOrCreateCA(t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f.as.ca, f.as.rotations = ca, f.st.CARotations()
	f.chains = map[string][]*x509.Certificate{"dev-1": {issueClientCert(t, ca, "dev-1"), ca.Cert()}}
	stream := f.open(ctx, t, "dev-1", "0a")

	next, err := ca.GenerateNext(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.CARotations().Start(ctx, store.CARotation{
		NewCAFP: pki.FingerprintHex(next), OldCAFP: pki.FingerprintHex(ca.Cert()),
		NewCACert: string(pki.EncodeCertPEM(next)), Pins: map[string]string{},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	err = flowOutput(t, stream)
	if connect.CodeOf(err) != connect.CodeUnavailable || !strings.Contains(err.Error(), "rotation moved") {
		t.Fatalf("the stream ended with %v, want the rotation moved on", err)
	}
	out := logs.String()
	if !strings.Contains(out, "the hub CA rotation moved on") {
		t.Errorf("no rotation in the log:\n%s", out)
	}
	for _, unwanted := range []string{"agent disconnected", "stopped reading", "receive from"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("the log says %q:\n%s", unwanted, out)
		}
	}
	if got := statusOf(t, f.st, "dev-1"); got != store.StatusOnline {
		t.Errorf("status = %s, want online: the agent reconnects at once", got)
	}
}

// The queue holds at most one heartbeat and one facts report, newer ones
// taking the older's place, in the order they first came.
func TestStreamWorkCoalesces(t *testing.T) {
	t.Parallel()
	q := newStreamWork()
	for i := range 1000 {
		q.add(work{heartbeat: &agentv1.Heartbeat{Uptime: durationpb.New(time.Duration(i) * time.Second)}})
		if i == 10 {
			q.add(work{facts: &agentv1.Hello{Hostname: "first"}})
		}
		if i == 500 {
			q.add(work{facts: &agentv1.Hello{Hostname: "second"}})
		}
	}
	jobs, closed := q.take()
	if closed || len(jobs) != 2 {
		t.Fatalf("take = %d jobs, closed %v; want 2, open", len(jobs), closed)
	}
	if got := jobs[0].heartbeat.GetUptime().AsDuration(); got != 999*time.Second {
		t.Errorf("first job: heartbeat of uptime %v, want the latest (999s)", got)
	}
	if got := jobs[1].facts.GetHostname(); got != "second" {
		t.Errorf("second job: facts %q, want the latest", got)
	}

	// No facts report gets ahead of a heartbeat that came before it.
	for _, tt := range []struct {
		name string
		add  []work
		want string // h for a heartbeat, else the facts' hostname
	}{
		{"facts, heartbeat, facts", []work{{facts: &agentv1.Hello{Hostname: "f1"}}, {heartbeat: &agentv1.Heartbeat{}}, {facts: &agentv1.Hello{Hostname: "f2"}}}, "h f2"},
		{"heartbeat, facts, heartbeat", []work{{heartbeat: &agentv1.Heartbeat{}}, {facts: &agentv1.Hello{Hostname: "f"}}, {heartbeat: &agentv1.Heartbeat{}}}, "h f"},
	} {
		q := newStreamWork()
		for _, w := range tt.add {
			q.add(w)
		}
		jobs, _ := q.take()
		var got []string
		for _, j := range jobs {
			if j.heartbeat != nil {
				got = append(got, "h")
			} else {
				got = append(got, j.facts.GetHostname())
			}
		}
		if g := strings.Join(got, " "); g != tt.want {
			t.Errorf("%s: pending %q, want %q", tt.name, g, tt.want)
		}
	}

	// The worker does what was handed over before close, and stops at the
	// first verdict.
	var did []time.Duration
	ended := 0
	q.add(work{heartbeat: &agentv1.Heartbeat{Uptime: durationpb.New(time.Second)}})
	q.add(work{facts: &agentv1.Hello{}})
	go q.run(t.Context(), func(w work) error {
		if w.facts != nil {
			return errRotationMoved
		}
		did = append(did, w.heartbeat.GetUptime().AsDuration())
		return nil
	}, func() { ended++ })
	if err := q.finish(); !errors.Is(err, errRotationMoved) {
		t.Fatalf("finish = %v, want the verdict", err)
	}
	if len(did) != 1 || ended != 1 {
		t.Errorf("did %v, ended %d times; want the heartbeat, then one end", did, ended)
	}
	if err := q.ended(); !errors.Is(err, errRotationMoved) {
		t.Errorf("ended = %v, want the verdict", err)
	}
}

// firstPass passes the first certificate check and asks next for the rest.
type firstPass struct {
	next certChecker
	n    atomic.Int32
}

func (f *firstPass) Check(ctx context.Context, serial, deviceID string) error {
	if f.n.Add(1) == 1 {
		return nil
	}
	return f.next.Check(ctx, serial, deviceID)
}

func factsNamed(name string) *agentv1.AgentMessage {
	h := shellHello().GetHello()
	h.Hostname = name
	return &agentv1.AgentMessage{Payload: &agentv1.AgentMessage_Facts{Facts: h}}
}

// Facts the agent sends after a heartbeat that ends its stream (a revoked
// certificate) are never written, however the queue coalesces them.
func TestFactsAfterRevokingHeartbeatNotWritten(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		msgs []*agentv1.AgentMessage // after the heartbeat in hand
	}{
		{"facts, heartbeat, facts", []*agentv1.AgentMessage{factsNamed("f1"), heartbeat(), factsNamed("f2")}},
		{"heartbeat, facts, heartbeat", []*agentv1.AgentMessage{heartbeat(), factsNamed("f"), heartbeat()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			f := newRevokeFixture(t)
			g := newGatedCerts(&firstPass{next: f.st.Certs()})
			f.as.certs = g
			stream := f.openHello(ctx, t, "dev-1", "0a", shellHello())
			t.Cleanup(g.open)

			send(t, stream, heartbeat()) // in hand, and its check passes
			g.waitEntered(t)
			for _, m := range tt.msgs {
				send(t, stream, m)
			}
			// The receive loop took them all, so they wait together.
			openTestShell(ctx, t, f, stream)
			if _, err := f.st.Certs().RevokeDevice(ctx, "dev-1", time.Now()); err != nil {
				t.Fatal(err)
			}
			g.open()
			select {
			case err := <-endOf(stream):
				if !isRevoked(err) {
					t.Fatalf("the stream ended with %v, want revoked", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the stream did not end")
			}
			d, err := f.st.Devices().Get(ctx, "dev-1")
			if err != nil {
				t.Fatal(err)
			}
			if d.Hostname != "pi" {
				t.Errorf("hostname = %q, want the Hello's (pi): facts sent after the revoking heartbeat were written", d.Hostname)
			}
		})
	}
}

// panicCerts panics on the certificate check of dev-1.
type panicCerts struct{ next certChecker }

func (p panicCerts) Check(ctx context.Context, serial, deviceID string) error {
	if deviceID == "dev-1" {
		panic("check exploded")
	}
	return p.next.Check(ctx, serial, deviceID)
}

// Heartbeat work that panics ends its own stream, logged, and the hub goes
// on serving the others, as when the work ran on the handler's goroutine.
func TestPanickingHeartbeatWorkEndsOnlyItsStream(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f := newRevokeFixture(t)
	logs := &syncBuffer{}
	f.as.log = slog.New(slog.NewTextHandler(logs, nil))
	f.as.certs = panicCerts{next: f.st.Certs()}
	dev1 := f.open(ctx, t, "dev-1", "0a")
	dev2 := f.open(ctx, t, "dev-2", "0b")

	send(t, dev1, heartbeat())
	select {
	case err := <-endOf(dev1):
		if connect.CodeOf(err) != connect.CodeInternal || strings.Contains(err.Error(), "exploded") {
			t.Fatalf("dev-1 stream ended with %v, want Internal, without the panic", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("dev-1 stream still open after its heartbeat work panicked")
	}
	if out := logs.String(); !strings.Contains(out, "heartbeat work panicked") || !strings.Contains(out, "check exploded") {
		t.Errorf("the panic is not in the log:\n%s", out)
	}
	assertStreaming(t, "dev-2", dev2)
}
