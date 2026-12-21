package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// ONE OPERATION, TWO DOORS (item 3bf). An operation the page and a paired phone both
// use is one function that takes typed input and returns a reply. The page's handler
// decodes its request and writes the reply as HTTP; the phone's dispatcher decodes its
// unit and returns the reply as a response unit. Neither builds a request for the other.

// caller says who asked: the page, or a paired phone.
type caller struct {
	ctx       context.Context
	paired    bool   // a broker-paired phone asked
	device    string // that phone's pairing id
	requestID string // the phone's request id, which a message keeps to refuse a repeat
}

// callerOf is the caller an HTTP request stands for.
func callerOf(r *http.Request) caller {
	device, paired := r.Context().Value(pairedDeviceContextKey{}).(string)
	return caller{ctx: r.Context(), paired: paired, device: device}
}

func phoneCaller(device, requestID string) caller {
	return caller{ctx: context.Background(), paired: true, device: device, requestID: requestID}
}

// reply is one operation's answer. body is encoded as JSON; raw is JSON already encoded;
// text is a plain-text refusal, which a phone receives as its status alone.
type reply struct {
	status int
	body   any
	raw    []byte
	text   string
}

func jsonReply(status int, body any) reply { return reply{status: status, body: body} }

func errorReply(status int, message, field string) reply {
	return reply{status: status, body: map[string]string{"error": message, "field": field}}
}

func notFoundReply() reply { return reply{status: http.StatusNotFound, text: "404 page not found"} }

// replayReply is what replayGuard answers a change while a replay is shown.
func replayReply() reply {
	return jsonReply(http.StatusConflict, map[string]string{"error": "replay mode"})
}

func writeReply(w http.ResponseWriter, out reply) {
	switch {
	case out.text != "":
		http.Error(w, out.text, out.status)
	case out.raw != nil:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(out.status)
		_, _ = w.Write(append(out.raw, '\n'))
	default:
		writeJSON(w, out.status, out.body)
	}
}

// phoneReply is the response unit for a reply. A plain-text answer carries no body.
func (s *Server) phoneReply(id string, out reply) []byte {
	response := appResponseUnit{V: 1, Kind: "response", ID: id, Status: out.status}
	switch {
	case out.raw != nil:
		response.Body = out.raw
	case out.text == "":
		if payload, err := json.Marshal(out.body); err == nil {
			response.Body = payload
		}
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		return s.appProblem(id, http.StatusInternalServerError, "the response could not be encoded")
	}
	return encoded
}

// decodeBody is the one JSON decoder for a body, the page's and a phone's: one value,
// no unknown fields, at most 4 MiB.
func decodeBody(w http.ResponseWriter, body io.ReadCloser, value any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, body, 4<<20))
	decoder.DisallowUnknownFields()
	return decoder.Decode(value)
}

// decodeRefusal is the answer to a body that did not decode; no error, no answer.
func decodeRefusal(err error) reply {
	if err == nil {
		return reply{}
	}
	return errorReply(http.StatusBadRequest, err.Error(), "body")
}

func phoneDecode(body json.RawMessage, value any) error {
	return decodeBody(nil, io.NopCloser(bytes.NewReader(body)), value)
}

// notTheOperator is a phone's answer to the operator check: a paired phone is never the
// verified local process of the person at this PC.
func notTheOperator() error { return errors.New("a paired phone is not the person at this PC") }

// pageOp is a POST handler whose whole work is one operation over its decoded body.
func pageOp[T any](w http.ResponseWriter, r *http.Request, op func(caller, T) reply) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var in T
	if !decode(w, r, &in) {
		return
	}
	writeReply(w, op(callerOf(r), in))
}

// phoneOp runs one operation over a phone's body, as the page's replayGuard and decode
// would: a change is refused while a replay is shown, and a body that does not decode
// is answered with the decoder's own words.
func phoneOp[T any](s *Server, c caller, body json.RawMessage, op func(caller, T) reply) reply {
	if s.replay != nil {
		return replayReply()
	}
	var in T
	if err := phoneDecode(body, &in); err != nil {
		return decodeRefusal(err)
	}
	return op(c, in)
}
