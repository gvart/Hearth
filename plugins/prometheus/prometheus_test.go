// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

// fakeProm is the part of the Prometheus HTTP API the plugin uses
// (https://prometheus.io/docs/prometheus/latest/querying/api/): instant
// queries answer node_uname_info with its targets and any other query with
// vector; range queries answer with matrix. It records the queries it got.
type fakeProm struct {
	mu      sync.Mutex
	targets []map[string]string
	vector  string // JSON of data.result for other instant queries
	matrix  string // JSON of data.result for range queries
	auth    string // the Authorization it wants, if any
	fail    bool   // answer node_uname_info with an error
	queries []string
}

func (f *fakeProm) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		http.Error(w, "want a form POST", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := r.PostForm.Get("query")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, r.URL.Path+" "+q)
	if f.auth != "" && r.Header.Get("Authorization") != f.auth {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, "Unauthorized")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.Contains(q, "bad(") {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"status":"error","errorType":"bad_data","error":"invalid parameter \"query\": 1:4: parse error"}`)
		return
	}
	switch r.URL.Path {
	case "/prom/api/v1/query":
		if q != "node_uname_info" {
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":%s}}`, f.vector)
			return
		}
		if f.fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"status":"error","errorType":"unavailable","error":"tsdb not ready"}`)
			return
		}
		var parts []string
		for _, t := range f.targets {
			b, _ := json.Marshal(t)
			parts = append(parts, `{"metric":`+string(b)+`,"value":[1700000000.5,"1"]}`)
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, strings.Join(parts, ","))
	case "/prom/api/v1/query_range":
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":%s}}`, f.matrix)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeProm) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.queries...)
}

func serve(t *testing.T, h http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func noPace() *pacer { return &pacer{} }

// configured is the plugin with instance lab on f, its targets read.
func configured(t *testing.T, f *fakeProm, settings map[string]string, secrets map[string]string) *prometheus {
	t.Helper()
	pr := newPlugin(sdk.HTTP)
	pr.pace = noPace()
	if settings == nil {
		settings = map[string]string{}
	}
	if settings["url"] == "" {
		settings["url"] = serve(t, f) + "/prom/"
	}
	b, _ := json.Marshal(settings)
	if err := pr.configure(t.Context(), sdk.Instance{ID: "lab", Settings: b, Secrets: secrets}); err != nil {
		t.Fatal(err)
	}
	if _, err := pr.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	return pr
}

var labTargets = []map[string]string{
	{"instance": "nas.lan:9100", "nodename": "nas", "job": "node"},
	{"instance": "192.168.2.131:9100", "nodename": "raspberrypi", "job": "node"},
	{"instance": "[fd00::5]:9100", "nodename": "", "job": "node"},
	{"instance": "127.0.0.1:9100", "nodename": "localhost", "job": "self"},
	{"nodename": "no-instance"},
}

func TestNewClient(t *testing.T) {
	for _, tt := range []struct{ url, user, pass, token, want string }{
		{url: "", want: "want http(s)"},
		{url: "prometheus:9090", want: "want http(s)"},
		{url: "ftp://x", want: "want http(s)"},
		{url: "http://", want: "want http(s)"},
		{url: "http://u:p@x:9090", want: "no user"}, //nolint:gosec // G101: a URL with credentials, refused
		{url: "http://x?a=b", want: "no user"},
		{url: "http://x", user: "u", token: "t", want: "not both"},
	} {
		if _, err := newClient(tt.url, tt.user, tt.pass, tt.token, sdk.HTTP, noPace()); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("newClient(%q) = %v; want %q", tt.url, err, tt.want)
		}
	}
	c, err := newClient(" http://prom.lan:9090/prefix/ ", "", "", "", sdk.HTTP, noPace())
	if err != nil || c.base.String() != "http://prom.lan:9090/prefix" || c.auth != "" {
		t.Errorf("client = %+v, %v", c, err)
	}
}

func TestTargetsAndLinks(t *testing.T) {
	f := &fakeProm{targets: labTargets}
	pr := configured(t, f, nil, nil)
	devs := pr.devices()
	got := map[string]sdk.Device{}
	for _, d := range devs {
		got[d.ID] = d
	}
	want := map[string]map[string]string{
		"192.168.2.131-9100": {"ip": "192.168.2.131", "hostname": "raspberrypi"},
		"nas.lan-9100":       {"hostname": "nas"},
		"fd00-5-9100":        {"ip": "fd00::5"},
		// Loopback and localhost never link.
		"127.0.0.1-9100": {},
	}
	if len(devs) != len(want) {
		t.Fatalf("devices = %+v; want %d (no target without an instance)", devs, len(want))
	}
	for id, links := range want {
		d, ok := got[id]
		if !ok {
			t.Errorf("no device %s in %+v", id, devs)
			continue
		}
		if len(d.Links) != len(links) {
			t.Errorf("%s links = %v; want %v", id, d.Links, links)
		}
		for k, v := range links {
			if d.Links[k] != v {
				t.Errorf("%s links = %v; want %v", id, d.Links, links)
			}
		}
		if d.Instance != "lab" {
			t.Errorf("%s instance = %q", id, d.Instance)
		}
	}
	if got["nas.lan-9100"].Name != "nas" || got["fd00-5-9100"].Name != "[fd00::5]:9100" {
		t.Errorf("names = %q, %q; want the node name, else the instance", got["nas.lan-9100"].Name, got["fd00-5-9100"].Name)
	}
}

func TestTargetID(t *testing.T) {
	taken := map[string]bool{}
	a := targetID("lab", "10.0.0.5:9100", taken)
	taken[a] = true
	b := targetID("other", "10.0.0.5:9100", taken)
	long := targetID("lab", strings.Repeat("x", 100)+":9100", taken)
	odd := targetID("lab", "::", taken)
	for _, id := range []string{a, b, long, odd} {
		if !idRE.MatchString(id) {
			t.Errorf("id %q is not one the hub takes", id)
		}
	}
	if a != "10.0.0.5-9100" || a == b || len(long) != 64 {
		t.Errorf("ids %q %q %q", a, b, long)
	}
}

// Only maxTargets devices are reported, and status counts the rest.
func TestTargetCap(t *testing.T) {
	var ts []map[string]string
	for i := range maxTargets + 3 {
		ts = append(ts, map[string]string{"instance": fmt.Sprintf("10.0.%d.%d:9100", i/250, i%250+1)})
	}
	pr := configured(t, &fakeProm{targets: ts}, nil, nil)
	if n := len(pr.devices()); n != maxTargets {
		t.Errorf("%d devices; want %d", n, maxTargets)
	}
	res, err := pr.handle(t.Context(), sdk.Command{Name: "status"})
	if err != nil {
		t.Fatal(err)
	}
	if d := res.Data.(map[string]any); d["not_shown"] != 3 || d["targets"] != maxTargets {
		t.Errorf("status = %+v; want 3 not shown", d)
	}
}

func chartMatrix() string {
	return `[
	 {"metric":{"hearth_chart":"memory","instance":"nas.lan:9100","job":"node"},"values":[[1699999940,"40"],[1700000000,"41.5"]]},
	 {"metric":{"hearth_chart":"cpu"},"values":[[1699999940,"12.5"],[1699999970,"NaN"],[1700000000,"25"]]},
	 {"metric":{"hearth_chart":"disk","instance":"nas.lan:9100","mountpoint":"/","device":"/dev/sdb1"},"values":[[1700000000,"90"]]},
	 {"metric":{"hearth_chart":"disk","instance":"nas.lan:9100","mountpoint":"/","device":"/dev/sda1"},"values":[[1700000000,"70"]]}
	]`
}

func TestMetricsQueryRange(t *testing.T) {
	f := &fakeProm{targets: labTargets, matrix: chartMatrix()}
	pr := configured(t, f, nil, nil)
	before := len(f.got())
	to := time.Unix(1_700_000_000, 0).UTC()
	ans, err := pr.metricsQuery(t.Context(), sdk.MetricsQuery{
		Instance: "lab", Device: "nas.lan-9100",
		From: to.Add(-time.Hour).Format(time.RFC3339Nano), To: to.Format(time.RFC3339Nano), Step: "30s",
	})
	if err != nil {
		t.Fatal(err)
	}
	qs := f.got()[before:]
	if len(qs) != 1 || !strings.HasPrefix(qs[0], "/prom/api/v1/query_range ") {
		t.Fatalf("queries = %q; want one range query for every chart", qs)
	}
	for _, s := range []string{`instance="nas.lan:9100"`, `[120s]`, `"hearth_chart", "cpu"`, `"hearth_chart", "memory"`, `"hearth_chart", "disk"`, ` or `} {
		if !strings.Contains(qs[0], s) {
			t.Errorf("query %q lacks %q", qs[0], s)
		}
	}
	b, _ := json.Marshal(ans)
	want := `{"series":[` +
		`{"metric":"cpu","name":"CPU","unit":"percent","points":[[1699999940000,12.5],[1700000000000,25]]},` +
		`{"metric":"memory","name":"Memory","unit":"percent","points":[[1699999940000,40],[1700000000000,41.5]]},` +
		`{"metric":"disk","name":"Disk /","unit":"percent","points":[[1700000000000,70]]}],` +
		`"target":"nas.lan:9100"}`
	if string(b) != want {
		t.Errorf("answer\n %s\nwant\n %s", b, want)
	}
}

func TestMetricsQueryNow(t *testing.T) {
	f := &fakeProm{targets: labTargets, vector: `[{"metric":{"hearth_chart":"memory"},"value":[1700000000,"55"]}]`}
	pr := configured(t, f, nil, nil)
	before := len(f.got())
	ans, err := pr.metricsQuery(t.Context(), sdk.MetricsQuery{Instance: "lab", Device: "192.168.2.131-9100", Metric: "memory"})
	if err != nil {
		t.Fatal(err)
	}
	qs := f.got()[before:]
	if len(qs) != 1 || !strings.HasPrefix(qs[0], "/prom/api/v1/query ") || strings.Contains(qs[0], "cpu") {
		t.Fatalf("queries = %q; want one instant query of memory alone", qs)
	}
	series := ans.(map[string]any)["series"].([]chartSeries)
	if len(series) != 1 || series[0].Metric != "memory" || len(series[0].Points) != 1 || series[0].Points[0][1] != 55 {
		t.Errorf("series = %+v", series)
	}
}

func TestMetricsQueryRefused(t *testing.T) {
	f := &fakeProm{targets: labTargets}
	pr := configured(t, f, nil, nil)
	before := len(f.got())
	now := time.Now().UTC()
	for _, tt := range []struct {
		name string
		q    sdk.MetricsQuery
		want string
	}{
		{"unknown device", sdk.MetricsQuery{Device: `x"} or up{a="`}, "no target"},
		{"other instance", sdk.MetricsQuery{Instance: "other", Device: "nas.lan-9100"}, "no target"},
		{"unknown metric", sdk.MetricsQuery{Device: "nas.lan-9100", Metric: "fans"}, "unknown metric"},
		{"bad step", sdk.MetricsQuery{Device: "nas.lan-9100", From: now.Add(-time.Hour).Format(time.RFC3339), To: now.Format(time.RFC3339), Step: "1ms"}, "bad step"},
		{"from after to", sdk.MetricsQuery{Device: "nas.lan-9100", From: now.Format(time.RFC3339), To: now.Add(-time.Hour).Format(time.RFC3339), Step: "30s"}, "before to"},
		{"too many points", sdk.MetricsQuery{Device: "nas.lan-9100", From: now.Add(-1000 * time.Hour).Format(time.RFC3339), To: now.Format(time.RFC3339), Step: "1s"}, "11,000"},
	} {
		if _, err := pr.metricsQuery(t.Context(), tt.q); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v; want %q", tt.name, err, tt.want)
		}
	}
	if qs := f.got()[before:]; len(qs) != 0 {
		t.Errorf("queries %q; want none: what the hub sends never goes into PromQL unchecked", qs)
	}
}

func TestPromQL(t *testing.T) {
	f := &fakeProm{targets: labTargets, vector: `[{"metric":{"job":"pihole"},"value":[1700000000,"0"]},{"metric":{"job":"node"},"value":[1700000000,"NaN"]}]`}
	pr := configured(t, f, nil, nil)
	ans, err := pr.metricsQuery(t.Context(), sdk.MetricsQuery{Query: `up{job=~".+"}`})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(ans)
	if string(b) != `{"series":[{"labels":{"job":"pihole"},"points":[[1700000000000,0]]},{"labels":{"job":"node"},"points":[]}]}` {
		t.Errorf("answer %s", b)
	}
	if _, err := pr.metricsQuery(t.Context(), sdk.MetricsQuery{Query: "bad("}); err == nil || !strings.Contains(err.Error(), "bad_data: invalid parameter") {
		t.Errorf("bad query: %v", err)
	}
	big := `[` + strings.Repeat(`{"metric":{"x":"`+strings.Repeat("y", 200)+`"},"value":[1,"1"]},`, 2000) + `{"metric":{},"value":[1,"1"]}]`
	f.mu.Lock()
	f.vector = big
	f.mu.Unlock()
	if _, err := pr.metricsQuery(t.Context(), sdk.MetricsQuery{Query: "up"}); err == nil || !strings.Contains(err.Error(), "narrow it") {
		t.Errorf("a huge answer: %v", err)
	}
}

func TestErrors(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	downURL := down.URL
	down.Close()
	html := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>login</html>") }))
	for _, tt := range []struct{ name, url, want string }{
		{"unreachable", downURL, "cannot reach 127.0.0.1"},
		{"not prometheus", html, "not a Prometheus API response"},
	} {
		c, err := newClient(tt.url, "", "", "", sdk.HTTP, noPace())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.query(t.Context(), "up", time.Now()); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v; want %q", tt.name, err, tt.want)
		}
	}
	f := &fakeProm{auth: "Bearer right"}
	c, _ := newClient(serve(t, f), "", "", "wrong-token-123", sdk.HTTP, noPace())
	_, err := c.query(t.Context(), "up", time.Now())
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") || strings.Contains(err.Error(), "wrong-token-123") {
		t.Errorf("wrong token: %v", err)
	}
}

func TestAuth(t *testing.T) {
	for _, tt := range []struct {
		name     string
		settings map[string]string
		secrets  map[string]string
		want     string
	}{
		{"basic", map[string]string{"username": "hearth"}, map[string]string{"password": "s3cret"}, "Basic aGVhcnRoOnMzY3JldA=="},
		{"bearer", nil, map[string]string{"token": "tok-1"}, "Bearer tok-1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeProm{targets: labTargets, auth: tt.want}
			pr := configured(t, f, tt.settings, tt.secrets)
			if n := len(pr.devices()); n != 4 {
				t.Errorf("%d devices; want 4 with %s auth", n, tt.name)
			}
		})
	}
}

// A Prometheus that cannot be read keeps the targets of its last read,
// says why, and is not asked again for a while: queued reads fail at once.
func TestUnavailable(t *testing.T) {
	f := &fakeProm{targets: labTargets}
	pr := configured(t, f, nil, nil)
	f.mu.Lock()
	f.fail = true
	f.mu.Unlock()
	devs, err := pr.discover(t.Context())
	if err != nil || len(devs) != 4 {
		t.Fatalf("discover = %d devices, %v; want the last read's 4", len(devs), err)
	}
	res, _ := pr.handle(t.Context(), sdk.Command{Name: "status"})
	if d := res.Data.(map[string]any); d["state"] != stateUnavailable || !strings.Contains(d["error"].(string), "tsdb not ready") {
		t.Errorf("status = %+v", d)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	url := srv.URL
	srv.Close()
	c, _ := newClient(url, "", "", "", sdk.HTTP, noPace())
	clock := time.Now()
	c.now = func() time.Time { return clock }
	_, err1 := c.query(t.Context(), "up", clock)
	start := time.Now()
	_, err2 := c.query(t.Context(), "up", clock)
	if err1 == nil || !errors.Is(err2, err1) && err2.Error() != err1.Error() || time.Since(start) > 50*time.Millisecond {
		t.Errorf("second read = %v after %v; want the first's error at once", err2, time.Since(start))
	}
	clock = clock.Add(downFor)
	if _, err := c.query(t.Context(), "up", clock); err == nil || !strings.Contains(err.Error(), "cannot reach") {
		t.Errorf("read after %v: %v; want it asked again", downFor, err)
	}
}

// Calls are spaced gap apart from the end of one to the start of the next,
// across goroutines.
func TestPacer(t *testing.T) {
	p := &pacer{gap: 30 * time.Millisecond}
	var mu sync.Mutex
	var starts, ends []time.Time
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_ = p.do(t.Context(), func() error {
				mu.Lock()
				starts = append(starts, time.Now())
				mu.Unlock()
				time.Sleep(5 * time.Millisecond)
				mu.Lock()
				ends = append(ends, time.Now())
				mu.Unlock()
				return nil
			})
		})
	}
	wg.Wait()
	for i := 1; i < len(starts); i++ {
		if d := starts[i].Sub(ends[i-1]); d < 29*time.Millisecond {
			t.Errorf("call %d started %v after the one before ended", i, d)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.do(ctx, func() error { t.Error("ran with a cancelled context"); return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestCommands(t *testing.T) {
	f := &fakeProm{targets: labTargets, vector: `[{"metric":{"hearth_chart":"cpu"},"value":[1700000000,"7"]}]`}
	pr := configured(t, f, nil, nil)
	res, err := pr.handle(t.Context(), sdk.Command{Name: "targets"})
	if err != nil || len(res.Data.(map[string]any)["rows"].([]map[string]any)) != 4 {
		t.Errorf("targets = %+v, %v", res, err)
	}
	res, err = pr.handle(t.Context(), sdk.Command{Name: "target", Device: "nas.lan-9100"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	if !strings.Contains(string(b), `"label":"CPU","value":7`) || !strings.Contains(string(b), `"label":"Memory","value":null`) {
		t.Errorf("target = %s", b)
	}
	if _, err := pr.handle(t.Context(), sdk.Command{Name: "target", Device: "nope"}); err == nil {
		t.Error("target of no device: no error")
	}
	if _, err := pr.handle(t.Context(), sdk.Command{Name: "drop"}); err == nil {
		t.Error("an unknown command ran")
	}
}

// Prometheus servers that never answer cannot make a discover outlast its
// budget: reads start only in its first startBy, so a discover ends within
// startBy and one stalled read. Those that failed go last, so the one that
// answers is read once each stalled one has been tried, and every discover
// after; a stalled one is then not asked again while it is down.
func TestDiscoverBudget(t *testing.T) {
	const stallFor = 300 * time.Millisecond
	lab := serve(t, &fakeProm{targets: labTargets}) + "/prom/"
	var stalled atomic.Int32
	pr := newPlugin(func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if strings.Contains(req.URL, "stalled") {
			stalled.Add(1)
			time.Sleep(stallFor) // the hub's http timeout, shortened
			return sdk.HTTPResponse{}, errors.New("timeout")
		}
		return sdk.HTTP(ctx, req)
	})
	pr.pace, pr.startBy = noPace(), 100*time.Millisecond
	for _, id := range []string{"a1", "a2", "a3", "a4", "lab"} {
		u := "http://stalled-" + id + ":9090"
		if id == "lab" {
			u = lab
		}
		b, _ := json.Marshal(map[string]string{"url": u})
		if err := pr.configure(t.Context(), sdk.Instance{ID: id, Settings: b}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 6; i++ {
		start := time.Now()
		devs, err := pr.discover(t.Context())
		if took := time.Since(start); err != nil || took > pr.startBy+stallFor+200*time.Millisecond {
			t.Fatalf("discover %d took %v: %v; want under its budget", i, took, err)
		}
		// Discovers 1 to 4 each try one stalled server; the 5th reads the lab.
		if got, want := len(devs), map[bool]int{true: 4, false: 0}[i >= 5]; got != want {
			t.Errorf("discover %d: %d devices; want %d", i, got, want)
		}
	}
	if n := stalled.Load(); n != 4 {
		t.Errorf("%d stalled reads; want each stalled server tried once", n)
	}
	for _, id := range []string{"a1", "a4"} {
		res, _ := pr.handle(t.Context(), sdk.Command{Name: "status", Instance: id})
		if d := res.Data.(map[string]any); d["state"] != stateUnavailable {
			t.Errorf("status of stalled %s = %+v", id, d)
		}
	}
}
