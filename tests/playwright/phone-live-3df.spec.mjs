// item 3df: a message sent from a paired phone shows on the PC as it happens. The stand-in
// phone is one route added to a copy of the server's source at build time; the product has none.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { randomUUID } from "node:crypto";
import { mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { promisify } from "node:util";

import { removeTreeWithinAllowedRoots } from "../../tools/removal-guard.mjs";
import { start } from "../ui-harness.mjs";

const repo = resolve(import.meta.dirname, "../..");

async function buildWithPhone(folder) {
  const web = join(repo, "internal", "web"), exe = join(folder, "Agent_b.exe");
  const core = await readFile(join(web, "server_core.go"), "utf8"), message = 'mux.HandleFunc("/api/message", ';
  expect(core.split(message).length).toBe(2);
  await writeFile(join(folder, "core.go"), core.replace(message, `mux.HandleFunc("/api/stand-in-phone", s.standInPhone)\n\t${message}`));
  await writeFile(join(folder, "phone.go"), `package web

import (
	"io"
	"net/http"
)

var standInStream = newPhoneStreamState()

func (s *Server) standInPhone(w http.ResponseWriter, r *http.Request) {
	unit, _ := io.ReadAll(r.Body)
	_, _ = w.Write(s.dispatchAppMessage("fixture-phone", unit, standInStream))
}
`);
  await writeFile(join(folder, "overlay.json"), JSON.stringify({ Replace: { [join(web, "server_core.go")]: join(folder, "core.go"), [join(web, "stand_in_phone.go")]: join(folder, "phone.go") } }));
  const go = process.env.GOROOT ? join(process.env.GOROOT, "bin", "go") : join(repo, ".tools", "go", "bin", "go");
  await promisify(execFile)(go, ["build", "-overlay", join(folder, "overlay.json"), "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  return exe;
}

test("a phone's message shows on the PC as it happens 3df", async ({}, testInfo) => {
  test.setTimeout(240_000);
  const folder = await mkdtemp(join(tmpdir(), "agentb-3df-"));
  let app;
  try {
    app = await start({ exe: await buildWithPhone(folder), appRoot: repo, data: join(folder, "data"), viewport: { width: 1280, height: 860 }, readyTimeout: 60_000 });
    const headers = { "X-AgentB-Mutation-Token": app.mutationToken };
    const phone = async (route, body) => (await app.context.request.post(`${app.base}/api/stand-in-phone`, { headers, data: { v: 1, kind: "request", id: randomUUID().replaceAll("-", ""), route, body } })).json();
    const pc = (text, id) => app.context.request.post(`${app.base}/api/message`, { headers, data: { session_id: id, text } });
    const running = async (id) => (await app.getState()).sessions[id].run?.status === "running";
    const chat = Object.keys(app.initial.sessions)[0];
    const made = await (await app.context.request.post(`${app.base}/api/sessions`, { headers, data: { label: "Other chat" } })).json();
    const other = made.session?.id || made.id;
    for (let note = 0; note < 10; note++) { await pc(`fixture note ${note}`, chat); await expect.poll(() => running(chat)).toBe(false); }

    const page = await app.context.newPage();
    const open = async (id) => { await page.goto(`${app.base}/chat?setup=skip&session=${id}`); await expect(page.locator("#chat-task")).toBeVisible(); };
    const log = page.locator("#chat-log"), sent = (text) => log.getByText(text, { exact: true });
    const working = log.locator(".chat-work-controls").last();
    const shot = (name) => page.screenshot({ path: testInfo.outputPath(`${name}.png`) });

    // He was reading further up when he sent it from the phone.
    await open(chat);
    await expect(sent("fixture note 9")).toBeInViewport();
    await log.hover(); await page.mouse.wheel(0, -400);
    await expect(page.locator("#chat-jump")).toBeVisible();
    const text = "follow fixture 4 1000";
    expect((await phone("message", { session_id: chat, text })).status).toBe(202);
    await expect(sent(text)).toBeInViewport({ timeout: 8000 });
    await expect(working).toBeInViewport();
    await shot("1-sent");
    await expect(working).toContainText(/[1-9] steps?/, { timeout: 8000 });
    expect(await running(chat), "the first step showed only after the run ended").toBe(true);
    await shot("2-mid-run");
    await expect(sent("follow fixture done")).toBeInViewport({ timeout: 20_000 });
    await expect(sent(text)).toHaveCount(1);
    await shot("3-finished");

    // Stopped from the phone, both show it.
    await phone("message", { session_id: chat, text: "follow fixture 9 1000" });
    await expect(page.locator(".chat-list-row .chat-list-name.working")).toHaveCount(1);
    await phone("stop", { session_id: chat });
    await expect.poll(() => running(chat)).toBe(false);
    await expect(page.locator(".chat-list-row .chat-list-name.working")).toHaveCount(0);

    // Sent at the PC, it is drawn once.
    await page.locator("#chat-task").fill("typed at the PC"); await page.keyboard.press("Enter");
    await expect(sent("typed at the PC")).toBeInViewport();
    await expect.poll(() => running(chat)).toBe(false);
    await expect(sent("typed at the PC")).toHaveCount(1);

    // Another chat is open: its row says it runs, and the open chat does not move.
    await open(other);
    await phone("message", { session_id: chat, text: "follow fixture 3 1000" });
    await expect(page.locator(".chat-list-row .chat-list-name.working")).toHaveCount(1);
    await shot("4-other-chat");
    await expect(log).not.toContainText("follow fixture");
  } finally {
    await app?.stop();
    try { removeTreeWithinAllowedRoots(folder, [tmpdir()]); } catch (error) { console.error(`kept ${folder}: ${error.message}`); }
  }
});
