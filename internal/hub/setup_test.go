// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPISetup(t *testing.T) {
	for _, tt := range []struct {
		name         string
		withPassword bool
		want         string
	}{
		{"password set", true, `{"password_set":true}`},
		{"password not set", false, `{"password_set":false}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAPIFixture(t, tt.withPassword)
			// No cookie: the sign-in page asks before anyone is signed in.
			resp := f.send(t, http.MethodGet, "/api/v1/setup", "", "", nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			// Exactly the one boolean: no hash, no salt, nothing else.
			if got := strings.TrimSpace(string(resp.body)); got != tt.want {
				t.Errorf("body = %s, want %s", got, tt.want)
			}
			if len(resp.Cookies()) != 0 {
				t.Error("setup set a cookie")
			}
			if got := decode[SetupJSON](t, resp).PasswordSet; got != tt.withPassword {
				t.Errorf("password_set = %v, want %v", got, tt.withPassword)
			}
			// It reveals no more than a login attempt would, and writes nothing.
			entries, err := f.st.Audit().List(t.Context(), 10)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if strings.Contains(e.Action, "setup") {
					t.Errorf("setup left an audit entry: %+v", e)
				}
			}
		})
	}
}

// The first-run command names the hub's data dir, only while no password is
// set: once one is, the unauthenticated answer is the one boolean again.
func TestAPISetupDataDir(t *testing.T) {
	const dir = "/srv/hearth hub"
	withDir := func(c *Config) { c.BackupDir = dir }
	for _, tt := range []struct {
		name         string
		withPassword bool
		want         string
	}{
		{"password set", true, `{"password_set":true}`},
		{"password not set", false, `{"password_set":false,"data_dir":"/srv/hearth hub"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAPIFixture(t, tt.withPassword, withDir)
			resp := f.send(t, http.MethodGet, "/api/v1/setup", "", "", nil)
			if got := strings.TrimSpace(string(resp.body)); resp.StatusCode != http.StatusOK || got != tt.want {
				t.Errorf("setup = %d %s, want %s", resp.StatusCode, got, tt.want)
			}
		})
	}
	// A relative --data-dir is shown absolute: the command works from any directory.
	t.Run("relative data dir", func(t *testing.T) {
		f := newAPIFixture(t, false, func(c *Config) { c.BackupDir = "data" })
		got := decode[SetupJSON](t, f.send(t, http.MethodGet, "/api/v1/setup", "", "", nil)).DataDir
		want, err := filepath.Abs("data")
		if err != nil {
			t.Fatal(err)
		}
		if got != want || !filepath.IsAbs(got) {
			t.Errorf("data_dir = %q, want %q", got, want)
		}
	})
}

func TestAPISetupOnlyGet(t *testing.T) {
	f := newAPIFixture(t, true)
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		resp := f.send(t, m, "/api/v1/setup", "application/json", `{"password_set":false}`, nil)
		if resp.StatusCode < 400 {
			t.Errorf("%s status = %d, want a refusal", m, resp.StatusCode)
		}
	}
	// A write attempt did not unset anything.
	resp := f.send(t, http.MethodGet, "/api/v1/setup", "", "", nil)
	if !decode[SetupJSON](t, resp).PasswordSet {
		t.Error("password no longer set")
	}
}

func TestAPISetupStoreFailure(t *testing.T) {
	f := newAPIFixture(t, true)
	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	resp := f.send(t, http.MethodGet, "/api/v1/setup", "", "", nil)
	if resp.StatusCode < 500 {
		t.Fatalf("status = %d, want a server error, not an answer", resp.StatusCode)
	}
	if strings.Contains(string(resp.body), "password_set") {
		t.Errorf("a failed read answered %s", resp.body)
	}
}
