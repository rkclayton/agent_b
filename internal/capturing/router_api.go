package capturing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"harness/internal/capture"
	"harness/internal/tools"
)

type apiDelivery struct {
	ServiceIdentity string      `json:"service_identity"`
	Attempted       bool        `json:"attempted,omitempty"`
	Reply           *apiReceipt `json:"reply,omitempty"`
}

type apiReceipt struct {
	Status int    `json:"status"`
	ID     string `json:"destination_id,omitempty"`
}

func routeAPI(ctx context.Context, root, folder string, record capture.Record, state routerState, service RouteService, now time.Time) (*routeDelivery, *routeIssue, bool) {
	const journal = "router-delivery.json"
	draft := state.Draft
	dest := draft.Destination
	failed := func(class, detail string, retry bool) (*routeDelivery, *routeIssue, bool) {
		return nil, &routeIssue{class, detail}, retry
	}
	path := filepath.Join(folder, journal)
	plan := &routeDelivery{Label: dest.Name, API: &apiDelivery{}}
	if raw, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(raw, plan) != nil || plan.API == nil {
			return failed("history_write", "the saved delivery could not be read", true)
		}
		if plan.API.Reply != nil {
			return plan, nil, false
		}
	} else if !os.IsNotExist(err) {
		return failed("history_write", "the saved delivery could not be read", true)
	}
	if err := os.Remove(filepath.Join(folder, captureAPISpool)); err != nil && !os.IsNotExist(err) {
		return failed("history_write", "the temporary upload could not be cleaned up", true)
	}
	if service == nil {
		return failed("service_unavailable", "the capture service is unavailable", true)
	}
	info, exists := service.CaptureService(dest.Service)
	if !exists {
		return failed("service_unavailable", "set up "+dest.Service+" to send this capture", true)
	}
	if !state.Approved && (dest.HoldsForApproval() || info.Confirmation) {
		detail := "Review this capture and send it when ready."
		if dest.TakeBack == nil {
			detail = "Review this capture before sending. It can’t be taken back from here."
		}
		return failed("confirm_destination", detail, false)
	}
	if plan.API.ServiceIdentity != "" && plan.API.ServiceIdentity != info.Identity {
		return failed("service_changed", "the "+dest.Service+" address changed while delivery was pending", true)
	}
	plan.API.ServiceIdentity = info.Identity
	saveReceipt := func(reply tools.CaptureServiceReply, id string) (*routeDelivery, *routeIssue, bool) {
		plan.API.Reply = &apiReceipt{Status: reply.Status, ID: id}
		if err := saveRouteDelivery(path, plan); err != nil {
			return failed("history_write", "the service receipt could not be saved", true)
		}
		return plan, nil, false
	}
	if plan.API.Attempted && dest.Find != nil {
		request, closeBody, err := buildCaptureAPIRequest(folder, record, draft, dest.Find, state.Approved)
		if err != nil {
			return failed("body_invalid", "The service lookup could not be built from the capture.", false)
		}
		request.Identity = info.Identity
		result := service.SendCapture(ctx, request)
		closeBody()
		if result.Status >= 200 && result.Status < 300 {
			if id := captureAPIReceiptID(result.ID); id != "" {
				return saveReceipt(result, id)
			}
			return failed("lookup_uncertain", "the "+dest.Service+" lookup did not confirm the result", true)
		}
		if result.Status != http.StatusNotFound || result.Class != "" {
			issue, retry := captureAPIIssue(dest.Service, result)
			return nil, issue, retry
		}
	}
	request, closeBody, err := buildCaptureAPIRequest(folder, record, draft, dest.Send, state.Approved)
	if err != nil {
		return failed("body_invalid", "The service request could not be built from the capture.", false)
	}
	defer closeBody()
	request.Identity = info.Identity
	if err := appendRouteHistory(root, record.ID, "delivery_started", "router", draft, nil, now); err != nil {
		return failed("history_write", "the capture history could not be saved", true)
	}
	plan.API.Attempted = true
	if err := saveRouteDelivery(path, plan); err != nil {
		return failed("history_write", "the delivery attempt could not be saved", true)
	}
	started := time.Now()
	result := service.SendCapture(ctx, request)
	log.Printf("capture router step=api status=%d elapsed_ms=%d", result.Status, time.Since(started).Milliseconds())
	if result.Status >= 200 && result.Status < 300 {
		return saveReceipt(result, captureAPIReceiptID(result.ID))
	}
	issue, retry := captureAPIIssue(dest.Service, result)
	if !retry {
		plan.API.Attempted = false
		if err := saveRouteDelivery(path, plan); err != nil {
			return failed("history_write", "the service refusal could not be saved", true)
		}
	}
	return nil, issue, retry
}

func captureAPIIssue(service string, result tools.CaptureServiceReply) (*routeIssue, bool) {
	switch {
	case result.Class == "service_sign_in":
		return &routeIssue{"service_sign_in", "the sign-in for " + service + " was refused"}, true
	case result.Class == "service_unavailable":
		return &routeIssue{"service_unavailable", "the " + service + " service is unavailable"}, true
	case result.Class == "service_changed":
		return &routeIssue{"service_changed", "the " + service + " address changed while delivery was pending"}, true
	case result.Class == "service_confirmation":
		return &routeIssue{"confirm_destination", "Review this capture and send it when ready."}, false
	case result.Class == "request_refused":
		return &routeIssue{"request_refused", "The request is outside the settings for " + service + "."}, false
	case result.Class == "service_no_answer":
		return &routeIssue{"service_no_answer", "the " + service + " service did not answer"}, true
	case result.Status == http.StatusTooManyRequests:
		return &routeIssue{"service_busy", "the " + service + " service asked to retry later"}, true
	case result.Status >= 500:
		return &routeIssue{"service_error", "the " + service + " service reported an error"}, true
	}
	detail := captureAPIText(result.Message, 160)
	if detail == "" {
		detail = fmt.Sprintf("%s replied with HTTP %d.", service, result.Status)
	}
	return &routeIssue{"service_refused", detail}, false
}

func captureAPIText(value string, maxRunes int) string {
	clean := strings.Join(strings.Fields(strings.Map(func(char rune) rune {
		if unicode.IsControl(char) {
			return ' '
		}
		return char
	}, value)), " ")
	letters := []rune(clean)
	if len(letters) > maxRunes {
		return string(letters[:maxRunes-1]) + "…"
	}
	return clean
}

func captureAPIReceiptID(value string) string {
	if strings.TrimSpace(value) == "" || strings.IndexFunc(value, unicode.IsControl) >= 0 || strings.Contains(value, "[redacted]") {
		return ""
	}
	return value
}

var errCaptureAPIBody = errors.New("could not build capture service request")
