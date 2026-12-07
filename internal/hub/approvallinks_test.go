// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gvart/hearth/internal/notify"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// fakeNotifier stands in for the notifier plugins channels send through
// (notify.PluginNotifier): it records what each channel is sent.
type fakeNotifier struct {
	mu   sync.Mutex
	msgs map[string][]notify.Message
	got  chan struct{}
	// fail is what each channel's plugin answers with: nil for sent.
	fail map[string]error
}

func (f *fakeNotifier) NotifyPlugin(_ context.Context, _, _, channel string, m notify.Message) error {
	f.mu.Lock()
	f.msgs[channel] = append(f.msgs[channel], m)
	err := f.fail[channel]
	f.mu.Unlock()
	select {
	case f.got <- struct{}{}:
	default:
	}
	return err
}

// sent are the messages channel was sent.
func (f *fakeNotifier) sent(channel string) []notify.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.msgs[channel])
}

// newFakeNotifier is a notifier of two channels, phone (through the ntfy
// plugin) and family (through telegram), sent to f.
func newFakeNotifier(t *testing.T) (*fakeNotifier, *notify.Notifier) {
	t.Helper()
	f := &fakeNotifier{msgs: map[string][]notify.Message{}, got: make(chan struct{}, 10)}
	n, err := notify.Parse([]byte("channels:\n" +
		"  phone: {type: plugin, plugin: ntfy, instance: phone}\n" +
		"  family: {type: plugin, plugin: telegram, instance: family}\n"))
	if err != nil {
		t.Fatal(err)
	}
	n.SetPlugins(f)
	return f, n
}

// last is the last message phone was sent, waiting for it.
func (f *fakeNotifier) last(t *testing.T) notify.Message {
	t.Helper()
	select {
	case <-f.got:
	case <-time.After(5 * time.Second):
		t.Fatal("no notification")
	}
	msgs := f.sent("phone")
	if len(msgs) == 0 {
		t.Fatal("no notification to phone")
	}
	return msgs[len(msgs)-1]
}

// linkFixture is an API whose policy holds dangerous automation actions
// and sends each hold to the phone channel with an approval link.
func linkFixture(t *testing.T, timeout time.Duration) (*apiFixture, *policy.Engine, *fakeNotifier) {
	t.Helper()
	ntfy, notifier := newFakeNotifier(t)
	var pol *policy.Engine
	f := newAPIFixture(t, true, func(c *Config) {
		pol = policy.NewWithConfig(c.Store.Audit(), c.Store.Approvals(), policy.Config{
			Actors:          map[string]map[policy.Class]policy.Mode{policy.ActorAutomation: {policy.Dangerous: policy.ModeConfirm}},
			ApprovalTimeout: timeout,
		})
		pol.OnHeld(NewApprovalNotifier(ApprovalNotifierConfig{
			Links: c.Store.ApprovalLinks(), Notifier: notifier, Channel: "phone",
			BaseURL: "https://hub.lan:8443/", Log: c.Log,
		}))
		c.Policy = pol
		c.Notify = notifier
	})
	return f, pol, ntfy
}

// holdExec starts a held automation exec and returns the approval link's
// secret, how many times it ran, and its outcome.
func holdExec(t *testing.T, pol *policy.Engine, ntfy *fakeNotifier) (secret string, runs func() int, done <-chan error) {
	t.Helper()
	var (
		mu sync.Mutex
		n  int
	)
	out := make(chan error, 1)
	go func() {
		out <- pol.Do(context.WithoutCancel(t.Context()), policy.Request{
			ActorKind: policy.ActorAutomation, ActorID: "disk-report", Action: policy.AutomationExec, Target: "pi",
			Detail: map[string]any{"command": "df -h"},
		}, func(context.Context) error { mu.Lock(); n++; mu.Unlock(); return nil })
	}()
	msg := ntfy.last(t)
	const prefix = "https://hub.lan:8443/#/approve/"
	if !strings.HasPrefix(msg.Link, prefix) || len(msg.Link) < len(prefix)+40 || msg.LinkLabel != "Review" {
		t.Fatalf("notification link = %q (%q); message %+v", msg.Link, msg.LinkLabel, msg)
	}
	if !strings.Contains(msg.Body, "automation/disk-report") || !strings.Contains(msg.Body, "automation.exec on pi") ||
		!strings.Contains(msg.Body, "df -h") {
		t.Errorf("notification body = %q", msg.Body)
	}
	return strings.TrimPrefix(msg.Link, prefix), func() int { mu.Lock(); defer mu.Unlock(); return n }, out
}

func tokenBody(secret string) string {
	b, _ := json.Marshal(map[string]string{"token": secret})
	return string(b)
}

func TestApprovalLinkDeniesOnce(t *testing.T) {
	f, pol, ntfy := linkFixture(t, time.Minute)
	secret, runs, done := holdExec(t, pol, ntfy)

	// Bad requests and wrong links decide nothing.
	if resp := f.send(t, http.MethodPost, "/api/v1/approval-link/deny", "text/plain", tokenBody(secret), nil); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("deny as text/plain = %d", resp.StatusCode)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/approval-link/deny", `{}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("deny without a token = %d", resp.StatusCode)
	}
	for _, path := range []string{"/api/v1/approval-link", "/api/v1/approval-link/deny"} {
		if resp := f.do(t, http.MethodPost, path, tokenBody(secret+"x"), nil); resp.StatusCode != http.StatusGone {
			t.Errorf("%s with a wrong token = %d, want 410", path, resp.StatusCode)
		}
	}

	// The page shows the action, without a session and without using the link.
	for range 2 {
		resp := f.do(t, http.MethodPost, "/api/v1/approval-link", tokenBody(secret), nil)
		ap := decode[ApprovalJSON](t, resp)
		if resp.StatusCode != http.StatusOK || ap.Action != "automation.exec" || ap.Target != "pi" || ap.Status != store.ApprovalPending {
			t.Fatalf("peek = %d %+v", resp.StatusCode, ap)
		}
	}
	if runs() != 0 {
		t.Fatal("ran before approval")
	}

	if resp := f.do(t, http.MethodPost, "/api/v1/approval-link/deny", tokenBody(secret), nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("deny = %d %s", resp.StatusCode, resp.body)
	}
	if err := <-done; !errors.Is(err, policy.ErrDenied) || runs() != 0 {
		t.Fatalf("held action = %v, runs %d; want denied", err, runs())
	}
	// The link is spent: no second deny, no peek.
	for _, path := range []string{"/api/v1/approval-link/deny", "/api/v1/approval-link"} {
		resp := f.do(t, http.MethodPost, path, tokenBody(secret), nil)
		if resp.StatusCode != http.StatusGone {
			t.Errorf("%s after use = %d, want 410", path, resp.StatusCode)
		}
		noRuleNamed(t, resp.body)
	}
	if runs() != 0 {
		t.Errorf("runs = %d, want 0", runs())
	}

	entries, err := f.st.Audit().List(t.Context(), 20)
	if err != nil {
		t.Fatal(err)
	}
	var deniedByLink bool
	for _, e := range entries {
		if e.ActorKind == policy.ActorApprovalLink && e.Action == string(policy.ApprovalDeny) && e.Decision == policy.Allow {
			deniedByLink = e.ActorID == "127.0.0.1"
		}
		if strings.Contains(e.Result+e.Target+string(e.Detail), secret) {
			t.Errorf("audit entry holds the link secret: %+v", e)
		}
	}
	if !deniedByLink {
		t.Error("no audit entry for the denial by link")
	}
	if strings.Contains(f.logs.String(), secret) {
		t.Error("the link secret is in the logs")
	}
}

func TestApprovalLinkDenies(t *testing.T) {
	f, pol, ntfy := linkFixture(t, time.Minute)
	secret, runs, done := holdExec(t, pol, ntfy)
	if resp := f.do(t, http.MethodPost, "/api/v1/approval-link/deny", tokenBody(secret), nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("deny = %d %s", resp.StatusCode, resp.body)
	}
	if err := <-done; !errors.Is(err, policy.ErrDenied) || runs() != 0 {
		t.Fatalf("held action = %v, runs %d; want denied", err, runs())
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/approval-link/deny", tokenBody(secret), nil); resp.StatusCode != http.StatusGone {
		t.Errorf("deny after deny = %d, want 410", resp.StatusCode)
	}
}

// An approval decided elsewhere first leaves its link unable to decide.
func TestApprovalLinkAfterUIDecision(t *testing.T) {
	f, pol, ntfy := linkFixture(t, time.Minute)
	secret, _, done := holdExec(t, pol, ntfy)
	c := sessionCookie(t, f.login(t, testPassword))
	list := decode[[]ApprovalJSON](t, f.do(t, http.MethodGet, "/api/v1/approvals", "", c))
	if len(list) != 1 {
		t.Fatalf("pending = %+v", list)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/approvals/"+list[0].ID+"/deny", "", c); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("UI deny = %d", resp.StatusCode)
	}
	if err := <-done; !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("held action = %v, want denied", err)
	}
	resp := f.do(t, http.MethodPost, "/api/v1/approval-link", tokenBody(secret), nil)
	if ap := decode[ApprovalJSON](t, resp); resp.StatusCode != http.StatusOK || ap.Status != store.ApprovalDenied {
		t.Errorf("peek after UI deny = %d %+v", resp.StatusCode, ap)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/approval-link/deny", tokenBody(secret), nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("deny after UI deny = %d, want 409", resp.StatusCode)
	}
}

func TestApprovalLinkExpires(t *testing.T) {
	f, pol, ntfy := linkFixture(t, 300*time.Millisecond)
	secret, runs, done := holdExec(t, pol, ntfy)
	if err := <-done; !errors.Is(err, policy.ErrDenied) || runs() != 0 {
		t.Fatalf("unapproved action = %v, runs %d; want denied on expiry", err, runs())
	}
	for _, path := range []string{"/api/v1/approval-link", "/api/v1/approval-link/deny"} {
		if resp := f.do(t, http.MethodPost, path, tokenBody(secret), nil); resp.StatusCode != http.StatusGone {
			t.Errorf("%s after expiry = %d, want 410", path, resp.StatusCode)
		}
	}
	if runs() != 0 {
		t.Error("ran after expiry")
	}
}

// Without a link (the store cannot hold one) the hold is still notified.
func TestApprovalNotifierWithoutLink(t *testing.T) {
	ntfy, notifier := newFakeNotifier(t)
	st := newTestStore(t)
	_ = st.Close() // every write now fails
	hook := NewApprovalNotifier(ApprovalNotifierConfig{
		Links: st.ApprovalLinks(), Notifier: notifier, Channel: "phone", BaseURL: "https://hub.lan:8443",
		Log: slog.New(slog.DiscardHandler),
	})
	hook(t.Context(), store.Approval{
		ID: "a", ActorKind: "automation", ActorID: "x", Action: "automation.exec", Class: "dangerous",
		ExpiresAt: time.Now().Add(time.Minute),
	})
	msg := ntfy.last(t)
	if msg.Link != "" {
		t.Errorf("message has a link: %+v", msg)
	}
	if !strings.Contains(msg.Body, "in Hearth") {
		t.Errorf("body = %q", msg.Body)
	}
}

// Approval links go to the channel approval_notify picks, and to no other:
// a channel an automation sends to never gets one, nor does the channel a
// test-send goes to. The link can only deny: approving through it is
// refused, the action still held.
func TestApprovalLinkOnlyToThePickedChannel(t *testing.T) {
	f, pol, ntfy := linkFixture(t, time.Minute)
	secret, runs, done := holdExec(t, pol, ntfy)
	// The family channel, also a notifier plugin's, was sent nothing.
	if got := ntfy.sent("family"); len(got) != 0 {
		t.Fatalf("a channel not picked for approvals got %+v", got)
	}
	// What else goes out to it carries no link: a test-send, as an
	// automation's notify does (automation.notify sends Send's title and
	// message only).
	cookie := registrySession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/notify/channels/family/test", "", cookie); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("test-send = %d %s", resp.StatusCode, resp.body)
	}
	for _, m := range ntfy.sent("family") {
		if m.Link != "" || strings.Contains(m.Body, "approve") {
			t.Errorf("family was sent %+v: an approval link", m)
		}
	}
	if len(ntfy.sent("phone")) != 1 {
		t.Errorf("phone got %d messages, want the one approval", len(ntfy.sent("phone")))
	}
	resp := f.do(t, http.MethodPost, "/api/v1/approval-link/approve", tokenBody(secret), nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "signin_required" {
		t.Fatalf("approve by link = %d %s, want 403 signin_required", resp.StatusCode, resp.body)
	}
	noRuleNamed(t, resp.body)
	select {
	case err := <-done:
		t.Fatalf("the action was decided by an approve link: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/approval-link/deny", tokenBody(secret), nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("deny = %d %s", resp.StatusCode, resp.body)
	}
	if err := <-done; !errors.Is(err, policy.ErrDenied) || runs() != 0 {
		t.Fatalf("held action = %v, runs %d; want denied", err, runs())
	}
}

// A plugin command's message names the command, plugin and instance before
// its args, and cuts a long detail on a rune boundary.
func TestApprovalMessageArgsLast(t *testing.T) {
	ap := store.Approval{
		ActorKind: "web", ActorID: "admin", Action: "plugin.command.dangerous", Class: "dangerous", Target: "proxmox/stop",
		Detail: json.RawMessage(`{"args":{"kind":"qemu","name":"` + strings.Repeat("é", 200) + `","vmid":100},"command":"stop","instance":"rack","plugin":"proxmox","version":"0.1.0"}`),
	}
	body := approvalMessage(ap).Body
	want := `{"command":"stop","instance":"rack","plugin":"proxmox","version":"0.1.0","args":{"kind":"qemu","name":"éé`
	if !strings.Contains(body, want) {
		t.Errorf("body %q does not start its detail with %q", body, want)
	}
	if !utf8.ValidString(body) || !strings.Contains(body, "é…") {
		t.Errorf("body %q is not cut on a rune boundary", body)
	}
}
