import { mkdir, readFile, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { expect, test } from "@playwright/test";
import { decodePNG } from "../png.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const chatCSS = await readFile(new URL("../../web/css/chat.css", import.meta.url), "utf8");

const tokensCSS = await readFile(new URL("../../web/css/tokens.css", import.meta.url), "utf8");
const webRoot = fileURLToPath(new URL("../../web/", import.meta.url));
const indexHTML = await readFile(new URL("../../web/index.html", import.meta.url), "utf8");

test("32q title bar fade keeps the etching and caption contrast", async ({ page }) => {
  const session = { id: "fixture", label: "Chat", agent_id: "agent_b", agent_name: "Fixture", complete: true, runnable: true, run: { status: "idle" }, chat: [], activity: {} };
  const snapshot = { sessions: { fixture: session }, connections: [], config: { agents: [{ name: "agent_b", b: "fixture" }] }, profiles: { active: "Fixture", names: ["Fixture"] }, flow: { stages: [], edges: [] } };
  const presses = [];
  await page.addInitScript(data => {
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "fixture", surface: { kind: "chat", key: "fixture" } }));
    globalThis.EventSource = class {
      addEventListener(type, receive) {
        if (type !== "snapshot") return;
        globalThis.setFixtureRun = (status) => { data.sessions.fixture.run = { status, run_id: "fixture-run" }; receive({ data: JSON.stringify({ type: "snapshot", data }) }); };
        setTimeout(() => globalThis.setFixtureRun("idle"));
      }
      close() {}
    };
  }, snapshot);
  await page.route("**/*", (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
    if (path === "/api/state") return route.fulfill({ json: snapshot });
    if (path === "/api/chats/tree") return route.fulfill({ json: { folders: [], chats: [{ id: "fixture", folder: "" }] } });
    if (path === "/api/host-window") { presses.push(route.request().postDataJSON().action); return route.fulfill({ json: {} }); }
    if (path.startsWith("/api/")) return route.fulfill({ json: {} });
    return route.fulfill({ path: webRoot + path.replace(/^\/static\//, "") });
  });
  await page.goto("http://titlebar.test/chat?setup=skip&session=fixture");
  await expect(page.locator(".shell-window-title")).toHaveText("Agent_b - Chat");
  await expect(page.locator(".shell-session-title")).toHaveText("Fixture");
  await page.evaluate(() => document.fonts.ready);
  const evidence = process.env.AGENTB_TITLEBAR_PROOF;
  const dir = "logs/evidence/rel-1.62.310";
  if (evidence) await mkdir(dir, { recursive: true });
  const colors = (value) => value.match(/\d+(?:\.\d+)?/g).slice(0, 3).map(Number);
  const luminance = (rgb) => rgb.map(x => x / 255).map(x => x <= .04045 ? x / 12.92 : ((x + .055) / 1.055) ** 2.4)
    .reduce((sum, x, index) => sum + x * [.2126, .7152, .0722][index], 0);
  const report = {};
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await expect(page.locator(".shell-chat-title")).toBeVisible();
    const observed = await page.evaluate(() => {
      const shell = document.querySelector(".window-titlebar");
      const layer = getComputedStyle(document.body, "::before");
      const style = getComputedStyle(shell);
      const pieces = [...shell.querySelectorAll(".shell-window-title, .shell-session-title, .shell-window-control-glyph")];
      return { background: style.background, image: style.backgroundImage, height: shell.clientHeight,
        unclipped: [...shell.querySelectorAll(".shell-chat-title, .shell-session-title")].every(node => node.scrollWidth <= node.clientWidth + 1),
        etch: Object.fromEntries([...layer].map(name => [name, layer.getPropertyValue(name)])),
        pieces: pieces.map(node => { const { x, y, width, height } = node.getBoundingClientRect();
          return { x, y, width, height, color: getComputedStyle(node).color, text: node.textContent || node.parentElement.dataset.action }; }) };
    });
    expect(observed.height).toBe(32);
    expect(observed.unclipped).toBe(true);
    const clip = { x: 0, y: 0, width, height: observed.height };
    if (evidence) await page.screenshot({ clip, path: `${dir}/${evidence}-${width}.png` });
    const cover = await page.addStyleTag({ content: ".shell-window-title,.shell-session-title,.shell-window-control-glyph{visibility:hidden!important}" });
    const pixels = decodePNG(await page.screenshot({ clip })).data;
    await cover.evaluate(node => node.remove());
    const contrasts = {};
    for (const { x, y, width: w, height: h, color, text } of observed.pieces) {
      expect(w).toBeGreaterThan(0);
      expect(x + w).toBeLessThanOrEqual(width + 1);
      let lightest = 0;
      for (let row = Math.ceil(y); row < Math.floor(y + h); row++) for (let col = Math.ceil(x); col < Math.floor(x + w); col++) {
        const at = 4 * (row * width + col);
        lightest = Math.max(lightest, luminance(Array.from(pixels.subarray(at, at + 3))));
      }
      const foreground = luminance(colors(color).map(value => value * (1 - Number(observed.etch.opacity))));
      const ratio = (foreground + .05) / (lightest + .05);
      contrasts[text] = ratio;
    }
    report[width] = { ...observed, contrasts };
  }
  if (evidence) await writeFile(`${dir}/${evidence}.json`, JSON.stringify(report, null, 2));
  const gradient = "linear-gradient(90deg, rgb(13, 16, 20) 0%, rgb(13, 16, 20) 35%, rgb(14, 34, 25) 70%, rgb(18, 53, 36) 100%)";
  if (evidence === "before") return;
  for (const [width, observed] of Object.entries(report)) {
    expect(observed.image).toBe(gradient);
    expect(observed.etch["background-image"]).toBe('url("http://titlebar.test/static/assets/etching.png")');
    for (const [text, ratio] of Object.entries(observed.contrasts)) expect(ratio, `${width}px ${text}`).toBeGreaterThanOrEqual(4.5);
  }
  if (evidence === "after") {
    const baseline = JSON.parse(await readFile(`${dir}/before.json`, "utf8"));
    const ordered = (style) => JSON.stringify(style, Object.keys(style).sort());
    for (const width of Object.keys(report)) expect(ordered(report[width].etch)).toBe(ordered(baseline[width].etch));
  }
  await page.evaluate(() => globalThis.setFixtureRun("running"));
  await expect(page.locator("body")).toHaveClass(/\brun-active\b/);
  for (const wait of [0, 180]) {
    if (wait) await page.waitForTimeout(wait);
    const active = await page.locator(".window-titlebar").evaluate(node => { const style = getComputedStyle(node); return { image: style.backgroundImage, animation: style.animationName }; });
    expect(active).toEqual({ image: gradient, animation: "none" });
  }
  expect(await page.locator(".window-titlebar").evaluate(node => getComputedStyle(node).getPropertyValue("app-region"))).toBe("drag");
  const captions = ["minimize", "maximize", "close"];
  for (const action of captions) await page.locator(`.shell-window-control.${action}`).click();
  await expect.poll(() => presses.filter(action => captions.includes(action))).toEqual(captions);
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

test("2qm tight edges themed scrollbars stacked paperclip and four-pixel handle", async ({ page }) => {
  await page.setViewportSize({ width: 1400, height: 800 });
  await page.setContent(`<style>${tokensCSS}\n${chatCSS}</style>
    <div class="chat-page">
      <header class="app-shell"></header><div class="chat-budget"></div>
      <main id="chat-log" class="chat-log"><section class="chat-entry"><div class="chat-speaker">agent</div><div class="chat-content">line</div></section></main>
      <footer id="chat-composer" class="chat-composer">
        <div id="chat-resize-handle" class="chat-resize-handle"></div>
        <div class="chat-composer-row"><div class="chat-input-wrap"><textarea></textarea><span class="chat-input-actions">
          <span class="chat-attach-wrap"><button id="chat-attach" class="chat-attach composer-control">attach</button></span>
          <button id="chat-mic" class="chat-mic composer-control">mic</button><button class="composer-control">send</button>
        </span></div></div>
      </footer>
    </div>`);
  const measured = await page.evaluate(() => {
    const log = document.querySelector("#chat-log"), row = document.querySelector(".chat-entry"), composer = document.querySelector("#chat-composer");
    const textarea = document.querySelector("textarea"), attach = document.querySelector("#chat-attach"), mic = document.querySelector("#chat-mic"), handle = document.querySelector("#chat-resize-handle");
    const rowBox = row.getBoundingClientRect(), attachBox = attach.getBoundingClientRect(), micBox = mic.getBoundingClientRect();
    const rowStyle = getComputedStyle(row), composerStyle = getComputedStyle(composer);
    const scrollbar = getComputedStyle(log, "::-webkit-scrollbar"), track = getComputedStyle(log, "::-webkit-scrollbar-track"), thumb = getComputedStyle(log, "::-webkit-scrollbar-thumb");
    return {
      today: { rowHorizontal: 12, rowVertical: 8, composerSide: 8 },
      rowPadding: [parseFloat(rowStyle.paddingTop), parseFloat(rowStyle.paddingRight), parseFloat(rowStyle.paddingBottom), parseFloat(rowStyle.paddingLeft)],
      composerSide: [parseFloat(composerStyle.paddingLeft), parseFloat(composerStyle.paddingRight)],
      rowEdgeGaps: [rowBox.left, innerWidth - rowBox.right],
      scrollbar: { width: scrollbar.width, track: track.backgroundColor, thumb: thumb.backgroundColor, radius: thumb.borderRadius, standard: getComputedStyle(log).scrollbarColor },
      composerScrollbarWidth: getComputedStyle(textarea, "::-webkit-scrollbar").width,
      controls: { attach: [attachBox.width, attachBox.height], mic: [micBox.width, micBox.height], x: Math.abs((attachBox.left + attachBox.right - micBox.left - micBox.right) / 2), gap: micBox.top - attachBox.bottom },
      handle: { height: handle.getBoundingClientRect().height, cursor: getComputedStyle(handle).cursor }
    };
  });
  expect(measured.rowPadding[1]).toBeLessThanOrEqual(measured.today.rowHorizontal * .75);
  expect(measured.rowPadding[3]).toBeLessThanOrEqual(measured.today.rowHorizontal * .75);
  expect(measured.rowPadding[0]).toBeLessThanOrEqual(measured.today.rowVertical * .75);
  expect(measured.rowPadding[2]).toBeLessThanOrEqual(measured.today.rowVertical * .75);
  expect(Math.max(...measured.composerSide)).toBeLessThanOrEqual(measured.today.composerSide * .75);
  expect(Math.max(...measured.rowEdgeGaps)).toBeLessThanOrEqual(4);
  expect(measured.scrollbar).toEqual({ width: "6px", track: "rgb(13, 16, 20)", thumb: "rgb(112, 125, 139)", radius: "0px", standard: "rgb(112, 125, 139) rgb(13, 16, 20)" });
  expect(measured.composerScrollbarWidth).toBe("6px");
  expect(measured.controls.attach).toEqual(measured.controls.mic);
  expect(measured.controls.x).toBeLessThanOrEqual(.5);
  expect(measured.controls.gap).toBeGreaterThanOrEqual(0);
  expect(measured.controls.gap).toBeLessThanOrEqual(4);
  expect(measured.handle).toEqual({ height: 4, cursor: "row-resize" });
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

test("an available update never enters chat and leaves only the four-pixel resize handle 2t7", async ({ browser }) => {
  const session = { schema_version: 1, complete: true, id: "chat-1", label: "Update proof", agent_id: "agent_b", role: "b", connection_id: "fixture", b_connection: "fixture", created_at: "2026-10-09T00:00:00Z", run: { status: "idle" }, tools: [], messages: [], budget: {}, activity: { completed_stages: [] }, timeline: [], chat: [], runnable: true, closed: false };
  const update = { enabled: true, available: true, version: "v9.9.9", installing: false };
  const snapshot = { sessions: { [session.id]: session }, connections: [{ id: "fixture", label: "fixture" }], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [{ id: "fixture", label: "fixture" }] }, flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "", names: [] }, build: {}, update };
  const context = await browser.newContext({ viewport: { width: 1280, height: 975 } });
  await context.addInitScript(({ data }) => {
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "chat-1", surface: { kind: "chat", key: "chat-1" } }));
    class FixtureEvents { constructor() { this.listeners = new Map(); globalThis.fixtureEvents = this; setTimeout(() => { const event = { data: JSON.stringify({ type: "snapshot", data }) }; for (const listener of this.listeners.get("snapshot") || []) listener(event); }); } addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); } emit(type, payload) { const event = { data: JSON.stringify({ type, data: payload }) }; for (const listener of this.listeners.get(type) || []) listener(event); } close() {} }
    globalThis.EventSource = FixtureEvents; globalThis.chrome = { webview: {} };
  }, { data: snapshot });
  const page = await context.newPage();
  await page.route("**/*", async (route) => { const request = route.request(), url = new URL(request.url()); if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML }); if (url.pathname === "/api/chats/tree") return route.fulfill({ contentType: "application/json", body: JSON.stringify({ folders: [], chats: [{ id: "chat-1", folder: "" }] }) }); if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" }); return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") }); });
  await page.goto("http://localhost:59999/chat?setup=skip&session=chat-1", { waitUntil: "domcontentloaded" });
  await expect(page.locator("#chat-composer")).toBeVisible();
  await expect(page.locator("[id^=chat-update-]")).toHaveCount(0);
  for (const width of [304, 1280, 1920]) {
    await page.setViewportSize({ width, height: 975 });
    const measurement = await page.evaluate(() => {
      const handle = document.querySelector("#chat-resize-handle");
      const row = document.querySelector(".chat-composer-row");
      const handleBox = handle.getBoundingClientRect();
      const rowBox = row.getBoundingClientRect();
      return { height: handleBox.height, between: rowBox.top - handleBox.bottom };
    });
    expect(measurement).toEqual({ height: 4, between: 0 });
  }
  const before = await page.evaluate(() => document.querySelector("#chat-notice")?.textContent || "");
  await page.evaluate(() => globalThis.fixtureEvents.emit("update.changed", { enabled: true, available: true, version: "v9.9.9", installing: true }));
  expect(await page.evaluate(() => document.querySelector("#chat-notice")?.textContent || "")).toBe(before);
  const refusal = 'installer signature verification failed: payload signer "CN=Agent_b Disposable Test Signing" is not the pinned AgentB release key';
  await page.evaluate((reason) => globalThis.fixtureEvents.emit("update.changed", { enabled: true, available: true, version: "v9.9.9", installing: false, error: reason }), refusal);
  expect(await page.evaluate(() => document.querySelector("#chat-notice")?.textContent || "")).toBe(before);
  expect(await page.evaluate(() => document.querySelector("#chat-notice")?.classList.contains("alarm") || false)).toBe(false);
  await context.close();
});

test("32u packaged patch notes follow a finished upgrade once", async ({ browser }, testInfo) => {
  const tag = "v9.9.5";
  const latest = { version: tag, date: "2026-12-01", bullets: ["Fixture notes.", "Another change."] };
  const notes = [latest, ...[4, 3, 2].map(n => ({ ...latest, version: `v9.9.${n}` }))];
  const session = { id: "fixture", label: "Fixture", agent_id: "agent_b", role: "b", complete: true, runnable: true, run: { status: "idle" }, chat: [] };
  const snapshot = { sessions: { fixture: session }, config: { agents: [{ name: "agent_b", b: "fixture" }] }, build: { tag }, update: {}, flow: { stages: [], edges: [] } };
  const launch = async (from, storageState, hideList = false) => {
    const context = await browser.newContext({ storageState });
    const page = await context.newPage();
    await page.addInitScript(({ data, hideList }) => {
      if (hideList) localStorage.setItem("agentb.chat-list", JSON.stringify({ hidden: true }));
      sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "fixture", surface: { kind: "chat", key: "fixture" } }));
      globalThis.EventSource = class {
        constructor() { this.listeners = {}; setTimeout(() => this.emit("snapshot", data)); globalThis.notesEvents = this; }
        addEventListener(type, receive) { (this.listeners[type] ||= []).push(receive); }
        emit(type, payload) { for (const receive of this.listeners[type] || []) receive({ data: JSON.stringify({ type, data: payload }) }); }
        close() {}
      };
    }, { data: { ...snapshot, update: { outcome: { ok: true, version: tag, from } } }, hideList });
    await page.route("**/*", route => {
      const url = new URL(route.request().url());
      if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
      if (url.pathname === "/static/release-notes.json") return route.fulfill({ json: notes });
      if (url.pathname === "/static/release-notes.html") return route.fulfill({ contentType: "text/html", body: "<h1>Release notes</h1>" });
      if (url.pathname.startsWith("/api/")) return route.fulfill({ json: url.pathname === "/api/repositories" ? [] : {} });
      return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") });
    });
    await page.goto("http://release-notes.test/chat?setup=skip&session=fixture");
    await expect(page.locator("#chat-task")).toBeVisible();
    return { page, context, note: page.locator(".release-note") };
  };
  const fresh = await launch("");
  try {
    await expect(fresh.note).toBeHidden();
    await fresh.page.locator("#chat-task").focus();
    await fresh.page.evaluate(({ tag }) => globalThis.notesEvents.emit("update.changed", { outcome: { ok: true, version: tag, from: "v9.9.4" } }), { tag });
    await expect(fresh.note.getByText(`Updated to ${tag}`)).toBeVisible();
    await expect(fresh.page.locator("#chat-task")).toBeFocused();
    await expect(fresh.note.locator("li")).toHaveText(latest.bullets);
    await expect(fresh.note.getByText(/versions since/)).toHaveCount(0);
    await fresh.page.evaluate(() => { document.querySelector("#chat-pending-approval").hidden = false; });
    await expect(fresh.note).toBeHidden();
    await fresh.page.evaluate(() => { document.querySelector("#chat-pending-approval").hidden = true; });
    await fresh.note.getByRole("button", { name: "Close release notes" }).click();
    const restarted = await launch("v9.9.4", await fresh.context.storageState());
    try { await expect(restarted.note).toBeHidden(); } finally { await restarted.context.close(); }
  } finally { await fresh.context.close(); }
  const skipped = await launch("v9.9.2");
  try {
    await expect(skipped.note.getByText("3 versions since you last updated")).toBeVisible();
    for (const [width, height] of [[304,254],[1280,860],[1920,1080]]) {
      await skipped.page.setViewportSize({ width, height });
      const note = await skipped.note.boundingBox(), composer = await skipped.page.locator("#chat-composer").boundingBox();
      if (composer) expect(note.y + note.height).toBeLessThanOrEqual(composer.y);
      expect(note.x + note.width).toBeLessThanOrEqual(width);
      expect((await skipped.page.locator("#app-shell").boundingBox()).width).toBe(width);
      const sidebar = await skipped.page.locator(".chat-list-panel").boundingBox();
      if (sidebar) expect(sidebar.x + sidebar.width <= note.x || sidebar.y + sidebar.height <= note.y).toBe(true);
      if (width === 304) {
        expect(sidebar.height).toBeGreaterThan(48);
        expect(note.y + note.height).toBeGreaterThan(height - 12);
      }
      for (const control of await skipped.note.locator("button, a").all()) {
        expect(await control.evaluate(node => {
          const rect = node.getBoundingClientRect();
          return node.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2));
        })).toBe(true);
      }
      expect(await skipped.page.evaluate(() => !!(document.querySelector("#chat-composer").compareDocumentPosition(document.querySelector(".release-note")) & Node.DOCUMENT_POSITION_FOLLOWING))).toBe(true);
      await skipped.page.screenshot({ path: testInfo.outputPath(`release-note-${width}.png`) });
    }
    await skipped.note.getByRole("link", { name: "All release notes" }).click();
    await expect(skipped.page.getByRole("heading", { name: "Release notes" })).toBeVisible();
  } finally { await skipped.context.close(); }
  const narrow = await launch("v9.9.4", undefined, true);
  try {
    await narrow.page.setViewportSize({ width: 304, height: 254 });
    await expect(narrow.note).toBeVisible();
    await expect(narrow.page.locator("#chat-composer")).toBeVisible();
    const note = await narrow.note.boundingBox(), composer = await narrow.page.locator("#chat-composer").boundingBox();
    expect(note.y + note.height).toBeLessThanOrEqual(composer.y);
    await narrow.page.screenshot({ path: testInfo.outputPath("release-note-304-composer.png") });
  } finally { await narrow.context.close(); }
});
