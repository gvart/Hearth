// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"testing"
)

type fakePluginNotifier struct{ got []string }

func (f *fakePluginNotifier) NotifyPlugin(_ context.Context, plugin, instance, channel string, m Message) error {
	f.got = append(f.got, plugin+"/"+instance+" "+channel+": "+m.Title+" "+m.Body)
	return nil
}

// A channel of type plugin sends through the notifier plugin it names, kept
// across a Replace; without plugins it fails.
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
	if err := live.Send(t.Context(), "home", "t", "b"); err != nil {
		t.Fatal(err)
	}
	if len(p.got) != 1 || p.got[0] != "gotify/lan home: t b" {
		t.Errorf("sent %q", p.got)
	}
}
