// SPDX-License-Identifier: AGPL-3.0-only

// Command openai is the official OpenAI-compatible plugin of Hearth
// (docs/ai.md): a plugin of kind llm. Each instance is one chat completions
// API, POST {base_url}/chat/completions, as Ollama, LM Studio, vLLM,
// llama.cpp's server, OpenRouter and OpenAI speak it.
//
// The hub builds every prompt and redacts it before it comes here; this
// plugin only carries it to the model and the answer back. It reaches only
// the address an admin typed into the instance's settings. The API key is a
// secret: never in an error. It is built by `task plugins:build`
// (GOOS=wasip1 GOARCH=wasm) and bundled into the hub. Like every official
// plugin, it imports only pkg/sdk and the standard library.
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
	o := newPlugin(sdk.HTTP)
	if err := o.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// doer makes an HTTP request: sdk.HTTP, the hub's http host function in
// WASM.
type doer func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error)

// openai is the plugin: its instances, by ID.
type openai struct {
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

func newPlugin(do doer) *openai {
	o := &openai{do: do, instances: map[string]*api{}}
	o.p = &sdk.Plugin{Name: "openai", Version: version, Configure: o.configure, HandleComplete: o.complete}
	return o
}

// configure takes an instance's settings: the API's address and model, and
// its key, a secret.
func (o *openai) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		BaseURL string `json:"base_url"`
		Model   string `json:"model"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	a := newAPI(set.BaseURL, set.Model, in.Secrets["api_key"])
	o.mu.Lock()
	o.instances[in.ID] = a
	o.mu.Unlock()
	return a.err
}

// newAPI checks an instance's settings, as the built-in provider did.
func newAPI(base, model, key string) *api {
	base, model, key = strings.TrimSpace(base), strings.TrimSpace(model), strings.TrimSpace(key)
	u, err := url.Parse(base)
	switch {
	case base == "":
		return &api{err: errors.New("the API address is required, such as http://127.0.0.1:11434/v1 for Ollama")}
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
		return &api{err: errors.New("the API address must be an http:// or https:// URL")}
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return &api{err: errors.New("the API address must carry no credentials, query or fragment: the key is a setting of its own")}
	case model == "":
		return &api{err: errors.New("the model is required, such as llama3.2 for Ollama")}
	case strings.ContainsAny(key, "\r\n"):
		return &api{err: errors.New("the API key must be one line")}
	}
	return &api{endpoint: strings.TrimRight(base, "/") + "/chat/completions", model: model, key: key}
}

// find is the instance a completion is for: the one it names, or the only
// one.
func (o *openai) find(id string) (*api, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if id == "" && len(o.instances) == 1 {
		for k := range o.instances {
			id = k
		}
	}
	a := o.instances[id]
	switch {
	case a == nil && id == "":
		return nil, errors.New("name the instance: this plugin has several")
	case a == nil:
		return nil, fmt.Errorf("no instance %q", id)
	case a.err != nil:
		return nil, a.err
	}
	return a, nil
}

type chatRequest struct {
	Model    string            `json:"model"`
	Messages []sdk.ChatMessage `json:"messages"`
	// MaxTokens is sent only when set: servers differ on the field.
	MaxTokens int  `json:"max_tokens,omitempty"`
	Stream    bool `json:"stream"`
}

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// complete asks the model: the system message, if any, first, as the API
// takes it.
func (o *openai) complete(ctx context.Context, c sdk.Completion) (sdk.Answer, error) {
	a, err := o.find(c.Instance)
	if err != nil {
		return sdk.Answer{}, err
	}
	body, err := json.Marshal(chatRequest{Model: a.model, Messages: c.Messages, MaxTokens: c.MaxTokens})
	if err != nil {
		return sdk.Answer{}, fmt.Errorf("encode the request: %w", err)
	}
	if len(body) > maxBody {
		return sdk.Answer{}, fmt.Errorf("the request is %d bytes, more than the %d an http call takes: lower max_context_bytes", len(body), maxBody)
	}
	header := map[string]string{"Content-Type": "application/json"}
	if a.key != "" {
		header["Authorization"] = "Bearer " + a.key
	}
	resp, err := o.do(ctx, sdk.HTTPRequest{Method: "POST", URL: a.endpoint, Header: header, Body: body, TimeoutSeconds: c.TimeoutSeconds})
	if err != nil {
		return sdk.Answer{}, transportError(err)
	}
	if resp.Status >= 300 {
		return sdk.Answer{}, statusError(resp.Status, errorText(resp.Body))
	}
	var out chatResponse
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return sdk.Answer{}, errors.New("the answer is not a chat completion")
	}
	if len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		reason := ""
		if len(out.Choices) > 0 {
			reason = out.Choices[0].FinishReason
		}
		return sdk.Answer{}, fmt.Errorf("the model gave no answer (finish reason %q)", reason)
	}
	text := out.Choices[0].Message.Content
	if len(text) > maxText {
		return sdk.Answer{}, fmt.Errorf("the answer is %d bytes, more than the %d the hub takes: lower max_tokens", len(text), maxText)
	}
	model := out.Model
	if model == "" {
		model = a.model
	}
	return sdk.Answer{
		Text: text, Model: model, StopReason: out.Choices[0].FinishReason,
		InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens,
	}, nil
}

// transportError says why the API could not be reached or did not answer:
// the hub's http call names the host only, never the path or the key.
func transportError(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "no answer within"):
		return fmt.Errorf("the provider did not answer in time: raise timeout_seconds, or use a smaller model (%s)", clip(msg))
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

// errorText is the message of an OpenAI-style error body:
// {"error": {"message": "..."}} or, from some servers, {"error": "..."}.
func errorText(b []byte) string {
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(b, &e) != nil || len(e.Error) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(e.Error, &s) == nil {
		return s
	}
	var obj struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(e.Error, &obj)
	return obj.Message
}

// clip cuts s short, for an error.
func clip(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxErrMsg {
		return string(r[:maxErrMsg]) + "…"
	}
	return s
}
