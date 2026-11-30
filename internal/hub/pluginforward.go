// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gvart/hearth/internal/automation"
	"github.com/gvart/hearth/internal/cluster"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// Hub plugin instances placed on the masters (plugins.Placement): a command
// for an instance another master runs is decided and audited here, then
// sent to that master over the masters' link, under /plugins/, which runs it
// without deciding it again (plugins.Manager.RunForwarded). Only a live
// master that proved it holds the hub CA key reaches that handler
// (cluster.MasterLink), and it serves only requests the link carried.

// PluginForwarder sends hub plugin commands to the master running their
// instance: plugins.Forwarder.
type PluginForwarder struct {
	Masters Masters
}

// maxForwardedBody bounds a forwarded request: a command's, or a kind's,
// whose body is up to a completion for an llm plugin
// (plugins.MaxCompletion).
const maxForwardedBody = plugins.MaxCompletion + 64<<10

// pluginReply is the answer of a forwarded plugin command.
type pluginReply struct {
	Result *plugins.CommandResult `json:"result,omitempty"`
	Error  string                 `json:"error,omitempty"`
	Kind   string                 `json:"kind,omitempty"`
}

// pluginErrorKinds are the errors a forwarded plugin command carries back,
// most specific first.
var pluginErrorKinds = []struct {
	kind   string
	target error
}{
	{"denied", policy.ErrDenied},
	{"not_found", plugins.ErrNotFound},
	{"bad_request", plugins.ErrBadRequest},
	{"busy", plugins.ErrBusy},
	{"unavailable", plugins.ErrUnavailable},
	{"command_failed", plugins.ErrCommandFailed},
	{"outcome_unknown", automation.ErrOutcomeUnknown},
}

func pluginErrorKind(err error) string {
	for _, k := range pluginErrorKinds {
		if errors.Is(err, k.target) {
			return k.kind
		}
	}
	return ""
}

// ForwardCommand sends f to master, a live master of the cluster.
func (f PluginForwarder) ForwardCommand(ctx context.Context, master string, fw plugins.Forwarded) (plugins.CommandResult, error) {
	if f.Masters == nil || master == f.Masters.Self() || !f.Masters.Live(master) {
		// Never to a member that is not a live master, nor to itself.
		return plugins.CommandResult{}, fmt.Errorf("plugin %s: hub %s is not a live master: %w", fw.Plugin, master, plugins.ErrUnavailable)
	}
	body, err := json.Marshal(fw)
	if err != nil {
		return plugins.CommandResult{}, err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, forwardTimeout)
		defer cancel()
	}
	// Once the request is written the other master may have run it: an
	// answer lost after that is an unknown outcome.
	var wrote atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(httptrace.WroteRequestInfo) { wrote.Store(true) },
	})
	lost := func(err error) error {
		if wrote.Load() {
			return fmt.Errorf("plugin %s: forwarded to hub %s: %w: %w", fw.Plugin, master, automation.ErrOutcomeUnknown, err)
		}
		return fmt.Errorf("plugin %s: hub %s: %w: %w", fw.Plugin, master, plugins.ErrUnavailable, err)
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+master+"/plugins/command", bytes.NewReader(body))
	if err != nil {
		return plugins.CommandResult{}, err
	}
	hr.Header.Set("Content-Type", "application/json")
	resp, err := f.Masters.Client().Do(hr)
	if err != nil {
		return plugins.CommandResult{}, lost(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var reply pluginReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAgentMessage)).Decode(&reply); err != nil {
		return plugins.CommandResult{}, lost(err)
	}
	if reply.Error != "" {
		for _, k := range pluginErrorKinds {
			if k.kind == reply.Kind {
				return plugins.CommandResult{}, &forwardError{msg: reply.Error, target: k.target}
			}
		}
		return plugins.CommandResult{}, errors.New(reply.Error)
	}
	if reply.Result == nil {
		return plugins.CommandResult{}, lost(errors.New("no result"))
	}
	return *reply.Result, nil
}

// remoteStatusTimeout bounds the read of another master's plugin statuses.
const remoteStatusTimeout = 2 * time.Second

// RemoteStatuses reads the statuses of the plugins each of masters runs, in
// parallel: a master that does not answer in time is left out.
func (f PluginForwarder) RemoteStatuses(ctx context.Context, masters []string) map[string][]plugins.Status {
	out := map[string][]plugins.Status{}
	if f.Masters == nil {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, remoteStatusTimeout)
	defer cancel()
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for _, m := range masters {
		if m == f.Masters.Self() || !f.Masters.Live(m) {
			continue
		}
		wg.Go(func() {
			hr, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+m+"/plugins/status", nil)
			if err != nil {
				return
			}
			resp, err := f.Masters.Client().Do(hr)
			if err != nil {
				return
			}
			defer func() { _ = resp.Body.Close() }()
			var list []plugins.Status
			if resp.StatusCode != http.StatusOK ||
				json.NewDecoder(io.LimitReader(resp.Body, maxAgentMessage)).Decode(&list) != nil {
				return
			}
			mu.Lock()
			out[m] = list
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// PluginsMasterHandler serves, under /plugins/, the hub plugin commands other
// masters decided and forwarded here, and this hub's plugin statuses. It
// serves only requests the masters' link carried (cluster.MasterPeer).
func PluginsMasterHandler(m *plugins.Manager, log *slog.Logger) http.Handler {
	return pluginsMasterHandler(m, log, cluster.MasterPeer)
}

// pluginsMasterHandler is PluginsMasterHandler, peer naming the master a
// request came from: tests replace it.
func pluginsMasterHandler(m *plugins.Manager, log *slog.Logger, peer func(context.Context) string) http.Handler {
	mux := http.NewServeMux()
	fromMaster := func(w http.ResponseWriter, r *http.Request) bool {
		if peer(r.Context()) == "" {
			writeJSON(w, http.StatusForbidden, pluginReply{Error: "only another master may call this", Kind: "denied"})
			return false
		}
		return true
	}
	mux.HandleFunc("POST /plugins/command", func(w http.ResponseWriter, r *http.Request) {
		if !fromMaster(w, r) {
			return
		}
		var f plugins.Forwarded
		if err := json.NewDecoder(io.LimitReader(r.Body, maxForwardedBody)).Decode(&f); err != nil {
			writeJSON(w, http.StatusBadRequest, pluginReply{Error: "bad request", Kind: "bad_request"})
			return
		}
		res, err := m.RunForwarded(r.Context(), f)
		if err != nil {
			log.InfoContext(r.Context(), "forwarded plugin command failed", "plugin", f.Plugin,
				"command", f.Request.Command, "from", peer(r.Context()), "err", err)
			writeJSON(w, http.StatusOK, pluginReply{Error: err.Error(), Kind: pluginErrorKind(err)})
			return
		}
		writeJSON(w, http.StatusOK, pluginReply{Result: &res})
	})
	mux.HandleFunc("GET /plugins/status", func(w http.ResponseWriter, r *http.Request) {
		if !fromMaster(w, r) {
			return
		}
		writeJSON(w, http.StatusOK, m.LocalPlugins())
	})
	return mux
}

// ClusterPlugins are the hub plugins as a cluster runs them: a plugin's
// status merged with those of the masters running its other instances.
type ClusterPlugins struct {
	*plugins.Manager
	Forwarder PluginForwarder
	// Devices, if set, are the Hearth devices the plugins' devices link to
	// by their link keys.
	Devices store.Devices
	// States, if set, keeps what EntityState read for a few seconds: the
	// plugin_state triggers of many automations then read the other masters
	// once, not each on every poll.
	States *PluginStatesCache
}

// PluginStatesCache keeps the plugins' merged statuses for TTL (default 5
// seconds) for ClusterPlugins.EntityState.
type PluginStatesCache struct {
	TTL time.Duration
	now func() time.Time

	mu   sync.Mutex
	at   time.Time
	list []plugins.Status
}

// getOr is c.get(read), or read() without a cache.
func (c *PluginStatesCache) getOr(read func() []plugins.Status) []plugins.Status {
	if c == nil {
		return read()
	}
	return c.get(read)
}

// get is the statuses read less than TTL ago, or read is called for them
// (at most one read at a time).
func (c *PluginStatesCache) get(read func() []plugins.Status) []plugins.Status {
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	ttl := c.TTL
	if ttl <= 0 {
		ttl = 5 * time.Second
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.list != nil && now().Sub(c.at) < ttl {
		return c.list
	}
	c.list, c.at = read(), now()
	return c.list
}

// Plugins are every plugin's status, with what the other masters running
// its instances report.
func (c ClusterPlugins) Plugins() []plugins.Status {
	return c.PluginsContext(context.Background())
}

// PluginsContext is Plugins, its reads of other masters bound by ctx.
func (c ClusterPlugins) PluginsContext(ctx context.Context) []plugins.Status {
	list := c.Manager.Plugins()
	if masters := plugins.RemoteMasters(list); len(masters) > 0 {
		list = plugins.MergeRemote(list, c.Forwarder.RemoteStatuses(ctx, masters))
	}
	if c.Devices != (store.Devices{}) {
		// The devices of the hub this listing reads: one that cannot be
		// read links nothing.
		if devs, err := c.Devices.List(ctx); err == nil {
			list = plugins.NewLinker(devs).LinkStatuses(list)
		}
	}
	return list
}

// EntityState is the last state of entity of device of plugin, from the
// master that reports it: automation.PluginStates.
func (c ClusterPlugins) EntityState(ctx context.Context, plugin, device, entity string) (json.RawMessage, bool) {
	// Linking is for display: a state needs none.
	c.Devices = store.Devices{}
	read := func() []plugins.Status { return c.PluginsContext(ctx) }
	list := c.States.getOr(read)
	for _, s := range list {
		if s.Name != plugin {
			continue
		}
		for _, d := range s.Devices {
			if d.ID != device {
				continue
			}
			for _, e := range d.Entities {
				if e.ID == entity {
					return e.State, true
				}
			}
		}
	}
	return nil, false
}
