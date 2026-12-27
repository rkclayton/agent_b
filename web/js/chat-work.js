// split from chat.js (item 3bh): a pure move
import { api, store } from "./bus.js";
import { changeDetail } from "./file-changes.js";
import { speech } from "./response-actions.js";
import { formatDuration, formatEndedRunTime } from "./duration.js";
import { createDeliveredFile, createFileChip, deliveredSVGURL, fileURL, probeFile } from "./deliverables.js";
import { callServiceStatus } from "./call-service-display.js";
import { attachmentReadability } from "./attachment-readability.js";
import { activeRunMS } from "./run-summary.js";
import { toolTooltip, tooltipText, unlessRepeated } from "./step-tooltip.js";
import { commandOutcomeLabel, itemFailed } from "./chat-response-groups.js";
import { concreteToolLabel, responseSummary, responseSummarySentence, shortToolTarget } from "./chat-response-groups.js";
import { capResult, delegateDetail, delegateKey, expanded, fileStates, fileViews, grantLabel, input, render, resize, schedule, thinkingRenderer, toolViews } from "./chat.js";
import { renderComposer } from "./chat-composer.js";
import { sizeRefusalNotice } from "./chat-transcript.js";
import { emptyReplyStops } from "./chat-response.js";
import { suppressedAdvice } from "./chat-notices.js";
import { createCard } from "./card.js";
import { chatState } from "./chat-state.js";

export function renderFileChip(session, file, delivered = false) {
  const svg = delivered ? deliveredSVGURL(session.id, file) : "";
  const recordedCall = file.sha256 && file.openScope === "recorded" ? file.callID : "";
  const url = svg || fileURL(session.id, file.path, recordedCall);
  const key = `${session.id}:${file.path.toLowerCase()}:${file.callID}:${delivered}${file.sha256 || (svg ? ":" + session.workspace_dir : "")}`;
  chatState.usedFileViews.add(key);
  let state = fileStates.get(key);
  if (!state) {
    state = { state: "checking", bytes: file.bytes };
    fileStates.set(key, state);
    probeFile(url).then((next) => {
      if (fileStates.get(key) !== state) return;
      fileStates.set(key, next);
      schedule();
    });
  }
  const fingerprint = `${state.state}|${state.bytes}|${file.bytes}|${file.path}|${file.callID}|${file.openPath}|${file.openScope}|${!!file.illustration}|${file.exchangePath || ""}|${file.pngPath || ""}`;
  let view = fileViews.get(key);
  if (view?.fingerprint === fingerprint) return view.node;
  view?.node.disposePreview?.();
  const open = async endpoint => {
    try {
      await api(endpoint, { session_id: session.id, path: file.openPath, scope: file.openScope, ...(file.sha256 ? { call_id: file.callID } : {}) });
    } catch (error) {
      if (delivered && error.status === 404 && file.openScope !== "exchange" && fileViews.has(key)) {
        fileStates.set(key, { state: "missing", bytes: null });
        schedule();
      }
      chatState.localNotice = error.message || String(error);
      chatState.localAlarm = true;
      renderComposer(session);
    }
  };
  const actions = { openFolder: () => open("/api/open-folder"), openFile: () => open("/api/open-file"), repaint: schedule };
  if (file.pngPath) actions.pngURL = fileURL(session.id, file.pngPath, file.callID);
  if (file.illustration && !store.replay && !session.read_only_history) {
    actions.editIllustration = () => {
      const instruction = "Edit the illustration " + JSON.stringify(file.path) + ": ";
      input.value += (input.value ? "\n" : "") + instruction;
      speech.stop();
      resize();
      renderComposer(session);
      input.focus();
      input.setSelectionRange(input.value.length, input.value.length);
    };
  }
  const node = delivered ? createDeliveredFile(document, file, state, actions, url, !!svg)
    : createFileChip(document, file, state, actions, { ...attachmentBubblePresentation(session, file), sessionID: session.id });
  fileViews.set(key, { node, fingerprint });
  return node;
}

export function attachmentBubblePresentation(session, file) {
  const note = file.note || file.outcome || attachmentReadability(session, store.connections, file) || "";
  if (file.sidecar) return { state: "sent as text", title: note };
  if (file.outcome || /cannot read/i.test(note)) return { state: "this model cannot read it", alarm: true, title: note };
  return { state: "", title: note };
}

export function thinking(entry, tokens) {
  return thinkingRenderer.render(entry, tokens);
}

export function runningToolTime(session, entry) {
  const startedAt = session?.activity?.tool_started_at || session?.activity?.state_started_at;
  if (!startedAt || entry.result || store.replay || session.pending_approval ||
      session.run?.status !== "running" || session.run.run_id !== entry.run_id ||
      session.activity.active_tool !== entry.name) return null;
  return Math.max(0, Date.now() - startedAt);
}

export function toolTick(sessionID, entry, thought = null, change = null) {
  if (!entry.args || typeof entry.args !== "object" || Array.isArray(entry.args)) throw new Error("tool arguments are missing or are not an object");
  chatState.usedToolViews.add(entry.key);
  let view = toolViews.get(entry.key);
  if (!view || view.sessionID !== sessionID) {
    view?.abort?.abort();
    const root = document.createElement("div");
    const button = document.createElement("button");
    button.type = "button";
    button.className = "tool-tick chat-work-row";
    button.innerHTML = '<span class="disclosure-caret" aria-hidden="true"></span><span class="chat-work-phrase"></span><span class="chat-work-time tool-ms"></span>';
    const pre = document.createElement("pre");
    pre.className = "tool-detail";
    // holding his place, or giving following back on a fold, is the transcript's click listener's
    // (holdOrResume); holding here again undid the fold's resume (item 38j)
    button.onclick = () => {
      button.getAttribute("aria-expanded") === "true" ? expanded.delete(entry.key) : expanded.add(entry.key);
      render();
    };
    root.append(button);
    view = { root, button, pre, sessionID, args: null, result: null, content: null };
    toolViews.set(entry.key, view);
  }
  // a harness note is a line of its own, never part of the result.
  const note = typeof entry.result?.harness_note === "string" ? entry.result.harness_note : "";
  if (note) {
    if (!view.note) { view.note = createWorkDisclosure(); view.note.root.classList.add("tool-harness-note"); }
    updateWorkDisclosure(view.note, "Harness note", "", false, note);
    setText(view.note.detail, note);
    if (view.root.firstChild !== view.note.root) view.root.prepend(view.note.root);
  } else if (view.note?.root.isConnected) {
    view.note.root.remove();
  }
  const open = expanded.has(entry.key);
  setAttribute(view.button, "aria-expanded", String(open));
  const failed = itemFailed(entry);
  const delegated = entry.name === "delegate" ? entry.result?.delegate : null;
  const shortened = entry.result?.model_shortened ? ` · model kept ${formatBytes(entry.result.model_kept_bytes || 0)}` : "";
  const workspace = store.sessions[sessionID]?.workspace_dir;
  const target = delegated ? delegateKey(entry.args) : entry.name === "ask" && entry.result?.ok ? entry.content || "answered" : shortToolTarget(entry.name, entry.args, workspace);
  const action = entry.result ? responseSummarySentence(responseSummary([entry])) || entry.name : `Running ${entry.name}`;
  // item 347: a helper with a read-only service grant says so, live and reopened
  const granted = entry.name === "delegate" && entry.args?.read_service ? delegated?.grant || grantLabel(entry.args.read_service) : "";
  // item 348: a batch read names its coverage, partial in so many words
  const coverage = entry.name === "call_service" ? entry.result?.coverage : null;
  const covered = coverage ? `Read ${coverage.complete} of ${coverage.expected} · ${entry.result?.service || entry.args?.service || "service"}${coverage.state === "complete" ? "" : " · partial"}` : "";
  const liveCommand = !entry.result && (entry.name === "shell" || entry.name === "run_script" || (entry.name === "process" && entry.args?.action === "start"));
  const label = granted ? `Helper · ${granted} · read-only` : covered || (liveCommand && `Running ${target}`) || (entry.result && concreteToolLabel(entry, workspace)) || (target ? `${action} · ${target}` : action);
  const commandStatus = commandOutcomeLabel(entry.result?.command_outcome);
  const outcome = entry.result?.command_outcome;
  const showCommandStatus = failed || entry.name === "process" || outcome?.verification_status === "skipped" || outcome?.steps?.status === "unknown";
  // item 357: a finished helper's average speed and total tokens, once, on its row
  const helperSpeed = delegated && Number(delegated.rate) > 0 ? ` · ${Number(delegated.rate)} tok/s · ${Number(delegated.tokens || 0).toLocaleString("en-US")} tokens` : "";
  const phrase = `${failed && !outcome?.steps?.first_failed ? "Failed · " : ""}${commandStatus && showCommandStatus ? `${commandStatus} · ` : ""}${label}${helperSpeed}`;
  setText(view.button.children[0], open ? "▾" : "▸");
  setText(view.button.children[1], phrase);
  // item 363: the tooltip is the start of the step's contents, not the row's words
  if (!change || view.tooltipArgs !== entry.args || view.tooltipResult !== entry.result || view.tooltipContent !== entry.content || view.tooltipChange !== change) {
    view.tooltipArgs = entry.args;
    view.tooltipResult = entry.result;
    view.tooltipContent = entry.content;
    view.tooltipChange = change;
    view.tooltip = toolTooltip(change ? { ...entry, ...changeDetail(entry) } : entry);
  }
  setAttribute(view.button, "title", unlessRepeated(view.tooltip, phrase));
  // item 363: a step has a time once it has run; one waiting for approval shows none
  const duration = entry.result ? Number(entry.result.ms || 0) : runningToolTime(store.sessions[sessionID], entry);
  setText(view.button.children[2], duration === null ? "" : formatDuration(duration + Number(entry.argumentMS || 0)));
  // item 36q (a): the thought before this call rides on its row, as a second, muted time
  const thoughtMS = Number(thought?.thinkingMS || 0);
  if (thought && !view.thoughtTime) {
    view.thoughtTime = document.createElement("span");
    view.thoughtTime.className = "chat-work-thought-time";
  }
  if (view.thoughtTime) {
    setText(view.thoughtTime, thought ? `· thought ${thoughtMS ? formatDuration(thoughtMS) : "a moment"}` : "");
    if (thought && view.thoughtTime.parentNode !== view.button) view.button.append(view.thoughtTime);
    else if (!thought && view.thoughtTime.isConnected) view.thoughtTime.remove();
  }
  toggleClass(view.button, "alarm", failed);
  if (open) {
    if (entry.name === "image") {
      const session = store.sessions[sessionID];
      const timing = entry.result?.image_timing || (runningToolTime(session, entry) !== null ? session.activity.tool_last_line : "");
      if (!view.imageTiming) {
        view.imageTiming = document.createElement("div");
        view.imageTiming.className = "tool-detail";
      }
      setText(view.imageTiming, timing || "");
      if (timing && !view.imageTiming.isConnected) view.root.insertBefore(view.imageTiming, view.pre.isConnected ? view.pre : null);
      else if (!timing) view.imageTiming.remove();
    }
    if (entry.detail_deferred && !view.loaded && !view.loading && !view.loadError) {
      view.abort = new AbortController();
      const pending = api(`/api/sessions/${encodeURIComponent(sessionID)}/tool-result?key=${encodeURIComponent(entry.key)}`, undefined, "GET", { signal: view.abort.signal });
      view.loading = pending;
      void pending.then((detail) => {
        if (toolViews.get(entry.key) !== view || view.loading !== pending) return;
        view.loaded = detail;
        view.loading = null;
        render();
      }, (error) => {
        if (toolViews.get(entry.key) !== view || view.loading !== pending) return;
        view.loadError = error.message || "Could not load result";
        view.loading = null;
        render();
      });
    }
    if (!view.pre.textContent || view.args !== entry.args || view.result !== entry.result || view.content !== entry.content || view.displayedResult !== view.loaded || view.displayedError !== view.loadError) {
      const result = callServiceStatus(entry.name, entry.result);
      let content = entry.detail_deferred ? view.loaded?.content ?? view.loadError ?? "Loading result…" : capResult(entry.content);
      const child = view.loaded?.delegate || (!entry.detail_deferred && delegated);
      const partial = entry.name === "web_search" && entry.result?.partial;
      let providers = "";
      if (partial && content.startsWith("[web search providers — ")) {
        const split = content.indexOf("\n");
        const line = split < 0 ? content : content.slice(0, split);
        providers = "\n" + line.slice("[web search providers — ".length, -1);
        content = split < 0 ? "" : content.slice(split + 1);
      }
      const detail = change ? changeDetail(entry, content) : { args: entry.args, content };
      const runtime = entry.result?.execution_identity;
      const executed = entry.result?.executed_command;
      view.pre.textContent = child ? delegateDetail(detail.args, child) : `${entry.name}${runtime ? ` · ${runtime}` : ""}${result ? ` · ${result}` : ""}${commandStatus ? ` · ${commandStatus}` : ""}${partial ? " · partial" : ""}${shortened}${providers}\narguments\n${JSON.stringify(detail.args, null, 2)}${executed ? `\n\nPowerShell as run\n${executed}` : ""}${detail.content ? `\n\nresult\n${detail.content}` : ""}`;
      view.displayedResult = view.loaded;
      view.displayedError = view.loadError;
    }
    // (a) opened, the thought's text is the first thing under the step
    if (thought?.reasoning) {
      if (!view.thought) { view.thought = document.createElement("div"); view.thought.className = "tool-thought"; }
      setText(view.thought, thought.reasoning);
      if (view.thought.nextSibling !== view.pre || !view.thought.isConnected) view.root.insertBefore(view.thought, view.pre.isConnected ? view.pre : null);
    } else view.thought?.remove();
    if (!view.pre.isConnected) view.root.append(view.pre);
  } else if (view.pre.isConnected || view.thought?.isConnected) {
    view.imageTiming?.remove();
    view.thought?.remove();
    view.abort?.abort();
    view.pre.remove();
    view.pre.textContent = "";
    view.loaded = view.loading = view.loadError = view.displayedResult = view.displayedError = null;
  }
  if (view.change && (!open || view.change !== change)) view.change.remove();
  view.change = open ? change : null;
  if (view.change && view.change.parentNode !== view.root) view.root.append(view.change);
  view.args = entry.args;
  view.result = entry.result;
  view.content = entry.content;
  return view.root;
}

export function setText(node, value) {
  if (node.textContent !== value) node.textContent = value;
}

// item 363: a line cut off by its width completes itself on hover; one shown whole has no tooltip
export function titleWhenCut(node) {
  node.addEventListener("pointerenter", () => setAttribute(node, "title", node.scrollWidth > node.clientWidth ? node.textContent : ""));
}

export function setAttribute(node, name, value) {
  if (node.getAttribute(name) !== value) node.setAttribute(name, value);
}

export function toggleClass(node, name, enabled) {
  if (node.classList.contains(name) !== enabled) node.classList.toggle(name, enabled);
}

export function setProperty(node, name, value) {
  if (node[name] !== value) node[name] = value;
}

export function formatBytes(value) {
  const bytes = Math.max(0, Number(value) || 0);
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(bytes < 10 * 1024 * 1024 ? 1 : 0)} MB`;
}

export function createWorkDisclosure() {
  const root = document.createElement("details");
  const summary = document.createElement("summary");
  summary.className = "chat-work-row";
  const phrase = document.createElement("span");
  phrase.className = "chat-work-phrase";
  const time = document.createElement("span");
  time.className = "chat-work-time";
  const detail = document.createElement("div");
  detail.className = "chat-work-detail";
  summary.append(phrase, time);
  root.append(summary, detail);
  return { root, summary, phrase, time, detail };
}

export function updateWorkDisclosure(view, phrase, time, failed, tooltip = "") {
  setText(view.phrase, phrase);
  setAttribute(view.summary, "title", unlessRepeated(tooltipText(tooltip), phrase));
  setText(view.time, time);
  toggleClass(view.summary, "alarm", failed);
}

export function noticeDisclosure(content, entry) {
  const type = entry.event?.type;
  const data = entry.event?.data || {};
  if (data.auto_allowed || content.querySelector(".chat-unrun-call") || type === "run.stopped" || type === "credential.needed" || type === "project.instructions_loaded" || sizeRefusalNotice(entry.event) || (type === "cycle.detected" && data.stage === "steer")) return content;
  if (!type) {
    content.classList.add("chat-plain-notice");
    if (entry.key?.startsWith("task-nudge:")) content.classList.add("chat-task-nudge");
    if (entry.key?.startsWith("agent-deleted:")) content.classList.add("chat-agent-deleted");
    if (entry.key?.startsWith("switched:")) content.classList.add("chat-switched");
    titleWhenCut(content);
    return content;
  }
  if (content.hidden || !content.textContent || type === "approval.required") return content;
  const alarm = content.classList.contains("alarm") || content.classList.contains("operator-mode-enabled");
  const runStopped = type === "run.stopped";
  const failed = alarm && !runStopped && type !== "operator.context" && type !== "memory.noted" && !String(data.reason || "").startsWith("aborted_");
  const short = {
    "compaction": "Compacted context",
    "memory.noted": "Noted for next session",
    "memory.cleared": "Cleared memory",
    "run.aborted": "Run aborted",
    "model.retry": data.reason === "announced_action" ? "Continued once" : "Retried model response",
    "operator.context": "Folder access",
    "shell.grant": "Granted shell access",
    "shell.grant_lapsed": "Shell access ended",
    "file.grant": "Granted file access",
    "file.grant_lapsed": "File access ended",
  }[type];
  const phrase = short || content.firstChild?.textContent?.trim() || content.textContent.trim();
  const view = createWorkDisclosure();
  const duration = type === "compaction" ? [data.duration_ms, data.ms].find(value => Number.isFinite(value) && value > 0) : data.ms || data.duration_ms || activeRunMS(data.time);
  const time = runStopped ? (data.time && !emptyReplyStops.has(data.reason) ? formatEndedRunTime(duration) : "") :
    (duration || type !== "compaction" ? formatDuration(duration) : "");
  updateWorkDisclosure(view, `${phrase}${failed && !/\bfailed\b/i.test(phrase) ? " · failed" : ""}`, time, alarm, content.textContent);
  view.detail.append(content);
  return view.root;
}

// items 3c8, 3cb: a question closed with the x ("deny") or Simplify folds up like an answered one
export function answeredQuestion(entry) {
  return ["answered", "deny", "simplify"].includes(entry?.decision) && entry.event?.type === "approval.required" && entry.event.data?.kind === "question";
}
// The one advice card. primary is { label, run } or null; no is the word that leaves it be.
export function modelAdviceCard({ who = "agent_b noticed", say, rows = [], note = "", primary = null, no = "Not now", key = "", resolved = () => {} }) {
    if (key && suppressedAdvice.has(key)) return null;
    const leave = () => { resolved(); card.remove(); };
    const never = () => {
        if (suppressedAdvice.size >= 256) suppressedAdvice.delete(suppressedAdvice.values().next().value);
        suppressedAdvice.add(key);
        try { localStorage.setItem("agentb.suppressedAdvice", JSON.stringify([...suppressedAdvice])); } catch {}
        leave();
    };
    const card = createCard(document, { kind: "advice", who, say, box: { rows, note }, actions: [
        ...(primary ? [{ label: primary.label, tone: "go", run: async () => { await primary.run(); leave(); } }] : []),
        { label: "Don't show again", run: never }, { label: no, tone: "no", run: leave },
    ] });
    return card;
}

// item 3de: how much room there is, and the one step that makes more. Nothing here changes a
// size or restarts a model by itself.
export function compactionCard({ times, minutes, model, health = {}, managed = false, key, resolved }) {
    const id = model?.id;
    const size = value => Number(value).toLocaleString();
    const set = Number(model?.context?.n_ctx || 0), most = Number(health.model_max || 0), larger = Number(health.larger_window || 0);
    const allows = Number((health.window_current ? health.window : model?.capabilities?.n_ctx) || 0);
    const save = window => api("/api/config", { connections: [{ id, context: { n_ctx: window } }] });
    const rows = [["This model is set to", set], ["Its server allows", allows], ["The model supports", most]].map(([name, value]) => [name, value > 0 ? size(value) : "not reported"]);
    let note = "", primary = null;
    if (set && allows > set) primary = { label: `Set to ${size(allows)}`, run: () => save(allows) };
    else if (managed && larger > set) primary = { label: `Restart at ${size(larger)}`, run: async () => save((await api("/api/model/larger", { connection_id: id })).n_ctx) };
    else if (managed && most > set) note = "This computer's memory has no room for more.";
    else if (most > set) note = model?.start_command_set ? "The model supports more. Change it in this model's start command." : "The model supports more. Change it where its server is started.";
    else if (!allows && !most) note = "Its server does not say how much it allows. Try a smaller task or a model with more context.";
    else note = "No more room. Try a smaller task or a model with more context.";
    return modelAdviceCard({ say: `Compacted ${times} times in ${minutes} minute${minutes === 1 ? "" : "s"}`, rows, note, primary, key, resolved });
}

export const compactionAdvice = new Map();
export function observeCompactionAdvice(session, entry) {
    if (store.replay || !session?.id || entry.event?.type !== "compaction") return;
    const time = Date.parse(entry.event.ts || "");
    if (!Number.isFinite(time) || Date.now()-time > 600000) return;
    let state = compactionAdvice.get(session.id);
    if (!state) {
        if (compactionAdvice.size >= 256) compactionAdvice.delete(compactionAdvice.keys().next().value);
        state = {last:0,seq:0,times:[],node:null,connectionID:session.connection_id}; compactionAdvice.set(session.id,state);
    }
    if (state.connectionID !== session.connection_id) { state.node?.remove(); state.node=null; state.times=[]; state.connectionID=session.connection_id; }
    if (time < state.last || time === state.last && (entry.event.seq || 0) <= state.seq) return;
    state.last = time; state.seq=entry.event.seq || 0;
    state.times = state.times.filter(previous=>time-previous<=600000).slice(-63); state.times.push(time);
    if (state.times.length<3 && !state.node) return;
    const id = session.connection_id;
    const previous = state.node;
    state.node = compactionCard({
        times: state.times.length, minutes: Math.max(1, Math.round((time - state.times[0]) / 60000)),
        model: (store.connections?.length ? store.connections : store.config.connections || []).find(model => model.id === id),
        health: store.connection_health?.[id], managed: id === "installed-local" && Boolean(store.model_states?.[id]),
        key: `${session.id}:compaction`, resolved: () => { state.node = null; state.times = []; },
    });
    previous?.replaceWith(...(state.node ? [state.node] : []));
}
