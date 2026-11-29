// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
)

// The community index (plugin-ecosystem.md §1, §7), as plugins-index/ in
// this repo holds it: a file plugins/<name>.yaml per plugin, naming the
// GitHub release a maintainer submits (repo, its numeric id, the tag and
// the module's SHA-256), and revoked.yaml, the revocations. A pull request
// that adds or changes one is checked (CheckCommunityDir, and with
// --online, BuildCommunityIndex against GitHub); the push to main builds the
// index from the releases, and CI signs it with the community key.

// CommunityEntry is a plugin of the community index, as submitted.
type CommunityEntry struct {
	// Name is the plugin's: the file's name, and the release manifest's.
	Name string `yaml:"name"`
	// Repo is github.com/owner/name; RepoID its numeric id, pinned.
	Repo   string `yaml:"repo"`
	RepoID int64  `yaml:"repo_id"`
	// Tag is the release; SHA256 its module's, pinned.
	Tag    string `yaml:"tag"`
	SHA256 string `yaml:"sha256"`
	// Maintainer is the GitHub handle of who answers for it.
	Maintainer  string `yaml:"maintainer"`
	Description string `yaml:"description,omitempty"`
	License     string `yaml:"license,omitempty"`
}

// CommunityRevocation is a revocation of revoked.yaml.
type CommunityRevocation struct {
	Name     string   `yaml:"name,omitempty"`
	Versions []string `yaml:"versions,omitempty"`
	SHA256   string   `yaml:"sha256,omitempty"`
	Reason   string   `yaml:"reason"`
}

// CommunityDir is plugins-index/ read: its entries and revocations.
type CommunityDir struct {
	Entries []CommunityEntry
	Revoked []Revocation
}

// handleRE is a GitHub handle.
var handleRE = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^@?[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
})

// decodeStrict decodes the YAML b into v, refusing unknown fields.
func decodeStrict(b []byte, v any) error {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	return dec.Decode(v)
}

// ParseCommunityEntry parses and checks the entry of file plugins/<name>.yaml.
func ParseCommunityEntry(file string, b []byte) (CommunityEntry, error) {
	var e CommunityEntry
	if err := decodeStrict(b, &e); err != nil {
		return e, fmt.Errorf("%s: %w", file, err)
	}
	var errs []error
	if want := strings.TrimSuffix(filepath.Base(file), ".yaml"); e.Name != want {
		errs = append(errs, fmt.Errorf("name %q: the file of plugin %s is plugins/%s.yaml", e.Name, e.Name, e.Name))
	}
	if !idRE().MatchString(e.Name) {
		errs = append(errs, fmt.Errorf("name %q: want 1-64 letters, digits, '.', '_' or '-'", e.Name))
	}
	if err := CheckName(TierCommunity, e.Name, nil); err != nil {
		errs = append(errs, err)
	}
	if r, err := ParseRepoRef(e.Repo); err != nil || r.Tag != "" || r.Repo() != e.Repo {
		errs = append(errs, fmt.Errorf("repo %q: want github.com/owner/name", e.Repo))
	}
	if e.RepoID <= 0 {
		errs = append(errs, errors.New("repo_id: the repo's numeric id is required (gh api repos/OWNER/NAME --jq .id)"))
	}
	if e.Tag == "" || len(e.Tag) > 128 || strings.ContainsAny(e.Tag, " /\\\x00") {
		errs = append(errs, fmt.Errorf("tag %q: the release's tag is required", e.Tag))
	}
	if !ValidSHA256(e.SHA256) {
		errs = append(errs, errors.New("sha256: the module's SHA-256, 64 lower-case hex digits"))
	}
	if !handleRE().MatchString(e.Maintainer) {
		errs = append(errs, fmt.Errorf("maintainer %q: a GitHub handle is required", e.Maintainer))
	}
	for k, v := range map[string]string{"description": e.Description, "license": e.License} {
		if len(v) > maxIndexText {
			errs = append(errs, fmt.Errorf("%s: longer than %d bytes", k, maxIndexText))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return e, fmt.Errorf("%s: %w", file, err)
	}
	return e, nil
}

// CheckCommunityDir reads and checks plugins-index/ at dir: every entry,
// no plugin twice, every revocation. It reads nothing from the network.
func CheckCommunityDir(dir string) (CommunityDir, error) {
	var out CommunityDir
	var errs []error
	ents, err := os.ReadDir(filepath.Join(dir, "plugins"))
	if err != nil && !os.IsNotExist(err) {
		return out, err
	}
	seen := map[string]string{}
	for _, d := range ents {
		name := d.Name()
		file := filepath.Join("plugins", name)
		switch {
		case name == ".gitkeep":
			continue
		case d.IsDir() || !d.Type().IsRegular() || !strings.HasSuffix(name, ".yaml"):
			errs = append(errs, fmt.Errorf("%s: plugins/ holds only <name>.yaml files", file))
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		e, err := ParseCommunityEntry(file, b)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		low := strings.ToLower(e.Name)
		if other, ok := seen[low]; ok {
			errs = append(errs, fmt.Errorf("%s: plugin %s is listed in %s already", file, e.Name, other))
			continue
		}
		seen[low] = file
		out.Entries = append(out.Entries, e)
	}
	b, err := os.ReadFile(filepath.Join(dir, "revoked.yaml"))
	switch {
	case os.IsNotExist(err):
	case err != nil:
		errs = append(errs, err)
	default:
		var list []CommunityRevocation
		if err := decodeStrict(b, &list); err != nil && !errors.Is(err, io.EOF) { // an empty file revokes nothing
			errs = append(errs, fmt.Errorf("revoked.yaml: %w", err))
		}
		for i, r := range list {
			rv := Revocation{Name: r.Name, Versions: r.Versions, SHA256: r.SHA256, Reason: r.Reason}
			if err := rv.Validate(); err != nil {
				errs = append(errs, fmt.Errorf("revoked.yaml, revocation %d: %w", i+1, err))
				continue
			}
			out.Revoked = append(out.Revoked, rv)
		}
	}
	return out, errors.Join(errs...)
}

// BuildCommunityIndex builds the community index of d from the releases
// its entries name: each release's manifest and module, checked against the
// repo id and the SHA-256 the entry pins. serial must rise at every build.
func BuildCommunityIndex(ctx context.Context, gh *GitHub, d CommunityDir, serial int64, now time.Time, valid time.Duration) (Index, error) {
	idx := Index{
		Format: IndexFormat, Serial: serial, IssuedAt: now.UTC().Truncate(time.Second), Tier: TierCommunity,
		Plugins: []IndexEntry{}, Revoked: d.Revoked,
	}
	idx.Expires = idx.IssuedAt.Add(valid)
	var errs []error
	for _, c := range d.Entries {
		e, err := ResolveCommunityEntry(ctx, gh, c)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		idx.Plugins = append(idx.Plugins, e)
	}
	slices.SortFunc(idx.Plugins, func(a, b IndexEntry) int { return strings.Compare(a.Name, b.Name) })
	if err := errors.Join(errs...); err != nil {
		return Index{}, err
	}
	return idx, nil
}

// ResolveCommunityEntry is the index entry of c: the release it names,
// refused unless the repo is the one of c's id, the release's manifest is
// plugin c's, and its module has c's SHA-256.
func ResolveCommunityEntry(ctx context.Context, gh *GitHub, c CommunityEntry) (IndexEntry, error) {
	ref, err := ParseRepoRef(c.Repo + "@" + c.Tag)
	if err != nil {
		return IndexEntry{}, err
	}
	rel, err := gh.Resolve(ctx, ref)
	if err != nil {
		return IndexEntry{}, fmt.Errorf("plugin %s: %w", c.Name, err)
	}
	e := rel.Entry
	switch {
	case rel.RepoID != c.RepoID:
		return IndexEntry{}, fmt.Errorf("plugin %s: %s has id %d, not %d: %w", c.Name, c.Repo, rel.RepoID, c.RepoID, ErrRepoChanged)
	case e.Name != c.Name:
		return IndexEntry{}, fmt.Errorf("plugin %s: the release's manifest names plugin %s", c.Name, e.Name)
	case e.SHA256 != c.SHA256:
		return IndexEntry{}, fmt.Errorf("plugin %s: the module of %s %s has SHA-256 %s, not %s: %w", c.Name, c.Repo, c.Tag, e.SHA256, c.SHA256, ErrPinMismatch)
	}
	e.Author, e.Description, e.License = strings.TrimPrefix(c.Maintainer, "@"), c.Description, c.License
	if err := e.Validate(); err != nil {
		return IndexEntry{}, err
	}
	return e, nil
}
