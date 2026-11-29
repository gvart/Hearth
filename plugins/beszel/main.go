// SPDX-License-Identifier: AGPL-3.0-only

// Command beszel is the official Hearth plugin for Beszel
// (https://beszel.dev): it reads the systems a Beszel hub monitors, every
// minute, and reports each as a device of the plugin, with its status and
// its current CPU, memory and disk use as entities. It links each one to
// the Hearth device it is, by its address or name, and pushes the CPU,
// memory and disk use to the hub's metrics store. It only reads: it has no
// command that changes anything.
//
// Each instance is one Beszel hub: its URL, user and password are the
// instance's settings, the password a secret; the URL's host and port are
// the only ones it may reach. It is built by `task plugins:build` (GOOS=wasip1 GOARCH=wasm) and
// bundled into the hub, and imports only pkg/sdk and the standard library.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/gvart/hearth/pkg/sdk"
)

// version is the plugin's version, as its manifest says.
const version = "0.1.0"

func main() {
	b := newBeszel()
	p := &sdk.Plugin{Name: "beszel", Version: version, Configure: b.configure, Discover: b.discover, Handle: b.handle}
	b.report = p.SetDevices
	b.metrics = p.PutMetrics
	b.logf = func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }
	if err := p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// settings are an instance's settings, its password aside.
type settings struct {
	URL   string `json:"url"`
	Email string `json:"email"`
}
