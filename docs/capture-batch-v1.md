# Capture batch v1

A reviewed capture batch is the rows a phone extracted from one or more documents with one
template, after a person checked them. The phone delivers it to a route the PC defined and gets a
receipt. [The vectors](capture-batch-v1-vectors.json) hold two complete batches, invalid cases,
the canonical form and a template identity.

## Batch

| Field | Meaning |
| --- | --- |
| v, batch_id, revision, created_at | Version 1; 16 random bytes as 32 lowercase hex digits; a revision from 1 that never changes once sent; an RFC 3339 time with offset. |
| template | `id` (32 lowercase hex digits), `version` (from 1), `name`, and `digest`, the lowercase SHA-256 of the template definition's canonical form, pinned when the batch was made. |
| columns | Ordered `{id,label,type}`; `type` is `text`, `number` or `date` (YYYY-MM-DD). Up to 64. |
| documents | `{id,pages}`, up to 64, each with 1 to 500 pages. |
| rows | Up to 5,000 `{id,document,page,values}`. A row ID is stable across revisions. `values` names every column: a string, or `null` for an empty or corrected-to-empty value. |

IDs of columns, documents and rows are 1 to 32 characters of lowercase letters, digits, `_` and
`-`. Every value is a string so leading zeros and exact decimals survive; a `number` value matches
`-?[0-9]+(\.[0-9]+)?`. A batch is at most 4 MiB. Photos are not part of v1.

## Canonical form and identity

The canonical form of a JSON value sorts object keys by code unit, drops insignificant
whitespace, keeps numbers exactly as written and escapes only what JSON requires. A batch's
content identity is the SHA-256 of its canonical form, so key order and spacing never make a
different revision. The template digest is the SHA-256 of the canonical template definition: its
fields and row rules, not its name or version.

A `template_id` is made offline on the phone at first save. Renaming keeps the ID, version and
digest. An edit to fields or row rules advances the version and changes the digest. A duplicate
gets a fresh ID at version 1. One ID and version with two different digests is a conflict.

## Routes

The PC owner defines routes in Settings, Phone access, for the paired phone. A route has a name, a
kind and what it accepts. v1 has one kind: `folder`, a folder on the PC that may be a synced Drive
or OneDrive folder, accepting `csv`, `json` or both. `capture.routes` lists only this pairing's
routes; the phone never learns a folder path. Each delivery checks the route, the pairing and the
folder again.

A folder delivery writes one new file named `<template name> <first 8 of batch_id> r<revision>`
with the format's extension, and never overwrites: a taken name gets ` (2)`, ` (3)` and so on.
CSV has the column labels, then `row`, `document` and `page`; a text cell that a spreadsheet would
read as a formula starts with an apostrophe. JSON is the batch in canonical form.

## Receipts

There is one receipt per pairing, batch, revision, route and format:
`{batch_id,revision,route,format,digest,status,rows:{accepted,failed},file:{name,bytes,sha256},local,cloud,at}`.
`status` is `confirmed` once the file is written and flushed; `local` is `saved`, and `cloud` is
`not_tracked` because sync to Drive or OneDrive happens outside the PC's knowledge.

| Request again | Answer |
| --- | --- |
| The same batch revision, route and format | 200 `duplicate` with the first receipt. |
| The same, after the receipt was lost | 200 with the file already written; no second file. |
| The same revision with different content | 409 `capture_batch_changed` with the first receipt. |
| A later revision where an earlier one was confirmed to the same route and format | 409 `capture_batch_confirm` until the request carries `confirm_resubmit:true`; the corrected file is written beside the first. |
| An invalid batch | 400 `capture_batch_invalid` and nothing written. |
| A route or format not offered to this pairing | 404 `capture_route_unavailable`; a route whose folder is gone or protected answers 409 with the same code. |
| The folder could not be written | 503 `capture_batch_not_saved` with a `failed` receipt that is not kept; it is safe to send again. |
