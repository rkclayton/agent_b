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
	"strconv"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/probe"
	"harness/internal/telemetry"
	"harness/internal/tools"
	"harness/internal/updater"
)

func (s *Server) shellCredential(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	if !s.accountMu.TryLock() {
		writeError(w, http.StatusConflict, "service-account setup or credential update is already in progress", "shell.service_account")
		return
	}
	defer s.accountMu.Unlock()
	if s.credential == nil || s.shell == nil {
		writeError(w, http.StatusConflict, "shell credential runtime is unavailable", "shell.service_account")
		return
	}
	var body struct {
		Action   string `json:"action"`
		Password string `json:"password"`
	}
	if !decode(w, r, &body) {
		return
	}
	switch body.Action {
	case "store":
		if body.Password == "" {
			writeError(w, http.StatusBadRequest, "password is required", "shell.service_account.password")
			return
		}
		password := []byte(body.Password)
		body.Password = ""
		err := s.credential.Write(password)
		for index := range password {
			password[index] = 0
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "shell.service_account.password")
			return
		}
		status := s.credential.Status()
		s.bus.Publish(events.New(events.ShellCredential, "", "", status))
		writeJSON(w, http.StatusOK, status)
	case "clear":
		if err := s.credential.Clear(); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "shell.service_account.password")
			return
		}
		status := s.credential.Status()
		s.bus.Publish(events.New(events.ShellCredential, "", "", status))
		writeJSON(w, http.StatusOK, status)
	case "test":
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		message, err := s.shell.TestServiceAccount(ctx)
		if err != nil {
			writeError(w, http.StatusBadRequest, message, "shell.service_account")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": message, "credential": s.credential.Status(), "identity": s.shell.IdentityStatus()})
	default:
		writeError(w, http.StatusBadRequest, "action must be store, test, or clear", "action")
	}
}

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
		remaining, err := s.visibleAvailability(r.Context(), c)
		if err != nil {
			writeError(w, http.StatusRequestTimeout, "availability check interrupted", "connections")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"next_ms": remaining.Milliseconds(), "health": s.connectionChecks.currentHealth(id)})
		return
	}
	if r.Method == http.MethodPost && strings.HasSuffix(tail, "/check-window") {
		id := strings.TrimSuffix(tail, "/check-window")
		connection, ok := s.Connection(id)
		if !ok {
			writeError(w, http.StatusNotFound, "connection not found", "connections."+id)
			return
		}
		writeJSON(w, http.StatusOK, s.checkConnectionHealth(r.Context(), *connection))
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
		// NAME THE ROLE. "assigned to an agent role" is true and
		// useless; the operator's next move has to be readable off the message.
		// the field is the ROW, so the refusal lands where the click was
		// rather than on a page nobody aimed at.
		if holder := agentRoleHolding(*s.cfg, tail); holder != "" {
			s.mu.Unlock()
			writeError(w, 409, "assigned to "+holder+" — change that assignment on Agents Overview, then remove this connection", "connections."+tail)
			return
		}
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
		err := s.saveMachineConfig(*s.cfg)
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
		writeError(w, http.StatusBadRequest, message, "connections."+id+".base_url")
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
		writeConnectionTestFailure(w, id, "model list", fmt.Sprintf("set address to %s and try again", discovered.BaseURL), tested.APIKey)
		return
	}
	// Test unlocks nothing and is not a failure without a model. It
	// checked reach and the list, which is all it can check until one is chosen.
	if strings.TrimSpace(updated.Model) == "" && len(discovered.Models) > 0 {
		writeConnectionTestFailure(w, id, "chosen model", "choose a listed model and try again", tested.APIKey)
		return
	}
	listed := modelListed(updated.Model, discovered.Models)
	if !listed {
		// the refusal names the field, the value and what is
		// wanted, and a server that answered with an empty list says THAT rather
		// than blaming the model -- the operator acme case, where Ollama answered
		// 200 with no models pulled.
		modelErr := modelRefusalMessage(updated.Model, discovered.BaseURL, discovered.Models)
		writeConnectionTestFailure(w, id, "chosen model", modelErr, tested.APIKey)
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
		writeConnectionTestFailure(w, id, "model answer", message, tested.APIKey)
		return
	}
	if strings.TrimSpace(answer.Content) == "" && strings.TrimSpace(answer.Reasoning) == "" && len(answer.ToolCalls) == 0 {
		writeConnectionTestFailure(w, id, "model answer", "server answers, but the model was asked and answered with nothing.", tested.APIKey)
		return
	}
	duration := max(int(time.Since(started).Milliseconds()), 1)
	if ok {
		s.releaseReachableConnection(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "passed", "connection_id": id, "duration_ms": duration, "message": fmt.Sprintf("Test passed in %d ms", duration)})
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
		s.noteSetup("test_answered", kind, failure, field)
		if tested.APIKey != "" {
			detail = strings.ReplaceAll(detail, tested.APIKey, "<api-key>")
		}
		detail = strings.Join(strings.Fields(detail), " ")
		if len(detail) > 2048 {
			detail = strings.ToValidUTF8(detail[:2048], "") + "…"
		}
		if errors.Is(err, context.DeadlineExceeded) {
			detail = fmt.Sprintf("the model did not answer in %d seconds", timeoutSeconds)
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "failed", "connection_id": id, "message": detail})
		return
	}
	if strings.TrimSpace(answer.Content) == "" && strings.TrimSpace(answer.Reasoning) == "" && len(answer.ToolCalls) == 0 {
		s.noteSetup("test_answered", kind, "other", "")
		writeJSON(w, http.StatusOK, map[string]any{"status": "failed", "connection_id": id, "message": "the model answered with nothing"})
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

func writeConnectionTestFailure(w http.ResponseWriter, id, step, message, apiKey string) {
	logConnectionTestFailure(step, message, apiKey)
	writeJSON(w, http.StatusOK, map[string]any{"status": "failed", "connection_id": id, "message": "Test failed — " + message})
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
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Query models failed for %s: %v (%s).", queried, err, keyState), "connections."+id+".model")
		return
	}
	models := make([]string, 0, len(catalog))
	defaults := map[string]config.ConnectionModel{}
	lookup := false
	window := 0
	var params map[string]any
	if body.CheckWindow && len(catalog) > 0 {
		if props, err := client.Props(ctx); err == nil {
			kind = "llama.cpp"
			window = availableSlotWindow(props)
			if len(catalog) == 1 {
				params = props.DefaultGenerationSettings.Params
			}
		}
	}
	for _, entry := range catalog {
		models = append(models, entry.ID)
		lookup = lookup || entry.OwnedBy == "library" || strings.EqualFold(entry.OwnedBy, "ollama")
		size := entry.ContextLength
		if window > 0 && (size <= 0 || window < size) {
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
	if connection.Measurement != nil && connection.Capabilities.Vision != "" {
		values["reads_images"] = connection.Capabilities.Vision == config.VisionReadsImages
		sources["reads_images"] = "Eval"
	}
	values["reasoning.max_tokens"] = defaults.Reasoning.MaxTokens
	sources["reasoning.max_tokens"] = "shipped default"
	// item 36j: reasoning kept between turns is offered where the server can reason and it
	// is off; accepting it is his Save. Whether an agent thinks is the agent's own switch
	// (item 2y0), offered on its page.
	// Eval's own decision that reasoning stays off is not contradicted
	evalOff := connection.Measurement != nil && connection.Measurement.Decision != nil && !connection.Measurement.Decision.Enabled
	if connection.Capabilities.CanSendReasoningBack() && !evalOff {
		if !connection.Reasoning.Preserve {
			values["reasoning.preserve"], sources["reasoning.preserve"] = true, "shipped default"
		}
	}
	window := 0
	if connection.Measurement != nil && connection.Measurement.ContextWindow > 0 {
		window = connection.Measurement.ContextWindow
	} else {
		window = serverContextWindow(r.Context(), connection)
	}
	// item 356: the measured runs at once is recommended where it differs from what he typed
	if connection.Measurement != nil && connection.Measurement.RunsAtOnce > 0 && connection.MaxConcurrent > 0 && connection.MaxConcurrent != connection.Measurement.RunsAtOnce {
		values["max_concurrent"], sources["max_concurrent"] = connection.Measurement.RunsAtOnce, "Eval"
	}
	if window > 0 {
		if ceiling, source := usableContextCeiling(connection.Capabilities); ceiling > 0 && source == "Eval size limit" {
			window = ceiling
			sources["context.n_ctx"] = "Eval"
		} else {
			sources["context.n_ctx"] = "server"
		}
		values["context.n_ctx"] = window
	}
	writeJSON(w, http.StatusOK, map[string]any{"values": values, "sources": sources, "message": "Recommended values are unsaved"})
}

// serverContextWindow is the window the server reports for the connection's model, 0 when it
// reports none; it never invents one.
func serverContextWindow(ctx context.Context, connection *config.Connection) int {
	check, cancel := context.WithTimeout(ctx, time.Duration(max(3, min(connection.RequestTimeoutS, 8)))*time.Second)
	defer cancel()
	if entries, err := llm.New(connection).ModelCatalog(check); err == nil {
		for _, entry := range entries {
			if entry.ContextLength > 0 && (strings.EqualFold(strings.TrimSpace(entry.ID), strings.TrimSpace(connection.Model)) || len(entries) == 1) {
				return entry.ContextLength
			}
		}
	}
	if props, err := llm.New(connection).Props(check); err == nil {
		return props.DefaultGenerationSettings.NCtx
	}
	return 0
}

func usableContextCeiling(caps config.Capabilities) (int, string) {
	window := caps.NCtx
	for _, finding := range caps.Findings {
		var ceiling int
		if strings.HasPrefix(finding, "usable ceiling:") && strings.HasSuffix(finding, "tokens set by Eval size limit") {
			if _, err := fmt.Sscanf(finding, "usable ceiling: %d tokens set by Eval size limit", &ceiling); err == nil && ceiling > 0 && (window == 0 || ceiling < window) {
				return ceiling, "Eval size limit"
			}
		}
	}
	if caps.ObservedByteLimit > 0 && hasFindingPrefix(caps.Findings, "usable ceiling:") {
		byteWindow := caps.ObservedByteLimit / 4
		if window == 0 || byteWindow < window {
			return byteWindow, "Eval size limit"
		}
	}
	if window > 0 {
		return window, "published window"
	}
	return 0, ""
}

func hasFindingPrefix(findings []string, prefix string) bool {
	for _, finding := range findings {
		if strings.HasPrefix(finding, prefix) {
			return true
		}
	}
	return false
}

func modelListed(configured string, listed []string) bool {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return false
	}
	if len(listed) == 1 {
		return true
	}
	wantBase := strings.TrimSuffix(strings.ToLower(filepath.Base(strings.ReplaceAll(configured, "\\", "/"))), filepath.Ext(configured))
	for _, candidate := range listed {
		if strings.EqualFold(strings.TrimSpace(candidate), configured) {
			return true
		}
		base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(candidate), "\\", "/"))
		stem := strings.TrimSuffix(strings.ToLower(base), filepath.Ext(base))
		if strings.EqualFold(base, filepath.Base(strings.ReplaceAll(configured, "\\", "/"))) || stem == wantBase {
			return true
		}
	}
	return false
}
func (s *Server) clearProbe(connectionID string, current *probeRun) bool {
	return s.connectionChecks.clearProbe(connectionID, current)
}

func failedProbeCapabilities(connection *config.Connection, err error) (config.Capabilities, []string) {
	caps := connection.Capabilities
	message := err.Error()
	detail := ""
	if friendly, ok := err.(interface {
		OperatorMessage() string
		Diagnostic() string
	}); ok {
		message, detail = friendly.OperatorMessage(), friendly.Diagnostic()
	}
	findings := []string{"probe failed: " + message}
	if detail != "" {
		findings = append(findings, "probe detail: "+detail)
	}
	caps.Findings = findings
	return caps, findings
}

// contextBackground implements the small Context surface while avoiding probe cancellation after the request returns.
type contextBackground struct{}

func (contextBackground) Deadline() (time.Time, bool) { return time.Time{}, false }
func (contextBackground) Done() <-chan struct{}       { return nil }
func (contextBackground) Err() error                  { return nil }
func (contextBackground) Value(any) any               { return nil }

func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	s.saveSettingsRequest(w, r, false)
}

func (s *Server) saveSettingsRequest(w http.ResponseWriter, r *http.Request, scopedPhone bool) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, s.ConfigSnapshot().Masked())
	case http.MethodPost:
		var patch map[string]any
		if !decode(w, r, &patch) {
			return
		}
		// Turning a broken boundary off cannot depend on that boundary. The browser
		// mutation token still protects this endpoint; only the exact off patch gets
		// this path, so no other protected setting rides along with it.
		if serviceIdentityDisableOnly(patch) {
			if s.serviceIdentityChangeBlocked() {
				writeError(w, http.StatusConflict, "service identity cannot change while a chat is running; stop or finish the chat first", "shell.service_account.enabled")
				return
			}
			masked, err := s.disableConfiguredServiceAccount(managedServiceAccount)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error(), "shell.service_account.enabled")
				return
			}
			writeJSON(w, http.StatusOK, masked)
			return
		}
		if !s.requireOperatorConfigRequest(w, r, patch) {
			return
		}
		if field := directNetworkPolicyField(patch); field != "" {
			writeError(w, http.StatusBadRequest, "apply the LAN policy through Settings > Security so Windows policy is verified before configuration is saved", field)
			return
		}
		if s.applyOperatorContextPatch(w, r, patch) {
			return
		}
		// NO VALUE CARRYING THE MASK SENTINEL REACHES THE CONFIGURATION.
		// The merge used to DELETE an api_key that equalled the sentinel exactly, which
		// is a silent drop: a value that merely contained it, or arrived by another path,
		// would have been stored as the operator's key. A refusal says what happened.
		if field, found := patchCarriesMaskedKey(patch); found {
			writeError(w, http.StatusBadRequest, "the API key field still holds the placeholder for a stored key; type the key to replace it, or leave it alone", field)
			return
		}
		if context, ok := patch["context"].(map[string]any); ok {
			for _, key := range []string{"soft_pct", "summary_pct"} {
				if value, present := context[key]; present {
					if fraction, valid := value.(float64); !valid || fraction <= 0 || fraction > 1 {
						writeError(w, http.StatusBadRequest, "Enter a percentage greater than 0 and at most 100", "context."+key)
						return
					}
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
			writeError(w, 400, err.Error(), "config")
			return
		}
		if _, changed := patch["agents"]; changed {
			if err := preserveAgentOwners(s.cfg.Agents, next.Agents); err != nil {
				s.mu.Unlock()
				writeError(w, http.StatusBadRequest, err.Error(), "agents")
				return
			}
		}
		if context, ok := patch["context"].(map[string]any); ok && context["summary_pct"] == .85 && next.Context.SoftPct == .75 {
			// The retired soft threshold used to identify the old default pair.
			// Migrate that half so an explicit 85% survives the next load.
			next.Context.SoftPct = config.Defaults("").Context.SoftPct
		}
		config.ApplyDefaults(&next)
		next.NormalizeAgentModels()
		if shell, ok := patch["shell"].(map[string]any); ok {
			if _, changed := shell["trusted_folders"]; changed {
				covered, err := normalizeTrustedFolders(&next, "settings", s.cfg.Shell.TrustedFolders)
				if err != nil {
					s.mu.Unlock()
					writeError(w, 400, err.Error(), "shell.trusted_folders")
					return
				}
				for _, parent := range covered {
					s.mu.Unlock()
					writeError(w, 409, "already allowed by "+parent, "shell.trusted_folders")
					return
				}
			}
		}
		if err := next.Validate(); err != nil {
			s.mu.Unlock()
			writeError(w, 400, configMessage(err), configField(err, next))
			return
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
			writeError(w, http.StatusBadRequest,
				fmt.Sprintf("%s: model is empty — Settings → Connections → %s → model, or Open setup guide", connection.Label, connection.Label),
				fmt.Sprintf("connections.%s.model", connection.ID))
			return
		}
		if scopedPhone {
			// Only a local save may migrate an inline credential to the vault.
			for _, connection := range next.Connections {
				if connection.APIKey != "" && connection.Credential == "" {
					s.mu.Unlock()
					writeError(w, http.StatusConflict, "save the connection on the PC before changing this setting", "config")
					return
				}
			}
		} else {
			if err := config.ResolveConnectionCredentials(&next, s.roots.Data); err != nil {
				s.mu.Unlock()
				writeError(w, 400, configMessage(err), configField(err, next))
				return
			}
		}
		workspacePath := next.Workspace
		if !filepath.IsAbs(workspacePath) {
			workspacePath = filepath.Join(s.roots.Profile, workspacePath)
		}
		workspaceRoot, err := filepath.Abs(workspacePath)
		if err != nil {
			s.mu.Unlock()
			writeError(w, 400, err.Error(), "workspace")
			return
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
				writeError(w, 500, err.Error(), "profiles")
				return
			}
		}
		if err := s.saveMachineConfig(next); err != nil {
			*s.cfg = previous
			if s.profiles != nil {
				_ = s.profiles.SaveActive()
			}
			s.mu.Unlock()
			writeError(w, 500, err.Error(), "config")
			return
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
				writeError(w, 500, err.Error(), "prompts/system.md")
				return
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
		if s.updater != nil {
			s.updater.ConfigChanged(context.Background())
		}
		writeJSON(w, 200, masked)
	default:
		method(w)
	}
}

// A settings patch may update the catalog or provision the first agent. Only
// the live catalog can establish an existing identity, including for a rename.
func preserveAgentOwners(current, next []config.Agent) error {
	byName := make(map[string]string, len(current))
	byOwner := make(map[string]string, len(current))
	for _, agent := range current {
		name := config.AgentID(agent.Name)
		byName[name] = agent.OwnerID
		if agent.OwnerID != "" {
			byOwner[agent.OwnerID] = name
		}
	}
	seen := make(map[string]bool, len(next))
	for i := range next {
		a := &next[i]
		name := config.AgentID(a.Name)
		if prior, exists := byName[name]; exists {
			if a.OwnerID != "" && a.OwnerID != prior {
				return errors.New("the agent identity has changed; reload Settings")
			}
			a.OwnerID = prior
			seen[name] = true
		} else if a.OwnerID != "" {
			prior, exists := byOwner[a.OwnerID]
			if !exists || prior == "agent_b" {
				return errors.New("unknown or protected agent identity")
			}
			seen[prior] = true
		}
	}
	if len(seen) != len(current) {
		return errors.New("remove an agent through its deletion confirmation")
	}
	_, err := config.EnsureAgentOwnerIDs(next)
	return err
}

func clearLegacyLearnedLimits(caps *config.Capabilities) {
	evalEvidence := hasFindingPrefix(caps.Findings, "usable ceiling:")
	caps.ObservedMessageLimit = 0
	if evalEvidence {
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

func serviceIdentityDisableOnly(patch map[string]any) bool {
	if len(patch) != 1 {
		return false
	}
	shell, ok := patch["shell"].(map[string]any)
	if !ok || len(shell) != 1 {
		return false
	}
	service, ok := shell["service_account"].(map[string]any)
	if !ok || len(service) != 1 {
		return false
	}
	enabled, ok := service["enabled"].(bool)
	return ok && !enabled
}

// settingsConnector uses the browser's authenticated mutation route and the
// same validation and credential binding as an approved connector proposal.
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

// proposedConnectionValues is what the one action learned, offered as SOFT values
// the operator sees in the fields and can change before saving. and
// the window is read from what the server publishes -- vLLM's max_model_len
// on /v1/models, which the probe already fetches -- and where nothing publishes
// it the field says the value is unverified instead of presenting a guess as a
// measurement. Nothing here is written to configuration.
// proposedLabelFor answers the name a connection would have if it were
// named after what it serves. It is empty when the operator has named the connection
// himself, and when there is no model to name it after.
func proposedLabelFor(tested *config.Connection, models []string) string {
	if tested == nil {
		return ""
	}
	label := strings.TrimSpace(tested.Label)
	if label != "" && !strings.EqualFold(label, strings.TrimSpace(tested.ID)) {
		return ""
	}
	model := strings.TrimSpace(tested.Model)
	if model == "" || strings.EqualFold(model, "model") {
		model = strings.TrimSpace(onlyModel(models))
	}
	if model == "" || strings.EqualFold(model, "model") {
		return ""
	}
	// A llama.cpp model is a full GGUF path; the switcher already reduces one to its
	// basename ) and the label uses the same reduction rather than a
	// second one.
	model = strings.TrimSuffix(model, ".gguf")
	if index := strings.LastIndexAny(model, `/\`); index >= 0 {
		model = model[index+1:]
	}
	return strings.TrimSpace(model)
}

func (s *Server) proposedConnectionValues(ctx context.Context, tested *config.Connection, models []string) map[string]any {
	proposed := map[string]any{"model_selected": onlyModel(models), "context_source": "unverified"}
	// The catalog read is enrichment, not the answer: it is bounded to a few
	// seconds regardless of the connection request timeout, which defaults to 900,
	// so a server that does not serve this route cannot delay the one action.
	catalogCtx, cancel := context.WithTimeout(ctx, min(time.Duration(max(3, tested.RequestTimeoutS))*time.Second, 8*time.Second))
	defer cancel()
	published := 0
	if entries, err := llm.New(tested).ModelCatalog(catalogCtx); err == nil {
		for _, entry := range entries {
			if entry.ContextLength <= 0 {
				continue
			}
			if strings.TrimSpace(tested.Model) == "" || strings.EqualFold(strings.TrimSpace(entry.ID), strings.TrimSpace(tested.Model)) || len(entries) == 1 {
				published = entry.ContextLength
				break
			}
		}
	}
	window := published
	if window == 0 {
		window = tested.Capabilities.NCtx
		if window > 0 {
			proposed["context_source"] = "probed"
		}
	} else {
		proposed["context_source"] = "published"
	}
	if window > 0 {
		proposed["n_ctx"] = window
		proposed["reasoning_max_tokens"] = config.DefaultReasoningTokenCap
	}
	if efforts := tested.Capabilities.ValidEfforts; len(efforts) > 0 {
		proposed["valid_efforts"] = efforts
		if !slices.Contains(efforts, tested.Reasoning.Effort) {
			proposed["effort"] = efforts[len(efforts)/2]
		}
	}
	proposed["reasoning_enabled"] = tested.Capabilities.ReasoningControl != "" && tested.Capabilities.ReasoningControl != "none"
	// TEST NAMES THE CONNECTION WHEN THE OPERATOR HAS NOT. A connection
	// is born labelled with its own generated id — "server-2" identifies nothing, at
	// any width — and the one thing Test learns that would identify it is the model.
	// It arrives as a PROPOSED value through 2l1's path, which the operator can
	// accept or overwrite; a label he has touched is never replaced, whatever it
	// says, and that rule is enforced here and again in the browser.
	if label := proposedLabelFor(tested, models); label != "" {
		proposed["label"] = label
	}
	return proposed
}

// onlyModel is the first clause: a server offering exactly one model
// has that model selected. Anything else is left to the picker, which keeps the
// previous choice when it is still offered and otherwise stays empty.
func onlyModel(models []string) string {
	if len(models) == 1 {
		return strings.TrimSpace(models[0])
	}
	return ""
}

// modelRefusalMessage names the field, the value and what is wanted.
// a server that answered with an EMPTY list says that, rather than
// blaming the model name -- the operator acme case, where Ollama answered 200
// with no model pulled, and the old wording accused his model of not being served.
func modelRefusalMessage(model, baseURL string, models []string) string {
	model = strings.TrimSpace(model)
	switch {
	case len(models) == 0 && model == "":
		return "model is empty, and " + baseURL + " answered but listed no models at all. Pull or load a model on that server, or type the model name by hand."
	case len(models) == 0:
		return baseURL + " answered but listed no models at all, so " + strconv.Quote(model) + " cannot be confirmed. Pull or load a model on that server, or keep this name if the server accepts it."
	case model == "":
		return "model is empty — choose one of the " + strconv.Itoa(len(models)) + " models this server listed."
	default:
		return (&probe.ModelNotListedError{Model: model, Models: models}).OperatorMessage()
	}
}

// agentRoleHolding names each agent whose fresh chats use this connection.
func agentRoleHolding(cfg config.Config, connectionID string) string {
	var held []string
	for _, agent := range cfg.Agents {
		if connection, ok := cfg.AgentConnection(config.AgentID(agent.Name), "b"); ok && connection.ID == connectionID {
			held = append(held, agent.Name+"'s B role")
		}
	}
	return strings.Join(held, ", ")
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
