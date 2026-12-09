// Item 36j: an existing connection that does not keep reasoning, and an agent that does not
// think, are left as they are and offered it. The real app with the stand-in model.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/reasoning-defaults-acceptance.mjs
// AGENTB_REASONING_OUT=<folder> keeps the captures there.
import assert from "node:assert/strict";
import { mkdtemp, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { start } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const out = process.env.AGENTB_REASONING_OUT ? resolve(process.env.AGENTB_REASONING_OUT) : "";
let harness, page, data;

const open = (reuseConfig = false) => start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data, reuseConfig, viewport: { width: 1280, height: 860 }, configure: (config) => { if (!reuseConfig) config.agents[0].thinking = false; } });
const settingsFile = () => readFile(join(data, "harness.json"), "utf8");
// what the file says of the harness connection's model and the agent
const stored = async () => {
  const config = JSON.parse(await settingsFile());
  const connection = config.connections.find((item) => item.id === "ui");
  const model = (connection.models || []).find((item) => item.model === connection.model) || connection;
  return { preserve: model.reasoning?.preserve, enabled: model.reasoning?.enabled, thinking: config.agents.find((agent) => agent.name === "UI")?.thinking };
};

before(async () => {
  data = join(await mkdtemp(join(tmpdir(), "agentb-36j-")), "data");
  harness = await open();
});

after(async () => { await harness?.stop(); });

const capture = async (name) => { if (out) await page.screenshot({ path: join(out, `36j-${name}-1280x860.png`) }); };

async function openModelAdvanced() {
  await page.goto(`${harness.base}/chat#settings/models`);
  const row = page.locator('.model-row[data-id="ui"]');
  await row.waitFor();
  if (await row.getAttribute("aria-expanded") !== "true") await row.click();
  const edit = page.locator('[data-action="edit-model"][data-id="ui"]');
  if (await edit.isVisible()) await edit.click();
  const advanced = page.locator(".connection-defaults").first();
  if (await advanced.getAttribute("open") === null) await advanced.locator("summary").click();
}

test("an existing connection and agent with reasoning off are unchanged by a start and a second start 36j", async () => {
  assert.deepEqual(await stored(), { preserve: false, enabled: false, thinking: false });
  await harness.stop();
  harness = await open(true);
  assert.deepEqual(await stored(), { preserve: false, enabled: false, thinking: false });
});

test("preserve shows its cost and the recommendation; Recommended proposes it, ignored writes nothing, saved writes it 36j", async () => {
  page = await harness.context.newPage();
  await openModelAdvanced();
  const preserve = page.locator('[data-path="connections.ui.reasoning.preserve"]');
  await preserve.waitFor();
  const beside = await preserve.evaluate((node) => node.parentElement.textContent.trim());
  assert.match(beside, /recommended: on · fills the context sooner/);
  await preserve.scrollIntoViewIfNeeded();
  await capture("preserve-recommended");
  const untouched = await settingsFile();
  await page.locator('[data-action="recommended-connection"][data-id="ui"]').click();
  await page.locator(".connection-editor").getByText(/Proposed: .*preserve/).waitFor();
  assert.equal(await preserve.getAttribute("aria-checked"), "true", "proposed, not saved");
  assert.equal(await settingsFile(), untouched, "a proposal writes nothing");
  // left: a reload drops it and the file is as it was
  await page.reload();
  await openModelAdvanced();
  assert.equal(await page.locator('[data-path="connections.ui.reasoning.preserve"]').getAttribute("aria-checked"), "false");
  assert.equal(await settingsFile(), untouched);
  // accepted: his Save writes it
  await page.locator('[data-action="recommended-connection"][data-id="ui"]').click();
  await page.locator(".connection-editor").getByText(/Proposed: .*preserve/).waitFor();
  await page.locator('[data-action="edit-connection-save"]').click();
  for (let tries = 0; tries < 50 && (await stored()).preserve !== true; tries++) await page.waitForTimeout(100);
  assert.equal((await stored()).preserve, true);
});

test("an agent that does not think is offered it beside its switch 36j", async () => {
  await page.goto(`${harness.base}/chat#settings/agents?agent=ui`);
  await page.locator("#panel-agent-name").getByText("UI", { exact: true }).waitFor();
  const advanced = page.locator(".agent-advanced");
  if (await advanced.getAttribute("open") === null) await advanced.locator("summary").click();
  const control = page.locator(".profile-thinking-control");
  assert.equal(await control.locator('[data-action="thinking"]').getAttribute("aria-checked"), "false");
  assert.equal((await control.textContent()).trim(), "recommended: on");
  await control.scrollIntoViewIfNeeded();
  await capture("thinking-recommended");
  assert.equal((await stored()).thinking, false, "the agent is not changed");
});
