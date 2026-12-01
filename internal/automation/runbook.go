// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/gvart/hearth/internal/policy"
)

// The step types of a runbook.
const (
	RunbookStepAction = "action"
	RunbookStepCheck  = "check"
	RunbookStepPrompt = "prompt"
	RunbookStepWait   = "wait"
)

// The kinds of prompt.
const (
	PromptInput   = "input"
	PromptConfirm = "confirm"
)

// The answers a confirm prompt takes.
const (
	ConfirmYes = "yes"
	ConfirmNo  = "no"
)

const (
	// maxRunbookFile bounds a runbook file: a copy of it is replicated with
	// every run.
	maxRunbookFile = 64 << 10
	// maxRunbookSteps bounds a runbook, whose state is rewritten at every step.
	maxRunbookSteps = 100
	// defaultPromptTimeout is how long a prompt waits for its answer unless
	// it says otherwise.
	defaultPromptTimeout = time.Hour
	// maxPromptTimeout is the longest a prompt may wait.
	maxPromptTimeout = 7 * 24 * time.Hour
	// maxRunbookWait is the longest a wait step may last.
	maxRunbookWait = 24 * time.Hour
	// defaultCheckRetry is how often a check that has not passed is repeated.
	defaultCheckRetry = 5 * time.Second
	// maxCheckWithin is the longest a check step may keep trying.
	maxCheckWithin = time.Hour
)

// Runbook is a loaded, valid runbook.
type Runbook struct {
	ID          string
	Description string
	// Vars are the values of the file's vars block, which its steps use as
	// ${{ vars.<name> }}: they are filled in when the file is loaded.
	Vars  map[string]string
	Steps []RunbookStep
	// File is the file it was loaded from.
	File string
	// source is the file's content: a run keeps it, sealed, and goes on with
	// the definition it started from whatever happens to the file.
	source []byte
}

// RunbookStep is one step of a runbook.
type RunbookStep struct {
	ID          string
	Type        string
	Description string
	Line        int
	// Action is what an action step does.
	Action *Step[Action]
	// Rollback undoes an action step.
	Rollback *Step[Action]
	// Check is what a check step checks, from the hub or from the device
	// in its from. Within is how long it keeps trying, Every how often.
	Check *checkTrigger
	// checkType is the type of Check: http, tcp, dns or plugin_check.
	checkType string
	Within    time.Duration
	Every     time.Duration
	// Prompt is what a prompt step asks.
	Prompt *RunbookPrompt
	// Wait is how long a wait step lasts.
	Wait time.Duration
	// needs and rollbackNeeds are the secret prompts the action and its
	// rollback wait for, all those before a step that reads .Input: answers
	// that only this hub's memory holds.
	needs, rollbackNeeds []string
}

// RunbookPrompt is what a prompt step asks an operator.
type RunbookPrompt struct {
	Kind    string
	Message string
	// Secret answers are never stored, logged or shown.
	Secret  bool
	Timeout time.Duration
}

// What says what the step does, for plans and run logs.
func (s *RunbookStep) What() string {
	switch s.Type {
	case RunbookStepAction:
		return s.Action.Impl.Describe()
	case RunbookStepCheck:
		what := "check " + s.Check.what
		if s.Check.from != "" {
			what += " from device " + s.Check.from
		}
		if s.Within > 0 {
			return fmt.Sprintf("%s, for up to %s", what, s.Within)
		}
		return what
	case RunbookStepPrompt:
		return s.Prompt.Message
	default:
		return "wait " + s.Wait.String()
	}
}

// Kind says which kind of its type the step is, for the web UI to name it as
// its editor does: its action's type (restart), its check's type (tcp) or its
// prompt's kind (confirm); "" for a wait.
func (s *RunbookStep) Kind() string {
	switch {
	case s.Action != nil:
		return s.Action.Type
	case s.Check != nil:
		return s.checkType
	case s.Prompt != nil:
		return s.Prompt.Kind
	}
	return ""
}

// inputScope says which prompt answers an action may use in its templates.
// Answers are data: they may fill in the text an action sends, and never what
// it acts on (a device, a cluster, an object) or which command it runs. A
// secret may only go where it is sent on, in a webhook's body or headers: a
// log line would store it, and so would a notification.
func inputScope(a Action) (data, secret bool) {
	switch a.(type) {
	case *webhookAction:
		return true, true
	case *logAction, *notifyAction:
		return true, false
	}
	return false, false
}

// inputFor is what the action a may see of the answers: nil, so that a
// template naming .Input fails, if it may see none.
func inputFor(a Action, plain, secrets map[string]string) map[string]string {
	data, secret := inputScope(a)
	if !data {
		return nil
	}
	out := make(map[string]string, len(plain)+len(secrets))
	for k, v := range plain {
		out[k] = v
	}
	if secret {
		for k, v := range secrets {
			out[k] = v
		}
	}
	return out
}

// LoadRunbookFile reads and validates one runbook file.
func LoadRunbookFile(path string, kinds Kinds) (*Runbook, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("load runbook: %w", err)
	}
	return ParseRunbook(path, b, kinds)
}

// LoadRunbooks loads every *.yaml and *.yml file in dir, not its
// subdirectories. A missing dir has no runbooks. A file that is invalid, or
// reuses another's id, is left out and its problem returned: the others stay
// usable.
func LoadRunbooks(dir string, kinds Kinds) ([]*Runbook, []error) {
	files, err := automationFiles(dir)
	if err != nil {
		return nil, []error{err}
	}
	var (
		out  []*Runbook
		errs []error
		ids  = map[string]string{}
	)
	for _, f := range files {
		rb, err := LoadRunbookFile(f, kinds)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if prev, ok := ids[rb.ID]; ok {
			errs = append(errs, fmt.Errorf("%s: runbook id %q is already used by %s", f, rb.ID, prev))
			continue
		}
		ids[rb.ID] = f
		out = append(out, rb)
	}
	return out, errs
}

// ParseRunbook validates the runbook in b, read from file name.
func ParseRunbook(name string, b []byte, kinds Kinds) (*Runbook, error) {
	fail := func(err error) (*Runbook, error) { return nil, &LoadError{File: name, Errs: []error{err}} }
	if len(b) > maxRunbookFile {
		return fail(fmt.Errorf("a runbook file may be at most %d bytes", maxRunbookFile))
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return fail(err)
	}
	if len(doc.Content) == 0 {
		return fail(errors.New("empty file"))
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fail(lineError(root.Line, "a runbook must be a mapping"))
	}
	rb := &Runbook{File: name, source: b}
	var errs []error
	checkDuplicateKeys(root, &errs)
	idLine := root.Line
	var steps, vars *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		switch k.Value {
		case "id":
			rb.ID, idLine = scalar(v, "id", &errs), v.Line
		case "description":
			rb.Description = scalar(v, "description", &errs)
		case "vars":
			vars = v
		case "steps":
			steps = v
		default:
			errs = append(errs, lineError(k.Line, "unknown field %q", k.Value))
		}
	}
	// The vars are filled in before the steps are built, wherever the file
	// declares them, so that every step gets the value as written.
	rb.Vars = substituteVars(vars, steps, &errs)
	if steps != nil {
		rb.Steps = parseRunbookSteps(steps, kinds, &errs)
	}
	if !idPattern().MatchString(rb.ID) {
		errs = append(errs, lineError(idLine,
			"id %q must be 1 to 64 lowercase letters, digits, - or _, starting with a letter or digit", rb.ID))
	}
	if len(rb.Steps) == 0 {
		errs = append(errs, lineError(root.Line, "a runbook needs at least one step"))
	}
	if len(rb.Steps) > maxRunbookSteps {
		errs = append(errs, lineError(root.Line, "a runbook may have at most %d steps", maxRunbookSteps))
	}
	seen := map[string]int{}
	for _, s := range rb.Steps {
		if !idPattern().MatchString(s.ID) {
			errs = append(errs, lineError(s.Line, "step id %q must be 1 to 64 lowercase letters, digits, - or _", s.ID))
		} else if prev, ok := seen[s.ID]; ok {
			errs = append(errs, lineError(s.Line, "step id %q is already used on line %d", s.ID, prev))
		}
		seen[s.ID] = s.Line
	}
	checkRunbookTemplates(rb, &errs)
	if len(errs) > 0 {
		return nil, &LoadError{File: name, Errs: errs}
	}
	return rb, nil
}

// runbookStepFields are the fields a step type may have, besides id, type and
// description; ok is false for an unknown type.
func runbookStepFields(stepType string) (fields []string, ok bool) {
	switch stepType {
	case RunbookStepAction:
		return []string{"action", "rollback"}, true
	case RunbookStepCheck:
		return []string{"check", "within", "every"}, true
	case RunbookStepPrompt:
		return []string{"prompt", "message", "secret", "timeout"}, true
	case RunbookStepWait:
		return []string{"duration"}, true
	}
	return nil, false
}

func parseRunbookSteps(n *yaml.Node, kinds Kinds, errs *[]error) []RunbookStep {
	if n.Kind != yaml.SequenceNode {
		*errs = append(*errs, lineError(n.Line, "steps must be a list"))
		return nil
	}
	var out []RunbookStep
	for i, item := range n.Content {
		if item.Kind != yaml.MappingNode {
			*errs = append(*errs, lineError(item.Line, "a step must be a mapping"))
			continue
		}
		if checkDuplicateKeys(item, errs) {
			continue
		}
		s := RunbookStep{Line: item.Line}
		fields := map[string]*yaml.Node{}
		for j := 0; j+1 < len(item.Content); j += 2 {
			k, v := item.Content[j], item.Content[j+1]
			switch k.Value {
			case "id":
				s.ID = scalar(v, "id", errs)
			case "type":
				s.Type = scalar(v, "type", errs)
			case "description":
				s.Description = scalar(v, "description", errs)
			default:
				fields[k.Value] = k
			}
		}
		allowed, ok := runbookStepFields(s.Type)
		if !ok {
			*errs = append(*errs, lineError(item.Line, "step type %q must be action, check, prompt or wait", s.Type))
			continue
		}
		for name, k := range fields {
			if !slices.Contains(allowed, name) {
				*errs = append(*errs, lineError(k.Line, "a %s step has no field %q", s.Type, name))
			}
		}
		if s.ID == "" {
			s.ID = fmt.Sprintf("%s-%d", s.Type, i+1)
		}
		value := func(key string) *yaml.Node {
			for j := 0; j+1 < len(item.Content); j += 2 {
				if item.Content[j].Value == key {
					return item.Content[j+1]
				}
			}
			return nil
		}
		parseRunbookStep(&s, value, kinds, errs)
		out = append(out, s)
	}
	return out
}

// parseRunbookStep fills in the fields of s's type.
func parseRunbookStep(s *RunbookStep, value func(string) *yaml.Node, kinds Kinds, errs *[]error) {
	duration := func(key string) time.Duration {
		n := value(key)
		if n == nil {
			return 0
		}
		var d time.Duration
		if err := n.Decode(&d); err != nil {
			*errs = append(*errs, lineError(n.Line, "%s must be a duration, such as 30s", key))
		}
		return d
	}
	switch s.Type {
	case RunbookStepAction:
		s.Action = parseRunbookAction(value("action"), s, "action", kinds, errs)
		if n := value("rollback"); n != nil {
			s.Rollback = parseRunbookAction(n, s, "rollback", kinds, errs)
		}
	case RunbookStepCheck:
		s.Check, s.checkType = parseRunbookCheck(value("check"), s, errs)
		s.Within, s.Every = duration("within"), duration("every")
		if s.Every == 0 {
			s.Every = defaultCheckRetry
		}
		if s.Within < 0 || s.Within > maxCheckWithin {
			*errs = append(*errs, lineError(s.Line, "within must be between 0 and %s", maxCheckWithin))
		}
		if s.Every < minEvery {
			*errs = append(*errs, lineError(s.Line, "every must be at least %s", minEvery))
		}
	case RunbookStepPrompt:
		p := &RunbookPrompt{Kind: PromptInput, Timeout: duration("timeout")}
		if n := value("prompt"); n != nil {
			p.Kind = scalar(n, "prompt", errs)
		}
		if n := value("message"); n != nil {
			p.Message = scalar(n, "message", errs)
		}
		if n := value("secret"); n != nil {
			if err := n.Decode(&p.Secret); err != nil {
				*errs = append(*errs, lineError(n.Line, "secret must be true or false"))
			}
		}
		switch {
		case p.Kind != PromptInput && p.Kind != PromptConfirm:
			*errs = append(*errs, lineError(s.Line, "prompt %q must be input or confirm", p.Kind))
		case p.Kind == PromptConfirm && p.Secret:
			*errs = append(*errs, lineError(s.Line, "a confirm prompt cannot be secret"))
		}
		if p.Message == "" {
			*errs = append(*errs, lineError(s.Line, "a prompt needs a message"))
		}
		if p.Timeout == 0 {
			p.Timeout = defaultPromptTimeout
		}
		if p.Timeout < 0 || p.Timeout > maxPromptTimeout {
			*errs = append(*errs, lineError(s.Line, "timeout must be between 0 and %s", maxPromptTimeout))
		}
		s.Prompt = p
	case RunbookStepWait:
		s.Wait = duration("duration")
		if s.Wait <= 0 || s.Wait > maxRunbookWait {
			*errs = append(*errs, lineError(s.Line, "duration must be more than 0 and at most %s", maxRunbookWait))
		}
	}
}

// parseRunbookAction builds the action in n, the same way an automation's
// action is built.
func parseRunbookAction(n *yaml.Node, s *RunbookStep, field string, kinds Kinds, errs *[]error) *Step[Action] {
	if n == nil {
		*errs = append(*errs, lineError(s.Line, "an action step needs %s", field))
		return nil
	}
	if n.Kind != yaml.MappingNode {
		*errs = append(*errs, lineError(n.Line, "%s must be a mapping with the action's type and fields", field))
		return nil
	}
	list := &yaml.Node{Kind: yaml.SequenceNode, Line: n.Line, Content: []*yaml.Node{n}}
	built := buildSteps(list, "action", kinds.Actions, errs)
	if len(built) != 1 {
		return nil
	}
	a := built[0]
	a.ID = s.ID
	if _, ok := policy.ClassOf(a.Impl.Policy()); !ok {
		*errs = append(*errs, lineError(a.Line, "action type %q has no policy class", a.Type))
		return nil
	}
	return &a
}

// parseRunbookCheck builds the check in n from the http, tcp and dns
// triggers, or a plugin_check check.
func parseRunbookCheck(n *yaml.Node, s *RunbookStep, errs *[]error) (*checkTrigger, string) {
	if n == nil {
		*errs = append(*errs, lineError(s.Line, "a check step needs check"))
		return nil, ""
	}
	if n.Kind != yaml.MappingNode {
		*errs = append(*errs, lineError(n.Line, "check must be a mapping with the check's type and fields"))
		return nil, ""
	}
	deps := TriggerDeps{}
	builders := map[string]Builder[Trigger]{
		"http":         func(p Params) (Trigger, error) { return buildHTTPCheck(p, deps) },
		"tcp":          func(p Params) (Trigger, error) { return buildTCPCheck(p, deps) },
		"dns":          func(p Params) (Trigger, error) { return buildDNSCheck(p, deps) },
		"plugin_check": buildPluginCheck,
		// The built-in Kubernetes integration's check: gone, as the
		// kubernetes plugin's node_check replaces it (pre-1.0: no shim).
		"kube_node": func(Params) (Trigger, error) {
			return nil, errors.New("kube_node is gone: use a plugin_check with plugin: kubernetes, instance: the cluster, " +
				"command: node_check and args: {node: <the node>} (see docs/kubernetes.md)")
		},
	}
	list := &yaml.Node{Kind: yaml.SequenceNode, Line: n.Line, Content: []*yaml.Node{n}}
	built := buildSteps(list, "check", builders, errs)
	if len(built) != 1 {
		return nil, ""
	}
	c, ok := built[0].Impl.(*checkTrigger)
	if !ok {
		return nil, ""
	}
	return c, built[0].Type
}

// checkRunbookTemplates renders every template of a runbook's actions with the
// answers of the prompts before it, each action seeing only what inputScope
// allows, so that a template using an answer it may not have fails the load
// at its line. An action whose templates read .Input in any form needs every
// secret answer given before it: it does not run until the hub holds them.
func checkRunbookTemplates(rb *Runbook, errs *[]error) {
	plain, secrets := map[string]string{}, map[string]string{}
	check := func(a *Step[Action]) []string {
		if a == nil {
			return nil
		}
		tx, ok := a.Impl.(texted)
		if !ok {
			return nil
		}
		ev := runbookEvent(rb.ID, time.Time{}, inputFor(a.Impl, plain, secrets))
		failed := false
		for _, x := range tx.texts() {
			_, err := x.Render(context.Background(), ev)
			// Over the render limits costs that run, not the runbook's load.
			if err != nil && !errors.Is(err, errRenderLimit) {
				failed = true
				*errs = append(*errs, lineError(x.line, "step %s: %s", a.ID, runbookTemplateErr(a.Impl, err)))
			}
		}
		if failed {
			return nil
		}
		_, secret := inputScope(a.Impl)
		reads := false
		for _, x := range tx.texts() {
			use := x.inputUse()
			reads = reads || use.reads
			for _, id := range use.ids {
				_, isPlain := plain[id]
				_, isSecret := secrets[id]
				switch {
				case !isPlain && !isSecret:
					*errs = append(*errs, lineError(x.line, "step %s: answer %s must come from an earlier prompt", a.ID, id))
				case isSecret && !secret:
					*errs = append(*errs, lineError(x.line,
						"step %s: secret answer %s can only be used in a webhook's body or headers", a.ID, id))
				}
			}
		}
		if !reads {
			return nil
		}
		return slices.Sorted(maps.Keys(secrets))
	}
	for i := range rb.Steps {
		s := &rb.Steps[i]
		switch s.Type {
		case RunbookStepAction:
			s.needs, s.rollbackNeeds = check(s.Action), check(s.Rollback)
		case RunbookStepPrompt:
			if s.Prompt.Secret {
				secrets[s.ID] = "sample"
			} else {
				plain[s.ID] = ConfirmYes
			}
		}
	}
}

// runbookTemplateErr says why an action's template cannot use .Input.
func runbookTemplateErr(a Action, err error) string {
	if !strings.Contains(err.Error(), ".Input") {
		return err.Error()
	}
	switch data, secret := inputScope(a); {
	case !data:
		return fmt.Sprintf("%v (prompt answers are data: this action's fields cannot use them)", err)
	case !secret:
		return fmt.Sprintf("%v (a prompt answer must come from an earlier prompt; a secret one can only be used in a webhook's body or headers)", err)
	}
	return fmt.Sprintf("%v (a prompt answer must come from an earlier prompt)", err)
}

// runbookEvent is what a step's templates see: .Input, and .Trigger as a manual
// start at the time the run started.
func runbookEvent(runbookID string, at time.Time, input map[string]string) Event {
	return Event{TriggerID: runbookID, TriggerType: "runbook", At: at, Data: map[string]any{}, Input: input}
}

// varRef is a reference to a var in a runbook's steps.
var varRef = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\$\{\{\s*vars\.([A-Za-z0-9_-]*)\s*\}\}`) })

// varName is the name of a var.
var varName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`) })

// substituteVars reads the vars block n and fills in every ${{ vars.<name> }}
// in the scalar values of steps, in place. A var's value is a literal: it
// comes from the file only and holds no template, so nothing an operator
// answers at run time can reach a field through a var. A reference to a var
// that is not declared, a var no step uses, and any other ${{ }} are errors.
func substituteVars(n, steps *yaml.Node, errs *[]error) map[string]string {
	vars := map[string]string{}
	lines := map[string]int{}
	switch {
	case n == nil:
	case n.Kind != yaml.MappingNode:
		*errs = append(*errs, lineError(n.Line, "vars must be a mapping of names to values"))
	case !checkDuplicateKeys(n, errs):
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			switch {
			case !varName().MatchString(k.Value):
				*errs = append(*errs, lineError(k.Line,
					"var name %q must be 1 to 64 lowercase letters, digits, - or _, starting with a letter or digit", k.Value))
			case v.Kind != yaml.ScalarNode:
				*errs = append(*errs, lineError(v.Line, "var %s must be a single value, not a list or a mapping", k.Value))
			case strings.Contains(v.Value, "{{"):
				*errs = append(*errs, lineError(v.Line,
					"var %s is a literal value: it cannot hold a template or another var", k.Value))
			default:
				vars[k.Value], lines[k.Value] = v.Value, k.Line
			}
		}
	}
	used := map[string]bool{}
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		switch n.Kind {
		case yaml.MappingNode:
			// Keys are field names: only values take vars.
			for i := 1; i < len(n.Content); i += 2 {
				walk(n.Content[i])
			}
		case yaml.SequenceNode:
			for _, c := range n.Content {
				walk(c)
			}
		case yaml.ScalarNode:
			if !strings.Contains(n.Value, "${{") {
				return
			}
			if strings.Count(n.Value, "${{") != len(varRef().FindAllString(n.Value, -1)) {
				*errs = append(*errs, lineError(n.Line, "only ${{ vars.<name> }} can be filled in"))
				return
			}
			n.Value = varRef().ReplaceAllStringFunc(n.Value, func(ref string) string {
				name := varRef().FindStringSubmatch(ref)[1]
				v, ok := vars[name]
				if !ok {
					*errs = append(*errs, lineError(n.Line, "var %q is not declared in vars", name))
					return ref
				}
				used[name] = true
				return v
			})
			if n.Style == 0 {
				// A plain value is read again for what it now says, such as
				// a number or a duration.
				n.Tag = ""
			}
		}
	}
	if steps != nil {
		walk(steps)
	}
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		if !used[name] {
			*errs = append(*errs, lineError(lines[name], "var %s is not used by any step", name))
		}
	}
	return vars
}
