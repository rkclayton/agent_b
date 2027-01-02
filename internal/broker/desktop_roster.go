package broker

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	desktopRosterDomain = "agentb/desktop-roster/v1"
	desktopLinkDomain   = "agentb/desktop-link/v1"
	desktopMemberDomain = "agentb/desktop-member/v1"
	desktopEntryLimit   = 3000
	DesktopRosterLimit  = 256
)

var (
	ErrDesktopRosterEntry = errors.New("invalid desktop roster entry")
	ErrDesktopRosterFork  = errors.New("two signed desktop roster histories")
	ErrDesktopRosterMoved = errors.New("desktop roster changed")
	ErrDesktopTicket      = errors.New("invalid desktop link ticket")
)

type DesktopPublicIdentity struct {
	KeyID     string `json:"key_id"`
	Signing   string `json:"ed25519_public"`
	Agreement string `json:"x25519_public"`
}

func DesktopIdentity(identity Identity) DesktopPublicIdentity {
	return DesktopPublicIdentity{
		KeyID:     hexID(identity.KeyID()),
		Signing:   base64.RawURLEncoding.EncodeToString(identity.SigningPublic()),
		Agreement: base64.RawURLEncoding.EncodeToString(identity.AgreementPublic()),
	}
}

func (identity DesktopPublicIdentity) keys() (ed25519.PublicKey, []byte, bool) {
	signing, signingErr := base64.RawURLEncoding.Strict().DecodeString(identity.Signing)
	agreement, agreementErr := base64.RawURLEncoding.Strict().DecodeString(identity.Agreement)
	ok := signingErr == nil && agreementErr == nil && len(signing) == 32 && len(agreement) == 32 &&
		identity.KeyID == hexID(KeyIDFor(signing, agreement))
	return signing, agreement, ok
}

type DesktopMember struct {
	Install      DesktopPublicIdentity `json:"install"`
	Control      DesktopPublicIdentity `json:"control"`
	Name         string                `json:"name"`
	Kind         string                `json:"kind"`
	InstallProof string                `json:"install_proof"`
	ControlProof string                `json:"control_proof"`
}

func desktopDigest(parts ...string) [32]byte {
	return sha256.Sum256([]byte(strings.Join(parts, "\x00")))
}

func desktopSign(identity Identity, message []byte) string {
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(identity.SigningSeed), message))
}

func NewDesktopMember(install, control Identity, name, kind string) DesktopMember {
	member := DesktopMember{Install: DesktopIdentity(install), Control: DesktopIdentity(control), Name: name, Kind: kind}
	proof := desktopDigest(desktopMemberDomain, member.Install.KeyID, member.Control.KeyID)
	member.InstallProof = desktopSign(install, proof[:])
	member.ControlProof = desktopSign(control, proof[:])
	return member
}

func desktopVerify(public ed25519.PublicKey, message []byte, mark string) bool {
	signature, err := base64.RawURLEncoding.Strict().DecodeString(mark)
	return err == nil && len(public) == ed25519.PublicKeySize && ed25519.Verify(public, message, signature)
}

func validDesktopName(name string) bool {
	return name != "" && len(name) <= 96 && strings.TrimSpace(name) == name && utf8.ValidString(name) &&
		!strings.ContainsFunc(name, func(ch rune) bool { return unicode.IsControl(ch) || unicode.Is(unicode.Cf, ch) })
}

func (member DesktopMember) Phone() bool { return member.Kind == "android" || member.Kind == "ios" }

func (member DesktopMember) Valid() bool {
	install, _, installOK := member.Install.keys()
	control, _, controlOK := member.Control.keys()
	proof := desktopDigest(desktopMemberDomain, member.Install.KeyID, member.Control.KeyID)
	if member.Phone() {
		return installOK && member.Control == (DesktopPublicIdentity{}) && member.ControlProof == "" && validDesktopName(member.Name) && desktopVerify(install, proof[:], member.InstallProof)
	}
	return installOK && controlOK && member.Install.KeyID != member.Control.KeyID && validDesktopName(member.Name) &&
		(member.Kind == "windows" || member.Kind == "linux" || member.Kind == "macos") &&
		desktopVerify(install, proof[:], member.InstallProof) && desktopVerify(control, proof[:], member.ControlProof)
}

func DesktopJoinCommit(install, control, nonce string) string {
	digest := desktopDigest("agentb/desktop-commit/v1", install, control, nonce)
	return hexID(digest[:])
}

// DesktopJoinCommitConfirm is the commitment of a joining install that says it
// will confirm: the same promise as DesktopJoinCommit with the word confirm
// pinned, which is what stops a stripped field from changing the old way back.
func DesktopJoinCommitConfirm(install, control, nonce string) string {
	digest := desktopDigest("agentb/desktop-commit/v1", install, control, nonce, "confirm")
	return hexID(digest[:])
}

// DesktopJoinConfirmSum is the transcript both ends compare under the check
// number, bound to this join and this network: the join id, the roster id, the
// joiner's two key ids, the approver's install key id, and both nonces.
func DesktopJoinConfirmSum(joinID, roster, installKey, controlKey, approverKey, approverNonce, joinNonce string) []byte {
	digest := desktopDigest("agentb/desktop-join-confirm/v1", joinID, roster, installKey, controlKey, approverKey, approverNonce, joinNonce)
	return digest[:]
}

// DesktopJoinConfirm signs that transcript with the joining install's key.
func DesktopJoinConfirm(identity Identity, sum []byte) string {
	return desktopSign(identity, sum)
}

// DesktopJoinConfirmVerified checks a confirmation against the joiner's own
// install public key from the join view. A signature that fails is no
// confirmation, whatever the account service says.
func DesktopJoinConfirmVerified(member DesktopMember, sum []byte, mark string) bool {
	public, _, ok := member.Install.keys()
	return ok && desktopVerify(public, sum, mark)
}

func DesktopJoinNumber(roster, approver, install, control, approverNonce, joinNonce string) string {
	digest := desktopDigest("agentb/desktop-check/v1", roster, approver, install, control, approverNonce, joinNonce)
	return fmt.Sprintf("%06d", binary.BigEndian.Uint64(digest[:8])%1_000_000)
}

func ValidDesktopNonce(nonce string) bool {
	value, err := base64.RawURLEncoding.Strict().DecodeString(nonce)
	return err == nil && len(value) == 32
}

type DesktopEntry struct {
	KeepAccount bool           `json:"keep_account,omitempty"`
	Via         string         `json:"via,omitempty"`
	Version     int            `json:"v"`
	Type        string         `json:"type"`
	Roster      string         `json:"roster,omitempty"`
	Seq         int            `json:"seq"`
	Prev        string         `json:"prev,omitempty"`
	By          string         `json:"by"`
	At          string         `json:"at"`
	Member      *DesktopMember `json:"member,omitempty"`
	KeyID       string         `json:"key_id,omitempty"`
	Name        string         `json:"name,omitempty"`
	Network     string         `json:"network,omitempty"` // O221: in create, the network this list starts; in rename without a key_id, the old network name being renamed
}

// validDesktopNetworkName is the document's rule for a network name: 1 to 40
// characters, nothing trimmed away, no control or format characters.
func validDesktopNetworkName(name string) bool {
	return utf8.RuneCountInString(name) >= 1 && utf8.RuneCountInString(name) <= 40 && strings.TrimSpace(name) == name && utf8.ValidString(name) &&
		!strings.ContainsFunc(name, func(ch rune) bool { return unicode.IsControl(ch) || unicode.Is(unicode.Cf, ch) })
}

type DesktopRoster struct {
	id, head string
	entries  []string
	members  map[string]DesktopMember
}

func (r DesktopRoster) ID() string                        { return r.id }
func (r DesktopRoster) Head() string                      { return r.head }
func (r DesktopRoster) Sequence() int                     { return len(r.entries) }
func (r DesktopRoster) Entries() []string                 { return slices.Clone(r.entries) }
func (r DesktopRoster) Members() map[string]DesktopMember { return maps.Clone(r.members) }

// A legacy self-removal without a signed decision is ambiguous on replay.
func (r DesktopRoster) ReplayEntries(after int) ([]string, error) {
	if after < 0 || after > r.Sequence() {
		return nil, ErrDesktopRosterEntry
	}
	pending := r.entries[after:]
	for _, sealed := range pending {
		raw, _, _ := splitDesktopSigned(sealed)
		entry, _ := readDesktopEntry(raw)
		if entry.Type == "remove" && entry.KeyID == entry.By && !entry.KeepAccount {
			return nil, errors.New("the broker's restored list needs the account decision for a self-removal")
		}
	}
	return slices.Clone(pending), nil
}

func (r DesktopRoster) version(entry DesktopEntry) int {
	if entry.Member != nil && entry.Member.Phone() {
		return 2
	}
	for _, m := range r.members {
		if m.Phone() {
			return 2
		}
	}
	return 1
}

func (r DesktopRoster) Sign(identity Identity, entry DesktopEntry, now time.Time) (string, error) {
	entry.Version, entry.Seq, entry.Roster, entry.Prev = r.version(entry), r.Sequence()+1, r.id, r.head
	if entry.Version == 2 && entry.Type == "admit" {
		entry.Via = "join"
	}
	entry.By, entry.At = hexID(identity.KeyID()), now.UTC().Format("2006-01-02T15:04:05Z")
	body, err := json.Marshal(entry)
	if err != nil {
		return "", err
	}
	sealed := base64.RawURLEncoding.EncodeToString(body) + "." + desktopSign(identity, desktopSignedBytes(desktopRosterDomain, body))
	_, _, err = r.append(sealed)
	return sealed, err
}

func desktopSignedBytes(domain string, body []byte) []byte {
	return append(append([]byte(domain), 0), body...)
}

func splitDesktopSigned(sealed string) ([]byte, string, bool) {
	if len(sealed) > desktopEntryLimit {
		return nil, "", false
	}
	body, mark, found := strings.Cut(sealed, ".")
	raw, err := base64.RawURLEncoding.Strict().DecodeString(body)
	return raw, mark, found && err == nil && utf8.Valid(raw)
}

// desktopFields rejects duplicates instead of allowing the decoder to silently
// overwrite a signed field. It checks the exact case-sensitive wire names.
func desktopFields(raw []byte, names ...string) (map[string]json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage, len(names))
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok || !slices.Contains(names, name) || fields[name] != nil {
			return nil, false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return nil, false
		}
		fields[name] = value
	}
	end, err := decoder.Token()
	_, trailer := decoder.Token()
	return fields, err == nil && end == json.Delim('}') && trailer == io.EOF && len(fields) == len(names)
}

func readDesktopEntry(raw []byte) (DesktopEntry, bool) {
	var entry DesktopEntry
	if json.Unmarshal(raw, &entry) != nil {
		return entry, false
	}
	fields := []string{"v", "type", "seq", "by", "at"}
	switch entry.Type {
	case "create":
		fields = append(fields, "member")
		if entry.Network != "" {
			fields = append(fields, "network")
		}
	case "admit":
		fields = append(fields, "roster", "prev", "member")
		if entry.Version == 2 {
			if entry.Via != "join" && entry.Via != "scan" && entry.Via != "pairing" {
				return entry, false
			}
			fields = append(fields, "via")
		}
	case "rename":
		fields = append(fields, "roster", "prev")
		if entry.Network != "" && entry.KeyID == "" {
			// O221: a network rename carries the old name in network and the
			// new name in name, with no key_id. A member rename carries the
			// key_id and the new name, with no network.
			fields = append(fields, "name", "network")
		} else {
			fields = append(fields, "key_id", "name")
		}
	case "remove":
		fields = append(fields, "roster", "prev", "key_id")
		if entry.KeepAccount && entry.By == entry.KeyID {
			fields = append(fields, "keep_account")
		}
	default:
		return entry, false
	}
	object, ok := desktopFields(raw, fields...)
	if !ok {
		return entry, false
	}
	if _, err := time.Parse("2006-01-02T15:04:05Z", entry.At); err != nil || len(entry.At) != len("2006-01-02T15:04:05Z") {
		return entry, false
	}
	if entry.Member != nil {
		keys := []string{"install"}
		names := []string{"install", "name", "kind", "install_proof"}
		if !entry.Member.Phone() {
			keys = append(keys, "control")
			names = append(names, "control", "control_proof")
		} else if entry.Type == "create" {
			return entry, false
		}
		member, valid := desktopFields(object["member"], names...)
		if !valid {
			return entry, false
		}
		for _, key := range keys {
			if _, valid := desktopFields(member[key], "key_id", "ed25519_public", "x25519_public"); !valid {
				return entry, false
			}
		}
	}
	return entry, true
}

func (r DesktopRoster) append(sealed string) (DesktopRoster, DesktopEntry, error) {
	raw, mark, ok := splitDesktopSigned(sealed)
	entry, valid := readDesktopEntry(raw)
	if !ok || !valid || entry.Version != r.version(entry) {
		return r, entry, ErrDesktopRosterEntry
	}
	if entry.Seq != r.Sequence()+1 || entry.Roster != r.id || entry.Prev != r.head ||
		(entry.Type == "create") != (r.Sequence() == 0) {
		return r, entry, ErrDesktopRosterMoved
	}
	author, known := r.members[entry.By]
	if entry.Type == "create" {
		author, known = *entry.Member, entry.Member.Install.KeyID == entry.By
	}
	public, _, valid := author.Install.keys()
	if !known || !valid || !desktopVerify(public, desktopSignedBytes(desktopRosterDomain, raw), mark) {
		return r, entry, ErrDesktopRosterEntry
	}
	if entry.Seq > DesktopRosterLimit || entry.Seq > 240 && entry.Type != "remove" {
		return r, entry, ErrDesktopRosterEntry
	}

	target, exists := r.members[entry.KeyID]
	next := maps.Clone(r.members)
	if next == nil {
		next = make(map[string]DesktopMember)
	}
	switch entry.Type {
	case "create", "admit":
		member := *entry.Member
		if len(next) >= 16 || !member.Valid() {
			return r, entry, ErrDesktopRosterEntry
		}
		if entry.Network != "" && !validDesktopNetworkName(entry.Network) {
			return r, entry, ErrDesktopRosterEntry
		}
		for _, existing := range next {
			if existing.Install.KeyID == member.Install.KeyID || existing.Control.KeyID == member.Install.KeyID ||
				existing.Install.KeyID == member.Control.KeyID || member.Control.KeyID != "" && existing.Control.KeyID == member.Control.KeyID ||
				strings.EqualFold(existing.Name, member.Name) {
				return r, entry, ErrDesktopRosterEntry
			}
		}
		next[member.Install.KeyID] = member
	case "rename":
		if entry.Network != "" && entry.KeyID == "" {
			// O221: a network rename changes the name on the account only; no
			// member is renamed and the list keeps its id.
			if !validDesktopNetworkName(entry.Name) {
				return r, entry, ErrDesktopRosterEntry
			}
			break
		}
		if !exists || !validDesktopName(entry.Name) {
			return r, entry, ErrDesktopRosterEntry
		}
		for id, existing := range next {
			if id != entry.KeyID && strings.EqualFold(existing.Name, entry.Name) {
				return r, entry, ErrDesktopRosterEntry
			}
		}
		target.Name = entry.Name
		next[entry.KeyID] = target
	case "remove":
		if !exists {
			return r, entry, ErrDesktopRosterEntry
		}
		delete(next, entry.KeyID)
	}

	sum := sha256.Sum256(raw)
	head := hexID(sum[:])
	id := r.id
	if id == "" {
		id = head
	}
	return DesktopRoster{id: id, head: head, entries: append(r.Entries(), sealed), members: next}, entry, nil
}

// Accept checks an entire consecutive page before returning the extended list.
// A caller must pin the first entry locally or use AcceptDesktopAdmission.
func (r DesktopRoster) Accept(entries []string) (DesktopRoster, error) {
	if len(entries) > DesktopRosterLimit-r.Sequence() {
		return r, ErrDesktopRosterEntry
	}
	next := r
	for _, sealed := range entries {
		var err error
		next, _, err = next.append(sealed)
		if err != nil {
			return r, err
		}
	}
	return next, nil
}

// Compare verifies an overlapping entry against its original prefix. A bad
// signature is an invalid response, while two valid entries are a fork.
func (r DesktopRoster) Compare(seq int, sealed string) error {
	if seq < 1 || seq > r.Sequence() {
		return ErrDesktopRosterEntry
	}
	return r.ComparePage(seq-1, []string{sealed})
}

// ComparePage checks a consecutive overlapping page. Prefix reconstruction and
// signature verification are shared across entries on the page.
func (r DesktopRoster) ComparePage(after int, entries []string) error {
	if after < 0 || after > r.Sequence() || len(entries) > r.Sequence()-after {
		return ErrDesktopRosterEntry
	}
	prefix, err := (DesktopRoster{}).Accept(r.entries[:after])
	if err != nil {
		return err
	}
	for i, sealed := range entries {
		knownRaw, _, _ := splitDesktopSigned(r.entries[after+i])
		other, _, err := prefix.append(sealed)
		if err != nil {
			return err
		}
		knownHash := sha256.Sum256(knownRaw)
		if other.Head() != hexID(knownHash[:]) {
			if after+i == 0 {
				return ErrDesktopRosterMoved
			}
			return ErrDesktopRosterFork
		}
		prefix = other
	}
	return nil
}

// AcceptDesktopAdmission is for the joiner after confirmation on its screen.
// The expected list ID and signer come from the compared check number.
func AcceptDesktopAdmission(entries []string, confirmedRoster, approver string, install, control DesktopPublicIdentity) (DesktopRoster, error) {
	roster, err := (DesktopRoster{}).Accept(entries)
	if err != nil || roster.id == "" || roster.id != confirmedRoster {
		return DesktopRoster{}, ErrDesktopRosterEntry
	}
	member, admitted := roster.members[install.KeyID]
	if !admitted || member.Install != install || member.Control != control {
		return DesktopRoster{}, ErrDesktopRosterEntry
	}
	admitted = false
	for _, sealed := range entries {
		raw, _, _ := splitDesktopSigned(sealed)
		entry, _ := readDesktopEntry(raw)
		if entry.Type == "admit" && entry.Member.Install == install && entry.Member.Control == control {
			admitted = entry.By == approver
		}
	}
	if !admitted {
		return DesktopRoster{}, ErrDesktopRosterEntry
	}
	return roster, nil
}

type DesktopLinkTicket struct {
	Version int       `json:"v"`
	KID     string    `json:"kid"`
	Pairing string    `json:"pairing_id"`
	Roster  string    `json:"roster"`
	Host    string    `json:"host_key_id"`
	Opener  string    `json:"opener_key_id"`
	Control string    `json:"control_key_id"`
	Issued  time.Time `json:"issued_at"`
	Expires time.Time `json:"expires_at"`
}

// DesktopPairing checks a ticket against the locally trusted roster. It returns
// peer keys exclusively from that roster for the existing Noise transport.
func (r DesktopRoster) DesktopPairing(ticket, own, serverKey string, now time.Time) (DesktopLinkTicket, Pairing, error) {
	var link DesktopLinkTicket
	raw, mark, ok := splitDesktopSigned(ticket)
	if !ok || !desktopVerify(ticketKey(serverKey), desktopSignedBytes(desktopLinkDomain, raw), mark) {
		return link, Pairing{}, ErrDesktopTicket
	}
	// The signing key is pinned. The signed kid is an opaque server label.
	if _, ok := desktopFields(raw, "v", "kid", "pairing_id", "roster", "host_key_id", "opener_key_id", "control_key_id", "issued_at", "expires_at"); !ok ||
		json.Unmarshal(raw, &link) != nil || link.Version != 1 || link.KID == "" {
		return link, Pairing{}, ErrDesktopTicket
	}
	pairID, err := hex.DecodeString(link.Pairing)
	if err != nil || len(pairID) != 16 || hexID(pairID) != link.Pairing || link.Issued.IsZero() || link.Expires.Sub(link.Issued) != 7*24*time.Hour ||
		now.Before(link.Issued.Add(-ticketClockSlack)) || !now.Before(link.Expires) {
		return link, Pairing{}, ErrDesktopTicket
	}
	host, hostKnown := r.members[link.Host]
	opener, openerKnown := r.members[link.Opener]
	if r.id == "" || link.Roster != r.id || !hostKnown || !openerKnown || host.Phone() || opener.Phone() || link.Host == link.Opener ||
		opener.Control.KeyID != link.Control || own != link.Host && own != link.Opener {
		return link, Pairing{}, ErrDesktopTicket
	}
	peer := host.Install
	if own == link.Host {
		peer = opener.Control
	}
	keyID, _ := hex.DecodeString(peer.KeyID)
	signing, agreement, _ := peer.keys()
	return link, Pairing{AccountLinked: true, PairingID: pairID, DeviceKeyID: keyID, DeviceSigning: signing, DeviceAgreement: agreement}, nil
}
