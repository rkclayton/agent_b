import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

// Item 3ci: a streamed change restyles what changed, not the page. A rule that asks :has() of an
// ancestor and then styles a bare div, * or first child under it makes the browser restyle every
// such element on any insertion; four of them cost nine tenths of the style time of a reply.
const web = process.env.AGENTB_WEB || path.join(path.dirname(fileURLToPath(import.meta.url)), "..");
const split = (text, at) => {
  const parts = [""]; let depth = 0;
  for (const char of text) {
    depth += "([".includes(char) ? 1 : ")]".includes(char) ? -1 : 0;
    if (!depth && at.test(char)) parts.push(""); else parts[parts.length - 1] += char;
  }
  return parts.map((part) => part.trim()).filter(Boolean);
};

test("no rule styles bare elements under an ancestor it asks :has() of 3ci", () => {
  const found = [];
  for (const file of fs.readdirSync(path.join(web, "css")).filter((name) => name.endsWith(".css"))) {
    const css = fs.readFileSync(path.join(web, "css", file), "utf8").replace(/\/\*[\s\S]*?\*\//g, "").split("@media print")[0];
    for (const [, head] of css.matchAll(/([^{};]*:has\([^{};]*)\{/g)) for (const selector of split(head, /,/)) {
      const compounds = split(selector, /[\s>+~]/), subject = compounds.pop();
      if (compounds.some((part) => part.includes(":has(")) && /^(\*|div|span|p|:first-child|:last-child)(::?[\w-]+)*$/.test(subject)) found.push(`${file}: ${selector.replace(/\s+/g, " ")}`);
    }
  }
  assert.deepEqual(found, []);
});

test("the etched glow moves in steps, not at every frame 3ci", () => {
  assert.match(fs.readFileSync(path.join(web, "css/tokens.css"), "utf8"), /\.run-active \.etch-current\{[^}]*steps\(90\)/);
});
