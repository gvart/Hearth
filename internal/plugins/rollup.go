// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// netRollup counts a plugin's allowed http calls per host and hour: one
// plugin.host.net audit entry each, written when the hour is over, and when
// the plugin stops or moves to another master. A hub that crashes loses the
// hour under way. Denials are audited one by one, never rolled up.
type netRollup struct {
	hour  time.Time
	hosts map[string]*netCount
}

type netCount struct {
	calls, errors     int
	bytesIn, bytesOut int64
}

// rollup counts one allowed http call to host, which sent sent bytes and
// answered result or err; a new hour writes the last one's entries first.
func (p *plugin) rollup(ctx context.Context, host string, sent int, result any, err error) {
	hour := p.now().UTC().Truncate(time.Hour)
	p.mu.Lock()
	var done *netRollup
	if !p.net.hour.IsZero() && !p.net.hour.Equal(hour) {
		done = &netRollup{hour: p.net.hour, hosts: p.net.hosts}
		p.net = netRollup{}
	}
	if p.net.hosts == nil {
		p.net = netRollup{hour: hour, hosts: map[string]*netCount{}}
	}
	c := p.net.hosts[host]
	if c == nil {
		c = &netCount{}
		p.net.hosts[host] = c
	}
	c.calls++
	c.bytesOut += int64(sent)
	if err != nil {
		c.errors++
	} else if r, ok := result.(httpResponse); ok {
		c.bytesIn += int64(len(r.Body))
	}
	p.mu.Unlock()
	if done != nil {
		p.writeRollup(ctx, *done)
	}
}

// flushRollup writes what the current hour counted so far: the plugin
// stops.
func (p *plugin) flushRollup(ctx context.Context) {
	p.mu.Lock()
	done := p.net
	p.net = netRollup{}
	p.mu.Unlock()
	if len(done.hosts) > 0 {
		p.writeRollup(ctx, done)
	}
}

func (p *plugin) writeRollup(ctx context.Context, r netRollup) {
	// Written even when ctx is done: the plugin stopping is when it is
	// written last.
	ctx = context.WithoutCancel(ctx)
	hosts := make([]string, 0, len(r.hosts))
	for h := range r.hosts {
		hosts = append(hosts, h)
	}
	slices.SortFunc(hosts, strings.Compare)
	for _, h := range hosts {
		c := r.hosts[h]
		req := policy.Request{
			ActorKind: policy.ActorHub, ActorID: actorID, Action: policy.PluginHostNet,
			Target: p.m.Name + "/" + h,
			Detail: map[string]any{"plugin": p.m.Name, "version": p.m.Version, "function": hostHTTP, "host": h},
		}
		if err := p.pol.RecordEnd(ctx, req, "ok", map[string]any{
			"hour": r.hour.Format(time.RFC3339), "calls": c.calls, "errors": c.errors,
			"bytes_in": c.bytesIn, "bytes_out": c.bytesOut,
		}); err != nil {
			p.log.Warn("audit plugin network roll-up", "plugin", p.m.Name, "host", h, "err", err)
		}
	}
}
