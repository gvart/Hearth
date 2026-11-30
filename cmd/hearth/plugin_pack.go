// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/gvart/hearth/internal/plugins"
)

func newPluginPackCmd() *cobra.Command {
	var dir, out string
	cmd := &cobra.Command{
		Use:   "pack <module.wasm>",
		Short: "Put a plugin's README.md and docs/ images into its WASM module",
		Long: "Read README.md and the images under docs/ of a plugin's directory, check them (README at most 256 KiB,\n" +
			"each image a PNG, JPEG, GIF or WebP of at most 1 MiB, at most 16 files), and write them into the module\n" +
			"as its hearth.docs section, replacing one it had. The module's SHA-256 then covers them: publish the\n" +
			"packed module. The hub shows the README on the plugin's page (docs/plugin-guide.md). Runs offline.",
		Example: "  GOOS=wasip1 GOARCH=wasm go build -o lamp.wasm .\n  hearth plugin pack lamp.wasm --dir .",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mod, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			docs, err := plugins.ReadDocsDir(dir)
			if err != nil {
				return fmt.Errorf("docs of %s: %w", dir, err)
			}
			packed, err := plugins.PackDocs(mod, docs)
			if err != nil {
				return fmt.Errorf("pack %s: %w", args[0], err)
			}
			if out == "" {
				out = args[0]
			}
			if err := os.WriteFile(out, packed, 0o644); err != nil { //nolint:gosec // a module to publish
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Packed %s and %d images into %s (%d bytes).\n",
				plugins.ReadmeFile, len(docs.Images), filepath.Clean(out), len(packed))
			return err
		},
	}
	cmd.Flags().StringVar(&dir, "dir", ".", "the plugin's directory: README.md and docs/")
	cmd.Flags().StringVarP(&out, "output", "o", "", "where to write the packed module (default: in place)")
	return cmd
}
