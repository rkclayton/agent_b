import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";
import { removeTreeWithinAllowedRoots } from "../../tools/removal-guard.mjs";

const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const openSettings = async (page) => { await page.getByRole("button", { name: "File", exact: true }).click(); await page.getByRole("menuitem", { name: "Settings…", exact: true }).click(); };
let root;
let harness;

test.beforeAll(async () => {
  // Item 2wp: this hook builds the harness. Measured: 7.7 s after a change deep in the
  // tree on an idle machine, and past the default 30 s under the full suite; the bound is
  // settings-journey's for the same hook.
  test.setTimeout(120_000);
  root = await mkdtemp(join(tmpdir(), "agentb-discovery-playwright-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  harness = await start({
    exe,
    appRoot: repo,
    data: join(root, "data"),
    modelIDs: ["alpha-model", "beta-model"],
    // Item 2nq: the literal "model" cannot be a saved model any more — a config
    // carrying it is migrated to an empty one at load — so this fixture names a model
    // the server does not serve instead. What it is testing is a SAVED model the
    // listing does not offer, which is still exactly this case.
    connectionModel: "absent-model",
    agents: ["Private fixture"],
    validEfforts: ["low", "medium", "high"],
  });
});

test.afterAll(async () => {
  await harness?.stop();
  if (root) removeTreeWithinAllowedRoots(root, [tmpdir()], "connection-discovery Playwright cleanup");
});

async function manageServers(page) {
  await expect(page.locator(".server-card").first()).toBeVisible();
}

async function openAgent(page, name) {
  const heading = page.locator("#panel-agent-name");
  if (await heading.isVisible() && await heading.textContent() === name) return;
  const all = page.getByRole("button", { name: "All agents", exact: true });
  if (await all.isVisible()) await all.click();
  await page.locator(".agent-roster-row").filter({ has: page.getByText(name, { exact: true }) }).click();
  await expect(heading).toHaveText(name);
}

async function openChat(page) {
  const task = page.locator("#chat-task");
  if (await task.isVisible()) return;
  const existing = page.locator(".chat-list-row[data-session] .chat-list-name").first();
  if (await existing.isVisible()) await existing.click();
  else await page.locator(".chat-list-new").click();
  await expect(task).toBeVisible();
}

test("large tool results load only when a retained row opens 2zs", async () => {
  test.setTimeout(process.env.AGENTB_BASELINE_TREE ? 240_000 : 120_000);
  const id = "s100", text = `Fixture opening line\n${"Result fixture line\n".repeat(55190)}Full result tail.`;
  const time = "2026-10-01T12:00:00Z";
  const events = [];
  const push = (type, data) => events.push({ seq: events.length + 1, ts: time, session_id: id, run_id: "fixture-run", type, data });
  push("session.created", { session: { id, label: "Large result fixture", created_at: time, agent_id: "ui", agent_name: "UI", connection_id: "ui", workspace: root, run: { status: "idle" }, runnable: true, messages: [], tools: [] } });
  push("message.appended", { message: { id: "user-1", role: "user", content: "Read the fixture files." } });
  for (let index = 0; index < 10; index++) {
    const call_id = `fixture-${index}`, path = `fixture-${index}.txt`;
    push("tool.call", { call_id, name: "read_file", args: { path } });
    push("tool.result", { call_id, name: "read_file", ok: true, preview: "Fixture opening line", ms: 10 });
    push("message.appended", { message: { id: `message-${index}`, role: "tool", tool_call_id: call_id, content: text } });
  }
  const tape = events.map((event) => JSON.stringify(event)).join("\n") + "\n";
  const arms = [["after", repo]];
  if (process.env.AGENTB_BASELINE_TREE) arms.unshift(["before", process.env.AGENTB_BASELINE_TREE]);
  const folder = "logs/evidence/rel-1.62.259";
  const results = {};
  for (const [arm, appRoot] of arms) {
    const data = join(root, `tool-results-${arm}`);
    await mkdir(join(data, "chats"), { recursive: true });
    await writeFile(join(data, "chats", `${id}.jsonl`), tape);
    const fixture = await start({ exe: join(arm === "before" ? appRoot : root, "Agent_b.exe"), appRoot, data, readyTimeout: 60000 });
    try {
      const page = await fixture.context.newPage({ viewport: { width: 1280, height: 860 } });
      await page.addInitScript((id) => sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "ui", session_id: id })), id);
      const requests = [];
      page.on("request", (request) => { if (request.url().includes("/tool-result?")) requests.push(request.url()); });
      await page.goto(`${fixture.base}/chat?session=${id}`, { waitUntil: "domcontentloaded" });
      const work = page.locator(".chat-work-summary-toggle").first();
      await expect(work).toBeVisible({ timeout: 30000 });
      const paintMS = await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done(performance.now())))));
      await work.click();
      const target = page.locator(".tool-tick").filter({ hasText: "fixture-9.txt" }).first();
      await expect(target).toBeVisible();
      results[arm] = { paint_ms: Math.round(paintMS), closed: (await target.innerText()).trim() };
      await writeFile(`${folder}/tool-paint.json`, JSON.stringify(results, null, 2));
      expect(requests).toHaveLength(0);
      if (arm !== "after") continue;
      const state = await fixture.context.request.get(`${fixture.base}/api/state?session=${id}`);
      expect(state.ok()).toBeTruthy();
      expect((await state.body()).length).toBeLessThan(512 * 1024);
      if (results.before) expect(results.after.closed).toEqual(results.before.closed);
      else await expect(target).toContainText("fixture-9.txt");
      await expect(page.locator(".tool-tick")).toHaveCount(10);
      for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
        await page.setViewportSize({ width, height });
        if (width === 304) {
          await page.evaluate(() => { document.body.classList.add("chat-list-hidden"); document.body.classList.remove("chat-list-visible"); document.querySelector(".chat-list-panel").hidden = true; });
          const log = page.locator("#chat-log");
          await log.hover();
          await page.mouse.wheel(0, -10000);
          const jump = page.getByRole("button", { name: "Jump to latest" });
          await expect(jump).toBeVisible();
          const logBounds = await log.boundingBox();
          const jumpBounds = await jump.boundingBox();
          expect(jumpBounds.y).toBeGreaterThanOrEqual(logBounds.y + logBounds.height);
          await page.screenshot({ path: `${folder}/captures/tool-result-304-jump.png` });
        }
        await target.scrollIntoViewIfNeeded();
        await page.screenshot({ path: `${folder}/captures/tool-result-${width}.png` });
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#chat-log"))).toEqual([]);
      }
      await target.click();
      const detail = target.locator("xpath=../pre");
      await expect(detail).toContainText("Full result tail.");
      expect((await detail.textContent()).endsWith(text)).toBe(true);
      expect(requests).toHaveLength(1);
      await target.click();
      await expect(detail).toHaveCount(0);
    } finally {
      await fixture.stop();
    }
  }
  await writeFile(`${folder}/tool-paint.json`, JSON.stringify(results, null, 2));
  console.log(JSON.stringify(results));
});

test("context defaults and tool limits sit on Models and Agents",async()=>{
  const page=await harness.context.newPage();
  await page.goto(`${harness.base}/chat#settings/models`);
  await expect(page.locator('[data-context-defaults] [data-path="context.summary_pct"]')).toHaveCount(1);
  await expect(page.locator('[data-path="run.max_concurrent"]')).toHaveCount(0);
  await page.goto(`${harness.base}/chat#settings/agents/skills`);
  await openAgent(page,"Private fixture");
  await page.locator('.agent-navigation [data-id="skills"]').click();
  const bytes=page.locator('[data-capability-id="tool:read_file"] [data-path="tools.read_file.default_limit"]');
  await expect(bytes).toHaveValue("");
  for (const value of ["12345", ""]) {
    const saved=page.waitForResponse(r=>r.url().endsWith("/api/config")&&r.request().method()==="POST");
    await bytes.fill(value);
    await bytes.blur();
    expect((await saved).status()).toBe(200);
    await expect(bytes).toHaveValue(value);
  }
  await page.reload();
  await expect(bytes).toHaveValue("");
  await page.close();
});

test("connection has no output reserve setting 2yf",async()=>{
 await expect(page.locator('[data-path$=".context.reserve_output"]')).toHaveCount(0);
 const folder=join(repo,'logs','evidence','rel-1.62.217','captures');await mkdir(folder,{recursive:true});
 for(const width of [304,1280,1920]){await page.setViewportSize({width,height:width===304?254:width===1920?1080:860});if(width===304) await page.locator('[data-path$="reasoning.max_tokens"]').scrollIntoViewIfNeeded();expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,'.settings-content'))).toEqual([]);await page.screenshot({path:join(folder,`editor-${width}.png`)});}await page.close();
});

test("image tool details have two shared routing picks and save them 2s3", async () => {
  const captures = join(repo, "logs", "evidence", "rel-1.62.51", "captures");
  await mkdir(captures, { recursive: true });
  const page = await harness.context.newPage();
  const openImage = async () => {
    await page.goto(`${harness.base}/chat#settings/skills?agent=agent_b`);
    await page.locator('[data-action="tool-row-toggle"][data-id="image"]').click();
  };
  await openImage();
  const connection = page.locator('[data-path="images.connection"]');
  const model = page.locator('[data-path="images.model"]');
  await expect(connection.locator("option")).toHaveText(["chat's connection", "UI"]);
  await expect(model.locator("option")).toHaveText(["server default"]);
  const configSave = () => page.waitForResponse(response => response.url().endsWith("/api/config") && response.request().method() === "POST");
  const connectionSaved = configSave();
  await connection.selectOption("ui");
  expect((await connectionSaved).status()).toBe(200);
  await expect(model.locator("option")).toHaveText(["server default", "absent-model"]);
  const modelSaved = configSave();
  await model.selectOption("absent-model");
  expect((await modelSaved).status()).toBe(200);
  await openImage();
  await expect(connection).toHaveValue("ui");
  await expect(model).toHaveValue("absent-model");
  const imageRow = page.locator('.setting-row:has([data-path="images.connection"])');
  await expect(imageRow.locator("select")).toHaveCount(2);
  for (const [name, width, height] of [["minimum", 304, 254], ["1280x860", 1280, 860], ["1920x1080", 1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await imageRow.scrollIntoViewIfNeeded();
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
    await page.screenshot({ path: join(captures, `images-row-${name}.png`) });
  }
  await page.close();
});

test("setup context row uses a published window or a positive suggestion 2sv", async () => {
	await mkdir(join(repo, "test-results"), { recursive: true });
	for (const [name, published] of [["published", 200000], ["suggested", 0]]) {
		const page = await harness.context.newPage();
		await page.route("**/api/connections/setup-model/models", (route) => route.fulfill({ json: { models: ["alpha-model"], model_defaults: { "alpha-model": { context: { n_ctx: published } } } } }));
		await page.route("**/api/connections/setup-model/probe", (route) => route.fulfill({ json: { status: "passed" } }));
		await page.goto(`${harness.base}/setup?from=settings`);
		await page.getByLabel("Address").fill(`http://127.0.0.1:${harness.modelPort}`); await page.getByRole("button", { name: "Connect" }).click();
		if (published) await expect(page.getByText("200,000", { exact: true })).toBeVisible();
		else await expect(page.getByLabel("Context size")).toHaveValue("8192");
		await page.screenshot({ path: join(repo, "test-results", `2sv-context-${name}.png`), fullPage: true });
		await page.close();
	}
});
test("the install step preselects the largest model that fits 8 GiB 2wa", async () => {
	await mkdir(join(repo, "test-results"), { recursive: true });
	const page = await harness.context.newPage();
	await page.route("**/api/local-detection", (route) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ accelerators: { cuda: true }, gpus: [{ vendor: "NVIDIA", name: "Test GPU", vram_bytes: 8 * 2 ** 30 }], system_memory_bytes: 32 * 2 ** 30 }) }));
	await page.goto(`${harness.base}/setup?from=settings`);
	await expect(page.getByText(/Qwen3\.5 4B Q4_K_M/)).toBeVisible();
	await expect(page.getByRole("button", { name: "Install", exact: true })).toHaveCount(1);
	await page.screenshot({ path: join(repo, "test-results", "2wa-install-8gib.png"), fullPage: true });
	await page.close();
});

test("a duplicate keeps the stored key and Show hides it again 2qn", async () => {
  test.setTimeout(60000);
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat#settings/models`);
  await manageServers(page);
  const key = page.locator('[data-server-field="api_key"]');
  await expect(key).toHaveAttribute("type", "password");
  await key.fill("planted-key-2qn");
  const saved = page.waitForResponse((response) => response.url().endsWith("/api/config") && response.request().method() === "POST");
  await page.locator('[data-action="edit-server-save"]').click();
  expect((await saved).ok()).toBe(true);
  await expect(key).toBeVisible();
  await expect(key).toHaveAttribute("placeholder", "stored");
  await page.getByRole("button", { name: "Show", exact: true }).click();
  await expect(key).toHaveValue("planted-key-2qn");
  await page.getByRole("button", { name: "Hide", exact: true }).click();
  await expect(key).toHaveAttribute("type", "password");
  await expect(key).toHaveValue("");
  await expect(page.locator(".server-card").first()).toBeVisible();
  await page.locator('.model-row[data-id="ui"] [data-action="setting-menu-toggle"]').click();
  await page.locator('.model-row[data-id="ui"] [data-action="duplicate-connection"]').click();
  const copyModel = page.locator('.model-editor [data-path$=".model"]:not([data-path="connections.ui.model"])');
  await expect(copyModel).toBeVisible();
  const copyID = (await copyModel.getAttribute("data-path")).split(".")[1];
  const masked = (await (await page.request.get(`${harness.base}/api/state`)).json()).config.connections.find((connection) => connection.id === copyID);
  expect(masked.api_key).toContain("set");
  await expect(page.locator(`.model-editor [data-path="connections.${copyID}.api_key"]`)).toHaveCount(0);
  const tested = page.waitForResponse((response) => response.url().endsWith(`/api/connections/${copyID}/probe`));
  await page.locator(`.connection-editor [data-action="probe"][data-id="${copyID}"]`).click();
  expect((await tested).status()).toBeLessThan(400);
  await page.locator(`.model-row[data-id="${copyID}"] [data-action="setting-menu-toggle"]`).click();
  await page.locator(`.model-row[data-id="${copyID}"] [data-action="remove-connection"]`).click();
  await page.locator('[data-card=confirm] .danger').click();
  await expect(page.locator(`.connection-row [data-action="connection-toggle"][data-id="${copyID}"]`)).toHaveCount(0);
  await manageServers(page);
  await expect(key).toBeVisible();
  const restored = page.waitForResponse((response) => response.url().endsWith("/api/config") && response.request().method() === "POST");
  await key.fill("fixture-key");
  await page.locator('[data-action="edit-server-save"]').click();
  await restored;
  await page.close();
});

// Item 2mh (a) and (c): THE SWITCHER, MEASURED IN THE RUNNING APP.
//
// "the model switcher in chat only displays like 10 characters. we need the text for
// models much smaller so it can fully fit long names - i dont want elipsis." The
// @verify asked for the label column's REAL rendered width, because the 90px floor
// was read from a rule and the row might have been getting less for another reason.
// This opens the menu and measures.
test("the switcher's model column has real room and no ellipsis", async () => {
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`);
  await openChat(page);
  await page.locator(".shell-session-title").click();
  const row = page.locator(".shell-connection-choice").first();
  await expect(row).toBeVisible();
  const measured = await row.evaluate((node) => {
    const model = node.querySelector(".shell-connection-model");
    const style = getComputedStyle(model);
    return {
      menu: node.closest(".shell-menu").getBoundingClientRect().width,
      model: model.getBoundingClientRect().width,
      overflow: style.textOverflow,
      fontSize: style.fontSize,
      clipped: model.scrollWidth > model.clientWidth + 1,
    };
  });
  // Item 358: a row is the agent's name with its model and state beside it, each as wide
  // as its text; the model name is whole, never a fixed column.
  expect(measured.overflow, JSON.stringify(measured)).toBe("clip");
  expect(measured.clipped, "the model name is being cut off").toBe(false);
  expect(Number.parseFloat(measured.fontSize)).toBeLessThan(12);
  await page.close();
});

test("Security shows one Phone section and retired browser phone routes are absent", async () => {
	const page = await harness.context.newPage();
	await page.goto(`${harness.base}/chat`);
	await openSettings(page);
	await page.locator('.settings-nav [data-id="devices"]').click();
	const phoneHeading = page.locator(".settings-subhead", { hasText: /^Paired phone$/ });
	await expect(phoneHeading).toHaveCount(1);
	await expect(page.getByText("Phone access", { exact: true })).toHaveCount(0);
	await expect(page.getByText("Phone away from home", { exact: true })).toHaveCount(0);
	await expect(page.locator('[data-action="broker-pair"], [data-action="broker-cancel"]')).toHaveCount(1);
	for (const path of ["/phone", "/phone-sw.js", "/api/phone/enrolment", "/api/phone/enrolment/redeem", "/api/phone/devices", "/api/phone/push"]) {
		const status = await page.evaluate(async (value) => (await fetch(value, { method: "GET" })).status, path);
		expect(status, path).toBe(404);
	}
	await page.close();
});

// Item 2nm (c): THE SMALL DESKTOP. "i still can't drag the bottom chat window all the
// way down to collapse the window ... i want to be able to shrink it down."
//
// The frame now states one minimum and nothing else clamps, so the page has to hold at
// that minimum: the client area a 320 x 293 window gives is 304 x 254, and this walks
// the real surface at exactly that. The phone case above proves the enrolled surface at
// 390 px; this one proves the desktop chat at the smallest size the window can be.
test("the chat surface holds at the smallest size the window can be dragged to", async () => {
  const small = await harness.browser.newContext({ viewport: { width: 1280, height: 860 } });
  const page = await small.newPage();
  await page.goto(`${harness.base}/chat`);
  await openChat(page);
  await page.locator("#chat-task").fill("Check the narrow chat layout");
  await page.locator("#chat-send").click();
  await expect(page.locator("#chat-log")).toContainText("Check the narrow chat layout");
  await page.setViewportSize({ width: 304, height: 254 });
  // At this width the retained-chat panel is a drawer. Collapse it through the
  // same resize edge a person uses before measuring the chat beneath it.
  const edge = await page.locator(".chat-list-resize").boundingBox();
  if (edge) {
    await page.mouse.move(edge.x + edge.width / 2, edge.y + 20);
    await page.mouse.down();
    await page.mouse.move(0, edge.y + 20);
    await page.mouse.up();
  }
  await expect(page.locator("#chat-log")).toBeVisible();
  await expect(page.locator("#chat-task")).toBeVisible();
  const seen = await page.evaluate(() => {
    const box = (selector) => {
      const node = document.querySelector(selector);
      return node ? node.getBoundingClientRect() : null;
    };
    const composer = box("#chat-task");
    const send = box("#chat-send");
    const panel = box(".chat-list-panel:not([hidden])") || box(".chat-list-handle:not([hidden])");
    const log = box("#chat-log");
    const clipped = [];
    for (const [name, rect] of Object.entries({ composer, send, panel, log })) {
      if (!rect) { clipped.push(`${name} is not on the page at all`); continue; }
      if (rect.right > window.innerWidth + 1) clipped.push(`${name} runs off the right edge`);
      if (rect.bottom > window.innerHeight + 1) clipped.push(`${name} runs off the bottom edge`);
      if (rect.width < 1 || rect.height < 1) clipped.push(`${name} has no size`);
    }
    // Nothing overlaps the composer: the transcript ends where the composer begins.
    if (log && composer && log.bottom > composer.top + 1) clipped.push("the transcript runs under the composer");
    return {
      clipped,
      sideways: document.documentElement.scrollWidth > document.documentElement.clientWidth + 1,
      transcript: log ? Math.round(log.height) : 0,
    };
  });
  expect(seen.clipped, seen.clipped.join("; ")).toEqual([]);
  expect(seen.sideways, "the page scrolls sideways at the stated minimum").toBe(false);
  // Three lines of transcript at the 20 px line height the chat log computes to, which
  // is the reason the stated minimum is the number it is.
  expect(seen.transcript, "the transcript has no room for three lines").toBeGreaterThanOrEqual(60);
  await small.close();
});

test("Duplicate is a ready keyed row with a refreshed model list 2r9", async () => {
  const page = await harness.context.newPage();
  let models = ["one", "two", "three"], calls = 0;
  await page.route("**/api/connections/*/models", (route) => { calls++; return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ models, model_defaults: {} }) }); });
  await page.goto(`${harness.base}/chat#settings/models`);
  await manageServers(page);
  const key = page.locator('[data-server-field="api_key"]');
  const keyed = page.waitForResponse((response) => response.url().endsWith("/api/config") && response.request().method() === "POST");
  await key.fill("fixture-key"); await page.locator('[data-action="edit-server-save"]').click(); await keyed;
  await expect.poll(async () => (await (await page.request.get(`${harness.base}/api/state`)).json()).config.connections[0].api_key).toContain("set");
  await page.locator('.model-row[data-id="ui"] [data-action="setting-menu-toggle"]').click();
  await page.locator('.model-row[data-id="ui"] [data-action="duplicate-connection"]').click();
  const model = page.locator('.model-editor [data-path$=".model"]:not([data-path="connections.ui.model"])');
  await expect(model).toBeVisible();
  await expect(model.locator("option")).toHaveText(["one", "two", "three", "type a name…"]);
  const copyID = (await model.getAttribute("data-path")).split(".")[1];
  const copied = (await (await page.request.get(`${harness.base}/api/state`)).json()).config.connections.find((connection) => connection.id === copyID);
  expect(copied.api_key).toContain("set");
  models = ["one", "two", "three", "four"];
  const before = calls; await model.click();
  await expect.poll(() => calls).toBeGreaterThan(before);
  await model.blur();
  await expect(model.locator("option")).toHaveText(["one", "two", "three", "four", "type a name…"]);
  await page.close();
});

test("local command editor stays private and remote rows have no fields 2yb", async () => {
  const page=await harness.context.newPage({viewport:{width:1280,height:860}});
  await page.addInitScript(()=>{const Original=EventSource;window.fixtureSources=[];window.EventSource=class extends Original{constructor(...args){super(...args);window.fixtureSources.push(this)}}});
  await page.goto(`${harness.base}/chat`);await openSettings(page);await page.locator('.settings-nav [data-id="models"]').click();
  await manageServers(page);
  await expect(page.locator('.server-card [data-managed-status]').first()).not.toHaveText('checking');
  await page.evaluate(()=>window.fixtureSources.forEach(source=>source.close()));
  await page.evaluate(async()=>{const {store,reduce}=await import(performance.getEntriesByType('resource').find(e=>/\/bus\.js(?:\?|$)/.test(e.name)).name);const base=store.config.connections[0];reduce({type:'config.changed',data:{config:{...store.config,connections:[{...base,id:'custom',base_url:'http://localhost:8080',local_server:true,server_group:'local',start_command_set:false},{...base,id:'remote',base_url:'https://example.test',local_server:false,server_group:'remote'}]}}});});
  await expect(page.locator('[data-action="model-start"]')).toHaveCount(0);
  await expect(page.locator('[data-server-field="start_command"]')).toBeVisible();await expect(page.locator('[data-server-field="stop_command"]')).toBeVisible();
  await expect(page.locator('[data-server-field="stop_when_idle_minutes"]')).toHaveCount(0);
  await expect(page.locator('.server-editor').filter({has:page.locator('[data-server-ids="remote"]')}).locator('[data-server-field="start_command"]')).toHaveCount(0);
  await page.evaluate(async()=>{const {store,reduce}=await import(performance.getEntriesByType('resource').find(e=>/\/bus\.js(?:\?|$)/.test(e.name)).name);reduce({type:'config.changed',data:{config:{...store.config,connections:store.config.connections.map(c=>c.id==='custom'?{...c,start_command_set:true}:c)}}});});
  const folder='logs/evidence/rel-1.62.213/captures';await mkdir(folder,{recursive:true});
  for(const width of [304,1280,1920]){
    await page.setViewportSize({width,height:width===304?254:width===1920?1080:860});
    const editor=page.locator('.server-editor').filter({has:page.locator('[data-server-ids="custom"]')});
    await expect(editor.locator('[data-server-field="stop_when_idle_minutes"]')).toHaveValue('60');
    await editor.screenshot({path:`${folder}/editor-${width}.png`});
    for(const field of ['start_command','stop_command','stop_when_idle_minutes']) {
      await editor.locator(`[data-server-field="${field}"]`).locator('..').scrollIntoViewIfNeeded();
      await page.screenshot({path:`${folder}/editor-${field}-${width}.png`});
    }
    const editorFindings=auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,'.server-editor'));
    await writeFile(`${folder}/layout-editor-${width}.json`,JSON.stringify(editorFindings));expect(editorFindings).toEqual([]);
    for(const state of ['stopped','loading','running','failed']){
      await page.evaluate(async state=>{const {reduce}=await import(performance.getEntriesByType('resource').find(e=>/\/bus\.js(?:\?|$)/.test(e.name)).name);reduce({type:'model.state',data:{connection_id:'custom',state,reason:'requested',model:'Example model',bytes:0}})},state);
      const row=page.locator('[data-managed-model="custom"]');await expect(row).toContainText(state==='failed'?'did not start':state);
      await expect(row.locator('.connection-state')).toBeVisible();
      await expect(row.getByRole('button',{name:['loading','running'].includes(state)?'Stop':'Start',exact:true})).toBeVisible();
      await row.screenshot({path:`${folder}/row-${state}-${width}.png`});
      const findings=auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,'[data-managed-model="custom"]'));await writeFile(`${folder}/layout-${state}-${width}.json`,JSON.stringify(findings));expect(findings).toEqual([]);
    }
  }
  await page.close();
});

test("installed model controls show all states and confirm removal size 2ya", async () => {
  test.setTimeout(120_000);
  const fresh = await start({
    exe: join(root, "Agent_b.exe"),
    appRoot: repo,
    data: join(root, "installed-model"),
    configure(config) {
      const model = config.connections[0];
      Object.assign(model, { id: "installed-local", label: "local", model: "fixture-model", stop_when_idle_minutes: 60 });
      config.agents[0].b = model.id;
    },
  });
  try {
    const page = await fresh.context.newPage({ viewport: { width: 1280, height: 860 } });
    await page.goto(`${fresh.base}/chat`);
    await openSettings(page);
    await page.locator('.settings-nav [data-id="models"]').click();
    await manageServers(page);
    // The server supplies the connection on every snapshot. Wait for the first
    // one before injecting model states, which this fixture drives in the page.
    await page.waitForFunction(async () => {
      const bus = performance.getEntriesByType("resource").find(entry => /\/bus\.js(?:\?|$)/.test(entry.name));
      if (!bus) return false;
      const { store } = await import(bus.name);
      return store.loaded && store.config.connections?.some(connection => connection.id === "installed-local");
    });
    const folder='logs/evidence/rel-1.62.212/captures';await mkdir(folder,{recursive:true});
    for(const width of [304,1280,1920]){
      await page.setViewportSize({width,height:width===304?254:width===1920?1080:860});
      for(const state of ['stopped','loading','running','failed']){
        await page.evaluate(async state=>{const {reduce}=await import(performance.getEntriesByType('resource').find(e=>/\/bus\.js(?:\?|$)/.test(e.name)).name);reduce({type:'model.state',data:{connection_id:'installed-local',state,reason:state==='failed'?'health':'requested',model:'Example model',bytes:1024**3}})},state);
        const row=page.locator('[data-managed-model="installed-local"]');await expect(row).toContainText('This computer');await expect(row).toContainText(state==='failed'?'did not start':state);
        await expect(row.getByRole('button',{name:['running','loading'].includes(state)?'Stop':'Start',exact:true})).toBeVisible();
        await expect(row.locator('[data-path$="stop_when_idle_minutes"]')).toHaveValue('60');
        await row.scrollIntoViewIfNeeded(); await page.screenshot({path:`${folder}/model-${state}-${width}.png`}); await row.screenshot({path:`${folder}/row-${state}-${width}.png`});
        expect(await row.evaluate(el=>el.scrollWidth<=el.clientWidth&&el.getBoundingClientRect().right<=innerWidth)).toBe(true);
        const findings=auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,'[data-managed-model="installed-local"]')); await writeFile(`${folder}/layout-${state}-${width}.json`,JSON.stringify(findings)); expect(findings).toEqual([]);
        if(width===304){await row.locator(".managed-model-idle").scrollIntoViewIfNeeded();await page.screenshot({path:`${folder}/idle-${state}-${width}.png`});}
      }
    }
    await page.setViewportSize({width:1280,height:860});
    await page.locator('[data-action="model-remove"]').click();await expect(page.getByRole('dialog')).toContainText(/1.*GB/);await page.getByRole('button',{name:'Cancel',exact:true}).click();
    let action='';await page.route('**/api/model/start',route=>{action=route.request().postDataJSON().connection_id;return route.fulfill({json:{connection_id:action,state:'running',reason:'ready',model:'Example model',bytes:1024**3}})});
    await page.locator('[data-action="model-start"]').click();await expect.poll(()=>action).toBe('installed-local');await page.locator('[data-managed-model="installed-local"]').getByRole('button',{name:'Change',exact:true}).click();await expect(page).toHaveURL(/\/setup\?from=settings/);await page.close();
  } finally {
    await fresh.stop();
  }
});
