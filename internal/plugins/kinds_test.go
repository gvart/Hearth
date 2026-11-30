// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"errors"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// A plugin gets the requests of the kinds its manifest declares, and no
// other: the hub never sends one of an undeclared kind.
func TestKindRequests(t *testing.T) {
	man := helperManifest(t, "kinds", "v2")
	man.Protocol = 2
	man.Kinds = []string{PluginKindNotifier, PluginKindDiscoverySource, PluginKindLLM}
	plain := helperManifest(t, "plain", "v2")
	plain.Protocol = 2
	plain.Kinds = []string{PluginKindIntegration}
	m, _ := startManager(t, policy.Config{}, man, plain)
	waitFor(t, "the plugins", func() bool {
		return status(m, "kinds").State == StateRunning && status(m, "plain").State == StateRunning
	})
	ctx := t.Context()
	if err := m.Notify(ctx, "kinds", "", Notification{Title: "t", Body: "b"}); err != nil {
		t.Errorf("Notify = %v", err)
	}
	hosts, err := m.Hosts(ctx, "kinds", "")
	if err != nil || len(hosts) != 1 || hosts[0].IP != "10.0.0.9" {
		t.Errorf("Hosts = %+v, %v", hosts, err)
	}
	// What goes to an llm plugin is redacted first.
	data, err := m.kindRequestTo(ctx, "kinds", "", typeComplete, map[string]any{"messages": []ChatMessage{{Role: "user", Content: "x"}}})
	if err != nil || !strings.Contains(string(data), `"got":"complete"`) {
		t.Errorf("complete = %s, %v", data, err)
	}
	ans, err := m.Complete(ctx, "kinds", "", Completion{Messages: []ChatMessage{{Role: "user", Content: "password: hunter2"}}, MaxTokens: 10})
	if err != nil || !strings.HasPrefix(ans.Text, "done ") || strings.Contains(ans.Text, "hunter2") {
		t.Errorf("Complete = %q, %v", ans.Text, err)
	}
	// A request larger than a plugin takes is refused, not cut.
	big := Completion{Messages: []ChatMessage{{Role: "user", Content: strings.Repeat("x", MaxCompletion)}}}
	if _, err := m.Complete(ctx, "kinds", "", big); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Complete of %d bytes = %v, want ErrTooLarge", MaxCompletion, err)
	}

	before := status(m, "plain").Devices[0].Entities[0].State
	for _, typ := range []string{typeNotify, typeHosts, typeMetricsQuery, typeComplete} {
		if _, err := m.kindRequestTo(ctx, "plain", "", typ, struct{}{}); !errors.Is(err, ErrKindNotDeclared) {
			t.Errorf("%s to a plugin without its kind = %v", typ, err)
		}
	}
	if _, err := m.QueryMetrics(ctx, "kinds", "", MetricsQuery{Device: "d", Metric: "cpu"}); !errors.Is(err, ErrKindNotDeclared) {
		t.Errorf("metrics.query to a plugin without metrics-source = %v", err)
	}
	if _, err := m.kindRequestTo(ctx, "kinds", "", "exec", struct{}{}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("a request of no kind = %v", err)
	}
	if got := status(m, "plain").Devices[0].Entities[0].State; string(got) != string(before) {
		t.Errorf("the plugin without the kinds got something: %s → %s", before, got)
	}
	// Forwarded from another master: the same checks.
	if _, err := m.RunForwarded(ctx, Forwarded{Plugin: "plain", Kind: typeNotify, Request: CommandRequest{Command: "kind"}, Digest: releaseDigest(plain)}); !errors.Is(err, ErrKindNotDeclared) {
		t.Errorf("forwarded notify to a plugin without the kind = %v", err)
	}
	if _, err := m.RunForwarded(ctx, Forwarded{Plugin: "kinds", Kind: typeNotify, Request: CommandRequest{Command: "kind"}, Digest: "other"}); !errors.Is(err, ErrNotHere) {
		t.Errorf("forwarded notify of another release = %v", err)
	}
}
