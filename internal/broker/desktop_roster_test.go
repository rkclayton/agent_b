package broker

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestDesktopRosterRejectsUnpinnedAdmissionAndSignedFork(t *testing.T) {
	identity := func(seed byte) Identity {
		return Identity{SigningSeed: bytes.Repeat([]byte{seed}, 32), Agreement: bytes.Repeat([]byte{seed + 1}, 32)}
	}
	desk, rack := identity(23), identity(37)
	host := NewDesktopMember(desk, identity(25), "Desk", "windows")
	join := NewDesktopMember(rack, identity(39), "Rack", "linux")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	sign := func(roster DesktopRoster, entry DesktopEntry) string {
		t.Helper()
		sealed, err := roster.Sign(desk, entry, now)
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	accept := func(roster DesktopRoster, entries ...string) DesktopRoster {
		t.Helper()
		next, err := roster.Accept(entries)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	first := accept(DesktopRoster{}, sign(DesktopRoster{}, DesktopEntry{Type: "create", Member: &host}))
	admit := sign(first, DesktopEntry{Type: "admit", Member: &join})
	joined := accept(first, admit)
	if _, err := AcceptDesktopAdmission(joined.Entries(), first.ID(), deskID(rack), join.Install, join.Control); err == nil {
		t.Fatal("a list accepted a different approver")
	}
	if _, err := AcceptDesktopAdmission(first.Entries(), first.ID(), deskID(desk), host.Install, host.Control); err == nil {
		t.Fatal("a genesis entry was accepted as admission")
	}
	if _, err := AcceptDesktopAdmission(joined.Entries(), first.ID(), deskID(desk), join.Install, join.Control); err != nil {
		t.Fatal(err)
	}
	divergent := sign(first, DesktopEntry{Type: "rename", KeyID: host.Install.KeyID, Name: "Office"})
	if err := joined.Compare(2, divergent); !errors.Is(err, ErrDesktopRosterFork) {
		t.Fatalf("signed fork error = %v", err)
	}
	if err := joined.Compare(2, admit); err != nil {
		t.Fatal(err)
	}
	remove := sign(joined, DesktopEntry{Type: "remove", KeyID: join.Install.KeyID})
	if next, err := joined.Accept([]string{remove, "invalid"}); err == nil || next.Head() != joined.Head() {
		t.Fatal("invalid page changed the trusted head")
	}
}

func deskID(identity Identity) string { return hexID(identity.KeyID()) }

func TestDesktopRosterAtItsBound(t *testing.T) {
	keys := func(seed byte) Identity {
		return Identity{SigningSeed: bytes.Repeat([]byte{seed}, 32), Agreement: bytes.Repeat([]byte{seed + 1}, 32)}
	}
	owner := keys(1)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var roster DesktopRoster
	appendEntry := func(entry DesktopEntry) {
		t.Helper()
		sealed, err := roster.Sign(owner, entry, now)
		if err != nil {
			t.Fatal(err)
		}
		roster, err = roster.Accept([]string{sealed})
		if err != nil {
			t.Fatal(err)
		}
	}
	first := NewDesktopMember(owner, keys(3), "Owner", "linux")
	appendEntry(DesktopEntry{Type: "create", Member: &first})
	var others []string
	for seed := byte(5); len(others) < 15; seed += 4 {
		install := keys(seed)
		member := NewDesktopMember(install, keys(seed+2), "Machine "+deskID(install), "linux")
		appendEntry(DesktopEntry{Type: "admit", Member: &member})
		others = append(others, member.Install.KeyID)
	}
	for roster.Sequence() < 240 {
		appendEntry(DesktopEntry{Type: "rename", KeyID: first.Install.KeyID, Name: "Owner"})
	}
	for _, id := range append(others, first.Install.KeyID) {
		appendEntry(DesktopEntry{Type: "remove", KeyID: id})
	}
	entries := roster.Entries()
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	restored, err := (DesktopRoster{}).Accept(entries)
	if err != nil || restored.Sequence() != DesktopRosterLimit || len(restored.Members()) != 0 || restored.Head() != roster.Head() {
		t.Fatalf("full roster did not restore: %v", err)
	}
	if entries, err := restored.ReplayEntries(240); err == nil || entries != nil {
		t.Fatal("a self-removal with no signed account decision was replayed")
	}
	t.Logf("restored %d entries from %d encoded bytes in %s", restored.Sequence(), len(data), time.Since(start))
}

func TestDesktopRosterServerVectors(t *testing.T) {
	path := os.Getenv("AGENTB_DESKTOP_LINK_VECTORS")
	if path == "" {
		t.Skip("set AGENTB_DESKTOP_LINK_VECTORS to the server's desktop-link-v1.json")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var vector struct {
		Entries []struct {
			Entry    string `json:"entry"`
			Head     string `json:"head"`
			Machines int    `json:"machines"`
		} `json:"entries"`
		Network2 struct {
			Entries []struct {
				Entry    string `json:"entry"`
				Head     string `json:"head"`
				Machines int    `json:"machines"`
			} `json:"entries"`
			Roster string `json:"roster"`
		} `json:"network2"`
		Networks []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"networks"`
		Join struct {
			ApproverNonce string `json:"approver_nonce"`
			Number        string `json:"check_number"`
			Commit        string `json:"commit"`
			JoinNonce     string `json:"join_nonce"`
		} `json:"join"`
		Confirm struct {
			ByID      string                `json:"by"`
			Challenge string                `json:"challenge"`
			Number    string                `json:"check_number"`
			Commit    string                `json:"commit"`
			CommitOld string                `json:"commit_old"`
			Signature string                `json:"confirm"`
			Control   DesktopPublicIdentity `json:"control"`
			Install   DesktopPublicIdentity `json:"install"`
			JoinID    string                `json:"join_id"`
			Nonce     string                `json:"nonce"`
			Roster    string                `json:"roster"`
		} `json:"join_confirm"`
		Link struct {
			Server string `json:"server_public"`
			Ticket string `json:"ticket"`
		} `json:"link"`
		Members map[string]DesktopMember `json:"members"`
	}
	if err := json.Unmarshal(raw, &vector); err != nil {
		t.Fatal(err)
	}
	if len(vector.Entries) != 7 || len(vector.Members) != 3 {
		t.Fatal("unexpected interoperability vector layout")
	}
	var roster DesktopRoster
	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	desk, rack := vector.Members["desk"], vector.Members["rack"]
	if got := DesktopJoinCommit(rack.Install.KeyID, rack.Control.KeyID, vector.Join.JoinNonce); got != vector.Join.Commit {
		t.Fatalf("join commitment differs from server vector")
	}
	for i, entry := range vector.Entries {
		roster, err = roster.Accept([]string{entry.Entry})
		if err != nil || roster.Head() != entry.Head || len(roster.Members()) != entry.Machines {
			t.Fatalf("entry %d did not match server vector: %v", i+1, err)
		}
		switch i {
		case 0:
			if got := DesktopJoinNumber(roster.ID(), desk.Install.KeyID, rack.Install.KeyID, rack.Control.KeyID, vector.Join.ApproverNonce, vector.Join.JoinNonce); got != vector.Join.Number {
				t.Fatal("check number differs from server vector")
			}
		case 2:
			for _, peer := range []struct{ own, want string }{{desk.Install.KeyID, rack.Install.KeyID}, {rack.Install.KeyID, desk.Control.KeyID}} {
				_, pair, err := roster.DesktopPairing(vector.Link.Ticket, peer.own, vector.Link.Server, now)
				if err != nil || hexID(pair.DeviceKeyID) != peer.want {
					t.Fatalf("verified peer does not match server vector: %v", err)
				}
			}
		case 3:
			if replay, err := roster.ReplayEntries(3); err != nil || len(replay) != 1 || replay[0] != entry.Entry {
				t.Fatal("signed self-removal was not preserved")
			}
			if _, _, err := roster.DesktopPairing(vector.Link.Ticket, desk.Install.KeyID, vector.Link.Server, now); !errors.Is(err, ErrDesktopTicket) {
				t.Fatalf("removed host accepted: %v", err)
			}
		}
	}
	// O221: a second network begins with a create that names it, grows by an admit, and
	// its name is renamed by a rename carrying the old network name and no key_id.
	if len(vector.Network2.Entries) != 3 {
		t.Fatal("unexpected network vector layout")
	}
	var work DesktopRoster
	for i, entry := range vector.Network2.Entries {
		work, err = work.Accept([]string{entry.Entry})
		if err != nil || work.Head() != entry.Head || len(work.Members()) != entry.Machines {
			t.Fatalf("network entry %d did not match server vector: %v", i+1, err)
		}
	}
	if work.ID() != vector.Network2.Roster {
		t.Fatal("the named network did not take its own id")
	}
	// The account view's networks array names every list, Default first.
	if len(vector.Networks) != 2 || vector.Networks[0].Name != "Default" || vector.Networks[1].Name != "Work" {
		t.Fatalf("networks vector differs from the document: %+v", vector.Networks)
	}
	for _, network := range vector.Networks {
		if network.ID != roster.ID() && network.ID != work.ID() {
			t.Fatalf("network %q names a list neither vector replayed", network.Name)
		}
	}
	// O222: a confirming joiner commits with the word pinned, signs the confirm
	// transcript with its install key, and every field the sum is built from is
	// in the view. The refused variants each name the one field that differs.
	confirmMember := DesktopMember{Install: vector.Confirm.Install, Control: vector.Confirm.Control}
	if got := DesktopJoinCommitConfirm(vector.Confirm.Install.KeyID, vector.Confirm.Control.KeyID, vector.Confirm.Nonce); got != vector.Confirm.Commit {
		t.Fatal("confirm commitment differs from server vector")
	}
	if got := DesktopJoinCommit(vector.Confirm.Install.KeyID, vector.Confirm.Control.KeyID, vector.Confirm.Nonce); got != vector.Confirm.CommitOld {
		t.Fatal("the old recipe no longer matches the vector's commit_old")
	}
	if got := DesktopJoinNumber(vector.Confirm.Roster, vector.Confirm.ByID, vector.Confirm.Install.KeyID, vector.Confirm.Control.KeyID, vector.Confirm.Challenge, vector.Confirm.Nonce); got != vector.Confirm.Number {
		t.Fatal("confirm check number differs from server vector")
	}
	sum := DesktopJoinConfirmSum(vector.Confirm.JoinID, vector.Confirm.Roster, vector.Confirm.Install.KeyID, vector.Confirm.Control.KeyID, vector.Confirm.ByID, vector.Confirm.Challenge, vector.Confirm.Nonce)
	if !DesktopJoinConfirmVerified(confirmMember, sum, vector.Confirm.Signature) {
		t.Fatal("the server's confirmation signature does not verify against the joiner's install key")
	}
	for _, refusal := range []struct {
		name string
		mut  func() ([]byte, string)
	}{
		{"changed_key", func() ([]byte, string) {
			mutated := confirmMember
			mutated.Install.KeyID = vector.Confirm.Control.KeyID
			return DesktopJoinConfirmSum(vector.Confirm.JoinID, vector.Confirm.Roster, mutated.Install.KeyID, mutated.Control.KeyID, vector.Confirm.ByID, vector.Confirm.Challenge, vector.Confirm.Nonce), vector.Confirm.Signature
		}},
		{"other_network", func() ([]byte, string) {
			return DesktopJoinConfirmSum(vector.Confirm.JoinID, work.ID(), vector.Confirm.Install.KeyID, vector.Confirm.Control.KeyID, vector.Confirm.ByID, vector.Confirm.Challenge, vector.Confirm.Nonce), vector.Confirm.Signature
		}},
		{"replayed_under", func() ([]byte, string) {
			return DesktopJoinConfirmSum(vector.Confirm.JoinID+"a1", vector.Confirm.Roster, vector.Confirm.Install.KeyID, vector.Confirm.Control.KeyID, vector.Confirm.ByID, vector.Confirm.Challenge, vector.Confirm.Nonce), vector.Confirm.Signature
		}},
	} {
		sum, mark := refusal.mut()
		if DesktopJoinConfirmVerified(confirmMember, sum, mark) {
			t.Fatalf("the %s variant verified when it must not", refusal.name)
		}
	}
}
