// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/automation"
)

func TestAutomationDevices(t *testing.T) {
	ctx := t.Context()
	st := newTestStore(t)
	enrollDevice(t, st, "pi")
	clk := newFakeClock()
	reg := NewRegistry(RegistryConfig{Store: st, OfflineAfter: 30 * time.Second, Now: clk.Now})

	got := make(chan automation.DeviceEvent, 10)
	done := make(chan error, 1)
	wctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		done <- AutomationDevices(reg).WatchDevices(wctx, func(e automation.DeviceEvent) { got <- e })
	}()
	next := func() automation.DeviceEvent {
		t.Helper()
		select {
		case e := <-got:
			return e
		case <-time.After(5 * time.Second):
			t.Fatal("no device event")
			return automation.DeviceEvent{}
		}
	}
	// The watcher subscribes in the background.
	waitSubscribed(t, reg)

	if err := reg.ReportFacts(ctx, "pi", testHello()); err != nil {
		t.Fatal(err)
	}
	if e := next(); e != (automation.DeviceEvent{ID: "pi", Name: "pi-name", Hostname: "pi", Online: true}) {
		t.Errorf("event = %+v, want pi online", e)
	}
	// Updates are not presence changes.
	if err := reg.ReportFacts(ctx, "pi", testHello()); err != nil {
		t.Fatal(err)
	}
	// A dropped subscription (a subscriber that fell behind) ends; the
	// watcher subscribes again.
	reg.bus.dropAll()
	waitSubscribed(t, reg)
	clk.Advance(31 * time.Second)
	if err := reg.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if e := next(); e.ID != "pi" || e.Online {
		t.Errorf("event = %+v, want pi offline", e)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("WatchDevices = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WatchDevices did not stop")
	}
}

// active reports whether anyone is subscribed to b.
func (b *bus) active() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs) > 0
}

// dropAll ends every subscription to b, as publish does to a subscriber that
// falls behind.
func (b *bus) dropAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		delete(b.subs, ch)
		close(ch)
	}
}

// waitSubscribed waits until someone subscribes to reg's events.
func waitSubscribed(t *testing.T, reg *Registry) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !reg.bus.active() {
		if time.Now().After(deadline) {
			t.Fatal("nobody subscribed")
		}
		time.Sleep(time.Millisecond)
	}
}
