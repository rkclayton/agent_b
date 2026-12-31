package tools

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/failure"
	"harness/internal/memory"
	"harness/internal/session"
)

// Remember saves a scoped note within the memory layer's file budget.
// A note may name an existing entry to replace in the same write.
type Remember struct {
	memory *memory.Manager
	bus    *events.Bus
	cfg    func() config.Config
	// learned hears of each change to what an agent knows (item 3am)
	learned func(owner, kind, name, chat string)
}

func NewRemember(manager *memory.Manager, bus *events.Bus) *Remember {
	return &Remember{memory: manager, bus: bus}
}

// SetConfig gives the tool the layer budget. Without it the budget is the
// package default, which is what a caller that does not configure gets.
func (r *Remember) SetConfig(cfg func() config.Config) { r.cfg = cfg }

// SetLearned names where a saved, changed or removed note is written down.
func (r *Remember) SetLearned(learned func(owner, kind, name, chat string)) { r.learned = learned }

func (r *Remember) learn(s *session.Session, owner, kind, name string) {
	if r.learned != nil {
		r.learned(owner, kind, name, s.ID)
	}
}

func (*Remember) Name() string { return "remember" }
func (*Remember) Description() string {
	return "Keep a standing rule or lasting fact in memory. Repository and environment notes are facts any agent needs, such as build tools, installed software, or paths. Keep work habits, preferences, and lessons in your notes or skills. Use named records for specific or unclear requests. Say where you saved it."
}
func (*Remember) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"note":              map[string]any{"description": "Text to save. An empty string with a reference removes that note.", "type": "string"},
			"user_requested":    map[string]any{"description": "True only if the user asked you to save this.", "type": "boolean"},
			"destination":       map[string]any{"type": "string", "enum": []string{"memory", "record"}, "description": "Memory for a standing rule or lasting fact. Record for a subject or unclear request."},
			"name":              map[string]any{"type": "string", "description": "Name for a stored record, used to open it in a later chat."},
			"operation":         map[string]any{"type": "string", "enum": []string{"append", "replace"}, "description": "How to update an existing named record."},
			"replaces":          map[string]any{"description": "Text unique to the note to replace; omit for a new note.", "type": "string"},
			"project":           map[string]any{"description": "Project folder name or path for a repository note; optional with one project.", "type": "string"},
			"subject":           map[string]any{"type": "string", "description": "Subject grouping for the note."},
			"fact":              map[string]any{"type": "string", "description": "Short stable key within the subject, such as Address; not a title or the note's text."},
			"reference":         map[string]any{"type": "string", "description": "Exact reference returned by recall; updates, or with an empty note removes, that note."},
			"verified_evidence": map[string]any{"type": "string", "description": "Save a successful verification of an explicit project-local command. Pass its evidence reference or latest, with an empty note."},
		},
		"required": []string{"note"},
	}
}

// layerFor is (b)'s routing: user and environment are about the user and
// the machine, so they follow the agent everywhere; repository is about this
// project, so it follows the folder. A repository note with no folder in scope
// falls to the agent layer, which is the existing rule and is kept.
func layerFor(scope string) string {
	if scope == "repository" {
		return "folder"
	}
	return "agent"
}

func (r *Remember) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	result, err := r.save(s, args)
	// Legacy replay callers receive scope and project errors as display lines.
	switch failure.Refusal(err) {
	case "scope_missing", "scope_invalid", "project_missing", "project_ambiguous":
		return "error: " + err.Error(), nil
	}
	return result, err
}

func (r *Remember) CallDetailed(_ context.Context, s *session.Session, args map[string]any) CallDetail {
	result, err := r.save(s, args)
	switch {
	case errors.Is(err, memory.ErrScopeMismatch) && failure.Refusal(err) == "":
		err = failure.Refuse("reference_scope", err)
	case errors.Is(err, memory.ErrInvalidWrite):
		err = &toolFailure{FailureInvalidArgs, err}
	}
	return CallDetail{Content: result, Err: err}
}

func (r *Remember) save(s *session.Session, args map[string]any) (string, error) {
	owner := s.OwnerIDCopy()
	ownerTarget, ok := r.memory.OwnerTarget(owner)
	if !ok {
		return "", failure.Refuse("owner_missing", fmt.Errorf("%w: select an agent for this chat before saving memory", memory.ErrInvalidWrite))
	}
	note, _ := args["note"].(string)
	var requested *bool
	if value, ok := args["user_requested"].(bool); ok {
		requested = &value
	}
	reference := strings.TrimSpace(stringValue(args["reference"], ""))
	if evidence := strings.TrimSpace(stringValue(args["verified_evidence"], "")); evidence != "" {
		if strings.TrimSpace(note) != "" || reference != "" {
			return "", failure.Refuse("evidence_mixed", fmt.Errorf("%w: save a verified prerequisite with an empty note and no replacement reference", memory.ErrInvalidWrite))
		}
		return r.saveProjectVerification(s, evidence)
	}
	if strings.TrimSpace(note) == "" && reference == "" {
		return "", failure.Refuse("note_empty", fmt.Errorf("%w: note is empty; to remove a saved note, pass its reference from recall with an empty note", memory.ErrInvalidWrite))
	}
	// Replayed calls retain their original layer. New calls select memory or
	// records; an unspecified destination keeps the material outside the prompt.
	scope := strings.ToLower(strings.TrimSpace(stringValue(args["scope"], "")))
	destination := stringValue(args["destination"], "")
	if destination != "" && destination != "memory" && destination != "record" {
		return "", failure.Refuse("destination", fmt.Errorf("%w: destination must be memory or record", memory.ErrInvalidWrite))
	}
	if scope == "" && (destination != "" || reference != "") {
		scope = "user"
	}
	defaultStore := scope == "" && destination == "" && reference == ""
	if defaultStore {
		scope = "user"
	}
	switch scope {
	case "user", "repository", "environment":
	case "":
		return "", failure.Refuse("scope_missing", failuref(FailureInvalidArgs, "scope is required: user, repository, or environment"))
	default:
		return "", failure.Refuse("scope_invalid", failuref(FailureInvalidArgs, "scope %q is not one of user, repository or environment", scope))
	}
	if strings.TrimSpace(note) == "" {
		return r.remove(s, owner, scope, reference)
	}
	target := layerFor(scope)
	path := ""
	if reference != "" {
		var err error
		path, err = r.memory.ReferencePath(owner, s.Workspace, reference)
		if err != nil {
			return "", unknownReference(reference, err)
		}
		target = "agent"
		if path != r.memory.SharedPath() && path != r.memory.ProfileNotesPath() && path != ownerTarget {
			target = "folder"
		}
	} else if ownerTarget != r.memory.SharedPath() {
		target, path = "agent", ownerTarget
	}
	if target == "folder" && path == "" {
		folder, choices := s.MemoryProject(stringValue(args["project"], ""))
		if folder == "" {
			if len(choices) == 0 {
				return "", failure.Refuse("project_missing", failuref(FailureInvalidArgs, "repository note refused: no project is in scope"))
			}
			return "", failure.Refuse("project_ambiguous", failuref(FailureInvalidArgs, "repository note refused: name one project: %s", strings.Join(choices, ", ")))
		}
		resolved, err := r.memory.FolderPath(folder)
		if err != nil {
			return "", err
		}
		path = resolved
	}
	if target == "agent" && path == "" {
		path = ownerTarget
		if scope == "environment" {
			path = r.memory.ProfileNotesPath()
		}
	}
	multiSentence := strings.ContainsAny(strings.TrimSpace(note), "\n\r") || (destination == "memory" && strings.Contains(strings.TrimSpace(note), ". "))
	if note != "" && (multiSentence || destination == "record" || defaultStore || len([]rune(note)) > 200 || s.UntrustedInTurn()) {
		name := strings.TrimSpace(stringValue(args["name"], stringValue(args["subject"], "")))
		if _, named := args["name"]; !named && name != "" && stringValue(args["fact"], "") != "" {
			name += " / " + stringValue(args["fact"], "")
		}
		if name == "" {
			name = firstWords(note, 6)
			if r := []rune(name); len(r) > 100 {
				name = string(r[:100])
			}
		}
		legacyPath := ""
		if _, legacy := args["scope"]; legacy && destination == "" {
			legacyPath = path
		}
		result, err := r.memory.SaveKeepRecord(owner, legacyPath, name, note, stringValue(args["operation"], ""), s.UntrustedInTurn(), args["name"] == nil && args["subject"] == nil, requested)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(result, "stored ") {
			r.learn(s, owner, "note added", name)
		} else if !strings.HasPrefix(result, "already ") {
			r.learn(s, owner, "note changed", name)
		}
		reason := ""
		if multiSentence && destination != "record" {
			reason = " (memory holds one sentence)"
		}
		if len([]rune(note)) > 200 && destination != "record" {
			reason = " (too long for memory)"
		}
		return r.withUsage(owner, "ok: "+result+reason)
	}
	var moved []string
	var changedSubject bool
	write := memory.Write{Moved: &moved, ReplacedSubject: &changedSubject,
		Note:            note,
		Scope:           scope,
		Replaces:        stringValue(args["replaces"], ""),
		Subject:         strings.TrimSpace(stringValue(args["subject"], "")),
		Fact:            strings.TrimSpace(stringValue(args["fact"], "")),
		Reference:       reference,
		Author:          owner,
		UserRequested:   requested,
		Run:             s.Run.LastRunID,
		Chat:            s.ID,
		Turn:            s.Run.Turn,
		UntrustedInTurn: s.UntrustedInTurn(),
		Budget:          r.budget(),
	}
	if destination == "memory" && write.Reference == "" && write.Replaces == "" {
		if write.Subject == "" {
			write.Subject = firstWords(note, 3)
		}
		if write.Fact == "" {
			write.Fact = "memory"
		}
	}
	duplicate, dropped, err := r.memory.WriteNoteResult(path, write)
	// item 35h: a reference that names no note is refused by name; an ambiguous one keeps
	// its own sentence
	if reference != "" && err == memory.ErrNoteNotFound {
		err = unknownReference(reference, err)
	}
	if err != nil {
		return "", err
	}
	if duplicate {
		if reference != "" {
			return r.withUsage(owner, "ok: the fact already has that value")
		}
		return r.withUsage(owner, "ok: already noted")
	}
	kind := "note added"
	if reference != "" || changedSubject || strings.TrimSpace(write.Replaces) != "" {
		kind = "note changed"
	}
	r.learn(s, owner, kind, firstWords(note, 8))
	replaced := ""
	if changedSubject {
		replaced = " Replaced the memory line for its subject."
	}
	if strings.TrimSpace(write.Replaces) != "" {
		replaced = " Replaced: " + firstWords(write.Replaces, 8) + "."
	}
	trimmed := ""
	if dropped > 0 {
		trimmed = " Moved to records: " + strings.Join(moved, ", ") + "."
	}
	r.bus.Publish(events.New(events.MemoryNoted, s.ID, s.Run.LastRunID, map[string]any{
		"note": note, "path": path, "target": target, "agent_id": s.AgentIDCopy(),
		// the transcript row shows scope and whether it replaced.
		"scope": scope, "replaced": reference != "" || strings.TrimSpace(write.Replaces) != "", "replaced_note": firstWords(write.Replaces, 8),
		"untrusted_in_turn": write.UntrustedInTurn,
	}))
	if reference != "" {
		return r.withUsage(owner, fmt.Sprintf("ok: updated the existing %s fact", scope))
	}
	return r.withUsage(owner, fmt.Sprintf("ok: noted as %s; active next session.%s%s", scope, replaced, trimmed))
}

func (r *Remember) saveProjectVerification(s *session.Session, evidence string) (string, error) {
	if s.UntrustedInTurn() {
		return "", failure.Refuse("evidence_untrusted", fmt.Errorf("%w: save project verification after reviewing external content", memory.ErrInvalidWrite))
	}
	proof, ok := s.ProjectVerification(evidence)
	workspace, _ := s.WorkspaceLocation()
	if !ok || workspace == "" || proof.Workspace != retryDigest(filepath.Clean(workspace)) ||
		retryFileStamp(workspace, proof.Target) != proof.Stamp {
		return "", failure.Refuse("evidence_missing", fmt.Errorf("%w: run a current verification of an explicit project-local command first", memory.ErrInvalidWrite))
	}
	layer, err := r.memory.FolderPath(workspace)
	if err != nil {
		return "", err
	}
	note := "Verified project prerequisite " + proof.Target + " in " + proof.Directory + " at " + proof.Verified + " using evidence " + proof.EvidenceReference()
	owner := s.OwnerIDCopy()
	duplicate, _, err := r.memory.WriteNoteResult(layer, memory.Write{
		Author: owner,
		Note:   note, Scope: "repository", Subject: "Verified prerequisite", Fact: retryDigest(proof.Target, proof.Scope),
		Run: s.Snapshot().Run.RunID, Chat: s.ID, Verification: &proof, Budget: r.budget(),
	})
	if err != nil {
		return "", err
	}
	if !duplicate {
		r.learn(s, owner, "note added", "Verified prerequisite "+proof.Target)
	}
	return "ok: saved " + note, nil
}

func (r *Registry) CommandProjectGuidance(s *session.Session, outcome CommandOutcome) (string, string) {
	store, ok := r.byName["remember"].(*Remember)
	if !ok || outcome.RetryTarget == "" || outcome.RetryScope == "" {
		return "", ""
	}
	workspace, _ := s.WorkspaceLocation()
	return store.memory.ProjectGuidance(workspace, outcome.RetryTarget, func(proof memory.Prerequisite) bool {
		return proof.Scope == outcome.RetryScope && retryFileStamp(workspace, proof.Target) == proof.Stamp
	})
}

// unknownReference refuses a reference recall did not return, by name (item 35h). It
// reads as an argument fault and still matches the store's not-found error.
func (r *Remember) withUsage(agentID, result string) (string, error) {
	lines, tokens, err := r.memory.MemoryUsage(agentID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s; memory: %d lines, %d of %d tokens", result, lines, tokens, r.budget()), nil
}

func unknownReference(reference string, cause error) error {
	return failure.Refuse("reference_unknown", referenceError{fmt.Errorf("%w: no saved note has reference %q; use one recall returned. A new note leaves reference out, and fact is a short key such as Address", memory.ErrInvalidWrite, reference), cause})
}

type referenceError struct{ refusal, cause error }

func (e referenceError) Error() string   { return e.refusal.Error() }
func (e referenceError) Unwrap() []error { return []error{e.refusal, e.cause} }

// remove takes one saved note out through the store's own removal, which keeps it in the
// layer's removed-notes record as a removal from Settings does (item 35h).
func (r *Remember) remove(s *session.Session, owner, scope, reference string) (string, error) {
	facts, err := r.memory.Facts(owner, s.Workspace, false)
	if err != nil {
		return "", err
	}
	var found *memory.Fact
	for index := range facts {
		if facts[index].Reference == reference {
			found = &facts[index]
			break
		}
	}
	if found == nil {
		return "", unknownReference(reference, memory.ErrNoteNotFound)
	}
	if found.Verification != nil && scope == "user" {
		scope = "repository"
	}
	if found.Scope != "" && found.Scope != scope {
		return "", failure.Refuse("reference_scope", fmt.Errorf("%w: the note %q is a %s note, not %s", memory.ErrInvalidWrite, reference, found.Scope, scope))
	}
	removed, err := r.memory.RemoveFact(owner, s.Workspace, reference)
	if errors.Is(err, memory.ErrNoteNotFound) || err == nil && !removed {
		return "", unknownReference(reference, memory.ErrNoteNotFound)
	}
	if err != nil {
		return "", err
	}
	r.learn(s, owner, "note removed", firstWords(found.Text, 8))
	return fmt.Sprintf("ok: removed the %s note: %s", scope, firstWords(found.Text, 8)), nil
}

func firstWords(value string, count int) string {
	words := strings.Fields(value)
	if len(words) > count {
		words = words[:count]
	}
	return strings.Join(words, " ")
}

// budget is the per-layer file budget retained under its compatible key.
func (r *Remember) budget() int {
	if r.cfg == nil {
		return config.DefaultMemoryMaxTokens
	}
	return r.cfg().Memory.MaxTokens
}
