// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeRunHub answers a run of the automation hello with status and body,
// keeping the request's body in got.
func fakeRunHub(t *testing.T, status int, body string, got *string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "ok", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/v1/automations/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("session"); err != nil || c.Value != "ok" || r.PathValue("id") != "hello" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		*got = string(b)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestAutomationRunCmd(t *testing.T) {
	t.Setenv("HEARTH_ADMIN_PASSWORD", "pw")
	tests := []struct {
		name, body, wantOut, wantErr, wantReq string
		args                                  []string
		status                                int
	}{
		{
			name: "started", status: http.StatusAccepted,
			body:    `{"id":"r1","automation_id":"hello","trigger_id":"by-hand"}`,
			wantOut: "Run r1 of hello started (trigger by-hand).",
		},
		{
			name: "named revision", args: []string{"--revision", "abc"}, status: http.StatusAccepted,
			body:    `{"id":"r1","automation_id":"hello","trigger_id":"by-hand"}`,
			wantReq: `{"revision":"abc"}`, wantOut: "Run r1 of hello started",
		},
		{
			name: "changed since", args: []string{"--revision", "abc"}, status: http.StatusConflict,
			body:    `{"error":"the automation changed since you opened it: reload it and run it again","code":"revision_conflict"}`,
			wantReq: `{"revision":"abc"}`, wantErr: "run hello: the automation changed since you opened it",
		},
		{
			name: "audit not recorded", status: http.StatusAccepted,
			body:    `{"id":"r1","automation_id":"hello","trigger_id":"by-hand","warning":"The audit log did not record how this request ended."}`,
			wantOut: "Warning: The audit log did not record",
		},
		{
			name: "denied", status: http.StatusForbidden,
			body: `{"error":"denied by policy","code":"forbidden"}`, wantErr: "run hello: denied by policy",
		},
		{
			name: "busy", status: http.StatusConflict,
			body:    `{"error":"it is running already, and its mode starts no other run meanwhile: try again once it finishes","code":"busy"}`,
			wantErr: "run hello: it is running already",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			srv := fakeRunHub(t, tt.status, tt.body, &got)
			cmd := newAutomationCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append([]string{"run", "hello", "--hub-url", srv.URL}, tt.args...))
			err := cmd.Execute()
			if got != tt.wantReq {
				t.Errorf("request body %q, want %q", got, tt.wantReq)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tt.wantOut) {
				t.Errorf("out = %q, want %q", out.String(), tt.wantOut)
			}
		})
	}
}
