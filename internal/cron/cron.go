package cron

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const accepted = "accepted schedules: in 30m, in 2h, in 1d, an ISO timestamp, every 30m/2h/1d, a bare duration, daily/every day at 9am, weekdays/weekends at 9am, every monday 9am, or a five-field cron expression"
const maxJobs, maxOutputsPerJob = 1000, 128

type Spec struct {
	Next      time.Time
	Repeating bool
}

func Parse(raw string, now time.Time) (Spec, error) {
	trimmed := strings.TrimSpace(raw)
	s := strings.ToLower(trimmed)
	bad := func() (Spec, error) { return Spec{}, errors.New(accepted) }
	if strings.HasPrefix(s, "in ") {
		d, err := duration(strings.TrimSpace(s[3:]))
		if err != nil {
			return bad()
		}
		return Spec{Next: now.Add(d)}, nil
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		if !ts.After(now) {
			return bad()
		}
		return Spec{Next: ts}, nil
	}
	for _, prefix := range []string{"every ", ""} {
		if strings.HasPrefix(s, prefix) {
			if d, err := duration(strings.TrimSpace(strings.TrimPrefix(s, prefix))); err == nil {
				return Spec{Next: now.Add(d), Repeating: true}, nil
			}
		}
	}
	if strings.HasPrefix(s, "every day at ") {
		if h, m, ok := clock(s[len("every day at "):]); ok {
			return Spec{Next: nextClock(now, h, m, nil), Repeating: true}, nil
		}
	}
	if strings.HasPrefix(s, "daily at ") {
		if h, m, ok := clock(s[len("daily at "):]); ok {
			return Spec{Next: nextClock(now, h, m, nil), Repeating: true}, nil
		}
	}
	if strings.HasPrefix(s, "weekdays at ") {
		if h, m, ok := clock(s[len("weekdays at "):]); ok {
			days := map[time.Weekday]bool{time.Monday: true, time.Tuesday: true, time.Wednesday: true, time.Thursday: true, time.Friday: true}
			return Spec{Next: nextClock(now, h, m, days), Repeating: true}, nil
		}
	}
	if strings.HasPrefix(s, "weekends at ") {
		if h, m, ok := clock(s[len("weekends at "):]); ok {
			return Spec{Next: nextClock(now, h, m, map[time.Weekday]bool{time.Saturday: true, time.Sunday: true}), Repeating: true}, nil
		}
	}
	weekdays := []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}
	for i, name := range weekdays {
		p := "every " + name + " "
		if strings.HasPrefix(s, p) {
			if h, m, ok := clock(s[len(p):]); ok {
				return Spec{Next: nextClock(now, h, m, map[time.Weekday]bool{time.Weekday(i): true}), Repeating: true}, nil
			}
		}
	}
	if fields := strings.Fields(s); len(fields) == 5 {
		if next, ok := nextCron(fields, now); ok {
			return Spec{Next: next, Repeating: true}, nil
		}
	}
	return bad()
}

func duration(s string) (time.Duration, error) {
	if len(s) < 2 {
		return 0, errors.New("duration")
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || n <= 0 {
		return 0, errors.New("duration")
	}
	switch s[len(s)-1] {
	case 'm':
		return time.Duration(n) * time.Minute, nil
	case 'h':
		return time.Duration(n) * time.Hour, nil
	case 'd':
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return 0, errors.New("duration")
}
func clock(s string) (int, int, bool) {
	s = strings.TrimSpace(s)
	pm := strings.HasSuffix(s, "pm")
	am := strings.HasSuffix(s, "am")
	if pm || am {
		s = strings.TrimSpace(s[:len(s)-2])
	}
	parts := strings.Split(s, ":")
	h, e := strconv.Atoi(parts[0])
	if e != nil {
		return 0, 0, false
	}
	m := 0
	if len(parts) == 2 {
		m, e = strconv.Atoi(parts[1])
		if e != nil {
			return 0, 0, false
		}
	} else if len(parts) != 1 {
		return 0, 0, false
	}
	if am || pm {
		if h < 1 || h > 12 {
			return 0, 0, false
		}
		if h == 12 {
			h = 0
		}
		if pm {
			h += 12
		}
	}
	return h, m, h < 24 && m < 60
}
func nextClock(now time.Time, h, m int, days map[time.Weekday]bool) time.Time {
	for n := 0; n < 8; n++ {
		d := now.AddDate(0, 0, n)
		candidate := time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, now.Location())
		if candidate.After(now) && (days == nil || days[candidate.Weekday()]) {
			return candidate
		}
	}
	return time.Time{}
}
func nextCron(fields []string, now time.Time) (time.Time, bool) {
	for i, limits := range [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}} {
		if !fieldValid(fields[i], limits[0], limits[1]) {
			return time.Time{}, false
		}
	}
	for n := 1; n <= 366*24*60; n++ {
		t := now.Truncate(time.Minute).Add(time.Duration(n) * time.Minute)
		if field(fields[0], t.Minute(), 0, 59) && field(fields[1], t.Hour(), 0, 23) && field(fields[2], t.Day(), 1, 31) && field(fields[3], int(t.Month()), 1, 12) && field(fields[4], int(t.Weekday()), 0, 6) {
			return t, true
		}
	}
	return time.Time{}, false
}
func fieldValid(expr string, min, max int) bool {
	for _, part := range strings.Split(expr, ",") {
		if part == "*" {
			continue
		}
		p := strings.Split(part, "-")
		if len(p) > 2 {
			return false
		}
		for _, v := range p {
			n, e := strconv.Atoi(v)
			if e != nil || n < min || n > max {
				return false
			}
		}
		if len(p) == 2 {
			a, _ := strconv.Atoi(p[0])
			b, _ := strconv.Atoi(p[1])
			if a > b {
				return false
			}
		}
	}
	return true
}
func field(expr string, value, min, max int) bool {
	for _, part := range strings.Split(expr, ",") {
		if part == "*" {
			return true
		}
		lo, hi := 0, 0
		if strings.Contains(part, "-") {
			p := strings.SplitN(part, "-", 2)
			lo, _ = strconv.Atoi(p[0])
			hi, _ = strconv.Atoi(p[1])
		} else {
			lo, _ = strconv.Atoi(part)
			hi = lo
		}
		if lo >= min && hi <= max && value >= lo && value <= hi {
			return true
		}
	}
	return false
}

type Job struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Schedule     string    `json:"schedule"`
	Prompt       string    `json:"prompt"`
	Skills       []string  `json:"skills,omitempty"`
	Deliver      string    `json:"deliver,omitempty"`
	Repeat       int       `json:"repeat,omitempty"`
	Runs         int       `json:"runs"`
	Next         time.Time `json:"next_run"`
	Paused       bool      `json:"paused,omitempty"`
	Unattended   bool      `json:"unattended"`
	Repeating    bool      `json:"repeating"`
	LastFailure  string    `json:"last_failure,omitempty"`
	RetryCount   int       `json:"retry_count,omitempty"`
	RetryUntil   time.Time `json:"retry_until,omitzero"`
	RetainedChat *ChatRef  `json:"retained_chat,omitempty"`
	Owner        *ChatRef  `json:"owner,omitempty"`
	LastRun      time.Time `json:"last_run,omitzero"`
	LastRunID    string    `json:"last_run_id,omitempty"`
	LastDuration int64     `json:"last_duration_ms,omitempty"`
	LastOutcome  string    `json:"last_outcome,omitempty"`
	Occurrence   string    `json:"occurrence,omitempty"`
	Check        *Check    `json:"check,omitempty"`
	Recent       []Due     `json:"recent,omitempty"`
}

type ChatRef struct {
	ID        string `json:"id"`
	CreatedAt string `json:"created_at"`
	Profile   string `json:"profile,omitempty"`
}
type Args struct {
	Action, Schedule, Prompt, Name, Skill, JobID, Deliver string
	Skills                                                []string
	Repeat                                                int
	Unattended                                            *bool
	Owner                                                 *ChatRef
	Check                                                 *Check // set on the page only; an empty service removes it
}
type Reply struct {
	Job     Job    `json:"job,omitempty"`
	Jobs    []Job  `json:"jobs,omitempty"`
	Message string `json:"message,omitempty"`
}
type Result struct {
	Answer       string
	Failed       bool
	Failure      string
	Retryable    bool
	Interrupted  bool
	ChatID       string
	RunID        string
	SentText     string `json:"-"`
	SentMessage  string `json:"-"`
	RetainedChat *ChatRef
	Notify       bool
	Pause        bool
	Quiet        bool       `json:",omitempty"`
	Occurrence   string     `json:",omitempty"`
	Turn         int        `json:",omitempty"`
	Artifacts    []Artifact `json:",omitempty"`
	Replayed     bool       `json:"-"`
}

// SilentReply is the older way a job said it had nothing to report. A reply that is
// exactly this and nothing else still counts, so jobs people wrote keep working.
const SilentReply = "[SILENT]"

func IsSilentReply(answer string) bool { return strings.TrimSpace(answer) == SilentReply }

func (r Result) Silent() bool { return !r.Failed && (r.Quiet || IsSilentReply(r.Answer)) }

type Runner func(context.Context, Job) Result
type Manager struct {
	mu           sync.Mutex
	runMu        sync.Mutex
	root         string
	now          func() time.Time
	run          Runner
	check        Checker
	jobs         []Job
	storeInfo    os.FileInfo
	runContext   context.Context
	notice       func(string)
	finish       func(Job, Result, bool)
	publishOwned func(Job, Result) error
	changed      func()
	owned        bool
	active       map[string]ownedRun
	starting     map[string]bool
	ownerJobs    map[ChatRef][]int
}

func New(profileRoot string, now func() time.Time, run Runner) *Manager {
	if now == nil {
		now = time.Now
	}
	m := &Manager{root: filepath.Join(profileRoot, "cron"), now: now, run: run}
	_ = m.load()
	return m
}
func (m *Manager) Root() string         { return m.root }
func (m *Manager) SetRunner(run Runner) { m.mu.Lock(); m.run = run; m.mu.Unlock() }
func (m *Manager) SetProfileRoot(root string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.root = filepath.Join(root, "cron")
	for _, run := range m.active {
		run.cancel()
	}
	m.jobs = nil
	m.storeInfo = nil
	err := m.load()
	m.changedLocked()
	return err
}
func (m *Manager) SetHooks(notice func(string), finish func(Job, Result, bool)) {
	m.mu.Lock()
	m.notice, m.finish = notice, finish
	m.mu.Unlock()
}
func (m *Manager) Jobs() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = m.load()
	return append([]Job(nil), m.jobs...)
}
func (m *Manager) StartNow(ref string) (Job, error) {
	m.mu.Lock()
	if err := m.load(); err != nil {
		m.mu.Unlock()
		return Job{}, err
	}
	i, err := m.findLocked(ref)
	if err != nil {
		m.mu.Unlock()
		return Job{}, err
	}
	j := m.jobs[i]
	if m.owned && j.Owner == nil {
		m.mu.Unlock()
		return Job{}, errors.New("attach a chat before running this schedule")
	}
	if _, running := m.active[j.ID]; running || m.starting[j.ID] {
		m.mu.Unlock()
		return Job{}, errors.New("this schedule is already running")
	}
	ctx := m.runContext
	if ctx == nil {
		ctx = context.Background()
	}
	if m.starting == nil {
		m.starting = make(map[string]bool)
	}
	m.starting[j.ID] = true
	m.mu.Unlock()
	go func() {
		started := time.Now()
		reportScheduleFailure(m.runOne(ctx, j, true), started)
		m.mu.Lock()
		delete(m.starting, j.ID)
		m.mu.Unlock()
	}()
	return j, nil
}
func (m *Manager) load() error {
	path := filepath.Join(m.root, "jobs.json")
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		m.jobs, m.storeInfo = nil, nil
		m.ownerJobs = nil
		return nil
	}
	if err != nil {
		return err
	}
	if m.storeInfo != nil && os.SameFile(info, m.storeInfo) && info.ModTime().Equal(m.storeInfo.ModTime()) && info.Size() == m.storeInfo.Size() {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var jobs []Job
	if err := json.Unmarshal(data, &jobs); err != nil {
		return err
	}
	if len(jobs) > maxJobs {
		return fmt.Errorf("job limit reached (%d)", maxJobs)
	}
	for _, job := range jobs {
		if len(job.ID) != 16 {
			return errors.New("invalid job id in store")
		}
		if _, err := hex.DecodeString(job.ID); err != nil {
			return errors.New("invalid job id in store")
		}
		if job.Occurrence != "" && !validOccurrenceID(job.Occurrence) {
			return errors.New("invalid schedule occurrence in store")
		}
	}
	m.jobs, m.storeInfo = jobs, info
	m.indexOwners()
	return nil
}
func (m *Manager) saveLocked() error {
	data, err := json.MarshalIndent(m.jobs, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := filepath.Join(m.root, "jobs.json")
	if err := writeScheduleFile(path, data); err != nil {
		return err
	}
	m.storeInfo, _ = os.Stat(path)
	m.indexOwners()
	m.changedLocked()
	return nil
}
func id() string { b := make([]byte, 8); _, _ = rand.Read(b); return hex.EncodeToString(b) }
func (m *Manager) findLocked(ref string) (int, error) {
	for i := range m.jobs {
		if m.jobs[i].ID == ref {
			return i, nil
		}
	}
	hits := []int{}
	for i := range m.jobs {
		if strings.EqualFold(m.jobs[i].Name, ref) {
			hits = append(hits, i)
		}
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	if len(hits) > 1 {
		names := []string{}
		for _, i := range hits {
			names = append(names, m.jobs[i].ID+" ("+m.jobs[i].Name+")")
		}
		return -1, fmt.Errorf("job name is ambiguous; candidates: %s", strings.Join(names, ", "))
	}
	return -1, fmt.Errorf("job %q not found", ref)
}

func (m *Manager) Apply(ctx context.Context, a Args) (Reply, error) {
	m.mu.Lock()
	if err := m.load(); err != nil {
		m.mu.Unlock()
		return Reply{}, err
	}
	if a.Skill != "" {
		a.Skills = append(a.Skills, a.Skill)
	}
	switch a.Action {
	case "create":
		if len(m.jobs) >= maxJobs {
			m.mu.Unlock()
			return Reply{}, fmt.Errorf("job limit reached (%d)", maxJobs)
		}
		spec, err := Parse(a.Schedule, m.now())
		if err != nil {
			m.mu.Unlock()
			return Reply{}, err
		}
		if strings.TrimSpace(a.Prompt) == "" {
			m.mu.Unlock()
			return Reply{}, errors.New("prompt is required")
		}
		j := Job{ID: id(), Name: strings.TrimSpace(a.Name), Schedule: a.Schedule, Prompt: a.Prompt, Skills: append([]string(nil), a.Skills...), Deliver: a.Deliver, Repeat: a.Repeat, Next: spec.Next, Repeating: spec.Repeating}
		if a.Owner != nil {
			owner := m.profileOwner(*a.Owner)
			j.Owner = &owner
		} else if m.owned {
			m.mu.Unlock()
			return Reply{}, errors.New("create this schedule from its owner chat")
		}
		if a.Unattended != nil {
			j.Unattended = *a.Unattended
		}
		if j.Name == "" {
			j.Name = j.ID
		}
		m.jobs = append(m.jobs, j)
		err = m.saveLocked()
		if err != nil {
			m.jobs = m.jobs[:len(m.jobs)-1]
		}
		m.mu.Unlock()
		return Reply{Job: j, Message: "created " + j.Name}, err
	case "list":
		jobs := append([]Job(nil), m.jobs...)
		m.mu.Unlock()
		return Reply{Jobs: jobs}, nil
	case "update":
		i, err := m.findLocked(a.JobID)
		if err != nil {
			m.mu.Unlock()
			return Reply{}, err
		}
		j := m.jobs[i]
		if a.Schedule != "" {
			spec, e := Parse(a.Schedule, m.now())
			if e != nil {
				m.mu.Unlock()
				return Reply{}, e
			}
			j.Schedule, j.Next, j.Repeating = a.Schedule, spec.Next, spec.Repeating
			j.RetryCount, j.RetryUntil = 0, time.Time{}
		}
		if a.Prompt != "" {
			j.Prompt = a.Prompt
		}
		if a.Name != "" {
			j.Name = a.Name
		}
		if a.Skills != nil {
			j.Skills = append([]string(nil), a.Skills...)
		}
		if a.Deliver != "" {
			j.Deliver = a.Deliver
		}
		if a.Repeat > 0 {
			j.Repeat = a.Repeat
		}
		if a.Unattended != nil {
			j.Unattended = *a.Unattended
		}
		if a.Check != nil {
			if j.Check, err = validCheck(*a.Check); err != nil {
				m.mu.Unlock()
				return Reply{}, err
			}
			if j.Check == nil {
				j.Recent = nil
			}
		}
		m.jobs[i] = j
		err = m.saveLocked()
		m.mu.Unlock()
		return Reply{Job: j, Message: "updated " + j.Name}, err
	case "pause", "resume":
		i, err := m.findLocked(a.JobID)
		if err != nil {
			m.mu.Unlock()
			return Reply{}, err
		}
		m.jobs[i].Paused = a.Action == "pause"
		j := m.jobs[i]
		err = m.saveLocked()
		m.mu.Unlock()
		return Reply{Job: j, Message: a.Action + "d " + j.Name}, err
	case "remove":
		i, err := m.findLocked(a.JobID)
		if err != nil {
			m.mu.Unlock()
			return Reply{}, err
		}
		j := m.jobs[i]
		old := append([]Job(nil), m.jobs...)
		m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
		err = m.saveLocked()
		if err != nil {
			m.jobs = old
		} else {
			if run, running := m.active[j.ID]; running {
				run.cancel()
			}
			if j.Owner != nil {
				err = removeJobState(m.root, j)
			}
		}
		m.mu.Unlock()
		return Reply{Job: j, Message: "removed " + j.Name}, err
	case "run":
		i, err := m.findLocked(a.JobID)
		if err != nil {
			m.mu.Unlock()
			return Reply{}, err
		}
		j := m.jobs[i]
		m.mu.Unlock()
		err = m.runOne(ctx, j, true)
		return Reply{Job: j, Message: "started " + j.Name}, err
	default:
		m.mu.Unlock()
		return Reply{}, errors.New("action must be create, list, update, pause, resume, run, or remove")
	}
}

const missingOwner = "Missed run. Attach the schedule to its retained chat or recreate it."
const interruptedRun = "Run interrupted. The schedule will retry."

// Claim this notice on disk before dispatch, without consuming the slot.
func (m *Manager) missedLocked(indices []int, reason string) (func(), error) {
	jobs := make([]Job, 0, len(indices))
	for _, i := range indices {
		jobs = append(jobs, m.jobs[i])
		m.jobs[i].LastFailure = reason
	}
	if err := m.saveLocked(); err != nil {
		for n, i := range indices {
			m.jobs[i] = jobs[n]
		}
		return nil, err
	}
	notice, finish := m.notice, m.finish
	return func() {
		for _, job := range jobs {
			if notice != nil {
				notice(job.Name)
			}
			if finish != nil {
				finish(job, Result{Failed: true, Failure: reason, Notify: true}, true)
			}
		}
	}, nil
}

func (m *Manager) Tick(ctx context.Context) error {
	now := m.now()
	m.mu.Lock()
	if err := m.load(); err != nil {
		m.mu.Unlock()
		return err
	}
	due := []Job{}
	var missed []int
	for i, j := range m.jobs {
		if m.owned && j.Owner == nil && !j.Paused && !j.Next.After(now) && j.LastFailure != missingOwner {
			missed = append(missed, i)
		}
		prepared := j.Occurrence != ""
		resuming := prepared && (j.RetryCount == 0 || j.Paused)
		if (!m.owned || j.Owner != nil) && (resuming || !j.Paused && !j.Next.After(now)) {
			due = append(due, j)
		}
	}
	sort.SliceStable(due, func(i, j int) bool { return due[i].Next.Before(due[j].Next) })
	var send func()
	if len(missed) > 0 {
		var err error
		send, err = m.missedLocked(missed, missingOwner)
		if err != nil {
			m.mu.Unlock()
			return err
		}
	}
	m.mu.Unlock()
	if send != nil {
		send()
	}
	for _, j := range due {
		if err := m.runOne(ctx, j, false); err != nil {
			return err
		}
	}
	return nil
}
func (m *Manager) runOne(ctx context.Context, j Job, manual bool) error {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	m.mu.Lock()
	if err := m.load(); err != nil {
		m.mu.Unlock()
		return err
	}
	i, err := m.findLocked(j.ID)
	if err != nil || (!manual && (!m.jobs[i].Next.Equal(j.Next) || m.jobs[i].Occurrence != j.Occurrence)) {
		m.mu.Unlock()
		return nil
	}
	if m.jobs[i].Check != nil {
		m.mu.Unlock()
		var goOn bool
		if ctx, goOn, err = m.checkDue(ctx, j.ID, j.Next, manual); !goOn {
			return err
		}
		m.mu.Lock()
		if i, err = m.findLocked(j.ID); err != nil {
			m.mu.Unlock()
			return nil
		}
	}
	j = m.jobs[i]
	pausedRecovery := !manual && j.Paused
	if pausedRecovery && (j.Occurrence == "" || !m.owned || j.Owner == nil) {
		m.mu.Unlock()
		return nil
	}
	if m.owned && j.Owner == nil {
		m.mu.Unlock()
		return errors.New("attach a chat before running this schedule")
	}
	runner, root := m.run, m.root
	var staged *Occurrence
	var saved jobState
	var replayed bool
	var interrupted func()
	resuming := j.Occurrence != "" && j.RetryCount == 0
	if m.owned && j.Owner != nil {
		if j.Occurrence == "" {
			j.Occurrence = id()
			m.jobs[i] = j
			if err := m.saveLocked(); err != nil {
				m.jobs[i].Occurrence = ""
				m.mu.Unlock()
				return err
			}
		}
		saved, err = readJobState(root, j)
		if err != nil {
			m.mu.Unlock()
			return schedulePhase("state_read", err)
		}
		replayed = saved.Receipt != nil && saved.Receipt.ID == j.Occurrence
		// A paused schedule can finish publishing a committed manual run.
		// Any unfinished attempt still requires an explicit run or resume.
		if pausedRecovery && !replayed {
			m.mu.Unlock()
			return nil
		}
		if resuming && !replayed && j.LastFailure != interruptedRun {
			interrupted, err = m.missedLocked([]int{i}, interruptedRun)
			if err != nil {
				m.mu.Unlock()
				return err
			}
		}
		staged = &Occurrence{owner: *j.Owner, id: j.Occurrence, report: cloneState(saved.Values), checkpoint: cloneState(saved.Values)}
		defer staged.close()
	}
	startedAt := m.now()
	if replayed {
		startedAt = saved.Receipt.At
	}
	clock := time.Now()
	if j.Owner != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		if m.active == nil {
			m.active = make(map[string]ownedRun)
		}
		m.active[j.ID] = ownedRun{owner: *j.Owner, cancel: cancel}
		defer cancel()
		defer m.endOwnedRun(j.ID)
	}
	m.mu.Unlock()
	if interrupted != nil {
		interrupted()
	}
	if runner == nil && !replayed {
		return errors.New("scheduled runner is unavailable")
	}
	if ctx.Err() != nil {
		return nil
	}
	var result Result
	if replayed {
		result = saved.Receipt.Result
	} else {
		result = runner(WithOccurrence(ctx, staged), j)
	}
	m.mu.Lock()
	if m.root != root {
		m.mu.Unlock()
		return nil
	}
	if err := m.load(); err != nil {
		m.mu.Unlock()
		return err
	}
	i, err = m.findLocked(j.ID)
	if err != nil {
		m.mu.Unlock()
		return nil
	}
	current := m.jobs[i]
	if staged != nil && (current.Owner == nil || *current.Owner != staged.owner || current.Occurrence != staged.id) {
		m.mu.Unlock()
		return nil
	}
	current.LastRun, current.LastRunID, current.LastDuration = startedAt, result.RunID, time.Since(clock).Milliseconds()
	current.LastOutcome = "done"
	if result.Failed {
		current.LastOutcome = "failed"
	}
	if result.Pause {
		current.Paused, current.LastFailure = true, result.Failure
		current.Occurrence = ""
		m.jobs[i] = current
		err := m.saveLocked()
		finish := m.finish
		m.mu.Unlock()
		if err == nil && finish != nil {
			result.Notify = true
			finish(j, result, true)
		}
		return err
	}
	if result.Interrupted || staged != nil && ctx.Err() != nil {
		current.Next = m.now()
		current.LastOutcome = "failed"
		if staged != nil && current.LastFailure != interruptedRun {
			m.jobs[i] = current
			send, err := m.missedLocked([]int{i}, interruptedRun)
			m.mu.Unlock()
			if err == nil {
				send()
			}
			return err
		}
		m.jobs[i] = current
		err := m.saveLocked()
		m.mu.Unlock()
		return err
	}
	delays := [...]time.Duration{5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
	if result.Retryable && current.Schedule == j.Schedule && current.RetryCount >= 0 && current.RetryCount < len(delays) {
		retryAt := m.now().Add(delays[current.RetryCount])
		until := current.RetryUntil
		if until.IsZero() && current.Repeating {
			spec, _ := Parse(current.Schedule, j.Next)
			until = spec.Next
		}
		if until.IsZero() || retryAt.Before(until) {
			current.Next, current.RetryUntil = retryAt, until
			current.RetryCount++
			current.LastOutcome = "retry_pending"
			m.jobs[i] = current
			err := m.saveLocked()
			finish := m.finish
			m.mu.Unlock()
			if finish != nil {
				finish(j, result, false)
			}
			return err
		}
	}
	if staged != nil {
		if err := m.settleOwnedLocked(root, j, staged, &saved, result, startedAt); err != nil {
			m.mu.Unlock()
			return schedulePhase("state_commit", err)
		}
		result = saved.Receipt.Result
	}
	m.mu.Unlock()
	if staged != nil {
		if err := m.publishOccurrence(root, j, &saved, replayed); err != nil {
			return err
		}
	} else if err := writeOutput(root, j.ID, m.now(), "", result); err != nil {
		return err
	}
	silent := result.Silent()
	keep := !silent
	m.mu.Lock()
	if m.root != root {
		m.mu.Unlock()
		return nil
	}
	if err := m.load(); err != nil {
		m.mu.Unlock()
		return err
	}
	i, e := m.findLocked(j.ID)
	if e == nil {
		current := m.jobs[i]
		current.LastRun, current.LastRunID, current.LastDuration, current.LastOutcome = startedAt, result.RunID, time.Since(clock).Milliseconds(), "done"
		if result.Failed {
			current.LastOutcome = "failed"
		} else if silent {
			current.LastOutcome = "silent"
		}
		current.Runs++
		current.Occurrence = ""
		current.RetryCount, current.RetryUntil = 0, time.Time{}
		if keep && result.RetainedChat != nil {
			current.RetainedChat = result.RetainedChat
		}
		notify := !silent && (result.Failed || strings.TrimSpace(result.Answer) != "")
		if result.Failed {
			if current.LastFailure == result.Failure {
				notify = false
			}
			current.LastFailure = result.Failure
		} else {
			current.LastFailure = ""
		}
		remove := !current.Repeating || (current.Repeat > 0 && current.Runs >= current.Repeat)
		if remove {
			m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
		} else {
			spec, _ := Parse(current.Schedule, m.now())
			current.Next = spec.Next
			if j.RetryUntil.After(m.now()) {
				current.Next = j.RetryUntil
			}
			m.jobs[i] = current
		}
		saveErr := m.saveLocked()
		if saveErr != nil && staged != nil {
			if remove {
				m.jobs = append(m.jobs, j)
			} else {
				m.jobs[i] = j
			}
			m.indexOwners()
			m.mu.Unlock()
			return saveErr
		}
		notice, finish := m.notice, m.finish
		if remove && staged != nil {
			saveErr = removeJobState(root, j)
		}
		m.mu.Unlock()
		if staged == nil && notify && notice != nil {
			notice(j.Name)
		}
		if staged == nil && finish != nil {
			result.Notify = notify
			finish(j, result, keep)
		}
		return saveErr
	} else {
		m.mu.Unlock()
	}
	return nil
}

func (m *Manager) Run(ctx context.Context) {
	m.mu.Lock()
	m.runContext = ctx
	m.mu.Unlock()
	defer func() {
		m.runMu.Lock()
		m.runMu.Unlock()
	}()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	tick := func() {
		started := time.Now()
		reportScheduleFailure(m.Tick(ctx), started)
	}
	tick()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tick()
		}
	}
}
