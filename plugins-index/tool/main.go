// SPDX-License-Identifier: AGPL-3.0-only

// Command tool checks and builds the community plugin index from
// plugins-index/ (docs/plugins.md, "Community index"):
//
//	go run ./plugins-index/tool check plugins-index            # offline: every entry and revocation
//	go run ./plugins-index/tool check --online plugins-index   # and every release against GitHub
//	go run ./plugins-index/tool build -out index.json -serial N plugins-index
//
// build writes the unsigned index; CI signs it with `hearth plugin index
// sign` and the community key. GITHUB_TOKEN, if set, authenticates the
// GitHub API requests.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/gvart/hearth/internal/plugins"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: tool check [--online] DIR | tool build -out FILE -serial N DIR")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	online := fs.Bool("online", false, "check every release against GitHub too")
	out := fs.String("out", "", "where build writes the index")
	serial := fs.Int64("serial", 0, "the index's serial: higher than the last one published")
	valid := fs.Duration("valid", 30*24*time.Hour, "how long the index is valid")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%s: name the plugins-index directory", args[0])
	}
	d, err := plugins.CheckCommunityDir(fs.Arg(0))
	if err != nil {
		return err
	}
	gh := &plugins.GitHub{Token: os.Getenv("GITHUB_TOKEN")}
	switch args[0] {
	case "check":
		if *online {
			if _, err := plugins.BuildCommunityIndex(ctx, gh, d, 1, time.Now(), *valid); err != nil {
				return err
			}
		}
		fmt.Printf("plugins-index: %d plugins, %d revocations: ok\n", len(d.Entries), len(d.Revoked))
		return nil
	case "build":
		if *out == "" || *serial <= 0 {
			return fmt.Errorf("build: -out and a -serial above 0 are required")
		}
		idx, err := plugins.BuildCommunityIndex(ctx, gh, d, *serial, time.Now(), *valid)
		if err != nil {
			return err
		}
		b, err := json.MarshalIndent(idx, "", "  ")
		if err != nil {
			return err
		}
		if _, err := plugins.ParseIndex(b); err != nil {
			return err
		}
		if err := os.WriteFile(*out, b, 0o644); err != nil { //nolint:gosec // the index is published
			return err
		}
		fmt.Printf("wrote %s: serial %d, %d plugins, %d revocations\n", *out, idx.Serial, len(idx.Plugins), len(idx.Revoked))
		return nil
	}
	return fmt.Errorf("unknown command %q: check or build", args[0])
}
