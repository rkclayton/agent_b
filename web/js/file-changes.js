import { formatBytes } from "./deliverables.js";

const reasons = {
  binary: "Binary file · diff unavailable",
  // item 36k: only a file that was not compared at all is a notice, with its size
  direct_size_limit: "File over 32 MiB · not compared",
  size_limit: "File over 64 KiB · not compared",
  more_files: "More files changed · capture limit reached",
  partial_workspace: "Partial file comparison · some changes may be missing",
  unavailable: "File versions could not be verified",
};

// item 36c: an incomplete comparison is a fact about the folder, not a change. A result shows
// only its changed files; the comparison's line, with its two numbers, is drawn at most once a
// chat (partialNote decides), beside a real change.
export function changedFiles(changes) {
  return Array.isArray(changes) ? changes.filter((change) => change?.status !== "partial_workspace") : [];
}

export function changeDetail(entry, content = entry.content || "") {
  const diffs = changedFiles(entry.result?.file_changes).flatMap(change => change.diff ? [change.diff] : []);
  if (!diffs.length) return { args: entry.args, content };
  const code = new Set(diffs.flatMap(diff => diff.split("\n").slice(2)
    .filter(line => /^[+-]/.test(line)).map(line => line.slice(1).trim()).filter(Boolean)));
  const args = Object.fromEntries(Object.entries(entry.args || {}).filter(([key, value]) => {
    if (["old_string", "new_string", "content", "patch", "source"].includes(key)) return false;
    return key !== "command" || typeof value !== "string" || !Array.from(code).some(line => line.length > 2 && value.includes(line));
  }));
  const summary = String(content).split("\n").filter(line => {
    const trimmed = line.trim();
    return !code.has(trimmed) && !code.has(trimmed.slice(1).trim()) && !/^(?:@@ |--- |\+\+\+ )/.test(trimmed);
  }).join("\n").trim();
  return { args, content: summary };
}

export function partialComparison(changes) {
  const partial = Array.isArray(changes) ? changes.find((change) => change?.status === "partial_workspace") : null;
  if (!partial) return null;
  const watched = Number.isInteger(partial.watched) ? partial.watched : 0, of = Number.isInteger(partial.of) ? partial.of : 0;
  return { key: `${watched}/${of}/${partial.at_least ? 1 : 0}`, line: of ? `Compared ${watched} of ${partial.at_least ? "at least " : ""}${of} files; changes to the others are not shown` : reasons.partial_workspace };
}

// one chat's memory of the comparison line: the result it was drawn under, decided once each,
// and the numbers last drawn; a result is redrawn the same way after the view is rebuilt
export function partialNoteMemory(limit = 512) {
  const decided = new Map();
  let last = "";
  return (itemKey, partial) => {
    if (!partial) return false;
    if (decided.has(itemKey)) return decided.get(itemKey);
    const show = partial.key !== last;
    if (show) last = partial.key;
    decided.set(itemKey, show);
    if (decided.size > limit) decided.delete(decided.keys().next().value);
    return show;
  };
}

export function renderFileChanges(document, changes, command, keepPosition, partialLine = "") {
  const root = document.createElement("div");
  root.className = "chat-file-changes";
  changes = changedFiles(changes);
  if (command && changes.length) {
    const label = document.createElement("div");
    label.className = "chat-file-change-note";
    label.textContent = "Folder changes observed during command";
    root.append(label);
  }
  for (const change of changes) {
    const item = document.createElement("section");
    item.className = "chat-file-change";
    if (change.path) {
      const path = document.createElement("strong");
      path.textContent = change.path;
      item.append(path);
    }
    if (change.status) {
      const notice = document.createElement("div");
      notice.className = "chat-file-change-note";
      const size = Number(change.bytes) > 0 ? ` · ${formatBytes(Number(change.bytes))}` : "";
      notice.textContent = (reasons[change.status] || reasons.unavailable) + size;
      item.append(notice);
    }
    if (change.diff) {
      // The filename is already the heading. Keep the patch's file headers
      // in the durable receipt and use the available chat space for its hunks.
      const lines = change.diff.split("\n").slice(2);
      const created = change.diff.startsWith("--- /dev/null");
      const counted = changeCountLine(change, lines, created);
      if (counted) {
        const note = document.createElement("div");
        note.className = "chat-file-change-note";
        note.textContent = counted;
        item.append(note);
      }
      const { shown, hidden } = diffPreview(lines);
      if (lines.length) item.append(diffLines(document, shown));
      else {
        const empty = document.createElement("div");
        empty.className = "chat-file-change-note";
        empty.textContent = created ? "Empty file created" : "Empty file removed";
        item.append(empty);
      }
      if (hidden.length) {
        const details = document.createElement("details");
        const summary = document.createElement("summary");
        const more = `Show ${hidden.length} more ${hidden.length === 1 ? "line" : "lines"}`;
        summary.textContent = more;
        summary.addEventListener("click", () => keepPosition(summary));
        details.addEventListener("toggle", () => {
          summary.textContent = details.open ? "Show less" : more;
          if (details.open && details.children.length === 1) details.append(diffLines(document, hidden));
        });
        details.append(summary);
        item.append(details);
      }
    }
    root.append(item);
  }
  if (partialLine && changes.length) {
    const note = document.createElement("div");
    note.className = "chat-file-change-note";
    note.textContent = partialLine;
    root.append(note);
  }
  return root;
}

// item 36k (f): a change of twenty lines or fewer is drawn whole; a longer one shows its first
// twelve and a control for the rest, which is then always nine lines or more
export function diffPreview(lines) {
  return lines.length <= 20 ? { shown: lines, hidden: [] } : { shown: lines.slice(0, 12), hidden: lines.slice(12) };
}

// item 36k (g): a new file says its length; a change cut at its limit gives both counts and
// how many of its lines were kept
export function changeCountLine(change, lines, created = String(change?.diff || "").startsWith("--- /dev/null")) {
  const added = Number(change?.added) || 0, removed = Number(change?.removed) || 0;
  if (created && added) return `New file · ${added} ${added === 1 ? "line" : "lines"}${change.cut ? ` · first ${lines.length} kept` : ""}`;
  if (change?.cut) return `+${added} \u2212${removed} lines · first ${lines.length} kept`;
  return "";
}

function diffLines(document, lines) {
  const pre = document.createElement("pre");
  for (const line of lines) {
    const row = document.createElement("span");
    if (line.startsWith("@@")) row.className = "file-diff-heading";
    else if (line.startsWith("+")) row.className = "file-diff-added";
    else if (line.startsWith("-")) row.className = "file-diff-removed";
    row.textContent = line;
    pre.append(row, document.createTextNode("\n"));
  }
  return pre;
}
