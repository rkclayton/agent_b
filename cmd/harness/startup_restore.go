package main

import (
	"errors"
	"log"
	"path/filepath"
	"strings"

	"harness/internal/chatstore"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/projection"
	workspaceinfo "harness/internal/workspace"
)

// onProfileChanged moves the running harness onto another profile's root: its logs, journal,
// projection, files, notifications and retained chats.
func (a *harnessApp) onProfileChanged(nextRoot string) error {
	nextLogDir := a.cfg.LogDir
	if !filepath.IsAbs(nextLogDir) {
		nextLogDir = filepath.Join(nextRoot, nextLogDir)
	}
	nextWriters, openErr := events.NewWriters(nextLogDir)
	if openErr != nil {
		return openErr
	}
	nextWriters.SetRetainedResults(a.writers.RetainedResults())
	nextNotificationStore, openErr := credential.NewNamed(nextRoot, a.cfg.Notifications.DiscordCredential)
	if openErr != nil {
		_ = nextWriters.Close()
		return openErr
	}
	a.memoryManager.SetBaseDir(nextRoot)
	nextWorkspaceManager := workspaceinfo.New(a.memoryManager.Dir(), a.memoryManager.DisplayPath)
	if switchErr := a.registry.SwitchProfile(nextWriters, a.memoryManager.Load, a.memoryManager.LoadAgent, nextWorkspaceManager, nextRoot); switchErr != nil {
		_ = nextWriters.Close()
		a.web.ApplyTelemetry()
		return switchErr
	}
	reclaimRetainedResults(nextWriters)
	if operatorRoot, err := a.cfg.ResolvedExchangeFolder(); err == nil {
		a.registry.SetOperatorRoot(operatorRoot)
	}
	a.web.SetRegistry(a.registry)
	nextProjector := projection.NewStore()
	a.bus.SetDurableSink(retainedSink(nextWriters), applyWithListRecord(nextWriters, nextProjector), nextProjector.MarkStale)
	a.bus.SetTransientSink(nextProjector.ApplyTransient)
	a.web.SetProjection(nextProjector, nextWriters)
	a.migrateMemoryRecords()
	if closeErr := a.writers.Close(); closeErr != nil {
		log.Printf("close previous profile event logs: %v", closeErr)
	}
	a.writers, a.projector = nextWriters, nextProjector
	a.workspaceManager = nextWorkspaceManager
	if a.browser != nil {
		if err := a.browser.SetRoot(nextRoot); err != nil {
			return err
		}
	}
	a.operatorFiles.SetRoot(nextRoot, nextLogDir)
	a.fileUndo.SetRoot(nextRoot)
	if ensureErr := a.operatorFiles.Ensure(); ensureErr != nil {
		return ensureErr
	}
	if operatorRoot, err := a.cfg.ResolvedExchangeFolder(); err == nil {
		if _, _, err := a.operatorFiles.MigrateSkillDrafts(nextRoot, operatorRoot); err != nil {
			return err
		}
	}
	a.statsManager.SetRoot(nextRoot)
	a.notificationStore = nextNotificationStore
	a.web.SetNotifications(a.notificationManager, a.notificationStore)
	if value, readErr := a.notificationStore.Read(); readErr == nil {
		if configureErr := a.notificationManager.Configure(string(value)); configureErr != nil {
			return configureErr
		}
	} else if errors.Is(readErr, credential.ErrNotStored) {
		_ = a.notificationManager.Configure("")
	} else {
		return readErr
	}
	restored, floor, restoreErr := restoreRetainedChats(a.writers, a.registry, a.bus, 0, a.projector)
	if restoreErr != nil {
		return restoreErr
	}
	a.runner.ReserveIDs(floor)
	a.scheduler.ReserveIDs(floor)
	a.registry.RefreshRunnable()
	for _, item := range restored {
		// a message that was queued when the process ended is
		// still queued, in the same place.
		if count := a.scheduler.RestoreQueue(item); count > 0 {
			log.Printf("restored chat %s came back with %d queued message(s), held until your next message", item.ID, count)
		}
	}
	a.web.SetWorkspaceState(nextWorkspaceManager, a.memoryManager)
	a.scheduled.setProfile(nextRoot)
	a.restoreFinished(nextRoot, nextLogDir)
	if err := a.cronManager.SetProfileRoot(nextRoot); err != nil {
		return err
	}
	a.web.ApplyTelemetry()
	return nil
}

func (a *harnessApp) restoreFinished(profile, logs string) {
	if a.finished == nil {
		return
	}
	if err := a.finished.RetryRetirements(profile); err != nil {
		log.Printf("finished files: retry recycling: %v", err)
	}
	if err := a.web.RefreshFinishedFolders(); err != nil {
		log.Printf("finished files: folder labels: %v", err)
	}
	rows := a.registry.ListEntries()
	for _, row := range rows {
		if err := a.finished.Follow(row, false); err != nil {
			log.Printf("finished files: retry directory: %v", err)
		}
	}
	root, err := a.web.ConfigSnapshot().ResolvedExchangeFolder()
	if err != nil {
		log.Printf("finished files: exchange: %v", err)
		return
	}
	paths, err := a.writers.DurableChatPaths()
	if err != nil {
		log.Printf("finished files: read journals: %v", err)
		return
	}
	operational, err := filepath.Glob(filepath.Join(logs, "*.jsonl"))
	if err != nil {
		log.Printf("finished files: find logs: %v", err)
		return
	}
	result, err := a.finished.Migrate(root, profile, append(paths, operational...), rows)
	if err != nil {
		log.Printf("finished files: migration after %d chat and %d older moves: %v", result.Chats, result.Older, err)
	} else if result.Chats+result.Older > 0 {
		log.Printf("finished files: sorted %d chat, %d older, %d untouched", result.Chats, result.Older, result.Untouched)
	}
}

// restoreAtStartup cleans a first run's leftover chat folders, or restores the retained chats
// and their queued messages.
func (a *harnessApp) restoreAtStartup() {
	recordWindowFate("startup: reading retained chats")
	reclaimRetainedResults(a.writers)
	if len(a.cfg.Connections) == 0 {
		paths, cleanupErr := a.writers.DurableChatPaths()
		if cleanupErr != nil {
			startupFatal(cleanupErr)
		}
		var floor int64
		var uncached []string
		for _, path := range paths {
			if row, ok := readRetainedList(a.writers, path); ok {
				floor = max(floor, row.Floor)
			} else {
				uncached = append(uncached, path)
			}
		}
		slimRetainedChats(a.writers, uncached)
		journals := make(map[string]bool, len(paths))
		for _, path := range paths {
			journals[strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))] = true
		}
		store := chatstore.New(a.writers.ChatDir())
		pending, err := store.HasPendingDeletions()
		if err != nil {
			startupFatal(err)
		}
		var cleanup chatstore.CleanupResult
		if pending || len(uncached) != 0 || len(paths) == 0 {
			cleanup, cleanupErr = store.Cleanup(journals, retainedFolderProtection(a.writers, paths))
			if cleanupErr != nil {
				startupFatal(cleanupErr)
			}
		}
		a.registry.ReserveChatIDs(cleanup.IDs)
		for _, path := range uncached {
			snapshot, err := readRetainedProjection(path)
			if err == nil {
				floor = snapshotIDFloor(snapshot, floor)
				if err := writeRetainedList(a.writers, snapshot); err != nil {
					logChatListCacheFailure(snapshot.ID, err)
				}
			}
		}
		if err := a.registry.PersistIDFloor(floor); err != nil {
			startupFatal(err)
		}
		log.Printf("startup chat cleanup: removed %d leftover folder(s)", cleanup.Removed)
		for _, folder := range cleanup.Deferred {
			log.Printf("startup chat cleanup deferred %s: folder could not be removed", folder)
		}
		for _, folder := range cleanup.Protected {
			log.Printf("startup chat cleanup kept %s: folder may be used by a retained chat", folder)
		}
		for _, path := range cleanup.Kept {
			relative, _ := filepath.Rel(a.writers.ChatDir(), path)
			log.Printf("startup chat cleanup kept %s: no recorded deletion", relative)
		}
		log.Printf("first-run setup required: no model connections are configured")
		return
	}
	mainAgentID := a.cfg.DefaultAgentID()
	if ready, reason := a.registry.AgentRunnable(mainAgentID); ready {
		log.Printf("startup agent %s ready from saved capabilities", mainAgentID)
	} else {
		log.Printf("startup agent %s not runnable: %s; use Connections > Test", mainAgentID, reason)
	}
	a.phases.mark("before restore")
	// restoreRetainedChats computes the id floor from the same projection it
	// restores.
	restored, floor, restoreErr := restoreRetainedChats(a.writers, a.registry, a.bus, 0, a.projector)
	if restoreErr != nil {
		startupFatal(restoreErr)
	}
	a.phases.mark("restore retained chats")
	a.runner.ReserveIDs(floor)
	a.scheduler.ReserveIDs(floor)
	a.registry.RefreshRunnable()
	for _, item := range restored {
		if count := a.scheduler.RestoreQueue(item); count > 0 {
			log.Printf("restored chat %s came back with %d queued message(s), held until your next message", item.ID, count)
		}
	}
}

func reclaimRetainedResults(writers *events.Writers) {
	if err := writers.RetainedResults().ReclaimUnjournaled(writers.ChatDir()); err != nil {
		log.Printf("Retained result cleanup could not finish: %v", err)
	}
}

// The expensive work is lazy. Only a folder that might be removed needs its
// overlap with the remaining journals checked.
func retainedFolderProtection(writers *events.Writers, paths []string) func(string) (bool, error) {
	var loaded bool
	var workspaces []string
	var loadErr error
	return func(folder string) (bool, error) {
		if !loaded {
			loaded = true
			for _, journal := range paths {
				view, err := readRetainedProjection(journal)
				if err != nil {
					loadErr = err
					break
				}
				workspace := view.WorkspaceDir
				if workspace == "" {
					workspace = view.Workspace
				}
				if resolved, err := filepath.EvalSymlinks(workspace); err == nil {
					workspace = resolved
				}
				if workspace != "" {
					workspaces = append(workspaces, workspace)
				}
			}
		}
		if loadErr != nil {
			return false, loadErr
		}
		for _, workspace := range workspaces {
			if relative, err := filepath.Rel(folder, workspace); err == nil && filepath.IsLocal(relative) {
				return true, nil
			}
		}
		return false, nil
	}
}
