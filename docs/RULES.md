# Rules

This page lists every rule that can end a run, refuse a call, or change a result.
A rule that is not on this page does not exist; the build enforces the list, and adding a row requires your word named in that row.
Read each row as its exact trigger, visible words, setting, and authority.
This page describes the build of 2026-12-06.

## 1 THE RUN ENDS

| Rule | When | You see | Set where | Asked by |
| --- | --- | --- | --- | --- |
| **Your approval** |  |  |  |  |
| Your Stop | You press Stop while the model is answering, between an answer and a call, or while a tool runs. A queued run stopped before it starts ends as finished, detail stopped before dispatch. | `aborted_mid_model`, `aborted_mid_run`, `aborted_mid_tool` | always | built-in |
| App closed | You close the app (its close button, Alt+F4, the taskbar) or press Update while a run works, waits on you or compacts: the app stays open and asks, in the page. Keep working (the default, and Escape) leaves it running; Close and end the run ends it. With no run, it closes without asking. | `app_closed` | always | you 2026-12-09, item 36r |
| App ended | The app ended without closing: Windows shut down or signed out, or the process was ended or crashed. The next start records the run with the time of its last record. | `app_ended` | always | you 2026-12-09, item 36r |
| **Your folders and files** |  |  |  |  |
| Folder unavailable | The run ends before its first turn because the chat's folder is missing, is not a folder, or, for a scratch chat, cannot be created. | `workspace_not_runnable` | the chat's folder | built-in |
| Skills off | A queued request or scheduled job explicitly requires a skill and the selected agent has Skills switched off when the run starts. The message directs you to turn on Skills in Agents → Skills & Tools and try again. | `skills_disabled` | Agents → Skills & Tools | you, item 37f |
| **The model's context** |  |  |  |  |
| Context exhausted | The next request cannot fit the model window, even after compaction, or the server reports that its context is exhausted. The fixed prompt (system, skills, memory and tools) must fit under the ceiling — the window less the output reserve, one eighth of the window up to 32,768 — or the run stops before any request with "fixed prompt is N tokens and does not fit the M-token window" (you 2026-12-09, item 36s). | `context_exhausted` | connection context | built-in |
| Cycle detected | One tool's loop key gives the same result again: three times tells the model once; six ends the run as `cycle` in boundary-only mode, or asks you in approval mode. A different key starts a new streak. The same call with identical arguments and an identical result for the whole repeat window also ends it. | `cycle` | always; repeat window: cycle_window | you 2026-10-23 |
| Finished normally | The model completes the task. | `done` | always | built-in |
| Length reached | The model response reaches its output length, or one answer passes its answer ceiling. If the limit cuts a tool call off, the run ends at that reply. | `length` · The model's tool call was cut off | connection context | you 2026-12-01 |
| Announced, no call | The model twice in a row announces an action and makes no call. | `announced_action_and_stopped` | always | you 2026-10-19 |
| Malformed turn | The model declares a tool call but sends none, or returns calls with no offered name. The run ends at that reply. | `malformed_turn` · The model started a tool call and sent none / The model named a tool that is not offered | always | you 2026-12-01 |
| Model error | The model server returns an ordinary model error. | `model_error` | connection | built-in |
| Stream recovery exhausted | The model stream is empty or interrupted and the inference reaches its attempt or time limit. Continue uses the retained chat and completed tool results. | `model_stream_exhausted` | connection timeout | you, item 37q |
| Model unreachable | The configured model server cannot be reached. | `model_unreachable` | connection | built-in |
| Reasoning-only reply | The model returns reasoning but no final reply. | `reply_empty_reasoning_shown` | always | built-in |
| Reply empty | The model returns no usable reply. | `reply_empty` | always | built-in |
| **Scheduling** |  |  |  |  |
| Connection unavailable | A scheduled or queued run has no runnable connection. | `connection_not_runnable` | connection | built-in |
| Schedule timeout | A scheduled run reaches its configured duration. | `cron_timeout` | Settings → schedules → run time | built-in |
| Application closed | The application closes during a scheduled run. | `cron_shutdown` | Application shutdown | 2za |
| Wall-clock limit | A run reaches its configured wall-clock duration. | `wall_clock` | run time limit | built-in |

An update never restarts the app under a run: while one is in session the update row says it waits for the run to end, and Update asks as closing does. You, 2026-12-09, item 36r.

A run waits for a model slot when its connection reaches the Runs at once setting, the server's reported slot count, or one by default. The harness reads the server's metadata for that count. You, 2026-12-01, item 32t.

## 2 A CALL IS REFUSED

| Rule | When | You see | Set where | Asked by |
| --- | --- | --- | --- | --- |
| Local server ownership | Stop targets a server the app did not launch and no stop command is saved. | Save a stop command for a server started outside this app | Connections → server → stop command | you 2026-11-16, item 2yb |
| Skills off | A request explicitly asks to use a skill, or a run requests an installed skill definition, with Skills switched off for this agent. | Turn on Skills in Agents → Skills & Tools and try again. | Agents → Skills & Tools | you, item 37f |
| **Your approval** |  |  |  |  |
| Elevated application start | Agent_b starts with an elevated Administrator token. | SECURITY: Agent_b refuses to run with an elevated Administrator token; local administrators can launch it normally by double-clicking start-Agent_b.cmd in File Explorer (do not use Run as administrator) | always | item 2as |
| User override unavailable | A tool has no implementation for running as the signed-in user. | `error: tool %s has no user-identity override` | always | built-in |
| You decline | You answer No on a call approval card. No is never remembered: the next call asks again. | `error: call denied by user` | each card | not asked for; found 2026-11-29 |
| Choice the card does not offer | An answer names a choice the card does not show; it is refused and the card stays open. What each choice grants: Just once — this one call. Yes, for this chat — on a tool's card, later calls of that tool in this chat; on a service call, that service and method (or operation, or connector tool) only; on a Run as you card, later calls of the same kind of tool (file tools, or commands) run as you in this chat and no other kind; on a configured Run as you command, that command only; on a credential, that credential. Always allow this exact scope — that tool on that path, host, repository or connector, in every chat, for that kind of card only (a tool's card or a Run as you card), until you revoke it in Security; one saved before 2026-12-06 keeps covering every tool on its target. Always (outside the folder) — that folder and everything under it until you remove it. Chat answers end when the chat closes, when you press Revoke, or at restart. | `this card does not offer` | each card; Security → remembered approvals | item 34w |
| Helper connection declined | A helper would use another connection and you answer No. Only Yes, for this chat is remembered, until the chat closes, you press Revoke, or restart; Just once covers one helper and No is not remembered. | `was not approved` | the card, per chat | item 34w |
| Run as you declined | You deny a command that matches a Run as you rule. Yes, for this chat on it runs that command as you in this chat and nothing else. | `Run as you command rule` | Security → Run as you | not asked for; found 2026-11-29 |
| Confirm running as you after untrusted content | Shell or script execution would run as you after the chat received untrusted content. The one-time review is on by default in Permissions. The card offers Run once, Don't ask again in this chat, or No; Don't ask again in this chat ends this review for that chat and its helpers and for no other chat, until you press Revoke on the chat or reset it. A reply from a service saved in your Settings is yours and does not count as untrusted content; web pages, search results, fetched addresses, attachments and saved tool results still do. | `your confirmation is required to run this after reading untrusted content` | Permissions; the card, per chat | you 340; you 2026-12-05; you 2026-12-07, item 359 |
| Quick check before that confirmation (experimental) | Only when the Experimental quick check is on in Permissions → Advanced: before that card, one separate model call sees only your own messages, the tool, the command and the folder, and answers matches, does not match or unsure. Only a clean match runs the command without the card; anything else, a timeout or an unreadable answer shows the card with "An independent check could not tie this command to your request." Each check leaves a quiet line in the turn. Off by default; "Don't ask again in this chat" silences both. | `could not tie this command` | Permissions → Advanced → quick check | you 2026-12-05, item 34g |
| Delegate changes declined | You decline the writing helper’s changes. | `helper changes were not applied` | delegate approval card | not asked for; found 2026-11-29 |
| Service account denied | The service account is denied a path or command. An applicable Run as you override can be offered. | `service account was denied permission` | Security → service identity | not asked for; found 2026-11-29 |
| Service identity unavailable | A call requires service identity and it has not been set up. | `error: service identity not set up` | Security → service identity | not asked for; found 2026-11-29 |
| Identity override declined | You deny the offered Run as you override. Yes, for this chat on it covers later calls of the same kind of tool (file tools, or commands) as you in this chat, not every tool. | `override was offered and denied by the user` | override card | not asked for; found 2026-11-29 |
| Unattended boundary | A scheduled or unattended run reaches a call that would ask you; it is denied without asking. | `[!] boundary: ` | always | not asked for; found 2026-11-29 |
| Hook refuses | A `before_tool` hook exits 2; the call does not run. | `error: hook refused ` | hooks | not asked for; found 2026-11-29 |
| **Your folders and files** |  |  |  |  |
| PC-approved phone scope | A paired device requests a setting or folder beyond its current PC grant. | `phone_access_required` · Grant the specific read or write in local Phone settings. | Settings → Phone → Phone access | you, revised item 36b |
| Phone grant expired | A scoped request or continuation arrives after its local grant expires. | `phone_scope_expired` · Renew access on the PC. | Settings → Phone → Phone access | you, revised item 36b |
| Phone path refused | A scoped request names an invalid, unavailable or out-of-scope relative path. | `phone_path_refused` · Choose an accessible path within the approved folder. | Approved folder | you, revised item 36b |
| Phone folder cursor expired or changed | A folder page cannot continue its original cursor. | `phone_cursor_invalid` · Open the folder again. | Phone folder view | you, revised item 36b |
| Phone transfer cursor expired or changed | A part cannot continue its original file transfer. | `phone_transfer_invalid` · Start the transfer again. | Phone file view | you, revised item 36b |
| Phone file name collision | A completed upload has a destination name that already exists. | `phone_name_in_use` · Give the upload a new name or cancel. | Phone file view | you, revised item 36b |
| Project choice required | A repository note could belong to more than one active project. | `error: repository note refused: name one project: ` | always | built-in |
| Project missing | A repository note has no active project. | `error: repository note refused: no project is in scope` | always | built-in |
| Tool unavailable | The requested tool is absent or disabled for this agent. | `error: tool %s is not available` | Settings → profiles → tools | built-in |
| Credential store files | A built-in file tool targets a reserved credential storage filename or finds one during traversal; traversal omits those entries. | `credential store rule: file tools cannot access stored credential files` | always, built-in file tools | you, item 306 |
| Outside the folder | A call crosses the chat’s folder boundary. An existing path can raise an approval card; a command awaiting approval does not start. | `path is outside the folder`, `command was not started` | the chat’s folder; folder approval | not asked for; found 2026-11-29 |
| New file outside the folder | A model file tool attempts to create a file outside the chat’s folder. | `a write outside the folder is refused` | the chat’s folder | not asked for; found 2026-11-29 |
| Binary file | A text read or edit targets a binary file. | `binary file refused` | read_file, edit_file | not asked for; found 2026-11-29 |
| Unsafe archive member | A read targets a zip member that cannot be safely addressed. | `zip member refused` | read_file | not asked for; found 2026-11-29 |
| Undo needs a regular file | Taking an undo snapshot targets something other than a regular file. | `undo snapshot refused non-file` | file snapshots for diffs and Retry (38x) | not asked for; found 2026-11-29 |
| Stale write | The file changed since the model read it. | `changed since you read it`, `re-read before editing.` | always | not asked for; found 2026-11-29 |
| Incomplete workbook | A Markdown table cannot be written whole. The workbook write ends before changing the file and identifies the table in the error. | `workbook write refused` | Excel writes | item 35f, block 467 |
| **Commands** |  |  |  |  |
| Deny list | A command, script or tool server names a denied command. | `blocked by deny list` | shell → deny | not asked for; found 2026-11-29 |
| Interpreter | python or node runs only as you; an interpreter that is missing or a Store stub is not started. | `runs only as you; needs Run as you`, `is not installed on this host, or is not on PATH`, `a Microsoft Store alias stub cannot be used` | Security, Run as you | not asked for; found 2026-11-29 |
| Command limits | A command passes its time limit; a fifth process starts in one chat. | `timed out after %ds; partial output:`, `at most 4 processes may run in one chat` | Settings → Permissions → Command time limit (2 minutes by default), Longest a command may ask for (20 minutes by default) | you 2026-12-01, item 33e |
| **The web** |  |  |  |  |
| Unsupported content | `fetch_url` gets content that is neither text, HTML, JSON, XML nor PDF. | `binary or unsupported content type refused` | always | you 2026-11-29, item 30s |
| TLS pin mismatch | `fetch_url` reaches a host whose certificate matches none it presented earlier in this process. | `pin verification failed for` | always, until Agent_b restarts | you 2026-11-29, item 30s |
| Application listener | A fetch or service call targets the app’s own listener. | `refused the Agent_b listener` | the app listener | not asked for; found 2026-11-29 |
| URL user information | A fetch URL includes user information. | `URL user information is not allowed` | fetch_url | not asked for; found 2026-11-29 |
| Fetch domains | A fetch target is outside the configured allow list or on the deny list. | `is not in tools.fetch.allow_domains`, `is in tools.fetch.deny_domains` | tools → fetch | not asked for; found 2026-11-29 |
| Fetch redirects | A redirect exceeds the configured maximum or its new URL fails the fetch checks. | `redirect limit exceeded` or the same target refusal | tools → fetch → max_redirects | not asked for; found 2026-11-29 |
| **Services and credentials** |  |  |  |  |
| Credential over plain HTTP | A stored credential's address, or a service holding one, is not https. | `a credential goes only to https` | Security, Credentials | you 2026-11-29, item 30s |
| Credential origin | A request or redirect goes to another origin than the credential's. | `so it was not attached`, `the redirect was not followed` | Security, Credentials | not asked for; found 2026-11-29 |
| Service methods | A request names a method the connector does not allow. | `refused by the allowed methods rule` | Settings → connectors | not asked for; found 2026-11-29 |
| Service path | The request path would escape the connector’s base URL. | `path escape outside configured base_url refused` | Settings → connectors | not asked for; found 2026-11-29 |
| Service Authorization | A tool call tries to provide its own Authorization header. | `Authorization is always configured by the service` | Settings → connectors | not asked for; found 2026-11-29 |
| Changed service document | The approved imported document is unreadable or has changed since approval. | `so its operations are refused` | Settings → connectors | not asked for; found 2026-11-29 |
| Undeclared service input | The call names an operation or passes a parameter the approved document does not offer. | `the document declares no operation named`, `takes no parameter` | Settings → connectors | not asked for; found 2026-11-29 |
| Stored credential consent | Ask before use is on and a model tool would acquire or reuse a stored key, signed-in account or login without a current approval. No answer or No reads no secret; unattended jobs use their existing refusal. Chat grants expire after the saved idle hours (0 never), close or restart. Up to 4096 grants per chat are retained; at capacity the error offers Just once and preserves all existing grants. | Use a stored credential?; credential name not approved | Security, Credentials: ask before use / ask again after idle | you 2026-11-16, item 2ye |
| Credential setup | A call needs a key, login or sign-in that cannot be used. You can complete setup in Settings. | Credential needed | Security, Credentials | you 2026-11-20, items 2zh and 2zi |
| Stored SSH password once | The verified SSH child repeats its password prompt after receiving a stored login. | stored login for user@host `was refused` | stored login | you 2026-11-16, item 2yd |
| Only the matching SSH password prompt | A prompt is for another user/host/port, a host key, a key passphrase or anything else. No password is sent; only this call's verified SSH child is ended so Windows SSH cannot send an empty password instead. No command option is refused. | no stored login for user@host for a password mismatch; otherwise the SSH failure | stored login | you 2026-11-16, item 2yd |
| **The model's context** |  |  |  |  |
| Busy model server | Another chat's run holds the same model server and the server refuses this chat's request as busy (503 naming a slot or busy, or 529). The turn waits until that run ends, up to 10 minutes, at most 3 times in one call, and is sent again; Stop ends the wait. A refusal it cannot wait out ends the run with the sentence. | `The model server refused the request because it was busy.` | the connection's runs at once | item 345 |
| Quota or rate limit | The model provider refuses with 429 or 402, or names a quota or rate limit. The run ends with the sentence ahead of the provider's own words. | `The model provider refused the request: quota or rate limit.` | the provider's account | item 345 |
| Call error | A tool returns an error to the model. | `error: ` | always | built-in |
| **Memory and skills** |  |  |  |  |
| Scope invalid | A saved note names a scope outside the offered choices. | `error: scope %q is not one of user, repository or environment` | always | you 2026-10-08 |
| Scope required | A saved note omits its scope. | `error: scope is required: user, repository, or environment` | always | you 2026-10-08 |
| Memory line | Save a standing rule as one sentence of at most 200 characters. A longer note goes whole into a named record. | `too long for memory` | 200 characters | approved 2026-12-08 15:47, item 365 g1 |
| Memory budget | Above 4,000 tokens by default, move the longest lines whole to records until memory fits and report their names. | `Moved to records` | memory → max tokens | approved 2026-12-08 15:47, item 365 g3 |
| Memory upgrade | Once per profile move active notes over 200 characters to records and report counts moved and kept. | `Memory upgrade moved` | one-time migration | approved 2026-12-08 15:47, item 365 g6 |
| Memory read-only | The command-line `agentb` runs without `--memory`. | `error: memory is read-only in this run` | `--memory` | not asked for; found 2026-11-29 |
| Built-in skill replacement | A replace or a skill proposal names an included skill. | `cannot be replaced` | always | you 2026-11-29, item 30s |
| Skill proposal | A proposed skill folder has no valid SKILL.md or cannot be read. | `skill proposal refused` | always | planner 2026-11-29, kept by you |
| Delegate helper | The writing helper cannot start. | `writing helper refused` | always | not asked for; found 2026-11-29 |
| Helper tools | A helper is asked to have a tool it would not get: one that is off for the agent, a writing tool without write, or call_service on its own. Named with its reason before the helper starts. | `the helper cannot have` | the agent's tools; delegate tools | planner 2026-12-05, item 2rt check 12 |
| Helper read service | read_service names an MCP service, a service without GET or HEAD, something that is not an https origin, or call_service is off. Refused before the helper starts. | `read_service` | delegate read_service | planner 2026-12-05, item 347 |
| Helper read grant | A helper with a read-only service calls anything but GET or HEAD on that one service, or another destination. Checked before any key or network use; a redirect to another origin is not followed. | `this helper may only read` | delegate read_service | planner 2026-12-05, item 347 |
| Helper connector change | A helper with a read-only service proposes a connector change. | `a read-only helper cannot` | delegate read_service | planner 2026-12-05, item 347 |
| Helper check-in | After 25 tool calls or 10 minutes since starting or since the last check-in, whichever comes first, a running helper reports its findings, current work and counts to the parent and continues. The parent can cancel or instruct one running helper by its reference. | `check-in` | delegate | you 2026-12-08 09:19, item 360 |
| **Paired chat requests** |  |  |  |  |
| Chat action fields | A paired chat action contains an unexpected field, a path, invalid encoding or lacks its required confirmation or identifiers. | 400 | app-message v1 | you 2026-11-29 and 2026-11-30 |
| Delivered item unavailable | The item lacks a matching PC-origin delivery record or the exchange copy is missing or changed. | 404 | app-message v1 | you 2026-11-29 |
| Capture ID reused for different bytes | A paired upload repeats a capture ID with different contents. | 409 capture id already holds different content | always | you 2026-12-07, item 354 |
| One run per capture and flow | A paired upload repeats the same capture and selected PC flow. | The first job's status is returned. | always | you 2026-12-12, item 35o |
| Capture flow folder watch | A settled file in an enabled flow's watched folder matches the flow's kinds and the watch is active. | A capture job opens a chat, asks for approval under the user's approval mode, and files the original in `done` or `failed`. | Agents → Skills & Tools and the approval setting | you, item 395 |
| Phone photo request | The agent calls `ask_photo`. The linked phone can send a photo, say it is queued, or decline. Stop or two minutes without an answer ends the wait. | No phone linked. / Photo is on its way. / Photo declined. / No photo answer arrived. | the agent's configured toolset | you 2026-12-12, item 35p |
| Phone transfer size | A phone declares an upload above 500 MB or requests a delivered file above 500 MB. | 413 file_too_large | phone transfer | you 2026-12-01 |
| Paired file size | An inline download exceeds 4 MiB or an inline upload exceeds the lower of 4 MiB and the desktop attachment limit. | 413 | attachment settings and broker framing | you 2026-11-29 |

## 3 A RESULT IS CHANGED

| Rule | When | You see | Set where | Asked by |
| --- | --- | --- | --- | --- |
| Git sign-in unavailable | Git in the shell has no usable sign-in and reports that terminal prompting is disabled. Git and its credential manager run noninteractively; existing sign-ins are still usable. | git needs a sign-in on this computer: sign in once from your own terminal | always, shell child environment | you 2026-11-16 23:14–23:17, item 2yp: yes to a check first and a fix only if it shows a problem |
| Worktree review | A review may read an existing workspace. It will not run an opaque command, shelve work, rewrite repository state or launch a writing helper. Replacing a named file from the index makes a separate one-call approval and checks that the file and index still match. | `error: protected worktree review requires read-only discovery or an isolated verification run` · `error: protected worktree change was not approved for this call` | review or verification | you, item 37r |
| **The model's context** |  |  |  |  |
| Whole tool reference on first use | `call_service` is offered short (`visualization` was too, until item 38k made its whole form short). The first call of it in a chat — drawn, answered or refused — and the first after a compaction removed it, gets the tool's whole reference after its result. Every argument in the reference is accepted from the first call. | `The whole reference for` the tool, after the call's result | always | you 2026-12-09, item 36s |
| Result saved and cut | A tool result exceeds the remaining model context. The chat verifies the saved bytes and offers the first unseen byte as a cursor. | `[tool result cut: %d of %d bytes returned; limit %d tokens; full output saved; use read_file path=%s offset=%d]` | connection context | you 33v |
| Result save failed | A tool result exceeds the remaining model context and saving its full text fails. | `[tool result cut: %d bytes; saving the full output failed: %v]` | connection context | built-in |
| Retained result expired or full | The saved result is missing, expired or invalid, or a new spill would exceed the applicable byte or file quota. | Saved tool result unavailable, or the quota reason in the cut notice. | Settings → Storage → Retained results | you 33w |
| Server size refusal | The server refuses a request for its byte size, message count or context window. The run ends without changing limits, compacting or retrying for that refusal. | The server's own sentence, verbatim, followed by the estimated prompt size and requested reply size. | connection context | you 2026-11-17, items 2ys and 2zx |
| Results pruned at the line | At the compaction line, older tool results are at least half of the changeable context. Outside the kept newest work (a quarter of the room), results are removed in order — repeats of a later call and reads since rewritten or read whole, then command output, fetched pages, other reads oldest first, the task's own files last — until the context is at 60% of the line and more than half of it is gone; each becomes one line naming what it was. If the order can free less than a tenth of the room, or cannot reach that target, the summary runs. | `[%s result removed at compaction, %d tokens; recall reads it]`, `[%s %s removed at compaction, %d tokens; recall reads it]`, `no read left of:` | connection context | you 2026-10-22; 2026-12-09, item 36m |
| Compaction when a run ends | A run ends as done and the chat's context is past the model's "Compact when a run ends, from" line (65% of the usable context unless set; blank is off; never above "Compact at"). The chat compacts then, by the same rule as at the line, before the next message is taken. A stopped, failed or waiting run does not. | `run_end` (the chat row reads "run ended past the run-end line") | Settings → Models → a model → Advanced → Compact when a run ends, from | you 2026-12-09 09:30 "can we time it to aim for when a turn ends", 09:31 "lets go with the first one for now"; item 36n |
| Older results on restore | A retained result predates the latest user message anchored by a run. The restored context holds a stub while the journal retains the original. | `[elided: %s %s, %d tokens]` | retained-chat restore | not asked for; found 2026-11-29 |
| Answer cut off | Output that reached its limit or ceiling is kept and marked. When thinking consumes the full output limit before an answer, the stop detail names that limit. | `[truncated]` | connection context | not asked for; found 2026-11-29 |
| Chat authorship | Recall names the author of each message. Internal notes stay separate from your words and the agent’s replies. Recovery refers to message IDs without repeating your words. A partial read alone does not keep an old task open. | Recall author | always | you 2026-12-15, “agent b put a harness note in a chat, thought it was from me and answered it”, item 38s |
| **Tool output** |  |  |  |  |
| Cursor-paged reads | A page with no records repeats the cursor just used. The read ends as partial. | `empty page repeated its cursor` | service batch reads | you 2026-12-09, item 36w |
| Command output | Capture reaches 1 MiB, or output exceeds the configured head and tail line allowance. | `output bytes omitted at the 1 MiB capture bound`, `lines omitted` | shell → output line limits; fixed capture bound | not asked for; found 2026-11-29 |
| Listing and search output | A directory listing, glob, grep or symbol list exceeds its entry allowance. | `more entries]`, `[truncated: %d of %d paths shown]`, `matches shown]` | the respective tool’s limits | not asked for; found 2026-11-29 |
| Edit diagnostic | An edit diagnostic is longer than 2,048 characters. | `[… cut …]` | edit_file | not asked for; found 2026-11-29 |
| Hook output | An after_tool hook returns more than 2,000 characters. | `[hook output; cut to 2,000 characters]` | hooks | not asked for; found 2026-11-29 |
| **The web** |  |  |  |  |
| Search engine benched | A search engine is temporarily skipped after its recorded failures or rate limit. | `engines_benched: %s` | Settings → tools → web search | you 2026-09-28 |
| Fetch byte limit | The response body exceeds the configured byte limit. | `source_truncated: ` is true | tools → fetch → max_bytes | not asked for; found 2026-11-29 |
| Fetch paywall or 403 | A non-success response looks like a paywall, or returns 403. | `paywall: `, `HTTP status 403; retry with via: browser` | fetch_url | not asked for; found 2026-11-29 |
| Cursor-paged reads | A page with no records repeats the cursor just used. The read ends as partial. | `empty page repeated its cursor` | service batch reads | you 2026-12-09, item 36w |
| Command output | A script or command exits while a background process holds its output open. The call returns with the captured output. | `A background process kept the output pipe open.` | shell, run_script, process | you 2026-12-09, item 36z |
| **Evaluate** |  |  |  |  |
| Evaluate's requests | Only when you press Eval (and in setup, where it already runs): the capability checks, ten one-call briefs with reasoning off, then short requests sent one, two, four and eight at once, stopping at the first level a request is refused or dropped or the total tokens per second is not a tenth above the level below. Never at start and never on a run. What each did is kept in the evaluation's log file in AgentB's data, not on the screen. | `runs at once: measured` | Models → Advanced → Eval | you 2026-12-07, item 356 |
| Values Evaluate sets | When Eval ends it shows one grade: A, all ten briefs answered with a well-formed call; B, eight or nine; C, five to seven; F, fewer, or the test could not run. Runs at once you have not typed uses the measured number; a number you typed is kept and the measured one is shown beside it as recommended, which Recommended applies. The context window the server reports is recommended beside the context size; when it reports none, none is recommended. | `grade ` | Models → Advanced → Eval, Recommended | you 2026-12-07, item 356 |
| **Schedules** |  |  |  |  |
| Later try when the model never answered | A scheduled run ends before any model answer because its model server refused or dropped the connection on each of the run's own tries. It is not the job's run for its period: the job is tried again 5, 15 and 30 minutes later while the period lasts, and only the last failure is counted and notified, once. A run you stop, or one that reached the model, is counted as before. | `The model server did not answer` | always | you 2026-12-07, item 355 |

## RELEASE SIGNING

Read-aloud uses a local Windows voice by default. You can download and select Kokoro in Settings → Appearance. Its files must match their pinned size and hash before use. Removing the pack returns read-aloud to the Windows default. You requested this on 2026-12-16 (39a).

The project owner authorized Artifact Signing on 2026-12-15 (38z). Deployment requires the pinned Azure sign-in, the release profile and a valid timestamp for every shipped executable and script, including catalog coverage for the batch launcher. A missing signature or timestamp refuses deployment and identifies the file. The installer verifies the embedded CLI by durable profile EKU. Expired subscriptions prevent new signing. Previously timestamped releases remain valid unless revoked.

## WHAT IS NOT A RULE

The per-result window pointer tells the model where the saved remainder is; it adds no stop or refusal.
The engine-benched header reports the dated engine state; it adds no restriction beyond the row above.
