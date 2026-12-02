const make = (document, tag, text) => {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  return node;
};
const cellText = (cell) => cell?.text ?? "—";

export function createVisualization(document, data, scroller, onExplore) {
  const root = make(document, "section");
  root.className = "chat-visualization";
  root.setAttribute("aria-label", "Visualization");
  const name = data.fields.join(" · ") + (data.unit ? " · " + data.unit : "");
  const title = make(document, "strong", name);
  const open = make(document, "button", "Explore breakdown");
  open.type = "button";
  const inline = make(document, "div");
  inline.className = "visualization-content";
  inline.append(title, view(document, data, true));
  const source = coverage(document, data);
  if (source) inline.append(source);
  inline.append(open);
  root.append(inline);
  open.addEventListener("click", () => {
    onExplore();
    const dialog = make(document, "dialog");
    dialog.className = "chat-visualization-dialog";
    dialog.setAttribute("aria-label", "Visualization breakdown");
    const heading = make(document, "header");
    const back = make(document, "button", "Back to chat");
    back.type = "button";
    heading.append(back, make(document, "strong", name));
    const body = make(document, "div");
    body.className = "visualization-content";
    body.append(view(document, data, false));
    if (data.view !== "table" && data.view !== "grouped") {
      const exact = make(document, "details");
      const detail = data.detail_rows?.length;
      exact.append(make(document, "summary", "Exact values"),
        table(document, detail ? data.detail_fields : data.fields, detail ? data.detail_rows : data.rows));
      body.append(exact);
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

function coverage(document, data) {
  const facts = [];
  if (data.as_of) facts.push("As of " + data.as_of);
  if (Number.isSafeInteger(data.reported)) facts.push(data.reported + " reported");
  if (Number.isSafeInteger(data.expected)) facts.push(data.expected + " expected");
  facts.push(data.loaded + (data.loaded === 1 ? " row loaded" : " rows loaded"));
  if (data.partial) facts.push("Partial");
  const line = make(document, "p", facts.join(" · "));
  line.className = "visualization-coverage";
  if (data.source_link) {
    try {
      const url = new URL(data.source_link);
      if (["http:", "https:"].includes(url.protocol) && !url.username && !url.password) {
        const link = make(document, "a", "Source");
        link.href = url.href;
        link.target = "_blank";
        link.rel = "noopener noreferrer";
        line.append(" · ", link);
      }
    } catch { /* The source may omit a usable link. */ }
  }
  return line;
}

function view(document, data, compact) {
  const count = compact ? 4 : data.rows.length;
  if (data.view === "line") return lineChart(document, data);
  if (data.view === "bar" || data.view === "comparison") return bars(document, data, compact ? 6 : count);
  if (data.view === "grouped") return groups(document, data, compact);
  return table(document, data.fields, data.rows.slice(0, count));
}

function table(document, fields, rows) {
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
    for (const cell of row) line.insertCell().textContent = cellText(cell);
  }
  container.append(grid);
  return container;
}

function bars(document, data, limit) {
  const container = make(document, "div");
  container.className = "visualization-bars";
  const values = data.rows.map(row => row[1] ? Number(row[1].text) : NaN);
  const known = values.filter(Number.isFinite);
  const scale = Math.max(0, ...known.map(Math.abs)) || 1;
  const high = Math.max(0, ...known) / scale;
  const low = Math.min(0, ...known) / scale;
  const span = high - low || 1;
  const zero = -low / span * 100;
  for (const [index, row] of data.rows.slice(0, limit).entries()) {
    const line = make(document, "div");
    const label = make(document, "span", cellText(row[0]));
    const track = make(document, "span");
    track.className = "visualization-track";
    track.setAttribute("aria-hidden", "true");
    const axis = make(document, "i");
    axis.style.left = zero + "%";
    track.append(axis);
    if (Number.isFinite(values[index])) {
      const point = (values[index] / scale - low) / span * 100;
      const fill = make(document, "i");
      fill.className = "visualization-bar";
      fill.style.left = Math.min(point, zero) + "%";
      fill.style.width = Math.abs(point - zero) + "%";
      track.append(fill);
    }
    line.append(label, track, make(document, "span", cellText(row[1])));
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

function groups(document, data, compact) {
  const panel = make(document, "div");
  panel.className = "visualization-groups";
  const index = new Map();
  for (const row of data.rows) {
    const label = cellText(row[0]);
    if (!index.has(label)) index.set(label, []);
    index.get(label).push(row);
  }
  for (const [label, rows] of [...index].slice(0, compact ? 4 : index.size)) {
    const detail = make(document, "details");
    detail.append(make(document, "summary", label + " · " + rows.length), table(document, data.fields, rows));
    panel.append(detail);
  }
  return panel;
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
  const format = date => new Date(date).toISOString().slice(0, 10);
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
