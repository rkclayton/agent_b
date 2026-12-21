import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { changeCountLine, changedFiles, diffPreview, partialComparison, partialNoteMemory, renderFileChanges } from "./file-changes.js";
import { splitSource } from "../../tests/split-sources.mjs";

const node = (tag) => ({ tag, children: [], textContent: "", className: "", append(...children) { this.children.push(...children); }, addEventListener() {} });
const document = { createElement: node, createTextNode: (text) => ({ text }) };
const lines = (root) => {
  const found = [];
  const walk = (item) => { if (item.textContent) found.push(item.textContent); for (const child of item.children || []) walk(child); };
  walk(root);
  return found;
};
const partial = { status: "partial_workspace", watched: 125, of: 200 };
const edited = { path: "file-007.txt", diff: "--- a/file-007.txt\n+++ b/file-007.txt\n@@ -1 +1 @@\n-line 7\n+edited" };

test("a command that changed no file shows nothing under it, in a large folder or not 36c", async () => {
  assert.deepEqual(changedFiles([partial]), []);
  assert.deepEqual(changedFiles(undefined), []);
  assert.deepEqual(lines(renderFileChanges(document, [partial], true, () => {}, "")), []);
  // the chat skips such a result before drawing anything for it
  const chat = splitSource("chat.js");
  assert.match(chat, /if \(changedFiles\(changes\)\.length === 0\) continue;/);
});

test("a changed file in a large folder shows the heading, the file and the comparison once 36c", () => {
  const comparison = partialComparison([edited, partial]);
  assert.equal(comparison.line, "Compared 125 of 200 files; changes to the others are not shown");
  const once = partialNoteMemory();
  const first = lines(renderFileChanges(document, [edited, partial], true, () => {}, once("call-1", comparison) ? comparison.line : ""));
  assert.deepEqual(first, ["Folder changes observed during command", "file-007.txt", "@@ -1 +1 @@", "-line 7", "+edited", comparison.line]);
  const second = lines(renderFileChanges(document, [edited, partial], true, () => {}, once("call-2", comparison) ? comparison.line : ""));
  assert.deepEqual(second, ["Folder changes observed during command", "file-007.txt", "@@ -1 +1 @@", "-line 7", "+edited"]);
  // the result it was drawn under keeps it when the view is rebuilt
  assert.equal(once("call-1", comparison), true);
  assert.equal(once("call-2", comparison), false);
  // new numbers are said again
  assert.equal(once("call-3", partialComparison([{ ...partial, of: 240 }])), true);
  assert.equal(partialComparison([{ ...partial, at_least: true }]).line, "Compared 125 of at least 200 files; changes to the others are not shown");
});

test("a folder under the limit draws a change as before 36c", () => {
  assert.equal(partialComparison([edited]), null);
  assert.deepEqual(lines(renderFileChanges(document, [edited], true, () => {})), ["Folder changes observed during command", "file-007.txt", "@@ -1 +1 @@", "-line 7", "+edited"]);
  assert.deepEqual(lines(renderFileChanges(document, [edited], false, () => {})), ["file-007.txt", "@@ -1 +1 @@", "-line 7", "+edited"]);
});

test("the comparison memory stays bounded 36c", () => {
  const once = partialNoteMemory(4);
  for (let index = 0; index < 50; index++) once(`call-${index}`, partialComparison([{ ...partial, of: index }]));
  // the oldest decisions are forgotten; the newest is kept
  assert.equal(once("call-49", partialComparison([{ ...partial, of: 49 }])), true);
});

const diffOf = (count) => ["--- a/notes.txt", "+++ b/notes.txt", "@@ -1,1 +1,1 @@", ...Array.from({ length: count - 1 }, (_, index) => ` context ${index}`)].join("\n");

test("a change of 20 lines or fewer is drawn whole; a longer one shows 12 and says how many more 36k", () => {
  for (const count of [9, 12, 20]) {
    const shown = lines(renderFileChanges(document, [{ path: "notes.txt", diff: diffOf(count) }], false, () => {}));
    assert.equal(shown.length, 1 + count, `${count} lines`);
    assert.equal(shown.some((line) => line.startsWith("Show ")), false, `${count} lines`);
  }
  const long = lines(renderFileChanges(document, [{ path: "notes.txt", diff: diffOf(21) }], false, () => {}));
  assert.equal(long.length, 1 + 12 + 1);
  assert.equal(long.at(-1), "Show 9 more lines");
  const { shown, hidden } = diffPreview(diffOf(21).split("\n").slice(2));
  assert.equal(shown.length, 12);
  assert.deepEqual(hidden, Array.from({ length: 9 }, (_, index) => ` context ${index + 11}`));
  // Show full change is gone
  assert.equal(long.includes("Show full change"), false);
});

test("a change cut at its limit gives both counts and what was kept; a new file its length 36k", () => {
  const cut = { path: "big.go", diff: diffOf(180), added: 412, removed: 388, cut: true };
  const drawn = lines(renderFileChanges(document, [cut], true, () => {}));
  assert.equal(drawn[2], "+412 −388 lines · first 180 kept");
  assert.equal(drawn.some((line) => /Diff exceeds the capture limit/.test(line)), false);
  assert.equal(drawn.at(-1), "Show 168 more lines");
  const created = { path: "new.go", diff: ["--- /dev/null", "+++ b/new.go", "@@ -0,0 +1,300 @@", ...Array.from({ length: 300 }, (_, index) => `+line ${index}`)].join("\n"), added: 300 };
  assert.equal(lines(renderFileChanges(document, [created], false, () => {}))[1], "New file · 300 lines");
  assert.equal(changeCountLine({ diff: diffOf(3), added: 1, removed: 1 }, []), "");
  // only a file that was not compared at all is a notice, with its size
  assert.deepEqual(lines(renderFileChanges(document, [{ path: "huge.bin", status: "size_limit", bytes: 90 * 1024 }], false, () => {})), ["huge.bin", "File over 64 KiB · not compared · 90 KiB"]);
});
