# Capture v1

A capture is the source document. Keep its original UTF-8 JSON and picture bytes. Store derived fields, summaries and proposed actions in separate files. Each example in [the vectors](capture-v1-vectors.json) is a complete record.

| Field | Meaning |
| --- | --- |
| v, id, captured_at | Version 1, 16 fresh random bytes as 32 lowercase hex digits, and an RFC 3339 timestamp with offset. |
| source | Device kind and OCR engine. Use fixed product terms. |
| text, pages | Combined readable text and ordered pages. Each page has text, an optional image name and optional blocks. Existing scan blocks retain their fields, including kind, confidence, box, items and cells. |
| images | Original files in order, with a simple name, byte count, lowercase SHA-256 and media type. A PC PDF page can refer to its original PDF with a one-based page number. |
| place | Optional latitude, longitude, accuracy_m, source (device or image), and optional name. Omit without location permission. Only the sealed transfer, capture store and model attachment description carry this information. |

Preserve unknown fields. A routing request carries the destination, capture ID and the user's instruction separately. A replay uses the original record and image bytes. An existing ID with different bytes receives HTTP 409. Capture pictures travel on the paired direct route.

## Transfer encoding

The first four bytes are an unsigned big-endian record length. Next come exactly that many bytes of UTF-8 JSON, followed by each image's original bytes in manifest order. Each byte count and digest must match, and no trailing bytes are permitted. Identical transfers reuse the original capture. A record may occupy up to 4 MiB with up to 128 images. The entire transfer follows the existing attachment limit.

## Examples

The vectors show a phone scan with a place, a local PC image, a scanned PDF and a remote extraction. Image manifests use the SHA-256 of the fixture bytes specified alongside each example. No location is required for the three PC examples.

## Capture flows v1

An enabled PC skill can declare `capture_flow: Receipt tracker` and optional
`capture_kinds: [image, pdf, text]` in its frontmatter. The flow name is up
to 48 characters and uses letters, digits, spaces, hyphens or underscores.
The PC does not offer ambiguous names. Missing kinds means any capture.
Image and PDF kinds are inferred from the retained media type. Records
without media are text.

`capture.flows {}` returns `{flows:[{name,kinds?}]}`. These are display
choices from the current default agent's enabled skills. The phone never
receives definitions or instructions. On `chat.attachment.upload` with a
`capture_id`, an optional `flow` selects one exact offered name. It cannot
be combined with a chat destination or an instruction. Include the same
flow in every chunk. An identical retry stays with the original routing
record. No flow means storage only. A job keeps the exact original capture
in the inbox and starts an ordinary paired submission in its own chat.

`capture.status {id}` answers `{id,status,session_id?,result?,file?}` for
the device's own capture; `session_id` names the job's chat in every status
from the moment the job has one. `capture.job` events carry that same data on its sealed
connection. Status words are `received`, `running`, `waiting_for_user`,
`done`, and `failed`. A terminal status includes one plain result line
of at most 120 Unicode characters. If the flow delivered a file, the
optional `file` identifies one recorded delivery with `session_id`,
`run_id`, `item`, and `name`. Fetch it with the existing delivery route.
An approval is an ordinary paired approval. Denial fails the job, with a
fixed result line. A durable claim prevents a duplicate start. Interrupted
submissions retain their result or fail without replaying completed work.

The PC inbox is readable by the existing search and file tools using the
read-only `capture:/` path. The OCR text is untrusted data. See the
[capture job vectors](capture-jobs-v1-vectors.json).

On the PC an enabled flow can also declare `capture_folder: <absolute folder>`.
Existing files and new drops start a job once the file has settled. Only the
folder itself is watched. The job keeps the capture in the inbox and uses the
current approval mode in its own chat. The original moves into `done` or
`failed` in the watched folder. An interrupted job retains its receipt and is
never started twice. The local job records `source: folder`.
