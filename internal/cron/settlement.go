package cron

import (
	"bytes"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type schedulePhaseError struct {
	phase string
	err   error
}

func (e schedulePhaseError) Error() string { return e.err.Error() }
func (e schedulePhaseError) Unwrap() error { return e.err }

func schedulePhase(phase string, err error) error {
	return schedulePhaseError{phase: phase, err: err}
}

func reportScheduleFailure(err error, started time.Time) {
	if err == nil {
		return
	}
	phase, class := "schedule_run", "operation"
	var detail schedulePhaseError
	if errors.As(err, &detail) {
		phase = detail.phase
	}
	switch {
	case errors.Is(err, os.ErrPermission):
		class = "permission"
	case errors.Is(err, os.ErrNotExist):
		class = "missing"
	case errors.Is(err, os.ErrInvalid):
		class = "invalid"
	}
	log.Printf("schedule operation failed phase=%s class=%s duration_ms=%d", phase, class, time.Since(started).Milliseconds())
}

func (o *Occurrence) close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
}

func (m *Manager) SetReportPublisher(publish func(Job, Result) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishOwned = publish
}

func (m *Manager) settleOwnedLocked(root string, job Job, staged *Occurrence, state *jobState, result Result, startedAt time.Time) error {
	if state.Receipt != nil && state.Receipt.ID == staged.id {
		return nil
	}
	staged.close()
	result.Occurrence = staged.id
	result.Quiet = !result.Failed && staged.quiet
	result.Artifacts = nil
	if !result.Failed {
		if result.Silent() {
			state.Values = staged.checkpoint.StateSnapshot
		} else {
			state.Values = staged.report.StateSnapshot
			result.Artifacts = staged.artifacts
		}
	}
	result.Notify = !result.Silent() && (result.Failed || strings.TrimSpace(result.Answer) != "")
	state.Receipt = &occurrenceReceipt{ID: staged.id, At: startedAt, Result: result}
	return writeJobState(root, job, *state)
}

func (m *Manager) currentOccurrenceLocked(root string, job Job) bool {
	if m.root != root || job.Owner == nil {
		return false
	}
	index, err := m.findLocked(job.ID)
	return err == nil && m.jobs[index].Owner != nil &&
		*m.jobs[index].Owner == *job.Owner && m.jobs[index].Occurrence == job.Occurrence
}

func (m *Manager) publishOccurrence(root string, job Job, state *jobState, replayed bool) error {
	m.mu.Lock()
	if !m.currentOccurrenceLocked(root, job) {
		m.mu.Unlock()
		return nil
	}
	receipt := state.Receipt
	result := receipt.Result
	result.Replayed = replayed
	err := writeOutput(root, job.ID, receipt.At, receipt.ID, result)
	publish := m.publishOwned
	m.mu.Unlock()
	if err != nil {
		return schedulePhase("report_write", err)
	}
	if publish != nil && !result.Silent() && !result.Failed && result.Answer != "" {
		if err := publish(job, result); err != nil {
			return schedulePhase("report_project", err)
		}
	}
	m.mu.Lock()
	if receipt.Claimed || !m.currentOccurrenceLocked(root, job) || (!result.Notify && len(result.Artifacts) == 0) {
		m.mu.Unlock()
		return nil
	}
	// Notifications and file delivery have no durable acknowledgement. Claim
	// them before invoking the callbacks so a restart never sends them twice.
	receipt.Claimed = true
	if err := writeJobState(root, job, *state); err != nil {
		receipt.Claimed = false
		m.mu.Unlock()
		return schedulePhase("dispatch_claim", err)
	}
	notice, finish := m.notice, m.finish
	m.mu.Unlock()
	if result.Notify && notice != nil {
		notice(job.Name)
	}
	if finish != nil {
		finish(job, result, !result.Silent())
	}
	return nil
}

func writeOutput(root, id string, at time.Time, occurrence string, result Result) error {
	stamp := at.UTC().Format("20060102T150405.000000000Z")
	if occurrence != "" {
		stamp += "-" + occurrence
	}
	dir := filepath.Join(root, "output", id)
	path := filepath.Join(dir, stamp+".md")
	body := result.Answer
	if result.Failed && result.Failure != "" {
		body += "\n\nFailure: " + result.Failure
	}
	data := []byte(body + "\n")
	if occurrence != "" {
		file, err := os.Open(path)
		if err == nil {
			existing, readErr := io.ReadAll(io.LimitReader(file, int64(len(data))+1))
			_ = file.Close()
			if readErr != nil {
				return readErr
			}
			if !bytes.Equal(existing, data) {
				return errors.New("the saved schedule report differs from its committed occurrence")
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := writeScheduleFile(path, data); err != nil {
		return err
	}
	entries, _ := os.ReadDir(dir)
	var reports []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			reports = append(reports, entry.Name())
		}
	}
	if len(reports) > maxOutputsPerJob {
		for _, name := range reports[:len(reports)-maxOutputsPerJob] {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	return nil
}

func removeJobState(root string, job Job) error {
	if _, err := readJobState(root, job); err != nil {
		return err
	}
	path, err := statePath(root, job.ID)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (m *Manager) InspectState(ref string, reset bool) (StateSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return StateSnapshot{}, err
	}
	index, err := m.findLocked(ref)
	if err != nil {
		return StateSnapshot{}, err
	}
	job := m.jobs[index]
	state, err := readJobState(m.root, job)
	if err != nil || !reset {
		return state.Values, err
	}
	if _, running := m.active[job.ID]; running || m.starting[job.ID] || job.Occurrence != "" {
		return StateSnapshot{}, errors.New("finish the current occurrence before resetting its state")
	}
	state.Values = cloneState(StateSnapshot{}).StateSnapshot
	return state.Values, writeJobState(m.root, job, state)
}
