// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakePluginNotifier struct {
	got []string
	err error
}

func (f *fakePluginNotifier) NotifyPlugin(_ context.Context, plugin, instance, channel string, m Message) error {
	f.got = append(f.got, plugin+"/"+instance+" "+channel+": "+m.Title+" "+m.Body+" "+m.Link+" "+m.LinkLabel)
	return f.err
}

// A channel sends through the notifier plugin it names, kept across a
// Replace, with its link; without plugins it fails, and a plugin's error
// names the channel and the plugin.
func TestPluginChannel(t *testing.T) {
	n, err := Parse([]byte("channels:\n  home: {type: plugin, plugin: gotify, instance: lan}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Send(t.Context(), "home", "t", "b"); err == nil {
		t.Error("sent through a plugin with no plugins")
	}
	live := &Notifier{}
	p := &fakePluginNotifier{}
	live.SetPlugins(p)
	live.Replace(n)
	if err := live.SendMessage(t.Context(), "home", Message{Title: "t", Body: "b", Link: "https://hub/#/approve/x", LinkLabel: "Review"}); err != nil {
		t.Fatal(err)
	}
	if len(p.got) != 1 || p.got[0] != "gotify/lan home: t b https://hub/#/approve/x Review" {
		t.Errorf("sent %q", p.got)
	}
	if live.ChannelType("home") != "plugin" {
		t.Errorf("type %q", live.ChannelType("home"))
	}
	p.err = errors.New("answered 403 Forbidden: forbidden")
	if err := live.Send(t.Context(), "home", "t", "b"); err == nil || !strings.HasPrefix(err.Error(), "notify home (plugin gotify): answered 403") {
		t.Errorf("err = %v", err)
	}
}
