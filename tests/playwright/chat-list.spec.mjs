import { mkdir, readFile, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { join } from "node:path";
import { expect, test } from "@playwright/test";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const webRoot = fileURLToPath(new URL("../../web/", import.meta.url));
const indexHTML = await readFile(new URL("../../web/index.html", import.meta.url), "utf8");
const evidence = process.env.AGENTB_EVIDENCE_DIR || "test-results/2qz-evidence";
const robotEvidence = process.env.AGENTB_2S2_EVIDENCE_DIR || "test-results/2s2-evidence";
const pulseEvidence = process.env.AGENTB_2SG_EVIDENCE_DIR || "test-results/2sg-evidence";
const listEvidence = process.env.AGENTB_2SI_EVIDENCE_DIR || "test-results/2si-evidence";
const edgeEvidence = process.env.AGENTB_2SP_EVIDENCE_DIR || "test-results/2sp-evidence";
const returnedEvidence = process.env.AGENTB_2TA_EVIDENCE_DIR || "test-results/2ta-evidence";
const wellEvidence = process.env.AGENTB_2V7_EVIDENCE_DIR || "test-results/2v7-evidence";
const steadyEvidence = process.env.AGENTB_2XR_EVIDENCE_DIR || "logs/evidence/rel-1.62.198/captures";
const chatsEvidence = process.env.AGENTB_2XS_EVIDENCE_DIR || "logs/evidence/rel-1.62.199/captures";
const searchEvidence = process.env.AGENTB_2XU_EVIDENCE_DIR || "logs/evidence/rel-1.62.200/captures";

test("chat list rows, actions, independent state, resize persistence and captures 2qz", async ({ browser }) => {
  test.setTimeout(90000);
  await mkdir(evidence, { recursive: true });
  await mkdir(edgeEvidence, { recursive: true });
  const base = { schema_version: 1, complete: true, agent_id: "agent_b", role: "b", connection_id: "fixture", b_connection: "fixture", tools: [], messages: [], budget: {}, activity: { completed_stages: [] }, timeline: [], chat: [], runnable: true, closed: false };
  const sessions = {
    p1: { ...base, id: "p1", label: "Pinned older", created_at: "2026-10-01T00:00:00Z", last_activity: "2026-10-06T04:00:00Z", run: { status: "running" } },
    p2: { ...base, id: "p2", label: "Pinned newest", role: "d", created_at: "2026-10-02T00:00:00Z", last_activity: "2026-10-06T05:00:00Z", run: { status: "running" } },
    f1: { ...base, id: "f1", label: "Folder running", created_at: "2026-10-03T00:00:00Z", last_activity: "2026-10-06T03:00:00Z", run: { status: "running" } },
    f2: { ...base, id: "f2", label: "Returned chat", created_at: "2026-10-04T00:00:00Z", last_activity: "2026-10-06T02:00:00Z", closed: true, chat: [{ type: "user", key: "m1", text: "conversation returned at startup" }], run: { status: "idle" } },
    root: { ...base, id: "root", label: "A chat name long enough to end in an ellipsis while remaining whole on hover", created_at: "2026-10-05T00:00:00Z", last_activity: "2026-10-06T02:30:00Z", run: { status: "idle" } },
    worker: { ...base, id: "worker", label: "Worker", role: "c", created_at: "2026-10-06T00:00:00Z", last_activity: "2026-10-06T06:00:00Z", run: { status: "running" } },
  };
  let tree = { folders: ["Work"], chats: [
    { id: "p1", folder: "Work", pinned: true }, { id: "p2", folder: "", pinned: true },
    { id: "f1", folder: "Work", pinned: false }, { id: "f2", folder: "Work", pinned: false },
    { id: "root", folder: "", pinned: false }, { id: "worker", folder: "", pinned: false },
  ] };
  const actions = []; let nextSession = 0;
  const snapshot = () => ({ sessions, connections: [{ id: "fixture", label: "fixture" }], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [{ id: "fixture", label: "fixture" }] }, flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "", names: [] }, build: {} });
  const context = await browser.newContext({ viewport: { width: 1400, height: 800 } });
  await context.addInitScript(({ data }) => {
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "p1", surface: { kind: "chat", key: "p1" } }));
    class FixtureEvents { constructor() { this.listeners = new Map(); setTimeout(() => { this.onopen?.(); const event = { data: JSON.stringify({ type: "snapshot", data }) }; for (const listener of this.listeners.get("snapshot") || []) listener(event); }); } addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); } close() {} }
    globalThis.EventSource = FixtureEvents;
    globalThis.chrome = { webview: {} };
  }, { data: snapshot() });
  const page = await context.newPage();
  await page.route("**/*", async (route) => {
    const request = route.request(), url = new URL(request.url());
    if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
    if (url.pathname === "/api/state") return route.fulfill({ contentType: "application/json", body: JSON.stringify(snapshot()) });
    if (url.pathname === "/api/chats/tree") {
      if (request.method() === "POST") {
        const body = request.postDataJSON(); actions.push(body);
        if (body.action === "pin") tree.chats.find((chat) => chat.id === body.id).pinned = body.pinned;
        if (body.action === "move") tree.chats.find((chat) => chat.id === body.id).folder = body.folder;
        if (body.action === "add") tree.folders.push(body.name);
        if (body.action === "rename") { tree.folders = tree.folders.map((folder) => folder === body.path ? body.name : folder); for (const chat of tree.chats) if (chat.folder === body.path) chat.folder = body.name; }
        if (body.action === "delete") {
          if (tree.chats.some((chat) => chat.folder === body.path)) return route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "folder must be empty" }) });
          tree.folders = tree.folders.filter((folder) => folder !== body.path);
        }
      }
      return route.fulfill({ contentType: "application/json", body: JSON.stringify(tree) });
    }
    const match = url.pathname.match(/^\/api\/sessions\/([^/]+)(?:\/(reopen))?$/);
    if (match && match[2] === "reopen") { actions.push({ action: "reopen", id: match[1] }); sessions[match[1]].closed = false; return route.fulfill({ contentType: "application/json", body: "{}" }); }
    if (match && request.method() === "POST") { sessions[match[1]].label = request.postDataJSON().label; return route.fulfill({ contentType: "application/json", body: JSON.stringify({ session: sessions[match[1]] }) }); }
    if (match && request.method() === "DELETE") { delete sessions[match[1]]; tree.chats = tree.chats.filter((chat) => chat.id !== match[1]); return route.fulfill({ contentType: "application/json", body: "{}" }); }
    if (url.pathname === "/api/sessions" && request.method() === "POST") { const body = request.postDataJSON(), id = `new${nextSession++}`; actions.push({ action: "create", ...body }); sessions[id] = { ...base, id, label: "New chat", role: body.role === "d" ? "d" : "b", created_at: "2026-10-06T07:00:00Z", run: { status: "idle" } }; tree.chats.push({ id, folder: "", pinned: false }); return route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify({ session: sessions[id] }) }); }
    if (url.pathname === "/api/host-window" && request.method() === "POST") { actions.push(request.postDataJSON()); return route.fulfill({ contentType: "application/json", body: "{}" }); }
    if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" });
    return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") });
  });
  await page.goto("http://localhost:59999/chat?setup=skip&session=p1", { waitUntil: "domcontentloaded" });
  await mkdir(steadyEvidence, { recursive: true });
  const captureSteady = async (state) => { for (const width of [304, 1280, 1920]) { await page.setViewportSize({ width, height: width === 304 ? 860 : 1080 }); await page.screenshot({ path: join(steadyEvidence, `${state}-${width}.png`) }); } await page.setViewportSize({ width: 1400, height: 800 }); };
  const rows = page.locator(".chat-list-row[data-session]");
  await expect(rows).toHaveCount(5);
	const listTop = page.locator(".chat-list-top-row");
	await expect(listTop.locator("button")).toHaveCount(4);
	await expect(listTop.locator("button").first()).not.toHaveAttribute("title", /.+/);
	await expect(listTop.locator("button").nth(1)).toHaveAttribute("title", "New chat");
	await expect(listTop.locator("button").nth(2)).toHaveAttribute("title", "Search chats");
	await expect(listTop.locator("button").nth(3)).toHaveAttribute("title", "New folder");
	await expect(listTop.locator("button").nth(3)).toHaveAttribute("aria-label", "New folder");
  expect(await listTop.innerText()).toBe("");
  await expect(page.locator(".shell-settings")).toHaveCount(0);
  await page.locator(".chat-list-menu-button").click();
  const listMenu = page.locator(".chat-list-main-menu");
  await expect(listMenu.locator(":scope > *")).toHaveCount(1);
  await expect(listMenu.locator(":scope > span")).toHaveCount(0);
  await expect(listMenu.locator(":scope > button")).toHaveText(["Settings"]);
  await expect(listMenu.locator(":scope > hr, :scope > a")).toHaveCount(0);
  await page.keyboard.press("Escape");
  await captureSteady("rest");
  const headingBeforeListError = await page.locator(".shell-session-title").innerText();
  await page.locator(".chat-list-new-folder").click();
  const folderInput = page.locator('.chat-list-folder-editor input[aria-label="Folder name"]'); await expect(folderInput).toBeVisible(); await folderInput.fill("Invoices"); await captureSteady("folder-editor"); await folderInput.press("Enter"); await expect(page.locator('.chat-list-folder[data-folder="Invoices"]')).toBeVisible();
  const work = page.locator('.chat-list-folder[data-folder="Work"]'); await work.locator(":scope > summary").hover(); await work.locator(".chat-list-folder-action").nth(1).click(); await folderInput.fill("Projects"); await folderInput.press("Enter"); await expect(page.locator('.chat-list-folder[data-folder="Projects"]')).toBeVisible();
  const beforeNew = await rows.count(); await page.locator(".chat-list-new").click(); await expect(rows).toHaveCount(beforeNew + 1); const created = rows.filter({ hasText: "New chat" });
  await created.hover(); await created.locator(".chat-list-more").click(); await created.locator(".chat-list-row-menu").getByRole("button", { name: "Delete", exact: true }).click();
  const deleteCard = created.locator(".chat-list-delete-confirm"); await expect(deleteCard).toBeVisible(); await expect(deleteCard.getByRole("button", { name: "Cancel" })).toBeFocused(); await captureSteady("delete-card"); await deleteCard.getByRole("button", { name: "Cancel" }).click(); await expect(created).toHaveCount(1);
  await created.hover(); await created.locator(".chat-list-more").click(); await created.locator(".chat-list-row-menu").getByRole("button", { name: "Delete", exact: true }).click(); await created.locator(".chat-list-delete-confirm").getByRole("button", { name: "Delete", exact: true }).click(); await expect(created).toHaveCount(0);
  const projects = page.locator('.chat-list-folder[data-folder="Projects"]'); await projects.locator(":scope > summary").hover(); await projects.locator(".chat-list-folder-delete").click();
  expect.soft(await projects.locator(".chat-list-row-error").innerText({ timeout: 500 }).catch(() => ""), "folder error is beside the folder").toBe("Folder is not empty");
  expect.soft(await page.locator(".shell-session-title").innerText(), "list errors do not replace the agent selector").toBe(headingBeforeListError);
  await captureSteady("folder-error");
  tree.folders = tree.folders.filter((folder) => folder !== "Invoices").map((folder) => folder === "Projects" ? "Work" : folder); for (const chat of tree.chats) if (chat.folder === "Projects") chat.folder = "Work";
  await page.reload();
  await page.locator('[data-session="p1"]').hover(); await page.locator('[data-session="p1"] .chat-list-more').click();
  await page.locator(".chat-list").evaluate((list) => { list.style.height = "40px"; list.scrollTop = 12; globalThis.__rowBefore2xr = document.querySelector('[data-session="p1"]'); globalThis.__scrollBefore2xr = list.scrollTop; });
  await page.evaluate(async () => { const bus = await import("/static/js/bus.js"); bus.reduce({ type: "projection.patch", data: { session_id: "root", operations: [{ op: "replace", path: "/label", value: "Newest other chat" }, { op: "replace", path: "/last_activity", value: "2026-10-07T00:00:00Z" }] } }); });
  const persistence = await page.evaluate(() => ({ same: globalThis.__rowBefore2xr === document.querySelector('[data-session="p1"]'), open: !document.querySelector('[data-session="p1"] .chat-list-row-menu').hidden, scroll: document.querySelector(".chat-list").scrollTop === globalThis.__scrollBefore2xr }));
  expect.soft(persistence, "another chat changes without replacing this row").toEqual({ same: true, open: true, scroll: true });
  tree.folders.push("House");
  await page.reload();
  await page.locator('.chat-list-folder[data-folder="Work"] > summary').click(); await page.locator('.chat-list-folder[data-folder="House"] > summary').click();
  await page.reload();
  expect.soft(await page.locator('.chat-list-folder[open]').evaluateAll((folders) => folders.map((folder) => folder.dataset.folder).sort()), "open folders survive reload").toEqual(["House", "Work"]);
  await page.locator('.chat-list-folder[open] > summary').evaluateAll((summaries) => summaries.forEach((summary) => summary.click()));
  expect(await rows.evaluateAll((items) => items.map((item) => item.dataset.session))).toEqual(["p2", "p1", "f1", "f2", "root"]);
  await expect(page.locator('[data-session="worker"]')).toHaveCount(0);
  await expect(page.getByText("Archived", { exact: true })).toHaveCount(0);
  await page.locator('.chat-list-folder[data-folder="Work"] > summary').click();
  await page.locator('[data-session="f2"] .chat-list-name').click();
  await expect(page.locator("#chat-log")).toContainText("conversation returned at startup");
  await mkdir(returnedEvidence, { recursive: true });
  for (const viewport of [{ width: 304, height: 254 }, { width: 1280, height: 860 }, { width: 1920, height: 1080 }]) {
    await page.setViewportSize(viewport);
    await page.screenshot({ path: join(returnedEvidence, `${viewport.width}x${viewport.height}.png`) });
  }
  await page.setViewportSize({ width: 1400, height: 800 });
  await page.locator('[data-session="p1"] .chat-list-name').click();
  await page.locator('.chat-list-folder[data-folder="Work"] > summary').click();
  await page.locator("#chat-log").click();
  await expect(page.locator('.chat-list-row[data-session="p1"] .chat-list-name')).toHaveClass(/working/);
  await expect(page.locator('.chat-list-row[data-session="p2"] .chat-list-name')).toHaveClass(/working/);
  await expect(page.locator('.chat-list-row[data-session="f1"] .chat-list-name')).toHaveClass(/working/);
	await page.evaluate(async () => {
		const bus = await import("/static/js/bus.js");
		bus.store.sessions.p1.run.status = "running";
		bus.store.sessions.p2.run.status = "queued";
		bus.store.sessions.f1.run.status = "stopping";
		bus.store.sessions.f2.run.status = "paused";
		bus.store.sessions.f2.pending_approval = true;
		bus.store.sessions.root.run.status = "idle";
		bus.reduce({ type: "config.changed", data: { config: bus.store.config } });
	});
	await expect(page.locator('.chat-list-row[data-session="p1"] .chat-list-name')).toHaveClass(/working/);
	await expect(page.locator('.chat-list-row[data-session="f1"] .chat-list-name')).toHaveClass(/working/);
	for (const id of ["p2", "f2", "root"]) await expect(page.locator(`.chat-list-row[data-session="${id}"] .chat-list-name`)).not.toHaveClass(/working/);
	const pulse = async (id) => page.locator(`.chat-list-row[data-session="${id}"] .chat-list-name`).evaluate((node) => { const animation = node.getAnimations()[0]; return { progress: animation?.effect.getComputedTiming().progress ?? -1, phase: animation ? animation.currentTime - animation.effect.getTiming().delay : -1, time: document.timeline.currentTime }; });
	// 2wn: a re-render recreates the row's animation, so what must hold is its phase. The burst starts just before a wall-clock second turns over,
	// where a phase taken from the clock modulo anything but the 4.8 s cycle (2.4 s, alternate) jumps.
	await page.waitForFunction(() => performance.now() % 1000 > 900);
	const beforePulse = await pulse("p1");
	await page.evaluate(async () => { const bus = await import("/static/js/bus.js"); for (let index = 0; index < 50; index++) bus.reduce({ type: "config.changed", data: { config: bus.store.config } }); });
	const afterPulse = await pulse("p1"), together = await pulse("f1"), phaseDistance = (a, b) => Math.min(Math.abs(a - b), 1 - Math.abs(a - b));
	// The phase after fifty re-renders is where the clock alone puts it, within 5 % of the 2.4 s period (120 ms); the old bound read the
	// animation's own clock, which a re-render resets, and passed or failed on when the render fell (67–267 ms measured).
	const phaseDrift = (((afterPulse.phase - beforePulse.phase - (afterPulse.time - beforePulse.time)) % 4800) + 7200) % 4800 - 2400;
	expect(Math.abs(phaseDrift)).toBeLessThan(2400 * .05); expect(phaseDistance(afterPulse.progress, together.progress)).toBeLessThan(.05);
	const crossing = await page.locator('.chat-list-row[data-session="p1"] .chat-list-name').evaluate(async (node) => { node.style.setProperty("--chat-pulse-delay", "0ms"); const animation = node.getAnimations()[0]; animation.pause(); const positions = []; for (const time of [0, 800, 1599, 1600, 1601, 2400, 3199]) { animation.currentTime = time; await new Promise(requestAnimationFrame); positions.push(parseFloat(getComputedStyle(node).backgroundPositionX)); } const style = getComputedStyle(node); return { duration: style.animationDuration, direction: style.animationDirection, easing: style.animationTimingFunction, images: style.backgroundImage.split("gradient").length - 1, positions }; });
	expect(crossing).toMatchObject({ duration: "1.6s", direction: "alternate", easing: "ease-in-out", images: 1 }); expect(crossing.positions[0]).toBeGreaterThan(crossing.positions[1]); expect(crossing.positions[1]).toBeGreaterThan(crossing.positions[2]); expect(Math.abs(crossing.positions[2] - crossing.positions[4])).toBeLessThan(1); expect(crossing.positions[4]).toBeLessThan(crossing.positions[5]); expect(crossing.positions[5]).toBeLessThan(crossing.positions[6]);
	const fiftyRowFrameTime = await page.locator(".chat-list").evaluate(async (list) => { const source = list.querySelector('.chat-list-row[data-session="p1"]'); const copies = []; for (let index = 0; index < 47; index++) { const copy = source.cloneNode(true); copy.dataset.session = `measure-${index}`; copies.push(copy); list.append(copy); } const stamps = []; await new Promise((resolve) => { const tick = (stamp) => { stamps.push(stamp); if (stamps.length < 121) requestAnimationFrame(tick); else resolve(); }; requestAnimationFrame(tick); }); for (const copy of copies) copy.remove(); return (stamps.at(-1) - stamps[0]) / (stamps.length - 1); }); console.log(`fifty working rows frame time: ${fiftyRowFrameTime.toFixed(3)} ms`); expect(fiftyRowFrameTime).toBeLessThan(25);
	expect(await page.locator('.chat-list-row[data-session="p1"]').evaluate((row) => row.getBoundingClientRect().height)).toBe(await page.locator('.chat-list-row[data-session="root"]').evaluate((row) => row.getBoundingClientRect().height));
	await page.emulateMedia({ reducedMotion: "reduce" });
	expect(await page.locator('.chat-list-row[data-session="p1"] .chat-list-name').evaluate((node) => ({ duration: getComputedStyle(node).animationDuration, color: getComputedStyle(node).color, image: getComputedStyle(node).backgroundImage }))).toEqual({ duration: "0s", color: "rgb(60, 240, 138)", image: "none" });
	await page.emulateMedia({ reducedMotion: "no-preference" }); await mkdir(pulseEvidence, { recursive: true });
	for (const width of [1280]) {
		await page.setViewportSize({ width, height: 860 });
		for (const [label, time] of [["out-start", 0], ["out-middle", 800], ["out-end", 1599], ["back-start", 1600], ["back-middle", 2400], ["back-end", 3199]]) {
			await page.locator('.chat-list-name.working').evaluateAll((nodes, currentTime) => { for (const node of nodes) { node.style.setProperty("--chat-pulse-delay", "0ms"); const animation = node.getAnimations()[0]; animation.pause(); animation.currentTime = currentTime; } }, time);
			await page.screenshot({ path: join(pulseEvidence, `${width}-${label}.png`) });
		}
	}
	await page.setViewportSize({ width: 1400, height: 800 });
	const headings = page.locator(".chat-list-group-name, .chat-list-folder > summary");
	for (const size of [9, 12, 32]) {
		await page.evaluate((value) => { document.documentElement.style.setProperty("--chat-size", `${value}px`); document.documentElement.dataset.chatListWrap = String(value >= 28); }, size);
		const heights = await headings.evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().height));
		const rowHeight = await rows.first().evaluate((node) => node.getBoundingClientRect().height);
		expect(heights.every((height) => Math.abs(height - rowHeight) < 0.1), `${size}px: headings=${heights} row=${rowHeight}`).toBe(true);
	}
	await page.evaluate(() => { document.documentElement.style.removeProperty("--chat-size"); document.documentElement.dataset.chatListWrap = "false"; });
	const folderHead = page.locator('.chat-list-folder[data-folder="Work"] > summary'), folderTools = folderHead.locator("button");
	await expect(folderTools).toHaveCount(3); for (const tool of await folderTools.all()) await expect(tool).toBeHidden();
	const nameX = await folderHead.locator(".chat-list-folder-name").evaluate((node) => node.getBoundingClientRect().x);
	await folderHead.hover(); for (const tool of await folderTools.all()) await expect(tool).toBeVisible();
	expect(await folderHead.locator(".chat-list-folder-name").evaluate((node) => node.getBoundingClientRect().x)).toBe(nameX);
	await page.mouse.move(1000, 400); await folderHead.focus(); for (const tool of await folderTools.all()) await expect(tool).toBeVisible();
	await expect(page.locator(".chat-list-group.root .chat-list-folder-action")).toHaveCount(0);
	for (const action of await page.locator(".chat-list-folder-action, .chat-list-folder-delete").all()) expect(await action.evaluate((node) => getComputedStyle(node).backgroundColor)).toBe("rgba(0, 0, 0, 0)");
  const robot = page.locator(".shell-app-robot"), setStates = async (values, selected = "p1") => page.evaluate(async ({ values, selected }) => { const bus = await import("/static/js/bus.js"); for (const session of Object.values(bus.store.sessions)) Object.assign(session, { pending_approval: false, pending_repo_policy: false, model_unreachable: false, run: { status: "idle" } }); for (const [id, value] of Object.entries(values)) Object.assign(bus.store.sessions[id], value); bus.setSelection(bus.store.sessions[selected]?.role === "d" ? "agent_d" : "agent_b", selected); bus.reduce({ type: "config.changed", data: { config: bus.store.config } }); }, { values, selected });
  await expect(page.locator(".shell-window-title")).toHaveText("agent_b - Pinned older");
  expect(await page.title()).toBe("agent_b - Pinned older");
  expect(await page.locator(".shell-window-title").evaluate((node) => ({ tabIndex: node.tabIndex, pointerEvents: getComputedStyle(node).pointerEvents }))).toEqual({ tabIndex: -1, pointerEvents: "none" });
  await setStates({}, "p2"); await expect(page.locator(".shell-window-title")).toHaveText("agent_b - Pinned newest"); expect(await page.title()).toBe("agent_b - Pinned newest");
  await page.evaluate(async () => { const bus = await import("/static/js/bus.js"); bus.store.sessions.p2.label = "Renamed in one redraw"; bus.reduce({ type: "config.changed", data: { config: bus.store.config } }); });
  await expect(page.locator(".shell-window-title")).toHaveText("agent_b - Renamed in one redraw"); expect(await page.title()).toBe("agent_b - Renamed in one redraw");
  await setStates({}, ""); await expect(page.locator(".shell-window-title")).toHaveText("agent_b"); expect(await page.title()).toBe("agent_b");
  await page.setViewportSize({ width: 1280, height: 860 }); await mkdir(wellEvidence, { recursive: true });
  const wellRobot = page.locator("#chat-log > .chat-empty > .agent-robot.well-robot");
  await expect(wellRobot).toBeVisible(); await expect(page.locator("#chat-log > .chat-empty > img")).toHaveCount(0); await expect(page.locator("#chat-log > .chat-empty").getByRole("button", { name: "New chat", exact: true })).toBeVisible();
  expect(await wellRobot.evaluate((node) => { const animations = node.getAnimations({ subtree: true }); for (const animation of animations) { animation.pause(); animation.currentTime = 0; } return animations.map((animation) => animation.animationName).sort(); })).toEqual(["agent-robot-stir-blink", "agent-robot-stir-blink", "agent-robot-stir-glance", "agent-robot-stir-lamp", "agent-robot-stir-tilt"]);
  await page.screenshot({ path: join(wellEvidence, "well-rest-1280x860.png") });
  await wellRobot.evaluate((node) => { for (const animation of node.getAnimations({ subtree: true })) animation.currentTime = 47000 * .966; });
  await page.screenshot({ path: join(wellEvidence, "well-mid-stir-1280x860.png") });
  expect(actions.filter((action) => action.action === "title").slice(-3).map((action) => action.title)).toEqual(["agent_b - Pinned newest", "agent_b - Renamed in one redraw", "agent_b"]);
  for (const step of [
    [{}, "p1", "idle", "idle"],
    [{ f1: { run: { status: "running" } } }, "p1", "running", "1 running"],
    [{ f1: { run: { status: "running" } }, p2: { run: { status: "paused" }, pending_approval: true } }, "p1", "waiting", "1 waiting for you · 1 running"],
    [{ f1: { run: { status: "running" } } }, "p1", "running", "1 running"],
    [{}, "p1", "idle", "idle"],
    [{ p1: { model_unreachable: true } }, "p1", "offline", "model unreachable"],
    [{ f1: { run: { status: "running" } } }, "", "running", "1 running"],
  ]) { await setStates(step[0], step[1]); await expect(robot).toHaveClass(new RegExp(step[2])); await expect(robot).toHaveAttribute("title", step[3]); await expect(robot).toHaveAttribute("aria-label", step[3]); expect(await robot.innerText()).toBe(""); }
  await setStates({ p1: { run: { status: "running" }, activity: { stage: "call_model", stage_state: "enter", stream: { reasoning_chars: 80, total_chars: 80 } } } });
  const liveRobot = page.locator(".chat-live-robot");
  await expect(liveRobot).toHaveAttribute("data-doing", "thinking");
  await expect(robot).not.toHaveAttribute("data-doing");
  expect(await page.locator(".agent-robot-eye").evaluateAll((eyes) => eyes.map((eye) => getComputedStyle(eye).animationDuration))).toEqual(["5.3s", "5.3s", "4.1s", "4.1s"]);
  const noFlipOrHop = await page.locator(".agent-robot").evaluateAll((robots) => {
    const animations = document.getAnimations(); animations.forEach((animation) => animation.pause());
    const first = robots.map((node) => node.getBoundingClientRect().top), failures = [];
    for (let elapsed = 0; elapsed <= 10000; elapsed += 100) {
      animations.forEach((animation) => { animation.currentTime = elapsed; });
      robots.forEach((node, index) => { const transform = getComputedStyle(node).transform, scaleX = transform === "none" ? 1 : new DOMMatrix(transform).a; if (scaleX < 0 || Math.abs(node.getBoundingClientRect().top - first[index]) > .01) failures.push({ elapsed, index, transform }); });
    }
    animations.forEach((animation) => animation.play()); return failures;
  });
  expect(noFlipOrHop).toEqual([]);
  const motionStates = {};
  for (const state of ["idle", "running", "waiting", "offline"]) motionStates[state] = await robot.evaluate((node, value) => {
    node.className = `agent-robot shell-app-robot ${value}`;
    return { animations: node.getAnimations({ subtree: true }).map((animation) => animation.animationName), eye: getComputedStyle(node.querySelector(".agent-robot-eye")).transform, lamp: getComputedStyle(node.querySelector(".agent-robot-lamp")).fill };
  }, state);
  expect(motionStates.idle.animations).toEqual([]); expect(motionStates.offline.animations).toEqual([]);
  expect(motionStates.running.animations.length).toBeGreaterThan(0); expect(motionStates.waiting.animations.length).toBeGreaterThan(0);
  expect(motionStates.idle.lamp).toBe("rgb(8, 10, 13)"); expect(motionStates.offline.lamp).toBe("rgb(8, 10, 13)");
  await setStates({ p1: { run: { status: "running" }, activity: { stage: "call_model", stage_state: "enter", stream: { reasoning_chars: 80, total_chars: 80 } } } });
  await page.setViewportSize({ width: 1280, height: 860 }); await mkdir(robotEvidence, { recursive: true });
  await expect(liveRobot).toBeVisible(); await expect(page.locator(".chat-notice-text")).toContainText("thinking");
  await page.screenshot({ path: join(robotEvidence, "2tj-real-both-1280.png") });
  await page.evaluate(async () => {
    const { createAgentRobot, updateAgentRobot } = await import("/static/js/agent-robot.js");
    const rows = [["reading", "running", "reading"], ["thinking", "running", "thinking"], ["writing", "running", "writing"], ["tool", "running", "tool"], ["waiting", "waiting", ""], ["offline", "offline", ""], ["idle", "idle", ""], ["working", "running", ""]];
    const sheet = document.createElement("div"); sheet.id = "robot-evidence-sheet";
    sheet.style.cssText = "position:fixed;z-index:2147483647;inset:0;background:#080A0D;color:#E8EEF4;padding:24px;display:grid;grid-template-columns:repeat(2,1fr);gap:12px;font:14px monospace";
    for (const [label, state, doing] of rows) { const row = document.createElement("div"); row.style.cssText = "height:150px;border:1px solid #303943;display:grid;grid-template-columns:100px 100px 1fr;align-items:center;padding:16px;gap:12px"; for (const place of ["shell", "chat"]) { const box = document.createElement("div"); box.style.cssText = "width:80px;height:80px;display:grid;place-items:center"; const robot = createAgentRobot(document, { place }); updateAgentRobot(robot, { state, doing }); robot.style.transform = "scale(4)"; box.append(robot); row.append(box); } const words = document.createElement("span"); words.textContent = `${label} · 20px / 16px`; row.append(words); sheet.append(row); } document.body.append(sheet);
  });
  const evidenceCDP = await context.newCDPSession(page);
  for (const scale of [1, 1.5]) { await evidenceCDP.send("Emulation.setDeviceMetricsOverride", { width: 1280, height: 800, deviceScaleFactor: scale, mobile: false }); await page.locator("#robot-evidence-sheet").screenshot({ path: join(robotEvidence, `2tj-states-${scale * 100}.png`) }); }
  await evidenceCDP.send("Emulation.clearDeviceMetricsOverride"); await page.locator("#robot-evidence-sheet").evaluate((node) => node.remove());
  const frameAfter = await page.evaluate(async () => { const samples = []; let before = performance.now(); for (let i = 0; i < 240; i += 1) await new Promise((resolve) => requestAnimationFrame((now) => { samples.push(now - before); before = now; resolve(); })); const sorted = [...samples].sort((a, b) => a - b); return { frames: samples.length, averageMs: samples.reduce((a, b) => a + b, 0) / samples.length, p95Ms: sorted[Math.floor(sorted.length * .95)], maxMs: sorted.at(-1) }; });
  await writeFile(join(robotEvidence, "frame-after.json"), JSON.stringify(frameAfter, null, 2));
  expect(await robot.evaluate((node) => node.tabIndex)).toBe(-1);
  const selectedBeforeRobotClick = await page.evaluate(async () => (await import("/static/js/bus.js")).store.selection.session_id);
  await robot.click();
  expect(await page.evaluate(async () => (await import("/static/js/bus.js")).store.selection.session_id)).toBe(selectedBeforeRobotClick);
  await mkdir(robotEvidence, { recursive: true }); await page.setViewportSize({ width: 1280, height: 800 });
  for (const [state, values] of [["idle", {}], ["working", { f1: { run: { status: "running" } } }], ["waiting", { p1: { pending_approval: true } }], ["offline", { p1: { model_unreachable: true } }]]) {
    await setStates(values); await page.screenshot({ path: join(robotEvidence, `1280-head-${state}.png`) });
  }
  await page.emulateMedia({ reducedMotion: "reduce" });
  for (const state of ["idle", "running", "waiting", "offline"]) { await robot.evaluate((node, value) => { node.className = `agent-robot shell-app-robot ${value}`; }, state); expect(await robot.evaluate((node) => ({ animations: [...node.querySelectorAll("*")].flatMap((part) => getComputedStyle(part).animationDuration.split(", ")).filter((duration) => duration !== "0s"), color: getComputedStyle(node).color }))).toMatchObject({ animations: [], color: state === "running" ? "rgb(60, 240, 138)" : state === "idle" ? "rgb(112, 125, 139)" : "rgb(228, 98, 79)" }); }
  await page.emulateMedia({ reducedMotion: "no-preference" }); await setStates({ f1: { run: { status: "running" } } }); await page.mouse.click(1000, 400); await mkdir(robotEvidence, { recursive: true });
  await robot.evaluate((node) => { node.className = "agent-robot shell-app-robot idle"; });
  const cdp = await context.newCDPSession(page);
  for (const scale of [1, 1.5, 2]) for (const textSize of [9, 12, 32]) {
    await cdp.send("Emulation.setDeviceMetricsOverride", { width: 1280, height: 800, deviceScaleFactor: scale, mobile: false });
    await page.evaluate((size) => { document.documentElement.style.setProperty("--chat-size", `${size}px`); document.documentElement.dataset.chatListWrap = String(size >= 28); }, textSize);
    const head = await robot.evaluate((node) => { const box = node.getBoundingClientRect(), shell = document.querySelector("#app-shell").getBoundingClientRect(); return { width: box.width, height: box.height, center: Math.abs((box.top + box.height / 2) - (shell.top + shell.height / 2)) }; });
    expect(head, `${scale * 100}% / ${textSize}px`).toEqual({ width: 20, height: 20, center: 0 });
  }
  await cdp.send("Emulation.clearDeviceMetricsOverride"); await page.evaluate(() => { document.documentElement.style.removeProperty("--chat-size"); document.documentElement.dataset.chatListWrap = "false"; });
  const openSettings = async () => { await page.getByRole("button", { name: "File", exact: true }).click(); await page.getByRole("menuitem", { name: "Settings…", exact: true }).click(); };
  await mkdir(listEvidence, { recursive: true });
  for (const width of [304, 1280, 1920]) { await page.setViewportSize({ width, height: 800 }); const layout = await page.evaluate(() => { const shell = document.querySelector("#app-shell").getBoundingClientRect(), head = document.querySelector(".shell-app-robot").getBoundingClientRect(), right = document.querySelector(".shell-right").getBoundingClientRect(), product = document.querySelector(".shell-product-title").getBoundingClientRect(), chat = document.querySelector(".shell-chat-title").getBoundingClientRect(); return { height: shell.height, first: head.left, size: head.height, center: Math.abs((head.top + head.height / 2) - (shell.top + shell.height / 2)), font: parseFloat(getComputedStyle(document.querySelector(".shell-session-title")).fontSize), inside: head.right <= right.left && right.right <= innerWidth && chat.right <= right.left && product.width > 0 && [...document.querySelectorAll(".shell-right > :not(.shell-menu)")].every((node) => { const box = node.getBoundingClientRect(); return box.width === 0 || box.right <= innerWidth; }) }; }); expect(layout).toEqual({ height: 32, first: 4, size: 20, center: 0, font: 12, inside: true }); await page.screenshot({ path: join(robotEvidence, `${width}-chat.png`) }); await page.screenshot({ path: join(listEvidence, `${width}-strip.png`) }); await openSettings(); await expect(page.locator(".shell-window-title")).toHaveText("agent_b - Pinned older"); expect(await page.locator(".shell-window-title").evaluate((title) => { if (title.hidden) return true; const product = title.querySelector(".shell-product-title").getBoundingClientRect(), box = title.getBoundingClientRect(); return product.left >= box.left && product.right <= box.right; })).toBe(true); await page.screenshot({ path: join(robotEvidence, `${width}-settings.png`) }); await page.getByTitle("Close").click(); }
  const menuCases = async (opener, menu, other, otherMenu) => {
    const openControl = async () => { const control = page.locator(opener); if (opener.includes("chat-list-more")) await control.locator("xpath=..").hover(); await control.click(); }; await openControl();
    const blocked = await page.locator(menu).evaluate((open) => [...document.querySelectorAll("button,input,textarea,select,summary")].filter((control) => {
      const box = control.getBoundingClientRect(), menuBox = open.getBoundingClientRect(), x = box.left + box.width / 2, y = box.top + box.height / 2;
      const style = getComputedStyle(control);
      return control.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }) && !control.disabled && style.display !== "none" && style.visibility !== "hidden" && x >= 0 && y >= 0 && x <= innerWidth && y <= innerHeight && !open.contains(control) && !(x >= menuBox.left && x <= menuBox.right && y >= menuBox.top && y <= menuBox.bottom) && !control.contains(document.elementFromPoint(x, y));
    }).map((control) => control.id || control.className || control.tagName));
    expect(blocked, `${menu} blocked outside control centres: ${blocked.join(", ")}`).toEqual([]);
    await page.mouse.click(1000, 400); await expect(page.locator(menu)).toBeHidden();
    await openControl(); await page.locator("#chat-task").click(); await expect(page.locator(menu)).toBeHidden(); await expect(page.locator("#chat-task")).toBeFocused();
    await openControl(); await page.keyboard.press("Escape"); await expect(page.locator(menu)).toBeHidden();
    await openControl(); await page.evaluate(() => window.dispatchEvent(new Event("blur"))); await expect(page.locator(menu)).toBeHidden();
    await openControl(); await page.locator(other).click(); await expect(page.locator(menu)).toBeHidden(); await expect(page.locator(otherMenu)).toBeVisible(); await page.keyboard.press("Escape");
  };
  for (const row of [
    // item 36f: the attach menu is gone; the remaining menus close each other
    [".chat-list-menu-button", ".shell-new-menu", ".shell-session-title", ".shell-connection-menu"],
    [".shell-session-title", ".shell-connection-menu", ".chat-list-menu-button", ".shell-new-menu"],
    ['.chat-list-row[data-session="root"] .chat-list-more', '.chat-list-row[data-session="root"] .chat-list-row-menu', ".shell-session-title", ".shell-connection-menu"],
  ]) await menuCases(...row);
  await mkdir(listEvidence, { recursive: true });
  for (const panelWidth of [240, 96]) for (const textSize of [9, 12, 32]) {
    await page.evaluate(({ panelWidth, textSize }) => { document.documentElement.style.setProperty("--chat-list-width", `${panelWidth}px`); document.documentElement.style.setProperty("--chat-size", `${textSize}px`); document.documentElement.dataset.chatListWrap = String(textSize >= 28); }, { panelWidth, textSize });
    const top = await page.locator(".chat-list-top-row").evaluate((row) => ({ height: row.getBoundingClientRect().height, buttons: [...row.querySelectorAll("button")].map((button) => [button.getBoundingClientRect().width, button.getBoundingClientRect().height]), text: row.innerText }));
    expect(top, `${panelWidth}px / ${textSize}px`).toEqual({ height: 24, buttons: [[24, 24], [24, 24], [24, 24], [18, 18]], text: "" });
    await page.locator(".chat-list").evaluate((list) => { list.scrollTop = 100; });
    expect(await page.locator(".chat-list-top-row").evaluate((row) => row.getBoundingClientRect().top - row.closest(".chat-list-panel").getBoundingClientRect().top)).toBe(0);
    await page.screenshot({ path: join(listEvidence, `${panelWidth}-${textSize}-open.png`) });
  }
  await page.evaluate(() => { document.documentElement.style.setProperty("--chat-list-width", "240px"); document.documentElement.style.removeProperty("--chat-size"); document.documentElement.dataset.chatListWrap = "false"; });
  const folderEvidence = "logs/evidence/rel-1.62.91/captures"; await mkdir(folderEvidence, { recursive:true });
  for (const width of [1920, 1280, 304]) {
    await page.setViewportSize({ width, height:860 });
    const geometry = await page.locator(".chat-list-top-row").evaluate((row) => { const edge=row.getBoundingClientRect(), folder=row.querySelector(".chat-list-new-folder").getBoundingClientRect(), plus=row.querySelector(".chat-list-new").getBoundingClientRect(); return { gap:edge.right-folder.right, folder:[folder.width,folder.height], plus:[plus.width,plus.height] }; });
    expect(geometry.gap).toBeLessThanOrEqual(8); expect(geometry.folder).toEqual([18,18]); expect(geometry.plus).toEqual([24,24]);
    await page.screenshot({ path:join(folderEvidence,`chat-list-${width}-rest.png`) });
    await page.locator(".chat-list-new-folder").hover(); await page.screenshot({ path:join(folderEvidence,`chat-list-${width}-folder-hover.png`) });
    await page.locator(".chat-list-menu-button").click(); await page.screenshot({ path:join(folderEvidence,`chat-list-${width}-menu.png`) }); await page.keyboard.press("Escape");
  }
  await page.setViewportSize({ width:1400, height:800 });
  await page.locator(".chat-list-new-folder").click(); await folderInput.fill("Fixture folder"); await folderInput.press("Enter");
  await expect(page.locator('.chat-list-folder[data-folder="Fixture folder"]')).toBeVisible();
  const foldersBeforeCancel = await page.locator(".chat-list-folder").count();
  await page.locator(".chat-list-new-folder").click(); await folderInput.press("Escape");
  await expect(page.locator(".chat-list-folder")).toHaveCount(foldersBeforeCancel);
  await page.locator(".chat-list-menu-button").click(); await listMenu.getByRole("button", { name: "Settings", exact: true }).click();
  await expect(page.locator("#settings-page")).toBeVisible(); await expect(page.getByTitle("Close")).toBeVisible();
  await page.keyboard.press("Escape"); await expect(page.locator("#settings-page")).toBeHidden(); await expect(page.getByTitle("Close")).toBeHidden();
  await page.locator('.chat-list-row[data-session="root"]').hover(); await page.locator('.chat-list-row[data-session="root"] .chat-list-more').click();
  await page.evaluate(async () => { const bus = await import("/static/js/bus.js"); bus.reduce({ type: "snapshot", data: { ...bus.store, build: {} } }); });
  await expect(page.locator('.chat-list-row[data-session="root"] .chat-list-row-menu')).toBeVisible();
  await page.keyboard.press("Escape");

  const longRow = page.locator('.chat-list-row[data-session="root"]'), longName = longRow.locator('.chat-list-name'), longMore = longRow.locator('.chat-list-more');
  const clippedNameStyle = await longName.evaluate((node) => ({ paddingRight: getComputedStyle(node).paddingRight, overflow: getComputedStyle(node).textOverflow }));
  expect(clippedNameStyle).toEqual({ paddingRight: "4px", overflow: "clip" });
  await longRow.hover(); await expect(longName).toHaveAttribute("title", sessions.root.label); await expect(longMore).not.toHaveAttribute("title"); await expect(longMore).toHaveAttribute("aria-label", `${sessions.root.label} menu`);
  await longMore.click(); await expect(longName).not.toHaveAttribute("title");
  await page.evaluate(() => window.dispatchEvent(new Event("blur"))); await expect(longRow.locator('.chat-list-row-menu')).toBeHidden();
  await longRow.hover(); await longMore.click(); await page.mouse.move(1000, 400); await page.mouse.down(); await expect(longRow.locator('.chat-list-row-menu')).toBeHidden(); await page.mouse.up();
  await page.evaluate(() => document.documentElement.style.setProperty("--chat-list-width", "240px"));
  const edgeRun = await longName.evaluate((node) => { const name = node.getBoundingClientRect(), panel = node.closest(".chat-list-panel").getBoundingClientRect(), list = node.closest(".chat-list"); return { gap: panel.right - name.right, underScrollbar: name.right >= list.getBoundingClientRect().right - 6 }; });
  expect(edgeRun.gap).toBeLessThanOrEqual(1); expect(edgeRun.underScrollbar).toBe(true);

  for (const size of [9, 12, 32]) {
    await page.evaluate((value) => { document.documentElement.style.setProperty("--chat-size", `${value}px`); document.documentElement.dataset.chatListWrap = String(value >= 28); }, size);
    const iconGeometry = await page.locator(".chat-list-group.root .chat-list-folder-action").evaluateAll((buttons) => buttons.map((button) => ({ target: button.getBoundingClientRect().height, glyph: button.querySelector("svg").getBoundingClientRect().height, text: parseFloat(getComputedStyle(button.closest(".chat-list-group-name")).fontSize), background: getComputedStyle(button).backgroundColor })));
    for (const icon of iconGeometry) { expect(icon.target).toBe(24); expect(Math.abs(icon.glyph - icon.text)).toBeLessThanOrEqual(2); expect(icon.background).toBe("rgba(0, 0, 0, 0)"); }
  }
  await page.evaluate(() => { document.documentElement.style.removeProperty("--chat-size"); document.documentElement.dataset.chatListWrap = "false"; });
  for (const width of [1280, 304]) {
    await page.setViewportSize({ width, height: 800 });
    for (const panelWidth of [240, 96, 32]) {
      await page.evaluate((value) => document.documentElement.style.setProperty("--chat-list-width", `${value}px`), panelWidth);
      await longRow.hover(); await page.screenshot({ path: join(evidence, `${width}-${panelWidth}-row-hover.png`) });
      await longMore.click(); await page.screenshot({ path: join(evidence, `${width}-${panelWidth}-menu.png`) }); await page.keyboard.press("Escape");
    }
  }
  await page.setViewportSize({ width: 1400, height: 800 }); await page.evaluate(() => document.documentElement.style.setProperty("--chat-list-width", "240px"));
  await expect(page.locator(".shell-settings")).toHaveCount(0);
  for (const width of [304, 1280, 1920]) {
    await page.setViewportSize({ width, height: 800 }); await page.evaluate(() => { document.activeElement?.blur(); for (const menu of document.querySelectorAll(".chat-list-row-menu")) menu.hidden = true; for (const row of document.querySelectorAll(".chat-list-row.menu-open")) row.classList.remove("menu-open"); }); await page.mouse.move(Math.max(150, width / 2), 400); await page.screenshot({ path: join(robotEvidence, `${width}-icons-rest.png`) });
    await page.locator(".chat-list-new").hover(); await page.screenshot({ path: join(robotEvidence, `${width}-list-icons-hover.png`) });
  }
  await page.setViewportSize({ width: 1400, height: 800 });
  await page.screenshot({ path: join(evidence, "2qz-panel-default.png") });
  await page.screenshot({ path: join(evidence, "2qz-three-running.png") });
  await page.locator('.chat-list-folder[data-folder="Work"] > summary').click();
  await page.screenshot({ path: join(evidence, "2qz-folder-open.png") });
  await page.screenshot({ path: join(evidence, "2qz-long-name.png") });

  await page.locator('.chat-list-row[data-session="f2"] .chat-list-name').click();
  await expect(page.locator('.chat-list-row[data-session="f2"]')).toHaveClass(/selected/);
  expect(actions).toContainEqual({ action: "reopen", id: "f2" });
  expect(actions.some((action) => action.action === "close" || action.action === "stop")).toBe(false);

  await page.locator('.chat-list-row[data-session="root"]').hover(); await page.locator('.chat-list-row[data-session="root"] .chat-list-more').click();
  const menu = page.locator('.chat-list-row[data-session="root"] .chat-list-row-menu');
  await expect(menu.locator(":scope > button")).toHaveText(["Add to category…", "Rename", "Open file location", "Give feedback", "Archive", "Delete"]);
  await page.screenshot({ path: join(evidence, "2qz-row-menu.png") });
  await page.keyboard.press("Escape");
  await expect(menu).toBeHidden();
  await page.locator('.chat-list-row[data-session="root"]').hover(); await page.locator('.chat-list-row[data-session="root"] .chat-list-more').click();
  await menu.getByRole("button", { name: "Pin", exact: true }).click();
  expect(actions.at(-1)).toEqual({ action: "pin", id: "root", pinned: true });
  await page.locator('.chat-list-row[data-session="root"]').hover(); await page.locator('.chat-list-row[data-session="root"] .chat-list-more').click();
  await menu.getByRole("button", { name: "Move to folder", exact: true }).click();
  await menu.getByRole("button", { name: "Work", exact: true }).click();
  expect(actions.at(-1)).toEqual({ action: "move", id: "root", folder: "Work" });

  tree.folders.push("External");
  await page.evaluate(async () => {
    const bus = await import("/static/js/bus.js");
    bus.reduce({ type: "chat.list.patch", data: { operation: "add", path: "External" } });
  });
  await expect(page.locator('.chat-list-folder[data-folder="External"]')).toBeVisible();

  let rowCount = await rows.count();
  await page.locator(".chat-list-new").click();
  await expect(rows).toHaveCount(++rowCount);
  expect(actions.at(-1).role).not.toBe("d");
  await expect(page.locator(".shell-new-menu")).toBeHidden();
  await page.evaluate(async () => { const bus = await import("/static/js/bus.js"); bus.store.config.agents[0].d = "fixture"; bus.reduce({ type: "config.changed", data: { config: bus.store.config } }); });
  await page.locator(".chat-list-menu-button").click();
  await expect(page.locator(".shell-new-menu > button")).toHaveText(["agent_d · agent_b — plan", "Settings"]);
  await expect(page.locator(".shell-new-menu > .chat-list-menu-label")).toHaveText(["New"]);
  await expect(page.locator(".shell-new-menu > hr")).toHaveCount(1);
  await page.getByTitle("Open plan chat").click(); await expect(rows).toHaveCount(++rowCount); expect(actions.at(-1).role).toBe("d");
  await page.evaluate(async () => { const bus = await import("/static/js/bus.js"); bus.store.config.agents[0].d = "fixture"; bus.reduce({ type: "config.changed", data: { config: bus.store.config } }); });
  await page.locator(".chat-list-new").click(); await expect(rows).toHaveCount(++rowCount); expect(actions.at(-1).role).not.toBe("d");

  const edge = await page.locator(".chat-list-resize").boundingBox();
  await page.mouse.move(edge.x + 2, edge.y + 20); await page.mouse.down(); await page.mouse.move(0, edge.y + 20); await page.mouse.up();
  await expect(page.locator(".chat-list-handle")).toBeVisible();
  for (const width of [304, 1280, 1920]) for (const size of [9, 12, 32]) {
    await page.setViewportSize({ width, height: 800 }); const lefts = await page.evaluate((value) => { document.documentElement.style.setProperty("--ct", `${value}px`); const edge = document.querySelector(".chat-list-handle").getBoundingClientRect().right; return ["#chat-budget", "#chat-log", "#chat-composer"].map((selector) => document.querySelector(selector).getBoundingClientRect().left - edge); }, size);
    expect(lefts).toEqual([4, 4, 4]); if (size === 12 && width !== 1920) await page.screenshot({ path: join(edgeEvidence, `collapsed-${width}.png`) });
  }
  await expect(page.locator(".shell-left > .chat-list-top-actions")).toBeVisible(); await expect(page.locator(".chat-list-top-actions")).toHaveCount(1);
  await page.setViewportSize({ width: 1280, height: 800 });
  const collapsedButtons = await page.locator(".shell-left button").evaluateAll((buttons) => buttons.map((button) => { const box = button.getBoundingClientRect(); return { className: button.className, x: box.x, width: box.width }; }));
  console.log(`2V2 W0 ${JSON.stringify(collapsedButtons)}`);
  expect(collapsedButtons.map(({ className }) => className)).toEqual(["chat-list-primary-action chat-list-menu-button", "chat-list-primary-action chat-list-new", "chat-list-primary-action chat-list-search"]);
  await expect(page.locator(".chat-list-new-folder")).toBeHidden();
  expect(await page.locator(".shell-left").evaluate((left) => [...left.children].map((child) => child.className))).toEqual(["agent-robot shell-app-robot running", "chat-list-top-actions", "shell-window-title"]);
  await page.locator(".shell-left > .chat-list-top-actions .chat-list-new").click(); await expect(rows).toHaveCount(++rowCount);
  await page.locator(".shell-left > .chat-list-top-actions .chat-list-menu-button").click(); await expect(page.locator(".chat-list-main-menu")).toBeVisible(); await page.locator(".chat-list-main-menu").getByRole("button", { name: "Settings", exact: true }).click();
  await expect(page.locator("#settings-page")).toBeVisible(); await page.getByTitle("Close").click(); await expect(page.locator(".shell-left > .chat-list-top-actions")).toBeVisible();
  await page.screenshot({ path: join(listEvidence, "collapsed.png") });
  await page.screenshot({ path: join(evidence, "2qz-panel-hidden.png") });
  await page.reload({ waitUntil: "domcontentloaded" });
  await expect(page.locator(".chat-list-handle")).toBeVisible();
  await expect(page.locator(".shell-left > .chat-list-top-actions")).toBeVisible(); await expect(page.locator(".chat-list-top-actions")).toHaveCount(1);
  await page.mouse.move(2, 100); await page.mouse.down(); await page.mouse.move(100, 100); await page.mouse.up();
  await expect(page.locator(".chat-list-panel")).toBeVisible();
  await expect(page.locator(".chat-list-top-row > .chat-list-top-actions")).toBeVisible(); await expect(page.locator(".chat-list-top-actions")).toHaveCount(1);
  await page.screenshot({ path: join(listEvidence, "reopened.png") });
  for (let repeat = 0; repeat < 2; repeat++) {
    const resize = await page.locator(".chat-list-resize").boundingBox(); await page.mouse.move(resize.x + 2, resize.y + 20); await page.mouse.down(); await page.mouse.move(0, resize.y + 20); await page.mouse.up();
    await expect(page.locator(".shell-left > .chat-list-top-actions")).toBeVisible(); await expect(page.locator(".chat-list-new-folder")).toBeHidden();
    await page.mouse.move(2, 100); await page.mouse.down(); await page.mouse.move(100, 100); await page.mouse.up();
    await expect(page.locator(".chat-list-top-row > .chat-list-top-actions")).toBeVisible(); await expect(page.locator(".chat-list-top-row > .chat-list-new-folder")).toBeVisible();
  }
  await page.setViewportSize({ width: 304, height: 254 });
  await page.screenshot({ path: join(evidence, "2qz-panel-narrowest.png") });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1)).toBe(true);
  const text = await page.locator(".chat-list-panel").evaluate((panel) => { const out = [], walker = document.createTreeWalker(panel, NodeFilter.SHOW_TEXT); for (let node = walker.nextNode(); node; node = walker.nextNode()) if (node.textContent.trim()) out.push(node.textContent.trim()); return out; });
  expect(text.some((value) => /[.!?](?:\s|$)/.test(value))).toBe(false);
  await context.close();
});

test("Recent and the virtualized Chats window open search and act on several chats 2xs", async ({ browser }) => {
  test.setTimeout(90000);
  await mkdir(chatsEvidence, { recursive: true });
  await mkdir(searchEvidence, { recursive: true });
  const base = { schema_version:1, complete:true, agent_id:"agent_b", role:"b", connection_id:"fixture", b_connection:"fixture", tools:[], messages:[], budget:{}, activity:{completed_stages:[]}, timeline:[], chat:[], runnable:true, closed:false, run:{status:"idle"} };
  const sessions = {}, tree = { folders:["Work"], categories:[{id:"pinned",name:"Pinned"},{id:"work",name:"Work"}], chats:[] };
  for (let index=0; index<2000; index++) { const id=`chat-${index}`, at=new Date(Date.UTC(2026,10,10,0,0,0)-index*60000).toISOString(); sessions[id]={...base,id,label:index<6?`Alpha ${index}`:`Chat ${index}`,created_at:at,last_activity:at}; tree.chats.push({id,name:index===0?"":sessions[id].label,folder:"",pinned:false,last_activity:at}); }
  const snapshot=()=>({sessions,connections:[{id:"fixture"}],config:{agents:[{name:"agent_b",b:"fixture"}],connections:[{id:"fixture"}]},flow:{stages:[],edges:[]},tools:[],plans:[],profiles:{active:"",names:[]},build:{}});
  const context=await browser.newContext({viewport:{width:1280,height:860}}); await context.addInitScript(({data})=>{ sessionStorage.setItem("agentb.selection",JSON.stringify({agent_id:"agent_b",session_id:"chat-0",surface:{kind:"chat",key:"chat-0"}})); class Events{constructor(){this.listeners=new Map;setTimeout(()=>{const e={data:JSON.stringify({type:"snapshot",data})};for(const f of this.listeners.get("snapshot")||[])f(e)})}addEventListener(t,f){this.listeners.set(t,[...(this.listeners.get(t)||[]),f])}close(){}} globalThis.EventSource=Events;globalThis.chrome={webview:{}};},{data:snapshot()});
  const page=await context.newPage(); await page.route("**/*",async(route)=>{const req=route.request(),url=new URL(req.url());if(url.pathname==="/chat")return route.fulfill({contentType:"text/html",body:indexHTML});if(url.pathname==="/api/state")return route.fulfill({contentType:"application/json",body:JSON.stringify(snapshot())});if(url.pathname==="/api/chats/tree"){if(req.method()==="POST"){const body=req.postDataJSON();if(body.action==="move")tree.chats.find((row)=>row.id===body.id).folder=body.folder;if(body.action==="category-assign"){const row=tree.chats.find((item)=>item.id===body.id);row.categories=[...new Set([...(row.categories||[]).filter((id)=>id!==body.from),...(body.to?[body.to]:[])])];}}return route.fulfill({contentType:"application/json",body:JSON.stringify(tree)});}if(url.pathname==="/api/chats/search"){const q=url.searchParams.get("q");if(q==="stale-one")await new Promise((resolve)=>setTimeout(resolve,450));if(q==="stale-two")await new Promise((resolve)=>setTimeout(resolve,10));const matches=q==="alp"?[{id:"chat-0",name:"Alpha 0",line:"duplicate alpha line",message_id:"m0",archived:false},{id:"chat-10",name:"Chat 10",line:"the alpha phrase inside this chat",message_id:"m10",archived:true}]:q==="stale-one"?[{id:"chat-11",name:"Old answer",line:"stale-one",message_id:"old",archived:false}]:q==="stale-two"?[{id:"chat-12",name:"New answer",line:"stale-two",message_id:"new",archived:false}]:[];return route.fulfill({contentType:"application/json",body:JSON.stringify({matches})});}const match=url.pathname.match(/^\/api\/sessions\/([^/]+)$/);if(match&&req.method()==="DELETE"){delete sessions[match[1]];tree.chats=tree.chats.filter((row)=>row.id!==match[1]);return route.fulfill({contentType:"application/json",body:"{}"});}if(url.pathname.startsWith("/api/"))return route.fulfill({contentType:"application/json",body:"{}"});return route.fulfill({path:webRoot+url.pathname.replace(/^\/static\//,"")});});
  await page.goto("http://localhost:59999/chat?setup=skip&session=chat-0",{waitUntil:"domcontentloaded"});
  await expect(page.locator(".chat-list-group.recent .chat-list-row")).toHaveCount(20); await expect(page.getByRole("button",{name:"View all",exact:true})).toBeVisible();
  for (const [name,width,height] of [["wide",1280,860],["medium",800,620],["narrow",390,700]]) { await page.setViewportSize({width,height}); await page.screenshot({path:join(chatsEvidence,`2xs-list-${name}.png`)}); }
  await page.setViewportSize({width:1280,height:860});
  const opened=await page.evaluate(()=>{performance.mark("chats-open-start");document.querySelector(".chat-list-search").click();return new Promise((resolve)=>requestAnimationFrame(()=>resolve(performance.now()-performance.getEntriesByName("chats-open-start").at(-1).startTime)));}); console.log(`2xs Chats open ${opened.toFixed(1)} ms`); expect(opened).toBeLessThan(200);
  const win=page.locator(".chats-window"); await expect(win).toBeVisible(); await expect(win.getByRole("searchbox",{name:"Search chats"})).toBeFocused(); expect(await win.locator(".chats-window-row").count()).toBeLessThanOrEqual(40);
  for (const width of [1280, 1920]) {
    await page.setViewportSize({ width, height: 860 });
    for (const size of [12, 15]) {
      await page.evaluate(size => document.documentElement.style.setProperty("--chat-size", `${size}px`), size);
      const measured = await win.evaluate(node => {
        const header = node.querySelector(".chats-window-table-head");
        const row = node.querySelector(".chats-window-row");
        const measure = element => {
          const range = document.createRange();
          range.selectNodeContents(element);
          return [...range.getClientRects()];
        };
        return { header: header.getBoundingClientRect().height, headerBottom: header.getBoundingClientRect().bottom, rowTop: row.getBoundingClientRect().top,
          columns: [1, 3].map(index => {
            const head = header.children[index], value = row.children[index];
            const text = measure(head);
            return { name: head.textContent, lines: text.length, noWrap: getComputedStyle(head).whiteSpace,
              headEdge: index === 3 ? text[0].right : text[0].left,
              valueEdge: index === 3 ? measure(value)[0].right : measure(value)[0].left,
              bottom: Math.max(...text.map(box => box.bottom)) };
          }) };
      });
      console.log(`32y ${width}px at ${size}px ${JSON.stringify(measured)}`);
      await page.screenshot({ path: test.info().outputPath(`columns-${width}-${size}.png`) });
      for (const column of measured.columns) {
        expect(column.lines).toBe(1);
        expect(column.noWrap).toBe("nowrap");
        expect(column.bottom).toBeLessThanOrEqual(measured.rowTop);
        expect(Math.abs(column.headEdge - column.valueEdge)).toBeLessThanOrEqual(1);
      }
    }
  }
  await page.evaluate(() => document.documentElement.style.removeProperty("--chat-size"));
  await page.setViewportSize({ width: 304, height: 860 });
  await expect(win.locator(".chats-window-table-head span").nth(2)).toBeHidden();
  await expect(win.locator(".chats-window-table-head span").nth(3)).toBeHidden();
  await expect(win.locator(".chats-window-row").first()).toBeVisible();
  await page.screenshot({ path: test.info().outputPath("columns-304-12.png") });
  await page.setViewportSize({ width: 1280, height: 860 });
  const frame=await win.locator(".chats-window-list").evaluate(async(list)=>{let last=performance.now(),max=0;for(let step=1;step<=60;step++){list.scrollTop=(list.scrollHeight-list.clientHeight)*step/60;await new Promise((resolve)=>requestAnimationFrame((now)=>{max=Math.max(max,now-last);last=now;resolve();}));}return max;}); console.log(`2xs Chats scroll max frame ${frame.toFixed(1)} ms`); expect(frame).toBeLessThan(50); expect(await win.locator(".chats-window-row").count()).toBeLessThanOrEqual(40); await win.locator(".chats-window-list").evaluate((list)=>{list.scrollTop=0;});
  for (const [name,width,height] of [["wide",1280,860],["medium",800,620],["narrow",390,700]]) { await page.setViewportSize({width,height}); await page.screenshot({path:join(chatsEvidence,`2xs-window-${name}.png`)}); }
  await page.setViewportSize({width:1280,height:860});
  await win.getByRole("searchbox",{name:"Search chats"}).fill("alp"); await expect(win.locator(".chats-window-row")).toHaveCount(6); await expect(win.getByText("In messages",{exact:true})).toBeVisible(); await expect(win.locator('.chats-window-message-row[data-session="chat-10"]')).toContainText("the alpha phrase"); await expect(win.locator('.chats-window-message-row[data-session="chat-0"]')).toHaveCount(0); for(const [name,width,height] of [["wide",1280,860],["medium",800,620],["narrow",390,700]]){await page.setViewportSize({width,height});await page.screenshot({path:join(searchEvidence,`2xu-search-${name}.png`)});} await page.setViewportSize({width:1280,height:860}); await win.getByRole("searchbox",{name:"Search chats"}).fill("stale-one"); await page.waitForTimeout(250); await win.getByRole("searchbox",{name:"Search chats"}).fill("stale-two"); await expect(win.locator('.chats-window-message-row[data-session="chat-12"]')).toContainText("Chat 12stale-two"); await page.waitForTimeout(300); await expect(win.locator('.chats-window-message-row[data-session="chat-11"]')).toHaveCount(0); await win.getByRole("searchbox",{name:"Search chats"}).fill("not-here"); await expect(win.getByText("No chats match",{exact:true})).toBeVisible(); await win.getByRole("searchbox",{name:"Search chats"}).fill("alp"); await expect(win.getByText("In messages",{exact:true})).toBeVisible();
  const boxes=win.locator('.chats-window-row input[type="checkbox"]'); await win.locator('.chats-window-row').first().hover(); await boxes.nth(0).check(); await boxes.nth(2).click({modifiers:["Shift"]}); await expect(win.getByText("3 selected",{exact:true})).toBeVisible(); for (const [name,width,height] of [["wide",1280,860],["medium",800,620],["narrow",390,700]]) { await page.setViewportSize({width,height}); await page.screenshot({path:join(chatsEvidence,`2xs-selection-${name}.png`)}); } await page.setViewportSize({width:1280,height:860}); await win.getByRole("button",{name:"Add to category…",exact:true}).click(); await win.getByRole("button",{name:"Work",exact:true}).click(); await expect.poll(()=>tree.chats.filter((row)=>(row.categories||[]).includes("work")).length).toBe(3);
  await win.locator('.chats-window-row').first().hover(); await boxes.nth(0).check(); await boxes.nth(1).check(); await win.getByRole("button",{name:"Delete",exact:true}).click(); const question=page.locator('[data-card=confirm][aria-label="Confirm"]'); await question.getByRole("button",{name:"Cancel",exact:true}).click(); expect(Object.keys(sessions)).toHaveLength(2000); await win.getByRole("button",{name:"Delete",exact:true}).click(); await question.getByRole("button",{name:"Delete",exact:true}).click(); expect(Object.keys(sessions)).toHaveLength(1998); await expect(win.getByRole("button",{name:/Chats 1998/})).toBeVisible();
  await win.getByLabel("Close Chats").click(); await page.getByRole("button",{name:"View all",exact:true}).click(); await expect(win.getByRole("searchbox",{name:"Search chats"})).toBeFocused(); await win.getByRole("searchbox",{name:"Search chats"}).fill("alp"); await expect(win.getByText("In messages",{exact:true})).toBeVisible(); await win.locator('.chats-window-message-row[data-session="chat-10"] .chats-window-message-name').click(); expect(await page.evaluate(()=>JSON.parse(sessionStorage.getItem("agentb.selection")).session_id)).toBe("chat-10"); await page.keyboard.press("Control+k"); await expect(win).toBeVisible();
  await context.close();
});

test("archive persists, restores its place, and a sent message restores it 2xt", async ({ browser }) => {
  test.setTimeout(90000);
  await mkdir(chatsEvidence,{recursive:true});
  const base={schema_version:1,complete:true,agent_id:"agent_b",role:"b",connection_id:"fixture",b_connection:"fixture",tools:[],messages:[],budget:{},activity:{completed_stages:[]},timeline:[],chat:[],runnable:true,closed:false,run:{status:"idle"}};
  const sessions={kept:{...base,id:"kept",label:"Kept chat",created_at:"2026-11-10T00:00:00Z",last_activity:"2026-11-10T00:00:00Z"},busy:{...base,id:"busy",label:"Busy chat",created_at:"2026-11-09T00:00:00Z",last_activity:"2026-11-09T00:00:00Z",run:{status:"running"}}};
  const tree={folders:["Work"],categories:[{id:"pinned",name:"Pinned"}],chats:[{id:"kept",name:"Kept chat",folder:"Work",pinned:true,categories:["pinned"],archived:false,last_activity:sessions.kept.last_activity},{id:"busy",name:"Busy chat",folder:"",pinned:false,archived:false,last_activity:sessions.busy.last_activity}]};
  const snapshot=()=>({sessions,connections:[{id:"fixture"}],config:{agents:[{name:"agent_b",b:"fixture"}],connections:[{id:"fixture"}]},flow:{stages:[],edges:[]},tools:[],plans:[],profiles:{active:"",names:[]},build:{}});
  const context=await browser.newContext({viewport:{width:1280,height:860}}); await context.addInitScript(({data})=>{sessionStorage.setItem("agentb.selection",JSON.stringify({agent_id:"agent_b",session_id:"kept",surface:{kind:"chat",key:"kept"}}));class Events{constructor(){this.listeners=new Map;setTimeout(()=>{const e={data:JSON.stringify({type:"snapshot",data})};for(const f of this.listeners.get("snapshot")||[])f(e)})}addEventListener(t,f){this.listeners.set(t,[...(this.listeners.get(t)||[]),f])}close(){}}globalThis.EventSource=Events;globalThis.chrome={webview:{}};},{data:snapshot()});
  const route=async(route)=>{const req=route.request(),url=new URL(req.url());if(url.pathname==="/chat")return route.fulfill({contentType:"text/html",body:indexHTML});if(url.pathname==="/api/state")return route.fulfill({contentType:"application/json",body:JSON.stringify(snapshot())});if(url.pathname==="/api/chats/tree"){if(req.method()==="POST"){const body=req.postDataJSON(),row=tree.chats.find((item)=>item.id===body.id);if(body.action==="archive")row.archived=true;if(body.action==="restore")row.archived=false;if(body.action==="pin"){row.pinned=body.pinned;row.categories=body.pinned?["pinned"]:[];}if(body.action==="move")row.folder=body.folder;}return route.fulfill({contentType:"application/json",body:JSON.stringify(tree)});}if(url.pathname==="/api/message"){tree.chats.find((row)=>row.id===req.postDataJSON().session_id).archived=false;return route.fulfill({status:202,contentType:"application/json",body:'{"run_id":"r"}'});}if(url.pathname.startsWith("/api/"))return route.fulfill({contentType:"application/json",body:"{}"});return route.fulfill({path:webRoot+url.pathname.replace(/^\/static\//,"")});}; await context.route("**/*",route);
  let page=await context.newPage(); await page.goto("http://localhost:59999/chat?setup=skip&session=kept",{waitUntil:"domcontentloaded"});
  await page.locator('.chat-list-group.recent .chat-list-row[data-session="kept"]').hover(); await page.locator(".chat-list-group.recent").getByRole("button",{name:"Kept chat menu"}).click(); await expect(page.getByRole("button",{name:"Archive",exact:true})).toBeVisible(); for(const [name,width,height] of [["wide",1280,860],["medium",800,620],["narrow",390,700]]){await page.setViewportSize({width,height});await page.screenshot({path:join(chatsEvidence,`2xt-menu-${name}.png`)});} await page.setViewportSize({width:1280,height:860}); await page.getByRole("button",{name:"Archive",exact:true}).click(); await expect(page.getByRole("button",{name:"Kept chat menu"})).toHaveCount(0);
  await page.locator('.chat-list-row[data-session="busy"]').hover(); await page.getByRole("button",{name:"Busy chat menu"}).click(); await expect(page.getByRole("button",{name:"Archive",exact:true})).toHaveCount(0); await page.screenshot({path:join(chatsEvidence,"2xt-running-menu-wide.png")});
  await page.getByRole("button",{name:"Search chats"}).click(); let win=page.locator(".chats-window"); await expect(win.getByRole("button",{name:"Archived 1"})).toBeVisible(); await page.close();
  page=await context.newPage(); await page.goto("http://localhost:59999/chat?setup=skip&session=kept",{waitUntil:"domcontentloaded"}); await page.getByRole("button",{name:"Search chats"}).click(); win=page.locator(".chats-window"); await win.getByRole("button",{name:"Archived 1"}).click(); await win.locator('.chats-window-row[data-session="kept"]').hover(); await win.getByRole("button",{name:"Kept chat menu"}).click(); await win.getByRole("button",{name:"Restore",exact:true}).click(); expect(tree.chats[0]).toMatchObject({folder:"Work",pinned:true,archived:false}); await win.getByLabel("Close Chats").click(); await expect(page.locator('.chat-list-group[data-category="pinned"]').getByText("Kept chat",{exact:true})).toBeVisible();
  await page.evaluate(async()=>{await fetch("/api/chats/tree",{method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({action:"pin",id:"kept",pinned:false})});await fetch("/api/chats/tree",{method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({action:"move",id:"kept",folder:""})});}); await page.reload({waitUntil:"domcontentloaded"}); await page.locator('.chat-list-group.recent .chat-list-row[data-session="kept"]').hover(); await page.locator(".chat-list-group.recent").getByRole("button",{name:"Kept chat menu"}).click(); await page.getByRole("button",{name:"Archive",exact:true}).click(); await page.getByRole("button",{name:"Search chats"}).click(); win=page.locator(".chats-window"); await win.getByRole("button",{name:"Archived 1"}).click(); const row=win.locator('.chats-window-row[data-session="kept"]'); await row.hover(); await row.locator('input[type="checkbox"]').check(); for(const [name,width,height] of [["wide",1280,860],["medium",800,620],["narrow",390,700]]){await page.setViewportSize({width,height});await page.screenshot({path:join(chatsEvidence,`2xt-archived-${name}.png`)});} await page.setViewportSize({width:1280,height:860}); await row.getByRole("button",{name:"Kept chat",exact:true}).click(); await page.locator("#chat-task").fill("restore this chat"); await page.locator("#chat-send").click(); await expect(page.locator(".chat-list-group.recent").getByText("Kept chat",{exact:true})).toBeVisible();
  await context.close();
});

test("the chat switcher is an agent menu with queued changes and measured captures 2us", async ({ browser }) => {
  const evidence = "logs/evidence/rel-1.62.105/captures";
  await mkdir(evidence, { recursive: true });
  const connections = [{ id: "shared", label: "Shared", model: "alpha-model" }, { id: "other", label: "Other", model: "beta-model" }];
  const agents = [{ name: "agent_b", b: "shared" }, { name: "Reviewer", b: "shared" }, { name: "Writer", b: "other" }];
  const session = { schema_version: 1, complete: true, id: "chat", label: "Chat", agent_id: "agent_b", agent_name: "agent_b", role: "b", connection_id: "shared", b_connection: "Shared", created_at: "2026-10-13T00:00:00Z", run: { status: "running" }, tools: [], messages: [], budget: {}, activity: { completed_stages: [] }, timeline: [], chat: [], runnable: true, closed: false };
  const snapshot = () => ({ sessions: { chat: session }, connections, config: { agents, connections }, flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "fixture", names: ["fixture"] }, build: {} });
  const open = async (scale) => {
    const context = await browser.newContext({ viewport: { width: 1280, height: 860 }, deviceScaleFactor: scale });
    await context.addInitScript(({ data }) => {
      sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "chat", surface: { kind: "chat", key: "chat" } }));
      class FixtureEvents { constructor() { this.listeners = new Map(); setTimeout(() => { const event = { data: JSON.stringify({ type: "snapshot", data }) }; for (const listener of this.listeners.get("snapshot") || []) listener(event); }); } addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); } close() {} }
      globalThis.EventSource = FixtureEvents; globalThis.chrome = { webview: {} };
    }, { data: snapshot() });
    const page = await context.newPage();
    await page.route("**/*", async (route) => {
      const request = route.request(), url = new URL(request.url());
      if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
      if (url.pathname === "/api/state") return route.fulfill({ contentType: "application/json", body: JSON.stringify(snapshot()) });
      if (url.pathname === "/api/chats/tree") return route.fulfill({ contentType: "application/json", body: JSON.stringify({ folders: [], chats: [{ id: "chat", folder: "" }] }) });
      if (url.pathname === "/api/sessions/chat" && request.method() === "POST") return route.fulfill({ status: 202, contentType: "application/json", body: JSON.stringify({ status: "pending" }) });
      if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" });
      return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") });
    });
    await page.goto("http://localhost:59999/chat?setup=skip&session=chat", { waitUntil: "domcontentloaded" });
    await page.locator(".shell-session-title").click();
    return { context, page };
  };
  const normal = await open(1), rows = normal.page.locator(".shell-connection-choice");
  await expect(rows).toHaveCount(3); await expect(rows.locator(".shell-agent-name")).toHaveText(["agent_b", "Reviewer", "Writer"]); await expect(rows.first()).toHaveClass(/selected/);
  await expect(rows.nth(0)).not.toContainText("Shared"); await expect(rows.nth(0)).toContainText("alpha-model"); await expect(rows.nth(2)).not.toContainText("Other"); await expect(rows.nth(2)).toContainText("beta-model"); await expect(rows.nth(0)).toContainText("checking");
  const type = await rows.first().evaluate((row) => ({ name: parseFloat(getComputedStyle(row.querySelector(".shell-agent-name")).fontSize), detail: parseFloat(getComputedStyle(row.querySelector(".shell-agent-route")).fontSize) })); expect(type.name).toBeGreaterThan(type.detail);
  expect(auditLayoutSnapshot(await normal.page.evaluate(collectLayoutSnapshot, ".shell-connection-menu"))).toEqual([]); await normal.page.screenshot({ path: join(evidence, "agent-menu-1280x860.png") });
  await rows.nth(1).click(); await expect(normal.page.locator(".shell-session-title")).toContainText("next run");
  await normal.page.evaluate(async () => { const bus = await import("/static/js/bus.js"); bus.store.config.agents.push({ name: "Detached", b: "gone" }); bus.reduce({ type: "config.changed", data: { config: bus.store.config } }); });
  await normal.page.locator(".shell-session-title").click(); await expect(normal.page.locator(".shell-connection-choice").nth(3)).toContainText("no connection"); await expect(normal.page.locator(".shell-connection-choice").nth(3)).toBeDisabled(); await normal.context.close();
  const scaled = await open(1.75); await scaled.page.screenshot({ path: join(evidence, "agent-menu-1280x860-175.png") }); await scaled.context.close();
});

test("no-chat composer selects and starts on the chosen profile 2y3", async ({ browser }) => {
  const evidence = "logs/evidence/rel-1.62.206/captures"; await mkdir(evidence, { recursive: true });
  const connections = [{ id: "one", label: "Home", model: "alpha-model" }, { id: "two", label: "Other", model: "beta-model" }];
  const agents = [{ name: "agent_b", b: "one" }, { name: "Reviewer", b: "two" }];
  const sessions = {};
  const created = [];
  const snapshot = () => ({ sessions, connections, config: { agents, connections }, connection_health: { one: { lamp: "ok", word: "ready" }, two: { lamp: "ok", word: "ready" } }, flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "fixture", names: ["fixture"] }, build: {} });
  const context = await browser.newContext({ viewport: { width: 1280, height: 860 } });
  await context.addInitScript(({ data }) => {
    if (!sessionStorage.getItem("agentb.selection")) sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "", surface: { kind: "chat", key: "" } }));
    class FixtureEvents { constructor() { this.listeners = new Map(); setTimeout(() => { const event = { data: JSON.stringify({ type: "snapshot", data }) }; for (const listener of this.listeners.get("snapshot") || []) listener(event); }); } addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); } close() {} }
    globalThis.EventSource = FixtureEvents; globalThis.chrome = { webview: {} };
  }, { data: snapshot() });
  const page = await context.newPage();
  await page.route("**/*", async (route) => {
    const request = route.request(), url = new URL(request.url());
    if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
    if (url.pathname === "/api/state") return route.fulfill({ contentType: "application/json", body: JSON.stringify(snapshot()) });
    if (url.pathname === "/api/chats/tree") return route.fulfill({ contentType: "application/json", body: JSON.stringify({ folders: [], chats: Object.keys(sessions).map((id) => ({ id, folder: "" })) }) });
    if (url.pathname === "/api/sessions" && request.method() === "POST") { const body = request.postDataJSON(); created.push(body); const session = { id: "picked", label: "New chat", agent_id: body.agent_id, role: "b", connection_id: "two", created_at: "2026-11-13T00:00:00Z", messages: [], chat: [], timeline: [], run: { status: "idle" }, runnable: true }; sessions.picked = session; return route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify({ session }) }); }
    if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" });
    return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") });
  });
  await page.goto("http://localhost:59999/chat?setup=skip", { waitUntil: "domcontentloaded" });
  await expect(page.locator("#chat-agent-choice .chat-agent-choice-name")).toHaveText("agent_b"); // item 3bz: one item, agent and model
  await expect(page.locator("#chat-agent-choice")).toHaveAttribute("title", "agent_b · alpha-model");
  await page.locator(".shell-session-title").click();
  const choices = page.locator(".shell-connection-choice");
  await expect(choices.first()).toHaveClass(/selected/);
  await choices.nth(1).click();
  await expect(page.locator("#chat-agent-choice .chat-agent-choice-name")).toHaveText("Reviewer");
  await page.reload({ waitUntil: "domcontentloaded" });
  await expect(page.locator("#chat-agent-choice .chat-agent-choice-name")).toHaveText("Reviewer");
  for (const [name, width, height] of [["narrow", 304, 700], ["medium", 1280, 800], ["wide", 1920, 1080]]) {
    await page.setViewportSize({ width, height });
    if (width === 304) await page.evaluate(() => {
      document.body.classList.replace("chat-list-visible", "chat-list-hidden");
      document.querySelector(".chat-list-panel").hidden = true;
    });
    else await page.evaluate(() => {
      document.body.classList.replace("chat-list-hidden", "chat-list-visible");
      document.querySelector(".chat-list-panel").hidden = false;
    });
    await page.screenshot({ path: join(evidence, `2y3-no-chat-${name}-closed.png`) });
    await page.locator(".shell-session-title").click();
    await page.screenshot({ path: join(evidence, `2y3-no-chat-${name}-open.png`) });
    await page.keyboard.press("Escape");
  }
  await page.locator(".chat-list-new").click();
  expect(created.at(-1)?.agent_id).toBe("reviewer");
  await context.close();
});

test("removing the gear leaves no gap and keeps the window controls at the edge 2si", async ({ browser }) => {
  const currentShell = await readFile(new URL("../../web/js/shell.js", import.meta.url), "utf8");
  const session = { schema_version: 1, complete: true, id: "chat-0", label: "Chat", agent_id: "agent_b", role: "b", connection_id: "fixture", b_connection: "fixture", created_at: "2026-10-06T00:00:00Z", run: { status: "idle" }, tools: [], messages: [], budget: {}, activity: { completed_stages: [] }, timeline: [], chat: [], runnable: true, closed: false };
  const snapshot = { sessions: { [session.id]: session }, connections: [{ id: "fixture", label: "fixture" }], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [{ id: "fixture", label: "fixture" }] }, flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "", names: [] }, build: {} };
  const measure = async (shell) => {
    const context = await browser.newContext({ viewport: { width: 1400, height: 800 } });
    await context.addInitScript(({ data }) => { sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "chat-0", surface: { kind: "chat", key: "chat-0" } })); class FixtureEvents { constructor() { this.listeners = new Map(); setTimeout(() => { const event = { data: JSON.stringify({ type: "snapshot", data }) }; for (const listener of this.listeners.get("snapshot") || []) listener(event); }); } addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); } close() {} } globalThis.EventSource = FixtureEvents; }, { data: snapshot });
    const page = await context.newPage();
    await page.route("**/*", async (route) => { const url = new URL(route.request().url()); if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML }); if (url.pathname === "/static/js/shell.js") return route.fulfill({ contentType: "text/javascript", body: shell }); if (url.pathname === "/api/chats/tree") return route.fulfill({ contentType: "application/json", body: JSON.stringify({ folders: [], chats: [{ id: "chat-0", folder: "" }] }) }); if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" }); return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") }); });
    await page.goto("http://localhost:59999/chat?setup=skip&session=chat-0", { waitUntil: "domcontentloaded" });
    await page.evaluate(() => document.fonts.ready);
    await expect(page.locator(".shell-right")).toBeVisible();
    await page.locator(".shell-session-title").evaluate((node) => { node.style.width = ""; });
    const boxes = await page.locator(".shell-right > :not(.shell-menu)").evaluateAll((nodes) => nodes.map((node) => { const box = node.getBoundingClientRect(); return [node.className, box.x, box.y, box.width, box.height]; }));
    await context.close();
    return boxes;
  };
  const current = await measure(currentShell);
  const byClass = (rows, name) => rows.find((row) => row[0] === name);
  expect(byClass(current, "shell-settings")).toBeUndefined();
  const controls = byClass(current, "shell-window-controls"), lamp = byClass(current, "shell-session-lamp"), title = byClass(current, "shell-session-title");
  expect(controls[1] + controls[3]).toBe(1400);
  expect(title[1] - (lamp[1] + lamp[3])).toBe(8);
});

// Item 2x2: Send is live before the first snapshot reaches the store. A Send in that window
// found no chat and opened a new one, even when the link names a chat, so a person who
// opened a chat by its link and sent at once had two chats.
test("a Send before the first snapshot goes into the chat the link names 2x2", async ({ browser }) => {
  test.setTimeout(60000);
  const base = { schema_version: 1, complete: true, agent_id: "agent_b", role: "b", connection_id: "fixture", b_connection: "fixture", tools: [], messages: [], budget: {}, activity: { completed_stages: [] }, timeline: [], chat: [], runnable: true, closed: false, run: { status: "idle" } };
  for (const delay of [0, 50, 200]) {
    const sessions = {
      opened: { ...base, id: "opened", label: "Opened by link", created_at: "2026-10-05T00:00:00Z" },
      earlier: { ...base, id: "earlier", label: "Selected earlier", created_at: "2026-10-04T00:00:00Z" },
    };
    const calls = [];
    const snapshot = () => ({ sessions, connections: [{ id: "fixture", label: "fixture" }], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [{ id: "fixture", label: "fixture" }] }, flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "", names: [] }, build: {} });
    const context = await browser.newContext({ viewport: { width: 1400, height: 800 } });
    await context.addInitScript(({ data }) => {
      sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "earlier", surface: { kind: "chat", key: "earlier" } }));
      // the stream opens and sends its snapshot only when the test releases it.
      class HeldEvents { constructor() { this.listeners = new Map(); globalThis.releaseSnapshot = () => { this.onopen?.(); const event = { data: JSON.stringify({ type: "snapshot", data }) }; for (const listener of this.listeners.get("snapshot") || []) listener(event); }; } addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); } close() {} }
      globalThis.EventSource = HeldEvents;
    }, { data: snapshot() });
    const page = await context.newPage();
    await page.route("**/*", async (route) => {
      const request = route.request(), url = new URL(request.url());
      if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
      if (url.pathname === "/api/state") return route.fulfill({ contentType: "application/json", body: JSON.stringify(snapshot()) });
      if (url.pathname === "/api/sessions" && request.method() === "POST") {
        const id = `new${Object.keys(sessions).length}`;
        calls.push({ create: id });
        sessions[id] = { ...base, id, label: "New chat", created_at: "2026-10-06T07:00:00Z" };
        return route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify({ session: sessions[id] }) });
      }
      if (url.pathname === "/api/message") { const body = request.postDataJSON(); calls.push({ message: body.session_id, text: body.text }); return route.fulfill({ contentType: "application/json", body: "{}" }); }
      if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType: "application/json", body: "{}" });
      return route.fulfill({ path: webRoot + url.pathname.replace(/^\/static\//, "") });
    });
    await page.goto("http://localhost:59999/chat?setup=skip&session=opened", { waitUntil: "domcontentloaded" });
    await page.waitForTimeout(delay);
    await page.locator("#chat-task").fill(`sent ${delay} ms after the page`);
    await page.locator("#chat-send").click();
    await page.waitForTimeout(300);
    await page.evaluate(() => globalThis.releaseSnapshot());
    await expect.poll(() => calls.length).toBeGreaterThan(0);
    await page.waitForTimeout(300);
    expect(calls, `Send ${delay} ms after the page`).toEqual([{ message: "opened", text: `sent ${delay} ms after the page` }]);
    await context.close();
  }
});

test("a chat whose run a phone started opens from the list and the Chats window while it streams 30j", async ({ browser }) => {
  const base = { schema_version:1, complete:true, agent_id:"agent_b", role:"b", connection_id:"fixture", b_connection:"fixture", tools:[], messages:[], budget:{}, activity:{completed_stages:[]}, timeline:[], runnable:true, closed:false, run:{status:"idle"} };
  const at = (minutes) => new Date(Date.UTC(2026,10,29,12,0,0) - minutes*60000).toISOString();
  const live = (id, text) => [{ type:"user", key:`${id}-ask`, text:"Fixture request" }, { type:"agent", key:`${id}-reply`, run_id:`${id}-run`, text, done:false }];
  const sessions = {
    // The page last saw this chat closed; the phone's message reopened it and its run streams.
    phone: { ...base, id:"phone", label:"Phone chat", origin:"phone", owner:"phone", closed:true, run:{status:"running", run_id:"phone-run"}, activity:{stage:"call_model", stage_state:"enter", started_at:Date.now()}, chat:live("phone", "Phone reply arriving"), created_at:at(1), last_activity:at(1) },
    second: { ...base, id:"second", label:"Second run", run:{status:"running", run_id:"second-run"}, activity:{stage:"call_model", stage_state:"enter", started_at:Date.now()}, chat:live("second", "Second reply arriving"), created_at:at(2), last_activity:at(2) },
    waiting: { ...base, id:"waiting", label:"Waiting chat", run:{status:"paused", run_id:"waiting-run", paused_for:"approval"}, chat:live("waiting", "Waiting for a decision"), created_at:at(3), last_activity:at(3) },
    other: { ...base, id:"other", label:"Other chat", chat:[{ type:"user", key:"other-ask", text:"An earlier question" }], created_at:at(4), last_activity:at(4) },
  };
  const tree = { folders:[], chats:Object.values(sessions).map((s) => ({ id:s.id, name:s.label, folder:"", pinned:false, last_activity:s.last_activity })) };
  const snapshot = () => ({ sessions, connections:[{id:"fixture"}], config:{agents:[{name:"agent_b",b:"fixture"}],connections:[{id:"fixture"}]}, flow:{stages:[],edges:[]}, tools:[], plans:[], profiles:{active:"",names:[]}, build:{} });
  const context = await browser.newContext({ viewport:{ width:1280, height:860 } });
  await context.addInitScript(({ data }) => { sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id:"agent_b", session_id:"other", surface:{ kind:"chat", key:"other" } })); class Events { constructor() { this.listeners = new Map; setTimeout(() => { const e = { data:JSON.stringify({ type:"snapshot", data }) }; for (const f of this.listeners.get("snapshot") || []) f(e); }); } addEventListener(t, f) { this.listeners.set(t, [...(this.listeners.get(t) || []), f]); } close() {} } globalThis.EventSource = Events; globalThis.chrome = { webview:{} }; }, { data:snapshot() });
  const reopened = [];
  const page = await context.newPage();
  await page.route("**/*", async (route) => {
    const req = route.request(), url = new URL(req.url());
    if (url.pathname === "/chat") return route.fulfill({ contentType:"text/html", body:indexHTML });
    if (url.pathname === "/api/state") return route.fulfill({ contentType:"application/json", body:JSON.stringify(snapshot()) });
    if (url.pathname === "/api/chats/tree") return route.fulfill({ contentType:"application/json", body:JSON.stringify(tree) });
    const reopen = url.pathname.match(/^\/api\/sessions\/([^/]+)\/reopen$/);
    // The server answers 200 for a chat that is already open (30j).
    if (reopen) { reopened.push(reopen[1]); sessions[reopen[1]].closed = false; return route.fulfill({ contentType:"application/json", body:JSON.stringify({ session_id:reopen[1] }) }); }
    if (url.pathname.startsWith("/api/")) return route.fulfill({ contentType:"application/json", body:"{}" });
    return route.fulfill({ path:webRoot + url.pathname.replace(/^\/static\/(~[^/]+\/)?/, "") });
  });
  await page.goto("http://localhost:59999/chat?setup=skip&session=other", { waitUntil:"domcontentloaded" });
  const log = page.locator("#chat-log");
  await expect(log).toContainText("An earlier question");
  const opensWithin = async (open, text) => { const started = Date.now(); await open(); await expect(log).toContainText(text, { timeout:1000 }); return Date.now() - started; };
  const timings = {};
  timings.listPhone = await opensWithin(() => page.locator('.chat-list-row[data-session="phone"] .chat-list-name').click(), "Phone reply arriving");
  timings.listOther = await opensWithin(() => page.locator('.chat-list-row[data-session="other"] .chat-list-name').click(), "An earlier question");
  timings.listSecond = await opensWithin(() => page.locator('.chat-list-row[data-session="second"] .chat-list-name').click(), "Second reply arriving");
  timings.listWaiting = await opensWithin(() => page.locator('.chat-list-row[data-session="waiting"] .chat-list-name').click(), "Waiting for a decision");
  sessions.phone.closed = true; // seen closed again by a page that missed the reopen
  timings.windowPhone = await opensWithin(async () => { await page.locator(".chat-list-search").click(); await page.locator('.chats-window .chats-window-name', { hasText:"Phone chat" }).click(); }, "Phone reply arriving");
  console.log(`30j open timings ms ${JSON.stringify(timings)}; reopen asks ${JSON.stringify(reopened)}`);
  for (const [way, ms] of Object.entries(timings)) expect(ms, way).toBeLessThan(1000);
  await context.close();
});

test("the chat list marks the open chat and cues work in the name 32h", async ({ browser }, testInfo) => {
  const long = "A".repeat(200);
  const chat = (id, label, status = "idle") => ({
    id, label, schema_version: 1, complete: true, agent_id: "agent_b", role: "b",
    runnable: true, closed: false, run: { status, run_id: id }, chat: [],
    cursor: { generation: id, offset: 0 }, created_at: "2026-10-04T00:00:00Z", activity: {},
  });
  const data = {
    sessions: { open: chat("open", "Open fixture"), running: chat("running", "Running fixture", "running"),
      paused: chat("paused", "Paused fixture", "paused"), long: chat("long", long),
      offline: { ...chat("offline", "Offline fixture"), model_unreachable: { reason: "offline" } } },
    connections: [], config: { agents: [{ name: "agent_b", b: "fixture" }], connections: [] },
    profiles: { names: [] }, flow: { stages: [], edges: [] }, plans: [], tools: [], build: {},
  };
  const context = await browser.newContext({ viewport: { width: 1280, height: 860 } });
  await context.addInitScript(state => {
    if (!sessionStorage.getItem("agentb.selection")) sessionStorage.setItem("agentb.selection", JSON.stringify({
      agent_id: "agent_b", session_id: "open", surface: { kind: "chat", key: "open" },
    }));
    globalThis.EventSource = class {
      constructor() { this.listeners = []; globalThis.chatListEvents = this; setTimeout(() => this.emit(state)); }
      addEventListener(type, listener) { if (type === "snapshot") this.listeners.push(listener); }
      emit(state) { for (const listener of this.listeners) listener({data: JSON.stringify({ type: "snapshot", data: state })}); }
      close() {}
    };
  }, data);
  const page = await context.newPage();
  await page.route("**/*", route => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
    if (path === "/api/state") return route.fulfill({ json: data });
    if (path === "/api/chats/tree") return route.fulfill({ json: { folders: [], chats: Object.values(data.sessions).map(session => ({ id: session.id, name: session.label, folder: "" })) } });
    return path.startsWith("/api/") ? route.fulfill({ json: {} }) : route.fulfill({ path: webRoot + path.replace(/^\/static\//, "") });
  });
  const list = page.locator(".chat-list");
  const row = id => list.locator(`.chat-list-row[data-session="${id}"]`);
  try {
    await page.goto("http://chat-list-fixture.test/chat?setup=skip&session=open");
    await expect(row("open")).toBeVisible();
    await expect(list.locator(".chat-list-row.selected")).toHaveCount(1);
    await expect(row("open")).toHaveClass(/selected/);
    await expect(list.locator(".chat-list-state")).toHaveCount(0);
    await expect(row("offline").locator(".chat-list-name")).toHaveAttribute("aria-description", "Model unreachable");
    for (const width of [304, 1280, 1920]) {
      await page.setViewportSize({ width, height: 860 });
      if (width === 304 && !await list.isVisible()) await page.locator(".chat-list-handle").click();
      const longName = row("long").locator(".chat-list-name");
      await longName.hover();
      await expect(longName).toHaveAttribute("title", long);
      await expect(longName).toHaveCSS("text-overflow", "ellipsis");
      await page.mouse.move(width - 5, 20);
      const styles = await list.evaluate(node => {
        const pick = (selector) => getComputedStyle(node.querySelector(selector));
        const name = pick('[data-session="running"] .chat-list-name');
        const group = pick(".chat-list-group-name");
        return { width: node.clientWidth, scroll: node.scrollWidth,
          selected: pick(".selected").backgroundColor, edge: pick(".selected").boxShadow,
          idle: pick('[data-session="long"]').backgroundColor, running: pick('[data-session="running"]').backgroundColor,
          viewAll: pick(".chat-list-view-all").backgroundColor, clip: name.backgroundClip, speed: name.animationDuration,
          heading: parseFloat(group.fontSize), headingColor: group.color, nameSize: parseFloat(name.fontSize),
          muted: pick(".chat-list-view-all").color };
      });
      expect(styles.scroll).toBe(styles.width);
      expect(styles.edge).toContain("inset"); // item 346: a signal-green accent on the open chat
      expect(styles.viewAll).toBe("rgba(0, 0, 0, 0)");
      expect(styles.selected).not.toBe(styles.idle);
      expect(styles.running).toBe(styles.idle);
      expect(styles.clip).toBe("text");
      expect(styles.speed).toBe("1.6s");
      expect(styles.heading).toBeLessThan(styles.nameSize);
      expect(styles.headingColor).not.toBe(styles.muted);
      await expect(row("paused").getByText("needs you")).toBeVisible();
      await page.screenshot({ path: testInfo.outputPath(`chat-list-${width}.png`) });
      // The full tooltip was verified above. Audit a normal label for the
      // generic layout rule that requires untruncated control text.
      data.sessions.long.label = "Long name fixture";
      await page.evaluate(state => globalThis.chatListEvents.emit(state), data);
      await expect(longName).toHaveText("Long name fixture");
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".chat-list"))).toEqual([]);
      data.sessions.long.label = long;
      await page.evaluate(state => globalThis.chatListEvents.emit(state), data);
    }
    for (const paused_for of ["approval", "answer", "credential"]) {
      data.sessions.paused.run = { status: "paused", paused_for };
      await page.evaluate(state => globalThis.chatListEvents.emit(state), data);
      await expect(row("paused").getByText("needs you")).toBeVisible();
    }
    data.sessions.paused.run = { status: "idle" };
    await page.evaluate(state => globalThis.chatListEvents.emit(state), data);
    await expect(row("paused").getByText("needs you")).toHaveCount(0);
    const sweep = await row("running").locator(".chat-list-name").evaluate(async node => {
      node.style.setProperty("--chat-pulse-delay", "0ms");
      await new Promise(requestAnimationFrame);
      const animation = node.getAnimations()[0];
      animation.pause();
      await animation.ready;
      const positions = [];
      for (const time of [0, 800, 1600]) {
        animation.currentTime = time;
        await new Promise(requestAnimationFrame);
        positions.push(parseFloat(getComputedStyle(node).backgroundPositionX));
      }
      const gradient = getComputedStyle(node).backgroundImage;
      animation.play();
      return { positions, gradient };
    });
    expect(sweep.positions[0]).toBeGreaterThan(sweep.positions[1]);
    expect(sweep.positions[1]).toBeGreaterThan(sweep.positions[2]);
    expect(sweep.gradient).toContain("rgb(232, 238, 244)");
    expect(sweep.gradient).toContain("rgb(60, 240, 138)");
    await page.emulateMedia({ reducedMotion: "reduce" });
    const reduced = await row("running").locator(".chat-list-name").evaluate(node => {
      const style = getComputedStyle(node);
      const signal = document.createElement("span"); signal.style.color = "var(--signal)"; node.append(signal);
      const result = [style.animationName, style.backgroundImage, style.color, getComputedStyle(signal).color]; signal.remove();
      return result;
    });
    expect(reduced.slice(0, 2)).toEqual(["none", "none"]);
    expect(reduced[2]).toBe(reduced[3]);
    await row("running").locator(".chat-list-name").click();
    await expect(list.locator(".chat-list-row.selected")).toHaveCount(1);
    await expect(row("running")).toHaveClass(/selected/);
    await page.locator(".chat-list-search").click();
    await page.locator(".chats-window input[type=search]").fill("Open fixture");
    await expect(page.locator(".chats-window .chats-window-name")).toHaveText(["Open fixture"]);
    await expect(list.locator(".chat-list-row.selected")).toHaveCount(1);
    await expect(row("running")).toHaveClass(/selected/);
    await page.getByRole("button", { name: "Close Chats" }).click();
    await page.reload();
    await expect(list.locator(".chat-list-row.selected")).toHaveCount(1);
    await expect(row("running")).toHaveClass(/selected/);
  } finally {
    await context.close();
  }
});

test("39d sidebar tiles and native folder disclosures persist", async ({ browser }, testInfo) => {
  const origin = "http://localhost:59999";
  const row = { role: "b", agent_id: "agent_b", complete: true, runnable: true, chat: [], run: { status: "idle" }, last_activity: "2026-10-06T06:00:00Z" };
  const snapshot = { sessions: {
    one: { ...row, id: "one", label: "Invoice notes", workspace: "C:\\work\\acme\\Invoices" },
    two: { ...row, id: "two", label: "Garden notes", workspace: "C:\\work\\acme\\Garden" },
  }, config: { agents: [{ name: "agent_b" }] }, profiles: { names: [] }, build: {} };
  const tree = { chats: [{ id: "one" }, { id: "two" }], categories: [] };
  let writes = 0;
  const open = async (storageState) => {
    const context = await browser.newContext({ viewport: { width: 1280, height: 860 }, storageState });
    await context.addInitScript(data => {
      globalThis.EventSource = class {
        constructor() { this.listeners = new Map(); setTimeout(() => {
          this.onopen?.();
          const event = { data: JSON.stringify({ type: "snapshot", data }) };
          for (const listener of this.listeners.get("snapshot") || []) listener(event);
        }); }
        addEventListener(type, listener) { this.listeners.set(type, [...(this.listeners.get(type) || []), listener]); }
        close() {}
      };
    }, snapshot);
    const page = await context.newPage();
    await page.route("**/*", route => {
      const request = route.request(), path = new URL(request.url()).pathname;
      if (path === "/chat") return route.fulfill({ contentType: "text/html", body: indexHTML });
      if (path === "/api/state") return route.fulfill({ json: snapshot });
      if (path === "/api/repositories") return route.fulfill({ json: Object.values(snapshot.sessions).map(chat => ({ repo: chat.workspace })) });
      if (path === "/api/chats/tree") {
        if (request.method() === "POST") writes++;
        return route.fulfill({ json: tree });
      }
      if (path.startsWith("/api/")) return route.fulfill({ json: {} });
      return route.fulfill({ path: webRoot + path.replace(/^\/static\//, "") });
    });
    await page.goto(origin + "/chat?setup=skip");
    return { context, page };
  };
  let { context, page } = await open();
  const heading = (name) => page.locator(".chat-list-folder > summary").filter({ hasText: name });
  try {
    const invoices = heading("Invoices");
    const garden = heading("Garden");
    const recent = page.locator(".chat-list-group.recent > summary");
    await expect(recent.locator(".chat-list-icon-tile > .icon-clock")).toBeVisible();
    await expect(invoices).toHaveAttribute("aria-expanded", "true");
    await invoices.locator(".chat-list-folder-name").click();
    await expect(invoices).toHaveAttribute("aria-expanded", "false");
    await expect(invoices.locator(".icon-folder")).toBeVisible();
    await invoices.locator(".chat-list-icon-tile").click();
    await expect(invoices).toHaveAttribute("aria-expanded", "true");
    await expect(invoices.locator(".icon-folder-open")).toBeVisible();
    await garden.press("Space");
    await expect(garden).toHaveAttribute("aria-expanded", "false");
    await garden.press("Enter");
    await expect(garden).toHaveAttribute("aria-expanded", "true");
    await garden.press("Enter");
    await expect(garden).toHaveAttribute("aria-expanded", "false");
    await invoices.hover();
    await invoices.getByRole("button", { name: "Invoices folder menu" }).click();
    await expect(page.getByRole("button", { name: "Add to category…" })).toBeVisible();
    await expect(invoices).toHaveAttribute("aria-expanded", "true");
    await page.keyboard.press("Escape");
    await invoices.dispatchEvent("drop");
    await expect(invoices).toHaveAttribute("aria-expanded", "true");
    expect(writes).toBe(0);
    const storageState = await context.storageState();
    await context.close();
    ({ context, page } = await open(storageState));
    await expect(heading("Garden")).toHaveAttribute("aria-expanded", "false");
    await expect(heading("Invoices")).toHaveAttribute("aria-expanded", "true");
    await heading("Garden").press("Enter");
    const setRun = async status => {
      snapshot.sessions.one.run = { status };
      await page.evaluate(async data => { const { reduce } = await import("/static/js/bus.js"); reduce({ type: "snapshot", data }); }, snapshot);
    };
    await expect(page.locator(".chat-list-folder.working")).toHaveCount(0);
    await setRun("running");
    await expect(page.locator(".chat-list-folder.working")).toHaveCount(1);
    await expect(heading("Invoices").locator(".chat-list-icon-tile")).toHaveCSS("color", "rgb(60, 240, 138)");
    for (const [width, height] of [[304,254],[1280,860],[1920,1080]]) {
      await page.setViewportSize({ width, height });
      const tile = heading("Invoices").locator(".chat-list-icon-tile");
      await expect(tile).toHaveCSS("border-radius", "6px");
      await expect(tile).toHaveCSS("width", "22px");
      await expect(tile).toHaveCSS("height", "22px");
      await expect(tile).toHaveCSS("color", "rgb(60, 240, 138)");
      await expect(heading("Garden").locator(".chat-list-icon-tile")).toHaveCSS("color", "rgb(112, 125, 139)");
      const issues = await page.evaluate(collectLayoutSnapshot, ".chat-list");
      expect(auditLayoutSnapshot(issues)).toEqual([]);
      const path = process.env.PROOF ? join(process.env.PROOF, "folder-tiles-" + width + ".png") : testInfo.outputPath("folder-tiles-" + width + ".png");
      await page.screenshot({ path });
    }
    await setRun("stopping");
    await expect(page.locator(".chat-list-folder.working")).toHaveCount(1);
    await setRun("idle");
    await expect(page.locator(".chat-list-folder.working")).toHaveCount(0);
    await expect(heading("Invoices").locator(".chat-list-icon-tile")).toHaveCSS("color", "rgb(112, 125, 139)");
  } finally {
    await context.close();
  }
});
