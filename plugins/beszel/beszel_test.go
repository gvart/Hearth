// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
	"github.com/gvart/hearth/plugins/beszel/beszelmock"
)

// sink is what the plugin reported: its devices and samples, and its log.
type sink struct {
	mu      sync.Mutex
	devices [][]sdk.Device
	samples [][]sdk.Sample
	log     []string
}

func (s *sink) last() ([]sdk.Device, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.devices) == 0 {
		return nil, 0
	}
	return s.devices[len(s.devices)-1], len(s.devices)
}

func newTestBeszel(t *testing.T) (*beszel, *sink) {
	t.Helper()
	b, s := newBeszel(), &sink{}
	b.every, b.pace.gap = time.Hour, time.Millisecond
	b.report = func(d []sdk.Device) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.devices = append(s.devices, d)
		return nil
	}
	b.metrics = func(_ context.Context, _ string, x []sdk.Sample) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.samples = append(s.samples, x)
		return nil
	}
	b.logf = func(format string, args ...any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.log = append(s.log, fmt.Sprintf(format, args...))
	}
	t.Cleanup(b.stopAll)
	return b, s
}

func configure(t *testing.T, b *beszel, url, password string) error {
	t.Helper()
	return configureAs(t, b, "lab", url, password)
}

func configureAs(t *testing.T, b *beszel, id, url, password string) error {
	t.Helper()
	set, _ := json.Marshal(map[string]string{"url": url, "email": beszelmock.Email})
	return b.configure(t.Context(), sdk.Instance{ID: id, Settings: set, Secrets: map[string]string{"password": password}})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func status(t *testing.T, b *beszel) map[string]any {
	t.Helper()
	res, err := b.handle(t.Context(), sdk.Command{Name: "status"})
	if err != nil {
		t.Fatal(err)
	}
	return res.Data.(map[string]any)
}

// A read reports each system as a device with its status and use, linked
// by its address or name, and pushes the use of the systems that are up as
// the hub's cpu, memory and disk metrics.
func TestRead(t *testing.T) {
	m := beszelmock.New(beszelmock.Email, beszelmock.Password)
	b, s := newTestBeszel(t)
	if _, err := b.handle(t.Context(), sdk.Command{Name: "status"}); err == nil {
		t.Error("status answered before any instance was set up")
	}
	if err := configure(t, b, serve(t, m), beszelmock.Password); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a read", func() bool { _, n := s.last(); return n == 1 })
	devs, _ := s.last()
	if len(devs) != 3 {
		t.Fatalf("devices = %+v", devs)
	}
	pi := devs[0]
	if pi.ID != "a1b2c3d4e5f6g7h" || pi.Name != "pi5" || pi.Instance != "lab" || !reflect.DeepEqual(pi.Links, map[string]string{"ip": "192.168.20.171", "hostname": "pi5"}) {
		t.Errorf("pi5 = %+v", pi)
	}
	ents := map[string]any{}
	for _, e := range pi.Entities {
		ents[e.ID] = e.State
	}
	want := map[string]any{"status": "up", "cpu": 7.5, "memory": 41.2, "disk": 63.0, "uptime": uint64(864000), "host": "192.168.20.171", "agent_version": "0.18.0"}
	if !reflect.DeepEqual(ents, want) {
		t.Errorf("entities = %v; want %v", ents, want)
	}
	if !reflect.DeepEqual(devs[1].Links, map[string]string{"hostname": "nas.lan"}) {
		t.Errorf("nas links = %v", devs[1].Links)
	}
	// The samples are pushed after the devices, one paced call later.
	waitFor(t, "the samples", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.samples) > 0 })
	s.mu.Lock()
	samples := s.samples
	s.mu.Unlock()
	// The two systems that are up, three metrics each: none of one that is down.
	if len(samples) != 1 || len(samples[0]) != 6 || samples[0][0] != (sdk.Sample{Device: "a1b2c3d4e5f6g7h", Metric: "cpu", Value: 7.5}) {
		t.Errorf("samples = %+v", samples)
	}
	st := status(t, b)
	if st["state"] != stateOK || st["systems"] != 3 || st["up"] != 2 || st["down"] != 1 || st["read_at"] == nil {
		t.Errorf("status = %v", st)
	}
	if got, _ := b.discover(t.Context()); len(got) != 3 {
		t.Errorf("discover = %d devices", len(got))
	}
}

// A read that fails keeps the devices of the last one and says why,
// without the password.
func TestReadFails(t *testing.T) {
	m := beszelmock.New(beszelmock.Email, beszelmock.Password)
	b, s := newTestBeszel(t)
	b.every = 20 * time.Millisecond
	if err := configure(t, b, serve(t, m), beszelmock.Password); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a read", func() bool { _, n := s.last(); return n >= 1 })
	m.SetBody(`{`)
	waitFor(t, "a failed read", func() bool { return status(t, b)["state"] == stateUnavailable })
	st := status(t, b)
	if !strings.Contains(fmt.Sprint(st["error"]), "decode response") || st["systems"] != 3 {
		t.Errorf("status after a failed read = %v; want the last systems kept", st)
	}
	if got, _ := b.discover(t.Context()); len(got) != 3 {
		t.Errorf("discover after a failed read = %d devices; want the last 3", len(got))
	}
	res, _ := b.handle(t.Context(), sdk.Command{Name: "status"})
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, line := range append(s.log, res.Output, fmt.Sprint(res.Data)) {
		if strings.Contains(line, beszelmock.Password) || strings.Contains(line, "mock.token") {
			t.Errorf("%q holds the password or the token", line)
		}
	}
}

// Settings the reads cannot start with are refused, and say so; new
// settings stop the reads of the old ones.
func TestConfigure(t *testing.T) {
	b, s := newTestBeszel(t)
	if err := configure(t, b, "ftp://x", "pw"); err == nil {
		t.Fatal("an ftp URL was taken")
	}
	if st := status(t, b); st["state"] != stateUnavailable || !strings.Contains(fmt.Sprint(st["error"]), "want http(s)") {
		t.Errorf("status = %v", st)
	}
	if err := configure(t, b, "http://x", ""); err == nil {
		t.Fatal("no password was taken")
	}
	old := beszelmock.New(beszelmock.Email, beszelmock.Password)
	oldURL := serve(t, old)
	// The old settings' requests are counted as the reads send them: the
	// mock's handler of a request the reads gave up on can still be running
	// once they have stopped.
	var oldCalls atomic.Int64
	b.do = func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if strings.HasPrefix(req.URL, oldURL+"/") {
			oldCalls.Add(1)
		}
		return sdk.HTTP(ctx, req)
	}
	b.every = 10 * time.Millisecond
	if err := configure(t, b, oldURL, beszelmock.Password); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a read", func() bool { return old.Logins() > 0 })
	next := beszelmock.New(beszelmock.Email, beszelmock.Password)
	next.SetSystems(beszelmock.Systems()[:1])
	if err := configure(t, b, serve(t, next), beszelmock.Password); err != nil {
		t.Fatal(err)
	}
	before := oldCalls.Load()
	waitFor(t, "reads of the new settings", func() bool { return next.Logins() > 2 })
	if n := oldCalls.Load() - before; n != 0 {
		t.Errorf("the old settings were read %d more times", n)
	}
	if devs, _ := s.last(); len(devs) != 1 {
		t.Errorf("devices = %d; want the new hub's 1", len(devs))
	}
}

func TestUnknownCommand(t *testing.T) {
	b, _ := newTestBeszel(t)
	if _, err := b.handle(t.Context(), sdk.Command{Name: "reboot"}); err == nil {
		t.Fatal("an unknown command ran")
	}
}

// What links a system to a Hearth device: its address when that is one a
// host is reached at, its host or Beszel name otherwise; never loopback,
// link-local, localhost or an address as a name.
func TestLinks(t *testing.T) {
	tests := []struct {
		sys  System
		want map[string]string
	}{
		{System{Name: "raspberry", Host: "192.168.2.171"}, map[string]string{"ip": "192.168.2.171", "hostname": "raspberry"}},
		{System{Name: "Mini.lan", Host: "MINI.local."}, map[string]string{"hostname": "mini.local"}},
		{System{Name: "cloud", Host: "::ffff:203.0.113.9"}, map[string]string{"ip": "203.0.113.9", "hostname": "cloud"}},
		{System{Name: "lo", Host: "127.0.0.1"}, map[string]string{"hostname": "lo"}},
		{System{Name: "localhost", Host: "localhost"}, map[string]string{}},
		{System{Name: "10.0.0.1", Host: "fe80::1"}, map[string]string{}},
		{System{Name: "my box", Host: "0.0.0.0"}, map[string]string{}},
	}
	for _, tt := range tests {
		if got := linksOf(tt.sys); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("linksOf(%+v) = %v; want %v", tt.sys, got, tt.want)
		}
	}
}

// A system whose id the hub would refuse, or one listed twice, is left
// out, so the rest are still reported.
func TestDevicesOfSkipsBadIDs(t *testing.T) {
	devs := devicesOf("lab", []System{{ID: "ok1"}, {ID: "bad id"}, {ID: "ok1"}, {ID: ""}, {ID: "ok2", Name: "two"}})
	if len(devs) != 2 || devs[0].Name != "ok1" || devs[1].Name != "two" {
		t.Errorf("devices = %+v", devs)
	}
}

// The views of the plugin's page and of a system's page: numbers as
// numbers, so the UI formats them.
func TestViews(t *testing.T) {
	m := beszelmock.New(beszelmock.Email, beszelmock.Password)
	b, s := newTestBeszel(t)
	if err := configure(t, b, serve(t, m), beszelmock.Password); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a read", func() bool { _, n := s.last(); return n == 1 })
	res, err := b.handle(t.Context(), sdk.Command{Name: "systems"})
	if err != nil {
		t.Fatal(err)
	}
	rows := res.Data.(map[string]any)["rows"].([]map[string]any)
	if len(rows) != 3 || rows[0]["id"] != "a1b2c3d4e5f6g7h" || rows[0]["uptime"] != uint64(864000) || rows[0]["cpu"] != 7.5 {
		t.Errorf("rows = %v", rows)
	}
	res, err = b.handle(t.Context(), sdk.Command{Name: "system", Device: "b1b2c3d4e5f6g7h"})
	if err != nil {
		t.Fatal(err)
	}
	if f := res.Data.(map[string]any)["fields"].([]map[string]any); len(f) != 7 || f[4]["format"] != "duration" {
		t.Errorf("fields = %v", f)
	}
	if _, err := b.handle(t.Context(), sdk.Command{Name: "system", Device: "nope"}); err == nil {
		t.Error("a system that is not there was answered")
	}
}

// Each instance is one Beszel hub: their systems are reported together,
// each with its instance, and a command goes to the instance it names or
// whose system it names.
func TestInstances(t *testing.T) {
	one := beszelmock.New(beszelmock.Email, beszelmock.Password)
	two := beszelmock.New(beszelmock.Email, beszelmock.Password)
	other := beszelmock.Systems()[0]
	other["id"], other["name"] = "z1b2c3d4e5f6g7h", "far"
	two.SetSystems([]map[string]any{other, beszelmock.Systems()[0]}) // pi5 twice: reported once
	b, s := newTestBeszel(t)
	if err := configureAs(t, b, "home", serve(t, one), beszelmock.Password); err != nil {
		t.Fatal(err)
	}
	if err := configureAs(t, b, "office", serve(t, two), beszelmock.Password); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both read", func() bool { d, _ := s.last(); return len(d) == 4 })
	devs, _ := s.last()
	by := map[string]string{}
	for _, d := range devs {
		by[d.ID] = d.Instance
	}
	if by["a1b2c3d4e5f6g7h"] != "home" || by["z1b2c3d4e5f6g7h"] != "office" {
		t.Errorf("devices by instance = %v", by)
	}
	if _, err := b.handle(t.Context(), sdk.Command{Name: "status"}); err == nil {
		t.Error("status of no instance answered with two")
	}
	res, err := b.handle(t.Context(), sdk.Command{Name: "system", Device: "z1b2c3d4e5f6g7h"})
	if err != nil || res.Output != "far is up" {
		t.Errorf("system of office = %+v, %v", res, err)
	}
	res, err = b.handle(t.Context(), sdk.Command{Name: "status", Instance: "office"})
	if err != nil || res.Data.(map[string]any)["systems"] != 2 {
		t.Errorf("status of office = %+v, %v", res, err)
	}
}
