// A disposable harness for UI scenarios (v1.1.2). One server, one fake model
// server, one browser context — started from a data root the caller owns and
// removed by the caller. It exists so the scenarios in this order (2gf's eight
// routes, 2gi's three Plan renders, 2gh's menu measurements) share one start-up
// instead of each growing its own copy of it.
//
// The model server is a switch, not a fixture: `reachable: false` binds nothing
// and the connection points at a dead port, which is the operator's condition in
// 2gf ("model is unavailable which may contribute").
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { chromium } from "@playwright/test";
import { bindTestProcesses, stopTestBrowser, windowsTestBrowserArgs } from "../tools/test-process-job.mjs";

export const sleep = (ms) => new Promise((done) => setTimeout(done, ms));

export async function freePort() {
  const probe = createServer();
  await new Promise((done) => probe.listen(0, "127.0.0.1", done));
  const port = probe.address().port;
  await new Promise((done) => probe.close(done));
  // Production is 8790 and is never what a scenario talks to.
  assert.ok(port !== 8790, "the disposable harness must not take production's port");
  return port;
}

export async function waitFor(check, label, timeout = 15000) {
  const deadline = Date.now() + timeout;
  let last = null;
  while (Date.now() < deadline) {
    try { const value = await check(); if (value) return value; } catch (error) { last = error; }
    await sleep(25);
  }
  throw new Error(`${label} timeout${last ? `: ${last.message}` : ""}`);
}

async function stopChild(child) {
  if (!child?.pid || child.exitCode !== null || child.signalCode !== null) return;
  const exited = new Promise(done => child.once("close", done));
  await stopTestBrowser(child);
  await Promise.race([exited, sleep(3000)]);
}

const TOOLSET = ["read_file", "list_dir", "write_file", "edit_file", "search", "shell", "remember", "recall", "fetch_url", "web_search", "run_script", "call_service"];

export async function imagePixels(page, image) {
  const capture = await image.screenshot({ animations: "allow" });
  return page.evaluate(async source => {
    const captured = new Image();
    captured.src = "data:image/png;base64," + source;
    await captured.decode();
    const canvas = document.createElement("canvas");
    canvas.width = captured.naturalWidth;
    canvas.height = captured.naturalHeight;
    const context = canvas.getContext("2d");
    context.drawImage(captured, 0, 0);
    const pixels = context.getImageData(4, 4, canvas.width - 8, canvas.height - 8).data;
    const digest = await crypto.subtle.digest("SHA-256", pixels);
    return Array.from(new Uint8Array(digest));
  }, capture.toString("base64"));
}

function configFor({ appPort, modelPort, data, workspace, agents = [], connectionModel = "ui-harness", brokerURL = "", memoryEnabled = false, validEfforts = [] }) {
  return {
    config_version: 15, listen: `127.0.0.1:${appPort}`, workspace, log_dir: join(data, "logs"),
    connections: [{
      id: "ui", label: "UI", base_url: `http://127.0.0.1:${modelPort}`, model: connectionModel, credential: "", request_timeout_s: 2, probe_mode: "off",
      sampling: { thinking: { temperature: .6, top_p: .95, top_k: 20, min_p: 0, presence_penalty: 0, repeat_penalty: 1 }, nonthinking: { temperature: .7, top_p: .8, top_k: 20, min_p: 0, presence_penalty: 0, repeat_penalty: 1 } },
      reasoning: { control: "auto", enabled: false, effort: "medium", valid_efforts: validEfforts, preserve: false },
      context: { n_ctx: 32768, reserve_output: 10240 }, system_prompt_override: "",
      capabilities: { connection: "ui-harness", props: true, n_ctx: 32768, tokenize: true, apply_template: true, apply_template_tools: true, streaming: true, tool_calls: true, grammar_constrained: false, cached_tokens: true, timings: false, prompt_progress: false, document_input: false, image_input: false, vision: "rejected", reasoning_control: "", valid_efforts: [], overflow_behavior: "error", probed_at: new Date().toISOString(), findings: [] },
    }],
    services: {}, agents: [{ name: "UI", b: "ui", toolset: TOOLSET }, ...[...new Set(agents)].filter((name) => name.toLowerCase() !== "ui").map((name) => ({ name, b: "ui", toolset: TOOLSET }))],
    run: { max_turns: 4, cycle_window: 8, max_concurrent: 1, queue_depth: 0 },
    approval: { mode: "boundary-only" },
    deliver: { mode: "chips", exchange_folder: join(data, "exchange") },
    operator_files: { log_retention_days: 30 },
    context: { soft_pct: .75, summary_pct: .95, accounting: "estimated" },
    memory: { enabled: memoryEnabled, dir: join(data, "memory"), max_tokens: 1500 },
    tools: { read_file: { default_limit: 16384, max_limit: 65536 }, attachments: { max_bytes: 8388608 }, list_dir: { max_entries: 300, ignore: [".git"] }, grep: { max_matches: 50, max_line_chars: 200 }, shell: { operator_commands: [] }, fetch: { timeout_s: 20, max_bytes: 2097152, max_redirects: 5, default_limit: 16384, max_limit: 65536, allow_domains: [], deny_domains: [] }, find_files: { skip_roots: [] } },
    shell: { command: ["powershell", "-NoProfile", "-NonInteractive", "-Command"], timeout_s: 60, max_timeout_s: 600, max_output_lines_head: 60, max_output_lines_tail: 40, operator_context: false, operator_context_idle_timeout_minutes: 20, deny: [] },
    signing: { thumbprint: "", timestamp_url: "http://timestamp.digicert.com" },
    broker: { url: brokerURL },
  };
}

// start brings up the harness. `reachable: false` leaves the model port unbound,
// which is what the operator had. `routeFailures` is a set of API path prefixes
// the browser context fails, so a scenario can break `/api/plan` alone.
export async function start({ exe, appRoot, data, reachable = true, viewport = { width: 1250, height: 975 }, readyTimeout = 15000, agents = [], modelIDs = ["ui-harness"], connectionModel = "ui-harness", brokerURL = "", streamDelayMs = 0, memoryEnabled = false, reuseConfig = false, validEfforts = [], contextSize = 32768, reportedContext = 32768, runtimeWindow, freshSetup = false, browserSite = "", isolatedBrowser = false, modelHandler, configure, tokenCounts = false, browserArgs = [], nativeDesktop = false }) {
  await bindTestProcesses();
  const dataRoot = resolve(data);
  const workspace = join(dataRoot, "workspace");
  await mkdir(workspace, { recursive: true });

  const modelPort = await freePort();
  const modelRequests = [];
  let loadingUntil = 0;
  let model = null;
  if (reachable) {
    model = createServer(async (request, response) => {
      if (request.url === "/props") {
        const props = runtimeWindow ? { total_slots: 4, default_generation_settings: { n_ctx: runtimeWindow() } } : { connection: "ui-harness", n_ctx: reportedContext };
        return void response.end(JSON.stringify(props));
      }
      // item 38f: while a "load fixture" reply waits, the listed model says it is loading, as a router does
      if (request.url === "/v1/models") return void response.end(JSON.stringify({ data: modelIDs.map((id) => ({ id, ...(loadingUntil && { status: { value: Date.now() < loadingUntil ? "loading" : "loaded" } }) })) }));
      // item 36s: tokenCounts makes the stand-in count one token per four characters, so a window's
      // arithmetic runs at real sizes; otherwise every text is one token
      if (tokenCounts && (request.url === "/tokenize" || request.url === "/apply-template")) {
        let text = ""; for await (const chunk of request) text += chunk;
        const body = JSON.parse(text || "{}");
        if (request.url === "/apply-template") return void response.end(JSON.stringify({ prompt: JSON.stringify(body.messages || []) + JSON.stringify(body.tools || []) }));
        return void response.end(JSON.stringify({ tokens: Array.from({ length: Math.ceil(String(body.content || "").length / 4) }, () => 1) }));
      }
      if (request.url === "/tokenize") return void response.end(JSON.stringify({ tokens: [1] }));
      if (request.url === "/apply-template") return void response.end(JSON.stringify({ prompt: "ui harness" }));
		let requestBody = "";
		for await (const chunk of request) requestBody += chunk;
		if (request.url !== "/v1/chat/completions") { response.statusCode = 404; return void response.end(); }
		const modelRequest = JSON.parse(requestBody || "{}");
		modelRequests.push(modelRequest);
        if (modelHandler && await modelHandler(request,response,modelRequest)) return;
        if (freshSetup && (modelRequest.top_p <= 0 || modelRequest.model === "refusal-fixture")) {
          response.statusCode = 400;
          return void response.end(JSON.stringify({ error: { message: "top_p must be greater than zero" } }));
        }
		const messages = modelRequest.messages || [];
		const userAt = messages.findLastIndex((message) => message.role === "user");
		const user = String(messages[userAt]?.content || "");
		const imageFixture = /^acceptance: illustration (sky|cat|network)$/.exec(user);
		const illustrationEdit = /^Edit the illustration "(illustration-[a-f0-9]+\.svg)": Use sunset colors\.?$/.exec(user);
		if (modelRequest.stream && (imageFixture || illustrationEdit) && modelRequest.tools?.some(tool => tool.function?.name === "image") &&
			!messages.slice(userAt + 1).some(message => message.role === "tool")) {
			const subject = imageFixture?.[1];
			const content = subject === "network" ? '<ab-icon name="router" x="200" y="200" width="100" height="100"/><ab-icon name="monitor" x="600" y="200" width="100" height="100"/><path d="M320 250H580" stroke="white"/>' : '<circle cx="470" cy="300" r="140" fill="#edaf63"/><path d="M0 548Q240 384 487 520T960 530V640H0Z" fill="#504265"/>';
			const svg = '<svg viewBox="0 0 960 640" color="white"><rect width="960" height="640" fill="' + (illustrationEdit?"#9a5d61":"#28274b") + '"/>' + content + '</svg>';
			const args = illustrationEdit ? { description: "Use sunset colors", pictures: [illustrationEdit[1]], svg }
				: { description: "Draw a " + subject, svg };
			const call = { index: 0, id: "offline-illustration-" + modelRequests.length, type: "function", function: { name: "image", arguments: JSON.stringify(args) } };
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
		}
		if (modelRequest.stream && user === "acceptance: failed picker verification") {
			const previous = messages.slice(userAt + 1).filter(message => message.role === "tool");
			const id = String(previous[0]?.content || "").match(/^started (p[0-9a-f]+)$/)?.[1];
			const args = previous.length === 0
				? { action: "start", intent: "verification", command: "[Console]::Error.WriteLine('fixture picker failed'); exit 1" }
				: previous.length === 1 && id ? { action: "wait", id } : null;
			if (args) {
				const call = { index: 0, id: `picker-fixture-${previous.length}`, type: "function", function: { name: "process", arguments: JSON.stringify(args) } };
				response.writeHead(200, { "Content-Type": "text/event-stream" });
				return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
			}
		}
		if (modelRequest.stream && user === "acceptance: direct argv activity") {
			const results = messages.slice(userAt + 1).filter(message => message.role === "tool");
			const launch = { executable: "where.exe", arguments: ['fixture café & "quote"'], environment: { NO_COLOR: "fixtureOnly" } };
			const id = String(results[1]?.content || "").match(/^started (p[0-9a-f]+)(?:\n|$)/)?.[1];
			const next = results.length === 0 ? { name: "shell", args: launch }
				: results.length === 1 ? { name: "process", args: { ...launch, action: "start" } }
					: results.length === 2 && id ? { name: "process", args: { action: "wait", id } } : null;
			if (next) {
				const call = { index: 0, id: `direct-argv-${results.length}`, type: "function", function: { name: next.name, arguments: JSON.stringify(next.args) } };
				response.writeHead(200, { "Content-Type": "text/event-stream" });
				return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
			}
		}
		if (modelRequest.stream && user === "acceptance: verify weather image location") {
			const result = messages.slice(userAt + 1).find(message => message.role === "tool");
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			if (result) {
				const verified = String(result.content).includes("Verified write: \"weather.png\" in this chat's folder");
				const content = verified ? "weather.png is in this chat's folder." : "The weather image location is unverified.";
				return void response.end("data: " + JSON.stringify({ choices: [{ delta: { content }, finish_reason: "stop" }] }) + "\n\ndata: [DONE]\n\n");
			}
			const source = [
				"Copy-Item -LiteralPath 'weather-seed.png' -Destination 'weather.png'",
				"Write-Output ('Saved at ' + [char]92 + [char]92 + '192.168.1.10' + [char]92 + 'acme' + [char]92 + 'weather.png')",
			].join("\n");
			const call = { index: 0, id: "verified-weather", type: "function", function: { name: "run_script", arguments: JSON.stringify({ language: "powershell", source, deliverables: ["weather.png"] }) } };
			return void response.end("data: " + JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] }) + "\n\ndata: [DONE]\n\n");
		}
		if (modelRequest.stream && user === "acceptance: generate portrait and landscape" && !messages.slice(userAt + 1).some(message => message.role === "tool")) {
			const call = { index: 0, id: "picture-fixture", type: "function", function: { name: "image", arguments: JSON.stringify({ description: "portrait and landscape" }) } };
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
		}
		if (modelRequest.stream && user === "acceptance: command time limit" && !messages.slice(userAt + 1).some(message => message.role === "tool")) {
			const call = { index: 0, id: "command-limit-fixture", type: "function", function: { name: "shell", arguments: JSON.stringify({ command: "Start-Sleep -Seconds 5" }) } };
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			return void response.end("data: " + JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] }) + "\n\ndata: [DONE]\n\n");
		}
		if (modelRequest.stream && browserSite && user === "browser data fixture" && !messages.slice(userAt + 1).some(message => message.role === "tool")) {
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [{ index: 0, id: "browser-fixture", type: "function", function: { name: "fetch_url", arguments: JSON.stringify({ url: browserSite, via: "browser" }) } }] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
		}
		// item 347: a delegated turn with a read-only service grant. The parent
		// sends the helper; the helper reads the granted service once and reports.
		const toolAfterUser = messages.slice(userAt + 1).some(message => message.role === "tool");
		if (modelRequest.stream && (user === "helper service fixture" || user === "list the notes via the service")) {
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			if (!toolAfterUser) {
				const call = user === "helper service fixture"
					? { index: 0, id: "helper-grant-fixture", type: "function", function: { name: "delegate", arguments: JSON.stringify({ task: "list the notes via the service", read_service: "notes" }) } }
					: { index: 0, id: "helper-read-fixture", type: "function", function: { name: "call_service", arguments: JSON.stringify({ service: "notes", method: "GET", path: "items" }) } };
				return void response.end("data: " + JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] }) + "\n\ndata: [DONE]\n\n");
			}
			const last = String(messages.findLast(message => message.role === "tool")?.content || "");
			const text = user === "helper service fixture" ? "the helper finished" : `notes read: ${last.slice(0, 200)}`;
			return void response.end("data: " + JSON.stringify({ choices: [{ delta: { content: text }, finish_reason: "stop" }] }) + "\n\ndata: [DONE]\n\n");
		}
		// item 348: one batch read of 145 keyed targets, then an answer
		if (modelRequest.stream && user === "batch read fixture") {
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			if (!toolAfterUser) {
				const ids = Array.from({ length: 145 }, (_, index) => String(index + 1));
				const call = { index: 0, id: "batch-read-fixture", type: "function", function: { name: "call_service", arguments: JSON.stringify({ service: "tickets", reads: { path: "tickets/{id}", ids: [...ids, "7", "7"] } }) } };
				return void response.end("data: " + JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] }) + "\n\ndata: [DONE]\n\n");
			}
			const last = String(messages.findLast(message => message.role === "tool")?.content || "");
			const coverage = /"coverage":"([^"]*)"/.exec(last)?.[1] || "no coverage line";
			return void response.end("data: " + JSON.stringify({ choices: [{ delta: { content: `batch answer — ${coverage}` }, finish_reason: "stop" }] }) + "\n\ndata: [DONE]\n\n");
		}
		// item 36h: a run of so many steps at a pace, each a short command (a row) with a line of
		// narration every seventh, then an answer: "follow fixture <steps> <ms between steps>"
		const followRun = /^follow fixture (\d+) (\d+)( list)?$/.exec(user);
		if (modelRequest.stream && followRun) {
			const results = messages.slice(userAt + 1).filter((message) => message.role === "tool").length;
			await sleep(Number(followRun[2]));
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			if (results < Number(followRun[1])) {
				const call = { index: 0, id: `follow-${results}`, type: "function", function: followRun[3] ? { name: "list_dir", arguments: JSON.stringify({ path: "." }) } : { name: "shell", arguments: JSON.stringify({ command: `Write-Output step-${results}` }) } };
				return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: results % 7 === 3 ? `Step ${results} of the follow fixture, a line of narration.` : "", tool_calls: [call] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
			}
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: "follow fixture done" }, finish_reason: "stop" }] })}\n\ndata: [DONE]\n\n`);
		}
		// item 38g: "server error fixture" answers every attempt with a server's stock 500
		if (user === "server error fixture") { response.writeHead(500, { "Content-Type": "text/plain" }); return void response.end("500 Internal Server Error\n\nServer got itself in trouble"); }
		// item 38f: "load fixture <seconds> <seconds after>" holds the reply while the model "loads",
		// then for the seconds after with the model loaded, then answers
		const loadRun = /^load fixture (\d+) (\d+)$/.exec(user);
		if (modelRequest.stream && loadRun) {
			loadingUntil = Date.now() + Number(loadRun[1]) * 1000;
			await sleep(Number(loadRun[1]) * 1000 + Number(loadRun[2]) * 1000);
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: "load fixture done" }, finish_reason: "stop" }] })}\n\ndata: [DONE]\n\n`);
		}
		// item 389: "stream fixture <think|answer> <seconds> <ms between chunks>" streams one line of
		// thinking or answer text per chunk for that long, then answers
		const streamRun = /^stream fixture (think|answer) (\d+) (\d+)$/.exec(user);
		if (modelRequest.stream && streamRun) {
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			const field = streamRun[1] === "think" ? "reasoning_content" : "content";
			for (let index = 0, end = Date.now() + Number(streamRun[2]) * 1000; Date.now() < end && !response.destroyed; index++) {
				response.write(`data: ${JSON.stringify({ choices: [{ delta: { [field]: `Line ${index} of the stream fixture, written while he reads.\n\n` }, finish_reason: null }] })}\n\n`);
				await sleep(Number(streamRun[3]));
			}
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: "stream fixture done" }, finish_reason: "stop" }] })}\n\ndata: [DONE]\n\n`);
		}
		// item 36c: "commands fixture <n> [edit <word>]" runs n read-only commands in the chat's folder,
		// the last one writing <word> into file-007.txt when an edit is given, then answers
		const commandRun = /^commands fixture (\d+)(?: edit (\w+))?$/.exec(user);
		if (modelRequest.stream && commandRun) {
			const results = messages.slice(userAt + 1).filter((message) => message.role === "tool").length, count = Number(commandRun[1]);
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			if (results < count) {
				const edits = commandRun[2] && results === count - 1;
				const command = edits ? `Set-Content -LiteralPath "file-007.txt" -Value "${commandRun[2]}"` : `(Get-ChildItem -File | Measure-Object).Count`;
				const call = { index: 0, id: `commands-${results}`, type: "function", function: { name: "shell", arguments: JSON.stringify({ command, purpose: edits ? "Edit one file" : "Count the files" }) } };
				return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
			}
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: "commands fixture done" }, finish_reason: "stop" }] })}\n\ndata: [DONE]\n\n`);
		}
		if (modelRequest.stream && user === "edit large Kotlin fixture") {
			const completed = messages.slice(userAt + 1).filter((message) => message.role === "tool").length;
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			if (completed < 2) {
				const args = {path: "Fixture.kt", old_string: "val count = " + (1 + completed), new_string: "val count = " + (2 + completed)};
				const call = {index: 0, id: "large-edit-" + completed, type: "function", function: {name: "edit_file", arguments: JSON.stringify(args)}};
				return void response.end("data: " + JSON.stringify({choices:[{delta:{tool_calls:[call]},finish_reason:"tool_calls"}]}) + "\n\ndata: [DONE]\n\n");
			}
			return void response.end("data: " + JSON.stringify({choices:[{delta:{content:"large edits finished"},finish_reason:"stop"}]}) + "\n\ndata: [DONE]\n\n");
		}
		// item 36k: "edits fixture <n> <lines> [rewrite] [step <ms>] [wait <ms>]" writes notes.txt (large.txt with rewrite) n times
		// in one turn, <lines> lines each, changing one line a time (every line with rewrite), <step> ms
		// before each call and <wait> ms before the answer
		const editRun = /^edits fixture (\d+) (\d+)( rewrite)?(?: step (\d+))?(?: wait (\d+))?$/.exec(user);
		if (modelRequest.stream && editRun) {
			const results = messages.slice(userAt + 1).filter((message) => message.role === "tool").length, count = Number(editRun[1]);
			await sleep(Number(results < count ? editRun[4] || 0 : editRun[5] || 0));
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			if (results < count) {
				const content = Array.from({ length: Number(editRun[2]) }, (_, line) => editRun[3] ? `line ${line} rewritten in pass ${results}, a line of ordinary text to fill the file\n`
					: line === results ? `line ${line} edited in pass ${results}\n` : `line ${line} of the notes\n`).join("");
				const call = { index: 0, id: `edits-${results}`, type: "function", function: { name: "write_file", arguments: JSON.stringify({ path: editRun[3] ? "large.txt" : "notes.txt", content }) } };
				return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
			}
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: "edits fixture done" }, finish_reason: "stop" }] })}\n\ndata: [DONE]\n\n`);
		}
		// item 36d: one command reading a file in a folder outside the chat's: "outside fixture <path>"
		const outsideRead = /^outside fixture (.+)$/.exec(user)?.[1];
		if (modelRequest.stream && outsideRead) {
			const results = messages.slice(userAt + 1).filter((message) => message.role === "tool").length;
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			if (results === 0) {
				const call = { index: 0, id: "outside-0", type: "function", function: { name: "shell", arguments: JSON.stringify({ command: `Get-Content -LiteralPath "${outsideRead}"`, purpose: "Read the report" }) } };
				return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
			}
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: "outside fixture done" }, finish_reason: "stop" }] })}\n\ndata: [DONE]\n\n`);
		}
		// item 36q: step-list fixtures. Each reply is a thought then its calls; a process call's id is
		// read from the "started <id>" result before it. "capture" is the shape of his capture.
		const stepKind = /^step list fixture (capture|command|edits|long (\d+))$/.exec(user);
		if (modelRequest.stream && stepKind) {
			const tools = messages.slice(userAt + 1).filter((message) => message.role === "tool");
			const started = [...tools].reverse().map((message) => /^started (\S+)/.exec(String(message.content || ""))?.[1]).find(Boolean) || "";
			const use = (n) => [
				[{ name: "process", args: { action: "start", command: `Start-Sleep -Milliseconds 300; 'build ${n} done'` } }],
				[{ name: "process", args: () => ({ action: "wait", id: started, timeout_s: 10 }) }],
				[{ name: "process", args: () => ({ action: "read", id: started }) }],
			];
			const edit = (a, b) => [{ name: "edit_file", args: { path: "steps.txt", old_string: a, new_string: b } }];
			const kind = stepKind[1];
			const replies = kind === "capture" ? [
				[{ name: "write_file", args: { path: "steps.txt", content: "a1 a2 a3 a4 a5 a6 a7 a8 a9\n" } }],
				...use(1), [...edit("a1", "b1"), ...edit("a2", "b2")], [{ name: "list_dir", args: { path: "." } }],
				...use(2), [...edit("a3", "b3"), ...edit("a4", "b4")],
				...use(3), [{ name: "read_file", args: { path: "steps.txt" } }], [...edit("a5", "b5"), ...edit("a6", "b6")],
				...use(4), [{ name: "search", args: { target: "name", path: ".", pattern: "steps" } }],
			] : kind === "command" ? [
				[{ name: "process", args: { action: "start", command: "Start-Sleep -Seconds 20" } }],
				[{ name: "process", args: () => ({ action: "wait", id: started, timeout_s: 1 }) }],
				[{ name: "process", args: () => ({ action: "read", id: started }) }],
				[{ name: "process", args: () => ({ action: "read", id: started }) }],
				[{ name: "process", args: () => ({ action: "kill", id: started }) }],
			] : kind === "edits" ? [
				[{ name: "write_file", args: { path: "steps.txt", content: "a1 a2 a3\n" } }], edit("a1", "b1"), edit("a2", "b2"), edit("a3", "b3"),
			] : Array.from({ length: Number(stepKind[2]) }, (_, index) => [{ name: "search", args: { target: "name", path: ".", pattern: `step-${index}-*` } }]);
			const reply = tools.length ? replies.reduce((at, calls, index) => at.done + calls.length <= tools.length ? { done: at.done + calls.length, next: index + 1 } : at, { done: 0, next: 0 }).next : 0;
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			// live fixtures pace their replies so a test can watch rows arrive
			const pace = kind === "command" || kind === "edits" ? 700 : /^long/.test(kind) && reply >= Number(stepKind[2] || 0) - 1 ? 1500 : 0;
			if (pace) await sleep(pace);
			if (reply < replies.length) {
				const tool_calls = replies[reply].map((call, index) => ({ index, id: `steps-${reply}-${index}`, type: "function", function: { name: call.name, arguments: JSON.stringify(typeof call.args === "function" ? call.args() : call.args) } }));
				const thought = `data: ${JSON.stringify({ choices: [{ delta: { reasoning_content: `Step ${reply + 1}: I decide what to do next.` }, finish_reason: null }] })}\n\n`;
				return void response.end(`${thought}data: ${JSON.stringify({ choices: [{ delta: { tool_calls }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
			}
			// his capture ends at its last step; the others end with a thought and no call after it
			const last = kind === "capture" ? "" : `data: ${JSON.stringify({ choices: [{ delta: { reasoning_content: "Everything is done; I report." }, finish_reason: null }] })}\n\n`;
			return void response.end(`${last}data: ${JSON.stringify({ choices: [{ delta: { content: "step list done" }, finish_reason: "stop" }] })}\n\ndata: [DONE]\n\n`);
		}
		// item 363: a thought, a command under approval, a command that runs for seconds, an answer
		if (modelRequest.stream && user === "step tooltip fixture") {
			const results = messages.slice(userAt + 1).filter((message) => message.role === "tool").length;
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			const calls = [
				{ command: "Get-Date -Format yyyy", purpose: "Check the year before counting" },
				{ command: "Start-Sleep -Seconds 4; 'counted 42'", purpose: "Count the open alerts" },
			];
			if (results < calls.length) {
				if (results === 1) {
					// the second call's arguments arrive in thirty chunks 200 ms apart: a row that updates five times a second
					const text = JSON.stringify(calls[1]), step = Math.ceil(text.length / 30);
					for (let at = 0; at < text.length; at += step) {
						const head = at === 0 ? { id: "step-tooltip-1", type: "function", function: { name: "shell", arguments: "" } } : { function: {} };
						head.function.arguments = text.slice(at, at + step);
						response.write(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [{ index: 0, ...head }] }, finish_reason: null }] })}\n\n`);
						await sleep(200);
					}
					return void response.end(`data: ${JSON.stringify({ choices: [{ delta: {}, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
				}
				const call = { index: 0, id: `step-tooltip-${results}`, type: "function", function: { name: "shell", arguments: JSON.stringify(calls[results]) } };
				const thought = results === 0 ? `data: ${JSON.stringify({ choices: [{ delta: { reasoning_content: "First I check the year.\nThen I count the open alerts.\nThen I answer." }, finish_reason: null }] })}\n\n` : "";
				return void response.end(`${thought}data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [call] }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
			}
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: "step tooltip done" }, finish_reason: "stop" }] })}\n\ndata: [DONE]\n\n`);
		}
		// item 349 check 2: wide content that must not scroll sideways
		// item 36e: "table fixture small|long|tall|wide|numbers" answers with one kind of table
		const tableKind = /^table fixture (small|long|tall|wide|numbers)$/.exec(user)?.[1];
		if (modelRequest.stream && tableKind) {
			const long = "The reconciliation finished for every account in the northern region, but three ledgers still disagree by small amounts that need a second look from the team that owns them before the quarter closes.";
			const tables = {
				small: "| Order | State |\n|---|---|\n| O60 | Waiting |\n| O61 | Gated |\n| O64 | Done |",
				long: `| Order | Note |\n|---|---|\n| O66 | ${long} |\n| O60 | Waiting |`,
				tall: "| Row | Value |\n|---|---|\n" + Array.from({ length: 60 }, (_, index) => `| row ${index + 1} | ${(index + 1) * 17} |`).join("\n"),
				wide: "| " + Array.from({ length: 14 }, (_, index) => `Column heading ${index + 1}`).join(" | ") + " |\n|" + "---|".repeat(14) + "\n" + Array.from({ length: 4 }, (_, row) => "| " + Array.from({ length: 14 }, (_, index) => `value ${row}-${index}`).join(" | ") + " |").join("\n"),
				numbers: "| Service | Waits on | Size | Code | Marked |\n|---|---|---|---|:---|\n| checkout | 499 | 1,422 KB | O60 | 12 |\n| billing | 472 | 38 MB | 472 | 7 |\n| search | — | 4.5 GB | 456 | 130 |",
			};
			const text = `Here it is.\n\n${tables[tableKind]}\n\nDone.`;
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			return void response.end("data: " + JSON.stringify({ choices: [{ delta: { content: text }, finish_reason: "stop" }] }) + "\n\ndata: [DONE]\n\n");
		}
		if (modelRequest.stream && user === "wide content fixture") {
			const header = "| Service name | Region | Owner team | Alerts open | Critical | Warning | First seen | Last seen | Notes |\n|---|---|---|---:|---:|---:|---|---|---|\n";
			const rows = Array.from({ length: 7 }, (_, index) => `| checkout-payments-gateway-${index} | eu-west-${index} | platform-reliability-team-${index} | ${1200 + index * 37} | ${index + 3} | ${index * 2} | 2026-11-0${index + 1} 08:15 | 2026-12-0${index % 6 + 1} 17:42 | A long note about the incident history and the follow-up that is still open for this service ${index} |`).join("\n");
			const text = `Summary first.\n\n${header}${rows}\n\nSee https://status.example.org/incidents/2026/12/06/checkout-payments-gateway-long-identifier-0123456789abcdef0123456789abcdef for details.\n\n\`\`\`\nconst veryLongLine = "${"x".repeat(240)}";\n\`\`\``;
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			return void response.end("data: " + JSON.stringify({ choices: [{ delta: { content: text }, finish_reason: "stop" }] }) + "\n\ndata: [DONE]\n\n");
		}
    if(modelRequest.stream && user==="retry effects fixture" && !messages.slice(userAt+1).some(m=>m.role==="tool")){
      const tool_calls=["shell","call_service"].map((name,index)=>({index,id:"effects-"+modelRequests.length+"-"+index,type:"function",function:{name,arguments:JSON.stringify(index?{service:"notes",method:"GET",path:"items"}:{command:"Write-Output fixture"})}}));
      response.writeHead(200,{"Content-Type":"text/event-stream"});
      return void response.end("data: "+JSON.stringify({choices:[{delta:{tool_calls},finish_reason:"tool_calls"}]})+"\n\ndata: [DONE]\n\n");
    }
		const undoCase = /acceptance: undo-files ([a-z]+)/.exec(user)?.[1];
    if (modelRequest.stream && undoCase==="retry" && modelRequests.filter(r=>r.stream && r.messages?.at(-1)?.content===user).length>1) {
      await sleep(400);
      response.writeHead(200, {"Content-Type":"text/event-stream"});
      return void response.end('data: '+JSON.stringify({choices:[{delta:{content:"Replacement answer"},finish_reason:"stop"}]})+'\n\ndata: [DONE]\n\n');
    }
		if (modelRequest.stream && undoCase) {
			const results = messages.slice(userAt + 1).filter((message) => message.role === "tool").length;
			if (!results) {
				const tool_calls = ["one", "two"].map((suffix, index) => ({ index, id: `undo-${undoCase}-${suffix}`, type: "function", function: { name: "write_file", arguments: JSON.stringify({ path: `undo-${undoCase}-${suffix}.txt`, content: `${undoCase}-${suffix}-changed\n` }) } }));
				response.writeHead(200, { "Content-Type": "text/event-stream" });
				return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls }, finish_reason: "tool_calls" }] })}\n\ndata: [DONE]\n\n`);
			}
			response.writeHead(200, { "Content-Type": "text/event-stream" });
			return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: `UNDO FILES ${undoCase} DONE` }, finish_reason: "stop" }] })}\n\ndata: [DONE]\n\n`);
		}
		if (!modelRequest.stream) {
			response.writeHead(200, { "Content-Type": "application/json" });
			return void response.end(JSON.stringify({ choices: [{ message: { role: "assistant", content: "ui harness reply" }, finish_reason: "stop" }], usage: { prompt_tokens: 2, completion_tokens: 3 } }));
		}
      response.writeHead(200, { "Content-Type": "text/event-stream" });
      response.write(`data: ${JSON.stringify({ choices: [{ delta: { content: streamDelayMs ? "ui harness " : "ui harness reply" }, finish_reason: null }] })}\n\n`);
      if (streamDelayMs) {
        await sleep(streamDelayMs);
        response.write(`data: ${JSON.stringify({ choices: [{ delta: { content: "reply" }, finish_reason: null }] })}\n\n`);
        await sleep(streamDelayMs);
      }
      response.end(`data: ${JSON.stringify({ choices: [{ delta: {}, finish_reason: "stop" }], usage: { prompt_tokens: 2, completion_tokens: 3 } })}\n\ndata: [DONE]\n\n`);
    });
    await new Promise((done) => model.listen(modelPort, "127.0.0.1", done));
  }

  let app, browserServer, browser;
  const stop = async () => {
    const modelClosed = model?.listening && new Promise((done, reject) => {
      model.close(error => error ? reject(error) : done());
      model.closeAllConnections?.();
    });
    const results = await Promise.allSettled([
      stopChild(app), browserServer ? browserServer.close() : browser?.close(), modelClosed,
    ]);
    const failures = results.filter(result => result.status === "rejected").map(result => result.reason);
    if (failures.length) throw new AggregateError(failures, "UI fixture cleanup failed");
  };
  try {
    const appPort = await freePort();
    const configPath = join(dataRoot, "harness.json");
    let config = configFor({ appPort, modelPort, data: dataRoot, workspace, agents, connectionModel, brokerURL, memoryEnabled, validEfforts });
    config.connections[0].context.n_ctx = contextSize;
    config.connections[0].capabilities.n_ctx = reportedContext;
    if (freshSetup) { config.connections = []; config.agents = []; }
    if (reuseConfig) {
      config = JSON.parse(await readFile(configPath, "utf8"));
      config.listen = `127.0.0.1:${appPort}`;
      for (const connection of config.connections || []) connection.base_url = `http://127.0.0.1:${modelPort}`;
    }
    if (configure) configure(config);
    config.telemetry = { enabled: false };
    await writeFile(configPath, JSON.stringify(config, null, 2));

    let stderr = "";
    const unixDesktop = nativeDesktop && process.platform !== "win32";
    const args = ["-config", configPath, "-app-root", resolve(appRoot), "-data-root", dataRoot];
    if (unixDesktop) args.push("--window");
    app = spawn(resolve(exe), args, { windowsHide: true, stdio: ["ignore", unixDesktop ? "pipe" : "ignore", "pipe"], env: { ...process.env, AGENTB_FIXTURE_TELEMETRY: "1" } });
    let bootstrapToken = "";
    app.once("error", error => { stderr += error.message; });
    if (unixDesktop) {
      let output = "";
      app.stdout.on("data", chunk => {
        if (bootstrapToken) return;
        output += String(chunk);
        const match = output.match(/#agentb-bootstrap=([^\s]+)\s/);
        if (match) { bootstrapToken = match[1]; output = ""; }
      });
    }
    app.stderr.on("data", (chunk) => { stderr += String(chunk); });

    const base = `http://127.0.0.1:${appPort}`;
    const getDocument = async () => {
      const response = await fetch(`${base}/chat`);
      assert.equal(response.status, 200);
      return true;
    };
    // Restoring many retained journals takes longer than a bare start, so the
    // caller can wait longer; the stderr is carried into the failure either way.
    await waitFor(getDocument, "the harness became ready", readyTimeout).catch((error) => {
      throw new Error(`${error.message}; stderr: ${stderr.slice(-800)}`);
    });

    const launchOptions = { channel: unixDesktop ? "chrome" : "msedge", headless: true, args: [...windowsTestBrowserArgs, ...browserArgs] };
    browserServer = isolatedBrowser ? await chromium.launchServer(launchOptions) : null;
    browser = browserServer ? await chromium.connect(browserServer.wsEndpoint()) : await chromium.launch(launchOptions);
    const context = await browser.newContext({ viewport });
    if (unixDesktop) {
      await waitFor(() => bootstrapToken, "the desktop bootstrap became ready", readyTimeout);
      const response = await context.request.post(`${base}/api/browser-session`, {
        headers: { Origin: base, "X-AgentB-Mutation-Token": bootstrapToken }, data: null,
      });
      assert.equal(response.status(), 204);
    }
    const bootstrap = await context.newPage();
    await bootstrap.goto(`${base}/chat`, { waitUntil: "domcontentloaded" });
    const mutationToken = await bootstrap.locator('meta[name="agentb-mutation-token"]').getAttribute("content");
    const getState = async () => {
      const response = await context.request.get(`${base}/api/state`);
      assert.equal(response.status(), 200);
      return response.json();
    };
    let initial = await waitFor(getState, "the authenticated harness became ready", readyTimeout).catch((error) => {
      throw new Error(`${error.message}; stderr: ${stderr.slice(-800)}`);
    });
    // Item 2qd: production startup no longer invents a chat. UI scenarios that
    // need one create it through the same operator route the browser uses.
    if (!freshSetup && !Object.keys(initial.sessions || {}).length) {
      const created = await context.request.post(`${base}/api/sessions`, {
        data: { label: "UI harness" },
        headers: { "X-AgentB-Mutation-Token": mutationToken },
      });
      assert.equal(created.status(), 201);
      initial = await waitFor(async () => {
        const state = await getState();
        return Object.keys(state.sessions || {}).length ? state : null;
      }, "the UI harness chat was created", readyTimeout);
    }
    await bootstrap.close();

    return {
      base, appPort, modelPort, modelRequests, mutationToken, app, context, browser, initial, getState, dataRoot,
      stderr: () => stderr,
      // failRoute breaks one API path for every page in this context, which is
      // how 2gf reproduces "with `/api/plan` failing" without touching the server.
      async failRoute(pattern, status = 500) {
        await context.route(pattern, (route) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify({ title: "failed for the scenario" }) }));
      },
      stop,
    };
  } catch (error) {
    try { await stop(); } catch (cleanup) {
      throw new AggregateError([error, cleanup], "UI fixture startup and cleanup failed");
    }
    throw error;
  }
}
