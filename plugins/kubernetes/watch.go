// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

// Cluster states.
const (
	stateConnecting = "connecting"
	stateConnected  = "connected"
	stateError      = "error"
)

const (
	// errorWindow is how long after its last list or watch failure a
	// cluster shows as in error. Retries back off to at most maxBackoff,
	// well under it, so a cluster that stays unreachable stays in error.
	errorWindow = time.Minute
	minBackoff  = time.Second
	maxBackoff  = 30 * time.Second
)

// decoder reads one API object from r, all of it, into its key, resource
// version and entity.
type decoder func(r *jr) (key, rv string, v any, err error)

// decodeAs adapts conv to API objects of type T, decoded with
// encoding/json.
func decodeAs[T any](meta func(*T) *objectMeta, key func(*T) string, conv func(*T) any) decoder {
	return decodeWith(func(r *jr, t *T) error {
		raw := r.item()
		if r.err != nil {
			return r.err
		}
		return json.Unmarshal(raw, t)
	}, meta, key, conv)
}

// decodeWith adapts conv to API objects of type T, read with read.
func decodeWith[T any](read func(*jr, *T) error, meta func(*T) *objectMeta, key func(*T) string, conv func(*T) any) decoder {
	return func(r *jr) (string, string, any, error) {
		var t T
		if err := read(r, &t); err != nil {
			return "", "", nil, err
		}
		return key(&t), meta(&t).ResourceVersion, conv(&t), nil
	}
}

func nsName(m *objectMeta) string { return m.Namespace + "/" + m.Name }

// resource is one list-and-watch of the API server and its cache of
// converted entities: typed, with only the fields the plugin shows.
type resource struct {
	kind   string
	path   string
	decode decoder

	mu      sync.Mutex
	items   map[string]any
	synced  bool
	rv      string
	skipped int
}

func resources() []*resource {
	return []*resource{
		{kind: KindNode, path: "/api/v1/nodes", decode: decodeAs(
			func(n *node) *objectMeta { return &n.Metadata },
			func(n *node) string { return n.Metadata.Name },
			func(n *node) any { return nodeOf(n) })},
		{kind: KindNamespace, path: "/api/v1/namespaces", decode: decodeAs(
			func(n *namespace) *objectMeta { return &n.Metadata },
			func(n *namespace) string { return n.Metadata.Name },
			func(n *namespace) any { return namespaceOf(n) })},
		// Pods are most of a cluster's objects: read without reflection.
		{kind: KindPod, path: "/api/v1/pods", decode: decodeWith(readPod,
			func(p *pod) *objectMeta { return &p.Metadata },
			func(p *pod) string { return nsName(&p.Metadata) },
			func(p *pod) any { return podOf(p) })},
		{kind: KindEvent, path: "/api/v1/events", decode: decodeAs(
			func(e *event) *objectMeta { return &e.Metadata },
			func(e *event) string { return e.Metadata.UID },
			func(e *event) any { return eventOf(e) })},
		{kind: KindWorkload, path: "/apis/apps/v1/deployments", decode: decodeAs(
			func(r *replicated) *objectMeta { return &r.Metadata },
			func(r *replicated) string { return "Deployment/" + nsName(&r.Metadata) },
			func(r *replicated) any { return replicatedOf("Deployment", r) })},
		{kind: KindWorkload, path: "/apis/apps/v1/statefulsets", decode: decodeAs(
			func(r *replicated) *objectMeta { return &r.Metadata },
			func(r *replicated) string { return "StatefulSet/" + nsName(&r.Metadata) },
			func(r *replicated) any { return replicatedOf("StatefulSet", r) })},
		{kind: KindWorkload, path: "/apis/apps/v1/daemonsets", decode: decodeAs(
			func(d *daemonSet) *objectMeta { return &d.Metadata },
			func(d *daemonSet) string { return "DaemonSet/" + nsName(&d.Metadata) },
			func(d *daemonSet) any { return daemonSetOf(d) })},
	}
}

// watcher keeps a cache of one cluster's nodes, namespaces, workloads, pods
// and events, kept current by list and watch.
type watcher struct {
	c   *client
	now func() time.Time
	res []*resource
	// nodesChanged is called after a change to the nodes, which are the
	// plugin's devices.
	nodesChanged func()

	mu       sync.Mutex
	isSynced bool
	started  time.Time
	// syncedIn is how long the first list of every resource took.
	syncedIn  time.Duration
	lastErr   string
	lastErrAt time.Time
	relists   int
}

func newWatcher(c *client, now func() time.Time, nodesChanged func()) *watcher {
	return &watcher{c: c, now: now, res: resources(), nodesChanged: nodesChanged}
}

// run lists and watches every resource until ctx is done.
func (w *watcher) run(ctx context.Context) {
	w.mu.Lock()
	w.started = w.now()
	w.mu.Unlock()
	var wg sync.WaitGroup
	for _, r := range w.res {
		wg.Go(func() { w.reflect(ctx, r) })
	}
	wg.Wait()
}

// errGone is a watch whose resource version is too old: relist.
var errGone = errors.New("resource version too old")

// reflect keeps r current: it lists, then watches from the list's resource
// version, watching again when a watch ends and listing again when the
// server has compacted past it. Failures back off up to maxBackoff, and so
// does a 410 Gone before any event since the list: a server answering every
// watch so would otherwise have it list and watch again without a pause.
func (w *watcher) reflect(ctx context.Context, r *resource) {
	backoff := minBackoff
	wait := func() bool {
		t := time.NewTimer(backoff)
		defer t.Stop()
		backoff = min(2*backoff, maxBackoff)
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
	for ctx.Err() == nil {
		rv, err := w.relist(ctx, r)
		if err != nil {
			w.fail(ctx, err)
			if !wait() {
				return
			}
			continue
		}
		listed := rv
		for ctx.Err() == nil {
			var delivered bool
			rv, delivered, err = w.watchOnce(ctx, r, rv)
			if errors.Is(err, errGone) {
				if rv == listed && !wait() {
					return
				}
				break
			}
			if delivered {
				backoff = minBackoff
			}
			if err != nil {
				w.fail(ctx, err)
				if !wait() {
					return
				}
			}
		}
	}
}

// relist replaces r's cache with a fresh list.
func (w *watcher) relist(ctx context.Context, r *resource) (string, error) {
	items := map[string]any{}
	rv, skipped, err := w.c.list(ctx, r.path, "", func(j *jr) error {
		key, _, v, err := r.decode(j)
		if err != nil {
			return err
		}
		items[key] = v
		return nil
	})
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	old, wasSynced := r.items, r.synced
	r.items, r.synced, r.rv, r.skipped = items, true, rv, skipped
	r.mu.Unlock()
	w.mu.Lock()
	if wasSynced {
		w.relists++
	}
	w.mu.Unlock()
	if r.kind == KindNode && !reflect.DeepEqual(old, items) {
		w.nodesChanged()
	}
	w.ok()
	w.checkSynced()
	return rv, nil
}

// watchEvent is one line of a watch stream.
type watchEvent struct {
	Type   string          `json:"type"`
	Object json.RawMessage `json:"object"`
}

// watchOnce applies one watch request's events to r until it ends. It
// returns the newest resource version seen and whether the watch was
// established.
func (w *watcher) watchOnce(ctx context.Context, r *resource, rv string) (string, bool, error) {
	// The server ends the watch after watchSeconds; a server that stalls
	// is given up on a little later.
	wctx, cancel := context.WithTimeout(ctx, watchSeconds*time.Second+30*time.Second)
	defer cancel()
	body, err := w.c.watch(wctx, r.path, rv)
	if hasCode(err, http.StatusGone) {
		return rv, false, errGone
	}
	if err != nil {
		return rv, false, err
	}
	defer func() { _ = body.Close() }()
	w.ok()
	events := newStream(body)
	for {
		ev, err := events.nextEvent(r.decode)
		typ, object := ev.typ, ev.object
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return rv, true, nil
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
				return rv, true, nil // the server ended the watch (timeoutSeconds)
			}
			return rv, true, fmt.Errorf("watch %s: %w", r.path, err)
		}
		switch typ {
		case "ADDED", "MODIFIED", "DELETED":
			key, objRV, v, err := ev.key, ev.rv, ev.v, ev.err
			if !ev.decoded {
				key, objRV, v, err = r.decode(&jr{b: object})
			}
			var te *json.UnmarshalTypeError
			if errors.As(err, &te) {
				r.mu.Lock()
				r.skipped++
				r.mu.Unlock()
				continue
			}
			if err != nil {
				return rv, true, fmt.Errorf("watch %s: %w", r.path, err)
			}
			rv = objRV
			w.apply(r, typ, key, v, rv)
		case "BOOKMARK":
			var b struct {
				Metadata listMeta `json:"metadata"`
			}
			if json.Unmarshal(object, &b) == nil && b.Metadata.ResourceVersion != "" {
				rv = b.Metadata.ResourceVersion
				r.mu.Lock()
				r.rv = rv
				r.mu.Unlock()
			}
		case "ERROR":
			var st status
			_ = json.Unmarshal(object, &st)
			if st.Code == http.StatusGone {
				return rv, true, errGone
			}
			return rv, true, &apiError{Code: st.Code, Message: clip(st.Message, 300)}
		}
		sdk.Yield()
	}
}

// apply applies one watch event to r's cache.
func (w *watcher) apply(r *resource, typ, key string, v any, rv string) {
	r.mu.Lock()
	old, had := r.items[key]
	if typ == "DELETED" {
		delete(r.items, key)
	} else {
		r.items[key] = v
	}
	r.rv = rv
	r.mu.Unlock()
	if r.kind == KindNode && (typ == "DELETED" || !had || !reflect.DeepEqual(old, v)) {
		w.nodesChanged()
	}
}

func (w *watcher) fail(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	w.mu.Lock()
	w.lastErr, w.lastErrAt = err.Error(), w.now()
	w.mu.Unlock()
}

// ok clears the last error: the API server answers again.
func (w *watcher) ok() {
	w.mu.Lock()
	w.lastErr = ""
	w.mu.Unlock()
}

// checkSynced marks the watcher synced once every resource was listed.
func (w *watcher) checkSynced() {
	for _, r := range w.res {
		r.mu.Lock()
		s := r.synced
		r.mu.Unlock()
		if !s {
			return
		}
	}
	w.mu.Lock()
	if !w.isSynced {
		w.isSynced, w.syncedIn = true, w.now().Sub(w.started)
	}
	w.mu.Unlock()
}

// state is the cluster's connection state and its last error, if recent.
func (w *watcher) state() (string, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lastErr != "" && w.now().Sub(w.lastErrAt) < errorWindow {
		return stateError, w.lastErr
	}
	if w.isSynced {
		return stateConnected, ""
	}
	return stateConnecting, ""
}

// relistCount is how many times a resource was listed again since the
// first list: after a 410 Gone, or a watch that failed.
func (w *watcher) relistCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.relists
}

// count is the number of cached entities of kind.
func (w *watcher) count(kind string) int {
	n := 0
	for _, r := range w.res {
		if r.kind == kind {
			r.mu.Lock()
			n += len(r.items)
			r.mu.Unlock()
		}
	}
	return n
}

// skipped is the number of objects of kind left out as malformed.
func (w *watcher) skipped(kind string) int {
	n := 0
	for _, r := range w.res {
		if r.kind == kind {
			r.mu.Lock()
			n += r.skipped
			r.mu.Unlock()
		}
	}
	return n
}

// eachOf calls f with each cached entity of kind, under its resource's
// lock: f must not call back into w.
func eachOf[T any](w *watcher, kind string, f func(T)) {
	for _, r := range w.res {
		if r.kind != kind {
			continue
		}
		r.mu.Lock()
		for _, v := range r.items {
			if t, ok := v.(T); ok {
				f(t)
			}
		}
		r.mu.Unlock()
	}
}

// entities lists the cached entities of kind.
func entitiesOf[T any](w *watcher, kind string) []T {
	var out []T
	for _, r := range w.res {
		if r.kind != kind {
			continue
		}
		r.mu.Lock()
		for _, v := range r.items {
			if t, ok := v.(T); ok {
				out = append(out, t)
			}
		}
		r.mu.Unlock()
	}
	return out
}

// resourceVersion is the newest resource version r's cache holds, by
// kind's path.
func (w *watcher) resourceVersion(path string) string {
	for _, r := range w.res {
		if r.path == path {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.rv
		}
	}
	return ""
}
