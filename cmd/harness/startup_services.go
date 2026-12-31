package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"harness/internal/agent"
	"harness/internal/broker"
	"harness/internal/buildinfo"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/hostplatform"
	"harness/internal/llm"
	"harness/internal/memory"
	"harness/internal/notifications"
	"harness/internal/operatorfiles"
	"harness/internal/projection"
	"harness/internal/runner"
	"harness/internal/session"
	"harness/internal/stats"
	"harness/internal/updater"
	webserver "harness/internal/web"
	workspaceinfo "harness/internal/workspace"
)

// openJournal opens the profile's event logs and the bus, and builds the web server and updater on them.
func (a *harnessApp) openJournal() {
	startupStep("data")
	a.logDir = a.cfg.LogDir
	if !filepath.IsAbs(a.logDir) {
		a.logDir = filepath.Join(a.profileRoot, a.logDir)
	}
	writers, err := events.NewWriters(a.logDir)
	if err != nil {
		startupFatal(err)
	}
	a.writers = writers
	writers.SetRetainedResults(events.NewRetainedResults(a.paths.Data))
	a.cleanup(func() {
		if err := a.writers.Close(); err != nil {
			log.Printf("close event logs: %v", err)
		}
	})
	a.bus = events.NewBus()
	// The tally folds the run's own events and puts the buckets and the
	// reliability counters onto run.stopped, before the journal is written, so the
	// chat line, Activity and the telemetry receiver all read the same numbers
	// from the same place and cannot disagree.
	stats.InstallRunTally(a.bus)
	a.projector = projection.NewStore()
	a.bus.SetDurableSink(retainedSink(a.writers), applyWithListRecord(a.writers, a.projector), a.projector.MarkStale)
	a.bus.SetTransientSink(a.projector.ApplyTransient)
	a.web = webserver.New(a.cfg, a.paths.Config, filepath.Join(a.paths.Application, "web"), a.roots, a.bus)
	if installedTelemetryRun(a.paths) {
		a.web.AllowInstalledTelemetry()
	}
	a.web.SetProfiles(a.profileManager)
	if !hostplatform.Desktop {
		a.web.SetHeadless()
		if hostplatform.NativeWindow && hostWindowMode {
			attachHostWindowActions(a.web)
			a.web.SetNativeDesktop()
		}
	} else {
		attachHostWindowActions(a.web)
	}
	updateOptions := updater.Options{
		CurrentVersion: buildinfo.Current().Tag,
		DataRoot:       a.paths.Data,
		// this instance updates where it lives, not where the operator
		// per-user install happens to be.
		ApplicationRoot: a.paths.Application,
		WorkspaceRoot:   a.paths.Workspace,
		LatestURL:       updateLatestURL(),
		Enabled:         func() bool { return a.web.ConfigSnapshot().Updates.AutoCheck },
		Changed:         func(state updater.State) { a.bus.Publish(events.New(events.UpdateChanged, "", "", state)) },
	}
	if hostplatform.Desktop || a.configurePortableUpdater(&updateOptions) {
		updateManager := updater.New(updateOptions)
		a.web.SetUpdater(updateManager)

		a.cleanup(updateManager.Close)
	}
	a.web.SetProjection(a.projector, a.writers)
	for _, notice := range a.cfg.LoadNotices {
		a.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": a.cfg.Masked(), "notice": notice}))
	}
}

func installedTelemetryRun(paths startupPaths) bool {
	if portableTelemetryRelease(runtime.GOOS, buildinfo.PortableHeadlessRelease) {
		return true
	}
	if agentBReleaseProfile == "" || os.Getenv("LOCALAPPDATA") == "" {
		return false
	}
	executable, err := os.Executable()
	if err != nil {
		return false
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil || !canonicalInstallRoot(filepath.Dir(resolved)) || !strings.EqualFold(filepath.Dir(resolved), paths.Application) {
		return false
	}
	data := filepath.Join(os.Getenv("LOCALAPPDATA"), "Agent_b")
	return strings.EqualFold(paths.Data, data) && strings.EqualFold(paths.Config, filepath.Join(data, "harness.json"))
}

func portableTelemetryRelease(platform, marker string) bool {
	return marker == "1" && (platform == "linux" || platform == "darwin")
}

func (a *harnessApp) remindWindowInTray() {
	if !a.web.ConfigSnapshot().Notifications.Desktop {
		return
	}
	marker := filepath.Join(a.profileManager.Root(a.profileManager.Active()), "tray-reminder-shown")
	file, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return
	}
	_ = file.Close()
	notice := notifications.DesktopNotice{Title: "agent_b is still running", Body: "Right-click its icon in the system tray to exit."}
	if err := (desktopNotifier{}).Show(notice); err != nil {
		_ = os.Remove(marker)
		log.Printf("system tray: reminder delivery failed (%T)", err)
	}
}

// wireServices builds memory, the session registry, notifications, the operator's files,
// startup telemetry, stats and the prompt templates.
func (a *harnessApp) wireServices() {
	a.memoryManager = memory.New(a.profileRoot, a.web.ConfigSnapshot, func(ctx context.Context, connectionID, text string) (int, error) {
		connection, ok := a.web.Connection(connectionID)
		if !ok || !connection.Capabilities.Tokenize {
			return 0, fmt.Errorf("tokenizer unavailable")
		}
		return llm.New(connection).Tokenize(ctx, text, false)
	}, a.roots.Data)
	a.migrateMemoryRecords()
	a.workspaceManager = workspaceinfo.New(a.memoryManager.Dir(), a.memoryManager.DisplayPath)
	a.registry = session.NewRegistry(a.bus, a.writers, a.web.Connection, 0, a.web.ConfigSnapshot)
	a.registry.SetDataRoot(a.paths.Data)
	a.registry.SetMemoryLoader(a.memoryManager.Load)
	a.registry.SetAgentMemoryLoader(a.memoryManager.LoadAgent)
	a.registry.SetMachineMemoryLoader(a.memoryManager.LoadMachine)
	a.registry.SetWorkspaceManager(a.workspaceManager)
	if operatorRoot, err := a.cfg.ResolvedExchangeFolder(); err == nil {
		a.registry.SetOperatorRoot(operatorRoot)
	}
	a.web.SetRegistry(a.registry)
	// The address is built in, so this is normally
	// broker.DefaultURL and a phone can be paired on a fresh install. Constructing the
	// client loads this install's protected identity and any durable pairing. It opens
	// nothing unless a pairing is under way or already exists (2nu (d), 2ob).
	var notificationPhone notifications.Phone
	if address := strings.TrimSpace(a.cfg.Broker.URL); address != "" {
		if brokerClient, brokerErr := webserver.NewBrokerClient(address, a.paths.Data); brokerErr != nil {
			log.Printf("broker: %v", brokerErr)
		} else {
			brokerClient.EnableLAN(runner.LANAllowed, runner.AllowLAN, runner.LANAddressChanges, runner.LANNetworkProfile)
			if runtime.GOOS == "windows" {
				brokerClient.EnableLANRules(runner.LANRuleProfile)
			}
			if address == broker.DefaultURL {
				brokerClient.EnableTickets(a.paths.Data)
			}
			a.web.SetBrokerHost(brokerClient)
			notificationPhone = brokerClient
		}
	}
	notificationStore, err := credential.NewNamed(a.profileRoot, a.cfg.Notifications.DiscordCredential)
	if err != nil {
		startupFatal(err)
	}
	a.notificationStore = notificationStore
	a.notificationManager = notifications.New(a.bus, a.registry.Label, "http://"+a.cfg.Listen)
	if states, stateErr := a.web.ChatNoticeStates(); stateErr != nil {
		log.Printf("load chat notification state: %v", stateErr)
	} else {
		a.notificationManager.SetChatPolicy(states, a.web.SetChatNotice)
	}
	a.notificationManager.SetChannels(desktopNotifier{}, notificationPhone, func(group string) bool {
		settings := a.web.ConfigSnapshot().Notifications
		if !settings.Desktop {
			return false
		}
		switch group {
		case "needs_you":
			return settings.DesktopNeedsYou
		case "finished":
			return settings.DesktopFinished
		case "scheduled":
			return settings.DesktopScheduled
		}
		return true
	})
	if fixture := notificationFixtureURL(); fixture != "" {
		if configureErr := a.notificationManager.ConfigureLoopbackFixture(fixture); configureErr != nil {
			log.Printf("notification acceptance fixture is invalid; notifications disabled: %v", configureErr)
		}
	} else if value, readErr := a.notificationStore.Read(); readErr == nil {
		if configureErr := a.notificationManager.Configure(string(value)); configureErr != nil {
			log.Printf("Discord notification credential is invalid; notifications disabled: %v", configureErr)
		}
	} else if !errors.Is(readErr, credential.ErrNotStored) {
		log.Printf("load Discord notification credential: %v", readErr)
	}
	a.notificationManager.SetLineWriter(func(ctx context.Context, chatID, about string) (string, error) {
		chat, ok := a.registry.Get(chatID)
		if !ok || a.runner == nil {
			return "", errors.New("chat unavailable")
		}
		return a.runner.PhoneLine(ctx, chat, about)
	})
	a.notificationManager.Start(context.Background())
	a.cleanup(a.notificationManager.Close)
	a.web.SetNotifications(a.notificationManager, a.notificationStore)
	a.web.SetWorkspaceState(a.workspaceManager, a.memoryManager)
	a.operatorFiles = operatorfiles.New(a.profileRoot, a.logDir, a.web.ConfigSnapshot)
	if profiles, err := filepath.Glob(filepath.Join(a.paths.Data, "profiles", "*")); err == nil {
		if _, err := operatorfiles.SweepChatExports(append(profiles, a.paths.Data)); err != nil {
			log.Printf("chat export sweep: %v", err)
		}
	}
	a.operatorFiles.SetEventPublisher(func(event events.Event) { a.bus.Publish(event) })
	if err := a.operatorFiles.Ensure(); err != nil {
		startupFatal(err)
	}
	if operatorRoot, err := a.cfg.ResolvedExchangeFolder(); err == nil {
		if _, _, err := a.operatorFiles.MigrateSkillDrafts(a.profileRoot, operatorRoot); err != nil {
			log.Printf("skill draft migration: %v", err)
		}
	}
	if _, err := a.operatorFiles.ApplyRetention(); err != nil {
		log.Printf("apply log retention: %v", err)
	}
	a.web.SetOperatorFiles(a.operatorFiles)
	a.web.ApplyTelemetry()
	a.web.StartUpdater()
	startupApp, parkTelemetry = a.web.App(), a.web.ParkTelemetry
	crashes := pendingCrashReports(a.paths.Data)
	previousCrashed = len(crashes) > 0
	for _, report := range crashes {
		if a.web.QueueStartupTelemetry("error", report.At, report.Data) {
			if err := markCrashReported(report.Path); err != nil {
				log.Printf("mark crash telemetry: %v", err)
			}
		}
	}
	for _, last := range stoppedReports {
		a.web.QueueStartupTelemetry(events.StartupStopped, last.at, map[string]any{"phase": last.phase, "step": last.step, "failure_class": last.failure})
	}
	stoppedReports = nil
	operatorContext, cancelOperatorFiles := context.WithCancel(context.Background())
	a.cleanup(cancelOperatorFiles)
	go a.operatorFiles.RunRetention(operatorContext)
	a.statsManager = stats.New(a.profileRoot, a.registry, a.bus)
	a.web.SetStats(a.statsManager)
	renderer, err := agent.LoadTemplate(filepath.Join(a.paths.Application, "prompts", "system.md"))
	if err != nil {
		startupFatal(err)
	}
	a.renderer = renderer

	if err := a.renderer.LoadDelegate(filepath.Join(a.paths.Application, "prompts", "delegate.md")); err != nil {
		log.Printf("debug: %v", err)
	}
}

func (a *harnessApp) migrateMemoryRecords() {
	if moved, kept, changed, err := a.memoryManager.MigrateRecords(); err != nil {
		log.Printf("memory migration incomplete: %T", err)
	} else if changed && moved+kept > 0 {
		notice := fmt.Sprintf("Memory upgrade moved %d notes to records and kept %d in memory.", moved, kept)
		log.Print(notice)
		a.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": a.cfg.Masked(), "notice": notice}))
	}
}
