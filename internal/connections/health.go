package connections

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/probe"
)

// ONE TRUE STATE per connection, and the only source of every lamp
// and word — the Settings header, its form, the chat header and the chat's
// connection picker. Every lamp used to be derived from whether a Test EVER
// passed, so a server that was off read "ready" and one that was fine read amber.
//
// A check lists models and reads the window; it never sends a completion and never
// loads a model (the acme rule). It runs at start, on Save, every minute while
// the app is open, and a real request's outcome sets it too.
type Health struct {
	Lamp          string `json:"lamp"` // ready, amber, alarm, or "" while checking
	Word          string `json:"word"`
	Window        int    `json:"window,omitempty"`
	WindowAt      string `json:"window_verified_at,omitempty"`
	WindowCurrent bool   `json:"window_current"`
	// item 3de: the most the model itself supports, and the larger window an installed model
	// could be started with on this machine; 0 when the server does not say or there is none
	ModelMax      int  `json:"model_max,omitempty"`
	LargerWindow  int  `json:"larger_window,omitempty"`
	Effective     int  `json:"effective_window,omitempty"`
	OutputReserve int  `json:"output_reserve,omitempty"`
	SlotsChecked  bool `json:"slots_checked,omitempty"`
	ReportedSlots int  `json:"reported_slots,omitempty"`
	route         [sha256.Size]byte
}

const healthEvery = time.Minute

type availabilityState struct {
	route      [sha256.Size]byte
	at         time.Time
	revision   uint64
	waiting    chan struct{}
	lastAnswer uint64
	realResult bool
}

func (s *Checks) time() time.Time {
	if clock := s.Now; clock != nil {
		return clock()
	}
	return time.Now()
}

func (s *Checks) entry(c *config.Connection) *availabilityState {
	state := s
	if state.availability == nil {
		state.availability = make(map[string]*availabilityState)
	}
	route := healthRoute(c)
	entry := state.availability[c.ID]
	if entry == nil || entry.route != route {
		entry = &availabilityState{route: route}
		state.availability[c.ID] = entry
	}
	return entry
}

func (s *Checks) RealResult(id string, answered bool) {
	c, ok := s.Deps().Connection(id)
	if !ok {
		return
	}
	checks := s
	checks.availabilityMu.Lock()
	e := s.entry(c)
	e.at = s.time()
	e.revision++
	e.realResult = true
	e.lastAnswer = 0
	if answered {
		checks.answerOrder++
		e.lastAnswer = checks.answerOrder
	}
	health := checks.Current(id)
	if !answered {
		health.Lamp, health.Word = "alarm", "unreachable"
	} else if health.Lamp != "amber" {
		health.Lamp, health.Word = "ready", "ready"
	}
	s.set(id, health)
	checks.availabilityMu.Unlock()
}

// NewChatFallback selects a configured route that answered a real request.
// Listing models can update availability but cannot make a route the last answer.
func (s *Checks) NewChatFallback(preferred *config.Connection, candidates []config.Connection) string {
	if preferred == nil {
		return ""
	}
	s.availabilityMu.Lock()
	defer s.availabilityMu.Unlock()
	primary := s.availability[preferred.ID]
	unanswered := primary != nil && primary.route == healthRoute(preferred) && primary.realResult && primary.lastAnswer == 0
	if !unanswered && s.Current(preferred.ID).Lamp != "alarm" {
		return ""
	}
	var best uint64
	choice := ""
	for _, candidate := range candidates {
		state := s.availability[candidate.ID]
		if candidate.ID == preferred.ID || state == nil || state.lastAnswer <= best ||
			state.route != healthRoute(&candidate) || s.Current(candidate.ID).Lamp == "alarm" {
			continue
		}
		best, choice = state.lastAnswer, candidate.ID
	}
	return choice
}

// The shared result cannot overwrite a newer real request or an edited route.
func (s *Checks) Visible(ctx context.Context, c *config.Connection) (time.Duration, error) {
	checks := s
	checks.availabilityMu.Lock()
	entry := s.entry(c)
	if remaining := entry.at.Add(healthEvery).Sub(s.time()); remaining > 0 {
		checks.availabilityMu.Unlock()
		return remaining, nil
	}
	if pending := entry.waiting; pending != nil {
		checks.availabilityMu.Unlock()
		select {
		case <-pending:
			return s.Visible(ctx, c)
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	done := make(chan struct{})
	entry.waiting = done
	revision := entry.revision
	checks.availabilityMu.Unlock()
	probe, cancel := context.WithTimeout(ctx, time.Duration(max(5, min(c.RequestTimeoutS, 15)))*time.Second)
	models, err := llm.New(c).Models(probe)
	cancel()
	latest, ok := s.Deps().Connection(c.ID)
	checks.availabilityMu.Lock()
	defer checks.availabilityMu.Unlock()
	defer close(done)
	entry.waiting = nil
	if !ok || healthRoute(latest) != entry.route || checks.availability[c.ID] != entry {
		return healthEvery, nil
	}
	if entry.revision != revision {
		return max(0, entry.at.Add(healthEvery).Sub(s.time())), nil
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	health := checks.Current(c.ID)
	switch {
	case err != nil:
		health.Lamp, health.Word = "alarm", healthFailureWord(err)
	case strings.TrimSpace(c.Model) == "":
		health.Lamp, health.Word = "amber", "no model chosen"
	case !ModelListed(c.Model, models):
		health.Lamp, health.Word = "amber", "model not listed"
	case health.Window > 0 && c.Context.NCtx > health.Window:
		health.Lamp, health.Word = "amber", fmt.Sprintf("server allows only %d tokens", health.Window)
	default:
		health.Lamp, health.Word = "ready", "ready"
	}
	entry.at = s.time()
	s.set(c.ID, health)
	return healthEvery, nil
}

func (s *Checks) Check(ctx context.Context, connection config.Connection) Health {
	check, cancel := context.WithTimeout(ctx, time.Duration(max(5, min(connection.RequestTimeoutS, 15)))*time.Second)
	defer cancel()
	client := llm.New(&connection)
	catalog, err := client.ModelCatalog(check)
	models := make([]string, 0, len(catalog))
	for _, entry := range catalog {
		models = append(models, entry.ID)
	}
	selected := catalogModel(catalog, connection.Model)
	health := Health{Lamp: "ready", Word: "ready"}
	switch {
	case err != nil:
		health = Health{Lamp: "alarm", Word: healthFailureWord(err)}
	case strings.TrimSpace(connection.Model) == "":
		health = Health{Lamp: "amber", Word: "no model chosen"}
	case !ModelListed(connection.Model, models):
		health = Health{Lamp: "amber", Word: "model not listed"}
	}
	health.route = healthRoute(&connection)
	health.ModelMax = selected.ModelMax
	if larger := s.Deps().Larger; larger != nil {
		health.LargerWindow = larger(connection.ID)
	}
	previous := s.Current(connection.ID)
	if previous.route == health.route {
		health.Window, health.WindowAt = previous.Window, previous.WindowAt
	}
	// A slot limit applies to requests for the model this server actually lists.
	if err == nil && ModelListed(connection.Model, models) {
		available, props, checked := reportedLimit(check, client, catalog, connection.Model)
		if checked {
			health.SlotsChecked, health.ReportedSlots = true, max(0, props.TotalSlots)
		}
		if available > 0 {
			health.Window, health.WindowCurrent = available, true
			health.WindowAt = time.Now().UTC().Format(time.RFC3339)
		}
	}
	settings := connection.Context.WithAvailableWindow(health.Window)
	health.Effective, health.OutputReserve = settings.NCtx, settings.OutputReserve()
	if health.Window > 0 && connection.Context.NCtx > health.Window && health.Lamp == "ready" {
		health.Lamp, health.Word = "amber", fmt.Sprintf("server allows only %d tokens", health.Window)
	}
	s.set(connection.ID, health)
	return health
}

func AvailableSlotWindow(props llm.Props) int {
	if props.DefaultGenerationSettings.NCtx > 0 {
		return props.DefaultGenerationSettings.NCtx
	}
	if props.TotalSlots <= 1 {
		return max(0, props.NCtx)
	}
	return 0
}

func healthRoute(connection *config.Connection) [sha256.Size]byte {
	return sha256.Sum256([]byte(strings.Join([]string{connection.BaseURL, connection.Protocol, connection.Model, connection.APIKey}, "\x00")))
}

func (s *Checks) ReportedSlots(connection *config.Connection) (int, bool) {
	health := s.Current(connection.ID)
	return health.ReportedSlots, health.SlotsChecked && health.route == healthRoute(connection)
}

func (s *Checks) ReportedWindow(connection *config.Connection) int {
	health := s.Current(connection.ID)
	if health.route == healthRoute(connection) {
		return health.Window
	}
	return 0
}

func healthFailureWord(err error) string {
	var shape *llm.ResponseShapeError
	if errors.As(err, &shape) {
		switch {
		case shape.Status == 401 || shape.Status == 403:
			return "key refused"
		case shape.Status >= 500 && shape.Status != 501:
			return "unreachable"
		}
		return "not a model server"
	}
	return "unreachable"
}

// set stores a state and publishes it when it changed.
func (s *Checks) set(connectionID string, health Health) {
	health, changed, capacityChanged := s.store(connectionID, health)
	d := s.Deps()
	if changed && d.Bus != nil {
		d.Bus.Publish(events.New(events.ConnectionHealth, "", "", map[string]any{"connection_id": connectionID, "health": health}))
	}
	if capacityChanged && d.Scheduler != nil {
		d.Scheduler.RefreshCapacity()
	}
}

// ServerContextWindow is the window the server reports for the connection's model, 0 when it
// reports none; it never invents one.
func ServerContextWindow(ctx context.Context, connection *config.Connection) int {
	check, cancel := context.WithTimeout(ctx, time.Duration(max(3, min(connection.RequestTimeoutS, 8)))*time.Second)
	defer cancel()
	client := llm.New(connection)
	catalog, _ := client.ModelCatalog(check)
	limit, _, _ := reportedLimit(check, client, catalog, connection.Model)
	return limit
}

func catalogModel(catalog []llm.ModelEntry, model string) llm.ModelEntry {
	for _, entry := range catalog {
		if len(catalog) == 1 || strings.EqualFold(strings.TrimSpace(entry.ID), strings.TrimSpace(model)) {
			return entry
		}
	}
	return llm.ModelEntry{}
}

func reportedLimit(ctx context.Context, client *llm.Client, catalog []llm.ModelEntry, model string) (int, llm.Props, bool) {
	entry := catalogModel(catalog, model)
	if len(catalog) == 1 {
		model = ""
	} else if len(catalog) > 1 {
		if model == "" {
			return 0, llm.Props{}, false
		}
		if entry.ID != "" {
			model = entry.ID
		}
	}
	props, err := client.PropsForModel(ctx, model)
	if err == nil {
		if n := AvailableSlotWindow(props); n > 0 {
			return n, props, true
		}
	}
	return entry.ContextLength, props, err == nil
}

// UsableContextCeiling is the window a connection may actually use, and who says so.
// The finding the local model score wrote is older evidence than the published window
// and wins when it is smaller. It is called the local model score here and everywhere
// now; findings stored while it was named Eval still parse, because they are on disk.
const scoreCeilingSuffix = "tokens set by the local model score"
const legacyCeilingSuffix = "tokens set by Eval size limit"

func UsableContextCeiling(caps config.Capabilities) (int, string) {
	window := caps.NCtx
	for _, finding := range caps.Findings {
		if !strings.HasPrefix(finding, "usable ceiling:") {
			continue
		}
		if !strings.HasSuffix(finding, scoreCeilingSuffix) && !strings.HasSuffix(finding, legacyCeilingSuffix) {
			continue
		}
		var ceiling int
		if _, err := fmt.Sscanf(finding, "usable ceiling: %d", &ceiling); err == nil && ceiling > 0 && (window == 0 || ceiling < window) {
			return ceiling, "local model score"
		}
	}
	if caps.ObservedByteLimit > 0 && HasFindingPrefix(caps.Findings, "usable ceiling:") {
		byteWindow := caps.ObservedByteLimit / 4
		if window == 0 || byteWindow < window {
			return byteWindow, "local model score"
		}
	}
	if window > 0 {
		return window, "published window"
	}
	return 0, ""
}

func HasFindingPrefix(findings []string, prefix string) bool {
	for _, finding := range findings {
		if strings.HasPrefix(finding, prefix) {
			return true
		}
	}
	return false
}

func ModelListed(configured string, listed []string) bool {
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
func FailedProbeCapabilities(connection *config.Connection, err error) (config.Capabilities, []string) {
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

// ProposedValues is what the one action learned, offered as SOFT values
// the operator sees in the fields and can change before saving. and
// the window is read from what the server publishes -- vLLM's max_model_len
// on /v1/models, which the probe already fetches -- and where nothing publishes
// it the field says the value is unverified instead of presenting a guess as a
// measurement. Nothing here is written to configuration.
// ProposedLabel answers the name a connection would have if it were
// named after what it serves. It is empty when the operator has named the connection
// himself, and when there is no model to name it after.
func ProposedLabel(tested *config.Connection, models []string) string {
	if tested == nil {
		return ""
	}
	label := strings.TrimSpace(tested.Label)
	if label != "" && !strings.EqualFold(label, strings.TrimSpace(tested.ID)) {
		return ""
	}
	model := strings.TrimSpace(tested.Model)
	if model == "" || strings.EqualFold(model, "model") {
		model = strings.TrimSpace(OnlyModel(models))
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

func ProposedValues(ctx context.Context, tested *config.Connection, models []string) map[string]any {
	proposed := map[string]any{"model_selected": OnlyModel(models), "context_source": "unverified"}
	// The catalog read is enrichment, not the answer: it is bounded to a few
	// seconds regardless of the connection request timeout, which defaults to 900,
	// so a server that does not serve this route cannot delay the one action.
	catalogCtx, cancel := context.WithTimeout(ctx, min(time.Duration(max(3, tested.RequestTimeoutS))*time.Second, 8*time.Second))
	defer cancel()
	client := llm.New(tested)
	entries, _ := client.ModelCatalog(catalogCtx)
	published, _, _ := reportedLimit(catalogCtx, client, entries, tested.Model)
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
	if label := ProposedLabel(tested, models); label != "" {
		proposed["label"] = label
	}
	return proposed
}

// OnlyModel is the first clause: a server offering exactly one model
// has that model selected. Anything else is left to the picker, which keeps the
// previous choice when it is still offered and otherwise stays empty.
func OnlyModel(models []string) string {
	if len(models) == 1 {
		return strings.TrimSpace(models[0])
	}
	return ""
}

// ModelRefusal names the field, the value and what is wanted.
// a server that answered with an EMPTY list says that, rather than
// blaming the model name -- the operator acme case, where Ollama answered 200
// with no model pulled, and the old wording accused his model of not being served.
func ModelRefusal(model, baseURL string, models []string) string {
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
