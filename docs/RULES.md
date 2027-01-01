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
| App closed | On Windows, closing the window hides it while the tray icon is available. Tray Exit, a close when the tray is unavailable, and Update ask in the page if a run is working, waiting or compacting. Keep working (the default, and Escape) leaves it running. Close and end the run ends it. With no run, the app exits without asking. | `app_closed` | always | you 2026-12-31 “right click close the sys tray icon to actually exit”, item 36r |
| App ended | The app ended without closing: Windows shut down or signed out, or the process was ended or crashed. The next start records the run with the time of its last record. | `app_ended` | always | planner, item 36r |
| **Your folders and files** |  |  |  |  |
| Folder unavailable | The run ends before its first turn because the chat's folder is missing, is not a folder, or, for a scratch chat, cannot be created. | `workspace_not_runnable` | the chat's folder | not asked for; found 2026-12-17 |
| Skills off | A scheduled job's settings require a skill and the selected agent has Skills switched off when the run starts. The message directs you to turn on Skills in Agents → Skills & Tools and try again. | `skills_disabled` | Agents → Skills & Tools | planner, item 37f |
| **The model's context** |  |  |  |  |
| Context exhausted | The next request cannot fit the model window, even after compaction, or the server reports that its context is exhausted. The fixed prompt (system, skills, memory and tools) must fit under the ceiling — the window less the output reserve, one eighth of the window up to 32,768 — or the run stops before any request with "fixed prompt is N tokens and does not fit the M-token window" (item 36s). | `context_exhausted` | connection context | not asked for; found 2026-12-17 |
| Cycle detected | One tool's loop key gives the same result again: three times tells the model once; six ends the run as `cycle` when Ask about is Outside the chat's folder, or asks you otherwise. An installation that had the retired choice Off is asked too. A different key starts a new streak. A compaction drops removed tool results from the streak and the repeat window. Command failure evidence survives. The same call with identical arguments and result for the whole repeat window also ends it. | `cycle` | always; repeat window: cycle_window | not asked for; found 2026-12-17 |
| Finished normally | The model completes the task. | `done` | always | not asked for; found 2026-12-17 |
| Length reached | The model response reaches its output length, or one answer passes its answer ceiling. If the limit cuts a tool call off, the run ends at that reply. | `length` · The model's tool call was cut off | connection context | not asked for; found 2026-12-17 |
| Work until done | Open tasks made or changed in the run get a reminder when their list differs from the last reminder. A final answer with the same open list ends as finished and keeps the answer and task list. A list that cannot be read is treated as unchanged. Empty replies with open tasks keep the existing limit of two consecutive reminders with the same list or three reminders without a tool call. | `done` · `tasks_stuck` for the empty-reply limit | always | you 2026-12-17 “of course i want him to work until done”, items 3af and 3an; you 2026-12-21 “oh wow yes .. thats a problem”, item 3c9; you 2026-12-28 “oh man that sounds like a harness defect”, block 748 |
| Malformed turn | The model declares a tool call but sends none, or returns calls with no offered name. The unchanged request retries within the existing stream deadline, up to three attempts. | `malformed_turn` · model, attempts and fault | always | planner, item 767 |
| Model error | The model server returns an ordinary model error, or a tool call still lacks an ID, name or valid argument object after stream recovery. Empty arguments mean {}. | `model_error` | connection | not asked for; found 2026-12-17 |
| Stream recovery exhausted | The model stream is empty or interrupted and the inference reaches its attempt or time limit. Continue uses the retained chat and completed tool results. | `model_stream_exhausted` | connection timeout | planner, item 37q |
| Model unreachable | The configured model server cannot be reached. Messages waiting on that connection resume when its probe succeeds or the chat switches to another connection. | `model_unreachable` | connection | you 2026-12-27 “im just trying to swithc to a working model and the harness wont le tme”, item 3dk |
| Reasoning-only reply | The model returns reasoning but no final reply. | `reply_empty_reasoning_shown` | always | not asked for; found 2026-12-17 |
| Reply empty | The model returns no usable reply. | `reply_empty` | always | not asked for; found 2026-12-17 |
| **Scheduling** |  |  |  |  |
| Connection unavailable | A scheduled or queued run has no runnable connection. | `connection_not_runnable` | connection | not asked for; found 2026-12-17 |
| Schedule timeout | A scheduled run reaches its configured duration. | `cron_timeout` | Settings → schedules → run time | not asked for; found 2026-12-17 |
| Application closed | The application closes during a scheduled run. | `cron_shutdown` | Application shutdown | planner, item 2za |

An update never restarts the app under a run: while one is in session the update row says it waits for the run to end, and Update asks as closing does. You, 2026-12-09, item 36r.

A run waits for a model slot when its connection reaches the Runs at once setting, the server's reported slot count, or one by default. The harness reads the server's metadata for that count. You, 2026-12-01, item 32t.

## 2 A CALL IS REFUSED

| Rule | When | You see | Set where | Asked by |
| --- | --- | --- | --- | --- |
| Local server ownership | Stop targets a server the app did not launch and no stop command is saved. | Save a stop command for a server started outside this app | Settings → Models → server card → Stop command | planner, item 2yb |
| Pairings paused | This PC's or phone's plan token from the server has expired: it was offline longer than the token lasts. Every pairing on that device pauses, on every plan, until it is online once. | Offline too long — connect once to refresh | renewed daily while online | you 2026-12-22 “even a direct LAN pairing should still require an active token, even as a no account user”; item 3ct |
| Pairing not approved | A new pairing has no signed ticket from the server for this PC and this phone. A phone checks its own before it confirms and waits at most ten minutes for the PC to ask. | The pairing was not approved by the server; try again / Free holds one phone | always | you 2026-12-22 “we already established the token system”; item 3ct |
| Relay needs Pro | A phone on a Free plan finds the PC neither on the local network nor by a direct route, both attempts have ended, and the server, asked again, still says Free. | The PC can't be reached from this network, and the relay needs Pro | your plan | you 2026-12-22 “RELAY is only for pro”; item 3ct |
| Skills off | A run requests an installed skill definition with Skills switched off for this agent. | Turn on Skills in Agents → Skills & Tools and try again. | Agents → Skills & Tools | planner, item 37f |
| **Your approval** |  |  |  |  |
| Elevated application start | agent_b starts with an elevated Administrator token. | SECURITY: agent_b refuses to run with an elevated Administrator token; local administrators can launch it normally by double-clicking start-Agent_b.cmd in File Explorer (do not use Run as administrator) | always | not asked for; found 2026-12-17 |
| User override unavailable | A tool has no implementation for running as the signed-in user. | `error: tool %s has no user-identity override` | always | not asked for; found 2026-12-17 |
| You decline | You answer No on a call approval card. No is never remembered: the next call asks again. | `error: call denied by user` | each card | not asked for; found 2026-11-29 |
| Agent job declined | You answer Deny on a job another agent on this PC sent. The run ends before its first model call and the sender's chat gets one line. | `job from X not allowed` | each card | planner, item 3cj |
| Agent message hop limit | With Agent network on, a message between agents, replies included, has been passed on more times than the limit (4 by default). It is not sent. | `Message from X not sent: it was passed on more than N times, the hop limit in Settings.` in both chats | Settings → About → Agent network → Hop limit | you 2026-12-22 “yes limit”, item 3cj |
| Incoming agent jobs off | An agent sends a job to an agent whose incoming jobs are Off. | the sender's tool call says so | Settings → About → Agent network | planner, item 3cj |
| Agent job from outside content | A job came from a chat that read a web page, a file, an email or a service reply. It never runs on the 5-minute timer or by Always allow; it waits for your answer. | the card, with no countdown | always while Agent network is on | planner, item 3cj |
| Agent instructions proposal | An agent proposes new instructions for itself. The card shows the old and proposed text. Apply saves that agent's instructions. Dismiss leaves them as they were. A proposal expires if the original instructions change before it is applied. | Apply · Dismiss | each instruction proposal, including in boundary-only mode | planner, item 3aj |
| Choice the card does not offer | An answer names a choice the card does not show; it is refused and the card stays open. What each choice grants: Allow once — this one call. For this chat — on a tool's card, later calls of that tool in this chat; on a service call, that service and method (or operation, or connector tool) only; on a folder access card, later outside-folder calls in this chat; on a credential, that credential. Always — that exact command invocation, credential revision at its destination, or tool on that path, host, repository or connector, in every chat, for that kind of card only (a tool's card or a folder access card), until you revoke it in Permissions → Always allowed; one saved before 2026-12-06 keeps covering every tool on its target. Always (outside the folder) — that folder and everything under it until you remove it. Chat answers end when the chat closes, when you press Revoke, or at restart. | `this card does not offer` | each card; Permissions → Always allowed | planner, item 34w |
| Helper connection declined | A helper would use another connection and you answer No. Only Yes, for this chat is remembered, until the chat closes, you press Revoke, or restart; Just once covers one helper and No is not remembered. | `was not approved` | the card, per chat | planner, item 34w |
| Confirm running as you after untrusted content | Shell or script execution would run as you after the chat received untrusted content. The one-time review is on by default in Permissions. The card offers Run once, Don't ask again in this chat, or No; Don't ask again in this chat ends this review for that chat and its helpers and for no other chat, until you press Revoke on the chat or reset it. A reply from a service saved in your Settings is yours and does not count as untrusted content; web pages, search results, fetched addresses, files of unknown origin and other saved tool results still do. Files you attach here from this PC or a paired phone, their extracted text and OCR, and recall of just those and your messages do not count, including for helpers. | `your confirmation is required to run this after reading untrusted content` | Permissions; the card, per chat | planner, item 340, 359 and your instruction of 2026-12-31 “i attached it myself so ofc i authorize” |
| Contained runner unavailable | A Contained chat needs its Windows service and an authenticated, matching protocol. If it cannot connect or grant the folder, the call returns the runner error. | `Contained unavailable` | Settings → Permissions | you 2026-12-19 “the safest of the 3 methods”, item 3bn |
| Run as you in Contained | A tool may explicitly request the current user identity. The user must approve once or for the chat; the organisation can disable this action or lock the mode. No identity retry is offered after a runner denial. | `Run as you was denied` | Contained | you 2026-12-19 “pass the identity through with a prompt safeguarding it”, item 3bn |
| Chat permission mode | From the chat bar choose Permissions · Ask (default) or Skip. Skip answers permission cards For this chat (Just once if the card offers no chat scope), never Always; a pending permission is answered at once. A question, photo, cycle decision and unattended scheduled boundary keep their existing handling. The transcript records each auto-answer. | ⚡ allowed for this chat | chat bottom bar → Permissions | you 2026-12-19 “lets make a chat able to go in its own yolo or dangerously skip permissions mode”, item 3bm |
| Permissions changed by the agent | A tool call, a command the agent ran or a page the agent opened cannot switch its own chat to Skip or Contained: a request from agent_b's own processes, other than its window, changes no chat's permissions. A phone changes Ask and Skip through its own route. | `The agent cannot change its own chat's permissions` | chat bottom bar → Permissions | you 2026-12-20 “it should always be clickable easy control”, item 3c1 |
| Quick check before that confirmation (experimental) | Only when the Experimental quick check is on in About → Experimental: before that card, one separate model call sees only your own messages, the tool, the command and the folder, and answers matches, does not match or unsure. Only a clean match runs the command without the card; anything else, a timeout or an unreadable answer shows the card with "An independent check could not tie this command to your request." Each check leaves a quiet line in the turn. Off by default; "Don't ask again in this chat" silences both. | `could not tie this command` | About → Experimental → quick check | planner, item 34g |
| Delegate changes declined | You decline the writing helper’s changes. | `helper changes were not applied` | delegate approval card | not asked for; found 2026-11-29 |
| Unattended boundary | A scheduled or unattended run reaches a call that would ask you; it is denied without asking. | `[!] boundary: ` | always | not asked for; found 2026-11-29 |
| Hook refuses | A `before_tool` hook exits 2; the call does not run. | `error: hook refused ` | hooks | not asked for; found 2026-11-29 |
| **Your folders and files** |  |  |  |  |
| PC-approved phone scope | A paired device requests a setting or folder beyond its current PC grant. | `phone_access_required` · Grant the specific read or write in local Account & devices settings. | Settings → Account & devices → Phone access | planner, item 36b |
| Phone grant expired | A scoped request or continuation arrives after its local grant expires. | `phone_scope_expired` · Renew access on the PC. | Settings → Account & devices → Phone access | planner, item 36b |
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
| Interpreter | An interpreter that is missing or a Store stub is not started. | `is not installed on this host, or is not on PATH`, `a Microsoft Store alias stub cannot be used` | Permissions | not asked for; found 2026-11-29 |
| Command limits | A command passes its time limit; a fifth process starts in one chat. | `timed out after %ds; partial output:`, `at most 4 processes may run in one chat` | Settings → Permissions → Command time limit (2 minutes by default), Longest a command may ask for (20 minutes by default) | planner, item 33e |
| **The web** |  |  |  |  |
| Unsupported content | `fetch_url` gets content that is neither text, HTML, JSON, XML nor PDF. | `binary or unsupported content type refused` | always | planner, item 30s |
| TLS pin mismatch | `fetch_url` reaches a host whose certificate matches none it presented earlier in this process. | `pin verification failed for` | always, until agent_b restarts | planner, item 30s |
| Application listener | A fetch or service call targets the app’s own listener. | `refused the agent_b listener` | the app listener | not asked for; found 2026-11-29 |
| URL user information | A fetch URL includes user information. | `URL user information is not allowed` | fetch_url | not asked for; found 2026-11-29 |
| Fetch domains | A fetch target is outside the configured allow list or on the deny list. | `is not in tools.fetch.allow_domains`, `is in tools.fetch.deny_domains` | tools → fetch | not asked for; found 2026-11-29 |
| Fetch redirects | A redirect exceeds the configured maximum or its new URL fails the fetch checks. | `redirect limit exceeded` or the same target refusal | tools → fetch → max_redirects | not asked for; found 2026-11-29 |
| **Services and credentials** |  |  |  |  |
| Credential over plain HTTP | A stored credential's address, or a service holding one, is not https. | `a credential goes only to https` | Settings › Keys and sign-ins | planner, item 30s |
| Credential origin | A request or redirect goes to another origin than the credential's. | `so it was not attached`, `the redirect was not followed` | Settings › Keys and sign-ins | not asked for; found 2026-11-29 |
| Service methods | A request names a method the connector does not allow. | `refused by the allowed methods rule` | Settings → connectors | not asked for; found 2026-11-29 |
| Service path | The request path would escape the connector’s base URL. | `path escape outside configured base_url refused` | Settings → connectors | not asked for; found 2026-11-29 |
| Service Authorization | A tool call tries to provide its own Authorization header. | `Authorization is always configured by the service` | Settings → connectors | not asked for; found 2026-11-29 |
| Changed service document | The approved imported document is unreadable or has changed since approval. | `so its operations are refused` | Settings → connectors | not asked for; found 2026-11-29 |
| Undeclared service input | The call names an operation or passes a parameter the approved document does not offer. | `the document declares no operation named`, `takes no parameter` | Settings → connectors | not asked for; found 2026-11-29 |
| Stored credential consent | Ask before use is on and a model tool would acquire or reuse a stored key, signed-in account or login without a current approval. No answer or No reads no secret; unattended jobs use their existing refusal. An explicit Always keeps the credential revision at the exact destination until revoked, except when outside content has been read. Chat grants expire after the saved idle hours (0 never), close or restart. Up to 4096 grants per chat are retained; at capacity the error offers Just once and preserves all existing grants. | Use a stored credential?; credential name not approved | Settings › Keys and sign-ins: ask before use / ask again after idle | planner, item 2ye |
| Credential setup | A call needs a key, login or sign-in that cannot be used. You can complete setup in Settings. | Credential needed | Settings › Keys and sign-ins | planner, item 2zh, 2zi |
| Credential lookup scope | Lookup must be its own call in the main desktop chat. Delegated, scheduled, phone and restricted read runs cannot enumerate the vault. | credential lookup is available in the main chat | Tool credential lookup | planner, item 3aq |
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
| Approval interrupted | The approval wait ends before a choice can be applied. | Call canceled. | Pending approval card | not asked for; found 2026-12-17 |
| **Paired chat requests** |  |  |  |  |
| Pairing replaced on Free | THIS RULE REMOVES A PAIRING. The Free plan holds one phone and one PC. A new pairing that a person confirmed and the server signed takes the old one's place as it completes, on whichever end was full; both old devices are told. Pro is not touched, and a run in progress goes on. The account does not link the replaced phone to this PC again by itself. | Free plan: pairing a new phone replaces the paired one / Replaced by a newer pairing | your plan | you 2026-12-22 “how about we just replace it for them and handle that logic ourselves?”; item 3cy |
| PC removal | Uninstall gives the installed client a short window to retire its broker identity before cleanup. Devices settings closes the selected phone's local session and listener and clears the pairing before telling the broker. A pending notification names only the old pairing and resumes after restart. A broker tombstone ends the local link and clears the saved pairing. | The removed phone leaves Devices. A saved pairing that could not be cleared is shown there. | Uninstall and Devices | planner, item 3a5 and block 774 |
| Archive external chats | Archiving a chat that works in an external folder stores the archive state in the app's chat directory. The external folder and its files stay in place. | `archive` | Chats | planner, item 3ab |
| Chat action fields | A paired chat action contains an unexpected field, a path, invalid encoding or lacks its required confirmation or identifiers. | 400 | app-message v1 | not asked for; found 2026-12-17 |
| Delivered item unavailable | The item lacks a matching PC-origin delivery record or the exchange copy is missing or changed. | 404 | app-message v1 | not asked for; found 2026-12-17 |
| Capture ID reused for different bytes | A paired upload repeats a capture ID with different contents. | 409 capture id already holds different content | always | planner, item 354 |
| One run per capture and flow | A paired upload repeats the same capture and selected PC flow. | The first job's status is returned. | always | planner, item 35o |
| Capture flow folder watch | A settled file in an enabled flow's watched folder matches the flow's kinds and the watch is active. | A capture job opens a chat, asks under Permissions → Ask about, and files the original in `done` or `failed`. | Agents → Skills & Tools and Permissions → Ask about | planner, item 395 |
| Capture destination approval | An API destination declares no `take_back`, a destination sets `ask_first: true`, or a configured service requires confirmation. | The checked capture stays in the inbox until Send. | `ask_first: false` overrides the API default. The service's confirmation setting still applies. | you 2026-12-29 “yes” to holding an irreversible delivery; item rel-1.73.31 |
| Phone alert waits | An alert for the paired phone is held until its chat has been out of sight for 5 minutes, on the phone and on this PC. Opening the chat again first, or answering the card, ends it. After agent_b starts, the wait counts from the start. | none; the alert comes later or not at all | always | you 2026-12-22 “make it after chat has been closed for 5 minutes”; item 3cm |
| Phone photo request | The agent calls `ask_photo`. The linked phone can send a photo, say it is queued, or decline. Stop or two minutes without an answer ends the wait. | No phone linked. / Photo is on its way. / Photo declined. / No photo answer arrived. | the agent's configured toolset | planner, item 35p |
| Phone transfer size | A phone declares an upload above 500 MB or requests a delivered file above 500 MB. | 413 file_too_large | phone transfer | not asked for; found 2026-12-17 |
| Pocket clipboard | A paired phone can read or set the clipboard when the local switch for that pairing is on. A private clipboard is not shared. | `clipboard_off`, `clipboard_busy`, `private` | Settings → Account & devices → Clipboard | you 2026-12-23 “i want most of what you say”, item 3d9 |
| Pocket plan | A Free pairing requests a Pocket tool: Capture, Files, Scan, Clipboard, Tasks, Places, Look, Network or the Share-menu target. Ordinary chat and approving by fingerprint remain available. | `needs_pro` | account plan | you 2026-12-23 “anything that is not considered a normal chat function”, item 3d9 |
| Pocket Look | A paired phone can request one current screenshot on a direct route when the local switch for that pairing is on. | `look_off`, `direct_route_required`, `screen_locked`, `no_screen` | Settings → Account & devices → Look | you 2026-12-23 “i want most of what you say”, item 3d9 |
| Phone network reading | The agent asks the paired phone for its network reading. The person chooses Send or Don't send; two minutes ends the request. | The phone network request expired. | the agent's configured toolset | you 2026-12-23 “a network option could pull whatever network info we can glean”, item 3d9 |
| Confirm on phone | A policy approval sent from the paired phone requires its confirmation flag when the local switch is on. Denials stay available. | `confirmation_required` | Settings → Permissions | you 2026-12-23 “i want most of what you say”, item 3d9 |
| Paired file size | An inline download exceeds 4 MiB or an inline upload exceeds the lower of 4 MiB and the desktop attachment limit. | 413 | attachment settings and broker framing | not asked for; found 2026-12-17 |

## 3 A RESULT IS CHANGED

| Rule | When | You see | Set where | Asked by |
| --- | --- | --- | --- | --- |
| Large tool results | After a successful reply, results each over 3% of the window are filed together when they total over 10%. Each saved result becomes a short reference for the model. Disk reads, instructions, pictures, answers, helper reports and user text stay in place. | The row says filed. Open it for the full result. | per chat | you 2026-12-29 “put this in the "file cabinet" and give him reference to where its located after the tool call”, item rel-1.73.28 |
| Git sign-in unavailable | Git in the shell has no usable sign-in and reports that terminal prompting is disabled. Git and its credential manager run noninteractively; existing sign-ins are still usable. | git needs a sign-in on this computer: sign in once from your own terminal | always, shell child environment | planner, item 2yp |
| Desktop web links | The app window requests a new window for an outside HTTP or HTTPS address, including the Releases redirect. The system opens the address locally. The app window refuses non-web schemes in new windows. | The default browser opens. Account keeps its Get the code link if the browser fails to open. | desktop window | you 2026-12-28 “can we have it push to default browser so it uses sesion instead ?”, item rel-1.73.8 |
| Local network after Allow | The phone is already connected when local networking becomes available or the PC's IPv4 addresses change. The PC sends the current addresses in the authenticated session. A Public Windows profile is shown even when the firewall rule exists. | The phone can try LAN the next time it opens. Settings shows “Blocked: this Wi-Fi is set to Public in Windows” when that profile applies. | Account & devices → Local network | you 2026-12-28 “he did that still relay”, item rel-1.73.13 |
| **The model's context** |  |  |  |  |
| Whole tool reference on first use | `call_service` is offered short (`visualization` was too, until item 38k made its whole form short). The first call of it in a chat — drawn, answered or refused — and the first after a compaction removed it, gets the tool's whole reference after its result. Every argument in the reference is accepted from the first call. | `The whole reference for` the tool, after the call's result | always | planner, item 36s |
| Result saved and cut | A tool result exceeds the remaining model context. The chat verifies the saved bytes and offers the first unseen byte as a cursor. | `[tool result cut: %d of %d bytes returned; limit %d tokens; full output saved; use read_file path=%s offset=%d]` | connection context | planner, item 33v |
| Result save failed | A tool result exceeds the remaining model context and saving its full text fails. | `[tool result cut: %d bytes; saving the full output failed: %v]` | connection context | not asked for; found 2026-12-17 |
| Retained result expired or full | The saved result is missing, expired or invalid, or a new spill would exceed the applicable byte or file quota. | Saved tool result unavailable, or the quota reason in the cut notice. | Settings → Storage → Retained results | planner, item 33w |
| Server size refusal | The server refuses a request for its byte size, message count or context window. The run ends without changing limits, compacting or retrying for that refusal. | The server's own sentence, verbatim, followed by the estimated prompt size and requested reply size. | connection context | planner, item 2ys, 2zx |
| Results pruned at the line | At the compaction line, older tool results are at least half of the changeable context. Outside the kept newest work (a quarter of the room), results are removed in order — repeats of a later call and reads since rewritten or read whole, then command output, fetched pages, other reads oldest first, the task's own files last — until the context is at 60% of the line and more than half of it is gone; each becomes one line naming what it was. If the order can free less than a tenth of the room, or cannot reach that target, the summary runs. | `[%s result removed at compaction, %d tokens; recall reads it]`, `[%s %s removed at compaction, %d tokens; recall reads it]` | connection context | planner, item 36m |
| Compaction when a run ends | A run ends as done and the chat's context is past the model's "Compact when a run ends, from" line (65% of the usable context unless set; blank is off; never above "Compact at"). The chat compacts before the next message is taken. After a stopped, failed or app-ended run, the next run checks the same line before sending its first request and starts with a hand-off when it crosses the line. | `run_end` (the chat row reads "run ended past the run-end line") | Settings → Models → server card → model → Compact when a run ends, from | you 2026-12-09 “can we time it to aim for when a turn ends”, item 36n, and 2026-12-27 “our goal is to make this harness work with perpetual chats our compaction shouldnt leave it dirty like that”, item 3dj |
| Files carried through compaction | Compaction refreshes recent workspace files under the chat's read permissions, newest first, using each file's latest read range. These reads share the existing quarter of the changeable window with retained work. Paths with no file contents left are listed up to the remaining allowance. Assistant tool calls count toward context even when their message has no text. | "Restored N files" and "N files no longer read" on the compaction row | connection context | you 2026-12-26 “the lost files are a HUGE deal that should be considered”, item 3dj |
| Summaries merged | Experimental, off by default. Off keeps the latest ten summaries as written. On merges the six oldest at ten carried and keeps the four newer summaries. The merged summary is historical and can use recall. A cut answer gets one retry with twice the room. A failed merge keeps the summaries and the run continues. | "Reviewing this chat's summaries" while it runs. The chat row reports the merge result. | Settings → About → Experimental → Merge old summaries | you 2026-12-20 “take the last 10 summaries, read them all and make it 1 summary, read back in chat to fill gaps as needed. use recall tool”, item 3c0. You 2026-12-31 00:08 “it should be off by default”. |
| Older results on restore | A retained result predates the latest user message anchored by a run. The restored context holds a stub while the journal retains the original. | `[elided: %s %s, %d tokens]` | retained-chat restore | not asked for; found 2026-11-29 |
| Answer cut off | Output that reached its limit or ceiling is kept and marked. When thinking consumes the full output limit before an answer, the stop detail names that limit. | `[truncated]` | connection context | not asked for; found 2026-11-29 |
| Chat authorship | Recall names the author of each message. Internal notes stay separate from your words and the agent’s replies. After a compaction or a restart one sentence names what failed, by message ID, without repeating your words. A partial read alone does not keep an old task open. | Recall author | always | you 2026-12-15 “agent b put a harness note in a chat, thought it was from me and answered it”, item 38s |
| Chat switch notice | A started chat shows one line between messages for the agent and model choices made in that gap. The line compares the route at the preceding message with the current route. Returning to that route removes the line. | `Agent · A → B · Model · X → Y` | chat | you 2026-12-27 “that should be covered in 1 line when switching”, item 3dl |
| New chat folder and model | New chat opens in Default. Each folder row opens a chat in that folder. When the agent's default connection is unavailable, a new chat without an explicit model choice uses the configured connection that last answered successfully. | New chat, folder-row plus, composer folder line | chat list | you 2026-12-27 “i want all folders to be treated equally” and “yes” to the last working model, item 3dm |
| Chat names | A blank or first-message name gets a model name when an ordinary chat receives reply text. A later answered turn can name it if the earlier turn or request failed. A name typed by the user stays pinned. | chat title | chat list | you 2026-12-27 “they are supposed to get named on the second attempt” and “we should be naming the chat after the first turn”, item 3dn |
| **Tool output** |  |  |  |  |
| Cursor-paged reads | A page with no records repeats the cursor just used. The read ends as partial. | `empty page repeated its cursor` | service batch reads | planner, item 36w |
| Command output | Capture reaches 1 MiB, or output exceeds the configured head and tail line allowance. | `output bytes omitted at the 1 MiB capture bound`, `lines omitted` | shell → output line limits; fixed capture bound | not asked for; found 2026-11-29 |
| Listing and search output | A directory listing, glob, grep or symbol list exceeds its entry allowance. | `more entries]`, `[truncated: %d of %d paths shown]`, `matches shown]` | the respective tool’s limits | not asked for; found 2026-11-29 |
| Edit diagnostic | An edit diagnostic is longer than 2,048 characters. | `[… cut …]` | edit_file | not asked for; found 2026-11-29 |
| Hidden service headers | A service call typed a header whose name is a credential's: Authorization, Proxy-Authorization, Cookie, or a name with key, token, secret, password, session or signature in it. The saved call leaves the header out and says so; every other header is kept as typed. A reply hides those values and what a stored credential supplied, and nothing else. | `headers_not_shown` | call_service | planner, item 3dc |
| Hook output | An after_tool hook returns more than 2,000 characters. | `[hook output; cut to 2,000 characters]` | hooks | not asked for; found 2026-11-29 |
| Credential lookup metadata bound | A credential lookup cannot fit another metadata entry within its bounds. Only metadata is returned. The limit is 4,096 bytes. | The response sets more when further entries exist. | Stored credential lookup | not asked for; found 2026-12-17 |
| **The web** |  |  |  |  |
| Search engine benched | A search engine is temporarily skipped after its recorded failures or rate limit. | `engines_benched: %s` | Settings → tools → web search | not asked for; found 2026-12-17 |
| Fetch byte limit | The response body exceeds the configured byte limit. | `source_truncated: ` is true | tools → fetch → max_bytes | not asked for; found 2026-11-29 |
| Fetch paywall or 403 | A non-success response looks like a paywall, or returns 403. | `paywall: `, `HTTP status 403; retry with via: browser` | fetch_url | not asked for; found 2026-11-29 |
| Cursor-paged reads | A page with no records repeats the cursor just used. The read ends as partial. | `empty page repeated its cursor` | service batch reads | planner, item 36w |
| Command output | A script or command exits while a background process holds its output open. The call returns with the captured output. | `A background process kept the output pipe open.` | shell, run_script, process | planner, item 36z |
| Owned browsers | The reader closes its browser when a run ends. On Windows, the reader, picture and workspace browser processes are bound to their owners. The desktop host binds its own WebView2 browser. | — | reader, picture, workspace browser, desktop host | you 2026-12-27 “if it needs it fine i just want it to clean up it keeps bogging shit down”, item rel-1.71.3 |
| **Evaluate** |  |  |  |  |
| Evaluate's requests | Pressing Eval runs capability checks, ten one-call briefs with reasoning off, then short requests sent one, two, four and eight at once. The measurement stops at the first refused or dropped request or when total tokens per second rises by at most a tenth. The evaluation log keeps the details. | `runs at once: measured` | Models → model → Eval | planner, item 356 |
| Values Evaluate sets | When Eval ends it shows one grade: A, all ten briefs answered with a well-formed call; B, eight or nine; C, five to seven; F, fewer, or the test could not run. Runs at once you have not typed uses the measured number; a number you typed is kept and the measured one is shown beside it as recommended, which Recommended applies. The context window the server reports is recommended beside the context size; when it reports none, none is recommended. | `grade ` | Models → model → Eval, Recommended | planner, item 356 |
| Initial server capacity | After a new server's first completed chat answer, short background requests measure one through eight at once, up to a twelve-second deadline. A typed value or manual evaluation takes precedence. If the baseline fails, the server keeps its prior capacity behavior. | `automatic model capacity:` | Models → server → Runs at once | planner, item 3aa |
| **Schedules** |  |  |  |  |
| Later try when the model never answered | A scheduled run ends before any model answer because its model server refused or dropped the connection on each of the run's own tries. It is not the job's run for its period: the job is tried again 5, 15 and 30 minutes later while the period lasts, and only the last failure is counted and notified, once. A run you stop, or one that reached the model, is counted as before. | `The model server did not answer` | always | planner, item 355 |
| Only run when | A scheduled job on which you set "Only run when" comes due, and the read of the service you chose returns nothing (204, or 200 with an empty body) or fails. That run is not started and no model is used. The list on the job shows the time as checked or failed, a new failure is notified once, and a one-time job is paused so you can start it yourself. Run now always runs. Nothing else may skip a scheduled run. | `Checked, nothing pending`, `Check failed` | The job › Edit schedule › Only run when | you 2026-12-23 “yes how does this get presented though?”; item 3dd |

## RELEASE SIGNING

Read-aloud uses a local system or browser voice by default. On Windows x64 and Linux amd64/arm64 you can download and select Kokoro in Settings → Look & voice. Its files must match their pinned size and hash before use. Selecting Kokoro starts the local engine in advance without reading any text. Removing the pack returns read-aloud to the platform default. You requested this on 2026-12-16 (39a) and requested platform parity on 2026-12-23 (L6); see item 39l for the speech flow.

The project owner authorized Artifact Signing on 2026-12-15 (38z). Deployment requires the pinned Azure sign-in, the release profile and a valid timestamp for every shipped executable and script, including catalog coverage for the batch launcher. A missing signature or timestamp refuses deployment and identifies the file. The installer verifies the embedded CLI by durable profile EKU. Expired subscriptions prevent new signing. Previously timestamped releases remain valid unless revoked.

You requested a dedicated Azure CLI login for release signing on 2026-12-17 (3ad). An unavailable CLI, missing or mismatched profile, inaccessible cache, or Azure refusal stops signing with its cause. A network failure is retried once. The browser sign-in command appears when Azure reports that the cached sign-in needs to be refreshed.

## WHAT IS NOT A RULE

With Agent network enabled on Pro, opening a machine uses the permissions and approvals of the machine running the chat. The window can return home without stopping the remote run. Account membership alone grants no access. Both machines verify the signed list, ticket and peer keys. Files require LAN or direct. (Item 3db, 2026-12-22 15:54–15:55 and 2026-12-23 10:03.)

The per-result window pointer tells the model where the saved remainder is; it adds no stop or refusal.
The engine-benched header reports the dated engine state; it adds no restriction beyond the row above.

Existing program outcomes have a structural inventory. A new deliberate refusal or result change can use a `// rules: Row name` annotation at the statement that owns it. The test checks that the row exists. A change to inventoried Go outcomes requires reviewing what the changed path does, whether it is a rule, and its row before refreshing the relevant package entry. Existing stop reason identifiers are checked directly. Normal propagation of a filesystem, operating system or upstream failure does not create a new rule.

<!-- inventory
cmd/agentb 67 4b360826d3da59e185bfe1fad26afb2612e839aaf863c0a00b4e5aa7a2fc04c4
cmd/harness 2117 86a17cc136895d0272d53425955d6a2752388a6266218bb7c7118c78a65fb5f4
cmd/projector-pins-import 3 6742d2d739d1442a3e8c566daa92a99a5b2ad176cb1dbd3f20355a4286709ca7
cmd/projector-pins-update 3 040267ee0093689aa371a2e2bd3579e1c46bd0a0feb9a27be882fe31f485c980
cmd/projector-sweep 3 9a07fd56cc8704cf97e4aa8818d1443e785ad2479acc55ef7a947555cc320d85
internal/agent 1945 71c4e3906672d4eb96ae5d69372d15287e01dfa4f099c58656592642cc334ffe
internal/attachment 184 d98039e561193ec162c3bf0010ace4d18a146a3f2956aad7c91d7232e795b652
internal/broker 1517 d579e9f936575dbcb39472b506c0c5d38e22a4aa713dbee3e4deb703ea1d9bc4
internal/buildinfo 13 967bbbf270d65bdcce19c36b2528416dea13811e435e748a71125e2c5925e866
internal/capture 116 496fc8412c4ff605ef42970f33d3e76a635cf12f2883fbd87938ab672fd14a58
internal/capturing 1378 f010cab322a5d36f3c0e85d9c4c230952db0a90d415df50496a3f42910989b40
internal/chats 323 93dce9a46a565ba329b29b22f3b00a50897af97a20455167dbb8bf4b200a286c
internal/chatstore 346 361b6a16bf7c868eb60b30354f357961c5aa1cb078da333b5d134603efb7c67c
internal/cli 55 41dbafd17fc855a4360de0064a851db9eb92e96e64ba3b11a41010fccd7fc860
internal/config 530 5b8b7f30756f5b1b6b4dcd933344dbf679e7082d03dd3476be5cf1107e0fa789
internal/connections 87 c3706351abf255ff3d6d46ed45ec193eb1af862a17181cf711ad1a931ccb8a3f
internal/context 186 1d184b1019a4147c16473f08da93f16ee13f808051b508dbe6e939bf8681f9be
internal/credential 382 059538942571440e2c1d64cbec8d3eeca9787734eddb8c0d69008d076444388e
internal/cron 341 14c8bbd118bfcbff955392d1dc87d6b870c8654ecb1c9cf32442508d9e4d1cd8
internal/delivery 55 f89a66b1c416b3db429b988e238201c481183d637ddf5dd27b988035f7c236a5
internal/detection 7 e7c2e41758898ae3032dfe954173e2263e65db625bbf517c0c56199865721d3e
internal/direct 245 7d7fdd8eefa18a9cb095458afa97373d4174338e7f0a8bab352f3b84445de622
internal/entra 65 40d9cc9e322cf13fc30a313035102b9100bc970f1f4da46832399729608e922b
internal/events 480 a220d0a0f325b5459a8c1ea2917a5713497d073999a1dc5cc3dcea6add5cff03
internal/failure 37 354b70159b5fe59643370ee710d3f6bc02389acb853553a7a9d7081de9b12064
internal/frame 217 d949b801b8069467f0e1008bcbec812ed529b36f59ee90bba3ed21d0bb3876a0
internal/google 76 89183382ec5aff817f541d98c54e2656fb87493d1723fd6e032e0cf1fc9f92af
internal/hostplatform 279 0133d99094ee405821749e86eda81f694efe6dde29517c61dd9c72e434fd6e57
internal/kokoro 150 f8aad2175303501dfe0c047e0c54d1dd4204fed984f5ec945c5dce77a935aebd
internal/llm 360 c573ec1a230de2aa841dcd09d04563f36929f2345f3e5ceebc5080f55ad50e35
internal/mcp 54 a522edeaf928e9f40a849c2e46f7cbb1f4121604ab42ab97523ace42bd3a1e00
internal/memory 613 da96d70d8021581042e505e26d18512976fc5a95e771b53e2781125a7cb365b3
internal/modelinstall 645 f7693a05c8113d24d031e4c8bf3573ddd38f8a92f35d694fec22b496b3ed973a
internal/notifications 107 10f5b9ee91d9b461d5fa98bba78098e291e97ce43bf649f6b0c8704c52fdf6b1
internal/ocr 101 99fe6e125fc5bd866ddd80611514fdffe579246f67f6ba302aef6bae4870b7de
internal/operatorfiles 89 b5129eb54d877441adf7e214750087a3269e85498fa130551df8405f7078205d
internal/permissionpolicy 16 e428529c4d97ff1d3c88d702bd1e6a9fa3467304aeb8568839a209a6159ac8ef
internal/phoneaccess 231 acb84461c451ccd5161cfd6cd90c38cdaef643b70e355048fedccae8b37c0de1
internal/probe 166 a15a73b65b71cc64f717ce2bc18910cd43c79b2a715eaa0373830e80e46549e2
internal/profiles 140 e1fcd9138f8d87a85917ee2a855e742502d46c9940cbe2c822ba744c8874226e
internal/projection 564 37d03534c200ca29c0c900017f905a732290aca620a80d6671d5cdc11c4ed827
internal/projectorpins 147 2bcb3de2c55df558ec4c2fb752681b66f96f269db19d0c01d00effb3e02ac822
internal/quietproc 11 c2346112392b5bec3dcaec831af3b8a2d19ceb3a41b3760dbbbedb6a7483de6f
internal/recallquery 43 d5df239e3b18e95a74e419fdfa47f41f97f8e9a71ac00b637e544c0f0f7553e7
internal/recorder 121 e2914cbb3dd0c58c368d969a902ed723752a3eb110f91b714df756412061d899
internal/runner 610 90c5f2ae2af0eed534af828b74a6205f2a0a870ef98c4603fc3a2c97368e0c1e
internal/session 740 0a50874cf3c5d562e068d0f9a2a55b21176f4ed7ed064f601860a1a8ff83bced
internal/skills 211 9c71cff9f9e245f47726bb37735fc429c07f5c108c3a9e98351091a117e56509
internal/stats 97 efc5011b32b35b3b8a7c5c2a5c3439296def172d4a7d81da0684ae6ee126e9ae
internal/telemetry 157 bc5dc2e481e26a17c2b5cd02afd76a30451ea5023c8fd426ca481a9f54221030
internal/testdrive 9 e0121e47cb48818d8c82761a4fdc79086eafd0e53fae900e2f88a4a1b64ead2e
internal/tools 4062 57035d597dcce6ca6883a3191ba1e0119f231f21722642a479c325499336bf19
internal/updater 358 49b214e396624ea71211071ddc9dcdaba409556286bd2a22827fe667d7ada15e
internal/web 4826 b45e8e5b35dc3abc85539ecc9fef22552200cef416e25542852958fc24dcfdd9
internal/workspace 58 fa48488f588f59b7d1b48d8bf63dae7cd61e3ad3d75fb383337314dd134c80b9
-->
