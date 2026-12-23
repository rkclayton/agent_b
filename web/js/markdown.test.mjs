import assert from "node:assert/strict";
import test from "node:test";

import { numericColumn, renderMarkdown } from "./markdown.js";
import { recordCitationSource } from "./chat-citations.js";

class FakeNode {
  constructor(ownerDocument, tagName = "") {
    this.ownerDocument = ownerDocument;
    this.tagName = tagName;
    this.children = [];
    this._text = "";
    this.style = {};
  }

  setAttribute(name, value) {
    (this.attributes ||= {})[name] = String(value);
  }

  append(...nodes) {
    this.children.push(...nodes);
  }

  replaceChildren(...nodes) {
    this.children = [...nodes];
    this._text = "";
  }

  set textContent(value) {
    this.children = [];
    this._text = String(value);
  }

  get textContent() {
    return this._text + this.children.map((child) => child.textContent).join("");
  }
}

class FakeDocument {
  createElement(tagName) {
    return new FakeNode(this, tagName);
  }

  createTextNode(text) {
    const node = new FakeNode(this);
    node.textContent = text;
    return node;
  }
}

test("numbered citations resolve only through the recorded sources in the response", () => {
  const document = new FakeDocument(), root = new FakeNode(document);
  const sources = new Map();
  recordCitationSource(sources, { type: "tool", name: "fetch_url", result: { ok: true, sources: [
    { url: "https://example.test/initial", final_url: "https://example.test/final" }, { url: "https://example.test/second" },
  ] } });
  recordCitationSource(sources, { type: "tool", name: "fetch_url", result: { ok: false, url: "https://example.test/failed" } });
  recordCitationSource(sources, { type: "tool", name: "read_file", args: { path: "notes.txt" }, result: { ok: true } });
  renderMarkdown(root, "Finding [1] [2] [3] [4]. [Other](https://example.test/other)\n\n[1] First — https://example.test/initial\n[2] Second — https://example.test/second\n[3] Failed — https://example.test/failed\n[4] Notebook — notes.txt#L12", { sources, sessionID: "chat" });
  const links = root.children.flatMap(paragraph => paragraph.children).filter(child => child.tagName === "a");
  assert.deepEqual(links.map(link => [link.textContent, link.attributes?.href || link.href]), [
    ["[1]", "https://example.test/final"], ["[2]", "https://example.test/second"], ["[4]", "/api/files/notes.txt?session=chat"],
    ["Other", "https://example.test/other"], ["[1] First", "https://example.test/final"], ["[2] Second", "https://example.test/second"], ["[4] Notebook", "/api/files/notes.txt?session=chat"],
  ]);
  assert.match(root.textContent, /\[3\] Failed — https:\/\/example.test\/failed/);
  renderMarkdown(root, "Finding [1]\n\n[1] First — https://example.test/initial");
  assert.equal(root.children.flatMap(paragraph => paragraph.children).filter(child => child.tagName === "a").length, 0);
});

test("successive cumulative stream renders replace rather than append", () => {
  const document = new FakeDocument();
  const root = new FakeNode(document, "div");

  renderMarkdown(root, "Hey! Not");
  renderMarkdown(root, "Hey! Not much — just");
  renderMarkdown(root, "Hey! Not much — just here in the console.");

  assert.equal(root.children.length, 1);
  assert.equal(root.textContent, "Hey! Not much — just here in the console.");
});

test("task-list items draw a box and never their brackets", () => {
  const document = new FakeDocument();
  const root = new FakeNode(document, "div");
  renderMarkdown(root, "- [ ] Rain jacket\n- [x] Water **shoes**\n- [link](https://example.org)\n- plain [ ] text\n\n1. [X] Pack");
  const [first, second, link, plain] = root.children[0].children;
  assert.deepEqual([first, second].map(item => [item.children[0].className, item.children[0].attributes["aria-label"]]), [["task-box", "Not done"], ["task-box done", "Done"]]);
  assert.equal(first.textContent, "Rain jacket");
  assert.equal(second.textContent, "Water shoes");
  assert.equal(link.className, undefined);
  assert.equal(plain.textContent, "plain [ ] text");
  assert.equal(root.children[1].children[0].children[0].className, "task-box done");
});

test("numbered lists retain fenced blocks and copy code without markdown chrome", async () => {
  const document = new FakeDocument();
  const root = new FakeNode(document, "div");
  let copied = "";
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { clipboard: { writeText: async (value) => { copied = value; } } } });

  renderMarkdown(root, "1. First step\n   ```powershell\n   Get-Process\n   ```\n2. Second `step`");

  assert.equal(root.children[0].tagName, "ol");
  assert.equal(root.children[0].children.length, 2);
  const block = root.children[0].children[0].children[1];
  assert.equal(block.className, "code-block");
  // Item 2m8 (d), rel-1.24.0: the copy control stopped borrowing the
  // composer's paperclip, which meant "attach a file" one surface away.
  assert.equal(block.children[0].textContent, "⧉");
  assert.equal(block.children[0].ariaLabel, "Copy code");
  assert.equal(block.children[1].textContent, "Get-Process");
  await block.children[0].onclick();
  assert.equal(copied, "Get-Process");
});

test("prose-only messages have no copy control", () => {
  const document = new FakeDocument();
  const root = new FakeNode(document, "div");
  renderMarkdown(root, "Plain prose with `inline code`.");
  assert.equal(root.children.length, 1);
  assert.equal(root.children[0].tagName, "p");
});

test("known fences highlight source without changing streamed text or copy", async () => {
  const document = new FakeDocument();
  const root = new FakeNode(document, "div");
  let copied;
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { clipboard: { writeText: async (value) => { copied = value; } } } });
  const samples = [
    ["powershell", "if ($name) { '<tag>' } # comment"],
    ["python", "def demo():\n    return '<tag>' # comment"],
    ["javascript", "const value = '<tag>'; // comment"],
    ["typescript", "interface Result { value: string }"],
    ["go", "func demo() string { return \"<tag>\" }"],
    ["json", '{"count": 4, "value": "<tag>"}'],
    ["unknown", "<tag>"],
    ["", "<tag>"],
  ];
  for (const [language, source] of samples) {
    const fence = String.fromCharCode(96).repeat(3);
    renderMarkdown(root, fence + language + "\n" + source.slice(0, 12));
    renderMarkdown(root, fence + language + "\n" + source + "\n" + fence);
    const [copy, pre] = root.children[0].children;
    assert.equal(pre.textContent, source);
    assert.equal(pre.children.some(child => child.tagName === "span"), Boolean(language && language !== "unknown"));
    assert.equal(pre.children.some(child => child.tagName && child.tagName !== "span"), false);
    await copy.onclick();
    assert.equal(copied, source);
  }
});

test("2w0 headings, pipe tables and rules render without changing pipe prose", () => {
  const document = new FakeDocument();
  const root = new FakeNode(document, "div");
  renderMarkdown(root, "## Results\n\n| Name | State | Note |\n| :--- | :---: | ---: |\n| alpha | **ready** | `12` |\n\n---\n\nA lone | stays prose.");

  assert.equal(root.children[0].tagName, "h2");
  assert.equal(root.children[0].className, "chat-markdown-heading");
  assert.equal(root.children[0].textContent, "Results");
  assert.equal(root.children[1].className, "chat-markdown-table-scroll");
  const table = root.children[1].children[0];
  assert.equal(table.tagName, "table");
  assert.equal(table.className, "chat-markdown-table");
  assert.deepEqual(table.children[0].children[0].children.map((cell) => [cell.tagName, cell.textContent, cell.style.textAlign]), [
    ["th", "Name", "left"], ["th", "State", "center"], ["th", "Note", "right"],
  ]);
  assert.deepEqual(table.children[1].children[0].children.map((cell) => [cell.tagName, cell.textContent, cell.children.find((child) => child.tagName)?.tagName || ""]), [
    ["td", "alpha", ""], ["td", "ready", "strong"], ["td", "12", "code"],
  ]);
  assert.equal(root.children[2].tagName, "hr");
  assert.equal(root.children[3].tagName, "p");
  assert.equal(root.children[3].textContent, "A lone | stays prose.");
});

test("an unmarked all-numbers column is set right with its heading; mixed and marked columns are not 36e", () => {
  assert.equal(numericColumn(["499", "1,422", "—"]), true);
  assert.equal(numericColumn(["4.5 GB", "38 MB", "-3", "+12 %"]), true);
  assert.equal(numericColumn(["O60", "472"]), false);
  assert.equal(numericColumn(["—", ""]), false);
  const document = new FakeDocument();
  const root = new FakeNode(document, "div");
  renderMarkdown(root, "| Name | Count | Code | Marked |\n|---|---|---|:---|\n| a | 12 | O60 | 3 |\n| b | 1,400 | 7 | 40 |");
  const table = root.children[0].children[0];
  const classes = (row) => row.children.map((cell) => cell.className || "");
  assert.deepEqual(classes(table.children[0].children[0]), ["", "num", "", ""]);
  assert.deepEqual(classes(table.children[1].children[0]), ["", "num", "", ""]);
  assert.deepEqual(table.children[0].children[0].children.map((cell) => cell.style.textAlign || ""), ["", "", "", "left"]);
});
