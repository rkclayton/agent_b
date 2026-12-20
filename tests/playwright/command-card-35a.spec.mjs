import { mkdir, readFile, writeFile } from "node:fs/promises";
import { expect, test } from "@playwright/test";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

// Item 35a: the command and approval cards in the real chat page, in every state the item names.
// AGENTB_CARD_BASELINE=1 writes the "before" captures; otherwise the "after" ones.
import { fileURLToPath } from "node:url";
const webRoot = fileURLToPath(new URL("../../web/", import.meta.url));
const indexHTML = await readFile(new URL("../../web/index.html", import.meta.url), "utf8");
const phase = process.env.AGENTB_CARD_BASELINE ? "before" : "after";
const dir = "captures/review";

async function chatFixture(browser, width = 1280, apiResponse = null, scale = 1) {
  const height = width === 304 ? 254 : width === 1920 ? 1080 : 860;
  const context = await browser.newContext({
    viewport: { width: Math.round(width / scale), height: Math.round(height / scale) }, deviceScaleFactor: scale,
  });
  const state = { sessions: { thought: { schema_version: 1, complete: true, id: "thought", agent_id: "agent_b", role: "b", runnable: true, run: { status: "running", run_id: "run" }, activity: {}, chat: [], cursor: { generation: "thought", offset: 0 } } }, connections: [], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [] }, profiles: { names: [] }, flow: { stages: [], edges: [] }, tools: [], plans: [], build: {} };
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

const script = ["import json,os", "d=r\"C:\\fixture\\helper-folder\"", "for f in [\"openings.json\",\"stale.json\",\"status.json\"]:",
  "    j=json.load(open(os.path.join(d,f),encoding=\"utf-8\"))", "    rows=j.get(\"rows\",[])", "    print(f,len(rows))", "    assert isinstance(rows,list)",
  "print(\"ok\")", "# three files", "# counted", "# done"].join("\n");
const confirmation = (extra = {}) => ({ untrusted_operator_confirmation: true, working_folder: "C:\\fixture\\helper-folder",
  arguments: { language: "python", source: script }, executable: "C:\\fixture\\python.exe", launch_arguments: ["-I", "script.py"],
  outside_source: "a web page from example.com", outside_kind: "web_page", purpose: "Validate the three written JSON files and count rows", ...extra });
const card = (key, data) => ({ type: "notice", key, run_id: "run", event: { type: "approval.required", data: { call_id: key, ...data } } });
export const STATES = [
  ["confirm-long", card("c1", { name: "run_script.operator_override", boundary_escape: true, args: confirmation() })],
  ["confirm-short", card("c2", { name: "shell.operator_override", boundary_escape: true, args: confirmation({ arguments: { command: "Get-ChildItem -Recurse .\\build" }, executable: "C:\\fixture\\pwsh.exe", launch_arguments: ["-NoProfile", "-Command", "Get-ChildItem -Recurse .\\build"], purpose: "List what the build left behind" }) })],
  ["confirm-no-sentence", card("c3", { name: "run_script.operator_override", boundary_escape: true, args: confirmation({ purpose: undefined }) })],
  ["confirm-helper", card("helper-chat:c4", { name: "shell.operator_override", boundary_escape: true, args: confirmation({ arguments: { command: "Get-Content .\\notes.md" }, launch_arguments: [], from_helper: true, purpose: "Read the notes the helper was given" }) })],
  ["approval", card("a1", { name: "shell", boundary_escape: false, args: { command: "Remove-Item .\\build\\old.log", purpose: "Clear the old build log before rebuilding" }, standing_grant: { id: "g", kind: "folder", subject: "C:\\fixture\\build", tool: "shell" } })],
  ["approval-no-sentence", card("a2", { name: "shell", boundary_escape: false, args: { command: "Remove-Item .\\build\\old.log" } })],
  ["approval-long", card("a3", { name: "run_script", boundary_escape: false, args: { language: "python", source: script, purpose: "Validate the three written JSON files and count rows" } })],
  ["credential", card("a4", {name:"credential",kind:"credential",args:{credential:"fleet-key",credential_kind:"api",destination:"https://example.test",call:"Read fleet list",purpose:"Read the fleet list"},standing_grant:{id:"key",kind:"key",subject:"fleet-key -> https://example.test"}})],
  ["outside-folder", card("a5", {name:"read_file.operator_override",boundary_escape:true,args:{path:"C:/shared/notes.txt",outside_folder_card:true,outside_folders:["C:/shared"],purpose:"Read the server's deploy notes"}})],
  ["service", card("a6", {name:"call_service",args:{method:"POST",service:"fixture",approval_host:"https://example.test",path:"/devices/retire",purpose:"Retire the device"},standing_grant:{id:"host",kind:"host",subject:"example.test"}})],
  ["worktree", card("a7", {name:"worktree.change",args:{worktree_mutation:true,command:"git merge --ff-only topic",repo:"C:/work",purpose:"Merge the topic branch"},standing_grant:{id:"repo",kind:"repo",subject:"C:/work"}})],
  ["instruction", card("a8", {name:"Edit agent instructions",args:{instruction_edit:true,before:"Check tests",after:"Check the todo list before ending"}})],
  ["check-in", card("a9", {name:"run.cycle",kind:"cycle",args:{detail:"47 steps · 1 h 12 min",tool:"shell"}})],

];

for (const width of [1280, 304]) {
  test(`command and approval cards at ${width} 35a`, async ({ browser }) => {
    test.setTimeout(120000);
    const fixture = await chatFixture(browser, width);
    const { page } = fixture;
    await mkdir(dir, { recursive: true });
    const words = {};
    try {
      for (const [name, pending] of STATES) {
        await fixture.emit([pending], false, { pending_approval: pending, run: { run_id: "run", status: "paused" } });
        const shown = page.locator("#chat-pending-approval .approval-card");
        await expect(shown).toBeVisible();
        words[name] = (await shown.innerText()).split(/\n+/).map((line) => line.trim()).filter(Boolean);
        await shown.scrollIntoViewIfNeeded();
        await page.screenshot({ path: `${dir}/35a-${phase}-${name}-${width}.png` });
        if (phase === "after") expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#chat-pending-approval")), name).toEqual([]);
      }
      const answered = { ...STATES[0][1], decision: "once" };
      await fixture.emit([answered, { type: "agent", key: "after", run_id: "run", done: true, text: "Done." }], true, { pending_approval: null });
      const fold = page.locator(".chat-work-summary-toggle:visible").first();
      if (await fold.count() && (await fold.getAttribute("aria-expanded")) === "false") await fold.click();
      const row = page.locator(".approval-decided", { hasText: "allowed once" }).first();
      await expect(row).toBeVisible();
      words.answered = [await row.innerText()];
      await page.screenshot({ path: `${dir}/35a-${phase}-answered-${width}.png` });
      await writeFile(`${dir}/35a-${phase}-words-${width}.json`, JSON.stringify(words, null, 2));
    } finally {
      await fixture.context.close();
    }
  });
}

// Check 5: focus starts on the once-only choice; Tab walks the choices in their order; Enter on
// "Don't ask again" does nothing; Escape leaves the card open and sends nothing; Enter on Run once decides.
test("keys on the command card behave as before 35a", async ({ browser }) => {
  const decisions = [];
  const fixture = await chatFixture(browser, 1280, (path, request) => {
    if (path === "/api/approve") decisions.push(JSON.parse(request.postData() || "{}").decision);
    return {};
  });
  const { page } = fixture;
  try {
    const pending = STATES[0][1];
    await fixture.emit([pending], false, { pending_approval: pending, run: { run_id: "run", status: "paused" } });
    const shown = page.locator("#chat-pending-approval .approval-card");
    await expect(shown).toBeVisible();
    const buttons = shown.locator(".command-actions button");
    await buttons.nth(0).focus();
    const order = [];
    for (let step = 0; step < 3; step++) {
      order.push(await page.evaluate(() => document.activeElement?.textContent));
      await page.keyboard.press("Tab");
    }
    expect(order).toEqual(["Allow once", "For this chat", "Deny"]);
    await shown.locator(".approval-command-more").focus();
    await page.keyboard.press("Tab");
    expect(await page.evaluate(() => document.activeElement?.textContent)).toBe("Allow once");
    await buttons.nth(1).focus();
    await page.keyboard.press("Enter");
    await page.keyboard.press("Escape");
    await page.waitForTimeout(200);
    await expect(shown).toBeVisible();
    expect(decisions).toEqual([]);
    await buttons.nth(0).focus();
    await page.keyboard.press("Enter");
    await expect.poll(() => decisions).toEqual(["once"]);
  } finally {
    await fixture.context.close();
  }
});
