// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/store"
)

func TestDeviceHistoryCmd(t *testing.T) {
	t.Setenv("HEARTH_ADMIN_PASSWORD", "pw")
	kitchen := store.ProtocolDeviceID("kitchen")
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	ms := strconv.FormatInt(at.UnixMilli(), 10)
	when := at.Local().Format(time.DateTime)
	body := `{"series":[{"kind":"state","key":"relay","points":[[` + ms + `,true]]},` +
		`{"kind":"telemetry","key":"rssi","points":[[` + ms + `,-61.5]]}],"retention":86400,"max_points":500}`
	tests := []struct {
		name, body, wantErr string
		args, wantOut       []string
		status              int
	}{
		{
			name: "by protocol id", status: http.StatusOK, body: body, args: []string{"kitchen"},
			wantOut: []string{"TIME", when + "  state      relay  true", when + "  telemetry  rssi   -61.5"},
		},
		{
			name: "one entity, a limit", status: http.StatusOK, body: `{"series":[]}`,
			args:    []string{kitchen, "relay", "--limit", "5"},
			wantOut: []string{"This hub recorded no values of " + kitchen},
		},
		{name: "unknown device", args: []string{"garage"}, wantErr: "history of garage: no such device protocol device"},
		{name: "a bad limit", args: []string{kitchen, "--limit", "0"}, wantErr: "--limit must be from 1 to 500"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, f := startFakeProtocolHub(t, tt.status, tt.body)
			cmd := newDeviceCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append([]string{"history", "--hub-url", srv.URL}, tt.args...))
			err := cmd.Execute()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tt.wantOut {
				if !strings.Contains(out.String(), w) {
					t.Errorf("output = %q, want %q", out.String(), w)
				}
			}
			for _, r := range f.requests {
				if !strings.HasPrefix(r, "GET /api/v1/devices/") || !strings.HasSuffix(r, "/history ") {
					t.Errorf("request %q", r)
				}
			}
		})
	}
}
