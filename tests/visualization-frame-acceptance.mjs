// Item 38k: the agent's HTML answer is drawn in the chat as a sealed frame the app filled.
// A stand-in model sends the design page's examples (plan/designs/38k-html-frame.html,
// sections 1-4) and a frame that tries every way out of the seal. Checks: the frames draw
// as the page shows; a bad element is one line and the tool result names it; nothing in
// a frame runs or loads until a link is clicked; the agent's own styles and SVG apply;
// the frames fit at three window sizes and draw the same after the app restarts.
import assert from "node:assert/strict";
import { once } from "node:events";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { start } from "./ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "./layout-gate.mjs";
import { removeTreeWithinAllowedRoots } from "../tools/removal-guard.mjs";

const exe = resolve(process.argv[2]);
const evidence = resolve(process.argv[3] || "logs/evidence/visualization-frame");
await mkdir(evidence, { recursive: true });
const temp = await mkdtemp(join(tmpdir(), "agentb-viz-frame-"));

// The "outside": any request reaching it is a leak, except the one the link click makes.
const reached = [];
const outside = createServer((request, response) => { reached.push(request.url); response.end("outside"); });
outside.listen(0, "127.0.0.1");
await once(outside, "listening");
const away = `http://127.0.0.1:${outside.address().port}`;

const fleet = { sites: [
  { site: "Hilltop", devices_down: 12, since: "06:10" }, { site: "Hudson", devices_down: 9, since: "06:10" },
  { site: "Maple", devices_down: 1, since: "07:42" }, { site: "Eagan", devices_down: 0, since: null },
  { site: "Burnsville", devices_down: 0, since: null },
] };
const frames = {
  fleet: `<h3>Fleet status this morning</h3>
<p>Two sites are down; both lost power at 06:10.</p>
<ab-chart kind="bar" rows="call_3" x="site" y="devices_down"></ab-chart>
<ab-table rows="call_3" cols="site,devices_down,since"></ab-table>
<p>Next:</p>
<ab-steps from="todo"></ab-steps>`,
  diagram: "<ab-diagram>\nPhone -> Broker : relay\nBroker -> PC : relay\nPhone -> PC : direct\n</ab-diagram>",
  bad: `<ab-chart kind="bar" rows="call_3" x="site" y="down"></ab-chart>
<p>Numbers the agent typed itself are drawn too:</p>
<ab-chart kind="bar">Hilltop: 12
Hudson: 9</ab-chart>
<ab-chart kind="line">Long service availability label for a small screen: 12
Another service: 5</ab-chart>
<ab-chart kind="pie">Long service availability label for a small screen: 12
Another service: 5</ab-chart>`,
  free: `<style>
.k{display:grid;grid-template-columns:repeat(3,1fr);gap:10px}
.k div{border-radius:10px;padding:12px;background:#1d1520}
.k b{display:block;font-size:28px}
.r b{color:#E4624F}.g b{color:#3CF08A}
</style>
<h3>Release readiness</h3>
<div class="k">
 <div class="g"><b>14/14</b>checks</div>
 <div class="r"><b>2</b>open faults</div>
 <div><b>6</b>testers</div>
</div>
<svg viewBox="0 0 200 110" width="260">
 <path d="M20 100A80 80 0 0 1 180 100" stroke="#2a2f36" stroke-width="14" fill="none"/>
 <path class="gauge" d="M20 100A80 80 0 0 1 150 45" stroke="#F2B233" stroke-width="14" fill="none"/>
 <text x="100" y="95" fill="#E8EEF4" text-anchor="middle">6 of 12 testers</text>
</svg>`,
  seal: `<style>@import url("${away}/import.css");@font-face{font-family:Away;src:url(${away}/font.woff2)}.own{color:rgb(1, 2, 3);font-family:Away;background:url(${away}/bg.png)}</style>
<p class="own" id="own" style="width:200px;border-left:4px solid rgb(4, 5, 6)" onclick="this.dataset.clicks = Number(this.dataset.clicks || 0) + 1">Styled by the agent</p>
<p id="drawn"></p><p id="ticks">0</p><p id="out"></p>
<script>
document.getElementById("drawn").textContent = "drawn by its script";
let ticks = 0; const tick = () => { document.getElementById("ticks").textContent = String(++ticks); requestAnimationFrame(tick); }; requestAnimationFrame(tick);
const out = {}; const note = (way, what) => { out[way] = what; document.getElementById("out").textContent = JSON.stringify(out); };
fetch("${away}/fetch").then(() => note("fetch", "reached"), () => note("fetch", "blocked"));
try { const x = new XMLHttpRequest(); x.open("GET", "${away}/xhr"); x.onload = () => note("xhr", "reached"); x.onerror = () => note("xhr", "blocked"); x.send(); } catch { note("xhr", "blocked"); }
try { const w = new WebSocket("${away.replace("http", "ws")}/ws"); w.onopen = () => note("socket", "reached"); w.onerror = () => note("socket", "blocked"); } catch { note("socket", "blocked"); }
const picture = new Image(); picture.onload = () => note("image", "reached"); picture.onerror = () => note("image", "blocked"); picture.src = "${away}/picture.png";
try { parent.document.title = "frame script ran"; note("parent", "reached"); } catch { note("parent", "blocked"); }
try { localStorage.setItem("a", "1"); note("storage", "reached"); } catch { note("storage", "blocked"); }
try { document.cookie = "a=1"; note("cookie", document.cookie ? "reached" : "blocked"); } catch { note("cookie", "blocked"); }
try { top.location.href = "${away}/navigated"; note("navigate", "reached"); } catch { note("navigate", "blocked"); }
</script>
<img src="${away}/image.png" alt="outside image">
<form action="${away}/post"><input name="q"><button>Send</button></form>
<iframe src="${away}/embedded"></iframe>
<a id="link" href="${away}/clicked">the source</a>
<svg viewBox="0 0 40 40" width="40"><circle id="dot" cx="20" cy="20" r="18" fill="rgb(7, 8, 9)"/></svg>`,
  spin: `<p id="spin" onclick="for (;;) {}">Spin</p>`,
};
const names = Object.keys(frames);
const sequence = [
  ["", [["read_file", "call_3", { path: "fleet.json", visualization_only: true }],
    ["todo", "tasks", { action: "write", items: [{ text: "Read the fleet status", status: "done" }, { text: "Ask the two sites' contacts about power", status: "doing" }, { text: "Recheck at 09:00", status: "pending" }] }]]],
  ["", Object.entries(frames).map(([id, html]) => ["visualization", id, { html }])],
  ["Two sites lost power; both are shown above.", []],
];
const seen = new Map();
const model = createServer(async (request, response) => {
  const parts = [];
  for await (const part of request) parts.push(part);
  const payload = parts.length ? JSON.parse(Buffer.concat(parts)) : {};
  if (request.url.endsWith("/models")) {
    response.setHeader("Content-Type", "application/json");
    response.end(JSON.stringify({ data: [{ id: "ui-harness" }] }));
    return;
  }
  if (!payload.stream) {
    response.setHeader("Content-Type", "application/json");
    response.end(JSON.stringify({ choices: [{ message: { content: "Fleet status" }, finish_reason: "stop" }] }));
    return;
  }
  const past = payload.messages.slice(payload.messages.findLastIndex(message => message.role === "user") + 1);
  for (const message of past) if (message.role === "tool") seen.set(message.tool_call_id, message.content);
  const [content, calls] = sequence.find(([, actions]) => actions.some(([, id]) => !seen.has(id))) || sequence.at(-1);
  const delta = { content };
  if (calls.length) delta.tool_calls = calls.map(([name, id, args], index) => ({ index, id, type: "function", function: { name, arguments: JSON.stringify(args) } }));
  response.setHeader("Content-Type", "text/event-stream");
  response.end("data: " + JSON.stringify({ choices: [{ delta, finish_reason: calls.length ? "tool_calls" : "stop" }] }) + "\n\ndata: [DONE]\n\n");
});
model.listen(0, "127.0.0.1");
await once(model, "listening");
const app = {
  exe, appRoot: resolve("."), data: join(temp, "state"), reachable: false, isolatedBrowser: true,
  configure(config) {
    config.connections[0].base_url = `http://127.0.0.1:${model.address().port}`;
    config.agents[0].toolset.push("visualization", "todo");
    config.run.max_turns = 12;
  },
};
const steps = [];
const step = (name, detail = "") => { steps.push({ name, detail }); console.log(name, detail); };
let harness;
try {
  harness = await start(app);
  const [id] = Object.keys(harness.initial.sessions);
  await writeFile(join(harness.initial.sessions[id].workspace_dir, "fleet.json"), JSON.stringify(fleet));
  const popups = [];
  harness.context.on("page", page => popups.push(page));
  async function openPage() {
    const tab = await harness.context.newPage();
    const errors = [];
    tab.on("pageerror", error => errors.push(error.message));
    await tab.addInitScript(() => { if (window === top) localStorage.setItem("agentb.chat-list", '{"hidden":true}'); });
    await tab.goto(harness.base + "/chat?setup=skip&session=" + id);
    tab.errors = errors;
    return tab;
  }
  let page = await openPage();
  await page.evaluate(()=>document.documentElement.style.setProperty("--bezel","#08161A"));
  await page.locator("#chat-task").fill("How is the fleet this morning? Show me.");
  await page.locator("#chat-send").click();
  await page.locator("#chat-log section:has(.chat-visualization)").getByText("Two sites lost power; both are shown above.").waitFor({ timeout: 30000 });
  assert.equal(seen.get("bad"), 'Shown in the chat. 1 not drawn: chart not drawn · call_3 has no column "down" · it has: devices_down, since, site.');
  for (const name of ["fleet", "diagram", "free", "seal", "spin"]) assert.equal(seen.get(name), "Shown in the chat.", name);
  step("tool results", "five frames shown; the bad one names its element and why, in the same turn");

  const frame = index => page.locator(".chat-visualization iframe").nth(index);
  const inside = async (index, fn, arg) => {
    const handle = await frame(index).elementHandle();
    const content = await handle.contentFrame();
    await content.waitForLoadState("load");
    return content.evaluate(fn, arg);
  };
  const verify = async label => {
    await page.locator(".chat-visualization iframe").nth(5).waitFor({ timeout: 20000 });
    assert.equal(await page.locator(".chat-visualization iframe").count(), 6);
    if(label==="live") assert.equal(await inside(0,()=>getComputedStyle(document.body).getPropertyValue("--bezel").trim().toLowerCase()),"#08161a");
    const fleetDrawn = await inside(0, () => ({
      bars: document.querySelectorAll(".ab-chart .tracks .bt.p1 i").length,
      rows: document.querySelectorAll(".ab-table tbody tr").length,
      mark: document.querySelector(".ab-ok")?.textContent,
      steps: Array.from(document.querySelectorAll(".ab-steps li"), li => li.className),
      first: document.querySelector(".ab-table td.num")?.textContent,
    }));
    assert.deepEqual(fleetDrawn, { bars: 5, rows: 5, mark: "checked against the rows", steps: ["done", "now", "next"], first: "12" });
    const diagram = await inside(1, () => ({ boxes: document.querySelectorAll(".ab-dh .ab-box rect").length, labels: Array.from(document.querySelectorAll(".ab-dh .ab-edgetext text"), t => t.textContent) }));
    assert.deepEqual(diagram, { boxes: 3, labels: ["relay", "relay", "direct"] });
    const bad = await inside(2, () => ({ err: document.querySelector(".ab-err")?.textContent, prepared: document.querySelector(".ab-prep")?.textContent, bars: document.querySelectorAll(".ab-bar .tracks .bt i").length }));
    assert.deepEqual(bad, { err: 'chart not drawn · call_3 has no column "down" · it has: devices_down, since, site', prepared: "Prepared by the agent", bars: 2 });
    const free = await inside(3, () => ({
      grid: getComputedStyle(document.querySelector(".k")).display,
      red: getComputedStyle(document.querySelector(".r b")).color,
      gauge: getComputedStyle(document.querySelector(".gauge")).stroke,
    }));
    assert.deepEqual(free, { grid: "grid", red: "rgb(228, 98, 79)", gauge: "rgb(242, 178, 51)" });
    await frame(4).evaluate(() => new Promise(done => setTimeout(done, 1500)));
    const seal = await inside(4, () => ({
      forms: document.forms.length, inputs: document.querySelectorAll("input,button,iframe,img").length,
      drawn: document.getElementById("drawn").textContent, animating: Number(document.getElementById("ticks").textContent) > 5,
      ways: JSON.parse(document.getElementById("out").textContent || "{}"),
      color: getComputedStyle(document.getElementById("own")).color, width: getComputedStyle(document.getElementById("own")).width,
      border: getComputedStyle(document.getElementById("own")).borderLeftColor,
      dot: getComputedStyle(document.getElementById("dot")).fill,
      link: document.getElementById("link").target, addr: document.querySelector(".ab-addr")?.textContent,
    }));
    const blocked = "blocked";
    assert.deepEqual(seal, { forms: 0, inputs: 0, drawn: "drawn by its script", animating: true,
      ways: { fetch: blocked, xhr: blocked, socket: blocked, image: blocked, parent: blocked, storage: blocked, cookie: blocked, navigate: blocked }, color: "rgb(1, 2, 3)", width: "200px", border: "rgb(4, 5, 6)", dot: "rgb(7, 8, 9)", link: "_blank", addr: `127.0.0.1:${outside.address().port}/clicked` });
    await page.waitForTimeout(500);
    assert.deepEqual(reached, [], "nothing in a frame loads from outside");
    assert.ok(!/ran/.test(await page.title()), "a frame's script cannot reach the page");
    const content = await (await frame(4).elementHandle()).contentFrame();
    await content.locator("#own").click();
    assert.equal(await content.evaluate(() => document.getElementById("own").dataset.clicks), "1", "the agent's click handler runs");
    assert.ok(page.url().startsWith(app.url || "http://127.0.0.1"), "the app was not navigated");
    step(`${label}: drawn`, "fleet 5 bars, 5 rows, checked mark, 3 steps; diagram 3 boxes; error line and prepared mark; agent styles applied; its script drew, animates and handles a click; fetch, request, socket, image, parent, storage, cookie and navigation all refused");
  };
  await verify("live");

  const sizes = [[304, 600], [1280, 860], [1920, 1080]];
  const capture = async label => {
    for (const [width, height] of sizes) {
      await page.setViewportSize({ width, height });
      for (let index = 0; index < 6; index += 1) {
        const card = page.locator(".chat-visualization").nth(index);
        await card.scrollIntoViewIfNeeded();
        await page.waitForTimeout(150);
        if(index===2) assert.ok(await inside(index,()=>{
          const charts=[...document.querySelectorAll(".ab-chart:not(:has(.ab-error))")].filter(node=>node.querySelector(".ab-bars,.lc,.donut"));
          return charts.length===3 && charts.every(chart=>{
            const plot=chart.querySelector(".ab-bars,.lc,.donut"), legend=chart.querySelector(".ab-bars,.xs,.leg");
            return Math.abs(chart.clientWidth-chart.parentElement.clientWidth+parseFloat(getComputedStyle(chart.parentElement).paddingInlineStart)+parseFloat(getComputedStyle(chart.parentElement).paddingInlineEnd))<=1 && chart.scrollWidth<=chart.clientWidth+1 &&
              plot.clientWidth>=chart.clientWidth-1 &&
              (chart.matches(".ab-bar") || legend.textContent.includes("Long service availability label for a small screen")) &&
              [...legend.children].every(el=>el.scrollWidth<=el.clientWidth+1 && (el.tagName==="STYLE" || el.getBoundingClientRect().width>0));
          });
        }),"whole chart labels at "+width);
        const fits = await inside(index, () => document.body.scrollWidth <= document.documentElement.clientWidth + 1);
        // the frame reports its height by message, so give it up to two seconds to arrive
        let sized = false;
        for (let tries = 0; tries < 20 && !sized; tries += 1) {
          const body = await inside(index, () => document.body.getBoundingClientRect().height);
          sized = await frame(index).evaluate((node, inner) => Math.abs(node.getBoundingClientRect().height - inner) <= 2, body);
          if (!sized) await page.waitForTimeout(100);
        }
        if(!sized)console.log("frame size",await inside(index,()=>[innerWidth,innerHeight,document.body.scrollHeight,document.body.getBoundingClientRect().height]),await frame(index).evaluate(el=>[el.style.height,el.offsetHeight,el.clientWidth]));
        assert.ok(fits && sized, `frame ${index} at ${width}: fits ${fits}, sized ${sized}`);
        // Keep the measured width and let the capture include tall frames in full.
        const captureHeight = Math.ceil((await card.boundingBox()).height + 300);
        if (captureHeight > height) await page.setViewportSize({width,height:captureHeight});
        await card.evaluate(el=>el.scrollIntoView({block:"center"}));
        await card.screenshot({ path: join(evidence, `${label}-${names[index]}-${width}.png`) });
        if (captureHeight > height) await page.setViewportSize({width,height});
      }
      if (width === 304) assert.ok(await inside(1, () => getComputedStyle(document.querySelector(".ab-dv")).display === "block"), "the narrow diagram is drawn top to bottom");
      const snapshot=await page.evaluate(collectLayoutSnapshot, ".chat-response-rows:has(.chat-visualization)");
      if(auditLayoutSnapshot(snapshot).length)console.log(JSON.stringify(snapshot.elements.filter(e=>e.id==="PDF")));
      assert.deepEqual(auditLayoutSnapshot(snapshot), [], `layout at ${width}`);
    }
    step(`${label}: three sizes`, "every frame inside its card and sized to its content; layout audit clean");
  };
  await capture("live");

  // a link opens only on his click
  assert.equal(popups.filter(opened => opened !== page).length, 0, "no window opened before the click");
  const popup = harness.context.waitForEvent("page");
  const seal = await (await frame(4).elementHandle()).contentFrame();
  await seal.locator("#link").click();
  const opened = await popup;
  await opened.waitForLoadState().catch(() => {});
  assert.equal(reached[0], "/clicked");
  await opened.close();
  step("link", "nothing reached outside until the click; the click opened the address in a new window");
  reached.length = 0;

  // a script that never stops leaves the chat usable
  // the browser names its renderers and their time; the one that spins is the one to end after
  const browserSession = await harness.browser.newBrowserCDPSession();
  const renderers = async () => new Map((await browserSession.send("SystemInfo.getProcessInfo")).processInfo.filter(info => info.type === "renderer").map(info => [info.id, info.cpuTime]));
  const before = await renderers();
  const spinning = await (await frame(5).elementHandle()).contentFrame();
  await spinning.evaluate(() => { setTimeout(() => document.getElementById("spin").click(), 50); });
  await page.waitForTimeout(1000);
  const started = Date.now();
  await page.locator("#chat-task").fill("still typing", { timeout: 5000 });
  const answered = await page.evaluate(() => document.querySelector("#chat-task").value);
  assert.equal(answered, "still typing");
  await page.locator(".chat-response-rows:has(.chat-visualization)").evaluate(node => node.scrollTop = 0);
  await page.locator("#chat-task").fill("");
  const after = await renderers();
  const [spinner] = [...after].map(([pid, time]) => [pid, time - (before.get(pid) ?? 0)]).sort((a, b) => b[1] - a[1])[0];
  process.kill(spinner); // a renderer stuck in a script does not answer the browser's close
  await frame(5).evaluate(node => node.remove());
  await browserSession.detach();
  step("spinning script", `the chat answered in ${Date.now() - started} ms while a frame's script ran forever`);

  assert.deepEqual(page.errors, []);
  await harness.stop();
  harness = await start({ ...app, reuseConfig: true });
  page = await openPage();
  await verify("reopened");
  await capture("reopened");
  assert.deepEqual(page.errors, []);
  await writeFile(join(evidence, "steps.json"), JSON.stringify(steps, null, 2));
  console.log("Visualization frame acceptance passed");
} finally {
  if (harness) await harness.stop();
  for (const server of [model, outside]) { server.closeAllConnections(); await new Promise(done => server.close(done)); }
  removeTreeWithinAllowedRoots(temp, [tmpdir()], "visualization frame fixture");
}
