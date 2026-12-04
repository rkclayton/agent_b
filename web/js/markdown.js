import { externalHTTPLink } from "./external-link.js";
import { citationLink, findCitations } from "./chat-citations.js";

export function renderMarkdown(root, text, { sources, sessionID } = {}) {
  const document = root.ownerDocument || globalThis.document;
  root.replaceChildren();
  const lines = String(text).split("\n");
  renderBlocks(document, root, lines, 0, { citations: findCitations(lines, sources), sessionID });
}

function renderBlocks(document, root, lines, depth, context) {
  const parseLists = depth < 24;
  let index = 0;
  while (index < lines.length) {
    if (lines[index].trimStart().startsWith("```")) {
      const parsed = fencedBlock(document, lines, index, lines[index].search(/\S/));
      root.append(parsed.node);
      index = parsed.next;
    } else if (parseLists && listLine(lines[index])) {
      const parsed = listBlock(document, lines, index, depth, context);
      root.append(parsed.node);
      index = parsed.next;
    } else if (headingLine(lines[index])) {
      const heading = headingLine(lines[index]);
      const node = document.createElement(`h${heading.level}`);
      node.className = "chat-markdown-heading";
      inline(document, node, heading.text, context);
      root.append(node);
      index++;
    } else if (tableAt(lines, index)) {
      const parsed = tableBlock(document, lines, index, context);
      root.append(parsed.node);
      index = parsed.next;
    } else if (ruleLine(lines[index])) {
      root.append(document.createElement("hr"));
      index++;
    } else if (lines[index].trim()) {
      const paragraph = [];
      while (index < lines.length && lines[index].trim() &&
          !startsBlock(lines, index, parseLists)) paragraph.push(lines[index++]);
      const p = document.createElement("p");
      inline(document, p, paragraph.join("\n"), context);
      root.append(p);
    } else index++;
  }
}

function startsBlock(lines, index, parseLists = true) {
  const line = lines[index];
  return line.trimStart().startsWith("```") || (parseLists && listLine(line)) ||
    headingLine(line) || tableAt(lines, index) || ruleLine(line);
}

function headingLine(line) {
  const match = /^\s{0,3}(#{1,4})\s+(.+?)\s*$/.exec(line);
  return match ? { level: match[1].length, text: match[2] } : null;
}

function ruleLine(line) {
  const value = line.trim();
  return /^(?:-{3,}|\*{3,}|_{3,})$/.test(value);
}

function tableCells(line) {
  let value = line.trim();
  if (!value.includes("|")) return null;
  if (value.startsWith("|")) value = value.slice(1);
  if (value.endsWith("|")) value = value.slice(0, -1);
  const cells = value.split("|").map((cell) => cell.trim());
  return cells.length > 1 ? cells : null;
}

function tableAt(lines, index) {
  const header = tableCells(lines[index] || "");
  const separator = tableCells(lines[index + 1] || "");
  return !!header && !!separator && header.length === separator.length && separator.every((cell) => /^:?-{3,}:?$/.test(cell));
}

function tableBlock(document, lines, start, context) {
  const headings = tableCells(lines[start]);
  const separators = tableCells(lines[start + 1]);
  const alignments = separators.map((cell) => cell.startsWith(":") && cell.endsWith(":") ? "center" : cell.endsWith(":") ? "right" : "left");
  const table = document.createElement("table");
  table.className = "chat-markdown-table";
  const thead = document.createElement("thead");
  const headingRow = document.createElement("tr");
  for (const [index, text] of headings.entries()) headingRow.append(tableCell(document, "th", text, alignments[index], context));
  thead.append(headingRow);
  const tbody = document.createElement("tbody");
  let index = start + 2;
  while (index < lines.length) {
    const cells = tableCells(lines[index]);
    if (!cells) break;
    const row = document.createElement("tr");
    for (let column = 0; column < headings.length; column++) row.append(tableCell(document, "td", cells[column] || "", alignments[column], context));
    tbody.append(row);
    index++;
  }
  table.append(thead, tbody);
  const scroll = document.createElement("div");
  scroll.className = "chat-markdown-table-scroll";
  scroll.setAttribute("tabindex", "0");
  scroll.append(table);
  return { node: scroll, next: index };
}

function tableCell(document, tagName, text, alignment, context) {
  const cell = document.createElement(tagName);
  cell.style.textAlign = alignment;
  inline(document, cell, text, context);
  return cell;
}

function listLine(line) {
  const match = /^([ \t]*)([-+*]|\d+[.)])([ \t]+)(.*)$/.exec(line);
  if (!match) return null;
  const [, padding, marker, gap, text] = match;
  return { indent: padding.length, contentIndent: padding.length + marker.length + gap.length,
    start: /^\d/.test(marker) ? marker.slice(0, -1) : null, text };
}

function listBlock(document, lines, start, depth, context) {
  const first = listLine(lines[start]);
  const ordered = first.start !== null;
  const list = document.createElement(ordered ? "ol" : "ul");
  if (ordered) list.setAttribute("start", first.start);
  let index = start;
  while (index < lines.length) {
    const match = listLine(lines[index]);
    if (!match || match.indent !== first.indent || (match.start !== null) !== ordered) break;
    const body = [match.text];
    let separated = false;
    let fenced = match.text.trimStart().startsWith("```");
    const item = document.createElement("li");
    index++;
    while (index < lines.length) {
      const source = lines[index];
      const indent = source.search(/\S/);
      if (indent < 0) {
        body.push("");
        separated = true;
      } else {
        // A non-indented paragraph line can wrap an item with no intervening
        // blank. A sibling or a new top-level block belongs to its parent.
        if (!fenced && indent <= match.indent && (separated || startsBlock(lines, index))) break;
        const line = source.slice(Math.min(indent, match.contentIndent));
        body.push(line);
        separated = false;
        if (line.trimStart().startsWith("```")) fenced = !fenced;
      }
      index++;
    }
    renderBlocks(document, item, body, depth + 1, context);
    list.append(item);
  }
  if (ordered) list.setAttribute("style", `--list-digits:${String(Number(first.start) + list.children.length - 1).length}`);
  return { node: list, next: index };
}

function fencedBlock(document, lines, start, indent) {
  const code = [];
  // KEEP THE INFO STRING. The opening fence may carry a language
  // and it was thrown away, so a reader could not tell PowerShell from JSON
  // without reading the code. No highlighting in this item — the label, and the
  // hook for it.
  const info = lines[start].trimStart().replace(/^`+/, "").trim().split(/\s+/)[0] || "";
  let index = start + 1;
  while (index < lines.length && !lines[index].trimStart().startsWith("```")) {
    const line = lines[index++];
    code.push(line.slice(Math.min(indent, line.length)));
  }
  if (index < lines.length) index++;
  const wrapper = document.createElement("div");
  wrapper.className = "code-block";
  const button = document.createElement("button");
  button.type = "button";
  button.className = "code-copy";
 // the copy control STOPS BORROWING THE PAPERCLIP. The same glyph
  // meant "attach a file" in the composer and "copy this" here, which teaches a
  // reader that a glyph means whatever the surface feels like. Two overlapping
  // squares is the copy idiom and it is not used for anything else here.
  button.textContent = "⧉";
  button.ariaLabel = "Copy code";
  button.title = "Copy code";
  const value = code.join("\n");
  button.onclick = () => navigator.clipboard?.writeText(value);
  const pre = document.createElement("pre");
  pre.textContent = value;
  // (b) and (c): a labelled fence says what it is; an UNLABELLED one renders
  // exactly as it does today, because a local model will not always comply and
  // the reader must never be worse off than before the instruction existed.
  wrapper.append(button, pre);
  if (info) {
    // The hook for future highlighting is the attribute; the label is what a
    // reader sees. Appended AFTER the control so the block's first child stays
    // the copy button, which is what everything else reads it as.
    wrapper.setAttribute?.("data-language", info);
    const label = document.createElement("span");
    label.className = "code-language";
    label.textContent = info;
    wrapper.append(label);
  }
  return { node: wrapper, next: index };
}

function inline(document, root, text, context) {
  const pattern = /`[^`]+`|\*\*[^*]+\*\*|\[([^\]\r\n]+)\]\(([^()\s]*(?:\([^()\s]*\)[^()\s]*)*)\)|^[ \t]*\[(\d{1,3})\][ \t]+([^\r\n]+?)[ \t]+[—–-][ \t]+(\S+)[ \t]*$|\[(\d{1,3})\]/gm;
  let at = 0;
  for (const match of text.matchAll(pattern)) {
    root.append(document.createTextNode(text.slice(at, match.index)));
    const value = match[0];
    if (match[1]) {
      const link = externalHTTPLink(document, match[2]);
      if (link) { inline(document, link, match[1]); root.append(link); }
      else root.append(document.createTextNode(value));
    } else if (match[3] || match[6]) {
      const source = context?.citations.get(match[3] || match[6]);
      const exact = match[6] || source?.title === match[4] && source?.address === match[5];
      const label = match[3] ? `[${match[3]}] ${match[4]}` : value;
      const link = source && exact && citationLink(document, source, label, context.sessionID);
      if (link && match[3]) link.setAttribute("class", "chat-citation-source");
      root.append(link || document.createTextNode(value));
    } else {
      const code = value.startsWith("`");
      const node = document.createElement(code ? "code" : "strong");
      node.textContent = code ? value.slice(1, -1) : value.slice(2, -2);
      root.append(node);
    }
    at = match.index + value.length;
  }
  root.append(document.createTextNode(text.slice(at)));
}
