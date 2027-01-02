# Diagnostic telemetry — the wire schema

Item 2jg. This document **is** the contract. The allow-list in
`internal/telemetry` is generated against it, and a test fails if the product
grows an event type this document has not classified.

**The receiver is the VPS, not this repository** (item 2lr). agent_b ships the
sender and the off switch. Nothing here receives anything.
Desktop and headless hosts use the same sender, saved install identity and opt-out switch.

Capture counts use only the source and outcome vocabulary in the `feature.use` section of [the trace schema](telemetry-trace.md). Content, coordinates, place names, file names and capture IDs are excluded.

## What is never sent

No content of any kind leaves the machine. Specifically, and without exception:

- No message text, prompt text, model output, reasoning or summary.
- No tool arguments, tool output, file contents or file names.
- No paths, hostnames, URLs, email addresses, credentials or tokens.
- No chat titles, plan text, memory notes or workspace names.
- No session ids, run ids or agent names.

What is sent is **counts, durations, classes and reasons** — the shape of what
happened, never what it was about.

## The envelope

One batch is one JSON object:

```json
{
  "schema": 1,
  "install_id": "3f2a6c1e-0b44-4a1d-9c77-1e5d8a2b4f60",
  "sent_at": "2026-09-26T17:00:00Z",
  "agent_version": "v1.18.0",
  "os": "windows",
  "events": [ … ]
}
```

| Field | Meaning |
|---|---|
| `schema` | this document's version; the receiver rejects what it does not know |
| `install_id` | a random v4 UUID created when telemetry is first enabled, and **regenerated whenever the switch goes off then on again**. The broker never stores the id. A one-way keyed hash with first and last UTC day, platform and current version counts new and current installs (seen in the last seven days). It recognises returning installs without identifying the user. Hashes unseen for 90 days are deleted; a new id cannot be joined to the old. |
| `sent_at` | when the batch left, RFC 3339 UTC |
| `agent_version` | the release tag |
| `os` | the sending platform, from the receiver's fixed set (`windows`, `ios`, `macos`, `android`, `linux`); this client sends the platform it was built for |
| `build` | optional; one fixed word from the receiver's admitted set (`store`, `testflight`, `simulator`, `debug`, `release`, `direct`, `emulator`, `test`, `ci`, `candidate`) saying how this build was distributed. A release build says what it is: this repository's releases are direct downloads, so an installed release's batch carries `direct` — the receiver counts `store`, `testflight`, `release` and `direct`, and an omitted word, as a person's install. Test, debug, simulator and CI runs that send say so with `debug` (or `simulator`), which is never counted; those runs can only reach a loopback test sink, never the live address. The client never sends a word outside the admitted set: the receiver refuses the whole batch on one word it does not know |

## The events

Each event is `{"type": …, "at": …, <fields>}`. `at` is RFC 3339 UTC truncated
to the second.

### `run.stopped`

| Field | Type | Meaning |
|---|---|---|
| `reason` | string | one of the fixed stop reasons (item 2iw); never free text |
| `turns` | int | |
| `total_ms`, `model_ms`, `tool_ms`, `waiting_ms`, `compaction_ms` | int | item 2ji's buckets |
| `retry_wait_ms` | int | total first-byte wait of failed attempts in milliseconds, 0–604800000 |
| `prompt_ms`, `generation_ms` | int, **optional** | absent when the server reported no timings — **absent, never zero** |
| `retries`, `compactions`, `empty_replies`, `repeated_calls` | int | |
| `model_calls`, `tool_calls` | int | how many model calls the run made and how many tool results came back |
| `model_class` | string | `local` or `remote`; never the model name, endpoint or connection id |

`end` (item 3cd) is proposed and dropped until the intake admits it: one word for how the run ended,
`finished`, `stopped_by_person`, `app_closed` (the app was quit, restarted or updated under it) or
`failed`, whose cause is `reason`.

Four fields (item 3cs) are proposed and dropped until the intake admits them. Each is one word from
a closed list, read on this PC from the connection's settings; the name it was read from stays here.

| Field | Words |
|---|---|
| `model_family` | `qwen`, `llama`, `gpt-oss`, `mistral`, `gemma`, `deepseek`, `phi`, `claude`, `gpt`, `other` |
| `size_band` | `<8B`, `8-15B`, `16-40B`, `41-80B`, `>80B`, `unknown` when the name states no size |
| `context_band` | `<32k`, `32-64k`, `64-128k`, `128-256k` (262144 included), `>256k`, `unknown` |
| `server_kind` | `llama.cpp`, `vLLM`, `Ollama`, `OpenAI-compatible`, `anthropic-messages`, `other` |

```json proposed-vector:run.stopped
{"type":"run.stopped","at":"2026-12-22T21:00:00Z","reason":"done","turns":1,"total_ms":1500,"model_ms":1000,"tool_ms":100,"waiting_ms":400,"compaction_ms":0,"retry_wait_ms":0,"retries":0,"compactions":0,"empty_replies":0,"repeated_calls":0,"model_calls":1,"tool_calls":1,"model_class":"local","model_family":"qwen","size_band":"16-40B","context_band":"128-256k","server_kind":"llama.cpp"}
```

The timing buckets appear as top-level integer millisecond fields in the batch. In the local journal the same measured fields are grouped under `time`. Optional model timings are omitted when unavailable.

`skills_disabled` means a queued request required a skill that was switched off at run start. The selected agent, skill name and settings text stay out of the event.

`cycle` also covers empty replies that reach the task-reminder limit. The local journal records that case as `tasks_stuck`.

```json vector:run.stopped
{"type":"run.stopped","at":"2026-10-04T21:00:00Z","reason":"done","turns":1,"total_ms":1500,"model_ms":1000,"tool_ms":100,"waiting_ms":400,"compaction_ms":0,"retry_wait_ms":0,"retries":0,"compactions":0,"empty_replies":0,"repeated_calls":0,"model_calls":1,"tool_calls":1,"model_class":"local"}
```

### `tool.result`

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the tool's registered name, from the fixed list of twenty |
| `ok` | bool | |
| `ms` | int | |
| `class` | string, optional | present only when `ok` is false: the error's class, from the fixed list below. Never the error text. |
| `refusal` | string, optional | Fixed reason for a failed argument check. Omitted on success. Older clients send only the class. |

Accepted refusal words by tool

- Any tool supports `arguments_json`, `arguments_object`, `reference_only`, `other`.
- `remember` supports `owner_missing`, `note_empty`, `evidence_mixed`, `destination`, `scope_missing`, `scope_invalid`, `project_missing`, `project_ambiguous`, `evidence_untrusted`, `evidence_missing`, `reference_unknown`, `reference_scope`, `record_owner`, `record_name`, `record_operation`, `record_exists`, `fact_bytes`, `fact_line`, `fact_label`, `fact_pair`, `fact_ambiguous`, `fact_full`, `fact_revision`, `fact_reference`, `fact_conflict`, `replacement_missing`, `replacement_ambiguous`, `replacement_scope`.
- `process` supports `action_missing`, `action_invalid`, `start_only`, `command_missing`, `command_denied`, `outside_folder`, `operator_denied`, `process_limit`, `id_missing`, `id_unknown`, `input_missing`, `input_closed`, `executable_required`, `launch_conflict`, `executable_invalid`, `arguments_invalid`, `argument_invalid`, `launch_size`, `directory_invalid`, `environment_invalid`, `environment_key`, `environment_value`, `environment_duplicate`, `environment_option`, `folder_missing`, `launch_relative`, `argument_relative`, `path_count`, `path_relative`, `directory_missing`, `path_missing`, `program_invalid`, `program_missing`, `interpreter`, `program_denied`.

Use `other` for an unclassified invalid argument. A reason never includes argument values, names, references, paths or error text. The receiver must admit these words before clients include this field in uploads.

Error classes: `exit_nonzero`, `invalid_args`, `not_found`, `timeout`, `denied`,
`too_large`, `network`, `parse`, `cancelled`, `bad_request`, `unavailable`, `internal`. `internal` means the harness itself failed; a command
that ran and returned a non-zero exit status is `exit_nonzero`.

The released receiver admits a closed set of registered names for `tool.result`.
The installed client keeps `ask_photo` results local until the receiver admits
that name. Unregistered model-supplied names have no representation in this record.

```json vector:tool.result
{"type":"tool.result","at":"2026-10-04T21:00:01Z","name":"read_file","ok":true,"ms":12}
```

```json vector:tool.result.failure
{"type":"tool.result","at":"2026-10-04T21:00:02Z","name":"read_file","ok":false,"ms":5,"class":"not_found"}
```

### `error`

| Field | Type | Meaning |
|---|---|---|
| `where` | string | the fixed subsystem label already on the event |
| `class` | string | as above |
| `stack_tree` | object, optional | only when `class` is `crash`; one executable identity and bounded numeric frame addresses/offsets, with no symbols or text |

```json vector:error
{"type":"error","at":"2026-10-04T21:00:03Z","where":"config","class":"internal"}
```

An operational error without a more specific classification uses `internal`. The admitted subsystem labels are `id_record_read`, `id_record_prepare`, `id_record_write`, `id_record_replace`, `signature_verify`, `mailbox`, `event_log`, `project_instructions`, `agent_connection_change`, `hardening`, `config`, `chat_export`, `projection`, `budget`, `tool_history`, `link`, `handshake`, `push` and `request`. A host-window crash can also use `host_window_procedure`.

Profile ID reservation uses the fixed `where` labels `id_record_read`, `id_record_prepare`, `id_record_write` and `id_record_replace`. Its `class` is one of `invalid_args`, `denied` or `internal`. The event contains no identifiers or file details.

Startup signature verification uses `where: signature_verify` and `class: internal` when the verifier fails. It sends no file names, signing identities or error messages.

A crash tree contains one executable (`uuid` is the first 16 bytes of its SHA-256,
`name` is only its file name), at most 16 threads and 50 numeric frames per thread,
and a fixed termination-reason slug. The 16 KiB tree cannot contain a function
name, path, message, argument, window state, journal position, chat id, or other
free text. Resolve an offset against the matching released executable. Runtime-
fatal stderr without absolute program counters stays local and is not sent.

### The flight recorder's events

`trace`, `run.summary`, `model.perf`, `tool.perf`, `model.behaviour`,
`budget.drift`, `compaction`, `chat.open`, `approval.wait`, `model.refused`,
`connection.state`, `update`, `settings.shape`, `header.state`, `chat.restore_failed`,
`app.start`, `app.lifecycle`, `page.health`, `link.health`, `link.session`, `link.handshake`,
`direct.attempt`, `startup.stopped`, `first_run.step`, `first_run.score`, `route.use`, `install`, `resource`, `feature.use`, `model.retry`, `model_retry`, `run.not_sent` and
`credential.setup` (items 2pw, 2q6, 2q7, 2xl, 34d, 380) are
specified in [`docs/telemetry-trace.md`](telemetry-trace.md), with their fields,
their vectors and their allow-list. With the three above, these are every event
this PC sends; a test fails when this list, that document's allow-list and the
sender's own differ. They are built per run or per change, never
per request. With anonymous diagnostics on, `trace` is sent automatically for a
run that exhausts context, fires a detector, has two tool errors, calls an
unoffered tool, is refused by the model server, or is stopped by the person.
Clean runs do not send a trace, and no trace leaves while diagnostics are off.
These events carry the model's file name, the server's error type word and the
registered tool names, and nothing else that is a name.

## Everything else is dropped

Every other event type the product emits is classified **dropped**, and the
classification is explicit rather than implied by absence. The classification
test in `internal/telemetry` fails if the product emits a type this document has
not named in either list.

Windows sends `chat.open` with bucketed elapsed milliseconds, source and status only. Phone timing details and origin await intake support in [the trace schema](telemetry-trace.md). `app.speed` (item 3cd) remains withheld.

Dropped: `model.delta`, `model.progress`, `model.request`, `model.response`,
`model.unreachable`, `model.reachable`, `model.busy`, `model.tool_call_fault`,
`delegate.usage`, `stage`, `budget`, `message.appended`, `message.updated`,
`message.removed`, `message.queued`, `messages.reminted`, `tool.call`,
`tool.progress`, `tool.toggled`, `agent.tools`, `compaction.summary`, `session.created`,
`session.closed`, `session.reopened`, `session.renamed`, `session.reset`,
`session.updated`, `session.restore_failed`, `chat.named`, `chat.deleted`,
`chat.list.snapshot`, `chat.list.patch`,
`run.queued`, `run.started`, `run.stopping`, `run.resumed`, `run.labeled`, `run.replaced`,
`run.aborted`, `approval.required`, `approval.explanation`, `approval.decided`, `cycle.detected`, `command.checked`,
`policy.approved`, `policy.denied`, `policy.revoked`, `workspace.conflict`,
`workspace.bound`, `memory.noted`, `memory.cleared`, `memory.flushed`,
`project.instructions_loaded`, `connection.probed`, `connection.health`, `connection.discovering`, `probe.request`,
`config.changed`, `shell.identity`, `shell.credential`, `shell.grant`,
`shell.grant_lapsed`, `service.identity_unavailable`, `file.grant`,
`file.grant_lapsed`, `operator.context`, `ui.error`,
`subscriber.dropped`, `log.retention`, `hook.ran`, `item.done`, `item.stuck`, `plan.done`,
`c.job`, `stats.cleared`, `files.delivered`, `images.generated`, `navigation.started`,
`navigation.measured`, `navigation.suppressed`, `navigation.document_started`,
`navigation.document_completed`, `notification.failed`, `notification.changed`,
`scheduled.finished`, `scheduled.jobs_changed`, `credential.needed`,
`update.changed`, `app.close_asked`, `speech`, `attachment.ocr_progress`,
`agent.connection_change`, `tool.unoffered`, and `projection.patch` and `snapshot` — which carry
the whole conversation as a client reads it, and are the two most important
names on this list.

### Retired

`item.done`, `item.stuck`, `plan.done` and `c.job` are retired. They belonged to
the planning surfaces the product no longer has; no client emits them, and they stay
on the dropped list above only so that an old journal replays without a surprise. The
intake may drop them, and this document defines no vector for them, so the release
preflight never posts one.

## Redaction

Applied to every string field before it leaves, as a belt against a class name
or reason that turns out to carry more than it should:

| Pattern | Becomes |
|---|---|
| an absolute path | `<path>` |
| a URL | `<host>` |
| a bare hostname or IP | `<host>` |
| an email address | `<email>` |
| a long token-shaped run of characters | `<token>` |

Any remaining string is cut to 200 characters.

## Sending

- A batch leaves every **5 minutes**, or as soon as **200 events** have
  accumulated, whichever comes first.
- At startup, the consented settings shape and parked batches are sent by the
  same sender without waiting for the first periodic flush. Ordinary settings
  saves retain pending batches while the endpoint, identity and profile agree.
- A batch is at most **64 KB**. A batch that would exceed it is split.
- What has not left when the app exits is queued the same way and leaves after the
  next start, so a run the exit ended is still reported.
- When the endpoint is unreachable the batch is queued on disk under the data
  root. The backlog is bounded to **24 hours**; older batches are dropped oldest
  first, with a log line saying how many.
- The Windows release has access to the configured endpoint when it runs from
  the standard installation and uses its standard configuration and data root.
  The headless Linux and macOS binaries built by the publisher also have access.
  The default endpoint is `https://broker.agentb.app/v1/telemetry`.
- Development builds, candidate runs and disposable installations can send only
  to a configured literal HTTP loopback sink. The same restriction applies
  whenever fixture mode is set. These batches carry `X-Agentb-Synthetic: 1`,
  say what they are with `build: debug`, follow no redirects, and have no
  persistent queue.
- A receiver refusal (any 4xx, including 429) is dropped and counted rather
  than queued for retry. The count is present only in Export diagnostics.

## Off means off

The switch is in **Settings → About**: *Send anonymous diagnostics*, on by
default.

Off does not mean "sends less". Off means:

- the event-bus subscriber is **detached**, so nothing is collected;
- the on-disk queue is **deleted**;
- the sender is **not running**.

This is tested as an absence, not as a flag: with the switch off, the bus has no
telemetry subscriber, the queue directory does not exist, and no batch is ever
handed to the transport.

Turning it back on issues a **new** install id.

Settings → About shows the destination host beside the toggle. Export
diagnostics carries the count of receiver-refused batches, not their contents.

## Desktop links (item 3db)

Both ends use the existing `link.handshake`, `link.session`, `direct.attempt` and `route.use` records. These report fixed stages, outcomes, route words, counts and timings. Machine names, addresses, roster and ticket data, request paths and window contents stay out of these records.

## Which route a phone's session took (item 3ct)

`route.use` goes with the record of an ended session: one event for each route used since the last one.

- `route`: `lan`, `direct` or `relay`.
- `count`: sessions that came to it, 1 to 10000.
- `ms`: the median time from starting to connect until it carried the session, over the latest 64.

No address, network name or port is ever in it.

```json vector:route.use
{"type":"route.use","at":"2026-12-23T00:00:00Z","route":"lan","count":3,"ms":420}
```

Proposed for the receiver before the desktop sends it (block 751).
`lan.state` carries one `state` after startup and on state changes:
`on`, `blocked`, `public_network`, `port_unavailable`, `off`,
`firewall_unreadable` or `profile_unreadable`. It carries no interface,
rule, program or network identifier.

## Capture routing

Proposed for the receiver before the desktop sends it (block 770).
`capture.routed` carries a shipped kind (`invoice`, `receipt`, `label`,
`vehicle`, or `other`), an outcome (`delivered`, `waiting`, or `inbox`),
one fixed failure class when applicable, a count and elapsed seconds.
It carries no field, name, path, image, or document identifier.
API routes use fixed classes for service refusal, sign-in refusal, no reply,
rate limiting, service error, unavailable or changed service, pending review,
unconfirmed lookup, and an invalid or disallowed request (block 772).

## Dictation on a phone (item 3da)

`dictation.use` is sent by the phone apps, never by this PC: one event when a dictation ends.

- `outcome`: `sent`, `cancelled`, `refused_permission` or `failed`.

Nothing that was said, its length or its language is in it.

```json
{"type":"dictation.use","at":"2026-12-23T00:00:00Z","outcome":"sent"}
```

## Checks before a scheduled run (item 3dd)

`schedule.check` counts, for the hour, how many of these checks started a run, found nothing or failed: `ran`, `nothing`, `failed`. It names no service, job or path. Its form is in [the trace schema](telemetry-trace.md); this PC sends it once the receiver accepts it.

## Pocket on a phone (item 3d9)

`pocket.use` is sent by the phone apps, never by this PC: one event when a use of a Pocket part ends.

- `part`: `clipboard`, `tasks`, `places`, `look`, `network` or `confirm`.
- `outcome`: `done`, `refused`, `declined`, `expired` or `failed`.

Nothing that was read, shown or confirmed is in it.

```json
{"type":"pocket.use","at":"2026-12-23T00:00:00Z","part":"clipboard","outcome":"done"}
```

## Where a start or an install stopped (item 3cx)

`startup.stopped` is sent once, by the first start after one that did not end cleanly or after an install that failed.

- `phase`: `install` or `startup`.
- `step`, the last step that had begun. Install: `verify`, `stop_old`, `copy`, `register`, `start`, `other`. Startup: `config`, `data`, `listen`, `window`, `page`, `ready` (it stopped after it was up).
- `failure_class`: `access`, `locked`, `disk_full`, `network`, `timeout`, `signature`, `port_busy`, `settings`, `process_exit`, `crash`, `other`.

Each step is kept in `startup-step.json` in the data folder, one small file written over as the start goes on and removed by a clean exit. No message, path or version is sent.

```json vector:startup.stopped
{"type":"startup.stopped","at":"2026-12-23T00:02:00Z","phase":"startup","step":"listen","failure_class":"port_busy"}
```

First run (3cx, server O180) sends `first_run.step` when leaving a step. `step`: opened, way_chosen, detect, address, key, models_listed, model_chosen, download, test, score_shown, connected, first_chat. `outcome`: done, failed, left. `ms`: 0–86400000. `way`: this_pc_detect, this_pc_enter, this_pc_install, remote (required except opened and way_chosen left). Failed steps require `failure_class`: unreachable, tls, auth, http_4xx, http_5xx, timeout, refused_params, model_missing, no_model, network, disk_full, access, low_memory, other. Optional `found` 0–50 on detect, `address_fixed` boolean on address, and `key_needed` boolean on models_listed. No addresses, keys or model names.

```json vector:first_run.step
{"type":"first_run.step","at":"2026-12-23T00:00:00Z","step":"opened","outcome":"done","ms":4200}
```

`first_run.score` is sent for a finished local quick test from setup or Settings. Formula and bands are documented in SCORE.md and match server O180. Formula 1–999, score 0–9, speed and first_answer 0–8, context and memory 0–7, tools 0–10, prompt under_1k|1k_4k|4k_16k|over_16k, load cold|warm.

```json vector:first_run.score
{"type":"first_run.score","at":"2026-12-23T00:01:00Z","formula":1,"score":7,"speed":5,"first_answer":6,"context":4,"tools":9,"memory":3,"prompt":"1k_4k","load":"warm"}
```

## Install and setup diagnostics (397)

These schema 1 event types carry the normal type and at fields. No messages, addresses, paths, identifiers, models, request values or server text are allowed. The Windows client sends retained update.stall records when its diagnostics sender starts.

### `install.result`

A retained failure has action install|update|uninstall, stage download|verify|stop-old|copy|register|start, outcome ok|failed|cancelled, failure_class none|access|locked|disk_full|network|timeout|signature|port_busy|settings|process_exit|other, from and to (numeric vN.N.N or unknown), duration_ms (0–86400000).

Linux records a missing desktop authorization program as `settings` and refused authorization as `access`. A failed restart reports `failed_restart` on the update event. The matching install result distinguishes a process that exited from a readiness timeout. Only the local progress file contains the recovery message.
- `setup.step` has step opened|address_entered|models_listed|model_chosen|test_sent|test_answered|connection_saved|first_chat_sent, outcome ok|failed, server_kind llama.cpp|vLLM|Ollama|OpenAI-compatible|unknown, failure_class none|unreachable|tls|auth|http_4xx|http_5xx|timeout|refused_params|model_missing|other. Only refused_params includes field temperature|top_p|top_k|min_p|seed|max_tokens|max_completion_tokens|presence_penalty|frequency_penalty|repeat_penalty|reasoning_effort|stream_options|tools|tool_choice.
### `update.stall`

`from` and `to` carry numeric versions or `unknown`. `reason` is one of `auto_update_off`, `user_postponed`, `run_in_progress`, `download_failed`, or `other`. Auto check is distinct from automatic installation. An unanswered offer does not prove a postponement. Closing or rechecking with an outstanding offer is not evidence of a stall. Only observed blockers emit this event.

At most 64 local entries survive. A data purge removes them. Setup collection requires diagnostics to be on. Delivery requires consent and acknowledgement before clearing an entry. The install event keeps the existing step, class and versions. For a failed install or update with a recorded cause, install.result carries the details of the same attempt at the same time. Its acknowledgement clears that slot. Count attempts once using install. An accepted batch clears the corresponding slot. Existing install successes without a phase use step finish.

Windows records window.reload locally in the launcher log. Only kind is proposed for intake. Duration stays local.
