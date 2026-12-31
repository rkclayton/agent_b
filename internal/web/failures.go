package web

import (
	"errors"
	"log"

	"harness/internal/events"
	"harness/internal/failure"
)

// Callers supply fixed operation and step names. Keep the local error and its
// concrete type out of the event sent to diagnostics.
func (s *Server) operationFailure(where, operation, step string, err error) string {
	code := failure.Code(err)
	cause := failure.Lookup(code)
	s.recordCause(where, operation, step, code, cause.Class, err)
	return cause.Message(operation+" ("+step+")", err)
}
func (s *Server) recordCause(where, operation, step, code, class string, err error) {
	log.Printf("operation=%s step=%s reason=%s class=%s type=%T", operation, step, code, class, err)
	if s.bus != nil {
		s.bus.PublishTransient(events.New(events.Error, "", "", map[string]any{"where": where, "class": class}))
	}
}
func (s *Server) configWrite(step string, err error) error {
	if err == nil {
		return nil
	}
	message := s.operationFailure("config", "Save settings", step, err)
	return &writeFailure{message, err}
}

type writeFailure struct {
	message string
	err     error
}

func (e *writeFailure) Error() string { return e.message }
func (e *writeFailure) Unwrap() error { return e.err }

func (s *Server) accountFailure(err error) string {
	var cause *accountFailure
	if errors.As(err, &cause) {
		s.recordCause("request", "Account", cause.step, cause.code, cause.class, cause.err)
	}
	var problem accountProblem
	if errors.As(err, &problem) {
		class := "bad_request"
		switch problem.Code {
		case "device_missing", "pending_device_missing", "install_missing", "not_in_roster", "join_missing":
			class = "not_found"
		case "invalid_session", "invalid_code", "pro_required", "device_pending", "tombstoned":
			class = "denied"
		case "rate_limited", "email_unavailable", "not_configured", "device_capacity", "roster_full":
			class = "unavailable"
		}
		s.recordCause("request", "Account", "response", problem.Code, class, err)
	}
	return accountError(err)
}

type accountFailure struct {
	step, code, class, message string
	err                        error
}

func (e *accountFailure) Error() string { return e.message }
func (e *accountFailure) Unwrap() error { return e.err }
func accountRequestFailure(step, code string, c failure.Cause, err error) error {
	// The underlying URL may contain a sign-in token.
	if code == "unknown" {
		if step == "save session" {
			return &accountFailure{step, code, c.Class, "Could not save the account session. Check the credential store and try again.", err}
		}
		c = failure.Lookup("network")
	}
	return &accountFailure{step, code, c.Class, c.Message("Account ("+step+")", nil), err}
}
