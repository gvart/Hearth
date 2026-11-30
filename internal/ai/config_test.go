// SPDX-License-Identifier: AGPL-3.0-only

package ai

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseConfig(t *testing.T) {
	for _, c := range []struct {
		name, doc, want string
	}{
		{"empty is off", "", ""},
		{"an instance", "plugin: openai\ninstance: ollama\nmax_tokens: 1024\ntimeout_seconds: 600\nmax_context_bytes: 8192\n", ""},
		{"no instance", "plugin: openai\n", "instance must name"},
		{"no plugin", "instance: lab\n", "plugin must name"},
		{"a bad name", "plugin: Open AI\ninstance: x\n", "plugin must name"},
		{"too many tokens", "plugin: openai\ninstance: x\nmax_tokens: 64001\n", "max_tokens"},
		{"too long", "plugin: openai\ninstance: x\ntimeout_seconds: 3601\n", "timeout_seconds"},
		{"too little context", "plugin: openai\ninstance: x\nmax_context_bytes: 100\n", "max_context_bytes"},
		{"an unknown field", "plugin: openai\ninstance: x\ncolour: red\n", "not a valid ai.yaml"},
		{"not yaml", "[", "not a valid ai.yaml"},
	} {
		cfg, err := ParseConfig([]byte(c.doc))
		if (err == nil) != (c.want == "") || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if err == nil && c.doc != "" && (cfg.Plugin != "openai" || cfg.Instance != "ollama" || cfg.Timeout() != 10*time.Minute) {
			t.Errorf("%s: %+v", c.name, cfg)
		}
	}
	cfg, _ := ParseConfig(nil)
	if cfg.Enabled() || cfg.Tokens() != DefaultMaxTokens || cfg.Timeout() != DefaultTimeout || cfg.ContextBytes() != DefaultContextBytes {
		t.Errorf("defaults %+v", cfg)
	}
	b, err := Config{Plugin: "anthropic", Instance: "lab"}.Marshal()
	if err != nil || string(b) != "plugin: anthropic\ninstance: lab\n" {
		t.Errorf("Marshal = %q, %v", b, err)
	}
}

// An ai.yaml written before the providers moved to plugins is refused on
// write and, stored, is AI off and legacy: never an error that would keep
// the hub's configuration from loading, never quoting its key.
func TestLegacyConfig(t *testing.T) {
	for _, doc := range []string{
		"provider: anthropic\napi_key: sk-ant-SENTINEL\n",
		"provider: openai\nbase_url: http://127.0.0.1:11434/v1\nmodel: llama3.2\nmax_tokens: 100\n",
		"api_key: SENTINEL\n",
	} {
		if _, err := ParseConfig([]byte(doc)); !errors.Is(err, ErrLegacy) {
			t.Errorf("%q written: %v, want ErrLegacy", doc, err)
		}
		cfg, old, err := ParseStored([]byte(doc))
		if err != nil || !old || cfg.Enabled() {
			t.Errorf("%q stored: %+v %v %v", doc, cfg, old, err)
		}
	}
	if _, err := ParseConfig([]byte("provider: x\napi_key: SENTINEL\n")); err == nil || strings.Contains(err.Error(), "SENTINEL") {
		t.Errorf("a legacy document's error: %v", err)
	}
	cfg, old, err := ParseStored([]byte("plugin: openai\ninstance: lab\n"))
	if err != nil || old || !cfg.Enabled() {
		t.Errorf("a current document stored: %+v %v %v", cfg, old, err)
	}
}
