// SPDX-License-Identifier: Apache-2.0

package sdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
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
