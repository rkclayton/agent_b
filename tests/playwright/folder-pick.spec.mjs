import { test, expect } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

for (const width of [240, 25]) test("folder selection and unsent drafts at " + width, async ({ browser }, info) => {
  const sessions = {};
  function add(folder, id, day, status = "idle") {
    sessions[id] = chat(id, { workspace: "C:/work/" + folder, last_activity: "2026-01-0" + day + "T00:00:00Z", run: { status, run_id: id } });
  }
  add("A", "new", 9); add("A", "active", 8, "running"); add("A", "asked", 2, "paused"); add("A", "older", 1, "paused");
  add("B", "recent", 9); add("B", "working", 7, "running"); add("B", "oldrun", 4, "running");
  add("C", "latest", 9); add("C", "old", 1);
  add("D", "four", 6); add("E", "five", 5);
  const fixture = await servePage({ selected: "five", state: { active: "five", sessions, config: { agents: [{ name: "agent_b" }] } },
    tree: { chats: Object.keys(sessions).map(id => ({id})) },
    storage: { "agentb.chat-list": { width, closedGroups: ["recent:c:/work/a", "recent:default"] } } });
  const page = await browser.newPage({ viewport: { width: 1280, height: 940 } });
  const selected = () => page.evaluate(async () => (await import("/static/js/bus.js")).store.selection.session_id);
  const heading = key => page.locator('.chat-list-folder[data-folder="' + (key === "default" ? key : "c:/work/" + key) + '"] > summary');
  const input = page.locator("#chat-task");
  try {
    await page.goto(fixture.url + "?setup=skip");
    await heading("a").waitFor({ timeout: 6000 });
    await input.fill("unsent in E");
    for (const [key, id] of Object.entries({ a: "asked", b: "working", c: "latest", d: "four", e: "five" })) {
      const h = heading(key);
      await h.click({ position: { x: 11, y: 12 }, timeout: 2000 });
      await expect.poll(selected, { timeout: 1500 }).toBe(id);
      await expect(h).toHaveAttribute("aria-expanded", "true");
      expect((await page.locator(".chat-list-panel").boundingBox()).width).toBe(width);
      await expect(input).toHaveValue(key === "e" ? "unsent in E" : "");
      if (key === "c") await input.fill("unsent in C");
    }
    await heading("e").press("Space");
    await expect(heading("e")).toHaveAttribute("aria-expanded", "false");
    await heading("default").press("Enter");
    await expect(heading("default")).toHaveAttribute("aria-expanded", "true");
    expect(await selected()).toBe("five");
    await heading("c").press("Enter");
    await expect(input).toHaveValue("unsent in C");
    await expect(heading("c")).toHaveAttribute("aria-expanded", "true");
    await page.screenshot({ path: info.outputPath("folders-" + width + ".png") });
  } finally { await page.close(); await fixture.close(); }
});

test("draft storage and an upload stay with the source chat through selection changes", async ({ browser }) => {
  const ids = Array.from({ length: 30 }, (_, i) => "draft-" + i);
  const sessions = Object.fromEntries(ids.map(id => [id, chat(id)]));
  const fixture = await servePage({ selected: ids[0], state: { sessions, active: ids[0] } });
  const page = await browser.newPage();
  try {
    await page.goto(fixture.url + "?setup=skip");
    await page.locator("#chat-task").waitFor();
    const held = await page.evaluate(async ids => {
      const { setSelection } = await import("/static/js/bus.js");
      const { input } = await import("/static/js/chat.js");
      const put = Storage.prototype.setItem;
      Storage.prototype.setItem = function(key, value) {
        if (key.startsWith("agentb.draft.")) throw new DOMException("fixture", "QuotaExceededError");
        return put.call(this, key, value);
      };
      try {
        for (const id of ids) {
          setSelection("agent_b", id);
          input.value = id + " ".repeat(4096);
        }
        return ids.map(id => { setSelection("agent_b", id); return input.value; });
      } finally { Storage.prototype.setItem = put; }
    }, ids);
    expect(held).toEqual(ids.map(id => id + " ".repeat(4096)));
    await page.route("**/api/attachments", route => route.fulfill({ json: { path: "fixture.txt", bytes: 1, sha256: "a".repeat(64) } }));
    const queues = await page.evaluate(async ids => {
      const { setSelection } = await import("/static/js/bus.js");
      const { queueFiles } = await import("/static/js/chat-composer.js");
      const { attachmentQueues } = await import("/static/js/chat.js");
      const upload = queueFiles([new File(["1"], "fixture.txt")]);
      setSelection("agent_b", ids[0]);
      await upload;
      return [attachmentQueues.get(ids.at(-1))?.[0]?.path, attachmentQueues.get(ids[0])?.length || 0];
    }, ids);
    expect(queues).toEqual(["fixture.txt", 0]);
  } finally { await page.close(); await fixture.close(); }
});

test("reload restores a running chat's draft and reading position", async ({ browser }) => {
  const rows = Array.from({ length: 50 }, (_, i) => ({ key: "message:" + i, type: "user", text: "Reply " + i }));
  const active = chat("active", { chat: rows, history_total: 50, history_end: 50, run: { status: "running", run_id: "continue" } });
  const fixture = await servePage({ selected: active.id, state: { active: active.id, sessions: { active } } });
  const page = await browser.newPage();
  const input = page.locator("#chat-task"), log = page.locator("#chat-log");
  try {
    await page.goto(fixture.url + "?setup=skip");
    await input.fill("continue from this draft");
    await expect(log).toContainText("Reply 49");
    await log.hover();
    await page.mouse.wheel(0, -700);
    await expect.poll(() => page.evaluate(() => sessionStorage.getItem("agentb.reading"))).toBeTruthy();
    const top = await log.evaluate(el => el.scrollTop);
    expect(top).toBeGreaterThan(0);
    await page.reload();
    await expect(input).toHaveValue("continue from this draft");
    await expect.poll(() => log.evaluate(el => el.scrollTop)).toBeCloseTo(top, -1);
    expect(await page.evaluate(async () => (await import("/static/js/bus.js")).store.sessions.active.run.status)).toBe("running");
    await input.press("Escape");
    await page.reload();
    await expect(input).toHaveValue("");
  } finally { await page.close(); await fixture.close(); }
});
