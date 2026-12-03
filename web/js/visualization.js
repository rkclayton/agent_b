import { externalHTTPLink } from "./external-link.js";

const make = (document, tag, text) => {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  return node;
};
const cellText = (cell) => cell?.text ?? "—";
const timeDisplay = (text) => {
  const date = new Date(text);
  return Number.isFinite(date.getTime()) ? date.toISOString().slice(0,19).replace("T", " ") + " UTC" : text;
};
const display = (cell) => {
  if (cell?.kind === "boolean") return cell.text === "true" ? "Yes" : "No";
  if (cell?.kind === "timestamp") return timeDisplay(cell.text);
  return cellText(cell);
};

function headingName(data) {
  if (data.title) return data.title;
  if (data.view === "line" || data.view === "bar" && data.fields.length === 2)
    return data.fields[1] + (data.unit ? " · " + data.unit : "");
  return "";
}

export function createVisualization(document, data, scroller, onExplore) {
  const root = make(document, "section");
  root.className = "chat-visualization";
  root.setAttribute("aria-label", "Visualization");
  const name = headingName(data);
  const open = make(document, "button", "Explore breakdown");
  open.type = "button";
  const inline = make(document, "div");
  inline.className = "visualization-content";
  if (data.sample) inline.append(make(document, "strong", "Sample data"));
  if (name) inline.append(make(document, "strong", name));
  inline.append(view(document, data, true));
  const source = coverage(document, data, true);
  if (source) inline.append(source);
  inline.append(open);
  root.append(inline);
  open.addEventListener("click", () => {
    onExplore();
    const dialog = make(document, "dialog");
    dialog.className = "chat-visualization-dialog";
    dialog.classList.toggle("visualization-change-dialog", data.view === "before_after");
    dialog.setAttribute("aria-label", "Visualization breakdown");
    const heading = make(document, "header");
    const back = make(document, "button", "Back to chat");
    back.type = "button";
    const exact = breakdownValues(data);
    const exportButton = make(document, "button", "Export CSV");
    exportButton.type = "button";
    exportButton.addEventListener("click", () => exportCSV(document, exact));
    heading.append(back, exportButton);
    if (data.partial || data.observed > data.loaded) {
      const available = make(document, "span", exact.rows.length + " rows available to export");
      available.className = "visualization-coverage";
      heading.append(available);
    }
    if (data.sample) heading.append(make(document, "strong", "Sample data"));
    if (name) heading.append(make(document, "strong", name));
    const body = make(document, "div");
    body.className = "visualization-content";
    const paged = data.view === "before_after" || data.view === "bar" && data.fields.length === 3;
    if (paged) {
      body.append(pagedTable(document, exact, data.view === "before_after" ? changeText : cellText));
    } else {
      body.append(view(document, data, false));
    }
    if (!paged && !["table", "grouped"].includes(data.view)) {
      const details = make(document, "details");
      details.append(make(document, "summary", "Exact values"), table(document, exact.fields, exact.rows));
      body.append(details);
    }
    const source = coverage(document, data);
    if (source) body.append(source);
    dialog.append(heading, body);
    const scroll = scroller.scrollTop;
    // Keep the dialog in the response so removing that chat removes its view.
    root.append(dialog);
    dialog.addEventListener("close", () => {
      dialog.remove();
      if (open.isConnected) {
        scroller.scrollTop = scroll;
        open.focus({ preventScroll: true });
        open.scrollIntoView({ block: "nearest", inline: "nearest" });
      }
    });
    back.addEventListener("click", () => dialog.close());
    dialog.showModal();
    back.focus();
  });
  return root;
}

function breakdownValues(data) {
  if (data.detail_rows?.length) return { fields: data.detail_fields, rows: data.detail_rows };
  if (data.view === "grouped") return { fields: data.fields, rows: [...groupedRows(data.rows).values()].flat() };
  return { fields: data.fields, rows: data.rows };
}

function exportCSV(document, { fields, rows }) {
  const line = (values) => values.map(value => '"' + value.replaceAll('"', '""') + '"').join(",");
  const csv = [line(fields), ...rows.map(row => line(fields.map((_, i) => row[i]?.text ?? "")))].join("\r\n") + "\r\n";
  const url = URL.createObjectURL(new Blob([csv], { type: "text/csv;charset=utf-8" }));
  const link = make(document, "a");
  link.href = url;
  link.download = "breakdown.csv";
  link.click();
  URL.revokeObjectURL(url);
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
  if (data.as_of) facts.push("As of " + data.as_of);
  if (Number.isSafeInteger(data.reported)) facts.push(data.reported + " reported");
  if (Number.isSafeInteger(data.expected)) facts.push(data.expected + " expected");
  const changes = data.view === "before_after";
  const limit = changes ? 3 : data.view === "bar" ? 6 : ["timeline", "table"].includes(data.view) ? 4 : 0;
  const displayed = compact && limit ? Math.min(limit, data.rows.length) : data.rows.length;
  if (displayed < data.rows.length) facts.push(displayed + " shown");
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
  if (data.view === "line") return lineChart(document, data);
  if (data.view === "bar" || data.view === "comparison") return bars(document, data, compact ? 6 : count);
  if (data.view === "grouped") return groups(document, data, compact);
  if (data.view === "timeline") return timeline(document, data.rows.slice(0, count));
  if (data.view === "before_after") return changesPreview(document, data);
  return table(document, compact ? data.fields.slice(0,3) : data.fields, data.rows.slice(0, count), compact ? display : cellText);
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
    }
    line.append(label, tracks, text);
    container.append(line);
  }
  if (data.delta) {
    const sign = data.delta.startsWith("-") || Number(data.delta) === 0 ? "" : "+";
    const delta = make(document, "p", "Change " + sign + data.delta + (data.unit ? " " + data.unit : ""));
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

function timeline(document, rows) {
  const list = make(document, "ol");
  list.className = "visualization-timeline";
  for (const row of rows) {
    const item = make(document, "li");
    const stamp = make(document, "time", timeDisplay(cellText(row[0])));
    stamp.dateTime = cellText(row[0]);
    item.append(stamp, make(document, "span", cellText(row[1])));
    list.append(item);
  }
  return list;
}

function lineChart(document, data) {
  const ns = "http://www.w3.org/2000/svg";
  const chart = document.createElementNS(ns, "svg");
  chart.classList.add("visualization-line");
  chart.setAttribute("viewBox", "0 0 320 104");
  chart.setAttribute("aria-hidden", "true");
  const rows = data.rows.map(row => [Date.parse(row[0]?.text), row[1] ? Number(row[1].text) : null])
    .filter(row => Number.isFinite(row[0])).sort((a, b) => a[0]-b[0]);
  if (!rows.length) return chart;
  const dates = rows.map(row => row[0]);
  const values = rows.map(row => row[1]).filter(Number.isFinite);
  const dx = dates.at(-1) - dates[0] || 1;
  const scale = Math.max(0, ...values.map(Math.abs)) || 1;
  const min = Math.min(...values) / scale;
  const dy = Math.max(...values) / scale - min || 1;
  const path = document.createElementNS(ns, "path");
  let points = "", continueLine = false;
  for (const [date, value] of rows) {
    if (value === null || !Number.isFinite(value)) {
      continueLine = false;
      continue;
    }
    const x = 8 + 304*(date-dates[0])/dx;
    const y = 90 - 78*(value/scale-min)/dy;
    points += (continueLine ? " L" : " M") + x + " " + y;
    const dot = document.createElementNS(ns, "circle");
    dot.setAttribute("cx", x);
    dot.setAttribute("cy", y);
    dot.setAttribute("r", 2.75);
    chart.append(dot);
    continueLine = true;
  }
  path.setAttribute("d", points);
  chart.prepend(path);
  const panel = make(document, "div");
  const axis = make(document, "div");
  axis.className = "visualization-axis";
  const hasTime = data.rows.some(row => row[0]?.kind === "timestamp");
  const format = date => hasTime ? timeDisplay(date) : new Date(date).toISOString().slice(0, 10);
  axis.append(make(document, "span", format(dates[0])), make(document, "span", format(dates.at(-1))));
  panel.append(chart, axis);
  if (values.length) {
    const range = make(document, "div");
    range.className = "visualization-coverage";
    range.textContent = Math.min(...values) + "–" + Math.max(...values) + (data.unit ? " " + data.unit : "");
    panel.append(range);
  }
  return panel;
}
