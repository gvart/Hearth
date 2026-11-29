// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// fakeNotifyAPI is a local stand-in for an ntfy server or the Telegram Bot
// API: it records the path and JSON body of each POST. It is never ntfy.sh
// nor api.telegram.org.
type fakeNotifyAPI struct {
	mu     sync.Mutex
	paths  []string
	bodies []map[string]any
	status int
	// delay holds the answer back, as a slow server would.
	delay time.Duration
}

func (f *fakeNotifyAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	f.bodies = append(f.bodies, body)
	status, delay := f.status, f.delay
	f.mu.Unlock()
	time.Sleep(delay)
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"ok":false,"description":"Unauthorized","error":"forbidden"}`)
}

func (f *fakeNotifyAPI) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies)
}

// startOfficialNotifier runs the official notifier plugins/<name>, built
// for WASM, with one instance "phone" of settings and secrets, as the hub
// runs it.
func startOfficialNotifier(t *testing.T, name string, settings map[string]string, host string, secrets map[string]string, timeout time.Duration) (*Manager, *memAudit, *syncBuffer) {
	t.Helper()
	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", name, RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/"+name), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	raw, _ := json.Marshal(settings)
	fields := make([]string, 0, len(secrets))
	for k := range secrets {
		fields = append(fields, k)
	}
	man.Instances = []RunInstance{{ID: "phone", Settings: raw, Hosts: []string{host}, Secrets: fields, SecretsDigest: "1"}}
	audit := &memAudit{}
	logs := &syncBuffer{}
	// The hub's notification timeout bounds a send (notify.sendTimeout):
	// a burst queues behind the plugin's pacing for that long.
	o := v2Options()
	o.CommandTimeout = timeout
	m, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: o,
		Log:     slog.New(slog.NewTextHandler(logs, nil)),
		Secrets: func(context.Context, string, string) (map[string]string, error) { return secrets, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = m.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	if errs := m.Reconcile([]Manifest{man}); len(errs) > 0 {
		t.Fatal(errs)
	}
	waitFor(t, name+" running", func() bool { return status(m, name).State == StateRunning })
	return m, audit, logs
}

// shownNowhere fails if a secret shows in the plugin list, the logs or the
// audit log.
func shownNowhere(t *testing.T, m *Manager, audit *memAudit, logs *syncBuffer, secrets ...string) {
	t.Helper()
	api, _ := json.Marshal(m.Plugins())
	shown := []string{string(api), logs.String()}
	audit.mu.Lock()
	for _, e := range audit.entries {
		shown = append(shown, string(e.Detail), e.Target, e.Result)
	}
	audit.mu.Unlock()
	for _, s := range shown {
		for _, secret := range secrets {
			if strings.Contains(s, secret) {
				t.Errorf("%.300q shows %q", s, secret)
			}
		}
	}
}

// The official ntfy plugin, built for WASM and run as the hub runs it,
// publishes to the server its settings grant, an approval link as a
// Review button; a burst of notifications is paced under the hub's host
// call limit, so the plugin is never stopped; its topic and token show
// nowhere, its errors included.
func TestOfficialNtfyPlugin(t *testing.T) {
	const topic, token = "lab-topic-s3cret", "tk_s3cret_0123"
	fake := &fakeNotifyAPI{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	m, audit, logs := startOfficialNotifier(t, "ntfy", map[string]string{"url": srv.URL}, u.Host, map[string]string{"topic": topic, "token": token}, 10*time.Second)

	link := "https://hub.lan:8443/#/approve/abc"
	if err := m.Notify(t.Context(), "ntfy", "phone", Notification{Channel: "phone", Title: "Approval needed", Body: "b", Link: link, LinkLabel: "Review"}); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	got := fake.bodies[0]
	fake.mu.Unlock()
	actions, _ := got["actions"].([]any)
	a, _ := actions[0].(map[string]any)
	if got["topic"] != topic || got["click"] != link || a["label"] != "Review" || a["url"] != link {
		t.Errorf("published %v", got)
	}

	// A burst, as a batch of automations would send: paced, not stopped.
	const burst = 15
	var wg sync.WaitGroup
	errs := make(chan error, burst)
	for range burst {
		wg.Go(func() {
			errs <- m.Notify(t.Context(), "ntfy", "phone", Notification{Channel: "phone", Body: "burst"})
		})
	}
	start := time.Now()
	wg.Wait()
	t.Logf("burst took %v", time.Since(start))
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("a notification of the burst: %v", err)
		}
	}
	if n := fake.count(); n != burst+1 {
		t.Errorf("the server got %d notifications, want %d", n, burst+1)
	}
	if s := status(m, "ntfy"); s.State != StateRunning || s.Restarts != 0 {
		t.Errorf("after the burst: state %s, %d restarts (%s)", s.State, s.Restarts, s.Error)
	}

	// The server refuses: the error is its answer, the topic and token
	// nowhere in it.
	fake.mu.Lock()
	fake.status = http.StatusForbidden
	fake.mu.Unlock()
	err := m.Notify(t.Context(), "ntfy", "phone", Notification{Channel: "phone", Body: "b"})
	if err == nil || !strings.Contains(err.Error(), "answered HTTP 403: forbidden") {
		t.Errorf("refused send: %v", err)
	}
	// Nothing sent while a notification is being delivered goes out.
	if err := m.Notify(sentBy(t.Context(), "ntfy", true), "ntfy", "phone", Notification{Body: "loop"}); !errors.Is(err, ErrNotifyFromPlugin) {
		t.Errorf("a nested notification through ntfy: %v, want ErrNotifyFromPlugin", err)
	}
	shownNowhere(t, m, audit, logs, topic, token)
	if err != nil {
		for _, s := range []string{topic, token} {
			if strings.Contains(err.Error(), s) {
				t.Errorf("error %q shows %q", err, s)
			}
		}
	}
}

// A notification the plugin answers after the hub stopped waiting (a slow
// server) fails that send only: the late result is dropped, the notifier,
// which declares no commands, is not stopped for it, and the next
// notification goes out. Approvals ride on this.
func TestOfficialNotifierLateReply(t *testing.T) {
	fake := &fakeNotifyAPI{delay: 1500 * time.Millisecond}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	m, _, _ := startOfficialNotifier(t, "ntfy", map[string]string{"url": srv.URL}, u.Host, map[string]string{"topic": "lab"}, time.Second)
	if err := m.Notify(t.Context(), "ntfy", "phone", Notification{Body: "slow"}); err == nil {
		t.Fatal("a send slower than the timeout succeeded")
	}
	fake.mu.Lock()
	fake.delay = 0
	fake.mu.Unlock()
	// The late result arrives now.
	time.Sleep(time.Second)
	if s := status(m, "ntfy"); s.State != StateRunning || s.Restarts != 0 {
		t.Fatalf("after a late reply: state %s, %d restarts (%s)", s.State, s.Restarts, s.Error)
	}
	if err := m.Notify(t.Context(), "ntfy", "phone", Notification{Body: "next"}); err != nil {
		t.Errorf("the next notification: %v", err)
	}
}

// The official Telegram plugin sends to a local Bot API server set in its
// settings (never api.telegram.org in a test), the link on its own line;
// its token and chat id show nowhere.
func TestOfficialTelegramPlugin(t *testing.T) {
	const botToken, chatID = "123456:AAs3cretTOKEN", "-100777000"
	fake := &fakeNotifyAPI{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	m, audit, logs := startOfficialNotifier(t, "telegram", map[string]string{"api_url": srv.URL}, u.Host,
		map[string]string{"bot_token": botToken, "chat_id": chatID}, 10*time.Second)

	link := "https://hub.lan:8443/#/approve/abc"
	if err := m.Notify(t.Context(), "telegram", "phone", Notification{Channel: "phone", Title: "t", Body: "b", Link: link, LinkLabel: "Review"}); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	path, body := fake.paths[0], fake.bodies[0]
	fake.mu.Unlock()
	if path != "/bot"+botToken+"/sendMessage" || body["chat_id"] != chatID || body["text"] != "t\nb\n"+link {
		t.Errorf("sent %s %v", path, body)
	}
	fake.mu.Lock()
	fake.status = http.StatusUnauthorized
	fake.mu.Unlock()
	err := m.Notify(t.Context(), "telegram", "phone", Notification{Channel: "phone", Body: "b"})
	if err == nil || !strings.Contains(err.Error(), "answered HTTP 401: Unauthorized") {
		t.Errorf("refused send: %v", err)
	}
	if err != nil && (strings.Contains(err.Error(), botToken) || strings.Contains(err.Error(), chatID)) {
		t.Errorf("error %q shows a secret", err)
	}
	shownNowhere(t, m, audit, logs, botToken, chatID)
}
