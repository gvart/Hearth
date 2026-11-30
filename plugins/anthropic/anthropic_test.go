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
// request: the tests never reach the network, api.anthropic.com least of
// all.
type recorder struct {
	req    sdk.HTTPRequest
	status int
	body   string
}

func (r *recorder) do(_ context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
	r.req = req
	return sdk.HTTPResponse{Status: r.status, Body: []byte(r.body)}, nil
}

func configured(t *testing.T, rec *recorder, settings map[string]string, key string) *anthropic {
	t.Helper()
	a := newPlugin(rec.do)
	raw, _ := json.Marshal(settings)
	if err := a.configure(t.Context(), sdk.Instance{ID: "lab", Settings: raw, Secrets: map[string]string{"api_key": key}}); err != nil {
		t.Fatal(err)
	}
	return a
}

// Without settings it asks api.anthropic.com for claude-opus-5-5, with the
// API version, the fallback beta and its key; the system message goes in
// the system field, only text blocks are the answer.
func TestDefaults(t *testing.T) {
	rec := &recorder{status: 200, body: `{"model":"claude-opus-5-5","content":[{"type":"thinking","thinking":"hm"},{"type":"text","text":"Disk full."}],"stop_reason":"end_turn","usage":{"input_tokens":50,"output_tokens":4}}`}
	a := configured(t, rec, nil, "sk-ant-key")
	ans, err := a.complete(t.Context(), sdk.Completion{Instance: "lab", Messages: []sdk.ChatMessage{
		{Role: "system", Content: "You explain."}, {Role: "user", Content: "why?"},
	}, TimeoutSeconds: 300})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Text != "Disk full." || ans.Model != "claude-opus-5-5" || ans.InputTokens != 50 || ans.OutputTokens != 4 || ans.StopReason != "end_turn" {
		t.Errorf("answer %+v", ans)
	}
	r := rec.req
	if r.URL != "https://api.anthropic.com/v1/messages" || r.Header["x-api-key"] != "sk-ant-key" ||
		r.Header["anthropic-version"] != apiVersion || r.Header["anthropic-beta"] != fallbackBeta || r.TimeoutSeconds != 300 {
		t.Errorf("request %s %v %d", r.URL, r.Header, r.TimeoutSeconds)
	}
	var body map[string]any
	_ = json.Unmarshal(r.Body, &body)
	msgs, _ := body["messages"].([]any)
	if body["model"] != defaultModel || body["system"] != "You explain." || body["max_tokens"] != float64(defaultMaxTokens) ||
		body["fallbacks"] != "default" || len(msgs) != 1 {
		t.Errorf("body %s", r.Body)
	}
	for _, f := range []string{"temperature", "top_p", "top_k"} {
		if _, ok := body[f]; ok {
			t.Errorf("body has %s", f)
		}
	}
}

// A proxy and a model from the settings; a refusal or an empty answer is
// no answer; an error answer says what failed.
func TestSettingsAndErrors(t *testing.T) {
	rec := &recorder{status: 200, body: `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`}
	a := configured(t, rec, map[string]string{"base_url": "http://127.0.0.1:8089/", "model": "claude-sonnet-5"}, "k")
	q := sdk.Completion{Messages: []sdk.ChatMessage{{Role: "user", Content: "q"}}, MaxTokens: 100}
	ans, err := a.complete(t.Context(), q)
	if err != nil || ans.Model != "claude-sonnet-5" || rec.req.URL != "http://127.0.0.1:8089/v1/messages" {
		t.Errorf("%+v %v %s", ans, err, rec.req.URL)
	}
	for _, c := range []struct {
		status int
		body   string
		want   string
	}{
		{200, `{"content":[{"type":"text","text":"no"}],"stop_reason":"refusal"}`, `no answer (stop reason "refusal")`},
		{200, `{"content":[],"stop_reason":"max_tokens"}`, `no answer (stop reason "max_tokens")`},
		{401, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`, "HTTP 401: the provider refused the API key: authentication_error: invalid x-api-key"},
		{529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, "HTTP 529: the provider is unavailable"},
		{400, `{}`, "HTTP 400: the provider refused the request"},
	} {
		rec.status, rec.body = c.status, c.body
		if _, err := a.complete(t.Context(), q); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%d %s: %v, want %q", c.status, c.body, err, c.want)
		}
	}
	for _, s := range []map[string]string{{"base_url": "ftp://x"}, {"base_url": "https://u:p@proxy"}, {"base_url": "https://proxy/?k=1"}} { //nolint:gosec // test URLs
		raw, _ := json.Marshal(s)
		if err := newPlugin(rec.do).configure(t.Context(), sdk.Instance{ID: "x", Settings: raw, Secrets: map[string]string{"api_key": "k"}}); err == nil {
			t.Errorf("settings %v accepted", s)
		}
	}
	if err := newPlugin(rec.do).configure(t.Context(), sdk.Instance{ID: "x"}); err == nil || !strings.Contains(err.Error(), "API key is required") {
		t.Errorf("no key: %v", err)
	}
}
