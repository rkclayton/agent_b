import { installComposerResize } from "./composer-resize.js";
import { api, ignoreStatus, historyWindowEntries, loadHistoryEntry, loadSessionHistory, reduce, setSelection, store, subscribe, subscribeBeforePatch } from "./bus.js";
import { renderMarkdown } from "./markdown.js";
import { createTimerIcon } from "./chat-schedules.js";
import { changeDetail, changedFiles, partialComparison, partialNoteMemory, renderFileChanges } from "./file-changes.js";
import { createSourceCards, recordCitationSource } from "./chat-citations.js";
import { createResponseActions, speech, spokenAnswer } from "./response-actions.js";
import { openFeedback } from "./feedback.js";
import { answerDownloads } from "./answer-downloads.js";
import { createVisualization } from "./visualization.js";
import { setWaitProgress, waitElement } from "./wait.js";
import { operatorLogEntry } from "./operator-log.js";
import { createThinkingRenderer } from "./reasoning.js";
import { formatDuration, formatEndedRunTime } from "./duration.js";
import { compactionFilesSummary } from "./compaction-row.js";
import { createAttachmentBubble, createDeliveredFile, createFileChip, deliveredSVGURL, fileURL, filesFromResponse, probeFile } from "./deliverables.js";
import { createApprovalCard } from "./approval.js";
import { callServiceKey, callServiceStatus } from "./call-service-display.js";
import { attachmentChipFile, attachmentMetadata, uploadAttachment } from "./attachment-upload.js";
import { attachmentReadability } from "./attachment-readability.js";
import { agentAuthor, chatName, isRunning, isUnstartedChat, openSessions } from "./chat-lifecycle.js";
import { renderSendStop } from "./stop-state.js";
import { activeRunMS, runTimeHover } from "./run-summary.js";
import { toolTooltip, tooltipText, unlessRepeated } from "./step-tooltip.js";
import { commandOutcomeLabel, commandRowLabel, commandRowLive, commandRowTime, itemFailed, newestRows, workRows } from "./chat-response-groups.js";
import { classifyResponseBlocks, concreteToolLabel, finishedWorkSentence, hasVisibleChatContent, lastActivityLabel, repeatedWorkRows, responseBlocks, responseStepOutcome, responseSummary, responseSummarySentence, shortToolTarget } from "./chat-response-groups.js";
import { navigationSurfaceReady } from "./navigation-telemetry.js";
import { artifactAction } from "./artifact-action.js";
import { mountFolderChoices } from "./repositories.js";
import { firstResponseElapsed, formatClock, liveActivityLook, liveActivityText, runningHelpers, showsStreamCaret, settledTokens, streamingAnswerText } from "./chat-activity.js";
import { createAgentRobot, syncHelperRobots, updateAgentRobot } from "./agent-robot.js";
import { welcomeFor } from "./welcome-lines.js";
import { installTranscriptCopy, responseTranscriptRecord, setTranscriptCopyRecord } from "./transcript-copy.js";

const microsoftServiceNames = new Map([
  ["https://graph.microsoft.com:443", "Microsoft Graph"],
  ["https://management.azure.com:443", "Azure management"],
  ["https://outlook.office365.com:443", "Exchange Online"],
]);

const budget = document.getElementById("chat-budget");
const log = document.getElementById("chat-log");
const input = document.getElementById("chat-task");
const statusLine = document.getElementById("chat-status-line");
const resizeHandle = document.getElementById("chat-resize-handle");
// the composer's size controller (item 343): set once the composer is wired, read by renderComposer.
let composerSize = null;
// the chat the page last showed, so a switch can stop speech (item 343).
let speechChat = "";
let speechRun = "";
// typing in the composer stops any answer being spoken, sent or not (item 343).
input?.addEventListener("input", () => speech.stop());
window.addEventListener("pagehide", () => speech.stop());
const send = document.getElementById("chat-send");
const notice = document.getElementById("chat-notice");
const pendingApproval = document.getElementById("chat-pending-approval");
const narrowWorkHead = matchMedia("(max-width: 360px)");
narrowWorkHead.addEventListener("change", schedule);
const composer = document.querySelector(".chat-composer");
const folderChoices = mountFolderChoices(composer,{newChat:folder=>shell?.newChat(folder),refreshChats:()=>shell?.refreshChats()});
const pendingFiles = document.getElementById("chat-attachments");
// send and stop are one control, so there is one element for both.
const mic = document.getElementById("chat-mic");
const retryModel = document.getElementById("chat-retry-model");
let requested = new URLSearchParams(location.search).get("session");
// the chat the operator asked for by name, so the stale-selection
// sweep never takes him off a closed chat he opened deliberately.
let askedFor = "";
const selectedID = () => store.selection.session_id;
// copying the transcript marks the kind of each entry. Installed
// once, on the document, and inert unless the selection is in the transcript.
installTranscriptCopy(log);
const expanded = new Set();
let follow = true;
// item 389: where the transcript was at its last scroll event or the app's own pin to the end, and
// whether he holds the scrollbar, when nothing pins it
let lastScrollTop = 0, pointerHeld = false, loadingEarlier = false;
let readingDetail = false;
let readingAnchor = null;
let jumpFrame = 0;
let readingSession = "";
const readingPositions = new Map();
let pendingReadingPosition = null;
let messageSearch = null;
let highlightedSearchMessage = null;
let searchHighlightTimer = 0;
let localNotice = "";
let localAlarm = false;
let frame = 0;
let renderTimer = 0;
let clockTimer = 0;
let attachmentsBusy = 0;
let activeUpload = null;
const cancelledUploads = new Set();
let dragDepth = 0;
let queuedAttachments = [];
const attachmentQueues = new Map();
const withdrawing = new Map();
let withdrawnDraft = null;
let lastRender = 0;
let mounted = false;
let shell = null;
const renderIntervalMS = 50;
const thinkingRenderer = createThinkingRenderer({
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
const entryViews = new Map();
const fileStates = new Map();
const fileViews = new Map();
const toolViews = new Map();
// item 36c: each chat's memory of where its incomplete-comparison line was drawn; 64 chats at most
const partialNotes = new Map();
function partialNoteFor(sessionID) {
  if (!partialNotes.has(sessionID)) {
    partialNotes.set(sessionID, partialNoteMemory());
    if (partialNotes.size > 64) partialNotes.delete(partialNotes.keys().next().value);
  }
  return partialNotes.get(sessionID);
}
const composerFileViews = new Map();
const composerApprovalViews = new Map();
let composerWait = null;
let composerRobot = null, composerHelpers = null;
let composerText = null;
let activeWorkRendered = false;
const queuedDrafts = new Map();
const returningQueues = new Set();
let mirrorTakeButton = null;
let usedEntryViews = new Set();
let usedFileViews = new Set();
let usedToolViews = new Set();
subscribeBeforePatch((state, event) => cacheQueuedDraft(state.sessions[event.data?.session_id]));
const jumpButton = document.getElementById("chat-jump");
jumpButton.onclick = () => {
  readingDetail = false;
  follow = true;
  scrollInputUntil = 0; // item 389: its own scroll to the end is not his scroll up
  readingAnchor = null;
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
  if (event.type === "selection.changed") {
    cancelMessageSearch();
    if (mounted && renderTimer) { clearTimeout(renderTimer); renderTimer = 0; }
    if (mounted && !frame) frame = requestAnimationFrame(renderNow);
    return;
  }
	if (event.type === "attachment.ocr_progress" && activeUpload?.id === event.data?.upload_id) {
		activeUpload.page = event.data.page; activeUpload.total = event.data.total;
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
    localNotice = "Could not open the matching message. Try searching again.";
    localAlarm = true;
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

function schedule() {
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

function render() {
  if (!mounted) return;
  const session = store.sessions[selectedID()];
  if ((session?.id || "") !== readingSession) {
    if (readingSession && !pendingReadingPosition) {
      readingPositions.delete(readingSession);
      if (!follow || readingDetail) {
        const top = log.getBoundingClientRect().top;
        const row = [...log.children].find((child) => child.dataset.entryKey && child.getBoundingClientRect().bottom > top);
        readingPositions.set(readingSession, { scroll: log.scrollTop, key: row?.dataset.entryKey, offset: row?.getBoundingClientRect().top - top });
        if (readingPositions.size > 64) readingPositions.delete(readingPositions.keys().next().value);
      }
    }
    readingSession = session?.id || "";
    withdrawnDraft = session ? readWithdrawnDraft(session.id) : null;
    pendingReadingPosition = readingPositions.get(readingSession) || null;
    readingDetail = false;
    readingAnchor = null;
    follow = !pendingReadingPosition;
  }
  // item 38j: not following, the row in the middle of what he sees stays where it is when rows
  // arrive above it (the browser anchors to a node at the top, which may be above them)
  const anchor = readingAnchor || (!follow && !pointerHeld && !pendingReadingPosition ? rowInView() : null);
  const before = anchor && log.contains(anchor) ? anchor.getBoundingClientRect().top : null;
	reconcileQueuedDraft(session);
  renderBudget(session);
  renderLog(session);
  renderComposer(session);
  if (pendingReadingPosition && session?.chat?.length) {
    const { scroll, key, offset } = pendingReadingPosition;
    pendingReadingPosition = null;
    const row = key && log.querySelector(`[data-entry-key="${CSS.escape(key)}"]`);
    if (row) scrollTranscript(row.getBoundingClientRect().top - log.getBoundingClientRect().top - offset);
    else log.scrollTop = scroll;
  }
  if (before !== null && log.contains(anchor)) scrollTranscript(anchor.getBoundingClientRect().top - before);
  else if (anchor === readingAnchor) readingAnchor = null;
  syncJumpAfterLayout();
  fillEarlier(session);
  if (!firstChatPaintReported && Array.isArray(session?.chat)) {
    firstChatPaintReported = true;
    requestAnimationFrame(() => requestAnimationFrame(() => {
      void api("/api/page-health", { first_chat_paint_ms: Math.round(performance.now()) }).catch(() => {});
    }));
  }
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
			void api("/api/stop", { session_id: session.id }).finally(() => returningQueues.delete(session.id));
		}
		return;
	}
	const messages = queuedDrafts.get(session.id);
	if (!messages?.length) return;
	if (session.run?.status === "stopping" || session.run?.status === "idle") {
		const returned = messages.map((message) => message.text).filter(Boolean).join("\n");
		if (selectedID() === session.id && returned) input.value = [returned, input.value].filter(Boolean).join("\n");
		const attachments = messages.flatMap((message) => message.attachments || []);
		if (selectedID() === session.id && attachments.length) {
			queuedAttachments = [...attachments, ...queuedAttachments.filter((candidate) => !attachments.some((item) => item.path.toLowerCase() === candidate.path.toLowerCase()))];
			attachmentQueues.set(session.id, queuedAttachments);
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
  shell = shellController;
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
  const ceiling = health?.effective_window > 0 ? Math.max(0, health.effective_window - Number(health.output_reserve || 0)) : value.ceiling || 0;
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
  setAttribute(budget, "class", `chat-budget ${state} ${motion ? `easing ${motion}` : ""}`.replace(/\s+/g, " ").trim());
  const width = `${Math.min(100, ratio * 100)}%`;
  const fill = budget.querySelector(".chat-budget-fill");
  if (fill.style.width !== width) fill.style.width = width;
  if (motion === "compact") fill.addEventListener("transitionend", () => budget.classList.remove("compact"), { once: true });
  setText(budget.querySelector(".chat-budget-tip"), `${value.estimated ? "estimated · " : ""}${format(used)} / ${format(ceiling)}`);
}

function showsLatest(session) {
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

function holdReadingPosition(anchor) {
  follow = false;
  readingDetail = true;
  readingAnchor = anchor;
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
      readingDetail = false;
      readingAnchor = null;
      follow = true;
      return;
    }
  } else {
    if (!readingDetail) resumeFollow = follow;
    if (resumeFollow && heldOpen.size < 64) heldOpen.add(anchor);
  }
  holdReadingPosition(anchor);
}

function scrollTranscript(delta) {
  if (Math.abs(delta) <= 0.5) return;
  const scale = log.getBoundingClientRect().height / log.offsetHeight || 1;
  log.scrollTop += delta / scale;
}

// One state, changed only by him (item 30b): following keeps the newest content in
// view and shows no arrow; not following never moves the transcript and shows it.
function syncJumpAfterLayout() {
  const pinned = () => { if (showsLatest(store.sessions[selectedID()]) && follow && !readingDetail && !pointerHeld) { log.scrollTop = log.scrollHeight; lastScrollTop = log.scrollTop; } };
  pinned();
  setProperty(jumpButton, "hidden", follow);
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

function renderLog(session) {
  activeWorkRendered = false;
  thinkingRenderer.begin();
  usedEntryViews = new Set();
  usedFileViews = new Set();
  usedToolViews = new Set();
  // before the first snapshot nothing is known, so nothing is claimed.
  if (!store.loaded) {
    finishLogRender([]);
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
      const rebind = document.createElement("button");
      rebind.type = "button";
      rebind.textContent = `use ${replacement.label}`;
      rebind.onclick = async () => {
        try {
          const result = await api(`/api/sessions/${encodeURIComponent(session.id)}/rebind`, {});
          reduce({ type: "session.updated", data: result.session });
        } catch (error) {
          localNotice = error.message; localAlarm = true; renderComposer(session);
        }
      };
      empty.append(" ", rebind);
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

function showsChatWelcome(session) {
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
  if (statusLine && (!statusLine.hidden || isRunning(session) && !activeWorkRendered)) {
    const firstQueued = nodes.findIndex(node => node.classList.contains("chat-user-queued"));
    nodes.splice(firstQueued < 0 ? nodes.length : firstQueued, 0, statusLine);
  }
  reconcileChildren(log, nodes);
  thinkingRenderer.end();
  for (const [key, view] of entryViews) if (!usedEntryViews.has(key)) {
    view.actions?.node.dispose();
    entryViews.delete(key);
  }
  for (const [key, view] of fileViews) if (!usedFileViews.has(key)) {
    view.node.disposePreview?.();
    fileViews.delete(key);
    fileStates.delete(key);
  }
  for (const [key, view] of toolViews) {
    if (!usedToolViews.has(key)) {
      view.abort?.abort();
      toolViews.delete(key);
    }
  }
}

function reconcileChildren(parent, nodes) {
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

function changeBound(value) {
  const previous = selectedID();
  if (previous) attachmentQueues.set(previous, queuedAttachments);
  setSelection("agent_b", value);
  queuedAttachments = attachmentQueues.get(value) || [];
  try {
    const draft = sessionStorage.getItem(`agentb.draft.${value}`);
    if (draft !== null && !input.value) {
      sessionStorage.removeItem(`agentb.draft.${value}`);
      input.value = draft;
    }
  } catch { /* no draft */ }
}

// The projection names this field agent_role; read it in one place so the
// author of a c-role notice cannot go missing the way it did.
function entryRole(entry) { return entry?.agent_role || entry?.agentRole || "b"; }

function sizeRefusalNotice(event) {
  return event?.type === "run.stopped" && event.data?.reason === "model_error" &&
    String(event.data?.detail || "").includes("\nEstimated prompt ");
}

function malformedReplyStop(data) {
  return data?.reason === "malformed_turn" || data?.detail === "The model's tool call was cut off";
}

function groupResponses(entries, activeID) {
  const grouped = [];
  const byRun = new Map();
  let response = null;
  let boundary = "orphan";
  let userBoundary = boundary;
  const forRun = (id, role, continueAtBoundary = false) => {
    const previous = byRun.get(id);
    if (previous && (!continueAtBoundary || previous.boundary === boundary)) return previous;
    if (previous) previous.continued = true;
    const key = previous ? `${previous.rootKey}:${boundary}` : `response:run:${id}`;
    const run = previous?.run || { delivery: null };
    const sources = previous?.userBoundary === userBoundary ? previous.sources : new Map();
    const entry = { type: "response", key, rootKey: previous?.rootKey || key, boundary, userBoundary, agent_role: role, run_id: id, run, sources, items: [] };
    byRun.set(id, entry);
    grouped.push(entry);
    return entry;
  };
  for (const entry of entries) {
    if (entry?.type === "user" || entry?.type === "summary") {
      grouped.push(entry);
      boundary = entry.key || `${entry.type}:${grouped.length}`;
      if (entry.type === "user") userBoundary = boundary;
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
        if (data.reason === "done") continue;
      }
      grouped.push(entry);
      response = null;
      continue;
    }
    // A server-authored notice may carry only its words. At a response boundary
    // it is a transcript notice in its own right; between response steps it
    // stays with those steps and uses the same renderer there.
    if (entry.type === "notice" && !entry.event && entry.key?.startsWith("task-nudge:")) {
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
		if (entry.type === "notice" && (entry.event?.data?.auto_allowed || ["credential.needed", "project.instructions_loaded", "service.identity_unavailable", "run.stopped", "run.aborted"].includes(entry.event?.type))) {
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
function viewKeyFor(entry) {
  if (!usedEntryViews.has(entry.key)) return entry.key;
  let suffix = 2;
  while (usedEntryViews.has(`${entry.key}#${suffix}`)) suffix++;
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
  usedEntryViews.add(viewKey);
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
    ? `you: ${entry.text || ""}`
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

function renderResponse(session, entry) {
  const viewKey = viewKeyFor(entry);
  let view = entryViews.get(viewKey);
  if (!view) {
    const row = document.createElement("section");
    row.className = "chat-entry chat-agent chat-response";
    row.tabIndex = 0;
    const content = document.createElement("div");
    content.className = "chat-content chat-response-content";
    const rows = document.createElement("div");
    rows.className = "chat-response-rows";
    content.append(rows);
		row.append(content);
		view = { row, content, rows, blocks: new Map() };
    entryViews.set(viewKey, view);
  }
  usedEntryViews.add(viewKey);
	const role = entryRole(entry);
	const author = role === "c" || role === "d" ? `agent_${role}` : agentAuthor(session, role);
	setAttribute(view.row, "data-entry-key", entry.key);
	setAttribute(view.row, "aria-label", author);
	if (author !== "agent_b") {
		if (!view.label) { view.label = document.createElement("span"); view.label.className = "chat-notice-author chat-response-author"; }
		setText(view.label, author); reconcileChildren(view.content, [view.label, view.rows]);
	} else reconcileChildren(view.content, [view.rows]);
  const active = !entry.continued && isRunning(session) && !!entry.run_id && entry.run_id === session.run.run_id;
  const workItems = entry.items.map(item => item?.event?.type === "files.delivered" ? { type: "work-boundary" } : item);
  const blocks = responseBlocks(workItems, { keepWorkBoundaries: true });
  const stream = session?.activity?.stream;
  if (active && !stream?.done && stream?.tool_calls?.length) {
    const turnKey = `turn:${stream.key}`;
    const owner = blocks.find(block => block.prose?.key === turnKey || block.steps.some(item => item.key === turnKey || item.key === `thought:${turnKey}`));
    if (owner) {
      const entered = new Set(entry.items.filter(item => item.type === "tool").map(item => item.callID));
      for (const call of stream.tool_calls) {
        const callID = call.call_id || owner.prose?.toolCallIDs?.[call.index];
        if (callID && entered.has(callID)) continue;
        owner.steps.push({ ...call, type: "streaming-tool", key: `streaming-tool:${stream.key}:${call.index}` });
      }
    }
  }
  const classified = classifyResponseBlocks(blocks);
  const lastWorkIndex = classified.reduce((last, block, index) => block.prose || block.steps.length ? index : last, -1);
  const alarm = classified.some((block, index) => responseStepOutcome(block.steps, { movedPast: index < lastWorkIndex }).alarm);
  toggleClass(view.row, "alarm", alarm);
  const usedBlocks = new Set(classified.map((block) => block.key));
  const nodes = [];
  const changedFiles = new Set(classified.flatMap(block => block.steps.flatMap(changedWorkFiles)).filter(Boolean));
  const last = entry.items.at(-1);
  if (!active && (view.deliveryLast !== last || view.deliveryCount !== entry.items.length || view.deliveryEvent !== entry.run?.delivery)) {
    view.deliveryLast = last;
    view.deliveryCount = entry.items.length;
    view.deliveryEvent = entry.run?.delivery;
    view.delivered = filesFromResponse(entry.items, view.deliveryEvent);
  }
  const orderedDelivery = entry.items.some(item => item?.type === "tool" && item.result?.visualization);
  const remainingFiles = new Set(view.delivered || []);
  view.visualizations ||= new Map();
  const visibleVisuals = new Set();
  let finalBlock;
  for (const block of classified) {
    if (block.prose) {
      if (block.lastTurn && !block.interstitial && !active) finalBlock = block;
      else nodes.push(renderResponseBlock(view, block, false, session.id, entry.sources));
    }
    for (const item of block.steps) {
      if (item?.type !== "tool") continue;
      if (item.name === "agent_skill" && item.result?.ok && item.result.agent_skill_text) {
        view.skillChanges ||= new Map();
        let row = view.skillChanges.get(item.key);
        if (!row) {
          row = document.createElement("div");
          row.className = "chat-plain-notice chat-agent-skill";
          row.textContent = item.result.agent_skill_text;
          const name = item.result.agent_skill_name;
          if (name) {
            const open = document.createElement("button");
            open.type = "button";
            open.textContent = "Open";
            open.onclick = async () => {
              try { await api("/api/open-file", { session_id: session.id, scope: "agent_skill", path: name }); }
              catch (error) { localNotice = error.message; localAlarm = true; renderComposer(session); }
            };
            row.append(open);
          }
          view.skillChanges.set(item.key, row);
        }
        nodes.push(row);
      }
      const data = item.result?.visualization;
      if (item.name === "visualization" && data) {
        const key = item.callID || item.key;
        visibleVisuals.add(key);
        let card = view.visualizations.get(key);
        if (card?.data !== data) {
          card = { data, node: createVisualization(document, data, log, () => {
            readingDetail = true;
            follow = false;
          }, { sessionID: session.id, entryKey: item.key }) };
          view.visualizations.set(key, card);
        }
        if (!active && !card.downloads) {
          card.downloads = answerDownloads(card.node,api,{ sessionID:session.id,entryKey:item.key });
          card.node.prepend(card.downloads);
          card.downloads.refresh();
        }
        nodes.push(card.node);
      }
      if (orderedDelivery && !active) {
        for (const file of remainingFiles) {
          if (file.callID !== item.callID) continue;
          nodes.push(renderFileChip(session, file, true));
          remainingFiles.delete(file);
        }
      }
    }
  }
  const workSteps = classified.flatMap(block => block.steps).filter(showsWorkStep);
  if (!active && !entry.outcome && workSteps.length === 1 && workSteps[0].type === "agent") {
    nodes.push(...renderFlatWorkRows(session, view, classified));
  } else if (active || entry.outcome || workSteps.length) {
    nodes.push(renderTurnWork(session, view, `${entry.key}:worked`, entry.run_id, classified, active, entry.outcome, changedFiles));
    if (active) activeWorkRendered = true;
  }
  const media = !active && !finalBlock && entry.items.findLast(item =>
    item.type === "tool" && item.result?.ok === true && (item.name === "image" || item.result.visualization));
  if (finalBlock) {
    const answer = renderResponseBlock(view, finalBlock, true, session.id, entry.sources);
    if (!view.finished) {
      view.finished = document.createElement("div");
      view.finished.className = "chat-finished-answer";
    }
    const cards = responseSourceCards(view, finalBlock, session.id, entry.sources);
    reconcileChildren(view.finished, [answer, cards].filter(Boolean));
    nodes.push(view.finished);
  }
  const rated = finalBlock?.prose.text ? finalBlock.prose : media;
  if (!rated && view.actions) {
    view.actions.node.dispose();
    view.actions = null;
  }
  if (!active && remainingFiles.size) {
    nodes.push(renderDeliveredFiles(session, view, Array.from(remainingFiles)));
  }
  if (!active && entry.outcome) nodes.push(turnEndLine(view, entry, responseSummary(workSteps).duration, rated && responseActionsRow(session, view, rated, rated === media ? null : finalBlock, entry)));
  reconcileChildren(view.rows, nodes);
  for (const key of view.blocks.keys()) if (!usedBlocks.has(key)) view.blocks.delete(key);
  for (const key of view.visualizations.keys()) if (!visibleVisuals.has(key)) view.visualizations.delete(key);
  setTranscriptCopyRecord(view.row, responseTranscriptRecord(entry, expanded, author, active));
  return view.row;
}

// item 38f: while a call waits, the head's hover says what the model server last said; clock
// times, not counts, so it holds still between changes (item 363)
const loadWords = { loading: "loading the model", loaded: "model loaded", unloaded: "model not loaded", failed: "model failed to load", no_answer: "no answer", no_signal: "no loading status" };
function modelWaitHover(session) {
  const busy = session?.model_busy, activity = session?.activity || {};
  if (!busy?.server_kind || activity.stage !== "call_model") return "";
  const clock = (value) => new Date(value).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  return [`Server ${busy.server_kind}`, `${loadWords[busy.state] || busy.state}${busy.signal ? ` (${busy.signal.replace("_", " ")})` : ""}`,
    activity.state_started_at ? `waiting since ${clock(activity.state_started_at)}` : "", busy.heard_at ? `last heard ${clock(busy.heard_at)}` : ""].filter(Boolean).join(" · ");
}

// item 388: under each finished turn, one line: how it ended, the run's time, when, and the answer's controls
const stoppedByYou = new Set(["aborted_mid_run", "aborted_mid_tool", "aborted_mid_model", "user_stop", "cancellation_requested"]);
const emptyReplyStops = new Set(["reply_empty", "reply_empty_reasoning_shown"]);
const stopWords = { length:"The reply was cut off. It ran out of room.", model_error:"The model returned an error.", model_unreachable:"The model isn't answering.", context_exhausted:"This chat is too long for the model, even after compacting.", tasks_stuck:"Agent_b stopped making progress on its tasks.", cycle:"Agent_b repeated the same step without getting anywhere.", malformed_turn:"The model's reply couldn't be read.", workspace_not_runnable:"This chat's folder can't be used.", connection_not_runnable:"This chat's model isn't set up yet.", model_stream_exhausted:"The model's reply ended before completion.", reply_empty:"The model sent an empty reply.", reply_empty_reasoning_shown:"The model sent no answer. Its thinking is shown.", wall_clock:"The run reached its time limit.", cron_timeout:"The scheduled job reached its time limit.", cron_shutdown:"The scheduled job was interrupted by closing AgentB.", skills_disabled:"Skills are switched off for this agent.", app_closed:"AgentB was closed.", app_ended:"AgentB ended the run.", done:"Agent_b finished." };
function stopLine(data) {
    const human = data.human?.happened;
    if (human && !/The run stopped because|The run did not start because|The run finished/.test(human)) return data.reason === "model_error" ? human.split("\n")[0] : human;
    const reason = data.reason || "";
    const line = reason.startsWith("aborted_") ? "You stopped it." : stopWords[reason] || "Agent_b stopped before finishing.";
    return data.detail && ["model_error","workspace_not_runnable"].includes(reason) ? `${line.replace(/\.$/,"")}: ${data.reason === "model_error" ? data.detail.split("\n")[0] : data.detail}` : line;
}
function runEndClock(ended) {
  const clock = { hour: "numeric", minute: "2-digit" };
  return ended.toDateString() === new Date().toDateString() ? ended.toLocaleTimeString([], clock) : ended.toLocaleString([], { month: "short", day: "numeric", ...clock });
}
function turnEndLine(view, entry, stepsMS, actions) {
  const line = view.endLine ||= Object.assign(document.createElement("div"), { className: "chat-turn-end" });
  const parts = view.endParts ||= { state: document.createElement("span"), time: document.createElement("span"), at: document.createElement("time"), dots: [0, 1].map(() => Object.assign(document.createElement("span"), { className: "chat-turn-end-dot", textContent: "·" })) };
  const outcome = entry.outcome || {}, reason = outcome.reason || "done";
  const state = reason === "done" ? "" : stoppedByYou.has(reason) ? "stopped" : "ended";
  setText(parts.state, !state ? "Done" : state === "stopped" ? "Stopped by you" : stopLine({reason}));
  parts.state.className = `chat-turn-end-state ${emptyReplyStops.has(reason) ? "" : state}`.trim();
  setText(parts.time, formatEndedRunTime(outcome.time ? activeRunMS(outcome.time) : stepsMS));
  const ended = new Date(entry.endedAt || entry.items.findLast((item) => item?.responded_at)?.responded_at || "");
  const known = Number.isFinite(ended.getTime());
  if (known) {
    setText(parts.at, runEndClock(ended));
    setAttribute(parts.at, "datetime", ended.toISOString());
    setAttribute(parts.at, "title", ended.toLocaleString([], { dateStyle: "full", timeStyle: "medium" }));
  }
  reconcileChildren(line, [parts.state, parts.dots[0], parts.time, known && parts.dots[1], known && parts.at, actions].filter(Boolean));
  return line;
}

function responseActionsRow(session, view, item, block, turn) {
  const retryable = !store.replay && !session.read_only_history && !isRunning(session) && turn.run_id &&
    turn.run_id === session.run?.last_run_id && turn.outcome?.reason === "done" && !turn.outcome.notification_suppressed;
  const previous = view.actions?.item;
  if (view.actions?.retryable !== retryable || previous?.key !== item.key || previous?.text !== item.text || previous?.responded_at !== item.responded_at) {
    view.actions?.node.dispose();
    const spoken = () => {
      const answer = view.blocks.get(block.key)?.answer;
      if (answer) return spokenAnswer(answer);
      const detached = document.createElement("div");
      renderMarkdown(detached, item.text);
      return spokenAnswer(detached);
    };
    const rate = (value, trigger) => {
      const current = store.sessions[session.id];
      if (!current || store.selection.session_id !== session.id) return;
      const entry = view.actions.item;
      let index = current.chat.indexOf(entry);
      if (index < 0) {
        index = current.chat.findIndex(candidate => candidate.key === entry.key);
        if (index < 0 || current.chat.findLastIndex(candidate => candidate.key === entry.key) !== index) return;
      }
      const target = { session_id: session.id, entry_key: entry.key, index: Number(current.history_start || 0) + index };
      openFeedback({ target, label: chatName(current) }, trigger, value);
    };
    const retry = retryable ? preview=>api("/api/message/retry",{session_id:session.id,run_id:turn.run_id,preview}) : null;
    view.actions = { item, retryable, node: createResponseActions(document, { id: item.key, retry, markdown: block ? item.text : "", spoken, rate }) };
  }
  view.actions.item = item;
  return view.actions.node;
}

function responseSourceCards(view, block, sessionID, sources) {
  const item = block.prose;
  const fingerprint = `${item.key}|${item.text}|${sources?.size || 0}`;
  if (view.sourceCards?.fingerprint !== fingerprint) {
    view.sourceCards = { fingerprint, node: createSourceCards(document, item.text, sources, item.key, sessionID) };
  }
  return view.sourceCards.node;
}

function changedWorkFiles(item) {
  if (item?.type === "tool" && ["write_file", "edit_file"].includes(item.name) && item.result?.ok === true && item.args?.path) return [item.args.path];
  return item?.name === "delegate" ? item.result?.delegate?.applied || [] : [];
}

function renderDeliveredFiles(session, view, files) {
  if (!view.delivery) {
    const root = document.createElement("div"), overflow = document.createElement("details"), summary = document.createElement("summary");
    root.className = "chat-delivered-files";
    overflow.append(summary);
    view.delivery = { root, overflow, summary };
  }
  const { root, overflow, summary } = view.delivery;
  const cards = files.map(file => renderFileChip(session, file, true));
  const visible = cards.slice(0, 3);
  if (cards.length > 3) {
    setText(summary, `and ${cards.length - 3} more files`);
    reconcileChildren(overflow, [summary, ...cards.slice(3)]);
    visible.push(overflow);
  }
  reconcileChildren(root, visible);
  return root;
}

function renderTurnWork(session, view, key, runID, blocks, active, outcome, files) {
  let work = view.work;
  if (!work) {
    const root = document.createElement("div");
    root.className = "chat-work-fold";
    const head = document.createElement("div");
    head.className = "chat-work-summary";
    const summaryToggle = document.createElement("button"); summaryToggle.type = "button"; summaryToggle.className = "chat-work-summary-toggle";
    const summaryText = document.createElement("span");
    summaryText.className = "chat-work-status";
    const liveTotals = document.createElement("span");
    liveTotals.className = "chat-work-live-totals";
    summaryToggle.append(summaryText, liveTotals);
    const caret = document.createElement("span");
    caret.className = "disclosure-caret";
    caret.setAttribute("aria-hidden", "true");
    const fileLabel = document.createElement("span");
    fileLabel.className = "chat-work-file-count";
    head.append(summaryToggle, fileLabel);
    const rows = document.createElement("div");
    rows.className = "chat-work-rows";
    const controls = document.createElement("div"); controls.className = "chat-work-controls"; controls.append(head);
    root.append(controls, rows);
    summaryToggle.onclick = () => {
      const opening = !expanded.delete(key);
      if (opening) expanded.add(key);
      const followingWork = work.active && follow;
      if (!followingWork) holdReadingPosition(summaryToggle);
      render();
      const viewport = log.getBoundingClientRect();
      if (opening && root.getBoundingClientRect().height > log.clientHeight * (viewport.height / log.offsetHeight)) {
        holdReadingPosition(summaryToggle);
        scrollTranscript(root.getBoundingClientRect().top - viewport.top);
      } else if (opening && !followingWork) {
        const first = rows.firstElementChild?.getBoundingClientRect();
        if (first && first.bottom > viewport.bottom) {
          scrollTranscript(Math.min(first.bottom - viewport.bottom, Math.max(0, root.getBoundingClientRect().top - viewport.top)));
        }
      }
      setProperty(jumpButton, "hidden", follow);
    };
    const robot = createAgentRobot(document, { place: "chat" });
    const helpers = document.createElement("span"); helpers.className = "chat-helper-heads";
    summaryToggle.prepend(caret, robot, helpers);
    work = view.work = { root, head, summaryToggle, summaryText, liveTotals, robot, helpers, fileLabel, rows, controls, changes: new Map() };
  }
  work.runID = runID || "";
  toggleClass(work.root, "finished", !active);
  work.active = active;
  const open = expanded.has(key);
  const items = blocks.flatMap((block) => block.steps).filter(showsWorkStep);
  const summary = responseSummary(items);
  setAttribute(work.summaryToggle, "aria-expanded", String(open));
  const changed = files?.size || 0;
  const now = Date.now(), activity = session.activity || {};
  const stageElapsed = session.run?.status === "running" ? firstResponseElapsed(activity, now) : null;
  const elapsed = session.run?.status === "paused" ? activity.worked_ms :
    stageElapsed ?? (now - (activity.started_at || now) - (activity.waited_ms || 0));
  const blocker = store.sessions[session.run?.waiting_behind_session_id];
  const command = items.findLast(item => item.type === "tool" && (item.name === "shell" || item.name === "run_script" || (item.name === "process" && item.args?.action === "start")));
  const commandTarget = command ? shortToolTarget(command.name, command.args, session.workspace_dir) : "";
  const activeCommand = commandTarget && !command.result && session.run?.status === "running" && !session.pending_approval && activity.active_tool === command.name;
  const actions = summary.tools === 1 && commandTarget ? `Ran ${commandTarget}` :
    finishedWorkSentence(summary, { narrow: narrowWorkHead.matches, includeFileActions: !changed });
  const usage = outcome?.usage;
  const tokens = settledTokens(usage);
  const liveTotals = active ? ` · ${items.length} ${items.length === 1 ? "step" : "steps"} · ${formatClock(elapsed)}` : "";
  const lastAction = active && !session.pending_approval && liveActivityLook(session) === "thinking" ? lastActivityLabel(items.filter(item => item.name !== "delegate"), session.workspace_dir) : "";
  const prefix = active
    ? [activeCommand ? `Running ${commandTarget}` : liveActivityText(session, now, blocker?.role === "b" ? chatName(blocker) : "", false), lastAction].filter(Boolean).join(" · ")
    : actions ? actions[0].toUpperCase() + actions.slice(1) : "Worked";
  const tokenDetail = usage ? `${usage.sent.toLocaleString()} sent · ${usage.cached.toLocaleString()} cached · ${usage.written.toLocaleString()} written${usage.cache_unknown ? ` · cache not reported for ${usage.cache_unknown} ${usage.cache_unknown === 1 ? "call" : "calls"}` : ""}` : "";
  // item 363: while working, the head's tooltip is one line that holds still; it repeated the live
  // words and changed with every tick, so it flashed in and out under a resting pointer
  const title = active ? [activity.started_at ? `Started ${new Date(activity.started_at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}` : "", modelWaitHover(session)].filter(Boolean).join("\n") : [tokenDetail, runTimeHover(outcome), finishedWorkSentence(summary)].filter(Boolean).join("\n");
  if (active) updateAgentRobot(work.robot, { state: session.run.status === "paused" ? "waiting" : "running", doing: liveActivityLook(session),skip:session.permissions==="skip",contained:session.permissions==="contained" });
  setProperty(work.robot, "hidden", !active);
  setText(work.summaryText, prefix);
  syncHelperRobots(work.helpers, active ? runningHelpers(activity) : []);
  setAttribute(work.summaryText, "title", active ? prefix : "");
  setText(work.liveTotals, active ? liveTotals : tokens);
  setAttribute(work.summaryToggle, "title", title);
  setText(work.fileLabel, changed ? ` · ${changed} file${changed === 1 ? "" : "s"} changed` : "");
  setProperty(work.fileLabel, "hidden", !changed);
  // item 36k: a change is drawn under its own step, inside the caret (renderFlatWorkRows);
  // here each turn, in order, only decides where item 36c's comparison line goes
  const visibleChanges = new Set();
  work.partialLines ||= new Map();
  for (const item of items) {
    const changes = item.result?.file_changes;
    // item 36c: a command that changed no file shows nothing under it
    if (changedFiles(changes).length === 0) continue;
    visibleChanges.add(item.key);
    if (!work.partialLines.has(item.key)) {
      const partial = partialComparison(changes);
      // a call id can repeat from turn to turn; the run tells them apart
      work.partialLines.set(item.key, partialNoteFor(session.id)(`${work.runID || ""}\u0000${item.key}`, partial) ? partial.line : "");
    }
  }
  for (const key of work.changes.keys()) if (!visibleChanges.has(key)) work.changes.delete(key);
  for (const key of work.partialLines.keys()) if (!visibleChanges.has(key)) work.partialLines.delete(key);
  reconcileChildren(work.rows, open ? renderFlatWorkRows(session, view, blocks, active) : []);
  return work.root;
}

function showsWorkStep(item) {
  return item?.type !== "work-boundary" && (item?.type !== "agent" || item.reasoning || item.reasoningTokens);
}

// item 36k: a step's file changes, drawn once and kept, directly under the step's row
function stepFileChanges(work, item) {
  const changes = item?.result?.file_changes;
  if (!work || changedFiles(changes).length === 0) return null;
  let node = work.changes.get(item.key);
  if (!node) {
    const command = item.name === "shell" || item.name === "run_script";
    node = renderFileChanges(document, changes, command, anchor => {
      holdReadingPosition(anchor);
      requestAnimationFrame(() => render());
    }, work.partialLines?.get(item.key) || "");
    work.changes.set(item.key, node);
  }
  return node;
}

// Item 36q: the rows of an opened step list. A thought rides on the call after it, one background
// command is one row, repeats merge, and a long list shows its newest rows with the rest one click
// up. Every thought, call and time is reachable by opening its row.
function renderFlatWorkRows(session, view, blocks, active = false) {
  const contexts = [], entries = [];
  for (const block of blocks) {
    const context = { blockView: ensureResponseBlockView(view, block.key), work: view.work, usedItems: new Set(), usedGroups: new Set() };
    contexts.push(context);
    for (const row of workRows(block.steps)) {
      if (row.kind === "step" && !showsWorkStep(row.item)) continue;
      entries.push({ context, row });
    }
  }
  let { earlier, rows } = newestRows(entries, !!view.earlierOpen);
  let newer = 0;
  // Keep both edges of the visible range in place while someone reads a row.
  if (view.firstShown && (!follow || readingDetail)) {
    const first = view.earlierOpen ? 0 : entries.findIndex(({ row }) => row.key === view.firstShown);
    const last = view.showNewer ? entries.length - 1 : entries.findIndex(({ row }) => row.key === view.lastShown);
    if (first >= 0 && last >= first) {
      earlier = first;
      rows = entries.slice(first, last + 1);
      newer = entries.length - last - 1;
    }
  }
  view.showNewer = false;
  view.firstShown = rows[0]?.row.key || "";
  view.lastShown = rows.at(-1)?.row.key || "";
  const nodes = earlier ? [earlierStepsRow(view, earlier)] : [];
  for (const { context, row } of rows) nodes.push(...renderWorkRow(session, context, row, active));
  if (newer) {
    if (!view.newerRow) {
      const row = view.newerRow = document.createElement("button");
      row.type = "button";
      row.className = "chat-work-row chat-work-earlier";
      row.onclick = () => { view.showNewer = true; if (row.previousElementSibling) holdReadingPosition(row.previousElementSibling); render(); };
    }
    view.newerRow.textContent = `${newer.toLocaleString()} newer step${newer === 1 ? "" : "s"}`;
    nodes.push(view.newerRow);
  }
  for (const { blockView, usedItems, usedGroups } of contexts) {
    for (const itemKey of blockView.items.keys()) if (!usedItems.has(itemKey)) blockView.items.delete(itemKey);
    for (const groupKey of blockView.repeats.keys()) if (!usedGroups.has(groupKey)) blockView.repeats.delete(groupKey);
  }
  return nodes;
}

// (d) "N earlier steps": opens the rest in place and holds his place while it does
function earlierStepsRow(view, count) {
  if (!view.earlierRow) {
    const row = view.earlierRow = document.createElement("button");
    row.type = "button";
    row.className = "chat-work-row chat-work-earlier";
    row.innerHTML = '<span class="disclosure-caret" aria-hidden="true">▸</span><span class="chat-work-phrase"></span>';
    row.onclick = () => {
      view.earlierOpen = true;
      const anchor = row.nextElementSibling;
      if (anchor) holdReadingPosition(anchor);
      render();
    };
  }
  setText(view.earlierRow.children[1], `${count.toLocaleString()} earlier step${count === 1 ? "" : "s"}`);
  return view.earlierRow;
}

function renderWorkRow(session, context, row, active) {
  const { blockView, work, usedItems, usedGroups } = context;
  const renderUnit = (unit, index) => {
    const item = unit.item, itemKey = item?.key || `invalid:${index}`;
    usedItems.add(itemKey);
    let node;
    try {
      node = renderResponseItem(session, blockView, item, itemKey, unit.thought, stepFileChanges(work, item));
    } catch (error) {
      node = renderFailure(item, error, index, true);
    }
    return [node];
  };
  if (row.kind === "step") return renderUnit(row, 0);
  usedGroups.add(row.key);
  return [renderGroupedWork(blockView, row, renderUnit, active, session)];
}

// (b) one command, one row · (c) repeats merged: the row's whole time and its thoughts' time;
// opened, each call with its own time and its own thought
function renderGroupedWork(blockView, row, renderUnit, active, session) {
  const units = row.units, first = units[0].item;
  let group = blockView.repeats.get(row.key);
  if (!group) {
    group = createWorkDisclosure();
    group.root.classList.add("chat-work-repeat");
    if (row.kind === "command") group.root.classList.add("chat-work-command");
    // A completed single step can become a group while its details are open.
    group.root.open = units.some(unit => expanded.has(unit.item.key));
    // its summary is a .chat-work-row: the transcript's click handler holds or resumes for it
    group.root.ontoggle = () => render();
    blockView.repeats.set(row.key, group);
  }
  const thoughtMS = row.kind === "command" ? Number(units[0].thought?.thinkingMS || 0) : units.reduce((total, unit) => total + Number(unit.thought?.thinkingMS || 0), 0);
  const elapsed = row.kind === "command" ? commandRowTime(units) : units.reduce((total, unit) => total + Number(unit.item.result?.ms || 0) + Number(unit.item.argumentMS || 0), 0);
  const live = row.kind === "command" && active && commandRowLive(units);
  const label = row.kind === "command" ? commandRowLabel(units, session.workspace_dir, live) : `${concreteToolLabel(first, session.workspace_dir)} ${units.length} times`;
  const thought = row.kind === "command" ? !!units[0].thought : units.some(unit => unit.thought);
  const liveTime = active ? runningToolTime(session, units.at(-1).item) : null;
  updateWorkDisclosure(group, label, formatDuration(elapsed + (liveTime || 0)) + (thought ? ` · thought ${thoughtMS ? formatDuration(thoughtMS) : "a moment"}` : ""), itemFailed(units.at(-1).item), toolTooltip(first));
  reconcileChildren(group.detail, group.root.open ? units.flatMap(renderUnit) : []);
  return group.root;
}

function renderResponseBlock(view, block, final, sessionID, sources) {
  const blockView = ensureResponseBlockView(view, block.key);
  setAttribute(blockView.root, "class", `chat-response-block${final ? " chat-response-final" : ""}`);
  const prose = block.prose ? renderResponseProse(blockView, block.prose, sessionID, sources) : null;
  reconcileChildren(blockView.root, prose ? [prose] : []);
  return blockView.root;
}

function ensureResponseBlockView(view, key) {
  let blockView = view.blocks.get(key);
  if (blockView) return blockView;
  const root = document.createElement("div");
  root.className = "chat-response-block";
  blockView = { root, items: new Map(), repeats: new Map(), prose: null, proseText: "", proseCaret: null, fold: null, head: null, rows: null, narration: null };
  root.addEventListener("pointerdown", () => { if (blockView.head?.getAttribute("aria-expanded") === "true") expanded.add(key); }, true);
  view.blocks.set(key, blockView);
  return blockView;
}

function renderResponseProse(view, item, sessionID, sources) {
  if (!view.prose) {
    view.prose = document.createElement("div");
    view.prose.className = "chat-response-prose";
    view.answer = document.createElement("div");
    view.answer.className = "chat-response-answer";
  }
  setAttribute(view.prose, "data-entry-key", item.key);
  const oldSources = view.sources;
  const sourcesChanged = sources?.size !== oldSources?.size || sources?.size > 0 && [...sources].some(([key, value]) => {
    const previous = oldSources?.get(key);
    return !previous || previous.url !== value.url || previous.path !== value.path;
  });
  const proseText = streamingAnswerText(item);
  if (view.proseText !== proseText || sourcesChanged) {
    renderMarkdown(view.answer, proseText, { sessionID, sources, sourceKey: item.key });
  }
  view.proseText = proseText;
  view.sources = sources;
  const nodes = [view.answer];
  if (showsStreamCaret(item)) {
    if (!view.proseCaret) {
      view.proseCaret = document.createElement("span");
      view.proseCaret.className = "stream-caret";
    }
    nodes.push(view.proseCaret);
  }
  reconcileChildren(view.prose, nodes);
  return view.prose;
}

function renderResponseItem(session, view, item, key, thought = null, change = null) {
  if (!item || typeof item !== "object") throw new Error("entry is missing or is not an object");
  if (!item.key) throw new Error("entry key is missing");
	if (item.type === "tool" && item.name === "todo" && item.result?.ok === true &&
		item.args?.action !== "read" && Array.isArray(item.args?.items)) {
		let todo = view.items.get(key);
		if (!todo) { todo = createWorkDisclosure(); todo.root.classList.add("chat-todo"); view.items.set(key, todo); }
		const tasks = item.args?.items || [];
		const taskLines = tasks.map((task) => `${task.status || "pending"} · ${task.text || ""}`).join("\n");
		updateWorkDisclosure(todo, `Listed ${tasks.length} ${tasks.length === 1 ? "task" : "tasks"}`, formatDuration(item.result?.ms), false, taskLines);
		setText(todo.detail, taskLines);
		return todo.root;
	}
  let itemView = view.items.get(key);
  if (item.type === "notice") {
    const fingerprint = JSON.stringify(item);
    if (!itemView || itemView.fingerprint !== fingerprint) {
      const notice = noticeContent(session, item, false);
      const step = noticeDisclosure(notice, item);
      if (step.tagName === "DETAILS" && itemView?.step.open) step.open = true;
      step.classList.add("chat-response-notice");
      step.dataset.entryKey = item.key;
      itemView = { step, fingerprint };
      view.items.set(key, itemView);
    }
    return itemView.step;
  }
    if (!itemView) {
      const step = document.createElement("div");
      step.className = `chat-response-step ${item.type === "tool" || item.type === "streaming-tool" ? "chat-response-tool" : ""}`;
      itemView = { step, answer: null, caret: null, answerText: "" };
      view.items.set(key, itemView);
    }
    setAttribute(itemView.step, "data-entry-key", item.key);
    const stepNodes = [];
    if (item.type === "agent") {
      const tokens = item.reasoningTokens || Math.ceil(Array.from(item.reasoning || "").length / 3.6);
      if (tokens > 0 || !item.done) stepNodes.push(thinking(item, tokens));
      const answerText = streamingAnswerText(item);
      if (answerText) {
        if (!itemView.answer) {
          itemView.answer = document.createElement("div");
          itemView.answer.className = "chat-response-answer";
        }
        if (itemView.answerText !== answerText) renderMarkdown(itemView.answer, answerText);
        itemView.answerText = answerText;
        stepNodes.push(itemView.answer);
      }
      if (showsStreamCaret(item)) {
        if (!itemView.caret) {
          itemView.caret = document.createElement("span");
          itemView.caret.className = "stream-caret";
        }
        stepNodes.push(itemView.caret);
      }
    } else if (item.type === "streaming-tool") {
      if (!itemView.tick) {
        itemView.tick = createWorkDisclosure();
        itemView.tick.root.classList.add("chat-streaming-tool");
      }
      const elapsed = Math.max(0, Number(item.last_chunk_at || 0) - Number(item.started_at || 0));
      updateWorkDisclosure(itemView.tick, `Writing ${item.name || "tool"} call · ${formatArgumentBytes(item.argument_bytes)}`, formatDuration(elapsed), false);
      setText(itemView.tick.detail, `~${format(item.argument_tokens)} tokens`);
      stepNodes.push(itemView.tick.root);
    } else if (item.type === "tool") {
      stepNodes.push(toolTick(session.id, item, thought, change));
    } else {
      throw new Error(`unsupported entry type ${String(item.type || "(missing)")}`);
    }
    reconcileChildren(itemView.step, stepNodes);
    return itemView.step;
}

function renderFailure(entry, error, index, nested) {
  const row = document.createElement(nested ? "div" : "section");
  row.className = nested ? "chat-response-step chat-response-notice chat-render-failure" : "chat-entry chat-notice-row chat-render-failure";
	if (!nested) row.setAttribute("aria-label", agentAuthor(null, entryRole(entry)));
  const key = safeEntryValue(entry, "key");
  if (key) row.dataset.entryKey = key;
  const content = document.createElement("div");
  content.className = "chat-content";
  const label = entryLabel(entry, index);
  const reason = errorReason(error);
  content.textContent = `${label} could not render · ${reason}`;
  row.append(content);
  console.error("chat render failure", label, reason);
  return row;
}

function renderHistoryFailure(error) {
  const row = document.createElement("div");
  row.className = "chat-empty chat-render-failure";
  const reason = errorReason(error);
  row.textContent = `Chat history could not render · ${reason}`;
  console.error("chat render failure", "history", reason);
  return row;
}

function entryLabel(entry, index) {
  if (!entry || typeof entry !== "object") return `entry ${index + 1}`;
  const type = safeEntryValue(entry, "type");
  const key = safeEntryValue(entry, "key");
  if (type === "tool") return `tool ${safeEntryValue(entry, "name") || safeEntryValue(entry, "callID") || key || index + 1}`;
  if (type === "notice") return `notice ${safeEntryValue(safeEntryValue(entry, "event"), "type") || key || index + 1}`;
  return `${type || "entry"} ${key || index + 1}`;
}

function errorReason(error) {
  let value = error;
  try { value = error?.message || error; } catch {}
  try { return String(value || "unknown render failure").replace(/\s+/g, " ").slice(0, 240); }
  catch { return "unknown render failure"; }
}

function safeEntryValue(entry, key) {
  try { return entry && typeof entry === "object" ? entry[key] : undefined; }
  catch { return undefined; }
}

function renderFileChip(session, file, delivered = false) {
  const svg = delivered ? deliveredSVGURL(session.id, file) : "";
  const recordedCall = file.sha256 && file.openScope === "recorded" ? file.callID : "";
  const url = svg || fileURL(session.id, file.path, recordedCall);
  const key = `${session.id}:${file.path.toLowerCase()}:${file.callID}:${delivered}${file.sha256 || (svg ? ":" + session.workspace_dir : "")}`;
  usedFileViews.add(key);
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
      localNotice = error.message || String(error);
      localAlarm = true;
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

function attachmentBubblePresentation(session, file) {
  const note = file.note || file.outcome || attachmentReadability(session, store.connections, file) || "";
  if (file.sidecar) return { state: "sent as text", title: note };
  if (file.outcome || /cannot read/i.test(note)) return { state: "this model cannot read it", alarm: true, title: note };
  return { state: "", title: note };
}

function thinking(entry, tokens) {
  return thinkingRenderer.render(entry, tokens);
}

function runningToolTime(session, entry) {
  const startedAt = session?.activity?.tool_started_at || session?.activity?.state_started_at;
  if (!startedAt || entry.result || store.replay || session.pending_approval ||
      session.run?.status !== "running" || session.run.run_id !== entry.run_id ||
      session.activity.active_tool !== entry.name) return null;
  return Math.max(0, Date.now() - startedAt);
}

function toolTick(sessionID, entry, thought = null, change = null) {
  if (!entry.args || typeof entry.args !== "object" || Array.isArray(entry.args)) throw new Error("tool arguments are missing or are not an object");
  usedToolViews.add(entry.key);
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
      view.pre.textContent = child ? delegateDetail(detail.args, child) : `${entry.name}${runtime ? ` · ${runtime}` : ""}${result ? ` · ${result}` : ""}${commandStatus ? ` · ${commandStatus}` : ""}${partial ? " · partial" : ""}${shortened}${providers}\narguments\n${JSON.stringify(detail.args, null, 2)}${detail.content ? `\n\nresult\n${detail.content}` : ""}`;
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

function setText(node, value) {
  if (node.textContent !== value) node.textContent = value;
}

// item 363: a line cut off by its width completes itself on hover; one shown whole has no tooltip
function titleWhenCut(node) {
  node.addEventListener("pointerenter", () => setAttribute(node, "title", node.scrollWidth > node.clientWidth ? node.textContent : ""));
}

function setAttribute(node, name, value) {
  if (node.getAttribute(name) !== value) node.setAttribute(name, value);
}

function toggleClass(node, name, enabled) {
  if (node.classList.contains(name) !== enabled) node.classList.toggle(name, enabled);
}

function setProperty(node, name, value) {
  if (node[name] !== value) node[name] = value;
}

function formatBytes(value) {
  const bytes = Math.max(0, Number(value) || 0);
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(bytes < 10 * 1024 * 1024 ? 1 : 0)} MB`;
}

function createWorkDisclosure() {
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

function updateWorkDisclosure(view, phrase, time, failed, tooltip = "") {
  setText(view.phrase, phrase);
  setAttribute(view.summary, "title", unlessRepeated(tooltipText(tooltip), phrase));
  setText(view.time, time);
  toggleClass(view.summary, "alarm", failed);
}

function noticeDisclosure(content, entry) {
  const type = entry.event?.type;
  const data = entry.event?.data || {};
  if (data.auto_allowed || content.querySelector(".chat-unrun-call") || type === "run.stopped" || type === "credential.needed" || type === "project.instructions_loaded" || sizeRefusalNotice(entry.event) || (type === "cycle.detected" && data.stage === "steer")) return content;
  if (!type) {
    content.classList.add("chat-plain-notice");
    if (entry.key?.startsWith("task-nudge:")) content.classList.add("chat-task-nudge");
    if (entry.key?.startsWith("agent-deleted:")) content.classList.add("chat-agent-deleted");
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

// item 3c8: a question closed with the x is decided "deny" and folds up like an answered one
function answeredQuestion(entry) {
  return (entry?.decision === "answered" || entry?.decision === "deny") && entry.event?.type === "approval.required" && entry.event.data?.kind === "question";
}

const suppressedAdvice = new Set();
try { for (const key of JSON.parse(localStorage.getItem("agentb.suppressedAdvice") || "[]").slice(-256)) suppressedAdvice.add(key); } catch {}
function modelAdviceCard(message, primary, action, resolved = () => {}, key = "") {
    if (key && suppressedAdvice.has(key)) return null;
    const card = document.createElement("section");
    card.className = "approval-card chat-approval command-card model-advice";
    const line = document.createElement("span"); line.className = "command-say"; line.textContent = message;
    const buttons = document.createElement("div"); buttons.className = "approval-actions command-actions";
    const yes = document.createElement("button"), no = document.createElement("button");
    yes.textContent = primary; yes.className = "go"; no.textContent = "Not now"; no.className = "quiet";
    const never=document.createElement("button");never.textContent="Don't show again";never.className="no";never.onclick=()=>{if(key){if(suppressedAdvice.size>=256)suppressedAdvice.delete(suppressedAdvice.values().next().value);suppressedAdvice.add(key);try { localStorage.setItem("agentb.suppressedAdvice",JSON.stringify([...suppressedAdvice])); } catch {}} resolved();card.remove();};
    yes.onclick = async () => { yes.disabled = true; try { await action(); resolved(); card.remove(); } catch (error) { line.textContent = error.message; yes.disabled = false; } };
    no.onclick = () => { resolved(); card.remove(); };
    if (primary) buttons.append(yes); buttons.append(no,never); card.append(line, buttons); return card;
}

const compactionAdvice = new Map();
let shownCompactionAdvice = null;
function observeCompactionAdvice(session, entry) {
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
    const model = (store.connections?.length ? store.connections : store.config.connections || []).find(model=>model.id===id);
    const set = Number(model?.context?.n_ctx || 0);
    const health = store.connection_health?.[id];
    const available = health?.window_current ? Number(health.window || 0) : Number(model?.capabilities?.n_ctx || 0);
    const elapsed=Math.max(1,Math.round((time-state.times[0])/60000));
    const suggestion=available>set && set>0 ? available : 0;
    const line=`Compacted ${state.times.length} times in ${elapsed} min — this model is set to ${set.toLocaleString()}.`;
    const message=line+(suggestion ? ` More context is available.` : ` Try a smaller task or a model with more context.`);
    if (state.node) { state.node.querySelector(".command-say").textContent=message; return; }
    const resolved=()=>{state.node=null;state.times=[];};
    state.node=modelAdviceCard(message,suggestion?`Set to ${suggestion.toLocaleString()}`:"",()=>api("/api/config",{connections:[{id,context:{n_ctx:suggestion}}]}),resolved,`${session.id}:compaction`);
    state.node?.classList.add("compaction-advice");
}

function renderCompactionAdvice(session) {
    const next = compactionAdvice.get(session?.id)?.node || null;
    if (shownCompactionAdvice === next) return;
    shownCompactionAdvice?.remove(); shownCompactionAdvice=next;
    if (next) pendingApproval.before(next);
}

function contextAdviceCard(data,session) {
    const advice = data.model_advice;
    if (advice?.repeated_reasoning) {
        const elapsed = advice.thinking_ms >= 60000 ? `${Math.round(advice.thinking_ms / 60000)} min` : formatDuration(advice.thinking_ms);
        const line = `Thought for ${elapsed} without answering, repeating itself.`;
        if (!advice.presence_penalty) { const note=document.createElement("span");note.textContent=line;return note; }
        const mode=advice.thinking ? "thinking" : "nonthinking";
        return modelAdviceCard(`${line} Set a repetition penalty of 1.5 for this model?`, "Set penalty 1.5", ()=>api("/api/config",{connections:[{id:advice.connection_id,sampling:{[mode]:{presence_penalty:1.5,from:{presence_penalty:"user"}}}}]}),undefined,`${session.id}:repetition`);
    }
    if (!advice?.suggest_context) return null;
    const { connection_id, set_context, server_context, suggest_context } = advice;
    return modelAdviceCard(`Set context ${set_context.toLocaleString()} · server limit about ${server_context.toLocaleString()}.`, `Set to ${suggest_context.toLocaleString()}`, () => api("/api/config", { connections:[{id:connection_id,context:{n_ctx:suggest_context}}] }),undefined,`${session.id}:context`);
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
    return modelAdviceCard(`This chat's model isn't answering. ${name} is ready.`, `Switch to ${name}`, async () => {
        const result = await api(`/api/sessions/${encodeURIComponent(session.id)}`, {model:model.id});
        if (result.session) reduce({type:"snapshot",data:{sessions:{...store.sessions,[session.id]:{...session,...result.session}}}});
    },undefined,`${session.id}:model`);
}

function renderNotice(session, entry) {
  const viewKey = viewKeyFor(entry);
  const fingerprint = JSON.stringify(entry);
  let view = entryViews.get(viewKey);
  if (!view || view.fingerprint !== fingerprint) {
    const row = document.createElement("div");
    row.className = "chat-entry chat-notice-row";
	  const content = noticeContent(session, entry, false);
    if (content.classList.contains("alarm")) row.classList.add("alarm");
    const disclosure = noticeDisclosure(content, entry);
    if (disclosure.tagName === "DETAILS" && view?.row.firstElementChild?.open) disclosure.open = true;
    row.append(disclosure);
    view = { row, content, fingerprint };
    if (entry.event?.type === "run.stopped" && entry.event.data?.reason === "model_stream_exhausted") {
      row.classList.add("chat-stream-recovery");
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = "Continue";
      button.className = "chat-retry";
      button.onclick = async () => {
        button.disabled = true;
        try {
          await api("/api/message", { session_id: session.id, text: "Continue" });
        } catch (error) {
          button.disabled = false;
          localNotice = error.message;
          localAlarm = true;
          renderComposer(store.sessions[selectedID()]);
        }
      };
      row.append(button);
      view.continueStream = button;
    }
    entryViews.set(viewKey, view);
  }
  usedEntryViews.add(viewKey);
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
  setTranscriptCopyRecord(view.row, entry.event?.type === "run.stopped"
    ? malformedReplyStop(entry.event.data) || reason === "model_stream_exhausted" || reason === "tasks_stuck" ? view.content.textContent : stopLine(entry.event.data || {})
    : `— harness —\n${view.content.innerText || view.content.textContent || entry.text || ""}`);
  return view.row;
}

function noticeContent(session, entry, actionable) {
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
    const button = document.createElement("button");
    button.type = "button";
    button.className = "chat-work-row";
    button.innerHTML = '<span class="disclosure-caret" aria-hidden="true">▸</span><span class="chat-work-phrase"></span>';
    const service = microsoftServiceNames.get(data.origin) || "This service";
    const label = data.service_sign_in ? `${service} needs its own sign-in` : `Credential needed · ${data.origin || "service"}`;
    button.lastElementChild.textContent = label;
    if (data.service_sign_in && data.origin) button.title = `${label} · ${data.origin}`;
    else titleWhenCut(button.lastElementChild);
    button.onclick = () => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "security", credential: { kind: data.kind, origin: data.origin, name: data.name } } }));
    content.append(button);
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
    : data.reason === "attachment_as_text" ? "this model's server refused the " + (data.kind === "document" ? "document" : "image") + "; sent its text instead"
    : data.reason === "truncated_tool_call" ? `Agent_b retried the cut-off ${data.tool || "tool"} call (${data.attempt || 1}/${data.max_attempts || 1})`
      : `Agent_b repaired malformed ${data.tool || "tool"} history and retried`;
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
      const files = compactionFilesSummary(data); // item 36m: opened, the files with no read left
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
    }
    else if (data.fallback_reason) content.textContent = `fresh context · ${{ refusal: "summary refused", empty: "empty summary", error: "summary failed" }[data.fallback_reason] || "summary unavailable"} · ${counts}${pruned} · earlier turns searchable`;
    else if (["fresh", "prune+fresh"].includes(data.kind)) {
      const trigger = { byte_limit: "server size limit", message_limit: "server message limit", server_window_refusal: "server refused the window", server_refusal: "server refused the request", run_end: "run ended past the run-end line" }[data.trigger] || "window full";
      content.textContent = `fresh context · ${counts}${pruned} · ${trigger} · earlier turns searchable`;
    }
    else content.textContent = `compacted · ${counts} · older tool output and file-write bodies stubbed`;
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
			const skipped = entry.decision === "deny";
			const asked = skipped ? [data.question || "", ...(data.choices || [])].join("\n") : entry.answer ? `${data.question || ""}\n${entry.answer}` : data.question || "";
			updateWorkDisclosure(row, skipped ? "You skipped this question" : `You answered: ${entry.answer || "answered"}`, "", false, asked);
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

// the microphone. Trace while it listens, Mute at rest, and the
// hover text says whether the recogniser is running offline on this host or
// through the online path. The operator asked for the Windows recogniser -
// the one behind Win+H - so there is no browser speech API here and no audio
// leaves the machine by any path Windows itself does not take.
let micState = { listening: false, available: null, offline: null, reason: "" };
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
async function loadMicAvailability() {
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

function renderComposer(session) {
  renderCompactionAdvice(session);
  const empty = showsChatWelcome(session);
  const newDraft = !session && store.loaded && !store.replay && !!store.config.agents?.length;
  const start = newDraft || (empty && session.runnable && !session.pending_approval && !isRunning(session));
  document.body.classList.toggle("chat-start", start);
  composerSize?.setStart(start);
  // switching or closing the chat stops any answer being spoken (item 343).
  const chatID = session?.id || "", runID = session?.run?.run_id || "";
  if (chatID !== speechChat || runID !== speechRun) {
    speechChat = chatID;
    speechRun = runID;
    speech.stop();
  }
  folderChoices.render(session);
  document.body.classList.toggle("chat-permission-skip",session?.permissions==="skip");
  document.body.classList.toggle("chat-permission-contained",session?.permissions==="contained");
	document.body.classList.toggle("no-open-chats", !session && !newDraft);
	document.body.classList.toggle("run-active", isRunning(session));
	document.body.classList.toggle("read-only-chat", Boolean(session?.read_only_history));
  const phoneOwned = session?.origin === "phone" && session?.owner === "phone";
  input.disabled = (!session && store.loaded && !store.config.agents?.length) || !!store.replay || phoneOwned || !!session?.read_only_history;
  send.disabled = input.disabled;
  if (start) input.placeholder = `Message ${session?.agent_name || "Agent_b"}`;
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
  const busyLine = activeWorkRendered ? "" : activity || (busy ? "waiting for model" : "");
  const primary = modelLine || busyLine || (session && !session.runnable ? session.not_runnable_reason : activeWorkRendered ? "" : state);
  const message = localNotice || micNotice || (phoneOwned ? "from phone · read-only while the phone owns this chat" : modelLine && session?.runnable !== false ? modelLine : primary);
  // Live state, not decoration: the robot runs beside the live line for exactly
  // as long as the run is live, and is absent otherwise. Its eyes take the same
  // state colour the tab robot uses.
  const running = !!activity && !activeWorkRendered;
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
  if (!composerWait) composerWait = waitElement(document, { line: "waiting for the model" });
  if (!composerRobot) {
    composerRobot = createAgentRobot(document, { place: "chat" });
    composerHelpers = document.createElement("span"); composerHelpers.className = "chat-helper-heads";
  }
  if (promptOnly) {
    const line = unreachable ? "waiting for the model to come back" : activity;
    setText(composerWait.querySelector(".wait-line"), line);
    setWaitProgress(composerWait, {
      processed: progress.processed ?? null,
      total: progress.total ?? null,
    });
  }
  setProperty(composerWait, "hidden", !promptOnly);
  if (running && !promptOnly) {
    updateAgentRobot(composerRobot, {
      state: session?.model_unreachable ? "offline" : session?.pending_approval || session?.run?.status === "paused" ? "waiting" : "running",
      doing: liveActivityLook(session),skip:session?.permissions==="skip",contained:session?.permissions==="contained",
    });
  }
  setProperty(composerRobot, "hidden", !running || promptOnly);
  if (!composerText) {
    composerText = document.createElement("span");
    composerText.className = "chat-notice-text";
  }
  setText(composerText, message);
  syncHelperRobots(composerHelpers, running && !promptOnly ? runningHelpers(session.activity) : []);
  const title = modelLine && message === modelLine ? unreachable?.host || "" : message || "";
  setAttribute(composerText, "title", title);
  if (!mirrorTakeButton) {
    mirrorTakeButton = document.createElement("button"); mirrorTakeButton.type = "button"; mirrorTakeButton.textContent = "Continue here";
    mirrorTakeButton.onclick = () => void takeMirroredChat();
  }
  setProperty(mirrorTakeButton, "hidden", !phoneOwned);
  setProperty(mirrorTakeButton, "disabled", !phoneOwned || store.replay);
  reconcileChildren(notice, [composerWait, composerRobot, composerHelpers, composerText, mirrorTakeButton]);
  setProperty(notice, "hidden", !message || message === "idle");
  setProperty(restoreWithdrawn, "hidden", !withdrawnDraft || !session || store.replay || session.read_only_history || phoneOwned);
  toggleClass(statusLine, "has-withdrawn-draft", !restoreWithdrawn.hidden);
  reconcileChildren(statusLine, [notice, retryModel, restoreWithdrawn]);
  setAttribute(notice, "class", `chat-notice ${localAlarm || micNotice || unreachable || (session && !session.runnable) ? "alarm" : ""}`);
  toggleClass(statusLine, "active", running && !unreachable && !localAlarm && !micNotice);
  const showStatus = !!session && (!restoreWithdrawn.hidden || !!message && message !== "idle");
  setProperty(statusLine, "hidden", !showStatus);
  if (showStatus) {
    const queued = log.querySelector(":scope > .chat-user-queued");
    if (statusLine.parentElement !== log || statusLine.nextElementSibling !== queued) log.insertBefore(statusLine, queued);
  }
  else if (!showStatus && statusLine.isConnected) statusLine.remove();
  const fileNodes = queuedAttachments.map((file) => {
    const key = `${file.path}|${file.bytes}|${file.reused}|${file.sidecar}|${file.tier}`;
    let row = composerFileViews.get(key);
    if (row) return row;
    const presentation = attachmentBubblePresentation(session, file);
    row = createAttachmentBubble(document, file, { ...presentation, sessionID: session.id, removable: true }, { remove: () => removeQueuedAttachment(file) });
    row.classList.add("chat-pending-file");
    composerFileViews.set(key, row);
    return row;
	});
	const upload = activeUpload;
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
  if (sendState.mode === "send" && attachmentsBusy) send.disabled = true;
  renderMic(session);
  setProperty(retryModel, "hidden", !unreachable);
  setProperty(retryModel, "disabled", !session || store.replay);
}

async function takeMirroredChat() {
  const session = store.sessions[selectedID()];
  if (!session || session.owner !== "phone") return;
  try { await api("/api/chat-mirror/take", { chat_id: session.id }); localNotice = "Continuing on this PC"; localAlarm = false; }
  catch (error) { localNotice = error.message || String(error); localAlarm = true; }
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

async function submit() {
  if (attachmentsBusy) return;
  speech.stop(); // a new message stops any answer being spoken (item 343)
  if (micState.listening) stopDictation();
  const creating = shell?.pendingNewChat(folderChoices.draftFolder());
  let session = creating ? await creating : await loadedSession();
  if (attachmentsBusy || creating && !session) return;
  const draft = { text: input.value, attachments: queuedAttachments };
  const text = draft.text.trim();
  if (!text && !draft.attachments.length) return;
  if (!session && !store.replay && store.config.agents?.length) {
    if (sendingInitialDraft) return;
    sendingInitialDraft = true;
    try {
      session = await shell?.newChat(folderChoices.draftFolder());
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
  // item 389: sending is one of the three things that return him to the newest row
  readingDetail = false;
  readingAnchor = null;
  follow = true;
  scrollInputUntil = 0;
  if (!showsLatest(session)) void loadSessionHistory(session.id, false);
  input.value = "";
  queuedAttachments = [];
  attachmentQueues.set(session.id, queuedAttachments);
  localNotice = "";
  localAlarm = false;
  resize();
  renderComposer(session);
  syncJumpAfterLayout();
  try {
    await api("/api/message", { session_id: session.id, text, attachments: draft.attachments.map(attachmentMetadata) });
  } catch (error) {
    restoreComposerDraft(session.id, draft);
    localNotice = `not sent · ${error.message}`;
    localAlarm = true;
    renderComposer(store.sessions[selectedID()]);
    return;
  }
  void shell?.refreshChats?.();
}

const withdrawnDraftKey = sessionID => `agentb.withdrawn-draft.${sessionID}`;
const restoreWithdrawn = document.createElement("button");
restoreWithdrawn.type = "button";
restoreWithdrawn.className = "chat-retry";
restoreWithdrawn.textContent = "Restore removed message";
restoreWithdrawn.onclick = () => {
  if (!withdrawnDraft) return;
  const sessionID = selectedID();
  restoreComposerDraft(sessionID, withdrawnDraft);
  withdrawnDraft = null;
  sessionStorage.removeItem(withdrawnDraftKey(sessionID));
  resize();
  render();
};

function readWithdrawnDraft(sessionID) {
  try { return JSON.parse(sessionStorage.getItem(withdrawnDraftKey(sessionID))); }
  catch { return null; }
}

async function withdrawQueued(sessionID, messageID) {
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
    if (selectedID() === sessionID && !input.value && !queuedAttachments.length) {
      restoreComposerDraft(sessionID, draft);
      resize();
    } else {
      const saved = selectedID() === sessionID ? withdrawnDraft : readWithdrawnDraft(sessionID);
      draft.text = [saved?.text, draft.text].filter(Boolean).join("\n");
      draft.attachments = [...new Map([...(saved?.attachments || []), ...(draft.attachments || [])].map(file => [file.path.toLowerCase(), file])).values()];
      if (selectedID() === sessionID) withdrawnDraft = draft;
      sessionStorage.setItem(withdrawnDraftKey(sessionID), JSON.stringify(draft));
    }
  } catch (error) {
    localNotice = error.message;
    localAlarm = true;
  } finally {
    if (!operation.confirmed) withdrawing.delete(key);
    render();
  }
}

function restoreComposerDraft(sessionID, draft) {
  const selected = selectedID() === sessionID;
  if (selected) input.value = [draft.text, input.value].filter(Boolean).join("\n");
  else if (draft.text) {
    const key = `agentb.draft.${sessionID}`;
    sessionStorage.setItem(key, [draft.text, sessionStorage.getItem(key)].filter(Boolean).join("\n"));
  }
  if (!draft.attachments?.length) return;
  const existing = attachmentQueues.get(sessionID) || [];
  const returned = [...draft.attachments, ...existing.filter(file => !draft.attachments.some(item => item.path.toLowerCase() === file.path.toLowerCase()))];
  attachmentQueues.set(sessionID, returned);
  if (selected) queuedAttachments = returned;
}

async function queueFiles(files) {
  const session = store.sessions[selectedID()];
  if (!session || store.replay || !files.length) return;
  attachmentsBusy++;
  localNotice = "Uploading attachment…";
  localAlarm = false;
  renderComposer(session);
  try {
    for (const file of files) {
      const uploadID = globalThis.crypto.randomUUID();
	  const image = file.type?.startsWith("image/") ? await imageInfo(file) : {};
	  const upload = activeUpload = { id: uploadID, sessionID: session.id, name: file.name || "attachment", display_name: file.name ? "" : "Pasted image", kind: image.previewURL ? "image" : file.name?.toLowerCase().endsWith(".pdf") ? "pdf" : "binary", page: 0, total: 0, ...image };
	  renderComposer(session);
	  try {
        const uploaded = await uploadAttachment(file, session.id, { token: store.mutation_token, uploadID });
		const cancelled = cancelledUploads.delete(uploadID);
		if (!cancelled && !queuedAttachments.some((item) => item.path.toLowerCase() === uploaded.path.toLowerCase())) queuedAttachments.push({ ...uploaded, display_name: upload.display_name, width: upload.width, height: upload.height });
        if (!cancelled) localNotice = "Attachment ready";
	  } catch (error) {
		if (!cancelledUploads.delete(uploadID)) throw error;
	  } finally {
		if (upload.previewURL) URL.revokeObjectURL(upload.previewURL);
		if (activeUpload === upload) activeUpload = null;
	  }
    }
  } catch (error) {
    localNotice = error.message || String(error);
    localAlarm = true;
  } finally {
	activeUpload = null;
    attachmentsBusy--;
    renderComposer(session);
  }
}

function removeQueuedAttachment(file) {
	queuedAttachments = queuedAttachments.filter((item) => item !== file);
	attachmentQueues.set(selectedID(), queuedAttachments); renderComposer(store.sessions[selectedID()]);
}

async function removeActiveAttachment(upload) {
	if (activeUpload !== upload || !upload.total) return;
	cancelledUploads.add(upload.id); activeUpload = null; renderComposer(store.sessions[upload.sessionID]);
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

function stopDictation() {
  if (micStream) {
    micStream.close();
    micStream = null;
  }
  micState.listening = false;
  renderMic(store.sessions[selectedID()]);
  void api("/api/speech/stop", {}).catch(() => {});
}

function startDictation() {
  const session = store.sessions[selectedID()];
  if (!session || store.replay || micState.available === false) return;
  micState.listening = true;
  micNotice = "";
  renderMic(session);
  // The transcript arrives on the existing event stream shape: one line per
  // partial, the final one marked. A stream that fails leaves the mic idle
  // with the reason on hover rather than a dialog.
  let committed = input.value;
  micStream = new EventSource("/api/speech/stream");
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
  } catch (error) { localNotice = error.message; localAlarm = true; renderComposer(store.sessions[selectedID()]); }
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
composerSize = installComposerResize({ handle: resizeHandle, composer, input, log });
composerSize?.setStart(document.body.classList.contains("chat-start"));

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
let scrollInputUntil = 0, inputWay = 0;
const scrollInput = (way = 0) => {
  readingDetail = false;
  readingAnchor = null;
  resumeFollow = false;
  heldOpen.clear();
  inputWay = way;
  scrollInputUntil = performance.now() + 400;
};
for (const type of ["wheel", "touchmove"]) log.addEventListener(type, (event) => {
  if (event.ctrlKey) return;
  scrollInput(type === "wheel" ? Math.sign(event.deltaY) : 0);
  if (event.deltaY < 0 && log.scrollHeight - log.clientHeight > 1) {
    follow = false;
    setProperty(jumpButton, "hidden", false);
  }
  if (event.deltaY > 0 || event.deltaY < 0 && log.scrollHeight <= log.clientHeight + 1) pageHistory(Math.sign(event.deltaY));
  // A downward wheel at the end can resume follow without producing a scroll event.
  if (event.deltaY > 0 && atLatestBottom()) {
    follow = true;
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
    follow = false;
    setProperty(jumpButton, "hidden", false);
  }
});
log.addEventListener("pointerdown", (event) => { if (event.target === log) pointerHeld = true; });
window.addEventListener("pointerup", () => { if (pointerHeld) { pointerHeld = false; scrollInput(); } });
log.addEventListener("scroll", () => {
  const manual = pointerHeld || performance.now() < scrollInputUntil;
  const moved = log.scrollTop - lastScrollTop;
  lastScrollTop = log.scrollTop;
  if (manual) {
    if (pointerHeld) scrollInput();
    const way = inputWay || Math.sign(Math.trunc(moved * 2));
    follow = !readingDetail && atLatestBottom() && way >= 0 && (follow || way > 0);
    setProperty(jumpButton, "hidden", follow);
  }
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
  readingAnchor = rowInView();
  follow = false;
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
function resize() {}
function busy(session) {
  return !!session && ["running", "queued", "paused", "stopping"].includes(session.run?.status);
}
function grantLabel(value) {
  try { const url = new URL(String(value)); if (url.protocol === "https:") return url.host; } catch {}
  return String(value || "").trim();
}
function delegateKey(args) {
  return String(args?.task || "").trim().split(/\s+/).slice(0, 8).join(" ");
}
function delegateDetail(args, delegated) {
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
function capResult(value) {
  const lines = String(value || "").split("\n");
  return lines.length <= 200 ? lines.join("\n") : [...lines.slice(0, 199), "[… open in timeline for the rest]"].join("\n");
}
function format(value) {
  return Number(value || 0).toLocaleString("en-US");
}
function formatArgumentBytes(value) {
  const bytes = Math.max(0, Number(value || 0));
  return bytes < 1000 ? `${bytes} B` : `${(bytes / 1000).toFixed(bytes < 10000 ? 1 : 0)} kB`;
}
