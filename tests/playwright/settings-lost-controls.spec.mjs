// The controls 747daeac left without a page: a downloaded model's own buttons and the tool
// limits, each used once from Settings. Image routing is image-routing.spec.mjs.
import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { expect, test } from "@playwright/test";
import { start } from "../ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";
import { removeTreeWithinAllowedRoots } from "../../tools/removal-guard.mjs";

const repo = resolve(fileURLToPath(new URL("../../", import.meta.url)));
const sizes = [[304, 430], [1280, 860], [1920, 1080]];
let root, exe;

test.beforeAll(async () => {
  root = await mkdtemp(join(tmpdir(), "agentb-lost-controls-"));
  exe = process.env.AGENTB_TEST_EXE || join(root, "Agent_b.exe");
  if (!process.env.AGENTB_TEST_EXE) await promisify(execFile)(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
});
test.afterAll(async () => { if (root) await removeTreeWithinAllowedRoots(root, [tmpdir()]); });

const bus = () => performance.getEntriesByType("resource").find(entry => /\/bus\.js(?:\?|$)/.test(entry.name))?.name;

async function look(page, area, name) {
  for (const [width, height] of sizes) {
    await page.setViewportSize({ width, height });
    await page.locator(area).first().scrollIntoViewIfNeeded();
    if (process.env.PROOF) await page.screenshot({ path: join(process.env.PROOF, `${name}-${width}.png`) });
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, area)), `${name} at ${width}`).toEqual([]);
  }
  await page.setViewportSize({ width: 1280, height: 860 });
}

test("a downloaded model is started, stopped, changed and removed from Settings", async () => {
  test.setTimeout(120_000);
  const app = await start({ exe, appRoot: repo, data: join(root, "installed"), configure(config) {
    Object.assign(config.connections[0], { id: "installed-local", label: "Local", model: "fixture-model", stop_when_idle_minutes: 60 });
    config.agents[0].b = "installed-local";
  } });
  try {
    const page = await app.context.newPage();
    const sent = [];
    const state = value => ({ connection_id: "installed-local", state: value, reason: "requested", model: "fixture-model", bytes: 1024 ** 3 });
    for (const action of ["start", "stop"]) await page.route(`**/api/model/${action}`, route => { sent.push(`${action} ${route.request().postDataJSON().connection_id}`); return route.fulfill({ json: state(action === "start" ? "running" : "stopped") }); });
    await page.route("**/api/model-install?remove=*", route => { sent.push(`${route.request().method()} ${new URL(route.request().url()).searchParams.get("remove")}`); return route.fulfill({ json: {} }); });
    await page.goto(`${app.base}/chat?setup=skip#settings/agents`);
    await expect(page.locator(".model-detail")).toBeVisible();
    await page.evaluate(async ({ url, data }) => (await import(url)).reduce({ type: "model.state", data }), { url: await page.evaluate(bus), data: state("stopped") });
    const model = page.locator('[data-managed-model="installed-local"]');
    await expect(model.locator("[data-managed-status]")).toContainText("1.0 GB · stopped");
    await model.getByRole("button", { name: "Start", exact: true }).click();
    await expect(model.locator("[data-managed-status]")).toContainText("running");
    await look(page, ".model-master-detail", "downloaded-model");
    await model.getByRole("button", { name: "Stop", exact: true }).click();
    await expect(model.locator("[data-managed-status]")).toContainText("stopped");
    await model.getByRole("button", { name: "Remove", exact: true }).click();
    const dialog = page.getByRole("dialog").filter({ hasText: "Remove" }).last();
    await expect(dialog).toContainText("the downloaded model");
    await dialog.getByRole("button", { name: "Remove", exact: true }).click();
    await expect.poll(() => sent).toEqual(["start installed-local", "stop installed-local", "DELETE installed-local"]);
    await page.locator(".model-detail").getByRole("button", { name: "Change", exact: true }).click();
    await expect(page).toHaveURL(/\/setup\?from=settings/);
  } finally { await app.stop(); }
});

test("a tool limit is typed, saved with the page and set back to automatic", async () => {
  test.setTimeout(120_000);
  const app = await start({ exe, appRoot: repo, data: join(root, "limits") });
  try {
    const page = await app.context.newPage();
    await page.goto(`${app.base}/chat?setup=skip#settings/agents`);
    const limit = page.locator('[data-path="tools.read_file.default_limit"]');
    const saved = async () => (await app.getState()).config.tools.read_file.default_limit;
    const automatic = await saved();
    await expect(limit).toHaveValue("");
    for (const [typed, stored] of [["12345", 12345], ["", automatic]]) {
      await limit.fill(typed);
      await page.locator('[data-action="settings-save"]').click();
      await expect.poll(saved).toBe(stored);
      await page.reload();
      await expect(limit).toHaveValue(typed);
    }
    await look(page, ".settings-pattern-group:has([data-path='tools.read_file.default_limit'])", "tool-limits");
  } finally { await app.stop(); }
});
