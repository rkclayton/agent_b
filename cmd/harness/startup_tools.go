package main

import (
	"context"
	"log"
	"os"
	"path/filepath"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/cron"
	"harness/internal/delivery"
	"harness/internal/entra"
	googleidentity "harness/internal/google"
	"harness/internal/hostplatform"
	"harness/internal/session"
	"harness/internal/tools"
	webserver "harness/internal/web"
)

// wireTools builds the file, shell and service tools, registers them in their fixed order, and
// builds the runner, the scheduler and cron on them.
func (a *harnessApp) wireTools() {
	workspaces := session.NewWorkspaceRegistry()
	coordinator := tools.NewFileCoordinator(workspaces, a.registry.Label, a.bus)
	a.fileUndo = tools.NewFileUndoStore(a.profileRoot) // 2wp: the profile's, as after a switch
	coordinator.SetUndoStore(a.fileUndo)
	a.web.SetFileUndoStore(a.fileUndo)
	// Retire the obsolete machine and user scoped credential blobs on startup.
	for _, name := range []string{".agentb-shell-credential.dpapi", ".agentb-shell-credential-machine.dpapi"} {
		if err := os.Remove(filepath.Join(a.paths.Data, name)); err != nil && !os.IsNotExist(err) {
			log.Printf("retired credential cleanup failed: %T", err)
		}
	}
	fileBoundary := tools.NewFileBoundary()
	fileBoundary.Configure(*a.cfg)
	shellTool := tools.NewShell(a.cfg.Shell)
	coordinator.SetSyntaxShell(shellTool)
	shellTool.SetFileCoordinator(coordinator)
	shellTool.Configure(*a.cfg)
	diagnostics := tools.NewLanguageDiagnostics(shellTool, a.cfg.Tools.Diagnostics)
	a.web.SetLanguageSetup(tools.NewLanguageSetup(diagnostics, a.paths.Application))
	coordinator.SetDiagnostics(diagnostics)
	a.cleanup(func() { diagnostics.Close() })
	if hostplatform.Desktop {
		a.web.CheckSignature()
	}
	// web_search follows fetch_url. It shares that tool's
	// guarded uTLS transport, so the older tools retain their relative order.
	rememberTool := tools.NewRemember(a.memoryManager, a.bus)
	rememberTool.SetConfig(a.web.ConfigSnapshot)
	rememberTool.SetLearned(a.web.Learned)
	recallTool := tools.NewRecall(a.memoryManager, func() tools.ChatHistoryReader { return a.writers })
	recallTool.SetConfig(a.web.ConfigSnapshot)
	recallTool.SetRegistry(a.registry)
	fetchTool := tools.NewFetch(a.cfg.Tools.Fetch)
	if hostplatform.SupportsKeptBrowser {
		if startsHelpers && hostplatform.Desktop {
			if err := removeLegacyBrowserProfiles(a.paths.Data, filepath.Join(os.TempDir(), "agentb-browser")); err != nil {
				log.Printf("browser migration: %v", err)
			}
		}
		a.browser = &keptBrowser{root: a.profileRoot}
		a.web.SetBrowserData(a.browser.Data)
		fetchTool.SetBrowser(a.browser.Fetch)
		a.cleanup(a.browser.Close)
	}
	delegateTool := tools.NewDelegate()
	callServiceTool := tools.NewCallService(a.cfg.Services)
	callServiceTool.SetShell(shellTool)
	a.cleanup(func() { callServiceTool.Close() })
	go callServiceTool.RunMCPMaintenance()
	// the named-credential store lives beside the connection credentials, under
	// the operator data root, and the tool reads it through one seam.
	vault := credential.NewVault(a.paths.Data)
	callServiceTool.SetVault(vault)
	callServiceTool.SetResultSource(a.web.VisualizationSource) // item 348: ids from a retained result
	// item 3c5: saved SSH passwords are no longer kept; one left by an earlier version goes now
	if removed, err := vault.PurgeLogins(); err != nil {
		log.Printf("saved SSH passwords could not be removed: %v", err)
	} else if removed > 0 {
		log.Printf("removed %d saved SSH password logins; AgentB no longer stores SSH passwords", removed)
	}
	entraManager := entra.New(vault)
	callServiceTool.SetTokenProvider("entra", entraManager)
	googleManager := googleidentity.New(vault)
	callServiceTool.SetTokenProvider("google", googleManager)
	a.cronManager = cron.New(a.profileRoot, nil, nil)
	imageTool := tools.NewImage()
	imageTool.SetTiming(a.web.ConfigSnapshot, a.web.RecordImageSample)
	imageTool.SetHealth(a.web.ImageHealth())
	if hostplatform.Desktop {
		imageTool.SetRasterizer(renderPicturePNG)
	} else if hostplatform.SVGRenderingAvailable() {
		imageTool.SetRasterizer(hostplatform.NativeSVGRenderer)
	}
	processTool := tools.NewProcess(shellTool)
	a.cleanup(func() { processTool.KillAll() })
	toolRegistry := registeredToolCatalog(a.cfg, fileBoundary, coordinator, catalogBindings{
		shell: shellTool, fetch: fetchTool, remember: rememberTool, recall: recallTool, delegate: delegateTool,
		service: callServiceTool, image: imageTool, process: processTool, cron: a.cronManager, code: tools.NewCode(diagnostics), source: a.web.VisualizationSource,
		repositories: a.registry.LookupRepository,
		agentSkill:   tools.AgentSkill{Change: a.web.ChangeAgentSkill, Shared: a.web.AgentNetworkOn, ChangeFor: a.web.ChangeSkillFor, Add: a.web.AddSkillFromChat},
		talk:         a.web.AgentNetworkTool(),
	})
	// the threshold under which a PDF is sent inline rather
	// than read from its extracted text.
	agent.SetInlineDocumentLimit(a.cfg.Tools.Attachments.InlineDocumentLimit())
	a.runner = agent.NewRunner(a.bus, toolRegistry, a.renderer, a.web.Connection, a.web.ConfigSnapshot)
	a.runner.SetRecordDirectory(a.memoryManager.RecordIndex)
	callServiceTool.SetHelperResultSource(a.runner.HelperResult) // item 35u: a helper counts its own reads
	a.runner.SetDelegateFileCoordinator(coordinator)
	a.runner.SetTrustedFolderWriter(a.web.TrustFolders)
	a.runner.Gate().SetStandingGrantStore(filepath.Join(a.paths.Data, "standing-grants.json"))
	callServiceTool.SetConnectorWriter(a.web.ApplyConnector)
	webserver.SetCredentialVault(vault)
	webserver.SetIdentityProvider("entra", entraManager)
	webserver.SetIdentityProvider("google", googleManager)
	a.runner.BindDelegate(delegateTool)
	a.runner.SetSessionRenamer(a.registry.RenameBy)
	deliveryManager := delivery.New(a.bus, a.web.ConfigSnapshot)
	a.finished = deliveryManager
	deliveryManager.Profile = a.web.ProfileRoot
	deliveryManager.FolderLabel = a.web.FinishedFolderLabel
	deliveryManager.Style = a.web.FinishedStyle
	a.registry.FinishedChanged = func(row session.ListEntry, deleted bool) {
		if err := deliveryManager.Follow(row, deleted); err != nil {
			log.Printf("finished files: update directory deleted=%t: %v", deleted, err)
		}
	}
	a.runner.SetDeliverer(func(item *session.Session, runID string, files []delivery.Source) delivery.Result {
		return deliveryManager.Deliver(item, runID, files)
	})
	a.scheduler = agent.NewScheduler(a.runner, a.registry, a.bus, a.web.ConfigSnapshot)
	a.scheduled = &scheduledRuns{profile: a.profileRoot, cfg: a.web.ConfigSnapshot, registry: a.registry, scheduler: a.scheduler, bus: a.bus, web: a.web, manager: a.cronManager, service: callServiceTool, gate: a.runner.Gate(), deliver: deliveryManager.Deliver}
	a.cronManager.SetRunner(a.scheduled.run)
	a.cronManager.SetChecker(a.scheduled.check)
	a.web.SetScheduleChecks(callServiceTool)
	a.web.SetCaptureService(callServiceTool)
	a.cronManager.SetHooks(nil, a.scheduled.finish)
	a.cronManager.SetReportPublisher(a.web.PublishOwnedScheduleReport)
	a.web.SetSchedules(a.cronManager)
	a.web.SetRuntime(a.scheduler, a.runner, a.renderer)
	if a.browser != nil {
		a.scheduler.AddRunEnded(a.browser.releaseAfterRun)
	}
	a.web.StartConnectionHealth(context.Background())
}

// nameRetainedChats gives the chats an earlier version failed to name one more try, once (item 3cc).
func (a *harnessApp) nameRetainedChats() {
	marker := filepath.Join(a.profileRoot, "chat-names-v1.done")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cleanup(cancel)
	go func() {
		a.scheduler.NameRetained(ctx)
		if ctx.Err() == nil {
			_ = os.WriteFile(marker, []byte("retained chats named by item 3cc\n"), 0o600)
		}
	}()
}

func (a *harnessApp) startCron() {
	cronContext, cancelCron := context.WithCancel(context.Background())
	cronDone := make(chan struct{})
	a.cleanup(func() { cancelCron(); <-cronDone })
	go func() { defer close(cronDone); a.cronManager.Run(cronContext) }()
}

type catalogBindings struct {
	shell        *tools.Shell
	fetch        *tools.Fetch
	remember     *tools.Remember
	recall       *tools.Recall
	delegate     *tools.Delegate
	service      *tools.CallService
	image        *tools.Image
	process      *tools.Process
	cron         *cron.Manager
	code         *tools.Code
	source       func(*session.Session, string) (string, bool)
	repositories tools.RepositoryLookup
	agentSkill   tools.AgentSkill
	talk         tools.TalkToAgent
}

// registeredToolCatalog fixes the order and wrappers used in every model request.
func registeredToolCatalog(cfg *config.Config, fileBoundary *tools.FileBoundary, coordinator *tools.FileCoordinator, bound catalogBindings) *tools.Registry {
	return tools.New(
		fileBoundary.Wrap(tools.NewReadFile(cfg.Tools.ReadFile)),
		fileBoundary.Wrap(tools.NewListDir(cfg.Tools.ListDir, bound.repositories)),
		fileBoundary.Wrap(tools.NewWriteFile(coordinator)),
		fileBoundary.Wrap(tools.NewEditFile(coordinator)),
		tools.NewSearch(
			fileBoundary.Wrap(tools.NewGrep(cfg.Tools.Grep, cfg.Tools.ListDir)),
			fileBoundary.Wrap(tools.NewGlob(cfg.Tools.FindFiles)),
		),
		bound.shell,
		bound.remember,
		bound.recall,
		bound.fetch,
		tools.NewWebSearch(bound.fetch, cfg.Tools.WebSearch),
		tools.NewRunScript(bound.shell),
		bound.service,
		bound.delegate,
		tools.NewCronjob(bound.cron),
		bound.image,
		tools.NewTodo(),
		tools.NewAsk(),
		bound.process,
		fileBoundary.Wrap(bound.code),
		tools.NewVisualization(bound.source),
		tools.NewAskPhoto(),
		tools.ScheduleState{},
		bound.agentSkill,
		bound.talk,
		tools.AskNetwork{},
		tools.NewScreenPicture(),
	)
}
