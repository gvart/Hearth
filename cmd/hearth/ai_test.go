// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/hub"
)

// fakeAIHub answers the AI API as the hub does, recording the bodies it is
// sent by path.
func fakeAIHub(t *testing.T, got map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "ok", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		w.WriteHeader(http.StatusNoContent)
	})
	record := func(r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got[r.Method+" "+r.URL.Path] = string(b)
	}
	mux.HandleFunc("POST /api/v1/devices/{id}/explain", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		var req map[string]any
		_ = json.Unmarshal([]byte(got[r.Method+" "+r.URL.Path]), &req)
		answer := "The disk is full [device]."
		if req["preview"] == true {
			answer = ""
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plugin": "openai", "instance": "ollama", "model": "llama3.2", "hosts": []string{"ollama:11434"}, "answer": answer,
			"preview": req["preview"] == true, "sent_bytes": 42, "redactions": 1, "notes": []string{"log x left out"},
			"sent": map[string]any{"system": "SYSTEM PROMPT", "messages": []map[string]string{{"role": "user", "content": "EVIDENCE"}}},
		})
	})
	mux.HandleFunc("GET /api/v1/ai", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"enabled": true, "plugin": "anthropic", "instance": "claude", "hosts": []string{"api.anthropic.com:443"}, "revision": "rev1",
			"choices": []map[string]any{
				{"plugin": "anthropic", "instance": "claude", "hosts": []string{"api.anthropic.com:443"}},
				{"plugin": "openai", "instance": "ollama", "hosts": []string{"127.0.0.1:11434"}},
			},
		})
	})
	mux.HandleFunc("PUT /api/v1/ai/config", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		_ = json.NewEncoder(w).Encode(map[string]any{"enabled": false})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func runAI(t *testing.T, srv *httptest.Server, args ...string) string {
	t.Helper()
	cmd := newAICmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append(args, "--hub-url", srv.URL))
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out.String()
}

func TestAIExplainCmd(t *testing.T) {
	t.Setenv("HEARTH_ADMIN_PASSWORD", "pw")
	got := map[string]string{}
	srv := fakeAIHub(t, got)

	out := runAI(t, srv, "explain", "pi", "-q", "why slow?", "--log", "systemd:nginx.service")
	if !strings.Contains(out, "The disk is full [device].") || !strings.Contains(out, "Note: log x left out") ||
		strings.Contains(out, "EVIDENCE") {
		t.Errorf("out = %q", out)
	}
	var req map[string]any
	_ = json.Unmarshal([]byte(got["POST /api/v1/devices/pi/explain"]), &req)
	if req["question"] != "why slow?" || req["preview"] != false {
		t.Errorf("request = %v", req)
	}
	if logs, _ := req["logs"].([]any); len(logs) != 1 || logs[0] != "systemd:nginx.service" {
		t.Errorf("logs = %v", req["logs"])
	}

	out = runAI(t, srv, "explain", "pi", "--preview")
	if !strings.Contains(out, "Would send 42 bytes") || !strings.Contains(out, "SYSTEM PROMPT") || !strings.Contains(out, "EVIDENCE") {
		t.Errorf("preview out = %q", out)
	}
}

func TestAISetCmd(t *testing.T) {
	t.Setenv("HEARTH_ADMIN_PASSWORD", "pw")
	got := map[string]string{}
	srv := fakeAIHub(t, got)

	out := runAI(t, srv, "status")
	if !strings.Contains(out, "Plugin: anthropic/claude\nSends to: api.anthropic.com:443") ||
		!strings.Contains(out, "--plugin openai --instance ollama  (sends to 127.0.0.1:11434)") {
		t.Errorf("status = %q", out)
	}

	runAI(t, srv, "set", "--plugin", "openai", "--instance", "ollama", "--timeout-seconds", "600")
	var req map[string]any
	_ = json.Unmarshal([]byte(got["PUT /api/v1/ai/config"]), &req)
	if req["plugin"] != "openai" || req["instance"] != "ollama" || req["timeout_seconds"] != float64(600) || req["revision"] != "rev1" {
		t.Errorf("set = %v", req)
	}
	if out := runAI(t, srv, "set", "--off"); !strings.Contains(out, "AI is off.") {
		t.Errorf("off = %q", out)
	}
	req = map[string]any{}
	_ = json.Unmarshal([]byte(got["PUT /api/v1/ai/config"]), &req)
	if req["plugin"] != "" || req["instance"] != nil {
		t.Errorf("off = %v", req)
	}
	// The flags of the providers are gone: their settings are a plugin
	// instance's.
	cmd := newAICmd()
	cmd.SetArgs([]string{"set", "--provider", "anthropic", "--hub-url", srv.URL})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), "unknown flag") {
		t.Errorf("set --provider = %v", err)
	}
	if err := newAISetCmd(nil).RunE(newAISetCmd(nil), nil); err == nil || !strings.Contains(err.Error(), "--plugin and --instance") {
		t.Errorf("set without a plugin = %v", err)
	}
}

// What the CLI says of a legacy ai.yaml, and of a hub without llm plugins.
func TestPrintAIConfig(t *testing.T) {
	var b bytes.Buffer
	printAIConfig(&b, hub.AIConfigJSON{Legacy: true})
	if !strings.Contains(b.String(), "moved to the official plugins") || !strings.Contains(b.String(), "No llm plugin instance") {
		t.Errorf("legacy = %q", b.String())
	}
	b.Reset()
	printAIConfig(&b, hub.AIConfigJSON{Enabled: true, Plugin: "openai", Instance: "gone", Missing: true})
	if !strings.Contains(b.String(), "not set up") {
		t.Errorf("missing = %q", b.String())
	}
}
