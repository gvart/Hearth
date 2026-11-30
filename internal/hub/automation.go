// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gvart/hearth/internal/automation"
	"github.com/gvart/hearth/internal/discovery"
	"github.com/gvart/hearth/internal/metrics"
	"github.com/gvart/hearth/internal/store"
)

// AutomationDevices feeds the registry's online and offline events to the
// automations' device trigger.
func AutomationDevices(reg *Registry) automation.DeviceEvents { return registryEvents{reg} }

type registryEvents struct{ reg *Registry }

// WatchDevices implements automation.DeviceEvents. A subscription the bus
// ends (the watcher fell behind, or leadership moved) is renewed at once.
func (e registryEvents) WatchDevices(ctx context.Context, fn func(automation.DeviceEvent)) error {
	for ctx.Err() == nil {
		ch, unsubscribe := e.reg.Subscribe()
		watchDevices(ctx, ch, fn)
		unsubscribe()
	}
	return nil
}

// watchDevices passes on presence events from ch until ch is closed or ctx
// is done.
func watchDevices(ctx context.Context, ch <-chan Event, fn func(automation.DeviceEvent)) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Type != EventDeviceOnline && ev.Type != EventDeviceOffline {
				continue
			}
			fn(automation.DeviceEvent{
				ID: ev.Device.ID, Name: ev.Device.Name, Hostname: ev.Device.Hostname,
				Online: ev.Type == EventDeviceOnline,
			})
		}
	}
}

// AutomationNetwork feeds the registry's network discovery events to the
// automations' network trigger.
func AutomationNetwork(reg *Registry) automation.NetworkEvents { return registryEvents{reg} }

// WatchNetwork implements automation.NetworkEvents, renewing a subscription
// the bus ends as WatchDevices does. A host marked known or ignored, an
// adopted one, or one of an enrolled device's interfaces, is silenced.
func (e registryEvents) WatchNetwork(ctx context.Context, fn func([]automation.NetworkEvent)) error {
	for ctx.Err() == nil {
		ch, unsubscribe := e.reg.Subscribe()
		e.watchNetwork(ctx, ch, fn)
		unsubscribe()
	}
	return nil
}

// watchNetwork passes on new and returned hosts from ch until ch is closed
// or ctx is done.
func (e registryEvents) watchNetwork(ctx context.Context, ch <-chan Event, fn func([]automation.NetworkEvent)) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if len(ev.Hosts) == 0 || (ev.Type != discovery.EventNew && ev.Type != discovery.EventReturned) {
				continue
			}
			// A read of the local store; a failure only leaves the hosts
			// unsilenced.
			devs, err := e.reg.devices.List(ctx)
			if err != nil {
				devs = nil
			}
			enrolled := deviceMACs(devs)
			hosts := make([]automation.NetworkEvent, len(ev.Hosts))
			for i, h := range ev.Hosts {
				hosts[i] = automation.NetworkEvent{
					Returned: ev.Type == discovery.EventReturned,
					MAC:      h.MAC, IP: h.IP, Vendor: h.Vendor, Name: h.Hostname,
					Silenced: h.State != store.HostUnreviewed || enrolled[h.MAC] != "",
				}
			}
			fn(hosts)
		}
	}
}

// AutomationMetrics reads the metric trigger's values, and MCP's
// device_metrics: a device's from the metrics-source plugin whose device
// links to it (src), such as Prometheus, else from the hub's own metrics ms;
// a query from the one metrics-source plugin instance set up. agents, if
// not nil, reads the built-in metrics of a device whose agent streams to
// another master from that master.
func AutomationMetrics(st *store.Store, src PluginMetricsSources, ms *metrics.Store, agents *Agents) automation.Metrics {
	m := hubMetrics{devices: st.Devices(), sources: src}
	if ms != nil {
		m.builtin = &builtinMetrics{devices: st.Devices(), metrics: ms, agents: agents}
	}
	return m
}

// hubMetrics are automation.Metrics over the metrics-source plugins and the
// hub's own metrics.
type hubMetrics struct {
	devices store.Devices
	sources PluginMetricsSources
	// builtin is nil when the hub keeps no metrics.
	builtin *builtinMetrics
}

// errNoMetrics is a device metric with neither a plugin nor built-in
// metrics to read it from.
var errNoMetrics = errors.New("this hub keeps no metrics, and no metrics-source plugin has this device")

// DeviceMetric implements automation.Metrics.
func (m hubMetrics) DeviceMetric(ctx context.Context, device, metric string) (float64, error) {
	d, err := findDevice(ctx, m.devices, device)
	if err != nil {
		return 0, err
	}
	if c, ok := m.sources.claim(ctx, d.ID); ok {
		return m.sources.current(ctx, c, metric)
	}
	if m.builtin == nil {
		return 0, fmt.Errorf("device %s: %w", device, errNoMetrics)
	}
	return m.builtin.deviceMetric(ctx, d, metric)
}

// Query implements automation.Metrics.
func (m hubMetrics) Query(ctx context.Context, q string) ([]float64, error) {
	return m.sources.query(ctx, q)
}

// findDevice returns the device whose id, name or hostname is ref.
func findDevice(ctx context.Context, devices store.Devices, ref string) (store.Device, error) {
	all, err := devices.List(ctx)
	if err != nil {
		return store.Device{}, err
	}
	for _, d := range all {
		if d.ID == ref || d.Name == ref || strings.EqualFold(d.Hostname, ref) {
			return d, nil
		}
	}
	return store.Device{}, fmt.Errorf("device %s: %w", ref, store.ErrNotFound)
}
