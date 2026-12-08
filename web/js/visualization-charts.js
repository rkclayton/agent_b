const namespace = "http://www.w3.org/2000/svg";
const localStamp = /^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?$/;
const calendar = /^\d{4}-\d{2}-\d{2}$/;

export function displayTimestamp(cell, zone = "", compact = false) {
  const text = cell?.text || "";
  if (calendar.test(text)) return compact ? text.slice(5) : text;
  if (localStamp.test(text)) return compact ? text.slice(5, 16).replace("T", " ") : text.replace("T", " ");
  const date = new Date(text);
  if (!Number.isFinite(date.getTime())) return text;
  const options = { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" };
  if (!compact) Object.assign(options, { year: "numeric", second: "2-digit", timeZoneName: "short" });
  if (zone) options.timeZone = zone;
  return new Intl.DateTimeFormat(undefined, options).format(date);
}

const timePoint = cell => cell?.time ?? Date.parse(
  localStamp.test(cell?.text || "") ? cell.text.replace(" ", "T") + "Z" : cell?.text,
);
const number = cell => cell?.number ? Number(cell.text) : NaN;
const shortened = (text, limit) => {
  const letters = Array.from(text || "");
  return letters.length > limit ? letters.slice(0, limit - 1).join("") + "…" : text;
};
const tickValue = value => new Intl.NumberFormat(undefined, { notation: "compact", maximumSignificantDigits: 4 }).format(value);
const chartViews = new Set(["bar", "line", "timeline", "pie", "comparison"]);
export const isChart = view => chartViews.has(view);

export function visualizationChart(document, data, { portable = false, width = 520, title = "" } = {}) {
  const colours = portable
    ? ["#87dfb7", "#eab37c", "#c1cbd5", "#b695d4", "#de8e87", "#92a5cb", "#b7bd89", "#8ad0d6"]
    : ["var(--signal)", "var(--trace)", "var(--ink)", "var(--mute)", "var(--alarm)", "var(--line)"];
  const ink = portable ? "#edf2f6" : "var(--ink)";
  const muted = portable ? "#bbc5cf" : "var(--mute)";
  const line = portable ? "#59636f" : "var(--line)";
  const root = document.createElementNS(namespace, "svg");
  root.classList.add("visualization-graphic", `visualization-${data.view}-graphic`);
  root.setAttribute("role", "img");
  root.setAttribute("aria-label", title || data.fields.join(", "));
  root.setAttribute("font-family", "system-ui, sans-serif");
  const append = (name, attrs, text) => {
    const node = document.createElementNS(namespace, name);
    for (const [key, value] of Object.entries(attrs)) node.setAttribute(key, value);
    if (text !== undefined) node.textContent = text;
    root.append(node);
    return node;
  };
  const label = (x, y, text, fill = ink, anchor = "start", size = 13) =>
    append("text", { x, y, fill, "text-anchor": anchor, "font-size": size }, text);
  const rule = (x1, y1, x2, y2, stroke = line) => append("line", { x1, y1, x2, y2, stroke });
  const offset = portable && title ? 37 : 0;
  let height;
  const left = width <= 340 ? 43 : 54;
  const right = width - 12;
  const safeRows = data.rows || [];

  if (data.view === "timeline") {
    const rows = safeRows.map(row => ({ row, at: timePoint(row[0]), end: timePoint(row[data.timeline_end]) }))
      .filter(entry => Number.isFinite(entry.at));
    const start = rows[0]?.at || 0;
    const end = Math.max(start, ...rows.map(entry => Number.isFinite(entry.end) ? entry.end : entry.at));
    const spread = end - start || 1;
    const axisX = 28, top = offset + 21, axisHeight = Math.max(144, Math.min(rows.length, 30) * 29);
    const at = value => top + (value - start) / spread * axisHeight;
    rule(axisX, top, axisX, top + axisHeight);
    let nextLabel = top;
    const lanes = [];
    for (const entry of rows) {
      const point = at(entry.at);
      const bottom = Number.isFinite(entry.end) ? at(entry.end) : point;
      let lane = lanes.findIndex(last => last + 5 < point);
      if (lane < 0) lane = lanes.length;
      lane = Math.min(lane, 3);
      lanes[lane] = bottom;
      const markerX = axisX + lane * 7;
      const labelX = axisX + 40;
      const textY = Math.max(point, nextLabel);
      nextLabel = textY + 31;
      if (bottom > point) {
        append("line", { x1: markerX, x2: markerX, y1: point, y2: bottom, stroke: colours[lane % colours.length], "stroke-width": 4, "stroke-linecap": "round" });
      }
      rule(axisX, point, markerX, point, colours[lane % colours.length]);
      rule(markerX, point, labelX - 6, textY, muted);
      append("circle", { cx: markerX, cy: point, r: 3.5, fill: colours[lane % colours.length] });
      label(labelX, textY + 2, shortened(entry.row[1]?.text, Math.floor((width - labelX) / 7.5)));
      label(labelX, textY + 16, displayTimestamp(entry.row[0], data.timezone, true), muted, "start", 11);
    }
    height = Math.max(top + axisHeight + 18, nextLabel);
  } else if (data.view === "pie") {
    const valid = safeRows.filter(row => Number.isFinite(number(row[1])));
    const scale = Math.max(1, ...valid.map(row => number(row[1])));
    const total = valid.reduce((sum, row) => sum + number(row[1]) / scale, 0);
    const radius = width <= 340 ? 52 : 68;
    const tall = valid.length > 4;
    const cx = tall ? width / 2 : radius + 12, cy = radius + offset + 11;
    let angle = -Math.PI / 2;
    valid.forEach((row, index) => {
      const share = total ? (number(row[1]) / scale) / total : 0;
      const next = angle + share * Math.PI * 2;
      const fill = colours[index % colours.length];
      if (share === 1) append("circle", { cx, cy, r: radius, fill });
      else if (share > 0) {
        const at = a => `${cx + Math.cos(a) * radius} ${cy + Math.sin(a) * radius}`;
        append("path", { d: `M ${cx} ${cy} L ${at(angle)} A ${radius} ${radius} 0 ${share > .5 ? 1 : 0} 1 ${at(next)} Z`, fill });
      }
      angle = next;
      const x = tall ? 14 + (index % 2) * (width / 2) : cx + radius + 20;
      const y = tall ? cy + radius + 23 + Math.floor(index / 2) * 35 : offset + 22 + index * 35;
      append("rect", { x, y: y - 10, width: 9, height: 9, fill });
      label(x + 13, y, shortened(row[0]?.text, Math.floor((tall ? width / 2 - 34 : width - x - 15) / 7)));
      const amount = row[1].text + (data.unit ? " " + data.unit : "");
      label(x + 13, y + 15, `${amount} · ${new Intl.NumberFormat(undefined, { style: "percent", maximumFractionDigits: 2 }).format(share)}`, muted, "start", 12);
    });
    height = tall ? cy + radius + Math.ceil(valid.length / 2) * 35 + 13 : Math.max(cy + radius + 11, offset + valid.length * 35 + 8);
  } else {
    const trend = data.view === "line";
    const top = offset + 27, bottom = top + 124, axisWidth = right - left;
    height = bottom + 32;
    const known = safeRows.flatMap(row => row.slice(1).map(number)).filter(Number.isFinite);
    const scale = Math.max(1, ...known.map(Math.abs));
    const low = Math.min(...known, 0) / scale, high = Math.max(...known, 0) / scale;
    const range = high - low || 1;
    const y = value => bottom - (value / scale - low) / range * (bottom - top);
    const tickLabels = new Set();
    for (const value of [low, (low + high) / 2, high]) {
      const position = y(value * scale);
      const text = tickValue(value * scale);
      if (tickLabels.has(text)) continue;
      tickLabels.add(text);
      rule(left, position, right, position);
      label(left - 5, position + 4, text, muted, "end", 11);
    }
    const series = data.fields.slice(1);
    if (trend && series.length > 1 && !data.unit) {
      // a line of more than one measure keys each name in its own colour (item 35d)
      let keyX = left;
      series.forEach((name, index) => {
        label(keyX, offset + 14, name, colours[index % colours.length], "start", 11);
        keyX += Array.from(name).length * 6.5 + 14;
      });
    } else label(left, offset + 14, data.unit || series.join(" · "), muted, "start", 11);
    // labels that are not dates (W1, Q3, a name) are evenly spaced in the rows' order (item 35d)
    const ordered = trend && data.axis_mode === "ordered";
    const timed = trend && !ordered;
    const times = timed ? safeRows.map(row => timePoint(row[0])) : [];
    const start = times.find(Number.isFinite) || 0;
    const duration = ((times.findLast(Number.isFinite) ?? start) - start) || 1;
    const step = axisWidth / (safeRows.length || 1);
    const x = index => timed ? left + 8 + (axisWidth - 16) * (times[index] - start) / duration : left + step * (index + .5);
    // axis labels are placed by their drawn extent, so a start-anchored first label and a
    // centred second never run together on a narrow chart (item 35d)
    let lastRight = -Infinity;
    const axisText = row => shortened(timed ? displayTimestamp(row[0], data.timezone, true) : row[0]?.text, timed ? 19 : ordered ? 12 : 8);
    const extent = (text, point, anchor) => {
      const span = Array.from(text ?? "").length * 6.5;
      const left = anchor === "start" ? point : anchor === "end" ? point - span : point - span / 2;
      return [left, left + span];
    };
    const finalLeft = extent(axisText(safeRows[safeRows.length - 1]), x(safeRows.length - 1), "end")[0];
    const previous = [];
    const peak = trend && safeRows.findIndex(row => number(row[1]) / scale === high);
    safeRows.forEach((row, index) => {
      const point = x(index);
      if (!Number.isFinite(point)) return;
      const values = row.slice(1).map(number);
      if (trend) {
        values.forEach((amount, line) => {
          const colour = colours[line % colours.length];
          if (!Number.isFinite(amount)) {
            previous[line] = null;
            return;
          }
          const centerY = y(amount);
          if (previous[line]) rule(previous[line][0], previous[line][1], point, centerY, colour).setAttribute("stroke-width", "2");
          append("circle", { cx: point, cy: centerY, r: 3.5, fill: colour });
          if (line === 0 && index === peak) {
            const anchor = point > width / 2 ? "end" : "start";
            const dx = anchor === "end" ? -6 : 6;
            label(point + dx, centerY - 4,
              (timed ? displayTimestamp(row[0], data.timezone, true) : row[0]?.text) + " · " + row[1].text, ink, anchor, 11);
          }
          previous[line] = [point, centerY];
        });
      } else {
        const barWidth = step * .72 / values.length;
        values.forEach((amount, series) => {
          if (Number.isFinite(amount)) append("rect", {
            x: point + (series - values.length / 2) * barWidth,
            y: Math.min(y(amount), y(0)), width: Math.max(1, barWidth - 1),
            height: Math.max(1, Math.abs(y(amount) - y(0))), fill: colours[series],
          });
        });
      }
      const text = axisText(row);
      const last = index === safeRows.length - 1;
      const anchor = last ? "end" : index === 0 ? "start" : "middle";
      const [left, right] = extent(text, point, anchor);
      if (index === 0 || last || left >= lastRight + 8 && right <= finalLeft - 8) {
        label(point, bottom + 18, text, muted, anchor, 11);
        lastRight = right;
      }
    });
  }
  root.setAttribute("viewBox", `0 0 ${width} ${height}`);
  if (portable) {
    const background = append("rect", { width, height, fill: "#141b23" });
    root.prepend(background);
    if (title) label(12, 23, shortened(title, Math.floor((width - 24) / 9)), ink, "start", 17);
  }
  return root;
}
