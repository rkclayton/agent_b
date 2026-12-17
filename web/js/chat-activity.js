import { formatRunTime } from "./duration.js";
// run.paused_for's fixed words (docs/app-message-v1.md); "approval" keeps the plain wording.
const pausedWords = { credential: "credential needed", answer: "waiting for your answer" };

// what a pending card is, in plain words, for the turn's working line (item
// 34m): never a raw tool or event name. A tool whose wording is not obvious
// says "approval".
const toolWords = {
  shell: "command", run_script: "script", write_file: "file change", edit_file: "file change",
  read_file: "file access", list_dir: "folder access", fetch_url: "web page", call_service: "service call",
  web_search: "web search", delegate: "helper",
  cronjob: "scheduled job", code: "code navigation", image: "image", todo: "task list", process: "process", remember: "saving a memory",
  search: "search", recall: "recall", ask: "question", visualization: "chart", ask_photo: "photo request",
  agent_skill: "instruction change",
};

export function pendingWords(data = {}) {
  const name = String(data.name || "");
  if (data.args?.untrusted_operator_confirmation) return "command confirmation";
  if (data.kind === "question" || name === "ask") return "question";
  if (data.kind === "credential" || name === "credential") return "credential";
  if (data.kind === "cycle" || name === "run.cycle") return "loop check";
  if (data.args?.outside_folder_card) return "folder access";
  if (name === "delegate connection") return "helper connection";
  if (/\.operator_(override|command)$/.test(name)) return "run as you";
  return toolWords[name] || "approval";
}

export function liveActivityText(session, now = Date.now(), waitingFor = "", showStageTime = true) {
  const status = parentActivityText(session, now, waitingFor, showStageTime);
  return status ? [status, helperLines(session?.activity, now)].filter(Boolean).join("\n") : "";
}

function parentActivityText(session, now, waitingFor, showStageTime) {
  const status = session?.run?.status;
  const activity = session?.activity || {};
  const elapsed = status === "paused"
    ? formatClock(activity.worked_ms)
    : formatElapsed(activity.state_started_at || activity.tool_started_at || activity.started_at, now);
  const withElapsed = (text) => showStageTime ? `${text} · ${elapsed}` : text;
  const why = pausedWords[session?.run?.paused_for] || "waiting for you";
  if (session?.pending_approval) {
    const pending = session.pending_approval.event;
    const event = pending?.event || pending || {};
    if (event.data?.kind === "photo") return withElapsed("waiting for phone");
    return withElapsed(`${why} — ${pendingWords(event.data || {})}`);
  }
  if (!new Set(["running", "queued", "paused", "stopping"]).has(status)) return "";
  if (status === "queued" && waitingFor) return withElapsed(`waiting for chat: "${waitingFor}"`);
  if (status === "queued") return withElapsed(session.run.waiting_behind ? `queued — behind ${session.run.waiting_behind}` : "queued — waiting for a model slot");
  if (status === "stopping") return withElapsed("stopping the run");
  if (status === "paused") return withElapsed(why);
  if (activity.active_tool === "delegate" && activity.delegate?.status === "running" && !activity.helpers?.length) {
    const child = activity.delegate;
    const step = child.tool ? `running ${child.tool}${child.target ? ` ${child.target}` : ""}` : child.stage === "call_model" ? "thinking" : child.stage || "starting";
    const own = (activity.helpers || []).find((helper) => helper.id === child.id);
    const rate = own?.rate > 0 ? ` · ${own.rate} tok/s` : "";
    return withElapsed(`delegate — ${step}${rate}${child.turn ? ` · turn ${child.turn}` : ""}`);
  }
  if (activity.active_tool) {
    if (activity.active_tool === "ask_photo") return withElapsed("requesting a photo");
    const target = activity.tool_target ? ` ${activity.tool_target}` : "";
    const line = activity.tool_last_line ? ` · ${activity.tool_last_line}` : "";
    return withElapsed(`running ${activity.active_tool}${target}${line}`);
  }
  if (activity.stage_state === "exit") {
    switch (activity.stage) {
      case "assemble": return withElapsed("waiting for model");
      case "call_model": return withElapsed("waiting for response parsing");
      case "parse": return withElapsed("waiting for next action");
      case "dispatch": return withElapsed("waiting for tool execution");
      case "execute": return withElapsed("waiting for result recording");
      case "append": return withElapsed("recording result");
      case "compact": return withElapsed("waiting for next turn");
      case "wait_user": return withElapsed("waiting to resume");
      default: return withElapsed("waiting — state unknown");
    }
  }
  if (activity.stage_state !== "enter") return withElapsed("waiting — state unknown");
  switch (activity.stage) {
    case "assemble": return withElapsed("assembling turn");
    case "call_model": return withElapsed(modelRequestText(activity, session?.model_busy));
    case "parse": return withElapsed("parsing model response");
    case "dispatch": return withElapsed("dispatching tool call");
    case "execute": return withElapsed("running tool — target unknown");
    case "append": return withElapsed("recording tool result");
    case "compact": return withElapsed(activity.compaction_reason === "server_size_limit" ? "trimming for server size limit" : "compacting — fitting context to the model window");
    case "wait_user": return withElapsed("waiting for you");
    default: return withElapsed("waiting — state unknown");
  }
}

// Each helper keeps its own line and elapsed time below the parent's status.
export function helperLines(activity = {}, now = Date.now()) {
  const helpers = (activity.helpers || []).filter((helper) => helper.status === "running");
  return helpers.map((helper, index) => {
    const step = helper.tool ? `running ${helper.tool}` : helper.stage === "call_model" ? "thinking" : helper.stage || "starting";
    const rate = helper.rate > 0 ? ` · ${helper.rate} tok/s` : "";
    const name = [helper.ref || `helper ${index + 1}`, helper.task].filter(Boolean).join(" · ");
    return `${name} — ${step}${rate} · ${formatElapsed(helper.started_at, now)}`;
  }).join("\n");
}

export function liveActivityLook(session) {
  if (session?.run?.status !== "running") return "";
  const activity = session.activity || {};
  if (activity.active_tool) return "tool";
  if (activity.stage === "compact" && activity.stage_state === "enter") return "compacting";
  if (activity.stage !== "call_model" || activity.stage_state !== "enter") return "";
  const stream = activity.stream || {};
  if (Array.isArray(stream.tool_calls) && stream.tool_calls.length) return "writing";
  const reasoning = Number(stream.reasoning_chars || 0);
  if (Math.max(0, Number(stream.total_chars || 0) - reasoning) > 0) return "writing";
  if (reasoning > 0) return "thinking";
  return "reading";
}

export function modelRequestText(activity = {}, busy = null) {
  const stream = activity.stream || {};
  const calls = Array.isArray(stream.tool_calls) ? stream.tool_calls : [];
  const call = calls.at(-1);
  if (call) return `calling ${call.name || "tool"} · ${formatBytes(call.argument_bytes)} · ${formatElapsed(call.started_at, call.last_chunk_at)}`;
  const reasoning = Number(stream.reasoning_chars || 0);
  const written = Math.max(0, Number(stream.total_chars || 0) - reasoning);
  // item 34x: the response's average tokens per second (item 34p's figure,
  // an estimate from the streamed text) where a growing count showed.
  const rate = Number(stream.rate_started_at) > 0 && Number(stream.rate) > 0 ? ` · ~${Number(stream.rate)} tok/s` : "";
  if (written > 0) return `writing${rate}`;
  if (reasoning > 0) return `thinking${rate}`;
  const processed = Number(activity.progress?.processed || 0);
  const total = Number(activity.progress?.total || 0);
  const cached = Number(activity.progress?.cache || 0);
  if (processed > 0) return `reading ${formatK(processed)}${total > 0 ? ` of ${formatK(total)}` : ""}${cached > 0 ? `, ${formatK(cached)} cached` : ""}`;
	if (busy?.detail === "loading model") return "loading model";
	if (busy?.detail?.startsWith("model unreachable · trying again")) return busy.detail;
	if (busy?.detail?.startsWith("empty stream · retrying") || busy?.detail?.startsWith("stream interrupted · retrying")) return busy.detail;
	if (busy?.detail === "connected; waiting for model response") return "waiting for model response";
	return busy ? "waiting for model" : "connecting";
}

// item 34x: once a run settles, its head shows the tokens the model wrote beside
// the time it took ("Worked …"); sent and cached stay in the hover. The count is
// the server's, so it carries no "~".
export function settledTokens(usage) {
  return usage?.written ? ` · ${Number(usage.written).toLocaleString("en-US")} tokens` : "";
}

export function firstResponseElapsed(activity, now) {
  const stream = activity.stream || {};
  if (activity.active_tool || activity.stage !== "call_model" || activity.stage_state !== "enter" ||
      stream.total_chars || stream.reasoning_chars || stream.tool_calls?.length) return null;
  const started = stream.started_at || activity.state_started_at || activity.started_at;
  return started ? now - started : null;
}

function formatK(value) { return `${Math.max(0.1, Number(value) / 1000).toFixed(1).replace(/\.0$/, "")}k`; }

function formatBytes(value) {
  const bytes = Math.max(0, Number(value || 0));
  return bytes < 1000 ? `${bytes} B` : `${(bytes / 1000).toFixed(bytes < 10000 ? 1 : 0)} kB`;
}
function formatElapsed(start, end) {
  return formatClock(Number(end || start || 0) - Number(start || end || 0));
}

export function formatClock(milliseconds) {
  return formatRunTime(milliseconds);
}

export function showsStreamCaret(entry) {
  return entry?.type === "agent" && !entry.done && !!entry.text;
}

// item 351: the run's recovery record is stripped from a finished reply by the harness
// (events.StripRecoveryEcho); while a reply streams it is not finished, so the shown text
// stops where an echo of that record begins, or where its first words may be arriving.
// The header is events.RecoveryNoteHeader, word for word (held equal by a test).
export const RECOVERY_NOTE_HEADER = "Recorded run recovery. Evidence IDs are chat message IDs for recall. Open retained results with read_file at path. A receipt records delivery only.";
const heldPrefix = "Recorded run".length;

export function streamingAnswerText(entry) {
  const text = String(entry?.text || "");
  if (entry?.done) return text;
  const at = text.indexOf(RECOVERY_NOTE_HEADER);
  if (at >= 0) return text.slice(0, at).trimEnd();
  for (let length = Math.min(text.length, RECOVERY_NOTE_HEADER.length - 1); length >= heldPrefix; length--) {
    if (text.endsWith(RECOVERY_NOTE_HEADER.slice(0, length))) return text.slice(0, text.length - length).trimEnd();
  }
  return text;
}
