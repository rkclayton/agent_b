import assert from "node:assert/strict";
import { mkdtemp, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { start } from "./ui-harness.mjs";

// Item 36n: a model's Advanced page shows "Compact at" and "Compact when a run ends, from" as
// percents with their tokens; 39 and 96 are refused at the field with the range; a saved value
// is stored for that model only.
const app = resolve(process.env.AGENTB_APP || ".");
const out = process.env.AGENTB_COMPACTION_OUT ? resolve(process.env.AGENTB_COMPACTION_OUT) : "";
let harness, page, data;

const settings = async () => JSON.parse(await readFile(join(data, "harness.json"), "utf8"));
const capture = async (name) => { if (out) await page.screenshot({ path: join(out, `36n-${name}-1280x860.png`) }); };

before(async () => {
  data = join(await mkdtemp(join(tmpdir(), "agentb-36n-")), "data");
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data, viewport: { width: 1280, height: 860 } });
  page = await harness.context.newPage();
});

after(async () => { await harness?.stop(); });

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

const hard = () => page.locator('[data-path="connections.ui.context.compact_at_pct"]');
const soft = () => page.locator('[data-path="connections.ui.context.compact_when_done_pct"]');
const save = async () => { await page.locator('[data-action="edit-connection-save"]').click(); await page.waitForTimeout(400); };

test("both lines are shown with their tokens and nothing is stored for him 36n", async () => {
  const before = JSON.stringify(await settings());
  await openModelAdvanced();
  await hard().waitFor();
  await hard().scrollIntoViewIfNeeded();
  const hardRow = await hard().evaluate((node) => node.closest(".field, .setting-row, label, div").textContent.replace(/\s+/g, " ").trim());
  const softRow = await soft().evaluate((node) => node.closest(".field, .setting-row, label, div").textContent.replace(/\s+/g, " ").trim());
  const installation = Math.round((await settings()).context.summary_pct * 100);
  assert.match(hardRow, new RegExp(`blank: ${installation}% · [\\d,]+ tokens`));
  assert.match(softRow, /[\d,]+ tokens/);
  await page.getByText("Compact at (%)").first().waitFor();
  await page.getByText("Compact when a run ends, from (%)").first().waitFor();
  assert.equal(await soft().inputValue(), "65");
  await capture("both-lines");
  assert.equal(JSON.stringify(await settings()), before, "opening the page wrote nothing");
});

test("39 and 96 are refused at the field with the range; 75 and 60 are stored for this model 36n", async () => {
  for (const value of ["39", "96"]) {
    await hard().fill(value);
    await save();
    await page.getByText("Compact at must be from 40 to 95 percent").first().waitFor({ timeout: 5000 });
    if (value === "39") await capture("refused-39");
  }
  await openModelAdvanced();
  await hard().fill("75");
  await soft().fill("60");
  await save();
  for (let tries = 0; tries < 50; tries++) {
    const connection = (await settings()).connections.find((item) => item.id === "ui");
    const model = (connection.models || []).find((item) => item.model === connection.model) || connection;
    if (model.context?.compact_at_pct === .75) {
      assert.equal(model.context.compact_when_done_pct, .6);
      await openModelAdvanced();
      await hard().scrollIntoViewIfNeeded();
      await capture("saved-75-60");
      return;
    }
    await page.waitForTimeout(100);
  }
  assert.fail("75 and 60 were not stored");
});
