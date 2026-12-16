package web

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"

	"harness/internal/agent"
	"harness/internal/capture"
	"harness/internal/delivery"
	"harness/internal/events"
	"harness/internal/skills"
	"harness/internal/tools"
)

const captureJobEvent = "capture.job"
const captureJobsLimit = 32

// A Windows reader holds the old file open without share-delete. Serialize
// these short reads with replacement so a watcher cannot block a job's write.
var captureJobMetadataMu sync.Mutex

type captureJobs struct {
	mu     sync.Mutex
	active map[string]struct{}
	stop   chan struct{}
	wg     sync.WaitGroup
	closed bool
}

func (j *captureJobs) claim(key string) (<-chan struct{}, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || len(j.active) >= captureJobsLimit {
		return nil, false
	}
	if _, exists := j.active[key]; exists {
		return nil, false
	}
	if j.stop == nil {
		j.stop = make(chan struct{})
		j.active = make(map[string]struct{})
	}
	j.active[key] = struct{}{}
	j.wg.Add(1)
	return j.stop, true
}

func (j *captureJobs) contains(key string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, exists := j.active[key]
	return exists
}

func (j *captureJobs) release(key string) {
	j.mu.Lock()
	delete(j.active, key)
	j.mu.Unlock()
	j.wg.Done()
}

func (j *captureJobs) close() {
	j.mu.Lock()
	if !j.closed && j.stop != nil {
		close(j.stop)
	}
	j.closed = true
	j.mu.Unlock()
	j.wg.Wait()
}

type captureJobFile struct {
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id"`
	Item      int    `json:"item"`
	Name      string `json:"name"`
}

type captureJobView struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// item 38i: the job's chat, from the moment it has one, so a phone can open its approval
	SessionID string          `json:"session_id,omitempty"`
	Result    string          `json:"result,omitempty"`
	File      *captureJobFile `json:"file,omitempty"`
}

type captureJob struct {
	View    captureJobView `json:"view"`
	Pairing string         `json:"pairing"`
	Flow    string         `json:"flow"`
	Chat    string         `json:"chat,omitempty"`
	Run     string         `json:"run,omitempty"`
	Source  string         `json:"source,omitempty"`
}

type captureJobNotice struct {
	pairing string
	view    captureJobView
}

func (job captureJob) terminal() bool {
	return job.View.Status == "done" || job.View.Status == "failed"
}

func readCaptureJob(folder string) (captureJob, error) {
	captureJobMetadataMu.Lock()
	defer captureJobMetadataMu.Unlock()
	var job captureJob
	file, err := os.Open(filepath.Join(folder, "job.json"))
	if err != nil {
		return job, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return job, err
	}
	if len(raw) > 4096 || json.Unmarshal(raw, &job) != nil || job.View.ID != filepath.Base(folder) {
		return captureJob{}, errors.New("invalid capture job")
	}
	return job, nil
}

func writeCaptureMetadata(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".capture-meta-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if err = errors.Join(err, temp.Sync(), temp.Close()); err != nil {
		return err
	}
	return tools.AtomicReplace(temp.Name(), path)
}

func writeCaptureJob(folder string, job captureJob) error {
	captureJobMetadataMu.Lock()
	defer captureJobMetadataMu.Unlock()
	encoded, err := json.Marshal(job)
	if err != nil {
		return err
	}
	return writeCaptureMetadata(filepath.Join(folder, "job.json"), encoded)
}

func (s *Server) captureOffers() []skills.Skill {
	cfg := s.ConfigSnapshot()
	if cfg.AgentSkillsDisabled(cfg.DefaultAgentID()) {
		return nil
	}
	catalog, _ := s.skillCatalog(cfg.DefaultAgentID())
	counts := map[string]int{}
	for _, skill := range catalog {
		if skill.Enabled && skill.Capture != nil && skill.Name == filepath.Base(filepath.Dir(skill.Path)) {
			counts[strings.ToLower(skill.Capture.Name)]++
		}
	}
	offers := make([]skills.Skill, 0, min(64, len(counts)))
	for _, skill := range catalog {
		if skill.Enabled && skill.Capture != nil && skill.Name == filepath.Base(filepath.Dir(skill.Path)) && counts[strings.ToLower(skill.Capture.Name)] == 1 {
			offers = append(offers, skill)
			if len(offers) == 64 {
				break
			}
		}
	}
	return offers
}

func (s *Server) captureOffer(name string) *skills.Skill {
	for _, offer := range s.captureOffers() {
		if offer.Capture.Name == name {
			return &offer
		}
	}
	return nil
}

func captureMatches(flow skills.CaptureFlow, record capture.Record) bool {
	if len(flow.Kinds) == 0 {
		return true
	}
	if len(record.Images) == 0 {
		return slices.Contains(flow.Kinds, "text")
	}
	for _, image := range record.Images {
		if image.MediaType == "application/pdf" && slices.Contains(flow.Kinds, "pdf") ||
			strings.HasPrefix(image.MediaType, "image/") && slices.Contains(flow.Kinds, "image") {
			return true
		}
	}
	return false
}

func (s *Server) captureJobRequest(device string, req appRequestUnit) []byte {
	s.agentChangeMu.Lock()
	defer s.agentChangeMu.Unlock()
	if req.Route == "capture.flows" {
		if !decodePhoneFields(req.Body, &struct{}{}) {
			return s.appProblem(req.ID, 400, "invalid capture flow request")
		}
		options := []skills.CaptureFlow{}
		for _, skill := range s.captureOffers() {
			options = append(options, *skill.Capture)
		}
		return s.appResponse(req.ID, 200, map[string]any{"flows": options})
	}
	var asked struct {
		ID string `json:"id"`
	}
	if !decodePhoneFields(req.Body, &asked) || !capture.ValidID(asked.ID) {
		return s.appProblem(req.ID, 400, "invalid capture id")
	}
	folder := filepath.Join(s.captureRoot(), asked.ID)
	job, err := readCaptureJob(folder)
	if os.IsNotExist(err) {
		raw, err := os.ReadFile(filepath.Join(folder, "destination.json"))
		var route capture.Destination
		if err == nil && json.Unmarshal(raw, &route) == nil && route.Pairing == device && route.Chat == "" {
			return s.appResponse(req.ID, 200, captureJobView{ID: asked.ID, Status: "received"})
		}
		return s.appProblem(req.ID, 404, "capture unavailable")
	}
	if err != nil {
		return s.appProblem(req.ID, 500, "capture status unavailable")
	}
	if job.Pairing != device {
		return s.appProblem(req.ID, 404, "capture unavailable")
	}
	if !job.terminal() && !s.captureJobs.contains(folder) {
		s.recoverCaptureJob(folder, &job)
	}
	return s.appResponse(req.ID, 200, job.View)
}

func (s *Server) startCaptureJob(device string, req appRequestUnit, root string, record capture.Record, route capture.Destination) []byte {
	if route.Pairing != device {
		return s.appProblem(req.ID, 404, "capture unavailable")
	}
	folder := filepath.Join(root, record.ID)
	prior, err := readCaptureJob(folder)
	if err == nil {
		if !prior.terminal() && !s.captureJobs.contains(folder) {
			s.recoverCaptureJob(folder, &prior)
		}
		return s.appResponse(req.ID, 200, map[string]any{"outcome": "duplicate", "job": prior.View})
	}
	if !os.IsNotExist(err) {
		return s.appProblem(req.ID, 500, "capture status unavailable")
	}
	offer := s.captureOffer(route.Flow)
	if device == "" && (offer == nil || offer.CapturePaused) {
		return s.appProblem(req.ID, 409, "folder watch paused or unavailable")
	}
	if s.scheduler == nil || s.registry == nil {
		return s.appProblem(req.ID, 503, "chat runtime unavailable")
	}
	stop, ok := s.captureJobs.claim(folder)
	if !ok {
		return s.appProblem(req.ID, 429, "capture jobs busy")
	}
	observing := false
	defer func() {
		if !observing {
			s.captureJobs.release(folder)
		}
	}()
	job := captureJob{View: captureJobView{ID: record.ID, Status: "received"}, Pairing: device, Flow: route.Flow}
	if device == "" {
		job.Source = "folder"
	}
	if err := writeCaptureJob(folder, job); err != nil {
		return s.appProblem(req.ID, 500, "capture status unavailable")
	}
	s.emitCaptureJob(job)
	if offer == nil || !captureMatches(*offer.Capture, record) {
		s.setCaptureJob(folder, &job, "failed", "Capture flow unavailable.", nil)
		return s.appResponse(req.ID, 200, map[string]any{"outcome": "stored", "job": job.View})
	}
	chat, err := s.registry.Create("Capture: "+route.Flow, s.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		s.setCaptureJob(folder, &job, "failed", "Capture chat could not start.", nil)
		return s.appResponse(req.ID, 200, map[string]any{"outcome": "stored", "job": job.View})
	}
	job.Chat, job.View.SessionID = chat.ID, chat.ID
	if err := writeCaptureJob(folder, job); err != nil {
		return s.appProblem(req.ID, 500, "capture status unavailable")
	}
	stream, dropped, unsubscribe := s.bus.ListenMatchingUntilDrop("capture job", func(event events.Event) bool {
		if event.SessionID != chat.ID {
			return false
		}
		switch event.Type {
		case events.RunStarted, events.RunStopped, events.ModelResponse, events.FilesDelivered, events.ApprovalRequired, events.ApprovalDecided:
			return true
		}
		return false
	})
	instruction := "Capture flow: " + route.Flow + "\nUse the installed skill " + offer.Name + " to process the attached capture. Finish with one result line."
	answer, accepted := s.sendCapture(device, req, record, chat.ID, instruction)
	var response appResponseUnit
	var submission agent.SubmitResult
	if !accepted || json.Unmarshal(answer, &response) != nil || json.Unmarshal(response.Body, &submission) != nil || submission.RunID == "" && !submission.Queued {
		unsubscribe()
		s.setCaptureJob(folder, &job, "failed", "Capture chat could not start.", nil)
		return s.appResponse(req.ID, 200, map[string]any{"outcome": "stored", "job": job.View})
	}
	observing = true
	job.Run = submission.RunID
	go func() {
		defer unsubscribe()
		defer s.captureJobs.release(folder)
		s.followCaptureJob(stop, stream, dropped, folder, job, submission.RunID)
	}()
	return s.appResponse(req.ID, 200, map[string]any{"outcome": "stored", "job": job.View})
}

func (s *Server) followCaptureJob(stop <-chan struct{}, incoming <-chan events.Event, dropped <-chan struct{}, folder string, job captureJob, run string) {
	var lastLine string
	var file *captureJobFile
	for {
		select {
		case <-stop:
			s.captureInterrupted(folder, &job)
			return
		case <-dropped:
			s.scheduler.StopReason(job.Chat, "aborted_mid_run")
			s.captureInterrupted(folder, &job)
			return
		case event, ok := <-incoming:
			if !ok {
				s.captureInterrupted(folder, &job)
				return
			}
			if run == "" && event.Type == events.RunStarted {
				run = event.RunID
			}
			if run == "" || event.RunID != run {
				continue
			}
			data, _ := event.Data.(map[string]any)
			job.Run = run
			switch event.Type {
			case events.RunStarted:
				s.setCaptureJob(folder, &job, "running", "", nil)
			case events.ApprovalRequired:
				s.setCaptureJob(folder, &job, "waiting_for_user", "", nil)
			case events.ApprovalDecided:
				if data["decision"] == "deny" || data["decision"] == "stop" {
					s.scheduler.StopReason(job.Chat, "aborted_mid_tool")
					s.setCaptureJob(folder, &job, "failed", "Approval declined.", nil)
					return
				}
				if data["decision"] != "dismissed" && data["decision"] != "superseded" {
					s.setCaptureJob(folder, &job, "running", "", nil)
				}
			case events.ModelResponse:
				content, _ := data["content"].(string)
				lastLine = captureResultLine(content)
			case events.FilesDelivered:
				if sent, ok := event.Data.(delivery.Result); ok && sent.Explicit {
					for index, item := range sent.Items {
						if item.ExchangePath != "" && (item.Status == "copied" || item.Status == "identical") {
							file = &captureJobFile{SessionID: job.Chat, RunID: run, Item: index, Name: filepath.Base(item.ExchangePath)}
							break
						}
					}
				}
			case events.RunStopped:
				if data["reason"] == "done" {
					if lastLine == "" {
						lastLine = "Capture finished."
					}
					s.setCaptureJob(folder, &job, "done", lastLine, file)
				} else {
					s.setCaptureJob(folder, &job, "failed", "Capture run failed.", nil)
				}
				return
			}
		}
	}
}

func captureResultLine(text string) string {
	for line := range strings.SplitSeq(text, "\n") {
		runes := []rune(strings.TrimSpace(strings.Map(func(value rune) rune {
			if unicode.IsControl(value) || unicode.In(value, unicode.Cf) {
				return -1
			}
			return value
		}, line)))
		if len(runes) > 0 {
			return strings.TrimSpace(string(runes[:min(120, len(runes))]))
		}
	}
	return ""
}

func (s *Server) captureInterrupted(folder string, job *captureJob) {
	s.setCaptureJob(folder, job, "failed", "Capture run was interrupted.", nil)
}

func (s *Server) recoverCaptureJob(folder string, job *captureJob) {
	if _, ok := s.captureJobs.claim(folder); !ok {
		return
	}
	defer s.captureJobs.release(folder)
	current, err := readCaptureJob(folder)
	if err != nil {
		return
	}
	*job = current
	if job.terminal() {
		return
	}
	if job.Run != "" && s.projector != nil {
		if row, found := s.projector.CurrentChat(job.Chat, false); found && row.Run.LastRunID == job.Run && row.Run.LastStopReason == "done" {
			result := "Capture finished."
			if view, _, ok := s.openProjectedChat(job.Chat); ok {
				for index := len(view.Chat) - 1; index >= 0; index-- {
					entry := view.Chat[index]
					if entry.RunID == job.Run && entry.Type == "agent" && entry.Done {
						if line := captureResultLine(entry.Text); line != "" {
							result = line
							break
						}
					}
				}
			}
			s.setCaptureJob(folder, job, "done", result, nil)
			return
		}
	}
	s.captureInterrupted(folder, job)
}

func (s *Server) setCaptureJob(folder string, job *captureJob, status, result string, file *captureJobFile) {
	if job.View.Status == status {
		return
	}
	next := *job
	next.View.Status, next.View.Result, next.View.File = status, result, file
	if err := writeCaptureJob(folder, next); err != nil {
		log.Printf("capture job: step=write_status class=filesystem status=%s", status)
		return
	}
	*job = next
	s.emitCaptureJob(next)
}

func (s *Server) emitCaptureJob(job captureJob) {
	s.bus.PublishTransient(events.New(captureJobEvent, "", "", captureJobNotice{pairing: job.Pairing, view: job.View}))
}
