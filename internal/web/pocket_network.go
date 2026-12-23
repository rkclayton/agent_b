package web

import "unicode/utf8"

func (s *Server) answerPocketNetwork(device string, request appRequestUnit) reply {
	if s.phone.Access.Peer() != device {
		return problem(404, "request_not_found")
	}
	var in struct {
		SessionID string  `json:"session_id"`
		CallID    string  `json:"call_id"`
		Answer    string  `json:"answer"`
		Text      *string `json:"text,omitempty"`
	}
	if !decodePhoneFields(request.Body, &in) || !phoneChatID(in.SessionID) || in.CallID == "" || (in.Answer != "sent" && in.Answer != "declined") || (in.Answer == "sent" && (in.Text == nil || len(*in.Text) > 8192 || !utf8.ValidString(*in.Text))) || (in.Answer == "declined" && in.Text != nil) {
		return problem(400, "invalid_body")
	}
	text := ""
	if in.Text != nil {
		text = *in.Text
	}
	if s.runner == nil || s.runner.Gate().AnswerNetwork(device, in.SessionID, in.CallID, in.Answer, text) != nil {
		return problem(404, "request_not_found")
	}
	return jsonReply(200, map[string]any{})
}
