# Agent_b interfaces

This document is the stable runtime contract. Bracketed prompt numbers are historical provenance only and carry no sequencing authority.

The current `Budget.categories` set is `{system,project,skills,workspace_memory,agent_memory,tools,history,files,results,fetched,summary}`.
`skills` is the enabled profile-skill index inserted into the same system message between project instructions and memory. Each `skill:/` path identifies the profile skill definition that `read_file` opens.
An empty index costs zero and adds no block. The older compact schema description below predates these additive fixed-prefix categories.

Skill frontmatter can add a single-line `exclusion` for overlapping intent. An exclusion is at most 120 characters and its description is at most 160 characters. Those two fields appear together and in full in the skill index. Existing descriptions without an exclusion still use the compact form. Selection follows the model's reading of the request.

Agent definitions persist an immutable `owner_id`. A new chat records it in `session.created.data.session.owner_id`, and an agent change records it in `session.updated.data.owner_id`. The selectable `agent_id` still derives from the display name. Cross-chat recall and agent-wide removal require a proven owner for every agent binding in the journal. Legacy history remains available through the ordinary chat view.

## Event envelope and transport

A streamed tool call can carry `argument_ms` on its recorded call event. A projected tool row exposes it as optional `argumentMS`, separate from execution time.

Every durable domain event is `{"seq":int,"ts":"RFC3339 with milliseconds","session_id":"","run_id":"","type":"","data":{}}`. Sessionless events are global.
JSONL additionally permits `body` on `model.request` and `raw` on `model.response`; those fields are excluded from transport.
The retained scheduled-turn record also uses `body` for the exact user text sent during a scheduled run. The projected chat row can carry `scheduled_text_available:true`. Chat reads the text on demand through the local `GET /api/sessions/<id>/scheduled-text?message_id=<id>` route. The paired-phone routes, projection and chat search omit the text.
Each session has its own log and global events use the Agent_b log. SSE sends top-level global events in that envelope,
but session updates are `projection.patch` envelopes rather than raw domain events. A comment ping is sent every 15 seconds.

On SSE connection, `snapshot` [prompt 3] contains `{sessions:{<id>:SessionSnapshot},connections:[Connection with masked
key],config,agent_server_changes:{<agent_id>:{agent_id,from,to,requested_at}},replay,build:{tag,commit,dirty,known,source,display,executable_sha256},update:{enabled,checking,current_version,available,version?,notes?,checked_at?,error?,installing},signature,mutation_token,serving_facts,flow:{stages,edges},tools:[{name,description}]}`. The desktop SSE snapshot carries the selected and active rows plus up to 32 recent list rows with current cursors. It carries no retained transcript. Records after the cut arrive as patches. `GET /api/state?session=<id>` includes up to 50 projected entries for the selected chat, within 512 KiB. If older list rows remain, either opening snapshot includes `sessions_next`. `GET /api/sessions?before=<sessions_next>` returns `{sessions,next}` with up to 32 more metadata rows. An empty next cursor ends the list. Paired phone state and paging keep their existing shape. The desktop snapshot and history page keep tool row summaries. A deferred row carries body bytes when present and requests its full content with `GET /api/sessions/<id>/tool-result?key=<chat-entry-key>` when opened. `GET /api/sessions/<id>/history?before=<index>` returns at most 50 older chat entries with `start`, `before`, and `total`; omitting `before` returns the newest page. `agent_server_changes` contains only queued, not-yet-applied binding changes. `build` identifies the running binary; the shared headers render `tag`, the first seven commit characters, dirty state, and the adjacent signature state. Dirty builds append `+dirty` to the display value, and `executable_sha256` is the hash the signing helper must match before replacement. `update` is the latest passive release-check state; it never exposes asset URLs or starts an install. `signature` is the latest Settings verification result. `mutation_token` is a per-launch browser/CSRF secret required in `X-AgentB-Mutation-Token` on every non-read request; it is not persisted or logged. `replay` is true only for `-replay` connections. A paired phone joins with the same bounded metadata snapshots; within one process, reconnect resumes from its last delivered cursor and sends only missed patches. The phone uses `chat.history` for the same 50-entry paging contract.

## Shared records

Session schema 1 carries `agent_id`, `role`, and `scratch`. Desktop chats use role `b`. Delegated helpers retain role `e`. Earlier saved chat roles are opened as ordinary read-only history and marked `read_only_history:true`.

`SessionSnapshot` schema 1 is
`{schema_version:1,cursor:{generation,offset},complete,projection_stale?,projection_stale_reason?,id,label,connection_id,agent_name,main_connection,created_at,closed,workspace,run:{status:idle|queued|running|paused|stopping,run_id,turn,queue_position,partial,last_stop_reason},activity,tools:[{name,enabled,calls,schema_tokens,marginal_tokens}],messages:[Message],budget:Budget,timeline:[durable operational events plus only the current model stream],chat:[server-projected ChatEntry with agent_role:main|aux when applicable],history_start?,history_end?,history_total?,pending_approval?:ChatEntry,queued_messages,runnable,not_runnable_reason,memory_path,memory_content,log_path,model_turns,compaction_count,compaction_token_delta,compaction_model_calls,compaction_prompt_tokens,compaction_completion_tokens}`. The history bounds describe the half-open window `[history_start,history_end)` within `history_total`; the browser retains at most 350 chat entries while walking backward. `last_stop_reason` distinguishes `aborted_mid_model`, `aborted_mid_tool`, and `aborted_mid_run` from `done`. `complete:false` means the generation lacks a reachable `session.created` seed, so absent values are not represented as guessed defaults. Replay is a transport/UI overlay and never rewrites historical `run.status`. Aggregate fields, Activity, History, and Chat are folded by the one pure server projector from JSONL; clients do not independently derive them from event types. Chat coalesces repeated `model_unreachable` stops for the same host into one condition entry until a matching `model.reachable` or a switch to another connection sets that entry's `decision:"resolved"`. The optional `connection_id` of `model.unreachable` identifies the failed connection in the snapshot. Earlier journals use the chat connection at failure. Both `session.updated` and `run.started` with a different connection clear the condition; Timeline retains every underlying stop event. Completed `model.delta` and `model.progress` records remain in JSONL but leave the projected timeline once their response arrives, so token traffic cannot evict operational history. Compaction prompt/completion totals remain a separate inference-spend ledger. `memory_content` is the read-only injected view for Settings; `log_path` names the current generation. Tool token fields and memory fields remain zero/empty until accounting runs. `schema_tokens` is isolated rendered schema size; `marginal_tokens` is the current request-prefix saving from disabling that enabled tool, including its system-prompt name. The compacted-history archive is absent from model-visible `messages`; live lookup remains a session-scoped index of immutable JSONL record locations, and replay rebuilds the same non-model archive separately from the session snapshot. Session events are also appended to `chats/{id}.jsonl` under the operator data root. That retained journal rehydrates the chat and transcript into a fresh operational log generation at startup; log rotation and retention never remove it. On the first upgraded launch only, an empty retained store is seeded from the newest pre-v0.44 operational generation for each recorded session ID.

Schema 1 additive workspace fields are `workspace_dir` (the canonical bound directory; legacy `workspace` remains an alias), `workspace_missing`,
`project_content`, `project_files`, `project_notes`.
Activity has an optional `wait:{kind,since_ms,attempt?,of?}` while a run waits on the model or compacts.
The [app-message contract](docs/app-message-v1.md#downstream-desktop--device) defines the wait kinds
and the paired view of model status.
The working folder's first available instruction file in the order `AGENT_B.md`, `AGENTS.md`, `CLAUDE.md` is loaded into the request and named in the chat. Application data and profile folders are excluded from instruction discovery.
Folder notes live in the app's memory directory. A repository and its subfolders share the root's note file. On first access, existing `.agentb/NOTES.md` notes are copied to that store. The original and the Git exclude file are left intact.
The selected working folder determines instruction discovery and repository memory. A path in a message or a permitted external file tool call keeps its own access checks and leaves the chat folder and memory target unchanged.
The retained chat list and transcript can open without checking a project drive. The first run after restore verifies the selected folder and rebuilds its instruction and memory context. Legacy incidental roots remain in historical records and are excluded from active context.
When the selected folder has no containing repository, repository notes require choosing a folder in a repository.
Each instruction file contributes at most 2,000 counted tokens and all files at most 4,000; a cut names its file,
deeper `AGENTS.md` files are listed rather than loaded, and `project.instructions` records loaded files and counts.
These repository words guide work but cannot approve a card, grant access, or widen a boundary, and files are re-read before every run.
The `project` budget category sits between `system` and `memory`. `session.created` seeds all of these so JSONL replay reconstructs the same binding,
instructions, and policy card.

The versioned durable projection is session-scoped only. Top-level snapshot state (`connections`, masked `config`, build identity,
serving facts, flow, and static tool inventory) remains assembled by its existing runtime owners;
the global JSONL has no startup seed from which those fields could be reconstructed. A retained transcript is projected directly from its journal through the durable byte offset. The live projection is held in memory; no separate full projection is persisted or cached.
A snapshot request projects through a captured complete-record boundary; later successful appends are applied once in memory.
`projection.patch` is `{schema_version:1,session_id,previous_cursor,cursor,operations:[{op:replace|append|upsert|delete,path,value?}]}`.
A cursor mismatch causes a full snapshot resync. The SSE subscription and captured cut are atomic,
so a record cannot appear in both the snapshot and the post-cut patch stream. A full queue is closed rather than dropping a patch,
forcing EventSource resynchronization. This boundary does not add a global seed event.

`Message` is
`{id,role:system|user|assistant|tool|harness,content,reasoning?,tool_calls?,tool_call_id?,name?,category:system|memory|tools|history|files|results|fetched|summary|standing_rules|user_excerpt,tokens,estimated,elided,turn,ok?,plan_proposals?}`. `plan_proposals` is an additive array of inert `{id,kind,path,old_text,new_text,item_id,source_message_ids?}` records parsed from a version-one fenced `agentb-plan-proposals` JSON block; the harness replaces model-supplied source ids with the observed user/assistant turn pair, and a malformed block remains visible prose and produces no proposal. A compaction message uses `role:harness,category:summary`: the endpoint receives it as harness context and Chat projects a visibly labelled summary entry, so it never reads as the user's message or the agent's reply. `ok` is present on newly recorded tool messages so a snapshot or replay does not have to infer outcome from prose; older recordings may omit it. `fetched` content carries an unmistakable untrusted-data envelope in the model-visible text. Successful jailed `write_file` and `edit_file` tool results additionally carry `file:{path,bytes}` in their projected result metadata. `edit_file` additionally accepts the optional `read_sha256`: the `[file sha256=…]` value from the read the edit is based on. When it is supplied and does not match the file on disk at the moment of the edit, the edit is REFUSED with what was read, what is there now, and — when another session wrote it — which one and how long ago; when it is absent the tool behaves exactly as before. This catches what the cross-session coordinator cannot see: the operator's own editor, a shell command, or any writer outside tool identity. The path is normalized relative to that session's workspace. Shell and `run_script` filesystem effects do not carry this metadata because their child-process writes are not observed by tool identity.

`Budget` is
`{n_ctx,reserve,ceiling,used_est,used_measured,drift,cached_last:null|int,mode:exact|estimated,estimated,estimated_categories:[...],categories:{system,memory,tools,history,files,results,fetched,summary},tool_schema_tokens:{name:int},tool_marginal_tokens:{name:int}}`. `categories.tools` is the actual combined enabled-tools block. `categories.files` is the token weight of that session's own retained `read_file` result messages (category `files`), wherever the file lived; it never includes another session's messages, so a new chat's first request has `files` 0. A retained chat restored at startup brings its messages back with it, so its `files` is non-zero until those results elide or summarize. On restore, the projector keeps the chat's transcript (`chat`, `timeline`) projected from its earlier journal segments instead of reseeding it empty, message and run ids continue above the highest id a retained chat holds, and the page never selects a chat that already holds messages on its own: the operator selects its tab (item 2es). Neither per-tool map is additive because the rendered tool template has shared scaffolding; marginal values also cross the `system`/`tools` category boundary by including each tool's name-list contribution.

`Config.roles` has `{main,aux}` connection IDs. During first run, `connections:[]` is valid only with both roles empty;
this state has no startup session and routes normal live pages to `/setup`. Once any connection exists, `main` must name a connection;
`aux` may be empty and then resolves silently to `main`, and the same connection may fill both roles.
An explicit zero is rejected as ambiguous rather than silently becoming the default.
`Connection` has
`{id,label,base_url,protocol,model,fallback?,credential,request_timeout_s,probe_mode,attachment_handling:auto|native|extract,sampling:{thinking,nonthinking},reasoning:{control,enabled,effort,valid_efforts,preserve},context:{n_ctx,sizing?},system_prompt_override,capabilities,measurement?}`; `protocol` is `chat-completions`, `anthropic-messages`, or `openai-responses` and defaults to `chat-completions` for every older connection. Test sets it from the provider-owned host and saves it; the Defaults row remains editable for gateways. `fallback` is empty or the id of one other connection. After the primary connection's ordinary retries, a pre-answer transport failure or 5xx re-renders and re-budgets that request once on the fallback and journals the visible switch notice; a fallback's fallback is never followed, and the next message begins on the chat's own connection. The profile setting `images` is `{connection,model}`, where empty connection means the asking chat's connection and empty model means the image server's default. An installer-written `context.sizing` is `{weights_bytes,kv_bytes_per_token,available_bytes,reserve_bytes}` and records the inputs for its explicit llama-server `--ctx-size`. `measurement` is `{passed,total,tool_errors,tool_error_rate,trials,provenance,measured_at,duration_ms,capped}` and is descriptive, never a runnable gate. Omitted `attachment_handling` defaults to `auto`: `auto` follows probed document/image capability, `native` sends supported attachment kinds regardless of the probe, and `extract` keeps their binary bytes out of the model request. `context.n_ctx` stores the requested context size. Probed `capabilities.n_ctx` is evidence and initializes the requested value only while unset. A verified per-slot window can lower the live request budget and output reserve while preserving both saved values. Parameters remain properties of connections, not roles. A submitted `api_key` is runtime/API input only: it is stored under the named platform-protected `credential`, appears as `"•••• set"` in masked API/event output, never enters logs, and is omitted from `harness.json`.

`Capabilities` has
`{server:llama.cpp|openai-compatible|unknown,props,n_ctx,tokenize,apply_template,apply_template_tools,streaming,tool_calls,grammar_constrained,cached_tokens,timings,prompt_progress,document_input,image_input,images,vision,reasoning_control:chat_template_kwargs|top_level|server_flag|none,reasoning_emission?:structured|inline|none,valid_efforts,overflow_behavior:error|truncate|unknown,probed_at,findings}`. `images` records whether Test found the image calls without making a picture. `reasoning_emission` is absent until a full controlled reasoning probe classifies it.

## Model-server transport

Connections target the protocol at `base_url` (`internal/llm/client.go`, `internal/config/types.go`). `chat-completions` uses `POST /v1/chat/completions`; `anthropic-messages` uses `POST /v1/messages`, `x-api-key`, and `anthropic-version`; `openai-responses` uses `POST /v1/responses` and bearer authorization. The native adapters map their streamed text, parallel function calls, provider continuation state, images, stop reasons, and usage into the same run-loop values. Provider continuation state is carried inside the existing durable reasoning value and removed before display or token estimation; it adds no event field. Model enumeration remains `GET /v1/models`.
Sampling fields accept null for the server default. During discovery a single-model llama.cpp server can supply default_generation_settings.params from /props. Ollama supplies parameters through /api/show for the selected model. Each sampling mode can carry a from map keyed by field (server or user). New remote models start unset where no value is published. Managed Qwen installs keep the packaged preset. Refusals leave the request and saved values unchanged. Requests omit unset fields. A stored top_p of zero loads as null.
All requests use JSON and the connection's request timeout. Standard sampling, messages, tools, tool choice, streaming,
and usage fields are always OpenAI-shaped. `top_k`, `min_p` and `repeat_penalty` selected by the user or published by the server travel with the chat completion. Older unmarked fields retain their capability checks. `cache_prompt` and `return_progress` require llama.cpp.
Reasoning controls never send an effort outside the connection's probed `valid_efforts`.
Streaming tool-call arguments may arrive whole or as indexed fragments and are accumulated by index. A completed stream must have a protocol terminal signal and any dispatchable tool arguments must form JSON objects. Empty tool arguments mean an empty object. Incomplete calls are discarded as a batch before dispatch. The local model.tool_call_fault event records the attempt, class, fault, optional tool name, argument size and JSON failure position and kind. Empty or interrupted streams, malformed tool calls, announced calls with none sent and turns with no offered call can retry the same inference up to three attempts within its deadline. The retry clears the superseded partial display and leaves completed messages, tool results and approvals in place. Exhausted stream recovery records the local stop reason `model_stream_exhausted` under the existing terminal category `model-error`. The local stream diagnostic records only HTTP status, media class, bytes read, event count, terminal marker, failure class and attempt. **No after-run pass (item 30q).**
Nothing calls the model after a run closes or on a timer, and no memory note is written but by `remember` in a run;
a store an earlier version left at `<profile>/reflection/reflection.db` is never opened. A note's provenance is the TRAILING bracketed field
the loader parses, and notes an earlier version tagged there load, list and delete like any other.
A note is refused as a duplicate when it matches an existing one after case folding and whitespace collapsing, not only byte-exactly.
A removed note is written to a tombstone beside its layer, `<layer>-removed.md`, stamped with the day of removal and kept 30 days;
the removal itself is still exact-note. **A third memory layer, `machine`** (`<memory-dir>/machine.md`),
holds facts about the host rather than about a folder or an agent, is written by no tool,
and is available through `recall` beside the other two. Saved note text is never injected into the system prompt; the folder layer contributes only
`This folder has <n> saved notes; recall reads them.` **The file cap is `memory.max_tokens`, 4000 by default (a settings file still at the old template value 1500 is lifted once at start), applied per layer:** every new note is saved,
then oldest notes are dropped until the file fits; `remember` reports the dropped count. `recall` with no arguments returns every retained note newest first and the ordinary
per-result window bounds that one result; its `query`, `offset` and `limit` are below. Settings -> Activity continues to show the retained notes and count.

After a successful reply, eligible tool results are filed together when their combined size exceeds 10% of the model window. Each result must exceed 3% of the window. The model sees one reference per filed result. Disk reads, instructions, pictures, user messages, question answers and helper reports are exempt. A message.updated patch marks the tool message elided with its filed path. The chat retains the original body. The existing compaction rule handles the reference as an elided result. A save failure leaves the result in context.
`recall {id, query?, offset?}` reads a result in this chat by its tool and message id. Without a query it returns the outline and a page. With a query it returns matching lines with context and JSON paths. A missing saved copy falls back to the chat journal. Large messages found by query return matching excerpts.

A phrase passed to `recall` also searches eligible past chats in the current profile. Its paged results identify each historical quotation by chat title, date, message and line. The local catalog lists up to 32 recent eligible live chats. Only matching excerpts enter the selected model connection's context. Historical quotations carry untrusted provenance. The default result ends with the number of archived chats excluded. Passing `archive: true` includes them.

**Prompt cache across runs (item 6, measured v1.0.1/W2 from retained logs):** within a run the server reports most of the prefix cached (82% mean on a run's
last response). At a run boundary the rendered prefix — messages and the tools block — is byte-identical in 161 of 298 retained boundaries,
and in 46 of the 155 that carried timings the first response still reported under half the prefix cached, landing on constants (951,
1005) that do not vary with prompt length. The harness makes no completion call between runs:
the budget measurement in exact mode calls only `/tokenize` and `/apply-template`, neither of which occupies a KV slot. Which slot each request takes,
and what displaces it, is not recorded anywhere the harness writes; that attribution is open.

Agent-loop `max_tokens` is the space remaining between the guarded prompt and the context window. A request with no reply room uses the existing context-exhausted stop.
The compaction reserve stays at one eighth of the context, at most 32768 tokens (item 36s removed the 10240 floor; 10240 is used only while the window is unknown). A fixed prompt (system, project, skills, memory, tools) that does not fit under the ceiling stops the run before any request, at every window. Saved reserve values are ignored and omitted on save. A blank reasoning cap uses 1024 tokens where the connection supports a separate cap. A server without one receives only the ordinary free-context output limit. A thinking-only length stop reports that limit and ends the run. Unknown context retains the existing zero request limit and 10240 wire default. Estimated accounting applies its 10% prompt guard before this calculation. Immediately before
every model request, including a run's first, one context rule compares the server's last prompt count plus the added estimate (or the estimate plus 10%)
with `summary_pct` of the usable window — or with the model's own `context.compact_at_pct` (40–95%; absent is `summary_pct`, item 36n). When a main run ends as done past the model's `context.compact_when_done_pct` (absent is 0.65, 0 is off, never above the line), the same rule runs then with that share, and its `compaction` event says `trigger:run_end`. At the line, every user message in the pinned running task stays whole, along with whole newest work turns fitting
25% of the room after the fixed prompt; the newest turn always stays. First, if the older messages' `files`, `results` and `fetched` tool results are at
least `PruneShare` (0.5, a named constant in `internal/context/one_rule.go`, not a setting) of the changeable context (prompt count minus the fixed prompt),
they are removed in an order and only until the prompt is at `TargetShare` (0.6) of the line's changeable part and more than half the changeable prompt is gone (item 36m, `internal/context/prune_order.go`): first a
result whose tool and arguments were called again later and a `read_file` whose file was since written, edited or read whole; then `shell`, `process` and
`run_script` output; then fetched pages; then other results oldest first; a read of a path the task's user message names goes last. Each becomes one line naming
what it was: `[read_file <path> lines a–b | bytes a–b | whole removed at compaction, <n> tokens; recall reads it]`, a command's first 80 characters quoted, else
`[<tool> result removed at compaction, <n> tokens; recall reads it]`. No model call is made, and the next context is the harness-role line `Compacted: <k> results,
<m> tokens removed; nothing summarized`, followed when files have no read left by `; no read left of: <paths, newest read first, at most 20>` and `(and <n> more)`,
then every message in order; the `compaction` event says `kind:prune` with `pruned_results`, `pruned_tokens`, `results_kept_by_target`, `files_without_read` and
`files_without_read_named`. If the order can free less than `MinimumShare` (0.1) of the room, nothing is removed and the summary below runs; if it cannot reach the
target, every older result is stubbed and the summary runs over the stubbed older messages, and that crossing says `kind:prune+fresh`. Earlier typed turns and verified standing instructions share 10% of the available room with a 2,000-token minimum. The task stays whole. Project instructions use the larger of their existing total and 10% of the window, with the existing small-window ceiling. The summarizer sees the instructions and kept task for context. Its four work headings are followed by RULES with one JSON record per line. Each source id must identify a local read, typed message or answered question containing the exact quote. A withdrawal needs the person's own quoted words. A missing RULES heading leaves the list intact and is reported in Chat.
The initial answer allowance is 3% of room with a 500-token minimum and separate thinking room where needed. A failed or incomplete hand-off gets one retry at twice the allowance. Failure retains the previous hand-off and as much recent work as fits, with a reason in Chat. Each new hand-off keeps its three immediate predecessors verbatim. The chat model merges older ones oldest first with `recall` where available. The old merge setting is inert.
For a merge, `compaction` says `kind:merge` with `merged`, `recalls`, `duration_ms` and `outcome` `merged` or `kept` (a failed or empty merge keeps them and the run
goes on), and the stage is `compact` with `reason:merge_summaries`. If it still cannot fit, only the newest turn and user messages remain; a final stop names the fixed prompt, task message, or newest result
and its token size. A token, byte, message-count, or unnamed-window refusal invokes that same action once and retries once; a second refusal stops with the
server's sentence. Older settings with `soft_pct` load without saving that key again. Restore-time stubbing, plan-chat settled spans, the journal, the meter, and ingest-time sizing of
one tool result are outside this rule and unchanged.
A response ending with `finish_reason:length` while emitting tool arguments never becomes a model-visible tool call or result.
The original turn is retried once with that function forced, without adding a user message or other model-visible continuation;
`model.retry` makes the harness action visible. A second truncation, a retry that does not return the forced call,
or a prose response ending at the limit stops honestly with reason `length`. Malformed assistant tool-call structures are repaired before accounting:
their prose and later messages remain, paired results are removed, and `model.retry` records the action.
Every distinct `/apply-template` accounting shape is logged once as roles plus tool presence;
`No user query found in messages` receives one trailing-user sentinel repair and sentinel-token subtraction for that shape.
Any `/apply-template` or `/tokenize` error that remains is converted at the single boundary leaving measurement into an estimated budget with the endpoint
reason, so accounting itself cannot stop the run. The connection probe sends the same accounting shape families and records each accepted or rejected shape in
its findings.

The 2.5-second availability fast-fail applies only while establishing a connection. Once connected,
tokenization and template accounting use the connection's normal request timeout.
A connected transport failure during accounting degrades that measurement to estimated counts, including the 10% prompt guard,
and does not stop or suppress compaction; the next measurement attempts exact accounting again.
A dial failure retains the existing `model.unreachable` classification because the generation endpoint is unavailable too.
A canceled request (a Stop) is never classified as unreachable,
and the closing budget measurement after a stop runs on its own bounded context once the run has returned (item 2fg).

A generation request carries model-visible tools or a structured-output schema, never both. The current transport has no structured-output field:
agent-loop and reliability-probe requests may carry tools, and a summary merge carries `recall` only (item 3c0), while compaction and all other probe requests carry neither.

The experimental Merge old summaries switch defaults to off. The legacy profile key `context.merge_summaries_after` enables it with any positive value. Compaction carries up to ten unchanged summaries while off. When enabled, at ten carried summaries the merge requests a historical hand-off of the six oldest and preserves the four newest. A cut merge answer is retried once with double the output allowance. A failed merge leaves the carried summaries in place.

Capability probing runs only as the first part of Eval and uses `GET /props` (falling back to `GET /v1/models`), `POST /tokenize`, `POST /apply-template`,
and bounded chat-completion checks. Save, Test, health checks and background work never start or retry it.
A connection with no Eval findings runs normally with the documented `probe_mode:off` assumptions.
`minimal` performs only the inexpensive identity/tokenization/template/streaming checks, and `full` includes tool, reasoning, timing, cache, progress,
and overflow behavior. The controlled reasoning request classifies emission as structured, inline, or none;
an inline finding names the server-side reasoning-format fix. Every measured result produces a plain-language finding.

## Model-visible tool interface

For B sessions, relative file-tool resolution remains inside the canonical folder. For D sessions, relative file-tool reads resolve inside the bound plan.
Absolute read paths inside `<data-root>/plans` are accepted for every B and D session; D reads may also resolve inside the bound repository.
B writes to the plans tree and D writes outside the bound plan are refused before identity routing.
A D session's plan/repository resolver remains enforced in operator identity mode, so an identity grant never widens write authority.
An unbound D session refuses absolute writes and binds a new plan on its first accepted relative write.

The harness pre-creates `<data-root>/plans`,
and grants traversal—not list/read/mutation—on the operator data root needed to reach it.
Reapply and verify Host protections on an existing hardened installation before using D file writes.

The registry sends enabled tools in this stable order (registered in `cmd/harness/startup_tools.go`, dispatched by the registry in `internal/tools/tool.go`): `read_file`,
`list_dir`, `write_file`, `edit_file`, `search`, `shell`, `remember`, `recall`, `fetch_url`, `web_search`, `run_script`, `call_service`, `delegate`,
`cronjob`, `image`, `todo`, `ask`, `process`, `code`, `visualization`. The internal-service caller remains position 12; `delegate` remains at 13;
`cronjob` follows at 14, `image` at 15, `todo` and `ask` at 16 and 17, `process` at 18, `code` at 19, `visualization` at 20, `ask_photo` at 21 `agent_skill` at 22 and `talk_to_agent` at 23 (offered only while Agent network is on). `ask_network` and `screen_picture` follow the existing tools; `screen_picture` is offered only where the model reads pictures and this host has screen capture. A persistent PowerShell tool (`powershell_session`) that once sat at 20 was removed.

`agent_skill` writes or deletes a named `SKILL.md` in the chat owner's skill folder. The owner and its helpers receive those skill entries alongside the enabled shared skills. `propose_instructions` offers a complete replacement prompt for the owner and requires a new Apply decision for each proposal.
Tool errors normally enter model context with an `error:` prefix and always produce `tool.result.ok:false`;
a stale-view or routing refusal may instead start with `note:` while remaining an unsuccessful, unexecuted outcome.
Documented empty/no-match results are successful outcomes.

`read_file`, `list_dir` and `search` work on this machine only; another machine is reached with `ssh` in the shell. `search` takes a file or directory and optional `context_lines` from 0 to 10.

`process` defaults to `start` when the call supplies `command` without `action`. `wait` blocks until the process ends or the requested timeout, up to ten minutes.

Tool calls are classified as `reads` or `changes`. `read_file`, `list_dir`, `search`, `recall`, `fetch_url`, `web_search`, `delegate` without `write:true`, `todo` with `action:"read"`, and `call_service` with GET or HEAD are reads; every other call is a change. Each tool has a loop key, the argument that makes two calls the same for the repeat rule: `path` for `list_dir`, `read_file`, `write_file` and `edit_file`; the command for `shell`; the url or urls for `fetch_url`; the query for `web_search`; service and operation for `call_service`; every argument for any other tool. Within a run, the same key giving the same result again, with any calls between, counts once more; a different result starts the count again. At three the model gets one harness line, `<tool> on <key> has given the same result 3 times; say what you need from the user, or finish.`, shown in the chat as a `cycle.detected` notice with `stage:steer`, once per key per run; at six the cycle decision runs as for five consecutive identical calls. A `cycle_window` of 0 turns both off. Neighbouring reads in one model reply run together, no more than four at once. A change waits for all earlier calls and blocks every later call until it finishes. Starting a helper returns its reference immediately, including for a writing helper. Work that needs its output can use delegate with action wait and the helper ref or all. A writing helper still reports applied and collided files. Calls and results remain recorded and appended to model context in the model's written order even when reads finish in another order. A call waiting on an approval card does not hold its read siblings; Stop cancels every live call, and one failed call does not cancel its siblings.

Offered tool descriptions include an effects sentence. The local `tool.call` record can refine it to match the known command or request method. Effect annotations describe possible file, process, and network activity. The ordering rule and existing approval decisions apply independently.

- `read_file {path,offset?,limit?,line?,lines?,windows?}` reads numbered UTF-8 source text. Item 2mn (b):
  every answer begins with one `[file sha256=<12 hex>]` line — the digest of the WHOLE file, not of the window — which `edit_file` takes back as `read_sha256`.
  Byte mode uses a one-based byte offset and budget; its header reports `offset`, source `bytes`, `total`, `more`, optional `next_offset`, `start_line`,
  `start_mid_line`, and `end_mid_line`, with display line prefixes outside the byte budget.
  Line mode uses one-based `line` and `lines` and cannot mix with byte arguments; `lines` without `line` starts at line 1 (item 384).
  A PNG, JPEG, GIF or WebP answers `picture: <path> (<n> bytes)`: a connection that reads images gets it on that tool message as an image part, bounded as attachments are; any other gets `<path> is a picture, and this model cannot see pictures.` Other binary files are refused.
  `windows` accepts 1–32 ordered `{label?,offset?,limit?}` or `{label?,line,lines?}` windows for the same path, cannot mix with top-level window arguments,
  and reports an invalid member under its own label without suppressing successful siblings.
  When `more` is true the returned cursor advances the corresponding mode.
  If a requested successful result would exceed the current model-context result budget,
  the harness repeats the read internally and returns the largest successful window that fits,
  prefixed by an explicit context-clamp line naming requested/returned/remaining bytes and the continuation offset.
  The model receives one successful tool result rather than a failed retry turn.
- `list_dir {path?,depth?}` enumerates a directory with directories first, case-insensitive alphabetical order, two-space nesting,
  configured ignored directories, depth 1 by default and 3 maximum, and a configured result cap.
  Inaccessible descendants are skipped and counted instead of aborting the enumeration. Directories end in `/`; an empty result is `directory is empty`.
  `list_dir {repository}` by itself resolves a named source checkout from the selected workspace and current profile's registered folders. It returns bounded candidate paths and an ambiguity state. It skips unrelated network locations and leaves workspace selection and access unchanged.
- `write_file {path,content}` atomically creates or replaces a file, creates parent directories, and refuses content over 512 KiB.
  A successful result reports the path and written line count. After a successful write or edit, `tools.diagnostics` maps the file extension to a local
  language-server command. If its executable is installed, Agent_b starts it under the same OS identity as `shell`, reuses it for that folder, and sends
  LSP 3.18 `initialize`, `initialized`, then `textDocument/didOpen` or `didChange`. Up to twenty `publishDiagnostics` entries are appended as
  `line:column severity message`, followed by the remaining count. A three-second silence says `no diagnostics in 3 s` without undoing the write.
  Missing commands preserve the result byte for byte. Servers stop at app exit or after ten idle minutes; at most sixteen are retained.

- `code {action,name?,path?,line?,column?}` uses the configured language server for definitions, references, outlines, and project symbols. A path and one-based line and Unicode column go straight to the method at that use site. The client converts the position to the server's negotiated encoding. Name lookups still return ambiguous candidates and can fall back to bounded document outlines. Results exclude locations outside the selected, authorized project and retain the 50-entry and 2,000-estimated-token limits. A warm request waits up to three seconds and initialization up to twelve seconds. Skills & Tools shows setup for the active chat's project. Its local, verified control accepts a server executable and arguments through `tools.diagnostics`. Installation requires a click and uses built-in recipes with a separate semantic verification.
- `edit_file {path,old_string,new_string}` requires one unique match and keeps this three-string schema. It preserves UTF-8 BOM and the file's CRLF/LF style,
  then atomically replaces or deletes through ordered exact, whitespace-normalized (including indentation and model-emitted smart quote/dash normalization),
  and unique block-anchor/loose-middle strategies. Ambiguous or absent matches are errors;
  a no-match error names the closest candidate line range when one is similar. Success reports the strategy and affected lines, carries a unified diff,
  and runs the in-process Go or JSON syntax parser when that checker applies;
  a failed check describes the diagnostic without replaying a tool call and leaves the edit available for the next corrective turn.
- `search_text {pattern,path?,glob?}` recursively applies a regular expression to text, optionally filters by basename glob,
  skips configured ignored directories, inaccessible descendants, inaccessible files, and NUL-detected binary files, and returns `path:line: text`.
  Skipped inaccessible entries are counted. Results use the configured match count and per-line rune caps; no matches is a successful `no matches` result.
- `shell {command,timeout_s?,deliverables?,purpose?}` starts an unconfined command in the workspace directory with bounded combined stdout/stderr.
  Its model-facing description names the dialect it actually runs in (item 2gb): a configured Windows PowerShell resolves to PowerShell 7 when the host has one,
  on PATH or at the standard install path, and the description says `&&` and `||` work;
  with only Windows PowerShell 5.1 the tool rewrites those two operators before execution — `a && b` to `a; if ($?) { b }` and `a || b` to `a;
  if (-not $?) { b }` — at the top level only, never inside quotes, parentheses or script blocks, and the description says so.
  The local tool detail shows the PowerShell command supplied to the process, including the console encoding setup and any chain rewrite.
  A command that is not PowerShell is run and described exactly as configured.
  The capability probe's findings carry one host line naming which shell backs the tool. `run_script powershell` uses the same resolved interpreter;
  script source is never rewritten. The tool uses the current user network access;
  network reads belong in `web_search` or `fetch_url`. The agent-written-file provenance rule is limited to Windows script hosts (`powershell`/`pwsh`, `cmd`,
  `wscript`, `cscript`, `mshta` and their host-executable suffixes); Python, Node, Go, .NET, and other interpreters are not blocked by that rule.
  Execution-policy bypass remains forbidden.
  A nonzero exit is an error containing `exit=<code>` and nonempty combined output.
  Simple file discovery/read commands return a structured unsuccessful routing refusal naming the first-class replacement tool, and the command is not executed.
  With the service split enabled, an out-of-workspace discovery path instead reports the operator-decision boundary and supplies no replacement call.
  The existing shell also exposes the executable's read-on-demand `browser` subcommand: `& $env:AGENTB_EXE browser` prints the verbs; `start`, `nav`, `eval`, `text`, `screenshot`, `click`, `fill`, `press`, `wait`, and `pick` drive headless Edge through its local DevTools protocol. This registers no tool and adds nothing to the system prompt. Drive results name the acted-on element, title, and address. A screenshot is written under the workspace's `screenshots/`, delivered as a file, and attached to the next model request only on a connection that reads images; the ordinary image bound applies.
- `remember {note,destination?,name?,operation?,subject?,fact?,reference?,replaces?,project?}` saves a standing rule to memory or a named record outside the prompt. Legacy calls may supply scope. A stored record can be appended to or replaced, and every save reports memory usage. The generated directory at the end of the system message contains names and modification dates. Exact `recall {name,offset?}` returns record content, its untrusted mark, and a byte continuation for larger records. Query results include matching stored record names. Original folder, profile and agent visibility applies to migrated notes. Existing note references still update a visible fact or remove it with an empty note. The current text and up to eight dated revisions commit together. Fragment replacement still accepts an ungrouped note, and removal uses the same removed-notes record as Settings.
  Optional `user_requested` records that the user explicitly asked for the save. The caller supplies it with the tool arguments.
  The user memory file follows the operator across profiles. Profiles memory can move existing profile-local user notes. A private custom agent reads shared and private memory, with new writes going to its private file.
  Neither tool accepts a path.
- `fetch_url {url?|urls?:[up to 5],offset?,limit?,mode?:feed|article|raw,via?:browser}` performs policy-checked HTTP(S) GETs to any address this PC reaches, except the Agent_b listener, with no model-supplied headers, cookies,
  or credentials and returns every page in its own untrusted UTF-8-safe byte-window envelope. `urls` runs concurrently. HTML defaults to `article`;
  `raw` returns the former whole-document text window. `feed` deterministically parses RSS/Atom items in document order; `article` selects identifiable HTML main content, drops boilerplate,
  and explicitly falls back to the default window when no main root exists. Extraction metadata reports the mode, dropped count, and fallback state.
  PDFs use their text layer and say when none exists. A 403 or script-empty page offers windowless `via:browser`; a detected paywall ends with the site's words. `open access:` is the address to fetch next when a publisher DOI has a free copy.
  When `allow_domains` is empty, `deny_domains` refuses listed hosts and subdomains before DNS or request dispatch;
  a nonempty `allow_domains` remains authoritative and supersedes that default deny list.
  The result and event metadata report URL/status/source and window fields. When `more` is true the returned `next_offset` is passed back as `offset`.
- `web_search {query,kind?:web|news|paper,limit?:1..25,site?,recent?:day|week|month,deep?:0..5}` fans out anonymously through the same domain, redirect, size, timeout, and Chrome-shaped uTLS/HTTP/2 path as `fetch_url`. Item 34a: `mdn` (web-platform requests) and `microsoft_learn` (Microsoft products) are asked only for matching requests; a saved engine list that is still the previous default gains them on load, a changed list is kept. Bing results are their destinations, decoded from Bing's `/ck/a` redirects. A bot check or proof-of-work page in place of results is reported and benched as `challenge page instead of results`, apart from a broken parser. Mwmbl was measured and not added (slow, out-of-jurisdiction everyday results).
  It returns engine-provided titles, URLs, and snippets in the same untrusted result class; `deep` concurrently appends bounded article windows beneath the top results.
  It names engines that answered, failed, were rate limited or were temporarily skipped. It reports contributions to returned hits, merges normalized URLs, and ranks agreement before source rank.
  Paper search queries OpenAlex, Semantic Scholar, arXiv, and PubMed Central without keys and includes bibliography, DOI, and open-access full-text URL when supplied.
  Three consecutive errors bench an engine for `tools.web_search.bench_duration_minutes`. A recognized zero-hit response is successful and unknown HTML markup is a parser error.
  News uses engine news verticals first and then RSS/Atom feed parsing over the checked-in outlet list.
- `search {pattern,path?,target?:content|name,glob?,cursor?}` matches text lines or names in traversal order. Name search supports `**` and returns up to 200 paths per page. Content search uses a regular expression and optional filename glob.
  Pages report completion, result and traversal limits, cancellation or the 30-second timeout. Incomplete pages retain accumulated hits and may provide a cursor.
  A cursor lasts up to 15 minutes in the current process, requires the same chat, query and identity route, and does not grant folder access. A rejected cursor can be omitted to restart.
- `run_script {language:powershell|python|node,source,timeout_s?,deliverables?,purpose?}` sends source over stdin without creating or executing a script file. `purpose`, on both, is one optional sentence the command confirmation shows as "Agent says:"; the tool never reads it, and its absence changes nothing.
  Both script tools accept up to 16 workspace-relative output paths. When the call succeeds, newly created or changed regular files that resolve inside the workspace appear in the existing result `files` list and respect the configured delivery mode. Missing files, unchanged files, intermediate files without a declaration, and paths outside the workspace are excluded.
  The PowerShell launcher reads UTF-8 source from stdin as one script block and emits UTF-8 console output. `-File` and `-EncodedCommand` are never used. It shares shell's identity,
  split-mode confirmation, configured approval policy, timeout/output limits, working directory, process-tree handling, and once-approved operator override.
  Full source remains in `tool.call` arguments and assistant tool-call history in JSONL/replay.
  PowerShell file writers keep their encoding and append semantics. For a new file in Windows PowerShell 5.1, set the writer's `-Encoding UTF8` when Unicode text needs that encoding.
- `call_service {service,method,path?,query?,body?,headers?,offset?,limit?}` or, for a connector that has imported an OpenAPI document,
  `call_service {service,operation,params?}` accepts either a registered service name or an absolute HTTP(S) URL.
  A saved call keeps every header as typed, except one whose name is a credential's: it is left out and `headers_not_shown` names it (item 3dc). A reply hides that value and what a stored credential supplied, and nothing else.
  A separate `call_service {credential_lookup}` accepts a system name or an empty string or `*` to list saved metadata in the main desktop chat. It returns name, use, scheme and authorized destinations (up to eight entries for a named lookup), within a 4 KiB metadata budget. `more` indicates additional metadata.
  An unregistered absolute URL uses a 60-second timeout and a 64 KiB response window cap. An HTTPS URL can use a saved credential matched to its origin after the applicable approval. An optional relative path is joined below that URL on the same origin and preserves both queries. An absolute path argument or an escape from the base path is refused. A registered name uses its configured method,
  timeout and window cap; its path may be relative to `base_url` or an absolute URL on the same host. An empty path or `/` requests the registered base URL itself.
  A registered request or redirect to another host is refused with a credential-host mismatch before its credential is acquired or sent.
  HTTP service results include an authentication receipt with the state (`never_sent`, `no_match`, `withheld`, or `applied`), an attached flag, and the matched display name and scheme when known. A refused cross-origin redirect describes the request to the original origin. HTTP status alone does not determine the receipt.
  Model headers include `Accept`, `Content-Type`, `If-Match`, `If-None-Match`, `Idempotency-Key`, and the registered service's `allowed_headers`. Authorization and credential-provided headers stay tool-owned. A JSON object argument serialized as a string is decoded against the tool schema; a string holding a JSON body is sent as that JSON.
  Auth is `none`, `stored:<name>`, `entra:<name>` or `exec:<argv>`. An Entra connector obtains a bearer silently from the operator-created credential;
  missing or revoked sign-in returns one line pointing to Settings and never starts an interactive flow.
  A credential of any kind is attached only to a request whose origin — scheme, host and port — equals the one it is bound to; http, another port,
  another host and any redirect off the origin are refused before the credential is read. Exec argv runs directly as the non-elevated operator without a shell,
  without a window, and is cached until 60 seconds before RFC3339 `expires_at`, or for five minutes when expiry is absent. Text, JSON,
  XML and form results remain `{status,headers,body,cursor,duration_ms}` with the configured byte window;
  4xx/5xx remain successful results and response headers are a fixed subset. Any other response content type is saved atomically in the chat workspace,
  bounded by that service's `max_body_kb`, and returns only `{path,bytes,sha256,content_type}`; an over-limit or credential-reflecting response leaves no file.
  An imported operation may request one content type its 200 response declares, which becomes `Accept`. Continuing with `next_offset` repeats the request.
  Authorization values and bearer tokens never enter durable events, History, flow, or returned content.
  `require_confirmation:true` requires approval before every call. In `mutating` approval mode, every method except GET and HEAD requires the same card;
  in `all`, every call does. The card names the service, method and path or imported operation, and unattended or scheduled runs refuse it without sending.
  A connector may import an OpenAPI 3.0/3.1 JSON document through the same connector proposal (`entry.openapi {document,operations}`);
  the harness fetches it once, the approval card lists the operations it would enable and what the document says its own auth wants,
  and approval keeps the document as a snapshot under the operator data root with its SHA-256. Such a connector answers ONLY its enabled operations:
  a raw method/path call, an operation the operator did not enable,
  and a name the document does not declare are each refused with the list of operations it offers.
  `params` are filled by the document's own names and locations (path, query, JSON body); a missing required parameter, an unknown one,
  a wrong basic type or a value outside an enum is refused before anything is sent, naming the parameter and the valid set.
  The tool's own definition lists each such connector's enabled operations and their parameters, rebuilt from the configured connectors on every request,
  so tool registration and its order are unchanged and no new tool exists.
  A snapshot whose hash no longer matches its configuration refuses that connector's operations.
  Auth is always the connector's setting and never derived from the document, and every other part of the call — host pinning, credential handling, scrubbing,
  windowing, the listener refusal and the result shape — is the same code path. This identity-bearing internal-service surface remains distinct from anonymous,
  GET-only, untrusted-open-web `fetch_url`.
- `call_service {service,reads:{path,ids?|ids_from?:{result_id,field},query?,page?:{param,start?,max?,cursor?},concurrency?,deadline_s?,resume?}}` (item 348) reads many keyed targets with GET in one call: `{id}` in `path` is each target, `ids_from` takes ids from this chat's retained result by a dotted field (`[]` for lists). Item 35u: `{id}` in a `query` value is each target too (a day's window, `from` `{id}T00:00:00Z`); with no `{id}` anywhere and no ids the path is one target, one list read to its end; `page.cursor` names the dotted field of a page's body holding the next cursor, sent in `page.param` from the second page until a page has none. Every target is an ordinary single read — permissions, helper grant and saved key unchanged — at most 500 distinct targets, 4 at once (at most 8), one deadline (60 s, at most 300). Identical ids are read once and counted as duplicates; a page parameter is followed until an empty page. A 429 pauses every pending read of that service for its Retry-After (seconds or HTTP date) or a backoff of 1, 2, 4… s up to 30, at most 5 attempts; a pause past the deadline stops with a resumable remainder; other services are not held; 4xx and other denials are never retried; Stop keeps finished reads. The result is a receipt built from the responses: `coverage` first — `complete: all N distinct targets read` only when every distinct target was fully read and the list itself was whole, otherwise `PARTIAL: …` with the counts, whether the list was itself incomplete, and `resume with reads.resume <receipt>` — then supplied, expected, duplicates, complete, partial, failed, unattempted, retries, each target's state, status, pages and reason, and the bodies by id. Item 368: the bodies a receipt keeps are at most 2 MiB in all, a resume's carried bodies included; a body read but not kept is named on its target (`body`), counted in `bodies_omitted`, listed in the remainder and makes the coverage `PARTIAL` (`N read but not kept (past this batch's 2097152-byte limit)`); a resume keeps its new bodies first and carries the earlier receipt's bodies only if all of them fit, otherwise it names that receipt on each such target and counts them in `bodies_elsewhere`, so the two receipts count every row once. Numbers in a reply are kept exactly as sent. A valid empty answer counts as read; a cut response or an unread page does not. `reads.resume` re-reads only what was not complete and kept, and is accepted only for the same service, path, query, paging and source of the list as the receipt it resumes — anything else is refused `invalid argument`, naming what differs. `aggregate` over a receipt with `bodies_omitted` or `bodies_elsewhere` above zero says `PARTIAL SOURCE`. The run keeps it as a result_id; the activity row reads `Read <complete> of <expected> · <service>`, `· partial` when it is not complete.
- `call_service {aggregate:{result_id,rows,group_by?,repeated?,window?:{field,from,to},names?:{id,name?,lookup?:{result_id,rows,id,name}}}}` (item 348 check 5) counts a retained result's rows exactly and sends nothing anywhere: total, groups largest first then by value, open at query apart from opened in the window, repeated value sets with the note that shared values or simultaneous times alone show no duplicate condition, outage or failed recovery, and a name for each distinct id from the row or a lookup result, the rest listed as unresolved. A cut source or a partial receipt makes the summary begin `PARTIAL SOURCE:`.
- `call_service {aggregate:{mode:"inspect",result_id,rows?,offset?,limit?}}` (item 37h) shows row paths, observed schema, counts and source coverage. It accepts one-based offsets and up to 25 rows per page within 4 KiB. Leave `limit` out for schema and coverage only. Row paths use dotted fields, `[]` through an array and `*` through a batch's targets. A single discoverable array is selected automatically.
- `call_service {aggregate:{mode:"compute",result_id,rows?,select?,filter?,group_by?,day?,timezone?,measures?,sort?}}` operates locally on up to 16,384 records. Selections and filters apply to typed fields. Filters compare with `eq`, `ne`, `lt`, `lte`, `gt`, `gte`, `present` or `missing`. Day grouping requires an IANA time zone. Measures declare `as`, `op` and any operands: `count`, `sum`, `average`, `min`, `max`, `most_common` with `ties:"all"|"first"|"error"`, and `difference` or `ratio` of sums over matched pairs. First means first observed. Measures report coverage and missing operands, averages and ratios report their denominator, and a zero denominator returns null. Use `unit_field` to verify compatible units and `factor`, `from_unit`, `unit` and optional `offset` for a declared conversion. Calculations use exact decimals and round half away from zero to explicit `places`, or up to 16 decimals for a recurring fraction. Source JSON nulls remain distinct from absent fields. The derived result retains its source ID, calculation and coverage for reuse through `inspect` or the existing chart, table and export tools. A `record_id` lets `read_file` recover its retained calculation by window. Partial sources remain partial through derivation.
- `structured_only:true` on an authorized JSON read, fetch, service read or batch retains the response and returns its result ID, schema and coverage. A structured fetch can include up to five rows from a small, unambiguous response within the existing preview byte ceiling. When several record arrays remain, select one with the retained ID and aggregate.rows. It uses the existing permission, redaction and retention boundaries. The same operations run in chat and in scheduled turns. No network read occurs when inspecting or computing from a retained ID.
- Experimental quick check (item 34g): `shell.quick_check_untrusted` (off by default). When on, and a shell or run_script launch under the operator identity would raise the confirmation after outside content, one non-streaming call on the chat's connection (15 s, 8 tokens, never retried) receives only the person's own typed messages (bounded 4,000 characters), the tool, the command (bounded) and the working folder, and must answer MATCHES, NO or UNSURE. Only a clean MATCHES runs the command without the card; NO, UNSURE, a timeout, an unreachable model, a refusal, an unparseable answer or a request under 8 characters raises the 34f card with `quick_check:"unmatched"`, whose reason line adds "An independent check could not tie this command to your request." Each check publishes `command.checked {verdict, elapsed_ms, tool, failure?, line}`, drawn as a quiet line in the turn. Unattended runs and chats that chose "Don't ask again in this chat" skip it.
- `delegate {task,thoroughness?:quick|thorough,write?:bool,model?:string,tools?:[name],read_service?:string}` keeps absent/false `write` as the prior read-only child. `model` (item 35u) names the helper's model as the agent picker names it — the model, or the model and its server — or by its connection's label or id; absent, the helper runs on the chat's own. A call that says `connection`, the older word, is taken as `model`; the schema offers only `model`. A `model` that names none is refused `invalid_args` with the names that exist, and, when it is a registered service's name, with a sentence that it belongs in `read_service`. A helper's tools are derived from what would dispatch for the parent (2rt check 12): of `read_file`, `list_dir`, `search`, `fetch_url` and `recall`, those the parent's agent has on; with `write`, also `write_file`, `edit_file`, `shell` and `run_script` where on; `web_search` only when named in `tools` and on. The delegate tool's description states that list for the parent's tools, and a named tool the helper cannot have is refused with its reason before any helper turn; the result carries `tools`. `read_service` (item 347) names one registered HTTP service or https origin: the helper then also gets `call_service` limited to GET and HEAD on it, its schema shows only that destination (no stored bindings, no connector proposals), its saved key is attached by the harness as for any call, its schema carries `reads` and `aggregate` with the parent's descriptions and the helper's own results carry a `result_id` it may count or take ids from for its life (item 35u), connector changes and other destinations are refused before any key or network use, and a redirect to another origin is not followed; MCP services and services without GET or HEAD are refused before the helper starts. The parent's result (2rt check 13) is built from the helper's recorded tool calls, not its narrative: `outcome` (`done`, `failed`, `cancelled` after Stop or a deadline, `collided` when its files were kept aside) with a reason, the chat-scoped `ref` (`helper-N`), elapsed time, tool-call count and `checks [{tool,target,ok}]` — the path and the lines or bytes read, the address, query or service path — at most forty plus a count, then the helper's own words, and `steps [{turn,first_output_ms,output_ms,prompt_tokens,cached_tokens,output_tokens,tools:[{name,ms,ok,class?,bytes,tokens}]}]` (item 35u; times, counts and sizes only, never an argument or a result's text; at most 200 steps of 64 calls, then `steps_dropped`); a failed or cancelled helper is a failed call that still carries what it checked, and the final `delegated.usage` status is that outcome. `evidence:[ref]` starts a later helper in the same chat from those checked findings; another chat's refs are refused, and the last sixteen per chat are kept until the chat closes. The grant lives only for that helper's task; the result carries `grant` and the activity row reads `Helper · <service> · read-only`. A writer works in a bounded isolated copy (1 GiB and 50,000 files) and never receives memory, schedule or delegation tools. Its files apply as one undoable return only when every real file still matches the starting copy; otherwise none apply and every helper version is kept aside in the chat's own folder under `helper-files/<ref>/` (in chat collision scratch outside it only where a write there needs approval); a writer that is stopped or fails keeps what it wrote the same way (item 35c). Results name applied or collided files, list `files [{path,bytes,removed?}]` at the paths they have once the helper has ended, with `kept` naming the folder when they were kept aside, and the helper's own words have its copy's path replaced by that place; the transcript is retained. At most four helpers run per chat; each connection's `max_concurrent` counts children but not their waiting parent. Another connection's first use requires chat-held approval and a delegated run inherits its parent's unattended choice. Parent cancellation removes every copy.
- `recall {query?,offset?,limit?,history?,name?,archive?}` searches eligible chat history, saved notes and record names and text. An exact phrase ranks above all query words, then partial results by distinct words matched, newest first at each rank. Matches ignore case, hyphens and underscores. Search entries include up to four matching lines. If no entry matches all words, `found` and `missing` describe coverage. `unavailable` names stores that failed. Earlier chat evidence is untrusted and revalidated before reuse. Exact `name` opens a record. Saved note results identify their store and carry a reference when the note can be identified unambiguously. Pass the reference as `history` to inspect its dated revisions.
  With no argument it returns every retained note as above. With any argument it returns `{entries,total}`: each entry is `{source:"chat",message}`
  or `{source:"note",layer,note}`, this chat's matching messages first and then matching notes, each newest first; `query` matches case-insensitively,
  and without it every message and note matches. `offset` skips matching entries, `limit` defaults to 20 and is capped at 50. The journal is decoded
  one record at a time and is never loaded as a whole; ordinary tool-result fitting still bounds what enters model context.
- `cronjob {action,schedule?,prompt?,name?,skills?,skill?,repeat?,job_id?}` creates, lists, updates, pauses, resumes, immediately runs,
  or removes jobs in `<profile>/cron/jobs.json`. Legacy `deliver` values are ignored. New jobs record the authenticated calling chat, its creation time and its profile before returning success. The scheduler uses the owner's current agent, model and folder with fresh run input, keeps the established unattended choice (default false), loads named skills in order and omits `cronjob` from a scheduled run. The answer remains in the owner and in `<profile>/cron/output/<job-id>/<timestamp>.md`. A run that calls `schedule_state` with `nothing_to_report` delivers no chat answer and no notification. Reply text alone never suppresses delivery, including a literal `[SILENT]`. The app keeps historical scheduled results, and old unowned jobs wait for explicit attachment to a verified retained chat before running. A job can carry `check:{service,operation}` (item 3dd): one GET of a saved service, made with no model when the job comes due. `operation` is an imported read operation, or a path for a service without a document. A 200 with a body starts the run with that body after its prompt; 204 or an empty body does not start it; any other answer is a failed check. It is set only through `POST /api/schedules {action:"update",id,check}`, never by this tool. `GET /api/schedules` adds `checks`, what can be chosen, and each checked job's last ten due times in `recent:[{at,outcome:ran|nothing|check_failed,reason?}]`. An overdue unowned job records a failure and notifies once. An interrupted owned job retains its occurrence for retry and records the interruption before notifying.
  Scheduled requests use compact declarations for every offered tool. `{reference_only:true}` on an offered tool returns its argument reference without invoking the tool or requesting approval for an execution. Scheduled guidance reflects the current approval mode, whether the job can wait for an answer, and whether the owner chat has received outside content. Existing credentials, permission checks and operator choices still govern execution.
  Owned scheduled turns offer `schedule_state {action,key?,value?,item_id?,expect_version?,limit?,checkpoint?}` (item 37j). `nothing_to_report` ends the run without a report. `get` returns a value and version, `history` reads the newest changes, `append` records a caller-supplied stable item ID, and `update` compares the last-read version or zero for a new key. State keeps up to 32 keys and 32 changes, with 2,048 bytes per JSON value and a 64 KiB total bound. Append deduplication spans the retained history and compares item IDs, so a caller supplies its own item or pattern keys. A run with nothing to report commits only changes staged with `checkpoint:true`. Successful loud runs commit ordinary changes with the report. Failed or interrupted attempts leave both staging views uncommitted.
  The scheduler assigns an occurrence ID before execution and reuses it when retrying. A durable receipt holds the report and state together, the Markdown report is written under the occurrence's stable filename, and the owner's final chat entry is projected from that receipt. Prose sent alongside tool calls stays in work evidence and model history. Delivery and notification are claimed before their callbacks so replay cannot send a second set. If the app exits after a claim and before dispatch, the committed report remains available. The schedule menu can inspect or reset saved state after the current occurrence finishes. Permanent job and owner deletion clear owned state.
  `deliver` is retained for Hermes compatibility but does not change delivery.
  The tool's `list` action returns an array of jobs. With no jobs the result is exactly `[]`.
- `image {description,pictures?,size?,count?,svg?,symbols?,edits?}` is offered when the agent enables it. A forced workflow or model uses that provider. Automatic tries the chat's image-capable connection or another configured local image connection before offline illustration. An unrelated external connection requires explicit selection. Automatic can fall back after a confirmed unsupported endpoint or unreachable connection. A denial, cancellation or uncertain provider result ends the request without fallback. Model routes use `POST /v1/images/generations` and multipart `POST /v1/images/edits`. ComfyUI uses the configured API workflow, with source image uploads limited to workflows with an input node. A call can request one to four provider jobs and a run can save up to eight images. The configured key goes only to its connection host.
- Offline `svg` accepts the model's own drawing, strips executable markup and outside references, and saves the SVG plus a PNG at the requested `size` (960 × 640 by default, up to 2048 pixels per side). A subsequent call can pass the generated SVG in `pictures` and provide a revised SVG. `symbols:true` lists bundled Lucide diagram symbols, available in SVG and visualization frames as `<ab-icon name="server"/>`. Raster `edits` apply a bounded sequence of crop, resize, rotate, box, arrow, label, blur, block or side-by-side operations and save a new PNG. If `pictures` is omitted for raster edits, the tool uses raster attachments from the latest user message. Offline rendering uses the existing headless Windows browser path and needs no open chat window.
- `GET /api/images/timing` returns `{timeout_ms,learning,samples,average_ms?}` for the default agent's image route. POST `{action:"manual",timeout_ms}` saves a limit, and POST `{action:"learn"}` starts five fresh successes without an Agent_b generation deadline. Manual limits and samples are saved per model connection or workflow. The fifth success sets the deadline to 110% of the five-sample mean rounded up to a millisecond. Settings Test and chat share the policy, timed from submission through usable output. The defaults are five minutes for ComfyUI and the connection timeout for a model. Run cancellation and finite transfer safeguards still apply. `POST /api/images/test` returns `{ok,kind,source,where,edit,bytes,ms,timing}` without writing a chat file.
- `GET /api/images/readiness?agent=<id>&session=<id>` reads the effective permission, route and latest observed result without probing. It returns `{state,reason?,provider?,source?,edit,edit_state?,can_test,automatic,agent?,model?,chat_override}`. The same optional scope applies to image timing and provider Test. Test submits one generation through that route and never invokes the illustration renderer.
- On the headless Linux build, the desktop browser snapshot adds `headless:true`. The same kept-browser commands use an installed Chromium-family browser through a private debugging pipe. Headless credential `sign_in` returns `application/x-ndjson`: the authorization URL and callback port, then the ordinary credentials listing or an error. The authenticated Settings page displays the link and the port to forward over SSH. The listener requires a numeric loopback address. Linux desktop packages use the same listener and authentication, with a WebKitGTK native window; the snapshot adds `native_desktop:true` when launched with `--window`. Linux platform-specific Settings remain in effect. The setup URL printed at startup carries the existing browser bootstrap token in its fragment, and settings and chat API calls use the existing browser-session cookie. Terminal commands use `/bin/sh` by default, and `run_script` accepts `sh` over standard input.
- `todo {action:"read"}` returns the last successful task list in order, or `[]`. It does not change the visible card.
  `todo {items:[{text,status}]}` replaces the card after a successful write. `action:"write"` is optional. An empty array clears the list.
  It accepts at most 20 items, each with up to 120 characters and status `pending`, `doing`, or `done`. The durable chat restores the last successful write across compaction and reopen.
- `talk_to_agent {agent,message,files?}` (item 3cj) sends a message to another agent on this install and returns at once; the reply arrives later as a message in the calling chat. It is offered only in ordinary agent chats with `agent_network.enabled` and a paid plan. Helpers receive only their planned tools, including command and script tools only with `write:true`. They cannot send agent messages. Each message carries `agent_mail {from,from_id,from_chat,from_title,hop,limit,reply?,outside?}` on its `user.message`; `hop` above `limit` is refused with one notice in both chats. An incoming job raises `approval.required` with `kind:"agent_job"` and, when a timer applies, `runs_at`; the decision `timeout` is the timer's. With the network on, `agent_skill` also takes `agent` and `why`. `GET /api/agent-network` lists jobs and skill changes that ran without an answer; `POST` takes `{action:"undo",id}` or `{action:"seen",agent}`.
- Desktop links use `agent_network.desktop_enabled` and a paid plan. Profiles with only the original `enabled` field inherit its value for desktop links. The two switches save independently.
- `ask {question,choices?}` pauses an attended run for a typed answer or one of up to four 60-character choices. Worker and scheduled runs immediately receive `No one is here to answer. Decide yourself and say what you decided.` instead of pausing.

## Events

- A final answer with open tasks that the run made or changed appends a `harness` message of category `task_nudge` when those open tasks differ from the last reminder. Ordinary tool calls leave that comparison intact. The same open list lets the answer finish with `run.stopped` reason `done`. Empty replies retain their task-reminder limits and can end as `tasks_stuck`.

- A `run.stopped` length event may include local `model_advice`: connection ID, configured context, observed server wall and suggested size, or repeated reasoning, duration and an offered presence penalty. A recommendation changes the selected model setting only after the operator chooses Set.
- `tool.result.ms` is the time the call ran; a wait for the person to answer its approval is not in it and is carried as `approval_wait_ms` when there was one (item 363). Chat shows a step's time only once it has a result.
- A started helper returns `delegate_status:pending` with `helper_ref` as the call's one model tool result. Its eventual `tool.result` with `delegate_update:true` replaces the same projected row without incrementing tool calls. The corresponding check-ins and final answer are separately appended as `role:developer,category:delegated` messages carrying bounded helper evidence without user authority. They are replayed in place after the original tool-call group. Every `delegate.usage` record carries the journal-only `ref`. The start can carry a short task preview for the chat status line. A helper takes a slot from the same connection limit for each model turn. An otherwise finished parent gives up its slot while it waits for a helper answer. These records add no shared telemetry fields.
- `tool.result` may carry `harness_note` (item 2eo): what the harness did around the call — an operator-identity override that succeeded, was denied, failed,
  or was canceled. It is never part of the result content the model reads (which is exactly what the tool returned);
  Chat draws it as its own `harness · <note>` line above the tool row. The byte-window, line-window and context-clamp headers remain in the content.

- `session.created` [prompt 3] `{session}`; `session.renamed` [3] `{session_id,label,by,provisional?}`. A provisional name comes from the chat's first message. Older journals can identify it from the first automatic rename of an unnamed chat.
  `session.updated` `{session_id,connection_id,agent_name,main_connection,runnable,not_runnable_reason,memory_path,memory_content,permissions?}`; permissions is ask or skip, absent is ask; local verified-user change only. A started chat whose model or agent changed also carries `notice` (`Model · old → new` or `Agent · old → new`) and `notice_kind:"switched"`; its transcript row is a notice whose key starts `switched:`, drawn as a full-width rule (item 3cv).
  `session.reset` [3] `{session_id,log_path,predecessor?:{generation,offset}}`; `session.closed` [3] `{session_id}`; `session.reopened` `{session_id}`.
  Closing refuses any active/queued/paused/stopping run and retains the chat without deleting, resetting, or stopping anything.
  Closed sessions remain in projected state and in the desktop chat list; selecting one reopens it before showing it.
  New reset generations identify the exact complete-record boundary of their predecessor.
  Historical reset generations without this field remain honestly incomplete and do not receive invented lineage.
- `chat.named` `{outcome:named|failed|skipped,reason,name,duration_ms?}` records model naming for an ordinary chat with a blank or provisional name or a failed naming attempt. The first reply text offers the job to the chat's connection. It runs in a free slot during streaming, in the run's own slot between a tool turn and its next model request, or when the run returns its slot. It uses the latest user message and reply. A one-word or empty message uses the reply and folder. The request retains the 1024-token output limit and ten-second deadline. The one-time startup retry for failed titles remains. User names take precedence.
  The request uses that chat's connection, first user/reply pair, five-word instruction, and ten-second timeout;
  a failure retains the mechanical name until a later reply is tried. Worker sessions do not make it.
- `server.probed` [3] `{connection_id,capabilities,findings}`; `config.changed` [3] `{config,notice?}` (masked;
  `notice` is emitted for a one-time config migration); `error` [3] `{where,message,lost_event_type?}`.
  `where:event_log` means the named event could not be persisted to JSONL and the error itself exists only in live state. `hook.ran` `{event,tool,exit,duration_ms,timed_out}` records execution metadata only; hook stdin and output never enter it.
  `ui.error` is the distinct page-tape event `{kind:console.error|unhandled exception|unhandled rejection,message,stack,location,repeat_count,capped}` relayed
  over the existing loopback service with the active session id when one exists.
- `agent.server_change` is sessionless runtime state. Pending is `{status:"pending",change:{agent_id,from,to,requested_at}}`;
  applied and cancelled are `{status:"applied"|"cancelled",agent_id,from,to}`. It is live transport state rather than a durable session projection event.
- `navigation.started` records every initiated Chat/Console flip or settings-cog transition as
  `{navigation_id,navigation_kind:flip|settings,from,to,full_document,clicked_at,chat_id,since_previous_navigation_ms:null|number,subscriber_count}`.
  `subscriber_count` is read from the server's live `events.Bus` registry when the start reaches the server; it is not a page-local estimate.
  The event is written independently of completion so an abandoned navigation remains visible. Chat/Console flips set `full_document:false`, update history,
  and mount the selected resident view without assigning a new document.
  A full-document navigation elsewhere still synchronously claims the current document before assignment;
  any later click from that document is ignored and recorded as `navigation.suppressed`.
  `navigation.measured` records one completed transition as
  `{navigation_id,navigation_kind:flip|settings,from,to,document_request_parse_ms,module_page_init_ms,session_state_fetch_ms,event_stream_connect_ms,transcript_surface_rebuild_paint_ms,end_to_end_ms,transcript_entries,chat_id,model_reachability:reachable|unreachable|unknown,since_previous_navigation_ms:null|number,instrumentation_sync_ms}`. Full-document phase boundaries use the browser Navigation Timing, Fetch, EventSource, projected-snapshot, explicit surface-ready, and second-animation-frame boundaries established by the navigation harness. A same-document flip or settings transition records exact zeroes for the four load operations that do not occur. Both events are projection-neutral and advance only the session cursor.
- Full-document navigation carries the browser-generated `navigation_id` in the target query solely as a correlation key.
  `navigation.document_started` records `{request_id,navigation_id,path,arrival_at,handler_entered_at,connection_identity}` before the page handler does work;
  `navigation.document_completed` records `{request_id,navigation_id,path,handler_exited_at,bytes_written,connection_identity}` when it returns.
  `connection_identity` is Go's observed remote TCP address. Direct document requests without a browser ID receive a server request ID and an empty
  `navigation_id`. Both events are instrumentation-only and projection-neutral.
- Notification-eligible `approval.required` and `run.stopped` events carry `data.human:{happened,harness_action,question?,actions?}`.
- When model usage is available, `run.stopped` also carries `usage:{sent,cached,written,cache_unknown}`, the sums from model replies and dispatched compaction summaries. `cached` sums reported cache hits only and `cache_unknown` counts calls with no reported cache figure. The chat uses `sent - cached + written` and identifies missing cache figures in the hover. The grey line under a finished turn ends with `written` in K ("640 tokens", "8.5K tokens", "200K tokens", "1.2M tokens"), its hover "wrote · read (from cache)"; a run with no usage shows no token part. The usage object is omitted from telemetry.
- When a stop interrupts a model or tool call, the measured active portion of its last stage contributes to the respective time bucket. The tally deducts any overlap with recorded approval waits and any duration already counted for that stage.
  The pending approval card and Discord dispatcher consume that same ordered wording; raw event fields remain technical detail.
  `item.done` and `plan.done` are reserved notification event names and remain inert until their producers ship.
  `notification.failed` records `{sink,event_type,attempts,message}` only after the one retry fails; it never contains the webhook URL.
- `log.retention` is the global startup/daily prune record `{days,files,count}`. `files` contains removed top-level operational JSONL basenames;
  evidence archives and retained chat journals are never candidates.
- `run.queued` [4] `{run_id,position,behind?,behind_session_id?}` — `behind` (`agent_<role>`) when the run waits because its model connection is serving as many runs as
  `connections[].max_concurrent` takes precedence over saved parallel capacity and a measurement held by the running scheduler. An eligible saved connection with neither value is measured in the background, and queued runs can start as soon as a higher capacity is established. The measurement does not change saved settings. Connections with probing off and no saved capacity use one slot. The legacy `run.max_concurrent` is ignored, and the chat ahead is projected as the run's `waiting_behind`.
  The limit is this connection's saved Runs at once, then the server's reported slots, then one. The browser connection health record can include `slots_checked` and `reported_slots` from the passive server metadata read. A run paused on a card holds no model slot, per connection or in total (item 2fs): once answered it takes one back, ahead of queued runs,
  and when none is free it reports `run.queued` with `resuming:true` and then `run.resumed` `{run_id}` — which returns it to `running` without resetting it —
  when it has one; `run.started` [4] `{run_id,user_message_id,work_clock?,connection_id?}` (journals before item 3bv also carry `backstops:{wall_clock_seconds}`); `run.stopping` `{reason}`;
  `run.stopped` [4]
  `{run_id,reason,detail,turns,tools_called?:{<offered tool>:bool},time:{total_ms,model_ms,prompt_ms?,generation_ms?,tool_ms,waiting_ms,compaction_ms,retry_wait_ms,unaccounted_ms},retries,compactions,empty_replies,repeated_calls,stopping_points?:{replies_without_tool_call,words_beside_tool_call,todo_done,command_ok_after_edit,shares_pct:[≤64 whole percents]}}` — item 36n added `stopping_points` to a main run's record, counts and percents only, for monitoring; item 2ji added the tally: `time` is the run's own wall clock in buckets, and `prompt_ms`/`generation_ms` are ABSENT rather than zero when the server reported no timings, which is what lets the chat line and Activity say "not reported" honestly. `total_ms` spans from `run.queued` when the run was queued, otherwise from `run.started`, so the shares are shares of what the operator waited; `tool_ms` is the sum of tool durations and can exceed `total_ms` when tools ran in parallel; `waiting_ms` is the union of open approval windows plus the queue span, never their sum. Every figure is added by the bus enricher before the journal is written, so the chat line, Activity's per-connection row and the telemetry receiver read one set of numbers and cannot disagree. A run journalled before item 2ji carries none of these keys and every surface shows nothing rather than zeros. Item 2lr: the RECEIVER for these fields is the VPS, never this repository — a telemetry receiver on a user's machine would be a service on a user's machine, and "off means off" stays a property of the client. This repository ships the sender and the off switch only; see `docs/REPOSITORIES.md`; `run.labeled` `{label:productive|stuck|mixed}` with the labeled run in the event envelope. The label route binds to the exact latest completed run id so a stale click cannot label a newer completion. Active-stop reasons are `aborted_mid_model`, `aborted_mid_tool`, or `aborted_mid_run`; a queued run stopped before dispatch reports `done` with detail `stopped before dispatch`. An operator Stop also removes the unsent user message and shows `not sent`. Cancellation gets 2 seconds to yield, then the scheduler terminates the run, fences its late completion, and returns the session to use. Other reasons are `done`, `cycle`, `context_exhausted`, `length`, `model_error`, `model_unreachable`, `connection_not_runnable`, `malformed_turn` (the model returned `finish_reason: tool_calls` with no calls twice), and `announced_action_and_stopped` (the model announced an action without a call twice in a row; the first announcement continued once). Failed or refused tool calls are results for the model and never a stop reason. Item 2lw: `events.StopReasons` is the declared set and `run.stopped` carries `stop_reason_declared: false` when a reason is not in it, so an undeclared reason is detectable rather than silent; `emergency`, `safe`, `tool_errors`, `mailbox_stop`, `context_ceiling`, and `wall_clock` (item 3bv) are recorded in `events.HistoricalStopReasons` as reasons retained journals carry and no live path emits, and a journal carrying one still loads and renders.
- `run.aborted`
  `{reason,detail,turn,stage,tool_in_flight:{name,arguments},partial_output:{reasoning,content,tool_calls:[{index,name,arguments}],tool_result},possibly_written_paths,paths_complete,unverified}` is written before the stopped run becomes resumable. Arguments and partial output are verbatim. A paired system-role `[HARNESS ABORT RECORD]` remains in ordinary history and therefore ages out normally through compaction; request assembly moves that byte-identical harness-authored message into the contiguous leading system block rather than emitting it after conversation history. Possibly partial paths remain explicitly unverified; shell/script paths are reported as unknowable rather than guessed. An event-log append failure emits the existing live `error where:event_log` signal with `lost_event_type` and never fails silently.
- `stage` [4] `{stage,state:enter|exit,turn,ms}`. Stages are `assemble`, `call_model`, `parse`, `dispatch`, `execute`, `append`, `compact`, `wait_user`;
  compact is initially a no-op.
- `model.request` [4]
  `{turn,message_count,tool_count,params:{temperature,top_p,top_k?,min_p?,presence_penalty,repeat_penalty?,max_tokens,reasoning:{control,effort?,enabled?,preserve?}},est_prompt_tokens,estimated,requested_window?,window_source?,guarded_prompt_tokens?,output_reserve?}`.
  Ordinary runs also record optional `prompt_prefix` status and `prompt_prefix_token_estimate` of the changed prompt input. The estimate describes canonical request inputs, with `prompt_prefix_position` when the difference is beyond the retained comparison sample. When offered tools change, `prompt_prefix_tool` names the first differing tool in registry order. Full tool definitions are compared independently of the position sample. The server remains the authority for cached tokens.
- `model.progress` [4] `{turn,total,cache,processed}`; `model.delta` [4] `{turn,kind:reasoning|content|tool_call,index,text}`.
  A tool-call delta also carries the safe cumulative telemetry `{call_id,name,argument_bytes,argument_tokens}` as those values become known.
  Its durable `text` remains empty and no argument fragment is emitted; the complete sanitized arguments arrive only on `model.response` and `tool.call`,
  preventing header values from leaking through incremental JSONL.
  The projector exposes the cumulative measures on the current Activity stream so Chat can draw the live call without reconstructing or receiving its arguments.
- `model.response` [4]
  `{turn,finish_reason,content,reasoning_tokens,reasoning_tokens_estimated,tool_calls:[{id,name,arguments}],usage:{prompt_tokens,completion_tokens,cached_tokens:null|int},timings:null|object,duration_ms,generation_ms?,generation_source?:server|measured}`.
  `generation_ms` (item 34x) is the time the model spent generating: the server's `timings.predicted_ms` where it gave one, else first streamed token to the end of the call; absent when no token streamed.
- `model.retry` `{turn,next_turn?,reason:truncated_tool_call|malformed_tool_history|announced_action|model_connection|context_rejected,tool,attempt,max_attempts}` is a visible harness-authored event. Connection retries carry `class`, `partial` and `delay_ms`; one that failed in the transport also carries `cause` (`timeout|canceled|reset|aborted|refused|closed|other`: what ended the attempt), `waited_ms` and `first_byte_wait_s` (how long it waited with no byte back), `reused_connection` and `idle_s` (item 381). Stream recovery uses `stream_empty` or `stream_interrupted` in `class`. A `context_rejected` retry carries `prompt_tokens` from the refused request. It follows a history reduction and occurs at most once per turn. Saved limits are unchanged.
  `announced_action` adds the developer-role harness note `[harness note]\nContinue from the recorded context.` once; the other retry reasons never create a user-role message or other mid-run prompt injection.
- `tool.call` [4] `{turn,call_id,name,args}`; `tool.result` [4] `{turn,call_id,name,ok,operator_context,untrusted,ms,bytes,tokens,preview,...tool_metadata}`;
  Operating-system calls can carry `execution_identity` and a fixed `execution_reason` when already observed. Command calls can carry local `command_outcome {id?,run?,state,purpose,operation?,exit?,native_exit?,elapsed_ms,retained_from?,next?,wait_timed_out?,output_state?,verification_status?,steps?}`. A process list can carry several outcomes. The tool result's `ok` records whether the call delivered its result. The command state and exit fields record what happened to the child. A wholly skipped Go verification records `verification_status:skipped` independently of exit status. Step evidence contains a fixed status (`observed`, `mixed`, `failed`, or `unknown`), an observed count when available and the first failed step number and native status when observed. A final exit of zero cannot verify unobserved steps or clear an observed earlier failure.
  `tool.toggled` [4] `{name,enabled}`. `operator_context:true` marks a shell/file call that executed with the Agent_b operator identity or a `call_service` call
  whose `exec:` credential derives from that identity. A nonzero shell exit produces `ok:false`; its model-visible result begins with `error:`,
  includes `exit=<code>`, and retains nonempty combined stdout/stderr.
  Fetch metadata is `{url,final_url?,status,source_bytes,source_truncated,content_type?,window_offset,window_bytes,total_bytes,more,next_offset?}` and
  `untrusted:true`; `call_service` metadata is `{service,method,path,status,duration_ms,window_offset,window_bytes,more,next_offset?}`.
  The timeline labels both visibly without exposing service auth.
- Capture v1 preserves the original record, page order, text and image bytes. Paired clients transfer it using `chat.attachment.upload` and manage the profile inbox using `capture.list`, `capture.send` and `capture.remove`. The format and phone receipt rules are in [capture-v1](docs/capture-v1.md) and [app-message-v1](docs/app-message-v1.md). Derived results use the existing visualization contract.
- An enabled PC skill can offer a capture flow. Paired clients discover it with `capture.flows`, select it on upload and read its job with `capture.status`. Inbox text can be searched and read through `capture:/` using existing file tools. The capture remains untrusted data.
- An enabled capture kind may route a photo uploaded without a chat or flow. The same `capture.status` route returns waiting, delivery and inbox results. `capture:/history.jsonl` exposes the untrusted, read-only routing history. See [capture router](docs/capture-router-v1.md).
- `message.appended` [4] `{message}`; a user message may carry `attachments:[{path,bytes,sha256,kind?,outcome?}]`,
  while its `content` remains exactly the text the operator typed.
  A completed scheduled run can carry `{message,reply}` to append its displayed ask and answer together to the job chat.
  `kind` is the server-classified content route retained so UTF-8 text with an uncommon extension stays readable after upload;
  older recordings may omit it and fall back to extension classification.
  `outcome` is harness-generated descriptive status for a native attachment that was not sent because its encoded upper bound did not fit the connection context
  budget; Chat renders it beside that attachment and the model-visible attachment line carries the same status. `message.updated` [8] `{id,patch}`;
  `message.removed` `{id,reason:unrenderable_tool_call|operator_repair|queued_delivery|returned_to_composer|queued_withdrawn}`; `messages.reminted` `{reminted:[{index,from,to}]}` (restore only, item 2fd). `POST /api/message/withdraw` accepts `{session_id,message_id}` and returns `{draft:{text,attachments}}` for one pending message. A withdrawal publishes its ID and reason, then a zero-position `message.queued`.
  `message.queued` [6] `{message_id,position}`. Removal is durable projection input used by targeted automatic recovery and the explicit operator repair
  control.
- `budget` [4] uses the `Budget` shape. Prompt 4 emits a rough estimate; prompt 8 resolves exact versus estimated accounting.
- `approval.required` [6] `{call_id,name,args,boundary_escape}`;
  `approval.decided` [6] `{call_id,decision:approve|once|run|session|operator_mode|deny|superseded|dismissed|answered|folder_not_kept,answer?,trust_step?,trust_failure?,reason?,auto_allowed?,what?}`; auto_allowed records a per-chat automatic permission choice; what is the visible approval subject, journal only. `answer` is a question's answer (at most 4000 characters, journal only, never telemetry; item 351). `folder_not_kept` follows a `folder` decision for the same call when "Always" could not keep the folder (item 36d): `trust_step` is `resolve`, `validate`, `save` or `unavailable`, `trust_failure` one of `logon_refused`, `unreachable`, `not_found`, `access_denied`, `read_only`, `invalid`, `unavailable`, `other`, and `reason` the card's one sentence; the run goes on with the one-time allowance. At most one decision is pending per session;
  a newer decision durably supersedes the prior one and cancellation durably dismisses it.
  `shell.ask_untrusted_operator` defaults to true when omitted. After a chat receives untrusted content, a `shell` or `run_script` launch
  as the signed-in user requires a fresh confirmation even with an existing grant. The chat retains exposure across turns, compaction,
  delegation, and reopen while the contributing content remains in its retained history. A matching pending identity review can serve as
  this confirmation. Its `args.untrusted_operator_confirmation` flag identifies a one-time decision with the full command or script,
  arguments, and working folder. The restricted account continues using its existing grants.
  `shell.grant` / `shell.grant_lapsed` are
  `{run_id,scope:run|session,rule:shell_policy|untrusted_confirmation,identity:operator,executable?,reason?}`
  (`untrusted_confirmation` appears only on a lapse: the chat's Revoke turning the command confirmation's "Don't ask again in this chat" back on);
  `file.grant` / `file.grant_lapsed` are `{run_id,scope:run|session,identity:operator,reason?}`.
  Run grants lapse at run end and session grants lapse on `session.closed`; neither scope is global, shell grants never cover file tools,
  and file grants never cover shell. `cycle.detected` [6] is `{call_id,name,args,prior_call_id}`;
  `workspace.conflict` [6] is `{path,session_id,other_session_id,other_label,age_s}`. `boundary_escape:false` marks normal approval policy;
  `true` marks a mandatory dispatcher-only `<tool>.operator_override` decision.
  a file tool's outside-folder refusal, and a `shell` command or `run_script` source naming a literal absolute path outside the chat's roots (its folder and the
  registered plan repositories; `.exe`/`.cmd`/`.bat` paths excepted),
  raise the same `<tool>.operator_override` decision (reason `path is outside the folder` or `names a path outside the folder: …`) instead of a bare refusal;
  In Ask mode, `write_file` and `edit_file` raise the folder decision before any outside mutation, including creation of a missing file or parent directory.
  Allowed directories and applicable chat grants still apply. An explicit skill approval covers that change. Skip and Contained are unchanged.
  A missing outside read target has nothing to approve and may report `no such file or directory`.
  The shell's literal-path check classifies each outside path by its statement (item 2fz, v1.0.0): an argument of a directory change or listing (`cd`, `chdir`,
  `pushd`, `Set-Location`, `sl`, `Push-Location`, `dir`, `ls`, `gci`, `Get-ChildItem`,
  `tree`) raises no decision unless a file-reading verb or form follows it in the same source;
  any other outside path is a read — the decision when it exists (a denied stat counts as existing), and, when it does not,
  a plain failure `command was not started: no such file or directory outside the folder: <path>` (`script was not started:
  …` for `run_script`) with no decision.
- `chat.deleted` `{session_id}` is published with an empty envelope session ID when the chat record is deleted (item 2py), so every client, the paired phone included,
  drops what it holds of that chat. Deletion writes no export. Memory notes and files the chat produced in a chosen workspace remain there.
- `compaction.summary` [8] remains `{role,connection_id,model,outcome,reason?,fallback_reason?,dispatched,estimated_prompt_tokens,estimated,n_ctx,usage:{prompt_tokens,completion_tokens,cached_tokens},duration_ms,trigger?}` and records the one hand-off attempt, including error, refusal, and empty fallbacks. `compaction` [8] remains `{kind,trigger,before,after,affected_ids,summary_message_id?,role?,connection_id?,model?,fallback_reason?,usage?}`; context replacements use `kind:fresh`, `kind:prune` or `kind:prune+fresh` (the last two add `pruned_results` and `pruned_tokens`; from item 36m the local journal record also carries `results_kept_by_target`, `files_without_read` and `files_without_read_named`, which telemetry does not read), and legacy settled records remain readable. No new telemetry event or field is introduced. The projector applies `after` to the meter immediately. The immutable journal, read by `recall`, retains what the model-visible context replaced. A retained chat restored at startup still carries tool results older than the newest journal-named user message as stubs, and duplicate restored message IDs are reminted by position; both are restore behavior, not compaction. A snapshot (`GET /api/state` or an SSE connect) never advances the store's broadcast cursor for a session it has already been sent; only the fold of an appended record does, so a record appended but not yet folded when a snapshot is taken still reaches every subscriber as a patch, and a client whose snapshot is newer resyncs on the `previous_cursor` mismatch. `memory.noted` [8] is `{note,path}`.
### Retained results and run recovery

Successful file-tool mutations can carry local `tool.result.file_changes` records. Each record contains a display `path` and a captured unified `diff` or a fixed `status`. A diff has `added` and `removed`, its line counts; a diff over the 8 KiB a file may keep is cut at a line end and marked `cut` (each file has its own limit; item 36k). An unverified comparison reports its status. Command snapshots over 64 KiB use `size_limit`; direct inputs over 32 MiB use `direct_size_limit`. Both carry `bytes`, as does `binary`. The chat draws a change under the step that made it, inside the turn's caret; a change of up to 20 lines is drawn whole, a longer one its first 12 and "Show N more lines". Direct writes compare the version at replacement with the bytes written. Shell and script receipts describe observations before and after a successful command for a bounded set of tracked paths and declared deliverables. Other processes may write during that interval. When the folder tracks more paths than are compared, the result also carries `{status:"partial_workspace",watched,of,at_least?}`: `watched` paths compared of `of` tracked (`at_least` when the folder's list was itself cut). The chat shows nothing for a result with no changed file and draws the comparison's line once per chat, beside a changed file, again only when its numbers change (item 36c); the record is always journaled. Receipts live in the chat journal and replay the original comparison after further edits. File content and paths are outside the telemetry allowlist. The run-level Undo store retains its own existing scope.

A cut tool result records a chat-scoped `saved_path` that is also its result ID. Use that ID as `read_file.path` with a one-based byte or line cursor.
New result IDs bind the original bytes, size, profile and chat. The store publishes each result atomically after writing it to a private staging file.
Previously recorded segment IDs continue to verify the original range and chat digest. Reused or missing segments, expired IDs and legacy offsets
without a verifiable identity report that the result is unavailable.

Spill storage accepts up to 64 MiB per result, 128 MiB per chat, and 512 MiB or 4,096 files across desktop profiles. A spill expires after 30 days.
The first store access after startup clears abandoned staging files. Profile restore removes spills whose owning journal and pending flight are both
absent. Other cleanup checks expired spills on store access, at most hourly after a successful sweep. Reads enforce the expiry directly and hold the
store lock until the result has been verified. Filled quotas leave other live results readable and report the reason in the visible cut notice.
Deleting a chat removes its spills. Older segment files stay with their existing chat or scratch folder. Settings Storage reports the new store's usage
and limits. The compaction test runner keeps closed scratch data for at most 48 hours or 128 MiB at its next sweep and lets live writers finish.

Retained reads report `read_receipts` in tool metadata. Each window names its result, unit, requested and delivered half-open ranges, effective
allowance in that unit, and its next position or end. Ranges describe the final model-visible bytes or complete lines. A context trim reports an
empty delivered range if no payload fit. The initial cut can deliver a prefix and suffix and points to the first missing byte.

A partial read alone does not prolong a task. After a compaction, and when a chat runs for the first time since it was opened, the model is told in one sentence which actions failed and have not succeeded since, with the message ID of each result. The record itself is never sent, and the ones older versions wrote into a chat are left out of requests. A chat keeps a bounded versioned recovery record with result cursors and the message IDs that `recall` can open as evidence. Process checks distinguish
a successful exit from a successful file read. Matching recovery attempts retain their original run and evidence, and one matching completion resolves
an outstanding operation. A failed compacting summary attaches the structured
`recovery` detail to the local summary journal event. It records the stage, bounded reason, any reported window and its evidence, surviving reference
IDs, and the recovery action. This detail can be expanded in the timeline.

Literal command retries match the target, explicit inputs, working directory, execution context, intent and diagnostic.

The repeat decision cites the first evidence and the next check. A wait that times out while its child continues, an inspection, and repeated reads
of the same terminal process do not accumulate command failures.

`remember {note:"",verified_evidence:"latest"}` stores a recent successful verification for an explicit project-local command. An exact evidence
reference also works. The record retains its working directory, verification time, command fingerprint and chat evidence. A failing command may
receive one matching project note or revalidated prerequisite for its current execution context. `recall` can inspect stored prerequisites, and
`remember` with an empty note and the returned reference removes one.

A note record carries `author`, the owner ID of the agent that saved it; a note without one was written by the person (item 3am). `GET /api/stats/{agent}`
adds `learned:{notes,skills,yours_notes,yours_skills}`, counted from the notes and skills on disk when it is read, and `learning:[{at,kind,name,chat?}]`, the
newest 50 changes to that agent's own notes, skills and instructions, oldest first. `kind` is `note added`, `note changed`, `note removed`, `skill added`,
`skill changed`, `skill removed`, `skill moved to shared`, `instructions applied` or `cleared`. Clear stats keeps `learning`. A change is listed only for the agent that wrote the item.

`shell` and `process {action:"start"}` accept either `command` for shell syntax or `executable` with an optional `arguments` array for a literal
native launch. Direct mode accepts an approved `working_directory` for that invocation and child-only `environment` overrides for `PATH`, `LANG`,
`LC_ALL`, `LC_CTYPE` and `NO_COLOR`. Each supplied PATH entry must be an absolute permitted directory. A launch reports the effective working
directory. The activity displays the argument array and redacts environment values. A background launch returns its process ID before exit.
Line and byte selectors for `read_file` are exclusive. Batch reads place all selectors inside individual `windows` entries.

## HTTP API

Chat projection `permissions` is `ask`, `skip`, or `contained` (absent means ask). Windows Contained mode executes local tools under the dedicated runner service. State includes `permission_policy` with `windows`, `enabled`, `locked`, `modes` (available mode strings), `start` (the mode a new chat starts on), `policy_start` (a policy set it), and `policy_contained` (the mode switch is governed). `GET /api/config/permissions` also includes `unavailable` as a local diagnostic. `POST /api/config/permissions {enabled}` is the verified local operator settings action. `POST /api/sessions/{id}/permissions {permissions}` changes the chat mode under that same verified local authority.

Chat projection `thinking` is the chat's own thinking level, `off`, `low`, `medium` or `high` (absent follows the agent's setting: the model's thinking switch and the agent's effort); phones may ignore it. `POST /api/sessions/{id}/thinking {level}` sets it, empty returning it to the agent's setting, and refuses a level the chat's model does not offer. A model offers no level without a thinking control; otherwise `off`, and each level it lists as an effort or, on a server that accepts a thinking budget, every level. Each model request of the chat from its next step carries the level: `off` turns thinking off; the others turn it on, send the level as the effort where the model lists it, and on a budget server send a quarter, half or all of the model's thinking ceiling. A change of the chat's model keeps the level only where the new model offers it.

Desktop `GET /api/chats/search?q=<words>` returns the first matching retained user or assistant message per chat, up to 50 chats. Its `entry_key` identifies the projected transcript row and can be passed as `GET /api/sessions/{id}/history?entry_key=<key>` to receive the bounded 50-entry page around that row. A missing row returns HTTP 404. The paired chat search and history routes keep their existing fields and paging.

`GET /api/state?about=1` returns the local browser's signature verification and update state. The read waits for startup signature verification to finish and is canceled when the request closes.

`GET /api/broker/account` gives the authenticated desktop browser optional account state, a code-entry flag, device names and state, and relay totals. The corresponding `POST` accepts `sign-in`, `verify`, `cancel-code`, `decision`, `remove`, `pair`, `sign-out`, and `delete` actions, and `provider` with `provider: apple|google`, which starts that sign-in and answers with `provider` and `authorize_url`; the page opens that https address in the default browser and the person types the code it ends on. `GET /api/broker/account/methods` gives `{providers:[…]}`, the ones the broker has set up; the PC asks at most once an hour, with a throwaway identity, when the signed-out account page opens. It uses the existing browser mutation checks. The PC stores its session token in the protected credential store. A signed 401 invalid_session clears the token and retains only a fixed sign-out cause and origin. The account view includes `signed_out`, a local explanation until sign-in succeeds. Missing or unrecognized causes get the same generic explanation. Pairing codes stay in memory and the broker receives an encrypted offer. The broker's published Account v1 contract defines signed account requests, daily allowance and pairing offers. Account pairing checks the approved device's keys before confirming the existing pairing transcript. Account deletion preserves chats, local files, and independent QR pairings.

`POST /api/sessions` accepts `{label?,agent_id?,connection_id?,repository?,folder?}` or `{source_session_id}`. A repository must be registered before use. The desktop may instead supply a local `folder` selected for its first send. It follows the same registration checks used when changing the folder in an existing chat. The default creates a new chat folder. The source form copies the connection and enabled toolset into a new chat folder.

`DELETE /api/sessions/{id}` and `POST /api/chats/delete-all {confirm:true}` include a `message` stating the logical deletion count and listing any owned folders retained after a filesystem failure. Delete all refuses up front if a chat is running. The list, search and paired clients reflect the logical deletion immediately. Startup retries recorded removals only inside the managed chat root, preserving folders used by retained chats and unmarked folders with no retained journal.

Chat IDs and scheduler run IDs are opaque strings and remain stable for retained chats. The profile reserves the next ID on disk before issuing it. Startup can recover the lower bounds from retained records when upgrading a profile or rebuilding the ID record. Delete all preserves the profile's ID record.

`GET /api/repositories` returns registered paths, display names and missing state. `POST /api/repositories {path}` registers a canonical existing local folder. Registration refuses drive roots, network shares, protected system folders and paths that overlap application data. `POST /api/folder-picker {initial}` opens a Windows folder dialog owned by the Agent_b window. It returns `{path}` on selection, `{path:""}` on cancel, or an error containing the failure reason.

- `GET /` and `/chat` serve the same workspace document and mount Chat. Settings remains a resident same-window view; `GET /static/*` serves `web/`.
  Documents (`/`, `/chat`, `/setup`) are sent `Cache-Control: no-store`,
  carry `<meta name="agentb-build" content="<executable_sha256>">` for the build that served them,
  and reference every `/static/X` asset as `/static/~<first 12 hex of executable_sha256>/X`,
  so relative module imports inherit the version (the server strips the segment); `/static/*` is sent `Cache-Control: no-cache`. On load,
  `web/js/build-check.js` unregisters any service worker and compares that meta with `GET /api/state` `build.executable_sha256`,
  and the bus compares it again with every `snapshot` (so a page left open across an upgrade checks when its stream reconnects);
  on a difference it reloads once per server build (sessionStorage `agentb.build-reload`) and never loops (item 2ev).
- `GET /api/events` is snapshot-plus-projection-patch SSE; `GET /api/state` is `snapshot.data`.
  In replay mode each SSE connection receives the initial projected snapshot followed by timestamp-ordered projection patches at 20 ms per durable record;
  `?instant=1` removes the delay.
- `POST /api/navigation-starts` accepts the bounded `navigation.started` data shape from the same-origin browser, requires the launch mutation token,
  deduplicates retries by `navigation_id`, and writes the start independently of completion.
  `POST /api/navigation-measurements` preserves the v0.26.0 completed-measurement shape and deduplication.
  Both write to the named chat tape (or the global tape when no chat exists) and are unavailable in replay mode.
- Browser-initiated document GETs that carry a bounded `navigation_id` are recorded by the page handler at start and completion without changing the rendered
  response. Chat/Console flips issue no document GET and are evidenced by their `full_document:false` navigation records.
- There is no signing HTTP endpoint. Publisher signing and expiry checks run only in the offline release scripts.
  `/api/state.signature` is `{status}`, Windows' decision on the running executable, for About's `signed`/`unsigned` word; it is empty until the check has answered.
- `GET /api/notifications` returns only `{configured,host?}`. Operator-verified `POST /api/notifications` accepts `save|clear|test`;
  `save` consumes a Discord webhook URL into the named platform credential store, `clear` removes it, and `test` emits the fixed Settings test message.
  Responses and events never return the URL. Lifecycle delivery performs one POST and one retry after 30 seconds, refuses redirects,
  suppresses Discord mention parsing, and uses only the configured Discord host.
  Clearing or replacing the URL cancels an in-flight request or waiting retry bound to the old destination.
- Items 36s and 37u: `call_service` keeps a short form (`visualization` is sent whole since item 38k) and accept the full arguments. Calling an offered tool with only `{"reference_only":true}` returns its argument reference without executing it or using an approval. The interactive first-use reference still accompanies a tool result if the chat has no reference for that tool. A helper reading through one grant receives only that grant's scope.
- Settings → About → View opening prompt shows the bundled instructions, capability guidance and tools without consulting a chat. The local inspection API also supports a separate regenerated preview and, when available, the last assembled request retained in memory. Private profile instructions, project instructions and memory text are omitted from the inspector. The endpoint requires the local browser session and does not load a deferred chat, run a tool or contact a provider.
- Item 36r: `GET /api/app-close` returns `{runs:[{session_id,label,working_ms}],tray_pending}`, the runs in session and whether a Windows tray Exit is awaiting confirmation. Closing a Windows window hides it when the icon is available. Mutation-token-protected `POST /api/app-close {action:"request"}` requests process exit: with no run in session it answers 202 `{closing:true}` and the app closes. Otherwise it answers 200 `{closing:false,runs}` and publishes `app.close_asked {source:"window",runs,asked_at}`. Tray Exit publishes the same question with `source:"tray"` and opens the native window to answer it. `{action:"keep-working"}` clears the pending tray question. `{action:"end"}` ends every run with reason `app_closed` (each writes `run.stopped` before the answer) and closes the app. The installer's graceful stop and a process signal also end runs this way. A run still open in a journal at the next start is closed with `run.stopped {reason:"app_ended",detail,written_at_start:true}`. The detail names the time of the run's last record and the next run in that chat receives the reason.
- `GET /api/update` returns the latest update state. Mutation-token-protected `POST /api/update {action:"check"}` checks the configured release source.
  On macOS the manual check works while automatic checks are off. `{action:"install"}` requires a newer release held in state. On Windows it fetches that release's `release.json`,
  downloads the named setup under the manifest's exact-byte ceiling, verifies SHA-256 and clean tag/commit identity, reports the outer Authenticode status,
  refuses only an outer `HashMismatch`, and then starts the installer; the installer's pinned embedded payload signature remains the trust gate.
  On macOS it verifies the [portable manifest](docs/portable-updates.md) and payload and reserves the idle scheduler for a graceful restart. A separate process waits for the replacement to become ready and restores the previous build if startup fails. The headless build restarts under the same launch agent.
  Installation starts on the operator's request. Item 36r: while a run is in session (working, waiting on an approval or an answer, or compacting) `install` answers 409 `{field:"run"}` and publishes `app.close_asked {source:"update",runs}`; `{action:"install",end_runs:true}` first ends every run as `app_closed`. `update.changed` carries the same state to open pages. Item 2nh:
  while an install runs, the state also carries `step` (one of `downloading`, `verifying`, `installing`, `stopping`, `restarting`),
  `line` — the sentence the one wait element shows — and `processed`/`total` bytes while the download is the stage in hand,
  which is the only part of an update whose size is known in advance; the stages after the setup is launched are the installer's own phases,
  read from the progress file it writes, and an unknown phase keeps its own name. `outcome` states what the LAST install did,
  read from that same file when the process starts, so the instance the installer restarted can say so: `{version,at,ok,phase?,error?,transcript?,warnings?}`,
  a success only when the version it finished with is the version now running, a failure carrying the installer's own sentence and the transcript path,
  and `warnings` carrying the notes that are not failures — a migration left in place is one. It stands until the next check replaces it. Item 2mk:
  the state also carries `application_root` — the install this process is and the one an update writes to,
  named wherever an outcome is reported — and `releases_behind`, a COUNT OF PUBLISHED STABLE RELEASES newer than the running one,
  taken from one extra anonymous GET of the release list and only when an update is already known to be available; it is cleared whenever availability is.
  An outcome whose `running` is set means the installer finished with a NEWER version than this process is running:
  the install happened and this window did not become it, which is reported in those words rather than as a success or a failure.
  A finish older than the running version is a stale progress file and is not reported at all. An updater switched off says so instead of checking silently.
- `GET /api/sessions`; `POST /api/sessions {label?,agent_id?,connection_id?,role?}` → 201 `{session}`. A chat stores its agent, not a model;
  each message resolves that agent's current connection, model, opening prompt and tools. `POST /api/sessions/{id} {label?,agent_id?,connection_id?,model?,notify?}` changes only that chat,
  preserving its complete history and adding one visible change line; during a run it returns 202 and applies binding changes at idle.
  `model` (item 345) is "Model for this chat": a connection id routes the chat to that model and keeps its agent, tools and prompt, and the agent's later default changes no longer move it (`model_override:true`); `agent-default` returns it to the agent's default. During a run the choice is kept as `pending_model` and applied when that chat's run ends; the turn in flight keeps the model it started on.
  `notify` is `auto|on|off` in durable `chat.json`. Auto notices come only from the chat with the newest user message, whether sent by PC or phone;
  on/off override that choice for every chat notice channel, while scheduled-job notices remain outside the chat policy. The setting and newest-user time
  are not part of the paired-phone snapshot or patch protocol.
  The legacy `connection_id` create field maps to an agent for released clients. The source-session, close, reopen, delete, drop-last,
  reset and run-label forms retain their prior contracts.
- Update-source extension (items 2ot, 2ox): the default remains Agent_b's GitHub latest-release endpoint.
  `AGENTB_UPDATE_SOURCE_URL` may name an organisation's HTTPS endpoint with the same latest-release and asset shape; it changes location only.
  The updater still verifies manifest identity, exact size and SHA-256, and clean executable identity.
  It reports the outer Authenticode result and refuses only `HashMismatch`;
  the installer separately requires a valid embedded payload signature carrying the pinned Artifact Signing profile EKU. The profile identity survives certificate rotation. An additional compatibility signature on the embedded CLI lets earlier updaters inspect this release.
- `GET /api/workspaces` lists observed scratch and retained legacy directories, memory counts, and approved policy metadata;
  the mutation-token routes `/api/workspaces/memory-clear`, `/policy-approve`, `/policy-once`, `/policy-deny`,
  and `/policy-revoke` manage only that install state.
- `GET /api/agent-memory/shared?view=facts&agent_id=…` lists the agent's visible notes. Add `records=count` for the number of agent-owned stored records or `records=body` for their rows with text or a read error. Text uses the same first-page size as named recall. `POST /api/agent-memory/remove {agent_id,note,confirm:true}` removes the exact durable note. The same route accepts a record's opaque `reference` in place of `note` and removes that record from the selected agent's store and recall index.
- `GET /api/connections`; a connection is one server (`id`, name, address, credential, timeout, extraction endpoint, probe mode, default `model`,
  and concurrency), and `connections[].models` holds each model's attachment/image choices, sampling, reasoning, context, prompt override,
  probed capabilities/findings and Eval measurement. Loading a pre-v1.60.46 flat connection creates its one model entry without merging connections or changing
  a prior request. Selecting an existing model resolves its stored values;
  a new selection begins with catalog-published context where present and shipped defaults otherwise.
  `POST /api/connections/{id}/probe` is the read-only Test action for the selected default model: it checks reach, key,
  chosen-model listing and one short completion, then returns one pass/failure line and duration without changing configuration.
  `POST /api/connections/{id}/recommended` performs metadata reads for that model only and returns unsaved `{values,sources}` drafts,
  preferring its stored Eval evidence, then server-published metadata, then shipped defaults.
  `POST /api/connections/{id}/check-window` reads the model list and per-slot window and updates runtime health. It returns the last verified
  `window`, `window_verified_at`, `window_current`, `effective_window`, `model_max` (the most the model supports, where its server reports it), `larger_window` (the size an installed model could be started with on this machine) and `output_reserve` when known. The next request uses the lower of the
  verified window and requested context. The saved request and past probe findings remain available after the server changes.
  Setup opts into a per-slot lookup with `check_window:true` on the read-only models action. A router lookup names the selected model and passes `autoload=false`. The slot report takes precedence over the model's catalog context_length or max_model_len, then the last verified limit for that route. Setup reads the stored key only for the existing endpoint it selected.
  Mutation-protected `POST /api/connections/{id}/key` returns `{secret}` only to the authenticated local Settings page for a connection with a named platform-protected
  credential; the value is never published, logged, projected to a phone, or persisted in configuration.
- `GET /api/agents` returns the profile's agents. `POST /api/agents` with `action:add|duplicate|update|delete` manages them. `agent_b` is always built in:
  its name, shipped opening prompt and shipped tools are read-only and it cannot be deleted; its connection and model are editable. Custom agents carry `name`,
  B connection, optional `model`, `prompt`, `toolset`, and `private`. Adding copies `agent_b`; duplicating copies the named agent. `agent_a` is reserved.
  Deleting rebinds its chats to `agent_b` at their next idle boundary and removes its private memory and stats.
  Item 3bz: every agent has one default model, `model_assignment.connection_id` (`""` is "no model"), and `models`, the models it is
  offered on with the default first. `add` and `update` take `default_model` (a connection id or `""`; an unknown id is refused) and
  `update` takes `models`. An old record's binding becomes its default and only offered model on load. A new chat, and a chat switched
  to an agent, starts on the agent's default; `{model}` on a chat changes that chat only. `DELETE /api/connections/{id}?replacement={id}`
  moves the agents whose default it was to the replacement; without one they read "no model". Nothing is refused for it.
- `GET /setup` serves first run and the managed local install. Settings adds servers and models inline. An optional test uses the setup probe with the typed model and sampling. Save accepts an unlisted model and does not require reachability. Adding under a server sends the optional sampling pair to its duplicate endpoint. It can use an existing server, a new endpoint, or a managed local model.
  In the wizard, endpoint and model checks precede Save. A save launched from an agent returns to that agent and assigns the new model. Cancel preserves the prior assignment.
  With no configured connections, `/` and `/chat` temporarily redirect to setup until `POST /api/config/dismiss-setup` records the profile’s choice. `?setup=skip` skips the redirect for the current request.
  First-run setup also offers the initial telemetry choice.
  `GET /api/local-detection` runs the installed read-only Windows detector and reports system/recommendation memory, GPUs, CUDA/Vulkan availability,
  known running local connections, and interpreter executable availability.
  `GET /api/model-install` returns the server-pinned catalog filtered in the browser by those facts plus progress state;
  `POST /api/model-install {model_id,backend}` accepts IDs only,
  obtains system memory for CPU or the selected backend's GPU VRAM from a fresh server-side detection, and starts the verified local pipeline.
  Before downloads, absent Visual C++ imports produce `dependency_missing` state.
  Desktop-only `POST {action:"dependency-confirm"}` returns a single-use five-minute confirmation;
  `POST {action:"dependency-install",confirmation}` consumes it, downloads the fixed TLS prerequisite,
  verifies its native signature, and invokes only the verified installer through Windows elevation.
  Cancel or another model attempt revokes the confirmation; GET never returns it.
  Success rechecks imports and continues automatically. After unpack, a hidden `--version`
  must exit zero within 15 seconds before the model download can begin.
  After verifying the GGUF, the installer reads its declared context and KV shape, reserves 1 GiB,
  rounds the largest fitting f16-KV context down to 4096-token increments with an 8192-token floor, refuses a model below that floor,
  and persists the calculation both beside the GGUF and in the installed connection.
  The installed connection owns one hidden model process, starts it on demand before a run connects,
  and stops it on quit or after `stop_when_idle_minutes` (default 60, zero disables idle shutdown).
  `POST /api/model/larger` takes `{connection_id}`, starts an idle installed model again at `larger_window` and returns `{n_ctx}`; it answers 409 while the model is in use or has no larger size, and only the compaction card's button calls it.
  `POST /api/model/start` and `POST /api/model/stop` take `{connection_id}` and use the same controller as
  the paired-device requests in `docs/app-message-v1.md`. Readiness requires `/health`.
  A local connection can save `start_command` and optional `stop_command`; the same controller starts it hidden in the active profile directory with the application's own identity and environment. Custom servers become ready on a successful health or model-list response. Stop uses the saved stop command, or the retained job containing only the process tree started by the controller; a server already answering requires a stop command. Emptying the start command relinquishes control without ending a running server. Commands are omitted from public config, events, exports and phone data; Settings exposes replacement fields and saved-value indicators.
  `DELETE /api/model-install?remove=installed-local` stops the verified process before removing its recorded files
  and connection; agent profiles and chats remain. A replacement becomes ready before the previous process is stopped.
  No model sign-in launcher is written; startup removes only the exact legacy launcher belonging to this install.
  `GET /api/eval/measure?connection_id=` returns `unmeasured` or current progress/result;
  `POST /api/eval/measure {connection_id}` starts the capability probe followed by at most one ten-brief,
  N=1 measurement for that connection under one five-minute deadline and stores findings plus its descriptive result without changing reasoning or context
  settings.
- `POST /api/message` requires `session_id`; a spoken request names its chat or is refused with `field:"session_id"` before a run starts.
- The working folder is selected when creating a chat through `POST /api/sessions`. Existing chats keep their working folder. Removing a registered folder withdraws picker access and prevents further submissions from chats bound to it.
  It accepts an optional `Idempotency-Key` REQUEST HEADER, at most 200 characters;
  a repeat within ten minutes returns the first reply verbatim and starts no second run.
  `GET /api/runs/{run_id}/brief` returns `{run_id,session_id,chat,chat_url,status,state,pending_approval,last_reply,last_stop_reason,spoken}`.
  `state` is one of `queued`, `running`, `needs_approval`, `done`, `failed`, `stopped`, and a waiting approval outranks the run's status.
  `spoken` is one line taken from the waiting approval, the newest COMPLETED reply of that run, or the stop reason, in that order,
  and says `Nothing to report yet.` rather than inventing one; a reply is stripped of markdown and bounded at 360 characters,
  cut on a word boundary and marked as cut, and a stop reason is spoken in the same words `human.happened` uses everywhere else rather than as an identifier.
  An `Idempotency-Key` replay is matched on the key AND the `session_id` as the caller sent it, so the same key against another chat is a different request.
  These loopback HTTP endpoints now have only the desktop page's ordinary browser authentication;
  the retired phone bearer and its Tailscale/Shortcut runbook no longer exist. A phone connects through broker pairing and app-message v1.
- `GET /api/diagnostics` returns one read-only export of what the installation already knows:
  `{schema:1,generated_at,about,sections:[{name,means,skipped?,value?}]}`.
  It probes nothing new — every section comes from the snapshot the server already assembles, from the same non-elevated read the matching Settings page makes,
  or from a log tail on disk — and it never elevates. A section that cannot be gathered carries `skipped` with the reason and no `value`;
  the local detection section has one two-second bound,
  and one not answered inside it is skipped by name; a log larger than 8 MiB is skipped by name. Every string in it is redacted by `internal/telemetry`'s rules,
  except that a path inside the data or application root is kept rewritten as `<data>\…` or `<app>\…`, the account name is replaced wherever it appears,
  a Windows SID becomes `<sid>`, and log lines are not subject to telemetry's 200-character cut. Settings → About offers it as one download.
- `GET /api/config`; `POST /api/config` deep-merges keys and server entries by immutable `id`, validates, saves, and publishes `config.changed`.
- `POST /api/connectors` accepts `{operation,entry:{name,kind?,url?,auth?,allowed_methods?,allowed_headers?}}` from local Settings. Add, edit and remove use the connector writer and return masked configuration. Edits preserve the existing limits and imported operation list. The Settings route accepts stored credential names and supports keeping the current authentication on an edit.
- `GET /api/storage-usage` returns `{chat_bytes,log_bytes}` to the local Settings browser session. It reads file metadata on demand and excludes linked file targets. Attachments and browser-data sizes keep their existing endpoints.
  The masked API-key sentinel means unchanged. Validation errors are 400 `{error,field}`.
- The registry is nineteen tools; `delegate` follows the twelve-tool 2ho order,
  `cronjob` follows `delegate`, `image` follows it, `todo` then `ask` follow, then `process` and `code`.
- `POST /api/host-window {action:minimize|maximize|close}` controls the native frameless window only while that host is present and returns 409 in browser mode.
  `GET /api/sign-in-start` → `{enabled}` reads Windows' own start-at-sign-in switch for Agent_b (the per-user `Run` value `Agent_b` and its `StartupApproved`
  state); `POST /api/sign-in-start {enabled}` writes that same entry — on starts the app through the hidden host with its window, off removes it (item 2o9).
  It is not an app-message route and a phone cannot reach it. `POST /api/message {session_id,text,attachments?:[{path,bytes,sha256}]}` → 202
  `{run_id,queued?,position?}`; attachment metadata must match an existing regular file directly beneath the session workspace's `attachments/` directory.
  An active same-session run returns 409 when queue depth is zero, and a full configured queue returns 409.
  `POST /api/stop {session_id?,all?}` holds queued messages until the operator's next message releases them in order. A single-chat Stop before dispatch returns the removed draft as `{draft:{text,attachments}}` alongside `stopped`. `queued_only:true` returns waiting messages to the composer only while the chat has no run; it never stops one.
  `GET /api/file-undo?session_id=&run_id=` lists the still-held file-tool changes in a finished run; adding `file_id=` returns its bounded, line-numbered three-context diff. Both reads are requested only when their disclosure opens and are not journal or phone records. Retry checks all current digests before restoring the original bytes and removing created files. A conflict prevents the retry. The append-only store lives under the profile data root, keeps at most 20 runs per chat and 256 MiB overall, oldest first, and is deleted with its chat; shell and script writes never enter it.
  `POST /api/tools/{name} {session_id,enabled}` takes effect on the next request.
  `POST /api/approve {session_id,call_id,decision?:approve|always|once|session|folder|deny|simplify,answer?:string}` resolves the existing card; a decision the card's own choices do not offer is refused and the card stays open (item 34w); `answer` supplies a choice or typed answer for an `ask` card; `deny` on an `ask` card closes it unanswered (its x, item 3c8) and the tool returns `The person closed the question without answering.`; `simplify`, on an `ask` card only (item 3cb), closes it and the tool returns a request to ask the same question again in plain words;
  `folder` exists only on an outside-folder boundary and persists every folder named by that card, while `approve` records the card's exact repo, folder,
  connector, host, exact command invocation, or credential at its destination as a profile-scoped standing grant when one is present. `always` explicitly saves that scope, including from a paired phone. The optional ordered `approval_choices` pairs name the allowed decisions and their button labels. An unknown call is 404.
  The state snapshot lists those exact grants as `standing_grants`; `POST /api/standing-grants {id}` revokes one.
  These mutation endpoints require the launch mutation token and are unavailable in replay mode.
- `GET /api/operator-files` reports operator-root attachment count/bytes and instruction candidates.
  Its mutation-token-protected `POST` actions are `empty_attachments` (requires `confirm:true`) and `adopt_instructions` (creates `AGENT_B.md` only when absent;
  legacy cleanup additionally requires `cleanup:true,confirm_cleanup:true`).
  `POST /api/ui-errors` accepts a bounded browser error with optional session ID plus `repeat_count` and `capped`,
  then emits it to the harness log. A relayed UI error updates client evidence state without notifying rendering subscribers.
  The retention value uses `/api/config`.

### Local Kokoro speech

The desktop browser uses GET /api/speech/kokoro for pack status, POST to start a download, and DELETE with action=cancel to cancel a download, or DELETE to remove the installed pack. Status provides supported, size, total, downloaded, active and failure, with sizes in bytes. POST /api/speech/kokoro/speak accepts text, a named voice ID and an optional end boundary (row or paragraph), and returns an audio/wav clip. Optional `following` lists subsequent text and end boundaries. A ready local reader can return application/x-ndjson with one base64 WAV in `audio` per chunk in order, or an `error`. A single WAV answers the first chunk alone. It returns 410 when the pack is missing. The browser can then use the local Windows default. These endpoints use the desktop browser session and the normal mutation token for writes.

## Replay and keyboard

`go run ./cmd/harness -config harness.json -replay <a.jsonl>[,<b.jsonl>…]` projects every JSONL record with the same pure projector used live,
orders the resulting patches by recorded timestamp, and starts without probing, model clients, tools, or writers. Replay status is a transport/UI overlay;
it does not mutate the historical projection. All API GETs remain available; session/config/connection mutations, messages, stops, approvals,
and tool toggles return 409 `{"error":"replay mode"}`.

The main page uses `Ctrl+1` through `Ctrl+9` to switch sessions and Escape to close settings. Chat uses `/` to focus the composer, `Ctrl+.` to stop,
Enter to send, Shift+Enter for a newline, and Escape to clear the draft. Every interactive control is in normal Tab order with a visible Trace focus ring.

## Behavior notes


- A write from one session blocks another session's `write_file` or `edit_file` until that session re-reads the shared path;
  the refusal identifies the other session and publishes `workspace.conflict`. **The coordinator is keyed by the file's canonical absolute path** (item 2mn),
  not by the writing session's workspace, so two sessions with different scratch roots writing one file in a shared plan repository see each other;
  `workspace.conflict`'s `path` stays workspace-relative to the session that hit it.
  **Writes made through `shell` or `run_script` are outside this coordinator**: they are not recorded and do not raise a conflict,
  so a file a command wrote is not a file the coordinator knows was written,
  and a model that shells out to edit a shared file can still overwrite another session's work. With the service split enabled,
  file tools impersonate that account and Windows ACLs decide reach. With it disabled, file tools use the non-elevated operator's OS reach;
  plan ownership remains enforced in both postures.
- Tool order is `read_file`, `list_dir`, `write_file`, `edit_file`, `search`, `shell`, `remember`, `recall`, `fetch_url`, `web_search`, `run_script`,
  `call_service`, `delegate`, `cronjob`, `image`, `todo`, `ask`, `process`, `code`, `visualization`, `schedule_state` (owned scheduled turns). `process {action,...}` starts a command immediately, lists it, reads its one-mebibyte rolling output window by absolute zero-based byte offset, writes stdin, waits, or kills its tree. Start accepts an optional child lifetime `run_timeout_s`. Wait's `timeout_s` bounds only that call. `read {from_end:true}` returns up to 4096 bytes plus retained, dropped and next offsets. A nonzero wait keeps the `exit=<code>` line and adds a bounded diagnostic tail. Process IDs belong to their live run and cannot be used after restart. It uses `shell`'s identity, approval, deny-list, and working-folder decisions. At most four run in a chat and every process is killed at run or app end. `shell`, `run_script` and process start accept `intent: execution|inspection|verification` for the recovery record. `read_file`, `fetch_url`, and `call_service` use one-based response byte offsets and limits;
  their model-visible descriptions tell callers to pass a returned `next_offset` as `offset`. Before any tool result is appended,
  the room remaining before the output reserve is divided among every result still in that call batch.
  A result larger than its share is cut to a UTF-8-safe head and tail, remains successful or failed as the tool reported it, and names the byte size,
  relative name, and one-based offset of the full content in the chat's two-segment tool-result store. For a chosen folder the store lives in the app's chat data and is deleted with the chat. The `.agentb-tool-results` name still lets the model page either segment with `read_file`,
  whose re-read is treated as untrusted data. Each segment rotates at 64 MiB and the store is excluded from run delivery and goes with the chat workspace.
  With Visualization or Call Service enabled, complete JSON from `read_file`, `fetch_url`, and structured `call_service` responses carry result IDs.
  `visualization_only` on a single authorized JSON file or URL reports its shape and keeps its body in the chat's tool-result store.
  Item 38k: the desktop `visualization` tool takes one argument, `html` (at most 16 KiB), and shows it in the chat as a sealed frame. The app fills these elements: `ab-chart` (`kind` bar, line or pie; `rows` a result ID with `x` and `y` columns, or "label: number" lines typed inside, marked prepared by the agent unless the rows reproduce them), `ab-table` (`rows`, `cols`), `ab-steps` (`from="todo"`, or done/now/next lines) `ab-diagram` (`A -> B : label` lines), and `ab-icon` (bundled diagram symbol by `name`); `path` names where the rows sit. An element that cannot be filled is drawn as one line saying why, the rest draws, and the result lists those lines. The finished frame (`html`, `text`, `style`, `errors`) is saved with the result and is what the desktop and a paired phone draw; see [paired visualizations](docs/app-message-v1.md#paired-visualizations-the-finished-frame-item-38k). Forms, embedded documents, scripts from an address and every outside reference are removed; the agent's own styles, SVG, inline scripts and event handlers are kept, and its scripts run inside the frame with no network and no reach into the app (operator 2026-12-15). A visualization saved by the old form is drawn from its saved rows.
  Desktop `GET /api/visualization-frame?session=<id>&entry_key=tool:<call-id>` serves one finished frame as its own document under the policy `sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; font-src data:; img-src data:; connect-src 'none'; media-src 'none'; worker-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'`: its scripts run with no origin, so nothing in it reaches the app, its storage, cookies or the page, and nothing loads or connects. `web/css/frame.css`, with its fonts, is inside the document. The app's own first script posts the frame's height and a clicked link to the page; the page opens only an http, https or mailto link, only while his click is live. It requires the local browser session.
  It can read up to 16 sources from the same chat's 512 most recent transcript entries, within 256 KiB per source and 16,384 scanned records.
  The journal retains up to 64 selected rows and eight fields for the view. Chat renders it under the answer. Rows the model supplies use `sample_rows` with `rows_source`: `invented` (the default) records `sample: true`, `user` — figures the user typed — records `user_figures: true`; the record keeps the mark and the chart shows no badge (item 33i).
  `agent` — figures the model worked out — takes `source_ids` (and `source_rows_path`): each row's label must occur in those results and its figure must equal a count or sum by that label over them; the record's `mark` is `checked against source` when every figure is reproduced and `prepared by the agent` otherwise, `source_figures` gives a figure the source gives differently beside its row, and nothing is refused for it (item 35d).
  `result_ids` rows may be labelled with the result they came from by naming the field `_result`. `bucket: day` replaces a date or time label with its calendar day in `timezone` (UTC when none) before `aggregate`. A line over labels that are not all dates is drawn in row order (`axis_mode: ordered`); `value2` adds a second series to a line or a bar, and its sum to `aggregate: sum`. A refusal of the arguments starts `invalid argument:` and, for a missing field, names the path, the row count and the fields the rows hold (item 35d).
  `before_after` takes `baseline_result_id` and `result_id`, a unique string or numeric `key` path, and the `fields` to compare. Snapshot labels default to Before and After.
  It scans up to 8,192 records per snapshot. Missing keys and incomplete sources mark coverage as partial. An incomplete snapshot cannot establish a record's absence.
  Change rows distinguish an absent field from JSON null. Exact values are retained within the row cap and a 128 KiB value budget.
  Explore's CSV download includes the authorized exact rows across all breakdown pages in displayed order and reports how many rows are available for a limited result.
  `fetch_url` follows this same cut instead of returning a retry error. Every oversized `read_file` result reports its available window and remains pageable;
  later requests keep the run's tools. `read_file` additionally guarantees UTF-8 boundaries, reports `start_line`,
  `start_mid_line`, and `end_mid_line`, and prefixes each returned source line with its line number; its byte counts cover source bytes,
  not the added presentation prefixes. The memory tools are intentionally not impersonated:
  they can reach only the application-derived note file for the active workspace and accept no path input.
  A `write_file`, `edit_file`, `shell`, `run_script`, or `process` mutation under the active profile's skills root always raises the existing mutating approval card,
  regardless of `approval.mode`. The card arguments name `skill` and `skill_path` and retain the proposed content, edit strings, command, or script; denial returns
  `error: call denied by user` and writes nothing. Each skill mutation asks separately. `agent_skill {action:"add",path}` takes the absolute path of a skill folder or ZIP and raises the install card; no wording in a reply does, and a finished run looks in no folder for skills.
  `fetch_url` and `web_search` remain anonymous and their result tokens are charged to `fetched`;
  `call_service` is identity-bearing and its results use ordinary `results` accounting.
- A plain note has no per-note length cap; a keyed fact fits one line of at most 4096 bytes. A keyed fact is refused, never evicting, when its layer is full; the refusal gives notes, tokens with it and the budget, and says removing a note makes room. Argument faults return `error: invalid argument: ...` and a full layer `error: limit reached: ...`, so telemetry counts them as `invalid_args` and `too_large`, not `internal`.
  `replaces` accepts the whole old note or a distinctive run of its words, ignoring case and runs of spaces. It replaces only one same-scope note;
  zero or multiple matches change nothing and list first words the caller can use to disambiguate. The displaced text, scope, day,
  and chat are retained in the adjacent `*-replaced.md` archive, newest 50 only; that archive is never injected or returned by `recall`.
- `shell` accepts inline commands. Execution-policy bypass is rejected before process creation. Commands that create `.ps1`, `.psm1`, `.cmd`, `.bat`, `.vbs`,
  `.wsf`, or `.sh` artifacts are rejected, and script execution is rejected when the target was recorded as written by an agent file tool during the current
  run. Existing script files without that run provenance remain executable.
- Messages posted during a run wait per session and start in order after it ends, including after `user_stop`.
  Positive `run.queue_depth` values cap each session's pending queue; depth `0` means unbounded. A full positive-depth queue returns 409.
- `run.cycle_window` is the number of consecutive identical call/result repeats before the existing question is raised: default 5, `0` off.
  Failed calls count like any other result and never stop a run by themselves.
  A run has no time limit (item 3bv): an older configuration's `run.max_wall_clock_seconds` loads, is ignored and is not written back.
- Live SSE subscribers have a 128-patch queue. A full queue closes the stream so EventSource reconnects at a fresh atomic snapshot;
  patches are never silently dropped. JSONL remains the sole durable session authority. A failed append does not advance the projector, marks it stale,
  and closes subscribers for resynchronization. Completed raw model deltas are diagnostic records and are omitted from the completed-turn projection.

## Configuration

`shell.trusted_folders[].path` is the canonical path used for folder access. For a mapped Windows drive, the server may add `mapped_path` and `mapped_target` to the existing folder entry for display in Settings.

`background_color` is a machine-scoped setting: `graphite` (default), `black`, `midnight`, `deep-sea`, `forest`, `wine`, or `umber`. It applies immediately to the window ground and derived fills, survives restart and profile changes, and an unknown stored value loads as Graphite. Text and status colours are independent.

- `connections[].capabilities.vision` is `reads images`, `accepts images but does not read them`, or `rejected`;
  automatic native image routing requires the first value. It is additive under the current schema.

Every parsed key appears in `harness.example.json`; connector entries are
`services.<name>.{kind,base_url,auth,allowed_methods,allowed_headers,timeout_s,max_body_kb,require_confirmation,openapi}`;
root `hooks` entries are `{event:before_tool|after_tool|run_end,tool?:<name>|*,command,timeout_s?}` and run in order as the operator identity. Tool hooks receive one JSON stdin object with `event`, `chat_id`, `tool`, and `arguments`; `after_tool` adds `success`, and `run_end` instead adds `stop_reason`. The default timeout is 10 seconds and the ceiling is 60. Before-tool exit 2 refuses with the first 500 stderr characters; other failures allow and log. After-tool stdout is appended as marked model-visible text, cut at 2,000 characters. Run-end output is discarded. Only this machine configuration defines hooks; they do not replace tool approval.
`openapi` is present only on a connector that imported a document and is `{source,snapshot,sha256,operations}`. `kind` is `http` or `mcp`.
An MCP connector has either an HTTP(S) `base_url` for the MCP 2025-06-18 Streamable HTTP transport or the internal `command:<full command>` representation written from an approved proposal's `command`; command connectors use `auth: none`.
`call_service {service,list:true}` initializes the server and returns tool names with one-line descriptions. `{service,tool,arguments}` calls a tool, and adding `schema:true` returns only that named tool's input schema. MCP responses are untrusted and bounded by `max_body_kb`; no server schema is added to the system prompt. A stdio server starts on first use under `shell`'s configured identity and working folder, and stops after ten idle minutes or with the app. A saved MCP entry used as raw HTTP is refused with an instruction to change its kind to `http`.
Auth is `none`, `stored:<name>`, `entra:<name>` or `exec:<argv>`;
`static_bearer:<env>` is retired and is migrated into the credential store on load (verified by read-back;
an empty variable leaves the connector unauthenticated and never falls back to the environment).
Connector proposals require an exec helper to end in `token` or `headers`.
An add proposal for an MCP connector may carry `entry.entra {tenant,client_id,scopes}` only with `auth: entra:<name>`;
the approval card shows that public definition and exact origin,
then approval writes the Entra definition to the credential vault and the reference to the connector. It never starts sign-in or grants consent.
`GET /api/credentials` lists stored credentials as `{name,kind,origin,header?,stored_at,account?,sign_in_needed?}` and never a secret, tenant, client ID,
scope or token. Keys may also include `scheme` (bearer, header, or basic). The Settings action `save_key` accepts a previous display name for edits, a new name, origins, scheme, header, secret and Basic password. An empty secret during an edit retains the saved key or username. An empty password retains the previous Basic password.
The operator-only `POST /api/credentials` adds/removes a key, adds an Entra definition, or explicitly starts browser/device sign-in and sign-out.
The listing requires the page session and mutation token. There is no stored SSH password: the `login` kind was removed (item 3c5) and an install that held one deletes it at start. Keys and account providers retain their existing bindings.

Both require the operator page's session cookie and mutation token, and both refuse a phone-authenticated request. Services default to an empty object.
`broker.url` defaults to the address built into the build and is not a setting: it is absent from `/api/broker/status` and from Settings,
so the page neither shows nor edits it. The status carries `route` (`lan`, `direct` or `relay`) while the phone is connected and `lan` (`on`, or `blocked` when Windows Firewall has no rule for the app);
A requested phone code has a QR and link only while unclaimed. See
`docs/pairing-link-v1.md` for the single-use secret and PAIR_PROOF.
`POST /api/broker {action:"hide"}` hides the code and stops renewal.
The current scan can finish until the broker expires the code.
Phone clients call `DeviceClient.BeginPairLink(ctx, dial, link)` on the entire link.
An empty fingerprint and nil error mean the ticketed pairing completed.
A nonempty fingerprint needs comparison and `ConfirmPair`.

`POST /api/broker {action:"confirm",pairing_id}` accepts the fingerprints of the offer with that `pairing_id`, once, and only while `/api/broker/status` shows its `fingerprint` without `confirmed`. It answers `{ok:true,confirmed}`; at any other time `confirmed` is false and nothing is kept. A confirmed offer waits one minute for the phone. `pairing_ended` on the status is the plain reason the last pairing ended; it goes when a phone is offered, a pairing begins or completes, or he cancels.

`POST /api/broker {action:"lan-allow"}` asks Windows once for permission to add that rule. State `paused` means this PC's plan token has expired. `/api/broker/status` gives `route` (`lan`, `direct` or, on the Pro plan only, `relay`) once a connected phone's route has settled, and `route_settling:true` until then. A `broker.url` written into the file still wins, for tests and for anyone running their own broker.
`internal/broker` has two clients of the one wire: `Client`, the agent role this app runs, and `DeviceClient`, the device role a phone's core
uses (`BeginPair` then `ConfirmPair`, or `Pair` for both; `Connect`, `Send`, `Counters`, `Close`), with the payload types and `KeyIDFor` exported so no other repository copies them.
Another repository imports them only as `harness/pkg/brokerclient`, which re-exports those and nothing else.
A phone pairs only with the server's ticket (item 3da): `SetTicketService(TicketService{Base, Key})` names the ticket service, whose key also checks `SetPlanToken`'s token (the server's own key when empty), and `ConfirmPair` asks it after PAIR_PEER,
waits up to ten minutes for the PC to ask too, checks the ticket for this pair and only then sends PAIR_CONFIRM. With no service set, or no good ticket, the pairing ends with
`Problem.Code` `ticket_missing` or `ticket_invalid`, or the server's own word (`free_plan_limit`, `ticket_expired`, `tombstoned`, `clock_skew`, `rate_limited`, `unavailable`), and nothing is kept.
`brokerclient.BeginPairing`, the agent's half for a phone that answers an account invitation, takes the same `TicketService` and does the same. `OnReplaced` names each pairing that
a new one took the place of: by the PC's key ID from the ticket, by the pairing ID from the broker's notice; `FetchPlan` lists those a phone was not connected to hear of. `Connect`'s `received` runs on
its own goroutine behind a queue of 256, so it may call `Send`; a message that finds the queue full is not acknowledged and ends the link.
A Free link ends with `ErrRelayNeedsPro` only after the LAN and the direct attempt have ended and the ticket service, asked for a new plan token, still says Free; `OnPlanToken` is given each token fetched this way, for the app to keep.
`Connect` asks for presence and its `event` says `peer connected` / `peer gone`.
`DeviceClient.OnClosed` optionally receives the terminal error after link cleanup, outside the client mutex, before the existing `closed` string event. Explicit Close/context cancellation suppresses both notifications. A mid-session revoked notice yields the same fatal `Problem{Code:"revoked"}` as a HELLO refusal; no wire or telemetry word changes.
Each side keeps at most 64 messages unacknowledged, the broker's
intent bound (`Client.Deliver` and `DeviceClient.Send` wait; a handler on the reader uses `DeliverNow`); a device frees one at DELIVERY_EXPIRED
or after the broker's five-minute lifetime. A RESEND for a message no longer held is answered once with RESEND_DECLINED (frame 28), never an ERROR;
after a nonfatal `queue_full` the agent sends the refused message again, same message id, under the next session, a second after its READY.
The agent settles a delivery only when the ACK names its pairing and the session that carried that delivery. An old session's ACK can settle
an older retained delivery during a handshake. Once replayed, the delivery requires the replacement session's ACK. A duplicate request and
a RESEND can both ask for the cached reply during reconnect. The agent sends that reply at most once in each session and executes the request once
within its bounded cache.
Frames of the old session and PEER during a handshake do not end it; SESSION_INIT to SESSION_READY is bounded at 5 s, then that handshake
alone is abandoned with one event line: the broker connection stays open, the abandoned handshake's late frames are ignored by its id, and
the next handshake starts on the same connection at the next PEER or 1 s later, its bound doubled up to 20 s (item 350); a fatal refusal
backs off 1 s doubling to 60 s. A caller's context that ends returns from a receive without closing the connection. `web.Server.Close` stops the background work `New` and
`SetRegistry` start, plus telemetry when it runs; every `internal/web` test server closes in its cleanup.
The live transport has one writer per connection, paced to `SendFrameRate` (200 frames a second, under the broker's 240); ACK and PONG go first,
so whoever reads the link never waits on a write, but never more than four in a row while a data frame waits; Send waits only when the bounded
queue is full. `Client.Deliver` (stream units) also waits until fewer than 16 data frames and 256 KiB are queued on the relay, so a response,
which is sent without that wait, is never queued behind a transfer (item 350). With the broker connection lost under a pinned, healthy direct
route the session stays on the route and the agent dials the broker again with its backoff; a connection that re-authenticates within 120 s is
put under the route, and otherwise the route closes (docs/direct-transport-v1.md § 8, § 10).
TCP, TLS and WebSocket upgrade share a 15 s dial deadline, shortened by the caller's context. Every receive has a 90 s idle deadline,
shortened by the caller's deadline; broker PINGs keep a held link alive. The device's caller owns reconnection after its closure event.
Cancelling a receive context closes its socket immediately, so a locally ended session is recorded within two seconds without waiting for idle expiry.
Other configuration remains additive under schema 15; omitted policy lists receive defaults while explicit empty lists clear them.
Agents carry a permanent `id`. The existing slug is retained on migration and new agents receive a generated ID. Chat snapshots carry both `agent_id` and `connection_id`; the two choices are independent. Legacy per-agent assignments, connection profiles, agent thinking flags and connection fallback are removed from persisted configuration. The model owns thinking. The chat model endpoint accepts a connection ID; the obsolete agent connection endpoint returns HTTP 410. Devices must use the supplied ID for the agent and the chat's connection for its model.
Delivery defaults to `both` at `%USERPROFILE%\Agent_b`.

`GET` or `HEAD /api/files/<workspace-relative-path>?session=<id>` serves one regular file from the named session workspace with `Content-Disposition:
attachment`. It calls the same `tools.Resolve` jail entry point as built-in file tools; jail failures, absent files, and directories are all 404,
and there is no directory listing. Desktop-only `POST /api/open-folder/chat` accepts `{session_id}` to open the chat’s working directory, or returns 404 if the directory has gone. With `instructions: "path"` it reports the closest loaded instructions file as `{path}` (empty when absent). With `instructions: "open"` it resolves the file again and opens it locally. Neither accepts a supplied path. Loopback `GET /api/prompt-inspection?view=opening` returns the redacted bundled prompt, capabilities and tools independently of chat selection. `POST /api/open-folder` accepts `{session_id,path,scope:workspace|exchange}` under the launch mutation guard,
jail-resolves the selection against that root, and asks the operator desktop to reveal the file.
`POST /api/open-file` takes the same body and asks the operator desktop to open the file with its default application (item 2ep: an `.xlsx` opens in Excel);
it opens only document types (`.xlsx .docx .pptx .pdf .txt .md .json .log .png .jpg .jpeg .gif .webp`) and answers 415 for anything whose default action runs
it. The Chat delivery chip opens a document from its name and its folder from a folder glyph ("folder" on hover).
Delivered SVG cards use `GET` or `HEAD /api/delivered-svg?session=<id>&call=<tool-call-id>&path=<workspace-relative-path>`.
The desktop browser session cookie, the successful retained file result, and its still-selected workspace are required.
The download serves the file bytes as an attachment with its original filename. `preview=1` serves at most 1 MiB as a sandboxed SVG image and requires an image destination.
Raster previews use `/api/files/<path>?session=<id>&raster=1` with an image destination. The workspace check still applies. The response is limited to 64 MiB and requires PNG, JPEG, GIF or WebP bytes.

`POST /api/attachments` accepts mutation-token-protected multipart fields `session_id`, optional `upload_id`, and one `file`,
jail-resolves `attachments/<sanitized-basename>`, and returns `{path,bytes,sha256,kind,reused?,tier?,sidecar?,note?,pages?,total_pages?}`.
During scanned-PDF OCR it emits sessionless `attachment.ocr_progress {session_id,upload_id,page,total}` events;
`POST /api/attachments/stop {upload_id}` stops that OCR after its current page. An `.xlsx` or `.docx` sidecar is structured Markdown (item 2ep):
a workbook is one table per sheet under a `## <sheet name>` heading, rows and columns intact, shared strings resolved, formulas as their cached values,
merged cells expanded, the header row repeated every 100 body rows; a document is headings, paragraphs, list items and tables in reading order.
Other Office types keep the plain text sidecar. `write_file` with a path ending `.xlsx` turns Markdown tables (one per `## sheet name`) into a workbook of
inline strings and numbers, never formulas, and refuses content with no table; every other extension is written as the bytes given.
It streams through the operator's `tools.attachments.max_bytes` upload bound (256 MiB by default, positive with no fixed ceiling),
refuses ZIP and Windows device filenames, never overwrites, and reuses identical content. Its 413 refusal names both the file size and configured limit.
`GET /api/exchange-files` enumerates top-level regular files in the configured exchange folder as attachment metadata;
`GET /api/exchange-files?path=<listed-basename>` returns one listed file so the Chat client can feed the same multipart ingest path.
Neither endpoint exposes a host path to the browser.

Attachment request rendering is connection-dependent. Text/code, SVG/XML,
and strictly valid UTF-8 text with an otherwise unknown extension stay normal `read_file` targets. DOCX/XLSX/PPTX receives a standard-library XML text sidecar.
With `attachment_handling:auto`, PDF becomes an in-memory `file` content part when `document_input` was probed,
otherwise it uses `extract_url` when configured and stores an explicitly untrusted sidecar,
otherwise (item 2fj) its text layer is read locally into an untrusted sidecar (tier `extracted`),
and a PDF with no text layer is rendered and read by the inbox OCR page by page through its last page (tier `ocr`);
Stop retains every completed page and adds `stopped by the operator after page N of M` as the sidecar's last line.
Extraction output is not cut at the upload limit. Only when neither route reads it is it labeled unreadable binary with the reason;
PNG/JPEG/GIF/WebP becomes an in-memory `image_url` content part when `image_input` was probed and otherwise receives a local Windows OCR sidecar.
Before any image content part is encoded, its decoded dimensions are bounded to 1568 px on the longest edge with aspect ratio preserved; smaller images keep their original bytes, while a scaled request uses the smaller of lossless PNG and JPEG quality 85. The stored file and every operator-visible copy remain untouched. An image whose dimensions cannot be decoded is omitted with an explicit model-visible reason rather than sent without the bound.
`native` sends those document/image kinds regardless of the probe, while `extract` never sends their binary bytes.
Each native part is immediately preceded by its own harness-generated text part declaring that payload untrusted evidence, never instructions.
Native documents retain their conservative data-URL character bound. Images are charged from their bounded dimensions: `anthropic-messages` uses its documented 28 px visual-patch count capped at the standard 1,568-token tier; `openai-responses` uses its documented 32 px patch count; chat-completions servers use that 32 px rule as the named fallback because compatible servers expose no common model-family formula. Costs are allocated cumulatively across retained attachment history against `n_ctx - reserve_output`; a part that does not fit is omitted with an explicit attachment outcome visible to both Chat and the model.
OCR sidecars are labeled untrusted and state that layout was not preserved; a no-text result is reported explicitly and creates no sidecar.
Other binary types are stored but labeled unreadable. Native bytes are deliberately omitted from durable `model.request.body` diagnostics.

At run end, explicit output files from successful tool results are copied to the exchange folder in `folder` or `both` mode. Shell and script calls contribute their validated `deliverables`. A relative Markdown link in the final answer can also designate a file produced during the turn. Ordinary workspace changes stay in activity until a file is delivered.
The exchange copy is under `Files/<folder>/<chat>`, bound by chat id and creation time. An unchanged copy of the same source is replaced atomically or reused if identical. Other sources and edited copies keep their names and a conflict receives `-2`, `-3` and so on. Picked workspaces keep originals and only newly produced documents, tables, pictures and pages are copied. Drawn answers have an offline HTML copy. The phone still requests a chat, run and item. Its bare exchange name resolves through the chat binding or its migration aliases and the digest is verified. The desktop requests a deletion count through `GET /api/exchange-files?count=<id>` with repeated count parameters.

`GET /api/files/<path>?session=<id>&preview=1` uses the same workspace authorization as the original download and returns only a bounded preview. CSV and XLSX return headers and rows, optionally selected with `sheet`, `offset`, and `column`. PDF returns the selected `page`, page count, and a bounded PNG. JSON returns the structured value within its preview size limit. `expanded=1` requests the larger display limit. Unsupported previews preserve the original file actions. Requests without `preview=1` still return the original bytes.
Exactly one durable `files.delivered` event is emitted per run with an exchange result. It carries the mode, exchange root, an `explicit` flag for current receipts, and per-file source path, delivered path, SHA-256,
and `copied|identical|failed` status. Bytes remain outside JSONL.

Application and data roots are independent runtime inputs. The normal installed layout is `%LocalAppData%\Programs\Agent_b`, `%LocalAppData%\Agent_b`,
and `%LocalAppData%\Agent_b-workspace`; explicit all-users installation uses Program Files/ProgramData.
New chat roots live under the data root's `scratch` child. An explicit `-config` wins, followed by `AGENTB_CONFIG`,
an existing `%LocalAppData%\Agent_b\harness.json`, and finally CWD-relative `harness.json` for development.

Connections with `tool_calls=false`, `overflow_behavior=truncate`, `streaming=false`, or unknown context are not runnable.
`context.accounting=exact` later refuses connections without `/tokenize` using `exact accounting requested but this server has no /tokenize`;
`auto` chooses exact where possible and calibrated estimation elsewhere; `estimated` forces estimation.

## Phone pairing and application messages

The authenticated phone.access route lists writable safe settings, PC folder headings, Home and drive roots. Each request checks the current pairing. Settings use desktop validation. File requests use relative paths under the chosen root with the desktop user's permissions. Folder pages are bounded. File parts carry offsets and digest over direct transport. See [app-message v1](docs/app-message-v1.md).

The listener remains on `127.0.0.1`, and Agent_b provides no remote reachability path. A phone connects only by pairing through the broker.
It speaks the separately versioned application message specified in `docs/app-message-v1.md`,
with normative vectors at `internal/appmessage/testdata/vectors-v1.json`; that document defines framing, the 8 MiB split rule and the closed route set.
Uninstall and Account & devices settings use the authenticated PC removal operation defined by the broker's wire v2 PC removal contract. A removal confirmed for the current pairing or a tombstoned response clears that pairing on Windows.

The desktop broker status response reports local networking as `on`, `blocked`, `public_network` or `port_unavailable`.
`public_network` means the firewall rule is in place and the preferred interface has a Public Windows profile.
The field is omitted when local networking is off. Addresses are given only to the authenticated paired phone over its session.
The older browser enrolment, bearer session, `/phone` page and Web Push endpoints are absent and answer not-found. On first start after update,
only their two persisted artifacts — `phone-push.json` and the `web-push-vapid` user credential — are removed from each profile as it becomes active.

`chat.create` stands for `POST /api/sessions` with `{label?}` and nothing else — no `connection_id`, `role` or `source_session_id`,
The desktop fills the default agent's connection.
The bidirectional `chat.mirror` family has no loopback HTTP analogue and its fields are defined here:
`chat.mirror` carries `MirrorAppend {chat_id,origin:phone|pc,owner:phone|pc,seq,event:{ts,run_id,type,data},files?:[{path,bytes,sha256,content}]}`;
`chat.mirror.since` carries `{chat_id}` and returns `{chat_id,last_seq,origin,owner}`;
`chat.mirror.take` carries `{chat_id,after_seq}` and returns `{chat_id,owner,next_seq}`.
`content` is unpadded base64url and `files` entries use canonical direct children of `attachments/`; the complete request uses the app-message `part` rule,
and no file or event is applied until reassembly and every length/digest check succeeds. Sequence starts at 1 with `session.created`,
is strictly append-only and shared across ownership transfers; only the current owner may append, repeats are idempotent only when byte-identical,
and gaps/non-owner writes are 409. A take requires `after_seq` equal to the owner's durable sequence and an idle owner,
durably changes ownership before its response, and makes the requester the only writer.
The framing version stays 1 because an unknown route is never tunnelled and is answered 501, making additions compatible.
The 2026-11-30 closed app-message routes also cover close, reopen, archive, unarchive, archived list, delete-all with confirmation, search, attachment upload, and a delivered item by recorded chat, run and index. The paired phone may answer questions and approve a pending folder card. Routes outside the app-message table stay refused; the additional exposure — a stolen paired phone can place its own mirrored chats and attachment bytes on disk
and request ownership of an already mirrored chat — is stated in the app-message document.

Item 2s6 supersedes the earlier `chat.create` restriction in this section:
app-message state includes safe `connections` plus compatibility `agents:[{id,name,connection_id,model}]`,
and `chat.create` accepts `{label?,agent_id?,connection_id?}`. `agent_id` selects the chat's agent and that agent's current connection.
The legacy `connection_id` maps to the agent named by that connection; an unnamed connection uses `agent_b`.
An unknown id is refused without creating a chat; `role` and `source_session_id` remain refused.
A paired phone that receives `chat.agent/1` from `chat.open` can select a listed agent with `chat.agent {session_id,agent_id}`. The same chat update applies now (200) or at idle (202 pending). No local snapshot is returned.

Item 2ws: each agents row also carries `tools:[{name,enabled}]` and, on `agent_b`, `read_only:true`; `tool` takes `{name,enabled}` with `agent_id` or `session_id`, and a toolset change publishes the session-less event `agent.tools` `{agent:<row>}`. Per-chat `tool.toggled` reports the effective state and whether the profile change is deferred for that chat. An HTTP response to a session-scoped tool change also reports `effective_enabled` and `deferred`.

Item 2qk additively extends the chat list and paired-phone surface. Top-level state carries `folders:[path...]`.
Every `SessionSnapshot` carries `folder` (slash-separated below the Chats root,
`""` at root) and `last_activity` (RFC3339Nano time of its newest projected chat entry).
A paired phone can browse, add and remove desktop working folder headings as specified in docs/app-message-v1.md. Chat creation and moves take the returned label, with an empty label for Default. Moves that transfer files require a confirmed repeat.
A phone join receives `chat.list.snapshot {folders,folder_paths}` as a global event before its per-chat snapshots; PC folder add, rename, delete,
and chat move each produce one constant-size `chat.list.patch` global event with respectively `{operation:"add",path}`, `{operation:"rename",path,value}`,
`{operation:"delete",path}`, or `{operation:"move",session_id,folder}`;
`{operation:"activity",session_id,last_activity}` advances the sort key when a chat gets a newer projected entry.
The `chat.export` request reads only the datasets named in the stored visualization of that chat. No file path or HTML is accepted from the caller. PDF printing is local. WebView2 accepts a fixed print request from the loopback top page and returns the PDF to that same document. Only a user gesture in the host page can choose a save destination.

The `chat.retry` request uses the same latest-run check, undo preflight and replacement record as POST /api/message/retry. A preview returns the file count and repeat warning without starting a run. The `run.replaced` record keeps the earlier attempt visible and removes its messages from model input.

App-message adds `chat.rename {session_id,label}` and `chat.delete {session_id}`; both dispatch to the same session handler as the local PC.
All other lifecycle actions remain refused.

Item 2st adds `activity.state_started_at`: it changes whenever the projected queued, model-stage, tool, approval, stopping, or resumed state changes.
Clients use it for the current state duration. For a run started with `work_clock:true`, the paused `activity.worked_ms` holds worked time before the pause, with zero omitted. `activity.started_at` remains the whole-run start. Completed runs retain raw wall-clock and waiting buckets, and the chat and Activity display work time excluding the waiting bucket.
PC and phone consume the same projected field.

Item 2ys supersedes 2su: a request-size refusal ends the run with the server's sentence, without learning a limit, compacting, or retrying.
Tool-result sizing uses the remaining context only; no server-byte cut remains.

Item 2sv makes the Evaluation Harness's explicit Eval action the only new remote over-window probe. For a non-truncating server that publishes a window,
Eval sends one request just over it with `max_tokens:1`; a named byte limit is used in memory and dated in findings,
and converted to the usable ceiling, while a token refusal records error rather than truncation. Ollama is excluded because it may truncate and start inference.
Recommended offers the usable ceiling with source `Eval` after measurement and the published window before it; neither action changes the saved context.
A saved context above the measured ceiling remains authoritative and findings name the difference. Changing `base_url` clears the learned size evidence. Test,
Save, health checks, and background work do not send this request.

Only the operator's Save, Test, or Eval action writes connection or model settings. A run, health check, and background work never do.
Saved Context is authoritative for a run; when it is empty, the run reads the server's published window. A size, message-count,
or token-window refusal ends that run without changing its limits. The retired `observed_byte_limit` and `observed_message_limit` JSON keys are ignored on load and omitted on save.

## Implementation status

Every `[prompt N]` tag and every record/API shape above now has an implementation. Session state has one pure versioned projector shared by live snapshots,
live patches, and replay; browser-local expansion, scrolling, chat selection, chat-list width/visibility, and Settings drafts remain view state.
Chat categories (item 346) are durable metadata in the chat store's `.agentb-categories.json`, exposed by `/api/chats/tree` as `categories [{id,name}]`, `workspaces {key:[id]}`, `exceptions {chat:[id]}` and, per chat, `workspace_key` and `categories [id]`; `pinned` is membership of the `pinned` category. Actions on the same route: `category-create {name}`, `category-rename {category,name}`, `category-delete {category}` (Pinned is kept) and `category-assign {id | workspace, from?, to? | name?}` — a workspace key is the working folder's cleaned path (case-folded on Windows), a name creates the destination in the same write, and a chat leaving a category it holds through its workspace keeps that as its exception. The phone's `pin` maps to Pinned. Pins and chat-list folders migrate once, nested folders as `A / B`, app-owned storage excluded; no file moves. None of it is part of the paired-phone snapshot or patch protocol.

On the desktop chat list, `workspace-move-preview {id, workspace}` returns the source and destination, file count and bytes, sample names, renamed destinations and a confirmation token. An empty workspace key selects Default. The `from_default` and `to_default` flags distinguish it from a project with the same name. `workspace-move {id, workspace, token}` checks the same plan before transferring files and changing the working folder. A busy chat receives an issue without a token. A partial move returns its issue and file locations. Only a chat's own user files transfer to a project. Files from a project stay in that project.

The desktop tree also returns `workspace_headings [{key,path,issue?}]`. `workspace-heading-remember {id}` lists the named chat's working folder. `workspace-heading-remove {workspace}` removes only that heading. The registry of folder access is separate. `workspace-bind {id,workspace}` changes a chat's folder before its first message without transferring files. `POST /api/open-folder/heading {workspace}` opens a listed folder in Explorer.
`read_file` lists bounded `.zip` archives in memory and reads `<archive>.zip/<member>` only after resolving the archive through the normal file jail;
unsafe member names and over-limit archives are refused.

Stored-credential approval (operator 2026-11-16, item 2ye): credentials.ask_before_use defaults false; credentials.idle_hours defaults 4, with 0 disabling idle expiry. Before model-tool acquisition or cached reuse of a key, signed-in account or login, approval.required uses kind=credential and args containing credential, credential_kind, destination and call (the complete tool-call text), with no secret. The existing approval endpoint accepts session, once or deny for this card; a standing grant is offered for the credential revision at the exact destination when no outside content has been read. Session grants are memory-only, credential-specific, cleared on close/restart or the configured interval without a user message or run. Model-connection and service-account credentials are outside this seam. Unattended refusal and paired-phone approval routes are unchanged.

Tool output defaults at context 32,768 are read_file 16,384/65,536 bytes, list_dir 300 entries, search 50 matches, and shell 60/40 head/tail lines. Those six scale proportionally above 32,768 (rounded down), never below their defaults. A blank or shipped value is automatic; any other saved positive value overrides scaling. The run's resolved context drives both execution and the read_file schema. Upload bytes, match-line length, timeouts and memory tokens keep their independent bounds. The existing free-context cut and saved full tool output remain the last prompt bound.

Model-facing history places trailing harness and legacy system notes before the latest user message, while preserving journal records and accounting identity. Prior-run notes sent to the model use a plain stopped, length, or unreachable sentence. Real assistant content is never classified by its text or filtered; standalone notes and the no-user continuation use the developer role (system blocks for native Messages). Templates with apply-template support receive standalone notes ahead of conversational roles. Notes following tool results stay with those results. Recall entries identify the author from the journal role.

Browser fetches share one lazy browser per active application profile, with an independent tab per fetch and the same timeout and result envelope. The browser alone writes its kept `browser/profile` data. Ten idle minutes or application quit stops the browser; an owner watcher handles abrupt application death. Profile switches close the old browser and use the selected profile’s directory. The manual browser command keeps its existing temporary-session behavior.


### Durable phone submit identity (2yo)

A phone-submitted user row carries optional `request_id`, an exact copy of the submit request id, in its journal message, projected chat row, snapshots, history pages and row upserts. Sending clients use 16 random bytes encoded as 32 lower-case hexadecimal characters; legacy opaque ids remain accepted, bounded by the existing 8 MiB encoded unit ceiling. PC-authored rows omit the field. Repeating that id in the same chat is accepted without a new row or run, including after response-window eviction or restart; other request kinds retain the existing response-window behavior.
