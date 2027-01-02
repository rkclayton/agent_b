package web

import (
	"container/list"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"harness/internal/events"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	agentSpoolEntries = 1000
	agentSpoolBytes   = 32 << 20
	agentInterrupted  = "The job did not finish. The app closed."
)

var errAgentFull = errors.New("the agent message store is full; the job was not sent")

// delivery serializes the write-ahead record with the scheduler submission.
// Each transition replaces one file. Keep room for a closing line even when
// all slots belong to unfinished jobs.
type agentJobRecord struct {
	Cross                      *machineRecord `json:",omitempty"`
	Sequence                   uint64
	To, Target, State, Outcome string
	Mail                       events.AgentMail
	Text                       string
	Files                      []events.Attachment
	Allowed                    bool
	size                       int
}
type agentSpool struct {
	dir      string
	jobs     map[string]agentJobRecord
	ended    list.List
	sequence uint64
	bytes    int
}

func (j agentJobRecord) letter() agentLetter { return agentLetter{mail: j.Mail, text: j.Text} }
func (j agentJobRecord) charge() int {
	if j.State == "ended" {
		return j.size
	}
	return max(j.size+128, 2048)
}

func (p *agentSpool) index(j agentJobRecord) {
	id := j.Mail.JobID
	if old, ok := p.jobs[id]; ok {
		p.bytes -= old.charge()
	}
	p.bytes += j.charge()
	p.sequence = max(j.Sequence, p.sequence)
	p.jobs[id] = j
	if j.State == "ended" {
		p.ended.PushBack(id)
	}
}

func (p *agentSpool) save(j agentJobRecord) error {
	id := j.Mail.JobID
	if b, err := hex.DecodeString(id); err != nil || len(b) != 16 {
		return errors.New("invalid agent job id")
	}
	old, exists := p.jobs[id]
	if exists && old.State == "ended" {
		return nil
	}
	if j.Sequence == 0 {
		j.Sequence = p.sequence + 1
	}
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	j.size = len(data)
	extra := j.charge()
	if exists {
		extra -= old.charge()
	}
	if j.charge() > agentSpoolBytes {
		return errAgentFull
	}
	for (!exists && len(p.jobs) >= agentSpoolEntries) || p.bytes+extra > agentSpoolBytes {
		first := p.ended.Front()
		if first == nil {
			return errAgentFull
		}
		key := first.Value.(string)
		if err := os.Remove(filepath.Join(p.dir, key+".json")); err != nil && !os.IsNotExist(err) {
			return err
		}
		p.bytes -= p.jobs[key].charge()
		delete(p.jobs, key)
		p.ended.Remove(first)
	}
	if err := os.MkdirAll(p.dir, 0700); err != nil {
		return err
	}
	tmp := filepath.Join(p.dir, "pending.tmp")
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(p.dir, id+".json"))
	}
	if err != nil {
		return err
	}
	p.index(j)
	return nil
}

func (p *agentSpool) ordered() []agentJobRecord {
	jobs := make([]agentJobRecord, 0, len(p.jobs))
	for _, j := range p.jobs {
		if j.State != "ended" {
			jobs = append(jobs, j)
		}
	}
	slices.SortFunc(jobs, compareAgentJobs)
	return jobs
}
func compareAgentJobs(a, b agentJobRecord) int {
	if a.Sequence < b.Sequence {
		return -1
	}
	if a.Sequence > b.Sequence {
		return 1
	}
	return strings.Compare(a.Mail.JobID, b.Mail.JobID)
}

func (n *agentNetwork) loadSpool(root string) {
	n.spool = agentSpool{dir: filepath.Join(root, "spool"), jobs: make(map[string]agentJobRecord)}
	n.threadOrder, n.allowOrder = nil, nil
	p := &n.spool
	files, err := os.ReadDir(p.dir)
	if err != nil && !os.IsNotExist(err) {
		log.Printf("agent network: step=list class=%T", err)
		return
	}
	var jobs []agentJobRecord
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		info, err := file.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > agentSpoolBytes {
			log.Print("agent network: step=load class=invalid_file")
			continue
		}
		data, err := os.ReadFile(filepath.Join(p.dir, file.Name()))
		if err != nil {
			log.Printf("agent network: step=read class=%T", err)
			continue
		}
		var j agentJobRecord
		if json.Unmarshal(data, &j) != nil || file.Name() != j.Mail.JobID+".json" {
			log.Print("agent network: step=decode class=invalid_record")
			continue
		}
		j.size = len(data)
		jobs = append(jobs, j)
	}
	slices.SortFunc(jobs, compareAgentJobs)
	for _, j := range jobs {
		p.index(j)
		if j.Cross != nil || j.State == "ended" {
			continue
		}
		if j.State == "sent" || j.State == "reply" {
			n.waiting[j.To] = append(n.waiting[j.To], j.letter())
		}
		if !j.Mail.Reply {
			if j.Allowed {
				rememberAgent(n.allowed, &n.allowOrder, j.To, true)
			}
			if j.Target != "" {
				rememberAgent(n.threads, &n.threadOrder, j.Mail.FromChat+"\x00"+j.Target, j.To)
			}
		}
	}
}

func rememberAgent[T any](table map[string]T, order *[]string, key string, value T) {
	if _, ok := table[key]; !ok {
		if len(table) >= agentNetworkChats {
			if len(*order) > 0 {
				delete(table, (*order)[0])
				*order = (*order)[1:]
			} else {
				for k := range table {
					delete(table, k)
					break
				}
			}
		}
		*order = append(*order, key)
	}
	table[key] = value
}
func forgetAgent[T any](table map[string]T, order *[]string, key string) {
	delete(table, key)
	if i := slices.Index(*order, key); i >= 0 {
		*order = slices.Delete(*order, i, i+1)
	}
}
func (n *agentNetwork) jobState(id, state string, allowed bool) {
	n.delivery.Lock()
	defer n.delivery.Unlock()
	j, ok := n.spool.jobs[id]
	if !ok || j.Mail.Reply || j.State == "ended" {
		return
	}
	j.State, j.Allowed = state, allowed
	if err := n.spool.save(j); err != nil {
		log.Printf("agent network: step=state class=%T", err)
	}
	if allowed {
		n.mu.Lock()
		letters := slices.Clone(n.waiting[j.To])
		n.mu.Unlock()
		for _, letter := range letters {
			other := n.spool.jobs[letter.mail.JobID]
			if other.Mail.Reply || other.Allowed {
				continue
			}
			other.Allowed = true
			if err := n.spool.save(other); err != nil {
				log.Printf("agent network: step=grant class=%T", err)
			}
		}
	}
}

func (n *agentNetwork) completeJob(id, outcome string) {
	n.delivery.Lock()
	defer n.delivery.Unlock()
	n.spool.finish(id, outcome)
}
func (p *agentSpool) finish(id, outcome string) {
	if _, ok := p.jobs[id]; !ok {
		return
	}
	if err := p.save(agentJobRecord{Mail: events.AgentMail{JobID: id}, State: "ended", Outcome: outcome}); err != nil {
		log.Printf("agent network: step=close class=%T", err)
	}
}
func agentJobID() string { var id [16]byte; rand.Read(id[:]); return fmt.Sprintf("%x", id) }
