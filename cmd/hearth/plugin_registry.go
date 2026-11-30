// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/gvart/hearth/internal/cluster"
	"github.com/gvart/hearth/internal/hub"
	"github.com/gvart/hearth/internal/pki"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// Hub plugins (#75, plugin-ecosystem.md §1, §2), the CLI's side: `hearth
// plugin search|install|enable|update|settings|remove|reload` on a hub
// host, `hearth plugin index add|remove|list` for the indexes the hub
// reads besides the built-in ones, and `hearth plugin index keygen|sign|
// verify` for whoever publishes an index. What is installed is a row of the
// cluster's store: every master runs it.

// registrySyncEvery is how often a hub applies what is installed: a
// change from another hub or `hearth plugin`, a drop-in changed on disk.
const registrySyncEvery = 2 * time.Second

// signingKeyEnv holds an index signing key, the base64 of an Ed25519 seed,
// for `hearth plugin index sign`.
const signingKeyEnv = "HEARTH_PLUGIN_INDEX_SIGNING_KEY"

// indexLocation is an index's location as given, a relative file path made
// absolute: every hub reads it from there.
func indexLocation(s string) string {
	if strings.Contains(s, "://") || filepath.IsAbs(s) {
		return s
	}
	if abs, err := filepath.Abs(s); err == nil {
		return abs
	}
	return s
}

// parseRefresh parses --plugin-index-refresh: a duration, or off (0);

// empty is the default.
func parseRefresh(s string) (time.Duration, error) {
	if s == "" {
		return plugins.DefaultRefreshEvery, nil
	}
	if strings.EqualFold(s, "off") || s == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < time.Minute {
		return 0, fmt.Errorf("--plugin-index-refresh %q: want a duration of a minute or more, or off", s)
	}
	return d, nil
}

// pluginsBundleEnv names the plugins archive, or the directory holding it,
// as --plugins-bundle does.
const pluginsBundleEnv = "HEARTH_PLUGINS_BUNDLE"

// newRegistrySync runs the hub plugins installed in st on mgr, on a master,
// taking official modules from bundle first.
func newRegistrySync(dataDir string, st *store.Store, mgr *plugins.Manager, bundle *plugins.Bundle, log *slog.Logger) *plugins.RegistrySync {
	return &plugins.RegistrySync{
		Installs: plugins.Installs{Store: st}, Cache: plugins.NewModuleCache(dataDir), DataDir: dataDir, Manager: mgr,
		Revoked: &plugins.RevokedSet{}, Bundle: bundle, Log: log.With("component", "plugins"),
	}
}

// cliSources are the indexes, as the hub of dataDir reads them: its
// plugins archive is where HEARTH_PLUGINS_BUNDLE says, or the default.
func cliSources(st *store.Store, dataDir string) *plugins.Sources {
	return &plugins.Sources{Builtin: plugins.BuiltinRegistries(plugins.HubBundle(os.Getenv(pluginsBundleEnv), dataDir)), Store: st}
}

// pluginHolder is the node id of this hub, which holds what it installs:
// empty off a cluster. A storage-only member serves no module and runs no
// hub plugin: it refuses.
func pluginHolder(dataDir string) (string, error) {
	if !cluster.IsMember(dataDir) {
		return "", nil
	}
	if _, err := os.Stat(filepath.Join(dataDir, pki.CAKeyFile)); err != nil {
		return "", errors.New("this hub is not a master of its cluster: install the plugin on a master's host, or in the web UI")
	}
	return cluster.NodeID(dataDir, "", "")
}

func newPluginSearchCmd() *cobra.Command {
	var dataDir, index string
	cmd := &cobra.Command{
		Use:   "search [text]",
		Short: "List the plugins the plugin indexes offer",
		Long: "List the newest version of each plugin each index offers (the official and community ones built in,\n" +
			"and those added with `hearth plugin index add`) whose name or description holds text, if given.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			st, err := openExistingHubStore(ctx, dataDir)
			if err != nil {
				return err
			}
			defer st.Close()
			fetched, err := cliSources(st, dataDir).FetchAll(ctx)
			if err != nil {
				return err
			}
			if len(fetched) == 0 {
				return fmt.Errorf("%w: add one with `hearth plugin index add`", plugins.ErrRegistryOff)
			}
			q := ""
			if len(args) == 1 {
				q = strings.ToLower(args[0])
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "PLUGIN\tVERSION\tTIER\tINDEX\tHTTP ACCESS\tDESCRIPTION")
			n := 0
			var notes []string
			for _, f := range fetched {
				if index != "" && f.Registry.ID() != index {
					continue
				}
				if errors.Is(f.Err, plugins.ErrIndexNotPublished) {
					notes = append(notes, fmt.Sprintf("Index %s is not published yet.", f.Registry.ID()))
					continue
				}
				if f.Err != nil {
					notes = append(notes, fmt.Sprintf("Cannot read index %s: %v", f.Registry.ID(), f.Err))
					continue
				}
				if f.Warning != "" {
					notes = append(notes, fmt.Sprintf("Index %s: %s", f.Registry.ID(), f.Warning))
				}
				for _, e := range f.Index.Newest() {
					if q != "" && !strings.Contains(strings.ToLower(e.Name+" "+e.Description), q) {
						continue
					}
					n++
					desc := e.Description
					if f.Registry.Unavailable(e) != nil {
						desc = "(not available offline: install the plugins archive) " + desc
					}
					_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", e.Name, e.Version, f.Registry.TierName(), f.Registry.ID(),
						hostAccess(e.Host), desc)
				}
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if n == 0 {
				notes = append(notes, "No plugin matches.")
			}
			for _, s := range notes {
				if _, err := fmt.Fprintln(out, s); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", defaultDataDir("hub"), "hub data directory (env HEARTH_DATA_DIR)")
	cmd.Flags().StringVar(&index, "index", "", "only this index: official, community, or an added index's URL")
	return cmd
}

// hostAccess says what an entry may reach outside its sandbox.
func hostAccess(g plugins.HostGrants) string {
	if hosts := plugins.HTTPAllow(g); len(hosts) > 0 {
		return strings.Join(hosts, ",")
	}
	return "none"
}

// describeChange prints what c grants: where it is from, its entry with its
// settings, and every host the operator added or dropped, named as such.
func describeChange(out io.Writer, c plugins.Change) {
	e := c.Effective()
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	row := func(k, v string) {
		if v != "" {
			_, _ = fmt.Fprintf(w, "  %s\t%s\n", k, v)
		}
	}
	row("Plugin", e.Name+" "+e.Version)
	row("Tier", tierLine(c.Tier))
	switch c.Kind {
	case plugins.KindRepo:
		row("Repo", fmt.Sprintf("%s (id %d), release %s", e.Repo, e.RepoID, c.Tag))
	case plugins.KindDropIn:
		row("Drop-in", c.Source+", files digest "+c.FilesDigest)
	default:
		row("Index", c.Source)
	}
	row("Description", e.Description)
	row("Author", e.Author)
	row("License", e.License)
	row("Homepage", e.Homepage)
	if e.Runtime == plugins.RuntimeWasm {
		row("Module", "wasm, sha256 "+e.SHA256)
		row("Memory", fmt.Sprintf("%d MiB at most", e.MemoryMiB()))
	} else {
		row("Program", e.Runtime+", sha256 "+e.SHA256+" (a child process of the hub, as its user: no sandbox)")
	}
	row("HTTP access", hostAccess(e.Host))
	for _, h := range c.Settings.AddHosts {
		row("Added by you", h+" (the index does not grant it)")
	}
	for _, h := range c.Settings.DropHosts {
		row("Dropped by you", h)
	}
	if c.Settings.Args != nil {
		row("Args (yours)", fmt.Sprintf("%q", *c.Settings.Args))
	} else if len(e.Args) > 0 {
		row("Args", fmt.Sprintf("%q", e.Args))
	}
	row("Capabilities", strings.Join(e.Capabilities, ", "))
	row("Commands", strings.Join(plugins.CommandList(e.Commands), ", "))
	row("Permissions", strings.Join(plugins.AtomTexts(e.Atoms()), ", "))
	if c.Previous != nil {
		added := plugins.AtomTexts(c.Grown())
		if len(added) == 0 {
			added = []string{"none"}
		}
		row("New permissions", strings.Join(added, ", "))
	}
	risk := e.Risk()
	row("Risk", strings.ToUpper(risk.Level))
	for _, reason := range risk.Reasons {
		row("", "- "+reason)
	}
	_ = w.Flush()
}

// tierLine says what a tier means for whoever installs from it.
func tierLine(tier string) string {
	switch tier {
	case plugins.TierOfficial:
		return "official: built and signed by the Hearth project"
	case plugins.TierCommunity:
		return "community: listed in the community index after review; signed by the project, written by others"
	}
	return "CUSTOM: not reviewed by anyone; run it only if you trust its author"
}

// settingsFlags set a hub plugin's settings (#420).
type settingsFlags struct {
	args, addHosts, dropHosts []string
	noArgs, reset             bool
}

func addSettingsFlags(cmd *cobra.Command, f *settingsFlags, reset string) {
	cmd.Flags().StringArrayVar(&f.args, "arg", nil, "an arg to start the plugin with, instead of the index's; repeatable, in order (audited: not for secrets)")
	cmd.Flags().BoolVar(&f.noArgs, "no-args", false, "start the plugin with no args, whatever the index says")
	cmd.Flags().StringArrayVar(&f.addHosts, "allow-host", nil,
		"a host:port the plugin may reach besides those the index grants, such as a device on your LAN; repeatable, no wildcards")
	cmd.Flags().StringArrayVar(&f.dropHosts, "drop-host", nil, "a host:port the index grants that the plugin may not reach; repeatable")
	if reset != "" {
		cmd.Flags().BoolVar(&f.reset, "reset-settings", false, reset)
	}
}

// apply is base changed by f: the installed plugin's settings, unless
// --reset-settings, with the flags' on top.
func (f settingsFlags) apply(base plugins.Settings) (plugins.Settings, error) {
	if f.noArgs && len(f.args) > 0 {
		return plugins.Settings{}, errors.New("--no-args and --arg contradict")
	}
	s := base
	if f.reset {
		s = plugins.Settings{}
	}
	if f.noArgs {
		s.Args = &[]string{}
	} else if len(f.args) > 0 {
		a := slices.Clone(f.args)
		s.Args = &a
	}
	drop := func(list []string, h string) []string {
		n, err := plugins.CheckHost(h)
		return slices.DeleteFunc(slices.Clone(list), func(x string) bool { return err == nil && x == n })
	}
	for _, h := range f.addHosts {
		s.DropHosts = drop(s.DropHosts, h)
		s.AddHosts = append(slices.Clone(s.AddHosts), h)
	}
	for _, h := range f.dropHosts {
		s.AddHosts = drop(s.AddHosts, h)
		s.DropHosts = append(slices.Clone(s.DropHosts), h)
	}
	return s, nil
}

// confirm asks a yes or no question on in; anything but y or yes is no.
func confirm(in io.Reader, out io.Writer, question string) (bool, error) {
	if _, err := fmt.Fprintf(out, "%s [y/N] ", question); err != nil {
		return false, err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes", nil
}

// registryChangeFlags are those of install, enable and update.
type registryChangeFlags struct {
	dataDir, version, index string
	yes, dryRun             bool
	allowDowngrade          bool
	settings                settingsFlags
}

func newPluginInstallCmd() *cobra.Command {
	var f registryChangeFlags
	cmd := &cobra.Command{
		Use:   "install <name | github.com/owner/repo[@tag]>",
		Short: "Install a hub plugin from a plugin index or a GitHub release",
		Long: "Install a WASM plugin an index offers, or the release of a GitHub repo (tier custom: its release holds\n" +
			"hearth-plugin.yaml and the module it names). The hub checks the index's signature or pins the repo's id,\n" +
			"the tag and the module's SHA-256, shows what the plugin may do (its commands and the hosts it may reach)\n" +
			"and asks before it installs. The install is the dangerous policy action plugin.registry.install, audited\n" +
			"with the tier and the source. Every master of the cluster runs it within seconds. Run it on a master's\n" +
			"host, as the hub's user.",
		Example: "  hearth plugin install pihole\n" +
			"  hearth plugin install relay --index https://plugins.example.com/index.json --allow-host 192.168.1.50:80\n" +
			"  hearth plugin install github.com/acme/hearth-lamp@v1.2.0",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRegistryChange(cmd, f, policy.PluginRegistryInstall, args[0], false)
		},
	}
	addChangeFlags(cmd, &f)
	cmd.Flags().StringVar(&f.index, "index", "", "install from this index: official, community, or an added index's URL (default: the first that lists it)")
	addSettingsFlags(cmd, &f.settings, "")
	return cmd
}

func newPluginEnableCmd() *cobra.Command {
	var f registryChangeFlags
	cmd := &cobra.Command{
		Use:   "enable <name>",
		Short: "Run a drop-in plugin of <data-dir>/plugins.d, or approve it again once changed",
		Long: "Run the plugin of <data-dir>/plugins.d/<name>/ (its manifest hearth-plugin.yaml, protocol 1, and its\n" +
			"files): tier custom, an exec plugin or a WASM one. The hub pins a digest of every file of the directory;\n" +
			"once one changes, or becomes writable by others, it stops the plugin until you enable it again. Only\n" +
			"the hub whose data dir holds it runs it. The dangerous policy action plugin.registry.install (or\n" +
			".update, when approved again), audited with the digest. `hearth plugin reload` lists the drop-ins.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRegistryChange(cmd, f, policy.PluginRegistryInstall, args[0], true)
		},
	}
	cmd.Flags().StringVar(&f.dataDir, "data-dir", defaultDataDir("hub"), "hub data directory (env HEARTH_DATA_DIR)")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "do not ask before enabling")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "decide and audit the change without making it")
	return cmd
}

func newPluginUpdateCmd() *cobra.Command {
	var f registryChangeFlags
	cmd := &cobra.Command{
		Use:   "update <name>",
		Short: "Update a hub plugin from where it was installed",
		Long: "Update an installed plugin to the newest version its index or repo offers, or to --version. Never\n" +
			"automatic: `hearth plugin list` says when an update is available. An older version is refused unless\n" +
			"--allow-downgrade; a repo renamed or transferred since is refused. The update is the dangerous policy\n" +
			"action plugin.registry.update, audited. It keeps the plugin's settings (its args, and the hosts you\n" +
			"added or dropped), shown before it asks; --arg, --allow-host and --drop-host change them,\n" +
			"--reset-settings starts from the index's.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRegistryChange(cmd, f, policy.PluginRegistryUpdate, args[0], false)
		},
	}
	addChangeFlags(cmd, &f)
	cmd.Flags().BoolVar(&f.allowDowngrade, "allow-downgrade", false, "allow an older version than the one installed")
	addSettingsFlags(cmd, &f.settings, "drop the plugin's settings: run the new version as its index entry says, unless other flags change it")
	return cmd
}

func addChangeFlags(cmd *cobra.Command, f *registryChangeFlags) {
	cmd.Flags().StringVar(&f.dataDir, "data-dir", defaultDataDir("hub"), "hub data directory (env HEARTH_DATA_DIR)")
	cmd.Flags().StringVar(&f.version, "version", "", "the version to install (default: the newest)")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "do not ask before installing")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "decide and audit the change without making it")
}

func runRegistryChange(cmd *cobra.Command, f registryChangeFlags, action policy.Action, name string, dropIn bool) error {
	ctx, out := cmd.Context(), cmd.OutOrStdout()
	if err := plugins.CheckInstaller(f.dataDir); err != nil {
		return err
	}
	holder, err := pluginHolder(f.dataDir)
	if err != nil {
		return err
	}
	st, err := openExistingHubStore(ctx, f.dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	p := plugins.Planner{Installs: plugins.Installs{Store: st}, Sources: cliSources(st, f.dataDir), DataDir: f.dataDir}
	var c plugins.Change
	switch {
	case action == policy.PluginRegistryUpdate:
		c, err = p.Update(ctx, name, f.version, f.allowDowngrade)
	case dropIn:
		c, err = p.DropIn(ctx, name)
	case plugins.IsRepoRef(name):
		ref, perr := plugins.ParseRepoRef(name)
		if perr != nil {
			return perr
		}
		c, err = p.Repo(ctx, ref)
	default:
		c, err = p.Index(ctx, f.index, name, f.version)
	}
	if err != nil {
		return err
	}
	if c.Kind != plugins.KindDropIn {
		var base plugins.Settings
		if c.Previous != nil {
			base = c.Previous.Settings
		}
		set, err := f.settings.apply(base)
		if err != nil {
			return err
		}
		if c, err = c.WithSettings(set); err != nil {
			return err
		}
	}
	module, err := c.Module(ctx)
	if err != nil {
		return err
	}
	verb := "Install"
	switch {
	case c.Kind == plugins.KindDropIn && c.Previous != nil:
		verb = "Approve again, changed on disk,"
	case c.Kind == plugins.KindDropIn:
		verb = "Enable"
	case c.Downgrade():
		verb = "DOWNGRADE " + c.Previous.Entry.Version + " to"
	case c.Previous != nil:
		verb = "Update " + c.Previous.Entry.Version + " to"
	}
	if _, err := fmt.Fprintf(out, "%s %s %s, from %s:\n", verb, c.Entry.Name, c.Entry.Version, c.Source); err != nil {
		return err
	}
	describeChange(out, c)
	if !f.yes && !f.dryRun {
		where := "It runs in the hub's WASM sandbox with only the access above."
		if c.Entry.Runtime != plugins.RuntimeWasm {
			where = "It runs as a process of the hub, with the hub's access."
		}
		ok, err := confirm(cmd.InOrStdin(), out, where+" "+strings.SplitN(verb, " ", 2)[0]+" it?")
		if err != nil {
			return err
		}
		if !ok {
			_, err := fmt.Fprintln(out, "Nothing was changed.")
			return err
		}
	}
	in := c.Installed(policy.ActorAdmin+"/"+adminActor(), holder, time.Now())
	done, err := adminDo(ctx, f.dataDir, st, out, f.dryRun, c.Request(), func(ctx context.Context) error {
		if module != nil {
			// The other masters fetch it from this hub.
			if err := hub.NewPluginBlobs(f.dataDir).Put(module, c.Entry.SHA256); err != nil {
				return err
			}
		}
		return p.Installs.Put(ctx, in)
	})
	if errors.Is(err, store.ErrSchemaTooOld) {
		return errors.New("the hub cluster's database predates replicated hub plugins: upgrade every hub of the cluster first")
	}
	if err != nil || !done {
		return err
	}
	_, err = fmt.Fprintf(out, "Installed %s %s (%s). The running hubs start it within seconds; `hearth plugin list` shows it.\n",
		c.Entry.Name, c.Entry.Version, c.Tier)
	return err
}

func newPluginSettingsCmd() *cobra.Command {
	var (
		dataDir     string
		yes, dryRun bool
		f           settingsFlags
	)
	cmd := &cobra.Command{
		Use:   "settings <name>",
		Short: "Change the args and allowed hosts of a hub plugin",
		Long: "Change an installed plugin's settings: its args (--arg, --no-args), and the hosts it may reach besides\n" +
			"those its entry grants (--allow-host) or not of those (--drop-host). The flags change the settings it\n" +
			"has; --reset-settings starts from none. The plugin keeps its release; the running hubs restart it with\n" +
			"the new settings within seconds. The dangerous policy action plugin.registry.settings, audited with\n" +
			"every host you added. A drop-in takes its settings from its manifest. Run it on a hub host.",
		Example: "  hearth plugin settings relay --allow-host 192.168.1.50:80\n  hearth plugin settings relay --reset-settings",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			if err := plugins.CheckInstaller(dataDir); err != nil {
				return err
			}
			db, err := openExistingHubStore(ctx, dataDir)
			if err != nil {
				return err
			}
			defer db.Close()
			p := plugins.Planner{Installs: plugins.Installs{Store: db}, Sources: cliSources(db, dataDir), DataDir: dataDir}
			in, ok, err := p.Installs.Get(ctx, args[0])
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("plugin %s: %w (see `hearth plugin list`)", args[0], plugins.ErrNotInstalled)
			}
			set, err := f.apply(in.Settings)
			if err != nil {
				return err
			}
			c, err := p.Settings(ctx, in.Entry.Name, set)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(out, "Change the settings of %s %s: it would run with\n", c.Entry.Name, c.Entry.Version); err != nil {
				return err
			}
			describeChange(out, c)
			if !yes && !dryRun {
				ok, err := confirm(cmd.InOrStdin(), out, "Change them?")
				if err != nil {
					return err
				}
				if !ok {
					_, err := fmt.Fprintln(out, "Nothing was changed.")
					return err
				}
			}
			done, err := adminDo(ctx, dataDir, db, out, dryRun, c.Request(), func(ctx context.Context) error {
				return p.Installs.Reconfigure(ctx, c.Entry.Name, c.Settings)
			})
			if err != nil || !done {
				return err
			}
			_, err = fmt.Fprintf(out, "Changed the settings of %s. The running hubs restart it within seconds.\n", c.Entry.Name)
			return err
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", defaultDataDir("hub"), "hub data directory (env HEARTH_DATA_DIR)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask before changing them")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "decide and audit the change without making it")
	addSettingsFlags(cmd, &f, "start from no settings: the index entry's args and hosts, unless other flags change them")
	return cmd
}

func newPluginRemoveCmd() *cobra.Command {
	var (
		dataDir string
		dryRun  bool
	)
	cmd := &cobra.Command{
		Use:   "remove <name>",
		Short: "Uninstall a hub plugin",
		Long: "Uninstall a hub plugin, from any source: the running hubs stop it within seconds. A drop-in's files\n" +
			"stay in plugins.d. The safe policy action plugin.registry.remove, audited.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			db, err := openExistingHubStore(ctx, dataDir)
			if err != nil {
				return err
			}
			defer db.Close()
			ins := plugins.Installs{Store: db}
			in, ok, err := ins.Get(ctx, args[0])
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("plugin %s: %w (see `hearth plugin list`)", args[0], plugins.ErrNotInstalled)
			}
			done, err := adminDo(ctx, dataDir, db, out, dryRun, plugins.RemoveRequest(in), func(ctx context.Context) error {
				return ins.Remove(ctx, in.Entry.Name)
			})
			if err != nil || !done {
				return err
			}
			if err := hub.RemovePluginBlob(ctx, db, hub.NewPluginBlobs(dataDir), in.Entry.SHA256); err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "Removed %s %s.\n", in.Entry.Name, in.Entry.Version)
			return err
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", defaultDataDir("hub"), "hub data directory (env HEARTH_DATA_DIR)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "decide and audit the removal without removing")
	return cmd
}

func newPluginReloadCmd() *cobra.Command {
	var dataDir string
	cmd := &cobra.Command{
		Use:   "reload",
		Short: "List the drop-ins of plugins.d, and what the hub does with each",
		Long: "Scan <data-dir>/plugins.d as the running hub does every few seconds, and say of each drop-in whether\n" +
			"it runs, is not enabled yet (`hearth plugin enable`), changed on disk since it was enabled (enable it\n" +
			"again), or cannot run, and why.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			found, err := plugins.ScanDropIns(dataDir)
			if err != nil {
				return err
			}
			if len(found) == 0 {
				_, err := fmt.Fprintf(out, "No drop-in in %s.\n", plugins.DropInsDir(dataDir))
				return err
			}
			db, err := openExistingHubStore(ctx, dataDir)
			if err != nil {
				return err
			}
			defer db.Close()
			list, err := plugins.Installs{Store: db}.List(ctx)
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "DROP-IN\tVERSION\tSTATE\tDIGEST")
			for _, d := range found {
				state := "not enabled: `hearth plugin enable " + d.Name + "`"
				if i := slices.IndexFunc(list, func(in plugins.Installed) bool { return in.Entry.Name == d.Name }); i >= 0 {
					switch in := list[i]; {
					case in.Kind != plugins.KindDropIn:
						state = "a plugin of that name is installed from " + in.Source
					case in.Digest != d.Digest:
						state = "changed on disk: stopped until `hearth plugin enable " + d.Name + "` again"
					default:
						state = "enabled"
					}
				}
				if d.Err != nil {
					state = "cannot run: " + d.Err.Error()
				}
				digest := d.Digest
				if len(digest) > 12 {
					digest = digest[:12]
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", d.Name, d.Manifest.Version, state, digest)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", defaultDataDir("hub"), "hub data directory (env HEARTH_DATA_DIR)")
	return cmd
}

// listInstalled prints the hub plugins installed in st, and the updates
// their indexes offer.
func listInstalled(ctx context.Context, out io.Writer, st *store.Store, dataDir string) error {
	list, err := plugins.Installs{Store: st}.List(ctx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	src := cliSources(st, dataDir)
	updates := map[string]string{}
	var notes []string
	fetched := map[string]bool{}
	for _, in := range list {
		if in.Kind != plugins.KindIndex || fetched[in.Source] {
			continue
		}
		fetched[in.Source] = true
		reg, err := src.Registry(ctx, in.Source)
		if err == nil {
			var idx *plugins.Index
			if idx, _, err = src.Fetch(ctx, reg); err == nil {
				for _, u := range plugins.Updates(idx, in.Source, list) {
					updates[u.Name] = u.Available
				}
			}
		}
		if err != nil {
			notes = append(notes, "Cannot check "+in.Source+" for updates: "+err.Error())
		}
	}
	if _, err := fmt.Fprintln(out, "\nHub plugins (run on every master):"); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PLUGIN\tVERSION\tUPDATE\tTIER\tSOURCE\tSHA256\tHTTP ACCESS\tINSTALLED")
	for _, in := range list {
		u := updates[in.Entry.Name]
		if u == "" {
			u = "-"
		}
		tier := in.Tier
		if in.Revoked != "" {
			tier += " REVOKED: " + in.Revoked
		}
		sum := in.Entry.SHA256
		if len(sum) > 12 {
			sum = sum[:12]
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s by %s\n", in.Entry.Name, in.Entry.Version, u, tier,
			in.Kind+":"+in.Source, sum, hostAccess(in.Effective().Host), in.InstalledAt.Local().Format(time.DateTime), in.InstalledBy)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, n := range notes {
		if _, err := fmt.Fprintln(out, n); err != nil {
			return err
		}
	}
	return nil
}

func newPluginIndexCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "index",
		Short: "The plugin indexes the hub reads, and making and signing one",
		Long: "The hub reads the official and community indexes built in, and those an admin adds (add, remove,\n" +
			"list): tier custom, each with the keys its signature must verify with. A plugin index is a JSON file\n" +
			"(format 2, see docs/plugins.md) served with its signature, <index>.sig: keygen makes a signing key,\n" +
			"sign signs an index with it, verify checks a signature with a public key.",
	}
	cmd.AddCommand(newIndexAddCmd(), newIndexRemoveCmd(), newIndexListCmd(), newIndexKeygenCmd(), newIndexSignCmd(), newIndexVerifyCmd())
	return cmd
}

func newIndexAddCmd() *cobra.Command {
	var (
		dataDir string
		keys    []string
		dryRun  bool
	)
	cmd := &cobra.Command{
		Use:   "add <url>",
		Short: "Add a custom plugin index",
		Long: "Add an index (an https URL or a file path) the hub installs plugins from, tier custom, with the keys its\n" +
			"signature must verify with. The hub reads it first, and refuses one that does not verify. The dangerous\n" +
			"policy action plugin.index.add, audited with the key ids. Every hub of the cluster reads it.",
		Example: "  hearth plugin index add https://plugins.example.com/index.json --key <base64 Ed25519 public key>",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			reg, err := plugins.NewRegistry(indexLocation(args[0]), keys)
			if err != nil {
				return err
			}
			db, err := openExistingHubStore(ctx, dataDir)
			if err != nil {
				return err
			}
			defer db.Close()
			if err := cliSources(db, dataDir).CanAdd(ctx, reg.Source); err != nil {
				return err
			}
			idx, err := reg.Fetch(ctx)
			if err != nil {
				return err
			}
			ids := make([]string, 0, len(reg.Keys))
			for _, k := range reg.Keys {
				ids = append(ids, plugins.KeyID(k))
			}
			done, err := adminDo(ctx, dataDir, db, out, dryRun, policy.Request{
				Action: policy.PluginIndexAdd, Target: reg.Source,
				Detail: map[string]any{"url": reg.Source, "keys": ids, "serial": idx.Serial, "plugins": len(idx.Newest())},
			}, func(ctx context.Context) error {
				return db.PluginIndexes().Set(ctx, store.PluginIndex{
					URL: reg.Source, Tier: plugins.TierCustom, Keys: keys, Serial: idx.Serial, AddedAt: time.Now(),
					AddedBy: policy.ActorAdmin + "/" + adminActor(),
				})
			})
			if err != nil || !done {
				return err
			}
			_, err = fmt.Fprintf(out, "Added index %s (tier custom, serial %d, %d plugins).\n", reg.Source, idx.Serial, len(idx.Newest()))
			return err
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", defaultDataDir("hub"), "hub data directory (env HEARTH_DATA_DIR)")
	cmd.Flags().StringArrayVar(&keys, "key", nil, "base64 Ed25519 public key the index must be signed with; repeatable (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "decide and audit the change without making it")
	_ = cmd.MarkFlagRequired("key")
	return cmd
}

func newIndexRemoveCmd() *cobra.Command {
	var (
		dataDir string
		dryRun  bool
	)
	cmd := &cobra.Command{
		Use:   "remove <url>",
		Short: "Remove a custom plugin index",
		Long:  "Remove an index added with `hearth plugin index add`, once no plugin installed from it is. The safe policy action plugin.index.remove, audited.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			db, err := openExistingHubStore(ctx, dataDir)
			if err != nil {
				return err
			}
			defer db.Close()
			ix, ok, err := db.PluginIndexes().Get(ctx, indexLocation(args[0]))
			if err != nil {
				return err
			}
			if !ok || ix.Tier != plugins.TierCustom {
				return fmt.Errorf("no index %s was added (see `hearth plugin index list`)", args[0])
			}
			if err := plugins.IndexInUse(ctx, plugins.Installs{Store: db}, ix.URL); err != nil {
				return err
			}
			done, err := adminDo(ctx, dataDir, db, out, dryRun, policy.Request{
				Action: policy.PluginIndexRemove, Target: ix.URL, Detail: map[string]any{"url": ix.URL},
			}, func(ctx context.Context) error { return db.PluginIndexes().Remove(ctx, ix.URL) })
			if err != nil || !done {
				return err
			}
			_, err = fmt.Fprintf(out, "Removed index %s.\n", ix.URL)
			return err
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", defaultDataDir("hub"), "hub data directory (env HEARTH_DATA_DIR)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "decide and audit the removal without removing")
	return cmd
}

func newIndexListCmd() *cobra.Command {
	var dataDir string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the plugin indexes the hub reads",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			db, err := openExistingHubStore(ctx, dataDir)
			if err != nil {
				return err
			}
			defer db.Close()
			list, err := cliSources(db, dataDir).Registries(ctx)
			if err != nil {
				return err
			}
			if len(list) == 0 {
				_, err := fmt.Fprintln(out, "No plugin index: none is built into this build, and none was added (`hearth plugin index add`).")
				return err
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "INDEX\tTIER\tSERIAL\tKEYS")
			for _, r := range list {
				serial := "-"
				if ix, ok, _ := db.PluginIndexes().Get(ctx, r.Source); ok && ix.Serial > 0 {
					serial = fmt.Sprint(ix.Serial)
				}
				ids := make([]string, 0, len(r.Keys))
				for _, k := range r.Keys {
					ids = append(ids, plugins.KeyID(k))
				}
				name := r.ID()
				if name != r.Source {
					name += " (" + r.Source + ")"
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", name, r.TierName(), serial, strings.Join(ids, ","))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", defaultDataDir("hub"), "hub data directory (env HEARTH_DATA_DIR)")
	return cmd
}

func newIndexKeygenCmd() *cobra.Command {
	var keyFile string
	cmd := &cobra.Command{
		Use:   "keygen",
		Short: "Make an index signing key",
		Long: "Write a new Ed25519 signing key to --key-file (0600; it must not exist) and print its public key, which\n" +
			"hubs pass to `hearth plugin index add --key`. Keep the key file offline; it is never printed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				return err
			}
			f, err := os.OpenFile(keyFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return fmt.Errorf("key file: %w", err)
			}
			if _, err := fmt.Fprintln(f, base64.StdEncoding.EncodeToString(priv.Seed())); err != nil {
				_ = f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Wrote the signing key to %s.\nPublic key (index add --key): %s\n",
				keyFile, base64.StdEncoding.EncodeToString(pub))
			return err
		},
	}
	cmd.Flags().StringVar(&keyFile, "key-file", "", "where to write the signing key (required)")
	_ = cmd.MarkFlagRequired("key-file")
	return cmd
}

func newIndexSignCmd() *cobra.Command {
	var keyFile string
	cmd := &cobra.Command{
		Use:   "sign <index.json>",
		Short: "Sign a plugin index",
		Long: "Check the index (format 2), then write its signature to <index.json>.sig, with the key in --key-file or,\n" +
			"without it, in " + signingKeyEnv + " (the base64 of an Ed25519 seed). Publish both files side by side.\n" +
			"Raise its serial at every release: a hub refuses an index with a lower serial than one it read.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			seed := os.Getenv(signingKeyEnv)
			if keyFile != "" {
				b, err := os.ReadFile(keyFile)
				if err != nil {
					return fmt.Errorf("key file: %w", err)
				}
				seed = string(b)
			}
			if strings.TrimSpace(seed) == "" {
				return fmt.Errorf("no signing key: pass --key-file or set %s", signingKeyEnv)
			}
			key, err := plugins.ParseIndexSeed(seed)
			if err != nil {
				return err
			}
			b, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			idx, err := plugins.ParseIndex(b)
			if err != nil {
				return err
			}
			if err := os.WriteFile(args[0]+plugins.IndexSigSuffix, plugins.SignIndex(key, b), 0o644); err != nil { //nolint:gosec // a signature is published
				return err
			}
			pub, _ := key.Public().(ed25519.PublicKey)
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Signed %s (tier %s, serial %d, %d plugin versions) with key %s: wrote %s%s.\n",
				args[0], idx.Tier, idx.Serial, len(idx.Plugins), base64.StdEncoding.EncodeToString(pub), args[0], plugins.IndexSigSuffix)
			return err
		},
	}
	cmd.Flags().StringVar(&keyFile, "key-file", "", "the signing key, as hearth plugin index keygen wrote it (default: env "+signingKeyEnv+")")
	return cmd
}

func newIndexVerifyCmd() *cobra.Command {
	var (
		keys []string
		tier string
	)
	cmd := &cobra.Command{
		Use:   "verify <index.json>",
		Short: "Check a plugin index and its signature",
		Long:  "Check <index.json>.sig against the index and --key, then the index itself, as a hub would read it as --tier.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := plugins.NewRegistry(indexLocation(args[0]), keys)
			if err != nil {
				return err
			}
			if !plugins.ValidTier(tier) {
				return fmt.Errorf("--tier %q: official, community or custom", tier)
			}
			r.Tier = tier
			idx, err := r.Fetch(cmd.Context())
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s verifies: tier %s, serial %d, %d plugin versions, %d revocations, expires %s.\n",
				args[0], idx.Tier, idx.Serial, len(idx.Plugins), len(idx.Revoked), idx.Expires.UTC().Format(time.DateOnly))
			return err
		},
	}
	cmd.Flags().StringArrayVar(&keys, "key", nil, "base64 Ed25519 public key to check with; repeatable (required)")
	cmd.Flags().StringVar(&tier, "tier", plugins.TierCustom, "the tier the index must claim: official, community or custom")
	_ = cmd.MarkFlagRequired("key")
	return cmd
}
