# Agent_b for Linux (experimental)

## Desktop

Install the desktop package on Ubuntu 24.04 or compatible Debian-based distributions. Choose [amd64](../../../releases/latest/download/agentb-desktop-amd64.deb) or [arm64](../../../releases/latest/download/agentb-desktop-arm64.deb), and verify the [desktop checksums](../../../releases/latest/download/agentb-desktop-SHA256SUMS).

```sh
sudo apt install ./agentb-desktop-amd64.deb
```

Open Agent_b from the application menu. The native WebKitGTK window hosts the same local app and data; it needs a desktop display. Stop a separately running headless instance before opening the desktop with the same data directory. Desktop updates use a new package.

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

Open the browser URL printed by Agent_b on the Linux host, including its
fragment. Keep that URL private. Add your model connection in Setup, then open
**Settings → Devices** and scan the QR code from the phone app.

Press Ctrl+C on the Linux host to stop. Download a new archive to update.

Saved API keys and sign-in caches use private account-only files. For browser sign-in, Settings shows the authorization link and callback port. Forward that port over SSH (the same local and remote port) while signing in from your browser. Microsoft device-code sign-in can also be used.

Install Chromium, Chrome or Edge on the Linux host to use Agent_b's headless browser tools. They keep a separate profile; no graphical desktop is required.

On Ubuntu, install `libgomp1` for a local CPU model and `librsvg2-bin` for SVG illustration rendering when using the headless archive.
