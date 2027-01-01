import { saveComposerDraft, scheduleDraftSave } from "./chat-transcript.js";
// split from chat.js (item 3bh): a pure move
import { api, ignoreStatus, loadSessionHistory, store, subscribe } from "./bus.js";
import { speech } from "./response-actions.js";
import { setWaitProgress, waitElement } from "./wait.js";
import { createAttachmentBubble } from "./deliverables.js";
import { createApprovalCard } from "./approval.js";
import { attachmentMetadata, uploadAttachment } from "./attachment-upload.js";
import { chatName, isRunning } from "./chat-lifecycle.js";
import { renderSendStop } from "./stop-state.js";
import { liveActivityLook, liveActivityText, runningHelpers } from "./chat-activity.js";
import { createAgentRobot, syncHelperRobots, updateAgentRobot } from "./agent-robot.js";
import { attachmentQueues, cancelledUploads, composerApprovalViews, composerFileViews, folderChoices, followNewest, input, log, mic, notice, pendingApproval, pendingFiles, queuedDrafts, render, resize, retryModel, selectedID, send, showsLatest, statusLine, syncJumpAfterLayout, withdrawing } from "./chat.js";
import { attachmentBubblePresentation, setAttribute, setProperty, setText, toggleClass } from "./chat-work.js";
import { renderCompactionAdvice } from "./chat-notices.js";
import { reconcileChildren, showsChatWelcome } from "./chat-transcript.js";
import { chatState } from "./chat-state.js";

// the microphone. Trace while it listens, Mute at rest, and the
// hover text says whether the recogniser is running offline on this host or
// through the online path. The operator asked for the Windows recogniser -
// the one behind Win+H - so there is no browser speech API here and no audio
// leaves the machine by any path Windows itself does not take.
export let micState = { listening: false, available: null, offline: null, reason: "" };
// a mic failure belongs on the strip, not only in a hover title.
let micNotice = "";

// the shell grant's rule in plain words; never the internal rule name (item 34u).
export function shellGrantRuleWords(rule) {
  return ({ shell_policy: "approved commands", shell_boundary: "run as you", operator_command: "run-as-you command" })[rule] || "commands";
}

function renderMic(session) {
  if (!mic) return;
  const usable = !!session && !store.replay && micState.available !== false;
  setProperty(mic, "disabled", !usable);
  setAttribute(mic, "data-state", micState.listening ? "listening" : "idle");
  mic.classList.toggle("listening", micState.listening);
  // the hover says which engine is listening and whether anything
  // would leave the machine if it did. The host answers that; this draws the
  // answer rather than deciding it.
  const where = micState.available === false
    ? (micState.reason || "dictation is unavailable on this host")
    : (micState.reason || (micState.offline === false ? "online" : "offline"));
  const label = micState.listening ? "Stop dictating" : "Dictate";
  setAttribute(mic, "aria-label", label);
  setAttribute(mic, "title", label + " \u00b7 " + where);
}

// The host finding is asked for once, and never blocks the composer: an
// unreachable route leaves the mic disabled with the reason on hover.
export async function loadMicAvailability() {
  if (!mic) return;
  try {
    const status = await api("/api/speech", undefined, "GET");
    micState.available = !!status?.available;
    micState.offline = status?.offline !== false;
    micState.reason = String(status?.reason || "");
  } catch (error) {
    micState.available = false;
    micState.reason = error.message;
  }
  renderMic(store.sessions[selectedID()]);
}

export function renderComposer(session) {
  renderCompactionAdvice(session);
  const empty = showsChatWelcome(session);
  const newDraft = !session && store.loaded && !store.replay && !!store.config.agents?.length;
  const start = newDraft || (empty && session.runnable && !session.pending_approval && !isRunning(session));
  document.body.classList.toggle("chat-start", start);
  chatState.composerSize?.setStart(start);
  // switching or closing the chat stops any answer being spoken (item 343).
  const chatID = session?.id || "", runID = session?.run?.run_id || "";
  if (chatID !== chatState.speechChat || runID !== chatState.speechRun) {
    chatState.speechChat = chatID;
    chatState.speechRun = runID;
    speech.stop();
  }
  folderChoices.render(session);
  document.body.classList.toggle("chat-permission-contained",session?.permissions==="contained");
	document.body.classList.toggle("no-open-chats", !session && !newDraft);
	document.body.classList.toggle("run-active", isRunning(session));
	document.body.classList.toggle("read-only-chat", Boolean(session?.read_only_history));
  const phoneOwned = session?.origin === "phone" && session?.owner === "phone";
  input.disabled = (!session && store.loaded && !store.config.agents?.length) || !!store.replay || phoneOwned || !!session?.read_only_history;
  send.disabled = input.disabled;
  if (start) input.placeholder = `Message ${session?.agent_name || "agent_b"}`;
  else input.removeAttribute("placeholder");
  // a run queued behind its model connection says whose run it waits on.
  const queuedBehind = session?.run?.status === "queued" && session.run.waiting_behind ? `waiting for model · behind ${session.run.waiting_behind}` : "";
  const photoPending = session?.pending_approval?.event?.data?.kind === "photo";
  const state = photoPending ? "waiting for phone" : session?.pending_approval ? "waiting for you" : queuedBehind || session?.run?.status || "idle";
  const unreachable = session?.model_unreachable;
  const busy = session?.model_busy;
  const blocker = store.sessions[session?.run?.waiting_behind_session_id];
  const activity = liveActivityText(session, Date.now(), blocker?.role === "b" ? chatName(blocker) : "");
  // A reachable open request says what it is doing and how much it has done;
  // the old sticky "model busy" condition is never the whole status line.
  const modelLine = unreachable ? "The model isn't answering." : "";
  const busyLine = chatState.activeWorkRendered ? "" : activity || (busy ? "waiting for model" : "");
  const primary = modelLine || busyLine || (session && !session.runnable ? session.not_runnable_reason : chatState.activeWorkRendered ? "" : state);
  const message = chatState.localNotice || micNotice || (phoneOwned ? "from phone · read-only while the phone owns this chat" : modelLine && session?.runnable !== false ? modelLine : primary);
  // Live state, not decoration: the robot runs beside the live line for exactly
  // as long as the run is live, and is absent otherwise. Its eyes take the same
  // state colour the tab robot uses.
  const running = !!activity && !chatState.activeWorkRendered;
  // THE ONE WAITING ELEMENT, EARNING ITS PLACE.
  //
  // The model wait is the case the user described — "chatting and hoping the
  // model catches it" — so this is where it goes first. It appears only while a
  // run is live and nothing has been written back yet, which is exactly the
  // interval where the product previously showed a blinking glyph and a sentence
  // and nothing about progress.
  //
  // Determinate when llama.cpp is streaming prompt_progress, which
  // confirmed is the only progress any server here reports;
  // indeterminate for everything else, cycling in place rather than sweeping
  // toward a finish it does not know.
  const progress = session?.activity?.progress || {};
  const promptOnly = running && /^prompt /.test(activity);
  if (!chatState.composerWait) chatState.composerWait = waitElement(document, { line: "waiting for the model" });
  if (!chatState.composerRobot) {
    chatState.composerRobot = createAgentRobot(document, { place: "chat" });
    chatState.composerHelpers = document.createElement("span"); chatState.composerHelpers.className = "chat-helper-heads";
  }
  if (promptOnly) {
    const line = unreachable ? "waiting for the model to come back" : activity;
    setText(chatState.composerWait.querySelector(".wait-line"), line);
    setWaitProgress(chatState.composerWait, {
      processed: progress.processed ?? null,
      total: progress.total ?? null,
    });
  }
  setProperty(chatState.composerWait, "hidden", !promptOnly);
  if (running && !promptOnly) {
    updateAgentRobot(chatState.composerRobot, {
      state: session?.model_unreachable ? "offline" : session?.pending_approval || session?.run?.status === "paused" ? "waiting" : "running",
      doing: liveActivityLook(session),contained:session?.permissions==="contained",
    });
  }
  setProperty(chatState.composerRobot, "hidden", !running || promptOnly);
  if (!chatState.composerText) {
    chatState.composerText = document.createElement("span");
    chatState.composerText.className = "chat-notice-text";
  }
  setText(chatState.composerText, message);
  syncHelperRobots(chatState.composerHelpers, running && !promptOnly ? runningHelpers(session.activity) : []);
  const title = modelLine && message === modelLine ? unreachable?.host || "" : message || "";
  setAttribute(chatState.composerText, "title", title);
  if (!chatState.mirrorTakeButton) {
    chatState.mirrorTakeButton = document.createElement("button"); chatState.mirrorTakeButton.type = "button"; chatState.mirrorTakeButton.textContent = "Continue here";
    chatState.mirrorTakeButton.onclick = () => void takeMirroredChat();
  }
  setProperty(chatState.mirrorTakeButton, "hidden", !phoneOwned);
  setProperty(chatState.mirrorTakeButton, "disabled", !phoneOwned || store.replay);
  reconcileChildren(notice, [chatState.composerWait, chatState.composerRobot, chatState.composerHelpers, chatState.composerText, chatState.mirrorTakeButton]);
  setProperty(notice, "hidden", !message || message === "idle");
  setProperty(restoreWithdrawn, "hidden", !chatState.withdrawnDraft || !session || store.replay || session.read_only_history || phoneOwned);
  toggleClass(statusLine, "has-withdrawn-draft", !restoreWithdrawn.hidden);
  reconcileChildren(statusLine, [notice, retryModel, restoreWithdrawn]);
  setAttribute(notice, "class", `chat-notice ${chatState.localAlarm || micNotice || unreachable || (session && !session.runnable) ? "alarm" : ""}`);
  toggleClass(statusLine, "active", running && !unreachable && !chatState.localAlarm && !micNotice);
  const showStatus = !!session && (!restoreWithdrawn.hidden || !!message && message !== "idle");
  setProperty(statusLine, "hidden", !showStatus);
  if (showStatus) {
    const queued = log.querySelector(":scope > .chat-user-queued");
    if (statusLine.parentElement !== log || statusLine.nextElementSibling !== queued) log.insertBefore(statusLine, queued);
  }
  else if (!showStatus && statusLine.isConnected) statusLine.remove();
  const fileNodes = chatState.queuedAttachments.map((file) => {
    const key = `${file.path}|${file.bytes}|${file.reused}|${file.sidecar}|${file.tier}`;
    let row = composerFileViews.get(key);
    if (row) return row;
    const presentation = attachmentBubblePresentation(session, file);
    row = createAttachmentBubble(document, file, { ...presentation, sessionID: session.id, removable: true }, { remove: () => removeQueuedAttachment(file) });
    row.classList.add("chat-pending-file");
    composerFileViews.set(key, row);
    return row;
	});
	const upload = chatState.activeUpload;
	if (upload && session && upload.sessionID === session.id) {
		const row = createAttachmentBubble(document, upload, { previewURL: upload.previewURL, state: upload.total ? `page ${upload.page} of ${upload.total}` : "", removable: !!upload.total }, { remove: () => void removeActiveAttachment(upload) }); row.classList.add("chat-pending-file");
		fileNodes.unshift(row);
	}
  reconcileChildren(pendingFiles, fileNodes);
	for (const [key, row] of composerFileViews) if (!fileNodes.includes(row)) composerFileViews.delete(key);
	setProperty(pendingApproval, "hidden", !session?.pending_approval);
	const approvalNodes = [];
	if (session?.pending_approval) approvalNodes.push(cachedComposerApproval(`session:${session.id}`, session.pending_approval, () => createApprovalCard(document, session.pending_approval, {
		replay: store.replay,
		decide: (callID, decision, answer) => api("/api/approve", { session_id: session.id, call_id: callID, decision, answer }).catch(ignoreStatus(404)),
	})));
	reconcileChildren(pendingApproval, approvalNodes);
	for (const key of composerApprovalViews.keys()) if (!approvalNodes.includes(composerApprovalViews.get(key).node)) composerApprovalViews.delete(key);
  const sendState = renderSendStop(send, session, store.replay);
  if (sendState.mode === "send" && chatState.attachmentsBusy) send.disabled = true;
  renderMic(session);
  setProperty(retryModel, "hidden", !unreachable);
  setProperty(retryModel, "disabled", !session || store.replay);
}

async function takeMirroredChat() {
  const session = store.sessions[selectedID()];
  if (!session || session.owner !== "phone") return;
  try { await api("/api/chat-mirror/take", { chat_id: session.id }); chatState.localNotice = "Continuing on this PC"; chatState.localAlarm = false; }
  catch (error) { chatState.localNotice = error.message || String(error); chatState.localAlarm = true; }
  renderComposer(store.sessions[selectedID()]);
}

function cachedComposerApproval(key, value, create) {
  const fingerprint = JSON.stringify(value);
  let view = composerApprovalViews.get(key);
  if (!view || view.fingerprint !== fingerprint) {
    view = { node: create(), fingerprint };
    composerApprovalViews.set(key, view);
  }
  return view.node;
}

// Item 2x2: Send is live before the first snapshot reaches the store. A Send in
// that window found no chat and opened a new one, even when the link names a
// chat; it waits for that snapshot, which selects the chat the link names.
function loadedSession() {
  if (store.loaded) return Promise.resolve(store.sessions[selectedID()]);
  return new Promise((resolve) => {
    const stop = subscribe((_state, event) => {
      if (event.type !== "snapshot") return;
      stop();
      queueMicrotask(() => resolve(store.sessions[selectedID()]));
    });
  });
}

let sendingInitialDraft = false;

export async function submit() {
  if (chatState.attachmentsBusy) return;
  speech.stop(); // a new message stops any answer being spoken (item 343)
  if (micState.listening) stopDictation();
  const creating = chatState.shell?.pendingNewChat();
  let session = creating ? await creating : await loadedSession();
  if (chatState.attachmentsBusy || creating && !session) return;
  const draft = { text: input.value, attachments: chatState.queuedAttachments };
  const text = draft.text.trim();
  if (!text && !draft.attachments.length) return;
  if (!session && !store.replay && store.config.agents?.length) {
    if (sendingInitialDraft) return;
    sendingInitialDraft = true;
    try {
      session = await chatState.shell?.newChat();
      await sendDraft(session, draft, text);
    } finally {
      sendingInitialDraft = false;
    }
    return;
  }
  await sendDraft(session, draft, text);
}

async function sendDraft(session, draft, text) {
  if (!session || store.replay || session.read_only_history) return;
  followNewest();
  if (!showsLatest(session)) void loadSessionHistory(session.id, false);
  input.value = "";
  saveComposerDraft();
  chatState.queuedAttachments = [];
  attachmentQueues.set(session.id, chatState.queuedAttachments);
  chatState.localNotice = "";
  chatState.localAlarm = false;
  resize();
  renderComposer(session);
  syncJumpAfterLayout();
  try {
    await api("/api/message", { session_id: session.id, text, attachments: draft.attachments.map(attachmentMetadata) });
  } catch (error) {
    restoreComposerDraft(session.id, draft);
    scheduleDraftSave();
    chatState.localNotice = `not sent · ${error.message}`;
    chatState.localAlarm = true;
    renderComposer(store.sessions[selectedID()]);
    return;
  }
  void chatState.shell?.refreshChats?.();
}

import { windowKey, windowPath } from "./desktop-window.js";
export const withdrawnDraftKey = sessionID => windowKey(`agentb.withdrawn-draft.${sessionID}`);
export const restoreWithdrawn = document.createElement("button");

export function readWithdrawnDraft(sessionID) {
  try { return JSON.parse(sessionStorage.getItem(withdrawnDraftKey(sessionID))); }
  catch { return null; }
}

export async function withdrawQueued(sessionID, messageID) {
  const key = `${sessionID}:${messageID}`;
  if (withdrawing.has(key)) return;
  const operation = { sessionID, messageID, confirmed: false };
  withdrawing.set(key, operation);
  const queued = queuedDrafts.get(sessionID);
  const remaining = queued?.filter(message => message.id !== messageID);
  if (remaining?.length) queuedDrafts.set(sessionID, remaining);
  else queuedDrafts.delete(sessionID);
  render();
  try {
    const { draft } = await api("/api/message/withdraw", { session_id: sessionID, message_id: messageID });
    operation.confirmed = true;
    if (selectedID() === sessionID && !input.value && !chatState.queuedAttachments.length) {
      restoreComposerDraft(sessionID, draft);
      resize();
    } else {
      const saved = selectedID() === sessionID ? chatState.withdrawnDraft : readWithdrawnDraft(sessionID);
      draft.text = [saved?.text, draft.text].filter(Boolean).join("\n");
      draft.attachments = [...new Map([...(saved?.attachments || []), ...(draft.attachments || [])].map(file => [file.path.toLowerCase(), file])).values()];
      if (selectedID() === sessionID) chatState.withdrawnDraft = draft;
      sessionStorage.setItem(withdrawnDraftKey(sessionID), JSON.stringify(draft));
    }
  } catch (error) {
    chatState.localNotice = error.message;
    chatState.localAlarm = true;
  } finally {
    if (!operation.confirmed) withdrawing.delete(key);
    render();
  }
}

export function restoreComposerDraft(sessionID, draft) {
  const selected = selectedID() === sessionID;
  if (selected) input.value = [draft.text, input.value].filter(Boolean).join("\n");
  else if (draft.text) {
    const key = windowKey(`agentb.draft.${sessionID}`);
    sessionStorage.setItem(key, [draft.text, sessionStorage.getItem(key)].filter(Boolean).join("\n"));
  }
  if (!draft.attachments?.length) return;
  const existing = attachmentQueues.get(sessionID) || [];
  const returned = [...draft.attachments, ...existing.filter(file => !draft.attachments.some(item => item.path.toLowerCase() === file.path.toLowerCase()))];
  attachmentQueues.set(sessionID, returned);
  if (selected) chatState.queuedAttachments = returned;
}

export async function queueFiles(files) {
  const session = store.sessions[selectedID()];
  if (!session || store.replay || !files.length) return;
  chatState.attachmentsBusy++;
  chatState.localNotice = "Uploading attachment…";
  chatState.localAlarm = false;
  renderComposer(session);
  try {
    for (const file of files) {
      const uploadID = globalThis.crypto.randomUUID();
	  const image = file.type?.startsWith("image/") ? await imageInfo(file) : {};
	  const upload = chatState.activeUpload = { id: uploadID, sessionID: session.id, name: file.name || "attachment", display_name: file.name ? "" : "Pasted image", kind: image.previewURL ? "image" : file.name?.toLowerCase().endsWith(".pdf") ? "pdf" : "binary", page: 0, total: 0, ...image };
	  renderComposer(store.sessions[selectedID()]);
	  try {
        const uploaded = await uploadAttachment(file, session.id, { token: store.mutation_token, uploadID });
		const cancelled = cancelledUploads.delete(uploadID);
        if (!cancelled) {
          const selected = selectedID() === session.id;
          const queue = selected ? chatState.queuedAttachments : attachmentQueues.get(session.id) || [];
          if (!queue.some(item => item.path.toLowerCase() === uploaded.path.toLowerCase())) {
            queue.push({ ...uploaded, display_name: upload.display_name, width: upload.width, height: upload.height });
          }
          attachmentQueues.set(session.id, queue);
          chatState.localNotice = selected ? "Attachment ready" : "";
        }
	  } catch (error) {
		if (!cancelledUploads.delete(uploadID)) throw error;
	  } finally {
		if (upload.previewURL) URL.revokeObjectURL(upload.previewURL);
		if (chatState.activeUpload === upload) chatState.activeUpload = null;
	  }
    }
  } catch (error) {
    chatState.localNotice = error.message || String(error);
    chatState.localAlarm = true;
  } finally {
	chatState.activeUpload = null;
    chatState.attachmentsBusy--;
    renderComposer(store.sessions[selectedID()]);
  }
}

function removeQueuedAttachment(file) {
	chatState.queuedAttachments = chatState.queuedAttachments.filter((item) => item !== file);
	attachmentQueues.set(selectedID(), chatState.queuedAttachments); renderComposer(store.sessions[selectedID()]);
}

async function removeActiveAttachment(upload) {
	if (chatState.activeUpload !== upload || !upload.total) return;
	cancelledUploads.add(upload.id); chatState.activeUpload = null; renderComposer(store.sessions[upload.sessionID]);
	try { await api("/api/attachments/stop", { upload_id: upload.id }); }
	catch {}
	renderComposer(store.sessions[selectedID()]);
}

async function imageInfo(file) {
	const previewURL = URL.createObjectURL(file);
	try { const bitmap = await globalThis.createImageBitmap(file); const value = { previewURL, width: bitmap.width, height: bitmap.height }; bitmap.close(); return value; }
	catch { return { previewURL }; }
}

// click to dictate, click again to stop. Recognised text lands in
// the composer as it arrives, so the operator watches it appear rather than
// waiting for a block at the end; ten seconds of silence, a second click or a
// send all end the session. Nothing is sent anywhere: the recogniser runs on
// this machine through the harness, and the text goes into the textarea the
// operator is already looking at.
let micStream = null;

export function stopDictation() {
  if (micStream) {
    micStream.close();
    micStream = null;
  }
  micState.listening = false;
  renderMic(store.sessions[selectedID()]);
  void api("/api/speech/stop", {}).catch(() => {});
}

export function startDictation() {
  const session = store.sessions[selectedID()];
  if (!session || store.replay || micState.available === false) return;
  micState.listening = true;
  micNotice = "";
  renderMic(session);
  // The transcript arrives on the existing event stream shape: one line per
  // partial, the final one marked. A stream that fails leaves the mic idle
  // with the reason on hover rather than a dialog.
  let committed = input.value;
  micStream = new EventSource(windowPath("/api/speech/stream"));
  micStream.onmessage = (event) => {
    let payload = null;
    try { payload = JSON.parse(event.data); } catch { return; }
    if (payload.error) {
      micState.available = false;
      micState.reason = String(payload.error);
      micNotice = `mic: ${micState.reason}`;
      stopDictation();
      renderComposer(store.sessions[selectedID()]);
      return;
    }
    // The helper writes one line per hypothesis and one per utterance. A
    // hypothesis is shown but not kept, so the words change as they are heard;
    // an utterance is committed and the next hypothesis builds on it.
    const partial = typeof payload.partial === "string" ? payload.partial : "";
    const final = typeof payload.final === "string" ? payload.final : "";
    const heard = final || partial;
    if (heard) {
      const joined = (committed ? committed.replace(/\s*$/, "") + " " : "") + heard;
      if (final) committed = joined;
      input.value = joined;
    }
    resize();
    if (payload.done) stopDictation();
  };
  micStream.onerror = () => {
    if (micState.listening) micNotice = "mic: connection to the local dictation helper ended";
    stopDictation();
    renderComposer(store.sessions[selectedID()]);
  };
}
