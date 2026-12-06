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
