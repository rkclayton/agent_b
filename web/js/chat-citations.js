import { fileURL } from "./deliverables.js";
import { externalHTTPLink } from "./external-link.js";

const reference = /^\s*\[(\d{1,3})\]\s+(.+?)\s+[—–-]\s+(\S+)\s*$/;
const lineLocation = new RegExp("#L([1-9]\\d{0,6})$");

function httpAddress(value) {
  try {
    const url = new URL(value);
    return ["http:", "https:"].includes(url.protocol) && !url.username && !url.password ? url.href : "";
  } catch { return ""; }
}

function localPath(value) {
  if (typeof value !== "string" || /^[\\/]|[:\0]/.test(value)) return "";
  const parts = value.replaceAll("\\", "/").split("/").filter(part => part && part !== ".");
  return parts.some(part => part === "..") ? "" : parts.join("/");
}

// What a source is and what the model actually received from it (item 343): the
// receipt's excerpt is the first part of the exact content delivered, never a
// refetch and never the model's own quotation of it.
const excerptOf = (item) => typeof item.result?.preview === "string" ? item.result.preview.slice(0, 600) : "";

function lineRange(args = {}) {
  const line = Number(args.line), lines = Number(args.lines);
  if (Number.isInteger(line) && line > 0) return Number.isInteger(lines) && lines > 1 ? `lines ${line}–${line + lines - 1}` : `line ${line}`;
  return "";
}

const addressPattern = /https?:\/\/[^\s<>"')\]]+/g;

export function recordCitationSource(sources, item) {
  if (item?.type !== "tool") return;
  const add = (key, value) => {
    if (!key || sources.size >= 64 && !sources.has(key)) return;
    const existing = sources.get(key);
    if (!existing || existing.state === "unavailable" || existing.kind === "search" && value.kind !== "search") sources.set(key, value);
  };
  const failed = item.result?.ok !== true;
  if (item.name === "fetch_url") {
    const result = item.result || {};
    const rows = Array.isArray(result.sources) ? result.sources : (failed || result.status >= 200 && result.status < 300 ? [result] : []);
    for (const row of rows) {
      const url = httpAddress(row?.url || item.args?.url), final = httpAddress(row?.final_url) || url;
      if (!url || !final) continue;
      const source = failed
        ? { url: final, kind: "page", state: "unavailable" }
        : { url: final, kind: "page", requested: url !== final ? url : "", excerpt: excerptOf(item) };
      add(url, source);
      add(final, source);
    }
  } else if (item.name === "read_file") {
    const path = localPath(item.args?.path);
    if (path) add(`local:${path}`, failed ? { path, kind: "file", state: "unavailable" } : { path, kind: "file", range: lineRange(item.args), excerpt: excerptOf(item) });
  } else if (item.name === "web_search" && !failed) {
    // a search result is a snippet, not a page read: each address the search
    // returned is a search source until a fetch of it replaces it.
    const text = typeof item.result?.preview === "string" ? item.result.preview : "";
    const lines = text.split(/\r?\n/);
    for (const match of text.matchAll(addressPattern)) {
      const url = httpAddress(match[0]);
      if (!url || sources.has(url)) continue;
      const at = lines.findIndex((line) => line.includes(match[0]));
      add(url, { url, kind: "search", excerpt: lines.slice(Math.max(0, at - 1), at + 2).join("\n").slice(0, 400) });
    }
  }
}

export function findCitations(lines, sources) {
  const citations = new Map();
  const ambiguous = new Set();
  let fenced = false;
  for (const line of lines) {
    if (line.trimStart().startsWith("```")) { fenced = !fenced; continue; }
    if (fenced) continue;
    const match = reference.exec(line);
    if (!match) continue;
    const [, number, title, address] = match;
    const location = lineLocation.exec(address);
    const web = sources?.get(httpAddress(address));
    const path = localPath(location ? address.slice(0, location.index) : address);
    const file = path && sources?.get(`local:${path}`);
    // a cited address with no receipt in this turn is a reference link, not a
    // source that was read; a local path without a receipt gets no file link.
    const plain = !web && !file ? (httpAddress(address) ? { url: httpAddress(address), kind: "reference" } : { kind: "reference" }) : null;
    if (ambiguous.has(number)) continue;
    if (citations.has(number) && citations.get(number).address !== address) {
      citations.delete(number);
      ambiguous.add(number);
    } else citations.set(number, { ...(web || file || plain), title, address, line: file && !web ? Number(location?.[1]) || 0 : 0 });
  }
  return citations;
}

export function sourceCardID(entryKey, number) {
  return `chat-source-${String(entryKey).replace(/[^A-Za-z0-9_-]/g, "_")}-${number}`;
}

const kindWords = { page: "Page read", file: "File read", search: "Search result, not opened", reference: "Link, not read" };

// The cards below an answer (item 343): one per cited source, two numbers for one
// address share a card, and each card says what kind of source it is.
export function createSourceCards(document, text, sources, entryKey, sessionID) {
  const citations = findCitations(String(text || "").split(/\r?\n/), sources);
  if (!citations.size) return null;
  const byAddress = new Map();
  for (const [number, source] of [...citations].sort((a, b) => Number(a[0]) - Number(b[0]))) {
    const key = source.url || source.path || source.address;
    if (!byAddress.has(key)) byAddress.set(key, { source, numbers: [] });
    byAddress.get(key).numbers.push(number);
  }
  const section = document.createElement("section");
  section.className = "chat-sources";
  section.setAttribute("aria-label", "Sources");
  for (const { source, numbers } of byAddress.values()) {
    const card = document.createElement("details");
    card.className = `chat-source-card ${source.kind || "reference"}${source.state === "unavailable" ? " unavailable" : ""}`;
    card.id = sourceCardID(entryKey, numbers[0]);
    card.dataset.citations = numbers.join(" ");
    const summary = document.createElement("summary");
    summary.textContent = `${numbers.map((number) => `[${number}]`).join(" ")} ${source.title || source.path || source.url || source.address}`;
    const facts = document.createElement("div");
    facts.className = "chat-source-facts";
    const kind = document.createElement("span");
    kind.textContent = source.state === "unavailable" ? "Not read: the read failed" : kindWords[source.kind] || kindWords.reference;
    facts.append(kind);
    if (source.url || source.path && source.kind === "file") facts.append(citationLink(document, source, source.url || source.path, sessionID));
    if (source.range || source.line) {
      const range = document.createElement("span");
      range.textContent = source.range || `line ${source.line}`;
      facts.append(range);
    }
    if (source.requested) {
      const moved = document.createElement("span");
      moved.textContent = `redirected from ${source.requested}`;
      facts.append(moved);
    }
    card.append(summary, facts);
    if (source.excerpt) {
      const excerpt = document.createElement("pre");
      excerpt.className = "chat-source-excerpt";
      excerpt.textContent = source.excerpt;
      card.append(excerpt);
    }
    section.append(card);
  }
  return section;
}

// An inline [n] opens and focuses its card below the answer (item 343).
export function openSourceCard(document, entryKey, number) {
  const card = document.getElementById(sourceCardID(entryKey, number)) ||
    [...document.querySelectorAll(".chat-source-card")].find((node) => node.id.startsWith(sourceCardID(entryKey, "")) && node.dataset.citations?.split(" ").includes(String(number)));
  if (!card) return false;
  card.open = true;
  card.querySelector("summary")?.focus({ preventScroll: false });
  card.scrollIntoView?.({ block: "nearest" });
  return true;
}

export function citationLink(document, source, label, sessionID) {
  if (source.url) return externalHTTPLink(document, source.url, label);
  const link = document.createElement("a");
  link.href = fileURL(sessionID, source.path);
  link.target = "_blank";
  link.rel = "noopener noreferrer";
  link.textContent = label;
  if (source.line) link.onclick = (event) => {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    void openTextSource(document, link, source);
  };
  return link;
}

async function openTextSource(document, anchor, source) {
  const dialog = document.createElement("dialog");
  dialog.className = "chat-source-viewer";
  dialog.setAttribute("aria-label", source.path);
  const header = document.createElement("header"), label = document.createElement("strong");
  const close = document.createElement("button"), original = anchor.cloneNode(false);
  label.textContent = `${source.path} · line ${source.line}`;
  close.type = "button";
  close.textContent = "Close";
  close.onclick = () => dialog.close();
  original.textContent = "Open file";
  header.append(label, original, close);
  const body = document.createElement("pre");
  body.textContent = "Loading…";
  const controller = new AbortController();
  dialog.addEventListener("close", () => {
    controller.abort();
    dialog.remove();
    anchor.focus({ preventScroll: true });
  }, { once: true });
  dialog.append(header, body);
  document.body.append(dialog);
  dialog.showModal();
  try {
    const response = await fetch(anchor.href, { headers: { Range: "bytes=0-262143" }, signal: controller.signal });
    if (!response.ok || !response.body) throw new Error("read failed");
    const reader = response.body.getReader(), decoder = new globalThis.TextDecoder();
    let text = "", size = 0;
    while (size < 262144) {
      const { done, value } = await reader.read();
      if (done) break;
      const chunk = value.subarray(0, 262144 - size);
      size += chunk.length;
      text += decoder.decode(chunk, { stream: true });
    }
    if (size >= 262144) void reader.cancel();
    text += decoder.decode();
    const rows = text.split(/\r?\n/);
    if (source.line > rows.length || text.includes("\0")) throw new Error("line unavailable");
    const start = Math.max(0, source.line - 6), end = Math.min(rows.length, source.line + 5);
    body.replaceChildren(...rows.slice(start, end).map((row, index) => {
      const number = start + index + 1;
      const node = document.createElement(number === source.line ? "mark" : "span");
      node.textContent = `${number}  ${row.slice(0, 4096)}\n`;
      return node;
    }));
  } catch {
    if (!controller.signal.aborted) body.textContent = "Line unavailable. Open the file to continue.";
  }
}
