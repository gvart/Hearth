// SPDX-License-Identifier: Apache-2.0

//go:build !wasip1

package sdk

import (
	"context"
	"encoding/json"
	"testing"
)

// An exec plugin calls a host function with a call message and gets its
// call.result; a request of a kind reaches its handler, and its answer the
// result's data.
func TestHostCallsAndKinds(t *testing.T) {
	got := make(chan []byte, 1)
	p := &Plugin{}
	p.Handle = func(ctx context.Context, _ Command) (Result, error) {
		v, ok, err := p.KVGet(ctx, "a", "k")
		if err != nil || !ok {
			return Result{}, err
		}
		got <- v
		return Result{Output: string(v)}, nil
	}
	p.HandleHosts = func(_ context.Context, instance string) ([]NetworkHost, error) {
		return []NetworkHost{{IP: "10.0.0.9", Name: instance}}, nil
	}
	p.HandleComplete = func(_ context.Context, c Completion) (Answer, error) {
		return Answer{Text: "re: " + c.Messages[0].Content, Model: "m", OutputTokens: 2}, nil
	}
	hub, out := serve(t, p)
	hub.send(t, map[string]any{"type": "hello", "protocol": 2})
	out.next(t)

	hub.send(t, map[string]any{"type": "command", "id": "1", "command": "x"})
	m := out.next(t)
	var req map[string]any
	_ = json.Unmarshal(m.Req, &req)
	if m.Type != "call" || m.Fn != "kv.get" || req["key"] != "k" || req["instance"] != "a" {
		t.Fatalf("call %+v", m)
	}
	hub.send(t, map[string]any{"type": "call.result", "id": m.ID, "ok": true, "result": map[string]any{"found": true, "value": []byte("v1")}})
	if v := <-got; string(v) != "v1" {
		t.Errorf("KVGet = %q", v)
	}
	if r := out.next(t); r.ID != "1" || r.Output != "v1" {
		t.Errorf("result %+v", r)
	}

	hub.send(t, map[string]any{"type": "hosts", "id": "2", "instance": "lan"})
	if r := out.next(t); r.ID != "2" || !r.OK {
		t.Errorf("hosts result %+v", r)
	} else if d, _ := json.Marshal(r.Data); string(d) != `{"hosts":[{"ip":"10.0.0.9","name":"lan"}]}` {
		t.Errorf("hosts data %s", d)
	}
	hub.send(t, map[string]any{"type": "complete", "id": "3", "data": map[string]any{"messages": []map[string]string{{"role": "user", "content": "hi"}}}})
	if r := out.next(t); r.ID != "3" || !r.OK {
		t.Errorf("complete result %+v", r)
	} else if d, _ := json.Marshal(r.Data); string(d) != `{"model":"m","output_tokens":2,"text":"re: hi"}` {
		t.Errorf("complete data %s", d)
	}
	// A kind it has no handler for is answered with an error.
	hub.send(t, map[string]any{"type": "notify", "id": "4", "data": map[string]any{"body": "b"}})
	if r := out.next(t); r.ID != "4" || r.OK || r.Error == "" {
		t.Errorf("notify result %+v", r)
	}
	hub.close()
}
