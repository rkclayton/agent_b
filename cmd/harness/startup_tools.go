package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/cron"
	"harness/internal/delivery"
	"harness/internal/entra"
	"harness/internal/events"
	googleidentity "harness/internal/google"
	"harness/internal/hardening"
	"harness/internal/hostplatform"
	"harness/internal/serviceaccount"
	"harness/internal/session"
	"harness/internal/signing"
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
	// the store is pinned to the service account it holds the
	// password for, so a machine-scoped blob's access list can name that account
	// and the read-side check can insist on it.
	credentialStore := credential.New(a.paths.Data).ForAccount(credential.ServiceAccount)
	fileIdentity := tools.NewFileIdentity(credentialStore)
	fileIdentity.Configure(*a.cfg)
	shellTool := tools.NewShell(a.cfg.Shell)
	coordinator.SetSyntaxShell(shellTool)
	shellTool.SetFileCoordinator(coordinator)
	shellTool.Configure(*a.cfg)
	shellTool.SetCredentialStore(credentialStore)
	diagnostics := tools.NewLanguageDiagnostics(shellTool, a.cfg.Tools.Diagnostics)
	a.web.SetLanguageSetup(tools.NewLanguageSetup(diagnostics, a.paths.Application))
	coordinator.SetDiagnostics(diagnostics)
	a.cleanup(func() { diagnostics.Close() })
	a.web.SetShellSecurity(credentialStore, shellTool)
	a.web.SetServiceAccountManager(serviceaccount.NewNative())
	if a.cfg.Shell.ServiceAccount.Enabled {
		migrationContext, cancelMigration := context.WithTimeout(context.Background(), 30*time.Second)
		migrationErr := a.web.ReconcileServiceIdentityAtStartup(migrationContext)
		cancelMigration()
		if migrationErr != nil {
			log.Printf("disable unready service identity during update: %v", migrationErr)
		}
		*a.cfg = a.web.ConfigSnapshot()
	}
	fileIdentity.Configure(*a.cfg)
	shellTool.SetIdentityReporter(func(status tools.ShellIdentityStatus) {
		a.bus.Publish(events.New(events.ShellIdentity, "", "", status))
	})
	hardeningManager := hardening.NewNative()
	a.web.SetHardeningManager(hardeningManager)
	a.registry.SetRepositoryAccess(func(repository string) error {
		account := a.web.ConfigSnapshot().Shell.ServiceAccount
		if !account.Enabled {
			return nil
		}
		grantContext, cancelGrant := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancelGrant()
		return hardeningManager.GrantRepository(grantContext, account.Account, repository)
	}, func(repository string) error {
		account := a.web.ConfigSnapshot().Shell.ServiceAccount.Account
		if account == "" {
			return nil
		}
		revokeContext, cancelRevoke := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancelRevoke()
		return hardeningManager.RevokeRepository(revokeContext, account, repository)
	})
	if hostplatform.Desktop {
		a.web.SetSigningManager(signing.New(filepath.Join(a.paths.Application, "scripts", "manage-signing.ps1")))
		// inspecting the installed signatures runs PowerShell and used to
		// hold the port closed for seconds — on a fresh root with no chats at all
		// it was most of the 8.1 s before listen. It is not needed to serve a
		// request: Settings reads the state when it is ready, the same treatment
		// the probes get. Nothing waits on it, and a failure is still said.
		go func() {
			signingContext, cancelSigning := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancelSigning()
			if err := a.web.RefreshSigningState(signingContext); err != nil {
				log.Printf("inspect installed signatures: %v", err)
			}
		}()
	}
	// web_search follows fetch_url. It shares that tool's
	// guarded uTLS transport, so the older tools retain their relative order.
	rememberTool := tools.NewRemember(a.memoryManager, a.bus)
	rememberTool.SetConfig(a.web.ConfigSnapshot)
	recallTool := tools.NewRecall(a.memoryManager, func() tools.ChatHistoryReader { return a.writers })
	recallTool.SetConfig(a.web.ConfigSnapshot)
	recallTool.SetRegistry(a.registry)
	fetchTool := tools.NewFetch(a.cfg.Tools.Fetch)
	if hostplatform.Desktop {
		if !strings.HasSuffix(strings.ToLower(os.Args[0]), ".test.exe") {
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
	shellTool.SetLoginVault(vault)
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
	}
	processTool := tools.NewProcess(shellTool)
	a.cleanup(func() { processTool.KillAll() })
	toolRegistry := registeredToolCatalog(a.cfg, fileIdentity, coordinator, catalogBindings{
		shell: shellTool, fetch: fetchTool, remember: rememberTool, recall: recallTool, delegate: delegateTool,
		service: callServiceTool, image: imageTool, process: processTool, cron: a.cronManager, code: tools.NewCode(diagnostics), source: a.web.VisualizationSource,
		repositories: a.registry.LookupRepository,
		agentSkill:   a.web.ChangeAgentSkill,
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
	a.runner.SetDeliverer(func(item *session.Session, runID string, files []delivery.Source) delivery.Result {
		return deliveryManager.Deliver(item, runID, files)
	})
	a.scheduler = agent.NewScheduler(a.runner, a.registry, a.bus, a.web.ConfigSnapshot)
	a.scheduled = &scheduledRuns{profile: a.profileRoot, cfg: a.web.ConfigSnapshot, registry: a.registry, scheduler: a.scheduler, bus: a.bus, web: a.web, manager: a.cronManager, deliver: deliveryManager.Deliver}
	a.cronManager.SetRunner(a.scheduled.run)
	a.cronManager.SetHooks(nil, a.scheduled.finish)
	a.cronManager.SetReportPublisher(a.web.PublishOwnedScheduleReport)
	a.web.SetSchedules(a.cronManager)
	a.web.SetRuntime(a.scheduler, a.runner, a.renderer)
	a.web.StartConnectionHealth(context.Background())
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
	agentSkill   func(context.Context, *session.Session, string, string, string) (string, string, error)
}

// registeredToolCatalog fixes the order and wrappers used in every model request.
func registeredToolCatalog(cfg *config.Config, fileIdentity *tools.FileIdentity, coordinator *tools.FileCoordinator, bound catalogBindings) *tools.Registry {
	return tools.New(
		fileIdentity.Wrap(tools.NewReadFile(cfg.Tools.ReadFile)),
		fileIdentity.Wrap(tools.NewListDir(cfg.Tools.ListDir, bound.repositories)),
		fileIdentity.Wrap(tools.NewWriteFile(coordinator)),
		fileIdentity.Wrap(tools.NewEditFile(coordinator)),
		tools.NewSearch(
			fileIdentity.Wrap(tools.NewGrep(cfg.Tools.Grep, cfg.Tools.ListDir)),
			fileIdentity.Wrap(tools.NewGlob(cfg.Tools.FindFiles)),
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
		fileIdentity.Wrap(bound.code),
		tools.NewVisualization(bound.source),
		tools.NewAskPhoto(),
		tools.ScheduleState{},
		tools.AgentSkill{Change: bound.agentSkill},
	)
}
