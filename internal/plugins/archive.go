// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The plugins archive (plugin-ecosystem.md §5, "P5: the plugins archive"):
// the official plugins a release does not build into the binary, as
// hearth-plugins_<version>.tar.gz next to its archives. A hub reads it from
// its plugins dir (--plugins-bundle, by default <data-dir>/plugins-bundle or
// the directory of the hearth executable); nothing extracts it. The binary
// pins the archive: its bundle's index lists every official plugin of the
// release with its module's SHA-256, and its release file names the release.
// So the archive holds bytes, never metadata: an archive of another release,
// a module that differs from its pin, a file the binary does not pin, a path
// that is not a plain file name, or anything but a regular file (a symlink,
// a link, a directory) is refused, the whole archive at once.

const (
	// BundleReleaseFile names the release a bundle, and the archive that
	// goes with it, were built for: in the bundle the binary embeds, and at
	// the archive's root.
	BundleReleaseFile = "release"
	// ArchiveDirName is the plugins dir under a hub's data dir, where
	// install.sh puts the archive.
	ArchiveDirName = "plugins-bundle"
	// archiveMaxUnpacked caps all the bytes an archive unpacks to.
	archiveMaxUnpacked = 512 << 20
	// maxRelease caps the release file.
	maxRelease = 128
)

// ErrNotAvailableOffline is an official plugin the release ships in its
// plugins archive, which this hub does not have (or refused).
var ErrNotAvailableOffline = errors.New("not available offline: install the plugins archive")

// ErrArchiveRefused is a plugins archive refused as a whole.
var ErrArchiveRefused = errors.New("the plugins archive is refused")

// ArchiveName is the file name of release's plugins archive:
// hearth-plugins_<version>.tar.gz, the version without its v.
func ArchiveName(release string) string {
	return "hearth-plugins_" + strings.TrimPrefix(release, "v") + ".tar.gz"
}

// WriteArchive writes the plugins archive of release to w: its release file,
// then each module of modules (by file name, <name>.wasm) in name order.
// Nothing in it depends on the time or the host, so the same modules give the
// same bytes, which the release workflow's sign job rebuilds and compares.
func WriteArchive(w io.Writer, release string, modules map[string][]byte) error {
	zw, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(zw)
	put := func(name string, b []byte) error {
		h := &tar.Header{
			Typeflag: tar.TypeReg, Name: name, Size: int64(len(b)), Mode: 0o644,
			ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR,
		}
		if err := tw.WriteHeader(h); err != nil {
			return fmt.Errorf("archive %s: %w", name, err)
		}
		_, err := tw.Write(b)
		return err
	}
	if err := put(BundleReleaseFile, []byte(release+"\n")); err != nil {
		return err
	}
	names := make([]string, 0, len(modules))
	for n := range modules {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		if err := put(n, modules[n]); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}

// readArchive reads the plugins archive r for release, whose modules must be
// the files of pins (file name to SHA-256), and returns the files it holds,
// by name to SHA-256. Every file is read and checked.
func readArchive(r io.Reader, release string, pins map[string]string) (map[string]string, error) {
	refuse := func(format string, a ...any) (map[string]string, error) {
		return nil, fmt.Errorf("%w: %s", ErrArchiveRefused, fmt.Sprintf(format, a...))
	}
	if release == "" {
		return refuse("this hub's binary pins no plugins archive")
	}
	zr, err := gzip.NewReader(r)
	if err != nil {
		return refuse("not a gzip file: %v", err)
	}
	tr := tar.NewReader(zr)
	found := map[string]string{}
	var total int64
	seenRelease := false
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return refuse("not a tar file: %v", err)
		}
		name := h.Name
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || !fs.ValidPath(name) {
			return refuse("%q is not a plain file name", name)
		}
		if h.Typeflag != tar.TypeReg {
			return refuse("%s is not a regular file (a link, a directory or a device)", name)
		}
		if _, dup := found[name]; dup || (name == BundleReleaseFile && seenRelease) {
			return refuse("%s is in it twice", name)
		}
		if name == BundleReleaseFile {
			b, err := io.ReadAll(io.LimitReader(tr, maxRelease+1))
			if err != nil {
				return refuse("read %s: %v", name, err)
			}
			if len(b) > maxRelease {
				return refuse("%s is too long", name)
			}
			if got := strings.TrimSpace(string(b)); got != release {
				return refuse("it is of release %s, this hub is of release %s", got, release)
			}
			seenRelease = true
			continue
		}
		want, ok := pins[name]
		if !ok {
			return refuse("%s is not a module this hub's binary pins", name)
		}
		if h.Size > MaxProgramSize {
			return refuse("%s is larger than %d bytes", name, MaxProgramSize)
		}
		if total += h.Size; total > archiveMaxUnpacked {
			return refuse("it unpacks to more than %d bytes", archiveMaxUnpacked)
		}
		var buf bytes.Buffer
		if _, err := io.Copy(&buf, io.LimitReader(tr, MaxProgramSize+1)); err != nil {
			return refuse("read %s: %v", name, err)
		}
		if got := sha256Hex(buf.Bytes()); got != want {
			return refuse("%s has SHA-256 %s, this hub's binary pins %s", name, got, want)
		}
		found[name] = want
	}
	if !seenRelease {
		return refuse("it has no %s file", BundleReleaseFile)
	}
	return found, nil
}

// archiveState is what a bundle last read of its archive: the file, as it
// was then, and what it held or why it was refused.
type archiveState struct {
	path  string
	fi    os.FileInfo
	found map[string]string
	err   error
}

// archivePath is the plugins archive of release among the bundle's
// candidates: a file is taken as it is, a directory holds ArchiveName.
func (b *Bundle) archivePath(release string) (string, os.FileInfo, error) {
	for _, c := range b.archives {
		fi, err := os.Stat(c)
		if err != nil {
			continue
		}
		p := c
		if fi.IsDir() {
			p = filepath.Join(c, ArchiveName(release))
			if fi, err = os.Stat(p); err != nil {
				continue
			}
		}
		if !fi.Mode().IsRegular() {
			return "", nil, fmt.Errorf("%w: %s is not a regular file", ErrArchiveRefused, p)
		}
		return p, fi, nil
	}
	where := "no plugins dir"
	if len(b.archives) > 0 {
		where = strings.Join(b.archives, " or ")
	}
	return "", nil, fmt.Errorf("%w: no %s in %s", ErrNotAvailableOffline, ArchiveName(release), where)
}

// archive is what the bundle's archive holds, read again only once the file
// changed: by name to SHA-256.
func (b *Bundle) archive() (map[string]string, error) {
	release, pins, err := b.archivePins()
	if err != nil {
		return nil, err
	}
	p, fi, err := b.archivePath(release)
	if err != nil {
		return nil, err
	}
	b.amu.Lock()
	defer b.amu.Unlock()
	if s := b.astate; s != nil && s.path == p && os.SameFile(s.fi, fi) && s.fi.Size() == fi.Size() && s.fi.ModTime().Equal(fi.ModTime()) {
		return s.found, s.err
	}
	found, err := readArchiveFile(p, release, pins)
	if err != nil {
		err = fmt.Errorf("%s: %w", p, err)
	}
	b.astate = &archiveState{path: p, fi: fi, found: found, err: err}
	return found, err
}

// archiveModule reads the module file of the archive. The archive as a whole
// is checked once per change of the file (archive); the module read here is
// checked again against its pin, so a file swapped since is still refused.
func (b *Bundle) archiveModule(file string) ([]byte, error) {
	release, pins, err := b.archivePins()
	if err != nil {
		return nil, err
	}
	found, err := b.archive()
	if err != nil {
		return nil, err
	}
	p, _, err := b.archivePath(release)
	if err != nil {
		return nil, err
	}
	if _, ok := found[file]; !ok {
		return nil, fmt.Errorf("%w: %s holds no %s", ErrNotAvailableOffline, p, file)
	}
	mod, err := readArchiveEntry(p, file, pins[file])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return mod, nil
}

// readArchiveEntry reads the module file from the archive at p, which must
// have SHA-256 want.
func readArchiveEntry(p, file, want string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("%w: not a gzip file: %w", ErrArchiveRefused, err)
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: it holds no %s", ErrArchiveRefused, file)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: not a tar file: %w", ErrArchiveRefused, err)
		}
		if h.Name != file || h.Typeflag != tar.TypeReg {
			continue
		}
		mod, err := io.ReadAll(io.LimitReader(tr, MaxProgramSize+1))
		if err != nil {
			return nil, fmt.Errorf("%w: read %s: %w", ErrArchiveRefused, file, err)
		}
		if got := sha256Hex(mod); got != want {
			return nil, fmt.Errorf("%w: %s has SHA-256 %s, this hub's binary pins %s", ErrArchiveRefused, file, got, want)
		}
		return mod, nil
	}
}

// runningPrefix starts the marker a hub writes in its plugins dir naming the
// release it runs: .running-<release>. An agent upgrading the device keeps
// that release's archive while the hub has not restarted (#493).
const runningPrefix = ".running-"

// MarkRunning records, in the plugins dir dir, that a hub of release runs
// from it, replacing any earlier marker. A dir that does not exist holds no
// archive to keep, and gets no marker.
func MarkRunning(dir, release string) error {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) || release == "" {
		return nil
	}
	name := runningPrefix + strings.TrimPrefix(release, "v")
	if !fs.ValidPath(name) || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("mark the running release: %q is not a release", release)
	}
	tmp, err := os.CreateTemp(dir, ".running.tmp-*")
	if err != nil {
		return fmt.Errorf("mark the running release: %w", err)
	}
	_ = tmp.Close()
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("mark the running release: %w", err)
	}
	old, _ := filepath.Glob(filepath.Join(dir, runningPrefix+"*"))
	for _, p := range old {
		if filepath.Base(p) != name {
			_ = os.Remove(p)
		}
	}
	return nil
}

// RunningArchives are the archive names of the releases the markers in dir
// say a hub runs.
func RunningArchives(dir string) []string {
	marks, _ := filepath.Glob(filepath.Join(dir, runningPrefix+"*"))
	var out []string
	for _, m := range marks {
		out = append(out, ArchiveName(strings.TrimPrefix(filepath.Base(m), runningPrefix)))
	}
	return out
}

// ArchiveAccepted starts the line `hearth plugin check-archive` prints on
// stdout for an archive it accepts. The upgrading agent requires it, not only
// a zero exit status: a binary without the command prints its help and exits
// 0.
const ArchiveAccepted = "hearth: plugins archive accepted"

// CheckArchive reads the plugins archive at p as a hub with the bundle would,
// and also refuses one that lacks a module the bundle pins: an agent
// upgrading a hub's device asks the new binary this before it installs the
// archive (`hearth plugin check-archive`). It returns the release the archive
// is of and how many modules it holds.
func (b *Bundle) CheckArchive(p string) (string, int, error) {
	release, pins, err := b.archivePins()
	if err != nil {
		return "", 0, err
	}
	found, err := readArchiveFile(p, release, pins)
	if err != nil {
		return "", 0, err
	}
	for f := range pins {
		if _, ok := found[f]; !ok {
			return "", 0, fmt.Errorf("%w: it holds no %s, which this binary pins", ErrArchiveRefused, f)
		}
	}
	return release, len(found), nil
}

func readArchiveFile(p, release string, pins map[string]string) (map[string]string, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readArchive(f, release, pins)
}

// archivePins are the release the bundle was built for and the modules it
// pins that are not built in, by file name: those its archive holds.
func (b *Bundle) archivePins() (string, map[string]string, error) {
	idx, err := b.Index()
	if err != nil {
		return "", nil, err
	}
	pins := map[string]string{}
	if idx != nil {
		for _, e := range idx.Plugins {
			if !b.embedded(e) {
				pins[e.URL] = e.SHA256
			}
		}
	}
	raw, err := fs.ReadFile(b.fsys, BundleReleaseFile)
	if err != nil || len(pins) == 0 {
		return "", nil, fmt.Errorf("%w: this hub's binary pins no plugins archive", ErrNotAvailableOffline)
	}
	return strings.TrimSpace(string(raw)), pins, nil
}

// embedded reports whether e's module is built into the binary.
func (b *Bundle) embedded(e IndexEntry) bool {
	if !fs.ValidPath(e.URL + ".gz") {
		return false
	}
	_, err := fs.Stat(b.fsys, e.URL+".gz")
	return err == nil
}
