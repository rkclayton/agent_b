package web

import (
	"log"
	"time"

	"harness/internal/broker"
	"harness/internal/events"
	"harness/internal/hostplatform"
	"harness/internal/screeninput"
)

type touchRequest struct {
	Stream string `json:"stream"`
	Seq    uint64 `json:"seq"`
	screeninput.Gesture
	answer chan reply
}
type touchState struct {
	seq                                uint64
	lastMark                           time.Time
	desktop, session, display, windows uint64
}

func (t *touchState) report() {
	if t.seq != 0 {
		log.Printf("touch: step=drop desktop=%d session=%d display=%d windows=%d", t.desktop, t.session, t.display, t.windows)
	}
}

// Never put input in the app request cache or a delivery queue. The
// Watch owner validates the bound connection again on its capture thread.
func (s *Server) screenTouch(device string, req appRequestUnit, live *phoneStreamState) reply {
	if device == "" || device != s.phone.Access.Peer() {
		return problem(403, "phone_access_required")
	}
	var in touchRequest
	if len(req.Body) > 8192 || !decodePhoneFields(req.Body, &in) || in.Seq == 0 || in.Stream == "" {
		return problem(400, "invalid_body")
	}
	s.watch.mu.Lock()
	r := s.watch.active
	s.watch.mu.Unlock()
	if r == nil || r.live != live || r.id != in.Stream || r.device != device || !s.watch.visible.Load() || !r.link.Current() {
		return problem(409, broker.DirectRouteRequired)
	}
	in.answer = make(chan reply, 1)
	select {
	case <-r.done:
		return problem(409, broker.DirectRouteRequired)
	case r.touch <- in:
	}
	return <-in.answer
}
func (s *Server) applyTouch(r *watchRun, source hostplatform.ScreenWatch, in touchRequest) reply {
	t := &r.input
	if !r.link.Current() || time.Now().UnixMilli()-r.keep.Load() > 10000 {
		return problem(409, broker.DirectRouteRequired)
	}
	if s.phone.Access.Peer() != r.device {
		return problem(403, "phone_access_required")
	}
	if !s.pocketPlanAllows(r.live) {
		return problem(403, "needs_pro")
	}
	if in.Seq <= t.seq {
		return problem(400, "invalid_body")
	}
	t.seq = in.Seq
	target, ok := source.(interface {
		Touch(screeninput.Gesture) error
	})
	if !ok {
		return problem(501, "unknown_route")
	}
	switch err := target.Touch(in.Gesture); err {
	case nil:
		if s.bus != nil && time.Since(t.lastMark) > 500*time.Millisecond {
			s.bus.PublishTransient(events.New("touch.changed", "", "", map[string]any{"first": t.lastMark.IsZero()}))
			t.lastMark = time.Now()
		}
		return jsonReply(200, struct{}{})
	case screeninput.ErrGesture:
		return problem(400, "invalid_body")
	case screeninput.ErrDesktop:
		t.desktop++
	case screeninput.ErrSession:
		t.session++
	case screeninput.ErrDisplay:
		t.display++
	default:
		t.windows++
	}
	return problem(409, "screen_unavailable")
}
