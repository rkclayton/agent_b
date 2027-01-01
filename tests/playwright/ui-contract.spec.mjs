import { mkdir, readFile, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { expect, test } from "@playwright/test";
import { decodePNG, encodePNG } from "../png.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot, chatScaleMatrix } from "../layout-gate.mjs";
import { splitSource } from "../split-sources.mjs";

const webRoot = fileURLToPath(new URL("../../web/", import.meta.url));

const appCSS = await readFile(new URL("../../web/css/app.css", import.meta.url), "utf8");
const tokensCSS = await readFile(new URL("../../web/css/tokens.css", import.meta.url), "utf8");
const chatCSS = await readFile(new URL("../../web/css/chat.css", import.meta.url), "utf8");
const chatJS = splitSource("chat.js");
const indexHTML = await readFile(new URL("../../web/index.html", import.meta.url), "utf8");

test("credential approval uses the shared card with complete call text 2ye",async({page})=>{
 const folder='logs/evidence/rel-1.62.216/captures';await mkdir(folder,{recursive:true});
 await page.route('http://credential.test/**',route=>new URL(route.request().url()).pathname==='/'?route.fulfill({contentType:'text/html',body:`<style>${tokensCSS}${appCSS}${chatCSS}body{background:var(--well);color:var(--ink);padding:8px;overflow:auto}.approval-card{max-width:720px}</style><main id="fixture"></main><script type="module">import {createApprovalCard} from '/js/approval.js';fixture.append(createApprovalCard(document,{data:{kind:'credential',name:'credential',call_id:'call',args:{credential:'example-login',credential_kind:'login',destination:'someone@example.org:22',call:'ssh someone@example.org show version'}}},{decide:(id,decision)=>document.body.dataset.decision=decision}));</script>`}):route.fulfill({path:webRoot+new URL(route.request().url()).pathname.slice(1)}));
 await page.goto('http://credential.test/');await expect(page.locator('.approval-actions button')).toHaveText(['Allow once','For this chat','Deny']);await page.locator('.approval-command-more').click();await expect(page.locator('.command-rest')).toContainText('ssh someone@example.org show version');
 for(const width of [304,1280,1920]){await page.setViewportSize({width,height:width===304?254:width===1280?860:1080});await page.screenshot({path:`${folder}/card-${width}.png`});expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,'#fixture'))).toEqual([]);}
 await page.getByRole('button',{name:'Allow once',exact:true}).click();await expect(page.locator('body')).toHaveAttribute('data-decision','once');
});

test("agent learning lists owned skills and offers Apply and Dismiss", async ({ page }, testInfo) => {
  const body = `<style>${tokensCSS}${appCSS}${chatCSS}body{padding:8px;overflow:auto;background:var(--well);color:var(--ink)}</style><main id="fixture"></main><script type="module">
    import {createApprovalCard} from '/js/approval.js';
    import {renderSkillsGroup} from '/js/settings-skills.js';
    const context = {html: String, attr: String, errors: new Map(), store: {config: {agents: [{name:'agent_b'}]}}, agentData: new Map([['agent_b', {owned: [{name:'fixture-skill'}]}]])};
    const content = document.getElementById('fixture');
    content.innerHTML = renderSkillsGroup(context);
    content.append(createApprovalCard(document,{data:{name:'Edit agent instructions',call_id:'proposal',args:{instruction_edit:true,before:'Read the old sheet.',after:'Read the current sheet.'}}},{decide:(_,choice)=>{content.dataset.choice=choice;}}));
  </script>`;
  await page.route("http://learning.test/**", route => {
    const path = new URL(route.request().url()).pathname;
    return path === "/" ? route.fulfill({ contentType: "text/html", body }) : route.fulfill({ path: webRoot + path.slice(1) });
  });
  await page.goto("http://learning.test/");
  await expect(page.locator("[data-owned-skill]")).toContainText("fixture-skill");
  await expect(page.getByRole("button", { name: "Move to shared" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Delete" })).toBeVisible();
  await page.locator(".approval-command-more").click();
  await expect(page.locator(".approval-card pre").first()).toContainText("Read the old sheet.");
  await expect(page.locator(".approval-card pre").first()).toContainText("Read the current sheet.");
  await expect(page.locator(".approval-actions button")).toHaveText(["Apply", "Dismiss"]);
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await page.screenshot({ path: testInfo.outputPath(`learning-${width}.png`) });
    const failures = await page.evaluate(collectLayoutSnapshot, "#fixture").then(auditLayoutSnapshot);
    expect(failures.filter(({ element }) => /approval|settings-pattern-list/.test(element))).toEqual([]);
  }
  await page.setViewportSize({ width: 304, height: 254 });
  await page.locator(".approval-card").scrollIntoViewIfNeeded();
  await page.screenshot({ path: testInfo.outputPath("approval-304.png") });
  await page.getByRole("button", { name: "Apply" }).click();
  await expect(page.locator("#fixture")).toHaveAttribute("data-choice", "once");
});

async function thinkingFixture(browser, width = 1280, apiResponse = null, scale = 1, config = {}) {
  const height = width === 304 ? 254 : width === 1920 ? 1080 : 860;
  const context = await browser.newContext({
    viewport: { width: Math.round(width / scale), height: Math.round(height / scale) }, deviceScaleFactor: scale,
  });
  const state = { sessions: { thought: { schema_version: 1, complete: true, id: "thought", agent_id: "agent_b", role: "b", runnable: true, run: { status: "running", run_id: "run" }, activity: {}, chat: [], cursor: { generation: "thought", offset: 0 } } }, connections: [], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [], ...config }, profiles: { names: [] }, flow: { stages: [], edges: [] }, tools: [], plans: [], build: {} };
  await context.addInitScript(state => {
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "thought", surface: { kind: "chat", key: "thought" } }));
    globalThis.EventSource = class { constructor() { this.listeners = {}; globalThis.thoughtEvents = this; setTimeout(() => this.emit(state)); } addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); } emit(data) { for (const fn of this.listeners.snapshot || []) fn({ data: JSON.stringify({ type: "snapshot", data }) }); } close() {} };
  }, state);
  const page = await context.newPage();
  await page.route("**/*", route => { const path = new URL(route.request().url()).pathname; return path === "/chat" ? route.fulfill({ contentType: "text/html", body: indexHTML }) : path.startsWith("/api/") ? route.fulfill({ json: apiResponse?.(path, route.request()) || {} }) : route.fulfill({ path: webRoot + path.replace(/^\/static\//, "") }); });
  await page.goto("http://thinking.test/chat?setup=skip&session=thought");
  const emit = async (items, done = false, overrides = {}, config, identity) => {
    const session = state.sessions.thought; session.chat = [{ type: "user", key: "request", text: "Inspect the fixture." }, ...items]; session.cursor.offset++;
    session.run.status = done ? "idle" : "running";
    session.activity = done ? { completed_stages: [] } : { stage: "call_model", stage_state: "enter", started_at: Date.now() - 18000, stream: { reasoning_chars: 2218, total_chars: 2218 } };
    Object.assign(session, overrides);
    if (config) state.config = config;
    if (identity) state.shell_identity = identity;
    await page.evaluate(next => globalThis.thoughtEvents.emit(next), state); await page.waitForTimeout(180);
    if (width === 304) await page.evaluate(() => { document.body.classList.add("chat-list-hidden"); document.body.classList.remove("chat-list-visible"); document.querySelector(".chat-list-panel").hidden = true; document.querySelector(".chat-list-handle").hidden = false; });
  };
  const capture = async name => { const dir = `logs/evidence/rel-1.62.211/${process.env.AGENTB_THINKING_BASELINE ? "before" : "captures"}`; await mkdir(dir, { recursive: true }); await page.screenshot({ path: `${dir}/${name}-${width}.png` }); expect(await page.locator('.thinking-line:visible,#chat-notice,.thinking-body:visible').evaluateAll(nodes => nodes.filter(n => n.getClientRects().length).every(n => n.scrollWidth <= n.clientWidth + 1 && n.getBoundingClientRect().right <= innerWidth + 1))).toBe(true); };
  return { context, page, emit, capture };
}
const fixtureThought = { type: "agent", key: "reason", run_id: "run", reasoning: "Checking the fixture.", reasoningTokens: 616, thinkingMS: 18000, done: false };

for (const width of [304, 1280, 1920]) test(`wheel navigation recovers the newest answer from bounded history at ${width}`, async ({ browser }, testInfo) => {
  const rows = Array.from({ length: 397 }, (_, index) => ({ type: "user", key: `history:${index}`, text: `Previous message ${index}` }));
  const question = { type: "user", key: "repeated", text: "Wrap up the fixture." };
  rows.push(question, question, { type: "agent", key: "final", run_id: "run", text: "The final answer remains reachable.", done: true });
  const fixture = await thinkingFixture(browser, width, (path, request) => {
    if (!path.endsWith("/history")) return {};
    const before = Number(new URL(request.url()).searchParams.get("before") || rows.length);
    const start = Math.max(0, before - 50);
    return { start, before, total: rows.length, chat: rows.slice(start, before) };
  });
  try {
    await fixture.emit(rows.slice(51), true, { history_start: 50, history_end: 400, history_total: 400 });
    const log = fixture.page.locator("#chat-log");
    await expect(log.getByText(question.text, { exact: true })).toHaveCount(1);
    await expect(log).toContainText("The final answer remains reachable.");
    await log.hover();
    await fixture.page.mouse.wheel(0, -100000);
    await expect(log).toContainText("Previous message 0");
    if (width === 304) await fixture.page.evaluate(() => { document.body.classList.add("chat-list-hidden"); document.body.classList.remove("chat-list-visible"); document.querySelector(".chat-list-panel").hidden = true; document.querySelector(".chat-list-handle").hidden = false; });
    await log.hover();
    await fixture.page.mouse.wheel(0, 100000);
    await expect.poll(() => log.evaluate(node => node.scrollHeight - node.clientHeight - node.scrollTop <= 24 || node.textContent.includes("The final answer remains reachable."))).toBe(true);
    if (!await log.getByText("The final answer remains reachable.").count()) await fixture.page.mouse.wheel(0, 100000);
    await expect(log).toContainText("The final answer remains reachable.");
    await expect(log.getByText(question.text, { exact: true })).toHaveCount(1);
    if (width === 304) await fixture.page.evaluate(() => { document.body.classList.add("chat-list-hidden"); document.body.classList.remove("chat-list-visible"); document.querySelector(".chat-list-panel").hidden = true; document.querySelector(".chat-list-handle").hidden = false; });
    await log.getByText("The final answer remains reachable.").scrollIntoViewIfNeeded();
    expect(auditLayoutSnapshot(await fixture.page.evaluate(collectLayoutSnapshot, "#chat-log"))).toEqual([]);
    await fixture.page.screenshot({ path: testInfo.outputPath(`history-${width}.png`) });
  } finally { await fixture.context.close(); }
});

test("a deleted agent's chat notice stays readable", async ({ browser }, testInfo) => {
  const notice = "This chat's agent was deleted; the chat keeps its settings.";
  for (const width of [304, 1280, 1920]) {
    const fixture = await thinkingFixture(browser, width);
    try {
      await fixture.emit([{ type: "notice", key: "agent-deleted:12", text: notice },
        { type: "agent", key: "answer", run_id: "run", text: "The chat can continue.", done: true }], true);
      await expect(fixture.page.locator(".chat-plain-notice")).toHaveText(notice);
      await expect(fixture.page.locator(".chat-plain-notice")).toHaveCSS("white-space", "normal");
      await fixture.page.locator(".chat-plain-notice").scrollIntoViewIfNeeded();
      const snapshot = await fixture.page.evaluate(collectLayoutSnapshot, "#chat-log");
      expect(auditLayoutSnapshot(snapshot).filter(({ element }) => element.includes("notice"))).toEqual([]);
      await fixture.page.screenshot({ path: testInfo.outputPath(`deleted-agent-${width}.png`) });
    } finally {
      await fixture.context.close();
    }
  }
});

test("377 edit changes share the step and only the requested file gets a card", async ({ browser }, testInfo) => {
  test.setTimeout(60000);
  const calls = [];
  const fixture = await thinkingFixture(browser, 1280, (path, request) => {
    if (path !== "/api/file-undo") return {};
    calls.push(request.method());
    return { files: [{ id: "one", path: "internal.txt", kind: "edited" }] };
  });
  const { page } = fixture;
  const edit = (index, path) => {
    const before = `removed-marker-${index}`, after = `added-marker-${index}`;
    const diff = `--- a/${path}\n+++ b/${path}\n@@ -1 +1 @@\n-${before}\n+${after}`;
    return { type: "tool", key: `edit-${index}`, callID: `edit-${index}`, run_id: "run", name: "edit_file",
      args: { path, old_string: before, new_string: after }, result: { ok: true, file: { path }, file_changes: [{ path, diff, added: 1, removed: 1 }] }, content: diff };
  };
  const rows = [edit(1, "internal.txt"), edit(2, "internal.txt"), edit(3, "config.txt"), edit(4, "notes.txt"),
    { type: "tool", key: "output", run_id: "run", callID: "output", name: "run_script", args: { language: "python", deliverables: ["report.txt"] }, result: { ok: true, files: [{ path: "report.txt", bytes: 8 }] } },
    { type: "agent", key: "answer", run_id: "run", text: "Your report is ready.", done: true }];
  const editRow = number => page.locator(`[data-entry-key="edit-${number}"]`);
  const step = number => editRow(number).locator(".tool-tick");
  const fold = page.locator(".chat-work-summary-toggle");
  const cards = page.locator(".chat-delivered-file");
  async function expandWork() {
    await fold.click();
    const group = page.locator(".chat-work-repeat > summary").first();
    if (!await editRow(1).count() && await group.count()) await group.click();
  }
  const checkCodeOnce = async indices => {
    const text = await page.locator("#chat-log").innerText();
    for (const index of indices) {
      expect(text.match(new RegExp(`removed-marker-${index}`, "g"))).toHaveLength(1);
      expect(text.match(new RegExp(`added-marker-${index}`, "g"))).toHaveLength(1);
    }
  };
  try {
    await page.route("**/api/files/**", route => route.fulfill({ headers: { "content-length": "8" }, body: "fixture" }));
    await fixture.emit(rows, false);
    await expandWork();
    await expect(step(1).locator(".disclosure-caret")).toHaveCount(1);
    await expect(page.locator(".chat-file-change")).toHaveCount(0);
    await step(1).press("Enter");
    await expect(editRow(1).locator(".chat-file-change")).toHaveCount(1);
    await expect(editRow(2).locator(".chat-file-change")).toHaveCount(0);
    await fixture.emit(rows, false);
    await checkCodeOnce([1]);
    await expect(page.getByRole("button", { name: /Undo these changes/ })).toHaveCount(0);
    await fixture.emit(rows, true);
    await expect(cards).toHaveCount(1);
    await expect(cards).toContainText("report.txt");
    const files = page.locator(".chat-work-file-count");
    await expect(files).toHaveText("· 3 files changed");
    await expect(page.getByRole("button", { name: /files? changed/ })).toHaveCount(0);
    await expect(editRow(1).locator(".chat-file-change")).toBeVisible();
    expect(calls).toEqual([]);
    await expect(page.getByRole("button", {name:/Undo/})).toHaveCount(0);
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({width, height});
      if (width === 304) await page.evaluate(() => {
        document.body.classList.replace("chat-list-visible", "chat-list-hidden");
        document.querySelector(".chat-list-panel").hidden = true;
      });
      await files.scrollIntoViewIfNeeded();
      expect(await files.evaluate(node => { const r = node.getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth + 1; })).toBe(true);
      expect(await files.evaluate(node => node.scrollWidth <= node.clientWidth + 1 && node.scrollHeight <= node.clientHeight + 1)).toBe(true);
      await page.screenshot({ path: testInfo.outputPath(`edit-and-diff-${width}.png`) });
    }
    await page.reload();
    await fixture.emit(rows, true);
    await expect(cards).toHaveCount(1);
    await expandWork();
    for (const index of [1, 2, 3, 4]) await step(index).click();
    await expect(page.locator(".chat-file-change")).toHaveCount(4);
    await checkCodeOnce([1, 2, 3, 4]);
  } finally { await fixture.context.close(); }
});

test("the phone's route and the local network permission are shown 3ct", async ({ browser }, testInfo) => {
  let lan = "blocked";
  const actions = [];
  const fixture = await thinkingFixture(browser, 1280, (path, request) => {
    if (path === "/api/broker/status") return { state: "phone connected", paired_device: "Fixture phone", route: "lan", lan };
    if (path === "/api/broker") { actions.push(request.postDataJSON().action); lan = "on"; return { ok: true }; }
    return {};
  });
  try {
    const { page } = fixture;
    await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "phone" } })));
    await expect(page.getByText("Phone connected · lan")).toBeVisible();
    await expect(page.getByText("Blocked by Windows")).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("phone-blocked.png") });
    await page.getByRole("button", { name: "Allow", exact: true }).click();
    await expect(page.locator(".setting-row").filter({ hasText: "Local network" }).getByText("On", { exact: true })).toBeVisible();
    await expect(page.getByText("Phone connected · lan", { exact: true })).toBeVisible();
    await expect(page.locator("[data-action=broker-lan-allow]")).toHaveCount(0);
    await expect(page.getByText("Blocked by Windows")).toHaveCount(0);
    expect(actions).toEqual(["lan-allow"]);
    await page.screenshot({ path: testInfo.outputPath("phone-on.png") });
  } finally { await fixture.context.close(); }
});

test("the pairing card asks once, waits for the phone and says why a try ended 3dg", async ({ browser }, testInfo) => {
  test.setTimeout(120_000);
  const sent = [], qr = "data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='220' height='220'%3E%3Crect width='220' height='220' fill='white'/%3E%3C/svg%3E";
  const fresh = { code: "ABCD-EFGH-JKMN", qr, complete: false }, shown = { ...fresh, fingerprint: "1111 2222 3333 4444 5555 6666 7777 8888 9999 ABCD", pairing_id: "000102030405060708090a0b0c0d0e0f" };
  let status = { state: "not paired" };
  const fixture = await thinkingFixture(browser, 1280, (path, request) => {
    if (path === "/api/broker/status") return status;
    if (path === "/api/broker") {
      const body = request.postDataJSON(); sent.push(body);
      if (body.action === "hide") { status = {state:"not paired"}; return {ok:true}; }
      status = body.action === "pair" ? { state: "not paired", offer: shown } : { ...status, offer: { ...shown, confirmed: true } };
      return body.action === "confirm" ? { ok: true, confirmed: true } : shown;
    }
    return {};
  });
  try {
    const { page } = fixture;
    const shot = async (name) => { for (const width of [304, 1280]) { await page.setViewportSize({ width, height: 860 }); await page.screenshot({ path: testInfo.outputPath(`${name}-${width}.png`) }); } };
    await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "phone" } })));
    await page.setViewportSize({ width: 900, height: 700 });
    await page.getByRole("button", { name: "Pair a phone", exact: true }).click();
    const match = page.getByRole("button", { name: "They match", exact: true });
    await expect(match).toBeInViewport({ ratio: 1 });
    await expect(page.getByText(shown.fingerprint, { exact: true })).toBeInViewport({ ratio: 1 });
    await expect(page.locator(".pairing-qr")).toHaveCount(0);
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#settings-page .settings-content"))).toEqual([]);
    await page.screenshot({ path: testInfo.outputPath("compare-900.png") });
    await shot("fingerprints");
    await match.click();
    await expect(page.getByText("Waiting for the phone", { exact: true })).toBeVisible();
    await expect(match).toHaveCount(0);
    expect(sent).toEqual([{ action: "pair" }, { action: "confirm", pairing_id: shown.pairing_id }]);
    await shot("waiting");
    for (const [name, words] of [["phone-left", "The phone did not finish pairing. Scan the new code."], ["expired", "The code expired. Scan the new one."],
      ["connection", "The connection ended before the phone was paired. Try again."], ["refused", "The phone could not be paired. Try again."]]) {
      status = { state: "not paired", last_error: "raw words for the record", pairing_ended: words, offer: fresh };
      await expect(page.getByText(words, { exact: true })).toBeVisible({ timeout: 5000 });
      await expect(page.getByText(shown.fingerprint)).toHaveCount(0);
      await expect(page.getByText("raw words for the record")).toHaveCount(0);
      await shot(name);
    }
    status = { state: "holding", paired_device: "phone", pairing_ended: "Free holds one phone and one PC. Remove the other pairing, or get Pro." };
    await expect(page.getByText(status.pairing_ended, { exact: true })).toBeVisible({ timeout: 5000 });
    await expect(page.getByRole("button", { name: "Pair a phone", exact: true })).toBeVisible();
    await shot("plan-limit");
    const link = "https://agentb.app/pair#c=fixture&k=fixture&s=fixture";
    status = { state: "not paired", offer: { ...fresh, link } };
    await page.setViewportSize({ width: 900, height: 700 });
    await expect(page.locator("a:has(.pairing-qr)")).toHaveAttribute("href", link);
    await page.evaluate(() => window.dispatchEvent(new Event("blur")));
    await expect.poll(() => sent.at(-1)).toEqual({ action: "hide" });
    await expect(page.locator(".pairing-qr")).toHaveCount(0);
    await expect(page.getByRole("button", {name:"Show code"})).toBeVisible();
    await page.screenshot({path:testInfo.outputPath("hidden.png")});
    status = { state: "phone connected", paired_device: "Alex’s phone" };
    await expect(page.getByText("Paired with Alex’s phone", {exact:true})).toBeVisible();
    await expect(page.locator("[data-action=broker-revoke]")).toHaveText("Remove");
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#settings-page .settings-content"))).toEqual([]);
    await page.screenshot({path:testInfo.outputPath("paired.png")});
  } finally { await fixture.context.close(); }
});

test("paired phone scope is granted and revoked only in PC Settings 36b", async ({ browser }, testInfo) => {
  const settings = [{ id: "chat.text_size", label: "Text size", kind: "number", writable: false }];
  const approved = [], folders = [], routes = [], actions = [];
  const folder = "C:\\workspace\\fixture";
  const fixture = await thinkingFixture(browser, 1280, (path, request) => {
    if (path === "/api/broker/status") return { state: "phone connected", paired_device: "Fixture phone" };
    if (path === "/api/folder-picker") return { path: folder };
    if (path !== "/api/phone-access") return {};
    if (request.method() === "POST") {
      const body = request.postDataJSON();
      actions.push(body);
      if (body.action === "grant_setting") { approved.push(body.id); settings[0].writable = body.write; }
      if (body.action === "grant_folder") folders.push({ id: "fixture-folder", path: body.path, writable: body.write });
      if (body.action === "revoke_folder") folders.length = 0;
      if (body.action === "add_route") routes.push({ id: "0123456789abcdef", name: body.name, kind: "folder", folder: body.path, formats: body.formats });
      if (body.action === "remove_route") routes.length = 0;
    }
    return { paired: true, settings, approved, folders, routes };
  });
  try {
    const { page } = fixture;
    await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "phone" } })));
    const scope = page.locator(".phone-access-settings");
    await expect(scope).toBeVisible();
    await scope.getByRole("combobox", { name: "Phone access mode" }).selectOption("write");
    await scope.getByRole("button", { name: "Grant", exact: true }).click();
    await expect(scope.getByText("Read and write", { exact: true }).last()).toBeVisible();
    await scope.getByRole("button", { name: "Choose folder…" }).first().click();
    await expect(scope.getByText(folder, { exact: true })).toBeVisible();
    expect(actions.map(({ action }) => action)).toEqual(["grant_setting", "grant_folder"]);
    expect(actions.every(({ write }) => write)).toBe(true);
    // item 379: a capture route is a name, a folder and its formats, beside the grants
    await scope.getByRole("textbox", { name: "Capture route name" }).fill("Receiving");
    await scope.getByRole("combobox", { name: "Capture route formats" }).selectOption("csv,json");
    await scope.getByRole("button", { name: "Choose folder…" }).last().click();
    await expect(scope.locator(".setting-row").filter({ hasText: "Receiving" })).toContainText(`${folder} · CSV, JSON`);
    expect(actions.at(-1)).toMatchObject({ action: "add_route", name: "Receiving", path: folder, formats: ["csv", "json"] });
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await scope.locator(".setting-row").first().scrollIntoViewIfNeeded();
      expect(await scope.evaluate(node => node.scrollWidth <= node.clientWidth + 1)).toBe(true);
      await page.screenshot({ path: testInfo.outputPath(`phone-access-${width}.png`) });
    }
    await scope.locator(".setting-row").filter({ hasText: "Receiving" }).getByRole("button", { name: "Remove" }).click();
    expect(actions.at(-1)).toMatchObject({ action: "remove_route", id: "0123456789abcdef" });
    await scope.locator(".setting-row").filter({ hasText: folder }).getByRole("button", { name: "Revoke" }).click();
    await expect(scope.getByText(folder, { exact: true })).toHaveCount(0);
    expect(actions.at(-1)).toMatchObject({ action: "revoke_folder", id: "fixture-folder" });
  } finally {
    await fixture.context.close();
  }
});

test("33a shows scheduled text on demand and tracks operator expiry", async ({ browser }, testInfo) => {
  const sent = "## Scheduled skill: fixture\n\nLook at the example.\nDaily fixture prompt.";
  let reads = 0;
  const fixture = await thinkingFixture(browser, 1280, (path, request) => {
    if (path.endsWith("/scheduled-text")) {
      expect(new URL(request.url()).searchParams.get("message_id")).toBe("scheduled-ask-r1");
      reads++;
      return { text: sent };
    }
    return {};
  });
  const { page } = fixture;
  const entries = [{ type: "user", key: "message:scheduled-ask-r1", text: "Fixture job\n\nDaily fixture prompt.", scheduled_text_available: true }];
  try {
    await fixture.emit(entries, true, { origin: "scheduled" });
    const caret = page.getByText("Sent to the model", { exact: true });
    await expect(caret).toBeVisible();
    expect(reads).toBe(0);
    await caret.click();
    await expect.poll(() => page.locator(".chat-scheduled-text pre").textContent()).toBe(sent);
    expect(reads).toBe(1);
    await page.screenshot({ path: testInfo.outputPath("scheduled-text.png") });
  } finally { await fixture.context.close(); }
});

test("339 malformed model replies show plain stop notices", async ({ browser }, testInfo) => {
  const fixture = await thinkingFixture(browser);
  const { page } = fixture;
  try {
    const outcomes = [
      ["malformed_turn", "The model started a tool call and sent none"],
      ["malformed_turn", "The model named a tool that is not offered"],
      ["length", "The model's tool call was cut off"],
    ];
    const stop = (reason, detail, index) => ({ type: "notice", key: `stop-${index}`, run_id: `run-${index}`, event: { type: "run.stopped", data: { reason, detail } } });
    await fixture.emit(outcomes.map(([reason, detail], index) => stop(reason, detail, index)), true);
    for (const [, detail] of outcomes) await expect(page.getByText(detail, { exact: true })).toBeVisible();
    for (const width of [304, 1280, 1920]) {
      await page.setViewportSize({ width, height: width === 304 ? 480 : 900 });
      if (width === 304) await page.evaluate(() => {
        document.body.classList.replace("chat-list-visible", "chat-list-hidden");
        document.querySelector(".chat-list-panel").hidden = true;
      });
      expect(await page.locator(".chat-notice-row:visible").evaluateAll(rows => rows.every(row => row.scrollWidth <= row.clientWidth + 1))).toBe(true);
      await page.screenshot({ path: testInfo.outputPath(`malformed-stop-${width}.png`) });
    }
  } finally { await fixture.context.close(); }
});

test("332 delivers files once below the answer", async ({ browser }, testInfo) => {
  const actions = [];
  const fixture = await thinkingFixture(browser, 1280, (path, request) => {
    if (path === "/api/open-file" || path === "/api/open-folder") actions.push([path, request.postDataJSON()]);
    return {};
  });
  const { page } = fixture;
  const pixel = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/n6kAAAAASUVORK5CYII=", "base64");
  await page.route("**/api/files/*", route => {
    const name = new URL(route.request().url()).pathname;
    if (name.endsWith("missing.txt")) return route.fulfill({ status: 404 });
    if (route.request().method() === "HEAD") return route.fulfill({ headers: { "content-length": "1024" } });
    return route.fulfill({ contentType: "application/octet-stream", headers: { "content-disposition": 'attachment; filename=chart.png' }, body: pixel });
  });
  const reply = files => [
    ...files.map((path, index) => ({ type: "tool", key: `write-${index}`, run_id: "run", callID: `call-${index}`, name: "write_file", args: { path }, result: { ok: true, file: { path, bytes: 1024 } } })),
    { type: "agent", key: "answer", run_id: "run", text: "The report is ready.", done: true },
    ...(files.length ? [{ type: "notice", key: "delivery", run_id: "run", event: { type: "files.delivered", data: { mode: "both", explicit: true, items: files.map(path => ({ source_path: path, status: "copied", exchange_path: path })) } } }] : []),
  ];
  try {
    const cards = page.locator(".chat-delivered-file");
    await fixture.emit(reply(["report.txt"]), true);
    await expect(cards).toHaveCount(1);
    await expect(page.locator(".chat-response-answer")).toHaveText("The report is ready.");
    await expect(cards.first()).toContainText("Document · 1.0 KiB");
    expect(await cards.first().evaluate(node => node.getBoundingClientRect().top >= document.querySelector(".chat-response-answer").getBoundingClientRect().bottom && !node.closest(".chat-work-fold"))).toBe(true);
    await page.locator(".chat-work-summary-toggle").click();
    await expect(page.locator(".chat-work-fold .file-chip")).toHaveCount(0);
    await expect(page.getByText(/delivery:|Files delivered/i)).toHaveCount(0);
    await cards.getByRole("button", { name: "Open", exact: true }).click();
    await cards.getByRole("button", { name: "Show in folder" }).click();
    expect(actions).toEqual(["/api/open-file", "/api/open-folder"].map(path => [path, { session_id: "thought", path: "report.txt", scope: "exchange" }]));
    await fixture.emit(reply(["report.txt", "chart.png", "table.csv", "archive.zip", "missing.txt"]), true);
    await expect(cards.filter({ visible: true })).toHaveCount(3);
    await expect(cards.nth(1)).toContainText("Image · 1.0 KiB · 1 × 1");
    await expect(cards.nth(1).locator("img")).toBeVisible();
    await page.getByText("and 2 more files", { exact: true }).click();
    await expect(cards.filter({ visible: true })).toHaveCount(5);
    await expect(cards.last()).toContainText("No longer on disk");
    await expect(cards.last().getByRole("button", { name: "Open", exact: true })).toHaveCount(0);
    await fixture.emit(reply(["report.txt", "chart.png"]), true);
    await expect(cards).toHaveCount(2);
    const worked = page.locator('.chat-work-summary-toggle[aria-expanded="true"]');
    if (await worked.count()) await worked.click();
    for (const width of [1280, 1920, 304]) {
      await page.setViewportSize({ width, height: width === 304 ? 480 : 900 });
      if (width === 304) await page.evaluate(() => {
        document.body.classList.replace("chat-list-visible", "chat-list-hidden");
        document.querySelector(".chat-list-panel").hidden = true;
      });
      await expect(cards.first()).toBeVisible();
      if (width === 304) await cards.first().evaluate(node => node.scrollIntoView({ block: "start" }));
      expect(await cards.evaluateAll(nodes => nodes.every(node => node.getBoundingClientRect().right <= innerWidth && node.scrollWidth <= node.clientWidth + 1))).toBe(true);
      await page.screenshot({ path: testInfo.outputPath(`file-cards-${width}.png`) });
    }
    await fixture.emit(reply([]), true);
    await expect(cards).toHaveCount(0);
    await expect(page.getByText(/delivery:|Files delivered/i)).toHaveCount(0);
  } finally { await fixture.context.close(); }
});

for (const width of [304, 1920]) {
  test(`turn work summary fits at ${width}px 337`, async ({ browser }) => {
    const fixture = await thinkingFixture(browser, width);
    try {
      const { page } = fixture;
      const reply = { type: "agent", key: "reply", run_id: "run", text: "Inspection is complete.", done: true };
      const tool = { type: "tool", key: "fixture-tool", run_id: "run", name: "read_file", args: { path: "fixture.txt" }, result: { ok: true, ms: 20 } };
      const stop = { type: "notice", key: "stop", run_id: "run", event: { type: "run.stopped", data: { reason: "done", time: { total_ms: 24000 }, usage: { sent: 320, cached: 100, written: 40 } } } };
      for (const done of [false, true]) {
        await fixture.emit(done ? [fixtureThought, tool, reply, stop] : [fixtureThought, tool], done);
        const head = page.locator(".chat-work-summary-toggle:visible");
        await expect(head).toHaveCount(1);
        expect(await head.evaluate(node => node.scrollWidth - node.clientWidth)).toBeLessThanOrEqual(1);
        expect(await head.evaluate(node => node.getBoundingClientRect().right)).toBeLessThanOrEqual(width);
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#chat-log"))).toEqual([]);
        await page.screenshot({ path: `logs/evidence/rel-1.62.325/${done ? "finished" : "live"}-${width}.png` });
      }
    } finally {
      await fixture.context.close();
    }
  });
}

test("jump to latest only changes when the reader leaves or reaches the bottom 302", async ({ browser }) => {
  const fixture = await thinkingFixture(browser);
  const { page } = fixture;
  const log = page.locator("#chat-log"), arrow = page.locator(".chat-jump");
  const history = Array.from({ length: 36 }, (_, index) => ({ type: "user", key: `previous-${index}`, text: `Fixture message ${index}` }));
  const tool = { type: "tool", key: "read", run_id: "run", name: "read_file", args: { path: "fixture.txt" }, result: { ok: true, ms: 20 } };
  const chunk = (index) => fixture.emit([...history, tool, { type: "agent", key: "reply", run_id: "run", text: `Fixture reply fragment ${index}.` }]);
  try {
    await chunk(0);
    await expect(arrow).toBeHidden();
    await arrow.evaluate((node) => {
      globalThis.jumpChanges = [];
      new MutationObserver((changes) => jumpChanges.push(...changes.map((item, index) => index + 1 < changes.length ? changes[index + 1].oldValue !== null : node.hidden)))
        .observe(node, { attributes: true, attributeOldValue: true, attributeFilter: ["hidden"] });
    });
    const logBox = await log.boundingBox();
    await page.mouse.move(logBox.x + logBox.width / 2, logBox.y + logBox.height / 2);
    await page.mouse.wheel(0, -100000); // he scrolls away (item 30b: only his scrolling moves it)
    for (let index = 1; index <= 5; index++) await chunk(index);
    await expect(arrow).toBeVisible();
    expect(await page.evaluate(() => jumpChanges)).toEqual([false]);
    for (const width of [800, 1920, 1280]) {
      await page.setViewportSize({ width, height: 860 });
      await chunk(width);
      const offsets = await arrow.evaluate(button => {
        const card = button.getBoundingClientRect();
        const input = document.querySelector(".chat-input-wrap").getBoundingClientRect();
        const range = document.createRange();
        range.selectNodeContents(button);
        const glyph = (button.querySelector("svg") || range).getBoundingClientRect();
        return {
          card: card.left + card.width / 2 - input.left - input.width / 2,
          glyphX: glyph.left + glyph.width / 2 - card.left - card.width / 2,
          glyphY: glyph.top + glyph.height / 2 - card.top - card.height / 2,
        };
      });
      expect(Math.abs(offsets.card)).toBeLessThanOrEqual(1);
      expect(Math.abs(offsets.glyphX)).toBeLessThanOrEqual(0.5);
      expect(Math.abs(offsets.glyphY)).toBeLessThanOrEqual(0.5);
    }
    await arrow.click();
    await expect(arrow).toBeHidden();
    await log.locator(".chat-work-summary-toggle").dispatchEvent("click");
    await page.mouse.move(logBox.x + logBox.width / 2, logBox.y + logBox.height / 2);
    await page.mouse.wheel(0, 100000); // he scrolls to the very bottom
    await page.evaluate(() => new Promise(requestAnimationFrame));
    await page.evaluate(() => { jumpChanges.length = 0; });
    for (let index = 6; index <= 9; index++) await chunk(index);
    expect(await page.evaluate(() => jumpChanges)).toEqual([]);
    await expect(arrow).toBeHidden();
  } finally {
    await fixture.context.close();
  }
});

test("33j small wheel steps reach the real bottom without a viewport shift", async ({ browser }, testInfo) => {
  for (const [width, zoom] of [[304, 1], [1280, 1], [1920, 1.25]]) {
    const fixture = await thinkingFixture(browser, width, null, zoom);
    const { page } = fixture;
    const log = page.locator("#chat-log"), arrow = page.locator("#chat-jump");
    const history = Array.from({ length: 60 }, (_, index) => ({ type: "user", key: `wheel-${index}`, text: `Fixture entry ${index}` }));
    const measure = () => page.evaluate(() => {
      const log = document.getElementById("chat-log"), composer = document.getElementById("chat-composer");
      const frame = node => [node.offsetTop, node.offsetHeight, node.clientHeight, node.clientWidth];
      return { log: frame(log), composer: frame(composer), remaining: log.scrollHeight - log.clientHeight - log.scrollTop };
    });
    try {
      await fixture.emit(history, true);
      await expect(arrow).toBeHidden();
      const before = await measure();
      const box = await log.boundingBox();
      await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
      await page.mouse.wheel(0, -20);
      await expect(arrow).toBeVisible();
      const away = await measure();
      expect(away.log).toEqual(before.log);
      expect(away.composer).toEqual(before.composer);
      expect(away.remaining).toBeGreaterThan(8);
      await page.mouse.wheel(0, 5);
      await expect.poll(async () => (await measure()).remaining).toBeLessThan(away.remaining);
      const near = await measure();
      expect(near.remaining).toBeGreaterThan(1);
      await expect(arrow).toBeVisible();
      await page.screenshot({ path: testInfo.outputPath(`near-bottom-${width}-${zoom}.png`) });
      await page.mouse.wheel(0, 120);
      await expect(arrow).toBeHidden();
      expect((await measure()).remaining).toBeLessThanOrEqual(1);
    } finally {
      await fixture.context.close();
    }
  }
});

test("33j reports the first response wait after stopping and submitting again", async ({ browser }) => {
  const requests = [];
  const fixture = await thinkingFixture(browser, 1280, (path, request) => {
    if (request.method() === "POST") requests.push(path);
    return {};
  });
  const { page } = fixture;
  const at = Date.now();
  const waiting = run_id => ({
    run: { status: "running", run_id },
    activity: { started_at: at - 24000, stage: "call_model", stage_state: "enter", state_started_at: at - 5000, stream: { started_at: at - 5000 } },
    model_busy: { detail: "connected; waiting for model response" },
  });
  try {
    await fixture.emit([], false, waiting("run"));
    const active = page.locator(".chat-work-fold:not(.finished) .chat-work-summary-toggle");
    await expect(active).toHaveText(/waiting for model response · 0 steps · [56]s/);
    await page.getByRole("button", { name: /^Stop active run/ }).click();
    await expect.poll(() => requests.includes("/api/stop")).toBe(true);
    await fixture.emit([], true, { model_busy: null });
    await page.locator("#chat-task").fill("Continue");
    await page.locator("#chat-send").click();
    await expect.poll(() => requests.includes("/api/message")).toBe(true);
    await fixture.emit([], false, waiting("resumed"));
    await expect(active).toHaveText(/waiting for model response · 0 steps · [5-9]s/);
    await fixture.emit([{ type: "agent", key: "resumed-reply", run_id: "resumed", text: "The response is arriving." }], false, {
      run: { status: "running", run_id: "resumed" }, model_busy: null,
      activity: { stage: "call_model", stage_state: "enter", stream: { total_chars: 25 } },
    });
    await expect(active).toContainText("writing");
  } finally {
    await fixture.context.close();
  }
});

test("323 holds the pause timer and shows only worked time", async ({ browser }, testInfo) => {
  const fixture = await thinkingFixture(browser);
  const { page } = fixture;
  const showChat = () => page.evaluate(() => {
    document.body.classList.remove("chat-list-visible");
    document.body.classList.add("chat-list-hidden");
    document.querySelector(".chat-list-panel").hidden = true;
  });
  try {
    for (const width of [304, 1280, 1920]) {
      await page.setViewportSize({ width, height: width === 304 ? 254 : width === 1280 ? 860 : 1080 });
      const now = Date.now();
      const approval = { type: "notice", key: "pause", run_id: "run", event: { type: "approval.required",
        data: { call_id: "outside", kind: "tool", name: "read_file", boundary_escape: true } } };
      const tool = { type: "tool", key: "read", run_id: "run", name: "read_file", args: { path: "fixture.txt" }, result: { ok: true, ms: 2000 } };
      await fixture.emit([approval], false, { run: { status: "paused", paused_for: "approval", run_id: "run" },
        pending_approval: approval, activity: { started_at: now - 70_000, state_started_at: now - 60_000, worked_ms: 10_000 } });
      if (width === 304) await showChat();
      await expect(page.locator(".chat-work-summary-toggle")).toContainText(/waiting for you.* · 10s$/);
      await page.screenshot({ path: testInfo.outputPath("paused-" + width + ".png") });
      await fixture.emit([tool, { type: "agent", key: "reply", run_id: "run", text: "Finished.", done: true },
        { type: "notice", key: "stop", run_id: "run", event: { type: "run.stopped", data: {
          reason: "done", time: { total_ms: 80000, waiting_ms: 60000, model_ms: 18000, tool_ms: 2000 } } } }],
        true, { pending_approval: null, run: { status: "idle", last_run_id: "run" } });
      if (width === 304) await showChat();
      await expect(page.locator(".chat-turn-end")).toContainText(/Done\s*·\s*<1 min/);
      await page.locator(".chat-work-summary-toggle").scrollIntoViewIfNeeded();
      const failures = await page.evaluate(collectLayoutSnapshot, "body").then(auditLayoutSnapshot);
      expect(failures.filter(({ element }) => element.includes("chat-turn-end") || element.includes("chat-work-summary"))).toEqual([]);
      await page.screenshot({ path: testInfo.outputPath("finished-" + width + ".png") });
      const endedAt = new Date(new Date().setHours(14, 49, 0, 0)).toISOString();
      await fixture.emit([tool, { type: "notice", key: "empty-stop", run_id: "run", event: {
        type: "run.stopped", ts: endedAt, data: { reason: "reply_empty_reasoning_shown", time: { total_ms: 1_439_300 } },
      } }], true, { pending_approval: null, run: { status: "idle", last_run_id: "run" } });
      if (width === 304) await showChat();
      const ended = /The model sent (an empty reply|no answer\. Its thinking is shown)\.\s*·\s*24 min\s*·\s*2:49\s*PM/i;
      await expect(page.locator(".chat-turn-end")).toContainText(ended);
      await expect(page.locator(".chat-notice-row").last()).toContainText(ended);
      await expect(page.locator(".chat-notice-row").last()).not.toContainText(/failed|1439/i);
      await expect(page.locator(".chat-notice-row").last()).not.toHaveClass(/\balarm\b/);
      const endedLayout = await page.evaluate(collectLayoutSnapshot, "body").then(auditLayoutSnapshot);
      expect(endedLayout.filter(({ element }) => /chat-turn-end|chat-notice-row/.test(element))).toEqual([]);
      await page.screenshot({ path: testInfo.outputPath("ended-635-" + width + ".png") });
    }
  } finally {
    await fixture.context.close();
  }
});

test("question card text copies without answering on a drag", async ({ browser }, info) => {
  const fixture = await thinkingFixture(browser);
  const { context, page } = fixture;
  const question = "Which result should be kept?";
  const approval = { type: "notice", key: "ask-copy", run_id: "run", event: { type: "approval.required", data: {
    call_id: "ask-copy", name: "ask", kind: "question", question, choices: ["Keep the first result", "Keep the second result"],
  } } };
  try {
    await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: "http://localhost" });
    await context.addInitScript(() => {
      window.questionAnswers = [];
      const fetch = window.fetch;
      window.fetch = (path, options) => {
        if (String(path).endsWith("/api/approve")) window.questionAnswers.push(JSON.parse(options.body));
        return fetch(path, options);
      };
    });
    await page.goto("http://localhost/chat?setup=skip&session=thought");
    await fixture.emit([], false, { pending_approval: approval });
    const card = page.locator("#chat-pending-approval [data-card=question]");
    const headline = card.locator(".command-say");
    const choice = card.getByRole("button", { name: "Keep the first result" });
    const secondChoice = card.getByRole("button", { name: "Keep the second result" });
    await expect(headline).toHaveText(question);
    await card.screenshot({ path: info.outputPath("question-card-1280.png"), animations: "disabled" });

    const drag = async (first, last = first) => {
      const edge = (node, atEnd) => {
        const range = document.createRange();
        range.selectNodeContents(node);
        const boxes = range.getClientRects();
        const rect = atEnd ? boxes[boxes.length - 1] : boxes[0];
        return { x: atEnd ? rect.right - 1 : rect.left + 1, y: rect.top + rect.height / 2 };
      };
      const start = await first.evaluate(edge, false);
      const end = await last.evaluate(edge, true);
      await page.evaluate(() => getSelection().removeAllRanges());
      await page.mouse.move(start.x, start.y);
      await page.mouse.down();
      await page.mouse.move(end.x, end.y, { steps: 16 });
      await page.mouse.up();
      return page.evaluate(() => getSelection().toString());
    };
    expect(await drag(headline, secondChoice)).toContain(question);
    await page.keyboard.press("Control+C");
    await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toContain(question);
    expect(await page.evaluate(() => navigator.clipboard.readText())).toContain("Keep the first result");
    expect(await drag(choice)).toContain("Keep the first result");
    expect(await page.evaluate(() => window.questionAnswers)).toEqual([]);
    await choice.click();
    await expect.poll(() => page.evaluate(() => window.questionAnswers)).toEqual([
      { session_id: "thought", call_id: "ask-copy", decision: "", answer: "Keep the first result" },
    ]);

    await fixture.emit([{ ...approval, decision: "answered", answer: "Keep the first result" }], true, { pending_approval: null });
    const answered = page.locator("#chat-log .chat-answered");
    await answered.locator("summary").click();
    const details = answered.locator(".chat-work-detail");
    expect(await drag(details)).toContain(question);
    await page.keyboard.press("Control+C");
    await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toContain("Keep the first result");
  } finally { await context.close(); }
});

test("a pasted answer fits the question card before it is sent 3c4", async ({ browser }) => {
  const fixture = await thinkingFixture(browser);
  const { page } = fixture;
  try {
    await fixture.emit([], false, { run: { status: "running", run_id: "run" }, pending_approval: { type: "notice", key: "ask-card", run_id: "run", event: { type: "approval.required", data: { call_id: "ask-1", name: "ask", kind: "question", question: "Which result should be kept?", choices: ["First", "Second", "Both"] } } } });
    const typed = page.locator('.approval-answer');
    await expect(typed).toBeVisible();
    // item 3c4: a pasted five-line answer is all in view before it is sent, and is sent with its lines
    const pasted = Array.from({ length: 5 }, (_, line) => `Line ${line + 1}: ` + "fixture answer text ".repeat(4).trim()).join("\n");
    const sent = [];
    await page.route("**/api/approve", (route) => { sent.push(route.request().postDataJSON()); return route.fulfill({ status: 200, contentType: "application/json", body: "{}" }); });
    await typed.evaluate((node, text) => { const data = new DataTransfer(); data.setData("text/plain", text); node.focus(); node.dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, bubbles: true, cancelable: true })); document.execCommand("insertText", false, text); }, pasted);
    await expect(typed).toHaveValue(pasted);
    expect(await typed.evaluate((node) => node.scrollHeight <= node.clientHeight + 1 && node.getBoundingClientRect().width >= node.closest(".card-content").getBoundingClientRect().width - 1)).toBe(true);
    await page.screenshot({ path: "logs/evidence/rel-1.62.624/pasted-before-send-1280.png", fullPage: true });
    for (const [width, height] of [[304, 640], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await page.evaluate((show) => { const panel = document.querySelector(".chat-list-panel"), handle = document.querySelector(".chat-list-handle"); document.body.classList.toggle("chat-list-visible", show); document.body.classList.toggle("chat-list-hidden", !show); panel.hidden = !show; handle.hidden = show; }, width > 360);
      // past about eight lines the field scrolls; five lines that wrap at 304 may reach it
      if (width > 360) expect(await typed.evaluate((node) => node.scrollHeight <= node.clientHeight + 1)).toBe(true);
      await page.screenshot({ path: `logs/evidence/rel-1.62.624/pasted-before-send-${width}.png` });
    }
    await page.setViewportSize({ width: 1280, height: 860 });
    await typed.press("Shift+Enter");
    await expect(typed).toHaveValue(pasted + "\n");
    await page.locator(".approval-actions button", { hasText: "Send" }).click();
    await expect.poll(() => sent.at(-1)?.answer).toBe(pasted);
    await typed.fill("Second");
    await typed.press("Enter");
    await expect.poll(() => sent.at(-1)?.answer).toBe("Second");
  } finally {
    await fixture.context.close();
  }
});

test("an answered question shows the answer in plain view 302 3c2", async ({ browser }, testInfo) => {
  const question = (key, decision, answer) => ({ type: "notice", key, run_id: "run", ...(decision ? { decision, answer } : {}), event: { type: "approval.required", data: { kind: "question", call_id: key, question: key === "pick" ? "Which fixture?" : "Name the fixture", choices: key === "pick" ? ["Alpha", "Beta"] : [] } } });
  const ask = (key, content) => ({ type: "tool", key: `tool-${key}`, callID: key, run_id: "run", name: "ask", args: { question: "Which fixture?" }, content, result: { ok: true, ms: 20 } });
  const typed = "A typed fixture answer that is long enough to be cut at one line in the narrowest chat window";
  const answered = [question("pick", "answered", "Beta"), ask("pick", "Beta"), question("name", "answered", typed), ask("name", typed), { type: "agent", key: "reply", run_id: "run", text: "Done.", done: true }];
  const live = await thinkingFixture(browser);
  try {
    await live.emit([question("pick")], false, { run: { status: "running", run_id: "run" } });
    await expect(live.page.locator(".chat-answered")).toHaveCount(0);
    await live.emit(answered.slice(0, 2), false, { run: { status: "running", run_id: "run" } });
    await expect(live.page.locator(".chat-answered .chat-work-phrase")).toHaveText("You answered: Beta");
    await live.page.screenshot({ path: testInfo.outputPath("answered-choice-live.png") });
  } finally {
    await live.context.close();
  }
  for (const width of [304, 1280, 1920]) {
    const reopened = await thinkingFixture(browser, width);
    const { page } = reopened;
    try {
      await reopened.emit(answered, true);
      const lines = page.locator(".chat-answered .chat-work-phrase");
      await expect(lines).toHaveText(["You answered: Beta", `You answered: ${typed}`]);
      await expect(lines.nth(1)).toBeVisible();
      expect(await lines.nth(1).evaluate(node => getComputedStyle(node).textOverflow)).toBe("ellipsis");
      await page.locator(".chat-answered summary").nth(1).click();
      await expect(page.locator(".chat-answered .chat-work-detail").nth(1)).toHaveText(`Name the fixture\n${typed}`);
      const failures = await page.evaluate(collectLayoutSnapshot, "body").then(auditLayoutSnapshot);
      expect(failures.filter(({ element }) => element.includes("chat-answered"))).toEqual([]);
      await page.screenshot({ path: testInfo.outputPath(`answered-reopened-${width}.png`) });
    } finally {
      await reopened.context.close();
    }
  }
});

test("the turn-end line ends with the tokens the turn wrote 3ca", async ({ browser }) => {
  const folder = "logs/evidence/rel-1.62.630"; await mkdir(folder, { recursive: true });
  const turn = (run, text, usage) => [
    { type: "user", key: `ask-${run}`, run_id: run, text: `Question ${run}` },
    { type: "agent", key: `reply-${run}`, run_id: run, text, done: true },
    { type: "notice", key: `stop-${run}`, run_id: run, event: { type: "run.stopped", data: { reason: "done", time: { total_ms: 192000, model_ms: 190000 }, ...(usage ? { usage } : {}) } } },
  ];
  const turns = [...turn("long", "A long answer.", { sent: 412345, cached: 380000, written: 8549, cache_unknown: 0 }), ...turn("short", "Short.", { sent: 1200, cached: 0, written: 640, cache_unknown: 1 }), ...turn("bare", "No usage.", null)];
  for (const width of [304, 1280, 1920]) {
    const fixture = await thinkingFixture(browser, width);
    const { page } = fixture;
    try {
      for (const done of [false, true]) {
        await fixture.emit(turns, done, { run: { status: "idle", last_run_id: "bare" } });
        const lines = page.locator(".chat-turn-end");
        await expect(lines).toHaveCount(3);
        await expect(lines.nth(0)).toContainText(/Done\s*·\s*3 min.*·\s*8\.5K tokens$/);
        await expect(lines.nth(0).getByText("8.5K tokens")).toHaveAttribute("title", "wrote 8.5K · read 412K (380K from cache)");
        await expect(lines.nth(1)).toContainText(/·\s*640 tokens$/);
        await expect(lines.nth(1).getByText("640 tokens")).toHaveAttribute("title", "wrote 640 · read 1.2K");
        await expect(lines.nth(2)).not.toContainText("tokens");
        const failures = await page.evaluate(collectLayoutSnapshot, "body").then(auditLayoutSnapshot);
        expect(failures.filter(({ element }) => element.includes("chat-turn-end"))).toEqual([]);
      }
      await page.screenshot({ path: `${folder}/turn-end-tokens-${width}.png` });
    } finally {
      await fixture.context.close();
    }
  }
});

test("the x on a question skips it and it folds into the chat 3c8", async ({ browser }) => {
  const folder = "logs/evidence/rel-1.62.628"; await mkdir(folder, { recursive: true });
  const card = { type: "notice", key: "ask-card", run_id: "run", event: { type: "approval.required", data: { call_id: "ask-1", name: "ask", kind: "question", question: "Which result should be kept?", choices: ["First", "Second", "Both"] } } };
  const skippedLine = "The person closed the question without answering.";
  const after = [{ ...card, decision: "deny" }, { type: "tool", key: "tool-ask-1", callID: "ask-1", run_id: "run", name: "ask", args: { question: "Which result should be kept?" }, content: skippedLine, result: { ok: true, ms: 20 } }, { ...fixtureThought, key: "next-step", reasoning: "Going on without an answer." }];
  for (const width of [304, 1280, 1920]) {
    const fixture = await thinkingFixture(browser, width);
    const { page } = fixture;
    try {
      await fixture.emit([], false, { run: { status: "running", run_id: "run" }, pending_approval: card });
      const x = page.getByRole("button", { name: "Close", exact: true });
      await expect(x).toBeVisible();
      // the x sits in the card's upper right corner, inside the card
      expect(await x.evaluate(node => { const box = node.getBoundingClientRect(), outer = node.closest(".approval-card").getBoundingClientRect(); return box.right <= outer.right && outer.right - box.right < 12 && box.top - outer.top < 12; })).toBe(true);
      await page.screenshot({ path: `${folder}/question-with-x-${width}.png` });
      const sent = [];
      await page.route("**/api/approve", (route) => { sent.push(route.request().postDataJSON()); return route.fulfill({ status: 200, contentType: "application/json", body: "{}" }); });
      await x.click();
      await expect.poll(() => sent).toEqual([{ session_id: "thought", call_id: "ask-1", decision: "deny" }]);
      await fixture.emit(after, false, { run: { status: "running", run_id: "run" }, pending_approval: null });
      const row = page.locator(".chat-answered");
      await expect(row.locator(".chat-work-phrase")).toHaveText("You skipped this question");
      await row.locator("summary").click();
      await expect(row.locator(".chat-work-detail")).toHaveText("Which result should be kept?\nFirst\nSecond\nBoth");
      await page.screenshot({ path: `${folder}/skipped-open-${width}.png` });
      await fixture.emit(after, true, { run: { status: "idle" }, pending_approval: null });
      await expect(page.locator(".chat-answered .chat-work-phrase")).toHaveText("You skipped this question");
      await page.screenshot({ path: `${folder}/skipped-reopened-${width}.png` });
    } finally {
      await fixture.context.close();
    }
  }
});

test("Simplify folds a question and the agent asks it again in plain words 3cb", async ({ browser }) => {
  test.setTimeout(90000);
  const folder = "logs/evidence/rel-1.62.631"; await mkdir(folder, { recursive: true });
  const ask = (id, question, choices) => ({ type: "notice", key: `ask-card-${id}`, run_id: "run", event: { type: "approval.required", data: { call_id: id, name: "ask", kind: "question", question, choices } } });
  const card = ask("ask-1", "Should the reconciler upsert on the natural key or tombstone stale rows before the backfill?", ["Upsert", "Tombstone"]);
  const plain = ask("ask-2", "Two lists are being joined and some old entries are out of date. Should I update the old entries, or mark them as deleted first?", ["Update them", "Mark them deleted"]);
  const folded = { ...card, decision: "simplify" };
  for (const width of [304, 1280, 1920]) {
    const fixture = await thinkingFixture(browser, width);
    const { page } = fixture;
    try {
      await fixture.emit([], false, { run: { status: "running", run_id: "run" }, pending_approval: card });
      const simplify = page.getByRole("button", { name: "Simplify", exact: true });
      await expect(simplify).toBeVisible();
      // docs/CARDS.md: Send, then Simplify outlined, then Skip alone on the right, all inside the card
      const row = await page.locator(".command-actions button").evaluateAll((nodes) => nodes.map((node) => { const box = node.getBoundingClientRect(), outer = node.closest(".command-card").getBoundingClientRect(); return { text: node.textContent, left: box.left, right: outer.right - box.right, top: box.top }; }));
      expect(row.map((button) => button.text)).toEqual(["Send", "Simplify", "Skip"]);
      expect(row[0].left).toBeLessThan(row[1].left); expect(row[1].left).toBeLessThan(row[2].left); expect(row[2].right).toBeGreaterThanOrEqual(0); expect(row[2].right).toBeLessThan(24);
      await page.screenshot({ path: `${folder}/question-${width}.png` });
      const sent = [];
      await page.route("**/api/approve", (route) => { sent.push(route.request().postDataJSON()); return route.fulfill({ status: 200, contentType: "application/json", body: "{}" }); });
      await simplify.click();
      await expect.poll(() => sent).toEqual([{ session_id: "thought", call_id: "ask-1", decision: "simplify" }]);
      await fixture.emit([folded], false, { run: { status: "running", run_id: "run" }, pending_approval: plain });
      const answered = page.locator(".chat-answered");
      await expect(answered.locator(".chat-work-phrase")).toHaveText("You asked for a simpler version");
      await expect(page.getByText("Two lists are being joined")).toBeVisible();
      await page.screenshot({ path: `${folder}/simpler-question-${width}.png` });
      await fixture.emit([folded, { ...plain, decision: "answered", answer: "Update them" }], true, { run: { status: "idle" }, pending_approval: null });
      await expect(page.locator(".chat-answered .chat-work-phrase")).toHaveText(["You asked for a simpler version", "You answered: Update them"]);
      await answered.first().locator("summary").click();
      await expect(answered.first().locator(".chat-work-detail")).toHaveText("Should the reconciler upsert on the natural key or tombstone stale rows before the backfill?\nUpsert\nTombstone");
      await page.screenshot({ path: `${folder}/reopened-${width}.png` });
    } finally {
      await fixture.context.close();
    }
  }
});

test("repeat advice is a single row 2zz", async ({ browser }, testInfo) => {
  const line = "list_dir on . has given the same result 3 times; say what you need from the user, or finish.";
  for (const width of [304, 1280, 1920]) {
    const fixture = await thinkingFixture(browser, width);
    try {
      await fixture.emit([
        { type: "tool", key: "list", run_id: "run", name: "list_dir", args: { path: "." }, result: { ok: true, ms: 5 } },
        { type: "notice", key: "steer", run_id: "run", event: { type: "cycle.detected", data: { stage: "steer", line } } },
        { type: "agent", key: "answer", run_id: "run", text: "The listing is complete.", done: true },
      ], true);
      const log = fixture.page.locator("#chat-log");
      await log.locator(".chat-work-summary-toggle").click();
      const notice = log.getByText(line, { exact: true });
      await expect(notice).toHaveCount(1);
      await notice.scrollIntoViewIfNeeded();
      await expect(notice).toBeInViewport({ ratio: 1 });
      expect(auditLayoutSnapshot(await fixture.page.evaluate(collectLayoutSnapshot, "#chat-log"))).toEqual([]);
      await fixture.page.screenshot({ path: testInfo.outputPath(`repeat-${width}.png`) });
    } finally {
      await fixture.context.close();
    }
  }
});

test("size refusal shows the server sentence and request sizes once 2zx", async ({ browser }) => {
  const folder = "logs/evidence/rel-1.62.262";
  await mkdir(folder, { recursive: true });
  const sentence = "The fixture context limit is 200000 tokens.";
  const sizes = "Estimated prompt 199000 tokens · requested reply 1000 tokens";
  for (const width of [304, 1280, 1920]) {
    const fixture = await thinkingFixture(browser, width);
    try {
      await fixture.emit([{ type: "notice", key: "refusal", event: { type: "run.stopped", data: { reason: "model_error", detail: `${sentence}\n${sizes}` } } }], true);
      const log = fixture.page.locator("#chat-log");
      const notice = log.getByText(sentence, { exact: false });
      await expect(notice).toHaveCount(1);
      await expect(log).toContainText(sizes);
      await notice.scrollIntoViewIfNeeded();
      await expect(notice).toBeInViewport({ ratio: 1 });
      expect(auditLayoutSnapshot(await fixture.page.evaluate(collectLayoutSnapshot, "#chat-log"))).toEqual([]);
      await fixture.page.screenshot({ path: `${folder}/refusal-${width}.png` });
    } finally {
      await fixture.context.close();
    }
  }
});

test("two quick sends survive a delayed chat list refresh 2zn", async ({ browser }, testInfo) => {
  const fixture = await thinkingFixture(browser);
  const { page } = fixture;
  await fixture.emit([]);
  const input = page.locator("#chat-task");
  const posts = [];
  let holdRefresh = null;
  let refreshes = 0;
  await page.route("**/api/chats/tree", async route => {
    const hold = holdRefresh;
    holdRefresh = null;
    const name = `Refresh ${++refreshes}`;
    if (hold) { hold.started(name); await hold.released; }
    await route.fulfill({ json: { chats: [{ id: "thought", categories: ["pinned"] }], folders: [], categories: [{ id: "pinned", name }] } }); // A visible category names the refresh.
  });
  let reject;
  const rejection = new Promise(done => { reject = done; });
  const sendIDs = new Set();
  await page.route("**/api/message", async route => {
    const sendID = route.request().headers()["idempotency-key"];
    expect(sendID).toBeTruthy();
    expect(sendIDs.has(sendID)).toBe(false);
    sendIDs.add(sendID);
    const { session_id, text } = route.request().postDataJSON();
    if (text === "Rejected fixture.") {
      await rejection;
      return route.fulfill({ status: 409, json: { error: "the fixture refused the message" } });
    }
    posts.push({ session_id, text });
    return route.fulfill({ json: { queued: true } });
  });
  const send = async text => { await input.fill(text); await input.press("Enter"); };
  for (let index = 1; index <= 50; index++) {
    let release;
    const released = new Promise(done => { release = done; });
    const started = new Promise(done => { holdRefresh = { started: done, released }; });
    await send(`First fixture message ${index}.`);
    const firstRefresh = await started;
    const second = `Second fixture message ${index}.`;
    await input.fill(second);
    release();
    await expect(page.locator(".chat-list-group.category .chat-list-folder-name")).toHaveText(firstRefresh);
    const secondRefresh = `Refresh ${refreshes + 1}`;
    await input.press("Enter");
    await expect.poll(() => posts.length).toBe(index * 2);
    await expect(page.locator(".chat-list-group.category .chat-list-folder-name")).toHaveText(secondRefresh);
  }
  const expected = Array.from({ length: 50 }, (_, index) => ["First", "Second"].map(order => ({ session_id: "thought", text: `${order} fixture message ${index + 1}.` }))).flat();
  expect(posts).toEqual(expected);
  await send("Single fixture message.");
  await expect.poll(() => posts.at(-1)).toEqual({ session_id: "thought", text: "Single fixture message." });
  await expect(input).toHaveValue("");
  await send("Rejected fixture.");
  await input.fill("Newer fixture draft.");
  reject();
  await expect(page.locator("#chat-notice")).toContainText("not sent · the fixture refused the message");
  await expect(input).toHaveValue("Rejected fixture.\nNewer fixture draft.");
  for (const width of [304, 1280, 1920]) {
    await page.setViewportSize({ width, height: width === 304 ? 254 : width === 1280 ? 860 : 1080 });
    if (width === 304) {
      const edge = await page.locator(".chat-list-resize").boundingBox();
      await page.mouse.move(edge.x + 2, edge.y + 20);
      await page.mouse.down();
      await page.mouse.move(0, edge.y + 20);
      await page.mouse.up();
      await expect(page.locator(".chat-list-handle")).toBeVisible();
    }
    await expect(page.locator("#chat-notice")).toBeVisible();
    expect(await page.locator("#chat-notice").evaluate(node => node.scrollWidth <= node.clientWidth + 1)).toBe(true);
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#chat-log"))).toEqual([]);
    await page.screenshot({ path: testInfo.outputPath(`not-sent-${width}.png`) });
  }
  await fixture.context.close();
});

test("338 removes a queued bubble and restores its draft without replacing typing", async ({ browser }, testInfo) => {
  const queued = { type: "user", key: "message:queued", text: "Return this fixture message.",
    attachments: [{ path: "fixture.txt", name: "fixture.txt", bytes: 32 }] };
  let withdrawn = 0;
  const fixture = await thinkingFixture(browser, 1280, (path, request) => {
    if (path === "/api/message/withdraw") {
      expect(request.postDataJSON()).toEqual({ session_id: "thought", message_id: "queued" });
      withdrawn++;
      return { draft: { text: queued.text, attachments: queued.attachments } };
    }
    return {};
  });
  const { page } = fixture;
  const input = page.locator("#chat-task");
  const bubble = page.locator(".chat-user").filter({ hasText: queued.text });
  try {
    await fixture.emit([queued], false, { queued_messages: 1, queued_message_ids: ["queued"] });
    await expect(bubble.getByRole("button", { name: "Remove", exact: true })).toBeVisible();
    for (const width of [1280, 1920, 304]) {
      await page.setViewportSize({ width, height: width === 304 ? 254 : 860 });
      if (width === 304) await page.evaluate(() => {
        document.body.classList.add("chat-list-hidden");
        document.body.classList.remove("chat-list-visible");
        document.querySelector(".chat-list-panel").hidden = true;
      });
      await bubble.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".chat-queue-actions"))).toEqual([]);
      await page.screenshot({ path: testInfo.outputPath(`queued-${width}.png`) });
    }
    await page.setViewportSize({ width: 1280, height: 860 });
    await bubble.getByRole("button", { name: "Remove", exact: true }).click();
    await expect.poll(() => withdrawn).toBe(1);
    await fixture.emit([], false, { queued_messages: 0, queued_message_ids: [] });
    await expect(bubble).toHaveCount(0);
    await expect(input).toHaveValue(queued.text);
    await expect(page.locator("#chat-composer").getByText("fixture.txt", { exact: true })).toBeVisible();
    await page.reload();
    await fixture.emit([queued], false, { queued_messages: 1, queued_message_ids: ["queued"], model_unreachable: { host: "fixture" } });
    await input.fill("Keep this typing.");
    await bubble.getByRole("button", { name: "Remove", exact: true }).click();
    await expect.poll(() => withdrawn).toBe(2);
    await fixture.emit([], true, { queued_messages: 0, queued_message_ids: [] });
    await expect(bubble).toHaveCount(0);
    await expect(input).toHaveValue("Keep this typing.");
    const restore = page.getByRole("button", { name: "Restore removed message" });
    await expect(restore).toBeVisible();
    for (const width of [1280, 1920, 304]) {
      await page.setViewportSize({ width, height: width === 304 ? 254 : 860 });
      if (width === 304) await page.evaluate(() => {
        document.body.classList.add("chat-list-hidden");
        document.body.classList.remove("chat-list-visible");
        document.querySelector(".chat-list-panel").hidden = true;
      });
      await restore.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#chat-status-line"))).toEqual([]);
      await page.screenshot({ path: testInfo.outputPath(`removed-draft-held-${width}.png`) });
    }
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.reload();
    await fixture.emit([], true);
    await expect(bubble).toHaveCount(0);
    await restore.click();
    await expect(input).toHaveValue(queued.text);
    await expect(page.locator("#chat-composer").getByText("fixture.txt", { exact: true })).toBeVisible();
  } finally {
    await fixture.context.close();
  }
});

test("32m deletion result stays visible after the chat disappears", async ({ browser }, testInfo) => {
  for (const bulk of [false, true]) {
    let deleted = false;
    const message = `Deleted 1 chat · Folder "locked-fixture" left on disk: in use by another program`;
    const fixture = await thinkingFixture(browser, 1280, (path, request) => {
      if (path === "/api/chats/delete-all" || path === "/api/sessions/thought" && request.method() === "DELETE") {
        deleted = true;
        return { deleted: 1, message };
      }
      if (path === "/api/state" && deleted) return { sessions: {}, connections: [], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [] } };
      if (path === "/api/repositories") return [];
      return {};
    });
    const { page } = fixture;
    try {
      await fixture.emit([], true, { label: "Locked fixture" });
      const row = page.locator('.chat-list-row[data-session="thought"]');
      if (bulk) {
        await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "storage" } })));
        await page.getByRole("button", { name: "Delete all", exact: true }).click();
      } else {
        await row.hover();
        await row.locator(".chat-list-more").click();
        await row.getByRole("button", { name: "Delete", exact: true }).click();
      }
      await page.locator("[data-card=confirm]").getByRole("button", { name: "Delete", exact: true }).click();
      const status = page.getByRole("status").filter({ hasText: "Deleted 1 chat" });
      await expect(status).toHaveText(message);
      await expect(row).toHaveCount(0);
      for (const width of [304, 1280, 1920]) {
        await page.setViewportSize({ width, height: width === 304 ? 254 : 860 });
        if (!bulk && width === 304) await page.evaluate(() => {
          document.body.classList.add("chat-list-visible");
          document.body.classList.remove("chat-list-hidden");
          document.querySelector(".chat-list-panel").hidden = false;
        });
        await status.scrollIntoViewIfNeeded();
        expect(await status.evaluate(node => node.scrollWidth <= node.clientWidth + 1 && node.getBoundingClientRect().right <= innerWidth + 1)).toBe(true);
        await page.screenshot({ path: testInfo.outputPath(`${bulk ? "all" : "single"}-${width}.png`) });
      }
    } finally {
      await fixture.context.close();
    }
  }
});

test("credential needed opens the prefilled operator form and the table shows each kind 2zh 2zi 3c5", async ({ browser }, testInfo) => {
  test.setTimeout(45000);
  const credentials = [
    { name: "fixture-key", kind: "key", origin: "https://api.example.test:443", origins: ["https://api.example.test:443", "https://second.example.test:443"] },
    { name: "fixture-google", kind: "google", origin: "https://mail.example.test:443", account: "someone@example.org" },
  ];
  const requests = [];
  const fixture = await thinkingFixture(browser, 1280, (path, request) => {
    if (path !== "/api/credentials") return {};
    if (request.method() === "POST") requests.push(request.postDataJSON());
    return { credentials };
  }, 1, { services: { "fixture-tickets": { kind: "http", base_url: "https://api.example.test", auth: "stored:fixture-key", allowed_methods: ["GET"], allowed_headers: [] } } });
  const { page } = fixture;
  const origin = "https://graph.microsoft.com:443";
  await fixture.emit([{ type: "notice", key: "credential", run_id: "run", event: { type: "credential.needed", data: { kind: "microsoft", origin, name: "microsoft" } } }], false, { run: { status: "paused", run_id: "run" }, activity: { stage: "wait_user", stage_state: "enter" } });
  const row = page.getByRole("button", { name: "Open sign-ins" });
  await expect(row).toHaveCount(1);
  await expect(page.locator("#chat-log")).toContainText("A sign-in is needed");
  await expect(page.locator("#chat-log")).toContainText(origin);
  await page.screenshot({ path: testInfo.outputPath("credential-needed.png") });
  await row.click();
  const section = page.locator("#credential-settings");
  await expect(section.locator("#credential-kind")).toHaveValue("sign-in");
  await expect(section.locator("#credential-entra-origin")).toHaveValue(origin);
  await expect(section.locator("#credential-entra-name")).toHaveValue("microsoft");
  await expect(section.locator("tbody tr")).toHaveCount(2);
  await expect(section.locator("tbody tr td:nth-child(2)")).toHaveText(["Key", "Sign-in · Google"]);
  const search = section.getByRole("searchbox", { name: "Find by name" });
  await search.fill("GoOgLe");
  await search.press("Enter");
  await expect(section.locator("tbody tr")).toHaveCount(1);
  await expect(section.locator("[data-credential-name]")).toHaveAttribute("data-credential-name", "fixture-google");
  await search.fill("");
  await search.press("Enter");
  await expect(section.locator("tbody tr")).toHaveCount(2);
  await section.screenshot({ path: testInfo.outputPath("signin.png") });
  await expect(section.locator("summary")).toHaveCount(0); // every setting is on the page, none folded
  await expect(section.locator("#credential-client-id")).toBeVisible();
  await section.screenshot({ path: testInfo.outputPath("signin-advanced.png") });
  await section.locator('[data-action="credential-entra-add"]').click();
  await expect.poll(() => requests).toEqual([{ action: "sign_in", name: "microsoft", origin, tenant: "", client_id: "", scopes: "" }]);
  await section.locator('[data-action="credential-open-add"]').click();
  await expect(section.locator("#credential-kind option")).toHaveText(["Choose…", "Sign in with an account (Microsoft, Google)", "Paste a key from a website"]);
  for (const kind of ["key"]) {
    await section.locator("#credential-kind").selectOption(kind);
    await expect(section.locator('input[type="password"]')).toHaveCount(1);
    await expect(section.locator("#credential-scheme option")).toHaveText(["Standard (Bearer)", "Username and password", "Custom header"]);
    await expect(section.locator("#credential-origin")).toHaveAttribute("placeholder", "https://api.github.com");
    await section.screenshot({ path: testInfo.outputPath(`${kind}.png`) });
  }
  await expect(section.locator('[data-credential-name="fixture-key"]')).toContainText("Used by: fixture-tickets");
  await expect(section.locator('[data-credential-name="fixture-google"]')).not.toContainText("Used by");
  await page.locator('[data-action="connector-edit"]').click();
  await expect(page.locator("#connector-kind option")).toHaveText(["Connector (MCP)", "Web API"]);
  await page.locator("#connector-headers").scrollIntoViewIfNeeded();
  await page.screenshot({ path: testInfo.outputPath("connector.png") });
  await page.locator('[data-action="connector-cancel"]').click();
  for (const width of [304, 1280, 1920]) {
    await page.setViewportSize({ width, height: width === 304 ? 254 : width === 1280 ? 860 : 1080 });
    for (const zoom of [1, 2]) {
      await page.evaluate(value => { document.body.style.zoom = value; document.documentElement.style.setProperty("--chat-size", value === 2 ? "32px" : "12px"); }, zoom);
      expect(await section.evaluate(node => node.scrollWidth <= node.clientWidth + 1)).toBe(true);
      if (width === 304) await section.locator("tbody tr").first().scrollIntoViewIfNeeded();
      await page.screenshot({ path: testInfo.outputPath(`credentials-${width}-${zoom}.png`) });
    }
  }
  await fixture.context.close();
});

test("a refused built-in token shows the service sign-in row 2zl", async ({ browser }, testInfo) => {
  const origin = "https://graph.microsoft.com:443";
  for (const width of [304, 1280, 1920]) {
    const fixture = await thinkingFixture(browser, width);
    const { page } = fixture;
    const event = { type: "credential.needed", data: { kind: "microsoft", origin, name: "microsoft", service_sign_in: true } };
    await fixture.emit([{ type: "notice", key: "service-sign-in", run_id: "run", event }], false, { run: { status: "paused", run_id: "run" }, activity: { stage: "wait_user", stage_state: "enter" } });
    const sentence = page.getByText("Microsoft Graph needs its own sign-in", { exact: true });
    await expect(sentence).toHaveCount(1);
    await expect(sentence).toBeVisible();
    expect(await sentence.evaluate(node => node.scrollWidth <= node.clientWidth + 1)).toBe(true);
    const row = page.getByRole("button", { name: "Open sign-ins" });
    await expect(row).toHaveCount(1);
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#chat-log"))).toEqual([]);
    await page.screenshot({ path: testInfo.outputPath(`service-sign-in-${width}.png`) });
    await row.click();
    await expect(page.locator("#credential-entra-origin")).toHaveValue(origin);
    await fixture.context.close();
  }
});

test("769 a filed row opens the entire original result", async ({ browser }, testInfo) => {
  const content = JSON.stringify({ assets: Array.from({ length: 1400 }, (_, i) => ({ name: "asset-" + i, bytes: 200 + i })) }, null, 2);
  const args = { command: "inventory --json" };
  const f = await thinkingFixture(browser, 1280, path => path.endsWith("/tool-result") ? { content, args } : {});
  try {
    await f.emit([{ type: "tool", key: "inventory", callID: "inventory", run_id: "run", name: "shell", args, detail_deferred: true,
      result: { ok: true, ms: 120, filed: true } }, fixtureThought]);
    await f.page.locator(".chat-work-summary-toggle").click();
    const row = f.page.locator(".tool-tick");
    await expect(row).toContainText("filed");
    await row.click();
    await expect(f.page.locator("pre.tool-detail")).toContainText("asset-1399");
    expect(await f.page.locator("pre.tool-detail").evaluate((el, body) => el.textContent.includes(body), content)).toBe(true);
    await row.scrollIntoViewIfNeeded();
    expect(await row.evaluate(el => el.scrollWidth <= el.clientWidth + 1 && el.getBoundingClientRect().right <= innerWidth)).toBe(true);
    await f.page.screenshot({ path: testInfo.outputPath("filed.png") });
  } finally { await f.context.close(); }
});

test("an opened work row stays in place while the live line scrolls with chat 2zg", async ({ browser }, testInfo) => {
  const fixture = await thinkingFixture(browser);
  const { page } = fixture;
  const tool = (index) => ({ type: "tool", key: `step-${index}`, run_id: "run", name: "read_file", args: { path: `fixture-${index}.txt` }, content: "Fixture result", result: { ok: true, ms: 20 } });
  const history = Array.from({ length: 20 }, (_, index) => ({ type: "user", key: `previous-${index}`, text: `Earlier fixture question ${index}` }));
  await fixture.emit([...history, tool(0), fixtureThought]);
  const head = page.locator(".chat-work-summary-toggle");
  await head.click();
  await page.locator(".tool-tick").first().click();
  const row = page.locator(".tool-tick").first();
  const offset = () => row.evaluate((node) => node.getBoundingClientRect().y);
  const before = await offset();
  const items = [tool(0)];
  for (let i = 1; i <= 10; i++) {
    items.push(tool(i));
    await fixture.emit([...history, ...items, fixtureThought]);
  }
  await expect(row).toHaveAttribute("aria-expanded", "true");
  const movement = Math.abs(await offset() - before);
  const status = page.locator(".chat-work-summary");
  const position = await status.evaluate((node) => getComputedStyle(node).position);
  await page.screenshot({ path: testInfo.outputPath("open-while-running.png") });
  await page.locator("#chat-log").evaluate(node => { node.scrollTop = 0; });
  expect.soft(movement).toBeLessThanOrEqual(1);
  expect.soft(position).toBe("static");
  expect(await status.evaluate(node => node.getBoundingClientRect().bottom <= node.closest(".chat-work-fold").querySelector(".chat-work-rows").getBoundingClientRect().top + 1)).toBe(true);
  await fixture.context.close();
});

test("refused picture notice stays visible outside folded work", async ({browser}, testInfo) => {
  const notice = "fixture can't see pictures here. It got the text found in image.png.";
  for (const width of [304, 768, 1280]) {
    const fixture = await thinkingFixture(browser, width);
    const { page } = fixture;
    try {
      await fixture.emit([
        { ...fixtureThought, done: true },
        { type: "notice", key: "picture", run_id: "run", event: { type: "model.retry", data: { reason: "attachment_as_text", kind: "image", notice } } },
        { type: "agent", key: "complete", run_id: "run", text: "The screenshot text says April.", done: true },
      ], true);
      const line = page.getByText(notice, { exact: true });
      await expect(line).toHaveCount(1);
      await expect(line).toBeVisible();
      expect(await line.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
      await line.scrollIntoViewIfNeeded();
      await expect(line).toBeInViewport();
      await page.screenshot({ path: testInfo.outputPath(`picture-${width}.png`) });
    } finally {
      await fixture.context.close();
    }
  }
});

test("work rows stay flat and readable at the required scales 2zg", async ({ browser }, testInfo) => {
  test.setTimeout(45000);
  const makeTool = (name, args, ok = true) => ({ type: "tool", key: name, run_id: "run", name, args, content: "Fixture result", result: { ok, ms: 20, ...(name === "shell" ? { harness_note: "Fixture path was checked." } : {}) } });
  const notice = (type, data) => ({ type: "notice", key: type, run_id: "run", event: { type, data } });
  const rows = [
    { ...fixtureThought, done: true },
    makeTool("shell", { command: `Get-Content ${"long-fixture-name-".repeat(8)}.txt` }),
    makeTool("call_service", { service: "fixture", method: "GET", path: "status" }, false),
    makeTool("delegate", { task: "Inspect the fixture" }),
    makeTool("run_script", { script: "fixture" }),
    makeTool("todo", { items: [{ status: "done", text: "Read the fixture" }] }),
    notice("compaction", { kind: "summary", before: 10000, after: 7000 }),
    notice("memory.noted", { scope: "chat" }),
    notice("model.retry", { reason: "announced_action" }),
    notice("run.queued", { behind: "Fixture model" }),
    notice("run.aborted", { reason: "aborted_mid_tool", turn: 2 }),
    notice("project.instructions_loaded", { path: "instructions.md" }),
    notice("shell.grant", { scope: "run" }),
    notice("file.grant_lapsed", { scope: "run" }),
    { type: "agent", key: "complete", run_id: "run", text: "The fixture is complete.", done: true },
    notice("run.stopped", { reason: "done", time: { total_ms: 14000 } }),
  ];
  const geometry = [];
  for (const width of [304, 1280, 1920]) {
    const fixture = await thinkingFixture(browser, width);
    const { page } = fixture;
    await fixture.emit(rows, true);
    // a compaction or a stop ends a fold, so the rows after each stand in a fold of their own
    const folds = page.locator(".chat-work-summary-toggle");
    for (let index = 0; index < await folds.count(); index++) if (await folds.nth(index).getAttribute("aria-expanded") !== "true") await folds.nth(index).click();
    const work = page.locator(".chat-work-row:visible");
    await expect(work.filter({ hasText: /failed/i })).toHaveCount(1);
    await expect(work.first()).toBeVisible();
    for (const [zoom, size] of [[0.8, 12], [1, 12], [1.5, 12], [2, 32]]) {
      await page.evaluate(({ zoom, size }) => { document.body.style.zoom = zoom; document.documentElement.style.setProperty("--chat-size", `${size}px`); }, { zoom, size });
      const measured = await work.evaluateAll(nodes => nodes.map(node => {
        const rect = node.getBoundingClientRect(), css = getComputedStyle(node), phrase = node.querySelector(".chat-work-phrase"), words = getComputedStyle(phrase);
        return { text: phrase.textContent, height: rect.height, top: rect.top, bottom: rect.bottom, right: rect.right, line: parseFloat(css.lineHeight), background: css.backgroundColor, border: css.borderTopWidth, dots: words.textOverflow, wrap: words.whiteSpace };
      }));
      expect(measured.length).toBeGreaterThanOrEqual(12);
      const outside = measured.filter((row, i) => row.background !== "rgba(0, 0, 0, 0)" || row.border !== "0px" || row.dots !== "ellipsis" || row.right > width + 1 || (i && row.top < measured[i - 1].bottom - 1));
      expect(outside, `${width}px at ${zoom * 100}%`).toEqual([]);
      geometry.push({ width, zoom, size, rows: measured });
      if (width === 304) await work.first().scrollIntoViewIfNeeded();
      else await page.locator("#chat-log").evaluate(log => { log.scrollTop = 0; });
      await page.mouse.move(0, 0);
      await page.screenshot({ path: testInfo.outputPath(`rows-${width}-${zoom}.png`) });
    }
    await fixture.context.close();
  }
  await writeFile(testInfo.outputPath("row-geometry.json"), JSON.stringify(geometry, null, 2));
  const fixture = await thinkingFixture(browser);
  await fixture.emit([fixtureThought]);
  const status = fixture.page.locator(".chat-work-summary");
  await expect(status.locator(".chat-live-robot")).toHaveAttribute("data-doing", "thinking");
  await expect(status.locator(".chat-work-status")).toHaveCSS("animation-name", "chat-line-sweep");
  await fixture.page.screenshot({ path: testInfo.outputPath("thinking.png") });
  for (const [pose, activity] of [["tool", { active_tool: "read_file", tool_target: "fixture.txt" }], ["compacting", { stage: "compact", stage_state: "enter" }]]) {
    await fixture.emit([fixtureThought], false, { activity: { started_at: Date.now() - 5000, ...activity } });
    await expect(status.locator(".chat-live-robot")).toHaveAttribute("data-doing", pose);
    await fixture.page.screenshot({ path: testInfo.outputPath(`${pose}.png`) });
  }
  await fixture.emit([fixtureThought], false, { run: { status: "queued", run_id: "run" } });
  await expect(status).toContainText("waiting for a model slot");
  await fixture.page.screenshot({ path: testInfo.outputPath("queued.png") });
  await fixture.page.emulateMedia({ reducedMotion: "reduce" });
  await expect(status.locator(".chat-work-status")).toHaveCSS("animation-name", "none");
  await fixture.page.screenshot({ path: testInfo.outputPath("reduced-motion.png") });
  await fixture.context.close();
});

test("3bk actual chat displays one working line and a head per helper",async({browser},testInfo)=>{
  const helpers=[{id:"a",status:"running",task:"Map the journal reader"},{id:"b",status:"running",task:"Check the model response"}];
  for(const width of [304,1280,1920]) {
    const fixture=await thinkingFixture(browser,width);
    const status=fixture.page.locator(".chat-work-summary");
    for(const count of [0,1,2,1,0]) {
      await fixture.emit([fixtureThought],false,{activity:{started_at:Date.now()-5000,stage:"compact",stage_state:"enter",helpers:helpers.slice(0,count)}});
      const heads=status.locator(".chat-helper-heads .agent-robot");
      await expect(heads).toHaveCount(count);
      await expect(status.locator(".chat-work-status")).toHaveText("compacting — fitting context to the model window");
      await expect(status.locator(".chat-work-status")).toHaveCSS("white-space","nowrap");
      if(count) await expect(heads.first()).toHaveAttribute("title",helpers[0].task);
      expect(await status.evaluate(node=>{
        const text=node.querySelector(".chat-work-status").getBoundingClientRect();
        const total=node.querySelector(".chat-work-live-totals").getBoundingClientRect();
        return total.right<=innerWidth+1 && text.right<=total.left+1 && Math.abs(total.top-text.top)<2;
      })).toBe(true);
      await fixture.page.screenshot({path:testInfo.outputPath(`helpers-${width}-${count}.png`)});
    }
    await fixture.emit([fixtureThought],false,{activity:{started_at:Date.now()-5000,active_tool:"delegate",helpers}});
    await expect(status.locator(".chat-work-status")).toHaveText("waiting for helpers");
    await fixture.context.close();
  }
});

test("3bm skip permission lines remain visible during a run",async({browser},testInfo)=>{
  const f=await thinkingFixture(browser);
  const allowed=(call_id,what)=>({type:"notice",key:call_id,run_id:"run",event:{type:"approval.decided",data:{call_id,decision:"session",auto_allowed:true,what}}});
  await f.emit([allowed("first","outside folder"),allowed("second","stored login Fixture"),fixtureThought],false,{permissions:"skip"});
  await expect(f.page.locator(".chat-auto-allowed")).toHaveText(["⚡ allowed for this chat: outside folder","⚡ allowed for this chat: stored login Fixture"]);
  await expect(f.page.locator(".chat-work-summary .agent-robot")).toBeVisible();
  await expect(f.page.locator(".chat-permission-choice")).toHaveText("Permissions · Skip");
  expect(auditLayoutSnapshot(await f.page.evaluate(collectLayoutSnapshot,"#chat-log"))).toEqual([]);
  await f.page.screenshot({path:testInfo.outputPath("3bm-working-skip.png")});
  await f.context.close();
});

test("3cf a Skip chat keeps ordinary eyes and lamp in every robot",async({browser})=>{
  const folder="logs/evidence/rel-1.62.635";await mkdir(folder,{recursive:true});
  const ask=await thinkingFixture(browser);
  await ask.emit([fixtureThought],false,{permissions:"ask"});
  const inputStyle=page=>page.locator(".chat-input-wrap").evaluate(node=>{
    const style=getComputedStyle(node);
    return [style.border,style.outline,style.boxShadow,style.getPropertyValue("--raised-edge")];
  });
  const appearance=page=>page.locator(".agent-robot").evaluateAll(nodes=>nodes.map(node=>{
    for (const animation of node.getAnimations({subtree:true})) { animation.pause(); animation.currentTime=0; }
    return [node.dataset.robotPlace,node.className,node.innerHTML,getComputedStyle(node.querySelector(".agent-robot-eyes")).display,getComputedStyle(node.querySelector(".agent-robot-lamp")).fill];
  }));
  const ordinary=await inputStyle(ask.page);
  const normalRobots=await appearance(ask.page);
  const asking=await ask.page.locator("#chat-log").evaluate(node=>getComputedStyle(node).boxShadow);
  await ask.context.close();
  const f=await thinkingFixture(browser);
  await f.emit([fixtureThought],false,{permissions:"skip"});
  await expect(f.page.locator(".chat-list-title")).toHaveCount(1);
  await expect(f.page.locator(".chat-list-title .agent-robot")).toHaveCount(0);
  const plain=await f.page.locator("#chat-log").evaluate(node=>getComputedStyle(node).boxShadow);
  expect(plain).toBe(asking);
  expect(await inputStyle(f.page)).toEqual(ordinary);
  const robots=f.page.locator(".chat-work-summary .agent-robot, .chat-permission-choice .agent-robot");
  expect(await robots.count()).toBeGreaterThanOrEqual(2);
  await expect(robots.locator(".agent-robot-lenses, linearGradient")).toHaveCount(0);
  for (const robot of await robots.all()) await expect(robot.locator(".agent-robot-eyes")).toBeVisible();
  expect(await appearance(f.page)).toEqual(normalRobots);
  await expect(f.page.locator(".chat-access-skip b")).toHaveCSS("color","rgb(242, 178, 51)");
  await f.page.screenshot({path:`${folder}/skip-chat-1280.png`});
  await f.page.locator(".chat-list-panel").screenshot({path:`${folder}/skip-chat-list.png`});
  await f.page.locator(".chat-permission-choice").screenshot({path:`${folder}/skip-bottom-bar.png`});
  // the chat's own robot, zoomed, at the furthest frame of each eye movement
  const robot=f.page.locator(".chat-work-summary .agent-robot").first();
  for(const [doing,name,fraction] of [["","agent-robot-glance",.54],["reading","agent-robot-read",.82],["reading","agent-robot-read",0],["thinking","agent-robot-think",1]]){
    await robot.evaluate((node,[doing,name,fraction])=>{
      if(doing) node.dataset.doing=doing; else delete node.dataset.doing;
      node.style.width=node.style.height="160px";
      for(const animation of node.getAnimations({subtree:true})){
        animation.pause();
        const duration=animation.effect.getTiming().duration;
        animation.currentTime=animation.animationName===name?Math.min(duration*fraction,duration-1):0;
      }
    },[doing,name,fraction]);
    await robot.screenshot({path:`${folder}/skip-robot-${doing||"glance"}-${Math.round(fraction*100)}.png`});
  }
  await f.context.close();
  const c=await thinkingFixture(browser);
  await c.emit([fixtureThought],false,{permissions:"contained"});
  await expect(c.page.locator(".chat-list-title .permission-contained")).toBeVisible();
  expect(await c.page.locator("#chat-log").evaluate(node=>getComputedStyle(node).boxShadow)).not.toBe(plain);
  await c.page.screenshot({path:`${folder}/contained-chat-1280.png`});
  await c.context.close();
});

test("the continued turn sentence is visible 2vt", async ({ page }) => {
  await mkdir("logs/evidence/rel-1.62.136/captures", { recursive:true }); await page.route("http://continued.test/**", (route) => new URL(route.request().url()).pathname === "/" ? route.fulfill({ contentType:"text/html; charset=utf-8", body:`<style>${tokensCSS}${chatCSS}body{background:var(--well);color:var(--ink);padding:24px}</style><button class="chat-step-summary"><span id="sentence"></span><span class="chat-step-caret">›</span></button><script type="module">import {responseSummary,responseSummarySentence} from '/js/chat-response-groups.js';sentence.textContent=responseSummarySentence(responseSummary([{type:'notice',event:{type:'model.retry',data:{reason:'announced_action'}}}]));</script>` }) : route.fulfill({ path:webRoot + new URL(route.request().url()).pathname.slice(1) }));
  await page.goto("http://continued.test/"); await expect(page.locator("#sentence")).toHaveText("Continued once");
  for (const width of [304,1280,1920]) { await page.setViewportSize({width,height:254}); expect(await page.locator(".chat-step-summary").evaluate((node) => node.scrollWidth <= node.clientWidth && node.getBoundingClientRect().right <= innerWidth)).toBe(true); await page.screenshot({path:`logs/evidence/rel-1.62.136/captures/continued-once-${width}.png`}); }
});

test("2w0 reply headings tables and rules render in the real bubble", async ({ page }) => {
  const reply = "## Summary\n\n**Ready** for review.\n\n## Evidence\n\n| Item | Owner | State | Count | Note |\n| :--- | :--- | :---: | ---: | --- |\n| A very long value that must wrap inside the bubble rather than widen it | agent | `ready` | 12 | compact |\n\n## Checks\n\n- headings\n- table\n\n---\n\n## Result\n\nDone.";
  await page.route("http://markdown-2w0.test/**", (route) => new URL(route.request().url()).pathname === "/" ? route.fulfill({ contentType:"text/html; charset=utf-8", body:`<!doctype html><style>:root{--bezel:#0D1014;--well:#080A0D;--ink:#E8EEF4;--mute:#707D8B;--line:rgba(112,125,139,.28);--sans:sans-serif;--mono:monospace;--chat-size:12px}${tokensCSS}${chatCSS}</style><main class="chat-page"><section id="bubble" class="chat-entry chat-agent chat-response"><div class="chat-content chat-response-content"><div class="chat-response-answer" id="answer"></div></div></section></main><script type="module">import {renderMarkdown} from '/js/markdown.js';renderMarkdown(answer,${JSON.stringify(reply)});</script>` }) : route.fulfill({ path:webRoot + new URL(route.request().url()).pathname.slice(1) }));
  await page.goto("http://markdown-2w0.test/");
  await expect(page.locator(".chat-markdown-heading")).toHaveText(["Summary", "Evidence", "Checks", "Result"]);
  await expect(page.locator(".chat-markdown-table")).toHaveCount(1);
  await expect(page.locator(".chat-markdown-table code")).toHaveText("ready");
  await expect(page.locator(".chat-response-answer hr")).toHaveCount(1);
  await mkdir("logs/evidence/rel-1.62.143/captures", { recursive:true });
  for (const width of [1280, 1920, 304]) {
    await page.setViewportSize({ width, height: 760 });
    const measured = await page.locator("#bubble").evaluate((bubble) => ({ bubble: bubble.scrollWidth <= bubble.clientWidth, answer: bubble.querySelector(".chat-response-answer").scrollWidth <= bubble.querySelector(".chat-response-answer").clientWidth, table: bubble.querySelector(".chat-markdown-table-wrap").getBoundingClientRect().right <= bubble.getBoundingClientRect().right + 1 }));
    expect(measured).toEqual({ bubble:true, answer:true, table:true });
    await page.screenshot({ path:`logs/evidence/rel-1.62.143/captures/markdown-${width}.png`, fullPage:true });
  }
});

test("attachment page progress and remove remain visible on the bubble", async ({ page }) => {
  expect(chatJS).toContain("page ${upload.page} of ${upload.total}");
  expect(chatJS).toContain('/api/attachments/stop');
  await page.setViewportSize({ width: 320, height: 180 });
  await page.setContent(`<!doctype html><style>:root{--ink:#D8DDE3;--well:#15181C;--trace:#F2B233;--alarm:#E4624F;--sans:sans-serif}${chatCSS}</style>
    <div class="chat-pending-attachments"><span class="chat-pending-file attachment-bubble chat-bubble"><span class="attachment-bubble-type">PDF</span><span class="attachment-bubble-words"><span>phone-scan.pdf</span><span>page 10 of 60</span></span><button class="attachment-bubble-remove" aria-label="Remove phone-scan.pdf">×</button></span></div>`);
  await expect(page.getByText("page 10 of 60")).toBeVisible();
  await expect(page.getByRole("button", { name: "Remove phone-scan.pdf" })).toBeVisible();
  const shot = await page.screenshot();
  expect(shot.length, "the off-screen attachment bubble screenshot is empty").toBeGreaterThan(0);
  expect(await page.locator(".chat-pending-file").evaluate((node) => node.getBoundingClientRect().right <= innerWidth)).toBe(true);
});

test("2u1 real chat bubbles preview remove stop and send only what remains", async ({ browser }) => {
  const png = await readFile(new URL("../../web/assets/plan-mark.png", import.meta.url));
  const id = "chat-2u1", uploads = [
    { path: "attachments/named.png", bytes: png.length, sha256: "1".repeat(64), kind: "image", sidecar: "attachments/named.png.ocr.txt", note: "full image reading note" },
    { path: "attachments/pasted-attachment.png", bytes: png.length, sha256: "2".repeat(64), kind: "image", sidecar: "attachments/pasted-attachment.png.ocr.txt", note: "full pasted image reading note" },
    { path: "attachments/unreadable.bin", bytes: 3, sha256: "3".repeat(64), kind: "binary", note: "binary — this connection cannot read it" },
  ];
  const state = { sessions: { [id]: { schema_version:1, cursor:{generation:"2u1.jsonl",offset:1}, complete:true, id, label:"Attachment proof", agent_id:"agent_b", role:"b", created_at:"2026-10-12T00:00:00Z", run:{status:"idle"}, tools:[], messages:[], budget:{}, activity:{completed_stages:[]}, timeline:[], runnable:true, closed:false, chat:[{ type:"user", key:"message:sent", text:"Sent picture", attachments:[{ path:"attachments/sent.png", bytes:png.length, sha256:"4".repeat(64), kind:"image" }] }] } }, connections:[{ id:"local", reads_images:false, capabilities:{} }], config:{ agents:[{name:"agent_b",b:"fixture"}], connections:[] }, flow:{stages:[],edges:[]}, tools:[], plans:[], profiles:{active:"",names:[]}, build:{} };
  state.sessions[id].connection_id = "local";
  const context = await browser.newContext({ viewport:{width:1280,height:860} });
  await context.addInitScript(({ state, id }) => {
    sessionStorage.setItem("agentb.selection", JSON.stringify({agent_id:"agent_b",session_id:id,surface:{kind:"chat",key:id}}));
    Object.defineProperty(globalThis.crypto,"randomUUID",{value:()=>"00000000-0000-4000-8000-000000000001"});
    class Events { constructor(){this.listeners=new Map();globalThis.__fixtureEvents=this;setTimeout(()=>this.emit("snapshot",{type:"snapshot",data:state}))} addEventListener(type,fn){this.listeners.set(type,[...(this.listeners.get(type)||[]),fn])} emit(type,value){const event={data:JSON.stringify(value)};for(const fn of this.listeners.get(type)||[])fn(event);if(type==="message")this.onmessage?.(event)} close(){} }
    globalThis.EventSource=Events;
  }, { state, id });
  const page = await context.newPage(); let uploadIndex = 0, stopPDF, sentBody, opened = false;
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url()), path = url.pathname;
    if (path === "/chat") return route.fulfill({contentType:"text/html",body:indexHTML});
    if (path.startsWith("/api/files/")) return route.fulfill({contentType:"image/png",body:png});
    if (path === "/api/open-file") { opened = true; return route.fulfill({contentType:"application/json",body:"{}"}); }
    if (path === "/api/message") { sentBody = route.request().postDataJSON(); return route.fulfill({contentType:"application/json",body:"{}"}); }
    if (path === "/api/attachments/stop") { stopPDF?.(); return route.fulfill({contentType:"application/json",body:"{}"}); }
    if (path === "/api/attachments" && route.request().method() === "POST") {
      const index = uploadIndex++;
      if (index < uploads.length) return route.fulfill({contentType:"application/json",body:JSON.stringify(uploads[index])});
      const raw = route.request().postDataBuffer().toString("latin1"), uploadID = /name="upload_id"\r?\n\r?\n([^\r\n]+)/.exec(raw)?.[1];
      if (!uploadID) throw new Error("fixture could not read the PDF upload id");
      await page.evaluate(({id,uploadID}) => globalThis.__fixtureEvents.emit("message",{type:"attachment.ocr_progress",session_id:id,data:{session_id:id,upload_id:uploadID,page:3,total:12}}), {id,uploadID});
      await new Promise((resolve) => { stopPDF = resolve; });
      return route.fulfill({status:499,contentType:"application/json",body:'{"error":"stopped"}'});
    }
    if (path.startsWith("/api/")) return route.fulfill({contentType:"application/json",body:"{}"});
    return route.fulfill({path:webRoot + path.replace(/^\/static\//,"")});
  });
  await page.goto(`http://bubble-2u1.test/chat?setup=skip&session=${id}`, {waitUntil:"domcontentloaded"});
  await expect(page.getByText("Sent picture")).toBeVisible();
  await page.locator('.chat-user .attachment-bubble-name').click(); expect(opened).toBe(true);
  // item 36f: a file arrives by being dropped on the page
  const drop = (name, type, bytes) => page.evaluate(({ name, type, bytes }) => { const transfer=new DataTransfer(); transfer.items.add(new File([new Uint8Array(bytes)],name,{type})); document.body.dispatchEvent(new DragEvent("drop",{bubbles:true,cancelable:true,dataTransfer:transfer})); }, { name, type, bytes:[...bytes] });
  await drop("named.png","image/png",png); await expect(page.getByText("named.png")).toBeVisible();
  await page.evaluate((bytes) => { const file=new File([new Uint8Array(bytes)],"",{type:"image/png"}), transfer=new DataTransfer();transfer.items.add(file);document.body.dispatchEvent(new DragEvent("drop",{bubbles:true,dataTransfer:transfer})); }, [...png]);
  await expect(page.getByText(/Pasted image · \d+ × \d+/)).toBeVisible();
  await drop("unreadable.bin","application/octet-stream",Buffer.from("bad")); await expect(page.locator("#chat-attachments").getByText("this model cannot read it")).toBeVisible();
  await drop("pages.pdf","application/pdf",Buffer.from("%PDF")); await expect(page.getByText("page 3 of 12")).toBeVisible();
  const styles = await page.evaluate(() => [document.querySelector('.chat-user > .chat-content'),document.querySelector('#chat-attachments .attachment-bubble'),document.querySelector('.chat-user .attachment-bubble')].map((node)=>{const s=getComputedStyle(node);return {border:s.border,top:s.borderTopLeftRadius,shadow:s.boxShadow,bottomRight:s.borderBottomRightRadius}}));
  expect(styles.map(({border,top,shadow})=>({border,top,shadow}))).toEqual([0,1,2].map(()=>({border:styles[0].border,top:styles[0].top,shadow:styles[0].shadow}))); expect(styles[0].bottomRight).toBe("3px");
  const forbidden = await page.locator("body").innerText(); expect(forbidden).not.toMatch(/OCR|untrusted|layout|extract|\b\d+ bytes\b/i);
  await mkdir("logs/evidence/rel-1.62.90/captures",{recursive:true});
  for (const [width,height] of [[1280,860],[1920,1080]]) { await page.setViewportSize({width,height}); await page.screenshot({path:`logs/evidence/rel-1.62.90/captures/bubbles-${width}x${height}.png`,fullPage:true}); }
  await page.getByRole("button",{name:"Remove named.png"}).click(); await expect(page.getByText("named.png")).toHaveCount(0); await expect(page.locator("#chat-attachments .attachment-bubble")).toHaveCount(3);
  await page.getByRole("button",{name:"Remove pages.pdf"}).click(); await expect(page.locator("#chat-attachments .attachment-bubble")).toHaveCount(2);
  await page.fill("#chat-task","Send the rest"); await page.locator("#chat-send").click(); await expect.poll(()=>sentBody).not.toBeUndefined();
  expect(sentBody.attachments.map((item)=>item.path)).toEqual(["attachments/pasted-attachment.png","attachments/unreadable.bin"]);
  await context.close();
});

// The standing UI contract, in the operator's words: "nothing scrolls inside
// something that already scrolls — the chat transcript scrolls because it must, and
// a top-level settings page scrolls when its content genuinely needs it, but no
// panel, list or fold inside them gets its own scrollbar."
//
// Item 2l7 (f) asks for exactly this assertion over the Activity page, which is the
// adopted #activity-panel inside the Settings sheet.
function activityMarkup() {
  const start = indexHTML.indexOf('<div id="activity-panel"');
  // The end is the NEXT thing in the holder, whatever it is. Item 2no put the Plan's
  // own markup after this panel, and a slice that ran to the end of the document
  // dragged the Plan's textarea in and reported it as an Activity offender.
  const boundaries = ['<div id="retired-activity-panel"', '<!-- Item 2no', '<div id="plan-panel"', '<div id="dissolved-sources"']
    .map((marker) => indexHTML.indexOf(marker, start))
    .filter((index) => index > start);
  const end = boundaries.length ? Math.min(...boundaries) : indexHTML.indexOf("</div>\n</body>", start);
  return indexHTML.slice(start, end > start ? end : indexHTML.length);
}

for (const width of [1280, 760]) {
  test(`nothing inside the Activity page scrolls independently at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.setContent(`<!doctype html><html><head><style>
      :root { --bezel:#2A2E35; --well:#15181C; --ink:#D8DDE3; --mute:#7D8794; --trace:#F2B233; --alarm:#E4624F;
        --accent-plan:#5AC8FA; --sans:sans-serif; --mono:monospace;
        --s1:4px; --s2:8px; --s3:12px; --s4:16px; --s6:24px; --s8:32px; --app-header-height:32px; --agent-tab-width:118px; --etch-fade:.165; }
      ${appCSS}
    </style></head><body>
      <div id="settings-page" class="settings-page">
        <div class="settings-layout"><div class="settings-content">${activityMarkup()}</div></div>
      </div>
    </body></html>`);

    const offenders = await page.evaluate(() => {
      const page = document.querySelector(".settings-content");
      const scrolls = (node) => {
        const style = getComputedStyle(node);
        return ["overflow", "overflow-y"].some((property) => ["auto", "scroll"].includes(style.getPropertyValue(property)));
      };
      return [...page.querySelectorAll("*")].filter(scrolls).map((node) => {
        const id = node.id ? `#${node.id}` : "";
        return `${node.tagName.toLowerCase()}${id}.${[...node.classList].join(".")}`;
      });
    });
    expect(offenders, "these elements inside the Activity page scroll on their own").toEqual([]);
  });
}

// Controls are the sheet's normal size; nothing oversized. The row actions 2l5 adds
// are the smallest controls on the sheet and must not exceed a normal row's height.
test("the connection row actions are the sheet's normal control size", async ({ page }) => {
  await page.setContent(`<!doctype html><html><head><style>
    :root { --bezel:#2A2E35; --well:#15181C; --ink:#D8DDE3; --mute:#7D8794; --alarm:#E4624F; --mono:monospace; --s1:4px; --s2:8px; }
    ${appCSS}
  </style></head><body>
    <div class="connection-row"><span class="connection-actions">
      <button class="row-action">s</button>
      <button class="row-action test">test</button>
      <button class="row-action">d</button>
      <button class="row-action">x</button>
    </span></div>
  </body></html>`);
  const sizes = await page.$$eval(".row-action", (nodes) => nodes.map((node) => {
    const box = node.getBoundingClientRect();
    return { width: box.width, height: box.height };
  }));
  expect(sizes).toHaveLength(4);
  for (const size of sizes) {
    expect(size.height, "a row action is taller than a settings row").toBeLessThanOrEqual(24);
    expect(size.height).toBeGreaterThan(0);
    expect(size.width).toBeGreaterThan(0);
  }
});

// Item 2ld. The operator, 2026-09-26: "can we make it where if you grab this
// little part at the top of the chat window in between where you type and it
// displays that you can resize the chat input? and remove the [expand control]".
// Item 2oc: the input row goes all the way to zero while the strip stays as the
// reversible handle, and zero is remembered just like every other height.
test("the composer collapses to zero, opens from the same handle, and a saved zero reopens at the standard height", async ({ page }) => {
  const chatCSS = await readFile(new URL("../../web/css/chat.css", import.meta.url), "utf8");
  const body = `<!doctype html><html><head><style>
    :root { --bezel:#2A2E35; --well:#15181C; --ink:#D8DDE3; --mute:#7D8794; --mono:monospace; }
    body { margin:0 } #wrap { height:600px; display:grid; grid-template-rows: 1fr auto }
    #chat-log { overflow-y:auto } ${chatCSS}
  </style></head><body><div id="wrap">
    <main id="chat-log"><p>transcript</p></main>
    <footer id="chat-composer" class="chat-composer">
      <div id="chat-resize-handle" class="chat-resize-handle" role="separator" title="Drag to resize the message box"></div>
      <div class="chat-composer-row"><div class="chat-input-wrap"><textarea id="chat-input"></textarea><span class="chat-input-actions"><button id="chat-send" class="composer-control">send</button></span></div></div>
    </footer>
  </div>
  <script type="module">
    import { installComposerResize, COMPOSER_MIN } from "/js/composer-resize.js";
    window.COMPOSER_MIN = COMPOSER_MIN;
    installComposerResize({ handle: document.getElementById("chat-resize-handle"), composer: document.getElementById("chat-composer"), input: document.getElementById("chat-input"), log: document.getElementById("chat-log") });
  </script></body></html>`;
  await page.route("**/*", (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/composer.html") return route.fulfill({ contentType: "text/html", body });
    return route.fulfill({ path: webRoot + path.replace(/^\//, "") });
  });
  await page.goto("http://composer.test/composer.html");
  await page.fill("#chat-input", "still here");

  const floor = await page.evaluate(() => window.COMPOSER_MIN);
  expect(floor, "the floor is a true zero").toBe(0);

  // Drag far past the bottom of the window: the clamp, not the pointer, decides.
  const strip = await page.locator("#chat-resize-handle").boundingBox();
  await page.mouse.move(strip.x + 40, strip.y + strip.height / 2);
  await page.mouse.down();
  await page.mouse.move(strip.x + 40, strip.y + strip.height / 2 + 900, { steps: 8 });
  await page.mouse.up();

  const applied = await page.evaluate(() => Number.parseFloat(document.getElementById("chat-composer").style.getPropertyValue("--composer-height")));
  expect(applied, "the composer did not reach its zero floor").toBe(floor);
  // The row and its controls are truly gone, while the typed value is retained.
  await expect(page.locator("#chat-input")).toHaveValue("still here");
  expect((await page.locator("#chat-input").boundingBox()).height).toBe(0);
  expect((await page.locator(".chat-composer-row").boundingBox()).height, "the controls still occupied a row").toBe(0);
  const collapsed = await page.locator("#chat-composer").boundingBox();
  const collapsedStrip = await page.locator("#chat-resize-handle").boundingBox();
  expect(collapsed.y + collapsed.height, "space remained below the handle").toBe(collapsedStrip.y + collapsedStrip.height);
  // The handle is still findable: the strip is still there and still the target.
  const smallest = await page.locator("#chat-resize-handle").boundingBox();
  expect(smallest.height, "the handle disappeared at the smallest size").toBe(4);

  // Item 343 check 6: a saved zero is not restored on the next load — the
  // composer opens at its standard height, so the input is never lost.
  await page.reload();
  expect(await page.evaluate(() => document.getElementById("chat-composer").style.getPropertyValue("--composer-height")), "a saved zero was restored after reload").toBe("");
  expect((await page.locator("#chat-input").boundingBox()).height, "the input is hidden after reload").toBeGreaterThan(0);

  // And it comes back: the drag is reversible from the floor.
  const restoredStrip = await page.locator("#chat-resize-handle").boundingBox();
  await page.mouse.move(restoredStrip.x + 40, restoredStrip.y + restoredStrip.height / 2);
  await page.mouse.down();
  await page.mouse.move(restoredStrip.x + 40, restoredStrip.y + restoredStrip.height / 2 - 100, { steps: 6 });
  await page.mouse.up();
  const back = await page.evaluate(() => Number.parseFloat(document.getElementById("chat-composer").style.getPropertyValue("--composer-height")));
  expect(back, "the composer could not be dragged back up from the floor").toBeGreaterThan(floor);
  await page.fill("#chat-input", "usable again");
  await expect(page.locator("#chat-input")).toHaveValue("usable again");
});

test("dragging the strip resizes the composer, keeps what is typed, and persists", async ({ page }) => {
  const chatCSS = await readFile(new URL("../../web/css/chat.css", import.meta.url), "utf8");
  const body = `<!doctype html><html><head><style>
    :root { --bezel:#2A2E35; --well:#15181C; --ink:#D8DDE3; --mute:#7D8794; --mono:monospace; }
    body { margin:0 } #wrap { height:600px; display:grid; grid-template-rows: 1fr auto }
    #chat-log { overflow-y:auto } ${chatCSS}
  </style></head><body><div id="wrap">
    <main id="chat-log"><p>transcript</p></main>
    <footer id="chat-composer" class="chat-composer">
      <div id="chat-resize-handle" class="chat-resize-handle" role="separator" title="Drag to resize the message box"></div>
      <div class="chat-composer-row"><div class="chat-input-wrap"><textarea id="chat-input"></textarea></div></div>
    </footer>
  </div>
  <script type="module">
    import { installComposerResize } from "/js/composer-resize.js";
    installComposerResize({ handle: document.getElementById("chat-resize-handle"), composer: document.getElementById("chat-composer"), input: document.getElementById("chat-input"), log: document.getElementById("chat-log") });
  </script></body></html>`;
  await page.route("**/*", (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/composer.html") return route.fulfill({ contentType: "text/html", body });
    return route.fulfill({ path: webRoot + path.replace(/^\//, "") });
  });
  await page.goto("http://composer.test/composer.html");

  await page.fill("#chat-input", "a message I am still writing");
  const strip = await page.locator("#chat-resize-handle").boundingBox();
  const before = (await page.locator("#chat-input").boundingBox()).height;

  // Drag the strip UP: the message box grows.
  await page.mouse.move(strip.x + 40, strip.y + strip.height / 2);
  await page.mouse.down();
  await page.mouse.move(strip.x + 40, strip.y + strip.height / 2 - 120, { steps: 6 });
  await page.mouse.up();
  const taller = (await page.locator("#chat-input").boundingBox()).height;
  expect(taller, "dragging up did not make the composer taller").toBeGreaterThan(before + 60);

  // And back DOWN.
  const strip2 = await page.locator("#chat-resize-handle").boundingBox();
  await page.mouse.move(strip2.x + 40, strip2.y + strip2.height / 2);
  await page.mouse.down();
  await page.mouse.move(strip2.x + 40, strip2.y + strip2.height / 2 + 90, { steps: 6 });
  await page.mouse.up();
  const shorter = (await page.locator("#chat-input").boundingBox()).height;
  expect(shorter, "dragging down did not make the composer shorter").toBeLessThan(taller);

  // (e): nothing typed is lost, and the transcript was never scrolled.
  await expect(page.locator("#chat-input")).toHaveValue("a message I am still writing");
  expect(await page.evaluate(() => document.getElementById("chat-log").scrollTop)).toBe(0);

  // (c): the height is remembered for this surface.
  const [remembered, applied] = await page.evaluate(() => [
    localStorage.getItem("agentb.composer-height"),
    document.getElementById("chat-composer").style.getPropertyValue("--composer-height"),
  ]);
  expect(Number(remembered)).toBeGreaterThan(0);
  // What was remembered is the height that was applied; the rendered textarea is
  // that plus its own padding.
  expect(Number(remembered)).toBe(Number.parseFloat(applied));
  expect(shorter).toBeGreaterThanOrEqual(Number(remembered));
});

test("composer controls stay inside at every four pixels and live status stays in the transcript", async ({ page }) => {
  const [tokensCSS, chatCSS] = await Promise.all([
    readFile(new URL("../../web/css/tokens.css", import.meta.url), "utf8"),
    readFile(new URL("../../web/css/chat.css", import.meta.url), "utf8"),
  ]);
  const body = `<!doctype html><html><head><style>${tokensCSS}${chatCSS}
    body{margin:0}.chat-page{height:600px}.chat-log{display:block}.chat-entry{height:52px}
  </style></head><body class="chat-page"><header class="app-shell"></header><div class="chat-budget"></div>
    <main id="chat-log" class="chat-log">${"<div class=\"chat-entry\">entry</div>".repeat(30)}<div id="chat-status-line" class="chat-live-status"><span>reading settings.js · 12s</span></div></main>
    <footer id="chat-composer" class="chat-composer"><div class="chat-resize-handle"></div><div class="chat-composer-row"><div class="chat-input-wrap"><div class="chat-pending-attachments"></div><textarea id="chat-input">${"word ".repeat(40)}</textarea><span class="chat-input-actions"><span class="chat-submit-actions"><button class="composer-control">s</button></span></span></div></div></footer>
    <script type="module">import { composerLayoutForHeight } from "/js/composer-resize.js";window.composerLayoutForHeight=composerLayoutForHeight;</script>
  </body></html>`;
  await page.route("**/*", (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/composer-fold.html") return route.fulfill({ contentType: "text/html", body });
    return route.fulfill({ path: webRoot + path.replace(/^\//, "") });
  });
  await page.goto("http://composer.test/composer-fold.html");
  await page.waitForFunction(() => typeof window.composerLayoutForHeight === "function");
  for (let height = 180; height >= 0; height -= 4) {
    const measured = await page.evaluate((value) => {
      const composer = document.getElementById("chat-composer");
      composer.style.setProperty("--composer-height", `${value}px`);
      composer.dataset.composerLayout = window.composerLayoutForHeight(value);
      const wrap = document.querySelector(".chat-input-wrap").getBoundingClientRect();
      const actions = document.querySelector(".chat-input-actions");
      return { layout:composer.dataset.composerLayout, wrap, display:getComputedStyle(actions).display, direction:getComputedStyle(actions).flexDirection, buttons:[...actions.querySelectorAll("button")].map((button) => button.getBoundingClientRect()) };
    }, height);
    if (measured.layout === "shut") expect(measured.display, `buttons at ${height}px`).toBe("none");
    else {
      expect(measured.direction, `fold at ${height}px`).toBe(measured.layout === "row" ? "row" : "column");
      for (const button of measured.buttons) {
        expect(button.left, `left at ${height}px`).toBeGreaterThanOrEqual(measured.wrap.left - .1);
        expect(button.right, `right at ${height}px`).toBeLessThanOrEqual(measured.wrap.right + .1);
        expect(button.top, `top at ${height}px`).toBeGreaterThanOrEqual(measured.wrap.top - .1);
        expect(button.bottom, `bottom at ${height}px`).toBeLessThanOrEqual(measured.wrap.bottom + .1);
      }
    }
  }
  const padding = await page.evaluate(() => {
    const composer = document.getElementById("chat-composer");
    composer.style.setProperty("--composer-height", "44px");
    composer.dataset.composerLayout = window.composerLayoutForHeight(44);
    // item 36f: Send alone; the text keeps clear of what the actions occupy from the right edge
    const wrap = document.querySelector(".chat-input-wrap").getBoundingClientRect(), actions = document.querySelector(".chat-input-actions").getBoundingClientRect();
    const field = document.getElementById("chat-input");
    const textRight = field.getBoundingClientRect().right - parseFloat(getComputedStyle(field).paddingRight);
    return { padding: wrap.right - textRight, occupied: wrap.right - actions.left };
  });
  expect(padding.padding, "a long line can run beneath row controls").toBeGreaterThanOrEqual(padding.occupied);
  expect(padding.padding, "the text takes the width the removed controls gave up").toBeLessThan(90);
  const sticky = await page.evaluate(() => {
    const log = document.getElementById("chat-log");
    log.scrollTop = log.scrollHeight;
    log.scrollTop = Math.max(0, log.scrollTop - 2000);
    const outer = log.getBoundingClientRect(), status = document.getElementById("chat-status-line").getBoundingClientRect();
    return { outer, status, last:log.lastElementChild.id };
  });
  expect(sticky.last).toBe("chat-status-line");
  expect(sticky.status.top).toBeGreaterThanOrEqual(sticky.outer.bottom);
  await page.locator("#chat-log").evaluate((log) => { log.scrollTop = log.scrollHeight; });
  expect(await page.locator("#chat-status-line").evaluate((node) => node.getBoundingClientRect().bottom <= node.parentElement.getBoundingClientRect().bottom)).toBe(true);
});

test("every chat chip holds its text across the layout scale matrix", async ({ page }) => {
  const tokensCSS = await readFile(new URL("../../web/css/tokens.css", import.meta.url), "utf8");
  await mkdir("logs/evidence/rel-1.62.91/captures", { recursive:true });
  for (const { textSize, displayScale } of chatScaleMatrix) {
    await page.setViewportSize({ width: 1280, height: 1800 });
    await page.setContent(`<style>${tokensCSS}${chatCSS}body{margin:0}.chat-page{--chat-size:${textSize}px;display:block;height:auto;overflow:visible}.fixture{width:360px;padding:12px;transform:scale(${displayScale / 100});transform-origin:top left;display:grid;grid-template-columns:minmax(0,1fr);gap:calc(var(--ct)/2)}.file-chips{margin:0}</style><div class="chat-page"><main class="fixture">
      <button data-chip class="chat-work-summary">worked · 1m 24s</button>
      <div class="chat-narration-line"><button data-chip class="chat-step-summary">call_service · calendar</button></div>
      <button data-chip class="thinking-line"><span class="thought-glyph"><svg viewBox="0 0 11 9"></svg></span>thought for 12s</button>
      <div class="file-chips" data-wrap><span data-chip class="file-chip"><span class="file-chip-name">report-long-name.pdf</span><span class="file-chip-size">42 KB</span></span><span data-chip class="file-chip"><span class="file-chip-name">notes.txt</span></span></div>
      <button data-chip class="tool-tick"><span>read_file</span><span class="tool-key">a-long-file-name.txt</span><span>done</span></button>
      <div data-chip class="attachment-bubble chat-bubble"><span class="attachment-bubble-type">PDF</span><span class="attachment-bubble-words"><span class="attachment-bubble-name">manual.pdf</span><span class="attachment-bubble-state">ready</span></span><button class="attachment-bubble-remove">×</button></div>
      <div data-chip class="chat-live-status">reading settings.js · 12s</div>
      <div data-chip class="chat-content chat-bubble">make the text larger</div>
    </main></div>`);
    const result = await page.evaluate(() => {
      const root = document.querySelector(".fixture").getBoundingClientRect();
      const chips = [...document.querySelectorAll("[data-chip]")];
      const boxes = chips.map((node) => { const style=getComputedStyle(node); return { name:node.className, box:node.getBoundingClientRect(), whole:node.scrollWidth <= node.clientWidth + 1 && node.scrollHeight <= node.clientHeight + 1, size:[node.clientWidth,node.clientHeight,node.scrollWidth,node.scrollHeight], widths:[style.width,style.minWidth,style.maxWidth,style.whiteSpace] }; });
      const overlaps = [];
      for (let left = 0; left < boxes.length; left++) for (let right = left + 1; right < boxes.length; right++) {
        const a = boxes[left].box, b = boxes[right].box;
        if (Math.min(a.right,b.right)-Math.max(a.left,b.left)>1 && Math.min(a.bottom,b.bottom)-Math.max(a.top,b.top)>1 && !chips[left].contains(chips[right]) && !chips[right].contains(chips[left])) overlaps.push([boxes[left].name,boxes[right].name]);
      }
      const wrap = document.querySelector("[data-wrap]");
      return { root, boxes, overlaps, wrapWhole:wrap.scrollWidth <= wrap.clientWidth + 1 };
    });
    expect(result.boxes.filter(({ whole }) => !whole), `${textSize}px at ${displayScale}% clipped text`).toEqual([]);
    expect(result.overlaps, `${textSize}px at ${displayScale}% overlapped`).toEqual([]);
    expect(result.wrapWhole, `${textSize}px at ${displayScale}% did not wrap`).toBe(true);
    expect(result.boxes.filter(({ box }) => box.left < result.root.left - 2 || box.right > result.root.right + 2), `${textSize}px/${displayScale}% outside chat`).toEqual([]);
    if (displayScale === 100 || textSize === 12) await page.screenshot({ path:`logs/evidence/rel-1.62.91/captures/after-${textSize}px-${displayScale}.png`, animations:"disabled" });
  }
});

test("thinking and tool chips fit their words while open bodies keep the fold width 2v3", async ({ page }) => { await mkdir("logs/evidence/rel-1.62.116/captures", { recursive:true }); await page.setViewportSize({ width:1280, height:860 });
  const fixture = `<style>${tokensCSS}${chatCSS}body{margin:0;background:var(--well)}.chat-page{--chat-size:12px;display:block;width:100%;height:auto;padding:24px}.proof{display:grid;gap:8px;width:min(900px,100%)}.proof-fold{display:grid;min-width:0}.proof-body{min-height:40px}</style><main class="chat-page"><section class="proof"><div class="proof-fold"><button class="thinking-line"><span class="thought-glyph">◇</span>thinking · ~770 tokens · 26.2 s</button><div class="thinking-body proof-body" hidden>Reasoning stays the width of its fold.</div></div><div class="proof-fold"><button class="tool-tick"><span class="tool-name">remember</span><span class="tool-key">On long research/creative answers, wants concise conclusions</span><span class="tool-state">ok</span><span class="tool-ms">35 ms</span></button><div class="tool-detail proof-body" hidden>Tool detail stays the width of its fold.</div></div><div class="proof-fold"><button class="thinking-line"><span class="thought-glyph">◇</span>thinking · 94 tokens</button></div><div class="proof-fold"><button class="tool-tick long-tool"><span class="tool-name">read_file</span><span class="tool-key">a deliberately long target whose middle must be cut with an ellipsis before this chip could ever span the transcript width</span><span class="tool-state">ok</span><span class="tool-ms">8 ms</span></button></div><div class="proof-fold"><button class="chat-step-summary"><span class="chat-step-sentence">3 tool calls</span></button></div><div class="proof-fold"><button class="chat-tool-group-head">read 3 files</button></div></section></main>`;
  await page.setContent(fixture);
  const measured = await page.evaluate(() => { const box = (selector) => document.querySelector(selector).getBoundingClientRect(), tool = document.querySelector(".tool-tick"), key = tool.querySelector(".tool-key"), state = tool.querySelector(".tool-state"), longKey = document.querySelector(".long-tool .tool-key"); return { fold:box(".proof-fold"), thinking:box(".thinking-line"), tool:box(".tool-tick"), keyStateGap:box(".tool-state").left-box(".tool-key").right, longEllipsis:longKey.scrollWidth>longKey.clientWidth, heads:[box(".chat-step-summary").width,box(".chat-tool-group-head").width] }; });
  console.log(`2v3 fitted tool chip at 1280px: ${Math.round(measured.tool.width)}px`);
  expect(measured.thinking.width).toBeLessThan(measured.fold.width); expect(measured.tool.width).toBeLessThan(measured.fold.width); expect(measured.keyStateGap).toBeLessThanOrEqual(8); expect(measured.longEllipsis).toBe(true); expect(measured.heads.every((width) => width < measured.fold.width)).toBe(true);
  await page.screenshot({ path:"logs/evidence/rel-1.62.116/captures/chips-1280.png", animations:"disabled" }); await page.locator(".proof-body").evaluateAll((nodes) => nodes.forEach((node) => { node.hidden=false; })); const open = await page.evaluate(() => ({ body:document.querySelector(".tool-detail").getBoundingClientRect().width, chip:document.querySelector(".tool-tick").getBoundingClientRect().width })); expect(open.body).toBeGreaterThan(open.chip); await page.screenshot({ path:"logs/evidence/rel-1.62.116/captures/chips-open-1280.png", animations:"disabled" });
  await page.setViewportSize({ width:304, height:860 }); await page.setContent(fixture);
  const narrow = await page.locator(".tool-tick").first().evaluate((node) => ({ height:node.getBoundingClientRect().height, line:Number.parseFloat(getComputedStyle(node).lineHeight), whole:node.scrollWidth <= node.clientWidth + 1 }));
  expect(narrow.height).toBeGreaterThan(narrow.line); expect(narrow.whole).toBe(true); await page.locator(".long-tool").evaluate((node) => { node.style.display="none"; });
  await page.screenshot({ path:"logs/evidence/rel-1.62.116/captures/chips-304.png", animations:"disabled" });
});

test("shared raised look and composer states match the approved page", async ({ page }) => {
  const tokensCSS = await readFile(new URL("../../web/css/tokens.css", import.meta.url), "utf8");
  await mkdir("logs/evidence/rel-1.62.91/captures", { recursive:true });
  await page.setContent(`<style>${tokensCSS}${appCSS}${chatCSS}
    body{overflow:auto}.look-page{--ct:12px;--lead:20px;--lead-tight:16px;min-height:100vh;padding:24px;background:var(--well);font:12px/20px var(--sans)}.look-grid{display:grid;grid-template-columns:minmax(0,1fr) minmax(320px,42%);gap:24px}.look-stack{display:grid;align-content:start;gap:12px}.look-row{display:flex;align-items:flex-start;gap:10px;flex-wrap:wrap}.capture-menu{position:static}.capture-settings{position:static;transform:none;width:100%;height:320px;display:grid}.capture-composer{padding:0}.capture-composer .chat-input-wrap{height:112px}.capture-composer.short .chat-input-wrap{height:44px}.capture-composer .chat-input-actions{display:flex}.capture-composer.short .chat-input-actions{flex-direction:row}.capture-shut{height:4px}.capture-shut .chat-input-actions,.capture-shut textarea{display:none}.capture-shut .chat-resize-handle{display:block}.capture-table{border-collapse:collapse}.capture-table td{padding:4px 8px;border-bottom:1px solid var(--mute)}
  </style><main class="look-page"><div class="look-grid"><section class="look-stack">
    <div class="chat-content chat-bubble">make the settings window use the available space</div>
    <button class="chat-work-summary">worked · 1m 24s</button><div class="chat-narration-line"><button class="chat-step-summary">call_service · calendar</button></div><button class="thinking-line">thought for 12s</button>
    <div class="file-chips"><span class="file-chip"><span class="file-chip-name">report.pdf</span><span class="file-chip-size">42 KB</span></span></div>
    <div class="command-card"><span>Approval needed</span><span>shell · outside folder</span><div class="approval-actions"><button>Allow once</button><button>Deny</button></div></div>
    <div class="chat-live-status">reading settings.js · 12s</div>
    <div class="tool-tick"><span>read_file</span><span>fixture.txt</span><span>done</span></div><table class="capture-table"><tbody><tr><td>field</td><td>value</td></tr></tbody></table><button id="plain-control">Plain button</button>
    <div class="shell-menu capture-menu"><button>Settings</button></div>
  </section><section class="look-stack"><div class="settings-page capture-settings"><header class="settings-head">Settings</header><div class="settings-content">Connections</div></div>
    <div class="chat-composer capture-composer"><div class="chat-input-wrap"><textarea>tall message box</textarea><span class="chat-input-actions"><button>a</button><button>m</button><button>s</button></span></div></div>
    <div class="chat-composer capture-composer short"><div class="chat-input-wrap"><textarea>short message box</textarea><span class="chat-input-actions"><button>a</button><button>m</button><button>s</button></span></div></div>
    <div class="capture-shut"><div class="chat-resize-handle"></div></div>
  </section></div></main>`);
  const measured = await page.evaluate(() => {
    const style = (selector) => { const value=getComputedStyle(document.querySelector(selector)); return [value.backgroundColor,value.borderTopColor,value.borderTopWidth,value.borderRadius,value.boxShadow]; };
    return { bubble:style(".chat-bubble"), chip:style(".file-chip"), menu:style(".shell-menu"), card:style(".command-card"), settings:style(".settings-page"), composer:style(".chat-input-wrap"), status:style(".chat-live-status"), tool:style(".tool-tick"), table:style("table"), button:style("#plain-control") };
  });
  for (const name of ["chip","menu","card","settings","composer"]) expect(measured[name], name).toEqual(measured.bubble);
  for (const name of ["tool","table","button","status"]) expect(measured[name], `${name} acquired the raised look`).not.toEqual(measured.bubble);
  for (const viewport of [{width:1280,height:860},{width:1920,height:1080}]) { await page.setViewportSize(viewport); await page.screenshot({ path:`logs/evidence/rel-1.62.91/captures/raised-composer-${viewport.width}.png`, animations:"disabled" }); }
});

// Item 2ps / I12: retained history must not make the first usable browser frame
// grow with what is stored. This runs the real document and modules in headless
// Edge; only the server-authored event stream is replaced with a deterministic
// snapshot so the two retained-size arms differ in no other way.
test("first usable frame does not grow with retained chat history", async ({ browser }) => {
  test.setTimeout(180_000);
  const fixture = (chats, entries) => {
    const sessions = {};
    for (let chat = 0; chat < chats; chat++) {
      const id = `chat-${chat}`;
      const retained = chat === 0 ? entries : 0;
      const visible = Math.min(50, retained);
      const start = retained - visible;
      const timeline = Array.from({ length: visible }, (_, index) => ({ type: "tool.result", session_id: id, run_id: "run", data: { call_id: start + index, result: "fixture" } }));
      const transcript = Array.from({ length: visible }, (_, index) => ({ type: (start + index) % 2 ? "agent" : "user", key: `entry:${start + index}`, text: "fixture", done: true }));
      sessions[id] = { schema_version: 1, cursor: { generation: `${id}.jsonl`, offset: entries + 1 }, complete: true, id, label: id,
        role: "b", created_at: "2026-10-01T00:00:00Z", run: { status: "idle" }, tools: [], messages: [], budget: {}, activity: { completed_stages: [] },
        timeline, chat: transcript, history_start: start, history_end: retained, history_total: retained, runnable: true, closed: false };
    }
    return { sessions, connections: [], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [] }, flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "", names: [] }, build: {} };
  };
  const measure = async (state) => {
    const context = await browser.newContext({ viewport: { width: 1250, height: 975 } });
    await context.addInitScript(({ snapshot }) => {
      sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "chat-0", surface: { kind: "chat", key: "chat-0" } }));
      class FixtureEvents {
        constructor() {
          this.listeners = new Map();
          setTimeout(() => {
            this.onopen?.();
            const event = { data: JSON.stringify({ type: "snapshot", data: snapshot }) };
            for (const listener of this.listeners.get("snapshot") || []) listener(event);
          });
        }
        addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); }
        close() {}
      }
      globalThis.EventSource = FixtureEvents;
    }, { snapshot: state });
    const page = await context.newPage();
    await page.route("**/*", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
      if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" });
      const relative = url.pathname.replace(/^\/static\//, "");
      return route.fulfill({ path: webRoot + relative });
    });
    await page.goto("http://first-frame.test/chat?setup=skip&session=chat-0", { waitUntil: "domcontentloaded" });
    await page.waitForFunction(() => {
      const input = document.querySelector("#chat-task");
      return input && !input.disabled;
    });
    const elapsed = await page.evaluate(() => performance.now());
    await context.close();
    return elapsed;
  };
  const median = (values) => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)];
  const smallState = fixture(1, 0);
  const largeState = fixture(30, 3000);
  const small = [], large = [];
  for (let index = 0; index < 5; index++) {
    small.push(await measure(smallState));
    console.log(`2ps empty sample ${index + 1}=${small.at(-1).toFixed(1)}ms`);
    large.push(await measure(largeState));
    console.log(`2ps large sample ${index + 1}=${large.at(-1).toFixed(1)}ms`);
  }
  const smallMedian = median(small), largeMedian = median(large);
  console.log(`2ps first usable frame empty=${smallMedian.toFixed(1)}ms large=${largeMedian.toFixed(1)}ms ratio=${(largeMedian / smallMedian).toFixed(2)}x`);
  expect(largeMedian, `empty=${smallMedian.toFixed(1)}ms large=${largeMedian.toFixed(1)}ms`).toBeLessThanOrEqual(2 * smallMedian);
});

test("a restored long chat keeps its words and scroll position 2t3", async ({ browser }) => {
  const id = "chat-restored-2t3", notice = "Agent changed from fixture-one to fixture-two.";
  const chat = Array.from({ length: 120 }, (_, index) => ({ type: "user", key: `message:${index}`, text: `retained line ${index} ${"content ".repeat(8)}` }));
  chat.splice(20, 0, { type: "notice", key: "event:words-top", text: notice });
  chat.push({ type: "user", key: "message:steps", text: "Inspect the retained steps." },
    { type: "tool", key: "tool:one", name: "read_file", args: { path: "C:\\synthetic\\one.txt" }, result: { ok: true, ms: 1 }, content: "one" },
    { type: "notice", key: "event:words-group", text: notice },
    { type: "tool", key: "tool:two", name: "read_file", args: { path: "C:\\synthetic\\two.txt" }, result: { ok: true, ms: 1 }, content: "two" },
    { type: "user", key: "message:malformed", text: "Inspect a malformed record." }, { type: "notice", key: "event:malformed" });
  const session = { schema_version: 1, cursor: { generation: `${id}.jsonl`, offset: 300 }, complete: true, id, label: "Restored fixture",
    agent_id: "agent_b", role: "b", created_at: "2026-10-09T00:00:00Z", run: { status: "idle" }, tools: [], messages: [], budget: {},
    activity: { completed_stages: [] }, timeline: [], chat, history_start: 100, history_end: 224, history_total: 224, runnable: true, closed: false };
  const snapshot = { sessions: { [id]: session }, connections: [], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [] },
    flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "", names: [] }, build: {} };
  const context = await browser.newContext({ viewport: { width: 900, height: 520 } });
  await context.addInitScript(({ snapshot, id }) => {
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: id, surface: { kind: "chat", key: id } }));
    class FixtureEvents { constructor() { this.listeners = new Map(); globalThis.restoredEvents = this; setTimeout(() => this.emit("snapshot", { type: "snapshot", data: snapshot })); }
      addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); }
      emit(type, value) { for (const listener of this.listeners.get(type) || []) listener({ data: JSON.stringify(value) }); } close() {} }
    globalThis.EventSource = FixtureEvents;
  }, { snapshot, id });
  const page = await context.newPage();
  await page.route("**/*", async (route) => { const url = new URL(route.request().url());
    if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
    if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" });
    return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") }); });
  await page.goto(`http://restored-2t3.test/chat?setup=skip&session=${id}`, { waitUntil: "domcontentloaded" });
  const log = page.locator("#chat-log"); await expect(log).toContainText("retained line 119");
  await page.getByRole("button", { name: "File", exact: true }).click(); await page.getByRole("menuitem", { name: "Settings…", exact: true }).click();
  await page.getByTitle("Close").click();
  const measurements = await log.evaluate((node) => ({ scrollHeight: node.scrollHeight, clientHeight: node.clientHeight, start: node.scrollTop }));
  await log.hover(); await page.mouse.wheel(0, -500); await page.waitForTimeout(50);
  measurements.wheel = await log.evaluate((node) => node.scrollTop);
  await log.evaluate((node) => { node.scrollTop = Math.floor(node.scrollHeight / 2); node.dispatchEvent(new Event("scroll")); });
  measurements.scrollbar = await log.evaluate((node) => node.scrollTop);
  await log.focus(); await page.keyboard.press("PageUp"); await page.waitForTimeout(150); measurements.keyUp = await log.evaluate((node) => node.scrollTop);
  await page.keyboard.press("PageDown"); await page.waitForTimeout(150); measurements.keyDown = await log.evaluate((node) => node.scrollTop);
  const held = measurements.scrollbar;
  await page.evaluate(({ snapshot }) => { for (let pass = 0; pass < 10; pass++) globalThis.restoredEvents.emit("snapshot", { type: "snapshot", data: structuredClone(snapshot) }); }, { snapshot });
  await page.waitForTimeout(100); measurements.afterRenders = await log.evaluate((node) => node.scrollTop);
  console.log("2t3 restored scroll", JSON.stringify(measurements));
  expect(measurements.scrollHeight).toBeGreaterThan(measurements.clientHeight);
  expect(measurements.wheel).toBeLessThan(measurements.start); expect(measurements.keyUp).toBeLessThan(measurements.scrollbar); expect(measurements.keyDown).toBeGreaterThan(measurements.keyUp);
  expect(Math.abs(measurements.afterRenders - held)).toBeLessThanOrEqual(1);
  const fold = page.locator(".chat-work-summary-toggle:visible").first(); await fold.click();
  await expect(page.getByText(notice, { exact: true })).toHaveCount(2);
  await expect(page.locator(".chat-notice-row").getByText(notice, { exact: true })).toHaveCount(1);
  await expect(page.locator(".chat-work-rows").getByText(notice, { exact: true })).toHaveCount(1);
  await expect(page.locator(".chat-render-failure")).toHaveText("notice event:malformed could not render · notice event is missing or is not an object");
  const copied = await log.evaluate((node) => { const selection = getSelection(), range = document.createRange(), data = new DataTransfer(); range.selectNodeContents(node); selection.removeAllRanges(); selection.addRange(range); document.dispatchEvent(new ClipboardEvent("copy", { clipboardData: data, bubbles: true, cancelable: true })); selection.removeAllRanges(); return data.getData("text/plain"); });
  expect(copied.match(new RegExp(notice.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), "g"))).toHaveLength(2);
  await page.getByText(notice, { exact: true }).last().scrollIntoViewIfNeeded();
  await page.screenshot({ path: "test-results/2t3-agent-change-notice.png" });
  await context.close();
});

test("a model or agent change is a rule across the transcript 3cv", async ({ browser }) => {
  const id = "chat-switched-3cv", rows = [["switched:1", "Model · qwen3-coder → gpt-oss-120b"], ["switched:2", "Agent · Coder → Research"]];
  const chat = [{ type: "user", key: "message:1", text: "Inspect the fixture." },
    { type: "tool", key: "tool:one", name: "read_file", args: { path: "C:\\synthetic\\one.txt" }, result: { ok: true, ms: 1 }, content: "one" },
    { type: "agent", key: "turn:r1:1", text: "The fixture is in order.", done: true },
    { type: "notice", key: rows[0][0], text: rows[0][1] }, { type: "user", key: "message:2", text: "Look once more." },
    { type: "agent", key: "turn:r2:1", text: "Nothing changed.", done: true }, { type: "notice", key: rows[1][0], text: rows[1][1] },
    { type: "notice", key: "event:9", text: "An ordinary notice." }];
  const session = { schema_version: 1, cursor: { generation: `${id}.jsonl`, offset: 9 }, complete: true, id, label: "Model change",
    agent_id: "agent_b", role: "b", created_at: "2026-10-09T00:00:00Z", run: { status: "idle" }, tools: [], messages: [], budget: {},
    activity: { completed_stages: [] }, timeline: [], chat, history_start: 0, history_end: 8, history_total: 8, runnable: true, closed: false };
  const snapshot = { sessions: { [id]: session }, connections: [], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [] },
    flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "", names: [] }, build: {} };
  for (const [width, height] of [[1920, 1040], [390, 844]]) {
    const context = await browser.newContext({ viewport: { width, height } });
    await context.addInitScript(({ snapshot, id }) => {
      sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: id, surface: { kind: "chat", key: id } }));
      globalThis.EventSource = class { constructor() { this.l = {}; setTimeout(() => this.l.snapshot?.({ data: JSON.stringify({ type: "snapshot", data: snapshot }) })); }
        addEventListener(type, listener) { this.l[type] = listener; } close() {} };
    }, { snapshot, id });
    const page = await context.newPage();
    await page.route("**/*", async (route) => { const url = new URL(route.request().url());
      if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
      if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" });
      return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") }); });
    await page.goto(`http://switched-3cv.test/chat?setup=skip&session=${id}`, { waitUntil: "domcontentloaded" });
    for (const [key, text] of rows) {
      const line = page.locator(`[data-entry-key="${key}"] .chat-switched`);
      await expect(line).toHaveText(text); await expect(line).toBeVisible();
      const got = await line.evaluate((node) => { const column = node.closest(".chat-notice-row"), style = getComputedStyle(node), box = node.getBoundingClientRect();
        const range = document.createRange(); range.selectNodeContents(node); const words = range.getBoundingClientRect();
        return { wide: box.width / column.clientWidth, left: words.left - box.left, right: box.right - words.right,
          upper: style.textTransform, color: style.color, cut: node.scrollWidth > node.clientWidth + 1, rule: getComputedStyle(node, "::before").height }; });
      console.log("3cv", width, key, JSON.stringify(got));
      expect(got.upper).toBe("uppercase"); expect(got.color).toBe("rgb(232, 238, 244)"); expect(got.rule).toBe("1px"); expect(got.cut).toBe(false);
      expect(Math.abs(got.left - got.right)).toBeLessThanOrEqual(2); expect(got.left).toBeGreaterThan(8); expect(got.wide).toBeGreaterThan(0.95);
    }
    await expect(page.locator('[data-entry-key="event:9"] .chat-switched')).toHaveCount(0);
    await page.screenshot({ path: `test-results/3cv-${width}.png` });
    await context.close();
  }
});

test("fresh context leaves every transcript entry visible and says how much and why", async ({ browser }) => {
  const id = "chat-fresh";
  const snapshot = {
    sessions: { [id]: { schema_version: 1, cursor: { generation: `${id}.jsonl`, offset: 4 }, complete: true, id, label: "long chat",
      role: "b", created_at: "2026-10-05T00:00:00Z", run: { status: "idle" }, tools: [], messages: [], budget: {}, activity: { completed_stages: [] },
      timeline: [], chat: [
        { type: "user", key: "message:u1", text: "FIRST VISIBLE TURN" },
        { type: "agent", key: "turn:r1:1", text: "SECOND VISIBLE TURN", done: true },
        { type: "notice", key: "event:3", run_id: "r1", event: { seq: 3, type: "compaction", session_id: id, run_id: "r1", data: { kind: "fresh", trigger: "summary_pct", before: 1000, after: 100 } } },
        ...Array.from({length:18},(_,index)=>({type:index%2?"agent":"user",key:`space-a:${index}`,text:`visible retained row ${index} ${"work ".repeat(12)}`,done:true})),
        { type: "notice", key: "event:22", run_id: "r2", event: { seq: 22, type: "compaction", session_id: id, run_id: "r2", data: { kind: "fresh", trigger: "summary_pct", fallback_reason: "error", before: 1100, after: 120 } } },
        ...Array.from({length:18},(_,index)=>({type:index%2?"agent":"user",key:`space-b:${index}`,text:`visible later row ${index} ${"work ".repeat(12)}`,done:true})),
        { type: "notice", key: "event:39", run_id: "r3", event: { seq: 39, type: "compaction", session_id: id, run_id: "r3", data: { kind: "prune", trigger: "summary_pct", before: 1200, after: 400, pruned_results: 7, pruned_tokens: 800 } } },
        { type: "notice", key: "event:40", run_id: "r3", event: { seq: 40, type: "compaction", session_id: id, run_id: "r3", data: { kind: "prune+fresh", trigger: "summary_pct", before: 1300, after: 150, pruned_results: 3, pruned_tokens: 500 } } },
        { type: "notice", key: "event:40.5", run_id: "r3", event: { seq: 40.5, type: "cycle.detected", session_id: id, run_id: "r3", data: { stage: "steer", name: "list_dir", line: "list_dir on …/stand-in/chats/chat has given the same result 3 times; say what you need from the user, or finish." } } },
        { type: "notice", key: "event:41", run_id: "r3", event: { seq: 41, type: "run.stopped", session_id: id, run_id: "r3", data: { reason: "context_exhausted", detail: "newest result is 17000 tokens and does not fit the 16000-token window" } } },
      ], runnable: true, closed: false } },
    connections: [], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [] }, flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "", names: [] }, build: {},
  };
  for (const width of [304, 1280]) {
    const context = await browser.newContext({ viewport: { width, height: width === 1280 ? 860 : 700 } });
    await context.addInitScript(({ snapshot, id }) => {
      sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: id, surface: { kind: "chat", key: id } }));
      localStorage.setItem("agentb.chat-list", JSON.stringify({ width: 240, hidden: true }));
      class FixtureEvents {
        constructor() { this.listeners = new Map(); setTimeout(() => { this.onopen?.(); this.emit("snapshot", { type: "snapshot", data: snapshot }); }); }
        addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); }
        emit(type, value) { for (const listener of this.listeners.get(type) || []) listener({ data: JSON.stringify(value) }); }
        close() {}
      }
      globalThis.EventSource = FixtureEvents;
    }, { snapshot, id });
    const page = await context.newPage();
    await page.route("**/*", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
      if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" });
      return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") });
    });
    await page.goto(`http://fresh-context.test/chat?setup=skip&session=${id}`, { waitUntil: "domcontentloaded" });
    const log = page.locator("#chat-log");
    await expect(log).toContainText("FIRST VISIBLE TURN");
    await expect(log).toContainText("SECOND VISIBLE TURN");
    const line = "fresh context · 1000 → 100 tokens · window full · earlier turns searchable";
    const fallback = "fresh context · summary failed · 1100 → 120 tokens · earlier turns searchable";
    const stopped = "This chat is too long for the model, even after compacting.";
    const pruned = "compacted · 1200 → 400 tokens · 7 results, 800 tokens removed";
    const prunedFresh = "fresh context · 1300 → 150 tokens · 3 results, 500 tokens removed · window full · earlier turns searchable";
    await expect(log).toContainText(line);
    await expect(log).toContainText(fallback);
    await expect(log).toContainText(pruned);
    await expect(log).toContainText(prunedFresh);
    for (const fold of await page.locator(".chat-work-summary-toggle:visible").all()) if (await fold.getAttribute("aria-expanded") !== "true") await fold.click();
    await expect(log).toContainText("list_dir on …/stand-in/chats/chat has given the same result 3 times; say what you need from the user, or finish.");
    for (const fold of await page.locator(".chat-work-summary-toggle:visible").all()) {
      if (await fold.getAttribute("aria-expanded") !== "true") await fold.click();
    }
    await expect(log).toContainText(stopped);
    await expect(log).not.toContainText("Fresh-context hand-off:");
    await log.locator("details").filter({ hasText: line }).locator(":scope > summary").click();
    const notice = log.getByText(line, { exact: true });
    await expect(notice).toBeVisible();
    expect(await notice.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    await page.screenshot({ path: `test-results/2sz-fresh-${width}.png`, fullPage: true });
    if (width === 1280) {
      await mkdir("logs/evidence/rel-1.62.103/captures", {recursive:true});
      for (const [name,text] of [["compaction-line",line],["compaction-fallback",fallback],["compaction-too-big",stopped]]) {
        await log.getByText(text,{exact:true}).scrollIntoViewIfNeeded();
        await page.screenshot({path:`logs/evidence/rel-1.62.103/captures/${name}-1280x860.png`,animations:"disabled"});
      }
    }
    await context.close();
  }
});

// Item 2lj (f) and (g): the standing UI contract still holds at every step. At
// the largest size nothing overflows and nothing gains a scrollbar it did not
// have, at the wide width and at the phone viewport both.
function chatPage(pixels, face) {
  return `<!doctype html><html><head><style>
    ${tokensCSS}
    :root { --bezel:#0D1014; --well:#080A0D; --ink:#E8EEF4; --mute:#707D8B; --trace:#F2B233; --alarm:#E4624F; --signal:#3CF08A;
      --accent-plan:#5AC8FA; --sans:sans-serif; --mono:monospace;
      --s1:4px; --s2:8px; --s3:12px; --s4:16px; --s6:24px; --s8:32px; --app-header-height:32px;
      --agent-tab-width:118px; --etch-fade:.165; --chat-size:${pixels}px; --chat-face:${face}; }
    ${appCSS}
    ${chatCSS}
  </style></head><body class="chat-page">
    <main id="chat-log" class="chat-log">
      <article class="chat-entry"><div class="chat-speaker">operator</div><div class="chat-content">
        <p>A message long enough to wrap at the phone width and to keep wrapping when the reader asks for the largest step.</p>
        <pre><code>read_file("C:/projects/agentb/internal/credential/store.go")</code></pre>
      </div></article>
    </main>
    <footer id="chat-composer" class="chat-composer">
      <div id="chat-resize-handle" class="chat-resize-handle"></div>
      <div class="chat-input-wrap"><textarea id="chat-input">typed text</textarea></div>
    </footer>
  </body></html>`;
}

for (const width of [1280, 390]) {
  for (const [step, pixels] of [["smallest", 9], ["largest", 32]]) {
    test(`the chat surface holds the UI contract at the ${step} step at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.setContent(chatPage(pixels, '"OpenDyslexic", var(--sans)'));
      const findings = await page.evaluate(() => {
        const problems = [];
        if (document.documentElement.scrollWidth > document.documentElement.clientWidth + 1) problems.push("the page scrolls sideways");
        for (const element of document.querySelectorAll(".chat-composer, .chat-composer *, .chat-entry, .chat-content")) {
          const style = getComputedStyle(element);
          // The transcript scrolls because it must; nothing inside it may.
          if (/(auto|scroll)/.test(style.overflowY) && element.scrollHeight > element.clientHeight + 1) {
            problems.push(`${element.className || element.tagName} scrolls on its own`);
          }
          if (element.scrollWidth > element.clientWidth + 1) problems.push(`${element.className || element.tagName} overflows sideways`);
        }
        return problems;
      });
      expect(findings, findings.join("; ")).toEqual([]);
      expect(await page.locator(".chat-content").evaluate((node) => parseFloat(getComputedStyle(node).fontSize))).toBe(pixels);
      expect(await page.locator("#chat-input").evaluate((node) => parseFloat(getComputedStyle(node).fontSize))).toBeCloseTo(pixels * 7 / 6, 3);
    });
  }
}

// (e): a code block stays monospaced whatever the prose face is. The prose
// changes and the code does not, under every typeface the Chats page offers.
test("a code block stays monospaced under every typeface", async ({ page }) => {
  const faces = ["IBM Plex Sans", "Atkinson Hyperlegible", "OpenDyslexic", "Segoe UI", "Verdana", "Comic Sans MS"];
  for (const face of faces) {
    await page.setContent(chatPage(12, `"${face}", var(--sans)`));
    const seen = await page.evaluate(() => ({
      prose: getComputedStyle(document.querySelector(".chat-content p")).fontFamily,
      code: getComputedStyle(document.querySelector(".chat-content code")).fontFamily,
    }));
    expect(seen.prose, `${face} did not reach the prose`).toContain(face);
    expect(seen.code, `${face} leaked into a code block`).not.toContain(face);
    expect(seen.code).toContain("monospace");
  }
});

test("reading menus draw every entry in its own face and colour and open at constant cost 2rg", async ({ page }) => {
  await page.setContent(`<!doctype html><style>
    :root{--bezel:#15181c;--ink:#e8eef4;--mute:#7d8794;--trace:#f2b233;--sans:sans-serif}
    ${appCSS}
  </style><div class="setting-menu-control font-menu"><button id="font-anchor">IBM Plex Sans</button><div id="font-menu" class="setting-menu" role="listbox" hidden></div></div>
  <div class="setting-menu-control colour-menu"><button>Default</button><div id="colour-menu" class="setting-menu" role="listbox"></div></div>`);
  const result = await page.evaluate(() => {
    const families = ["Arial", "Courier New", "Georgia", "Times New Roman", "Verdana", ...Array.from({ length: 495 }, (_, index) => `Synthetic Family ${String(index).padStart(3, "0")}`)];
    const fontMenu = document.querySelector("#font-menu");
    const fill = (count) => {
      fontMenu.replaceChildren(...families.slice(0, count).map((family) => {
        const button = document.createElement("button"); button.textContent = family; button.style.fontFamily = `"${family}", sans-serif`; return button;
      }));
    };
    const time = (count) => {
      fill(count); fontMenu.hidden = true; void fontMenu.offsetHeight;
      const start = performance.now(); fontMenu.hidden = false; void fontMenu.offsetHeight;
      return performance.now() - start;
    };
    const colours = { Default:"#E8EEF4", White:"#FFFFFF", Red:"#FF6B6B", Orange:"#FF9F43", Yellow:"#FFD166", Green:"#3CF08A", Cyan:"#4DDFF7", Blue:"#6CA8FF", Purple:"#C792EA", Pink:"#FF85C2" };
    const colourMenu = document.querySelector("#colour-menu");
    colourMenu.replaceChildren(...Object.entries(colours).map(([name, colour]) => { const button = document.createElement("button"); button.textContent = name; button.style.color = colour; return button; }));
    fill(500);
    const sampled = [...fontMenu.children].slice(0, 20).concat([...fontMenu.children].slice(-1)).map((node) => ({ name: node.textContent, face: getComputedStyle(node).fontFamily }));
    return { thirty: time(30), fiveHundred: time(500), sampled, colours: [...colourMenu.children].map((node) => getComputedStyle(node).color), overflow: getComputedStyle(fontMenu).overflowY };
  });
  console.log("2rg menu open ms", JSON.stringify({ thirty: result.thirty, fiveHundred: result.fiveHundred }));
  expect(result.thirty).toBeLessThan(100);
  expect(result.fiveHundred).toBeLessThan(100);
  expect(Math.abs(result.fiveHundred - result.thirty)).toBeLessThan(25);
  for (const row of result.sampled) expect(row.face).toContain(row.name);
  expect(result.colours).toEqual(["rgb(232, 238, 244)", "rgb(255, 255, 255)", "rgb(255, 107, 107)", "rgb(255, 159, 67)", "rgb(255, 209, 102)", "rgb(60, 240, 138)", "rgb(77, 223, 247)", "rgb(108, 168, 255)", "rgb(199, 146, 234)", "rgb(255, 133, 194)"]);
  expect(result.overflow).toBe("auto");
});

test("reading face and Pink affect prose and composer but preserve semantic colours 2rg", async ({ page }) => {
  await page.setContent(chatPage(16, '"A Family That Is Not Installed 2rg", sans-serif'));
  await page.locator("#chat-log").evaluate((log) => { log.innerHTML = `<article class="chat-entry chat-agent"><div class="chat-speaker">agent_b</div><div class="chat-content chat-response-answer"><p id="prose">answer</p><code id="code">code</code><a id="link">link</a><span id="alarm" class="alarm">error</span></div></article><article class="chat-entry tool-entry"><div class="chat-speaker">tool</div><div id="tool" class="chat-content">output</div></article>`; });
  const seen = await page.evaluate(() => {
    document.documentElement.style.setProperty("--chat-ink", "#FF85C2");
    const colour = (selector) => getComputedStyle(document.querySelector(selector)).color;
    const width = (family) => { const node = document.createElement("span"); node.textContent = "mmmmWWWWiiii"; node.style.cssText = `position:absolute;font:16px ${family}`; document.body.append(node); const value = node.getBoundingClientRect().width; node.remove(); return value; };
    return {
      prose: colour("#prose"), composer: colour("#chat-input"), code: colour("#code"), link: colour("#link"), alarm: colour("#alarm"), tool: colour("#tool"),
      missingWidth: width('"A Family That Is Not Installed 2rg", sans-serif'), defaultWidth: width("sans-serif"), codeFace: getComputedStyle(document.querySelector("#code")).fontFamily,
    };
  });
  expect(seen.prose).toBe("rgb(255, 133, 194)");
  expect(seen.composer).toBe("rgb(255, 133, 194)");
  expect(seen.code).not.toBe(seen.prose);
  expect(seen.link).not.toBe(seen.prose);
  expect(seen.alarm).not.toBe(seen.prose);
  expect(seen.tool).not.toBe(seen.prose);
  expect(seen.missingWidth).toBeCloseTo(seen.defaultWidth, 3);
  expect(seen.codeFace).toContain("monospace");
});

// Item 2lk (d): the same rule over EVERY settings page, not only Activity, so a
// new inner scroller is caught where it appears rather than the next time
// someone looks. The pages are rendered from their own source, so a selector
// Every class the settings pages put on an element, gathered from their own
test("Activity fits both sets of six measures at 1250px", async ({ page }) => {
  await page.setViewportSize({ width: 1250, height: 900 });
  await page.setContent(`<!doctype html><html><head><style>
    :root { --bezel:#2A2E35; --well:#15181C; --ink:#D8DDE3; --mute:#7D8794; --trace:#F2B233; --alarm:#E4624F;
      --accent-plan:#5AC8FA; --sans:sans-serif; --mono:monospace;
      --s1:4px; --s2:8px; --s3:12px; --s4:16px; --s6:24px; --s8:32px; --app-header-height:32px; --agent-tab-width:118px; --etch-fade:.165; }
    ${appCSS}
  </style></head><body>
    <div id="settings-page" class="settings-page"><div class="settings-layout"><nav class="settings-nav" aria-label="Settings sections"></nav><div class="settings-content">${activityMarkup()}</div></div></div>
  </body></html>`);
  await page.evaluate(() => {
    document.querySelector("#panel-stats").hidden = false;
    const rows = Array.from({ length: 6 }, (_, index) => `<tr><th scope="row">metric ${index}</th><td>${index}</td></tr>`).join("");
    document.querySelector("#activity-average").innerHTML = rows;
    document.querySelector("#activity-overall").innerHTML = rows;
  });

  const geometry = await page.evaluate(() => {
    const panes = [...document.querySelectorAll(".activity-figures section")].map((node) => ({
      bounds: node.getBoundingClientRect().toJSON(), table: node.querySelector("table").getBoundingClientRect().toJSON(),
    }));
    return { panes, host: document.querySelector("#activity-panel").getBoundingClientRect().toJSON() };
  });
  const [averages, overall] = geometry.panes;
  expect(averages.bounds.top).toBe(overall.bounds.top);
  expect(averages.bounds.width).toBe(overall.bounds.width);
  expect(averages.bounds.right).toBeLessThan(overall.bounds.left);
  for (const { bounds, table } of geometry.panes) {
    expect(table.width).toBeGreaterThan(200);
    expect(table.right).toBeLessThanOrEqual(bounds.right);
    expect(bounds.right).toBeLessThanOrEqual(geometry.host.right);
  }
});

// Item 2ln (e): rel-1.15.0 card 8 said the Profiles page leaves a column empty at
// 1250px. [[2iq]] replaced that page with a role table in v1.16.0 and the card
// was carried forward UNMEASURED. This measures it, which is how the item says
// to close it: either the column is no longer empty, or it is fixed here.
test("the Profiles page leaves no empty column at 1250px", async ({ page }) => {
  await page.setViewportSize({ width: 1250, height: 900 });
  const agentsMarkup = (() => {
    const start = indexHTML.indexOf('<div id="agents-panel"');
    const end = indexHTML.indexOf('<div id="activity-panel"', start);
    return indexHTML.slice(start, end > start ? end : indexHTML.length);
  })();
  await page.setContent(`<!doctype html><html><head><style>
    :root { --bezel:#2A2E35; --well:#15181C; --ink:#D8DDE3; --mute:#7D8794; --trace:#F2B233; --alarm:#E4624F;
      --accent-plan:#5AC8FA; --sans:sans-serif; --mono:monospace;
      --s1:4px; --s2:8px; --s3:12px; --s4:16px; --s6:24px; --s8:32px; --app-header-height:32px; --agent-tab-width:118px; --etch-fade:.165; }
    ${appCSS}
  </style></head><body>
    <div id="settings-page" class="settings-page"><div class="settings-layout"><div class="settings-content">${agentsMarkup}</div></div></div>
  </body></html>`);

  // The shape that produced the hole: a role table of three rows beside a tool
  // list, in a two-column surface.
  await page.evaluate(() => {
    const row = (role, what) => `<div class="panel-role-row"><span class="panel-role-name">${role}</span><span class="panel-role-what">${what}</span><select><option>local</option></select><span class="panel-role-state">takes effect on the next run that reads it</span></div>`;
    document.querySelector("#panel-roles").innerHTML =
      row("b", "the one you talk to") + row("c", "the worker") + row("d", "the planner");
    document.querySelector("#panel-agent-memory").innerHTML =
      Array.from({ length: 13 }, (_, i) => `<div class="panel-line"><span>tool ${i}</span><span>on</span></div>`).join("");
  });

  const geometry = await page.evaluate(() => {
    const surface = document.querySelector("#agents-panel");
    const kids = [...surface.children].map((node) => {
      const r = node.getBoundingClientRect();
      return { id: node.id || node.className, x: Math.round(r.left), w: Math.round(r.width), h: Math.round(r.height) };
    });
    return { surface: Math.round(surface.getBoundingClientRect().width), kids };
  });

  // Every child takes the width it is given: no child sits in one column of a
  // two-column surface with nothing beside it.
  const narrow = geometry.kids.filter((kid) => kid.w < geometry.surface - 4);
  expect(narrow, `these sit in a partial column: ${JSON.stringify(narrow)} of ${geometry.surface}px`).toEqual([]);
});

test("loading managed model keeps one message on screen 2ya", async ({browser}) => {
  await mkdir('logs/evidence/rel-1.62.212/captures',{recursive:true});
  for(const width of [304,1280,1920]) {
    const f=await thinkingFixture(browser,width);await f.emit([]);
    await f.page.evaluate(async()=>{const {store}=await import('/static/js/bus.js');const state=structuredClone(store);state.sessions.thought.activity.stream={};state.sessions.thought.model_busy={detail:'loading model'};globalThis.thoughtEvents.emit(state)});
    const status = f.page.locator(".chat-work-fold:not(.finished) .chat-work-status");
    await expect(status).toContainText(/loading model/i);
    await expect(status).toBeInViewport();
    await expect(f.page.locator('#chat-log .chat-user-text').getByText('Inspect the fixture.',{exact:true})).toHaveCount(1);
    await f.page.screenshot({path:`logs/evidence/rel-1.62.212/captures/loading-model-${width}.png`});
    expect(auditLayoutSnapshot(await f.page.evaluate(collectLayoutSnapshot,'#chat-log'))).toEqual([]);
    await f.emit([{type:'agent',key:'answer',text:'Ready.',done:true}],true);await expect(f.page.locator('#chat-log .chat-user-text').getByText('Inspect the fixture.',{exact:true})).toHaveCount(1);await expect(status).toHaveCount(0);await f.context.close();
  }
});

async function numberedListFixture(page) {
 await page.route('http://lists.test/**',route=>new URL(route.request().url()).pathname==='/'?route.fulfill({contentType:'text/html',body:`<link rel="stylesheet" href="/css/tokens.css"><link rel="stylesheet" href="/css/app.css"><link rel="stylesheet" href="/css/chat.css"><style>body{margin:0;overflow:auto}.chat-log{height:100vh}.chat-content{font-family:var(--sans);line-height:var(--lead)}</style><main class="chat-page"><div class="chat-log"><section class="chat-entry chat-agent chat-response"><div class="chat-content chat-response-answer" id="reply"></div></section></div></main><script type="module">import {renderMarkdown} from '/js/markdown.js';window.draw=text=>renderMarkdown(reply,text);</script>`}):route.fulfill({path:webRoot+new URL(route.request().url()).pathname.slice(1)}));
 await page.goto('http://lists.test/');await page.waitForFunction(()=>window.draw);await page.evaluate(()=>document.fonts.ready);
}

test('numbered lists fit every marker and retain nesting 2yi',async({page})=>{
 test.setTimeout(120000);await numberedListFixture(page);const failures=[];
 for(let size=9;size<=32;size++)for(const zoom of [.8,1,1.5,2])for(const [count,start] of [[9,1],[11,1],[100,1],[1000,1],[11,98]]){
  const result=await page.evaluate(({size,zoom,count,start})=>{
   document.documentElement.style.setProperty('--chat-size',size+'px');document.body.style.zoom=zoom;draw(Array.from({length:count},(_,i)=>`${start+i}. Item`).join('\n'));
   const ol=reply.querySelector('ol'),items=[...ol.children],box=reply.getBoundingClientRect(),ctx=document.createElement('canvas').getContext('2d');let bad=0;const xs=[];
   items.forEach((li,i)=>{const cs=getComputedStyle(li);ctx.font=`${cs.fontWeight} ${cs.fontSize} ${cs.fontFamily}`;const r=document.createRange();r.selectNodeContents(li);const x=r.getBoundingClientRect().left;xs.push(x);if(x-ctx.measureText(`${ol.start+i}. `).width*zoom<box.left-1)bad++;});
   return {bad,spread:Math.max(...xs)-Math.min(...xs),start:ol.start};
  },{size,zoom,count,start});
  if(result.bad||result.spread>1||result.start!==start)failures.push({size,zoom,count,start,...result});
 }
 expect.soft(failures).toEqual([]);
 await page.evaluate(()=>{document.body.style.zoom=1;draw(Array.from({length:11},(_,i)=>`${i+1}. Item${i===9?'\n   1. Nested\n   2. Nested again':''}`).join('\n'));});
 const nested=page.locator('#reply > ol > li:nth-child(10) > ol');await expect(nested).toHaveCount(1);expect((await nested.boundingBox()).x).toBeGreaterThan((await page.locator('#reply > ol').boundingBox()).x);
});

test('numbered list baseline and three sizes 2yi',async({page,browser})=>{
 await numberedListFixture(page);const baseline=!!process.env.AGENTB_LIST_BASELINE,folder=`logs/evidence/rel-1.62.220/${baseline?'before':'captures'}`;await mkdir(folder,{recursive:true});
 for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
  await page.setViewportSize({width,height});await page.evaluate(()=>draw(Array.from({length:11},(_,i)=>`${i+1}. Item ${i+1}`).join('\n')));await page.screenshot({path:`${folder}/eleven-${width}.png`});await page.locator("#reply li").last().scrollIntoViewIfNeeded();await page.screenshot({path:`${folder}/eleven-tail-${width}.png`});
 }
 for(const size of [18,32]){await page.setViewportSize({width:304,height:700});await page.evaluate(size=>{document.documentElement.style.setProperty('--chat-size',size+'px');draw(Array.from({length:11},(_,i)=>`${i+1}. Item ${i+1}`).join('\n'));},size);await page.screenshot({path:`${folder}/eleven-size-${size}.png`});}
 await page.evaluate(()=>document.documentElement.style.setProperty('--chat-size','12px'));
 for(const [name,text] of [['nine',Array.from({length:9},(_,i)=>`${i+1}. Item ${i+1}`).join('\n')],['bullets','- First\n- Second\n- Third']]){
  await page.setViewportSize({width:304,height:254});await page.evaluate(text=>draw(text),text);const png=await page.screenshot({path:`${folder}/${name}.png`});
  if(!baseline){const legacy=await page.addStyleTag({content:".chat-content ol{padding-left:20px}"});const before=decodePNG(await page.screenshot()),after=decodePNG(png);await legacy.evaluate(node=>node.remove());expect(after.width).toBe(before.width);expect(Buffer.compare(Buffer.from(after.data),Buffer.from(before.data))).toBe(0);}
 }
 if(!baseline)for(const width of [304,1280,1920]){const f=await thinkingFixture(browser,width);await f.emit([{type:'agent',key:'list',text:Array.from({length:11},(_,i)=>`${i+1}. Item ${i+1}`).join('\n'),done:true}],true);await f.page.locator('#chat-log ol li').last().scrollIntoViewIfNeeded();expect(auditLayoutSnapshot(await f.page.evaluate(collectLayoutSnapshot,'#chat-log'))).toEqual([]);await f.page.screenshot({path:`${folder}/app-${width}.png`});await f.context.close();}

});

test("the jump arrow answers to his scrolling only 30b", async ({ browser }) => {
  test.setTimeout(150000);
  const fixture = await thinkingFixture(browser);
  const { page } = fixture;
  const log = page.locator("#chat-log"), arrow = page.locator(".chat-jump");
  const history = Array.from({ length: 36 }, (_, index) => ({ type: "user", key: `previous-${index}`, text: `Fixture message ${index}` }));
  const extra = [];
  const chunk = (index) => {
    if (index % 3 === 0) extra.push({ type: "tool", key: `read-${index}`, run_id: "run", name: "read_file", args: { path: `fixture-${index}.txt` }, result: { ok: true, ms: 20 } });
    if (index % 7 === 0) extra.push({ type: "notice", key: `retry-${index}`, run_id: "run", event: { type: "model.retry", data: { attempt: 1, reason: "fixture" } } });
    return fixture.emit([...history, ...extra, { type: "agent", key: "reply", run_id: "run", text: `Fixture reply fragment ${index}. `.repeat(60 + index % 5) }]);
  };
  const watch = () => arrow.evaluate((node) => {
    globalThis.jumpChanges = [];
    new MutationObserver(() => jumpChanges.push(node.hidden ? "hide" : "show")).observe(node, { attributes: true, attributeFilter: ["hidden"] });
  });
  const atBottom = () => log.evaluate((node) => node.scrollHeight - node.clientHeight - node.scrollTop <= 2);
  try {
    await page.evaluate(() => {
      const emit = globalThis.thoughtEvents.emit.bind(globalThis.thoughtEvents);
      globalThis.thoughtEvents.emit = (data) => { globalThis.fixtureLast = data; return emit(data); };
    });
    await chunk(0);
    await watch();
    for (let index = 1; index <= 15; index++) await chunk(index);
    // A real stream lands every few milliseconds: three seconds at one update per 8 ms.
    await page.evaluate(async (rows) => {
      for (let tick = 0; tick < 375; tick++) {
        const last = globalThis.fixtureLast;
        if (!last) break;
        last.sessions.thought.chat = [...rows, { type: "agent", key: "reply", run_id: "run", text: "Fast fragment. ".repeat(tick + 1) }];
        last.sessions.thought.cursor.offset++;
        globalThis.thoughtEvents.emit(last);
        await new Promise((done) => setTimeout(done, 8));
      }
    }, [{ type: "user", key: "request", text: "Inspect the fixture." }, ...history, ...extra]);
    await page.waitForTimeout(300);
    const following = await page.evaluate(() => jumpChanges.slice());
    expect(await atBottom()).toBe(true);
    const box = await log.boundingBox();
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await page.mouse.wheel(0, -120);
    await expect(arrow).toBeVisible();
    await page.evaluate(() => new Promise(requestAnimationFrame));
    await page.evaluate(() => { jumpChanges.length = 0; });
    const offset = await log.evaluate((node) => node.scrollTop);
    const started = Date.now();
    for (let index = 16; Date.now() - started < 60000; index++) await chunk(index);
    const scrolledUp = await page.evaluate(() => jumpChanges.slice());
    console.log(`30b following show/hide=${JSON.stringify(following)} scrolled-up show/hide=${JSON.stringify(scrolledUp)} offset ${offset} -> ${await log.evaluate((node) => node.scrollTop)}`);
    expect(following).toEqual([]);
    expect(scrolledUp).toEqual([]);
    expect(await log.evaluate((node) => node.scrollTop)).toBe(offset);
    // A redraw that shrinks the transcript under him moves nothing he chose: the arrow
    // stays, and the content that grows after it does not pull him down.
    await page.evaluate(() => { jumpChanges.length = 0; });
    extra.length = 0;
    await fixture.emit([...history.slice(0, 30), { type: "agent", key: "reply", run_id: "run", text: "Short." }]);
    history.splice(30);
    for (let index = 0; index < 3; index++) await chunk(3000 + index);
    const shrunk = await page.evaluate(() => jumpChanges.slice());
    console.log(`30b after a shrinking redraw show/hide=${JSON.stringify(shrunk)} at bottom=${await atBottom()}`);
    expect(shrunk).toEqual([]);
    await expect(arrow).toBeVisible();
    await arrow.click();
    await expect(arrow).toBeHidden();
    expect(await atBottom()).toBe(true);
    for (let index = 0; index < 4; index++) await chunk(1000 + index);
    expect(await atBottom()).toBe(true);
    await expect(arrow).toBeHidden();
    await page.mouse.move(box.x + 16, box.y + 8);
    await page.mouse.wheel(0, -120);
    await expect(arrow).toBeVisible();
    await page.mouse.wheel(0, 100000);
    await expect(arrow).toBeHidden();
    await chunk(2000);
    expect(await atBottom()).toBe(true);
  } finally {
    await fixture.context.close();
  }
});

test("the jump arrow sits centred above the message box at every size 30b", async ({ browser }) => {
  test.setTimeout(150000);
  const folder = "logs/evidence/rel-1.62.271/arrow";
  await mkdir(folder, { recursive: true });
  const history = Array.from({ length: 36 }, (_, index) => ({ type: "user", key: `previous-${index}`, text: `Fixture message ${index}` }));
  const measured = [];
  for (const width of [304, 1280, 1920]) {
    for (const size of [11, 18]) {
      const fixture = await thinkingFixture(browser, width);
      const { page } = fixture;
      try {
        await page.evaluate((size) => document.documentElement.style.setProperty("--chat-size", `${size}px`), size);
        await fixture.emit([...history, { type: "agent", key: "reply", run_id: "run", text: "Fixture reply." }]);
        const log = page.locator("#chat-log"), arrow = page.locator(".chat-jump");
        const box = await log.boundingBox();
        await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
        await page.mouse.wheel(0, -600);
        await expect(arrow).toBeVisible();
        await page.mouse.move(1, 1);
        const geometry = await page.evaluate(() => {
          const jump = document.querySelector(".chat-jump").getBoundingClientRect(), log = document.querySelector("#chat-log"), area = log.getBoundingClientRect();
          const input = document.querySelector(".chat-input-wrap").getBoundingClientRect();
          return { centre: (jump.left + jump.right) / 2, logCentre: area.left + log.clientLeft + log.clientWidth / 2, bottom: jump.bottom, inputTop: input.top, width: jump.width, opacity: Number(getComputedStyle(document.querySelector(".chat-jump")).opacity) };
        });
        measured.push({ width, size, offset: Math.round((geometry.centre - geometry.logCentre) * 10) / 10, clearance: Math.round(geometry.inputTop - geometry.bottom), arrow: geometry.width, opacity: geometry.opacity });
        await page.screenshot({ path: `${folder}/arrow-${width}-${size}px.png` });
        expect(Math.abs(geometry.centre - geometry.logCentre)).toBeLessThanOrEqual(2);
        expect(geometry.bottom).toBeLessThanOrEqual(geometry.inputTop);
        expect(geometry.opacity).toBeLessThan(1);
      } finally {
        await fixture.context.close();
      }
    }
  }
  console.log("30b arrow " + JSON.stringify(measured));
});

test("jump background and live work disclosure 33h", async ({ browser }, testInfo) => {
  for (const width of [304, 1280, 1920]) {
    const fixture = await thinkingFixture(browser, width, path => path === "/api/file-undo" ? { files: [{ path: "fixture.txt", state: "changed" }] } : {});
    const { page } = fixture;
    const log = page.locator("#chat-log"), arrow = page.locator("#chat-jump");
    const history = Array.from({ length: 50 }, (_, index) => ({ type: "user", key: `past-${index}`, text: `Fixture message ${index}` }));
    const write = { type: "tool", key: "write", run_id: "run", name: "write_file", args: { path: "fixture.txt" }, result: { ok: true, ms: 25 } };
    const running = { type: "tool", key: "script", run_id: "run", name: "run_script", args: { name: "fixture" } };
    const activity = { active_tool: "run_script", started_at: Date.now() - 3000 };
    const series = [...history, write, running];
    const capture = name => page.screenshot({ path: testInfo.outputPath(`${name}-${width}.png`), animations: "disabled" });
    try {
      await fixture.emit(series, false, { activity });
      const box = await log.boundingBox();
      await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
      await page.mouse.wheel(0, -300);
      await expect(arrow).toBeVisible();
      const control = await arrow.boundingBox();
      await capture("jump-visible");
      const background = await page.addStyleTag({ content: "#chat-log > .chat-entry { visibility: hidden }" });
      const pixels = async () => decodePNG(await page.screenshot({ animations: "disabled" }));
      const visible = await pixels();
      const offset = await log.evaluate(node => node.scrollTop);
      await arrow.evaluate(node => { node.hidden = true; });
      const hidden = await pixels();
      expect(await log.evaluate(node => node.scrollTop)).toBe(offset);
      await arrow.evaluate(node => { node.hidden = false; });
      await arrow.hover();
      const hovered = await pixels();
      await page.mouse.move(1, 1);
      await page.keyboard.press("Shift");
      await arrow.focus();
      await expect(arrow).toHaveCSS("outline-style", "solid");
      const focused = await pixels();
      const left = Math.ceil(box.x), right = Math.floor(box.x + box.width - 14);
      const y = Math.ceil(control.y - 3), end = Math.floor(control.y + control.height + 3);
      const ranges = [[left, Math.floor(control.x - 10)], [Math.ceil(control.x + control.width + 10), right]];
      for (const picture of [visible, hovered, focused]) {
        for (let row = y; row < end; row++) {
          for (const [from, to] of ranges) {
            const strip = image => Buffer.from(image.data.subarray((row * width + from) * 4, (row * width + to) * 4));
            expect(strip(picture).equals(strip(hidden)), `outside the control at row ${row}, x=${from}–${to}`).toBe(true);
          }
        }
      }
      await background.evaluate(node => node.remove());
      await capture("jump-focus");
      await arrow.click();
      await expect(arrow).toBeHidden();
      await expect.poll(() => log.evaluate(node => node.scrollHeight - node.clientHeight - node.scrollTop)).toBeLessThanOrEqual(1);
      const summary = page.locator(".chat-work-summary").last(), button = summary.locator(".chat-work-summary-toggle");
      const glyph = summary.locator(".disclosure-caret"), rows = page.locator(".chat-work-rows").last();
      await glyph.click();
      await capture("live-glyph");
      await expect(button).toHaveAttribute("aria-expanded", "true");
      await expect(rows.locator('[data-entry-key="write"]')).toBeVisible();
      await fixture.emit(series, false, { activity: { ...activity, started_at: Date.now() - 9000, tool_target: "second stage" } });
      await expect(button).toHaveText(/9s|10s/);
      await expect(button).toHaveAttribute("aria-expanded", "true");
      await glyph.click();
      await expect(button).toHaveAttribute("aria-expanded", "false");
      await expect(rows.locator(".tool-tick")).toHaveCount(0);
      await glyph.click();
      await expect(button).toHaveAttribute("aria-expanded", "true");
      await button.press("Enter");
      await expect(button).toHaveAttribute("aria-expanded", "false");
      await button.press("Space");
      await expect(button).toHaveAttribute("aria-expanded", "true");
      await expect(rows.locator('[data-entry-key="write"]')).toBeVisible();
      await fixture.emit([...history, write, { ...running, result: { ok: true, ms: 9200 } }], true);
      await expect(button).toHaveText("Ran a script");
      await expect(button).toHaveAttribute("aria-expanded", "true");
      await glyph.click();
      await expect(button).toHaveAttribute("aria-expanded", "false");
      const files = summary.locator(".chat-work-file-count");
      await expect(files).toHaveText("· 1 file changed");
      await expect(summary.getByRole("button")).toHaveCount(1);
      await expect(button).toHaveAttribute("aria-expanded", "false");
      await glyph.click();
      await expect(button).toHaveAttribute("aria-expanded", "true");
      await expect(files).toBeVisible();
      await capture("finished-controls");
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#chat-log"))).toEqual([]);
    } finally {
      await fixture.context.close();
    }
  }
});

test("Read instructions names distinct folders for identical files 335", async ({ browser }, testInfo) => {
  const fixture = await thinkingFixture(browser, 1280);
  const { page } = fixture;
  const cases = [
    { files: [String.raw`C:\fixture\outer\AGENTS.md`, String.raw`C:\fixture\inner\AGENTS.md`], labels: [String.raw`outer\AGENTS.md`, String.raw`inner\AGENTS.md`] },
    { files: ["/left/work/AGENTS.md", "/right/work/AGENTS.md"], labels: ["left/work/AGENTS.md", "right/work/AGENTS.md"] },
    { files: ["/fixture/project/AGENTS.md"], labels: ["project/AGENTS.md"] },
  ];
  try {
    const line = page.locator(".chat-notice-row").getByText(/Read instructions/);
    for (const [index, { files, labels }] of cases.entries()) {
      await fixture.emit([{ type: "notice", key: "instructions", event: { type: "project.instructions_loaded", data: { files } } }], true);
      console.log("335 check", index + 1, await line.innerText());
      await expect(line).toHaveText("Read instructions · " + labels.join(", "));
      await expect(line).toHaveAttribute("title", files.join("\n"));
    }
    await fixture.emit([{ type: "notice", key: "instructions", event: { type: "project.instructions_loaded", data: { files: cases[0].files } } }], true);
    for (const width of [304, 1280, 1920]) {
      await page.setViewportSize({ width, height: 860 });
      if (width === 304) await page.evaluate(() => {
        document.body.classList.add("chat-list-hidden");
        document.body.classList.remove("chat-list-visible");
        document.querySelector(".chat-list-panel").hidden = true;
      });
      await line.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#chat-log"))).toEqual([]);
      await page.screenshot({ path: testInfo.outputPath(`instructions-${width}.png`) });
    }
  } finally {
    await fixture.context.close();
  }
});

test("a running script shows elapsed time between events 36z", async ({ browser }, testInfo) => {
  test.setTimeout(60_000);
  const fixture = await thinkingFixture(browser);
  try {
    const page = fixture.page;
    const started = Date.now();
    const script = { type: "tool", key: "script", callID: "script", run_id: "run", name: "run_script",
      args: { language: "powershell" } };
    await fixture.emit([script], false, { activity: { started_at: started, active_tool: "run_script", tool_started_at: started } });
    const caret = page.locator(".chat-work-summary-toggle").last();
    if (await caret.getAttribute("aria-expanded") !== "true") await caret.click();
    const time = page.locator(".tool-ms").last();
    await expect(time).toBeVisible();
    await expect(time).toHaveText(/^3\d\.\d s$/, { timeout: 38_000 });
    const first = await time.textContent();
    await expect(time).not.toHaveText(first);
    for (const [width, height] of [[304,254],[1280,860],[1920,1080]]) {
      await page.setViewportSize({ width, height });
      if (width === 304) await page.evaluate(() => {
        document.body.classList.add("chat-list-hidden");
        document.body.classList.remove("chat-list-visible");
        document.querySelector(".chat-list-panel").hidden = true;
      });
      await page.screenshot({ path: testInfo.outputPath(`running-script-${width}.png`) });
      const box = await time.boundingBox();
      expect(box.width).toBeGreaterThan(0);
      expect(box.x + box.width).toBeLessThanOrEqual(width);
    }
  } finally { await fixture.context.close(); }
});


test("3b5 server wall recommendation saves only on Set", async ({browser},testInfo)=>{
  const writes=[];
  const fixture=await thinkingFixture(browser,1280,(path,request)=>{if(path==="/api/config"&&request.method()==="POST") writes.push(JSON.parse(request.postData()));return {};});
  try {
    const data={reason:"length",detail:"reply cut off", model_advice:{connection_id:"fixture",set_context:126000,server_context:98304,suggest_context:90000}};
    const stop=(key)=>({type:"notice",key,run_id:"run",event:{run_id:"run",type:"run.stopped",data}});
    const run={status:"idle",last_run_id:"run"};
    await fixture.emit([stop("wall")],true,{run,connection_id:"fixture"});
    const card=fixture.page.locator("[data-card=advice]");
    await expect(card).toContainText("126,000");await expect(card).toContainText("98,304");
    await fixture.page.screenshot({path:testInfo.outputPath("context-wall.png")});
    expect(auditLayoutSnapshot(await fixture.page.evaluate(collectLayoutSnapshot,"[data-card=advice]"))).toEqual([]);
    await card.getByRole("button",{name:"Leave it"}).click();expect(writes).toEqual([]);
    await fixture.emit([stop("wall-next")],true,{run,connection_id:"fixture"});
    await card.getByRole("button",{name:"Set to 90,000"}).click();
    await expect.poll(()=>writes).toEqual([{connections:[{id:"fixture",context:{n_ctx:90000}}]}]);
    await fixture.emit([stop("wall-third")],true,{run,connection_id:"fixture"});
    await card.getByRole("button",{name:"Don't show again"}).click();
    await fixture.emit([stop("wall-fourth")],true,{run,connection_id:"fixture"});
    await expect(card).toHaveCount(0);expect(writes).toHaveLength(1);
  } finally {await fixture.context.close();}
});


test("3b6 unreachable model offers a ready model and switches only this chat", async ({browser},testInfo)=>{
  const writes=[];const fixture=await thinkingFixture(browser,1280,(path,request)=>{
    if(path==="/api/sessions/thought"&&request.method()==="POST") {writes.push(JSON.parse(request.postData()));return {session:{connection_id:"ready"}};}return {};
  });
  try {
    const models=[{id:"dead",model:"Offline"},{id:"ready",model:"Ready model"}];
    const run={status:"idle",last_run_id:"run",last_stop_reason:"model_unreachable"};
    const stop=key=>({type:"notice",key,run_id:"run",event:{run_id:"run",type:"run.stopped",data:{reason:"model_unreachable",detail:"not answering"}}});
    await fixture.emit([stop("unreachable")],true,{run,connection_id:"dead"},{agents:[{name:"agent_b"}],connections:models});
    await fixture.page.evaluate(async()=>{const {reduce}=await import("/static/js/bus.js");reduce({type:"connection.health",data:{connection_id:"ready",health:{lamp:"ready",word:"ready"}}});});
    const card=fixture.page.locator("[data-card=advice]");await expect(card).toContainText("Ready model");
    await fixture.page.screenshot({path:testInfo.outputPath("model-switch.png")});
    expect(auditLayoutSnapshot(await fixture.page.evaluate(collectLayoutSnapshot,"[data-card=advice]"))).toEqual([]);
    await card.getByRole("button",{name:"Wait",exact:true}).click();expect(writes).toEqual([]);
    await fixture.emit([stop("unreachable-next")],true,{run,connection_id:"dead"});
    await fixture.page.evaluate(async()=>{const {reduce}=await import("/static/js/bus.js");reduce({type:"connection.health",data:{connection_id:"ready",health:{lamp:"ready",word:"ready"}}});});
    await card.getByRole("button",{name:"Switch to Ready model"}).click();
    await expect.poll(()=>writes).toEqual([{model:"ready"}]);
    await expect(fixture.page.locator("#chat-agent-choice .chat-agent-model")).toHaveText("Ready model"); // item 3bz: the model sits beside the agent
  } finally {await fixture.context.close();}
});


test("3b7 repeated thinking offers penalty only when supported", async ({browser},testInfo)=>{
  const writes=[];const f=await thinkingFixture(browser,1280,(path,request)=>{if(path==="/api/config"&&request.method()==="POST")writes.push(JSON.parse(request.postData()));return {};});
  try {
    const run={status:"idle",last_run_id:"run"};const data={reason:"length",model_advice:{connection_id:"fixture",repeated_reasoning:true,thinking_ms:600000,thinking:true,presence_penalty:1.5}};
    const stop=(key,model_advice)=>({type:"notice",key,run_id:"run",event:{run_id:"run",type:"run.stopped",data:{...data,model_advice}}});
    await f.emit([stop("repeat",data.model_advice)],true,{run,connection_id:"fixture"});
    await expect(f.page.locator("[data-card=advice]")).toContainText("repeating itself");
    await f.page.screenshot({path:testInfo.outputPath("repetition.png")});
    expect(auditLayoutSnapshot(await f.page.evaluate(collectLayoutSnapshot,"[data-card=advice]"))).toEqual([]);
    await f.page.locator("[data-card=advice]").getByRole("button",{name:"Set penalty 1.5",exact:true}).click();
    await expect.poll(()=>writes).toEqual([{connections:[{id:"fixture",sampling:{thinking:{presence_penalty:1.5,from:{presence_penalty:"user"}}}}]}]);
    await f.emit([stop("unsupported",{connection_id:"fixture",repeated_reasoning:true,thinking_ms:600000})],true,{run,connection_id:"fixture"});
    await expect(f.page.getByText(/without answering, repeating itself/)).toBeVisible();
    await expect(f.page.locator("[data-card=advice]")).toHaveCount(0);
  } finally {await f.context.close();}
});


test("3b8 three compactions yield one quiet suggestion during a run", async ({browser},testInfo)=>{
  const writes=[];const f=await thinkingFixture(browser,1280,(path,request)=>{if(path==="/api/config"&&request.method()==="POST")writes.push(JSON.parse(request.postData()));return {};});
  try {
    const config={agents:[{name:"agent_b"}],connections:[{id:"fixture",model:"fixture",context:{n_ctx:65000},capabilities:{n_ctx:98304}}]};
    const now=Date.now();const compact=n=>({type:"notice",key:`compact-${n}`,run_id:"run",event:{run_id:"run",seq:n,ts:new Date(now-600000+n*60000).toISOString(),type:"compaction",data:{before:60000,after:30000,kind:"prune"}}});
    await f.emit([compact(1),compact(2),compact(3),compact(4)],false,{connection_id:"fixture"},config);
    const card=f.page.locator("[data-card=advice]");await expect(card).toHaveCount(1);await expect(card).toContainText("Compacted 4 times");
    await f.page.screenshot({path:testInfo.outputPath("frequent-compaction.png")});
    expect(auditLayoutSnapshot(await f.page.evaluate(collectLayoutSnapshot,"[data-card=advice]"))).toEqual([]);
    await card.getByRole("button",{name:"Set to 98,304"}).click();await expect.poll(()=>writes).toEqual([{connections:[{id:"fixture",context:{n_ctx:98304}}]}]);
    await expect(card).toHaveCount(0);
    await f.emit([compact(5),compact(6),compact(7)],false,{connection_id:"fixture"});await expect(card).toHaveCount(1);
    await card.getByRole("button",{name:"Not now"}).click();await expect(card).toHaveCount(0);expect(writes).toHaveLength(1);
  } finally {await f.context.close();}
});


test("3b9 stop, approval and suggestion use the same plain wording",async({browser},testInfo)=>{
  const f=await thinkingFixture(browser,1280); const page=f.page;
  try {
    const stop={type:"notice",key:"stop-plain",run_id:"run",event:{run_id:"run",type:"run.stopped",data:{reason:"length",human:{happened:"The reply was cut off. It ran out of room.",harness_action:"Finished work is kept.",actions:["Continue","Stop"]},model_advice:{connection_id:"fixture",set_context:126000,server_context:98304,suggest_context:90000}}}};
    await f.emit([stop],true,{run:{status:"idle",last_run_id:"run"},connection_id:"fixture"});
    const row=page.locator('[data-entry-key="stop-plain"]');
    await expect(row).toContainText("The reply was cut off. It ran out of room.");
    await expect(row).toContainText("Finished work is kept.");
    const stopShot=decodePNG(await row.locator(".chat-content").screenshot());
    const suggestion=page.locator("[data-card=advice]");await expect(suggestion.locator("button")).toHaveText(["Set to 90,000","Don't show again","Leave it"]);
    const suggestionShot=decodePNG(await suggestion.screenshot());
    const pending={type:"notice",key:"plain-approval",run_id:"run",event:{run_id:"run",type:"approval.required",data:{name:"shell",call_id:"plain",args:{command:"git status",purpose:"Check the changed files"},approval_choices:[["once","Allow once"],["session","For this chat"],["always","Always: this command"],["deny","Deny"]]}}};
    await f.emit([pending],false,{pending_approval:pending,run:{status:"paused",run_id:"run"}});
    const approval=page.locator("#chat-pending-approval .approval-card");await expect(approval.locator(".command-actions button")).toHaveText(["Allow once","For this chat","Always: this command","Deny"]);
    const approvalShot=decodePNG(await approval.screenshot());
    for(const part of [row, suggestion, approval]) if(await part.count()) expect((await part.textContent()).toLowerCase()).not.toContain("harness");
    const shots=[stopShot,approvalShot,suggestionShot],gap=16,width=shots.reduce((n,x)=>n+x.width,0)+gap*2,height=Math.max(...shots.map(x=>x.height));
    const rgba=new Uint8Array(width*height*4); for(let i=0;i<rgba.length;i+=4)rgba.set([8,10,13,255],i);
    let left=0;for(const shot of shots){for(let y=0;y<shot.height;y++)rgba.set(shot.data.subarray(y*shot.width*4,(y+1)*shot.width*4),(y*width+left)*4);left+=shot.width+gap;}
    await writeFile(testInfo.outputPath("shared-words.png"),encodePNG({width,height,data:rgba}));
  } finally {await f.context.close();}
});
