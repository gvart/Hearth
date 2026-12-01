// SPDX-License-Identifier: Apache-2.0

package sdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The SDK answers the protocol the hub offers, up to its own: 1 for a hub
// of protocol 1 or a manifest of format 1, 2 for format 2.
func TestHelloNegotiates(t *testing.T) {
	for _, c := range []struct{ offered, want int }{{0, 1}, {1, 1}, {2, 2}, {3, ProtocolVersion}} {
		hub, out := serve(t, &Plugin{Name: "n"})
		hub.send(t, map[string]any{"type": "hello", "protocol": c.offered})
		if m := out.next(t); m.Type != "hello" || m.Protocol != c.want {
			t.Errorf("offered %d: hello %+v, want protocol %d", c.offered, m, c.want)
		}
		hub.close()
	}
}

// With protocol 2 a command waiting on something does not hold up the
// hub's pings, nor other commands; configure comes before them, with its
// settings and secrets; Handle's data and outcome reach the result.
func TestProtocol2RunsHandlersConcurrently(t *testing.T) {
	release := make(chan struct{})
	configured := make(chan Instance, 1)
	p := &Plugin{
		Configure: func(_ context.Context, in Instance) error { configured <- in; return nil },
		Handle: func(_ context.Context, c Command) (Result, error) {
			switch c.Name {
			case "wait":
				<-release
				return Result{Output: "waited"}, nil
			case "fail":
				return Result{}, errors.New("broken")
			}
			return Result{Output: c.Instance, Data: map[string]bool{"dry": c.DryRun}, Outcome: OutcomeUnknown}, nil
		},
	}
	hub, out := serve(t, p)
	hub.send(t, map[string]any{"type": "hello", "protocol": 2})
	out.next(t)
	hub.send(t, map[string]any{"type": "configure", "instance": "a", "settings": map[string]string{"k": "v"}, "secrets": map[string]string{"token": "t0k"}})
	in := <-configured
	if in.ID != "a" || string(in.Settings) != `{"k":"v"}` || in.Secrets["token"] != "t0k" {
		t.Fatalf("configured %+v", in)
	}
	hub.send(t, map[string]any{"type": "command", "id": "1", "command": "wait"})
	hub.send(t, map[string]any{"type": "ping", "id": "2"})
	if m := out.next(t); m.Type != "pong" || m.ID != "2" {
		t.Fatalf("while a command waits: %+v, want the pong", m)
	}
	hub.send(t, map[string]any{"type": "command", "id": "3", "command": "x", "instance": "a", "dry_run": true})
	m := out.next(t)
	if d, _ := json.Marshal(m.Data); m.ID != "3" || !m.OK || m.Output != "a" || string(d) != `{"dry":true}` || m.Outcome != OutcomeUnknown {
		t.Fatalf("result %+v", m)
	}
	hub.send(t, map[string]any{"type": "command", "id": "4", "command": "fail"})
	if m := out.next(t); m.ID != "4" || m.OK || m.Error != "broken" {
		t.Fatalf("result %+v", m)
	}
	close(release)
	if m := out.next(t); m.ID != "1" || m.Output != "waited" {
		t.Fatalf("result %+v", m)
	}
	hub.close()
}

// A discover or a command sent while a Configure runs waits for it to
// return: the plugin never handles one for an instance it has not set up.
// Pings are answered meanwhile.
func TestProtocol2CommandsWaitForConfigure(t *testing.T) {
	release := make(chan struct{})
	var configured, early atomic.Bool
	p := &Plugin{
		Configure: func(context.Context, Instance) error {
			<-release
			configured.Store(true)
			return nil
		},
		Discover: func(context.Context) ([]Device, error) {
			if !configured.Load() {
				early.Store(true)
			}
			return nil, nil
		},
		Handle: func(context.Context, Command) (Result, error) {
			if !configured.Load() {
				early.Store(true)
			}
			return Result{Output: "ok"}, nil
		},
	}
	hub, out := serve(t, p)
	hub.send(t, map[string]any{"type": "hello", "protocol": 2})
	out.next(t)
	hub.send(t, map[string]any{"type": "configure", "instance": "a"})
	hub.send(t, map[string]any{"type": "command", "id": "1", "command": "x", "instance": "a"})
	hub.send(t, map[string]any{"type": "discover", "id": "2"})
	hub.send(t, map[string]any{"type": "ping", "id": "3"})
	if m := out.next(t); m.Type != "pong" {
		t.Fatalf("while configure runs: %+v, want the pong", m)
	}
	time.Sleep(50 * time.Millisecond)
	if early.Load() {
		t.Fatal("a handler ran before configure returned")
	}
	close(release)
	got := map[string]bool{}
	for range 2 {
		got[out.next(t).Type] = true
	}
	if !got["result"] || !got["devices"] || early.Load() {
		t.Fatalf("after configure: %v, early %v", got, early.Load())
	}
	hub.close()
}

// A dry run never reaches Command, which predates dry runs and could act
// for real: it fails. Handle gets it.
func TestProtocol2DryRunNeedsHandle(t *testing.T) {
	var called atomic.Bool
	p := &Plugin{Command: func(context.Context, Command) (string, error) { called.Store(true); return "acted", nil }}
	hub, out := serve(t, p)
	hub.send(t, map[string]any{"type": "hello", "protocol": 2})
	out.next(t)
	hub.send(t, map[string]any{"type": "command", "id": "1", "command": "x", "instance": "a", "dry_run": true})
	if m := out.next(t); m.OK || !strings.Contains(m.Error, "no dry run") || called.Load() {
		t.Fatalf("dry run to Command: %+v, called %v", m, called.Load())
	}
	hub.send(t, map[string]any{"type": "command", "id": "2", "command": "x", "instance": "a"})
	if m := out.next(t); !m.OK || m.Output != "acted" {
		t.Fatalf("command: %+v", m)
	}
	hub.close()
}

// A connection the hub failed, a reset say, reads as that error, never as
// io.EOF.
func TestHostConnFailureIsNotEOF(t *testing.T) {
	c := &hostConn{id: 1, addr: "x:1", opened: make(chan struct{}), signal: make(chan struct{}, 1)}
	c.event(message{Event: "open"})
	c.event(message{Event: "error", Error: "read: connection reset by peer"})
	_, err := c.Read(make([]byte, 8))
	if err == nil || errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "reset") {
		t.Fatalf("read = %v", err)
	}
}

type hubEnd struct {
	w    *io.PipeWriter
	done chan struct{}
}

func (h hubEnd) send(t *testing.T, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if _, err := h.w.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
}

func (h hubEnd) close() {
	_ = h.w.Close()
	<-h.done
}

type pluginOut struct{ sc *bufio.Scanner }

func (o pluginOut) next(t *testing.T) message {
	t.Helper()
	if !o.sc.Scan() {
		t.Fatal("the plugin wrote nothing more")
	}
	var m message
	if err := json.Unmarshal(o.sc.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// serve runs p over pipes: the hub's end, and what p writes.
func serve(t *testing.T, p *Plugin) (hubEnd, pluginOut) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := p.Serve(t.Context(), inR, outW); err != nil {
			t.Errorf("serve: %v", err)
		}
		_ = outW.Close()
	}()
	t.Cleanup(func() { _ = inW.Close(); _ = outR.Close() })
	return hubEnd{w: inW, done: done}, pluginOut{sc: bufio.NewScanner(outR)}
}

// The hub's cancel ends the context of the command of its id, and of no
// other; one for a command that is not running is ignored.
func TestProtocol2CancelEndsTheCommand(t *testing.T) {
	p := &Plugin{
		Handle: func(ctx context.Context, c Command) (Result, error) {
			select {
			case <-ctx.Done():
				return Result{Output: c.Name + " cancelled"}, nil
			case <-time.After(5 * time.Second):
				return Result{Output: c.Name + " ran out"}, nil
			}
		},
	}
	hub, out := serve(t, p)
	hub.send(t, map[string]any{"type": "hello", "protocol": 2})
	out.next(t)
	hub.send(t, map[string]any{"type": "command", "id": "1", "command": "a"})
	hub.send(t, map[string]any{"type": "command", "id": "2", "command": "b"})
	hub.send(t, map[string]any{"type": "cancel", "id": "9"})
	hub.send(t, map[string]any{"type": "cancel", "id": "2"})
	if m := out.next(t); m.ID != "2" || m.Output != "b cancelled" {
		t.Fatalf("result %+v, want b cancelled", m)
	}
	hub.send(t, map[string]any{"type": "ping", "id": "3"})
	if m := out.next(t); m.Type != "pong" {
		t.Fatalf("%+v, want the pong: a is still running", m)
	}
	hub.send(t, map[string]any{"type": "cancel", "id": "1"})
	if m := out.next(t); m.ID != "1" || m.Output != "a cancelled" {
		t.Fatalf("result %+v, want a cancelled", m)
	}
	hub.close()
}
