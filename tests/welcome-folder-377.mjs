import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";
import { start, waitFor } from "./ui-harness.mjs";

const exe = process.argv[2];
assert.ok(exe, "pass the packaged Agent_b executable");
const root = await mkdtemp(join(tmpdir(), "agentb-welcome-"));
const folders = [join(root, "work-one"), join(root, "work-two")];
for (const folder of folders) {
  await mkdir(folder);
  await writeFile(join(folder, "AGENT_B.md"), "Fixture instructions.\n");
}
const fixture = await start({ exe, appRoot: resolve("."), data: join(root, "data") });
try {
  const page = await fixture.context.newPage();
  await page.goto(`${fixture.base}/chat?setup=skip`);
  const saying = page.locator(".chat-welcome-line"), composer = page.locator("#chat-task");
  const folderButton = page.locator(".chat-folder-choices").getByRole("button", { name: /^Folder:/ });
  const confirm = page.locator("[data-card=confirm]").getByRole("button", { name: "Delete", exact: true });
  const sends = [];
  let pickerResult;
  await page.route("**/api/folder-picker", route => route.fulfill({ json: pickerResult ? { path: pickerResult } : {} }));
  page.on("request", request => {
    if (request.method() === "POST" && new URL(request.url()).pathname === "/api/message") sends.push(request.postDataJSON());
  });

  const currentlySelected = () => new URL(page.url()).searchParams.get("session");
  async function choose(path) {
    pickerResult = path;
    await folderButton.click();
    await Promise.all([
      page.waitForResponse(response => new URL(response.url()).pathname === "/api/folder-picker"),
      page.getByRole("button", { name: "Choose folder…" }).click(),
    ]);
    if (path) await page.getByRole("button", { name: `Folder: ${basename(path)}`, exact: true }).waitFor();
  }

  async function refresh() {
    await page.evaluate(async () => {
      const { api, reduce } = await import("/static/js/bus.js");
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
    });
  }

  async function sendIn(path, text, count, doubleClick = false) {
    await composer.fill(text);
    if (doubleClick) await page.locator("#chat-send").evaluate(button => { button.click(); button.click(); });
    else await composer.press("Enter");
    const chat = await waitFor(async () => {
      const id = currentlySelected(), value = (await fixture.getState()).sessions[id];
      return value?.run?.last_run_id && value.run.status === "idle" ? value : null;
    }, "the selected chat finished the first turn");
    assert.equal(chat.workspace_dir, path);
    assert.equal(sends.length, count);
    assert.equal(sends.at(-1).text, text);
    await saying.waitFor({ state: "hidden" });
  }

  await page.locator(".chat-list-new").click();
  await saying.waitFor();
  const original = await saying.textContent();
  await composer.fill("pre-turn draft");
  await choose(folders[0]);
  await refresh();
  await choose(folders[1]);
  await refresh();
  await choose(null);
  assert.equal(await saying.textContent(), original);
  assert.equal(await composer.inputValue(), "pre-turn draft");
  await sendIn(folders[1], "pre-turn draft", 1);

  const row = page.locator(".chat-list-row.selected").first();
  await row.hover();
  await row.locator(".chat-list-more").click();
  await row.locator(".chat-list-row-menu").getByRole("button", { name: "Delete", exact: true }).click();
  await confirm.click();
  await saying.waitFor();
  await folderButton.waitFor();
  await choose(folders[0]);
  const single = await saying.textContent();
  await choose(null);
  assert.equal(await saying.textContent(), single);
  const afterSingle = currentlySelected();
  assert.ok(afterSingle);
  assert.deepEqual(Object.keys((await fixture.getState()).sessions), [afterSingle]);
  await sendIn(folders[0], "after single delete", 2, true);

  await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "storage" } })));
  await page.locator(".delete-all-chats").click();
  await confirm.click();
  await waitFor(async () => !Object.keys((await fixture.getState()).sessions).length, "bulk deletion finished");
  await page.locator('#settings-page [data-action="close"]').click();
  await saying.waitFor();
  await choose(folders[0]);
  await choose(folders[1]);
  await refresh();
  const afterBulk = currentlySelected();
  assert.ok(afterBulk);
  assert.deepEqual(Object.keys((await fixture.getState()).sessions), [afterBulk]);
  await sendIn(folders[1], "after bulk delete", 3);
  console.log("377: pre-turn folder changes and both last-chat deletions preserve welcome, draft and one first send");
} finally {
  await fixture.stop();
}
