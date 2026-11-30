// SPDX-License-Identifier: AGPL-3.0-only

package ai

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"time"

	"go.yaml.in/yaml/v3"
)

// Config is the hub's ai.yaml: which llm plugin instance to ask, and how
// much. No plugin is AI off, the default. Where the model is, which one and
// its key are the instance's settings (plugins/openai, plugins/anthropic).
type Config struct {
	// Plugin and Instance name the instance of a plugin of kind llm.
	Plugin   string `yaml:"plugin,omitempty"`
	Instance string `yaml:"instance,omitempty"`
	// MaxTokens bounds an answer; 0 is DefaultMaxTokens.
	MaxTokens int `yaml:"max_tokens,omitempty"`
	// TimeoutSeconds bounds one answer; 0 is DefaultTimeout.
	TimeoutSeconds int `yaml:"timeout_seconds,omitempty"`
	// MaxContextBytes bounds what a question sends about a device; 0 is
	// DefaultContextBytes. A local model with a small context window wants
	// it smaller.
	MaxContextBytes int `yaml:"max_context_bytes,omitempty"`
}

// DefaultMaxTokens bounds an answer unless the configuration says otherwise.
const DefaultMaxTokens = 4096

// DefaultTimeout bounds one completion: a local model on a small machine
// can take minutes.
const DefaultTimeout = 5 * time.Minute

// Limits of a Config.
const (
	maxMaxTokens       = 64000
	maxTimeoutSeconds  = 3600
	minContextBytes    = 2 << 10
	maxContextBytesCap = 512 << 10
)

// idRE is a plugin's or an instance's name.
var idRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)

// Enabled reports whether an llm plugin instance is configured.
func (c Config) Enabled() bool { return c.Plugin != "" }

// Tokens is the answer bound in effect.
func (c Config) Tokens() int {
	if c.MaxTokens == 0 {
		return DefaultMaxTokens
	}
	return c.MaxTokens
}

// ContextBytes is the context bound in effect.
func (c Config) ContextBytes() int {
	if c.MaxContextBytes == 0 {
		return DefaultContextBytes
	}
	return c.MaxContextBytes
}

// Timeout is the time bound in effect.
func (c Config) Timeout() time.Duration {
	if c.TimeoutSeconds == 0 {
		return DefaultTimeout
	}
	return time.Duration(c.TimeoutSeconds) * time.Second
}

// Validate checks c.
func (c Config) Validate() error {
	switch {
	case c.Plugin == "" && c.Instance == "":
	case !idRE.MatchString(c.Plugin):
		return errors.New("plugin must name a plugin of kind llm, such as openai or anthropic")
	case !idRE.MatchString(c.Instance):
		return errors.New("instance must name an instance of the plugin")
	}
	if c.MaxTokens < 0 || c.MaxTokens > maxMaxTokens {
		return fmt.Errorf("max_tokens must be between 1 and %d", maxMaxTokens)
	}
	if c.TimeoutSeconds < 0 || c.TimeoutSeconds > maxTimeoutSeconds {
		return fmt.Errorf("timeout_seconds must be between 1 and %d", maxTimeoutSeconds)
	}
	if c.MaxContextBytes != 0 && (c.MaxContextBytes < minContextBytes || c.MaxContextBytes > maxContextBytesCap) {
		return fmt.Errorf("max_context_bytes must be between %d and %d", minContextBytes, maxContextBytesCap)
	}
	return nil
}

// ErrLegacy is an ai.yaml that names a provider: the provider clients moved
// to the official llm plugins.
var ErrLegacy = errors.New("ai.yaml names a provider: the providers moved to the official plugins openai and anthropic; " +
	"set up an instance of one (Platforms → Connect platform), then pick it and save under Settings → AI or with `hearth ai set --plugin`: " +
	"the save replaces ai.yaml, and drops the old API key it still holds")

// legacy are the fields of ai.yaml before the providers moved to plugins.
type legacy struct {
	Provider string `yaml:"provider"`
	BaseURL  string `yaml:"base_url"`
	Model    string `yaml:"model"`
	APIKey   string `yaml:"api_key"`
}

func (l legacy) named() bool {
	return l.Provider != "" || l.BaseURL != "" || l.Model != "" || l.APIKey != ""
}

// ParseConfig reads an ai.yaml being written: one that names a provider is
// ErrLegacy. An empty document is AI off. No error quotes a value.
func ParseConfig(b []byte) (Config, error) {
	c, old, err := parse(b)
	if err != nil {
		return Config{}, err
	}
	if old {
		return Config{}, ErrLegacy
	}
	return c, nil
}

// ParseStored reads a stored ai.yaml. One that names a provider, written
// before the providers moved to plugins, is AI off and legacy true, not an
// error, so that an upgraded hub still starts and says why AI is off.
func ParseStored(b []byte) (c Config, legacyDoc bool, err error) {
	c, old, err := parse(b)
	if err != nil {
		return Config{}, false, err
	}
	if old {
		return Config{}, true, nil
	}
	return c, false, nil
}

func parse(b []byte) (Config, bool, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return Config{}, false, nil
	}
	var doc struct {
		Config `yaml:",inline"`
		legacy `yaml:",inline"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		return Config{}, false, errors.New("not a valid ai.yaml: want plugin, instance, max_tokens, timeout_seconds, max_context_bytes")
	}
	if doc.named() {
		return Config{}, true, nil
	}
	if err := doc.Validate(); err != nil {
		return Config{}, false, err
	}
	return doc.Config, false, nil
}

// Marshal is c as ai.yaml.
func (c Config) Marshal() ([]byte, error) {
	if !c.Enabled() {
		return []byte{}, nil
	}
	return yaml.Marshal(c)
}
