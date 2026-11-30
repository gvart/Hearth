// SPDX-License-Identifier: Apache-2.0

//go:build !wasip1

package sdk

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// An answer's headers are their first values, but Set-Cookie: every
// cookie, one a line, as the hub's http host function hands them.
func TestHTTPSetCookies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("Set-Cookie", "csrf_token=a; Path=/")
		w.Header().Add("Set-Cookie", "unifises=b; Path=/; HttpOnly")
		w.Header().Add("X-Two", "1")
		w.Header().Add("X-Two", "2")
	}))
	t.Cleanup(srv.Close)
	resp, err := HTTP(t.Context(), HTTPRequest{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.Header["Set-Cookie"]; got != "csrf_token=a; Path=/\nunifises=b; Path=/; HttpOnly" {
		t.Errorf("Set-Cookie = %q", got)
	}
	if got := resp.Header["X-Two"]; got != "1" {
		t.Errorf("X-Two = %q, want its first value", got)
	}
}
