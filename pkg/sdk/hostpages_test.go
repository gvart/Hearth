// SPDX-License-Identifier: Apache-2.0

//go:build !wasip1

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
)

// A hub that pages reads a large hosts list in pages, each under the hub's
// 256 KiB, all from one read; a hub that does not page gets the whole list in
// one answer, as before.
func TestHostsPages(t *testing.T) {
	var reads atomic.Int32
	const n = 3000
	p := &Plugin{}
	p.HandleHosts = func(_ context.Context, instance string) ([]NetworkHost, error) {
		r := reads.Add(1)
		out := make([]NetworkHost, n)
		for i := range out {
			out[i] = NetworkHost{
				MAC: fmt.Sprintf("02:00:00:00:%02x:%02x", i>>8, i&0xff), IP: fmt.Sprintf("10.0.%d.%d", i/250, i%250+1),
				Name: fmt.Sprintf("%s-host-%d-read-%d-%s", instance, i, r, strings.Repeat("x", 60)), Vendor: "Some Vendor, Inc.", Seen: 1764200000,
			}
		}
		return out, nil
	}
	hub, out := serve(t, p)
	out.sc.Buffer(make([]byte, 0, 1<<20), 2<<20) // the unpaged answer is one long line
	hub.send(t, map[string]any{"type": "hello", "protocol": 2})
	out.next(t)
	type page struct {
		Hosts []NetworkHost `json:"hosts"`
		Next  string        `json:"next"`
	}
	id := 0
	ask := func(data any) (page, message) {
		t.Helper()
		id++
		m := map[string]any{"type": "hosts", "id": fmt.Sprint(id), "instance": "lan"}
		if data != nil {
			m["data"] = data
		}
		hub.send(t, m)
		r := out.next(t)
		b, _ := json.Marshal(r.Data)
		var pg page
		_ = json.Unmarshal(b, &pg)
		if r.OK && data != nil && len(b) > 256<<10 {
			t.Errorf("a page of %d bytes, over the hub's 256 KiB", len(b))
		}
		return pg, r
	}

	// A hub that does not page: one answer, no next.
	if pg, r := ask(nil); !r.OK || len(pg.Hosts) != n || pg.Next != "" {
		t.Fatalf("unpaged: %d hosts, next %q, %+v", len(pg.Hosts), pg.Next, r.Error)
	}

	// Paged: every host once, in order, from one read.
	reads.Store(0)
	pg, r := ask(map[string]any{"paged": true})
	var all []NetworkHost
	pages := 0
	for {
		if !r.OK {
			t.Fatalf("page %d: %s", pages, r.Error)
		}
		pages++
		all = append(all, pg.Hosts...)
		if pg.Next == "" {
			break
		}
		pg, r = ask(map[string]any{"paged": true, "cursor": pg.Next})
	}
	if len(all) != n || pages < 2 || reads.Load() != 1 {
		t.Fatalf("%d hosts in %d pages from %d reads", len(all), pages, reads.Load())
	}
	for i, h := range all {
		if !strings.Contains(h.Name, fmt.Sprintf("-host-%d-read-1-", i)) {
			t.Fatalf("host %d = %s", i, h.Name)
		}
	}

	// A cursor of a list that is done, or of no list, is refused.
	for _, c := range []string{"1.0", "x", "999.5", "1.-3"} {
		if _, r := ask(map[string]any{"paged": true, "cursor": c}); r.OK || !strings.Contains(r.Error, "first page") {
			t.Errorf("cursor %q: %+v", c, r)
		}
	}
	// A small list is one page, paged or not.
	small := &Plugin{HandleHosts: func(context.Context, string) ([]NetworkHost, error) { return nil, nil }}
	hub2, out2 := serve(t, small)
	hub2.send(t, map[string]any{"type": "hello", "protocol": 2})
	out2.next(t)
	hub2.send(t, map[string]any{"type": "hosts", "id": "1", "data": map[string]any{"paged": true}})
	if r := out2.next(t); !r.OK {
		t.Errorf("empty paged list: %+v", r)
	} else if d, _ := json.Marshal(r.Data); string(d) != `{"hosts":[]}` {
		t.Errorf("empty paged list = %s", d)
	}
	hub.close()
	hub2.close()
}

func TestHostsCursorParse(t *testing.T) {
	for c, ok := range map[string]bool{"3.10": true, "3": false, "a.1": false, "3.b": false, "3.-1": false, "": false} {
		if _, _, got := parseCursor(c); got != ok {
			t.Errorf("parseCursor(%q) ok = %v", c, got)
		}
	}
}
