// SPDX-License-Identifier: AGPL-3.0-only

package plugins

// The public keys of the built-in plugin indexes (plugin-ecosystem.md §1):
// the base64 of raw Ed25519 public keys, like the release key
// (internal/release). The official key signs official-index.json in the
// release workflow; the community key signs plugins-index's index.json in
// its workflow, from a protected environment. Each is empty until its key
// is made: the hub then reads no such index, and that tier is off. Tests
// build registries with keys of their own.
//
// The official key may instead be linked in at build time, from the
// public half the owner keeps in the repo variable HEARTH_OFFICIAL_INDEX_KEY
// (.goreleaser.yaml, Taskfile.yml):
//
//	-ldflags "-X github.com/gvart/hearth/internal/plugins.officialIndexKey=<base64>"
//
// Only a public key is ever linked in; the private half signs in the release
// workflow's protected environment and is never in the repo.
var officialIndexKey = ""

const communityIndexKey = ""
