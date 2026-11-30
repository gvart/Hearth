// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/ai"
	"github.com/gvart/hearth/internal/hubconfig"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// sentinel is planted in the question and the evidence: it must never reach
// the llm plugin, the audit log or an answer of the API.
const sentinel = "SENTINEL7c1e"

// testLLMHosts is where the test llm instance sends what it is asked.
var testLLMHosts = []string{"127.0.0.1:11434"}

// llmManifests are the llm plugins of the tests: openai, with an instance
// lab, as plugins.Manager.Running lists it.
func llmManifests() []plugins.Manifest {
	return []plugins.Manifest{
		{Name: "openai", Kinds: []string{plugins.PluginKindLLM}, Instances: []plugins.RunInstance{{ID: "lab", Hosts: testLLMHosts}}},
		{Name: "pihole", Kinds: []string{plugins.PluginKindIntegration}, Instances: []plugins.RunInstance{{ID: "lan"}}},
	}
}

// fakeModel is an llm plugin as the hub asks one (LLMs): it records each
// completion, as JSON, exactly as it reaches the plugin manager, and
// answers, or fails with err.
type fakeModel struct {
	mu     sync.Mutex
	calls  int
	bodies [][]byte
	asked  []string // plugin/instance
	err    error
}

func (m *fakeModel) Complete(_ context.Context, plugin, instance string, c plugins.Completion) (plugins.Answer, error) {
	b, _ := json.Marshal(c)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.bodies = append(m.bodies, b)
	m.asked = append(m.asked, plugin+"/"+instance)
	if m.err != nil {
		return plugins.Answer{}, m.err
	}
	return plugins.Answer{Text: "The disk is full [device].", Model: "llama3.2", InputTokens: 100, OutputTokens: 7, StopReason: "stop"}, nil
}

func (*fakeModel) Running() []plugins.Manifest { return llmManifests() }

func (m *fakeModel) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// useModel makes model the llm plugins of f, and picks openai/lab.
func useModel(t *testing.T, f *apiFixture, c *http.Cookie, model LLMs) AIConfigJSON {
	t.Helper()
	f.api.llms = model
	return setAI(t, f, c, map[string]any{"plugin": "openai", "instance": "lab"})
}

func aiBody(v map[string]any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// setAI writes ai.yaml through the API with a fresh session.
func setAI(t *testing.T, f *apiFixture, c *http.Cookie, v map[string]any) AIConfigJSON {
	t.Helper()
	cur := decode[AIConfigJSON](t, f.do(t, http.MethodGet, "/api/v1/ai", "", c))
	v["revision"] = cur.Revision
	resp := f.do(t, http.MethodPut, "/api/v1/ai/config", aiBody(v), c)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save AI settings = %d %s", resp.StatusCode, resp.body)
	}
	return decode[AIConfigJSON](t, resp)
}

// storeAI stores ai.yaml as content, sealed, as an import would.
func storeAI(t *testing.T, st *store.Store, content string) {
	t.Helper()
	sealed, err := hubconfig.Seal([]hubconfig.Doc{{Kind: store.ConfigAI, Name: hubconfig.AIFile, Content: []byte(content)}}, testSealer{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ConfigDocs().Put(t.Context(), "test", sealed, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// auditText is every audit entry, as text.
func aiAuditText(t *testing.T, st *store.Store) string {
	t.Helper()
	entries, err := st.Audit().List(t.Context(), 500)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(entries)
	return string(b)
}

func TestAIConfigEditor(t *testing.T) {
	f := newConfigFixture(t, policy.Config{})
	f.api.llms = &fakeModel{}
	c := sessionCookie(t, f.login(t, testPassword))

	got := decode[AIConfigJSON](t, f.do(t, http.MethodGet, "/api/v1/ai", "", c))
	if got.Enabled || got.Legacy || len(got.Choices) != 1 || got.Choices[0].Plugin != "openai" || got.Choices[0].Instance != "lab" ||
		got.Choices[0].Hosts[0] != testLLMHosts[0] {
		t.Fatalf("default = %+v, want off with the llm instance to pick", got)
	}

	// Saving takes the password again.
	stale := staleSession(t, f)
	body := aiBody(map[string]any{"plugin": "openai", "instance": "lab", "revision": got.Revision})
	if resp := f.do(t, http.MethodPut, "/api/v1/ai/config", body, stale); errorCode(t, resp) != "reauth_required" {
		t.Fatalf("save without re-auth = %d %s", resp.StatusCode, resp.body)
	}

	got = setAI(t, f, c, map[string]any{"plugin": "openai", "instance": "lab", "timeout_seconds": 600})
	if !got.Enabled || got.Missing || got.Plugin != "openai" || got.Instance != "lab" || got.TimeoutSeconds != 600 || got.Hosts[0] != testLLMHosts[0] {
		t.Fatalf("saved = %+v", got)
	}
	entries, err := f.st.Audit().Query(t.Context(), store.AuditFilter{Actions: []string{string(policy.ConfigImport)}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	_ = json.Unmarshal(entries[0].Detail, &d)
	if d["plugin"] != "openai" || d["instance"] != "lab" || fmt.Sprint(d["hosts"]) != "[127.0.0.1:11434]" {
		t.Errorf("audit detail = %v", d)
	}

	// A stale revision is refused.
	if resp := f.do(t, http.MethodPut, "/api/v1/ai/config", aiBody(map[string]any{"plugin": "openai", "instance": "lab", "revision": "x"}), c); resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale revision = %d", resp.StatusCode)
	}
	// Only an instance of a plugin of kind llm that is set up.
	for _, pick := range []map[string]any{
		{"plugin": "openai", "instance": "nope"},
		{"plugin": "pihole", "instance": "lan"},
		{"plugin": "anthropic", "instance": "lab"},
	} {
		pick["revision"] = got.Revision
		if resp := f.do(t, http.MethodPut, "/api/v1/ai/config", aiBody(pick), c); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("pick %v = %d %s", pick, resp.StatusCode, resp.body)
		}
	}
	// Invalid bounds are refused, with problems.
	if resp := f.do(t, http.MethodPut, "/api/v1/ai/config", aiBody(map[string]any{"plugin": "openai", "instance": "lab", "max_tokens": 1 << 20, "revision": got.Revision}), c); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid = %d %s", resp.StatusCode, resp.body)
	}
	// An instance removed since: AI says so.
	f.api.llms = emptyLLMs{}
	if got = decode[AIConfigJSON](t, f.do(t, http.MethodGet, "/api/v1/ai", "", c)); !got.Enabled || !got.Missing {
		t.Fatalf("removed instance = %+v", got)
	}
	f.api.llms = &fakeModel{}
	// An empty plugin turns AI off.
	if got = setAI(t, f, c, map[string]any{"plugin": ""}); got.Enabled {
		t.Fatalf("off = %+v", got)
	}
}

// emptyLLMs has no llm plugin set up.
type emptyLLMs struct{}

func (emptyLLMs) Complete(context.Context, string, string, plugins.Completion) (plugins.Answer, error) {
	return plugins.Answer{}, plugins.ErrNotFound
}
func (emptyLLMs) Running() []plugins.Manifest { return nil }

// An ai.yaml stored before the providers moved to plugins (one naming a
// provider and holding a key) never keeps the hub's configuration from
// loading: AI is off, and says why; the explanation is refused, the key is
// served nowhere, and the first save replaces it. Written, it is refused.
func TestAILegacyDoc(t *testing.T) {
	f := newConfigFixture(t, policy.Config{})
	model := &fakeModel{}
	f.api.llms = model
	storeAI(t, f.st, "provider: anthropic\napi_key: sk-ant-"+sentinel+"\nmodel: claude-opus-5-5\n")
	c := sessionCookie(t, f.login(t, testPassword))
	enrollDevice(t, f.st, "pi")

	resp := f.do(t, http.MethodGet, "/api/v1/ai", "", c)
	got := decode[AIConfigJSON](t, resp)
	if got.Enabled || !got.Legacy || strings.Contains(string(resp.body), sentinel) {
		t.Fatalf("legacy = %+v %s", got, resp.body)
	}
	resp = f.do(t, http.MethodPost, "/api/v1/devices/pi/explain", `{}`, c)
	if errorCode(t, resp) != "ai_off" || !strings.Contains(string(resp.body), "moved to the official plugins") || model.count() != 0 {
		t.Fatalf("explain with a legacy ai.yaml = %d %s", resp.StatusCode, resp.body)
	}
	// The policy editor still saves: the legacy ai.yaml does not block it.
	pol := decode[DocJSON](t, f.do(t, http.MethodGet, "/api/v1/policy", "", c))
	if resp := f.do(t, http.MethodPut, "/api/v1/policy", docBodyJSON("classes:\n  dangerous: confirm\n", pol.Revision), c); resp.StatusCode != http.StatusOK {
		t.Fatalf("policy save next to a legacy ai.yaml = %d %s", resp.StatusCode, resp.body)
	}
	set, err := hubconfig.Parse(mustLoad(t, f))
	if err != nil || !set.AILegacy || set.AI.Enabled() {
		t.Fatalf("Parse = %+v, %v", set, err)
	}

	got = setAI(t, f, c, map[string]any{"plugin": "openai", "instance": "lab"})
	if !got.Enabled || got.Legacy {
		t.Fatalf("after a save = %+v", got)
	}
	doc, err := f.st.ConfigDocs().Get(t.Context(), store.ConfigAI, hubconfig.AIFile)
	if err != nil {
		t.Fatal(err)
	}
	opened, _ := testSealer{}.Open(store.ConfigDocID(store.ConfigAI, hubconfig.AIFile), doc.Content)
	if strings.Contains(string(opened), sentinel) || strings.Contains(string(opened), "provider") {
		t.Fatalf("the old key outlived the save: %q", opened)
	}
	// Written again through a configuration write: refused.
	if err := hubconfig.CheckIncoming([]hubconfig.Doc{{Kind: store.ConfigAI, Name: hubconfig.AIFile, Content: []byte("provider: openai\nbase_url: http://x/v1\nmodel: m\n")}}); err == nil {
		t.Fatal("a legacy ai.yaml written was accepted")
	}
}

func mustLoad(t *testing.T, f *apiFixture) []hubconfig.Doc {
	t.Helper()
	docs, err := f.api.loadConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

func TestExplainDevice(t *testing.T) {
	f := newConfigFixture(t, policy.Config{})
	c := sessionCookie(t, f.login(t, testPassword))
	enrollDevice(t, f.st, "pi")
	model := &fakeModel{}

	// Off: refused, and nothing is sent.
	f.api.llms = model
	if resp := f.do(t, http.MethodPost, "/api/v1/devices/pi/explain", `{}`, c); errorCode(t, resp) != "ai_off" {
		t.Fatalf("explain while off = %d %s", resp.StatusCode, resp.body)
	}
	useModel(t, f, c, model)

	// Evidence that carries a secret: an audit entry about the device.
	if _, err := f.st.Audit().Append(t.Context(), store.AuditEntry{
		TS: time.Now(), ActorKind: "automation", ActorID: "fix", Action: "automation.exec", Target: "pi",
		Decision: "allow", Result: "error: connect postgres://app:" + sentinel + "@db failed",
	}); err != nil {
		t.Fatal(err)
	}
	question := aiBody(map[string]any{"question": "why is it slow? DB_PASSWORD=" + sentinel})

	// A preview sends nothing.
	resp := f.do(t, http.MethodPost, "/api/v1/devices/pi/explain", aiBody(map[string]any{"question": "q", "preview": true}), c)
	if resp.StatusCode != http.StatusOK || model.count() != 0 {
		t.Fatalf("preview = %d %s, plugin calls %d", resp.StatusCode, resp.body, model.count())
	}
	if p := decode[ExplainJSON](t, resp); !p.Preview || p.Answer != "" || p.SentBytes == 0 || p.Plugin != "openai" || p.Hosts[0] != testLLMHosts[0] {
		t.Fatalf("preview = %+v", p)
	}

	resp = f.do(t, http.MethodPost, "/api/v1/devices/pi/explain", question, c)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("explain = %d %s", resp.StatusCode, resp.body)
	}
	got := decode[ExplainJSON](t, resp)
	if got.Answer != "The disk is full [device]." || got.Plugin != "openai" || got.Instance != "lab" || got.Model != "llama3.2" || got.Redactions < 2 {
		t.Fatalf("explain = %+v", got)
	}
	if model.count() != 1 || model.asked[0] != "openai/lab" {
		t.Fatalf("plugin calls = %d %v", model.count(), model.asked)
	}
	// What the plugin got is exactly what the answer says was sent, the
	// system prompt first, within the configured bounds.
	var sent plugins.Completion
	if err := json.Unmarshal(model.bodies[0], &sent); err != nil {
		t.Fatal(err)
	}
	if sent.TimeoutSeconds != int(ai.DefaultTimeout/time.Second) {
		t.Errorf("timeout_seconds = %d", sent.TimeoutSeconds)
	}
	want := append([]ai.Message{{Role: "system", Content: got.Sent.System}}, got.Sent.Messages...)
	if len(sent.Messages) != len(want) {
		t.Fatalf("sent %d messages, says %d", len(sent.Messages), len(want))
	}
	for i := range want {
		if sent.Messages[i].Role != want[i].Role || sent.Messages[i].Content != want[i].Content {
			t.Errorf("message %d sent %q, says %q", i, sent.Messages[i].Content, want[i].Content)
		}
		// Redacting again (as plugins.Manager.Complete does) changes nothing:
		// the preview is what the plugin gets.
		if r := ai.Redact(sent.Messages[i].Content); r.Text != sent.Messages[i].Content || r.Count != 0 {
			t.Errorf("message %d is not redacted for good: %d more", i, r.Count)
		}
	}
	user := sent.Messages[1].Content
	for _, s := range []string{"device pi-name", "[device]", "[audit]", "automation.exec", "why is it slow?"} {
		if !strings.Contains(user, s) {
			t.Errorf("the evidence lacks %q", s)
		}
	}
	if strings.Contains(string(model.bodies[0]), sentinel) {
		t.Fatal("a secret reached the plugin")
	}
	if strings.Contains(string(resp.body), sentinel) {
		t.Fatal("a secret is in the answer")
	}

	// Audited: who, the plugin instance, the model and the sizes; never
	// the text.
	entries, err := f.st.Audit().Query(t.Context(), store.AuditFilter{Actions: []string{string(policy.AIExplain)}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	var outcome map[string]any
	for _, e := range entries {
		var d map[string]any
		_ = json.Unmarshal(e.Detail, &d)
		if d["preview"] == false && e.Result == "ok" {
			outcome = d
		}
		if e.Target != "pi" || e.ActorKind != policy.ActorWeb {
			t.Errorf("entry = %+v", e)
		}
	}
	if outcome == nil {
		t.Fatalf("no outcome entry: %+v", entries)
	}
	if outcome["plugin"] != "openai" || outcome["instance"] != "lab" || outcome["model"] != "llama3.2" || outcome["sent_bytes"] == nil ||
		outcome["answer_bytes"] != float64(len(got.Answer)) {
		t.Errorf("detail = %v", outcome)
	}
	text := aiAuditText(t, f.st)
	if strings.Contains(text, "why is it slow") || strings.Contains(text, "The disk is full") {
		t.Error("the question or the answer is in the audit log")
	}
	if strings.Count(text, sentinel) != 1 { // only the planted automation entry
		t.Errorf("the secret is in the audit log %d times", strings.Count(text, sentinel))
	}

	// A log asked for while the agent is away is left out, with a note.
	resp = f.do(t, http.MethodPost, "/api/v1/devices/pi/explain", aiBody(map[string]any{"logs": []string{"systemd:nginx.service"}}), c)
	if g := decode[ExplainJSON](t, resp); resp.StatusCode != http.StatusOK || len(g.Notes) == 0 || !strings.Contains(strings.Join(g.Notes, " "), "systemd:nginx.service") {
		t.Fatalf("explain with a log = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/devices/pi/explain", aiBody(map[string]any{"logs": []string{"nginx"}}), c); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad log source = %d", resp.StatusCode)
	}
	// The CLI names a device as the user knows it: by its name too.
	if resp := f.do(t, http.MethodPost, "/api/v1/devices/pi-name/explain", aiBody(map[string]any{"preview": true}), c); resp.StatusCode != http.StatusOK {
		t.Fatalf("by name = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/devices/nope/explain", `{}`, c); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown device = %d", resp.StatusCode)
	}
}

// A plugin's failure is an error naming what failed: a refusal of the
// provider, a timeout, a plugin not running, a request too large. What the
// provider said is redacted again.
func TestExplainPluginError(t *testing.T) {
	f := newConfigFixture(t, policy.Config{})
	c := sessionCookie(t, f.login(t, testPassword))
	enrollDevice(t, f.st, "pi")
	model := &fakeModel{}
	useModel(t, f, c, model)
	for _, tc := range []struct {
		err    error
		status int
		code   string
		says   string
	}{
		{
			fmt.Errorf("%w: HTTP 401: the provider refused the API key: token=ghp_0123456789abcdefghijABCDEFGHIJ012345", plugins.ErrCommandFailed),
			http.StatusBadGateway, "ai_error", "the provider refused the API key",
		},
		{
			fmt.Errorf("%w: the provider did not answer in time: raise timeout_seconds", plugins.ErrCommandFailed),
			http.StatusGatewayTimeout, "ai_timeout", "raise timeout_seconds",
		},
		{fmt.Errorf("plugin openai: %w", plugins.ErrUnavailable), http.StatusBadGateway, "ai_unavailable", "not running"},
		{fmt.Errorf("plugin openai: %w: 2000000 bytes", plugins.ErrTooLarge), http.StatusBadRequest, "ai_too_large", "lower max_context_bytes"},
		{fmt.Errorf("%w: %s", plugins.ErrCommandFailed, "the model gave no answer"), http.StatusBadGateway, "ai_error", "no answer"},
	} {
		model.err = tc.err
		resp := f.do(t, http.MethodPost, "/api/v1/devices/pi/explain", `{}`, c)
		if resp.StatusCode != tc.status || errorCode(t, resp) != tc.code || !strings.Contains(string(resp.body), tc.says) {
			t.Errorf("%v: %d %s", tc.err, resp.StatusCode, resp.body)
		}
		if strings.Contains(string(resp.body), "ghp_") {
			t.Errorf("a credential in the provider's error was served: %s", resp.body)
		}
	}
}

// Denied by policy: refused, audited, and nothing is gathered or sent.
func TestExplainDenied(t *testing.T) {
	f := newConfigFixture(t, policy.Config{Actors: map[string]map[policy.Class]policy.Mode{
		policy.ActorWeb: {policy.Read: policy.ModeDeny},
	}})
	model := &fakeModel{}
	f.api.llms = model
	storeAI(t, f.st, "plugin: openai\ninstance: lab\n")
	c := sessionCookie(t, f.login(t, testPassword))
	enrollDevice(t, f.st, "pi")
	resp := f.do(t, http.MethodPost, "/api/v1/devices/pi/explain", `{"question":"why"}`, c)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("explain = %d %s, want 403", resp.StatusCode, resp.body)
	}
	if model.count() != 0 {
		t.Fatal("a denied explanation reached the plugin")
	}
	entries, err := f.st.Audit().Query(t.Context(), store.AuditFilter{Actions: []string{string(policy.AIExplain)}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Decision != policy.Deny {
		t.Fatalf("audit = %+v", entries)
	}
}
