package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/cron"
	"harness/internal/detection"
	"harness/internal/events"
	"harness/internal/hardening"
	"harness/internal/llm"
	"harness/internal/memory"
	"harness/internal/modelinstall"
	"harness/internal/operatorfiles"
	"harness/internal/profiles"
	"harness/internal/projection"
	"harness/internal/recorder"
	"harness/internal/serviceaccount"
	"harness/internal/session"
	"harness/internal/signing"
	"harness/internal/skills"
	"harness/internal/stats"
	"harness/internal/tools"
	"harness/internal/updater"
	workspaceinfo "harness/internal/workspace"
)

type Server struct {
	appRequests appRequestCache
	mu          sync.RWMutex
	cfg         *config.Config
	configPath  string
	roots       RuntimeRoots
	bus         *events.Bus
	// the telemetry sender and its subscription, or nothing at all.
	telemetry telemetryHost
	// the flight recorder, fed by the bus whatever the switch says.
	recorder *recorder.Recorder
	app      *recorder.App
	stopApp  func()
	// the broker client, or nothing when broker.url is empty.
	brokerMu           sync.RWMutex
	broker             BrokerHost
	registry           *session.Registry
	webDir             string
	headless           bool
	scheduler          *agent.Scheduler
	schedules          *cron.Manager
	runner             *agent.Runner
	prompt             *agent.PromptRenderer
	skillIndexes       [16]cachedSkillIndex
	nextSkillIndex     int
	replay             *projection.Replay
	projector          *projection.Store
	writers            *events.Writers
	retainedResults    atomic.Pointer[events.RetainedResults]
	credential         *credential.Store
	notifications      notificationManager
	notificationStore  *credential.Store
	updater            *updater.Manager
	setupFirstChat     atomic.Bool
	shell              *tools.Shell
	account            serviceaccount.Manager
	protection         hostProtectionState
	shellTest          func(context.Context) (string, error)
	accountMu          sync.Mutex
	credentialRejected bool
	mutationToken      string
	// submissions already answered, so a phone's retry does not start a
	// second run.
	submissions         *idempotentSubmissions
	operatorState       operatorState
	browserSession      string
	installModelMu      sync.Mutex
	browserData         func(bool) (int64, error)
	openFolder          func(string) error
	openFile            func(string) error
	attachmentState     attachmentState
	phoneUpload         phoneTransfer
	phoneDownload       phoneTransfer
	phoneAccess         phoneAccessState
	captureJobs         captureJobs
	stopCaptureWatch    func()
	captureBatchMu      sync.Mutex
	phonePhotos         phonePhotoState
	detectLocal         func(context.Context, string) (any, error)
	workspaceState      *workspaceinfo.Manager
	memoryState         *memory.Manager
	speech              speechProbe
	speechCommand       func(context.Context, string, ...string) *exec.Cmd
	modelInstaller      *modelinstall.Manager
	kokoro              kokoroPack
	models              *modelinstall.Controller
	pageMeasurements    pageMeasurementState
	autoCapacityContext context.Context
	autoCapacityActive  map[[32]byte]bool
	autoCapacityWorkers sync.WaitGroup
	statsState          *stats.Manager
	operatorFiles       *operatorfiles.Manager
	profiles            *profiles.Manager
	profileChanged      func(string) error
	fontState           fontState
	connectionChecks    connectionCheckState
	imageHealth         tools.ImageHealth
	pendingConnections  pendingAgentConnectionState
	tryAgentIdle        func(string) bool
	hostWindowAction    func(string, string) bool
	appQuit             func()
	startedAt           string
	chatState           chatState
	agentChangeMu       sync.Mutex
	chatDeleteMu        sync.Mutex
	fileUndo            *tools.FileUndoStore
	languageSetup       *tools.LanguageSetup
	// session-less events a device was not sent, by type (item 2wt).
	deviceDroppedMu sync.Mutex
	deviceDropped   map[string]int64
	deviceStream    []deviceStreamCount
	skillAuthorMu   sync.Mutex
	skillAuthorChat func(context.Context, *config.Connection, llm.Request) (llm.Response, error)
}

const appRequestWatchdogDelay = 30 * time.Second

type RuntimeRoots struct {
	Application string
	Data        string
	Profile     string
	Workspace   string
}

type operatorTimer interface {
	Stop() bool
}

func New(cfg *config.Config, path, webDir string, roots RuntimeRoots, bus *events.Bus) *Server {
	cfg.Shell.OperatorContext = false
	cfg.Shell.OperatorContextExpiresAt = ""
	if count := len(cfg.Shell.TrustedFolders); count > 0 {
		if _, err := normalizeTrustedFolders(cfg, "settings", cfg.Shell.TrustedFolders); err == nil && len(cfg.Shell.TrustedFolders) < count {
			_ = cfg.Save(path)
		}
	}
	server := &Server{
		cfg: cfg, configPath: path, webDir: webDir, roots: roots, bus: bus, mutationToken: newMutationToken(), browserSession: newMutationToken(), submissions: newIdempotentSubmissions(),
		startedAt:          time.Now().UTC().Format(time.RFC3339),
		operatorState:      newOperatorState(),
		openFolder:         openContainingFolder,
		openFile:           openWithDefaultApplication,
		connectionChecks:   newConnectionCheckState(),
		pageMeasurements:   newPageMeasurementState(),
		pendingConnections: newPendingAgentConnectionState(),
		attachmentState:    newAttachmentState(),
		detectLocal: func(ctx context.Context, account string) (any, error) {
			return detection.Local(ctx, filepath.Join(roots.Application, "scripts", "detect-local-capabilities.ps1"), account)
		},
	}
	server.recorder = recorder.New()
	server.recorder.SetSink(server.queueRunTelemetry)
	// the app around the runs, an hour at a time.
	server.app = recorder.NewApp(time.Now())
	server.app.SetSink(server.queueRunTelemetry)
	server.app.Resources = server.resourceProbe
	appContext, stopApp := context.WithCancel(context.Background())
	server.autoCapacityContext = appContext
	server.autoCapacityActive = make(map[[32]byte]bool)
	appDone := make(chan struct{})
	server.stopApp = func() {
		stopApp()
		server.mu.Lock()
		server.mu.Unlock()
		server.autoCapacityWorkers.Wait()
		<-appDone
	}
	go func() { defer close(appDone); server.app.Run(appContext) }()
	if bus != nil {
		bus.SetObserver(func(event events.Event) { server.recorder.Observe(event); server.app.Observe(event) })
	}
	_ = removeLegacyPhoneAccess(server.profileRoot())
	server.initModelInstaller()
	return server
}

// Close ends the background work New and SetRegistry start, and telemetry when it
// runs, waiting for each, so nothing writes into the data root after it returns.
// A test's cleanup calls it before its folder is removed (item 2wr).
func (s *Server) Close() {
	s.kokoro.close()
	if client, ok := s.brokerHost().(*BrokerClient); ok {
		client.account.Lock()
		done := client.account.stopPollingLocked()
		client.cancelAccountJoin("")
		client.account.Unlock()
		if done != nil {
			<-done
		}
	}
	if s.stopCaptureWatch != nil {
		s.stopCaptureWatch()
	}
	s.captureJobs.close()
	s.phoneUpload.close()
	s.phoneDownload.close()
	s.phoneAccess.setPeer("")
	if s.modelInstaller != nil {
		s.modelInstaller.Close()
	}
	if s.models != nil {
		s.models.Close()
	}
	s.stopApp()
	if s.statsState != nil {
		s.statsState.Close()
	}
	s.chatState.watchMu.Lock()
	s.chatState.stopLocked()
	s.chatState.watchMu.Unlock()
	s.telemetry.mu.Lock()
	s.stopTelemetryLocked()
	s.telemetry.mu.Unlock()
}

func removeLegacyPhoneAccess(root string) error {
	store, err := credential.NewNamed(root, "web-push-vapid")
	if err != nil {
		return err
	}
	for _, path := range []string{filepath.Join(root, "phone-push.json"), store.Path()} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
func (s *Server) SetRegistry(registry *session.Registry) {
	registry.SetProfileRoot(s.profileRoot())
	registry.SetSkillsRoot(filepath.Join(s.profileRoot(), "skills"))
	registry.SetSkillStateRoot(filepath.Join(s.profileRoot(), "skill-state"))
	registry.SetAgentSkillsBase(s.agentSkillsBase())
	if err := skills.EnsureIncluded(filepath.Join(s.profileRoot(), "skills")); err != nil {
		log.Printf("included skills are unavailable: %v", err)
	}
	s.registry = registry
	s.chatState.reset(filepath.Join(s.profileRoot(), "chats"), registry)
	s.restoreCaptureIndex(s.captureRoot())
}
func (s *Server) SetProfiles(manager *profiles.Manager) { s.profiles = manager }
func (s *Server) SetProfileChanged(change func(string) error) {
	s.profileChanged = change
}
func (s *Server) profileRoot() string {
	if s.roots.Profile != "" {
		return s.roots.Profile
	}
	return s.roots.Data
}
func (s *Server) ProfileRoot() string { return s.profileRoot() }
func (s *Server) SetWorkspaceState(manager *workspaceinfo.Manager, memories *memory.Manager) {
	s.workspaceState, s.memoryState = manager, memories
	if s.registry != nil {
		s.registry.SetAgentSkillsBase(s.agentSkillsBase())
	}
}
func (s *Server) SetStats(manager *stats.Manager)                 { s.statsState = manager }
func (s *Server) SetOperatorFiles(manager *operatorfiles.Manager) { s.operatorFiles = manager }
func (s *Server) SetReplay(replay *projection.Replay)             { s.replay = replay }
func (s *Server) SetProjection(projector *projection.Store, writers *events.Writers) {
	s.mu.Lock()
	s.projector, s.writers = projector, writers
	s.retainedResults.Store(writers.RetainedResults())
	s.mu.Unlock()
}
func (s *Server) projectionView() (*projection.Store, *events.Writers) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.projector, s.writers
}
func (s *Server) SetShellSecurity(store *credential.Store, shell *tools.Shell) {
	s.credential = store
	s.shell = shell
	s.shellTest = shell.TestServiceAccount
}
func (s *Server) SetNotifications(manager notificationManager, store *credential.Store) {
	s.notifications, s.notificationStore = manager, store
}
func (s *Server) SetUpdater(manager *updater.Manager)                     { s.updater = manager }
func (s *Server) SetHeadless()                                            { s.headless = true }
func (s *Server) SetServiceAccountManager(manager serviceaccount.Manager) { s.account = manager }
func (s *Server) SetHardeningManager(manager hardening.Manager)           { s.setHardeningManager(manager) }
func (s *Server) SetSigningManager(manager signing.Manager)               { s.setSigningManager(manager) }
func (s *Server) SetHostWindowAction(action func(string, string) bool)    { s.hostWindowAction = action }
func (s *Server) SetRuntime(scheduler *agent.Scheduler, runner *agent.Runner, prompt *agent.PromptRenderer) {
	s.scheduler = scheduler
	s.runner = runner
	s.prompt = prompt
	if scheduler != nil {
		scheduler.SetRunAnsweredCallback(s.measureInitialCapacity)
		scheduler.SetAgentIdleCallback(func(agentID string) {
			s.applyPendingAgentConnection(agentID)
			s.applyPendingSessionAgents()
			s.applyPendingSessionConnections()
			s.applyPendingChatModels()
		})
		s.tryAgentIdle = scheduler.TryAgentIdle
	}
	if runner != nil {
		runner.SetPhotoPairing(s.photoPairing)
		runner.SetSkillHost(s)
		runner.SetManagedModel(s.acquireModel)
		runner.SetReportedSlots(s.reportedSlots)
		runner.SetReportedWindow(s.reportedWindow)
		runner.SetModelUnreachable(func(sessionID, connectionID string) {
			if scheduler != nil {
				scheduler.HoldModel(sessionID)
			}
			s.scheduleReachabilityProbe(connectionID)
			s.realConnectionResult(connectionID, false)
		})
		// a real answer is the best check there is; it clears red
		// and keeps an amber that is about the model or the window.
		runner.SetModelAnswered(func(connectionID string) {
			s.realConnectionResult(connectionID, true)
		})
		runner.SetToolActivity(func(phase string) {
			s.touchOperatorContext("idle window reset: tool execution " + phase)
		})
	}
}

func (s *Server) ConfigSnapshot() config.Config {
	s.mu.RLock()
	result := *s.cfg
	s.mu.RUnlock()
	result.Shell.OperatorContext, result.Shell.OperatorContextExpiresAt = s.operatorContextSnapshot()
	return result
}

// resolveTrustedFolder is where a trusted entry lands; a test stands in for a drive that has gone.
var resolveTrustedFolder = session.RealPath

// normalizeTrustedFolders resolves each entry to its real path and drops one already covered
// by another. An entry in saved (the list as last kept) that cannot be resolved now — its drive
// disconnected, its share refusing the sign-in — is kept exactly as written and skipped, so it
// never blocks a new entry and works again when its drive is back (item 36d); only a new
// entry that cannot be resolved fails, as a *config.TrustFailure at the resolve step.
func normalizeTrustedFolders(cfg *config.Config, source string, saved []config.TrustedFolder) (map[string]string, error) {
	if len(cfg.Shell.TrustedFolders) == 0 {
		return map[string]string{}, nil
	}
	type folder struct {
		entry           config.TrustedFolder
		compare         string
		absolute, saved bool
	}
	kept := make(map[string]config.TrustedFolder, len(saved))
	keptCount := make(map[string]int, len(saved))
	for _, entry := range saved {
		path := strings.TrimSpace(entry.Path)
		kept[path] = entry
		keptCount[path]++
	}
	var mapped []config.TrustedFolder
	hasNew := false
	now, items := time.Now().UTC().Format(time.RFC3339), make([]folder, 0, len(cfg.Shell.TrustedFolders))
	for _, entry := range cfg.Shell.TrustedFolders {
		entry.Path = strings.TrimSpace(entry.Path)
		if entry.Path == "" {
			return nil, fmt.Errorf("folder is required")
		}
		absolute := filepath.IsAbs(entry.Path)
		previous := kept[entry.Path]
		wasSaved := keptCount[entry.Path] > 0
		keptCount[entry.Path]--
		entry.MappedPath, entry.MappedTarget = previous.MappedPath, previous.MappedTarget
		// An entry in saved was resolved when it was added and is kept as written: it is not
		// resolved again, so a share that takes seconds to refuse delays neither the start nor
		// a new entry (one took 21 s before the page answered).
		if absolute && !wasSaved {
			hasNew = true
			real, err := resolveTrustedFolder(entry.Path)
			if err != nil {
				return nil, config.NewTrustFailure("resolve", err, "")
			}
			if runtime.GOOS == "windows" && len(filepath.VolumeName(entry.Path)) == 2 && strings.HasPrefix(real, `\\`) {
				entry.MappedPath, entry.MappedTarget = filepath.Clean(entry.Path), real
				mapped = append(mapped, entry)
			}
			entry.Path = real
		}
		if entry.Source == "" {
			entry.Source = source
		}
		if entry.AddedAt == "" {
			entry.AddedAt = now
		}
		items = append(items, folder{entry: entry, compare: entry.Path, absolute: absolute, saved: wasSaved})
	}
	if hasNew {
		for i := range items {
			items[i].compare = session.ExpandWindowsShortPath(items[i].compare)
		}
	}
	covered, out := map[string]string{}, make([]config.TrustedFolder, 0, len(items))
	for i, item := range items {
		parent := ""
		if item.absolute {
			for j, other := range items {
				if i == j || !other.absolute {
					continue
				}
				if session.LexicalPathWithin(other.compare, item.compare, j < i) {
					parent = other.entry.Path
					break
				}
			}
		}
		if parent == "" {
			out = append(out, item.entry)
		} else if !item.saved && item.entry.MappedPath == "" {
			covered[item.entry.Path] = parent
		}
	}
	for _, alias := range mapped {
		for i := range out {
			if session.LexicalPathWithin(out[i].Path, alias.MappedTarget, true) {
				out[i].MappedPath, out[i].MappedTarget = alias.MappedPath, alias.MappedTarget
				if session.LexicalPathWithin(alias.MappedTarget, out[i].Path, true) {
					out[i].MappedTarget = out[i].Path
				}
				break
			}
		}
	}
	cfg.Shell.TrustedFolders = out
	return covered, nil
}

func (s *Server) TrustFolders(paths []string) error {
	s.mu.Lock()
	next := *s.cfg
	next.Shell.TrustedFolders = append([]config.TrustedFolder(nil), s.cfg.Shell.TrustedFolders...)
	for _, path := range paths {
		next.Shell.TrustedFolders = append(next.Shell.TrustedFolders, config.TrustedFolder{Path: path})
	}
	if _, err := normalizeTrustedFolders(&next, "card", s.cfg.Shell.TrustedFolders); err != nil {
		s.mu.Unlock()
		return err
	}
	if err := next.Validate(); err != nil {
		s.mu.Unlock()
		return config.NewTrustFailure("validate", err, "")
	}
	if err := s.saveMachineConfig(next); err != nil {
		s.mu.Unlock()
		return config.NewTrustFailure("save", err, s.configPath)
	}
	*s.cfg = next
	s.mu.Unlock()
	if s.runner != nil {
		s.runner.Configure(s.ConfigSnapshot())
	}
	s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": s.ConfigSnapshot().Masked()}))
	return nil
}
func (s *Server) Connection(id string) (*config.Connection, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Connection(id)
}
func (s *Server) Handler() http.Handler {
	return s.requestWatchdog(s.securityHeaders(retiredPhoneRoutes(s.browserSessionGuard(s.mutationGuard(s.routes())))))
}

func (s *Server) requestWatchdog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api/events" || r.URL.Path == "/api/speech/stream" {
			next.ServeHTTP(w, r)
			return
		}
		after, record := s.pageMeasurements.watchdog()
		if after <= 0 {
			after = appRequestWatchdogDelay
		}
		if record == nil {
			record = func(value string) { log.Print(value) }
		}
		started := time.Now()
		timer := time.AfterFunc(after, func() {
			stack := make([]byte, (1<<20)-4096)
			count := runtime.Stack(stack, true)
			record(fmt.Sprintf("stuck app request route=%s open_for=%s waiting=%s", r.URL.Path, time.Since(started).Round(time.Millisecond), strings.TrimSpace(string(stack[:count]))))
		})
		defer timer.Stop()
		next.ServeHTTP(w, r)
	})
}

func retiredPhoneRoutes(next http.Handler) http.Handler {
	retired := map[string]bool{
		"/phone": true, "/phone-sw.js": true, "/static/phone.js": true, "/static/phone.css": true,
		"/api/phone/enrolment": true, "/api/phone/enrolment/redeem": true,
		"/api/phone/devices": true, "/api/phone/devices/revoke": true, "/api/phone/devices/revoke-all": true,
		"/api/phone/push": true, "/api/phone/push/subscriptions": true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if retired[r.URL.Path] {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// routes is the mux itself. needs it without the browser and mutation
// guards — those two are a browser page's CSRF and cookie, and the broker transport has
// neither; its authority is the pairing. Splitting it here is what lets the app-message
// dispatcher call THE SAME HANDLERS rather than a second implementation of them.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.page)
	mux.HandleFunc("/chat", s.page)
	mux.HandleFunc("/setup", s.page)
	mux.HandleFunc("/reference/rules", s.referencePage)
	mux.HandleFunc("/reference/behaviour", s.referencePage)
	// a page that names no icon still asks for /favicon.ico.
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(s.webDir, "assets", "Agent_b.ico"))
	})
	mux.Handle("/static/", revalidateStatic(http.StripPrefix("/static/", http.FileServer(http.Dir(s.webDir)))))
	mux.HandleFunc("/api/events", s.sse)
	mux.HandleFunc("/api/state", s.state)
	// one read-only export of what this installation already knows.
	mux.HandleFunc("/api/diagnostics", s.diagnostics)
	mux.HandleFunc("/api/feedback/rating", s.replayGuard(s.feedbackRating))
	mux.HandleFunc("/api/feedback/preview", s.replayGuard(s.feedbackPreview))
	mux.HandleFunc("/api/feedback/content", s.replayGuard(s.feedbackContent))
	mux.HandleFunc("/api/browser-session", s.browserSessionEndpoint)
	mux.HandleFunc("/api/broker/status", s.brokerStatus)
	mux.HandleFunc("/api/credentials", s.credentialsEndpoint)
	mux.HandleFunc("/api/browser-data", s.replayGuard(s.browserDataEndpoint))
	mux.HandleFunc("/api/broker", s.replayGuard(s.brokerAction))
	mux.HandleFunc("/api/broker/account", s.replayGuard(s.accountEndpoint))
	mux.HandleFunc("/api/phone-access", s.replayGuard(s.localPhoneAccess))
	mux.HandleFunc("/api/local-detection", s.localDetection)
	mux.HandleFunc("/api/files/", s.file)
	mux.HandleFunc("/api/delivered-svg", s.deliveredSVG)
	mux.HandleFunc("/api/visualization-frame", s.visualizationFrame)
	mux.HandleFunc("/api/open-folder", s.openFileFolder)
	mux.HandleFunc("/api/open-folder/chat", s.openChatFolder)
	mux.HandleFunc("/api/open-file", s.openDeliveredFile)
	mux.HandleFunc("/api/release-history", s.releaseHistory)
	mux.HandleFunc("/api/attachments", s.replayGuard(s.attachments))
	mux.HandleFunc("/api/attachments/stop", s.replayGuard(s.stopAttachment))
	mux.HandleFunc("/api/chat-mirror/take", s.replayGuard(s.takeMirrorHTTP))
	mux.HandleFunc("/api/exchange-files", s.exchangeFiles)
	mux.HandleFunc("/api/storage-usage", s.storageUsage)
	mux.HandleFunc("/api/operator-files", s.replayGuard(s.operatorFileState))
	mux.HandleFunc("/api/ui-errors", s.replayGuard(s.uiError))
	mux.HandleFunc("/api/page-health", s.replayGuard(s.pageHealth))
	mux.HandleFunc("/api/diagnostics/setup-step", s.replayGuard(s.setupStep))
	mux.HandleFunc("/api/header-state", s.replayGuard(s.headerState))
	mux.HandleFunc("/api/navigation-starts", s.replayGuard(s.navigationStart))
	mux.HandleFunc("/api/navigation-measurements", s.replayGuard(s.navigationMeasurement))
	mux.HandleFunc("/api/navigation-suppressions", s.replayGuard(s.navigationSuppression))
	mux.HandleFunc("/api/sessions", s.replayGuard(s.sessions))
	mux.HandleFunc("/api/prompt-inspection", s.promptInspection)
	mux.HandleFunc("/api/chats/tree", s.replayGuard(s.chatTree))
	mux.HandleFunc("/api/chats/search", s.replayGuard(s.chatSearch))
	mux.HandleFunc("/api/chats/delete-all", s.replayGuard(s.deleteAllChats))
	mux.HandleFunc("/api/schedules", s.replayGuard(s.scheduleRequest))
	mux.HandleFunc("/api/repositories", s.replayGuard(s.repositories))
	mux.HandleFunc("/api/folder-picker", s.replayGuard(s.folderPicker))
	mux.HandleFunc("/api/sessions/", s.replayGuard(s.session))
	mux.HandleFunc("/api/workspaces", s.replayGuard(s.workspaces))
	mux.HandleFunc("/api/workspaces/child-folder", s.replayGuard(s.childFolder))
	mux.HandleFunc("/api/workspaces/", s.replayGuard(s.workspaceAction))
	mux.HandleFunc("/api/agent-memory/remove", s.replayGuard(s.agentMemoryRemove))
	mux.HandleFunc("/api/agent-memory/shared", s.replayGuard(s.agentMemoryShared))
	mux.HandleFunc("/api/standing-grants", s.replayGuard(s.standingGrants))
	mux.HandleFunc("/api/connections", s.connections)
	mux.HandleFunc("/api/connections/", s.replayGuard(s.connection))
	mux.HandleFunc("/api/profiles", s.replayGuard(s.profileEndpoint))
	mux.HandleFunc("/api/fonts", s.replayGuard(s.fontsEndpoint))
	mux.HandleFunc("/api/skills", s.replayGuard(s.skillsEndpoint))
	mux.HandleFunc("/api/config", s.replayGuard(s.config))
	mux.HandleFunc("/api/code/setup", s.replayGuard(s.codeSetup))
	mux.HandleFunc("/api/connectors", s.replayGuard(s.settingsConnector))
	mux.HandleFunc("/api/notifications", s.replayGuard(s.notificationSettings))
	mux.HandleFunc("/api/notifications/target", s.replayGuard(s.notificationTarget))
	mux.HandleFunc("/api/images/test", s.replayGuard(s.imageTest))
	mux.HandleFunc("/api/images/timing", s.replayGuard(s.imageTiming))
	mux.HandleFunc("/api/images/readiness", s.replayGuard(s.imageReadiness))
	mux.HandleFunc("/api/update", s.replayGuard(s.updateEndpoint))
	mux.HandleFunc("/api/app-close", s.replayGuard(s.appCloseEndpoint))
	mux.HandleFunc("/api/shell-credential", s.replayGuard(s.shellCredential))
	mux.HandleFunc("/api/service-account", s.replayGuard(s.serviceAccount))
	mux.HandleFunc("/api/hardening", s.replayGuard(s.hostHardening))
	mux.HandleFunc("/api/message/export", s.exportAnswer)
	mux.HandleFunc("/api/message/retry", s.replayGuard(s.retryAnswer))
	mux.HandleFunc("/api/message", s.replayGuard(s.message))
	// one read a voice assistant can speak, for a run it just started.
	mux.HandleFunc("/api/runs/", s.replayGuard(s.runBrief))
	mux.HandleFunc("/api/stop", s.replayGuard(s.stop))
	mux.HandleFunc("/api/message/withdraw", s.replayGuard(s.withdrawQueuedMessage))
	mux.HandleFunc("/api/file-undo", s.fileUndoRead)
	mux.HandleFunc("/api/host-window", s.replayGuard(s.hostWindow))
	mux.HandleFunc("/api/sign-in-start", s.replayGuard(s.signInStart))
	// the composer microphone asks the host what it can do.
	mux.HandleFunc("/api/speech", s.speechHandler)
	mux.HandleFunc("/api/speech/stream", s.speechStreamHandler)
	mux.HandleFunc("/api/speech/stop", s.replayGuard(s.speechStopHandler))
	mux.HandleFunc("/api/speech/kokoro", s.kokoroHandler)
	mux.HandleFunc("/api/speech/kokoro/speak", s.kokoroSpeak)
	mux.HandleFunc("/api/config/dismiss-setup", s.replayGuard(s.dismissSetup))
	mux.HandleFunc("/api/config/install-model", s.replayGuard(s.takeInstallModel))
	mux.HandleFunc("/api/model-install", s.replayGuard(s.modelInstall))
	mux.HandleFunc("/api/model/start", s.replayGuard(s.modelControl))
	mux.HandleFunc("/api/model/stop", s.replayGuard(s.modelControl))
	mux.HandleFunc("/api/eval/measure", s.replayGuard(s.measureConnection))
	mux.HandleFunc("/api/approve", s.replayGuard(s.approve))
	mux.HandleFunc("/api/tools/", s.replayGuard(s.toggleTool))
	mux.HandleFunc("/api/stats/", s.replayGuard(s.stats))
	mux.HandleFunc("/api/agents/", s.replayGuard(s.agentAction))
	mux.HandleFunc("/api/agents", s.replayGuard(s.agentsEndpoint))
	return mux
}

// hardeningRequest is what the protection scripts are given. NOTHING IN IT
// COMES FROM A MODEL CONNECTION any more — the service identity's outbound rule is
// loopback plus the operator's own approved ranges, so no host is resolved, nothing fails
// because a connection is unreachable, and switching connections changes nothing. The
// connectionID argument stays because callers pass one; it is no longer read.
func (s *Server) hardeningRequest(connectionID string) (hardening.Request, error) {
	s.mu.RLock()
	cfg := *s.cfg
	s.mu.RUnlock()
	exchange, err := cfg.ResolvedExchangeFolder()
	if err != nil {
		return hardening.Request{}, err
	}
	return hardening.Request{
		AccountName: cfg.Shell.ServiceAccount.Account, ApplicationDirectory: s.roots.Application,
		DataDirectory: s.roots.Data, WorkspaceDirectory: s.roots.Workspace, ExchangeDirectory: exchange,
		AllowLocalNetwork:  cfg.Shell.AllowLocalNetwork,
		LocalSubnets:       append([]string(nil), cfg.Shell.ConfirmedLocalSubnets...),
		AllowedModelRanges: append([]string(nil), cfg.Shell.AllowedModelRanges...),
	}, nil
}

func (s *Server) serviceIdentityHardeningRequest(connectionID string) (hardening.Request, error) {
	request, err := s.hardeningRequest("")
	if err != nil {
		return hardening.Request{}, err
	}
	s.mu.RLock()
	cfg := *s.cfg
	s.mu.RUnlock()
	allowed := append([]string(nil), request.AllowedModelRanges...)
	if connectionID != "" {
		connection, ok := cfg.Connection(connectionID)
		if !ok {
			return hardening.Request{}, fmt.Errorf("connection %q was not found", connectionID)
		}
		parsed, parseErr := url.Parse(connection.BaseURL)
		if parseErr != nil || parsed.Hostname() == "" {
			return hardening.Request{}, fmt.Errorf("the selected connection has an invalid model address")
		}
		ip := net.ParseIP(parsed.Hostname())
		if ip == nil {
			return hardening.Request{}, fmt.Errorf("service identity setup requires a numeric address; the selected connection uses a hostname")
		}
		if ip4 := ip.To4(); ip4 != nil {
			tailnet := ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
			if !ip4.IsLoopback() && !tailnet {
				return hardening.Request{}, fmt.Errorf("the selected connection is outside loopback and the shared-address range, so the service identity cannot reach it")
			}
			if tailnet {
				rangeText := ip4.String() + "/32"
				found := false
				for _, current := range allowed {
					found = found || current == rangeText
				}
				if !found {
					allowed = append(allowed, rangeText)
				}
			}
		} else if !ip.IsLoopback() {
			return hardening.Request{}, fmt.Errorf("the selected connection is outside IPv6 loopback, so the service identity cannot reach it")
		}
	}
	request.AllowedModelRanges = allowed
	return request, nil
}

func newMutationToken() string {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		panic("generate HTTP mutation token: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(value)
}

func (s *Server) mutationGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions || r.URL.Path == "/api/browser-session" {
			next.ServeHTTP(w, r)
			return
		}
		provided := r.Header.Get("X-AgentB-Mutation-Token")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(s.mutationToken)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !sameRequestOrigin(origin, r.Host) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

const browserSessionCookie = "agentb_browser"

func (s *Server) browserSessionGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// the credential listing joins the protected reads. It carries no
		// value, but it names what is stored and where it may go, and only the operator's
		// own page may see that.
		protectedRead := r.Method == http.MethodGet && (r.URL.Path == "/api/state" || r.URL.Path == "/api/events" || r.URL.Path == "/api/credentials" || r.URL.Path == "/api/browser-data" || r.URL.Path == "/api/storage-usage" || r.URL.Path == "/api/phone-access" || r.URL.Path == "/api/prompt-inspection" || r.URL.Path == "/api/speech/kokoro")
		protectedRead = protectedRead || (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			(r.URL.Path == "/api/delivered-svg" || r.URL.Path == "/api/visualization-frame" || r.URL.Path == "/api/broker/account")
		if s.headless && (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/api/") {
			protectedRead = true
		}
		mutation := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		if (protectedRead || mutation) && r.URL.Path != "/api/browser-session" {
			cookie, err := r.Cookie(browserSessionCookie)
			if err != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(s.browserSession)) != 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) browserSessionEndpoint(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	provided := r.Header.Get("X-AgentB-Mutation-Token")
	if subtle.ConstantTimeCompare([]byte(provided), []byte(s.mutationToken)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && !sameRequestOrigin(origin, r.Host) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: browserSessionCookie, Value: s.browserSession, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}

// BrowserBootstrapToken is carried only in the native host's URL fragment.
// Fragments are not included in HTTP requests, logs, or Referer headers.
func (s *Server) BrowserBootstrapToken() string { return s.mutationToken }

func (s *Server) referencePage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		method(w)
		return
	}
	name, title := "RULES.md", "Rules"
	if r.URL.Path == "/reference/behaviour" {
		name, title = "BEHAVIOUR.md", "What Agent_b does by itself"
	}
	data, err := os.ReadFile(filepath.Join(s.roots.Application, "docs", name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	text, _, _ := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n<!-- inventory\n")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title><link rel="stylesheet" href="/static/css/tokens.css"><link rel="stylesheet" href="/static/css/app.css"><body class="reference-page"><main class="reference-content"><a href="/chat#settings/about">Back to About</a><article id="reference-text"></article><textarea id="reference-source" hidden>%s</textarea></main><script type="module" src="/static/js/settings-about.js"></script></body></html>`, title, html.EscapeString(text))
}

func sameRequestOrigin(origin, requestHost string) bool {
	parsed, err := url.Parse(origin)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && strings.EqualFold(parsed.Host, requestHost)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) replayGuard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.replay != nil && r.Method != http.MethodGet {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "replay mode"})
			return
		}
		next(w, r)
	}
}

func mergeConfig(dst, src map[string]any) {
	for key, value := range src {
		if key == "connections" {
			incoming, _ := value.([]any)
			existing, _ := dst[key].([]any)
			byID := map[string]map[string]any{}
			order := []string{}
			for _, raw := range existing {
				item, _ := raw.(map[string]any)
				id, _ := item["id"].(string)
				byID[id] = item
				order = append(order, id)
			}
			for _, raw := range incoming {
				item, _ := raw.(map[string]any)
				id, _ := item["id"].(string)
				if id == "" {
					continue
				}
				if item["api_key"] == "•••• set" {
					delete(item, "api_key")
				}
				if byID[id] == nil {
					byID[id] = map[string]any{"id": id}
					// item 36j: a new connection keeps reasoning between turns unless what
					// arrives says otherwise; one that brings its own models keeps theirs
					if _, models := item["models"]; !models {
						byID[id]["reasoning"] = map[string]any{"preserve": true}
					}
					order = append(order, id)
				}
				mergeConfig(byID[id], item)
			}
			out := make([]any, 0, len(order))
			for _, id := range order {
				out = append(out, byID[id])
			}
			dst[key] = out
			continue
		}
		child, childOK := value.(map[string]any)
		target, targetOK := dst[key].(map[string]any)
		if childOK && targetOK {
			mergeConfig(target, child)
		} else {
			dst[key] = value
		}
	}
}
func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		writeError(w, 400, err.Error(), "body")
		return false
	}
	return true
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func writeError(w http.ResponseWriter, status int, message, field string) {
	writeJSON(w, status, map[string]string{"error": message, "field": field})
}
func method(w http.ResponseWriter) { writeError(w, 405, "method not allowed", "method") }

// saveMachineConfig writes the machine's configuration file. this is
// the ONE place the server writes it, and it writes the machine's own
// per-profile sections rather than the active profile's.
//
// Every caller here holds `*s.cfg`, which is the MERGE, so before this existed
// each of them wrote whichever profile was active into the machine's defaults as
// a side effect of changing a connection or the service identity. The audit at
// found nineteen such writers and only one that had any idea it
// was doing it.
//
// A caller whose write IS per-profile does not belong here: it calls
// saveProfileConfig instead, which puts the value where that scope lives.
func (s *Server) saveMachineConfig(cfg config.Config) error {
	var err error
	if s.profiles == nil {
		err = cfg.Save(s.configPath)
	} else {
		err = s.profiles.SaveMachine(cfg)
	}
	if err == nil && s.models != nil {
		s.configureCommandModels(cfg)
		for _, c := range cfg.Connections {
			if s.models.State(c.ID).ConnectionID != "" {
				idle := 60
				if c.StopWhenIdleMinutes != nil {
					idle = *c.StopWhenIdleMinutes
				}
				_ = s.models.Configure(modelinstall.Spec{ID: c.ID, IdleMinutes: idle})
			}
		}
	}
	return err
}

// saveProfileConfig persists a change to a PER-PROFILE section, and writes the
// machine file too because a route may have changed both.
//
// The order matters: the profile's own file is written first, so that if the
// machine write fails the profile's value is already durable rather than lost.
func (s *Server) saveProfileConfig(cfg config.Config) error {
	if s.profiles == nil {
		return cfg.Save(s.configPath)
	}
	if err := s.profiles.SaveActive(); err != nil {
		return err
	}
	return s.profiles.SaveMachine(cfg)
}
