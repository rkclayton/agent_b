# What agent_b does by itself

## Requests to a model server

| When | What leaves this PC | Setting or where to see it |
| --- | --- | --- |
| A visible chat lamp becomes stale after 60 seconds, or the connection selector opens | The displayed connection lists models. A real request refreshes its state. An explicit window check also reads server metadata. | Connection status and reported slots. No interval setting. |
| A run needs a context size or a managed model starts | The model server's reported context size or readiness. | A saved context size takes precedence. Managed model settings control startup. |
| A request needs exact token accounting | The request messages and tool definitions go to the model server's template renderer. It may also receive the rendered text or individual text for token counts and a short calibration sample. | Accounting mode controls whether estimates can be used. Chat shows the count and its source. |
| Add a model | Discovery reads published generation values from the server. Ollama supplies these through /api/show for the selected model. | Settings shows each source. Save waits up to 1.2 seconds for a pending model list. |
| Compaction needs a summary | Earlier work goes to the chat model with task and project instructions for context. An incomplete hand-off gets one retry with twice the output allowance. Recent hand-offs stay intact. Older hand-offs merge with recall when available. | Chat shows the compaction. The context threshold controls when it begins. |
| Summaries are merged (experimental, item 3c0) | The chat's carried summaries and a merge instruction go to the run's model server, with the recall tool; the results of the recalls it asks for go too. | Chat shows the merge. Settings → About → Experimental → Merge summaries after; 0 is off. |
| You choose Test or connect in Setup | The server receives model-list and metadata checks and short synthetic test messages; Test then checks tool, document and picture support one request at a time. Setup's local model score uses sample task briefs. | Test and Setup. Probe mode controls the checks' coverage. |
| You choose Check again in Models | The app reads the configured server's model list and slot metadata. Its observed window updates the live budget while the requested size stays saved. | Models shows the last verified window, when it was checked, and the resulting input and output budgets. |
| A saved job runs | The saved job text and its selected skill instructions go to the assigned model server. | Schedules. Open Sent to the model under a completed job's message. |
| A run delegates or uses image generation | The selected helper connection gets the brief and its instructions, or the image connection gets the requested image prompt. | Agent profiles, tool settings and the image connection. |
| A run reads many keyed targets of one service in one call | Each target is a GET to that service, at most four at once (eight if asked) within one deadline of up to five minutes. When the service answers 429, every pending read of it waits out the Retry-After or a backoff of up to 30 seconds; other services carry on. | The service's connector under Credentials; the chat's activity row. |
| A picture is made with ComfyUI, or you press Test in Image routing | The picture description goes into the chosen workflow, which is sent to the ComfyUI server named in Image routing; the job is followed until its pictures are ready, up to 5 minutes, and a picture to change is uploaded first. Test sends one sample description. | Image routing under the image tool. |
| A chat's first reply needs a title | The first user message and reply can go back to that chat's connection with a short title request. If that failed, the next message tries again; the first start of a version that can name them tries each such chat once. | A manual name takes precedence. No setting. |
| The experimental quick check is on and a command would need the confirmation after outside content | Your own messages in that chat, the tool, the command and its working folder go to the chat's connection in one short request, at most 15 seconds, never retried. No tool result, attachment, web or service content, assistant text or memory is sent. | Permissions → Advanced → quick check; off by default. |
| A paired device asks to draft a skill | That request's example texts go to the selected connection with an instruction to extract fields. | Requested by the paired device. No background drafting. |
| A paired phone sends a photo without a chat or flow and a Capture skill is on | A smaller copy of each page, its phone text and enabled Capture skill instructions go to the default connection. The request offers no tools. An invalid answer gets one retry. | Settings → Agents & models → Skills. Each Capture skill shows its destination. |
| A model call fails temporarily | The active run can retry its selected model. Chat reports the failure if the model does not answer. | Request limits. |
| Thinking reaches the output limit before answering | The run ends and names the output limit. | Chat shows Answer cut off. Models shows the reasoning cap for servers that accept one. |
| A run sends its next request | It can include the stored system prompt, enabled tools, selected workspace instructions and notes, recorded chat history, attachments, and the reason a previous run stopped. | Chat records, prompt and attachment settings. Preserve governs earlier reasoning; a connection or model added from item 36j on starts with it on, and one that has it off is offered it. Sampling shows the values the protocol omits. |
| A new chat starts with grouped saved facts enabled | Its system prompt includes current facts from its permitted stores. | Agents shows the saved values and their dated history. |

## Timers, startup, close and updates

| When | What happens and where | Setting or where to see it |
| --- | --- | --- |
| agent_b starts | It opens the active local profile, restores chats and unfinished records, checks for an unclean exit, and opens its loopback server. | Profiles and launch diagnostics. No restore interval setting. |
| A registered Windows installation starts or closes with Contained enabled | The dedicated runner service starts or stops. Folder entries and Git safe.directory entries that a crashed run left behind are taken away at start. An update that fails puts the earlier runner back. Pipe operations wait for a bounded startup transition and authenticate the service process. | Settings → Permissions. |
| You sign in to Windows or Linux, or start agent_b by hand | The Windows startup entry launches in the background. A native Close can leave a local marker that skips Windows sign-in launch until a manual start or enabling Start when I sign in clears it. The Linux desktop's per-user XDG autostart entry opens the native desktop window with its configured data root. | About shows the current platform's startup entry. It does not currently show the Windows marker. |
| A model health check runs | It refreshes availability and server capacity from the configured connection. Queued runs can start when slots open. | Runs at once and connection status. No health interval setting. |
| The Windows reader or picture browser closes | Edge has up to ten seconds to close its profile before its remaining processes are ended. | Reader and picture tools. |
| A managed server starts, becomes idle or agent_b closes | agent_b checks readiness at its local server or configured host. It can stop a managed server it started and close its managed processes on shutdown. | Stop when idle and the connection's start and stop controls. |
| A schedule becomes due | A minute check can dispatch the saved job. A job with "Only run when" set first sends one GET to the saved service you chose, with its stored credential and no model, and starts only when that returns something. The run waits for a model, enforces the job time limit and records the result. | Schedules and scheduled run time. |
| A task waits or times out | Run, approval, network retry, shell, connector and cleanup timers advance or end local work. Connector and model requests use their configured hosts. | The corresponding run, command or connection limits. |
| The agent asks the linked phone for a photo | A sealed request waits up to two minutes. The phone can send the capture, decline or report that its upload is waiting for a direct route. | The chat's photo request row and normal Stop control. |
| You open a chat search result | A local timer clears the matching message's temporary highlight. | The reading position stays on the matching message until you move it. |
| The update check is on | A check runs at startup, hourly and on a stale window attach. It reads the configured release source. On macOS, Check now also works while automatic checks are off. | About, Check for updates and Check now. |
| You close first-run setup | The app returns to chat; the question appears while no model is configured. An active install or evaluation is canceled. | Help me start or Settings. |
| You start Setup or an update | Setup stages and verifies files, applies the install, and can restore the previous copy after failure. Windows verifies the downloaded update installer before launch. A requested managed model install downloads its runtime and model from the configured publisher. On macOS, preflight checks the verified runtime's executable format. The server's readiness response confirms startup before the connection is saved. | Setup progress, update outcome and local model installer. |
| You install a macOS update | The app checks the manifest against its pinned release key, verifies the staged download, and waits for an idle run scheduler before restarting. The headless build restarts under its launch agent with its existing settings and pairings. If the new build does not report ready, the previous build is restored. | About and the retained update outcome. |
| You install a Linux update | The app checks the manifest and downloaded bytes against the pinned release key. The desktop package requests system authorization and the installer checks the bytes again. A headless systemd user service restarts under the same unit. Installation waits for idle, and startup readiness decides whether to keep the new build running. | About and the retained update outcome. |
| A phone is paired | Windows reads the preferred network profile at session start, on address changes, when the row opens and after Allow. A failed read keeps the last known category. One 10-second check refreshes route evidence and addresses, with immediate updates on route and address changes. The app asks once per pairing when a nearby phone needs firewall permission. An allowed Public listener closes when proximity evidence expires. Only the paired session receives addresses or the block reason. | Account & devices → Local network. |
| A new phone is being paired | After the fingerprints are confirmed the app asks the server for a signed ticket, sending the public keys of this PC, the phone's key ID and a signature, until the server answers or half a minute has passed. It waits one minute for the phone to finish, then ends the try, says so and shows a fresh code. | Phone → Pairing. |
| A phone is paired | Once a day the app asks the server for this PC's signed plan token, sending its public keys and a signature. An expired token pauses the pairing until it is renewed. | Phone → Connection. |
| You compare a machine join number | The join card reads the account request while it is open. Each machine confirms the number on its own screen. The joining machine saves only a list with the confirmed ID and the other machine's signed admission. The account refresh reconciles signed removals for the saved list. | Your machines in the status picker. |
| A phone is paired | The broker connection carries paired requests, chat updates and keepalives. It retries dropped links after 1, 2, 4 and then 8 seconds. A minute connected restores the initial delay. Fatal refusals retain their separate backoff. When the phone's app can, the two set up a direct route through the broker for up to five seconds; on it each end sends a keepalive every 15 seconds and ends the route after 45 seconds of silence. If the server connection drops while the route is healthy, the route keeps the session for up to two minutes while the computer reconnects. A message the server holds back is sent again after one second, then at doubling waits up to 30 seconds, and given up after two minutes. Messages written while one is held back wait behind it. On a direct route a large transfer sends its next part only when less than a quarter of a part is still waiting, so a stop goes out behind at most one part. Unpairing ends it at once. | Link status and pairing controls. |
| A notification is due | agent_b delivers it to the selected Windows, paired-device or configured notification destination, after the set delay. A paired phone is alerted only once the chat has been out of sight for five minutes: neither open on the phone nor shown by this PC's window in front, unlocked and used in the last two minutes. A run that ends in sight, or a chat opened again before then, sends nothing; a card raised in sight and still unanswered alerts five minutes after the person leaves. One approval or one run's end alerts once. The alert carries one line of at most 80 characters written by the chat's own model, or built from the card when that fails. For an approval the encrypted alert carries the card's choices. | Notifications. |
| You use Files on the paired phone | Access lasts while paired. A folder cursor or staged transfer expires after five minutes idle. | Files on the phone |
| Diagnostics or maintenance is due | Local health and resource samples are recorded. Enabled anonymous diagnostics go to the configured receiver in bounded batches or during shutdown. Local log retention and temporary file cleanup run on their own schedules. | Diagnostics and log retention. |
| The desktop view is open | The browser refreshes status and the loopback event stream sends keepalives. Window placement, chat lists and notification status settle after changes. | Visible status. No refresh interval setting. |
| A Windows window first closes to the tray with desktop notices enabled | A local notice says where to find Exit. The profile records that the notice was sent. | Settings → Notifications. |
| agent_b closes or loses its connection | It cancels in-flight work, closes listeners and child processes, records the outcome when possible, and flushes enabled local or outbound diagnostics. | Launcher and diagnostic records. |

## What agent_b writes on its own

| Trigger | Local value or file | Setting or where to see it |
| --- | --- | --- |
| A paired phone changes something | The pairing log records the chat ID, action, response status, fixed error word and time taken. A phone that opts in can also send connection records to a separate local log with route addresses, chat IDs and cursor offsets. It rotates at 4 MiB and keeps one older file. | Phone connection log switch and Storage log retention. |
| First launch or an older installation | Creates the missing configuration and supported defaults, or preserves an obsolete configuration and creates a replacement. | Startup notices and Settings. |
| You save Contained mode on | An elevated installation copies the signed runner into Program Files, registers its service, service account, event source and restricted access control, and records the local enablement preference. A contained run grants its working and approved folders to the service SID and releases those grants when the run ends. It also keeps exact Git safe.directory entries for the approved folder during use, preserving entries already present. | Settings → Permissions; Windows Application event log. |
| A supported migration runs | Updates older preference formats, agent model assignments, profile locations, credential references and supported tool names. Credentials stay in their protected local store. | Agents Overview and credential Settings. |
| Test completes | Can save the chosen route, the server findings and what the model can do. Health checks update live availability and slot counts without changing the saved connection. | Connections and Test. |
| A managed model is installed | Saves its local model connection and the records that identify the files and process it owns. Linux and macOS verify runtime and catalog model archives; Linux uses the kernel process handle, macOS retains the owned child process handle while the app runs. A GGUF file the user supplies is copied into the owned installation and the original is kept. | Connections and the local model installer. |
| A job runs | Updates next run, outcome and its retained chat. The exact sent text is stored locally with the retained turn and opened from Chat. Paired routes omit the text. | Schedules and Sent to the model. |
| A chat is created, named or reopens | Records its title, folder, transcript and activity. Restoring old records can rebuild disposable indexes and repair conflicting IDs. | Chats, Storage and manual naming. |
| You pin or unpin a chat | Writes its membership in Pinned. The stored category format remains available to older clients. | Pin and Unpin in the chat list and View all. |
| You or a paired phone open or create a chat in a working folder, or remove its heading | A paired phone can browse and create directories with your filesystem permissions. The app keeps the desktop's folder headings in the chat store. Removing a heading preserves its files, chats, and registered access. | The chat list. |
| A tool or delivery produces files | Records the resulting work, keeps undo data where available, and copies finished files by chat when the configured delivery mode calls for it. The directory follows a move or rename and goes to the system trash on deletion. Startup sorts recorded flat copies and retries pending moves. | Chat, Undo file changes and file delivery settings. |
| A delivered PDF preview loads | Writes bounded temporary render files and removes them when the preview request finishes. | Chat file preview. |
| The model saves a folder note or a tool result exceeds its window | Notes and saved large results live in app data for chosen folders. First access can copy older repository notes, leaving their original files intact. | Memory and the saved-result reference in Chat. |
| A run reads a saved result or needs to recover from a tool failure | A bounded chat record keeps the cursor and evidence references. A later request in the same chat can continue from the first unseen unit. | Tool receipts, the retained chat journal, and the compaction timeline detail. |
| The model writes or deletes an owned skill, or you apply an instruction proposal | Updates the agent's private skills or saved instructions. The active chat reports the result. | Agents: Skills and Overview. |
| Agent network is on and an agent sends a job, or changes a skill | Opens a chat for the receiving agent, copies the files sent with the job into it and runs it on that agent's own model. A job no one answers in 5 minutes runs. Jobs that ran without an answer and skill changes are kept with what they were, 200 at most. | Settings: About, Agent network. Off as shipped. |
| The model adds or corrects a grouped fact | Writes the current value and its bounded revisions together before replacing the existing memory file. | Agents → Memory. |
| Working data reaches its retention limit | Removes eligible logs, expired exports and temporary files. The local chat folder watcher updates the index after changes. | Storage and log retention. |
| Window placement or layout changes | Stores the dimensions of the native window and the browser's local chat layout preferences. | The displayed layout. |
| An explicit close, crash, install or update is recorded | Appends local diagnostics, records install progress and the step a start has reached, and may update restart or intentional-quit markers. Native Close does not flip the Windows startup switch. | About, launcher log and install transcript. |

## Release tooling

At the end of every release, `tools/prune-evidence.mjs` deletes from `logs\evidence`, `.tmp` and `candidates` everything but the last 10 releases' evidence, the newest candidate and the one being built, paths a live item, `INBOX.md` or `plan/_inflight.md` names, and anything changed in the last day.

## Limits of the build check

The test compares the source inventory below against model-client calls and raw model-probe HTTP calls, the Go timer constructors and browser timeout calls, and common Go filesystem and registry write boundaries. It notices additions or removals by file and category. It cannot tell whether an existing call changes its payload or trigger. It does not cover effects hidden in external programs, indirect calls, scripts or libraries that bypass the checked boundaries. Those need source review and stand-in runs.

After a command exits, its output reader has 500 ms to finish draining. If another process keeps the pipe open, the tool returns the captured output and says so.

When OCR reads a PC attachment, its capture record is created beside the extracted text. A paired capture upload writes one validated bundle to the active profile. Sending it to a chat creates chat-owned copies, and explicit inbox removal retains only its duplicate receipt.

An enabled kind can send checked capture fields and selected photos to a registered HTTP service. The skill declares the method, path, body template and optional lookup. The registered service supplies the address and credentials. A service that requires confirmation, or a destination that holds for review, waits for Send. Retries reuse the capture's key and try a declared lookup after a missing reply.

Moving a capture to a new kind sends the usual no-tool reading request. Returning to a previous kind uses its saved fields. Folder revisions touch the recorded CSV rows and copies. API revisions send the configured change or take-back request using the service's saved ID. The capture history keeps the operation and its outcome.

<!-- inventory
model cmd/harness/startup_services.go 1
model internal/agent/budget.go 3
model internal/agent/chat_first_name.go 2
model internal/agent/command_check.go 1
model internal/agent/one_rule_compaction.go 1
model internal/agent/phone_line.go 1
model internal/agent/run.go 3
model internal/agent/run_phases.go 1
model internal/agent/simplify.go 1
model internal/agent/summary_merge.go 1
model internal/capturing/router_model.go 1
model internal/connections/health.go 5
model internal/llm/client.go 11
model internal/llm/comfyui.go 4
model internal/llm/native_protocol.go 1
model internal/probe/discover.go 1
model internal/probe/probe.go 17
model internal/tools/image_timing.go 1
model internal/web/local_score.go 1
model internal/web/measure.go 2
model internal/web/server_connections.go 4
model internal/web/skill_author.go 1
timer cmd/harness/browser_command.go 3
timer cmd/harness/browser_spawn_windows.go 1
timer cmd/harness/cron.go 1
timer cmd/harness/install_box_windows.go 1
timer cmd/harness/install_mode.go 1
timer cmd/harness/lifetime_windows.go 1
timer cmd/harness/portable_update_linux.go 1
timer cmd/harness/startup_failure.go 1
timer internal/agent/agent_mail.go 1
timer internal/agent/capacity.go 1
timer internal/agent/delegate_delivery.go 1
timer internal/agent/network.go 1
timer internal/agent/photo.go 1
timer internal/agent/run.go 1
timer internal/agent/run_phases.go 1
timer internal/agent/scheduler.go 1
timer internal/broker/client.go 1
timer internal/broker/client_direct.go 2
timer internal/broker/device.go 2
timer internal/broker/device_direct.go 3
timer internal/broker/device_lan.go 4
timer internal/broker/dial.go 2
timer internal/broker/lan.go 1
timer internal/broker/plan_token.go 1
timer internal/broker/route.go 2
timer internal/capturing/router_queue.go 1
timer internal/capturing/watch.go 1
timer internal/chatstore/watch.go 1
timer internal/connections/reachability.go 1
timer internal/cron/cron.go 1
timer internal/direct/route.go 1
timer internal/llm/comfyui.go 1
timer internal/modelinstall/install.go 1
timer internal/modelinstall/lifecycle.go 3
timer internal/modelinstall/start_other.go 1
timer internal/notifications/away.go 1
timer internal/notifications/manager.go 1
timer internal/operatorfiles/manager.go 1
timer internal/phoneaccess/access.go 1
timer internal/phoneaccess/transfer.go 1
timer internal/recorder/app.go 2
timer internal/recorder/recorder.go 1
timer internal/runner/client_windows.go 1
timer internal/telemetry/sender.go 1
timer internal/tools/call_service.go 1
timer internal/tools/language_diagnostics.go 1
timer internal/tools/language_protocol.go 1
timer internal/tools/mcp_transport.go 2
timer internal/tools/process.go 5
timer internal/tools/service_batch.go 1
timer internal/tools/shell_execution.go 1
timer internal/tools/shell_process.go 1
timer internal/updater/manager.go 2
timer internal/web/account.go 1
timer internal/web/agent_job_history.go 1
timer internal/web/broker_host.go 4
timer internal/web/broker_lan.go 1
timer internal/web/broker_removal.go 1
timer internal/web/broker_session.go 1
timer internal/web/desktop_link.go 1
timer internal/web/kokoro.go 1
timer internal/web/machine_job_link.go 1
timer internal/web/pocket_watch.go 1
timer internal/web/server_core.go 1
timer internal/web/server_state.go 4
timer internal/web/telemetry.go 1
timer web/js/answer-downloads.js 3
timer web/js/app.js 1
timer web/js/approval.js 1
timer web/js/bus.js 1
timer web/js/captures.js 2
timer web/js/chat-motion.js 1
timer web/js/chat-transcript.js 1
timer web/js/chat.js 3
timer web/js/chats-window.js 1
timer web/js/desktop-machines.js 2
timer web/js/finished-files.js 2
timer web/js/navigation-guard.js 1
timer web/js/page-health.js 1
timer web/js/response-actions.js 1
timer web/js/settings-account.js 3
timer web/js/settings-actions.js 1
timer web/js/settings-change.js 1
timer web/js/settings-navigation.js 1
timer web/js/settings-new-model.js 1
timer web/js/settings-refresh.js 2
timer web/js/settings.js 2
timer web/js/setup.js 1
timer web/js/shell.js 3
timer web/js/ui-error-relay.js 1
write cmd/harness/activation_unix_desktop.go 1
write cmd/harness/assets_unix.go 1
write cmd/harness/browser_command.go 20
write cmd/harness/chat_list_cache.go 3
write cmd/harness/crash_record.go 4
write cmd/harness/crash_stderr_windows.go 1
write cmd/harness/host_window_windows.go 1
write cmd/harness/install_box_windows.go 2
write cmd/harness/install_discovery_windows.go 1
write cmd/harness/install_log.go 4
write cmd/harness/install_marker.go 4
write cmd/harness/install_mode.go 10
write cmd/harness/install_native.go 20
write cmd/harness/install_native_windows.go 6
write cmd/harness/lifetime.go 5
write cmd/harness/main.go 7
write cmd/harness/portable_update_darwin.go 11
write cmd/harness/portable_update_linux.go 8
write cmd/harness/portable_update_package_linux.go 5
write cmd/harness/startup_launch.go 1
write cmd/harness/startup_services.go 2
write cmd/harness/startup_stopped.go 3
write cmd/harness/startup_tools.go 2
write internal/agent/delegate_write.go 9
write internal/agent/gate.go 2
write internal/agent/run_recovery.go 4
write internal/agent/tool_window.go 2
write internal/attachment/attachment.go 1
write internal/capture/pc.go 2
write internal/capture/store.go 6
write internal/capturing/index.go 2
write internal/capturing/jobs.go 2
write internal/capturing/router.go 5
write internal/capturing/router_api.go 1
write internal/capturing/router_api_body.go 2
write internal/capturing/router_change.go 1
write internal/capturing/router_change_api.go 1
write internal/capturing/router_change_commit.go 4
write internal/capturing/router_change_csv.go 4
write internal/capturing/router_change_folder.go 1
write internal/capturing/router_corrections.go 3
write internal/capturing/router_delivery.go 4
write internal/capturing/router_queue.go 2
write internal/capturing/router_remove.go 2
write internal/capturing/router_retention.go 2
write internal/capturing/router_review_disk.go 3
write internal/capturing/routes.go 3
write internal/capturing/store.go 6
write internal/capturing/watch.go 9
write internal/chats/lifecycle.go 4
write internal/chats/phone_folders.go 2
write internal/chatstore/categories.go 2
write internal/chatstore/store.go 23
write internal/chatstore/watch.go 1
write internal/chatstore/workspace_headings.go 4
write internal/config/load_save.go 2
write internal/config/settings_file.go 4
write internal/credential/named.go 3
write internal/credential/pairing_unix.go 2
write internal/credential/replace_other.go 1
write internal/credential/store.go 5
write internal/cron/settlement.go 2
write internal/cron/state.go 4
write internal/delivery/delivery.go 1
write internal/delivery/migrate.go 1
write internal/delivery/recycle_other.go 5
write internal/events/jsonl.go 12
write internal/events/retained.go 10
write internal/hostplatform/atomic_unix.go 1
write internal/hostplatform/desktop_unix.go 3
write internal/hostplatform/signin_linux.go 4
write internal/hostplatform/svg_darwin.go 2
write internal/memory/memory.go 18
write internal/memory/note_layers.go 2
write internal/memory/records.go 9
write internal/modelinstall/import_model.go 3
write internal/modelinstall/install.go 16
write internal/modelinstall/lifecycle.go 5
write internal/operatorfiles/manager.go 12
write internal/phoneaccess/temp_other.go 2
write internal/profiles/manager.go 9
write internal/projection/file.go 5
write internal/projection/persisted_cache.go 5
write internal/projectorpins/pins.go 6
write internal/projectorpins/sweep.go 1
write internal/runner/control_windows.go 1
write internal/runner/install_windows.go 12
write internal/runner/leases_windows.go 5
write internal/session/registry.go 4
write internal/session/repositories.go 3
write internal/session/session.go 1
write internal/skills/owned.go 2
write internal/skills/skills.go 4
write internal/stats/ledger.go 4
write internal/telemetry/sender.go 5
write internal/tools/call_service.go 2
write internal/tools/edit_file.go 2
write internal/tools/fetch.go 2
write internal/tools/file_undo.go 5
write internal/tools/illustration.go 2
write internal/tools/language_setup.go 3
write internal/tools/write_file.go 7
write internal/updater/attempt.go 4
write internal/updater/manager.go 11
write internal/updater/portable.go 3
write internal/updater/progress.go 1
write internal/web/agent_network.go 4
write internal/web/agent_removal.go 2
write internal/web/agent_spool.go 4
write internal/web/artifact_preview.go 3
write internal/web/attachments.go 6
write internal/web/broker_host.go 4
write internal/web/chat_mirror.go 2
write internal/web/folder_windows.go 2
write internal/web/kokoro.go 8
write internal/web/machine_directory.go 4
write internal/web/machine_jobs.go 3
write internal/web/measure.go 2
write internal/web/phone_journal.go 4
write internal/web/phone_photo.go 1
write internal/web/pocket_tasks.go 5
write internal/web/server_actions.go 1
write internal/web/server_connections.go 2
write internal/web/server_core.go 1
write internal/web/server_state.go 1
write internal/web/skills.go 5
write internal/workspace/manager.go 3
-->
