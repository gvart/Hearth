// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// fakeKV is a key/value store of every plugin's instances.
type fakeKV struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (f *fakeKV) id(plugin, instance, key string) string { return plugin + "/" + instance + "/" + key }

func (f *fakeKV) Get(_ context.Context, plugin, instance, key string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.data[f.id(plugin, instance, key)]
	return v, ok, nil
}

func (f *fakeKV) Put(_ context.Context, plugin, instance, key string, value []byte, _ int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.data == nil {
		f.data = map[string][]byte{}
	}
	f.data[f.id(plugin, instance, key)] = value
	return nil
}

func (f *fakeKV) Delete(_ context.Context, plugin, instance, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.data, f.id(plugin, instance, key))
	return nil
}

func (f *fakeKV) List(_ context.Context, plugin, instance, prefix string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.data {
		if rest, ok := strings.CutPrefix(k, plugin+"/"+instance+"/"); ok && strings.HasPrefix(rest, prefix) {
			out = append(out, rest)
		}
	}
	return out, nil
}

// fakeNotifier records what it sent.
type fakeNotifier struct {
	mu   sync.Mutex
	sent []string
	// types are the channels' types; ntfy if not named: a channel that
	// is not a plugin's, which the notify document no longer has
	// (notify.send refuses every channel of type plugin).
	types map[string]string
	// fromPlugin is whether each send's context was a plugin's.
	fromPlugin []bool
}

func (f *fakeNotifier) Send(ctx context.Context, channel, title, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, channel+"|"+title+"|"+body)
	f.fromPlugin = append(f.fromPlugin, FromPlugin(ctx))
	return nil
}

func (f *fakeNotifier) ChannelType(name string) string {
	if t, ok := f.types[name]; ok {
		return t
	}
	return "ntfy"
}

type fakeLister []HostDevice

func (f fakeLister) HostDevices(context.Context) ([]HostDevice, error) { return f, nil }

const hostSecret = "s3cr3t-token-value"

// hostPlugin is a protocol 2 plugin of name, granted perms, running
// instance a here, with hostSecret a secret of it.
func hostPlugin(t *testing.T, name string, perms *Permissions, deps HostDeps) (*plugin, *memAudit) {
	t.Helper()
	audit := &memAudit{}
	return &plugin{
		m: Manifest{
			Name: name, Version: "1.0.0", Protocol: 2, Runtime: RuntimeWasm, Permissions: perms,
			Instances: []RunInstance{{ID: "a"}},
		},
		pol: policy.NewWithConfig(audit, nil, policy.Config{}), log: slog.New(slog.DiscardHandler),
		now: time.Now, deps: deps, scrub: NewScrubber(hostSecret),
	}, audit
}

func call(t *testing.T, p *plugin, name string, req any) (any, error) {
	t.Helper()
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return p.host(t.Context(), nil, name, b)
}

// A host function the manifest does not grant is denied and audited,
// however malformed its request, and reaches nothing.
func TestHostFuncDeniedWithoutAtom(t *testing.T) {
	kv, n := &fakeKV{}, &fakeNotifier{}
	deps := HostDeps{KV: kv, Notifier: n, Devices: fakeLister{{ID: "d1"}}}
	for _, fn := range []string{
		hostKVGet, hostKVPut, hostKVDelete, hostKVList, hostInventoryPut, hostMetricsPut,
		hostNotifySend, hostDevicesList, hostDevicesGet, hostEventsSubscribe,
	} {
		t.Run(fn, func(t *testing.T) {
			// Every atom but the one the function needs... and none at all.
			p, audit := hostPlugin(t, "p", &Permissions{}, deps)
			for _, req := range []any{map[string]any{"instance": "a", "key": "k", "channel": "c", "body": "b"}, "not an object"} {
				if _, err := call(t, p, fn, req); !errors.Is(err, policy.ErrDenied) {
					t.Fatalf("%s(%v) = %v, want denied", fn, req, err)
				}
			}
			denied := audit.find(string(policy.PluginHostCall), policy.Deny)
			if len(denied) != 2 || denied[0].Target != "p/"+fn {
				t.Errorf("denials audited = %+v", denied)
			}
		})
	}
	if len(kv.data) != 0 || len(n.sent) != 0 {
		t.Errorf("a denied call reached its dependency: %v %v", kv.data, n.sent)
	}
	// Protocol 1 grants none of them, whatever its manifest says.
	p, _ := hostPlugin(t, "p", &Permissions{KV: "1KiB"}, deps)
	p.m.Protocol = 1
	if _, err := call(t, p, hostKVGet, map[string]string{"key": "k"}); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("protocol 1 kv.get = %v", err)
	}
}

// An instance reaches its own keys only: one another master runs, or one of
// another plugin, is refused, and a request cannot name another plugin.
func TestHostKVCrossInstanceRefused(t *testing.T) {
	kv := &fakeKV{}
	perms := &Permissions{KV: "1KiB"}
	p, audit := hostPlugin(t, "p", perms, HostDeps{KV: kv})
	q, _ := hostPlugin(t, "q", perms, HostDeps{KV: kv})
	if _, err := call(t, p, hostKVPut, map[string]any{"instance": "a", "key": "k", "value": []byte("mine")}); err != nil {
		t.Fatal(err)
	}
	got, err := call(t, p, hostKVGet, map[string]any{"key": "k"})
	if b, _ := json.Marshal(got); err != nil || !strings.Contains(string(b), `"found":true`) {
		t.Fatalf("own get = %s, %v", b, err)
	}
	if len(audit.entries) != 0 {
		t.Errorf("allowed kv calls audited: %+v", audit.entries)
	}

	if _, err := call(t, p, hostKVGet, map[string]any{"instance": "b", "key": "k"}); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("get of an instance not run here = %v, want denied", err)
	}
	if d := audit.find(string(policy.PluginHostCall), policy.Deny); len(d) != 1 || !strings.Contains(string(d[0].Detail), `"instance":"b"`) {
		t.Errorf("denial audited = %+v", d)
	}
	got, err = call(t, q, hostKVGet, map[string]any{"instance": "a", "key": "k"})
	if b, _ := json.Marshal(got); err != nil || strings.Contains(string(b), `"found":true`) {
		t.Errorf("plugin q reads p's key: %s, %v", b, err)
	}
	if _, err := call(t, q, hostKVGet, map[string]any{"instance": "a", "key": "k", "plugin": "p"}); !errors.Is(err, errHostRequest) {
		t.Errorf("a request naming another plugin = %v, want refused", err)
	}
	// Two instances here: the request must name one.
	p.m.Instances = append(p.m.Instances, RunInstance{ID: "c"})
	if _, err := call(t, p, hostKVGet, map[string]any{"key": "k"}); !errors.Is(err, errHostRequest) {
		t.Errorf("get without an instance of two = %v", err)
	}
}

// A secret of the plugin's instances never reaches the store, a
// notification or the audit log.
func TestHostFuncsKeepSecrets(t *testing.T) {
	kv, n := &fakeKV{}, &fakeNotifier{}
	p, audit := hostPlugin(t, "p", &Permissions{KV: "1KiB", Notify: "send"}, HostDeps{KV: kv, Notifier: n})
	for _, req := range []map[string]any{
		{"key": "k", "value": []byte("token=" + hostSecret)},
		{"key": "k-" + hostSecret, "value": []byte("v")},
	} {
		if _, err := call(t, p, hostKVPut, req); !errors.Is(err, policy.ErrDenied) {
			t.Errorf("put holding a secret = %v, want denied", err)
		}
	}
	if len(kv.data) != 0 {
		t.Errorf("a secret reached the store: %q", kv.data)
	}
	if _, err := call(t, p, hostNotifySend, map[string]any{"channel": "phone", "title": "t " + hostSecret, "body": "b " + hostSecret}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(n.sent, " "), hostSecret) {
		t.Errorf("a secret went out in a notification: %q", n.sent)
	}
	if _, err := call(t, p, hostKVGet, map[string]any{"key": hostSecret, "instance": "zz-" + hostSecret}); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("get of an instance named by a secret = %v", err)
	}
	for _, e := range audit.entries {
		if strings.Contains(string(e.Detail), hostSecret) || strings.Contains(e.Target, hostSecret) {
			t.Errorf("a secret in the audit log: %+v", e)
		}
	}
}

// A plugin's notification says it is the plugin's, has its secrets
// scrubbed whatever their case, and never goes through a plugin: not to a
// channel of type plugin, and not from a context it started (Manager.Notify).
func TestHostNotifyFromPlugin(t *testing.T) {
	n := &fakeNotifier{types: map[string]string{"home": "plugin"}}
	p, audit := hostPlugin(t, "gotify", &Permissions{Notify: "send"}, HostDeps{Notifier: n})
	if _, err := call(t, p, hostNotifySend, map[string]any{"channel": "home", "body": "loop"}); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("notify.send to a plugin channel = %v, want denied", err)
	}
	if d := audit.find(string(policy.PluginHostCall), policy.Deny); len(d) != 1 || d[0].Target != "gotify/notify.send" {
		t.Errorf("the refusal audited as %+v", d)
	}
	upper := strings.ToUpper(hostSecret)
	if _, err := call(t, p, hostNotifySend, map[string]any{"channel": "phone", "title": "Approval needed " + upper, "body": "b " + upper}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, p, hostNotifySend, map[string]any{"channel": "phone", "body": "no title"}); err != nil {
		t.Fatal(err)
	}
	if len(n.sent) != 2 || !strings.HasPrefix(strings.ToLower(n.sent[0]), "phone|[plugin gotify] approval needed ") || !strings.HasPrefix(n.sent[1], "phone|[plugin gotify]|") {
		t.Errorf("sent %q, want titles prefixed [plugin gotify]", n.sent)
	}
	if strings.Contains(strings.ToLower(strings.Join(n.sent, " ")), hostSecret) {
		t.Errorf("a secret in another case went out: %q", n.sent)
	}
	if len(n.fromPlugin) != 2 || !n.fromPlugin[0] || !n.fromPlugin[1] {
		t.Errorf("sends marked as a plugin's: %v", n.fromPlugin)
	}
	// What a plugin sent never reaches a notifier plugin, even through a
	// channel the check above did not see as one.
	m := &Manager{}
	if err := m.Notify(sentByPlugin(t.Context()), "gotify", "", Notification{Body: "b"}); !errors.Is(err, ErrNotifyFromPlugin) {
		t.Errorf("Manager.Notify from a plugin's send = %v, want ErrNotifyFromPlugin", err)
	}
}

// fakeEvents is an event source of one subscriber.
type fakeEvents struct{ ch chan HostEvent }

func (f fakeEvents) SubscribeEvents() (<-chan HostEvent, func()) { return f.ch, func() {} }

// A subscription made before the plugin runs (a WASM module's configure)
// is delivered once it runs, not dropped; an event not subscribed to is not.
func TestHostEventsSubscribedWhileStarting(t *testing.T) {
	src := fakeEvents{ch: make(chan HostEvent, 2)}
	p, _ := hostPlugin(t, "p", &Permissions{Events: []string{"device.online", "device.offline"}}, HostDeps{Events: src})
	if _, err := call(t, p, hostEventsSubscribe, map[string]any{"events": []string{"device.online"}}); err != nil {
		t.Fatal(err)
	}
	dead := make(chan struct{})
	defer close(dead)
	pr := &proc{send: make(chan []byte, 4), dead: dead}
	p.mu.Lock()
	p.proc = pr
	p.deliverEventsLocked()
	p.mu.Unlock()
	src.ch <- HostEvent{Name: "device.offline", Device: "d0"}
	src.ch <- HostEvent{Name: "device.online", Device: "d1"}
	select {
	case b := <-pr.send:
		if !strings.Contains(string(b), `"event":"device.online"`) || !strings.Contains(string(b), `"device":"d1"`) {
			t.Errorf("delivered %s", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an event subscribed to while starting never came")
	}
}

// notify.send is audited per call, devices.list once per start, kv never.
func TestHostFuncAuditModes(t *testing.T) {
	n := &fakeNotifier{}
	p, audit := hostPlugin(t, "p", &Permissions{KV: "1KiB", Notify: "send", Devices: "read"},
		HostDeps{KV: &fakeKV{}, Notifier: n, Devices: fakeLister{{ID: "d1", Name: "pi"}}})
	for range 2 {
		if _, err := call(t, p, hostNotifySend, map[string]any{"channel": "phone", "body": "hi"}); err != nil {
			t.Fatal(err)
		}
		got, err := call(t, p, hostDevicesList, map[string]any{})
		if b, _ := json.Marshal(got); err != nil || !strings.Contains(string(b), `"id":"d1"`) {
			t.Fatalf("devices.list = %s, %v", b, err)
		}
		if _, err := call(t, p, hostKVPut, map[string]any{"key": "k", "value": []byte("v")}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(target string) int {
		c := 0
		for _, e := range audit.find(string(policy.PluginHostCall), policy.Allow) {
			if e.Target == target {
				c++
			}
		}
		return c
	}
	if count("p/notify.send") != 4 || count("p/devices.list") != 2 || count("p/kv.put") != 0 {
		t.Errorf("audited notify %d, devices %d, kv %d; want 4 (2 calls), 2 (once), 0",
			count("p/notify.send"), count("p/devices.list"), count("p/kv.put"))
	}
	if s := p.status(); s.HostCalls[hostKVPut] != 2 || s.HostCalls[hostNotifySend] != 2 {
		t.Errorf("counted %v", s.HostCalls)
	}
	p.resetHostCalls()
	if _, err := call(t, p, hostDevicesList, map[string]any{}); err != nil || count("p/devices.list") != 4 {
		t.Errorf("devices.list after a restart audited %d, want once more", count("p/devices.list"))
	}
}

func TestHostMetricsAndInventory(t *testing.T) {
	p, _ := hostPlugin(t, "p", &Permissions{Metrics: "write", Inventory: "write"}, HostDeps{})
	samples := make([]MetricSample, 600)
	for i := range samples {
		samples[i] = MetricSample{Device: "vm1", Metric: "cpu", Value: 1}
	}
	// No metrics store here: allowed, then failing.
	if _, err := call(t, p, hostMetricsPut, map[string]any{"samples": samples}); !errors.Is(err, errNoHostDep) {
		t.Errorf("metrics.put = %v", err)
	}
	if _, err := call(t, p, hostMetricsPut, map[string]any{"samples": samples}); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("metrics.put past %d a minute = %v, want denied", maxMetricsPerMinute, err)
	}
	if _, err := call(t, p, hostInventoryPut, map[string]any{"devices": []Device{{ID: "vm1", Name: "web", Entities: []Entity{}}}}); err != nil {
		t.Fatal(err)
	}
	if s := p.status(); len(s.Devices) != 1 || s.Devices[0].ID != "vm1" || s.Devices[0].Instance != "a" {
		t.Errorf("devices after inventory.put = %+v", s.Devices)
	}
	// Each instance's inventory replaces its own devices only, and carries
	// its instance; one the plugin claims for another is its call's.
	p.m.Instances = append(p.m.Instances, RunInstance{ID: "b"})
	if _, err := call(t, p, hostInventoryPut, map[string]any{"instance": "b", "devices": []Device{{ID: "vm2", Instance: "a", Entities: []Entity{}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, p, hostInventoryPut, map[string]any{"instance": "b", "devices": []Device{{ID: "vm1", Entities: []Entity{}}}}); !errors.Is(err, errHostRequest) {
		t.Errorf("inventory.put of another instance's device id = %v, want refused", err)
	}
	got := map[string]string{}
	for _, d := range p.status().Devices {
		got[d.ID] = d.Instance
	}
	if len(got) != 2 || got["vm1"] != "a" || got["vm2"] != "b" {
		t.Errorf("devices by instance = %v, want vm1:a vm2:b", got)
	}
	if _, err := call(t, p, hostInventoryPut, map[string]any{"devices": []Device{{ID: "bad id!", Entities: []Entity{}}}}); !errors.Is(err, errHostRequest) {
		t.Errorf("inventory.put of an invalid device = %v", err)
	}
}

// Allowed http calls are rolled up per host and hour, written when the hour
// is over and when the plugin stops.
func TestNetRollup(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 15, 0, 0, time.UTC)
	p, audit := hostPlugin(t, "p", nil, HostDeps{})
	p.now = func() time.Time { return now }
	ctx := t.Context()
	p.rollup(ctx, "10.0.0.5:80", 10, httpResponse{Body: make([]byte, 100)}, nil)
	p.rollup(ctx, "10.0.0.5:80", 0, nil, errors.New("refused"))
	p.rollup(ctx, "10.0.0.6:443", 0, httpResponse{}, nil)
	if len(audit.entries) != 0 {
		t.Fatalf("written within the hour: %+v", audit.entries)
	}
	now = now.Add(time.Hour)
	p.rollup(ctx, "10.0.0.5:80", 0, httpResponse{}, nil)
	got := audit.find(string(policy.PluginHostNet), policy.Allow)
	if len(got) != 2 || got[0].Target != "p/10.0.0.5:80" {
		t.Fatalf("roll-up of the first hour = %+v", got)
	}
	var d map[string]any
	if err := json.Unmarshal(got[0].Detail, &d); err != nil {
		t.Fatal(err)
	}
	if d["calls"] != 2.0 || d["errors"] != 1.0 || d["bytes_in"] != 100.0 || d["bytes_out"] != 10.0 || d["hour"] != "2026-01-01T10:00:00Z" {
		t.Errorf("roll-up detail = %v", d)
	}
	p.flushRollup(ctx)
	if got := audit.find(string(policy.PluginHostNet), policy.Allow); len(got) != 3 {
		t.Errorf("after the plugin stopped: %d roll-ups, want 3", len(got))
	}
}

// A devices message's device belongs to the instance it names, which must
// run here, or to the only one that does; a plugin without instances has
// none.
func TestOwnDevices(t *testing.T) {
	for _, c := range []struct {
		name      string
		instances []RunInstance
		claim     string
		want      string
		fails     bool
	}{
		{"no instances", nil, "x", "", false},
		{"the only one", []RunInstance{{ID: "a"}}, "", "a", false},
		{"one named", []RunInstance{{ID: "a"}, {ID: "b"}}, "b", "b", false},
		{"none of many", []RunInstance{{ID: "a"}, {ID: "b"}}, "", "", false},
		{"one elsewhere", []RunInstance{{ID: "a"}}, "c", "", true},
	} {
		p := &plugin{m: Manifest{Name: "p", Protocol: 2, Instances: c.instances}}
		devs := []Device{{ID: "d", Instance: c.claim}}
		err := p.ownDevices(devs)
		if (err != nil) != c.fails || (!c.fails && devs[0].Instance != c.want) {
			t.Errorf("%s: instance %q, %v; want %q, fails %v", c.name, devs[0].Instance, err, c.want, c.fails)
		}
	}
}
