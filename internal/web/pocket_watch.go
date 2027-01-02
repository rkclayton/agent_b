package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/broker"
	"harness/internal/events"
	"harness/internal/hostplatform"
)

type watchTransport interface {
	Current() bool
	Budget() int
	Send(context.Context, [][]byte) error
}
type phoneWatch struct {
	mu      sync.Mutex
	active  *watchRun
	visible atomic.Bool
	open    func(int) (hostplatform.ScreenWatch, error)
}
type watchRun struct {
	touch      chan touchRequest
	input      touchState
	device, id string
	link       watchTransport
	live       *phoneStreamState
	keep       atomic.Int64
	stop       context.CancelFunc
	done       chan struct{}
}

func (s *Server) screenWatch(device string, req appRequestUnit, live *phoneStreamState) reply {
	if device == "" || device != s.phone.Access.Peer() {
		return problem(403, "phone_access_required")
	}
	var in struct {
		Action  string `json:"action"`
		Display int    `json:"display,omitempty"`
		Stream  string `json:"stream,omitempty"`
	}
	if !decodePhoneFields(req.Body, &in) || live == nil || len(req.ID) > 128 {
		return problem(400, "invalid_body")
	}
	w := &s.watch
	w.mu.Lock()
	current := w.active
	if in.Action == "stop" || in.Action == "keep" {
		w.mu.Unlock()
		if current == nil || current.device != device || current.id != in.Stream || current.live != live {
			return problem(409, broker.DirectRouteRequired)
		}
		if in.Action == "stop" {
			current.stop()
			<-current.done
		} else {
			if !current.link.Current() {
				return problem(409, broker.DirectRouteRequired)
			}
			current.keep.Store(time.Now().UnixMilli())
		}
		return jsonReply(200, struct{}{})
	}
	if in.Action != "start" || in.Display < 1 || in.Stream != "" {
		w.mu.Unlock()
		return problem(400, "invalid_body")
	}
	if live.watchLink == nil {
		w.mu.Unlock()
		return problem(409, broker.DirectRouteRequired)
	}
	link := live.watchLink()
	if !link.Current() {
		w.mu.Unlock()
		return problem(409, broker.DirectRouteRequired)
	}
	if current != nil {
		w.mu.Unlock()
		return problem(409, "another_phone_is_watching")
	}
	ctx, stop := context.WithCancel(context.Background())
	run := &watchRun{touch: make(chan touchRequest), device: device, id: req.ID, link: link, live: live, stop: stop, done: make(chan struct{})}
	run.keep.Store(time.Now().UnixMilli())
	w.active = run
	w.mu.Unlock()
	ready := make(chan string, 1)
	go s.runWatch(ctx, run, in.Display, ready)
	if reason := <-ready; reason != "" {
		<-run.done
		return problem(409, reason)
	}
	return jsonReply(200, map[string]any{"stream": run.id, "codec": "video/avc", "format": "annex-b", "fps": 30})
}
func (s *Server) watchVisible(active bool) {
	if s.watch.visible.Swap(active) != active && s.bus != nil {
		s.bus.PublishTransient(events.New("watch.changed", "", "", map[string]any{"active": active}))
	}
}
func watchFailure(err error) string {
	switch err.Error() {
	case "screen_locked", "no_encoder", "recording_refused":
		return err.Error()
	}
	return "no_screen"
}
func (s *Server) runWatch(ctx context.Context, r *watchRun, display int, ready chan string) {
	w := &s.watch
	defer func() {
		r.stop()
		s.watchVisible(false)
		r.input.report()
		w.mu.Lock()
		w.active = nil
		close(r.done)
		w.mu.Unlock()
	}()
	open := w.open
	if open == nil {
		open = hostplatform.OpenWatch
	}
	source, err := open(display)
	if err != nil {
		reason := watchFailure(err)
		log.Printf("watch: step=open reason=%s class=%T", reason, err)
		ready <- reason
		return
	}
	defer source.Close()
	if !r.link.Current() {
		ready <- broker.DirectRouteRequired
		return
	}
	r.keep.Store(time.Now().UnixMilli())
	s.watchVisible(true)
	ready <- ""
	reason := s.watchFrames(ctx, r, source)
	s.watchVisible(false)
	if r.link.Current() && ctx.Err() == nil {
		end, _ := json.Marshal(map[string]any{"v": 1, "kind": "screen.watch.end", "stream": r.id, "reason": reason})
		timeout, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if err = r.link.Send(timeout, [][]byte{end}); err != nil {
			log.Printf("watch: step=end class=%T", err)
		}
	}
}

type watchFrame struct {
	V       int    `json:"v"`
	Kind    string `json:"kind"`
	Stream  string `json:"stream"`
	Seq     int    `json:"seq"`
	PTS     int64  `json:"pts_us"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Content string `json:"content"`
}

func (s *Server) watchFrames(ctx context.Context, r *watchRun, source hostplatform.ScreenWatch) (reason string) {
	width, height := source.Dimensions()
	start := time.Now()
	seq, volume := 0, 0
	defer func() {
		log.Printf("watch: step=finish reason=%s frames=%d bytes=%d ms=%d", reason, seq, volume, time.Since(start).Milliseconds())
	}()
	// Only one access unit can be in flight. Slow acknowledgements consume
	// capture slots instead of building up a backlog of stale frames.
	period := time.Second / 30
	tick := time.NewTicker(period)
	defer tick.Stop()
	slow, fast := 0, 0
	reduced := false
	for {
		select {
		case <-ctx.Done():
			return "stopped"
		case gesture := <-r.touch:
			gesture.answer <- s.applyTouch(r, source, gesture)
			continue
		case <-tick.C:
		}
		if !r.link.Current() {
			return broker.DirectRouteRequired
		}
		if time.Now().UnixMilli()-r.keep.Load() > 10000 {
			return "stopped"
		}
		if s.phone.Access.Peer() != r.device {
			return "phone_access_required"
		}
		if !s.pocketPlanAllows(r.live) {
			return "needs_pro"
		}
		if !r.live.units.TryLock() {
			continue
		}
		r.live.units.Unlock()
		began := time.Now()
		pts := began.Sub(start).Microseconds()
		frame, err := source.Next(pts, reduced)
		if err != nil {
			return watchFailure(err)
		}
		if len(frame) == 0 {
			continue
		}
		if ctx.Err() != nil || !r.link.Current() {
			return broker.DirectRouteRequired
		}
		if s.phone.Access.Peer() != r.device {
			return "phone_access_required"
		}
		seq++
		data, err := json.Marshal(watchFrame{1, "screen.watch", r.id, seq, pts, width, height, base64.RawURLEncoding.EncodeToString(frame)})
		if err != nil {
			return "no_encoder"
		}
		parts, err := appSplitBudget(data, min(appWireMax, r.link.Budget()), false)
		if err != nil {
			return broker.DirectRouteRequired
		}
		for !r.live.units.TryLock() {
			select {
			case <-ctx.Done():
				return "stopped"
			case <-tick.C:
			}
			if !r.link.Current() {
				return broker.DirectRouteRequired
			}
			if time.Now().UnixMilli()-r.keep.Load() > 10000 {
				return "stopped"
			}
		}
		if s.phone.Access.Peer() != r.device {
			r.live.units.Unlock()
			return "phone_access_required"
		}
		if !s.pocketPlanAllows(r.live) {
			r.live.units.Unlock()
			return "needs_pro"
		}
		sendCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err = r.link.Send(sendCtx, parts)
		cancel()
		r.live.units.Unlock()
		if err != nil {
			log.Printf("watch: step=send class=%T", err)
			return broker.DirectRouteRequired
		}
		volume += len(frame)
		spent := time.Since(began)
		if spent > period {
			slow++
			fast = 0
		} else {
			slow = 0
			fast++
		}
		if slow == 5 && !reduced {
			reduced = true
			tick.Reset(2 * period)
		}
		if fast == 60 && reduced {
			reduced = false
			tick.Reset(period)
		}
	}
}
