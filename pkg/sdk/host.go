// SPDX-License-Identifier: Apache-2.0

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// The host functions of protocol 2 beyond the network (docs/plugins.md, Host
// functions). Each needs its atom in the manifest's permissions: kv,
// inventory: write, metrics: write, notify: send, devices: read, events.
// A WASM plugin calls them through the hub's hearth.call; an exec plugin
// with a call message on stdout. instance names the plugin's instance the
// call is for; "" is the only one it runs, if it runs one.

// HearthDevice is what the hub gives a plugin of one of its devices.
type HearthDevice struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind,omitempty"`
	Hostname  string   `json:"hostname,omitempty"`
	OS        string   `json:"os,omitempty"`
	Arch      string   `json:"arch,omitempty"`
	Online    bool     `json:"online"`
	Addresses []string `json:"addresses,omitempty"`
	MACs      []string `json:"macs,omitempty"`
}

// Sample is one metric sample of one of the plugin's devices.
type Sample struct {
	Device string  `json:"device"`
	Metric string  `json:"metric"`
	Value  float64 `json:"value"`
}

// Event is a hub event the plugin subscribed to: device.online or
// device.offline, and the Hearth device's id.
type Event struct {
	Name   string
	Device string
}

// KVGet returns the value of key in the instance's key/value store, and
// whether it is set.
func (p *Plugin) KVGet(ctx context.Context, instance, key string) ([]byte, bool, error) {
	var r struct {
		Found bool   `json:"found"`
		Value []byte `json:"value"`
	}
	err := p.hostCall(ctx, "kv.get", map[string]any{"instance": instance, "key": key}, &r)
	return r.Value, r.Found, err
}

// KVPut sets key to value, within the quota the manifest's kv names. A key
// or value holding a secret of the plugin's instances is refused.
func (p *Plugin) KVPut(ctx context.Context, instance, key string, value []byte) error {
	return p.hostCall(ctx, "kv.put", map[string]any{"instance": instance, "key": key, "value": value}, nil)
}

// KVDelete deletes key, if it is set.
func (p *Plugin) KVDelete(ctx context.Context, instance, key string) error {
	return p.hostCall(ctx, "kv.delete", map[string]any{"instance": instance, "key": key}, nil)
}

// KVList returns the instance's keys that start with prefix, sorted, up to
// 1,000.
func (p *Plugin) KVList(ctx context.Context, instance, prefix string) ([]string, error) {
	var r struct {
		Keys []string `json:"keys"`
	}
	err := p.hostCall(ctx, "kv.list", map[string]any{"instance": instance, "prefix": prefix}, &r)
	return r.Keys, err
}

// PutInventory reports the plugin's devices, as SetDevices does, through
// the inventory.put host function.
func (p *Plugin) PutInventory(ctx context.Context, instance string, devices []Device) error {
	if devices == nil {
		devices = []Device{}
	}
	return p.hostCall(ctx, "inventory.put", map[string]any{"instance": instance, "devices": devices}, nil)
}

// PutMetrics records samples of the plugin's devices in the hub's metrics
// store: at most 1,000 a minute.
func (p *Plugin) PutMetrics(ctx context.Context, instance string, samples []Sample) error {
	return p.hostCall(ctx, "metrics.put", map[string]any{"instance": instance, "samples": samples}, nil)
}

// SendNotification sends a notification to one of the hub's notification
// channels. Every send is audited.
func (p *Plugin) SendNotification(ctx context.Context, instance, channel, title, body string) error {
	return p.hostCall(ctx, "notify.send", map[string]any{"instance": instance, "channel": channel, "title": title, "body": body}, nil)
}

// ListDevices lists Hearth's devices: names, addresses and online state.
func (p *Plugin) ListDevices(ctx context.Context, instance string) ([]HearthDevice, error) {
	var r struct {
		Devices []HearthDevice `json:"devices"`
	}
	err := p.hostCall(ctx, "devices.list", map[string]any{"instance": instance}, &r)
	return r.Devices, err
}

// GetDevice returns Hearth's device id.
func (p *Plugin) GetDevice(ctx context.Context, instance, id string) (HearthDevice, error) {
	var d HearthDevice
	err := p.hostCall(ctx, "devices.get", map[string]any{"instance": instance, "id": id}, &d)
	return d, err
}

// Subscribe asks for the events named, among those the manifest's events
// permission names: HandleEvent gets them until the plugin stops.
func (p *Plugin) Subscribe(ctx context.Context, instance string, events ...string) error {
	return p.hostCall(ctx, "events.subscribe", map[string]any{"instance": instance, "events": events}, nil)
}

// callResult delivers a call.result to the call waiting for it.
func (p *Plugin) callResult(m message) {
	p.mu.Lock()
	ch := p.calls[m.ID]
	p.mu.Unlock()
	if ch != nil {
		select {
		case ch <- m:
		default:
		}
	}
}

// endCalls ends the calls waiting: the session is over.
func (p *Plugin) endCalls() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, ch := range p.calls {
		close(ch)
		delete(p.calls, id)
	}
}

// Notification is what the hub asks a plugin of kind notifier to send.
type Notification struct {
	Instance string `json:"-"`
	Channel  string `json:"channel,omitempty"`
	Title    string `json:"title,omitempty"`
	Body     string `json:"body"`
	Link     string `json:"link,omitempty"`
	// LinkLabel names Link's button where the provider shows one, such as
	// Review; empty means Open.
	LinkLabel string `json:"link_label,omitempty"`
}

// MetricsQuery is what the hub asks a plugin of kind metrics-source for.
type MetricsQuery struct {
	Instance string `json:"-"`
	Device   string `json:"device"`
	Metric   string `json:"metric"`
	From     string `json:"from"`
	To       string `json:"to"`
	Step     string `json:"step,omitempty"`
	// Query is a query in the source's own language (PromQL for
	// Prometheus), sent instead of Device and Metric: a metric trigger's
	// query, answered with the value of each series now.
	Query string `json:"query,omitempty"`
}

// NetworkHost is a network host a plugin of kind discovery-source knows.
type NetworkHost struct {
	MAC    string `json:"mac,omitempty"`
	IP     string `json:"ip,omitempty"`
	Name   string `json:"name,omitempty"`
	Vendor string `json:"vendor,omitempty"`
	// Seen is when the source last saw the host, in Unix seconds; zero if
	// it does not say (a DHCP lease with only an expiry).
	Seen int64 `json:"seen,omitempty"`
	// Lease marks a DHCP lease: its name (the one the client sent, or the
	// one the server pins) wins over a name from a network table.
	Lease bool `json:"lease,omitempty"`
}

// ChatMessage is one message of a completion a plugin of kind llm is asked
// for; the hub redacted credentials from it.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Completion is what the hub asks a plugin of kind llm to complete. The
// first message may be of role system: the instructions, which an API with a
// field of its own for them (Anthropic's) takes there.
type Completion struct {
	Instance  string        `json:"-"`
	Messages  []ChatMessage `json:"messages"`
	MaxTokens int           `json:"max_tokens,omitempty"`
	// TimeoutSeconds is how long the hub waits for the answer: the bound to
	// give the plugin's http call to the model (HTTPRequest.TimeoutSeconds).
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// Answer is a plugin of kind llm's completion: the model's text, and what
// the API said of it, for the hub's audit log.
type Answer struct {
	Text string `json:"text"`
	// Model is the model that answered, as the API names it.
	Model        string `json:"model,omitempty"`
	StopReason   string `json:"stop_reason,omitempty"`
	InputTokens  int    `json:"input_tokens,omitempty"`
	OutputTokens int    `json:"output_tokens,omitempty"`
}

// runKind answers a kind's request with its handler's answer as the
// result's data.
func (p *Plugin) runKind(ctx context.Context, m message) error {
	raw, _ := json.Marshal(m.Data) // decoded from JSON: it encodes
	var (
		data any
		err  error
	)
	switch m.Type {
	case "notify":
		var n Notification
		if err = json.Unmarshal(raw, &n); err == nil {
			n.Instance = m.Instance
			if p.HandleNotify == nil {
				err = errors.New("this plugin sends no notifications")
			} else {
				err = p.HandleNotify(ctx, n)
			}
		}
	case "metrics.query":
		var q MetricsQuery
		if err = json.Unmarshal(raw, &q); err == nil {
			q.Instance = m.Instance
			if p.HandleMetricsQuery == nil {
				err = errors.New("this plugin answers no metrics queries")
			} else {
				data, err = p.HandleMetricsQuery(ctx, q)
			}
		}
	case "hosts":
		var req hostsRequest
		_ = json.Unmarshal(raw, &req) // a hub that does not page sends {}
		switch {
		case p.HandleHosts == nil:
			err = errors.New("this plugin knows no hosts")
		case req.Cursor != "":
			data, err = p.hostPages.page(m.Instance, req.Cursor, time.Now())
		default:
			var hosts []NetworkHost
			if hosts, err = p.HandleHosts(ctx, m.Instance); err == nil {
				if hosts == nil {
					hosts = []NetworkHost{}
				}
				data = map[string]any{"hosts": hosts}
				if req.Paged {
					data = p.hostPages.first(m.Instance, hosts, time.Now())
				}
			}
		}
	case "complete":
		var c Completion
		if err = json.Unmarshal(raw, &c); err == nil {
			c.Instance = m.Instance
			if p.HandleComplete == nil {
				err = errors.New("this plugin completes nothing")
			} else {
				var a Answer
				if a, err = p.HandleComplete(ctx, c); err == nil {
					data = a
				}
			}
		}
	}
	r := message{Type: "result", ID: m.ID, OK: err == nil, Data: data}
	if err != nil {
		r.Error = err.Error()
	}
	return p.write(r)
}
