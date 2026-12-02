import { store, subscribe } from "./bus.js";

const versionPattern = /^v\d+\.\d+\.\d+$/;
const receipt = "agentb.release-notes-seen";
const historyURL = "/static/release-notes.html";
let handledVersion;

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
  const note = element("aside");
  note.className = "release-note";
  note.setAttribute("aria-label", "Release notes");
  const header = element("header");
  const close = element("button", "×");
  close.type = "button";
  close.setAttribute("aria-label", "Close release notes");
  header.append(element("strong", `Updated to ${entry.version}`), close);
  const copy = element("div");
  copy.className = "release-note-copy";
  if (skipped > 1) copy.append(element("p", `${skipped} versions since you last updated`));
  const bullets = element("ul");
  bullets.append(...entry.bullets.map(bullet => element("li", bullet)));
  copy.append(bullets);
  const link = element("a", "All release notes");
  link.href = historyURL;
  const dismiss = () => {
    try { localStorage.setItem(receipt, entry.version); } catch {}
    note.remove();
  };
  close.onclick = dismiss;
  link.addEventListener("click", dismiss);
  note.append(header, copy, link);
  document.body.append(note);
}

subscribe((_state, event) => {
  if (!['snapshot', 'update.changed'].includes(event.type) || store.replay) return;
  const version = store.build?.tag;
  const outcome = store.update?.outcome;
  if (!versionPattern.test(version || "") || handledVersion === version || outcome?.ok !== true || outcome.version !== version ||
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
