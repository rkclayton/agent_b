package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"harness/internal/broker"
	"harness/internal/credential"
	"harness/internal/hostplatform"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

func Defaults(workspace string) Config {
	if workspace == "" {
		workspace = "./workspace"
	}
	abs, _ := filepath.Abs(workspace)
	connection := defaultConnection()
	// no placeholder that reads as a value. A connection with no
	// model chosen has an empty model, and ConnectionSetupReason says exactly
	// that. The literal "model" default reached save and was refused elsewhere,
	// with wording the operator could not act on.
	connection.ID, connection.Label, connection.BaseURL, connection.Model = "local", "Local", "http://127.0.0.1:8080", ""
	// item 36j: a connection made from this release on keeps the model's reasoning between
	// turns; an existing one is only offered it (it decodes with defaultConnection)
	connection.Reasoning.Preserve = true
	return Config{
		BackgroundColor: "graphite",
		ConfigVersion:   CurrentConfigVersion,
		Listen:          "127.0.0.1:8790", Workspace: abs, LogDir: "logs",
		Connections: []Connection{connection}, Agents: []Agent{{OwnerID: NewAgentOwnerID(), Name: "agent_b", Toolset: FullToolset(), Thinking: true}},
		Services: map[string]Service{}, Hooks: []Hook{},
		Run: RunConfig{CycleWindow: 5, MaxConcurrent: 4}, Cron: Cron{MaxRunMinutes: 20}, Approval: Approval{Mode: ApprovalModeBoundaryOnly}, Context: GlobalContext{SoftPct: .80, SummaryPct: .90, Accounting: "auto"}, Memory: Memory{Enabled: true, Dir: "memory", MaxTokens: DefaultMemoryMaxTokens}, Deliver: defaultDeliver(), OperatorFiles: OperatorFiles{LogRetentionDays: 30}, Notifications: defaultNotifications(), Updates: defaultUpdates(), Telemetry: defaultTelemetry(),
		Tools:   Tools{ReadFile: ReadFileTool{DefaultLimit: 16 << 10, MaxLimit: 64 << 10}, Attachments: AttachmentTool{MaxBytes: 256 << 20, InlineMaxBytes: 2 << 20}, ListDir: ListDirTool{MaxEntries: 300, Ignore: []string{".git", "node_modules", "__pycache__", "vendor", "bin", "obj", "dist", ".venv"}}, Grep: GrepTool{MaxMatches: 50, MaxLineChars: 200}, Fetch: FetchTool{TimeoutS: 20, MaxBytes: 2 << 20, MaxRedirects: 5, DefaultLimit: 32 << 10, MaxLimit: 256 << 10, AllowDomains: []string{}, DenyDomains: []string{}}, WebSearch: WebSearchTool{Enabled: true, Engines: []string{"duckduckgo_html", "duckduckgo_lite", "bing", "brave", "wikipedia", "github", "hacker_news", "arxiv", "stackexchange", "pkg_go_dev", "npm", "mdn", "microsoft_learn"}, PerEngineTimeoutS: 8, BenchDurationMinutes: 30, initialized: true}, FindFiles: FindFilesTool{SkipRoots: []string{"Windows", "$Recycle.Bin", "System Volume Information", `ProgramData\Microsoft\Windows Defender*`, `Program Files\Windows Defender*`}}, Diagnostics: map[string][]string{".go": {"gopls"}, ".ts": {"typescript-language-server", "--stdio"}, ".tsx": {"typescript-language-server", "--stdio"}, ".js": {"typescript-language-server", "--stdio"}, ".jsx": {"typescript-language-server", "--stdio"}, ".py": {"pyright-langserver", "--stdio"}, ".cs": {"OmniSharp", "-lsp"}, ".rs": {"rust-analyzer"}}},
		Shell:   Shell{Command: hostplatform.DefaultCommand(), TimeoutS: defaultCommandTimeoutS, MaxTimeoutS: defaultCommandMaxTimeoutS, MaxOutputLinesHead: 60, MaxOutputLinesTail: 40, Deny: []string{"rm -rf /", "format ", "diskpart", "shutdown", "Remove-Item -Recurse -Force C:\\"}},
		Signing: Signing{TimestampURL: "http://timestamp.digicert.com"},
	}
}

// UpgradeAgentToolsets also applies after a saved profile replaces the machine agents.
func UpgradeAgentToolsets(agents []Agent) {
	legacyFull := FullToolset()[:12]
	previousFull := FullToolset()[:13]
	priorCurrent := FullToolset()[:14]
	beforeTodoAsk := FullToolset()[:15]
	beforeProcess := FullToolset()[:17]
	beforeCode := FullToolset()[:18]
	beforeVisualization := FullToolset()[:19]
	beforePhoto := FullToolset()[:20]
	beforeAgentSkill := FullToolset()[:21]
	for index := range agents {
		agent := &agents[index]
		// Item 30d removed persistent PowerShell: a toolset that named it drops it.
		agent.Toolset = slices.DeleteFunc(agent.Toolset, func(name string) bool { return name == "powershell_session" })
		if agent.ToolsetCustomized {
			continue
		}
		for _, previous := range [][]string{legacyFull, previousFull, priorCurrent, beforeTodoAsk, beforeProcess, beforeCode, beforeVisualization, beforePhoto, beforeAgentSkill} {
			if sameToolNames(agent.Toolset, previous) {
				agent.Toolset = FullToolset()
				break
			}
		}
	}
}

func applyDefaults(c *Config) {
	if !allowed(c.BackgroundColor, BackgroundColors) {
		c.BackgroundColor = "graphite"
	}
	d := Defaults(c.Workspace)
	UpgradeAgentToolsets(c.Agents)
	c.Hooks = slices.DeleteFunc(c.Hooks, func(hook Hook) bool { return hook.Tool == "powershell_session" })
	if c.ConfigVersion == 0 {
		c.ConfigVersion = CurrentConfigVersion
	}
	if c.Listen == "" {
		c.Listen = d.Listen
	}
	if c.LogDir == "" {
		c.LogDir = d.LogDir
	}
	if c.Workspace == "" {
		c.Workspace = d.Workspace
	}
	if c.Run.MaxConcurrent == 0 {
		c.Run.MaxConcurrent = d.Run.MaxConcurrent
	}
	if c.Cron.MaxRunMinutes == 0 {
		c.Cron.MaxRunMinutes = d.Cron.MaxRunMinutes
	}
	if c.Approval.Mode == "" {
		c.Approval = d.Approval
	}
	// a config still holding the old defaults moves to the new ones;
	// any other value is the user's and stays.
	if c.Context.SoftPct == .75 && c.Context.SummaryPct == .85 {
		c.Context.SoftPct, c.Context.SummaryPct = d.Context.SoftPct, d.Context.SummaryPct
	}
	if c.Context.SoftPct == 0 {
		c.Context.SoftPct = d.Context.SoftPct
	}
	if c.Context.SummaryPct == 0 {
		c.Context.SummaryPct = d.Context.SummaryPct
	}
	if c.Context.Accounting == "" {
		c.Context.Accounting = d.Context.Accounting
	}
	if c.Memory.Dir == "" {
		c.Memory = d.Memory
	}
	if c.Services == nil {
		c.Services = map[string]Service{}
	}
	// Setup treats an explicitly empty connection catalog as an array. Keep
	// that public JSON shape stable even when a PowerShell JSON round trip or
	// an older config represented the empty list as null.
	if c.Connections == nil {
		c.Connections = []Connection{}
	}
	if c.Agents == nil {
		c.Agents = []Agent{}
	}
	if !c.Updates.initialized {
		c.Updates = d.Updates
	}
	if !c.Telemetry.initialized {
		c.Telemetry = d.Telemetry
	}
	if !c.Deliver.initialized {
		c.Deliver = d.Deliver
	}
	if c.OperatorFiles.LogRetentionDays == 0 {
		c.OperatorFiles.LogRetentionDays = d.OperatorFiles.LogRetentionDays
	}
	if !c.Notifications.initialized {
		c.Notifications = d.Notifications
	}
	if c.Notifications.DiscordCredential == "" {
		c.Notifications.DiscordCredential = d.Notifications.DiscordCredential
	}
	if c.Tools.ReadFile.DefaultLimit == 0 {
		c.Tools = d.Tools
	} else if c.Tools.Fetch.TimeoutS == 0 {
		c.Tools.Fetch = d.Tools.Fetch
	}
	if c.Tools.Attachments.MaxBytes == 0 {
		c.Tools.Attachments = d.Tools.Attachments
	}
	if c.Tools.Fetch.DenyDomains == nil {
		c.Tools.Fetch.DenyDomains = append([]string(nil), d.Tools.Fetch.DenyDomains...)
	}
	if !c.Tools.WebSearch.initialized {
		c.Tools.WebSearch = d.Tools.WebSearch
	}
	if c.Tools.FindFiles.SkipRoots == nil {
		c.Tools.FindFiles.SkipRoots = append([]string(nil), d.Tools.FindFiles.SkipRoots...)
	}
	if c.Tools.Diagnostics == nil {
		c.Tools.Diagnostics = d.Tools.Diagnostics
	}
	if len(c.Shell.Command) == 0 {
		askUntrustedOperator := c.Shell.AskUntrustedOperator
		c.Shell = d.Shell
		c.Shell.AskUntrustedOperator = askUntrustedOperator
	}
	if c.Signing.TimestampURL == "" {
		c.Signing.TimestampURL = d.Signing.TimestampURL
	}
	if strings.TrimSpace(c.Broker.URL) == "" {
		c.Broker.URL = broker.DefaultURL
	}
	for i := range c.Connections {
		p := &c.Connections[i]
		pd := d.Connections[0]
		if !p.initialized {
			if p.RequestTimeoutS == 0 {
				p.RequestTimeoutS = pd.RequestTimeoutS
			}
			if p.ProbeMode == "" {
				p.ProbeMode = pd.ProbeMode
			}
			if p.Context.ReserveOutput == 0 {
				p.Context.ReserveOutput = pd.Context.ReserveOutput
			}
			if p.Reasoning.Control == "" {
				p.Reasoning = pd.Reasoning
			}
			p.initialized = true
		}
		if p.Label == "" {
			p.Label = p.ID
		}
		if p.Capabilities.ValidEfforts == nil {
			p.Capabilities.ValidEfforts = []string{}
		}
		if p.Capabilities.Findings == nil {
			p.Capabilities.Findings = []string{}
		}
		// Most connections are never evaluated. Give their runs the conservative
		// probe-mode-off assumptions without a timestamp or findings that would
		// falsely imply Eval ran.
		if p.Capabilities.ProbedAt == "" {
			if p.Capabilities.Server == "" {
				p.Capabilities.Server = "openai-compatible"
			}
			p.Capabilities.Streaming = true
			p.Capabilities.ToolCalls = true
			p.Capabilities.DocumentInput = true
			p.Capabilities.ImageInput = true
			p.Capabilities.Vision = VisionReadsImages
			if p.Capabilities.OverflowBehavior == "" {
				p.Capabilities.OverflowBehavior = "unknown"
			}
		}
	}
}

func sameToolNames(selected, previous []string) bool {
	if len(selected) != len(previous) {
		return false
	}
	for _, name := range previous {
		if !slices.Contains(selected, name) {
			return false
		}
	}
	return true
}

func ApplyDefaults(c *Config) { applyDefaults(c) }

func (c Config) ResolvedExchangeFolder() (string, error) {
	value := strings.TrimSpace(c.Deliver.ExchangeFolder)
	if value == "" {
		return "", fmt.Errorf("deliver.exchange_folder: required")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		lower := strings.ToLower(value)
		for {
			index := strings.Index(lower, "%userprofile%")
			if index < 0 {
				break
			}
			value = value[:index] + home + value[index+len("%USERPROFILE%"):]
			lower = strings.ToLower(value)
		}
	}
	value = os.ExpandEnv(value)
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("deliver.exchange_folder: must be an absolute path")
	}
	return filepath.Clean(value), nil
}

func contains(values []string, v string) bool {
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}

func (c Config) Masked() Config {
	out := c
	out.Connections = make([]Connection, len(c.Connections))
	copy(out.Connections, c.Connections)
	for i := range out.Connections {
		out.Connections[i].startCommandSet = out.Connections[i].StartCommand != ""
		out.Connections[i].stopCommandSet = out.Connections[i].StopCommand != ""
		out.Connections[i].StartCommand, out.Connections[i].StopCommand = "", ""
		out.Connections[i].exposeActive = true
		key := "none"
		if out.Connections[i].Credential != "" {
			key = "credential:" + out.Connections[i].Credential
		} else if out.Connections[i].APIKey != "" {
			key = "inline:" + out.Connections[i].APIKey
		}
		group := sha256.Sum256([]byte(strings.TrimSpace(out.Connections[i].BaseURL) + "\x00" + key))
		out.Connections[i].serverGroup = hex.EncodeToString(group[:12])
		if out.Connections[i].APIKey != "" {
			out.Connections[i].APIKey = "•••• set"
		}
	}
	return out
}

// LocalServerAddress does not resolve arbitrary DNS names into launch authority.
func LocalServerAddress(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	name, _ := os.Hostname()
	return host == "localhost" || (name != "" && strings.EqualFold(host, strings.TrimSuffix(name, ".")))
}

func (c Config) Connection(id string) (*Connection, bool) {
	for i := range c.Connections {
		if c.Connections[i].ID == id {
			connection := c.Connections[i]
			return &connection, true
		}
	}
	return nil, false
}

func (a Agent) ConnectionFor(_ string) string {
	if a.ModelAssignment != nil {
		return a.ModelAssignment.ConnectionID
	}
	return a.B
}

func (a *Agent) AssignModel(connectionID string) {
	a.ModelAssignment = &AgentModelAssignment{ConnectionID: connectionID}
	a.B, a.Model = "", ""
}

func (c Config) Agent(id string) (*Agent, bool) {
	if id == "agent-b" {
		id = "agent_b"
	}
	for i := range c.Agents {
		if c.Agents[i].StableID() == id {
			agent := c.Agents[i]
			agent.Toolset = append([]string(nil), agent.Toolset...)
			return &agent, true
		}
	}
	for i := range c.Agents {
		if c.Agents[i].B == id {
			agent := c.Agents[i]
			agent.Toolset = append([]string(nil), agent.Toolset...)
			return &agent, true
		}
	}
	return nil, false
}

const SkillsDisabledMessage = "Skills are off for this agent. Turn on Skills in Agents → Skills & Tools and try again."

func (c Config) AgentSkillsDisabled(id string) bool {
	if id == "" {
		id = c.DefaultAgentID()
	}
	agent, found := c.Agent(id)
	return found && agent.SkillsDisabled
}

// AgentConnection resolves the connection and model an agent uses for a role.
func (c Config) AgentConnection(id, role string) (*Connection, bool) {
	agent, ok := c.Agent(id)
	if !ok {
		return nil, false
	}
	assignment := c.agentModelAssignment(*agent)
	connection, ok := c.Connection(assignment.ConnectionID)
	if !ok {
		return nil, false
	}
	if model := strings.TrimSpace(assignment.Model); model != "" && model != connection.Model {
		connection.Models = append([]ConnectionModel(nil), connection.Models...)
		connection.SelectModel(model, 0)
	}
	return connection, true
}

func (c Config) agentModelAssignment(agent Agent) AgentModelAssignment {
	if agent.ModelAssignment != nil {
		return *agent.ModelAssignment
	}
	id := agent.B
	if id == "" {
		if connection, ok := c.ConnectionForProfile(agent.Name); ok {
			id = connection.ID
		}
	}
	if id == "" && len(c.Connections) > 0 {
		id = c.Connections[0].ID
	}
	if _, ok := c.Connection(id); !ok {
		return AgentModelAssignment{}
	}
	return AgentModelAssignment{ConnectionID: id, Model: strings.TrimSpace(agent.Model)}
}

// NormalizeAgentModels removes retired bindings and gives every agent a default model
// (item 3bz): one without a default takes the model it resolved to before and is offered
// on it. A default whose model is gone reads "no model" until one is picked. Retained
// chats have their own routes.
func (c *Config) NormalizeAgentModels() bool {
	changed := false
	for i := range c.Agents {
		if c.Agents[i].ModelAssignment == nil && len(c.Connections) > 0 {
			assignment := c.agentModelAssignment(c.Agents[i])
			c.Agents[i].ModelAssignment, changed = &assignment, true
		}
	}
	for i := range c.Connections {
		if c.Connections[i].Fallback != "" || c.Connections[i].AgentProfile != "" {
			c.Connections[i].Fallback, c.Connections[i].AgentProfile = "", ""
			changed = true
		}
	}
	for i := range c.Agents {
		agent := &c.Agents[i]
		if agent.B != "" || agent.Model != "" || agent.legacyThinking {
			agent.B, agent.Model, agent.legacyThinking = "", "", false
			changed = true
		}
		if agent.ModelAssignment == nil || len(c.Connections) == 0 {
			continue
		}
		models := []string{}
		if id := agent.ModelAssignment.ConnectionID; id != "" {
			if _, ok := c.Connection(id); ok {
				models = append(models, id)
			} else {
				agent.ModelAssignment, changed = &AgentModelAssignment{}, true
			}
		}
		for _, id := range agent.Models {
			if _, ok := c.Connection(id); ok && !slices.Contains(models, id) {
				models = append(models, id)
			}
		}
		if !slices.Equal(models, agent.Models) && (len(models) > 0 || len(agent.Models) > 0) {
			agent.Models, changed = models, true
		}
	}
	return changed
}

// SetAgentDefault makes connectionID the agent's default and offers it there; "" is "no model".
func (a *Agent) SetAgentDefault(connectionID string) {
	a.AssignModel(connectionID)
	if connectionID != "" && !slices.Contains(a.Models, connectionID) {
		a.Models = append([]string{connectionID}, a.Models...)
	}
}

// ConnectionForProfile returns the first connection that names the profile.
// An empty profile is the built-in agent_b default.
func (c Config) ConnectionForProfile(id string) (*Connection, bool) {
	id = AgentID(id)
	for i := range c.Connections {
		profile := AgentID(c.Connections[i].AgentProfile)
		if profile == "" {
			profile = "agent_b"
		}
		if profile == id {
			connection := c.Connections[i]
			return &connection, true
		}
	}
	return nil, false
}

// ProfileForConnection resolves the prompt/tool/memory profile of a connection.
func (c Config) ProfileForConnection(connectionID string) (*Agent, bool) {
	connection, ok := c.Connection(connectionID)
	if !ok {
		return nil, false
	}
	id := AgentID(connection.AgentProfile)
	if id != "" {
		if agent, found := c.Agent(id); found {
			return agent, true
		}
		return c.Agent("agent_b")
	}
	for i := range c.Agents {
		if c.Agents[i].B == connectionID {
			return c.Agent(c.Agents[i].StableID())
		}
	}
	for _, agent := range c.Agents {
		if agent.ConnectionFor("b") == connectionID {
			return c.Agent(agent.StableID())
		}
	}
	return c.Agent("agent_b")
}

func (c Config) DefaultAgentID() string {
	if len(c.Agents) == 0 {
		return ""
	}
	return c.Agents[0].StableID()
}

// ContextToolLimit scales only an automatic (shipped or blank) tool limit.
func ContextToolLimit(saved, shipped, window int) int {
	if saved > 0 && saved != shipped {
		return saved
	}
	if window <= 32768 {
		return shipped
	}
	whole, part := window/32768, window%32768
	maximum := int(^uint(0) >> 1)
	extra := shipped * part / 32768
	if whole > (maximum-extra)/shipped {
		return maximum
	}
	return shipped*whole + extra
}

// ReserveOutputFor is the output allowance a probe proposes for a connection
// whose window it has just learned. a fixed 10,240 tokens is 3.9%
// of a 262,144-token window, and the operator lost a 672-second answer to it. The
// relationship is one eighth of the window, never above MaxProposedReserveOutput, which also
// keeps it inside (e3)'s bound. Item 36s took away the 10,240 floor (operator 2026-12-09:
// "1 and 2 yes"): at 32,768 it kept 12,564 tokens for the conversation where one eighth keeps
// 18,093. DefaultReserveOutput is now only for a window not yet known.
func ReserveOutputFor(nCtx int) int {
	if nCtx <= 0 {
		return DefaultReserveOutput
	}
	return min(nCtx/8, MaxProposedReserveOutput)
}

// DefaultReasoningTokenCap is the visible default for a blank reasoning cap.
const DefaultReasoningTokenCap = 1024

// ThinkingLevels lists the thinking levels a chat on this connection can pick (item 3by):
// none without a thinking control; "off", then each level the model lists as an effort or,
// on a server that takes a thinking budget, every level.
func (c Connection) ThinkingLevels() []string {
	control := c.Reasoning.Control
	if control == "auto" {
		control = c.Capabilities.ReasoningControl
	}
	if control == "" || control == "none" {
		return nil
	}
	budget := slices.ContainsFunc(c.Capabilities.Findings, func(f string) bool { return strings.HasPrefix(f, "server reasoning budget: accepted") })
	levels := []string{"off"}
	for _, level := range []string{"low", "medium", "high"} {
		if budget || slices.Contains(c.Reasoning.ValidEfforts, level) || slices.Contains(c.Capabilities.ValidEfforts, level) {
			levels = append(levels, level)
		}
	}
	return levels
}

func (r Reasoning) TokenCap() int {
	if r.MaxTokens > 0 {
		return r.MaxTokens
	}
	return DefaultReasoningTokenCap
}

// MigrateConnectorCredentials is. Each `static_bearer:<ENV>` connector is
// moved into the credential store ONCE, on load: the variable is read, stored, bound to
// the connector's own origin, and READ BACK — and only then is the connector rewritten to
// `stored:<name>`. If the variable is empty, or the value does not read back, the
// connector is left unauthenticated with one line saying so. There is no fallback to the
// environment: a secret that lives in a variable any child process inherits is the thing
// this item removes, so leaving it there "just for now" would be the whole failure.
//
// It returns one notice per connector it changed, naming the connector and never the
// value. Running it again is silent, because there is nothing left to migrate.
func MigrateConnectorCredentials(cfg *Config, dataRoot string) []string {
	notices := []string{}
	if cfg == nil || len(cfg.Services) == 0 {
		return notices
	}
	vault := credential.NewVault(dataRoot)
	names := make([]string, 0, len(cfg.Services))
	for name := range cfg.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		service := cfg.Services[name]
		auth := strings.TrimSpace(service.Auth)
		if !strings.HasPrefix(auth, "static_bearer:") {
			continue
		}
		variable := strings.TrimSpace(strings.TrimPrefix(auth, "static_bearer:"))
		value := strings.TrimSpace(os.Getenv(variable))
		if value == "" {
			service.Auth = "none"
			cfg.Services[name] = service
			notices = append(notices, fmt.Sprintf("connector %q: %s is empty, so its credential could not be moved into the store and the connector is left unauthenticated", name, variable))
			continue
		}
		if !storedCredentialName.MatchString(name) {
			service.Auth = "none"
			cfg.Services[name] = service
			notices = append(notices, fmt.Sprintf("connector %q: its name cannot be a credential name, so it is left unauthenticated; add the credential in Settings and bind it", name))
			continue
		}
		origin, err := credential.NormalizeOrigin(service.BaseURL)
		if err != nil {
			service.Auth = "none"
			cfg.Services[name] = service
			notices = append(notices, fmt.Sprintf("connector %q: %v, so its credential was not moved and the connector is left unauthenticated", name, err))
			continue
		}
		if err := vault.Put(name, origin, "", value); err != nil {
			service.Auth = "none"
			cfg.Services[name] = service
			notices = append(notices, fmt.Sprintf("connector %q: its credential could not be stored (%v), so the connector is left unauthenticated", name, err))
			continue
		}
		// Put already reads the value back; this is the second half of (h)'s rule — the
		// connector is rewritten only after the store has answered with what was written.
		stored, _, err := vault.Secret(name)
		if err != nil || stored != value {
			_ = vault.Delete(name)
			service.Auth = "none"
			cfg.Services[name] = service
			notices = append(notices, fmt.Sprintf("connector %q: the stored credential did not verify, so the connector is left unauthenticated", name))
			continue
		}
		service.Auth = "stored:" + name
		cfg.Services[name] = service
		notices = append(notices, fmt.Sprintf("connector %q: its credential moved from %s into the credential store and is bound to %s", name, variable, origin))
	}
	return notices
}
