package config

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

type SamplingPair struct{ Thinking, Nonthinking Sampling }

func (s SamplingPair) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Thinking    Sampling `json:"thinking"`
		Nonthinking Sampling `json:"nonthinking"`
	}{s.Thinking, s.Nonthinking})
}
func (s *SamplingPair) UnmarshalJSON(data []byte) error {
	v := struct {
		Thinking    Sampling `json:"thinking"`
		Nonthinking Sampling `json:"nonthinking"`
	}{s.Thinking, s.Nonthinking}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	s.Thinking = v.Thinking
	s.Nonthinking = v.Nonthinking
	return nil
}

type Sampling struct {
	From            map[string]string `json:"from,omitempty"`
	Temperature     *float64          `json:"temperature"`
	TopP            *float64          `json:"top_p"`
	TopK            *int              `json:"top_k"`
	MinP            *float64          `json:"min_p"`
	PresencePenalty *float64          `json:"presence_penalty"`
	RepeatPenalty   *float64          `json:"repeat_penalty"`
}

// A null field uses the server default. Older builds also wrote zero for an unset top-p.
func (s *Sampling) UnmarshalJSON(data []byte) error {
	type plain Sampling
	// A Settings patch overlays the active model, sometimes one field at a time.
	v := plain(*s)
	v.From = maps.Clone(v.From)
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	if v.TopP != nil && *v.TopP == 0 {
		v.TopP = nil
	}
	*s = Sampling(v)
	return nil
}

func samplingValue[T int | float64](n T) *T { return &n }

type Reasoning struct {
	Control      string   `json:"control"`
	Enabled      bool     `json:"enabled"`
	Effort       string   `json:"effort"`
	ValidEfforts []string `json:"valid_efforts"`
	Preserve     bool     `json:"preserve"`
	MaxTokens    int      `json:"max_tokens,omitempty"`
}
type Context struct {
	Accounting        string `json:"accounting,omitempty"`
	NCtx              int    `json:"n_ctx"`
	ReserveOutput     int    `json:"-"` // Legacy in-memory field; never used as a setting.
	ReplyReserveLimit int    `json:"-"` // Run-local cap for a verified window.
	// AnswerCeilingSeconds bounds ONE answer, never a run or a chat:
	// the operator spent 672 seconds on a single turn that was then thrown away.
	// Zero means no ceiling, which is what every existing configuration says.
	AnswerCeilingSeconds int            `json:"answer_ceiling_seconds,omitempty"`
	Sizing               *ContextSizing `json:"sizing,omitempty"`
	// Item 36n. CompactAtPct is where this model's chat compacts at once, a share of the usable
	// context; zero is the installation's value. CompactWhenDonePct is the lower line past which a
	// chat compacts when a run ends as done: absent is DefaultCompactWhenDonePct, zero is off.
	CompactAtPct       float64  `json:"compact_at_pct,omitempty"`
	CompactWhenDonePct *float64 `json:"compact_when_done_pct,omitempty"`
}

// DefaultCompactWhenDonePct is the soft line for every model with no value of its own (operator,
// 2026-12-09 09:31). MinCompactPct and MaxCompactPct bound both lines.
const (
	DefaultCompactWhenDonePct = .65
	MinCompactPct             = .40
	MaxCompactPct             = .95
)

// CompactLine is the share of the usable context at which this model's chat compacts at once.
func (c Context) CompactLine(installation float64) float64 {
	if c.CompactAtPct > 0 {
		return c.CompactAtPct
	}
	return installation
}

// SoftLine is the share past which a chat compacts when a run ends as done; zero is off. It is
// never above the hard line.
func (c Context) SoftLine(hard float64) float64 {
	value := DefaultCompactWhenDonePct
	if c.CompactWhenDonePct != nil {
		value = *c.CompactWhenDonePct
	}
	if value <= 0 {
		return 0
	}
	return min(value, hard)
}

func (c Context) OutputReserve() int {
	reserve := ReserveOutputFor(c.NCtx)
	if c.ReplyReserveLimit > 0 {
		return min(reserve, c.ReplyReserveLimit)
	}
	return reserve
}

func (c Context) WithAvailableWindow(available int) Context {
	if available <= 0 {
		return c
	}
	if c.NCtx <= 0 || available < c.NCtx {
		c.NCtx = available
	}
	c.ReplyReserveLimit = min(c.OutputReserve(), max(1, c.NCtx/2))
	return c
}

// ContextSizing records the immutable install-time inputs used to choose the
// context passed to a locally installed llama-server.
type ContextSizing struct {
	WeightsBytes    int64  `json:"weights_bytes"`
	KVBytesPerToken uint64 `json:"kv_bytes_per_token"`
	AvailableBytes  uint64 `json:"available_bytes"`
	ReserveBytes    uint64 `json:"reserve_bytes"`
}
type Capabilities struct {
	Server             string   `json:"server"`
	Props              bool     `json:"props"`
	NCtx               int      `json:"n_ctx"`
	ParallelCapacity   int      `json:"parallel_capacity,omitempty"`
	Tokenize           bool     `json:"tokenize"`
	ApplyTemplate      bool     `json:"apply_template"`
	ApplyTemplateTools bool     `json:"apply_template_tools"`
	Streaming          bool     `json:"streaming"`
	ToolCalls          bool     `json:"tool_calls"`
	GrammarConstrained bool     `json:"grammar_constrained"`
	CachedTokens       bool     `json:"cached_tokens"`
	Timings            bool     `json:"timings"`
	PromptProgress     bool     `json:"prompt_progress"`
	DocumentInput      bool     `json:"document_input"`
	ImageInput         bool     `json:"image_input"`
	Images             bool     `json:"images"`
	Vision             string   `json:"vision"`
	ReasoningControl   string   `json:"reasoning_control"`
	ReasoningEmission  string   `json:"reasoning_emission,omitempty"`
	ValidEfforts       []string `json:"valid_efforts"`
	OverflowBehavior   string   `json:"overflow_behavior"`
	// Retired saved limits are ignored on load and never written. Explicit Eval
	// can still use byte evidence in memory to offer its unsaved recommendation.
	ObservedMessageLimit int      `json:"-"`
	ObservedByteLimit    int      `json:"-"`
	ProbedAt             string   `json:"probed_at"`
	Findings             []string `json:"findings"`
}

func (c Capabilities) ReportedParallelCapacity() int {
	if slices.Contains(c.Findings, "parallel capacity: measured") || slices.Contains(c.Findings, "parallel capacity: default") {
		return 0
	}
	return c.ParallelCapacity
}

const (
	VisionReadsImages       = "reads images"
	VisionAcceptsUnreadable = "accepts images but does not read them"
	VisionRejected          = "rejected"
)

type RunConfig struct {
	MaxWallClockSeconds int `json:"max_wall_clock_seconds"`
	CycleWindow         int `json:"cycle_window"`
	MaxConcurrent       int `json:"max_concurrent"`
	QueueDepth          int `json:"queue_depth"`
}

type Cron struct {
	MaxRunMinutes int `json:"max_run_minutes"`
}

const DefaultMaxWallClockSeconds = 6 * 60 * 60

type Approval struct {
	Mode string `json:"mode"`
}

type Deliver struct {
	Mode           string `json:"mode"`
	ExchangeFolder string `json:"exchange_folder"`
	initialized    bool
}

type OperatorFiles struct {
	LogRetentionDays int `json:"log_retention_days"`
}

type Notifications struct {
	DiscordCredential string `json:"discord_credential"`
	Desktop           bool   `json:"desktop"`
	DesktopNeedsYou   bool   `json:"desktop_needs_you"`
	DesktopFinished   bool   `json:"desktop_finished"`
	DesktopScheduled  bool   `json:"desktop_scheduled"`
	initialized       bool
}

func defaultNotifications() Notifications {
	return Notifications{DiscordCredential: "discord-webhook", Desktop: true, DesktopNeedsYou: true, DesktopFinished: true, DesktopScheduled: true, initialized: true}
}
func (n *Notifications) UnmarshalJSON(data []byte) error {
	type plain Notifications
	value := plain(defaultNotifications())
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*n = Notifications(value)
	n.initialized = true
	return nil
}

// Broker is the one config key. made it a key with a BUILT-IN
// default — broker.DefaultURL, written once in internal/broker — so a fresh install can
// pair a phone without anybody finding and typing an address. A url in the file still
// wins, for tests and for anyone running their own broker; the page neither shows nor
// edits it.
type Broker struct {
	URL string `json:"url"`
}

func defaultDeliver() Deliver {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("USERPROFILE")
	}
	return Deliver{Mode: DeliverModeBoth, ExchangeFolder: filepath.Join(home, "Agent_b"), initialized: true}
}

func (d *Deliver) UnmarshalJSON(data []byte) error {
	type plain Deliver
	value := plain(defaultDeliver())
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*d = Deliver(value)
	d.initialized = true
	return nil
}

const (
	CurrentConfigVersion = 15
	DefaultReserveOutput = 10240
	// MaxProposedReserveOutput caps what a probe proposes.
	MaxProposedReserveOutput = 32768
	ApprovalModeBoundaryOnly = "boundary-only"
	ApprovalModeMutating     = "mutating"
	ApprovalModeAll          = "all"
	ApprovalModeOff          = "off"
	DeliverModeChips         = "chips"
	DeliverModeFolder        = "folder"
	DeliverModeBoth          = "both"
)

type GlobalContext struct {
	SoftPct    float64 `json:"soft_pct"`
	SummaryPct float64 `json:"summary_pct"`
	Accounting string  `json:"accounting"`
}
type Memory struct {
	Enabled   bool   `json:"enabled"`
	Dir       string `json:"dir"`
	MaxTokens int    `json:"max_tokens"`
}
type Tools struct {
	ReadFile    ReadFileTool        `json:"read_file"`
	Attachments AttachmentTool      `json:"attachments"`
	ListDir     ListDirTool         `json:"list_dir"`
	Grep        GrepTool            `json:"grep"`
	Shell       ShellTool           `json:"shell"`
	Fetch       FetchTool           `json:"fetch"`
	WebSearch   WebSearchTool       `json:"web_search"`
	FindFiles   FindFilesTool       `json:"find_files"`
	Diagnostics map[string][]string `json:"diagnostics"`
}

type AttachmentTool struct {
	MaxBytes int64 `json:"max_bytes"`
	// a PDF has two routes and the branch order used to
	// choose. The operator chose: SIDECAR BY DEFAULT, inline only under this
	// many bytes and only where the connection can read a document natively.
	// Inline is higher fidelity and unbounded; a sidecar is bounded and lossy,
	// and the unbounded one is not what should happen by accident.
	InlineMaxBytes int64 `json:"inline_max_bytes"`
}

// InlineDocumentLimit is the threshold in bytes, with the stated default.
func (a AttachmentTool) InlineDocumentLimit() int64 {
	if a.InlineMaxBytes > 0 {
		return a.InlineMaxBytes
	}
	return 2 << 20
}

type ShellTool struct {
	OperatorCommands []string `json:"operator_commands"`
}
type ReadFileTool struct {
	DefaultLimit int `json:"default_limit"`
	MaxLimit     int `json:"max_limit"`
}
type ListDirTool struct {
	MaxEntries int      `json:"max_entries"`
	Ignore     []string `json:"ignore"`
}
type GrepTool struct {
	MaxMatches   int `json:"max_matches"`
	MaxLineChars int `json:"max_line_chars"`
}
type FindFilesTool struct {
	SkipRoots []string `json:"skip_roots"`
}
type FetchTool struct {
	TimeoutS     int      `json:"timeout_s"`
	MaxBytes     int64    `json:"max_bytes"`
	MaxRedirects int      `json:"max_redirects"`
	DefaultLimit int      `json:"default_limit"`
	MaxLimit     int      `json:"max_limit"`
	AllowDomains []string `json:"allow_domains"`
	DenyDomains  []string `json:"deny_domains"`
}
type WebSearchTool struct {
	Enabled              bool     `json:"enabled"`
	Engines              []string `json:"engines"`
	PerEngineTimeoutS    int      `json:"per_engine_timeout_s"`
	BenchDurationMinutes int      `json:"bench_duration_minutes"`
	initialized          bool
}

func (w *WebSearchTool) UnmarshalJSON(data []byte) error {
	type plain WebSearchTool
	var value plain
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*w = WebSearchTool(value)
	w.initialized = true
	return nil
}

type Shell struct {
	AskUntrustedOperator *bool `json:"ask_untrusted_operator,omitempty"`
	// QuickCheckUntrusted (item 34g, experimental, off by default) asks one
	// separate model call whether a command matches the person's own request
	// before the confirmation after outside content; only a clean "matches"
	// skips the card.
	QuickCheckUntrusted bool `json:"quick_check_untrusted,omitempty"`

	Command            []string `json:"command"`
	TimeoutS           int      `json:"timeout_s"`
	MaxTimeoutS        int      `json:"max_timeout_s"`
	MaxOutputLinesHead int      `json:"max_output_lines_head"`
	MaxOutputLinesTail int      `json:"max_output_lines_tail"`
	// OperatorContext is exposed to the UI but Save always persists it as false.
	OperatorContext                   bool                `json:"operator_context"`
	OperatorContextExpiresAt          string              `json:"-"`
	OperatorContextIdleTimeoutMinutes int                 `json:"operator_context_idle_timeout_minutes"`
	ServiceAccount                    ShellServiceAccount `json:"service_account"`
	AllowLocalNetwork                 bool                `json:"allow_local_network"`
	ConfirmedLocalSubnets             []string            `json:"confirmed_local_subnets"`
	AllowedModelRanges                []string            `json:"allowed_model_ranges"`
	Deny                              []string            `json:"deny"`
	TrustedFolders                    []TrustedFolder     `json:"trusted_folders"`
}

func (s Shell) ConfirmUntrustedOperator() bool {
	return s.AskUntrustedOperator == nil || *s.AskUntrustedOperator
}

type TrustedFolder struct {
	Path         string `json:"path"`
	AddedAt      string `json:"added_at"`
	Source       string `json:"source"`
	MappedPath   string `json:"mapped_path,omitempty"`
	MappedTarget string `json:"mapped_target,omitempty"`
}

type ShellServiceAccount struct {
	Enabled     bool   `json:"enabled"`
	Account     string `json:"account"`
	Domain      string `json:"domain"`
	initialized bool
}

func (s *ShellServiceAccount) UnmarshalJSON(data []byte) error {
	type plain ShellServiceAccount
	var value plain
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*s = ShellServiceAccount(value)
	s.initialized = true
	return nil
}

type Signing struct {
	Thumbprint   string `json:"thumbprint"`
	TimestampURL string `json:"timestamp_url"`
}
