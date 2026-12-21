// item 3by: the chat's thinking level, picked from the bottom bar, reaches the stand-in model on the
// next request and mid-run, survives a restart, and leaves a second chat on its agent's setting.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { sleep, start } from "../ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));

test("3by thinking level per chat from the bottom bar", async ({}, testInfo) => {
  test.setTimeout(420_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-3by-"));
  const exe = join(root, "Agent_b.exe");
  await promisify(execFile)(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const seen = [];
  let released = false;
  // "thinking fixture" holds its first step until the test has changed the level, then lists the folder once
  const modelHandler = async (request, response, body) => {
    const messages = body.messages || [], userAt = messages.findLastIndex(message => message.role === "user");
    const user = String(messages[userAt]?.content || ""), results = messages.slice(userAt + 1).filter(message => message.role === "tool").length;
    seen.push({ user, results, kwargs: body.chat_template_kwargs || {}, budget: body.reasoning_budget_tokens });
    if (user !== "thinking fixture" || !body.stream) return false;
    response.writeHead(200, { "Content-Type": "text/event-stream" });
    if (!results) {
      response.flushHeaders();
      // it thinks while it waits, as a model does, so the step is never a stalled stream
      for (let waited = 0; !released && waited < 60_000; waited += 100) { if (waited % 500 === 0) response.write(`data: ${JSON.stringify({ choices: [{ delta: { reasoning_content: "." }, finish_reason: null }] })}\n\n`); await sleep(100); }
      const call = { index: 0, id: "thinking-1", type: "function", function: { name: "list_dir", arguments: JSON.stringify({ path: "." }) } };
      return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`) || true;
    }
    response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: "thinking fixture done" }, finish_reason: "stop" }] })}\n\ndata: [DONE]\n\n`);
    return true;
  };
  const configure = config => {
    const connection = config.connections[0];
    connection.reasoning = { control: "chat_template_kwargs", enabled: true, effort: "high", valid_efforts: ["low", "medium", "high"], preserve: false, max_tokens: 8000 };
    connection.capabilities ||= {};
    connection.capabilities.reasoning_control = "chat_template_kwargs";
    connection.capabilities.findings = ["server reasoning budget: accepted; key: reasoning_budget_tokens"];
  };
  const options = { exe, appRoot: repo, data: join(root, "data"), modelHandler, configure };
  let f = await start(options);
  try {
    const headers = { "X-AgentB-Mutation-Token": f.mutationToken };
    const create = async label => (await (await f.context.request.post(f.base + "/api/sessions", { headers, data: { label } })).json()).session.id;
    const first = await create("Thinking fixture chat"), second = await create("Second chat");
    let page = await f.context.newPage({ viewport: { width: 1280, height: 860 } });
    const bar = () => page.locator(".chat-thinking-choice");
    const send = async (id, text) => {
      await expect.poll(async () => (await f.getState()).sessions[id].run?.status || "idle", { timeout: 20_000 }).not.toMatch(/running|stopping/);
      const before = seen.length;
      expect((await page.request.post(f.base + "/api/message", { headers, data: { session_id: id, text } })).ok()).toBe(true);
      await expect.poll(() => seen.slice(before).some(item => item.user === text), { timeout: 20_000 }).toBe(true);
      return seen.slice(before).find(item => item.user === text);
    };
    const pick = async label => {
      await bar().click();
      await expect(page.locator(".chat-folder-menu")).toContainText("Thinking for this chat");
      await page.locator(".chat-folder-menu button", { hasText: label }).click();
    };
    await page.goto(f.base + "/chat?setup=skip&session=" + first);
    await expect(bar()).toHaveText(/Thinking · high/);
    await bar().click();
    const menu = page.locator(".chat-folder-menu");
    await expect(menu.locator("button")).toHaveText([/^Off/, /^Low/, /^Medium/, /^High.*agent's setting.*✓/]);
    await page.screenshot({ path: testInfo.outputPath("3by-menu.png") });
    await page.keyboard.press("Escape");
    for (const [level, enabled, effort, budget] of [["Off", false, undefined, undefined], ["Low", true, "low", 2000], ["Medium", true, "medium", 4000], ["High", true, "high", 8000]]) {
      await pick(level);
      await expect(bar()).toHaveText(new RegExp(`Thinking · ${level.toLowerCase()}`));
      const request = await send(first, `level ${level}`);
      expect([request.kwargs.enable_thinking, request.kwargs.reasoning_effort, request.budget]).toEqual([enabled, effort, budget]);
      await expect(page.locator("#chat-log")).toContainText("ui harness reply", { timeout: 20_000 });
    }
    await pick("Medium");
    await expect(bar()).toHaveText(/Thinking · medium/);
    const before = seen.length;
    await expect.poll(async () => (await f.getState()).sessions[first].run?.status || "idle", { timeout: 20_000 }).not.toMatch(/running|stopping/);
    const posted = await page.request.post(f.base + "/api/message", { headers, data: { session_id: first, text: "thinking fixture" } });
    expect(posted.ok(), await posted.text()).toBe(true);
    await expect.poll(() => seen.slice(before).some(item => item.user === "thinking fixture"), { timeout: 15_000 }).toBe(true);
    await pick("Low");
    await expect(bar()).toHaveText(/Thinking · low/);
    await page.screenshot({ path: testInfo.outputPath("3by-low-mid-run.png") });
    released = true;
    await expect(page.locator("#chat-log")).toContainText("thinking fixture done", { timeout: 20_000 });
    const steps = seen.slice(before).filter(item => item.user === "thinking fixture");
    // a step's request repeated by a retry carries that step's level; the step after the change carries the new one
    expect([...new Set(steps.map(step => JSON.stringify([step.results, step.kwargs.reasoning_effort, step.budget])))]).toEqual([JSON.stringify([0, "medium", 4000]), JSON.stringify([1, "low", 2000])]);

    await page.goto(f.base + "/chat?setup=skip&session=" + second);
    await expect(bar()).toHaveText(/Thinking · high/);
    const other = await send(second, "second chat");
    expect([other.kwargs.reasoning_effort, other.budget]).toEqual(["high", 8000]);

    await page.addInitScript(() => localStorage.setItem("agentb.chat-list", JSON.stringify({ hidden: true, width: 240 })));
    for (const width of [304, 1280, 1920]) {
      await page.setViewportSize({ width, height: width === 304 ? 254 : 860 });
      await page.goto(f.base + "/chat?setup=skip&session=" + first);
      await expect(bar()).toBeVisible();
      await expect(bar()).toHaveAttribute("aria-label", "Thinking · low");
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".chat-folder-choices"))).toEqual([]);
      await page.screenshot({ path: testInfo.outputPath(`3by-bar-${width}.png`) });
    }

    await f.stop();
    f = await start({ ...options, reuseConfig: true });
    page = await f.context.newPage({ viewport: { width: 1280, height: 860 } });
    await page.goto(f.base + "/chat?setup=skip&session=" + first);
    await expect(bar()).toHaveText(/Thinking · low/);
    await page.goto(f.base + "/chat?setup=skip&session=" + second);
    await expect(bar()).toHaveText(/Thinking · high/);
  } finally { await f.stop(); }
});
