// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gvart/hearth/pkg/sdk"
)

// fakeBotAPI is a local Telegram Bot API: it records what it is sent and
// answers with status and answer. It is never api.telegram.org.
type fakeBotAPI struct {
	mu     sync.Mutex
	reqs   []recorded
	status int
	answer string
}

type recorded struct {
	path string
	body map[string]any
}

func newFake(t *testing.T, status int, answer string) (*fakeBotAPI, *httptest.Server) {
	t.Helper()
	f := &fakeBotAPI{status: status, answer: answer}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(b, &body); err != nil || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, recorded{path: r.URL.Path, body: body})
		f.mu.Unlock()
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, f.answer)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func testPlugin(t *testing.T, api, token, chatID string) *telegram {
	t.Helper()
	tg := newPlugin(sdk.HTTP)
	tg.pace.gap = 0
	settings, _ := json.Marshal(map[string]string{"api_url": api})
	if err := tg.configure(t.Context(), sdk.Instance{ID: "family", Settings: settings, Secrets: map[string]string{"bot_token": token, "chat_id": chatID}}); err != nil {
		t.Fatal(err)
	}
	return tg
}

// The text a notification is sent as, as the built-in channel sent it.
func TestNotify(t *testing.T) {
	tests := []struct {
		name     string
		msg      sdk.Notification
		wantText string
	}{
		{"title and body", sdk.Notification{Title: "nas is offline", Body: "since 10:00"}, "nas is offline\nsince 10:00"},
		{"body only", sdk.Notification{Body: "since 10:00"}, "since 10:00"},
		{
			"an approval link",
			sdk.Notification{Title: "t", Body: "b", Link: "https://hub.lan:8443/#/approve/abc", LinkLabel: "Review"},
			"t\nb\nhttps://hub.lan:8443/#/approve/abc",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFake(t, http.StatusOK, `{"ok":true}`)
			tg := testPlugin(t, srv.URL+"/", "123:SECRET", "-100")
			if err := tg.notify(t.Context(), tt.msg); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.reqs) != 1 {
				t.Fatalf("requests = %d", len(f.reqs))
			}
			got := f.reqs[0]
			if got.path != "/bot123:SECRET/sendMessage" {
				t.Errorf("path = %q", got.path)
			}
			if got.body["chat_id"] != "-100" || got.body["text"] != tt.wantText || got.body["parse_mode"] != nil || len(got.body) != 2 {
				t.Errorf("body = %v", got.body)
			}
		})
	}
}

// With no Bot API server set, it sends to api.telegram.org: the URL is
// checked, nothing is sent.
func TestDefaultAPI(t *testing.T) {
	c := newChat("", "123:SECRET", "-100")
	if c.err != nil || c.endpoint != "https://api.telegram.org/bot123:SECRET/sendMessage" || c.host != "api.telegram.org" {
		t.Errorf("chat = %+v", c)
	}
}

func TestConfigure(t *testing.T) {
	tests := []struct {
		name, api, token, chatID, wantErr string
	}{
		{"ok", "", "1:AA", "-1", ""},
		{"ok, a self-hosted server", "http://bot-api.lan:8081", "1:AA", "@lab", ""},
		{"no token", "", "", "-1", "the bot token is required"},
		{"a token with a slash", "", "1/SECRET", "-1", "the bot token is required"},
		{"no chat", "", "1:SECRET", "", "the chat id is required"},
		{"a server without a scheme", "bot-api.lan", "1:SECRET", "-1", "http:// or https://"},
		{"a server with a user", "https://u:SECRET@bot-api.lan", "1:SECRET", "-1", "no user"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tg := newPlugin(sdk.HTTP)
			settings, _ := json.Marshal(map[string]string{"api_url": tt.api})
			err := tg.configure(t.Context(), sdk.Instance{ID: "x", Settings: settings, Secrets: map[string]string{"bot_token": tt.token, "chat_id": tt.chatID}})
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
		})
	}
}

// A failed send names the API's answer, never the token or the chat.
func TestNotifyErrorsHideSecrets(t *testing.T) {
	_, unauthorized := newFake(t, http.StatusUnauthorized, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
	_, plain := newFake(t, http.StatusBadGateway, `bad gateway`)
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	tests := []struct {
		name, api, wantErr string
	}{
		{"the token is rejected", unauthorized.URL, "answered HTTP 401: Unauthorized"},
		{"an answer that is not the API's", plain.URL, "answered HTTP 502"},
		{"unreachable", down.URL, "cannot reach 127.0.0.1:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tg := testPlugin(t, tt.api, "123:SECRET", "-100777")
			err := tg.notify(t.Context(), sdk.Notification{Body: "b"})
			if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want prefix %q", err, tt.wantErr)
			}
			for _, secret := range []string{"SECRET", "-100777", "sendMessage"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q holds %q", err, secret)
				}
			}
		})
	}
}
