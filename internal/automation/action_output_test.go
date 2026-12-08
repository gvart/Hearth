// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
	"github.com/gvart/hearth/internal/store"
)

// TestExecOutputOnTheRun checks an exec action's output reaches its step of
// the run, redacted and capped, and never the run's error or the audit log;
// and that the stderr tail an agent puts in its error is redacted too.
func TestExecOutputOnTheRun(t *testing.T) {
	const secret = "s3cr3t-value-xyz"
	long := strings.Repeat("x", 6000) + "\nlast line password=" + secret + "\n"
	tests := []struct {
		name       string
		result     *agentv1.ExecResult
		wantStatus string
		// wantOutput is how the step's output ends; wantErr part of its error.
		wantOutput string
		wantErr    string
	}{
		{
			name:       "output is kept, redacted",
			result:     &agentv1.ExecResult{Output: "Filesystem Size\n/dev/sda1 32G\napi_key: " + secret},
			wantStatus: StatusSucceeded, wantOutput: "api_key: [REDACTED]",
		},
		{
			name: "a long output keeps its tail", result: &agentv1.ExecResult{Output: long},
			wantStatus: StatusSucceeded, wantOutput: "last line password=[REDACTED]",
		},
		{
			name:       "a failed command keeps its output, and its error is redacted",
			result:     &agentv1.ExecResult{ExitCode: 1, Error: "exit status 1: token=" + secret, Output: "token=" + secret},
			wantStatus: StatusFailed, wantOutput: "token=[REDACTED]", wantErr: "exit status 1: token=[REDACTED]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agents := &fakeAgents{result: tt.result}
			rec, audit := runOnce(t, deviceAutomation("exec", "    command: [/usr/bin/df, -h]"),
				ActionDeps{Agents: agents}, "fix-pi")
			run := rec.all()[0]
			if run.Status != tt.wantStatus {
				t.Fatalf("status = %s, want %s (%s)", run.Status, tt.wantStatus, run.Error)
			}
			got := steps(t, run)[1]
			if !strings.HasSuffix(strings.TrimSpace(got.Output), tt.wantOutput) {
				t.Errorf("output = %q, want it to end with %q", got.Output, tt.wantOutput)
			}
			if len(got.Output) > maxStepOutput {
				t.Errorf("output is %d bytes, want at most %d", len(got.Output), maxStepOutput)
			}
			if tt.wantErr != "" && !strings.Contains(got.Error, tt.wantErr) {
				t.Errorf("step error = %q, want it to contain %q", got.Error, tt.wantErr)
			}
			if strings.Contains(run.Error, "Filesystem") {
				t.Errorf("the run's error holds the output: %q", run.Error)
			}
			texts := []string{string(run.Steps), run.Error}
			for _, e := range audit.all() {
				texts = append(texts, e.Result, string(e.Detail))
				if strings.Contains(string(e.Detail), "Filesystem") || strings.Contains(e.Result, "Filesystem") {
					t.Errorf("the audit log holds the output: %+v", e)
				}
			}
			for _, s := range texts {
				if strings.Contains(s, secret) {
					t.Errorf("the secret leaked: %q", s)
				}
			}
		})
	}
}

// TestRedactTailCutPEM checks output whose tail begins inside a PEM block,
// its BEGIN line cut off by the agent, hides the block's body.
func TestRedactTailCutPEM(t *testing.T) {
	const body = "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7"
	tests := []struct{ in, want string }{
		{body + "\n-----END PRIVATE KEY-----\nafter", "[REDACTED PEM BLOCK]\nafter"},
		{"ok\n-----BEGIN CERTIFICATE-----\n" + body + "\n-----END CERTIFICATE-----\nafter", "ok\n[REDACTED PEM BLOCK]\nafter"},
		{"plain output", "plain output"},
	}
	for _, tt := range tests {
		if got := redactTail(tt.in); got != tt.want {
			t.Errorf("redactTail(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	if got := redactAgentError("exit status 1: "+body+"\n-----END RSA PRIVATE KEY-----", nil); got != "exit status 1: [REDACTED PEM BLOCK]\n" {
		t.Errorf("redactAgentError = %q", got)
	}
}

// TestRedactAgentError checks a stderr tail as long as an agent sends loses
// its cut first line or word, and secret answers go before ai.Redact runs.
func TestRedactAgentError(t *testing.T) {
	long := "ssword=hunter2 " + strings.Repeat("x", agentStderrTail-25) + "\nlast line" // 256 bytes
	oneLine := "ssword=hunter2 " + strings.Repeat("y", agentStderrTail-15)
	tests := []struct {
		name, msg string
		secrets   map[string]string
		want      string
	}{
		{name: "cut at a line", msg: "exit status 1: " + long, want: "exit status 1: last line"},
		{name: "cut in one line", msg: "exit status 1: " + oneLine, want: "exit status 1: " + strings.Repeat("y", agentStderrTail-15)},
		{name: "short tail kept", msg: "exit status 1: no such file", want: "exit status 1: no such file"},
		{
			name: "secret answer first", msg: "exit status 1: got abc password=xyz",
			secrets: map[string]string{"s": "abc password=xyz"}, want: "exit status 1: got [secret]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := redactAgentError(tt.msg, tt.secrets)
			if got != tt.want || strings.Contains(got, "hunter2") {
				t.Errorf("redactAgentError = %q, want %q", got, tt.want)
			}
		})
	}
	var out string
	keepOutput(withOutput(t.Context(), &out, map[string]string{"s": "abc password=xyz"}), "got abc password=xyz")
	if out != "got [secret]" {
		t.Errorf("output = %q, want the secret answer taken out first", out)
	}
}

func TestCommandLine(t *testing.T) {
	tests := []struct {
		argv []string
		want string
	}{
		{[]string{"/usr/bin/df", "-h"}, "/usr/bin/df -h"},
		{[]string{"/bin/echo", "two words", ""}, `/bin/echo "two words" ""`},
		{[]string{"/bin/sh", "-c", `echo "hi"`}, `/bin/sh -c "echo \"hi\""`},
	}
	for _, tt := range tests {
		if got := commandLine(tt.argv); got != tt.want {
			t.Errorf("commandLine(%q) = %q, want %q", tt.argv, got, tt.want)
		}
	}
}

// TestHeldExecShowsItsCommand holds an exec for approval: the approver reads
// the command, redacted, while the audit log never holds it.
func TestHeldExecShowsItsCommand(t *testing.T) {
	const secret = "s3cr3t-value-xyz"
	st, err := store.Open(context.Background(), t.TempDir()+"/hearth.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	audit := &auditLog{}
	cfg := policy.Config{Actors: map[string]map[policy.Class]policy.Mode{
		policy.ActorAutomation: {policy.Dangerous: policy.ModeConfirm},
	}}
	pol := policy.NewWithConfig(audit, st.Approvals(), cfg)
	kinds := actionKinds(ActionDeps{Agents: &fakeAgents{result: &agentv1.ExecResult{}}})
	a, err := Parse("test.yaml", []byte(deviceAutomation("exec",
		`    command: [/usr/bin/curl, -H, "Authorization: Bearer `+secret+`", "http://x/a b"]`)), kinds)
	if err != nil {
		t.Fatal(err)
	}
	rt := New(Config{Kinds: kinds, Policy: pol, Runs: &recorder{}})
	ctx, cancel := context.WithCancel(context.Background())
	rt.reconcile(ctx, []*Automation{a})
	t.Cleanup(func() {
		cancel()
		rt.reconcile(ctx, nil)
	})
	if err := rt.Fire(a.ID, "go"); err != nil {
		t.Fatal(err)
	}
	var held store.Approval
	eventually(t, "the exec held for approval", func() bool {
		pending, err := st.Approvals().List(ctx, store.ApprovalPending, 10)
		if err != nil || len(pending) != 1 {
			return false
		}
		held = pending[0]
		return true
	})
	// Denied before the runtime stops (cleanups run last first): the held run
	// waits on policy past its own cancellation.
	t.Cleanup(func() {
		_ = pol.Decide(context.Background(), policy.ActorWeb, "10.0.0.1", held.ID, false, nil)
	})
	var detail map[string]any
	if err := json.Unmarshal(held.Detail, &detail); err != nil {
		t.Fatal(err)
	}
	want := `/usr/bin/curl -H "Authorization: [REDACTED]" "http://x/a b"`
	if got := detail[policy.DetailPlan]; got != want {
		t.Errorf("plan = %q, want %q", got, want)
	}
	if held.Target != "pi" {
		t.Errorf("target = %q, want the device", held.Target)
	}
	for _, e := range audit.all() {
		if strings.Contains(string(e.Detail), "curl") || strings.Contains(string(e.Detail), secret) {
			t.Errorf("the audit log holds the command: %s", e.Detail)
		}
	}
}

// TestRunbookExecOutput checks a runbook's exec step keeps the output of its
// latest attempt, with the run's secret answers and credentials taken out.
func TestRunbookExecOutput(t *testing.T) {
	const answer = "my-answer-42"
	agents := &fakeAgents{result: &agentv1.ExecResult{Output: "got my-answer-42 and password=hunter2"}}
	h := newRBHarness(t, `id: rb
steps:
  - id: note
    type: prompt
    message: A secret?
    secret: true
  - id: run
    type: action
    action: {type: exec, device: pi4, command: [/bin/true]}
`, policy.Config{DangerousAutomations: []string{"runbook/rb"}})
	maps.Copy(h.kinds.Actions, Actions(ActionDeps{Agents: agents}))
	h.rb = h.engine()
	h.run(h.rb)
	id := h.start("rb")
	h.await(id, RunbookWaiting)
	h.answer(id, "note", answer)
	run := h.await(id, RunbookSucceeded)
	var out string
	for _, s := range run.Steps {
		if s.ID == "run" {
			out = s.Output
		}
	}
	if want := "got [secret] and password=[REDACTED]"; out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	stored, err := h.st.RunbookRuns().Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(stored.State); strings.Contains(s, answer) || strings.Contains(s, "hunter2") {
		t.Error("the run's state holds a secret")
	}
}
