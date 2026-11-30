// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gvart/hearth/internal/metrics"
	"github.com/gvart/hearth/internal/store"
)

// Metrics statuses. Anything but ok comes with no charts and is not an error:
// the UI shows why there is nothing to draw.
const (
	metricsOK            = "ok"
	metricsNotConfigured = "not_configured"
	metricsUnreachable   = "unreachable"
	metricsNoData        = "no_data"
)

// Metrics sources.
const (
	sourcePlugin  = "plugin"
	sourceBuiltin = "builtin"
)

const (
	defaultMetricsRange = time.Hour
	minMetricsRange     = 5 * time.Minute
	maxMetricsRange     = 7 * 24 * time.Hour
	// metricsPoints is roughly how many points a chart gets.
	metricsPoints  = 120
	minMetricsStep = 15 * time.Second
)

// MetricsJSON is the body of GET /devices/{id}/metrics.
type MetricsJSON struct {
	// Source is builtin (the hub's own metrics, sent by the agent) or
	// plugin (a metrics-source plugin whose device links to this one).
	Source string `json:"source"`
	// Status is ok, not_configured, unreachable (the plugin did not
	// answer) or no_data (builtin).
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	// Plugin, PluginInstance and PluginDevice are the plugin device the
	// series are of, and Target what the plugin read them of in its own
	// words (a Prometheus instance label); set when Source is plugin.
	Plugin         string `json:"plugin,omitempty"`
	PluginInstance string `json:"plugin_instance,omitempty"`
	PluginDevice   string `json:"plugin_device,omitempty"`
	Target         string `json:"target,omitempty"`
	// Start and End bound the charted range, in unix milliseconds; set when
	// Status is ok.
	Start  int64       `json:"start,omitempty"`
	End    int64       `json:"end,omitempty"`
	Charts []ChartJSON `json:"charts"`
}

// ChartJSON is one chart series; each point is [unix milliseconds, value].
type ChartJSON struct {
	Key    string       `json:"key"`
	Name   string       `json:"name"`
	Unit   string       `json:"unit"`
	Points [][2]float64 `json:"points"`
}

// deviceMetrics serves a device's chart series: from the metrics-source
// plugin whose device links to it, such as Prometheus, else from the hub's
// own metrics; ?source=builtin or ?source=plugin picks one. ?names=cpu,memory
// limits the series. A plugin that does not answer, or a device that sent
// no metrics, is a normal answer with a status, never a 5xx.
func (a *api) deviceMetrics(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	var names []string
	if v := q.Get("names"); v != "" {
		for n := range strings.SplitSeq(v, ",") {
			if !metrics.IsKnown(n) {
				writeError(w, http.StatusBadRequest, "bad_request", "unknown metric "+strconv.Quote(n))
				return
			}
			names = append(names, n)
		}
	}
	source := q.Get("source")
	switch source {
	case "", sourceBuiltin, sourcePlugin:
	default:
		writeError(w, http.StatusBadRequest, "bad_request", "source must be builtin or plugin")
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
	d, err := a.store.Devices().Get(ctx, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "no such device")
		return
	}
	if err != nil {
		a.log.ErrorContext(ctx, "get device", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "cannot get device")
		return
	}
	end := a.now()
	start := end.Add(-window)
	out := MetricsJSON{Source: sourceBuiltin, Charts: []ChartJSON{}}
	if source != sourceBuiltin {
		if c, ok := a.metricsSources.claim(ctx, d.ID); ok {
			out.Source, out.Plugin, out.PluginInstance, out.PluginDevice = sourcePlugin, c.plugin, c.instance, c.device
			charts, target, err := a.metricsSources.charts(ctx, c, names, start, end, metricsStep(window))
			if err != nil {
				a.log.WarnContext(ctx, "read metrics from plugin", "device_id", d.ID, "plugin", c.plugin, "err", err)
				out.Status = metricsUnreachable
				out.Message = "cannot read from the " + c.plugin + " plugin: " + err.Error()
				writeJSON(w, http.StatusOK, out)
				return
			}
			out.Status, out.Target, out.Charts = metricsOK, target, charts
			out.Start, out.End = start.UnixMilli(), end.UnixMilli()
			writeJSON(w, http.StatusOK, out)
			return
		}
		if source == sourcePlugin {
			out.Source = sourcePlugin
			out.Status = metricsNotConfigured
			out.Message = "no metrics-source plugin, such as Prometheus, has a device linked to this one"
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	if a.metrics == nil {
		out.Status = metricsNotConfigured
		out.Message = "this hub keeps no metrics"
	} else if err := a.builtinCharts(ctx, &out, d.ID, names, start, end); err != nil {
		a.log.ErrorContext(ctx, "read metrics", "device_id", d.ID, "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "cannot read metrics")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// metricsStep spreads window over about metricsPoints points, in whole seconds.
func metricsStep(window time.Duration) time.Duration {
	return max((window / metricsPoints).Truncate(time.Second), minMetricsStep)
}

// deviceAddrs is a device's hostname and the addresses of its facts.
type deviceAddrs struct {
	Hostname string
	// Addrs are its IP addresses, in CIDR notation as facts carry them.
	Addrs []string
}

// promDevice is what matching a device to an integration's nodes (Talos)
// knows of d: its hostname and the addresses from its facts.
func promDevice(d store.Device) deviceAddrs {
	out := deviceAddrs{Hostname: d.Hostname}
	var f Facts
	if json.Unmarshal(d.Facts, &f) == nil {
		if out.Hostname == "" {
			out.Hostname = f.Hostname
		}
		for _, i := range f.Interfaces {
			out.Addrs = append(out.Addrs, i.IPs...)
		}
	}
	return out
}
