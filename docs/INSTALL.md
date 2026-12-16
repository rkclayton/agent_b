# Install, upgrade and uninstall

The one page for how Agent_b gets onto a Windows machine, replaces itself, and leaves.
Item 2x0 wrote it after an upgrade on a second machine ended in a window that showed nothing.

## Setup arguments

Run `Agent_b-setup.exe --model <url> [--key <key>]` to set up a model server during the first launch. Setup uses the guided checks and opens a chat if the server offers one usable model. If the server cannot be reached or offers several models, the guide opens with the address and optional key filled in. The installed executable accepts the same arguments with `Agent_b.exe --install`. With `-NoStart`, the draft is used when Agent_b next opens.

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
Open **File → Settings**. Configure and test models in **Models** and edit instructions in **Agents**. Manage skills and tools in **Agents → Skills & Tools**. **Credentials** holds sign-ins, keys and connectors. **Permissions** owns command confirmation and service identity. Use **Storage** for folders and retained results, **Phone** for pairing and access, and **Advanced → View effective prompt** for the current request instructions and offered tools.

Use the live execution context in the prompt and the tool result to tell which identity ran a command. The optional service identity is off by default. With it off, check the current user's PATH and file access first. A skipped test is a separate verification outcome.

For a named source checkout, pass its name alone as `list_dir.repository`. Ask which candidate to use when the result is ambiguous. The installed app, saved profile and source checkout are separate locations. Use an explicit folder choice for repository work.
<!-- /agent-help -->

## When the app cannot start

A launch from the Start menu has no console. If start-up fails, or the app has not answered within
120 seconds, a window titled "Agent_b could not start" shows the reason, the last lines of
`logs\launcher-errors.log` and the app's own last log lines, with one **Copy** button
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

## The gate

Hosted CI's `install-cycle` job (`tests/install-cycle.ps1`) runs all of this on a clean runner in
disposable folders: install and launch; an older configuration and the setup over the running copy;
an unreadable configuration named; the registered uninstall; a fresh install over the kept data.
`tools/tag-release.mjs` refuses a release tag until that job is green on the commit.
After pushing a release commit, wait for hosted CI to finish successfully on that exact commit before running the tag command.
