package web

// Item 379: a paired phone delivers a reviewed capture batch to a route the PC defined.
// docs/capture-batch-v1.md is the contract; the routes and receipts are internal/captures.

import (
	"encoding/json"

	"harness/internal/capture"
	"harness/internal/capturing"
)

// captureBatchRequest answers capture.routes, capture.batch.deliver and capture.batch.status.
func (s *Server) captureBatchRequest(device string, req appRequestUnit) []byte {
	switch req.Route {
	case "capture.routes":
		if !decodePhoneFields(req.Body, &struct{}{}) {
			return s.appProblem(req.ID, 400, "invalid capture route request")
		}
		offered := []map[string]any{}
		for _, r := range s.captures.RoutesFor(device) {
			offered = append(offered, map[string]any{"id": r.ID, "name": r.Name, "kind": r.Kind, "formats": r.Formats})
		}
		return s.appResponse(req.ID, 200, map[string]any{"routes": offered})
	case "capture.batch.status":
		var asked struct {
			BatchID  string `json:"batch_id"`
			Revision int    `json:"revision"`
			Route    string `json:"route"`
			Format   string `json:"format"`
		}
		if !decodePhoneFields(req.Body, &asked) || !capture.ValidID(asked.BatchID) || asked.Revision < 1 || !capturing.ValidRouteID(asked.Route) || asked.Format != "csv" && asked.Format != "json" {
			return s.appProblem(req.ID, 400, "invalid capture batch status request")
		}
		return responseUnit(req.ID)(s.captures.BatchStatus(device, asked.BatchID, asked.Revision, asked.Route, asked.Format))
	}
	var asked struct {
		Route   string          `json:"route"`
		Format  string          `json:"format"`
		Batch   json.RawMessage `json:"batch"`
		Confirm bool            `json:"confirm_resubmit,omitempty"`
	}
	if !decodePhoneFields(req.Body, &asked) || !capturing.ValidRouteID(asked.Route) {
		return s.appProblem(req.ID, 400, "invalid capture batch request")
	}
	batch, err := capture.DecodeBatch(asked.Batch)
	if err != nil {
		return s.appResponse(req.ID, 400, map[string]string{"error": "capture_batch_invalid", "detail": err.Error()})
	}
	return responseUnit(req.ID)(s.captures.DeliverBatch(device, asked.Route, asked.Format, batch, asked.Confirm))
}
