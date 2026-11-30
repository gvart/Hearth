// SPDX-License-Identifier: AGPL-3.0-only

// Command anthropic is the official Anthropic plugin of Hearth (docs/ai.md):
// a plugin of kind llm. Each instance is one API key for Anthropic's
// Messages API, POST {base_url}/v1/messages.
//
// The hub builds every prompt and redacts it before it comes here; this
// plugin only carries it to the model and the answer back. It reaches
// api.anthropic.com, or the proxy an admin typed into the instance's
// settings. The API key is a secret: never in an error. It is built by
// `task plugins:build` (GOOS=wasip1 GOARCH=wasm) and bundled into the hub.
// Like every official plugin, it imports only pkg/sdk and the standard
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

	"github.com/gvart/hearth/pkg/sdk"
)

const (
	version = "0.1.0"
	// defaultURL is Anthropic's API, which the manifest grants.
	defaultURL = "https://api.anthropic.com"
	// defaultModel is asked unless the settings name another.
	defaultModel = "claude-opus-5-5"
	// defaultMaxTokens bounds an answer when the hub does not: the API
	// needs a bound.
	defaultMaxTokens = 4096
	// apiVersion is the version of the Messages API the plugin speaks.
	apiVersion = "2026-10-21"
	// fallbackBeta opts into server-side refusal fallbacks: a request the
	// model declines is answered by the model the API picks for the
	// refusal's category, within the same call. A refusal can still come
	// back.
	fallbackBeta = "server-side-fallback-2026-07-01"
	// maxBody is the largest request body the hub's http call takes from
	// a plugin of kind llm.
	maxBody = 1 << 20
	// maxText bounds an answer: the hub takes a result's data up to
	// 256 KiB, JSON.
	maxText = 200 << 10
	// maxErrMsg clips what the API says in its error body.
	maxErrMsg = 300
)

func main() {
	a := newPlugin(sdk.HTTP)
	if err := a.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// doer makes an HTTP request: sdk.HTTP, the hub's http host function in
// WASM.
type doer func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error)

// anthropic is the plugin: its instances, by ID.
type anthropic struct {
	p  *sdk.Plugin
	do doer

	mu        sync.Mutex
	instances map[string]*api
}

// api is one configured instance: where it asks, or why it cannot.
type api struct {
	endpoint string
	model    string
	key      string
	err      error
}

func newPlugin(do doer) *anthropic {
	a := &anthropic{do: do, instances: map[string]*api{}}
	a.p = &sdk.Plugin{Name: "anthropic", Version: version, Configure: a.configure, HandleComplete: a.complete}
	return a
}

// configure takes an instance's settings: a model and a proxy, if not the
// defaults, and the API key, a secret.
func (a *anthropic) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		BaseURL string `json:"base_url"`
		Model   string `json:"model"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	c := newAPI(set.BaseURL, set.Model, in.Secrets["api_key"])
	a.mu.Lock()
	a.instances[in.ID] = c
	a.mu.Unlock()
	return c.err
}

// newAPI checks an instance's settings, as the built-in provider did.
func newAPI(base, model, key string) *api {
	base, model, key = strings.TrimSpace(base), strings.TrimSpace(model), strings.TrimSpace(key)
	if base == "" {
		base = defaultURL
	}
	if model == "" {
		model = defaultModel
	}
	u, err := url.Parse(base)
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
		return &api{err: errors.New("the API address must be an http:// or https:// URL")}
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return &api{err: errors.New("the API address must carry no credentials, query or fragment: the key is a setting of its own")}
	case key == "":
		return &api{err: errors.New("the API key is required")}
	case strings.ContainsAny(key, "\r\n"):
		return &api{err: errors.New("the API key must be one line")}
	}
	return &api{endpoint: strings.TrimRight(base, "/") + "/v1/messages", model: model, key: key}
}

// find is the instance a completion is for: the one it names, or the only
// one.
func (a *anthropic) find(id string) (*api, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if id == "" && len(a.instances) == 1 {
		for k := range a.instances {
			id = k
		}
	}
	c := a.instances[id]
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

// messagesRequest is the least the API takes: no sampling, thinking or
// effort settings, so any model the operator names accepts it
// (temperature, top_p and top_k are a 400 on 2026-10-21).
type messagesRequest struct {
	Model     string            `json:"model"`
	MaxTokens int               `json:"max_tokens"`
	System    string            `json:"system,omitempty"`
	Messages  []sdk.ChatMessage `json:"messages"`
	// Fallbacks is "default": the API routes a refusal by its category.
	Fallbacks string `json:"fallbacks"`
}

type messagesResponse struct {
	Model   string `json:"model"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string `json:"stop_reason"`
	Usage      struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// split takes the system messages out of a conversation: the API has a
// field of its own for them.
func split(msgs []sdk.ChatMessage) (string, []sdk.ChatMessage) {
	var system []string
	rest := make([]sdk.ChatMessage, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "system" {
			system = append(system, m.Content)
			continue
		}
		rest = append(rest, m)
	}
	return strings.Join(system, "\n\n"), rest
}

// complete asks the model.
func (a *anthropic) complete(ctx context.Context, c sdk.Completion) (sdk.Answer, error) {
	in, err := a.find(c.Instance)
	if err != nil {
		return sdk.Answer{}, err
	}
	maxTokens := c.MaxTokens
	if maxTokens == 0 {
		maxTokens = defaultMaxTokens
	}
	system, msgs := split(c.Messages)
	body, err := json.Marshal(messagesRequest{Model: in.model, MaxTokens: maxTokens, System: system, Messages: msgs, Fallbacks: "default"})
	if err != nil {
		return sdk.Answer{}, fmt.Errorf("encode the request: %w", err)
	}
	if len(body) > maxBody {
		return sdk.Answer{}, fmt.Errorf("the request is %d bytes, more than the %d an http call takes: lower max_context_bytes", len(body), maxBody)
	}
	header := map[string]string{
		"Content-Type": "application/json", "x-api-key": in.key,
		"anthropic-version": apiVersion, "anthropic-beta": fallbackBeta,
	}
	resp, err := a.do(ctx, sdk.HTTPRequest{Method: "POST", URL: in.endpoint, Header: header, Body: body, TimeoutSeconds: c.TimeoutSeconds})
	if err != nil {
		return sdk.Answer{}, transportError(err)
	}
	if resp.Status >= 300 {
		return sdk.Answer{}, statusError(resp.Status, errorText(resp.Body))
	}
	var out messagesResponse
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return sdk.Answer{}, errors.New("the answer is not a message")
	}
	// Only text blocks are the answer: a model that thinks first sends
	// thinking blocks before them.
	var text strings.Builder
	for _, b := range out.Content {
		if b.Type == "text" {
			text.WriteString(b.Text)
		}
	}
	if strings.TrimSpace(text.String()) == "" || out.StopReason == "refusal" {
		return sdk.Answer{}, fmt.Errorf("the model gave no answer (stop reason %q)", out.StopReason)
	}
	if text.Len() > maxText {
		return sdk.Answer{}, fmt.Errorf("the answer is %d bytes, more than the %d the hub takes: lower max_tokens", text.Len(), maxText)
	}
	model := out.Model
	if model == "" {
		model = in.model
	}
	return sdk.Answer{
		Text: text.String(), Model: model, StopReason: out.StopReason,
		InputTokens: out.Usage.InputTokens, OutputTokens: out.Usage.OutputTokens,
	}, nil
}

// transportError says why the API could not be reached or did not answer:
// the hub's http call names the host only, never the path or the key.
func transportError(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "no answer within"):
		return fmt.Errorf("the provider did not answer in time: raise timeout_seconds (%s)", clip(msg))
	case strings.Contains(msg, "response larger than"):
		return fmt.Errorf("the answer is larger than the 1 MiB an http call takes: lower max_tokens (%s)", clip(msg))
	}
	return fmt.Errorf("the provider is unavailable: %s", clip(msg))
}

// statusError is an error answer, as the built-in provider said it.
func statusError(status int, msg string) error {
	var kind string
	switch {
	case status < 400:
		kind, msg = "the provider answered with a redirect", "redirects are not followed: give the provider's final address"
	case status == 401 || status == 403:
		kind = "the provider refused the API key"
	case status == 404:
		kind = "the provider has no such model or endpoint"
	case status == 429:
		kind = "the provider is rate limiting requests"
	case status >= 500:
		kind = "the provider is unavailable"
	default:
		kind = "the provider refused the request"
	}
	if msg = clip(msg); msg != "" {
		return fmt.Errorf("HTTP %d: %s: %s", status, kind, msg)
	}
	return fmt.Errorf("HTTP %d: %s", status, kind)
}

// errorText is the message of an error body:
// {"type": "error", "error": {"type": "...", "message": "..."}}.
func errorText(b []byte) string {
	var e struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &e) != nil {
		return ""
	}
	if e.Error.Type != "" && e.Error.Message != "" {
		return e.Error.Type + ": " + e.Error.Message
	}
	return e.Error.Message
}

// clip cuts s short, for an error.
func clip(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxErrMsg {
		return string(r[:maxErrMsg]) + "…"
	}
	return s
}
