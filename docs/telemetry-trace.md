# The flight recorder — trace schema

Items 2pw and 2q6. This document **is** the schema for the flight recorder's
events. The PC builds them in `internal/recorder`; the broker and the phone
build from this file. A test parses every vector below and checks it against
the PC's own builder, so the two cannot drift apart.

Add an event or field to this document first, admit it at the broker second,
and send it from a client third. Do not add an event that feeds no number on
the broker's scorecard.

`docs/TELEMETRY.md` is the envelope, the batch rules and the off switch; it
applies here unchanged. This file adds event types to it.

## What is never in a trace

The recorder stores no text. Not of a message, an argument, a tool result, a
path, a host, a chat title, or a name. Specifically:

- A tool argument is its **key**, its value's **length** in characters, and an
  8-hex **HMAC** of the value under a salt made for that run. The salt never
  leaves the process, so the HMAC says "the same value as before" and nothing
  else. A key that is not a plain lowercase identifier is sent as `<key>`.
- The model's output is reduced to one number, `repeat_4gram_ratio`: the share
  of its word 4-grams that repeat an earlier one.
- The prompt is reduced to `prompt_template_hash`: 8 hex of the SHA-256 of the
  base system template, so a template change is visible and its text is not.
- A local model's id is its **file name** only, never its folder.
- No id is longer than 8 characters. `run` and `report_id` are random and
  cannot be joined to a chat, a session or an install.
  The broker never stores the install id. It counts installs with a one-way keyed hash, retaining the first and last UTC day seen, platform and current version to count new and current installs. It can recognise a returning install without identifying its user. An install is current if seen in the last seven days; a hash not seen for 90 days is deleted. Turning diagnostics off and on creates a new id.

## Where it is kept

Every run of every chat is recorded, whether or not anonymous diagnostics are
on, in memory: the last **20 runs per chat** and **256 KiB** in all, oldest run
evicted first. One run keeps at most 32 KiB of spans; later spans are counted
in `spans_dropped`. Each event costs the same however much is stored: a span is
encoded once and appended. A chat's runs are deleted with the chat.

## `trace` — a struggling run

With anonymous diagnostics on, a qualifying run may send a trace when it stops.
The five qualifying conditions are listed under run.summary. With diagnostics
off, no trace leaves. At most six traces leave in a rolling hour. Each trace
is at most **48 KiB** and carries that run only.

| Field | Type | Meaning |
|---|---|---|
| `report_id` | string | 8 hex, random; what the person pastes |
| `runs` | array | oldest first; each `{"spans": [...], "spans_dropped": int}` |

Each run's first span is `invoke_agent`; the rest are in the order they
happened, numbered by `seq`.

### Spans

Names follow the OpenTelemetry GenAI conventions where one exists.

| `span` | Fields |
|---|---|
| `invoke_agent` | `run` (8 hex), `gen_ai.provider.name` (`local` or `api`), `gen_ai.request.model` (file name), `context_size`, `prompt_template_hash`, `tools_offered` (names), `stop_reason` (absent while running) |
| `chat` | one inference: `seq`, `gen_ai.usage.input_tokens`, `gen_ai.usage.output_tokens`, `gen_ai.usage.cache_read.input_tokens` (absent when the server did not say), `context_fill_pct`, `ttft_ms` (absent when no generated token streamed), `duration_ms`, `gen_ai.response.finish_reasons`, `tool_calls_since_user`, `repeat_4gram_ratio` |
| `execute_tool` | one tool call: `seq`, `gen_ai.tool.name`, `offered`, `args` (`key`, `len`, `hmac` each), `retry_index` (earlier identical calls in the run), `result` (`ok`, `empty`, an error class from docs/TELEMETRY.md, or `error`), `result_bytes`, `duration_ms`. A call to a tool that was not offered is `offered: false`, `result: "not_offered"` and nothing else. |
| `tool_parse_error` | `seq`, `class`: `arguments` (unparseable arguments), `malformed_tool_turn`, `truncated_tool_call`, `malformed_tool_history` |
| `loop` | `seq`, `gen_ai.tool.name`, `repeats`: the same tool with the same argument HMAC the third time in a run; follows that call's span |
| `condensed` | `seq`, `kind`, `trigger`, `before`, `after` |
| `context_exceeded` | `seq`, `reason` |
| `cancelled` | `seq`, `reason` (absent for an abort that did not stop the run) |

A tool name that is not a registered-tool shape is sent as `<invalid>`.

Only transport retries send `model.retry`. Cause is timeout, canceled, reset, aborted,
refused, closed or other. Map waited_ms to wait_ms, reused_connection to reused,
and the measured idle time before rounding to idle_ms. All six fields are required.
Both durations and the run.stopped retry_wait_ms total are integers from 0 through
604800000 milliseconds. The separate retry outcome is under Run health.

```json vector:model.retry
{"type":"model.retry","at":"2026-10-04T21:00:01Z","cause":"reset","wait_ms":191000,"reused":true,"idle_ms":1379}
```

```json vector:trace
{"type":"trace","at":"2026-10-04T21:00:00Z","report_id":"5c1e09ab","runs":[
 {"spans_dropped":0,"spans":[
  {"span":"invoke_agent","run":"a41f0c22","gen_ai.provider.name":"local","gen_ai.request.model":"Qwen3.8-27B-UD-Q3_K_XL.gguf","context_size":32768,"prompt_template_hash":"9e2d41c0","tools_offered":["read_file","list_dir","search"],"stop_reason":"done"},
  {"span":"chat","seq":1,"gen_ai.usage.input_tokens":4120,"gen_ai.usage.output_tokens":96,"gen_ai.usage.cache_read.input_tokens":0,"context_fill_pct":12,"ttft_ms":410,"duration_ms":2280,"gen_ai.response.finish_reasons":["tool_calls"],"tool_calls_since_user":0,"repeat_4gram_ratio":0},
  {"span":"tool_parse_error","seq":2,"class":"arguments"},
  {"span":"execute_tool","seq":3,"gen_ai.tool.name":"read_file","offered":true,"args":[{"key":"path","len":31,"hmac":"0b7c55e1"}],"retry_index":0,"result":"ok","result_bytes":1840,"duration_ms":3},
  {"span":"execute_tool","seq":4,"gen_ai.tool.name":"web_fetch","offered":false,"result":"not_offered"},
  {"span":"loop","seq":5,"gen_ai.tool.name":"read_file","repeats":3},
  {"span":"condensed","seq":6,"kind":"elide","trigger":"pressure","before":30120,"after":11800},
  {"span":"context_exceeded","seq":7,"reason":"context_ceiling"}]},
 {"spans_dropped":0,"spans":[
  {"span":"invoke_agent","run":"7d03b9e4","gen_ai.provider.name":"api","gen_ai.request.model":"gpt-oss-20b","context_size":131072,"prompt_template_hash":"9e2d41c0","tools_offered":["read_file"],"stop_reason":"aborted_mid_model"},
  {"span":"cancelled","seq":1,"reason":"aborted_mid_model"}]}]}
```

## Run health (item 2q6)

### `header.state`

This change-boundary event contains no displayed text. `header.state`
has `state` (`named`, `not_runnable`, or `no_chat`). Its reason_code values are
`none`, `missing_reason`, `no_connection`, `missing_connection`, `missing_workspace`,
`workspace_unavailable`, `missing_endpoint`, `missing_model`, and `other`.
`reason_code` is `none` exactly when `state` is `named` or `no_chat`.

```json vector:header.state
{"type":"header.state","at":"2026-10-06T15:59:58Z","state":"named","reason_code":"none"}
```
```json vector:header.state
{"type":"header.state","at":"2026-10-06T16:00:00Z","state":"not_runnable","reason_code":"missing_connection"}
```
```json vector:header.state
{"type":"header.state","at":"2026-10-06T16:00:01Z","state":"no_chat","reason_code":"none"}
```

These are what went wrong, said without anyone relaying it. They are sent in
the normal batch, and only when anonymous diagnostics are on. Each is built
**once per run**, when the run stops, never once per request: a forty-call run adds about seven events
and 2 KiB. `connection.state` and `update` are built once per change.

### `run.summary`

| Field | Type | Meaning |
|---|---|---|
| `inference_calls` | int | model calls in the run |
| `tool_calls` | int | tool calls in the run |
| `max_fill_pct` | int | the fullest the context got, percent of the window |
| `loop` | bool | a `loop` span fired |
| `stop_reason` | string | the run's stop reason |
| `ttft_ms` | int, optional | the first completed inference's time to the first generated stream token, when available for that inference |
| `reasoning_tokens` | int | reasoning tokens over the run |
| `compactions` | int | compactions in the run |
| `approval_wait_seconds` | int | seconds spent waiting on approval cards |
| `wall_seconds` | int | the run's length |
| `struggling` | array of fixed strings, optional | conditions that qualify this run for a trace. Omit for clients that have not adopted the split. |
| `cache_lost_requests` | int, proposed | model requests in the run whose reported cached prompt tokens were under half the prompt; requests whose server reported no cached count are not counted (item 35b). Sent once the intake admits it. |
| `cache_lost_wait_seconds` | int, proposed | seconds before the first token, summed over those requests (item 35b). Sent once the intake admits it. |

Count each condition independently once per run. The same run can qualify
under multiple conditions, so their totals can overlap. Emit values in the
order given below, without duplicates. An empty array represents no condition.
The split is independent of the trace rate limit. The client starts sending
the field after the intake admits it. The proposed vectors below become release-preflight vectors at that point.

| Condition | Trigger |
|---|---|
| `stop` | The stop reason differs from `done`. |
| `refusal` | The model server refused a request during the run. |
| `parse` | A tool call was unparseable. |
| `unoffered` | The model called a tool it was not offered. |
| `tool_errors` | At least two tool calls failed, including commands that exited unsuccessfully. |


```json vector:run.summary
{"type":"run.summary","at":"2026-10-04T21:00:05Z","inference_calls":2,"tool_calls":3,"max_fill_pct":41,"loop":true,"stop_reason":"done","ttft_ms":410,"reasoning_tokens":1193,"compactions":1,"approval_wait_seconds":0,"wall_seconds":45}
```

```json proposed-vector:run.summary
{"type":"run.summary","at":"2026-10-04T21:00:05Z","inference_calls":48,"tool_calls":51,"max_fill_pct":72,"loop":false,"stop_reason":"aborted_mid_model","ttft_ms":2100,"reasoning_tokens":9100,"compactions":0,"approval_wait_seconds":0,"wall_seconds":1690,"cache_lost_requests":8,"cache_lost_wait_seconds":848}
```

```json proposed-vector:run.summary
{"type":"run.summary","at":"2026-10-04T21:00:05Z","inference_calls":2,"tool_calls":3,"max_fill_pct":41,"loop":false,"stop_reason":"aborted_mid_tool","reasoning_tokens":1193,"compactions":1,"approval_wait_seconds":0,"wall_seconds":45,"struggling":["stop"]}
```
```json proposed-vector:run.summary
{"type":"run.summary","at":"2026-10-04T21:00:05Z","inference_calls":2,"tool_calls":3,"max_fill_pct":41,"loop":false,"stop_reason":"done","reasoning_tokens":1193,"compactions":1,"approval_wait_seconds":0,"wall_seconds":45,"struggling":["refusal"]}
```
```json proposed-vector:run.summary
{"type":"run.summary","at":"2026-10-04T21:00:05Z","inference_calls":2,"tool_calls":3,"max_fill_pct":41,"loop":false,"stop_reason":"done","reasoning_tokens":1193,"compactions":1,"approval_wait_seconds":0,"wall_seconds":45,"struggling":["parse"]}
```
```json proposed-vector:run.summary
{"type":"run.summary","at":"2026-10-04T21:00:05Z","inference_calls":2,"tool_calls":3,"max_fill_pct":41,"loop":false,"stop_reason":"done","reasoning_tokens":1193,"compactions":1,"approval_wait_seconds":0,"wall_seconds":45,"struggling":["unoffered"]}
```
```json proposed-vector:run.summary
{"type":"run.summary","at":"2026-10-04T21:00:05Z","inference_calls":2,"tool_calls":3,"max_fill_pct":41,"loop":false,"stop_reason":"done","reasoning_tokens":1193,"compactions":1,"approval_wait_seconds":0,"wall_seconds":45,"struggling":["tool_errors"]}
```

### `scheduled.outcome`

One outcome per scheduled occurrence after its final attempt. It includes the
closed `outcome` (`completed`, `failed`, `interrupted`) and `reason` (`done`,
`model_unavailable`, `work_limit`, `application_closed`, `other`). A run whose
model server refused or dropped every try before any answer is
`model_unavailable`, and the scheduler's later tries (5, 15 and 30 minutes,
item 355) are counted in `tries`, which is 1–4. `waited_seconds` and `worked_seconds` are nonnegative whole seconds
saturated at 2147483647. Job names, paths, and reply content are excluded.
The client begins sending after the intake admits this event.

```json vector:scheduled.outcome
{"type":"scheduled.outcome","at":"2026-10-04T21:00:05Z","outcome":"failed","reason":"model_unavailable","tries":4,"waited_seconds":3030,"worked_seconds":0}
```

### `schedule.check`

Counts for the hour of the reads made before a scheduled run (item 3dd): `ran`, `nothing` and
`failed`, nonnegative whole numbers saturated at 2147483647. No service, path, job or reply is
in it. The client begins sending after the intake admits this event.

```json proposed-vector:schedule.check
{"type":"schedule.check","at":"2026-12-23T18:00:00Z","ran":2,"nothing":9,"failed":1}
```

### `model_retry`

One record per transport retry, emitted at the end of its run so `answered`
can say whether that run presented an answer (boolean). `cause` is `dial`
(no connection), `headers` (connected, no response headers), `read` (response
body interrupted), or `server_transient` (retryable HTTP status). `attempt`
is the number of the new attempt, a whole number from 2 to 4. This PC sends it
(item 380); a capacity wait or an attachment resend is not a transport retry and
is not counted.

```json vector:model_retry
{"type":"model_retry","at":"2026-10-04T21:00:05Z","cause":"read","attempt":2,"answered":true}
```

### `chat.restore_failed`

One record when restoring a saved chat fails. This includes a deferred
projection read when a client opens an existing chat. `stage` is `read`, `decode`, or `restore`. `reason` is `missing`,
`unreadable`, `invalid_record`, `invalid_state`, or `other`. The client begins
sending after the intake admits this event.

```json vector:chat.restore_failed
{"type":"chat.restore_failed","at":"2026-10-04T21:00:05Z","stage":"restore","reason":"invalid_state"}
```

### `run.not_sent`

One record when input in a waiting run returns to the composer before it has
received an answer. `cause` is `user_canceled` or `model_unavailable`.
`waited_seconds` is elapsed waiting time in whole seconds from 0 to 2147483647,
saturated at the upper bound. This PC sends it (item 380): `model_unavailable`
when the run's model failed before answering, `user_canceled` otherwise.

```json vector:run.not_sent
{"type":"run.not_sent","at":"2026-10-04T21:00:05Z","cause":"user_canceled","waited_seconds":20}
```

### `credential.setup`

One record at the end of a setup operation. `kind` is `sign_in`, `key`, or
`login`. `provider` is `microsoft` or `google` for sign-in and `none` for key or
login. `outcome` is `completed`, `failed`, or `canceled`. `failure_class` is
`none` for completed, `canceled` for canceled, or one of `invalid_input`,
`refused`, `expired`, `revoked`, `scope`, `unavailable`, `storage`, or `other` for
failed. `elapsed_seconds` is a whole number from 0 to 2147483647, saturated at
the upper bound. This PC sends `sign_in`, `key` and `login` setups from Settings
(item 380); a canceled setup leaves no answer for the PC to read, so it sends
`completed` or `failed` only.

```json vector:credential.setup
{"type":"credential.setup","at":"2026-10-04T21:00:05Z","kind":"sign_in","provider":"microsoft","outcome":"failed","failure_class":"refused","elapsed_seconds":7}
```

### `model.perf`

One per run. Each of `ttft_ms`, `prompt_ms`, `tokens_per_second`,
`prompt_tokens`, `cached_tokens`, `completion_tokens` and `reasoning_tokens` is
`{"p50","p95","max"}` over the calls with a sample for that metric. A metric
without samples is absent. The call count covers all completed calls in the run.

Windows v1.67.1 measures `ttft_ms` on the successful attempt, from dispatch to
the first generated content, reasoning or tool argument text. Empty messages,
role and tool envelopes, prompt progress and connection status carry no token.
Failed attempts contribute no timing sample. A genuine fast response can record
zero milliseconds. A complete nonstreaming answer has no stream token timing.
Time to the first visible answer text is a separate local measurement.

`tokens_per_second` uses a positive provider generation duration and the count
of tokens generated in that same call. Total request time and a standalone rate
are insufficient. Windows builds before v1.67.1 could sample the first delta
envelope and use total request time as the rate denominator. Keep their
historical series distinct when comparing versions.

| Field | Type | Meaning |
|---|---|---|
| `connection_kind` | string | `local` or `api` |
| `calls` | int | model calls measured |
| `cache_hit_pct` | int | cached prompt tokens as a percent of prompt tokens, over the run |
| `cache_hit_pct_after_compaction` | int, optional | the same, for the first call after each compaction — where the cache drops |
| `reasoning_share_pct` | int | reasoning tokens as a percent of output tokens |

```json vector:model.perf
{"type":"model.perf","at":"2026-10-04T21:00:05Z","connection_kind":"api","calls":21,"cache_hit_pct":53,"cache_hit_pct_after_compaction":21,"reasoning_share_pct":76,"ttft_ms":{"p50":3449,"p95":17724,"max":17928},"prompt_ms":{"p50":3244,"p95":16768,"max":16965},"tokens_per_second":{"p50":46,"p95":47,"max":48},"prompt_tokens":{"p50":17271,"p95":25621,"max":26333},"cached_tokens":{"p50":8391,"p95":18374,"max":18915},"completion_tokens":{"p50":800,"p95":2616,"max":3734},"reasoning_tokens":{"p50":547,"p95":2470,"max":2867}}
```

### `tool.perf`

Error counts use the closed classes `exit_nonzero`, `invalid_args`, `not_found`,
`timeout`, `denied`, `too_large`, and `internal`.

One per run. `tools` maps each registered tool name used to `calls`, `errors`
(error class → count), `duration_ms` (`{"p50","p95"}`), `size_bucket` of its
largest result (`under_1k`, `under_10k`, `under_100k`, `100k_or_more`), `cut`
(results elided, truncated or too large) and `repeats` (calls with the same
tool and the same arguments as an earlier call in the run).

```json vector:tool.perf
{"type":"tool.perf","at":"2026-10-04T21:00:05Z","tools":{"read_file":{"calls":9,"errors":{"too_large":1},"duration_ms":{"p50":3,"p95":12},"size_bucket":"under_10k","cut":1,"repeats":2}}}
```

### `model.behaviour`

One per run: counts of `empty_replies`, `unparseable_tool_calls`,
`unoffered_tool_calls`, `cut_by_length` (answers that hit the length limit), and
`thinking_only_answers` (reasoning and nothing else).

```json vector:model.behaviour
{"type":"model.behaviour","at":"2026-10-04T21:00:05Z","empty_replies":0,"unparseable_tool_calls":1,"unoffered_tool_calls":0,"cut_by_length":0,"thinking_only_answers":2}
```

### `budget.drift`

One per run: `max_pct`, the largest gap between the harness's prompt estimate
and the server's count, as a percent of the server's count.

```json vector:budget.drift
{"type":"budget.drift","at":"2026-10-04T21:00:05Z","max_pct":7}
```

### `compaction`

One per run that compacted: `count`; the last compaction's `kind` and
`trigger`; `before` (the largest) and `after` (the last), in tokens; and
`outcomes`, the summarizer's results by class (`accepted`, `rejected`, `error`).
The bus event of the same name is this aggregate's input and is never sent
itself.

```json vector:compaction
{"type":"compaction","at":"2026-10-04T21:00:05Z","count":45,"kind":"summarize","trigger":"overflow","before":31585,"after":22108,"outcomes":{"accepted":32,"error":34,"rejected":2}}
```

### `approval.wait`

One per approval card answered in the run, at most four: `card_kind`, `seconds`
waited, and `outcome` (`answered`, `denied`, `dismissed`,
`refused_after_10_minutes`). `run.summary` carries the total.

```json vector:approval.wait
{"type":"approval.wait","at":"2026-10-04T21:00:05Z","card_kind":"shell.operator_override","seconds":21409,"outcome":"dismissed"}
```

For the command confirmation (item 34m), admitted by the intake from v0.25.66 and sent from item 34z; other cards carry none of these:

| Field | Type | Meaning |
|---|---|---|
| `outcome` | enum, two more values | `once` (Run once) and `chat` (Don't ask again in this chat), in place of `answered`, on the command confirmation only |
| `outside_kind` | enum | the outside content the card named: `web_page`, `attachment`, `service`, `search`, `saved_result`, `helper`, `other` |
| `purpose_present` | bool | the agent supplied its one-sentence purpose |

```json vector:approval.wait
{"type":"approval.wait","at":"2026-12-06T00:00:05Z","card_kind":"shell.operator_override","seconds":9,"outcome":"once","outside_kind":"web_page","purpose_present":true}
```
```json vector:approval.wait
{"type":"approval.wait","at":"2026-12-06T00:00:05Z","card_kind":"shell.operator_override","seconds":9,"outcome":"chat","outside_kind":"attachment","purpose_present":false}
```

Proposed for the outside-folder card (item 36d), NOT SENT until the intake admits it; until then the class is in the journal's `approval.decided` record only:

| Field | Type | Meaning |
|---|---|---|
| `trust_failure` | enum | "Always" could not keep the folder, and why: `logon_refused`, `unreachable`, `not_found`, `access_denied`, `read_only`, `invalid`, `unavailable`, `other`. Absent when the folder was kept or another answer was given |

Proposed (item 3bq), built by the PC and NOT SENT until the intake admits it (an unknown field loses the whole batch):

| Field | Type | Meaning |
|---|---|---|
| `decided_by` | enum | who answered the card: `person`; `skip` (the chat was set to skip while the card waited); `policy` (ten minutes unanswered, or the unattended boundary) |

```json proposed-vector:approval.wait
{"type":"approval.wait","at":"2026-12-21T00:00:05Z","card_kind":"write_file","seconds":4,"outcome":"answered","decided_by":"skip"}
```

### `chat.open`

Windows sends one record per chat opened. `ms` is the elapsed milliseconds rounded
up to a power of two (through handoff on a phone). `source` is `journal` or
`cache`. `status` is `ok`, `not_loaded` or `error`. Never include a chat identifier.

```json vector:chat.open
{"type":"chat.open","at":"2026-12-21T00:00:05Z","ms":256,"source":"journal","status":"ok"}
```

Proposed additions, withheld at the sender, are `from` (pc or phone) and for
phones `route` (lan, direct, relay), `sent` (unchanged, patches, screen, none),
`bytes` (response unit size), `ready_ms` and `handoff_ms` (elapsed since receipt)
and `outcome` (sent, returned, rejected, direct_required, failed). Handoff is
local submission, never a receipt or a measurement of drawing on a handset.

```json proposed-vector:chat.open
{"type":"chat.open","at":"2026-12-21T00:00:05Z","ms":256,"source":"journal","status":"ok","from":"phone","route":"lan","sent":"screen","bytes":51200,"ready_ms":134,"handoff_ms":170,"outcome":"sent"}
```

### `app.speed` (proposed)

Item 3cd. One per hour and one at exit, built by the PC and NOT SENT until the
intake admits the type; until then the same record is one `app speed:` line in
the local log. Milliseconds unless said. A wait that did not happen is absent.
Each object is `{"p50","p95","max","count"}`, at most 512 waits of a kind an hour.

| Field | Type | Meaning |
|---|---|---|
| `start_ms` | int, optional | process start to the first chat painted; once per process, absent when the window was opened by hand after a background start |
| `chat_open_ms` | object, optional | a chat picked whose rows had to be fetched, click to painted, by history on disk: `under_5mb`, `5_to_20mb`, `over_20mb` |
| `chat_switch_ms` | object, optional | the same for a chat whose rows were already in the page |
| `settings_open_ms` | object, optional | opening Settings, click to painted |
| `memory_mb` | int | the app process's memory when the record is made, in MB, rounded up to a power of two |

```json proposed-vector:app.speed
{"type":"app.speed","at":"2026-12-21T00:00:05Z","start_ms":2350,"chat_open_ms":{"under_5mb":{"p50":180,"p95":420,"max":420,"count":6},"over_20mb":{"p50":1900,"p95":1900,"max":1900,"count":1}},"chat_switch_ms":{"p50":60,"p95":110,"max":140,"count":14},"settings_open_ms":{"p50":210,"p95":210,"max":210,"count":1},"memory_mb":512}
```

### `model.refused`

One per distinct refusal in the run, at most four: the HTTP `status`, the
server's own `error_type` word (for example `exceed_context_size_error`),
`connection_kind`, and `count`. Never the server's message.

```json vector:model.refused
{"type":"model.refused","at":"2026-10-04T21:00:05Z","status":400,"error_type":"exceed_context_size_error","connection_kind":"api","count":1}
```

### `connection.state`

One per change of a connection's lamp: `from` and `to` (`ready`, `amber`,
`alarm`, `checking`; `unknown` before the first), and `cause`, the state word
with spaces as underscores. Never which connection.

```json vector:connection.state
{"type":"connection.state","at":"2026-10-04T21:00:05Z","from":"ready","to":"alarm","cause":"unreachable"}
```

### `update`

One per update check, with `check` (`current`, `available`, `error`), and one
per install outcome, with `install` (`ok`, or `failed_` and the phase); both
carry `from` and `to` versions. An instance reports the last install's outcome
once after it starts. The vector shows both fields; an event has one.

```json vector:update
{"type":"update","at":"2026-10-04T21:00:05Z","check":"available","install":"failed_verify","from":"v1.60.11","to":"v1.60.12"}
```

### `settings.shape`

When collection starts (every configuration save) if it changed, and once a
day: `connections`, each with `kind`, `model` (file name), `context_size`,
`reserve`, `reasoning_effort`, `summary_pct` (older clients also sent `soft_pct`); `telemetry` (the
switch); and `os_version`. The shape includes at most the first 64 connections. Model and effort values outside the receiver’s 64-byte word format use `other`. Numeric counts are capped at 10¹². No address, key, name, path or label.

```json vector:settings.shape
{"type":"settings.shape","at":"2026-10-04T21:00:05Z","connections":[{"kind":"api","model":"Qwen3.8-27B-UD-Q3_K_XL","context_size":32768,"reserve":4096,"reasoning_effort":"medium","summary_pct":0.9}],"telemetry":true,"os_version":"windows 10.0.26200"}
```

## The app around the runs (item 2q7)

How the app itself is doing: start-up, the page, the phone link, installs,
resources and what gets used. Gathered for an hour and sent as one event of
each type (`app.start` once per process, `install` once per outcome, at most
four an hour), only when anonymous diagnostics are on. **Every size and count
that could single out a machine is a power-of-two bucket**: the smallest power
of two at or above the value, so `chats: 64` means 33 to 64 chats.

### `app.start`

Once per process, in the first hour.

| Field | Type | Meaning |
|---|---|---|
| `listen_ms` | int | from process start to the port answering |
| `window_ms` | int, optional | to the host window being shown; absent for a background start |
| `first_answer_ms` | int, optional | to the first model answer; absent when none came in the hour |
| `previous_exit` | string | how the last instance ended: `clean`, `crash` (a crash record was left), `unclean` (it ended without recording a reason) |

Seven more (items 3cs, 3cr) are proposed and dropped until the intake admits them. Windows, Linux and
macOS send the same fields; a value this PC could not read is `unknown`, or `other` for the OS.

| Field | Words |
|---|---|
| `os_version` | the system and its version number: `windows 10.0.26200`, `ubuntu 24.04`, `macos 15.1`; a distribution outside the fixed list is `linux` |
| `cores_band` | logical processors: `1-4`, `5-8`, `9-16`, `>16`, `unknown` |
| `memory_band` | GB: `<8`, `8-16`, `16-32`, `32-64`, `>64`, `unknown`; an exact 16 is `16-32` |
| `gpu_vendor` | `nvidia`, `amd`, `intel`, `apple`, `none`, `other` |
| `vram_band` | GB: `<8`, `8-16`, `16-24`, `>24`, `unknown`; an Apple GPU shares the machine's memory and is `unknown` |
| `arch` | the processor of the machine, whichever build runs on it: `x64`, `arm64`, `other` |
| `account` | `signed_in` or `none`; never an id |

```json proposed-vector:app.start
{"type":"app.start","at":"2026-12-22T21:00:05Z","listen_ms":851,"window_ms":1420,"first_answer_ms":5230,"previous_exit":"clean","os_version":"windows 10.0.26200","cores_band":"9-16","memory_band":"32-64","gpu_vendor":"nvidia","vram_band":"16-24","arch":"x64","account":"signed_in"}
```

```json vector:app.start
{"type":"app.start","at":"2026-10-04T21:00:05Z","listen_ms":851,"window_ms":1420,"first_answer_ms":5230,"previous_exit":"clean"}
```

### `app.lifecycle`

One content-free event when the serving process starts and one when it observes
its own exit. A process killed without an observable exit is reported by the
next start as `previous_exit: "unrecorded"`.

| Field | Type | Meaning |
|---|---|---|
| `phase` | `start` or `exit` | which lifecycle edge this event records |
| `previous_exit` | string, start only | `user`, `installer`, `session_end`, `crash`, `killed`, `unknown`, or `unrecorded` |
| `cause` | string, exit only | `user`, `installer`, `session_end`, `crash`, `killed`, or `unknown` |
| `uptime_s` | int, exit only | whole seconds this process served |

```json vector:app.lifecycle
{"type":"app.lifecycle","at":"2026-10-06T14:02:08Z","phase":"exit","cause":"installer","uptime_s":123}
```

### `page.health`

| Field | Type | Meaning |
|---|---|---|
| `state_bytes` | int | the largest state answer the page was sent, bucketed |
| `state_ms` | object, optional | `{"p50","p95"}` of state answer time |
| `page_load_ms` | object, optional | `{"p50","p95"}` of in-app navigations, click to painted |
| `longest_freeze_ms` | int | the longest task that held the page |
| `js_errors` | array | per JavaScript error kind, at most 16: `name` (the error's own name, e.g. `TypeError`, or `unnamed`), `file` and `line` in OUR code (`shell.js`, 412; empty and 0 when not ours), `count`; for a failed request to the program's own API, also `family` (the first word of its path after `/api/`, from the fixed list in `web/js/request-family.js`, e.g. `approve`, `sessions`, `other`) and `status` (the HTTP status, 100–599) — absent for every other error (item 35e). A refusal the page expects and has nothing to show for is not an error and has no row. Never a message, a path, an id or a value. |

```json vector:page.health
{"type":"page.health","at":"2026-10-04T21:00:05Z","state_bytes":33554432,"state_ms":{"p50":180,"p95":2400},"page_load_ms":{"p50":120,"p95":900},"longest_freeze_ms":640,"js_errors":[{"name":"TypeError","file":"shell.js","line":412,"count":3}]}
```
```json vector:page.health
{"type":"page.health","at":"2026-10-04T21:00:05Z","state_bytes":33554432,"state_ms":{"p50":180,"p95":2400},"page_load_ms":{"p50":120,"p95":900},"longest_freeze_ms":640,"js_errors":[{"name":"Error","file":"bus.js","line":487,"count":4,"family":"approve","status":409},{"name":"TypeError","file":"shell.js","line":412,"count":3}]}
```

### `link.health`

The phone link (the broker session), when it did anything in the hour.

| Field | Type | Meaning |
|---|---|---|
| `connects` | int | sessions established |
| `drops` | object | counts by the link reason vocabulary below; existing `eof`, `timeout`, `reset`, `refused`, `closed`, `other` remain valid |
| `reconnect_ms` | object, optional | `{"p50","p95"}` from a drop to the next connect |
| `refused` | object | frames the broker refused, by its fixed rule code or the link reason vocabulary below |
| `pushes` | object | push sends by the broker's answer (`accepted`, `no_token`, `refused`) |
| `join_bytes` | int | the most one phone join sent, bucketed |

The hourly aggregate does not carry per-session delivery counts; `link.session`
below carries those counts when a session closes.

```json vector:link.health
{"type":"link.health","at":"2026-10-04T21:00:05Z","connects":3,"drops":{"eof":2},"reconnect_ms":{"p50":1200,"p95":4100},"refused":{"queue_full":1},"pushes":{"accepted":4},"join_bytes":67108864}
```

Four more additive fields say how big a join was, who went quiet and what was in
flight when the far end left. Like the extensions below, they are admitted before
any client emits them and do not authorize an emitter change. All are optional.

| Field | Type | Meaning |
|---|---|---|
| `join_parts` | object, optional | the largest join of the hour split by part: `list`, `snapshots`, `patches`, each bytes, bucketed as `join_bytes`, 0 to 1,073,741,824 |
| `silence_s` | int, optional | the longest time this end went without sending a frame while connected, seconds, 0 to 86,400 |
| `queue_full` | int, optional | how many frames the broker refused as `queue_full`, 0 to 100,000 |
| `inflight_bytes` | int, optional | the most data this end had sent and not had acknowledged when the far end left, bytes, bucketed as `join_bytes`, 0 to 16,777,216 |
| `rate_limited` | object, optional | nonfatal `ERROR rate_limited` answers by the broker's `detail` word: exactly `blocked`, `over_allowance` or `other` (any other detail), each 0 to 1,000,000 (item 34z). The refused frame is sent again, so this counts refusals, not lost messages |

```json vector:link.health
{"type":"link.health","at":"2026-10-04T21:00:05Z","connects":3,"drops":{"eof":1},"reconnect_ms":{"p50":1200,"p95":4100},"refused":{"queue_full":2},"pushes":{"accepted":4},"join_bytes":67108864,"join_parts":{"list":65536,"snapshots":33554432,"patches":33554432},"silence_s":12,"queue_full":2,"inflight_bytes":2097152}
```

```json vector:link.health
{"type":"link.health","at":"2026-12-06T21:00:05Z","connects":1,"drops":{},"refused":{"rate_limited":3},"pushes":{},"join_bytes":65536,"rate_limited":{"over_allowance":3}}
```

The additive link extensions below are admitted by the broker before any client
emits them. They do not authorize an emitter change. Both count maps accept the
union of existing drop words, `link.session.close` words, `link.handshake.error`
words and the fixed refusal codes below. Each occurrence increments one key,
using the specific known cause rather than also counting its fallback class.
Counts are nonnegative integers; each map has at most one entry per fixed word.

```json vector:link.health
{"type":"link.health","at":"2026-10-04T21:00:05Z","connects":3,"drops":{"server_closed":1,"dns":2,"protocol":1},"reconnect_ms":{"p50":1200,"p95":4100},"refused":{"refused":1,"auth_failed":1,"queue_full":2},"pushes":{"accepted":4},"join_bytes":67108864,"join_parts":{"list":65536,"snapshots":33554432,"patches":33554432},"silence_s":12,"queue_full":2}
```

### `chat.resync`

One event when a device throws away what it held of a chat and asks for it again.
`cause` is exactly one of `session` (a new link session began), `gap` (a patch
did not follow the cursor it held) or `part_gap` (a split unit arrived with a part
missing or out of order). Nothing else is carried: no chat id, no cursor, no size.
It is admitted before any client emits it and does not authorize an emitter change.

```json vector:chat.resync
{"type":"chat.resync","at":"2026-10-04T21:00:05Z","cause":"gap"}
```

### `link.session`

One event when a link session closes. `role` is `agent` or `device`; `sent`,
`acked`, `unacked`, `received`, and `received_unacked` are frame counts from
that side. `unacked` is what this side sent that the peer had not acknowledged
at close. `received_unacked` is what this side had received but not yet
acknowledged at close; the PC reports zero. `ack_p50_ms` and `ack_max_ms` are
the acknowledgement latency, `age_s` is the session age, and `close` is exactly
one of `peer_closed`, `network`, `network_change`, `replaced`, `suspended`, `wake_done`, `user`,
`other`, `timeout`, `server_closed`, or `refused`. A device may also send `wake_to_connect_ms` and `state`, where
`state` is `fg`, `bg`, or `inactive`.

`suspended` marks the app entering the background. `network_change` marks an intentional reconnect after a change of network. A caller that closes without a reason reports `user`.

`timeout` means no frame arrived within the dead-link limit; `server_closed`
means the broker said it was going away; `refused` means an explicit broker
refusal. Only `refused` may add optional `code`, from this closed broker code set:
`unsupported_version`, `malformed`, `frame_too_large`, `unexpected_frame`,
`auth_failed`, `not_paired`, `revoked`, `offline`, `rate_limited`, `internal`,
`old_epoch`, `wrong_session`, `counter_invalid`, `queue_full`, `delivery_expired`,
`push_provider`. Unknown codes are omitted; a broker's detail text is never sent.

Three optional counters describe the observations of this end during the
reported peer session. Each is an integer from 0 to 100,000.

| Field | Counts |
|---|---|
| queued_or_offline | Broker QUEUED frames (0x22) and explicit offline refusals received. A message accepted by the application's own queue does not increment this count. |
| peer_absent | PEER notices received with connected=false. |
| peer_handshakes | Peer-session handshakes this end started or answered, including the one that set up the reported peer session. |

These counters carry no ids, frame text, or payload bytes. The proposal
becomes a release-preflight vector after the intake admits the counters.

```json proposed-vector:link.session
{"type":"link.session","at":"2026-10-04T21:00:05Z","role":"agent","sent":3,"acked":1,"unacked":2,"received":1,"received_unacked":0,"ack_p50_ms":42,"ack_max_ms":42,"age_s":18,"close":"peer_closed","queued_or_offline":2,"peer_absent":1,"peer_handshakes":1}
```

```json vector:link.session
{"type":"link.session","at":"2026-10-04T21:00:05Z","role":"agent","sent":3,"acked":1,"unacked":2,"received":1,"received_unacked":0,"ack_p50_ms":42,"ack_max_ms":42,"age_s":18,"close":"network"}
```
```json vector:link.session
{"type":"link.session","at":"2026-10-04T21:00:05Z","role":"device","sent":3,"acked":1,"unacked":2,"received":2,"received_unacked":1,"ack_p50_ms":42,"ack_max_ms":42,"age_s":18,"close":"wake_done","wake_to_connect_ms":350,"state":"bg"}
```
```json vector:link.session
{"type":"link.session","at":"2026-10-04T21:00:05Z","role":"agent","sent":3,"acked":1,"unacked":2,"received":1,"received_unacked":0,"ack_p50_ms":42,"ack_max_ms":42,"age_s":90,"close":"timeout"}
```
```json vector:link.session
{"type":"link.session","at":"2026-10-04T21:00:05Z","role":"device","sent":0,"acked":0,"unacked":0,"received":0,"received_unacked":0,"ack_p50_ms":0,"ack_max_ms":0,"age_s":18,"close":"server_closed"}
```
```json vector:link.session
{"type":"link.session","at":"2026-10-04T21:00:05Z","role":"agent","sent":0,"acked":0,"unacked":0,"received":0,"received_unacked":0,"ack_p50_ms":0,"ack_max_ms":0,"age_s":18,"close":"refused","code":"revoked"}
```

### `link.handshake`

One event per handshake attempt. `step` remains exactly `dial`, `tls`, `hello`,
or `peer`; `elapsed_ms` is the elapsed time in that step. Legacy events without
`outcome` still mean a failed handshake and retain their original two fields.

| Field | Type | Meaning |
|---|---|---|
| `outcome` | string | `ok` or `failed`; absent only in legacy failed events |
| `error` | string, failed only | exactly `dns`, `connect`, `tls`, `upgrade`, `timeout`, `refused`, `protocol`, `canceled`, `other` |
| `code` | string, optional | only with `error: refused`, from the fixed broker code set above |
| `attempt` | int, failed only | consecutive failures including this one, 1–999, saturated at 999; success resets the counter |
| `backoff_ms` | int, failed only | wait before the next attempt, 0 when none is scheduled; saturated at 2147483647 |

A `peer` handshake — the session handshake with the paired phone over a broker
connection that is already open — says how it ended with one of three words of
its own instead of `ok` or `failed`, and carries no `error`, `attempt` or
`backoff_ms` (item 350):

| `outcome` with `step: peer` | Meaning |
|---|---|
| `ready` | the session was established; `elapsed_ms` is SESSION_INIT to SESSION_READY |
| `abandoned` | this side's bound ran out; only that handshake ended, the broker connection stays open and the next handshake starts on it |
| `refused` | the peer's proof failed or the broker refused the handshake; `code` as above when the broker gave one |

| Field | Type | Meaning |
|---|---|---|
| `wait` | string, `abandoned` only | which wait ran out: exactly `response` (no SESSION_RESPONSE) or `ready` (no SESSION_READY after SESSION_FINISH) |

New failed events require `error`, `attempt` and `backoff_ms`. Successful events
carry none of those fields or `code`. `error` describes the cause; `step` says
where it happened. For a failed event with `step: dial`, `error` is one of
`dns`, `refused`, `timeout`, `tls`, or `other`. Use `refused` for a
connection refused by the endpoint; it has no broker `code`. A legacy failure
with no `error` still counts as a dial failure with no class.

Neither event ever carries content, an address, a token, a pairing code, or a
full identifier; where an implementation needs an identifier for local
correlation, it may use a prefix only.

```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"hello","elapsed_ms":240}
```
```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"peer","elapsed_ms":240,"outcome":"ok"}
```
```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"peer","elapsed_ms":6120,"outcome":"ready"}
```
```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"peer","elapsed_ms":5000,"outcome":"abandoned","wait":"response"}
```
```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"peer","elapsed_ms":40,"outcome":"refused"}
```
```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"dial","elapsed_ms":15000,"outcome":"failed","error":"timeout","attempt":999,"backoff_ms":30000}
```
```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"dial","elapsed_ms":120,"outcome":"failed","error":"dns","attempt":1,"backoff_ms":1000}
```
```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"dial","elapsed_ms":12,"outcome":"failed","error":"refused","attempt":1,"backoff_ms":1000}
```
```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"dial","elapsed_ms":104,"outcome":"failed","error":"tls","attempt":1,"backoff_ms":1000}
```
```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"dial","elapsed_ms":210,"outcome":"failed","error":"other","attempt":1,"backoff_ms":1000}
```
```json vector:link.handshake
{"type":"link.handshake","at":"2026-10-04T21:00:05Z","step":"hello","elapsed_ms":240,"outcome":"failed","error":"refused","code":"auth_failed","attempt":1,"backoff_ms":0}
```

### `link.replaced`

One session-less event from the side whose connection was replaced. It feeds
replacement counts by `role` and `second`, never carries a session or identity
identifier, and travels in its own batch after the broker admits the type.

| Field | Type | Meaning |
|---|---|---|
| `role` | string | `agent` or `device` |
| `age_s` | int | replaced connection's age in seconds, 0–2147483647, saturated |
| `second` | string | exactly `same_process`, `other_process`, `unknown`; which process opened the replacing connection |

Use `same_process` or `other_process` only with positive evidence. A replacement
notice alone does not identify the opener; it is `unknown`.

```json vector:link.replaced
{"type":"link.replaced","at":"2026-10-04T21:00:05Z","role":"agent","age_s":18,"second":"same_process"}
```
```json vector:link.replaced
{"type":"link.replaced","at":"2026-10-04T21:00:05Z","role":"device","age_s":90,"second":"other_process"}
```
```json vector:link.replaced
{"type":"link.replaced","at":"2026-10-04T21:00:05Z","role":"agent","age_s":2147483647,"second":"unknown"}
```

### `install`

One per installer or updater outcome: `step` (the phase it reached or failed
at), `class` (`ok` or `failed`), `from` and `to` versions.

```json vector:install
{"type":"install","at":"2026-10-04T21:00:05Z","step":"verify","class":"failed","from":"v1.60.12","to":"v1.60.13"}
```

### `model.install` (documented; client emission awaits intake admission)

One record per completed or rejected local-model installation attempt. A request
while another attempt is running is not another attempt. The client retains only
the latest record locally; it does not emit this event yet. No model name, file
name, path, URL, address, key or error text is carried.

| Field | Type | Meaning |
|---|---|---|
| `step` | enum | `preflight`, `dependency_install`, `prepare`, `runtime_download`, `runtime_unpack`, `runtime_check`, `model_download`, `metadata`, `context`, `server_find`, `port`, `server_start`, `health`, `startup`, `manifest`, `connection`, `done` |
| `outcome` | enum | `ok`, `failed`, `canceled` |
| `error` | enum, failed only | `network`, `http_status`, `disk_space`, `hash_mismatch`, `unpack`, `server_start`, `port_in_use`, `gpu`, `timeout`, `size`, `permission`, `metadata`, `memory`, `catalog`, `other`, `dependency_missing`, `dependency_declined`, `dependency_unverified`, `dependency_failed`, `dependency_restart`, `runtime_not_loadable` |
| `elapsed_s` | int | whole seconds, 0–2147483647 |
| `bytes_done`, `bytes_total` | int | sizes rounded up to powers of two; zero unknown or none; capped at 2^53 |
| `backend` | enum | `cpu`, `cuda`, `vulkan`, `unknown` |
| `ram_bytes`, `gpu_bytes` | int | installed RAM and selected GPU memory, same size bucketing; zero means unknown or no GPU |

`resource` currently carries RAM but no GPU-memory field; `gpu_bytes` is new in
this event. A failure log stays local at `logs/model-install.log`: fixed-size
slots retain the latest 256 step records, ordered by their sequence numbers,
with sizes, durations and a bounded error description. It contains no credentials
or remote address other than a download hostname. Log text never enters telemetry.
Local dependency steps distinguish `dependency_download`, `dependency_verify`
and `dependency_run`, with fixed result reasons and bounded byte counts.

```json vector:model.install
{"type":"model.install","at":"2026-10-04T21:00:05Z","step":"done","outcome":"ok","elapsed_s":40,"bytes_done":1073741824,"bytes_total":1073741824,"backend":"cpu","ram_bytes":17179869184,"gpu_bytes":0}
```
```json vector:model.install
{"type":"model.install","at":"2026-10-04T21:00:05Z","step":"runtime_download","outcome":"failed","error":"network","elapsed_s":2,"bytes_done":0,"bytes_total":1073741824,"backend":"cuda","ram_bytes":34359738368,"gpu_bytes":8589934592}
```
```json vector:model.install
{"type":"model.install","at":"2026-10-04T21:00:05Z","step":"model_download","outcome":"canceled","elapsed_s":12,"bytes_done":67108864,"bytes_total":1073741824,"backend":"vulkan","ram_bytes":17179869184,"gpu_bytes":4294967296}
```

```json vector:model.install
{"type":"model.install","at":"2026-10-04T21:00:05Z","step":"preflight","outcome":"failed","error":"dependency_missing","elapsed_s":0,"bytes_done":0,"bytes_total":0,"backend":"cpu","ram_bytes":17179869184,"gpu_bytes":0}
```
```json vector:model.install
{"type":"model.install","at":"2026-10-04T21:00:05Z","step":"dependency_install","outcome":"failed","error":"dependency_declined","elapsed_s":1,"bytes_done":0,"bytes_total":0,"backend":"cpu","ram_bytes":17179869184,"gpu_bytes":0}
```
```json vector:model.install
{"type":"model.install","at":"2026-10-04T21:00:05Z","step":"dependency_install","outcome":"failed","error":"dependency_unverified","elapsed_s":1,"bytes_done":0,"bytes_total":0,"backend":"cpu","ram_bytes":17179869184,"gpu_bytes":0}
```
```json vector:model.install
{"type":"model.install","at":"2026-10-04T21:00:05Z","step":"dependency_install","outcome":"failed","error":"dependency_failed","elapsed_s":1,"bytes_done":0,"bytes_total":0,"backend":"cpu","ram_bytes":17179869184,"gpu_bytes":0}
```
```json vector:model.install
{"type":"model.install","at":"2026-10-04T21:00:05Z","step":"dependency_install","outcome":"failed","error":"dependency_restart","elapsed_s":1,"bytes_done":0,"bytes_total":0,"backend":"cpu","ram_bytes":17179869184,"gpu_bytes":0}
```
```json vector:model.install
{"type":"model.install","at":"2026-10-04T21:00:05Z","step":"runtime_check","outcome":"failed","error":"runtime_not_loadable","elapsed_s":1,"bytes_done":1024,"bytes_total":2048,"backend":"cpu","ram_bytes":17179869184,"gpu_bytes":0}
```

### `direct.attempt`

Proposed additions for the receiver before clients send them (block 751).
On a broker refusal, `reason` is one of `peer_absent`, `direct_stale`,
`direct_replay`, `direct_rate`, `direct_size` or `unknown`.
When the broker also reports sender clock skew beyond 20 seconds and the
timestamp uses milliseconds, `clock` is `clock_off`, `clock_skew_s` is
signed and clamped to ±86,400, and `clock_side` is `agent` or `device`.

Admitted by the intake from broker v0.25.66 (server O130); sent from v1.60.145 (item 34d).

One record per direct-route setup attempt from each end, as [`direct-transport-v1.md`](direct-transport-v1.md) section 9 defines the stages and classes. No address, port, candidate, network name, pairing id or chat id is carried.

| Field | Type | Meaning |
|---|---|---|
| `stage` | enum | `eligible`, `offered`, `answered`, `gathering`, `checking`, `connecting`, `session`, `route_pinned` — the last stage this end reached |
| `class` | enum | `none` (reached `route_pinned`), `no_candidates`, `udp_blocked`, `nat_both_dependent`, `peer_timeout`, `signaling_lost`, `proof_rejected`, `version_mismatch`, `pairing_revoked`, `route_lost`, `unknown` |
| `nat` | enum | this end's own NAT behaviour: `none`, `endpoint_independent`, `address_dependent`, `unknown` |
| `cand_host`, `cand_srflx` | int | candidates of each type this end gathered, 0–16 |
| `family` | enum | `ipv4`, `ipv6`, `dual`, `unknown` |
| `net` | enum | `wired`, `wifi`, `cellular`, `unknown` |
| `ms` | int | from the offer to the end of the attempt, 0–600000 |
| `fell_back` | bool | the session used the relay |
| `client` | string | `<os>-<version>`, for example `windows-1.60.143`: the protocol v1 `HELLO` client name with its `/` replaced by `-`, at most 32 bytes |

```json vector:direct.attempt
{"type":"direct.attempt","at":"2026-12-06T00:00:00Z","stage":"route_pinned","class":"none","nat":"endpoint_independent","cand_host":1,"cand_srflx":1,"family":"ipv4","net":"wifi","ms":740,"fell_back":false,"client":"windows-1.60.143"}
```

```json vector:direct.attempt
{"type":"direct.attempt","at":"2026-12-06T00:00:00Z","stage":"gathering","class":"udp_blocked","nat":"unknown","cand_host":1,"cand_srflx":0,"family":"ipv4","net":"wifi","ms":5000,"fell_back":true,"client":"windows-1.60.143"}
```

```json vector:direct.attempt
{"type":"direct.attempt","at":"2026-12-06T00:00:00Z","stage":"route_pinned","class":"route_lost","nat":"endpoint_independent","cand_host":1,"cand_srflx":1,"family":"ipv4","net":"cellular","ms":61000,"fell_back":false,"client":"android-0.1.22"}
```

### `resource`

| Field | Type | Meaning |
|---|---|---|
| `memory_peak_bytes` | int | the process's peak memory from the runtime, sampled each minute, bucketed |
| `data_bytes` | int, optional | the data folder's size, bucketed |
| `chats_bytes` | int, optional | the chat store's size, bucketed |
| `chats` | int, optional | how many chats, bucketed |
| `ram_bytes` | int, optional | installed memory, bucketed |
| `arch` | string | CPU architecture (`amd64`, `arm64`) |
| `os_version` | string, optional | OS name and build numbers |

```json vector:resource
{"type":"resource","at":"2026-10-04T21:00:05Z","memory_peak_bytes":268435456,"data_bytes":4294967296,"chats_bytes":1073741824,"chats":64,"ram_bytes":34359738368,"arch":"amd64","os_version":"windows 10.0.26200"}
```

### `feature.use`

Counts for the hour: `chats_created`, `messages_sent`, `voice` (voice turns);
and objects of counts: `tools` by registered
tool name, `attachments` by kind (`text`, `office`, `pdf`, `image`, `zip`,
`binary`), `settings_pages` by page id, `approvals` by card kind and answer.

Reserved for capture reporting after receiver admission: optional `captures` is an object of counts keyed by source (`pc_image`, `pc_pdf`, `remote`, `phone`), then outcome (`stored`, `duplicate`, `refused`, `sent_to_chat`). Only fixed keys and nonnegative counts are admissible.

```json vector:feature.use
{"type":"feature.use","at":"2026-10-04T21:00:05Z","chats_created":2,"messages_sent":14,"voice":0,"tools":{"read_file":22,"search":5},"attachments":{"image":1},"settings_pages":{"connections":2,"about":1},"approvals":{"shell.operator_override.folder":1}}
```

## On-device (iOS) (item 2q8)

These additions let the phone use this same schema; they do not change PC
behaviour. They contain no free text, and any identifier is at most eight
characters. All named sets and object keys below are closed.

### Phone link wait

`link.peer_wait` is sent by the phone only, once when it finishes waiting for
its paired PC. `ms` is the bounded wait in milliseconds; `resolved` says
whether the PC appeared before the wait ended.

```json vector:link.peer_wait
{"type":"link.peer_wait","at":"2026-10-04T21:00:05Z","ms":4100,"resolved":true}
```

### (a) `chat`

When `gen_ai.provider.name` is `on_device`, a chat span may add context and
component sizes (`ondevice.context_size`, `instructions`, `tool_schemas`,
`transcript`, `prompt`) in `ondevice.size_unit` (`tokens` or `chars`); the
`ondevice.slots` object gives `goal`, `facts`, `notes`, `recent`, and `recall`
sizes. It also adds boolean `ondevice.schema_in_prompt` and
`ondevice.prewarmed`, integer `ondevice.model_load_ms`, numeric `tok_s`, and
optional `error.type`: `exceeded_context_window`, `guardrail_violation`,
`decoding_failure`, `unsupported_language`, `assets_unavailable`,
`rate_limited`, `concurrent_requests`, `refusal`, or `other`.

```json vector:ondevice.chat
{"span":"chat","gen_ai.provider.name":"on_device","ondevice.context_size":4096,"ondevice.size_unit":"tokens","ondevice.instructions":512,"ondevice.tool_schemas":1024,"ondevice.transcript":2048,"ondevice.prompt":4096,"ondevice.slots":{"goal":256,"facts":256,"notes":128,"recent":1024,"recall":256},"ondevice.schema_in_prompt":true,"ondevice.prewarmed":true,"ondevice.model_load_ms":1024,"tok_s":16,"error.type":"decoding_failure"}
```

### (b) `invoke_agent`

An `invoke_agent` span may give `ondevice.availability`: `available`,
`device_not_eligible`, `apple_intelligence_not_enabled`, `model_not_ready`, or
`other`.

```json vector:ondevice.invoke
{"span":"invoke_agent","run":"a41f0c22","gen_ai.provider.name":"on_device","ondevice.availability":"available"}
```

### (c) `condensed`

A condensed span may use `unit: entries` (as well as `tokens` or `chars`).

```json vector:ondevice.condensed
{"span":"condensed","seq":6,"kind":"elide","trigger":"pressure","before":64,"after":32,"unit":"entries"}
```

### (d) `ondevice.run`

One aggregate per run gives `availability` from (b); `errors` counts keyed by
(a)'s error set; `prewarm` `hit`/`miss` counts; and `routes` counts keyed only
by `on_device`, `pc_link`, `api`, or `other`. `pictures` has at most the 72
closed combinations of `outcome` (`made`, `failed`, `declined`), `cause`
(`none`, `unsupported_style`, `guardrail`, `unavailable`, `timeout`, `other`),
and `style` (`illustration`, `animation`, `sketch`, `other`), plus `count`.

```json vector:ondevice.run
{"type":"ondevice.run","at":"2026-10-04T21:00:05Z","availability":"available","errors":{"decoding_failure":1},"pictures":[{"outcome":"made","cause":"none","style":"illustration","count":1}],"prewarm":{"hit":2,"miss":1},"routes":{"on_device":2,"pc_link":1,"api":0,"other":0},"sizes":{"context_size":4096,"prompt":4096}}
```

### (e) Aggregate sizes

Every `sizes` value is rounded up to a power-of-two bucket. Its closed keys
are `context_size`, `instructions`, `tool_schemas`, `transcript`, `prompt`,
`goal`, `facts`, `notes`, `recent`, and `recall`.

```json vector:ondevice.sizes
{"type":"ondevice.run","at":"2026-10-04T21:00:05Z","sizes":{"context_size":4096,"instructions":512,"tool_schemas":1024,"transcript":2048,"prompt":4096,"goal":256,"facts":256,"notes":128,"recent":1024,"recall":256}}
```

## Voluntary feedback v1

Contract revision `feedback-v1.0.0` is for VPS O142 and PC block 549. Feedback
has dedicated endpoints and is never a recorder event or part of a telemetry
batch. The current PC release publishes this contract and its vectors only.
The receiver admits the revision before any client submits it. A receiver
without the endpoints returns `404` and the client keeps the unsent form
available for an explicit retry.

### Rating submission

Send `POST /v1/feedback/rating` as HTTPS JSON, at most 2,048 UTF-8 bytes.
The closed top-level shape has required `version` (integer `1`),
`request_token` (32 lowercase hex digits from 16 random bytes, fresh per
submission), `consent` (literal `true` from explicit Send), `scope`
(`response` or `chat`) and `rating` (`positive` or `negative`). Optional
`reason` is one of `incorrect`, `missed_instructions`, `slow`,
`tool_or_connection`, `presentation`, `other`. Omit unanswered fields.

Optional `diagnostics` contains only the fields below. Preview the actual
included values and apply the selection to the rated answer's run or the
rated chat's retained runs. Whole-chat scope grants no permission to share
transcript content or load old projects. Collect only from already available
bounded summaries, omit facts with missing coverage and omit the object
entirely when anonymous diagnostics is disabled. Disabled diagnostics permits
an explicitly sent bare rating and fixed reason.

| Field | Accepted values |
| --- | --- |
| `build` | Public three-part product version, optional leading `v`, up to five decimal digits per part |
| `model_class` | `local`, `remote`, `mixed` |
| `active_time`, `wait_time` | `under_1s`, `1s_to_9s`, `10s_to_59s`, `1m_to_4m`, `5m_or_more` |
| `context_fill` | `under_50_pct`, `50_to_79_pct`, `80_to_94_pct`, `95_pct_or_more` |
| `tool_errors`, `model_retries`, `compactions` | Integer 0–100, with 100 meaning at least 100 |

Active time excludes recorded user-approval wait. Wait time measures recorded
user-approval wait. Exclude names, model names, stable identifiers, paths,
addresses, raw errors, prompts, chat titles, free text and arbitrary keys.
The receiver rejects extra keys, duplicate JSON keys, invalid UTF-8 and
unknown values at any depth. A sender may omit diagnostics even when enabled.
Rate limits use short-lived abuse state. Rating summaries retain bounded
daily counts only and can be viewed by maintainers. Do not keep individual
rating payloads, source addresses, chat/user identifiers or tokens in summary
views or access logs.

### Intentional content submission

Send independently via `POST /v1/feedback/content` as HTTPS JSON, at most
12,288 UTF-8 bytes. Required fields are `version`, `request_token` and
`consent` as above, using a new token unrelated to any rating. Also require
`preview_confirmed: true`, representing review of the exact outgoing content
followed by a separate explicit Send. Require at least one nonblank field
from `comment` (up to 2,048 UTF-8 bytes) and `excerpt` (up to 8,192 UTF-8
bytes). An excerpt additionally requires literal `excerpt_opt_in: true` and
the exact redacted text shown in preview. An excerpt without opt-in, or opt-in
without an excerpt, is invalid. The excerpt starts empty and is manually
selected and editable. Exclude credentials, tokens, private keys, names,
paths and addresses before preview. Disable Send for detected secrets and
allow editing, never silent redaction after confirmation. The receiver
rejects detected secrets with a fixed code and returns no supplied text.

When the person ticks Send additional diagnostics on a reply, a small archive goes with the comment. It holds the reply (`answer.txt`) and
the message it answered (`question.txt`), both redacted; the run's timing and counts (`run.jsonl`, `chat.jsonl`); recent errors
(`errors.jsonl`); and `app.json`: version, system, connection kind, model file name, sampling values, `scope`, `ended`,
`tokens_per_second` and `permission_mode`. A failed tool, a model refusal and the end of a run carry a `reason` from a fixed list,
never the event's own sentence, a path or an argument. The form's client is `windows`, `macos` or `linux`.

Content is independent of the diagnostics switch and is private to authorized
product maintainers handling feedback. Store accepted content in restricted
storage with access auditing and encryption at rest. Exclude content and
tokens from telemetry, logs, dashboards, aggregates and backup retention
beyond expiry. Expire content and all copies after 30 days. Return a random,
unguessable `receipt` capability and `expires_at` UTC; the client shows them
only to the submitter. Delete early via `DELETE /v1/feedback/content` with the
receipt as `Authorization: Bearer …`. Successful deletion returns `204`;
an expired or already deleted receipt also returns `204`. Keep receipts out
of URLs and logs. Content is unavailable when retention and access controls
cannot be enforced. Content failure does not roll back a separately accepted
rating.

### Acknowledgement, retries and synthetic submissions

A new accepted request returns `201 {"accepted":true}` for ratings, with
`receipt` and `expires_at` additionally for content. For 24 hours a retry
with the same endpoint, token and canonical parsed body returns `200` and
the original acknowledgement without storing or counting again. Reusing the
token with a different body within that period is `409 token_conflict`.
The receiver stores a keyed digest for retry matching and the minimal
acknowledgement in a separate bounded store. Never correlate tokens across
endpoints. After the retry window the client asks for a new explicit
decision instead of resending automatically. On `429 rate_limited` or
`503 unavailable`, retain the reviewed form locally for explicit retry.
Other fixed errors are `400 invalid_payload`, `413 too_large`,
`415 invalid_type`, `422 unsupported_version`, `422 consent_required`,
`422 preview_required` and `422 secret_detected`. Error bodies have only
`{"error":"fixed_code"}`. Never echo submissions.

Tests and any live-intake probes use `X-Agentb-Synthetic: 1`. Validate them
with the same rules, return a synthetic acknowledgement and keep them out
of production counts and content storage. After acceptance their retry
state, where exercised, is isolated from real submissions. No draft,
declined action, automatic rating or automatic retry sends a request.

The executable protocol fixtures for both consumers are in
[feedback-v1-vectors.json](feedback-v1-vectors.json). The receiver uses
the stated consent and status cases before a sending client is admitted.

## Capture job counts

The proposed `capture.job.count` event carries `status`, `outcome` and
`count`. Status is one of `received`, `running`, `waiting_for_user`,
`done` or `failed`. Outcome is `pending`, `completed`, `declined`,
`interrupted`, `unavailable` or `run_failed`. Count is a positive
integer capped at 100. No capture, chat, flow, device, result or
attachment values occur in this event. Receiver admission is pending.

## Wanted fields (item 380)

Proposed here for the receiver first; the PC sends none of them until the
receiver admits it. Each is fixed words and whole numbers only: no path, name,
host, address, identifier, chat, file or message content. Elapsed values are
whole milliseconds saturated at 2147483647; counts are capped as stated.

| Event | Fields and fixed values |
|---|---|
| `image.transfer` | `phase`: `offer`, `send`, `verify`, `store`; `outcome`: `completed`, `failed`, `canceled`; `class`: `none`, `size`, `digest`, `type`, `link`, `storage`, `other`; `elapsed_ms` |
| `generated_file.transfer` | `variant`: `original`, `compressed`; `outcome`: `completed`, `failed`; `class`: `none`, `size`, `digest`, `link`, `storage`, `other`; `bytes` (capped at 2147483647); `elapsed_ms` |
| `schedule.create` | `outcome`: `created`, `refused`, `failed`; `reason`: `none`, `invalid_schedule`, `no_owner`, `limit`, `storage`, `other` |
| `schedule.settle` | `phase`: `state_commit`, `publish`, `notify`, `retain`; `outcome`: `completed`, `failed`; `class`: `none`, `storage`, `conflict`, `other`; `elapsed_ms` |
| `repeat.decision` | `decision`: `continued`, `asked`, `stopped`; `matches`: 0–100 |
| `workspace.prepare_failed` | `stage`: `resolve`, `create`, `permission`, `other`; `elapsed_ms` |
| `answer.copy` | `outcome`: `copied`, `failed`; `reason`: `none`, `denied`, `unavailable`, `other`; `elapsed_ms` |
| `speech.start` | `outcome`: `started`, `failed`, `canceled`; `reason`: `none`, `no_voice`, `blocked`, `interrupted`, `other`; `elapsed_ms` |
| `launch.result` | `route`: `shortcut`, `direct`, `sign_in`, `update`; `outcome`: `started`, `joined`, `refused`, `failed`; `elapsed_ms` |
| `tool.path` | `identity`: `process`, `service`, `operator`; `reason`: `none`, `outside`, `protected`, `missing`, `denied`, `other` |
| `command.steps` | `state`: `completed`, `failed`, `stopped`; `steps`: 0–100; `first_failed`: 0–100, 0 when none failed |
| `phone.chat_folder` | `result`: `created`, `refused`, `failed`; `reason`: `none`, `outside`, `protected`, `missing`, `limit`, `other` |
| `visualization.frame` | item 38k: `outcome`: `drawn`, `partly`, `refused`; `filled`: 0–16; `not_drawn`: 0–16; `reason`: `none`, `no_result`, `no_column`, `bad_line`, `too_large`, `other`; `elapsed_ms` |

`chat.restore_failed` gains `elapsed_ms` under the same rule.

```json proposed-vector:image.transfer
{"type":"image.transfer","at":"2026-12-15T09:00:00Z","phase":"verify","outcome":"failed","class":"digest","elapsed_ms":1840}
```
```json proposed-vector:generated_file.transfer
{"type":"generated_file.transfer","at":"2026-12-15T09:00:00Z","variant":"compressed","outcome":"completed","class":"none","bytes":482113,"elapsed_ms":920}
```
```json proposed-vector:schedule.create
{"type":"schedule.create","at":"2026-12-15T09:00:00Z","outcome":"refused","reason":"invalid_schedule"}
```
```json proposed-vector:schedule.settle
{"type":"schedule.settle","at":"2026-12-15T09:00:00Z","phase":"state_commit","outcome":"failed","class":"conflict","elapsed_ms":35}
```
```json proposed-vector:repeat.decision
{"type":"repeat.decision","at":"2026-12-15T09:00:00Z","decision":"asked","matches":4}
```
```json proposed-vector:workspace.prepare_failed
{"type":"workspace.prepare_failed","at":"2026-12-15T09:00:00Z","stage":"permission","elapsed_ms":210}
```
```json proposed-vector:answer.copy
{"type":"answer.copy","at":"2026-12-15T09:00:00Z","outcome":"copied","reason":"none","elapsed_ms":12}
```
```json proposed-vector:speech.start
{"type":"speech.start","at":"2026-12-15T09:00:00Z","outcome":"failed","reason":"no_voice","elapsed_ms":40}
```
```json proposed-vector:launch.result
{"type":"launch.result","at":"2026-12-15T09:00:00Z","route":"sign_in","outcome":"joined","elapsed_ms":600}
```
```json proposed-vector:tool.path
{"type":"tool.path","at":"2026-12-15T09:00:00Z","identity":"service","reason":"protected"}
```
```json proposed-vector:command.steps
{"type":"command.steps","at":"2026-12-15T09:00:00Z","state":"failed","steps":5,"first_failed":3}
```
```json proposed-vector:phone.chat_folder
{"type":"phone.chat_folder","at":"2026-12-15T09:00:00Z","result":"refused","reason":"outside"}
```
```json proposed-vector:visualization.frame
{"type":"visualization.frame","at":"2026-12-15T09:00:00Z","outcome":"partly","filled":3,"not_drawn":1,"reason":"no_column","elapsed_ms":18}
```
```json proposed-vector:chat.restore_failed
{"type":"chat.restore_failed","at":"2026-12-15T09:00:00Z","stage":"read","reason":"unreadable","elapsed_ms":64}
```

## The allow-list

These types travel in batches of their own, never beside the older types: a
receiver that does not know them yet refuses their batch (`422
unknown_event_type`) and not the rest. Exactly these types leave this PC; a field the
table names that the PC's allow-list does not keep is another client's, and any
field the allow-list does not keep is dropped in `internal/telemetry` before it can. A test fails when this table, the list in
`docs/TELEMETRY.md` and the allow-list differ (item 34z).

| Type | Fields |
|---|---|
| `trace` | `report_id`, `runs` |
| `run.summary` | `inference_calls`, `tool_calls`, `max_fill_pct`, `loop`, `stop_reason`, `ttft_ms`, `reasoning_tokens`, `compactions`, `approval_wait_seconds`, `wall_seconds` |
| `chat.restore_failed` | `stage`, `reason` |
| `model.perf` | `connection_kind`, `calls`, `ttft_ms`, `prompt_ms`, `tokens_per_second`, `prompt_tokens`, `cached_tokens`, `completion_tokens`, `reasoning_tokens`, `cache_hit_pct`, `cache_hit_pct_after_compaction`, `reasoning_share_pct` |
| `tool.perf` | `tools` |
| `model.behaviour` | `empty_replies`, `unparseable_tool_calls`, `unoffered_tool_calls`, `cut_by_length`, `thinking_only_answers` |
| `budget.drift` | `max_pct` |
| `compaction` | `count`, `kind`, `trigger`, `before`, `after`, `outcomes` |
| `chat.open` | `ms`, `source`, `status` (Windows only) |
| `approval.wait` | `card_kind`, `seconds`, `outcome`, `outside_kind`, `purpose_present` |
| `model.refused` | `status`, `error_type`, `connection_kind`, `count` |
| `connection.state` | `from`, `to`, `cause` |
| `update` | `check`, `install`, `from`, `to` |
| `install.result` | `action`, `stage`, `outcome`, `failure_class`, `from`, `to`, `duration_ms` |
| `update.stall` | `from`, `to`, `reason` |
| `settings.shape` | `connections`, `telemetry`, `os_version` |
| `app.start` | `listen_ms`, `window_ms`, `first_answer_ms`, `previous_exit` |
| `app.lifecycle` | `phase`, `previous_exit`, `cause`, `uptime_s` |
| `page.health` | `state_bytes`, `state_ms`, `page_load_ms`, `longest_freeze_ms`, `js_errors` |
| `link.health` | `connects`, `drops`, `reconnect_ms`, `refused`, `pushes`, `join_bytes`, `join_parts`, `silence_s`, `queue_full`, `inflight_bytes`, `rate_limited` |
| `link.session` | `role`, `sent`, `acked`, `unacked`, `received`, `received_unacked`, `ack_p50_ms`, `ack_max_ms`, `age_s`, `close`, `wake_to_connect_ms`, `state`, `code`, `queued_or_offline`, `peer_absent`, `peer_handshakes` |
| `link.handshake` | `step`, `elapsed_ms`, `outcome`, `wait`, `error`, `code`, `attempt`, `backoff_ms` |
| `install` | `step`, `class`, `from`, `to` |
| `resource` | `memory_peak_bytes`, `data_bytes`, `chats_bytes`, `chats`, `ram_bytes`, `arch`, `os_version` |
| `feature.use` | `chats_created`, `messages_sent`, `tools`, `attachments`, `voice`, `settings_pages`, `approvals` |
| `first_run.step` | step, outcome, ms, way, failure_class, found, address_fixed, key_needed |
| `first_run.score` | formula, score, speed, first_answer, context, tools, memory, prompt, load |
| `header.state` | `state`, `reason_code` |
| `route.use` | `route`, `count`, `ms` |
| `startup.stopped` | `phase`, `step`, `failure_class` |
| `direct.attempt` | `stage`, `class`, `nat`, `cand_host`, `cand_srflx`, `family`, `net`, `ms`, `fell_back`, `client` |
| `model.retry` | `cause`, `wait_ms`, `reused`, `idle_ms` |
| `model_retry` | `cause`, `attempt`, `answered` |
| `run.not_sent` | `cause`, `waited_seconds` |
| `credential.setup` | `kind`, `provider`, `outcome`, `failure_class`, `elapsed_seconds` |

Defined in this document and NOT sent by this PC — a phone client's, or still
awaiting the intake; the PC's allow-list does not send them:

| Type | Fields |
|---|---|
| `scheduled.outcome` | `outcome`, `reason`, `tries`, `waited_seconds`, `worked_seconds` |
| `schedule.check` | `ran`, `nothing`, `failed` |
| `chat.resync` | `cause` |
| `link.replaced` | `role`, `age_s`, `second` |
| `model.install` | `step`, `outcome`, `error`, `elapsed_s`, `bytes_done`, `bytes_total`, `backend`, `ram_bytes`, `gpu_bytes` |
| `ondevice.run` | `availability`, `errors`, `pictures`, `prewarm`, `routes`, `sizes` |
| `image.transfer` | `phase`, `outcome`, `class`, `elapsed_ms` |
| `generated_file.transfer` | `variant`, `outcome`, `class`, `bytes`, `elapsed_ms` |
| `schedule.create` | `outcome`, `reason` |
| `schedule.settle` | `phase`, `outcome`, `class`, `elapsed_ms` |
| `repeat.decision` | `decision`, `matches` |
| `workspace.prepare_failed` | `stage`, `elapsed_ms` |
| `answer.copy` | `outcome`, `reason`, `elapsed_ms` |
| `speech.start` | `outcome`, `reason`, `elapsed_ms` |
| `launch.result` | `route`, `outcome`, `elapsed_ms` |
| `tool.path` | `identity`, `reason` |
| `command.steps` | `state`, `steps`, `first_failed` |
| `phone.chat_folder` | `result`, `reason` |
| `visualization.frame` | `outcome`, `filled`, `not_drawn`, `reason`, `elapsed_ms` |

## Install and setup diagnostics (397)

These schema 1 event types carry the normal type and at fields. No messages, addresses, paths, identifiers, models, request values or server text are allowed. The Windows client sends retained update.stall records when its diagnostics sender starts.

- `install.result` has action install|update|uninstall, stage download|verify|stop-old|copy|register|start, outcome ok|failed|cancelled, failure_class none|access|locked|disk_full|network|timeout|signature|port_busy|settings|process_exit|other, from and to (numeric vN.N.N or unknown), duration_ms (0–86400000).
- `first_run.step` carries only the fixed O180 step, outcome, duration and optional way, reason and counts. `first_run.score` carries only the formula revision, score bands, token-count band and load state (see docs/TELEMETRY.md).
- `setup.step` has step opened|address_entered|models_listed|model_chosen|test_sent|test_answered|connection_saved|first_chat_sent, outcome ok|failed, server_kind llama.cpp|vLLM|Ollama|OpenAI-compatible|unknown, failure_class none|unreachable|tls|auth|http_4xx|http_5xx|timeout|refused_params|model_missing|other. Only refused_params includes field temperature|top_p|top_k|min_p|seed|max_tokens|max_completion_tokens|presence_penalty|frequency_penalty|repeat_penalty|reasoning_effort|stream_options|tools|tool_choice.
- `update.stall` has from and to as above and reason auto_update_off|user_postponed|run_in_progress|download_failed|other. Auto check is distinct from automatic installation. An unanswered offer does not prove a postponement. Windows records run_in_progress when an active run delays installation and download_failed when the download fails. Closing or replacing an unanswered offer emits no stall. Older clients could report other for these offers.

```json vector:install.result
{"type":"install.result","at":"2026-12-16T03:01:00Z","action":"update","stage":"copy","from":"v1.2.0","to":"v1.2.1","outcome":"failed","failure_class":"access","duration_ms":182}
```

```json vector:update.stall
{"type":"update.stall","at":"2026-12-16T03:02:00Z","from":"v1.62.545","to":"v1.62.546","reason":"download_failed"}
```

At most 64 local entries survive. A data purge removes them. Setup collection requires diagnostics to be on. Delivery requires consent and acknowledgement before clearing an entry. The existing install event reports a retained install or update using only step, class, from and to. An accepted batch clears the corresponding slot. Existing install successes without a phase use step finish.

## window.reload (proposed, local only)

Only field is kind, either timeout (three missed page replies) or renderer (main renderer exited). No address, script, draft or duration. Withhold until intake supports it.
