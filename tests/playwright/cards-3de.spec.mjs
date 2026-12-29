// item 3de, docs/CARDS.md: the compaction card says how much room there is and does nothing by
// itself, and one card of every kind passes the layout rules at both ends of the window sizes.
import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const web = fileURLToPath(new URL("../../web/", import.meta.url));

async function open(browser, { width = 1280, height = 860, model = {}, health = {}, models = {} } = {}) {
  const context = await browser.newContext({ viewport: { width, height } }), page = await context.newPage(), posts = [];
  const id = models.id || "fixture";
  const connections = [{ id, model: "My model", context: { n_ctx: 32000 }, ...model }];
  const state = { sessions: { one: { schema_version: 1, complete: true, id: "one", label: "Build report", agent_id: "agent_b", role: "b", runnable: true, connection_id: id, run: { status: "idle", last_run_id: "run" }, activity: {}, chat: [], cursor: { generation: "one", offset: 0 } } },
    connections, connection_health: { [id]: health }, model_states: models.id ? { [id]: { connection_id: id, state: "running" } } : {}, config: { agents: [{ name: "agent_b" }], connections } };
  await context.addInitScript((state) => {
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "one", surface: { kind: "chat", key: "one" } }));
    globalThis.EventSource = class { constructor() { setTimeout(() => { for (const fn of this.on || []) fn({ data: JSON.stringify({ type: "snapshot", data: state }) }); }); } addEventListener(type, fn) { if (type === "snapshot") (this.on ||= []).push(fn); } close() {} };
  }, state);
  await page.route("**/*", (route) => {
    const request = route.request(), path = new URL(request.url()).pathname;
    if (path === "/chat") return route.fulfill({ contentType: "text/html", body: readFileSync(`${web}index.html`, "utf8") });
    if (!path.startsWith("/api/")) return route.fulfill({ path: web + path.replace(/^\/static\//, "") });
    if (request.method() === "POST" && /config|model/.test(path)) posts.push([path, request.postDataJSON()]);
    return route.fulfill({ json: path === "/api/model/larger" ? { n_ctx: 96000 } : {} });
  });
  await page.goto("http://cards.test/chat?setup=skip&session=one");
  await expect(page.locator("#chat-agent-choice")).toContainText("My model");
  const mount = (make, argument) => page.evaluate(async ({ make, argument }) => {
    const load = (name) => import(`/static/js/${name}.js`), node = await (0, eval)(`(${make})`)(load, argument);
    if (node) { const holder = document.createElement("div"); holder.append(node); document.querySelector("#chat-log").replaceChildren(holder); }
  }, { make: String(make), argument });
  const compacted = () => mount(async (load) => {
    const { store } = await load("bus"), work = await load("chat-work"), session = Object.values(store.sessions)[0];
    for (let n = 1; n < 4; n++) work.observeCompactionAdvice(session, { event: { type: "compaction", seq: n, ts: new Date(Date.now() - 420000 + n * 120000).toISOString() } });
    return work.compactionAdvice.get(session.id).node;
  });
  return { context, page, posts, mount, compacted, card: page.locator("[data-card=advice]") };
}

const rows = (card) => card.locator(".card-rows").evaluate((list) => [...list.children].map((node) => node.textContent));
const numbers = (set, limit) => ["This model is set to", set, "The most it can use", limit];
const server = (window, model_max, extra = {}) => ({ lamp: "ready", window, window_current: true, model_max, ...extra });

for (const [name, setup, facts, note, buttons, press, sent] of [
  ["room below the server's window", { health: server(64000, 128000) }, numbers("32,000", "64,000"), "", ["Set to 64,000", "Don't show again", "Not now"], "Set to 64,000",
    [["/api/config", { connections: [{ id: "fixture", context: { n_ctx: 64000 } }] }]]],
  ["window reached, the model supports more", { model: { context: { n_ctx: 64000 } }, health: server(64000, 128000) }, numbers("64,000", "64,000"), "The model supports more. Change it where its server is started.", ["Don't show again", "Not now"]],
  ["small viewport", { width: 390, height: 844, health: server(64000, 128000) }, numbers("32,000", "64,000"), "", ["Set to 64,000", "Don't show again", "Not now"]],
  ["last verified window", { health: server(64000, 128000, { window_current: false }) }, numbers("32,000", "64,000"), "", ["Set to 64,000", "Don't show again", "Not now"]],
  ["model maximum only", { health: server(0, 128000) }, numbers("32,000", "128,000"), "", ["Set to 128,000", "Don't show again", "Not now"]],
  ["an installed model that fits a larger size", { models: { id: "installed-local" }, health: server(32000, 128000, { larger_window: 96000 }) }, numbers("32,000", "32,000"), "", ["Restart at 96,000", "Don't show again", "Not now"], "Restart at 96,000",
    [["/api/model/larger", { connection_id: "installed-local" }], ["/api/config", { connections: [{ id: "installed-local", context: { n_ctx: 96000 } }] }]]],
]) test(`3de compaction card: ${name}`, async ({ browser }, testInfo) => {
  const f = await open(browser, setup);
  try {
    await f.compacted();
    await expect(f.card.locator(".command-say")).toHaveText("Compacted 3 times in 4 minutes");
    expect(await rows(f.card)).toEqual(facts);
    expect(auditLayoutSnapshot(await f.page.evaluate(collectLayoutSnapshot,"[data-card=advice]"))).toEqual([]);
    if (note) await expect(f.card.locator(".card-note")).toHaveText(note); else await expect(f.card.locator(".card-note")).toHaveCount(0);
    await expect(f.card.locator("button")).toHaveText(buttons);
    await f.page.screenshot({ path: testInfo.outputPath("compaction.png") });
    await f.page.waitForTimeout(300);
    expect(f.posts, "it changed something before the button was pressed").toEqual([]);
    await f.card.getByRole("button", { name: press || "Not now" }).click();
    await expect(f.card).toHaveCount(0);
    expect(f.posts).toEqual(sent || []);
  } finally { await f.context.close(); }
});

const drawn = {
  permission: async (load) => (await load("approval")).createApprovalCard(document, { event: { data: { call_id: "c", name: "shell", args: { command: "git status\ngit diff\ngit log\ngit show", purpose: "Check which files changed." }, standing_grant: { kind: "command", subject: "git" } } } }, { decide() {} }),
  question: async (load) => (await load("approval")).createApprovalCard(document, { event: { data: { call_id: "c", kind: "question", question: "Which database should the report read?", choices: ["The reporting replica", "Production"] } } }, { decide() {} }),
  advice: async (load) => (await load("chat-work")).modelAdviceCard({ say: "This chat's model isn't answering", rows: [["Not answering", "My model"], ["Ready", "Studio qwen"]], no: "Wait", key: "layout", primary: { label: "Switch to Studio qwen", run() {} } }),
  stop: async (load) => (await load("card")).createCard(document, { kind: "stop", who: "agent_b stopped", say: "The model's reply ended before completion.", box: { note: "Finished work is kept." }, actions: [{ label: "Continue", tone: "go", run() {} }] }),
  confirm: async (load) => { void (await load("card")).requestConfirmation("Delete Writer?", { detail: "3 notes and 2 stored records.", danger: true, confirmLabel: "Delete agent and its data", also: "Delete agent", checkLabel: "Also delete 1 shared chat" }); },
  dialog: async (load) => { (await load("feedback")).openFeedback({ target: { session_id: "one", entry_key: "e" }, label: "" }, document.body, "positive"); },
};
for (const [width, height] of [[1280, 860], [304, 560]]) test(`3de one card of every kind fits at ${width}`, async ({ browser }, testInfo) => {
  test.setTimeout(120_000);
  const f = await open(browser, { width, height });
  try {
    if (width === 304) await f.page.evaluate(() => { document.body.classList.add("chat-list-hidden"); document.body.classList.remove("chat-list-visible"); for (const node of document.querySelectorAll(".chat-list-panel,.chat-list-handle")) node.hidden = true; });
    for (const [kind, make] of Object.entries(drawn)) {
      await f.mount(make);
      const card = f.page.locator(`[data-card=${kind}]`);
      await expect(card).toBeVisible();
      expect.soft(auditLayoutSnapshot(await f.page.evaluate(collectLayoutSnapshot, `[data-card=${kind}]`)), kind).toEqual([]);
      const row = await card.locator(".command-actions").evaluate((node) => ({ tones: [...node.children].map((child) => child.className), right: node.getBoundingClientRect().right - node.lastElementChild.getBoundingClientRect().right }));
      expect.soft(row.tones[0], `${kind}: the main choice is first`).toMatch(/go|danger/);
      expect.soft(row.tones.slice(1).join(" "), `${kind}: one main choice`).not.toMatch(/go|danger/);
      if (row.tones.at(-1) === "no") expect.soft(row.right, `${kind}: the refusal is at the right`).toBeLessThan(1);
      await f.page.screenshot({ path: testInfo.outputPath(`${kind}-${width}.png`) });
      if (kind === "confirm" || kind === "dialog") { await f.page.keyboard.press("Escape"); await expect(card).toHaveCount(0); }
    }
  } finally { await f.context.close(); }
});

for (const [name, setup] of [
  ["at the limit", { health: server(32000, 32000) }],
  ["above the limit", { health: server(16000, 32000) }],
  ["unreported limit", { health: { lamp: "ready" } }],
  ["managed without a larger size", { models: { id: "installed-local" }, health: server(32000, 128000) }],
]) test(`768 no compaction suggestion when ${name}`, async ({ browser }) => {
  const f = await open(browser, setup);
  try {
    await f.compacted();
    await expect(f.card).toHaveCount(0);
    expect(f.posts).toEqual([]);
  } finally { await f.context.close(); }
});
