import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { createServer } from "node:http";
import { mkdir, readFile, readdir, rename, stat, writeFile } from "node:fs/promises";
import { basename, join } from "node:path";
import { chromium } from "playwright";
import { captureWithMasks } from "./screenshot-masks.mjs";
import { decodePNG } from "./png.mjs";
import { compareMasked } from "./screenshot-gate.mjs";
import { rebuildRequests } from "./jsonl-extract.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "./layout-gate.mjs";
import { bindTestProcesses, windowsTestBrowserArgs } from "../tools/test-process-job.mjs";

await bindTestProcesses();

const args = Object.fromEntries(Array.from({ length: Math.floor(process.argv.slice(2).length / 2) }, (_, index) => {
  const offset = index * 2 + 2;
  return [process.argv[offset].replace(/^--/, ""), process.argv[offset + 1]];
}));
for (const key of ["app", "data", "workspace", "evidence"]) assert.ok(args[key], `missing --${key}`);
const realModel = !!args["real-model-url"];
const journeyName = args.journey || "";
const cronOnly = args["cron-only"] === "true" || journeyName === "scheduled-work";
const skillOnly = args["2u9-only"] === "true" || journeyName === "skills";
const chatManagementOnly = args["w6-only"] === "true" || journeyName === "chat-management";
// The release gate runs headless (item 2el): a locked or unattended desktop
// cannot deliver real input to a visible window, and nothing here measures
// paint. --headless false is for looking at a run, never the release path.
const headless = args.headless !== "false";
const startedAt = Date.now();
const scenarios = [];
const children = [];
let browser;
let edgeContext;
let page;
let shellFlipEvidence;
let composerFamilyEvidence;
let shellStyleBoundaryEvidence;
let app;
let model;
let modelPort;
let releaseQueue = null;
let releaseBusy = null;
let releaseProse = null;
let replacementSkillSource = "";
let invalidSkillSource = "";
let operatorSkillDraftSource = "";
let slowAccountingArmed = false;
const slowAccountingTrace = [];
const notificationPosts = [];
const repositoryPromptCopies = [];
let ownedScheduleStarts = 0;
const ownedScheduleName = "Fixture scheduled report";
const ownedScheduleReport = "FIXTURE SCHEDULE REPORT COMPLETE";
const ownedScheduleDraft = "UNPUBLISHED FIXTURE DRAFT";
let watchPrice = 950;
let watchPhrase = "waiting";
let priceAlerted = false;
let ledgerDailyCase = "due";
let ledgerDailyRuns = 0;
let ledgerMailRuns = 0;
const ledgerMailRows = [
	{ item: "Fixture oats", qty: 1, unit: "bag", price: 6, store: "Fixture Pantry", bought: "2026-11-02", category: "food", use_by: "2027-11-02", source: "mail", message_id: "mail-order" },
	{ item: "Fixture beans", qty: 2, unit: "can", price: 4, store: "Fixture Pantry", bought: "2026-11-02", category: "food", use_by: "2027-11-02", source: "mail", message_id: "mail-order" },
	{ item: "Fixture soap", qty: 1, unit: "bottle", price: 5, store: "Fixture Pantry", bought: "2026-11-02", category: "household", use_by: null, source: "mail", message_id: "mail-order" },
	{ item: "Fixture towels", qty: 2, unit: "roll", price: 7, store: "Fixture Pantry", bought: "2026-11-02", category: "household", use_by: null, source: "mail", message_id: "mail-order" },
	{ item: "Fixture tea", qty: 1, unit: "box", price: 8, store: "Fixture Pantry", bought: "2026-11-02", category: "food", use_by: "2027-11-02", source: "mail", message_id: "mail-order" },
];
const ledgerGroceryRows = [
	{ item: "Fixture milk", qty: 1, unit: "carton", price: 4, store: "Fixture Market", bought: "2026-11-01", category: "food", use_by: "2026-11-08", source: "paste" },
	{ item: "Fixture chicken", qty: 1, unit: "pack", price: 9, store: "Fixture Market", bought: "2026-11-01", category: "food", use_by: "2026-11-04", source: "paste" },
	{ item: "Fixture apples", qty: 6, unit: "each", price: 6, store: "Fixture Market", bought: "2026-11-01", category: "food", use_by: "2026-11-10", source: "paste" },
	{ item: "Fixture peas", qty: 1, unit: "bag", price: 3, store: "Fixture Market", bought: "2026-11-01", category: "food", use_by: "2027-01-30", source: "paste" },
	{ item: "Fixture sauce", qty: 1, unit: "jar", price: 5, store: "Fixture Market", bought: "2026-11-01", category: "food", use_by: "2026-12-01", source: "paste" },
	{ item: "Fixture rice", qty: 1, unit: "bag", price: 8, store: "Fixture Market", bought: "2026-11-01", category: "food", use_by: "2027-11-01", source: "paste" },
	{ item: "Fixture tofu", qty: 1, unit: "pack", price: 4, store: "Fixture Market", bought: "2026-11-01", category: "food", use_by: null, source: "paste" },
	{ item: "Fixture bread", qty: 1, unit: "loaf", price: 4, store: "Fixture Market", bought: "2026-11-01", category: "food", use_by: "2026-11-06", source: "paste" },
];
const ledgerHardwareRows = [
	{ item: "Fixture screws", qty: 1, unit: "box", price: 7, store: "Fixture Hardware", bought: "2026-11-02", category: "household", use_by: null, source: "paste" },
	{ item: "Fixture brush", qty: 2, unit: "each", price: 12, store: "Fixture Hardware", bought: "2026-11-02", category: "household", use_by: null, source: "paste" },
	{ item: "Fixture bracket", qty: 1, unit: "each", price: 6, store: "Fixture Hardware", bought: "2026-11-02", category: "other", use_by: null, source: "paste" },
];
const ledgerJSONL = (rows) => `${rows.map((row) => JSON.stringify(row)).join("\n")}\n`;
const csvCell = (value) => `"${String(value ?? "").replaceAll('"', '""')}"`;
const ledgerCSVRows = (rows) => rows.map((row) => [row.item, row.qty, row.unit, row.price, row.store, row.bought, row.category, row.use_by, ""].map(csvCell).join(",")).join("\n");
const gmailBody = (value) => Buffer.from(value).toString("base64url");
const terminateChildren = () => {
  try { model?.closeAllConnections?.(); } catch {}
  for (const child of [...children].reverse()) { try { child.kill(); } catch {} }
};
process.on("exit", terminateChildren);

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const waitForChildExit = (child, timeout = 5000) => child?.exitCode !== null
  ? Promise.resolve()
  : Promise.race([new Promise((resolve) => child.once("exit", resolve)), sleep(timeout)]);
const record = (name) => { scenarios.push(name); process.stdout.write(`PASS ${name}\n`); };
const finishJourney = async (name, sessionID) => {
  await writeFile(join(args.evidence, "result.json"), JSON.stringify({ journey: name, scenarios, duration_ms: Date.now() - startedAt, session_id: sessionID }, null, 2));
  process.stdout.write(`JOURNEY PASS ${name} ${Date.now() - startedAt} ms\n`);
  await edgeContext.close(); terminateChildren(); await Promise.all(children.map((child) => waitForChildExit(child))); await stopFake();
  process.exit(0);
};
const freePort = async () => {
  for (;;) {
    const probe = createServer();
    await new Promise((resolve) => probe.listen(0, "127.0.0.1", resolve));
    const port = probe.address().port;
    await new Promise((resolve) => probe.close(resolve));
    if (port !== 8790) return port;
  }
};
const stream = (response, delta, finish = "stop") => {
  response.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" });
  response.end(`data: ${JSON.stringify({ choices: [{ delta, finish_reason: finish }], usage: { prompt_tokens: response.agentbPromptTokens || 120, completion_tokens: 12, prompt_tokens_details: { cached_tokens: 80 } } })}\n\ndata: [DONE]\n\n`);
};
const latestUser = (body) => [...(body.messages || [])].reverse().find((message) => message.role === "user")?.content || "";
const hasToolAfterLatestUser = (body) => {
  const messages = body.messages || [];
  const index = messages.findLastIndex((message) => message.role === "user");
  return messages.slice(index + 1).some((message) => message.role === "tool");
};
const toolCountAfterLatestUser = (body) => {
  const messages = body.messages || [];
  const index = messages.findLastIndex((message) => message.role === "user");
  return messages.slice(index + 1).filter((message) => message.role === "tool").length;
};
const fakeHandler = async (request, response) => {
	const requestURL = new URL(request.url, `http://${request.headers.host}`);
	if (requestURL.pathname === "/gmail/v1/users/me/messages") {
		response.setHeader("Content-Type", "application/json");
		return void response.end(JSON.stringify({ messages: [{ id: "mail-order" }, { id: "mail-bill" }, { id: "mail-other" }] }));
	}
	if (requestURL.pathname.startsWith("/gmail/v1/users/me/messages/")) {
		const id = requestURL.pathname.split("/").at(-1);
		const bodies = {
			"mail-order": "Order confirmation\nFixture Pantry\n2026-11-02\nFixture oats 1 bag 6\nFixture beans 2 can 4\nFixture soap 1 bottle 5\nFixture towels 2 roll 7\nFixture tea 1 box 8",
			"mail-bill": "Payment due\nFixture utility\nAmount 42\nDue 2026-11-15",
			"mail-other": "Fixture neighborhood bulletin\nMeeting next week",
		};
		response.setHeader("Content-Type", "application/json");
		return void response.end(JSON.stringify({ id, payload: { mimeType: "text/plain", body: { data: gmailBody(bodies[id] || "") } } }));
	}
	if (request.url === "/watch-price") return void response.end(`<main><h1>Fixture chair</h1><div itemprop="offers"><meta itemprop="priceCurrency" content="USD"><span itemprop="price">${watchPrice}</span></div></main>`);
	if (request.url === "/watch-page") return void response.end(`<main><h1>Fixture release</h1><p>Status: ${watchPhrase}</p></main>`);
	if (request.url === "/watch-no-price") return void response.end("<main><h1>Fixture chair</h1><p>Contact us</p></main>");
	if (request.url === "/agentb-notification") {
		let raw = "";
		for await (const chunk of request) raw += chunk;
		notificationPosts.push(JSON.parse(raw));
		response.statusCode = 204;
		return void response.end();
	}
	if (request.url === "/agentb-release/latest") {
		const base = `http://${request.headers.host}`;
		response.setHeader("Content-Type", "application/json");
		return void response.end(JSON.stringify({ tag_name: "v9.9.9", body: "Fixture distribution release\nLocal only.", draft: false, prerelease: false, assets: [
			{ name: "release.json", browser_download_url: `${base}/agentb-release/release.json` },
			{ name: "Agent_b-setup.exe", browser_download_url: `${base}/agentb-release/Agent_b-setup.exe` },
		] }));
	}
  if (request.url === "/arm-slow-accounting") {
    slowAccountingArmed = true;
    slowAccountingTrace.push({ action: "armed", at: Date.now() });
    return void response.end(JSON.stringify({ armed: true }));
  }
  if (request.url === "/props") return void response.end(JSON.stringify({ connection: "agentb-fake", n_ctx: 32768 }));
  if (request.url === "/v1/models") return void response.end(JSON.stringify({ data: [{ id: "agentb-fake" }] }));
  let raw = "";
  for await (const chunk of request) raw += chunk;
  const body = raw ? JSON.parse(raw) : {};
  response.agentbPromptTokens = Math.max(1, Math.ceil(JSON.stringify(body.messages || []).length / 4));
  // User submission tokenizes before the supervised run starts. Delay the
  // run's template request instead so the connected-accounting fallback and
  // model.busy event are exercised on every trial, independent of token-cost caches.
  if (slowAccountingArmed && request.url === "/apply-template" && (body.messages || []).some((message) => JSON.stringify(message.content || "").includes("acceptance: slow accounting"))) {
    slowAccountingArmed = false;
    slowAccountingTrace.push({ action: "delayed", url: request.url, at: Date.now() });
    await sleep(4000);
  }
  if (request.url === "/tokenize") {
    const content = String(body.content || body.prompt || "");
    return void response.end(JSON.stringify({ tokens: Array.from({ length: Math.max(1, Math.ceil(content.length / 4)) }, (_, i) => i) }));
  }
  if (request.url === "/apply-template") {
    if (JSON.stringify(body.messages || []).includes('"image_url"')) {
      response.statusCode = 400;
      return void response.end("image input is not supported by the acceptance connection");
    }
    let historyStarted = false;
    const invalid = (body.messages || []).findIndex((message, index) => {
      const system = ["system", "developer"].includes(message.role);
      const rejected = index > 0 && system && historyStarted;
      if (!system) historyStarted = true;
      return rejected;
    });
    if (invalid >= 0) {
      response.statusCode = 500;
      return void response.end("System message must be at the beginning.");
    }
    return void response.end(JSON.stringify({ prompt: JSON.stringify(body.messages || []) }));
  }
  if (request.url !== "/v1/chat/completions") { response.statusCode = 404; return void response.end(); }
  const user = latestUser(body);
  if (user.includes("Summarize the work so far") || user.includes("Write one short hand-off for a fresh context") || user.includes("Write a compact hand-off using exactly these headings")) {
    const slowAccounting = (body.messages || []).some((message) => String(message.content || "").includes("acceptance: slow accounting"));
    response.setHeader("Content-Type", "application/json");
    const content = slowAccounting && user.includes("Summarize the work so far")
      ? "acceptance: slow accounting completed read; answer the pending request now."
      : "DONE: Earlier acceptance steps completed.\nNEXT: Continue the current acceptance task.\nFILES CHANGED: none.\nOPEN QUESTIONS: none.";
    return void response.end(JSON.stringify({ choices: [{ message: { content }, finish_reason: "stop" }], usage: { prompt_tokens: 300, completion_tokens: 18, prompt_tokens_details: { cached_tokens: 200 } } }));
  }
	if (!body.stream && user === "Reply OK.") {
		response.setHeader("Content-Type", "application/json");
		return void response.end(JSON.stringify({ choices: [{ message: { content: "OK" }, finish_reason: "stop" }], usage: { prompt_tokens: response.agentbPromptTokens, completion_tokens: 1 } }));
	}
	if (user === "acceptance: repository history") return stream(response, { content: "REPOSITORY HISTORY FIXTURE" });
	if (user === "acceptance: repository instructions") {
		const copies = (body.messages || []).reduce((sum, message) => sum + String(message.content).split("Use the fixture convention.").length - 1, 0);
		repositoryPromptCopies.push(copies);
		return stream(response, { content: "Acceptance response." });
	}
	if (user === "acceptance: create owned schedule") {
		if (hasToolAfterLatestUser(body)) return stream(response, { content: "FIXTURE SCHEDULE CREATED" });
		return stream(response, { tool_calls: [{ index: 0, id: "fixture-schedule-create", type: "function", function: { name: "cronjob", arguments: JSON.stringify({ action: "create", schedule: "in 1h", name: ownedScheduleName, prompt: "acceptance: run owned schedule\n\n- Read the report\n- Check the totals\n\n`report.txt`" }) } }] }, "tool_calls");
	}
	if (user.includes("acceptance: run owned schedule")) {
		if (hasToolAfterLatestUser(body)) return stream(response, { content: ownedScheduleReport });
		ownedScheduleStarts++;
		return stream(response, { content: ownedScheduleDraft, tool_calls: [{ index: 0, id: "fixture-schedule-read", type: "function", function: { name: "list_dir", arguments: JSON.stringify({ path: "." }) } }] }, "tool_calls");
	}
	if (user.includes("acceptance: create real-clock cron jobs")) {
		const count = toolCountAfterLatestUser(body);
		if (count === 0) return stream(response, { tool_calls: [{ index: 0, id: "cron-loud-create", type: "function", function: { name: "cronjob", arguments: JSON.stringify({ action: "create", schedule: "in 1m", name: "Real clock loud", prompt: "acceptance: cron loud" }) } }] }, "tool_calls");
		if (count === 1) return stream(response, { tool_calls: [{ index: 0, id: "cron-silent-create", type: "function", function: { name: "cronjob", arguments: JSON.stringify({ action: "create", schedule: "in 1m", name: "Real clock silent", prompt: "acceptance: cron silent" }) } }] }, "tool_calls");
		return stream(response, { content: "REAL CLOCK JOBS CREATED" });
	}
	if (user.includes("acceptance: cron loud")) return stream(response, { content: "REAL CLOCK LOUD ANSWER" });
	if (user.includes("acceptance: cron silent")) {
		if (hasToolAfterLatestUser(body)) return stream(response, { content: "[SILENT]" });
		return stream(response, { tool_calls: [{ index: 0, id: "quiet-clock", type: "function", function: { name: "schedule_state", arguments: JSON.stringify({action:"nothing_to_report"}) } }] }, "tool_calls");
	}
	const joined = (body.messages || []).map((message) => String(message.content || "")).join("\n");
	const indexedSkill = name => joined.split("\n").map(line => line.split(" | ")[0]).find(path => path.startsWith("skill:/") && path.endsWith("/" + name + "/SKILL.md"));
	// Item 37y: a scheduled run carries its skill's own folder as "STATE FOLDER: <state>/<skill>"
	// rather than the chat's skills index line.
	const stateRoot = /STATE=([^\n]+)/.exec(joined)?.[1] ?? /STATE FOLDER: ([^\n]+)\/[^/\n]+\n/.exec(joined)?.[1];
	const watchCall = (id, name, args) => stream(response, { tool_calls: [{ index: 0, id, type: "function", function: { name, arguments: JSON.stringify(args) } }] }, "tool_calls");
	// the shipped skills say through the state tool that a check found nothing
	const nothingNew = () => (body.messages || []).some(message => (message.tool_calls || []).some(call => call.id === "nothing-new"))
		? stream(response, { content: "NOTHING NEW" }) : watchCall("nothing-new", "schedule_state", { action: "nothing_to_report" });
	if (user.includes("acceptance: ledger grocery")) {
		const count = toolCountAfterLatestUser(body), folder = `${stateRoot}/ledger`, grocery = ledgerJSONL(ledgerGroceryRows);
		if (count === 0) return watchCall("ledger-skill", "read_file", { path: indexedSkill("ledger") });
		if (count === 1) return watchCall("ledger-jsonl", "write_file", { path: `${folder}/ledger.jsonl`, content: grocery });
		if (count === 2) return watchCall("ledger-items", "write_file", { path: `${folder}/items.json`, content: JSON.stringify({ "Fixture tofu": { category: "food" } }) });
		if (count === 3) return watchCall("ledger-asked", "write_file", { path: `${folder}/asked.json`, content: "{}" });
		if (count === 4) return watchCall("ledger-bills", "write_file", { path: `${folder}/bills.json`, content: "{}" });
		if (count === 5) return watchCall("ledger-csv", "write_file", { path: `${folder}/ledger.csv`, content: `item,qty,unit,price,store,bought,category,use_by,status\n${ledgerCSVRows(ledgerGroceryRows)}\n` });
		if (count === 6) return watchCall("ledger-job", "cronjob", { action: "create", name: "ledger daily", schedule: "every day at 8am", skills: ["ledger"], prompt: "Ledger daily check." });
		return stream(response, { content: `filed 8 items from Fixture Market on 2026-11-01, 43; first to go: Fixture chicken on 2026-11-04; CSV: ${folder}/ledger.csv` });
	}
	if (user.includes("acceptance: ledger hardware")) {
		const count = toolCountAfterLatestUser(body), folder = `${stateRoot}/ledger`, last = ledgerGroceryRows.at(-1), additions = ledgerJSONL(ledgerHardwareRows);
		if (count === 0) return watchCall("ledger-read", "read_file", { path: `${folder}/ledger.jsonl` });
		if (count === 1) return watchCall("ledger-append", "edit_file", { path: `${folder}/ledger.jsonl`, old_string: `${JSON.stringify(last)}\n`, new_string: `${JSON.stringify(last)}\n${additions}` });
		if (count === 2) return watchCall("ledger-csv-append", "edit_file", { path: `${folder}/ledger.csv`, old_string: `${ledgerCSVRows([last])}\n`, new_string: `${ledgerCSVRows([last])}\n${ledgerCSVRows(ledgerHardwareRows)}\n` });
		return stream(response, { content: "filed 3 items from Fixture Hardware on 2026-11-02, 25" });
	}
	if (user.includes("Ledger daily check.")) {
		const count = toolCountAfterLatestUser(body), folder = `${stateRoot}/ledger`;
		if (count === 0) { ledgerDailyRuns++; return watchCall("ledger-daily-read", "read_file", { path: `${folder}/${ledgerDailyCase === "gone" ? "ledger.csv" : "ledger.jsonl"}` }); }
		if (ledgerDailyCase === "due" && ledgerDailyRuns === 1 && count === 1) return watchCall("ledger-question-date", "write_file", { path: `${folder}/asked.json`, content: JSON.stringify({ "Fixture tofu|shelf life": "2026-11-02" }) });
		if (ledgerDailyCase === "gone" && count === 1) return watchCall("ledger-mark-gone", "write_file", { path: `${folder}/ledger.csv`, content: "item,qty,unit,price,store,bought,category,use_by,status\nFixture expired,1,each,2,Fixture Market,2026-10-20,food,2026-10-25,gone\n" });
		if (ledgerDailyCase === "silent" || ledgerDailyCase === "gone") return nothingNew();
		const question = ledgerDailyRuns === 1 ? "\nstill have the Fixture tofu? yes/no" : "";
		return stream(response, { content: `ledger: 1 expiring, 1 untouched, 1 bills due\nFixture chicken — 2026-11-04\nFixture rice — untouched\nFixture rent due 2026-11-04${question}` });
	}
	if (user.includes("acceptance: ledger mail")) {
		const count = toolCountAfterLatestUser(body), folder = `${stateRoot}/ledger`, last = ledgerGroceryRows.at(-1);
		if (count === 0) { ledgerMailRuns++; return watchCall("ledger-mail-skill", "read_file", { path: indexedSkill("ledger") }); }
		if (count === 1) return watchCall("ledger-mail-list", "call_service", { service: "gmail", method: "GET", path: "gmail/v1/users/me/messages", query: { q: 'newer_than:2d (receipt OR "order confirmation" OR invoice OR "your order" OR statement OR "payment due")' } });
		if (count >= 2 && count <= 4) return watchCall(`ledger-mail-get-${count}`, "call_service", { service: "gmail", method: "GET", path: `gmail/v1/users/me/messages/${["mail-order", "mail-bill", "mail-other"][count - 2]}`, query: { format: "full" } });
		if (count === 5) return watchCall("ledger-mail-existing", "read_file", { path: `${folder}/ledger.jsonl` });
		if (count === 6) return watchCall("ledger-mail-existing-csv", "read_file", { path: `${folder}/ledger.csv` });
		if (ledgerMailRuns > 1) return stream(response, { content: "Nothing new in the mail." });
		if (count === 7) return watchCall("ledger-mail-append", "edit_file", { path: `${folder}/ledger.jsonl`, old_string: `${JSON.stringify(last)}\n`, new_string: `${JSON.stringify(last)}\n${ledgerJSONL(ledgerMailRows)}` });
		if (count === 8) return watchCall("ledger-mail-csv", "edit_file", { path: `${folder}/ledger.csv`, old_string: `${ledgerCSVRows([last])}\n`, new_string: `${ledgerCSVRows([last])}\n${ledgerCSVRows(ledgerMailRows)}\n` });
		if (count === 9) return watchCall("ledger-mail-bill", "write_file", { path: `${folder}/bills.json`, content: JSON.stringify({ "Fixture utility": { amount: 42, due_day: 15, notes: "mail:mail-bill" } }) });
		return stream(response, { content: "ledger: filed 5 from mail\nledger: 1 expiring, 1 untouched, 1 bills due\nFixture utility due 2026-11-15" });
	}
	if (user.includes("acceptance: ledger no gmail")) return stream(response, { content: "ledger: 1 expiring, 1 untouched, 1 bills due\nFixture chicken — 2026-11-04" });
	if (user.includes("acceptance: ledger meals")) return stream(response, { content: "Fixture rice + Fixture chicken + Fixture sauce + Fixture peas" });
	if (user.includes("acceptance: ledger price")) return stream(response, { content: "Fixture milk — 2026-11-01: 4 (change +1)\n2026-10-01: 3" });
	if (user.includes("acceptance: ledger spend")) return stream(response, { content: "Fixture Hardware total: 25\nFixture brush 12\nFixture screws 7\nFixture bracket 6" });
	if (user.includes("acceptance: ledger have")) return stream(response, { content: "food: Fixture rice, Fixture chicken, Fixture sauce, Fixture peas\nhousehold: Fixture screws, Fixture brush\nother: Fixture bracket" });
	if (user.includes("acceptance: ledger bill")) return stream(response, { content: "Fixture rent due 2026-12-01" });
	if (user.includes("acceptance: price-watch start")) {
		const count = toolCountAfterLatestUser(body), url = `http://127.0.0.1:${modelPort}/watch-price`;
		if (count === 0) return watchCall("price-skill", "read_file", { path: indexedSkill("price-watch") });
		if (count === 1) return watchCall("price-fetch", "fetch_url", { url });
		if (count === 2) return watchCall("price-write", "write_file", { path: `${stateRoot}/price-watch/chair.json`, content: JSON.stringify({ name: "Fixture chair", url, currency: "USD", target: 900, baseline: { price: 950 }, last: { price: 950 }, low: { price: 950 }, alerted: null, misses: 0, job: "price-watch chair", history: [["start", 950]] }) });
		if (count === 3) return watchCall("price-job", "cronjob", { action: "create", name: "price-watch chair", schedule: "every 6h", skills: ["price-watch"], prompt: "acceptance: price-watch check" });
		return stream(response, { content: "Fixture chair is 950 USD; watching for 900 USD every 6h." });
	}
	if (user.includes("acceptance: price-watch missing")) {
		const count = toolCountAfterLatestUser(body);
		if (count === 0) return watchCall("missing-skill", "read_file", { path: indexedSkill("price-watch") });
		if (count === 1) return watchCall("missing-fetch", "fetch_url", { url: `http://127.0.0.1:${modelPort}/watch-no-price` });
		return stream(response, { content: "I can't read a price on that page — it needs a browser or it blocks me" });
	}
	if (user.includes("acceptance: price-watch check")) {
		const count = toolCountAfterLatestUser(body), url = `http://127.0.0.1:${modelPort}/watch-price`, alert = watchPrice <= 900 && !priceAlerted;
		if (count === 0) return watchCall("price-state-read", "read_file", { path: `${stateRoot}/price-watch/chair.json` });
		if (count === 1) return watchCall("price-check-fetch", "fetch_url", { url });
		if (count === 2) return watchCall("price-state-write", "write_file", { path: `${stateRoot}/price-watch/chair.json`, content: JSON.stringify({ name: "Fixture chair", url, currency: "USD", target: 900, baseline: { price: 950 }, last: { price: watchPrice }, low: { price: Math.min(950, watchPrice) }, alerted: alert || priceAlerted ? { price: watchPrice } : null, misses: 0, job: "price-watch chair", history: [["check", watchPrice]] }) });
		if (alert) { priceAlerted = true; return stream(response, { content: `Fixture chair — ${watchPrice} USD (was 950; lowest seen ${watchPrice} today)\n${url}` }); }
		return nothingNew();
	}
	if (user.includes("acceptance: page-watch start")) {
		const count = toolCountAfterLatestUser(body), url = `http://127.0.0.1:${modelPort}/watch-page`;
		if (count === 0) return watchCall("page-skill", "read_file", { path: indexedSkill("page-watch") });
		if (count === 1) return watchCall("page-fetch", "fetch_url", { url });
		if (count === 2) return watchCall("page-write", "write_file", { path: `${stateRoot}/page-watch/release.json`, content: JSON.stringify({ name: "Fixture release", url, mode: "text", watch: "released", kind: "appears", value: "waiting", seen: [], misses: 0, last_at: "start", job: "page-watch release" }) });
		if (count === 3) return watchCall("page-job", "cronjob", { action: "create", name: "page-watch release", schedule: "every 6h", skills: ["page-watch"], prompt: "acceptance: page-watch check" });
		return stream(response, { content: "Watching the fixture page for released." });
	}
	if (user.includes("acceptance: page-watch check")) {
		const count = toolCountAfterLatestUser(body), url = `http://127.0.0.1:${modelPort}/watch-page`, changed = watchPhrase === "released";
		if (count === 0) return watchCall("page-state-read", "read_file", { path: `${stateRoot}/page-watch/release.json` });
		if (count === 1) return watchCall("page-check-fetch", "fetch_url", { url });
		if (count === 2 && changed) return watchCall("page-state-write", "write_file", { path: `${stateRoot}/page-watch/release.json`, content: JSON.stringify({ name: "Fixture release", url, mode: "text", watch: "released", kind: "appears", value: "released", seen: [], misses: 0, last_at: "check", job: "page-watch release" }) });
		return changed ? stream(response, { content: `released appeared\nwaiting to released\n${url}` }) : nothingNew();
	}
	if (user.includes("acceptance: run watch job")) {
		if (!hasToolAfterLatestUser(body)) return watchCall("watch-run", "cronjob", { action: "run", job_id: user.split("acceptance: run watch job ")[1].trim() });
		return stream(response, { content: "WATCH JOB STARTED" });
	}
	const addSkill = (done, path) => hasToolAfterLatestUser(body) ? stream(response, { content: done }) : watchCall("skill-add", "agent_skill", { action: "add", path });
	if (user.includes("acceptance: replace skill proposal")) return addSkill("I wrote the replacement skill.", replacementSkillSource);
	if (user.includes("acceptance: invalid skill proposal")) return addSkill("This folder could not be added.", invalidSkillSource);
	if (user.includes("acceptance: make a skill")) {
		if (toolCountAfterLatestUser(body) === 0) return stream(response, { tool_calls: [{ index: 0, id: "skill-draft-write", type: "function", function: { name: "write_file", arguments: JSON.stringify({ path: `~\\Agent_b\\skills\\fixture-skill\\SKILL.md`, content: "---\nname: fixture-skill\ndescription: Drafts a fixture report when asked.\n---\n# Fixture skill\n1. Write the fixture report.\n" }) } }] }, "tool_calls");
		if (toolCountAfterLatestUser(body) === 1) return watchCall("skill-add", "agent_skill", { action: "add", path: operatorSkillDraftSource });
		return stream(response, { content: "I wrote the requested skill." });
	}
	if (user.includes("acceptance: read invalid skill reason")) return stream(response, { content: joined.includes("skill proposal refused:") && joined.includes("SKILL.md is missing") ? "INVALID SKILL REASON SEEN" : "INVALID SKILL REASON MISSING" });
  // Item 2fg: the walk's step 3 — a 60 s tool the operator stops.
  if (user.includes("acceptance: stop mid tool") && !hasToolAfterLatestUser(body)) {
    return stream(response, { tool_calls: [{ index: 0, id: "stop-mid-tool", type: "function", function: { name: "shell", arguments: JSON.stringify({ command: "Start-Sleep -Seconds 60; Write-Output walk-slept", timeout_s: 120 }) } }] }, "tool_calls");
  }
  if (user.includes("acceptance: sent while stopping")) return stream(response, { content: "Held message answered." });
  if (user.includes("acceptance: resume after stop")) return stream(response, { content: "Resumed after the stop." });
  if (user.includes("acceptance: stop")) return;
  if (user.includes("acceptance: queue leader")) {
    await new Promise((resolve) => { releaseQueue = resolve; response.on("close", resolve); });
    return stream(response, { content: "Queue leader completed." });
  }
  if (user.includes("acceptance: prose stream")) {
    response.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" });
    response.write(`data: ${JSON.stringify({ choices: [{ delta: { reasoning_content: "EARLIER COMPLETED THOUGHT", content: "VISIBLE PARTIAL" }, finish_reason: null }] })}\n\n`);
    await new Promise((resolve) => {
      const timeout = setTimeout(resolve, 30000);
      releaseProse = () => { clearTimeout(timeout); resolve(); };
      response.once("close", releaseProse);
    });
    response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: " COMPLETE" }, finish_reason: "stop" }], usage: { prompt_tokens: response.agentbPromptTokens || 120, completion_tokens: 12, prompt_tokens_details: { cached_tokens: 80 } } })}\n\ndata: [DONE]\n\n`);
    return;
  }
  if (user.includes("acceptance: scratch file")) {
    if (!hasToolAfterLatestUser(body)) return stream(response, { tool_calls: [{ index: 0, id: "scratch-write", type: "function", function: { name: "write_file", arguments: JSON.stringify({ path: "scratch-proof.txt", content: "scratch tool passed\n" }) } }] }, "tool_calls");
    return stream(response, { content: "SCRATCH FILE COMPLETE" });
  }
  // Item 2wg: the same folder listed three times with the same listing is told once; the run goes on.
  if (user.includes("acceptance: loop steer")) {
    const count = toolCountAfterLatestUser(body);
    if (count < 3) return stream(response, { tool_calls: [{ index: 0, id: `loop-steer-${count}`, type: "function", function: { name: "list_dir", arguments: JSON.stringify({ path: "." }) } }] }, "tool_calls");
    return stream(response, { content: "LOOP STEER ANSWER" });
  }
  if (user.includes("acceptance: clock search")) {
    if (!hasToolAfterLatestUser(body)) return stream(response, { tool_calls: [{ index: 0, id: "clock-search", type: "function", function: { name: "shell", arguments: JSON.stringify({ command: String.raw`Select-String -Pattern '\d:\d\d:\d\d' notes.txt` }) } }] }, "tool_calls");
    return stream(response, { content: "CLOCK SEARCH COMPLETE" });
  }
  if (user.includes("acceptance: failures continue")) {
    const count = toolCountAfterLatestUser(body);
    if (count < 3) return stream(response, { tool_calls: [{ index: 0, id: `failure-continues-${count}`, type: "function", function: { name: "read_file", arguments: JSON.stringify({ path: `missing-fixture-${count}.txt` }) } }] }, "tool_calls");
    return stream(response, { content: "FAILURES CONTINUED TO ANSWER" });
  }
  if (user.includes("acceptance: absolute list")) {
    if (!hasToolAfterLatestUser(body)) return stream(response, { tool_calls: [{ index: 0, id: "absolute-list", type: "function", function: { name: "list_dir", arguments: JSON.stringify({ path: bound, depth: 1 }) } }] }, "tool_calls");
    return stream(response, { content: "ABSOLUTE LIST COMPLETE" });
  }
  if (user.includes("acceptance: menu stream")) {
    const count = toolCountAfterLatestUser(body);
    // v1.2.2/W3: the first two calls read a file that is not there and fail,
    // and the scenario stops this run by hand somewhere after them. Holding
    // the third response puts the stop inside a window wide enough that both
    // failed reads, and only those two, are in every run: two captures of one
    // build differed by nothing else. The hold ends when the stop closes the
    // request, so nothing is ever written to a socket that has gone.
    if (count < 2) await sleep(1000);
    else {
      await new Promise((resolve) => {
        const timer = setTimeout(resolve, 20000);
        response.on("close", () => { clearTimeout(timer); resolve(); });
      });
      if (response.destroyed || response.writableEnded) return;
    }
    if (count < 8) {
      const path = count < 2 ? "long-tool.txt" : "AGENTS.md";
      return stream(response, { tool_calls: [{ index: 0, id: `menu-stream-${count}`, type: "function", function: { name: "read_file", arguments: JSON.stringify({ path }) } }] }, "tool_calls");
    }
    return stream(response, { content: "Menu stream completed." });
  }
  // Item 2fc: one chat holds the model while another waits behind it.
  if (user.includes("acceptance: bulk hold")) { await sleep(12000); return stream(response, { content: "BULK HELD ANSWER" }); }
  if (user.includes("acceptance: hold the model")) {
    await sleep(30000);
    return stream(response, { content: "HELD ANSWER" });
  }
  if (user.includes("acceptance: queued behind")) return stream(response, { content: "BEHIND ANSWER" });
  // Item 2fs: a run paused on a card nobody answers, and a chat on the same model.
  if (user.includes("acceptance: card nobody answers")) {
    if (!hasToolAfterLatestUser(body)) return stream(response, { tool_calls: [{ index: 0, id: "unanswered-card", type: "function", function: { name: "shell", arguments: JSON.stringify({ command: "git --version" }) } }] }, "tool_calls");
    return stream(response, { content: "CARD RELEASED ANSWER" });
  }
  if (user.includes("acceptance: beside the card")) return stream(response, { content: "BESIDE THE CARD ANSWER" });
  if (user.includes("acceptance: card released")) return stream(response, { content: "CARD RELEASED ANSWER" });
  if (user.includes("acceptance: live tool")) {
    if (!hasToolAfterLatestUser(body)) {
      await sleep(300);
      const tool = { index: 0, id: "live-slow-shell", type: "function", function: { name: "shell", arguments: JSON.stringify({ command: "Start-Sleep -Milliseconds 5000; Write-Output slow-tool-complete" }) } };
      return stream(response, { tool_calls: [tool] }, "tool_calls");
    }
    return stream(response, { content: "LIVE TOOL COMPLETE" });
  }
  if (user.includes("acceptance: run-script grant")) {
    const count = toolCountAfterLatestUser(body);
    if (count === 0) return stream(response, { tool_calls: [{ index: 0, id: "grant-script-powershell", type: "function", function: { name: "run_script", arguments: JSON.stringify({ language: "powershell", source: "Write-Output first-granted-script" }) } }] }, "tool_calls");
    if (count === 1) return stream(response, { tool_calls: [{ index: 0, id: "grant-script-node", type: "function", function: { name: "run_script", arguments: JSON.stringify({ language: "node", source: "console.log('second-granted-script')" }) } }] }, "tool_calls");
    return stream(response, { content: "RUN SCRIPT SESSION GRANT COMPLETE" });
  }
  if (user.includes("acceptance: busy")) {
    await new Promise((resolve) => { releaseBusy = resolve; response.on("close", resolve); });
    return stream(response, { content: "Busy model resumed." });
  }
  if (user.includes("inspect acceptance directory") && !hasToolAfterLatestUser(body)) {
    return stream(response, { tool_calls: [{ index: 0, id: "acceptance-shell", type: "function", function: { name: "shell", arguments: JSON.stringify({ command: `& "${gitPath}" -C "${bound}" status --short` }) } }] }, "tool_calls");
  }
  if (user.includes("inspect acceptance directory")) return stream(response, { content: "Acceptance answer rendered after the approved shell call." });
  if (user.includes("acceptance: queued follower")) return stream(response, { content: "Queued follower completed." });
  if (user.includes("acceptance: attachment")) return stream(response, { content: "Attachment received and rendered." });
  if (user.includes("acceptance: recovered")) return stream(response, { content: "Recovered after Retry." });
  if (user.includes("acceptance: slow accounting completed read")) return stream(response, { content: "Slow accounting recovered with an estimate." });
  if (user.includes("acceptance: slow accounting") && !hasToolAfterLatestUser(body)) {
    await sleep(700);
    return stream(response, { tool_calls: [{ index: 0, id: "slow-read", type: "function", function: { name: "read_file", arguments: JSON.stringify({ path: "AGENTS.md" }) } }] }, "tool_calls");
  }
  if (user.includes("acceptance: slow accounting")) { await sleep(700); return stream(response, { content: "Slow accounting recovered with an estimate." }); }
  if (user.includes("acceptance: compaction")) return stream(response, { content: `Compaction answer ${"stable ".repeat(180)}` });
  return stream(response, { content: "Acceptance response." });
};
const startFake = async (port = 0) => {
  model = createServer((request, response) => void fakeHandler(request, response).catch((error) => { response.statusCode = 500; response.end(error.stack); }));
  await new Promise((resolve) => model.listen(port, "127.0.0.1", resolve));
  modelPort = model.address().port;
};
const stopFake = async () => {
  if (!model) return;
  const closing = new Promise((resolve) => model.close(resolve));
  model.closeAllConnections?.();
  await closing;
  model = null;
};
let acceptanceCookie = "";
let acceptanceMutationToken = "";
const json = async (url, options = {}) => {
  const target = new URL(url);
  const headers = new Headers(options.headers || {});
  if (target.hostname === "127.0.0.1" && target.port === String(appPort) && acceptanceCookie) {
    headers.set("Cookie", acceptanceCookie);
    if (!["GET", "HEAD", "OPTIONS"].includes(String(options.method || "GET").toUpperCase()) && acceptanceMutationToken && !headers.has("X-AgentB-Mutation-Token")) {
      headers.set("X-AgentB-Mutation-Token", acceptanceMutationToken);
    }
  }
  const response = await fetch(url, { ...options, headers });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(`${response.status} ${JSON.stringify(value)}`);
  if (target.pathname === "/api/state") value.mutation_token = acceptanceMutationToken;
  return value;
};
// Item 2er: the application's own start took more than 15 s on a saturated host;
// the wait is for the server answering, with a deadline that load cannot reach.
const waitHTTP = async (url, timeout = 90000) => {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    try { return await json(url); } catch { await sleep(50); }
  }
  throw new Error(`timed out waiting for ${url}`);
};
const bootstrapHTTP = async (base, timeout = 90000) => {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    try {
      const response = await fetch(`${base}/chat`);
      const body = await response.text();
      const cookie = (response.headers.getSetCookie?.()[0] || response.headers.get("set-cookie") || "").split(";", 1)[0];
      const token = body.match(/<meta name="agentb-mutation-token" content="([^"]+)">/)?.[1] || "";
      if (response.ok && cookie && token) {
        acceptanceCookie = cookie;
        acceptanceMutationToken = token;
        return;
      }
    } catch { /* retry until the listener is ready */ }
    await sleep(50);
  }
  throw new Error(`timed out bootstrapping ${base}`);
};
const waitFileContains = async (path, text, timeout = 12000) => {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		try { if ((await readFile(path, "utf8")).includes(text)) return; } catch {}
		await sleep(50);
	}
	throw new Error(`file timeout: ${path} did not contain ${text}`);
};

const browserText = async (selector) => browser.evaluate(`document.querySelector(${JSON.stringify(selector)})?.innerText || ""`);
const openSettings = async () => {
  if (await page.locator("#settings-page").isVisible()) return;
  await page.getByRole("button", { name: "File", exact: true }).click();
  await page.getByRole("menuitem", { name: "Settings…", exact: true }).click();
};
const projectedChatText = async (sessionID) => JSON.stringify((await state(sessionID)).sessions[sessionID]?.chat || []);
const waitProjectedChatText = async (sessionID, text, label, timeout = 12000) => {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    if ((await projectedChatText(sessionID)).includes(text)) return;
    await sleep(50);
  }
  const session = (await state(sessionID)).sessions[sessionID];
  throw new Error(`projection timeout: ${label}; run=${JSON.stringify(session?.run || null)}; chat_tail=${JSON.stringify((session?.chat || []).slice(-8))}`);
};
// Item 2gk (v1.2.3): the chat is the surface. The only thing that can be over
// it is Settings, so getting back to it means closing that.
const ensureChat = async () => {
  if (await page.locator("#chat-task").isVisible()) return;
  const sheet = page.locator("#settings-page");
  if (await sheet.isVisible()) await page.getByTitle("Close").click();
  await page.locator("#chat-task").waitFor({ state: "visible", timeout: 15000 });
};
// Item 2ge: send and stop are one control, so while a run is live that button
// is Stop and clicking it would cancel rather than queue. Enter is the send
// path the operator uses and the one the item keeps -- "Enter still sends" --
// so the suite sends the way he does.
const setTask = async (text) => {
  await ensureChat();
  await page.locator("#chat-task").fill(text);
  await page.locator("#chat-task").press("Enter");
};
// item 36f: a file is attached by dropping it on the page, as he drags one from the desktop
const dropFile = (name, mimeType, buffer) => page.evaluate(({ name, mimeType, bytes }) => {
  const transfer = new DataTransfer();
  transfer.items.add(new File([new Uint8Array(bytes)], name, { type: mimeType }));
  document.body.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: transfer }));
}, { name, mimeType, bytes: [...buffer] });
const clickText = async (selector, text) => {
  const exact = new RegExp(`^${text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}$`);
  await page.locator(selector).filter({ hasText: exact }).click();
  return true;
};
const clickPendingApproval = async (text, expectedCallID, previousCard = null) => {
  if (previousCard) await page.waitForFunction((element) => !element.isConnected, previousCard);
  const card = page.locator("#chat-pending-approval .approval-card");
  await card.waitFor({ state: "visible" });
  const handle = await card.elementHandle();
  const requestPromise = page.waitForRequest((request) => request.url().endsWith("/api/approve") && request.method() === "POST");
  await card.locator("button").filter({ hasText: new RegExp(`^${text}$`) }).click();
  const body = JSON.parse((await requestPromise).postData() || "{}");
  assert.equal(body.call_id, expectedCallID, `approval card submitted ${body.call_id} instead of ${expectedCallID}`);
  return handle;
};
const state = (sessionID = "") => json(`http://127.0.0.1:${appPort}/api/state${sessionID ? `?session=${encodeURIComponent(sessionID)}` : ""}`);
// Item 2er: the fixtures below replace a live session's client transcript. A
// projection patch for that session arriving afterwards (a run's stop, a budget)
// replaced the fixture and the next wait timed out, more often under load. A
// fixture is injected only once the session has settled: the server's cursor
// for it is unchanged across two reads and the page has applied that cursor.
// Item 2eo: a Steps fold with at most one tool call and one thought has no
// header and is always open; a fold that has a header is opened by clicking it.
// Item 2ql: finished work has an outer one-line fold, which must be opened
// before a step can be found. Item 2w2 (v1.60.88): that fold is the only one; it
// opens to one flat list of every step, so there is no inner disclosure (item 2x4).
async function openStepFoldIfDrawn() {
	// the reply a fixture just set is drawn on the next frames; the toggle is read after them.
	await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
	await page.evaluate(() => {
		const response = [...document.querySelectorAll(".chat-response")].at(-1);
		const control = [...(response?.querySelectorAll(".chat-work-summary-toggle") || [])].at(-1);
		if (control?.getAttribute("aria-expanded") === "false") control.click();
	});
}

async function openEveryFold(selector) {
  for (let opened = 0; opened < 100; opened++) {
    const closed = page.locator(`${selector}[aria-expanded="false"]`);
    if (!await closed.count()) return;
    await closed.first().click();
  }
  throw new Error(`too many closed folds matching ${selector}`);
}

// Item 2gk (v1.2.3): the six groups are two sections of Settings now, so the
// suite opens them the way the operator does - the gear, and then the section.
async function openPanel(section, sessionID) {
  await page.goto(`http://127.0.0.1:${appPort}/chat?session=${encodeURIComponent(sessionID)}`);
  await page.locator("#chat-task").waitFor({ state: "visible" });
  await openSettings();
  await browser.wait(`document.querySelector('#settings-page') && !document.querySelector('#settings-page').hidden`, `Settings ${section}`);
  assert.equal(await clickText(".settings-nav button", section === "agents" ? "Agents" : "Activity"), true);
  await page.locator(`#${section}-panel`).waitFor({ state: "visible" });
}


async function settleSession(id, what) {
  const deadline = Date.now() + 60000;
  let previous = "";
  while (Date.now() < deadline) {
    const server = (await state()).sessions?.[id];
    const cursor = JSON.stringify(server?.cursor || null);
    const idle = !["running", "queued", "paused", "stopping"].includes(server?.run?.status);
    const client = await browser.evaluate(`(async () => { const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href); return JSON.stringify(bus.store.sessions[${JSON.stringify(id)}]?.cursor || null); })()`);
    if (idle && cursor === previous && client === cursor) return;
    previous = cursor;
    await sleep(400);
  }
  throw new Error(`session ${id} did not settle before ${what}`);
}
const sessionEvents = async (sessionID) => {
  const files = (await readdir(join(profileData, "logs"))).filter((name) => name.endsWith(".jsonl"));
  const values = [];
  for (const file of files) {
    const body = await readFile(join(profileData, "logs", file), "utf8").catch((error) => error?.code === "ENOENT" ? "" : Promise.reject(error));
    const lines = body.split(/\r?\n/).filter(Boolean);
    for (const line of lines) {
      const event = JSON.parse(line);
      if (!sessionID || event.session_id === sessionID) values.push(event);
    }
  }
  return rebuildRequests(values);
};
const waitEvent = async (sessionID, predicate, label, timeout = 12000) => {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    const found = (await sessionEvents(sessionID)).find(predicate);
    if (found) return found;
    await sleep(50);
  }
  throw new Error(`JSONL timeout: ${label}`);
};

const appPort = await freePort();
let profileData = args.data;
// Item 2m1 (b): PIN WHICH git.exe, because the screenshot shows it.
//
// where.exe returns EVERY match in PATH order, and Git for Windows installs the
// same program twice -- \cmd\git.exe, the documented entry point, and
// \mingw64\bin\git.exe, which a Git Bash shell puts first. This fixture used
// the first line, so the operator command written into the configuration, and
// rendered into the chat transcript the gate photographs, depended on which
// shell the gate happened to run from. rel-1.20.0's gate failed on exactly that
// and the difference was 2,598 px of a file path.
//
// The baseline must not absorb a machine's PATH order, so the choice is made
// here instead: \cmd\git.exe when Git for Windows offers it, and otherwise the
// first match, with what was chosen printed so a machine that has neither says
// so rather than drifting quietly.
const gitCandidates = spawnSync("where.exe", ["git.exe"], { encoding: "utf8" }).stdout.split(/\r?\n/).filter(Boolean).map((line) => line.trim());
const gitPath = gitCandidates.find((candidate) => candidate.toLowerCase().endsWith(String.raw`\cmd\git.exe`)) ?? gitCandidates[0];
assert.ok(gitPath, "Git is required for the folder access acceptance scenario");
console.log(`GIT PINNED: ${gitPath}${gitCandidates.length > 1 ? ` (of ${gitCandidates.length} on PATH)` : ""}`);
const bound = join(args.workspace, "..", "acceptance-bound");
operatorSkillDraftSource = join(args.data, "..", "exchange", "skills", "fixture-skill");
await mkdir(args.workspace, { recursive: true });
await mkdir(bound, { recursive: true });
spawnSync("git.exe", ["init", "--quiet", bound], { stdio: "inherit" });
const attachment = join(args.workspace, "acceptance-attachment.txt");
await writeFile(attachment, "attachment acceptance bytes\n");
await mkdir(join(args.workspace, "reports"), { recursive: true });
await writeFile(join(args.workspace, "reports", "final.txt"), "delivered file\n");
await mkdir(join(args.data, "attachments"), { recursive: true });
await writeFile(join(args.data, "attachments", "phone-note.txt"), "operator attachment bytes\n");
await writeFile(join(bound, "AGENTS.md"), "Use the acceptance rules.\n");
await writeFile(join(bound, "long-tool.txt"), Array.from({ length: 100 }, (_, index) => `tool detail line ${index + 1}`).join("\n"));
if (!realModel) await startFake();
const connectionURL = realModel ? args["real-model-url"] : `http://127.0.0.1:${modelPort}`;
const connectionName = realModel ? args["real-model-name"] : "agentb-fake";
const appEnvironment = realModel ? process.env : {
	...process.env,
	AGENTB_UPDATE_FIXTURE_URL: `http://127.0.0.1:${modelPort}/agentb-release/latest`,
	...(cronOnly ? { AGENTB_NOTIFICATION_FIXTURE_URL: `http://127.0.0.1:${modelPort}/agentb-notification` } : {}),
};
const toolset = ["read_file", "list_dir", "write_file", "edit_file", "search", "shell", "remember", "recall", "fetch_url", "web_search", "run_script", "call_service", ...(cronOnly ? ["cronjob"] : [])];
const config = {
  telemetry: { enabled: false },
  config_version: 15, listen: `127.0.0.1:${appPort}`, workspace: args.workspace, log_dir: join(args.data, "logs"),
  connections: [{ id: "acceptance", label: "ABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890ABCD", base_url: connectionURL, model: connectionName, credential: "", request_timeout_s: 3, probe_mode: "off",
    sampling: { thinking: { temperature: .6, top_p: .95, top_k: 20, min_p: 0, presence_penalty: 0, repeat_penalty: 1 }, nonthinking: { temperature: .7, top_p: .8, top_k: 20, min_p: 0, presence_penalty: 0, repeat_penalty: 1 } },
    reasoning: { control: "auto", enabled: false, effort: "medium", valid_efforts: [], preserve: false }, context: { n_ctx: 32768, reserve_output: 10240 }, system_prompt_override: "",
    capabilities: { connection: "agentb-fake", props: true, n_ctx: 32768, tokenize: true, apply_template: true, apply_template_tools: true, streaming: true, tool_calls: true, grammar_constrained: false, cached_tokens: true, timings: false, prompt_progress: false, document_input: false, image_input: false, reasoning_control: "", valid_efforts: [], overflow_behavior: "error", probed_at: new Date().toISOString(), findings: ["acceptance fake"] } }],
  services: { gmail: { kind: "http", base_url: `http://127.0.0.1:${modelPort}`, auth: "none", allowed_methods: ["GET"], timeout_s: 5, max_body_kb: 64, require_confirmation: false } }, agents: [{ name: "agent_b", b: "acceptance", toolset }],
	updates: { auto_check: !realModel },
  run: { max_turns: 12, cycle_window: 8, max_concurrent: 2, queue_depth: 0 }, approval: { mode: "boundary-only" },
  // The exchange folder is its own tree, as on an install (item 2fo: inside the
  // workspace it made the hardening check refuse, and Settings logged a 500).
  deliver: { mode: "chips", exchange_folder: join(args.data, "..", "exchange") }, context: { soft_pct: .75, summary_pct: .85, accounting: "auto" }, memory: { enabled: false, dir: join(args.data, "memory"), max_tokens: 1500 },
	operator_files: { log_retention_days: 30 },
  tools: { read_file: { default_limit: 16384, max_limit: 65536 }, attachments: { max_bytes: 8388608 }, list_dir: { max_entries: 300, ignore: [".git"] }, grep: { max_matches: 50, max_line_chars: 200 }, fetch: { timeout_s: 20, max_bytes: 2097152, max_redirects: 5, default_limit: 16384, max_limit: 65536, allow_domains: [], deny_domains: [] }, find_files: { skip_roots: [] } },
  shell: { command: ["powershell", "-NoProfile", "-NonInteractive", "-Command"], timeout_s: 60, max_timeout_s: 600, max_output_lines_head: 60, max_output_lines_tail: 40, deny: [] },
  signing: { thumbprint: "", timestamp_url: "http://timestamp.digicert.com" }
};
if (skillOnly) config.skills = { "report-kit": { enabled: false, source: "acceptance fixture" } };
if (args["seed-profile"]) config.profiles = { active: args["seed-profile"], names: [args["seed-profile"]] };
await writeFile(join(args.data, "harness.json"), JSON.stringify(config, null, 2));
app = spawn(join(args.app, "Agent_b.exe"), ["-config", join(args.data, "harness.json"), "-app-root", args.app, "-data-root", args.data], { windowsHide: true, stdio: ["ignore", "pipe", "pipe"], env: appEnvironment });
children.push(app);
app.stdout.on("data", (chunk) => process.stdout.write(chunk));
app.stderr.on("data", (chunk) => process.stderr.write(chunk));
await bootstrapHTTP(`http://127.0.0.1:${appPort}`);
const runtimeState = await state();
profileData = join(args.data, "profiles", runtimeState.profiles?.active || "someone");
if (args["expected-commit"]) assert.equal(runtimeState.build?.commit, args["expected-commit"], "running build commit must match the requested source");
if (args["expected-dirty"]) assert.equal(runtimeState.build?.dirty, args["expected-dirty"] === "true", "running build dirty state must match the requested source");
await mkdir(args.evidence, { recursive: true });
await writeFile(join(args.evidence, "runtime-build.json"), JSON.stringify(runtimeState.build, null, 2));
const loadedConfig = await json(`http://127.0.0.1:${appPort}/api/config`);
assert.equal(loadedConfig.connections?.[0]?.request_timeout_s, 3, "slow-accounting fixture needs a three-second request timeout");
assert.equal(loadedConfig.connections?.[0]?.capabilities?.tokenize, true, "slow-accounting fixture needs exact tokenization");
assert.equal(loadedConfig.context?.accounting, "auto", "slow-accounting fixture needs automatic exact accounting");
// Item 2er: the Edge connection lives inside the disposable root, so every run
// starts with a new connection and none is left behind in %TEMP%.
edgeContext = await chromium.launchPersistentContext(join(args.data, "..", "..", "edge-connection"), {
  channel: "msedge",
  headless,
  // Headless hides scrollbars by default; keep them so captures still show them.
  ignoreDefaultArgs: ["--hide-scrollbars"],
  viewport: { width: 1250, height: 975 },
  // Item 2ga: software rendering, so an antialiased edge is painted the same
  // way in every run and the screenshot gate compares like with like.
  args: [...windowsTestBrowserArgs, `--app=http://127.0.0.1:${appPort}/chat`, "--window-size=1250,975", "--disable-gpu"],
});
await edgeContext.addInitScript(() => {
  const timing = window.__agentbLoadTiming = { dom_content_loaded: null, load: null, event_source_constructed: null, event_source_open: null, snapshot: null, first_surface_content: null, state_fetches: [] };
  document.addEventListener("DOMContentLoaded", () => { timing.dom_content_loaded = performance.now(); });
  window.addEventListener("load", () => { timing.load = performance.now(); });
  const NativeEventSource = window.EventSource;
  window.EventSource = class extends NativeEventSource {
    constructor(...values) {
      super(...values);
      timing.event_source_constructed = performance.now();
      this.addEventListener("open", () => { timing.event_source_open ??= performance.now(); });
      this.addEventListener("snapshot", () => { timing.snapshot ??= performance.now(); });
    }
  };
  const nativeFetch = window.fetch.bind(window);
  window.fetch = async (...values) => {
    const path = String(values[0]);
    if (!path.includes("/api/state")) return nativeFetch(...values);
    const sample = { start: performance.now(), end: null };
    timing.state_fetches.push(sample);
    try { return await nativeFetch(...values); }
    finally { sample.end = performance.now(); }
  };
  new MutationObserver(() => {
    if (timing.first_surface_content === null && document.querySelector(".chat-entry,.timeline-run,.timeline-model")) timing.first_surface_content = performance.now();
  }).observe(document, { childList: true, subtree: true });
});
page = edgeContext.pages()[0] || await edgeContext.newPage();
page.on("pageerror", (error) => process.stderr.write(`PAGE ERROR: ${error.stack || error}\n`));
// Item 2fo: console errors, including failed requests, collected for the clean-console scenario.
const consoleErrors = [];
page.on("console", (message) => { if (message.type() === "error") consoleErrors.push({ text: message.text(), url: page.url() }); });
page.on("response", (response) => { if (response.status() >= 400) consoleErrors.push({ text: `HTTP ${response.status()} ${response.request().method()} ${response.url()}`, url: page.url() }); });
browser = {
  evaluate: (expression) => page.evaluate(expression),
  wait: async (expression, label, timeout = 12000) => {
    const deadline = Date.now() + timeout;
    while (Date.now() < deadline) {
      // A navigation while this is polling destroys the execution context, and that is
      // a normal thing for a page under test to do — the planning wizard ends with one.
      // Losing the context is a reason to look again, not a failure: the only failure
      // here is the deadline.
      try {
        if (await page.evaluate(`Boolean(${expression})`)) return;
      } catch (error) {
        if (!/Execution context was destroyed|Target closed|Navigation/i.test(String(error?.message))) throw error;
      }
      await sleep(50);
    }
    await page.screenshot({ path: join(args.evidence, "screen-timeout.png") });
    await writeFile(join(args.evidence, "screen-timeout.txt"), await page.locator("body").innerText());
    throw new Error(`screen timeout: ${label}`);
  },
};
// The real native host checks the release feed when its window attaches. This
// headless page bypasses that host, so exercise the same attach route before
// proving an available update stays out of chat.
if (!realModel) {
	await json(`http://127.0.0.1:${appPort}/api/update?attach=1`);
	const deadline = Date.now() + 12000;
	let update;
	do {
		update = await json(`http://127.0.0.1:${appPort}/api/update`);
		if (!update.checking && update.checked_at) break;
		await sleep(50);
	} while (Date.now() < deadline);
	assert.equal(update?.error || "", "", "local update fixture check must succeed");
	assert.equal(update?.available, true, "local update fixture must be available before the page opens");
}
await page.goto(`http://127.0.0.1:${appPort}/chat`);
await browser.wait(`document.querySelector('#chat-task')`, "Chat opened");
if (!realModel) {
	await browser.wait(`!document.querySelector('#chat-composer')?.hidden`, "composer rendered with available update");
	assert.equal(await page.locator("[id^=chat-update-]").count(), 0, "available update must have no chat elements");
	record("update-fixture-absent-from-chat");
}
if (args["release-short"] === "true") {
  await page.locator("#chat-composer > .chat-welcome").waitFor({ state: "visible" });
  assert.equal(await page.locator("#chat-task").isEnabled(), true, "welcome composer is enabled");
  assert.equal(await page.locator(".chat-list-row[data-session]").count(), 0, "welcome has no persisted chat row");
  assert.deepEqual(Object.keys((await state()).sessions), [], "welcome has no persisted session");
  record("open-chat");
  await setTask("release short run");
  await browser.wait(`document.querySelectorAll('.chat-list-row[data-session]').length === 1 && document.querySelector('.chat-list-row.selected[data-session]')`, "first send creates one selected chat");
  const sessionID = await page.locator(".chat-list-row.selected").getAttribute("data-session");
  assert.deepEqual(Object.keys((await state()).sessions), [sessionID], "first send persisted exactly the selected chat");
  await waitProjectedChatText(sessionID, "Acceptance response.", "stand-in model answer", 20000);
  record("short-run-answer");
  await openSettings();
  await page.locator("#settings-page").waitFor({ state: "visible" });
  record("short-run-settings-open");
  await writeFile(join(args.evidence, "result.json"), JSON.stringify({ scenarios, duration_ms: Date.now() - startedAt, session_id: sessionID }, null, 2));
  process.stdout.write(`SHORT RELEASE RUN PASS ${Date.now() - startedAt} ms\n`);
  await edgeContext.close(); terminateChildren(); await Promise.all(children.map((child) => waitForChildExit(child))); await stopFake();
  process.exit(0);
}
if (!Object.keys(runtimeState.sessions || {}).length) {
	await page.locator(".chat-list-new").click();
	await browser.wait(`Boolean(new URLSearchParams(location.search).get('session'))`, "first operator chat selected");
}
await page.locator("#chat-task").waitFor({ state: "visible" });
record("open-chat");

const treeAction = (body) => page.evaluate(async (value) => {
  const url = new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href;
  return (await import(url)).api("/api/chats/tree", value);
}, body);

async function verifyChatFolders(sessionID) {
  const folders = page.locator(".chat-list > .chat-list-folder");
  const row = folders.locator(`.chat-list-row[data-session="${sessionID}"]`);
  await page.locator(`.chat-list > .chat-list-folder[data-folder="default"] .chat-list-row[data-session="${sessionID}"]`).waitFor({ state: "visible" });
  await page.getByRole("button", { name: "File", exact: true }).click();
  assert.equal(await page.getByRole("menuitem", { name: "New category", exact: true }).count(), 0);
  await page.keyboard.press("Escape");
  await row.hover();
  await row.locator(".chat-list-more").click();
  await row.getByRole("button", { name: "Pin", exact: true }).click();
  const pinned = page.locator('.chat-list-group[data-category="pinned"]');
  await pinned.locator(`.chat-list-row[data-session="${sessionID}"]`).waitFor({ state: "visible" });
  await row.hover();
  await row.locator(".chat-list-more").click();
  await row.getByRole("button", { name: "Unpin", exact: true }).click();
  await pinned.waitFor({ state: "detached" });
  await row.waitFor({ state: "visible" });
  record("pin-preserves-chat-under-folder");
  const before = await state();
  const chatRoot = before.chat_root, folder = "Acceptance folder", renamedFolder = "Renamed folder";
  const workspace = basename(before.sessions[sessionID].workspace_dir);
  await treeAction({ action: "add", name: folder });
  assert.equal((await stat(join(chatRoot, folder))).isDirectory(), true);
  await treeAction({ action: "rename", path: folder, name: renamedFolder });
  await treeAction({ action: "move", id: sessionID, folder: renamedFolder });
  // The tree watcher needs its debounced rescan before an Explorer-side rename.
  await sleep(600);
  const explorerPath = join(chatRoot, renamedFolder, "Explorer name");
  const explorerSource = join(chatRoot, renamedFolder, workspace);
  for (const deadline = Date.now() + 12000;;) {
    try { await rename(explorerSource, explorerPath); break; }
    catch (error) {
      if (error?.code !== "EPERM" || Date.now() >= deadline) throw error;
      await sleep(40);
    }
  }
  for (const deadline = Date.now() + 12000; Date.now() < deadline && (await state()).sessions[sessionID].workspace_dir !== explorerPath;) await sleep(40);
  assert.equal((await state()).sessions[sessionID].workspace_dir, explorerPath, "watcher kept the chat identity after Explorer rename");
  await page.reload();
  await row.waitFor({ state: "visible" });
  await assert.rejects(treeAction({ action: "delete", path: renamedFolder }), /folder must be empty/i);
  await treeAction({ action: "move", id: sessionID, folder: "" });
  await treeAction({ action: "delete", path: renamedFolder });
  assert.equal((await readdir(chatRoot)).includes(renamedFolder), false);
  record("chat-folders-app-explorer-and-nonempty-refusal");
}

if (journeyName === "chat-folders") {
  const sessionID = new URL(page.url()).searchParams.get("session");
  assert.ok(sessionID, "folder journey has a chat");
  await setTask("acceptance: journey chat folders");
  await waitProjectedChatText(sessionID, "Acceptance response.", "chat ready for folder actions");
  await waitEvent(sessionID, (event) => event.type === "run.stopped", "chat run stopped");
  await verifyChatFolders(sessionID);
  await finishJourney("chat-folders", sessionID);
}

// Item 2wg: the same folder listed three times is told once in the chat, and the run goes on.
async function loopSteer(sessionID) {
  const beforeLoop = (await sessionEvents(sessionID)).at(-1)?.seq || 0;
  await setTask("acceptance: loop steer"); await waitProjectedChatText(sessionID, "LOOP STEER ANSWER", "loop steer answered");
  // the answer is drawn before its run records its stop; the events were read in between (item 2x2).
  await waitEvent(sessionID, (event) => event.seq > beforeLoop && event.type === "run.stopped", "loop steer run stopped");
  const loopEvents = (await sessionEvents(sessionID)).filter((event) => event.seq > beforeLoop), steers = loopEvents.filter((event) => event.type === "cycle.detected" && event.data?.stage === "steer");
  const third = loopEvents.find((event) => event.type === "tool.result" && event.data?.call_id === "loop-steer-2");
  assert.equal(steers.length, 1); assert.ok(third && steers[0].seq > third.seq, "the steer follows the third listing");
  assert.equal(loopEvents.filter((event) => event.type === "run.stopped").at(-1)?.data?.reason, "done");
  await openStepFoldIfDrawn();
  const steer = page.getByText(/^list_dir on .+ has given the same result 3 times; say what you need from the user, or finish\.$/);
  await steer.waitFor({ state: "visible" }); await steer.scrollIntoViewIfNeeded();
  await page.setViewportSize({ width: 1280, height: 1080 }); await steer.scrollIntoViewIfNeeded(); await page.screenshot({ path: join(args.evidence, "2wg-steer-1280.png") });
  await page.setViewportSize({ width: 1250, height: 975 });
  record("loop-steer-told-once-run-continues-2wg");
}

if (args.journey && !["scheduled-work", "skills", "chat-management"].includes(args.journey)) {
  const name = args.journey;
  const sessionID = new URL(page.url()).searchParams.get("session");
  assert.ok(sessionID, `${name} has no selected chat`);
  if (name === "chat-and-reply") {
    await setTask("acceptance: journey chat and reply");
    await waitProjectedChatText(sessionID, "Acceptance response.", name, 20000);
    await loopSteer(sessionID);
  } else if (name === "build-and-restore") {
    await page.reload();
    await browser.wait(`new URLSearchParams(location.search).get('session') === ${JSON.stringify(sessionID)} && !document.querySelector('#chat-task')?.disabled`, name);
    assert.equal((await state()).build.commit, args["expected-commit"]);
  } else if (name === "repositories") {
    const repo = join(args.data, "..", "fixture-repo");
    await mkdir(repo, { recursive: true });
    await writeFile(join(repo, "AGENT_B.md"), "Use the fixture convention.\n");
    await page.route("**/api/folder-picker", (route) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ path: repo }) }));
    await page.locator(".chat-folder-fixed").click();
    await page.locator(".chat-folder-menu").getByRole("button", { name: "Choose folder…", exact: true }).click();
    await page.locator(".chat-folder-choices").getByRole("button", { name: /Folder.*fixture-repo/ }).waitFor({ state: "visible" });
    await browser.wait(`Boolean(new URLSearchParams(location.search).get('session'))`, "repository chat selected");
    const selected = new URL(page.url()).searchParams.get("session");
    await setTask("acceptance: repository history");
    await waitProjectedChatText(selected, "REPOSITORY HISTORY FIXTURE", "repository saved history");
    await settleSession(selected, "closing the saved chat");
    await page.locator("#chat-task").waitFor({ state: "visible" });
    await page.locator(".chat-folder-choices").getByRole("button", { name: /Folder.*fixture-repo/ }).waitFor({ state: "visible" });
    assert.deepEqual(await readdir(repo), ["AGENT_B.md"]);
    assert.equal(await readFile(join(repo, "AGENT_B.md"), "utf8"), "Use the fixture convention.\n");
    record("repository-registration-preserves-files");
    const mutation = (await state()).mutation_token;
    await json(`http://127.0.0.1:${appPort}/api/sessions/${selected}/close`, { method: "POST", headers: { "X-AgentB-Mutation-Token": mutation } });
    await page.reload();
    await page.locator(`.chat-list-row[data-session="${selected}"] .chat-list-name`).click();
    await browser.wait(`new URLSearchParams(location.search).get('session') === ${JSON.stringify(selected)}`, "saved repository chat reopened");
    await page.locator("#chat-log").getByText("REPOSITORY HISTORY FIXTURE", { exact: true }).waitFor({ state: "visible" });
    const current = (await state(selected)).sessions[selected];
    assert.equal(current.workspace_dir.toLowerCase(), repo.toLowerCase());
    // the chat had its folder from its first message, so that message loaded the folder's instructions
    assert.deepEqual((current.project_files ?? []).map(path => path.toLowerCase()), [join(repo, "AGENT_B.md").toLowerCase()]);
    assert.deepEqual(repositoryPromptCopies, []);
    record("repository-saved-chat-opens-before-preparation");
    await setTask("acceptance: repository instructions");
    await waitProjectedChatText(selected, "Acceptance response.", "repository chat answer");
    assert.deepEqual(repositoryPromptCopies, [1]);
    assert.deepEqual(await readdir(repo), ["AGENT_B.md"]);
    assert.equal(await readFile(join(repo, "AGENT_B.md"), "utf8"), "Use the fixture convention.\n");
    record("repository-chat-loads-named-instructions");
    await page.unroute("**/api/folder-picker");
  } else if (name === "settings-pages" || name === "connections") {
    await openSettings();
    const section = name === "connections" ? "agents" : "about";
    await page.locator(`.settings-nav [data-id="${section}"]`).click();
    await page.locator("#settings-page").waitFor({ state: "visible" });
    if (name === "connections") {
      const model = page.locator('.model-detail[data-id="acceptance"]');
      await page.locator('.model-list-item[data-id="acceptance"]').waitFor({ state: "visible" });
      assert.equal(await model.locator('[data-path="connections.acceptance.base_url"]').inputValue(), connectionURL);
      await model.getByRole("button", { name: "Test", exact: true }).click();
      await browser.wait(`/ready/.test(document.querySelector('.model-list-item[data-id="acceptance"] small')?.textContent)`, "the tested model says ready");
    }
  } else if (name === "run-lifecycle") {
    await setTask("acceptance: live tool");
    await waitProjectedChatText(sessionID, "LIVE TOOL COMPLETE", name, 30000);
  } else if (name === "turn-grouping-and-finished-work") {
    await setTask("acceptance: failures continue");
    await waitProjectedChatText(sessionID, "FAILURES CONTINUED TO ANSWER", name, 30000);
    await openStepFoldIfDrawn();
  } else if (name === "attachments-and-ocr") {
    await dropFile("phone-note.txt", "text/plain", Buffer.from("operator attachment bytes\n"));
    await browser.wait(`[...document.querySelectorAll('.chat-pending-file')].some(item=>item.innerText.includes('phone-note.txt') && item.querySelector('.attachment-bubble-remove'))`, name);
    await setTask("acceptance: attachment");
    await waitProjectedChatText(sessionID, "Attachment received and rendered.", name);
  } else if (name === "compaction") {
    const before = await state();
    const normalContext = before.config.context;
    await json(`http://127.0.0.1:${appPort}/api/config`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": before.mutation_token }, body: JSON.stringify({ context: { ...normalContext, soft_pct: .04, summary_pct: .05 } }) });
    let compacted = false;
    for (let attempt = 0; attempt < 12 && !compacted; attempt++) {
      const beforeRun = (await sessionEvents(sessionID)).at(-1)?.seq || 0;
      await setTask(`acceptance: compaction ${attempt}`);
      await waitEvent(sessionID, (event) => event.seq > beforeRun && event.type === "run.stopped", `${name} exchange ${attempt}`, 30000);
      compacted = (await sessionEvents(sessionID)).some((event) => event.type === "compaction");
    }
    const after = await state();
    await json(`http://127.0.0.1:${appPort}/api/config`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": after.mutation_token }, body: JSON.stringify({ context: normalContext }) });
    assert.equal(compacted, true, "compaction journey emitted no compaction event at the configured boundary");
  } else if (name === "undo") {
    await setTask("acceptance: scratch file");
    await waitProjectedChatText(sessionID, "SCRATCH FILE COMPLETE", name);
    const response = page.locator(".chat-response").filter({ hasText: "SCRATCH FILE COMPLETE" });
    assert.match(await response.locator(".chat-work-file-count").textContent(), /· 1 file changed/);
    await response.locator(".chat-work-summary-toggle").click();
    for (const group of await response.locator(".chat-work-repeat > summary").all()) await group.click();
    for (const step of await response.locator("button.tool-tick").all()) await step.click();
    await response.locator(".chat-file-change").first().waitFor();
    assert.equal(await response.getByRole("button", { name: /Undo/ }).count(), 0);
  } else {
    throw new Error(`unknown acceptance journey: ${name}`);
  }
  record(`journey-${name}`);
  await finishJourney(name, sessionID);
}

if (journeyName === "scheduled-work") {
  const owner = new URL(page.url()).searchParams.get("session");
  assert.ok(owner, "the schedule needs a selected owner chat");
  await setTask("acceptance: create owned schedule");
  await waitProjectedChatText(owner, "FIXTURE SCHEDULE CREATED", "schedule created from chat");
  await settleSession(owner, "running the newly created schedule");
  const origin = `http://127.0.0.1:${appPort}`;
  const { jobs } = await json(`${origin}/api/schedules`);
  assert.equal(jobs.length, 1);
  assert.equal(jobs[0].owner, owner);
  const ownerRow = page.locator(`.chat-list-row[data-session="${owner}"]`);
  const robot = ownerRow.getByRole("button", {name:/^1 schedule,/}), more=ownerRow.locator(".chat-list-more");
  assert.equal(await robot.locator("svg path").getAttribute("d"), "M12 3.5a8.5 8.5 0 1 1 0 17 8.5 8.5 0 0 1 0-17zM12 7.5V12l3 2");
  const scheduledIcon = page.getByRole("button", { name: "Scheduled chats" }).locator(".chat-list-action-icon");
  assert.equal(await scheduledIcon.locator("circle").count(), 1);
  assert.deepEqual(await scheduledIcon.locator("circle.folder-icon-front").evaluate(circle => ["cx","cy","r"].map(key=>circle.getAttribute(key))), ["10","10","7.5"]);
  assert.equal(await scheduledIcon.locator(".folder-icon-line").getAttribute("d"), "M10 5.75V10l2.75 1.75");
  const previous=page.viewportSize();
  for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
    await page.setViewportSize({width,height});
    await page.mouse.move(width-2,height-2);
    await robot.scrollIntoViewIfNeeded();
    const rest=await robot.boundingBox();
    console.log("38t",width,rest);
    for(const state of ["rest","hover","menu"]){
      if(state==="hover") await robot.hover();
      if(state==="menu"){await more.click();await ownerRow.locator(".chat-list-row-menu").waitFor();}
      assert.deepEqual(await robot.boundingBox(),rest);
      // 1d7e2ee2: the title runs its full width, so what sits over its end has the row's own ground
      assert.equal(await robot.evaluate(el=>getComputedStyle(el).backgroundColor),"rgba(13, 16, 20, 0.72)");
      if(state!=="rest") assert.ok(rest.x+rest.width<=(await more.boundingBox()).x);
      await page.screenshot({path:join(args.evidence,state+"-"+width+".png")});
    }
    await page.keyboard.press("Escape");
    await page.mouse.move(width-2,height-2);
    assert.deepEqual(await robot.boundingBox(),rest);
  }
  const scheduledFilter = page.getByRole("button", { name: "Scheduled chats" });
  const archiveFilter = page.getByRole("button", { name: "Archived chats" });
  await scheduledFilter.click();
  assert.equal(await scheduledFilter.getAttribute("aria-pressed"), "true");
  assert.deepEqual(await page.locator(".chat-list .chat-list-row").evaluateAll(rows => rows.map(row => row.dataset.session)), [owner]);
  await page.screenshot({ path: join(args.evidence, "scheduled-filter.png") });
  await page.getByRole("button", { name: "Search chats" }).click();
  await page.locator(".chats-window").getByRole("button", { name: "Scheduled 1" }).waitFor();
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  assert.equal(await scheduledFilter.getAttribute("aria-pressed"), "false");
  await treeAction({action:"archive",id:owner});
  await archiveFilter.click();
  assert.equal(await archiveFilter.getAttribute("aria-pressed"), "true");
  assert.deepEqual(await page.locator(".chat-list .chat-list-row").evaluateAll(rows => rows.map(row => row.dataset.session)), [owner]);
  await ownerRow.hover();
  await ownerRow.locator(".chat-list-more").click();
  await ownerRow.getByRole("button", { name: "Unarchive", exact: true }).waitFor();
  await page.screenshot({ path: join(args.evidence, "archive-filter-menu.png") });
  await ownerRow.getByRole("button", { name: "Unarchive", exact: true }).click();
  await ownerRow.waitFor({ state: "detached" });
  await page.keyboard.press("Escape");
  await ownerRow.waitFor();
  await page.setViewportSize(previous);
  await robot.hover();
  await robot.click();
  assert.equal(await page.locator(".chat-list-row .chat-schedule-robot").count(), 1);
  const drawer = page.getByRole("dialog", { name: "Schedules", exact: true });
  await drawer.getByText(ownedScheduleName, { exact: true }).waitFor({ state: "visible" });
  record("schedule-is-listed-under-its-owner");
  await drawer.getByRole("button", { name: "Run now", exact: true }).click();
  await waitProjectedChatText(owner, ownedScheduleReport, "scheduled final report", 25000);
  await waitEvent(owner, (event) => event.type === "message.appended" && event.data?.message?.scheduled_report, "scheduled report saved in the owner chat");
  const reports = (await sessionEvents(owner)).filter((event) => event.data?.message?.scheduled_report);
  assert.equal(reports.length, 1);
  assert.equal(reports[0].data.message.content, ownedScheduleReport);
  assert.equal(ownedScheduleStarts, 1);
  await page.keyboard.press("Escape");
  await page.reload();
  await page.locator("#chat-log").getByText(ownedScheduleReport, { exact: true }).waitFor({ state: "visible" });
  assert.equal(await page.locator("#chat-log").getByText(ownedScheduleReport, { exact: true }).count(), 1);
  assert.equal(await page.locator("#chat-log").getByText(ownedScheduleDraft, { exact: true }).count(), 0);
  const scheduled = page.locator(".chat-scheduled");
  await scheduled.getByText(new RegExp(`^Scheduled · ${ownedScheduleName} · `)).waitFor();
  assert.equal(await scheduled.locator(".chat-scheduled-markdown li").count(), 2);
  await scheduled.getByRole("button", { name: "Show more" }).click();
  assert.equal(await scheduled.locator(".chat-scheduled-markdown.folded").count(), 0);
  await scheduled.getByRole("button", { name: "Show less" }).click();
  const own = page.locator(".chat-user .chat-bubble").getByText("acceptance: create owned schedule");
  await own.waitFor();
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    if (width === 304) await page.getByRole("separator", { name: "Collapse chats" }).press("Enter");
    await scheduled.evaluate(element => element.scrollIntoView({ block: "start" }));
    assert.deepEqual(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".chat-scheduled")), []);
    await page.screenshot({ path: join(args.evidence, `scheduled-message-${width}.png`) });
    if (width === 304) await page.getByRole("separator", { name: "Show chats" }).press("Enter");
  }
  await page.setViewportSize(previous);
  record("schedule-run-leaves-one-durable-final-report");
  record("journey-scheduled-work");
  await finishJourney("scheduled-work", owner);
}

if (cronOnly) {
	const created = (await json(`http://127.0.0.1:${appPort}/api/sessions`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": (await state()).mutation_token }, body: JSON.stringify({ agent_id: "agent_b" }) })).session;
	const send = async (text) => {
		const prior = (await sessionEvents(created.id)).filter((event) => event.type === "run.stopped").length;
		await json(`http://127.0.0.1:${appPort}/api/message`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ session_id: created.id, text }) });
		for (const deadline = Date.now() + 20000; Date.now() < deadline;) {
			if ((await sessionEvents(created.id)).filter((event) => event.type === "run.stopped").length > prior) return;
			await sleep(50);
		}
		throw new Error(`watch driver did not finish: ${text}`);
	};
	const runJob = async (name) => {
		const job = JSON.parse(await readFile(join(profileData, "cron", "jobs.json"), "utf8")).find((item) => item.name === name);
		assert.ok(job, `${name} must exist`);
		const folder = join(profileData, "cron", "output", job.id), before = (await readdir(folder).catch(() => [])).length;
		await send(`acceptance: run watch job ${name}`);
		for (const deadline = Date.now() + 20000; Date.now() < deadline;) {
			const names = await readdir(folder).catch(() => []);
			if (names.length > before) {
				const output = await readFile(join(folder, names.sort().at(-1)), "utf8").catch(() => "");
				if (output.trim()) return output;
			}
			await sleep(50);
		}
		throw new Error(`${name} did not run`);
	};
	const scheduledReply = async (name) => {
		const scheduled = (await sessionEvents(created.id)).findLast(event => event.type === "message.appended" && event.data?.message?.role === "user" && event.data?.message?.content?.startsWith(name + "\n\n"));
		assert.ok(scheduled?.run_id, `${name} must run in the owner chat`);
		const { chat } = await json(`http://127.0.0.1:${appPort}/api/sessions/${created.id}/history`);
		return chat.filter(entry => entry.run_id === scheduled.run_id && entry.type === "agent" && entry.done).map(entry => entry.text).join("\n");
	};
	await send("acceptance: ledger grocery");
	const ledgerState = join(profileData, "skill-state", "ledger"), ledgerPath = join(ledgerState, "ledger.jsonl"), ledgerCSV = join(ledgerState, "ledger.csv");
	await waitFileContains(ledgerPath, '"Fixture tofu"');
	await send("acceptance: ledger hardware");
	const rows = (await readFile(ledgerPath, "utf8")).trim().split("\n").map(JSON.parse);
	assert.equal(rows.length, 11);
	assert.equal(rows.filter((row) => row.category === "food" && row.use_by).length, 7);
	assert.equal(rows.filter((row) => row.category !== "food" && row.use_by === null).length, 3);
	assert.deepEqual(Object.keys(JSON.parse(await readFile(join(ledgerState, "items.json"), "utf8"))), ["Fixture tofu"]);
	const ledgerJobs = JSON.parse(await readFile(join(profileData, "cron", "jobs.json"), "utf8")).filter((job) => job.name === "ledger daily");
	assert.equal(ledgerJobs.length, 1);
	assert.equal(ledgerJobs[0].schedule, "every day at 8am");
	assert.equal(ledgerJobs[0].repeating, true);
	assert.equal((await readFile(ledgerCSV, "utf8")).trim().split("\n").length, 12);
	record("included-ledger-intake-scripted-2xg");
	const dailyRows = [
		...ledgerGroceryRows,
		{ item: "Fixture untouched", qty: 1, unit: "bag", price: 5, store: "Fixture Market", bought: "2026-10-08", category: "food", use_by: "2026-11-20", source: "paste" },
		{ item: "Fixture fine", qty: 1, unit: "bag", price: 5, store: "Fixture Market", bought: "2026-11-01", category: "food", use_by: "2026-11-20", source: "paste" },
		{ item: "Fixture old brush", qty: 1, unit: "each", price: 5, store: "Fixture Hardware", bought: "2026-09-20", category: "household", use_by: null, source: "paste" },
	];
	await writeFile(ledgerPath, ledgerJSONL(dailyRows));
	await writeFile(join(ledgerState, "bills.json"), JSON.stringify({ "Fixture rent": { due_day: 4 }, "Fixture paid": { due_day: 4, last_paid: "2026-11-01" } }));
	ledgerDailyCase = "due"; ledgerDailyRuns = 0;
	const ledgerNotices = () => notificationPosts.filter(post => JSON.stringify(post).includes("ledger daily"));
	const noticesBefore = ledgerNotices().length, firstDaily = await runJob("ledger daily");
	assert.match(firstDaily, /^ledger: 1 expiring, 1 untouched, 1 bills due/m);
	assert.match(firstDaily, /Fixture chicken.*Fixture rent due/s);
	assert.doesNotMatch(firstDaily, /Fixture old brush|Fixture paid/);
	assert.ok(firstDaily.trim().split("\n").length <= 8);
	const secondDaily = await runJob("ledger daily");
	assert.doesNotMatch(secondDaily, /still have/);
	for (const deadline = Date.now() + 5000; Date.now() < deadline && ledgerNotices().length < noticesBefore + 2;) await sleep(50);
	assert.equal(ledgerNotices().length, noticesBefore + 2);
	assert.match(JSON.stringify(ledgerNotices().at(-2)), /ledger: 1 expiring.*Fixture chicken/s);
	assert.match(await scheduledReply("ledger daily"), /ledger: 1 expiring.*Fixture chicken.*Fixture rent due/s);
	ledgerDailyCase = "silent";
	assert.equal((await runJob("ledger daily")).trim(), "NOTHING NEW");
	assert.equal(ledgerNotices().length, noticesBefore + 2);
	await writeFile(ledgerCSV, "item,qty,unit,price,store,bought,category,use_by,status\nFixture expired,1,each,2,Fixture Market,2026-10-20,food,2026-10-25,\n");
	ledgerDailyCase = "gone";
	assert.equal((await runJob("ledger daily")).trim(), "NOTHING NEW");
	assert.match(await readFile(ledgerCSV, "utf8"), /2026-10-25,gone/);
	record("included-ledger-daily-scripted-2xg");
	await writeFile(ledgerCSV, `item,qty,unit,price,store,bought,category,use_by,status\n${ledgerCSVRows(ledgerGroceryRows)}\n`);
	const installedLedgerSkill = await readFile(join(profileData, "skills", ".included", "ledger", "SKILL.md"), "utf8");
	assert.match(installedLedgerSkill, /^## Mail$/m);
	await send("acceptance: ledger mail");
	const mailRows = (await readFile(ledgerPath, "utf8")).trim().split("\n").map(JSON.parse).filter((row) => row.source === "mail");
	assert.equal(mailRows.length, 5);
	assert.deepEqual(new Set(mailRows.map((row) => row.message_id)), new Set(["mail-order"]));
	assert.deepEqual(JSON.parse(await readFile(join(ledgerState, "bills.json"), "utf8"))["Fixture utility"], { amount: 42, due_day: 15, notes: "mail:mail-bill" });
	assert.equal((await readFile(ledgerCSV, "utf8")).trim().split("\n").length, 14);
	await send("acceptance: ledger mail");
	assert.equal((await readFile(ledgerPath, "utf8")).trim().split("\n").filter((line) => JSON.parse(line).source === "mail").length, 5);
	const mailEvents = await sessionEvents(created.id);
	assert.match(JSON.stringify(mailEvents), /ledger: filed 5 from mail/);
	assert.equal(mailEvents.filter((event) => event.type === "tool.result" && event.data?.call_id === "ledger-mail-append").length, 1);
	await send("acceptance: ledger no gmail");
	const absentEvents = await sessionEvents(created.id);
	const absentStart = absentEvents.findLastIndex((event) => event.type === "message.appended" && JSON.stringify(event.data).includes("acceptance: ledger no gmail"));
	assert.equal(absentEvents.slice(absentStart).filter((event) => event.type === "tool.result" && event.data?.name === "call_service").length, 0);
	await openSettings();
	await page.locator('.settings-nav [data-id="credentials"]').click();
	const gmailConnector = page.locator('[data-action="connector-edit"][data-id="gmail"]');
	await gmailConnector.waitFor({ state: "visible" });
	await gmailConnector.click();
	assert.equal(await page.locator("#connector-name").inputValue(), "gmail");
	assert.equal(await page.locator("#connector-methods").inputValue(), "GET");
	await page.setViewportSize({ width: 1024, height: 768 });
	await captureWithMasks(page, join(args.evidence, "captures", "gmail-connector-get-only.png"));
	await page.setViewportSize({ width: 1250, height: 975 });
	await page.locator('[data-action="connector-cancel"]').click();
	record("included-ledger-mail-scripted-2xi");
	for (const [request, expected] of [["meals", /rice.*chicken.*sauce.*peas/i], ["price", /milk.*change/i], ["spend", /total: 25/i], ["have", /food:.*household:.*other:/s], ["bill", /rent due/i]]) {
		await send(`acceptance: ledger ${request}`);
		assert.match(JSON.stringify(await sessionEvents(created.id)), expected);
	}
	record("included-ledger-queries-and-csv-scripted-2xg");
	await send("acceptance: price-watch start");
	const priceState = join(profileData, "skill-state", "price-watch", "chair.json");
	await waitFileContains(priceState, '"target":900');
	assert.equal(JSON.parse(await readFile(join(profileData, "cron", "jobs.json"), "utf8")).filter((job) => job.name === "price-watch chair").length, 1);
	assert.match(await runJob("price-watch chair"), /NOTHING NEW/);
	assert.equal(notificationPosts.filter((post) => JSON.stringify(post).includes("price-watch chair")).length, 0);
	watchPrice = 900;
	assert.match(await runJob("price-watch chair"), /900 USD/);
	for (const deadline = Date.now() + 5000; Date.now() < deadline && !notificationPosts.some((post) => JSON.stringify(post).includes("watch-price"));) await sleep(50);
	const priceNotices = notificationPosts.filter((post) => JSON.stringify(post).includes("price-watch chair"));
	assert.equal(priceNotices.length, 1);
	assert.match(JSON.stringify(priceNotices[0]), /900 USD/);
	assert.match(JSON.stringify(priceNotices[0]), /watch-price/);
	assert.match(await scheduledReply("price-watch chair"), /900 USD/);
	assert.match(await runJob("price-watch chair"), /NOTHING NEW/);
	assert.equal(notificationPosts.filter((post) => JSON.stringify(post).includes("price-watch chair")).length, 1);
	const beforeMissingJobs = JSON.parse(await readFile(join(profileData, "cron", "jobs.json"), "utf8")).length;
	await send("acceptance: price-watch missing");
	assert.equal((await readdir(join(profileData, "skill-state", "price-watch"))).length, 1);
	assert.equal(JSON.parse(await readFile(join(profileData, "cron", "jobs.json"), "utf8")).length, beforeMissingJobs);
	record("included-price-watch-scripted-end-to-end");
	await send("acceptance: page-watch start");
	await waitFileContains(join(profileData, "skill-state", "page-watch", "release.json"), '"value":"waiting"');
	assert.match(await runJob("page-watch release"), /NOTHING NEW/);
	assert.equal(notificationPosts.filter((post) => JSON.stringify(post).includes("page-watch release")).length, 0);
	watchPhrase = "released";
	assert.match(await runJob("page-watch release"), /released appeared/);
	for (const deadline = Date.now() + 5000; Date.now() < deadline && !notificationPosts.some((post) => JSON.stringify(post).includes("page-watch release"));) await sleep(50);
	assert.equal(notificationPosts.filter((post) => JSON.stringify(post).includes("page-watch release")).length, 1);
	record("included-page-watch-scripted-end-to-end");
	await json(`http://127.0.0.1:${appPort}/api/message`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ session_id: created.id, text: "acceptance: create real-clock cron jobs" }) });
	await waitFileContains(join(profileData, "cron", "jobs.json"), "Real clock silent", 20000);
	const jobs = JSON.parse(await readFile(join(profileData, "cron", "jobs.json"), "utf8")).filter((job) => job.name.startsWith("Real clock "));
	assert.equal(jobs.length, 2, "the chat must create exactly two jobs");
	const loud = jobs.find((job) => job.name === "Real clock loud"), quiet = jobs.find((job) => job.name === "Real clock silent");
	assert.ok(loud?.id && quiet?.id, "both named jobs must be durable before the clock fires");
	const deadline = Date.now() + 150000;
	let loudOutput = "", quietOutput = "";
	while (Date.now() < deadline && (!loudOutput || !quietOutput)) {
		for (const [job, assign] of [[loud, (value) => { loudOutput = value; }], [quiet, (value) => { quietOutput = value; }]]) {
			const folder = join(profileData, "cron", "output", job.id);
			for (const name of await readdir(folder).catch(() => [])) assign(await readFile(join(folder, name), "utf8"));
		}
		if (!loudOutput || !quietOutput) await sleep(250);
	}
	assert.match(loudOutput, /REAL CLOCK LOUD ANSWER/);
	assert.match(quietOutput, /\[SILENT\]/);
	assert.equal(loud.owner?.id, created.id);
	assert.equal(quiet.owner?.id, created.id);
	assert.match(await scheduledReply("Real clock loud"), /REAL CLOCK LOUD ANSWER/);
	const { chat: ownerChat } = await json(`http://127.0.0.1:${appPort}/api/sessions/${created.id}/history`);
	assert.ok(!ownerChat.some(entry => entry.text?.includes("REAL CLOCK QUIET ANSWER")), "the silent answer must stay out of its owner's transcript");
	assert.ok(!(await sessionEvents()).some(event => event.type === "session.created" && event.data?.created_by === "scheduled"), "jobs must not create another chat");
	for (const limit = Date.now() + 5000; Date.now() < limit && !notificationPosts.some((post) => JSON.stringify(post).includes("Real clock loud"));) await sleep(50);
	const loudNotices = notificationPosts.filter((post) => JSON.stringify(post).includes("Real clock loud"));
	assert.equal(loudNotices.length, 1, "the loud job must send exactly one notice");
	assert.match(JSON.stringify(loudNotices[0]), /REAL CLOCK LOUD ANSWER/, "the notice must carry the scheduled answer");
	assert.doesNotMatch(JSON.stringify(loudNotices[0]), /Scheduled chat folder/, "the answer replaces the Scheduled-folder sentence");
	assert.equal(notificationPosts.filter((post) => JSON.stringify(post).includes("Real clock silent")).length, 0, "the silent job must send no notice");
	assert.deepEqual(JSON.parse(await readFile(join(profileData, "cron", "jobs.json"), "utf8")).filter((job) => job.name.startsWith("Real clock ")), [], "both one-shot jobs must be removed");
	record("cron-real-clock-loud-and-silent");
	record("journey-scheduled-work");
	await finishJourney("scheduled-work", created.id);
}

// Item 2ev: a page stamped by another build reloads itself once and then runs
// the current shell. The first response for the proof URL is a stale copy (the
// current document carrying an earlier build id), standing in for a cached page.
{
  const serverBuild = runtimeState.build?.executable_sha256;
  assert.ok(serverBuild, "server must report its executable hash");
  const documentResponse = await fetch(`http://127.0.0.1:${appPort}/chat`);
  assert.equal(documentResponse.headers.get("cache-control"), "no-store", "the document must never be stored");
  const current = await documentResponse.text();
  assert.ok(current.includes(`<meta name="agentb-build" content="${serverBuild}">`), "the document must carry the serving build");
  const assetResponse = await fetch(`http://127.0.0.1:${appPort}/static/~${serverBuild.slice(0, 12)}/js/build-check.js`);
  assert.equal(assetResponse.headers.get("cache-control"), "no-cache", "assets must be revalidated");
  assert.ok(current.includes(`"/static/~${serverBuild.slice(0, 12)}/js/build-check.js"`), "asset URLs must carry the build id");
  const stale = current.replace(`content="${serverBuild}"`, `content="0000000000000000000000000000000000000000000000000000000000000000"`);
  const proofURL = `http://127.0.0.1:${appPort}/chat?build-proof=1`;
  // The shell may add ?session= before it reloads, so match the proof marker, not the exact URL.
  const isProof = (url) => url.pathname === "/chat" && url.searchParams.get("build-proof") === "1";
  let served = 0;
  await page.route(isProof, async (route) => {
    served += 1;
    if (served === 1) await route.fulfill({ status: 200, contentType: "text/html; charset=utf-8", body: stale });
    else await route.continue();
  });
  await page.goto(proofURL);
  await browser.wait(`document.querySelector('meta[name="agentb-build"]')?.content === ${JSON.stringify(serverBuild)}`, "stale page reloaded to the current build", 15000);
  await browser.wait(`document.querySelector('#chat-task:enabled') && document.querySelector('#chat-composer > .chat-welcome')`, "current shell after the reload");
  await sleep(1500);
  await page.unroute(isProof);
  assert.equal(served, 2, "exactly one automatic reload");
  record("stale-build-page-reloads-once");

  // A window left open across an upgrade: the snapshot its reconnected stream
  // receives names another build, and the page reloads.
  const reloaded = page.waitForEvent("load", { timeout: 15000 });
  await page.evaluate(async () => {
    const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    const current = await fetch("/api/state", { cache: "no-store" }).then((response) => response.json());
    bus.reduce({ type: "snapshot", data: { ...current, build: { ...current.build, executable_sha256: "f".repeat(64) } } });
  }).catch(() => {});
  await reloaded;
  await browser.wait(`document.querySelector('#chat-task:enabled') && document.querySelector('#chat-composer > .chat-welcome')`, "current shell after the snapshot-driven reload");
  record("open-page-reloads-on-new-build-snapshot");
}

if (realModel) {
  await setTask("Reply with the exact words REAL MODEL ACCEPTANCE OK.");
  await waitProjectedChatText((await state()).active, "REAL MODEL ACCEPTANCE OK", "real model answer", 120000);
  record("real-model-answer");
} else {
  if (args["w7-only"] === "true") {
    const beforeMove = await state();
    const migrated = Object.values(beforeMove.sessions).find((item) => item.workspace_dir?.startsWith(join(profileData, "chats")));
    assert.ok(migrated, "copied real root must expose a migrated chat");
    const chatRoot = beforeMove.chat_root, explorerFolder = join(chatRoot, "W7 Explorer");
    await mkdir(explorerFolder, { recursive: true });
    const movedPath = join(explorerFolder, migrated.workspace_dir.split(/[\\/]/).at(-1));
    const keptPath = join(migrated.workspace_dir, "w7-kept.txt");
    await writeFile(keptPath, "keep");
    await rename(migrated.workspace_dir, movedPath);
    for (const deadline = Date.now() + 5000; Date.now() < deadline && (await state()).sessions[migrated.id]?.workspace_dir !== movedPath;) await sleep(40);
    assert.equal((await state()).sessions[migrated.id]?.workspace_dir, movedPath, "filesystem move did not reach the watcher");
    const listing = (await readdir(chatRoot, { recursive: true })).sort();
    await writeFile(join(args.evidence, "w7-chats-directory-listing.txt"), listing.join("\n") + "\n");
    console.log(`W7 EXPLORER PATH: ${chatRoot}`);
    console.log(listing.join("\n"));
    await page.goto(`http://127.0.0.1:${appPort}/chat?session=${migrated.id}`);
    // item 346: the sidebar groups by working folder and category, not by where
    // the chat is stored; a chat moved in Explorer keeps its row and identity
    const explorerRow = page.locator(`.chat-list > .chat-list-folder .chat-list-row[data-session="${migrated.id}"]`);
    await explorerRow.waitFor({ state: "visible" });
    await openSettings();
    assert.equal(await clickText(".settings-nav button", "Storage"), true);
    await page.locator(".delete-all-chats").click();
    await page.locator("[data-card=confirm]").getByRole("button", { name: "Delete", exact: true }).click();
    for (let attempt = 0; attempt < 200 && Object.keys((await state()).sessions).length; attempt++) await sleep(50);
    assert.equal(Object.keys((await state()).sessions).length, 0);
    assert.equal(await readFile(join(movedPath, "w7-kept.txt"), "utf8"), "keep");
    record("real-root-migrate-filesystem-move-menu-delete-all");
    process.stdout.write(`CHAT ACCEPTANCE PASS ${Date.now() - startedAt} ms\n`); await edgeContext?.close(); terminateChildren(); await stopFake(); process.exit(0);
  }
  await page.locator(".chat-list-new").click();
  let snapshot;
  await browser.wait(`Boolean(new URLSearchParams(location.search).get('session'))`, "new session selected");
  record("chat-list-new-chat-idle");
  await page.locator("#chat-composer > .chat-welcome").waitFor({ state: "visible" });
  snapshot = await state();
  let sessionID = await browser.evaluate(`new URLSearchParams(location.search).get('session')`);
  const session = snapshot.sessions[sessionID];
  assert.equal(session?.id, sessionID, "selected new chat must exist in the server snapshot");
  assert.equal(session?.scratch, true);
  assert.ok(session?.workspace_dir.startsWith(join(profileData, "chats")), "new chat must live under chats");
  await browser.wait(`document.querySelector('#chat-agent-choice .chat-agent-choice-name')?.innerText === 'agent_b'`, "agent name beside the composer");
  assert.match(await page.locator("#chat-agent-choice").getAttribute("aria-label"), /^Agent · agent_b · /); // item 3bz: the model beside it
  record("new-chat");

  const fixtureSessionID = sessionID;
	if (skillOnly) {
		const stored = join(profileData, "skills", "report-kit");
		replacementSkillSource = join(bound, "replacement-skill");
		invalidSkillSource = join(bound, "not-a-skill");
		await mkdir(stored, { recursive: true });
		await writeFile(join(stored, "SKILL.md"), "---\nname: report-kit\ndescription: Old acceptance skill.\n---\nold\n");
		await writeFile(join(stored, "old-only.txt"), "old\n");
		await mkdir(replacementSkillSource, { recursive: true });
		await mkdir(invalidSkillSource, { recursive: true });
		await writeFile(join(replacementSkillSource, "SKILL.md"), "---\nname: report-kit\ndescription: New acceptance skill.\n---\nnew\n");
		await writeFile(join(replacementSkillSource, "new-only.txt"), "new\n");
		await page.setViewportSize({ width: 1280, height: 860 });
		await setTask("acceptance: invalid skill proposal");
		const refused = await waitEvent(sessionID, (event) => event.type === "message.appended" && event.data?.message?.role === "tool" && String(event.data.message.content || "").includes("SKILL.md is missing"), "invalid skill refusal");
		assert.match(refused.data.message.content, new RegExp(invalidSkillSource.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
		assert.equal(await page.locator("#chat-pending-approval .approval-card").count(), 0);
		await setTask("acceptance: read invalid skill reason");
		await waitProjectedChatText(sessionID, "INVALID SKILL REASON SEEN", "invalid skill reason reached next request");
		const before = await readFile(join(stored, "SKILL.md"), "utf8");
		await setTask("acceptance: replace skill proposal");
		const required = await waitEvent(sessionID, (event) => event.type === "approval.required" && event.data?.name === "Replace skill report-kit?", "replace skill card");
		const card = page.locator("#chat-pending-approval .approval-card");
		await card.waitFor({ state: "visible" });
		assert.match(await card.innerText(), /Replace skill report-kit\?/);
		await mkdir(join(args.evidence, "captures"), { recursive: true });
		await card.locator(".approval-command-more").click();
		assert.match(await card.innerText(), /New acceptance skill/);
		assert.equal(await readFile(join(stored, "SKILL.md"), "utf8"), before, "skill changed before approval");
		for (const size of [{ width: 304, height: 254 }, { width: 1280, height: 860 }, { width: 1920, height: 1080 }]) {
			await page.setViewportSize(size);
			const layout = await card.evaluate((node) => {
				const box = node.getBoundingClientRect();
				const horizontal = [...document.querySelectorAll("*")].filter((item) => item.checkVisibility?.() && item.scrollWidth > item.clientWidth + 1 && /^(auto|scroll|overlay)$/.test(getComputedStyle(item).overflowX)).map((item) => item.id || item.className || item.tagName);
				return { left: box.left, right: box.right, width: innerWidth, cardHorizontal: node.scrollWidth > node.clientWidth + 1, horizontal };
			});
			assert.ok(layout.left >= 0 && layout.right <= layout.width + 1 && !layout.cardHorizontal && layout.horizontal.length === 0, JSON.stringify({ size, layout }));
			if (size.width === 304) {
				const edge = page.locator('[aria-label="Collapse chats"]');
				const open = await edge.isVisible();
				if (open) await edge.press("Enter");
				await captureWithMasks(page, join(args.evidence, "captures", "skill-replace-card-304.png"));
				if (open) await page.locator('[aria-label="Show chats"]').press("Enter");
			}
		}
		await page.setViewportSize({ width: 1280, height: 860 });
		await captureWithMasks(page, join(args.evidence, "captures", "skill-replace-card.png"));
		await clickPendingApproval("Allow once", required.data.call_id);
		await waitEvent(sessionID, (event) => event.seq > required.seq && event.type === "run.stopped" && event.data?.reason === "done", "replace skill run done");
		assert.match(await readFile(join(stored, "SKILL.md"), "utf8"), /New acceptance skill/);
		await assert.rejects(stat(join(stored, "old-only.txt")));
		assert.equal(await readFile(join(stored, "new-only.txt"), "utf8"), "new\n");
		assert.equal((await json(`http://127.0.0.1:${appPort}/api/config`)).skills["report-kit"].enabled, false);
		await setTask("acceptance: make a skill");
		const added = await waitEvent(sessionID, (event) => event.type === "approval.required" && event.data?.name === "Add skill fixture-skill?", "operator-folder skill card");
		assert.match(await readFile(join(operatorSkillDraftSource, "SKILL.md"), "utf8"), /Drafts a fixture report/);
		const draftCard = page.locator("#chat-pending-approval .approval-card");
		await draftCard.waitFor({ state: "visible" });
		await draftCard.screenshot({ path: join(args.evidence, "captures", "skill-add-card-closed.png") });
		await draftCard.locator(".approval-command-more").click();
		await draftCard.screenshot({ path: join(args.evidence, "captures", "skill-add-card-open.png") });
		await clickPendingApproval("Allow once", added.data.call_id);
		await waitEvent(sessionID, (event) => event.seq > added.seq && event.type === "run.stopped" && event.data?.reason === "done", "operator-folder skill added");
		await page.reload();
		await openSettings();
		const settingsPicker = page.locator('#settings-section-picker');
		if (await settingsPicker.isVisible()) await settingsPicker.selectOption('agents');
		else await page.locator('.settings-nav [data-id="agents"]').click();
		await page.locator('[data-agent-skills="agent_b"]').click();
		await page.locator('.agent-capability-menu:not([hidden])').getByRole("switch", { name: "fixture-skill", exact: true }).waitFor({ state: "visible" });
		await captureWithMasks(page, join(args.evidence, "captures", "skill-settings-row.png"));
		record("last-line-skill-replace-card-2u9");
		record("journey-skills");
		await finishJourney("skills", sessionID);
	}
	if (chatManagementOnly) {
		const bulkBusy = (await json(`http://127.0.0.1:${appPort}/api/sessions`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": (await state()).mutation_token }, body: JSON.stringify({ agent_id: "agent_b" }) })).session;
		const beforeBulk = await state(), bulkCount = Object.keys(beforeBulk.sessions).length;
		const bulkKept = join(beforeBulk.sessions[bulkBusy.id].workspace_dir, "bulk-kept.txt"); await writeFile(bulkKept, "keep");
		await page.goto(`http://127.0.0.1:${appPort}/chat?session=${bulkBusy.id}`); await openSettings(); assert.equal(await clickText(".settings-nav button", "Storage"), true);
		await json(`http://127.0.0.1:${appPort}/api/message`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ session_id: bulkBusy.id, text: "acceptance: bulk hold" }) });
		for (let attempt = 0; attempt < 100 && (await state()).sessions[bulkBusy.id].run.status !== "running"; attempt++) await sleep(10);
		assert.equal((await state()).sessions[bulkBusy.id].run.status, "running");
		await page.locator(".delete-all-chats").click(); await page.locator("[data-card=confirm]").getByRole("button", { name: "Delete", exact: true }).click(); await browser.wait(`document.querySelector('.settings-content')?.innerText.includes('is running')`, "bulk delete names running chat");
		assert.equal(Object.keys((await state()).sessions).length, bulkCount);
		await json(`http://127.0.0.1:${appPort}/api/stop`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": (await state()).mutation_token }, body: JSON.stringify({ session_id: bulkBusy.id }) });
		await waitEvent(bulkBusy.id, (event) => event.type === "run.stopped", "bulk-delete fixture stopped");
		await page.locator(".delete-all-chats").click(); await page.locator("[data-card=confirm]").getByRole("button", { name: "Delete", exact: true }).click(); for (let attempt = 0; attempt < 100 && Object.keys((await state()).sessions).length; attempt++) await sleep(50);
		assert.equal(Object.keys((await state()).sessions).length, 0); await assert.rejects(readFile(bulkKept, "utf8"));
		await page.locator("#chat-composer > .chat-welcome").waitFor({ state: "visible" });
		await browser.wait("document.querySelectorAll('.chat-list-row[data-session]').length === 0", "bulk delete rendered no chat rows");
		assert.equal(await page.locator("#chat-task").isEnabled(), true); assert.equal(await page.locator("#chat-send").isEnabled(), true);
		await page.screenshot({ path: join(args.evidence, "2sc-no-chats.png") });
		await page.locator("#settings-page").getByTitle("Close").click();
		await page.locator("#settings-page").waitFor({ state: "hidden" });
		const createAndAnswer = async (message) => {
			await page.locator(".chat-list-new").click();
			await browser.wait(`Boolean(new URLSearchParams(location.search).get('session'))`, "new chat after deletion");
			const id = new URL(page.url()).searchParams.get("session");
			const beforeRun = (await sessionEvents(id)).at(-1)?.seq || 0;
			await page.locator("#chat-task").fill(message); await page.locator("#chat-send").click();
			await waitProjectedChatText(id, "Acceptance response.", "new chat after deletion answered");
			await waitEvent(id, (event) => event.seq > beforeRun && event.type === "run.stopped", "new chat after deletion stopped");
			assert.equal(await page.locator("#app-shell").getAttribute("data-error"), null);
			return id;
		};
		const firstAfterDelete = await createAndAnswer("acceptance: new after delete all");
		const deleteOne = async (id) => {
			await page.locator(`[data-session="${id}"]`).hover(); await page.locator(`[data-session="${id}"] .chat-list-more`).click();
			await page.locator(`[data-session="${id}"] .chat-list-menu-action.alarm`).click(); await page.locator("[data-card=confirm]").getByRole("button", { name: "Delete", exact: true }).click();
			await browser.wait(`!document.querySelector('[data-session="${id}"]')`, "open chat deleted");
		};
		await deleteOne(firstAfterDelete); await createAndAnswer("acceptance: new after open delete");
		const open = await page.locator(".chat-list-row.selected").first().getAttribute("data-session"); await deleteOne(open);
		await page.locator("#chat-task").fill("acceptance: first message creates chat"); await page.locator("#chat-send").click();
		await browser.wait(`document.querySelectorAll('.chat-list-row[data-session]').length === 1`, "first message made one chat");
		const messageChat = await page.locator(".chat-list-row.selected").first().getAttribute("data-session"); await waitProjectedChatText(messageChat, "Acceptance response.", "first message answered");
		record("settings-delete-all-new-chat-open-delete-and-first-message-2sc");
		await waitEvent(messageChat, (event) => event.type === "run.stopped", "first message run stopped");
		await verifyChatFolders(messageChat);
		record("journey-chat-management");
		await finishJourney("chat-management", messageChat);
	}
  await setTask("acceptance: scratch file");
  await waitProjectedChatText(sessionID, "SCRATCH FILE COMPLETE", "scratch file tool");
  assert.equal(await readFile(join(session.workspace_dir, "scratch-proof.txt"), "utf8"), "scratch tool passed\n");
  record("scratch-chat-title-and-file-tool");

  await writeFile(join(session.workspace_dir, "notes.txt"), "12:34:56 fixture\n");
  const beforeClockSearch = (await sessionEvents(sessionID)).at(-1)?.seq || 0;
  await setTask("acceptance: clock search"); await waitProjectedChatText(sessionID, "CLOCK SEARCH COMPLETE", "clock search completed"); await page.getByText("CLOCK SEARCH COMPLETE", { exact: true }).waitFor({ state: "visible" });
  const clockEvents = (await sessionEvents(sessionID)).filter((event) => event.seq > beforeClockSearch), clockResult = clockEvents.find((event) => event.type === "tool.result" && event.data?.call_id === "clock-search");
  assert.equal(clockEvents.some((event) => event.type === "approval.required"), false); assert.equal(clockResult?.data?.ok, true);
  await openStepFoldIfDrawn();
  await page.locator('[data-entry-key="tool:clock-search"] .tool-tick').waitFor({ state: "visible" }); record("clock-search-runs-without-drive-card-2ts");

  await loopSteer(sessionID);

  if (args["2rv-only"] === "true") {
    const created = [], mutation = (await state()).mutation_token;
    for (let index = 0; index < 40; index++) created.push((await json(`http://127.0.0.1:${appPort}/api/sessions`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": mutation }, body: JSON.stringify({ agent_id: "agent_b" }) })).session.id);
    const tree = (body) => page.evaluate(async (value) => (await import(new URL("/static/js/bus.js", location.href).href)).api("/api/chats/tree", value), body);
    // Item 2xs (08d8f51) caps Recent at twenty; pinned rows retain this overflow proof.
    for (const id of [...created, sessionID]) await tree({ action: "pin", id, pinned: true });
    for (const folder of ["Alpha", "Beta", "Gamma"]) await tree({ action: "add", name: folder });
    for (let index = 0; index < 3; index++) for (let attempt = 0; attempt < 40; attempt++) { try { await tree({ action: "move", id: created[index], folder: ["Alpha", "Beta", "Gamma"][index] }); break; } catch (error) { if (attempt === 39) throw error; await sleep(50); } }
    await page.reload(); await page.waitForFunction(() => document.querySelectorAll(".chat-list-row[data-session]").length >= 40); await page.locator(".chat-list-folder").evaluateAll((folders) => folders.forEach((folder) => { folder.open = true; }));
    await page.setViewportSize({ width: 1280, height: 860 }); const row = page.locator(`.chat-list-row[data-session="${sessionID}"]`), name = row.locator(".chat-list-name"), more = row.locator(".chat-list-more"), list = page.locator(".chat-list");
    const nameRect = () => name.evaluate((node) => { const box = node.getBoundingClientRect(); return { left: box.left, right: box.right }; });
    const waitMore = (visibility) => page.waitForFunction(({ id, visibility }) => { const control = document.querySelector(`.chat-list-row[data-session="${id}"] .chat-list-more`); return control && getComputedStyle(control).visibility === visibility; }, { id: sessionID, visibility });
    await page.mouse.move(500, 16); await waitMore("hidden"); const restRect = await nameRect(); await row.hover(); await waitMore("visible"); const hoverRect = await nameRect(); await name.focus(); await waitMore("visible"); const focusRect = await nameRect(); await more.click(); await waitMore("visible"); const menuRect = await nameRect(); assert.deepEqual([hoverRect, focusRect, menuRect], [restRect, restRect, restRect]); await page.keyboard.press("Escape");
    const scrollbar = () => list.evaluate((node) => { const base = getComputedStyle(node), bar = getComputedStyle(node, "::-webkit-scrollbar"), thumb = getComputedStyle(node, "::-webkit-scrollbar-thumb"), transcript = getComputedStyle(document.querySelector("#chat-log")); return { width: bar.width, colors: base.scrollbarColor, thumb: thumb.backgroundColor, transcript: transcript.scrollbarColor, right: [...node.querySelectorAll(".chat-list-name")].map((item) => item.getBoundingClientRect().right) }; });
    await page.mouse.move(500, 16); await sleep(1500); const rest = await scrollbar(); await list.hover(); const hover = await scrollbar(); await page.mouse.move(500, 16); await list.dispatchEvent("wheel", { deltaY: 80 }); const scrolling = await scrollbar(); assert.equal(rest.width, "6px"); assert.match(rest.thumb, /rgba\(0, 0, 0, 0\)/); assert.equal(hover.colors, hover.transcript); assert.deepEqual([hover.right, scrolling.right], [rest.right, rest.right]); await sleep(1500); assert.equal(await list.evaluate((node) => node.classList.contains("scrolling")), false);
    assert.equal(await page.locator(".chat-list-new").count(), 1); assert.equal(await page.locator(".chat-list-new").getAttribute("aria-label"), "New chat"); assert.equal(await page.locator(".chat-list-new").innerText(), "");
    const tight = await page.evaluate(() => { const list = document.querySelector(".chat-list"); list.scrollTop = 0; const rowHeight = document.querySelector(".chat-list-row[data-session]").getBoundingClientRect().height, after = Math.floor(list.clientHeight / rowHeight), before = Math.floor(list.clientHeight / 28); document.documentElement.style.setProperty("--chat-size", "18px"); const boxes = [...document.querySelectorAll(".chat-list-row[data-session]")].map((row) => { const outer = row.getBoundingClientRect(), inner = row.querySelector(".chat-list-name").getBoundingClientRect(); return { top: outer.top, bottom: outer.bottom, height: outer.height, innerTop: inner.top, innerBottom: inner.bottom }; }).filter((box) => box.height > 0).sort((a, b) => a.top - b.top); document.documentElement.style.removeProperty("--chat-size"); return { before, after, rowHeight, largestWhole: boxes.every((box, index) => box.innerTop >= box.top && box.innerBottom <= box.bottom && (!boxes[index + 1] || box.bottom <= boxes[index + 1].top)) }; }); assert.ok(tight.after >= tight.before * 4 / 3 && tight.largestWhole, JSON.stringify(tight));
    const evidence = join(args.evidence, "2s7-chat-list"), header = []; await mkdir(evidence, { recursive: true });
    for (const width of [304, 1280, 1920]) { const height = width === 304 ? 860 : 1080; await page.setViewportSize({ width, height }); await row.evaluate((node) => { document.activeElement?.blur(); node.classList.remove("menu-open"); node.querySelector(".chat-list-row-menu").hidden = true; }); assert.equal(await row.locator(".chat-list-row-menu").isHidden(), true); await page.mouse.move(width - 8, 16); header.push(await page.evaluate(() => { const connection = document.querySelector(".shell-session-title"); return { width: innerWidth, whole: connection.scrollWidth <= connection.clientWidth, title: connection.title }; })); await page.screenshot({ path: join(evidence, `${width}-rest.png`) }); await page.locator(".chat-list-folder > summary").first().hover(); await page.screenshot({ path: join(evidence, `${width}-folder-hover.png`) }); await row.hover(); await page.screenshot({ path: join(evidence, `${width}-row-hover.png`) }); await page.mouse.move(width - 8, 16); await list.dispatchEvent("wheel", { deltaY: 80 }); await page.screenshot({ path: join(evidence, `${width}-scroll.png`) }); }
    assert.deepEqual(header.map(({ whole }) => whole), [true, true, true], JSON.stringify(header)); assert.ok(header.every(({ title }) => title === "agent_b"), JSON.stringify(header)); console.log(`2RV LIST ${JSON.stringify({ tight, header, evidence })}`); record("chat-list-names-transient-chrome-and-tight-layout-2rv");
    process.stdout.write(`CHAT ACCEPTANCE PASS ${Date.now() - startedAt} ms\n`); await edgeContext?.close(); terminateChildren(); await stopFake(); process.exit(0);
  }

  await setTask("acceptance: absolute list");
  await waitProjectedChatText(sessionID, "ABSOLUTE LIST COMPLETE", "absolute list outside scratch");
  const absoluteList = (await state()).sessions[sessionID].messages.find((message) => message.name === "list_dir" && String(message.content || "").includes("AGENTS.md"));
  assert.ok(absoluteList, "a planless scratch chat did not list the absolute folder outside scratch");
  record("planless-chat-lists-absolute-folder-2jt");
  sessionID = fixtureSessionID;

  // Item 2ew: a reload while the page is loading, and a late /api/state, never
  // show empty-state text over a chat that has history.
  {
    await edgeContext.addInitScript(() => {
      window.__emptySeen = [];
      new MutationObserver(() => {
        for (const node of document.querySelectorAll(".chat-empty")) {
          const seen = node.innerText.trim();
          if (seen && !window.__emptySeen.includes(seen)) window.__emptySeen.push(seen);
        }
      }).observe(document, { childList: true, subtree: true, characterData: true });
    });
    const historyURL = `http://127.0.0.1:${appPort}/chat?session=${fixtureSessionID}`;
    const historyShown = `document.querySelectorAll('.chat-entry, .chat-response').length > 0`;
    await page.goto(historyURL, { waitUntil: "commit" });
    await page.reload({ waitUntil: "commit" });
    await browser.wait(historyShown, "history after a reload during load");
    assert.deepEqual(await page.evaluate(() => window.__emptySeen), [], "empty-state text was shown during a reload over a chat with history");
    record("reload-shows-no-false-empty-state");
    const lateState = (url) => url.pathname === "/api/state" || url.pathname === "/api/events";
    await page.route(lateState, async (route) => { await sleep(2000); await route.continue().catch(() => {}); });
    await page.goto(historyURL);
    await sleep(1000);
    assert.deepEqual(await page.evaluate(() => window.__emptySeen), [], "empty-state text was shown before a late snapshot");
    await page.unroute(lateState);
    await browser.wait(historyShown, "history after a late snapshot", 15000);
    assert.deepEqual(await page.evaluate(() => window.__emptySeen), [], "empty-state text was shown around a late snapshot");
    record("late-state-shows-blank-then-history");
  }
  await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
  await page.locator(`.chat-list-row[data-session="${sessionID}"]`).waitFor({ state: "attached" });
  if (!await page.locator(`.chat-list-row.selected[data-session="${sessionID}"]`).count()) await page.locator(`.chat-list-row[data-session="${sessionID}"] .chat-list-name`).click();
  await page.locator(`.chat-list-row.selected[data-session="${sessionID}"]`).waitFor({ state: "visible" });
  await browser.wait(`document.querySelector('#chat-task')`, "fixture chat restored after scratch acceptance");

  await setTask("acceptance: prose stream");
  await waitProjectedChatText(sessionID, "VISIBLE PARTIAL", "mid-stream prose partial");
  await browser.wait(`[...document.querySelectorAll('.chat-response-prose')].at(-1)?.innerText.includes('VISIBLE PARTIAL')`, "partial prose visible without expansion");
  const partialProse = await browser.evaluate(`(() => ({
    text: [...document.querySelectorAll('.chat-response-prose')].at(-1)?.innerText || '',
    responseHeaders: document.querySelectorAll('.chat-response-summary').length,
    caret: [...document.querySelectorAll('.chat-response-prose')].at(-1)?.querySelector('.stream-caret')?.isConnected || false,
    status: (document.querySelector('#chat-notice .chat-notice-text')?.innerText || '').toLowerCase()
  }))()`);
  await page.screenshot({ path: join(args.evidence, "partial-prose.png") });
  assert.match(partialProse.text, /VISIBLE PARTIAL/);
  assert.equal(partialProse.responseHeaders, 0);
  assert.equal(partialProse.caret, true);
  assert.match(partialProse.status, /^writing(?: · ~\d+ tok\/s)?(?: ·|$)/);
  releaseProse();
  await waitProjectedChatText(sessionID, "VISIBLE PARTIAL COMPLETE", "completed prose stream");
  // Item 2xt omits Archive during a run; final text can precede its stopped event.
  await page.waitForFunction(async (id) => { const { store } = await import("/static/js/bus.js"); const chat = store.sessions[id]; return !!chat && chat.run?.status !== "running" && !chat.pending_approval && !chat.pending_repo_policy; }, sessionID);
  record("mid-stream-prose-visible-without-expansion");

  // Plan remains a Settings entry and the removed tab strip stays absent.
  assert.equal(await page.locator('.agent-tab-wrap-surface').count(), 0);
  assert.equal(await page.locator('.agent-tab-surface[data-surface-kind="plan"]').count(), 0);
  assert.equal(await page.locator(".shell-settings").count(), 0);
  assert.equal(await page.locator("#chat-title").count(), 0);
  const captureShellGeometry = () => page.evaluate(() => Object.fromEntries([
    ["shell", "#app-shell"],
    ["connection", ".shell-session-title"],
    ["windows", ".shell-window-controls"],
  ].map(([key, selector]) => {
    const rect = document.querySelector(selector).getBoundingClientRect();
    return [key, { x: rect.x, y: rect.y, width: rect.width, height: rect.height }];
  })));
  const captureLoadTiming = () => page.evaluate(() => {
    const navigation = performance.getEntriesByType("navigation")[0];
    return {
      ...window.__agentbLoadTiming,
      ready: performance.now(),
      navigation: navigation ? {
        response_start: navigation.responseStart,
        response_end: navigation.responseEnd,
        dom_interactive: navigation.domInteractive,
        dom_content_loaded: navigation.domContentLoadedEventEnd,
        load: navigation.loadEventEnd,
      } : null,
    };
  });
  const chatGeometry = await captureShellGeometry();
  // Item 2gk: the tab menu no longer has a side to flip to. What has to hold is
  // the route to the numbers and the route back: Settings opens over the chat,
  // and closing it leaves the chat and its shared strip exactly as they were.
  const chatToPanelStarted = performance.now();
  await openSettings();
  await browser.wait(`document.querySelector('#settings-page') && !document.querySelector('#settings-page').hidden`, "Settings open from the chat");
  assert.equal(await clickText(".settings-nav button", "Activity"), true);
  await page.locator("#activity-panel").waitFor({ state: "visible" });
  // Item 2fl: with runs on record, the lifetime numbers are drawn within a
  // second of opening the section, without waiting for an unrelated redraw.
  // d8c5c46 (v1.60.112) draws them as the Average run and Overall tables.
  await browser.wait(`!document.querySelector('#panel-stats')?.hidden && document.querySelector('#activity-overall')?.childElementCount > 0`, "lifetime numbers within a second", 1000);
  const chatToPanelMS = performance.now() - chatToPanelStarted;
  const repoEntry = page.locator('.settings-nav [data-id="storage"]');
  assert.equal(await repoEntry.count(), 1);
  assert.equal(await repoEntry.locator("img.shell-page-chip").count(), 0);
  assert.equal(await page.locator('.settings-nav [data-id="repos"]').count(), 0);
  assert.deepEqual(
    (await page.locator(".settings-nav button").allInnerTexts()).map((line) => line.trim()).slice(0, 3),
    ["Models", "Agents", "Skills"],
  );
  const panelGeometry = await captureShellGeometry();
  assert.deepEqual(panelGeometry.shell, chatGeometry.shell, JSON.stringify({ chatGeometry, panelGeometry }));
  assert.deepEqual(panelGeometry.windows, chatGeometry.windows, JSON.stringify({ chatGeometry, panelGeometry }));
  assert.deepEqual({ ...panelGeometry.connection, x: chatGeometry.connection.x }, chatGeometry.connection, JSON.stringify({ chatGeometry, panelGeometry }));
  assert.equal(chatGeometry.connection.x - panelGeometry.connection.x, 0);
	// Agents holds the configurable tools; Activity no longer lists tools one by one (d8c5c46).
  assert.equal(await clickText(".settings-nav button", "Agents"), true);
  await page.locator("#agents-panel").waitFor({ state: "visible" });
  const toolHalves = await page.evaluate(() => ({
    toggles: document.querySelectorAll('#panel-tools input[type="checkbox"]').length,
    agent: !!document.querySelector("#panel-agent option"),
  }));
	assert.ok(toolHalves.toggles >= 12, JSON.stringify(toolHalves));
  assert.equal(toolHalves.agent, true);
  await page.getByTitle("Close").click();
  await page.locator('.chat-list-row.selected').hover();
  await page.locator('.chat-list-row.selected .chat-list-more').click();
  const toggleMenu = page.locator('.chat-list-row.selected .chat-list-row-menu');
  await toggleMenu.waitFor({ state: "visible" });
  // Item 346: a Recent row is added to a category; Archive stays for a closed chat.
  assert.deepEqual(await toggleMenu.locator(":scope > button").allInnerTexts(), ["Rename", "Pin", "Open file location", "Archive", "Delete"]);
  const menuPalette = await toggleMenu.evaluate((menu) => {
    const rgb = (value) => value.match(/[\d.]+/g).slice(0, 3).map(Number);
    const luminance = (value) => rgb(value).map((part) => part / 255).map((part) => part <= .04045 ? part / 12.92 : ((part + .055) / 1.055) ** 2.4).reduce((sum, part, index) => sum + part * [.2126, .7152, .0722][index], 0);
    const style = getComputedStyle(menu), text = luminance(style.color), background = luminance(style.backgroundColor);
    return { color: style.color, background: style.backgroundColor, border: style.borderTopColor, ratio: (Math.max(text, background) + .05) / (Math.min(text, background) + .05) };
  });
  assert.ok(menuPalette.ratio >= 4.5, JSON.stringify(menuPalette));
  assert.equal(await toggleMenu.getByRole("button", { name: "Delete", exact: true }).evaluate((node) => getComputedStyle(node).color), "rgb(228, 98, 79)");
  await page.screenshot({ path: join(args.evidence, "rel-1.46.0-w2-menu.png") });
  console.log(`W2 menu contrast ${menuPalette.ratio.toFixed(2)}:1 (${menuPalette.color} on ${menuPalette.background})`);
  await page.keyboard.press("Escape");
  await verifyChatFolders(sessionID);
  const codePanel = await page.evaluate(async () => {
    const moduleURL = new URL("markdown.js", document.querySelector("script[src*='/js/build-check.js']").src).href;
    const { renderMarkdown } = await import(moduleURL);
    const fixture = Object.assign(document.createElement("div"), { id: "w3-code-panel-fixture", className: "chat-entry" });
    fixture.style.cssText = "position:fixed;z-index:100;left:92px;right:24px;top:100px;background:var(--well)";
    const speaker = Object.assign(document.createElement("div"), { className: "chat-speaker", textContent: "agent_b" });
    const host = document.createElement("div");
    host.className = "chat-content";
    fixture.append(speaker, host); document.body.append(fixture);
    const widthBefore = host.getBoundingClientRect().width;
    renderMarkdown(host, `Use this command to connect.\n\n\`\`\`powershell\nssh -p 22 someone@example.org\n\`\`\`\n\n\`\`\`\n${"x".repeat(300)}\n\`\`\``);
    host.scrollIntoView({ block: "center" });
    const paragraph = host.querySelector("p"), blocks = [...host.querySelectorAll(".code-block")];
    const [labelled, longBlock] = blocks;
    const label = labelled.querySelector(".code-language"), pre = labelled.querySelector("pre"), longPre = longBlock.querySelector("pre");
    const rect = (node) => { const value = node.getBoundingClientRect(); return { left: value.left, right: value.right, top: value.top, bottom: value.bottom, width: value.width }; };
    const blockStyle = getComputedStyle(labelled), transcriptStyle = getComputedStyle(document.querySelector("#chat-log"));
    return {
      paragraph: rect(paragraph), block: rect(labelled), label: rect(label), pre: rect(pre),
      widthBefore, widthAfter: host.getBoundingClientRect().width,
      long: { clientWidth: longPre.clientWidth, scrollWidth: longPre.scrollWidth, block: rect(longBlock), host: rect(host) },
      panelBackground: blockStyle.backgroundColor, transcriptBackground: transcriptStyle.backgroundColor,
      borderWidth: blockStyle.borderTopWidth, borderStyle: blockStyle.borderTopStyle,
    };
  });
  await page.screenshot({ path: join(args.evidence, args["w3-baseline"] === "true" ? "rel-1.46.0-w3-baseline.png" : "rel-1.46.0-w3-code-panel.png") });
  assert.ok(codePanel.label.bottom <= codePanel.pre.top, JSON.stringify(codePanel));
  assert.ok(Math.abs(codePanel.block.left - codePanel.paragraph.left) <= 1 && Math.abs(codePanel.block.right - codePanel.paragraph.right) <= 1, JSON.stringify(codePanel));
  assert.notEqual(codePanel.panelBackground, codePanel.transcriptBackground);
  assert.equal(`${codePanel.borderWidth} ${codePanel.borderStyle}`, "1px solid");
  assert.ok(codePanel.long.scrollWidth > codePanel.long.clientWidth, JSON.stringify(codePanel.long));
  assert.ok(Math.abs(codePanel.widthBefore - codePanel.widthAfter) <= 1 && codePanel.long.block.right <= codePanel.long.host.right + 1, JSON.stringify(codePanel.long));
  await page.evaluate(() => document.querySelector("#w3-code-panel-fixture")?.remove());
  console.log(`W3 code panel ${codePanel.panelBackground}, ${codePanel.borderWidth} ${codePanel.borderStyle}`);
  await openSettings();
  await page.locator("#settings-page").waitFor({ state: "visible" });
  const panelToChatStarted = performance.now();
  await page.getByTitle("Close").click();
  await browser.wait(`document.querySelector('#settings-page')?.hidden`, "Settings closed back onto the chat");
  await page.locator("#chat-task").waitFor({ state: "visible" });
  await page.waitForFunction(() => window.__agentbLoadTiming?.snapshot !== null && document.querySelector(".chat-entry"));
  const panelToChatMS = performance.now() - panelToChatStarted;
  const returnedChatGeometry = await captureShellGeometry();
  const chatLoadTiming = await captureLoadTiming();
  assert.deepEqual(returnedChatGeometry, chatGeometry, JSON.stringify({ chatGeometry, returnedChatGeometry }));
  shellFlipEvidence = { chat: chatGeometry, panels: panelGeometry, returned_chat: returnedChatGeometry, chat_to_panel_ms: chatToPanelMS, panel_to_chat_ms: panelToChatMS, chat_load: chatLoadTiming, tool_halves: toolHalves };
  record("settings-panels-preserve-the-chat-and-row-menu");

  // v1.6.2/W0 r3: mountChat asks /api/speech asynchronously. Capturing before
  // that answer is applied races the mic between ordinary and disabled opacity,
  // producing 68 unstable pixels in every Chat surface. A screenshot begins
  // only after the composer carries either the host result or its explicit
  // failure text (both append the middle-dot readiness detail to the title).
  await browser.wait(`document.querySelector('#chat-mic')?.title?.includes(' · ')`, "speech readiness before screenshot capture", 25000);
  const speechReadiness = await page.evaluate(() => {
    const mic = document.querySelector("#chat-mic");
    return { ready: !!mic?.title?.includes(" · "), disabled: !!mic?.disabled, state: mic?.dataset?.state || "", title: mic?.title || "" };
  });
  await writeFile(join(args.evidence, "speech-readiness.json"), `${JSON.stringify(speechReadiness, null, 2)}\n`);

  await openPanel("activity", sessionID);
  await page.locator("#activity-profile").waitFor({ state: "visible" });
  // Item 2ip (b): Activity is idle by default now and the run apparatus -- the
  // rail, the Activity and Tools wells, Context and History -- is hidden until a
  // run starts or the operator opens it. Anything that MEASURES that apparatus
  // has to open it first: getComputedStyle inside a hidden subtree returns the
  // specified value, not the used one, so "margin: auto" never resolves to a
  // length and a measurement of it means nothing.
  await page.evaluate(() => {
    const flow = document.createElement("div");
    flow.className = "flow";
    flow.style.cssText = "position:relative;min-height:240px;width:100%";
    const fixture = document.createElement("div");
    fixture.className = "idle"; fixture.dataset.acceptanceFixture = "idle-layout";
    fixture.innerHTML = '<img src="/static/assets/idle.svg" alt=""><p>fixture</p>';
    flow.append(fixture);
    document.querySelector("#activity-panel").append(flow);
  });
  await browser.wait(`document.querySelector('[data-acceptance-fixture="idle-layout"]')?.getBoundingClientRect().width > 96`, "Activity empty-state fixture laid out", 5000);
  const emptyStateIllustration = await page.evaluate(() => {
    const fixture = document.querySelector('[data-acceptance-fixture="idle-layout"]');
    const fixtureStyle = getComputedStyle(fixture);
    const imageStyle = getComputedStyle(fixture.querySelector("img"));
    const fixtureRect = fixture.getBoundingClientRect();
    const imageRect = fixture.querySelector("img").getBoundingClientRect();
    const result = {
      position: fixtureStyle.position,
      inset: fixtureStyle.inset,
      display: fixtureStyle.display,
      image_width: imageStyle.width,
      image_height: imageStyle.height,
      image_margin: imageStyle.margin,
      container_width: fixtureRect.width,
      image_horizontal_center_delta: (imageRect.left + imageRect.width / 2) - (fixtureRect.left + fixtureRect.width / 2),
    };
    fixture.parentElement.remove();
    return result;
  });
  assert.deepEqual({
    position: emptyStateIllustration.position,
    inset: emptyStateIllustration.inset,
    display: emptyStateIllustration.display,
    image_width: emptyStateIllustration.image_width,
    image_height: emptyStateIllustration.image_height,
  }, { position: "absolute", inset: "0px", display: "grid", image_width: "96px", image_height: "96px" });
  assert.ok(emptyStateIllustration.container_width > 96, JSON.stringify(emptyStateIllustration));
  assert.ok(Math.abs(emptyStateIllustration.image_horizontal_center_delta) <= 0.5, JSON.stringify(emptyStateIllustration));
  shellStyleBoundaryEvidence = { removed_subject: "tab robot", empty_state_illustration: emptyStateIllustration };
  await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
  await page.locator("#chat-task").waitFor({ state: "visible" });
  await browser.wait(`document.querySelector('#chat-log')?.innerText.includes('VISIBLE PARTIAL COMPLETE')`, "baseline Chat transcript restored");

  const baselineDirectory = join(args.evidence, "baseline-initial");
  await mkdir(baselineDirectory, { recursive: true });
  const chatIdleScreenshot = await captureWithMasks(page, join(baselineDirectory, "chat-idle.png"));
  await openSettings();
  await page.locator("#settings-page").waitFor({ state: "visible" });
  await page.locator('.settings-nav [data-id="agents"]').click();
  await page.locator('.model-list-item[data-id="acceptance"]').click();
  await page.locator('.model-detail[data-id="acceptance"] [data-action="probe"]').click();
  await browser.wait(`document.querySelector('.model-list-item[data-id="acceptance"] small')?.textContent.includes('ready')`, "Settings Test ready before Chat return");
  assert.match(await page.locator('.model-detail[data-id="acceptance"]').innerText(), /Test passed/);
  await page.getByTitle("Close").click();
  await page.locator("#chat-task").waitFor({ state: "visible" });
  assert.equal(await page.locator("#settings-page").isHidden(), true);
  assert.equal(await page.locator("#settings-page").getAttribute("aria-hidden"), "true");
  // Match captureWithMasks' host-capability normalization: the Settings
  // round trip rerenders the microphone from /api/speech before this raw
  // equality assertion, while the immutable UI pixels under test did not
  // change.
  await browser.wait(`document.querySelector('#chat-mic')?.title?.includes(' · ')`, "speech readiness after Settings round trip", 25000);
  await page.evaluate(() => {
    const mic = document.querySelector("#chat-mic");
    if (mic?.title?.includes(" · ")) mic.disabled = false;
  });
  const roundTripScreenshot = await captureWithMasks(page, join(args.evidence, "chat-idle-round-trip.png"));
  const roundTripPixels = compareMasked(decodePNG(chatIdleScreenshot), decodePNG(roundTripScreenshot), [], { tolerance: 2 });
  assert.equal(roundTripPixels.outside, 0, `Chat idle changed after Settings → Test → Chat round trip: ${JSON.stringify(roundTripPixels)}`);
  record("settings-test-chat-round-trip");
  await page.locator(`.chat-list-row[data-session="${sessionID}"]`).hover();
  await page.locator(`.chat-list-row[data-session="${sessionID}"] .chat-list-more`).click();
  await page.locator(`.chat-list-row[data-session="${sessionID}"] .chat-list-row-menu`).waitFor({ state: "visible" });
  assert.deepEqual(await page.locator('.chat-list > .chat-list-folder .chat-list-row.selected .chat-list-row-menu > button').allInnerTexts(), ["Rename", "Pin", "Open file location", "Archive", "Delete"]);
  await captureWithMasks(page, join(baselineDirectory, "tab-menu-open.png"));
  await openPanel("activity", sessionID);
  const finished = (await state()).sessions[sessionID].run;
  assert.equal(finished.last_stop_reason, "done");
  await page.evaluate(async ({ sessionID, runID }) => {
    const busURL = new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src);
    const { api } = await import(busURL.href);
    await api(`/api/sessions/${encodeURIComponent(sessionID)}/result-label`, { label: "mixed", run_id: runID });
  }, { sessionID, runID: finished.last_run_id });
  assert.equal((await state()).sessions[sessionID].run.result_label, "mixed");
  record("panel-run-result-and-label");
  await page.locator("#activity-profile").waitFor({ state: "visible" });
  await page.locator("#activity-overall").getByRole("rowheader", { name: "runs", exact: true }).waitFor({ state: "visible" });
  const activityLayout = await page.evaluate(() => {
    const rows = [...document.querySelector("#activity-overall").rows].map((row) => row.getBoundingClientRect());
    return { count: rows.length, overlap: rows.some((row, index) => index > 0 && row.top < rows[index - 1].bottom - 1) };
  });
  assert.ok(activityLayout.count > 0);
  assert.equal(activityLayout.overlap, false, "Activity draws one statistic per row");
  record("panel-direct-load-lifetime-and-history-rows");
  // Item 2gk: the page that was captured here is dissolved. Its two new homes
  // are captured instead, and the chat readout that carries this chat figures.
  await captureWithMasks(page, join(baselineDirectory, "settings-activity.png"));
  assert.equal(await clickText(".settings-nav button", "Agents"), true);
  await page.locator("#agents-panel").waitFor({ state: "visible" });
  await captureWithMasks(page, join(baselineDirectory, "settings-agents.png"));
  assert.equal(await clickText(".settings-nav button", "Models"), true);
  await browser.wait(`document.querySelector('.settings-content')?.innerText.length > 0`, "Connections drawn");
  await page.locator('[data-action="connection-toggle"]').first().click();
  const profilePicker = page.locator('select[data-path$=".agent_profile"]').first();
  await profilePicker.waitFor({ state: "visible" });
  assert.equal((await profilePicker.locator("option").first().innerText()).trim(), "agent_b (default)");
  await captureWithMasks(page, join(baselineDirectory, "settings.png"));
	assert.equal(await clickText(".settings-nav button", "Agents"), true);
	await page.locator("#panel-agent").waitFor({ state: "visible" });
	assert.deepEqual(await page.locator(".settings-content .settings-subhead").allInnerTexts(), ["Agent profiles"]);
	assert.equal(await page.locator('#agents-panel [data-field="connection"], #agents-panel [data-field="model"]').count(), 0);
	await captureWithMasks(page, join(baselineDirectory, "settings-profiles.png"));
	if (!realModel) {
		assert.equal(await clickText(".settings-nav button", "About"), true);
		await browser.wait(`document.querySelector('.settings-content')?.innerText.includes('v9.9.9 available')`, "About update action drawn");
		assert.equal(await page.locator('[data-action="install-update"]').innerText(), "Update");
		await captureWithMasks(page, join(baselineDirectory, "settings-about.png"));
		record("settings-about-update-action");
	}
  await page.getByTitle("Close").click();
  await page.locator(".shell-session-title").click();
  await page.locator(".shell-connection-menu").waitFor({ state: "visible" });
  assert.equal(await page.locator(".shell-connection-choice").count(), (await state()).config.agents.length); // item 358: one row per agent
  assert.ok((await page.locator(".shell-connection-choice").first().innerText()).includes((await state()).config.connections[0].model));
  await captureWithMasks(page, join(baselineDirectory, "profile-header.png"));
  await page.locator(".shell-session-title").click();
  const wizard = await edgeContext.newPage();
  await wizard.goto(`http://127.0.0.1:${appPort}/setup`);
  await wizard.screenshot({ path: join(args.evidence, "setup-before-check.png") });
  await wizard.locator('[data-action="connect"]').waitFor({ state: "visible" });
  // v1.7.0b/W1: the wizard selects the acceptance connection, whose fake
  // server listens on a fresh port each run. The address field itself is under
  // exact comparison, so render the documented local default for the capture;
  // connection persistence and discovery are exercised separately above.
  await wizard.locator('[data-field="address"]').fill("http://127.0.0.1:8080");
  assert.equal(await wizard.locator('[data-field="address"]').inputValue(), "http://127.0.0.1:8080");
  await wizard.locator('[data-field="address"]').evaluate((node) => node.blur());
  await captureWithMasks(wizard, join(baselineDirectory, "setup-connection.png"));
  await wizard.close();
  // Workspace history is under Storage in the same chat document.
  await openSettings();
  assert.equal(await clickText(".settings-nav button", "Storage"), true);
  await page.locator("#settings-page").getByText("Workspace history", { exact: true }).waitFor({ state: "visible" });
  await captureWithMasks(page, join(baselineDirectory, "settings-storage.png"));
  await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
  await page.locator("#chat-task").waitFor({ state: "visible" });

  // This lifecycle case deliberately keeps one model request open while it
  // exercises pointer holds, captures, and scrolling. Give only this request
  // enough time; the slow-accounting case below still owns the fixture's
  // three-second timeout and verifies that it was restored.
  const lifecycleConfigState = await state();
  const lifecycleConnection = lifecycleConfigState.config.connections.find((connection) => connection.id === "acceptance");
  await json(`http://127.0.0.1:${appPort}/api/config`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": lifecycleConfigState.mutation_token },
    body: JSON.stringify({ connections: [{ ...lifecycleConnection, request_timeout_s: 30 }] }),
  });
  await page.locator("#chat-task").fill("acceptance: menu stream");
  await page.locator("#chat-send").click();
  const lifecycleRunStarted = await waitEvent(sessionID, (event) => event.type === "run.started", "tool-tick lifecycle run started");
  await waitProjectedChatText(sessionID, "menu-stream-1", "two projected lifecycle tools");
  // Finished work is intentionally folded to one line. Open it before the
  // lifecycle hold check so the completed controls whose identity this case
  // measures are present while the next response streams.
  const scratchResponse = page.locator(".chat-response").filter({ has: page.getByText("SCRATCH FILE COMPLETE", { exact: true }) });
  const scratchFold = scratchResponse.locator(".chat-work-summary-toggle");
  if (await scratchFold.getAttribute("aria-expanded") !== "true") await scratchFold.click();
  await page.locator('[data-entry-key="tool:scratch-write"] button.tool-tick').waitFor({ state: "visible" });
  // The server-owned lifecycle is authoritative. A failed read can pause on
  // its approval boundary while the response is held, and the notice seat may
  // be empty between projections, so its DOM contents are not a lifecycle signal.
  const heldLifecycleStatus = (await state()).sessions[sessionID]?.run.status;
  assert.ok(["running", "paused", "stopping"].includes(heldLifecycleStatus), `held lifecycle response must still be active, got ${heldLifecycleStatus}`);
  await page.waitForTimeout(250);
  await page.evaluate(async () => {
    await Promise.all(document.getAnimations().map((animation) => animation.ready.catch(() => {})));
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    const describe = (node) => node instanceof Element
      ? `${node.parentElement?.id ? `#${node.parentElement.id}` : node.parentElement?.className || node.parentElement?.tagName || "detached"} > ${node.dataset.entryKey || node.id || node.className || node.tagName}`
      : "text";
    const stableKey = (node) => node instanceof Element
      ? node.dataset.entryKey || node.id || (node.matches(".chat-list-row") ? `chat:${node.dataset.session}` : "")
      : "";
    const evidence = window.__agentbPageStability = {
      started: performance.now(), moved: 0, replaced: 0, movedLists: {}, unchangedAttributes: 0,
      unchangedAttributeLists: {}, animationRestarts: 0, animationSamples: [], samples: [], removed: new Map(),
      removedKeys: new Map(), runningAnimations: new WeakMap(), composerChildMutations: 0, chatListChildMutations: 0,
    };
    for (const animation of document.getAnimations()) {
      const target = animation.effect?.target;
      if (!target) continue;
      const names = evidence.runningAnimations.get(target) || new Set();
      names.add(animation.animationName);
      evidence.runningAnimations.set(target, names);
    }
    evidence.observer = new MutationObserver((records) => {
      for (const record of records) {
        if (record.type === "attributes" && record.oldValue === record.target.getAttribute(record.attributeName)) {
          evidence.unchangedAttributes++;
          const write = `${describe(record.target)} @${record.attributeName}`;
          evidence.unchangedAttributeLists[write] = (evidence.unchangedAttributeLists[write] || 0) + 1;
        }
        if (record.type === "attributes" && record.oldValue !== record.target.getAttribute(record.attributeName) && ["class", "hidden"].includes(record.attributeName)) {
          evidence.runningAnimations.delete(record.target);
        }
        if (record.type !== "childList") continue;
        const elementChanges = [...record.addedNodes, ...record.removedNodes].filter((node) => node.nodeType === Node.ELEMENT_NODE).length;
        if (record.target.closest?.("#chat-composer")) evidence.composerChildMutations += elementChanges;
        if (record.target.closest?.(".chat-list-panel")) evidence.chatListChildMutations += elementChanges;
        for (const node of record.removedNodes) {
          evidence.removed.set(node, describe(node));
          const key = stableKey(node);
          if (key) evidence.removedKeys.set(key, node);
        }
        for (const node of record.addedNodes) {
          const key = stableKey(node);
          if (key && evidence.removedKeys.has(key) && evidence.removedKeys.get(key) !== node) evidence.replaced++;
          const from = evidence.removed.get(node);
          if (!from) continue;
          evidence.removed.delete(node);
          const list = `${from} -> ${describe(node)}`;
          evidence.moved++;
          evidence.movedLists[list] = (evidence.movedLists[list] || 0) + 1;
          if (evidence.samples.length < 20) evidence.samples.push(list);
        }
      }
    });
    evidence.animation = (event) => {
      if (!evidence.runningAnimations.get(event.target)?.has(event.animationName)) return;
      evidence.animationRestarts++;
      if (evidence.animationSamples.length < 20) evidence.animationSamples.push(`${describe(event.target)} ${event.animationName}`);
    };
    document.addEventListener("animationstart", evidence.animation, true);
    evidence.observer.observe(document.body, { attributes: true, attributeOldValue: true, childList: true, subtree: true });
  });
  await page.waitForTimeout(1000);
  const pageStability = await page.evaluate(() => {
    const evidence = window.__agentbPageStability;
    evidence.observer.disconnect();
    document.removeEventListener("animationstart", evidence.animation, true);
    return {
      seconds: (performance.now() - evidence.started) / 1000,
      moved: evidence.moved,
      replaced: evidence.replaced,
      movedPerSecond: Math.round(evidence.moved / ((performance.now() - evidence.started) / 1000)),
      movedLists: evidence.movedLists,
      unchangedAttributes: evidence.unchangedAttributes,
      unchangedAttributeLists: evidence.unchangedAttributeLists,
      animationRestarts: evidence.animationRestarts,
      animationSamples: evidence.animationSamples,
      composerChildMutations: evidence.composerChildMutations,
      chatListChildMutations: evidence.chatListChildMutations,
      samples: evidence.samples,
    };
  });
  assert.equal(pageStability.moved, 0, `unchanged keyed nodes moved during streaming: ${JSON.stringify(pageStability)}`);
  assert.equal(pageStability.replaced, 0, `unchanged keyed nodes replaced during streaming: ${JSON.stringify(pageStability)}`);
  assert.equal(pageStability.unchangedAttributes, 0, `attributes were rewritten without changing: ${JSON.stringify(pageStability)}`);
  assert.equal(pageStability.animationRestarts, 0, `running CSS animations restarted: ${JSON.stringify(pageStability)}`);
  assert.equal(pageStability.composerChildMutations, 0, `composer children changed during stable streaming: ${JSON.stringify(pageStability)}`);
  assert.equal(pageStability.chatListChildMutations, 0, `chat-list children changed during stable streaming: ${JSON.stringify(pageStability)}`);
  assert.equal(await page.locator(".chat-tool-group-head").count(), 0, "active responses must not regroup live tool nodes");
  for (const [label, target] of [
    ["completed tool", page.locator('[data-entry-key="tool:scratch-write"] button.tool-tick')],
  ]) {
    await target.hover();
    const handle = await target.elementHandle();
    const box = await target.boundingBox();
    assert.ok(handle && box, `${label} must have a stable actionable node`);
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await page.mouse.down();
    await page.waitForTimeout(1000);
    assert.equal(await handle.evaluate((node) => node.isConnected && node.matches(":hover") && node.matches(":active")), true, `${label} lost hover or press while another row streamed`);
    assert.ok(await page.locator('[data-entry-key*="menu-stream-0"]').count(), `${label} hold must overlap the different streaming row`);
    // Release away from the control: this loop proves pointer-hold stability,
    // not activation. Releasing on the completed tool toggled it and forced a
    // render between the two independent hold checks.
    await page.mouse.move(0, 0);
    await page.mouse.up();
  }
  const toolButton = page.locator('[data-entry-key*="menu-stream-0"] button.tool-tick');
  await openStepFoldIfDrawn();
  await toolButton.waitFor({ state: "visible" });
  // Item 2w1 (v1.60.88): a running turn has ONE head, updated in place, and the step
  // shown mid-run sits in the open list under it; there is no second, inert disclosure (item 2x4).
  assert.deepEqual(await toolButton.evaluate((node) => {
    const response = node.closest(".chat-response");
    return { heads: response?.querySelectorAll(".chat-work-summary").length, inRows: !!node.closest(".chat-work-fold > .chat-work-rows"), open: response?.querySelector(".chat-work-summary-toggle")?.getAttribute("aria-expanded") };
  }), { heads: 1, inRows: true, open: "true" }, "the mid-run step sits in the open list under the run's one head");
  await toolButton.hover();
  const toolButtonHandle = await toolButton.elementHandle();
  assert.ok(toolButtonHandle, "tool-tick must have an actionable node");
  assert.equal(await toolButtonHandle.evaluate((node) => node.matches(":hover")), true, "tool-tick must be hovered before the event stream advances");
  await toolButtonHandle.evaluate((node) => {
    node.__agentbMutationCount = 0;
    node.__agentbMutationObserver = new MutationObserver((records) => { node.__agentbMutationCount += records.length; });
    node.__agentbMutationObserver.observe(node, { attributes: true, childList: true, characterData: true, subtree: true });
  });
  await page.waitForTimeout(250);
  const toolButtonAfterBeat = await toolButtonHandle.evaluate((node) => ({ attached: node.isConnected, hovered: node.matches(":hover") }));
  assert.equal(toolButtonAfterBeat.attached, true, "tool-tick node changed during the active event stream");
  assert.equal(toolButtonAfterBeat.hovered, true, "tool-tick lost :hover during the active event stream");
  assert.equal(await toolButtonHandle.evaluate((node) => node.__agentbMutationCount), 0, "expanded tool button mutated during the active event stream");
  await toolButtonHandle.click();
  assert.equal(await toolButtonHandle.getAttribute("aria-expanded"), "true", "tool-tick did not expand from a trusted mid-stream click");
  await captureWithMasks(page, join(baselineDirectory, "chat-mid-run.png"));
  await toolButton.click();
  assert.equal(await toolButton.getAttribute("aria-expanded"), "false", "clicking the same tool closes its detail during a run");
  record("tool-tick-node-lifecycle-active-run");
  // Both failing reads are waited for before the stop, so the transcript this
  // run leaves behind holds two failed calls in every run rather than one or
  // two by timing. Every later capture reads that transcript, so an extra row
  // here moved three of them (v1.2.2/W3).
  await waitProjectedChatText(sessionID, "menu-stream-1", "second projected lifecycle tool");
  await page.locator("#chat-send").click();
  await waitEvent(sessionID, (event) => event.type === "run.stopped" && event.seq > lifecycleRunStarted.seq, "tool-tick lifecycle run stopped");
  await browser.wait(`document.querySelector('#chat-send').dataset.mode === 'send'`, "tool-tick lifecycle stop projected");
  const restoreLifecycleState = await state();
  const restoreLifecycleConnection = restoreLifecycleState.config.connections.find((connection) => connection.id === "acceptance");
  await json(`http://127.0.0.1:${appPort}/api/config`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": restoreLifecycleState.mutation_token },
    body: JSON.stringify({ connections: [{ ...restoreLifecycleConnection, request_timeout_s: 3 }] }),
  });

  await settleSession(sessionID, "a transcript fixture");

  const beforeFailureChain = (await sessionEvents(sessionID)).at(-1)?.seq || 0;
  await setTask("acceptance: failures continue");
  await waitProjectedChatText(sessionID, "FAILURES CONTINUED TO ANSWER", "failed calls continue to answer");
  const failureChainStop = await waitEvent(sessionID, (event) => event.seq > beforeFailureChain && event.type === "run.stopped", "failed calls run stopped");
  const failureChainEvents = (await sessionEvents(sessionID)).filter((event) => event.seq > beforeFailureChain);
  assert.equal(failureChainEvents.filter((event) => event.type === "tool.result" && event.data?.ok === false).length, 3);
  assert.equal(failureChainStop.data?.reason, "done");
  record("three-failed-calls-continue-to-answer-2tc");

  await settleSession(sessionID, "a transcript fixture");

  const missingArgsInitial = await browser.evaluate(`(async () => {
    const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    const session = bus.store.sessions[${JSON.stringify(sessionID)}];
    session.run = { ...session.run, status: 'idle' };
    session.chat = [
      { type: 'user', key: 'hotfix:user', text: 'before malformed tool' },
      { type: 'tool', key: 'hotfix:missing-args', name: 'read_file' },
      { type: 'agent', key: 'hotfix:answer', text: 'after malformed tool', done: true }
    ];
    bus.setSelection('agent_b', ${JSON.stringify(sessionID)});
    await new Promise(resolve => setTimeout(resolve, 120));
    // Item 2w2 (v1.60.88): the finished head is the reply's one work head (item 2x4).
    const summary = [...document.querySelectorAll('.chat-response')].at(-1)?.querySelector('.chat-work-summary-toggle');
    return { collapsed: summary?.innerText || '' };
  })()`);
  await openStepFoldIfDrawn();
  await page.waitForFunction(() => document.querySelectorAll('[data-entry-key^="hotfix:"]').length === 3);
  const missingArgsFixture = await page.evaluate(() => {
    return {
      rows: document.querySelectorAll('[data-entry-key^="hotfix:"]').length,
      responseAlarm: document.querySelector('.chat-response')?.classList.contains('alarm') || false,
      failureAlarm: document.querySelector('.chat-render-failure')?.classList.contains('alarm') || false,
      text: document.querySelector('#chat-log')?.innerText || ''
    };
  });
  assert.doesNotMatch(missingArgsInitial.collapsed, /\d (ms|s)\b/, "the run time is on the end line only");
  assert.doesNotMatch(missingArgsInitial.collapsed, /failed/);
  assert.equal(missingArgsFixture.rows, 3);
  assert.equal(missingArgsFixture.responseAlarm, false);
  assert.equal(missingArgsFixture.failureAlarm, false);
  assert.match(missingArgsFixture.text, /tool read_file could not render · tool arguments are missing or are not an object/);
  assert.match(missingArgsFixture.text, /before malformed tool/);
  assert.match(missingArgsFixture.text, /after malformed tool/);
  record("missing-tool-args-isolated");

  await settleSession(sessionID, "a compacted transcript fixture");
  await browser.evaluate(`(async () => {
    const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    const session = bus.store.sessions[${JSON.stringify(sessionID)}];
    session.run = { ...session.run, status: 'idle' };
    session.chat = [
      { type: 'user', key: 'compact:user', text: 'show compacted tools' },
      { type: 'tool', key: 'compact:one', name: 'read_file', args: { path: 'one.txt' }, content: 'shortened result', result: { ok: true, ms: 4, model_shortened: true, model_kept_bytes: 1536 } },
      { type: 'tool', key: 'compact:two', name: 'search', args: { pattern: 'needle' }, content: 'second shortened result', result: { ok: true, ms: 5, model_shortened: true, model_kept_bytes: 2048 } },
      { type: 'notice', key: 'compact:notice', event: { type: 'compaction', data: { trigger: 'byte_limit_trim', trimmed_results: 2, bytes_removed: 4096 } } }
    ];
    bus.setSelection('agent_b', ${JSON.stringify(sessionID)});
    await new Promise(resolve => setTimeout(resolve, 120));
    return true;
  })()`);
  await openStepFoldIfDrawn();
  await page.waitForFunction(() => document.querySelectorAll('[data-entry-key^="compact:"]').length === 4);
  for (const key of ["compact:one", "compact:two"]) await page.locator('[data-entry-key="' + key + '"] .tool-tick').click();
  await page.locator('[data-entry-key="compact:notice"] summary').click();
  const compactedToolFixture = await page.evaluate(() => ({
    text: document.querySelector('#chat-log')?.innerText || '',
    failures: document.querySelectorAll('.chat-render-failure').length,
  }));
  assert.match(compactedToolFixture.text, /model kept 1\.5 KB/);
  assert.match(compactedToolFixture.text, /model kept 2\.0 KB/);
  assert.match(compactedToolFixture.text, /trimmed 2 old result\(s\) · removed 4\.0 KB/);
  assert.equal(compactedToolFixture.failures, 0);
  record("compacted-tool-rows-and-trimmed-results-draw-2tb");

  let events = await sessionEvents(sessionID);
  const beforeRenderFailure = events.at(-1)?.seq || 0;
  await settleSession(sessionID, "a transcript fixture");
  await browser.evaluate(`(async () => {
    const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    const session = bus.store.sessions[${JSON.stringify(sessionID)}];
    session.run = { ...session.run, status: 'idle' };
    const args = new Proxy({}, { get(_target, key) { if (key === 'command') throw new Error('deliberate render failure'); } });
    session.chat = [
      { type: 'user', key: 'hotfix:kept', text: 'other entry remains' },
      { type: 'tool', key: 'hotfix:throwing', name: 'shell', args }
    ];
    bus.setSelection('agent_b', ${JSON.stringify(sessionID)});
    await new Promise(resolve => setTimeout(resolve, 65));
    return true;
  })()`);
  await openStepFoldIfDrawn();
  await page.waitForFunction(() => document.querySelector(".chat-render-failure")?.textContent.includes("deliberate render failure"));
  const throwingFixture = await browser.evaluate(`(async () => {
    const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    for (let index = 1; index < 32; index++) {
      bus.setSelection('agent_b', ${JSON.stringify(sessionID)});
      await new Promise(resolve => setTimeout(resolve, 65));
    }
    const failure = document.querySelector('.chat-render-failure');
    return {
      text: document.querySelector('#chat-log')?.innerText || '',
      responseAlarm: document.querySelector('.chat-response')?.classList.contains('alarm') || false,
      failureAlarm: failure?.classList.contains('alarm') || false
    };
  })()`);
  assert.match(throwingFixture.text, /tool shell could not render · deliberate render failure/);
  assert.match(throwingFixture.text, /other entry remains/);
  assert.doesNotMatch(throwingFixture.text, /No agent connected/);
  assert.equal(throwingFixture.responseAlarm, false);
  assert.equal(throwingFixture.failureAlarm, false);
  await waitEvent(sessionID, (event) => event.type === "ui.error" && event.seq > beforeRenderFailure && event.data?.capped === true, "capped UI render failure", 6000);
  events = await sessionEvents(sessionID);
  const relayedRenderFailures = events.filter((event) => event.type === "ui.error" && event.seq > beforeRenderFailure && event.data?.message?.includes("tool shell deliberate render failure"));
  assert.equal(relayedRenderFailures.length, 2, JSON.stringify(relayedRenderFailures.map((event) => event.data)));
  assert.deepEqual(relayedRenderFailures.map((event) => [event.data.repeat_count, event.data.capped]), [[1, false], [25, true]]);
  record("render-failure-empty-state-and-bounded-relay-2");

  await browser.evaluate(`(async () => { const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href); bus.reduce({ type: 'snapshot', data: await fetch('/api/state', { cache: 'no-store' }).then(response => response.json()) }); return true; })()`);
  await browser.wait(`document.querySelector('#chat-log') && !document.querySelector('#chat-log').innerText.includes('deliberate render failure')`, "server snapshot restored");

  await settleSession(sessionID, "a transcript fixture");

  const groupingInitial = await browser.evaluate(`(async () => {
    const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    const session = bus.store.sessions[${JSON.stringify(sessionID)}];
    session.run = { ...session.run, status: 'idle' };
    session.chat = [
      { type: 'user', key: 'group:user', text: 'group every recorded row' },
      { type: 'tool', key: 'group:read-1', name: 'read_file', args: { path: 'one.txt' }, content: 'ONE COMPLETE', result: { ok: true, ms: 4 } },
      { type: 'agent', key: 'group:thin', reasoning: 'thin recorded thought', reasoningTokens: 12, thinkingMS: 3, done: true },
      { type: 'tool', key: 'group:read-2', name: 'read_file', args: { path: 'two.txt' }, content: 'TWO COMPLETE FAILURE', result: { ok: false, ms: 5 } },
      { type: 'agent', key: 'group:long', reasoning: 'long recorded thought', reasoningTokens: 65, thinkingMS: 7, done: true },
      { type: 'tool', key: 'group:read-3', name: 'read_file', args: { path: 'three.txt' }, content: 'THREE COMPLETE', result: { ok: true, ms: 6 } }
    ];
    bus.setSelection('agent_b', ${JSON.stringify(sessionID)});
    await new Promise(resolve => setTimeout(resolve, 120));
    // Item 2w2 (v1.60.88): one head over one flat list; the tool group and its
    // second level left with the per-turn folds (item 2x4).
    const response = [...document.querySelectorAll('.chat-response')].at(-1);
    return { collapsed: response?.querySelector('.chat-work-summary-toggle')?.innerText || '', collapsedRows: response?.querySelectorAll('.chat-work-rows > *').length ?? -1 };
  })()`);
  await openStepFoldIfDrawn();
  const groupingOpen = await page.evaluate(() => {
    const response = [...document.querySelectorAll('.chat-response')].at(-1);
    const rows = [...response.querySelectorAll('.chat-work-rows > *')];
    return { keys: rows.map((row) => row.dataset.entryKey || row.className), nested: response.querySelectorAll('.chat-work-rows [data-entry-key] [data-entry-key]').length };
  });
  // Item 2mu (a): a thought's entry key carries the `thought:` prefix now, in the
  // grouped path as well as the standalone one, so the fold the operator opens
  // survives the switch between the two branches. The selector moved with it; the
  // tool tick on the next line is not a thought and is unchanged.
  await page.locator('[data-entry-key="thought:group:thin"] .thinking-line').click();
  await page.locator('[data-entry-key="thought:group:long"] .thinking-line').click();
  for (const key of ["group:read-1", "group:read-2", "group:read-3"]) await page.locator(`[data-entry-key="${key}"] .tool-tick`).click();
  const groupingFixture = await page.evaluate(() => ({
      calls: [...document.querySelectorAll('.chat-response')].at(-1).querySelectorAll('.chat-work-rows .tool-tick').length,
      details: [...document.querySelectorAll('.chat-response')].at(-1).querySelectorAll('.chat-work-rows .tool-detail').length,
      text: document.querySelector('#chat-log')?.innerText || ''
  }));
  // collapsed, the head says what it did and nothing is below it.
  assert.equal(groupingInitial.collapsed, "Read 3 files, thought 2 times");
  assert.equal(groupingInitial.collapsedRows, 0);
  // open: the five recorded rows, in the order they were recorded, each a row of the one list.
  assert.deepEqual(groupingOpen.keys, ["group:read-1", "thought:group:thin", "group:read-2", "thought:group:long", "group:read-3"]);
  assert.equal(groupingOpen.nested, 0);
  assert.equal(groupingFixture.calls, 3);
  assert.equal(groupingFixture.details, 3);
  for (const text of ["ONE COMPLETE", "thin recorded thought", "TWO COMPLETE FAILURE", "long recorded thought", "THREE COMPLETE"]) assert.match(groupingFixture.text, new RegExp(text));
  record("three-level-chat-fold-adjacent-thin-failure-complete");
  await browser.evaluate(`(async () => { const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href); bus.reduce({ type: 'snapshot', data: await fetch('/api/state', { cache: 'no-store' }).then(response => response.json()) }); return true; })()`);
  await browser.wait(`document.querySelector('#chat-log') && !document.querySelector('#chat-log').innerText.includes('TWO COMPLETE FAILURE')`, "grouping fixture restored");

  await settleSession(sessionID, "a transcript fixture");

  await browser.evaluate(`(async () => {
    const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    const session = bus.store.sessions[${JSON.stringify(sessionID)}];
    session.run = { ...session.run, status: 'idle' };
    session.chat = [
      { type: 'user', key: 'arrows:user', text: 'two independent sections' },
      { type: 'tool', key: 'arrows:read', name: 'read_file', args: { path: 'one.txt' }, content: 'one', result: { ok: true } },
      { type: 'tool', key: 'arrows:shell', name: 'shell', args: { command: 'echo two' }, content: 'two', result: { ok: true } }
    ];
    bus.setSelection('agent_b', ${JSON.stringify(sessionID)});
    await new Promise(resolve => setTimeout(resolve, 120));
    return true;
  })()`);
  await openStepFoldIfDrawn();
  const tools = await page.locator(".chat-response").last().locator(".tool-tick").all();
  assert.equal(tools.length, 2);
  for (const tool of tools) await tool.click();
  for (const tool of tools) assert.equal(await tool.getAttribute("aria-expanded"), "true");
  await captureWithMasks(page, join(baselineDirectory, "chat-two-expanded-sections.png"));
  await tools[0].click();
  assert.equal(await tools[0].getAttribute("aria-expanded"), "false");
  assert.equal(await tools[1].getAttribute("aria-expanded"), "true");
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth), false);
  record("two-tool-sections-expand-independently");
  await browser.evaluate(`(async () => { const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href); bus.reduce({ type: 'snapshot', data: await fetch('/api/state', { cache: 'no-store' }).then(response => response.json()) }); return true; })()`);
  await browser.wait(`document.querySelector('#chat-log') && !document.querySelector('#chat-log').innerText.includes('two independent sections')`, "expanded-tool fixture restored");

  await settleSession(sessionID, "a transcript fixture");
  // Item 2er: the delivered file must exist where the chip's probe looks, the
  // session's own folder; it was written only to the legacy workspace, so the
  // probe answered "missing" and the check passed only when it read first.
  const chipFolder = (await state()).sessions[sessionID]?.workspace_dir || args.workspace;
  await mkdir(join(chipFolder, "reports"), { recursive: true });
  await writeFile(join(chipFolder, "reports", "final.txt"), "delivered file\n");
  // Item 2er: the chip renders before its file probe answers and re-renders when
  // it does; read the chip only after that answer, not in between.
  const chipProbe = page.waitForResponse((response) => response.url().includes("/api/files/reports/final.txt") && response.request().method() === "HEAD", { timeout: 30000 }).catch(() => null);
  await browser.evaluate(`(async () => {
    const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    const session = bus.store.sessions[${JSON.stringify(sessionID)}];
    session.run = { ...session.run, status: 'idle' };
    session.chat = [
      { type: 'user', key: 'chip:user', text: 'show delivered file' },
      { type: 'agent', key: 'chip:agent', run_id: 'chip-run', text: 'DELIVERY READY', toolCallIDs: ['chip-write'], done: true },
      { type: 'tool', key: 'chip:tool', callID: 'chip-write', run_id: 'chip-run', name: 'write_file', args: { path: 'reports/final.txt' }, result: { ok: true, file: { path: 'reports/final.txt', bytes: 15 } } },
      { type: 'agent', key: 'chip:final', run_id: 'chip-run', text: '[Download the report](reports/final.txt)', done: true }
    ];
    bus.setSelection('agent_b', ${JSON.stringify(sessionID)});
    await new Promise(resolve => setTimeout(resolve, 120));
    return true;
  })()`);
  await openStepFoldIfDrawn();
  await chipProbe;
  await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  await page.locator('.file-chips .file-chip a').last().waitFor({ state: "visible" });
  const deliveredChip = await page.evaluate(() => {
    const chips = document.querySelectorAll('.file-chips .file-chip');
    const chip = chips[chips.length - 1];
    return {
      text: chip?.innerText || '',
      links: chip?.querySelectorAll('a').length || 0,
      buttons: chip?.querySelectorAll('button').length || 0,
      downloadLinks: chip?.querySelectorAll('a[download]').length || 0,
      linkText: chip?.querySelector('a')?.innerText || '',
      linkTitle: chip?.querySelector('a')?.title || '',
      linkLabel: chip?.querySelector('a')?.getAttribute('aria-label') || '',
      glyph: !!chip?.querySelector('a svg'),
      nameOpenable: !!chip?.querySelector('.file-chip-name.openable'),
      stepsHeaders: chip?.closest('.chat-response')?.querySelectorAll('.chat-work-summary').length || 0,
      gap: chip ? getComputedStyle(chip).gap : '',
      horizontalOverflow: document.documentElement.scrollWidth > document.documentElement.clientWidth
    };
  });
  assert.match(deliveredChip.text, /final\.txt/);
  assert.equal(deliveredChip.links, 1);
  assert.equal(deliveredChip.buttons, 0);
  assert.equal(deliveredChip.downloadLinks, 0);
  // Item 2ep: the folder link is a glyph with "folder" on hover; the name opens the document.
  assert.equal(deliveredChip.linkText, "");
  assert.equal(deliveredChip.linkTitle, "folder");
  assert.equal(deliveredChip.linkLabel, "folder");
  assert.equal(deliveredChip.glyph, true);
  assert.equal(deliveredChip.nameOpenable, true);
  assert.equal(deliveredChip.gap, "8px");
  assert.equal(deliveredChip.horizontalOverflow, false);
  await captureWithMasks(page, join(baselineDirectory, "chat-delivered-folder-link.png"));
  // Item 2w1 (v1.60.88): the reply's one tool call is under the reply's one work head (item 2x4).
  assert.equal(deliveredChip.stepsHeaders, 1, "the reply carries one work head (items 2ql, 2w1)");
  record("delivered-file-chip-folder-link-only");
  await browser.evaluate(`(async () => { const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href); bus.reduce({ type: 'snapshot', data: await fetch('/api/state', { cache: 'no-store' }).then(response => response.json()) }); return true; })()`);
  await browser.wait(`document.querySelector('#chat-log') && !document.querySelector('#chat-log').innerText.includes('DELIVERY READY')`, "delivery fixture restored");

  await settleSession(sessionID, "a transcript fixture");

  await browser.evaluate(`(async () => {
    const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    const session = bus.store.sessions[${JSON.stringify(sessionID)}];
    session.run = { ...session.run, status: 'idle' };
    session.chat = [
      { type: 'user', key: 'prose:user', text: 'keep every prose block visible' },
      { type: 'agent', key: 'prose:first', text: 'FIRST PROSE BLOCK', reasoning: 'FIRST PRIVATE THOUGHT', reasoningTokens: 8, done: true },
      { type: 'tool', key: 'prose:first-tool', name: 'read_file', args: { path: 'first.txt' }, content: 'FIRST TOOL RESULT', result: { ok: true, ms: 4 } },
      { type: 'notice', key: 'prose:first-notice', event: { type: 'compaction', data: { before: 20, after: 10 } } },
      { type: 'agent', key: 'prose:second', text: 'SECOND PROSE BLOCK', reasoning: 'SECOND PRIVATE THOUGHT', reasoningTokens: 9, done: true },
      { type: 'tool', key: 'prose:second-tool', name: 'shell', args: { command: 'echo second' }, content: 'SECOND TOOL RESULT', result: { ok: true, ms: 5 } },
      // Item 2eo: two tool calls keep this a group with a header.
      { type: 'tool', key: 'prose:second-tool-2', name: 'search_text', args: { pattern: 'again' }, content: 'AGAIN', result: { ok: true, ms: 3 } }
    ];
    bus.setSelection('agent_b', ${JSON.stringify(sessionID)});
    await new Promise(resolve => setTimeout(resolve, 120));
    return true;
  })()`);
  // Item 2w2 (v1.60.88): text from a turn that made a tool call is interstitial. Both
  // turns here made one, so the reply has no final prose: the head stands alone, and
  // opened, its one flat list holds each turn's line followed by that turn's steps,
  // in the order recorded. The head is one element throughout (item 2w1) (item 2x4).
  const workHead = await page.locator(".chat-response").last().locator(".chat-work-summary").elementHandle();
  assert.ok(workHead, "the reply's work head must be actionable");
  const initial = await page.evaluate(() => {
    const response = [...document.querySelectorAll('.chat-response')].at(-1);
    return {
      prose: [...response.querySelectorAll('.chat-response-prose')].map(node => node.innerText),
      worked: response.querySelector('.chat-work-summary-toggle')?.innerText || '',
      rows: response.querySelectorAll('.chat-work-rows > *').length
    };
  });
  assert.deepEqual(initial.prose, []);
  // two tool turns.
  assert.equal(initial.worked, "Read a file, ran a command, used search_text");
  assert.equal(initial.rows, 0);
  await page.locator(".chat-response").last().locator(".chat-work-summary-toggle").click();
  const expandedProse = await page.evaluate((head) => {
    const response = [...document.querySelectorAll('.chat-response')].at(-1);
    return {
      prose: [...response.querySelectorAll('.chat-response-prose')].map(node => node.innerText),
      rows: [...response.querySelectorAll('.chat-work-rows > *')].map(row => row.dataset.entryKey || (row.classList.contains('chat-work-narration') ? `line:${row.innerText}` : row.className)),
      nested: response.querySelectorAll('.chat-work-rows [data-entry-key] [data-entry-key]').length,
      headStable: head === response.querySelector('.chat-work-summary') && head.isConnected,
      text: response.innerText
    };
  }, workHead);
  assert.deepEqual(expandedProse.prose, []);
  assert.deepEqual(expandedProse.rows, [
    "line:FIRST PROSE BLOCK", "thought:prose:first", "prose:first-tool", "prose:first-notice",
    "line:SECOND PROSE BLOCK", "thought:prose:second", "prose:second-tool", "prose:second-tool-2"
  ]);
  assert.equal(expandedProse.nested, 0);
  assert.equal(expandedProse.headStable, true);
  assert.match(expandedProse.text, /compacted −10 tokens/);
  await page.setViewportSize({ width: 320, height: 720 });
  const narrowProse = await browser.evaluate(`(() => {
    const response = [...document.querySelectorAll('.chat-response')].at(-1);
    const content = response.querySelector('.chat-response-content').getBoundingClientRect();
    const fold = response.querySelector('.chat-work-fold').getBoundingClientRect();
    const log = document.querySelector('#chat-log');
    return {
      foldLeft: fold.left,
      foldRight: fold.right,
      contentLeft: content.left,
      contentRight: content.right,
      logOverflow: log.scrollWidth - log.clientWidth,
      pageOverflow: document.documentElement.scrollWidth - document.documentElement.clientWidth
    };
  })()`);
  assert.ok(narrowProse.foldLeft >= narrowProse.contentLeft && narrowProse.foldRight <= narrowProse.contentRight + 0.5, JSON.stringify(narrowProse));
  assert.ok(narrowProse.logOverflow <= 0 && narrowProse.pageOverflow <= 0, JSON.stringify(narrowProse));
  await page.setViewportSize({ width: 1250, height: 975 });
  record("finished-work-fold-restores-prose-and-steps-no-horizontal-scroll");
  await browser.evaluate(`(async () => { const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href); bus.reduce({ type: 'snapshot', data: await fetch('/api/state', { cache: 'no-store' }).then(response => response.json()) }); return true; })()`);
  await browser.wait(`document.querySelector('#chat-log') && !document.querySelector('#chat-log').innerText.includes('FIRST PROSE BLOCK')`, "prose fixture restored");

  const geometry = await browser.evaluate(`(() => { const textarea=document.querySelector('#chat-task').getBoundingClientRect(); const row=document.querySelector('.chat-composer-row').getBoundingClientRect(); const handle=document.querySelector('#chat-resize-handle').getBoundingClientRect(); const send=document.querySelector('#chat-send').getBoundingClientRect(); const stop=document.querySelector('#chat-send').getBoundingClientRect(); return {textarea:textarea.width,row:row.width,rowHeight:row.height,handleHeight:handle.height,handleCursor:getComputedStyle(document.querySelector('#chat-resize-handle')).cursor,send:{width:send.width,height:send.height},stop:{width:stop.width,height:stop.height}}; })()`);
  assert.ok(geometry.textarea >= geometry.row - 50, JSON.stringify(geometry));
  // Item 2qm: the resize handle is a dedicated four-pixel top edge.
  assert.ok(geometry.handleHeight === 4 && geometry.handleCursor === "row-resize", JSON.stringify(geometry));
  assert.deepEqual(geometry.send, geometry.stop, JSON.stringify(geometry));
  assert.ok(Math.abs(geometry.send.height - 24) < 0.01, JSON.stringify(geometry));
  record("composer-flex-width-expand-robot-tab-plus-equal-controls");

  // Item 2ha: the operator asked for the three composer controls to be one
  // family - "i want all 3 icons normalized". Measured, not eyeballed: the hit
  // target, the glyph box and the stroke, at 100% and at 150%.
  const controlFamily = async () => browser.evaluate(`(() => {
    const read = (selector) => {
      const node = document.querySelector(selector);
      if (!node) return null;
      const box = node.getBoundingClientRect();
      const style = getComputedStyle(node);
      const glyph = node.querySelector(".composer-glyph");
      const glyphBox = glyph ? glyph.getBoundingClientRect() : null;
      const glyphStyle = glyph ? getComputedStyle(glyph) : null;
      return {
        target: { width: Math.round(box.width * 100) / 100, height: Math.round(box.height * 100) / 100 },
        background: style.backgroundColor,
        glyph: glyphBox ? { width: Math.round(glyphBox.width * 100) / 100, height: Math.round(glyphBox.height * 100) / 100 } : null,
        stroke: glyphStyle ? glyphStyle.strokeWidth : null,
        fill: glyphStyle ? glyphStyle.fill : null,
      };
    };
    // Item 36f: the paperclip is gone; the microphone keeps the composer family in its new row.
    return { mic: read("#chat-mic"), send: read("#chat-send") };
  })()`);
  const familyAt = {};
  for (const zoom of [1, 1.5]) {
    await page.evaluate((value) => { document.body.style.zoom = value === 1 ? "" : String(value); }, zoom);
    await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
    familyAt[zoom] = await controlFamily();
    const family = familyAt[zoom];
    for (const name of ["mic", "send"]) assert.ok(family[name], `${name} is missing at ${zoom}: ${JSON.stringify(family)}`);
    // Item 2qm/36f: the microphone and Send are one composer family: one width, glyph box,
    // stroke, fill and background; the mic takes the 20px height of the row it now sits in.
    assert.equal(family.mic.target.width, family.send.target.width, JSON.stringify({ zoom, family }));
    assert.deepEqual(family.send.glyph, family.mic.glyph, JSON.stringify({ zoom, family }));
    assert.equal(family.send.stroke, family.mic.stroke, JSON.stringify({ zoom, family }));
    assert.equal(family.send.background, family.mic.background, JSON.stringify({ zoom, family }));
    for (const name of ["mic", "send"]) assert.equal(family[name].fill, "none", JSON.stringify({ zoom, family }));
  }
  await page.evaluate(() => { document.body.style.zoom = ""; });
  // The stop state is the octagon it always was, and it is the same target.
  const octagon = await browser.evaluate(`(() => {
    const button = document.querySelector("#chat-send");
    button.classList.add("stop-sign");
    if (!button.querySelector(":scope > span[aria-hidden]")) {
      const mark = document.createElement("span");
      mark.setAttribute("aria-hidden", "true");
      button.append(mark);
    }
    const style = getComputedStyle(button);
    const box = button.getBoundingClientRect();
    const glyph = button.querySelector(".composer-glyph");
    const result = {
      clip: style.clipPath,
      target: { width: Math.round(box.width * 100) / 100, height: Math.round(box.height * 100) / 100 },
      glyphHidden: glyph ? getComputedStyle(glyph).display === "none" : null,
      square: !!button.querySelector(":scope > span[aria-hidden]"),
    };
    button.classList.remove("stop-sign");
    button.querySelector(":scope > span[aria-hidden]")?.remove();
    return result;
  })()`);
  assert.match(octagon.clip, /polygon/, JSON.stringify(octagon));
  // Item 2me (b): the stop octagon is the SEND control on the composer corner, so
  // it is compared against the corner family's size, not against the paperclip in
  // the strip, which 2me sized to its glyph.
  assert.deepEqual(octagon.target, familyAt[1].send.target, JSON.stringify({ octagon, family: familyAt[1] }));
  assert.equal(octagon.glyphHidden, true, JSON.stringify(octagon));
  assert.equal(octagon.square, true, JSON.stringify(octagon));
  composerFamilyEvidence = { at100: familyAt[1], at150: familyAt[1.5], octagon };
  record("composer-three-controls-are-one-family");

  events = await sessionEvents(sessionID);
  const beforePlanRegistration = events.at(-1)?.seq || 0;
  // Item 2w6 (v1.60.89): planning is opt-in and a repo is added on the Repos page; the
  // chat's own registration path left with internal/agent/plan_registration.go. The same
  // words are now an ordinary message: answered, and nothing registered (item 2x4).
  await setTask(`Add ${bound} as a plan`);
	const planRegistrationStopped = await waitEvent(sessionID, (event) => event.seq > beforePlanRegistration && event.type === "run.stopped", "the plan message's run stopped");
	assert.equal(planRegistrationStopped.data.reason, "done");
	await waitProjectedChatText(sessionID, "Acceptance response.", "the plan message answered as an ordinary message");
	events = await sessionEvents(sessionID);
	assert.equal(events.some((event) => event.seq > beforePlanRegistration && event.type === "message.appended" && event.data?.message?.role === "harness"), false);
	assert.equal(events.some((event) => event.seq > beforePlanRegistration && event.type === "approval.required"), false);
	assert.equal(await page.locator(".approval-card").count(), 0);
	assert.equal((await json(`http://127.0.0.1:${appPort}/api/repositories`)).some((repo) => repo.repo === bound), false);
	record("plan-message-registers-nothing-2w6");
	// the operator adds the repo on the Repos page, as 2w6 has it; the inspection below runs in it.
	await json(`http://127.0.0.1:${appPort}/api/repositories`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": (await state()).mutation_token }, body: JSON.stringify({ path: bound }) });
	assert.equal((await json(`http://127.0.0.1:${appPort}/api/repositories`)).some((repo) => repo.repo === bound), true);
	events = await sessionEvents(sessionID);
	const beforeInspectionApproval = events.at(-1)?.seq || 0;
	await setTask(`Please inspect acceptance directory "${bound}" and report.`);
	await waitEvent(sessionID, (event) => event.seq > beforeInspectionApproval && event.type === "tool.call" && event.data?.name === "shell", "ordinary shell call after split was turned off");
	await waitProjectedChatText(sessionID, "Acceptance answer rendered after the approved shell call.", "answer rendered");
  events = await sessionEvents(sessionID);
  assert.equal(events.some((event) => event.seq > beforeInspectionApproval && event.type === "approval.required" && event.data?.name === "shell.operator_command"), false);
  assert.ok(events.some((event) => event.type === "tool.result" && event.data.name === "shell" && event.data.ok === true), JSON.stringify(events.filter((event) => event.seq > beforeInspectionApproval && (event.type.startsWith("tool.") || event.type.startsWith("approval.") || event.type === "shell.grant")).map((event) => ({ seq: event.seq, type: event.type, data: event.data }))));
  const fullWidthRows = await browser.evaluate(`(() => { const row=document.querySelector('.chat-response'), content=row?.querySelector(':scope > .chat-response-content'), style=getComputedStyle(row); return {innerWidth:row.getBoundingClientRect().width-parseFloat(style.paddingLeft)-parseFloat(style.paddingRight),contentWidth:content?.getBoundingClientRect().width||0,speakers:document.querySelectorAll('#chat-log .chat-speaker').length,names:[...document.querySelectorAll('#chat-log > .chat-entry')].map(item=>item.getAttribute('aria-label'))}; })()`);
  assert.ok(Math.abs(fullWidthRows.innerWidth - fullWidthRows.contentWidth) < 1, JSON.stringify(fullWidthRows)); assert.equal(fullWidthRows.speakers, 0); assert.ok(fullWidthRows.names.includes("you") && fullWidthRows.names.includes("agent_b"), JSON.stringify(fullWidthRows));
  record("plan-registration-tool-answer-full-width-spoken-author");

  const beforeLiveTool = (await sessionEvents(sessionID)).at(-1)?.seq || 0;
  await setTask("acceptance: live tool");
  await waitEvent(sessionID, (event) => event.seq > beforeLiveTool && event.type === "tool.call" && event.data?.name === "shell", "slow live shell call");
  await waitEvent(sessionID, (event) => event.seq > beforeLiveTool && event.type === "stage" && event.data?.stage === "execute" && event.data?.state === "enter", "slow live shell execute stage");
  await sleep(200);
  const liveToolState = await browser.evaluate(`({ status: (document.querySelector('#chat-notice .chat-notice-text')?.innerText || '').toLowerCase(), carets: document.querySelectorAll('.stream-caret').length, text: document.querySelector('#chat-log')?.innerText || '' })`);
  assert.match(liveToolState.status, /^running shell(?:\s|$)/);
  assert.equal(liveToolState.carets, 0, JSON.stringify(liveToolState));
  assert.equal(await browser.evaluate(`getComputedStyle(document.querySelector('.chat-list-row.selected .chat-list-state')).backgroundColor`), await browser.evaluate(`(() => { const probe=document.createElement('span'); probe.style.color='var(--signal)'; document.body.append(probe); const value=getComputedStyle(probe).color; probe.remove(); return value; })()`));
  await captureWithMasks(page, join(baselineDirectory, "chat-live-tool.png"));
  const compactionState = (await state()).sessions[sessionID];
  assert.ok(Number.isInteger(compactionState.compaction_count || 0));
  assert.ok(Number.isInteger(compactionState.compaction_model_calls || 0));
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth), 0);
  await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
  await browser.wait(`document.querySelector('#chat-task')`, "chat restored after the live-run proof");
  await waitProjectedChatText(sessionID, "LIVE TOOL COMPLETE", "live-tool final answer");
  record("live-stage-slow-tool-and-stream-caret-lifecycle");

  await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
	await browser.wait(`location.pathname==='/chat' && document.querySelector('#settings-page') && !document.querySelector('.shell-settings')`, "the Settings sheet and gear-free strip on the chat");
  await openSettings();
  await browser.wait(`!document.querySelector('#settings-page').hidden`, "Settings open");
  assert.equal(await clickText(".settings-nav button", "Storage"), true);
  await browser.wait(`!document.querySelector('#settings-page').hidden && document.querySelector('.settings-content')?.querySelector('[data-path="operator_files.log_retention_days"]')`, "operator-file Storage settings");
  const folderSettings = await browserText(".settings-content");
  for (const text of ["Attachments", "Empty", "Logs"]) assert.ok(folderSettings.includes(text), `Storage settings missing ${text}`);
  assert.equal(folderSettings.includes("Adopt repository instructions"), false);
  assert.equal(await page.locator('[data-path="operator_files.log_retention_days"]').inputValue(), "30");
  assert.equal(await readFile(join(bound, "AGENTS.md"), "utf8"), "Use the acceptance rules.\n");
  record("scratch-operator-files");
  // Item 30v reverses 2fn: no Settings row, in any section, carries a sentence, on hover or not.
  const settingsSections = await page.locator(".settings-nav button").allInnerTexts();
  const rowsWithoutHover = [];
  let settingsRows = 0;
  for (const section of settingsSections) {
    assert.equal(await clickText(".settings-nav button", section), true);
    await sleep(150);
    const rows = await browser.evaluate(`[...document.querySelectorAll('.settings-content .setting-row')].map((row) => ({ label: row.querySelector('label')?.textContent.trim() || '', title: (row.getAttribute('title') || '').trim() }))`);
    settingsRows += rows.length;
    for (const row of rows) if (row.title) rowsWithoutHover.push(`${section}: ${row.label}`);
  }
  assert.ok(settingsRows >= 30, `Settings rows enumerated: ${settingsRows}`);
  assert.deepEqual(rowsWithoutHover, [], "no Settings row carries hover text");
  record("settings-rows-carry-no-hover-text");
  assert.deepEqual(settingsSections.map((name) => name.trim()).slice(0, 3), ["Models", "Agents", "Skills"]);
  assert.equal(await page.locator('.settings-nav [data-id="storage"] img.shell-page-chip').count(), 0);
  assert.equal(await clickText(".settings-nav button", "Storage"), true);
  await browser.wait(`location.hash === '#settings/storage' && [...document.querySelectorAll('#settings-page .settings-subhead')].some(node => node.textContent === 'Workspace history')`, "Storage draws workspace history in the Settings pane");
  await browser.wait(`document.querySelector('#settings-page [data-action="close"]')?.title === 'Close'`, "the Settings X is ready while Storage is open");
  await page.getByTitle("Close").click();
  await browser.wait(`location.pathname === '/chat' && document.querySelector('#chat-task')`, "closing the sheet on Storage returns to the chat");
  assert.equal(await page.locator('.agent-tab-wrap-surface').count(), 0);
  record("settings-storage-repositories-open-and-close");
  await openSettings();
  await browser.wait(`document.querySelector('#settings-page') && !document.querySelector('#settings-page').hidden`, "Settings reopened after Storage");
  assert.equal(await clickText(".settings-nav button", "Permissions"), true);
  await browser.wait(`document.querySelector('[data-action="untrusted-operator-toggle"]')`, "Permissions keeps outside content confirmation");
  assert.equal(await page.locator('[data-action="operator-context"], [data-action="service-identity-toggle"]').count(), 0);
  record("settings-retired-identity-absent");
  consoleErrors.length = 0;
  await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
  await browser.wait(`document.querySelector('#chat-task')`, "chat for the clean-surface check");
  await openPanel("activity", sessionID);
  await sleep(500);
  assert.deepEqual(consoleErrors, [], "ordinary pages log no console errors");
  const favicon = await fetch(`http://127.0.0.1:${appPort}/favicon.ico`);
  assert.equal(favicon.status, 200, "/favicon.ico serves the icon");
  record("clean-panel-on-ordinary-pages");
	await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
	await browser.wait(`document.querySelector('#chat-task')`, "chat restored after settings");
	await browser.wait(`document.querySelector('.chat-list-row.selected')?.dataset.session === ${JSON.stringify(sessionID)} && document.querySelector('#chat-task') && !document.querySelector('#chat-task').disabled && document.querySelector('.chat-jump')`, "UI error relay session projection ready");
	const jumpGeometry = await page.evaluate(() => {
		const jump = document.querySelector(".chat-jump"), composer = document.querySelector("#chat-composer");
		jump.hidden = false; jump.style.setProperty("display", "grid", "important");
		const box = (node) => { const value = node.getBoundingClientRect(); return { left: value.left, right: value.right, top: value.top, bottom: value.bottom, width: value.width, height: value.height }; };
		return { jump: box(jump), glyph: box(jump.querySelector("svg")), input: box(document.querySelector("#chat-task")), composer: box(composer), name: jump.ariaLabel, title: jump.title };
	});
	assert.equal(jumpGeometry.name, "Jump to latest");
	assert.equal(jumpGeometry.title, "Jump to latest");
	// Item 30b: small and centred above the message box.
	assert.ok(jumpGeometry.jump.width >= 24 && jumpGeometry.jump.height >= 24 && jumpGeometry.jump.width <= 28, JSON.stringify(jumpGeometry));
	assert.ok(Math.abs((jumpGeometry.jump.left + jumpGeometry.jump.right - jumpGeometry.input.left - jumpGeometry.input.right) / 2) <= 1, JSON.stringify(jumpGeometry));
	assert.ok(Math.abs((jumpGeometry.jump.top + jumpGeometry.jump.bottom - jumpGeometry.glyph.top - jumpGeometry.glyph.bottom) / 2) <= 0.5, JSON.stringify(jumpGeometry));
	assert.ok(jumpGeometry.jump.bottom <= jumpGeometry.composer.top, JSON.stringify(jumpGeometry));
	await page.screenshot({ path: join(args.evidence, "rel-1.46.0-w4-jump-arrow.png") });
	await page.evaluate(() => { const jump = document.querySelector(".chat-jump"); jump.style.removeProperty("display"); jump.click(); });
	await browser.wait(`document.querySelector('.chat-jump').hidden`, "jump arrow returns to latest and hides");
	record("jump-arrow-centred-and-behaviour");
	events = await sessionEvents(sessionID);
	const beforeUIError = events.at(-1)?.seq || 0;
	await browser.evaluate(`(() => { console.error('acceptance UI relay'); return true; })()`);
	await waitEvent(sessionID, (event) => event.type === "ui.error" && event.seq > beforeUIError && event.data?.kind === "console.error" && event.data?.message?.includes("acceptance UI relay") && event.data?.location?.includes(`/chat?session=${sessionID}`), "UI error relay: console.error");
	await browser.evaluate(`(() => { setTimeout(() => { throw new Error('acceptance unhandled exception'); }, 0); return true; })()`);
	await waitEvent(sessionID, (event) => event.type === "ui.error" && event.seq > beforeUIError && event.data?.kind === "unhandled exception" && event.data?.message?.includes("acceptance unhandled exception") && event.data?.location?.includes(`/chat?session=${sessionID}`), "UI error relay: unhandled exception");
	await browser.evaluate(`(() => { Promise.reject(new Error('acceptance unhandled rejection')); return true; })()`);
	await waitEvent(sessionID, (event) => event.type === "ui.error" && event.seq > beforeUIError && event.data?.kind === "unhandled rejection" && event.data?.message?.includes("acceptance unhandled rejection") && event.data?.location?.includes(`/chat?session=${sessionID}`), "UI error relay: unhandled rejection");
	record("ui-error-relay-three-sources-session-location-jsonl");

  await setTask("acceptance: stop");
  await browser.wait(`document.querySelector('#chat-send').dataset.mode === 'stop'`, "stop enabled");
  await browser.wait(`(() => { const text=(document.querySelector('#chat-notice .chat-notice-text')?.innerText || '').toLowerCase(); return text.length > 0 && /\\d+(?:m\\d\\d)?s$/.test(text) && !/0 tokens/.test(text); })()`, "stop request phase and clock");
  const liveStop = await browser.evaluate(`(() => {
    const button = document.querySelector('#chat-send');
    const box = button.getBoundingClientRect();
    const style = getComputedStyle(button);
    return {
      status: (document.querySelector('#chat-notice .chat-notice-text')?.innerText || '').toLowerCase(),
      mode: button.dataset.mode,
      background: style.backgroundColor,
      visible: style.display !== 'none' && style.visibility !== 'hidden' && Number(style.opacity) > 0,
      withinViewport: box.left >= 0 && box.top >= 0 && box.right <= innerWidth && box.bottom <= innerHeight,
    };
  })()`);
  assert.equal(liveStop.mode, "stop", JSON.stringify(liveStop));
  assert.equal(liveStop.visible, true, JSON.stringify(liveStop));
  assert.equal(liveStop.withinViewport, true, JSON.stringify(liveStop));
  assert.notEqual(liveStop.background, "rgba(0, 0, 0, 0)", JSON.stringify(liveStop));
	const stopPixels = decodePNG(await page.locator("#chat-send").screenshot({ animations: "disabled" }));
	let alarmPixels = 0;
	for (let offset = 0; offset < stopPixels.data.length; offset += 4) {
		if (stopPixels.data[offset] === 0xE4 && stopPixels.data[offset + 1] === 0x62 && stopPixels.data[offset + 2] === 0x4F && stopPixels.data[offset + 3] === 0xFF) alarmPixels++;
	}
	assert.ok(alarmPixels > 200, `live Stop button is not painted alarm red: ${alarmPixels} exact pixels`);
  assert.match(liveStop.status, /\d+(?:m\d\d)?s$/, JSON.stringify(liveStop));
  assert.doesNotMatch(liveStop.status, /0 tokens/, JSON.stringify(liveStop));
  const stopStart = Date.now();
  await page.locator("#chat-send").click();
  await browser.wait(`document.querySelector('#chat-send').dataset.mode === 'send'`, "stop completed", 1000);
  assert.ok(Date.now() - stopStart < 1000, `Stop took ${Date.now() - stopStart} ms`);
  await waitEvent(sessionID, (event) => event.type === "run.stopped" && event.data.reason === "aborted_mid_model", "stopped run");
  record("stop-visible-reachable-and-under-one-second");

  // Item 2tl: Stop during a long tool returns a message sent while stopping to
  // the composer. Clearing it and sending B must never release A later.
  events = await sessionEvents(sessionID);
  const beforeStopMidTool = events.at(-1)?.seq || 0;
  await setTask("acceptance: stop mid tool");
  await waitEvent(sessionID, (event) => event.seq > beforeStopMidTool && event.type === "stage" && event.data?.stage === "execute" && event.data?.state === "enter", "60 s tool executing");
  await page.locator("#chat-send").click();
  const sentWhileStopping = await page.evaluate(async (sessionID) => {
    const bus = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    const token = bus.store.mutation_token;
    const response = await fetch("/api/message", { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": token }, body: JSON.stringify({ session_id: sessionID, text: "acceptance: sent while stopping" }) });
    return response.status;
  }, sessionID);
  assert.equal(sentWhileStopping, 202);
  const stoppedMidTool = await waitEvent(sessionID, (event) => event.seq > beforeStopMidTool && event.type === "run.stopped" && event.data?.reason === "aborted_mid_tool", "stopped mid-tool", 10000);
  assert.equal(stoppedMidTool.data.queue_held, false, "Stop must not retain a held queue");
  await browser.wait(`document.querySelector('#chat-task')?.value.includes('acceptance: sent while stopping')`, "stopped message returned to composer");
  await captureWithMasks(page, join(args.evidence, "captures", "queued-box-after-stop.png"));
  events = await sessionEvents(sessionID);
  assert.equal(events.some((event) => event.seq > stoppedMidTool.seq && (event.type === "run.started" || event.type === "model.unreachable")), false, "the held message ran, or the stop read as an outage");
  await browser.wait(`[...document.querySelectorAll('#chat-log > .chat-notice-row')].some((row) => row.innerText.startsWith('stopped mid-tool'))`, "stopped-mid-tool marker in the transcript");
  await setTask("acceptance: resume after stop");
  await waitProjectedChatText(sessionID, "Resumed after the stop.", "resume after stop");
  events = await sessionEvents(sessionID);
  const afterStopUsers = events.filter((event) => event.seq > stoppedMidTool.seq && event.type === "message.appended" && event.data.message?.role === "user").map((event) => event.data.message.content);
  assert.deepEqual(afterStopUsers, ["acceptance: resume after stop"]);
  record("stop-mid-tool-returns-unsent-message");

	events = await sessionEvents(sessionID);
	const beforeQueueLeader = events.at(-1)?.seq || 0;
	await setTask("acceptance: queue leader");
	await waitEvent(sessionID, (event) => event.seq > beforeQueueLeader && event.type === "model.request", "queue leader model request");
	await browser.wait(`document.querySelector('#chat-send').dataset.mode === 'stop'`, "queue leader running");
	await setTask("acceptance: queued follower");
	await waitEvent(sessionID, (event) => event.type === "message.queued" && event.data.position === 1, "message.queued");
	await browser.wait(`[...document.querySelectorAll('#chat-log .chat-user')].some((row) => row.innerText.includes('acceptance: queued follower') && row.querySelector('.chat-queued-state'))`, "queued bubble");
	await captureWithMasks(page, join(args.evidence, "captures", "queued-bubble.png"));
  releaseQueue?.();
  await waitProjectedChatText(sessionID, "Queued follower completed.", "queued follower answer");
	await browser.wait(`[...document.querySelectorAll('#chat-log .chat-user')].some((row) => row.innerText.includes('acceptance: queued follower') && !row.querySelector('.chat-queued-state'))`, "queued label removed");
	await captureWithMasks(page, join(args.evidence, "captures", "queued-delivered.png"));
  events = await sessionEvents(sessionID);
  const queueUsers = events.filter((event) => event.type === "message.appended" && event.data.message?.role === "user").map((event) => event.data.message.content);
  assert.ok(queueUsers.indexOf("acceptance: queue leader") < queueUsers.indexOf("acceptance: queued follower"));
  record("active-run-next-step-delivery");

  await dropFile("phone-note.txt", "text/plain", Buffer.from("operator attachment bytes\n"));
  // The active upload and the ready attachment intentionally share this row
  // class. The ready bubble has its remove action; the in-progress row does not.
  await browser.wait(`[...document.querySelectorAll('.chat-pending-file')].some(item=>item.innerText.includes('phone-note.txt') && item.querySelector('.attachment-bubble-remove'))`, "pending attachment ready");
  await setTask("acceptance: attachment");
  await waitProjectedChatText(sessionID, "Attachment received and rendered.", "attachment answer");
  await waitEvent(sessionID, (event) => event.type === "message.appended" && event.data.message?.attachments?.length === 1, "attachment JSONL");
  record("attachment-dropped-on-page");
  record("attachment-screen-jsonl");
  const svg = Buffer.from('<svg xmlns="http://www.w3.org/2000/svg"><text>TEXT SVG ACCEPTANCE</text></svg>');
  await dropFile("agent.svg", "image/svg+xml", svg);
  await browser.wait(`[...document.querySelectorAll('.chat-pending-file')].some(item=>item.innerText.includes('agent.svg') && !item.innerText.includes('uploading'))`, "SVG pending attachment ready");
  assert.equal(await page.locator(".chat-pending-file .chat-attachment-warning").count(), 0);
  const beforeSVG = (await sessionEvents(sessionID)).at(-1)?.seq || 0;
  await setTask("acceptance: attachment SVG");
  await waitProjectedChatText(sessionID, "Attachment received and rendered.", "SVG attachment answer");
  const svgMessage = await waitEvent(sessionID, (event) => event.seq > beforeSVG && event.type === "message.appended" && event.data.message?.attachments?.some((item) => item.path.endsWith("agent.svg")), "SVG attachment retained");
  assert.equal(svgMessage.data.message.attachments.find((item) => item.path.endsWith("agent.svg"))?.kind, "text");
  record("svg-attachment-text-on-text-connection");

  const afterSettingsTest = await state();
  const testedConnection = afterSettingsTest.config.connections.find((connection) => connection.id === "acceptance");
  await json(`http://127.0.0.1:${appPort}/api/config`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": afterSettingsTest.mutation_token },
    body: JSON.stringify({ connections: [{ ...testedConnection, probe_mode: "off", capabilities: {
      ...testedConnection.capabilities, connection: "agentb-fake", n_ctx: 32768, tokenize: true,
      apply_template: true, apply_template_tools: true, streaming: true, tool_calls: true,
      document_input: false, image_input: false, vision: "rejected", cached_tokens: true,
      findings: ["acceptance fake"],
    } }] }),
  });
  const ocrPNG = await page.evaluate(async () => {
    const canvas = document.createElement("canvas");
    canvas.width = 900;
    canvas.height = 220;
    const context = canvas.getContext("2d");
    context.fillStyle = "white";
    context.fillRect(0, 0, canvas.width, canvas.height);
    context.fillStyle = "black";
    context.font = "32px Consolas";
    context.fillText("AgentB OCR acceptance", 40, 80);
    context.fillText("ERROR 42 sample stack trace", 40, 140);
    return canvas.toDataURL("image/png").split(",")[1];
  });
  await dropFile("ocr-acceptance.png", "image/png", Buffer.from(ocrPNG, "base64"));
  await browser.wait(`[...document.querySelectorAll('.chat-pending-file')].some(item=>item.innerText.includes('ocr-acceptance.png') && item.innerText.includes('sent as text'))`, "OCR attachment ready");
  const ocrAttachment = page.locator(".chat-pending-file").filter({ hasText: "ocr-acceptance.png" });
  assert.match(await ocrAttachment.innerText(), /sent as text/);
  assert.doesNotMatch(await ocrAttachment.innerText(), /cannot read images/);
  // Item 2ga: a capture of a finished run waits until the page shows it
  // finished — Stop idle — and two frames have painted, or it races the run.
  await browser.wait(`document.querySelector('#chat-send')?.dataset.state === 'idle'`, "run idle before the OCR capture");
  // v1.1.3/W7 waited for the scroll to stop moving; v1.2.2/W3 pins where it
  // stops, because stillness alone let two runs of one build settle a
  // screenful apart. The race was in the capture, not in the product.
  // Item 2gz (v1.2.4): the whole-page transcript photograph is retired. What
  // it proved is asserted above and below this line; what it ADDED was a
  // picture of a live transcript, whose rows move with how far a run got and
  // with measured token counts - the reflow that withheld v1.2.2. The
  // transcript is photographed from a checked-in journal instead, by
  // scripts/transcript-fixture-captures.mjs, with no masks at all.
  await setTask("acceptance: attachment OCR");
  await waitProjectedChatText(sessionID, "Attachment received and rendered.", "OCR attachment answer");
  const ocrMessage = await waitEvent(sessionID, (event) => event.type === "message.appended" && event.data.message?.attachments?.some((item) => item.path.endsWith("ocr-acceptance.png")), "OCR attachment retained in JSONL");
  process.stdout.write(`OCR ATTACHMENTS ${JSON.stringify(ocrMessage.data.message.attachments.map((item) => ({ path: item.path, kind: item.kind, sidecar: item.sidecar || "" })))}\n`);
  assert.equal(ocrMessage.data.message.attachments.length, 1);
  record("trusted-image-input-ocr-sidecar-before-send-and-retained");

  // Item 2qc restores only the newest history page. The live DOM can contain
  // older rows accumulated during this run, so compare the newest rendered
  // content rather than assuming the journal's first row is still in page 1.
  await page.reload();
  await waitProjectedChatText(sessionID, "Attachment received and rendered.", "chat reopen");
  await browser.wait(`document.querySelectorAll('#chat-log .chat-entry').length > 1`, "chat rows restored after reopen");
  const afterReload = await browserText("#chat-log");
  assert.match(afterReload, /acceptance: attachment OCR/);
  assert.match(afterReload, /Attachment received and rendered\./);
  record("chat-reopen-restores-newest-page-and-jsonl");

  events = await sessionEvents(sessionID);
  const beforeSlowAccounting = Math.max(0, ...events.map((event) => event.seq || 0));
  slowAccountingArmed = true;
  slowAccountingTrace.push({ action: "armed", at: Date.now() });
  await setTask(`acceptance: slow accounting ${"payload ".repeat(800)}`);
  const slowMessage = await waitEvent(sessionID, (event) => event.seq > beforeSlowAccounting && event.type === "message.appended" && event.data?.message?.content?.startsWith("acceptance: slow accounting"), "slow-accounting message", 12000);
  const slowRun = await waitEvent(sessionID, (event) => event.seq > slowMessage.seq && event.type === "run.started" && event.data?.user_message_id === slowMessage.data.message.id, "slow-accounting run", 12000);
  const accountingBudget = await waitEvent(sessionID, (event) => event.run_id === slowRun.run_id && event.type === "budget", "slow-accounting budget", 30000);
  const slowStop = await waitEvent(sessionID, (event) => event.run_id === slowRun.run_id && event.type === "run.stopped" && event.seq > accountingBudget.seq, "slow-accounting run stopped", 20000);
  process.stdout.write(`SLOW ACCOUNTING WAIT ${JSON.stringify({ message_seq: slowMessage.seq, run_id: slowRun.run_id, budget_seq: accountingBudget.seq, stopped_seq: slowStop.seq, reason: slowStop.data.reason })}\n`);
  assert.equal(slowStop.data.reason, "done");
  await waitProjectedChatText(sessionID, "Slow accounting recovered with an estimate.", "slow-accounting answer", 20000);
  await browser.wait(`document.querySelector('.chat-budget-tip')?.innerText.length > 0`, "occupancy label");
  const occupancy = await page.locator(".chat-budget-tip").innerText();
  const projectedBudget = (await state()).sessions[sessionID].budget;
  assert.equal(occupancy.includes("estimated"), projectedBudget.estimated === true, occupancy);
  events = await sessionEvents(sessionID);
  await writeFile(join(args.evidence, "slow-accounting-events.json"), JSON.stringify({ trace: slowAccountingTrace, events: events.filter((event) => event.seq > beforeSlowAccounting).map((event) => ({ seq: event.seq, type: event.type, data: event.data })) }, null, 2));
  assert.ok(events.some((event) => event.run_id === slowRun.run_id && event.type === "budget"));
  record("long-run-accounting-line");

  await stopFake();
  await setTask("acceptance: unreachable");
  await browser.wait(`Array.from(document.querySelectorAll('.chat-work-status, #chat-status-line')).some(node => node.innerText.toLowerCase().includes('model unreachable · trying again'))`, "model retry status", 12000);
  await captureWithMasks(page, join(args.evidence, "captures", "model-retry-status.png"));
	await page.locator("#chat-task").fill("typed meanwhile");
  await browser.wait(`document.querySelector('#chat-status-line')?.innerText.toLowerCase().includes("the model isn't answering")`, "unreachable status");
  await waitEvent(sessionID, (event) => event.type === "model.unreachable", "model.unreachable", 30000);
  await waitEvent(sessionID, (event) => event.type === "run.stopped" && event.data?.reason === "model_unreachable", "unreachable run stopped", 30000);
	await browser.wait(`document.querySelector('#chat-task')?.value === 'acceptance: unreachable\\ntyped meanwhile'`, "unreceived message returned ahead of newer composer text");
  await captureWithMasks(page, join(args.evidence, "captures", "model-message-returned.png"));
  await browser.wait(`[...document.querySelectorAll('#chat-log > .chat-notice-row')].some((row) => row.innerText.includes("The model isn't answering."))`, "flat unreachable notice");
  const unreachableRows = await page.evaluate(() => {
    const rows = [...document.querySelectorAll("#chat-log > .chat-entry")];
    const user = rows.findLastIndex((row) => row.classList.contains("chat-user") && row.innerText.includes("acceptance: unreachable"));
    return {
      user,
      flat_notices: rows.filter((row) => row.classList.contains("chat-notice-row") && row.innerText.includes("your message is back in the box")).length,
    };
  });
	assert.equal(unreachableRows.user, -1, JSON.stringify(unreachableRows));
  assert.equal(unreachableRows.flat_notices, 1, JSON.stringify(unreachableRows));
  // Item 2gz (v1.2.4): the whole-page transcript photograph is retired. What
  // it proved is asserted above and below this line; what it ADDED was a
  // picture of a live transcript, whose rows move with how far a run got and
  // with measured token counts - the reflow that withheld v1.2.2. The
  // transcript is photographed from a checked-in journal instead, by
  // scripts/transcript-fixture-captures.mjs, with no masks at all.
  record("model-unreachable-no-empty-fold-groups");
  await browser.wait(`document.querySelector('.chat-list-row.selected .chat-list-state')?.classList.contains('offline')`, "offline agent eyes");
  assert.equal(await browser.evaluate(`getComputedStyle(document.querySelector('.chat-list-row.selected .chat-list-state')).backgroundColor`), await browser.evaluate(`(() => { const probe=document.createElement('span'); probe.style.color='var(--alarm)'; document.body.append(probe); const value=getComputedStyle(probe).color; probe.remove(); return value; })()`));
  assert.equal(await page.locator("#chat-task").isEnabled(), true);
  assert.equal(await page.locator("#chat-send").isEnabled(), true);
  const unreachableText = await browserText("#chat-notice");
  await setTask("acceptance: recovered");
  // Item 2eo: while the model is unreachable the strip reads that alone, so the
  // queued message is observed on the tape, and the strip is checked for the rule.
  await waitEvent(sessionID, (event) => event.type === "message.queued" && event.data.position === 1 && event.data.text?.includes?.("acceptance: recovered") !== false, "recovery queued");
  assert.equal(unreachableText.trim().toLowerCase(), "the model isn't answering.", "an unreachable model is the whole strip line (item 2eo)");
  assert.equal((await browserText("#chat-notice")).trim().toLowerCase(), "the model isn't answering.", "queued behind an unreachable model, the strip still reads model unreachable alone");
  const automaticRecoveryStarted = Date.now();
  await startFake(modelPort);
  await waitProjectedChatText(sessionID, "Recovered after Retry.", "automatic recovery", 20000);
  await waitEvent(sessionID, (event) => event.type === "model.reachable", "automatic model.reachable");
  assert.ok(Date.now() - automaticRecoveryStarted <= 10000, "automatic recovery exceeded the acceptance bound");
  record("model-unreachable-automatic-release");

  await stopFake();
  events = await sessionEvents(sessionID);
  const retryUnreachableAfter = events.at(-1)?.seq || 0;
  await setTask("acceptance: unreachable retry");
	await waitEvent(sessionID, (event) => event.seq > retryUnreachableAfter && event.type === "model.unreachable", "Retry fixture model.unreachable", 30000);
  await captureWithMasks(page, join(args.evidence, "model-unreachable-retry-before.png"));
  const downProbe = page.waitForResponse((response) => response.url().includes("/probe"));
  await page.locator("#chat-retry-model").click();
  await downProbe;
  assert.equal((await browserText("#chat-notice")).trim().toLowerCase(), "the model isn't answering.");
  assert.doesNotMatch((await browserText("#chat-composer")).toLowerCase(), /unknown field|json:/);
  await captureWithMasks(page, join(args.evidence, "model-unreachable-retry-down.png"));
  await setTask("acceptance: recovered");
  await startFake(modelPort);
  const upProbe = page.waitForResponse((response) => response.url().includes("/probe"));
  await page.locator("#chat-retry-model").click();
  const upProbeResponse = await upProbe;
  assert.equal(upProbeResponse.ok(), true, "reachable Retry probe response");
  assert.equal((await upProbeResponse.json()).status, "passed", "reachable Retry result");
  const retryReachable = await waitEvent(sessionID, (event) => event.seq > retryUnreachableAfter && event.type === "model.reachable", "Retry model.reachable");
  await waitEvent(sessionID, (event) => event.seq > retryReachable.seq && event.type === "run.stopped" && event.data?.reason === "done", "Retry released run completed", 20000);
  assert.equal((await state(sessionID)).sessions[sessionID].model_unreachable || null, null, "Retry recovery projected reachable");
  // Item 2ff: the open page follows the recovery without a reload — the
  // released answer is on screen, and the notice and Retry are gone.
  await browser.wait(`[...document.querySelectorAll('#chat-log *')].filter((node) => node.childElementCount === 0 && node.textContent.trim() === 'Recovered after Retry.').length >= 2`, "recovered answer on the open page");
  await browser.wait(`!document.querySelector('#chat-notice')?.innerText.toLowerCase().includes('unreachable')`, "unreachable notice cleared without a reload");
  await browser.wait(`!document.querySelector('#chat-retry-model') || document.querySelector('#chat-retry-model').hidden`, "Retry absent or hidden without a reload");
  await browser.wait(`!document.querySelector('.chat-list-row.selected .chat-list-state')?.classList.contains('offline')`, "recovered agent eyes");
  await browser.wait(`document.querySelector('.chat-list-row.selected .chat-list-state')?.classList.contains('idle')`, "idle recovered eyes");
  assert.equal(await browser.evaluate(`getComputedStyle(document.querySelector('.chat-list-row.selected .chat-list-state')).backgroundColor`), await browser.evaluate(`(() => { const probe=document.createElement('span'); probe.style.color='var(--mute)'; document.body.append(probe); const value=getComputedStyle(probe).color; probe.remove(); return value; })()`));
  // Item 2ga: a capture of a finished run waits until the page shows it
  // finished — Stop idle — and two frames have painted, or it races the run.
  await browser.wait(`document.querySelector('#chat-send')?.dataset.state === 'idle'`, "run idle before the retry capture");
  await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  await captureWithMasks(page, join(args.evidence, "model-unreachable-retry-back.png"));
  // Item 2gz (v1.2.4): the whole-page transcript photograph is retired. What
  // it proved is asserted above and below this line; what it ADDED was a
  // picture of a live transcript, whose rows move with how far a run got and
  // with measured token counts - the reflow that withheld v1.2.2. The
  // transcript is photographed from a checked-in journal instead, by
  // scripts/transcript-fixture-captures.mjs, with no masks at all.
  record("model-unreachable-retry-release");

  await stopFake();
  events = await sessionEvents(sessionID);
  const testUnreachableAfter = events.at(-1)?.seq || 0;
  await setTask("acceptance: unreachable settings test");
	await waitEvent(sessionID, (event) => event.seq > testUnreachableAfter && event.type === "model.unreachable", "Settings Test fixture model.unreachable", 30000);
  await startFake(modelPort);
  await openSettings();
  await page.locator("#settings-page").waitFor({ state: "visible" });
  const recoveryConnectionEditor = page.locator('.connection-editor [data-action="probe"][data-id="acceptance"]');
  if (!await recoveryConnectionEditor.isVisible()) await page.locator('[data-action="connection-toggle"][data-id="acceptance"]').click();
  // Item 2px (a): Test is in the form; Edit opens it.
  await recoveryConnectionEditor.click();
  await waitEvent(sessionID, (event) => event.seq > testUnreachableAfter && event.type === "model.reachable", "Settings Test model.reachable");
  await page.getByTitle("Close").click();
  assert.equal(await page.locator("#settings-page").isHidden(), true);
  assert.equal((await state()).sessions[sessionID].model_unreachable || null, null);
  record("model-unreachable-settings-test-release");

  events = await sessionEvents(sessionID);
  const beforeBusy = events.at(-1)?.seq || 0;
  await setTask("acceptance: busy");
  const busyEvent = await waitEvent(sessionID, (event) => event.seq > beforeBusy && event.type === "model.busy", "model busy event", 6000);
  await page.waitForTimeout(250);
  const busyStatus = (await page.locator('#chat-notice .chat-notice-text').innerText()).toLowerCase();
  assert.match(busyStatus, /^(?:connecting|loading model|waiting for model|reading [\d.]+k(?: of [\d.]+k)?(?:, [\d.]+k cached)?) · \d+(?:m\d\d)?s$/);
  assert.doesNotMatch(busyStatus, /0 tokens/);
  events = await sessionEvents(sessionID);
  assert.equal(events.slice(events.indexOf(busyEvent)).some((event) => event.type === "run.stopped"), false);
  releaseBusy?.();
  await waitProjectedChatText(sessionID, "Busy model resumed.", "busy resumed");
  await waitEvent(sessionID, (event) => event.type === "run.stopped" && event.seq > busyEvent.seq, "busy run stopped");
  record("model-busy-waits-without-stop");

  // Force this integration case across the boundary from its measured budget;
  // the focused long-run tests exercise the production percentages repeatedly.
  const compactionConfigState = await state();
  const normalContext = compactionConfigState.config.context;
  await json(`http://127.0.0.1:${appPort}/api/config`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": compactionConfigState.mutation_token },
    body: JSON.stringify({ context: { ...normalContext, soft_pct: .04, summary_pct: .05 } }),
  });
  const beforeCompactionSequence = (await sessionEvents(sessionID)).at(-1)?.seq || 0;
  const compactionTask = "acceptance: compaction";
  await setTask(compactionTask);
  await waitEvent(sessionID, (event) => event.type === "run.stopped" && event.seq > beforeCompactionSequence, "compaction run", 30000);
  const compaction = await waitEvent(sessionID, (event) => event.type === "compaction", "compaction", 20000);
  const restoreCompactionConfigState = await state();
  await json(`http://127.0.0.1:${appPort}/api/config`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": restoreCompactionConfigState.mutation_token },
    body: JSON.stringify({ context: normalContext }),
  });
  assert.equal(compaction.data.kind, "fresh");
  assert.ok(compaction.data.before > compaction.data.after, `compaction must free tokens: ${JSON.stringify(compaction.data)}`);
  const afterFreshSequence = (await sessionEvents(sessionID)).at(-1)?.seq || 0;
  await setTask("acceptance: after fresh context");
  await waitEvent(sessionID, (event) => event.type === "run.stopped" && event.seq > afterFreshSequence, "post-compaction run", 20000);
  events = await sessionEvents(sessionID);
  const requests = events.filter((event) => event.type === "model.request" && event.body && event.seq > beforeCompactionSequence);
  const prefix = (event) => JSON.stringify({ system: event.body.messages?.[0], tools: event.body.tools });
  assert.equal(prefix(requests[0]), prefix(requests.at(-1)));
  const summaryEvent = events.findLast((event) => event.type === "message.appended" && event.data?.message?.category === "summary");
  assert.ok(summaryEvent, "compaction did not append a summary message");
  // Compaction notes are harness-authored in the durable journal. Request
  // assembly translates that trusted record to the assistant role below.
  assert.equal(summaryEvent.data.message.role, "harness");
  assert.match(summaryEvent.data.message.content, /^Fresh-context hand-off:\nDONE:.*\nNEXT:.*\nFILES CHANGED:.*\nOPEN QUESTIONS:/s);
  const requestAfterSummary = requests.find((event) => event.seq > summaryEvent.seq);
  assert.ok(requestAfterSummary, "compaction summary was not followed by a model request");
  const currentTaskIndex = requestAfterSummary.body.messages.findIndex((message) => message.role === "user" && message.content === compactionTask);
  const handoffIndex = requestAfterSummary.body.messages.findIndex((message) => message.role === "assistant" && message.content === `[harness note]\n${summaryEvent.data.message.content}`);
  assert.ok(handoffIndex >= 0 && currentTaskIndex === handoffIndex + 1 && currentTaskIndex === requestAfterSummary.body.messages.length - 1, "fresh request must end in the exact current task after one harness-authored hand-off");
  assert.equal(requestAfterSummary.body.messages.filter((message) => message.content === `[harness note]\n${summaryEvent.data.message.content}`).length, 1);
  assert.ok((await browserText("#chat-log")).includes("acceptance: compaction"));
  assert.equal(await page.locator(".chat-summary").count(), 0, "the hand-off must not replace or appear in the visible transcript");
  const freshReason = ({ byte_limit: "server size limit", message_limit: "server message limit", server_window_refusal: "server refused the window" })[compaction.data.trigger] || "window full";
  const freshLine = `fresh context · ${compaction.data.before} → ${compaction.data.after} tokens · ${freshReason} · earlier turns searchable`;
  await browser.wait(`document.querySelector('#chat-log')?.innerText.includes(${JSON.stringify(freshLine)})`, "fresh-context searchable-history line");
  await captureWithMasks(page, join(args.evidence, "compaction-summary.png"));

  record("compaction-starts-fresh-context-and-keeps-visible-transcript");
	const compactedSession = (await state()).sessions[sessionID];
	assert.ok(compactedSession.compaction_count > 0, JSON.stringify(compactedSession));
	const compactedFigures = [compactedSession.compaction_count || 0, compactedSession.compaction_model_calls || 0];
	await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
	await browser.wait(`document.querySelector('#chat-task')`, "compacted chat restored after its figures");

  await page.locator(".chat-list-new").click();
  await browser.wait(`new URLSearchParams(location.search).get('session') && new URLSearchParams(location.search).get('session') !== ${JSON.stringify(sessionID)}`, "isolated grant chat selected");
  const scriptSessionID = await browser.evaluate(`new URLSearchParams(location.search).get('session')`);
	const scriptSessionBeforeRun = (await state()).sessions[scriptSessionID];
	const scriptFigures = [scriptSessionBeforeRun.compaction_count || 0, scriptSessionBeforeRun.compaction_model_calls || 0];
	assert.deepEqual(scriptFigures, [0, 0]);
	assert.notDeepEqual(scriptFigures, compactedFigures);
	await page.goto(`http://127.0.0.1:${appPort}/chat?session=${scriptSessionID}`);
	await browser.wait(`document.querySelector('#chat-task')`, "grant chat restored after its figures");
  events = await sessionEvents(scriptSessionID);
  const beforeRunScriptGrant = events.at(-1)?.seq || 0;
  await setTask("acceptance: run-script grant");
  await waitProjectedChatText(scriptSessionID, "RUN SCRIPT SESSION GRANT COMPLETE", "two run_script calls under one chat grant");
  await waitEvent(scriptSessionID, (event) => event.seq > beforeRunScriptGrant && event.type === "run.stopped" && event.data?.reason === "done", "run_script scenario stopped");
  events = await sessionEvents(scriptSessionID);
  const scriptApprovals = events.filter((event) => event.seq > beforeRunScriptGrant && event.type === "approval.required" && event.data?.name === "run_script");
  const scriptResults = events.filter((event) => event.seq > beforeRunScriptGrant && event.type === "tool.result" && event.data?.name === "run_script");
  assert.equal(scriptApprovals.length, 0, JSON.stringify(scriptApprovals.map((event) => event.data)));
  assert.equal(scriptResults.length, 2, JSON.stringify(scriptResults.map((event) => event.data)));
  record("run-script-two-calls-with-split-off");
  await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
  await browser.wait(`new URLSearchParams(location.search).get('session') === ${JSON.stringify(sessionID)}`, "main acceptance chat restored after grant scenario");

  const screenshot = await page.screenshot();
	await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
	await browser.wait(`location.pathname==='/chat' && document.querySelector('#settings-page') && !document.querySelector('.shell-settings')`, "the Settings sheet and gear-free strip before Empty");
	await openSettings();
	await browser.wait(`document.querySelector('#settings-page') && !document.querySelector('#settings-page').hidden`, "Settings open before Empty");
	assert.equal(await clickText(".settings-nav button", "Storage"), true);
	await browser.wait(`!document.querySelector('#settings-page').hidden && [...document.querySelectorAll('.settings-content button')].some(item=>item.textContent.trim()==='Empty')`, "attachments Empty action");
	assert.equal(await clickText(".settings-content button", "Empty"), true);
	// Item 2l4: the Empty button keeps its label; the confirmation is a small
	// popover anchored to it, naming what will be removed.
	await browser.wait(`!!document.querySelector('[data-card=confirm]')`, "remove confirmation popover");
	assert.equal(await clickText("[data-card=confirm] button", "Remove"), true);
	for (let attempt = 0; attempt < 100; attempt++) {
		if ((await readdir(join(profileData, "attachments"))).length === 0) break;
		await sleep(50);
	}
	assert.deepEqual(await readdir(join(profileData, "attachments")), []);
	record("settings-confirmed-empty-attachments");

	// Item 2mv (a): one control on Settings -> About produces one file. The click path
	// is exercised for real; what the driver cannot observe is the saved file itself, so
	// the export's own content is read back through the same browser session.
	assert.equal(await clickText(".settings-nav button", "About"), true);
	await browser.wait(`!document.querySelector('#settings-page').hidden && [...document.querySelectorAll('.settings-content button')].some(item=>item.textContent.trim()==='Export diagnostics')`, "the About diagnostics control");
	assert.equal(await clickText(".settings-content button", "Export diagnostics"), true);
	const diagnostics = await page.evaluate(`(async () => {
		const response = await fetch('/api/diagnostics', { headers: { accept: 'application/json' } });
		const body = await response.json();
		return {
			status: response.status,
			schema: body.schema,
			sections: (body.sections || []).length,
			withoutMeans: (body.sections || []).filter((one) => !one.means || !one.means.trim()).map((one) => one.name),
			named: (body.sections || []).map((one) => one.name),
			failure: document.querySelector('[data-save-status]')?.textContent || '',
		};
	})()`);
	assert.equal(diagnostics.status, 200, JSON.stringify(diagnostics));
	assert.equal(diagnostics.schema, 1, JSON.stringify(diagnostics));
	assert.deepEqual(diagnostics.withoutMeans, [], "every section says what it means");
	assert.equal(diagnostics.failure.includes("Export failed"), false, diagnostics.failure);
	for (const wanted of ["build", "update", "local_detection"]) {
		assert.equal(diagnostics.named.includes(wanted), true, `${wanted} missing from ${JSON.stringify(diagnostics.named)}`);
	}
	record("about-export-diagnostics-one-redacted-file");
	await page.goto(`http://127.0.0.1:${appPort}/chat?session=${sessionID}`);
	await browser.wait(`document.querySelector('#chat-task')`, "chat restored after empty attachments");
	const finalState = await state();
	await json(`http://127.0.0.1:${appPort}/api/sessions/${sessionID}/close`, { method: "POST", headers: { "X-AgentB-Mutation-Token": finalState.mutation_token } });
	assert.equal((await state()).sessions[sessionID]?.closed, true, "close must retain a closed session");
	await json(`http://127.0.0.1:${appPort}/api/sessions/${sessionID}`, { method: "DELETE", headers: { "X-AgentB-Mutation-Token": finalState.mutation_token } });
	// Item 2py: DELETE DELETES. No copy of what was said is written: after a
	// moment for any write, there is no Markdown export under chats.
	await sleep(500);
	const exported = [];
	for (const dir of await readdir(join(profileData, "chats")).catch(() => [])) {
		for (const name of await readdir(join(profileData, "chats", dir)).catch(() => [])) if (/^\d{4}-\d{2}-\d{2}-.+\.md$/.test(name)) exported.push(name);
	}
	assert.deepEqual(exported, [], "deleting a chat wrote a copy of it");
	record("chat-delete-leaves-no-copy");
  const evidenceRun = join(args.evidence, `run-${new Date().toISOString().replaceAll(":", "-")}`);
  await mkdir(evidenceRun, { recursive: true });
  await writeFile(join(evidenceRun, "chat-final.png"), screenshot);
  await page.goto(`http://127.0.0.1:${appPort}/chat`);
  await browser.wait(`document.querySelector('.chat-list-row.selected')`, "chat list after delete");
  // This chat was explicitly closed and then deleted; what it produced
  // remains even though its row and retained session are gone.
  assert.equal(await page.locator(`.chat-list-row[data-session="${sessionID}"]`).count(), 0, "a deleted chat leaves no list entry");
  assert.equal((await state()).sessions[sessionID], undefined, "deleting removed the session registry entry");
  await page.screenshot({ path: join(evidenceRun, "chat-list-after-delete.png") });
  // The chat's memory and the registered folder remain after deletion.
  const anyFileUnder = async (root) => {
    const found = [];
    const walk = async (dir, depth) => {
      if (depth > 3) return;
      for (const name of await readdir(dir).catch(() => [])) {
        const path = join(dir, name);
        if (name.endsWith(".md") || name.endsWith(".jsonl")) found.push(path);
        else await walk(path, depth + 1);
      }
    };
    await walk(root, 0);
    return found;
  };
  const durable = {
    repos: (await json(`http://127.0.0.1:${appPort}/api/repositories`)).filter((repo) => repo.repo === bound).length,
    memory: (await anyFileUnder(join(profileData, "memory"))).length,
  };
  // The repo it worked in and the memory it noted outlived the chat.
  assert.ok(durable.repos === 1 && durable.memory > 0, JSON.stringify(durable));
  record("delete-removes-the-chat-and-keeps-what-it-produced");
  await page.setViewportSize({ width: 320, height: 975 });
  // Fifty chats is the realistic-size list for 2rv and exceeds the engineering floor.
  // Item 2xs (08d8f51) caps Recent at twenty, leaving pinned rows uncapped.
  const beforeLongList = await state();
  for (let index = 0; index < 50; index++) {
    const created = await json(`http://127.0.0.1:${appPort}/api/sessions`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": beforeLongList.mutation_token }, body: JSON.stringify({ connection_id: "acceptance" }) });
    await treeAction({ action: "pin", id: created.session.id, pinned: true });
  }
  await treeAction({ action: "pin", id: scriptSessionID, pinned: true });
  await page.reload();
  await page.waitForFunction(() => document.querySelectorAll(".chat-list-row[data-session]").length >= 40);
  const listOverflow = await page.evaluate(() => {
    const panel = document.querySelector(".chat-list-panel"), list = document.querySelector(".chat-list");
    return { count: document.querySelectorAll(".chat-list-row[data-session]").length, panel: panel.getBoundingClientRect().toJSON(), listScroll: list.scrollHeight - list.clientHeight, document: document.documentElement.scrollWidth - document.documentElement.clientWidth };
  });
  assert.ok(listOverflow.count >= 40 && listOverflow.listScroll > 0, JSON.stringify(listOverflow));
  assert.equal(listOverflow.document, 0, JSON.stringify(listOverflow));
  assert.ok(listOverflow.panel.left >= 0 && listOverflow.panel.right <= 320, JSON.stringify(listOverflow));
  await page.setViewportSize({ width: 1280, height: 860 });
  await page.locator(`.chat-list-row[data-session="${scriptSessionID}"] .chat-list-name`).click();
  await browser.wait(`new URLSearchParams(location.search).get('session') === ${JSON.stringify(scriptSessionID)} && document.querySelector('.chat-list-row.selected')?.dataset.session === ${JSON.stringify(scriptSessionID)}`, "long-list target chat selected");
  const row = page.locator(`.chat-list-row[data-session="${scriptSessionID}"]`), name = row.locator(".chat-list-name"), more = row.locator(".chat-list-more"), list = page.locator(".chat-list");
  await browser.wait(`(() => { const name = document.querySelector('.chat-list-row.selected .chat-list-name'); name?.scrollIntoView({ block: 'nearest' }); return name?.isConnected && name.getBoundingClientRect().width > 0; })()`, "long-list target chat visible for measurement");
  const nameRect = () => page.evaluate((id) => { const node = document.querySelector(`.chat-list-row[data-session="${id}"] .chat-list-name`); node.scrollIntoView({ block: "nearest" }); const box = node.getBoundingClientRect(); return { left: box.left, right: box.right }; }, scriptSessionID);
  const waitMore = (visibility) => page.waitForFunction(({ id, visibility }) => { const control = document.querySelector(`.chat-list-row[data-session="${id}"] .chat-list-more`); return control && getComputedStyle(control).visibility === visibility; }, { id: scriptSessionID, visibility });
  await page.mouse.move(500, 16); await waitMore("hidden"); const restRect = await nameRect();
  await row.hover(); await waitMore("visible"); const hoverRect = await nameRect();
  await name.focus(); await waitMore("visible"); const focusRect = await nameRect();
  await more.click(); await waitMore("visible"); const menuRect = await nameRect();
  assert.deepEqual([hoverRect, focusRect, menuRect], [restRect, restRect, restRect]); await page.keyboard.press("Escape");
  const scrollbar = () => list.evaluate((node) => { const base = getComputedStyle(node), bar = getComputedStyle(node, "::-webkit-scrollbar"), track = getComputedStyle(node, "::-webkit-scrollbar-track"), thumb = getComputedStyle(node, "::-webkit-scrollbar-thumb"), transcript = getComputedStyle(document.querySelector("#chat-log")); return { width: bar.width, colors: base.scrollbarColor, track: track.backgroundColor, thumb: thumb.backgroundColor, transcript: transcript.scrollbarColor, right: [...node.querySelectorAll(".chat-list-name")].map((name) => name.getBoundingClientRect().right) }; });
  await page.mouse.move(500, 16); await sleep(1500); const scrollbarRest = await scrollbar();
  await list.hover(); const scrollbarHover = await scrollbar();
  await page.mouse.move(500, 16); await list.dispatchEvent("wheel", { deltaY: 80 }); const scrollbarScroll = await scrollbar();
  assert.equal(scrollbarRest.width, "6px"); assert.match(scrollbarRest.thumb, /rgba\(0, 0, 0, 0\)/); assert.equal(scrollbarHover.colors, scrollbarHover.transcript); assert.deepEqual(scrollbarHover.right, scrollbarRest.right); assert.deepEqual(scrollbarScroll.right, scrollbarRest.right);
  await sleep(1500); assert.equal(await list.evaluate((node) => node.classList.contains("scrolling")), false);
  assert.equal(await page.locator(".chat-list-new").count(), 1); assert.equal(await page.locator(".chat-list-new").getAttribute("aria-label"), "New chat"); assert.equal(await page.locator(".chat-list-new").innerText(), "");
  const tight = await page.evaluate(() => {
    const list = document.querySelector(".chat-list"); list.scrollTop = 0; const rowHeight = document.querySelector(".chat-list-row[data-session]").getBoundingClientRect().height, after = Math.floor(list.clientHeight / rowHeight), before = Math.floor(list.clientHeight / 28);
    document.documentElement.style.setProperty("--chat-size", "18px"); const boxes = [...document.querySelectorAll(".chat-list-row[data-session]")].map((row) => { const outer = row.getBoundingClientRect(), inner = row.querySelector(".chat-list-name").getBoundingClientRect(); return { top: outer.top, bottom: outer.bottom, height: outer.height, innerTop: inner.top, innerBottom: inner.bottom }; }).filter((box) => box.height > 0).sort((a, b) => a.top - b.top); document.documentElement.style.removeProperty("--chat-size");
    return { before, after, rowHeight, largestWhole: boxes.every((box, index) => box.innerTop >= box.top && box.innerBottom <= box.bottom && (!boxes[index + 1] || box.bottom <= boxes[index + 1].top)) };
  });
  assert.ok(tight.after >= tight.before * 4 / 3 && tight.largestWhole, JSON.stringify(tight));
  const listEvidence = join(evidenceRun, "2rv-chat-list"); await mkdir(listEvidence, { recursive: true }); const header = [];
  for (const width of [320, 1280, 1920]) {
    const height = width === 320 ? 860 : 1080; await page.setViewportSize({ width, height }); await row.evaluate((node) => { document.activeElement?.blur(); node.classList.remove("menu-open"); node.querySelector(".chat-list-row-menu").hidden = true; }); assert.equal(await row.locator(".chat-list-row-menu").isHidden(), true); await page.mouse.move(width - 8, 16);
    header.push(await page.evaluate(() => { const connection = document.querySelector(".shell-session-title"); return { width: innerWidth, whole: connection.scrollWidth <= connection.clientWidth, title: connection.title }; }));
    await page.screenshot({ path: join(listEvidence, `${width}-rest.png`) }); await row.hover(); await page.screenshot({ path: join(listEvidence, `${width}-hover.png`) }); await page.mouse.move(width - 8, 16); await list.dispatchEvent("wheel", { deltaY: 80 }); await page.screenshot({ path: join(listEvidence, `${width}-scroll.png`) });
  }
  assert.deepEqual(header.map(({ whole }) => whole), [true, true, true], JSON.stringify(header)); assert.ok(header.every(({ title }) => title === "agent_b"), JSON.stringify(header));
  console.log(`2RV LIST ${JSON.stringify({ tight, header, evidence: listEvidence })}`); record("chat-list-names-transient-chrome-and-tight-layout-2rv");
  // Closed is durable server metadata, not a desktop visual state. A closed
  // row remains in the list and reopens when selected; no other chat closes.
  await page.setViewportSize({ width: 1250, height: 975 });
  const liveNow = await state();
  const created = await json(`http://127.0.0.1:${appPort}/api/sessions`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": liveNow.mutation_token }, body: JSON.stringify({ agent_id: "agent_b" }) });
  const idleCloseID = created.session?.id || created.id;
  assert.ok(idleCloseID, JSON.stringify(created));
  await json(`http://127.0.0.1:${appPort}/api/sessions/${idleCloseID}/close`, { method: "POST", headers: { "X-AgentB-Mutation-Token": liveNow.mutation_token } });
  await page.reload();
  const closedRow = page.locator(`.chat-list-row[data-session="${idleCloseID}"]`);
  await closedRow.waitFor({ state: "visible" });
  assert.equal(await closedRow.getAttribute("class").then((value) => value.includes("closed")), false, "closed styling must be gone");
  const stateBeforeReopen = await state();
  const otherOpen = Object.values(stateBeforeReopen.sessions).filter((session) => session.id !== idleCloseID && !session.closed).map((session) => session.id);
  await closedRow.locator(".chat-list-name").click();
  await page.waitForFunction((id) => document.querySelector(".chat-list-row.selected")?.dataset.session === id, idleCloseID);
  assert.equal((await state()).sessions[idleCloseID]?.closed, false, "closed row click must reopen the chat");
  assert.equal(await page.locator(".chat-list-row.selected").first().getAttribute("data-session"), idleCloseID);
  const stateAfterReopen = await state();
  assert.deepEqual(otherOpen.filter((id) => stateAfterReopen.sessions[id]?.closed), [], "showing one chat must not close another");
  await closedRow.hover();
  await closedRow.locator(".chat-list-more").click();
  const deleteButton = closedRow.locator('.chat-list-row-menu').getByRole("button", { name: "Delete", exact: true });
  await deleteButton.click();
  await closedRow.locator(".chat-list-delete-confirm").getByRole("button", { name: "Cancel", exact: true }).click();
  assert.ok((await state()).sessions[idleCloseID], "a dismissed delete confirm must keep the chat");
  await closedRow.hover();
  await closedRow.locator(".chat-list-more").click();
  await closedRow.locator('.chat-list-row-menu').getByRole("button", { name: "Delete", exact: true }).click();
  await closedRow.locator(".chat-list-delete-confirm").getByRole("button", { name: "Delete", exact: true }).click();
  await page.waitForFunction((id) => !document.querySelector(`.chat-list-row[data-session="${id}"]`), idleCloseID);
  for (let attempt = 0; attempt < 100 && (await state()).sessions[idleCloseID]; attempt++) await sleep(50);
  assert.equal((await state()).sessions[idleCloseID], undefined, "delete must remove it from the registry");
  assert.equal(await page.locator(`.chat-list-row[data-session="${idleCloseID}"]`).count(), 0, "a deleted chat leaves no list entry");
  record("closed-row-reopens-without-closing-another-delete-confirms-once");
  await page.setViewportSize({ width: 1250, height: 975 });
  record("chat-list-scrolls-without-page-overflow");
  const retainedStateBeforeRestart = await state();
  const retainedBeforeRestart = Object.keys(retainedStateBeforeRestart.sessions).length;
  const retainedListedBeforeRestart = Object.values(retainedStateBeforeRestart.sessions).filter((session) => session.role === "b").length;
  app.kill();
  await waitForChildExit(app, 5000);
  app = spawn(join(args.app, "Agent_b.exe"), ["-config", join(args.data, "harness.json"), "-app-root", args.app, "-data-root", args.data], { windowsHide: true, stdio: ["ignore", "pipe", "pipe"], env: appEnvironment });
  children.push(app);
  app.stdout.on("data", (chunk) => process.stdout.write(chunk));
  app.stderr.on("data", (chunk) => process.stderr.write(chunk));
  acceptanceCookie = "";
  acceptanceMutationToken = "";
  await bootstrapHTTP(`http://127.0.0.1:${appPort}`);
  await page.reload();
  await browser.wait(`document.querySelectorAll('.chat-list-row[data-session]').length === ${retainedListedBeforeRestart}`, "retained chat list after application restart");
  const restartedState = await state();
  assert.equal(Object.keys(restartedState.sessions).length, retainedBeforeRestart);
  assert.ok((await readdir(join(profileData, "chats"))).filter((name) => name.endsWith(".jsonl")).length >= retainedBeforeRestart);
  // Item 2es: a restored chat keeps its visible transcript, and `+` after the
  // restart is a new, selected, empty chat with nothing of the retained ones.
  // Item 2qc keeps startup metadata-only; opening the chat is what loads its
  // newest journal page.
  await page.locator(`.chat-list-row[data-session="${scriptSessionID}"] .chat-list-name`).click();
  await browser.wait(`new URLSearchParams(location.search).get('session') === ${JSON.stringify(scriptSessionID)}`, "retained chat selected after application restart");
  await page.evaluate(async (id) => {
    const history = await import(new URL("/static/js/bus.js", location.href).href);
    await history.loadSessionHistory(id);
  }, scriptSessionID);
  await browser.wait(`[...document.querySelectorAll('#chat-log .chat-entry')].some((row) => row.innerText.includes('acceptance: run-script grant'))`, "retained chat opened after application restart");
  const reopenedState = await json(`http://127.0.0.1:${appPort}/api/state?session=${encodeURIComponent(scriptSessionID)}`);
  assert.ok(reopenedState.sessions[scriptSessionID]?.messages?.some((message) => message.content?.includes("acceptance: run-script grant")));
  assert.ok(reopenedState.sessions[scriptSessionID]?.chat?.some((entry) => entry.type === "user" && entry.text?.includes("acceptance: run-script grant")), "a restored chat must keep its transcript");
  const idsBeforePlus = new Set(Object.keys(restartedState.sessions));
  const rowsBeforeNew = await page.locator(".chat-list-row[data-session]").count();
  await page.locator(".chat-list-new").click();
  await page.waitForFunction((count) => document.querySelectorAll(".chat-list-row[data-session]").length === count + 1, rowsBeforeNew);
  const afterPlus = await state();
  const plusID = Object.keys(afterPlus.sessions).find((id) => !idsBeforePlus.has(id));
  assert.ok(plusID, "New chat after a restart must create a new session id");
  await page.waitForFunction((id) => document.querySelector(".chat-list-row.selected")?.dataset.session === id, plusID);
  assert.equal((afterPlus.sessions[plusID].messages || []).length, 0, "New chat after a restart must start with no messages");
  assert.equal((afterPlus.sessions[plusID].chat || []).length, 0, "New chat after a restart must show an empty transcript");
  assert.notEqual(afterPlus.sessions[plusID].workspace_dir, restartedState.sessions[scriptSessionID].workspace_dir, "New chat must get its own scratch folder");
  assert.equal(afterPlus.sessions[plusID].budget?.categories?.files || 0, 0, "New chat must carry no files");
  record("chats-transcripts-and-names-survive-application-restart");

  assert.equal((await fetch(`http://127.0.0.1:${appPort}/api/plans`)).status, 404);
  assert.equal((await fetch(`http://127.0.0.1:${appPort}/plan`)).status, 404);
  const insideRepo = join(profileData, "inside-repo");
  await mkdir(insideRepo, { recursive: true });
  const register = async (path) => json(`http://127.0.0.1:${appPort}/api/repositories`, {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ path }),
  });
  await assert.rejects(register(insideRepo), /inside the application data folder/);
  await assert.rejects(register(join(args.data, "..", "no-such-folder")), /choose an existing repository/);
  record("repository-registration-refuses-ineligible-folders");

  // Item 2fc: runs queue per model connection. While one chat holds the connection,
  // another waits with the role it is behind and answers after the holder releases it.
  const holder = (await json(`http://127.0.0.1:${appPort}/api/sessions`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": (await state()).mutation_token }, body: JSON.stringify({ agent_id: "agent_b" }) })).session;
  const waiter = (await json(`http://127.0.0.1:${appPort}/api/sessions`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": (await state()).mutation_token }, body: JSON.stringify({ agent_id: "agent_b" }) })).session;
  const post = async (id, message) => json(`http://127.0.0.1:${appPort}/api/message`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ session_id: id, text: message }) });
  await post(holder.id, "acceptance: hold the model");
  await waitEvent(holder.id, (event) => event.type === "run.started", "the holder's run started");
  await page.goto(chatURL(waiter.id));
  await page.locator("#chat-task").waitFor({ state: "visible" });
  await post(waiter.id, "acceptance: queued behind");
  await browser.wait(`/^queued — behind agent_b · \\d+(?:m\\d\\d)?s$/.test((document.querySelector('#chat-notice')?.innerText || '').toLowerCase())`, "the strip names the role ahead with a clock");
  await page.screenshot({ path: join(evidenceRun, "queued-behind.png") });
  await waitProjectedChatText(waiter.id, "BEHIND ANSWER", "the waiting chat answered once the connection was free", 45000);
  record("per-connection-queue-waiting-behind");

  // Item 2fs, the walk's reproduction: chat A pauses on a card nobody answers;
  // chat B on the same model runs to its answer meanwhile; answering A's card
  // lets A take the model back and finish. Boundary-only is notice-only now,
  // so this card-specific scenario explicitly uses the unchanged mutating mode.
  const cardPolicyState = await state();
  await json(`http://127.0.0.1:${appPort}/api/config`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": cardPolicyState.mutation_token },
    body: JSON.stringify({ approval: { mode: "mutating" } }),
  });
  const carded = (await json(`http://127.0.0.1:${appPort}/api/sessions`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": (await state()).mutation_token }, body: JSON.stringify({ agent_id: "agent_b" }) })).session;
  const beside = (await json(`http://127.0.0.1:${appPort}/api/sessions`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": (await state()).mutation_token }, body: JSON.stringify({ agent_id: "agent_b" }) })).session;
  // Item 2w6 (v1.60.89) took the chat's registration card away; in mutating mode a
  // shell call raises a card the same way (item 2x4).
  await post(carded.id, `Please inspect acceptance directory "${bound}" and report.`);
  const unanswered = await waitEvent(carded.id, (event) => event.type === "approval.required", "chat A's card");
  await page.goto(chatURL(beside.id));
  await page.locator("#chat-task").waitFor({ state: "visible" });
  await post(beside.id, "acceptance: beside the card");
  await waitProjectedChatText(beside.id, "BESIDE THE CARD ANSWER", "chat B answered while chat A's card waited", 20000);
  assert.equal((await state()).sessions[carded.id].run.status, "paused", "chat A is still waiting on its card");
  await page.screenshot({ path: join(evidenceRun, "beside-the-card.png") });
  let answering = unanswered;
  for (let guard = 0; guard < 4 && answering; guard += 1) {
    await json(`http://127.0.0.1:${appPort}/api/approve`, { method: "POST", headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": (await state()).mutation_token }, body: JSON.stringify({ session_id: carded.id, call_id: answering.data.call_id, decision: "once" }) });
    answering = await waitEvent(carded.id, (event) => event.seq > answering.seq && (event.type === "approval.required" || event.type === "run.stopped"), "chat A's next card or its end", 20000);
    if (answering.type === "run.stopped") answering = null;
  }
	await post(carded.id, "acceptance: card released");
  await waitProjectedChatText(carded.id, "CARD RELEASED ANSWER", "chat A finished once its card was answered", 20000);
  const restoreCardPolicyState = await state();
  await json(`http://127.0.0.1:${appPort}/api/config`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": restoreCardPolicyState.mutation_token },
    body: JSON.stringify({ approval: { mode: "boundary-only" } }),
  });
  record("card-nobody-answers-does-not-hold-the-model");

  record("fake-model-script-complete");
  await writeFile(join(evidenceRun, "result.json"), JSON.stringify({ scenarios, duration_ms: Date.now() - startedAt, session_id: sessionID, shell_flip: shellFlipEvidence, shell_style_boundary: shellStyleBoundaryEvidence, composer_family: composerFamilyEvidence }, null, 2));
  const evidenceLogs = join(evidenceRun, "jsonl");
  await mkdir(evidenceLogs, { recursive: true });
  for (const name of (await readdir(join(profileData, "logs"))).filter((item) => item.endsWith(".jsonl"))) {
    await writeFile(join(evidenceLogs, name), await readFile(join(profileData, "logs", name)));
  }
}

if (realModel) record("real-model-script-complete");
process.stdout.write(`CHAT ACCEPTANCE PASS ${Date.now() - startedAt} ms\n`);

await edgeContext?.close();
terminateChildren();
await Promise.all(children.map((child) => waitForChildExit(child)));
await stopFake();
