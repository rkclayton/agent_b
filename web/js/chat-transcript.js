import { mailHeader } from "./job-mail.js";
import { windowKey } from "./desktop-window.js";
// split from chat.js (item 3bh): a pure move
import { api, reduce, setSelection, store } from "./bus.js";
import { createCard } from "./card.js";
import { renderMarkdown } from "./markdown.js";
import { createTimerIcon } from "./chat-schedules.js";
import { recordCitationSource } from "./chat-citations.js";
import { attachmentChipFile } from "./attachment-upload.js";
import { agentAuthor, isRunning, isUnstartedChat } from "./chat-lifecycle.js";
import { hasVisibleChatContent } from "./chat-response-groups.js";
import { createAgentRobot } from "./agent-robot.js";
import { welcomeFor } from "./welcome-lines.js";
import { setTranscriptCopyRecord } from "./transcript-copy.js";
import { attachmentQueues, entryViews, fileStates, fileViews, input, jumpButton, log, selectedID, showsLatest, statusLine, thinkingRenderer, toolViews, withdrawing } from "./chat.js";
import { renderFailure, renderHistoryFailure, renderResponse } from "./chat-response.js";
import { renderComposer, withdrawQueued } from "./chat-composer.js";
import { answeredQuestion, renderFileChip, setAttribute, setProperty } from "./chat-work.js";
import { renderNotice } from "./chat-notices.js";
import { chatState } from "./chat-state.js";

export function renderLog(session) {
  chatState.activeWorkRendered = false;
  thinkingRenderer.begin();
  chatState.usedEntryViews = new Set();
  chatState.usedFileViews = new Set();
  chatState.usedToolViews = new Set();
  // before the first snapshot nothing is known, so nothing is claimed.
  if (!store.loaded) {
    finishLogRender([]);
    return;
  }
  const hasModel = store.config.connections?.some(connection => connection.model) || store.connections?.some(connection => connection.model) || session?.runnable;
  if (!store.replay && !hasModel) {
    const empty = document.createElement("div");
    empty.className = "chat-empty first-run-well";
    const face = createAgentRobot(document, { place: "well" });
    const question = document.createElement("span");
    question.className = "first-run-question";
    question.textContent = "Which model should I think with?";
    const start = document.createElement("a");
    start.href = "/setup"; start.textContent = "Help me start";
    const manual = document.createElement("span");
    manual.append("or configure one yourself in ");
    const settings = document.createElement("a");
    settings.href = "/chat?setup=skip#settings/models"; settings.textContent = "Settings";
    manual.append(settings);
    empty.append(face, question, start, manual);
    finishLogRender([empty]);
    return;
  }
  if (session?.runnable && !store.replay && showsChatWelcome(session)) {
    lastWelcomeSession = session.id;
    welcomeNode = welcomeFor(document, session.id);
    finishLogRender([]);
    return;
  }
  lastWelcomeSession = "";
  // The opening event-stream snapshot carries metadata for every retained
  // chat but no transcript rows. A deep link starts the bounded history fetch
  // as soon as that metadata arrives; until it finishes, an empty chat would
  // be a false claim and can flash during reloads or on a slow connection.
  if (session && Number(session.history_total || 0) > 0 && !(session.chat || []).length) {
    finishLogRender([]);
    return;
  }
  if (!session) {
    const empty = document.createElement("div");
    empty.className = "chat-empty";
    const noAgent = !(store.config.agents || []).length;
    if (!noAgent && !store.replay) {
      welcomeNode = welcomeFor(document, "new-chat");
      finishLogRender([]);
      return;
    }
    const face = createAgentRobot(document, { place: "well" });
    const line = document.createElement("span");
    if (noAgent) {
      line.append("No agent connected — add one in ");
      const settings = document.createElement("a"); settings.textContent = "Settings"; settings.href = "/chat?setup=skip&from=setup#settings/models";
      line.append(settings);
    }
    empty.append(face, line);
    finishLogRender([empty]);
    return;
  }
  let entries;
  try {
    entries = buildEntries(session);
  } catch (error) {
    finishLogRender([renderHistoryFailure(error)]);
    return;
  }
  if (!entries.length) {
    if (session.runnable) {
      // item 36g (34b check 3): an empty chat shows the mark and its saying above the composer
      welcomeNode = welcomeFor(document, session.id);
      finishLogRender([]);
      return;
    }
    const empty = document.createElement("div");
    empty.className = "chat-empty";
    empty.append(session.runnable ? "Send a task to start the loop." : session.not_runnable_reason);
    const replacement = !session.runnable && session.not_runnable_reason === "connection not found"
      ? store.connections.find((connection) => connection.label === session.b_connection)
      : null;
    if (replacement) {
      empty.replaceChildren(createCard(document, { kind: "advice", who: "agent_b noticed", say: "This chat's model is gone", box: { rows: [["Ready", replacement.label]] },
        actions: [{ label: `Use ${replacement.label}`, tone: "go", run: async () => {
          const result = await api(`/api/sessions/${encodeURIComponent(session.id)}/rebind`, {});
          reduce({ type: "session.updated", data: result.session });
        } }] }));
    }
    finishLogRender([empty]);
    return;
  }
  const nodes = [];
	const start = 0, end = entries.length;
  for (const [index, entry] of entries.slice(start, end).entries()) nodes.push(renderEntrySafely(session, entry, start + index));
  finishLogRender(nodes, true);
}

// the empty chat's welcome sits in the composer's column, first in it; any other render takes it away
let welcomeNode = null, lastWelcomeSession = "";

export function showsChatWelcome(session) {
  return isUnstartedChat(session) || !!session && session.id === lastWelcomeSession &&
    !session.closed && !session.read_only_history && !session.pending_approval && !session.run?.last_run_id &&
    !session.queued_messages && !isRunning(session) && !(session.chat || []).length;
}
function placeWelcome() {
  const welcome = welcomeNode, composer = document.getElementById("chat-composer");
  welcomeNode = null;
  for (const old of composer?.querySelectorAll(":scope > .chat-welcome") || []) if (old !== welcome) old.remove();
  if (welcome && composer && welcome.parentElement !== composer) composer.prepend(welcome);
}
function finishLogRender(nodes, hasHistory = false) {
  placeWelcome();
  jumpButton.toggleAttribute("data-no-history", !hasHistory);
  const session = store.sessions[selectedID()];
  if (statusLine && (!statusLine.hidden || isRunning(session) && !chatState.activeWorkRendered)) {
    const firstQueued = nodes.findIndex(node => node.classList.contains("chat-user-queued"));
    nodes.splice(firstQueued < 0 ? nodes.length : firstQueued, 0, statusLine);
  }
  reconcileChildren(log, nodes);
  thinkingRenderer.end();
  for (const [key, view] of entryViews) if (!chatState.usedEntryViews.has(key)) {
    view.actions?.node.dispose();
    entryViews.delete(key);
  }
  for (const [key, view] of fileViews) if (!chatState.usedFileViews.has(key)) {
    view.node.disposePreview?.();
    fileViews.delete(key);
    fileStates.delete(key);
  }
  for (const [key, view] of toolViews) {
    if (!chatState.usedToolViews.has(key)) {
      view.abort?.abort();
      toolViews.delete(key);
    }
  }
}

export function reconcileChildren(parent, nodes) {
  const wanted = new Set(nodes);
  for (const child of [...parent.children]) if (!wanted.has(child)) child.remove();
  let cursor = parent.firstElementChild;
  for (const node of nodes) {
    if (node === cursor) cursor = cursor.nextElementSibling;
    else parent.insertBefore(node, cursor);
  }
}

function buildEntries(session) {
  const chat = Array.isArray(session?.chat) ? session.chat : [];
  const activeID = isRunning(session) && showsLatest(session) ? session.run.run_id : "";
  const pending = session?.pending_approval?.key;
  const queue = showsLatest(session) ? session.queued_message_ids || [] : [];
  const queued = new Map(queue.map(id => [`message:${id}`, null]));
  const seenUsers = new Set();
  const entries = groupResponses(chat.filter((entry) =>
    (!pending || entry?.key !== pending) &&
    !entry?.result?.task_list_replaced &&
    !["operator.context", "message.queued", "run.queued"].includes(entry?.event?.type) &&
    hasVisibleChatContent(entry)).filter(entry => {
      if (entry.type !== "user") return true;
      if (entry.key && seenUsers.has(entry.key)) return false;
      if (entry.key) seenUsers.add(entry.key);
      if (!queued.has(entry.key)) return true;
      queued.set(entry.key, entry);
      return false;
    }), activeID);
  for (const entry of queued.values()) if (entry) entries.push(entry);
  return entries;
}

export function changeBound(value) {
  setSelection("agent_b", value);
}

let composerChat = "";
// On quota or storage failure, retain the text for the live session without
// keeping removed chats alive.
const unsavedText = new WeakMap();
let saveTimer;
export function scheduleDraftSave() {
  if (!saveTimer) saveTimer = setTimeout(saveComposerDraft, 100);
}

export function saveComposerDraft() {
  clearTimeout(saveTimer);
  saveTimer = 0;
  const source = store.sessions[composerChat];
  if (!source || !input) return;
  const key = windowKey(`agentb.draft.${composerChat}`);
  try {
    if (input.value) sessionStorage.setItem(key, input.value);
    else sessionStorage.removeItem(key);
    unsavedText.delete(source);
  } catch (error) {
    unsavedText.set(source, input.value);
    chatState.localAlarm = true;
    chatState.localNotice = "Draft kept in memory only: " + error.message;
  }
}

export function bindComposerDraft(value) {
  if (composerChat === value || !input) return;
  saveComposerDraft();
  const previous = composerChat;
  composerChat = value;
  if (previous && chatState.queuedAttachments.length) attachmentQueues.set(previous, chatState.queuedAttachments);
  chatState.queuedAttachments = attachmentQueues.get(value) || [];
  const target = store.sessions[value];
  if (previous) input.value = "";
  if (!target || input.value) return;
  if (unsavedText.has(target)) {
    input.value = unsavedText.get(target);
    unsavedText.delete(target);
    return;
  }
  try {
    const key = windowKey(`agentb.draft.${value}`);
    const draft = sessionStorage.getItem(key);
    if (draft !== null) {
      input.value = draft;
    }
  } catch (error) {
    chatState.localAlarm = true;
    chatState.localNotice = "Could not restore draft: " + error.message;
  }
}

// The projection names this field agent_role; read it in one place so the
// author of a c-role notice cannot go missing the way it did.
export function entryRole(entry) { return entry?.agent_role || entry?.agentRole || "b"; }

export function sizeRefusalNotice(event) {
  return event?.type === "run.stopped" && event.data?.reason === "model_error" &&
    String(event.data?.detail || "").includes("\nEstimated prompt ");
}

export function malformedReplyStop(data) {
  return data?.reason === "malformed_turn" || data?.detail === "The model's tool call was cut off";
}

function groupResponses(entries, activeID) {
  const grouped = [];
  const byRun = new Map();
  let response = null;
  let boundary = "orphan";
  let userBoundary = boundary, requestMail = null;
  const forRun = (id, role, continueAtBoundary = false) => {
    const previous = byRun.get(id);
    if (previous && (!continueAtBoundary || previous.boundary === boundary)) return previous;
    if (previous) previous.continued = true;
    const key = previous ? `${previous.rootKey}:${boundary}` : `response:run:${id}`;
    const run = previous?.run || { delivery: null };
    const sources = previous?.userBoundary === userBoundary ? previous.sources : new Map();
    const entry = { type: "response", key, rootKey: previous?.rootKey || key, requestMail, boundary, userBoundary, agent_role: role, run_id: id, run, sources, items: [] };
    byRun.set(id, entry);
    grouped.push(entry);
    return entry;
  };
  for (const entry of entries) {
    if (entry?.type === "user" || entry?.type === "summary") {
      grouped.push(entry);
      boundary = entry.key || `${entry.type}:${grouped.length}`;
      if (entry.type === "user") { userBoundary = boundary; requestMail = entry.agent_mail; }
      response = null;
      continue;
    }
    if (!entry || typeof entry !== "object") {
      grouped.push(entry);
      response = null;
      continue;
    }
    if (entry.event?.type === "run.replaced") {
      const run = byRun.get(entry.run_id);
      if (run) {
        run.type = "earlier";
        run.undone = entry.event.data.undone;
        run.key = entry.key;
      }
      response = null;
      continue;
    }
    if (entry.event?.type === "images.generated") continue;
    const role = entryRole(entry);
    if (entry.event?.type === "run.stopped" && entry.run_id) {
      const data = entry.event.data || {};
      const stoppedBeforeDispatch = data.reason === "done" && data.detail === "stopped before dispatch";
      if (!stoppedBeforeDispatch) {
        const finished = forRun(entry.run_id, role);
        finished.outcome = data;
        finished.endedAt = entry.event.ts;
        if (data.reason === "done" || (data.reason === "model_unreachable" && entry.decision === "resolved")) continue;
      }
      grouped.push(entry);
      response = null;
      continue;
    }
    // A server-authored notice may carry only its words. At a response boundary
    // it is a transcript notice in its own right; between response steps it
    // stays with those steps and uses the same renderer there.
    if (entry.type === "notice" && !entry.event && /^(task-nudge|agent-network|switched):/.test(entry.key || "")) {
      grouped.push(entry);
      response = null;
      boundary = entry.key;
      continue;
    }
    if (entry.type === "notice" && (!entry.event || typeof entry.event !== "object") && (!response || !entry.text)) {
      if (response) response.items.push({ type: "work-boundary" });
      grouped.push(entry);
      continue;
    }
		if (entry.type === "notice" && ((entry.event?.type === "model.retry" && entry.event.data?.reason === "attachment_as_text" && entry.event.data.notice) || entry.event?.data?.auto_allowed || ["credential.needed", "project.instructions_loaded", "service.identity_unavailable", "run.stopped", "run.aborted"].includes(entry.event?.type))) {
			grouped.push(entry);
			response = null;
			boundary = entry.key;
			continue;
		}
    if (entry.type === "notice" && entry.event?.type === "compaction") {
      grouped.push(entry);
      boundary = entry.key;
      response = null;
      continue;
    }
    // A decided card belongs to the turn that asked: its line is drawn among
    // that turn's steps, at the call it answered, live and after reopen, and
    // never stacks below the last message (item 34f).
    if (entry.type === "notice" && entry.event?.type === "approval.required" && entry.event.data?.kind === "photo") {
      response = null;
      grouped.push(entry);
      continue;
    }
    if (entry.type === "notice" && entry.event?.type === "approval.required" && entry.decision && entry.run_id && !answeredQuestion(entry)) {
      forRun(entry.run_id, role, true).items.push(entry);
      continue;
    }
    if (entry.type === "notice" && entry.event?.type === "approval.required" && !answeredQuestion(entry)) {
      if (response) response.items.push({ type: "work-boundary" });
      grouped.push(entry);
      continue;
    }
    // item 3c2: what he answered stands in the chat in plain view, not inside the turn's steps
    if (answeredQuestion(entry)) {
      grouped.push(entry);
      response = null;
      boundary = entry.key;
      continue;
    }
    if (entry.run_id) response = forRun(entry.run_id, role, true);
    else if (response && entryRole(response) !== role) { boundary = entry.key || `${role}:${grouped.length}`; response = null; }
    if (!response) {
			response = { type: "response", key: `response:${boundary}`, agent_role: role, run_id: entry.run_id || "", items: [] };
      grouped.push(response);
    }
    if (response.run) {
      recordCitationSource(response.sources, entry);
      if (entry.event?.type === "files.delivered") response.run.delivery = entry.event.data;
    }
    response.items.push(entry);
  }
  if (activeID) forRun(activeID, "b", true);
  return grouped;
}

function renderEntrySafely(session, entry, index) {
  try {
    return renderEntry(session, entry);
  } catch (error) {
    return renderFailure(entry, error, index, false);
  }
}

// a key that appears twice in one render gets its own
// row the second time.
//
// The transcript was rendering the retained chats out of order — s6 showed
// m-5, m-9, then went back to m-1, m-3. The cause is not ordering code: the
// the projector list, the client copy and the entries handed to the renderer
// are all in journal order. It is that the journal contains the SAME message
// id more than once (s6 repeats m-1, m-3 and m-7), the view cache is keyed by
// that id, so the second occurrence was handed the DOM node of the first, and
// insertBefore MOVES a node it already holds instead of adding one. Eighteen
// entries collapsed to twelve rows and the survivors ended up in the order
// they were last moved to.
//
// Dropping a repeat would hide part of the record, and renaming keys would
// change what every gate and the audit compare. So a repeat is drawn as its
// own row: the transcript shows what the journal holds, in the journal
// order. The duplicate ids themselves are a separate defect.
export function viewKeyFor(entry) {
  if (!chatState.usedEntryViews.has(entry.key)) return entry.key;
  let suffix = 2;
  while (chatState.usedEntryViews.has(`${entry.key}#${suffix}`)) suffix++;
  return `${entry.key}#${suffix}`;
}

function renderEntry(session, entry) {
  if (!entry || typeof entry !== "object") throw new Error("entry is missing or is not an object");
  if (!entry.key) throw new Error("entry key is missing");
  if (entry.type === "notice") return renderNotice(session, entry);
  if (entry.type === "response") return renderResponse(session, entry);
  const viewKey = viewKeyFor(entry);
  let view = entryViews.get(viewKey);
  if (!view) {
    const row = document.createElement("section");
    row.tabIndex = 0;
    const content = document.createElement("div");
    content.className = "chat-content";
		row.append(content);
		view = { row, content, text: "" };
    entryViews.set(viewKey, view);
  }
  chatState.usedEntryViews.add(viewKey);
  setAttribute(view.row, "data-entry-key", entry.key);
	setAttribute(view.row, "aria-label", entry.type === "user" ? "you" : entry.type === "summary" ? "summary" : agentAuthor(session, entryRole(entry)));
  setAttribute(view.row, "class", `chat-entry ${entry.type === "user" ? "chat-user" : entry.type === "summary" ? "chat-summary" : entry.type === "tool" ? "tool-entry" : "chat-agent"}`);
  const content = view.content;
  if (entry.type === "user") {
    const scheduled = Boolean(entry.schedule_name);
    if (scheduled) {
      setAttribute(view.row, "class", "chat-entry chat-scheduled");
      setAttribute(view.row, "aria-label", "Scheduled");
    }
    setAttribute(content, "class", scheduled ? "chat-content" : "chat-content chat-bubble");
    const nodes = [];
    if (scheduled) {
      if (!view.schedule || view.scheduleText !== entry.text) {
        view.schedule = scheduledMessage(entry);
        view.scheduleText = entry.text;
      }
      nodes.push(view.schedule);
    } else if (entry.text) {
      if (entry.place_label) {
        if (!view.place) { view.place = document.createElement("header"); view.place.className = "chat-agent-mail"; }
        view.place.textContent = entry.place_label;
        nodes.push(view.place);
      }
      if (entry.agent_mail) {
        // item 3cj: another agent wrote this one
        setAttribute(view.row,"aria-label",entry.agent_mail.from || "another agent");
        setAttribute(view.row,"class","chat-entry incoming-job");
        setAttribute(content,"class","chat-content job-message");
        const mail = entry.agent_mail;
        view.mail ||= mailHeader(mail.from,"from",mail.from_title,mail);
        nodes.push(view.mail);
      }
      if (!view.userText) { view.userText = document.createElement("div"); view.userText.className = "chat-user-text"; }
      if (view.text !== entry.text) view.userText.textContent = entry.text;
      nodes.push(view.userText);
    }
    for (const attachment of entry.attachments || []) {
      nodes.push(renderFileChip(session, attachmentChipFile(attachment)));
    }
		const messageID = String(entry.key || "").replace(/^message:/, "");
		if (entry.scheduled_text_available && messageID) {
		  if (!view.sentText) view.sentText = scheduledTextDisclosure(session.id, messageID);
		  nodes.push(view.sentText);
		}
		const queued = (session.queued_message_ids || []).includes(messageID);
    view.row.classList.toggle("chat-user-queued", queued);
		if (queued) {
			if (!view.queued) {
				view.queued = document.createElement("span");
				view.queued.className = "chat-queued-state";
        view.queued.setAttribute("role", "img");
        view.queued.setAttribute("aria-label", "queued");
        view.queued.innerHTML = '<i></i><i></i><i></i>';
				view.queueActions = document.createElement("div");
				view.queueActions.className = "chat-queue-actions";
				view.removeQueued = document.createElement("button");
				view.removeQueued.type = "button";
				view.removeQueued.className = "chat-queue-action";
				view.removeQueued.textContent = "Remove";
				view.removeQueued.onclick = () => void withdrawQueued(view.queueSession, view.queueMessage);
				view.queueActions.append(view.queued, view.removeQueued);
			}
			view.queueSession = session.id;
			view.queueMessage = messageID;
			setProperty(view.removeQueued, "hidden", store.replay || session.read_only_history || session.origin === "phone" && session.owner === "phone");
			setProperty(view.removeQueued, "disabled", withdrawing.has(`${session.id}:${messageID}`));
			nodes.push(view.queueActions);
		}
    reconcileChildren(content, nodes);
    view.text = entry.text;
  }
  else if (entry.type === "earlier") {
    if (!view.fold) {
      view.fold=document.createElement("details");
      view.fold.className="earlier-attempt";
      const summary=document.createElement("summary"), body=document.createElement("pre");
      const time=new Date(entry.endedAt).toLocaleTimeString([], {hour:"2-digit",minute:"2-digit"});
      summary.textContent="Earlier attempt · "+time+" · its "+entry.undone+" file change"+(entry.undone===1?"":"s")+" undone";
      body.textContent=entry.items.map(item=>item.type==="tool" ? [item.name,item.result?.preview,item.result?.visualization?.text].filter(Boolean).join(" · ") : item.text).filter(Boolean).join("\n\n");
      view.fold.append(summary,body);
      content.append(view.fold);
    }
  }
  else if (entry.type === "summary") {
    if (view.text !== entry.text) content.textContent = entry.text || "";
    view.text = entry.text || "";
  }
  else throw new Error(`unsupported top-level entry type ${String(entry.type || "(missing)")}`);
  setTranscriptCopyRecord(view.row, entry.type === "user"
    ? `${entry.agent_mail?.from || "you"}: ${entry.text || ""}`
    : `— summary —\n${entry.text || ""}`);
  return view.row;
}

function scheduledMessage(entry) {
  const message = document.createElement("div"), header = document.createElement("header"), text = document.createElement("div");
  const time = entry.responded_at && new Date(entry.responded_at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  header.append(createTimerIcon(), ["Scheduled", entry.schedule_name, time].filter(Boolean).join(" · "));
  const prefix = `${entry.schedule_name}\n\n`;
  const markdown = entry.text.startsWith(prefix) ? entry.text.slice(prefix.length) : entry.text;
  text.className = "chat-scheduled-markdown";
  renderMarkdown(text, markdown);
  message.append(header, text);
  if (markdown.length > 300 || markdown.split("\n", 6).length > 5) {
    const button = document.createElement("button");
    button.type = "button";
    text.classList.add("folded");
    button.setAttribute("aria-expanded", "false");
    button.textContent = "Show more";
    button.onclick = () => {
      const folded = text.classList.toggle("folded");
      button.setAttribute("aria-expanded", String(!folded));
      button.textContent = folded ? "Show more" : "Show less";
    };
    message.append(button);
  }
  return message;
}

function scheduledTextDisclosure(sessionID, messageID) {
  const details = document.createElement("details"), summary = document.createElement("summary"), text = document.createElement("pre");
  details.className = "chat-scheduled-text";
  summary.textContent = "Sent to the model";
  details.append(summary, text);
  details.ontoggle = async () => {
    if (!details.open || text.textContent) return;
    text.textContent = "Loading…";
    try {
      const result = await api(`/api/sessions/${encodeURIComponent(sessionID)}/scheduled-text?message_id=${encodeURIComponent(messageID)}`, undefined, "GET");
      text.textContent = result.text;
    } catch (error) {
      text.textContent = error.status === 404 ? "Sent text was not recorded for this run." : "Could not read sent text.";
    }
  };
  return details;
}
