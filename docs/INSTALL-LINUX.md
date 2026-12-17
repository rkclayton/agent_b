# Agent_b for Linux (experimental)

Download the archive for `uname -m` from GitHub Releases. Use `amd64` for
`x86_64` and `arm64` for `aarch64`. Download `agentb-linux-SHA256SUMS` beside it.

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
**Settings → Phone** and scan the QR code from the phone app.

Press Ctrl+C on the Linux host to stop. Download a new archive to update.
