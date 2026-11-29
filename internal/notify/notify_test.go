// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSendUnknownChannel(t *testing.T) {
	for _, n := range []*Notifier{nil, {}} {
		if err := n.Send(context.Background(), "phone", "", "m"); !errors.Is(err, ErrNoChannel) {
			t.Errorf("err = %v, want ErrNoChannel", err)
		}
		if n.Has("phone") || len(n.Channels()) != 0 || n.ChannelType("phone") != "" {
			t.Error("an empty notifier has channels")
		}
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name, cfg string
		want      []ChannelInfo
		wantErr   string
	}{
		{"empty file", "", []ChannelInfo{}, ""},
		{"plugin channels, sorted", `
channels:
  phone: {type: plugin, plugin: ntfy, instance: phone}
  family: {type: plugin, plugin: telegram, instance: Family.chat}
  one: {type: plugin, plugin: gotify}
`, []ChannelInfo{
			{"family", "plugin", "telegram", "Family.chat"}, {"one", "plugin", "gotify", ""}, {"phone", "plugin", "ntfy", "phone"},
		}, ""},
		{"unknown type", "channels:\n  x: {type: slack}\n", nil, "channel x: type must be plugin"},
		{"plugin without its name", "channels:\n  x: {type: plugin}\n", nil, "plugin must name"},
		{"bad instance", "channels:\n  x: {type: plugin, plugin: p, instance: \"a/b\"}\n", nil, "plugin must name"},
		{"old ntfy fields", "channels:\n  x: {type: plugin, plugin: p, token: SECRET}\n", nil, "token"},
		{"bad name", "channels:\n  Phone: {type: plugin, plugin: ntfy}\n", nil, "name must be"},
		// The built-in types moved to official plugins: refused, saying how
		// to set them up again, never quoting the old credentials.
		{
			"built-in ntfy", "channels:\n  phone: {type: ntfy, url: \"https://n\", topic: SECRET, token: SECRET}\n", nil,
			"channel phone: type ntfy moved to the official ntfy plugin",
		},
		{
			"built-in telegram", "channels:\n  family: {type: telegram, bot_token: \"1:SECRET\", chat_id: \"SECRET\"}\n", nil,
			"channel family: type telegram moved to the official telegram plugin",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, err := Parse([]byte(tt.cfg))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				if strings.Contains(err.Error(), "SECRET") {
					t.Errorf("error %q quotes a secret", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := n.Channels()
			if len(got) != len(tt.want) {
				t.Fatalf("channels = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("channels = %v, want %v", got, tt.want)
				}
			}
		})
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify.yaml")
	if _, err := Load(path); err == nil {
		t.Fatal("missing file loaded")
	}
	if err := os.WriteFile(path, []byte("channels:\n  p: {type: plugin, plugin: ntfy, instance: p}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := Load(path)
	if err != nil || !n.Has("p") {
		t.Fatalf("Load = %v, %v", n, err)
	}
}
