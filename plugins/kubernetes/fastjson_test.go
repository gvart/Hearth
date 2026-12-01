// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/gvart/hearth/plugins/kubernetes/kubemock"
)

// podCases are pods as API servers send them, and odd ones.
func podCases(t testing.TB) [][]byte {
	t.Helper()
	var out [][]byte
	add := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	add(kubemock.BigPod("apps", "web-0", "pi-1", 7))
	add(kubemock.Pod("apps", "web-1", "pi-1", true))
	add(kubemock.Pod("apps", "web-2", "pi-2", false))
	for _, s := range []string{
		`{}`,
		`null`,
		`{"metadata":null,"spec":null,"status":null}`,
		`{"metadata":{"name":"a","namespace":"b","uid":"u","resourceVersion":"12","creationTimestamp":"2026-11-18T10:00:00Z","deletionTimestamp":"2026-11-18T10:05:00.5+01:00","labels":{"x":"1","y":""},"ownerReferences":[{"kind":"Job","name":"j","controller":false},{"kind":"ReplicaSet","name":"r","controller":true},{"kind":"X","name":"y","controller":null}]}}`,
		`{"metadata":{"deletionTimestamp":null,"labels":null,"ownerReferences":null,"creationTimestamp":null}}`,
		`{"metadata":{"labels":{},"ownerReferences":[]},"spec":{"containers":[],"initContainers":[]},"status":{"containerStatuses":[],"initContainerStatuses":[]}}`,
		`{"metadata":{"name":"esc\u00e9\"q\\b\n","namespace":"\u2603","labels":{"k\u0041":"v\t"}}}`,
		`{"metadata":{"name":"na\u006de"}}`,
		`{"spec":{"nodeName":"n","containers":[{"name":"a","image":"x"},{"name":"b"}],"initContainers":[{"name":"init"}]},"status":{"phase":"Pending","reason":"Evicted","podIP":"10.0.0.1","initContainerStatuses":[{"name":"init","ready":false,"restartCount":3,"state":{"terminated":{"reason":"Error","exitCode":1}}}],"containerStatuses":[{"name":"a","ready":true,"restartCount":2147483647,"state":{"waiting":{"reason":"CrashLoopBackOff","message":"m"}}},{"name":"b","state":{"running":{"startedAt":"2026-11-18T10:00:01Z"},"waiting":null,"terminated":null}}]}}`,
		`{"status":{"containerStatuses":[{"state":{"terminated":{"exitCode":-1,"reason":""}}}]}}`,
		`  {"metadata" : { "name" : "spaced" } , "kind" : "Pod" , "extra" : [ 1 , { "a" : [ ] } , "x" , true , null , -1.5e3 ] }  `,
		`{"metadata":{"name":"dup","name":"dup2","labels":{"a":"1"},"labels":{"b":"2"}}}`,
		`{"status":{"containerStatuses":[{"name":"a"}],"containerStatuses":[{"name":"b"},{"name":"c"}]}}`,
		`{"spec":{"containers":[{"name":"x"}],"containers":null}}`,
		// Invalid UTF-8 in a key or a value reads as U+FFFD.
		"{\"metadata\":{\"labels\":{\"a\xff\":\"1\xfe\xff\",\"b\xc3\":\"\\u00e9\"}}}",
		// encoding/json decodes a key given twice into what the first left.
		`{"status":{"containerStatuses":[{"name":"0"}],"containerStatuses":[{}]}}`,
		`{"metadata":{"ownerReferences":[{"kind":"A","controller":true},{"kind":"B"}],"ownerReferences":[{"name":"n"}]}}`,
		// Of the wrong type: left out, and reported.
		`{"status":{"containerStatuses":[{"restartCount":"many","name":"a"}]}}`,
		`{"status":{"containerStatuses":[{"restartCount":1.5}]}}`,
		`{"status":{"containerStatuses":[{"restartCount":4294967296}]}}`,
		`{"status":{"containerStatuses":[{"ready":"yes"}]}}`,
		`{"spec":{"containers":"app"}}`,
		`{"spec":"x","metadata":{"name":"still"}}`,
		`{"metadata":{"labels":{"a":1,"b":"2"}}}`,
		`{"metadata":{"name":7,"namespace":"n"}}`,
		`{"metadata":{"ownerReferences":[{"controller":"yes","kind":"K"}]}}`,
		`{"status":{"containerStatuses":[{"state":{"waiting":"no"}}]}}`,
	} {
		out = append(out, []byte(s))
	}
	return out
}

// decodePod fills a pod as json.Unmarshal does, and fails as it does on a
// value of the wrong type.
func TestDecodePodMatchesEncodingJSON(t *testing.T) {
	for _, raw := range podCases(t) {
		var want, got pod
		wantErr := json.Unmarshal(raw, &want)
		gotErr := decodePod(raw, &got)
		var te *json.UnmarshalTypeError
		switch {
		case wantErr == nil && gotErr != nil:
			t.Errorf("%s: %v", raw, gotErr)
		case errors.As(wantErr, &te) && !errors.As(gotErr, &te):
			t.Errorf("%s: %v, want a type error (%v)", raw, gotErr, wantErr)
		case wantErr != nil && !errors.As(wantErr, &te):
			t.Errorf("%s: encoding/json failed: %v", raw, wantErr)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", raw, got, want)
		}
		if wantErr == nil {
			checkStream(t, raw, &want)
		}
	}
}

// checkStream reads raw as a list or watch body gives it, a byte at a
// time, and checks the pod read is want.
func checkStream(t *testing.T, raw []byte, want *pod) {
	t.Helper()
	var got pod
	r := newStream(iotest.OneByteReader(bytes.NewReader(raw)))
	if err := readPod(r, &got); err != nil || !reflect.DeepEqual(&got, want) {
		t.Errorf("%q read as it comes: %v\n got %+v\nwant %+v", raw, err, got, *want)
	}
}

// Broken JSON fails, never panics nor loops.
func TestDecodePodBroken(t *testing.T) {
	for _, s := range []string{``, `{`, `{"metadata":`, `{"metadata":{"name":"a}}`, `{"a" 1}`, `{"a":1,}`, `[`, `{"spec":{"containers":[{"name":"a"},]}}`, `{"metadata":{"creationTimestamp":"yesterday"}}`, `{} x`, `{"a":1 "b":2}`} {
		var p pod
		if err := decodePod([]byte(s), &p); err == nil {
			t.Errorf("%q: no error", s)
		}
	}
}

// decodeList reads a list's metadata and hands each item over, counting
// those of the wrong type, and refuses an item past maxObject, a body that
// is not a list or is cut short.
func TestDecodeList(t *testing.T) {
	body := []byte(`{"kind":"PodList","metadata":{"resourceVersion":"42","continue":"c1","remainingItemCount":3},"items":[{"metadata":{"name":"a"}},{"status":{"containerStatuses":[{"restartCount":"x"}]}},{"metadata":{"name":"c"}}]}`)
	var meta listMeta
	var names []string
	// One byte at a time: the reader reads more as it needs it.
	skipped, err := decodeList(iotest.OneByteReader(bytes.NewReader(body)), &meta, func(r *jr) error {
		var p pod
		if err := readPod(r, &p); err != nil {
			return err
		}
		names = append(names, p.Metadata.Name)
		return nil
	})
	if err != nil || skipped != 1 || meta.ResourceVersion != "42" || meta.Continue != "c1" || strings.Join(names, ",") != "a,c" {
		t.Errorf("decodeList = %d, %v, %+v, %v", skipped, err, meta, names)
	}
	none := func(r *jr) error { r.skip(); return nil }
	big := `{"items":[{"metadata":{"name":"` + strings.Repeat("x", maxObject) + `"}}]}`
	for _, tc := range []struct{ body, want string }{
		{big, "larger than"},
		{`{"items":[{"a":1}`, "cut short"},
		{`{"items":[{"a":"x`, "cut short"},
		{`null`, "not a list"},
		{`[1]`, "not a list"},
		{``, "not a list"},
		{`{"items":3}`, "not a list"},
		{`{"metadata":{"resourceVersion":5}}`, "not a list"},
		{`{"items":[{"a":1} {"b":2}]}`, "want a comma"},
	} {
		if _, err := decodeList(strings.NewReader(tc.body), &meta, none); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%.40q: %v, want %q", tc.body, err, tc.want)
		}
	}
	if n, err := decodeList(strings.NewReader(`{"items":null,"metadata":{"resourceVersion":"1"}}`), &meta, none); err != nil || n != 0 {
		t.Errorf("items null: %d, %v", n, err)
	}
	stop := errors.New("stop")
	if _, err := decodeList(strings.NewReader(`{"items":[{},{}]}`), &meta, func(*jr) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("an item's error: %v", err)
	}
}

// A watch's events are read one at a time, each object's bytes as sent;
// the end of the stream is io.ErrUnexpectedEOF, as the watch takes it.
func TestNextEvent(t *testing.T) {
	stream := `{"type":"ADDED","object":{"metadata":{"name":"a"}}}
{"object": {"x":[1,2]} ,"type":"BOOKMARK","extra":1}
{"type":"ERROR","object":{"code":410}}
`
	pods := resources()[2].decode
	r := newStream(iotest.HalfReader(strings.NewReader(stream)))
	var got []string
	for {
		ev, err := r.nextEvent(pods)
		if err != nil {
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("end: %v", err)
			}
			break
		}
		if ev.decoded {
			got = append(got, fmt.Sprintf("%s %s %v", ev.typ, ev.key, ev.err))
			continue
		}
		got = append(got, ev.typ+" "+string(ev.object))
	}
	want := []string{`ADDED /a <nil>`, `BOOKMARK {"x":[1,2]}`, `ERROR {"code":410}`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("events = %q", got)
	}
	r = newStream(strings.NewReader(`{"type":"ADDED","object":{"metadata":{"name":"` + strings.Repeat("x", maxObject) + `"}}}`))
	if _, err := r.nextEvent(pods); !errors.Is(err, errTooLarge) {
		t.Errorf("an oversize event: %v", err)
	}
	r = newStream(strings.NewReader(`{"type":7}`))
	if _, err := r.nextEvent(pods); err == nil {
		t.Error("a type that is not a string: no error")
	}
	// Another kind is read with encoding/json, from its bytes, in the
	// middle of the event: one of the wrong type is the event's too.
	nodes := resources()[0].decode
	r = newStream(iotest.HalfReader(strings.NewReader(`{"type":"ADDED","object":{"metadata":{"name":"pi-1"}},"x":1}
{"type":"MODIFIED","object":{"metadata":{"name":7}}}
{"type":"DELETED","object":{"metadata":{"name":"pi-2"}}}`)))
	got = nil
	for {
		ev, err := r.nextEvent(nodes)
		if err != nil {
			break
		}
		got = append(got, fmt.Sprintf("%s %s %t", ev.typ, ev.key, ev.err != nil))
	}
	if want := []string{"ADDED pi-1 false", "MODIFIED  true", "DELETED pi-2 false"}; !reflect.DeepEqual(got, want) {
		t.Errorf("node events = %q", got)
	}
	// A pod of the wrong type is the event's, not the stream's: the watch
	// goes on.
	r = newStream(strings.NewReader(`{"type":"MODIFIED","object":{"metadata":{"name":7}}}{"type":"DELETED","object":{"metadata":{"name":"b","namespace":"n"}}}`))
	ev, err := r.nextEvent(pods)
	var te *json.UnmarshalTypeError
	if err != nil || !ev.decoded || !errors.As(ev.err, &te) {
		t.Errorf("a pod of the wrong type: %+v, %v", ev, err)
	}
	if ev, err := r.nextEvent(pods); err != nil || ev.key != "n/b" || ev.err != nil {
		t.Errorf("the next event: %+v, %v", ev, err)
	}
}

// jsonNames are the keys the structs decodePod fills take.
var jsonNames = func() []string {
	var out []string
	var walk func(reflect.Type)
	seen := map[reflect.Type]bool{}
	walk = func(t reflect.Type) {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Map {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct || seen[t] {
			return
		}
		seen[t] = true
		for i := range t.NumField() {
			f := t.Field(i)
			if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" {
				out = append(out, name)
			}
			walk(f.Type)
		}
	}
	walk(reflect.TypeFor[pod]())
	return out
}()

// foldedKey reports whether raw has a key encoding/json would take for a
// field in another case, which decodePod does not.
func foldedKey(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if k, ok := tok.(string); ok {
			for _, n := range jsonNames {
				if k != n && strings.EqualFold(k, n) {
					return true
				}
			}
		}
	}
}

func FuzzDecodePod(f *testing.F) {
	for _, raw := range podCases(f) {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var want, got pod
		wantErr := json.Unmarshal(raw, &want)
		gotErr := decodePod(raw, &got)
		if wantErr != nil || foldedKey(raw) {
			return
		}
		if gotErr != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: %v\n got %+v\nwant %+v", raw, gotErr, got, want)
		}
		checkStream(t, raw, &want)
	})
}

// A list of the pods kubemock makes reads the same through decodePod as
// through encoding/json.
func TestDecodeListPodsMatchReflect(t *testing.T) {
	items := make([]any, 50)
	for i := range items {
		items[i] = kubemock.BigPod(fmt.Sprintf("ns-%d", i%3), fmt.Sprintf("app-%d", i), "node-1", i)
	}
	body, _ := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": "5"}, "items": items})
	reflectPod := decodeAs(
		func(p *pod) *objectMeta { return &p.Metadata },
		func(p *pod) string { return nsName(&p.Metadata) },
		func(p *pod) any { return podOf(p) })
	var want, got []any
	var meta listMeta
	if _, err := decodeList(bytes.NewReader(body), &meta, func(r *jr) error {
		raw := r.item()
		k1, rv1, v1, err1 := reflectPod(&jr{b: raw})
		k2, rv2, v2, err2 := resources()[2].decode(&jr{b: raw})
		if err1 != nil || err2 != nil || k1 != k2 || rv1 != rv2 {
			t.Errorf("%s %s / %s %s: %v %v", k1, rv1, k2, rv2, err1, err2)
		}
		want, got = append(want, v1), append(got, v2)
		return nil
	}); err != nil || len(got) != 50 {
		t.Fatal(len(got), err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Error("decodePod's pods differ from encoding/json's")
	}
}
