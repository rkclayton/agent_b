package cron

import (
	"context"
	"errors"
	"strings"
	"time"
)

// recentLimit bounds a job's list of due times.
const recentLimit = 10

// Check is a read of a saved service, made with no model when the job comes due. The
// person sets it on the job's own page; no tool can (item 3dd).
type Check struct {
	Service   string `json:"service"`
	Operation string `json:"operation"`
}

// CheckReply is what a check found: Body when there is something to do, Failure when the
// service could not say, neither when there is nothing.
type CheckReply struct{ Body, Failure string }

type Checker func(context.Context, Job) CheckReply

// Due is one time a checked job came due: "ran", "nothing" or "check_failed".
type Due struct {
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"`
	Reason  string    `json:"reason,omitempty"`
}

type checkReplyKey struct{}

// CheckReplyFrom is the reply that let this run start.
func CheckReplyFrom(ctx context.Context) string {
	body, _ := ctx.Value(checkReplyKey{}).(string)
	return body
}

func (m *Manager) SetChecker(check Checker) { m.mu.Lock(); m.check = check; m.mu.Unlock() }

// checkDue makes the job's check and says whether the run goes on. It is the one thing
// that keeps a due run from starting, and only a job carrying a check has it. A run the
// person starts himself always goes on. An attempt that already has its receipt is only
// being published, so nothing is asked again.
func (m *Manager) checkDue(ctx context.Context, id string, next time.Time, manual bool) (context.Context, bool, error) {
	m.mu.Lock()
	i, err := m.findLocked(id)
	if err != nil {
		m.mu.Unlock()
		return ctx, true, nil
	}
	job, check, root := m.jobs[i], m.check, m.root
	if job.Check == nil || job.Paused && !manual || m.owned && job.Owner == nil {
		m.mu.Unlock()
		return ctx, true, nil
	}
	if job.Occurrence != "" && job.Owner != nil {
		if saved, err := readJobState(root, job); err != nil || saved.Receipt != nil && saved.Receipt.ID == job.Occurrence {
			m.mu.Unlock()
			return ctx, true, nil
		}
	}
	m.mu.Unlock()
	reply := CheckReply{Failure: "checks are unavailable"}
	if check != nil {
		reply = check(ctx, job)
	}
	if ctx.Err() != nil {
		return ctx, false, nil // closing: the job is still due
	}
	m.mu.Lock()
	if m.root != root {
		m.mu.Unlock()
		return ctx, false, nil
	}
	if err := m.load(); err != nil {
		m.mu.Unlock()
		return ctx, false, err
	}
	i, err = m.findLocked(id)
	if err != nil || !manual && (m.jobs[i].Paused || !m.jobs[i].Next.Equal(next)) || m.jobs[i].Check == nil || *m.jobs[i].Check != *job.Check {
		m.mu.Unlock()
		return ctx, false, nil // changed while the service was asked
	}
	due := Due{At: m.now(), Outcome: "ran"}
	if !manual && reply.Failure != "" {
		due.Outcome, due.Reason = "check_failed", reply.Failure
	} else if !manual && strings.TrimSpace(reply.Body) == "" {
		due.Outcome = "nothing"
	}
	before := m.jobs[i]
	current := before
	current.Recent = append([]Due{due}, before.Recent[:min(len(before.Recent), recentLimit-1)]...)
	if due.Outcome == "ran" {
		m.jobs[i] = current
		if err := m.saveLocked(); err != nil {
			m.jobs[i] = before
			m.mu.Unlock()
			return ctx, false, err
		}
		m.mu.Unlock()
		if strings.TrimSpace(reply.Body) != "" {
			ctx = context.WithValue(ctx, checkReplyKey{}, reply.Body)
		}
		return ctx, true, nil
	}
	current.Occurrence, current.RetryCount, current.RetryUntil = "", 0, time.Time{}
	if current.Repeating {
		spec, _ := Parse(current.Schedule, m.now())
		current.Next = spec.Next
	} else {
		current.Paused = true // a one-time job is kept, not dropped unrun
	}
	m.jobs[i] = current
	if due.Outcome == "check_failed" && before.LastFailure != "Check failed: "+due.Reason {
		send, err := m.missedLocked([]int{i}, "Check failed: "+due.Reason)
		if err != nil {
			m.jobs[i] = before
		}
		m.mu.Unlock()
		if err == nil {
			send()
		}
		return ctx, false, err
	}
	if due.Outcome == "nothing" {
		m.jobs[i].LastFailure = ""
	}
	if err := m.saveLocked(); err != nil {
		m.jobs[i] = before
		m.mu.Unlock()
		return ctx, false, err
	}
	m.mu.Unlock()
	return ctx, false, nil
}

func validCheck(check Check) (*Check, error) {
	check.Service, check.Operation = strings.TrimSpace(check.Service), strings.TrimSpace(check.Operation)
	if check.Service == "" {
		return nil, nil
	}
	if check.Operation == "" || len(check.Service)+len(check.Operation) > 2048 {
		return nil, errors.New("choose what to read from " + check.Service)
	}
	return &check, nil
}
