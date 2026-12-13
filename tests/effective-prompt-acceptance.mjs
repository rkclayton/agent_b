import assert from "node:assert/strict";
import { once } from "node:events";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { expect } from "@playwright/test";
import { removeTreeWithinAllowedRoots } from "../tools/removal-guard.mjs";
import { start } from "./ui-harness.mjs";

const exe = resolve(process.argv[2]);
const evidence = resolve(process.argv[3] || "logs/evidence/effective-prompt");
await mkdir(evidence, { recursive: true });
const temp = await mkdtemp(join(tmpdir(), "agentb-effective-prompt-"));
const workspace = join(temp, "selected-workspace");
const trusted = join(temp, "unrelated-trusted-workspace");
await Promise.all([mkdir(workspace), mkdir(trusted)]);
const projectMarker = "Fixture private project instructions";
const agentMarker = "Fixture private agent instructions";
const question = "Show the observations";
const final = "The fixture has two observations.";
await writeFile(join(workspace, "AGENTS.md"), projectMarker + "\n");
await writeFile(join(workspace, "observation.json"), '{"rows":[{"day":"2026-12-11","value":5},{"day":"2026-12-12","value":9}]}');
const requests = [];
const failures = [];
const model = createServer(async (request, response) => {
  try {
    if (request.url.endsWith("/models")) {
      response.setHeader("Content-Type", "application/json");
      response.end(JSON.stringify({ data: [{ id: "prompt-fixture" }] }));
      return;
    }
    const chunks = [];
    for await (const chunk of request) chunks.push(chunk);
    const body = JSON.parse(Buffer.concat(chunks));
    if (!body.stream) {
      response.setHeader("Content-Type", "application/json");
      response.end(JSON.stringify({ choices: [{ message: { content: "Fixture ready" }, finish_reason: "stop" }] }));
      return;
    }
    requests.push(body);
    const result = id => body.messages.findLast(item => item.role === "tool" && item.tool_call_id === id)?.content;
    let choice;
    if (!result("explain")) {
      choice = ["visualization", "explain", { reference_only: true }];
    } else if (!result("read")) {
      assert.match(result("explain"), /\[visualization reference\]/);
      assert.match(result("explain"), /composition/);
      choice = ["read_file", "read", { path: "observation.json", visualization_only: true }];
    } else if (!result("draw")) {
      choice = ["visualization", "draw", { view: "bar", result_id: "read", rows_path: "rows", label: "day", value: "value" }];
    } else {
      assert.match(result("draw"), /Visualization selected/);
    }
    const delta = choice ? { tool_calls: [{ index: 0, id: choice[1], type: "function",
      function: { name: choice[0], arguments: JSON.stringify(choice[2]) } }] } : { content: final };
    response.setHeader("Content-Type", "text/event-stream");
    response.end("data: " + JSON.stringify({ choices: [{ delta, finish_reason: choice ? "tool_calls" : "stop" }],
      usage: choice ? undefined : { prompt_tokens: 411, completion_tokens: 9 } }) + "\n\ndata: [DONE]\n\n");
  } catch (error) {
    failures.push(error.message);
    response.writeHead(400);
    response.end();
  }
});
model.listen(0, "127.0.0.1");
await once(model, "listening");
const app = {
  exe, appRoot: resolve("."), data: join(temp, "state"), reachable: false, isolatedBrowser: true,
  configure(config) {
    config.connections[0].base_url = "http://127.0.0.1:" + model.address().port;
    config.connections[0].model = "prompt-fixture";
    config.context.accounting = "estimated";
    config.agents[0].prompt_addendum = agentMarker;
    config.agents[0].toolset = Array.from(new Set([...config.agents[0].toolset, "visualization", "call_service", "image"]));
    const alternate = { ...config.agents[0], name: "Alternate", skills_disabled: true, toolset: ["read_file"], prompt_addendum: "" };
    delete alternate.owner_id;
    config.agents.push(alternate);
    config.shell.trusted_folders = [{ path: trusted, source: "settings" }];
  },
};
let harness;
try {
  harness = await start(app);
  const request = harness.context.request;
  const post = async (path, data) => {
    const result = await request.post(harness.base + path, { data, headers: { "X-AgentB-Mutation-Token": harness.mutationToken } });
    assert.ok(result.ok(), path + " " + await result.text());
    return result.json();
  };
  await post("/api/repositories", { path: workspace });
  const reply = await post("/api/sessions", { label: "Prompt fixture", repository: workspace });
  const id = reply.session.id;
  const route = "/api/prompt-inspection?session=" + encodeURIComponent(id);
  const unauthorized = await fetch(harness.base + route);
  assert.equal(unauthorized.status, 401);
  const page = await harness.context.newPage();
  page.on("pageerror", error => failures.push(error.message));
  await page.goto(harness.base + "/chat?setup=skip&session=" + id);
  await page.locator("#chat-task").fill(question);
  await page.locator("#chat-send").click();
  await page.getByText(final, { exact: true }).waitFor({ timeout: 25000 });
  assert.equal(requests.length, 4, failures.join("\n"));
  const first = requests[0], sent = requests.at(-1);
  assert.match(first.messages[0].content, /Current date: \d{4}-\d{2}-\d{2}\. Timezone: .+UTC[+-]\d{2}:\d{2}/);
  assert.ok(first.messages[0].content.includes(projectMarker) && first.messages[0].content.includes(agentMarker));
  assert.ok(!first.messages[0].content.includes("unrelated-trusted-workspace"));
  assert.match(first.tools.find(tool => tool.function.name === "image").function.description, /Renders an SVG illustration locally/);
  assert.equal(first.tools.find(tool => tool.function.name === "image").function.parameters.properties.count.maximum, 1);
  const lastResponse = await request.get(harness.base + route + "&view=last");
  assert.ok(lastResponse.ok(), await lastResponse.text());
  const { prompt: last } = await lastResponse.json();
  assert.equal(last.kind, "last_assembled");
  assert.equal(last.measured_tokens, 411);
  assert.deepEqual(last.tools.map(tool => tool.name), sent.tools.map(tool => tool.function.name));
  assert.equal(last.tools.find(tool => tool.name === "visualization").description, sent.tools.find(tool => tool.function.name === "visualization").function.description);
  assert.match(last.instructions, /Private project instructions omitted/);
  assert.match(last.instructions, /Private agent instructions omitted/);
  assert.ok(!JSON.stringify(last).includes(projectMarker) && !JSON.stringify(last).includes(agentMarker) &&
    !JSON.stringify(last).includes(workspace.replaceAll("\\", "\\\\")) && !JSON.stringify(last).includes(question));

  const beforeViewing = requests.length;
  await page.getByRole("button", { name: "File", exact: true }).click();
  await page.getByRole("menuitem", { name: "Settings…", exact: true }).click();
  await page.locator('.settings-nav [data-id="advanced"]').click();
  const trigger = page.getByRole("button", { name: "View effective prompt" });
  await trigger.click();
  const panel = page.getByRole("dialog", { name: "Effective prompt" });
  await expect(panel.getByText("Regenerated preview", { exact: true })).toBeVisible();
  await panel.getByRole("checkbox", { name: "Last assembled" }).check();
  await expect(panel.getByText("Last assembled request", { exact: true })).toBeVisible();
  await expect(panel.getByText("411", { exact: true })).toBeVisible();
  await panel.getByLabel("Inspect agent").selectOption({ label: "Alternate" });
  await expect(panel.getByText("Alternate", { exact: true }).last()).toBeVisible();
  await expect(panel.getByText(/visualization ·/)).toHaveCount(0);
  await panel.getByLabel("Inspect agent").selectOption("");
  await expect(panel.getByText(/visualization ·/)).toBeVisible();
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    assert.equal(await panel.evaluate(node => node.scrollWidth <= node.clientWidth + 1), true);
    await expect(panel.getByRole("button", { name: "Back to Advanced" })).toBeVisible();
    await page.screenshot({ path: join(evidence, "prompt-" + width + ".png") });
  }
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);
  await expect(trigger).toBeFocused();
  assert.equal(requests.length, beforeViewing, "the inspector contacted the model");
  assert.deepEqual(failures, []);
  const metrics = {
    requests: requests.length,
    firstSystem: Buffer.byteLength(first.messages[0].content),
    firstTools: Buffer.byteLength(JSON.stringify(first.tools)),
    firstPrompt: Buffer.byteLength(JSON.stringify(first.messages)),
    firstCall: "reference_only then authorized read and first-use visualization",
  };
  await writeFile(join(evidence, "prompt-metrics.json"), JSON.stringify(metrics, null, 2) + "\n");
  console.log("Serialized requests, pre-call reference, redacted live snapshot, alternate-agent preview, no outbound inspector work and layout passed.");
} finally {
  if (harness) await harness.stop();
  model.closeAllConnections();
  await new Promise(done => model.close(done));
  removeTreeWithinAllowedRoots(temp, [tmpdir()], "effective prompt acceptance fixture");
}
