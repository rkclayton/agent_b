# Agent_b for Linux (experimental)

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
