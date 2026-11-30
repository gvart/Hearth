// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"os"
	"testing"
)

// TestMain runs the terminal tests in /bin/sh, not the developer's login shell: an interactive
// zsh with its own startup prompts (an oh-my-zsh update question, say) eats the typed commands.
func TestMain(m *testing.M) {
	if err := os.Setenv("SHELL", "/bin/sh"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
