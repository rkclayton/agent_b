package cron

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"
)

type ownedRun struct {
	owner     ChatRef
	cancel    context.CancelFunc
	executing bool
}

type OwnedJob struct {
	Job
	Executing bool `json:"executing"`
}

func (m *Manager) RequireOwners(changed func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.owned, m.changed = true, changed
	m.active = make(map[string]ownedRun)
}

func (m *Manager) profileOwner(owner ChatRef) ChatRef {
	owner.Profile = filepath.Base(filepath.Dir(m.root))
	return owner
}

func (m *Manager) changedLocked() {
	if m.changed != nil {
		m.changed()
	}
}

func (m *Manager) OwnsCurrentProfile(owner ChatRef) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return owner.Profile == m.profileOwner(owner).Profile
}

func (m *Manager) MarkExecuting(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.active[id]
	if ok && !run.executing {
		run.executing = true
		m.active[id] = run
		m.changedLocked()
	}
}

func (m *Manager) endOwnedRun(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.active, id)
	m.changedLocked()
}

func (m *Manager) Views() []OwnedJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	views := make([]OwnedJob, 0, len(m.jobs))
	for _, job := range m.jobs {
		views = append(views, OwnedJob{Job: job, Executing: m.active[job.ID].executing})
	}
	return views
}

func (m *Manager) indexOwners() {
	m.ownerJobs = make(map[ChatRef][]int)
	for index, job := range m.jobs {
		if job.Owner != nil {
			m.ownerJobs[*job.Owner] = append(m.ownerJobs[*job.Owner], index)
		}
	}
}

type OwnerSummary struct {
	Count, Paused int
	Running       bool
	Next          time.Time
}

func (m *Manager) Summary(owner ChatRef) OwnerSummary {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.summaryLocked(m.profileOwner(owner))
}

func (m *Manager) summaryLocked(owner ChatRef) OwnerSummary {
	var result OwnerSummary
	for _, index := range m.ownerJobs[owner] {
		job := m.jobs[index]
		result.Count++
		result.Running = result.Running || m.active[job.ID].executing
		if job.Paused {
			result.Paused++
		} else if result.Next.IsZero() || job.Next.Before(result.Next) {
			result.Next = job.Next
		}
	}
	return result
}

func (m *Manager) AttachLegacy(id string, owner ChatRef) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return Job{}, err
	}
	i, err := m.findLocked(id)
	if err != nil {
		return Job{}, err
	}
	old := m.jobs[i]
	if old.Owner != nil || old.RetainedChat == nil || old.RetainedChat.ID != owner.ID {
		return Job{}, errors.New("this schedule has no verified retained chat to attach")
	}
	retained, parseErr := time.Parse(time.RFC3339Nano, old.RetainedChat.CreatedAt)
	created, ownerErr := time.Parse(time.RFC3339Nano, owner.CreatedAt)
	if parseErr != nil || ownerErr != nil || !retained.Equal(created) {
		return Job{}, errors.New("this schedule's retained chat no longer matches")
	}
	owner = m.profileOwner(owner)
	next := old
	next.Owner, next.Paused = &owner, true
	if next.LastFailure == missingOwner {
		next.LastFailure = ""
	}
	m.jobs[i] = next
	if err := m.saveLocked(); err != nil {
		m.jobs[i] = old
		return Job{}, err
	}
	return next, nil
}

// DeleteOwner holds dispatch while the chat store commits the deletion. A
// journal failure restores the jobs before any scheduler caller can see them.
func (m *Manager) DeleteOwner(owner ChatRef, remove func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	owner = m.profileOwner(owner)
	old := slices.Clone(m.jobs)
	next := slices.DeleteFunc(slices.Clone(old), func(job Job) bool { return job.Owner != nil && *job.Owner == owner })
	if len(next) == len(old) {
		return remove()
	}
	m.jobs = next
	if err := m.saveLocked(); err != nil {
		m.jobs = old
		return err
	}
	if err := remove(); err != nil {
		m.jobs = old
		return errors.Join(err, m.saveLocked())
	}
	for _, run := range m.active {
		if run.owner == owner {
			run.cancel()
		}
	}
	var cleanup error
	for _, job := range old {
		if job.Owner != nil && *job.Owner == owner {
			cleanup = errors.Join(cleanup, removeJobState(m.root, job))
		}
	}
	return cleanup
}
