const reasons = {
  binary: "Binary file · diff unavailable",
  size_limit: "Diff exceeds the capture limit",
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
      notice.textContent = reasons[change.status] || reasons.unavailable;
      item.append(notice);
    }
    if (change.diff) {
      // The filename is already the heading. Keep the patch's file headers
      // in the durable receipt and use the available chat space for its hunks.
      const lines = change.diff.split("\n").slice(2);
      const previewLines = 8;
      if (lines.length) item.append(diffLines(document, lines.slice(0, previewLines)));
      else {
        const empty = document.createElement("div");
        empty.className = "chat-file-change-note";
        empty.textContent = change.diff.startsWith("--- /dev/null") ? "Empty file created" : "Empty file removed";
        item.append(empty);
      }
      if (lines.length > previewLines) {
        const details = document.createElement("details");
        const summary = document.createElement("summary");
        summary.textContent = "Show full change";
        summary.addEventListener("click", () => keepPosition(summary));
        details.addEventListener("toggle", () => {
          summary.textContent = details.open ? "Show less" : "Show full change";
          if (details.open && details.children.length === 1) details.append(diffLines(document, lines.slice(previewLines)));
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
