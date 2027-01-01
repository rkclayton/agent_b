import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { renderAboutPage } from "./settings-about.js";
import { splitSource } from "../../tests/split-sources.mjs";

const chat = splitSource("chat.js");
const settings = splitSource("settings.js");
const htmlSource = readFileSync(new URL("../index.html", import.meta.url), "utf8");

test("chat has no update notice, update controls, dismissal state, or update-event notice", () => {
  assert.doesNotMatch(htmlSource, /chat-update-(?:banner|copy|install|dismiss)/);
  assert.doesNotMatch(chat, /chat-update-(?:banner|copy|install|dismiss)/);
  assert.doesNotMatch(chat, /agentb\.dismissed-update/);
  assert.doesNotMatch(chat, /action: "install"/);
  assert.doesNotMatch(chat, /event\.type === "update\.changed"/);
});

test("About exposes attach-aware timestamps, release note, and operator actions", () => {
  const html = renderAboutPage({
    store: { build: { tag: "v1.4.0", commit: "abcdef0123" }, server_started_at: "2026-09-23T12:00:00Z", config: { updates: { auto_check: true } }, update: { available: true, version: "v1.5.0", notes: "Distribution release", checked_at: "2026-09-23T12:05:00Z" } },
    row: (label, control) => `<div>${label}:${control}</div>`,
    toggle: (path, label, value, hint) => `<button data-path="${path}" data-value="${value}" title="${hint}">${label}</button>`,
    html: (value) => String(value),
  });
  assert.match(html, /updates\.auto_check/);
  assert.doesNotMatch(html, /api\.github\.com/);
  assert.match(html, /v1\.5\.0 available/);
  assert.doesNotMatch(html, /Distribution release/);
  assert.match(html, /api\/release-history/);
	assert.match(html, /server started .*v1\.4\.0/);
	assert.match(html, /settings-update-checked/);
  assert.doesNotMatch(html, /checked <time/);
	assert.match(html, /data-action="check-update"/);
  assert.match(html, /data-action="install-update"/);
  assert.match(settings, /action: "install", session_id: store\.selection\?\.session_id \|\| ""/);
  const refused = renderAboutPage({
    store: { build: {}, config: { updates: {} }, update: { error: "fixture installer refusal", checked_at: "2026-09-23T12:05:00Z" } },
    row: (label, control) => `<div>${label}:${control}</div>`, toggle: () => "", html: (value) => String(value),
  });
  assert.match(refused, /fixture installer refusal/);
});

test("About carries Windows' Start when I sign in switch beside update controls", () => {
  const html = renderAboutPage({
    store: { build: {}, config: { updates: {} }, update: {} },
    signInStart: { loaded: true, enabled: true },
    row: (label, control, extra = "", hint = "") => `<div class="${extra}" title="${hint}">${label}:${control}</div>`,
    toggle: () => "",
    html: (value) => String(value),
  });
  assert.match(html, /Start when I sign in/);
  assert.match(html, /data-action="sign-in-start"/);
  assert.match(html, /role="switch" aria-checked="true"/);
  assert.match(settings, /api\("\/api\/sign-in-start", undefined, "GET"\)/);
  assert.match(settings, /stageAction\("sign-in-start"/);
  assert.match(settings, /api\("\/api\/sign-in-start", \{ enabled \}\)/);
});

test("About awaits signature verification and keeps a failed update reason visible", () => {
  const store = { build: { tag: "v1.4.0" }, config: { updates: { auto_check: false } }, update: {
    enabled: false, outcome: { ok: false, error: "Verification refused the change.", version: "v1.5.0" },
  } };
  const context = { store, row: (label, control) => `${label}${control}`, toggle: () => "", html: String };
  assert.match(renderAboutPage(context), /signature unverified/);
  store.signature = { status: "HashMismatch" };
  assert.match(renderAboutPage(context), / · unsigned<\/code>/);
  store.signature = { status: "Valid" };
  const html = renderAboutPage(context);
  assert.match(html, / · signed<\/code>/);
  assert.match(html, /Update failed<[^]*update-reason">Verification refused the change\./);
});
