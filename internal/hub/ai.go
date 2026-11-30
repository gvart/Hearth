// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gvart/hearth/internal/ai"
	"github.com/gvart/hearth/internal/automation"
	"github.com/gvart/hearth/internal/hubconfig"
	"github.com/gvart/hearth/internal/metrics"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
	"github.com/gvart/hearth/internal/store"
)

// Limits of an explanation's evidence.
const (
	maxExplainBody   = 8 << 10
	maxExplainLogs   = 3
	explainLogTail   = 200
	explainAuditRows = 30
	explainMetrics   = 6 * time.Hour
	// explainLogWait bounds how long a log tail is read: the agent sends
	// the tail at once, then follows the source.
	explainLogWait  = 3 * time.Second
	explainLogQuiet = 500 * time.Millisecond
)

// aiRoutes registers the AI API, with the store's configuration documents:
// ai.yaml is one, sealed. Without documents AI is not served, and the web UI
// reads the 404 as off.
func (a *api) aiRoutes(mux *http.ServeMux) {
	if !a.configEditable() {
		return
	}
	mux.Handle("GET /api/v1/ai", a.auth(a.getAIConfig))
	mux.Handle("PUT /api/v1/ai/config", a.auth(a.putAIConfig))
	mux.Handle("POST /api/v1/devices/{id}/explain", a.auth(a.explainDevice))
	a.aiAutomationRoutes(mux)
	a.aiRunbookRoutes(mux)
}

// LLMs are the plugins AI asks: plugins.Manager. The hub builds and
// redacts every prompt; an instance of a plugin of kind llm only carries it
// to the model.
type LLMs interface {
	Complete(ctx context.Context, plugin, instance string, c plugins.Completion) (plugins.Answer, error)
	// Running are the plugins' manifests, with every instance.
	Running() []plugins.Manifest
}

// AIChoiceJSON is an instance of a plugin of kind llm that AI may ask.
type AIChoiceJSON struct {
	Plugin   string `json:"plugin"`
	Instance string `json:"instance"`
	// Hosts are where it sends what it is asked: the hosts its settings
	// grant, else the ones its manifest names.
	Hosts []string `json:"hosts"`
}

// aiChoices are the instances of the plugins of kind llm, sorted.
func (a *api) aiChoices() []AIChoiceJSON {
	out := []AIChoiceJSON{}
	if a.llms == nil {
		return out
	}
	for _, man := range a.llms.Running() {
		if !slices.Contains(man.Kinds, plugins.PluginKindLLM) {
			continue
		}
		for _, in := range man.Instances {
			hosts := slices.Clone(in.Hosts)
			if len(hosts) == 0 {
				hosts = plugins.HTTPAllow(man.Host)
			}
			if hosts == nil {
				hosts = []string{}
			}
			out = append(out, AIChoiceJSON{Plugin: man.Name, Instance: in.ID, Hosts: hosts})
		}
	}
	slices.SortFunc(out, func(x, y AIChoiceJSON) int {
		return strings.Compare(x.Plugin+"/"+x.Instance, y.Plugin+"/"+y.Instance)
	})
	return out
}

// aiHosts are where cfg's instance sends what it is asked; none if it is
// not set up.
func (a *api) aiHosts(cfg ai.Config) []string {
	for _, c := range a.aiChoices() {
		if c.Plugin == cfg.Plugin && c.Instance == cfg.Instance {
			return c.Hosts
		}
	}
	return []string{}
}

// AIConfigJSON is ai.yaml as the web UI and the CLI see it, and the llm
// plugin instances it may name.
type AIConfigJSON struct {
	Enabled  bool   `json:"enabled"`
	Plugin   string `json:"plugin"`
	Instance string `json:"instance"`
	// Hosts are where the instance sends what it is asked.
	Hosts []string `json:"hosts"`
	// Missing is an instance ai.yaml names that is not set up (removed, or
	// its plugin uninstalled): AI fails until another is picked.
	Missing         bool `json:"missing"`
	MaxTokens       int  `json:"max_tokens"`
	TimeoutSeconds  int  `json:"timeout_seconds"`
	MaxContextBytes int  `json:"max_context_bytes"`
	// Legacy is a stored ai.yaml that names a provider, from before the
	// providers moved to plugins: AI is off until an instance is picked.
	Legacy bool `json:"legacy"`
	// Choices are the instances of the plugins of kind llm.
	Choices []AIChoiceJSON `json:"choices"`
	// Revision is the stored document's, for an edit to name.
	Revision string `json:"revision"`
}

func (a *api) aiConfigJSON(c ai.Config, legacy bool, revision string) AIConfigJSON {
	out := AIConfigJSON{
		Enabled: c.Enabled(), Plugin: c.Plugin, Instance: c.Instance, Hosts: []string{},
		MaxTokens: c.MaxTokens, TimeoutSeconds: c.TimeoutSeconds, MaxContextBytes: c.MaxContextBytes,
		Legacy: legacy, Choices: a.aiChoices(), Revision: revision,
	}
	if c.Enabled() {
		i := slices.IndexFunc(out.Choices, func(ch AIChoiceJSON) bool { return ch.Plugin == c.Plugin && ch.Instance == c.Instance })
		if i < 0 {
			out.Missing = true
		} else {
			out.Hosts = out.Choices[i].Hosts
		}
	}
	return out
}

// storedAI is the stored ai.yaml, parsed, whether it is a legacy one, and
// its revision; off without one.
func storedAI(current []hubconfig.Doc) (ai.Config, bool, string, error) {
	doc, _ := docOf(current, store.ConfigAI, hubconfig.AIFile)
	c, legacy, err := ai.ParseStored(doc.Content)
	if err != nil {
		return ai.Config{}, false, "", configInvalid{errors.New(hubconfig.AIFile + ": the stored file does not load: fix it with `hearth config import`")}
	}
	return c, legacy, automation.Revision(doc.Content), nil
}

func (a *api) aiConfig(ctx context.Context) (ai.Config, bool, string, error) {
	current, err := a.loadConfig(ctx)
	if err != nil {
		return ai.Config{}, false, "", err
	}
	return storedAI(current)
}

func (a *api) getAIConfig(w http.ResponseWriter, r *http.Request) {
	c, legacy, rev, err := a.aiConfig(r.Context())
	if err != nil {
		a.writeConfigError(w, r, "read the AI settings", err)
		return
	}
	writeJSON(w, http.StatusOK, a.aiConfigJSON(c, legacy, rev))
}

// aiConfigBody is an edit of ai.yaml. An empty plugin turns AI off.
type aiConfigBody struct {
	Plugin          string `json:"plugin"`
	Instance        string `json:"instance"`
	MaxTokens       int    `json:"max_tokens"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
	MaxContextBytes int    `json:"max_context_bytes"`
	// Revision is the revision the edit started from.
	Revision string `json:"revision"`
}

// putAIConfig writes ai.yaml: sensitive, as config.import by the web actor
// with the password again, since it decides where the hub sends what it
// knows. The instance must be one of a plugin of kind llm that is set up.
func (a *api) putAIConfig(w http.ResponseWriter, r *http.Request) {
	var body aiConfigBody
	if !decodeJSON(w, r, maxTokenBody, &body, `{"plugin": "openai|anthropic|", "instance": "...", "max_tokens": 0}`) {
		return
	}
	next := ai.Config{
		Plugin: strings.TrimSpace(body.Plugin), Instance: strings.TrimSpace(body.Instance), MaxTokens: body.MaxTokens,
		TimeoutSeconds: body.TimeoutSeconds, MaxContextBytes: body.MaxContextBytes,
	}
	if !next.Enabled() {
		next = ai.Config{}
	} else if !slices.ContainsFunc(a.aiChoices(), func(c AIChoiceJSON) bool { return c.Plugin == next.Plugin && c.Instance == next.Instance }) {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf(
			"%s/%s is not an instance of a plugin of kind llm: set one up first (Platforms → Connect platform)", next.Plugin, next.Instance))
		return
	}
	id := store.ConfigDocID(store.ConfigAI, hubconfig.AIFile)
	hosts := a.aiHosts(next)
	err := a.writeConfig(r, configWrite{
		build: func(current []hubconfig.Doc) ([]hubconfig.Doc, error) {
			_, _, rev, err := storedAI(current)
			if err != nil {
				return nil, err
			}
			if body.Revision != rev {
				return nil, errConfigChanged
			}
			b, err := next.Marshal()
			if err != nil {
				return nil, err
			}
			return []hubconfig.Doc{{Kind: store.ConfigAI, Name: hubconfig.AIFile, Content: b}}, nil
		},
		sensitive: true, target: id,
		detail: map[string]any{"documents": []string{id}, "plugin": next.Plugin, "instance": next.Instance, "hosts": hosts},
	})
	if err != nil {
		a.writeConfigError(w, r, "save the AI settings", err)
		return
	}
	c, legacy, rev, err := a.aiConfig(r.Context())
	if err != nil {
		a.writeConfigError(w, r, "read the AI settings", err)
		return
	}
	writeJSON(w, http.StatusOK, a.aiConfigJSON(c, legacy, rev))
}

// errAIOff refuses a question while AI is off.
var errAIOff = errors.New("AI is off: pick an instance of an llm plugin first (Settings → AI)")

// aiOn reads the AI settings for a question: false, answered, when they
// cannot be read or AI is off.
func (a *api) aiOn(w http.ResponseWriter, r *http.Request) (ai.Config, bool) {
	cfg, legacy, _, err := a.aiConfig(r.Context())
	if err != nil {
		a.writeConfigError(w, r, "read the AI settings", err)
		return ai.Config{}, false
	}
	if !cfg.Enabled() {
		msg := errAIOff.Error()
		if legacy {
			msg = ai.ErrLegacy.Error()
		}
		writeError(w, http.StatusConflict, "ai_off", msg)
		return ai.Config{}, false
	}
	return cfg, true
}

// AISentJSON says who a question went to: the llm plugin instance, the
// hosts it sends to, and the model that answered (once one did).
type AISentJSON struct {
	Plugin   string   `json:"plugin"`
	Instance string   `json:"instance"`
	Hosts    []string `json:"hosts"`
	Model    string   `json:"model"`
}

// Where names who a question went to, as the CLI says it: the plugin
// instance, the model that answered, the hosts.
func (s AISentJSON) Where() string {
	w := s.Plugin + "/" + s.Instance
	if s.Model != "" {
		w += " (" + s.Model + ")"
	}
	if len(s.Hosts) > 0 {
		w += " at " + strings.Join(s.Hosts, ", ")
	}
	return w
}

// aiSent is who a question under cfg goes to, and its audit detail.
func (a *api) aiSent(cfg ai.Config, preview bool) (AISentJSON, map[string]any) {
	hosts := a.aiHosts(cfg)
	return AISentJSON{Plugin: cfg.Plugin, Instance: cfg.Instance, Hosts: hosts},
		map[string]any{"plugin": cfg.Plugin, "instance": cfg.Instance, "hosts": hosts, "preview": preview}
}

// llmGrace is how much longer than cfg's timeout a question waits: the
// plugin's own error, which says what failed, comes first.
const llmGrace = 20 * time.Second

// errLLMTimeout is a model that did not answer within the timeout.
var errLLMTimeout = errors.New("the model did not answer in time: raise timeout_seconds, or use a smaller model")

// complete asks cfg's llm plugin instance req. req was redacted when it
// was prepared (ai.Prepare*), and plugins.Manager.Complete redacts it again
// before it goes to the plugin: nothing unredacted ever reaches one.
func (a *api) complete(ctx context.Context, cfg ai.Config, req ai.Request) (plugins.Answer, error) {
	if a.llms == nil {
		return plugins.Answer{}, fmt.Errorf("plugin %s: %w", cfg.Plugin, plugins.ErrUnavailable)
	}
	msgs := make([]plugins.ChatMessage, 0, len(req.Messages)+1)
	if req.System != "" {
		msgs = append(msgs, plugins.ChatMessage{Role: "system", Content: req.System})
	}
	for _, m := range req.Messages {
		msgs = append(msgs, plugins.ChatMessage{Role: m.Role, Content: m.Content})
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout()+llmGrace)
	defer cancel()
	ans, err := a.llms.Complete(ctx, cfg.Plugin, cfg.Instance, plugins.Completion{
		Messages: msgs, MaxTokens: req.MaxTokens, TimeoutSeconds: int(cfg.Timeout() / time.Second),
	})
	switch {
	case err == nil && strings.TrimSpace(ans.Text) == "":
		return plugins.Answer{}, fmt.Errorf("plugin %s: %w", cfg.Plugin, ai.ErrNoAnswer)
	case err == nil:
		return ans, nil
	case errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil,
		errors.Is(err, plugins.ErrCommandFailed) && strings.Contains(err.Error(), "did not answer in time"):
		return plugins.Answer{}, fmt.Errorf("%w (%s)", errLLMTimeout, ai.Redact(err.Error()).Text)
	}
	// What the provider said may quote what it was sent: redacted again.
	return plugins.Answer{}, llmError{msg: ai.Redact(err.Error()).Text, err: err}
}

// llmError is an llm plugin's error, its text redacted.
type llmError struct {
	msg string
	err error
}

func (e llmError) Error() string { return e.msg }
func (e llmError) Unwrap() error { return e.err }

// ExplainRequestJSON asks why a device misbehaves.
type ExplainRequestJSON struct {
	// Question is the operator's; empty asks whether anything is wrong.
	Question string `json:"question"`
	// Logs are log sources (manager:name) whose tail to include, each read
	// as its own device.logs action.
	Logs []string `json:"logs"`
	// Preview gathers and redacts the evidence and sends nothing.
	Preview bool `json:"preview"`
}

// ExplainJSON is an explanation, with exactly what was sent for it.
type ExplainJSON struct {
	AISentJSON
	// Answer is the model's text, shown as plain text; empty for a preview.
	Answer string `json:"answer"`
	// Sent is the request as sent to the plugin, after redaction.
	Sent       ai.Request `json:"sent"`
	SentBytes  int        `json:"sent_bytes"`
	Redactions int        `json:"redactions"`
	// Truncated names the evidence sections cut to fit.
	Truncated []string `json:"truncated"`
	// Notes say what could not be gathered, such as a log the agent would
	// not stream.
	Notes        []string `json:"notes"`
	Preview      bool     `json:"preview"`
	InputTokens  int      `json:"input_tokens,omitempty"`
	OutputTokens int      `json:"output_tokens,omitempty"`
}

// explainDevice gathers what the hub knows of a device, redacts it, and asks
// the configured model what is wrong: ai.explain, a read, decided and
// audited before anything is gathered. The audit entry names the plugin
// instance, the hosts, the model and the sizes, never the question, the
// evidence or the answer. The model never acts: its answer is text.
func (a *api) explainDevice(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var body ExplainRequestJSON
	if !decodeJSON(w, r, maxExplainBody, &body, `{"question": "...", "logs": ["systemd:nginx.service"], "preview": false}`) {
		return
	}
	body.Logs = slices.Compact(slices.Sorted(slices.Values(body.Logs)))
	if len(body.Logs) > maxExplainLogs {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("at most %d log sources", maxExplainLogs))
		return
	}
	for _, src := range body.Logs {
		if m, n, ok := strings.Cut(src, ":"); !ok || m == "" || n == "" {
			writeError(w, http.StatusBadRequest, "bad_request", "a log source is manager:name, such as systemd:nginx.service")
			return
		}
	}
	cfg, ok := a.aiOn(w, r)
	if !ok {
		return
	}
	d, err := findDevice(ctx, a.store.Devices(), r.PathValue("id")) // its id, name or hostname
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "no such device")
		return
	}
	if err != nil {
		a.writeActionError(w, r, "explain", err)
		return
	}

	sent, detail := a.aiSent(cfg, body.Preview)
	out := ExplainJSON{AISentJSON: sent, Preview: body.Preview}
	if len(body.Logs) > 0 {
		detail["logs"] = body.Logs
	}
	err = a.policy.Do(ctx, policy.Request{
		ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: policy.AIExplain, Target: d.ID,
		Detail: detail, RecordOutcome: true,
	}, func(ctx context.Context) error {
		sections, notes := a.explainEvidence(ctx, r, d, body.Logs)
		p := ai.PrepareExplain(ai.Explain{Subject: deviceSubject(d), Question: body.Question, Sections: sections}, cfg.ContextBytes())
		p.Request.MaxTokens = cfg.MaxTokens
		out.Sent, out.SentBytes, out.Redactions, out.Notes = p.Request, p.Request.Size(), p.Redactions, notes
		out.Truncated = p.Truncated
		// The outcome entry reads detail as it is when fn returns.
		detail["sent_bytes"], detail["redactions"] = out.SentBytes, out.Redactions
		if body.Preview {
			return nil
		}
		resp, err := a.complete(ctx, cfg, p.Request)
		if err != nil {
			return err
		}
		out.Answer, out.Model, out.InputTokens, out.OutputTokens = resp.Text, resp.Model, resp.InputTokens, resp.OutputTokens
		detail["model"], detail["answer_bytes"], detail["input_tokens"], detail["output_tokens"] = resp.Model, len(resp.Text), resp.InputTokens, resp.OutputTokens
		return nil
	})
	if err != nil {
		a.writeExplainError(w, r, err)
		return
	}
	if out.Notes == nil {
		out.Notes = []string{}
	}
	if out.Truncated == nil {
		out.Truncated = []string{}
	}
	writeJSON(w, http.StatusOK, out)
}

// writeExplainError answers a failed question. A plugin's error names what
// failed, never the key: the plugin manager scrubs its secrets.
func (a *api) writeExplainError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errLLMTimeout):
		writeError(w, http.StatusGatewayTimeout, "ai_timeout", err.Error())
	case errors.Is(err, plugins.ErrTooLarge):
		writeError(w, http.StatusBadRequest, "ai_too_large", err.Error()+": lower max_context_bytes")
	case errors.Is(err, plugins.ErrCommandFailed), errors.Is(err, ai.ErrNoAnswer):
		writeError(w, http.StatusBadGateway, "ai_error", err.Error())
	case errors.Is(err, plugins.ErrUnavailable), errors.Is(err, plugins.ErrBusy), errors.Is(err, plugins.ErrNotFound),
		errors.Is(err, plugins.ErrKindNotDeclared), errors.Is(err, plugins.ErrBadRequest):
		writeError(w, http.StatusBadGateway, "ai_unavailable", err.Error())
	default:
		a.writeActionError(w, r, "explain", err)
	}
}

func deviceSubject(d store.Device) string {
	s := "device " + d.Name
	if d.Hostname != "" && d.Hostname != d.Name {
		s += " (" + d.Hostname + ")"
	}
	return s
}

// explainEvidence gathers the evidence about d, most useful first, and notes
// on what could not be had. Nothing here fails the explanation.
func (a *api) explainEvidence(ctx context.Context, r *http.Request, d store.Device, logs []string) ([]ai.Section, []string) {
	var notes []string
	sections := []ai.Section{{ID: "device", Title: "Device facts and status", Body: a.deviceEvidence(d)}}
	if body, note := a.metricsEvidence(ctx, d.ID); note != "" {
		notes = append(notes, note)
	} else {
		sections = append(sections, ai.Section{ID: "metrics", Title: "Metrics over the last 6 hours", Body: body})
	}
	if body, err := a.auditEvidence(ctx, d); err != nil {
		notes = append(notes, "the audit log could not be read")
	} else {
		sections = append(sections, ai.Section{ID: "audit", Title: "Recent audit log entries about it, newest first", Body: body})
	}
	for _, src := range logs {
		body, err := a.logEvidence(ctx, r, d.ID, src)
		if err != nil {
			notes = append(notes, fmt.Sprintf("log %s left out: %s", src, logNote(err)))
			continue
		}
		sections = append(sections, ai.Section{ID: "log:" + src, Title: "Last lines of the log " + src, Body: body, KeepTail: true})
	}
	return sections, notes
}

func (a *api) deviceEvidence(d store.Device) string {
	now := a.now()
	var b strings.Builder
	line := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\n", k, v)
		}
	}
	line("name", d.Name)
	line("id", d.ID)
	line("hostname", d.Hostname)
	line("status", d.Status)
	if !d.LastSeen.IsZero() {
		line("last seen", fmt.Sprintf("%s (%s ago)", d.LastSeen.UTC().Format(time.RFC3339), now.Sub(d.LastSeen).Round(time.Second)))
	}
	if !d.BootTime.IsZero() {
		line("booted", fmt.Sprintf("%s (up %s)", d.BootTime.UTC().Format(time.RFC3339), now.Sub(d.BootTime).Round(time.Minute)))
	}
	if !d.FirstSeen.IsZero() {
		line("enrolled", d.FirstSeen.UTC().Format(time.RFC3339))
	}
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range d.Labels {
			if !yield(k) {
				return
			}
		}
	})
	for _, k := range keys {
		line("label "+k, d.Labels[k])
	}
	var f Facts
	if len(d.Facts) > 0 && json.Unmarshal(d.Facts, &f) == nil {
		line("os", strings.TrimSpace(f.OS+" "+f.Arch))
		line("kernel", f.Kernel)
		line("agent", f.AgentVersion)
		if f.RolledBackFrom != "" {
			line("agent upgrade rolled back from", f.RolledBackFrom)
		}
		if f.CPUCores > 0 {
			line("cpu", fmt.Sprintf("%s, %d cores", f.CPUModel, f.CPUCores))
		}
		if f.MemTotalBytes > 0 {
			line("memory", fmt.Sprintf("%.1f GiB", float64(f.MemTotalBytes)/(1<<30)))
		}
		for _, disk := range f.Disks {
			use := ""
			if disk.UsedBytes > 0 && disk.TotalBytes > 0 {
				use = fmt.Sprintf(", %.0f%% used", 100*float64(disk.UsedBytes)/float64(disk.TotalBytes))
			}
			line("disk "+disk.Mountpoint, fmt.Sprintf("%s %s, %.1f GiB%s", disk.Device, disk.FSType, float64(disk.TotalBytes)/(1<<30), use))
		}
		for _, i := range f.Interfaces {
			line("interface "+i.Name, strings.Join(i.IPs, " "))
		}
	}
	return b.String()
}

// metricsEvidence summarises each known metric of the last hours: newest,
// lowest, average and highest. A note says why there is none.
func (a *api) metricsEvidence(ctx context.Context, device string) (string, string) {
	if a.metrics == nil {
		return "", "the hub keeps no metrics"
	}
	end := a.now()
	names := make([]string, 0, len(metrics.Known))
	for _, s := range metrics.Known {
		names = append(names, s.Key)
	}
	series, err := a.metrics.Query(ctx, device, names, end.Add(-explainMetrics), end, 10*time.Minute)
	if err != nil {
		return "", "the metrics could not be read"
	}
	var b strings.Builder
	for _, s := range metrics.Known {
		pts := series[s.Key]
		if len(pts) == 0 {
			continue
		}
		lo, hi, sum := pts[0], pts[0], 0.0
		for _, p := range pts {
			sum += p.V
			if p.V < lo.V {
				lo = p
			}
			if p.V > hi.V {
				hi = p
			}
		}
		last := pts[len(pts)-1]
		fmt.Fprintf(&b, "%s (%s): now %.1f (at %s), min %.1f, avg %.1f, max %.1f at %s\n", s.Name, s.Unit,
			last.V, last.T.UTC().Format("15:04"), lo.V, sum/float64(len(pts)), hi.V, hi.T.UTC().Format("15:04"))
	}
	if b.Len() == 0 {
		return "", "no metrics from this device in the last 6 hours"
	}
	return b.String(), ""
}

// auditEvidence lists the latest audit entries whose target is the device,
// by id, name or hostname (automations name devices), leaving out the
// explanations themselves.
func (a *api) auditEvidence(ctx context.Context, d store.Device) (string, error) {
	targets := slices.Compact(slices.Sorted(slices.Values(slices.DeleteFunc([]string{d.ID, d.Name, d.Hostname}, func(s string) bool { return s == "" }))))
	entries, err := a.store.Audit().Query(ctx, store.AuditFilter{Targets: targets}, explainAuditRows*2)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	n := 0
	for _, e := range entries {
		if e.Action == string(policy.AIExplain) || n == explainAuditRows {
			continue
		}
		n++
		fmt.Fprintf(&b, "%s %s %s/%s %s: %s\n", e.TS.UTC().Format(time.RFC3339), e.Action, e.ActorKind, e.ActorID, e.Decision, e.Result)
	}
	if n == 0 {
		return "(none)", nil
	}
	return b.String(), nil
}

// logEvidence reads the tail of a log source of the device: device.logs of
// its own, as the log viewer opens it, with the agent's ceiling checked
// first.
func (a *api) logEvidence(ctx context.Context, r *http.Request, device, source string) (string, error) {
	if a.agents == nil {
		return "", ErrAgentNotConnected
	}
	manager, name, _ := strings.Cut(source, ":")
	src := &agentv1.LogSource{Manager: manager, Name: name}
	var stream *LogStream
	err := a.policy.Do(ctx, policy.Request{
		ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: policy.DeviceLogs, Target: device,
		Detail:   map[string]any{"source": source, "tail": explainLogTail, "for": string(policy.AIExplain)},
		Precheck: func(ctx context.Context) error { return a.agents.CheckLogs(ctx, device, src) },
	}, func(ctx context.Context) error {
		var err error
		stream, err = a.agents.Logs(ctx, device, src, explainLogTail)
		return err
	})
	if stream != nil {
		defer stream.Close()
	}
	if err != nil {
		return "", err
	}
	var b strings.Builder
	deadline := time.NewTimer(explainLogWait)
	defer deadline.Stop()
	var quiet <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return b.String(), nil
		case <-quiet:
			return b.String(), nil
		case <-stream.Disconnected():
			return b.String(), nil
		case <-stream.Ready():
			for m := stream.Take(); m != nil; m = stream.Take() {
				for _, l := range m.GetLines() {
					b.WriteString(l.GetText())
					b.WriteByte('\n')
				}
				if m.GetEnd() {
					if e := m.GetError(); e != "" && b.Len() == 0 {
						return "", errors.New(e)
					}
					return b.String(), nil
				}
			}
			// The tail came: whatever follows within a moment is new.
			quiet = time.After(explainLogQuiet)
		}
	}
}

// logNote says why a log was left out, without internals.
func logNote(err error) string {
	switch {
	case errors.Is(err, ErrAgentNotConnected):
		return "the device's agent is not connected to this hub"
	case errors.Is(err, policy.ErrDenied):
		return err.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "it did not answer in time"
	}
	return "it could not be read"
}
