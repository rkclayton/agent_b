import { chat, servePage } from "../page-fixture.mjs";
import { readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { expect, test } from "@playwright/test";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const tokensCSS = await readFile(new URL("../../web/css/tokens.css", import.meta.url), "utf8");
const webRoot = fileURLToPath(new URL("../../web/", import.meta.url));
const indexHTML = await readFile(new URL("../../web/index.html", import.meta.url), "utf8");

test("a switch removes Retry and the resolved offline notice before the next answer", async ({ page }) => {
  const connections = ["old", "new"].map(id => ({ id, label: id, model: "fixture" }));
  const stop = { type: "notice", key: "failed", run_id: "one", text: "offline.example",
    event: { type: "run.stopped", run_id: "one", data: { reason: "model_unreachable" } } };
  const failed = chat("main", { connection_id: "old", scratch: true, chat: [stop],
    run: { status: "idle", last_run_id: "one", last_stop_reason: "model_unreachable" },
    model_unreachable: { connection_id: "old", host: stop.text } });
  const state = main => ({ sessions: { main }, active: "main", connections, config: { agents: [{ name: "agent_b", b: "old" }], connections } });
  const fixture = await servePage({ selected: "main", state: state(failed), tree: { folders: [], chats: [{ id: "main" }] } });
  try {
    await page.goto(fixture.url + "?setup=skip");
    const retry = page.locator("#chat-retry-model");
    const warning = "The model isn't answering.";
    await expect(retry).toBeVisible();
    await expect(page.locator("#chat-status-line")).toContainText(warning);
    const switched = { ...failed, connection_id: "new", model_unreachable: null, chat: [{ ...stop, decision: "resolved" }] };
    fixture.emit({ type: "snapshot", data: state(switched) });
    await expect(retry).toBeHidden();
    await expect(page.locator("#chat-log")).not.toContainText(warning);
    await expect(page.locator("#chat-log")).toBeVisible();
  } finally {
    await fixture.close();
  }
});

test("2z1 Retry remains clickable through unreachable redraws", async ({ page }, testInfo) => {
  const session = { schema_version: 1, closed: false, created_at: "2026-10-09T00:00:00Z", label: "Retry proof", b_connection: "fixture", id: "fixture", agent_id: "agent_b", role: "b", connection_id: "fixture", complete: true, runnable: true, run: { status: "idle" }, model_unreachable: { host: "fixture" }, tools: [], messages: [], chat: [{ type: "user", key: "m1", text: "fixture request" }], timeline: [], budget: {}, activity: { completed_stages: [] } };
  const snapshot = { sessions: { fixture: session }, connections: [{ id: "fixture", label: "fixture" }], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [{ id: "fixture", label: "fixture" }] }, flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "", names: [] }, build: {} };
  await page.addInitScript(data => {
    localStorage.setItem("agentb.chat-list", JSON.stringify({ hidden: true, width: 240 }));
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "fixture", surface: { kind: "chat", key: "fixture" } }));
    globalThis.EventSource = class {
      constructor() { this.listeners = new Map(); setTimeout(() => { this.onopen?.(); for (const listener of this.listeners.get("snapshot") || []) listener({ data: JSON.stringify({ type: "snapshot", data }) }); }); }
      addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); }
      close() {}
    };
  }, snapshot);
  let probes = 0;
  await page.route("**/*", async route => {
    const url = new URL(route.request().url());
    if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
    if (url.pathname === "/api/connections/fixture/probe") { probes++; return route.fulfill({ contentType: "application/json", body: '{"status":"failed"}' }); }
    if (url.pathname === "/api/chats/tree") return route.fulfill({ contentType: "application/json", body: JSON.stringify({ folders: [], chats: [{ id: "fixture", folder: "" }] }) });
    if (url.pathname === "/api/state") return route.fulfill({ contentType: "application/json", body: JSON.stringify(snapshot) });
    if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" });
    return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") });
  });
  await page.goto("http://retry.test/chat?setup=skip&session=fixture");
  const retry = page.locator("#chat-retry-model");
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await expect(retry).toBeVisible();
    await retry.click();
    await expect.poll(() => probes).toBeGreaterThan(0);
    const box = await retry.boundingBox();
    expect(box.x).toBeGreaterThanOrEqual(0); expect(box.y).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(width); expect(box.y + box.height).toBeLessThanOrEqual(height);
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#chat-status-line"))).toEqual([]);
    await page.screenshot({ path: testInfo.outputPath(`retry-${width}.png`) });
    await page.evaluate(async () => { const bus = await import("/static/js/bus.js"); bus.reduce({ type: "config.changed", data: { config: bus.store.config } }); });
    await expect(retry).toBeVisible();
  }
  expect(probes).toBe(3);
});

test("the etched current exists only for an active run and is removed for reduced motion", async ({ page }) => {
  await page.setContent(`<style>${tokensCSS}</style><div class="etch-current"></div>`);
  const current = page.locator(".etch-current");
  await expect(current).toHaveCSS("opacity", "0");
  await page.locator("body").evaluate((body) => body.classList.add("run-active"));
  await expect(current).toHaveCSS("opacity", "0.05");
  await expect(current).not.toHaveCSS("animation-name", "none");
  await page.emulateMedia({ reducedMotion: "reduce" });
  await expect(current).toHaveCSS("display", "none");
});

