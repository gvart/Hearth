// SPDX-License-Identifier: AGPL-3.0-only

// Command prometheus is the official Prometheus plugin of Hearth
// (docs/prometheus.md). Each instance is one Prometheus, read over its HTTP
// API:
//
//   - as an integration, one device per node-exporter target it scrapes
//     (node_uname_info), read again at each discover, with the keys the hub
//     links it to a Hearth device by: its address and its node name;
//   - as a metrics source, it answers the hub's metrics.query for a device
//     linked to one of its targets: the CPU, memory and root disk use of
//     device charts, metric triggers and MCP's device_metrics, in one
//     PromQL query; and a metric trigger's own PromQL query;
//   - commands status, targets and target, all of class read.
//
// It only reads, and reaches only the URL an admin typed into the
// instance's settings. It is built by `task plugins:build` (GOOS=wasip1
// GOARCH=wasm) and bundled into the hub. Like every official plugin, it
// imports only pkg/sdk and the standard library.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

const version = "0.1.0"

func main() {
	pr := newPlugin(sdk.HTTP)
	if err := pr.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// States of an instance's reads, as the status command reports them.
const (
	stateConnecting  = "connecting"
	stateOK          = "ok"
	stateUnavailable = "unavailable"
)

const (
	// maxQueryAnswer bounds the answer to a PromQL query, under the 256 KiB
	// the hub takes as a request's result.
	maxQueryAnswer = 240 << 10
	// discoverStartBy is how long into a discover a read of targets may
	// still start. A read started by then ends within the hub's 10 s http
	// timeout, so a discover takes about 20 s at most, under the 30 s the
	// hub waits for it, however many Prometheus servers do not answer.
	discoverStartBy = 10 * time.Second
)

// prometheus is the plugin: its instances, by ID.
type prometheus struct {
	p    *sdk.Plugin
	do   doer
	pace *pacer
	// startBy is discoverStartBy; tests shorten it.
	startBy time.Duration

	mu        sync.Mutex
	instances map[string]*instance
	// shown are the targets reported as devices at the last report, by
	// device ID: what metrics.query and the commands look a device up in.
	shown map[string]shownTarget
	// notShown counts the targets past maxTargets at the last report.
	notShown int
}

// shownTarget is a target reported as a device, with its instance.
type shownTarget struct {
	target
	instance string
}

// instance is one configured Prometheus.
type instance struct {
	id string
	// c is nil when its settings are wrong; err says why.
	c   *client
	url string

	mu sync.Mutex
	// targets are those of the last read that succeeded.
	targets []target
	readAt  time.Time
	read    bool
	// err is why the last read failed.
	err error
	// failed is whether the last read that was tried failed.
	failed bool
}

func newPlugin(do doer) *prometheus {
	pr := &prometheus{do: do, pace: &pacer{gap: callGap}, startBy: discoverStartBy, instances: map[string]*instance{}, shown: map[string]shownTarget{}}
	pr.p = &sdk.Plugin{
		Name: "prometheus", Version: version,
		Configure: pr.configure, Discover: pr.discover, Handle: pr.handle, HandleMetricsQuery: pr.metricsQuery,
	}
	return pr
}

// configure takes an instance's settings (its URL, and a username for
// basic auth) and secrets (a password or a bearer token). The hub restarts
// the plugin when its instances change, and asks for its devices once
// they are configured: the targets are read then.
func (pr *prometheus) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		URL      string `json:"url"`
		Username string `json:"username"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	inst := &instance{id: in.ID}
	c, err := newClient(set.URL, set.Username, in.Secrets["password"], in.Secrets["token"], pr.do, pr.pace)
	if err != nil {
		inst.err = err
	} else {
		inst.c, inst.url = c, c.base.String()
	}
	pr.mu.Lock()
	pr.instances[in.ID] = inst
	pr.mu.Unlock()
	return err
}

// sorted are the instances, by ID.
func (pr *prometheus) sorted() []*instance {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	out := make([]*instance, 0, len(pr.instances))
	for _, in := range pr.instances {
		out = append(out, in)
	}
	slices.SortFunc(out, func(a, b *instance) int { return strings.Compare(a.id, b.id) })
	return out
}

// find is the instance a command or request is for: the one it names, the
// one whose device it names, or the only one.
func (pr *prometheus) find(id, device string) (*instance, error) {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	if id == "" && device != "" {
		id = pr.shown[device].instance
	}
	if id == "" && len(pr.instances) == 1 {
		for k := range pr.instances {
			id = k
		}
	}
	in := pr.instances[id]
	if in == nil {
		if id == "" {
			return nil, errors.New("name the Prometheus: this plugin has several")
		}
		return nil, fmt.Errorf("no Prometheus %q", id)
	}
	return in, nil
}

// refresh reads in's targets again; a failed read keeps those of the last
// one that succeeded, and says why.
func (in *instance) refresh(ctx context.Context) {
	if in.c == nil {
		return
	}
	if ctx.Err() != nil {
		in.notRead()
		return
	}
	ts, err := in.c.readTargets(ctx)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		// Its turn did not come in time.
		in.notRead()
		return
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	in.read, in.err, in.failed = true, err, err != nil
	if err == nil {
		in.targets, in.readAt = ts, time.Now().UTC()
	}
}

// notRead marks in unavailable until the next discover: others that did
// not answer took its time. It keeps the targets of its last read.
func (in *instance) notRead() {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.read = true
	in.err = errors.New("not read: Prometheus servers that did not answer took the time a discover has to start its reads")
}

// rank orders reads in a discover: those whose last read succeeded
// first, then those not read yet or not read in time, then those whose
// last read failed.
func (in *instance) rank() int {
	in.mu.Lock()
	defer in.mu.Unlock()
	switch {
	case in.failed:
		return 2
	case in.read && in.err == nil:
		return 0
	}
	return 1
}

// state is how in's reads go.
func (in *instance) state() string {
	switch {
	case in.err != nil:
		return stateUnavailable
	case !in.read:
		return stateConnecting
	}
	return stateOK
}

// discover reads every Prometheus's targets and reports them as devices.
// One that cannot be read keeps the targets of its last read, so that the
// devices they chart for stay linked and say it is unreachable; an error
// would end the plugin.
//
// Reads start only in its first discoverStartBy, and those whose last read
// failed go last, so that a Prometheus that does not answer holds up no
// other once known; one not read in time is unavailable until the next
// discover.
func (pr *prometheus) discover(ctx context.Context) ([]sdk.Device, error) {
	start, cancel := context.WithTimeout(ctx, pr.startBy)
	defer cancel()
	list := pr.sorted()
	rank := map[*instance]int{}
	for _, in := range list {
		rank[in] = in.rank()
	}
	slices.SortStableFunc(list, func(a, b *instance) int { return rank[a] - rank[b] })
	for _, in := range list {
		in.refresh(start)
	}
	return pr.devices(), nil
}

// devices are the targets of every instance as devices, at most maxTargets
// in all, and kept as the shown targets.
func (pr *prometheus) devices() []sdk.Device {
	list := pr.sorted()
	devs := []sdk.Device{}
	shown := map[string]shownTarget{}
	taken := map[string]bool{}
	notShown := 0
	for _, in := range list {
		in.mu.Lock()
		ts := slices.Clone(in.targets)
		in.mu.Unlock()
		for _, t := range ts {
			if len(devs) == maxTargets {
				notShown++
				continue
			}
			t.ID = targetID(in.id, t.Instance, taken)
			taken[t.ID] = true
			shown[t.ID] = shownTarget{target: t, instance: in.id}
			name := t.Nodename
			if name == "" {
				name = t.Instance
			}
			d := sdk.Device{ID: t.ID, Instance: in.id, Name: name, Kind: "server", Entities: []sdk.Entity{
				{ID: "instance", Name: "Instance", Kind: "text", State: t.Instance},
				{ID: "job", Name: "Job", Kind: "text", State: t.Job},
			}}
			if l := t.links(); len(l) > 0 {
				d.Links = l
			}
			devs = append(devs, d)
		}
	}
	pr.mu.Lock()
	pr.shown, pr.notShown = shown, notShown
	pr.mu.Unlock()
	return devs
}

// target is the shown target of device ID id.
func (pr *prometheus) target(id string) (shownTarget, bool) {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	t, ok := pr.shown[id]
	return t, ok
}

// handle runs the plugin's commands, all of class read: status, how an
// instance's reads go (the stats on the plugin's page); targets, its
// table; and target, the card on a target's page.
func (pr *prometheus) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	in, err := pr.find(c.Instance, c.Device)
	if err != nil {
		return sdk.Result{}, err
	}
	switch c.Name {
	case "status":
		return pr.status(in), nil
	case "targets":
		pr.mu.Lock()
		var rows []map[string]any
		for _, t := range pr.shown {
			if t.instance == in.id {
				rows = append(rows, map[string]any{"id": t.ID, "name": t.Nodename, "instance": t.Instance, "job": t.Job})
			}
		}
		pr.mu.Unlock()
		slices.SortFunc(rows, func(a, b map[string]any) int { return strings.Compare(a["instance"].(string), b["instance"].(string)) })
		if rows == nil {
			rows = []map[string]any{}
		}
		return sdk.Result{Output: fmt.Sprintf("%d targets", len(rows)), Data: map[string]any{"rows": rows}}, nil
	case "target":
		t, ok := pr.target(c.Device)
		if !ok || t.instance != in.id {
			return sdk.Result{}, fmt.Errorf("no target %q", c.Device)
		}
		fields := []map[string]any{
			{"label": "Instance", "value": t.Instance},
			{"label": "Job", "value": t.Job},
			{"label": "Node name", "value": t.Nodename},
		}
		if in.c != nil {
			if ss, err := in.c.query(ctx, chartQuery(t.Instance, nil, minRateWindow), in.c.now()); err == nil {
				for _, cs := range chartsOf(ss, nil) {
					f := map[string]any{"label": cs.Name, "value": nil, "format": "percent"}
					if len(cs.Points) > 0 {
						f["value"] = cs.Points[0][1]
					}
					fields = append(fields, f)
				}
			}
		}
		return sdk.Result{Output: t.Instance, Data: map[string]any{"fields": fields}}, nil
	}
	return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
}

// status is how in's reads go, with the stats of the plugin's page.
func (pr *prometheus) status(in *instance) sdk.Result {
	pr.mu.Lock()
	n, notShown := 0, pr.notShown
	for _, t := range pr.shown {
		if t.instance == in.id {
			n++
		}
	}
	pr.mu.Unlock()
	in.mu.Lock()
	defer in.mu.Unlock()
	state := in.state()
	data := map[string]any{"state": state, "url": in.url, "targets": n}
	stats := []map[string]any{
		{"label": "Reads", "value": state, "format": "status"},
		{"label": "Targets", "value": n, "format": "number"},
	}
	if in.err != nil {
		data["error"] = in.err.Error()
	}
	if !in.readAt.IsZero() {
		data["read_at"] = in.readAt.Format(time.RFC3339)
		stats = append(stats, map[string]any{"label": "Last read", "value": in.readAt.Format(time.RFC3339), "format": "time"})
	}
	if notShown > 0 {
		data["not_shown"] = notShown
		stats = append(stats, map[string]any{"label": "Not shown", "value": notShown, "format": "number", "status": "warn"})
	}
	data["stats"] = stats
	out := fmt.Sprintf("%d node-exporter targets", n)
	switch state {
	case stateConnecting:
		out = "reading Prometheus for the first time"
	case stateUnavailable:
		out = "cannot read Prometheus: " + in.err.Error()
	}
	return sdk.Result{Output: out, Data: data}
}

// metricsQuery answers the hub's metrics.query: the charts of a device of
// the plugin (every chart when the metric is empty) from..to every step,
// or their value at to when there is no step; or, for a PromQL query, the
// value of each of its series now. The device is looked up among the
// shown targets; what the hub sends never goes into PromQL.
func (pr *prometheus) metricsQuery(ctx context.Context, q sdk.MetricsQuery) (any, error) {
	if q.Query != "" {
		return pr.promQL(ctx, q)
	}
	t, ok := pr.target(q.Device)
	if !ok || (q.Instance != "" && t.instance != q.Instance) {
		return nil, fmt.Errorf("no target %q", clip(q.Device, 64))
	}
	var keys []string
	if q.Metric != "" {
		if !slices.ContainsFunc(charts, func(c chart) bool { return c.key == q.Metric }) {
			return nil, fmt.Errorf("unknown metric %q: cpu, memory or disk", clip(q.Metric, 32))
		}
		keys = []string{q.Metric}
	}
	in, err := pr.find(t.instance, "")
	if err != nil {
		return nil, err
	}
	if in.c == nil {
		return nil, in.err
	}
	to, err := parseTime(q.To, in.c.now())
	if err != nil {
		return nil, err
	}
	var ss []series
	if q.Step == "" {
		ss, err = in.c.query(ctx, chartQuery(t.Instance, keys, minRateWindow), to)
	} else {
		step, perr := time.ParseDuration(q.Step)
		from, ferr := parseTime(q.From, time.Time{})
		switch {
		case perr != nil || step < time.Second:
			return nil, fmt.Errorf("bad step %q", clip(q.Step, 32))
		case ferr != nil || !from.Before(to):
			return nil, errors.New("from must be a time before to")
		case to.Sub(from)/step > 11000:
			return nil, errors.New("more than 11,000 points a series: a longer step")
		}
		ss, err = in.c.queryRange(ctx, chartQuery(t.Instance, keys, step), from, to, step)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"target": t.Instance, "series": chartsOf(ss, keys)}, nil
}

// promQL runs a metric trigger's PromQL query now on the instance asked,
// or the only one: the value of each series, with its labels.
func (pr *prometheus) promQL(ctx context.Context, q sdk.MetricsQuery) (any, error) {
	in, err := pr.find(q.Instance, "")
	if err != nil {
		return nil, err
	}
	if in.c == nil {
		return nil, in.err
	}
	ss, err := in.c.query(ctx, q.Query, in.c.now())
	if err != nil {
		return nil, err
	}
	type labelled struct {
		Labels map[string]string `json:"labels"`
		Points []point           `json:"points"`
	}
	out := make([]labelled, 0, len(ss))
	for _, s := range ss {
		out = append(out, labelled{Labels: s.Labels, Points: points(s.Samples)})
	}
	ans := map[string]any{"series": out}
	if b, _ := json.Marshal(ans); len(b) > maxQueryAnswer {
		return nil, fmt.Errorf("the query answers %d series, more than one answer to the hub holds (%d KiB): narrow it", len(ss), maxQueryAnswer>>10)
	}
	return ans, nil
}

// parseTime parses an RFC 3339 time, or is def when s is empty.
func parseTime(s string, def time.Time) (time.Time, error) {
	if s == "" {
		if def.IsZero() {
			return time.Time{}, errors.New("a time is required")
		}
		return def, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("bad time %q", clip(s, 40))
	}
	return t, nil
}
