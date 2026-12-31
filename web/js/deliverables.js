import { windowPath } from "./desktop-window.js";
import { artifactAction } from "./artifact-action.js";
import { attachArtifactPreview, canPreviewArtifact } from "./artifact-preview.js";
import { openArtifactDialog } from "./artifact-dialog.js";

export function filesFromResponse(items, recordedDelivery) {
  const delivery = recordedDelivery || (items || []).find((item) => {
    try { return item?.type === "notice" && item.event?.type === "files.delivered"; }
    catch { return false; }
  })?.event?.data;
  if (delivery?.mode === "folder") return [];
  const confirmed = new Set(delivery?.explicit ? (delivery.items || []).map(item => artifactPathKey(item.source_path)) : []);
  const final = (items || []).findLast(item => item?.type === "agent" && item.done !== false && !item.toolCallIDs?.length && typeof item.text === "string" && item.text);
  for (const path of linkedArtifacts(final?.text)) confirmed.add(path);
  const callRuns = new Map();
  for (const item of items || []) {
    try {
      if (item?.type !== "agent") continue;
      for (const callID of item.toolCallIDs || []) callRuns.set(callID, item.run_id || "");
    } catch {}
  }
  const files = new Map();
  for (const item of items || []) {
    try {
      if (item?.type !== "tool" || item.result?.ok !== true) continue;
      const recorded = item.result?.file;
      // A service route is a request argument. Only explicit download metadata
      // can turn it into a delivered file.
      const legacy = item.name === "write_file" || item.name === "edit_file";
      const recordedFiles = Array.isArray(item.result?.files) ? [recorded, ...item.result.files] : [recorded || (legacy ? { path: legacyRelativePath(item.args?.path) } : null)];
      for (const entry of recordedFiles) {
        const path = entry?.path;
        const key = artifactPathKey(path);
        if (!key || !confirmed.has(key) && !explicitResultFile(item, entry, key)) continue;
        const verified = typeof entry.sha256 === "string" && ["workspace", "approved"].includes(entry.location);
        const illustration = entry.kind === "illustration" && entry.editable === true;
        const png = illustration && item.name === "image" && recordedFiles.find(candidate =>
          candidate?.path === path.replace(/\.svg$/i, ".png") && candidate.path !== path && typeof candidate.sha256 === "string");
        files.set(verified && entry.location === "approved" ? key + ":" + entry.root_id : key, {
          path,
          bytes: Number.isFinite(entry?.bytes) ? entry.bytes : null,
          callID: item.callID || "",
          runID: item.run_id || callRuns.get(item.callID) || "",
          openScope: verified ? "recorded" : "workspace",
          openPath: path,
          ...(verified ? { sha256: entry.sha256, location: entry.location, width: entry.width, height: entry.height } : {}),
          ...(illustration ? { illustration: true } : {}),
          ...(png ? { pngPath: png.path } : {}),
        });
      }
    } catch {}
  }
  if (delivery?.mode === "both") {
    for (const item of delivery.items || []) {
      if (!item.exchange_path || !["copied", "identical"].includes(item.status)) continue;
      const file = files.get(artifactPathKey(item.source_path));
      if (!file) continue;
      if (file.sha256) {
        if (file.sha256 === item.sha256) file.exchangePath = item.exchange_path;
        continue;
      }
      file.openScope = "exchange";
      file.openPath = item.exchange_path;
    }
  }
  return [...files.values()];
}

function explicitResultFile(item, entry, key) {
  if (entry.explicit === true) return true;
  // These retained result forms describe exports, generated pictures, or screenshots.
  if (item.name === "call_service" || item.name === "image" || item.name === "shell" && entry === item.result.file) return true;
  return Array.isArray(item.args?.deliverables) && item.args.deliverables.some(path => artifactPathKey(path) === key);
}

function artifactPathKey(value) {
  if (typeof value !== "string" || /[:?#\0\r\n]/.test(value)) return "";
  return legacyRelativePath(value)?.toLowerCase() || "";
}

function linkedArtifacts(text = "") {
  const paths = new Set();
  let fence = "";
  for (const line of text.split("\n")) {
    const marker = line.trim().match(/^(?:```|~~~)/)?.[0];
    if (marker) {
      if (!fence) fence = marker;
      else if (marker === fence) fence = "";
      continue;
    }
    if (fence) continue;
    for (const match of line.matchAll(/`[^`]*`|\[[^\]\r\n]+\]\((<[^<>\r\n]+>|[^()\s]+)\)/g)) {
      if (!match[1]) continue;
      try {
        const key = artifactPathKey(decodeURIComponent(match[1].replace(/^<|>$/g, "")));
        if (key) paths.add(key);
      } catch { /* a malformed link does not name a file */ }
    }
  }
  return paths;
}

function legacyRelativePath(value) {
  if (typeof value !== "string" || !value.trim()) return "";
  const path = value.replaceAll("\\", "/");
  if (path.startsWith("/") || path.startsWith("//") || /^[a-z]:\//i.test(path)) return "";
  const parts = path.split("/").filter((part) => part && part !== ".");
  if (!parts.length || parts.some((part) => part === "..")) return "";
  return parts.join("/");
}

export function fileURL(sessionID, path, callID = "") {
  const encoded = path.split("/").map(encodeURIComponent).join("/");
  const query = new URLSearchParams();
  if (sessionID) query.set("session", sessionID);
  if (callID) { query.set("scope", "recorded"); query.set("call", callID); }
  return windowPath(`/api/files/${encoded}${query.size ? `?${query}` : ""}`);
}

export function deliveredSVGURL(sessionID, file) {
  if (!file.callID || !/\.svg$/i.test(file.path)) return "";
  const query = new URLSearchParams({ session: sessionID, call: file.callID, path: file.path });
  if (file.sha256) query.set("scope", "recorded");
  return windowPath("/api/delivered-svg?" + query);
}

export async function probeFile(url, fetcher = fetch) {
  try {
    const response = await fetcher(url, { method: "HEAD" });
    if (!response.ok) return { state: "missing", bytes: null };
    const length = Number(response.headers.get("content-length"));
    return { state: "ready", bytes: Number.isFinite(length) && length >= 0 ? length : null };
  } catch {
    return { state: "missing", bytes: null };
  }
}

export function attachmentDisplay(file = {}) {
  const basename = String(file.display_name || file.path || file.name || "attachment").split(/[\\/]/).at(-1);
  const extension = /\.([^.]+)$/.exec(String(file.path || file.name || basename))?.[1]?.toUpperCase() || "FILE";
  const pastedImage = basename === "Pasted image" || basename.toLowerCase().startsWith("pasted-attachment");
  const label = pastedImage ? "Pasted image" : basename;
  const pasted = pastedImage && file.width && file.height ? `${label} · ${file.width} × ${file.height}` : label;
  return { name: pasted, type: extension, image: file.kind === "image" || /^(PNG|JPG|JPEG|GIF|WEBP)$/.test(extension) };
}

export function createAttachmentBubble(document, file, options = {}, actions = {}) {
  const display = attachmentDisplay(file), root = document.createElement("span");
  root.className = "attachment-bubble chat-bubble";
  root.title = options.title || "";
  const preview = document.createElement(display.image ? "img" : "span");
  preview.className = display.image ? "attachment-bubble-preview" : "attachment-bubble-type";
  if (display.image) {
    preview.src = options.previewURL || fileURL(options.sessionID, file.path); preview.alt = "";
    if (display.name === "Pasted image") preview.onload = () => { name.textContent = `Pasted image · ${preview.naturalWidth} × ${preview.naturalHeight}`; };
  }
  else preview.textContent = display.type;
  const words = document.createElement("span"); words.className = "attachment-bubble-words";
  const name = document.createElement("span"); name.className = `attachment-bubble-name${actions.openFile ? " openable" : ""}`; name.textContent = display.name;
  if (actions.openFile) name.onclick = actions.openFile;
  words.append(name);
  if (options.state) { const state = document.createElement("span"); state.className = `attachment-bubble-state${options.alarm ? " alarm" : ""}`; state.textContent = options.state; words.append(state); }
  root.append(preview, words);
  if (options.removable && actions.remove) { const remove = document.createElement("button"); remove.type = "button"; remove.className = "attachment-bubble-remove"; remove.textContent = "×"; remove.setAttribute("aria-label", `Remove ${display.name}`); remove.onclick = actions.remove; root.append(remove); }
  if (actions.openFolder) { const folder = document.createElement("a"); folder.className = "file-chip-folder"; folder.innerHTML = FOLDER_GLYPH; folder.title = "folder"; folder.ariaLabel = "folder"; folder.href = "#"; folder.onclick = (event) => { event.preventDefault(); return actions.openFolder(); }; root.append(folder); }
  return root;
}

const FOLDER_GLYPH =
  '<svg viewBox="0 0 16 12" width="13" height="10" aria-hidden="true" focusable="false"><path d="M1 2.5V10.5a.5.5 0 0 0 .5.5h13a.5.5 0 0 0 .5-.5V4a.5.5 0 0 0-.5-.5H7.2L5.9 1.8a.5.5 0 0 0-.4-.3H1.5a.5.5 0 0 0-.5.5z" fill="none" stroke="currentColor" stroke-width="1" stroke-linejoin="round"/></svg>';

// The same document types the server's /api/open-file opens; anything whose
// default action runs it (scripts, executables) offers only its folder.
const OPENABLE = new Set([".xlsx", ".docx", ".pptx", ".pdf", ".txt", ".md", ".json", ".log", ".png", ".jpg", ".jpeg", ".gif", ".webp"]);
function openableFile(path = "") {
  const match = /\.[^./\\]+$/.exec(String(path).toLowerCase());
  return !!match && OPENABLE.has(match[0]);
}

export function createDeliveredFile(document, file, status, actions, url, svg = false) {
  const root = document.createElement("div");
  const { name, type, image } = attachmentDisplay(file);
  const missing = status.state === "missing";
  const previewURL = url + (url.includes("?") ? "&" : "?") + (svg ? "preview=1" : "raster=1");
  root.className = `chat-delivered-file${image || svg ? " chat-delivered-image" : ""}${svg ? " chat-delivered-svg" : ""}${missing ? " missing" : ""}`;
  const icon = document.createElement("span");
  icon.className = "chat-delivered-icon";
  const words = document.createElement("div"), title = document.createElement("div"), detail = document.createElement("div");
  words.className = "chat-delivered-words";
  title.className = "chat-delivered-name";
  title.textContent = name;
  title.title = file.path;
  detail.className = "chat-delivered-detail";
  const kind = file.illustration ? "Offline illustration" : image || svg ? "Image" : /^(CSV|XLS|XLSX|TSV)$/.test(type) ? "Spreadsheet" : /^(ZIP|7Z|TAR|GZ)$/.test(type) ? "Archive" : openableFile(file.path) ? "Document" : "File";
  const location = file.location === "workspace" ? "Chat folder" : file.location === "approved" ? "Approved folder" : "";
  const description = [file.illustration ? kind : location || kind, formatBytes(status.bytes ?? file.bytes), file.exchangePath ? "Exchange copy confirmed" : ""].filter(Boolean).join(" · ");
  detail.textContent = missing ? (file.sha256 ? "Location unverified" : "No longer on disk") : description;
  icon.textContent = type;
  words.append(title, detail);
  if (image || svg) {
    title.title = title.textContent;
    root.append(words);
  } else {
    root.append(icon, words);
  }
  if (!missing) {
    const controls = document.createElement("div");
    controls.className = "chat-delivered-actions";
    if (status.state === "ready") {
      const download = document.createElement("a");
      download.href = url;
      download.download = name;
      artifactAction(download, svg ? "Download SVG" : "Download", "↓");
      controls.append(download);
      if (image || svg) {
        const expand = document.createElement("button");
        expand.type = "button";
        artifactAction(expand, "View full size", "⤢");
        expand.onclick = () => {
          const { body } = openArtifactDialog(document, expand, name);
          const fullSize = document.createElement("img");
          fullSize.className = "artifact-dialog-image";
          fullSize.alt = name;
          fullSize.src = previewURL;
          body.append(fullSize);
        };
        controls.append(expand);
      }
      if (svg && file.illustration) {
        if (actions.editIllustration) {
          const edit = document.createElement("button");
          edit.type = "button";
          artifactAction(edit, "Edit illustration", "✎");
          edit.onclick = actions.editIllustration;
          controls.append(edit);
        }
        const png = document.createElement(actions.pngURL ? "a" : "button");
        png.textContent = "PNG";
        png.setAttribute("aria-label", "Download PNG");
        if (actions.pngURL) {
          png.href = actions.pngURL;
          png.download = name.replace(/\.svg$/i, ".png");
        } else {
          png.type = "button";
          png.onclick = async () => {
            png.disabled = true;
            try { await downloadIllustrationPNG(document, previewURL, name); }
            catch { detail.textContent = `${description} · PNG export unavailable`; }
            finally { png.disabled = false; }
          };
        }
        controls.append(png);
      }
    }
    for (const [label, click] of [["Open", openableFile(file.path) && actions.openFile], ["Show in folder", actions.openFolder]]) {
      if (!click) continue;
      const button = document.createElement("button");
      button.type = "button";
      artifactAction(button, label, label === "Open" ? "↗" : "▱");
      button.onclick = click;
      controls.append(button);
    }
    if (!svg && status.state === "ready" && canPreviewArtifact(file.path)) {
      const expand = document.createElement("button");
      expand.type = "button";
      expand.textContent = "Expand";
      expand.setAttribute("aria-label", `Expand ${name}`);
      controls.append(expand);
      root.disposePreview = attachArtifactPreview(document, root, name, url, expand, actions.repaint);
    }
    root.append(controls);
  }
  if ((image || svg) && status.state === "ready") {
    const preview = document.createElement("img");
    preview.className = svg ? "chat-image-preview chat-svg-preview" : "chat-image-preview";
    preview.loading = "lazy";
    preview.alt = name;
    preview.onerror = () => {
      preview.remove();
      detail.textContent = `${description} · Preview unavailable`;
    };
    const sizeFrame = (width, height) => {
      if (width > 0 && height > 0) {
        root.style.setProperty("--image-width", width + "px");
        root.style.setProperty("--image-ratio", String(width / height));
        root.classList.add("image-sized");
      }
    };
    sizeFrame(file.width, file.height);
    preview.onload = () => {
      detail.textContent = `${description} · ${preview.naturalWidth} × ${preview.naturalHeight}`;
      sizeFrame(preview.naturalWidth, preview.naturalHeight);
    };
    preview.src = previewURL;
    root.append(preview);
  }
  return root;
}

async function downloadIllustrationPNG(document, url, name) {
  const image = document.createElement("img");
  image.src = url;
  await image.decode();
  if (!image.naturalWidth || !image.naturalHeight || image.naturalWidth > 2048 || image.naturalHeight > 2048) throw new Error("Unexpected illustration size");
  const canvas = document.createElement("canvas");
  canvas.width = image.naturalWidth;
  canvas.height = image.naturalHeight;
  canvas.getContext("2d").drawImage(image, 0, 0);
  const blob = await new Promise(resolve => canvas.toBlob(resolve, "image/png"));
  if (!blob) throw new Error("PNG export failed");
  const link = document.createElement("a");
  link.download = name.replace(/\.svg$/i, ".png");
  link.href = URL.createObjectURL(blob);
  link.click();
  requestAnimationFrame(() => URL.revokeObjectURL(link.href));
}

export function createFileChip(document, file, status, actions, presentation = {}) {
  if (file.attachment) return createAttachmentBubble(document, file, { sessionID: presentation.sessionID, state: status?.state === "missing" ? "missing" : presentation.state, alarm: presentation.alarm, title: presentation.title || file.note || file.outcome }, actions);
  const root = document.createElement("div");
  root.className = `file-chip${status?.state === "missing" ? " missing" : ""}`;
  const name = document.createElement("span");
  name.className = "file-chip-name";
  name.textContent = file.path.split("/").at(-1);
  name.title = file.path;
  const size = document.createElement("span");
  size.className = "file-chip-size";
  size.textContent = status?.state === "missing" ? "missing" : formatBytes(status?.bytes ?? file.bytes);
  root.append(name, size);
  // a delivered document opens with the operator's default
  // application from its name; the folder is a glyph, "folder" on hover.
  if (status?.state !== "missing" && actions.openFile && openableFile(file.path)) {
    name.className = "file-chip-name openable";
    name.title = `open ${file.path}`;
    name.onclick = (event) => {
      event?.preventDefault?.();
      return actions.openFile();
    };
  }
  if (status?.state !== "missing") {
    const folder = document.createElement("a");
    folder.className = "file-chip-folder";
    folder.innerHTML = FOLDER_GLYPH;
    folder.title = "folder";
    folder.ariaLabel = "folder";
    folder.href = "#";
    folder.onclick = (event) => {
      event.preventDefault();
      return actions.openFolder();
    };
    root.append(folder);
  }
  return root;
}

export function formatBytes(value) {
  if (!Number.isFinite(value) || value < 0) return "size unknown";
  if (value < 1024) return `${value} B`;
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(value < 10 * 1024 ? 1 : 0)} KiB`;
  return `${(value / (1024 * 1024)).toFixed(value < 10 * 1024 * 1024 ? 1 : 0)} MiB`;
}
