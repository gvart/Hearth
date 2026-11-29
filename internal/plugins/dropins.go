// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Drop-ins (plugin-ecosystem.md §2) are plugins an operator puts on a
// hub's own host: <data-dir>/plugins.d/<name>/ holds hearth-plugin.yaml, a
// manifest of protocol 1 (exec or wasm), and its module or
// program. They are Custom: nothing reviewed them, and this is the only way
// to run a third-party exec plugin.
//
// A drop-in found is not run: enabling it is plugin.registry.install, with
// the password again, and pins the digest of its manifest and every file of
// its directory. The hub scans the directory at every sync: a drop-in whose
// files changed since stops, and shows "changed on disk: approve again"
// until it is enabled again. Every file and directory is held to the trust
// checks of an exec plugin (trust.go): owned by the hub's user or root, and
// writable by no one else.

// DropInDir is the directory of a hub's data dir that holds the drop-ins.
const DropInDir = "plugins.d"

// DropInManifest is a drop-in's manifest file.
const DropInManifest = "hearth-plugin.yaml"

const (
	// maxDropInFiles bounds the files of a drop-in, and maxDropInBytes
	// their size together.
	maxDropInFiles = 1000
	maxDropInBytes = 512 << 20
)

// ErrChangedOnDisk is an enabled drop-in whose files are not those enabled.
var ErrChangedOnDisk = errors.New("changed on disk: approve it again")

// DropIn is a drop-in directory as the hub found it.
type DropIn struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
	// Manifest is its manifest, if it loaded.
	Manifest Manifest `json:"-"`
	// Digest names its manifest and every file of its directory, and its
	// program if that is elsewhere.
	Digest string `json:"digest"`
	// ProgramSHA256 pins its module or program; empty for a program looked
	// up in PATH (python3), whose script the digest pins.
	ProgramSHA256 string `json:"program_sha256,omitempty"`
	// Err is why it cannot run: an untrusted file, a bad manifest.
	Err error `json:"-"`

	// v2 is the entry of a manifest of format 2.
	v2 *IndexEntry
}

// DropInsDir is the drop-in directory of dataDir.
func DropInsDir(dataDir string) string { return filepath.Join(dataDir, DropInDir) }

// ScanDropIns returns the drop-ins of dataDir, by name, each with its
// error if it cannot run. None if the directory does not exist.
func ScanDropIns(dataDir string) ([]DropIn, error) { return scanDropIns(dataDir, nil) }

// ScanDropIns is ScanDropIns of r's data dir, rehashing only the files that
// changed since r last hashed them.
func (r *RegistrySync) ScanDropIns() ([]DropIn, error) { return scanDropIns(r.DataDir, &r.hashes) }

func scanDropIns(dataDir string, cache *FileHashes) ([]DropIn, error) {
	ents, err := os.ReadDir(DropInsDir(dataDir))
	if errNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scan drop-in plugins: %w", err)
	}
	var out []DropIn
	for _, d := range ents {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		out = append(out, loadDropIn(dataDir, d.Name(), cache))

	}
	return out, nil
}

// LoadDropIn loads drop-in name of dataDir: its manifest, with the trust
// checks of LoadManifest, and the digest of its files, each checked too.
func LoadDropIn(dataDir, name string) DropIn { return loadDropIn(dataDir, name, nil) }

func loadDropIn(dataDir, name string, cache *FileHashes) DropIn {
	dir := filepath.Join(DropInsDir(dataDir), name)
	d := DropIn{Name: name, Dir: dir}
	if !idRE().MatchString(name) {
		d.Err = fmt.Errorf("drop-in %q: a name is letters, digits, '.', '_' and '-'", name)
		return d
	}
	if _, err := os.Stat(dir); err != nil {
		d.Err = fmt.Errorf("drop-in %s: %w", name, err)
		return d
	}
	m, v2, err := loadHubManifest(filepath.Join(dir, DropInManifest))
	if err != nil {
		d.Err = fmt.Errorf("drop-in %s: %w", name, err)
		return d
	}
	if m.Name != name {
		d.Err = fmt.Errorf("drop-in %s: its manifest names plugin %s: name the directory after it", name, m.Name)
		return d
	}
	d.Manifest, d.v2 = m, v2
	d.Digest, d.ProgramSHA256, d.Err = dropInDigest(m, cache)
	if d.Err != nil {
		d.Err = fmt.Errorf("drop-in %s: %w", name, d.Err)
	}
	return d
}

// dropInDigest hashes every file of m's directory, each checked, and m's
// program if it is a path outside it; and returns the program's SHA-256.
func dropInDigest(m Manifest, cache *FileHashes) (digest, program string, err error) {
	root, err := filepath.EvalSymlinks(m.Dir)
	if err != nil {
		return "", "", err
	}
	sums := map[string]string{}
	var total int64
	err = filepath.WalkDir(root, func(path string, _ fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink: a drop-in holds its own files", path)
		}
		if err := checkInfo(path, fi); err != nil {
			return err
		}
		if fi.IsDir() {
			return nil
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		if total += fi.Size(); total > maxDropInBytes || len(sums) >= maxDropInFiles {
			return fmt.Errorf("more than %d files or %d MiB", maxDropInFiles, maxDropInBytes>>20)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		s, err := cache.hash(path, fi)
		if err != nil {
			return err
		}
		sums[filepath.ToSlash(rel)] = s
		return nil
	})
	if err != nil {
		return "", "", err
	}
	if m.Command != "" && (m.IsWasm() || strings.ContainsRune(m.Command, '/') || strings.ContainsRune(m.Command, filepath.Separator)) {
		path := m.Command
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", "", fmt.Errorf("its program: %w", err)
		}
		if rel, err := filepath.Rel(root, resolved); err == nil && !strings.HasPrefix(rel, "..") {
			program = sums[filepath.ToSlash(rel)]
		} else {
			f, _, err := openTrusted(resolved)
			if err != nil {
				return "", "", err
			}
			h := sha256.New()
			_, err = io.Copy(h, f)
			_ = f.Close()
			if err != nil {
				return "", "", err
			}
			program = hex.EncodeToString(h.Sum(nil))
			sums["\x00program\x00"+resolved] = program
		}
	}
	keys := make([]string, 0, len(sums))
	for k := range sums {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	_, _ = io.WriteString(h, "hearth drop-in v1\x00")
	for _, k := range keys {
		_, _ = io.WriteString(h, k+"\x00"+sums[k]+"\x00")
	}
	return hex.EncodeToString(h.Sum(nil)), program, nil
}

// FileHashes keeps the SHA-256 of files by path, size, mode and time, so
// that a scan every few seconds reads only what changed. A start checks a
// program's SHA-256 against its pin all the same. The zero value is ready;
// a nil one keeps nothing.
type FileHashes struct {
	mu sync.Mutex
	m  map[string]fileHash
}

type fileHash struct {
	size  int64
	mode  os.FileMode
	mtime time.Time
	sum   string
}

func (c *FileHashes) hash(path string, fi os.FileInfo) (string, error) {
	if c == nil {
		return hashFile(path)
	}
	c.mu.Lock()
	h, ok := c.m[path]
	c.mu.Unlock()
	if ok && h.size == fi.Size() && h.mode == fi.Mode() && h.mtime.Equal(fi.ModTime()) {
		return h.sum, nil
	}
	sum, err := hashFile(path)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]fileHash{}
	}
	c.m[path] = fileHash{size: fi.Size(), mode: fi.Mode(), mtime: fi.ModTime(), sum: sum}
	c.mu.Unlock()
	return sum, nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Entry is what d's row keeps of it: never its env.
func (d DropIn) Entry() IndexEntry {
	m := d.Manifest
	runtime := m.Runtime
	if runtime == "" {
		runtime = RuntimeExec
	}
	sum := d.ProgramSHA256
	if sum == "" {
		sum = d.Digest
	}
	if d.v2 != nil {
		e := *d.v2
		e.SHA256 = sum
		return e
	}
	return IndexEntry{
		Name: m.Name, Version: m.Version, Runtime: runtime, SHA256: sum, Memory: m.Memory, Args: m.Args,
		Capabilities: m.Capabilities, Commands: m.Commands, Host: m.Host,
	}
}
