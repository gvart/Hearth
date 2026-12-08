// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/gvart/hearth/internal/ai"
	"github.com/gvart/hearth/internal/policy"
	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
)

// Agents runs requests on devices through their agents: *hub.Agents. device
// is a device id, name or hostname.
type Agents interface {
	Exec(ctx context.Context, device string, req *agentv1.ExecRequest) (*agentv1.ExecResult, error)
}

// ActionDeps are what the exec, restart, webhook and notify actions use when they
// run. Zero values are enough to load and plan automations.
type ActionDeps struct {
	Agents Agents
	// HTTP sends webhooks; nil means a default client.
	HTTP *http.Client
	// Notifier sends notify actions; nil (as in a dry run) skips checking
	// that their channels exist.
	Notifier Notifier
	// Plugins runs plugin_command actions; nil (as in a dry run) leaves each
	// one dangerous, and denies it when it runs.
	Plugins Plugins
	// Probers run check actions that name a device in from; nil fails them
	// when they run.
	Probers Probers
}

// Actions returns the exec, restart, check, vip_claim, vip_release, webhook, notify and plugin_command
// action kinds, to add to Builtin's. The kube_* actions of the built-in
// Kubernetes integration are refused, naming the plugin command that
// replaces each.
func Actions(d ActionDeps) map[string]Builder[Action] {
	if d.HTTP == nil {
		d.HTTP = &http.Client{}
	}
	out := map[string]Builder[Action]{
		"exec":      func(p Params) (Action, error) { return buildExec(p, d.Agents) },
		"restart":   func(p Params) (Action, error) { return buildRestart(p, d.Agents) },
		"check":     func(p Params) (Action, error) { return buildCheckAction(p, d.Probers) },
		"vip_claim": func(p Params) (Action, error) { return buildVIP(p, d.Agents, false) },
		"vip_release": func(p Params) (Action, error) {
			return buildVIP(p, d.Agents, true)
		},
		"webhook": func(p Params) (Action, error) { return buildWebhook(p, d.HTTP) },
		"notify":  func(p Params) (Action, error) { return buildNotify(p, d.Notifier) },
		"plugin_command": func(p Params) (Action, error) {
			return buildPluginCommand(p, d.Plugins)
		},
	}
	for typ, command := range removedKubeActions {
		out[typ] = func(Params) (Action, error) {
			return nil, fmt.Errorf("%s is gone: use a plugin_command with plugin: kubernetes, instance: the cluster, "+
				"and command: %s (see docs/kubernetes.md)", typ, command)
		}
	}
	return out
}

// removedKubeActions map the kube_* actions of the built-in Kubernetes
// integration to the commands of the official kubernetes plugin that replace
// them. An automation or runbook with one no longer loads (pre-1.0: no shim).
var removedKubeActions = map[string]string{
	"kube_restart":     "restart_workload",
	"kube_scale":       "scale_workload",
	"kube_delete_pod":  "delete_pod",
	"kube_cordon":      "cordon",
	"kube_uncordon":    "uncordon",
	"kube_drain":       "drain",
	"kube_node_delete": "delete_node",
}

const (
	// defaultAgentTimeout bounds an exec or restart that sets no timeout.
	defaultAgentTimeout = time.Minute
	// maxAgentTimeout is the longest timeout an action may set; agents cap
	// it the same way.
	maxAgentTimeout = 10 * time.Minute
	// answerGrace is how long the hub waits past the timeout for the
	// agent's answer before giving up on it.
	answerGrace = 15 * time.Second
)

// agentAction is an action a device's agent executes: exec or restart.
type agentAction struct {
	agents  Agents
	device  Text
	timeout time.Duration
	policy  policy.Action
	desc    string
	// what names the action in errors, never with its arguments.
	what string
	// plan says what it runs, arguments included, for an approver only.
	plan string
	req  func() *agentv1.ExecRequest
}

// approvalPlan is what an approver reads before deciding: the command and
// its arguments, or the service, with credentials redacted. It goes in the
// approval only (policy.DetailPlan), never in the audit log, and is cleared
// once the approval is decided.
func (a *agentAction) approvalPlan() string { return ai.Redact(a.plan).Text }

// approvalPlanner is an action that tells an approver what it would run.
type approvalPlanner interface{ approvalPlan() string }

// withApprovalPlan sets req's plan for an approver, when impl has one.
func withApprovalPlan(req *policy.Request, impl any) {
	if p, ok := impl.(approvalPlanner); ok {
		req.ApprovalDetail = map[string]any{policy.DetailPlan: p.approvalPlan()}
	}
}

// maxStepOutput bounds the output of a command kept on a run's step: the
// agent sends at most its last 4 KiB, and redacting can lengthen it.
const maxStepOutput = 4 << 10

// outputKey is the context key of an outputSink.
type outputKey struct{}

// outputSink is where an exec action leaves its command's output, and the
// secret answers of its run to take out of that output and of its error.
type outputSink struct {
	out     *string
	secrets map[string]string
}

// withOutput returns ctx in which an exec action leaves in *out the output
// its command reported, redacted and capped: for its run's step record only,
// never for a log or the audit. secrets, a runbook run's secret answers, are
// taken out of the output and the action's error before anything else.
func withOutput(ctx context.Context, out *string, secrets map[string]string) context.Context {
	return context.WithValue(ctx, outputKey{}, outputSink{out: out, secrets: secrets})
}

// keepOutput leaves raw, redacted and capped, where withOutput says.
func keepOutput(ctx context.Context, raw string) {
	if sink, ok := ctx.Value(outputKey{}).(outputSink); ok && sink.out != nil && raw != "" {
		*sink.out = tailOf(redactTail(scrubText(raw, sink.secrets)), maxStepOutput)
	}
}

// runSecrets are the secret answers withOutput put in ctx.
func runSecrets(ctx context.Context) map[string]string {
	sink, _ := ctx.Value(outputKey{}).(outputSink)
	return sink.secrets
}

// redactTail redacts s, the tail of what a command wrote: ai.Redact, after
// hiding what comes before an END line with no BEGIN line before it, the end
// of a PEM block whose start was cut off, which ai.Redact cannot recognise.
func redactTail(s string) string {
	if end := strings.Index(s, "-----END "); end >= 0 {
		if begin := strings.Index(s, "-----BEGIN "); begin < 0 || begin > end {
			rest := s[end:]
			if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
				rest = rest[nl+1:]
			} else {
				rest = ""
			}
			s = "[REDACTED PEM BLOCK]\n" + rest
		}
	}
	return ai.Redact(s).Text
}

// agentStderrTail is how much of stderr an agent appends to a failed
// command's error, at most.
const agentStderrTail = 256

// redactAgentError redacts an agent's error, "exit status 3: <stderr tail>",
// after taking secrets out of it: the tail as redactTail does, since it may
// begin inside a PEM block, and without its first line or word when it is
// as long as an agent sends, so cut, since a secret's name may be cut from
// its value.
func redactAgentError(msg string, secrets map[string]string) string {
	msg = scrubText(msg, secrets)
	head, tail, ok := strings.Cut(msg, ": ")
	if !ok {
		return ai.Redact(msg).Text
	}
	if len(tail) > agentStderrTail-utf8.UTFMax {
		tail = dropCutHead(tail)
	}
	return ai.Redact(head).Text + ": " + redactTail(tail)
}

// RedactAgentError redacts an agent's report of a failed command, as the
// hub keeps it on a run or in the audit log.
func RedactAgentError(msg string) string { return redactAgentError(msg, nil) }

// dropCutHead drops the start of s, a text whose beginning was cut off, up to
// its first line break, or, in a single line, its first blank: all of s when
// it has neither.
func dropCutHead(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[i+1:]
	}
	return ""
}

// tailOf is the end of s, at most n bytes, cut on a rune boundary.
func tailOf(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for s != "" && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

func (a *agentAction) Describe() string      { return a.desc }
func (a *agentAction) Policy() policy.Action { return a.policy }
func (a *agentAction) Target() Text          { return a.device }
func (a *agentAction) texts() []Text         { return []Text{a.device} }

// Precheck refuses an action beyond the capability ceiling the device's
// agent reported, when agents can tell (*hub.Agents can), so policy denies
// it instead of holding it for approval or running it.
func (a *agentAction) Precheck(ctx context.Context, ev Event) error {
	c, ok := a.agents.(interface {
		Check(ctx context.Context, device string, req *agentv1.ExecRequest) error
	})
	if !ok {
		return nil
	}
	device, err := renderDevice(ctx, a.device, ev)
	if err != nil {
		return nil // Run reports it
	}
	return c.Check(ctx, device, a.req())
}

func (a *agentAction) Run(ctx context.Context, ev Event) error {
	if a.agents == nil {
		return errors.New("this hub does not run actions on devices")
	}
	device, err := renderDevice(ctx, a.device, ev)
	if err != nil {
		return err
	}
	req := a.req()
	req.Timeout = durationpb.New(a.timeout)
	ctx, cancel := context.WithTimeout(ctx, a.timeout+answerGrace)
	defer cancel()
	res, err := a.agents.Exec(ctx, device, req)
	if err != nil {
		return fmt.Errorf("%s: %w", a.what, err)
	}
	if res.GetDenied() {
		return fmt.Errorf("%s on device %s: %w", a.what, device, policy.ErrBeyondCeiling)
	}
	keepOutput(ctx, res.GetOutput())
	// The agent's error may end with what the command wrote to stderr:
	// it goes on the run record, so it is redacted like the output.
	msg := res.GetError()
	if agentStoppedCommand(msg) {
		return fmt.Errorf("%s on device %s: %s: %w", a.what, device, redactAgentError(msg, runSecrets(ctx)), ErrOutcomeUnknown)
	} else if msg != "" {
		return fmt.Errorf("%s on device %s: %s", a.what, device, redactAgentError(msg, runSecrets(ctx)))
	}
	return nil
}

// agentStoppedCommand reports whether msg, an agent's report of a command, says
// the agent stopped the command before it ended: it may have done part of its
// work. Agents report this only as text.
func agentStoppedCommand(msg string) bool {
	return strings.HasPrefix(msg, context.DeadlineExceeded.Error()+" after ") ||
		strings.HasPrefix(msg, context.Canceled.Error()+" after ")
}

// renderDevice renders a device field, which must not come out empty.
func renderDevice(ctx context.Context, device Text, ev Event) (string, error) {
	d, err := device.Render(ctx, ev)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(d) == "" {
		return "", fmt.Errorf("device %q is empty for this event", device)
	}
	return d, nil
}

// deviceText parses a device field: required, and may be a template.
func deviceText(p Params, raw string) (Text, error) {
	if raw == "" {
		return Text{}, errors.New("device is required")
	}
	return p.Text(raw, "device")
}

// agentTimeout checks a timeout field: 0 means the default.
func agentTimeout(d time.Duration) (time.Duration, error) {
	switch {
	case d == 0:
		return defaultAgentTimeout, nil
	case d < 0 || d > maxAgentTimeout:
		return 0, fmt.Errorf("timeout must be between 0 and %s", maxAgentTimeout)
	}
	return d, nil
}

func buildExec(p Params, agents Agents) (Action, error) {
	var cfg struct {
		Device  string        `yaml:"device"`
		Command []string      `yaml:"command"`
		Timeout time.Duration `yaml:"timeout"`
	}
	if err := p.Decode(&cfg); err != nil {
		return nil, err
	}
	device, err := deviceText(p, cfg.Device)
	if err != nil {
		return nil, err
	}
	if len(cfg.Command) == 0 || cfg.Command[0] == "" {
		return nil, errors.New("command is required: a list, program first, e.g. [/usr/bin/df, -h]")
	}
	timeout, err := agentTimeout(cfg.Timeout)
	if err != nil {
		return nil, err
	}
	argv := cfg.Command
	return &agentAction{
		agents: agents, device: device, timeout: timeout, policy: policy.AutomationExec,
		desc: fmt.Sprintf("run %q", argv), what: "exec " + argv[0], plan: commandLine(argv),
		req: func() *agentv1.ExecRequest {
			return &agentv1.ExecRequest{Action: &agentv1.ExecRequest_Command{Command: &agentv1.Command{Argv: argv}}}
		},
	}, nil
}

// commandLine is argv as one line, each argument quoted when it holds a
// space, a quote or nothing, so an approver sees where arguments split.
func commandLine(argv []string) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		if arg == "" || strings.ContainsAny(arg, " \t\n\"'\\") {
			arg = strconv.Quote(arg)
		}
		parts[i] = arg
	}
	return strings.Join(parts, " ")
}

// serviceManagers are the managers a restart may name, as the agent's
// --allow-restart does.
var serviceManagers = []string{"systemd", "systemd-user", "docker"}

func buildRestart(p Params, agents Agents) (Action, error) {
	var cfg struct {
		Device  string        `yaml:"device"`
		Service string        `yaml:"service"`
		Timeout time.Duration `yaml:"timeout"`
	}
	if err := p.Decode(&cfg); err != nil {
		return nil, err
	}
	device, err := deviceText(p, cfg.Device)
	if err != nil {
		return nil, err
	}
	manager, name, ok := strings.Cut(cfg.Service, ":")
	if !ok || name == "" || !slices.Contains(serviceManagers, manager) {
		return nil, fmt.Errorf("service must be manager:name with manager one of %s, e.g. systemd:pihole-FTL.service",
			strings.Join(serviceManagers, ", "))
	}
	timeout, err := agentTimeout(cfg.Timeout)
	if err != nil {
		return nil, err
	}
	return &agentAction{
		agents: agents, device: device, timeout: timeout, policy: policy.AutomationRestart,
		desc: "restart " + cfg.Service, what: "restart " + cfg.Service, plan: "restart " + cfg.Service,
		req: func() *agentv1.ExecRequest {
			return &agentv1.ExecRequest{Action: &agentv1.ExecRequest_Restart{
				Restart: &agentv1.RestartService{Manager: manager, Name: name},
			}}
		},
	}, nil
}
