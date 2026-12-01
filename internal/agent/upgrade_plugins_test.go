// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/plugins"
	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
	"github.com/gvart/hearth/internal/release"
)

// The fake new binary accepts a plugins archive holding pinnedMark and
// refuses any other, as `hearth plugin check-archive` checks the pins.
const pinnedMark = "PINNED"

// fakePinningRelease is a release archive whose hearth is a script printing
// version, and answering `plugin check-archive FILE` as a binary pinning
// archives that hold pinnedMark would; and its SHA-256.
func fakePinningRelease(t *testing.T, version string) ([]byte, string) {
	t.Helper()
	script := []byte("#!/bin/sh\n" +
		"if [ \"$1\" = plugin ] && [ \"$2\" = check-archive ]; then\n" +
		"  grep -q " + pinnedMark + " \"$3\" && { echo 'hearth: plugins archive accepted: release 1.2.3, 2 modules'; exit 0; }\n" +
		"  echo 'the plugins archive is refused: zz.wasm has SHA-256 0000, this binary pins 1111' >&2; exit 1\n" +
		"fi\n" +
		"echo 'hearth " + version + "'\n")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "hearth", Mode: 0o755, Size: int64(len(script)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(script); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), sha256Hex(buf.Bytes())
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// pluginsRelease is a fake release of v1.2.3 with a plugins archive.
type pluginsRelease struct {
	plugins []byte // the plugins archive served
	// listed is the SHA-256 checksums.txt gives the plugins archive: "" for
	// that of plugins, "-" for no line at all.
	listed string
	// missing serves a 404 for the plugins archive.
	missing bool
	// handler, if set, serves the plugins archive.
	handler http.HandlerFunc
	// oldBinary makes the new binary one without `plugin check-archive`,
	// which exits 0 for any arguments.
	oldBinary bool
}

const pluginsVersion = "v1.2.3"

// serve serves r, and returns its base URL.
func (r pluginsRelease) serve(t *testing.T) string {
	t.Helper()
	bin, binSum := fakePinningRelease(t, pluginsVersion)
	if r.oldBinary {
		bin, binSum = fakeRelease(t, "hearth", pluginsVersion)
	}
	pname := "hearth-plugins_" + strings.TrimPrefix(pluginsVersion, "v") + ".tar.gz"
	sums := binSum + "  " + assetName(pluginsVersion, testTarget) + "\n"
	switch r.listed {
	case "-":
	case "":
		sums += sha256Hex(r.plugins) + "  " + pname + "\n"
	default:
		sums += r.listed + "  " + pname + "\n"
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/" + pluginsVersion + "/checksums.txt":
			_, _ = w.Write([]byte(sums))
		case "/" + pluginsVersion + "/checksums.txt.sig":
			_, _ = w.Write(release.Sign(testReleaseKey, []byte(sums)))
		case "/" + pluginsVersion + "/" + assetName(pluginsVersion, testTarget):
			_, _ = w.Write(bin)
		case "/" + pluginsVersion + "/" + pname:
			switch {
			case r.handler != nil:
				r.handler(w, req)
			case r.missing:
				http.NotFound(w, req)
			default:
				_, _ = w.Write(r.plugins)
			}
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// hubUpgrader is a test upgrader on a device whose hub data dir holds hub
// (a file marking a hub: "join", "cluster/node.crt", or "" for none), its
// plugins dir the archives of v1.0.0 (the running release) and v0.9.0.
func hubUpgrader(t *testing.T, base, hub string) (*upgrader, string, string) {
	t.Helper()
	u, exe := testUpgrader(t, base)
	u.hubDir = t.TempDir()
	if hub != "" {
		p := filepath.Join(u.hubDir, hub)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(u.hubDir, "plugins-bundle")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{"1.0.0", "0.9.0"} {
			if err := os.WriteFile(filepath.Join(dir, "hearth-plugins_"+v+".tar.gz"), []byte("old "+v), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return u, exe, filepath.Join(u.hubDir, "plugins-bundle")
}

// pluginsDir lists the hub's plugins dir; nil if there is none.
func pluginsDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// TestUpgradePluginsArchive: on a device with a hub, the upgrade installs the
// new release's plugins archive, checked against the signed checksums.txt
// and by the new binary, before the binary; any failure leaves the old
// binary and the old archives as they were, and no partial file. A pure
// agent never fetches it.
func TestUpgradePluginsArchive(t *testing.T) {
	t.Parallel()
	good := []byte("hearth plugins archive " + pinnedMark)
	const newName, oldName, olderName = "hearth-plugins_1.2.3.tar.gz", "hearth-plugins_1.0.0.tar.gz", "hearth-plugins_0.9.0.tar.gz"
	tests := []struct {
		name    string
		rel     pluginsRelease
		hub     string
		setup   func(u *upgrader)
		wantErr string   // "" for an upgrade that goes through
		wantDir []string // the plugins dir afterwards
	}{
		{
			name: "hub (joined): fetched, checked, installed", rel: pluginsRelease{plugins: good}, hub: "cluster/node.crt",
			wantDir: []string{oldName, newName}, // another release's is pruned, the running one's kept
		},
		{
			name: "hub (join pending): fetched, checked, installed", rel: pluginsRelease{plugins: good}, hub: "join",
			wantDir: []string{oldName, newName},
		},
		{
			name: "hub: a SHA-256 that differs from checksums.txt", hub: "join",
			rel:     pluginsRelease{plugins: good, listed: strings.Repeat("0", 64)},
			wantErr: "checksum mismatch", wantDir: []string{olderName, oldName},
		},
		{
			name: "hub: the new binary refuses the archive", hub: "join",
			rel:     pluginsRelease{plugins: []byte("tampered, though checksums.txt lists it")},
			wantErr: "the new binary refuses it", wantDir: []string{olderName, oldName},
		},
		{
			name: "hub: a new binary that cannot check the archive", hub: "join",
			rel:     pluginsRelease{plugins: good, oldBinary: true},
			wantErr: "cannot check a plugins archive", wantDir: []string{olderName, oldName},
		},
		{
			name: "hub: the archive listed but missing", hub: "join",
			rel:     pluginsRelease{plugins: good, missing: true},
			wantErr: "404", wantDir: []string{olderName, oldName},
		},
		{
			name: "hub: the archive too large", hub: "join", rel: pluginsRelease{plugins: append(bytes.Repeat([]byte("x"), 4096), good...)},
			setup:   func(u *upgrader) { u.maxArchive = 2048 },
			wantErr: "larger than", wantDir: []string{olderName, oldName},
		},
		{
			name: "hub: the binary does not go in, the archive comes out again", hub: "join", rel: pluginsRelease{plugins: good},
			setup: func(u *upgrader) {
				u.ops = osFileOps("linux")
				u.ops.rename = func(string, string) error { return errors.New("rename refused") }
			},
			wantErr: "rename refused", wantDir: []string{olderName, oldName},
		},
		{
			name: "hub: a release that ships no archive", hub: "join", rel: pluginsRelease{listed: "-", missing: true},
			wantDir: []string{olderName, oldName},
		},
		{
			name: "pure agent: never fetched", rel: pluginsRelease{plugins: good, missing: true},
		},
		{
			name: "no hub data dir: never fetched", rel: pluginsRelease{plugins: good, missing: true},
			setup: func(u *upgrader) { u.hubDir = "" },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u, exe, dir := hubUpgrader(t, tt.rel.serve(t), tt.hub)
			if tt.setup != nil {
				tt.setup(u)
			}
			res := u.upgrade(t.Context(), &agentv1.UpgradeRequest{Version: pluginsVersion})
			if tt.wantErr == "" {
				if !res.GetOk() || res.GetVersion() != pluginsVersion {
					t.Fatalf("upgrade = %v, want ok", res)
				}
				if got := readFile(t, exe); !strings.Contains(got, "hearth "+pluginsVersion) {
					t.Errorf("executable = %q, want the new binary", got)
				}
			} else {
				if res.GetOk() || !strings.Contains(res.GetError(), tt.wantErr) {
					t.Fatalf("upgrade = %v, want an error with %q", res, tt.wantErr)
				}
				if got := readFile(t, exe); got != "old" {
					t.Errorf("executable = %q, want the old binary", got)
				}
				if _, ok := readPending(t, u.dataDir); ok {
					t.Error("an upgrade marker is left")
				}
			}
			if l := leftovers(t, exe); len(l) != 0 {
				t.Errorf("files left next to the binary: %v", l)
			}
			got := pluginsDir(t, dir)
			slices.Sort(got)
			want := slices.Sorted(slices.Values(tt.wantDir))
			if !slices.Equal(got, want) {
				t.Errorf("plugins dir = %v, want %v", got, want)
			}
			if slices.Contains(got, newName) {
				p := filepath.Join(dir, newName)
				if b := readFile(t, p); b != string(tt.rel.plugins) {
					t.Errorf("installed archive = %q", b)
				}
				if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o644 {
					t.Errorf("installed archive mode: %v, %v", fi.Mode(), err)
				}
			}
			if slices.Contains(got, oldName) && readFile(t, filepath.Join(dir, oldName)) != "old 1.0.0" {
				t.Error("the running release's archive changed")
			}
		})
	}
}

// TestUpgradePluginsArchiveAtomic: while the archive downloads, the hub's
// plugins dir never holds a file under the archive's name, and a download
// cut off leaves nothing behind.
func TestUpgradePluginsArchiveAtomic(t *testing.T) {
	t.Parallel()
	started, cut := make(chan []string, 1), make(chan struct{})
	var dir string
	rel := pluginsRelease{plugins: bytes.Repeat([]byte(pinnedMark), 1024)}
	rel.handler = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(rel.plugins[:len(rel.plugins)/2])
		w.(http.Flusher).Flush()
		started <- pluginsDir(t, dir)
		<-cut
		panic(http.ErrAbortHandler) // the connection drops mid-download
	}
	u, exe, d := hubUpgrader(t, rel.serve(t), "join")
	dir = d
	done := make(chan *agentv1.UpgradeResult, 1)
	go func() { done <- u.upgrade(t.Context(), &agentv1.UpgradeRequest{Version: pluginsVersion}) }()
	during := <-started
	if slices.Contains(during, "hearth-plugins_1.2.3.tar.gz") {
		t.Errorf("the archive is visible while it downloads: %v", during)
	}
	if !slices.ContainsFunc(during, func(n string) bool { return strings.HasSuffix(n, ".partial") }) {
		t.Errorf("no partial download in the plugins dir: %v", during)
	}
	close(cut)
	res := <-done
	if res.GetOk() {
		t.Fatalf("upgrade = %v, want a failure", res)
	}
	if got := readFile(t, exe); got != "old" {
		t.Errorf("executable = %q, want the old binary", got)
	}
	after := pluginsDir(t, dir)
	slices.Sort(after)
	if want := []string{"hearth-plugins_0.9.0.tar.gz", "hearth-plugins_1.0.0.tar.gz"}; !slices.Equal(after, want) {
		t.Errorf("plugins dir after a cut download = %v, want %v", after, want)
	}
}

// TestUpgradePluginsPrune: after an upgrade the plugins dir keeps the new
// release's archive, the running agent's, and the one the hub marked as
// running (a hub not restarted since an earlier upgrade); it drops other
// releases' archives and partial downloads over an hour old, and keeps a
// fresh one (another upgrade may be writing it).
func TestUpgradePluginsPrune(t *testing.T) {
	t.Parallel()
	u, _, dir := hubUpgrader(t, pluginsRelease{plugins: []byte("archive " + pinnedMark)}.serve(t), "join")
	// v1.0.0 runs as the agent; the hub still runs v0.9.0; v0.8.0 is stale.
	if err := os.WriteFile(filepath.Join(dir, "hearth-plugins_0.8.0.tar.gz"), []byte("old 0.8.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := plugins.MarkRunning(dir, "v0.9.0"); err != nil {
		t.Fatal(err)
	}
	stale, fresh := filepath.Join(dir, ".hearth-plugins-1.partial"), filepath.Join(dir, ".hearth-plugins-2.partial")
	for _, p := range []string{stale, fresh} {
		if err := os.WriteFile(p, []byte("part"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if res := u.upgrade(t.Context(), &agentv1.UpgradeRequest{Version: pluginsVersion}); !res.GetOk() {
		t.Fatalf("upgrade = %v", res)
	}
	got := pluginsDir(t, dir)
	slices.Sort(got)
	want := []string{".hearth-plugins-2.partial", ".running-0.9.0", "hearth-plugins_0.9.0.tar.gz", "hearth-plugins_1.0.0.tar.gz", "hearth-plugins_1.2.3.tar.gz"}
	if !slices.Equal(got, want) {
		t.Errorf("plugins dir = %v, want %v", got, want)
	}
}
