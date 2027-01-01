package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"harness/internal/broker"
	"harness/internal/config"
)

func TestInvalidSessionReasonAndNetworkResume822(t *testing.T) {
	for _, cause := range []string{"token_shape", "session_unknown", "session_expired", "account_gone", "account_disabled", "device_removed", "signature", "replayed_sequence", "", "unrecognized"} {
		t.Run(cause, func(t *testing.T) {
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/account/verify":
					fmt.Fprint(w, `{"token":"new","expires_at":"2099-01-01T00:00:00Z"}`)
				case "/v1/account/devices":
					fmt.Fprint(w, `{"devices":[]}`)
				case "/v1/account":
					if r.Header.Get("Authorization") == "Bearer old" {
						w.WriteHeader(401)
						reply := map[string]string{"error": "invalid_session"}
						if cause != "" {
							reply["cause"] = cause
						}
						_ = json.NewEncoder(w).Encode(reply)
						return
					}
					fmt.Fprint(w, `{"device_state":"approved","entitlement":{"plan":"paid"}}`)
				default:
					t.Error("unexpected request")
					w.WriteHeader(404)
				}
			}))
			defer fixture.Close()
			cfg := config.Defaults(t.TempDir())
			cfg.AgentNetwork.Enabled = true
			client := &BrokerClient{identity: broker.Identity{SigningSeed: bytes.Repeat([]byte{11}, 32), Agreement: bytes.Repeat([]byte{12}, 32)}}
			client.account.base = fixture.URL
			client.account.session.Token = "old"
			client.account.plan.Store(&accountPlan{Plan: "paid"})
			s := &Server{cfg: &cfg, broker: client}
			s.agentNet.pro = client.paidPlan
			if !s.AgentNetworkOn() {
				t.Fatal("fixture not on")
			}
			request := func(method, body string) accountView {
				w := httptest.NewRecorder()
				s.accountEndpoint(w, httptest.NewRequest(method, "/api/broker/account", strings.NewReader(body)))
				var v accountView
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
					t.Fatalf("status %d", w.Code)
				}
				return v
			}
			reason := cause
			if reason == "" || reason == "unrecognized" {
				reason = "invalid_session"
			}
			for range 2 {
				v := request("GET", "")
				if signOutReasons[reason] == "" || v.SignedOut != "Signed out. "+signOutReasons[reason]+" Sign in again." || v.DeviceState != "" || client.account.session.Token != "" || s.AgentNetworkOn() || !cfg.AgentNetwork.Enabled {
					t.Fatal("missing sign-out or changed setting", v.SignedOut)
				}
			}
			client.account.challenge = "test"
			client.account.expires = time.Now().Add(time.Minute)
			v := request("POST", `{"action":"verify","code":"024680"}`)
			if v.SignedOut != "" || v.DeviceState != "approved" || !s.AgentNetworkOn() || !cfg.AgentNetwork.Enabled {
				t.Fatal("network did not resume after verification")
			}
		})
	}
}
