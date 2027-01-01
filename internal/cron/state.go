package cron

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	stateKeyLimit     = 32
	stateHistoryLimit = 32
	stateValueLimit   = 2048
	stateBytesLimit   = 64 << 10
	stateFileLimit    = 2 << 20
)

type StateValue struct {
	Version uint64          `json:"version"`
	Value   json.RawMessage `json:"value"`
}

type StateRecord struct {
	Key string `json:"key"`
	ID  string `json:"item_id,omitempty"`
	StateValue
}

type StateSnapshot struct {
	Values  map[string]StateValue `json:"values"`
	History []StateRecord         `json:"history"`
}

type StateOperation struct {
	Action        string
	Key           string
	ItemID        string
	Value         json.RawMessage
	ExpectVersion *uint64
	Checkpoint    bool
	Limit         int
}

type StateReply struct {
	Value   *StateValue   `json:"value,omitempty"`
	History []StateRecord `json:"history,omitempty"`
	Found   bool          `json:"found"`
	Keys    int           `json:"key_limit"`
	Records int           `json:"history_limit"`
	Bytes   int           `json:"value_byte_limit"`
	Total   int           `json:"state_byte_limit"`
}

type Artifact struct {
	Page     []byte `json:"-"`
	Existing bool   `json:"existing,omitempty"`
	Offline  bool   `json:"offline,omitempty"`
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
	Digest   string `json:"sha256,omitempty"`
	Explicit bool   `json:"explicit,omitempty"`
}

type occurrenceReceipt struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Result  Result    `json:"result"`
	Claimed bool      `json:"claimed,omitempty"`
}

type jobState struct {
	Owner   ChatRef            `json:"owner"`
	Values  StateSnapshot      `json:"state"`
	Receipt *occurrenceReceipt `json:"receipt,omitempty"`
}

type stateView struct {
	StateSnapshot
	bytes int
}

// Occurrence holds a private staging area for one attempt. Only its manager
// can turn the selected view and the final report into a durable receipt.
type Occurrence struct {
	mu         sync.Mutex
	owner      ChatRef
	id         string
	report     stateView
	checkpoint stateView
	closed     bool
	quiet      bool
	artifacts  []Artifact
	answer     string
	turn       int
}

type occurrenceKey struct{}

func withOccurrence(ctx context.Context, occurrence *Occurrence) context.Context {
	return context.WithValue(ctx, occurrenceKey{}, occurrence)
}

func WithOccurrence(ctx context.Context, occurrence *Occurrence) context.Context {
	if occurrence == nil {
		return ctx
	}
	return withOccurrence(ctx, occurrence)
}

func CurrentOccurrence(ctx context.Context) *Occurrence {
	occurrence, _ := ctx.Value(occurrenceKey{}).(*Occurrence)
	return occurrence
}

func (o *Occurrence) Matches(chatID, created string) bool {
	return o != nil && o.owner.ID == chatID && o.owner.CreatedAt == created
}

func (o *Occurrence) KeepArtifacts(artifacts []Artifact) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.closed {
		o.artifacts = append([]Artifact(nil), artifacts...)
	}
}

func (o *Occurrence) KeepAnswer(answer string, turn int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.closed {
		o.answer, o.turn = answer, turn
	}
}

// NothingToReport is true once the run said, through its state tool, that this
// occurrence has nothing to deliver.
func (o *Occurrence) NothingToReport() bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.quiet
}

func (o *Occurrence) Answer() (string, int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.answer, o.turn
}

func cloneState(source StateSnapshot) stateView {
	out := stateView{StateSnapshot: StateSnapshot{Values: make(map[string]StateValue, len(source.Values)), History: append([]StateRecord{}, source.History...)}}
	for key, value := range source.Values {
		out.Values[key] = value
		out.bytes += stateValueSize(key, "", value.Value)
	}
	for _, record := range out.History {
		out.bytes += stateValueSize(record.Key, record.ID, record.Value)
	}
	return out
}

func stateValueSize(key, id string, value json.RawMessage) int {
	return len(key) + len(id) + len(value) + 96
}

func validStateName(value string) bool {
	if value == "" || len(value) > 80 {
		return false
	}
	for _, r := range value {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("._-/", r) {
			return false
		}
	}
	return true
}

func validOccurrenceID(value string) bool {
	if len(value) != 16 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (o *Occurrence) Apply(operation StateOperation) (StateReply, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := StateReply{Keys: stateKeyLimit, Records: stateHistoryLimit, Bytes: stateValueLimit, Total: stateBytesLimit}
	if o.closed {
		return out, errors.New("this scheduled occurrence has ended")
	}
	if operation.Action == "nothing_to_report" {
		o.quiet = true
		return out, nil
	}
	view := &o.report
	if operation.Checkpoint {
		view = &o.checkpoint
	}
	if operation.Action == "history" {
		if operation.Key != "" && !validStateName(operation.Key) || operation.Limit < 0 || operation.Limit > 16 {
			return out, errors.New("history needs a valid optional key and up to 16 entries")
		}
		limit := operation.Limit
		if limit == 0 {
			limit = 8
		}
		for index := len(view.History) - 1; index >= 0 && len(out.History) < limit; index-- {
			record := view.History[index]
			if operation.Key == "" || record.Key == operation.Key {
				out.History = append(out.History, record)
			}
		}
		out.Found = len(out.History) > 0
		return out, nil
	}
	if !validStateName(operation.Key) {
		return out, errors.New("state key must contain at most 80 letters, numbers or . _ - /")
	}
	value, found := view.Values[operation.Key]
	if operation.Action == "get" {
		if found {
			out.Found, out.Value = true, &value
		}
		return out, nil
	}
	if len(operation.Value) == 0 || len(operation.Value) > stateValueLimit || !json.Valid(operation.Value) {
		return out, fmt.Errorf("state value must be JSON within %d bytes", stateValueLimit)
	}
	switch operation.Action {
	case "update":
		if operation.ExpectVersion == nil {
			return out, errors.New("update needs the version from get, or 0 for a new key")
		}
		if *operation.ExpectVersion != value.Version {
			return out, fmt.Errorf("state key is at version %d; read it again before updating", value.Version)
		}
	case "append":
		if !validStateName(operation.ItemID) {
			return out, errors.New("append needs a stable item_id")
		}
		for _, record := range view.History {
			if record.Key != operation.Key || record.ID != operation.ItemID {
				continue
			}
			if string(record.Value) != string(operation.Value) {
				return out, errors.New("that item_id already has a different value")
			}
			out.Found, out.Value = true, &record.StateValue
			return out, nil
		}
	default:
		return out, errors.New("state action must be get, history, append, update, or nothing_to_report")
	}
	if !found && len(view.Values) >= stateKeyLimit {
		return out, fmt.Errorf("job state already holds %d keys; inspect or reset it in Schedules", stateKeyLimit)
	}
	record := StateRecord{
		Key: operation.Key, ID: operation.ItemID,
		StateValue: StateValue{Version: value.Version + 1, Value: append(json.RawMessage(nil), operation.Value...)},
	}
	bytes := view.bytes + stateValueSize(record.Key, "", record.Value) + stateValueSize(record.Key, record.ID, record.Value)
	if found {
		bytes -= stateValueSize(record.Key, "", value.Value)
	}
	if len(view.History) == stateHistoryLimit {
		old := view.History[0]
		bytes -= stateValueSize(old.Key, old.ID, old.Value)
	}
	if bytes > stateBytesLimit {
		return out, fmt.Errorf("job state exceeds %d bytes; use a smaller value or reset it in Schedules", stateBytesLimit)
	}
	if len(view.History) == stateHistoryLimit {
		view.History = view.History[1:]
	}
	view.Values[record.Key], view.bytes = record.StateValue, bytes
	view.History = append(view.History, record)
	out.Found, out.Value = true, &record.StateValue
	return out, nil
}

func statePath(root, jobID string) (string, error) {
	if !validStateName(jobID) || !filepath.IsLocal(jobID) || filepath.Base(jobID) != jobID {
		return "", errors.New("invalid schedule ID")
	}
	return filepath.Join(root, "state", jobID+".json"), nil
}

func readJobState(root string, job Job) (jobState, error) {
	path, err := statePath(root, job.ID)
	if err != nil {
		return jobState{}, err
	}
	if job.Owner == nil {
		return jobState{}, errors.New("attach a verified owner before using schedule state")
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return jobState{Owner: *job.Owner, Values: cloneState(StateSnapshot{}).StateSnapshot}, nil
	}
	if err != nil {
		return jobState{}, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, stateFileLimit+1))
	if err != nil {
		return jobState{}, err
	}
	var state jobState
	if len(raw) > stateFileLimit || json.Unmarshal(raw, &state) != nil || state.Owner != *job.Owner ||
		len(state.Values.Values) > stateKeyLimit || len(state.Values.History) > stateHistoryLimit || cloneState(state.Values).bytes > stateBytesLimit {
		return jobState{}, errors.New("the saved schedule state is invalid or belongs to a different owner")
	}
	if state.Receipt != nil && (!validOccurrenceID(state.Receipt.ID) || state.Receipt.ID != state.Receipt.Result.Occurrence) {
		return jobState{}, errors.New("the saved schedule receipt has an invalid occurrence")
	}
	return state, nil
}

func writeJobState(root string, job Job, state jobState) error {
	path, err := statePath(root, job.ID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(data) > stateFileLimit {
		return errors.New("the completed schedule report exceeds the state file limit")
	}
	return writeScheduleFile(path, data)
}

func writeScheduleFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".schedule-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
