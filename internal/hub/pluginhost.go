// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"time"

	"github.com/gvart/hearth/internal/metrics"
	"github.com/gvart/hearth/internal/notify"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/store"
)

// The core seams of the hub plugins' host functions and kinds
// (plugins.HostDeps, notify.PluginNotifier).

// PluginDevices lists Hearth's devices for devices.list and devices.get:
// what plugins.HostDeviceOf keeps of each, never a label, a ceiling or a
// token.
type PluginDevices struct{ Devices store.Devices }

// HostDevices implements plugins.DeviceLister.
func (d PluginDevices) HostDevices(ctx context.Context) ([]plugins.HostDevice, error) {
	devs, err := d.Devices.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]plugins.HostDevice, 0, len(devs))
	for _, dev := range devs {
		out = append(out, plugins.HostDeviceOf(dev, dev.Status == store.StatusOnline))
	}
	return out, nil
}

// PluginMetrics records metrics.put's samples in the hub's metrics store,
// as of device plugin/<plugin>/<device>: never as a Hearth device's.
type PluginMetrics struct{ Store *metrics.Store }

// PutPluginSamples implements plugins.MetricsSink.
func (m PluginMetrics) PutPluginSamples(ctx context.Context, plugin string, at time.Time, samples []plugins.MetricSample) error {
	byDevice := map[string][]metrics.Sample{}
	var order []string
	for _, s := range samples {
		id := "plugin/" + plugin + "/" + s.Device
		if _, ok := byDevice[id]; !ok {
			order = append(order, id)
		}
		byDevice[id] = append(byDevice[id], metrics.Sample{Name: s.Metric, Value: s.Value})
	}
	for _, id := range order {
		if err := m.Store.Write(ctx, id, at, byDevice[id]); err != nil {
			return err
		}
	}
	return nil
}

// PluginEvents are the registry's device events for events.subscribe.
type PluginEvents struct{ Registry *Registry }

// SubscribeEvents implements plugins.EventSource.
func (e PluginEvents) SubscribeEvents() (<-chan plugins.HostEvent, func()) {
	in, stop := e.Registry.Subscribe()
	out := make(chan plugins.HostEvent, 16)
	done := make(chan struct{})
	go func() {
		defer close(out)
		for {
			select {
			case <-done:
				return
			case ev, ok := <-in:
				if !ok {
					return
				}
				if ev.Type != EventDeviceOnline && ev.Type != EventDeviceOffline {
					continue
				}
				select {
				case out <- plugins.HostEvent{Name: ev.Type, Device: ev.Device.ID}:
				default: // a plugin that is behind misses events, never blocks the bus
				}
			}
		}
	}()
	return out, func() {
		stop()
		close(done)
	}
}

// PluginNotifier sends a notify channel of type plugin through the notifier
// plugin it names, on the master running its instance.
type PluginNotifier struct{ Manager *plugins.Manager }

// NotifyPlugin implements notify.PluginNotifier.
func (n PluginNotifier) NotifyPlugin(ctx context.Context, plugin, instance, channel string, m notify.Message) error {
	return n.Manager.Notify(ctx, plugin, instance, plugins.Notification{
		Channel: channel, Title: m.Title, Body: m.Body, Link: m.Link, LinkLabel: m.LinkLabel,
	})
}
