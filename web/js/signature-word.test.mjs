import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { splitSource } from "../../tests/split-sources.mjs";

const settings = splitSource("settings.js");
const security = await readFile(new URL("./settings-security.js", import.meta.url), "utf8");
const about = await readFile(new URL("./settings-about.js", import.meta.url), "utf8");

test("Settings shows the signature word and has no signing controls or API", () => {
  const source = settings + security;
  assert.doesNotMatch(source, /\/api\/signing|Create certificate|Import certificate|Sign application|Verify signatures|signing-pfx|signing-password/);
  assert.match(about, /signatureWord/);
  assert.match(about, /"signed" : "unsigned"/);
});
