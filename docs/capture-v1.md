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
