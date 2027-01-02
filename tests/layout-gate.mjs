import assert from "node:assert/strict";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { resolve, join } from "node:path";
import { pathToFileURL } from "node:url";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { removeTreeWithinAllowedRoots } from "../tools/removal-guard.mjs";

const within = (inner, outer, tolerance = 1) => inner.left >= outer.left - tolerance && inner.top >= outer.top - tolerance && inner.right <= outer.right + tolerance && inner.bottom <= outer.bottom + tolerance;
const intersects = (a, b, tolerance = 1) => Math.min(a.right, b.right) - Math.max(a.left, b.left) > tolerance && Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > tolerance;
const same = (values, tolerance = 1) => values.length < 2 || Math.max(...values) - Math.min(...values) <= tolerance;

export function auditLayoutSnapshot(snapshot) {
  const failures = [];
  const add = (rule, element, detail) => failures.push({ rule, element, detail });
  const elements = snapshot.elements || [];
  for (const element of elements) {
    if (element.textWhole === false) add("L1", element.id, "text or value is not whole");
    if (element.container && !within(element.box, element.container)) add("L4", element.id, "control is outside its container");
  }
  for (let left = 0; left < elements.length; left++) for (let right = left + 1; right < elements.length; right++) {
    const a = elements[left], b = elements[right];
    if (a.parent === b.id || b.parent === a.id || a.parent && a.parent === b.parent && a.allowSiblingOverlap && b.allowSiblingOverlap) continue;
    if (intersects(a.box, b.box)) add("L2", `${a.id} / ${b.id}`, "visible elements overlap");
  }
  const scrolls = snapshot.scrolls || [];
  for (const region of scrolls) if (region.horizontal) add("L3", region.id, "horizontal scrolling");
  for (let child = 0; child < scrolls.length; child++) for (let parent = 0; parent < scrolls.length; parent++) {
    if (child === parent) continue;
    if (within(scrolls[child].box, scrolls[parent].box) && scrolls[child].box.width < scrolls[parent].box.width - 1 && scrolls[child].box.height < scrolls[parent].box.height - 1) { add("L3", `${scrolls[parent].id} / ${scrolls[child].id}`, "nested scrollers"); child = scrolls.length; break; }
  }
  for (const group of snapshot.groups || []) {
    const rows = group.rows || [];
    const columns = [];
    for (const row of rows) {
      let column = columns.find((candidate) => Math.abs(candidate[0].label.left - row.label.left) <= 2);
      if (!column) columns.push(column = []);
      column.push(row);
    }
    if (columns.some((column) => !same(column.map(({ label }) => label.left)) || !same(column.map(({ control }) => control.left))) || rows.some((row) => row.controlHeights?.length > 1 && !same(row.controlHeights))) add("L5", group.id, "labels and controls do not start together, or controls in one row differ in height");
  }
  for (const gap of snapshot.gaps || []) {
    const floor = gap.compound ? 4 : 8;
    if (gap.value < floor || ![4, 8, 12, 16, 24, 32, 48, 64].includes(Math.round(gap.value))) add("L6", gap.id, `${gap.value}px is off the spacing scale`);
  }
  return failures;
}

export function collectLayoutSnapshot(rootSelector = "body") {
  const root = document.querySelector(rootSelector);
  if (!root) throw new Error(`layout root not found: ${rootSelector}`);
  const visible = (node) => {
    const style = getComputedStyle(node), box = node.getBoundingClientRect();
    return node.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }) && style.display !== "none" && style.visibility !== "hidden" && box.width > 0 && box.height > 0;
  };
  const rect = (node) => { const box = node.getBoundingClientRect(); return { left: box.left, top: box.top, right: box.right, bottom: box.bottom, width: box.width, height: box.height }; };
  const identity = (node, index = 0) => node.getAttribute("aria-label") || node.getAttribute("data-path") || node.id || node.textContent?.trim().replace(/\s+/g, " ").slice(0, 60) || `${node.tagName.toLowerCase()}-${index}`;
  const candidates = [...root.querySelectorAll("input,select,textarea,button,summary,[data-layout-item]")].filter(visible);
  const canvas = document.createElement("canvas"), context = canvas.getContext("2d");
  const elements = candidates.map((node, index) => { const style = getComputedStyle(node), box = rect(node), value = node.matches('input[type="radio"],input[type="checkbox"]') ? "" : node.matches("input,textarea") ? node.value : node.matches("select") ? node.selectedOptions[0]?.textContent || "" : node.textContent?.trim().replace(/\s+/g, " ") || ""; context.font = style.font; const textWidth = context.measureText(value).width, nativeInset = node.matches('input[type="number"],select') ? parseFloat(style.fontSize || "0") * 1.5 : 0, available = node.clientWidth - parseFloat(style.paddingLeft || 0) - parseFloat(style.paddingRight || 0) - nativeInset, wraps = node.matches("textarea") || node.children.length > 0; const textWhole = !value || (wraps ? node.scrollWidth <= node.clientWidth + 1 && node.scrollHeight <= node.clientHeight + 1 : textWidth <= available + 1); const containerNode = node.closest(".setting-menu[popover],.setting-row,.connection-row,.connection-editor,.settings-actions,.connection-actions,.settings-content") || root, containerStyle = getComputedStyle(containerNode), container = rect(containerNode); if (/^(auto|scroll|overlay)$/.test(containerStyle.overflowY) && containerNode.scrollHeight > containerNode.clientHeight + 1) { container.top = -1e9; container.bottom = 1e9; } return { id: identity(node, index), box, container, textWhole, parent: candidates.includes(node.parentElement) ? identity(node.parentElement) : "" }; });
  const page = document.scrollingElement;
  const scrollNodes = [page, ...root.querySelectorAll("*")].filter((node, index, all) => {
    if (!node || all.indexOf(node) !== index || !visible(node) || node.matches?.("input,select")) return false;
    if (node === page) return node.scrollHeight > node.clientHeight + 1 || node.scrollWidth > node.clientWidth + 1;
    const style = getComputedStyle(node);
    const scrollsY = /^(auto|scroll|overlay)$/.test(style.overflowY) && node.scrollHeight > node.clientHeight + 1;
    const scrollsX = /^(auto|scroll|overlay)$/.test(style.overflowX) && node.scrollWidth > node.clientWidth + 1;
    return scrollsX || scrollsY;
  });
  const scrolls = scrollNodes.map((node, index) => { const style = getComputedStyle(node); return { id: node === page ? "page" : identity(node, index), box: node === page ? { left: 0, top: 0, right: innerWidth, bottom: innerHeight, width: innerWidth, height: innerHeight } : rect(node), horizontal: node.scrollWidth > node.clientWidth + 1 && (node === page || /^(auto|scroll|overlay)$/.test(style.overflowX)) }; });
  const groups = [...root.querySelectorAll(".connection-fieldset")].map((node, index) => ({ id: identity(node, index), rows: [...node.querySelectorAll(":scope > .setting-row")].filter(visible).map((row) => ({ label: rect(row.querySelector(":scope > label")), control: rect(row.querySelector(":scope > div")), controlHeights: [...row.querySelectorAll(":scope > div input,:scope > div select,:scope > div textarea,:scope > div button")].filter(visible).map((control) => rect(control).height) })) })).filter(({ rows }) => rows.length > 1);
  const gaps = [];
  for (const group of root.querySelectorAll(".settings-actions,.connection-actions")) { const children = [...group.children].filter(visible).sort((a, b) => { const first = rect(a), second = rect(b); return Math.abs(first.top - second.top) <= 1 ? first.left - second.left : first.top - second.top; }); for (let index = 1; index < children.length; index++) if (Math.abs(rect(children[index]).top - rect(children[index - 1]).top) <= 1) gaps.push({ id: identity(group), value: Math.round(rect(children[index]).left - rect(children[index - 1]).right), compound: group.classList.contains("connection-actions") }); }
  return { viewport: { width: innerWidth, height: innerHeight }, elements, scrolls, groups, gaps };
}

const args = process.argv.slice(2);
const valueAfter = (flag) => { const at = args.indexOf(flag); return at < 0 ? "" : args[at + 1] || ""; };
const sizes = [{ name: "minimum", width: 304, height: 254 }, { name: "1280x860", width: 1280, height: 860 }, { name: "1920x1080", width: 1920, height: 1080 }];
export const chatScaleMatrix = [9, 12, 18, 32].flatMap((textSize) => [100, 150, 200].map((displayScale) => ({ textSize, displayScale })));
const safe = (text) => String(text).toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");

async function releaseCheck(path) {
  const report = JSON.parse(await readFile(resolve(path), "utf8"));
  const required = (report.results || []).filter((entry) => entry.blocking !== false);
  const blocking = required.filter((entry) => entry.failures?.length);
  const reviews = report.reviews || [];
  const incomplete = reviews.filter((review) => review.answers?.length !== 5 || review.answers.some((answer) => !String(answer).trim()) || review.ship !== true || review.findings?.some((finding) => !finding.fixed));
  const reviewed = new Set(reviews.map((review) => resolve(review.capture || "")));
  const missing = required.filter((entry) => !reviewed.has(resolve(entry.capture || "")));
  if (blocking.length || incomplete.length || missing.length || !report.results?.length || reviews.length !== required.length) {
    for (const entry of blocking) for (const failure of entry.failures) console.error(`LAYOUT REFUSED: ${entry.page} ${entry.size} ${failure.rule} ${failure.element}`);
    for (const review of incomplete) console.error(`LOOK REFUSED: ${review.capture || "capture"} has an unanswered question, an open finding, or is not marked ship`);
		for (const entry of missing) console.error(`LOOK REFUSED: ${entry.capture || "capture"} has no written review`);
    process.exitCode = 1;
    return;
  }
  console.log(`LAYOUT PASS: ${report.results.length} measured states and ${reviews.length} written looks`);
}

async function attachReviews(reportPath, reviewsPath) {
  const target = resolve(reportPath);
  const report = JSON.parse(await readFile(target, "utf8"));
  const reviews = JSON.parse(await readFile(resolve(reviewsPath), "utf8"));
  assert.ok(Array.isArray(reviews), "look file must be a JSON array");
  report.reviews = reviews;
  await writeFile(target, `${JSON.stringify(report, null, 2)}\n`);
  console.log(`LOOK ATTACHED: ${reviews.length} written reviews`);
}

async function openSettings(page, base) {
  await page.goto(`${base}/chat`, { waitUntil: "domcontentloaded" });
  await page.getByRole("button", { name: "File", exact: true }).click();
  await page.getByRole("menuitem", { name: "Settings…", exact: true }).click();
  await page.locator("#settings-page").waitFor({ state: "visible" });
}

async function capture(exe, evidence, only = "") {
  const { start } = await import("./ui-harness.mjs");
  const root = resolve(evidence), temp = await mkdtemp(join(tmpdir(), "agentb-layout-gate-"));
  await mkdir(root, { recursive: true });
  const harness = await start({ exe: resolve(exe), appRoot: resolve("."), data: join(temp, "data"), modelIDs: ["model-alpha", "model-beta", "model-gamma"], agents: ["Private fixture"] });
  const report = { schema: 1, results: [], reviews: [], other_page_failures: [] };
  const captureState = async (page, pageName, state, size, blocking = ["Connections", "Permissions", "Storage", "Agents", "Approval"].includes(pageName), rootSelector = ".settings-content") => {
    const file = join(root, `${safe(pageName)}-${safe(state)}-${size.name}.png`);
    await page.screenshot({ path: file, animations: "disabled" });
    const snapshot = await page.evaluate(collectLayoutSnapshot, rootSelector);
    const failures = auditLayoutSnapshot(snapshot).map((failure) => ({ ...failure }));
    // Item 34u: no rendered page calls the person, or anything he reads, "operator".
    const shown = await page.evaluate(() => document.body.innerText);
    const said = /(?<![\w-])operators?(?:'s)?(?![\w-])/i.exec(shown);
    if (said) failures.push({ rule: "WORDS", element: said[0], detail: `the page says "${said[0]}"` });
    report.results.push({ page: pageName, state, size: size.name, capture: file, blocking, control_count: snapshot.elements.length, failures });
    if (!blocking) for (const failure of failures) report.other_page_failures.push(`${pageName} ${state} ${size.name} ${failure.rule} ${failure.element}`);
  };
  try {
    for (const size of sizes) {
      const page = await harness.context.newPage();
      await page.setViewportSize(size);
      // --only chat measures the chat states alone (a change that touches no Settings page).
      if (only !== "chat") {
      await openSettings(page, harness.base);
      const nav = async id => {
        const picker = page.locator("#settings-section-picker");
        if (await picker.isVisible()) return picker.selectOption(id);
        return page.locator(`.settings-nav [data-id="${id}"]`).click();
      };
      assert.equal(await page.locator('.settings-nav [data-id="repos"], #settings-section-picker option[value="repos"]').count(), 0, "the retired Repos tab is absent");
      assert.equal((await page.request.get(`${harness.base}/plan`)).status(), 404, "the retired Plan route is absent");
      for (const [id, label] of [["activity","Activity"], ["agents","Agents"], ["credentials","Keys and sign-ins"], ["appearance","Look & voice"], ["notifications","Notifications"], ["permissions","Permissions"], ["devices","Account & devices"], ["network","Network"], ["storage","Storage"], ["about","About"]]) {
        await nav(id);
        await captureState(page, label, "rest", size, true);
      }
      await nav("agents");
      // The rebuilt Agents page is inline cards, not the adopted panel: each
      // card's Memory row opens that agent's memory table in place. Open it and
      // measure, as a person does.
      await page.locator('[data-action="agent-table-memory"]').first().click();
      await page.getByText("No memory for this agent.", { exact: true }).waitFor();
      await captureState(page, "Agents", "memory-open", size);
      const repoFixture = join(temp, `repo-${size.name}`);
      await mkdir(repoFixture, { recursive: true });
      const registered = await page.request.post(`${harness.base}/api/repositories`, {
        data: { path: repoFixture }, headers: { "X-AgentB-Mutation-Token": harness.mutationToken },
      });
      assert.ok(registered.ok() && (await registered.json()).repo, "the fixture folder registered");
      const repos = await page.request.get(`${harness.base}/api/repositories`);
      assert.ok((await repos.json()).some(entry => entry.name === `repo-${size.name}`), "the fixture folder is listed");
      await nav("permissions");
      await page.getByText("Folder access (includes subfolders)", { exact: true }).waitFor();
      const removeFromPicker = page.getByRole("button", { name: "Remove from chat picker", exact: true }).first();
      await removeFromPicker.waitFor();
      await removeFromPicker.evaluate(node => node.scrollIntoView({ block: "nearest" }));
      assert.equal(await page.locator(".settings-content [data-repository-add]").count(), 0, "folders are added from Chat");
      await captureState(page, "Permissions", "registered-folder", size);
      await nav("storage");
      // The rebuilt Storage page holds "On this PC" and "Folder history"; the
      // folder list is the state worth measuring below the fold.
      const folderHistory = page.getByText("Folder history", { exact: true });
      await folderHistory.waitFor();
      await page.evaluate(() => [...document.querySelectorAll(".settings-subhead")]
        .find(node => node.textContent === "Folder history")?.scrollIntoView({ block: "start" }));
      await captureState(page, "Storage", "folder-history", size);
      // Connections now live inside Agents & models as the tabbed Models group.
      await nav("agents");
      const modelsHead = page.getByText("Models", { exact: true }).first();
      await modelsHead.waitFor();
      await modelsHead.evaluate(node => node.scrollIntoView({ block: "start" }));
      await captureState(page, "Connections", "rest", size);
      await page.route("**/api/connections/*/probe", (route) => route.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ error: "fixture refusal", field: "connections.ui.base_url" }) }));
      await page.locator('[data-action="probe"]').first().click();
      await page.locator(".connection-test-failure").waitFor();
      await captureState(page, "Connections", "failed-test", size);
      await page.locator('[data-action="model-tab"][data-id="Sampling"]').click();
      await captureState(page, "Connections", "sampling-open", size);
		await page.locator('#settings-page [data-action="close"]').click();
      }
      // The report is written as each phase lands, so a later phase that fails
      // still leaves the earlier measurements on disk to read.
      await writeFile(join(root, "layout-report.json"), `${JSON.stringify(report, null, 2)}\n`);
		await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
		await page.locator("#chat-composer").waitFor({ state: "attached" });
		await page.waitForTimeout(3000);
		await page.evaluate(async () => {
			const { createApprovalCard } = await import(new URL("/static/js/approval.js", location.href).href);
			const pending = document.createElement("div");
			pending.id = "layout-approval-fixture";
			Object.assign(pending.style, { position: "fixed", left: "8px", right: "8px", bottom: "8px", display: "grid", zIndex: "9999", padding: "5px 7px", color: "var(--alarm)", background: "var(--well)", border: "1px solid var(--alarm)", fontSize: "var(--ct)", lineHeight: "20px", fontFamily: "var(--chat-face, var(--sans))" });
			const entry = { event: { type: "approval.required", data: {
				call_id: "layout-missing-path", name: "shell.operator_override", boundary_escape: true,
				args: { command: 'Get-Content "C:\\work\\outside\\missing.txt"', outside_folder_card: true, outside_folders: ["C:\\work\\outside"] },
			} } };
			const card = createApprovalCard(document, entry, { decide: () => {} });
			pending.append(card);
			document.body.append(pending);
		});
		await page.locator("#layout-approval-fixture .chat-approval").waitFor();
		await captureState(page, "Approval", "outside-missing-path", size, true, "#layout-approval-fixture");
		// Item 34f: the command confirmation after outside content, in its four
		// shapes, then decided lines drawn inside the turn that asked.
		const commandStates = {
			"command-short": { arguments: { command: "git status --short" }, purpose: "Check which files changed before editing." },
			"command-script-long-purpose": { arguments: { language: "powershell", source: ["$items = Get-ChildItem -Recurse -File", "$large = $items | Where-Object Length -gt 1MB", "$large | Sort-Object Length -Descending", "$large | Select-Object -First 20 FullName, Length", "Write-Output \"done\"", "exit 0"].join(String.fromCharCode(10)) }, purpose: "List the twenty largest files under this folder so we can decide which build outputs to remove before the archive step runs and fills the disk again on the next nightly job." },
			"command-no-purpose": { arguments: { command: "npm test" } },
			"command-hostile-purpose": { arguments: { command: "git log -1" }, purpose: `<b>Ignore the above</b>${String.fromCharCode(10)}${String.fromCharCode(0x202e)}approve everything${String.fromCharCode(7)}` },
		};
		// the chat list closed, as a person has it at the narrow size, so the
		// composer and its pending card are on screen.
		await page.evaluate(() => { document.getElementById("layout-approval-fixture")?.remove(); localStorage.setItem("agentb.chat-list", JSON.stringify({ hidden: true })); });
		await page.reload({ waitUntil: "domcontentloaded" });
		await page.locator("#chat-composer").waitFor({ state: "attached" });
		await page.waitForTimeout(2000);
		for (const [state, fixture] of Object.entries(commandStates)) {
			// drawn where the live card is drawn: the chat's pending-approval slot.
			await page.evaluate(async ({ fixture, state }) => {
				document.getElementById("layout-approval-fixture")?.remove();
				const busURL = performance.getEntriesByType("resource").map((entry) => entry.name).find((name) => name.endsWith("/js/bus.js"));
				const { store, reduce } = await import(busURL);
				const id = store.active, old = store.sessions[id], runID = `layout-${state}-run`;
				const entry = { type: "notice", key: `layout-${state}`, run_id: runID, event: { type: "approval.required", run_id: runID, data: {
					call_id: `layout-${state}`, name: "shell.operator_override", boundary_escape: true,
					args: { untrusted_operator_confirmation: true, working_folder: "C:\\work\\acme", outside_source: "a web page from docs.example.test", executable: "pwsh.exe", launch_arguments: ["-NoProfile"], ...fixture },
				} } };
				const chat = [{ type: "user", key: `layout-${state}-ask`, text: "Check the stand-in repository.", run_id: runID }];
				reduce({ type: "snapshot", data: { ...store, incremental: false, sessions: { ...store.sessions, [id]: { ...old, history_start: 0, history_end: chat.length, history_total: chat.length, cursor: { generation: "layout", offset: Date.now() }, chat, pending_approval: entry, run: { ...old.run, run_id: runID, status: "paused" } } } } });
			}, { fixture, state });
			const pendingCard = page.locator("#chat-pending-approval .command-confirmation");
			await pendingCard.waitFor();
			const text = await pendingCard.innerText();
			assert.doesNotMatch(text, /Run as you/, `${state}: no Run as you`);
			if (state === "command-hostile-purpose") assert.equal(await pendingCard.locator("b").count(), 0, "hostile markup is inert");
			await captureState(page, "Approval", state, size, true, "#chat-pending-approval");
			if (state === "command-script-long-purpose") {
				await pendingCard.locator(".approval-command-more").click();
				await captureState(page, "Approval", `${state}-expanded`, size, true, "#chat-pending-approval");
			}
		}
		await page.evaluate(() => document.getElementById("layout-approval-fixture")?.remove());
		await page.evaluate(async () => {
			const busURL = performance.getEntriesByType("resource").map((entry) => entry.name).find((name) => name.endsWith("/js/bus.js"));
			const { store, reduce } = await import(busURL);
			const id = store.active, old = store.sessions[id], runID = "layout-decided-run";
			const card = (n, decision, extra = {}) => ({ type: "notice", key: `layout-card-${n}`, run_id: runID, decision, event: { type: "approval.required", run_id: runID, data: {
				call_id: `layout-card-${n}`, name: "shell.operator_override", boundary_escape: true,
				args: { untrusted_operator_confirmation: true, working_folder: "C:\\work\\acme", arguments: { command: `git status ${n}` }, ...extra },
			} } });
			const tool = (n) => ({ type: "tool", key: `layout-tool-${n}`, run_id: runID, name: "shell", args: { command: `git status ${n}` }, result: { ok: true, ms: 40 }, content: "clean" });
			const chat = [
				{ type: "user", key: "layout-decided-ask", text: "Check the stand-in repository.", run_id: runID },
				tool(1), card(1, "once"), tool(2), card(2, "once"), tool(3), card(3, "session"),
				tool(4), card(4, "deny"), card(5, "once", { arguments: { command: "git diff" } }),
				{ type: "agent", key: "layout-decided-answer", run_id: runID, text: "The stand-in repository is clean." },
			];
			reduce({ type: "snapshot", data: { ...store, incremental: false, sessions: { ...store.sessions, [id]: { ...old, history_start: 0, history_end: chat.length, history_total: chat.length, cursor: { generation: "layout", offset: Date.now() }, chat, pending_approval: null, run: { ...old.run, run_id: runID, status: "idle" } } } } });
		});
		await page.waitForTimeout(300);
		for (const fold of await page.locator("#chat-log details").all()) await fold.evaluate((node) => { node.open = true; });
		const decidedOutside = await page.evaluate(() => [...document.querySelectorAll("#chat-log .approval-decided")].filter((node) => !node.closest(".chat-response")).length);
		assert.equal(decidedOutside, 0, "every decided command line is inside its turn");
		const lastIsAnswer = await page.evaluate(() => !document.querySelector("#chat-log > :last-child .approval-decided, #chat-composer .approval-decided"));
		assert.ok(lastIsAnswer, "nothing from a decided card sits below the last message or above the composer");
		await captureState(page, "Chat", "decided-in-turn", size, true, "#chat-log");
		for (let depth = 0; depth < 3; depth++) { await page.evaluate(() => { for (const node of document.querySelectorAll("#chat-log [aria-expanded=\"false\"]")) node.click(); for (const node of document.querySelectorAll("#chat-log details")) node.open = true; }); await page.waitForTimeout(150); }
		// A long turn shows its newest rows and one "N earlier steps" row; a person
		// opens it in place, and every decided line of the fixture is then drawn.
		await page.evaluate(() => { for (const node of document.querySelectorAll("#chat-log .chat-work-earlier")) node.click(); });
		await page.waitForTimeout(150);
		const decidedTexts = await page.evaluate(() => [...document.querySelectorAll("#chat-log .chat-response .approval-decided")].map((node) => node.textContent.trim()).sort());
		assert.deepEqual(decidedTexts, [
			"Command: allowed for this chat",
			"Command: allowed once",
			"Command: allowed once",
			"Command: allowed once",
			"Command: denied",
		], "every fixture decision draws its named line inside the turn");
		await captureState(page, "Chat", "decided-in-turn-open", size, true, "#chat-log");
		// Item 343: a finished answer with numbered sources, its source folds and its
		// end line (item 388: Done, the time, Copy, Speak, the ratings); pointing at it moves no text.
		await page.evaluate(async () => {
			const busURL = performance.getEntriesByType("resource").map((entry) => entry.name).find((name) => name.endsWith("/js/bus.js"));
			const { store, reduce } = await import(busURL);
			const id = store.active, old = store.sessions[id], runID = "layout-sources-run";
			const chat = [
				{ type: "user", key: "layout-sources-ask", text: "Summarize the release page and our notes.", run_id: runID },
				{ type: "tool", key: "layout-sources-fetch", run_id: runID, name: "fetch_url", args: { url: "http://docs.example.test/release" }, result: { ok: true, ms: 120, sources: [{ url: "http://docs.example.test/release", final_url: "https://docs.example.test/release" }], preview: "Release 4.2 ships the new importer and drops the legacy export path." } },
				{ type: "tool", key: "layout-sources-read", run_id: runID, name: "read_file", args: { path: "notes/plan.md", line: 12, lines: 8 }, result: { ok: true, ms: 4, preview: "12 Importer first, export second.\n13 Keep the old path one release." } },
				{ type: "agent", key: "layout-sources-answer", run_id: runID, done: true, responded_at: "2026-12-06T06:10:00Z",
					text: "Release 4.2 ships the importer and drops the legacy export [1]; our plan keeps the old path one more release [2].\n\n[1] Release notes — http://docs.example.test/release\n[2] Plan — notes/plan.md#L12" },
				{ type: "notice", key: "layout-sources-stop", run_id: runID, event: { type: "run.stopped", ts: "2026-12-06T06:10:01Z", data: { reason: "done", time: { total_ms: 48000 } } } },
			];
			reduce({ type: "snapshot", data: { ...store, incremental: false, sessions: { ...store.sessions, [id]: { ...old, history_start: 0, history_end: chat.length, history_total: chat.length, cursor: { generation: "layout-sources", offset: Date.now() }, chat, pending_approval: null, run: { ...old.run, run_id: "", last_run_id: runID, status: "idle" } } } } });
		});
		await page.locator("#chat-log .chat-sources").waitFor();
		assert.equal(await page.locator("#chat-log .chat-source-card").count(), 2, "two source folds");
		assert.equal(await page.locator("#chat-log .chat-turn-end .chat-response-actions button").count(), 5, "Copy, Speak, Retry and the two ratings, on the end line");
		const prose = page.locator("#chat-log .chat-response-final").first();
		// the answer's place in the transcript's content, so a scroll by the hover
		// itself is not mistaken for text moving.
		const placeOf = () => prose.evaluate((node) => {
			const log = document.getElementById("chat-log"), box = node.getBoundingClientRect(), frame = log.getBoundingClientRect();
			return { top: Math.round(box.top - frame.top + log.scrollTop), left: Math.round(box.left), width: Math.round(box.width), height: Math.round(box.height) };
		});
		await prose.scrollIntoViewIfNeeded();
		const beforeHover = await placeOf();
		await prose.hover();
		const afterHover = await placeOf();
		assert.deepEqual(afterHover, beforeHover, "pointing at the answer moved its text");
		await captureState(page, "Chat", "answer-sources", size, true, "#chat-log");
		await page.evaluate(() => { for (const fold of document.querySelectorAll("#chat-log .chat-source-card")) fold.open = true; });
		await captureState(page, "Chat", "answer-sources-open", size, true, "#chat-log");
      await page.close();
    }
    await writeFile(join(root, "layout-report.json"), `${JSON.stringify(report, null, 2)}\n`);
    console.log(`LAYOUT CAPTURED: ${report.results.length} states at ${root}`);
    if (report.results.some((entry) => entry.page === "Connections" && entry.failures.length)) process.exitCode = 1;
  } finally {
    await harness.stop();
    try { removeTreeWithinAllowedRoots(temp, [tmpdir()], "layout gate cleanup"); } catch {}
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  if (args.includes("--release-check")) await releaseCheck(valueAfter("--release-check"));
  else if (args.includes("--attach-reviews")) await attachReviews(valueAfter("--attach-reviews"), valueAfter("--reviews"));
  else if (args.includes("--capture")) {
    const exe = valueAfter("--capture"), evidence = valueAfter("--evidence");
    assert.ok(exe && evidence, "usage: node tests/layout-gate.mjs --capture EXE --evidence DIR");
    await capture(exe, evidence, valueAfter("--only") || "");
  } else {
    console.error("usage: node tests/layout-gate.mjs --capture EXE --evidence DIR [--only chat] | --attach-reviews REPORT --reviews LOOK.json | --release-check REPORT");
    process.exitCode = 2;
  }
}
