// Item 36d: "Always" for a folder, in the real app with the stand-in model. When the settings
// file cannot be written the card's line says why and the run goes on once; a mapped drive's
// root answered Always is kept, asks nothing more and is listed under Settings → Permissions.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/trust-card-acceptance.mjs
// AGENTB_TRUST_OUT=<folder> keeps the captures and measurements there. A drive letter is
// mapped for the test and removed after it.
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { chmod, mkdir, mkdtemp, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { promisify } from "node:util";
import { after, before, test } from "node:test";
import { start } from "./ui-harness.mjs";

const run = promisify(execFile);
const app = resolve(process.env.AGENTB_APP || ".");
const out = process.env.AGENTB_TRUST_OUT ? resolve(process.env.AGENTB_TRUST_OUT) : "";
const evidence = {};
let harness, page, temp, drive = "";

before(async () => {
  temp = await mkdtemp(join(tmpdir(), "agentb-36d-"));
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data: join(temp, "data"), viewport: { width: 1280, height: 860 } });
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-task").waitFor();
});

after(async () => {
  if (drive) await run("net", ["use", drive, "/delete", "/y"], { windowsHide: true }).catch(() => {});
  await chmod(join(harness.dataRoot, "harness.json"), 0o600).catch(() => {});
  if (out) {
    await mkdir(out, { recursive: true });
    await writeFile(join(out, "36d-trust.json"), JSON.stringify(evidence, null, 2));
  }
  await harness?.stop();
});

// what the model was given back: the newest tool result in the requests it received
const toolResults = () => harness.modelRequests.flatMap((request) => (request.messages || []).filter((message) => message.role === "tool").map((message) => typeof message.content === "string" ? message.content : JSON.stringify(message.content)));

const idle = async () => {
  for (let tries = 0; tries < 200; tries++) {
    const state = await harness.getState();
    if (Object.values(state.sessions || {}).every((session) => session?.run?.status !== "running" && session?.run?.status !== "waiting")) return;
    await new Promise((done) => setTimeout(done, 100));
  }
};

// sends "outside fixture <path>", answers the card with choice if one comes, returns what showed
async function readOutside(path, choice) {
  await page.locator("#chat-task").fill(`outside fixture ${path}`);
  await page.locator("#chat-task").press("Enter");
  const card = page.locator(".approval-card.chat-approval").last();
  const asked = await card.waitFor({ timeout: 8000 }).then(() => true, () => false);
  if (asked) await card.getByRole("button", { name: choice, exact: true }).click();
  await page.locator("#chat-log").getByText("outside fixture done", { exact: true }).last().waitFor({ timeout: 20000 });
  await idle();
  // a finished turn folds its steps, the decided line among them: open the newest one
  const summary = page.locator("#chat-log .chat-work-summary-toggle").last();
  if (await summary.count() && await summary.getAttribute("aria-expanded") !== "true") await summary.click();
  const decided = asked ? await page.locator("#chat-log .chat-response").last().locator(".approval-decided").innerText({ timeout: 5000 }) : "";
  return { asked, decided };
}

async function report(folder, name, line) {
  await mkdir(folder, { recursive: true });
  const path = join(folder, name);
  await writeFile(path, `${line}\n`);
  return path;
}

test("a folder that cannot be kept says why on the card, and the run goes on once 36d", async () => {
  const settings = join(harness.dataRoot, "harness.json");
  await chmod(settings, 0o400);
  try {
    const path = await report(join(temp, "outside-readonly"), "a.txt", "read once anyway");
    const first = await readOutside(path, "Always");
    const line = page.locator("#chat-log .approval-decided").last();
    await line.scrollIntoViewIfNeeded();
    if (out) {
      await mkdir(out, { recursive: true });
      await page.screenshot({ path: join(out, "36d-not-kept-1280x860.png") });
      await line.screenshot({ path: join(out, "36d-not-kept-line.png") });
    }
    const ran = toolResults().join("\n");
    const box = await line.evaluate((node) => ({ scroll: node.scrollWidth, client: node.clientWidth, height: node.getBoundingClientRect().height }));
    evidence.notKept = { ...first, ran: ran.includes("read once anyway"), box };
    assert.ok(evidence.notKept.ran, "the command ran once");
    assert.equal(first.asked, true);
    assert.match(first.decided, /allowed once; not kept as trusted \(.+\); clear the settings file's read-only flag, then choose Always again$/);
    assert.ok(box.scroll <= box.client + 1, "the line wraps inside the chat");
    const again = await readOutside(path, "No");
    evidence.notKept.askedAgain = again.asked;
    assert.equal(again.asked, true, "a folder that was not kept asks again");
  } finally {
    await chmod(settings, 0o600);
  }
});

test("a mapped drive's root answered Always asks nothing more and is listed under Permissions 36d", async (t) => {
  const folder = join(temp, "drive-root");
  const share = "\\\\127.0.0.1\\C$" + folder.replace(/^[A-Za-z]:/, "");
  await report(folder, "root.txt", "at the drive root");
  await report(join(folder, "deeper"), "b.txt", "further down");
  for (const letter of "PQRSTUVWXY") {
    const exists = await stat(`${letter}:\\`).then(() => true, () => false);
    if (exists) continue;
    try { await run("net", ["use", `${letter}:`, share, "/persistent:no"], { windowsHide: true }); drive = `${letter}:`; break; } catch { /* next letter */ }
  }
  if (!drive) return t.skip("no drive letter could be mapped to the loopback share");
  const first = await readOutside(`${drive}\\root.txt`, "Always");
  const second = await readOutside(`${drive}\\deeper\\b.txt`, "No");
  evidence.driveRoot = { first, second };
  assert.equal(first.asked, true);
  assert.match(first.decided, /folder trusted$/);
  assert.equal(second.asked, false, "a path under the kept drive root asked again");
  assert.ok(toolResults().some((result) => result.includes("further down")), "the second command ran without a card");
  await page.locator(".chat-list-menu-button").click();
  await page.locator(".chat-list-main-menu").getByRole("button", { name: "Settings", exact: true }).click();
  await page.locator('.settings-nav [data-id="permissions"]').click();
  const rows = await page.locator(".settings-content .allowed-directory-path").allInnerTexts();
  evidence.driveRoot.permissions = rows.length;
  const listed = rows.find((row) => row.toLowerCase().endsWith("drive-root"));
  if (out) await page.screenshot({ path: join(out, "36d-permissions-1280x860.png") });
  assert.ok(listed, `the kept drive root is not listed: ${rows.length} rows`);
  assert.ok(listed.startsWith("\\\\127.0.0.1\\"), "it is listed by the share the drive names");
});
