# Capture router

Enable a capture kind in Skills. A phone photo sent without a chat or a chosen
flow is queued in the order it arrives. An existing capture flow still runs
when the phone selects it.

A skill's `capture_type` names the kind. Its body describes how to recognise
and read the document. In `fields.json`, list the `fields`, name a scalar
`main` field, and optionally give `same_when` fields and `sums`.

- A scalar field has a `name`, a `type` of `text`, `number` or `date`, and
  a `source` of `printed`, `seen` or `barcode`. It can set `required` or
  `repeated`. A `rows` field sets `repeated` and has its own scalar `fields`.
- A sum names a scalar numeric `result` and terms to `add` or `subtract`.
  A term such as `lines.amount` adds the values for that column. The total
  must agree within a cent when all parts are present.
- The optional `vin_check_digit` check uses the position-nine check in
  [49 CFR § 565.15](https://www.law.cornell.edu/cfr/text/49/565.15).

`destination.json` may name a `kind` of `folder`, an absolute `folder` and a
short display `name`. Without the file, the destination is
`Captures/<kind>` under the operator's files folder. The chosen destination
receives separately copied photos and a CSV with `capture_id` as its final
column. The router writes an intent before copying or adding a row and
checks existing output when it resumes.

The model reads a smaller copy of the pages and the phone's text. Its answer
can choose an enabled kind and return field values. The desktop validates
the results and performs delivery. The call has no tools and creates no chat.

The inbox holds uncertain documents and duplicates. The local browser can
approve an existing duplicate through `POST /api/files/captures/send-anyway` with
`{"id":"<capture id>"}`. The approved capture uses the same checked
destination. The audit at `captures/history.jsonl` is available as untrusted,
read-only text through `capture:/history.jsonl`. Delivered original photos
are retained for 30 days.
