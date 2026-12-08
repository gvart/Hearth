// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// Placement (plugin-ecosystem.md §2, Cluster): in a cluster, each instance of
// a protocol 2 hub plugin runs on one master, the one that owns
// PlacementKey(plugin, instance) on the ring of live masters. A master runs
// the plugin's module with the instances it owns only, and none when it owns
// none; when a master dies its instances move to the masters that own their
// keys now. A command for an instance on another master is decided and
// audited on the master that received it, then forwarded over the masters'
// mutual TLS to the one running it, which checks it again (RunForwarded) and
// runs it without a second decision, as device calls are. A protocol 1 hub
// plugin, which has no instances, runs on every master, as before.

// Placement is the ring of live masters: *cluster.APNode.
type Placement interface {
	// Self is this master's id.
	Self() string
	// Owner is the master that owns key on the ring of live masters; ""
	// when none is live.
	Owner(key string) string
	// Live reports whether master id is alive.
	Live(id string) bool
}

// Forwarder sends a command decided on this master to the master running
// its instance. Errors match those of Manager.Command.
type Forwarder interface {
	ForwardCommand(ctx context.Context, master string, f Forwarded) (CommandResult, error)
}

// Forwarded is a command forwarded to the master running its instance: the
// class and the release the sending master decided it for.
type Forwarded struct {
	Plugin  string         `json:"plugin"`
	Request CommandRequest `json:"request"`
	Class   policy.Class   `json:"class"`
	Digest  string         `json:"digest"`
	// Kind, for a request of a plugin's kind (kinds.go), is its type, and
	// Body its request; Class is then unset.
	Kind string          `json:"kind,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
}

// StateElsewhere is a plugin that runs on other masters only.
const StateElsewhere = "elsewhere"

// ErrNotHere is a forwarded command for a plugin or an instance this master
// does not run. It matches ErrUnavailable.
var ErrNotHere = fmt.Errorf("the plugin instance does not run on this hub: %w", ErrUnavailable)

// PlacementKey is the key instance of plugin is placed by on the ring of
// masters. A protocol 2 plugin with no instance runs on the owner of its
// DefaultInstance's key.
func PlacementKey(plugin, instance string) string { return "plugin/" + plugin + "/" + instance }

// InstanceStatus is where an instance of a placed plugin runs.
type InstanceStatus struct {
	ID string `json:"id"`
	// Master is the master that runs it; "" when no master is live.
	Master string `json:"master"`
	// Here is whether this hub runs it.
	Here bool `json:"here"`
	// Health is what the last read of it was answered, from the master
	// that runs it; absent until a read answered (health.go).
	Health *InstanceHealth `json:"health,omitempty"`
}

// placed reports whether man is placed on the ring: a protocol 2 plugin of
// a hub with a placement.
func (m *Manager) placed(man Manifest) bool { return m.place != nil && man.Protocol >= 2 }

// owner is the master that owns instance of plugin now.
func (m *Manager) owner(plugin, instance string) string {
	if instance == "" {
		instance = DefaultInstance
	}
	return m.place.Owner(PlacementKey(plugin, instance))
}

// local is man with the instances this master owns, and whether it runs
// here at all: with one of them, or, with none configured, when it owns the
// plugin's default key.
func (m *Manager) local(man Manifest) (Manifest, bool) {
	self := m.place.Self()
	if len(man.Instances) == 0 {
		return man, m.owner(man.Name, "") == self
	}
	out := man
	out.Instances = nil
	for _, in := range man.Instances {
		if m.owner(man.Name, in.ID) == self {
			out.Instances = append(out.Instances, in)
		}
	}
	return out, len(out.Instances) > 0
}

// instanceStatus is where each instance of man runs now.
func (m *Manager) instanceStatus(man Manifest) []InstanceStatus {
	ids := make([]string, 0, len(man.Instances))
	for _, in := range man.Instances {
		ids = append(ids, in.ID)
	}
	if len(ids) == 0 {
		ids = []string{DefaultInstance}
	}
	self := m.place.Self()
	out := make([]InstanceStatus, 0, len(ids))
	for _, id := range ids {
		o := m.owner(man.Name, id)
		out = append(out, InstanceStatus{ID: id, Master: o, Here: o == self})
	}
	return out
}

// releaseDigest names the release of m a command is decided for: the master
// a command is forwarded to refuses one of another release.
func releaseDigest(m Manifest) string {
	b, _ := json.Marshal(struct { // plain values: it cannot fail
		Name     string        `json:"name"`
		Version  string        `json:"version"`
		SHA256   string        `json:"sha256"`
		Commands []CommandSpec `json:"commands"`
	}{m.Name, m.Version, m.SHA256, nonNil(m.Commands)})
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:])
}

// route is where a command req of plugin name runs: the plugin running here,
// or the master running its instance. man is the manifest the command is
// decided by. req is checked first.
func (m *Manager) route(name string, req CommandRequest) (p *plugin, man Manifest, master string, err error) {
	p = m.find(name)
	m.mu.Lock()
	full, isPlaced := m.full[name]
	m.mu.Unlock()
	if p == nil && !isPlaced {
		return nil, Manifest{}, "", m.notRunning(name)
	}
	if err := checkRequest(req); err != nil {
		return nil, Manifest{}, "", err
	}
	if !isPlaced {
		if err := p.m.checkV2Request(req); err != nil {
			return nil, Manifest{}, "", err
		}
		return p, p.m, "", nil
	}
	if err := full.checkV2Request(req); err != nil {
		return nil, Manifest{}, "", err
	}
	// A command for no instance goes to the plugin's only instance, or its
	// default key: the same master whichever master is asked. With more
	// than one instance, the caller names one.
	inst := req.Instance
	switch {
	case inst != "":
	case len(full.Instances) > 1:
		return nil, Manifest{}, "", fmt.Errorf("%w: plugin %s runs %d instances: name one", ErrBadRequest, name, len(full.Instances))
	case len(full.Instances) == 1:
		inst = full.Instances[0].ID
	}
	owner := m.owner(name, inst)
	switch {
	case owner == m.place.Self():
		if p == nil {
			// Taking it over: it starts at the next sync.
			return nil, full, "", fmt.Errorf("plugin %s: starting on this hub: %w", name, ErrNotStarted)
		}
		return p, full, "", nil
	case owner == "" || m.fwd == nil || !m.place.Live(owner):
		return nil, full, "", fmt.Errorf("plugin %s instance %s: no live master runs it: %w", name, inst, ErrUnavailable)
	}
	return nil, full, owner, nil
}

// forwardGrace is how much longer than a command's own timeout a forwarded
// command is waited for.
const forwardGrace = 30 * time.Second

// run runs req of plugin name, decided already: here, or forwarded to the
// master running its instance.
func (m *Manager) run(ctx context.Context, p *plugin, man Manifest, master string, req CommandRequest) (CommandResult, error) {
	if master == "" {
		return p.command(ctx, req)
	}
	spec, _ := man.command(req.Command)
	if d := spec.timeout(); d > 0 {
		if _, ok := ctx.Deadline(); !ok {
			// The other master waits that long for the plugin; the link a
			// little longer, past its own default.
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, d+forwardGrace)
			defer cancel()
		}
	}
	return m.fwd.ForwardCommand(ctx, master, Forwarded{
		Plugin: man.Name, Request: req, Class: spec.Class, Digest: releaseDigest(man),
	})
}

// RunForwarded runs a command another master decided and forwarded here,
// without deciding it again: the caller authenticated that master on the
// masters' link (cluster.MasterPeer). It refuses unless this hub runs the
// plugin, and the instance named, and the command is declared with the
// class the sender decided it for, in the release it named. It never
// forwards again.
func (m *Manager) RunForwarded(ctx context.Context, f Forwarded) (CommandResult, error) {
	p := m.find(f.Plugin)
	if p == nil {
		return CommandResult{}, fmt.Errorf("plugin %s: %w", f.Plugin, ErrNotHere)
	}
	if err := checkRequest(f.Request); err != nil {
		return CommandResult{}, err
	}
	if f.Request.Instance != "" && !slices.ContainsFunc(p.m.Instances, func(i RunInstance) bool { return i.ID == f.Request.Instance }) {
		return CommandResult{}, fmt.Errorf("plugin %s instance %s: %w", f.Plugin, f.Request.Instance, ErrNotHere)
	}
	if f.Kind != "" {
		return p.runForwardedKind(ctx, f)
	}
	if err := p.m.checkV2Request(f.Request); err != nil {
		return CommandResult{}, err
	}
	spec, ok := p.m.command(f.Request.Command)
	switch {
	case !ok:
		return CommandResult{}, fmt.Errorf("plugin %s declares no command %q: %w", f.Plugin, f.Request.Command, policy.ErrDenied)
	case spec.Class != f.Class:
		return CommandResult{}, fmt.Errorf("plugin %s command %s is %s here, decided as %s: %w",
			f.Plugin, f.Request.Command, spec.Class, f.Class, policy.ErrDenied)
	case releaseDigest(p.m) != f.Digest:
		return CommandResult{}, fmt.Errorf("plugin %s runs another release here: %w", f.Plugin, ErrNotHere)
	}
	// The deciding master sent its args canonical; read them as it did.
	canon, err := canonicalArgs(f.Request.Args, spec.Audit)
	if err != nil {
		return CommandResult{}, fmt.Errorf("plugin %s command %s: %w: %w", f.Plugin, f.Request.Command, err, policy.ErrDenied)
	}
	f.Request.Args = canon
	return p.command(ctx, f.Request)
}

// LocalPlugins are the statuses of the plugins running on this hub: what
// another master asks for to show a plugin whose instances run here.
func (m *Manager) LocalPlugins() []Status {
	m.mu.Lock()
	list := slices.Clone(m.plugins)
	m.mu.Unlock()
	out := make([]Status, 0, len(list))
	for _, p := range list {
		out = append(out, m.statusOf(p))
	}
	return out
}

// RemoteMasters are the other masters running instances of the plugins this
// hub lists, sorted.
func RemoteMasters(list []Status) []string {
	var out []string
	for _, s := range list {
		for _, in := range s.Instances {
			if !in.Here && in.Master != "" && !slices.Contains(out, in.Master) {
				out = append(out, in.Master)
			}
		}
	}
	slices.Sort(out)
	return out
}

// MergeRemote merges into list, this hub's statuses, those other masters
// answered, by master: a plugin running elsewhere only takes the state of a
// master running it, and every plugin the devices its instances report
// there. A master's answer is taken only for the plugins list places on it.
func MergeRemote(list []Status, remote map[string][]Status) []Status {
	out := slices.Clone(list)
	for i := range out {
		s := &out[i]
		var masters []string
		for _, in := range s.Instances {
			if !in.Here && in.Master != "" && !slices.Contains(masters, in.Master) {
				masters = append(masters, in.Master)
			}
		}
		slices.Sort(masters)
		for _, master := range masters {
			j := slices.IndexFunc(remote[master], func(r Status) bool { return r.Name == s.Name && r.Version == s.Version })
			if j < 0 {
				continue
			}
			r := remote[master][j]
			if s.State == StateElsewhere {
				s.State, s.Error, s.Restarts, s.StartedAt, s.Stderr = r.State, r.Error, r.Restarts, r.StartedAt, r.Stderr
			}
			devs := slices.Clone(s.Devices)
			for _, d := range r.Devices {
				if !slices.ContainsFunc(devs, func(x Device) bool { return x.ID == d.ID }) {
					devs = append(devs, d)
				}
			}
			s.Devices = devs
			// Each instance's health is its own master's word.
			s.Instances = slices.Clone(s.Instances)
			for k := range s.Instances {
				in := &s.Instances[k]
				if in.Here || in.Master != master {
					continue
				}
				if l := slices.IndexFunc(r.Instances, func(x InstanceStatus) bool { return x.ID == in.ID && x.Here }); l >= 0 {
					in.Health = r.Instances[l].Health
				}
			}
		}
	}
	return out
}
