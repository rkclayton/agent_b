# Security

Agent_b executes shell commands selected by a model. Use it only where that authority is acceptable.

Completed scheduled runs can retain the exact user text sent to the model, including selected
skill instructions, in the local chat journal. The authenticated desktop route exposes it on
demand. Paired-phone routes and chat search omit the text.

Profile skills are operator-owned instructions. The harness reads their enabled index and serves explicit file-tool requests inside the active
profile's `skills` folder with its own non-elevated identity. Every file, shell, script, or process mutation under that root raises the existing mutating
approval card even when generic approvals are off; the card names the skill and path and carries the proposed change. A denial writes nothing. This routing is not containment.
Enabling a third-party skill trusts its instructions, while scripts it names retain the ordinary shell identity and approval policy.

## Workspace and shell boundary

Relative file tool paths start in the chat folder. Windows identity decides filesystem reach.

The two saved-result names under `.agentb-tool-results` can refer to the current chat's private
result segments in app data. The harness reads those generated segments for `read_file` without
granting the service account access to other app data.

Visualization resolves successful authorized file, web and service results from the same chat. It uses
the recorded tool outputs, including the already redacted service response. The Excel export requires
the desktop browser session and uses the cells retained with that visualization. Workbook text values
use literal cells, including text beginning with a formula character. Visualization does not open
source paths or make network requests. A saved range must match its recorded digest before use.
Source strings render as text, and links require an absolute HTTP(S) URL without credentials.

The service account can traverse the data root. Explicit recursive Modify grants cover the profile scratch and chat working folders. Configuration, credential storage, operational logs, retained journals, and memory remain outside the account’s reach. Selecting an external chat folder grants Modify on its canonical path while the service identity is enabled. Removing the folder revokes the explicit service-account grant there and prevents chats bound to that folder from starting another submission. Inherited access and grants on other folders still follow Windows ACLs.

A folder change requested during a run waits for the worker to return. The pending choice leaves the current tool workspace, approval path, and service-account grants in place. Before committing the new binding, the harness checks the canonical folder and honors any grant revoked during the wait. Existing chat files stay in their original locations.

With the service identity disabled, built-in file tools run directly with the non-elevated operator's OS reach. With the split enabled,
those tools impersonate the configured low-privilege Windows account and raise **Run as you** only when that identity is denied or unavailable.
With **Ask before running as me after reading untrusted content** enabled, an exposed chat needs a fresh one-time confirmation before either shell tool starts under the operator's identity. The prompt names the operation, arguments and working folder. A folder grant or operator session leaves that check enabled. The setting defaults on and an explicit opt-out persists. A reply from a service saved in his settings — typed there by him, or proposed by the agent and applied only through his approval card — does not expose the chat (operator ruling, 2026-12-07, item 359), so text an outsider wrote into such a service reaches a command with no card; web pages, search results, fetched addresses, attachments, saved tool results and calls that name an address rather than a saved service still expose it.
The separately governed `shell` and `run_script` literal-path card remains:
a command naming a path outside the working folder can hold for one exact operator retry, its card names the paths it found (up to twelve, then a count),
and a run_script card carries the source. Its fourth choice persists the resolved parent folder in `shell.trusted_folders`;
that folder and resolved descendants bypass later outside-folder cards in every chat and, with the split on, deliberately run as the operator.
Link and junction targets are resolved before matching, so an escape from a trusted tree is not trusted.
Only the authenticated local Settings page or this explicit card decision mutates the list. This is routing ergonomics, not containment;
assembled paths and interpreter code may evade the scan. The shell itself is not jailed: the session root is only its initial working directory,
and it can change directories, use absolute paths, invoke network clients, and run any program available to its active token.
Service-account ACLs constrain what tools can reach, not what they can do with reachable resources. The wrapper kills shell process trees on timeout,
checks a small configurable denylist, and logs complete calls and results. [Windows host hardening](docs/HARDENING.md) reduces blast radius;
it is not an OS sandbox.

**File-tool reach (item 2jt, v1.9.0; `internal/tools/file_identity_windows.go`).** The tool receives the running identity's ordinary filesystem result:
content or listing when allowed, and the OS not-found or access-denied result otherwise.
With the service split disabled this exposes any file content the non-elevated operator can open; with it enabled,
the service account's ACLs remain the boundary and an access denial may be retried only through the existing operator decision.
Registration with an enabled service identity fails if Windows refuses to grant access to the exact repository.

**The shell's interpreter (item 2gb, v1.0.1; `internal/tools/shell_dialect.go`,
`internal/tools/interpreter.go`).** The shell tool and `run_script powershell` run PowerShell 7 when it is installed machine-wide
(`%ProgramFiles%\PowerShell\7\pwsh.exe`, or the ProgramW6432 and 32-bit equivalents), and otherwise the configured Windows PowerShell.
The interpreter is never taken from `PATH` or from a per-user location such as `%LOCALAPPDATA%\Microsoft\WindowsApps`:
anything a non-admin can write there would become the process every shell call runs, including the calls that run as the operator.
On a 5.1 host the model's top-level `&&` and `||` are rewritten before execution; the rewrite never touches quoted text, here-strings, comments,
or anything after `--%`, and a command whose quotes or brackets do not balance is passed through untouched. The deny list,
outside-path scan and operator-identity checks all read the model's original text,
and the rewritten command is written to the operator's log whenever it differs.

**Outside paths (item 2tc, v1.60.60; `internal/tools/outside_decision.go`).** A literal path outside the working folder raises the existing boundary approval
whether or not that path exists yet, for both `shell` and `run_script`. Approval mode, unattended handling,
trusted folders and service identity keep their existing meanings. The scan is routing ergonomics, not containment:
assembled paths and interpreter code may evade it, while the operating-system identity and ACLs remain the reach boundary.

Code navigation selects a canonical project inside an existing chat or folder grant. It rejects returned locations outside that project and discards warm servers when shell identity or trusted folders change. The language server runs under the selected file identity. Only the verified local desktop can save server commands or request a built-in install. Installation uses fixed package recipes and never runs project-supplied installers. A server's own filesystem reach remains subject to its Windows identity and ACLs.

**Agent_b's own folders, and regex escapes (item 2q3, v1.60.5).** With the service identity disabled,
a shell or `run_script` path under Agent_b's own data folder (`%LOCALAPPDATA%\Agent_b`) or install folder (`%LOCALAPPDATA%\Programs\Agent_b`) raises no card
when no writing, moving or deleting form appears in its statement or later in the source (`Set-Content`, `Out-File`, `New-Item`, `Remove-Item`, `del`, `move`,
`copy`, `ren`, `tee`, `icacls`, `attrib`, `open`, a `>` redirection that is not `2>$null`, `2>&1` or `>nul`, and their aliases); a write there still asks.
What this widens, without a card: reading the operator's chat journals of every profile, logs, memory notes, `harness.json`,
downloaded installers and the installed program files. Credentials kept in Windows Credential Manager are not files and are not reached by this.
These exempt paths never count as trusted: with the service identity on, nothing changes. A UNC path now needs a server name that starts with a letter or digit,
then one separator and a share. `'\\.git\\'` and `'\\bTODO\\b'` were read as servers and raised cards; they no longer do.
A "folder" answer whose folder cannot be kept in `shell.trusted_folders` runs the approved action once and says so, instead of refusing after the yes.
Item 2q4 (v1.60.6): the card's Always is that same `shell.trusted_folders` choice. A path that does not exist as written, such as a wildcard,
is matched by the nearest folder above it that does, so a trusted folder covers `logs\*.log` beneath it.
Two or more outside folders sharing a parent below the user's profile (never the profile itself) are asked about, and on Always trusted, as that one parent:
wider than the folders the command named.

`tools.find_files.skip_roots` avoids recursively enumerating known protected Windows and Defender trees under either identity; it is behavioral hygiene,
not access control, and Windows ACLs remain authoritative.

In the operator's words of 2026-10-11 03:03, the loop should be “mature,
predictable” and should “get rid of the guard rails and things that are out of the ordinary.” Commands formerly caught by file-routing, execution-policy,
script-host, system-binary, signing and certificate-store rules now run like any other command inside the folder.
Outside paths still raise the boundary approval, and the operator's deny list still refuses exact configured entries.
Multi-line PowerShell continues to use `run_script` over standard input.
The release publisher's signing checks and Settings › Security remain separate operator-owned workflows; removing tool-layer refusals does not change them.

Developer acceptance uses a separate `CN=Agent_b Disposable Test Signing` identity, never the production identity.
`tools/new-test-signing-certificate.ps1` is an explicit operator-run bootstrap with `-WhatIf` support: it creates a one-year,
non-exportable CurrentUser key with interactive key protection disabled, proves the private key can sign before adding trust,
and trusts only its public certificate in that same user's Root and TrustedPublisher stores.
This deliberately lets that Windows user trust test executables signed by the key;
compromise of the user account can therefore produce locally trusted test signatures. The key is neither reachable by `agentb-svc` nor portable to another host,
and executable acceptance selects this exact subject. Removing the three exact CurrentUser certificate-store entries revokes the test identity.

The non-elevated-operator side of that signing boundary was checked directly on 2026-09-06:
a medium-integrity Explorer-token child could not sign with LocalMachine certificate `8C7AB22A989F6B99B867868A52920119C3EDFFEB` (`result=DENIED`),
as recorded in `%LocalAppData%\Agent_b\logs\main-20260906T123516.jsonl` and `NOTES.md`.
On 2026-09-24 the release order deliberately granted `local-pc\someone` read access to that certificate's one CNG container;
an unelevated isolated probe then signed and timestamped successfully. This widens key use only to the operator account on this machine,
not to the service identity or another host.

Model-connection API keys are not stored in `harness.json`. A connection keeps a lowercase credential reference;
the corresponding value is protected with Windows DPAPI under the launching user's scope and decrypted into the in-memory connection when configuration loads.
Masked API responses and configuration events expose only `•••• set`, and request/event logs do not contain the key.
The existing service-account password remains in its separate fixed DPAPI store.

The desktop broker identity and completed phone pairing are durable so an update or restart does not require pairing again.
Each is a separate named user-scoped DPAPI blob under the operator data root, using the same credential-store write, replacement,
and read-back path as connection credentials. The protected blobs are available to code running as the same Windows user;
they are not exposed through configuration, logs, events, prompts, diagnostics, or tool results.
The Linux build stores its pairing identity and pair record in key files with mode 0600 in a 0700 directory, and tightens loose permissions at startup.
Revoking a phone deletes only the pairing blob after the revoke is sent successfully; the stable desktop identity remains.
While the desktop has an authenticated broker connection, approval-needed, run-stopped,
and item-stuck events each send one sealed push even when the phone has no live session;
the pairing log records only the fixed push kind and the broker's accepted, refused, or no-token outcome.

The Discord webhook follows the same credential rule: `harness.json` contains only `notifications.discord_credential`,
while the URL is user-scoped DPAPI data and is never returned by APIs or written to events.
Notifications run in the non-elevated harness process as the operator, not as `agentb-svc`.
Their dedicated client accepts only an HTTPS Discord webhook path on an exact supported Discord host, refuses redirects, disables mention parsing,
and cancels delivery when that configured destination changes; removing the credential removes that in-memory destination.
This is a narrow application egress guard, not containment, and it does not change the SID-scoped service-account firewall or the separate `fetch_url` policy.

The first-run wizard adds no persistent completion state and does not change probe semantics. On fresh install only, its one service-identity switch calls
the same signed-helper setup as Settings after a connection is saved. It accepts only numeric loopback or RFC 6598 shared-range model addresses; a hostname,
RFC1918 address, public address, link-local address, or other IPv6 address leaves the switch unavailable because the service firewall would make that model
unreachable. A person whose model is outside this computer or that private overlay keeps the identity off. Its local detector is read-only:
it queries Windows hardware/process information and known executable locations and does not alter `PATH`, install software, download models,
or start connections. The separate operator-selected **Install one here** action does download and start a model stack:
the browser can submit only compile-time catalog IDs; URLs, exact byte counts, SHA-256 values, and backend archives come from the server's pinned catalog.
Production downloads require HTTPS, reject HTTPS-to-HTTP redirects, stream into `.part` files under the data root with an exact `bytes+1` ceiling,
and are renamed only after byte-count and SHA-256 verification. Runtime zip extraction follows verification, rejects traversal and links,
caps total declared expansion at 2 GiB, checks each extracted length,
and requires exactly one `llama-server.exe` before writing the saved command or starting anything. The server, not browser input,
obtains the selected backend's available memory; after checksum verification it reads the GGUF context/KV metadata,
refuses an 8192-token context that cannot fit weights plus f16 KV cache and the fixed reserve,
and writes the derived explicit context into the launcher and connection.
A malicious release host or DNS answer can deny service but cannot supply executable bytes that pass the pin;
changing the browser recommendation table cannot change server-side artifacts or the memory used for context sizing.
The installed server and GGUF deliberately run with the operator's authority, not `agentb-svc`; this is local model installation, not containment.
Model control holds a Windows process handle after checking its executable's resolved path against the saved executable
under the install root; adoption additionally identifies the listener on the saved port. Stop waits on that same handle,
so PID reuse cannot redirect termination. Removal validates every recorded file against the resolved root before deleting
it, after process exit. The paired phone receives state and may request start or stop; no command or executable path is sent.
An interpreter's `runs as service` label means the configured service account (or a broad built-in group it belongs to) has read/execute ACL entries on the
resolved executable; `operator-only` means that check found no such grant. This display is an onboarding hint,
not a security boundary or a proof that every dependency is reachable. Windows ACLs remain authoritative at execution time.

The Settings → Security control labeled **Run everything as me for 20 minutes** is an explicit, process-global capability escape hatch.
It bypasses service-account isolation for shell and file tools, including the file tools' workspace boundary,
and leaves access decisions to the non-elevated Windows account that launched Agent_b. Switching modes is immediate and does not open a confirmation dialog.
While active, every Chat status strip shows `operator mode · until HH:MM`;
Settings shows the high-contrast active robot glyph and both surfaces return to off state from authoritative server events when a grant fails or expires.
Operator-mode transitions are status, not agent-authored chat messages.
Each SSE connection and foreground resume reconciles server state so a suspended or disconnected client cannot retain a stale privilege indication when it
resumes. Operator mode is always off after startup and process exit. It has no absolute ceiling while active work continues:
by default it turns off after 20 minutes without ordinary agent tool execution, and every such execution resets the deadline at start and completion.
Browser/SSE/config reads and the one-shot ACL escape do not reset it.
A single tool call running longer than the window is deliberately allowed to lapse rather than risk an indefinitely open grant behind a wedged call.
Every transition, reset, and operator-context tool result is logged. Enabling, disabling,
or changing the service-identity configuration through HTTP requires the request's local client process to belong to the Agent_b operator and rejects Agent_b
itself or any descendant process; possession of the browser mutation token alone is insufficient,
so neither a service-account shell nor an operator-context shell can change the mode or disable the split. This does not grant Administrator authority,
bypass Windows ACLs, or create a sandbox.

Built-in file tools deliberately let Windows ACLs authorize ordinary paths and do not pre-resolve every ancestor for reach decisions.
This permits ACL-authorized targets beneath traversable but metadata-inaccessible parents and OS-authorized symlink paths.

The service-identity split defaults off. When its stored credential works,
Agent_b creates shell processes under the configured low-privilege Windows identity with an explicit minimal environment.
Its `PATH` contains only Windows system directories and the Windows PowerShell directory, so other tools require absolute paths.
Until the identity is provisioned and verified, `write_file`, `edit_file`, `shell`, `process` starts, `run_script`,
and `call_service` do not run and return `service identity not set up`;
read-only file tools remain available through the non-elevated harness process so setup can be diagnosed.
Startup never falls through to operator execution. If an enabled split is not ready at startup, Agent_b saves it off and emits one ordinary startup notice
with the reason; because off is persisted, a later start does not repeat that notice. The only deliberate process-global exception is the existing timed,
visible **Run everything as me for 20 minutes** mode. The alternate path preserves the initial working directory, combined output, timeout,
and process-tree termination through a Windows job object, but it still requires an operator-machine test before being relied upon.
A separate account limits reach; it is not a sandbox and does not contain an exploit.

Worktree reviews carry the user's read-only scope through the dispatcher and helpers. Git discovery in that scope runs only the built-in queries the harness can invoke without an interpreter, supplied executable, or Git configuration override. Opaque commands, scripts and workspace hooks do not run under that scope. A protected review can offer a separate one-call decision for replacing an exact file from the index. The reply expires with the call, and a changed file or index invalidates it. Approval for a folder, account or past command does not authorize shelving a worktree.
Follow [Windows host hardening](docs/HARDENING.md) before relying on the split.

Browser commands always take the existing **Run as you** approval because the service identity has no public network. They launch headless Edge with a fresh isolated profile under the operator's temp directory, never the operator's signed-in browser profile; therefore cookies, saved logins, extensions, and open tabs are not in reach. The local debugging endpoint binds loopback, the command state is user-only, and an idle watcher kills the browser and removes that isolated profile after ten minutes. Page content remains untrusted, and browser approval does not replace any later file or command approval.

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

Service-account processes are started on the operator's interactive desktop,
so since v0.65.0 their job object carries UI restrictions set before the process runs:
they cannot use USER handles owned by processes outside the job (another process's windows,
including Agent_b's own hidden session window and the operator's applications), create or switch desktops, change display settings or system parameters,
read or write the clipboard, use global atoms (DDE), or call `ExitWindows`. A tool process can still see that such a window exists;
it cannot post or send it messages. **This is not isolation from the desktop.** The processes still run on the operator's interactive desktop,
and the job limits do not stop synthesized input (`SendInput`) or global window hooks; only a separate desktop for service-account processes would,
and that is a pending operator decision (v0.65.0 card). Until then,
the service account's reach over the operator's open windows through input injection is an accepted, documented gap.
Agent_b's hidden session window additionally ignores `WM_CLOSE` and records a session end only when Windows sends `WM_QUERYENDSESSION` and then `WM_ENDSESSION`,
never for a posted message. The installer's graceful stop uses an install-root-and-process scoped named event
(`Local\Agent_b-stop-<canonical-root-sha256-prefix>-<pid>`) whose DACL admits only the operator's account and SYSTEM;
a process that finds the name already taken does not use it. The root digest is addressing, not an authentication secret:
it prevents an installer operating on one application root from naming another root's channel, while the DACL remains the access boundary. Only the installer,
after exact executable-path selection, may use the unscoped earlier-version fallback during an upgrade.
A live probe on a disposable install (`tests/test-window-probe.ps1`) runs as a service-account tool process and proves both messages and the event are refused.
These restrictions do not cover operator-identity processes (Run as you, operator mode, the page itself), which can still address the operator's own windows.

On Windows, the normal service-context process tree is `Agent_b.exe → powershell.exe → any program named by the inline command`.
`CreateProcessWithLogonW` creates PowerShell directly as the service identity; there is no intermediate `cmd.exe` or generated script.
`fetch_url` performs anonymous, governed open-web HTTP inside `Agent_b.exe`;
it neither downloads through PowerShell nor hands fetched bytes to the service shell. `call_service` is deliberately separate:
it may call an unregistered absolute HTTP(S) URL. An HTTPS URL can use a credential listed for its exact origin. A registered service can name its configured identity explicitly.
A registered credential is acquired and attached only when the request host matches the service's registered host;
foreign request or redirect hosts are refused with a mismatch line. An `exec:` credential argv runs directly as the non-elevated operator with no shell.
Bearer values remain in process memory, model-supplied authorization values are redacted from durable/UI projections,
and any reflected token is scrubbed from returned content. Registration grants credential authority for one host; it is no longer a network reach allow-list.

**User-scope DPAPI protects a stored secret at rest and from other users of this machine.
It does NOT isolate it from arbitrary code running as the same Windows user:** anything running as the operator can ask Windows to decrypt these blobs,
because that is what user scope means. The protection that matters against a tool process is the OS boundary — the separate low-privilege service account and
the NTFS deny entry on the data root — not the encryption. Connector credentials added in Settings are kept this way,
one blob per name beside the model-connection credentials, and a plain record beside them holds each credential's name, kind,
approved addresses and date — never a secret. Entra definitions and MSAL refresh/account caches are separate DPAPI blobs;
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

An MCP server started by command runs under the same configured identity and working folder as `shell`; the service-account firewall and ACL boundary therefore decide what it can reach. Agent_b gives it only newline-delimited MCP messages on stdin and receives protocol messages on stdout. The server is not a sandbox: it can reach everything that OS identity can reach. It receives no browser mutation token, page session, connector credential, model prompt, or other connector's traffic from Agent_b. A remote MCP server receives only the explicitly approved connector requests and any credential bound to that exact origin.

Agent_b generates a long random service-account password, stores it only as a user-scoped DPAPI blob, and never displays or accepts it in the browser.
An elevated fresh install provisions the account and protections in the install elevation it already owns.
A per-user update remains unelevated and defers provisioning to one explicit first-launch action: the hidden UAC helper creates or repairs the account,
applies the ACL and firewall policies, and tests the credential in one pass while Agent_b itself remains non-elevated. Keep the listener on loopback,
approve UAC only for an operation you initiated, and treat any failure after the elevated helper starts as a potentially partial account/password/protection
change.

Agent_b refuses to start when its effective Windows token is elevated, before loading configuration, probing a model, opening the listener,
or enabling shell execution. Membership in the local Administrators group is allowed: a normal Explorer launch uses the UAC-filtered token.
This keeps a command run as you from inheriting Administrator authority.

The model prompt receives only OS-derived date, timezone, and (on Windows) a coarse region code.
Agent_b does not collect precise device location or infer a city from that context; this information is convenience context, not a location-tracking feature.

Settings can also apply and verify complete-tree service-account ACLs and an account-scoped outbound Block rule through UAC.
The ACL policy grants mutation to profile `scratch` and `chats`, the exchange folder, and a legacy workspace only when that compatibility root exists;
it must be reapplied after application updates create or replace files. The default firewall policy permits loopback and nothing else.
**It names no model connection** (item 2nx): nothing in it is derived from a configured model server, no hostname is resolved when protection is applied,
and changing or losing the active connection neither changes the rule nor reports drift. Model requests are made by the Agent_b process,
which runs as the operator, not by the service identity — which is why the exemption was never needed.
An install carrying the older model-allow rule loses it on the next Apply.
Optional `shell.allowed_model_ranges` entries are explicit operator-owned IPv4 CIDR exceptions; there are no implicit VPN-product ranges.
The policy does not change machine-wide firewall defaults or inspect destinations above the IP layer. **Allow my local network** is off by default.
Enabling it is a deliberate widening of the OS boundary: the HTTP request must come from a verified local process owned by the server account or in the same
interactive Windows session, the operator must confirm detected RFC1918 IPv4 subnets,
Apply protection subtracts only those prefixes from the service identity's Block rule,
and a SID-scoped outbound ICMPv4 echo rule is limited to the same prefixes. Disabling and applying restores the configured boundary and removes that echo rule.
The switch governs the service identity only: `fetch_url` and the web tools run in the Agent_b process and reach any address this PC reaches (item 30p).
A device on an allowed LAN can therefore receive connections, and fetched content can steer requests to LAN HTTP services;
fetched bytes remain explicitly untrusted, and neither condition grants filesystem or operator identity.

Chat file downloads are read-only operations performed by the Agent_b server process as the non-elevated operator.
They expose only regular files that the shared file-tool jail resolves beneath the selected session workspace; this jail remains an application guard,
not containment. The open-folder action is mutation-token protected and resolves its selection through the same jail before asking the operator desktop to
reveal it.

The exchange folder is a fourth, explicitly configured reachable tree, separate from application, operator data, and workspace roots.
Host protection grants the service identity recursive `Modify` on that folder and only traverse access on otherwise private ancestors needed to reach it.
This intentionally widens the OS boundary to the exchange folder so files placed there can later enter the attachment workflow;
changing the folder requires reapplying and verifying host protection. Network shares, mapped drives, and SMB credentials are not supported.

Attachment ingest is an operator browser action protected by the launch mutation token, not a model tool or approval escape.
The operator-context HTTP process writes at most `tools.attachments.max_bytes` beneath the selected session workspace's `attachments/` directory through the
shared file-tool resolver; the service identity subsequently reads those bytes under the workspace ACL. Filenames are reduced to safe basenames,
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
**Run as you** governs every need for the operator's Windows identity: configured operator commands,
built-in file operations outside the service account's reach, and operator-only interpreters. Every card offers **Yes, for this chat**, **Just once**,
and **No**; when the request has an exact repo, folder, connector, or host subject it also offers **Always allow this exact scope**.
That choice writes a grant under the active profile in the operator-owned data root, survives restarts and updates,
covers only the named subject (never a parent or sibling), and remains until Settings revokes it.
Permissions shows these under **Remembered approvals (exact targets)**. The file or folder label is display metadata and the grant keeps its original matching key.
**Folder access (includes subfolders)** lists trusted roots alongside chat-picker registrations. Revoking a trusted root changes recursive approval treatment. Removing a picker registration applies the existing registration-revocation behavior. Storage's **Workspace history** records prior use.
One chat grant covers all identity needs until `session.closed` or explicit revocation.
The Settings operator mode is the distinct process-global control and is never implied by either grant. If the service identity is disabled,
there is no identity gate because the operator is already driving an unrestricted shell. Approval reduces accidental actions;
it does not turn the shell wrapper into a sandbox.

Only machine configuration can define a hook; repository files, project instructions, skills, and chats cannot. A hook runs as the same non-elevated Windows user as Agent_b itself, not as the tool service account, so it can reach everything that user can reach. Agent_b sends the named event data to the hook on stdin, but journals only the event, selected tool, exit code, duration, and timeout state—never that input or the hook's output. A hook's permission does not replace or bypass a tool approval.

In `boundary-only` a detected tool loop follows the existing continuation rule.

**Unattended.** A scheduled job can be created or updated with `unattended:true`; false is the default. A delegated run inherits its parent's choice.
Nothing infers unattended behavior from the agent role, the scheduler, or the hour. In an unattended run, a policy approval, identity escalation,
cycle decision or question is declined instead of waiting for a person. Attended cards wait until answered or the run is stopped.
Unattended and operator mode are independent choices.

When Windows denies a built-in file operation, shell output looks like an OS permission denial, or a requested interpreter exists only for the operator,
Agent_b raises **Run as you** in every approval mode. **Just once** reruns only the displayed operation; **Yes, for this chat** sends later file, shell,
and interpreter identity needs through the same non-elevated operator identity until the chat closes or the status-strip robot is used to revoke it.
The model cannot invoke the operator path directly, the UI shows the exact path or command, and each decision, grant, lapse, and revocation is logged.
File-tool denial comes from the impersonated Windows token; shell denial classification remains a text heuristic. Inspect the operation before approving:
this escape deliberately bypasses service-account ACL and firewall restrictions and is not a security boundary.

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

## Machine-scoped service credentials, and the trade they make

The local desktop's service tool can look up bounded credential metadata for the system named in its active user submission. Scheduled runs, paired-device submissions and delegated reads have no lookup scope. The lookup has no secret or network access. Using a password by name requires the existing credential approval, an exact effective SSH destination and effective host verification.

Implemented in `internal/credential/machine_windows.go` (the access list and its check),
`internal/credential/store.go` (the scope and which secrets may use it), and the signed native helper in `internal/nativepolicy`.

The current native setup is the operator-approved Settings action; it stores a user-scoped credential and performs account, ACL, firewall,
and logon verification through Windows APIs. Existing machine-scoped credentials from managed deployments remain readable under the strict access-list check
below. This release does not publish an unattended provisioning command; a management deployment must not attempt to recreate the removed PowerShell path.

**The trade, stated plainly.** A machine-scoped DPAPI blob is encrypted under a
key held by the machine, not by any user. **Anything running on that machine can
decrypt it.** The DPAPI envelope is therefore not what keeps the service password
secret — **the file's access list is.** Agent_b writes
`.agentb-shell-credential-machine.dpapi` with a protected access list holding
exactly three principals: Administrators, SYSTEM, and `agentb-svc` itself. It
re-checks that list on **every read** and refuses the credential outright if the
list has been widened or is inherited rather than protected, rather than handing
the password to whoever widened it.

What this means for an administrator deciding whether to use it:

- Only the service-account password may use this scope. Connection API keys and
  every other stored secret stay encrypted under the individual user's key, and
  there is no code path that would let them ask for the machine scope.
- Anyone you place in the local Administrators group of an endpoint can read that
  endpoint's service password. That was already true of a local administrator in
  practice; it is now true by construction and worth saying out loud.
- Loosening the file's permissions does not expose the password gradually. It
  stops the credential working, for everyone on the machine, until it is
  reprovisioned.
- A user who provisioned their own identity keeps it: their user-scoped
  credential answers first, and the machine one is the fallback for users who
  have none.

## Network exposure

The paired phone's expanded Settings and file access requires an explicit grant in local Phone settings. Grants are scoped to the active profile, pairing, setting or opened directory, and read or write permission. They expire after one hour and end on restart or revocation. The phone's screen lock remains a device-side safeguard. File operations use handles rooted in the directory approved on the PC. Protected application and system directories are outside the grant flow. Incoming files are staged and published only after receipt of the full file. Name collisions offer rename or cancel. File bytes use the direct route.

The `capture:/` read-only tool scope exposes framed text from the active PC profile's inbox under the existing file-tool approval policy. Its resolved paths are confined to the text index, outside the inbox's originals and job routing records.

Agent_b has no user login and ships with `listen` bound to loopback. Each launch generates separate browser-session and mutation capabilities.
A verified operator browser receives an HttpOnly, SameSite=Strict session cookie and the mutation capability once in the page response;
the native WebView2 host carries its bootstrap capability in the URL fragment, removes it before making the exchange request,
and receives the same HttpOnly cookie. `/api/state` and `/api/events` require the cookie and no longer return the mutation capability.
Every mutation requires both the cookie and the `X-AgentB-Mutation-Token` header, and a missing or invalid capability returns an empty 401.
Settings may read one connection's user-DPAPI API key through a mutation-protected connection route only after the operator presses Show;
the browser drops it after 30 seconds, and the route never publishes, logs, persists, or phone-projects the value.
A phone is a full-authority operator surface only after the broker pairing described above;
the broker carries ciphertext and the phone's in-process app-message requests receive only their paired-device context, never the browser capabilities.
The older browser phone page, enrolment bearer and Web Push store are removed.
Agent_b descendant processes fail the existing Windows client-process check when they try to obtain page credentials;
no listener capability or pairing code is placed in tool environments, files, state, logs, or URLs.
`call_service` also refuses the configured listener before dialing, as `fetch_url` already does.
These are application capability guards that keep ordinary Agent_b tool children away from the control plane; they are not an OS containment boundary,
and another process already running as the operator can still exercise the operator-browser bootstrap path.
Agent_b provides no remote reachability path and does not widen the loopback listener. Cross-origin browser mutations are rejected, framing is denied,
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
keeps global Run as you, machine configuration, workspace management, credential
access and standing-grant management on their existing local routes.

Connector add, edit, and remove proposals always use the existing operator approval card, even when generic approvals are off.
Rejection and validation failure write nothing; approval saves through the harness configuration owner and hot-reloads `call_service`.
The operator's Settings Save and confirmed Remove use the same connector writer through `POST /api/connectors`. The route requires the local browser session and mutation token, refuses paired devices, and accepts stored credential references or no authentication. Existing helper authentication is retained only for the current address. Imported operation lists and limits survive Settings edits.
A connector stores only `none`, a vault reference (`stored:<name>`, `entra:<name>` or `google:<name>`), or an operator-context credential-helper command (`exec:<argv>`)—never a pasted token.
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

When **Check for updates** is on (the default), the operator process makes one anonymous GET at startup and once per day to GitHub's latest-release API for
`someone/agent_b`. It sends no Agent_b state, identifier, credential, cookie, or model content.
An administrator may instead name an organisation-owned HTTPS latest-release endpoint with `AGENTB_UPDATE_SOURCE_URL`; this changes location, not verification.
A newer release is only reported; it is never downloaded or installed on a schedule. Pressing **Update** downloads `release.json` and `Agent_b-setup.exe`,
bounds both responses, requires the manifest's release and clean executable identities to agree, and verifies exact size and SHA-256.
The outer Authenticode result is logged and only `HashMismatch` is refused.
The installer separately requires the embedded CLI signature to have a valid Windows trust decision and the durable EKU of the release signing profile;
disposable signing is accepted only under explicit TestMode or the non-mutating WhatIf preflight. Its transcript names both identities.
Thus an organisation may re-sign the outer installer/runtime for publisher policy without replacing payload trust. A mismatch is named and the file is removed.

Installed per-user startup and signature inspection use native Windows APIs. Execution policy is read only for the existing optional-service notice; normal startup neither executes PowerShell nor changes that policy. Windows Authenticode verification and the embedded payload profile pin still make the trust decision.
Native launch readiness verifies the recorded process incarnation, its executable path and the Windows TCP listener owner before accepting a page response. It does not bypass the browser session guard or use a page response alone as proof of ownership.
Release candidates are signed and timestamped by the ordinary operator release process after the one-time key-container ACL grant;
the per-user updater installer does not sign.

The `fetch_url` and `web_search` tools are the governed network paths. Both perform GET-only, cookie-free requests with no model-supplied headers,
connect to any address this PC reaches — its own network included — except the Agent_b listener, recheck every redirect,
cap time and bytes, and label returned text as untrusted in both model context and the timeline.
`web_search` uses the same client and returns only engine-provided result metadata; fetching page content remains `fetch_url`'s job.
Their browser-shaped TLS ClientHello improves compatibility; it does not impersonate a signed-in browser or make fetched instructions trustworthy.
Domain allowlists are application guards, not a network sandbox;
`tools.fetch.allow_domains` and `tools.fetch.deny_domains` are empty by default, and either can be filled for an untrusted workload. On a hardened Windows host,
the service-account firewall blocks public network access from `shell`;
these two tools run in the Agent_b process and are therefore the sanctioned service-context paths. Operator mode deliberately removes that firewall enforcement,
and an unhardened host may let shell clients reach the network.

Writable delegated helpers receive an isolated bounded folder copy and the parent's ordinary file/shell boundary, approval mode and service identity; they receive no service, memory, schedule or delegation tools. A helper return is baseline-checked before any real file changes, applies all-or-none into the parent's undo store, and collision copies stay under the profile's chat storage.

## Stored model content

`logs/*.jsonl` and retained `chats/*.jsonl` contain complete prompts and responses, including file contents and command output, and are ignored for that reason.
Operational logs may rotate; retained chat journals remain until the operator explicitly confirms deletion of that chat.
Recent tool-result spills live under the protected data root. A virtual result ID resolves only within its originating profile and chat. The store verifies the original bytes before reporting a saved window or a Visualization source.

An HTTP(S) source link becomes clickable when it appears in rendered Markdown or a visualization. Clicking it opens a separate browser context with opener and referrer isolation. Other schemes, URLs with credentials, and Markdown inside code remain plain text.

`memory/*.md` contains model-authored notes exposed on demand through `recall`; future system prompts carry only the folder's saved-note count.
The `remember` and `recall` tools deliberately run as the Agent_b application identity rather than through the service-account `FileIdentity` wrapper.
This is a narrow exception: neither tool accepts a path, filename, workspace, or routing argument;
the application derives the one reachable file from the operator-configured memory directory and the active session workspace.
The model supplies only note content to `remember`, while `recall` is read-only. Operator mode does not widen either tool.
Running these tools through the service identity would also conflict with the hardened installation's deliberate write denial on the memory directory.

Each chat retains its canonical working directory. Repository instruction discovery prefers `AGENT_B.md`,
then `AGENTS.md`, then `CLAUDE.md` at each selected root and reads only the first present file; ancestor traversal is otherwise unchanged.
Repository instruction files supply prompt content. Settings and trusted folders govern chat permissions.
Windows ACLs and the service account remain the security boundary; the root selector is an ergonomic guard, not containment.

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

Stored SSH logins (operator 2026-11-16, item 2yd) use the existing user-DPAPI vault. The askpass named pipe rejects remote clients and checks Windows-reported client PID, the helper's actual executable, its Windows SSH parent, process creation times and ancestry to the exact shell call before releasing one matching password. Its ACL admits authenticated local clients so the separately logged-on tool account can connect; that access alone never authorizes a credential. This is not isolation from other code running as the operator. An unanswered prompt ends only the verified SSH child to prevent Windows SSH submitting an empty password. Command redirection/configuration options are not restricted by this feature, as explicitly requested. Phone-origin runs can acquire a matching login through the same call and consent checks (operator 2026-11-16, item 2yl); a phone still cannot list, add, read or remove credentials. With no stored logins, shell calls create no helper pipe, helper environment or login output ring. The page's credential listing now requires its mutation token as well as its session. The helper resolves the destination user, host and port with SSH's own -G configuration output; Match exec directives can therefore execute during that query too, just as documented for SSH configuration. Secrets never enter its environment or command line; after release, live output observation is withheld and bounded captured output is scrubbed before a result or journal sees it.

The askpass client also verifies the pipe server's executable identity and connects with identification-only impersonation quality of service; a substituted server cannot impersonate the client.

Stored-credential consent (operator 2026-11-16, item 2ye) reuses the approval gate before vault reads, provider metadata/token acquisition, cached MCP headers and SSH prompt answers. Chat grants stay in memory, never snapshots or standing-grant files. The separate model-connection and service-account stores bypass this tool-use seam. Credentials remain encrypted by the existing Windows user boundary; consent does not isolate them from other code running as that user.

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

The optional Windows x64 voice pack downloads over HTTPS into a staging directory. Each file has a pinned byte count and SHA-256. The runtime archive has a bounded, link-free extraction and the pack is renamed into place after verification. The child process runs without a window. It listens on loopback with a per-process secret and exits when Agent_b closes or removes the pack. The browser sends text to the local harness and the harness sends it to the local speech runtime. Chat text and audio stay on the PC. Agent_b does not log either.
