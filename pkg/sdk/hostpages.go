// SPDX-License-Identifier: Apache-2.0

package sdk

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A discovery-source plugin's hosts answer in pages (docs/plugins.md, Plugin
// kinds): a hub that pages asks with {"paged": true}, then again with the
// cursor each page names in next, until a page names none. The SDK does it
// for every HandleHosts: it keeps the list the first page was cut from, so
// that every page comes from one read, and a hub that does not page gets the
// whole list in one answer, as before.
const (
	// hostsPageBytes bounds a page's hosts, as JSON: under the 256 KiB the
	// hub takes as a request's data.
	hostsPageBytes = 192 << 10
	// hostsListTTL is how long a list being paged is kept for its next page.
	hostsListTTL = time.Minute
)

// hostsRequest is a hosts request's data.
type hostsRequest struct {
	Paged  bool   `json:"paged"`
	Cursor string `json:"cursor"`
}

// hostsPages keeps, by instance, the list being paged: one each, the newest.
type hostsPages struct {
	mu    sync.Mutex
	seq   int
	lists map[string]*hostsList
}

type hostsList struct {
	id    int
	hosts []NetworkHost
	at    time.Time
}

// first starts paging hosts for instance, and returns its first page.
func (hp *hostsPages) first(instance string, hosts []NetworkHost, now time.Time) map[string]any {
	page, next := cutPage(hosts, 0)
	if next == len(hosts) {
		hp.mu.Lock()
		delete(hp.lists, instance)
		hp.mu.Unlock()
		return map[string]any{"hosts": page}
	}
	hp.mu.Lock()
	defer hp.mu.Unlock()
	hp.seq++
	if hp.lists == nil {
		hp.lists = map[string]*hostsList{}
	}
	hp.lists[instance] = &hostsList{id: hp.seq, hosts: hosts, at: now}
	return map[string]any{"hosts": page, "next": cursor(hp.seq, next)}
}

// page is the page of instance's list at cursor c.
func (hp *hostsPages) page(instance, c string, now time.Time) (map[string]any, error) {
	id, from, ok := parseCursor(c)
	hp.mu.Lock()
	defer hp.mu.Unlock()
	l := hp.lists[instance]
	if !ok || l == nil || l.id != id || from > len(l.hosts) || now.Sub(l.at) > hostsListTTL {
		return nil, fmt.Errorf("the hosts cursor %q is not this plugin's latest list: ask again from the first page", c)
	}
	page, next := cutPage(l.hosts, from)
	if next == len(l.hosts) {
		delete(hp.lists, instance)
		return map[string]any{"hosts": page}, nil
	}
	return map[string]any{"hosts": page, "next": cursor(id, next)}, nil
}

// cutPage returns hosts from from on, as many as fit a page (one at least),
// and where the next page starts.
func cutPage(hosts []NetworkHost, from int) ([]NetworkHost, int) {
	size, i := 0, from
	for ; i < len(hosts); i++ {
		b, _ := json.Marshal(hosts[i]) // strings, numbers and a bool: it encodes
		if size += len(b) + 1; size > hostsPageBytes && i > from {
			break
		}
	}
	page := hosts[from:i]
	if page == nil {
		page = []NetworkHost{}
	}
	return page, i
}

func cursor(id, from int) string { return strconv.Itoa(id) + "." + strconv.Itoa(from) }

func parseCursor(c string) (id, from int, ok bool) {
	a, b, found := strings.Cut(c, ".")
	if !found {
		return 0, 0, false
	}
	id, err1 := strconv.Atoi(a)
	from, err2 := strconv.Atoi(b)
	return id, from, err1 == nil && err2 == nil && from >= 0
}
