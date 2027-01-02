# Agent jobs between installations, version 1

This binding uses the [A2A 1.0.0 specification](https://a2a-protocol.org/v1.0.0/specification/) data model (`4) and custom protocol binding rules. JSON uses the published lower camel case fields and full enum names. The only address space is the current signed desktop roster. There is no HTTP job service.

## Link

The opener and host reconcile the signed roster on the existing encrypted desktop link. The opener sets `purpose` to `agent.jobs.v1` on its first roster frame. The host must echo it before any task, file, or card is sent. Missing support means “Update agent_b on <machine>”. A job session cannot change purpose or dispatch a desktop request. Job ports and window handles are never issued. The peer is the verified ticket key on this roster. Disconnecting is distinct from revoking membership.

Every application frame has `kind` equal to `agent.jobs.v1` for control or `part` for file-bearing payloads. Its `data` is a byte string (standard base64 in desktop JSON) encoding one UTF-8 JSON object. The ordinary direct-only part rule also covers replays. Send and receive files only on LAN or direct. Wait for one of those routes before sending a task or answer with any file. A relay sees routing identifiers, ciphertext lengths and timing.

## Objects and fields

- AgentCard uses `name`, `description`, `version`, `supportedInterfaces` (each `url`, `protocolBinding` and `protocolVersion`), `capabilities`, `defaultInputModes`, `defaultOutputModes` and `skills` (each `id`, `name`, `description` and `tags`). The custom interface URL is relative to a trusted installation in the sense that only that peer can resolve its opaque agent ID. No URL is fetched.
- Task uses `id` (128 random bits, lowercase hex), `contextId` (request lineage), `status`, optional `history` and optional `artifacts`. TaskStatus uses `state` and optional `message`. Submitted work has one history message. Results use the status message and any output artifacts.
- Message uses `messageId`, `role` (`ROLE_USER` for the request, `ROLE_AGENT` for the result) and `parts`. A Part holds `text` or a `url` of the form `urn:sha256:<digest>` plus `filename` and `mediaType`. File URLs refer only to verified bytes on this link. Artifact uses `artifactId` and `parts`.
- The binding envelope carries `op`, `id` and, as appropriate, `agent`, `task`, `index`, `offset`, `data`, `end`. An offer or result with files precedes sequential parts indexed in message or artifact order. Parts carry at most 512 KiB each. Each file is limited to the smaller of 500,000,000 bytes and the attachment limit. Receiver-local storage uses received/<job>/ with read-only files and a sender, time and SHA-256 receipt.
- Neither permission nor a grant, tool list, trusted folder or claimed counters are part of this binding. Unknown fields fail decoding. The receiving machine selects the local agent, approval mode and budgets. Default off, ask indefinitely, ask with a five-minute timer, or run. The task starts in Ask with outside content. One active job and 20 accepted jobs per rolling hour per sender. Request and hop accounting is local.

## Delivery

The sender saves a submitted task before attempting delivery. Each receiver records it before dispatch. Ask maps to TASK_STATE_INPUT_REQUIRED, queued to TASK_STATE_SUBMITTED, running to TASK_STATE_WORKING. Terminal states are TASK_STATE_COMPLETED, TASK_STATE_FAILED, TASK_STATE_REJECTED and TASK_STATE_CANCELED. A status frame (`op` equal to `status`, task ID and task with status) updates the sender without invoking the model. Repeat the same task ID on reconnection. A journaled job is never restarted automatically. Retain a result until the sender journals it and sends an ack. Repeated results get the same ack. Cancellation is scoped to the original peer and ID. A missing peer leaves a cancelable waiting record. A removed peer loses access and its active work ends. The profile spool is shared with local jobs (1,000 records, 32 MiB).

## Vectors

### Machine discovery

A `card` frame carries a fresh id and one AgentCard on a negotiated job link. Its name must match the signed member. Its interface is the fixed local machine binding. Skills name public agents. The description is the shared Good for line. The metadata holds system, processor, RAM, graphics and VRAM, free disk (bytes), catalog models and loaded state, known programs, default agent, busy and whether this peer can send work. Unknown facts are omitted. Names and the Good for line are shared labels. Keep private details out of them.

No folder names, file names, addresses, user names, keys, chats or other machines are collected. No broker directory receives cards. Each peer keeps the last observation and its local receipt time for disconnected machines. A roster removal invalidates that entry. Busy is advisory. The model chooses a destination and the receiving machine applies its current policy.

The objects below are a card and decoded frame payloads, in order. The example file contains the three bytes `abc`.

```json
{"name":"Reports","description":"Prepare reports","version":"1","supportedInterfaces":[{"url":"agentb://local/reports","protocolBinding":"https://agentb.app/bindings/jobs/v1","protocolVersion":"1.0"}],"capabilities":{},"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"],"skills":[{"id":"report","name":"Report","description":"Prepare a report","tags":["report"]}]}
{"op":"submit","id":"11111111111111111111111111111111","agent":"reports","task":{"id":"11111111111111111111111111111111","contextId":"22222222222222222222222222222222","status":{"state":"TASK_STATE_SUBMITTED"},"history":[{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"Prepare a report."}]}]}}
{"op":"result","id":"11111111111111111111111111111111","task":{"id":"11111111111111111111111111111111","contextId":"22222222222222222222222222222222","status":{"state":"TASK_STATE_COMPLETED","message":{"messageId":"m2","role":"ROLE_AGENT","parts":[{"text":"Report ready."}]}},"artifacts":[{"artifactId":"a1","parts":[{"url":"urn:sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad","filename":"report.txt","mediaType":"text/plain"}]}]}}
{"op":"chunk","id":"11111111111111111111111111111111","data":"YWJj","end":true}
{"op":"ack","id":"11111111111111111111111111111111"}
```

Reject an unknown operation, HTTP target, changed peer, mismatched task ID, noncontiguous offset or incorrect digest. A task with `"approval":true` or `"hop":0` is invalid.
