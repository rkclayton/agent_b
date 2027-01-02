# Install, upgrade and uninstall

The one page for how agent_b gets onto a Windows machine, replaces itself, and leaves.
Item 2x0 wrote it after an upgrade on a second machine ended in a window that showed nothing.

## Setup arguments

Run `Agent_b-setup.exe --model <url> [--key <key>]` to set up a model server during the first launch. Setup uses the guided checks and opens a chat if the server offers one usable model. If the server cannot be reached or offers several models, the guide opens with the address and optional key filled in. The installed executable accepts the same arguments with `Agent_b.exe --install`. With `-NoStart`, the draft is used when agent_b next opens.

## Installed folders

| Folder | Holds | An uninstall |
|---|---|---|
| Program: `%LOCALAPPDATA%\Programs\Agent_b` | `Agent_b.exe`, `agentb.exe`, `web`, `prompts`, `scripts`, `docs` | removes it |
| Data: `%LOCALAPPDATA%\Agent_b` | `harness.json`, `profiles\` (chats, memory), `logs\`, credentials | keeps it by default |
| Workspace `%LOCALAPPDATA%\Agent_b-workspace` | App workspace | keeps it by default |

## Install and upgrade — `Agent_b-setup.exe`

The setup executable is `Agent_b.exe` with its files appended; started under that name it installs
(`cmd/harness/install_mode.go`, `runInstall`). The per-user path is native Go
(`cmd/harness/install_native.go`, `installPerUserNative`):

1. A running copy is asked to stop and waited for (`stopNativeInstalledProcess`). A copy that will not
   stop fails the install before anything changes.
2. Each folder is copied in beside the old one and swapped in by rename (`replaceDirectory`); a file
   another process holds is waited for, up to ten seconds. A failure leaves the old folder in place.
3. `harness.json` is created from `harness.example.json` only when there is none; an existing one is kept.
4. The app starts again. A setup he ran by hand always ends with the app open in its window, fresh
   or over the top; the in-app update does the same and reopens his chat.

Any failure shows a message box naming the reason and the install log
(`%LOCALAPPDATA%\Agent_b\logs\installer-*.log`); it is safe to run the setup again.

## A configuration from an older release

`harness.json` carries `config_version`. One at or above the floor (`MinimumConfigVersion`,
`internal/config/load_save.go`) is migrated on the first start. One below it is renamed beside itself,
byte for byte, to `harness.json.schema<N>-<time>`, and the app starts with new settings from the
template, keeping the profile catalog so its chats and memory are found. The chat says so once.
Connections are entered again; their keys are still in the credential store under the same names.

## Settings pages

<!-- agent-help: Settings pages -->
Open **File → Settings**. Configure and test models in **Models** and edit instructions in **Agents**. Manage skills and tools in **Agents → Skills & Tools**. **Credentials** holds sign-ins, keys and connectors. **Permissions** owns command confirmation and folder access. Use **Storage** for folders and retained results, **Phone** for pairing and access, and **About → View opening prompt** for the shared instructions, capability guidance and tools. To read a local chat’s project instructions, choose **Open AGENTS.md** in its menu. The command shows the name of the closest loaded instructions file.

Use the live execution context in the prompt and the tool result to tell which identity ran a command. Commands use the current user's PATH and file access. A skipped test is a separate verification outcome.

For a named source checkout, pass its name alone as `list_dir.repository`. Ask which candidate to use when the result is ambiguous. The installed app, saved profile and source checkout are separate locations. Use an explicit folder choice for repository work.
<!-- /agent-help -->

## When the app cannot start

A launch from the Start menu has no console. If start-up fails, or the app has not answered within
120 seconds, a window titled "agent_b could not start" says what went wrong in one sentence and what
to do, with **Try again**. **Details** opens the reason, the step it stopped at, the last lines of
`logs\launcher-errors.log` and the app's own last log lines, with **Copy**
(`cmd/harness/startup_failure.go`). It never appears when the start works. The window and its one
line in `launcher-errors.log` are the only report; the launcher adds a line only for an app that never
started.

To see the window, run this; it stops before reading any folder of yours:

```
& "$env:LOCALAPPDATA\Programs\Agent_b\Agent_b.exe" -window -startup-log "$env:TEMP\no-such-folder\startup.log"
```

## Uninstall

Installed apps runs the registered command, `Agent_b.exe --uninstall …`. Cancel leaves everything in place.
Uninstall removes the program, shortcuts and registration. Check **Also delete all my data**
to remove the data and workspace shown. Folders picked for chats stay in place.
Quiet uninstall keeps data unless you add `--purge-data`.

## Windows on ARM

A release has two installers: `Agent_b-setup.exe` for x64 and `Agent_b-setup-arm64.exe` for ARM64.
Updates pick the one for the PC's own processor, so an x64 copy on an ARM PC becomes the ARM64
build at its next update. The Kokoro voice pack is x64 only and is not offered by the ARM64 build.

## The gate


Hosted CI's `install-cycle` job (`tests/install-cycle.ps1`) runs all of this on a clean runner in
disposable folders: install and launch; an older configuration and the setup over the running copy;
an unreadable configuration named; the registered uninstall; a fresh install over the kept data.
`tools/tag-release.mjs` refuses a release tag until that job is green on the commit.
After pushing a release commit, wait for hosted CI to finish successfully on that exact commit before running the tag command.

## Recover an absent production baseline

An absent listener is not automatically a crash and an empty event query is not proof of a clean shutdown. Before any recovery start, preserve and inspect `%LOCALAPPDATA%\Agent_b\logs\launcher-errors.log`, the newest `installer-*.log`, the relevant `startup-*.log`, and Application Error / Windows Error Reporting events naming `Agent_b.exe`. Installer transcripts explicitly record `STOPPING` and `STOPPED`; detached launches write the child process's startup diagnostics directly to the named startup log, and the launcher classifies listener, configuration, and permission failures in `launcher-errors.log`. From v0.64.0 the server also appends its own exit reason there (sign-out or shutdown, close request, signal, server failure), and a start after an unobserved end (forced termination, power loss) appends `ended without recording a reason` for the earlier PID. Its run marker is `%LOCALAPPDATA%\Agent_b\agent_b-run.json`. From v0.66.0 the launcher also records each launch decision in `logs\launcher.log`: a start names the PID answering on the port once ready (it waits up to 120 s), and a second launch path, the sign-in start or a Start menu click, records `Agent_b is already running (PID … answering on port …); no new server was started.` The launcher only reuses a browser window it can see was opened on this installation's own URL and closes none; a window left open across an upgrade reloads itself when its event stream reaches the new server. Check Winlogon 7002 and Kernel-Power 187/42 in the System log: a Fast Startup shutdown signs the operator out, which ends agent_b, and its Windows Run entry brings it back at the next sign-in unless the person deliberately quit it. Every observed exit records one closed cause in the launcher log and run marker; an unobserved kill is identified at the next start. With anonymous diagnostics on, `app.lifecycle` sends only the start/exit edge, closed cause, uptime, and previous-exit status.

If any source positively reports abnormal termination, stop and diagnose it unless that fault is the order's subject. Otherwise record the installed version and digest and what `launcher-errors.log` says ended the last instance, then start the installed build detached from the worker's shell and without taking focus. Confirm it answers and report its PID, version and digest. This procedure never permits stopping, restarting or mutating a running instance.


### Windows release signatures

Release signing uses an Azure CLI session in its own profile under local app data. The account, tenant and subscription must match the private profile, and the signer checks token access before signing. Run the browser sign-in command printed by the release to set up or renew the session. The signing client excludes the other credential sources. No tokens or keys belong in the tree.

Under the operator home (AGENTB_HOME, default ~/.agentb), artifact-signing/profile.json holds Account, Tenant, Subscription, SigningAccount, Profile, EKU and Legacy. EKU is the profile-specific durable identity from the public certificate. Legacy selects the existing noninteractive key only to supply the first signature on the bundled CLI for older updaters. The current installer verifies the trusted profile signature independently. Keep the profile when certificates rotate. Recreating it changes the EKU.

Install the x64 Windows SDK SignTool files in artifact-signing/sdk, the x64 Microsoft.ArtifactSigning.Client files in client and its matching .NET runtime in runtime. Client 1.0.151 requires .NET 10. SignTool signs the app, setup, CLI, PowerShell and VBScript files with SHA-256 and RFC 3161 timestamps. The batch launcher uses a signed SHA-256 catalog because CMD has no embedded signature format. The Microsoft loader retains its vendor signature and digest. Deployment refuses missing or invalid signatures and timestamps, including the catalog and installed batch copies. A lapsed subscription blocks new signatures. Timestamped releases remain valid after certificate expiry unless revoked.

A release candidate is built once by the release step, `tools\build-candidate.ps1`, which stamps the tag, commit and dirty state into the exe, runs `Agent_b.exe -version` to confirm the exe reports them, and writes `candidate-final.json` beside it. `tools\deploy-release.ps1 -Tag <vX.Y.Z>` is the required deploy entry point: it refuses a dirty tree or a tag not at HEAD, refuses any code-signing key unavailable silently to the ordinary console, stages the exact tagged archive, requires `Agent_b-setup.exe`, signs and timestamps it, and runs `verify-deploy-candidate.ps1` over its manifest hash, byte count, embedded tag and commit, and Authenticode result. The release runs without elevation on the signing PC. Deployment has not completed unless that command prints `DEPLOY COMPLETE`. The installer never builds or signs. Before stopping anything, it compares the signed payload exe's SHA-256 and embedded tag/commit with the manifest and its own version, and it checks the copied exe the same way; a failure there rolls back and restarts the previous version. On a mismatch it refuses with `CANDIDATE REFUSED:`, naming the expected and found values, and the running version is untouched.

When an installed agent_b is running, an upgrade applies and verifies the candidate ACL policy before stopping that process. It also copies the existing application tree to a guarded temporary rollback root before the stop. If any later installation or verification step fails, the installer restores those application files and records `RESTART VERSION` / `RESTART REASON`; the wrapper then starts that restored version and appends `RESTARTED` to the same transcript. A failed pre-stop policy check never stops agent_b, and a rollback or restart failure is reported explicitly rather than hidden.
