import test from "node:test";
import assert from "node:assert/strict";

import { attachmentChipFile, attachmentMetadata, uploadAttachment } from "./attachment-upload.js";
import { createFileChip, probeFile } from "./deliverables.js";

test("attachment upload sends multipart session and file under mutation guard", async () => {
  const file = new Blob(["hello"], { type: "text/plain" });
  file.name = "note.txt";
  let request;
  const result = await uploadAttachment(file, "main", {
    token: "mutation",
    uploadID: "ocr-1",
    fetchImpl: async (url, options) => {
      request = { url, options };
      return { ok: true, json: async () => ({ path: "attachments/note.txt", bytes: 5, sha256: "abc" }) };
    },
  });
  assert.equal(request.url, "/api/attachments");
  assert.equal(request.options.headers["X-AgentB-Mutation-Token"], "mutation");
  assert.equal(request.options.body.get("session_id"), "main");
  assert.equal(request.options.body.get("upload_id"), "ocr-1");
  assert.equal(request.options.body.get("file").name, "note.txt");
  assert.deepEqual(attachmentMetadata(result), { path: "attachments/note.txt", bytes: 5, sha256: "abc" });
});

test("attachment replay chip reconstructs and marks a missing workspace file", async () => {
  const source = { path: "attachments/gone.txt", bytes: 12, sha256: "deadbeef" };
  const file = attachmentChipFile(source);
  assert.equal(file.callID, "attachment:deadbeef");
  const state = await probeFile("/api/files/attachments/gone.txt?session=main", async () => ({ ok: false, headers: new Map() }));
  const node = createFileChip({
    createElement() { return { className: "", textContent: "", disabled: false, children: [], append(...children) { this.children.push(...children); }, setAttribute() {} }; },
  }, file, state, { openFolder() {} });
  assert.equal(node.children[1].children[1].textContent, "missing");
  assert.match(node.className, /attachment-bubble/);
});
