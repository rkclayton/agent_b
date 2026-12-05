const reasons = {
  binary: "Binary file · diff unavailable",
  size_limit: "Diff exceeds the capture limit",
  more_files: "More files changed · capture limit reached",
  partial_workspace: "Partial file comparison · some changes may be missing",
  unavailable: "File versions could not be verified",
};

export function renderFileChanges(document, changes, command, keepPosition) {
  const root = document.createElement("div");
  root.className = "chat-file-changes";
  if (command) {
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
