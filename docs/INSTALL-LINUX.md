# agent_b for Linux (experimental)

## Desktop

Install the desktop package on Ubuntu 24.04 or compatible Debian-based distributions. Choose [amd64](../../../releases/latest/download/agentb-desktop-amd64.deb) or [arm64](../../../releases/latest/download/agentb-desktop-arm64.deb), and verify the [desktop checksums](../../../releases/latest/download/agentb-desktop-SHA256SUMS).

```sh
sudo apt install ./agentb-desktop-amd64.deb
```

Open agent_b from the application menu. The native WebKitGTK window hosts the same local app and data and needs a desktop display. Stop a separately running headless instance before opening the desktop with the same data directory. **Settings → About → Updates** checks for signed packages and asks for system authorization when you install one.

Older desktop packages could install without `pkexec`, the program that requests authorization. If `/usr/bin/pkexec` is missing, run `sudo apt install pkexec` once and retry the update from your desktop session.

Settings → About can start the desktop app at sign-in. Setup installs the pinned CPU llama.cpp runtime and model on amd64 and arm64. The desktop package includes the native SVG renderer; Settings → Look & voice offers the downloadable Kokoro voices. Linux offers Ask and Skip permissions. [Contained mode](contained-linux.md) is Windows-only because Linux would require a separately installed restricted identity and privileged folder-permission helper to preserve its access-revocation contract.

## Headless

[amd64 (x86_64)](../../../releases/latest/download/agentb-linux-amd64.tar.gz) · [arm64 (aarch64)](../../../releases/latest/download/agentb-linux-arm64.tar.gz) · [SHA256 checksums](../../../releases/latest/download/agentb-linux-SHA256SUMS). Download the matching archive and checksum file together.

On the Linux host, set `arch` to `amd64` or `arm64` and run:

```sh
arch=amd64
archive=agentb-linux-$arch.tar.gz
grep "  $archive\$" agentb-linux-SHA256SUMS | sha256sum --check --strict - &&
  tar -xzf "$archive" && chmod +x agentb && ./agentb
```

On your PC, keep this SSH session open:

```sh
ssh -N -L 8790:127.0.0.1:8790 USER@MODEL_HOST
```

Open the browser URL printed by agent_b on the Linux host, including its
fragment. Keep that URL private. Add your model connection in Setup, then open
**Settings → Account & devices** and scan the QR code from the phone app.

Use **Settings → About → Updates** to install a signed update when available. The executable must belong to the account running it. A systemd user service restarts under the same unit and keeps its data directory. Builds shipped before signed updating require a manual installation once.

Saved API keys and sign-in caches use private account-only files. For browser sign-in, Settings shows the authorization link and callback port. Forward that port over SSH (the same local and remote port) while signing in from your browser. Microsoft device-code sign-in can also be used.

Install Chromium, Chrome or Edge on the Linux host to use agent_b's headless browser tools. They keep a separate profile; no graphical desktop is required.

On Ubuntu, install `libgomp1` for a local CPU model and `librsvg2-bin` for SVG illustration rendering when using the headless archive.

## Jobs between machines

Pair the installs in **Settings → Network**: create a network on one machine, then join from the other with its number. In the same page's Agents group, turn on **Agents talk to each other** and choose what **Incoming jobs** does — "Ask, wait for me", "Ask, then run after 5 min" (the default), "Run", or "Off". On a headless install every one of these is reached from the forwarded browser window, and a job that asks waits in its chat for your answer there. Jobs exchange files only over a local or direct route; a relayed pair answers text without them. Sending and taking jobs between paired machines is not enabled in this release yet; the settings above are what it will use.
