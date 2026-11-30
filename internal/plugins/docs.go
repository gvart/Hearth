// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A plugin's docs (docs/plugins.md "README"): its README.md and the images
// it shows, from docs/, which the web UI renders on the plugin's page. They
// are part of the package, so its digest covers them: a README cannot
// change without the module's SHA-256 (or a drop-in's digest) changing.
//
//   - A WASM module carries them in a custom section, DocsSection, a zip of
//     README.md and docs/*, appended when it is packaged (`hearth plugin
//     pack`, or `task plugins:build` for the official plugins). Every source
//     (bundled, an index, a repo release) installs the module as it is, so
//     each master holds the docs with the module, and the runtime ignores
//     the section.
//   - A drop-in has them as files of its directory, which its digest covers
//     already.
//
// Docs are capped: README.md at most MaxReadmeSize, each image at most
// MaxDocImageSize, and at most MaxDocFiles files in all. An image is a PNG,
// JPEG, GIF or WebP, checked by its bytes, never SVG: it is served on the
// hub's own origin.

const (
	// DocsSection names the custom section of a module that holds its docs.
	DocsSection = "hearth.docs"
	// ReadmeFile is the README, at the package's root.
	ReadmeFile = "README.md"
	// DocsDir holds the images a README shows.
	DocsDir = "docs"

	// MaxReadmeSize caps README.md.
	MaxReadmeSize = 256 << 10
	// MaxDocImageSize caps each image.
	MaxDocImageSize = 1 << 20
	// MaxDocFiles caps the files, README.md with its images.
	MaxDocFiles = 16
)

// ErrNoDocs is a package without a README.
var ErrNoDocs = errors.New("the plugin has no README")

// ErrBadDocs is docs refused: too large, too many, or not a README and
// images.
var ErrBadDocs = errors.New("the plugin's docs are refused")

// Docs are a plugin's README and the images it may show, by path
// (docs/arch.png).
type Docs struct {
	Readme string
	Images map[string][]byte
}

// Paths are the images' paths, sorted.
func (d *Docs) Paths() []string {
	out := make([]string, 0, len(d.Images))
	for p := range d.Images {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// imageTypes are the types an image may be, as http.DetectContentType
// names them, by extension.
var imageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
}

// ImageType is the content type of the image at p, whose bytes are b: its
// extension's, if its bytes are that type.
func ImageType(p string, b []byte) (string, error) {
	want, ok := imageTypes[strings.ToLower(path.Ext(p))]
	if !ok {
		return "", fmt.Errorf("%s: an image is .png, .jpg, .gif or .webp: %w", p, ErrBadDocs)
	}
	if got := http.DetectContentType(b); got != want {
		return "", fmt.Errorf("%s: its bytes are %s, not %s: %w", p, got, want, ErrBadDocs)
	}
	return want, nil
}

// checkDocPath refuses a path that is not README.md or a file under docs/.
func checkDocPath(p string) error {
	if p == ReadmeFile {
		return nil
	}
	if !fs.ValidPath(p) || strings.ContainsRune(p, '\\') || !strings.HasPrefix(p, DocsDir+"/") {
		return fmt.Errorf("%q: docs are %s and images under %s/: %w", p, ReadmeFile, DocsDir, ErrBadDocs)
	}
	return nil
}

// newDocs checks files, by path, and makes them Docs: nil, ErrNoDocs
// without a README.
func newDocs(files map[string][]byte) (*Docs, error) {
	if len(files) > MaxDocFiles {
		return nil, fmt.Errorf("%d files: at most %d, %s with its images: %w", len(files), MaxDocFiles, ReadmeFile, ErrBadDocs)
	}
	readme, ok := files[ReadmeFile]
	if !ok {
		if len(files) > 0 {
			return nil, fmt.Errorf("images without a %s: %w", ReadmeFile, ErrBadDocs)
		}
		return nil, ErrNoDocs
	}
	d := &Docs{Images: map[string][]byte{}}
	for p, b := range files {
		if err := checkDocPath(p); err != nil {
			return nil, err
		}
		if p == ReadmeFile {
			continue
		}
		if len(b) > MaxDocImageSize {
			return nil, fmt.Errorf("%s: %d bytes, an image is at most %d KiB: %w", p, len(b), MaxDocImageSize>>10, ErrBadDocs)
		}
		if _, err := ImageType(p, b); err != nil {
			return nil, err
		}
		d.Images[p] = b
	}
	if len(readme) > MaxReadmeSize {
		return nil, fmt.Errorf("%s: %d bytes, at most %d KiB: %w", ReadmeFile, len(readme), MaxReadmeSize>>10, ErrBadDocs)
	}
	if !utf8.Valid(readme) {
		return nil, fmt.Errorf("%s: not UTF-8 text: %w", ReadmeFile, ErrBadDocs)
	}
	d.Readme = string(readme)
	return d, nil
}

// limitFor is the most a doc file at p may hold.
func limitFor(p string) int64 {
	if p == ReadmeFile {
		return MaxReadmeSize
	}
	return MaxDocImageSize
}

// ReadDocsDir reads the docs of the package in dir: its README.md and every
// file under docs/, each checked. ErrNoDocs without a README; a symlink, or
// a file too large, is refused.
func ReadDocsDir(dir string) (*Docs, error) {
	files := map[string][]byte{}
	add := func(p, rel string) error {
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s: not a regular file (a symlink?): %w", rel, ErrBadDocs)
		}
		if len(files) >= MaxDocFiles {
			return fmt.Errorf("at most %d files, %s with its images: %w", MaxDocFiles, ReadmeFile, ErrBadDocs)
		}
		if fi.Size() > limitFor(rel) {
			return fmt.Errorf("%s: %d bytes, at most %d KiB: %w", rel, fi.Size(), limitFor(rel)>>10, ErrBadDocs)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[rel] = b
		return nil
	}
	if err := add(filepath.Join(dir, ReadmeFile), ReadmeFile); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNoDocs
		}
		return nil, err
	}
	root := filepath.Join(dir, DocsDir)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if errors.Is(werr, fs.ErrNotExist) && p == root {
			return fs.SkipDir
		}
		if werr != nil {
			return werr
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s: a symlink: %w", p, ErrBadDocs)
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		return add(p, filepath.ToSlash(rel))
	})
	if err != nil {
		return nil, err
	}
	return newDocs(files)
}

// zipEpoch is every packed file's time: the same docs pack to the same
// bytes, so an official build stays reproducible.
var zipEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// PackDocs returns module with d in its DocsSection, replacing one it had.
func PackDocs(module []byte, d *Docs) ([]byte, error) {
	bare, _, err := splitDocs(module)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name string, b []byte) error {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: zipEpoch})
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	}
	if err := write(ReadmeFile, []byte(d.Readme)); err != nil {
		return nil, err
	}
	for _, p := range d.Paths() {
		if err := write(p, d.Images[p]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	// Checked as a hub would read it.
	if _, err := unzipDocs(buf.Bytes()); err != nil {
		return nil, err
	}
	var sec []byte
	sec = appendULEB(sec, len(DocsSection))
	sec = append(sec, DocsSection...)
	sec = append(sec, buf.Bytes()...)
	out := slices.Clip(bare)
	out = append(out, 0) // a custom section
	out = appendULEB(out, len(sec))
	return append(out, sec...), nil
}

// ModuleDocs are the docs in module's DocsSection, checked: ErrNoDocs
// without one.
func ModuleDocs(module []byte) (*Docs, error) {
	_, payload, err := splitDocs(module)
	if err != nil {
		return nil, err
	}
	if payload == nil {
		return nil, ErrNoDocs
	}
	return unzipDocs(payload)
}

// unzipDocs reads and checks the zip of a DocsSection, never trusting the
// sizes its headers claim.
func unzipDocs(payload []byte) (*Docs, error) {
	zr, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return nil, fmt.Errorf("the module's docs: %w: %w", err, ErrBadDocs)
	}
	if len(zr.File) > MaxDocFiles {
		return nil, fmt.Errorf("%d files: at most %d: %w", len(zr.File), MaxDocFiles, ErrBadDocs)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		if err := checkDocPath(f.Name); err != nil {
			return nil, err
		}
		if _, dup := files[f.Name]; dup {
			return nil, fmt.Errorf("%s: twice: %w", f.Name, ErrBadDocs)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("%s: %w: %w", f.Name, err, ErrBadDocs)
		}
		limit := limitFor(f.Name)
		b, err := io.ReadAll(io.LimitReader(rc, limit+1))
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w: %w", f.Name, err, ErrBadDocs)
		}
		if int64(len(b)) > limit {
			return nil, fmt.Errorf("%s: at most %d KiB: %w", f.Name, limit>>10, ErrBadDocs)
		}
		files[f.Name] = b
	}
	return newDocs(files)
}

// splitDocs walks module's sections: the module without its DocsSection,
// and that section's payload (nil without one). More than one is refused.
func splitDocs(module []byte) (bare, payload []byte, err error) {
	if len(module) < 8 || !bytes.HasPrefix(module, []byte("\x00asm")) {
		return nil, nil, fmt.Errorf("not a WebAssembly module: %w", ErrBadDocs)
	}
	bare = append([]byte(nil), module[:8]...)
	for at := 8; at < len(module); {
		start := at
		id := module[at]
		at++
		size, n := readULEB(module[at:])
		if n == 0 || size > len(module)-at-n {
			return nil, nil, fmt.Errorf("a malformed WebAssembly module: %w", ErrBadDocs)
		}
		at += n
		body := module[at : at+size]
		at += size
		if id == 0 {
			nameLen, m := readULEB(body)
			if m == 0 || nameLen > len(body)-m {
				return nil, nil, fmt.Errorf("a malformed WebAssembly custom section: %w", ErrBadDocs)
			}
			if string(body[m:m+nameLen]) == DocsSection {
				if payload != nil {
					return nil, nil, fmt.Errorf("two %s sections: %w", DocsSection, ErrBadDocs)
				}
				payload = body[m+nameLen:]
				continue
			}
		}
		bare = append(bare, module[start:at]...)
	}
	return bare, payload, nil
}

func appendULEB(b []byte, v int) []byte {
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b = append(b, c|0x80)
			continue
		}
		return append(b, c)
	}
}

// readULEB reads an unsigned LEB128 of at most 5 bytes (Go's linker pads
// section sizes to 5), at most MaxProgramSize: n is 0 if b holds none.
func readULEB(b []byte) (v, n int) {
	var u uint64
	for i := 0; i < len(b) && i < 5; i++ {
		u |= uint64(b[i]&0x7f) << (7 * i)
		if b[i]&0x80 == 0 {
			if u > MaxProgramSize {
				return 0, 0
			}
			return int(u), i + 1
		}
	}
	return 0, 0
}

// ErrDocsElsewhere is a drop-in's docs asked of a hub whose plugins.d does
// not hold it.
var ErrDocsElsewhere = errors.New("the drop-in's files are on another hub")

// ErrModuleNotHere is docs asked of a hub that holds no copy of the
// plugin's module yet, such as a member that is not a master.
var ErrModuleNotHere = errors.New("this hub holds no copy of the plugin's module yet")

// Docs are the docs of installed plugin name, and the digest that pins
// them: its module's SHA-256, or a drop-in's digest. A drop-in's are read
// from its directory only while its files are those enabled.
func (r *RegistrySync) Docs(ctx context.Context, name string) (*Docs, string, error) {
	in, ok, err := r.Installs.Get(ctx, name)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", fmt.Errorf("plugin %s: %w", name, ErrNotInstalled)
	}
	if in.Kind == KindDropIn {
		if in.Holder != "" && r.Self != "" && in.Holder != r.Self {
			return nil, "", fmt.Errorf("drop-in %s: on hub %s: %w", name, in.Holder, ErrDocsElsewhere)
		}
		// Kept by the digest enabled: the docs read once it matched, not
		// the directory again on every image.
		key := "drop-in:" + name + ":" + in.Digest
		if d, ok := r.docs.get(key); ok {
			return d.docs, in.Digest, d.err
		}
		docs, derr := ReadDocsDir(filepath.Join(DropInsDir(r.DataDir), name))
		// Checked after the read: what was read is what the digest pins.
		d := loadDropIn(r.DataDir, name, &r.hashes)
		switch {
		case d.Err != nil:
			return nil, "", d.Err
		case d.Digest != in.Digest:
			return nil, "", fmt.Errorf("drop-in %s: %w", name, ErrChangedOnDisk)
		}
		r.docs.put(key, docs, derr)
		return docs, in.Digest, derr
	}
	sum := in.Entry.SHA256
	if d, ok := r.docs.get(sum); ok {
		return d.docs, sum, d.err
	}
	mod, err := r.Cache.Module(name, sum)
	if err != nil {
		if mod, err = r.Bundle.Module(sum); err != nil {
			return nil, "", fmt.Errorf("plugin %s: %w", name, ErrModuleNotHere)
		}
	}
	docs, err := ModuleDocs(mod)
	r.docs.put(sum, docs, err)
	return docs, sum, err
}

// docsCache keeps the docs read of a few packages, by a module's SHA-256 or a
// drop-in's enabled digest: what a digest pins never changes.
type docsCache struct {
	mu sync.Mutex
	m  map[string]cachedDocs
}

type cachedDocs struct {
	docs *Docs
	err  error
}

// maxCachedDocs bounds the modules whose docs are kept.
const maxCachedDocs = 32

func (c *docsCache) get(sum string) (cachedDocs, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, ok := c.m[sum]
	return d, ok
}

func (c *docsCache) put(sum string, docs *Docs, err error) {
	if err != nil && !errors.Is(err, ErrNoDocs) && !errors.Is(err, ErrBadDocs) {
		return // read again next time
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= maxCachedDocs {
		c.m = map[string]cachedDocs{}
	}
	c.m[sum] = cachedDocs{docs: docs, err: err}
}
