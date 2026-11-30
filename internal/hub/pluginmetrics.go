// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/gvart/hearth/internal/plugins"
)

// MetricsSourcePlugins is what PluginMetricsSources needs of the plugin
// manager: ClusterPlugins, with Devices set so that plugin devices are
// linked.
type MetricsSourcePlugins interface {
	Running() []plugins.Manifest
	PluginsContext(ctx context.Context) []plugins.Status
	QueryMetrics(ctx context.Context, name, instance string, q plugins.MetricsQuery) (json.RawMessage, error)
}

// PluginMetricsSources asks the running metrics-source plugins
// (plugin-ecosystem.md §3, What core gives back) for a device's metrics:
// a plugin of that kind claims a Hearth device when one of its devices
// links to it by its link keys, such as a Prometheus target by its address
// or node name. Device charts, metric triggers and MCP's device_metrics ask
// the claiming plugin first and fall back to the hub's own metrics. A
// plugin that does not declare metrics-source is never asked, whatever its
// devices link to. The zero value claims nothing.
type PluginMetricsSources struct {
	Plugins MetricsSourcePlugins
	// Claims, if set, keeps the linked listing for a few seconds, so that
	// the charts and triggers of many devices list the plugins once. It
	// must not be shared with a cache of unlinked listings.
	Claims *PluginStatesCache
}

// claimsTimeout bounds the listing claims are read from: it reads the other
// masters running plugins.
const claimsTimeout = 5 * time.Second

// metricsClaim is the plugin device that claims a Hearth device.
type metricsClaim struct {
	plugin, instance, device, name string
}

// metricsSourceNames are the names of the running metrics-source plugins.
func (s PluginMetricsSources) metricsSourceNames() []string {
	if s.Plugins == nil {
		return nil
	}
	var out []string
	for _, m := range s.Plugins.Running() {
		if slices.Contains(m.Kinds, plugins.PluginKindMetricsSource) && len(m.Instances) > 0 {
			out = append(out, m.Name)
		}
	}
	return out
}

// claim is the metrics-source plugin device linked to Hearth device id:
// the first by plugin, instance and device ID when several are.
func (s PluginMetricsSources) claim(ctx context.Context, id string) (metricsClaim, bool) {
	names := s.metricsSourceNames()
	if len(names) == 0 {
		return metricsClaim{}, false
	}
	read := func() []plugins.Status {
		// Not bound by the caller's context: a listing read under a request
		// that went away would be kept with nothing linked.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimsTimeout)
		defer cancel()
		return s.Plugins.PluginsContext(rctx)
	}
	var found []metricsClaim
	for _, st := range s.Claims.getOr(read) {
		if !slices.Contains(names, st.Name) {
			continue
		}
		for _, d := range st.Devices {
			if d.LinkedDevice == id {
				found = append(found, metricsClaim{plugin: st.Name, instance: d.Instance, device: d.ID, name: d.Name})
			}
		}
	}
	if len(found) == 0 {
		return metricsClaim{}, false
	}
	slices.SortFunc(found, func(a, b metricsClaim) int {
		return strings.Compare(a.plugin+"\x00"+a.instance+"\x00"+a.device, b.plugin+"\x00"+b.instance+"\x00"+b.device)
	})
	return found[0], true
}

// metricsAnswer is a metrics-source plugin's answer to metrics.query
// (docs/plugins.md, Kinds).
type metricsAnswer struct {
	// Target is what the plugin read the device's series of, in its own
	// words (a Prometheus instance label).
	Target string `json:"target"`
	Series []struct {
		Metric string            `json:"metric"`
		Name   string            `json:"name"`
		Unit   string            `json:"unit"`
		Labels map[string]string `json:"labels"`
		Points [][2]float64      `json:"points"`
	} `json:"series"`
}

func (s PluginMetricsSources) ask(ctx context.Context, plugin, instance string, q plugins.MetricsQuery) (metricsAnswer, error) {
	raw, err := s.Plugins.QueryMetrics(ctx, plugin, instance, q)
	if err != nil {
		return metricsAnswer{}, err
	}
	var a metricsAnswer
	if err := json.Unmarshal(raw, &a); err != nil {
		return metricsAnswer{}, fmt.Errorf("plugin %s: metrics.query: %w", plugin, err)
	}
	return a, nil
}

// charts are c's chart series from start to end every step, those of
// names only if any, and what the plugin read them of.
func (s PluginMetricsSources) charts(ctx context.Context, c metricsClaim, names []string, start, end time.Time, step time.Duration) ([]ChartJSON, string, error) {
	a, err := s.ask(ctx, c.plugin, c.instance, plugins.MetricsQuery{Device: c.device, From: start, To: end, Step: step.String()})
	if err != nil {
		return nil, "", err
	}
	out := []ChartJSON{}
	for _, ser := range a.Series {
		if ser.Metric == "" || (len(names) > 0 && !slices.Contains(names, ser.Metric)) {
			continue
		}
		pts := make([][2]float64, 0, len(ser.Points))
		for _, p := range ser.Points {
			if !math.IsNaN(p[1]) && !math.IsInf(p[1], 0) {
				pts = append(pts, p)
			}
		}
		out = append(out, ChartJSON{Key: ser.Metric, Name: ser.Name, Unit: ser.Unit, Points: pts})
	}
	return out, a.Target, nil
}

// errNoValue is a metric a plugin has no value of now.
var errNoValue = errors.New("no value for this metric now")

// current is the value of c's metric now.
func (s PluginMetricsSources) current(ctx context.Context, c metricsClaim, metric string) (float64, error) {
	a, err := s.ask(ctx, c.plugin, c.instance, plugins.MetricsQuery{Device: c.device, Metric: metric, To: time.Now().UTC()})
	if err != nil {
		return 0, err
	}
	for _, ser := range a.Series {
		if ser.Metric != metric {
			continue
		}
		for i := len(ser.Points) - 1; i >= 0; i-- {
			if v := ser.Points[i][1]; !math.IsNaN(v) && !math.IsInf(v, 0) {
				return v, nil
			}
		}
	}
	return 0, fmt.Errorf("%s of %s (plugin %s): %w", metric, c.name, c.plugin, errNoValue)
}

// errNoQuerySource refuses a query with no metrics-source plugin to run it.
var errNoQuerySource = errors.New("a query needs a metrics-source plugin, such as Prometheus: turn it on under Platforms and add your Prometheus")

// query runs q, a query in the source's own language (PromQL), on the
// metrics-source plugin's instance, if there is exactly one: the value of
// each series now.
func (s PluginMetricsSources) query(ctx context.Context, q string) ([]float64, error) {
	var where []string
	if s.Plugins != nil {
		for _, m := range s.Plugins.Running() {
			if slices.Contains(m.Kinds, plugins.PluginKindMetricsSource) {
				for _, in := range m.Instances {
					where = append(where, m.Name+"/"+in.ID)
				}
			}
		}
	}
	switch len(where) {
	case 0:
		return nil, errNoQuerySource
	case 1:
	default:
		slices.Sort(where)
		return nil, fmt.Errorf("a query goes to one metrics source, and %d are set up (%s): keep one", len(where), strings.Join(where, ", "))
	}
	plugin, instance, _ := strings.Cut(where[0], "/")
	a, err := s.ask(ctx, plugin, instance, plugins.MetricsQuery{Query: q, To: time.Now().UTC()})
	if err != nil {
		return nil, err
	}
	var out []float64
	for _, ser := range a.Series {
		for _, p := range ser.Points {
			if !math.IsNaN(p[1]) && !math.IsInf(p[1], 0) {
				out = append(out, p[1])
			}
		}
	}
	return out, nil
}
