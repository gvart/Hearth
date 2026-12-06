// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package plugins

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/plugins/kubernetes/kubemock"
)

// Idle WASM plugins cost next to no CPU (#516): a plugin of protocol 2
// holding seven connections that carry nothing, in wazero's interpreter,
// the engine of linux/armv7 hubs, and the Kubernetes plugin holding its
// seven watches over HTTP/1.1 (seven connections), compiled: interpreted
// under -race, its start and first list take minutes. Both are pinged
// every second. Idle, the plugins take about 1 ms of CPU in 5 s; a busy
// loop in the SDK or the runtime takes seconds.
func TestWasmIdleCPU(t *testing.T) {
	if testing.Short() {
		t.Skip("measures 5 s of idle CPU")
	}
	const token = "idle-token"
	// A server that takes the guest's AUTH line, then holds the
	// connection open and sends nothing.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var conns sync.WaitGroup
	held := make(chan net.Conn, 16)
	t.Cleanup(func() {
		_ = ln.Close()
		conns.Wait()
		close(held)
		for c := range held {
			_ = c.Close()
		}
	})
	conns.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = bufio.NewReader(c).ReadString('\n')
			held <- c
		}
	})
	stream := v2Manifest(t, ln.Addr().String())
	base := stream.Instances[0]
	stream.Instances = nil
	for i := range 7 {
		in := base
		in.ID = fmt.Sprintf("i%d", i)
		stream.Instances = append(stream.Instances, in)
	}

	api, err := kubemock.New(kubemock.Options{Token: token, HTTP1Only: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	api.Populate(100, 5)
	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "kubernetes", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/kubernetes"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	if err := precompile(t.Context(), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	kube := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	settings, _ := json.Marshal(map[string]any{"server": api.URL(), "ca": kubemock.Base64(api.PKI.CAPEM)})
	kube.Instances = []RunInstance{{ID: "lab", Settings: settings, Hosts: []string{api.HostPort()}, Secrets: []string{"token"}, SecretsDigest: "1"}}

	start := func(interpreter bool, man Manifest) *Manager {
		o := v2Options()
		if interpreter {
			o.interpreter = true
			// The interpreter's own cache: the shared one holds compiled
			// modules.
			o.wasmCache = &wasmCache{}
		}
		o.StartTimeout = 2 * time.Minute
		o.CommandTimeout = time.Minute
		// Pinged more often than the hub's 30 s, so that the window holds
		// pings; answered within the hub's 10 s.
		o.PingEvery, o.ReplyTimeout = time.Second, 10*time.Second
		m, err := New(Config{
			Policy: policy.NewWithConfig(&memAudit{}, nil, policy.Config{}), Options: o,
			Log: slog.New(slog.DiscardHandler),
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
		return m
	}
	ms := map[string]*Manager{"stream": start(true, stream), "kubernetes": start(false, kube)}
	waitWithin(t, 3*time.Minute, "seven idle connections", func() bool { return len(held) == 7 })
	waitWithin(t, 3*time.Minute, "the cluster watched", func() bool { return api.Watches(kubemock.Pods) == 1 && api.Watches(kubemock.Events) == 1 })
	// Settled: the first list's work and its device pushes are done.
	time.Sleep(2 * time.Second)

	// 17-40 ms without -race, up to 240 ms with it and a busy loop on
	// twice as many threads as cores (Linux and macOS). A guest timer of 1 ms took 670 ms in
	// the compiled Kubernetes plugin, 2.45 s in the interpreted one.
	const window, limit = 5 * time.Second, 500 * time.Millisecond
	cpu := cpuTime()
	time.Sleep(window)
	used := cpuTime() - cpu
	t.Logf("CPU over %s idle: %s", window, used)
	for name, m := range ms {
		if s := status(m, name); s.State != StateRunning || s.Restarts != 0 {
			t.Fatalf("%s: %+v", name, s)
		}
	}
	if used > limit {
		t.Fatalf("idle plugins took %s of CPU in %s, over %s: a busy loop", used, window, limit)
	}
}
