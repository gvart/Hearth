// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/gvart/hearth/internal/plugins"
)

// newPluginCheckArchiveCmd checks a plugins archive against the pins built
// into this binary. An agent upgrading a hub's device runs it with the new
// binary, before it installs the archive and the binary (#493): only the new
// binary knows the pins of its release.
func newPluginCheckArchiveCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "check-archive <file>",
		Short:  "Check a plugins archive against the official plugins this binary pins",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			release, n, err := plugins.DefaultBundle().CheckArchive(args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: release %s, %d modules, as this binary pins (%s)\n",
				plugins.ArchiveAccepted, release, n, args[0])
			return err
		},
	}
}
