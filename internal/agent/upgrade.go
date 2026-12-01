// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
	"github.com/gvart/hearth/internal/release"
)

// An agent upgrades itself when its hub asks (UpgradeRequest, #347). The hub
// names only a version: the agent builds the archive's URL itself, from its
// release base (the project's releases, or the mirror its --release-mirror
// names, #348) and its own platform, checks the release's
// checksums.txt against its Ed25519 signature (checksums.txt.sig) with the
// release key compiled in (#359), reads the archive's SHA-256 from it,
// checks the archive against it, puts the new
// hearth in place of its own executable by a rename in the same directory,
// keeping the old one as <exe>.prev, answers, and exits with ExitUpgraded
// for systemd (Restart=always) or launchd (KeepAlive) to start the new one.
// On Windows (#398) the archive is a zip, the running exe is renamed rather
// than linked (upgrade_swap.go), and the service exits as if it crashed,
// for the service's recovery actions to start it again (service_windows.go).
// A hub can so make an agent install an official release, and nothing else.
// On a device that is also a hub, the release's plugins archive goes into the
// hub's plugins dir first, checked the same way and by the new binary
// (upgrade_plugins.go).
//
// Until the new binary is welcomed by a hub, a marker in the data directory
// (upgradePendingFile) counts its starts: after maxUpgradeStarts without a
// Welcome, or once it has run noHubRollback without one, it puts <exe>.prev
// back and exits for the old binary to start. That one tells the hub, in
// Hello.rolled_back_from, until a hub welcomes it (upgradeRolledBackFile).

// ReleaseBaseURL is where an agent downloads releases from, as
// <base>/<tag>/<asset>, as deploy/install.sh does, unless it has a release
// mirror.
const ReleaseBaseURL = release.BaseURL

// releaseBaseEnv overrides ReleaseBaseURL, for the end-to-end tests, below a
// release mirror. Whoever sets an agent's environment owns its host already.
const releaseBaseEnv = "HEARTH_RELEASE_BASE_URL"

// ErrUpgraded is returned by Run once the agent replaced its own binary:
// `hearth agent run` exits with ExitUpgraded, and the service manager starts
// the new binary.
var ErrUpgraded = errors.New("the agent's binary was upgraded; exiting so the service manager starts the new one")

// ExitUpgraded is the exit status of `hearth agent run` on ErrUpgraded
// (EX_TEMPFAIL from sysexits.h): not zero, and not ExitRevoked, so systemd
// restarts it whatever its Restart= says short of no.
const ExitUpgraded = 75

const (
	// upgradeTimeout bounds a whole upgrade: download, check and swap.
	upgradeTimeout = 5 * time.Minute
	// maxUpgradeArchive and maxUpgradeBinary cap the archive downloaded and
	// the hearth extracted from it, and maxUpgradeUnpacked all the bytes
	// read out of the archive. A release archive is some 30 MB.
	maxUpgradeArchive  = 128 << 20
	maxUpgradeBinary   = 256 << 20
	maxUpgradeUnpacked = 512 << 20
	// maxChecksums caps the read of a release's checksums.txt, and
	// maxSignature that of its checksums.txt.sig.
	maxChecksums = 1 << 20
	maxSignature = 1 << 10
	// upgradeVersionTimeout bounds `<new binary> version`.
	upgradeVersionTimeout = 15 * time.Second
	// maxRedirects bounds the redirects of a download (GitHub sends one).
	maxRedirects = 5
)

// lastReleaseWithoutSelfUpgrade is the newest release whose agent cannot
// upgrade itself. An agent never installs it or an older one, whatever
// version it runs (a development build too): it could not come back.
const lastReleaseWithoutSelfUpgrade = "v0.0.1-rc.10"

// lastUnsignedRelease is the newest release without a checksums.txt.sig,
// which an agent refuses to upgrade to.
const lastUnsignedRelease = "v0.0.1-rc.11"

// upgrader replaces the agent's executable.
type upgrader struct {
	// exe is the executable to replace, resolved when the agent starts:
	// once replaced, os.Executable may name the new file or the old.
	exe string
	// dataDir holds the upgrade-pending marker.
	dataDir string
	// hubDir is the data dir of a hub on this device, if it has one: the
	// upgrade then installs the release's plugins archive there
	// (upgrade_plugins.go). Empty never does.
	hubDir string
	// log, if set, logs what the upgrade does with the plugins archive.
	log *slog.Logger
	// current is the version this agent runs.
	current string
	// refusal, if set, is why this agent does not upgrade itself.
	refusal string
	// target is the release archive's os_arch.
	target string
	// goos is the platform whose archive and swap the upgrade uses:
	// runtime.GOOS ("" is Linux's and macOS's), another in tests.
	goos string
	// ops are the file calls of the swap; zero for the os package's.
	ops fileOps
	// base is the release base URL, without a trailing slash.
	base string
	// client downloads the release: a plain client, never the mTLS one,
	// which would show the device certificate to the download server. It
	// follows https redirects only.
	client                             *http.Client
	maxArchive, maxBinary, maxUnpacked int64
	timeout                            time.Duration
	// pubKey is the key a release's checksums.txt must be signed with.
	pubKey ed25519.PublicKey
	// noHub is how long an upgraded binary may run without a Welcome before
	// it is rolled back: noHubRollback, shorter in tests.
	noHub time.Duration

	// mu guards what follows: a Welcome and the no-hub rollback race.
	mu sync.Mutex
	// pending is set while an upgrade of this binary waits for a Welcome,
	// which clears it and removes the upgrade-pending marker. marker is its
	// content; markerLeft is set when that removal failed, to retry it.
	pending    bool
	marker     pendingUpgrade
	markerLeft bool
	// rolledBackFrom is the release a rollback put this binary back from,
	// told the hub in Hello until one welcomes the agent.
	rolledBackFrom string
}

// newUpgrader is the upgrader of the executable exe ("" for the running
// one) of an agent running version current, with its marker in dataDir,
// downloading from releaseBase(mirror, getenv), refusing as
// selfUpgradeRefusal says.
func newUpgrader(exe, dataDir, current, mirror string, localCeiling bool, getenv func(string) string) *upgrader {
	u := &upgrader{
		dataDir: dataDir, current: current,
		base:       releaseBase(mirror, getenv),
		client:     &http.Client{Transport: http.DefaultTransport, CheckRedirect: httpsRedirects},
		maxArchive: maxUpgradeArchive, maxBinary: maxUpgradeBinary, maxUnpacked: maxUpgradeUnpacked,
		timeout: upgradeTimeout, noHub: noHubRollback,
		refusal: selfUpgradeRefusal(runtime.GOOS, localCeiling, getenv),
		target:  releaseTarget(runtime.GOOS, runtime.GOARCH, goarm()),
		goos:    runtime.GOOS,
	}
	if u.refusal == "" {
		u.refusal = selfRestartRefusal()
	}
	key, err := release.TrustedKey()
	if err != nil && u.refusal == "" {
		u.refusal = err.Error()
	}
	u.pubKey = key
	if exe == "" {
		p, err := os.Executable()
		if err == nil {
			p, err = filepath.EvalSymlinks(p)
		}
		if err != nil {
			u.refusal = "cannot find the agent's own executable: " + err.Error()
		}
		exe = p
	}
	u.exe = exe
	return u
}

// releaseBase is the base URL releases are downloaded from, without a
// trailing slash: the release mirror if there is one, else
// HEARTH_RELEASE_BASE_URL if set, else ReleaseBaseURL.
func releaseBase(mirror string, getenv func(string) string) string {
	base := ReleaseBaseURL
	if b := getenv(releaseBaseEnv); b != "" {
		base = b
	}
	if mirror != "" {
		base = mirror
	}
	return strings.TrimRight(base, "/")
}

// httpsRedirects follows a download's redirects only while they stay https:
// GitHub sends release assets on to its object storage.
func httpsRedirects(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refused a redirect to %s: only https", req.URL.Redacted())
	}
	if len(via) >= maxRedirects {
		return fmt.Errorf("more than %d redirects", maxRedirects)
	}
	return nil
}

// selfUpgradeRefusal says why an agent on goos, with --local-ceiling if
// localCeiling and the environment getenv reads, does not upgrade itself;
// "" if it does.
func selfUpgradeRefusal(goos string, localCeiling bool, getenv func(string) string) string {
	switch {
	case getenv("KUBERNETES_SERVICE_HOST") != "":
		return "this agent runs in a Kubernetes pod: upgrade its image instead"
	case getenv("HEARTH_NO_SELF_UPGRADE") != "":
		return "self-upgrade is turned off on this device (HEARTH_NO_SELF_UPGRADE)"
	case localCeiling:
		return "this agent runs with --local-ceiling, so the hub cannot change it: upgrade it on the device with the installer"
	case goos != "linux" && goos != "darwin" && goos != "windows":
		return "an agent on " + goos + " does not upgrade itself"
	}
	return ""
}

// releaseTarget is the os_arch of the release archive for goos and goarch,
// as .goreleaser.yaml names it: arm is armv<goarm>.
func releaseTarget(goos, goarch, goarm string) string {
	if goarch == "arm" {
		goarch = "armv" + goarm
	}
	return goos + "_" + goarch
}

// goarm is the GOARM the binary was built with, 7 (the releases') if it
// does not say.
func goarm() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "GOARM" && s.Value != "" {
				return strings.TrimSuffix(strings.TrimSuffix(s.Value, ",softfloat"), ",hardfloat")
			}
		}
	}
	return "7"
}

// hello sets the Hello fields that say whether, and from which archive, the
// agent upgrades itself; nothing for a runner without one (a test's).
func (u *upgrader) hello(h *agentv1.Hello) {
	if u == nil {
		return
	}
	u.mu.Lock()
	h.RolledBackFrom = u.rolledBackFrom
	u.mu.Unlock()
	if u.refusal != "" {
		h.NoSelfUpgrade = u.refusal
		return
	}
	h.ReleaseTarget = u.target
}

// upgrade carries out req: on success the new binary is in place and the
// caller must exit. Nothing of the old binary changes unless every check
// passed.
func (u *upgrader) upgrade(ctx context.Context, req *agentv1.UpgradeRequest) *agentv1.UpgradeResult {
	res := &agentv1.UpgradeResult{Id: req.GetId()}
	version := req.GetVersion()
	switch {
	case u.refusal != "":
		res.Denied, res.Error = true, u.refusal
		return res
	case !release.Tag.MatchString(version):
		res.Denied, res.Error = true, "the upgrade names no release version"
		return res
	case release.Compare(version, lastReleaseWithoutSelfUpgrade) <= 0:
		res.Denied, res.Error = true, fmt.Sprintf("%s cannot upgrade itself, so the agent never goes back to it: "+
			"pick %s or later", version, lastReleaseWithoutSelfUpgrade)
		return res
	case release.Tag.MatchString(u.current) && release.Compare(version, u.current) < 0:
		res.Denied, res.Error = true, fmt.Sprintf("%s is older than the %s this agent runs: downgrades are refused", version, u.current)
		return res
	}
	ctx, cancel := context.WithTimeout(ctx, u.timeout)
	defer cancel()
	name := releaseArchive(u.goos, version, u.target)
	res.Url = u.base + "/" + version + "/" + name
	sums, sumsURL, err := u.checksums(ctx, version)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	sum, ok, err := listedSum(sums, sumsURL, name)
	if err == nil && !ok {
		err = fmt.Errorf("%s lists no %s: no release of %s for this device's platform", sumsURL, name, version)
	}
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Sha256 = sum
	pa, err := u.pluginsArchive(version, sums, sumsURL)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	got, err := u.install(ctx, version, res.GetUrl(), sum, pa)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Ok, res.Version = true, got
	return res
}

// get fetches url, answering an error unless the server says 200 OK.
func (u *upgrader) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	resp, err := u.client.Do(req)
	if err != nil {
		hint := "the device must reach GitHub to upgrade itself, or upgrade from a local release mirror " +
			"(hearth agent run --release-mirror URL)"
		if u.base != ReleaseBaseURL {
			hint = "the device must reach its release mirror " + u.base + " to upgrade itself"
		}
		return nil, fmt.Errorf("download %s: %w (%s)", url, err, hint)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("download %s: the server answered %s", url, resp.Status)
	}
	return resp, nil
}

// fetch reads the whole body at url, refusing one over limit bytes.
func (u *upgrader) fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	resp, err := u.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", url, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes: refused", url, limit)
	}
	return b, nil
}

// checksums is the checksums.txt of release version, and its URL, once it is
// found signed with the release key.
func (u *upgrader) checksums(ctx context.Context, version string) ([]byte, string, error) {
	url := u.base + "/" + version + "/checksums.txt"
	sums, err := u.fetch(ctx, url, maxChecksums)
	if err != nil {
		return nil, "", fmt.Errorf("%w (is %s a release?)", err, version)
	}
	sig, err := u.fetch(ctx, url+release.SignatureSuffix, maxSignature)
	if err != nil {
		return nil, "", fmt.Errorf("%s is not signed, so the agent does not trust it: %w "+
			"(releases up to %s carry no signature: upgrade to a later one, or with the installer on the device)",
			version, err, lastUnsignedRelease)
	}
	if err := release.Verify(u.pubKey, sums, sig); err != nil {
		return nil, "", fmt.Errorf("%s: %w; nothing was changed", url, err)
	}
	return sums, url, nil
}

// listedSum is the SHA-256 of the asset name that sums, the signed
// checksums.txt at url, lists; false if it lists none.
func listedSum(sums []byte, url, name string) (string, bool, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			if b, err := hex.DecodeString(fields[0]); err != nil || len(b) != sha256.Size {
				return "", false, fmt.Errorf("%s has no valid SHA-256 for %s", url, name)
			}
			return strings.ToLower(fields[0]), true, nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", false, fmt.Errorf("read %s: %w", url, err)
	}
	return "", false, nil
}

// install downloads the archive at url, checks it against sum and puts its
// binary in place, and returns the version that binary reports. With pa, the
// release's plugins archive goes into the hub's plugins dir first, once the
// new binary accepts it.
func (u *upgrader) install(ctx context.Context, version, url, sum string, pa *pluginsArchive) (string, error) {
	archive, err := os.CreateTemp("", "hearth-upgrade-*"+filepath.Ext(url))
	if err != nil {
		return "", fmt.Errorf("create a temporary file: %w", err)
	}
	defer func() { _ = archive.Close(); _ = os.Remove(archive.Name()) }()
	if err := u.download(ctx, url, sum, archive, "the release archive"); err != nil {
		return "", err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("read the archive: %w", err)
	}

	dir := filepath.Dir(u.exe)
	next, err := os.CreateTemp(dir, newBinaryPattern(u.goos))
	if err != nil {
		return "", fmt.Errorf("write next to %s: %w%s", u.exe, err, readOnlyHint(err))
	}
	keep := false
	defer func() {
		_ = next.Close()
		if !keep {
			_ = os.Remove(next.Name())
		}
	}()
	if u.goos == "windows" {
		err = u.extractZip(ctx, archive, next)
	} else {
		err = u.extract(ctx, archive, next)
	}
	if err != nil {
		return "", err
	}
	if err := next.Chmod(0o755); err != nil {
		return "", fmt.Errorf("make the new binary executable: %w", err)
	}
	if err := next.Sync(); err != nil {
		return "", fmt.Errorf("write the new binary: %w", err)
	}
	if err := next.Close(); err != nil {
		return "", fmt.Errorf("write the new binary: %w", err)
	}
	got, err := binaryVersion(ctx, next.Name())
	if err != nil {
		return "", err
	}
	if got != version {
		return "", fmt.Errorf("the archive's binary reports version %q, not %s", got, version)
	}
	// The hub's plugins archive goes in before the binary: a hub that starts
	// the new binary finds it. Undone if the binary does not go in.
	placed := false
	if pa != nil {
		undo, err := u.installPlugins(ctx, next.Name(), pa)
		if err != nil {
			return "", err
		}
		defer func() {
			if !placed {
				undo()
			}
		}()
	}

	files := u.files()
	if err := files.backup(u.goos, u.exe); err != nil {
		return "", err
	}
	// No rollback of this binary's own upgrade may run past this point: it
	// would put an older binary over the one going in.
	u.mu.Lock()
	defer u.mu.Unlock()
	u.pending = false
	// The marker goes first: a new binary that never reaches a hub is
	// rolled back, and one written over a binary still the old changes
	// nothing.
	if err := writePending(u.dataDir, pendingUpgrade{From: u.current, To: version}); err != nil {
		return "", fmt.Errorf("write the upgrade marker: %w", err)
	}
	if err := files.replace(u.goos, u.exe, next.Name()); err != nil {
		_ = os.Remove(filepath.Join(u.dataDir, upgradePendingFile))
		return "", err
	}
	keep, placed = true, true
	syncDir(dir)
	if pa != nil {
		u.prunePlugins(pa)
	}
	return got, nil
}

// files are the file calls of the swap: u.ops, or the os package's.
func (u *upgrader) files() fileOps {
	if u.ops.rename == nil {
		return osFileOps(u.goos)
	}
	return u.ops
}

// syncDir flushes dir's entries, so a rename in it survives a power cut. It
// is best effort: the rename is done either way.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// download writes the archive at url (what names it) to f, checking its
// size and SHA-256.
func (u *upgrader) download(ctx context.Context, url, sum string, f *os.File, what string) error {
	resp, err := u.get(ctx, url)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.ContentLength > u.maxArchive {
		return fmt.Errorf("%s is larger than %d MiB: refused", what, u.maxArchive>>20)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, u.maxArchive+1))
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	if n > u.maxArchive {
		return fmt.Errorf("%s is larger than %d MiB: refused", what, u.maxArchive>>20)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("checksum mismatch: the SHA-256 of %s is %s, the release's checksums.txt says %s; nothing was changed", what, got, sum)
	}
	return nil
}

// errUnpackedTooLarge ends the read of an archive that unpacks to more than
// its cap.
var errUnpackedTooLarge = errors.New("unpacked too large")

// unpackReader reads at most left bytes from r, and nothing once ctx is done.
type unpackReader struct {
	ctx  context.Context //nolint:containedctx // it bounds the reads of one extract
	r    io.Reader
	left int64
}

func (ur *unpackReader) Read(p []byte) (int, error) {
	if err := ur.ctx.Err(); err != nil {
		return 0, err
	}
	if ur.left <= 0 {
		return 0, errUnpackedTooLarge
	}
	if int64(len(p)) > ur.left {
		p = p[:ur.left]
	}
	n, err := ur.r.Read(p)
	ur.left -= int64(n)
	return n, err
}

// extract copies the hearth file of the tar.gz archive to out, reading no
// more than maxUnpacked bytes out of it, until ctx is done.
func (u *upgrader) extract(ctx context.Context, archive io.Reader, out io.Writer) error {
	gz, err := gzip.NewReader(bufio.NewReader(archive))
	if err != nil {
		return fmt.Errorf("read the archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(&unpackReader{ctx: ctx, r: gz, left: u.maxUnpacked})
	unpackErr := func(what string, err error) error {
		if errors.Is(err, errUnpackedTooLarge) {
			return fmt.Errorf("the archive unpacks to more than %d MiB: refused", u.maxUnpacked>>20)
		}
		return fmt.Errorf("%s: %w", what, err)
	}
	for {
		hd, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return errors.New("the archive holds no hearth binary")
		}
		if err != nil {
			return unpackErr("read the archive", err)
		}
		if strings.TrimPrefix(hd.Name, "./") != "hearth" || hd.Typeflag != tar.TypeReg {
			continue
		}
		if hd.Size > u.maxBinary {
			return fmt.Errorf("the archive's hearth is larger than %d MiB: refused", u.maxBinary>>20)
		}
		n, err := io.Copy(out, io.LimitReader(tr, u.maxBinary+1))
		if err != nil {
			return unpackErr("extract hearth", err)
		}
		if n > u.maxBinary {
			return fmt.Errorf("the archive's hearth is larger than %d MiB: refused", u.maxBinary>>20)
		}
		return nil
	}
}

// maxZipEntries caps the entries of a release zip looked through.
const maxZipEntries = 64

// extractZip copies the hearth.exe of the zip archive f (a Windows
// release) to out, reading no more than maxUnpacked bytes out of it, and
// at most maxBinary, whatever the zip's headers say, until ctx is done.
func (u *upgrader) extractZip(ctx context.Context, f *os.File, out io.Writer) error {
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("read the archive: %w", err)
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return fmt.Errorf("read the archive: %w", err)
	}
	if len(zr.File) > maxZipEntries {
		return fmt.Errorf("the archive holds %d files, over %d: refused", len(zr.File), maxZipEntries)
	}
	for _, zf := range zr.File {
		if strings.TrimPrefix(zf.Name, "./") != releaseBinary("windows") || !zf.Mode().IsRegular() {
			continue
		}
		if zf.UncompressedSize64 > uint64(u.maxBinary) { //nolint:gosec // maxBinary is positive
			return fmt.Errorf("the archive's hearth.exe is larger than %d MiB: refused", u.maxBinary>>20)
		}
		rc, err := zf.Open()
		if err != nil {
			return fmt.Errorf("read the archive: %w", err)
		}
		defer func() { _ = rc.Close() }()
		n, err := io.Copy(out, io.LimitReader(&unpackReader{ctx: ctx, r: rc, left: u.maxUnpacked}, u.maxBinary+1))
		if errors.Is(err, errUnpackedTooLarge) {
			return fmt.Errorf("the archive unpacks to more than %d MiB: refused", u.maxUnpacked>>20)
		}
		if err != nil {
			return fmt.Errorf("extract hearth.exe: %w", err)
		}
		if n > u.maxBinary {
			return fmt.Errorf("the archive's hearth.exe is larger than %d MiB: refused", u.maxBinary>>20)
		}
		return nil
	}
	return errors.New("the archive holds no hearth.exe")
}

// binaryVersion runs `path version` and returns the version it prints
// first ("hearth v0.1.0").
func binaryVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, upgradeVersionTimeout)
	defer cancel()
	var out []byte
	var err error
	// A child another goroutine forked while the new binary was still open
	// for writing holds that fd until it execs, and exec then fails with
	// ETXTBSY (golang/go#22315): try again shortly.
	for try := 0; ; try++ {
		out, err = exec.CommandContext(ctx, path, "version").Output()
		if !errors.Is(err, syscall.ETXTBSY) || try == 4 {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(try+1) * 50 * time.Millisecond):
		}
	}
	if err != nil {
		return "", fmt.Errorf("the new binary does not run on this device (%s/%s): %w", runtime.GOOS, runtime.GOARCH, err)
	}
	line, _, _ := strings.Cut(string(out), "\n")
	v, ok := strings.CutPrefix(strings.TrimSpace(line), "hearth ")
	if !ok {
		return "", fmt.Errorf("the new binary printed no version: %q", line)
	}
	return v, nil
}

// readOnlyHint explains a read-only binary directory: the service unit of
// an older installer.
func readOnlyHint(err error) string {
	if errors.Is(err, syscall.EROFS) || errors.Is(err, os.ErrPermission) {
		return " (re-run the installer on the device once: its service unit lets the agent replace its binary)"
	}
	return ""
}

// upgradePendingFile, in the data directory, marks an upgrade whose new
// binary no hub has welcomed yet.
const upgradePendingFile = "upgrade-pending"

// maxUpgradeStarts is how many times an upgraded agent may start without
// being welcomed by a hub before it puts the previous binary back.
const maxUpgradeStarts = 3

// noHubRollback is how long an upgraded agent that stays up may run without
// a hub welcoming it before it puts the previous binary back.
const noHubRollback = 5 * time.Minute

// upgradeRolledBackFile, in the data directory, holds the release a
// rollback put the agent back from, until a hub has been told.
const upgradeRolledBackFile = "upgrade-rolled-back"

// pendingUpgrade is the content of upgradePendingFile.
type pendingUpgrade struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Starts int    `json:"starts"`
}

func writePending(dataDir string, p pendingUpgrade) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return replaceFile(dataDir, upgradePendingFile, b)
}

// rolledBack is the error of Run when the upgraded binary never reached a
// hub and the previous one is back in place: it is ErrUpgraded, for the
// service manager to start that one.
type rolledBack struct{ from, to, within string }

func (e *rolledBack) Error() string {
	return fmt.Sprintf("the upgraded agent (%s) reached no hub in %s; the previous binary (%s) is back, "+
		"exiting so the service manager starts it", e.to, e.within, e.from)
}

func (e *rolledBack) Is(target error) bool { return target == ErrUpgraded }

// started counts a start of the agent while an upgrade is pending. After
// maxUpgradeStarts it moves <exe>.prev back over the executable and returns
// a rolledBack error: the caller exits for the service manager to start the
// previous binary. It also reads what an earlier rollback left to tell the
// hub.
func (u *upgrader) started(ctx context.Context, log *slog.Logger) error {
	if u == nil || u.dataDir == "" {
		return nil
	}
	if u.exe != "" {
		// What a rollback on Windows moved aside, not running any more.
		if err := u.files().removeIfThere(u.exe + failedSuffix); err != nil {
			log.WarnContext(ctx, "remove a rolled back binary", "err", err)
		}
	}
	path := filepath.Join(u.dataDir, upgradePendingFile)
	u.readRollback(ctx, log, path)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var p pendingUpgrade
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err != nil {
		log.WarnContext(ctx, "ignoring an unreadable upgrade marker", "path", path, "err", err)
		_ = os.Remove(path)
		return nil
	}
	p.Starts++
	if p.Starts <= maxUpgradeStarts {
		if err := writePending(u.dataDir, p); err != nil {
			log.WarnContext(ctx, "count the start of the upgraded agent", "err", err)
		}
		u.pending, u.marker = true, p
		log.InfoContext(ctx, "upgraded agent starting; waiting for a hub to welcome it",
			"from", p.From, "version", p.To, "start", strconv.Itoa(p.Starts)+"/"+strconv.Itoa(maxUpgradeStarts))
		return nil
	}
	return u.rollBack(ctx, log, p, strconv.Itoa(maxUpgradeStarts)+" starts")
}

// readRollback reads the rollback record an earlier rollback left for the
// hub. A record is stale, and removed, when an upgrade is pending (pending
// names its marker): a newer upgrade came since, which a binary from before
// the record existed did not report. So is one naming a release no newer
// than the one running.
func (u *upgrader) readRollback(ctx context.Context, log *slog.Logger, pending string) {
	rec := filepath.Join(u.dataDir, upgradeRolledBackFile)
	b, err := os.ReadFile(rec)
	if err != nil {
		return
	}
	v := strings.TrimSpace(string(b))
	_, perr := os.Stat(pending)
	stale := !release.Tag.MatchString(v) || perr == nil ||
		(release.Tag.MatchString(u.current) && release.Compare(v, u.current) <= 0)
	if !stale {
		u.rolledBackFrom = v
		return
	}
	if err := os.Remove(rec); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.WarnContext(ctx, "remove a stale rollback record", "err", err)
	}
}

// rollBack removes the marker of the pending upgrade p and moves
// <exe>.prev back over the executable. Once it is back, it records p.To
// for the previous binary to tell the hub, and returns a rolledBack error;
// nil if it could not be put back.
func (u *upgrader) rollBack(ctx context.Context, log *slog.Logger, p pendingUpgrade, within string) error {
	_ = os.Remove(filepath.Join(u.dataDir, upgradePendingFile))
	if u.exe == "" {
		return nil
	}
	if err := u.files().restore(u.goos, u.exe); err != nil {
		log.ErrorContext(ctx, "the upgraded agent reached no hub, and the previous binary cannot be put back", "err", err)
		return nil
	}
	syncDir(filepath.Dir(u.exe))
	if release.Tag.MatchString(p.To) {
		if err := replaceFile(u.dataDir, upgradeRolledBackFile, []byte(p.To+"\n")); err != nil {
			log.WarnContext(ctx, "record the rollback for the hub", "err", err)
		}
	}
	log.ErrorContext(ctx, "the upgraded agent reached no hub; put the previous binary back",
		"from", p.From, "version", p.To, "within", within)
	return &rolledBack{from: p.From, to: p.To, within: within}
}

// watchWelcome rolls a pending upgrade back if no hub welcomes the agent
// within u.noHub, then calls stop with the rolledBack error for the agent
// to exit. The function it returns ends the watch and waits for it: Run
// calls it on its way out.
func (u *upgrader) watchWelcome(ctx context.Context, log *slog.Logger, stop func(error)) func() {
	if u == nil {
		return func() {}
	}
	u.mu.Lock()
	pending := u.pending
	u.mu.Unlock()
	if !pending {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTimer(u.noHub)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		if !u.pending || ctx.Err() != nil {
			return
		}
		u.pending = false
		if err := u.rollBack(ctx, log, u.marker, u.noHub.String()); err != nil {
			stop(err)
		}
	}()
	return func() { cancel(); <-done }
}

// welcomed confirms a pending upgrade: a hub welcomed the new binary. It
// also drops the rollback record the Hello told the hub.
func (u *upgrader) welcomed(ctx context.Context, log *slog.Logger) {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.rolledBackFrom != "" {
		if err := os.Remove(filepath.Join(u.dataDir, upgradeRolledBackFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.WarnContext(ctx, "remove the rollback record", "err", err)
		} else {
			u.rolledBackFrom = ""
		}
	}
	if !u.pending && !u.markerLeft {
		return
	}
	// Confirmed, whether or not the marker goes: a hub welcomed this
	// binary, so the no-hub rollback must not put the old one back.
	confirmed := u.pending
	u.pending = false
	if err := os.Remove(filepath.Join(u.dataDir, upgradePendingFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		u.markerLeft = true
		log.WarnContext(ctx, "remove the upgrade marker; retrying at the next Welcome", "err", err)
	} else {
		u.markerLeft = false
	}
	if confirmed {
		log.InfoContext(ctx, "upgrade confirmed: a hub welcomed the new binary")
	}
}

// handleUpgrade runs req on its own goroutine in execs, one upgrade at a
// time, and sends its result. Once the new binary is in place the agent
// exits (ErrUpgraded), whether or not the result could be sent: it already
// is the new version on disk.
func (r *runner) handleUpgrade(ctx context.Context, req *agentv1.UpgradeRequest, execs *sync.WaitGroup,
	send func(context.Context, *agentv1.AgentMessage) bool,
) {
	reply := func(res *agentv1.UpgradeResult) bool {
		return send(ctx, &agentv1.AgentMessage{Payload: &agentv1.AgentMessage_UpgradeResult{UpgradeResult: res}})
	}
	if !r.upgrading.CompareAndSwap(false, true) {
		execs.Go(func() {
			reply(&agentv1.UpgradeResult{Id: req.GetId(), Denied: true, Error: "an upgrade is already running"})
		})
		return
	}
	execs.Go(func() {
		defer r.upgrading.Store(false)
		r.log.InfoContext(ctx, "upgrade request", "id", req.GetId(), "version", req.GetVersion())
		res := r.upgrader.upgrade(ctx, req)
		r.log.InfoContext(ctx, "upgrade result", "id", req.GetId(), "version", req.GetVersion(), "url", res.GetUrl(),
			"sha256", res.GetSha256(), "ok", res.GetOk(), "denied", res.GetDenied(), "error", res.GetError())
		// Once send returns true, sendLoop took the result and sends it
		// before it looks at Run's context again.
		reply(res)
		if res.GetOk() {
			r.stop(ErrUpgraded)
		}
	})
}
