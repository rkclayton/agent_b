import { mkdir, readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { join } from "node:path";
import { expect, test } from "@playwright/test";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const webRoot = fileURLToPath(new URL("../../web/", import.meta.url));
const indexHTML = await readFile(new URL("../../web/index.html", import.meta.url), "utf8");
const evidence = process.env.AGENTB_EVIDENCE_DIR || "test-results/2qz-evidence";
const chatsEvidence = process.env.AGENTB_2XS_EVIDENCE_DIR || "logs/evidence/rel-1.62.199/captures";
const searchEvidence = process.env.AGENTB_2XU_EVIDENCE_DIR || "logs/evidence/rel-1.62.200/captures";

test("The folder list and the virtualized Chats window open search and act on several chats 2xs", async ({ browser }) => {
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
  await expect(page.locator(".chat-list > .chat-list-folder .chat-list-row")).toHaveCount(2000); await expect(page.getByRole("button", { name: "View all", exact: true })).toHaveCount(0);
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
  const boxes=win.locator('.chats-window-row input[type="checkbox"]'); await win.locator('.chats-window-row').first().hover(); await boxes.nth(0).check(); await boxes.nth(2).click({modifiers:["Shift"]}); await expect(win.getByText("3 selected",{exact:true})).toBeVisible(); for (const [name,width,height] of [["wide",1280,860],["medium",800,620],["narrow",390,700]]) { await page.setViewportSize({width,height}); await page.screenshot({path:join(chatsEvidence,`2xs-selection-${name}.png`)}); } await page.setViewportSize({width:1280,height:860}); await expect(win.getByRole("button",{name:"Add to category…",exact:true})).toHaveCount(0); await boxes.nth(2).uncheck(); await boxes.nth(1).uncheck(); await boxes.nth(0).uncheck();
  await win.locator('.chats-window-row').first().hover(); await boxes.nth(0).check(); await boxes.nth(1).check(); await win.getByRole("button",{name:"Delete",exact:true}).click(); const question=page.locator('[data-card=confirm]'); await question.getByRole("button",{name:"Cancel",exact:true}).click(); expect(Object.keys(sessions)).toHaveLength(2000); await win.getByRole("button",{name:"Delete",exact:true}).click(); await question.getByRole("button",{name:"Delete",exact:true}).click(); await expect.poll(()=>Object.keys(sessions).length).toBe(1998); await expect(win.getByRole("button",{name:/Chats 1998/})).toBeVisible();
  await win.getByLabel("Close Chats").click(); await page.getByRole("button", { name: "Search chats", exact: true }).click(); await expect(win.getByRole("searchbox",{name:"Search chats"})).toBeFocused(); await win.getByRole("searchbox",{name:"Search chats"}).fill("alp"); await expect(win.getByText("In messages",{exact:true})).toBeVisible(); await win.locator('.chats-window-message-row[data-session="chat-10"] .chats-window-message-name').click(); expect(await page.evaluate(()=>JSON.parse(sessionStorage.getItem("agentb.selection")).session_id)).toBe("chat-10"); await page.keyboard.press("Control+k"); await expect(win).toBeVisible();
  await context.close();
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

test("39d sidebar folder disclosures and 736 workspace moves", async ({ browser }, testInfo) => {
  const origin = "http://localhost:59999";
  const row = { role: "b", agent_id: "agent_b", complete: true, runnable: true, chat: [], history_total: 1, run: { status: "idle", last_run_id: "finished" }, last_activity: "2026-10-06T06:00:00Z" };
  const snapshot = { sessions: {
    one: { ...row, id: "one", label: "Invoice notes", workspace: "C:\\work\\acme\\Invoices" },
    two: { ...row, id: "two", label: "Garden notes", workspace: "C:\\work\\acme\\Garden" },
    own: { ...row, id: "own", label: "Draft proposal", workspace: "C:\\fixture\\draft", scratch: true },
  }, config: { agents: [{ name: "agent_b" }] }, profiles: { names: [] }, build: {} };
  const tree = { chats: [{ id: "one" }, { id: "two" }, { id: "own" }], categories: [] };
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
        if (request.method() === "POST") {
          const body = request.postDataJSON();
          const chat = snapshot.sessions[body.id];
          const destination = Object.values(snapshot.sessions).find((item) => item.workspace.replaceAll("\\", "/").toLowerCase() === body.workspace)?.workspace;
          if (body.action === "workspace-move-preview") {
            const files = chat.scratch ? [{ from: "proposal.txt", to: "proposal (2).txt" }] : [];
            return route.fulfill({ json: { name: chat.label, from: chat.scratch ? "Default" : chat.workspace, from_default: chat.scratch, to: destination || "Default", to_default: !destination, count: files.length, bytes: files.length * 12, preview: files, renames: files, token: "fixture-plan" } });
          }
          writes++;
          if (body.action === "workspace-move") {
            expect(body.token).toBe("fixture-plan");
            chat.scratch = !destination;
            chat.workspace = destination || "C:\\fixture\\draft";
          }
        }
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
    await expect(invoices).toHaveAttribute("aria-expanded", "true");
    await invoices.locator(".chat-list-folder-name").click();
    await expect(invoices).toHaveAttribute("aria-expanded", "false");
    await expect(invoices.locator('.folder-icon[data-open="false"]')).toBeVisible();
    await invoices.locator(".folder-icon").click();
    await expect(invoices).toHaveAttribute("aria-expanded", "true");
    await expect(invoices.locator('.folder-icon[data-open="true"]')).toBeVisible();
    await garden.press("Space");
    await expect(garden).toHaveAttribute("aria-expanded", "true");
    await expect(page.locator('.chat-list-row.selected[data-session="two"]')).toBeVisible();
    await garden.press("Space");
    await expect(garden).toHaveAttribute("aria-expanded", "false");
    await garden.press("Enter");
    await expect(garden).toHaveAttribute("aria-expanded", "true");
    await garden.press("Enter");
    await expect(garden).toHaveAttribute("aria-expanded", "false");
    await invoices.hover();
    await invoices.getByRole("button", { name: "Invoices folder menu" }).click();
    await expect(page.getByRole("button", { name: "Remove from list" })).toBeVisible();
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
    await expect(page.locator(".chat-list-icon-tile")).toHaveCount(0);
    await expect(page.locator(".chat-list")).toHaveCSS("background-image", "none");
    expect(await page.evaluate(() => getComputedStyle(document.body, "::before").backgroundImage)).toContain("etching.png");
    await expect(heading("Invoices").locator(".folder-icon")).toHaveCSS("color", "rgb(60, 240, 138)");
    for (const [width, height] of [[304,254],[1280,860],[1920,1080]]) {
      await page.setViewportSize({ width, height });
      const icon = heading("Invoices").locator(".folder-icon");
      await expect(icon).toHaveCSS("width", "28px");
      await expect(icon).toHaveCSS("height", "26px");
      await expect(icon.locator(".folder-icon-back")).toHaveCSS("fill", "rgb(60, 240, 138)");
      await expect(heading("Garden").locator(".folder-icon")).toHaveCSS("color", "rgb(154, 167, 180)");
      const issues = await page.evaluate(collectLayoutSnapshot, ".chat-list");
      expect(auditLayoutSnapshot(issues)).toEqual([]);
      const path = process.env.PROOF ? join(process.env.PROOF, "folder-layers-" + width + ".png") : testInfo.outputPath("folder-layers-" + width + ".png");
      await page.screenshot({ path });
    }
    await setRun("stopping");
    await expect(page.locator(".chat-list-folder.working")).toHaveCount(1);
    await setRun("idle");
    await expect(page.locator(".chat-list-folder.working")).toHaveCount(0);
    await expect(heading("Invoices").locator(".folder-icon")).toHaveCSS("color", "rgb(154, 167, 180)");
    await page.setViewportSize({ width: 1280, height: 860 });
    const draft = page.locator('.chat-list-row[data-session="own"]');
    const card = page.locator('dialog[data-card="confirm"]');
    const transfer = await page.evaluateHandle(() => new DataTransfer());
    await draft.dispatchEvent("dragstart", { dataTransfer: transfer });
    await heading("Invoices").dispatchEvent("dragover", { dataTransfer: transfer });
    await expect(heading("Invoices")).toHaveClass(/chat-list-drop-target/);
    await page.screenshot({ path: testInfo.outputPath("workspace-move-drop-target-1280.png") });
    await heading("Invoices").dispatchEvent("drop", { dataTransfer: transfer });
    await expect(card).toContainText("Move Draft proposal?");
    await expect(card).toContainText("Invoices");
    await expect(card).toContainText("proposal.txt → proposal (2).txt");
    await expect(card).toContainText("12 bytes");
    await page.screenshot({ path: testInfo.outputPath("workspace-move-confirm-1280.png") });
    await card.getByRole("button", { name: "Cancel" }).click();
    expect(writes).toBe(0);
    await draft.dragTo(heading("Invoices"), { sourcePosition: { x: 24, y: 8 } });
    await card.getByRole("button", { name: "Move", exact: true }).click();
    await expect(heading("Invoices").locator("..").locator(draft)).toBeVisible();

    await draft.getByRole("button", { name: "Draft proposal", exact: true }).press("Enter");
    const folderLine = page.locator(".chat-folder-fixed");
    const workingFolders = page.locator(".chat-folder-menu");
    await folderLine.press("Enter");
    await workingFolders.getByRole("button", { name: /Garden/ }).press("Enter");
    await expect(card).toContainText("Files stay in the original project folder.");
    await card.getByRole("button", { name: "Move", exact: true }).press("Enter");
    await expect(heading("Garden").locator("..").locator(draft)).toBeVisible();
    await folderLine.click();
    await workingFolders.getByRole("button", { name: "Default", exact: true }).click();
    await card.getByRole("button", { name: "Move", exact: true }).click();
    await expect(heading("Default").locator("..").locator(draft)).toBeVisible();
     expect(writes).toBe(3);
  } finally {
    await context.close();
  }
});
