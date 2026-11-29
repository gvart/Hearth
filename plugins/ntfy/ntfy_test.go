// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

// fakeNtfy is a local ntfy server: it records what it is sent and answers
// with status and answer.
type fakeNtfy struct {
	mu     sync.Mutex
	reqs   []recorded
	status int
	answer string
}

type recorded struct {
	path, auth, contentType string
	body                    map[string]any
}

func newFake(t *testing.T, status int, answer string) (*fakeNtfy, *httptest.Server) {
	t.Helper()
	f := &fakeNtfy{status: status, answer: answer}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(b, &body); err != nil || r.Method != http.MethodPost {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, recorded{path: r.URL.Path, auth: r.Header.Get("Authorization"), contentType: r.Header.Get("Content-Type"), body: body})
		f.mu.Unlock()
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, f.answer)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeNtfy) only(t *testing.T) recorded {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(f.reqs))
	}
	return f.reqs[0]
}

func testPlugin(t *testing.T, id, url, topic, token string) *ntfy {
	t.Helper()
	n := newPlugin(sdk.HTTP)
	n.pace.gap = 0
	settings, _ := json.Marshal(map[string]string{"url": url})
	secrets := map[string]string{"topic": topic}
	if token != "" {
		secrets["token"] = token
	}
	if err := n.configure(t.Context(), sdk.Instance{ID: id, Settings: settings, Secrets: secrets}); err != nil {
		t.Fatal(err)
	}
	return n
}

// The JSON a notification is published as, as the built-in channel sent it.
func TestNotify(t *testing.T) {
	tests := []struct {
		name, token string
		msg         sdk.Notification
		wantAuth    string
		wantBody    string
	}{
		{
			"with title and token", "tk_secret",
			sdk.Notification{Title: "nas is offline", Body: "since 10:00 ✓"},
			"Bearer tk_secret",
			`{"message":"since 10:00 ✓","title":"nas is offline","topic":"lab"}`,
		},
		{
			"no title, no token", "",
			sdk.Notification{Body: "since 10:00 ✓"},
			"",
			`{"message":"since 10:00 ✓","topic":"lab"}`,
		},
		{
			"an approval link", "",
			sdk.Notification{Title: "t", Body: "b", Link: "https://hub.lan:8443/#/approve/abc", LinkLabel: "Review"},
			"",
			`{"actions":[{"action":"view","clear":true,"label":"Review","url":"https://hub.lan:8443/#/approve/abc"}],` +
				`"click":"https://hub.lan:8443/#/approve/abc","message":"b","title":"t","topic":"lab"}`,
		},
		{
			"a link without a label", "",
			sdk.Notification{Body: "b", Link: "https://x/"},
			"",
			`{"actions":[{"action":"view","clear":true,"label":"Open","url":"https://x/"}],"click":"https://x/","message":"b","topic":"lab"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFake(t, http.StatusOK, `{"id":"x"}`)
			n := testPlugin(t, "phone", srv.URL+"/", "lab", tt.token)
			if err := n.notify(t.Context(), tt.msg); err != nil {
				t.Fatal(err)
			}
			got := f.only(t)
			if got.path != "/" || got.auth != tt.wantAuth || got.contentType != "application/json" {
				t.Errorf("path %q auth %q type %q, want / and %q", got.path, got.auth, got.contentType, tt.wantAuth)
			}
			if b, _ := json.Marshal(got.body); string(b) != tt.wantBody {
				t.Errorf("body = %s\nwant   %s", b, tt.wantBody)
			}
		})
	}
}

// A notification goes to the instance it names, or the only one.
func TestNotifyInstances(t *testing.T) {
	f, srv := newFake(t, http.StatusOK, `{}`)
	n := testPlugin(t, "phone", srv.URL, "lab", "")
	if err := n.notify(t.Context(), sdk.Notification{Body: "b"}); err != nil {
		t.Fatalf("the only instance: %v", err)
	}
	settings, _ := json.Marshal(map[string]string{"url": srv.URL})
	if err := n.configure(t.Context(), sdk.Instance{ID: "family", Settings: settings, Secrets: map[string]string{"topic": "fam"}}); err != nil {
		t.Fatal(err)
	}
	if err := n.notify(t.Context(), sdk.Notification{Body: "b"}); err == nil || !strings.Contains(err.Error(), "several") {
		t.Errorf("no instance named of two: %v", err)
	}
	if err := n.notify(t.Context(), sdk.Notification{Instance: "nope", Body: "b"}); err == nil {
		t.Error("sent to an unknown instance")
	}
	if err := n.notify(t.Context(), sdk.Notification{Instance: "family", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) != 2 || f.reqs[1].body["topic"] != "fam" {
		t.Errorf("requests = %+v", f.reqs)
	}
}

func TestConfigure(t *testing.T) {
	tests := []struct {
		name, url, topic, wantErr string
	}{
		{"ok", "https://ntfy.sh", "lab", ""},
		{"ok, a port and a slash", "http://ntfy.lan:8080/", "lab", ""},
		{"no scheme", "ntfy.lan", "lab", "http:// or https://"},
		{"topic in the url", "https://ntfy.sh/SECRET", "lab", "the server only"},
		{"user in the url", "https://u:SECRET@ntfy.sh", "lab", "the server only"},
		{"query", "https://ntfy.sh?auth=SECRET", "lab", "the server only"},
		{"no topic", "https://ntfy.sh", "", "the topic is required"},
		{"topic of two segments", "https://ntfy.sh", "a/SECRET", "one path segment"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := newPlugin(sdk.HTTP)
			settings, _ := json.Marshal(map[string]string{"url": tt.url})
			err := n.configure(t.Context(), sdk.Instance{ID: "x", Settings: settings, Secrets: map[string]string{"topic": tt.topic}})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), "SECRET") {
				t.Errorf("error %q quotes a secret", err)
			}
			// A notification to it fails the same way.
			if err := n.notify(t.Context(), sdk.Notification{Instance: "x", Body: "b"}); err == nil {
				t.Error("sent through an instance with wrong settings")
			}
		})
	}
}

// A failed send names the server's answer, never the topic or the token.
func TestNotifyErrorsHideSecrets(t *testing.T) {
	_, denied := newFake(t, http.StatusForbidden, `{"code":40301,"http":403,"error":"forbidden"}`)
	_, plain := newFake(t, http.StatusBadGateway, `<html>bad gateway</html>`)
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	tests := []struct {
		name, url, wantErr string
	}{
		{"ntfy denies the topic", denied.URL, "answered HTTP 403: forbidden"},
		{"an answer that is not ntfy's", plain.URL, "answered HTTP 502"},
		{"unreachable", down.URL, "cannot reach 127.0.0.1:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := testPlugin(t, "x", tt.url, "secret-topic", "tk_SECRET")
			err := n.notify(t.Context(), sdk.Notification{Body: "b"})
			if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want prefix %q", err, tt.wantErr)
			}
			for _, secret := range []string{"SECRET", "secret-topic"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q holds %q", err, secret)
				}
			}
		})
	}
}

// Calls are spaced by the pacer, and a cancelled wait gives up.
func TestPacer(t *testing.T) {
	p := &pacer{gap: 50 * time.Millisecond}
	start := time.Now()
	for range 3 {
		if err := p.wait(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Errorf("3 calls in %v, want at least 100ms", d)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.wait(ctx); err == nil {
		t.Error("a cancelled wait waited")
	}
}
