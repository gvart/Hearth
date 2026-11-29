// SPDX-License-Identifier: AGPL-3.0-only

// Command telegram is the official Telegram plugin of Hearth
// (docs/notifications.md): a plugin of kind notifier. Each instance is one
// chat a bot sends to, through the Bot API's sendMessage, as plain text: the
// title, a newline and the body, and a link on a line of its own.
//
// It reaches api.telegram.org, or the self-hosted Bot API server an admin
// typed into the instance's settings. The bot token and the chat id are
// secrets: never in an error (the token is in the request's path). It is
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
	// botAPI is the Telegram Bot API, which the manifest grants.
	botAPI = "https://api.telegram.org"
	// callGap spaces the plugin's http calls: the hub stops a WASM plugin
	// that makes more than 10 host calls in a second.
	callGap = 150 * time.Millisecond
	// maxErrMsg clips what the API says in its error body.
	maxErrMsg = 200
)

func main() {
	tg := newPlugin(sdk.HTTP)
	if err := tg.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// doer makes an HTTP request: sdk.HTTP, the hub's http host function in
// WASM.
type doer func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error)

// telegram is the plugin: its instances, by ID.
type telegram struct {
	p    *sdk.Plugin
	do   doer
	pace *pacer

	mu        sync.Mutex
	instances map[string]*chat
}

// chat is one configured instance: where it sends, or why it cannot.
type chat struct {
	// endpoint is sendMessage's URL, the token in it; host is the API's
	// host:port, for errors.
	endpoint, host string
	chatID         string
	err            error
}

func newPlugin(do doer) *telegram {
	tg := &telegram{do: do, pace: &pacer{gap: callGap}, instances: map[string]*chat{}}
	tg.p = &sdk.Plugin{Name: "telegram", Version: version, Configure: tg.configure, HandleNotify: tg.notify}
	return tg
}

// configure takes an instance's settings: the bot token and the chat id,
// secrets, and a Bot API server, if not Telegram's.
func (tg *telegram) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		APIURL string `json:"api_url"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	c := newChat(set.APIURL, in.Secrets["bot_token"], in.Secrets["chat_id"])
	tg.mu.Lock()
	tg.instances[in.ID] = c
	tg.mu.Unlock()
	return c.err
}

// newChat checks an instance's settings, as the built-in channel did.
func newChat(api, token, chatID string) *chat {
	if strings.TrimSpace(api) == "" {
		api = botAPI
	}
	u, err := url.Parse(strings.TrimSpace(api))
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
		return &chat{err: errors.New("the Bot API server must be an http:// or https:// URL")}
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return &chat{err: errors.New("the Bot API server: no user, query or fragment; the bot token is a setting of its own")}
	case token == "" || strings.ContainsAny(token, "/?# "):
		return &chat{err: errors.New("the bot token is required: the token @BotFather gave the bot")}
	case chatID == "":
		return &chat{err: errors.New("the chat id is required: the chat's id, or @channelname")}
	}
	base := strings.TrimSuffix(u.String(), "/")
	return &chat{endpoint: base + "/bot" + token + "/sendMessage", host: u.Host, chatID: chatID}
}

// find is the instance a notification is for: the one it names, or the
// only one.
func (tg *telegram) find(id string) (*chat, error) {
	tg.mu.Lock()
	defer tg.mu.Unlock()
	if id == "" && len(tg.instances) == 1 {
		for k := range tg.instances {
			id = k
		}
	}
	c := tg.instances[id]
	switch {
	case c == nil && id == "":
		return nil, errors.New("name the instance: this plugin has several")
	case c == nil:
		return nil, fmt.Errorf("no instance %q", id)
	case c.err != nil:
		return nil, c.err
	}
	return c, nil
}

// notify sends the notification as plain text: no parse_mode, so template
// values need no escaping.
func (tg *telegram) notify(ctx context.Context, msg sdk.Notification) error {
	c, err := tg.find(msg.Instance)
	if err != nil {
		return err
	}
	text := msg.Body
	if msg.Title != "" {
		text = msg.Title + "\n" + msg.Body
	}
	if msg.Link != "" {
		text += "\n" + msg.Link
	}
	b, err := json.Marshal(map[string]string{"chat_id": c.chatID, "text": text})
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	if err := tg.pace.wait(ctx); err != nil {
		return err
	}
	resp, err := tg.do(ctx, sdk.HTTPRequest{
		Method: "POST", URL: c.endpoint, Header: map[string]string{"Content-Type": "application/json"}, Body: b,
	})
	if err != nil {
		// Never err itself: an error of the http client may quote the URL,
		// which holds the token.
		return fmt.Errorf("cannot reach %s: %s", c.host, scrub(err.Error(), c.endpoint))
	}
	if resp.Status < 200 || resp.Status > 299 {
		var e struct {
			Description string `json:"description"`
		}
		if json.Unmarshal(resp.Body, &e) == nil && e.Description != "" {
			return fmt.Errorf("answered HTTP %d: %s", resp.Status, clip(e.Description))
		}
		return fmt.Errorf("answered HTTP %d", resp.Status)
	}
	return nil
}

// scrub takes the endpoint's path, which holds the token, out of s.
func scrub(s, endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "the request failed"
	}
	s = strings.ReplaceAll(s, endpoint, u.Host)
	return strings.ReplaceAll(s, u.Path, "/bot…")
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
