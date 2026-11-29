// SPDX-License-Identifier: AGPL-3.0-only

// Package bundled holds the official plugins built into the hub
// (plugin-ecosystem.md §5): modules/ is written by `task plugins:build`
// (internal/plugins/cmd/official), each module gzipped next to index.json,
// the bundle's index. Without that build it holds only .gitkeep, and the hub
// bundles none. Nothing here is read at init: the agent, the same binary,
// never touches these bytes.
package bundled

import (
	"embed"
	"io/fs"
)

//go:embed all:modules
var modules embed.FS

// FS is the bundle: index.json and the gzipped modules it lists.
func FS() fs.FS {
	sub, err := fs.Sub(modules, "modules")
	if err != nil {
		return modules // never: modules is a valid directory name
	}
	return sub
}
