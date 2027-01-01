// Item 358, by real clicks: the chat's menu is one list of agents — a row is the agent's
// name, its model and its state — with no model section, no Agent settings button, no
// address and nothing twice; a chat that already carries its own model (item 345) keeps
// running on it and the bar shows that model. Items 3bz and 3cg: a model part appears for an agent
// ticked on more than one model, and for a chat that runs on another model than its agent's.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdir, mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const tag = process.env.AGENTB_CAPTURE_TAG || "after";

test("the chat's menu is one list of agents 358", async () => {
  test.setTimeout(180_000);
  const captures = join(repo, "captures", "review");
  await mkdir(captures, { recursive: true });
  const root = await mkdtemp(join(tmpdir(), "agentb-358-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data"), modelIDs: ["ui-harness", "second-model"], configure: (config) => {
    const first = config.connections[0];
    config.connections.push({ ...structuredClone(first), id: "second", label: "Second", model: "second-model" });
    config.agents.push({ ...structuredClone(config.agents[0]), name: "Reviewer", b: "second" });
  } });
  try {
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${harness.base}/chat?setup=skip`);
    const send = async (text) => {
      await page.locator("#chat-task").fill(text);
      await page.locator("#chat-task").press("Enter");
      await expect.poll(() => harness.modelRequests.some((request) => JSON.stringify(request.messages || []).includes(text)), { timeout: 20_000 }).toBe(true);
    };
    const modelFor = (text) => harness.modelRequests.find((request) => JSON.stringify(request.messages || []).includes(text))?.model;
    const menu = page.locator(".shell-connection-menu");
    const open = async () => { await page.locator("#chat-agent-choice").click(); await expect(menu).toBeVisible(); };
    // each size opens the menu afresh; at 304 the chat list is folded away, as a narrow window has it
    const capture = async (name) => {
      if (await menu.isVisible()) await page.keyboard.press("Escape");
      for (const [width, height] of [[1280, 860], [304, 254]]) {
        await page.setViewportSize({ width, height });
        await page.evaluate((narrow) => {
          const list = document.querySelector(".chat-list-panel");
          document.body.classList.replace(narrow ? "chat-list-visible" : "chat-list-hidden", narrow ? "chat-list-hidden" : "chat-list-visible");
          if (list) list.hidden = narrow;
        }, width < 480);
        await open();
        if (width < 480) expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".shell-connection-menu"))).toEqual([]);
        await page.screenshot({ path: join(captures, `358-${tag}-${name}-${width}x${height}.png`) });
        await page.keyboard.press("Escape");
      }
      await page.setViewportSize({ width: 1280, height: 860 });
      await page.evaluate(() => { const list = document.querySelector(".chat-list-panel"); document.body.classList.replace("chat-list-hidden", "chat-list-visible"); if (list) list.hidden = false; });
    };
    // no chat yet
    await capture("no-chat");
    await send("a chat on the agent's model");
    expect(modelFor("a chat on the agent's model")).toBe("ui-harness");
    await capture("idle-chat");
    if (tag === "before") return;
    await open();

    const host = new URL(harness.base).host.split(":")[0];
    const contract = async (ownModel) => {
      const text = await menu.innerText();
      expect(text).not.toContain("Agent settings");
      if (!ownModel) expect(text).not.toContain("Model for this chat");
      expect(text).not.toContain("Agent default");
      expect(text).not.toContain(host);
      expect(text).not.toMatch(/https?:|\d+\.\d+\.\d+\.\d+|localhost/);
      await expect(menu.locator(".shell-menu-action")).toHaveCount(0);
      await expect(menu.locator("[data-model]")).toHaveCount(ownModel ? 2 : 0);
      await expect(menu.locator("button:not([data-model]) .shell-agent-name")).toHaveText(["UI", "Reviewer"]);
      // nothing twice: each agent once, and each model once where the agents' models differ
      const models = await menu.locator(".shell-connection-model").allInnerTexts();
      if (!ownModel) expect(new Set(models).size).toBe(models.length);
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".shell-connection-menu"))).toEqual([]);
    };
    await contract(false);
    await expect(menu.locator(".shell-connection-choice").first()).toContainText("ui-harness");
    await page.keyboard.press("Escape");

    // check 5: a chat that already carries its own model keeps running on it, and shows it
    const state = await harness.getState();
    const chat = Object.values(state.sessions).find((value) => !value.closed);
    await page.evaluate(async (id) => { const { api } = await import("/static/js/bus.js"); await api(`/api/sessions/${encodeURIComponent(id)}`, { model: "second" }); }, chat.id);
    await expect.poll(async () => (await harness.getState()).sessions[chat.id]?.model_override || false, { timeout: 10_000 }).toBe(true);
    await send("the same chat on its own model");
    expect(modelFor("the same chat on its own model")).toBe("second-model");
    await page.reload();
    await open();
    await contract(true);
    // item 3cg: the chat's agent row and the bar name the same model, and that model is listed
    await expect(menu.locator(".shell-connection-choice.selected:not([data-model])")).toContainText("second-model");
    await expect(menu.locator("[data-model].selected")).toContainText("second-model");
    await expect(page.locator("#chat-agent-choice .chat-agent-model")).toHaveText("second-model");
    await capture("own-model");
    await send("still its own model after a reload");
    expect(modelFor("still its own model after a reload")).toBe("second-model");

    // picking the other agent changes the chat's agent, and its model comes with it
    await open();
    await menu.locator(".shell-connection-choice", { hasText: "Reviewer" }).click();
    await expect.poll(async () => (await harness.getState()).sessions[chat.id]?.agent_id, { timeout: 10_000 }).toBe("reviewer");
    await open();
    await page.evaluate(async () => {
      const { api } = await import("/static/js/bus.js");
      await api("/api/agents", { action: "update", id: "reviewer", name: "Editor" });
    });
    await expect(page.locator("#chat-agent-choice .chat-agent-choice-name")).toHaveText("Editor");
    await expect(menu.locator(".shell-connection-choice.selected:not([data-model]) .shell-agent-name")).toHaveText("Editor");
  } finally {
    await harness.stop();
  }
});
