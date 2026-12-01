// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// Instances (plugin-ecosystem.md §3): each configured connection of a hub
// plugin (a Proxmox server, an ntfy topic) is one instance, with its own
// settings, secrets and hosts. Plain settings are stored as JSON; each
// secret field is sealed on its own (SecretSealInfo, the row id as the
// associated data) and never returned, logged or audited: the API answers
// "set". A settings field the manifest's permissions.net names grants the
// host:port typed into it, to that instance only.

// SecretSealInfo is the purpose the key of plugin secrets is derived for.
const SecretSealInfo = "hearth plugin secret v1" //nolint:gosec // a purpose string, not a credential

// DefaultInstance is the instance of a plugin that runs one.
const DefaultInstance = "default"

// Errors of instances.
var (
	// ErrInstance is an instance the hub refuses: bad settings, a second
	// instance of a plugin that runs one.
	ErrInstance = errors.New("invalid plugin instance")
	// ErrInstanceExists is an instance created twice.
	ErrInstanceExists = errors.New("the plugin instance exists already")
	// ErrNoInstance is an instance that does not exist.
	ErrNoInstance = errors.New("no such plugin instance")
)

// Sealer seals and opens secrets, bound to an id: *seal.Sealer.
type Sealer interface {
	Seal(id string, plaintext []byte) ([]byte, error)
	Open(id string, sealed []byte) ([]byte, error)
}

// InstanceInput is what an admin sends for an instance: its settings, the
// secret fields among them, and the secrets to clear.
type InstanceInput struct {
	// Settings are every field's value, secrets included; on an update, a
	// secret field left out keeps its value.
	Settings map[string]json.RawMessage `json:"settings"`
	// ClearSecrets are secret fields to unset, on an update.
	ClearSecrets []string `json:"clear_secrets,omitempty"`
}

// InstanceChange is a create or an update of an instance, checked against
// the plugin's entry and planned before anything is written: what policy
// decides on, and what is stored.
type InstanceChange struct {
	Action           policy.Action
	Plugin, Instance string
	// Settings are the plain settings, normalized, defaults filled in.
	Settings map[string]any
	// Hosts are the host:port its settings grant; Added those the instance
	// did not have before.
	Hosts, Added []string
	// HostsChanged is an update whose hosts are not the instance's: the
	// secrets not given again are cleared (in Cleared).
	HostsChanged bool
	// Pins are the certificate pins its settings set, host:port to the
	// fingerprint as AA:BB:…; PinsChanged the hosts whose pin an update
	// sets, changes or removes. A changed pin is a change of whom the
	// instance trusts: the secrets not given again are cleared too.
	Pins        map[string]string
	PinsChanged []string
	// TrustChanged are the trust fields (a CA, a TLS server name) an update
	// changes: another server trusted to be the instance's, so the secrets
	// not given again are cleared too.
	TrustChanged []string
	// SetSecrets are the secret fields given (their values only in
	// secrets), Cleared those unset, and Secrets every secret field set
	// once the change is written.
	SetSecrets, Cleared, Secrets []string
	// Previous is the instance before an update.
	Previous *store.PluginInstance

	secrets map[string]string
}

// PlanInstance checks in against e, the entry the plugin runs, and plans
// the create (prev nil) or the update of instance id of it. Every instance
// is refused for a plugin that runs one, but DefaultInstance.
func PlanInstance(e IndexEntry, id string, in InstanceInput, prev *store.PluginInstance, others int) (InstanceChange, error) {
	bad := func(format string, args ...any) (InstanceChange, error) {
		return InstanceChange{}, fmt.Errorf("plugin %s instance %s: %w: %s", e.Name, id, ErrInstance, fmt.Sprintf(format, args...))
	}
	if !idRE().MatchString(id) {
		return bad("an instance id is 1-64 letters, digits, '.', '_' and '-'")
	}
	if e.InstanceMode() == InstancesOne && id != DefaultInstance {
		return bad("the plugin runs one instance: name it %s", DefaultInstance)
	}
	if prev == nil && e.InstanceMode() == InstancesOne && others > 0 {
		return bad("the plugin runs one instance, and has it")
	}
	c := InstanceChange{
		Action: policy.PluginInstanceCreate, Plugin: e.Name, Instance: id, Settings: map[string]any{},
		Hosts: []string{}, Added: []string{}, SetSecrets: []string{}, Cleared: []string{}, Previous: prev,
		secrets: map[string]string{},
	}
	if prev != nil {
		c.Action = policy.PluginInstanceUpdate
	}
	schema := e.Schema
	if schema == nil {
		schema = &SettingsSchema{}
	}
	had := map[string]bool{}
	if prev != nil {
		for _, s := range prev.Secrets {
			had[s] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(in.Settings)) {
		f, ok := schema.Properties[name]
		if !ok {
			return bad("no settings field %q", name)
		}
		var v any
		if err := json.Unmarshal(in.Settings[name], &v); err != nil {
			return bad("%s: not JSON", name)
		}
		if v == nil {
			continue // as if left out
		}
		n, err := f.check(v)
		if err != nil {
			return bad("%s: %v", name, err)
		}
		if f.Secret {
			s := n.(string) //nolint:forcetypeassert // a secret is a string: check returned one
			if s == "" {
				return bad("%s: a secret is not empty: clear it instead", name)
			}
			if len(s) < minSecret {
				// Shorter, it could not be told from plain text to scrub.
				return bad("%s: a secret is at least %d bytes", name, minSecret)
			}
			c.secrets[name], c.SetSecrets = s, append(c.SetSecrets, name)
			continue
		}
		c.Settings[name] = n
	}
	for _, name := range in.ClearSecrets {
		if f, ok := schema.Properties[name]; !ok || !f.Secret {
			return bad("%s: not a secret field", name)
		}
		if _, given := c.secrets[name]; given {
			return bad("%s: given and cleared", name)
		}
		if had[name] && !slices.Contains(c.Cleared, name) {
			c.Cleared = append(c.Cleared, name)
		}
	}
	for name, f := range schema.Properties {
		if _, ok := c.Settings[name]; !ok && !f.Secret && f.Default != nil {
			c.Settings[name], _ = f.check(f.Default) // validated with the manifest
		}
	}
	var err error
	if c.Hosts, err = settingHosts(e, c.Settings); err != nil {
		return bad("%v", err)
	}
	c.Pins, c.PinsChanged = map[string]string{}, []string{}
	if e.Permissions != nil {
		pins, err := settingPins(e.Permissions.Net, c.Settings)
		if err != nil {
			return bad("%v", err)
		}
		for h, fps := range pins {
			shown := make([]string, len(fps))
			for i, fp := range fps {
				shown[i] = ShowPin(fp)
			}
			c.Pins[h] = strings.Join(shown, ", ")
		}
		if prev != nil {
			c.PinsChanged = pinsChanged(e.Permissions.Net, prev.Settings, pins)
		}
	}
	c.TrustChanged = []string{}
	if prev != nil {
		c.TrustChanged = trustChanged(schema, prev.Settings, c.Settings)
	}
	// The hosts the instance reached, in the one form grants have now: one
	// saved before as [::ffff:10.0.0.5]:443 is 10.0.0.5:443, not a new host.
	var prevHosts []string
	if prev != nil {
		prevHosts = make([]string, 0, len(prev.Hosts))
		for _, h := range prev.Hosts {
			if canon, err := allowedHost(h); err == nil {
				h = canon
			}
			if !slices.Contains(prevHosts, h) {
				prevHosts = append(prevHosts, h)
			}
		}
	}
	for _, h := range c.Hosts {
		if prev == nil || !slices.Contains(prevHosts, h) {
			c.Added = append(c.Added, h)
		}
	}
	// A stored secret was given for the hosts the instance reached: one
	// that reaches others (an API key and a new base_url) drops every
	// secret not given again, so none goes where it was not typed for. So
	// does a changed certificate pin: the same host:port, but another
	// server trusted to be it, and a changed trust field (a CA).
	if prev != nil && !slices.Equal(slices.Sorted(slices.Values(prevHosts)), c.Hosts) {
		c.HostsChanged = true
	}
	if c.HostsChanged || len(c.PinsChanged) > 0 || len(c.TrustChanged) > 0 {
		for _, name := range slices.Sorted(maps.Keys(had)) {
			if _, given := c.secrets[name]; !given && !slices.Contains(c.Cleared, name) {
				c.Cleared = append(c.Cleared, name)
			}
		}
	}
	for name := range schema.Properties {
		if (had[name] && !slices.Contains(c.Cleared, name)) || c.secrets[name] != "" {
			c.Secrets = append(c.Secrets, name)
		}
	}
	slices.Sort(c.Secrets)
	for _, r := range schema.Required {
		if _, ok := c.Settings[r]; !ok && !slices.Contains(c.Secrets, r) {
			if c.HostsChanged && had[r] {
				return bad("%s is required: the instance reaches another host, so enter it again", r)
			}
			if len(c.PinsChanged) > 0 && had[r] {
				return bad("%s is required: the certificate pin of %s changed, so enter it again", r, strings.Join(c.PinsChanged, ", "))
			}
			if len(c.TrustChanged) > 0 && had[r] {
				return bad("%s is required: %s changed, so enter it again", r, strings.Join(c.TrustChanged, ", "))
			}
			return bad("%s is required", r)
		}
	}
	return c, nil
}

// trustChanged are the trust fields of schema whose value differs between
// before, the stored settings, and after, sorted. An empty value is no
// value.
func trustChanged(schema *SettingsSchema, before []byte, after map[string]any) []string {
	var old map[string]any
	_ = json.Unmarshal(before, &old) // unreadable: every trust field set now changed
	value := func(v any) string {
		if v == nil || v == "" {
			return ""
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	out := []string{}
	for name, f := range schema.Properties {
		if f.Trust && value(old[name]) != value(after[name]) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// InstanceMode is how many instances e runs: one, unless it says many.
func (e IndexEntry) InstanceMode() string {
	if e.Instances == "" {
		return InstancesOne
	}
	return e.Instances
}

// settingHosts are the host:port the settings grant through e's
// permissions.net fields, sorted.
func settingHosts(e IndexEntry, settings map[string]any) ([]string, error) {
	out := []string{}
	if e.Permissions == nil {
		return out, nil
	}
	for _, g := range e.Permissions.Net {
		v, ok := settings[g.Setting].(string)
		if !ok || v == "" {
			continue
		}
		f, _ := e.Schema.field(g.Setting)
		var (
			h   string
			err error
		)
		if f.Format == FormatURL {
			h, err = urlHost(v)
		} else {
			h, err = f.host(v)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", g.Setting, err)
		}
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Request is c as a policy request. Its detail names the plain settings,
// the hosts granted and the secret fields set or cleared: never a secret's
// value.
func (c InstanceChange) Request() policy.Request {
	return policy.Request{
		Action: c.Action, Target: c.Plugin + "/" + c.Instance,
		Detail: map[string]any{
			"plugin": c.Plugin, "instance": c.Instance, "settings": c.Settings, "hosts": c.Hosts, "hosts_added": c.Added,
			"secrets_set": c.SetSecrets, "secrets_cleared": c.Cleared, "pins_changed": c.PinsChanged,
			"trust_changed": c.TrustChanged,
		},
	}
}

// Write seals c's secrets and stores c, by by at now.
func (c InstanceChange) Write(ctx context.Context, st *store.Store, sealer Sealer, by string, now time.Time) error {
	settings, err := json.Marshal(c.Settings)
	if err != nil {
		return err
	}
	var sealed []store.PluginSecret
	for _, name := range c.SetSecrets {
		if sealer == nil {
			return fmt.Errorf("plugin %s instance %s: this hub cannot seal secrets", c.Plugin, c.Instance)
		}
		b, err := sealer.Seal(store.PluginSecretID(c.Plugin, c.Instance, name), []byte(c.secrets[name]))
		if err != nil {
			return fmt.Errorf("plugin %s instance %s: seal %s: %w", c.Plugin, c.Instance, name, err)
		}
		sealed = append(sealed, store.PluginSecret{Field: name, Sealed: b})
	}
	err = st.PluginInstances().Set(ctx, store.PluginInstance{
		Plugin: c.Plugin, Instance: c.Instance, Settings: settings, Hosts: c.Hosts, UpdatedAt: now, UpdatedBy: by,
	}, c.Previous == nil, sealed, c.Cleared)
	switch {
	case errors.Is(err, store.ErrExists):
		return fmt.Errorf("plugin %s instance %s: %w", c.Plugin, c.Instance, ErrInstanceExists)
	case errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("plugin %s instance %s: %w", c.Plugin, c.Instance, ErrNoInstance)
	}
	return err
}

// OpenSecrets opens the secrets of instance of plugin, by field: for the
// plugin's configure message only.
func OpenSecrets(ctx context.Context, st *store.Store, sealer Sealer, plugin, instance string) (map[string]string, error) {
	list, err := st.PluginInstances().Secrets(ctx, plugin, instance)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(list))
	for _, s := range list {
		b, err := sealer.Open(store.PluginSecretID(plugin, instance, s.Field), s.Sealed)
		if err != nil {
			return nil, fmt.Errorf("plugin %s instance %s: open %s: %w", plugin, instance, s.Field, err)
		}
		out[s.Field] = string(b)
	}
	return out, nil
}

// minSecret is the shortest secret an instance takes: the Scrubber scrubs
// every one.
const minSecret = 4

// Scrubber replaces secrets in text a plugin wrote, such as its stderr, so
// that a plugin printing its own credentials does not show them.
type Scrubber struct {
	values []string
}

// NewScrubber scrubs values; empty ones, and ones too short to be told from
// plain words (under minSecret bytes, which an instance refuses), are not
// scrubbed.
func NewScrubber(values ...string) *Scrubber {
	s := &Scrubber{}
	for _, v := range values {
		if len(v) < minSecret {
			continue
		}
		s.values = append(s.values, v)
		// As it is written in a JSON string too, when that differs.
		if b, err := json.Marshal(v); err == nil {
			if e := string(b[1 : len(b)-1]); e != v && !slices.Contains(s.values, e) {
				s.values = append(s.values, e)
			}
		}
	}
	// The longest first: one secret that holds another is scrubbed whole.
	slices.SortFunc(s.values, func(a, b string) int { return len(b) - len(a) })
	return s
}

// Scrub is line with every secret replaced by [secret].
func (s *Scrubber) Scrub(line string) string {
	if s == nil {
		return line
	}
	for _, v := range s.values {
		line = strings.ReplaceAll(line, v, "[secret]")
	}
	return line
}

// ScrubFold is Scrub, then the secrets replaced whatever their case: for
// what the hub lowercases, such as a host. A line that holds a secret in
// another case comes back lowercased.
func (s *Scrubber) ScrubFold(line string) string {
	line = s.Scrub(line)
	if s == nil {
		return line
	}
	lower, changed := strings.ToLower(line), false
	for _, v := range s.values {
		if lv := strings.ToLower(v); strings.Contains(lower, lv) {
			lower, changed = strings.ReplaceAll(lower, lv, "[secret]"), true
		}
	}
	if changed {
		return lower
	}
	return line
}

// ScrubJSON is the JSON value v with every secret replaced in its strings
// and object keys; a number that holds one becomes the string [secret].
// The value stays JSON whatever the secret, "true" or "1234" included. A v
// that holds no secret, or is not JSON, is returned as it is.
func (s *Scrubber) ScrubJSON(v json.RawMessage) json.RawMessage {
	if s == nil || len(v) == 0 || s.Scrub(string(v)) == string(v) {
		return v
	}
	dec := json.NewDecoder(bytes.NewReader(v))
	dec.UseNumber()
	var x any
	if err := dec.Decode(&x); err != nil {
		return v
	}
	b, err := json.Marshal(s.scrubValue(x))
	if err != nil {
		return v
	}
	return b
}

func (s *Scrubber) scrubValue(x any) any {
	switch x := x.(type) {
	case string:
		return s.Scrub(x)
	case json.Number:
		if s.Scrub(string(x)) != string(x) {
			return "[secret]"
		}
		return x
	case []any:
		for i := range x {
			x[i] = s.scrubValue(x[i])
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, v := range x {
			out[s.Scrub(k)] = s.scrubValue(v)
		}
		return out
	}
	return x
}

// TrimPartial is line, cut short, without what it ends in that starts a
// secret: a cut across a secret keeps none of it.
func (s *Scrubber) TrimPartial(line string) string {
	if s == nil {
		return line
	}
	for trimmed := true; trimmed; {
		trimmed = false
		for _, v := range s.values {
			for k := min(len(v)-1, len(line)); k > 0; k-- {
				if strings.HasSuffix(line, v[:k]) {
					line, trimmed = line[:len(line)-k], true
					break
				}
			}
		}
	}
	return line
}

// MaxLen is the length of the longest secret s scrubs.
func (s *Scrubber) MaxLen() int {
	if s == nil || len(s.values) == 0 {
		return 0
	}
	return len(s.values[0])
}
