// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// maxTargets is the most devices the plugin reports, of all its
// instances: the hub takes no more from a plugin. The rest are counted in
// status as not shown.
const maxTargets = 256

// target is one node-exporter target of a Prometheus: a device of the
// plugin.
type target struct {
	// ID is its device ID, made from Instance: the hub's device IDs allow
	// no ':' or '['.
	ID string
	// Instance is its instance label, which the chart queries select.
	Instance string
	Nodename string
	Job      string
}

// readTargets reads the node-exporter targets the Prometheus scrapes, by
// node_uname_info, sorted by instance label. A target with no instance
// label is left out, and so is a second series of the same instance.
func (c *client) readTargets(ctx context.Context) ([]target, error) {
	ss, err := c.query(ctx, "node_uname_info", c.now())
	if err != nil {
		return nil, fmt.Errorf("node_uname_info: %w", err)
	}
	var out []target
	seen := map[string]bool{}
	for _, s := range ss {
		inst := s.Labels["instance"]
		if inst == "" || seen[inst] || len(inst) > 256 {
			continue
		}
		seen[inst] = true
		out = append(out, target{Instance: inst, Nodename: clip(s.Labels["nodename"], 128), Job: clip(s.Labels["job"], 128)})
	}
	slices.SortFunc(out, func(a, b target) int { return strings.Compare(a.Instance, b.Instance) })
	return out, nil
}

// idRE is what a device ID looks like to the hub.
var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// badIDChars are the characters a device ID may not hold.
var badIDChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// targetID is a device ID for the instance label inst of the Prometheus
// instance prom: inst with every run of other characters as '-'
// (10.0.0.5:9100 is 10.0.0.5-9100), or, if that is taken, too long or
// empty, cut and followed by a hash of both.
func targetID(prom, inst string, taken map[string]bool) string {
	id := strings.Trim(badIDChars.ReplaceAllString(inst, "-"), "-._")
	if idRE.MatchString(id) && !taken[id] {
		return id
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(prom + "/" + inst))
	suffix := fmt.Sprintf("-%08x", h.Sum32())
	if len(id) > 64-len(suffix) {
		id = id[:64-len(suffix)]
	}
	if id == "" {
		id = "t"
	}
	return id + suffix
}

// links are the keys the hub links a target to a Hearth device by: its
// instance host when that is an address a host can be reached at (not
// loopback, link-local or unspecified), and its hostname: its nodename, or
// its instance host when that is a name.
func (t target) links() map[string]string {
	links := map[string]string{}
	host := instanceHost(t.Instance)
	if ip, ok := addrKey(host); ok {
		links["ip"] = ip
	}
	if h := hostKey(t.Nodename); h != "" {
		links["hostname"] = h
	} else if h := hostKey(host); h != "" {
		links["hostname"] = h
	}
	return links
}

// instanceHost strips the port from an instance label ("10.0.0.5:9100").
func instanceHost(inst string) string {
	if h, _, err := net.SplitHostPort(inst); err == nil {
		return h
	}
	return strings.Trim(inst, "[]")
}

// addrKey returns a as text if it is an IP address a host can be reached
// at: not loopback, link-local or unspecified.
func addrKey(a string) (string, bool) {
	ip, err := netip.ParseAddr(strings.TrimSpace(a))
	if err != nil {
		return "", false
	}
	ip = ip.Unmap().WithZone("")
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return "", false
	}
	return ip.String(), true
}

// hostKey is name as a hostname to link by, lower-case, without a trailing
// dot: "" for an empty name, localhost, an IP address or one with a space.
func hostKey(name string) string {
	n := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
	if n == "" || n == "localhost" || n == "localhost.localdomain" || strings.ContainsAny(n, " \t/") || len(n) > 128 {
		return ""
	}
	if _, err := netip.ParseAddr(n); err == nil {
		return ""
	}
	return n
}

// chart is a series device charts show, and a metric trigger reads.
type chart struct {
	key, name, unit string
	// query is its PromQL: %[1]s is the quoted instance, %[2]s the rate
	// window.
	query string
}

// charts are the node-exporter series of a device chart, in chart order:
// the hub's metrics of the same names.
var charts = []chart{
	{
		"cpu", "CPU", "percent",
		`100 * (1 - avg(rate(node_cpu_seconds_total{instance=%[1]s,mode="idle"}[%[2]s])))`,
	},
	{
		"memory", "Memory", "percent",
		`100 * (1 - node_memory_MemAvailable_bytes{instance=%[1]s} / node_memory_MemTotal_bytes{instance=%[1]s})`,
	},
	{
		"disk", "Disk /", "percent",
		`100 * (1 - node_filesystem_avail_bytes{instance=%[1]s,mountpoint="/"} / node_filesystem_size_bytes{instance=%[1]s,mountpoint="/"})`,
	},
}

// chartLabel is the label the combined query marks each chart's series
// with.
const chartLabel = "hearth_chart"

// minRateWindow covers at least a few scrapes at the default 15-30 s
// interval.
const minRateWindow = 2 * time.Minute

// chartQuery is one PromQL query for the charts of keys (every chart if
// none) of instance inst: each chart's expression marked with its key in
// chartLabel, joined with or, so that one http call reads them all.
func chartQuery(inst string, keys []string, rateWindow time.Duration) string {
	window := strconv.FormatInt(int64(max(rateWindow, minRateWindow)/time.Second), 10) + "s"
	var parts []string
	for _, c := range charts {
		if len(keys) > 0 && !slices.Contains(keys, c.key) {
			continue
		}
		q := fmt.Sprintf(c.query, strconv.Quote(inst), window)
		parts = append(parts, fmt.Sprintf(`label_replace(%s, %q, %q, "", "")`, q, chartLabel, c.key))
	}
	return strings.Join(parts, " or ")
}

// point is a sample as the hub takes it: [unix milliseconds, value].
type point [2]float64

// chartSeries is a chart's series in a metrics.query answer.
type chartSeries struct {
	Metric string  `json:"metric"`
	Name   string  `json:"name"`
	Unit   string  `json:"unit"`
	Points []point `json:"points"`
}

// chartsOf splits the combined query's answer into charts, in chart order,
// for keys (every chart if none): of each, the first of its series by
// labels, its NaN and infinite values left out. A chart with no series has
// no points.
func chartsOf(ss []series, keys []string) []chartSeries {
	out := []chartSeries{}
	for _, c := range charts {
		if len(keys) > 0 && !slices.Contains(keys, c.key) {
			continue
		}
		var mine []series
		for _, s := range ss {
			if s.Labels[chartLabel] == c.key {
				mine = append(mine, s)
			}
		}
		slices.SortFunc(mine, func(a, b series) int { return strings.Compare(labelText(a.Labels), labelText(b.Labels)) })
		cs := chartSeries{Metric: c.key, Name: c.name, Unit: c.unit, Points: []point{}}
		if len(mine) > 0 {
			cs.Points = points(mine[0].Samples)
		}
		out = append(out, cs)
	}
	return out
}

// points are samples as points, NaN and infinite values left out.
func points(ss []sample) []point {
	out := make([]point, 0, len(ss))
	for _, s := range ss {
		if !math.IsNaN(s.V) && !math.IsInf(s.V, 0) {
			out = append(out, point{float64(s.T.UnixMilli()), s.V})
		}
	}
	return out
}

// labelText is labels as one sortable string.
func labelText(l map[string]string) string {
	keys := make([]string, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + l[k] + ",")
	}
	return b.String()
}
