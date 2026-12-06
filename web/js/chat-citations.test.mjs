import assert from "node:assert/strict";
import test from "node:test";

import { createSourceCards, findCitations, recordCitationSource, sourceCardID } from "./chat-citations.js";

function fakeDocument() {
  const make = (tag) => {
    const node = { tag, children: [], dataset: {}, attributes: {}, textContent: "", className: "", id: "",
      append(...children) { this.children.push(...children); },
      setAttribute(name, value) { this.attributes[name] = value; },
      querySelector() { return null; } };
    return node;
  };
  return { createElement: make };
}

const text = (node) => [node.textContent || "", ...(node.children || []).map(text)].join(" ");

// Item 343 check 1: cards come from the receipts of this turn only.
test("source cards show what was read, with excerpts from the delivered content", () => {
  const sources = new Map();
  recordCitationSource(sources, { type: "tool", name: "fetch_url", args: { url: "http://example.test/a" },
    result: { ok: true, sources: [{ url: "http://example.test/a", final_url: "https://example.test/final" }], preview: "Delivered page text." } });
  recordCitationSource(sources, { type: "tool", name: "read_file", args: { path: "docs/notes.md", line: 20, lines: 10 },
    result: { ok: true, preview: "20 first line read\n21 second" } });
  recordCitationSource(sources, { type: "tool", name: "read_file", args: { path: "denied.txt" }, result: { ok: false } });
  recordCitationSource(sources, { type: "tool", name: "web_search", args: { query: "x" },
    result: { ok: true, preview: "Result title\nhttps://search.example.test/item\nA snippet of the result." } });
  const answer = [
    "The page says so [1], the notes agree [2], and again [1].",
    "",
    "[1] Final page — http://example.test/a",
    "[2] Notes — docs/notes.md#L20",
    "[3] Denied — denied.txt",
    "[4] Search hit — https://search.example.test/item",
    "[5] Never opened — https://unread.example.test/",
    "[6] Same page again — https://example.test/final",
  ].join("\n");
  const section = createSourceCards(fakeDocument(), answer, sources, "turn:r1:2", "chat");
  const cards = section.children;
  const byNumber = (n) => cards.find((card) => card.dataset.citations.split(" ").includes(String(n)));

  // a redirect: the page read is the final address, and the card says where it came from
  assert.match(text(byNumber(1)), /Page read/);
  assert.match(text(byNumber(1)), /redirected from http:\/\/example\.test\/a/);
  assert.match(text(byNumber(1)), /Delivered page text\./);
  // two numbers for one address share one card
  assert.equal(byNumber(1), byNumber(6));
  assert.equal(byNumber(1).dataset.citations, "1 6");
  // a chunked file read keeps its line range and its excerpt
  assert.match(text(byNumber(2)), /File read/);
  assert.match(text(byNumber(2)), /lines 20–29/);
  assert.match(text(byNumber(2)), /20 first line read/);
  // a failed read says so and shows no excerpt
  assert.match(text(byNumber(3)), /Not read: the read failed/);
  assert.equal(byNumber(3).children.some((child) => child.className === "chat-source-excerpt"), false);
  // a search snippet is not a page read; an address never opened is a reference
  assert.match(text(byNumber(4)), /Search result, not opened/);
  assert.match(text(byNumber(4)), /A snippet of the result\./);
  assert.match(text(byNumber(5)), /Link, not read/);
  assert.equal(byNumber(1).id, sourceCardID("turn:r1:2", 1));
});

test("a fetch after a search replaces the snippet, and the answer's own quote is never evidence", () => {
  const sources = new Map();
  recordCitationSource(sources, { type: "tool", name: "web_search", result: { ok: true, preview: "https://example.test/page snippet" } });
  recordCitationSource(sources, { type: "tool", name: "fetch_url", args: { url: "https://example.test/page" }, result: { ok: true, status: 200, preview: "The page as delivered." } });
  const citations = findCitations(["[1] Page — https://example.test/page"], sources);
  assert.equal(citations.get("1").kind, "page");
  assert.equal(citations.get("1").excerpt, "The page as delivered.");
  // replay with the receipts it recorded: the same card, whatever the page says now
  const again = findCitations(["[1] Page — https://example.test/page"], sources);
  assert.deepEqual(again.get("1"), citations.get("1"));
  // a quotation in the answer is not an excerpt
  const quoted = createSourceCards(fakeDocument(), "The page says \"made up\" [1].\n\n[1] Page — https://example.test/page", sources, "k", "chat");
  assert.doesNotMatch(text(quoted), /made up/);
});

test("a local path with no receipt gets no file link", () => {
  const citations = findCitations(["[1] Secret — ../outside/secret.txt", "[2] Plain — notes.txt"], new Map());
  assert.equal(citations.get("2").kind, "reference");
  assert.equal(citations.get("2").path, undefined);
});
