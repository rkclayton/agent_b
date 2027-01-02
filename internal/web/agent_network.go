package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/skills"
	"harness/internal/tools"
)

// Item 3cj, experimental: agents on this install send each other messages and jobs. The
// receiver works in a chat of its own; its answer goes back to the chat that asked.
const (
	agentJobTimer       = 5 * time.Minute
	agentMailWaiting    = 8   // messages held for one running chat
	agentNetworkChats   = 512 // conversations remembered
	agentNetworkEntries = 200 // per kind, so jobs cannot age out Undo
	agentNetworkShown   = 20
)

type agentNetwork struct {
	remote                  atomic.Pointer[machineJobs]
	delivery                sync.Mutex
	spool                   agentSpool
	threadOrder, allowOrder []string
	mu                      sync.Mutex
	pro                     func() bool // the account's plan, as the account service last answered
	timer                   time.Duration
	threads                 map[string]string // sending chat and receiving agent -> the receiver's chat
	allowed                 map[string]bool   // receiving chats the person said Allow in
	waiting                 map[string][]agentLetter
	runs                    map[string]*agentMailRun // by run id
	log                     agentNetworkLog
}

type agentLetter struct {
	mail events.AgentMail
	text string
}

type agentMailRun struct {
	message     string
	chat        string
	mail        events.AgentMail
	why         string // why it ran with no answer from the person; "" when they answered
	denied      []string
	extraDenied int
	replied     bool
}

func (s *Server) AgentNetworkOn() bool {
	return s.ConfigSnapshot().AgentNetwork.Enabled && s.agentNet.pro != nil && s.agentNet.pro()
}

// startAgentNetwork joins the network to the scheduler and the runner.
func (s *Server) startAgentNetwork() {
	n := &s.agentNet
	n.timer = agentJobTimer
	n.threads, n.allowed, n.waiting, n.runs = map[string]string{}, map[string]bool{}, map[string][]agentLetter{}, map[string]*agentMailRun{}
	if n.pro == nil {
		n.pro = func() bool { client, ok := s.brokerHost().(*BrokerClient); return ok && client.paidPlan() }
	}
	n.loadSpool(s.agentNetworkDir())
	s.runner.SetCommandDenied(n.commandDenied)
	s.runner.SetAgentMail(s.admitAgentMail)
	s.scheduler.SetRunEnded(s.agentRunEnded)
}

// AgentNetworkTool is the one tool, offered only while the network is on.
func (s *Server) AgentNetworkTool() tools.TalkToAgent {
	return tools.TalkToAgent{On: s.AgentNetworkOn, Send: s.talkToAgent, Machines: s.jobMachines, Cards: s.jobCards, Names: func() []string {
		var names []string
		cfg := s.ConfigSnapshot()
		for _, one := range cfg.Agents {
			if one.Private || !cfg.AgentNetwork.OfferLocal[one.StableID()] {
				continue
			}
			names = append(names, one.Name)
		}
		return names
	}}
}

func agentNamed(cfg config.Config, name string) (config.Agent, error) {
	var matches []string
	var target config.Agent
	for _, one := range cfg.Agents {
		if one.StableID() == name || strings.EqualFold(one.Name, name) || slices.ContainsFunc(one.PreviousNames, func(old string) bool {
			return strings.EqualFold(old, name)
		}) {
			target = one
			matches = append(matches, one.Name)
		}
	}
	switch len(matches) {
	case 0:
		return config.Agent{}, fmt.Errorf("no agent is called %q here", name)
	case 1:
		return target, nil
	default:
		slices.Sort(matches)
		return config.Agent{}, fmt.Errorf("%q matches more than one agent: %s", name, strings.Join(matches, ", "))
	}
}

func (s *Server) talkToAgent(ctx context.Context, chat *session.Session, name, text string, files []string) (string, error) {
	if jobs := s.agentNet.remote.Load(); jobs != nil && text != "" {
		if sent, err := jobs.replyFrom(chat, name, text, files); sent || err != nil {
			if err != nil {
				return "", err
			}
			return "Sent to " + name + ".", nil
		}
		if out, ok, err := jobs.routeCard(chat, name, text, files); ok {
			return out, err
		}
	}
	cfg := s.ConfigSnapshot()
	target, resolveErr := agentNamed(cfg, name)
	from, known := cfg.AgentByOwnerID(chat.OwnerIDCopy())
	switch {
	case text == "":
		return "", errors.New("message is empty")
	case resolveErr != nil:
		return "", resolveErr
	case !known:
		return "", errors.New("this chat has no active agent")
	case target.StableID() == from.StableID():
		return "", errors.New("that is you; name another agent")
	case cfg.AgentNetwork.IncomingFor(target.StableID()) == config.AgentJobsOff:
		return "", fmt.Errorf("%s does not take jobs from other agents", target.Name)
	}
	snapshot := chat.Snapshot()
	n := &s.agentNet
	n.mu.Lock()
	run := n.runs[snapshot.Run.RunID]
	peer := n.threads[chat.ID+"\x00"+target.StableID()]
	n.mu.Unlock()
	mail := events.AgentMail{From: from.Name, FromID: from.StableID(), FromChat: chat.ID, FromTitle: snapshot.Label, Hop: 1, Limit: cfg.AgentNetwork.Hops()}
	if run != nil {
		mail.Hop = run.mail.Hop + 1
	}
	// A receiver can answer the origin even after an in-memory thread was lost.
	follow := tools.AgentFollowUp(ctx)
	for i := len(snapshot.Messages) - 1; i >= 0; i-- {
		earlier := snapshot.Messages[i].AgentMail
		if earlier == nil || earlier.FromID != target.StableID() {
			continue
		}
		if !earlier.Reply {
			peer, mail.Reply = earlier.FromChat, true
		} else if follow && peer == "" {
			peer = earlier.FromChat
		}
		break
	}
	if peer == "" && !mail.Reply {
		if job, ok := chat.CardIdentity(map[string]any{})["agent_job"].(*events.AgentJob); ok && job.FromID == target.StableID() {
			peer, mail.Reply = job.FromChat, true
		}
	}
	if peer == "" && follow {
		// When history was compacted, recover the last job from the retained list.
		if projector, _ := s.projectionView(); projector != nil {
			newest := ""
			for id, row := range projector.CurrentList("-") {
				if !row.Closed && row.AgentJob != nil && row.AgentJob.FromChat == chat.ID && row.AgentID == target.StableID() && row.CreatedAt > newest {
					newest, peer = row.CreatedAt, id
				}
			}
		}
	}
	if !mail.Reply && !s.registry.Has(peer) {
		peer = ""
	}
	if mail.Hop > mail.Limit && peer == "" && run != nil {
		peer = run.mail.FromChat
	}
	if err := s.agentHopRefusal(mail, chat.ID, peer); err != nil {
		return "", err
	}
	if peer == "" && !mail.Reply {
		created, err := s.registry.CreateOperatorRole("", target.StableID(), "", "b")
		if err != nil {
			return "", err
		}
		peer = created.ID
		if label := agent.JobName(text); label != "" {
			if err := s.registry.RenameBy(peer, label, session.FirstMessageNameAuthor); err != nil {
				return "", err
			}
		}
		// it starts with no more permission than the chat that asks
		if mode := chat.Permissions(); created.Permissions() == "skip" && mode != "skip" {
			s.runner.Gate().SetPermissions(created, mode)
		}
	}
	if run != nil && mail.Reply && !run.mail.Reply && !run.replied {
		mail.JobID = run.mail.JobID
	}
	attachments, err := s.agentMailFiles(ctx, chat, peer, files)
	if err != nil {
		return "", err
	}
	if run != nil && mail.Reply {
		n.mu.Lock()
		text = run.reportDenials(text)
		n.mu.Unlock()
	}
	if err := s.sendAgentMail(peer, chat, mail, text, attachments); err != nil {
		return "", err
	}
	if receiver, ok := s.registry.Loaded(peer); ok {
		label, _ := receiver.AutomaticName()
		tools.RecordAgentDelivery(ctx, peer, label)
	}
	if run != nil && mail.Reply {
		n.mu.Lock()
		run.replied = true
		n.mu.Unlock()
	}
	return "Sent to " + target.Name + ". Its reply arrives in this chat as a new message; there is nothing to wait for in this turn.", nil
}

// agentHopRefusal is the hop limit (docs/RULES.md): one plain line in both chats.
func (s *Server) agentHopRefusal(mail events.AgentMail, chats ...string) error {
	if mail.Hop <= mail.Limit {
		return nil
	}
	line := fmt.Sprintf("Message from %s not sent: it was passed on more than %d times, the hop limit in Settings.", mail.From, mail.Limit)
	for _, id := range chats {
		s.agentNetworkLine(id, line)
	}
	return errors.New(line)
}

func (s *Server) agentNetworkLine(chat, line string) {
	if _, ok := s.registry.Get(chat); ok {
		s.bus.Publish(events.New(events.SessionUpdated, chat, "", map[string]any{"session_id": chat, "notice": line, "notice_kind": "agent_network"}))
	}
}

func (s *Server) agentMailFiles(ctx context.Context, chat *session.Session, peer string, files []string) ([]events.Attachment, error) {
	var attachments []events.Attachment
	for _, name := range files {
		path, err := tools.Resolve(chat.Workspace, name)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if limit := s.ConfigSnapshot().Tools.Attachments.MaxBytes; !info.Mode().IsRegular() || info.Size() > limit {
			return nil, fmt.Errorf("%s is not a file of at most %d bytes", name, limit)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		answer := s.storeAttachment(caller{ctx: ctx}, peer, "", filepath.Base(path), content, false)
		stored, ok := answer.body.(attachmentResponse)
		if !ok {
			return nil, fmt.Errorf("%s could not be sent", name)
		}
		attachments = append(attachments, stored.Attachment)
	}
	return attachments, nil
}

func (s *Server) sendAgentMail(to string, from *session.Session, mail events.AgentMail, text string, attachments []events.Attachment) error {
	if from.ExternalContentSeen() {
		if mail.Outside = from.OutsideSource(); mail.Outside == "" {
			mail.Outside = "outside content"
		}
	}
	return s.deliverAgentMail(to, agentLetter{mail: mail, text: text}, attachments)
}

// admitAgentMail decides, before the model is called, whether a job another agent sent runs.
func (s *Server) admitAgentMail(ctx context.Context, chat *session.Session, runID string, message events.Message) string {
	mail, cfg, n := *message.AgentMail, s.ConfigSnapshot().AgentNetwork, &s.agentNet
	run := &agentMailRun{message: message.ID, chat: chat.ID, mail: mail}
	n.mu.Lock()
	n.runs[runID] = run
	allowed := n.allowed[chat.ID]
	n.mu.Unlock()
	if !s.AgentNetworkOn() {
		return "The agent network is off."
	}
	if mail.Outside != "" {
		chat.MarkOutsideContent("a message from " + mail.From + ", whose chat read " + mail.Outside)
	}
	if mail.Reply {
		return ""
	}
	if mail.Machine != "" {
		return s.admitMachineJob(ctx, chat, runID, message)
	}
	snapshot := chat.Snapshot()
	mode, gate := cfg.IncomingFor(snapshot.AgentID), s.runner.Gate()
	grant := agent.AgentJobGrant(mail.FromID, mail.From, snapshot.AgentID, snapshot.AgentName)
	why := ""
	switch {
	case mode == config.AgentJobsOff:
		return snapshot.AgentName + " does not take jobs from other agents."
	case mail.Outside != "": // rules: Outside job waits
		grant, allowed = agent.StandingGrant{}, false
	case mode == config.AgentJobsRun:
		why = "set to run"
	case gate.HasStandingGrant(grant.ID):
		why = "always allowed from " + mail.From
	}
	if why == "" && !allowed {
		wait := time.Duration(0)
		if mode == config.AgentJobsAskThenRun && mail.Outside == "" {
			wait = n.timer
		}
		args := map[string]any{"from": mail.From, "to": snapshot.AgentName, "task": message.Content, "files": len(message.Attachments), "hop": mail.Hop, "limit": mail.Limit, "from_title": mail.FromTitle, "outside": mail.Outside}
		n.jobState(mail.JobID, "waiting", false)
		decision, err := gate.WaitAgentJob(ctx, chat, runID, "agent-job-"+runID, args, wait, grant)
		switch {
		case err != nil:
			return "Stopped before it ran."
		case decision == "timeout":
			why = "no answer in 5 minutes"
		case decision == "once" || decision == "approve":
			n.mu.Lock()
			rememberAgent(n.allowed, &n.allowOrder, chat.ID, true)
			allowed = true
			n.mu.Unlock()
		default:
			return "The person did not allow this job."
		}
	}
	n.mu.Lock()
	run.why = why
	n.mu.Unlock()
	n.jobState(mail.JobID, "running", allowed)
	return ""
}

func (s *Server) agentRunEnded(chat *session.Session, runID, reason, detail string) {
	n := &s.agentNet
	n.delivery.Lock()
	n.mu.Lock()
	run := n.runs[runID]
	delete(n.runs, runID)
	ended := run != nil && !run.mail.Reply && len(n.waiting[chat.ID]) == 0
	if ended {
		forgetAgent(n.allowed, &n.allowOrder, chat.ID)
		agentID, _, _, _ := chat.ImageScope()
		key := run.mail.FromChat + "\x00" + agentID
		if n.threads[key] == chat.ID {
			forgetAgent(n.threads, &n.threadOrder, key)
		}
	}
	n.mu.Unlock()
	n.delivery.Unlock()
	if ended {
		s.runner.EndJobGrants(chat)
	}
	if run != nil {
		s.finishAgentJob(chat, run, reason, detail)
	}
	if reason != "app_closed" && reason != "app_ended" {
		s.drainAgentMail(chat.ID)
		if jobs := n.remote.Load(); jobs != nil {
			jobs.retryAnswers(chat.ID)
		}
	}
}

func (s *Server) finishAgentJob(chat *session.Session, run *agentMailRun, reason, detail string) {
	snapshot := chat.Snapshot()
	answer, files, commands := "", map[string]bool{}, 0
	for i := len(snapshot.Messages) - 1; i >= 0 && snapshot.Messages[i].ID != run.message; i-- {
		message := snapshot.Messages[i]
		if answer == "" && message.Role == "assistant" {
			answer = strings.TrimSpace(message.Content)
		}
		for _, call := range message.ToolCalls {
			switch call.Name {
			case "write_file", "edit_file":
				var args struct{ Path string }
				_ = json.Unmarshal([]byte(call.Arguments), &args)
				files[args.Path] = true
			case "shell", "run_script", "process":
				commands++
			}
		}
	}
	if run.why != "" {
		s.agentNet.log.add(s.agentNetworkDir(), agentNetworkEntry{Kind: "job", AgentID: snapshot.AgentID, Agent: snapshot.AgentName, From: run.mail.From, Chat: chat.ID, Title: snapshot.Label, Why: run.why, Files: len(files), Commands: commands, Outcome: reason})
	}
	if run.mail.Machine != "" && !run.mail.Reply {
		s.finishMachineJob(chat, run, reason, detail, answer)
		return
	}
	if run.mail.Reply || run.replied {
		return
	}
	if detail == "stopped before dispatch" {
		answer = "The job did not finish. It was stopped before it ran."
	} else if reason == "app_closed" || reason == "app_ended" {
		answer = agentInterrupted
	} else if !s.AgentNetworkOn() {
		answer = "The job did not finish. The agent network is off."
	} else if reason != "done" || answer == "" {
		answer = strings.TrimSpace("The job did not finish. " + detail)
	}
	answer = run.reportDenials(answer)
	reply := events.AgentMail{JobID: run.mail.JobID, From: snapshot.AgentName, FromID: snapshot.AgentID, FromChat: chat.ID, FromTitle: snapshot.Label, Hop: run.mail.Hop + 1, Limit: s.ConfigSnapshot().AgentNetwork.Hops(), Reply: true}
	if s.agentHopRefusal(reply, chat.ID, run.mail.FromChat) != nil {
		s.agentNet.completeJob(run.mail.JobID, "hop_limit")
		return
	}
	if chat.ExternalContentSeen() {
		reply.Outside = chat.OutsideSource()
		if reply.Outside == "" {
			reply.Outside = "outside content"
		}
	}
	if err := s.queueAgentMail(run.mail.FromChat, agentLetter{mail: reply, text: answer}, nil, reason); err != nil {
		s.agentNetworkLine(chat.ID, "The reply could not be delivered to "+run.mail.From+": "+err.Error()+".")
	}
}

func (n *agentNetwork) commandDenied(runID, tool, command string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	run := n.runs[runID]
	if run == nil || run.mail.Reply {
		return
	}
	if len(run.denied) >= 8 {
		run.extraDenied++
		return
	}
	if len(command) > 512 {
		command = strings.ToValidUTF8(command[:512], "") + "…"
	}
	run.denied = append(run.denied, tool+" "+fmt.Sprintf("%q", command))
}

func (r *agentMailRun) reportDenials(answer string) string {
	if len(r.denied) == 0 {
		return answer
	}
	for _, command := range r.denied {
		answer += "\nThe person said no to this command: " + command
	}
	if r.extraDenied > 0 {
		answer += fmt.Sprintf("\nThe person denied %d more commands.", r.extraDenied)
	}
	return strings.TrimSpace(answer)
}

// ChangeSkillFor writes or deletes a skill of the calling agent or of another one here, and
// keeps what it was before with who changed it and why.
func (s *Server) ChangeSkillFor(ctx context.Context, chat *session.Session, action, agentName, name, text, why string) (string, string, error) {
	cfg := s.ConfigSnapshot()
	author, ok := cfg.AgentByOwnerID(chat.OwnerIDCopy())
	if !ok {
		return "", "", errors.New("this chat has no active agent")
	}
	if !cfg.AgentNetwork.SkillChangesOn() {
		return "", "", errors.New("agents changing skills is switched off in Settings, Experimental, Agent network")
	}
	target := *author
	if agentName != "" {
		var err error
		if target, err = agentNamed(cfg, agentName); err != nil {
			return "", "", err
		}
	}
	root := skills.OwnerRoot(s.agentSkillsBase(), target.OwnerID)
	before := ownedSkillText(root, name)
	result, path, err := s.changeOwnedSkill(ctx, target.OwnerID, chat.ID, action, name, text)
	if err != nil {
		return "", "", err
	}
	s.agentNet.log.add(s.agentNetworkDir(), agentNetworkEntry{Kind: "skill", AgentID: author.StableID(), Agent: author.Name, Owner: target.OwnerID, OwnerName: target.Name, Chat: chat.ID, Skill: name, Why: strings.TrimSpace(why), Before: before, After: ownedSkillText(root, name)})
	if target.OwnerID != author.OwnerID {
		result += " of " + target.Name
	}
	return result, path, nil
}

func ownedSkillText(root, name string) string {
	file, err := skills.OpenOwned(root, name)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, _ := io.ReadAll(file)
	return string(data)
}

func (s *Server) undoSkillChange(ctx context.Context, id string) error {
	dir := s.agentNetworkDir()
	entry, err := s.agentNet.log.read(dir, id)
	if err != nil || entry.Kind != "skill" || entry.Undone {
		return errors.New("that change cannot be undone")
	}
	root := skills.OwnerRoot(s.agentSkillsBase(), entry.Owner)
	if ownedSkillText(root, entry.Skill) != entry.After {
		return fmt.Errorf("%s has changed again since; undo the newer change first", entry.Skill)
	}
	action := "write"
	if entry.Before == "" {
		action = "delete"
	}
	if _, _, err := s.changeOwnedSkill(ctx, entry.Owner, entry.Chat, action, entry.Skill, entry.Before); err != nil {
		return err
	}
	entry.Undone = true
	return s.agentNet.log.save(dir, entry)
}

func (s *Server) agentNetworkDir() string { return filepath.Join(s.profileRoot(), "agent-network") }

func (s *Server) agentNetworkEndpoint(w http.ResponseWriter, r *http.Request) {
	dir := s.agentNetworkDir()
	if r.Method == http.MethodPost {
		var input struct{ Action, ID, Agent string }
		if !decode(w, r, &input) {
			return
		}
		var err error
		switch input.Action {
		case "undo":
			err = s.undoSkillChange(r.Context(), input.ID)
		case "seen":
			err = s.agentNet.log.see(dir, input.Agent)
		default:
			err = errors.New("unknown action")
		}
		if err != nil {
			writeError(w, http.StatusConflict, err.Error(), "agent_network")
			return
		}
	} else if r.Method != http.MethodGet {
		method(w)
		return
	}
	signedIn := false
	if client, ok := s.brokerHost().(*BrokerClient); ok {
		signedIn = client.learnPlan(r.Context())
	}
	answer := map[string]any{"pro": s.agentNet.pro != nil && s.agentNet.pro(), "signed_in": signedIn, "on": s.AgentNetworkOn(), "entries": []agentNetworkEntry{}, "unseen": map[string]int{}}
	if s.AgentNetworkOn() {
		// The badge only needs counts. Opening Settings must reach every
		// surviving Undo, even after a full day's worth of newer jobs.
		limit := 2 * agentNetworkEntries
		if r.URL.Query().Has("badge") {
			limit = 0 // the page asks after every run; the count reads no entry
		}
		answer["entries"], answer["unseen"] = s.agentNet.log.list(dir, limit)
	}
	writeJSON(w, http.StatusOK, answer)
}

// agentNetworkEntry is one line of "Ran without your answer".
type agentNetworkEntry struct {
	ID        string `json:"id"`
	At        string `json:"at"`
	Kind      string `json:"kind"` // job or skill
	AgentID   string `json:"agent_id"`
	Agent     string `json:"agent"`
	From      string `json:"from,omitempty"`
	Chat      string `json:"chat"`
	Title     string `json:"title,omitempty"`
	Why       string `json:"why,omitempty"`
	Files     int    `json:"files,omitempty"`
	Commands  int    `json:"commands,omitempty"`
	Outcome   string `json:"outcome,omitempty"`
	Skill     string `json:"skill,omitempty"`
	Owner     string `json:"owner,omitempty"`
	OwnerName string `json:"owner_name,omitempty"`
	Before    string `json:"before,omitempty"`
	After     string `json:"after,omitempty"`
	Undone    bool   `json:"undone,omitempty"`
}

// agentNetworkLog keeps each entry in a file of its own, so adding one writes one, however
// many are kept. The file names sort by time.
type agentNetworkLog struct {
	mu           sync.Mutex
	last         int64
	dir          string
	jobs, skills []string
}

func (l *agentNetworkLog) names(dir string) []string {
	found, _ := filepath.Glob(filepath.Join(dir, "*.entry.json"))
	slices.Sort(found)
	return found
}

func (l *agentNetworkLog) skillAuthors(dir, agentID string) []agentNetworkEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	var authored []agentNetworkEntry
	for _, path := range l.names(dir) {
		id := strings.TrimSuffix(filepath.Base(path), ".entry.json")
		if _, author, ok := strings.Cut(id, "-"); !ok || agentID != author {
			continue
		}
		if entry, err := l.read(dir, id); err == nil && entry.Kind == "skill" && !entry.Undone && entry.After != "" {
			authored = append(authored, entry)
		}
	}
	return authored
}

// Rebuild the two retention queues once on opening a profile. Existing
// entries retain their IDs, paths, seen markers and Undo references.
func (l *agentNetworkLog) open(dir string) {
	if l.dir == dir && dir != "" {
		return
	}
	l.dir, l.jobs, l.skills = "", nil, nil
	for _, path := range l.names(dir) {
		id := strings.TrimSuffix(filepath.Base(path), ".entry.json")
		entry, err := l.read(dir, id)
		if err != nil {
			log.Printf("agent network: step=index class=%T", err)
			continue
		}
		queue := l.queue(entry.Kind)
		*queue = append(*queue, path)
		if stamp, _, ok := strings.Cut(id, "-"); ok {
			if n, err := strconv.ParseInt(stamp, 10, 64); err == nil {
				l.last = max(n, l.last)
			}
		}
	}
	l.dir = dir
}

func (l *agentNetworkLog) queue(kind string) *[]string {
	if kind == "skill" {
		return &l.skills
	}
	return &l.jobs
}

func (l *agentNetworkLog) add(dir string, entry agentNetworkEntry) {
	now := time.Now().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open(dir)
	l.last = max(l.last+1, now.UnixNano())
	entry.ID, entry.At = fmt.Sprintf("%019d-%s", l.last, entry.AgentID), now.Format(time.RFC3339)
	if err := l.write(dir, entry); err != nil {
		log.Printf("agent network: step=log class=%T kind=%s", err, entry.Kind)
		return
	}
	queue := l.queue(entry.Kind)
	*queue = append(*queue, filepath.Join(dir, entry.ID+".entry.json"))
	for len(*queue) > agentNetworkEntries {
		if err := os.Remove((*queue)[0]); err != nil && !os.IsNotExist(err) {
			log.Printf("agent network: step=expire class=%T", err)
			l.dir = ""
			return
		}
		(*queue)[0] = ""
		*queue = (*queue)[1:]
	}
}

func (l *agentNetworkLog) save(dir string, entry agentNetworkEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.write(dir, entry)
}

func (l *agentNetworkLog) write(dir string, entry agentNetworkEntry) error {
	raw, err := json.Marshal(entry)
	if err == nil {
		if err = os.MkdirAll(dir, 0o700); err == nil {
			err = os.WriteFile(filepath.Join(dir, entry.ID+".entry.json"), raw, 0o600)
		}
	}
	return err
}

func (l *agentNetworkLog) read(dir, id string) (agentNetworkEntry, error) {
	var entry agentNetworkEntry
	if id == "" || filepath.Base(id) != id {
		return entry, errors.New("no such entry")
	}
	raw, err := os.ReadFile(filepath.Join(dir, id+".entry.json"))
	if err != nil {
		return entry, err
	}
	return entry, json.Unmarshal(raw, &entry)
}

func (l *agentNetworkLog) seen(dir string) map[string]string {
	seen := map[string]string{}
	raw, _ := os.ReadFile(filepath.Join(dir, "seen.json"))
	_ = json.Unmarshal(raw, &seen)
	return seen
}

// see marks everything listed for one agent as opened, or for all of them.
func (l *agentNetworkLog) see(dir, agentID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	seen := l.seen(dir)
	for _, path := range l.names(dir) {
		id := strings.TrimSuffix(filepath.Base(path), ".entry.json")
		if _, owner, _ := strings.Cut(id, "-"); agentID == "" || owner == agentID {
			seen[owner] = id
		}
	}
	raw, _ := json.Marshal(seen)
	return os.WriteFile(filepath.Join(dir, "seen.json"), raw, 0o600)
}

// shown is the newest entries, newest first, and how many each agent has unopened.
func (l *agentNetworkLog) shown(dir string) ([]agentNetworkEntry, map[string]int) {
	return l.list(dir, agentNetworkShown)
}

// changedLines is the part of a skill that changed, at most 12 lines a side.
func changedLines(before, after string) (string, string) {
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	short := func(lines []string) string {
		if len(lines) > 12 {
			lines = append(slices.Clone(lines[:12]), fmt.Sprintf("… %d more lines", len(lines)-12))
		}
		return strings.Join(lines, "\n")
	}
	return short(a), short(b)
}

func (l *agentNetworkLog) list(dir string, limit int) ([]agentNetworkEntry, map[string]int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entries, unseen, seen := []agentNetworkEntry{}, map[string]int{}, l.seen(dir)
	names := l.names(dir)
	slices.Reverse(names)
	for index, path := range names {
		id := strings.TrimSuffix(filepath.Base(path), ".entry.json")
		if _, owner, _ := strings.Cut(id, "-"); id > seen[owner] {
			unseen[owner]++
		}
		if index < limit {
			if entry, err := l.read(dir, id); err == nil {
				entry.Before, entry.After = changedLines(entry.Before, entry.After)
				entries = append(entries, entry)
			}
		}
	}
	return entries, unseen
}
