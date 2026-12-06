// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"net/http"
	"regexp"
	"time"

	"github.com/gvart/hearth/internal/metrics"
)

// A hub plugin's device's samples (metrics.put, permissions metrics: write),
// as the plugin device's page charts them:
//
//	GET /api/v1/plugins/{name}/devices/{device}/metrics?range=1h
//
// They are kept as of device plugin/<name>/<device> in this hub's metrics
// store (PluginMetrics), never as a Hearth device's; like an agent's
// metrics, a hub keeps the samples of the plugins it ran. Any metric name the
// plugin chose is charted, at most maxPluginSeries of them; the names
// Hearth knows (cpu, memory, …) with their names and units.

// maxPluginSeries bounds the charts of one plugin device.
const maxPluginSeries = 16

// pluginPartRE is what a plugin's name and its device's id look like, as
// the hub checks them when the plugin reports (plugins idRE).
var pluginPartRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func (a *api) pluginMetricsRoutes(mux *http.ServeMux) {
	if a.registryPlugins == nil {
		return
	}
	mux.Handle("GET /api/v1/plugins/{name}/devices/{device}/metrics", a.auth(a.pluginDeviceMetrics))
}

func (a *api) pluginDeviceMetrics(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name, device := r.PathValue("name"), r.PathValue("device")
	if !pluginPartRE.MatchString(name) || !pluginPartRE.MatchString(device) {
		writeError(w, http.StatusBadRequest, "bad_request", "a plugin's name and a device's id are ids")
		return
	}
	window := defaultMetricsRange
	if v := r.URL.Query().Get("range"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < minMetricsRange || d > maxMetricsRange {
			writeError(w, http.StatusBadRequest, "bad_request", "range must be a duration from 5m to 168h")
			return
		}
		window = d
	}
	if _, ok := a.installedPlugin(w, r); !ok {
		return
	}
	out := MetricsJSON{Source: sourcePlugin, Plugin: name, PluginDevice: device, Charts: []ChartJSON{}}
	if a.metrics == nil {
		out.Status, out.Message = metricsNotConfigured, "this hub keeps no metrics"
		writeJSON(w, http.StatusOK, out)
		return
	}
	end := a.now()
	start := end.Add(-window)
	id := "plugin/" + name + "/" + device
	names, err := a.metrics.Names(ctx, id, start, maxPluginSeries)
	if err != nil {
		a.writeActionError(w, r, "read the plugin device's metrics", err)
		return
	}
	out.Start, out.End = start.UnixMilli(), end.UnixMilli()
	if len(names) > 0 {
		series, err := a.metrics.Query(ctx, id, names, start, end, metricsStep(window))
		if err != nil {
			a.writeActionError(w, r, "read the plugin device's metrics", err)
			return
		}
		out.Charts = pluginChartList(names, series)
	}
	out.Status = metricsOK
	if len(out.Charts) == 0 {
		out.Status, out.Message = metricsNoData, "the plugin sent no samples of this device in this range"
	}
	writeJSON(w, http.StatusOK, out)
}

// pluginChartList is series as charts, by name: a name Hearth knows with
// its name and unit, any other as the plugin named it, with no unit.
func pluginChartList(names []string, series map[string][]metrics.Point) []ChartJSON {
	out := []ChartJSON{}
	for _, n := range names {
		pts := series[n]
		if len(pts) == 0 {
			continue
		}
		c := ChartJSON{Key: n, Name: n, Points: make([][2]float64, 0, len(pts))}
		for _, k := range metrics.Known {
			if k.Key == n {
				c.Name, c.Unit = k.Name, k.Unit
			}
		}
		for _, p := range pts {
			c.Points = append(c.Points, [2]float64{float64(p.T.UnixMilli()), p.V})
		}
		out = append(out, c)
	}
	return out
}
