// The controls 747daeac left without a page: a downloaded model's own buttons, the tool
// limits, skills and language servers, each used once from Settings. Image routing is image-routing.spec.mjs.
import { execFile } from "node:child_process";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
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

test("a skill folder is added, removed, and an agent's own skill is shared and deleted", async () => {
  test.setTimeout(120_000);
  const data = join(root, "skills"), source = join(root, "import", "fixture-capture");
  await mkdir(source, { recursive: true });
  await writeFile(join(source, "SKILL.md"), `---\nname: fixture-capture\ndescription: A fixture capture.\ncapture_flow: Fixture receipts\ncapture_kinds: [image]\ncapture_folder: ${join(root, "missing-scans")}\n---\nFile the fixture.\n`);
  const app = await start({ exe, appRoot: repo, data });
  try {
    const page = await app.context.newPage();
    await page.route("**/api/folder-picker", route => route.fulfill({ json: { path: source } }));
    // the agent's own skills are answered here; the calls the buttons make are what is checked
    let owned = [{ name: "own-one" }, { name: "own-two" }];
    const sent = [];
    await page.route("**/api/skills", route => {
      const body = route.request().postDataJSON();
      if (!body.action.startsWith("owned-")) return route.fallback();
      if (body.action !== "owned-list") { sent.push(`${body.action} ${body.name} ${body.agent_id}`); owned = owned.filter(item => item.name !== body.name); }
      return route.fulfill({ json: { owned_skills: owned } });
    });
    await page.goto(`${app.base}/chat?setup=skip#settings/skills`);
    const group = page.locator(".settings-pattern-group:has([data-action='skill-add-pick'])");
    const added = group.locator('[data-skill="fixture-capture"]');
    const press = name => group.getByRole("button", { name, exact: true }).click();
    const confirm = name => page.locator("[data-card=confirm]").getByRole("button", { name, exact: true }).click();
    await press("Add skill folder");
    await expect(group.locator(".skill-add-preview")).toContainText("fixture-capture");
    await look(page, ".settings-pattern-group:has([data-action='skill-add-pick'])", "skills-preview");
    await press("Cancel");
    await expect(group.locator(".skill-add-preview")).toHaveCount(0);
    await expect(added).toHaveCount(0);
    await press("Add skill folder");
    await press("Add selected");
    await expect(added).toContainText("Folder unavailable. Check the path and permissions.");
    await look(page, ".settings-pattern-group:has([data-action='skill-add-pick'])", "skills");
    await added.getByRole("button", { name: "Remove", exact: true }).click();
    await confirm("Cancel");
    await expect(added).toHaveCount(1);
    await added.getByRole("button", { name: "Remove", exact: true }).click();
    await page.locator("[data-card=confirm]").getByRole("button").filter({ hasText: /Remove/ }).click();
    await expect(added).toHaveCount(0);
    await group.locator('[data-owned-skill="own-one"]').getByRole("button", { name: "Move to shared" }).click();
    await expect(group.locator('[data-owned-skill="own-one"]')).toHaveCount(0);
    await group.locator('[data-owned-skill="own-two"]').getByRole("button", { name: "Delete" }).click();
    await page.locator("[data-card=confirm]").getByRole("button").filter({ hasText: /Delete|Remove/ }).click();
    await expect.poll(() => sent).toEqual(["owned-share own-one ui", "owned-delete own-two ui"]);
  } finally { await app.stop(); }
});

test("a skill opens, rejects a bad save and restores earlier instructions", async () => {
  test.setTimeout(120_000);
  const app = await start({ exe, appRoot: repo, data: join(root, "editor") });
  try {
    const page = await app.context.newPage();
    const action = id => page.locator('[data-action="' + id + '"]').first().click();
    const view = page.locator(".skill-document");
    const proof = async name => {
      for (const width of [1280, 390]) {
        await page.setViewportSize({ width, height: 844 });
        if (name === "versions") await page.locator(".skill-versions").scrollIntoViewIfNeeded();
        if (process.env.PROOF) await page.screenshot({ path: join(process.env.PROOF, name + "-" + width + ".png") });
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".skill-document")), name + width).toEqual([]);
      }
    };
    await page.goto(app.base + "/chat?setup=skip#settings/skills");
    await page.locator('[data-skill="debug"] .skill-title button').click();
    await expect(view).toContainText("Included with agent_b");
    const original = await view.locator("pre").textContent();
    await proof("open");
    await action("document-edit");
    const body = view.getByLabel("Instructions");
    await body.fill("Check the total against the original invoice.\n");
    await proof("edit");
    await view.getByLabel("Description").fill("");
    await action("settings-save");
    await expect(view.getByRole("alert")).toContainText("description");
    await expect(body).toHaveValue("Check the total against the original invoice.\n");
    await proof("refused");
    await view.getByLabel("Description").fill("Check an invoice");
    await action("settings-save");
    await expect(view).toContainText("Changed by you");
    await expect(page.locator("[data-save-status]")).toHaveText("Saved");
    await proof("versions");
    await action("document-version");
    await expect(view.locator("pre")).toHaveText(original);
    await action("document-restore");
    await expect(view).toContainText("Changed by you");
    await expect(view.locator("pre")).toHaveText(original);
    await action("document-reset");
    await page.locator("[data-card=confirm]").getByRole("button", { name: "Remove my copy" }).click();
    await expect(view).toContainText("Included with agent_b");
    await action("document-back");
    await page.locator('[data-skill="price-watch"] .skill-title button').click();
    await expect(view).toContainText("Your approval rule for commands applies.");
    await action("document-file");
    await action("document-edit");
    await expect(view.getByLabel("compare.ps1")).toBeVisible();
    await action("document-cancel");
    await action("document-back");
    await page.locator('[data-skill="capture-invoice"] .skill-title button').click();
    await expect(view.locator("li").first()).toBeVisible();
  } finally { await app.stop(); }
});

test("a language server is installed, checked and given its own command from Settings", async () => {
  test.setTimeout(120_000);
  const app = await start({ exe, appRoot: repo, data: join(root, "servers") });
  try {
    const page = await app.context.newPage();
    const sent = [];
    let state = "missing", command = ["gopls"];
    await page.route("**/api/code/setup*", route => {
      if (route.request().method() === "POST") { const { language, action } = route.request().postDataJSON(); sent.push(`${action} ${language}`); state = "ready"; return route.fulfill({ status: 202, json: { accepted: true } }); }
      return route.fulfill({ json: { rows: [{ language: "go", extension: ".go", project: "fixture", identity: "gopls", state, command, can_install: true }, { language: "python", extension: ".py", state: "missing_prerequisite", detail: "Install Node.js first", command: ["pyright-langserver", "--stdio"], can_install: true }] } });
    });
    await page.goto(`${app.base}/chat?setup=skip#settings/agents`);
    const area = ".settings-pattern-group:has([data-language-server])";
    const go = page.locator(".code-server").filter({ hasText: "Go" }).first();
    await expect(go).toContainText("Missing");
    await look(page, area, "language-servers");
    await go.getByRole("button", { name: "Install", exact: true }).click();
    await expect(go).toContainText("Ready");
    await go.getByRole("button", { name: "Recheck", exact: true }).click();
    await expect.poll(() => sent).toEqual(["install go", "verify go"]);
    const save = page.locator('[data-action="settings-save"]');
    await go.getByLabel("Go arguments").fill("-v");
    await save.click();
    await expect(go).toContainText("Enter a program, and its arguments as a list");
    await go.getByLabel("Go program").fill("C:/work/gopls.exe");
    await go.getByLabel("Go arguments").fill('["-v"]');
    command = ["C:/work/gopls.exe", "-v"];
    await save.click();
    await expect.poll(async () => (await app.getState()).config.tools.diagnostics?.[".go"]).toEqual(command);
    await expect(go.getByLabel("Go program")).toHaveValue("C:/work/gopls.exe");
    await expect(save).toBeDisabled();
  } finally { await app.stop(); }
});
