// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// The channels are listed with the plugin instance each sends through; a
// test-send goes through it, through policy as notify.test, audited, and a
// plugin's refusal is the answer.
func TestNotifyAPI(t *testing.T) {
	fake, n := newFakeNotifier(t)
	fake.fail = map[string]error{"family": errors.New("answered HTTP 403: forbidden")}
	f := newAPIFixture(t, true, func(c *Config) { c.Notify = n })
	if err := f.st.Admin().CreateSession(t.Context(), "s", time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	cookie := testCookie("s")

	if r := f.do(t, http.MethodGet, "/api/v1/notify/channels", "", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list = %d", r.StatusCode)
	}
	if r := f.do(t, http.MethodPost, "/api/v1/notify/channels/phone/test", "", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated test = %d", r.StatusCode)
	}
	r := f.do(t, http.MethodGet, "/api/v1/notify/channels", "", cookie)
	want := `{"channels":[{"name":"family","type":"plugin","plugin":"telegram","instance":"family"},` +
		`{"name":"phone","type":"plugin","plugin":"ntfy","instance":"phone"}]}` + "\n"
	if r.StatusCode != http.StatusOK || string(r.body) != want {
		t.Fatalf("list = %d %s", r.StatusCode, r.body)
	}

	if r := f.do(t, http.MethodPost, "/api/v1/notify/channels/phone/test", "", cookie); r.StatusCode != http.StatusNoContent {
		t.Fatalf("test send = %d %s", r.StatusCode, r.body)
	}
	if got := fake.sent("phone"); len(got) != 1 || got[0].Title != "Hearth" || !strings.HasPrefix(got[0].Body, "Test notification") || got[0].Link != "" {
		t.Errorf("sent %+v", got)
	}

	r = f.do(t, http.MethodPost, "/api/v1/notify/channels/family/test", "", cookie)
	if r.StatusCode != http.StatusBadGateway || !strings.Contains(string(r.body), "notify family (plugin telegram): answered HTTP 403: forbidden") {
		t.Errorf("failed send = %d %s", r.StatusCode, r.body)
	}
	if r := f.do(t, http.MethodPost, "/api/v1/notify/channels/pager/test", "", cookie); r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown channel = %d %s", r.StatusCode, r.body)
	}

	entries, err := f.st.Audit().List(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var tests []string
	for _, e := range entries {
		if e.Action != string(policy.NotifyTest) {
			continue
		}
		tests = append(tests, e.Target+" "+e.Decision)
		if e.ActorKind != policy.ActorWeb {
			t.Errorf("audit entry = %+v", e)
		}
	}
	if len(tests) != 2 {
		t.Errorf("notify.test audit entries = %q, want phone and family", tests)
	}
}

func TestNotifyAPIDisabled(t *testing.T) {
	f := newAPIFixture(t, true)
	if err := f.st.Admin().CreateSession(t.Context(), "s", time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if r := f.do(t, http.MethodGet, "/api/v1/notify/channels", "", testCookie("s")); r.StatusCode != http.StatusNotFound {
		t.Errorf("list without a notifier = %d", r.StatusCode)
	}
}
