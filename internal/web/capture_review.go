package web

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"harness/internal/capture"
	"harness/internal/capturing"
)

type captureReviewRequest struct {
	Capability string                      `json:"capability,omitempty"`
	Action     string                      `json:"action"`
	ID         string                      `json:"id,omitempty"`
	Revision   uint64                      `json:"revision,omitempty"`
	Kind       string                      `json:"kind,omitempty"`
	Field      string                      `json:"field,omitempty"`
	Value      string                      `json:"value,omitempty"`
	Filter     capturing.RouteReviewFilter `json:"filter,omitempty"`
	Items      []capturing.RouteChange     `json:"items,omitempty"`
	Small      bool                        `json:"small,omitempty"`
}

func (s *Server) captureReviewPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	decoder.DisallowUnknownFields()
	var requested captureReviewRequest
	if decoder.Decode(&requested) != nil {
		writeError(w, http.StatusBadRequest, "invalid capture review request", "capture")
		return
	}
	status, content := s.captureReview(r.Context(), "", requested)
	if detail, ok := content.(capturing.RouteReviewDetail); ok {
		content = struct {
			capturing.RouteReviewDetail
			Preview *capturing.RouteReviewFile `json:"preview,omitempty"`
		}{RouteReviewDetail: detail, Preview: detail.Original}
	}
	writeJSON(w, status, content)
}

func (s *Server) captureReviewPhone(device string, req appRequestUnit, live *phoneStreamState) []byte {
	var requested captureReviewRequest
	if !decodePhoneFields(req.Body, &requested) {
		return s.appProblem(req.ID, http.StatusBadRequest, "invalid capture review request")
	}
	if req.Route == "capture.review.photo" {
		requested.Action = "photo"
	} else if requested.Action == "photo" {
		return s.appProblem(req.ID, http.StatusBadRequest, "use the local or direct picture route")
	}
	if requested.Action != "capabilities" && requested.Capability != capturing.CaptureReviewCapability {
		return s.appProblem(req.ID, http.StatusNotImplemented, "this request needs capture.review/1")
	}
	if live != nil && requested.Capability == capturing.CaptureReviewCapability {
		live.setCaptureReview()
	}
	return responseUnit(req.ID)(s.captureReview(context.Background(), device, requested))
}

func (s *Server) captureReview(ctx context.Context, device string, requested captureReviewRequest) (int, any) {
	now := time.Now()
	switch requested.Action {
	case "capabilities":
		kinds := s.captures.ReviewKinds()
		body := map[string]any{"capability": capturing.CaptureReviewCapability, "kinds_on": len(kinds) != 0, "kinds": kinds}
		if device == "" && len(kinds) != 0 {
			if count, ready := s.captures.ReviewBadgeSnapshot(); ready {
				body["needs_review"] = count
			}
		}
		return http.StatusOK, body
	case "list":
		page, err := s.captures.ReviewRoutes(ctx, device, requested.Filter, now)
		if err != nil {
			return captureReviewError(http.StatusServiceUnavailable, "the capture list is unavailable")
		}
		return http.StatusOK, page
	case "take_back_batch", "put_back_batch":
		return s.captureReviewBatch(ctx, device, requested, now)
	}
	if !capture.ValidID(requested.ID) || !s.captures.ReviewOwns(requested.ID, device) {
		return captureReviewError(http.StatusNotFound, "this capture is unavailable")
	}
	switch requested.Action {
	case "get":
		item, err := s.captures.ReviewRoute(requested.ID, device, now)
		if err != nil {
			return captureReviewError(http.StatusNotFound, "this capture is unavailable")
		}
		return http.StatusOK, item
	case "photo":
		image, err := s.captures.ReviewPhoto(requested.ID, device, now, requested.Small)
		if err != nil {
			return captureReviewError(http.StatusNotFound, err.Error())
		}
		return http.StatusOK, map[string]string{"image": image}
	case "send":
		s.agentChangeMu.Lock()
		defer s.agentChangeMu.Unlock()
		if err := s.captures.ApproveRouteFrom(s.captureRoot(), requested.ID, s.captureReviewActor(device), now); err != nil {
			return captureReviewError(http.StatusConflict, err.Error())
		}
		return http.StatusAccepted, map[string]bool{"ok": true}
	case "remove":
		s.agentChangeMu.Lock()
		defer s.agentChangeMu.Unlock()
		if err := s.captures.RemoveRouteInbox(s.captureRoot(), requested.ID, s.captureReviewActor(device), now); err != nil {
			return captureReviewError(http.StatusConflict, err.Error())
		}
		return http.StatusOK, map[string]bool{"ok": true}
	case "move", "correct", "take_back", "put_back":
		err := s.captures.ChangeRoute(ctx, routedChange(requested), s.captureReviewActor(device), now)
		if err != nil {
			return captureReviewError(http.StatusConflict, err.Error())
		}
		return http.StatusOK, map[string]bool{"ok": true}
	default:
		return captureReviewError(http.StatusBadRequest, "unknown capture review action")
	}
}

func captureReviewError(status int, reason string) (int, any) {
	return status, map[string]string{"error": reason}
}

func routedChange(request captureReviewRequest) capturing.RouteChange {
	return capturing.RouteChange{ID: request.ID, Revision: request.Revision, Action: request.Action, Kind: request.Kind, Field: request.Field, Value: request.Value}
}

func (s *Server) captureReviewBatch(ctx context.Context, device string, requested captureReviewRequest, now time.Time) (int, any) {
	filter := requested.Filter
	if filter.Day == "" && filter.Kind == "" && len(requested.Items) == 0 {
		return captureReviewError(http.StatusBadRequest, "choose a capture day or kind")
	}
	if filter.Day != "" {
		if _, err := time.Parse("2006-01-02", filter.Day); err != nil {
			return captureReviewError(http.StatusBadRequest, "choose a valid capture day")
		}
	}
	action := "take_back"
	filter.Status = "delivered"
	if requested.Action == "put_back_batch" {
		filter.Status, action = "taken_back", "put_back"
	}
	actor := s.captureReviewActor(device)
	done := []string{}
	failures := []map[string]string{}
	apply := func(change capturing.RouteChange) {
		change.Action = action
		if !s.captures.ReviewOwns(change.ID, device) {
			failures = append(failures, map[string]string{"id": change.ID, "reason": "this capture is unavailable"})
			return
		}
		if err := s.captures.ChangeRoute(ctx, change, actor, now); err != nil {
			failures = append(failures, map[string]string{"id": change.ID, "reason": err.Error()})
		} else {
			done = append(done, change.ID)
		}
	}
	if len(requested.Items) != 0 {
		for _, item := range requested.Items {
			apply(capturing.RouteChange{ID: item.ID, Revision: item.Revision})
		}
		return http.StatusOK, map[string]any{"done": len(done), "done_ids": done, "not_done": len(failures), "failures": failures}
	}
	for ctx.Err() == nil {
		page, err := s.captures.ReviewRoutes(ctx, device, filter, now)
		if err != nil {
			return captureReviewError(http.StatusServiceUnavailable, "the capture batch could not be read")
		}
		for _, row := range page.Items {
			apply(capturing.RouteChange{ID: row.ID, Revision: row.Revision})
		}
		if page.Before == "" {
			break
		}
		filter.Before = page.Before
	}
	return http.StatusOK, map[string]any{"done": len(done), "done_ids": done, "not_done": len(failures), "failures": failures}
}

func (s *Server) captureReviewActor(device string) string {
	if device == "" {
		return "this PC"
	}
	if host, ok := s.broker.(*BrokerClient); ok {
		host.mu.Lock()
		defer host.mu.Unlock()
		if host.pairing != nil && host.device != "" && device == "broker:"+hex.EncodeToString(host.pairing.PairingID)+":"+hex.EncodeToString(host.pairing.DeviceKeyID) {
			return host.device
		}
	}
	return "paired phone"
}
