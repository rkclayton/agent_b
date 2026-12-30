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

The inbox holds uncertain documents, duplicates and captures waiting for Send.
The local browser approves a capture through `POST /api/files/captures/send-anyway` with
`{"id":"<capture id>"}`. The approved capture uses the same checked
destination. The audit at `captures/history.jsonl` is available as untrusted,
read-only text through `capture:/history.jsonl`. Delivered original photos
are retained for 30 days.

## API destinations

Set `kind` to `api` and `service` to the name of a configured HTTP service.
Settings shows its host. The service supplies its address and credentials.
The skill supplies a `send` request and the `answer_id` field in the JSON reply.

```json
{
  "kind": "api",
  "service": "Stockroom",
  "send": {
    "method": "POST",
    "path": "inbound/captures",
    "body": {"reference": "${capture_id}", "vendor": "${vendor}"},
    "photo": {"kind": "multipart", "field": "document"}
  },
  "find": {"method": "GET", "path": "inbound/lookup", "query": {"reference": "${capture_id}"}},
  "answer_id": "id"
}
```

Paths are fixed within the registered service. A whole JSON value such as
`${vendor}` is replaced with the checked value, including its type. A missing
field leaves the capture in the inbox. Query values are URL-encoded. A
multipart request places the body in the `json` part and attaches each original
page under the configured field. With `photo.kind` set to `base64`, that field
holds one base64 string for a single page or an array of strings for several
pages. Omit `photo` to send fields alone.

The original capture ID is the `Idempotency-Key` on every attempt. An API that
receives repeated requests uses that key to return the original receipt. If
the skill declares a `find` request, it must look up the capture ID and return
the receipt or HTTP 404. A confirmed response records the HTTP status and ID
in the audit. A service refusal stays in the inbox with its short message.

Declare `change` and `take_back` requests when the service supports those
operations. An API destination without `take_back` waits for Send by default.
Use `ask_first: false` to send immediately or `ask_first: true` to require Send
for any destination. The HTTP service's confirmation setting also applies.

## Review a delivery

A finished capture can move to another kind, have a field corrected, or be
taken back and put back. Moving to a kind used previously restores its saved
fields and corrections. Moving to a new kind reads that kind once and lists
missing or unchecked fields. A folder change edits only the matching CSV rows
and verified copies. An API correction or take-back uses the corresponding
request. Use `${destination_id}` in its body or query for the saved service ID.
Each change has a stable request key for retries. The receipt is checked again
before a service location changes.

Take back a day, a kind or both in one request. The reply lists any item that
could not be changed, including a changed destination copy. Review actions that
need the original are unavailable after 30 days. The original remains intact
while still retained.

`capture:/corrections/<skill>.jsonl` lists corrections with before and after,
person or phone, time, skill hash and the running count for that field and
skill version. The same record appears in the append-only capture history.

When a capture kind is enabled, the camera next to the chat list opens
Captures. The badge counts captures that need a decision. The page lists the
latest captures with thumbnails. Search matches the displayed name, kind,
destination and checked field values. Select a row for its picture, fields,
destination, available actions and history. Choosing a kind for an inbox
capture leaves it ready for review until you press Send.

A day's Undo applies to the eligible rows currently shown for that day.
Put back returns the rows successfully taken back. Changes from a paired
phone update the open page.
