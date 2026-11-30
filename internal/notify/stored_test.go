// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// A stored file with channels of a moved type is read without them: the
// others send, the moved ones are listed, still known by name, and a send
// to one says what to do; no error quotes their credentials. A file being
// written may keep a moved channel's name and type, not its settings.
func TestParseStored(t *testing.T) {
	const legacy = "channels:\n" +
		"  phone: {type: ntfy, url: \"https://n\", topic: SECRET-topic, token: SECRET-token}\n" +
		"  family: {type: telegram, bot_token: SECRET-bot, chat_id: SECRET-chat}\n" +
		"  home: {type: plugin, plugin: gotify, instance: lan}\n"
	n, err := ParseStored([]byte(legacy))
	if err != nil {
		t.Fatal(err)
	}
	if got := n.Channels(); len(got) != 1 || got[0].Name != "home" {
		t.Errorf("channels %+v, want home only", got)
	}
	want := []Moved{{Channel: "family", Type: "telegram", Plugin: "telegram"}, {Channel: "phone", Type: "ntfy", Plugin: "ntfy"}}
	if got := n.Moved(); !slices.Equal(got, want) {
		t.Errorf("moved %+v, want %+v", got, want)
	}
	if !n.Has("phone") || !n.Has("family") || n.Has("pager") {
		t.Error("a moved channel is not known by name, or an unknown one is")
	}
	var live Notifier // as the hub's, which takes each document's channels
	live.Replace(n)
	live.SetPlugins(pluginFunc(func(context.Context, string, string, string, Message) error {
		t.Error("a moved channel sent through a plugin")
		return nil
	}))
	for _, ch := range []string{"phone", "family"} {
		err := live.Send(t.Context(), ch, "t", "b")
		if err == nil || !strings.Contains(err.Error(), "moved to the official") || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("send to moved %s = %v", ch, err)
		}
	}

	err = CheckWritten([]byte(legacy))
	if err == nil || !strings.Contains(err.Error(), "moved to the official") || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("writing a moved channel with settings = %v, want refused", err)
	}
	f, moved, err := ParseStoredFile([]byte(legacy))
	if err != nil || len(moved) != 2 {
		t.Fatalf("ParseStoredFile = %+v, %v, %v", f, moved, err)
	}
	if f.Channels["phone"] != (FileChannel{Type: "ntfy"}) || f.Channels["home"].Type != "plugin" {
		t.Errorf("stored file %+v, want phone kept as its type only", f.Channels)
	}
	if err := CheckWritten([]byte("channels:\n  phone: {type: ntfy}\n  home: {type: plugin, plugin: gotify}\n")); err != nil {
		t.Errorf("writing a moved channel's name and type only: %v", err)
	}
	if _, err := Parse([]byte(legacy)); err == nil {
		t.Error("Parse took a moved channel")
	}
}

type pluginFunc func(ctx context.Context, plugin, instance, channel string, m Message) error

func (f pluginFunc) NotifyPlugin(ctx context.Context, plugin, instance, channel string, m Message) error {
	return f(ctx, plugin, instance, channel, m)
}
