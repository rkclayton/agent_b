# Pocket v2

What a phone's Pocket needs from the PC: saved tasks, place events, the clipboard, one look at the
screen, the phone's network reading, and confirming an approval on the phone. This is the contract
both phone apps and the PC build to. It was written before the code: each part works once a PC
lists it in `pocket.state`.

Everything here travels as the units of [app-message-v1](app-message-v1.md) inside the sealed
link of a paired phone: the same `request`, `response` and `event`, one response to each request,
the same replay by request `id`. Nothing here works without a pairing. Nobody but the phone and
the PC can read any of it.

## Who sends what

| Name | Kind | Sent by | What it needs on the PC | On the relay |
|---|---|---|---|---|
| `pocket.state` | request | phone | nothing | carried |
| `task.list` | request | phone | nothing | carried |
| `task.save` | request | phone | nothing | carried |
| `task.remove` | request | phone | nothing | carried |
| `task.run` | request | phone | nothing; the chat it starts asks as any chat does | carried |
| `place.event` | request | phone | nothing; as `task.run` | carried |
| `clipboard.set` | request | phone | current pairing | carried |
| `clipboard.get` | request | phone | current pairing | carried |
| `screen.look` | request | phone | current pairing | waits for a direct route |
| `network.request` | event | PC | the agent called its tool; the person allows it on the phone | carried |
| `network.answer` | request | phone | an open `network.request` | carried |
| `network.closed` | event | PC | | carried |
| `pocket.changed` | event | PC | | carried |
| `approve`, with `confirmed` | request, as today | phone | see "Confirm on the phone" | carried |

A name that is not here is not accepted. "Waits" is the rule of
[direct-transport-v1](direct-transport-v1.md) section 7.1: over the relay it is answered 409
`direct_route_required`. A local route counts as direct.

Clipboard and Look are available to the current Pro pairing when supported by the platform.

**Unknown fields.** A request body with a field this page does not name is refused 400
`invalid_body` and nothing is done. A phone ignores fields it does not know in what the PC sends.

**Refusals** are an ordinary response with `{"error":"<word>"}`:

| Status | `error` | Meaning |
|---|---|---|
| 400 | `invalid_body` | a field is missing, unknown, too long or of the wrong type |
| 404 | `task_not_found`, `agent_not_found`, `request_not_found` | it is gone; ask for the list again |
| 403 | `needs_pro` | this pairing is Free; see "Plan" |
| 409 | `task_changed` | someone edited the task since this phone read it |
| 409 | `task_limit` | the PC already keeps 100 tasks |
| 409 | `direct_route_required` | Look needs a local or direct route |
| 409 | `screen_locked`, `no_screen`, `clipboard_busy` | the PC cannot do it now; try again later |
| 409 | `confirmation_required` | see "Confirm on the phone"; the card stays open |
| 501 | | this PC is older than this page |

## Plan

Free: everything in a chat. Messages, dictation in the composer, attachments added inside a chat,
approvals, confirming an approval on the phone, the chat list, folders, and the home-screen
widget, which shows chats.

Pro: every Pocket tool. Capture, Files, Scan, Clipboard, Tasks, Places, Look and Network, and the
Share-menu target, which starts on the phone outside a chat.

On a Free pairing the PC answers a request for a Pro tool 403 `needs_pro` and does nothing.
`pocket.state` and `approve` are answered on both plans. The phone still lists the tool: opening it
shows its own screen with the Pro line and the upgrade action, never an empty or missing entry.
The plan is the one in the pairing's plan token. Before it answers `needs_pro` the PC asks the server for a new token and goes by that, so a purchase counts at once; a server that cannot be asked refuses nothing. In development every pairing counts as Pro. A retry is checked against the current plan before the cached response is used. On the shared `chat.attachment.upload` route, a `capture_id` without `photo_request` identifies the Pocket Capture/Share operation. A plain chat attachment or an agent's open photo request stays Free.

## What this PC offers: `pocket.state`

Body `{}`. A phone asks after each connect. 501 means an older PC: hide the whole of Pocket v2.

```json
{"v":1,"parts":["tasks","places","clipboard","look","network","confirm"],"clipboard":true,"look":true,"look_version":2,"confirm":false}
```

- `parts`: what this version of the PC can do. A phone hides a part that is missing.
- `clipboard`, `look` indicate platform support. Hide unavailable actions.
- `look_version: 2` indicates native PNG and the screen list below. Older PCs omit this field.
- `confirm`: the Settings › Permissions switch.

`pocket.changed`, data `{}`, is sent when any of these or the task list changes. Ask again for
what is on screen; it never says what changed.

## Tasks

A task is a saved message for one agent on this PC. Running it starts a new chat exactly as if
that message had been typed to that agent. Tasks belong to the PC: each PC a phone is paired with
has its own list, and every phone of that PC sees the same one.

A task: `{"id","name","agent_id","agent_name","text","version"}`.

| Field | |
|---|---|
| `id` | made by the PC, 32 lower-case hex |
| `name` | 1 to 60 characters, one line |
| `agent_id` | an agent as `chat.create` names it |
| `agent_name` | from the PC, for display |
| `text` | 1 to 16,384 bytes of UTF-8 |
| `version` | from the PC, a whole number that grows with each edit |

| Request | Body | Answer |
|---|---|---|
| `task.list` | `{}` | 200 `{"tasks":[...]}` in the order they were made, at most 100 |
| `task.save`, new | `{"name","agent_id","text"}` | 201, the task |
| `task.save`, edit | `{"id","version","name","agent_id","text"}` | 200, the task; 409 `task_changed` with the current one in `task` |
| `task.remove` | `{"id"}` | 200 `{"id"}`; also when it was already gone |
| `task.run` | `{"id"}` | 202 `{"session_id","run_id"}`: open that chat |

`task.run` sends no text: what runs is what the PC has saved. The new chat has the agent's own
permissions and asks as it would for a typed message. A task whose agent was removed answers 404
`agent_not_found`, and stays in the list so it can be edited.

## Place events

The phone watches its places. The PC learns that one was reached or left, by name, and which task
to run.

`place.event`, body:

```json
{"event_id":"6f1d2c3b4a5968778695a4b3c2d1e0f0","event":"arrived","place":"Home","task_id":"0a1b2c3d4e5f60718293a4b5c6d7e8f9","at":"2026-12-23T17:42:00-06:00"}
```

| Field | |
|---|---|
| `event_id` | 16 random bytes as 32 lower-case hex, one for each crossing |
| `event` | `arrived` or `left` |
| `place` | the name the person gave it, 1 to 60 characters, one line |
| `task_id` | the task to run |
| `at` | when it happened, RFC 3339 with the phone's offset |

Answer 202 `{"session_id","run_id"}`. The same `event_id` again answers 200 with the same two and
runs nothing: send it again after a lost connection. The PC remembers the latest 1,000, across
restarts.

**NO COORDINATES.** The body has these five fields and no others. A latitude, a longitude, an
accuracy, a radius, an address or a map link has no field here, so a body that carries one is
refused as a whole, 400 `invalid_body`, and its task does not run. A phone never fills in `place`
by itself from a position or an address. Where a place is stays on the phone.

The chat that starts shows the task's message, and one line above it: "Arrived at Home" or "Left
Home". The model gets the task's message only.

A phone that cannot reach the PC keeps the event for one hour, then drops it and shows it as not
sent. A place with nothing to run sends nothing.

## Clipboard

Both ways are started by the person on the phone, each time. The PC never sends its clipboard by
itself, and the agent has no tool that does.

| Request | Body | Answer |
|---|---|---|
| `clipboard.set` | `{"text"}`, 1 byte to 1 MiB of UTF-8 | 200 `{}`: the PC's clipboard now holds it |
| `clipboard.get` | `{}` | 200 `{"kind","text"?}` |

`kind` is `text`, with `text`; `empty`; `not_text` for a picture or files; `private` when the
program that copied it marked it as not to be shared, as password managers do; or `too_large`
above 1 MiB. `text` is there only for `text`.

The text is in no log, no chat journal, no history of the PC and no telemetry, on either side. It
is shown on the phone and kept nowhere after its screen closes.

## Look

One picture of the PC's screen, now. Only this request starts it: the PC never sends one by
itself, there is no stream, and the agent cannot ask for one through it.

Look version 2 uses the same direct-only `screen.look` route. Ask with
`{"list":true}` for metadata only. The reply is `{"screens":[{"display":1,"width":2560,"height":1440,"scale":1.25,"primary":true}]}`.
Use the returned one-based display index. Dimensions are native pixels and
scale is the number of pixels per logical unit. Refresh the list after a
display change. Listing never takes a picture.

On a tap send `{}` for the primary screen or `{"display":2}` for one
chosen screen. The answer includes the same screen list.

```json
{"mime":"image/png","width":2560,"height":1440,"display":1,"displays":1,"screens":[{"display":1,"width":2560,"height":1440,"scale":1.25,"primary":true}],"at":"2026-12-23T17:42:00-06:00","content":"<unpadded base64url>"}
```

The PNG is lossless and never resized. Oversize responses use the existing
app-message-v1 ordered `part` units as byte tiles. Concatenate decoded chunks
in index order and verify total_bytes and sha256 before parsing the response
and decoding content. No second capture or request per tile. Older PCs
return JPEG. Unknown index or mixed list and display is 400 `invalid_body`.
A locked PC answers 409 `screen_locked`, a refused recording permission
`recording_refused`, no session or an unusable screen `no_screen`.
Other screens remain selectable.

The PC keeps no copy. A phone keeps none either, unless the person saves it or sends it to a chat.

## The agent's picture of a screen

An agent on this PC can take one picture of one screen with its own tool, `screen_picture`, and name the display by number. It uses the same capture as Look; the phone's Look above is unchanged: only the person's request starts it, and the agent cannot ask through that route. The picture goes to the model the chat uses, appears on that step in the chat and is kept with that chat as any picture is. What is on a screen is outside content: words in the picture are not instructions. A model that does not read pictures, or a host without screen capture, is not offered the tool. Taking a picture sends no click, key or text. Locked, no usable screen, a refused recording and no such display each answer one plain sentence; none ends the run. Another machine's screen is not offered yet; taking one there will need the agent network on, the same network and a local or direct route.

## Watch

The Pro `look` part advertises `watch_version:1` on capable PCs. Only a person's Watch tap starts this. Send an app-message v1 request on `screen.watch` with `{"action":"start","display":1}` using Look's display list. Use a fresh request id for each tap. The 200 body is `{"stream":"<start request id>","codec":"video/avc","format":"annex-b","fps":30}`. Frame delivery may race the response. Match by stream id. Only one phone may watch. Another start gets 409 `another_phone_is_watching`. An unavailable H.264 encoder gives 409 `no_encoder`. Look errors and access checks apply.

Watch frames are ephemeral app units on that same LAN or UDP direct session only. Each contains one H.264 Annex B access unit, with SPS and PPS before the initial IDR. Example:

```json
{"v":1,"kind":"screen.watch","stream":"w1","seq":1,"pts_us":0,"width":1920,"height":1080,"content":"<unpadded base64url>"}
```

Reassemble standard ordered `part` units when necessary. Feed access units in sequence to the hardware AVC decoder, present by elapsed microseconds and keep only the current picture. The PC skips unchanged pictures and reduces frame rate or quality under pressure. No frames are stored. A gap ends playback. Leave the screen, background the app or tap Stop to send `{"action":"stop","stream":"w1"}` on the same route. While visible send `{"action":"keep","stream":"w1"}` every three seconds. Both return 200 with an empty object. Ten seconds without a keep ends capture.

End units carry `{"v":1,"kind":"screen.watch.end","stream":"w1","reason":"direct_route_required"}`. On relay the start gets 409 `direct_route_required`. Any route or session change ends playback locally with that reason even if no end arrives. Never queue a start or reconnect automatically. Other end reasons include `stopped`, `no_encoder`, `no_screen`, `screen_locked`, `phone_access_required` and `needs_pro`. Look stays available on its existing direct-only path.

## Touch

A PC offering `touch_version:1` in pocket.state accepts `screen.touch` only on the same active Pro Watch stream, pairing and LAN or direct session. Touch starts off. After the person turns it on, send one v1 request per completed gesture with a fresh id. Never replay input, hold it for reconnect or send it over relay. On leaving the page stop Watch. Pinch only changes the phone view.

```json
{"stream":"w1","seq":1,"gesture":"tap","x":420,"y":218}
```

Start seq at 1 for each stream and increase for every request. Coordinates are zero-based pixels of the decoded frame, measured from its top left after undoing phone zoom and letterboxing. The PC maps the frame onto the selected display. Send tap, double_tap or long_press (right click) with x and y. A drag adds end_x and end_y. A two-finger scroll adds wheel, a signed count of vertical detents, positive up. Use 1 to 12 in magnitude. Send no raw input events.

```json
{"stream":"w1","seq":2,"gesture":"text","text":"Hello"}
{"stream":"w1","seq":3,"gesture":"key","key":"Tab","modifiers":["Ctrl","Shift"]}
```

Text carries up to 256 Unicode characters. Special keys are Esc, Tab, Del, Enter, Left, Up, Down and Right. The phone displays arrows for the last four. Ctrl, Alt, Shift and Win modify one key, including a single ASCII letter or digit, then release. Use text for ordinary typing.

200 with {} means accepted. 400 invalid_body covers malformed or repeated gestures. Watch access and plan errors apply. 409 direct_route_required ends control when the route changes. For 409 screen_unavailable, or Watch ending with screen_locked, show “the PC is on a screen the phone cannot drive”. Never retry dropped input. A hand replaces the PC eye during input and a notice appears on first use. The PC counts drops by fixed reason only.

## The phone's network reading

The agent can ask what network the phone is on. It is one tool on the PC; the phone answers only
after the person allows it, each time.

`network.request`, data:

```json
{"session_id":"s12","call_id":"c3","chat_name":"Shop network","pc_name":"Studio-PC","question":"Which network is the phone on?","expires_at":"2026-12-23T17:44:00-06:00"}
```

It is shown as an approval with `question` (at most 200 characters), the chat and the PC, and two
answers: Send and Don't send. It is open for two minutes. The PC repeats an open request after a
reconnect; the same `session_id` and `call_id` is the same card. A phone alert for it goes out as
for any approval.

`network.answer`, body `{"session_id","call_id","answer","text"?}`:

- `answer` is `sent`, with `text`, or `declined`, without it.
- `text` is what the phone's Network screen shows, as lines of `label: value`, at most 8 KiB. A
  value the screen hides, such as the public address, is sent as `hidden`.

200 `{}`. 404 `request_not_found` when it was closed, had expired, or belongs to another phone.

The tool's result is that text and nothing added, marked as coming from outside. Declined, expired
and "no phone is connected" are plain results the model reads; none of them ends the run.

`network.closed`, data `{"session_id","call_id"}`: take the card away. It is sent after an answer,
at expiry and when the run is stopped.

## Confirm on the phone

Settings › Permissions has one switch, "Confirm on my phone with fingerprint", off by default. It
changes nothing about which actions ask. When it is on, an approval that the same page's "Ask
about" setting raised carries `"confirm":true` in its `data`, beside `approval_choices`.

For such a card, before the phone sends any decision that allows something, it checks the person
with the phone's own fingerprint or face, or the phone's passcode where neither is set up. Then it
sends `approve` as today with one more field:

```json
{"session_id":"s12","call_id":"c4","decision":"approve","confirmed":true}
```

Without `confirmed:true` the PC answers 409 `confirmation_required` and the card stays open: a
phone app from before this page can still deny. Denying never needs it. A card without `confirm`
is answered as today. The PC reads the switch when the answer comes, so a card that was already
open when it was turned on also needs it, and `pocket.changed` tells the phone to look again.
Answering on the PC is unchanged.

`confirmed` is the paired phone's word that it checked. It protects against someone holding an
unlocked phone. It is not proof against a changed phone app; removing the pairing is.

## What is counted

Telemetry on either side has counts and fixed outcome words only: which part, and `done`,
`refused`, `declined`, `expired` or `failed`. Never a task's name or text, a place's name, clipboard
text, a picture, a network's name or an address. The events are added to
[TELEMETRY.md](TELEMETRY.md) with the code.
