// Item 345 checks 1 and 2, by real clicks: the composer's agent menu offers
// "Model for this chat"; choosing a model routes only that chat, keeps its
// agent, survives a reload, and "Agent default" restores the agent's model.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";

const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));

test("Model for this chat routes only that chat and survives a reload", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-345-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data"), modelIDs: ["ui-harness", "second-model"], configure: (config) => {
    const first = config.connections[0];
    config.connections.push({ ...structuredClone(first), id: "second", label: "Second", model: "second-model" });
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

    await send("first chat on the agent default");
    expect(modelFor("first chat on the agent default")).toBe("ui-harness");
    await page.locator("#chat-agent-choice").click();
    const menu = page.locator(".shell-connection-menu");
    await expect(menu.getByText("Model for this chat")).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("menu-1280.png") });
    await menu.locator('[data-model="second"]').click();
    await expect.poll(async () => (await harness.getState()).sessions && Object.values((await harness.getState()).sessions).some((chat) => chat.model_override && chat.connection_id === "second"), { timeout: 10_000 }).toBe(true);
    await send("first chat on its own model");
    expect(modelFor("first chat on its own model")).toBe("second-model");

    // a reload shows the chat's own model as chosen
    await page.reload();
    await page.locator("#chat-agent-choice").click();
    await expect(menu.locator('[data-model="second"]')).toHaveAttribute("aria-pressed", "true");
    await expect(menu.locator('[data-model="agent-default"]')).toHaveAttribute("aria-pressed", "false");
    await page.screenshot({ path: testInfo.outputPath("menu-after-reload-1280.png") });

    // a new chat is untouched: it uses the agent's default
    await page.keyboard.press("Escape");
    await page.locator(".chat-list-new, [aria-label='New chat']").first().click();
    await expect(page.locator(".chat-entry")).toHaveCount(0, { timeout: 10_000 });
    await send("a new chat on the default");
    expect(modelFor("a new chat on the default")).toBe("ui-harness");

    // back to the agent default on the first chat
    await page.goto(`${harness.base}/chat?setup=skip`);
    const state = await harness.getState();
    const chosen = Object.values(state.sessions).find((chat) => chat.model_override);
    await page.goto(`${harness.base}/chat?session=${encodeURIComponent(chosen.id)}`);
    await page.locator("#chat-agent-choice").click();
    await menu.locator('[data-model="agent-default"]').click();
    await expect.poll(async () => Object.values((await harness.getState()).sessions).find((chat) => chat.id === chosen.id)?.model_override || false, { timeout: 10_000 }).toBe(false);
    await send("first chat back on the default");
    expect(modelFor("first chat back on the default")).toBe("ui-harness");
  } finally {
    await harness.stop();
  }
});
