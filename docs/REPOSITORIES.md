# Where the work lives

Where a new piece of work belongs, without having to ask.

## Four repositories, one deliverable each

| Repository | Owns |
|---|---|
| **server** | the broker that links a phone to a PC, the telemetry receiver, and release serving |
| **windows** | this repository: the desktop app, its engine and its installer |
| **mac** | the Apple client |
| **android** | the Android client |

**Nothing is shared by copying.** What more than one of them needs is a
published artifact — a versioned document, test vectors or recorded tapes —
not a file two repositories both edit.

## What this repository owns, and what it only uses

- **The broker.** The server repository runs it. This repository holds the
  client that dials out to it (`internal/broker`) and `pkg/brokerclient`, the
  one import a phone client uses to speak the same protocol.
- **Telemetry.** Only the sender and its off switch live here
  (`internal/telemetry`); the receiver is the server's. A receiver on a
  person's own computer would be a service nobody asked for, and keeping it out
  keeps "off means off" a property of this app.
- **Releases.** Release notes and the signed installer are built here;
  `internal/updater` asks the public release page of this repository where the
  newest one is.
- **The direct phone route.** Both ends of `internal/direct` live here, and its
  contract is `docs/direct-transport-v1.md`.

## What crosses a boundary is versioned

The wire between this app and the other clients is described once, emitted by
the side that owns it, and consumed by the others as data:

- `docs/app-message-v1.md` and `internal/appmessage/testdata/vectors-v1.json` —
  the requests and replies a paired phone and this PC exchange.
- `docs/pairing-link-v1.md` — how a phone pairs.
- `internal/projection/testdata/tapes/` and `tools/projection-tape/` — recorded
  sequences of chat patches, so another client can test its own reducer against
  the real output of this one.

## Parts of this repository with no home in the four

- `serve/` — start scripts and reliability probes for local llama.cpp model
  servers. It is model-server operations, not the app, and stays here as tooling.

The Apple and Android clients have no code here.
