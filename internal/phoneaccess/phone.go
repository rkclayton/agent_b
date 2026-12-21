// Package phoneaccess holds what the PC keeps for its paired phone: the settings and
// folders it may reach, its file transfers, its photo requests and its stream counts.
package phoneaccess

import (
	"maps"
	"slices"
	"sync"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
)

// Phone is what the PC holds for its paired phone: what the phone may reach, its
// transfers each way, the photos it was asked for and what its stream carried.
type Phone struct {
	Access   Access
	Uploads  UploadSpool
	Download Transfer
	Photos   Photos
	Stream   Stream
}

// Close releases every open file and timer.
func (p *Phone) Close() {
	p.Uploads.Close()
	p.Download.Close()
	p.Access.SetPeer("")
}

// Deps is what phone access uses from the rest of the program.
type Deps struct {
	// Profile is the current profile's root; Protected are the folders a phone never reaches.
	Profile   string
	Protected []string
	Config    func() config.Config
	// Save saves an encoded settings patch as the settings page does.
	Save         func(patch []byte) (int, any)
	ChangeRoutes func(peer, action, id, name, path string, formats []string) string
	RoutesFor    func(peer string) any
}

// Use names where phone access finds the rest of the program, read at each call.
func (a *Access) Use(host func() Deps) { a.host = host }

func (a *Access) deps() Deps {
	if a.host == nil {
		return Deps{}
	}
	return a.host()
}

func answer(status int, body any) (int, any) { return status, body }

func problem(status int, detail string) (int, any) {
	return status, map[string]string{"error": detail}
}

// Stream counts what was and was not sent to a paired device, for diagnostics.
type Stream struct {
	mu      sync.Mutex
	dropped map[string]int64
	runs    []StreamCount
}

const PhotoQueueLimit = 64
const PhotoQueueLife = 24 * time.Hour

type QueuedPhoto struct {
	Request agent.PhotoRequest
	Profile string
	Until   time.Time
}

type PhotoReceipt struct {
	QueuedPhoto
	CaptureID, Digest string
}

// Both maps are bounded and used under agentChangeMu.
type Photos struct {
	Queued   map[string]QueuedPhoto
	Receipts map[string]PhotoReceipt
}

func ValidPhotoID(id string) bool {
	if len(id) != 26 {
		return false
	}
	for _, value := range id {
		if (value < 'A' || value > 'Z') && (value < '2' || value > '7') {
			return false
		}
	}
	return true
}

func (p *Photos) Remember(id string, receipt PhotoReceipt) {
	if p.Receipts == nil {
		p.Receipts = make(map[string]PhotoReceipt)
	}
	if len(p.Receipts) >= PhotoQueueLimit {
		var oldest string
		for key, saved := range p.Receipts {
			if oldest == "" || saved.Until.Before(p.Receipts[oldest].Until) {
				oldest = key
			}
		}
		delete(p.Receipts, oldest)
	}
	p.Receipts[id] = receipt
}

// NoteDropped counts a session-less event a device was not sent, by type (item 2wt).
func (s *Stream) NoteDropped(eventType string) {
	s.mu.Lock()
	if s.dropped == nil {
		s.dropped = map[string]int64{}
	}
	s.dropped[eventType]++
	s.mu.Unlock()
}

func (s *Stream) Dropped() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.dropped)
}

// streamRuns keeps the last runs' device stream counts for diagnostics.
const streamRuns = 16

type StreamCount struct {
	Session string `json:"session_id"`
	Run     string `json:"run_id"`
	Patches int64  `json:"patches"`
	Frames  int64  `json:"frames"`
	Bytes   int64  `json:"bytes"`
}

// Note counts one run's patches and, when bytes were sent, one frame.
func (s *Stream) Note(session, run string, patches int64, bytes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := slices.IndexFunc(s.runs, func(count StreamCount) bool { return count.Session == session && count.Run == run })
	if at < 0 {
		if len(s.runs) == streamRuns {
			s.runs = slices.Delete(s.runs, 0, 1)
		}
		s.runs = append(s.runs, StreamCount{Session: session, Run: run})
		at = len(s.runs) - 1
	}
	s.runs[at].Patches += patches
	if bytes > 0 {
		s.runs[at].Frames++
		s.runs[at].Bytes += int64(bytes)
	}
}

func (s *Stream) Counts() []StreamCount {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.runs)
}
