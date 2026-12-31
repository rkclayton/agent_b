import { windowPath } from "./desktop-window.js";
export async function uploadAttachment(file, sessionID, options = {}) {
  const fetchImpl = options.fetchImpl || fetch;
  const form = new FormData();
  form.append("session_id", sessionID);
  if (options.uploadID) form.append("upload_id", options.uploadID);
  form.append("file", file, file.name || fallbackName(file.type));
  const response = await fetchImpl(windowPath("/api/attachments"), {
    method: "POST",
    headers: { "X-AgentB-Mutation-Token": options.token || "" },
    body: form,
  });
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
  return data;
}

export function attachmentMetadata(value) {
  return { path: value.path, bytes: value.bytes, sha256: value.sha256 };
}

export function attachmentChipFile(value) {
  return { ...value, attachment: true, callID: `attachment:${value.sha256}`, openPath: value.path, openScope: "workspace" };
}

function fallbackName(type = "") {
  const extension = { "image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp" }[type] || "";
  return `pasted-attachment${extension}`;
}
