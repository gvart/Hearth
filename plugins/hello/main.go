// SPDX-License-Identifier: AGPL-3.0-only

// Command hello is the placeholder official Hearth plugin (docs/plugins.md,
// "Official plugins"): one device, hello, whose greeting entity says hello
// to the name its instance's settings give, and a read command, greet, that
// says it too. It reaches nothing outside its sandbox.
//
// It is built by `task plugins:build` (GOOS=wasip1 GOARCH=wasm), bundled into
// the hub and published with each release. Like every official plugin, it
// imports only pkg/sdk and the standard library.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/gvart/hearth/pkg/sdk"
)

func main() {
	h := &hello{name: "world"}
	h.p = &sdk.Plugin{Name: "hello", Version: "0.1.0", Configure: h.configure, Discover: h.discover, Handle: h.handle}
	if err := h.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type hello struct {
	p *sdk.Plugin

	mu   sync.Mutex
	name string
}

// configure takes the instance's settings: who to greet.
func (h *hello) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		Name string `json:"name"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	name := strings.TrimSpace(set.Name)
	if name == "" {
		name = "world"
	}
	h.mu.Lock()
	h.name = name
	h.mu.Unlock()
	return nil
}

func (h *hello) greeting() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return "Hello, " + h.name + "!"
}

func (h *hello) discover(context.Context) ([]sdk.Device, error) {
	return []sdk.Device{{
		ID: "hello", Name: "Hello", Kind: "service",
		Entities: []sdk.Entity{{ID: "greeting", Name: "Greeting", Kind: "text", State: h.greeting()}},
	}}, nil
}

func (h *hello) handle(_ context.Context, c sdk.Command) (sdk.Result, error) {
	if c.Name != "greet" {
		return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
	}
	return sdk.Result{Output: h.greeting()}, nil
}
