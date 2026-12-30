package capturing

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

	"harness/internal/capture"
	"harness/internal/delivery"
	"harness/internal/events"
	"harness/internal/skills"
	"harness/internal/tools"
)

// JobEvent is the transient event a job's change of status is published as; its data is a Notice.
const JobEvent = "capture.job"

// JobsLimit is how many capture jobs are followed at once.
const JobsLimit = 32

// A Windows reader holds the old file open without share-delete. Serialize
// these short reads with replacement so a watcher cannot block a job's write.
var jobMetadataMu sync.Mutex

// Jobs are the capture jobs being followed, by folder.
type Jobs struct {
	mu     sync.Mutex
	active map[string]struct{}
	stop   chan struct{}
	wg     sync.WaitGroup
	closed bool
}

func (j *Jobs) Claim(key string) (<-chan struct{}, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || len(j.active) >= JobsLimit {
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

func (j *Jobs) Contains(key string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, exists := j.active[key]
	return exists
}

func (j *Jobs) Release(key string) {
	j.mu.Lock()
	delete(j.active, key)
	j.mu.Unlock()
	j.wg.Done()
}

func (j *Jobs) Close() {
	j.mu.Lock()
	if !j.closed && j.stop != nil {
		close(j.stop)
	}
	j.closed = true
	j.mu.Unlock()
	j.wg.Wait()
}

type JobFile struct {
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id"`
	Item      int    `json:"item"`
	Name      string `json:"name"`
}

type JobView struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// item 38i: the job's chat, from the moment it has one, so a phone can open its approval
	SessionID string   `json:"session_id,omitempty"`
	Result    string   `json:"result,omitempty"`
	File      *JobFile `json:"file,omitempty"`
}

type Job struct {
	View      JobView `json:"view"`
	Pairing   string  `json:"pairing"`
	Flow      string  `json:"flow"`
	Chat      string  `json:"chat,omitempty"`
	Run       string  `json:"run,omitempty"`
	Source    string  `json:"source,omitempty"`
	Automatic bool    `json:"automatic,omitempty"`
}

// Notice is a job's status for the phone it was paired with.
type Notice struct {
	Pairing string
	View    JobView
}

func (job Job) Terminal() bool {
	return job.View.Status == "done" || job.View.Status == "failed"
}

func ReadJob(folder string) (Job, error) {
	jobMetadataMu.Lock()
	defer jobMetadataMu.Unlock()
	var job Job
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
		return Job{}, errors.New("invalid capture job")
	}
	return job, nil
}

// WriteMetadata replaces path with data in one step.
func WriteMetadata(path string, data []byte) error {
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

func WriteJob(folder string, job Job) error {
	jobMetadataMu.Lock()
	defer jobMetadataMu.Unlock()
	encoded, err := json.Marshal(job)
	if err != nil {
		return err
	}
	return WriteMetadata(filepath.Join(folder, "job.json"), encoded)
}

func matches(flow skills.CaptureFlow, record capture.Record) bool {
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

// JobStatus is the status of the capture id a paired device asks after.
func (c *Captures) JobStatus(device, id string) (int, any) {
	folder := filepath.Join(c.Root(), id)
	job, err := ReadJob(folder)
	if os.IsNotExist(err) {
		raw, err := os.ReadFile(filepath.Join(folder, "destination.json"))
		var route capture.Destination
		if err == nil && json.Unmarshal(raw, &route) == nil && route.Pairing == device && route.Chat == "" {
			return 200, JobView{ID: id, Status: "received"}
		}
		return problem(404, "capture unavailable")
	}
	if err != nil {
		return problem(500, "capture status unavailable")
	}
	if job.Pairing != device {
		return problem(404, "capture unavailable")
	}
	if !job.Automatic && !job.Terminal() && !c.Jobs.Contains(folder) {
		c.Recover(folder, &job)
	}
	return 200, job.View
}

// StartJob runs record's capture flow in a chat of its own; device is "" for a watched folder.
func (c *Captures) StartJob(device string, record capture.Record, route capture.Destination) (int, any) {
	if route.Pairing != device {
		return problem(404, "capture unavailable")
	}
	d := c.deps()
	folder := filepath.Join(c.Root(), record.ID)
	prior, err := ReadJob(folder)
	if err == nil {
		if !prior.Terminal() && !c.Jobs.Contains(folder) {
			c.Recover(folder, &prior)
		}
		return 200, map[string]any{"outcome": "duplicate", "job": prior.View}
	}
	if !os.IsNotExist(err) {
		return problem(500, "capture status unavailable")
	}
	offer := c.Offer(route.Flow)
	if device == "" && (offer == nil || offer.CapturePaused) {
		return problem(409, "folder watch paused or unavailable")
	}
	if d.Scheduler == nil || d.Registry == nil {
		return problem(503, "chat runtime unavailable")
	}
	stop, ok := c.Jobs.Claim(folder)
	if !ok {
		return problem(429, "capture jobs busy")
	}
	observing := false
	defer func() {
		if !observing {
			c.Jobs.Release(folder)
		}
	}()
	job := Job{View: JobView{ID: record.ID, Status: "received"}, Pairing: device, Flow: route.Flow}
	if device == "" {
		job.Source = "folder"
	}
	if err := WriteJob(folder, job); err != nil {
		return problem(500, "capture status unavailable")
	}
	c.Emit(job)
	c.EmitReview(filepath.Dir(folder), record.ID, 0)
	if offer == nil || !matches(*offer.Capture, record) {
		c.set(folder, &job, "failed", "Capture flow unavailable.", nil)
		return 200, map[string]any{"outcome": "stored", "job": job.View}
	}
	chat, err := d.Registry.Create("Capture: "+route.Flow, d.DefaultAgent(), "")
	if err != nil {
		c.set(folder, &job, "failed", "Capture chat could not start.", nil)
		return 200, map[string]any{"outcome": "stored", "job": job.View}
	}
	job.Chat, job.View.SessionID = chat.ID, chat.ID
	if err := WriteJob(folder, job); err != nil {
		return problem(500, "capture status unavailable")
	}
	stream, dropped, unsubscribe := d.Bus.ListenMatchingUntilDrop("capture job", func(event events.Event) bool {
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
	submission, accepted := d.Send(device, record, chat.ID, instruction)
	if !accepted || submission.RunID == "" && !submission.Queued {
		unsubscribe()
		c.set(folder, &job, "failed", "Capture chat could not start.", nil)
		return 200, map[string]any{"outcome": "stored", "job": job.View}
	}
	observing = true
	job.Run = submission.RunID
	go func() {
		defer unsubscribe()
		defer c.Jobs.Release(folder)
		c.follow(stop, stream, dropped, folder, job, submission.RunID)
	}()
	return 200, map[string]any{"outcome": "stored", "job": job.View}
}

func (c *Captures) follow(stop <-chan struct{}, incoming <-chan events.Event, dropped <-chan struct{}, folder string, job Job, run string) {
	var lastLine string
	var file *JobFile
	for {
		select {
		case <-stop:
			c.interrupted(folder, &job)
			return
		case <-dropped:
			c.deps().Scheduler.StopReason(job.Chat, "aborted_mid_run")
			c.interrupted(folder, &job)
			return
		case event, ok := <-incoming:
			if !ok {
				c.interrupted(folder, &job)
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
				c.set(folder, &job, "running", "", nil)
			case events.ApprovalRequired:
				c.set(folder, &job, "waiting_for_user", "", nil)
			case events.ApprovalDecided:
				if data["decision"] == "deny" || data["decision"] == "stop" {
					c.deps().Scheduler.StopReason(job.Chat, "aborted_mid_tool")
					c.set(folder, &job, "failed", "Approval declined.", nil)
					return
				}
				if data["decision"] != "dismissed" && data["decision"] != "superseded" {
					c.set(folder, &job, "running", "", nil)
				}
			case events.ModelResponse:
				content, _ := data["content"].(string)
				lastLine = ResultLine(content)
			case events.FilesDelivered:
				if sent, ok := event.Data.(delivery.Result); ok && sent.Explicit {
					for index, item := range sent.Items {
						if item.ExchangePath != "" && (item.Status == "copied" || item.Status == "identical") {
							file = &JobFile{SessionID: job.Chat, RunID: run, Item: index, Name: filepath.Base(item.ExchangePath)}
							break
						}
					}
				}
			case events.RunStopped:
				if data["reason"] == "done" {
					if lastLine == "" {
						lastLine = "Capture finished."
					}
					c.set(folder, &job, "done", lastLine, file)
				} else {
					c.set(folder, &job, "failed", "Capture run failed.", nil)
				}
				return
			}
		}
	}
}

// ResultLine is the first line of a reply with text, cut to 120 characters.
func ResultLine(text string) string {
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

func (c *Captures) interrupted(folder string, job *Job) {
	c.set(folder, job, "failed", "Capture run was interrupted.", nil)
}

// Recover settles a job nobody follows: done if its run finished, otherwise interrupted.
func (c *Captures) Recover(folder string, job *Job) {
	if _, ok := c.Jobs.Claim(folder); !ok {
		return
	}
	defer c.Jobs.Release(folder)
	current, err := ReadJob(folder)
	if err != nil {
		return
	}
	*job = current
	if job.Terminal() {
		return
	}
	if d := c.deps(); job.Run != "" && d.RunDone != nil {
		if result, done := d.RunDone(job.Chat, job.Run); done {
			c.set(folder, job, "done", result, nil)
			return
		}
	}
	c.interrupted(folder, job)
}

func (c *Captures) set(folder string, job *Job, status, result string, file *JobFile) {
	if job.View.Status == status {
		return
	}
	next := *job
	next.View.Status, next.View.Result, next.View.File = status, result, file
	if err := WriteJob(folder, next); err != nil {
		log.Printf("capture job: step=write_status class=filesystem status=%s", status)
		return
	}
	*job = next
	c.Emit(next)
	c.EmitReview(filepath.Dir(folder), next.View.ID, 0)
}

// Emit publishes job's status to the phone it is paired with.
func (c *Captures) Emit(job Job) {
	c.deps().Bus.PublishTransient(events.New(JobEvent, "", "", Notice{Pairing: job.Pairing, View: job.View}))
}
