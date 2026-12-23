import { externalHTTPLink } from "./external-link.js";
import { citationLink, findCitations, openSourceCard, sourceCardID } from "./chat-citations.js";
import { openArtifactDialog } from "./artifact-dialog.js";
import { copyTableText, delimitedRows } from "./tabular-values.js";
import { renderCode } from "./code-highlight.js";

let tableSizeObserver;

export function renderMarkdown(root, text, { sources, sessionID, sourceKey } = {}) {
  const document = root.ownerDocument || globalThis.document;
  root.replaceChildren();
  const lines = String(text).split("\n");
  renderBlocks(document, root, lines, 0, { citations: findCitations(lines, sources), sessionID, sourceKey });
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
  const value = line.trim();
  if (!value.includes("|")) return null;
  const cells = [];
  let cell = "";
  let lastWasSeparator = false;
  for (let index = value.startsWith("|") ? 1 : 0; index < value.length; index++) {
    const character = value[index];
    lastWasSeparator = character === "|";
    if (character === "\\" && ["|", "\\"].includes(value[index + 1])) cell += value[++index];
    else if (lastWasSeparator) { cells.push(cell.trim()); cell = ""; }
    else cell += character;
  }
  if (!lastWasSeparator) cells.push(cell.trim());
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
  // a mark the table gives is kept; an unmarked column is left for the numbers rule below (item 36e)
  const alignments = separators.map((cell) => cell.startsWith(":") && cell.endsWith(":") ? "center" : cell.endsWith(":") ? "right" : cell.startsWith(":") ? "left" : "");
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
    for (let column = 0; column < headings.length; column++) {
      const cell = tableCell(document, "td", cells[column] || "", alignments[column], context);
      cell.setAttribute("data-heading", headingRow.children[column].textContent);
      row.append(cell);
    }
    tbody.append(row);
    index++;
  }
  table.append(thead, tbody);
  // item 36e rule 5: an unmarked column whose every body cell is a number is set right with
  // even digit widths, its heading included
  for (const [column, alignment] of alignments.entries()) {
    if (alignment) continue;
    const values = Array.from(tbody.children, (row) => row.children[column]);
    if (numericColumn(values.map((cell) => cell.textContent))) for (const cell of [headingRow.children[column], ...values]) cell.className = "num";
  }
  const scroll = document.createElement("div");
  scroll.className = "chat-markdown-table-scroll";
  scroll.setAttribute("tabindex", "0");
  scroll.setAttribute("data-layout-scroller", "table-well");
  scroll.append(table);
  if (document.defaultView) return { node: tableControls(document, scroll, table), next: index };
  return { node: scroll, next: index };
}

// item 36e rule 5: digits with separators, a sign, a currency mark and one unit from this list
const tableUnits = "%|‰|ms|µs|ns|s|sec|min|h|d|B|KB|MB|GB|TB|KiB|MiB|GiB|TiB|k|K|M|bn|x|×|px|pt|°|°C|°F|W|kW|V|A|Hz|kHz|MHz|GHz";
const tableNumber = new RegExp(`^[+\\-−±]?[$€£¥]?(?:\\d+|\\d{1,3}(?:[,\u202f\u00a0' ]\\d{3})+)(?:[.,]\\d+)?\\s?(?:${tableUnits})?$`);
const tableBlank = /^(?:|[-–—])$/;

export function numericColumn(values) {
  const cells = values.map((value) => String(value).trim());
  return cells.some((value) => tableNumber.test(value)) && cells.every((value) => tableNumber.test(value) || tableBlank.test(value));
}

// item 36e rule 6: copy and expand are small glyph buttons at the well's upper right; the
// copied text and Expand's dialog are as before. Expand shows only while the table is cut off.
function tableButton(document, glyph, label) {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "chat-table-button";
  button.textContent = glyph;
  button.title = label;
  button.setAttribute("aria-label", label);
  return button;
}

function tableControls(document, scroll, table) {
  const root = document.createElement("div");
  root.className = "chat-markdown-table-wrap";
  const toolbar = document.createElement("div");
  toolbar.className = "chat-table-controls";
  const status = document.createElement("span");
  status.className = "chat-table-status";
  status.setAttribute("role", "status");
  const copy = tableButton(document, "\u29c9", "Copy table"), expand = tableButton(document, "\u2922", "Expand table");
  expand.hidden = true;
  // like a code block's copy glyph: the status line is read out, nothing flashes
  const copyRows = target => copyTableText(document, delimitedRows(Array.from(table.rows, row => Array.from(row.cells, cell => cell.textContent)), "\t"), target);
  copy.onclick = () => copyRows(status);
  expand.onclick = () => {
    const view = openArtifactDialog(document, expand, "Table");
    const expanded = scroll.cloneNode(true), copyButton = copy.cloneNode(true), copyStatus = status.cloneNode(false);
    copyButton.onclick = () => copyRows(copyStatus);
    view.actions.append(copyButton, copyStatus);
    view.body.append(expanded);
  };
  toolbar.append(copy, expand, status);
  root.append(scroll, toolbar);
  document.defaultView.requestAnimationFrame(() => {
    if (!scroll.isConnected) return;
    const view = document.defaultView;
    // the row's width comes from the chat column alone, so what is set here cannot loop back
    tableSizeObserver ||= new view.ResizeObserver(entries => {
      for (const { target } of entries) {
        if (!target.isConnected) { tableSizeObserver.unobserve(target); continue; }
        const well = target.querySelector(".chat-markdown-table-scroll"), table = well?.querySelector("table");
        if (!table) continue;
        const columns = table.rows[0].cells.length;
        const room = target.clientWidth - 28;
        table.classList.toggle("stacked", columns * 48 > room);
        target.querySelector(".chat-table-controls button:nth-child(2)").hidden =
          target.clientWidth <= target.parentElement.clientWidth && well.clientHeight <= view.innerHeight * .6 && !table.classList.contains("stacked");
      }
    });
    tableSizeObserver.observe(root);
  });
  return root;
}

function tableCell(document, tagName, text, alignment, context) {
  const cell = document.createElement(tagName);
  if (alignment) cell.style.textAlign = alignment;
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
    const task = /^\[([ xX])\][ \t]+(?=\S)/.exec(match.text);
    if (task) {
      body[0] = match.text.slice(task[0].length);
      const done = task[1] !== " ";
      item.className = "task-item";
      const box = document.createElement("span");
      box.className = done ? "task-box done" : "task-box";
      box.setAttribute("role", "img");
      box.setAttribute("aria-label", done ? "Done" : "Not done");
      item.append(box);
    }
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
  renderCode(document, pre, value, info);
  wrapper.append(button, pre);
  if (info) {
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
      // item 343: an inline [n] opens and focuses its source card below the
      // answer; a link goes only to a source this turn actually read.
      const read = source && source.kind !== "reference" && source.state !== "unavailable";
      let link = null;
      if (source && exact && match[6] && context?.sourceKey) {
        link = document.createElement("a");
        link.className = "chat-citation-marker";
        link.href = `#${sourceCardID(context.sourceKey, match[6])}`;
        link.textContent = value;
        link.onclick = (event) => { if (openSourceCard(document, context.sourceKey, match[6])) event.preventDefault(); };
      } else if (read && exact) {
        link = citationLink(document, source, label, context.sessionID);
      }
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
