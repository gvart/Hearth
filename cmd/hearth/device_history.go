// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/gvart/hearth/internal/metrics"
)

// defaultHistoryLimit is how many of each series' newest values `hearth
// device history` prints.
const defaultHistoryLimit = 20

func newDeviceHistoryCmd() *cobra.Command {
	var (
		hubURL string
		limit  int
	)
	cmd := &cobra.Command{
		Use:   "history <device> [entity]",
		Short: "Show the recent state and telemetry of a Device Protocol device",
		Long: "Prints the newest values of each entity and telemetry key of the device, oldest first, as the\n" +
			"device page shows them. A hub keeps the values its own MQTT broker received: the newest " +
			strconv.Itoa(metrics.MaxProtocolPoints) + "\n" +
			"of each, none older than 24 hours. [entity] keeps one entity or telemetry key. <device> is the\n" +
			"device's ID or its Device Protocol id (its MQTT username).\n" +
			"This uses the hub's API with a signed-in session: the admin password comes from\n" +
			"HEARTH_ADMIN_PASSWORD or is asked for.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > metrics.MaxProtocolPoints {
				return fmt.Errorf("--limit must be from 1 to %d", metrics.MaxProtocolPoints)
			}
			entity := ""
			if len(args) == 2 {
				entity = args[1]
			}
			c, err := deviceAPIClient(cmd, hubURL)
			if err != nil {
				return err
			}
			return c.protocolHistory(cmd.Context(), args[0], entity, limit, cmd.OutOrStdout())
		},
	}
	addHubURLFlag(cmd, &hubURL)
	cmd.Flags().IntVar(&limit, "limit", defaultHistoryLimit, "the newest values to show of each entity or telemetry key")
	return cmd
}

// protocolHistoryJSON is hub.ProtocolHistoryJSON as the CLI reads it.
type protocolHistoryJSON struct {
	Series []struct {
		Kind   string               `json:"kind"`
		Key    string               `json:"key"`
		Points [][2]json.RawMessage `json:"points"`
	} `json:"series"`
}

func (c *runbookClient) protocolHistory(ctx context.Context, device, entity string, limit int, out io.Writer) error {
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if entity != "" {
		q.Set("entity", entity)
	}
	var res protocolHistoryJSON
	err := c.protocolDo(ctx, http.MethodGet, device, func(id string) string {
		return "/api/v1/devices/" + url.PathEscape(id) + "/history?" + q.Encode()
	}, nil, &res)
	if err != nil {
		return fmt.Errorf("history of %s: %w", device, err)
	}
	if len(res.Series) == 0 {
		_, err := fmt.Fprintf(out, "This hub recorded no values of %s.\n", device)
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TIME\tKIND\tKEY\tVALUE")
	for _, s := range res.Series {
		for _, p := range s.Points {
			var ms int64
			if err := json.Unmarshal(p[0], &ms); err != nil {
				return fmt.Errorf("read the hub's answer: %w", err)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", time.UnixMilli(ms).Format(time.DateTime), s.Kind, s.Key, p[1])
		}
	}
	return tw.Flush()
}
