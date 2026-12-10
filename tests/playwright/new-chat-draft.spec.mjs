// Item 34b check 5: New chat on a chat with no turn yet does nothing — no
// session, no list entry; after the first turn it makes exactly one.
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

test("repeated New chat on an unstarted chat adds nothing", async () => {
  test.setTimeout(120_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-34b-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data") });
  try {
    const page = await harness.context.newPage();
    await page.goto(`${harness.base}/chat?setup=skip`);
    const count = async () => Object.values((await harness.getState()).sessions).filter((chat) => chat.role === "b").length;
    const newChat = page.getByRole("button", { name: "New chat", exact: true }).first();
    await newChat.click();
    await expect.poll(count).toBeGreaterThan(0);
    const first = await count();
    await page.locator("#chat-task").fill("unsent draft text");
    for (let index = 0; index < 5; index++) await newChat.click();
    await page.waitForTimeout(500);
    expect(await count()).toBe(first);
    await expect(page.locator("#chat-task")).toHaveValue("unsent draft text");
    await page.locator("#chat-task").press("Enter");
    await expect.poll(() => harness.modelRequests.length).toBeGreaterThan(0);
    await newChat.click();
    await expect.poll(count).toBe(first + 1);
    for (let index = 0; index < 3; index++) await newChat.click();
    await page.waitForTimeout(500);
    expect(await count()).toBe(first + 1);
  } finally {
    await harness.stop();
  }
});

test("a send during new chat creation draws in the newly selected agent's chat 36t", async () => {
  test.setTimeout(120_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-chat-selection-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data"), configure(config) {
    const first = config.connections[0];
    config.connections.push({ ...structuredClone(first), id: "second", label: "Second" });
    config.connections.push({ ...structuredClone(first), id: "third", label: "Third" });
    config.connections.push({ ...structuredClone(first), id: "fourth", label: "Fourth", model: "", capabilities: {} });
    config.agents.push({ ...structuredClone(config.agents[0]), name: "Reviewer", b: "second" });
    config.agents.push({ ...structuredClone(config.agents[0]), name: "Unprobed", b: "fourth" });
  } });
  try {
    const page = await harness.context.newPage();
    await page.goto(harness.base + "/chat?setup=skip");
    const send = async text => {
      await page.locator("#chat-task").fill(text);
      await page.locator("#chat-task").press("Enter");
    };
    await send("seed fixture");
    await expect(page.locator("#chat-log").getByText("ui harness reply", { exact: true })).toBeVisible();
    await page.locator("#chat-agent-choice").click();
    await expect(page.locator(".shell-connection-choice", {hasText:"Unprobed"})).toBeVisible();
    await page.locator(".shell-connection-choice", {hasText:"Reviewer"}).click();
    let release;
    const held = new Promise(resolve => { release = resolve; });
    await page.route("**/api/sessions", async route => {
      if (route.request().method() === "POST") await held;
      await route.continue();
    });
    await page.getByRole("button",{name:"New chat",exact:true}).first().click();
    await send("message for the new chat");
    release();
    await expect(page.locator("#chat-log").getByText("message for the new chat", {exact:true})).toBeVisible();
    await expect(page.locator("#chat-log").getByText("ui harness reply", {exact:true})).toBeVisible();
    await expect(page.locator("#chat-agent-choice")).toContainText("Reviewer");
  } finally { await harness.stop(); }
});
