// SPDX-License-Identifier: AGPL-3.0-only

// Command ntfy is the official ntfy plugin of Hearth (docs/notifications.md):
// a plugin of kind notifier. Each instance is one topic on an ntfy server,
// with an optional access token; a notification channel of type plugin
// sends through it, approval links included (shown as a button).
//
// It reaches only the server whose URL an admin typed into the instance's
// settings. The topic and the token are secrets: never in an error. It is
// built by `task plugins:build` (GOOS=wasip1 GOARCH=wasm) and bundled into the
// hub. Like every official plugin, it imports only pkg/sdk and the standard
// library.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

const (
	version = "0.1.0"
	// callGap spaces the plugin's http calls: the hub stops a WASM plugin
	// that makes more than 10 host calls in a second.
	callGap = 150 * time.Millisecond
	// maxErrMsg clips what a server says in its error body.
	maxErrMsg = 200
)

func main() {
	n := newPlugin(sdk.HTTP)
	if err := n.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// doer makes an HTTP request: sdk.HTTP, the hub's http host function in
// WASM.
type doer func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error)

// ntfy is the plugin: its instances, by ID.
type ntfy struct {
	p    *sdk.Plugin
	do   doer
	pace *pacer

	mu        sync.Mutex
	instances map[string]*topic
}

// topic is one configured instance: where it publishes, or why it cannot.
type topic struct {
	// endpoint is the server's root, where JSON is published; host its
	// host:port, for errors.
	endpoint, host string
	topic, token   string
	err            error
}

func newPlugin(do doer) *ntfy {
	n := &ntfy{do: do, pace: &pacer{gap: callGap}, instances: map[string]*topic{}}
	n.p = &sdk.Plugin{Name: "ntfy", Version: version, Configure: n.configure, HandleNotify: n.notify}
	return n
}

// configure takes an instance's settings: the server's URL, and the topic
// and access token, secrets.
func (n *ntfy) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		URL string `json:"url"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	t := newTopic(set.URL, in.Secrets["topic"], in.Secrets["token"])
	n.mu.Lock()
	n.instances[in.ID] = t
	n.mu.Unlock()
	return t.err
}

// newTopic checks an instance's settings, as the built-in channel did.
func newTopic(server, name, token string) *topic {
	u, err := url.Parse(strings.TrimSpace(server))
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
		return &topic{err: errors.New("the server URL must be the ntfy server's http:// or https:// URL")}
	case u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "":
		return &topic{err: errors.New("the server URL must be the server only, as https://ntfy.sh: the topic and the token are settings of their own")}
	case name == "" || strings.ContainsAny(name, "/?# "):
		return &topic{err: errors.New("the topic is required, and is one path segment")}
	}
	return &topic{endpoint: strings.TrimSuffix(u.String(), "/") + "/", host: u.Host, topic: name, token: token}
}

// find is the instance a notification is for: the one it names, or the
// only one.
func (n *ntfy) find(id string) (*topic, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if id == "" && len(n.instances) == 1 {
		for k := range n.instances {
			id = k
		}
	}
	t := n.instances[id]
	switch {
	case t == nil && id == "":
		return nil, errors.New("name the instance: this plugin has several")
	case t == nil:
		return nil, fmt.Errorf("no instance %q", id)
	case t.err != nil:
		return nil, t.err
	}
	return t, nil
}

// notify publishes a notification as JSON, which carries any UTF-8 title
// (a Title header cannot). A link is the notification's click action and a
// view button labelled LinkLabel.
func (n *ntfy) notify(ctx context.Context, msg sdk.Notification) error {
	t, err := n.find(msg.Instance)
	if err != nil {
		return err
	}
	body := map[string]any{"topic": t.topic, "message": msg.Body}
	if msg.Title != "" {
		body["title"] = msg.Title
	}
	if msg.Link != "" {
		label := msg.LinkLabel
		if label == "" {
			label = "Open"
		}
		body["click"] = msg.Link
		body["actions"] = []map[string]any{{"action": "view", "label": label, "url": msg.Link, "clear": true}}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	req := sdk.HTTPRequest{Method: "POST", URL: t.endpoint, Header: map[string]string{"Content-Type": "application/json"}, Body: b}
	if t.token != "" {
		req.Header["Authorization"] = "Bearer " + t.token
	}
	if err := n.pace.wait(ctx); err != nil {
		return err
	}
	resp, err := n.do(ctx, req)
	if err != nil {
		// Its error may name the host, never the topic, which is in the
		// body, nor the token, in a header.
		return fmt.Errorf("cannot reach %s: %w", t.host, err)
	}
	if resp.Status < 200 || resp.Status > 299 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(resp.Body, &e) == nil && e.Error != "" {
			return fmt.Errorf("answered HTTP %d: %s", resp.Status, clip(e.Error))
		}
		return fmt.Errorf("answered HTTP %d", resp.Status)
	}
	return nil
}

// clip cuts s short, for an error.
func clip(s string) string {
	if r := []rune(s); len(r) > maxErrMsg {
		return string(r[:maxErrMsg]) + "…"
	}
	return s
}

// pacer spaces calls at least gap apart, across every instance: they share
// the module and its host-call budget.
type pacer struct {
	mu   sync.Mutex
	gap  time.Duration
	last time.Time
}

func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d := time.Until(p.last.Add(p.gap)); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	p.last = time.Now()
	return nil
}
