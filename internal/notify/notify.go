// SPDX-License-Identifier: AGPL-3.0-only

// Package notify sends notifications to named channels. A channel sends
// through a hub plugin of kind notifier (the official ntfy and telegram
// plugins, or any other), whose instance holds the provider's address and
// credentials. Channels are configured in the notify document, and are
// referred to everywhere else (automations, the API, the audit log) by name
// only.
package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
)

// sendTimeout bounds one notification.
const sendTimeout = 10 * time.Second

// ErrNoChannel is returned for a channel name that is not configured.
var ErrNoChannel = errors.New("no such notification channel")

var nameRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`) })

// instanceRE is a plugin instance's ID, as the plugins allow it.
var instanceRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`) })

// movedTypes are the channel types that were built in, and the official
// plugin each moved to.
var movedTypes = map[string]string{"ntfy": "ntfy", "telegram": "telegram"}

// ChannelInfo is what may be shown about a channel: its name and the
// notifier plugin instance it sends through, never that instance's settings.
type ChannelInfo struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Plugin   string `json:"plugin,omitempty"`
	Instance string `json:"instance,omitempty"`
}

// Moved is a channel of a stored notify document whose type moved to an
// official plugin: skipped, to be added again through the plugin.
type Moved struct {
	Channel string `json:"channel"`
	Type    string `json:"type"`
	Plugin  string `json:"plugin"`
}

// Notifier sends to the configured channels. The zero value has none.
type Notifier struct {
	mu       sync.RWMutex
	channels map[string]channel
	// moved are the stored document's channels skipped (ParseStored).
	moved []Moved
	// plugins send the notifications; Replace keeps them.
	plugins PluginNotifier
}

// Moved lists the channels of the stored document that were skipped
// because their type moved to an official plugin, by name.
func (n *Notifier) Moved() []Moved {
	if n == nil {
		return []Moved{}
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	return append([]Moved{}, n.moved...)
}

// PluginNotifier sends a notification through a hub plugin of kind notifier
// (plugins.Manager, on the master running its instance).
type PluginNotifier interface {
	NotifyPlugin(ctx context.Context, plugin, instance, channel string, m Message) error
}

// SetPlugins makes n send its channels through p.
func (n *Notifier) SetPlugins(p PluginNotifier) {
	n.mu.Lock()
	n.plugins = p
	n.mu.Unlock()
}

// Replace makes n send to the channels of other from now on, which the hub
// does when the notify document changes: everything holding n sees them.
// A send under way finishes on the channel it started with.
func (n *Notifier) Replace(other *Notifier) {
	var channels map[string]channel
	var moved []Moved
	if other != nil {
		other.mu.RLock()
		channels, moved = other.channels, other.moved
		other.mu.RUnlock()
	}
	n.mu.Lock()
	n.channels, n.moved = channels, moved
	n.mu.Unlock()
}

type channel struct {
	// plugin and instance name the notifier plugin it sends through.
	plugin, instance string
}

// Message is one notification.
type Message struct {
	// Title may be empty.
	Title string
	Body  string
	// Link, when set, is a URL the notification opens, labelled LinkLabel
	// where the provider shows a button (the ntfy plugin does; the telegram
	// plugin puts the link on a line of its own).
	Link      string
	LinkLabel string
}

// Load reads the channels file at path. A missing file is an error.
func Load(path string) (*Notifier, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read notification channels: %w", err)
	}
	n, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return n, nil
}

// Parse reads a channels file:
//
//	channels:
//	  phone:
//	    type: plugin
//	    plugin: ntfy          # a hub plugin of kind notifier
//	    instance: phone       # one of its instances; left out for a plugin of one
//
// A channel of a type that moved to an official plugin (ntfy, telegram) is
// refused, saying how to set it up again. Whether the plugin is installed is
// not checked here: it may be installed after, or on another hub. Errors
// never quote a value.
func Parse(b []byte) (*Notifier, error) {
	if err := checkMoved(b); err != nil {
		return nil, err
	}
	file, err := ParseFile(b)
	if err != nil {
		return nil, err
	}
	n := &Notifier{channels: map[string]channel{}}
	for name, c := range file.Channels {
		if !nameRE().MatchString(name) {
			return nil, fmt.Errorf("channel %q: name must be lowercase letters, digits, - and _", name)
		}
		switch {
		case c.Type != "plugin":
			return nil, fmt.Errorf("channel %s: type must be plugin", name)
		case !nameRE().MatchString(c.Plugin) || (c.Instance != "" && !instanceRE().MatchString(c.Instance)):
			return nil, fmt.Errorf("channel %s: plugin must name a hub plugin of kind notifier, and instance one of its instances", name)
		}
		n.channels[name] = channel{plugin: c.Plugin, instance: c.Instance}
	}
	return n, nil
}

// ParseStored reads a stored channels file as Parse does, except that a
// channel of a type that moved to an official plugin is skipped, not an
// error: a hub upgraded with one still starts, with its other channels, and
// says which to add again (Moved). Has still reports a skipped channel, so
// that what names it (automations, approvals, flags) still loads; a send to
// it fails, saying to add it again.
func ParseStored(b []byte) (*Notifier, error) {
	kept, moved, err := dropMoved(b)
	if err != nil {
		return nil, err
	}
	n, err := Parse(kept)
	if err != nil {
		return nil, err
	}
	n.moved = moved
	return n, nil
}

// CheckWritten checks a channels file being written (an import, a save):
// as ParseStored reads it, and with no channel of a moved type that holds
// anything but its type. Such a channel's name may stay, its settings
// (credentials) may not: they belong to a plugin instance now.
func CheckWritten(b []byte) error {
	var loose struct {
		Channels map[string]map[string]any `yaml:"channels"`
	}
	if yaml.Unmarshal(b, &loose) == nil {
		for _, name := range slices.Sorted(maps.Keys(loose.Channels)) {
			c := loose.Channels[name]
			typ, _ := c["type"].(string)
			if _, ok := movedTypes[typ]; ok && len(c) > 1 {
				return movedError(name, typ)
			}
		}
	}
	_, err := ParseStored(b)
	return err
}

// ParseStoredFile is ParseFile of a stored channels file whose channels
// of a moved type keep their name and type only: a save writes them back
// so, without their credentials, until each is added again.
func ParseStoredFile(b []byte) (File, []Moved, error) {
	kept, moved, err := dropMoved(b)
	if err != nil {
		return File{}, nil, err
	}
	f, err := ParseFile(kept)
	if err != nil {
		return File{}, nil, err
	}
	for _, m := range moved {
		if f.Channels == nil {
			f.Channels = map[string]FileChannel{}
		}
		f.Channels[m.Channel] = FileChannel{Type: m.Type}
	}
	return f, moved, nil
}

// dropMoved is b without its channels of a moved type, and those channels,
// by name. Their fields (credentials) are never read.
func dropMoved(b []byte) ([]byte, []Moved, error) {
	var raw struct {
		Channels map[string]yaml.Node `yaml:"channels"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("parse: %w", err)
	}
	var moved []Moved
	for _, name := range slices.Sorted(maps.Keys(raw.Channels)) {
		node := raw.Channels[name]
		var c struct {
			Type string `yaml:"type"`
		}
		if node.Decode(&c) != nil {
			continue // Parse says why
		}
		if p, ok := movedTypes[c.Type]; ok {
			moved = append(moved, Moved{Channel: name, Type: c.Type, Plugin: p})
			delete(raw.Channels, name)
		}
	}
	if len(moved) == 0 {
		return b, []Moved{}, nil
	}
	kept, err := yaml.Marshal(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("parse: %w", err)
	}
	return kept, moved, nil
}

// checkMoved refuses a channel of a type that was built in before it moved
// to an official plugin, naming the channel and the plugin only: its other
// fields were credentials.
func checkMoved(b []byte) error {
	var loose struct {
		Channels map[string]struct {
			Type string `yaml:"type"`
		} `yaml:"channels"`
	}
	if yaml.Unmarshal(b, &loose) != nil {
		return nil // ParseFile says why
	}
	for _, name := range slices.Sorted(maps.Keys(loose.Channels)) {
		typ := loose.Channels[name].Type
		if _, ok := movedTypes[typ]; ok {
			return movedError(name, typ)
		}
	}
	return nil
}

// movedError says that channel name's type typ moved, and what to do.
func movedError(name, typ string) error {
	p := movedTypes[typ]
	return fmt.Errorf("channel %s: type %s moved to the official %s plugin: set up an instance of it "+
		"(Settings, Plugins), then make the channel type: plugin, plugin: %s, instance: <the instance> "+
		"(see Notifications in the docs)", name, typ, p, p)
}

// File is a channels file as written.
type File struct {
	Channels map[string]FileChannel `yaml:"channels"`
}

// FileChannel is one channel of a File.
type FileChannel struct {
	// Type is plugin.
	Type string `yaml:"type"`
	// Plugin and Instance name a hub plugin of kind notifier and its
	// instance: it sends the notifications.
	Plugin   string `yaml:"plugin,omitempty"`
	Instance string `yaml:"instance,omitempty"`
}

// ParseFile reads a channels file's fields without checking the channels:
// Parse checks them. Errors never quote a value.
func ParseFile(b []byte) (File, error) {
	var file File
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
		return File{}, fmt.Errorf("parse: %w", err)
	}
	return file, nil
}

// Channels lists the channels by name.
func (n *Notifier) Channels() []ChannelInfo {
	out := []ChannelInfo{}
	if n == nil {
		return out
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	for name, c := range n.channels {
		out = append(out, ChannelInfo{Name: name, Type: "plugin", Plugin: c.plugin, Instance: c.instance})
	}
	slices.SortFunc(out, func(a, b ChannelInfo) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Has says whether channel is configured: one that sends, or one skipped
// because its type moved to a plugin (Moved), whose sends fail.
func (n *Notifier) Has(channel string) bool {
	if n == nil {
		return false
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	_, ok := n.channels[channel]
	return ok || slices.ContainsFunc(n.moved, func(m Moved) bool { return m.Channel == channel })
}

// Send sends a notification to channel. title may be empty. Errors name the
// channel and its plugin, and the plugin's reason with its secrets scrubbed.
func (n *Notifier) Send(ctx context.Context, channel, title, message string) error {
	return n.SendMessage(ctx, channel, Message{Title: title, Body: message})
}

// SendMessage sends m to channel, as Send does.
func (n *Notifier) SendMessage(ctx context.Context, channel string, m Message) error {
	if n == nil {
		return fmt.Errorf("%w %q", ErrNoChannel, channel)
	}
	n.mu.RLock()
	c, ok := n.channels[channel]
	plugins := n.plugins
	moved := slices.IndexFunc(n.moved, func(m Moved) bool { return m.Channel == channel })
	var m0 Moved
	if moved >= 0 {
		m0 = n.moved[moved]
	}
	n.mu.RUnlock()
	if !ok && moved >= 0 {
		return fmt.Errorf("notify %s: not sent: %w", channel, movedError(m0.Channel, m0.Type))
	}
	if !ok {
		return fmt.Errorf("%w %q", ErrNoChannel, channel)
	}
	if plugins == nil {
		return fmt.Errorf("notify %s (plugin %s): this hub runs no hub plugins", channel, c.plugin)
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if err := plugins.NotifyPlugin(ctx, c.plugin, c.instance, channel, m); err != nil {
		return fmt.Errorf("notify %s (plugin %s): %w", channel, c.plugin, err)
	}
	return nil
}
