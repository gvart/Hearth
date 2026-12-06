// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package plugins

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/plugins/kubernetes/kubemock"
)

// TestKubernetesBench measures the official Kubernetes plugin as the hub
// runs it (plugin-ecosystem.md, "Long-lived connections in WASM"): the
// module's size and compile time, the initial list of a cluster of
// HEARTH_KUBE_BENCH_PODS pods (1,000; about 3.9 KB of JSON each, with
// namespaces, workloads and events), a steady watch of
// HEARTH_KUBE_BENCH_RATE pod events a second (200) for 10 s, the ping round
// trip during both, and the module's memory. It runs only with
// HEARTH_KUBE_BENCH=1, without -race:
//
//	HEARTH_KUBE_BENCH=1 go test ./internal/plugins -run TestKubernetesBench -v -timeout 10m
//
// HEARTH_KUBE_BENCH_PROTO=http1 serves HTTP/1.1 only;
// HEARTH_KUBE_BENCH_INTERP=1 runs wazero's interpreter (linux/armv7);
// HEARTH_KUBE_BENCH_NOSTOP=1 runs without stop on cancel, for comparison:
// the hub runs every module with it; HEARTH_KUBE_BENCH_MEMORY sets the
// manifest's memory (MiB).
func TestKubernetesBench(t *testing.T) {
	if os.Getenv("HEARTH_KUBE_BENCH") == "" {
		t.Skip("set HEARTH_KUBE_BENCH=1 to measure the Kubernetes plugin")
	}
	envInt := func(k string, def int) int {
		if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
			return n
		}
		return def
	}
	pods, rate := envInt("HEARTH_KUBE_BENCH_PODS", 1000), envInt("HEARTH_KUBE_BENCH_RATE", 200)
	churnFor := time.Duration(envInt("HEARTH_KUBE_BENCH_SECONDS", 10)) * time.Second
	interp, nostop, http1 := os.Getenv("HEARTH_KUBE_BENCH_INTERP") != "", os.Getenv("HEARTH_KUBE_BENCH_NOSTOP") != "", os.Getenv("HEARTH_KUBE_BENCH_PROTO") == "http1"

	// The module, built as the release builds it.
	dir := tempDir(t)
	module := filepath.Join(dir, "kubernetes.wasm")
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", module, "../../plugins/kubernetes")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	b, err := os.ReadFile(module)
	if err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
	_, _ = zw.Write(b)
	_ = zw.Close()
	t.Logf("module: %.2f MB, %.2f MB gzipped", float64(len(b))/1e6, float64(gz.Len())/1e6)

	// Compile time, in a fresh runtime as a hub's first start has.
	rcfg := wazero.NewRuntimeConfig()
	if interp {
		rcfg = wazero.NewRuntimeConfigInterpreter()
	}
	runtime.GC()
	debug.FreeOSMemory()
	rss0 := rssMiB()
	rt := wazero.NewRuntimeWithConfig(t.Context(), rcfg.WithCloseOnContextDone(!nostop))
	start := time.Now()
	compiled, err := rt.CompileModule(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("compile: %s", time.Since(start).Round(time.Millisecond))
	rss1 := rssMiB()
	runtime.GC()
	debug.FreeOSMemory()
	t.Logf("host RSS: %.0f MiB before the compile, %.0f MiB after it, %.0f MiB after a GC with the module held (%s)", rss0, rss1, rssMiB(), runtime.GOOS)
	_ = compiled.Close(t.Context())
	_ = rt.Close(t.Context())

	api, err := kubemock.New(kubemock.Options{Token: "bench-token", HTTP1Only: http1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	api.Populate(pods, 20)

	if os.Getenv("HEARTH_KUBE_BENCH_BASELINE") != "" {
		nativeBaseline(t, api, pods, rate, churnFor)
	}

	mb, err := os.ReadFile(filepath.Join("..", "..", "plugins", "kubernetes", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(mb)
	if err != nil {
		t.Fatal(err)
	}
	if mem := envInt("HEARTH_KUBE_BENCH_MEMORY", 0); mem > 0 {
		mv2.Memory = mem
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	settings, _ := json.Marshal(map[string]any{"server": api.URL(), "ca": kubemock.Base64(api.PKI.CAPEM)})
	man.Instances = []RunInstance{{ID: "lab", Settings: settings, Hosts: []string{api.HostPort()}, Secrets: []string{"token"}, SecretsDigest: "1"}}
	// The hub's defaults, but a fresh compilation cache (the hub's is in
	// memory) and the runtime asked for.
	o := Options{wasmCache: &wasmCache{}, interpreter: interp, noStopOnCancel: nostop, StartTimeout: 2 * time.Minute}
	m, err := New(Config{
		Policy: policy.NewWithConfig(&memAudit{}, nil, policy.Config{}), Options: o,
		Log: slog.New(slog.DiscardHandler),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"token": "bench-token"}, nil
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
	t0 := time.Now()
	if errs := m.Reconcile([]Manifest{man}); len(errs) > 0 {
		t.Fatal(errs)
	}
	kstatus := func() map[string]any {
		res, err := m.Command(t.Context(), policy.ActorWeb, "bench", "kubernetes", CommandRequest{Command: "status", Instance: "lab"})
		if err != nil {
			return nil
		}
		var d map[string]any
		_ = json.Unmarshal(res.Data, &d)
		return d
	}
	waitWithin(t, 2*time.Minute, "the module running", func() bool { return kstatus() != nil })
	t.Logf("start (compile, instantiate, configure): %s", time.Since(t0).Round(time.Millisecond))

	// Pings every 20 ms, as the spike did, from now on.
	var (
		pingMu sync.Mutex
		pingD  []time.Duration
		phase  string
		byPh   = map[string][]time.Duration{}
	)
	pctx, pcancel := context.WithCancel(ctx)
	var pwg sync.WaitGroup
	pwg.Go(func() {
		tk := time.NewTicker(20 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-pctx.Done():
				return
			case <-tk.C:
			}
			m.mu.Lock()
			var pr *proc
			for _, p := range m.plugins {
				if p.m.Name == "kubernetes" {
					p.mu.Lock()
					pr = p.proc
					p.mu.Unlock()
				}
			}
			m.mu.Unlock()
			if pr == nil {
				continue
			}
			s := time.Now()
			if _, err := pr.request(pctx, message{Type: typePing}, typePong, 10*time.Second); err != nil {
				continue
			}
			d := time.Since(s)
			pingMu.Lock()
			pingD = append(pingD, d)
			byPh[phase] = append(byPh[phase], d)
			pingMu.Unlock()
		}
	})
	setPhase := func(p string) { pingMu.Lock(); phase = p; pingMu.Unlock() }
	setPhase("list")
	cpu0 := cpuTime()
	listStart := time.Now()
	var st map[string]any
	// Sampled every 50 ms, as the watch below is: asked back to back, an
	// interpreted module spends its time on status, not on the list, which
	// then took minutes (#516).
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		st = kstatus()
		if st != nil && st["state"] == "connected" && int(num(st["pods"])) == pods {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the cluster listed")
		}
	}
	t.Logf("initial list of %d pods (%s): %v ms in the module (synced_in_ms), %s seen from the hub; CPU %s",
		pods, st["protocol"], st["synced_in_ms"], time.Since(listStart).Round(time.Millisecond), (cpuTime() - cpu0).Round(time.Millisecond))
	t.Logf("module memory after the list: %.1f MiB (Go runtime Sys)", num(st["module_memory_mib"]))

	// The steady watch: rate pod events a second.
	setPhase("watch")
	n := rate * int(churnFor/time.Second)
	cpu1 := cpuTime()
	var sent map[string]time.Time
	var cwg sync.WaitGroup
	cwg.Go(func() { sent = api.Churn(ctx, pods, rate, n) })
	type seen struct {
		rv string
		at time.Time
	}
	var seens []seen
	churnEnd := time.Now().Add(churnFor + time.Second)
	for time.Now().Before(churnEnd) {
		if d := kstatus(); d != nil {
			rvs, _ := d["resource_versions"].(map[string]any)
			rv, _ := rvs[kubemock.Pods].(string)
			seens = append(seens, seen{rv, time.Now()})
		}
		time.Sleep(50 * time.Millisecond)
	}
	cwg.Wait()
	lastRV := ""
	var lastAt time.Time
	for rv, at := range sent {
		if at.After(lastAt) {
			lastRV, lastAt = rv, at
		}
	}
	// Caught up: the first sample whose cache holds the last event.
	var caughtUp time.Time
	for _, x := range seens {
		if x.rv == lastRV {
			caughtUp = x.at
			break
		}
	}
	if caughtUp.IsZero() {
		waitWithin(t, time.Minute, "the watch caught up", func() bool {
			d := kstatus()
			rvs, _ := d["resource_versions"].(map[string]any)
			rv, _ := rvs[kubemock.Pods].(string)
			caughtUp = time.Now()
			return rv == lastRV
		})
	}
	st = kstatus()
	// The lag while events flow: samples after the last event was sent
	// only grow, with nothing new to apply.
	var lat []time.Duration
	for _, x := range seens {
		if at, ok := sent[x.rv]; ok && !x.at.After(lastAt) {
			lat = append(lat, x.at.Sub(at))
		}
	}
	t.Logf("watch: %d events at %d/s; last event applied %s after it was sent; CPU %s over the run",
		n, rate, caughtUp.Sub(lastAt).Round(time.Millisecond), (cpuTime() - cpu1).Round(time.Millisecond))
	t.Logf("watch lag sampled every 50 ms (time since the newest event the cache holds was sent): %s", pct(lat))
	t.Logf("module memory after the watch: %.1f MiB (Go runtime Sys); relists %v", num(st["module_memory_mib"]), st["relists"])
	pcancel()
	pwg.Wait()
	t.Logf("ping during the list: %s", pct(byPh["list"]))
	t.Logf("ping during the watch: %s", pct(byPh["watch"]))
	t.Logf("restarts: %d (state %s)", status(m, "kubernetes").Restarts, status(m, "kubernetes").State)
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}

// pct is the p50, p99 and max of ds.
func pct(ds []time.Duration) string {
	if len(ds) == 0 {
		return "none"
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	at := func(q float64) time.Duration { return s[min(len(s)-1, int(q*float64(len(s))))] }
	return fmt.Sprintf("n=%d p50 %s p99 %s max %s", len(s), at(0.5).Round(100*time.Microsecond), at(0.99).Round(100*time.Microsecond), s[len(s)-1].Round(100*time.Microsecond))
}

// cpuTime is the process's user and system CPU time so far: the hub's,
// the module's and the fake API server's.
func cpuTime() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// nativeBaseline is the CPU of the same watch read by a native Go client,
// as the built-in integration read it: the fake API server's share of the
// run, and what the module's adds to it.
func nativeBaseline(t *testing.T, api *kubemock.Server, pods, rate int, churnFor time.Duration) {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(api.PKI.CAPEM)
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true}}
	defer hc.CloseIdleConnections()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, api.URL()+kubemock.Pods+"?watch=1&resourceVersion=999999999", nil)
	req.Header.Set("Authorization", "Bearer bench-token")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	n := rate * int(churnFor/time.Second)
	got := make(chan int, 1)
	go func() {
		dec := json.NewDecoder(resp.Body)
		i := 0
		for ; i < n; i++ {
			var ev struct {
				Type   string `json:"type"`
				Object struct {
					Metadata struct {
						Name            string `json:"name"`
						ResourceVersion string `json:"resourceVersion"`
					} `json:"metadata"`
					Status struct {
						Phase             string `json:"phase"`
						ContainerStatuses []struct {
							RestartCount int `json:"restartCount"`
						} `json:"containerStatuses"`
					} `json:"status"`
				} `json:"object"`
			}
			if dec.Decode(&ev) != nil {
				break
			}
		}
		got <- i
	}()
	cpu := cpuTime()
	api.Churn(ctx, pods, rate, n)
	read := <-got
	t.Logf("baseline: the fake API server and a native client reading the same %d events (%d read): CPU %s", n, read, (cpuTime() - cpu).Round(time.Millisecond))
}

// rssMiB is the process's resident memory now: VmRSS on Linux, else its
// peak so far.
func rssMiB() float64 {
	if b, err := os.ReadFile("/proc/self/status"); err == nil {
		for line := range strings.Lines(string(b)) {
			if f := strings.Fields(line); len(f) >= 2 && f[0] == "VmRSS:" {
				kb, _ := strconv.ParseFloat(f[1], 64)
				return kb / 1024
			}
		}
	}
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return float64(ru.Maxrss) / (1 << 20) // bytes on darwin
}
