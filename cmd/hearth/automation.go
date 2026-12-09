// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/gvart/hearth/internal/automation"
	"github.com/gvart/hearth/internal/hub"
)

func newAutomationCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "automation",
		Short: "Check, run and list the runs of automations",
		Long: "Automations are YAML files in the hub's automations dir (--automations-dir of `hearth hub`,\n" +
			"default <data-dir>/automations). The hub reloads them when they change and runs them on the\n" +
			"cluster leader only.",
	}
	cmd.AddCommand(newAutomationPlanCmd(), newAutomationRunsCmd(), newAutomationRunCmd())
	return cmd
}

func newAutomationRunCmd() *cobra.Command {
	var hubURL, revision string
	cmd := &cobra.Command{
		Use:   "run <automation-id>",
		Short: "Run an automation now, by its manual trigger, as the web UI's Run now does",
		Long: "Fires the automation's manual (\"Run by hand\") trigger on the hub. Policy decides the request\n" +
			"(automation.run) and may hold it for approval; each action of the run is then decided as the\n" +
			"automation, as when any trigger fires. It uses the hub's API with a signed-in session: the\n" +
			"admin password comes from HEARTH_ADMIN_PASSWORD or is asked for. Without --revision it runs the\n" +
			"automation as saved now; with it, only that revision (as `sha256sum` of the file prints it), and\n" +
			"the hub refuses if the file changed since. In a cluster, run it on the master that owns the\n" +
			"automation: another one names it. See docs/automations.md.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			lines := &lineReader{in: cmd.InOrStdin(), buf: bufio.NewReader(cmd.InOrStdin()), prompt: cmd.ErrOrStderr()}
			c, err := loginRunbookClient(cmd.Context(), hubURL, lines)
			if err != nil {
				return err
			}
			// Policy may hold the request until someone approves it.
			c.http.Timeout = automationRunTimeout
			return c.runAutomation(cmd.Context(), args[0], revision, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&hubURL, "hub-url", envOr("HEARTH_HUB_URL", "http://127.0.0.1:"+defaultHTTPPort),
		"the hub's web address (env HEARTH_HUB_URL)")
	cmd.Flags().StringVar(&revision, "revision", "",
		"run only this revision of the file (its SHA-256); default: the automation as saved now")
	return cmd
}

// automationRunTimeout bounds a run request, which policy may hold for
// approval: longer than a hold waits by default (policy.DefaultApprovalTimeout).
const automationRunTimeout = 15 * time.Minute

// runAutomation starts a run of automation id, of revision if set, and says
// how to follow it.
func (c *runbookClient) runAutomation(ctx context.Context, id, revision string, out io.Writer) error {
	var body any
	if revision != "" {
		body = map[string]string{"revision": revision}
	}
	var started hub.AutomationRunStartedJSON
	if err := c.do(ctx, http.MethodPost, "/api/v1/automations/"+url.PathEscape(id)+"/run", body, &started); err != nil {
		return fmt.Errorf("run %s: %w", id, err)
	}
	if _, err := fmt.Fprintf(out, "Run %s of %s started (trigger %s).\nSee how it went with `hearth automation runs %s`.\n",
		started.ID, started.AutomationID, started.TriggerID, started.AutomationID); err != nil {
		return fmt.Errorf("write run: %w", err)
	}
	if started.Warning != "" {
		if _, err := fmt.Fprintln(out, "Warning:", started.Warning); err != nil {
			return fmt.Errorf("write run: %w", err)
		}
	}
	return nil
}

func newAutomationPlanCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "plan <file>",
		Short: "Validate an automation file and print what it would do, without running anything",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			kinds := automation.Builtin(slog.New(slog.DiscardHandler))
			maps.Copy(kinds.Triggers, automation.Triggers(automation.TriggerDeps{}))
			maps.Copy(kinds.Actions, automation.Actions(automation.ActionDeps{}))
			kinds.Actions["script"] = automation.Script(automation.ScriptDeps{})
			a, err := automation.LoadFile(args[0], kinds)
			if err != nil {
				return err
			}
			return automation.Plan(cmd.OutOrStdout(), a)
		},
	}
}

func newAutomationRunsCmd() *cobra.Command {
	var (
		dataDir string
		limit   int
	)
	cmd := &cobra.Command{
		Use:   "runs [automation-id]",
		Short: "List recent automation runs, newest first",
		Long:  "List recent runs of one automation, or of all of them. Run it on a hub host.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := ""
			if len(args) == 1 {
				id = args[0]
			}
			return runAutomationRuns(cmd.Context(), dataDir, id, limit, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", defaultDataDir("hub"), "hub data directory (env HEARTH_DATA_DIR)")
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum number of runs to list")
	return cmd
}

func runAutomationRuns(ctx context.Context, dataDir, id string, limit int, out io.Writer) error {
	// Fail on a wrong data dir instead of creating an empty database there.
	if _, err := os.Stat(filepath.Join(dataDir, dbFile)); err != nil {
		return fmt.Errorf("open hub database: %w (has `hearth hub` been started with --data-dir %s?)", err, dataDir)
	}
	st, err := openHubStore(ctx, dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	runs, err := st.AutomationRuns().List(ctx, id, limit)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "STARTED\tAUTOMATION\tTRIGGER\tSTATUS\tDURATION\tERROR")
	for _, r := range runs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.StartedAt.Local().Format(time.DateTime), r.AutomationID,
			r.TriggerID, r.Status, r.FinishedAt.Sub(r.StartedAt).Round(time.Millisecond), r.Error)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write runs: %w", err)
	}
	return nil
}
