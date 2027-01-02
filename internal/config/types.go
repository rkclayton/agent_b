package config

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

type Config struct {
	ConfigVersion   int                     `json:"config_version"`
	Listen          string                  `json:"listen"`
	Workspace       string                  `json:"workspace"`
	LogDir          string                  `json:"log_dir"`
	Connections     []Connection            `json:"connections"`
	Images          Images                  `json:"images"`
	Profiles        ProfileCatalog          `json:"profiles"`
	Services        map[string]Service      `json:"services"`
	Hooks           []Hook                  `json:"hooks"`
	Agents          []Agent                 `json:"agents"`
	Chat            Chat                    `json:"chat"`
	BackgroundColor string                  `json:"background_color"`
	Run             RunConfig               `json:"run"`
	Cron            Cron                    `json:"cron"`
	Approval        Approval                `json:"approval"`
	Credentials     CredentialApproval      `json:"credentials"`
	Context         GlobalContext           `json:"context"`
	Memory          Memory                  `json:"memory"`
	Tools           Tools                   `json:"tools"`
	Shell           Shell                   `json:"shell"`
	Deliver         Deliver                 `json:"deliver"`
	OperatorFiles   OperatorFiles           `json:"operator_files"`
	Notifications   Notifications           `json:"notifications"`
	Updates         Updates                 `json:"updates"`
	Telemetry       Telemetry               `json:"telemetry"`
	Skills          map[string]SkillSetting `json:"skills"`
	// ONE KEY. Empty is off and nothing dials; a URL is the broker this
	// AgentB reaches its phone through. Everything else about the broker — the
	// identity, the pairing, the device — is state, not configuration.
	Broker       Broker       `json:"broker,omitempty"`
	AgentNetwork AgentNetwork `json:"agent_network"`
	LoadNotices  []string     `json:"-"`
}

type CredentialApproval struct {
	AskBeforeUse bool     `json:"ask_before_use"`
	IdleHours    *float64 `json:"idle_hours"`
}

func (c CredentialApproval) Hours() float64 {
	if c.IdleHours == nil {
		return 4
	}
	return *c.IdleHours
}

type Hook struct {
	Event    string `json:"event"`
	Tool     string `json:"tool,omitempty"`
	Command  string `json:"command"`
	TimeoutS int    `json:"timeout_s,omitempty"`
}

type Images struct {
	Connection string `json:"connection"`
	Model      string `json:"model"`
	// item 345: "comfyui" makes pictures with the ComfyUI workflow below;
	// empty uses an image-generating model connection.
	Provider string        `json:"provider,omitempty"`
	ComfyUI  ComfyUI       `json:"comfyui,omitempty"`
	Timings  []ImageTiming `json:"timings,omitempty"`
}

// ImageTiming stores the manually set limit or the five samples for one route.
type ImageTiming struct {
	Route    string   `json:"route,omitempty"`
	Series   int64    `json:"series,omitempty"`
	ManualMS int64    `json:"manual_ms,omitempty"`
	Samples  [5]int64 `json:"samples_ns,omitzero"`
	Count    int      `json:"count,omitempty"`
}

// ComfyUI is one private ComfyUI server and the API-format workflow it runs:
// the prompt goes into PromptNode's PromptField, pictures come from
// OutputNode, and ImageNode (a LoadImage node, optional) takes a picture to
// change. Every other input stays as the workflow has it.
type ComfyUI struct {
	URL         string `json:"url,omitempty"`
	Workflow    string `json:"workflow,omitempty"` // path to the API-format workflow JSON
	PromptNode  string `json:"prompt_node,omitempty"`
	PromptField string `json:"prompt_field,omitempty"`
	OutputNode  string `json:"output_node,omitempty"`
	ImageNode   string `json:"image_node,omitempty"`
	ImageField  string `json:"image_field,omitempty"`
}

type SkillSetting struct {
	Name          string `json:"-"`
	Enabled       bool   `json:"enabled"`
	Source        string `json:"source,omitempty"`
	LastRead      string `json:"last_read,omitempty"`
	CapturePaused bool   `json:"capture_paused,omitempty"`
}

// ProfileCatalog selects the operator-owned namespace. Connections and host
// settings remain shared; each named entry owns chats, agents and memory.
type ProfileCatalog struct {
	Active string   `json:"active"`
	Names  []string `json:"names"`
}

type Agent struct {
	ID              string   `json:"id,omitempty"`
	OwnerID         string   `json:"owner_id,omitempty"`
	Name            string   `json:"name"`
	PreviousNames   []string `json:"previous_names,omitempty"`
	Thinking        bool     `json:"-"` // retained only while reading legacy records
	legacyThinking  bool
	Effort          string                `json:"effort,omitempty"`
	B               string                `json:"b,omitempty"` // legacy primary binding
	ModelAssignment *AgentModelAssignment `json:"model_assignment,omitempty"`
	// Models are the models this agent is offered on (item 3bz); its default is always first.
	Models            []string                `json:"models,omitempty"`
	Toolset           []string                `json:"toolset"`
	ToolsetCustomized bool                    `json:"toolset_customized,omitempty"`
	Model             string                  `json:"model,omitempty"` // legacy model override
	Prompt            string                  `json:"prompt,omitempty"`
	Private           bool                    `json:"private,omitempty"`
	SkillsDisabled    bool                    `json:"skills_disabled,omitempty"`
	Skills            map[string]SkillSetting `json:"skills,omitempty"`
}

type AgentModelAssignment struct {
	ConnectionID string `json:"connection_id"`
	Model        string `json:"model,omitempty"` // retained override from older agent records
}

func (a *Agent) UnmarshalJSON(data []byte) error {
	type plain Agent
	var value struct {
		plain
		PromptAddendum string `json:"prompt_addendum"`
		LegacyThinking *bool  `json:"thinking"`
	}
	value.plain.Thinking = true
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*a = Agent(value.plain)
	if value.LegacyThinking != nil {
		a.Thinking = *value.LegacyThinking
		a.legacyThinking = true
	}
	if a.Prompt == "" {
		a.Prompt = value.PromptAddendum
	}
	return nil
}

// StableID preserves identity across a rename. Legacy records use their original slug.
func (a Agent) StableID() string {
	if a.ID != "" {
		return a.ID
	}
	return AgentID(a.Name)
}

var agentIDCleaner = regexp.MustCompile(`[^a-z0-9]+`)

func AgentID(name string) string {
	if strings.EqualFold(strings.TrimSpace(name), "agent_b") {
		return "agent_b"
	}
	id := agentIDCleaner.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-")
	return strings.Trim(id, "-")
}

// New tools append; every older tool keeps its relative position.
func FullToolset() []string {
	return []string{"read_file", "list_dir", "write_file", "edit_file", "search", "shell", "remember", "recall", "fetch_url", "web_search", "run_script", "call_service", "delegate", "cronjob", "image", "todo", "ask", "process", "code", "visualization", "ask_photo", "agent_skill", "ask_network", "screen_picture"}
}

// MergedSearchNames are the two tools `search` replaced. A configuration
// written before names them, and an agent whose toolset named them meant
// "this agent may search" - so they are read as `search` rather than rejected
// as unknown, which would have turned searching off without saying so.
var MergedSearchNames = map[string]bool{"search_text": true, "find_files": true}

// migrateToolset rewrites a pre-toolset in place, without changing what
// the agent is allowed to do.
func migrateToolset(toolset []string) []string {
	migrated := make([]string, 0, len(toolset))
	seen := map[string]bool{}
	for _, name := range toolset {
		if MergedSearchNames[name] {
			name = "search"
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		migrated = append(migrated, name)
	}
	return migrated
}

// Chat keeps the reader's profile-scoped transcript presentation.
type Chat struct {
	// TextSize accepts old named steps while loading; current saves use whole
	// pixels. any keeps profile overlays written by older releases readable.
	TextSize any `json:"text_size,omitempty"`
	// Typeface is either a shipped family or an installed Windows family. A
	// stored family may later disappear; the UI marks it missing and renders the
	// shipped default until the reader chooses another.
	Typeface       string `json:"typeface,omitempty"`
	TextColor      string `json:"text_color,omitempty"`
	ReadAloudVoice string `json:"read_aloud_voice,omitempty"`
	ReadAloudSpeed string `json:"read_aloud_speed,omitempty"`
}

var ChatTextColors = []string{"default", "white", "red", "orange", "yellow", "green", "cyan", "blue", "purple", "pink"}
var BackgroundColors = []string{"graphite", "black", "midnight", "deep-sea", "forest", "wine", "umber"}

func ChatTextPixels(value any) (int, bool) {
	switch typed := value.(type) {
	case nil:
		return 12, true
	case int:
		return typed, typed >= 9 && typed <= 32
	case float64:
		pixels := int(typed)
		return pixels, typed == float64(pixels) && pixels >= 9 && pixels <= 32
	case string:
		if typed == "" {
			return 12, true
		}
		pixels := map[string]int{"small": 11, "normal": 12, "large": 14, "larger": 16, "largest": 18}[typed]
		return pixels, pixels != 0
	default:
		return 0, false
	}
}

func allowed(value string, values []string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// Updates controls the one passive release check. AutoCheck defaults on even
// for older configuration files that predate this object; an explicit false is
// preserved by the custom unmarshaller.
// diagnostic telemetry. Three keys and no more.
//
// An empty Endpoint selects telemetry.DefaultEndpoint at runtime. Keeping the
// stored value empty preserves the distinction between the product default and
// an operator override without adding another configuration key.
type Telemetry struct {
	Enabled     bool   `json:"enabled"`
	Endpoint    string `json:"endpoint"`
	InstallID   string `json:"install_id"`
	initialized bool
}

func defaultTelemetry() Telemetry { return Telemetry{Enabled: true, initialized: true} }

func (t *Telemetry) UnmarshalJSON(data []byte) error {
	type plain Telemetry
	value := plain(defaultTelemetry())
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*t = Telemetry(value)
	t.initialized = true
	return nil
}

type Updates struct {
	AutoCheck   bool `json:"auto_check"`
	initialized bool
}

func defaultUpdates() Updates { return Updates{AutoCheck: true, initialized: true} }

func (u *Updates) UnmarshalJSON(data []byte) error {
	type plain Updates
	value := plain(defaultUpdates())
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*u = Updates(value)
	u.initialized = true
	return nil
}

type Connection struct {
	ID                   string            `json:"id"`
	Label                string            `json:"label"`
	BaseURL              string            `json:"base_url"`
	Protocol             string            `json:"protocol"`
	ExtractURL           string            `json:"extract_url"`
	AttachmentHandling   string            `json:"-"`
	ReadsImages          bool              `json:"-"`
	Model                string            `json:"model"`
	Fallback             string            `json:"fallback,omitempty"`
	AgentProfile         string            `json:"agent_profile,omitempty"`
	Credential           string            `json:"credential"`
	APIKey               string            `json:"api_key,omitempty"`
	RequestTimeoutS      int               `json:"request_timeout_s"`
	ProbeMode            string            `json:"probe_mode"`
	Sampling             SamplingPair      `json:"-"`
	Reasoning            Reasoning         `json:"-"`
	Context              Context           `json:"-"`
	SystemPromptOverride string            `json:"-"`
	Capabilities         Capabilities      `json:"-"`
	Measurement          *Measurement      `json:"-"`
	Models               []ConnectionModel `json:"-"`
	// MaxConcurrent overrides how many runs this server serves at once;
	// zero uses its reported capacity, then one. The global cap still applies.
	MaxConcurrent                   int    `json:"max_concurrent,omitempty"`
	StopWhenIdleMinutes             *int   `json:"stop_when_idle_minutes,omitempty"`
	StartCommand                    string `json:"start_command,omitempty"`
	StopCommand                     string `json:"stop_command,omitempty"`
	startCommandSet, stopCommandSet bool
	initialized                     bool
	exposeActive                    bool
	serverGroup                     string
}

// ConnectionModel holds every value whose truth depends on which model answers.
// The fields duplicated on Connection are the resolved active-model view used by
// the run loop; only this nested form is persisted.
type ConnectionModel struct {
	Model                string       `json:"model"`
	AttachmentHandling   string       `json:"attachment_handling"`
	ReadsImages          bool         `json:"reads_images"`
	Sampling             SamplingPair `json:"sampling"`
	Reasoning            Reasoning    `json:"reasoning"`
	Context              Context      `json:"context"`
	SystemPromptOverride string       `json:"system_prompt_override"`
	Capabilities         Capabilities `json:"capabilities"`
	Measurement          *Measurement `json:"measurement,omitempty"`
}

func (m *ConnectionModel) UnmarshalJSON(data []byte) error {
	type plain ConnectionModel
	value := plain(defaultConnectionModel(""))
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*m = ConnectionModel(value)
	return nil
}

// Measurement is the optional, bounded setup-wizard capability run. It is
// descriptive evidence, never a gate: an unmeasured connection remains usable.
type Measurement struct {
	Passed        int     `json:"passed"`
	Total         int     `json:"total"`
	BriefsRun     int     `json:"briefs_run"`
	ToolErrors    int     `json:"tool_errors"`
	ToolErrorRate float64 `json:"tool_error_rate"`
	Trials        int     `json:"trials"`
	Provenance    string  `json:"provenance"`
	MeasuredAt    string  `json:"measured_at"`
	DurationMS    int64   `json:"duration_ms"`
	CompletionMS  int64   `json:"completion_ms,omitempty"`
	Capped        bool    `json:"capped"`
	Stopped       bool    `json:"stopped,omitempty"`
	// the two arms the harness ran, the decision it
	// wrote from them, and the window the model will actually run with. A
	// measurement that only reported a pass count could not explain what it
	// changed, and the operator would be left reading a switch that moved by
	// itself.
	//
	// All of it is omitempty: every measurement recorded before this release is a
	// single arm with no decision, and it must keep rendering as what it was
	// rather than as a two-arm run with empty halves.
	ReasoningOn  *MeasurementArm    `json:"reasoning_on,omitempty"`
	ReasoningOff *MeasurementArm    `json:"reasoning_off,omitempty"`
	Decision     *ReasoningDecision `json:"decision,omitempty"`
	NCtx         int                `json:"n_ctx,omitempty"`
	WindowTokens int                `json:"window_tokens,omitempty"`
	// item 356: what the local model score recommends. RunsAtOnce is used when
	// runs at once is not typed; ContextWindow is the server's reported window, 0 when it
	// reports none. The grade it used to show is gone (rel-1.73.89); a saved one is
	// ignored.
	RunsAtOnce    int         `json:"runs_at_once,omitempty"`
	ContextWindow int         `json:"context_window,omitempty"`
	Score         *LocalScore `json:"score,omitempty"`
}

// LocalScore contains measurements from the local model score, not saved model settings.
type LocalScore struct {
	Formula     int     `json:"formula"`
	Value       int     `json:"value"`
	Speed       float64 `json:"speed"`
	FirstAnswer float64 `json:"first_answer"`
	Context     int     `json:"context"`
	Tools       int     `json:"tools"`
	Memory      float64 `json:"memory"`
}

type Service struct {
	Kind                string   `json:"kind,omitempty"`
	BaseURL             string   `json:"base_url"`
	Auth                string   `json:"auth"`
	AllowedMethods      []string `json:"allowed_methods"`
	AllowedHeaders      []string `json:"allowed_headers,omitempty"`
	TimeoutS            int      `json:"timeout_s"`
	MaxBodyKB           int      `json:"max_body_kb"`
	RequireConfirmation bool     `json:"require_confirmation"`
	// the one key a connector gains when it has imported an OpenAPI
	// document. Its presence is what makes the document the allow-list.
	OpenAPI *ServiceOpenAPI `json:"openapi,omitempty"`
}

// ServiceOpenAPI records the document a connector imported: where it came from, the
// snapshot kept under the user data root, that snapshot's SHA-256, and which
// operations the operator enabled on the approval card.
type ServiceOpenAPI struct {
	Source     string   `json:"source"`
	Snapshot   string   `json:"snapshot"`
	SHA256     string   `json:"sha256"`
	Operations []string `json:"operations"`
}

// CanSendReasoningBack is false only where Eval or a probe found the server returns no
// reasoning: there is nothing to keep between turns (item 36j).
func (c Capabilities) CanSendReasoningBack() bool {
	return c.ReasoningEmission != "none"
}

func DefaultSampling() SamplingPair {
	return SamplingPair{
		Thinking:    Sampling{Temperature: samplingValue(.6), TopP: samplingValue(.95), TopK: samplingValue(20), MinP: samplingValue(0.0), PresencePenalty: samplingValue(0.0), RepeatPenalty: samplingValue(1.0)},
		Nonthinking: Sampling{Temperature: samplingValue(.7), TopP: samplingValue(.8), TopK: samplingValue(20), MinP: samplingValue(0.0), PresencePenalty: samplingValue(1.5), RepeatPenalty: samplingValue(1.0)},
	}
}

func defaultConnection() Connection {
	return Connection{
		Protocol:           ProtocolChatCompletions,
		RequestTimeoutS:    900,
		ProbeMode:          "full",
		AttachmentHandling: "auto",
		Reasoning:          Reasoning{Control: "auto", Enabled: true, Effort: "medium", ValidEfforts: []string{}},
		Context:            Context{ReserveOutput: DefaultReserveOutput},
		Capabilities:       Capabilities{ValidEfforts: []string{}, Findings: []string{}},
		initialized:        true,
	}
}

const (
	ProtocolChatCompletions   = "chat-completions"
	ProtocolAnthropicMessages = "anthropic-messages"
	ProtocolOpenAIResponses   = "openai-responses"
)

// ProtocolForAddress recognizes only provider-owned API hosts. Gateways stay
// compatible with the existing chat-completions wire contract.
func ProtocolForAddress(address string) string {
	parsed, err := url.Parse(strings.TrimSpace(address))
	if err != nil {
		return ProtocolChatCompletions
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "api.anthropic.com":
		return ProtocolAnthropicMessages
	case "api.openai.com":
		return ProtocolOpenAIResponses
	default:
		return ProtocolChatCompletions
	}
}

func defaultConnectionModel(model string) ConnectionModel {
	value := defaultConnection()
	return ConnectionModel{Model: model, AttachmentHandling: value.AttachmentHandling, ReadsImages: value.ReadsImages, Sampling: value.Sampling, Reasoning: value.Reasoning, Context: value.Context, Capabilities: value.Capabilities}
}

// NewConnectionModel returns the shipped settings for a model, enriched only
// with context metadata the server published.
//
// Item 36j: a model added from this release on keeps its reasoning between turns. The
// decode default (defaultConnectionModel) is unchanged, so a stored model is never
// changed by it.
func NewConnectionModel(model string, publishedContext int) ConnectionModel {
	value := defaultConnectionModel(model)
	value.Reasoning.Preserve = true
	if publishedContext > 0 {
		value.Context.NCtx = publishedContext
		value.Context.ReserveOutput = ReserveOutputFor(publishedContext)
		value.Capabilities.NCtx = publishedContext
	}
	return value
}

func (p Connection) NativeImageInput() bool {
	return p.ReadsImages && p.AttachmentHandling != "extract"
}

func (p Connection) NativeDocumentInput() bool {
	// 2wb: the probe advises; a PDF goes as a document unless he chose extract.
	return p.AttachmentHandling != "extract"
}

func (p *Connection) UnmarshalJSON(data []byte) error {
	type plain Connection
	value := plain(defaultConnection())
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	var stored map[string]json.RawMessage
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	var nested struct {
		Models []ConnectionModel `json:"models"`
	}
	if err := json.Unmarshal(data, &nested); err != nil {
		return err
	}
	legacy := defaultConnectionModel(value.Model)
	for _, candidate := range nested.Models {
		if candidate.Model == value.Model {
			legacy = candidate
			break
		}
	}
	type plainModel ConnectionModel
	legacyOverlay := plainModel(legacy)
	if err := json.Unmarshal(data, &legacyOverlay); err != nil {
		return err
	}
	legacy = ConnectionModel(legacyOverlay)
	if _, present := stored["reads_images"]; !present && len(nested.Models) == 0 {
		legacy.ReadsImages = legacy.Capabilities.ProbedAt == "" || legacy.Capabilities.Vision == VisionReadsImages
	}
	value.Models = nested.Models
	*p = Connection(value)
	legacyPresent := false
	for _, key := range []string{"attachment_handling", "reads_images", "sampling", "reasoning", "context", "system_prompt_override", "capabilities", "measurement"} {
		if _, present := stored[key]; present {
			legacyPresent = true
			break
		}
	}
	if len(p.Models) == 0 && ModelChosen(p.Model) {
		legacy.Model = p.Model
		p.Models = []ConnectionModel{legacy}
	} else if legacyPresent && ModelChosen(p.Model) {
		legacy.Model = p.Model
		found := false
		for index := range p.Models {
			if p.Models[index].Model == p.Model {
				p.Models[index], found = legacy, true
				break
			}
		}
		if !found {
			p.Models = append(p.Models, legacy)
		}
	}
	p.loadActiveModel(legacy)
	p.initialized = true
	return nil
}

func (p Connection) activeModel() ConnectionModel {
	for _, model := range p.Models {
		if model.Model == p.Model {
			return model
		}
	}
	return defaultConnectionModel(p.Model)
}

func (p *Connection) loadActiveModel(fallback ConnectionModel) {
	model := fallback
	for _, candidate := range p.Models {
		if candidate.Model == p.Model {
			model = candidate
			break
		}
	}
	p.AttachmentHandling, p.ReadsImages = model.AttachmentHandling, model.ReadsImages
	p.Sampling, p.Reasoning, p.Context = model.Sampling, model.Reasoning, model.Context
	p.SystemPromptOverride, p.Capabilities, p.Measurement = model.SystemPromptOverride, model.Capabilities, model.Measurement
}

// StoreActiveModel commits the resolved view before a connection is copied or
// saved. It updates one bounded entry and never walks any other collection.
func (p *Connection) StoreActiveModel() {
	if !ModelChosen(p.Model) {
		return
	}
	model := ConnectionModel{Model: p.Model, AttachmentHandling: p.AttachmentHandling, ReadsImages: p.ReadsImages, Sampling: p.Sampling, Reasoning: p.Reasoning, Context: p.Context, SystemPromptOverride: p.SystemPromptOverride, Capabilities: p.Capabilities, Measurement: p.Measurement}
	for index := range p.Models {
		if p.Models[index].Model == p.Model {
			p.Models[index] = model
			return
		}
	}
	p.Models = append(p.Models, model)
}

// SelectModel preserves the old model and resolves or creates the selected one.
func (p *Connection) SelectModel(model string, publishedContext int) {
	oldModel := p.Model
	p.StoreActiveModel()
	p.Model = model
	for _, candidate := range p.Models {
		if candidate.Model == model {
			p.loadActiveModel(candidate)
			return
		}
	}
	if !ModelChosen(oldModel) {
		for index := range p.Models {
			if p.Models[index].Model == oldModel {
				p.Models[index].Model = model
				p.loadActiveModel(p.Models[index])
				return
			}
		}
	}
	next := NewConnectionModel(model, publishedContext)
	p.Models = append(p.Models, next)
	p.loadActiveModel(next)
}

func (p Connection) MarshalJSON() ([]byte, error) {
	// A marshal is a read: the active model goes into a copy of Models, never
	// into the array the connection it was copied from still shares.
	copy := p
	copy.Models = append([]ConnectionModel(nil), p.Models...)
	copy.StoreActiveModel()
	type plain Connection
	data, err := json.Marshal(struct {
		plain
		Models []ConnectionModel `json:"models"`
	}{plain(copy), copy.Models})
	if err != nil || !p.exposeActive {
		return data, err
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	active, err := json.Marshal(copy.activeModel())
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := json.Unmarshal(active, &fields); err != nil {
		return nil, err
	}
	for key, value := range fields {
		if key != "model" {
			document[key] = value
		}
	}
	if p.serverGroup != "" {
		document["server_group"] = p.serverGroup
	}
	document["local_server"] = LocalServerAddress(p.BaseURL)
	document["start_command_set"], document["stop_command_set"] = p.startCommandSet, p.stopCommandSet
	return json.Marshal(document)
}
