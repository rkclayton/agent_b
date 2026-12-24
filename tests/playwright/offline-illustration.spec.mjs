import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { promisify } from "node:util";
import { start } from "../ui-harness.mjs";

test("Automatic illustrates offline, exports PNG, edits, and honors Off on the next turn", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const repo = resolve(".");
  const root = await mkdtemp(join(tmpdir(), "agentb-offline-illustration-"));
  const exe = process.env.AGENTB_IMAGE_TEST_EXE || join(root, "Agent_b.exe");
  if (!process.env.AGENTB_IMAGE_TEST_EXE) {
    await promisify(execFile)(join(repo, ".tools", "go", "bin", "go.exe"),
      ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  }
  const fixture = await start({ exe, appRoot: repo, data: join(root, "data"), configure: cfg => {
    cfg.agents[0].toolset.push("image");
    cfg.agents[0].toolset_customized = true;
  } });
  try {
    const page = await fixture.context.newPage();
    const [session] = Object.keys(fixture.initial.sessions);
    const chatURL = `${fixture.base}/chat?setup=skip&session=${encodeURIComponent(session)}`;
    await page.goto(chatURL);
    const draft = page.locator("#chat-task");
    const cards = page.locator(".chat-delivered-svg").filter({ has: page.getByRole("button", { name: "Edit illustration" }) });
    const send = async text => { await draft.fill(text); await draft.press("Enter"); };
    await send("acceptance: illustration sky");
    await expect(cards).toHaveCount(1, { timeout: 45000 });
    const firstRequest = fixture.modelRequests.find(entry => entry.stream && entry.messages.some(message => message.content === "acceptance: illustration sky"));
    expect(firstRequest.tools.some(tool => tool.function.name === "image")).toBe(true);
    expect(firstRequest.messages.map(message => message.content).join("\n")).toContain("offline SVG illustrations");
    expect(firstRequest.messages.map(message => message.content).join("\n")).not.toContain("System.Drawing");
    const png = cards.last().getByRole("link", { name: "Download PNG" });
    await cards.last().getByRole("img").hover();
    await expect(png).toHaveAttribute("download", /\.png$/);
    const [download] = await Promise.all([page.waitForEvent("download", { timeout: 15000 }), png.click()]);
    await download.saveAs(testInfo.outputPath("cloudy-sky.png"));
    const signature = (await readFile(testInfo.outputPath("cloudy-sky.png"))).subarray(0, 8);
    expect(signature.toString("hex")).toBe("89504e470d0a1a0a");
    await page.reload();
    await expect(cards).toHaveCount(1);
    const source = cards.last().getByRole("img");
    await source.scrollIntoViewIfNeeded();
    expect(await source.evaluate(async image => { await image.decode(); return image.naturalWidth; })).toBe(960);
    let count = 1;
    for (const subject of ["cat", "network"]) {
      await send(`acceptance: illustration ${subject}`);
      await expect(cards).toHaveCount(++count, { timeout: 45000 });
      await expect(page.locator("#chat-send")).toHaveAttribute("data-mode", "send");
      await expect(cards.last().getByRole("button", { name: "Edit illustration" })).toBeVisible();
      await cards.last().getByRole("img").evaluate(image => image.decode());
      await cards.last().screenshot({ path: testInfo.outputPath(`${subject}-before.png`) });
      await cards.last().getByRole("img").hover();
      await cards.last().getByRole("button", { name: "Edit illustration" }).click();
      await expect(draft).toHaveValue(/^Edit the illustration /);
      await draft.fill(await draft.inputValue() + "Use sunset colors.");
      await draft.press("Enter");
      await expect(cards).toHaveCount(++count, { timeout: 45000 });
      await expect(page.locator("#chat-send")).toHaveAttribute("data-mode", "send");
      await expect(cards.last().getByRole("button", { name: "Edit illustration" })).toBeVisible();
      await cards.last().getByRole("img").evaluate(image => image.decode());
      await cards.last().screenshot({ path: testInfo.outputPath(`${subject}-after.png`) });
    }
    const toolsCalled = fixture.modelRequests.flatMap(entry => entry.messages.flatMap(message => message.tool_calls || [])).map(call => call.function.name);
    expect(toolsCalled.length).toBeGreaterThanOrEqual(5);
    expect([...new Set(toolsCalled)]).toEqual(["image"]);
    await page.goto(chatURL + "#settings/agents");
    const readiness = page.locator("#settings-page .image-readiness");
    await expect(readiness).toContainText("Illustration only · No provider configured");
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await readiness.scrollIntoViewIfNeeded();
      expect(await readiness.evaluate(node => node.getBoundingClientRect().right <= innerWidth + 1 && node.scrollWidth <= node.clientWidth + 1)).toBe(true);
      await page.screenshot({ path: testInfo.outputPath(`image-readiness-${width}.png`) });
    }
    await page.getByRole("button", { name: "Tools", exact: true }).click();
    await page.locator('.agent-capability-menu:not([hidden])').getByText("image", { exact: true }).click();
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect.poll(async () => (await fixture.getState()).config.agents[0].toolset.includes("image")).toBe(false);
    await page.goto(chatURL);
    await send("acceptance: illustration sky");
    await expect.poll(() => fixture.modelRequests.filter(entry => entry.stream && entry.messages.at(-1)?.content === "acceptance: illustration sky").length).toBeGreaterThan(1);
    const after = fixture.modelRequests.filter(entry => entry.stream && entry.messages.at(-1)?.content === "acceptance: illustration sky").at(-1);
    expect(after.tools.some(entry => entry.function.name === "image")).toBe(false);
    await expect(cards).toHaveCount(count);
  } finally {
    await fixture.stop();
  }
});
