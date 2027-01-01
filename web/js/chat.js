import { installComposerResize } from "./composer-resize.js";
import { api, historyWindowEntries, loadHistoryEntry, loadSessionHistory, reduce, store, subscribe, subscribeBeforePatch } from "./bus.js";
import { partialNoteMemory } from "./file-changes.js";
import { speech } from "./response-actions.js";
import { createThinkingRenderer } from "./reasoning.js";
import { formatDuration } from "./duration.js";
import { isRunning, openSessions } from "./chat-lifecycle.js";
import { liveActivityLook } from "./chat-activity.js";
import { navigationSurfaceReady } from "./navigation-telemetry.js";
import { chatShown } from "./page-health.js";
import { mountFolderChoices } from "./repositories.js";
import { installTranscriptCopy } from "./transcript-copy.js";
import { windowKey } from "./desktop-window.js";
import { saveComposerDraft, scheduleDraftSave, bindComposerDraft, changeBound, renderLog } from "./chat-transcript.js";
import { loadMicAvailability, micState, queueFiles, readWithdrawnDraft, renderComposer, restoreComposerDraft, restoreWithdrawn, startDictation, stopDictation, submit, withdrawnDraftKey } from "./chat-composer.js";
import { setAttribute, setProperty, setText } from "./chat-work.js";
import { suppressedAdvice } from "./chat-notices.js";
import { chatState } from "./chat-state.js";
export { shellGrantRuleWords } from "./chat-composer.js";

export const microsoftServiceNames = new Map([
  ["https://graph.microsoft.com:443", "Microsoft Graph"],
  ["https://management.azure.com:443", "Azure management"],
  ["https://outlook.office365.com:443", "Exchange Online"],
]);

const budget = document.getElementById("chat-budget");
export const log = document.getElementById("chat-log");
export const input = document.getElementById("chat-task");
export const statusLine = document.getElementById("chat-status-line");
const resizeHandle = document.getElementById("chat-resize-handle");
// the composer's size controller (item 343): set once the composer is wired, read by renderComposer.

// the chat the page last showed, so a switch can stop speech (item 343).

// typing in the composer stops any answer being spoken, sent or not (item 343).
input?.addEventListener("input", () => speech.stop());
input?.addEventListener("input", scheduleDraftSave);
window.addEventListener("pagehide", saveComposerDraft);
window.addEventListener("pagehide", () => speech.stop());
export const send = document.getElementById("chat-send");
export const notice = document.getElementById("chat-notice");
export const pendingApproval = document.getElementById("chat-pending-approval");
export const narrowWorkHead = matchMedia("(max-width: 360px)");
narrowWorkHead.addEventListener("change", schedule);
const composer = document.querySelector(".chat-composer");
export const folderChoices = mountFolderChoices(composer, {
  workspaceFolders: () => chatState.shell?.workspaceFolders(),
  chooseChatWorkspace: (...args) => chatState.shell?.chooseChatWorkspace(...args),
});
export const pendingFiles = document.getElementById("chat-attachments");
// send and stop are one control, so there is one element for both.
export const mic = document.getElementById("chat-mic");
export const retryModel = document.getElementById("chat-retry-model");
let requested = new URLSearchParams(location.search).get("session");
// the chat the operator asked for by name, so the stale-selection
// sweep never takes him off a closed chat he opened deliberately.
let askedFor = "";
export const selectedID = () => store.selection.session_id;
// copying the transcript marks the kind of each entry. Installed
// once, on the document, and inert unless the selection is in the transcript.
installTranscriptCopy(log);
export const expanded = new Set();
// item 389: where the transcript was at its last scroll event or the app's own pin to the end, and
// whether he holds the scrollbar, when nothing pins it
let lastScrollTop = 0, pointerHeld = false, loadingEarlier = false;
let jumpFrame = 0;
let readingSession = "";
const readingPositions = new Map();
let pendingReadingPosition = null;
const readingKey = windowKey("agentb.reading");
let readingTimer, restoring;
function savedReadingPosition(id) {
  try {
    const saved = JSON.parse(sessionStorage.getItem(readingKey));
    return saved?.id === id && Number.isFinite(saved.scroll) ? saved : null;
  } catch { return null; }
}
function saveReadingPosition() {
  readingTimer = 0;
  if (!readingSession || pendingReadingPosition) return;
  try {
    if (chatState.follow) return sessionStorage.removeItem(readingKey);
    const row = rowInView()?.closest("[data-entry-key]");
    sessionStorage.setItem(readingKey, JSON.stringify({
      id: readingSession, scroll: log.scrollTop, key: row?.dataset.entryKey,
      offset: row?.getBoundingClientRect().top - log.getBoundingClientRect().top,
    }));
  } catch (error) {
    chatState.localAlarm = true;
    chatState.localNotice = "Could not save reading position: " + error.message;
  }
}
function queueReadingPosition() {
  if (!readingTimer) readingTimer = setTimeout(saveReadingPosition, 150);
}
let messageSearch = null;
let highlightedSearchMessage = null;
let searchHighlightTimer = 0;
let frame = 0;
let renderTimer = 0;
let clockTimer = 0;
export const cancelledUploads = new Set();
let dragDepth = 0;
export const attachmentQueues = new Map();
export const withdrawing = new Map();
let lastRender = 0;
let mounted = false;
const renderIntervalMS = 50;
export const thinkingRenderer = createThinkingRenderer({
  document,
  expanded,
  rerender: () => render(),
  format,
  formatDuration,
  uncounted: () => {
    const session = store.sessions[selectedID()];
    const connection = store.connections.find((value) => value.id === (session?.connection_id || session?.b_connection));
    return connection?.capabilities?.reasoning_emission === "inline";
  },
});
export const entryViews = new Map();
export const fileStates = new Map();
export const fileViews = new Map();
export const toolViews = new Map();
// item 36c: each chat's memory of where its incomplete-comparison line was drawn; 64 chats at most
const partialNotes = new Map();
export function partialNoteFor(sessionID) {
  if (!partialNotes.has(sessionID)) {
    partialNotes.set(sessionID, partialNoteMemory());
    if (partialNotes.size > 64) partialNotes.delete(partialNotes.keys().next().value);
  }
  return partialNotes.get(sessionID);
}
export const composerFileViews = new Map();
export const composerApprovalViews = new Map();
export const queuedDrafts = new Map();
const returningQueues = new Set();
subscribeBeforePatch((state, event) => cacheQueuedDraft(state.sessions[event.data?.session_id]));
export const jumpButton = document.getElementById("chat-jump");
// item 389: what he sends returns him to the newest row, and so does the arrow
export function followNewest() {
  chatState.readingDetail = false;
  chatState.follow = true;
  queueReadingPosition();
  chatState.scrollInputUntil = 0; // its own scroll to the end is not his scroll up
  chatState.readingAnchor = null;
}
jumpButton.onclick = () => {
  followNewest();
  cancelMessageSearch();
	const session = store.sessions[selectedID()];
	if (session && !showsLatest(session)) void loadSessionHistory(session.id, false);
	else renderLog(session);
	syncJumpAfterLayout();
};
// Reading settings are custom properties on the document root. Chat CSS keeps
// every relative size tied to --chat-size, and prose alone inherits --chat-ink.
const NAMED_PIXELS = { small: 11, normal: 12, large: 14, larger: 16, largest: 18 };
const TEXT_COLORS = { default: "#E8EEF4", white: "#FFFFFF", red: "#FF6B6B", orange: "#FF9F43", yellow: "#FFD166", green: "#3CF08A", cyan: "#4DDFF7", blue: "#6CA8FF", purple: "#C792EA", pink: "#FF85C2" };

// Twelve pixels is the previous "normal" step and remains the unset default.
const DEFAULT_TEXT_SIZE = 12;

function applyReadingSettings() {
  const chat = store.config?.chat || {};
  const pixels = Number.isInteger(chat.text_size) ? chat.text_size : (NAMED_PIXELS[chat.text_size] || DEFAULT_TEXT_SIZE);
  const face = (chat.typeface || "").trim();
  const root = document.documentElement;
  const boundedPixels = Math.min(32, Math.max(9, pixels));
  root.style.setProperty("--chat-size", `${boundedPixels}px`);
  root.dataset.chatListWrap = String(boundedPixels >= 28);
  root.style.setProperty("--chat-ink", TEXT_COLORS[chat.text_color] || TEXT_COLORS.default);
  // An unset typeface is not a broken one: it falls back to the product's own
  // sans, which is what every release before rendered.
  if (face) root.style.setProperty("--chat-face", `"${face}", var(--sans)`);
  else root.style.removeProperty("--chat-face");
}

subscribe((_state, event) => {
  if (event.type === "selection.changed" || event.type === "snapshot") bindComposerDraft(selectedID());
  if (event.type === "selection.changed") {
    cancelMessageSearch();
    if (mounted && renderTimer) { clearTimeout(renderTimer); renderTimer = 0; }
    if (mounted && !frame) frame = requestAnimationFrame(renderNow);
    return;
  }
	if (event.type === "attachment.ocr_progress" && chatState.activeUpload?.id === event.data?.upload_id) {
		chatState.activeUpload.page = event.data.page; chatState.activeUpload.total = event.data.total;
	}
  if (event.type === "snapshot") {
    applyReadingSettings();
    const open = newestOpenSessions();
    // a link that names a chat opens THAT chat, closed or open. The
    // `!closed` test sent the user to whatever chat happened to be
    // selected — five of five ids in the probe — and nine of his ten
    // retained chats are closed, so it was his whole history.
    if (requested && store.sessions[requested]) { askedFor = requested; changeBound(requested); requested = ""; }
    else if (store.selection.agent_id === "agent_b" && (!store.sessions[selectedID()] || store.sessions[selectedID()].closed)) changeBound(open[0]?.id || "");
  }
  if (event.type === "config.changed") applyReadingSettings();
	cacheQueuedDraft(store.sessions[selectedID()]);
  // The sweep below exists for a selection that went stale on its own. A chat
  // the operator asked for by name is not stale, so it is left in front of him
  // until he chooses another.
  // `askedFor` is not cleared when the selection moves: the selection is
  // applied through the bus and does not always equal the id on the very
  // snapshot that set it, and clearing it there is what made the first attempt
  // at this bounce straight back off the closed chat.
  if (!askedFor && store.selection.agent_id === "agent_b" && store.sessions[selectedID()]?.closed) changeBound(newestOpenSessions()[0]?.id || "");
  // item 3df: his message sent from the phone is his sending too (request_id marks it)
  if (event.type === "projection.patch" && event.data.session_id === selectedID() &&
      event.data.operations.some(({ op, path, value }) => op === "append" && path === "/chat" && value?.type === "user" && value.request_id)) {
    followNewest();
    const session = store.sessions[selectedID()];
    if (!showsLatest(session)) void loadSessionHistory(session.id, false);
  }
  if (event.session_id && selectedID() && event.session_id !== selectedID()) return;
  schedule();
});

let firstChatPaintReported = false;
function renderNow() {
  if (!mounted) return;
  if (frame) { cancelAnimationFrame(frame); frame = 0; }
  if (renderTimer) { clearTimeout(renderTimer); renderTimer = 0; }
  lastRender = performance.now();
  render();
}

function cancelMessageSearch() {
  messageSearch?.abort();
  messageSearch = null;
  clearTimeout(searchHighlightTimer);
  highlightedSearchMessage?.removeAttribute("data-search-hit");
  highlightedSearchMessage = null;
}

export async function showSearchMessage(sessionID, entryKey) {
  cancelMessageSearch();
  const operation = new AbortController();
  messageSearch = operation;
  try {
    const loaded = await loadHistoryEntry(sessionID, entryKey, operation.signal);
    if (operation.signal.aborted || selectedID() !== sessionID) return;
    renderNow();
    const row = loaded && log.querySelector(`[data-entry-key="${CSS.escape(entryKey)}"]`);
    if (!row) throw new Error("Message is no longer in chat history");
    holdReadingPosition(row);
    row.setAttribute("data-search-hit", "");
    if (!row.hasAttribute("tabindex")) row.tabIndex = -1;
    row.focus({ preventScroll: true });
    scrollTranscript(row.getBoundingClientRect().top - log.getBoundingClientRect().top - Math.min(32, log.clientHeight / 4));
    syncJumpAfterLayout();
    highlightedSearchMessage = row;
    searchHighlightTimer = setTimeout(() => {
      row.removeAttribute("data-search-hit");
      highlightedSearchMessage = null;
    }, 2600);
  } catch {
    if (operation.signal.aborted || selectedID() !== sessionID) return;
    chatState.localNotice = "Could not open the matching message. Try searching again.";
    chatState.localAlarm = true;
    if (!store.sessions[sessionID]?.chat?.length) await loadSessionHistory(sessionID).catch(() => {});
    renderNow();
  } finally {
    if (messageSearch === operation) messageSearch = null;
  }
}

// item 3bp: behind Settings the chat is covered; patches only mark it, and it renders once
// when Settings closes (measured: 2.0-2.5 s of a 10 s Settings walk went to this render)
let renderedCovered = false;
const covered = () => document.body.classList.contains("settings-open");
new MutationObserver(() => { if (renderedCovered && !covered()) { renderedCovered = false; schedule(); } })
  .observe(document.body, { attributes: true, attributeFilter: ["class"] });

export function schedule() {
  if (!mounted) return;
  if (covered()) { renderedCovered = true; return; }
  if (frame || renderTimer) return;
  const delay = Math.max(0, renderIntervalMS - (performance.now() - lastRender));
  renderTimer = setTimeout(() => {
    renderTimer = 0;
    frame = requestAnimationFrame(() => {
      frame = 0;
      lastRender = performance.now();
      render();
    });
  }, delay);
}

export function render() {
  if (!mounted) return;
  const session = store.sessions[selectedID()];
  if ((session?.id || "") !== readingSession) {
    if (readingSession && !pendingReadingPosition) {
      readingPositions.delete(readingSession);
      if (!chatState.follow || chatState.readingDetail) {
        const top = log.getBoundingClientRect().top;
        const row = [...log.children].find((child) => child.dataset.entryKey && child.getBoundingClientRect().bottom > top);
        readingPositions.set(readingSession, { scroll: log.scrollTop, key: row?.dataset.entryKey, offset: row?.getBoundingClientRect().top - top });
        if (readingPositions.size > 64) readingPositions.delete(readingPositions.keys().next().value);
      }
    }
    readingSession = session?.id || "";
    chatState.withdrawnDraft = session ? readWithdrawnDraft(session.id) : null;
    restoring?.abort();
    restoring = null;
    pendingReadingPosition = readingPositions.get(readingSession) || (readingSession && savedReadingPosition(readingSession));
    chatState.readingDetail = false;
    chatState.readingAnchor = null;
    chatState.follow = !pendingReadingPosition;
  }
  // item 38j: not following, the row in the middle of what he sees stays where it is when rows
  // arrive above it (the browser anchors to a node at the top, which may be above them)
  const anchor = chatState.readingAnchor || (!chatState.follow && !pointerHeld && !pendingReadingPosition ? rowInView() : null);
  const before = anchor && log.contains(anchor) ? anchor.getBoundingClientRect().top : null;
	reconcileQueuedDraft(session);
  renderBudget(session);
  renderLog(session);
  renderComposer(session);
  if (pendingReadingPosition && session?.chat?.length) {
    const { scroll, key, offset } = pendingReadingPosition;
    const row = key && log.querySelector(`[data-entry-key="${CSS.escape(key)}"]`);
    if (key && !row && session.history_start && !restoring) {
      const controller = restoring = new AbortController();
      void loadHistoryEntry(session.id, key, controller.signal).catch(error => {
        if (!controller.signal.aborted) chatState.localNotice = "Could not restore reading position: " + error.message;
      }).finally(() => { if (!controller.signal.aborted) render(); });
      return;
    }
    pendingReadingPosition = null;
    if (row) scrollTranscript(row.getBoundingClientRect().top - log.getBoundingClientRect().top - offset);
    else log.scrollTop = scroll;
  }
  if (before !== null && log.contains(anchor)) scrollTranscript(anchor.getBoundingClientRect().top - before);
  else if (anchor === chatState.readingAnchor) chatState.readingAnchor = null;
  syncJumpAfterLayout();
  fillEarlier(session);
  if (!firstChatPaintReported && Array.isArray(session?.chat)) {
    firstChatPaintReported = true;
    requestAnimationFrame(() => requestAnimationFrame(() => {
      void api("/api/page-health", { first_chat_paint_ms: Math.round(performance.now()) }).catch(() => {});
    }));
  }
  chatShown(session, api);
  navigationSurfaceReady("chat", store);
}

// item 38a: there is no button for earlier rows, so while the loaded rows do not fill the
// transcript (it cannot scroll to its top), they load on their own; never so many that the
// window would drop the newest rows
let fillStopped = "";
function fillEarlier(session) {
  const begin = Number(session?.history_start || 0), loaded = session?.chat?.length || 0;
  if (!begin || loadingEarlier || messageSearch || !showsLatest(session) || fillStopped === `${session.id}:${begin}` ||
      loaded + Math.min(begin, 50) > historyWindowEntries || // 50: the server's page of earlier rows
      log.scrollHeight > log.clientHeight + 1) return;
  loadingEarlier = true;
  void loadSessionHistory(session.id, true).then((count) => { if (!count) fillStopped = `${session.id}:${begin}`; },
    () => { fillStopped = `${session.id}:${begin}`; }).finally(() => { loadingEarlier = false; });
}

function reconcileQueuedDraft(session) {
  for (const [key, operation] of withdrawing) {
    if (operation.confirmed && !store.sessions[operation.sessionID]?.queued_message_ids?.includes(operation.messageID)) withdrawing.delete(key);
  }
	if (!session) return;
	cacheQueuedDraft(session);
	const ids = Array.isArray(session.queued_message_ids) ? session.queued_message_ids : [];
	if (ids.length) {
		if (session.run?.status === "idle" && session.run?.last_stop_reason !== "model_unreachable" && !session.model_unreachable && !returningQueues.has(session.id)) {
			returningQueues.add(session.id);
			void api("/api/stop", { session_id: session.id, queued_only: true }).finally(() => returningQueues.delete(session.id));
		}
		return;
	}
	const messages = queuedDrafts.get(session.id);
	if (!messages?.length) return;
	if (session.run?.status === "stopping" || session.run?.status === "idle") {
		// a message still in the chat was delivered to the next run, which has not said so yet
		const kept = new Set((session.chat || []).map((entry) => entry.key));
		const back = messages.filter((message) => !kept.has(`message:${message.id}`));
		const returned = back.map((message) => message.text).filter(Boolean).join("\n");
		if (selectedID() === session.id && returned) input.value = [returned, input.value].filter(Boolean).join("\n");
		const attachments = back.flatMap((message) => message.attachments || []);
		if (selectedID() === session.id && attachments.length) {
			chatState.queuedAttachments = [...attachments, ...chatState.queuedAttachments.filter((candidate) => !attachments.some((item) => item.path.toLowerCase() === candidate.path.toLowerCase()))];
			attachmentQueues.set(session.id, chatState.queuedAttachments);
		}
		queuedDrafts.delete(session.id);
	} else if (session.run?.status === "running") queuedDrafts.delete(session.id);
}

function cacheQueuedDraft(session) {
	if (!session) return;
	const ids = Array.isArray(session.queued_message_ids) ? session.queued_message_ids : [];
	if (!ids.length) return;
	const byID = new Map((session.chat || []).filter((entry) => entry.type === "user").map((entry) => [String(entry.key || "").replace(/^message:/, ""), entry]));
	const messages = ids.filter(id => !withdrawing.has(`${session.id}:${id}`)).map(id => {
		const entry = byID.get(id);
		return entry && { id, text: entry.text || "", attachments: entry.attachments || [] };
	}).filter(Boolean);
	if (messages.length) queuedDrafts.set(session.id, messages);
}

export function mountChat(shellController) {
  chatState.shell = shellController;
  mounted = true;
  void loadMicAvailability();
  schedule();
  clockTimer = setInterval(() => { if (isRunning(store.sessions[selectedID()])) schedule(); }, 1000);
}

export function unmountChat() {
  mounted = false;
  speech.stop();
  if (frame) cancelAnimationFrame(frame);
  if (renderTimer) clearTimeout(renderTimer);
  frame = 0;
  renderTimer = 0;
  if (clockTimer) clearInterval(clockTimer);
  clockTimer = 0;
  dragDepth = 0;
  document.body.classList.remove("drop-target");
}

// THE PANE MAY ONLY FALL BACK TO A CHAT THE STRIP WOULD SHOW.
//
// This is the user's sighting, found against a copy of his own restored journal
// set: of his 34 chats, 33 are closed and the one that is not is s23, role `c` — a
// filtered `closed`, so with every chat of his own closed the window bound to the
// an old chat still in the window."
//
// One rule, in one place: open, and something the strip would draw. In replay there
// is no such distinction to preserve — there is only what was replayed — which is
// the established rule and is kept.
function newestOpenSessions() {
  return openSessions(store.sessions)
    .sort((left, right) => Date.parse(right.created_at || 0) - Date.parse(left.created_at || 0));
}

let budgetShown = null;
function renderBudget(session) {
  const value = session?.budget || {};
  const used = value.used_measured || value.used_est || 0;
  const health = !isRunning(session) && store.connection_health?.[session?.connection_id];
  const effectiveWindow = Number(health?.effective_window || 0);
  const reserve = Number((effectiveWindow > 0 ? health.output_reserve : value.reserve) || 0);
  const ceiling = effectiveWindow > 0 ? Math.max(0, effectiveWindow - reserve) : value.ceiling || 0;
  const total = effectiveWindow || Number(value.n_ctx || 0) || ceiling + reserve;
  const reserved = total > 0 ? Math.min(1, Math.max(0, reserve / total)) : 0;
  const ratio = ceiling ? used / ceiling : 0;
  // item 34c: the edge eases only on a real change in the same chat — forward
  // when usage grows, back (with a brief soft endpoint) on a confirmed
  // compaction. First paint, a switch, or a new limit or estimate alone jump
  // straight to the value. Rapid updates retarget the same transition.
  const compactions = Number(session?.compaction_count || 0);
  const previous = budgetShown;
  const motion = !previous || previous.id !== session?.id ? "" : used > previous.used && ceiling === previous.ceiling ? "grow"
    : used < previous.used && compactions > previous.compactions ? "compact" : "";
  budgetShown = { id: session?.id, used, ceiling, compactions };
  const state = ratio > 1 ? "over" : ratio > 0.85 ? "warn" : "";
  const compacting = liveActivityLook(session) === "compacting";
  setAttribute(budget, "class", ["chat-budget", state, ratio > 0 && "has-usage", motion && "easing", motion, compacting && "compacting"].filter(Boolean).join(" "));
  const width = `${Math.min(1, ratio) * (1 - reserved) * 100}%`;
  const stripe = `${reserved * 100}%`;
  const fill = budget.querySelector(".chat-budget-fill");
  if (fill.style.width !== width) fill.style.width = width;
  if (budget.style.getPropertyValue("--context-reserve") !== stripe) budget.style.setProperty("--context-reserve", stripe);
  if (motion === "compact") fill.addEventListener("transitionend", () => budget.classList.remove("compact"), { once: true });
  setText(budget.querySelector(".chat-budget-tip"), `${value.estimated ? "estimated · " : ""}${format(used)} / ${format(ceiling)}`);
}

export function showsLatest(session) {
  return !session || Number(session.history_end || session.history_total || 0) >= Number(session.history_total || 0);
}

// item 36h: a scaled window leaves sub-pixel and rounding gaps at the end; two pixels covers
// them and is far short of the smallest scroll he can make (a wheel notch, an arrow key)
function atLatestBottom() {
  return showsLatest(store.sessions[selectedID()]) && log.scrollHeight - log.clientHeight - log.scrollTop <= 2;
}

function rowInView() {
  const box = log.getBoundingClientRect();
  const hit = box.height > 0 && document.elementFromPoint(box.left + box.width / 3, box.top + box.height / 2);
  return hit && log.contains(hit) ? hit.closest(".chat-work-row, .chat-entry") : null;
}

export function holdReadingPosition(anchor) {
  chatState.follow = false;
  chatState.readingDetail = true;
  chatState.readingAnchor = anchor;
}

// item 36h: opening a step holds his place (item 2zg: the row he opened stays still while rows
// arrive). If he was following when he opened it, folding what he opened gives following back —
// only his own scroll lets go of the newest row for good.
let resumeFollow = false;
const heldOpen = new Set();
function holdOrResume(anchor) {
  const folding = anchor.getAttribute("aria-expanded") === "true" || anchor.tagName === "SUMMARY" && anchor.parentElement?.open;
  if (folding) {
    heldOpen.delete(anchor);
    if (resumeFollow && ![...heldOpen].some((node) => node.isConnected && (node.getAttribute("aria-expanded") === "true" || node.parentElement?.open))) {
      heldOpen.clear();
      resumeFollow = false;
      chatState.readingDetail = false;
      chatState.readingAnchor = null;
      chatState.follow = true;
      return;
    }
  } else {
    if (!chatState.readingDetail) resumeFollow = chatState.follow;
    if (resumeFollow && heldOpen.size < 64) heldOpen.add(anchor);
  }
  holdReadingPosition(anchor);
}

export function scrollTranscript(delta) {
  if (Math.abs(delta) <= 0.5) return;
  const scale = log.getBoundingClientRect().height / log.offsetHeight || 1;
  log.scrollTop += delta / scale;
}

// One state, changed only by him (item 30b): following keeps the newest content in
// view and shows no arrow; not following never moves the transcript and shows it.
export function syncJumpAfterLayout() {
  const pinned = () => { if (showsLatest(store.sessions[selectedID()]) && chatState.follow && !chatState.readingDetail && !pointerHeld) { log.scrollTop = log.scrollHeight; lastScrollTop = log.scrollTop; } };
  pinned();
  setProperty(jumpButton, "hidden", chatState.follow);
  if (jumpFrame) return;
  jumpFrame = requestAnimationFrame(() => { jumpFrame = 0; pinned(); });
}

// item 36h: the transcript's box and what is inside it — a row that grows after it was placed
// (a detail, a table, an image, a font) with no render of the app's after it
const layoutObserver = new ResizeObserver(syncJumpAfterLayout);
layoutObserver.observe(log);
new MutationObserver((records) => {
  for (const record of records) {
    for (const node of record.addedNodes) if (node.nodeType === 1) layoutObserver.observe(node);
    for (const node of record.removedNodes) if (node.nodeType === 1) layoutObserver.unobserve(node);
  }
}).observe(log, { childList: true });
try { for (const key of JSON.parse(localStorage.getItem("agentb.suppressedAdvice") || "[]").slice(-256)) suppressedAdvice.add(key); } catch {}
restoreWithdrawn.type = "button";
restoreWithdrawn.className = "chat-retry";
restoreWithdrawn.textContent = "Restore removed message";
restoreWithdrawn.onclick = () => {
  if (!chatState.withdrawnDraft) return;
  const sessionID = selectedID();
  restoreComposerDraft(sessionID, chatState.withdrawnDraft);
  chatState.withdrawnDraft = null;
  sessionStorage.removeItem(withdrawnDraftKey(sessionID));
  resize();
  render();
};

if (mic) {
  mic.onclick = () => {
    if (micState.listening) stopDictation();
    else startDictation();
  };
}

send.onclick = () => {
  const session = store.sessions[selectedID()];
  // While a run is live this control is Stop; idle, it sends. 2fg hold
  // rules are untouched: a message typed during a run still queues behind it.
  if (send.dataset.mode === "stop") return void stopRun();
  void submit();
};

async function stopRun() {
  const session = store.sessions[selectedID()];
  if (!session || store.replay) return;
  try {
    const { draft } = await api("/api/stop", { session_id: session.id });
    if (!draft) return;
    restoreComposerDraft(session.id, draft);
    schedule();
  } catch (error) { chatState.localNotice = error.message; chatState.localAlarm = true; renderComposer(store.sessions[selectedID()]); }
}
retryModel.onclick = async () => {
  const session = store.sessions[selectedID()];
  if (!session || store.replay) return;
  try {
    const result = await api(`/api/connections/${encodeURIComponent(session.connection_id || session.b_connection)}/probe`, {});
    if (result.status === "passed") {
      reduce({ type: "snapshot", data: await api(`/api/state?session=${encodeURIComponent(session.id)}`, undefined, "GET") });
    }
    render();
  }
  catch {}
};
// item 36f: a file is attached by dropping it on the page or pasting it into the message box
document.body.addEventListener("dragenter", (event) => {
  if (mounted && !store.replay && event.dataTransfer?.types?.includes("Files")) {
    event.preventDefault();
    dragDepth++;
    document.body.classList.add("drop-target");
  }
});
document.body.addEventListener("dragover", (event) => {
  if (mounted && !store.replay && event.dataTransfer?.types?.includes("Files")) event.preventDefault();
});
document.body.addEventListener("dragleave", () => {
  dragDepth = Math.max(0, dragDepth - 1);
  if (!dragDepth) document.body.classList.remove("drop-target");
});
document.body.addEventListener("drop", (event) => {
  dragDepth = 0;
  document.body.classList.remove("drop-target");
  if (mounted && !store.replay && event.dataTransfer?.files?.length) {
    event.preventDefault();
    void queueFiles([...event.dataTransfer.files]);
  }
});
chatState.composerSize = installComposerResize({ handle: resizeHandle, composer, input, log });
chatState.composerSize?.setStart(document.body.classList.contains("chat-start"));

input.addEventListener("paste", (event) => {
  const files = [...(event.clipboardData?.files || [])];
  if (files.length) {
    event.preventDefault();
    void queueFiles(files);
  }
});
input.addEventListener("keydown", (event) => {
  if (event.key === "Enter" && !event.shiftKey) {
    event.preventDefault();
    submit();
  } else if (event.key === "Escape") {
    input.value = "";
    saveComposerDraft();
    resize();
  }
});
log.addEventListener("click", (event) => {
  const anchor = event.target.closest(".chat-work-row, .thinking-line, #chat-notice[aria-expanded]");
  if (anchor) holdOrResume(anchor);
}, true);
// A scroll is his when his wheel, touch, keys or a held pointer (the scrollbar) caused
// it; one a row, a notice or a redraw caused changes nothing (item 30b).
// item 389: the way his last input went, -1 up, 1 down, 0 where only the scroll can say (a touch,
// the scrollbar); a scroll up never gives following back, however near the end it stops
let inputWay = 0;
const scrollInput = (way = 0) => {
  chatState.readingDetail = false;
  chatState.readingAnchor = null;
  resumeFollow = false;
  heldOpen.clear();
  inputWay = way;
  chatState.scrollInputUntil = performance.now() + 400;
};
for (const type of ["wheel", "touchmove"]) log.addEventListener(type, (event) => {
  if (event.ctrlKey) return;
  scrollInput(type === "wheel" ? Math.sign(event.deltaY) : 0);
  if (event.deltaY < 0 && log.scrollHeight - log.clientHeight > 1) {
    chatState.follow = false;
    setProperty(jumpButton, "hidden", false);
  }
  if (event.deltaY > 0 || event.deltaY < 0 && log.scrollHeight <= log.clientHeight + 1) pageHistory(Math.sign(event.deltaY));
  // A downward wheel at the end can resume follow without producing a scroll event.
  if (event.deltaY > 0 && atLatestBottom()) {
    chatState.follow = true;
    setProperty(jumpButton, "hidden", true);
  }
}, { passive: true });
log.addEventListener("keydown", (event) => {
  if (!["ArrowDown", "ArrowUp", "PageDown", "PageUp", "Home", "End", " "].includes(event.key) ||
      event.target.closest("button, a, input, summary")) return;
  const up = ["ArrowUp", "PageUp", "Home"].includes(event.key) || event.key === " " && event.shiftKey;
  scrollInput(up ? -1 : 1);
  // item 389: a key up lets go at once, as a wheel up does, before its smooth scroll's first frame
  if (up) {
    chatState.follow = false;
    setProperty(jumpButton, "hidden", false);
  }
});
log.addEventListener("pointerdown", (event) => { if (event.target === log) pointerHeld = true; });
window.addEventListener("pointerup", () => { if (pointerHeld) { pointerHeld = false; scrollInput(); } });
log.addEventListener("scroll", () => {
  const manual = pointerHeld || performance.now() < chatState.scrollInputUntil;
  const moved = log.scrollTop - lastScrollTop;
  lastScrollTop = log.scrollTop;
  if (manual) {
    if (pointerHeld) scrollInput();
    const way = inputWay || Math.sign(Math.trunc(moved * 2));
    chatState.follow = !chatState.readingDetail && atLatestBottom() && way >= 0 && (chatState.follow || way > 0);
    setProperty(jumpButton, "hidden", chatState.follow);
  }
  if (manual) queueReadingPosition();
  if (manual) pageHistory(inputWay || Math.sign(moved));
});
function pageHistory(way) {
  const session = store.sessions[selectedID()];
  if (!session || messageSearch || loadingEarlier) return;
  const earlier = way < 0 && log.scrollTop <= 24 && Number(session.history_start || 0) > 0;
  const newer = way > 0 && !showsLatest(session) && log.scrollHeight - log.clientHeight - log.scrollTop <= 24;
  if (!earlier && !newer) return;
  loadingEarlier = true;
  // Keep the visible row anchored across either edge of the bounded history window.
  chatState.readingAnchor = rowInView();
  chatState.follow = false;
  void loadSessionHistory(session.id, earlier, { newer }).finally(() => { loadingEarlier = false; });
}
document.addEventListener("keydown", (event) => {
  if (!mounted) return;
  if (event.ctrlKey && event.key === ".") {
    event.preventDefault();
    document.getElementById("shell-stop")?.click();
  } else if (event.key === "/" && !/INPUT|TEXTAREA|SELECT/.test(document.activeElement?.tagName || "")) {
    event.preventDefault();
    input.focus();
  }
});

// the composer's height is the dragged one now, so there is nothing
// for this to step through.
export function resize() {}
function busy(session) {
  return !!session && ["running", "queued", "paused", "stopping"].includes(session.run?.status);
}
export function grantLabel(value) {
  try { const url = new URL(String(value)); if (url.protocol === "https:") return url.host; } catch {}
  return String(value || "").trim();
}
export function delegateKey(args) {
  return String(args?.task || "").trim().split(/\s+/).slice(0, 8).join(" ");
}
export function delegateDetail(args, delegated) {
  const transcript = Array.isArray(delegated.transcript) ? delegated.transcript.map((message) => {
    const parts = [`${message.role || "message"}${message.name ? ` ${message.name}` : ""}`];
    if (message.reasoning) parts.push(`thought\n${message.reasoning}`);
    if (message.tool_calls?.length) parts.push(`calls\n${JSON.stringify(message.tool_calls, null, 2)}`);
    if (message.content) parts.push(String(message.content));
    return parts.join("\n");
  }).join("\n\n") : "";
  // 2rt check 13: the settled outcome and what the helper checked through its tools
  const checks = Array.isArray(delegated.checks) ? delegated.checks.map((check) => `${check.tool} ${check.target || ""} (${check.ok ? "ok" : "failed"})`.replace(/\s+\(/, " (")) : [];
  const outcome = [delegated.outcome ? `outcome: ${delegated.outcome}${delegated.reason ? ` — ${delegated.reason}` : ""}` : "", delegated.ref ? `helper: ${delegated.ref}` : "", checks.length ? `checked: ${checks.join("; ")}${delegated.more_checks ? `; and ${delegated.more_checks} more` : ""}` : "", delegated.connection ? `connection: ${delegated.connection}` : "", delegated.applied?.length ? `applied: ${delegated.applied.join(", ")}` : "", delegated.collided?.length ? `collided: ${delegated.collided.join(", ")}` : "", delegated.scratch ? `helper versions: ${delegated.scratch}` : ""].filter(Boolean).join("\n");
  return `arguments\n${JSON.stringify(args, null, 2)}${outcome ? `\n\nresult\n${outcome}` : ""}\n\nchild transcript\n${transcript}\n\nsummary\n${delegated.summary || ""}`;
}
export function capResult(value) {
  const lines = String(value || "").split("\n");
  return lines.length <= 200 ? lines.join("\n") : [...lines.slice(0, 199), "[… open in timeline for the rest]"].join("\n");
}
export function format(value) {
  return Number(value || 0).toLocaleString("en-US");
}
export function formatArgumentBytes(value) {
  const bytes = Math.max(0, Number(value || 0));
  return bytes < 1000 ? `${bytes} B` : `${(bytes / 1000).toFixed(bytes < 10000 ? 1 : 0)} kB`;
}
