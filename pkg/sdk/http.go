// SPDX-License-Identifier: Apache-2.0

package sdk

import (
	"context"
	"errors"
)

// HTTPRequest is an HTTP request a plugin makes with HTTP.
type HTTPRequest struct {
	// Method is GET (the default when empty), HEAD, POST, PUT, PATCH or
	// DELETE.
	Method string `json:"method,omitempty"`
	// URL is an http or https URL.
	URL    string            `json:"url"`
	Header map[string]string `json:"header,omitempty"`
	// Body is up to 64 KiB; up to 1 MiB for a plugin of kind llm.
	Body []byte `json:"body,omitempty"`
	// TimeoutSeconds bounds the call; 0 is 10 seconds, the most for any
	// plugin but one of kind llm, which may ask up to 3600 (a model on a
	// small machine takes minutes to answer).
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// HTTPResponse is the answer to an HTTPRequest. Redirects are not
// followed: a redirect is a response like any other.
type HTTPResponse struct {
	Status int `json:"status"`
	// Header holds each header's first value, but Set-Cookie: every
	// cookie the answer sets, one a line ("\n").
	Header map[string]string `json:"header"`
	// Body is up to 1 MiB: a larger one is an error.
	Body []byte `json:"body"`
}

// ErrHostCall is a host call the hub refused outright: malformed, or one
// too many in a second (the hub stops such a plugin).
var ErrHostCall = errors.New("sdk: host call refused")

// HTTP makes an HTTP request. In a WASM plugin it is the hub's http host
// function: the manifest must grant it for the request's host and port
// (host.http.allow), the hub decides and audits every call, and ctx is
// checked before the call only. An https host whose certificate an admin
// pinned in an instance's settings (a permissions.net grant's
// fingerprint) is checked against that pin, not the system's roots: the
// plugin cannot set or skip a pin. In an exec plugin it is a plain
// request, with the same limits, checked against the system's roots.
func HTTP(ctx context.Context, req HTTPRequest) (HTTPResponse, error) { return doHTTP(ctx, req) }
