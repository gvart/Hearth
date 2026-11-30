// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// fakeLLM is a local stand-in for an OpenAI-compatible API or Anthropic's
// Messages API: it records each request and answers with answer (a JSON
// body) or status. It is never a real provider.
type fakeLLM struct {
	mu      sync.Mutex
	paths   []string
	headers []http.Header
	bodies  []map[string]any
	raw     []string
	status  int
	answer  string
	// delay holds the answer back, as a model on a small machine does.
	delay time.Duration
}

func (f *fakeLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	f.headers = append(f.headers, r.Header.Clone())
	f.bodies = append(f.bodies, body)
	f.raw = append(f.raw, string(b))
	status, answer, delay := f.status, f.answer, f.delay
	f.mu.Unlock()
	select {
	case <-time.After(delay):
	case <-r.Context().Done():
		return
	}
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, answer)
}

func (f *fakeLLM) set(status int, answer string, delay time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.answer, f.delay = status, answer, delay
}

func (f *fakeLLM) last() (string, http.Header, map[string]any, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.bodies) - 1
	if n < 0 {
		return "", nil, nil, ""
	}
	return f.paths[n], f.headers[n], f.bodies[n], f.raw[n]
}

// startOfficialLLM runs the official llm plugin plugins/<name>, built for
// WASM, with one instance "lab" of settings and secrets, as the hub runs
// it.
func startOfficialLLM(t *testing.T, name string, settings map[string]string, host string, secrets map[string]string) (*Manager, *memAudit, *syncBuffer) {
	t.Helper()
	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", name, RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/"+name), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	raw, _ := json.Marshal(settings)
	fields := make([]string, 0, len(secrets))
	for k := range secrets {
		fields = append(fields, k)
	}
	man.Instances = []RunInstance{{ID: "lab", Settings: raw, Hosts: []string{host}, Secrets: fields, SecretsDigest: "1"}}
	audit := &memAudit{}
	logs := &syncBuffer{}
	o := v2Options()
	// As the hub reads a plugin's lines: an answer is one.
	o.MaxLine = 1 << 20
	m, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: o,
		Log:     slog.New(slog.NewTextHandler(logs, nil)),
		Secrets: func(context.Context, string, string) (map[string]string, error) { return secrets, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = m.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	if errs := m.Reconcile([]Manifest{man}); len(errs) > 0 {
		t.Fatal(errs)
	}
	waitFor(t, name+" running", func() bool { return status(m, name).State == StateRunning })
	return m, audit, logs
}

// llmShownNowhere fails if a secret shows in the plugin list, the logs or
// the audit log.
func llmShownNowhere(t *testing.T, m *Manager, audit *memAudit, logs *syncBuffer, secrets ...string) {
	t.Helper()
	api, _ := json.Marshal(m.Plugins())
	shown := []string{string(api), logs.String()}
	audit.mu.Lock()
	for _, e := range audit.entries {
		shown = append(shown, string(e.Detail), e.Target, e.Result)
	}
	audit.mu.Unlock()
	for _, s := range shown {
		for _, secret := range secrets {
			if strings.Contains(s, secret) {
				t.Errorf("%.300q shows %q", s, secret)
			}
		}
	}
}

const openAIAnswer = `{"model":"llama3.2:3b","choices":[{"message":{"role":"assistant","content":"The disk is full [metrics]."},"finish_reason":"stop"}],"usage":{"prompt_tokens":120,"completion_tokens":9}}`

// The official OpenAI-compatible plugin, built for WASM and run as the hub
// runs it, asks the API its settings name: the system message first, the
// key as a bearer token, and a credential in the conversation redacted
// before it reaches the plugin. The answer comes back with its model and
// tokens; the provider's errors say what failed, the key nowhere.
func TestOfficialOpenAIPlugin(t *testing.T) {
	const key = "sk-local-s3cret-0123"
	fake := &fakeLLM{answer: openAIAnswer}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	m, audit, logs := startOfficialLLM(t, "openai", map[string]string{"base_url": srv.URL + "/v1", "model": "llama3.2"}, u.Host, map[string]string{"api_key": key})

	ans, err := m.Complete(t.Context(), "openai", "lab", Completion{
		Messages: []ChatMessage{
			{Role: "system", Content: "You explain."},
			{Role: "user", Content: "Why is it down? password: hunter2"},
		},
		MaxTokens: 512, TimeoutSeconds: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Text != "The disk is full [metrics]." || ans.Model != "llama3.2:3b" || ans.InputTokens != 120 || ans.OutputTokens != 9 || ans.StopReason != "stop" {
		t.Errorf("answer %+v", ans)
	}
	path, h, body, raw := fake.last()
	msgs, _ := body["messages"].([]any)
	first, _ := msgs[0].(map[string]any)
	if path != "/v1/chat/completions" || h.Get("Authorization") != "Bearer "+key || body["model"] != "llama3.2" ||
		body["max_tokens"] != float64(512) || body["stream"] != false || len(msgs) != 2 || first["role"] != "system" {
		t.Errorf("sent %s %v (auth %q)", path, body, h.Get("Authorization"))
	}
	if strings.Contains(raw, "hunter2") || !strings.Contains(raw, "[REDACTED]") {
		t.Errorf("the provider got the credential: %s", raw)
	}

	for _, c := range []struct {
		status int
		answer string
		want   string
	}{
		{http.StatusUnauthorized, `{"error":{"message":"Incorrect API key provided: sk-local-s3cret-0123"}}`, "HTTP 401: the provider refused the API key"},
		{http.StatusNotFound, `{"error":"model 'llama9' not found"}`, "HTTP 404: the provider has no such model or endpoint: model 'llama9' not found"},
		{http.StatusTooManyRequests, `{}`, "HTTP 429: the provider is rate limiting requests"},
		{http.StatusBadGateway, `oops`, "HTTP 502: the provider is unavailable"},
		{http.StatusFound, ``, "redirects are not followed"},
		{http.StatusOK, `{"choices":[{"message":{"content":" "},"finish_reason":"length"}]}`, `the model gave no answer (finish reason "length")`},
		{http.StatusOK, `not json`, "the answer is not a chat completion"},
	} {
		fake.set(c.status, c.answer, 0)
		_, err := m.Complete(t.Context(), "openai", "lab", Completion{Messages: []ChatMessage{{Role: "user", Content: "q"}}, TimeoutSeconds: 30})
		if err == nil || !strings.Contains(err.Error(), c.want) || !errors.Is(err, ErrCommandFailed) {
			t.Errorf("HTTP %d %s: %v, want %q", c.status, c.answer, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), key) {
			t.Errorf("the error shows the key: %v", err)
		}
	}
	llmShownNowhere(t, m, audit, logs, key)
}

const anthropicAnswer = `{"model":"claude-opus-5-5","content":[{"type":"thinking","thinking":"x"},{"type":"text","text":"The disk is full [metrics]."}],"stop_reason":"end_turn","usage":{"input_tokens":200,"output_tokens":11}}`

// The official Anthropic plugin, built for WASM, sends to the Messages API
// at the base_url an admin typed (here a local fake, never the real API):
// the system message as the system field, the key as x-api-key, the
// default model, and a credential in the conversation redacted first.
func TestOfficialAnthropicPlugin(t *testing.T) {
	const key = "sk-ant-api03-s3cretSENTINEL"
	fake := &fakeLLM{answer: anthropicAnswer}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	m, audit, logs := startOfficialLLM(t, "anthropic", map[string]string{"base_url": srv.URL}, u.Host, map[string]string{"api_key": key})

	ans, err := m.Complete(t.Context(), "anthropic", "lab", Completion{
		Messages: []ChatMessage{
			{Role: "system", Content: "You explain."},
			{Role: "user", Content: "Why? Authorization: Bearer abcdefghijklmnop1234"},
		},
		MaxTokens: 1024, TimeoutSeconds: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Text != "The disk is full [metrics]." || ans.Model != "claude-opus-5-5" || ans.InputTokens != 200 || ans.OutputTokens != 11 {
		t.Errorf("answer %+v", ans)
	}
	path, h, body, raw := fake.last()
	msgs, _ := body["messages"].([]any)
	if path != "/v1/messages" || h.Get("x-api-key") != key || h.Get("anthropic-version") == "" || h.Get("Authorization") != "" ||
		body["model"] != "claude-opus-5-5" || body["system"] != "You explain." || body["max_tokens"] != float64(1024) || len(msgs) != 1 {
		t.Errorf("sent %s %v", path, body)
	}
	if strings.Contains(raw, "abcdefghijklmnop1234") || !strings.Contains(raw, "[REDACTED]") {
		t.Errorf("the API got the credential: %s", raw)
	}

	fake.set(http.StatusOK, `{"content":[],"stop_reason":"refusal"}`, 0)
	if _, err := m.Complete(t.Context(), "anthropic", "lab", Completion{Messages: []ChatMessage{{Role: "user", Content: "q"}}, TimeoutSeconds: 30}); err == nil || !errors.Is(err, ErrCommandFailed) {
		t.Errorf("a refusal = %v", err)
	}
	fake.set(http.StatusUnauthorized, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`, 0)
	if _, err := m.Complete(t.Context(), "anthropic", "lab", Completion{Messages: []ChatMessage{{Role: "user", Content: "q"}}, TimeoutSeconds: 30}); err == nil || !strings.Contains(err.Error(), "HTTP 401") || strings.Contains(err.Error(), key) {
		t.Errorf("a refused key = %v", err)
	}
	llmShownNowhere(t, m, audit, logs, key)
}

// An llm plugin's call to its model gets the larger limits: a prompt over
// the 64 KiB other plugins send, an answer that takes longer than the
// command timeout and the 10 seconds of other plugins' calls. An answer
// over 1 MiB, and one slower than the completion's timeout, fail with what
// to change, never cut short; the plugin keeps running.
func TestOfficialLLMLimits(t *testing.T) {
	// Mostly waits on timeouts: it waits alongside the others.
	t.Parallel()
	fake := &fakeLLM{answer: openAIAnswer}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	m, _, _ := startOfficialLLM(t, "openai", map[string]string{"base_url": srv.URL + "/v1", "model": "m"}, u.Host, nil)
	ctx := t.Context()

	// 600 KiB of evidence: as max_context_bytes allows.
	big := strings.Repeat("log line: nginx upstream timed out\n", 600<<10/35)
	if _, err := m.Complete(ctx, "openai", "lab", Completion{Messages: []ChatMessage{{Role: "user", Content: big}}, TimeoutSeconds: 30}); err != nil {
		t.Fatalf("a 600 KiB prompt: %v", err)
	}
	if _, _, body, _ := fake.last(); body == nil {
		t.Fatal("the provider got no prompt")
	}

	// Slower than the command timeout (2 s here) and than 10 seconds.
	fake.set(0, openAIAnswer, 11*time.Second)
	start := time.Now()
	if _, err := m.Complete(ctx, "openai", "lab", Completion{Messages: []ChatMessage{{Role: "user", Content: "q"}}, TimeoutSeconds: 30}); err != nil {
		t.Fatalf("an answer after 11 s: %v", err)
	}
	t.Logf("slow answer in %v", time.Since(start))

	// Slower than the completion's own timeout.
	fake.set(0, openAIAnswer, 5*time.Second)
	_, err := m.Complete(ctx, "openai", "lab", Completion{Messages: []ChatMessage{{Role: "user", Content: "q"}}, TimeoutSeconds: 2})
	if err == nil || !strings.Contains(err.Error(), "did not answer in time") {
		t.Errorf("an answer slower than its timeout: %v", err)
	}

	// An answer larger than an http call takes.
	fake.set(0, `{"choices":[{"message":{"content":"`+strings.Repeat("x", 1<<20)+`"}}]}`, 0)
	_, err = m.Complete(ctx, "openai", "lab", Completion{Messages: []ChatMessage{{Role: "user", Content: "q"}}, TimeoutSeconds: 30})
	if err == nil || !strings.Contains(err.Error(), "lower max_tokens") {
		t.Errorf("an answer over 1 MiB: %v", err)
	}
	// An answer the hub would not take as a result.
	fake.set(0, `{"choices":[{"message":{"content":"`+strings.Repeat("y", 300<<10)+`"}}]}`, 0)
	_, err = m.Complete(ctx, "openai", "lab", Completion{Messages: []ChatMessage{{Role: "user", Content: "q"}}, TimeoutSeconds: 30})
	if err == nil || !strings.Contains(err.Error(), "lower max_tokens") {
		t.Errorf("an answer over 256 KiB: %v", err)
	}
	fake.set(0, openAIAnswer, 0)
	if _, err := m.Complete(ctx, "openai", "lab", Completion{Messages: []ChatMessage{{Role: "user", Content: "q"}}, TimeoutSeconds: 30}); err != nil {
		t.Errorf("after the failures: %v", err)
	}
	if s := status(m, "openai"); s.State != StateRunning || s.Restarts != 0 {
		t.Errorf("state %s, %d restarts (%s)", s.State, s.Restarts, s.Error)
	}
}

// Only a plugin of kind llm gets the larger http limits: any other keeps a
// 64 KiB body and 10 seconds.
func TestHTTPLimitsByKind(t *testing.T) {
	plain := &plugin{m: Manifest{Kinds: []string{PluginKindIntegration}}}
	llm := &plugin{m: Manifest{Kinds: []string{PluginKindLLM}}}
	for _, c := range []struct {
		name    string
		p       *plugin
		body    int
		timeout int
		ok      bool
	}{
		{"plain, defaults", plain, 1 << 10, 0, true},
		{"plain, 10 s", plain, 1 << 10, 10, true},
		{"plain, 30 s", plain, 1 << 10, 30, false},
		{"plain, 100 KiB", plain, 100 << 10, 0, false},
		{"llm, 100 KiB and 5 min", llm, 100 << 10, 300, true},
		{"llm, 1 MiB and 1 h", llm, 1 << 20, 3600, true},
		{"llm, over 1 MiB", llm, 1<<20 + 1, 0, false},
		{"llm, over 1 h", llm, 1 << 10, 3601, false},
		{"negative timeout", llm, 1 << 10, -1, false},
	} {
		r := httpRequest{Method: "POST", URL: "http://10.0.0.5:11434/v1/chat/completions", Body: make([]byte, c.body), TimeoutSeconds: c.timeout}
		_, _, timeout, err := r.build(c.p.httpLimits())
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
		if err != nil && !errors.Is(err, errHostRequest) {
			t.Errorf("%s: %v, want errHostRequest", c.name, err)
		}
		if c.ok && c.timeout == 0 && timeout != httpTimeout {
			t.Errorf("%s: timeout %v", c.name, timeout)
		}
	}
	if _, req, _ := plain.httpLimits(); req != maxHostRequest {
		t.Errorf("a plain plugin's host call request bound %d", req)
	}
	// The larger request is an llm plugin's http call's only: its kv,
	// inventory, metrics and other calls keep the bound of every plugin.
	for _, name := range []string{hostHTTP, hostKVPut, hostInventoryPut, hostMetricsPut, hostNotifySend, hostNetDial} {
		want := maxHostRequest
		if name == hostHTTP {
			want = maxLLMHostRequest
		}
		if got := llm.hostRequestLimit(name); got != want {
			t.Errorf("llm %s: request bound %d, want %d", name, got, want)
		}
		if got := plain.hostRequestLimit(name); got != maxHostRequest {
			t.Errorf("plain %s: request bound %d", name, got)
		}
	}
}
