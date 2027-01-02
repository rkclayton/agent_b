package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/session"
)

type approvalWait struct {
	explanation      *cardExplanation
	policy           bool
	decision         chan approvalSignal
	scopeKind        approvalScopeKind
	sessionID        string
	runID            string
	callID           string
	decided          bool
	explicitIdentity bool
	grant            StandingGrant
	folder           bool
	name             string
	what             string
	photo            *photoWait
	network          *networkWait
	// allowed is the decision words this card's own choices send (item 34w);
	// nil means the card kind checks its words itself.
	allowed map[string]bool
}

// cardChoices are the decision words a policy or Run-as-you card offers, the
// same set web/js/approval.js approvalChoices draws for it.
func cardChoices(args map[string]any, grant StandingGrant) map[string]bool {
	if args["contained_run_as_user"] == true {
		return map[string]bool{"once": true, "session": true, "deny": true}
	}
	if args["instruction_edit"] == true {
		return map[string]bool{"once": true, "deny": true}
	}
	folders := 0
	if list, ok := args["outside_folders"].([]string); ok {
		folders = len(list)
	} else if list, ok := args["outside_folders"].([]any); ok {
		folders = len(list)
	}
	// the outside-folder card draws Always / Once / No only when it names a folder
	// (approvalChoices); otherwise it draws the general choices.
	if outside, _ := args["outside_folder_card"].(bool); outside && folders > 0 {
		return map[string]bool{"folder": true, "session": true, "once": true, "deny": true}
	}
	// "approve" is "Always allow this exact scope" where the card offers a scope,
	// and a plain yes for this call where it does not (the paired phone sends it
	// as its yes); it grants nothing more there.
	allowed := map[string]bool{"session": true, "once": true, "deny": true, "approve": true}
	if folders > 0 {
		allowed["folder"] = true
	}
	return allowed
}

type StandingGrant struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Subject  string `json:"subject"`
	PathType string `json:"path_type,omitempty"`
	Since    string `json:"since,omitempty"`
	// Tool and Card (item 34w): an "Always allow" is kept for the tool and the
	// kind of card it was given on. A grant saved before them has neither and
	// keeps matching as it always did.
	Tool string `json:"tool,omitempty"`
	Card string `json:"card,omitempty"`
}

// legacyID is the id a grant had before it named its tool and card.
func (g StandingGrant) legacyID() string {
	if g.Kind == "" || g.Subject == "" {
		return ""
	}
	return g.Kind + ":" + g.Subject
}

type approvalSignal struct {
	decision  string
	answer    string
	logged    bool
	automatic bool
}
type approvalScopeKind int

const (
	approvalNoScopes approvalScopeKind = iota
	approvalShellScopes
	approvalFileScopes
	approvalPolicyScopes
	approvalCycle
	approvalQuestion
	approvalCredential
	approvalOperatorOnce
	approvalPhoto
	approvalAgentJob
	approvalNetwork
)

type Gate struct {
	onCommandDenied  func(runID, tool, command string)
	connection       func(string) (*config.Connection, bool)
	mu               sync.Mutex
	sequenceMu       sync.Mutex
	waiting          map[string]*approvalWait
	pendingBySession map[string]string
	photos           map[string]*approvalWait
	bus              *events.Bus
	cfg              func() config.Config
	// the scheduler's hooks. A run waiting on a card gives up its
	// model slot (released) and takes one back once answered (reacquire).
	released     func(sessionID, runID string)
	reacquire    func(ctx context.Context, sessionID, runID string) error
	standingPath string
	standingMu   sync.Mutex
	// waited is how long each call waited for the person (item 363): a step's time is the
	// time it ran, so the runner takes this out of it. Taken once per call; bounded.
	waited map[string]time.Duration
}

const waitedKept = 256

func (g *Gate) noteWaited(sessionID, callID string, d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.waited == nil || len(g.waited) >= waitedKept {
		g.waited = map[string]time.Duration{}
	}
	g.waited[approvalKey(sessionID, callID)] += d
}

// takeWaited is the time a call spent waiting for a decision, and forgets it.
func (g *Gate) takeWaited(sessionID, callID string) time.Duration {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	key := approvalKey(sessionID, callID)
	d := g.waited[key]
	delete(g.waited, key)
	return d
}

func permissionSubject(name string, args map[string]any) string {
	if credential, _ := args["credential"].(string); credential != "" {
		return "stored login " + credential
	}
	if folders, _ := args["outside_folders"].([]string); len(folders) > 0 {
		return strings.Join(folders, ", ")
	}
	if service, _ := args["service"].(string); service != "" {
		return service
	}
	return name
}

func (g *Gate) autoPermission(s *session.Session, runID, callID, name string, args map[string]any, allowed map[string]bool) string {
	if s.Permissions() != "skip" || g.unattended(s) || args["contained_run_as_user"] == true {
		return ""
	}
	decision := "session"
	if !allowed[decision] {
		decision = "once"
	}
	g.bus.Publish(events.New(events.ApprovalDecided, s.ID, runID, map[string]any{"call_id": callID, "decision": decision, "auto_allowed": true, "what": permissionSubject(name, args)}))
	return decision
}

// SetPermissions serializes a user's choice with publishing a new permission card.
func (g *Gate) SetPermissions(s *session.Session, mode string) {
	g.sequenceMu.Lock()
	defer g.sequenceMu.Unlock()
	s.SetPermissions(mode)
	g.bus.Publish(events.New(events.SessionUpdated, s.ID, "", map[string]any{"permissions": mode}))
	if mode != "skip" || g.unattended(s) {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	wait := g.waiting[g.pendingBySession[s.ID]]
	if wait == nil || wait.decided || wait.explicitIdentity || !wait.allowed["session"] && !wait.allowed["once"] {
		return
	}
	decision := "session"
	if !wait.allowed[decision] {
		decision = "once"
	}
	wait.decided = true
	wait.decision <- approvalSignal{decision: decision, automatic: true}
}

func (g *Gate) WaitQuestion(ctx context.Context, s *session.Session, runID, callID, question string, choices []string) (string, error) {
	args := map[string]any{"question": question, "choices": choices}
	if g.unattended(s) {
		g.refuseUnattended(s, runID, callID, boundaryPolicy, "ask", args)
		return "No one is here to answer. Decide yourself and say what you decided.", nil
	}
	g.sequenceMu.Lock()
	wait, cleanup := g.beginWait(s, runID, callID, approvalQuestion, StandingGrant{})
	wait.name = "ask"
	g.bus.Publish(events.New(events.ApprovalRequired, s.ID, runID, events.WithHuman(events.ApprovalRequired, s.CardIdentity(map[string]any{"call_id": callID, "name": "ask", "kind": "question", "question": question, "choices": choices, "boundary_escape": false}))))
	g.sequenceMu.Unlock()
	defer cleanup()
	return g.awaitDecision(ctx, s, runID, callID, wait)
}

func (g *Gate) WaitCredential(ctx context.Context, s *session.Session, runID, callID string, entry credential.Entry, destination, call string) error {
	cfg := g.cfg().Credentials
	if !cfg.AskBeforeUse {
		return nil
	}
	denied := fmt.Errorf("credential %s not approved", entry.Name)
	args := map[string]any{"credential": entry.Name, "credential_kind": entry.Kind, "destination": destination, "call": call}
	if g.unattended(s) {
		g.refuseUnattended(s, runID, callID, boundaryPolicy, "credential", args)
		return denied
	}
	grantKey := credentialGrantKey(entry)
	grant := StandingGrant{}
	if g.standingPath != "" && !s.ExternalContentSeen() && destination != "" {
		grant = StandingGrant{ID: credentialGrantID(entry, destination), Kind: "key", Subject: entry.Name + " -> " + destination, Tool: "credential", Card: "policy"}
		if g.hasStandingGrant(grant.ID) {
			return nil
		}
	}
	if s.CredentialApproved(grantKey, time.Now(), cfg.Hours()) {
		return nil
	}
	g.sequenceMu.Lock()
	if s.Permissions() == "skip" {
		if ctx.Err() != nil {
			g.sequenceMu.Unlock()
			return denied
		}
		if err := s.ApproveCredential(grantKey); err != nil {
			g.sequenceMu.Unlock()
			return denied
		}
		g.autoPermission(s, runID, callID, "credential", args, map[string]bool{"session": true})
		g.sequenceMu.Unlock()
		return nil
	}
	wait, cleanup := g.beginWait(s, runID, callID, approvalCredential, grant)
	wait.name = "credential"
	wait.what = permissionSubject("credential", args)
	wait.allowed = map[string]bool{"session": true, "once": true, "deny": true, "approve": true}
	data := map[string]any{"call_id": callID, "name": "credential", "kind": "credential", "args": args, "boundary_escape": false}
	if grant.ID != "" {
		data["standing_grant"] = grant
	}
	if s.ExternalContentSeen() {
		data["outside_source"] = s.OutsideSource()
		if data["outside_source"] == "" {
			data["outside_source"] = "outside content"
		}
	}
	g.prepareExplanation(ctx, s, wait, data)
	data["approval_choices"] = orderedApprovalChoices(data, grant, wait.allowed)
	g.bus.Publish(events.New(events.ApprovalRequired, s.ID, runID, events.WithHuman(events.ApprovalRequired, data)))
	g.sequenceMu.Unlock()
	defer cleanup()
	decision, err := g.awaitDecision(ctx, s, runID, callID, wait)
	if err != nil || (decision != "once" && decision != "session" && !(decision == "approve" && grant.ID != "")) {
		return denied
	}
	if decision == "session" {
		if err := s.ApproveCredential(grantKey); err != nil {
			return fmt.Errorf("credential %s not approved: this chat has 4096 credential approvals; use Just once", entry.Name)
		}
	}
	return nil
}

// CredentialGranted answers for a check made before a run, when nobody can be asked. It
// follows WaitCredential: with "ask before use" on, an unattended job has no credential, and
// any other only one already allowed for its chat or for this destination.
func (g *Gate) CredentialGranted(s *session.Session, unattended bool, entry credential.Entry, destination string) error {
	cfg := g.cfg().Credentials
	if !cfg.AskBeforeUse {
		return nil
	}
	if s != nil && !unattended {
		standing := g.standingPath != "" && !s.ExternalContentSeen() && destination != "" && g.hasStandingGrant(credentialGrantID(entry, destination))
		if standing || s.Permissions() == "skip" || s.CredentialApproved(credentialGrantKey(entry), time.Now(), cfg.Hours()) {
			return nil
		}
	}
	return fmt.Errorf("%s asks before it is used, and nobody was there to answer", entry.Name)
}

func credentialGrantKey(entry credential.Entry) string {
	return entry.Name + "\x00" + entry.Kind + "\x00" + entry.Origin + "\x00" + entry.StoredAt
}

func credentialGrantID(entry credential.Entry, destination string) string {
	return fmt.Sprintf("credential|%x", sha256.Sum256([]byte(credentialGrantKey(entry)+"\x00"+destination)))
}

func NewGate(bus *events.Bus, cfg func() config.Config) *Gate {
	return &Gate{waiting: map[string]*approvalWait{}, pendingBySession: map[string]string{}, bus: bus, cfg: cfg}
}
func (g *Gate) SetStandingGrantStore(path string) { g.standingPath = path }
func (g *Gate) setModelHooks(released func(string, string), reacquire func(context.Context, string, string) error) {
	g.released, g.reacquire = released, reacquire
}
func approvalKey(sessionID, callID string) string { return sessionID + "\x00" + callID }
func (g *Gate) required(name string) bool {
	return approvalRequired(g.cfg().Approval.Mode, name)
}
func (g *Gate) requiredFor(s *session.Session, name string) bool {
	return approvalRequired(g.cfg().Approval.Mode, name)
}
func (g *Gate) noticeOnly(s *session.Session) bool {
	return !g.unattended(s) && g.cfg().Approval.Mode == config.ApprovalModeBoundaryOnly && !g.cfg().Approval.AskOnRepeat
}
func approvalRequired(mode, name string) bool {
	switch mode {
	case config.ApprovalModeBoundaryOnly:
		return false
	case config.ApprovalModeMutating:
		return name == "write_file" || name == "edit_file" || name == "shell" || name == "run_script" || name == "process"
	case config.ApprovalModeAll:
		return true
	default:
		return false
	}
}
func (g *Gate) Wait(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any) (bool, error) {
	decision, err := g.WaitDecision(ctx, s, runID, callID, name, args)
	return approvalGranted(decision), err
}

func (g *Gate) WaitDecision(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any) (string, error) {
	if !g.requiredFor(s, name) {
		return "approve", nil
	}
	return g.WaitPolicyDecision(ctx, s, runID, callID, name, args)
}

// WaitPolicyRequired always pauses for a policy decision, regardless of approval.mode.
// It does not grant operator identity and is not a boundary escape.
func (g *Gate) WaitPolicyRequired(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any) (bool, error) {
	decision, err := g.WaitPolicyDecision(ctx, s, runID, callID, name, args)
	return approvalGranted(decision), err
}

func (g *Gate) WaitPolicyDecision(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any) (string, error) {
	if g.unattended(s) {
		return g.refuseUnattended(s, runID, callID, boundaryPolicy, name, args), nil
	}
	grant := standingGrant(s, name, args, "policy")
	if g.standingPath == "" || args["skill_path"] != nil || s.ExternalContentSeen() {
		grant = StandingGrant{}
	}
	if grant.ID != "" && g.matchesStandingGrant(s, name, args, grant) {
		return "approve", nil
	}
	kind := approvalPolicyScopes
	if name == "shell" {
		kind = approvalShellScopes
	}
	g.sequenceMu.Lock()
	if ctx.Err() != nil {
		g.sequenceMu.Unlock()
		return "dismissed", ctx.Err()
	}
	if decision := g.autoPermission(s, runID, callID, name, args, cardChoices(args, grant)); decision != "" {
		g.sequenceMu.Unlock()
		return decision, nil
	}
	wait, cleanup := g.beginWait(s, runID, callID, kind, grant, true)
	wait.explicitIdentity = args["contained_run_as_user"] == true
	wait.name = name
	wait.what = permissionSubject(name, args)
	wait.allowed = cardChoices(args, grant)
	delete(wait.allowed, "folder")
	g.publishApprovalRequired(ctx, wait, s, runID, callID, name, args, false, grant, wait.allowed)
	g.sequenceMu.Unlock()
	defer cleanup()
	return g.awaitDecision(ctx, s, runID, callID, wait)
}

// WaitBoundaryEscape always pauses for a user decision, regardless of approval.mode.
// It is used for identity escalation, never for a model-addressable tool.
func (g *Gate) WaitBoundaryEscape(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any) (bool, error) {
	decision, err := g.WaitBoundaryDecision(ctx, s, runID, callID, name, args)
	return approvalGranted(decision), err
}

func (g *Gate) WaitBoundaryDecision(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any) (string, error) {
	if g.unattended(s) {
		return g.refuseUnattended(s, runID, callID, boundaryEscape, name, args), nil
	}
	grant := standingGrant(s, name, args, "boundary")
	once, _ := args["untrusted_operator_confirmation"].(bool)
	if g.standingPath == "" || once || s.ExternalContentSeen() || args["contained_run_as_user"] == true {
		grant = StandingGrant{}
	}
	if grant.ID != "" && g.matchesStandingGrant(s, name, args, grant) {
		return "approve", nil
	}
	kind := approvalFileScopes
	if name == "shell.operator_override" {
		kind = approvalShellScopes
	}
	if once {
		kind = approvalOperatorOnce
	}
	g.sequenceMu.Lock()
	if ctx.Err() != nil {
		g.sequenceMu.Unlock()
		return "dismissed", ctx.Err()
	}
	if decision := g.autoPermission(s, runID, callID, name, args, cardChoices(args, grant)); decision != "" {
		g.sequenceMu.Unlock()
		return decision, nil
	}
	wait, cleanup := g.beginWait(s, runID, callID, kind, grant)
	wait.explicitIdentity = args["contained_run_as_user"] == true
	wait.name = name
	wait.what = permissionSubject(name, args)
	if !once {
		_, wait.folder = args["outside_folders"]
		wait.allowed = cardChoices(args, grant)
		if s.ExternalContentSeen() {
			delete(wait.allowed, "folder")
		}
	} else {
		wait.allowed = map[string]bool{"once": true, "session": true, "deny": true, "approve": true}
	}
	g.publishApprovalRequired(ctx, wait, s, runID, callID, name, args, true, grant, wait.allowed)
	g.sequenceMu.Unlock()
	defer cleanup()
	return g.awaitDecision(ctx, s, runID, callID, wait)
}

func (g *Gate) WaitCycleDecision(ctx context.Context, s *session.Session, runID, callID string, args map[string]any) (string, error) {
	if g.unattended(s) {
		return g.refuseUnattended(s, runID, callID, boundaryCycle, "run.cycle", args), nil
	}
	if g.noticeOnly(s) {
		return "stop", nil
	}
	g.sequenceMu.Lock()
	wait, cleanup := g.beginWait(s, runID, callID, approvalCycle, StandingGrant{})
	wait.name = "run.cycle"
	wait.allowed = map[string]bool{"continue": true, "stop": true}
	data := map[string]any{
		"call_id": callID, "name": "run.cycle", "kind": "cycle", "args": args, "boundary_escape": false, "approval_choices": [][]string{{"continue", "Continue"}, {"stop", "Stop"}},
	}
	g.prepareExplanation(ctx, s, wait, data)
	g.bus.Publish(events.New(events.ApprovalRequired, s.ID, runID, events.WithHuman(events.ApprovalRequired, data)))
	g.sequenceMu.Unlock()
	defer cleanup()
	return g.awaitDecision(ctx, s, runID, callID, wait)
}

func (g *Gate) beginWait(s *session.Session, runID, callID string, kind approvalScopeKind, grant StandingGrant, policy ...bool) (*approvalWait, func()) {
	key := approvalKey(s.ID, callID)
	wait := &approvalWait{decision: make(chan approvalSignal, 1), scopeKind: kind, sessionID: s.ID, runID: runID, callID: callID, grant: grant}
	wait.policy = len(policy) != 0 && policy[0]
	var superseded *approvalWait
	g.mu.Lock()
	if priorKey := g.pendingBySession[s.ID]; priorKey != "" && priorKey != key {
		if prior := g.waiting[priorKey]; prior != nil && !prior.decided {
			prior.decided = true
			superseded = prior
		}
		delete(g.waiting, priorKey)
	}
	g.waiting[key] = wait
	g.pendingBySession[s.ID] = key
	g.mu.Unlock()
	if superseded != nil {
		g.publishDecision(superseded, "superseded", "")
		superseded.decision <- approvalSignal{decision: "superseded", logged: true}
	}
	cleanup := func() {
		g.mu.Lock()
		if wait.explanation != nil {
			wait.explanation.cancel()
		}
		if g.waiting[key] == wait {
			delete(g.waiting, key)
		}
		if g.pendingBySession[s.ID] == key {
			delete(g.pendingBySession, s.ID)
		}
		g.mu.Unlock()
	}
	state := s.Snapshot().Run
	state.Status = "paused"
	s.SetRun(state)
	return wait, cleanup
}

func (g *Gate) publishApprovalRequired(ctx context.Context, wait *approvalWait, s *session.Session, runID, callID, name string, args map[string]any, boundary bool, grant StandingGrant, allowed map[string]bool) {
	data := map[string]any{
		"call_id":         callID,
		"name":            name,
		"args":            args,
		"boundary_escape": boundary,
	}
	if !boundary && g.cfg().Approval.ConfirmOnPhone {
		data["confirm"] = true
	}
	if grant.ID != "" {
		data["standing_grant"] = grant
	}
	if s.ExternalContentSeen() {
		data["outside_source"] = s.OutsideSource()
		if data["outside_source"] == "" {
			data["outside_source"] = "outside content"
		}
	}
	g.prepareExplanation(ctx, s, wait, data)
	data["approval_choices"] = orderedApprovalChoices(data, grant, allowed)
	g.bus.Publish(events.New(events.ApprovalRequired, s.ID, runID, events.WithHuman(events.ApprovalRequired, data)))
}

// orderedApprovalChoices supplies the same decisions to desktop and phone.
func orderedApprovalChoices(data map[string]any, grant StandingGrant, allowed map[string]bool) [][]string {
	args, _ := data["args"].(map[string]any)
	if args["instruction_edit"] == true {
		return [][]string{{"once", "Apply"}, {"deny", "Dismiss"}}
	}
	choices := [][]string{{"once", "Allow once"}}
	if allowed["session"] {
		label := "For this chat"
		if data["agent_job"] != nil {
			label = "For this job"
		}
		choices = append(choices, []string{"session", label})
	}
	if allowed["folder"] {
		choices = append(choices, []string{"folder", "Always: this folder"})
	} else if grant.ID != "" {
		label := map[string]string{"command": "this command", "folder": "this path", "host": "this host", "repo": "this repo", "connector": "this connector", "key": "this key here"}[grant.Kind]
		choices = append(choices, []string{"always", "Always: " + label})
	}
	return append(choices, []string{"deny", "Deny"})
}

func (g *Gate) awaitDecision(ctx context.Context, s *session.Session, runID, callID string, wait *approvalWait) (string, error) {
	waitStarted := time.Now()
	defer func() { g.noteWaited(s.ID, callID, time.Since(waitStarted)) }()
	// cold review: a run already cancelled keeps nothing to release, and
	// the hooks name the run so a late wait of an ended run never touches the
	// run that followed it in the same chat.
	parentSlot := helperDeliveryFrom(ctx) == nil
	if parentSlot && g.released != nil && ctx.Err() == nil {
		g.released(s.ID, runID)
	}
	var signal approvalSignal
	select {
	case <-ctx.Done():
		g.mu.Lock()
		if wait.decided {
			g.mu.Unlock()
			signal = <-wait.decision
		} else {
			wait.decided = true
			g.mu.Unlock()
			g.publishDecision(wait, "dismissed", "")
			return "dismissed", ctx.Err()
		}
	case signal = <-wait.decision:
	}
	if signal.decision == "deny" && !signal.automatic && (wait.scopeKind == approvalOperatorOnce || wait.scopeKind == approvalShellScopes || wait.scopeKind == approvalPolicyScopes || wait.scopeKind == approvalFileScopes) {
		if command, ok := ctx.Value(commandDecisionKey{}).(*commandDecision); ok {
			command.denied = true
			if g.onCommandDenied != nil {
				g.onCommandDenied(runID, command.name, commandText(command.args))
			}
		}
	}
	if !signal.logged {
		decision := signal.decision
		if wait.scopeKind == approvalQuestion && signal.answer != "" {
			decision = "answered"
		}
		if signal.automatic {
			g.bus.Publish(events.New(events.ApprovalDecided, wait.sessionID, wait.runID, map[string]any{"call_id": wait.callID, "decision": decision, "auto_allowed": true, "what": wait.what}))
		} else {
			g.publishDecision(wait, decision, signal.answer)
		}
	}
	// Every path out of a wait takes the model slot back before the run goes
	// on, the superseded one included (cold review).
	if parentSlot && g.reacquire != nil {
		if err := g.reacquire(ctx, s.ID, runID); err != nil && signal.decision != "superseded" {
			return "dismissed", err
		}
	}
	if signal.decision == "superseded" {
		return signal.decision, fmt.Errorf("approval superseded by a newer decision")
	}
	if signal.decision != "superseded" && signal.decision != "dismissed" {
		state := s.Snapshot().Run
		state.Status = "running"
		s.SetRun(state)
	}
	if wait.scopeKind == approvalQuestion && signal.answer != "" {
		return signal.answer, nil
	}
	// item 3c8: the x on a question closes it unanswered; the run goes on with this line
	if wait.scopeKind == approvalQuestion && signal.decision == "deny" {
		return "The person closed the question without answering.", nil
	}
	// item 3cb: Simplify closes it unanswered too, and asks for the same question in plain words
	if wait.scopeKind == approvalQuestion && signal.decision == "simplify" {
		return "The person asked you to restate this question more simply, for someone who does not have the background: plain words, one sentence of context, no file names or codes unless needed, then the same choices. Ask again.", nil
	}
	return signal.decision, nil
}

func (g *Gate) publishDecision(wait *approvalWait, decision, answer string) {
	if g.bus != nil {
		data := map[string]any{"call_id": wait.callID, "decision": decision}
		// item 351: a question's answer is journaled with its decision, so the card shows
		// it after reopen and after compaction; AnswerQuestion holds it to 4000 characters
		if decision == "answered" && answer != "" {
			data["answer"] = answer
		}
		if wait.scopeKind == approvalOperatorOnce {
			data["untrusted_operator"] = true
		}
		g.bus.Publish(events.New(events.ApprovalDecided, wait.sessionID, wait.runID, data))
	}
}
func (g *Gate) Decide(sessionID, callID, decision string) error {
	return g.DecideWith(sessionID, callID, decision, nil)
}

func (g *Gate) AnswerQuestion(sessionID, callID, answer string) error {
	answer = strings.TrimSpace(answer)
	if answer == "" || len([]rune(answer)) > 4000 {
		return fmt.Errorf("answer must be 1 to 4000 characters")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	wait, ok := g.waiting[approvalKey(sessionID, callID)]
	if !ok {
		return fmt.Errorf("approval not found")
	}
	if wait.scopeKind != approvalQuestion {
		return fmt.Errorf("approval is not a question")
	}
	if wait.decided {
		return fmt.Errorf("approval already decided")
	}
	wait.decided = true
	wait.decision <- approvalSignal{decision: "answered", answer: answer}
	return nil
}

// PhoneConfirmation reports whether the current policy card needs confirmation.
func (g *Gate) PhoneConfirmation(sessionID, callID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	wait := g.waiting[approvalKey(sessionID, callID)]
	return wait != nil && wait.policy && !wait.decided
}

func (g *Gate) DecideWith(sessionID, callID, decision string, before func()) error {
	explicitAlways := decision == "always"
	if explicitAlways {
		decision = "approve"
	}
	if decision == "operator_mode" {
		return fmt.Errorf("this card does not offer %s", decision)
	}
	if !validApprovalDecision(decision) {
		return fmt.Errorf("decision must be approve, once, run, session, folder, operator_mode, or deny")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	wait, ok := g.waiting[approvalKey(sessionID, callID)]
	if !ok {
		return fmt.Errorf("approval not found")
	}
	if explicitAlways && wait.grant.ID == "" {
		return fmt.Errorf("this card does not offer Always")
	}
	if wait.scopeKind == approvalPhoto {
		return fmt.Errorf("the linked phone answers this photo request")
	}
	if wait.scopeKind == approvalNetwork {
		return fmt.Errorf("the linked phone answers this network request")
	}
	if decision == "simplify" && wait.scopeKind != approvalQuestion {
		return g.simplifyLocked(wait)
	}
	if wait.allowed != nil && !wait.allowed[decision] {
		return fmt.Errorf("this card does not offer %s", decision)
	}
	if wait.scopeKind == approvalOperatorOnce && decision != "approve" && decision != "once" && decision != "session" && decision != "deny" {
		return fmt.Errorf("this confirmation can only run once, stop asking in this chat, or deny")
	}
	if decision == "run" && wait.scopeKind != approvalShellScopes && wait.scopeKind != approvalFileScopes {
		return fmt.Errorf("decision %s requires a run-scoped shell or file-tool approval", decision)
	}
	if decision == "session" && wait.scopeKind == approvalNoScopes {
		return fmt.Errorf("decision %s requires a scoped approval", decision)
	}
	if wait.scopeKind == approvalCredential && decision != "session" && decision != "once" && decision != "deny" && !(decision == "approve" && wait.grant.ID != "") {
		return fmt.Errorf("credential decision must be session, once, or deny")
	}
	if decision == "folder" && !wait.folder {
		return fmt.Errorf("decision folder requires an outside-folder approval")
	}
	if (decision == "continue" || decision == "stop") && wait.scopeKind != approvalCycle {
		return fmt.Errorf("decision %s is only valid for a cycle decision", decision)
	}
	if wait.scopeKind == approvalCycle && decision != "continue" && decision != "stop" {
		return fmt.Errorf("cycle decision must be continue or stop")
	}
	if wait.decided {
		return fmt.Errorf("approval already decided")
	}
	if decision == "approve" && wait.grant.ID != "" {
		grant := wait.grant
		if grant.Kind == "folder" {
			switch wait.name {
			case "read_file", "write_file", "edit_file":
				grant.PathType = "file"
			case "list_dir":
				grant.PathType = "folder"
			}
		}
		if err := g.saveStandingGrant(grant); err != nil {
			return fmt.Errorf("save standing grant: %w", err)
		}
	}
	if before != nil {
		before()
	}
	wait.decided = true
	wait.decision <- approvalSignal{decision: decision}
	return nil
}

// hasLegacyStandingGrant answers for a grant saved before grants named their
// tool and card: it keeps exactly the reach it was given (item 34w).
func (g *Gate) hasLegacyStandingGrant(grant StandingGrant) bool {
	id := grant.legacyID()
	if id == "" {
		return false
	}
	g.standingMu.Lock()
	defer g.standingMu.Unlock()
	saved, ok := g.grantCatalog()[g.profile()][id]
	return ok && saved.Tool == "" && saved.Card == ""
}

// A saved path or host approval from before exact command and service scopes
// retains its original reach. New grants use the current scope.
func (g *Gate) matchesStandingGrant(s *session.Session, name string, args map[string]any, grant StandingGrant) bool {
	if g.hasStandingGrant(grant.ID) || g.hasLegacyStandingGrant(grant) {
		return true
	}
	if grant.Kind != "command" && args["approval_host"] == nil {
		return false
	}
	priorArgs := make(map[string]any, len(args))
	for k, v := range args {
		if k != "command" && k != "source" && k != "approval_host" {
			priorArgs[k] = v
		}
	}
	prior := standingGrant(s, name, priorArgs, grant.Card)
	return prior.ID != "" && (g.hasStandingGrant(prior.ID) || g.hasLegacyStandingGrant(prior))
}

func standingGrant(s *session.Session, name string, args map[string]any, card string) StandingGrant {
	kind, subject := "", ""
	if args["instruction_edit"] == true || args["skill_path"] != nil {
		return StandingGrant{}
	}
	command, _ := args["command"].(string)
	if command == "" {
		command, _ = args["source"].(string)
	}
	if command != "" && (strings.HasPrefix(name, "shell") || strings.HasPrefix(name, "run_script") || strings.HasPrefix(name, "process")) {
		if args["environment"] != nil {
			return StandingGrant{}
		}
		workspace, _ := s.WorkspaceLocation()
		scope := make(map[string]any, len(args))
		for k, v := range args {
			if k != "purpose" && k != "reason" {
				scope[k] = v
			}
		}
		raw, _ := json.Marshal(scope)
		return StandingGrant{ID: fmt.Sprintf("%s|%s|command:%x", card, name, sha256.Sum256(append([]byte(workspace+"\x00"), raw...))), Kind: "command", Subject: command, Tool: name, Card: card}
	}
	for _, candidate := range []struct{ key, kind string }{{"repo", "repo"}, {"approval_host", "host"}, {"path", "folder"}, {"host", "host"}, {"url", "host"}} {
		if value, ok := args[candidate.key].(string); ok && strings.TrimSpace(value) != "" {
			kind, subject = candidate.kind, strings.TrimSpace(value)
			break
		}
	}
	if connector, ok := args["connector"].(map[string]any); ok {
		entry, _ := connector["entry"].(map[string]any)
		if value, ok := entry["name"].(string); ok {
			kind, subject = "connector", strings.TrimSpace(value)
		}
	}
	if kind == "host" {
		if parsed, err := url.Parse(subject); err == nil && parsed.Host != "" {
			subject = parsed.Host
		}
	}
	if kind == "folder" {
		if !filepath.IsAbs(subject) && s.Workspace != "" {
			subject = filepath.Join(s.Workspace, subject)
		}
		subject = filepath.Clean(subject)
	}
	if subject == "" {
		return StandingGrant{}
	}
	tool := strings.TrimSuffix(strings.TrimSuffix(name, ".operator_override"), ".operator_command")
	return StandingGrant{ID: card + "|" + tool + "|" + kind + ":" + subject, Kind: kind, Subject: subject, Tool: tool, Card: card}
}

func (g *Gate) grantCatalog() map[string]map[string]StandingGrant {
	all := map[string]map[string]StandingGrant{}
	data, err := os.ReadFile(g.standingPath)
	if err == nil {
		_ = json.Unmarshal(data, &all)
	}
	return all
}
func (g *Gate) profile() string { return g.cfg().Profiles.Active }
func (g *Gate) hasStandingGrant(id string) bool {
	g.standingMu.Lock()
	defer g.standingMu.Unlock()
	_, ok := g.grantCatalog()[g.profile()][id]
	return ok
}
func (g *Gate) StandingGrants() []StandingGrant {
	if g.standingPath == "" {
		return nil
	}
	g.standingMu.Lock()
	defer g.standingMu.Unlock()
	var result []StandingGrant
	for _, grant := range g.grantCatalog()[g.profile()] {
		result = append(result, grant)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}
func (g *Gate) saveStandingGrant(grant StandingGrant) error {
	if g.standingPath == "" {
		return fmt.Errorf("standing grant store unavailable")
	}
	g.standingMu.Lock()
	defer g.standingMu.Unlock()
	all := g.grantCatalog()
	grants := all[g.profile()]
	if grants == nil {
		grants = map[string]StandingGrant{}
		all[g.profile()] = grants
	}
	if _, exists := grants[grant.ID]; !exists && len(grants) >= 4096 {
		return fmt.Errorf("Always allowed is full; revoke one or allow once")
	}
	if grant.Since == "" {
		grant.Since = time.Now().UTC().Format(time.RFC3339)
	}
	grants[grant.ID] = grant
	return g.writeGrantCatalog(all)
}
func (g *Gate) writeGrantCatalog(all map[string]map[string]StandingGrant) error {
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(g.standingPath), 0700); err != nil {
		return err
	}
	return os.WriteFile(g.standingPath, append(data, '\n'), 0600)
}
func (g *Gate) RevokeStandingGrant(id string) error {
	if g.standingPath == "" {
		return fmt.Errorf("standing grant store unavailable")
	}
	g.standingMu.Lock()
	defer g.standingMu.Unlock()
	all := g.grantCatalog()
	delete(all[g.profile()], id)
	return g.writeGrantCatalog(all)
}

func validApprovalDecision(decision string) bool {
	switch decision {
	case "approve", "once", "run", "session", "folder", "operator_mode", "deny", "simplify", "continue", "stop":
		return true
	default:
		return false
	}
}

func approvalGranted(decision string) bool {
	return decision == "approve" || decision == "once" || decision == "run" || decision == "session" || decision == "folder"
}
