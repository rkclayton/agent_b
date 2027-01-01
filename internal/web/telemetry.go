package web

import (
	"cmp"
	"context"
	"encoding/json"
	"io/fs"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"harness/internal/buildinfo"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/hostplatform"
	"harness/internal/recorder"
	"harness/internal/telemetry"
	"harness/internal/updater"
)

// off means off, and this file is where that is true or not.
//
// The switch does not filter. When telemetry is off there is NO SUBSCRIBER on
// the bus, so nothing is collected; the sender is not running, so nothing is
// batched; and the on-disk queue is deleted, so there is nothing to resume from.
// A test proves that by its absence — no subscriber, no queue directory, no
// batch handed to the transport — rather than by reading a flag back.
type telemetryState struct {
	sender                        *telemetry.Sender
	endpoint, installID, dataRoot string
	synthetic                     bool
	unsubscribe                   func()
	// stop ends the reader. The bus does NOT close a channel on unsubscribe --
	// it only removes it from the fan-out map -- so a goroutine ranging over it
	// waits forever and takes the caller of Close with it. That deadlock was
	// real and this is the fix, not a precaution.
	stop         chan struct{}
	done         chan struct{}
	listenerDone <-chan struct{}
}

type telemetryHost struct {
	mu    sync.Mutex
	state *telemetryState
	// Set during startup after the executable and data roots are resolved.
	liveAllowed bool
	// transport is a test seam. In the product it is nil and the sender posts.
	transport func(body []byte) error
	// shapeSent is the last settings.shape sent ).
	shapeSent string
}

// AllowInstalledTelemetry selects the production transport for an installed release.
func (s *Server) AllowInstalledTelemetry() { s.telemetry.liveAllowed = true }

func (s *Server) telemetryRoute(endpoint string) (allowed, synthetic bool) {
	if os.Getenv("AGENTB_FIXTURE_TELEMETRY") == "1" {
		return !fixtureTelemetryBlocked(endpoint), true
	}
	if s.telemetry.liveAllowed || s.telemetry.transport != nil {
		return true, false
	}
	return loopbackTelemetryEndpoint(endpoint), true
}

// applyTelemetry starts, stops or restarts collection to match the
// configuration. It is called at startup and whenever the switch or the
// endpoint changes.
func (s *Server) applyTelemetry(cfg config.Config) {
	s.telemetry.mu.Lock()
	defer s.telemetry.mu.Unlock()
	allowed, synthetic := s.telemetryRoute(cfg.Telemetry.Endpoint)
	if !cfg.Telemetry.Enabled || !allowed {
		s.stopTelemetryLocked()
		return
	}
	endpoint := cfg.Telemetry.Endpoint
	if endpoint == "" {
		endpoint = telemetry.DefaultEndpoint
	}
	root := s.profileRoot()
	if state := s.telemetry.state; state != nil && state.endpoint == endpoint && state.installID == cfg.Telemetry.InstallID && state.dataRoot == root && state.synthetic == synthetic {
		// Ordinary settings saves must not discard a pending startup or run batch.
		s.queueSettingsShapeLocked(state.sender, cfg)
		return
	}
	s.stopTelemetryLocked()
	var receipts sync.Map
	options := telemetry.Options{
		Endpoint:     endpoint,
		InstallID:    cfg.Telemetry.InstallID,
		AgentVersion: buildinfo.Current().Tag,
		DataRoot:     root,
		Synthetic:    synthetic,
		Delivered:    func(body []byte) { s.updateTelemetryDelivered(body, &receipts) },
	}
	if synthetic {
		options.DataRoot = ""
		// A test run says what it is even where a receiver counts, so a
		// misrouted fixture batch is never an install.
		options.Build = "debug"
		options.Client = &http.Client{
			Timeout:       30 * time.Second,
			Transport:     &http.Transport{},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	} else if s.telemetry.liveAllowed {
		// Only an installed release reaches this branch (installedTelemetryRun
		// stamped the build), and this repository's releases are direct
		// downloads, so a live batch says `direct` instead of arriving
		// unlabelled. A seam-transport test run is not liveAllowed and stays
		// unlabelled because nothing leaves it.
		options.Build = "direct"
	}
	if s.telemetry.transport != nil {
		forward := s.telemetry.transport
		options.Transport = func(_ context.Context, body []byte) error { return forward(body) }
	}
	sender := telemetry.New(options)
	if sender == nil {
		return
	}
	listenerContext, unsubscribe := context.WithCancel(context.Background())
	channel, listenerDone := s.bus.ListenWithDone(listenerContext, "telemetry")
	stop := make(chan struct{})
	done := make(chan struct{})
	outcomes := newOutcomeTracker()
	go func() {
		defer close(done)
		if !synthetic && updater.ReplayAttempts(s.roots.Data, func(kind, at string, data map[string]any, ack func()) bool {
			// Keep the install count and its detailed result separate. Only delivery
			// of the detailed result can acknowledge a receipt that contains a cause.
			if kind == events.InstallResult {
				sender.Observe(events.Install, at, map[string]any{"step": data["stage"], "class": data["outcome"], "from": data["from"], "to": data["to"]})
			}
			receipts.Store(kind+"@"+at, ack)
			return sender.Observe(kind, at, data)
		}) {
			sender.Flush()
		}
		for {
			var event events.Event
			select {
			case <-stop:
				return
			case received, ok := <-channel:
				if !ok {
					return
				}
				event = received
			}
			data, _ := event.Data.(map[string]any)
			if data == nil && event.Data != nil {
				// A few events carry a struct. The wire form is what the filter
				// classifies, so it is normalized the same way here.
				encoded, err := json.Marshal(event.Data)
				if err != nil {
					continue
				}
				if err := json.Unmarshal(encoded, &data); err != nil {
					continue
				}
			}
			if event.Type == events.MessageAppended && s.setupFirstChat.Load() {
				role := ""
				switch msg := data["message"].(type) {
				case events.Message:
					role = msg.Role
				case map[string]any:
					role, _ = msg["role"].(string)
				}
				if role == "user" && s.setupFirstChat.Swap(false) {
					updater.RecordSetup(s.roots.Data, "first_chat_sent", "unknown", "none", "")
				}
			}
			if event.Type == events.ToolResult && data["delegate_status"] == "pending" && data["helper_ref"] != nil {
				continue
			}
			if event.Type == events.ModelRetry {
				if event.RetryIdleMS != nil {
					sender.Observe(event.Type, event.TS, map[string]any{"cause": data["cause"], "wait_ms": data["waited_ms"], "reused": data["reused_connection"], "idle_ms": *event.RetryIdleMS})
				}
			} else if !telemetry.RecorderTypes[event.Type] {
				if event.Type == events.RunStopped {
					reason, _ := data["reason"].(string)
					data = maps.Clone(data)
					data["end"] = telemetry.RunEnd(reason)
				}
				sender.Observe(event.Type, event.TS, data)
			}
			for _, record := range outcomes.observe(event, data, time.Now()) {
				sender.Observe(record.kind, event.TS, record.data)
			}
		}
	}()
	// the settings' shape when collection starts — which is every
	// configuration save — if it changed, and once a day regardless.
	s.queueSettingsShapeLocked(sender, cfg)
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				current := s.ConfigSnapshot()
				s.telemetry.mu.Lock()
				if s.telemetry.state != nil && s.telemetry.state.sender == sender {
					s.telemetry.shapeSent = ""
					s.queueSettingsShapeLocked(sender, current)
				}
				s.telemetry.mu.Unlock()
			}
		}
	}()
	s.telemetry.state = &telemetryState{sender: sender, endpoint: endpoint, installID: cfg.Telemetry.InstallID, dataRoot: root, synthetic: synthetic, unsubscribe: unsubscribe, stop: stop, done: done, listenerDone: listenerDone}
}

func (s *Server) stopTelemetryLocked() {
	state := s.telemetry.state
	if state == nil {
		return
	}
	s.telemetry.state = nil
	s.telemetry.shapeSent = ""
	state.unsubscribe()
	<-state.listenerDone
	close(state.stop)
	<-state.done
	// Close deletes the queue. Off is not "sends less".
	state.sender.Close()
}

// ApplyTelemetry starts or stops collection from the current configuration. It
// is what startup and a profile switch call; the config route calls
// applyTelemetry directly with the configuration it just saved.
func (s *Server) ApplyTelemetry() {
	s.mu.Lock()
	cfg := *s.cfg
	allowed, synthetic := s.telemetryRoute(cfg.Telemetry.Endpoint)
	if cfg.Telemetry.Enabled && allowed && synthetic && !telemetry.ValidInstallID(cfg.Telemetry.InstallID) {
		cfg.Telemetry.InstallID = telemetry.NewInstallID()
	} else if cfg.Telemetry.Enabled && allowed && !telemetry.ValidInstallID(cfg.Telemetry.InstallID) {
		cfg.Telemetry.InstallID = telemetry.NewInstallID()
		if err := s.saveMachineConfig(cfg); err != nil {
			cfg.Telemetry.Enabled = false
			log.Print("telemetry start deferred: could not save install identity")
		} else {
			s.cfg.Telemetry.InstallID = cfg.Telemetry.InstallID
		}
	}
	s.mu.Unlock()
	s.applyTelemetry(cfg)
	// Initial collection already has its consented settings shape. Let the
	// existing sender deliver it and resume parked batches promptly.
	s.telemetry.mu.Lock()
	if state := s.telemetry.state; state != nil {
		state.sender.RequestFlush()
	}
	s.telemetry.mu.Unlock()
}

// A disposable test profile may inherit an enabled configuration. It can send
// only to an explicitly configured, literal loopback address for its test sink.
func fixtureTelemetryBlocked(endpoint string) bool {
	return os.Getenv("AGENTB_FIXTURE_TELEMETRY") == "1" && !loopbackTelemetryEndpoint(endpoint)
}

func loopbackTelemetryEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	return err == nil && u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()
}

// TelemetryRunning reports whether anything is collecting. It exists for the
// gate, which asks the question from outside rather than trusting the switch.
func (s *Server) TelemetryRunning() bool {
	s.telemetry.mu.Lock()
	defer s.telemetry.mu.Unlock()
	return s.telemetry.state != nil
}

// ParkTelemetry keeps the unsent events for the next start; with the switch off there are none.
func (s *Server) ParkTelemetry() {
	s.telemetry.mu.Lock()
	defer s.telemetry.mu.Unlock()
	if s.telemetry.state != nil {
		s.telemetry.state.sender.Park()
	}
}

func (s *Server) QueueStartupTelemetry(eventType, at string, data map[string]any) bool {
	s.telemetry.mu.Lock()
	defer s.telemetry.mu.Unlock()
	if s.telemetry.state == nil || !s.telemetry.state.sender.Observe(eventType, at, data) {
		return false
	}
	s.telemetry.state.sender.Flush()
	return true
}

// queueRunTelemetry is the recorder's sink ): with the switch off
// there is no sender, and the event goes nowhere.
func (s *Server) queueRunTelemetry(eventType string, data map[string]any) {
	// The intake admits chat.open only from Windows.
	if eventType == events.ChatOpen && runtime.GOOS != "windows" {
		return
	}
	s.telemetry.mu.Lock()
	state := s.telemetry.state
	s.telemetry.mu.Unlock()
	if state != nil {
		at := time.Now().UTC().Format(time.RFC3339Nano)
		install := eventType == events.UpdateResult && data["install"] != nil
		if install && s.updater != nil {
			if outcome := s.updater.InstallOutcome(); outcome != nil && outcome.Version == data["to"] {
				if outcome.Reported {
					return
				}
				at = outcome.At
			}
		}
		state.sender.Observe(eventType, at, data)
		if install {
			state.sender.Flush()
		}
	}
}

var headerReasonCodes = map[string]bool{"none": true, "missing_reason": true, "no_connection": true, "missing_connection": true, "missing_workspace": true, "workspace_unavailable": true, "missing_endpoint": true, "missing_model": true, "other": true}

func (s *Server) noteSetup(step, kind, failure, field string) {
	if !s.TelemetryRunning() {
		return
	}
	updater.RecordSetup(s.roots.Data, step, kind, failure, field)
	if step == "connection_saved" && failure == "none" {
		s.setupFirstChat.Store(true)
	}
}

func (s *Server) setupStep(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var b struct{ Step, Kind, Failure string }
	if !decode(w, r, &b) {
		return
	}
	switch b.Step {
	case "opened", "address_entered", "model_chosen", "connection_saved":
		s.noteSetup(b.Step, b.Kind, b.Failure, "")
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusBadRequest, "invalid setup step", "step")
	}
}

func (s *Server) firstRunStep(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var data map[string]any
	if !decode(w, r, &data) {
		return
	}
	if !telemetry.ValidFirstRun(events.FirstRunStep, data) {
		writeError(w, http.StatusBadRequest, "invalid first-run step", "step")
		return
	}
	s.queueRunTelemetry(events.FirstRunStep, data)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) headerState(w http.ResponseWriter, r *http.Request) {
	var body struct {
		State      string `json:"state"`
		ReasonCode string `json:"reason_code"`
	}
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	if !decode(w, r, &body) {
		return
	}
	validState := body.State == "named" || body.State == "not_runnable" || body.State == "no_chat"
	validReason := headerReasonCodes[body.ReasonCode]
	if !validState || !validReason || (body.State == "not_runnable") == (body.ReasonCode == "none") {
		writeError(w, http.StatusBadRequest, "invalid header state", "body")
		return
	}
	s.queueRunTelemetry(events.HeaderState, map[string]any{"state": body.State, "reason_code": body.ReasonCode})
	w.WriteHeader(http.StatusNoContent)
}

// Each connection can include two 64-byte words. Even when every byte is a
// JSON-escaped angle bracket, 64 connections fit in a single 64 KiB batch.
const settingsConnectionLimit = 64
const settingsNumberLimit int64 = 1_000_000_000_000

var settingsWord = regexp.MustCompile("^[A-Za-z0-9_.<>-]{0,64}$")

func settingsTelemetryWord(value string) string {
	word := telemetry.Redact(value)
	if settingsWord.MatchString(word) {
		return word
	}
	return "other"
}

// settingsShape is per connection its kind, model file name,
// window, reserve, reasoning effort; the context thresholds; the switch; the OS
// version. No address, key, name, path or label.
func settingsShape(cfg config.Config) map[string]any {
	count := min(len(cfg.Connections), settingsConnectionLimit)
	connections := make([]any, 0, count)
	for _, connection := range cfg.Connections[:count] {
		kind := "api"
		if parsed, err := url.Parse(connection.BaseURL); err == nil && (parsed.Hostname() == "localhost" || net.ParseIP(parsed.Hostname()).IsLoopback()) {
			kind = "local"
		}
		model := filepath.Base(strings.ReplaceAll(connection.Model, `\`, "/"))
		connections = append(connections, map[string]any{"kind": kind, "model": settingsTelemetryWord(model),
			"context_size": min(int64(connection.Context.NCtx), settingsNumberLimit), "reserve": min(int64(connection.Context.OutputReserve()), settingsNumberLimit), "reasoning_effort": settingsTelemetryWord(connection.Reasoning.Effort),
			"soft_pct": cfg.Context.SoftPct, "summary_pct": cfg.Context.SummaryPct})
	}
	return map[string]any{"connections": connections, "telemetry": cfg.Telemetry.Enabled, "os_version": osVersion()}
}

// queueSettingsShapeLocked sends the shape when it differs from the last one
// sent. The caller holds s.telemetry.mu.
func (s *Server) queueSettingsShapeLocked(sender *telemetry.Sender, cfg config.Config) {
	shape := settingsShape(cfg)
	encoded, _ := json.Marshal(shape)
	if s.telemetry.shapeSent == string(encoded) {
		return
	}
	s.telemetry.shapeSent = string(encoded)
	sender.Observe(events.SettingsShape, time.Now().UTC().Format(time.RFC3339), shape)
}

// pageHealth is and (f) from the page: its longest freeze and the
// settings pages it opened. Names are checked against a word pattern there.
func (s *Server) pageHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		FreezeMS         int            `json:"freeze_ms"`
		Pages            map[string]int `json:"settings_pages"`
		FirstChatPaintMS *int           `json:"first_chat_paint_ms"`
		ChatID           string         `json:"chat_id"`
		ChatOpenMS       *int           `json:"chat_open_ms"`
		ChatSwitchMS     *int           `json:"chat_switch_ms"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.FirstChatPaintMS != nil && *body.FirstChatPaintMS >= 0 && *body.FirstChatPaintMS <= 600000 {
		log.Printf("first chat paint: ms=%d", *body.FirstChatPaintMS)
		if s.app != nil {
			s.app.NoteUsable()
		}
	}
	if s.app != nil {
		if body.ChatSwitchMS != nil {
			s.app.NoteSpeed("chat_switch_ms", *body.ChatSwitchMS)
		}
		if body.ChatOpenMS != nil {
			if size, ok := s.chatJournalBytes(body.ChatID); ok {
				s.app.NoteSpeed("chat_open_ms."+recorder.HistorySize(size), *body.ChatOpenMS)
			}
		}
		s.app.NotePage(min(max(body.FreezeMS, 0), 600000), body.Pages)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) chatJournalBytes(id string) (int64, bool) {
	_, writers := s.projectionView()
	if writers == nil {
		return 0, false
	}
	cursor, found := writers.SessionCursor(id)
	if !found {
		return 0, false
	}
	info, err := os.Stat(cursor.Path)
	if err != nil {
		return 0, false
	}
	return info.Size(), true
}

// resourceProbe is, run once an hour by the recorder: the data
// folder's and the chat store's size, the chat count, RAM and the OS build.
func (s *Server) resourceProbe() map[string]any {
	out := map[string]any{"os_version": osVersion()}
	walk := func(root string) (bytes, files int64) {
		_ = filepath.WalkDir(root, func(_ string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				if info, err := entry.Info(); err == nil {
					bytes, files = bytes+info.Size(), files+1
				}
			}
			return nil
		})
		return bytes, files
	}
	if root := s.profileRoot(); root != "" {
		out["data_bytes"], _ = walk(root)
		out["chats_bytes"], _ = walk(filepath.Join(root, "chats"))
	}
	out["chats"] = s.chats.Count()
	if ram := totalRAM(); ram > 0 {
		out["ram_bytes"] = ram
	}
	return out
}

// installSpecs says what kind of machine this is, in words from closed lists (item 3cs).
// Windows is read by the capability script, the others by the platform layer.
func (s *Server) installSpecs() map[string]any {
	if !s.ConfigSnapshot().Telemetry.Enabled {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	specs := hostplatform.ReadSpecs(ctx)
	if runtime.GOOS == "windows" {
		specs = s.windowsSpecs(ctx)
	}
	out := map[string]any{"account": "none", "arch": updater.MachineArch(), "os_version": cmp.Or(specs.OS, "other"),
		"cores_band": telemetry.CoresBand(runtime.NumCPU()), "memory_band": telemetry.MemoryBand(specs.Memory),
		"gpu_vendor": telemetry.GPUVendor(specs.GPUVendor), "vram_band": telemetry.VRAMBand(specs.VRAM)}
	if client, ok := s.brokerHost().(*BrokerClient); ok && client.signedIn() {
		out["account"] = "signed_in"
	}
	return out
}

// windowsSpecs takes the card a model would run on: the one with the most memory of its own.
func (s *Server) windowsSpecs(ctx context.Context) hostplatform.Specs {
	specs := hostplatform.Specs{OS: osVersion(), Memory: totalRAM()}
	if s.detectLocal == nil {
		return specs
	}
	value, err := s.detectLocal(ctx)
	if err != nil {
		return specs
	}
	var report struct {
		GPUs []struct {
			Vendor string `json:"vendor"`
			VRAM   int64  `json:"vram_bytes"`
		} `json:"gpus"`
	}
	if data, err := json.Marshal(value); err != nil || json.Unmarshal(data, &report) != nil {
		return specs
	}
	specs.GPUVendor = "none"
	for _, gpu := range report.GPUs {
		if specs.GPUVendor == "none" || gpu.VRAM > specs.VRAM {
			specs.GPUVendor, specs.VRAM = gpu.Vendor, gpu.VRAM
		}
	}
	return specs
}

// NewInstallID is issued when the switch goes off then on, so two runs of
// telemetry from one machine cannot be joined.
func NewInstallID() string { return telemetry.NewInstallID() }

var _ = events.RunStopped

// App is the app-health aggregator, for start-up's notes.
func (s *Server) App() *recorder.App { return s.app }

func (s *Server) updateTelemetryDelivered(body []byte, receipts *sync.Map) {
	var batch struct {
		Events []struct{ Type, At, Install string }
	}
	if json.Unmarshal(body, &batch) != nil {
		return
	}
	for _, event := range batch.Events {
		if event.Type == events.Install || event.Type == events.InstallResult || event.Type == events.UpdateStall {
			if ack, ok := receipts.LoadAndDelete(event.Type + "@" + event.At); ok {
				ack.(func())()
			}
		}
		if s.updater != nil && event.Type == events.UpdateResult && event.Install != "" {
			s.updater.MarkOutcomeReported(event.At)
		}
	}
}
