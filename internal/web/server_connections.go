package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/connections"
	"harness/internal/credential"
	"harness/internal/events"
	failures "harness/internal/failure"
	"harness/internal/llm"
	"harness/internal/probe"
	"harness/internal/telemetry"
	"harness/internal/tools"
	"harness/internal/updater"
)

func servingFacts(path string) map[string]any {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	wanted := map[string]bool{"tokenize_idle_ms": true, "tokenize_busy_ms": true, "tokenize_blocks_on_slot": true}
	out := map[string]any{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found && wanted[key] {
			out[key] = strings.TrimSpace(value)
		}
	}
	return out
}

// Activity and configuration events have no network cost. Visible clients
// request availability for the rows they display.
func (s *Server) StartConnectionHealth(ctx context.Context) {
	go s.keepJobHistory(ctx)
	changes := s.bus.Listen(ctx, "connection health")
	go func() {
		for event := range changes {
			switch event.Type {
			case events.ConfigChanged:
				s.checks.Retain(s.ConfigSnapshot().Connections)
			case events.RunStopped:
				go func() {
					for _, id := range s.applyPendingChatModels() {
						if s.scheduler != nil {
							s.scheduler.ModelChanged(id)
						}
					}
				}()
			}
		}
	}()
}

func (s *Server) connections(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	s.mu.RLock()
	masked := s.cfg.Masked()
	s.mu.RUnlock()
	writeJSON(w, 200, masked.Connections)
}
func (s *Server) connection(w http.ResponseWriter, r *http.Request) {
	tail := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/connections/"), "/")
	if r.Method == http.MethodPost && strings.HasSuffix(tail, "/availability") {
		id := strings.TrimSuffix(tail, "/availability")
		c, ok := s.Connection(id)
		if !ok {
			writeError(w, http.StatusNotFound, "connection not found", "connections")
			return
		}
		// Include the wait for another viewer's in-flight probe in the deadline.
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		remaining, err := s.checks.Visible(ctx, c)
		if err != nil {
			log.Printf("operation=availability step=visible deadline=%t", errors.Is(err, context.DeadlineExceeded))
			writeError(w, http.StatusRequestTimeout, "availability check interrupted", "connections")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"next_ms": remaining.Milliseconds(), "health": s.checks.Current(id)})
		return
	}
	if r.Method == http.MethodPost && strings.HasSuffix(tail, "/check-window") {
		id := strings.TrimSuffix(tail, "/check-window")
		connection, ok := s.Connection(id)
		if !ok {
			writeError(w, http.StatusNotFound, "connection not found", "connections."+id)
			return
		}
		writeJSON(w, http.StatusOK, s.checks.Check(r.Context(), *connection))
		return
	}
	if r.Method == http.MethodPost && strings.HasSuffix(tail, "/duplicate") {
		sourceID := strings.TrimSuffix(tail, "/duplicate")
		var body struct {
			ID         string               `json:"id"`
			Label      string               `json:"label"`
			EmptyModel bool                 `json:"empty_model"`
			Sampling   *config.SamplingPair `json:"sampling"`
			Model      *string              `json:"model"`
			Context    int                  `json:"context_size,omitempty"`
		}
		if !decode(w, r, &body) {
			return
		}
		s.mu.Lock()
		next := *s.cfg
		next.Connections = append([]config.Connection(nil), s.cfg.Connections...)
		var duplicate *config.Connection
		for i := range next.Connections {
			if next.Connections[i].ID == body.ID {
				s.mu.Unlock()
				writeError(w, http.StatusConflict, "connection id already exists", "connections."+body.ID)
				return
			}
			if next.Connections[i].ID == sourceID {
				copy := next.Connections[i]
				duplicate = &copy
			}
		}
		if duplicate == nil {
			s.mu.Unlock()
			writeError(w, http.StatusNotFound, "connection not found", "connections."+sourceID)
			return
		}
		duplicate.ID = strings.TrimSpace(body.ID)
		duplicate.Label = strings.TrimSpace(body.Label)
		if body.Model != nil {
			duplicate.Models = append([]config.ConnectionModel(nil), duplicate.Models...)
			duplicate.SelectModel(strings.TrimSpace(*body.Model), body.Context)
			if body.Sampling != nil {
				duplicate.Sampling = *body.Sampling
				duplicate.StoreActiveModel()
			}
			if body.Context > 0 {
				duplicate.Context.NCtx = body.Context
			}
		} else if body.EmptyModel {
			duplicate.Model = ""
		}
		next.Connections = append(next.Connections, *duplicate)
		if err := next.Validate(); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, configMessage(err), configField(err, next))
			return
		}
		if err := s.saveMachineConfig(next); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, err.Error(), "config")
			return
		}
		*s.cfg = next
		masked := s.cfg.Masked()
		s.mu.Unlock()
		if s.runner != nil {
			s.runner.Configure(s.ConfigSnapshot())
		}
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
		writeJSON(w, http.StatusOK, masked)
		return
	}
	if r.Method == http.MethodPost && strings.HasSuffix(tail, "/key") {
		id := strings.TrimSuffix(tail, "/key")
		connection, ok := s.Connection(id)
		if !ok || strings.TrimSpace(connection.Credential) == "" {
			writeError(w, http.StatusNotFound, "this connection has no stored API key", "connections."+id+".api_key")
			return
		}
		store, err := credential.NewNamed(s.roots.Data, connection.Credential)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "connections."+id+".api_key")
			return
		}
		secret, err := store.Read()
		if err != nil {
			writeError(w, http.StatusBadRequest, "the stored API key could not be read", "connections."+id+".api_key")
			return
		}
		// The local browser session and mutation-token guards surround this handler.
		// The one requested value is returned directly and is never logged, published,
		// placed in configuration, or included in the phone projection.
		writeJSON(w, http.StatusOK, map[string]string{"secret": string(secret)})
		for index := range secret {
			secret[index] = 0
		}
		return
	}
	if r.Method == http.MethodDelete && !strings.Contains(tail, "/") {
		// THE REASON SAYS WHAT TO DO. "in use by session s12" named an id
		// the operator has never seen; this names the chat as he knows it and says what to
		// do about it.
		if sessionID, label, used := s.registry.ConnectionHolder(tail); used {
			named := sessionID
			if strings.TrimSpace(label) != "" {
				named = label + " (" + sessionID + ")"
			}
			writeError(w, 409, "in use by the chat "+named+" — close that chat first, then remove this connection", "connections."+tail)
			return
		}
		s.mu.Lock()
		if len(s.cfg.Connections) == 1 {
			s.mu.Unlock()
			writeError(w, 409, "this is the only connection — add another one first, then remove this", "connections."+tail)
			return
		}
		// A FRESH SLICE, AND NOTHING ASSIGNED UNTIL THE ID EXISTS.
		//
		// This read s.cfg.Connections[:0] and appended into the LIVE array, so
		// deleting B from [A,B,C] overwrote index 1 in place, and anything still
		// holding the three-element slice — a snapshot, a Masked() copy, a
		// subscriber mid-render — read [A,C,C]. The assignment also happened
		// BEFORE the not-found check, so a delete of an id that does not exist
		// wrote the configuration it was supposed to leave alone.
		//
		// read this rather than reproducing it on the operator's
		// machine, and found it is NOT what turned his page red: the client
		// already keys the message per row. It is a correctness fix and the
		// report says so.
		found := false
		kept := make([]config.Connection, 0, len(s.cfg.Connections))
		for _, connection := range s.cfg.Connections {
			if connection.ID == tail {
				found = true
				continue
			}
			kept = append(kept, connection)
		}
		if !found {
			s.mu.Unlock()
			writeError(w, 404, "connection not found", "connections."+tail)
			return
		}
		for index := range kept {
			if kept[index].Fallback == tail {
				kept[index].Fallback = ""
			}
		}
		s.cfg.Connections = kept
		// item 3bz: an agent whose default this was moves to the replacement he picked, or
		// reads "no model" (Remove anyway); it is offered on this model no longer.
		replacement, agentsChanged := r.URL.Query().Get("replacement"), false
		for index := range s.cfg.Agents {
			agent := &s.cfg.Agents[index]
			if agent.ModelAssignment != nil && agent.ModelAssignment.ConnectionID == tail {
				agent.ModelAssignment, agentsChanged = &config.AgentModelAssignment{}, true
				if replacement != "" && s.hasConnectionLocked(replacement) {
					agent.SetAgentDefault(replacement)
				}
			}
			if slices.Contains(agent.Models, tail) {
				agent.Models, agentsChanged = slices.DeleteFunc(slices.Clone(agent.Models), func(id string) bool { return id == tail }), true
			}
		}
		save := s.saveMachineConfig
		if agentsChanged {
			save = s.saveProfileConfig
		}
		err := save(*s.cfg)
		masked := s.cfg.Masked()
		s.mu.Unlock()
		if err != nil {
			writeError(w, 500, err.Error(), "config")
			return
		}
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
		writeJSON(w, 200, map[string]string{"connection_id": tail})
		return
	}
	if r.Method == http.MethodPost && strings.HasSuffix(tail, "/models") {
		s.queryConnectionModels(w, r, strings.TrimSuffix(tail, "/models"))
		return
	}
	if r.Method == http.MethodPost && strings.HasSuffix(tail, "/recommended") {
		s.recommendConnection(w, r, strings.TrimSuffix(tail, "/recommended"))
		return
	}
	if r.Method != http.MethodPost || !strings.HasSuffix(tail, "/probe") {
		method(w)
		return
	}
	id := strings.TrimSuffix(tail, "/probe")
	connection, ok := s.Connection(id)
	if !ok {
		connection = &config.Connection{ID: id, Label: "My model", RequestTimeoutS: 30}
	}
	var body struct {
		BaseURL string `json:"base_url"`
		Model   string `json:"model"`
		// the one action uses what is on screen. A freshly typed
		// address, key or timeout is used without a save first, and nothing typed
		// is cleared by running it.
		APIKey          string               `json:"api_key"`
		RequestTimeoutS int                  `json:"request_timeout_s"`
		Setup           bool                 `json:"setup"`
		SetupKind       string               `json:"setup_kind"`
		Sampling        *config.SamplingPair `json:"sampling"`
	}
	if r.Body != nil && r.ContentLength != 0 && !decode(w, r, &body) {
		return
	}
	if !ok && !body.Setup {
		writeError(w, http.StatusNotFound, "connection not found", "connection_id")
		return
	}
	tested := *connection
	if strings.TrimSpace(body.BaseURL) != "" {
		tested.BaseURL = strings.TrimSpace(body.BaseURL)
	}
	if body.Setup && (tested.BaseURL != connection.BaseURL || body.Model != "" && body.Model != connection.Model) {
		tested.Sampling = config.SamplingPair{}
	}
	if body.Setup && tested.BaseURL != connection.BaseURL {
		tested.APIKey = ""
	}
	if strings.TrimSpace(body.Model) != "" {
		tested.Model = strings.TrimSpace(body.Model)
	}
	if strings.TrimSpace(body.APIKey) != "" {
		tested.APIKey = body.APIKey
	}
	if body.RequestTimeoutS > 0 {
		tested.RequestTimeoutS = body.RequestTimeoutS
	}
	if strings.TrimSpace(tested.BaseURL) == "" {
		logConnectionTestFailure("reach", "base_url is empty", tested.APIKey)
		writeError(w, 400, "base_url is empty", "connections."+id+".base_url")
		return
	}
	if !body.Setup || tested.BaseURL != connection.BaseURL || tested.Protocol == "" {
		tested.Protocol = config.ProtocolForAddress(tested.BaseURL)
	}
	if body.Setup {
		if body.Sampling != nil {
			tested.Sampling = *body.Sampling
		}
		s.setupConnectionMessage(w, r, id, tested, body.SetupKind)
		return
	}
	if ok {
		if err := s.saveDetectedProtocol(id, tested.Protocol); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "connections."+id+".protocol")
			return
		}
	}
	discoveryContext, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	// each address is published as it lands, so the sheet says what is
	// being tried and what it found instead of sitting idle for the length of the walk.
	discovered, discoverErr := probe.DiscoverEndpointReporting(discoveryContext, &tested, func(attempt probe.DiscoveryAttempt, tried, total int) {
		s.bus.Publish(events.New(events.ConnectionDiscovering, "", "", map[string]any{
			"connection_id": id,
			"base_url":      attempt.BaseURL,
			"result":        attempt.Result,
			"answered":      attempt.Answered,
			"tried":         tried,
			"total":         total,
		}))
	})
	for _, attempt := range discovered.Attempts {
		s.bus.Publish(events.New(events.ProbeRequest, "", "", map[string]any{
			"connection_id": id, "base_url": attempt.BaseURL, "guard": "operator_typed_host_only", "allowed": attempt.Allowed, "result": attempt.Result,
		}))
	}
	if discoverErr != nil {
		message := discoverErr.Error()
		if code := failures.Code(discoverErr); code != "unknown" {
			s.recordCause("request", "Test model", "connect", code, failures.Lookup(code).Class, discoverErr)
			message = failures.Lookup(code).Message("Connect to model", discoverErr)
		}
		if friendly, ok := discoverErr.(interface{ OperatorMessage() string }); ok {
			message = friendly.OperatorMessage()
		}
		if discovered.NeedsKey && tested.APIKey != "" {
			status := http.StatusUnauthorized
			for _, attempt := range discovered.Attempts {
				if attempt.Status == http.StatusUnauthorized || attempt.Status == http.StatusForbidden {
					status = attempt.Status
					break
				}
			}
			message = fmt.Sprintf("The server at %s refused the API key (HTTP %d).", tested.BaseURL, status)
		}
		if tested.APIKey != "" {
			message = strings.ReplaceAll(message, tested.APIKey, "<api-key>")
		}
		step := "reach"
		if discovered.NeedsKey {
			step = "model list"
		}
		logConnectionTestFailure(step, message, tested.APIKey)
		code := discovered.FailureCode
		if discovered.NeedsKey {
			code = "auth"
		}
		if code == "" {
			code = "invalid"
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": message, "field": "connections." + id + ".base_url", "code": code, "class": failures.Lookup(code).Class, "key_sent": tested.APIKey != ""})
		return
	}
	// THE PRODUCT NEVER WRITES THE ADDRESS FIELD. A host typed with no
	// port comes back as a LIST of what each port answered, and the field stays as he
	// typed it — he adds the port. What this replaces is a rewrite: the walk picked a
	// port, the server answered "changes_required" with a new base_url, and the sheet
	// typed it into his field. His own case: ":8080" was down, ":11434" answered with
	// no models, and the product moved him there and said so as if he had asked.
	if len(discovered.Ports) > 0 {
		lines := make([]string, 0, len(discovered.Ports))
		for _, finding := range discovered.Ports {
			lines = append(lines, ":"+finding.Port+" — "+finding.Result)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "port_required", "connection_id": id, "base_url": tested.BaseURL,
			"models": []string{}, "ports": discovered.Ports,
			"message": "add the port you want: " + strings.Join(lines, " · "),
		})
		return
	}
	updated := tested
	updated.BaseURL = discovered.BaseURL
	// A PATH on the port he typed is still proposed, because that is the path
	// discovery and keeps 2nb (c)-(h): same host, same port, the path that
	// answers. What 2nn (a) forbids is moving him to another PORT, and the walk cannot
	// do that any more — a typed port is the only port tried, and a host with no port
	// answers with the list above instead of a choice.
	if strings.TrimRight(tested.BaseURL, "/") != strings.TrimRight(discovered.BaseURL, "/") {
		writeConnectionTestFailure(w, id, "model list", fmt.Sprintf("set address to %s and try again", discovered.BaseURL), tested.APIKey, "invalid")
		return
	}
	// Test unlocks nothing and is not a failure without a model. It
	// checked reach and the list, which is all it can check until one is chosen.
	if strings.TrimSpace(updated.Model) == "" && len(discovered.Models) > 0 {
		writeConnectionTestFailure(w, id, "chosen model", "choose a listed model and try again", tested.APIKey, "not_found")
		return
	}
	listed := connections.ModelListed(updated.Model, discovered.Models)
	if !listed {
		// the refusal names the field, the value and what is
		// wanted, and a server that answered with an empty list says THAT rather
		// than blaming the model -- the operator acme case, where Ollama answered
		// 200 with no models pulled.
		modelErr := connections.ModelRefusal(updated.Model, discovered.BaseURL, discovered.Models)
		writeConnectionTestFailure(w, id, "chosen model", modelErr, tested.APIKey, "not_found")
		return
	}
	started := time.Now()
	timeoutSeconds := max(5, min(updated.RequestTimeoutS, 30))
	check, stop := context.WithTimeout(r.Context(), time.Duration(timeoutSeconds)*time.Second)
	defer stop()
	answer, err := llm.New(&updated).Chat(check, llm.Request{Messages: []llm.Message{{Role: "user", Content: "Reply OK."}}, MaxTokens: 64})
	if err != nil {
		detail := strings.Join(strings.Fields(strings.TrimSpace(err.Error())), " ")
		if tested.APIKey != "" {
			detail = strings.ReplaceAll(detail, tested.APIKey, "<api-key>")
		}
		message := fmt.Sprintf("server answers, but the model was asked and answered with an error: %q.", detail)
		if errors.Is(err, context.DeadlineExceeded) {
			message = fmt.Sprintf("server answers, but the model was asked and did not answer in %d seconds.", timeoutSeconds)
		}
		if code := failures.Code(err); code != "unknown" {
			cause := failures.Lookup(code)
			s.recordCause("request", "Test model", "answer", code, cause.Class, err)
			message += " " + cause.Next
		}
		writeConnectionTestFailure(w, id, "model answer", message, tested.APIKey, connectionErrorCode(err))
		return
	}
	if strings.TrimSpace(answer.Content) == "" && strings.TrimSpace(answer.Reasoning) == "" && len(answer.ToolCalls) == 0 {
		writeConnectionTestFailure(w, id, "model answer", "server answers, but the model was asked and answered with nothing.", tested.APIKey, "parse")
		return
	}
	duration := max(int(time.Since(started).Milliseconds()), 1)
	if ok {
		s.checks.ReleaseReachable(id)
	}
	capabilities := s.testCapabilities(r.Context(), id, updated)
	writeJSON(w, http.StatusOK, map[string]any{"status": "passed", "connection_id": id, "duration_ms": duration, "capabilities": capabilities, "message": fmt.Sprintf("Test passed in %d ms", duration)})
}

// setupConnectionMessage is the wizard's fourth row: exactly one short request
// to the already-listed model. It does not run the broader Test probe or save.
func (s *Server) setupConnectionMessage(w http.ResponseWriter, r *http.Request, id string, tested config.Connection, kindHint ...string) {
	kind := tested.Protocol
	if len(kindHint) > 0 && kindHint[0] != "" {
		kind = kindHint[0]
	}
	s.noteSetup("test_sent", kind, "none", "")
	timeoutSeconds := max(5, min(tested.RequestTimeoutS, 30))
	check, stop := context.WithTimeout(r.Context(), time.Duration(timeoutSeconds)*time.Second)
	defer stop()
	answer, err := llm.New(&tested).Chat(check, llm.Request{Messages: []llm.Message{{Role: "user", Content: "Reply OK."}}, MaxTokens: 64})
	if err != nil {
		detail := err.Error()
		failure, field := updater.SetupFailure(detail)
		if code := failures.Code(err); code != "unknown" {
			s.recordCause("request", "Test model", "setup", code, failures.Lookup(code).Class, err)
		}
		s.noteSetup("test_answered", kind, failure, field)
		if tested.APIKey != "" {
			detail = strings.ReplaceAll(detail, tested.APIKey, "<api-key>")
		}
		detail = strings.Join(strings.Fields(detail), " ")
		if len(detail) > 2048 {
			detail = strings.ToValidUTF8(detail[:2048], "") + "…"
		}
		if errors.Is(err, context.DeadlineExceeded) {
			detail = fmt.Sprintf("the model did not answer in %d seconds. Check the model server and try again.", timeoutSeconds)
		}
		code := connectionErrorCode(err)
		writeJSON(w, http.StatusOK, map[string]any{"status": "failed", "connection_id": id, "message": detail, "code": code, "class": failures.Lookup(code).Class})
		return
	}
	if strings.TrimSpace(answer.Content) == "" && strings.TrimSpace(answer.Reasoning) == "" && len(answer.ToolCalls) == 0 {
		s.noteSetup("test_answered", kind, "other", "")
		writeJSON(w, http.StatusOK, map[string]any{"status": "failed", "connection_id": id, "code": "parse", "class": "parse", "message": "The model returned an empty answer. Check the selected model and try again."})
		return
	}
	s.noteSetup("test_answered", kind, "none", "")
	writeJSON(w, http.StatusOK, map[string]any{"status": "passed", "connection_id": id, "message": "answered"})
}

func (s *Server) saveDetectedProtocol(id, protocol string) error {
	s.mu.Lock()
	next := *s.cfg
	next.Connections = append([]config.Connection(nil), s.cfg.Connections...)
	found := false
	for index := range next.Connections {
		if next.Connections[index].ID == id {
			next.Connections[index].Protocol, found = protocol, true
			break
		}
	}
	if !found {
		s.mu.Unlock()
		return fmt.Errorf("connection not found")
	}
	if err := s.saveMachineConfig(next); err != nil {
		s.mu.Unlock()
		return err
	}
	*s.cfg = next
	masked := s.cfg.Masked()
	s.mu.Unlock()
	s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
	return nil
}

func safeConnectionFailureLog(message, apiKey string) string {
	if apiKey != "" {
		message = strings.ReplaceAll(message, apiKey, "<api-key>")
	}
	return telemetry.RedactFull(message)
}

func logConnectionTestFailure(step, message, apiKey string) {
	log.Printf("connection Test failed: %s step: %s", step, safeConnectionFailureLog(message, apiKey))
}

func connectionErrorCode(err error) string {
	var shape *llm.ResponseShapeError
	var chat *llm.ChatHTTPError
	var status int
	switch {
	case errors.As(err, &shape):
		status = shape.Status
	case errors.As(err, &chat):
		status = chat.Status
	case llm.StreamFailureOf(err) != nil:
		status = llm.StreamFailureOf(err).Status
	default:
		return failures.Code(err)
	}
	switch status {
	case 401, 403:
		return "auth"
	case 404, 410:
		return "not_found"
	case 408, 504:
		return "timeout"
	case 413:
		return "too_large"
	case 429:
		return "busy"
	}
	if status >= 500 {
		return "server"
	}
	if status >= 400 {
		return "request"
	}
	return "parse"
}

func writeConnectionTestFailure(w http.ResponseWriter, id, step, message, apiKey, code string) {
	logConnectionTestFailure(step, message, apiKey)
	writeJSON(w, http.StatusOK, map[string]any{"status": "failed", "connection_id": id, "message": "Test failed — " + message, "code": code, "class": failures.Lookup(code).Class})
}

func (s *Server) queryConnectionModels(w http.ResponseWriter, r *http.Request, id string) {
	connection, ok := s.Connection(id)
	if !ok {
		connection = &config.Connection{ID: id, RequestTimeoutS: 30}
	}
	var body struct {
		BaseURL     string `json:"base_url"`
		APIKey      string `json:"api_key"`
		CheckWindow bool   `json:"check_window"`
		Setup       bool   `json:"setup"`
		Selected    string `json:"selected_model"`
	}
	if !decode(w, r, &body) {
		return
	}
	tested := *connection
	tested.BaseURL = strings.TrimSpace(body.BaseURL)
	if tested.BaseURL == "" {
		writeError(w, http.StatusBadRequest, "Enter base_url before querying models.", "connections."+id+".base_url")
		return
	}
	if body.CheckWindow && tested.BaseURL != connection.BaseURL {
		tested.APIKey = ""
	}
	if body.APIKey != "" {
		tested.APIKey = body.APIKey
	}
	if tested.BaseURL != connection.BaseURL || tested.Protocol == "" {
		tested.Protocol = config.ProtocolForAddress(tested.BaseURL)
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(max(5, tested.RequestTimeoutS))*time.Second)
	defer cancel()
	client := llm.New(&tested)
	catalog, err := client.ModelCatalog(ctx)
	kind := tested.Protocol
	if body.Setup && err != nil {
		failure, field := updater.SetupFailure(err.Error())
		s.noteSetup("models_listed", kind, failure, field)
	}
	queried := strings.TrimRight(tested.BaseURL, "/")
	if strings.HasSuffix(strings.ToLower(queried), "/v1") {
		queried += "/models"
	} else {
		queried += "/v1/models"
	}
	keyState := "no key sent"
	if tested.APIKey != "" {
		keyState = "key sent"
	}
	if err != nil {
		code := connectionErrorCode(err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("Query models failed for %s: %v (%s).", queried, err, keyState), "field": "connections." + id + ".model", "code": code, "class": failures.Lookup(code).Class, "key_sent": tested.APIKey != ""})
		return
	}
	models := make([]string, 0, len(catalog))
	defaults := map[string]config.ConnectionModel{}
	lookup := false
	window := 0
	var params map[string]any
	selected := body.Selected
	if len(catalog) == 1 {
		selected = ""
	}
	if body.CheckWindow && (len(catalog) == 1 || len(catalog) > 1 && selected != "") {
		if props, err := client.PropsForModel(ctx, selected); err == nil {
			kind = "llama.cpp"
			window = connections.AvailableSlotWindow(props)
			if len(catalog) == 1 {
				params = props.DefaultGenerationSettings.Params
			}
		}
	}
	for _, entry := range catalog {
		models = append(models, entry.ID)
		lookup = lookup || entry.OwnedBy == "library" || strings.EqualFold(entry.OwnedBy, "ollama")
		size := entry.ContextLength
		if window > 0 && (len(catalog) == 1 || entry.ID == selected) {
			size = window
		}
		model := config.NewConnectionModel(entry.ID, size)
		if body.CheckWindow && (len(catalog) == 1 || entry.ID == body.Selected) {
			model.Sampling = probe.PublishedSampling(ctx, client, params, entry)
		}
		defaults[entry.ID] = model
	}
	if lookup {
		kind = "Ollama"
	} else if len(catalog) > 0 && strings.EqualFold(catalog[0].OwnedBy, "vllm") {
		kind = "vLLM"
	}
	if body.Setup && err == nil {
		failure := "none"
		if len(models) == 0 {
			failure = "model_missing"
		}
		s.noteSetup("models_listed", kind, failure, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models, "model_defaults": defaults, "server_kind": kind, "sampling_lookup": lookup && len(catalog) > 1, "protocol": tested.Protocol, "url": queried, "key_sent": tested.APIKey != "", "message": fmt.Sprintf("%d model(s) from %s (%s)", len(models), queried, keyState)})
}

// recommendConnection returns draft values and their evidence. It performs only
// metadata reads; applying the response in the browser remains unsaved.
func (s *Server) recommendConnection(w http.ResponseWriter, r *http.Request, id string) {
	connection, ok := s.Connection(id)
	if !ok {
		writeError(w, http.StatusNotFound, "connection not found", "connection_id")
		return
	}
	values := map[string]any{}
	sources := map[string]string{}
	defaults := config.Defaults("").Connections[0]
	if connection.Capabilities.Vision != "" {
		values["reads_images"] = connection.Capabilities.Vision == config.VisionReadsImages
		if connection.Measurement != nil {
			sources["reads_images"] = "local model score"
		} else {
			sources["reads_images"] = "Test"
		}
	}
	values["reasoning.max_tokens"] = defaults.Reasoning.MaxTokens
	sources["reasoning.max_tokens"] = "shipped default"
	// item 36j: reasoning kept between turns is offered where the server can reason and it
	// is off; accepting it is his Save. Whether an agent thinks is the agent's own switch
	// (item 2y0), offered on its page.
	// The local model score's own decision that reasoning stays off is not contradicted.
	scoreOff := connection.Measurement != nil && connection.Measurement.Decision != nil && !connection.Measurement.Decision.Enabled
	if connection.Capabilities.CanSendReasoningBack() && !scoreOff {
		if !connection.Reasoning.Preserve {
			values["reasoning.preserve"], sources["reasoning.preserve"] = true, "shipped default"
		}
	}
	window := 0
	if connection.Measurement != nil && connection.Measurement.ContextWindow > 0 {
		window = connection.Measurement.ContextWindow
	} else {
		window = connections.ServerContextWindow(r.Context(), connection)
	}
	// item 356: the measured runs at once is recommended where it differs from what he typed
	if connection.Measurement != nil && connection.Measurement.RunsAtOnce > 0 && connection.MaxConcurrent > 0 && connection.MaxConcurrent != connection.Measurement.RunsAtOnce {
		values["max_concurrent"], sources["max_concurrent"] = connection.Measurement.RunsAtOnce, "local model score"
	}
	if window > 0 {
		if ceiling, source := connections.UsableContextCeiling(connection.Capabilities); ceiling > 0 && source == "local model score" {
			window = ceiling
			sources["context.n_ctx"] = "local model score"
		} else {
			sources["context.n_ctx"] = "server"
		}
		values["context.n_ctx"] = window
	}
	writeJSON(w, http.StatusOK, map[string]any{"values": values, "sources": sources, "message": "Recommended values are unsaved"})
}

// contextBackground implements the small Context surface while avoiding probe cancellation after the request returns.
type contextBackground struct{}

func (contextBackground) Deadline() (time.Time, bool) { return time.Time{}, false }
func (contextBackground) Done() <-chan struct{}       { return nil }
func (contextBackground) Err() error                  { return nil }
func (contextBackground) Value(any) any               { return nil }

func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, s.ConfigSnapshot().Masked())
	case http.MethodPost:
		var patch map[string]any
		if !decode(w, r, &patch) {
			return
		}
		writeReply(w, s.saveSettings(patch, func() error { return s.operatorOwnedRequest(r) }, false))
	default:
		method(w)
	}
}

// saveSettings applies one settings patch. operator says whether the person at this PC
// asked; scopedPhone is a paired phone's save of an offered setting.
func (s *Server) saveSettings(patch map[string]any, operator func() error, scopedPhone bool) reply {
	if refused, ok := s.operatorConfigRefusal(patch, operator); !ok {
		return refused
	}
	// NO VALUE CARRYING THE MASK SENTINEL REACHES THE CONFIGURATION.
	// The merge used to DELETE an api_key that equalled the sentinel exactly, which
	// is a silent drop: a value that merely contained it, or arrived by another path,
	// would have been stored as the operator's key. A refusal says what happened.
	if field, found := patchCarriesMaskedKey(patch); found {
		return errorReply(http.StatusBadRequest, "the API key field still holds the placeholder for a stored key; type the key to replace it, or leave it alone", field)
	}
	if context, ok := patch["context"].(map[string]any); ok {
		delete(context, "soft_pct")
		if value, present := context["summary_pct"]; present {
			if fraction, valid := value.(float64); !valid || fraction <= 0 || fraction > 1 {
				return errorReply(http.StatusBadRequest, "Enter a percentage greater than 0 and at most 100", "context.summary_pct")
			}
		}
	}
	if _, changed := patch["agents"]; changed {
		s.agentChangeMu.Lock()
		defer s.agentChangeMu.Unlock()
	}
	s.mu.Lock()
	currentBytes, _ := json.Marshal(s.cfg)
	var current map[string]any
	_ = json.Unmarshal(currentBytes, &current)
	mergeConfig(current, patch)
	merged, _ := json.Marshal(current)
	var next config.Config
	if err := json.Unmarshal(merged, &next); err != nil {
		s.mu.Unlock()
		return errorReply(400, err.Error(), "config")
	}
	if _, changed := patch["agents"]; changed {
		if err := preserveAgentOwners(s.cfg.Agents, next.Agents); err != nil {
			s.mu.Unlock()
			return errorReply(http.StatusBadRequest, err.Error(), "agents")
		}
	}
	config.ApplyDefaults(&next)
	next.NormalizeAgentModels()
	if shell, ok := patch["shell"].(map[string]any); ok {
		if _, changed := shell["trusted_folders"]; changed {
			covered, err := normalizeTrustedFolders(&next, "settings", s.cfg.Shell.TrustedFolders)
			if err != nil {
				s.mu.Unlock()
				return errorReply(400, err.Error(), "shell.trusted_folders")
			}
			for _, parent := range covered {
				s.mu.Unlock()
				return errorReply(409, "already allowed by "+parent, "shell.trusted_folders")
			}
		}
	}
	if err := next.Validate(); err != nil {
		s.mu.Unlock()
		return errorReply(400, configMessage(err), configField(err, next))
	}
	// THE PLACEHOLDER IS NEVER WRITTEN BACK. An empty model
	// still saves — an address is worth keeping before a model is chosen, which is
	// the rule — but the literal "model" is not a model, and writing it
	// again is what kept it alive on the operator's disk through three fixes. The
	// refusal NAMES THE CONNECTION and the field, so one connection's problem is
	// never an unexplained refusal about another.
	for _, connection := range next.Connections {
		if strings.TrimSpace(connection.Model) == "" || config.ModelChosen(connection.Model) {
			continue
		}
		s.mu.Unlock()
		return errorReply(http.StatusBadRequest,
			fmt.Sprintf("%s: model is empty — Settings → Connections → %s → model, or Open setup guide", connection.Label, connection.Label),
			fmt.Sprintf("connections.%s.model", connection.ID))
	}
	if scopedPhone {
		// Only a local save may migrate an inline credential to the vault.
		for _, connection := range next.Connections {
			if connection.APIKey != "" && connection.Credential == "" {
				s.mu.Unlock()
				return errorReply(http.StatusConflict, "save the connection on the PC before changing this setting", "config")
			}
		}
	} else {
		if err := config.ResolveConnectionCredentials(&next, s.roots.Data); err != nil {
			s.mu.Unlock()
			return errorReply(400, configMessage(err), configField(err, next))
		}
	}
	workspacePath := next.Workspace
	if !filepath.IsAbs(workspacePath) {
		workspacePath = filepath.Join(s.roots.Profile, workspacePath)
	}
	workspaceRoot, err := filepath.Abs(workspacePath)
	if err != nil {
		s.mu.Unlock()
		return errorReply(400, err.Error(), "workspace")
	}
	previous := *s.cfg
	markNewServerCapacity(previous.Connections, next.Connections)
	for index := range next.Connections {
		clearLegacyLearnedLimits(&next.Connections[index].Capabilities)
		for model := range next.Connections[index].Models {
			clearLegacyLearnedLimits(&next.Connections[index].Models[model].Capabilities)
		}
		for _, old := range previous.Connections {
			if old.ID != next.Connections[index].ID || strings.EqualFold(strings.TrimRight(old.BaseURL, "/"), strings.TrimRight(next.Connections[index].BaseURL, "/")) {
				continue
			}
			next.Connections[index].Capabilities.ObservedByteLimit = 0
			kept := next.Connections[index].Capabilities.Findings[:0]
			for _, finding := range next.Connections[index].Capabilities.Findings {
				if !strings.HasPrefix(finding, "size limit:") && !strings.HasPrefix(finding, "usable ceiling:") {
					kept = append(kept, finding)
				}
			}
			next.Connections[index].Capabilities.Findings = kept
		}
	}
	// turning the switch on issues a NEW install id, so two runs
	// of telemetry from one machine cannot be joined. It is reissued here,
	// before the save, so the new id is what lands on disk.
	if next.Telemetry.Enabled && (!previous.Telemetry.Enabled || !telemetry.ValidInstallID(next.Telemetry.InstallID)) {
		next.Telemetry.InstallID = NewInstallID()
	}
	*s.cfg = next
	if s.profiles != nil {
		if err := s.profiles.SaveActive(); err != nil {
			*s.cfg = previous
			s.mu.Unlock()
			return errorReply(500, err.Error(), "profiles")
		}
	}
	if err := s.saveMachineConfig(next); err != nil {
		*s.cfg = previous
		if s.profiles != nil {
			_ = s.profiles.SaveActive()
		}
		s.mu.Unlock()
		return errorReply(500, err.Error(), "config")
	}
	s.roots.Workspace = filepath.Clean(workspaceRoot)
	masked := next.Masked()
	s.mu.Unlock()
	if s.runner != nil {
		s.runner.Configure(s.ConfigSnapshot())
	}
	// the switch does not filter, it detaches. Applying the
	// configuration is the only place collection starts or stops, so there is
	// one answer to "is anything collecting" rather than two.
	s.applyTelemetry(s.ConfigSnapshot())
	if s.registry != nil {
		s.registry.RefreshRunnable()
	}
	if s.prompt != nil {
		if err := s.prompt.Reload(); err != nil {
			return errorReply(500, err.Error(), "prompts/system.md")
		}
	}
	if s.runner != nil {
		go func() {
			for _, item := range s.registry.List() {
				s.runner.PublishBudget(contextBackground{}, item)
			}
		}()
	}
	s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
	if previous.AgentNetwork.DesktopEnabled != next.AgentNetwork.DesktopEnabled {
		if c, ok := s.brokerHost().(*BrokerClient); ok {
			c.account.Lock()
			if !next.AgentNetwork.DesktopEnabled {
				c.account.endDesktopLinksLocked()
			}
			select {
			case c.account.links.changed <- struct{}{}:
			default:
			}
			c.account.Unlock()
		}
	}
	if previous.Approval.ConfirmOnPhone != next.Approval.ConfirmOnPhone {
		s.bus.PublishTransient(events.New("pocket.changed", "", "", map[string]any{}))
	}
	if s.updater != nil {
		s.updater.ConfigChanged(context.Background())
	}
	return jsonReply(200, masked)
}

// A settings patch may update the catalog or provision the first agent. Only
// the live catalog can establish an existing identity, including for a rename.
func preserveAgentOwners(current, next []config.Agent) error {
	byID := make(map[string]config.Agent, len(current))
	byOwner := make(map[string]string, len(current))
	for _, agent := range current {
		name := agent.StableID()
		byID[name] = agent
		if agent.OwnerID != "" {
			byOwner[agent.OwnerID] = name
		}
	}
	seen := make(map[string]bool, len(next))
	for i := range next {
		a := &next[i]
		name := a.StableID()
		if prior, exists := byID[name]; exists {
			if a.OwnerID != "" && a.OwnerID != prior.OwnerID {
				return errors.New("the agent identity has changed; reload Settings")
			}
			a.OwnerID = prior.OwnerID
			a.ID = name
			a.PreviousNames = previousAgentNames(prior, a.Name)
			seen[name] = true
		} else if a.OwnerID != "" {
			prior, exists := byOwner[a.OwnerID]
			if !exists || prior == "agent_b" {
				return errors.New("unknown or protected agent identity")
			}
			a.ID = prior
			a.PreviousNames = previousAgentNames(byID[prior], a.Name)
			seen[prior] = true
		} else if name != "agent_b" {
			a.OwnerID = config.NewAgentOwnerID()
			a.ID = "agent-" + strings.TrimPrefix(a.OwnerID, "owner_")
			a.PreviousNames = nil
		}
	}
	if len(seen) != len(current) {
		return errors.New("remove an agent through its deletion confirmation")
	}
	_, err := config.EnsureAgentOwnerIDs(next)
	return err
}

func clearLegacyLearnedLimits(caps *config.Capabilities) {
	scoreEvidence := connections.HasFindingPrefix(caps.Findings, "usable ceiling:")
	caps.ObservedMessageLimit = 0
	if scoreEvidence {
		return
	}
	caps.ObservedByteLimit = 0
	kept := caps.Findings[:0]
	for _, finding := range caps.Findings {
		if !strings.HasPrefix(finding, "size limit:") {
			kept = append(kept, finding)
		}
	}
	caps.Findings = kept
}

func (s *Server) settingsConnector(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	if pairedDeviceAuthenticated(r) {
		writeError(w, http.StatusForbidden, "connector changes are available in local Settings", "services")
		return
	}
	var body struct {
		Operation string         `json:"operation"`
		Entry     map[string]any `json:"entry"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := rejectSettingsConnectorFields(body.Entry); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "services")
		return
	}
	auth, _ := body.Entry["auth"].(string)
	keepAuth := body.Operation == "edit" && auth == "current"
	if keepAuth {
		body.Entry["auth"] = "none"
	} else if body.Operation != "remove" && auth != "none" &&
		!strings.HasPrefix(auth, "stored:") && !strings.HasPrefix(auth, "entra:") && !strings.HasPrefix(auth, "google:") {
		writeError(w, http.StatusBadRequest, "select a stored credential", "services.auth")
		return
	}
	change, _, err := tools.ParseConnectorChange(map[string]any{"connector": map[string]any{"operation": body.Operation, "entry": body.Entry}})
	if err == nil {
		err = s.applyConnector(change, true, keepAuth)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "services")
		return
	}
	writeJSON(w, http.StatusOK, s.ConfigSnapshot().Masked())
}

func rejectSettingsConnectorFields(entry map[string]any) error {
	for field := range entry {
		switch field {
		case "name", "kind", "url", "auth", "allowed_methods", "allowed_headers":
		default:
			return fmt.Errorf("connector.entry.%s is not editable in Settings", field)
		}
	}
	return nil
}

// ApplyConnector is the writer for a connector proposal approved in the browser.
func (s *Server) ApplyConnector(change tools.ConnectorChange) error {
	return s.applyConnector(change, false, false)
}

func (s *Server) applyConnector(change tools.ConnectorChange, settingsEdit, keepAuth bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := *s.cfg
	next.Services = make(map[string]config.Service, len(s.cfg.Services)+1)
	for name, service := range s.cfg.Services {
		next.Services[name] = service
	}
	if previous, present := next.Services[change.Name]; change.Operation == "edit" && present && change.Service.AllowedHeaders == nil {
		change.Service.AllowedHeaders = previous.AllowedHeaders
	}
	if previous, present := next.Services[change.Name]; settingsEdit && change.Operation == "edit" && present {
		change.Service.TimeoutS = previous.TimeoutS
		change.Service.MaxBodyKB = previous.MaxBodyKB
		change.Service.RequireConfirmation = previous.RequireConfirmation
		if keepAuth {
			if change.Service.BaseURL != previous.BaseURL {
				return fmt.Errorf("select a stored credential before changing the connector address")
			}
			change.Service.Auth = previous.Auth
		}
		if previous.OpenAPI != nil && (change.Service.Kind != previous.Kind || change.Service.BaseURL != previous.BaseURL) {
			return fmt.Errorf("edit the imported connector through its approval to change its kind or address")
		}
		change.Service.OpenAPI = previous.OpenAPI
	}
	// and (4) of its W0: the approved document is kept as a SNAPSHOT under
	// the operator data root, beside the connection credentials — never in the repository
	// and never in the workspace, which is what tools reach. Its SHA-256 goes into the
	// configuration, and (g) refuses the connector's operations if the two ever disagree.
	if change.Service.OpenAPI != nil && len(change.Document) > 0 {
		snapshot := filepath.Join(s.roots.Data, "connectors", change.Name+".openapi.json")
		if err := os.MkdirAll(filepath.Dir(snapshot), 0o755); err != nil {
			return fmt.Errorf("connector %q: its document could not be kept: %w", change.Name, err)
		}
		if err := os.WriteFile(snapshot, change.Document, 0o600); err != nil {
			return fmt.Errorf("connector %q: its document could not be kept: %w", change.Name, err)
		}
		imported := *change.Service.OpenAPI
		imported.Snapshot = snapshot
		imported.SHA256 = tools.DocumentDigest(change.Document)
		change.Service.OpenAPI = &imported
	}
	// a binding is refused here unless the credential exists and
	// the connector's address is an https origin. A discovered Entra definition is the
	// one exception: the same approval card names its tenant, public client, scopes and
	// exact origin, so the definition can be created without making the operator retype it.
	auth := strings.TrimSpace(change.Service.Auth)
	var stagedEntraName string
	var stagedEntraVault *credential.Vault
	if strings.HasPrefix(auth, "stored:") || strings.HasPrefix(auth, "entra:") || strings.HasPrefix(auth, "google:") {
		kind := "stored"
		if strings.HasPrefix(auth, "entra:") {
			kind = "entra"
		} else if strings.HasPrefix(auth, "google:") {
			kind = "google"
		}
		name := strings.TrimSpace(strings.TrimPrefix(auth, kind+":"))
		origin, err := credential.NormalizeOrigin(change.Service.BaseURL)
		if err != nil {
			return fmt.Errorf("connector %q: %w", change.Name, err)
		}
		vault := vaultOrNil()
		if vault == nil {
			return fmt.Errorf("no credential store is available")
		}
		if change.Entra != nil {
			if kind != "entra" || change.Operation != "add" {
				return fmt.Errorf("connector %q: discovered Entra setup is valid only for a new entra credential", change.Name)
			}
			if vault.Has(name) {
				return fmt.Errorf("credential %q already exists; select it without an entra setup block", name)
			}
			stagedEntraName, stagedEntraVault = name, vault
		} else if !vault.Has(name) {
			return fmt.Errorf("no credential named %q is stored; add it in Settings → Security first", name)
		} else if kind == "entra" || kind == "google" {
			var entry credential.Entry
			var identityErr error
			if kind == "entra" {
				_, entry, identityErr = vault.Entra(name)
			} else {
				_, entry, identityErr = vault.Google(name)
			}
			if identityErr != nil {
				return identityErr
			}
			if !strings.EqualFold(entry.Origin, origin) {
				return fmt.Errorf("credential %q is approved for %s, not %s", name, entry.Origin, origin)
			}
		}
	}
	_, exists := next.Services[change.Name]
	switch change.Operation {
	case "add":
		if exists {
			return fmt.Errorf("connector %q already exists", change.Name)
		}
		next.Services[change.Name] = change.Service
	case "edit":
		if !exists {
			return fmt.Errorf("connector %q does not exist", change.Name)
		}
		next.Services[change.Name] = change.Service
	case "remove":
		if !exists {
			return fmt.Errorf("connector %q does not exist", change.Name)
		}
		delete(next.Services, change.Name)
	default:
		return fmt.Errorf("invalid connector operation")
	}
	if err := next.Validate(); err != nil {
		return err
	}
	if change.Entra != nil {
		origin, _ := credential.NormalizeOrigin(change.Service.BaseURL)
		if err := stagedEntraVault.PutEntraIfAbsent(
			stagedEntraName,
			origin,
			change.Entra.Tenant,
			change.Entra.ClientID,
			change.Entra.Scopes); err != nil {
			return fmt.Errorf("connector %q: store its Entra definition: %w", change.Name, err)
		}
	}
	if err := s.saveMachineConfig(next); err != nil {
		if stagedEntraName != "" {
			_ = stagedEntraVault.Delete(stagedEntraName)
		}
		return err
	}
	*s.cfg = next
	go func() {
		if s.runner != nil {
			s.runner.Configure(s.ConfigSnapshot())
		}
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": s.ConfigSnapshot().Masked()}))
	}()
	return nil
}

// configMessage is what a field shows of a settings refusal: a sentence written for the person
// (it starts with a capital) without the path the field already places; an older terse refusal
// keeps its path, which is all it says of where (item 36n).
func configMessage(err error) string {
	field, sentence, found := strings.Cut(err.Error(), ": ")
	if found && !strings.ContainsAny(field, " ") && sentence != "" && sentence[0] >= 'A' && sentence[0] <= 'Z' {
		return sentence
	}
	return err.Error()
}

func configField(err error, cfg config.Config) string {
	field := strings.SplitN(err.Error(), ":", 2)[0]
	if !strings.HasPrefix(field, "connections[") {
		return field
	}
	end := strings.Index(field, "]")
	if end < 9 {
		return field
	}
	var index int
	if _, scanErr := fmt.Sscanf(field[:end+1], "connections[%d]", &index); scanErr != nil || index < 0 || index >= len(cfg.Connections) {
		return field
	}
	return "connections." + cfg.Connections[index].ID + field[end+1:]
}

// maskedKeySentinel is what a stored key is shown as. It must never travel back.
const maskedKeySentinel = "••••"

// patchCarriesMaskedKey is the guard: it finds any api_key in an incoming
// patch that CONTAINS the mask, at any depth, and names the field so the refusal lands
// on the row the operator was looking at.
func patchCarriesMaskedKey(patch map[string]any) (string, bool) {
	connections, _ := patch["connections"].([]any)
	for _, raw := range connections {
		item, _ := raw.(map[string]any)
		if item == nil {
			continue
		}
		value, _ := item["api_key"].(string)
		if strings.Contains(value, maskedKeySentinel) {
			id, _ := item["id"].(string)
			if id == "" {
				return "connections.api_key", true
			}
			return "connections." + id + ".api_key", true
		}
	}
	return "", false
}
