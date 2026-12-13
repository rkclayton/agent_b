import assert from "node:assert/strict";
import { once } from "node:events";
import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { expect } from "@playwright/test";
import { removeTreeWithinAllowedRoots } from "../tools/removal-guard.mjs";
import { start } from "./ui-harness.mjs";

const exe = resolve(process.argv[2]);
const evidence = resolve(process.argv[3] || "logs/evidence/visualization-composition");
const temp = await mkdtemp(join(tmpdir(), "agentb-visualization-composition-"));
await mkdir(evidence, { recursive: true });
const measurement = rain => ({ hourly: [
  { time: "2026-12-12T10:00:00Z", rain: 1.25, unit: "mm" },
  { time: "2026-12-12T11:00:00Z", rain, unit: "mm" },
] });
const before = { devices: [{ id: "north", reading: -7.25 }, { id: "south", reading: 10 }] };
const after = { devices: [{ id: "north", reading: -6.50 }, { id: "south", reading: 10 }] };
const left = '<section layout="columns"><h2>Hourly weather</h2><section><p>Total rain</p><ab-value ref="rain"/></section><ab-chart ref="hours"/><ab-caption ref="caption"/><ab-source ref="source"/></section>';
const right = '<article layout="stack" space="wide"><h2>Weather and devices</h2><figure><ab-chart ref="hours"/><figcaption>Agent estimate 999</figcaption></figure><section layout="row"><ab-value ref="rain"/><ab-source ref="source"/></section><ab-table ref="changes"/></article>';
const rejection = '<section style="display:none"><p>Removed fixture content</p></section>';
const compose = (html, read, derived, withChanges = false) => ({
  view: "table", result_id: read, rows_path: "hourly",
  composition: { version: 1, html,
    bindings: [{ id: "rain", result_id: derived, row: 0, field: "total", type: "number", proposed: 9 }],
    components: [
      { id: "hours", result_id: read, options: { view: "line", rows_path: "hourly", label: "time", value: "rain", unit: "unit", title: "Hourly rain" } },
      { id: "source", result_id: read },
      withChanges
        ? { id: "changes", result_id: "after", options: { view: "before_after", baseline_result_id: "before", rows_path: "devices", baseline_rows_path: "devices", key: "id", fields: ["reading"], title: "Device changes" } }
        : { id: "caption", text: "Recorded hourly observations." },
    ],
  },
});
const read = (id, path) => ["read_file", id, { path, visualization_only: true }];
const calculate = (id, source) => ["call_service", id, { aggregate: {
  mode: "compute", result_id: source, rows: "body.hourly[]",
  measures: [{ as: "total", op: "sum", field: "rain", unit_field: "unit", places: 2 }],
} }];
const scripts = [
  {
    prompt: "Compare the fixture observations",
    steps: [
      ["", [read("weather-first", "weather.json"), read("before", "before.json"), read("after", "after.json")]],
      ["", [calculate("sum-first", "weather-first")]],
      ["The source records two hours.", [
        ["visualization", "left", compose(left, "weather-first", "sum-first")],
        ["visualization", "right", compose(right, "weather-first", "sum-first", true)],
        ["visualization", "rejected", compose(rejection, "weather-first", "sum-first")],
      ]],
      ["The first comparison is ready.", []],
    ],
  },
  {
    prompt: "Show the newly recorded values",
    steps: [
      ["", [read("weather-next", "weather.json")]],
      ["", [calculate("sum-next", "weather-next")]],
      ["The new source changed one observed value.", [["visualization", "updated", compose(left, "weather-next", "sum-next")]]],
      ["The updated comparison is ready.", []],
    ],
  },
];
const requestSizes = [];
const seenResults = new Map();
const model = createServer(async (request, response) => {
  try {
    if (request.url.endsWith("/models")) {
      response.setHeader("Content-Type", "application/json");
      response.end(JSON.stringify({ data: [{ id: "ui-harness" }] }));
      return;
    }
    const chunks = [];
    for await (const chunk of request) chunks.push(chunk);
    const wire = Buffer.concat(chunks);
    const payload = JSON.parse(wire);
    if (!payload.stream) {
      response.setHeader("Content-Type", "application/json");
      response.end(JSON.stringify({ choices: [{ message: { content: "Fixture visualization" }, finish_reason: "stop" }] }));
      return;
    }
    requestSizes.push(wire.length);
    const current = payload.messages.findLastIndex(message => message.role === "user");
    const script = scripts.find(item => String(payload.messages[current].content).includes(item.prompt));
    assert.ok(script, "unexpected fixture chat");
    const last = payload.messages.slice(current + 1);
    const seen = new Set();
    for (const message of last) {
      if (message.role === "tool") {
        seen.add(message.tool_call_id);
        seenResults.set(message.tool_call_id, String(message.content));
      }
    }
    const [content, calls] = script.steps.find(([, actions]) => actions.some(([, id]) => !seen.has(id))) || script.steps.at(-1);
    const delta = { content };
    if (calls.length) delta.tool_calls = calls.map(([name, id, arguments_], index) =>
      ({ index, id, type: "function", function: { name, arguments: JSON.stringify(arguments_) } }));
    response.setHeader("Content-Type", "text/event-stream");
    response.end("data: " + JSON.stringify({ choices: [{ delta, finish_reason: calls.length ? "tool_calls" : "stop" }] }) + "\n\ndata: [DONE]\n\n");
  } catch (error) {
    console.error(error.message);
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
    for (const name of ["visualization", "call_service"]) {
      if (!config.agents[0].toolset.includes(name)) config.agents[0].toolset.push(name);
    }
    config.run.max_turns = 10;
  },
};
let harness;
try {
  harness = await start(app);
  const [id] = Object.keys(harness.initial.sessions);
  const folder = harness.initial.sessions[id].workspace_dir;
  await Promise.all([
    writeFile(join(folder, "weather.json"), JSON.stringify(measurement(2.50))),
    writeFile(join(folder, "before.json"), JSON.stringify(before)),
    writeFile(join(folder, "after.json"), JSON.stringify(after)),
  ]);
  const openPage = async () => {
    const tab = await harness.context.newPage();
    await tab.addInitScript(() => localStorage.setItem("agentb.chat-list", '{"hidden":true}'));
    await tab.goto(harness.base + "/chat?setup=skip&session=" + id);
    return tab;
  };
  let page = await openPage();
  const composed = () => page.locator(".chat-visualization").filter({ has: page.locator(".visualization-composition") });
  const send = async (index, answer) => {
    await page.locator("#chat-task").fill(scripts[index].prompt);
    await page.locator("#chat-send").click();
    await page.getByText(answer, { exact: true }).waitFor({ timeout: 30000 });
  };
  const dialog = () => page.getByRole("dialog", { name: "Visualization breakdown" });
  const assertExact = async (card, amount) => {
    await expect(card.locator(".visualization-composition-value")).toHaveText(amount + " mm");
    await expect(card.getByText("Agent proposal 9", { exact: true })).toBeVisible();
    await expect(card.getByText("Hourly rain", { exact: true })).toBeVisible();
  };
  const download = async (card, label, file) => {
    await card.getByRole("button", { name: "Download", exact: true }).click();
    const requested = page.waitForEvent("download");
    await card.getByRole("link", { name: label, exact: true }).press("Enter");
    await (await requested).saveAs(join(evidence, file));
  };
  await send(0, "The first comparison is ready.");
  await expect(composed()).toHaveCount(2);
  await assertExact(composed().nth(0), "3.75");
  await assertExact(composed().nth(1), "3.75");
  await expect(composed().nth(1).getByText("Device changes", { exact: true })).toBeVisible();
  await expect(composed().nth(1).getByText("Agent estimate 999", { exact: true })).toBeVisible();
  await expect(page.getByText(/attribute "style" on section needs a supported name and value/).last()).toBeVisible();
  await expect(page.locator(".chat-visualization").getByText("Removed fixture content")).toHaveCount(0);
  await download(composed().nth(0), "Download CSV", "before.csv");
  await download(composed().nth(0), "Download Excel (.xlsx)", "before.xlsx");
  assert.match(await readFile(join(evidence, "before.csv"), "utf8"), /"3\.75","mm","sum-first","Checked against source"/);
  await writeFile(join(folder, "weather.json"), JSON.stringify(measurement(4.25)));
  await send(1, "The updated comparison is ready.");
  await expect(composed()).toHaveCount(3);
  await assertExact(composed().nth(0), "3.75");
  await assertExact(composed().nth(2), "5.5");
  await download(composed().nth(2), "Download CSV", "after.csv");
  await download(composed().nth(2), "Download Excel (.xlsx)", "after.xlsx");
  await download(composed().nth(2), "Download Hourly rain image", "after.svg");
  assert.match(await readFile(join(evidence, "after.csv"), "utf8"), /"5\.5","mm","sum-next","Checked against source"/);
  assert.match(await readFile(join(evidence, "after.svg"), "utf8"), /Hourly rain/);
  await harness.stop();
  harness = await start({ ...app, reuseConfig: true });
  page = await openPage();
  await expect(composed()).toHaveCount(3);
  await assertExact(composed().nth(0), "3.75");
  await assertExact(composed().nth(2), "5.5");
  const sizes = [[304, 254], [1280, 860], [1920, 1080]];
  const checks = [];
  for (const [width, height] of sizes) {
    await page.setViewportSize({ width, height });
    for (const index of [0, 1]) {
      const card = composed().nth(index);
      await card.locator("h2").scrollIntoViewIfNeeded();
      assert.equal(await card.evaluate(node => node.scrollWidth <= node.clientWidth + 1), true);
      await page.screenshot({ path: join(evidence, "inline-" + index + "-" + width + ".png") });
      await card.getByRole("button", { name: "Show all data" }).click();
      await expect(dialog().getByRole("button", { name: "Back to chat" })).toBeVisible();
      await expect(dialog().locator(".visualization-composition-value")).toHaveText("3.75 mm");
      assert.equal(await dialog().evaluate(node => node.scrollWidth <= node.clientWidth + 1), true);
      await page.screenshot({ path: join(evidence, "expanded-" + index + "-" + width + ".png") });
      await dialog().getByText("Source inputs", { exact: true }).click();
      await expect(dialog().getByText("Calculated from weather-first", { exact: true })).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(dialog()).toHaveCount(0);
      await expect(card.getByRole("button", { name: "Show all data" })).toBeFocused();
      checks.push({ width, height, layout: index, wrapped: true, exact: "3.75 mm" });
    }
  }
  const metrics = {
    checks, requests: requestSizes.length, peakRequestBytes: Math.max(...requestSizes),
    layoutResultBytes: Buffer.byteLength(seenResults.get("left") || ""),
  };
  await writeFile(join(evidence, "composition-measurements.json"), JSON.stringify(metrics, null, 2) + "\n");
  console.log("Composition layouts, source inspection, safe fallback, changed source and retained exports passed.");
} finally {
  if (harness) await harness.stop();
  model.closeAllConnections();
  await new Promise(done => model.close(done));
  removeTreeWithinAllowedRoots(temp, [tmpdir()], "visualization composition fixture");
}
