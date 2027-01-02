package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"harness/internal/broker"
	"harness/internal/buildinfo"
	"harness/internal/chatstore"
	"harness/internal/config"
	contextmgr "harness/internal/context"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/hostplatform"
	"harness/internal/permissionpolicy"
	"harness/internal/projection"
	"harness/internal/recorder"
	"harness/internal/runner"
	"harness/internal/session"
	"harness/internal/tools"
	"harness/internal/updater"
	webserver "harness/internal/web"
)

func verifyRunnerSignature(path string) error {
	signature, err := updater.InspectSignature(path)
	if err != nil || signature.Status != "Valid" {
		return errors.New("runner executable signature could not be verified")
	}
	return nil
}

func main() {
	if !runPortableUpdateHelper() {
		hostplatform.RunMain(runApplication)
	}
}

func runApplication() {
	if len(os.Args) == 4 && os.Args[1] == "runner-update" {
		if err := runner.Update(os.Args[2], os.Args[3], verifyRunnerSignature); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "runner-remove" {
		if err := runner.Remove(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "lan-allow" {
		if err := runner.AddLANRule(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "runner-install" {
		if err := runner.Install(os.Args[2], os.Args[3], verifyRunnerSignature); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "runner-service" {
		if err := runner.ServiceMain(os.Args[2], os.Args[3]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if executable, err := os.Executable(); err == nil {
		_ = os.Setenv("AGENTB_EXE", executable)
	}
	if len(os.Args) > 1 && os.Args[1] == "browser" {
		os.Exit(runBrowserCommand(os.Args[2:]))
	}
	if len(os.Args) == 3 && os.Args[1] == "broker-uninstall" {
		os.Exit(runBrokerUninstall(os.Args[2]))
	}
	if setupExecutable(os.Args[0]) {
		if err := validateSetupArguments(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	if err := startupElevationError(processIsElevated() && !allUsersInstallRequested(os.Args[0], os.Args[1:]) && !uninstallRequested(os.Args[1:])); err != nil {
		log.Fatal(err)
	}
	// where the two minutes go, measured on every start.
	phases := newStartupPhases()
	startupTimer = phases
	flags := parseLaunchFlags()
	if runOneShotMode(flags) {
		return
	}
	if err := os.Setenv(browserOwnerEnv, fmt.Sprintf("%d:%d", os.Getpid(), processCreated(os.Getpid()))); err != nil {
		log.Printf("record workspace browser owner: %v", err)
	}
	// Item 2wm: the composition root. Each step takes what an earlier one made and keeps its
	// order and its log lines; the cleanups run in the order the defers they replace ran.
	a := &harnessApp{flags: flags, phases: phases}
	if !a.prepareLaunch() {
		return
	}
	a.loadConfig()
	runner.RecoverLeases(filepath.Join(a.paths.Data, "runner-leases"))
	policy := permissionpolicy.Read()
	if runner.OwnsInstallation() && (runner.Enabled() || policy.Default == permissionpolicy.Contained) {
		go func() {
			if err := runner.EnsureStarted(context.Background(), policy.RunnerAccount); err != nil {
				log.Printf("runner start failed: %T", err)
			}
		}()
		defer func() {
			if err := runner.StopService(); err != nil {
				log.Printf("runner stop failed: %T", err)
			}
		}()
	}
	if a.serveReplay() {
		return
	}
	defer a.close()
	a.openJournal()
	a.wireServices()
	a.wireTools()
	a.web.SetProfileChanged(a.onProfileChanged)
	// The exit and update questions share the run list and the graceful exit.
	appCloseGuard = a.web.AppCloseRequested
	remindTrayHide = func() { a.remindWindowInTray() }
	endRunsBeforeExit = func() { a.web.EndRunsForAppClose() }
	a.web.SetAppQuit(func() {
		if appQuitRequest != nil {
			appQuitRequest()
		}
	})
	initialize := func() {
		a.restoreAtStartup()
		a.web.ResumeAgentMail()
		a.restoreFinished(a.profileRoot, a.logDir)
		a.web.StartCaptureWatch()
		a.startCron()
		a.nameRetainedChats()
		writePortableReady(a.paths.Data)
		if hostWindowMode {
			go updater.PruneSetups(a.paths.Data, buildinfo.Tag)
		}
	}
	if err := serve(a.cfg, a.web.Handler(), newLifetime(a.paths.Data, time.Now), a.paths.Application, a.web.BrowserBootstrapToken(), initialize); err != nil {
		startupFatal(err)
	}
}

// rules: PC removal
func runBrokerUninstall(dataRoot string) int {
	var settings struct{ Broker config.Broker }
	settings.Broker.URL = broker.DefaultURL
	raw, err := os.ReadFile(filepath.Join(dataRoot, "harness.json"))
	if err != nil || json.Unmarshal(raw, &settings) != nil || strings.TrimSpace(settings.Broker.URL) == "" {
		return 4
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = webserver.RetireBrokerInstallation(ctx, settings.Broker.URL, dataRoot)
	var refusal *broker.Problem
	switch {
	case err == nil:
		return 0
	case errors.Is(err, credential.ErrNotStored):
		return 3
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return 5
	case errors.As(err, &refusal):
		return 6
	default:
		return 4
	}
}

type hostWindowActionSetter interface {
	SetHostWindowAction(func(string, string) bool)
}

// Every server can be asked to open its window by a later launch, so every
// server must also own that window's page actions. The process's initial flags
// decide when the window opens, not whether its buttons work afterward.
func attachHostWindowActions(server hostWindowActionSetter) {
	server.SetHostWindowAction(requestHostWindowAction)
}

func allUsersInstallRequested(executable string, arguments []string) bool {
	hasInstall, allUsers := setupExecutable(executable), false
	for _, argument := range arguments {
		switch flagName(argument) {
		case "install":
			hasInstall = true
		case "all-users":
			allUsers = true
		}
	}
	return hasInstall && allUsers
}

func uninstallRequested(arguments []string) bool {
	for _, argument := range arguments {
		if argument == "--uninstall" || argument == "--uninstall-worker" {
			return true
		}
	}
	return false
}

func setupExecutable(path string) bool {
	// Setup names are a Windows contract even when this pure parser is tested
	// on a Unix CI runner, where filepath.Base does not recognize backslashes.
	name := strings.ToLower(filepath.Base(strings.ReplaceAll(path, `\`, "/")))
	if name == "agent_b-setup.exe" {
		return true
	}
	const prefix = "agent_b-setup ("
	const suffix = ").exe"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
		return false
	}
	number := name[len(prefix) : len(name)-len(suffix)]
	if number == "" {
		return false
	}
	for _, digit := range number {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// AGENTB_UPDATE_SOURCE_URL lets an organisation publish the same release API
// shape at its own HTTPS endpoint. The downloaded release.json digest and the
// Authenticode verification remain mandatory on that path.
// AGENTB_UPDATE_FIXTURE_URL is an acceptance-only seam. It is deliberately
// limited to loopback so an inherited environment cannot redirect the product's
// release trust path to another public host.
func updateLatestURL() string {
	if raw := strings.TrimSpace(os.Getenv("AGENTB_UPDATE_SOURCE_URL")); raw != "" {
		endpoint, err := url.Parse(raw)
		if err == nil && endpoint.Scheme == "https" && endpoint.Hostname() != "" && endpoint.User == nil && endpoint.Fragment == "" {
			return endpoint.String()
		}
	}
	raw := strings.TrimSpace(os.Getenv("AGENTB_UPDATE_FIXTURE_URL"))
	if raw == "" {
		return updater.LatestReleaseURL
	}
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Scheme != "http" || endpoint.User != nil || endpoint.Fragment != "" {
		return updater.LatestReleaseURL
	}
	host := net.ParseIP(endpoint.Hostname())
	if host == nil || !host.IsLoopback() {
		return updater.LatestReleaseURL
	}
	return endpoint.String()
}

// AGENTB_NOTIFICATION_FIXTURE_URL is an acceptance-only seam. Like the update
// fixture above, it cannot name another machine or a public host.
func notificationFixtureURL() string {
	raw := strings.TrimSpace(os.Getenv("AGENTB_NOTIFICATION_FIXTURE_URL"))
	if raw == "" {
		return ""
	}
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Scheme != "http" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return ""
	}
	host := net.ParseIP(endpoint.Hostname())
	if host == nil || !host.IsLoopback() {
		return ""
	}
	return endpoint.String()
}

// Restore journals directly, with list records allowing idle chats to stay deferred.
func restoreProjections(writers *events.Writers, paths []string, reportFailure ...func(string, error)) (map[string]projection.Snapshot, string, int, error) {
	sessions, cacheDir, hits, err := readRetainedProjections(writers, paths, reportFailure...)
	projection.PruneCachedSnapshots(cacheDir, paths)
	return sessions, cacheDir, hits, err
}

func readRetainedProjections(writers *events.Writers, paths []string, reportFailure ...func(string, error)) (map[string]projection.Snapshot, string, int, error) {
	cacheDir := writers.ProjectionCacheDir()
	sessions := make(map[string]projection.Snapshot, len(paths))
	hits := 0
	snapshots, failures := make([]projection.Snapshot, len(paths)), make([]error, len(paths))
	eachJournal(paths, func(index int, path string) {
		if !projection.UnchangedRestoreFailure(cacheDir, path) {
			snapshots[index], failures[index] = readRetainedProjection(path)
		}
	})
	for index, path := range paths {
		if err := failures[index]; err != nil {
			if len(reportFailure) > 0 {
				reportFailure[0](path, err)
				continue
			}
			return nil, cacheDir, hits, fmt.Errorf("load retained chats: %w", err)
		}
		if snapshots[index].ID != "" {
			sessions[snapshots[index].ID] = snapshots[index]
		}
	}
	return sessions, cacheDir, hits, nil
}

// eachJournal runs work for every journal, three at a time: each is read whole into memory,
// so the cap bounds what a start holds (item 3ci: one after another, three took 15 s).
func eachJournal(paths []string, work func(int, string)) {
	var running sync.WaitGroup
	slots := make(chan struct{}, 3)
	for index, path := range paths {
		slots <- struct{}{}
		running.Add(1)
		go func() {
			defer func() { <-slots; running.Done() }()
			work(index, path)
		}()
	}
	running.Wait()
}

func readRetainedProjection(path string) (projection.Snapshot, error) {
	id := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	started := time.Now()
	snapshot, count, err := projection.ProjectFileMeasured(path)
	if err != nil {
		return projection.Snapshot{}, err
	}
	snapshot.ID, snapshot.LogPath = id, path
	log.Printf("chat opened: id=%s journal_bytes=%d events=%d source=journal ms=%d", id, snapshot.Cursor.Offset, count, time.Since(started).Milliseconds())
	return snapshot, nil
}

func logChatListCacheFailure(id string, err error) {
	log.Printf("chat list cache not written for %s: %v", id, err)
}

// restoreRetainedChats restores every retained chat and returns the id floor
// past everything it holds, including ids it re-minted.
func restoreRetainedChats(writers *events.Writers, registry *session.Registry, bus *events.Bus, floor int64, live ...*projection.Store) ([]*session.Session, int64, error) {
	paths, err := writers.DurableChatPaths()
	if err != nil {
		return nil, floor, err
	}
	hadDurable := len(paths) > 0
	lazy := len(live) > 0 && live[0] != nil && hadDurable
	deferred := make(map[string]cachedChatListRecord)
	candidates := paths
	if lazy {
		pending, err := filepath.Glob(events.PendingChatPath(writers.ChatDir(), "*"))
		if err != nil {
			return nil, floor, err
		}
		dirty := map[string]bool{}
		for _, flight := range pending {
			dirty[strings.TrimSuffix(strings.TrimPrefix(filepath.Base(flight), ".chat-flight-"), ".jsonl")] = true
		}
		candidates = make([]string, 0, len(paths))
		for _, path := range paths {
			record, ok := readRetainedList(writers, path)
			if !ok || dirty[record.View.ID] {
				candidates = append(candidates, path)
				continue
			}
			deferred[path] = record
			floor = max(floor, record.Floor)
		}
	}
	slimRetainedChats(writers, candidates, func(snapshot projection.Snapshot) bool {
		_, err := time.Parse(time.RFC3339Nano, snapshot.CreatedAt)
		return err == nil
	})
	store := chatstore.New(writers.ChatDir())
	deleting, err := store.HasPendingDeletions()
	if err != nil {
		return nil, floor, err
	}
	var repairs []string
	if !lazy || len(deferred) == 0 || deleting {
		journals := make(map[string]bool, len(paths))
		for _, path := range paths {
			journals[strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))] = true
		}
		cleanup, err := chatstore.New(writers.ChatDir()).Cleanup(journals, retainedFolderProtection(writers, paths))
		if err != nil {
			return nil, floor, err
		}
		registry.ReserveChatIDs(cleanup.IDs)
		log.Printf("startup chat cleanup: removed %d leftover folder(s)", cleanup.Removed)
		for _, folder := range cleanup.Deferred {
			log.Printf("startup chat cleanup deferred %s: folder could not be removed", folder)
		}
		for _, folder := range cleanup.Protected {
			log.Printf("startup chat cleanup kept %s: folder may be used by a retained chat", folder)
		}
		for _, path := range cleanup.Kept {
			relative, _ := filepath.Rel(writers.ChatDir(), path)
			log.Printf("startup chat cleanup kept %s: no recorded deletion", relative)
		}

	}
	candidates, repairs = repairRetainedChats(writers, registry, candidates)
	if len(repairs) > 0 {
		paths = append([]string(nil), candidates...)
		for path := range deferred {
			paths = append(paths, path)
		}
	}
	if !hadDurable {
		paths, err = writers.LatestOperationalSessionPaths()
		if err != nil {
			return nil, floor, err
		}
	}
	if len(paths) == 0 {
		return nil, floor, registry.PersistIDFloor(floor)
	}
	reportFailure := func(path string, err error) { reportRetainedFailure(writers, bus, path, err) }
	eager := candidates
	if !hadDurable {
		eager = paths
	}
	// Write each recovered idle row before reading the next journal. An
	// interrupted upgrade resumes from the first row without a valid record.
	if lazy && len(eager) > 16 {
		needsRestore := make([]string, 0)
		for index, path := range eager {
			if projection.UnchangedRestoreFailure(writers.ProjectionCacheDir(), path) {
				continue
			}
			view, err := readRetainedProjection(path)
			if err != nil {
				reportFailure(path, err)
				continue
			}
			if err := writeRetainedList(writers, view); err != nil {
				logChatListCacheFailure(view.ID, err)
			}
			if record, ok := readRetainedList(writers, path); ok {
				deferred[path] = record
				floor = max(floor, record.Floor)
			} else {
				needsRestore = append(needsRestore, path)
			}
			if (index+1)%16 == 0 {
				log.Printf("chat list recovery: %d of %d journals checked", index+1, len(eager))
			}
		}
		eager = needsRestore
	}
	sessions, cacheDir, hits, err := readRetainedProjections(writers, eager, reportFailure)
	projection.PruneCachedSnapshots(cacheDir, paths)
	if err != nil {
		return nil, floor, err
	}
	startupTimer.mark("parse and project journals")
	log.Printf("startup projections: %d chat(s), %d read from the projection cache, %d projected from the journal", len(sessions), hits, len(sessions)-hits)
	replay := &projection.Replay{Sessions: sessions}
	ids := make([]string, 0, len(replay.Sessions))
	for id := range replay.Sessions {
		ids = append(ids, id)
	}
	registry.ReserveChatIDs(ids)
	// the floor is taken over EVERY restored chat before the first
	// remint, because a remint in s1 must not collide with an id s9 already holds.
	// It used to be a second full projection of the same journals (retainedIDFloor,
	// now gone); it is a pass over the snapshots this function already has.
	for _, id := range ids {
		floor = snapshotIDFloor(replay.Sessions[id], floor)
	}
	sort.Strings(ids)
	result := make([]*session.Session, 0, len(ids))
	for _, id := range ids {
		snapshot := replay.Sessions[id]
		item, nextFloor, derived, restoreErr := restoreProjectedChat(registry, bus, snapshot, floor)
		floor = nextFloor
		if restoreErr != nil {
			reportFailure(snapshot.LogPath, restoreErr)
			continue
		}
		if derived != "" {
			repairs = append(repairs, fmt.Sprintf("chat %s had no creation time and takes its first record's %s", id, derived))
		}
		if len(live) != 0 && hadDurable {
			if err := writeRetainedList(writers, snapshot); err != nil {
				logChatListCacheFailure(id, err)
			}
		}
		result = append(result, item)
	}
	if len(repairs) > 0 {
		log.Printf("startup repair: %s", strings.Join(repairs, "; "))
	}
	for path, record := range deferred {
		registerDeferredChat(writers, registry, bus, live[0], path, record, floor, reportFailure)
	}
	startupTimer.mark("register restored sessions")
	return result, floor, registry.PersistIDFloor(floor)
}

func reportRetainedFailure(writers *events.Writers, bus *events.Bus, path string, err error) {
	id := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if cacheErr := projection.RecordRestoreFailure(writers.ProjectionCacheDir(), path); cacheErr != nil {
		log.Printf("could not record restore failure for %s: %v", id, cacheErr)
	}
	log.Printf("retained chat %s was not restored and was left on disk: %v", id, err)
	bus.Publish(events.New(events.SessionRestoreFailed, id, "", map[string]any{"session_id": id, "error": err.Error()}))
}

func restoreProjectedChat(registry *session.Registry, bus *events.Bus, snapshot projection.Snapshot, floor int64) (*session.Session, int64, string, error) {
	operational := snapshot
	// The operational session has no projected transcript or event timeline.
	// Both remain available to restore the view and recover interrupted runs.
	operational.Chat, operational.Timeline = nil, nil
	encoded, marshalErr := json.Marshal(operational)
	if marshalErr != nil {
		return nil, floor, "", marshalErr
	}
	var saved session.Snapshot
	if unmarshalErr := json.Unmarshal(encoded, &saved); unmarshalErr != nil {
		return nil, floor, "", unmarshalErr
	}
	// A RUN THE PROCESS DIED IN IS CLOSED HERE, and the item
	// asked me to verify this already happened. It did not. The projector
	// takes `run.status` from `run.started` and `run.stopped`, so a journal
	// that stops on a `model.delta` — which is exactly what the user's
	// chat s34 does, run r643 started at 08:09:04 and 6,544 deltas in when
	// the drag killed the process — projects as STILL RUNNING, and stayed
	// that way on every later start. A chat that claims to be thinking
	// forever is worse than one that says it was cut.
	saved.RestoreConfiguredTools = snapshot.LegacyFolderTools
	saved.PromptAddendum = snapshot.SessionPrompt
	for _, entry := range snapshot.Chat {
		if entry.Type == "notice" && entry.Text == session.DeletedAgentNotice {
			saved.DeletedAgentNoticed = true
			break
		}
	}
	saved.Tasks = projection.LastTaskItems(snapshot.Chat)
	saved.ExternalContentSeen = snapshot.ExternalContentSeen
	saved.Permissions, saved.Thinking = snapshot.Permissions, snapshot.Thinking
	saved.OutsideSource, saved.UntrustedConfirmOff = snapshot.OutsideSource, snapshot.UntrustedConfirmOff
	cutRunID := ""
	if liveRunStatuses[saved.Run.Status] {
		cutRunID = saved.Run.RunID
	}
	saved.Run = closeRunCutByProcessDeath(saved.Run, snapshot.Timeline)
	// A journal that starts with no creation record takes its first record's time, at every
	// restore and with no write to it; the restore's own record then carries it (30u).
	derived := ""
	if _, parseErr := time.Parse(time.RFC3339Nano, saved.CreatedAt); parseErr != nil {
		if kind, first := firstJournalRecord(snapshot.LogPath); kind != events.SessionCreated && first != "" {
			derived = first
			saved.CreatedAt, saved.Scratch = derived, saved.Scratch || saved.WorkspaceDir+saved.Workspace == ""
		}
	}
	// anchored by rule 3: results older than the newest
	// user message the journal names — surviving or folded — come back as
	// their elision stubs; the JSONL keeps the bytes.
	saved.Messages = contextmgr.StubResultsBefore(saved.Messages, newestRunUserMessage(snapshot.Timeline), config.Defaults("").Tools.ReadFile.DefaultLimit)
	// rule 7: a repeated id gets a new one once, with a journal note.
	var reminted []contextmgr.Remint
	saved.Messages, reminted, floor = contextmgr.RemintDuplicateIDs(saved.Messages, floor)
	item, restoreErr := registry.RestoreWithTranscript(saved, snapshot.Chat, snapshot.RetainedToolWorkspaces())
	if restoreErr != nil {
		return nil, floor, "", restoreErr
	}
	if derived != "" {
		if _, err := bus.PublishWithError(events.New(events.SessionUpdated, item.ID, "", map[string]any{
			"created_at": saved.CreatedAt, "scratch": saved.Scratch,
		})); err != nil {
			return nil, floor, "", err
		}
	}
	if cutRunID != "" {
		// item 36r: the record the ended process could not write, written by this start.
		bus.Publish(events.New(events.RunStopped, item.ID, cutRunID, map[string]any{"run_id": cutRunID, "reason": saved.Run.LastStopReason, "terminal_reason": "application-closed", "detail": saved.Run.LastStopDetail, "turns": 0, "queue_held": false, "written_at_start": true}))
	}
	if len(reminted) > 0 {
		changes := make([]any, 0, len(reminted))
		for _, change := range reminted {
			changes = append(changes, map[string]any{"index": change.Index, "from": change.From, "to": change.To})
		}
		bus.Publish(events.New(events.MessagesReminted, item.ID, "", map[string]any{"reminted": changes}))
	}
	return item, floor, derived, nil
}

// repairRetainedChats mends, once, the two records that failed to restore at
// every launch (item 30u). It moves or renames folders and copies or starts
// journals; it never edits or deletes one. A journal with no creation record has
// its remembered failure forgotten, and the restore supplies the time.
func repairRetainedChats(writers *events.Writers, registry *session.Registry, paths []string) ([]string, []string) {
	chats, cache, repairs := writers.ChatDir(), writers.ProjectionCacheDir(), []string(nil)
	var entries []chatstore.Entry
	for _, path := range paths {
		id := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if projection.UnchangedRestoreFailure(cache, path) {
			if kind, _ := firstJournalRecord(path); kind != events.SessionCreated {
				_ = projection.ClearRestoreFailure(cache, path)
			}
		}
		legacy := filepath.Join(filepath.Dir(chats), "scratch", id)
		info, err := os.Lstat(legacy)
		if err != nil || !info.IsDir() {
			continue
		}
		if entries == nil {
			if entries, err = chatstore.New(chats).Scan(); err != nil {
				log.Printf("startup repair skipped: %v", err)
				return paths, repairs
			}
		}
		var visible *chatstore.Entry
		for index := range entries {
			if entries[index].Metadata.ID == id {
				visible = &entries[index]
			}
		}
		if visible == nil {
			continue
		}
		// NEWER is the later creation time: the visible folder's chat.json, and the
		// old folder's own chat.json when it has one, else its modification time.
		fresh, err := registry.AllocateChatID()
		if err != nil {
			log.Printf("startup repair skipped: reserve chat ID: %v", err)
			return paths, repairs
		}
		older, created := legacy, info.ModTime().UTC()
		if metadata, metaErr := chatstore.ReadMetadata(legacy); metaErr == nil {
			created = metadata.Created
		}
		freshPath := filepath.Join(chats, fresh+".jsonl")
		if created.After(visible.Metadata.Created) {
			// The old folder is newer and keeps the id; the visible one becomes the new
			// chat with a byte copy of the journal it was bound to.
			older = visible.Path
			metadata := visible.Metadata
			metadata.ID = fresh
			err = copyNewFile(path, freshPath)
			if err == nil {
				err = chatstore.WriteMetadata(visible.Path, metadata)
			}
		} else {
			name, nameErr := chatstore.AvailableName(chats, visible.Metadata.Label)
			destination := filepath.Join(chats, name)
			if err = nameErr; err == nil {
				err = os.Rename(legacy, destination)
			}
			if err == nil {
				older = destination
				err = chatstore.WriteMetadata(destination, chatstore.Metadata{ID: fresh, Created: created, Label: visible.Metadata.Label})
			}
			if err == nil {
				seed, _ := json.Marshal(events.New(events.SessionCreated, fresh, "", map[string]any{"session": map[string]any{"id": fresh, "label": visible.Metadata.Label, "created_at": created.Format(time.RFC3339Nano), "scratch": true, "run": map[string]any{"status": "idle"}}}))
				err = writeNewFile(freshPath, append(seed, '\n'))
			}
		}
		if err != nil {
			log.Printf("startup repair of chat %s left it as it was: %v", id, err)
			continue
		}
		_ = projection.ClearRestoreFailure(cache, path)
		paths = append(paths, freshPath)
		relative, _ := filepath.Rel(filepath.Dir(chats), older)
		repairs = append(repairs, fmt.Sprintf("chat %s was in two places; the newer keeps %s and %s is now chat %s", id, id, relative, fresh))
	}
	return paths, repairs
}

// firstJournalRecord gives a journal's first record type and its first valid time.
func firstJournalRecord(path string) (string, string) {
	file, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer file.Close()
	decoder, kind := json.NewDecoder(file), ""
	for {
		var record struct{ Type, TS string }
		if decoder.Decode(&record) != nil {
			return kind, ""
		}
		if kind == "" {
			kind = record.Type
		}
		if stamp, err := time.Parse(time.RFC3339Nano, record.TS); err == nil {
			return kind, stamp.UTC().Format(time.RFC3339Nano)
		}
	}
}

func copyNewFile(source, destination string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return writeNewFile(destination, data)
}

func writeNewFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

func slimRetainedChats(writers *events.Writers, paths []string, eligible ...func(projection.Snapshot) bool) int {
	var processed atomic.Int32
	eachJournal(paths, func(_ int, path string) {
		if projection.UnchangedRestoreFailure(writers.ProjectionCacheDir(), path) {
			return
		}
		id := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		pending := events.PendingChatPath(writers.ChatDir(), id)
		marker := projection.CacheEntryPath(writers.ProjectionCacheDir(), path) + ".slim"
		if _, markerErr := os.Stat(marker); markerErr == nil {
			if _, pendingErr := os.Stat(pending); os.IsNotExist(pendingErr) {
				return
			}
			// A slim journal and a stream the last process left unfinished: append it
			// rather than rewrite the journal, so its stored projection still holds (30k).
			if _, err := projection.AppendFlight(path, pending); err == nil {
				return
			} else {
				log.Printf("startup journal %s: the unfinished stream was not appended (%v); slimming it", filepath.Base(path), err)
			}
		}
		processed.Add(1)
		changed, err := projection.SlimJournal(path, pending, eligible...)
		if err != nil {
			log.Printf("startup journal kept %s byte for byte: %v", filepath.Base(path), err)
			// kept for good: the same attempt at the next start would end the same way (item 3ci)
			if !errors.Is(err, projection.ErrSlimDiffers) {
				return
			}
		}
		markerErr := os.MkdirAll(filepath.Dir(marker), 0o700)
		if markerErr == nil {
			temporary := marker + ".part"
			if markerErr = os.WriteFile(temporary, []byte("retained-v1\n"), 0o600); markerErr == nil {
				markerErr = tools.AtomicReplace(temporary, marker)
			}
			if markerErr != nil {
				_ = os.Remove(temporary)
			}
		}
		if markerErr != nil {
			log.Printf("startup journal normalization marker not written for %s: %v", filepath.Base(path), markerErr)
		}
		if changed {
			log.Printf("startup journal slimmed %s", filepath.Base(path))
		}
	})
	return int(processed.Load())
}

func retainedSink(writers *events.Writers) func(events.Event) (events.LogCursor, error) {
	reducer := projection.NewRetainedReducer()
	return func(event events.Event) (events.LogCursor, error) {
		// Each operational generation needs a seed. Its retained journal already
		// contains the records from which this session was restored.
		if data, ok := event.Data.(map[string]any); event.Type == events.SessionCreated && ok && data["restored"] == true {
			return writers.WriteRetainedRecord(event, events.Event{})
		}
		return writers.WriteRetainedRecord(event, reducer.Prepare(event))
	}
}

func snapshotIDFloor(snapshot projection.Snapshot, floor int64) int64 {
	note := func(id string) {
		end, start := len(id), len(id)
		for start > 0 && id[start-1] >= '0' && id[start-1] <= '9' {
			start--
		}
		if start == end {
			return
		}
		if value, err := strconv.ParseInt(id[start:end], 10, 64); err == nil && value > floor {
			floor = value
		}
	}
	for _, message := range snapshot.Messages {
		note(message.ID)
	}
	note(snapshot.Run.RunID)
	note(snapshot.Run.LastRunID)
	for _, entry := range snapshot.Chat {
		note(entry.RunID)
	}
	for _, event := range snapshot.Timeline {
		note(event.RunID)
	}
	return floor
}

// newestRunUserMessage is the user message id of the newest run.started in a
// chat's journal, or "" when it has none.
func newestRunUserMessage(timeline []events.Event) string {
	for index := len(timeline) - 1; index >= 0; index-- {
		if timeline[index].Type != events.RunStarted {
			continue
		}
		if data, ok := timeline[index].Data.(map[string]any); ok {
			if id, ok := data["user_message_id"].(string); ok && id != "" {
				return id
			}
		}
	}
	return ""
}

type startupPaths struct {
	Application string
	Data        string
	Workspace   string
	Config      string
}

func resolveStartupPaths(configOverride, applicationOverride, dataOverride string) (startupPaths, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return startupPaths{}, fmt.Errorf("resolve working directory: %w", err)
	}
	// the binary's OWN files - web, prompts, scripts, the
	// example config - live beside the binary, not beside whatever directory a
	// shell happened to be in. Resolving them against the working directory
	// meant the exe started from C:\ or from Explorer looked for its own assets
	// in C:\web and found nothing; the launcher worked only because it set the
	// working directory first. The data root and the workspace are unchanged:
	// those are the user's and are config-driven.
	application := applicationOverride
	if application == "" {
		if executable, execErr := os.Executable(); execErr == nil {
			if resolved, linkErr := filepath.EvalSymlinks(executable); linkErr == nil {
				executable = resolved
			}
			application = filepath.Dir(executable)
		} else {
			application = cwd
		}
	}
	application, err = filepath.Abs(application)
	if err != nil {
		return startupPaths{}, fmt.Errorf("resolve application root: %w", err)
	}

	localData := ""
	if base := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); base != "" {
		localData = filepath.Join(base, "Agent_b")
	}
	configPath := strings.TrimSpace(configOverride)
	data := strings.TrimSpace(dataOverride)
	if configPath == "" {
		configPath = strings.TrimSpace(os.Getenv("AGENTB_CONFIG"))
	}
	if configPath != "" && data == "" {
		if localData != "" {
			data = localData
		} else {
			data = cwd
		}
	}
	if configPath == "" && localData != "" {
		candidate := filepath.Join(localData, "harness.json")
		if _, statErr := os.Stat(candidate); statErr == nil {
			configPath = candidate
			if data == "" {
				data = localData
			}
		} else if !os.IsNotExist(statErr) {
			return startupPaths{}, fmt.Errorf("inspect installed configuration: %w", statErr)
		}
	}
	if configPath == "" {
		configPath = filepath.Join(cwd, "harness.json")
		if data == "" {
			data = cwd
		}
	}
	configPath, err = filepath.Abs(configPath)
	if err != nil {
		return startupPaths{}, fmt.Errorf("resolve configuration path: %w", err)
	}
	data, err = filepath.Abs(data)
	if err != nil {
		return startupPaths{}, fmt.Errorf("resolve data root: %w", err)
	}
	return startupPaths{Application: filepath.Clean(application), Data: filepath.Clean(data), Config: filepath.Clean(configPath)}, nil
}

func startupElevationError(elevated bool) error {
	if !elevated {
		return nil
	}
	return fmt.Errorf("SECURITY: agent_b refuses to run with an elevated Administrator token; local administrators can launch it normally by double-clicking start-Agent_b.cmd in File Explorer (do not use Run as administrator)")
}

const gracefulHTTPStopLimit = 4 * time.Second

var shutdownHTTPServer = func(server *http.Server, ctx context.Context) error { return server.Shutdown(ctx) }

// stopHTTPServer gives active handlers one short grace after telling them to
// end. Shutdown deliberately does not cancel active request contexts, so an
// event stream can otherwise hold the process until the deadline. Close is the
// bounded fallback; a stop-path error is lifecycle detail, not a start-up error.
func stopHTTPServer(server *http.Server, cancelRequests context.CancelFunc) error {
	cancelRequests()
	ctx, cancel := context.WithTimeout(context.Background(), gracefulHTTPStopLimit)
	defer cancel()
	if err := shutdownHTTPServer(server, ctx); err != nil {
		_ = server.Close()
		return err
	}
	return nil
}

// serve binds, then records the process lifetime (when life is non-nil) from
// the moment the listener exists until the server stops, whatever stops it.
func serve(cfg *config.Config, handler http.Handler, life *lifetime, applicationRoot, browserBootstrap string, initialize ...func()) error {
	if !hostplatform.Desktop {
		host, _, err := net.SplitHostPort(cfg.Listen)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			return errors.New("the headless listener needs a numeric loopback address")
		}
	}
	requestContext, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	ready := make(chan struct{})
	if len(initialize) > 0 {
		handler = startupHandler(handler, ready)
	} else {
		close(ready)
	}
	httpServer := &http.Server{
		Addr: cfg.Listen, Handler: handler, ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return requestContext },
	}
	startupStep("listen")
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	stopped := func(string) {}
	closeRequests := make(chan string, 1)
	var trayWindow uintptr
	if life != nil {
		life.applicationRoot = applicationRoot
		life.listen = cfg.Listen
		life.begin()
		setActiveLifetime(life)
		defer setActiveLifetime(nil)
		if startupApp != nil {
			startupApp.NoteLifecycleStart(life.previousExit)
			life.onExit = func(cause string, uptime int64) {
				startupApp.NoteLifecycleExit(cause, uptime)
				startupApp.SendNow()
				parkTelemetry()
			}
		}
		trayWindow = watchSessionEnd(applicationRoot, life.stopped, func() {
			select {
			case closeRequests <- "installer":
			default:
			}
		})
		stopped = life.stopped
	}
	registerPortableRestart(func() {
		select {
		case closeRequests <- "portable-update":
		default:
		}
	})
	appQuitRequest = func() {
		if requestHostWindowAction("close-now", "") {
			return
		}
		select {
		case closeRequests <- "user":
		default:
		}
	}
	if hostplatform.Desktop {
		activate := startHostWindow(cfg.Listen, applicationRoot, browserBootstrap, closeRequests)
		if hostTrayMode {
			defer startDesktopTray(trayWindow, activate, func() {
				if appCloseGuard == nil || appCloseGuard("tray") {
					appQuitRequest()
					return
				}
				activate()
			}, remindTrayHide)()
		}
	} else {
		if hostplatform.NativeWindow && hostWindowMode {
			startHostWindow(listener.Addr().String(), applicationRoot, browserBootstrap, closeRequests)
		}
		address := listener.Addr().String()
		fmt.Printf("agent_b listening on http://%s. Forward this port over SSH and open this URL in your browser: http://%s/chat#agentb-bootstrap=%s\n", address, address, browserBootstrap)
	}
	errors := make(chan error, 1)
	go func() {
		if hostplatform.Desktop {
			log.Printf("agent_b listening on http://%s", cfg.Listen)
		}
		if len(initialize) == 0 {
			startupTimer.report()
		}
		if startupApp != nil && startupTimer != nil {
			exit := "clean"
			if previousCrashed {
				exit = "crash"
			} else if life != nil && life.unclean {
				exit = "unclean"
			}
			startupApp.NoteListening(time.Since(startupTimer.started).Milliseconds(), exit)
		}
		errors <- httpServer.Serve(listener)
	}()
	if len(initialize) > 0 {
		go func() {
			defer close(ready)
			if hostWindowMode {
				startupStep("window")
				deadline := time.Now().Add(installedWindowTimeout)
				for !visibleWindowOf(os.Getpid()) && time.Now().Before(deadline) && requestContext.Err() == nil {
					time.Sleep(25 * time.Millisecond)
				}
				if visibleWindowOf(os.Getpid()) {
					recordWindowFate("startup: window visible before retained chat restore")
					startupStep("page")
				}
			}
			initialize[0]()
			startupTimer.report()
			recordWindowFate("startup: chat list ready")
			startupStep("ready")
		}()
		defer func() { <-ready }()
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	select {
	case sig := <-signals:
		log.Printf("stopping on %s", sig)
		endRunsBeforeExit()
		detail := fmt.Sprintf("signal %s", sig)
		if stopErr := stopHTTPServer(httpServer, cancelRequests); stopErr != nil {
			detail += "; shutdown error: " + stopErr.Error()
		}
		// A signal-requested graceful stop is not a kill; record it as user-initiated.
		if life != nil {
			life.stoppedCause("user", detail)
		} else {
			stopped(detail)
		}
		return nil
	case cause := <-closeRequests:
		log.Printf("stopping on a close request")
		if cause != "portable-update" {
			endRunsBeforeExit()
		}
		detail := "asked to close"
		if cause == "installer" || cause == "portable-update" {
			detail = "asked to close (the installer's graceful stop)"
			cause = "installer"
		}
		if stopErr := stopHTTPServer(httpServer, cancelRequests); stopErr != nil {
			detail += "; shutdown error: " + stopErr.Error()
		}
		if life != nil {
			life.stoppedCause(cause, detail)
		} else {
			stopped(detail)
		}
		return nil
	case err := <-errors:
		cancelRequests()
		if err != nil && err != http.ErrServerClosed {
			stopped(fmt.Sprintf("the HTTP server failed: %v", err))
			return err
		}
		stopped("the HTTP server closed")
		return nil
	}
}

func startupHandler(handler http.Handler, ready <-chan struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		readAgents := r.Method == http.MethodGet && r.URL.Path == "/api/agents"
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/browser-session" && !readAgents {
			select {
			case <-ready:
			case <-r.Context().Done():
				return
			}
		}
		handler.ServeHTTP(w, r)
	})
}

type servingFacts struct {
	TokenizeIdleMS       int
	TokenizeBusyMS       int
	TokenizeBlocksOnSlot string
	Complete             bool
}

// readServingFacts reads only the accounting facts needed at startup. Missing or
// malformed values remain zero-valued so a documentation issue cannot stop Agent_b.
func readServingFacts(path string) servingFacts {
	file, err := os.Open(path)
	if err != nil {
		return servingFacts{}
	}
	defer file.Close()

	var facts servingFacts
	var idleFound, busyFound, blocksFound bool
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, found := strings.Cut(strings.TrimSpace(scanner.Text()), "=")
		if !found {
			continue
		}
		switch key {
		case "tokenize_idle_ms":
			facts.TokenizeIdleMS, err = strconv.Atoi(strings.TrimSpace(value))
			idleFound = err == nil
		case "tokenize_busy_ms":
			facts.TokenizeBusyMS, err = strconv.Atoi(strings.TrimSpace(value))
			busyFound = err == nil
		case "tokenize_blocks_on_slot":
			facts.TokenizeBlocksOnSlot = strings.ToLower(strings.TrimSpace(value))
			blocksFound = facts.TokenizeBlocksOnSlot == "yes" || facts.TokenizeBlocksOnSlot == "no" || facts.TokenizeBlocksOnSlot == "partial"
		}
	}
	facts.Complete = scanner.Err() == nil && idleFound && busyFound && blocksFound
	return facts
}

// the host window, started beside the server in the same
// process. It runs on its own OS thread because a window and its message pump
// belong to one thread, and closing it asks for the same graceful stop the
// installer's channel uses, so every exit still records its reason.
//
// A missing or unusable WebView2 runtime is NOT a failure: the server keeps
// serving, the reason is logged, and the browser window remains the way in.
//
// the window's fate is written to the startup log AND launcher.log
// for every launch, and the window is supervised rather than attempted once.
// Five mornings the sign-in start (-Detached -NoBrowser, so no -window) left a
// server with no window and, because only a window owned the activation event,
// nothing a later launch could signal: the Start menu handoff failed silently.
// The server now owns that event for its whole life; a request with no window
// creates one, and a failed creation is retried with a bounded backoff.
// item 36r: set by the composition root; empty in tests that serve without one.
var (
	appCloseGuard     func(string) bool
	appQuitRequest    func()
	remindTrayHide    func()
	endRunsBeforeExit = func() {}
)

var (
	hostWindowMode         bool
	hostTrayMode           bool
	hostWindowUserData     string
	hostWindowDataRoot     string
	hostWindowSession      string
	hostWindowRunner       = runHostWindow
	hostWindowRetryDelays  = []time.Duration{time.Second, 3 * time.Second}
	hostWindowAvailability = hostWindowAvailable
	hostWindowBrowser      func(string) error
	errWindowNotReady      = errors.New("host window closed before the page was ready")
	errWindowBusy          = errors.New("WebView2 is busy")
)

func startHostWindow(listen, applicationRoot, browserBootstrap string, closeRequests chan string) func() {
	requests := make(chan struct{}, 1)
	activate := func() {
		if raiseHostWindow() {
			return
		}
		select {
		case requests <- struct{}{}:
		default:
		}
	}
	watchActivation(applicationRoot, activate)
	chatURL := "http://" + listen + "/chat"
	if hostWindowSession != "" {
		chatURL += "?session=" + url.QueryEscape(hostWindowSession)
	}
	chatURL += "#agentb-bootstrap=" + browserBootstrap
	go superviseHostWindow(chatURL, applicationRoot, hostWindowMode, requests, closeRequests)
	return activate
}

func superviseHostWindow(url, applicationRoot string, wanted bool, requests <-chan struct{}, closeRequests chan<- string) {
	if !wanted {
		recordWindowFate("host window: not requested by this launch (a background start); the next launch opens it")
		<-requests
	}
	for {
		if openHostWindow(url, applicationRoot) {
			log.Printf("host window: closed")
			select {
			case closeRequests <- "user":
			default:
			}
			return
		}
		<-requests
	}
}

func windowFailureClass(err error) string {
	switch {
	case errors.Is(err, errWindowBusy):
		return "busy"
	case errors.Is(err, errWindowNotReady):
		return "before_ready"
	default:
		return "other"
	}
}

func fallbackHostWindow(address string) {
	if hostWindowBrowser != nil {
		if err := hostWindowBrowser(address); err != nil {
			recordWindowFate(fmt.Sprintf("host window: browser fallback failed (%v)", err))
		} else {
			recordWindowFate("host window: opened in browser")
		}
	}
}

// openHostWindow reports whether a window opened and was then closed by the
// operator. Every other outcome is recorded and leaves the server serving.
func openHostWindow(url, applicationRoot string) bool {
	if version, err := hostWindowAvailability(); err != nil {
		recordWindowFate(fmt.Sprintf("host window: unavailable, using the browser instead (%v)", err))
		fallbackHostWindow(url)
		return false
	} else {
		log.Printf("host window: %s runtime %s", hostplatform.NativeWindowRuntime, version)
	}
	for attempt := 1; ; attempt++ {
		err := hostWindowRunner(url, hostWindowUserData, "agent_b", applicationRoot)
		if err == nil {
			return true
		}
		if attempt > len(hostWindowRetryDelays) {
			recordWindowFate(fmt.Sprintf("host window: could not open after %d attempts, using the browser instead (%v); the next launch tries again; class=%s", attempt, err, windowFailureClass(err)))
			fallbackHostWindow(url)
			return false
		}
		delay := hostWindowRetryDelays[attempt-1]
		recordWindowFate(fmt.Sprintf("host window: attempt %d failed (%v); retrying in %s; class=%s", attempt, err, delay, windowFailureClass(err)))
		time.Sleep(delay)
	}
}

// recordWindowFate writes one window line to the startup log and to the
// launcher log the user reads, in the launcher's own line format.
// the app aggregator, and whether the last instance crashed;
// package level because the listen and window lines live outside main().
var (
	startupApp      *recorder.App
	parkTelemetry   = func() {}
	previousCrashed bool
)

func recordWindowFate(message string) {
	log.Print(message)
	if message == "host window: opened" && startupApp != nil {
		startupApp.NoteWindowShown()
	}
	if hostWindowDataRoot == "" {
		return
	}
	path := filepath.Join(hostWindowDataRoot, "logs", "launcher.log")
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	if file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = fmt.Fprintf(file, "%s %s\r\n", time.Now().Format("2006-01-02 15:04:05 -07:00"), printable(message))
		file.Close()
	}
}
