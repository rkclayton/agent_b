# Architecture

## What the program is

Agent_b is a desktop AI assistant for Windows. You type in a chat window; a
language model you choose answers; along the way the model can use tools —
read and write files, run commands, search the web, call services — with your
approval where it matters. Everything runs as one program on your own
computer: a server written in Go that holds the chats and talks to the model,
and a web page (plain JavaScript, no framework) that draws the chat inside a
native window. The model itself runs elsewhere: on this computer, on another
machine you name, or at a cloud provider.

## One message, start to finish

Follow a single message from the moment you press Enter.

1. **The composer.** `web/js/chat.js` reads what you typed and posts it to
   `/api/message`.
2. **The server receives it.** `internal/web/server_actions.go` (`message`)
   checks the request and hands the text to the scheduler.
3. **The scheduler queues a run.** `internal/agent/scheduler.go`
   (`SubmitAttachmentsFromReopening`, `startLocked`) decides when the chat may
   run: one run per chat, and no more at once on a model server than it can
   take.
4. **The run loop starts.** `internal/agent/run.go` (`Run`) and
   `internal/agent/run_phases.go` (`runInPhases`) repeat one cycle until the
   model is done: build the request, call the model, run the tools it asked
   for, add their results, call the model again.
5. **The model is called.** `run_phases.go` (`callModelStep`) builds the
   messages and the tool list; `internal/llm/client.go` sends them and streams
   the answer back token by token.
6. **A tool runs.** If the answer asks for tools, `run_phases.go`
   (`finishOrRunToolsStep`) hands each call to `run.go` (`executeTool`). That
   asks the approval gate first (`internal/agent/gate.go`), then the tool
   itself through the registry in `internal/tools/tool.go`. Reads that do not
   depend on each other run side by side; anything that changes something runs
   alone, in order.
7. **Everything becomes an event.** Each step — your message, each streamed
   piece of the answer, each tool call and result, each approval — is
   published on the event bus (`internal/events/bus.go`, `Publish`) and
   appended to the chat's journal file (`internal/events/jsonl.go`, wired in
   `cmd/harness/main.go`).
8. **Events become state.** `internal/projection/projector.go` (`Next`) folds
   each event into the chat's current state and produces a small patch: what
   changed.
9. **The patch reaches the page.** `internal/web/server_state.go` (`sse`)
   streams patches to the browser. `web/js/bus.js` (`reduce`) applies them to
   the page's copy of the state.
10. **The screen updates.** `web/js/chat.js` redraws only what the patch
    touched: the growing answer, a tool row, an approval card.

Reopening a chat replays its journal through the same projection, so a chat
looks the same after a restart as it did live.

## The packages, by area

**Entry points**
- `cmd/harness` — the program itself: loads settings, restores chats, opens
  the window, serves the page and the API.
- `cmd/agentb` — the same engine in a terminal, for one task.
- `cmd/projector-*`, `tools/projection-tape` — developer tools that pin and
  check the projection's output.

**The chat engine**
- `internal/agent` — runs a chat: the run loop, the scheduler, the approval
  gate, helpers the model can start, the context budget.
- `internal/session` — a chat's state, the list of chats, the folders a chat
  may work in.
- `internal/context` — fits a long conversation into the model's window by
  summarising older parts. It is deliberately left alone; see below.
- `internal/llm` — the client for model servers, speaking the chat
  completions, messages and responses protocols.
- `internal/probe` — asks a model server what it can do.
- `internal/tools` — every tool the model can call, and the folder guard they
  share.

**Events and state**
- `internal/events` — the event bus, event types and the journal files.
- `internal/projection` — turns journals into the state the page shows.
- `internal/projectorpins` — recorded cases that pin the projection's output.
- `internal/chatstore` — where chats live on disk, and their categories.
- `internal/stats`, `internal/recorder` — counters and a flight recorder of
  runs, content-free.

**The page and the API**
- `internal/web` — the HTTP server: the API, the event stream, settings.
- `web/` — the page: `web/js` (one module per area), `web/css`, `web/assets`.

**Settings, secrets and identity**
- `internal/config` — the settings file, its defaults and migrations.
- `internal/credential` — keys and passwords, protected by Windows DPAPI.
- `internal/identity`, `internal/entra`, `internal/google` — signing in to
  services on the person's behalf.
- `internal/profiles`, `internal/operatorfiles`, `internal/memory`,
  `internal/skills` — profiles, their files, saved memory and skills.

**Security on the computer**
- `internal/serviceaccount`, `internal/hardening`, `internal/nativepolicy` —
  the low-privilege Windows account tools run as, its folder permissions and
  its firewall rule.
- `internal/quietproc` — starts child processes without a window.

**Phone and network**
- `internal/broker`, `pkg/brokerclient` — the encrypted link to a paired phone
  through a relay server.
- `internal/direct` — a direct phone-to-PC route when both networks allow it.
- `internal/appmessage` — the phone protocol's test vectors.
- `internal/notifications`, `internal/telemetry` — notifications and
  content-free diagnostic counts.

**Files, input and installation**
- `internal/attachment`, `internal/ocr` — reading uploaded files and images.
- `internal/workspace`, `internal/delivery` — a chat folder's instructions and
  delivered files.
- `internal/cron` — scheduled chats.
- `internal/mcp` — Model Context Protocol servers for `call_service`.
- `internal/modelinstall`, `internal/detection` — installing a local model and
  detecting the hardware.
- `internal/updater`, `internal/buildinfo` — updates, the check of a file's
  publisher signature and the build's version.
- `productdocs` (the repository root) — the user documents the app ships.

## The five mechanisms

**The event journal** (`internal/events/jsonl.go`). Every chat is a file of
events, one per line, only ever appended. Nothing about a chat is kept that is
not in its journal. This makes a chat survive a crash and lets any view of it
be rebuilt.

**The run loop** (`internal/agent/run_phases.go`). A run is a plain loop: ask
the model, run its tools, repeat until it answers without tools, you stop it,
or a limit you can see is reached. There are no hidden detectors steering it.

**The tool interface** (`internal/tools/tool.go`). A tool is a name, a
description, a JSON schema for its arguments and a `Call` method. The
registry offers the tools an agent has switched on, in a fixed order, and
decides which calls may run side by side.

**The approval gate** (`internal/agent/gate.go`). Before a tool changes
something you may need to agree to, the gate shows a card in the chat and
waits. Your answer can cover one call, a run, or the chat. The gate is
convenience; the real boundary is the operating system (see below).

**The projection** (`internal/projection/projector.go`). A pure function from
"state so far + one event" to "new state + patch". The live view, a reopened
chat and the phone all use it, so they cannot disagree. Its output is pinned
by recorded tests.

## The unusual parts, and why

- **One program, one binary.** The server, the window host, the installer and
  the command-line engine are one Go executable, so an install is one signed
  file.
- **A native window around a web page.** `cmd/harness/host_window_windows.go`
  opens a Windows window with WebView2 inside. The page is ordinary web code,
  but it never depends on a browser being installed or open.
- **The operating system is the security boundary.** Tools run as a separate
  low-privilege Windows account, limited by folder permissions and a firewall
  rule. The in-app folder guard and approval cards help you; they are not
  what keeps you safe. Running tools "as you" is a switch you turn on, with its
  own confirmation.
- **Very few dependencies.** The standard library first. The exceptions are
  listed in `go.mod`: a TLS client that looks like a browser (for web fetches),
  WebRTC (for the direct phone route), Noise (for the phone link), Microsoft's
  sign-in library, a PDF reader and a file watcher.
- **Context handling is frozen.** `internal/context` is changed only when the
  owner asks for that change. A release whose context code changed runs a
  stand-in model proof before it ships.
- **Rules are written down and tested.** `docs/RULES.md` lists every rule that
  ends a run or refuses a call, and a test fails if the code and the page
  disagree. `docs/BEHAVIOUR.md` lists every timer, network call and model call,
  and a test checks that list too.
- **Windows first.** The product is built for Windows; the tests also run on
  Linux, where the Windows-only parts are skipped.

## Where to read next

- `INTERFACES.md` — every API route, tool and file format.
- `SECURITY.md` — the security posture in detail.
- `docs/RULES.md`, `docs/BEHAVIOUR.md` — the rules and what the app does on
  its own.
- `web/DESIGN.md` — how the interface is meant to look and behave.
- `tests/README.md` — how the tests are organised.
