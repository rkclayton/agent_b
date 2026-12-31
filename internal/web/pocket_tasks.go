package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"harness/internal/agent"
	"harness/internal/chats"
	"harness/internal/events"
	"harness/internal/hostplatform"
	"harness/internal/session"
)

type pocketTask struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	AgentID string `json:"agent_id"`
	Text    string `json:"text"`
	Version int    `json:"version"`
}

type pocketTaskRecord struct {
	pocketTask
	Created time.Time `json:"created"`
}

type pocketReceipt struct {
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id"`
	TaskID    string `json:"task_id"`
	Completed bool   `json:"completed"`
}

func pocketID(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 16 && value == strings.ToLower(value)
}

func pocketLine(value string) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= 60 && !strings.ContainsAny(value, "\r\n")
}

func (s *Server) pocketFolder(kind string) string {
	return filepath.Join(s.roots.Data, ".pocket", kind)
}

func pocketRead(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func pocketWrite(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".pocket-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return hostplatform.AtomicReplace(file.Name(), path)
}

func pocketRecords(folder string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []os.DirEntry
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") && pocketID(strings.TrimSuffix(entry.Name(), ".json")) {
			records = append(records, entry)
		}
	}
	return records, nil
}

func (s *Server) pocketTaskView(task pocketTask) map[string]any {
	cfg := s.ConfigSnapshot()
	name := ""
	if item, ok := cfg.Agent(task.AgentID); ok {
		name = item.Name
	}
	return map[string]any{"id": task.ID, "name": task.Name, "agent_id": task.AgentID, "agent_name": name, "text": task.Text, "version": task.Version}
}

func (s *Server) pocketTasks(device string, request appRequestUnit) reply {
	if s.phone.Access.Peer() != device {
		return problem(403, "phone_access_required")
	}
	dir := s.pocketFolder("tasks")
	switch request.Route {
	case "task.list":
		if !decodePhoneFields(request.Body, &struct{}{}) {
			return problem(400, "invalid_body")
		}
		entries, err := pocketRecords(dir)
		if err != nil {
			return problem(500, "task_read_failed")
		}
		records := make([]pocketTaskRecord, 0, len(entries))
		for _, entry := range entries {
			var record pocketTaskRecord
			if pocketRead(filepath.Join(dir, entry.Name()), &record) != nil {
				return problem(500, "task_read_failed")
			}
			records = append(records, record)
		}
		sort.Slice(records, func(i, j int) bool { return records[i].Created.Before(records[j].Created) })
		tasks := make([]map[string]any, 0, len(records))
		for _, record := range records {
			tasks = append(tasks, s.pocketTaskView(record.pocketTask))
		}
		return jsonReply(200, map[string]any{"tasks": tasks})
	case "task.save":
		var task pocketTask
		if !decodePhoneFields(request.Body, &task) || !pocketLine(task.Name) || strings.TrimSpace(task.Text) == "" || len(task.Text) > 16384 || !utf8.ValidString(task.Text) || task.AgentID == "" {
			return problem(400, "invalid_body")
		}
		cfg := s.ConfigSnapshot()
		if _, ok := cfg.Agent(task.AgentID); !ok {
			return problem(404, "agent_not_found")
		}
		status := http.StatusCreated
		record := pocketTaskRecord{pocketTask: task, Created: time.Now().UTC()}
		if task.ID == "" {
			if task.Version != 0 {
				return problem(400, "invalid_body")
			}
			entries, err := pocketRecords(dir)
			if err != nil {
				return problem(500, "task_read_failed")
			}
			if len(entries) >= 100 {
				return problem(409, "task_limit")
			}
			var id [16]byte
			if _, err := rand.Read(id[:]); err != nil {
				return problem(500, "task_save_failed")
			}
			record.ID = hex.EncodeToString(id[:])
			record.Version = 1
		} else {
			if !pocketID(task.ID) || task.Version < 1 {
				return problem(400, "invalid_body")
			}
			var old pocketTaskRecord
			err := pocketRead(filepath.Join(dir, task.ID+".json"), &old)
			if errors.Is(err, os.ErrNotExist) {
				return problem(404, "task_not_found")
			}
			if err != nil {
				return problem(500, "task_read_failed")
			}
			if old.Version != task.Version {
				return jsonReply(409, map[string]any{"error": "task_changed", "task": s.pocketTaskView(old.pocketTask)})
			}
			record.Created = old.Created
			record.Version++
			status = 200
		}
		if err := pocketWrite(filepath.Join(dir, record.ID+".json"), record); err != nil {
			return problem(500, "task_save_failed")
		}
		s.bus.PublishTransient(events.New("pocket.changed", "", "", map[string]any{}))
		return jsonReply(status, s.pocketTaskView(record.pocketTask))
	case "task.remove", "task.run":
		var asked struct {
			ID string `json:"id"`
		}
		if !decodePhoneFields(request.Body, &asked) || !pocketID(asked.ID) {
			return problem(400, "invalid_body")
		}
		if request.Route == "task.remove" {
			if err := os.Remove(filepath.Join(dir, asked.ID+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
				return problem(500, "task_save_failed")
			}
			s.bus.PublishTransient(events.New("pocket.changed", "", "", map[string]any{}))
			return jsonReply(200, map[string]string{"id": asked.ID})
		}
		return s.runPocketTask(device, request.ID, asked.ID, "", "")
	case "place.event":
		var asked struct {
			EventID string    `json:"event_id"`
			Event   string    `json:"event"`
			Place   string    `json:"place"`
			TaskID  string    `json:"task_id"`
			At      time.Time `json:"at"`
		}
		if !decodePhoneFields(request.Body, &asked) || !pocketID(asked.EventID) || !pocketID(asked.TaskID) || !pocketLine(asked.Place) || asked.At.IsZero() || (asked.Event != "arrived" && asked.Event != "left") {
			return problem(400, "invalid_body")
		}
		label := "Arrived at " + asked.Place
		if asked.Event == "left" {
			label = "Left " + asked.Place
		}
		return s.runPocketTask(device, "place/"+asked.EventID, asked.TaskID, asked.EventID, label)
	}
	return problem(501, "unknown_route")
}

func (s *Server) runPocketTask(device, requestID, taskID, eventID, label string) reply {
	receipt := pocketReceipt{TaskID: taskID}
	var receiptPath string
	if eventID != "" {
		receiptPath = filepath.Join(s.pocketFolder("places"), eventID+".json")
		if err := pocketRead(receiptPath, &receipt); err == nil {
			if receipt.TaskID != taskID {
				return problem(400, "invalid_body")
			}
			if receipt.Completed || receipt.RunID != "" {
				return jsonReply(200, map[string]string{"session_id": receipt.SessionID, "run_id": receipt.RunID})
			}
			if receipt.SessionID != "" {
				submitted, runID, err := s.registry.SubmittedPocketRun(receipt.SessionID, requestID)
				if err != nil {
					return problem(500, "task_read_failed")
				}
				if submitted {
					receipt.RunID, receipt.Completed = runID, true
					if pocketWrite(receiptPath, receipt) != nil {
						return problem(500, "task_save_failed")
					}
					return jsonReply(200, map[string]string{"session_id": receipt.SessionID, "run_id": receipt.RunID})
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return problem(500, "task_read_failed")
		}
	}
	var task pocketTaskRecord
	if err := pocketRead(filepath.Join(s.pocketFolder("tasks"), taskID+".json"), &task); errors.Is(err, os.ErrNotExist) {
		return problem(404, "task_not_found")
	} else if err != nil {
		return problem(500, "task_read_failed")
	}
	cfg := s.ConfigSnapshot()
	if _, ok := cfg.Agent(task.AgentID); !ok {
		return problem(404, "agent_not_found")
	}
	c := phoneCaller(device, requestID)
	if label != "" {
		c.ctx = agent.WithPlaceLabel(c.ctx, label)
	}
	if receipt.SessionID == "" {
		created := chatOp(s, s.chats.Create)(c, chats.CreateInput{AgentID: task.AgentID, Label: task.Name})
		if created.status != 201 {
			return created
		}
		fields, ok := created.body.(map[string]any)
		if !ok {
			return problem(500, "task_run_failed")
		}
		snap, ok := fields["session"].(session.Snapshot)
		if !ok {
			return problem(500, "task_run_failed")
		}
		receipt.SessionID = snap.ID
		if receiptPath != "" {
			if err := s.loadPocketReceipts(); err != nil {
				return problem(500, "task_read_failed")
			}
			if err := pocketWrite(receiptPath, receipt); err != nil {
				return problem(500, "task_save_failed")
			}
			s.pocketReceiptOrder = append(s.pocketReceiptOrder, filepath.Base(receiptPath))
			if err := s.prunePocketReceipts(); err != nil {
				return problem(500, "task_save_failed")
			}
		}
	}
	result := s.submitMessage(c, "", messageInput{SessionID: receipt.SessionID, Text: task.Text})
	if result.status != 202 {
		return result
	}
	if submitted, ok := result.body.(agent.SubmitResult); ok {
		receipt.RunID = submitted.RunID
	}
	receipt.Completed = true
	if receiptPath != "" {
		if err := pocketWrite(receiptPath, receipt); err != nil {
			return problem(500, "task_save_failed")
		}
	}
	return jsonReply(202, map[string]string{"session_id": receipt.SessionID, "run_id": receipt.RunID})
}

// The dispatcher serializes requests. Enumerate the durable receipts once, then
// append and remove individual records as new crossings arrive.
func (s *Server) loadPocketReceipts() error {
	if s.pocketReceiptsLoaded {
		return nil
	}
	folder := s.pocketFolder("places")
	entries, err := pocketRecords(folder)
	if err != nil {
		return err
	}
	type aged struct {
		name string
		when time.Time
	}
	records := make([]aged, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		records = append(records, aged{entry.Name(), info.ModTime()})
	}
	sort.Slice(records, func(i, j int) bool { return records[i].when.Before(records[j].when) })
	for _, record := range records {
		s.pocketReceiptOrder = append(s.pocketReceiptOrder, record.name)
	}
	s.pocketReceiptsLoaded = true
	return s.prunePocketReceipts()
}

func (s *Server) prunePocketReceipts() error {
	for len(s.pocketReceiptOrder) > 1000 {
		if err := os.Remove(filepath.Join(s.pocketFolder("places"), s.pocketReceiptOrder[0])); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		s.pocketReceiptOrder[0] = ""
		s.pocketReceiptOrder = s.pocketReceiptOrder[1:]
	}
	return nil
}
