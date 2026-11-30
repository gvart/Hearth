// SPDX-License-Identifier: AGPL-3.0-only

// Package ai builds what the hub asks a language model, and keeps
// credentials out of it: the prompts of explain, automation drafts and
// runbook drafts, Redact, and the ai.yaml document that names the llm plugin
// instance asked. The hub decides, through policy, what may be asked and
// audits it; the plugin (plugins/openai, plugins/anthropic) only carries
// the redacted request to the model and its answer back. It never runs
// anything: it sends text and returns text.
package ai

import "errors"

// Roles of a Message.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
)

// Message is one turn of a conversation.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request is one completion: a system prompt and the conversation so far.
type Request struct {
	System   string    `json:"system"`
	Messages []Message `json:"messages"`
	// MaxTokens bounds the answer; 0 is the plugin's default.
	MaxTokens int `json:"max_tokens,omitempty"`
}

// Size is the number of bytes of text req carries.
func (r Request) Size() int {
	n := len(r.System)
	for _, m := range r.Messages {
		n += len(m.Content)
	}
	return n
}

// ErrNoAnswer is an answer without what was asked: a refusal, the token
// limit reached before any text, or a draft without YAML.
var ErrNoAnswer = errors.New("the model gave no answer")
