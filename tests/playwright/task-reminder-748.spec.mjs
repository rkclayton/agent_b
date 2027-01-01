import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { expect, test } from "@playwright/test";
import { removeTreeWithinAllowedRoots } from "../../tools/removal-guard.mjs";
import { start } from "../ui-harness.mjs";

test("a final answer after an unchanged task reminder finishes without a failure card", async ({}, info) => {
  const directory = await mkdtemp(join(tmpdir(), "agentb-task-reminder-"));
  const reply = "The fixture review is complete.";
  let calls = 0;
  let app;
  try {
    const exe = process.env.AGENTB_TEST_EXE || join(directory, "Agent_b.exe");
    if (!process.env.AGENTB_TEST_EXE) {
      await promisify(execFile)(join(process.cwd(), ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { windowsHide: true });
    }
    app = await start({
      exe,
      appRoot: process.cwd(), data: directory,
      configure: config => config.agents[0].toolset.push("todo"),
      modelHandler: (_request, response, body) => {
        if (!body.stream || !body.tools?.some(tool => tool.function?.name === "todo")) return false;
        const call = ++calls;
        const args = call === 1 ? { action: "write", items: [{ text: "Verify fixture", status: "pending" }] } : { action: "read" };
        const toolCall = call === 1 || call === 3;
        const delta = toolCall ? { tool_calls: [{ index: 0, id: `fixture-${call}`, type: "function", function: { name: "todo", arguments: JSON.stringify(args) } }] } : { content: reply };
        response.writeHead(200, { "Content-Type": "text/event-stream" });
        response.end(`data: ${JSON.stringify({ choices: [{ delta, finish_reason: toolCall ? "tool_calls" : "stop" }] })}\n\ndata: [DONE]\n\n`);
        return true;
      },
    });
    const page = await app.context.newPage({ viewport: { width: 1280, height: 860 } });
    await page.goto(app.base + "/chat?setup=skip");
    await page.locator("#chat-task").fill("Review the fixture.");
    await page.locator("#chat-send").click();
    await expect(page.locator("#chat-log")).toContainText(reply);
    await expect(page.locator(".chat-turn-end").last()).toContainText("Done");
    const final = Object.values((await app.getState()).sessions).find(session => session.run?.last_stop_reason === "done");
    expect(final).toBeDefined();
    expect(calls).toBe(4);
    await expect(page.getByText(/Tasks still open: "Verify fixture"\. There is room to go on\./)).toHaveCount(1);
    await expect(page.locator('[data-card="stop"]')).toHaveCount(0);
    await expect(page.locator("#chat-log")).not.toContainText("stopped making progress");
    await page.screenshot({ path: info.outputPath("finished-with-open-task-1280.png") });
  } finally {
    await app?.stop();
    await removeTreeWithinAllowedRoots(directory, [tmpdir()], "task reminder fixture");
  }
});
