package web

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/phoneaccess"
	"harness/internal/projection"
	"harness/internal/telemetry"
	"harness/internal/tools"
)

// Item 3bq: a paired phone sets one chat to skip and back; Contained and anything else are
// refused; the /permissions patch reaches only a phone whose chat.open accepts it; and a
// chat open is described with filter.go's fixed words.
func TestAPhoneFlipsAChatsPermissions3bq(t *testing.T) {
	server := dispatchServer(t)
	server.runner = agent.NewRunner(server.bus, tools.New(), nil, server.Connection, server.ConfigSnapshot)
	chat, err := server.registry.Create("Pocket", server.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	serial := 0
	set := func(body string, status int) {
		t.Helper()
		serial++
		answer := dispatch(t, server, fmt.Sprintf(`{"v":1,"kind":"request","id":"p%d","route":"chat.permissions","body":%s}`, serial, body))
		if answer.Status != status {
			t.Fatalf("%s: %d %s", body, answer.Status, answer.Body)
		}
	}
	set(fmt.Sprintf(`{"session_id":%q,"permissions":"skip"}`, chat.ID), 200)
	if chat.Permissions() != "skip" {
		t.Fatalf("permissions %q", chat.Permissions())
	}
	set(fmt.Sprintf(`{"session_id":%q,"permissions":"ask"}`, chat.ID), 200)
	if chat.Permissions() != "ask" {
		t.Fatalf("permissions %q", chat.Permissions())
	}
	set(fmt.Sprintf(`{"session_id":%q,"permissions":"contained"}`, chat.ID), 400)
	set(fmt.Sprintf(`{"session_id":%q,"permissions":"skip","grant":"always"}`, chat.ID), 400)
	set(`{"session_id":"absent","permissions":"skip"}`, 404)
	if chat.Permissions() != "ask" {
		t.Fatal("a refused change changed the chat")
	}

	patch := projection.Patch{Operations: []projection.Operation{{Op: "replace", Path: "/permissions", Value: json.RawMessage(`"skip"`)}}}
	if len(phoneaccess.StatusPatch(patch, false).Operations) != 0 || len(phoneaccess.StatusPatch(patch, true).Operations) != 1 {
		t.Fatal("the /permissions patch is not sent by what the phone accepts")
	}
}

func TestOnlyAPhoneThatAcceptsItIsSentPermissions3bq(t *testing.T) {
	server := measuredServer(t, 1, 100)
	live, serial := newPhoneStreamState(), 0
	open := func(body string) {
		t.Helper()
		serial++
		unit := fmt.Sprintf(`{"v":1,"kind":"request","id":"o%d","route":"chat.open","body":%s}`, serial, body)
		var answer appResponseUnit
		if json.Unmarshal(server.dispatchAppMessage("device-1", []byte(unit), live), &answer); answer.Status != 200 {
			t.Fatalf("chat.open %d %s", answer.Status, answer.Body)
		}
	}
	open(`{"session_id":"chat-0","accepts":["permissions"]}`)
	if !live.acceptsPermissions() {
		t.Fatal("a phone that accepts /permissions is not sent it")
	}
	open(`{"session_id":"chat-0"}`)
	if live.acceptsPermissions() {
		t.Fatal("an older phone is sent /permissions")
	}

	_, _, source, status := server.openProjectedChatFrom("chat-0")
	_, _, _, absent := server.openProjectedChatFrom("absent")
	record := chatOpenRecord(300*time.Millisecond, source, status, "phone")
	var keys []string
	for key := range record {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	want := slices.Sorted(slices.Values(telemetry.ChatOpenFields))
	if !slices.Equal(keys, want) || record["ms"] != int64(512) || !slices.Contains(telemetry.ChatOpenSources, source) ||
		status != "ok" || absent != "not_loaded" || !slices.Contains(telemetry.ChatOpenStatuses, absent) {
		t.Fatalf("chat.open record %v (absent %s)", record, absent)
	}
}
