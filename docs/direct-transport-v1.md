# Direct paired transport — `agentb-direct-v1`

Version 1, revision 10 (block 751, 2026-12-29) records the broker's receive-time
window and its refusal diagnostics from v0.25.135 and v0.25.136 (§ 4.2).

Version 1, revision 9 (item 3ct, 2026-12-22) puts the LAN route first (§ 13), keeps the relay for a paid plan (§ 7) and pauses a device whose plan token has expired (§ 14).

Version 1, revision 7 (item 35l, 2026-12-16) defines the two-destination NAT observation in § 5 and adds its optional class to the sealed gathering and end messages.

Version 1, revision 8 (item 362) preserves application delivery over the held relay after a direct route is lost (§ 8).

Version 1, revision 6 (item 35q, 2026-12-08): § 8 says that a pinned route also ends when the broker reports the other end gone or connected again, and that neither that nor a lost route closes the broker connection. Revision 5 (item 35s, 2026-12-08): each end states in its `caps` the largest session-channel message it accepts, `max-message-<bytes>` (§ 3), and a sender never puts a larger message on the route (§ 11); an end that states nothing is taken as accepting 262,144 bytes. Nothing else changes, and a revision-4 end interoperates. Revision 4 (item 352, 2026-12-07): decisions D9 and D10 are DECIDED by the operator on 2026-12-06 — the relay kind list, the error word, the route words, the failure owners and the user sentences stand as written, the PROPOSAL marks are gone from § 7.1 and § 9, and § 7.1 gives the error's status and says a waiting unit starts by itself. Revision 3 (item 34d check 7, 2026-12-06): the vectors' refusal expectations name the broker frame `DIRECT_REFUSED` and its `reason` (they read "ERROR direct_stale" and "ERROR direct_replay", which no table row names; the server followed the table). Revision 2 (item 34t, 2026-12-06): the five signaling frames are renumbered `0x50`–`0x54` because the first text gave them `0x30`–`0x34`, and `0x30`/`0x31` are protocol v1's live `REVOKE`/`REVOKED`; § 7.1 says where the route a user sees comes from; § 9.1 gives the telemetry `client` form; § 5 names the STUN service as new public host work. Nothing was built against revision 1. Status: the contract the PC, the broker and both phone clients build against for item
34d. The vectors are [`direct-transport-v1-vectors.json`](direct-transport-v1-vectors.json). Where
this document and an order differ, this document wins. The decisions it makes that item 34d left
open are listed at the end; the ones that waited for the operator are marked DECIDED there.

Terms: the **agent** is the PC, the **device** is the phone, the **broker** is the server. "Relay"
means today's path: ciphertext frames through the broker, as in the server repository's
`docs/protocol-v1.md`. "Direct route" means a path between the agent and the device that the
broker does not carry. Every byte string below is raw bytes unless it is named hex or base64url;
`||` is concatenation; `SHA256`, `HKDF-SHA-256`, Ed25519 and ChaCha20-Poly1305 are the standard
functions; `uint64be(n)` is eight big-endian bytes.

## 1 What does not change

- Pairing, identities, key ids, broker authentication, `PEER_QUERY`/`PEER`, push and revocation are
  exactly protocol v1.
- The end-to-end session is the protocol-v1 Noise session, with its prologue, signatures,
  `session_id`, `CIPHERTEXT`, `ACK`, counters, epochs and rekey. On a direct route the same frames
  travel on the direct channel instead of through the broker. Nothing inside them changes.
- The application layer is `agentb-app-message-v1` ([`app-message-v1.md`](app-message-v1.md)),
  with its request ids, its once-per-pairing response window, `chat.open` with `have`, and `resync`.
- Delivery is at-least-once with deduplication by `message_id`, as in protocol v1.

## 2 Order of a connection

The order is LAN, direct, relay. A device that knows the PC's LAN address tries it first (section 13)
and starts the broker a quarter of a second behind it; the first that is ready carries the session,
so a dead LAN address delays nothing. A session on the LAN skips the steps below. Otherwise:

1. The end connects to the broker and authenticates, as today.
2. The agent opens a relay session (protocol-v1 Noise handshake through the broker), as today.
3. When both ends support `dc-v1` (section 3), the agent starts ONE direct setup (section 4). It
   has a budget of 5 seconds, counted from its `DIRECT_OFFER`.
4. Application units wait until a route is selected. The route is direct if the setup reaches
   `route_pinned` within the budget; otherwise it is the relay.
5. The selected route is pinned for the life of this transport session. No unit moves between
   routes inside one session.
6. A new transport session (reconnect, network change, route lost, or a resume after the device
   ended its session) repeats steps 2 to 5.

A transport session ends when the device ends it. A device whose app is suspended sends nothing,
and it may keep one transport session across a short background and reuse it on return; the PC
then sees no new session. A direct route lasts at most one transport session: every network change,
and a resume after the device ended its session, starts again from step 1 or step 2.

## 3 Version and capability negotiation

`DIRECT_OFFER` and `DIRECT_ANSWER` carry `version` (integer, this document is `1`) and `caps`, an
array of fixed words:

| Word | Meaning |
| --- | --- |
| `dc-v1` | direct route as this document defines it |
| `keepalive-15` | sends a direct keepalive every 15 seconds (section 8) |
| `relay-fallback` | accepts a fresh relay Noise handshake after direct loss and moves retained units across it (§ 8). The device advertises this in `direct.hello`. |
| `lan` | in `direct.hello` only: the device keeps the PC's LAN addresses (section 13) |
| `max-message-<n>` | `<n>`, in decimal ASCII digits, is the largest session-channel message this end accepts (section 11; revision 5) |

`max-message-<n>` travels in `caps` because an end that does not know a word keeps it as it is:
the body's canonical JSON, and so its signature (section 4.4), is unchanged for an end from before
revision 5. An end sends the word once in its offer or answer. A receiver reads the first such
word: a value below 65,536 is taken as 65,536 (SCTP's default, which every WebRTC stack accepts),
a value above 8,388,614 as 8,388,614, and a missing or unreadable value as **262,144**. An end's
signaling carries nothing that tells a client from before item 35k from a later one, so the
unstated limit is the smallest any released client is known to accept beyond the old default.

An offer whose `version` the answerer does not support, or whose `caps` lacks `dc-v1`, ends the
attempt with class `version_mismatch`. A device that predates this document never receives a
`DIRECT_OFFER`: the agent sends one only after the device's relay session has sent the app unit
`{"v":1,"kind":"direct.hello","version":1,"caps":[...]}` upstream. An agent that predates this
document ignores that unit, as app-message v1 already requires for an unknown kind, and the session
stays on the relay.

## 4 Signaling through the broker

### 4.1 Frames

Five new broker frame types, all JSON payloads under protocol v1's frame header and limits. Their numbers are used by no protocol v1 frame (in use today: `0x01`–`0x09`, `0x10`–`0x14`, `0x18`–`0x1b`, `0x20`–`0x28`, `0x30`, `0x31`, `0x40`, `0x41`, `0x7f`); a test in this repository keeps it so:

| Hex | Name | Sender | Body (sealed, section 4.3) |
| ---: | --- | --- | --- |
| `50` | `DIRECT_OFFER` | agent | offer |
| `51` | `DIRECT_ANSWER` | device | answer |
| `52` | `DIRECT_CANDIDATE` | either | one ICE candidate |
| `53` | `DIRECT_END` | either | a gathering observation or why this end stopped the attempt |
| `54` | `DIRECT_REFUSED` | broker | none; carries `pairing_id`, `attempt_id`, `reason` in clear |

Every frame from an endpoint is exactly:

```
{"pairing_id":"<32 hex>","attempt_id":"<32 hex>","sender_key_id":"<32 hex>",
 "recipient_key_id":"<32 hex>","seq":<uint>,"expires_at":<unix ms>,"body":"<base64url>"}
```

`attempt_id` is 16 fresh random bytes per setup attempt. `seq` starts at 0 for each sender in each
attempt and increases by one per frame. `expires_at` is the sender's clock plus 30,000 ms for an
offer and the offer's `expires_at` for every later frame of that attempt.

### 4.2 What the broker carries, checks and keeps

The broker forwards an endpoint's `DIRECT_*` frame unchanged to the other endpoint of the same
active pairing, and only while both endpoints are authenticated. It checks, in this order, and
refuses with `DIRECT_REFUSED` (nonfatal; the frame is not forwarded):

| Check | `reason` |
| --- | --- |
| sender is an endpoint of `pairing_id` and the pairing is active | existing fatal `not_paired` path, not `DIRECT_REFUSED` |
| recipient is the other endpoint and is connected | `peer_absent` |
| a `DIRECT_OFFER`'s `attempt_id` has not been seen for this pairing in the last 10 minutes | `direct_replay` |
| frames for a known attempt arrive within 30 seconds of the offer's arrival at the broker, from broker v0.25.135 | `direct_stale` |
| at most 4 offers per pairing per minute | `direct_rate` |
| at most 40 frames per sender per attempt | `direct_rate` |
| `body` decodes to at most 4,096 bytes | `direct_size` |

Older brokers check that `expires_at` is ahead of the broker clock by at most 60,000 ms.
Newer brokers forward the original timestamp for endpoints. From v0.25.136 the
`direct_stale` response also carries `clock` and signed `clock_skew_s`
for diagnostics. Released clients ignore the extra fields.

The broker keeps, per pairing, the attempt ids of the last 10 minutes and nothing else: no body,
no candidate, no address beyond the network metadata it already sees. Signaling frames do not
count against the relay's payload rate or daily allowance; they count against the limits above.
The broker never learns or records whether a direct route was selected, and it never reduces relay
accounting because an end says it is direct: an end on a direct route simply sends no
`CIPHERTEXT` through the broker.

### 4.3 The sealed body

The body is sealed end to end under the relay session, so the broker cannot read candidates.

```
signal_key = HKDF-SHA-256(ikm = h, salt = SHA256("agentb-direct-v1" || pairing_id[16] || attempt_id[16]),
                          info = "agentb-direct-signal-v1", L = 32)
nonce      = direction[1] || 0x00 0x00 0x00 || uint64be(seq)
aad        = the frame's header as canonical JSON (below)
body       = base64url( ChaCha20-Poly1305(signal_key, nonce, aad, plaintext) )
```

`h` is the relay session's Noise channel binding (protocol v1). `direction` is `0x01` agent to
device and `0x02` device to agent. The canonical header is the six header fields in the order
`pairing_id, attempt_id, sender_key_id, recipient_key_id, seq, expires_at`, no whitespace, numbers
as JSON integers. The plaintext is canonical JSON with the key order below. A body that does not
open is discarded and ends the attempt with `proof_rejected`.

| Body | Keys, in this order |
| --- | --- |
| offer, answer | `type` (`offer` or `answer`), `version`, `caps`, `ice_ufrag`, `ice_pwd`, `dtls_fingerprint`, `signature` |
| candidate | `type` (`candidate`), `candidate` (one RFC 8839 `candidate` attribute value, without `a=`) |
| end | `type` (`end`), `stage`, `class` (section 9 words), optional `nat` (section 5 words) |

### 4.4 Proofs that bind a setup to one pairing and one attempt

The offer and the answer are each signed by the sender's Ed25519 identity key:

```
proof_input = SHA256("agentb-direct-<kind>-v1" || 0x01 || pairing_id[16] || session_id[16] ||
                     attempt_id[16] || sender_key_id[16] || recipient_key_id[16] ||
                     uint64be(expires_at) || SHA256(body_without_signature))
signature   = base64url( Ed25519.sign(sender_identity_key, proof_input) )
```

`<kind>` is `offer` or `answer`. `body_without_signature` is the canonical body JSON with the
`signature` key left out. The recipient verifies against the identity key it was paired with, and
rejects (class `proof_rejected`): a signature that does not verify; a `session_id` other than its
current relay session's; an `attempt_id` it has seen in this relay session; an answer whose
`attempt_id` is not its current offer's. It also rejects an elapsed `expires_at` as
`peer_timeout`. Because the signature
covers the DTLS fingerprint, the DTLS handshake on the direct route is bound to this pairing and
this attempt: an end aborts a DTLS connection whose peer certificate fingerprint differs from the
signed one.

## 5 Candidate exchange

Each end gathers UDP host and server-reflexive candidates. Server-reflexive candidates come from
the broker's public name on UDP 3478. The broker's ciphertext path supplies the relay. An end
trickles each candidate in its own `DIRECT_CANDIDATE`, up to 16 per attempt.

During gathering, an independent diagnostic sends one STUN Binding request to each of UDP ports
3478 and 3479 at the same public name, using one local UDP socket for both requests. The diagnostic
accepts replies only from the queried endpoints with the corresponding transaction IDs. Both replies
serve only this observation. Gathering keeps its existing deadline and proceeds without waiting for
the diagnostic. The fixed reporting vocabulary describes the mapping observed across those two
destinations. A complete RFC 5780 address-versus-port classification also uses a different destination
IP. [RFC 5780](https://datatracker.ietf.org/doc/html/rfc5780#section-4.3).

| `nat` | Observation |
| --- | --- |
| `none` | Both replies give the socket's own local IP and port. |
| `endpoint_independent` | Both replies give the same other mapping. |
| `address_dependent` | Both reply and give different mappings. |
| `unknown` | A usable reply from either destination is missing. |

An end may include its known class in a nonterminal `end` body with `stage` `gathering` and `class`
`none`. It sends this once when gathering is complete and the observation is available. Terminal
end bodies may include the same field. Omission and unrecognized values mean `unknown`. Revision 6
receivers already ignore nonterminal gathering messages and optional fields in end bodies.

Candidates and addresses never enter telemetry, a log line or a report. A log may record the count
of each candidate type.

## 6 Route selection and pinning

The direct channel is a WebRTC data channel: ICE (RFC 8445) for the path, DTLS 1.2 or later for the
transport keys, SCTP over DTLS (RFC 8831) for one reliable, ordered channel labelled `agentb-v1`.
The agent is the ICE controlling agent and the DTLS client.

When the channel opens, the agent runs a NEW protocol-v1 Noise session on it, with a fresh
`handshake_id` and fresh ephemerals, sending the same `SESSION_INIT` through `SESSION_READY` frames
on the channel instead of through the broker. When `SESSION_READY` decrypts, the route is selected
and pinned, and the setup's stage is `route_pinned`. From then until the transport session ends:

- every `CIPHERTEXT` and `ACK` of this pairing travels on the direct channel, and none through the
  broker;
- the agent closes the relay session as soon as the direct session is ready; a relay session is
  opened again only by a new transport session that falls back (section 7);
- the broker connection stays open for its heartbeat, revocation, status and signaling.

## 7 Fallback to the relay

The relay needs a paid plan (operator, 2026-12-22: "RELAY is only for pro"). A device whose plan
token says `free` ends its link when no direct route opened, and shows one line: "The PC can't be
reached from this network, and the relay needs Pro". Two rules come before that end. The local
network and the direct attempt have both ended; while either is still being tried the state is
"connecting" and no route is told. And the device has asked the server for its plan again: a held
`free` token never decides by itself, a `paid` answer keeps the relay at once, and a server that
cannot be asked refuses nothing. The app shows the line in the chat's state area, never as a popup
that blocks it, and clears it when a route comes up. The relay session that carries the signaling
is opened on every plan. Until the route is decided, at most the setup budget, a unit can cross it.
A device with no plan token is not limited by this end; the broker keeps its own limits.

An attempt that has not reached `route_pinned` 5 seconds after its `DIRECT_OFFER`, or that ends at
any stage with a failure class, selects the relay for this transport session. The end that stops
the attempt sends `DIRECT_END` with the stage and the class, if its broker connection is up. The
relay session from step 2 carries the application traffic. No second attempt is made in the same
transport session.

### 7.1 The relay as a limited fallback (decision D9)

The route is known per transport session, and every chat on that session is on that route. The
sending client decides what it sends on the relay; the broker carries ciphertext and cannot tell one
kind from another, so the kind list below is the SENDING CLIENT's duty.

| On the relay | App-message kinds |
| --- | --- |
| Carried | `snapshot`, `patch`, `event`, `response` to a carried request; upstream `message`, `stop`, `approve`, `state`, `resync`, `chat.open`, `chat.history`, `chat.list.page`, `chat.create`, `chat.move`, `chat.rename`, `chat.delete`, `chat.close`, `chat.reopen`, `chat.archive`, `chat.unarchive`, `chat.archived`, `chat.search`, `tool`, `model.start`, `model.stop`, `direct.hello`, `phone.access`, `phone.setting.set`, `phone.folder.list`, `files.list` |
| Waits for a direct route | `chat.attachment.upload`, `chat.file`, `part`, `chat.mirror`, `chat.mirror.since`, `chat.mirror.take`, `skill.author`, `chat.delete.all`, `phone.file.pull`, `phone.file.send`, `screen.look`, `capture.review.photo`, `file.get` |

A kind that waits is not sent on the relay. Its request is answered locally with the app-message
error word `direct_route_required`, and the client says so where the action was taken. A request
of a waiting kind that arrives on the relay anyway is not executed: the receiving end answers it
`{"v":1,"kind":"response","id":"<its id>","status":409,"body":{"error":"direct_route_required"}}`.
For `phone.file.pull` and `phone.file.send`, the receiving end answers status 202 with
`{"state":"waiting_for_direct","message":"waiting for a direct route"}` and leaves the file operation pending.
A unit that waits is kept, in the order sent and within a bound, and starts by itself when a direct
route is pinned, in that transport session or a later one; the user does not ask twice. The shared
client (`pkg/brokerclient`) does this for the device: a send of a waiting kind on the relay returns
the error `direct_route_required` with a delivery handle that ends when the unit is delivered.

Deferred, not built: some accounts (administrators, for example) may later be allowed files on the
relay (operator, 2026-12-06: "we will asses it for later use over relay - perhaps a few accts can
(admins ect)"). Nothing in any client or the broker checks an account for it. The list is
set from sizes measured on 2026-12-05 across 342 retained journals on one PC: chat text, approvals,
stops and state are under 35 KB a unit at the 99th percentile; the waiting kinds are the bulk
transfers (an attachment or a delivered file up to the 8 MiB unit, split parts, whole-journal
mirrors). `chat.delete.all` waits because it is destructive and rare, not for its size.

The broker limits bytes and rate per pairing on the relay and reports the pairing's relay standing,
one of `ok`, `slowed`, `over_allowance`, `blocked`, through the server repository's status answer.
Every client shows which route a chat is on, and says so when the chat has fallen back to the relay. The route shown comes from the client's own state: each end knows which route its transport session pinned (section 6). The broker never learns the route (section 4.2), so the server's status answer never reports `direct`; it reports the relay standing only.
On a direct route a client sends no payload through the relay at all.

## 8 Keepalives

Each end of a direct route sends its own keepalive every 15 seconds on the direct channel,
independently of the other end and of chat traffic: a zero-length SCTP message on stream 1 of the
channel's association (stream 0 carries the session frames). A keepalive carries no content and is
not chat activity. 15 seconds is below the shortest common carrier UDP mapping timeout (about 30
seconds), so the route's NAT mapping stays open on cellular.

The route is LOST when nothing — keepalive or frame — has arrived on it for 45 seconds, three
intervals. When the relay is healthy, the client carries on with the current application session
using the relay handshake and replay below. A full relay reconnection still resumes with
`chat.open`, its `have` cursor and the request IDs already used.

A pinned route also ends when the broker's `PEER` reports the other end gone or connected again:
the route belonged to the connection that went. The agent closes the channel, and its next
handshake goes through the broker on the same broker connection. Neither this nor a lost route
closes the broker connection (revision 6, item 35q).

Each end ALSO keeps its broker connection's existing heartbeat (`PING` every 30 seconds, closed
after 90 seconds silent) for the whole direct session: revocation, status, signaling and fallback
need it. The two keepalives are separate: the direct one never passes through the broker.

| Direct route | Broker connection | What the end does |
| --- | --- | --- |
| healthy | lost | keep the direct route; reconnect to the broker with the existing backoff; if it has not re-authenticated with an active pairing within 120 seconds, close the direct route (section 10) |
| lost | healthy | close the direct channel only. Keep both authenticated relay connections and the application delivery session. Run a fresh Noise handshake on the relay and replay unacknowledged relay-sized units in their send order with their original message IDs. A receiver acknowledges a repeated ID once more and delivers it to the application at most once. Then offer a new direct route through the existing signaling path. |
| lost | lost | reconnect to the broker; then section 2 |

The agent initiates the relay handshake. A device can switch after its own loss timer or after verifying the agent's `SESSION_INIT` received through the held relay. The broker validates the relay session ID and counter, so direct-channel ciphertext is always resealed with the new relay keys. Until the relay keys are installed, retain sends locally. Replay precedes new sends. Units reserved for direct remain held. A peer that omits `relay-fallback` uses the previous recovery path. The local route-loss record names `fell_back=relay` and seconds silent. Shared `direct.attempt` carries the existing `route_lost` class and the silence duration in `ms`.

## 9 Stages and failure classes

Every attempt ends at one stage, in this order:

`eligible` → `offered` → `answered` → `gathering` → `checking` → `connecting` (DTLS and SCTP) →
`session` (Noise on the channel) → `route_pinned`.

A failure has exactly one class from this fixed list. The table says which end decides it and
whose it is to fix: OURS (a defect or gap in the product, the broker or this contract) or the
USER's alone (something on his network or device that no change of ours can adjust). A class
that could be either is ours until telemetry shows otherwise.

| Class | Decided by | Owner | User sentence (D10) |
| --- | --- | --- | --- |
| `no_candidates` | the end that cannot initialize or gather candidates. Lack of an active network interface is the case reported to the user. | user or ours | This device has no network connection. |
| `udp_blocked` | the end whose STUN requests got no answer while its broker connection works | ours | — |
| `nat_both_dependent` | the agent, when the route fails to form and both ends report `address_dependent` | ours | — |
| `peer_timeout` | either end, when the signaling or direct-session deadline expires | ours | — |
| `signaling_lost` | either end, when its broker connection closes or refuses to forward an attempt | ours | — |
| `proof_rejected` | the end whose open or verification failed | ours | — |
| `version_mismatch` | the device, from the offer's `version` and `caps` | user | Update agent_b on both devices to connect directly. |
| `pairing_revoked` | the broker's existing revocation | user | This PC is no longer paired. |
| `route_lost` | either end, when a transport or session fails during setup or the pinned route remains silent for 45 seconds | ours | — |
| `unknown` | accepted from older peers. A verified legacy end with this value is recorded locally as `route_lost`. | ours | — |

Each end decides its own class from what it saw and sends it in `DIRECT_END`. When the two ends
name different classes, each end's telemetry record carries its own; the earlier stage wins for the
route label. A class that is ours shows no sentence: the route label says relay, the record carries
the class, and the fix is queued.

### 9.1 One telemetry record per attempt

Each end sends one `direct.attempt` record per attempt, defined in
[`telemetry-trace.md`](telemetry-trace.md): stage reached, class, its own NAT behaviour as a class,
candidate counts by type, address family, network kind, elapsed time, whether it fell back, and the
client name and version. The client value is `<os>-<version>` (for example `windows-1.60.143`, `android-0.1.22`), a hyphen and not a slash, so it passes the intake's existing rule for a short diagnostic word. Fixed words and numbers only. The intake admits it from broker v0.25.66; the PC sends it from
v1.60.145.

## 10 Revocation on an established direct session

Revocation is the broker's, as today. An end that receives the existing revocation on its broker
connection closes the direct channel within 1 second and erases the direct session's keys. An end
whose broker connection is lost keeps its direct route for at most 120 seconds without
re-authenticating with an active pairing (section 8), so a revocation that cannot be delivered is
enforced within 120 seconds. A transfer in progress at revocation is abandoned; its sender keeps
the message for nothing, because the pairing is gone.

## 11 Throughput on a direct route

A direct route has no relay rate cap, daily allowance, relay pacing or quota display. It keeps the
application's own bounds: units at most 8 MiB, oversize units split into `part` units, one bounded
send queue per pairing, chunk validation and integrity checks as app-message v1 defines, fair
interleaving of large transfers with control units, and cancellation. A `stop` or `approve` is
never queued behind more than one part of a transfer.

An end accepts a session-channel message of up to the limit it states in `max-message-<n>`
(section 3), at most 8,388,614 bytes: the largest frame the wire allows, an 8 MiB `CIPHERTEXT`
payload and its 6-byte header (item 35k). The PC states 8,388,614; so does the shared Android
client; an iPhone states 5,242,880, above which its association closes and the route is lost.
A sender never puts a message larger than the other end's limit on the route. It gives SCTP that
limit as the remote's maximum message size, so a larger message is refused at the sender rather
than sent, and it sizes a unit's `part`s so that each `CIPHERTEXT` message
(6 + its JSON header + the base64url length of the plaintext and its 16-byte tag) fits; the PC
keeps the limit of the last route it pinned for the pairing and sizes parts by it on either path.
A unit that waits for a direct route (section 7.1) is sized for 262,144 until a route has been
pinned. The pairing log's `direct route pinned` line gives the limit in use. SCTP's default
of 64 KiB refused every part. Each end gives SCTP a receive buffer of twice that, so a whole
message can be reassembled. A bulk sender waits until less than a quarter of a part is buffered
before it sends the next part, so a `stop` sent during a transfer waits behind at most one part.

## 12 Two PCs, one phone

Routes, attempts and sessions are per pairing. A device paired with two PCs runs two independent
transport sessions and may have one direct and one on the relay. Chat ids are scoped by pairing on
the device, so two PCs with the same chat id never share a route, a cursor or a request id.

## 13 The LAN route

The PC listens on TCP on its private addresses, port 47831 when it is free, only while a phone is
paired and only when the system's firewall already lets it. It announces nothing. It tells the
device its addresses inside the encrypted session, after a `direct.hello` whose `caps` carry `lan`
and on every LAN session: `{"v":1,"kind":"lan.address","addresses":["192.0.2.20:47831"]}`, at most
four, an empty list when there are none. When LAN becomes available or the addresses change, the
PC sends the same notice in the connected phone's current session. The device keeps the last
list with the pairing and tries it when the app next connects. No new connection is required
to receive an address update.

An optional `blocked` word accompanies an empty list only on evidence that the paired phone is
on this network. The two vectors are
`{"v":1,"kind":"lan.address","addresses":[],"blocked":"firewall"}` and
`{"v":1,"kind":"lan.address","addresses":[],"blocked":"public_network"}`.
Phone clients register `DeviceClient.OnLANBlocked(func(string))` alongside
`SetLAN`. Each notice delivers firewall, public_network or the empty string.
Each notice replaces the previous one. Omission clears the word. After Allow the PC sends the
current list immediately. Try it without waiting for a user action. If the offered addresses all
fail to answer, send one encrypted unit `{"v":1,"kind":"lan.unreachable"}` for that offer.
The PC attributes this only to the current session with a nonempty offer and same-network evidence.

The evidence is a selected pair of private IPv4 addresses in one local interface subnet or a
matching public server-reflexive IPv4 address plus private host candidates in one such subnet.
A shared private range by itself and carrier-grade NAT addresses do not qualify. Comparisons
stay in memory. On Windows a Public network requires this evidence or the proven LAN connection
and an all-profile grant. With eight unfinished challenges the next arrival replaces the oldest.

1. The device connects. The PC sends the 12 bytes `agentb-lan/1` and a 32-byte random nonce.
2. The device answers with a four-byte big-endian length and
   `{"v":1,"pairing_id","key_id","accept","signature"}`, at most 1,024 bytes: its own key ID, the
   largest message it accepts, and an Ed25519 signature, base64url, over
   `"agentb/lan-hello/v1" || 0x00 || pairing_id || PC key_id || device key_id || nonce`.
3. The PC checks the signature against the paired device's key and answers
   `{"accept":<bytes>}` in the same framing. Anything else is closed unanswered within 5 seconds.
4. From here each message is a four-byte big-endian length and that many bytes. The PC starts the
   protocol-v1 Noise session, as on a direct channel, and the same frames follow. Length 1 is a
   ping, answered at once by length 0. Each end pings every 15 seconds; 45 seconds without a byte,
   or a closed connection, loses the route.

The pairing's keys, the Noise session and the checks are the same as on every route. The key IDs
in steps 2 and 4 can be read by someone on the same network; nothing else can. No broker is needed.
Each end still connects to the broker beneath the route when it can, for push, removal and the way
back: a broker connection that is missing or lost never ends a LAN session. A broker `PEER` that
reports the other end gone or connected again makes the PC ping, and the route ends only if nothing
comes back in 3 seconds. A lost LAN route is recovered as a lost direct one is (section 8).

Every kind of section 7.1's waiting list travels on the LAN. The UI shows `local` for LAN and a direct route whose selected private pair shares the local subnet. Settings names the phone's route with three words only: **local**, on the same network; **direct**, straight to the PC over the internet; **relay**, through the agent_b server — once the route has settled, and no word at all for anything else. Wire and telemetry words remain `lan` and `direct`.

## 14 Pairing tickets and plan tokens

The server repository's `docs/pairing-ticket-v1.md` is the contract. The PC stores a new pairing
only with a server-signed ticket for that pair and a plan token of its own. Each device renews its
token when it is online and a day has passed. A device whose token has expired pauses every pairing
it has, on every route and every plan, and shows "Offline too long — connect once to refresh"
until it has a new one (operator, 2026-12-22 21:20). A device that never had a token is not paused.
How long a token lasts is the server's to say, in `expires_at`.

## Decisions

Item 34d left these open; this document makes them.

- D1. Direct transport is a WebRTC data channel (ICE, DTLS, SCTP), because both phone platforms and
  Go have maintained implementations of it; no new transport is defined.
- D2. The application frames on the direct route are the protocol-v1 session frames, unchanged, under
  a fresh Noise session; the data channel's DTLS is not trusted for end-to-end secrecy on its own.
- D3. Signaling is five broker frames with a clear header and a body sealed under the relay session,
  so the broker can enforce pairing, expiry, replay and rate without reading candidates.
- D4. A setup has 5 seconds; signaling frames expire 30 seconds after the offer; attempt ids are
  remembered by the broker for 10 minutes.
- D5. Reflexive candidates come from a STUN service on the broker host; there is no TURN, because the
  broker's ciphertext path is the relay.
- D6. One attempt per transport session, and the route is pinned for that session.
- D7. Keepalive every 15 seconds on stream 1; route lost after 45 seconds silent.
- D8. Revocation is enforced within 1 second when delivered and within 120 seconds when the broker
  connection is lost.
- D9. DECIDED by the operator, 2026-12-06: the relay kind list in section 7.1, the error word
  `direct_route_required`, and the route words `direct` and `relay` that clients show. His words:
  "files wait for direct . we will asses it for later use over relay - perhaps a few accts can
  (admins ect)"; and, 2026-12-05, "it should be evident to the end user what state they are in" and
  "zero when paired direct". Files on the relay for some accounts is deferred and not built.
- D10. DECIDED by the operator, 2026-12-06: the owners and the user sentences in section 9.
- D11. The `direct.attempt` telemetry record (section 9.1) is defined in `telemetry-trace.md`, admitted
  by the broker's intake from v0.25.66, and sent by the PC from v1.60.145.
