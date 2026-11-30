// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// fakePrometheusAPI is a Prometheus HTTP API, enough for the official
// plugin: node_uname_info answers two node-exporter targets, a chart query
// every chart's series, and any other query one series. It wants the
// bearer token, and records when each request came.
type fakePrometheusAPI struct {
	token string
	mu    sync.Mutex
	at    []time.Time
}

func (f *fakePrometheusAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.at = append(f.at, time.Now())
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_ = r.ParseForm()
	q := r.PostForm.Get("query")
	switch {
	case r.URL.Path == "/api/v1/query" && q == "node_uname_info":
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[
		 {"metric":{"__name__":"node_uname_info","instance":"192.168.2.131:9100","nodename":"raspberrypi","job":"node"},"value":[1700000000,"1"]},
		 {"metric":{"__name__":"node_uname_info","instance":"nas.lan:9100","nodename":"nas","job":"node"},"value":[1700000000,"1"]}]}}`)
	case r.URL.Path == "/api/v1/query_range" && strings.Contains(q, `instance="192.168.2.131:9100"`):
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[
		 {"metric":{"hearth_chart":"cpu"},"values":[[1700000000,"12.5"],[1700000030,"25"]]},
		 {"metric":{"hearth_chart":"memory","instance":"192.168.2.131:9100"},"values":[[1700000000,"40"]]},
		 {"metric":{"hearth_chart":"disk","instance":"192.168.2.131:9100","mountpoint":"/"},"values":[[1700000000,"70"]]}]}}`)
	case r.URL.Path == "/api/v1/query":
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"pihole"},"value":[1700000000,"0"]}]}}`)
	default:
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"status":"error","errorType":"bad_data","error":"unexpected"}`)
	}
}

// busiest is the most requests f got within any one second.
func (f *fakePrometheusAPI) busiest() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	most := 0
	for i := range f.at {
		n := 0
		for j := i; j < len(f.at) && f.at[j].Sub(f.at[i]) < time.Second; j++ {
			n++
		}
		most = max(most, n)
	}
	return most
}

// The official Prometheus plugin, built for WASM and run by the manager as
// the hub runs it: its targets as devices with link keys, the metrics.query
// answers, a burst of chart reads larger than the hub sends at once, and a
// Prometheus that never answers. It is never stopped for its host calls or
// as hung, and its token shows nowhere.
func TestOfficialPrometheusPlugin(t *testing.T) {
	// Mostly waits on timeouts: it waits alongside the others.
	t.Parallel()
	const token = "prom-token-0123"
	fake := &fakePrometheusAPI{token: token}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	// A Prometheus that has no targets, and accepts any other query and
	// never answers it, until the test ends.
	hang := make(chan struct{})
	stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("query") == "node_uname_info" {
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
			return
		}
		<-hang
	}))
	t.Cleanup(func() { close(hang); stall.Close() })
	su, _ := url.Parse(stall.URL)

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "prometheus", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range mv2.Commands {
		if c.Class != "read" {
			t.Errorf("command %s is %s: the plugin only reads", c.Name, c.Class)
		}
	}
	if err := os.Rename(buildWasm(t, "../../plugins/prometheus"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	lab, _ := json.Marshal(map[string]string{"url": srv.URL})
	stuck, _ := json.Marshal(map[string]string{"url": stall.URL})
	man.Instances = []RunInstance{
		{ID: "lab", Settings: lab, Hosts: []string{u.Host}, Secrets: []string{"token"}, SecretsDigest: "1"},
		{ID: "stuck", Settings: stuck, Hosts: []string{su.Host}, Secrets: []string{"token"}, SecretsDigest: "1"},
	}

	audit := &memAudit{}
	logs := &syncBuffer{}
	// The hub's own timings: a ping every 200 ms finds a module that hangs
	// at once; a request waits the hub's 30 s, a pong its 10 s.
	opts := v2Options()
	opts.PingEvery, opts.ReplyTimeout, opts.CommandTimeout = 200*time.Millisecond, 10*time.Second, 30*time.Second
	m, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: opts,
		Log: slog.New(slog.NewTextHandler(logs, nil)),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"token": token}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = m.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	if errs := m.Reconcile([]Manifest{man}); len(errs) > 0 {
		t.Fatal(errs)
	}
	waitFor(t, "the lab's targets", func() bool { return len(status(m, "prometheus").Devices) == 2 })
	for _, d := range status(m, "prometheus").Devices {
		switch d.ID {
		case "192.168.2.131-9100":
			if d.Instance != "lab" || d.Links["ip"] != "192.168.2.131" || d.Links["hostname"] != "raspberrypi" || d.Name != "raspberrypi" {
				t.Errorf("device %+v", d)
			}
		case "nas.lan-9100":
			if d.Links["hostname"] != "nas" {
				t.Errorf("device %+v", d)
			}
		default:
			t.Errorf("device %+v", d)
		}
	}

	to := time.Now().UTC()
	chartQuery := MetricsQuery{Device: "192.168.2.131-9100", From: to.Add(-time.Hour), To: to, Step: "30s"}
	raw, err := m.QueryMetrics(t.Context(), "prometheus", "lab", chartQuery)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"series":[{"metric":"cpu","name":"CPU","unit":"percent","points":[[1700000000000,12.5],[1700000030000,25]]},` +
		`{"metric":"memory","name":"Memory","unit":"percent","points":[[1700000000000,40]]},` +
		`{"metric":"disk","name":"Disk /","unit":"percent","points":[[1700000000000,70]]}],"target":"192.168.2.131:9100"}`; string(raw) != want {
		t.Errorf("metrics.query = %s\nwant %s", raw, want)
	}
	raw, err = m.QueryMetrics(t.Context(), "prometheus", "lab", MetricsQuery{Query: `up{job="pihole"}`, To: to})
	if err != nil || string(raw) != `{"series":[{"labels":{"job":"pihole"},"points":[[1700000000000,0]]}]}` {
		t.Errorf("a PromQL query = %s, %v", raw, err)
	}
	if _, err := m.QueryMetrics(t.Context(), "prometheus", "lab", MetricsQuery{Device: "nas", To: to}); err == nil || !strings.Contains(err.Error(), "no target") {
		t.Errorf("an unknown device = %v", err)
	}

	// A burst of chart reads, more than the hub sends a plugin at once:
	// those past its 32 are refused as busy, the rest answered, paced
	// under the hub's 10 host calls a second.
	var wg sync.WaitGroup
	var mu sync.Mutex
	answered, busy := 0, 0
	for range 40 {
		wg.Go(func() {
			_, err := m.QueryMetrics(t.Context(), "prometheus", "lab", chartQuery)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				answered++
			case errors.Is(err, ErrBusy):
				busy++
			default:
				t.Errorf("a chart read of the burst: %v", err)
			}
		})
	}
	wg.Wait()
	if answered < maxInFlight-1 || answered+busy != 40 {
		t.Errorf("burst: %d answered, %d busy", answered, busy)
	}
	if n := fake.busiest(); n > maxHostRate {
		t.Errorf("%d requests in one second; the hub allows %d host calls", n, maxHostRate)
	}

	// A Prometheus that never answers holds the module for the hub's http
	// timeout; reads queued meanwhile, of it or of the lab, wait, and the
	// stuck one's later reads fail at once. Pings are skipped while a
	// request is out, so the plugin is not restarted as hung.
	start := time.Now()
	errs := make(chan error, 4)
	for range 3 {
		go func() {
			_, err := m.QueryMetrics(t.Context(), "prometheus", "stuck", MetricsQuery{Query: "up", To: to})
			errs <- err
		}()
	}
	time.Sleep(100 * time.Millisecond)
	labDone := make(chan error, 1)
	go func() {
		_, err := m.QueryMetrics(t.Context(), "prometheus", "lab", chartQuery)
		labDone <- err
	}()
	for range 3 {
		if err := <-errs; err == nil || !strings.Contains(err.Error(), "cannot reach "+su.Host) {
			t.Errorf("a read of the stuck one = %v", err)
		}
	}
	if err := <-labDone; err != nil {
		t.Errorf("a lab read queued behind the stuck one = %v", err)
	}
	if d := time.Since(start); d > 25*time.Second {
		t.Errorf("the reads took %v; want about the hub's 10 s http timeout once", d)
	}
	early := time.Now()
	if _, err := m.QueryMetrics(t.Context(), "prometheus", "stuck", MetricsQuery{Query: "up", To: to}); err == nil || time.Since(early) > 2*time.Second {
		t.Errorf("a read of the stuck one again = %v after %v; want its error at once", err, time.Since(early))
	}
	if s := status(m, "prometheus"); s.State != StateRunning || s.Restarts != 0 {
		t.Errorf("state %s, %d restarts (%s): the plugin was stopped", s.State, s.Restarts, s.Error)
	}

	res, err := m.Command(t.Context(), policy.ActorWeb, "x", "prometheus", CommandRequest{Command: "status", Instance: "lab"})
	if err != nil || res.Output != "2 node-exporter targets" {
		t.Errorf("status = %+v, %v", res, err)
	}
	// The token shows nowhere.
	api, _ := json.Marshal(m.Plugins())
	shown := []string{string(api), logs.String()}
	audit.mu.Lock()
	for _, e := range audit.entries {
		shown = append(shown, string(e.Detail), e.Target, e.Result)
	}
	audit.mu.Unlock()
	for _, s := range shown {
		if strings.Contains(s, token) {
			t.Errorf("%.300q shows the token", s)
		}
	}
}

// Four Prometheus servers that never answer, sorted before the one that
// does, with the hub's timings and a discover every 2 s: each discover
// ends well within the hub's 30 s wait (the plugin is never restarted for
// a discover that did not answer), the stalled ones are tried one a
// discover and marked unavailable, and the lab's targets show once they
// have been.
func TestOfficialPrometheusStalledDiscover(t *testing.T) {
	// Mostly waits on timeouts: it waits alongside the others.
	t.Parallel()
	const token = "prom-token-0123"
	srv := httptest.NewServer(&fakePrometheusAPI{token: token})
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	hang := make(chan struct{})
	stall := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	t.Cleanup(func() { close(hang); stall.Close() })
	su, _ := url.Parse(stall.URL)

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "prometheus", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/prometheus"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	stuck, _ := json.Marshal(map[string]string{"url": stall.URL})
	for _, id := range []string{"a1", "a2", "a3", "a4"} {
		man.Instances = append(man.Instances, RunInstance{ID: id, Settings: stuck, Hosts: []string{su.Host}})
	}
	lab, _ := json.Marshal(map[string]string{"url": srv.URL})
	man.Instances = append(man.Instances, RunInstance{ID: "lab", Settings: lab, Hosts: []string{u.Host}, Secrets: []string{"token"}, SecretsDigest: "1"})

	opts := v2Options()
	opts.PingEvery, opts.ReplyTimeout, opts.CommandTimeout = 200*time.Millisecond, 10*time.Second, 30*time.Second
	opts.DiscoverEvery = 2 * time.Second
	m, err := New(Config{
		Policy: policy.NewWithConfig(&memAudit{}, nil, policy.Config{}), Options: opts,
		Log: slog.New(slog.NewTextHandler(&syncBuffer{}, nil)),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"token": token}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = m.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	if errs := m.Reconcile([]Manifest{man}); len(errs) > 0 {
		t.Fatal(errs)
	}

	// One stalled server a discover (about 10 s each), then the lab.
	deadline := time.Now().Add(100 * time.Second)
	for len(status(m, "prometheus").Devices) != 2 {
		if s := status(m, "prometheus"); s.Restarts != 0 {
			t.Fatalf("restarted %d times (%s): a discover outlasted the hub's wait", s.Restarts, s.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("no lab targets after 100 s: %+v", status(m, "prometheus"))
		}
		time.Sleep(100 * time.Millisecond)
	}
	// A discover more, with the lab first and a stalled one tried again.
	time.Sleep(15 * time.Second)
	if s := status(m, "prometheus"); s.State != StateRunning || s.Restarts != 0 || len(s.Devices) != 2 {
		t.Errorf("state %s, %d restarts (%s), %d devices", s.State, s.Restarts, s.Error, len(s.Devices))
	}
	for _, id := range []string{"a1", "a4"} {
		res, err := m.Command(t.Context(), policy.ActorWeb, "x", "prometheus", CommandRequest{Command: "status", Instance: id})
		if err != nil || !strings.Contains(res.Output, "unavailable") && !strings.Contains(string(res.Data), "unavailable") {
			t.Errorf("status of stalled %s = %+v, %v", id, res, err)
		}
	}
}
