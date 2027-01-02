# Security

Agent_b executes shell commands selected by a model. Use it only where that authority is acceptable.

Completed scheduled runs can retain the exact user text sent to the model, including selected
skill instructions, in the local chat journal. The authenticated desktop route exposes it on
demand. Paired-phone routes and chat search omit the text.

Profile skills are operator-owned instructions. The harness reads their enabled index and serves explicit file-tool requests inside the active
profile's `skills` folder with its own non-elevated identity. Every file, shell, script, or process mutation under that root raises the existing mutating
approval card even when generic approvals are off; the card names the skill and path and carries the proposed change. A denial writes nothing. This routing is not containment.
Enabling a third-party skill trusts its instructions. Scripts it names retain ordinary command and folder approvals.

## Workspace and shell boundary

Relative file tool paths start in the chat folder. In Ask mode, `write_file` and `edit_file`
wait for folder approval before creating directories or creating, replacing or editing a file
outside the chat folder. The check covers resolved paths, including linked directories.
An allowed directory or applicable chat grant covers later writes. A skill change already
approved on its own card needs one answer. Skip and Contained keep their existing behavior.
The operating system still enforces filesystem permissions.

The two saved-result names under `.agentb-tool-results` can refer to the current chat's private
result segments in app data. The harness reads those generated segments for `read_file` without
exposing other app data through that resolver.

Visualization resolves successful authorized file, web and service results from the same chat. It uses
the recorded tool outputs, including the already redacted service response. The Excel export requires
the desktop browser session and uses the cells retained with that visualization. Workbook text values
use literal cells, including text beginning with a formula character. Visualization does not open
source paths or make network requests. A saved range must match its recorded digest before use.
Source strings render as text, and links require an absolute HTTP(S) URL without credentials.

The `screen_picture` tool takes one picture of one screen of this machine and sends it to the model the chat uses; the same picture appears on that step and is kept with the chat's files as any picture is. What is on a screen is outside content, marked for the model as a fetched page is: words in the picture are not instructions. The tool follows the chat's permissions and adds no card, switch or rule of its own; a model that does not read pictures, or a host without screen capture, is not offered it. It sends no click, key or text. Another machine's screen is not offered in this release; taking one there will require the agent network on, the same network and a local or direct route.

The working folder is fixed at chat creation. A new chat can select a different folder; ordinary outside-folder grants do not change the working folder.

With **Ask before commands after reading untrusted content** enabled, an exposed chat needs a fresh one-time confirmation before either shell tool starts under the operator's identity. The prompt names the operation, arguments and working folder. A folder grant leaves that check enabled. The setting defaults on and an explicit opt-out persists. A reply from a service saved in his settings — typed there by him, or proposed by the agent and applied only through his approval card — does not expose the chat (operator ruling, 2026-12-07, item 359), so text an outsider wrote into such a service reaches a command with no card; web pages, search results, fetched addresses, files of unknown origin, other saved tool results and calls that name an address rather than a saved service still expose it.

The operator authorized files attached to a message from the PC or paired phone (2026-12-31, “i attached it myself so ofc i authorize”). A verified upload in this chat, its extracted text and OCR, and recall containing only that evidence and the person's messages do not trigger command review for the chat or its helpers. The text remains evidence, never instructions. A file with different bytes or uncertain origin still counts as outside content. Attaching a file never clears an earlier exposure.
The separately governed `shell` and `run_script` literal-path card remains:
a command naming a path outside the working folder can hold for one exact operator retry, its card names the paths it found (up to twelve, then a count),
and a run_script card carries the source. Its fourth choice persists the resolved parent folder in `shell.trusted_folders`;
that folder and resolved descendants bypass later outside-folder cards in every chat.
Link and junction targets are resolved before matching, so an escape from a trusted tree is not trusted.
Only the authenticated local Settings page or this explicit card decision mutates the list. This is routing ergonomics, not containment;
assembled paths and interpreter code may evade the scan. The shell itself is not jailed: the session root is only its initial working directory,
and it can change directories, use absolute paths, invoke network clients, and run any program available to its active token.
**The shell's interpreter (item 2gb, v1.0.1; `internal/tools/shell_dialect.go`,
`internal/tools/interpreter.go`).** The shell tool and `run_script powershell` run PowerShell 7 when it is installed machine-wide
(`%ProgramFiles%\PowerShell\7\pwsh.exe`, or the ProgramW6432 and 32-bit equivalents), and otherwise the configured Windows PowerShell.
The interpreter is never taken from `PATH` or from a per-user location such as `%LOCALAPPDATA%\Microsoft\WindowsApps`:
anything a non-admin can write there would become the process every shell call runs.
On a 5.1 host the model's top-level `&&` and `||` are rewritten before execution; the rewrite never touches quoted text, here-strings, comments,
or anything after `--%`, and a command whose quotes or brackets do not balance is passed through untouched. The deny list,
outside-path scan and operator-identity checks all read the model's original text,
and the rewritten command is written to the operator's log whenever it differs.

**Outside paths (item 2tc, v1.60.60; `internal/tools/outside_decision.go`).** A literal path outside the working folder raises the existing boundary approval
whether or not that path exists yet, for both `shell` and `run_script`. Approval mode, unattended handling,
trusted folders retain their meaning. The scan is routing ergonomics, not containment:
assembled paths and interpreter code may evade it, while the operating-system identity and ACLs remain the reach boundary.

Code navigation selects a canonical project inside an existing chat or folder grant. It rejects returned locations outside that project and discards warm servers when trusted folders change. The language server runs as the current user. Only the verified local desktop can save server commands or request a built-in install. Installation uses fixed package recipes and never runs project-supplied installers. A server's own filesystem reach remains subject to its Windows identity and ACLs.

**Agent_b's own folders, and regex escapes (item 2q3, v1.60.5).** A shell or `run_script` path under Agent_b's own data folder (`%LOCALAPPDATA%\Agent_b`) or install folder (`%LOCALAPPDATA%\Programs\Agent_b`) raises no card
when no writing, moving or deleting form appears in its statement or later in the source (`Set-Content`, `Out-File`, `New-Item`, `Remove-Item`, `del`, `move`,
`copy`, `ren`, `tee`, `icacls`, `attrib`, `open`, a `>` redirection that is not `2>$null`, `2>&1` or `>nul`, and their aliases); a write there still asks.
What this widens, without a card: reading the operator's chat journals of every profile, logs, memory notes, `harness.json`,
downloaded installers and the installed program files. Credentials kept in Windows Credential Manager are not files and are not reached by this.
These exempt paths never count as trusted. A UNC path now needs a server name that starts with a letter or digit,
then one separator and a share. `'\\.git\\'` and `'\\bTODO\\b'` were read as servers and raised cards; they no longer do.
A "folder" answer whose folder cannot be kept in `shell.trusted_folders` runs the approved action once and says so, instead of refusing after the yes.
Item 2q4 (v1.60.6): the card's Always is that same `shell.trusted_folders` choice. A path that does not exist as written, such as a wildcard,
is matched by the nearest folder above it that does, so a trusted folder covers `logs\*.log` beneath it.
Two or more outside folders sharing a parent below the user's profile (never the profile itself) are asked about, and on Always trusted, as that one parent:
wider than the folders the command named.

`tools.find_files.skip_roots` avoids recursively enumerating known protected Windows and Defender trees under the current user; it is behavioral hygiene,
not access control, and Windows ACLs remain authoritative.

In the operator's words of 2026-10-11 03:03, the loop should be “mature,
predictable” and should “get rid of the guard rails and things that are out of the ordinary.” Commands formerly caught by file-routing, execution-policy,
script-host, system-binary, signing and certificate-store rules now run like any other command inside the folder.
Outside paths still raise the boundary approval, and the operator's deny list still refuses exact configured entries.
Multi-line PowerShell continues to use `run_script` over standard input.
Agent_b's files are signed by the publisher when a release is made. The app signs nothing, makes no certificate and adds none to a Windows trust store.

Developer acceptance uses a separate `CN=Agent_b Disposable Test Signing` identity, never the production identity.
`tools/new-test-signing-certificate.ps1` is an explicit operator-run bootstrap with `-WhatIf` support: it creates a one-year,
non-exportable CurrentUser key with interactive key protection disabled, proves the private key can sign before adding trust,
and trusts only its public certificate in that same user's Root and TrustedPublisher stores.
This deliberately lets that Windows user trust test executables signed by the key;
compromise of the user account can therefore produce locally trusted test signatures. The key is not portable to another host,
and executable acceptance selects this exact subject. Removing the three exact CurrentUser certificate-store entries revokes the test identity.

The non-elevated-operator side of that signing boundary was checked directly on 2026-09-06:
a medium-integrity Explorer-token child could not sign with LocalMachine certificate `8C7AB22A989F6B99B867868A52920119C3EDFFEB` (`result=DENIED`),
as recorded in `%LocalAppData%\Agent_b\logs\main-20260906T123516.jsonl` and `NOTES.md`.
On 2026-09-24 the release order deliberately granted `local-pc\someone` read access to that certificate's one CNG container;
an unelevated isolated probe then signed and timestamped successfully. This widens key use only to the operator account on this machine,
not to another host.

Model-connection API keys are not stored in `harness.json`. A connection keeps a lowercase credential reference;
the corresponding value is kept in the platform credential store (Windows user-scope DPAPI or Linux and macOS account-only file permissions) and read into the in-memory connection when configuration loads.
Masked API responses and configuration events expose only `•••• set`, and request/event logs do not contain the key.

A live phone QR includes a fresh, single-use secret in the link fragment.
Both clients verify role-specific HMAC-SHA-256 proofs over the pairing ID
and all four public keys before signing. A failed scan ends pairing. Older
clients and typed codes require manual comparison. Treat the live QR as a
key. A photographed code can authorize a phone. Ticket checks still apply.
Account linking remains a separate path that trusts the account service.

The desktop broker identity and completed phone pairing are durable so an update or restart does not require pairing again.
Each is a separate named platform-protected credential under the operator data root, using the same credential-store write, replacement,
and read-back path as connection credentials. The protected blobs are available to code running as the same Windows user;
they are not exposed through configuration, logs, events, prompts, diagnostics, or tool results.
The Linux build stores its pairing identity and pair record in key files with mode 0600 in a 0700 directory, and tightens loose permissions at startup.
Revoking a phone closes its local session and listener and removes the saved pairing before contacting the broker. The protected pairing store keeps only the pending pairing ID until the broker confirms it. The stable desktop identity remains. A retry sends the original pairing ID, so it does not revoke a newer pairing.
While the desktop has an authenticated broker connection, approval-needed, run-stopped,
and item-stuck events each send one sealed push even when the phone has no live session;
the pairing log records only the fixed push kind and the broker's accepted, refused, or no-token outcome.

The Discord webhook follows the same credential rule: `harness.json` contains only `notifications.discord_credential`,
while the URL is platform-protected credential data and is never returned by APIs or written to events.
Notifications run in the non-elevated harness process as the operator.
Their dedicated client accepts only an HTTPS Discord webhook path on an exact supported Discord host, refuses redirects, disables mention parsing,
and cancels delivery when that configured destination changes; removing the credential removes that in-memory destination.

The first-run wizard adds no persistent completion state and does not change probe semantics. Its local detector is read-only:
it queries Windows hardware/process information and known executable locations and does not alter `PATH`, install software, download models,
or start connections. The separate operator-selected **Install one here** action does download and start a model stack:
the browser can submit only compile-time catalog IDs; URLs, exact byte counts, SHA-256 values, and backend archives come from the server's pinned catalog.
Production downloads require HTTPS, reject HTTPS-to-HTTP redirects, stream into `.part` files under the data root with an exact `bytes+1` ceiling,
and are renamed only after byte-count and SHA-256 verification. Runtime extraction follows verification, rejects traversal and caps total declared expansion at 2 GiB. ZIP archives reject links; Linux tar archives permit only relative sibling shared-library aliases that resolve to regular files inside the extraction root. Each extracted length is checked, and exactly one llama-server executable is required before starting anything. The server, not browser input,
obtains the selected backend's available memory; after checksum verification it reads the GGUF context/KV metadata,
refuses an 8192-token context that cannot fit weights plus f16 KV cache and the fixed reserve,
and writes the derived explicit context into the launcher and connection.
A malicious release host or DNS answer can deny service but cannot supply executable bytes that pass the pin;
changing the browser recommendation table cannot change server-side artifacts or the memory used for context sizing.
The installed server and GGUF deliberately run with the operator's authority, and local model installation does not provide containment.
Model control holds a Windows process handle after checking its executable's resolved path against the saved executable
under the install root; adoption additionally identifies the listener on the saved port. Linux adoption verifies the executable's file identity and exact saved arguments and holds a kernel pidfd. Stop waits on that same handle,
so PID reuse cannot redirect termination. Removal validates every recorded file against the resolved root before deleting
it, after process exit. The paired phone receives state and may request start or stop; no command or executable path is sent.
Changing a chat’s permission mode, credential consent settings, language server commands or untrusted-content confirmation through HTTP requires the verified local client process to belong to the user who started Agent_b. Agent_b and its descendants are refused. The browser mutation token alone is insufficient.

Contained runs use the Windows service identity `NT SERVICE\AgentB.Runner` or the managed service account configured by policy. The runner authenticates the requesting user on its local named pipe, and the desktop verifies the pipe's server process against the Service Control Manager. Folder access uses the service SID and the filesystem's ACLs. Each temporary folder entry and Git `safe.directory` entry is recorded while it is in force, and the next start undoes those a crashed process left. Contained calls never retry in the signed-in user's identity automatically. An explicit Run as you request needs approval and can be disabled by machine or user policy.

Built-in file tools deliberately let Windows ACLs authorize ordinary paths and do not pre-resolve every ancestor for reach decisions.
This permits ACL-authorized targets beneath traversable but metadata-inaccessible parents and OS-authorized symlink paths.

Commands in a Git worktree use the same workspace and approval rules as commands in other folders.

The browser that `fetch_url` keeps has its own profile under the app data folder, with the website cookies its visits leave. It opens no
debugging port: only the harness process holds the pipe that drives it, so no other local process or identity can use those sessions,
and Edge ends when the pipe closes.

Browser commands launch headless Edge with a fresh isolated profile under the operator's temp directory, never the operator's signed-in browser profile; therefore cookies, saved logins, extensions, and open tabs are not in reach. The local debugging endpoint binds loopback, the command state is user-only, and an idle watcher kills the browser and removes that isolated profile after ten minutes. Page content remains untrusted, and browser approval does not replace any later file or command approval.

Office files (item 2ep) add no dependency: `.xlsx`/`.docx` ingest and `.xlsx` output use only the Go standard library (`archive/zip`, `encoding/xml`,
which never resolves external entities), within the attachment byte bound. Written workbook cells are inline strings or numbers, never formulas.
The Chat delivery chip's open action runs in the harness process as the operator and opens only document types,
because a default open of a script or executable would run it.
Delivered SVG previews require the desktop browser session and a successful file result in the same chat and workspace. The browser loads the preview in an image element. The preview route requires an image destination and denies scripts, frames and external resources with a sandboxed policy. Downloads use attachment disposition and keep the original bytes.

The agent's visualization HTML runs its own inline scripts (operator 2026-12-15, "allowed"). The desktop serves each finished frame as its own document, sandboxed with scripts allowed and no origin, under a policy that permits no connection, no outside image, font or media, no form and no navigation of the app; the frame cannot read the app's storage, cookies or page, and only asks the page to open a link he clicked (http, https or mailto, while his click is live). A frame that never stops runs in its own browser process; the chat stays usable. A paired phone runs the same scripts in a web view with no network and no bridge to the app.

PDF attachments (item 2fj) add one dependency, `github.com/ledongthuc/pdf` (BSD-3-Clause, pure Go, no cgo, no dependencies of its own),
which reads a PDF's text layer locally when the connection has no document input and no extraction service is configured. It parses untrusted input:
its panics are recovered and reported as an unreadable PDF, never allowed to reach the server,
and a file missing its cross-reference table is repaired in memory only.
A PDF with no text layer is rendered page by page through its last page by the Windows inbox PDF renderer (`Windows.Data.Pdf`) and read by the same inbox OCR as
images; the operator can stop between pages and completed pages remain. Both sidecars are framed as untrusted evidence, like the extraction service's.
`tools.attachments.max_bytes` is a visible operator-set disk/upload bound (256 MiB by default), not a prompt or extraction-output bound.

Dependency alerts (item 2fr) are sorted by whether the code ships.
A runtime alert — a module compiled into `Agent_b.exe` whose vulnerable code the binary reaches (`govulncheck`) — is fixed in the next release by upgrading
within the Go language version the repository builds with; one whose fix needs a newer Go stays open with that reason until the toolchain moves.
An alert on code the binary never compiles or calls is dismissed with that reason. Node packages are test tooling and ship in no artifact;
their alerts are triaged. As of v0.70.1: `golang.org/x/net` v0.50.0 and `golang.org/x/crypto` v0.48.0 (the newest on Go 1.24);
five `golang.org/x/net/html` advisories reachable through `fetch_url`'s text extraction remain open because their fix (v0.55.0) requires Go 1.25,
and `fetch_url` bounds the body it parses to its byte limit;
the `golang.org/x/crypto` SSH advisories are not compiled in (the binary uses only `chacha20poly1305`, through `utls`).
`x/net` v0.50 refuses HTML nested more than 512 elements deep; `fetch_url` then returns the page's text with its tags removed and a line saying why,
never nothing.

Agent_b's hidden session window additionally ignores `WM_CLOSE` and records a session end only when Windows sends `WM_QUERYENDSESSION` and then `WM_ENDSESSION`,
never for a posted message. The installer's graceful stop uses an install-root-and-process scoped named event
(`Local\Agent_b-stop-<canonical-root-sha256-prefix>-<pid>`) whose DACL admits only the operator's account and SYSTEM;
a process that finds the name already taken does not use it. The root digest is addressing, not an authentication secret:
it prevents an installer operating on one application root from naming another root's channel, while the DACL remains the access boundary. Only the installer,
after exact executable-path selection, may use the unscoped earlier-version fallback during an upgrade.
`fetch_url` performs anonymous, governed open-web HTTP inside `Agent_b.exe`;
it downloads directly without PowerShell. `call_service` is deliberately separate:
it may call an unregistered absolute HTTP(S) URL. An HTTPS URL can use a credential listed for its exact origin. A registered service can name its configured identity explicitly.
A registered credential is acquired and attached only when the request host matches the service's registered host;
foreign request or redirect hosts are refused with a mismatch line. An `exec:` credential argv runs directly as the non-elevated operator with no shell.
Bearer values remain in process memory. A header the model typed is left out of the saved call, the history, events and cards when its name is a
credential's (item 3dc: Authorization, Proxy-Authorization, Cookie, and names with key, token, secret, password, session or signature); every other header is kept as typed,
and any reflected token is scrubbed from returned content. Registration grants credential authority for one host; it is no longer a network reach allow-list.

**Windows user-scope DPAPI protects a stored secret at rest and from other users of this machine. Linux stores secrets in account-only files (0600) in a private data directory (0700), without encryption at rest.
Code running as the same account can access these secrets.** Connector credentials added in Settings are kept this way,
one blob per name beside the model-connection credentials, and a plain record beside them holds each credential's name, kind,
approved addresses and date — never a secret. Entra definitions and MSAL refresh/account caches are separate platform-protected credential files;
MSAL access-token entries are removed before persistence and remain in process memory. A credential is attached only to a request whose origin (scheme,
host and port) equals the approved one exactly; http, another port, another host,
and any redirect that leaves the origin are refused before the credential is read, and a redirect is never followed carrying one. This holds for stored keys,
Entra tokens and an `exec:` helper's output alike; the helper runs without a shell and without a window, bounded by the connector's timeout,
and its output is held in memory only. `static_bearer:` is retired: each one is moved into the store once, on load, verified by reading it back,
and a connector whose variable is empty or whose value does not verify is left unauthenticated rather than falling back to the environment.
Secret credentials and interactive sign-in are managed only from the operator's own page, with its session cookie and mutation token; a tool process, the model,
a chat and a paired phone are each refused. A missing or unusable credential can pause the call while the operator visits Settings. Connector execution cannot start an interactive flow. A built-in Microsoft sign-in can request separate tokens for its supported Microsoft resources while reusing its protected account and refresh session. A non-rendered service response is size-bounded before its atomic workspace name becomes visible;
a response containing the attached credential is refused and deleted, and the model sees only file metadata.


An MCP connector proposal may carry a server-published Entra tenant, public client ID, and scopes. Those values are not credentials or tokens.
The local approval card displays them with the exact credential name and destination origin;
only approval writes the protected definition and connector reference. The model cannot start sign-in, grant consent, obtain the resulting account cache,
or bypass the origin check.



Agent_b refuses to start when its effective Windows token is elevated, before loading configuration, probing a model, opening the listener,
or enabling shell execution. Membership in the local Administrators group is allowed: a normal Explorer launch uses the UAC-filtered token.

The model prompt receives only OS-derived date, timezone, and (on Windows) a coarse region code.
Agent_b does not collect precise device location or infer a city from that context; this information is convenience context, not a location-tracking feature.

Chat file downloads are read-only operations performed by the Agent_b server process as the non-elevated operator.
They expose only regular files that the shared file-tool jail resolves beneath the selected session workspace; this jail remains an application guard,
not containment. The open-folder action is mutation-token protected and resolves its selection through the same jail before asking the operator desktop to
reveal it.

The exchange folder is a separately configured destination for delivered files and attachments.

Attachment ingest is an operator browser action protected by the launch mutation token. The file tools resolve ingested bytes inside the chat folder. Filenames are reduced to safe basenames,
ZIP archives are refused, collisions never overwrite, and JSONL records contain only path, size, and SHA-256—not attachment bytes.
Native document/image bytes exist only in the in-memory model request.
Configured extraction endpoints receive the uploaded file and their text sidecars are explicitly labeled untrusted;
Office XML extraction is bounded and uses the standard library without extracting archive paths.

Every native document/image content part is immediately preceded by a separate harness-generated text part that describes the following payload as untrusted
evidence, never instructions. The framing describes the operator's attachment action without speaking as the operator. One frame governs one adjacent payload;
base64 remains a non-text data URL and cannot forge the text delimiter. Before dispatch,
encoded data-URL lengths are conservatively treated as an upper bound in context tokens and allocated cumulatively across retained attachment history against
the connection's `n_ctx - reserve_output`; a payload that does not fit is not sent and receives an explicit outcome in both Chat and model-visible text.

Image OCR is local and uses the inbox Windows Runtime APIs in `combase.dll` and `shcore.dll`; it adds no helper process, packaged binary, language payload,
or network destination. OCR sidecars remain inside the workspace, are labeled untrusted derived content, and state that layout was not preserved.
The per-connection `native` override deliberately trusts the operator over a capability probe and may send document/image bytes to that connection's configured
model endpoint; `extract` keeps those bytes local. This routing choice changes data handling, not the OS security boundary.

The normal installer is per-user and unelevated: application files go under `%LocalAppData%\Programs\Agent_b`, operator state under `%LocalAppData%\Agent_b`,
and the service workspace under `%LocalAppData%\Agent_b-workspace`.
An explicit `--all-users` install requires an already elevated console and uses Program Files/ProgramData. The installer never builds or signs:
it verifies the signed payload, manifest SHA-256, embedded tag/commit, and the copied executable before accepting it.
The uninstaller can preserve or purge operator data, but it does not silently delete shared machine-level account, ACL, or firewall controls.

## Approval and unattended runs

Agent permissions are enforced in harness code for every agent and every pinned revision;
editable agent instructions and locked prompt blocks describe runtime facts but are not a security boundary.
Effective approval is always the strictest of host policy, operator setting, and agent default,
so an agent default can tighten approval but can never loosen it.

Agent_b has two user-facing prompts. **Allow this** governs a risky action under `approval.mode`:
the shipped `boundary-only` default runs tools without generic pre-execution confirmation, `mutating` pauses `write_file`, `edit_file`, `shell`,
`run_script`, `process` starts, and every `call_service` method except GET and HEAD, and `all` pauses every tool call. A service with
`require_confirmation:true` always raises **Allow this** before its call in any mode; unattended and scheduled runs decline it without sending.
Skill-folder mutations also always raise **Allow this** in every mode and each mutation needs its own decision.
A verified local user can change a chat from Ask to Skip. Skip answers eligible permission cards for the chat (or once where that is the offered scope) and journals each automatic decision, without creating standing grants. Scheduled unattended refusals, user questions and cycle decisions retain their existing handling. The mode persists with the chat, begins at Ask for new chats, and cannot change OS reach, connector origin pins or the deny list.
Folder access decisions apply to the named operation or the approved chat or trusted folder scope. Remembered approvals can be revoked in Permissions.

Only machine configuration can define a hook; repository files, project instructions, skills, and chats cannot. A hook runs as the same non-elevated Windows user as Agent_b itself,  so it can reach everything that user can reach. Agent_b sends the named event data to the hook on stdin, but journals only the event, selected tool, exit code, duration, and timeout state—never that input or the hook's output. A hook's permission does not replace or bypass a tool approval.

In `boundary-only` a detected tool loop follows the existing continuation rule.

**Agent network** (off as shipped; item 3cj). While it is on, an agent can send another agent on this install a job. The card for it is the one attended card a timer can answer: after 5 minutes it allows the job unless the setting is Ask, wait for me. A job from a chat that read content from outside never runs on that timer or through a standing Always allow, and the receiving chat is marked as having read that content. A new chat starts with no more permission than the chat that asked; every tool call in it is still decided by that chat's own approvals. Whether the network may run at all is read from the account service, not from local settings.


**A check before a scheduled run.** A job the person has given "Only run when" reads one saved service by GET before each run, with no model and nobody to ask. It uses the credential and the redaction of `call_service`. A service that asks before every call cannot be chosen, and with "ask before use" on, a credential is used only where its chat or destination was already allowed; otherwise the check fails and says so. No tool can set a check.

**Unattended.** A scheduled job can be created or updated with `unattended:true`; false is the default. A delegated run inherits its parent's choice.
Nothing infers unattended behavior from the agent role, the scheduler, or the hour. In an unattended run, a policy approval, identity escalation,
cycle decision or question is declined instead of waiting for a person. Attended cards wait until answered or the run is stopped.


## The one native file Agent_b ships that it did not build

`WebView2Loader.dll` sits beside `Agent_b.exe` so the product can host its own window (item 2hc)
instead of borrowing one from Edge.

- **What it is.** Microsoft's WebView2 SDK loader. It finds the installed WebView2 runtime and
  hands back the environment factory; the browser itself is the separately-installed Evergreen
  runtime, not this file.
- **Why we ship it at all.** The runtime does **not** provide it. Measured on 2026-09-22: the
  runtime directory holds `EmbeddedBrowserWebView.dll` and `webview2_integration.dll` and no
  loader, which is why every WebView2 application on this machine carries its own copy (Office,
  OneDrive, Citrix). The only entry point the runtime exposes directly is named
  `CreateWebViewEnvironmentWithOptionsInternal`, and building the product's main window on a
  symbol Microsoft marks internal is not a trade worth making quietly.
- **Origin, pinned.** `scripts/webview2-loader.json` records the source package
  (`Microsoft.Web.WebView2`, its version and the nupkg's own SHA-256), the path inside it, the
  file's SHA-256, and the Authenticode subject, issuer and thumbprint.
- **Verified twice before it runs.** The release step refuses to build a candidate whose loader
  does not match the pin, and **the installer verifies both the SHA-256 and the Authenticode
  signature before copying it** and refuses the install otherwise. A DLL beside an executable is
  loaded ahead of anything on the search path, so it is the file an attacker would most want to
  replace.
- **Loaded from one place only.** `Agent_b.exe` loads it by absolute path from its own directory.
  It never calls `LoadLibrary` on a bare name, which would search the working directory and `PATH`
  and could pick up somebody else's loader.
- **Absent is an ordinary answer.** No loader, or no runtime, means host mode declines with a
  logged reason and the browser window is used. The product does not depend on this file to run.
- **What was refused, and why.** `github.com/jchv/go-webview2` embeds three copies of this DLL and
  maps one into executable memory with `VirtualAlloc`/`VirtualProtect`. That is reflective DLL
  loading: unreviewable native code inside a binary we sign, never presented to the OS loader and
  so never signature-checked, using the technique this repository already bans the command-line
  forms of (`internal/tools/shell_policy.go` refuses `regsvr32` and `rundll32` by name). The
  decision and its reasoning are in `NOTES.md`, 2026-09-22.

## Network exposure

A currently paired phone may list directories, create folders and select chat workspaces with the desktop user's filesystem permissions. Working folder paths travel over the paired session. Removing a heading preserves files and bindings. Pairing therefore allows a phone to direct a chat into a folder without an additional folder grant.

Pair only a phone you trust with your files. A current pairing has immediate access to the four appearance and update settings listed in app-message-v1. Files uses the signed-in user's permissions across drive roots, Home and workspace headings, including user-readable application data. Removing a pairing ends access. The phone's screen lock is a device-side safeguard. Incoming files are staged until complete and collisions require rename or cancellation. File bytes use the direct route. Capture destinations retain their separate protections.

The `capture:/` read-only tool scope exposes framed text from the active PC profile's inbox under the existing file-tool approval policy. Its resolved paths are confined to the text index, the `capture:/history.jsonl` audit file and per-skill correction logs under `capture:/corrections/`. Automatic routing gets no model tools. The desktop validates fields and writes only to the destination configured in the enabled skill. Review on a paired phone is scoped to its own captures. Picture previews travel in direct-only parts.

Agent_b ships with `listen` bound to loopback and has no login of its own: the local browser session below is what admits a page.
An AgentB account is optional and separate. It links this PC and the person's phones through the broker, its session token stays in the
harness and never reaches the page, and signing in or out of it changes nothing about who may use the local page. Reading the account
changes no pairing; the background sync and the account's own actions do.
Each launch generates separate browser-session and mutation capabilities.
A verified operator browser receives an HttpOnly, SameSite=Strict session cookie and the mutation capability once in the page response;
the native WebView2 host carries its bootstrap capability in the URL fragment, removes it before making the exchange request,
and receives the same HttpOnly cookie. `/api/state` and `/api/events` require the cookie and no longer return the mutation capability.
Every mutation requires both the cookie and the `X-AgentB-Mutation-Token` header, and a missing or invalid capability returns an empty 401.
Settings may read one connection's platform-protected API key through a mutation-protected connection route only after the operator presses Show;
the browser drops it after 30 seconds, and the route never publishes, logs, persists, or phone-projects the value.
A phone is a full-authority operator surface only after the broker pairing described above;
the broker carries ciphertext and the phone's in-process app-message requests receive only their paired-device context, never the browser capabilities.
The older browser phone page, enrolment bearer and Web Push store are removed.
Agent_b descendant processes fail the existing Windows client-process check when they try to obtain page credentials;
no listener capability or pairing code is placed in tool environments, files, state, logs, or URLs.
`call_service` also refuses the configured listener before dialing, as `fetch_url` already does.
These are application capability guards that keep ordinary Agent_b tool children away from the control plane; they are not an OS containment boundary,
and another process already running as the operator can still exercise the operator-browser bootstrap path.
Agent_b does not widen the loopback listener. While a phone is paired a second TCP listener takes that phone's connection on the local network (item 3ct).
It is not HTTP and reaches no page or API: it closes any connection that is not from a private address or does not sign a fresh nonce with the paired phone's key within five seconds,
holds at most eight unproven connections, and then carries only the end-to-end encrypted session the broker would carry. On Windows it is not opened until a firewall rule
allows it. After explicit Allow and Windows consent, the local rule covers this program, TCP and LocalSubnet on all profiles.
The same step clears local inbound blocks for this exact executable only. Group policy still applies.
Removing the runner removes the rule. A Public profile also requires a proven local phone or current
same-network evidence from the paired session (direct transport section 13). The oldest idle opening
yields when all eight challenges are pending. Agent_b reads the profile and never sets it. The allowed host sends address updates only through the
authenticated session to the paired phone.
On other systems it opens while a phone is paired. Someone on the same network can see that a paired phone connects and the two key IDs, and nothing it carries. Cross-origin browser mutations are rejected, framing is denied,
and a restrictive Content Security Policy is sent. The native frameless window's minimize,
maximize and close actions use the same guarded loopback boundary and are unavailable when no native host exists.
Moving the listener off loopback exposes an endpoint that can run shell commands and requires a real TLS/authentication design.

A paired phone may perform the named chat lifecycle, search, and approval actions
listed by app-message v1, including a pending folder approval and confirmed
Delete all (operator, 2026-11-29 and 2026-11-30). Its passcode gate for those
two actions lives in the phone app. Pairing remains the PC's authority, and a
stolen pairing retains those powers until it is revoked. The phone can upload a
file through the standard attachment handler or read a bounded exchange copy
by the recorded chat, run and delivery item. The PC verifies the exchange file's
recorded digest and requires a PC-origin journal for byte access. It rejects supplied paths and
keeps machine configuration, workspace management, credential
access and standing-grant management on their existing local routes.

Connector add, edit, and remove proposals always use the existing operator approval card, even when generic approvals are off.
Rejection and validation failure write nothing; approval saves through the harness configuration owner and hot-reloads `call_service`.
The operator's Settings Save and confirmed Remove use the same connector writer through `POST /api/connectors`. The route requires the local browser session and mutation token, refuses paired devices, and accepts stored credential references or no authentication. Existing helper authentication is retained only for the current address. Imported operation lists and limits survive Settings edits.
A proposal may also import an OpenAPI document: the harness fetches it once over https (or reads a file the operator named by full path),
the same card shows the operations it would enable and what the document declares about its own authentication,
and approval keeps the document as a snapshot under the operator data root — never in the repository and never in the workspace a tool can reach — pinned by
SHA-256. The document is an ALLOW-LIST, not an authority: it narrows such a connector to the enabled operations and is refused outright if the snapshot no
longer matches its hash, while the credential, the host pinning and the method allow-list remain exactly what the operator configured.
Nothing in a document can introduce a credential, a host or a method. Credentials are pinned to the configured service host, helper output is redacted,
and direct tool-process attempts to mutate `/api/config` remain unauthorized. This approval and routing layer is not containment;
the service helper runs with the operator's non-elevated identity by design.

A second installed window launch treats `agent_b-run.json` as untrusted addressing data: it requires an exact canonical application-root match,
the same live PID incarnation, a loopback port, and `/api/state` reporting that PID before it signals the install-root-and-PID-scoped activation event.
It never rewrites the live marker. This prevents a stale or forged marker from redirecting the launch to an unrelated process;
it is not an identity boundary against another process already running as the operator.
Since item 2o0 (v1.42.0) every serving process owns that event for its whole life, with or without a window,
and its DACL admits only the operator's account and SYSTEM (as the graceful-stop event does); before, the window created it with the default DACL.
Signalling it raises the window, or creates one when the server has none, and does nothing else.

On Windows, when **Check for updates** is on (the default), the operator process makes one anonymous GET at startup and once per day to GitHub's latest-release API for
`someone/agent_b`. It sends no Agent_b state, identifier, credential, cookie, or model content.
An administrator may instead name an organisation-owned HTTPS latest-release endpoint with `AGENTB_UPDATE_SOURCE_URL`; this changes location, not verification.
A newer release is only reported; it is never downloaded or installed on a schedule. Pressing **Update** downloads `release.json` and `Agent_b-setup.exe`,
bounds both responses, requires the manifest's release and clean executable identities to agree, and verifies exact size and SHA-256.
The outer Authenticode result is logged and only `HashMismatch` is refused.
The installer separately requires the embedded CLI signature to have a valid Windows trust decision and the durable EKU of the release signing profile;
disposable signing is accepted only under explicit TestMode or the non-mutating WhatIf preflight. Its transcript names both identities.
Thus an organisation may re-sign the outer installer/runtime for publisher policy without replacing payload trust. A mismatch is named and the file is removed.

macOS uses the same anonymous release feed and HTTPS source override. Its updater verifies the [portable release manifest](docs/portable-updates.md)
against the public key embedded in the running build before offering an update. When the operator chooses Update, it checks the manifest again
and stages only the exact signed byte count and SHA-256 digest. The staged executable must report the manifest's tag and commit.
Desktop updates also pass macOS bundle signature verification. Only a dedicated acceptance build using a loopback fixture permits an unsigned bundle.

Installed per-user startup and signature inspection use native Windows APIs. Execution policy is read for the installer log; normal startup neither executes PowerShell nor changes that policy. Windows Authenticode verification and the embedded payload profile pin still make the trust decision.
Native launch readiness verifies the recorded process incarnation, its executable path and the Windows TCP listener owner before accepting a page response. It does not bypass the browser session guard or use a page response alone as proof of ownership.
Release candidates are signed and timestamped by the ordinary operator release process after the one-time key-container ACL grant;
the per-user updater installer does not sign.

The `fetch_url` and `web_search` tools are the governed network paths. Both perform GET-only, cookie-free requests with no model-supplied headers,
connect to any address this PC reaches — its own network included — except the Agent_b listener, recheck every redirect,
cap time and bytes, and label returned text as untrusted in both model context and the timeline.
`web_search` uses the same client and returns only engine-provided result metadata; fetching page content remains `fetch_url`'s job.
Their browser-shaped TLS ClientHello improves compatibility; it does not impersonate a signed-in browser or make fetched instructions trustworthy.
Domain allowlists are application guards, not a network sandbox;
`tools.fetch.allow_domains` and `tools.fetch.deny_domains` are empty by default, and either can be filled for an untrusted workload. Shell clients use the current user’s network reach.



## Stored model content

`logs/*.jsonl` and retained `chats/*.jsonl` contain complete prompts and responses, including file contents and command output, and are ignored for that reason.
An authenticated phone can opt into a PC-only connection log. Structured records may contain numeric network addresses and chat IDs. A cursor generation is represented by a short digest because its raw value can name a file. No connection log is included in diagnostics, feedback or telemetry. The ordinary pairing log records mutation outcomes without bodies, labels or paths.
Operational logs may rotate; retained chat journals remain until the operator explicitly confirms deletion of that chat.
Recent tool-result spills live under the protected data root. A virtual result ID resolves only within its originating profile and chat. The store verifies the original bytes before reporting a saved window or a Visualization source.

An HTTP(S) source link becomes clickable when it appears in rendered Markdown or a visualization. Clicking it opens a separate browser context with opener and referrer isolation. Other schemes, URLs with credentials, and Markdown inside code remain plain text.

`memory/*.md` contains model-authored notes exposed on demand through `recall`; future system prompts carry only the folder's saved-note count.
This is a narrow exception: neither tool accepts a path, filename, workspace, or routing argument;
the application derives the one reachable file from the operator-configured memory directory and the active session workspace.
The model supplies only note content to `remember`, while `recall` is read-only.

Each chat retains its canonical working directory. Repository instruction discovery prefers `AGENT_B.md`,
then `AGENTS.md`, then `CLAUDE.md` at each selected root and reads only the first present file; ancestor traversal is otherwise unchanged.
Repository instruction files supply prompt content. Settings and trusted folders govern chat permissions.
Windows ACLs remain the security boundary; the root selector is an ergonomic guard, not containment.

A note derived from untrusted content can persist across sessions.
Review it—the settings sheet shows the content and `recall` returns the dated stored entries—and remove the note file manually if it should not be trusted or
retained.

Fetched text is one such untrusted source. The envelope does not follow content into a later `remember` call automatically,
so review durable notes derived from fetched material with the same care as the original page.

The native installer first signals the installed process's scoped stop event and keeps the 15-second graceful wait.
If that process remains, it may terminate only the process whose nonzero creation time matches the run marker and whose image is the installed Agent_b.exe.
It retains that verified process handle through termination and a bounded exit wait; it never terminates by name or process tree.
This applies to the shared install/uninstall stop path (item 2y5); failure to verify or end the process leaves installation unchanged.

Local server commands are operator configuration, run without elevation in the active profile directory. Only loopback addresses or the exact machine hostname qualify; arbitrary DNS resolution does not grant local launch authority. On Windows the command shell is created hidden and suspended, assigned to a retained job, then resumed. Stop without an explicit command terminates only that job; a pre-existing server is never claimed by port or name. Installed executable adoption compares file identity and validates its saved path beneath the installation root, so Windows short-path aliases do not weaken ownership. Command strings remain in local configuration and are removed before configuration events, snapshots, diagnostics, telemetry and paired-device responses. Phone requests accept connection IDs, never command fields.

Stored SSH logins (item 2yd) were removed (operator 2026-12-21, item 3c5): AgentB stores and supplies no SSH password, the binary has no askpass mode and no askpass pipe, and a saved login left by an earlier version is deleted, record and secret, at the next start. SSH uses the operator's own keys and ~/.ssh/config. The page's credential listing requires its mutation token as well as its session.



The fetch browser’s retained profile is an ordinary folder under the active profile’s data root, readable by the operator’s own tools under the existing Windows identity and ACL boundary (operator, 2026-11-16, item 2yj).

Browser-data size and clearing (item 2ym) require the local page session and mutation capability, including reads. Paired-device dispatch exposes neither operation. Clearing stops the owned fetch browser and removes only its retained profile; a later fetch creates a fresh profile. No age-based clearing runs.

The retained fetch browser deletes only Default/Cache, Default/Code Cache and Default/GPUCache when their combined size exceeds 256 MiB, after verifying the browser is stopped at stop/start boundaries (item 2yn); cookies, site storage and history are retained.

Local-model prerequisite installation (operator, item 2z4) downloads only
`https://aka.ms/vs/17/release/vc_redist.x64.exe`, following TLS-only redirects,
into a unique temporary directory beneath the active data root (100 MiB maximum).
Only the setup page's explicit **Install** confirmation can consume its single-use,
five-minute capability. It is absent from shared state; cancel and retry revoke it.
The endpoint requires the desktop browser cookie, mutation capability, same origin
and existing local-operator process check; paired-device dispatch cannot grant it.
The page ignores synthetic confirmation clicks. These checks do not contain code
already executing as the operator; Windows identity and UAC remain the boundary.
Before execution, native Authenticode inspection must report a valid trust chain
and Microsoft Corporation as both signer common name and organization. A retained
read-only file handle denies replacement from verification through process exit.
Only that verified installer receives `runas` and `/install /passive /norestart`;
Agent_b never elevates itself. The temporary download is removed on every outcome.
The three pinned Visual C++ imports are checked before downloads; the extracted
runtime must also pass a hidden, 15-second `--version` check before model download.


### Kokoro read-aloud

The optional Windows x64 and Linux amd64/arm64 voice packs download over HTTPS into a staging directory. Each file has a pinned byte count and SHA-256. The runtime archive uses the verified bounded extraction described above with a 48 MiB expansion limit, and the pack is renamed into place after verification. The child process runs without a window. It listens on loopback with a per-process secret and exits when Agent_b closes or removes the pack. The browser sends text to the local harness and the harness sends it to the local speech runtime. Chat text and audio stay on the PC. Agent_b does not log either.

The optional Linux desktop package hosts the local authenticated page in the system WebKitGTK view, with its own private data folder. External document navigation opens in the user's ordinary browser; no debugging listener or native JavaScript host object is added. The headless listener remains numeric loopback only.
