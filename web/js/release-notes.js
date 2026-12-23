import { api, store, subscribe } from "./bus.js";
import { openCard } from "./card.js";
import { renderMarkdown } from "./markdown.js";

const versionPattern = /^v\d+\.\d+\.\d+$/;
const receipt = "agentb.release-notes-seen";
const historyURL = "/api/release-history";
const approval = document.getElementById("chat-pending-approval");
let handledVersion;
let pending = null, note = null;

// the note waits while he is answering something or has another page open
function syncNote() {
  if (!pending) return;
  const selected = store.sessions[store.selection.session_id];
  const blocked = selected?.pending_approval || (approval && !approval.hidden) ||
    document.body.matches(".settings-open, .chats-window-open");
  if (blocked && note) { const waiting = note; note = null; waiting.close(); }
  else if (!blocked && !note) note = showReleaseNote(pending);
}

const observer = new MutationObserver(syncNote);
observer.observe(document.body, { attributes: true, attributeFilter: ["class"] });
if (approval) observer.observe(approval, { attributes: true, attributeFilter: ["hidden"] });

document.addEventListener("click", event => {
  const link = event.target.closest?.("[data-release-history]");
  if (!link || !globalThis.chrome?.webview) return;
  event.preventDefault();
  void api(historyURL, {}).then(() => link.dispatchEvent(new CustomEvent("release-history.opened")))
    .catch(() => link.dispatchEvent(new CustomEvent("release-history.error", { bubbles: true })));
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
  link.dataset.releaseHistory = "";
  const status = element("span");
  status.className = "card-status";
  status.setAttribute("role", "status");
  const card = openCard(document, { who: "Release notes", say: `Updated to ${entry.version}`, className: "card-wide release-note", content: [copy], actions: [link, status], onClose: () => {
    if (note !== card) return;
    try { localStorage.setItem(receipt, entry.version); } catch {}
    pending = note = null;
  } });
  link.addEventListener("click", () => { if (!globalThis.chrome?.webview) requestAnimationFrame(() => card.close()); });
  link.addEventListener("release-history.opened", () => card.close());
  link.addEventListener("release-history.error", () => { status.textContent = "Could not open GitHub Releases."; });
  return card;
}

subscribe((_state, event) => {
  syncNote();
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
    pending = { entry, skipped: count };
    syncNote();
  }).catch(() => {});
});
