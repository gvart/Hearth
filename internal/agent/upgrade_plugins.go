// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gvart/hearth/internal/plugins"
)

// On a device that runs a hub too (#493), the hub runs the binary the agent
// upgrades, and the official plugins its release does not build in are in
// the release's plugins archive, hearth-plugins_<version>.tar.gz, pinned by
// SHA-256 in that binary. So the upgrade of such a device also fetches the
// new release's archive, checks it against the release's signed
// checksums.txt as it does the binary's archive, then has the new binary
// check it against its pins (`hearth plugin check-archive`), and puts it into
// <hub data dir>/plugins-bundle, where the hub looks, by a rename in that
// directory: the hub never sees a partial file. Only then does the binary go
// in. Any failure leaves the old binary, and the old archive, in place.
//
// The archive of the release being replaced stays: the hub keeps running the
// old binary until its service restarts, and a rollback puts the old binary
// back. So does the archive of the release the hub marked as running at its
// start (plugins.MarkRunning), which an earlier upgrade without a hub restart
// may have left older still. Archives of other releases go once the new
// binary is in, and so do partial downloads over an hour old.

// pluginsCheckTimeout bounds `<new binary> plugin check-archive`, which
// reads the whole archive (some 60 MB at most).
const pluginsCheckTimeout = 2 * time.Minute

// partialPattern names an archive being downloaded, in the plugins dir; a
// prune removes one older than stalePartial, left by a crashed upgrade.
const (
	partialPattern = ".hearth-plugins-*.partial"
	stalePartial   = time.Hour
)

// maxCheckOutput caps what of the check's output goes into an error.
const maxCheckOutput = 512

// pluginsArchive is a release's plugins archive to install with its binary.
type pluginsArchive struct {
	name, url, sum string
	// dir is the hub's plugins dir.
	dir string
}

// hubDevice reports whether this device has a hub to run, as install.sh's
// is_hub does: a join its enrollment wrote, or a hub that joined.
func (u *upgrader) hubDevice() bool {
	if u.hubDir == "" {
		return false
	}
	for _, f := range []string{"join", filepath.Join("cluster", "node.crt")} {
		if _, err := os.Stat(filepath.Join(u.hubDir, f)); err == nil {
			return true
		}
	}
	return false
}

// pluginsArchive is the plugins archive of release version that sums, the
// signed checksums.txt at sumsURL, lists, for a device with a hub; nil for
// a device without one, or a release that ships none (built before the
// archive, its binary has every official plugin built in).
func (u *upgrader) pluginsArchive(version string, sums []byte, sumsURL string) (*pluginsArchive, error) {
	if !u.hubDevice() {
		return nil, nil
	}
	name := plugins.ArchiveName(version)
	sum, ok, err := listedSum(sums, sumsURL, name)
	if err != nil {
		return nil, err
	}
	if !ok {
		u.logInfo("the release ships no plugins archive: its binary builds in every official plugin", "version", version)
		return nil, nil
	}
	return &pluginsArchive{
		name: name, url: u.base + "/" + version + "/" + name, sum: sum,
		dir: filepath.Join(u.hubDir, plugins.ArchiveDirName),
	}, nil
}

// installPlugins downloads pa, checks it against its SHA-256 and with the
// new binary bin, and renames it into the hub's plugins dir. The function it
// returns takes it out again, unless it was there before.
func (u *upgrader) installPlugins(ctx context.Context, bin string, pa *pluginsArchive) (func(), error) {
	fail := func(err error) (func(), error) {
		return nil, fmt.Errorf("the plugins archive for this device's hub: %w; nothing was changed", err)
	}
	if err := os.MkdirAll(pa.dir, 0o755); err != nil { //nolint:gosec // the hub's plugins dir holds no secret
		return fail(err)
	}
	// In the plugins dir, for the rename; the hub only ever opens pa.name.
	tmp, err := os.CreateTemp(pa.dir, partialPattern)
	if err != nil {
		return fail(err)
	}
	renamed := false
	defer func() {
		_ = tmp.Close()
		if !renamed {
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := u.download(ctx, pa.url, pa.sum, tmp, "the plugins archive"); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	if err := checkPluginsArchive(ctx, bin, tmp.Name()); err != nil {
		return fail(err)
	}
	final := filepath.Join(pa.dir, pa.name)
	_, statErr := os.Stat(final)
	existed := statErr == nil
	if err := os.Rename(tmp.Name(), final); err != nil {
		return fail(err)
	}
	renamed = true
	syncDir(pa.dir)
	u.logInfo("installed the plugins archive for this device's hub", "path", final, "url", pa.url, "sha256", pa.sum)
	return func() {
		if !existed {
			_ = os.Remove(final)
			syncDir(pa.dir)
		}
	}, nil
}

// checkPluginsArchive has the new binary bin check the plugins archive at p
// against the modules it pins. Only its plugins.ArchiveAccepted line
// accepts it: a binary without the command exits 0 too.
func checkPluginsArchive(ctx context.Context, bin, p string) error {
	ctx, cancel := context.WithTimeout(ctx, pluginsCheckTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "plugin", "check-archive", p).Output()
	if err == nil && strings.HasPrefix(string(out), plugins.ArchiveAccepted+":") {
		return nil
	}
	msg := string(out)
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		msg = string(ee.Stderr)
	}
	msg = strings.TrimSpace(msg)
	if len(msg) > maxCheckOutput {
		msg = msg[:maxCheckOutput] + "..."
	}
	if err == nil {
		return fmt.Errorf("the new binary does not accept it: it cannot check a plugins archive (%q)", firstLine(msg))
	}
	return fmt.Errorf("the new binary refuses it: %s (%w)", msg, err)
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

// prunePlugins removes the plugins archives in pa's dir of releases other
// than pa's and the one this agent runs, best effort.
func (u *upgrader) prunePlugins(pa *pluginsArchive) {
	keep := map[string]bool{pa.name: true}
	if u.current != "" {
		keep[plugins.ArchiveName(u.current)] = true
	}
	// The release a hub that has not restarted since still runs.
	for _, n := range plugins.RunningArchives(pa.dir) {
		keep[n] = true
	}
	matches, _ := filepath.Glob(filepath.Join(pa.dir, "hearth-plugins_*.tar.gz"))
	for _, m := range matches {
		if !keep[filepath.Base(m)] {
			_ = os.Remove(m)
		}
	}
	// Partial downloads an upgrade that crashed left behind.
	partials, _ := filepath.Glob(filepath.Join(pa.dir, partialPattern))
	for _, p := range partials {
		if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > stalePartial {
			_ = os.Remove(p)
		}
	}
}

func (u *upgrader) logInfo(msg string, args ...any) {
	if u.log != nil {
		u.log.Info(msg, args...)
	}
}
