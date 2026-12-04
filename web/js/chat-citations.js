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

export function recordCitationSource(sources, item) {
  if (item?.type !== "tool" || item.result?.ok !== true) return;
  const add = (key, value) => { if (key && sources.size < 64) sources.set(key, value); };
  if (item.name === "fetch_url") {
    const result = item.result;
    const rows = Array.isArray(result.sources) ? result.sources : (result.status >= 200 && result.status < 300 ? [result] : []);
    for (const row of rows) {
      const url = httpAddress(row?.url || item.args?.url), final = httpAddress(row?.final_url) || url;
      if (!url || !final) continue;
      const source = { url: final };
      add(url, source);
      add(final, source);
    }
  } else if (item.name === "read_file") {
    const path = localPath(item.args?.path);
    if (path) add(`local:${path}`, { path });
  }
}

export function findCitations(lines, sources) {
  const citations = new Map();
  if (!sources?.size) return citations;
  const ambiguous = new Set();
  let fenced = false;
  for (const line of lines) {
    if (line.trimStart().startsWith("```")) { fenced = !fenced; continue; }
    if (fenced) continue;
    const match = reference.exec(line);
    if (!match) continue;
    const [, number, title, address] = match;
    const location = lineLocation.exec(address);
    const web = sources.get(httpAddress(address));
    const path = localPath(location ? address.slice(0, location.index) : address);
    const file = path && sources.get(`local:${path}`);
    if (!web && !file || ambiguous.has(number)) continue;
    if (citations.has(number) && citations.get(number).address !== address) {
      citations.delete(number);
      ambiguous.add(number);
    } else citations.set(number, { ...(web || file), title, address, line: file && !web ? Number(location?.[1]) || 0 : 0 });
  }
  return citations;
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
