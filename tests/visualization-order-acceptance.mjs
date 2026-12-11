import assert from "node:assert/strict";
import { once } from "node:events";
import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { expect } from "@playwright/test";
import { start, waitFor } from "./ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "./layout-gate.mjs";
import { removeTreeWithinAllowedRoots } from "../tools/removal-guard.mjs";

const exe = resolve(process.argv[2]);
const evidence = resolve(process.argv[3] || "logs/evidence/visualization-order");
await mkdir(evidence, { recursive: true });
const temp = await mkdtemp(join(tmpdir(), "agentb-viz-order-"));
const days = Array.from({ length: 7 }, (_, index) => ({ day: `2026-04-0${index + 1}`, visitors: [25, 27, 21, 33, 36, 67, 44][index] }));
const visitors = Array.from({ length: 72 }, (_, index) => ({ district: `District ${index + 1}`, planned: index + 2, actual: index + 1 }));
const channels = [{ channel: "Direct", visits: 75 }, { channel: "Referral", visits: 25 }];
const events = [
  { at: "2026-04-03T09:00:00.123456789", event: "Failover", end: "2026-04-03T09:30:00" },
  { at: "2026-04-03T08:00:00", event: "Detection" },
  { at: "2026-04-03T09:05:00", event: "Traffic restored" },
  { at: "2026-04-03T13:00:00", event: "Recovery" },
];
const requestText = "Show the trend, category counts, channel share and incident history, with their data.";
const sequence = [
  ["", [["read_file", "weekly", { path: "weekly.json", visualization_only: true }],
    ["read_file", "districts", { path: "districts.json", visualization_only: true }],
    ["read_file", "history", { path: "history.json", visualization_only: true }]]],
  ["Saturday was the busiest day.", [["visualization", "trend", { result_id: "weekly", view: "line", title: "Daily visits" }],
    ["visualization", "invalid", { result_id: "weekly", view: "bar", value: "missing" }],
    ["visualization", "seven", { result_id: "weekly", view: "bar", title: "Visits by day" }]]],
  ["Each district has paired planned and actual counts.", [["visualization", "comparison", { result_id: "districts", view: "comparison", title: "Planned and actual visits" }]]],
  ["Direct visits make up three quarters.", [["visualization", "share", { sample_rows: channels, view: "pie", title: "By channel" }]]],
  ["Recovery took the longest after traffic was restored.", [["visualization", "timeline", { result_id: "history", view: "timeline", end: "end", title: "Incident timeline" }]]],
  ["The report includes the exact values.", []],
];
const seen = new Set();
const model = createServer(async (request, response) => {
  const parts = [];
  for await (const part of request) parts.push(part);
  const payload = parts.length ? JSON.parse(Buffer.concat(parts)) : {};
  if (request.url.endsWith("/models")) {
    response.setHeader("Content-Type", "application/json");
    response.end(JSON.stringify({ data: [{ id: "ui-harness" }] }));
    return;
  }
  if (!payload.stream) {
    response.setHeader("Content-Type", "application/json");
    response.end(JSON.stringify({ choices: [{ message: { content: "Synthetic visits" }, finish_reason: "stop" }] }));
    return;
  }
  const past = payload.messages.slice(payload.messages.findLastIndex(message => message.role === "user") + 1);
  for (const message of past) if (message.role === "tool") {
    seen.add(message.tool_call_id);
    if (message.tool_call_id === "invalid") assert.match(message.content, /value "missing" is not a field of the selected rows/);
  }
  const [content, calls] = sequence.find(([, actions]) => actions.some(([, id]) => !seen.has(id))) || sequence.at(-1);
  const delta = { content };
  if (calls.length) delta.tool_calls = calls.map(([name, id, args], index) =>
    ({ index, id, type: "function", function: { name, arguments: JSON.stringify(args) } }));
  response.setHeader("Content-Type", "text/event-stream");
  response.end("data: " + JSON.stringify({ choices: [{ delta, finish_reason: calls.length ? "tool_calls" : "stop" }] }) + "\n\ndata: [DONE]\n\n");
});
model.listen(0, "127.0.0.1");
await once(model, "listening");
const app = {
  exe, appRoot: resolve("."), data: join(temp, "state"), reachable: false, isolatedBrowser: true,
  configure(config) {
    config.connections[0].base_url = `http://127.0.0.1:${model.address().port}`;
    config.agents[0].toolset.push("visualization");
    config.run.max_turns = 12;
  },
};
let harness;
try {
  harness = await start(app);
  const [id] = Object.keys(harness.initial.sessions);
  const folder = harness.initial.sessions[id].workspace_dir;
  await Promise.all([
    writeFile(join(folder, "weekly.json"), JSON.stringify({ observations: days })),
    writeFile(join(folder, "districts.json"), JSON.stringify({ counts: visitors })),
    writeFile(join(folder, "history.json"), JSON.stringify({ records: events })),
  ]);
  async function openPage() {
    await harness.context.grantPermissions(["clipboard-read", "clipboard-write"]);
    const tab = await harness.context.newPage();
    tab.on("pageerror", error => console.error(error.message));
    await tab.addInitScript(() => localStorage.setItem("agentb.chat-list", '{"hidden":true}'));
    await tab.goto(harness.base + "/chat?setup=skip&session=" + id);
    return tab;
  }
  let page = await openPage();
  const expected = ["Daily visits", "Visits by day", "Planned and actual visits", "By channel", "Incident timeline"];
  const cards = () => page.locator(".chat-visualization");
  const dialog = () => page.getByRole("dialog", { name: "Visualization breakdown" });
  const verifyOrder = async () => {
    await expect(cards().locator(".visualization-content > strong")).toHaveText(expected, { timeout: 20000 });
    const order = await page.locator(".chat-response-rows").evaluate(container =>
      Array.from(container.children).map(row => row.querySelector(".visualization-content > strong")?.textContent || row.textContent));
    assert.ok(order.findIndex(text => text.includes("Saturday was")) < order.indexOf("Daily visits"));
    assert.ok(order.findIndex(text => text.includes("Each district")) < order.indexOf("Planned and actual visits"));
    assert.ok(order.indexOf("Incident timeline") < order.findIndex(text => text.includes("report includes")));
    assert.equal(await cards().getByText("Sample data").count(), 0);
    assert.equal(await cards().getByText(/As of/).count(), 0);
    assert.equal(await cards().nth(1).locator(".visualization-bar-row").count(), 7);
    assert.match(await cards().nth(3).locator("svg").textContent(), /75%/);
    assert.match(await cards().nth(4).locator("svg").textContent(), /04-03 08:00/);
  };
  const save = async (container, action, filename) => {
    await container.getByRole("button", { name: "Download", exact: true }).click();
    const download = page.waitForEvent("download");
    await container.getByRole("link", { name: action, exact: true }).press("Enter");
    const file = await download;
    assert.equal(file.suggestedFilename(), filename);
    await file.saveAs(join(evidence, filename));
  };
  await page.locator("#chat-task").fill(requestText);
  await page.locator("#chat-send").click();
  await page.getByText("The report includes the exact values.").waitFor({ timeout: 20000 });
  await verifyOrder();
  assert.ok(seen.has("trend") && seen.has("invalid") && seen.has("seven"));
  assert.equal((await page.request.get(harness.base + "/api/visualization-workbook?" + new URLSearchParams({
    session: "unknown", entry_key: "tool:comparison",
  }))).status(), 404);
  const workbook = await page.request.get(harness.base + "/api/visualization-workbook?" + new URLSearchParams({
    session: id, entry_key: "tool:comparison",
  }));
  assert.equal(workbook.status(), 200, workbook.status() === 200 ? "" : await workbook.text());
  await writeFile(join(evidence, "workbook-response.xlsx"), await workbook.body());
  const districtCard = cards().nth(2);
  await districtCard.getByRole("button", { name: "Show all data" }).click();
  await dialog().getByRole("button", { name: "Next" }).click();
  await expect(dialog().getByRole("cell", { name: "District 17", exact: true })).toBeVisible();
  await expect(dialog().getByRole("button", { name: "Copy data", exact: true })).toHaveCount(0);
  while (await dialog().getByRole("button", { name: "Next" }).isEnabled()) {
    await dialog().getByRole("button", { name: "Next" }).click();
  }
  await expect(dialog().getByRole("cell", { name: "District 72", exact: true })).toBeVisible();
  await save(dialog(), "Download CSV", "planned-and-actual-visits.csv");
  await save(dialog(), "Download Excel (.xlsx)", "planned-and-actual-visits.xlsx");
  const csv = await readFile(join(evidence, "planned-and-actual-visits.csv"), "utf8");
  assert.equal(csv.split("\r\n").length, 74);
  assert.match(csv, /"District 72","73","72"/);
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  await expect(districtCard.getByRole("button", { name: "Show all data" })).toBeFocused();
  await save(cards().nth(4), "Download chart image", "incident-timeline.svg");
  assert.match(await readFile(join(evidence, "incident-timeline.svg"), "utf8"), /Incident timeline.*|Recovery/);
  await harness.stop();
  harness = await start({ ...app, reuseConfig: true });
  page = await openPage();
  await verifyOrder();
  for (const [width, height] of [[304, 600], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    for (const [index, view] of [[0, "line"], [1, "bar"], [3, "pie"], [4, "timeline"]]) {
      const card = cards().nth(index);
      await card.scrollIntoViewIfNeeded();
      assert.equal(await card.evaluate(node => node.scrollWidth <= node.clientWidth + 1), true);
      await page.screenshot({ path: join(evidence, `${view}-${width}.png`) });
    }
    await cards().nth(2).getByRole("button", { name: "Show all data" }).click();
    const close = dialog().getByRole("button", { name: "Back to chat" });
    await expect(close).toBeVisible();
    assert.deepEqual(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".chat-visualization-dialog")), []);
    await page.screenshot({ path: join(evidence, `expanded-${width}.png`) });
    await close.click();
  }
  console.log("Ordered tool cards and retained exports passed");
} finally {
  if (harness) await harness.stop();
  model.closeAllConnections();
  await new Promise(done => model.close(done));
  removeTreeWithinAllowedRoots(temp, [tmpdir()], "visualization order fixture");
}
