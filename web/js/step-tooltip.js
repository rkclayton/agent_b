import { commandActivity } from "./chat-response-groups.js";

// Item 363: a closed step's tooltip is the start of what opening it shows, never the row's own
// words. Plain text only (a title attribute interprets nothing), at most six lines and 400
// characters. It is built from what the row already holds; nothing is fetched for it.

export const tooltipLines = 6;
export const tooltipChars = 400;

export function tooltipText(...parts) {
  const text = parts.filter((part) => part !== undefined && part !== null && String(part).trim() !== "").map((part) => String(part)).join("\n")
    .replace(/\r\n?/g, "\n").replace(/\n{2,}/g, "\n").trim();
  if (!text) return "";
  const lines = text.split("\n").map((line) => line.replace(/\s+$/, ""));
  let out = lines.slice(0, tooltipLines).join("\n");
  let cut = lines.length > tooltipLines;
  if (out.length > tooltipChars) { out = out.slice(0, tooltipChars - 1).replace(/\s+$/, ""); cut = true; }
  return cut ? `${out}…` : out;
}

function firstLine(value) {
  return String(value ?? "").replace(/^\s+/, "").split(/\r?\n/, 1)[0];
}

// the reply text, without the [read_file …]/[file sha256…] headers a result begins with
function resultBody(content) {
  return String(content ?? "").replace(/^(\[[^\]\n]*\]\n)+/, "");
}

function serviceReply(entry) {
  const content = String(entry.content ?? "");
  try {
    const parsed = JSON.parse(content);
    const body = parsed?.body;
    if (body === undefined) return firstLine(content);
    return typeof body === "string" ? firstLine(body) : firstLine(JSON.stringify(body));
  } catch {
    return firstLine(content);
  }
}

// toolTooltip: what a tool row's tooltip says, by kind. A failed step leads with its error line.
export function toolTooltip(entry) {
  const args = entry?.args && typeof entry.args === "object" ? entry.args : {};
  const result = entry?.result || {};
  const content = entry?.detail_deferred ? "" : String(entry?.content ?? "");
  const error = result.ok === false ? firstLine(content) || result.error || result.class || "failed" : "";
  const status = result.status !== undefined && result.status !== null ? `HTTP ${result.status}` : result.service_error || "";
  switch (entry?.name) {
    case "shell":
      return tooltipText(error, args.purpose, commandActivity(args));
    case "process":
      if (args.action === "start" && args.executable) {
        return tooltipText(error, args.purpose, commandActivity(args));
      }
      break;
    case "run_script":
      return tooltipText(error, args.purpose, args.source);
    case "call_service": {
      if (args.aggregate?.mode === "inspect" || args.aggregate?.mode === "compute") {
        return tooltipText(error, args.aggregate.result_id, error ? "" : firstLine(resultBody(content)));
      }
      const request = [String(args.method || "GET").toUpperCase(), args.service, args.path].filter(Boolean).join(" ");
      return tooltipText(error, request, error ? "" : status || "", error ? "" : entry?.result ? serviceReply(entry) : "");
    }
    case "read_file": case "write_file": case "edit_file": case "list_dir": case "search":
      return tooltipText(error, args.path || args.pattern || args.query, error ? "" : firstLine(resultBody(content)));
    case "delegate": {
      const state = result.delegate?.outcome || result.delegate?.status || (entry?.result ? (result.ok === false ? "failed" : "done") : "running");
      return tooltipText(error, firstLine(args.task), `state: ${state}`);
    }
  }
  const shown = Object.entries(args).filter(([, value]) => value !== undefined && value !== "").slice(0, 3).map(([key, value]) => `${key}: ${typeof value === "string" ? value : JSON.stringify(value)}`);
  return tooltipText(error, ...shown, error ? "" : firstLine(resultBody(content)));
}

// a thought's tooltip is its first lines
export function thoughtTooltip(entry) {
  return entry?.done ? tooltipText(entry.reasoning) : "";
}

// a tooltip that only repeats what the row shows is no tooltip
export function unlessRepeated(tooltip, visible) {
  const normalize = (value) => String(value ?? "").replace(/\s+/g, " ").trim();
  return normalize(tooltip) === normalize(visible) ? "" : tooltip;
}
