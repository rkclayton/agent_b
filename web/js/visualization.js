import { artifactAction } from "./artifact-action.js";
import { externalHTTPLink } from "./external-link.js";
import { registerMenu } from "./menu-behavior.js";
import { delimitedRows } from "./tabular-values.js";
import { displayTimestamp, isChart, visualizationChart } from "./visualization-charts.js";
import { hasVisualizationComposition, visualizationCompositionContent, visualizationCompositionSources, visualizationCompositionViews } from "./visualization-composition.js";

const make = (document, tag, text) => {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  return node;
};
const cellText = (cell) => cell?.text ?? "—";
const display = (cell, data) => {
  if (cell?.kind === "boolean") return cell.text === "true" ? "Yes" : "No";
  if (cell?.kind === "timestamp") return displayTimestamp(cell, data.timezone);
  return cellText(cell);
};

function headingName(data) {
  if (data.title) return data.title;
  if (["line", "bar", "pie", "comparison"].includes(data.view) && data.fields.length === 2)
    return data.fields[1] + (data.unit ? " · " + data.unit : "");
  return "";
}
export function createVisualization(document, data, scroller, onExplore, source = {}) {
  const root = make(document, "section");
  root.className = "chat-visualization";
  root.setAttribute("aria-label", "Visualization");
  const name = headingName(data);
  const composed = hasVisualizationComposition(data);
  const open = artifactAction(make(document, "button"), "Show all data", "▦");
  open.type = "button";
  const inline = make(document, "div");
  inline.className = "visualization-content";
  if (name) inline.append(make(document, "strong", name));
  const diagram = compact => composed ? visualizationCompositionContent(document, data, component => {
    const section = make(document, "div");
    section.append(view(document, component, compact), coverage(document, component, compact));
    return section;
  }) : view(document, data, compact);
  inline.append(diagram(true));
  appendVisualizationDiagnostics(document, inline, data);
  inline.append(coverage(document, data, true));
  const exact = breakdownValues(data);
  const actions = visualizationActions(document, data, exact, name, source);
  actions.prepend(open);
  inline.append(actions);
  root.append(inline);
  open.addEventListener("click", () => {
    onExplore();
    const dialog = make(document, "dialog");
    dialog.className = "chat-visualization-dialog";
    dialog.classList.toggle("visualization-change-dialog", data.view === "before_after");
    dialog.setAttribute("aria-label", "Visualization breakdown");
    const heading = make(document, "header");
    const back = make(document, "button", "×");
    back.type = "button";
    back.setAttribute("aria-label", "Back to chat");
    back.title = "Back to chat";
    back.className = "visualization-close";
    if (name) heading.append(make(document, "strong", name));
    heading.append(back);
    const body = make(document, "div");
    body.className = "visualization-content";
    body.append(visualizationActions(document, data, exact, name, source));
    if (composed || isChart(data.view) || data.view === "grouped") body.append(diagram(false));
    appendVisualizationDiagnostics(document, body, data);
    if (composed) body.append(visualizationCompositionSources(document, data.composition));
    body.append(pagedTable(document, exact, data.view === "before_after" ? changeText : cell => display(cell, data)));
    if (data.detail_rows?.length) {
      const detail = make(document, "section");
      detail.append(make(document, "strong", "Contributing rows"),
        pagedTable(document, { fields: data.detail_fields, rows: data.detail_rows }, cell => display(cell, data)));
      body.append(detail);
    }
    body.append(coverage(document, data));
    dialog.append(heading, body);
    const scroll = scroller.scrollTop;
    root.append(dialog);
    dialog.addEventListener("close", () => {
      dialog.remove();
      if (open.isConnected) {
        scroller.scrollTop = scroll;
        open.focus({ preventScroll: true });
      }
    });
    back.addEventListener("click", () => dialog.close());
    dialog.showModal();
    back.focus();
  });
  return root;
}

function appendVisualizationDiagnostics(document, box, data) {
  if (!Array.isArray(data.diagnostics) || data.diagnostics.length === 0) return;
  const warnings = make(document, "ul");
  warnings.className = "visualization-composition-warning";
  for (const message of data.diagnostics) warnings.append(make(document, "li", message));
  box.append(warnings);
}

function breakdownValues(data) {
  const rows = data.more_rows?.length ? [...data.rows, ...data.more_rows] : data.rows;
  if (data.view === "grouped") return { fields: data.fields, rows: [...groupedRows(rows).values()].flat() };
  // item 35d: a figure the source gives differently stands beside the agent's
  if (data.source_figures?.length) return {
    fields: [...data.fields, "From source"],
    rows: rows.map((row, index) => [...row, data.source_figures[index] ? { text: data.source_figures[index], number: true } : null]),
  };
  return { fields: data.fields, rows };
}

function delimitedValues({ fields, rows }, delimiter) {
  return delimitedRows([fields, ...rows.map(row => fields.map((_, i) => row[i]?.text ?? ""))], delimiter);
}

function visualizationActions(document, data, exact, title, source) {
  const actions = make(document, "div");
  actions.className = "visualization-actions";
  const wrap = make(document, "span");
  wrap.className = "visualization-download";
  const toggle = artifactAction(make(document, "button"), "Download", "↓");
  toggle.type = "button";
  toggle.setAttribute("aria-expanded", "false");
  const menu = make(document, "div");
  menu.className = "shell-menu visualization-download-menu";
  menu.hidden = true;
  let control;
  toggle.onclick = () => {
    control ||= registerMenu(menu, { anchor: toggle, escapeFocus: () => toggle, onClose: () => toggle.setAttribute("aria-expanded", "false") });
    control.toggle();
    toggle.setAttribute("aria-expanded", String(!menu.hidden));
    if (!menu.hidden) menu.querySelector("a")?.focus();
  };
  const basename = String(title || "breakdown").normalize("NFKD").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 80) || "breakdown";
  const add = (label, extension, target, suffix = "") => {
    const link = make(document, "a", label);
    link.href = typeof target === "string" ? target : "#";
    link.download = basename + suffix + extension;
    link.onclick = () => {
      if (typeof target !== "string") {
        const url = URL.createObjectURL(target());
        link.href = url;
        setTimeout(() => URL.revokeObjectURL(url), 1000);
      }
      toggle.focus({ preventScroll: true });
    };
    menu.append(link);
  };
  if (source.sessionID && source.entryKey) {
    add("Download Excel (.xlsx)", ".xlsx", "/api/visualization-workbook?" +
      new URLSearchParams({ session: source.sessionID, entry_key: source.entryKey }));
  }
  add("Download CSV", ".csv", () =>
    new Blob([delimitedValues(exact, ",")], { type: "text/csv;charset=utf-8" }));
  const addChart = (chartData, rows, title, suffix) => {
    add(suffix ? "Download " + title + " image" : "Download chart image", ".svg", () => {
      const width = Math.min(1800, Math.max(700, chartData.view === "bar" ? rows.length * 58 : 0));
      const chart = visualizationChart(document, { ...chartData, rows }, { portable: true, width, title });
      const xml = new window.XMLSerializer().serializeToString(chart);
      return new Blob([xml], { type: "image/svg+xml;charset=utf-8" });
    }, suffix);
  };
  if (isChart(data.view)) addChart(data, exact.rows, title, "");
  if (hasVisualizationComposition(data)) {
    for (const [id, component] of visualizationCompositionViews(data.composition)) {
      if (isChart(component.view)) addChart(component, breakdownValues(component).rows, component.title || id, "-" + id);
    }
  }
  wrap.append(toggle, menu);
  actions.append(wrap);
  return actions;
}

function pagedTable(document, { fields, rows }, format) {
  const pageSize = 16;
  if (rows.length <= pageSize) return table(document, fields, rows, format);
  const panel = make(document, "div");
  const page = make(document, "div");
  const controls = make(document, "div");
  controls.className = "visualization-page-controls";
  const previous = make(document, "button", "Previous");
  const next = make(document, "button", "Next");
  const range = make(document, "span");
  range.setAttribute("role", "status");
  let start = 0;
  const render = () => {
    const end = Math.min(start + pageSize, rows.length);
    page.replaceChildren(table(document, fields, rows.slice(start, end), format));
    range.textContent = (start + 1) + "–" + end + " of " + rows.length;
    previous.disabled = start === 0;
    next.disabled = end === rows.length;
  };
  previous.type = next.type = "button";
  previous.onclick = () => { start -= pageSize; render(); if (previous.disabled) next.focus(); };
  next.onclick = () => { start += pageSize; render(); if (next.disabled) previous.focus(); };
  controls.append(previous, range, next);
  panel.append(controls, page);
  render();
  return panel;
}

function coverage(document, data, compact = false) {
  const facts = [];
  // item 35d: rows the agent worked out say so, and whether the source reproduced them
  if (data.mark) facts.push(data.mark[0].toUpperCase() + data.mark.slice(1));
  if (data.as_of) facts.push("As of " + displayTimestamp({ text: data.as_of }, data.timezone));
  if (Number.isSafeInteger(data.reported)) facts.push(data.reported + " reported");
  if (Number.isSafeInteger(data.expected)) facts.push(data.expected + " expected");
  const changes = data.view === "before_after";
  const limit = changes ? 3 : data.view === "bar" ? 7 : data.view === "table" ? 4 : 0;
  const displayed = compact && limit ? Math.min(limit, data.rows.length) : data.rows.length;
  if (compact && displayed < data.loaded) facts.push(displayed + " shown");
  facts.push(data.loaded + (changes ? (data.loaded === 1 ? " change loaded" : " changes loaded") :
    (data.loaded === 1 ? " row loaded" : " rows loaded")));
  if (data.observed > data.loaded) facts.push(data.observed + " covered");
  if (data.covered_inputs > 1) facts.push(data.covered_inputs + " inputs");
  if (data.skipped) facts.push(data.skipped + " skipped");
  if (data.missing) facts.push(data.missing + (changes ? " without a key" : " missing"));
  if (data.partial) facts.push("Partial");
  if (data.source_labels?.length === 1 || !compact && data.source_labels?.length) facts.push(...data.source_labels);
  const line = make(document, "p", facts.join(" · "));
  line.className = "visualization-coverage";
  const link = data.source_link && externalHTTPLink(document, data.source_link, "Source");
  if (link) line.append(" · ", link);
  return line;
}

function view(document, data, compact) {
  const count = compact ? 4 : data.rows.length;
  if (["line", "timeline", "pie"].includes(data.view)) {
    return chartView(document, data);
  }
  if (data.view === "bar" || data.view === "comparison") return bars(document, data, 7);
  if (data.view === "grouped") return groups(document, data, compact);
  if (data.view === "before_after") return changesPreview(document, data);
  return table(document, compact ? data.fields.slice(0, 3) : data.fields, data.rows.slice(0, count), cell => display(cell, data));
}

const chartModels = new WeakMap();
let chartObserver;

function chartView(document, data) {
  const host = make(document, "div");
  const title = headingName(data);
  const render = (size) => {
    const width = Math.max(215, Math.min(600, Math.round(size)));
    if (host.dataset.width === String(width)) return;
    host.dataset.width = String(width);
    host.replaceChildren(visualizationChart(document, data, { width, title }));
  };
  chartModels.set(host, render);
  chartObserver ||= new ResizeObserver(entries => {
    for (const entry of entries) {
      if (!entry.target.isConnected) chartObserver.unobserve(entry.target);
      else if (entry.contentRect.width) chartModels.get(entry.target)?.(entry.contentRect.width);
    }
  });
  render(document.defaultView.innerWidth - 46);
  chartObserver.observe(host);
  return host;
}

function changeText(cell) {
  if (!cell) return "Absent";
  return cell.kind === "string" && cell.text === "" ? "Empty text" : cell.text;
}

function changesPreview(document, data) {
  const list = make(document, "ul");
  list.className = "visualization-changes";
  for (const row of data.rows.slice(0, 3)) {
    const item = make(document, "li");
    const label = make(document, "strong", row.slice(0, 3).map(cellText).join(" · "));
    const pair = make(document, "dl");
    for (const i of [3, 4]) {
      const side = make(document, "div");
      side.append(make(document, "dt", data.fields[i]), make(document, "dd", changeText(row[i])));
      pair.append(side);
    }
    item.append(label, pair);
    list.append(item);
  }
  return list;
}

function table(document, fields, rows, format = cellText) {
  const container = make(document, "div");
  container.className = "visualization-table";
  const grid = make(document, "table");
  const head = grid.createTHead().insertRow();
  for (const field of fields) {
    const cell = make(document, "th", field);
    cell.scope = "col";
    head.append(cell);
  }
  const body = grid.createTBody();
  for (const row of rows) {
    const line = body.insertRow();
    for (const [index, field] of fields.entries()) {
      const cell = line.insertCell();
      cell.dataset.label = field;
      cell.textContent = format(row[index]);
      if (row[index]?.kind === "timestamp") cell.title = row[index].text;
    }
  }
  container.append(grid);
  return container;
}

function bars(document, data, limit) {
  const container = make(document, "div");
  container.className = "visualization-bars";
  const paired = data.fields.length === 3;
  if (paired) {
    const legend = make(document, "div");
    legend.className = "visualization-legend";
    for (const [series, name] of data.fields.slice(1).entries()) {
      const key = make(document, "span", name + (data.unit ? " · " + data.unit : ""));
      key.dataset.series = String(series);
      legend.append(key);
    }
    container.append(legend);
  }
  const values = data.rows.map(row => row.slice(1).map(cell => cell ? Number(cell.text) : NaN));
  const known = values.flat().filter(Number.isFinite);
  const scale = Math.max(0, ...known.map(Math.abs)) || 1;
  const high = Math.max(0, ...known) / scale;
  const low = Math.min(0, ...known) / scale;
  const span = high - low || 1;
  const zero = -low / span * 100;
  for (const [index, row] of data.rows.slice(0, limit).entries()) {
    const line = make(document, "div");
    line.className = "visualization-bar-row";
    const label = make(document, "span", cellText(row[0]));
    const tracks = make(document,"span");
    tracks.className = "visualization-tracks";
    const text = make(document,"span");
    text.className = "visualization-bar-values";
    for (const [series, value] of values[index].entries()) {
      const track = make(document, "span");
      track.className = "visualization-track";
      track.setAttribute("aria-hidden", "true");
      const axis = make(document, "i");
      axis.style.left = zero + "%";
      track.append(axis);
      if (Number.isFinite(value)) {
        const point = (value / scale - low) / span * 100;
        const fill = make(document, "i");
        fill.className = "visualization-bar";
        fill.dataset.series = String(series);
        fill.style.left = Math.min(point, zero) + "%";
        fill.style.width = Math.abs(point - zero) + "%";
        track.append(fill);
      }
      tracks.append(track);
      const amount = make(document, "span", cellText(row[1 + series]));
      if (paired) amount.setAttribute("aria-label", data.fields[1 + series] + ": " + amount.textContent);
      text.append(amount);
      const figure = series === 0 && data.source_figures?.[index];
      if (figure) {
        // item 35d: the agent's figure stays; the source's is given beside it
        const source = make(document, "span", "source " + figure);
        source.className = "visualization-source-figure";
        text.append(source);
      }
    }
    line.append(label, tracks, text);
    container.append(line);
  }
  if (data.delta) {
    const sign = data.delta.startsWith("-") || Number(data.delta) === 0 ? "" : "+";
    const delta = make(document, "p", (data.direction ? data.direction + " · " : "") + "Change " + sign + data.delta + (data.unit ? " " + data.unit : ""));
    delta.className = "visualization-delta";
    container.append(delta);
  }
  return container;
}

function groupedRows(rows) {
  const index = new Map();
  for (const row of rows) {
    const label = cellText(row[0]);
    if (!index.has(label)) index.set(label, []);
    index.get(label).push(row);
  }
  return index;
}

function groups(document, data, compact) {
  const panel = make(document, "div");
  panel.className = "visualization-groups";
  const index = groupedRows(data.rows);
  for (const [label, rows] of [...index].slice(0, compact ? 4 : index.size)) {
    const title = label + " · " + (data.group_counts?.[label] ?? rows.length) + (data.item_noun ? " " + data.item_noun : "");
    if (compact) {
      panel.append(make(document, "p", title));
      continue;
    }
    const detail = make(document, "details");
    const list = make(document,"ul");
    for (const row of rows) list.append(make(document,"li",
      row.slice(1).map((cell, index) => data.fields[index+1] + ": " + cellText(cell)).join(" · ")));
    detail.append(make(document, "summary", title), list);
    panel.append(detail);
  }
  return panel;
}
