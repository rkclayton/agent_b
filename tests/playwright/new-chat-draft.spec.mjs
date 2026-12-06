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
