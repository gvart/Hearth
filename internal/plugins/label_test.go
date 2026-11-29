// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"encoding/json"
	"testing"
)

func TestIndexEntryLabel(t *testing.T) {
	tests := []struct {
		name, ui, want string
	}{
		{"nav label", `{"nav":{"label":"Pi-hole","icon":"network"}}`, "Pi-hole"},
		{"trimmed", `{"nav":{"label":"  Pi-hole "}}`, "Pi-hole"},
		{"no ui", ``, ""},
		{"no nav", `{"pages":[]}`, ""},
		{"ui that does not parse", `{"nav":`, ""},
		{"label not a string", `{"nav":{"label":3}}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := IndexEntry{Name: "pihole", UI: json.RawMessage(tt.ui)}
			if got := e.Label(); got != tt.want {
				t.Errorf("Label() = %q, want %q", got, tt.want)
			}
		})
	}
}
