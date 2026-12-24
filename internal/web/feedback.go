package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const feedbackOrigin = "https://broker.agentb.app"

var feedbackToken = regexp.MustCompile(`^[a-f0-9]{32}$`)
var feedbackReceipt = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)

var feedbackHTTP = &http.Client{
	Timeout: 10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type feedbackTarget struct {
	SessionID string `json:"session_id"`
	EntryKey  string `json:"entry_key,omitempty"`
	Index     *int   `json:"index,omitempty"`
}

type feedbackRating struct {
	Version int    `json:"version"`
	Token   string `json:"request_token"`
	Consent bool   `json:"consent"`
	Scope   string `json:"scope"`
	Rating  string `json:"rating"`
	Reason  string `json:"reason,omitempty"`
}

type feedbackContent struct {
	Diagnostics bool   `json:"diagnostics_opt_in,omitempty"`
	Rating      string `json:"rating,omitempty"`
	Version     int    `json:"version"`
	Token       string `json:"request_token"`
	Consent     bool   `json:"consent"`
	Reviewed    bool   `json:"preview_confirmed"`
	Comment     string `json:"comment,omitempty"`
	Excerpt     string `json:"excerpt,omitempty"`
	ExcerptOK   bool   `json:"excerpt_opt_in,omitempty"`
}

type feedbackAck struct {
	Accepted bool   `json:"accepted"`
	Receipt  string `json:"receipt,omitempty"`
	Expires  string `json:"expires_at,omitempty"`
}

func (s *Server) feedbackRating(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Target feedbackTarget `json:"target"`
		Body   feedbackRating `json:"body"`
	}
	if !decodeFeedback(w, r, &request) || !s.checkFeedbackTarget(w, request.Target) {
		return
	}
	body := request.Body
	scope := "chat"
	if request.Target.Index != nil {
		scope = "response"
	}
	if body.Scope != scope || !feedbackToken.MatchString(body.Token) || (body.Rating != "positive" && body.Rating != "negative") {
		writeFeedbackError(w, http.StatusBadRequest, "invalid_payload")
		return
	}
	switch body.Reason {
	case "", "incorrect", "missed_instructions", "slow", "tool_or_connection", "presentation", "other":
	default:
		writeFeedbackError(w, http.StatusBadRequest, "invalid_payload")
		return
	}
	if !feedbackConsent(w, body.Version, body.Consent) {
		return
	}
	postFeedback(w, r, "/v1/feedback/rating", body, false)
}

type feedbackContentRequest struct {
	Target feedbackTarget  `json:"target"`
	Body   feedbackContent `json:"body"`
}

func (s *Server) feedbackPreview(w http.ResponseWriter, r *http.Request) {
	var request feedbackContentRequest
	if !decodeFeedback(w, r, &request) || !s.checkFeedbackTarget(w, request.Target) {
		return
	}
	comment, excerpt, ok := reviewFeedbackContent(w, request.Body)
	if ok {
		writeJSON(w, http.StatusOK, map[string]string{"comment": comment, "excerpt": excerpt})
	}
}

func (s *Server) feedbackContent(w http.ResponseWriter, r *http.Request) {
	var request feedbackContentRequest
	if !decodeFeedback(w, r, &request) || !s.checkFeedbackTarget(w, request.Target) {
		return
	}
	body := request.Body
	if !feedbackConsent(w, body.Version, body.Consent) {
		return
	}
	if !body.Reviewed {
		writeFeedbackError(w, http.StatusUnprocessableEntity, "preview_required")
		return
	}
	if !feedbackToken.MatchString(body.Token) {
		writeFeedbackError(w, http.StatusBadRequest, "invalid_payload")
		return
	}
	comment, excerpt, ok := reviewFeedbackContent(w, body)
	if !ok {
		return
	}
	if comment != body.Comment || excerpt != body.Excerpt {
		writeFeedbackError(w, http.StatusUnprocessableEntity, "preview_required")
		return
	}
	if body.Diagnostics {
		if request.Target.Index == nil || (body.Rating != "positive" && body.Rating != "negative") || body.ExcerptOK || s.writers == nil {
			writeFeedbackError(w, 400, "invalid_payload")
			return
		}
		run, answer := s.projector.FeedbackAnswer(request.Target.SessionID, request.Target.EntryKey, *request.Target.Index)
		if run == "" {
			writeFeedbackError(w, 404, "target_unavailable")
			return
		}
		archive, err := s.feedbackArchive(request.Target.SessionID, run, answer, s.projector.FeedbackQuestion(request.Target.SessionID, request.Target.EntryKey, *request.Target.Index))
		if err != nil {
			writeFeedbackError(w, 503, "unavailable")
			return
		}
		postFeedback(w, r, "/v1/feedback/content", body, true, archive)
		return
	}
	if body.Rating != "" {
		writeFeedbackError(w, 400, "invalid_payload")
		return
	}
	postFeedback(w, r, "/v1/feedback/content", body, true)
}

func (s *Server) checkFeedbackTarget(w http.ResponseWriter, target feedbackTarget) bool {
	if s.projector != nil && len(target.SessionID) <= 128 && phoneChatID(target.SessionID) {
		if target.Index == nil && target.EntryKey == "" {
			if _, ok := s.projector.CurrentChat(target.SessionID, false); ok {
				return true
			}
		}
		if target.Index != nil && len(target.EntryKey) <= 192 && s.projector.FeedbackEntry(target.SessionID, target.EntryKey, *target.Index) {
			return true
		}
	}
	writeFeedbackError(w, http.StatusNotFound, "target_unavailable")
	return false
}

func feedbackConsent(w http.ResponseWriter, version int, consent bool) bool {
	if version != 1 {
		writeFeedbackError(w, http.StatusUnprocessableEntity, "unsupported_version")
		return false
	}
	if !consent {
		writeFeedbackError(w, http.StatusUnprocessableEntity, "consent_required")
		return false
	}
	return true
}

func decodeFeedback(w http.ResponseWriter, r *http.Request, target any) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		method(w)
		return false
	}
	blob, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeFeedbackError(w, http.StatusRequestEntityTooLarge, "too_large")
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(blob))
	decoder.DisallowUnknownFields()
	if err != nil || !utf8.Valid(blob) || decoder.Decode(target) != nil || decoder.Decode(new(any)) != io.EOF {
		writeFeedbackError(w, http.StatusBadRequest, "invalid_payload")
		return false
	}
	return true
}

func postFeedback(w http.ResponseWriter, r *http.Request, path string, body any, content bool, archive ...[]byte) {
	endpoint, synthetic := feedbackEndpoint(path)
	if endpoint == "" {
		writeFeedbackError(w, http.StatusNotFound, "endpoint_unavailable")
		return
	}
	blob, err := json.Marshal(body)
	limit := 2048
	if content {
		limit = 12288
	}
	if err != nil || len(blob) > limit {
		writeFeedbackError(w, http.StatusRequestEntityTooLarge, "too_large")
		return
	}
	media := "application/json"
	if len(archive) > 0 {
		blob, media, err = diagnosticForm(body.(feedbackContent), archive[0])
		if err != nil {
			writeFeedbackError(w, 503, "unavailable")
			return
		}
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, endpoint, bytes.NewReader(blob))
	if err != nil {
		writeFeedbackError(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	request.Header.Set("Content-Type", media)
	if synthetic {
		request.Header.Set("X-Agentb-Synthetic", "1")
	}
	response, err := feedbackHTTP.Do(request)
	if err != nil {
		writeFeedbackError(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	defer response.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	status := response.StatusCode
	if err == nil && len(reply) <= 4096 {
		if status == http.StatusCreated || status == http.StatusOK {
			var ack feedbackAck
			if json.Unmarshal(reply, &ack) == nil && ack.Accepted && validFeedbackAck(ack, content) {
				writeJSON(w, status, ack)
				return
			}
		} else if code := feedbackReceiverError(status, reply); code != "" {
			writeFeedbackError(w, status, code)
			return
		}
	}
	writeFeedbackError(w, http.StatusServiceUnavailable, "unavailable")
}

func feedbackEndpoint(path string) (string, bool) {
	if os.Getenv("AGENTB_FIXTURE_TELEMETRY") != "1" {
		return feedbackOrigin + path, false
	}
	origin, err := url.Parse(os.Getenv("AGENTB_FEEDBACK_FIXTURE_URL"))
	if err != nil || origin.Scheme != "http" || !net.ParseIP(origin.Hostname()).IsLoopback() || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" || strings.Trim(origin.Path, "/") != "" {
		return "", true
	}
	return strings.TrimRight(origin.String(), "/") + path, true
}

func validFeedbackAck(ack feedbackAck, content bool) bool {
	if !content {
		return ack.Receipt == "" && ack.Expires == ""
	}
	_, err := time.Parse(time.RFC3339, ack.Expires)
	return err == nil && feedbackReceipt.MatchString(ack.Receipt)
}

func feedbackReceiverError(status int, reply []byte) string {
	switch status {
	case http.StatusNotFound:
		return "endpoint_unavailable"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusServiceUnavailable:
		return "unavailable"
	}
	var fault struct{ Error string }
	if json.Unmarshal(reply, &fault) == nil {
		switch fault.Error {
		case "invalid_payload", "too_large", "invalid_type", "unsupported_version", "consent_required", "preview_required", "secret_detected", "token_conflict":
			return fault.Error
		}
	}
	return ""
}

func writeFeedbackError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}
