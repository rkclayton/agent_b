import { store, subscribe } from "./bus.js";
import { openCard } from "./card.js";
import { renderMarkdown } from "./markdown.js";

const versionPattern = /^v\d+\.\d+\.\d+$/;
const receipt = "agentb.release-notes-seen";
const approvalReceipt = "agentb.approval-off-told";
const historyURL = "/api/release-history";
const approval = document.getElementById("chat-pending-approval");
let handledVersion, approvalChecked = false;
const waiting = [];
let note = null;

// a note waits while he is answering something or has another page open
function syncNote() {
  if (!waiting.length) return;
  const selected = store.sessions[store.selection.session_id];
  const blocked = selected?.pending_approval || (approval && !approval.hidden) ||
    document.body.matches(".settings-open, .chats-window-open");
  if (blocked && note) { const held = note; note = null; held.close(); }
  else if (!blocked && !note) note = waiting[0]();
}

function wait(show) { waiting.push(show); syncNote(); }

function read(key, value) {
  try { localStorage.setItem(key, value); } catch {}
  waiting.shift();
  note = null;
  syncNote();
}

// a saved approval mode "off" was read as the mode it already behaved like
function showApprovalNote() {
  const card = openCard(document, { who: "Settings", say: "Approval “Off” has a new name", className: "approval-off-note",
    content: [element("p", "It is now “Outside the chat's folder” and asks about the same things as before. You can change it in Settings › Permissions.")],
    onClose: () => { if (note === card) read(approvalReceipt, "1"); } });
  return card;
}

const observer = new MutationObserver(syncNote);
observer.observe(document.body, { attributes: true, attributeFilter: ["class"] });
if (approval) observer.observe(approval, { attributes: true, attributeFilter: ["hidden"] });

globalThis.chrome?.webview?.addEventListener?.("message", event => {
  if (event.data?.releaseHistoryOpened) document.dispatchEvent(new CustomEvent("release-history.opened"));
  if (event.data?.desktopBrowserFailed === new URL(historyURL, location.href).href) {
    document.dispatchEvent(new CustomEvent("release-history.error"));
  }
});

function compareVersions(a, b) {
  const left = a.slice(1).split(".").map(Number), right = b.slice(1).split(".").map(Number);
  return left[0] - right[0] || left[1] - right[1] || left[2] - right[2];
}

function element(tag, text) {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  return node;
}

function showReleaseNote({ entry, skipped }) {
  const copy = element("div");
  copy.className = "release-note-copy chat-content";
  const lines = entry.bullets.map(bullet => `- ${bullet}`);
  if (skipped > 1) lines.unshift(`${skipped} versions since you last updated\n`);
  renderMarkdown(copy, lines.join("\n"));
  const link = element("a", "All release notes");
  link.href = historyURL;
  link.target = "_blank";
  link.rel = "noopener noreferrer";
  const status = element("span");
  status.className = "card-status";
  status.setAttribute("role", "status");
  const card = openCard(document, { who: "Release notes", say: `Updated to ${entry.version}`, className: "card-wide release-note", content: [copy], actions: [link, status], onClose: () => {
    document.removeEventListener("release-history.opened", opened);
    document.removeEventListener("release-history.error", failed);
    if (note !== card) return;
    read(receipt, entry.version);
  } });
  link.addEventListener("click", () => { if (!globalThis.chrome?.webview) requestAnimationFrame(() => card.close()); });
  const opened = () => card.close();
  const failed = () => { status.textContent = "Could not open GitHub Releases."; };
  document.addEventListener("release-history.opened", opened);
  document.addEventListener("release-history.error", failed);
  return card;
}

subscribe((_state, event) => {
  syncNote();
  if (event.type === "snapshot" && !store.replay && !approvalChecked && store.config) {
    approvalChecked = true;
    let told = false;
    try { told = !!localStorage.getItem(approvalReceipt); } catch {}
    if (store.config.approval?.ask_on_repeat && !told) wait(showApprovalNote);
  }
  if (!['snapshot', 'update.changed'].includes(event.type) || store.replay) return;
  const version = store.build?.tag;
  const outcome = store.update?.outcome;
  if (!versionPattern.test(version || "") || handledVersion === version || outcome?.ok !== true || outcome.running || outcome.version !== version ||
      !versionPattern.test(outcome.from || "") || compareVersions(version, outcome.from) <= 0) return;
  handledVersion = version;
  try {
    const last = localStorage.getItem(receipt);
    if (versionPattern.test(last || "") && compareVersions(last, version) >= 0) return;
  } catch {}
  void fetch("/static/release-notes.json").then(response => response.ok ? response.json() : []).then(entries => {
    const entry = entries.find(item => item.version === version);
    if (!entry) return;
    const count = entries.filter(item => compareVersions(item.version, outcome.from) > 0 && compareVersions(item.version, version) <= 0).length;
    wait(() => showReleaseNote({ entry, skipped: count }));
  }).catch(() => {});
});
