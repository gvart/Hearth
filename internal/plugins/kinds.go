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
	return pagedHosts(ctx, hostsReadTimeout, func(ctx context.Context, req HostsRequest) (json.RawMessage, error) {
		return m.kindRequestTo(ctx, name, instance, typeHosts, req)
	})
}

// HostsRequest is a hosts request: Paged says the hub reads the answer in
// pages, each answer naming the next page's Cursor in next, until one names
// none. A plugin that does not page answers its whole list, as before.
type HostsRequest struct {
	Paged  bool   `json:"paged"`
	Cursor string `json:"cursor,omitempty"`
}

// Bounds of a paged hosts answer: each page is a result's data (maxData),
// and the pages together hold at most maxHosts hosts (as many as network
// discovery takes from one source), in at most maxHostsPages pages, all read
// within hostsReadTimeout.
const (
	maxHosts         = 4096
	maxHostsPages    = 128
	maxHostsCursor   = 256
	hostsReadTimeout = 2 * time.Minute
)

// pagedHosts reads a hosts answer through request, page after page, the
// whole of it within limit.
func pagedHosts(ctx context.Context, limit time.Duration, request func(context.Context, HostsRequest) (json.RawMessage, error)) ([]DiscoveredHost, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var all []DiscoveredHost
	seen := map[string]bool{}
	req := HostsRequest{Paged: true}
	for page := 1; ; page++ {
		b, err := request(ctx, req)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("%w: hosts: not read within %s: %w", ErrCommandFailed, limit, err)
			}
			return nil, err
		}
		var out struct {
			Hosts []DiscoveredHost `json:"hosts"`
			Next  string           `json:"next"`
		}
		if err := json.Unmarshal(b, &out); err != nil {
			return nil, fmt.Errorf("%w: hosts: %w", ErrCommandFailed, err)
		}
		if len(all)+len(out.Hosts) > maxHosts {
			return nil, fmt.Errorf("%w: hosts: more than %d", ErrCommandFailed, maxHosts)
		}
		all = append(all, out.Hosts...)
		switch {
		case out.Next == "":
			return all, nil
		case page >= maxHostsPages:
			return nil, fmt.Errorf("%w: hosts: more than %d pages", ErrCommandFailed, maxHostsPages)
		case len(out.Hosts) == 0:
			return nil, fmt.Errorf("%w: hosts: a page of no hosts names a next page", ErrCommandFailed)
		case out.Next == req.Cursor || seen[out.Next] || len(out.Next) > maxHostsCursor:
			return nil, fmt.Errorf("%w: hosts: a page names no next page of its own", ErrCommandFailed)
		}
		seen[out.Next] = true
		req.Cursor = out.Next
	}
}

// Completion is what an llm plugin is asked to complete: the conversation,
// the first message of role system for the instructions.
type Completion struct {
	Messages  []ChatMessage `json:"messages"`
	MaxTokens int           `json:"max_tokens,omitempty"`
	// TimeoutSeconds is how long the hub waits for the answer, and the
	// bound the plugin gives its call to the model; 0 is the plugins'
	// command timeout.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// Answer is an llm plugin's completion.
type Answer struct {
	Text         string `json:"text"`
	Model        string `json:"model,omitempty"`
	StopReason   string `json:"stop_reason,omitempty"`
	InputTokens  int    `json:"input_tokens,omitempty"`
	OutputTokens int    `json:"output_tokens,omitempty"`
}

// Limits of a completion.
const (
	// MaxCompletion bounds a completion's request as sent to the plugin,
	// JSON: the line of its message must fit in what the SDK reads (1 MiB),
	// with room for the envelope.
	MaxCompletion = 1<<20 - 8<<10
	// maxCompleteTimeout bounds how long a completion is waited for.
	maxCompleteTimeout = time.Hour
	// completeGrace is how much longer than the plugin's own call the hub
	// waits: the plugin's error, which says what failed, comes first.
	completeGrace = 10 * time.Second
)

// ErrTooLarge is a completion larger than a plugin takes.
var ErrTooLarge = errors.New("the request is larger than a plugin takes")

// Complete asks llm plugin name's instance to complete c. Its credentials
// are redacted (ai.Redact) before it goes to the plugin, whatever the
// caller did; a request over MaxCompletion is refused, never cut.
func (m *Manager) Complete(ctx context.Context, name, instance string, c Completion) (Answer, error) {
	red := c
	red.Messages = make([]ChatMessage, len(c.Messages))
	for i, msg := range c.Messages {
		red.Messages[i] = ChatMessage{Role: msg.Role, Content: ai.Redact(msg.Content).Text}
	}
	if red.TimeoutSeconds < 0 || time.Duration(red.TimeoutSeconds)*time.Second > maxCompleteTimeout {
		return Answer{}, fmt.Errorf("%w: timeout_seconds must be between 1 and %d", ErrBadRequest, int(maxCompleteTimeout.Seconds()))
	}
	if b, err := json.Marshal(red); err == nil && len(b) > MaxCompletion {
		return Answer{}, fmt.Errorf("plugin %s: %w: %d bytes, at most %d", name, ErrTooLarge, len(b), MaxCompletion)
	}
	b, err := m.kindRequestTo(ctx, name, instance, typeComplete, red)
	if err != nil {
		return Answer{}, err
	}
	var out Answer
	if err := json.Unmarshal(b, &out); err != nil {
		return Answer{}, fmt.Errorf("%w: complete: %w", ErrCommandFailed, err)
	}
	return out, nil
}

// kindTimeout is how long the hub waits for the answer to a request of type
// typ with body: a completion's own timeout and completeGrace, or the
// command timeout.
func (p *plugin) kindTimeout(typ string, body json.RawMessage) time.Duration {
	if typ != typeComplete {
		return p.o.CommandTimeout
	}
	var c struct {
		TimeoutSeconds int `json:"timeout_seconds"`
	}
	if json.Unmarshal(body, &c) != nil || c.TimeoutSeconds <= 0 {
		return p.o.CommandTimeout
	}
	return min(time.Duration(c.TimeoutSeconds)*time.Second, maxCompleteTimeout) + completeGrace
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
	r, err := pr.request(ctx, message{Type: typ, Instance: instance, Data: body}, typeResult, p.kindTimeout(typ, body))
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
