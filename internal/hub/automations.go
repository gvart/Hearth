// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gvart/hearth/internal/automation"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

const (
	// maxAutomationBytes bounds an automation file from the web UI.
	maxAutomationBytes = 64 << 10
	// maxAutomationBody bounds its request: JSON may escape every byte.
	maxAutomationBody = 6*maxAutomationBytes + 4<<10
	// maxAutomationSteps bounds a file from the web UI.
	maxAutomationSteps = automation.MaxSaveSteps
	// dryRunBurst and dryRunEvery set the per-client rate of dry runs.
	dryRunBurst = 20
	dryRunEvery = 3 * time.Second
)

// automationRoutes registers the automation editor's API, behind the admin
// session. Without an automations directory there are no routes.
func (a *api) automationRoutes(mux *http.ServeMux) {
	if !a.automations.Enabled() {
		return
	}
	mux.Handle("GET /api/v1/automations", a.auth(a.listAutomations))
	mux.Handle("POST /api/v1/automations", a.auth(a.createAutomation))
	mux.Handle("POST /api/v1/automations/dry-run", a.auth(a.dryRunAutomation))
	mux.Handle("GET /api/v1/automations/{id}", a.auth(a.getAutomation))
	mux.Handle("PUT /api/v1/automations/{id}", a.auth(a.updateAutomation))
	mux.Handle("GET /api/v1/automations/{id}/runs", a.auth(a.listAutomationRuns))
	if a.runNow != nil {
		mux.Handle("POST /api/v1/automations/{id}/run", a.auth(a.runAutomation))
	}
	mux.Handle("GET /api/v1/automation-runs", a.auth(a.listAllAutomationRuns))
}

// AutomationRunJSON is one finished run of an automation, as `hearth
// automation runs` lists it, with each step's status. A step's data is left
// out; an exec step's output, redacted and capped, is kept.
type AutomationRunJSON struct {
	ID string `json:"id"`
	// AutomationID names the automation in the list of every automation's runs.
	AutomationID string                  `json:"automation_id,omitempty"`
	TriggerID    string                  `json:"trigger_id"`
	StartedAt    time.Time               `json:"started_at"`
	FinishedAt   time.Time               `json:"finished_at"`
	Status       string                  `json:"status"`
	Error        string                  `json:"error,omitempty"`
	Steps        []automation.StepResult `json:"steps"`
}

const (
	// automationRunsListed and maxAutomationRunsListed bound a page of runs.
	automationRunsListed    = 20
	maxAutomationRunsListed = 100
)

// listAutomationRuns serves an automation's newest runs, newest first.
func (a *api) listAutomationRuns(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !automation.ValidID(id) {
		writeError(w, http.StatusBadRequest, "bad_id", "not an automation id")
		return
	}
	limit := automationRunsListed
	if q := r.URL.Query().Get("limit"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n <= 0 || n > maxAutomationRunsListed {
			writeError(w, http.StatusBadRequest, "bad_request", "limit must be between 1 and 100")
			return
		}
		limit = n
	}
	runs, err := a.store.AutomationRuns().List(r.Context(), id, limit)
	if errors.Is(err, store.ErrSchemaTooOld) {
		writeError(w, http.StatusConflict, "schema_too_old", "the hub cluster's database predates run history: upgrade every hub of the cluster first")
		return
	}
	if err != nil {
		a.writeActionError(w, r, "list the automation's runs", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Runs []AutomationRunJSON `json:"runs"`
	}{Runs: a.runsJSON(r.Context(), runs, false)})
}

// listAllAutomationRuns serves the newest runs of every automation, newest
// first, each naming its automation: the Home page lists the failed ones. It
// is the policy action automation.runs.read, one audited read.
func (a *api) listAllAutomationRuns(w http.ResponseWriter, r *http.Request) {
	limit := automationRunsListed
	if q := r.URL.Query().Get("limit"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n <= 0 || n > maxAutomationRunsListed {
			writeError(w, http.StatusBadRequest, "bad_request", "limit must be between 1 and 100")
			return
		}
		limit = n
	}
	var runs []store.AutomationRun
	err := a.policy.Do(r.Context(), policy.Request{
		ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: policy.AutomationRunsRead, Target: "automations",
	}, func(ctx context.Context) error {
		var err error
		runs, err = a.store.AutomationRuns().List(ctx, "", limit)
		return err
	})
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, struct {
			Runs []AutomationRunJSON `json:"runs"`
		}{Runs: a.runsJSON(r.Context(), runs, true)})
	case errors.Is(err, policy.ErrDenied):
		writeDenied(w, err, "denied by policy")
	case errors.Is(err, store.ErrSchemaTooOld):
		writeError(w, http.StatusConflict, "schema_too_old", "the hub cluster's database predates run history: upgrade every hub of the cluster first")
	default:
		a.writeActionError(w, r, "list the automation runs", err)
	}
}

// runsJSON is runs as the API shows them: each step's status without its data.
func (a *api) runsJSON(ctx context.Context, runs []store.AutomationRun, named bool) []AutomationRunJSON {
	out := make([]AutomationRunJSON, 0, len(runs))
	for _, run := range runs {
		steps := []automation.StepResult{}
		if len(run.Steps) > 0 {
			if err := json.Unmarshal(run.Steps, &steps); err != nil {
				a.log.WarnContext(ctx, "automation run with unreadable steps", "run", run.ID, "err", err)
			}
		}
		for i := range steps {
			steps[i].Data = nil
		}
		j := AutomationRunJSON{
			ID: run.ID, TriggerID: run.TriggerID, StartedAt: run.StartedAt.UTC(), FinishedAt: run.FinishedAt.UTC(),
			Status: run.Status, Error: run.Error, Steps: steps,
		}
		if named {
			j.AutomationID = run.AutomationID
		}
		out = append(out, j)
	}
	return out
}

// AutomationJSON is one automation file in the list.
type AutomationJSON struct {
	// ID is "" for a file that declares none, which cannot be opened here.
	ID          string `json:"id"`
	File        string `json:"file"`
	Description string `json:"description"`
	Mode        string `json:"mode"`
	Triggers    int    `json:"triggers"`
	Actions     int    `json:"actions"`
	// Manual says it has a manual trigger: it can be run by hand.
	Manual bool `json:"manual"`
	// Revision is the file's revision (its SHA-256), which a run by hand
	// names so that it runs what the list showed.
	Revision string `json:"revision,omitempty"`
	// Problems say why the hub cannot load the file.
	Problems []automation.Problem `json:"problems"`
}

func (a *api) listAutomations(w http.ResponseWriter, r *http.Request) {
	files, err := a.automations.List(r.Context())
	if err != nil {
		a.log.ErrorContext(r.Context(), "list automations", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "cannot read the automations directory")
		return
	}
	out := make([]AutomationJSON, 0, len(files))
	for _, f := range files {
		item := AutomationJSON{ID: f.ID, File: filepath.Base(f.Path), Problems: []automation.Problem{}}
		if f.Linked {
			// Nothing of what it points to is shown.
			item.ID = ""
			item.Problems = []automation.Problem{{Message: "This file is a link: edit it where it lives."}}
		} else if f.Err != nil {
			item.Problems = automation.Problems(f.Err)
		} else {
			item.Description, item.Mode = f.Automation.Description, string(f.Automation.Mode)
			item.Triggers, item.Actions = len(f.Automation.Triggers), len(f.Automation.Actions)
			_, item.Manual = automation.ManualTrigger(f.Automation)
			item.Revision = automation.Revision(f.Content)
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, struct {
		Automations []AutomationJSON `json:"automations"`
	}{Automations: out})
}

// AutomationSourceJSON is an automation file as written. Its YAML may hold
// secrets, such as a webhook's URL: it goes to the signed-in admin only, and
// never into a log or the audit log.
type AutomationSourceJSON struct {
	ID       string `json:"id"`
	File     string `json:"file"`
	YAML     string `json:"yaml"`
	Revision string `json:"revision"`
	// Manual says the file, as saved, has a manual trigger: it can be run
	// by hand.
	Manual   bool                 `json:"manual"`
	Problems []automation.Problem `json:"problems"`
}

func (a *api) getAutomation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !automation.ValidID(id) {
		writeError(w, http.StatusBadRequest, "bad_id", "not an automation id")
		return
	}
	f, err := a.automations.Get(r.Context(), id)
	if err != nil {
		a.writeAutomationError(w, r, "get automation", err)
		return
	}
	out := AutomationSourceJSON{
		ID: f.ID, File: filepath.Base(f.Path), YAML: string(f.Content), Revision: automation.Revision(f.Content),
		Problems: []automation.Problem{},
	}
	if f.Err != nil {
		out.Problems = automation.Problems(f.Err)
	} else if f.Automation != nil {
		_, out.Manual = automation.ManualTrigger(f.Automation)
	}
	writeJSON(w, http.StatusOK, out)
}

// AutomationRunStartedJSON answers a run by hand: the run is under way, and
// shows in the automation's runs once it has finished.
type AutomationRunStartedJSON struct {
	// ID is the run's id in run history.
	ID           string `json:"id"`
	AutomationID string `json:"automation_id"`
	// TriggerID is the manual trigger that fired.
	TriggerID string `json:"trigger_id"`
	// Warning is what the person running it should know about a run that
	// started.
	Warning string `json:"warning,omitempty"`
}

// maxRunBody bounds the body of a run by hand: {"revision": "<sha256>"}.
const maxRunBody = 4 << 10

// runAutomation runs an automation by hand, as `hearth automation run`
// does: the policy action automation.run, decided and audited, fires its
// manual trigger on this hub, which must own the automation. The run is the
// one that trigger starts: its conditions are checked and each action is
// decided by policy as the automation, as when any trigger fires. The body
// may name the revision the person saw ({"revision": "..."}); the web UI
// always does, and another revision runs nothing. It answers once the run
// is under way; a request policy holds for approval starts nothing until
// approved.
func (a *api) runAutomation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	if !automation.ValidID(id) {
		writeError(w, http.StatusBadRequest, "bad_id", "not an automation id")
		return
	}
	seen, ok := readRunBody(w, r)
	if !ok {
		return
	}
	// Refused now, a run that cannot start is not held for approval first.
	f, err := a.automations.Get(ctx, id)
	if err != nil {
		a.writeAutomationError(w, r, "run automation", err)
		return
	}
	revision := automation.Revision(f.Content)
	if seen != "" && seen != revision {
		writeError(w, http.StatusConflict, "revision_conflict", "the automation changed since you opened it: reload it and run it again")
		return
	}
	if f.Err != nil || f.Automation == nil {
		writeError(w, http.StatusConflict, "invalid", "the hub cannot load this automation: fix its problems first")
		return
	}
	trigger, ok := automation.ManualTrigger(f.Automation)
	if !ok {
		writeError(w, http.StatusConflict, "no_manual_trigger", automationRunRefusal(automation.ErrNoManualTrigger))
		return
	}
	// A run uses the file as saved: a save just made is loaded within seconds.
	loaded, owned := a.runnerLoaded(ctx, id, revision)
	switch {
	case !loaded:
		writeError(w, http.StatusConflict, "not_running", automationRunRefusal(automation.ErrNotRunning))
		return
	case !owned:
		writeError(w, http.StatusConflict, "not_running", a.notOwnerMessage(id))
		return
	}
	runID := automation.NewRunID()
	req := policy.Request{
		ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: policy.AutomationRun, Target: id,
		Detail:         map[string]any{"run": runID, "trigger": trigger, "sha256": revision},
		ApprovalDetail: map[string]any{policy.DetailPlan: automationPlan(f.Automation)},
	}
	started := false
	err = a.policy.Do(ctx, req, func(context.Context) error {
		// The file may have changed, or the automation moved to another
		// master, while the request was held: it runs only the revision the
		// plan above describes, where it is owned.
		fired, err := a.runNow.RunNow(id, runID, revision)
		if err == nil {
			started, trigger = true, fired
		}
		return err
	})
	out := AutomationRunStartedJSON{ID: runID, AutomationID: id, TriggerID: trigger}
	if started && errors.Is(err, policy.ErrOutcomeNotRecorded) {
		// The run is under way and the audit log shows it as started.
		a.log.WarnContext(ctx, "automation run started, but its audit outcome was not recorded", "automation", id, "err", err)
		out.Warning = "The audit log did not record how this request ended."
		err = nil
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusAccepted, out)
	case errors.Is(err, automation.ErrNotOwner):
		writeError(w, http.StatusConflict, "not_running", a.notOwnerMessage(id))
	case errors.Is(err, automation.ErrNotRunning):
		writeError(w, http.StatusConflict, "not_running", automationRunRefusal(err))
	case errors.Is(err, automation.ErrBusy):
		writeError(w, http.StatusConflict, "busy", automationRunRefusal(err))
	case errors.Is(err, automation.ErrNoManualTrigger):
		writeError(w, http.StatusConflict, "no_manual_trigger", automationRunRefusal(err))
	case errors.Is(err, automation.ErrRevision):
		writeError(w, http.StatusConflict, "revision_conflict", automationRunRefusal(err))
	default:
		a.writeActionError(w, r, "run the automation", err)
	}
}

// readRunBody reads the revision a run by hand names, "" for none (an empty
// body), or answers the request and returns false.
func readRunBody(w http.ResponseWriter, r *http.Request) (string, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRunBody))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", `body must be {"revision": "..."}`)
		return "", false
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return "", true
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "bad_request", "content type must be application/json")
		return "", false
	}
	var body struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(b, &body); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", `body must be {"revision": "..."}`)
		return "", false
	}
	return body.Revision, true
}

// notOwnerMessage says which master runs automation id by hand. It names the
// master only: the address the cluster records for it is where its agents
// connect, not where a browser opens its web UI.
func (a *api) notOwnerMessage(id string) string {
	if a.masters == nil {
		return "Another hub of this cluster runs this automation: open that hub's web UI and run it there."
	}
	return "Hub " + a.masters.OwnerOf(id) + " runs this automation: open that hub's web UI and run it there."
}

// runLoadWait bounds how long a run by hand waits for this hub to load the
// automation as saved: it checks for changes every automation.DefaultReloadEvery.
const runLoadWait = 3 * automation.DefaultReloadEvery

// runnerLoaded waits, up to runLoadWait, until this hub runs revision of
// automation id, and reports whether it does and whether it owns it.
func (a *api) runnerLoaded(ctx context.Context, id, revision string) (loaded, owned bool) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(runLoadWait)
	for {
		if rev, owned, ok := a.runNow.Loaded(id); ok && rev == revision {
			return true, owned
		}
		select {
		case <-ctx.Done():
			return false, false
		case <-deadline:
			return false, false
		case <-tick.C:
		}
	}
}

// AutomationRunner runs automations by hand: *automation.Runtime.
type AutomationRunner interface {
	// Loaded returns the revision of automation id this hub runs, if any,
	// and whether this hub owns it.
	Loaded(id string) (revision string, owned, ok bool)
	// RunNow fires its manual trigger, if this hub owns and runs revision
	// of it.
	RunNow(id, runID, revision string) (trigger string, err error)
}

// automationRunRefusal says why a run by hand did not start.
func automationRunRefusal(err error) string {
	switch {
	case errors.Is(err, automation.ErrNotRunning):
		return "this hub is not running the automation as saved yet: try again in a few seconds"
	case errors.Is(err, automation.ErrBusy):
		return "it is running already, and its mode starts no other run meanwhile: try again once it finishes"
	case errors.Is(err, automation.ErrNoManualTrigger):
		return `it has no "Run by hand" (manual) trigger: add one to run it now`
	case errors.Is(err, automation.ErrRevision):
		return "the automation changed while the run waited for approval: nothing ran, run it again"
	}
	return err.Error()
}

// automationBody is the body of a save or a dry run.
type automationBody struct {
	YAML string `json:"yaml"`
	// Revision is the revision of the file the edit started from.
	Revision string `json:"revision"`
	// ID, in a dry run, is the automation being edited; "" for a new one.
	ID string `json:"id"`
}

// readAutomationBody decodes the request, or answers it and returns false.
func readAutomationBody(w http.ResponseWriter, r *http.Request) (automationBody, bool) {
	var body automationBody
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "bad_request", "content type must be application/json")
		return body, false
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAutomationBody)).Decode(&body)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig) || len(body.YAML) > maxAutomationBytes:
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "an automation file may be at most 64 KiB")
		return body, false
	case err != nil:
		writeError(w, http.StatusBadRequest, "bad_request", `body must be {"yaml": "...", "revision": "..."}`)
		return body, false
	}
	return body, true
}

func (a *api) createAutomation(w http.ResponseWriter, r *http.Request) {
	body, ok := readAutomationBody(w, r)
	if ok {
		a.saveAutomation(w, r, body, "")
	}
}

func (a *api) updateAutomation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !automation.ValidID(id) {
		writeError(w, http.StatusBadRequest, "bad_id", "not an automation id")
		return
	}
	body, ok := readAutomationBody(w, r)
	if ok {
		a.saveAutomation(w, r, body, id)
	}
}

// saveAutomation validates the file as the hub would load it and writes it
// through policy. id is the automation it replaces; "" creates a new one.
func (a *api) saveAutomation(w http.ResponseWriter, r *http.Request, body automationBody, id string) {
	ctx := r.Context()
	// Before the file is read: parsing it runs its templates.
	req := a.saveRequest(r, id)
	if decision, _ := a.policy.Check(req); decision == policy.Deny {
		a.writeAutomationError(w, r, "save automation", a.policy.Do(ctx, req, func(context.Context) error { return nil }))
		return
	}
	content := []byte(body.YAML)
	parsed, err := a.parseAutomation(id, content)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, automationInvalidJSON{
			Error: "the automation is not valid", Code: "invalid", Problems: automation.Problems(err),
		})
		return
	}
	create := id == ""
	if !create && parsed.ID != id {
		writeError(w, http.StatusBadRequest, "id_mismatch", "the file's id must stay "+id+": renaming is not supported")
		return
	}
	// Refused now, a stale save is not held for approval first.
	path, err := a.automations.Target(ctx, parsed, create, body.Revision)
	if err != nil {
		a.writeAutomationError(w, r, "save automation", err)
		return
	}
	revision := automation.Revision(content)
	req.Target, req.Detail = parsed.ID, automationAuditDetail(parsed, path, revision, create)
	req.ApprovalDetail = map[string]any{policy.DetailPlan: automationPlan(parsed)}
	written := false
	err = a.savePolicy(parsed).Do(ctx, req, func(ctx context.Context) error {
		a.automationsMu.Lock()
		defer a.automationsMu.Unlock()
		// Approval can take minutes: judge the directory as it is now.
		path, err := a.automations.Target(ctx, parsed, create, body.Revision)
		if err != nil {
			return err
		}
		err = a.automations.Write(ctx, path, content)
		written = err == nil
		return err
	})
	warning := ""
	if written && errors.Is(err, policy.ErrOutcomeNotRecorded) {
		// The file is on disk and the audit log shows the save as started.
		a.log.WarnContext(ctx, "automation saved, but its audit outcome was not recorded", "automation", parsed.ID, "err", err)
		warning = "The audit log did not record how this save ended."
		err = nil
	}
	if err != nil {
		a.writeAutomationError(w, r, "save automation", err)
		return
	}
	status := http.StatusOK
	if create {
		status = http.StatusCreated
	}
	writeJSON(w, status, AutomationSavedJSON{
		ID: parsed.ID, File: filepath.Base(path), Revision: revision,
		Hub: r.Host, Cluster: len(a.leadership.AgentURLs()) > 0, Leader: a.leadership.IsLeader(),
		Stored: a.automations.Docs != nil, Warning: warning,
	})
}

// AutomationSavedJSON answers a save. Stored, the automation is a document
// of the store, which every hub of a cluster holds; otherwise the file is
// written on this hub only. Only the cluster's leader runs automations.
type AutomationSavedJSON struct {
	ID       string `json:"id"`
	File     string `json:"file"`
	Revision string `json:"revision"`
	// Hub is the address of the hub that holds the file now.
	Hub string `json:"hub"`
	// Cluster says this hub is one of several.
	Cluster bool `json:"cluster"`
	// Leader says this hub runs automations now.
	Leader bool `json:"leader"`
	// Stored says the automation is in the store, on every hub.
	Stored bool `json:"stored"`
	// Warning is what the person saving should know about a save that worked.
	Warning string `json:"warning,omitempty"`
}

// saveRequest is the policy request to save the automation id.
func (a *api) saveRequest(r *http.Request, id string) policy.Request {
	return policy.Request{
		ActorKind: policy.ActorWeb,
		ActorID:   remoteHost(r),
		Action:    policy.AutomationApply,
		Target:    id,
	}
}

// savePolicy is the engine that decides on saving p (see automation.SaveEngine).
func (a *api) savePolicy(p *automation.Automation) *policy.Engine {
	return automation.SaveEngine(a.policy, policy.ActorWeb, p)
}

// parseAutomation validates a file from the web UI.
func (a *api) parseAutomation(id string, content []byte) (*automation.Automation, error) {
	name := automationFileName(id)
	return automation.ParseForSave(name, content, a.automations.Kinds)
}

// automationFileName names a file being validated in its problems.
func automationFileName(id string) string {
	if id == "" {
		return "automation.yaml"
	}
	return id + ".yaml"
}

// automationAuditDetail says what is being saved, for the audit log and the
// approval: steps by id and type, never their commands, messages or queries,
// which may hold secrets.
func automationAuditDetail(p *automation.Automation, path, revision string, create bool) map[string]any {
	steps := make([]map[string]string, 0, len(p.Actions))
	for _, s := range p.Actions {
		steps = append(steps, map[string]string{"id": s.ID, "type": s.Type, "policy": string(s.Impl.Policy())})
	}
	return map[string]any{
		"file": filepath.Base(path), "sha256": revision, "create": create, "actions": steps,
	}
}

// automationPlan describes p for someone deciding whether to save it: each
// command and its device, and of a webhook only the site. It goes in the
// approval alone (see policy.DetailPlan).
func automationPlan(p *automation.Automation) string {
	var b strings.Builder
	if err := automation.Plan(&b, p); err != nil {
		return "" // a strings.Builder does not fail
	}
	return strings.TrimSuffix(b.String(), "\nDry run: nothing was executed.\n")
}

// automationInvalidJSON answers a save of an invalid file.
type automationInvalidJSON struct {
	Error    string               `json:"error"`
	Code     string               `json:"code"`
	Problems []automation.Problem `json:"problems"`
}

// AutomationDecisionJSON is what policy would decide on saving the file.
type AutomationDecisionJSON struct {
	Action   string `json:"action"`
	Class    string `json:"class"`
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

// AutomationDryRunJSON is the result of a dry run: nothing was written or run.
type AutomationDryRunJSON struct {
	Valid    bool                 `json:"valid"`
	Problems []automation.Problem `json:"problems"`
	// Blocked says why a valid file could not be saved now.
	Blocked string `json:"blocked,omitempty"`
	// Plan describes what the automation would do.
	Plan string `json:"plan,omitempty"`
	// Save is policy's decision on saving the file.
	Save *AutomationDecisionJSON `json:"save,omitempty"`
	// Actions are policy's decisions on each action when the automation runs.
	Actions []automation.ActionDecision `json:"actions"`
}

// dryRunAutomation validates the file and asks policy about saving it and
// about each of its actions, auditing those decisions as dry runs. It writes
// no file, starts no trigger and runs no action.
func (a *api) dryRunAutomation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if ok, wait := a.dryRuns.allow(remoteHost(r)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many dry runs: wait a moment and try again")
		return
	}
	body, ok := readAutomationBody(w, r)
	if !ok {
		return
	}
	out := AutomationDryRunJSON{Problems: []automation.Problem{}, Actions: []automation.ActionDecision{}}
	// Before the file is read: parsing it runs its templates.
	denied := a.saveRequest(r, body.ID)
	denied.DryRun = true
	if decision, reason := a.policy.Check(denied); decision == policy.Deny {
		if err := a.policy.Do(ctx, denied, func(context.Context) error { return nil }); err != nil && !errors.Is(err, policy.ErrDenied) {
			a.writeAutomationError(w, r, "dry run automation", err)
			return
		}
		class, _ := policy.ClassOf(denied.Action)
		out.Blocked = "Policy does not allow saving automations here, so the file was not checked."
		out.Save = &AutomationDecisionJSON{Action: string(denied.Action), Class: string(class), Decision: decision, Reason: reason}
		writeJSON(w, http.StatusOK, out)
		return
	}
	parsed, err := a.parseAutomation(body.ID, []byte(body.YAML))
	if err != nil {
		out.Problems = automation.Problems(err)
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Valid = true
	var plan bytes.Buffer
	if err := automation.Plan(&plan, parsed); err != nil {
		a.log.ErrorContext(ctx, "plan automation", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "cannot describe the automation")
		return
	}
	out.Plan = plan.String()

	create := body.ID == ""
	path := parsed.ID + ".yaml"
	if !create && parsed.ID != body.ID {
		out.Blocked = "the file's id must stay " + body.ID + ": renaming is not supported"
	} else if p, err := a.automations.Target(ctx, parsed, create, body.Revision); err != nil {
		_, _, out.Blocked = automationRefusal(err)
		a.log.WarnContext(ctx, "dry run automation: the save would be refused", "automation", parsed.ID, "err", err)
	} else {
		path = p
	}

	req := a.saveRequest(r, parsed.ID)
	req.Detail = automationAuditDetail(parsed, path, automation.Revision([]byte(body.YAML)), create)
	req.DryRun = true
	class, _ := policy.ClassOf(req.Action)
	save := &AutomationDecisionJSON{Action: string(req.Action), Class: string(class)}
	engine := a.savePolicy(parsed)
	if err := engine.Do(ctx, req, func(context.Context) error { return nil }); err != nil && !errors.Is(err, policy.ErrDenied) {
		a.writeAutomationError(w, r, "dry run automation", err)
		return
	}
	save.Decision, save.Reason = engine.Check(req)
	out.Save = save

	out.Actions, err = automation.DryRun(ctx, parsed, a.policy, policy.ActorWeb+"/"+remoteHost(r))
	if err != nil {
		a.writeAutomationError(w, r, "dry run automation", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// writeAutomationError answers a failed read or save of an automation file.
func (a *api) writeAutomationError(w http.ResponseWriter, r *http.Request, op string, err error) {
	status, code, message := automationRefusal(err)
	switch {
	case reauthRefused(err):
		writeReauthRequired(w, err)
	case status != http.StatusInternalServerError:
		if errors.Is(err, automation.ErrDirInvalid) {
			a.log.WarnContext(r.Context(), op, "err", err)
		}
		writeError(w, status, code, message)
	case r.Context().Err() != nil:
		// The client went away.
	case errors.Is(err, store.ErrUnavailable):
		writeUnavailable(w)
	default:
		a.log.ErrorContext(r.Context(), op, "err", err)
		writeError(w, status, code, message)
	}
}

// automationRefusal says how to answer err. The message is fixed text: an
// error from the file system names paths on the hub.
func automationRefusal(err error) (status int, code, message string) {
	switch {
	case errors.Is(err, policy.ErrDenied):
		return http.StatusForbidden, "forbidden", "denied by policy"
	case errors.Is(err, automation.ErrNotFound):
		return http.StatusNotFound, "not_found", "no such automation"
	case errors.Is(err, automation.ErrExists):
		return http.StatusConflict, "exists", "an automation with this id already exists"
	case errors.Is(err, automation.ErrRevision):
		return http.StatusConflict, "revision_conflict",
			"the file changed since you opened it: reload it and apply your edit again"
	case errors.Is(err, automation.ErrDirInvalid):
		return http.StatusConflict, "directory_invalid", "another automation file is invalid: fix it first"
	case errors.Is(err, automation.ErrNotRegular):
		return http.StatusConflict, "not_regular", "this file is a link: edit it where it lives"
	}
	return http.StatusInternalServerError, "internal", "cannot save the automation"
}
