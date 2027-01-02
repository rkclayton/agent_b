package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"

	"harness/internal/broker"
	"harness/internal/phoneaccess"
)

const jobProtocol = "agent.jobs.v1"
const (
	jobSubmitted = "TASK_STATE_SUBMITTED"
	jobWorking   = "TASK_STATE_WORKING"
	jobWaiting   = "TASK_STATE_INPUT_REQUIRED"
	jobCompleted = "TASK_STATE_COMPLETED"
	jobFailed    = "TASK_STATE_FAILED"
	jobRejected  = "TASK_STATE_REJECTED"
	jobCanceled  = "TASK_STATE_CANCELED"
)

var errJobFrame = errors.New("invalid job frame")
var errMachineOff = errors.New("Waiting for the other machine.")
var errJobVersion = errors.New("peer does not support agent jobs")

type machineFrame struct {
	Card   *machineCard `json:"card,omitempty"`
	Op     string       `json:"op"`
	ID     string       `json:"id"`
	Agent  string       `json:"agent,omitempty"`
	Task   *machineTask `json:"task,omitempty"`
	Index  int          `json:"index,omitempty"`
	Offset int64        `json:"offset,omitempty"`
	Data   []byte       `json:"data,omitempty"`
	End    bool         `json:"end,omitempty"`
}
type machineTask struct {
	ID        string            `json:"id"`
	Context   string            `json:"contextId"`
	Status    machineStatus     `json:"status"`
	History   []machineMessage  `json:"history,omitempty"`
	Artifacts []machineArtifact `json:"artifacts,omitempty"`
}
type machineStatus struct {
	State   string          `json:"state"`
	Message *machineMessage `json:"message,omitempty"`
}
type machineMessage struct {
	ID    string        `json:"messageId"`
	Role  string        `json:"role"`
	Parts []machinePart `json:"parts"`
}
type machinePart struct {
	Text     string `json:"text,omitempty"`
	URL      string `json:"url,omitempty"`
	Filename string `json:"filename,omitempty"`
	Media    string `json:"mediaType,omitempty"`
}
type machineArtifact struct {
	ID    string        `json:"artifactId"`
	Parts []machinePart `json:"parts"`
}

func (f machineFrame) parts() []machinePart {
	if f.Task == nil {
		return nil
	}
	if f.Op == "submit" && len(f.Task.History) == 1 && len(f.Task.History[0].Parts) > 0 {
		return f.Task.History[0].Parts[1:]
	}
	var out []machinePart
	for _, a := range f.Task.Artifacts {
		out = append(out, a.Parts...)
	}
	return out
}

func (f machineFrame) valid() bool {
	if !validDesktopKeyID(f.ID) {
		return false
	}
	if f.Op == "card" {
		return f.Card != nil && f.Agent == "" && f.Task == nil && len(f.Data) == 0 && !f.End && f.Index == 0 && f.Offset == 0 && f.Card.valid()
	}
	if f.Card != nil {
		return false
	}
	if f.Op == "chunk" {
		return f.Agent == "" && f.Task == nil && f.Index >= 0 && f.Index < 8 && f.Offset >= 0 && f.Offset <= phoneaccess.TransferLimit && len(f.Data) <= phoneaccess.ChunkSize && (f.End || len(f.Data) > 0)
	}
	if f.Index != 0 || f.Offset != 0 || f.End || len(f.Data) > 0 {
		return false
	}
	if f.Op == "ack" || f.Op == "cancel" {
		return f.Task == nil && f.Agent == ""
	}
	t := f.Task
	if t == nil || t.ID != f.ID || !validDesktopKeyID(t.Context) {
		return false
	}
	switch f.Op {
	case "status":
		if f.Agent != "" || len(t.History) != 0 || len(t.Artifacts) != 0 || t.Status.Message != nil {
			return false
		}
		return t.Status.State == jobWaiting || t.Status.State == jobWorking || t.Status.State == jobSubmitted
	case "submit":
		if f.Agent == "" || len(f.Agent) > 256 || t.Status.State != jobSubmitted || t.Status.Message != nil || len(t.Artifacts) > 0 || len(t.History) != 1 || !t.History[0].valid("ROLE_USER") {
			return false
		}
	case "result":
		if f.Agent != "" || len(t.History) > 0 || t.Status.Message == nil || !t.Status.Message.valid("ROLE_AGENT") || len(t.Status.Message.Parts) != 1 {
			return false
		}
		switch t.Status.State {
		case jobFailed, jobCompleted, jobRejected, jobCanceled:
		default:
			return false
		}
		seen := map[string]bool{}
		for _, a := range t.Artifacts {
			if a.ID == "" || seen[a.ID] || len(a.Parts) != 1 {
				return false
			}
			seen[a.ID] = true
		}
	default:
		return false
	}
	files := f.parts()
	if len(files) > 8 {
		return false
	}
	seen := map[string]bool{}
	for _, p := range files {
		digest, ok := strings.CutPrefix(p.URL, "urn:sha256:")
		key := strings.ToLower(p.Filename)
		if !ok || len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" || p.Text != "" || !phoneaccess.FileName(p.Filename) || seen[key] || p.Media == "" {
			return false
		}
		seen[key] = true
	}
	return true
}
func (m machineMessage) valid(role string) bool {
	if m.ID == "" || m.Role != role || len(m.Parts) == 0 {
		return false
	}
	p := m.Parts[0]
	return p.Text != "" && p.Filename == "" && p.URL == "" && p.Media == ""
}

type jobPipe struct {
	cardMu       sync.Mutex
	lastCard     string
	ctx          context.Context
	peer, roster string
	verified     func() bool
	route        func() string
	send         func(desktopFrame) error
}

func (p *jobPipe) allowed() bool { return p != nil && p.ctx.Err() == nil && p.verified() }
func (p *jobPipe) direct() bool {
	r := p.route()
	return r == broker.RouteLAN || r == broker.RouteDirect
}
func (p *jobPipe) emit(f machineFrame) error {
	if !p.allowed() {
		return broker.ErrDesktopTicket
	}
	if !f.valid() {
		return errJobFrame
	}
	kind := jobProtocol
	if f.Op == "chunk" || len(f.parts()) > 0 {
		if !p.direct() {
			return broker.ErrDirectRouteRequired
		}
		kind = "part"
	}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if len(data) > 1<<20 {
		return errJobFrame
	}
	return p.send(desktopFrame{Kind: kind, Data: data})
}
func (p *jobPipe) decode(frame desktopFrame) (machineFrame, error) {
	var f machineFrame
	if !p.allowed() {
		return f, broker.ErrDesktopTicket
	}
	if frame.Kind != jobProtocol && frame.Kind != "part" || frame.Method != "" || frame.Target != "" || frame.ID != "" || len(frame.Data) > 1<<20 {
		return f, errJobFrame
	}
	if frame.Kind == "part" && !p.direct() {
		return f, broker.ErrDirectRouteRequired
	}
	dec := json.NewDecoder(bytes.NewReader(frame.Data))
	dec.DisallowUnknownFields()
	if dec.Decode(&f) != nil || dec.Decode(new(any)) != io.EOF || !f.valid() || (frame.Kind == "part") != (f.Op == "chunk" || len(f.parts()) > 0) {
		return f, errJobFrame
	}
	return f, nil
}
