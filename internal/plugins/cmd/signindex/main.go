// SPDX-License-Identifier: AGPL-3.0-only

// Command signindex writes FILE.sig, the Ed25519 signature of the official
// plugin index (official-index.json) that hubs built with the official key
// check (docs/plugins.md, "Official plugins"). The release workflow's sign
// job runs it, in the protected release environment:
//
//	HEARTH_OFFICIAL_INDEX_SIGNING_KEY=<base64 seed> go run ./internal/plugins/cmd/signindex -want-key <base64 public key> official-index.json
//
// The key is the base64 of the 32-byte Ed25519 seed. It is never printed. The
// command refuses a key whose public half is not -want-key, the key the
// release's hubs are built with, so a wrong secret fails the release instead
// of publishing an index no hub trusts. Like internal/release/cmd/sign it
// imports only the standard library: the job that holds the key runs no
// third-party code. The index itself was checked when it was built
// (internal/plugins/cmd/official), and the sign job checks it against
// checksums.txt first.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

const keyEnv = "HEARTH_OFFICIAL_INDEX_SIGNING_KEY"

func main() {
	if err := run(os.Args[1:], os.Getenv(keyEnv)); err != nil {
		fmt.Fprintln(os.Stderr, "signindex:", err)
		os.Exit(1)
	}
}

// run signs the index args name with seed, the base64 Ed25519 seed whose
// public key must be -want-key.
func run(args []string, seed string) error {
	fs := flag.NewFlagSet("signindex", flag.ContinueOnError)
	want := fs.String("want-key", "", "the official index's public key, base64: the one the release's hubs trust (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || *want == "" {
		return errors.New("usage: signindex -want-key KEY FILE (writes FILE.sig)")
	}
	if strings.TrimSpace(seed) == "" {
		return errors.New(keyEnv + " is empty: the official index cannot be signed")
	}
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seed))
	if err != nil || len(s) != ed25519.SeedSize {
		return errors.New(keyEnv + " is not the base64 of a 32-byte Ed25519 seed")
	}
	w, err := base64.StdEncoding.DecodeString(strings.TrimSpace(*want))
	if err != nil || len(w) != ed25519.PublicKeySize {
		return errors.New("-want-key is not the base64 of a 32-byte Ed25519 public key")
	}
	key := ed25519.NewKeyFromSeed(s)
	if pub, _ := key.Public().(ed25519.PublicKey); !pub.Equal(ed25519.PublicKey(w)) {
		return errors.New(keyEnv + " is not the key whose public half the hubs are built with (-want-key)")
	}
	file := fs.Arg(0)
	b, err := os.ReadFile(file) //nolint:gosec // the index to sign, named by the release workflow
	if err != nil {
		return err
	}
	sig := ed25519.Sign(key, b)
	if !ed25519.Verify(ed25519.PublicKey(w), b, sig) {
		return errors.New("the signature does not verify")
	}
	// The format of every index signature (plugins.SignIndex): base64 and a newline.
	return os.WriteFile(file+".sig", []byte(base64.StdEncoding.EncodeToString(sig)+"\n"), 0o644) //nolint:gosec // a public release asset
}
