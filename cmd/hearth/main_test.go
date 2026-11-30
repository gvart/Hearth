// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"os"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
)

// TestMain keeps the tests off the network: no hub or plugin command they
// run reads a built-in plugin index (the community index, a GitHub release).
func TestMain(m *testing.M) {
	if err := os.Setenv(plugins.BuiltinIndexesEnv, "off"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
