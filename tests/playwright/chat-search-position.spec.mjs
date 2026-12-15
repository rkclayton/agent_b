import { readFile, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { fileURLToPath } from "node:url";
import { expect, test } from "@playwright/test";

const web = new URL("../../web/", import.meta.url);
const html = await readFile(new URL("index.html", web), "utf8");

async function fixture(page, origin = "http://localhost:59999") {
  const start = Date.UTC(2026, 0, 15);
  const sessions = Object.fromEntries(Array.from({ length: 65 }, (_, index) => {
    const id = `chat-${index}`, at = new Date(start - index * 60000).toISOString();
    return [id, { id, label: `Chat ${index}`, created_at: at, last_activity: at, role: "b",
      runnable: true, chat: [], messages: [], run: { status: "idle" } }];
  }));
  const rows = Array.from({ length: 120 }, (_, index) => ({
    key: `message:row-${index}`, type: "user", text: index === 26 || index === 102 ? "Identical phrase" : `Retained entry ${index}`,
  }));
  Object.assign(sessions["chat-5"], { history_start: 70, history_end: 120, history_total: 120, chat: rows.slice(70) });
  const snapshot = () => ({ sessions, connections: [], config: { agents: [{ name: "agent_b" }] } });
  await page.addInitScript(({ data }) => {
    class Events {
      listeners = new Map();
      constructor() {
        window.fixtureEvent = (type, event) => this.listeners.get(type)?.({ data: JSON.stringify(event) });
        setTimeout(() => window.fixtureEvent("snapshot", { type: "snapshot", data }));
      }
      addEventListener(type, handler) { this.listeners.set(type, handler); }
      close() {}
    }
    globalThis.EventSource = Events;
    globalThis.chrome = { webview: {} };
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "chat-0" }));
  }, { data: snapshot() });
  const tree = () => ({ folders: ["Work"], chats: Object.values(sessions).map(chat => ({ id: chat.id, name: chat.label, last_activity: chat.last_activity })) });
  await page.route("**/*", async route => {
    const url = new URL(route.request().url());
    const json = value => route.fulfill({ json: value });
    if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: html });
    if (url.pathname === "/api/state") return json(snapshot());
    if (url.pathname === "/api/chats/tree") return json(tree());
    if (url.pathname === "/api/chats/search") return json({ matches: url.searchParams.get("q") === "Identical"
      ? [{ id: "chat-5", line: "Identical phrase", message_id: "row-26", entry_key: "message:row-26" }] : [] });
    if (url.pathname === "/api/sessions/chat-5/history") {
      const before = url.searchParams.has("entry_key") ? 50 : Number(url.searchParams.get("before") || rows.length);
      const start = Math.max(0, before - 50);
      return json({ start, before, total: rows.length, chat: rows.slice(start, before) });
    }
    if (url.pathname.startsWith("/api/")) return json({});
    return route.fulfill({ path: fileURLToPath(new URL(url.pathname.replace(/^\/static\//, ""), web)) });
  });
  await page.goto(`${origin}/chat?setup=skip&session=chat-0`, { waitUntil: "domcontentloaded" });
  const push = async (type, data) => page.evaluate(({ type, data }) => window.fixtureEvent(type, { type, data }), { type, data });
  await expect(page.getByRole("button", { name: "View all", exact: true })).toBeVisible();
  const win = page.locator(".chats-window");
  return {
    win, search: win.getByRole("searchbox"), list: win.locator(".chats-window-list"),
    row: id => win.locator(`.chats-window-row[data-session="chat-${id}"]`),
    open: () => page.getByRole("button", { name: "View all", exact: true }).click(),
    update: () => push("snapshot", snapshot()), push, sessions,
  };
}

test("View all keeps a visible row menu through scrolling and refresh", async ({ page }) => {
  const app = await fixture(page);
  await app.open();
  await app.row(5).getByRole("button", { name: "Chat 5 menu" }).click();
  await page.keyboard.press("ArrowDown");
  const pin = app.row(5).getByRole("button", { name: "Add to category…", exact: true });
  await expect(pin).toBeFocused();
  await app.list.evaluate(list => { list.scrollTop = 60; });
  app.sessions["chat-35"].label = "Updated chat";
  await app.update();
  await expect(pin).toBeFocused();
  expect(await app.list.evaluate(list => list.scrollTop)).toBe(60);
  await app.list.evaluate(list => { list.scrollTop = 420; });
  await expect(pin).toBeHidden();
  await expect(app.search).toBeFocused();
});

test("View all selects by chat identity across reorder and resets missing anchors", async ({ page }) => {
  const app = await fixture(page);
  await app.open();
  await app.row(2).getByRole("checkbox").check();
  await page.keyboard.press("Escape");
  await app.open();
  await app.row(5).getByRole("checkbox").click({ modifiers: ["Shift"] });
  await expect(app.win.getByText("1 selected")).toBeVisible();
  app.sessions["chat-5"].last_activity = "2026-02-01T00:00:00Z";
  await app.update();
  await expect(app.win.locator(".chats-window-row").first()).toHaveAttribute("data-session", "chat-5");
  await app.row(2).getByRole("checkbox").click({ modifiers: ["Shift"] });
  await expect(app.row(0).getByRole("checkbox")).toBeChecked();
  await expect(app.row(6).getByRole("checkbox")).not.toBeChecked();
  delete app.sessions["chat-2"];
  await app.update();
  await app.push("chat.list.patch", { operation: "delete" });
  await expect(app.row(2)).toHaveCount(0);
  await app.row(8).getByRole("checkbox").click({ modifiers: ["Shift"] });
  await expect(app.row(7).getByRole("checkbox")).not.toBeChecked();
  await app.search.fill("Chat 1");
  await app.row(10).getByRole("checkbox").click({ modifiers: ["Shift"] });
  await expect(app.win.getByText("1 selected")).toBeVisible();
});

test("In messages lands on the older matching entry and holds its position", async ({ page }) => {
  const app = await fixture(page);
  await app.open();
  await app.search.fill("Identical");
  await app.win.getByRole("button", { name: /Identical phrase/ }).click();
  const target = page.locator('[data-entry-key="message:row-26"]');
  await expect(target).toHaveAttribute("data-search-hit", "");
  const start = (await target.boundingBox()).y;
  await app.push("projection.patch", { schema_version: 1, session_id: "chat-5", transient: true,
    operations: [{ op: "append", path: "/chat", value: { key: "message:live", type: "user", text: "New activity" } }] });
  await expect.poll(async () => (await target.boundingBox()).y).toBe(start);
  await expect(page.locator("#chat-jump")).toBeVisible();
  await expect(target).not.toHaveAttribute("data-search-hit", "", { timeout: 4500 });
});

test("Ctrl+K preserves the search, selection and scroll of an open View all", async ({ page }) => {
  const app = await fixture(page);
  await page.keyboard.press("Control+k");
  await app.search.fill("Chat");
  await app.row(12).getByRole("checkbox").check();
  await app.list.evaluate(list => { list.scrollTop = 150; });
  await page.keyboard.press("Control+k");
  await expect(app.search).toBeFocused();
  await expect(app.search).toHaveValue("Chat");
  await expect(app.win.getByText("1 selected")).toBeVisible();
  expect(await app.list.evaluate(list => list.scrollTop)).toBe(150);
});

test("Escape from a row menu over Settings closes one layer and returns focus", async ({ page }) => {
  const app = await fixture(page);
  await page.getByRole("button", { name: "Chat menu" }).click();
  await page.getByRole("button", { name: "Settings", exact: true }).click();
  const settingsOpener = page.locator(".settings-nav button.selected");
  await expect(settingsOpener).toBeFocused();
  await page.keyboard.press("Control+k");
  await expect(app.search).toBeFocused();
  const more = app.row(0).getByRole("button", { name: "Chat 0 menu" });
  await more.focus();
  await page.keyboard.press("Enter");
  await page.keyboard.press("ArrowDown");
  await expect(app.row(0).getByRole("button", { name: "Add to category…", exact: true })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(more).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(app.win).toBeHidden();
  await expect(settingsOpener).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(settingsOpener).toBeHidden();
  await app.open();
  await expect(app.search).toBeFocused();
});

test("View all stays within its layout at the three standard sizes", async ({ page }) => {
  const app = await fixture(page);
  await app.open();
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await expect(app.row(0)).toBeVisible();
    await expect.poll(() => app.list.evaluate(list =>
      list.querySelectorAll(".chats-window-row").length >= Math.ceil(list.clientHeight / 28))).toBe(true);
    const measured = await app.win.evaluate(sheet => {
      const box = sheet.getBoundingClientRect();
      const search = sheet.querySelector(".chats-window-search").getBoundingClientRect();
      const head = sheet.querySelector(".chats-window-table-head").getBoundingClientRect();
      const list = sheet.querySelector(".chats-window-list");
      const rows = list.querySelectorAll(".chats-window-row");
      const first = rows[0].getBoundingClientRect();
      const next = rows[1].getBoundingClientRect();
      return { left: box.left, top: box.top, right: box.right, bottom: box.bottom,
        rowHeight: first.height, gap: next.top - first.bottom, searchBelowTop: search.top >= box.top,
        rowBelowHead: first.top >= head.bottom, listHeight: list.clientHeight, widthFits: list.scrollWidth <= list.clientWidth + 1 };
    });
    expect(measured).toMatchObject({ rowHeight: 28, gap: 0, searchBelowTop: true, rowBelowHead: true, widthFits: true });
    expect(measured.left).toBeGreaterThanOrEqual(0);
    expect(measured.top).toBeGreaterThanOrEqual(0);
    expect(measured.right).toBeLessThanOrEqual(width);
    expect(measured.bottom).toBeLessThanOrEqual(height);
    expect(measured.listHeight).toBeGreaterThan(28);
    await page.screenshot({ path: test.info().outputPath(`view-all-${width}x${height}.png`) });
    const trigger = app.row(0).getByRole("button", { name: "Chat 0 menu" });
    await trigger.click();
    const menu = app.row(0).locator(".chat-list-row-menu");
    const anchor = await trigger.boundingBox(), popup = await menu.boundingBox();
    expect(Math.abs(popup.x + popup.width - anchor.x - anchor.width)).toBeLessThanOrEqual(2);
    expect(popup.y).toBeGreaterThanOrEqual(0);
    expect(popup.y + popup.height).toBeLessThanOrEqual(height);
    await page.screenshot({ path: test.info().outputPath(`view-all-menu-${width}x${height}.png`) });
    await page.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
  }
});

test("two busy chats retain turn activity and compaction position across a replay", async ({ page }) => {
  const app = await fixture(page);
  const ids = ["chat-0", "chat-1"], patches = [], prepared = {}, navigation = [];
  const log = page.locator("#chat-log");
  for (const id of ids) {
    const session = app.sessions[id];
    session.cursor = { generation: `${id}.jsonl`, offset: 1 };
    prepared[id] = structuredClone(session);
  }
  await app.update();
  const append = async (id, entry, run = null) => {
    const session = app.sessions[id];
    const cursor = { ...session.cursor, offset: session.cursor.offset + 1 };
    const operations = [{ op: "append", path: "/chat", value: entry }];
    if (run) operations.push({ op: "set", path: "/run", value: run });
    const patch = { schema_version: 1, session_id: id, previous_cursor: session.cursor, cursor, operations };
    patches.push(patch);
    session.cursor = cursor;
    session.chat.push(entry);
    if (run) session.run = run;
    await app.push("projection.patch", patch);
    return patch;
  };
  const open = async (index) => {
    await app.open();
    const button = app.row(index).getByRole("button", { name: `Chat ${index}`, exact: true });
    await button.evaluate((node, id) => {
      node.addEventListener("click", () => {
        const start = performance.now();
        window.fixtureNavigation = new Promise(resolve => {
          let firstSelection;
          const sample = (at) => {
            const elapsed = at - start;
            const selection = JSON.parse(sessionStorage.getItem("agentb.selection"));
            if (selection.session_id === id && firstSelection === undefined) firstSelection = elapsed;
            if (document.querySelector(`[data-entry-key="${id}-user-1"]`) || elapsed > 1000) resolve({ firstSelection, firstContent: elapsed });
            else requestAnimationFrame(sample);
          };
          requestAnimationFrame(sample);
        });
      }, { once: true, capture: true });
    }, ids[index]);
    await button.click();
    const timing = await page.evaluate(() => window.fixtureNavigation);
    expect(timing.firstSelection).toBeLessThan(100);
    expect(timing.firstContent).toBeLessThan(1000);
    navigation.push({ id: ids[index], ...timing });
  };
  for (const turn of [1, 2]) {
    const run = id => `${id}-run-${turn}`;
    for (const id of ids) await append(id, { type: "user", key: `${id}-user-${turn}`, text: `${id} task ${turn}` }, { status: "running", run_id: run(id) });
    for (let index = 0; index < 53; index++) {
      for (const id of ids) {
        const key = `${run(id)}-tool-${index}`;
        await append(id, { type: "tool", key, callID: key, run_id: run(id), name: "read_file", args: { path: `${key}.txt` }, result: { ok: true, ms: 10 } });
        if (turn === 1 && index === 25) {
          const data = id === ids[0]
            ? { kind: "prune", before: 24000, after: 6000, pruned_results: 17, pruned_tokens: 18000, time: { worked_ms: 10000 } }
            : { kind: "fresh", before: 24000, after: 24000, fallback_reason: "refusal", duration_ms: 417 };
          const patch = await append(id, { type: "notice", key: `${id}-compaction`, run_id: run(id), event: { type: "compaction", data } });
          await app.push("projection.patch", patch);
        }
      }
      if (turn === 1 && index === 26) {
        await open(1);
        await expect(log).toContainText("chat-1 task 1");
        await expect(log).toContainText("summary refused · 24000 → 24000 tokens");
        await expect(log).not.toContainText("chat-0 task 1");
      }
    }
    for (const id of ids) await append(id, { type: "agent", key: `${run(id)}-answer`, run_id: run(id), text: `${id} answer ${turn}`, done: true }, { status: "idle" });
  }
  await app.push("projection.patch", patches[0]);
  const rootKeys = () => log.locator(":scope > [data-entry-key]").evaluateAll(nodes => nodes.map(node => node.dataset.entryKey));
  const expected = id => [`${id}-user-1`, `response:run:${id}-run-1`, `${id}-compaction`, `response:run:${id}-run-1:${id}-compaction`, `${id}-user-2`, `response:run:${id}-run-2`];
  for (const index of [1, 0]) {
    const id = ids[index];
    if (index === 0) await open(index);
    await expect.poll(rootKeys).toEqual(expected(id));
    const compaction = log.locator(`[data-entry-key="${id}-compaction"]`);
    await expect(compaction).toHaveCount(1);
    await expect(compaction.locator(".chat-work-time")).toHaveText(index === 0 ? "" : "417 ms");
    const summaries = log.locator(".chat-work-summary-toggle");
    await expect(summaries).toHaveCount(3);
    for (const [position, steps] of [26, 27, 53].entries()) await expect(summaries.nth(position)).toContainText(`read ${steps} files`);
    await summaries.last().click();
    await expect(summaries.last()).toHaveAttribute("aria-expanded", "true");
    await app.update();
    await expect.poll(rootKeys).toEqual(expected(id));
    await expect(summaries.last()).toHaveAttribute("aria-expanded", "true");
  }
  const replay = { initial: prepared, patches, reopened: Object.fromEntries(ids.map(id => [id, app.sessions[id]])), expected: Object.fromEntries(ids.map(id => [id, expected(id)])), navigation };
  await writeFile(test.info().outputPath("paired-chat-replay.json"), JSON.stringify(replay));
});

test("repeated successful work regroups live and retained steps without closing details", async ({ page }) => {
  const app = await fixture(page);
  const session = app.sessions["chat-0"];
  const runID = "repeat-run";
  session.run = { status: "running", run_id: runID };
  session.activity = { stage: "call_model", stage_state: "enter", started_at: Date.now(), stream: { total_chars: 15, reasoning_chars: 15 } };
  session.cursor = { generation: "repeat.jsonl", offset: 1 };
  session.chat = [
    { type: "user", key: "repeat-user", text: "Review the recorded edits." },
    { type: "agent", key: "repeat-prose", run_id: runID, text: "Updated the drawing script.", done: true },
  ];
  const edit = (index, path = "first/cat-draw.ps1", ok = true) => ({
    type: "tool", key: `repeat-edit-${index}`, run_id: runID, name: "edit_file", args: { path },
    result: { ok, ms: 100 + index }, content: `Edit result ${index}`,
  });
  const append = async (...entries) => {
    const previous = session.cursor;
    session.cursor = { ...previous, offset: previous.offset + entries.length };
    session.chat.push(...entries);
    await app.push("projection.patch", { schema_version: 1, session_id: session.id, previous_cursor: previous, cursor: session.cursor,
      operations: entries.map(value => ({ op: "append", path: "/chat", value })) });
  };
  await app.update();
  await append(edit(1));
  const work = page.locator(".chat-work-fold");
  const repeats = work.locator(".chat-work-repeat");
  const toggle = work.locator(".chat-work-summary-toggle");
  await expect(toggle).toContainText("thinking");
  await expect(toggle).toContainText("last edited cat-draw.ps1");
  await toggle.click();
  const single = work.getByRole("button", { name: "Edited cat-draw.ps1 101 ms" });
  await expect(repeats).toHaveCount(0);
  await single.click();
  await expect(work.locator(".tool-detail")).toContainText("Edit result 1");
  await append(...[2, 3, 4, 5].map(index => edit(index)));
  const first = repeats.first();
  await expect(first.locator("summary")).toContainText("Edited cat-draw.ps1 5 times");
  await expect(first).toHaveAttribute("open", "");
  await expect(first.locator(".tool-ms")).toHaveText(["101 ms", "102 ms", "103 ms", "104 ms", "105 ms"]);
  await expect(first.locator(".tool-detail")).toContainText("Edit result 1");
  await append(edit(6));
  await expect(first.locator("summary")).toContainText("Edited cat-draw.ps1 6 times");

  const other = "second/cat-draw.ps1";
  await append(
    { type: "agent", key: "repeat-thought", run_id: runID, reasoning: "Checked the next changes.", reasoningTokens: 6, done: true },
    edit(7, other), edit(8, other), edit(9, other, false), edit(10, other),
    { type: "notice", key: "repeat-notice", run_id: runID, event: { type: "model.retry", data: { reason: "announced_action" } } },
    edit(11, other), edit(12, other),
  );
  await expect(repeats.locator("summary > .chat-work-phrase")).toHaveText([
    "Edited cat-draw.ps1 6 times", "Edited cat-draw.ps1 2 times", "Edited cat-draw.ps1 2 times",
  ]);
  await expect(work.locator(".tool-tick.alarm")).toContainText("Failed · Edited cat-draw.ps1");
  const second = repeats.nth(1);
  await second.locator("summary").focus();
  await page.keyboard.press("Enter");
  await expect(second).toHaveAttribute("open", "");
  await expect(first).toHaveAttribute("open", "");
  const third = repeats.last();
  const anchor = third.locator("summary");
  await anchor.click();
  await expect(third.locator(".tool-ms")).toHaveText(["111 ms", "112 ms"]);
  const before = await anchor.evaluate(node => node.getBoundingClientRect().top);
  await append(edit(13, other));
  await expect(anchor).toContainText("Edited cat-draw.ps1 3 times");
  await expect(anchor).toBeFocused();
  await expect(first).toHaveAttribute("open", "");
  await expect(second).toHaveAttribute("open", "");
  expect(Math.abs(await anchor.evaluate(node => node.getBoundingClientRect().top) - before)).toBeLessThanOrEqual(1);

  session.run = { status: "idle" };
  await page.reload({ waitUntil: "domcontentloaded" });
  await expect(page.getByRole("button", { name: "View all", exact: true })).toBeVisible();
  await app.update();
  await expect(toggle).not.toContainText(/\d+ steps? ·/);
  await toggle.click();
  await expect(repeats.locator("summary > .chat-work-phrase")).toHaveText([
    "Edited cat-draw.ps1 6 times", "Edited cat-draw.ps1 2 times", "Edited cat-draw.ps1 3 times",
  ]);
  await expect(work.locator(".chat-work-rows > *").locator(".chat-work-phrase").filter({ hasText: "Continued once" })).toHaveCount(1);
  await third.locator("summary").click();
  await expect(third.locator(".tool-ms")).toHaveText(["111 ms", "112 ms", "113 ms"]);
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    if (width === 304) {
      const edge = await page.locator(".chat-list-resize").boundingBox();
      await page.mouse.move(edge.x + edge.width / 2, edge.y + edge.height / 2);
      await page.mouse.down();
      await page.mouse.move(0, edge.y + edge.height / 2);
      await page.mouse.up();
    }
    await anchor.scrollIntoViewIfNeeded();
    const layout = await anchor.evaluate(node => {
      const log = document.querySelector("#chat-log"), phrase = node.querySelector(".chat-work-phrase");
      const reference = document.createElement("span");
      reference.style.color = "var(--signal)";
      node.append(reference);
      const green = getComputedStyle(node).color === getComputedStyle(reference).color;
      reference.remove();
      return { green, paneSpill: log.scrollWidth - log.clientWidth, textSpill: phrase.scrollWidth - phrase.clientWidth };
    });
    expect(layout).toEqual({ green: true, paneSpill: 0, textSpill: 0 });
    await page.screenshot({ path: test.info().outputPath(`repeat-${width}x${height}.png`) });
  }
});

test("recorded sources and declared outputs stay with their reply after reopening", async ({ page }) => {
  const report = createServer((request, response) => {
    if (!request.url.startsWith("/api/files/report.xlsx?")) { response.writeHead(404).end(); return; }
    response.writeHead(200, { "Content-Type": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "Content-Length": 16 });
    response.end(request.method === "HEAD" ? undefined : "Fixture workbook");
  });
  await new Promise(resolve => report.listen(0, "127.0.0.1", resolve));
  const app = await fixture(page, `http://127.0.0.1:${report.address().port}`);
  page.once("close", () => report.close());
  const id = "chat-0", run_id = "research-run";
  const log = page.locator("#chat-log");
  const result = (key, name, args, metadata) => ({ type: "tool", key, callID: key, name, run_id, args, result: { ok: true, ...metadata } });
  const contents = "First line\nRecorded evidence\nLast line\n";
  await page.route("**/api/files/notes.txt?*", route => route.fulfill({ contentType: "text/plain", body: contents }));
  await page.route("**/api/files/report.xlsx?*", route => route.continue());
  app.sessions[id].chat = [
    { type: "user", key: "research-task", text: "Find evidence" },
    result("fetch-one", "fetch_url", { url: "https://first.example.test/start" }, { url: "https://first.example.test/start", final_url: "https://first.example.test/final", status: 200 }),
    result("fetch-two", "fetch_url", { url: "https://second.example.test/page" }, { url: "https://second.example.test/page", status: 200 }),
    result("read-notes", "read_file", { path: "notes.txt" }, {}),
    result("write-report", "shell", { deliverables: ["report.xlsx", "intermediate.txt"] }, { files: [{ path: "report.xlsx", bytes: 16 }] }),
    result("repeat-report", "run_script", { deliverables: ["report.xlsx"] }, { files: [{ path: "report.xlsx", bytes: 16 }] }),
    { type: "agent", key: "research-answer", run_id, done: true, text: "Two findings [1] and [2], plus notes [3]. Unverified [4].\n\n[1] First source — https://first.example.test/start\n[2] Second source — https://second.example.test/page\n[3] Notebook — notes.txt#L2\n[4] Unknown — https://unknown.example.test/page" },
    { type: "user", key: "plain-task", text: "Another question" },
    { type: "agent", key: "plain-answer", run_id: "plain-run", done: true, text: "Plain words [1].\n\n[1] Do not reuse — https://first.example.test/start" },
  ];
  await app.update();
  const answer = log.locator('[data-entry-key="research-answer"]');
  const firstCard = log.locator('#chat-source-research-answer-1');
  const secondCard = log.locator('#chat-source-research-answer-2');
  const first = firstCard.locator('a');
  const second = secondCard.locator('a');
  await answer.getByRole("link", {name:"[1]",exact:true}).click();
  await expect(firstCard).toHaveAttribute("open","");
  await expect(first).toHaveAttribute("href", "https://first.example.test/final");
  await secondCard.locator('summary').click();
  await expect(second).toHaveAttribute("href", "https://second.example.test/page");
  await page.context().route("https://second.example.test/page", route => route.fulfill({ contentType: "text/plain", body: "Second page fixture" }));
  const popup = page.waitForEvent("popup");
  await second.click();
  const opened = await popup;
  await expect(opened.locator("body")).toContainText("Second page fixture");
  await opened.close();
  await expect(log.locator("#chat-source-research-answer-4")).toContainText("Link, not read");
  const localCard = log.locator('#chat-source-research-answer-3');
  await localCard.locator("summary").click();
  const local = localCard.locator("a");
  await local.focus();
  await page.keyboard.press("Enter");
  const preview = page.getByRole("dialog", { name: "notes.txt" });
  await expect(preview.locator("mark")).toContainText("2  Recorded evidence");
  await page.keyboard.press("Escape");
  await expect(local).toBeFocused();
  const file = log.locator('.chat-delivered-files [download="report.xlsx"]');
  await expect(file).toHaveCount(1);
  const downloading = page.waitForEvent("download");
  await file.click();
  const download = await downloading;
  expect(download.suggestedFilename()).toBe("report.xlsx");
  expect(await readFile(await download.path(), "utf8")).toBe("Fixture workbook");
  await expect(log).not.toContainText("intermediate.txt");
  await expect(log.locator("#chat-source-plain-answer-1")).toContainText("Link, not read");
  await app.open();
  await app.row(1).getByRole("button", { name: "Chat 1", exact: true }).click();
  await expect(first).toHaveCount(0);
  await app.open();
  await app.row(0).getByRole("button", { name: "Chat 0", exact: true }).click();
  await expect(first).toHaveAttribute("href", "https://first.example.test/final");
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await page.evaluate(visible => {
      const panel = document.querySelector(".chat-list-panel"), handle = document.querySelector(".chat-list-handle");
      panel.hidden = !visible;
      handle.hidden = visible;
      document.body.classList.toggle("chat-list-visible", visible);
      document.body.classList.toggle("chat-list-hidden", !visible);
    }, width > 360);
    if (await secondCard.getAttribute("open") === null) await secondCard.locator("summary").click();
    await second.scrollIntoViewIfNeeded();
    const box = await second.boundingBox();
    expect(box.x + box.width).toBeLessThanOrEqual(width);
    await page.screenshot({ path: test.info().outputPath(`research-and-deliverables-${width}x${height}.png`) });
  }
});

test("artifact previews and ordinary tables stay inside the centered chat column", async ({ page }) => {
  const app = await fixture(page);
  const log = page.locator("#chat-log"), composer = page.locator("#chat-composer");
  const id = "chat-0", run_id = "artifact-run";
  const paths = ["report.csv", "model.xlsx", "document.pdf", "details.json", "raw.dat"];
  const pdfImage = async index => {
    const captured = `logs/evidence/rel-1.62.350/pdf/rendered-page-${index}.png`;
    return (await readFile(captured).catch(() => readFile(new URL("../../internal/ocr/testdata/setup-screen.png", import.meta.url)))).toString("base64");
  };
  const png = await Promise.all([pdfImage(1), pdfImage(2)]);
  await page.route("**/api/files/**", async route => {
    const address = new URL(route.request().url());
    const name = address.pathname.split("/").at(-1);
    if (!address.searchParams.has("preview")) return route.fulfill({ body: "original fixture bytes" });
    const index = Number(address.searchParams.get("page") || 1);
    const offset = Number(address.searchParams.get("offset") || 0);
    const column = Number(address.searchParams.get("column") || 0);
    const sheet = Number(address.searchParams.get("sheet") || 0);
    const data = name === "document.pdf" ? { kind: "pdf", image: png[index - 1], page: index, pages: 2 }
      : name === "details.json" ? { kind: "json", value: { report: { status: "Ready", rows: ["One", "Two"] } } }
      : { kind: "sheet", headers: [column ? "Late column" : "Label", "Count"], rows: [[name === "model.xlsx" ? (sheet === 0 ? "First worksheet" : "Second worksheet") : `CSV row ${offset + 1}`, "42"]],
        ...(name === "model.xlsx" ? { sheets: ["First", "Second"], sheet } : {}), next: !offset && name === "report.csv" ? 80 : 0,
        next_column: !column && name === "report.csv" ? 80 : 0 };
    return route.fulfill({ json: data });
  });
  await page.evaluate(() => Object.defineProperty(navigator, "clipboard", { value: { writeText: async text => { window.copiedTable = text; } } }));
  const fields = ["Name", "Notes", "Empty", ...Array.from({ length: 14 }, (_, index) => `Column ${index + 4}`)];
  const values = ["Univers café", '"quoted"', "", ...fields.slice(3).map((_, index) => `field-${index}`)];
  const table = `| ${fields.join(" | ")} |\n| ${fields.map(() => "---").join(" | ")} |\n| ${values.join(" | ")} |`;
  app.sessions[id].chat = [
    { type: "user", key: "artifact-question", text: "Create these files" },
    ...paths.map((path, index) => ({ type: "tool", key: `artifact-${index}`, name: "shell", callID: `artifact-${index}`, run_id, args: {}, result: { ok: true, files: [{ path, bytes: 22 }] } })),
    { type: "agent", key: "artifact-answer", run_id, done: true, text: `A complete prose answer. ${"The text remains left aligned and readable. ".repeat(15)}\n\n${table}` },
    { type: "user", key: "chart-question", text: "Show the trend" },
    { type: "tool", key: "chart-data", callID: "chart-data", run_id: "chart-run", name: "visualization", result: { ok: true, visualization: {
      view: "bar", fields: ["Month", "Count"], title: "Fixture trend", rows: [[{ text: "Jan" }, { text: "12", number: true }], [{ text: "Feb" }, { text: "18", number: true }]], total_rows: 2, loaded: 2,
    } } },
    { type: "agent", key: "chart-answer", run_id: "chart-run", done: true, text: "February has more entries." },
  ];
  await app.update();
  const tableWrap = log.locator(".chat-markdown-table-wrap");
  await expect(tableWrap).toBeVisible();
  await tableWrap.getByRole("button", { name: "Copy table" }).click();
  expect(await page.evaluate(() => window.copiedTable)).toBe(`${fields.join("\t")}\r\n${["Univers café", '"""quoted"""', "", ...values.slice(3)].join("\t")}\r\n`);
  const tableExpand = tableWrap.getByRole("button", { name: "Expand table", exact: true });
  await tableExpand.click();
  await expect(page.getByRole("dialog", { name: "Table" }).getByText("Column 17", { exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(tableExpand).toBeFocused();

  const open = async name => {
    const trigger = log.getByRole("button", { name: `Expand ${name}`, exact: true });
    if (["document.pdf", "details.json"].includes(name) && await trigger.count() === 0) await log.locator(".chat-delivered-files > details > summary").click();
    await trigger.click();
    return { trigger, dialog: page.getByRole("dialog", { name, exact: true }) };
  };
  const csv = await open("report.csv");
  await expect(csv.dialog.getByText("CSV row 1", { exact: true })).toBeVisible();
  await csv.dialog.getByRole("button", { name: "Next rows" }).click();
  await expect(csv.dialog.getByText("CSV row 81", { exact: true })).toBeVisible();
  await csv.dialog.getByRole("button", { name: "Next columns" }).click();
  await expect(csv.dialog.getByRole("columnheader", { name: "Late column" })).toBeVisible();
  await expect(csv.dialog.getByText("CSV row 81", { exact: true })).toBeVisible();
  await csv.dialog.getByRole("button", { name: "Close" }).click();
  await expect(csv.trigger).toBeFocused();
  const workbook = await open("model.xlsx");
  await expect(workbook.dialog.getByText("First worksheet", { exact: true })).toBeVisible();
  await workbook.dialog.getByRole("combobox", { name: "Worksheet" }).selectOption("1");
  await expect(workbook.dialog.getByText("Second worksheet", { exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  const pdf = await open("document.pdf");
  await expect(pdf.dialog.getByRole("img", { name: "Page 1 of 2" })).toBeVisible();
  await pdf.dialog.getByRole("button", { name: "Next page" }).click();
  await expect(pdf.dialog.getByRole("img", { name: "Page 2 of 2" })).toBeVisible();
  await page.screenshot({ path: test.info().outputPath("expanded-pdf.png") });
  await page.keyboard.press("Escape");
  const json = await open("details.json");
  await json.dialog.getByText("report: Object (2)", { exact: true }).click();
  await expect(json.dialog.getByText('status: "Ready"', { exact: true })).toBeVisible();
  await page.keyboard.press("Escape");

  const layout = () => log.evaluate(node => {
    const pane = node.getBoundingClientRect(), column = node.querySelector('.chat-response').getBoundingClientRect();
    const input = document.querySelector(".chat-input-wrap").getBoundingClientRect();
    const words = node.querySelector(".chat-response-answer > p").getBoundingClientRect();
    const grid = node.querySelector(".chat-markdown-table-wrap").getBoundingClientRect();
    const chart = node.querySelector(".chat-visualization").getBoundingClientRect();
    const bubble = node.querySelector(".chat-user .chat-content").getBoundingClientRect();
    return { left: column.left - pane.left, right: pane.right - column.right, composerLeft: input.left - column.left,
      composerRight: input.right - column.right, column: column.width, table: grid.width, chart: chart.width, prose: words.width, bubble: bubble.right - column.right,
      horiz: node.scrollWidth - node.clientWidth };
  });
  for (const [width, height, sidebar, zoom] of [[304, 700, 0, 1], [1280, 860, 240, 1], [1920, 1080, 320, 1.25], [1920, 1080, 0, 1]]) {
    await page.setViewportSize({ width, height });
    await page.evaluate(({ sidebar, zoom }) => {
      document.body.style.zoom = zoom;
      document.body.style.setProperty("--chat-list-width", `${sidebar}px`);
      document.body.classList.toggle("chat-list-visible", sidebar > 0);
      document.body.classList.toggle("chat-list-hidden", sidebar === 0);
      document.querySelector(".chat-list-panel").hidden = sidebar === 0;
      document.querySelector(".chat-list-handle").hidden = sidebar > 0;
    }, { sidebar, zoom });
    await tableWrap.scrollIntoViewIfNeeded();
    const measured = await layout();
    console.log("centered layout", { width, height, sidebar, zoom, ...measured });
    expect(Math.abs(measured.left - measured.right)).toBeLessThanOrEqual(2);
    expect(Math.abs(measured.composerLeft)).toBeLessThanOrEqual(2);
    expect(Math.abs(measured.composerRight)).toBeLessThanOrEqual(2);
    expect(Math.abs(measured.bubble)).toBeLessThanOrEqual(2);
    expect(measured.table).toBe(measured.column);
    expect(measured.chart).toBe(measured.column);
    expect(measured.horiz).toBeLessThanOrEqual(1);
    if (width >= 1280) expect(measured.prose).toBeLessThan(measured.table);
    await page.screenshot({ path: test.info().outputPath(`artifact-layout-${width}-${sidebar}-${zoom}.png`) });
    await log.locator(".chat-visualization").scrollIntoViewIfNeeded();
    await page.screenshot({ path: test.info().outputPath(`chart-layout-${width}-${sidebar}-${zoom}.png`) });
  }
  await page.setViewportSize({ width: 550, height: 700 });
  const jump = page.locator("#chat-jump");
  const bottomGap = () => log.evaluate(node => node.scrollHeight - node.clientHeight - node.scrollTop);
  await log.hover();
  await page.mouse.wheel(0, -400);
  await expect(jump).toBeVisible();
  const readingOffset = await log.evaluate(node => node.scrollTop);
  await page.setViewportSize({ width: 550, height: 620 });
  await expect(jump).toBeVisible();
  expect(await log.evaluate(node => node.scrollTop)).toBe(readingOffset);
  await jump.click();
  await expect.poll(bottomGap).toBeLessThanOrEqual(1);
  await page.setViewportSize({ width: 470, height: 550 });
  await expect.poll(bottomGap).toBeLessThanOrEqual(1);
  await expect(jump).toBeHidden();
  await page.keyboard.press("Control+k");
  await app.row(1).getByRole("button", { name: "Chat 1", exact: true }).click();
  await expect(tableWrap).toHaveCount(0);
  await expect.poll(() => composer.evaluate(node => {
    const box = node.getBoundingClientRect(), pane = document.querySelector("#chat-log").getBoundingClientRect();
    return Math.abs((pane.right - box.right) - (box.left - pane.left));
  })).toBeLessThanOrEqual(2);
  await page.keyboard.press("Control+k");
  await app.row(0).getByRole("button", { name: "Chat 0", exact: true }).click();
  await expect(tableWrap).toBeVisible();
  await expect(log.getByRole("button", { name: "Expand report.csv" })).toBeVisible();
});

test("the chat backdrop continues around the composer and its controls", async ({ page }) => {
  const app = await fixture(page);
  const log = page.locator("#chat-log"), input = page.locator(".chat-input-wrap");
  const jump = page.getByRole("button", { name: "Jump to latest" });
  const folder = page.getByRole("button", { name: /^Folder:/ });
  const agent = page.locator("#chat-agent-choice");
  const capture = async name => {
    const points = await page.evaluate(() => {
      const pane = document.querySelector("#chat-log").getBoundingClientRect();
      const box = document.querySelector(".chat-input-wrap").getBoundingClientRect();
      const footer = document.querySelector(".chat-folder-choices").getBoundingClientRect();
      const left = Math.floor((pane.left + box.left) / 2);
      const right = Math.floor((box.right + pane.right) / 2);
      const above = Math.floor(Math.min(pane.bottom, box.top) - 18);
      const middle = Math.floor((box.top + box.bottom) / 2);
      const below = Math.floor((footer.top + footer.bottom) / 2);
      return [[left, above], [right, above], [left, middle], [right, middle], [left, below], [right, below],
        [Math.floor(footer.left + footer.width / 2 + 20), below], [Math.floor(box.left + box.width / 2), middle]];
    });
    await page.screenshot({ path: test.info().outputPath(`${name}.png`), animations: "disabled" });
    const flat = await page.screenshot({ style: "body { --etch-fade: 0 !important; }" });
    const colors = await page.evaluate(async ({ bytes, points }) => {
      const picture = new Image();
      picture.src = `data:image/png;base64,${bytes}`;
      await picture.decode();
      const canvas = document.createElement("canvas");
      canvas.width = picture.width;
      canvas.height = picture.height;
      const context = canvas.getContext("2d");
      context.drawImage(picture, 0, 0);
      return points.map(([x, y]) => [...context.getImageData(x, y, 1, 1).data].slice(0, 3));
    }, { bytes: flat.toString("base64"), points });
    console.log("chat surface", { name, colors });
    expect.soft(colors.slice(0, -1)).toEqual(Array.from({ length: 7 }, () => [8, 10, 13]));
    expect.soft(colors.at(-1)).toEqual([21, 24, 28]);
  };

  const entries = Array.from({ length: 40 }, (_, index) => ({ key: `backdrop-${index}`, type: "user", text: `Retained message ${index + 1}` }));
  for (const [width, height, handle, delta] of [[304, 254, ".chat-list-resize", -240], [1280, 860, ".chat-list-handle", 240], [1920, 1080, ".chat-list-resize", 80]]) {
    await page.setViewportSize({ width, height });
    if (width === 304 || width === 1280) {
      await page.locator(handle).press("Enter");
    } else {
      const edge = await page.locator(handle).boundingBox();
      const x = edge.x + edge.width / 2, y = edge.y + edge.height / 2;
      await page.mouse.move(x, y);
      await page.mouse.down();
      await page.mouse.move(Math.max(0,x+delta),y,{steps:5});
      await page.mouse.up();
    }
    app.sessions["chat-0"].chat = [];
    await app.update();
    await expect(input).toBeVisible();
    await expect(page.locator("body")).toHaveClass(/chat-start/);
    await expect(jump).toBeHidden();
    await capture(`empty-${width}`);
    app.sessions["chat-0"].chat = entries;
    await app.update();
    await expect(log.getByText("Retained message 40", { exact: true })).toBeVisible();
    await expect(jump).toBeHidden();
    await capture(`populated-${width}`);
    await log.hover();
    await page.mouse.wheel(0, -240);
    await expect(jump).toBeVisible();
    await capture(`scrollback-${width}`);
    await jump.click();
    await expect(jump).toBeHidden();
    for (const control of [folder, agent]) {
      await expect(control).toBeVisible();
      await page.keyboard.press("Tab");
      await control.focus();
      await expect(control).toBeFocused();
      expect(await control.evaluate(node => getComputedStyle(node).outlineStyle)).toBe("solid");
      await control.click();
      await expect(control).toHaveAttribute("aria-expanded", "true");
      await page.keyboard.press("Escape");
      await expect(control).toHaveAttribute("aria-expanded", "false");
    }
  }
});
