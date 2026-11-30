// SPDX-License-Identifier: Apache-2.0

//go:build !wasip1

package sdk

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// stdin is the plugin's stdin.
func stdin() io.Reader { return os.Stdin }

func doHTTP(ctx context.Context, req HTTPRequest) (HTTPResponse, error) {
	// The largest limits of the hub's http host function, a plugin of kind
	// llm's: the hub knows the kinds, an exec plugin's SDK does not.
	if len(req.Body) > 1<<20 {
		return HTTPResponse{}, fmt.Errorf("sdk: http: body larger than %d bytes", 1<<20)
	}
	timeout := 10 * time.Second
	if req.TimeoutSeconds > 0 {
		timeout = time.Duration(min(req.TimeoutSeconds, 3600)) * time.Second
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	hr, err := http.NewRequestWithContext(ctx, method, req.URL, bytes.NewReader(req.Body))
	if err != nil {
		return HTTPResponse{}, fmt.Errorf("sdk: http: %w", err)
	}
	for k, v := range req.Header {
		hr.Header.Set(k, v)
	}
	client := &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(hr)
	if err != nil {
		return HTTPResponse{}, fmt.Errorf("sdk: http: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil {
		return HTTPResponse{}, fmt.Errorf("sdk: http: %w", err)
	}
	if len(body) > 1<<20 {
		return HTTPResponse{}, fmt.Errorf("sdk: http: response larger than %d bytes", 1<<20)
	}
	h := make(map[string]string, len(resp.Header))
	for k := range resp.Header {
		h[k] = resp.Header.Get(k)
	}
	// Every cookie a login sets, one a line: a header line holds no newline.
	if c := resp.Header.Values("Set-Cookie"); len(c) > 1 {
		h["Set-Cookie"] = strings.Join(c, "\n")
	}
	return HTTPResponse{Status: resp.StatusCode, Header: h, Body: body}, nil
}

// hostCall calls host function fn with a call message, as an exec plugin.
func (p *Plugin) hostCall(ctx context.Context, fn string, req, out any) error {
	return p.execCall(ctx, fn, req, out)
}
