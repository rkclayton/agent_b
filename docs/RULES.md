# Rules

This page records rules that end a run, refuse a call or change a result.
Each row gives the trigger, what you see, its setting and who asked for it.
The build checks documented stop reasons, registered rule statements and the inventory of existing outcomes.
Reviewed on 2026-12-17.

## 1 THE RUN ENDS

| Rule | When | You see | Set where | Asked by |
| --- | --- | --- | --- | --- |
| **Your approval** |  |  |  |  |
| Your Stop | You press Stop while the model is answering, between an answer and a call, or while a tool runs. A queued run stopped before it starts ends as finished, detail stopped before dispatch. | `aborted_mid_model`, `aborted_mid_run`, `aborted_mid_tool` | always | not asked for; found 2026-12-17 |
| App closed | You close the app (its close button, Alt+F4, the taskbar) or press Update while a run works, waits on you or compacts: the app stays open and asks, in the page. Keep working (the default, and Escape) leaves it running; Close and end the run ends it. With no run, it closes without asking. | `app_closed` | always | planner, item 36r |
| App ended | The app ended without closing: Windows shut down or signed out, or the process was ended or crashed. The next start records the run with the time of its last record. | `app_ended` | always | planner, item 36r |
| **Your folders and files** |  |  |  |  |
| Folder unavailable | The run ends before its first turn because the chat's folder is missing, is not a folder, or, for a scratch chat, cannot be created. | `workspace_not_runnable` | the chat's folder | not asked for; found 2026-12-17 |
| Skills off | A queued request or scheduled job explicitly requires a skill and the selected agent has Skills switched off when the run starts. The message directs you to turn on Skills in Agents → Skills & Tools and try again. | `skills_disabled` | Agents → Skills & Tools | planner, item 37f |
| **The model's context** |  |  |  |  |
| Context exhausted | The next request cannot fit the model window, even after compaction, or the server reports that its context is exhausted. The fixed prompt (system, skills, memory and tools) must fit under the ceiling — the window less the output reserve, one eighth of the window up to 32,768 — or the run stops before any request with "fixed prompt is N tokens and does not fit the M-token window" (item 36s). | `context_exhausted` | connection context | not asked for; found 2026-12-17 |
| Cycle detected | One tool's loop key gives the same result again: three times tells the model once; six ends the run as `cycle` in boundary-only mode, or asks you in approval mode. A different key starts a new streak. The same call with identical arguments and an identical result for the whole repeat window also ends it. | `cycle` | always; repeat window: cycle_window | not asked for; found 2026-12-17 |
| Finished normally | The model completes the task. | `done` | always | not asked for; found 2026-12-17 |
| Length reached | The model response reaches its output length, or one answer passes its answer ceiling. If the limit cuts a tool call off, the run ends at that reply. | `length` · The model's tool call was cut off | connection context | not asked for; found 2026-12-17 |
| Announced, no call | The model twice in a row announces an action and makes no call. | `announced_action_and_stopped` | always | not asked for; found 2026-12-17 |
| Work until done | A reply without a tool call leaves tasks open, including an empty reply. The run continues with a reminder. It stops after two consecutive reminders with the same list, or after three without a tool call. | `tasks_stuck` · The stop names the limit reached | always | you 2026-12-17 “of course i want him to work until done”, item 3af and item 3an |
| Malformed turn | The model declares a tool call but sends none, or returns calls with no offered name. The run ends at that reply. | `malformed_turn` · The model started a tool call and sent none / The model named a tool that is not offered | always | not asked for; found 2026-12-17 |
| Model error | The model server returns an ordinary model error. | `model_error` | connection | not asked for; found 2026-12-17 |
| Stream recovery exhausted | The model stream is empty or interrupted and the inference reaches its attempt or time limit. Continue uses the retained chat and completed tool results. | `model_stream_exhausted` | connection timeout | planner, item 37q |
| Model unreachable | The configured model server cannot be reached. | `model_unreachable` | connection | not asked for; found 2026-12-17 |
| Reasoning-only reply | The model returns reasoning but no final reply. | `reply_empty_reasoning_shown` | always | not asked for; found 2026-12-17 |
| Reply empty | The model returns no usable reply. | `reply_empty` | always | not asked for; found 2026-12-17 |
| **Scheduling** |  |  |  |  |
| Connection unavailable | A scheduled or queued run has no runnable connection. | `connection_not_runnable` | connection | not asked for; found 2026-12-17 |
| Schedule timeout | A scheduled run reaches its configured duration. | `cron_timeout` | Settings → schedules → run time | not asked for; found 2026-12-17 |
| Application closed | The application closes during a scheduled run. | `cron_shutdown` | Application shutdown | planner, item 2za |
| Wall-clock limit | A run reaches its configured wall-clock duration. | `wall_clock` | run time limit | not asked for; found 2026-12-17 |

An update never restarts the app under a run: while one is in session the update row says it waits for the run to end, and Update asks as closing does. You, 2026-12-09, item 36r.

A run waits for a model slot when its connection reaches the Runs at once setting, the server's reported slot count, or one by default. The harness reads the server's metadata for that count. You, 2026-12-01, item 32t.

## 2 A CALL IS REFUSED

| Rule | When | You see | Set where | Asked by |
| --- | --- | --- | --- | --- |
| Local server ownership | Stop targets a server the app did not launch and no stop command is saved. | Save a stop command for a server started outside this app | Settings → Models → server card → Stop command | planner, item 2yb |
| Skills off | A request explicitly asks to use a skill, or a run requests an installed skill definition, with Skills switched off for this agent. | Turn on Skills in Agents → Skills & Tools and try again. | Agents → Skills & Tools | planner, item 37f |
| **Your approval** |  |  |  |  |
| Elevated application start | Agent_b starts with an elevated Administrator token. | SECURITY: Agent_b refuses to run with an elevated Administrator token; local administrators can launch it normally by double-clicking start-Agent_b.cmd in File Explorer (do not use Run as administrator) | always | not asked for; found 2026-12-17 |
| User override unavailable | A tool has no implementation for running as the signed-in user. | `error: tool %s has no user-identity override` | always | not asked for; found 2026-12-17 |
| You decline | You answer No on a call approval card. No is never remembered: the next call asks again. | `error: call denied by user` | each card | not asked for; found 2026-11-29 |
| Agent instructions proposal | An agent proposes new instructions for itself. The card shows the old and proposed text. Apply saves that agent's instructions. Dismiss leaves them as they were. A proposal expires if the original instructions change before it is applied. | Apply · Dismiss | each instruction proposal, including in boundary-only mode | planner, item 3aj |
| Choice the card does not offer | An answer names a choice the card does not show; it is refused and the card stays open. What each choice grants: Just once — this one call. Yes, for this chat — on a tool's card, later calls of that tool in this chat; on a service call, that service and method (or operation, or connector tool) only; on a Run as you card, later calls of the same kind of tool (file tools, or commands) run as you in this chat and no other kind; on a configured Run as you command, that command only; on a credential, that credential. Always allow this exact scope — that tool on that path, host, repository or connector, in every chat, for that kind of card only (a tool's card or a Run as you card), until you revoke it in Security; one saved before 2026-12-06 keeps covering every tool on its target. Always (outside the folder) — that folder and everything under it until you remove it. Chat answers end when the chat closes, when you press Revoke, or at restart. | `this card does not offer` | each card; Security → remembered approvals | planner, item 34w |
| Helper connection declined | A helper would use another connection and you answer No. Only Yes, for this chat is remembered, until the chat closes, you press Revoke, or restart; Just once covers one helper and No is not remembered. | `was not approved` | the card, per chat | planner, item 34w |
| Run as you declined | You deny a command that matches a Run as you rule. Yes, for this chat on it runs that command as you in this chat and nothing else. | `Run as you command rule` | Security → Run as you | not asked for; found 2026-11-29 |
| Confirm running as you after untrusted content | Shell or script execution would run as you after the chat received untrusted content. The one-time review is on by default in Permissions. The card offers Run once, Don't ask again in this chat, or No; Don't ask again in this chat ends this review for that chat and its helpers and for no other chat, until you press Revoke on the chat or reset it. A reply from a service saved in your Settings is yours and does not count as untrusted content; web pages, search results, fetched addresses, attachments and saved tool results still do. | `your confirmation is required to run this after reading untrusted content` | Permissions; the card, per chat | planner, item 340, 359 |
| Quick check before that confirmation (experimental) | Only when the Experimental quick check is on in About → Experimental: before that card, one separate model call sees only your own messages, the tool, the command and the folder, and answers matches, does not match or unsure. Only a clean match runs the command without the card; anything else, a timeout or an unreadable answer shows the card with "An independent check could not tie this command to your request." Each check leaves a quiet line in the turn. Off by default; "Don't ask again in this chat" silences both. | `could not tie this command` | About → Experimental → quick check | planner, item 34g |
| Delegate changes declined | You decline the writing helper’s changes. | `helper changes were not applied` | delegate approval card | not asked for; found 2026-11-29 |
| Service account denied | The service account is denied a path or command. An applicable Run as you override can be offered. | `service account was denied permission` | Security → service identity | not asked for; found 2026-11-29 |
| Service identity unavailable | A call requires service identity and it has not been set up. | `error: service identity not set up` | Security → service identity | not asked for; found 2026-11-29 |
| Identity override declined | You deny the offered Run as you override. Yes, for this chat on it covers later calls of the same kind of tool (file tools, or commands) as you in this chat, not every tool. | `override was offered and denied by the user` | override card | not asked for; found 2026-11-29 |
| Unattended boundary | A scheduled or unattended run reaches a call that would ask you; it is denied without asking. | `[!] boundary: ` | always | not asked for; found 2026-11-29 |
| Hook refuses | A `before_tool` hook exits 2; the call does not run. | `error: hook refused ` | hooks | not asked for; found 2026-11-29 |
| **Your folders and files** |  |  |  |  |
| PC-approved phone scope | A paired device requests a setting or folder beyond its current PC grant. | `phone_access_required` · Grant the specific read or write in local Devices settings. | Settings → Devices → Phone access | planner, item 36b |
| Phone grant expired | A scoped request or continuation arrives after its local grant expires. | `phone_scope_expired` · Renew access on the PC. | Settings → Devices → Phone access | planner, item 36b |
| Phone path refused | A scoped request names an invalid, unavailable or out-of-scope relative path. | `phone_path_refused` · Choose an accessible path within the approved folder. | Approved folder | planner, item 36b |
| Phone folder cursor expired or changed | A folder page cannot continue its original cursor. | `phone_cursor_invalid` · Open the folder again. | Phone folder view | planner, item 36b |
| Phone transfer cursor expired or changed | A part cannot continue its original file transfer. | `phone_transfer_invalid` · Start the transfer again. | Phone file view | planner, item 36b |
| Phone file name collision | A completed upload has a destination name that already exists. | `phone_name_in_use` · Give the upload a new name or cancel. | Phone file view | planner, item 36b |
| Project choice required | A repository note could belong to more than one active project. | `error: repository note refused: name one project: ` | always | not asked for; found 2026-12-17 |
| Project missing | A repository note has no active project. | `error: repository note refused: no project is in scope` | always | not asked for; found 2026-12-17 |
| Tool unavailable | The requested tool is absent or disabled for this agent. | `error: tool %s is not available` | Settings → profiles → tools | not asked for; found 2026-12-17 |
| Credential store files | A built-in file tool targets a reserved credential storage filename or finds one during traversal; traversal omits those entries. | `credential store rule: file tools cannot access stored credential files` | always, built-in file tools | planner, item 306 |
| Outside the folder | A call crosses the chat’s folder boundary. An existing path can raise an approval card; a command awaiting approval does not start. | `path is outside the folder`, `command was not started` | the chat’s folder; folder approval | not asked for; found 2026-11-29 |
| New file outside the folder | A model file tool attempts to create a file outside the chat’s folder. | `a write outside the folder is refused` | the chat’s folder | not asked for; found 2026-11-29 |
| Binary file | A text read or edit targets a binary file. | `binary file refused` | read_file, edit_file | not asked for; found 2026-11-29 |
| Unsafe archive member | A read targets a zip member that cannot be safely addressed. | `zip member refused` | read_file | not asked for; found 2026-11-29 |
| Undo needs a regular file | Taking an undo snapshot targets something other than a regular file. | `undo snapshot refused non-file` | file snapshots for diffs and Retry (38x) | not asked for; found 2026-11-29 |
| Stale write | The file changed since the model read it. | `changed since you read it`, `re-read before editing.` | always | not asked for; found 2026-11-29 |
| Incomplete workbook | A Markdown table cannot be written whole. The workbook write ends before changing the file and identifies the table in the error. | `workbook write refused` | Excel writes | planner, item 35f |
| **Commands** |  |  |  |  |
| Deny list | A command, script or tool server names a denied command. | `blocked by deny list` | shell → deny | not asked for; found 2026-11-29 |
| Interpreter | python or node runs only as you; an interpreter that is missing or a Store stub is not started. | `runs only as you; needs Run as you`, `is not installed on this host, or is not on PATH`, `a Microsoft Store alias stub cannot be used` | Security, Run as you | not asked for; found 2026-11-29 |
| Command limits | A command passes its time limit; a fifth process starts in one chat. | `timed out after %ds; partial output:`, `at most 4 processes may run in one chat` | Settings → Permissions → Command time limit (2 minutes by default), Longest a command may ask for (20 minutes by default) | planner, item 33e |
| **The web** |  |  |  |  |
| Unsupported content | `fetch_url` gets content that is neither text, HTML, JSON, XML nor PDF. | `binary or unsupported content type refused` | always | planner, item 30s |
| TLS pin mismatch | `fetch_url` reaches a host whose certificate matches none it presented earlier in this process. | `pin verification failed for` | always, until Agent_b restarts | planner, item 30s |
| Application listener | A fetch or service call targets the app’s own listener. | `refused the Agent_b listener` | the app listener | not asked for; found 2026-11-29 |
| URL user information | A fetch URL includes user information. | `URL user information is not allowed` | fetch_url | not asked for; found 2026-11-29 |
| Fetch domains | A fetch target is outside the configured allow list or on the deny list. | `is not in tools.fetch.allow_domains`, `is in tools.fetch.deny_domains` | tools → fetch | not asked for; found 2026-11-29 |
| Fetch redirects | A redirect exceeds the configured maximum or its new URL fails the fetch checks. | `redirect limit exceeded` or the same target refusal | tools → fetch → max_redirects | not asked for; found 2026-11-29 |
| **Services and credentials** |  |  |  |  |
| Credential over plain HTTP | A stored credential's address, or a service holding one, is not https. | `a credential goes only to https` | Security, Credentials | planner, item 30s |
| Credential origin | A request or redirect goes to another origin than the credential's. | `so it was not attached`, `the redirect was not followed` | Security, Credentials | not asked for; found 2026-11-29 |
| Service methods | A request names a method the connector does not allow. | `refused by the allowed methods rule` | Settings → connectors | not asked for; found 2026-11-29 |
| Service path | The request path would escape the connector’s base URL. | `path escape outside configured base_url refused` | Settings → connectors | not asked for; found 2026-11-29 |
| Service Authorization | A tool call tries to provide its own Authorization header. | `Authorization is always configured by the service` | Settings → connectors | not asked for; found 2026-11-29 |
| Changed service document | The approved imported document is unreadable or has changed since approval. | `so its operations are refused` | Settings → connectors | not asked for; found 2026-11-29 |
| Undeclared service input | The call names an operation or passes a parameter the approved document does not offer. | `the document declares no operation named`, `takes no parameter` | Settings → connectors | not asked for; found 2026-11-29 |
| Stored credential consent | Ask before use is on and a model tool would acquire or reuse a stored key, signed-in account or login without a current approval. No answer or No reads no secret; unattended jobs use their existing refusal. Chat grants expire after the saved idle hours (0 never), close or restart. Up to 4096 grants per chat are retained; at capacity the error offers Just once and preserves all existing grants. | Use a stored credential?; credential name not approved | Security, Credentials: ask before use / ask again after idle | planner, item 2ye |
| Credential setup | A call needs a key, login or sign-in that cannot be used. You can complete setup in Settings. | Credential needed | Security, Credentials | planner, item 2zh, 2zi |
| Stored SSH password once | The verified SSH child repeats its password prompt after receiving a stored login. | stored login for user@host `was refused` | stored login | planner, item 2yd |
| Only the matching SSH password prompt | A prompt is for another user/host/port, a host key, a key passphrase or anything else. No password is sent; only this call's verified SSH child is ended so Windows SSH cannot send an empty password instead. No command option is refused. | no stored login for user@host for a password mismatch; otherwise the SSH failure | stored login | planner, item 2yd |
| Explicit password login selection | The run selects a stored password for a non-SSH command, supplies no login name, or selects a login unavailable for that system. | Select a saved password login for a direct SSH connection or select an available login. | Stored login | not asked for; found 2026-12-17 |
| Password login approval unavailable | The run selects a stored login with no active credential approval path or no vault. | The credential approval path is unavailable. | Stored login | not asked for; found 2026-12-17 |
| SSH password options conflict | A selected stored password cannot be used with the command's authentication options. | SSH options disable password login. Allow password authentication or use an authorized key. | Stored login | not asked for; found 2026-12-17 |
| Credential lookup scope | Lookup must be its own call for one system named in the current desktop request. A delegated or restricted read run cannot enumerate the vault. | Credential lookup requires a system named in the current desktop request. | Tool credential lookup | not asked for; found 2026-12-17 |
| **The model's context** |  |  |  |  |
| Busy model server | Another chat's run holds the same model server and the server refuses this chat's request as busy (503 naming a slot or busy, or 529). The turn waits until that run ends, up to 10 minutes, at most 3 times in one call, and is sent again; Stop ends the wait. A refusal it cannot wait out ends the run with the sentence. | `The model server refused the request because it was busy.` | the connection's runs at once | planner, item 345 |
| Quota or rate limit | The model provider refuses with 429 or 402, or names a quota or rate limit. The run ends with the sentence ahead of the provider's own words. | `The model provider refused the request: quota or rate limit.` | the provider's account | planner, item 345 |
| Call error | A tool returns an error to the model. | `error: ` | always | not asked for; found 2026-12-17 |
| **Memory and skills** |  |  |  |  |
| Scope invalid | A saved note names a scope outside the offered choices. | `error: scope %q is not one of user, repository or environment` | always | not asked for; found 2026-12-17 |
| Scope required | A saved note omits its scope. | `error: scope is required: user, repository, or environment` | always | not asked for; found 2026-12-17 |
| Memory line | Save a standing rule as one sentence of at most 200 characters. A longer note goes whole into a named record. | `too long for memory` | 200 characters | planner, item 365 |
| Memory budget | Above 4,000 tokens by default, move the longest lines whole to records until memory fits and report their names. | `Moved to records` | memory → max tokens | planner, item 365 |
| Memory upgrade | Once per profile move active notes over 200 characters to records and report counts moved and kept. | `Memory upgrade moved` | one-time migration | planner, item 365 |
| Memory read-only | The command-line `agentb` runs without `--memory`. | `error: memory is read-only in this run` | `--memory` | not asked for; found 2026-11-29 |
| Built-in skill replacement | A replace or a skill proposal names an included skill. | `cannot be replaced` | always | planner, item 30s |
| Skill proposal | A proposed skill folder has no valid SKILL.md or cannot be read. | `skill proposal refused` | always | not asked for; found 2026-12-17 |
| Delegate helper | The writing helper cannot start. | `writing helper refused` | always | not asked for; found 2026-11-29 |
| Helper tools | A helper is asked to have a tool it would not get: one that is off for the agent, a writing tool without write, or call_service on its own. Named with its reason before the helper starts. | `the helper cannot have` | the agent's tools; delegate tools | planner, item 2rt |
| Helper read service | read_service names an MCP service, a service without GET or HEAD, something that is not an https origin, or call_service is off. Refused before the helper starts. | `read_service` | delegate read_service | planner, item 347 |
| Helper read grant | A helper with a read-only service calls anything but GET or HEAD on that one service, or another destination. Checked before any key or network use; a redirect to another origin is not followed. | `this helper may only read` | delegate read_service | planner, item 347 |
| Helper connector change | A helper with a read-only service proposes a connector change. | `a read-only helper cannot` | delegate read_service | planner, item 347 |
| Helper check-in | After 25 tool calls or 10 minutes since starting or since the last check-in, whichever comes first, a running helper reports its findings, current work and counts to the parent and continues. The parent can cancel or instruct one running helper by its reference. | `check-in` | delegate | planner, item 360 |
| **App requests** |  |  |  |  |
| Browser request authorization | A protected browser read or a write lacks the active browser session. A mutation or session bootstrap also requires the local token and, when an Origin is supplied, the matching origin. | 401 | Native application page | not asked for; found 2026-12-17 |
| Replay is read only | A write reaches a read-only replay endpoint. | 409 replay mode | Replay window | not asked for; found 2026-12-17 |
| Service identity selected endpoint | Host protections require a model endpoint reachable by the local service identity under its outbound network policy. | The selected connection is outside the service identity's permitted network range. | About → Experimental → Set up service identity | not asked for; found 2026-12-17 |
| Approval interrupted | The approval wait ends before a choice can be applied. | Call canceled. | Pending approval card | not asked for; found 2026-12-17 |
| **Paired chat requests** |  |  |  |  |
| PC removal | Uninstall gives the installed client a short window to retire its broker identity before cleanup. Devices settings removes the selected pairing. A broker tombstone for a saved pairing clears its local copy and ends the link. | `PC removal:` | Uninstall and Devices | planner, item 3a5 |
| Archive external chats | Archiving a chat that works in an external folder stores the archive state in the app's chat directory. The external folder and its files stay in place. | `archive` | Chats | planner, item 3ab |
| Chat action fields | A paired chat action contains an unexpected field, a path, invalid encoding or lacks its required confirmation or identifiers. | 400 | app-message v1 | not asked for; found 2026-12-17 |
| Delivered item unavailable | The item lacks a matching PC-origin delivery record or the exchange copy is missing or changed. | 404 | app-message v1 | not asked for; found 2026-12-17 |
| Capture ID reused for different bytes | A paired upload repeats a capture ID with different contents. | 409 capture id already holds different content | always | planner, item 354 |
| One run per capture and flow | A paired upload repeats the same capture and selected PC flow. | The first job's status is returned. | always | planner, item 35o |
| Capture flow folder watch | A settled file in an enabled flow's watched folder matches the flow's kinds and the watch is active. | A capture job opens a chat, asks for approval under the user's approval mode, and files the original in `done` or `failed`. | Agents → Skills & Tools and the approval setting | planner, item 395 |
| Phone photo request | The agent calls `ask_photo`. The linked phone can send a photo, say it is queued, or decline. Stop or two minutes without an answer ends the wait. | No phone linked. / Photo is on its way. / Photo declined. / No photo answer arrived. | the agent's configured toolset | planner, item 35p |
| Phone transfer size | A phone declares an upload above 500 MB or requests a delivered file above 500 MB. | 413 file_too_large | phone transfer | not asked for; found 2026-12-17 |
| Paired file size | An inline download exceeds 4 MiB or an inline upload exceeds the lower of 4 MiB and the desktop attachment limit. | 413 | attachment settings and broker framing | not asked for; found 2026-12-17 |

## 3 A RESULT IS CHANGED

| Rule | When | You see | Set where | Asked by |
| --- | --- | --- | --- | --- |
| Git sign-in unavailable | Git in the shell has no usable sign-in and reports that terminal prompting is disabled. Git and its credential manager run noninteractively; existing sign-ins are still usable. | git needs a sign-in on this computer: sign in once from your own terminal | always, shell child environment | planner, item 2yp |
| **The model's context** |  |  |  |  |
| Whole tool reference on first use | `call_service` is offered short (`visualization` was too, until item 38k made its whole form short). The first call of it in a chat — drawn, answered or refused — and the first after a compaction removed it, gets the tool's whole reference after its result. Every argument in the reference is accepted from the first call. | `The whole reference for` the tool, after the call's result | always | planner, item 36s |
| Result saved and cut | A tool result exceeds the remaining model context. The chat verifies the saved bytes and offers the first unseen byte as a cursor. | `[tool result cut: %d of %d bytes returned; limit %d tokens; full output saved; use read_file path=%s offset=%d]` | connection context | planner, item 33v |
| Result save failed | A tool result exceeds the remaining model context and saving its full text fails. | `[tool result cut: %d bytes; saving the full output failed: %v]` | connection context | not asked for; found 2026-12-17 |
| Retained result expired or full | The saved result is missing, expired or invalid, or a new spill would exceed the applicable byte or file quota. | Saved tool result unavailable, or the quota reason in the cut notice. | Settings → Storage → Retained results | planner, item 33w |
| Server size refusal | The server refuses a request for its byte size, message count or context window. The run ends without changing limits, compacting or retrying for that refusal. | The server's own sentence, verbatim, followed by the estimated prompt size and requested reply size. | connection context | planner, item 2ys, 2zx |
| Results pruned at the line | At the compaction line, older tool results are at least half of the changeable context. Outside the kept newest work (a quarter of the room), results are removed in order — repeats of a later call and reads since rewritten or read whole, then command output, fetched pages, other reads oldest first, the task's own files last — until the context is at 60% of the line and more than half of it is gone; each becomes one line naming what it was. If the order can free less than a tenth of the room, or cannot reach that target, the summary runs. | `[%s result removed at compaction, %d tokens; recall reads it]`, `[%s %s removed at compaction, %d tokens; recall reads it]`, `no read left of:` | connection context | planner, item 36m |
| Compaction when a run ends | A run ends as done and the chat's context is past the model's "Compact when a run ends, from" line (65% of the usable context unless set; blank is off; never above "Compact at"). The chat compacts then, by the same rule as at the line, before the next message is taken. A stopped, failed or waiting run does not. | `run_end` (the chat row reads "run ended past the run-end line") | Settings → Models → server card → model → Compact when a run ends, from | you 2026-12-09 “can we time it to aim for when a turn ends”, item 36n |
| Older results on restore | A retained result predates the latest user message anchored by a run. The restored context holds a stub while the journal retains the original. | `[elided: %s %s, %d tokens]` | retained-chat restore | not asked for; found 2026-11-29 |
| Answer cut off | Output that reached its limit or ceiling is kept and marked. When thinking consumes the full output limit before an answer, the stop detail names that limit. | `[truncated]` | connection context | not asked for; found 2026-11-29 |
| Chat authorship | Recall names the author of each message. Internal notes stay separate from your words and the agent’s replies. Recovery refers to message IDs without repeating your words. A partial read alone does not keep an old task open. | Recall author | always | you 2026-12-15 “agent b put a harness note in a chat, thought it was from me and answered it”, item 38s |
| **Tool output** |  |  |  |  |
| Cursor-paged reads | A page with no records repeats the cursor just used. The read ends as partial. | `empty page repeated its cursor` | service batch reads | planner, item 36w |
| Command output | Capture reaches 1 MiB, or output exceeds the configured head and tail line allowance. | `output bytes omitted at the 1 MiB capture bound`, `lines omitted` | shell → output line limits; fixed capture bound | not asked for; found 2026-11-29 |
| Listing and search output | A directory listing, glob, grep or symbol list exceeds its entry allowance. | `more entries]`, `[truncated: %d of %d paths shown]`, `matches shown]` | the respective tool’s limits | not asked for; found 2026-11-29 |
| Edit diagnostic | An edit diagnostic is longer than 2,048 characters. | `[… cut …]` | edit_file | not asked for; found 2026-11-29 |
| Hook output | An after_tool hook returns more than 2,000 characters. | `[hook output; cut to 2,000 characters]` | hooks | not asked for; found 2026-11-29 |
| Credential lookup metadata bound | A credential lookup cannot fit another metadata entry or SSH host alias within its bounds. Only metadata is returned. The limit is 4,096 bytes and up to eight aliases. | The response sets more when further entries exist. | Stored credential lookup | not asked for; found 2026-12-17 |
| **The web** |  |  |  |  |
| Search engine benched | A search engine is temporarily skipped after its recorded failures or rate limit. | `engines_benched: %s` | Settings → tools → web search | not asked for; found 2026-12-17 |
| Fetch byte limit | The response body exceeds the configured byte limit. | `source_truncated: ` is true | tools → fetch → max_bytes | not asked for; found 2026-11-29 |
| Fetch paywall or 403 | A non-success response looks like a paywall, or returns 403. | `paywall: `, `HTTP status 403; retry with via: browser` | fetch_url | not asked for; found 2026-11-29 |
| Cursor-paged reads | A page with no records repeats the cursor just used. The read ends as partial. | `empty page repeated its cursor` | service batch reads | planner, item 36w |
| Command output | A script or command exits while a background process holds its output open. The call returns with the captured output. | `A background process kept the output pipe open.` | shell, run_script, process | planner, item 36z |
| **Evaluate** |  |  |  |  |
| Evaluate's requests | Pressing Eval runs capability checks, ten one-call briefs with reasoning off, then short requests sent one, two, four and eight at once. The measurement stops at the first refused or dropped request or when total tokens per second rises by at most a tenth. The evaluation log keeps the details. | `runs at once: measured` | Models → model → Eval | planner, item 356 |
| Values Evaluate sets | When Eval ends it shows one grade: A, all ten briefs answered with a well-formed call; B, eight or nine; C, five to seven; F, fewer, or the test could not run. Runs at once you have not typed uses the measured number; a number you typed is kept and the measured one is shown beside it as recommended, which Recommended applies. The context window the server reports is recommended beside the context size; when it reports none, none is recommended. | `grade ` | Models → model → Eval, Recommended | planner, item 356 |
| Initial server capacity | After a new server's first completed chat answer, short background requests measure one through eight at once, up to a twelve-second deadline. A typed value or manual evaluation takes precedence. If the baseline fails, the server keeps its prior capacity behavior. | `automatic model capacity:` | Models → server → Runs at once | planner, item 3aa |
| **Schedules** |  |  |  |  |
| Later try when the model never answered | A scheduled run ends before any model answer because its model server refused or dropped the connection on each of the run's own tries. It is not the job's run for its period: the job is tried again 5, 15 and 30 minutes later while the period lasts, and only the last failure is counted and notified, once. A run you stop, or one that reached the model, is counted as before. | `The model server did not answer` | always | planner, item 355 |

## RELEASE SIGNING

Read-aloud uses a local Windows voice by default. You can download and select Kokoro in Settings → Look & voice. Its files must match their pinned size and hash before use. Selecting Kokoro starts the local engine in advance without reading any text. Removing the pack returns read-aloud to the Windows default. You requested this on 2026-12-16 (39a); see item 39l for the speech flow.

The project owner authorized Artifact Signing on 2026-12-15 (38z). Deployment requires the pinned Azure sign-in, the release profile and a valid timestamp for every shipped executable and script, including catalog coverage for the batch launcher. A missing signature or timestamp refuses deployment and identifies the file. The installer verifies the embedded CLI by durable profile EKU. Expired subscriptions prevent new signing. Previously timestamped releases remain valid unless revoked.

You requested a dedicated Azure CLI login for release signing on 2026-12-17 (3ad). An absent, expired or mismatched login stops signing and prints one command to sign in through the browser with the pinned tenant and subscription.

## WHAT IS NOT A RULE

The per-result window pointer tells the model where the saved remainder is; it adds no stop or refusal.
The engine-benched header reports the dated engine state; it adds no restriction beyond the row above.

Existing program outcomes have a structural inventory. A new deliberate refusal or result change can use a `// rules: Row name` annotation at the statement that owns it. The test checks that the row exists. A change to inventoried Go outcomes requires reviewing what the changed path does, whether it is a rule, and its row before refreshing the relevant package entry. Existing stop reason identifiers are checked directly. Normal propagation of a filesystem, operating system or upstream failure does not create a new rule.

<!-- inventory
cmd/agentb 67 4b360826d3da59e185bfe1fad26afb2612e839aaf863c0a00b4e5aa7a2fc04c4
cmd/harness 1626 75bfe149613c67df6477e596c763b1cefadcdce9884d96846959c3b568711288
cmd/projector-pins-import 3 6742d2d739d1442a3e8c566daa92a99a5b2ad176cb1dbd3f20355a4286709ca7
cmd/projector-pins-update 3 040267ee0093689aa371a2e2bd3579e1c46bd0a0feb9a27be882fe31f485c980
cmd/projector-sweep 3 9a07fd56cc8704cf97e4aa8818d1443e785ad2479acc55ef7a947555cc320d85
internal/agent 1812 e278f2b7dd5b2a21b99e672286f92a1b2a201ba9354177254e937efa8794dbe8
internal/attachment 184 d98039e561193ec162c3bf0010ace4d18a146a3f2956aad7c91d7232e795b652
internal/broker 1115 9bdc3be27749d2511bb4848162be6a053d40016f14efe69fda0707bad840c1f8
internal/buildinfo 13 967bbbf270d65bdcce19c36b2528416dea13811e435e748a71125e2c5925e866
internal/capture 116 496fc8412c4ff605ef42970f33d3e76a635cf12f2883fbd87938ab672fd14a58
internal/chatstore 332 dc240d06e81447724e098d9b0bcd916dd609be185142eebcc1b7d0c9ccd57c32
internal/cli 55 41dbafd17fc855a4360de0064a851db9eb92e96e64ba3b11a41010fccd7fc860
internal/config 519 b92f67890e93236ae31f8078aa88da84bbd315f647870f65c99df834650687ee
internal/context 102 c93f8a8e5d88a0d7373100ecb701fa9e77b8e8ef81f25d60bbd890a290f96c9b
internal/credential 457 000e0c096159a61715858048015119a04332b99f7420d727016e13366c6ba2a5
internal/cron 304 216f34b96ca0c75161f10d879819aa9736947bb2cc48ea395e67ac4f0bcf2367
internal/delivery 55 f89a66b1c416b3db429b988e238201c481183d637ddf5dd27b988035f7c236a5
internal/detection 6 c2a82ae799fa47be818bed546f9e963f3fc79ee9e39d592406f5fc25e66d3a12
internal/direct 217 f5ef21626109ab2a83fae0d4732550c03c03d15c0ce3c9920d4cc4c8b9c20939
internal/entra 65 ec300f9b1e4bb7b90135ed56fb13a3d789b3c5aac41245d6dc1fee3cfca1eb59
internal/events 463 c7dad869469cd61875c65a23a44d6d4c99faff9505824a7cd6f57ef6647d6988
internal/frame 217 d949b801b8069467f0e1008bcbec812ed529b36f59ee90bba3ed21d0bb3876a0
internal/google 74 9d834dac894db78e50af72bdf42966540ea184c7adc4d3b8ca55391b8b3b9a55
internal/hardening 43 2ab07c4507984bfe2d3723c53bae0a3522ac7c3d9437253f130d14f9467599c6
internal/llm 348 42e2326f2d94f4c15b7e4f2ca66bf03988617db048744d9e719c36da8135333f
internal/mcp 54 a522edeaf928e9f40a849c2e46f7cbb1f4121604ab42ab97523ace42bd3a1e00
internal/memory 576 26be272d71be2d026778f47359692687569499ab0878e15551ad2f7574d63c0a
internal/modelinstall 511 623a89077992bba2da9651fcf20038b6ececb0d69b393bffce38f429ed563216
internal/nativepolicy 282 9d7197f6eadc466e943660ea8748faec3f9d58c95f14d2dbd077adb51fb65fd8
internal/notifications 82 f1f30bf5ca259737a2e96c95890f9b05cc1289b15805d7110625e92666cc9386
internal/ocr 101 99fe6e125fc5bd866ddd80611514fdffe579246f67f6ba302aef6bae4870b7de
internal/operatorfiles 89 7abfd7dbe07ef102ace2268c8e444941ebe16418181543df72a84e1e80dfadcd
internal/probe 167 d975cea86555908220cceef0a37611658ec0395011ee5a0fdedbe54d0932a105
internal/profiles 140 e1fcd9138f8d87a85917ee2a855e742502d46c9940cbe2c822ba744c8874226e
internal/projection 565 2d03ae0b44e741b81d6a78150b0d3cb60c89cb239187339388ef857f1f12968d
internal/projectorpins 147 2bcb3de2c55df558ec4c2fb752681b66f96f269db19d0c01d00effb3e02ac822
internal/quietproc 11 c2346112392b5bec3dcaec831af3b8a2d19ceb3a41b3760dbbbedb6a7483de6f
internal/recorder 111 5e7502633399f3ab70bd48786b51bfe6e60e2c38a766e37a04ca9e3dbfea6e3e
internal/serviceaccount 24 729b54ebfd96a519d195397cbc8be0ba9f1e82ea666b02d271d4c31e67e90701
internal/session 715 5b64c8872805cb2db0ded71010776bc7982d5d6a8ab96ae6790c5ed089219e83
internal/signing 36 7fa2c46c790ae7c3a1503f57f19595ae386dd078b6ad9cba66eb25c59c1764f7
internal/skills 158 f5210c067c4be8ab4c43c4c1ef321ce5b9a0ffc49d26e0b0da5e0643284c93fc
internal/stats 93 0a8bc5a89d9850c7db69c150fe864abcacd9b7cf6da0d0e0ec8be22f4a5478ca
internal/telemetry 86 c210384013d51ceb8b6f8663e5070108f27c20023c125c590845aaab7e5a7953
internal/testdrive 9 e0121e47cb48818d8c82761a4fdc79086eafd0e53fae900e2f88a4a1b64ead2e
internal/tools 4449 33346babb3d5d74383e912a0dd03f29adb8573a3206819d98945ec6d238a69c5
internal/updater 275 e80a09873667eddfe1039029817acce66b96f67eaa7b9c5bbeb845cced214452
internal/web 4703 264ea3ca922cd39196eeebc4e7cf2a57e463d3350c0f34c4e75ca2019f6c6cff
internal/workspace 56 564d40153637633aa98e6d70068254d797cf4a8bdb586176e249cb1cf94c684b
-->
