// Item 34t: the direct-transport contract's frame numbers must never share a
// number with a protocol frame the broker client already speaks, and the
// contract's table and its vectors must agree. A collision once gave
// DIRECT_OFFER the number of REVOKE.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";

const repo = join(import.meta.dirname, "..");
const document = process.env.DIRECT_CONTRACT_DOC || join(repo, "docs", "direct-transport-v1.md");
const vectorsPath = process.env.DIRECT_CONTRACT_VECTORS || join(repo, "docs", "direct-transport-v1-vectors.json");

export function protocolFrames(source) {
  return new Map([...source.matchAll(/^\s*(Frame[A-Za-z]+)\s*=\s*0x([0-9a-fA-F]{2})\b/gm)].map((match) => [parseInt(match[2], 16), match[1]]));
}

export function contractFrames(text) {
  return new Map([...text.matchAll(/^\| `([0-9a-fA-F]{2})` \| `(DIRECT_[A-Z]+)` \|/gm)].map((match) => [match[2], parseInt(match[1], 16)]));
}

test("the contract's frames use numbers no protocol frame uses", () => {
  const protocol = protocolFrames(readFileSync(join(repo, "internal", "broker", "wire.go"), "utf8"));
  const contract = contractFrames(readFileSync(document, "utf8"));
  assert.ok(protocol.size >= 20, "the protocol frame list was read");
  assert.equal(contract.size, 5, "the contract's five frames were read");
  for (const [name, number] of contract) {
    assert.ok(!protocol.has(number), `${name} 0x${number.toString(16)} is protocol frame ${protocol.get(number)}`);
  }
});

test("the contract's table and its vectors agree", () => {
  const contract = contractFrames(readFileSync(document, "utf8"));
  const vectors = JSON.parse(readFileSync(vectorsPath, "utf8"));
  assert.ok(vectors.frame_types, "the vectors name their frame numbers");
  for (const [name, number] of contract) assert.equal(parseInt(vectors.frame_types[name], 16), number, name);
  const frames = [...vectors.accepted_setup.frames, ...vectors.refusals.map((refusal) => refusal.frame)];
  for (const frame of frames) assert.equal(parseInt(frame.frame_type, 16), contract.get(frame.frame), `${frame.frame} in the vectors`);
});

// Item 34d check 7: a vector expects only what the table names — a DIRECT_ frame
// the table lists, and a refusal reason from its reason column; a direct-transport
// reason never arrives as a protocol ERROR.
export function tableReasons(text) {
  return new Set([...text.matchAll(/^\| [^|]+ \| `(direct_[a-z_]+|peer_absent)` \|$/gm)].map((match) => match[1]));
}

export function expectationProblems(text, vectors) {
  const frames = contractFrames(text), reasons = tableReasons(text), problems = [];
  const expectations = [vectors.expect, ...vectors.refusals.map((refusal) => refusal.expect)].filter(Boolean);
  for (const expect of expectations) for (const said of Object.values(expect)) {
    for (const [, frame] of String(said).matchAll(/\b(DIRECT_[A-Z]+)\b/g)) if (!frames.has(frame)) problems.push(`${frame} is not in the table`);
    for (const [, reason] of String(said).matchAll(/\bERROR (direct_[a-z_]+)/g)) problems.push(`ERROR ${reason}: the table sends it as DIRECT_REFUSED`);
    for (const [, reason] of String(said).matchAll(/reason=([a-z_]+)/g)) if (!reasons.has(reason)) problems.push(`reason ${reason} is not in the table`);
  }
  return problems;
}

test("every vector expects only frames and reasons the table names", () => {
  const text = readFileSync(document, "utf8");
  const vectors = JSON.parse(readFileSync(vectorsPath, "utf8"));
  assert.ok(tableReasons(text).has("direct_stale") && tableReasons(text).has("direct_replay"), "the table's reasons were read");
  assert.deepEqual(expectationProblems(text, vectors), []);
  // the guard fails on revision 2's wording
  const old = { refusals: [{ expect: { broker: "ERROR direct_stale, nonfatal, not forwarded" } }, { expect: { broker: "DIRECT_REJECTED reason=direct_nope" } }] };
  assert.deepEqual(expectationProblems(text, old), ["ERROR direct_stale: the table sends it as DIRECT_REFUSED", "DIRECT_REJECTED is not in the table", "reason direct_nope is not in the table"]);
});

// Item 352: D9 and D10 are decided. The § 7.1 kind table, the vectors' relay_kinds and the
// shared client's list (internal/broker/relay_kinds.go, held to the vectors by its own test)
// agree, and no PROPOSAL mark is left on § 7.1, § 9 or the two decisions.
export function relayKindTable(text) {
  const plain = text.replace(/\r\n/g, "\n");
  const row = (label) => [...(plain.split("\n").find((line) => line.startsWith(`| ${label} | `)) ?? "").matchAll(/`([^`]+)`/g)].map((match) => match[1]);
  return { carried: row("Carried"), waits: row("Waits for a direct route") };
}

test("the relay kind table and the vectors agree, and D9 and D10 are decided", () => {
  const text = readFileSync(document, "utf8");
  const vectors = JSON.parse(readFileSync(vectorsPath, "utf8"));
  const table = relayKindTable(text);
  assert.ok(table.carried.length > 20 && table.waits.length === 13, "the table's two rows were read");
  assert.ok(table.waits.includes("file.get") && table.carried.includes("files.list"));
  assert.ok(table.waits.includes("screen.look"), "Pocket Look waits for a direct route");
  assert.ok(table.waits.includes("capture.review.photo"), "capture review photos wait for a direct route");
  const folders = JSON.parse(readFileSync(new URL("../internal/appmessage/testdata/chat-folders-v1.json", import.meta.url), "utf8"));
  assert.ok(JSON.stringify(folders).includes('"route":"chat.move"'));
  assert.deepEqual(table.carried, vectors.relay_kinds.carried.flatMap(kind => kind === "chat.create" ? [kind, "chat.move"] : [kind]));
  assert.deepEqual(vectors.relay_kinds.waits, table.waits);
  assert.equal(vectors.relay_kinds.error_word, "direct_route_required");
  assert.ok(text.includes("`direct_route_required`"), "the document names the error word");
  assert.deepEqual(vectors.relay_kinds.route_words, ["direct", "relay"]);
  assert.equal(vectors.relay_kinds.refused_answer.answer.body.error, vectors.relay_kinds.error_word);
  assert.ok(table.waits.includes(vectors.relay_kinds.refused_answer.request.route));
  for (const line of text.replace(/\r\n/g, "\n").split("\n")) {
    if (/^### 7\.1 |^\| Class \| |^- D9\. |^- D10\. /.test(line)) assert.ok(!line.includes("PROPOSAL"), `still a proposal: ${line}`);
  }
  assert.match(text, /^- D9\. DECIDED by the operator, 2026-12-06/m);
  assert.match(text, /^- D10\. DECIDED by the operator, 2026-12-06/m);
  assert.match(text, /Deferred, not built: some accounts/);
});
