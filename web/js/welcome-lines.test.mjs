// Item 36g (34b check 3): the empty chat's saying.
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { WELCOME_LINES, drawLine, welcomeMark } from "./welcome-lines.js";

const memory = () => { const values = new Map(); return { getItem: (key) => values.get(key) ?? null, setItem: (key, value) => values.set(key, String(value)), values }; };

test("at least a hundred distinct short sayings are bundled", () => {
  assert.ok(WELCOME_LINES.length >= 100, `${WELCOME_LINES.length} lines`);
  assert.equal(new Set(WELCOME_LINES).size, WELCOME_LINES.length);
  for (const line of WELCOME_LINES) assert.ok(line.length > 0 && line.length <= 60, line);
});

test("a chat keeps its saying; the pool is used up before a saying repeats, never twice in a row", () => {
  const storage = memory();
  const first = drawLine("chat-a", storage);
  assert.equal(drawLine("chat-a", storage), first, "the same chat shows the same saying");
  const seen = [first];
  for (let index = 1; index < WELCOME_LINES.length; index++) seen.push(drawLine(`chat-${index}`, storage));
  assert.equal(new Set(seen).size, WELCOME_LINES.length, "every saying once before any repeats");
  for (let round = 0; round < 50; round++) {
    const before = drawLine(`last-${round}`, storage);
    const after = drawLine(`next-${round}`, storage);
    assert.notEqual(after, before);
  }
});

test("the record of chats is bounded", () => {
  const storage = memory();
  for (let index = 0; index < 500; index++) drawLine(`chat-${index}`, storage);
  const state = JSON.parse(storage.getItem("agentb.welcome"));
  assert.ok(state.chats.length <= 64, `${state.chats.length} kept`);
});

test("the sixth drawing uses the two-bowl capital and underscore from the logo", () => {
  const doc = { createElementNS: (_, tag) => ({
    tag, children: [], setAttribute(name, value) { this[name] = value; },
    append(child) { this.children.push(child); },
  }) };
  const { children } = welcomeMark(doc);
  const [capital, bar] = children.slice(5);
  assert.equal(capital.tag, "use");
  assert.equal(capital.href, "/static/assets/mark.svg#capital-b");
  assert.equal(bar.href, "/static/assets/mark.svg#underscore");
  assert.equal(bar.transform, capital.transform);
  const logo = readFileSync(new URL("../assets/mark.svg", import.meta.url), "utf8");
  const path = logo.match(/<path id="capital-b"[^>]* d="([^"]+)"/)?.[1];
  assert.match(path, /^M6 4h7l4 /, "the top edge goes straight into the upper bowl");
  assert.equal(path.match(/z/gi).length, 3, "one closed outline and two counters");
  assert.match(logo, /<path id="underscore"/);
});

test("the underscore stands as far from the t as the letters stand from each other", () => {
  // Both ends come from the files themselves: the t is the last letter path, its right edge is
  // the furthest x its path reaches plus its translate; the underscore is mark.svg's green path,
  // which under the use transform translate(TX 12) scale(40/13) translate(-6 -4) starts at
  // (x - 6) * 40/13 + TX. The letters stand 5 to 7 apart, so the t-to-underscore gap stays in
  // that band — measured on the rendered page it agrees (browser: 6.3 user units).
  const doc = { createElementNS: (_, tag) => ({
    tag, children: [], setAttribute(name, value) { this[name] = value; },
    append(child) { this.children.push(child); },
  }) };
  const { children } = welcomeMark(doc);
  const letters = children.filter((child) => child.tag === "path");
  const [capital, bar] = children.slice(5);
  assert.equal(capital.tag, "use");
  assert.equal(bar.transform, capital.transform);
  const t = letters.at(-1);
  const tRight = furthestX(t.d) + Number(t.transform.match(/translate\((\d+)/)[1]);
  const tx = Number(bar.transform.match(/translate\((\d+)/)[1]);
  const logo = readFileSync(new URL("../assets/mark.svg", import.meta.url), "utf8");
  const underscoreX = Number(logo.match(/<path id="underscore"[^>]* d="M(\d*\.?\d+)/)[1]);
  const gap = (underscoreX - 6) * (40 / 13) + tx - tRight;
  assert.ok(gap >= 5 && gap <= 7, `gap from t to underscore is ${gap.toFixed(1)} units, want 5 to 7`);
});

// The furthest x a path reaches; the mark's lettering uses only these commands.
function furthestX(d) {
  const tokens = d.match(/[A-Za-z]|-?\d*\.?\d+/g) || [];
  let x = 0, y = 0, max = -Infinity, index = 0;
  const next = () => Number(tokens[index++]);
  while (index < tokens.length) {
    switch (tokens[index++]) {
      case "M": case "L": x = next(); y = next(); break;
      case "H": x = next(); break;
      case "V": y = next(); break;
      case "m": case "l": x += next(); y += next(); break;
      case "h": x += next(); break;
      case "v": y += next(); break;
      case "Z": case "z": break;
      default: assert.fail(`unsupported path command in ${d}`);
    }
    max = Math.max(max, x);
  }
  return max;
}
