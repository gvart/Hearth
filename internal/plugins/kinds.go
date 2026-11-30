// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/gvart/hearth/internal/ai"
)

// The requests the hub sends a plugin of a kind (docs/design/plugin-
// ecosystem.md, Protocol v2): each answered with a result whose data is the
// answer. Only a plugin whose manifest declares the kind gets them.
const (
	typeNotify       = "notify"
	typeMetricsQuery = "metrics.query"
	typeHosts        = "hosts"
	typeComplete     = "complete"
)

// kindOf are the kinds each request is for.
var kindOf = map[string]string{
	typeNotify:       PluginKindNotifier,
	typeMetricsQuery: PluginKindMetricsSource,
	typeHosts:        PluginKindDiscoverySource,
	typeComplete:     PluginKindLLM,
}

// ErrKindNotDeclared is a request of a kind the plugin's manifest does not
// declare: it is never sent.
var ErrKindNotDeclared = errors.New("the plugin does not declare that kind")

// Notification is what a notifier plugin sends.
type Notification struct {
	Channel string `json:"channel,omitempty"`
	Title   string `json:"title,omitempty"`
	Body    string `json:"body"`
	Link    string `json:"link,omitempty"`
	// LinkLabel names Link's button, such as Review; empty for Open.
	LinkLabel string `json:"link_label,omitempty"`
}

// MetricsQuery asks a metrics-source plugin for a series.
type MetricsQuery struct {
	Device string    `json:"device"`
	Metric string    `json:"metric"`
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Step   string    `json:"step,omitempty"`
	// Query is a query in the source's own language (PromQL), instead of
	// Device and Metric.
	Query string `json:"query,omitempty"`
}

// DiscoveredHost is a network host a discovery-source plugin knows.
type DiscoveredHost struct {
	MAC    string `json:"mac,omitempty"`
	IP     string `json:"ip,omitempty"`
	Name   string `json:"name,omitempty"`
	Vendor string `json:"vendor,omitempty"`
	// Seen is when the plugin's source last saw it, in Unix seconds; zero
	// if it does not say.
	Seen int64 `json:"seen,omitempty"`
	// Lease marks a DHCP lease, whose name wins over a network table's.
	Lease bool `json:"lease,omitempty"`
}

// ChatMessage is one message of an llm plugin's completion.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ErrNotifyFromPlugin is a notification a notifier plugin sent, or one
// that would go back to the plugin that sent it.
var ErrNotifyFromPlugin = errors.New("a notification never comes from a notifier plugin, nor goes back to its sender")

// Notify has notifier plugin name's instance send n. One a notifier sent
// (its context: one sent while a notifier delivers another), or that name
// sent itself, is refused; see sentBy.
func (m *Manager) Notify(ctx context.Context, name, instance string, n Notification) error {
	if s, ok := senderOf(ctx); ok && (s.notifier || s.name == name) {
		return fmt.Errorf("plugin %s: %w", name, ErrNotifyFromPlugin)
	}
	_, err := m.kindRequestTo(sentBy(ctx, name, true), name, instance, typeNotify, n)
	return err
}

// QueryMetrics asks metrics-source plugin name's instance for q's series:
// its answer, as JSON.
func (m *Manager) QueryMetrics(ctx context.Context, name, instance string, q MetricsQuery) (json.RawMessage, error) {
	return m.kindRequestTo(ctx, name, instance, typeMetricsQuery, q)
}

// Hosts asks discovery-source plugin name's instance for the network hosts
// it knows.
func (m *Manager) Hosts(ctx context.Context, name, instance string) ([]DiscoveredHost, error) {
	b, err := m.kindRequestTo(ctx, name, instance, typeHosts, struct{}{})
	if err != nil {
		return nil, err
	}
	var out struct {
		Hosts []DiscoveredHost `json:"hosts"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%w: hosts: %w", ErrCommandFailed, err)
	}
	return out.Hosts, nil
}

// Complete asks llm plugin name's instance to complete messages. Their
// credentials are redacted (ai.Redact) before they go to the plugin.
func (m *Manager) Complete(ctx context.Context, name, instance string, messages []ChatMessage, maxTokens int) (string, error) {
	red := make([]ChatMessage, len(messages))
	for i, msg := range messages {
		red[i] = ChatMessage{Role: msg.Role, Content: ai.Redact(msg.Content).Text}
	}
	b, err := m.kindRequestTo(ctx, name, instance, typeComplete, struct {
		Messages  []ChatMessage `json:"messages"`
		MaxTokens int           `json:"max_tokens,omitempty"`
	}{red, maxTokens})
	if err != nil {
		return "", err
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return "", fmt.Errorf("%w: complete: %w", ErrCommandFailed, err)
	}
	return out.Text, nil
}

// kindRequestTo sends a request of type typ, for a kind plugin name declares,
// to its instance: here, or on the master running the instance. The caller
// decided it already (a notification is automation.notify's). The answer
// is the result's data, its secrets scrubbed.
func (m *Manager) kindRequestTo(ctx context.Context, name, instance, typ string, body any) (json.RawMessage, error) {
	kind, ok := kindOf[typ]
	if !ok {
		return nil, fmt.Errorf("%w: no request %q", ErrBadRequest, typ)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	p, man, master, err := m.route(name, CommandRequest{Command: "kind", Instance: instance})
	if err != nil {
		return nil, err
	}
	if !slices.Contains(man.Kinds, kind) {
		return nil, fmt.Errorf("plugin %s: %s: %w", name, kind, ErrKindNotDeclared)
	}
	if master != "" {
		res, err := m.fwd.ForwardCommand(ctx, master, Forwarded{
			Plugin: man.Name, Request: CommandRequest{Command: "kind", Instance: instance},
			Kind: typ, Body: b, Digest: releaseDigest(man),
		})
		return res.Data, err
	}
	return p.kindRequest(ctx, typ, instance, b)
}

// runForwardedKind runs a kind's request another master forwarded here.
func (p *plugin) runForwardedKind(ctx context.Context, f Forwarded) (CommandResult, error) {
	kind, ok := kindOf[f.Kind]
	switch {
	case !ok:
		return CommandResult{}, fmt.Errorf("%w: no request %q", ErrBadRequest, f.Kind)
	case !slices.Contains(p.m.Kinds, kind):
		return CommandResult{}, fmt.Errorf("plugin %s: %s: %w", p.m.Name, kind, ErrKindNotDeclared)
	case releaseDigest(p.m) != f.Digest:
		return CommandResult{}, fmt.Errorf("plugin %s runs another release here: %w", p.m.Name, ErrNotHere)
	}
	data, err := p.kindRequest(ctx, f.Kind, f.Request.Instance, f.Body)
	return CommandResult{Data: data}, err
}

// kindRequest sends the request to the running plugin and waits for its
// result.
func (p *plugin) kindRequest(ctx context.Context, typ, instance string, body json.RawMessage) (json.RawMessage, error) {
	p.mu.Lock()
	pr := p.proc
	p.mu.Unlock()
	if pr == nil {
		return nil, ErrUnavailable
	}
	select {
	case pr.slots <- struct{}{}:
		defer func() { <-pr.slots }()
	default:
		return nil, fmt.Errorf("%w: %d requests in flight", ErrBusy, maxInFlight)
	}
	r, err := pr.request(ctx, message{Type: typ, Instance: instance, Data: body}, typeResult, p.o.CommandTimeout)
	if err != nil {
		return nil, fmt.Errorf("plugin %s %s: %w", p.m.Name, typ, err)
	}
	scrub := p.scrubber()
	switch {
	case !r.OK:
		return nil, fmt.Errorf("%w: %s", ErrCommandFailed, truncate(scrub.Scrub(r.Error), 1024))
	case len(r.Data) > maxData:
		return nil, fmt.Errorf("%w: data larger than %d bytes", ErrCommandFailed, maxData)
	case len(r.Data) == 0:
		return json.RawMessage("{}"), nil
	}
	return scrub.ScrubJSON(r.Data), nil
}
