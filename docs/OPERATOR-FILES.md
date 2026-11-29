# Operator files

Agent_b's operator data root is a plain folder. The files are intended to be readable, editable, searchable, syncable, and versionable with ordinary tools. Sync and source control remain the operator's responsibility; Agent_b neither synchronizes these files nor exposes them through a separate network service.

The active convention:

- `NOTES.md` — durable operator notes.
- `attachments\` — files offered by Chat's paperclip menu.
- `skills\<name>\` — skill drafts awaiting the operator's Add skill approval.
- No chat copies: deleting a chat writes no export of it. Exports earlier versions left under `chats\<dir-key>\` are removed once, at the first start of v1.60.9.

Nothing written into this folder stops a run or answers an approval. `INBOX.md`, `OUTBOX.md` and `STATE.md` left by earlier versions stay as they are and are never read or written. Evidence archives are excluded from log retention.
