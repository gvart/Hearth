// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// An installed hub plugin's README (docs/plugins.md "README"): the
// README.md of its package and the images under docs/ it shows, which the
// package's digest pins (internal/plugins/docs.go). The web UI renders the
// README sanitized, with no HTML and no plugin code. Each read is
// plugin.readme, read, web only: the README's read is decided and audited,
// each image it shows decided only.
//
//	GET /api/v1/plugins/{name}/readme
//	GET /api/v1/plugins/{name}/files/{digest}/{path...}
//
// An image is served by the digest of the package it is part of, so it can
// be cached for good, and only if it is one of that package's images: the
// path is looked up among them, never joined to a directory. It is served
// as the image its bytes are, never sniffed again, and sandboxed.

// PluginReadmeJSON answers GET /api/v1/plugins/{name}/readme.
type PluginReadmeJSON struct {
	Plugin string `json:"plugin"`
	// Digest pins the package: its module's SHA-256, or a drop-in's digest.
	// Its images are under files/<digest>/.
	Digest string `json:"digest"`
	Readme string `json:"readme"`
	// Images are the paths of the images the package holds (docs/a.png).
	Images []string `json:"images"`
}

func (a *api) pluginReadmeRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/plugins/{name}/readme", a.auth(a.getPluginReadme))
	mux.Handle("GET /api/v1/plugins/{name}/files/{digest}/{path...}", a.auth(a.getPluginFile))
}

// readmeRequest is reading plugin name's README, or file of its package.
func readmeRequest(r *http.Request, name, file string) policy.Request {
	return policy.Request{
		ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: policy.PluginReadme, Target: "plugin:" + name,
		Detail: map[string]any{"file": file},
	}
}

// readDocs reads plugin name's docs.
func (a *api) readDocs(ctx context.Context, name string) (*plugins.Docs, string, error) {
	if a.registryPlugins == nil {
		return nil, "", plugins.ErrNotInstalled
	}
	return a.registryPlugins.Docs(ctx, name)
}

// pluginDocs decides and audits reading plugin name's README, once per
// view of it, and reads its docs.
func (a *api) pluginDocs(r *http.Request, name string) (*plugins.Docs, string, error) {
	var (
		docs   *plugins.Docs
		digest string
	)
	err := a.policy.Do(r.Context(), readmeRequest(r, name, plugins.ReadmeFile), func(ctx context.Context) error {
		var err error
		docs, digest, err = a.readDocs(ctx, name)
		return err
	})
	return docs, digest, err
}

// pluginImage decides reading an image of plugin name's package, the
// README's audited read covering it: decided on its own, but not audited
// once per image the README shows.
func (a *api) pluginImage(r *http.Request, name, file string) (*plugins.Docs, string, error) {
	if decision, reason := a.policy.Check(readmeRequest(r, name, file)); decision != policy.Allow {
		// Confirm too: an image is no action to ask about.
		return nil, "", fmt.Errorf("read %s of plugin %s (%s): %w", file, name, reason, policy.ErrDenied)
	}
	return a.readDocs(r.Context(), name)
}

// writeDocsError answers why a plugin's docs cannot be shown: never a
// secret, only what is wrong with the package.
func (a *api) writeDocsError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, plugins.ErrNotInstalled):
		writeError(w, http.StatusNotFound, "not_found", "no such plugin is installed")
	case errors.Is(err, plugins.ErrNoDocs):
		writeError(w, http.StatusNotFound, "no_readme", "the plugin has no README")
	case errors.Is(err, plugins.ErrBadDocs), errors.Is(err, plugins.ErrChangedOnDisk):
		writeError(w, http.StatusUnprocessableEntity, "bad_readme", err.Error())
	case errors.Is(err, plugins.ErrDocsElsewhere), errors.Is(err, plugins.ErrModuleNotHere):
		writeError(w, http.StatusConflict, "readme_elsewhere", err.Error())
	default:
		a.writeActionError(w, r, "read the plugin's README", err)
	}
}

func (a *api) getPluginReadme(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	docs, digest, err := a.pluginDocs(r, name)
	if err != nil {
		a.writeDocsError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, PluginReadmeJSON{Plugin: name, Digest: digest, Readme: docs.Readme, Images: docs.Paths()})
}

func (a *api) getPluginFile(w http.ResponseWriter, r *http.Request) {
	name, file := r.PathValue("name"), r.PathValue("path")
	docs, digest, err := a.pluginImage(r, name, file)
	if err != nil {
		a.writeDocsError(w, r, err)
		return
	}
	b, ok := docs.Images[file]
	if !ok || r.PathValue("digest") != digest {
		// Another release's file, or none of the package's images: never
		// a file of the plugin's directory by its path.
		writeError(w, http.StatusNotFound, "not_found", "the plugin's package has no such image")
		return
	}
	ct, err := plugins.ImageType(file, b)
	if err != nil {
		a.writeDocsError(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Content-Length", strconv.Itoa(len(b)))
	h.Set("X-Content-Type-Options", "nosniff")
	// Opened on its own, it is still only an image: no script, no frame.
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}
