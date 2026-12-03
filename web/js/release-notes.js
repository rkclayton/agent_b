import { api, store, subscribe } from "./bus.js";
import { renderMarkdown } from "./markdown.js";

const versionPattern = /^v\d+\.\d+\.\d+$/;
const receipt = "agentb.release-notes-seen";
const historyURL = "/api/release-history";
const approval = document.getElementById("chat-pending-approval");
let handledVersion;
let note;

function syncNote() {
  if (!note) return;
  const selected = store.sessions[store.selection.session_id];
  const blocked = selected?.pending_approval || (approval && !approval.hidden) ||
    document.body.matches(".settings-open, .chats-window-open");
  if (blocked && note.open) note.close();
  if (!blocked && !note.open) note.showModal();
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

function showReleaseNote(entry, skipped) {
  note?.remove();
  const dialog = element("dialog");
  note = dialog;
  note.className = "release-note";
  note.setAttribute("aria-labelledby", "release-note-title");
  const header = element("header");
  const close = element("button", "×");
  close.type = "button";
  close.autofocus = true;
  close.setAttribute("aria-label", "Close release notes");
  const title = element("h2", `Updated to ${entry.version}`);
  title.id = "release-note-title";
  header.append(title, close);
  const copy = element("div");
  copy.className = "release-note-copy chat-content";
  copy.tabIndex = 0;
  const lines = entry.bullets.map(bullet => `- ${bullet}`);
  if (skipped > 1) lines.unshift(`${skipped} versions since you last updated\n`);
  renderMarkdown(copy, lines.join("\n"));
  const link = element("a", "All release notes");
  link.href = historyURL;
  link.target = "_blank";
  link.rel = "noopener noreferrer";
  link.dataset.releaseHistory = "";
  const status = element("span");
  status.setAttribute("role", "status");
  const dismiss = () => {
    if (note !== dialog) return;
    try { localStorage.setItem(receipt, entry.version); } catch {}
    note.close();
    note.remove();
    note = null;
  };
  close.onclick = dismiss;
  note.addEventListener("cancel", event => { event.preventDefault(); dismiss(); });
  link.addEventListener("click", () => { if (!globalThis.chrome?.webview) requestAnimationFrame(dismiss); });
  link.addEventListener("release-history.opened", dismiss);
  link.addEventListener("release-history.error", () => { status.textContent = "Could not open GitHub Releases."; });
  const footer = element("footer");
  footer.append(link, status);
  note.append(header, copy, footer);
  document.body.append(note);
  syncNote();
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
    showReleaseNote(entry, count);
  }).catch(() => {});
});
