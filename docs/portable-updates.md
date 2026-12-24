# Portable desktop and host updates

Mac and Linux updates use the shared latest-release feed. A release that contains a portable update publishes one manifest and a detached signature for each platform, architecture and installation kind.

The manifest is `release-<platform>-<arch>-<kind>.json`, with the adjacent raw 64-byte Ed25519 signature in `<manifest filename>.sig`. The signature covers the exact UTF-8 manifest bytes. Its public key is compiled into the running executable, and the release owner holds the corresponding private key.

The manifest carries these fields:

| Field | Value |
|---|---|
| `version` | shared release tag |
| `commit` | 40-character source commit |
| `platform` | `macos` or `linux` |
| `arch` | `arm64` or `amd64` |
| `kind` | `headless` or `desktop` |
| `file` | exact release asset filename |
| `bytes` | exact asset byte count |
| `sha256` | SHA-256 of the finished asset |

Verify the signature before trusting the manifest, then validate its identity against the selected platform, architecture, kind and release tag. Download the asset to a private staging file and verify its byte count and digest before installing. The manifest and the asset both use HTTPS on the public release feed.

The macOS headless asset is `agentb-macos-headless-arm64` (the executable). The desktop asset is `agentb-macos-desktop-arm64.zip` (the finished signed app bundle). A test can inject its own verification key into an isolated fixture. Production builds carry the release verification key at build time. An absent key or signature prevents installation.

For headless builds pass `-X harness/internal/buildinfo.PortableReleaseKey=<hex public key>` in the build's linker flags. For the desktop build set `AGENTB_PORTABLE_RELEASE_PUBLIC_KEY` to the same hex public key before running `tools/build-macos-desktop.mjs`. The signed manifest's commit and version must match the executable's `--version` output. Sign the desktop manifest after signing, notarizing and packaging the bundle.

Accept unsigned desktop bundles only in a build with `-X harness/internal/buildinfo.PortableUpdateFixture=true`, a fixture public key, and a loopback test feed. Never publish this build.
