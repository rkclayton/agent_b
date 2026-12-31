// The real page over stubbed state, measured in an installed headless browser. It needs no build,
// no npm package and no server of ours, so the regular web gate can hold what only layout shows.
import { spawn } from "node:child_process";
import fs from "node:fs";
import { createServer } from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { removeTreeWithinAllowedRoots } from "../tools/removal-guard.mjs";
import { bindTestProcesses, stopTestBrowser, windowsTestBrowserArgs } from "../tools/test-process-job.mjs";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".json": "application/json", ".webmanifest": "application/manifest+json", ".png": "image/png", ".ico": "image/x-icon", ".woff2": "font/woff2" };
const browsers = process.platform === "win32"
  ? [process.env["ProgramFiles(x86)"], process.env.ProgramFiles].filter(Boolean).flatMap((base) => [path.join(base, "Microsoft/Edge/Application/msedge.exe"), path.join(base, "Google/Chrome/Application/chrome.exe")])
  : ["/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/chromium-browser", "/usr/bin/microsoft-edge", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"];

export const chat = (id, extra = {}) => ({ id, label: id, name: id, role: "b", agent_id: "agent_b", connection_id: "one", workspace: "C:/work/scratch", permissions: "", run: { status: "idle" }, chat: [], messages: [], timeline: [], history_start: 0, history_end: 0, history_total: 0, cursor: { generation: 1, offset: 1 }, last_activity: "2026-01-01T00:00:00Z", runnable: true, ...extra });

// servePage answers /chat on `state`; `web` is the tree to serve, so a check can be pointed at an older one.
export async function servePage({ state = {}, tree = { folders: [], chats: [] }, storage = {}, selected = "", api = {}, measure = () => null, argument = null, web = process.env.AGENTB_WEB || path.join(root, "web") }) {
  const snapshot = { sessions: {}, active: "", connections: [], tools: [], flow: { stages: [], edges: [] }, config: { agents: [], connections: [] }, profiles: { active: "", names: [] }, ...state };
  let finish;
  const answer = new Promise((resolve, reject) => { finish = { resolve, reject }; });
  const calls = [], asked = [];
  const streams = new Set();
  const boot = `<script>for (const [key, value] of Object.entries(${JSON.stringify(storage)})) localStorage.setItem(key, typeof value === "string" ? value : JSON.stringify(value)); sessionStorage.setItem("agentb.selection", ${JSON.stringify(JSON.stringify({ agent_id: "agent_b", session_id: selected }))});</script>`;
  const probe = `<script type="module">
    const send = (body) => fetch("/fixture-result", { method: "POST", body: JSON.stringify(body) });
    try {
      const { store } = await import("/static/js/bus.js");
      while (!store.loaded || !document.querySelector(".chat-list-row, .chat-list-view-all")) await new Promise((done) => setTimeout(done, 20));
      await document.fonts.ready;
      await new Promise((done) => setTimeout(done, 150));
      await send({ value: await (${measure.toString()})(${JSON.stringify(argument)}) ?? null });
    } catch (error) { await send({ error: String(error?.stack || error) }); }
  </script>`;
  const server = createServer(async (request, response) => {
    const url = new URL(request.url, "http://localhost");
    let body = ""; for await (const chunk of request) body += chunk;
    const json = (value) => { response.setHeader("Content-Type", "application/json"); response.end(JSON.stringify(value)); };
    if (url.pathname === "/fixture-result") { response.end(); const result = JSON.parse(body); return void (result.error ? finish.reject(new Error(result.error)) : finish.resolve({ value: result.value, calls })); }
    if (url.pathname === "/chat") {
      const page = fs.readFileSync(path.join(web, "index.html"), "utf8").replace("<head>", `<head><meta name="agentb-mutation-token" content="fixture">${boot}`).replace("</body>", `${probe}</body>`);
      response.setHeader("Content-Type", "text/html");
      return void response.end(page);
    }
    if (url.pathname.startsWith("/static/")) {
      const file = path.resolve(web, url.pathname.slice(8));
      if (!file.startsWith(path.resolve(web) + path.sep) || !fs.existsSync(file)) { response.statusCode = 404; return void response.end(); }
      response.setHeader("Content-Type", types[path.extname(file)] || "application/octet-stream");
      return void response.end(fs.readFileSync(file));
    }
    if (url.pathname === "/api/events") {
      response.writeHead(200, { "Content-Type": "text/event-stream" });
      streams.add(response);
      response.on("close", () => streams.delete(response));
      return void response.write(`event: snapshot\ndata: ${JSON.stringify({ type: "snapshot", data: snapshot })}\n\n`);
    }
    asked.push(`${request.method} ${url.pathname}`);
    if (request.method !== "GET") calls.push({ path: url.pathname, body: body ? JSON.parse(body) : null });
    if (url.pathname === "/api/state") return json(snapshot);
    if (url.pathname === "/api/chats/tree") return json(tree);
    json(api[url.pathname] ?? {});
  });
  await new Promise((done) => server.listen(0, "127.0.0.1", done));
  return {
    url: `http://127.0.0.1:${server.address().port}/chat`, answer, asked, fail: finish.reject,
    emit: (event) => { for (const stream of streams) stream.write(`event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`); },
    close: async () => { server.closeAllConnections(); await new Promise((done) => server.close(done)); },
  };
}

// measurePage returns what `measure(argument)` resolves to in that page, in an installed browser.
export async function measurePage({ width = 1280, height = 860, scale = 1, timeout = 15000, reducedMotion, viewport = false, screenshot, ...options }) {
  const browser = browsers.find((file) => fs.existsSync(file));
  if (!browser) throw new Error("no Edge or Chrome is installed for the page fixture");
  await bindTestProcesses();
  const page = await servePage(options);
  const profile = fs.mkdtempSync(path.join(os.tmpdir(), "agentb-page-"));
  const needsDebugger = reducedMotion || viewport || screenshot;
  const child = spawn(browser, ["--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-background-networking", "--disable-component-update", ...windowsTestBrowserArgs, ...(process.platform === "linux" ? ["--no-sandbox"] : []), `--user-data-dir=${profile}`, `--window-size=${width},${height}`, `--force-device-scale-factor=${scale}`, ...(needsDebugger ? ["--remote-debugging-port=0", "about:blank"] : [page.url])], { windowsHide: true, stdio: "ignore" });
  const exited = new Promise((done) => child.once("close", done));
  child.once("error", page.fail);
  const timer = setTimeout(() => page.fail(new Error(`the page gave no measurement in ${timeout} ms; it asked for ${page.asked.join(", ") || "nothing"}`)), timeout);
  let mediaSocket;
  try {
    if (needsDebugger) {
      const debuggerSession = await Promise.race([page.answer, navigateWithDebugger(profile, page.url, reducedMotion, viewport ? { width, height, deviceScaleFactor: scale, mobile: false } : null, timeout)]);
      mediaSocket = debuggerSession.socket;
      const answer = await page.answer;
      if (screenshot) {
        const { data } = await debuggerSession.call(4, "Page.captureScreenshot", { format: "png" });
        fs.writeFileSync(screenshot, Buffer.from(data, "base64"));
      }
      return answer;
    }
    return await page.answer;
  }
  finally {
    clearTimeout(timer);
    mediaSocket?.close?.();
    try {
      await stopTestBrowser(child);
      await exited;
    } finally {
      await page.close();
      for (let left = 20; left; left--) try { removeTreeWithinAllowedRoots(profile, [os.tmpdir()]); break; } catch (error) { if (left === 1) process.stderr.write(`page fixture profile kept: ${error.message}\n`); await new Promise((done) => setTimeout(done, 250)); }
    }
  }
}

// Pin media preferences in tests that explicitly measure motion. The product
// still responds to the user's real OS preference in an ordinary browser.
async function navigateWithDebugger(profile, address, value, viewport, timeout) {
  const deadline = Date.now() + timeout;
  let target;
  while (!target && Date.now() < deadline) {
    try {
      const port = fs.readFileSync(path.join(profile, "DevToolsActivePort"), "utf8").split("\n")[0];
      const tabs = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
      target = tabs.find(tab => tab.type === "page")?.webSocketDebuggerUrl;
    } catch {}
    if (!target) await new Promise(done => setTimeout(done, 30));
  }
  if (!target) throw new Error("browser debugging endpoint did not open");
  const socket = new WebSocket(target);
  try {
    await new Promise((resolve, reject) => {
      socket.addEventListener("open", resolve, { once: true });
      socket.addEventListener("error", reject, { once: true });
    });
    const call = (id, method, params) => new Promise((resolve, reject) => {
      const receive = event => {
        const reply = JSON.parse(event.data);
        if (reply.id !== id) return;
        socket.removeEventListener("message", receive);
        if (reply.error) reject(new Error(reply.error.message)); else resolve(reply.result);
      };
      socket.addEventListener("message", receive);
      socket.send(JSON.stringify({ id, method, params }));
    });
    if (value) await call(1, "Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value }] });
    if (viewport) await call(2, "Emulation.setDeviceMetricsOverride", viewport);
    await call(3, "Page.navigate", { url: address });
    return { socket, call };
  } catch (error) { socket.close(); throw error; }
}
