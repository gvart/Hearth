// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/gvart/hearth/plugins/kubernetes/kubemock"
)

// benchPods is the body of a list of n pods as kubemock.Populate makes
// them (about 3.9 KB of JSON each, managedFields included).
func benchPods(b *testing.B, n int) []byte {
	b.Helper()
	items := make([]any, n)
	for i := range n {
		items[i] = kubemock.BigPod(fmt.Sprintf("ns-%d", i%20), fmt.Sprintf("app-%05d", i), fmt.Sprintf("node-%d", i%3), i)
	}
	body, err := json.Marshal(map[string]any{"kind": "PodList", "apiVersion": "v1", "metadata": map[string]any{"resourceVersion": "9"}, "items": items})
	if err != nil {
		b.Fatal(err)
	}
	return body
}

// benchDecode decodes a list of 1,000 pods into the cache's entities with
// decode, as a first list does.
func benchDecode(b *testing.B, decode decoder) {
	body := benchPods(b, 1000)
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for b.Loop() {
		var meta listMeta
		n := 0
		if _, err := decodeList(bytes.NewReader(body), &meta, func(raw []byte) error {
			_, _, _, err := decode(raw)
			n++
			return err
		}); err != nil || n != 1000 || meta.ResourceVersion != "9" {
			b.Fatal(n, err)
		}
	}
}

// BenchmarkDecodePods decodes pods as the plugin does. Run it under the
// interpreter to see what a 32-bit hub pays: GOOS=wasip1 GOARCH=wasm go
// test -c, then any WASI runtime, with -test.bench=DecodePods.
func BenchmarkDecodePods(b *testing.B) { benchDecode(b, resources()[2].decode) }

// BenchmarkDecodePodsReflect decodes them with encoding/json instead, for
// comparison.
func BenchmarkDecodePodsReflect(b *testing.B) {
	benchDecode(b, decodeAs(
		func(p *pod) *objectMeta { return &p.Metadata },
		func(p *pod) string { return nsName(&p.Metadata) },
		func(p *pod) any { return podOf(p) }))
}
