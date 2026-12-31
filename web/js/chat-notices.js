// split from chat.js (item 3bh): a pure move
import { api, ignoreStatus, reduce, store } from "./bus.js";
import { operatorLogEntry } from "./operator-log.js";
import { formatDuration, formatEndedRunTime } from "./duration.js";
import { compactionFilesSummary } from "./compaction-row.js";
import { createApprovalCard } from "./approval.js";
import { createCard } from "./card.js";
import { agentAuthor } from "./chat-lifecycle.js";
import { activeRunMS } from "./run-summary.js";
import { setTranscriptCopyRecord } from "./transcript-copy.js";
import { answeredQuestion, compactionAdvice, createWorkDisclosure, formatBytes, modelAdviceCard, noticeDisclosure, observeCompactionAdvice, setAttribute, setProperty, setText, titleWhenCut, updateWorkDisclosure } from "./chat-work.js";
import { entryViews, microsoftServiceNames, pendingApproval, selectedID } from "./chat.js";
import { entryRole, malformedReplyStop, sizeRefusalNotice, viewKeyFor } from "./chat-transcript.js";
import { renderComposer, shellGrantRuleWords } from "./chat-composer.js";
import { emptyReplyStops, runEndClock, stopLine } from "./chat-response.js";
import { chatState } from "./chat-state.js";

export const suppressedAdvice = new Set();

export function renderCompactionAdvice(session) {
    const next = compactionAdvice.get(session?.id)?.node || null;
    if (chatState.shownCompactionAdvice === next) return;
    chatState.shownCompactionAdvice?.remove(); chatState.shownCompactionAdvice=next;
    if (next) pendingApproval.before(next);
}

function contextAdviceCard(data,session) {
    const advice = data.model_advice;
    if (advice?.repeated_reasoning) {
        const elapsed = advice.thinking_ms >= 60000 ? `${Math.round(advice.thinking_ms / 60000)} min` : formatDuration(advice.thinking_ms);
        const say = `Thought for ${elapsed} without answering, repeating itself`;
        if (!advice.presence_penalty) { const note=document.createElement("span");note.textContent=`${say}.`;return note; }
        const mode=advice.thinking ? "thinking" : "nonthinking";
        return modelAdviceCard({ say, rows:[["Repetition penalty", "1.5"]], key:`${session.id}:repetition`,
            primary:{ label:"Set penalty 1.5", run:()=>api("/api/config",{connections:[{id:advice.connection_id,sampling:{[mode]:{presence_penalty:1.5,from:{presence_penalty:"user"}}}}]}) } });
    }
    if (!advice?.suggest_context) return null;
    const { connection_id, set_context, server_context, suggest_context } = advice;
    return modelAdviceCard({ who:"agent_b stopped", say:"The reply was cut off at the server's limit", no:"Leave it", key:`${session.id}:context`,
        rows:[["Set context", set_context.toLocaleString()], ["Server limit", `about ${server_context.toLocaleString()}`]],
        primary:{ label:`Set to ${suggest_context.toLocaleString()}`, run:()=>api("/api/config", { connections:[{id:connection_id,context:{n_ctx:suggest_context}}] }) } });
}

function readyModelAdviceCard(session) {
    if (suppressedAdvice.has(`${session.id}:model`)) return null;
    const models = store.connections?.length ? store.connections : store.config.connections || [];
    const ready = models.filter(model => model.id !== session.connection_id && store.connection_health?.[model.id]?.lamp === "ready");
    if (!ready.length) return null;
    const recent = Object.values(store.sessions).filter(chat => ready.some(model => model.id === chat.connection_id))
        .sort((a,b)=>Date.parse(b.last_activity || b.created_at || 0)-Date.parse(a.last_activity || a.created_at || 0));
    const model = ready.find(model => model.id === recent[0]?.connection_id) || ready[0];
    const name = model.model || model.label || model.id;
    const own = models.find(model => model.id === session.connection_id);
    return modelAdviceCard({ say:"This chat's model isn't answering", rows:[["Not answering", own?.model || own?.label || session.connection_id], ["Ready", name]], no:"Wait", key:`${session.id}:model`, primary:{ label:`Switch to ${name}`, run:async () => {
        const result = await api(`/api/sessions/${encodeURIComponent(session.id)}`, {model:model.id});
        if (result.session) reduce({type:"snapshot",data:{sessions:{...store.sessions,[session.id]:{...session,...result.session}}}});
    } } });
}

export function renderNotice(session, entry) {
  const viewKey = viewKeyFor(entry);
  const fingerprint = JSON.stringify(entry);
  let view = entryViews.get(viewKey);
  if (!view || view.fingerprint !== fingerprint) {
    const row = document.createElement("div");
    row.className = "chat-entry chat-notice-row";
    if (entry.event?.type === "run.stopped") row.classList.add("chat-stop");
	  const content = noticeContent(session, entry, false);
    if (content.classList.contains("alarm")) row.classList.add("alarm");
    const disclosure = noticeDisclosure(content, entry);
    if (disclosure.tagName === "DETAILS" && view?.row.firstElementChild?.open) disclosure.open = true;
    row.append(disclosure);
    view = { row, content, fingerprint };
    if (entry.event?.type === "run.stopped" && entry.event.data?.reason === "model_stream_exhausted") {
      const [say, ...rest] = [...content.children].map(line => line.textContent).filter(Boolean);
      const card = createCard(document, { kind: "stop", who: "agent_b stopped", say: say || content.textContent, box: { note: rest.join(" ") },
        actions: [{ label: "Continue", tone: "go", run: () => api("/api/message", { session_id: session.id, text: "Continue" }) }] });
      row.replaceChildren(card);
      view.continueStream = card.querySelector(".command-actions");
    }
    entryViews.set(viewKey, view);
  }
  chatState.usedEntryViews.add(viewKey);
	setAttribute(view.row, "data-entry-key", entry.key);
	setAttribute(view.row, "aria-label", agentAuthor(session, entryRole(entry)));
  const reason = entry.event?.data?.reason;
  if (!store.replay && ["length","model_unreachable"].includes(reason) && session.run?.status === "idle" && session.run.last_run_id === (entry.event.run_id || entry.run_id) && !view.advice) {
    view.advice = reason === "length" ? contextAdviceCard(entry.event.data || {},session) : readyModelAdviceCard(session);
    if (view.advice) view.row.append(view.advice);
  }
  if (view.advice) view.advice.hidden = session.run?.status !== "idle" || session.run.last_run_id !== (entry.event.run_id || entry.run_id);
  if (view.continueStream) {
    const available = !store.replay && session.runnable && !session.read_only_history &&
      !(session.origin === "phone" && session.owner === "phone") &&
      session.run?.status === "idle" && session.run.last_run_id === entry.event.run_id;
    setProperty(view.continueStream, "hidden", !available);
  }
  setTranscriptCopyRecord(view.row, () => entry.event?.type === "run.stopped"
    ? malformedReplyStop(entry.event.data) || reason === "model_stream_exhausted" || reason === "tasks_stuck" ? view.content.textContent : stopLine(entry.event.data || {})
    : `— harness —\n${view.content.innerText || view.content.textContent || entry.text || ""}`);
  return view.row;
}

export function noticeContent(session, entry, actionable) {
  observeCompactionAdvice(session, entry);
  const event = entry.event;
  const content = document.createElement("div");
  content.className = "chat-content";
  if (!event || typeof event !== "object") {
		if (typeof entry.text !== "string" || !entry.text.length) throw new Error("notice event is missing or is not an object");
		content.textContent = entry.text;
		return content;
	}
  const data = event.data && typeof event.data === "object" ? event.data : {};
  if(data.auto_allowed) {content.classList.add("chat-auto-allowed");content.textContent="⚡ allowed for this chat: "+data.what;return content;}
  if (event.type === "credential.needed") {
    const service = microsoftServiceNames.get(data.origin) || "This service";
    content.append(createCard(document, { kind: "advice", who: "agent_b noticed", say: data.service_sign_in ? `${service} needs its own sign-in` : "A sign-in is needed", box: { note: data.origin || "" },
      actions: [{ label: "Open sign-ins", tone: "go", run: () => { document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "security", credential: { kind: data.kind, origin: data.origin, name: data.name } } })); } }] }));
  } else if (event.type === "run.stopped") {
    if (data.reason === "done") { if(data.detail === "stopped before dispatch") content.textContent = "Not sent."; return content; }
    const line = document.createElement("span"); line.textContent = stopLine(data); content.append(line);
    if (emptyReplyStops.has(data.reason)) { const ended=new Date(event.ts || ""); line.textContent=[line.textContent,data.time && formatEndedRunTime(activeRunMS(data.time)),Number.isFinite(ended.getTime()) && runEndClock(ended)].filter(Boolean).join(" · "); }
    if (data.reason !== "done") {
        const kept = document.createElement("div");
        kept.textContent = Number.isFinite(data.helpers_kept) ? `${data.helpers_kept} helper results kept, ${data.helpers_cancelled || 0} cancelled.` : "Finished work is kept.";
        content.append(kept);
        if (data.detail && !line.textContent.includes(data.detail)) { const detail=document.createElement("div"); const lines=data.detail.split("\n");detail.textContent=data.reason === "model_error" && line.textContent.includes(lines[0]) ? lines.slice(1).join("\n") : data.detail;if(detail.textContent)content.append(detail); }
        if (sizeRefusalNotice(event)) content.classList.add("chat-size-refusal");
        if (!emptyReplyStops.has(data.reason)) content.classList.add("alarm");
    }
  } else if (event.type === "run.queued") content.textContent = data.behind ? `waiting for model · behind ${data.behind}` : `waiting for a slot (position ${data.position})`;
  else if (event.type === "run.aborted") {
    const pathCount = Array.isArray(data.possibly_written_paths) ? data.possibly_written_paths.length : 0;
    content.textContent = `You stopped it at step ${data.turn || 0}${pathCount ? ` · ${pathCount} possibly partial path${pathCount === 1 ? "" : "s"} unverified` : ""}`;
    if (data.stage === "call_model" && Array.isArray(data.partial_output?.tool_calls)) {
      for (const call of data.partial_output.tool_calls) {
        const line = document.createElement("div");
        line.className = "chat-unrun-call";
        line.textContent = `${call.name || "Tool"} call was not run`;
        content.append(line);
      }
    }
    content.classList.add("alarm");
  }
  else if (event.type === "message.queued") content.textContent = `queued (${data.position})`;
  else if (event.type === "model.retry") content.textContent = data.reason === "announced_action" ? "continued once"
    : data.reason === "attachment_as_text" ? data.notice || "this model's server refused the " + (data.kind === "document" ? "document" : "image") + "; sent its text instead"
    : data.reason === "truncated_tool_call" ? `agent_b retried the cut-off ${data.tool || "tool"} call (${data.attempt || 1}/${data.max_attempts || 1})`
      : `agent_b repaired malformed ${data.tool || "tool"} history and retried`;
  else if (event.type === "cycle.detected") content.textContent = data.line || "";
  else if (event.type === "command.checked") content.textContent = data.line || "checked against your request"; // item 34g
  else if (event.type === "compaction") {
    const counts = `${data.before || 0} → ${data.after || 0} tokens`;
    const pruned = data.pruned_results ? ` · ${data.pruned_results} results, ${data.pruned_tokens || 0} tokens removed` : "";
    if (data.kind === "merge") { // item 3c0: the carried summaries merged into one, or kept when the merge failed
      const recalls = `${data.recalls || 0} ${data.recalls === 1 ? "recall" : "recalls"}`;
      content.textContent = data.outcome === "merged"
        ? `${data.merged} summaries merged into one · ${recalls} · ${counts}`
        : `${data.merged} summaries kept · ${{ empty: "empty merge", error: "merge failed" }[data.fallback_reason] || "merge failed"}`;
    }
    else if (data.trigger === "byte_limit_trim") content.textContent = `trimmed ${data.trimmed_results || 0} old result(s) · removed ${formatBytes(data.bytes_removed || 0)} · server size limit`;
    else if (data.kind === "prune") {
      content.textContent = `compacted · ${counts}${pruned}`;
    }
    else if (data.fallback_reason) content.textContent = `fresh context · ${{ refusal: "summary refused", empty: "summary failed · empty", null: "summary failed · null", cut: "summary failed · length limit", tool_call: "summary failed · tool call", headings: "summary failed · incomplete", missing_rules: "rules unchanged · missing RULES", error: "summary failed · request error" }[data.fallback_reason] || "summary unavailable"} · ${counts}${pruned} · earlier turns searchable`;
    else if (["fresh", "prune+fresh"].includes(data.kind)) {
      const trigger = { byte_limit: "server size limit", message_limit: "server message limit", server_window_refusal: "server refused the window", server_refusal: "server refused the request", run_end: "run ended past the run-end line" }[data.trigger] || "window full";
      content.textContent = `fresh context · ${counts}${pruned} · ${trigger} · earlier turns searchable`;
    }
    else content.textContent = `compacted · ${counts} · older tool output and file-write bodies stubbed`;
    if (data.files_restored) {
      const line = document.createElement("div");
      const names = Array.isArray(data.files_restored_named) ? data.files_restored_named : [];
      const more = data.files_restored - names.length;
      line.textContent = `Restored ${data.files_restored} ${data.files_restored === 1 ? "file" : "files"}${names.length ? " · " + names.join(", ") : ""}${more > 0 ? " · and " + more + " more" : ""}`;
      content.append(line);
    }
    const files = compactionFilesSummary(data);
    if (files) {
      const fold = document.createElement("details"), summary = document.createElement("summary");
      summary.textContent = files.label;
      fold.append(summary);
      for (const path of [...files.files, ...(files.more ? [files.more] : [])]) {
        const line = document.createElement("div");
        line.textContent = path;
        fold.append(line);
      }
      content.append(fold);
    }
    if (Array.isArray(data.retained_results)) {
      for (const result of data.retained_results) {
        const line = document.createElement("div");
        line.textContent = result.path ? `${result.reference} · read_file ${result.path}` : `${result.reference} · saved result unavailable`;
        content.append(line);
      }
    }
  }
  else if (event.type === "workspace.conflict") {
    content.textContent = `conflict: ${data.path} written by ${data.other_label} ${data.age_s} s ago`;
    content.classList.add("alarm");
  } else if (event.type === "memory.noted") {
    // the row says WHICH KIND of note and whether it replaced one,
    // because "noted for next session" told the user nothing about what the
    // agent now believes. An untrusted turn is marked, since that is the note
    // worth a second look.
    const scope = data.scope ? ` · ${data.scope}` : "";
    const replaced = data.replaced ? " · replaced one" : "";
    const beside = data.untrusted_in_turn ? " · written beside untrusted content" : "";
    content.textContent = `noted for next session${scope}${replaced}${beside}`;
    if (data.untrusted_in_turn) content.classList.add("alarm");
  }
  else if (event.type === "operator.context") {
    const entry = operatorLogEntry(data);
    content.textContent = entry.text;
    if (entry.alarm) content.classList.add("operator-mode-enabled");
  }
	else if (event.type === "shell.grant") {
		const executable = data.executable ? ` · ${data.executable}` : "";
		content.textContent = `shell grant: ${shellGrantRuleWords(data.rule)} · for this ${data.scope === "session" ? "chat" : "run"}${executable}`;
	}
  else if (event.type === "shell.grant_lapsed") {
    const executable = data.executable ? ` · ${data.executable}` : "";
		content.textContent = `shell grant lapsed: ${shellGrantRuleWords(data.rule)}${executable}`;
	}
	else if (event.type === "file.grant") content.textContent = `file-tool grant: Folder access · for this ${data.scope === "session" ? "chat" : "run"}`;
	else if (event.type === "file.grant_lapsed") content.textContent = `file-tool grant lapsed: ${data.scope === "session" ? "chat ended" : "run ended"}`;
	else if (event.type === "memory.cleared") content.textContent = `Cleared ${data.scope || "chat"} memory`;
	else if (event.type === "project.instructions_loaded") {
		const files = Array.isArray(data.files) ? data.files : [];
		const paths = files.map(file => String(file).split(/[\\/]/));
		const labels = paths.map((parts, index) => {
			const suffix = (path, count) => path.slice(-count).join("/");
			let count = 2;
			while (count < parts.length && paths.some((path, other) => other !== index && suffix(path, count) === suffix(parts, count))) count++;
			return parts.slice(-count).join(String(files[index]).includes("\\") ? "\\" : "/");
		});
		content.textContent = "Read instructions · " + labels.join(", ");
		setAttribute(content, "title", files.join("\n"));
	}
	else if (event.type === "approval.required") {
		if (answeredQuestion(entry)) {
			const row = createWorkDisclosure();
			// item 351: the answer is journaled with the decision and shown after reopen
			const closed = { deny: "You skipped this question", simplify: "You asked for a simpler version" }[entry.decision];
			const asked = closed ? [data.question || "", ...(data.choices || [])].join("\n") : entry.answer ? `${data.question || ""}\n${entry.answer}` : data.question || "";
			updateWorkDisclosure(row, closed || `You answered: ${entry.answer || "answered"}`, "", false, asked);
			row.root.classList.add("chat-answered");
			setText(row.detail, asked);
			return row.root;
		}
		return createApprovalCard(document, entry, {
			replay: store.replay,
			decide: actionable ? (callID, decision, answer) => api("/api/approve", { session_id: session.id, call_id: callID, decision, answer }).catch(ignoreStatus(404)) : null,
		});
  }
  if (entryRole(entry) === "c") {
    const label = document.createElement("span");
    label.className = "chat-notice-author";
    label.textContent = agentAuthor(session, "c");
    content.prepend(label);
  }
  return content;
}
