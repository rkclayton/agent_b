# The application message — `agentb-app-message-v1`

Version: **1**. Every unit carries `"v": 1` as its first field. This version is independent of the
broker's wire version: the broker's `protocol-v0.md` states that the `CIPHERTEXT` payload is an
opaque application payload "whose separately versioned format belongs to the Windows repository",
and this is that format. A wire change does not change this number and a change here does not
change the wire's.

This document does not define a field. **`INTERFACES.md` is the authority for every field carried
here**, and this document says only how those existing shapes are framed for a socket that carries
ciphertext instead of HTTP. Where the two disagree, `INTERFACES.md` wins and this document is wrong.

Normative vectors: `internal/appmessage/testdata/vectors-v1.json`. The gate is
`internal/appmessage/vectors_test.go`. An implementation in another repository verifies against
those bytes, not against this prose.

A direct route between the PC and the phone carries these same units; [`direct-transport-v1.md`](direct-transport-v1.md) says how a route is chosen and which kinds wait for it.

## What sits above and below

Below: one `CIPHERTEXT` frame per broker message, sealed under the pairing's traffic key with AAD
`version || sender_key_id || recipient_key_id || message_id || sequence`. **The payload ceiling is
8 MiB including JSON encoding**, control payloads are capped at 64 KiB, and a receiver applies the
limit before allocation. The broker forwards the frame unchanged and never parses it. A recipient
sends `ACK` only after the AEAD opens and the content is accepted.

Above: the desktop API exactly as `INTERFACES.md` defines it. There is no second protocol.

The shared client bounds TCP, TLS and the WebSocket upgrade together at 15 seconds,
or the caller's earlier deadline or cancellation. A held link receives a frame within
90 seconds or ends; the broker's 30-second PING keeps it alive without client PINGs.
The agent reconnects with its existing backoff; the device reports closure to its
caller, which owns reconnection. The separate session handshake remains bounded at
5 seconds. These transport deadlines add no application fields.

The plaintext of one `CIPHERTEXT` payload is one UTF-8 JSON object — a **unit** — with no framing
bytes of its own.

## The unit budget

A request `id` is executed once per pairing while its first response remains in the desktop's in-memory request window; retransmission (including a second transport message with that id) returns those same response bytes. Use a new id for new work. The window survives transport sessions, expires responses after five minutes (the broker's retained-resend lifetime), and retains at most 1,024 responses and 16 MiB including identity keys, evicting the oldest first at either bound. A process restart forgets the window; a new pairing has a separate identity. No request content is logged by this mechanism.

`UNIT_MAX = 8 388 608` bytes, the broker's ceiling. A sender MUST NOT emit a unit whose UTF-8
encoding exceeds `UNIT_MAX`. Because the ceiling is stated to include JSON encoding, a sender
measures the encoded bytes it is about to seal, not the size of the value it started from.

Measured, 2026-09-27, on the operator's own data root: the largest projected snapshot across 32
chats is **474 248 bytes** (175 messages), from a journal of 44 422 091 bytes. A snapshot is a
projection of a journal and is roughly two orders of magnitude smaller than it, so the oversize case
is not reached by today's largest chat. It is specified anyway, because the ceiling is real, one
retained tool result can approach it, and an implementation that has never split will split wrongly
the first time it must.

## Downstream: desktop → device

| `kind` | Carries | `INTERFACES.md` authority |
|---|---|---|
| `snapshot` | the SSE `snapshot` payload for one session, unchanged | "Event envelope and transport", `SessionSnapshot` schema 1 |
| `patch` | one `projection.patch` envelope, unchanged | "Event envelope and transport" |
| `event` | one global durable event envelope, unchanged | "Event envelope and transport" |
| `response` | the single answer to one upstream `request` | "HTTP API" |
| `part` | one ordered fragment of an oversize unit of any kind above | this document only |

```
{"v":1,"kind":"snapshot","session_id":"<id>","data":{ … SessionSnapshot … }}
{"v":1,"kind":"patch","data":{ … projection.patch … }}
{"v":1,"kind":"event","data":{ … {seq,ts,session_id,run_id,type,data} … }}
```

`data` uses the same envelope as the tailnet client. The phone receives bounded join snapshots and
the later patches. Model status keeps fixed details for loading, waiting and interruption, with the
model host and diagnostic error omitted from the paired view. After a device uses `chat.open`, the
rules below narrow that connection to the newest opened chat while preserving the same cursor semantics.

A paused run's `run` also carries `paused_for`, one fixed word for why it waits: `approval` (approval of a
tool call, including outside-folder approval), `credential` (a credential to approve or enter) or `answer` (an answer to a
question). It is absent when the run is not paused, and a device that does not know it ignores it.
While paused, `activity.worked_ms` gives the accumulated active time before the pause in milliseconds, with zero omitted. It stays fixed until the run resumes.
After a pause, `activity.waited_ms` gives the sum of completed waits in milliseconds for the active clock. Tool chat entries carry their owning `run_id`. New `run.stopped` events can carry `data.usage` with `sent`, `cached`, `written`, and `cache_unknown` counts. These fields are additive.

The selected chat's `activity.helpers` is optional (item 357): one entry per helper running now, `{id,status,stage?,tool?,target?,turn?,started_at,rate?}`, where `started_at` is that helper's own start in Unix milliseconds and `rate` its last speed in tokens per second; a helper that ends leaves the list, which holds at most eight. `activity.delegate` is unchanged and names only the helper that reported last.

The selected chat's `activity.wait` is optional. It is `{kind,since_ms,attempt?,of?}`, with
`since_ms` given in Unix milliseconds by the PC. The six supported kinds are:

| `kind` | Begins when |
|---|---|
| `model_loading` | The PC or model reports loading. |
| `model_waiting` | A model request is sent and has yet to return reasoning, answer text, or tool arguments. |
| `model_thinking` | The model returns reasoning before its answer text or tool arguments. |
| `model_retry` | A model connection or stream is retried. `attempt` and `of` are one-based and give the next attempt and the maximum. |
| `model_queued` | The run is waiting for a model slot. |
| `compacting` | The run starts fitting the chat into the model's context window. |

The PC sends wait changes in the ordinary activity patch and includes the current wait in a snapshot.
A wait repeated by another event keeps its original time. Phones render the elapsed time from that value
locally. Answer text, tool activity, a user approval, or a finished wait clears the field. The existing
run state and activity stage continue during transitions between steps. The direct route's own keepalives
continue during model silence. No wait carries the model's name, address, error text, or user content.
Older phones ignore the field. Fixtures are in [run-wait-v1-vectors.json](run-wait-v1-vectors.json).

When a message is withdrawn on the PC, the usual patches remove its chat entry and update `queued_message_ids` and the queue count. The withdrawal event carries its message ID and the reason `queued_withdrawn`.

Each chat snapshot also carries `folder` (the slash-separated path below the PC's Chats root, or
`""` at the root) and `last_activity` (RFC3339Nano, the time its newest projected chat entry was
added). The join begins with one global event whose type is `chat.list.snapshot` and whose data is
`{folders:[label...],folder_paths:{label:path,...},total,next,live?:[id...]}`. The optional `live` array lists every running, queued, stopping, paused or waiting chat by ID at the join boundary, including any waiting for approval. It covers all pages. A phone clears the working state of every retained chat missing from the array. An empty array clears them all. If the PC cannot build the complete list it omits the field and the phone leaves its retained states unchanged. Older phones ignore the field. See the [live list vector](../internal/appmessage/testdata/chat-list-live-v1.json).

The PC resumes only chat rows whose parts the phone acknowledged. An uncertain row is sent again as a transcript-free snapshot on the next applicable page. The join then sends a snapshot for every chat that is running,
queued, stopping, paused or waiting for an approval, whatever its age, and for the 200 others with
the newest `last_activity` (ties by id) — not every chat the PC keeps. `total` is how many chats the
PC keeps; `next` is the opaque cursor `chat.list.page` takes for the rest, or `null` when the join
sent them all. The first patch of a chat the join did not send is preceded by
`{operation:"upsert",session:{…list row…}}`, so a phone that lacks the row inserts it. An upsert row carries `folder` and `last_activity` as a join row does, so a phone may replace or merge its row without loss. Chat-list grouping changes use one constant-size global event of type
`chat.list.patch`: `{operation:"add",path}`, `{operation:"rename",path,value}`,
`{operation:"delete",path}`, `{operation:"move",session_id,folder}`, or
`{operation:"activity",session_id,last_activity}`. While `chat.open` mode is active, creation, rename, open/close and run-state changes also use `{operation:"upsert",session:{…list row…}}`. A rename's `value` is the
new full folder path. These list events use the existing `event` unit and do not alter a chat's
projection cursor.

Each list row on join, `state`, `chat.list.page`, `chat.archived` and a list upsert carries
`last_said`. It is the final plain-text line of the latest eligible user
message or finished assistant reply, trimmed to 120 Unicode code points
and empty when no eligible line is available. The line excludes tool results,
commands, paths, file contents, attachments, hidden prompts and reasoning.
Code and path-like lines are omitted. The PC derives this value from its
retained projection and sends it inside the end-to-end sealed unit. Older
devices can ignore it. The desktop list does not carry the field.
See the [list-row vector](../internal/appmessage/testdata/chat-last-said-v1.json).

For a chat with owned schedules, a list row can include `schedule` with `count`,
`status` (`scheduled`, `paused`, or `running`) and optional `next_local` (RFC3339
with its local offset). `running` covers scheduled execution only. A
`chat.list.patch` with `{operation:"schedules",summaries:{chat_id:summary}}`
replaces the schedule summaries for the rows known to that device. An omitted
row has no schedules. Requests, prompts, job details and edit controls stay
on the desktop in this revision. A v1 consumer can ignore the additive data.
The [schedule vector](../internal/appmessage/testdata/chat-schedules-v1.json)
covers the join row, start, pause and removal.

A device receives these session-less events and no others: `pocket.changed`, `agent.tools`, `chat.deleted`, `chat.list.patch`, `chat.list.snapshot`, `model.state`.
Every other session-less event (`config.changed` among them) stays on the desktop; the desktop
counts each one it withholds, by type, in its diagnostics export. A chat's own events are not
affected.

## Managed local model

`model.state` is a session-less event sent on join and whenever a managed model changes state. Its data is `{connection_id,state,reason,model,bytes}`: `state` is `stopped`, `loading`, `running` or `failed`; `reason` is `idle`, `requested`, `ready`, `starting`, `exited`, `ownership`, `launch` or `health`. `model` is a display label and `bytes` is the size of the installed files. No command, executable path or credential is sent. Older devices ignore this unknown event type.

The `model.start` and `model.stop` requests each take exactly `{connection_id}` and operate only on the installed managed connection. Their response data uses the same state shape. They use the existing request-id replay contract; repeating an id does not launch or stop twice. They require the PC to be signed in and agent_b to be running and paired.
The same state and requests also cover local servers with a saved start command; command text stays on the PC and cannot be read or set by a device.
Start returns the current state promptly while readiness proceeds in the background; state events report completion, and Stop remains available during loading.

## Splitting a unit that does not fit

A unit whose encoding would exceed `UNIT_MAX` is sent as an ordered sequence of `part` units:

```
{"v":1,"kind":"part","unit_id":"<32 lower-case hex>","index":0,"count":3,
 "total_bytes":25165824,"sha256":"<64 lower-case hex>","chunk":"<base64url, unpadded>"}
```

- `unit_id` is 16 random bytes as 32 lower-case hex, fresh per split unit, matching the broker's
  identifier convention.
- `index` is zero-based and MUST arrive in increasing order on the connection. `count` is the total
  number of parts and is identical in every part of the unit.
- `chunk` is unpadded base64url over a contiguous slice of the **UTF-8 bytes of the whole unit**.
  A split may land mid-codepoint; a receiver concatenates bytes and decodes once, at the end.
- `total_bytes` is the length of the whole unit's UTF-8 encoding and `sha256` is its digest, both
  identical in every part.
- Every `part` unit, encoded, MUST itself fit `UNIT_MAX`.

A receiver holds at most one incomplete unit per sender. It reassembles in `index` order, checks the
reassembled length against `total_bytes` and its digest against `sha256`, and only then decodes and
applies. A mismatch is treated as a gap.

**Resume after a gap uses the cursor the snapshot already carries.** A receiver that misses a part,
sees `index` out of order, or fails the digest **discards the whole partial unit and does not apply
any of it**, then asks for a full resync. It does not request the missing part: the projection's own
rule is that `previous_cursor` mismatch causes a full snapshot resync, and a partial unit is exactly
that condition arriving in fragments. This matches the iOS reducer, which already stops on a gap by
design rather than applying a patch out of order; the rule is written for that behaviour, not around
it. Resolution of the open question in the item: **the split needs no sequence of its own beyond
`index`**, because recovery is always "discard and resync by cursor", never "repair in place".

A `snapshot` unit is never resumed mid-flight. Resync means a new `snapshot` from the current
cursor.

The split rule is parameterised by the budget, not by the constant: a sender splits against whatever
`UNIT_MAX` is in force. The committed vectors therefore declare a reduced `unit_max` so the rule is
exercised by a fixture small enough to read, and the reduced budget is the only difference between
the vector and production.

## Canonical encoding

The vectors carry exact bytes, so the encoding must be reproducible. **Canonical form is compact
JSON — no insignificant whitespace — with object keys sorted by Unicode code point**, which is what
Go's `encoding/json` produces for a map. The examples above are written in reading order for a human;
the bytes on the wire are the canonical form. A receiver MUST NOT depend on key order.

## Paired phone connection log

An opted-in phone sends a standalone encrypted unit on any route. No response unit is expected.
Only the authenticated phone session accepts it. The switch starts off and says "Save connection
details on my PC, including network addresses and chat IDs." Send an empty batch on connection
when enabled and send `{"v":1,"kind":"phone.log","enabled":false,"lines":[]}` when disabled.

```json
{"v":1,"kind":"phone.log","lines":[{"at":"2026-12-31T04:00:01.456Z","event":"gap","route":"direct","session":"s17","address":"192.0.2.1","offset":41318,"ms":43}]}
```

`lines` is mandatory. A batch enables local logging unless disabled explicitly. Each line requires
RFC3339 `at` and `event` from try, connected, lost, join, snapshot, patch, gap, resync, timeout,
refused, blocked or unreachable. Optional fields are `route` (lan, direct, relay), `session` (main
or s followed by decimal digits), numeric IP address without a zone, and nonnegative integer
`offset` and `ms`. Never include free text, keys, tokens, paths, filenames or message bodies.
Extra line fields invalidate the line. Send up to 32 KiB per encoded unit and 1 MiB per rolling hour.
The PC can drop excess or invalid records and keeps only a 4 MiB file and its previous generation.
The local log pairs the device time with the PC receipt time. A connection reset does not grant
a fresh allowance. No detail goes into feedback, diagnostics or telemetry.

## Upstream: device → desktop

One shape, keyed by the route it stands for:

```
{"v":1,"kind":"request","id":"<32 lower-case hex>","route":"message","body":{ … }}
```

`id` is 16 random bytes as 32 lower-case hex, unique per request on the connection. `route` is one
of the names in the table below — **not** a URL path, so a device cannot compose a path the desktop
did not publish. `body` is the request body `INTERFACES.md` defines for that route.

| `route` | HTTP route it stands for | `body` |
|---|---|---|
| `message` | `POST /api/message` | `{session_id,text,attachments?}` |
| `skill.author` | one field-authoring model request on the desktop | `{id,texts:[string],kind:"fields"}` — one to five texts, each at most 16 KiB; added 2026-11-02 |
| `model.start` | `POST /api/model/start` | `{connection_id}` — start the installed managed model |
| `model.stop` | `POST /api/model/stop` | `{connection_id}` — stop the installed managed model |
| `stop` | `POST /api/stop` | `{session_id?,all?}` |
| `approve` | `POST /api/approve` | `{session_id,call_id,decision,answer?}` — answer added 2026-11-30 |
| `tool` | `POST /api/tools/{name}` | `{name,enabled}` and `agent_id` or `session_id` |
| `state` | `GET /api/state` | `{}` |
| `resync` | `GET /api/state` for one session | `{session_id}` |
| `chat.create` | `POST /api/sessions` | `{label?,agent_id?,connection_id?,folder?}` — connection selection added 2026-09-30; agent selection added 2026-10-09; folder added 2026-12-13 |
| `chat.move` | `POST /api/chats/tree` | `{session_id,folder,confirm?}` — 200 `{session_id,folder}` |
| `chat.folder.browse` | paired | `{path?,cursor?}` — 200 `{folders:[{name,path}],next}` |
| `chat.folder.add` | paired | `{path}` or `{parent,name}` — 200 `{folder,path}` |
| `chat.folder.remove` | paired | `{folder}` — 200 `{folder}` |
| `chat.open` | open one chat's phone stream | `{session_id,have?,accepts?}` — added 2026-10-13; `accepts` 2026-12-21 |
| `chat.agent` | change one open chat’s agent | `{session_id,agent_id}` from the supplied agent list. Returns 200 with those two fields or 202 with `status:"pending"` added. |
| `chat.permissions` | set one chat to ask or skip | `{session_id,permissions}` with `permissions` `ask` or `skip` — 200 `{session_id,permissions}`; 400 for any other mode (Contained is never set from a phone) or when policy locks it; 404 for no such chat. Only that chat; no standing grant. Added 2026-12-21 (item 3bq) |
| `chat.history` | `GET /api/sessions/{session_id}/history` | `{session_id,before?}` — 50 older entries at a time |
| `chat.list.page` | the next chats of the device's list | `{before,n?}` — added 2026-10-26 |
| `chat.mirror` | append one owner's journal event to its mirror | `MirrorAppend` — added 2026-09-30 |
| `chat.mirror.since` | ask a mirror for its durable per-chat cursor | `{chat_id}` — added 2026-09-30 |
| `chat.mirror.take` | transfer ownership to the requesting peer | `{chat_id,after_seq}` — added 2026-09-30 |
| `chat.export` | `POST /api/message/export` | `{session_id,entry_key}` for a finished visualization returns `{tables:[{name,rows}]}`. Each distinct retained dataset once, header first, cell strings in source order. HTTP 410 if no longer available. Phones combine with local HTML and Markdown tables, show PDF and applicable CSV at rest, print the sealed output locally and share a temporary PDF or UTF-8 CSV via the system share sheet. |
| `chat.retry` | `POST /api/message/retry` | `{session_id,run_id,preview}` — on hold use true for `{files,heading,warning}`, with the warning in amber. On tap use false to undo and retry the latest idle answer. HTTP 202 returns the new run ID, 409 leaves a conflict under the row. Fold the replaced run read-only on `run.replaced` using `undone` and the original end time. |
| `chat.rename` | `POST /api/sessions/{session_id}` | `{session_id,label}` — added 2026-10-05 |
| `chat.delete` | `DELETE /api/sessions/{session_id}` | `{session_id}` — added 2026-10-05 |
| `chat.close` | POST /api/sessions/{session_id}/close | `{session_id}` — 200 {session_id}, added 2026-11-30 |
| `chat.reopen` | POST /api/sessions/{session_id}/reopen | `{session_id}` — 200 {session_id}, added 2026-11-30 |
| `chat.archive` | POST /api/chats/tree | `{session_id}` — 200 {session_id,archived:true}, added 2026-11-30 |
| `chat.unarchive` | POST /api/chats/tree | `{session_id}` — 200 {session_id,archived:false}, added 2026-11-30 |
| `chat.archived` | GET /api/chats/tree | `{}` — 200 {chats:[{id,name,last_activity}]}, added 2026-11-30 |
| `chat.delete.all` | POST /api/chats/delete-all | `{confirm:true}` — 200 {deleted}, added 2026-11-30 |
| `chat.search` | GET /api/chats/search | `{query}` — 200 {matches}, added 2026-11-30 |
| `notification.target` | GET /api/notifications/target | `{chat_id}` — 200 `{kind,chat_id,run_id?,call_id?,at}`: what the last phone alert this PC sent for that chat was for, so a tap opens that response; 404 when none (open the chat). Added 2026-12-06 (item 344) |
| `chat.file` | one recorded exchange delivery | `{session_id,run_id,item}` — 200 {name,bytes,sha256,content}, added 2026-11-30 |
| `files.list` | finished files in one folder | `{folder,page}` |
| `file.get` | direct download of a finished file | `{id,offset}` |
| `chat.attachment.upload` | POST /api/attachments | `{session_id,name,content}` — 200 attachment receipt {path,bytes,sha256,...}, added 2026-11-30 |
| `capture.list` | profile capture inbox | `{after?}` returns up to 50 sorted IDs and `more`; use the last ID as the next cursor. |
| `capture.send` | submit an inbox capture to a chat | `{id,session_id,instruction}` returns the regular message receipt. Repeating a delivery to that chat returns success. |
| `capture.remove` | remove the inbox copy | `{id}` returns the removal outcome. |
| `capture.flows` | available PC capture flows | `{}` returns `{flows:[{name,kinds?}]}` for enabled skills. |
| `capture.status` | one capture belonging to this pairing | `{id}` returns `{id,status,result?,file?}`. |
| `capture.review` | capture review and history for this pairing | `action: capabilities` returns the `capture.review/1` capability. Include that word on other review requests. |
| `capture.review.photo` | one retained capture belonging to this pairing | `{capability,id}` returns `{image}` in parts on the local or direct route. |
| `photo.answer` | answer one open photo request | `{session_id,call_id,answer:"declined"|"queued"}`. |
| `phone.access` | list paired settings and file roots | `{}` returns `settings` with `id,label,kind,value,writable,group` and optional `choices,min,max`, and `folders` with `id,label,writable`. All returned entries are writable subject to OS permissions. |
| `phone.setting.set` | save one offered setting | `{setting,value}` returns that setting after the existing PC save and validation. |
| `phone.folder.list` | page one listed folder | `{folder,path?,cursor?}` returns `entries:[{name,kind,bytes,modified}]` and optional `next`. Send `next` to continue the same relative folder. |
| `phone.file.pull` | read one file on the direct route | `{folder,path,offset?,transfer?}` returns `name,bytes,sha256,offset,next,transfer,content`. Repeat the listed folder and relative path and send the last `next` and `transfer` after reconnect. |
| `phone.file.send` | send one file to a listed destination on the direct route | `{folder,path?,name,bytes,offset,content,transfer?,choice?,new_name?}` returns a cursor, a completed receipt, or a collision. On a collision, send `choice:"rename"` with a new name, or `choice:"cancel"`, using the same transfer. A new send (no `transfer`, `offset:0`) replaces this phone's unfinished send unless that one waits on a collision choice. A 409 `phone_transfer_invalid` that carries `next` and `transfer` resumes at `next` (item 3bx). |
| `capture.routes` | PC-defined capture routes for this pairing | `{}` returns `routes:[{id,name,kind,formats}]`. See [capture batch v1](capture-batch-v1.md). |
| `capture.batch.deliver` | deliver one reviewed capture batch | `{route,format,batch,confirm_resubmit?}` returns `{outcome,receipt}`; refusals `capture_batch_invalid`, `capture_route_unavailable`, `capture_batch_changed`, `capture_batch_confirm`, `capture_batch_not_saved`. |
| `capture.batch.status` | one delivery's receipt | `{batch_id,revision,route,format}` returns the receipt or 404. |

The current pairing provides access without a separate approval or timer. The PC offers chat text size, chat text colour, background colour and automatic update checks. Keys and sign-ins are never settings on this route. Folder IDs name the PC headings, Home and drive roots. Use the ID with a relative path under that root. File operations run with the signed-in user's filesystem permissions. A removed pairing loses access including to resumed transfers. Listing cursors and transfer spools still expire after five minutes idle.

The paired routes use `phone_access_required`, `phone_path_refused`, `phone_cursor_invalid`, `phone_transfer_invalid`, and `phone_name_in_use` as refusal codes. A filesystem refusal includes the OS reason in `message`, without paths. The existing Settings save returns its own error sentence for an invalid value of the selected setting. Errors involving other PC settings return `the PC could not save this setting`. A file name collision holds the staged file until a rename or cancellation. Bulk bytes follow the direct-route waiting rule; folder pages and setting requests can use the relay. File part content is unpadded base64url and shares the existing per-part and file size limits.

For [capture v1](capture-v1.md), use the direct-only `chat.attachment.upload` route with `capture_id` instead of `name`. Omit `session_id` for the inbox. Include `session_id` and `instruction` to start a chat turn. Use the ordinary base64url `content`, size limits and chunk fields. Repeat the routing fields on each chunk and use distinct application request IDs for distinct chunks. A 202 with a transfer cursor acknowledges only a chunk. A final 200 acknowledges storage or a duplicate, and a final 202 with a run receipt acknowledges chat submission. Keep original bytes and routing until the final receipt. A conflicting capture ID returns 409.

A capture flow uses `flow` on each upload chunk with no chat destination or
instruction. `capture.status` reads the saved job and a sealed
`capture.job` event delivers a status change only to its pairing. Its
five states and result fields are defined in [capture flows v1](capture-v1.md#capture-flows-v1).

### Photo requests v1

The PC sends `photo.request` as a sealed event to the linked pairing.
The card shows its `question`, `chat_name` and `pc_name`. The event also
has `session_id`, `call_id` and an RFC3339 `expires_at`. The PC repeats
a pending request after reconnect. Match repeated cards by session and call.
The tool waits for up to two minutes. Stop cancels the wait. A
`photo.closed` event carries the session and call so the phone can close
its card after a decision, expiry or Stop.

To attach a new or retained capture, send the direct-only
`chat.attachment.upload` capture route with `session_id` and
`photo_request` equal to the card's call ID, plus the ordinary capture
and transfer fields. Repeat those fields in each chunk. Earlier chunks
acknowledge staging. The final receipt acknowledges the same capture on
retry. Reused request IDs with different bytes conflict. The original
capture and the untrusted text boundary follow capture v1.

The decline answer returns a plain result. If photos must wait for a direct
route, the phone can send `queued` over either route. The current run
receives “Photo is on its way.” The phone keeps the capture and original
request fields for up to 24 hours. A later direct delivery attaches the
capture to the same chat through the ordinary paired submission. An expired,
stopped, cancelled or other-pairing request refuses a new attachment.
See the [photo request vectors](photo-requests-v1-vectors.json).

`tool` carries the path segment as a `name` field for the same reason: the route set is closed.

### Agent network jobs

A chat whose first user message carries non-reply `agent_mail` has `agent_job:{from_chat,from_title?,from?,from_id?}` on snapshots and list updates. Place these chats under a final virtual Agent network heading, without changing the working folder. Hide archived jobs from that list. Show the agent name and link to the asking chat below the title. A missing chat reads “for a deleted chat”. Draw incoming `agent_mail` and outgoing job replies with a robot, agent name, direction, source or destination title and dashed edge. Successful talk_to_agent tool results include to_chat and to_title. Put hop counts in Details. Approval event data carries `agent_name` and, for jobs, `agent_job`. Use that name on the question, decision and alert. A new request after a reply starts a fresh chat unless `follow_up` is true.

Approval cards may carry `data.approval_choices`, ordered pairs of decision and display label. Draw them in that order. `always` explicitly saves the offered `standing_grant`; legacy phone `approve` remains a one-call yes. `folder` trusts the folder named on the card. A standing grant of kind `command` is scoped to the exact command and invocation, `key` to the credential revision and destination. `since` is the UTC creation timestamp when available.

The shared `human.happened` is the plain stop or request sentence and `human.harness_action` is what was kept or changed. The wire field name is retained for existing readers. Use `human.actions` for the words in their supplied order, and keep the internal `reason` for branching only. The choices for permission are Allow once, For this chat, Always: the named target, Deny; for a stopped run Continue, Stop; for an instruction proposal Apply, Dismiss. Suggestions use Set to the stated value, Switch to the named model or Set penalty 1.5, then Not now and Don't show again.

When pending_approval.event.data.can_simplify is true, insert Simplify just before refusal. Send `approve` with decision `simplify` and no answer. It leaves the same call and choices pending. The first press cancels runs_at permanently. The optional data.explanation has state working (show Simplifying), failed (show “Couldn't simplify this. Nothing has run.” and enable retry), or ready (disable Simplify and show does, changes and why as plain text, each up to 180 characters). Above the exact target include “Written by the model. It can be wrong. What runs is the line below.” Older clients can ignore these fields. See [vectors](simplify-vectors.json).

For a question card, `approve` passes its nonempty `answer` through
the existing answer handler. The `folder` approval decision is now
available to a paired device. Revoking the pairing ends its authority.

### Finished files

Include `files.list/1` in chat.open accepts. Its presence in capabilities
enables both routes, including when session_id is empty. Omit both on old PCs.

`files.list` takes the folder label from chat.open (use "Default" for
scratch chats) and a zero-based page. Returns 200 with total, next (page
number or null) and up to 100 items. Each item carries chat (session id),
label, archived, name (one filename), bytes, modified (UTC RFC3339) and
id. Groups sort by newest modification, then files newest first. Refresh
from page zero on change. No paths are sent. An unreadable folder returns 500.

`file.get` waits for direct transport as chat.file does. Send the opaque
id unchanged and offset 0, then the returned next until next equals bytes.
The response has the same name, bytes, sha256, offset, next and unpadded
base64url content as a chat.file chunk. Verify the complete digest. IDs are
specific to a paired device and PC process. On 404 refresh the list,
on 409 retry after the other transfer, on 413 show file_too_large.
See internal/appmessage/testdata/finished-files.json.

### Delivered files

`chat.file` takes a zero-based item index from that chat's recorded
`files.delivered` event for the specified run. Current exchange records can carry `explicit: true` to identify files selected for delivery. Successful copied or
identical exchange items in PC-owned delivery journals can be read by index.
Missing, changed, cross-chat and phone-origin items return 404. Single-message downloads above 4 MiB return 413. The response is base64url
without padding. Neither the request nor the answer carries a resolved host path.

An offline illustration is identified in the retained image tool result's
`files[]` by `kind:"illustration"`, `mime:"image/svg+xml"` and `editable:true`
alongside its relative `path` and `bytes`. These fields describe the original
artifact. The existing recorded-item checks still govern file access.

For either phone file route, a size above 500,000,000 bytes returns 413 with
`{"error":"file_too_large"}`. An upload may declare its decoded `bytes`; an
oversize declaration is refused before content is required. When content is sent,
its decoded size must match the declaration. The single-message limits below still apply.

For a chunked download, send `offset: 0` on the same file request. The desktop
verifies the recorded file digest before returning any content. The response carries
`name`, total `bytes`, `sha256`, `offset`, `next`, and unpadded base64url `content`.
Request `next` as the next offset until it equals `bytes`. A chunk contains at most
524,288 decoded bytes. A 409 on continuation requires starting again at zero.

For a chunked upload, send the total `bytes`, an initial `offset: 0`, and a chunk of
`content`. Keep the total within the saved desktop attachment limit. Each 202
response carries `next` and `transfer`. Send both back as `offset` and `transfer`
with the same chat, name and total and a fresh request ID for each chunk. The last
response is the ordinary attachment receipt. A 409 that carries `next` and `transfer`
means the desktop holds that transfer at `next`: continue from there (item 3bx). A 409
without them means the transfer must restart. The desktop holds up to four uploads at
once for each pairing, each for up to five minutes idle; another is refused with 409
`file transfer busy` until one finishes or idles out. Downloads keep one temporary file.
An older desktop can refuse these extra fields with 400. A sender checks its file
size before sending any content and never retries an oversize file as an inline upload.

### Generated images in a phone-requested chat

A PC advertising the capability `chat.generated-image/1` emits
`images.generated` into the chat's live projection and reopened history. Its
payload has the run's turn and an ordered array of images. Each image carries an
opaque output ID, a basename, its MIME type, original dimensions, byte length
and SHA-256. The PC keeps the image reference when the phone disconnects. The
event confirms generation on the PC. Receipt requires verifying the downloaded
bytes on the phone.

Use the existing direct-only `chat.file` route with
`{session_id,run_id,output_id,variant}`. The variant is `preview` or `original`.
These fields replace the legacy exchange `item` field. The current pairing must
match the pairing that requested the image. A reference is also scoped to its
PC, chat and run. An absent or changed revision returns 404. Each file response
uses the existing length, digest and base64url content format plus its MIME type.
Previews are bounded to 640 pixels on the longest side and up to 524,288 bytes.
The full image uses the existing chunk option, transfer limits and restart
response. A 409 on continuation restarts at offset zero. The caller may keep a
pending reference while the connection is relay-only and resume when direct
becomes available. The broker carries no image bytes.

The shared Go client exposes the generated-image request and receipt types.
The live patch, reopened notice, request and error fixtures are in
`internal/appmessage/testdata/generated-images-v1.json`.

An inline attachment upload carries unpadded base64url and one file name with no
directory. Its decoded limit is the smaller of the desktop attachment limit and
4 MiB, so the request fits the broker's existing encrypted frame. Oversize
returns 413. The standard desktop attachment handler chooses the chat-local
receipt path, which a later message may reference together with its byte size
and digest. These routes reject unknown body fields with 400. Older desktops
answer 501 for route names they have not published. The archived list returns
only archived chat identities, names and last activity, without disk roots.


`skill.author` answers `{id,fields:[{name,type,unit?,examples,everywhere}]}` or `{id,error}` on the
same broker session. `type` is `number`, `text`, or `date`; `examples` has one value per input text.
The desktop makes one request, with no tools, to the agent's role-`b` connection and never retries.
A field absent from every supplied text is refused. The ordinary `Phone requests` chat records the
request and reply as one run, and later requests append later runs to that same visible chat.

`tool` turns one tool of one agent on or off. `agent_id` names the agent; without it, `session_id`
names a chat and the chat's agent is used. A toolset belongs to the agent, so every chat on it
changes. The built-in agent's Image permission can be changed. Its other tools are refused `400` `{"error":"agent_b tools are read-only","field":"agent_id"}`;
an unknown agent or tool is `404` (`field` `agent_id` or `name`), and a closed chat is `409`.

A device's `state` carries these keys and no others: `agents`, `connections`, `folder_paths`, `folders`, `next`, `permission_policy`, `sessions`, `total`.
A selected chat waits for the retained transcript on `chat.open`, `resync` and
`chat.history`. A failed read returns an error. A truly empty chat has
`"chat":[]`. A list row with a positive history total can still omit its
transcript. The matching-cursor reply still carries an empty patch list.

Its `sessions` is bounded as the join is (the chat `resync` names is kept besides); `total` and `next`
are the join's.
Everything else in the PC's own answer, its chat folder's path first, stays on the PC.

`state.connections` is the PC's ordered Connection sheet. Each entry is exactly
`{id,label,model,host,vision,docs,tools,ctx}`: `host` is only the URL host (and optional port),
`vision` is the probed vision class, `docs` and `tools` are booleans, and `ctx` is the effective
context-token count. It carries no URL path, credential, API key, system prompt, sampling value or
probe finding.

`chat.create` carries optional `label`, `agent_id`, legacy `connection_id`, and `folder`. State lists safe agent rows `{id,name,connection_id,model,tools,read_only?}` beside connections. A named agent creates the chat on it. A released client naming a connection maps to `agent_b` when it uses that connection, otherwise the first matching agent. With neither id, the desktop uses `agent_b`. A known id creates the
same ordinary PC chat as choosing that agent in the top strip. An unknown id returns the ordinary
`400` field refusal and creates nothing. It still cannot carry `role` or
`source_session_id`. With no `label`, the desktop
names the chat as it names any unlabelled one.

Send a `folder` label exactly as listed. The empty string means Default and is required to move back there. Omit the folder on creation for Default. The snapshot and state map working folder labels to absolute desktop paths in `folder_paths`. Duplicate names include the parent and a counter when needed. Older storage groups remain listed while occupied and retain their storage semantics. A working folder add or rename patch includes the path in `workspace`. Removing a heading changes only list membership.

The paired phone may browse directories accessible to the desktop user. Omit `path` for drives, Home and current headings. Repeat with the returned string as `cursor` until `next` is null, up to 100 directories per answer. Add takes an existing absolute path or makes one directory under an absolute parent. Errors include 400 `invalid_body`, `invalid_cursor`, `folder_name_invalid` or `chat_folder_invalid`, 404 `folder_missing`, and 409 `folder_name_in_use`, `folder_create_failed` or `folder_browse_failed`. Filesystem failures include a reason.

A working folder selects the chat's workspace on creation and on move. A move from Default that transfers files first answers 409 `{error:"move_confirm",from,to,count,bytes}`. Repeat with a fresh request id and `confirm:true`. The desktop preserves existing destination files and gives conflicting incoming names a suffix. A failed move reports its reason and any known file locations.

Both routes return `400 chat_folder_invalid` for an unacceptable destination. Requests that name a folder require the current pairing and profile. A different pairing or a phone-owned or read-only chat receives `403 chat_scope_required`. Moves return `400 invalid_chat_move` for a malformed request, `404 chat_not_found` for a missing chat, `409 chat_busy` for an active run or submission, or `409 chat_move_failed` if the filesystem operation fails. Refusals leave the chat list and folders in place. The folder request and refusal vectors are in `internal/appmessage/testdata/chat-folders-v1.json`.

An agents row's `tools` is `[{name,enabled}]` in the toolset's own order: the tools the PC's
PROFILES page offers for that agent (`web_search` and `delegate` are not offered there and are not
listed). `read_only: true` is present only on a row whose tools cannot be changed (`agent_b`). When a
`tool` changes a toolset, every device receives the event `agent.tools` with `{agent:<the new row>}`;
a client that does not read it re-reads `state`.

`chat.history` carries a session id and an optional exclusive `before` index. It returns at most
50 chat entries plus `{start,before,total}`. Omitting `before` returns the newest page; passing the
returned `start` walks toward the first entry without transferring the rest of the retained store.

`chat.list.page` carries `before`, a `next` cursor from the list snapshot, `state` or an earlier
page, and an optional `n` (at most 200, the default). It answers `{sessions:{id:snapshot…},next}`:
the `n` chats after the cursor in the list's order, each snapshot as the join sends it, and the next
cursor or `null` after the last. Running and waiting chats are never in a page — the join and
`state` already sent them. A cursor this desktop did not give is `400`.

The optional session `permissions` value is `ask` or `skip` (absent means ask). The desktop's permission choice is stored per chat; the local projection patch path is `/permissions`. Until phone clients admit that path, the PC omits it from their patch operations while continuing the cursor. The phone mutation route requires its own admitted contract.

To discover agent selection, include `chat.agent/1` in the chat.open accepts list. Only an opening request with this word gets `capabilities:["chat.agent/1"]` in the answer body. If absent, hide the control. If an old PC refuses accepts, retry chat.open without it and omit agent selection. No other capability is implied.
Use chat.agent only after seeing the word. The PC keeps the running agent and applies a pending choice at idle. The same change line appears as on the PC after a chat has started. Before the first message the initial choice stays quiet. Refusals have body.error, with 404 for a missing chat, 400 for an unknown agent or malformed request and 409 for a closed chat or a run starting during the change. See the six chat-agent vectors in [vectors-v1.json](../internal/appmessage/testdata/vectors-v1.json).

`chat.open` takes `accepts:["permissions"]` from a phone whose reducer knows the `/permissions` patch path (the chat's `ask`, `skip` or `contained`); until a phone's latest `chat.open` lists it, that patch is left out of its stream, and an older PC answers the field with 400 (item 3bq). `chat.open` accepts `have:{generation,offset}` when the phone holds that chat. It answers `200` with either `{session_id,snapshot}` (the newest page) or `{session_id,patches:[…],cursor}` (every change after `have`). Patches are used only for the current generation, a cursor not ahead, and a smaller encoding than the snapshot; otherwise it snapshots. From the answer cursor onward only the newest opened chat's content patches are live; `{session_id:""}` makes none live. Other chats still send list activity, run state, rename, move, delete and creation. A device that never sends `chat.open` keeps the join, resume and all-chat patch stream unchanged.

### Paired visualizations: the finished frame (item 38k)

A successful Visualization tool row carries `result.visualization`, the frame the PC
finished. A live `patch` upserts that row at `/chat/tool:<call_id>`; the agent turn names
the call in `toolCallIDs`; a reopened `chat.open` snapshot carries the same row. Match each
result to its own tool call and keep the recorded order. The record is:

| Field | Meaning |
| --- | --- |
| `html` | The frame's body, finished: every `ab-` element already filled and drawn as ordinary HTML and inline SVG, and cleaned to what the seal allows. At most 192 KiB. |
| `text` | The same answer as plain text (headings, paragraphs, tables as `a \| b` lines, one line per chart or diagram giving its title and what it shows). At most about 4 KiB. For a notification, and for an app too old to draw frames. |
| `style` | The default is `ab-frame-1`. A phone bundling the updated [frame stylesheet](../web/css/frame.css) may also draw `ab-frame-2`. Use `<body class="ab-frame">` for either. |
| `errors` | Optional: one line per element the PC could not fill. Each is already drawn in `html` as a `div.ab-err`; nothing more to do. |

List `ab-frame-2` in `chat.open.body.accepts` to receive responsive charts, tables and diagrams on the returned screen and its subsequent patches. The choice lasts until the next open. Request a new snapshot without `have` when switching styles. Both readers must keep accepting `ab-frame-1` for stored frames, older history and fallback when the original inputs cannot be reconstructed. Absence of the capability always selects version 1. Keep the same frame size limits, plain text and seal. The [negotiation vectors](../internal/appmessage/testdata/visualization-look.json) exercise both readers.

`html` carries the agent's inline scripts and event handlers (operator 2026-12-15: they
run). A phone runs them in a web view with JavaScript on, NO NETWORK (block every request
the web view makes: fetch, XHR, WebSocket, images, fonts, media; the HTML holds only
`data:image/` images and `#fragment` references) and NO BRIDGE to the app (no JavaScript
interface, no message handler, no file or content access, its own empty storage). A script
that never stops must not freeze the chat: run the frame off the chat's thread or stop it.
A phone must never submit a form, fill an element or re-read a source (the PC did that).
A link is an `<a target="_blank">` followed by `span.ab-addr` showing its address; it opens
in the phone's browser only when the person taps it, never because a script navigated. The agent's own `<style>`, inline
styles and SVG drawings are part of `html` and are drawn as they are: only reach is
sealed, never looks. Size the web view to its content.

A visualization saved by the old form (before v1.78.0) reaches a phone in this same shape:
the PC draws it from its saved rows when it reads the chat.

The vector file [visualization-frame-vectors.json](../internal/appmessage/testdata/visualization-frame-vectors.json)
holds the design page's four examples: the HTML the agent sent and the record a phone
receives. [visualization-frame-live.json](../internal/appmessage/testdata/visualization-frame-live.json)
and [visualization-frame-reopened.json](../internal/appmessage/testdata/visualization-frame-reopened.json)
are the first example as the paired sender delivers it, live and reopened: a `request` and
ordered `units`, with synthetic timestamps and a stable journal-generation name.

`chat.rename` and `chat.delete` call the same handlers as the PC. Rename therefore applies the
same label validation and retained-folder rename. Delete performs 2py's one act: it stops a running
chat if necessary, closes an open one, permanently deletes it, and emits the ordinary
`chat.deleted` event. Neither route accepts a path, folder, role, connection, or other lifecycle
choice.

## Mirrored chats

The three `chat.mirror` routes are the one bidirectional exception to the upstream heading: either
peer may send them, and the receiver owes the ordinary single `response`. All older routes remain
device → desktop. A chat has one `origin` (`phone` or `pc`), one `owner` (`phone` or `pc`), and one
append sequence shared across ownership transfers. The peer named by `owner` is the only peer that
may append. The other peer is a read-only mirror.

`chat.mirror` carries exactly one append:

```
{"chat_id":"<stable id>","origin":"phone","owner":"phone","seq":4,
 "event":{"ts":"<RFC3339>","run_id":"r1","type":"message.appended","data":{…}},
 "files":[{"path":"attachments/photo.jpg","bytes":1234,"sha256":"<64 lower-case hex>",
           "content":"<base64url, unpadded>"},
          {"path":"attachments/photo.jpg.txt","bytes":321,"sha256":"<64 lower-case hex>",
           "content":"<base64url, unpadded>"}]}
```

This body is `MirrorAppend`. `files` is optional and is present only on the first event that names
those files. It carries an attachment and its extraction sidecar as separate entries. Each `path`
is a canonical direct child of `attachments/`, each digest and byte count MUST match the decoded
content, and a receiver writes neither file until every entry validates. The event deliberately
omits `seq` and `session_id`: `seq` is this append's outer sequence, and the receiver assigns its
own durable event sequence and the `chat_id`. `body` and `raw` diagnostic fields are not carried.

Binary bytes do not introduce another framing rule. The sender base64url-encodes them in `files`,
canonical-encodes the complete request unit, and applies the existing `part` rule when that unit
exceeds `UNIT_MAX`. Thus an attachment and sidecar can span any number of `part` units, but nothing
is decoded, written or journalled until the whole request has passed the part count, length and
SHA-256 checks. A gap discards the whole partial request and recovery starts at `chat.mirror.since`.

The first accepted append for a chat MUST be sequence 1 and a `session.created` seed. The receiver
stores `origin` and `owner` with that chat and appends the event to the same retained journal shape
as a local chat. Later sequences are accepted only from the current owner and only at the next
number. Success is `200 {chat_id,seq}`. Repeating the last accepted sequence with byte-identical
content is an idempotent success; reusing a sequence with different content, sending a gap, or
appending as the non-owner is `409`, with `body.expected_seq`. A non-owner append is also logged
locally as a refusal.

`chat.mirror.since {chat_id}` returns `200 {chat_id,last_seq,origin,owner}`. An owner calls it after
connecting and sends its durable appends from `last_seq + 1`; the mirror applies them strictly in
order. Until that drain reaches the owner's current sequence, the mirror exposes only the durable
prefix it has. The owner retains unsent appends across disconnects, so reconnect never depends on
an in-memory queue.

`chat.mirror.take {chat_id,after_seq}` is sent by the mirror to the owner. `after_seq` MUST equal the
owner's current sequence, which prevents ownership moving to a peer that is missing an append. The
owner first durably changes `owner`, then answers `200 {chat_id,owner,next_seq}`; only that response
makes the requester the writer, starting at `next_seq`. A retry after a lost response is idempotent.
If the owner's run is not idle it answers `409 {error:"the phone is mid-turn"}` when the phone owns
the chat (and the corresponding `pc` wording when the PC owns it). No event from the old owner is
accepted after the transfer. These rules make concurrent writers impossible rather than reconciled.

**Version stays 1.** A device that does not know a route never tunnels it and is answered `501` by
the rule above, so ADDING a route is compatible by this document's own terms: an older device
behaves exactly as it did, and a newer one gets an answer only from a desktop that published the
route. Each added route carries the date it was added, in the table.

The mutation token of `INTERFACES.md`'s "HTTP API" is a per-launch browser/CSRF secret and is **not**
carried here. Authority on this transport is the pairing, established by the broker's pairing flow
and bounded by revocation; a device never learns the mutation token and never sends one.

## The return path

**Every `request` receives exactly one `response` naming its `id`, and nothing else.**

```
{"v":1,"kind":"response","id":"<the request's id>","status":202,"body":{"run_id":"r1"}}
```

- `status` is the HTTP status the route would have returned over the tailnet: `200`, `201`, `202`,
  `400`, `404`, `409`, `413`, `501`. The device's state machine is therefore the one it already has.
- `body` is the response body for that status, or absent when the route returns none.
- A refusal is a `response`, not an error frame:
  `{"v":1,"kind":"response","id":"…","status":409,"body":{"error":"a run is already active"}}`.
- A request the desktop cannot parse at all, or whose `route` is not in the table, is answered
  `status: 501` with `body.error` naming the unsupported route. **It is never tunnelled.**
- A device MUST NOT wait on a request with no `response`. A desktop that refuses a request before
  reaching its handler still answers, so a phone never waits on something the desktop dropped.

A `response` may be split by the `part` rule like any other downstream unit.

## What a device may NOT reach through the broker

A broker-paired phone has full desktop authority by design (`INTERFACES.md`, "Phone pairing and
application messages"), which makes the list of what it cannot reach a security statement rather than a convenience.
**The route table above is exhaustive.** Anything else is answered `501` and is not proxied,
including, explicitly:

- The retired endpoints `/api/service-account`, `/api/hardening`, `/api/shell-credential` and the retired `shell.operator_context` field are refused by the device route table.
- `POST /api/config` — machine
  state and credentials. The OS boundary is not reachable from a paired phone.
- Security-sensitive machine settings, which `INTERFACES.md` requires to
  come from a loopback request whose client process carries the operator's Windows SID. A broker
  frame is not such a request and cannot become one.
- `POST /api/update` — no install is startable from a device.
- `POST /api/host-window` and `/api/repositories`,
  legacy Chats store folder creation, renaming and deletion and any session-lifecycle route outside the table,
  notifications, operator files except a named delivered item, workspaces and
  their policy routes, and standing-grant management.
- Anything reached by a path rather than a name: there is no generic passthrough, and `route` is
  matched against the closed set above by exact string equality.

A stolen paired phone can send messages, answer questions and approval cards,
toggle tools, stop runs, see safe connection and chat state, and create, rename,
close, reopen, archive, unarchive, search or permanently delete chats. It can
delete all chats with confirmation, allow a folder when a pending approval asks,
upload chat attachments and read recorded delivered items by their identifiers.
It can also mirror and take ownership of already mirrored chats. These actions
were authorized by the operator on 2026-11-29 and 2026-11-30. Pairing revocation
is immediate. The phone gates folder approvals and Delete all behind its app
passcode until the phone locks. Its design also gates chat-scoped Run as me
behind that passcode. The desktop currently has only a folder access
switch, which remains local. The phone passcode is enforced by the phone app.
The PC enforces pairing, the closed route set and the existing request checks.

## The line a push carries (item 3cm)

A sealed push opens to `{kind, chat_id, notice}`. `notice` is one line of at most 80 characters that
says what the agent needs or what happened, written by the chat's own model, or built from the card
when the model fails or its line cannot be shown. A phone opens it with its own key and can show it
without connecting; the broker and the push services see only the ciphertext. Older desktops send
up to 200 bytes here, so a client still cuts what it shows.

A push for an approval card also carries `approval`, so that the card can be answered from the lock
screen (added 2026-12-23):

```json
{"kind":"approval_required","chat_id":"s1","notice":"Approval needed: run script","approval":{"call_id":"call-1","choices":[["once","Allow once"],["deny","Deny"]],"confirm":true}}
```

`call_id` and `choices` are the card's `call_id` and `approval_choices`, in the card's order. Answer
with the `approve` route, as from the card. `confirm` is present and true when the card carries the
confirm mark: offer no answer on the lock screen and open the card. The object is absent for a
question, for a card without choices, when it would pass 1024 bytes, and from older desktops; the
phone then opens the chat. A phone ignores fields it does not know.

A desktop sends the push only once the chat has been out of sight for five minutes. It learns what
the phone has open from `chat.open`: a phone that leaves a chat for its list sends `chat.open` with
an empty `session_id`, and one that goes to the background closes its link.

## What the desktop does today (item 2o7)

While a pairing exists, the desktop holds one broker session and answers every `request` through
the same handlers the page uses; on each connection the device receives a `snapshot` of every chat,
then `patch` and `event` units, split into `part` units over the budget. The pairing and the
desktop's identity live in memory only, so a restart of agent_b ends the pairing and the phone
pairs again.

Not yet: **pushes**. The live broker refuses the sealed push frame the desktop builds as
`malformed`, and that refusal ends the whole session, so no push is sent until the frame's shape is
confirmed with the broker repository.

The reusable device client registers push delivery on its live link after `READY`. `RegisterPush`
keeps the token forms: APNs sends its 64-hex `device_token` without a provider, while FCM sends
`provider: "fcm"` and its bounded `device_token`. `RegisterPushFID` sends `provider: "fcm"` and
the Firebase Installation ID as `fid`, with no `device_token` field.


### Durable phone submit identity (2yo)

A phone-submitted user row carries optional `request_id`, an exact copy of the submit request id, in its journal message, projected chat row, snapshots, history pages and row upserts. Sending clients use 16 random bytes encoded as 32 lower-case hexadecimal characters; legacy opaque ids remain accepted, bounded by the existing 8 MiB encoded unit ceiling. PC-authored rows omit the field. Repeating that id in the same chat is accepted without a new row or run, including after response-window eviction or restart; other request kinds retain the existing response-window behavior.

Vector `phone-submit-row`:

```json
{"data":{"cursor":{"generation":"s1-1577836800000000000","offset":4352},"operations":[{"op":"upsert","path":"/chat/message:m1","value":{"key":"message:m1","request_id":"0123456789abcdef0123456789abcdef","text":"fixture","type":"user"}}],"previous_cursor":{"generation":"s1-1577836800000000000","offset":4096},"schema_version":1,"session_id":"s1"},"kind":"patch","v":1}
```
### Capture review

Send `capture.review` with `action: capabilities` to discover support. A
supported PC returns `capability: capture.review/1` and `kinds_on`. Subsequent
requests include that capability. Existing phones keep their existing routes.
The desktop also uses the enabled `kinds` and the optional `needs_review`
count, which appears once the capture index is ready.

| Action | Other request keys | Response body |
| --- | --- | --- |
| `list` | `filter` with optional `search`, `kind`, `status`, `day` and `before` | `items`, optional `before` for the next page, `needs_review` and `kinds_on`. Newest first. `status` includes `received`, `inbox`, `waiting`, `delivered` and `taken_back`. |
| `get` | `id` | `capture`, current `fields`, field `schema` and recent `history`. The capture describes available operations and their reason when unavailable. |
| `send`, `remove`, `take_back`, `put_back` | `id`, and `revision` for a delivery change | `ok`, or a human-readable `error` on conflict. |
| `move` | `id`, `revision`, `kind` | `ok`, or a human-readable `error`. Moving an inbox capture selects a kind and waits for `send`. |
| `correct` | `id`, `revision`, `field`, `value` | `ok`, or a human-readable `error`. |
| `take_back_batch`, `put_back_batch` | `filter` with `day`, `kind` or both, or an explicit `items` list of IDs and revisions | `done`, `done_ids`, `not_done` and `failures` with each affected `id` and `reason`. |

Revisions start at zero. A delivery change from an older revision gets status
409. Once a phone has sent the capability, it can receive
`capture.review.changed` events with `id` and `revision` for its captures. Read
the affected row again when an event arrives. Capture history and fields are
untrusted data. The local desktop uses `POST /api/files/captures/review` with
the same action bodies under its browser session. Its `photo` action accepts
`small: true` for the list thumbnail. The phone photo route needs a local or
direct link even when the photo would fit in a single message.

See [capture review vectors](capture-review-v1-vectors.json).
