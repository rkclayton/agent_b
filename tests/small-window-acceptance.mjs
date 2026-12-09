// Item 36s: a small window keeps more for the conversation. The real app with the stand-in model,
// counting one token per four characters so the window arithmetic runs at real sizes.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/small-window-acceptance.mjs
import assert from "node:assert/strict";
import { mkdtemp, readdir, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { afterEach, test } from "node:test";
import { start, sleep } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
// a fresh install's default agent offers these nineteen
const NINETEEN = ["read_file", "list_dir", "write_file", "edit_file", "search", "shell", "remember", "recall", "fetch_url", "web_search", "run_script", "call_service", "delegate", "visualization", "todo", "process", "code", "cronjob", "ask"];
let harness;
afterEach(async () => { await harness?.stop(); harness = null; });

const chatRecords = async (dataRoot, type) => {
  const found = [];
  const walk = async (folder) => {
    for (const entry of await readdir(folder, { withFileTypes: true })) {
      const path = join(folder, entry.name);
      if (entry.isDirectory()) await walk(path);
      else if (entry.name.endsWith(".jsonl") && /[\\/]chats$/.test(folder)) for (const line of (await readFile(path, "utf8")).split("\n")) if (line.includes(`"type":"${type}"`)) found.push(JSON.parse(line));
    }
  };
  await walk(dataRoot);
  return found;
};
const runOnce = async (window, { system = "", message = "hello" } = {}) => {
  const data = join(await mkdtemp(join(tmpdir(), "agentb-36s-")), "data");
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data, contextSize: window, reportedContext: window, tokenCounts: true, configure: (config) => {
    config.agents[0].toolset = NINETEEN;
    if (system) config.connections[0].system_prompt_override = system;
  } });
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-task").fill(message);
  await page.locator("#chat-task").press("Enter");
  let stopped = [];
  for (let waited = 0; waited < 20000 && !stopped.length; waited += 200) { await sleep(200); stopped = await chatRecords(data, "run.stopped"); }
  const requests = await chatRecords(data, "model.request");
  const budgets = (await chatRecords(data, "budget")).filter((record) => record.run_id);
  return { data, stopped: stopped[0]?.data, requests, budgets };
};
const fixedOf = (budget) => ["system", "project", "skills", "workspace_memory", "agent_memory", "tools"].reduce((sum, name) => sum + (budget.data.categories[name] || 0), 0);

test("8,192 and 16,384 with nineteen tools: the same rule, and never a request over the ceiling 36s", async () => {
  const outcomes = [];
  for (const window of [8192, 16384]) {
    const { stopped, requests, budgets } = await runOnce(window);
    const budget = budgets[0];
    const fixed = fixedOf(budget), ceiling = budget.data.ceiling;
    assert.equal(ceiling, window - window / 8, "the reserve is one eighth");
    const fits = fixed < ceiling;
    outcomes.push(fits);
    if (fits) {
      assert.ok(requests.length > 0 && stopped.reason === "done", `${window}: fits and is sent`);
      assert.equal(requests[0].data.tool_count, 19, "every tool is offered");
    }
    else {
      assert.equal(requests.length, 0, `${window}: nothing is sent over the ceiling`);
      assert.match(stopped.detail, new RegExp(`fixed prompt is ${fixed} tokens and does not fit the ${ceiling}-token window`));
    }
    console.log(`${window}: fixed ${fixed}, ceiling ${ceiling}, ${fits ? "sent" : "stopped"}`);
    await harness.stop(); harness = null;
  }
  assert.equal(outcomes[0], outcomes[1], "both stop or both fit");
});

test("a fixed prompt over the ceiling but inside the window stops before any request (the old 16,384 case) 36s", async () => {
  // a system prompt that puts the fixed prompt between the 14,336 ceiling and the 16,384 window
  const { stopped, requests, budgets } = await runOnce(16384, { system: "Keep every answer short. ".repeat(1500) });
  const fixed = fixedOf(budgets[0]);
  assert.ok(fixed >= 14336 && fixed < 16384, `fixed ${fixed}`);
  assert.equal(requests.length, 0);
  assert.equal(stopped.reason, "context_exhausted");
  assert.match(stopped.detail, new RegExp(`^fixed prompt is ${fixed} tokens and does not fit the 14336-token window`));
});

test("the run's end record lists each offered tool, called or not 36s", async () => {
  const { stopped } = await runOnce(32768, { message: "commands fixture 1" });
  assert.deepEqual(Object.keys(stopped.tools_called).sort(), [...NINETEEN].sort());
  assert.equal(stopped.tools_called.shell, true);
  assert.equal(Object.values(stopped.tools_called).filter(Boolean).length, 1);
});
