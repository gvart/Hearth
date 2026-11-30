// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gvart/hearth/pkg/sdk"
)

// recorder answers every request with status and body, and keeps the last
// request: the tests never reach the network.
type recorder struct {
	req    sdk.HTTPRequest
	status int
	body   string
}

func (r *recorder) do(_ context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
	r.req = req
	return sdk.HTTPResponse{Status: r.status, Body: []byte(r.body)}, nil
}

// The settings as the built-in provider checked them: an address and a
// model are required, a key is optional.
func TestSettings(t *testing.T) {
	for _, c := range []struct {
		base, model, key, want string
	}{
		{"", "m", "", "API address is required"},
		{"ftp://x/v1", "m", "", "http:// or https://"},
		{"https://u:p@x/v1", "m", "", "no credentials"},
		{"https://x/v1?k=1", "m", "", "no credentials"},
		{"http://127.0.0.1:11434/v1", "", "", "model is required"},
		{"http://127.0.0.1:11434/v1", "m", "a\nb", "one line"},
		{"http://127.0.0.1:11434/v1/", "llama3.2", "", ""},
	} {
		a := newAPI(c.base, c.model, c.key)
		if (a.err == nil) != (c.want == "") || (a.err != nil && !strings.Contains(a.err.Error(), c.want)) {
			t.Errorf("%q %q: %v, want %q", c.base, c.model, a.err, c.want)
		}
		if a.err == nil && a.endpoint != "http://127.0.0.1:11434/v1/chat/completions" {
			t.Errorf("endpoint %s", a.endpoint)
		}
	}
}

// Without a key no Authorization header is sent; max_tokens only when the
// hub bounds the answer; the hub's timeout bounds the call.
func TestRequest(t *testing.T) {
	rec := &recorder{status: 200, body: `{"choices":[{"message":{"content":"hi"},"finish_reason":"stop"}]}`}
	o := newPlugin(rec.do)
	raw, _ := json.Marshal(map[string]string{"base_url": "http://127.0.0.1:1234/v1", "model": "qwen"})
	if err := o.configure(t.Context(), sdk.Instance{ID: "lab", Settings: raw}); err != nil {
		t.Fatal(err)
	}
	ans, err := o.complete(t.Context(), sdk.Completion{Messages: []sdk.ChatMessage{{Role: "user", Content: "q"}}, TimeoutSeconds: 120})
	if err != nil || ans.Text != "hi" || ans.Model != "qwen" {
		t.Fatalf("%+v %v", ans, err)
	}
	if _, ok := rec.req.Header["Authorization"]; ok || rec.req.TimeoutSeconds != 120 || strings.Contains(string(rec.req.Body), "max_tokens") {
		t.Errorf("request %v %d %s", rec.req.Header, rec.req.TimeoutSeconds, rec.req.Body)
	}
	if _, err := o.complete(t.Context(), sdk.Completion{Instance: "other"}); err == nil {
		t.Error("an unknown instance answered")
	}
}
