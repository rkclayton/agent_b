import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";

// Item 2pz: no prompt, string the model reads or string the page shows calls the person "the operator".
// Not words he reads: identifiers (operator_context, settings-operator-status), "chain operators",
// icon paths, the log label's match of a stored reason.
const root = path.resolve(import.meta.dirname, ".."), word = /(?<![\w-])operators?(?:'s)?(?![\w-])/i;
const exempt = /\/static\/assets\/operator-|\(user\|operator\) request\$\//;
const literals = (file, source) => file.endsWith(".md") ? [source] : file.endsWith(".html") ? [...source.replace(/<!--[\s\S]*?-->/g, "").matchAll(/>([^<>]*)</g)].map((m) => m[1])
  : [...source.replace(/'(?:\\.[^'\n]{0,9}|[^'\\\n])'/g, file.endsWith(".go") ? "0" : "$&").replace(/\/\*[\s\S]*?\*\//g, "").replace(/(^|[^:"'`\\])\/\/[^\n]*/g, "$1")
    .matchAll(/(?<!log\.Printf?\()(?:"((?:[^"\\\n]|\\.)*)"|'((?:[^'\\\n]|\\.)*)'|`([^`]*)`)/g)].map((m) => m[1] ?? m[2] ?? m[3]);

test("no prompt, model-facing string or shipped UI string calls him the operator (2pz)", () => {
  const offenders = ["prompts", "web", "internal", "cmd"].flatMap((dir) => fs.readdirSync(path.join(root, dir), { recursive: true }).map((name) => path.join(dir, name)))
    .filter((file) => /\.(md|js|html|go)$/.test(file) && !/(_test\.go|\.test\.mjs|\.spec\.mjs)$/.test(file) && !(file.endsWith(".md") && !file.startsWith("prompts") && !/SKILL\.md$/.test(file)))
    .flatMap((file) => {
      let source = fs.readFileSync(path.join(root, file), "utf8");
      return literals(file, source).filter((text) => /\s/.test(text.trim()) && word.test(text) && !exempt.test(text)).map((text) => `${file}: ${text.slice(0, 100)}`);
    });
  assert.deepEqual(offenders, [], `${offenders.length} string(s) say operator`);
});

// Item 34u: the pages shown as they are written — the rules page, the behaviour page, every
// release note — and the bundled skills the model reads, in any case.
test("no reference page, release note or bundled skill says operator (34u)", () => {
  const files = [path.join("docs", "RULES.md"), path.join("docs", "BEHAVIOUR.md"),
    ...fs.readdirSync(path.join(root, "release-notes")).filter((name) => name.endsWith(".md")).map((name) => path.join("release-notes", name)),
    ...fs.readdirSync(path.join(root, "internal", "skills", "included"), { recursive: true }).filter((name) => name.endsWith(".md")).map((name) => path.join("internal", "skills", "included", name))];
  const offenders = files.flatMap((file) => fs.readFileSync(path.join(root, file), "utf8").split(/\r?\n/)
    .map((line, index) => [line, index]).filter(([line]) => word.test(line)).map(([line, index]) => `${file}:${index + 1}: ${line.slice(0, 100)}`));
  assert.deepEqual(offenders, [], `${offenders.length} line(s) say operator`);
});
