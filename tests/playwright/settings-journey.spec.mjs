// Item 2mo (a) and (b'): THE SETTINGS JOURNEY, FIRST, BECAUSE IT IS THE ONE THAT
// FAILED HIM.
//
// An external review put it plainly: "Component suites passed while the user
// workflow failed." Every package suite this product has was green on 2026-09-27
// while the operator could not add or remove a connection. The gates covered slices;
// none of them walked a thing an operator actually does from end to end.
//
// So this walks it, and every step asserts WHAT IS ON SCREEN — not an API response,
// not a configuration file. Nine journeys are named by the item; this is the first,
// and the overlaps rel-1.31.0/W0 measured are named in the release report rather than
// rewritten here: simple task, tool task, follow-up, restart and interruption are
// already carried by the chat acceptance's 72 recorded proofs.
//
// (b): deterministic, against the harness's controlled model server, so a failure is
// a product defect and not a model mood.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { createServer } from "node:http";
import { access, mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { freePort, start } from "../ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";
import { removeTreeWithinAllowedRoots } from "../../tools/removal-guard.mjs";

const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const toggleSettings = async (page) => {
	if (await page.locator("#settings-page").isVisible()) return page.getByTitle("Close").click();
	await page.getByRole("button", { name: "File", exact: true }).click();
	await page.getByRole("menuitem", { name: "Settings…", exact: true }).click();
};

async function addServerFixture(page, { address = "", model = "", name = "" } = {}) {
  // The model editor tests seed servers that are purposely unreachable.
  return page.evaluate(async ({ address, model, name }) => {
    const bus = await import("/static/js/bus.js");
    const connections = (await bus.api("/api/config", undefined, "GET")).connections;
    let number = connections.length;
    while (connections.some(item => item.id === `fixture-server-${number}`)) number++;
    const id = `fixture-server-${number}`;
    await bus.api("/api/config", { connections: [{ id, base_url: address, model: model || "fixture-model", label: name || "Fixture model" }] });
    bus.reduce({ type: "snapshot", data: await bus.api("/api/state", undefined, "GET") });
    return id;
  }, { address, model, name });
}

function openServerFixture(page, id) {
  return page.locator(".server-editor").filter({ has: page.locator(`[data-server-ids~="${id}"], [data-server-ids^="${id},"], [data-server-ids$=",${id}"], [data-server-ids*=",${id},"]`) });
}

async function openModelFixture(page, id) {
  await expect(page.locator(`[data-path="connections.${id}.context.n_ctx"]`)).toBeVisible();
}

async function enterSetupServer(page, { address, model, name }) {
  await page.getByRole("button", { name: "Add server", exact: true }).click();
  await page.getByLabel("Address").fill(address);
  await page.getByLabel("Name", { exact: true }).fill(name);
  await page.getByLabel("Model", { exact: true }).fill(model);
}

async function checkSetupServer(page) {
  await page.locator('[data-action="new-model-test"]').click();
  await expect(page.locator("[data-new-status]")).toHaveText("answered");
}

async function saveSetupServer(page) {
  await page.locator('[data-action="settings-save"]').click();
  await expect(page.locator(".add-model-editor")).toHaveCount(0);
  await expect(page).toHaveURL(/#settings\/models$/);
}

test("Activity fits a profile with 40 connections and 60 tools 2zv", async () => {
  test.setTimeout(90_000);
  const fixture = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "activity-data"), agents: ["Second fixture"] });
  try {
    const counters = {
      chats: 212, runs: 1840, turns: 20608, prompt_tokens: 84100000, completion_tokens: 4700000,
      wall_ms: 264960000, first_use: "2026-09-14T09:00:00Z", last_use: "2026-11-18T17:00:00Z",
      worker_reliability: { completed: 1682 },
      tools: Object.fromEntries(Array.from({ length: 60 }, (_, i) => [`fixture-tool-${i}`, { calls: 294, failures: 9 }])),
    };
    const connections = Object.fromEntries(Array.from({ length: 40 }, (_, i) => [`fixture-connection-${i}`, counters]));
    const cleared = [];
    const page = await fixture.context.newPage({ viewport: { width: 1280, height: 860 } });
    const statsRoute = async (route) => {
      const [, id, action] = new URL(route.request().url()).pathname.match(/\/api\/stats\/([^/]+)(?:\/([^/]+))?/) || [];
      if (action === "clear") {
        expect(route.request().postDataJSON()).toEqual({ confirm: true });
        cleared.push(id);
      }
      await route.fulfill({ json: { agent: cleared.includes(id) ? {} : counters, connections } });
    };
    await page.route("**/api/stats/**", statsRoute);
    await page.goto(`${fixture.base}/chat#settings/activity`);
    const activity = page.locator("#activity-panel");
    await expect(activity).toContainText(/1,?840/);
    await page.evaluate(async (names) => {
      const { store, reduce } = await import("/static/js/bus.js");
      store.tools = names.map((name) => ({ name, description: "Fixture tool" }));
      reduce({ type: "config.changed", data: { config: store.config } });
    }, Object.keys(counters.tools));
    await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
    const evidence = join(repo, "logs/evidence/rel-1.62.261");
    await mkdir(evidence, { recursive: true });
    const shape = await activity.evaluate((panel) => ({
      tables: panel.querySelectorAll("table").length, rows: panel.querySelectorAll("tbody tr").length,
      height: Math.round(panel.getBoundingClientRect().height), maxScroll: panel.closest(".settings-content").scrollHeight - panel.closest(".settings-content").clientHeight,
    }));
    await writeFile(join(evidence, shape.rows > 12 ? "before.json" : "after.json"), JSON.stringify(shape, null, 2));
    if (shape.rows > 12) await page.screenshot({ path: join(evidence, "before-1280.png") });
    expect(shape.rows).toBe(12);
    expect(shape.height).toBeLessThan(480);
    expect(shape.maxScroll).toBeLessThanOrEqual(1);
    await expect(activity.getByRole("heading", { name: "Average run" })).toBeVisible();
    await expect(activity.getByRole("heading", { name: "Overall" })).toBeVisible();
    const picker = activity.getByLabel("profile");
    await picker.selectOption("second-fixture");
    await activity.getByRole("button", { name: "Clear stats" }).click();
    await expect(activity).toContainText("Clear all stats for Second fixture?");
    await activity.getByRole("button", { name: "Cancel" }).click();
    expect(cleared).toEqual([]);
    await activity.getByRole("button", { name: "Clear stats" }).click();
    await activity.getByRole("button", { name: "Clear", exact: true }).click();
    await expect(activity).toContainText("This profile has not run yet.");
    expect(cleared).toEqual(["second-fixture"]);
    await picker.selectOption("ui");
    await expect(activity).toContainText("1,840");
    for (const [width, height, zoom] of [[304, 254, 1], [1280, 860, 1], [1920, 1080, 1], [1280, 860, 2], [1920, 1080, 2]]) {
      const viewport = { width: width / zoom, height: height / zoom };
      const scaled = zoom === 1 ? null : await fixture.browser.newContext({ viewport, deviceScaleFactor: zoom });
      try {
        const capture = scaled ? await scaled.newPage() : page;
        if (scaled) {
          await capture.route("**/api/stats/**", statsRoute);
          await capture.goto(`${fixture.base}/chat#settings/activity`);
          await expect(capture.locator("#activity-panel")).toContainText("1,840");
        } else {
          await capture.setViewportSize(viewport);
        }
        await capture.screenshot({ path: join(evidence, `activity-${width}-${zoom}.png`) });
        const settings = capture.locator(".settings-content");
        expect(await settings.evaluate((node) => node.scrollWidth - node.clientWidth)).toBeLessThanOrEqual(1);
        expect(auditLayoutSnapshot(await capture.evaluate(collectLayoutSnapshot, "#activity-panel"))).toEqual([]);
        if (width === 304 || zoom > 1) {
          await capture.getByRole("button", { name: "Clear stats" }).scrollIntoViewIfNeeded();
          await capture.screenshot({ path: join(evidence, `activity-${width}-${zoom}-bottom.png`) });
        }
      } finally {
        await scaled?.close();
      }
    }
  } finally {
    await fixture.stop();
  }
});

test("2z5 background menu follows text colour", async () => {
	const page=await harness.context.newPage();
	try {
		await page.goto(harness.base+"/chat?setup=skip");await toggleSettings(page);
		await page.locator('.settings-nav [data-id="appearance"]').click();
		const ground=page.locator('[data-menu-path="background_color"]');
		await expect(ground).toBeVisible();
		expect(await ground.evaluate(node=>getComputedStyle(node).color)).toBe("rgb(232, 238, 244)");
		const paths=await page.locator('.settings-content [data-menu-path]').evaluateAll(nodes=>nodes.map(n=>n.dataset.menuPath));
		expect(paths.indexOf("background_color")).toBe(paths.indexOf("chat.text_color")+1);
		await expect(ground.locator('xpath=ancestor::div[contains(@class,"setting-row")]')).not.toHaveAttribute("title");
		await ground.click();await expect(ground.locator('xpath=following-sibling::*').locator('strong')).toHaveText(["Graphite","Black","Midnight","Deep sea","Forest","Wine","Umber"]);
	} finally {await page.close();}
});

test("2z5 background surfaces and texture measurements", async () => {
	test.setTimeout(180000);const page=await harness.context.newPage();
	const baseline=process.env.AGENTB_BACKGROUND_BASELINE==="1",dir=join(repo,"logs/evidence/rel-1.62.243",baseline?"before":"after");await mkdir(dir,{recursive:true});
	const themes=baseline?["graphite"]:["graphite","black","midnight","deep-sea","forest","wine","umber"],results=[];
	try {
		await page.goto(harness.base+"/chat?setup=skip");await page.locator('#chat-task').fill("Example message");await page.locator('#chat-send').click();await expect(page.locator('#chat-log')).toContainText("ui harness reply");
		for(const theme of themes){
			await page.setViewportSize({width:1280,height:860});await toggleSettings(page);await page.locator('.settings-nav [data-id="appearance"]').click();
			if(!baseline){await page.locator('[data-menu-path="background_color"]').click();await page.locator(`[data-path="background_color"][data-value="${theme}"]`).click();await expect.poll(async()=>(await harness.getState()).config.background_color).toBe(theme);}
			await toggleSettings(page);
			for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
				await page.setViewportSize({width,height});
				for(const surface of ["chat","list","settings"]){
					if(surface==="list")await page.keyboard.press("Control+k");
					if(surface==="settings"){await page.locator('.chats-window-close').click();await toggleSettings(page);await page.locator('.settings-nav [data-id="appearance"]').click();}
					const selector=surface==="settings"?".settings-content":surface==="list"?".chats-window":"#chat-log";
					const snapshot=await page.evaluate(collectLayoutSnapshot,selector),failures=auditLayoutSnapshot(snapshot);
					const colours=await page.evaluate(()=>{const s=getComputedStyle(document.documentElement);return Object.fromEntries(["--bezel","--well","--raised-fill","--raised-fill-deep","--ink","--mute","--signal","--trace","--alarm","--accent-plan"].map(k=>[k,s.getPropertyValue(k).trim()]));});
					const opacity=await page.evaluate(()=>getComputedStyle(document.body,"::before").opacity);expect(Number(opacity)).toBe(baseline?.0825:.12);
					const capture=join(dir,`${theme}-${surface}-${width}.png`);await page.screenshot({path:capture});results.push({theme,page:surface,size:{width,height},snapshot,failures,colours,opacity,capture});
					if(surface==="settings")await toggleSettings(page);
				}
			}
		}
		await writeFile(join(dir,"measurements.json"),JSON.stringify(results,null,2));
        if(!baseline)expect(results.flatMap(r=>r.failures)).toEqual([]);
	}finally{await page.close();}
});
test("2z5 background survives restart and unknown values fall back", async () => {
	test.setTimeout(120000);
	const options={exe:join(root,"Agent_b.exe"),appRoot:repo,data:join(root,"background-restart")};
	let fresh=await start(options);
	try {
		const page=await fresh.context.newPage();await page.goto(fresh.base+"/chat?setup=skip");await toggleSettings(page);await page.locator('.settings-nav [data-id="appearance"]').click();
		await page.locator('[data-menu-path="background_color"]').click();await page.locator('[data-path="background_color"][data-value="wine"]').click();await expect.poll(async()=>(await fresh.getState()).config.background_color).toBe("wine");
		await fresh.stop();fresh=await start({...options,reuseConfig:true});
		const restarted=await fresh.context.newPage();await restarted.goto(fresh.base+"/chat?setup=skip");await expect.poll(()=>restarted.evaluate(()=>getComputedStyle(document.documentElement).getPropertyValue("--bezel").trim())).toBe("#170D12");
		await fresh.stop();const path=join(options.data,"harness.json"),config=JSON.parse(await readFile(path,"utf8"));config.background_color="unknown";await writeFile(path,JSON.stringify(config));fresh=await start({...options,reuseConfig:true});
		expect((await fresh.getState()).config.background_color).toBe("graphite");
	}finally{await fresh.stop();}
});
let root;
let harness;

test.beforeAll(async () => {
	test.setTimeout(120_000);
  root = await mkdtemp(join(tmpdir(), "agentb-settings-journey-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  harness = await start({ exe, appRoot: repo, data: join(root, "data"), modelIDs: ["journey-model", "second-model"], streamDelayMs: 800 });
});

test("3ar page Save persists drafts and leaving discards only changed settings", async () => {
  test.setTimeout(120_000);
  const options = { exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "data-3ar"), agents: ["Second fixture"] };
  let f = await start(options);
  const config = async () => (await f.getState()).config;
  try {
    let page = await f.context.newPage({ viewport: { width: 1280, height: 860 } });
    await page.goto(`${f.base}/chat#settings/models`);
    const go = id => page.locator(`.settings-nav [data-id="${id}"]`).click();
    const save = page.locator('[data-action="settings-save"]');
    const textSize = page.locator('[data-path="chat.text_size"]');
    const initial = await config();
    await go("appearance");
    await expect(save).toBeDisabled();
    const initialSize = await textSize.inputValue();
    await textSize.fill("17"); await expect(save).toBeEnabled();
    expect((await config()).chat.text_size).toBe(initial.chat.text_size);
    await textSize.fill(initialSize); await expect(save).toBeDisabled();
    await textSize.fill("17"); await go("agents");
    await expect(page.getByText("Your changes on Look & voice won't be saved.")).toBeVisible();
    await page.getByRole("button", { name: "Leave without saving" }).click();
    expect((await config()).chat.text_size).toBe(initial.chat.text_size);
    await go("appearance"); await textSize.fill("17"); await save.click();
    await expect.poll(async () => (await config()).chat.text_size).toBe(17);
    await expect(save).toBeDisabled();
    await go("agents");
    const modelName = page.locator('[data-path="connections.ui.request_timeout_s"]');
    await modelName.fill("123"); await expect(save).toBeEnabled();
    expect((await config()).connections[0].request_timeout_s).toBe(initial.connections[0].request_timeout_s);
    await save.click(); await expect.poll(async () => (await config()).connections[0].request_timeout_s).toBe(123);
    await go("notifications");
    const desktop = page.locator('[data-path="notifications.desktop"]');
    const was = (await config()).notifications.desktop;
    await desktop.click(); await expect(save).toBeEnabled(); expect((await config()).notifications.desktop).toBe(was);
    await save.click(); await expect.poll(async () => (await config()).notifications.desktop).toBe(!was);
    await go("permissions");
    const approval = (await config()).approval.mode;
    await page.locator('[data-path="approval.mode"][data-value="all"]').click();
    await expect(save).toBeEnabled(); expect((await config()).approval.mode).toBe(approval);
    await save.click(); await expect.poll(async () => (await config()).approval.mode).toBe("all");
    const askBefore = !!(await config()).credentials?.ask_before_use;
    await page.locator('[data-path="credentials.ask_before_use"]').click();
    await expect(save).toBeEnabled(); expect(!!(await config()).credentials?.ask_before_use).toBe(askBefore);
    await save.click(); await expect.poll(async () => !!(await config()).credentials?.ask_before_use).toBe(!askBefore);
    await go("storage");
    const retention = (await config()).operator_files.log_retention_days;
    await page.locator('[data-path="operator_files.log_retention_days"]').fill("31");
    expect((await config()).operator_files.log_retention_days).toBe(retention);
    await save.click(); await expect.poll(async () => (await config()).operator_files.log_retention_days).toBe(31);
    await go("about");
    const autoCheck = (await config()).updates.auto_check;
    await page.locator('[data-path="updates.auto_check"]').click();
    expect((await config()).updates.auto_check).toBe(autoCheck);
    await save.click(); await expect.poll(async () => (await config()).updates.auto_check).toBe(!autoCheck);
    await go("agents");
    await expect(page.locator("[data-agent-card]")).toHaveCount(2);
    const thinking = page.locator('[data-path="connections.ui.reasoning.enabled"]');
    const thought = (await config()).connections[0].reasoning.enabled;
    await thinking.click(); await expect(save).toBeEnabled();
    expect((await config()).connections[0].reasoning.enabled).toBe(thought);
    await save.click(); await expect.poll(async () => (await config()).connections[0].reasoning.enabled).toBe(!thought);
    await f.stop(); f = await start({ ...options, reuseConfig: true });
    const reloaded = await config();
    expect(reloaded.chat.text_size).toBe(17);
    expect(reloaded.connections[0].request_timeout_s).toBe(123);
    expect(reloaded.notifications.desktop).toBe(!was);
    expect(reloaded.approval.mode).toBe("all");
    expect(!!reloaded.credentials?.ask_before_use).toBe(!askBefore);
    expect(reloaded.operator_files.log_retention_days).toBe(31);
    expect(reloaded.updates.auto_check).toBe(!autoCheck);
    expect(reloaded.connections[0].reasoning.enabled).toBe(!thought);
  } finally { await f.stop(); }
});

test("3au Detect fills the model review and Confirm saves one independent model",async()=>{
  const f=await start({exe:join(root,"Agent_b.exe"),appRoot:repo,data:join(root,"data-3au"),agents:["Reviewer"],modelIDs:["ui-harness","second-model","third-model"]});
  try {
    const page=await f.context.newPage({viewport:{width:1280,height:860}});
    await page.goto(f.base+"/chat#settings/agents");
    await expect(page.locator(".agent-model-table")).toHaveCount(2);
    await expect(page.locator("[data-action=settings-save]")).toHaveCount(1);
    await page.getByRole("button",{name:"Add model",exact:true}).click();
    await page.getByLabel("Address",{exact:true}).fill(`http://127.0.0.1:${f.modelPort}`);
    await page.locator("[data-action=new-model-detect]").click();
    await expect(page.locator("[data-new-field=context]")).toHaveValue("32768");
    await expect(page.locator("[data-new-field=thinking]")).toHaveValue("true");
    await page.locator("[data-new-field=request_timeout_s]").fill("123");
    await page.getByRole("button",{name:"Confirm",exact:true}).click();
    await expect(page.locator(".add-model-editor")).toHaveCount(0);
    await expect(page.locator(".model-table tbody tr")).toHaveCount(2);
    const saved=(await f.getState()).config.connections.at(-1);
    expect(saved.request_timeout_s).toBe(123);
    expect(saved.reasoning.enabled).toBe(true);
    expect(saved.context.n_ctx).toBe(32768);
    await page.evaluate(async savedID=>{
      const bus=await import("/static/js/bus.js");
      const config=await bus.api("/api/config",{connections:[{id:"ui",credential:"fixture-shared",api_key:"fixture-only-key"},{id:savedID,credential:"fixture-shared"}]});
      bus.reduce({type:"config.changed",data:{config}});
    },saved.id);
    await page.getByRole("button",{name:"Add model",exact:true}).click();
    await page.getByRole("button",{name:"Existing addresses"}).click();
    const addresses=page.locator(".new-model-address .setting-menu");
    await expect(addresses.getByRole("button")).toHaveCount(1);
    await expect(addresses).toContainText("ui-harness");
    await expect(addresses).toContainText("second-model");
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,".settings-content"))).toEqual([]);
    if(process.env.PROOF)await page.screenshot({path:join(process.env.PROOF,"3bj-addresses.png"),fullPage:true});
    await addresses.getByRole("button").click();
    await expect(page.getByRole("heading",{name:"Add model — review"})).toBeVisible();
    await expect(page.getByLabel("Address",{exact:true})).toHaveValue(`http://127.0.0.1:${f.modelPort}`);
    await expect(page.getByLabel("Key",{exact:true})).toHaveValue("");
    await expect(page.locator("[data-new-field=model] option").filter({hasText:"already added"})).toHaveCount(2);
    await expect(page.locator("[data-new-field=model]")).toHaveValue("third-model");
    if(process.env.PROOF)await page.screenshot({path:join(process.env.PROOF,"3bj-review-top.png"),fullPage:true});
    await inspect38n(page,"3bj-review",".settings-content","[data-new-field=model]");
    await page.locator("[data-new-field=request_timeout_s]").fill("321");
    await page.getByRole("button",{name:"Confirm",exact:true}).click();
    await expect(page.locator(".add-model-editor")).toHaveCount(0);
    const added=(await f.getState()).config.connections.find(c=>c.model==="third-model");
    expect(added.credential).toBe("fixture-shared");
    expect(added.request_timeout_s).toBe(321);
    expect(added.api_key).not.toBe("fixture-only-key");

  } finally {await f.stop();}
});

async function inspect38n(page, label, selector, focus = selector) {
  for (const [width,height] of [[304,254],[1280,860],[1920,1080]]) {
    await page.setViewportSize({width,height});
    await page.locator(focus).first().evaluate(el=>el.scrollIntoView({block:"nearest"}));
    await page.evaluate(()=>document.fonts.ready);
    if (process.env.PROOF) await page.screenshot({path:join(process.env.PROOF,label+"-"+width+".png"),fullPage:true});
    expect.soft(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,selector)),label+" "+width).toEqual([]);
  }
}

test("38p overdue unowned schedule names the missed run and attachment action",async()=>{
  const page=await harness.context.newPage();
  try{
    const failure="Missed run. Attach the schedule to its retained chat or recreate it.";
    await page.route("**/api/schedules",r=>r.fulfill({json:{jobs:[{id:"fixture",name:"Morning report",attach:true,last_failure:failure}]}}));
    await page.goto(harness.base+"/chat?setup=skip");
    await page.locator(".chat-list-view-all").click();
    await page.getByRole("button",{name:"Review schedules"}).click();
    const row=page.locator(".chat-schedule-job");
    await expect(row).toContainText(failure);
    await expect(row.getByRole("button",{name:"Attach to retained chat"})).toBeVisible();
    await inspect38n(page,"missed",".chat-schedule-menu",".chat-schedule-job");
  }finally{await page.close()}
});

test("38n install offer while reading, detected, unknown and failed",async()=>{
  const page=await harness.context.newPage();
  const models=[1,6].map(n=>({id:String(n),label:"Local "+n,min_gib:n,artifact:{bytes:n*2**30}}));
  await page.route("**/api/model-install",r=>r.fulfill({json:{catalog:{models},state:{}}}));
  for(const mode of ["done","failed","unknown"]){
    let resolve;
    const hold=new Promise(done=>resolve=done);
    await page.route("**/api/local-detection",async r=>{await hold;await r.fulfill({status:mode==="failed"?500:200,json:{system_memory_bytes:mode==="done"?8*2**30:0}})});
    await page.goto(harness.base+"/setup");
    const offer=page.locator(".setup-option").first();
    await expect(offer).toContainText("Checking this computer");
    if(mode==="done") await inspect38n(page,"reading",".setup-main");
    resolve();
    await expect(offer).toContainText(mode==="done"?"Local 6 · 6.0 GiB":"Local 1 · 1.0 GiB · Memory unknown");
    await expect(offer.getByRole("button")).toBeEnabled();
    await inspect38n(page,mode,".setup-main");
    await page.unroute("**/api/local-detection");
  }
  await page.close();
});

for(const scenario of ["refused","manual","address"]) test("38n remote setup finishes "+scenario,async()=>{
  const fresh=await start({exe:join(root,"Agent_b.exe"),appRoot:repo,data:join(root,"remote-"+scenario),freshSetup:true,modelIDs:["refusal-fixture"]});
  try{
    const page=await fresh.context.newPage();
    await page.route("**/api/local-detection",r=>r.fulfill({json:{}}));
    if(scenario!=="refused") await page.route("**/api/connections/*/models",r=>r.fulfill({status:404,json:{error:"List unavailable"}}));
    await page.goto(fresh.base+"/chat");
    const address="http://127.0.0.1:"+fresh.modelPort;
    await page.getByLabel("Address").fill(address);
    await page.getByRole("button",{name:"Connect",exact:true}).click();
    if(scenario==="refused") await expect(page.locator(".setup-failure-line")).toContainText("top_p must be greater than zero");
    if(scenario==="manual") await page.getByLabel("Model",{exact:true}).fill("typed-model");
    await inspect38n(page,scenario,".setup-main");
    await page.getByRole("button",{name:"Next"}).click();
    await page.getByRole("button",{name:"Finish"}).click();
    await expect(page.locator("#chat-task")).toBeVisible();
    const saved=(await fresh.getState()).config.connections[0];
    expect(saved.base_url).toBe(address);
    expect(saved.model||"").toBe(scenario==="manual"?"typed-model":scenario==="refused"?"refusal-fixture":"");
  }finally{await fresh.stop()}
});

test("38n no agent and phone links, pairing app name",async()=>{
  const fresh=await start({exe:join(root,"Agent_b.exe"),appRoot:repo,data:join(root,"pairing-app"),freshSetup:true});
  try{
    const page=await fresh.context.newPage();
    const status={state:"not paired",log_path:"C:\\Data\\logs\\pairing.log"};
    await page.route("**/api/broker/status",r=>r.fulfill({json:status}));
    await page.route("**/api/broker",r=>{status.offer={code:"fixture-code",fingerprint:"fixture fingerprint",qr:"data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='220' height='220'%3E%3Crect width='220' height='220' fill='white'/%3E%3C/svg%3E"};return r.fulfill({json:status})});
    await page.goto(fresh.base+"/chat?setup=skip");
    await page.getByLabel("Collapse chats").press("Enter");
    await inspect38n(page,"no-agent",".chat-empty",".chat-empty a");
    await page.locator(".chat-empty a").click();
    await page.locator('.settings-nav [data-id="devices"]').click();
    const log=page.locator(".pairing-log");
    await expect(log.locator("a")).toBeHidden();
    await inspect38n(page,"phone",".settings-content",".pairing-log");
    await log.locator("summary").click();
    await expect(log.locator("a")).toBeVisible();
    await inspect38n(page,"log",".settings-content",".pairing-log a");
    await page.locator('[data-action="broker-pair"]').click();
    await expect(page.locator(".pairing-offer")).toContainText("AgentB for Android or iPhone");
    await expect(page.locator(".pairing-offer a")).toHaveAttribute("href","https://play.google.com/apps/testing/app.agentb.android");
    await inspect38n(page,"pair",".settings-content",".pairing-offer");
  }finally{await fresh.stop()}
});

test("390 close setup survives restart at every step and shows HTTP details", async () => {
  test.setTimeout(180000);
  for (const step of [1,2,3]) {
    const options = {exe:join(root,"Agent_b.exe"), appRoot:repo, data:join(root,"close-"+step), freshSetup:true, modelIDs:[step===2?"refusal-fixture":"ui-harness"]};
    let fresh=await start(options);
    try {
      const page=await fresh.context.newPage();
      await page.route("**/api/local-detection", r=>r.fulfill({json:{}}));
      await page.goto(fresh.base+"/chat");
      if(step>1){
        await page.getByLabel("Address").fill("http://127.0.0.1:"+fresh.modelPort);
        await page.getByRole("button",{name:"Connect",exact:true}).click();
        if(step===3) await page.getByRole("button",{name:"Next",exact:true}).click();
        else {
          await expect(page.locator(".setup-failure-line")).toHaveText("chat HTTP 400: top_p must be greater than zero");
          await expect(page.getByRole("button",{name:"Next"})).toBeEnabled();
          for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
            await page.setViewportSize({width,height});
            expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,".setup-main"))).toEqual([]);
            if(process.env.PROOF) await page.screenshot({path:join(process.env.PROOF,"refusal-"+width+".png"),fullPage:true});
          }
        }
      }
      await page.getByTitle("Close setup").click();
      await expect(page.locator("#chat-task")).toBeVisible();
      await page.reload();
      await expect(page.locator("#chat-task")).toBeVisible();
      await fresh.stop();
      fresh=await start({...options,reuseConfig:true});
      const after=await fresh.context.newPage();
      await after.goto(fresh.base+"/chat");
      await expect(after.locator("#chat-task")).toBeVisible();
      await after.goto(fresh.base+"/chat?from=setup#settings/models");
      await after.locator('[data-action="run-first-setup"]').first().click();
      await expect(after).toHaveURL(/\/setup/);
    } finally {await fresh.stop()}
  }
});

test("398 sampling labels and clearing a field, 390 zero top-p in harness.json shows server default",async()=>{
  const fresh=await start({exe:join(root,"Agent_b.exe"),appRoot:repo,data:join(root,"zero"),configure:cfg=>{cfg.connections[0].sampling.thinking.top_p=0;cfg.connections[0].sampling.thinking.from={temperature:'server'}}});
  try{
    const page=await fresh.context.newPage();
    await page.goto(fresh.base+"/chat#settings/models");
    await openModelFixture(page,fresh.initial.config.connections[0].id);
    const field=page.locator('[data-path$=".sampling.thinking.top_p"]').first();
    await field.evaluate(el=>{for(let p=el.parentElement;p;p=p.parentElement)if(p.tagName==="DETAILS")p.open=true});
    await expect(field).toHaveValue("");
    await expect(field).toHaveAttribute("placeholder","server default");
    const grid=page.locator(".sampling-grid").first();
    await expect(grid).toContainText("from server");
    await expect(grid).toContainText("set by you");
    for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
      await page.setViewportSize({width,height});
      await field.scrollIntoViewIfNeeded();
      await page.evaluate(()=>document.fonts.ready);
      const space=await field.evaluate(el=>{const ctx=document.createElement("canvas").getContext("2d");ctx.font=getComputedStyle(el,"::placeholder").font;return el.clientWidth-10-ctx.measureText(el.placeholder).width});
      expect(space, "placeholder space at "+width).toBeGreaterThanOrEqual(0);
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,".sampling-grid"))).toEqual([]);
      if(process.env.PROOF) await grid.screenshot({path:join(process.env.PROOF,"sampling-"+width+".png")});
    }
    const temperature=grid.locator('[data-path$=".sampling.thinking.temperature"]');
    await temperature.fill("0.42");
    await expect(temperature.locator("..")).toContainText("set by you");
    await temperature.fill("");
    await expect(temperature).toHaveAttribute("placeholder","server default");
    await page.locator('[data-action="edit-connection-save"]').first().click();
    await expect.poll(async()=> (await fresh.getState()).config.connections[0].sampling.thinking.temperature).toBeNull();
    expect((await fresh.getState()).config.connections[0].sampling.thinking.top_k).toBe(20);
  }finally{await fresh.stop()}
});

for (const mode of ["Connect", "Install"]) test(`2yk fresh setup ${mode} reaches a working chat`, async () => {
  test.setTimeout(120_000);
  const fresh = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, `fresh-${mode}`), freshSetup: true });
  const page = await fresh.context.newPage();
  page.on("response", async response => { if (response.url().includes("/api/") && (!response.ok() || response.url().endsWith("/probe"))) console.log("fresh setup", response.status(), await response.text()); });
  try {
    expect(fresh.initial.config.agents).toEqual([]);
    expect(fresh.initial.config.connections).toEqual([]);
    await page.route("**/api/local-detection", route => route.fulfill({ json: { system_memory_bytes: 16 * 2 ** 30, gpus: [], accelerators: {} } }));
    await page.route("**/api/model-install", route => route.fulfill({ json: { catalog: { models: [{ id: "local", label: "Local", min_gib: 1, artifact: { bytes: 100 } }] }, state: { running: false, phase: "complete", base_url: `http://127.0.0.1:${fresh.modelPort}`, model: "ui-harness", context: { n_ctx: 32768 } } } }));
    await page.goto(`${fresh.base}/chat`);
    if (mode === "Connect") await page.getByLabel("Address").fill(`http://127.0.0.1:${fresh.modelPort}`);
    await page.getByRole("button", { name: mode, exact: true }).click();
    await expect(page.getByRole("button", { name: "Next", exact: true })).toBeVisible({ timeout: 15000 });
    await page.getByRole("button", { name: "Next", exact: true }).click();
    await page.getByRole("switch").click();
    await page.getByRole("button", { name: "Finish", exact: true }).click();
    await page.waitForURL(/\/chat\?session=/);
    const state = await fresh.getState();
    expect(state.config.connections).toHaveLength(1);
    expect(state.config.agents).toHaveLength(1);
    expect(state.config.agents[0].model_assignment.connection_id).toBe(state.config.connections[0].id);
    await page.locator("#chat-task").fill("first setup message");
    await page.locator("#chat-send").click();
    await expect(page.locator("#chat-log")).toContainText("ui harness reply");
  } finally { await fresh.stop(); }
});

test("2ym browser data reads once, confirms inline, clears and captures", async () => {
  test.setTimeout(120_000);
  const site = createServer((request, response) => response.end("<html><body>browser fixture</body></html>"));
  await new Promise(done => site.listen(0, "127.0.0.1", done));
  const fresh = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(repo, "logs/evidence/rel-1.62.224", `ui-data-${Date.now()}`), browserSite: `http://127.0.0.1:${site.address().port}` });
  const page = await fresh.context.newPage(); let reads = 0;
  page.on("request", request => { if (request.url().endsWith("/api/browser-data") && request.method() === "GET") reads++; });
  try {
    await page.goto(`${fresh.base}/chat`); await page.locator("#chat-task").fill("browser data fixture"); await page.locator("#chat-send").click();
    await expect(page.locator("#chat-log")).toContainText("ui harness reply", { timeout: 30000 });
    const active = (await fresh.getState()).config.profiles?.active;
    const browserRoot = join(fresh.dataRoot, ...(active ? ["profiles", active] : []), "browser");
    const state = JSON.parse(await readFile(join(browserRoot, "state.json"), "utf8"));
    await toggleSettings(page); await page.locator('.settings-nav [data-id="storage"]').click();
    const row = page.locator(".storage-table tbody tr").filter({ has: page.getByRole("rowheader", { name: "Browser data" }) });
    await expect(row).toContainText(/[\d,]+ bytes/);
    const captures = join(repo, "logs/evidence/rel-1.62.224/captures"); await mkdir(captures, { recursive: true });
    const capture = async state => { for (const [width,height] of [[304,720],[1280,860],[1920,1080]]) { await page.setViewportSize({width,height}); await expect(async () => { await row.scrollIntoViewIfNeeded(); }).toPass(); expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,".settings-content"))).toEqual([]); expect(await row.evaluate(el => { const r=el.getBoundingClientRect(); return [...el.querySelectorAll("button, .browser-data-actions > span")].every(child => { const c=child.getBoundingClientRect(); return c.left>=r.left && c.right<=r.right+1; }); })).toBe(true); await expect(async () => { await row.screenshot({path:join(captures,`${state}-${width}.png`)}); }).toPass(); } };
    await capture("size"); const size = await row.textContent();
    await row.getByRole("button", {name:"Clear",exact:true}).click(); await expect(page.locator(".confirm-popover")).toContainText("Clear browser data?"); await capture("confirm");
    await page.locator(".confirm-popover").getByRole("button", {name:"Cancel",exact:true}).click(); await expect(row).toHaveText(size);
    await access(join(browserRoot,"profile")); process.kill(state.PID,0);
    await row.getByRole("button", {name:"Clear",exact:true}).click(); await page.locator(".confirm-popover").getByRole("button", {name:"Clear",exact:true}).click();
    await expect(row).toContainText("empty"); await capture("empty"); await expect(access(join(browserRoot,"profile"))).rejects.toThrow(); expect(() => process.kill(state.PID,0)).toThrow(); expect(reads).toBe(1);
  } finally { await fresh.stop(); site.closeAllConnections?.(); await new Promise(done => site.close(done)); }
});

test("325 browser-data refresh reports beside its Storage row", async () => {
  const page = await harness.context.newPage();
  const message = "Could not read browser data.";
  try {
    await page.route("**/api/browser-data", route => route.fulfill({ status: 500, json: { error: message } }));
    await page.goto(harness.base + "/chat?setup=skip");
    await toggleSettings(page);
    await page.locator('.settings-nav [data-id="storage"]').click();
    const row = page.getByRole("row", { name: /Browser data/ });
    await expect(row.getByText(message, { exact: true })).toBeVisible();
    await expect(page.getByText(message, { exact: true })).toHaveCount(1);
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await row.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
      await page.screenshot({ path: test.info().outputPath("browser-data-error-" + width + ".png") });
    }
    await page.locator('.settings-nav [data-id="credentials"]').click();
    await expect(page.getByText(message, { exact: true })).toHaveCount(0);
  } finally { await page.close(); }
});

test.describe("setup wizard 2xz", () => {
	let wizardRoot;
	let wizardHarness;

	const standIn = async (options = {}) => {
		const state = { mode: options.mode || "ok", requests: 0 };
		const server = createServer(async (request, response) => {
			const key = request.headers.authorization || "";
			if (state.mode === "key" && key !== "Bearer accepted") { response.statusCode = 401; return void response.end(JSON.stringify({ error: "fixture key refused" })); }
			if (request.url === "/v1/models") {
				const models = state.mode === "none" ? [] : (options.models || ["wizard-model"]);
				return void response.end(JSON.stringify({ data: models.map((id) => ({ id, context_length: options.window || 0 })) }));
			}
			if (request.url === "/props") return void response.end(JSON.stringify(options.window ? { default_generation_settings: { n_ctx: options.window } } : {}));
			if (request.url !== "/v1/chat/completions") { response.statusCode = 404; return void response.end(JSON.stringify({ error: "fixture route" })); }
			state.requests += 1;
			if (state.mode === "empty") return void response.end(JSON.stringify({ choices: [{ message: { role: "assistant", content: "" } }] }));
			let body = "";
			for await (const chunk of request) body += chunk;
			if (JSON.parse(body).stream) {
				response.setHeader("Content-Type", "text/event-stream");
				response.write(`data: ${JSON.stringify({ choices: [{ index: 0, delta: { content: "wizard answer" }, finish_reason: null }] })}\n\n`);
				response.write(`data: ${JSON.stringify({ choices: [{ index: 0, delta: {}, finish_reason: "stop" }] })}\n\n`);
				return void response.end("data: [DONE]\n\n");
			}
			response.end(JSON.stringify({ choices: [{ message: { role: "assistant", content: "wizard answer" } }] }));
		});
		await new Promise((done) => server.listen(options.port || 0, "127.0.0.1", done));
		return { url: `http://127.0.0.1:${server.address().port}`, state, close: () => { server.closeAllConnections?.(); return new Promise((done) => server.close(done)); } };
	};

	const openSetup = async (page) => {
		await page.goto(`${wizardHarness.base}/setup?from=settings`);
		await expect(page.getByRole("heading", { name: "Add model", exact: true })).toBeVisible();
	};

	const connect = async (page, url, { key = "", model = "" } = {}) => {
		await page.getByLabel("Address").fill(url);
		if (key || model) {
			await page.getByRole("button", { name: /More options/ }).click();
			if (key) await page.getByLabel("API key").fill(key);
			if (model) await page.getByLabel("Model").fill(model);
		}
		await page.getByRole("button", { name: "Connect" }).click();
	};

	test.beforeAll(async () => {
		test.setTimeout(300_000);
		wizardRoot = await mkdtemp(join(tmpdir(), "agentb-setup-wizard-"));
		const exe = join(wizardRoot, "Agent_b.exe");
		await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
		wizardHarness = await start({ exe, appRoot: repo, data: join(wizardRoot, "data") });
	});

	test.afterAll(async () => {
		await wizardHarness?.stop();
		if (wizardRoot) removeTreeWithinAllowedRoots(wizardRoot, [tmpdir()], "setup wizard Playwright cleanup");
	});

	test("2z0 install failures stay whole beside Install and allow retry", async () => {
		test.setTimeout(180_000);
		const lines = [
			"Prepare folders failed (permission). Check folder access, then Retry with Install.",
			"Runtime download failed (network). Check the connection, then Retry with Install.",
			"Runtime download failed (http status). Retry with Install later.",
			"Runtime download failed (timeout). Check model-install.log, then Retry with Install.",
			"Runtime download failed (disk space). Free disk space, then Retry with Install.",
			"Runtime download failed (hash mismatch). Retry with Install to download again.",
			"Runtime download failed (size). Retry with Install to download again.",
			"Runtime unpack failed (unpack). Retry with Install to download again.",
			"Model download failed (http status). Retry with Install later.",
			"Model metadata failed (metadata). Retry with Install to download again.",
			"Model memory failed (memory). Free memory, then Retry with Install.",
			"Find server failed (other). Check model-install.log, then Retry with Install.",
			"Reserve port failed (port in use). Free the local port, then Retry with Install.",
			"Start server failed (server start). Check model-install.log, then Retry with Install.",
			"Server readiness failed (timeout). Check model-install.log, then Retry with Install.",
			"Save launcher failed (other). Check model-install.log, then Retry with Install.",
			"Save model record failed (other). Check model-install.log, then Retry with Install.",
			"Save connection failed (other). Check model-install.log, then Retry with Install.",
			"Install checks failed (gpu). Check the GPU driver, then Retry with Install.",
		];
		const captures=join(repo,"logs/evidence/rel-1.62.238/captures");await mkdir(captures,{recursive:true});
		for(const [index,line] of lines.entries()) {
			const page=await wizardHarness.context.newPage();let posts=0;
			try {
				await page.route("**/api/local-detection",route=>route.fulfill({json:{system_memory_bytes:8*1024**3,gpus:[]}}));
				await page.route("**/api/model-install",route=>{if(route.request().method()==="POST")posts++;return route.fulfill({json:{catalog:{models:[{id:"fixture",label:"Fixture",min_gib:1,artifact:{bytes:1024}}]},state:{running:false,phase:"failed",error:line}}});});
				await openSetup(page);await page.getByRole("button",{name:"Install",exact:true}).click();
				const error=page.getByRole("alert");await expect(error).toHaveText(line);await expect(page.locator("progress")).toHaveCount(0);
				for(const [width,height] of [[304,254],[1280,860],[1920,1080]]) {await page.setViewportSize({width,height});await error.scrollIntoViewIfNeeded();expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,".setup-main"))).toEqual([]);expect(await error.evaluate(el=>el.scrollWidth<=el.clientWidth&&el.scrollHeight<=el.clientHeight)).toBe(true);await page.screenshot({path:join(captures,`failure-${index}-${width}.png`)});}
				await page.getByRole("button",{name:"Install",exact:true}).click();await expect(error).toHaveText(line);expect(posts).toBe(2);
			} finally {await page.close();}
		}
	});

	for (const outcome of ["cancel", "success", "unverified", "declined", "cancelled", "failed", "restart", "runtime"]) test(`2z4 dependency consent ${outcome}`, async () => {
		const page = await wizardHarness.context.newPage(); let downloads = 0, phase = "dependency_missing";
		let releasePoll; const captureReady = new Promise(done => { releasePoll = done; });
		const missing = "The local model needs the Microsoft Visual C++ runtime, which is not on this PC.";
		const lines = {runtime:"Runtime failed (runtime not loadable). Check model-install.log, then Retry with Install. Runtime exit: 0xC0000135. Missing DLL: absentxx.dll.",unverified:"The download could not be verified as Microsoft's and was not run.", restart:"The Visual C++ runtime is installed. Restart this PC, then press Retry."};
		const failed = "The Visual C++ runtime was not installed. Install it from https://aka.ms/vs/17/release/vc_redist.x64.exe, then press Retry.";
		const captures=join(repo,"logs/evidence/rel-1.62.242/captures");await mkdir(captures,{recursive:true});
		const capture = async name => {
			for(const [width,height] of [[304,254],[1280,860],[1920,1080]]) {
				await page.setViewportSize({width,height});
				const message=page.locator(name==="confirm"?".setup-dependency-confirm":".setup-install-error");
				await message.scrollIntoViewIfNeeded();
				expect(await message.evaluate(el=>el.scrollWidth<=el.clientWidth&&el.scrollHeight<=el.clientHeight)).toBe(true);
				const snapshot=await page.evaluate(collectLayoutSnapshot,".setup-main"), failures=auditLayoutSnapshot(snapshot);
				expect(failures).toEqual([]);
				const capture=join(captures,`${outcome}-${name}-${width}.png`);
				await page.screenshot({path:capture});
				await writeFile(capture+".json",JSON.stringify({page:"setup",state:`${outcome}-${name}`,size:{width,height},capture,failures,snapshot}));
			}
		};
		try {
			await page.route("**/api/local-detection",route=>route.fulfill({json:{system_memory_bytes:8*1024**3,gpus:[]}}));
			await page.route("**/api/model-install",async route=>{const body=route.request().method()==="POST"?route.request().postDataJSON():{};if(body.action==="dependency-confirm")return route.fulfill({json:{confirmation:"fixture-confirm"}});if(body.action==="dependency-install"){expect(body.confirmation).toBe("fixture-confirm");downloads++;phase=outcome==="success"?"dependency_install":outcome==="runtime"?"failed":outcome==="cancelled"?"dependency_declined":"dependency_"+outcome;}if (phase === "dependency_install" && route.request().method() === "GET") await captureReady; const line=phase==="dependency_missing"?missing:phase==="dependency_install"?"Installing the Visual C++ runtime…":lines[outcome]||failed;return route.fulfill({json:{catalog:{models:[{id:"fixture",label:"Fixture",min_gib:1,artifact:{bytes:1024}}]},state:{running:phase==="dependency_install",phase,text:line,error:phase==="dependency_install"?"":line}}});});
			await openSetup(page);await page.getByRole("button",{name:"Install",exact:true}).click();
			await expect(page.getByRole("alert")).toHaveText(missing);await expect(page.getByRole("button",{name:"Install it",exact:true})).toBeVisible();expect(downloads).toBe(0);await capture("missing");
			await page.getByRole("button",{name:"Install it",exact:true}).click();await expect(page.getByText("Download and install it from Microsoft? Windows will ask for permission.",{exact:true})).toBeVisible();await capture("confirm");
			await page.getByRole("button",{name:outcome==="cancel"?"Cancel":"Install",exact:true}).click();
			if(outcome==="cancel"){await expect(page.getByRole("button",{name:"Install it",exact:true})).toBeVisible();expect(downloads).toBe(0);}else{await expect(page.locator(".setup-install-error")).toHaveText(outcome==="success"?"Installing the Visual C++ runtime…":lines[outcome]||failed);expect(downloads).toBe(1);await capture("outcome");}
		} finally {releasePoll(); await page.close();}
	});

	test("2xz CHECK 2 connects, saves the reported window and answers with the assigned model", async () => {
		const model = await standIn({ window: 32768 }); const page = await wizardHarness.context.newPage();
		try {
			await openSetup(page); await connect(page, model.url); await expect(page.getByText("32,768", { exact: true })).toBeVisible();
			await page.getByRole("button", { name: "Next" }).click(); await saveSetupServer(page);
			const state = await wizardHarness.getState();
			const added = state.config.connections.find(item => item.base_url === model.url && item.id !== "ui");
			expect(added?.context?.n_ctx).toBe(32768);
			expect(model.state.requests).toBe(1);
			await page.locator('.model-row[data-id="ui"] .connection-agent-view button').first().click();
			await page.getByRole("button", { name: "Change", exact: true }).click();
			await page.locator('#panel-roles select[data-role="b"]').selectOption(added.id);
			await expect.poll(async () => (await wizardHarness.getState()).config.agents[0].model_assignment.connection_id).toBe(added.id);
			await toggleSettings(page);
			await page.locator("#chat-task").fill("setup wizard answer"); await page.locator("#chat-send").click(); await expect(page.locator("#chat-log")).toContainText("wizard answer");
			expect(model.state.requests).toBeGreaterThan(1);
		} finally { await page.close(); await model.close(); }
	});

	test("2xz CHECK 3 requires a positive suggested context when none is reported", async () => {
		const model = await standIn(); const page = await wizardHarness.context.newPage();
		try {
			await openSetup(page); await connect(page, model.url); const context = page.getByLabel("Context size"); await expect(context).toHaveValue("8192");
			await expect(page.getByRole("button", { name: "Next" })).toBeEnabled();
			await context.fill("0"); await expect(page.getByRole("button", { name: "Next" })).toBeDisabled(); await context.fill(""); await expect(page.getByRole("button", { name: "Next" })).toBeDisabled(); await context.fill("16384"); await expect(page.getByRole("button", { name: "Next" })).toBeEnabled();
		} finally { await page.close(); await model.close(); }
	});

	test("2xz CHECK 4 waits for a model pick when the server lists three", async () => {
		const model = await standIn({ window: 32768, models: ["one", "two", "three"] }); const page = await wizardHarness.context.newPage();
		try {
			await openSetup(page); await connect(page, model.url); const picker = page.getByLabel("Model"); await expect(picker.locator("option")).toHaveText(["", "one", "two", "three"]); await expect(page.getByRole("button", { name: "Next" })).toHaveCount(0); await picker.selectOption("two"); await expect(page.getByRole("button", { name: "Next" })).toBeVisible();
		} finally { await page.close(); await model.close(); }
	});

	for (const scenario of [
		{ name: "closed port", line: "Nothing answered at that address.", setup: async () => { const port = await freePort(); return { url: `http://127.0.0.1:${port}`, repair: async () => standIn({ window: 32768, port }) }; } },
		{ name: "refused key", line: "The server refused the key.", setup: async () => { const server = await standIn({ mode: "key", window: 32768 }); return { url: server.url, key: "wrong", server, repair: async () => { server.state.mode = "ok"; return server; } }; } },
		{ name: "no model", line: "No model is loaded on that server.", setup: async () => { const server = await standIn({ mode: "none" }); return { url: server.url, server, repair: async () => { server.state.mode = "ok"; return server; } }; } },
		{ name: "empty answer", line: "The model did not answer.", setup: async () => { const server = await standIn({ mode: "empty", window: 32768 }); return { url: server.url, server, repair: async () => { server.state.mode = "ok"; return server; } }; } },
	]) test(`2xz CHECK 5 ${scenario.name} shows its fixed line and retries`, async () => {
		test.setTimeout(240_000); const fixture = await scenario.setup(); const page = await wizardHarness.context.newPage(); let repaired;
		try {
			await openSetup(page); await connect(page, fixture.url, { key: fixture.key }); await expect(page.getByText(scenario.line, { exact: true })).toBeVisible(); await expect(page.getByText("details", { exact: true })).toBeVisible(); repaired = await fixture.repair();
			if (repaired.url !== fixture.url) { await page.getByRole("button", { name: "Back" }).click(); await page.getByLabel("Address").fill(repaired.url); await page.getByRole("button", { name: "Connect" }).click(); }
			else if (fixture.key) { await expect(page.getByLabel("API key")).toHaveValue(fixture.key); await page.getByRole("button", { name: "Continue" }).click(); }
			else await page.getByRole("button", { name: "Try again" }).click();
			await expect(page.getByRole("button", { name: "Next" }), "repair did not complete all checks").toBeVisible({ timeout: 90_000 });
		} finally { await page.close(); if (repaired && repaired !== fixture.server) await repaired.close(); await fixture.server?.close(); }
	});

	test("2xz CHECK 6 closes every screen and cancels a download", async () => {
		const model = await standIn({ window: 32768 });
		for (const screen of [1, 2, 3]) {
			const page = await wizardHarness.context.newPage(); await openSetup(page); if (screen > 1) await connect(page, model.url); if (screen > 2) await page.getByRole("button", { name: "Next" }).click(); await page.getByTitle("Close setup").click(); await page.waitForURL(/\/chat\?setup=skip/); await expect(page.locator("#chat-task")).toBeVisible(); await page.goto(`${wizardHarness.base}/chat#settings/models`); await expect(page.getByRole("button", { name: "Add model", exact: true })).toBeVisible(); await page.close();
		}
		const page = await wizardHarness.context.newPage(); let cancelled = false;
		await page.route("**/api/local-detection", (route) => route.fulfill({ json: { system_memory_bytes: 16 * 2 ** 30, gpus: [], accelerators: {} } }));
		await page.route("**/api/model-install", (route) => route.request().method() === "DELETE" ? (cancelled = true, route.fulfill({ json: { running: false, phase: "cancelled" } })) : route.request().method() === "POST" ? route.fulfill({ status: 202, json: { running: true } }) : route.fulfill({ json: { catalog: { models: [{ id: "local", label: "Local", min_gib: 1, artifact: { bytes: 100 } }] }, state: { running: true, total_bytes: 100, downloaded_bytes: 10 } } }));
		await openSetup(page); await page.getByRole("button", { name: "Install" }).click(); await page.getByTitle("Close setup").click(); await page.waitForURL(/\/chat\?setup=skip/); expect(cancelled).toBe(true); await page.close(); await model.close();
	});

	test("2xz CHECK 7 keeps setup to its three screens and Settings keeps advanced controls", async () => {
		const model = await standIn({ window: 32768 }); const page = await wizardHarness.context.newPage();
		try {
			await openSetup(page); await expect(page.locator("body")).not.toContainText(/Skip|Later|Open Chat|Evaluation Harness|separate Windows account/); await connect(page, model.url); await page.getByRole("button", { name: "Next" }).click(); await expect(page.getByRole("heading", { name: "Save model" })).toBeVisible(); await expect(page.locator(".setup-main button.setup-primary")).toHaveText("Save");
			await page.goto(`${wizardHarness.base}/chat#settings/models`); await openModelFixture(page, "ui"); await expect(page.getByRole("button", { name: "Eval", exact: true }).first()).toBeVisible(); await page.locator('.settings-nav [data-id="about"]').click(); await expect(page.locator(".settings-content")).toContainText("Experimental");
		} finally { await page.close(); await model.close(); }
	});

	test("2xz CHECK 8 captures every designed state at three sizes", async () => {
		test.setTimeout(240_000); const captures = join(repo, "logs", "evidence", "rel-1.62.204", "captures"); await mkdir(captures, { recursive: true }); const sizes = [[304, 720], [1280, 860], [1920, 1080]];
		const capture = async (page, state) => { for (const [width, height] of sizes) { await page.setViewportSize({ width, height }); expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".setup-wizard")), `${state} ${width}`).toEqual([]); await page.screenshot({ path: join(captures, `${state}-${width}.png`) }); } };
		const choose = await wizardHarness.context.newPage(); await openSetup(choose); await capture(choose, "choose"); await choose.getByRole("button", { name: /More options/ }).click(); await capture(choose, "more"); await choose.close();
		const installing = await wizardHarness.context.newPage(); await installing.route("**/api/local-detection", (route) => route.fulfill({ json: { system_memory_bytes: 16 * 2 ** 30, gpus: [], accelerators: {} } })); await installing.route("**/api/model-install", (route) => route.request().method() === "POST" ? route.fulfill({ status: 202, json: { running: true } }) : route.fulfill({ json: { catalog: { models: [{ id: "local", label: "Example-9B", min_gib: 1, artifact: { bytes: 6 * 2 ** 30 } }] }, state: { running: true, total_bytes: 6 * 2 ** 30, downloaded_bytes: 3.7 * 2 ** 30 } } })); await openSetup(installing); await installing.getByRole("button", { name: "Install" }).click(); await capture(installing, "installing"); await installing.close();
		const checking = await wizardHarness.context.newPage(); await checking.route("**/api/connections/setup-model/models", () => {}); await openSetup(checking); await checking.getByRole("button", { name: "Connect" }).click(); await capture(checking, "checking"); await checking.close();
		const askServer = await standIn(); const ask = await wizardHarness.context.newPage(); await openSetup(ask); await connect(ask, askServer.url); await expect(ask.getByLabel("Context size")).toBeVisible(); await capture(ask, "context-suggested"); await ask.close(); await askServer.close();
		const bad = await wizardHarness.context.newPage(); await bad.route("**/api/connections/setup-model/models", (route) => route.fulfill({ json: { models: [], message: "fixture has no model" } })); await openSetup(bad); await bad.getByRole("button", { name: "Connect" }).click(); await expect(bad.getByText("No model is loaded on that server.", { exact: true })).toBeVisible(); await capture(bad, "failed"); await bad.close();
		const doneServer = await standIn({ window: 32768 }); const done = await wizardHarness.context.newPage(); await openSetup(done); await connect(done, doneServer.url); await done.getByRole("button", { name: "Next" }).click(); await capture(done, "ready"); await done.close(); await doneServer.close();
	});
});

test.afterAll(async () => {
	test.setTimeout(120_000);
  await harness?.stop();
  if (root) {
		const deadline = Date.now() + 20_000;
		for (;;) {
			try { removeTreeWithinAllowedRoots(root, [tmpdir()], "settings-journey Playwright cleanup"); break; }
			catch (error) { if (error?.code !== "EPERM" || Date.now() >= deadline) throw error; await new Promise((resolve) => setTimeout(resolve, 100)); }
		}
	}
});

test("Settings is a centred bounded window over the drawn chat 2sy", async () => {
	const page = await harness.context.newPage();
	for (const width of [1280, 1920]) {
		await page.setViewportSize({ width, height: 900 }); await page.goto(`${harness.base}/chat`); await toggleSettings(page);
		await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
		const box = await page.evaluate(() => { const panel = document.querySelector("#settings-page").getBoundingClientRect(), strip = document.querySelector("#app-shell").getBoundingClientRect(); return { width: panel.width, height: panel.height, dx: Math.abs(panel.left + panel.width / 2 - innerWidth / 2), dy: Math.abs(panel.top + panel.height / 2 - (strip.bottom + (innerHeight - strip.bottom) / 2)), chat: document.querySelector("#chat-log").checkVisibility(), list: document.querySelector(".chat-list-panel").checkVisibility(), backdrop: document.querySelector("#settings-backdrop")?.checkVisibility() || false }; });
		expect(box).toMatchObject({ width: width * .8, height: 720, chat: true, list: true, backdrop: true }); expect(box.dx).toBeLessThanOrEqual(1); expect(box.dy).toBeLessThanOrEqual(16);
		await page.screenshot({ path: join(repo, "test-results", `2sy-settings-${width}.png`), fullPage: true }); await page.getByTitle("Close").click();
		await expect(page.locator("#settings-page")).toBeHidden();
	}
	await page.close();
});

test("Settings fills narrow windows and its X closes to prior focus 2sy", async () => {
	const page = await harness.context.newPage(); await page.goto(`${harness.base}/chat`);
	for (const width of [304, 600]) for (const size of [9, 12, 32]) {
		await page.setViewportSize({ width, height: 700 }); await page.getByRole("button", {name:"File",exact:true}).focus(); await page.evaluate((value) => document.documentElement.style.setProperty("--chat-size", `${value}px`), size); await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open")));
		await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
		const geometry = await page.locator("#settings-page").evaluate((panel) => { const box = panel.getBoundingClientRect(), strip = document.querySelector("#app-shell").getBoundingClientRect(), close = panel.querySelector('[data-action="close"]').getBoundingClientRect(), head = panel.querySelector(".settings-head").getBoundingClientRect(), content = panel.querySelector(".settings-content").getBoundingClientRect(), group = panel.querySelector(".settings-group").getBoundingClientRect(); return { left: box.left, right: innerWidth - box.right, top: box.top - strip.bottom, bottom: innerHeight - box.bottom, contentLeft: content.left - box.left, contentRight: box.right - content.right, groupLeft: group.left - box.left, groupRight: box.right - group.right, overflow: document.documentElement.scrollWidth - innerWidth, closeWhole: close.left >= head.left && close.right <= head.right && close.top >= head.top && close.bottom <= head.bottom }; });
		expect({ ...geometry, groupRight: undefined }).toEqual({ left: 0, right: 0, top: 0, bottom: 0, contentLeft: 1, contentRight: 1, groupLeft: 13, groupRight: undefined, overflow: 0, closeWhole: true }); expect(geometry.groupRight).toBeGreaterThanOrEqual(13); await page.screenshot({ path: join(repo, "test-results", `2sy-settings-${width}-${size}px.png`), fullPage: true }); await page.getByTitle("Close").press("Enter"); await expect(page.getByRole("button", {name:"File",exact:true})).toBeFocused();
	}
	await page.close();
});

test("only the dimmed chat closes Settings; the strip does not 2sy", async () => {
	const page = await harness.context.newPage(); await page.goto(`${harness.base}/chat`); await toggleSettings(page); await expect(page.locator(".shell-settings")).toHaveCount(0);
	const strip = await page.locator("#app-shell").boundingBox(); await page.mouse.click(strip.x + 200, strip.y + 12); await page.mouse.dblclick(strip.x + 220, strip.y + 12); await page.mouse.move(strip.x + 250, strip.y + 12); await page.mouse.down(); await page.mouse.move(strip.x + 300, strip.y + 12); await page.mouse.up(); await expect(page.locator("#settings-page")).toBeVisible();
	await page.locator("#settings-backdrop").click({ position: { x: 4, y: 4 } }); await expect(page.locator("#settings-page")).toBeHidden(); await page.close();
});

test("Appearance and Permissions keep profile reading and approval after the split 2sb 30v", async () => {
	test.setTimeout(120_000);
	const page = await harness.context.newPage();
	await page.goto(`${harness.base}/chat`);
	await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "appearance" } })));
	const initial = await (await page.request.get(`${harness.base}/api/state`)).json();
	if ((initial.profiles?.names || []).length <= 1) for (const section of ["appearance", "agents", "notifications", "models", "advanced"]) {
		await page.locator(`.settings-nav [data-id="${section}"]`).click();
		await expect(page.locator("[data-profile-select]")).toHaveCount(0);
	}
	await page.getByTitle("Close").click();

	const original = initial.profiles?.active || "Default";
	const second = "Second fixture";
	const mutationHeaders = { "X-AgentB-Mutation-Token": await page.locator('meta[name="agentb-mutation-token"]').getAttribute("content") };
	if (!(initial.profiles?.names || []).includes(second)) {
		const created = await page.request.post(`${harness.base}/api/profiles`, { headers: mutationHeaders, data: { action: "create", name: second } });
		expect(created.ok(), `${created.status()} ${await created.text()}`).toBe(true);
	}
	await page.reload();
	await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "appearance" } })));
	for (const section of ["appearance", "agents", "notifications", "models", "advanced"]) {
		await page.locator(`.settings-nav [data-id="${section}"]`).click();
		await expect(page.locator("[data-profile-select]")).toHaveCount(1);
	}
	await page.locator('.settings-nav [data-id="appearance"]').click();
	await expect(page.locator("[data-profile-select]")).toHaveValue(original);
	await expect(page.locator('.settings-nav [data-id="plan"]')).toHaveCount(0);
	const text = (await page.locator(".settings-content").innerText()).toLowerCase();
	for (const absent of ["root path", "tabs", "repeat limit", "queue depth", "reflection floor", "max concurrent", "cycle window"]) expect(text).not.toContain(absent);
	expect(await page.locator(".settings-subhead").allTextContents()).toEqual(["Chat text", "Window"]);
	await expect(page.locator(".settings-subhead-note")).toHaveCount(0);
	const size = page.locator('[data-path="chat.text_size"]');
	for (const invalid of ["8", "33"]) {
		await size.fill(invalid); await size.press("Tab");
		await expect(page.locator(".field-error")).toContainText("9 to 32");
	}
	// Hold the first save response while the page receives a later config event.
	const sizeSaved = Promise.withResolvers();
	const releaseSizeReply = Promise.withResolvers();
	const holdSizeReply = async (route) => {
		const request = route.request();
		if (request.method() !== "POST" || request.postDataJSON().chat?.text_size !== 16) return route.continue();
		const response = await route.fetch();
		sizeSaved.resolve();
		await releaseSizeReply.promise;
		await route.fulfill({ response });
	};
	await page.route("**/api/config", holdSizeReply);
	await size.fill("16"); await size.press("Tab");
	try {
		await sizeSaved.promise;
		await expect.poll(async () => (await (await page.request.get(`${harness.base}/api/state`)).json()).config.chat.text_size).toBe(16);

		const configured = { run: { cycle_window: 7, queue_depth: 3, max_concurrent: 2 }, chat: { hidden_surfaces: ["plan"], typeface: "Absent Font Fixture" } };
		const patched = await page.request.post(`${harness.base}/api/config`, { headers: mutationHeaders, data: configured });
		expect(patched.ok()).toBe(true);
		await expect(page.locator('[data-menu-path="chat.typeface"]')).toContainText("Absent Font Fixture · missing");
	} finally {
		releaseSizeReply.resolve();
	}
	await expect(size.locator("xpath=following-sibling::*[contains(@class,'setting-applied')]")).toBeVisible();
	await page.unroute("**/api/config", holdSizeReply);
	await expect(page.locator('[data-menu-path="chat.typeface"]')).toContainText("Absent Font Fixture · missing");
	const evidence = join(repo, "logs", "evidence", "rel-1.62.33"); await mkdir(evidence, { recursive: true });
	const stabilizeMenu = async (path) => page.waitForFunction((menuPath) => {
		const anchor = document.querySelector(`[data-menu-path="${menuPath}"]`), menu = anchor.nextElementSibling, key = `__stable_${menuPath}`;
		if (menu.hidden) { menu.hidden = false; anchor.setAttribute("aria-expanded", "true"); window[key] = null; return false; }
		if (window[key]?.menu !== menu) { window[key] = { menu, at: performance.now() }; return false; }
		return performance.now() - window[key].at >= 250;
	}, path);
	await expect.poll(async () => page.locator('.font-menu .setting-menu [role="option"]').count()).toBeGreaterThan(100);
	await stabilizeMenu("chat.typeface");
	const faceWidths = await page.locator('.font-menu .setting-menu').evaluate((menu) => {
		const width = (node) => { const range = document.createRange(); range.selectNodeContents(node); return range.getBoundingClientRect().width; };
		const probe = (text, family, source) => { const node = document.createElement("span"); node.textContent = text; node.style.cssText = `position:fixed;visibility:hidden;white-space:pre;font:${getComputedStyle(source).font};font-family:${family}`; document.body.append(node); const value = width(node); node.remove(); return value; };
		const rows = [...menu.querySelectorAll('[role="option"]')].map((button) => {
			const label = button.querySelector("strong"), name = label.textContent;
			return { name, drawn: width(label), own: probe(name, `"${name.replaceAll('"', '')}",sans-serif`, label), base: probe(name, '"IBM Plex Sans",sans-serif', label) };
		}).filter((row) => !["Absent Font Fixture", "IBM Plex Sans", "Atkinson Hyperlegible", "OpenDyslexic"].includes(row.name) && Math.abs(row.own - row.base) > 1);
		const required = ["Arial Narrow", "Arial Black"].map((name) => rows.find((row) => row.name === name));
		return [...required, ...rows.filter((row) => !["Arial Narrow", "Arial Black"].includes(row.name))].filter(Boolean).slice(0, 10);
	});
	console.log("R1 face widths", JSON.stringify(faceWidths));
	expect(faceWidths.map(({ name }) => name)).toEqual(expect.arrayContaining(["Arial Narrow", "Arial Black"]));
	expect(faceWidths).toHaveLength(10);
	for (const row of faceWidths) { expect(Math.abs(row.drawn - row.base), `${row.name} is visibly not the default face`).toBeGreaterThan(1); expect(row.drawn, `${row.name} uses its own drawn width`).toBeCloseTo(row.own, 0); }
	await page.waitForFunction(() => {
		const anchor = document.querySelector('[data-menu-path="chat.typeface"]'), menu = anchor.nextElementSibling;
		if (!menu.hidden) { menu.hidden = true; anchor.removeAttribute("aria-expanded"); window.__fontMenuClosed = null; return false; }
		if (window.__fontMenuClosed?.menu !== menu) { window.__fontMenuClosed = { menu, at: performance.now() }; return false; }
		return performance.now() - window.__fontMenuClosed.at >= 250;
	});
	await stabilizeMenu("chat.text_color");
	await expect(page.locator('.colour-menu:has([data-menu-path="chat.text_color"]) .setting-menu')).toBeVisible();
	const expectedColours = [[232,238,244],[255,255,255],[255,107,107],[255,159,67],[255,209,102],[60,240,138],[77,223,247],[108,168,255],[199,146,234],[255,133,194]];
	const colourRows = page.locator('.colour-menu:has([data-menu-path="chat.text_color"]) .setting-menu [role="option"] strong');
	await expect(colourRows).toHaveCount(10);
	expect(await colourRows.evaluateAll((nodes) => nodes.map((node) => getComputedStyle(node).color))).toEqual(expectedColours.map((colour) => `rgb(${colour.join(", ")})`));
	await page.evaluate(() => { const anchor = document.querySelector('[data-menu-path="chat.text_color"]'); anchor.nextElementSibling.hidden = true; anchor.removeAttribute("aria-expanded"); });
	for (const viewport of [{ name: "small", width: 304, height: 254 }, { name: "medium", width: 1280, height: 860 }, { name: "large", width: 1920, height: 1080 }]) for (const pixels of [9, 32]) {
		await page.setViewportSize(viewport); await page.locator('[data-path="chat.text_size"]').fill(String(pixels)); await page.locator('[data-path="chat.text_size"]').evaluate((node) => node.blur());
		await expect.poll(async () => (await (await page.request.get(`${harness.base}/api/state`)).json()).config.chat.text_size).toBe(pixels);
		await expect(page.locator('[data-path="chat.text_size"]')).toHaveValue(String(pixels));
		await expect.poll(async () => page.locator('.settings-nav button').first().evaluate((node) => getComputedStyle(node).fontSize)).toBe("12px");
		for (const path of ["chat.typeface", "chat.text_color"]) {
			const picture = join(evidence, `2sb-${viewport.name}-${pixels}px-${path.split(".")[1]}.png`);
			await expect(async () => {
				await page.evaluate((menuPath) => { const anchor = document.querySelector(`[data-menu-path="${menuPath}"]`); anchor.scrollIntoView({ block: "nearest" }); anchor.nextElementSibling.hidden = false; anchor.setAttribute("aria-expanded", "true"); }, path);
				await page.locator(`[data-menu-path="${path}"] + .setting-menu`).screenshot({ path: picture });
			}).toPass();
			await page.evaluate((menuPath) => { const anchor = document.querySelector(`[data-menu-path="${menuPath}"]`); anchor.nextElementSibling.hidden = true; anchor.removeAttribute("aria-expanded"); }, path);
		}
	}
	await page.setViewportSize({ width: 1280, height: 860 });
	await page.locator('.settings-nav [data-id="permissions"]').click();
	await page.locator('[data-menu-path="approval.mode"]').click();
	await expect(page.locator('.approval-menu .setting-menu [role="option"]')).toHaveCount(3);
	await expect(page.locator('.approval-menu .setting-menu [role="option"] span')).toHaveCount(3);
	await page.locator('[data-menu-path="approval.mode"]').click();
	for (const mode of ["mutating", "all", "boundary-only"]) {
		await page.locator('[data-menu-path="approval.mode"]').click();
		await page.locator(`button[data-action="config-choice"][data-path="approval.mode"][data-value="${mode}"]`).click();
		await expect.poll(async () => (await (await page.request.get(`${harness.base}/api/state`)).json()).config.approval.mode).toBe(mode);
	}
	await page.locator('.settings-nav [data-id="appearance"]').click();
	await page.locator('[data-menu-path="chat.text_color"]').click();
	await page.locator('button[data-action="config-choice"][data-path="chat.text_color"][data-value="pink"]').click();
	await expect.poll(async () => (await (await page.request.get(`${harness.base}/api/state`)).json()).config.chat.text_color).toBe("pink");
	const preserved = (await (await page.request.get(`${harness.base}/api/state`)).json()).config;
	expect({ cycle: preserved.run.cycle_window, queue: preserved.run.queue_depth, concurrent: preserved.run.max_concurrent }).toEqual({ cycle: 7, queue: 3, concurrent: 2 });
	await expect(page.locator('.settings-nav [data-id="plan"]')).toHaveCount(0);

	await page.locator("[data-profile-select]").selectOption(second);
	await expect.poll(async () => (await (await page.request.get(`${harness.base}/api/state`)).json()).profiles.active).toBe(second);
	await expect(page.locator("[data-profile-select]")).toHaveValue(second);
	await page.locator("[data-profile-select]").selectOption(original);
	await expect.poll(async () => (await (await page.request.get(`${harness.base}/api/state`)).json()).profiles.active).toBe(original);
	let refusedSwitch;
	await page.route("**/api/profiles", async (route) => {
		refusedSwitch = route.request().postDataJSON();
		await route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "stop the run first", field: "profiles" }) });
	});
	await page.locator("[data-profile-select]").selectOption(second);
	await expect(page.locator(".settings-group-error")).toContainText(/stop the run first/i);
	await expect(page.locator("[data-profile-select]")).toHaveValue(original);
	expect(refusedSwitch).toEqual({ action: "switch", name: second });
	await page.getByTitle("Close").click();
	await page.close();
});

test("Settings traps focus and blocks keys from the chat behind it 2sy", async () => {
	const page = await harness.context.newPage(); await page.goto(`${harness.base}/chat`); await page.locator("#chat-task").fill("held"); await toggleSettings(page);
	const controls = page.locator('#settings-page button:not([disabled]),#settings-page input:not([disabled]),#settings-page textarea:not([disabled]),#settings-page select:not([disabled]),#settings-page [tabindex="0"]'); const count = await controls.count(); await controls.nth(count - 1).focus(); await page.keyboard.press("Tab"); await expect(controls.first()).toBeFocused(); await page.keyboard.type("x"); await expect(page.locator("#chat-task")).toHaveValue("held"); await page.close();
});

test("a live run keeps drawing beneath Settings 2sy", async () => {
	// The full loaded run has taken 59 s to deliver a 20 s controlled stream;
	// this 1.6 s stream still has to finish, but the suite's 30 s cap is not it.
	test.setTimeout(120_000);
	const page = await harness.context.newPage(); await page.goto(`${harness.base}/chat`); const original = await page.locator(".chat-list-row.selected").getAttribute("data-session"); await page.locator(".chat-list-new").click(); await expect(page.locator(".chat-list-row.selected")).not.toHaveAttribute("data-session", original); const streamed = await page.locator(".chat-list-row.selected").getAttribute("data-session"); await page.locator("#chat-task").fill("stream behind Settings"); await page.locator("#chat-send").click();
	await expect(page.locator("#chat-log")).toContainText("ui harness "); await toggleSettings(page); await expect(page.locator(".chat-list-name.working")).toBeVisible();
	const before = (await page.locator("#chat-log").innerText()).length; await page.screenshot({ path: join(repo, "test-results", "2sy-settings-streaming.png"), fullPage: true });
	await expect(page.locator("#chat-log")).toContainText("ui harness reply"); await expect.poll(async () => (await page.locator("#chat-log").innerText()).length).toBeGreaterThan(before); await expect(page.locator(".chat-list-name.working")).toHaveCount(0); await page.getByTitle("Close").click(); await page.locator(`.chat-list-row[data-session="${original}"] .chat-list-name`).click(); const streamRow = page.locator(`.chat-list-row[data-session="${streamed}"]`); await streamRow.hover(); await streamRow.locator(".chat-list-more").click(); await streamRow.locator(".chat-list-row-menu").getByRole("button", { name: "Delete", exact: true }).click(); await streamRow.locator(".chat-list-delete-confirm").getByRole("button", { name: "Delete", exact: true }).click(); await expect(streamRow).toHaveCount(0); await page.close();
});

test("39j Detect lists models and Test selects a model when blank", async () => {
  const page = await harness.context.newPage();
  try {
    await page.goto(harness.base + "/chat#settings/models");
    await page.getByRole("button", {name:"Add server",exact:true}).click();
    const form = page.locator(".add-model-editor");
    await form.getByLabel("Address").fill("http://127.0.0.1:"+harness.modelPort);
    await form.getByLabel("API key").fill("fixture-key");
    await form.getByRole("button", {name:"Detect"}).click();
    const dropdown = form.locator('select[data-new-field="model"]');
    await expect(dropdown).toHaveValue("journey-model");
    await expect(dropdown.locator('option[value="second-model"]')).toHaveCount(1);
    await inspect38n(page, "detect-model", ".settings-content", "[data-new-model-choice]");
    await dropdown.selectOption("");
    await expect(form.locator('input[data-new-field="model"]')).toHaveValue("");
    await form.getByRole("button", {name:"Test",exact:true}).click();
    await expect(form.locator("[data-new-status]")).toHaveText("answered");
    await expect(dropdown).toHaveValue("journey-model");
  } finally { await page.close(); }
});

test("391 save a typed model without Test, a listed model, and an offline server",async()=>{
  test.setTimeout(90000);
  const f=await start({exe:join(root,"Agent_b.exe"),appRoot:repo,data:join(root,"settings-add"),modelIDs:["ui-harness","listed-model"]});
  try{
    const page=await f.context.newPage(), visits=[];
    page.on("request",r=>{if(/\/setup\?|\/setup$|\/probe$/.test(r.url())) visits.push(r.url())});
    await page.goto(f.base+"/chat#settings/models");
    await page.getByText("Add server",{exact:true}).click();
    const form=page.locator(".add-model-editor");
    await form.getByLabel("Address").fill("http://127.0.0.1:"+f.modelPort);
    await form.getByLabel("API key").fill("fixture-key");
    await form.getByLabel("Model",{exact:true}).fill("not-listed");
    await form.getByText("Sampling",{exact:true}).click();
    await form.getByLabel("top p").fill("0.9");
    await expect(page.locator('#suggested-models option[value="listed-model"]')).toHaveCount(1);
    for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
      await page.setViewportSize({width,height});
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,".settings-content"))).toEqual([]);
      if(process.env.PROOF)await page.screenshot({path:join(process.env.PROOF,"form-"+width+".png")});
    }
    await saveSetupServer(page);
    const saved=(await f.getState()).config.connections.find(c=>c.model==="not-listed");
    expect(saved.sampling.thinking.top_p).toBe(0.9);
    expect(visits).toEqual([]);
    await page.locator('[data-server-id="'+saved.id+'"]').click();
    await expect(page.locator('#suggested-models option[value="listed-model"]')).toHaveCount(1);
    await form.getByLabel("Model",{exact:true}).fill("listed-model");
    await saveSetupServer(page);
    const state=await f.getState(), added=state.config.connections.find(c=>c.model==="listed-model");
    expect(added.base_url).toBe(saved.base_url);
    expect(visits).toEqual([]);
    await enterSetupServer(page,{address:"http://127.0.0.1:"+await freePort(),model:"offline",name:"offline"});
    await saveSetupServer(page);
    await expect(page.locator(".model-row").filter({hasText:"offline"}).locator(".connection-refusal")).toContainText("Query models failed",{timeout:15000});
    await page.evaluate(async id=>{
      const {api}=await import("/static/js/bus.js");
      const {config}=await api("/api/state",undefined,"GET");
      const agent=config.agents[0];
      await api("/api/agents/"+encodeURIComponent((await import("/static/js/panel-lifetime.js")).agentKey(agent))+"/connection",{action:"set",role:"b",connection_id:id});
    },added.id);
    await toggleSettings(page);
    await page.locator("#chat-task").fill("first setup message");
    await page.locator("#chat-send").click();
    await expect(page.locator("#chat-log")).toContainText("ui harness reply");
    expect(f.modelRequests.some(m=>m.model==="listed-model" && m.stream)).toBe(true);
  }finally{await f.stop()}
});

test("Add model stays in Settings and Cancel returns to the list 391",async()=>{
  const page=await harness.context.newPage();
  await page.goto(harness.base+"/chat#settings/models");
  await page.getByRole("button",{name:"Add model",exact:true}).click();
  await expect(page.locator(".add-model-editor")).toBeVisible();
  expect(new URL(page.url()).pathname).toBe("/chat");
  await expect(page).toHaveURL(/#settings\/models$/);
  await page.locator('[data-action="new-model-cancel"]').click();
  await expect(page.getByRole("button",{name:"Add model",exact:true})).toBeVisible();
  await page.close();
});

test("the settings journey: type a host, pick a model, Test, save, chat, delete, remove", async () => {
  // Under eight CPU burners the label node was detached 553 times by its own
  // redraw until this journey's 180 s bound fired. The atomic input below
  // exercises that redraw once instead of waiting longer for a stale node.
  test.setTimeout(180000);
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`);
  await expect(page.locator("#chat-task")).toBeVisible();

  // 1. Open Settings and its Connections section, on screen.
  await toggleSettings(page);
  await expect(page.locator("#settings-page")).toBeVisible();
  await page.locator('.settings-nav [data-id="models"]').click();
  const rowsBefore = await page.locator(".model-row").count();

  await enterSetupServer(page, { address: `http://127.0.0.1:${harness.modelPort}`, model: "second-model", name: "second-model" });
  await checkSetupServer(page);
  expect((await harness.getState()).config.connections).toHaveLength(rowsBefore);
  await saveSetupServer(page);
  await expect(page.locator(".model-row")).toHaveCount(rowsBefore + 1);
  const id = (await harness.getState()).config.connections.find(connection => connection.label === "second-model").id;
  await openModelFixture(page, id);
  await expect(page.locator(`[data-path="connections.${id}.label"]`)).toHaveValue("second-model");
  await page.locator(`.connection-editor [data-action="probe"][data-id="${id}"]`).click();
  await expect(page.locator(".connection-editor .discovery-note")).toContainText("Test passed in", { timeout: 60000 });
  await openServerFixture(page, id);
  const serverEditor = page.locator(".server-editor").last();

  // 6. THE STORED-KEY FIELD ROUND TRIP. What is typed is never read back: the field
  // returns saying a key is stored, and the key itself is not in it.
  const key = serverEditor.locator('[data-server-field="api_key"]');
  await expect(key).toHaveAttribute("type", "password");
  await key.fill("journey-secret-value");
  await serverEditor.locator('[data-action="edit-server-save"]').click();
  await expect(page.locator('[data-action="save-connection"]')).toHaveCount(0);
  await page.locator('.settings-nav [data-id="about"]').click();
  await page.locator('.settings-nav [data-id="models"]').click();
  await openServerFixture(page, id);
  const reopened = page.locator('[data-server-field="api_key"]').last();
  await expect(reopened).toBeVisible();
  await expect(reopened).toHaveValue("");
  await expect(reopened).toHaveAttribute("placeholder", "stored");

  // 7. This tested connection stays unused until an agent selects it.
  await expect(page.locator(".server-card").first()).toBeVisible();
  await expect(page.locator(`.model-row[data-id="${id}"]`).getByText("Unused", { exact: true })).toBeVisible();
  await toggleSettings(page);
  await expect(page.locator("#settings-page")).toBeHidden();
  await expect(page.locator(".shell-chat-title")).toHaveText("UI harness");

  // 8. Send one message and see the answer on screen, from the controlled server.
  await page.locator("#chat-task").fill("journey: say something");
  await page.locator("#chat-send").click();
  await expect(page.locator("#chat-log")).toContainText("ui harness reply", { timeout: 60000 });
  await expect(page.locator(".chat-list-name.working")).toHaveCount(0);

  // 2ry W0: replay the reported sequence in the disposable harness before the
  // held-response case below: switch, answer, Settings > Chats, choose a face.
  await toggleSettings(page);
  await page.locator('.settings-nav [data-id="appearance"]').click();
  await page.locator('[data-menu-path="chat.typeface"]').click();
  await page.locator('button[data-action="config-choice"][data-path="chat.typeface"][data-value="Arial"]').click();
  await expect.poll(async () => (await (await page.request.get(`${harness.base}/api/state`)).json()).config.chat.typeface).toBe("Arial");
  await expect(page.locator("[data-save-status]")).not.toContainText("Saving changes");
  await toggleSettings(page);

  // 9. Delete the chat through its four-entry row menu.
  const selected = page.locator(".chat-list-row.selected");
  const session = await selected.getAttribute("data-session");
  await selected.hover();
  await selected.locator(".chat-list-more").click();
  await selected.locator(".chat-list-row-menu").getByRole("button", { name: "Delete", exact: true }).click();
  await page.getByRole("dialog",{name:"Delete this chat permanently?"}).getByRole("button", { name: "Delete", exact: true }).click();
  await expect(page.locator(`.chat-list-row[data-session="${session}"]`)).toHaveCount(0);

  // 10. Remove the connection, through the anchored confirmation (item 2l4), and
  // watch the row go.
  await toggleSettings(page);
  await page.locator('.settings-nav [data-id="models"]').click();
  const model = page.locator(`.model-row[data-id="${id}"]`);
  await model.locator('[data-action="setting-menu-toggle"]').click();
  await model.locator('[data-action="remove-connection"]').click();
  const popover = page.locator(".confirm-popover");
  await expect(popover).toBeVisible();
  await popover.locator('[data-action="confirm-proceed"]').click();

  await expect(page.locator(`.connection-row[data-id="${id}"] .connection-summary`)).toHaveCount(0);
  await expect(page.locator(".model-row")).toHaveCount(rowsBefore);
});

test("Entra credentials show account controls and blank tenant overrides", async () => {
	const page = await harness.context.newPage();
	await page.route("**/api/credentials", async (route) => route.fulfill({
		status: 200,
		contentType: "application/json",
		body: JSON.stringify({ credentials: [{ name: "work-api", kind: "entra", origin: "https://api.example.test", stored_at: "2026-09-29T00:00:00Z", account: "someone@example.org", sign_in_needed: false }] }),
	}));
	await page.goto(`${harness.base}/chat`);
	await toggleSettings(page);
	await page.locator('.settings-nav [data-id="credentials"]').click();
	await expect(page.getByText("Signed in", { exact: true })).toHaveAttribute("title", "someone@example.org");
	await expect(page.locator('[data-action="credential-sign-in"][data-id="work-api"]')).toHaveText("Switch account");
	await expect(page.locator('[data-action="credential-device-code"][data-id="work-api"]')).toBeVisible();
	await expect(page.locator('[data-action="credential-sign-out"][data-id="work-api"]')).toBeVisible();
	await page.locator('[data-action="credential-open-add"]').click();
	await page.locator("#credential-kind").selectOption("sign-in");
	await expect(page.locator("#credential-entra-name")).toHaveValue("microsoft");
	await expect(page.locator("#credential-entra-origin")).toHaveValue("https://graph.microsoft.com");
	await page.locator('[data-settings-advanced="credential"] summary').click();
	for (const selector of ["#credential-tenant", "#credential-client-id", "#credential-scopes"]) {
		await expect(page.locator(selector)).toHaveValue("");
	}
	const evidence = join(repo, "candidate", "rel-1.44.0-w7-entra", "settings-credentials.png");
	await mkdir(join(repo, "candidate", "rel-1.44.0-w7-entra"), { recursive: true });
	await page.screenshot({ path: evidence, fullPage: true });
	await page.close();
});

test("Google credentials expose browser sign-in without device code 2xh", async () => {
	const page = await harness.context.newPage();
	await page.route("**/api/credentials", async (route) => route.fulfill({
		status: 200, contentType: "application/json",
		body: JSON.stringify({ credentials: [{ name: "google-mail", kind: "google", origin: "https://gmail.googleapis.com:443", stored_at: "2026-11-02T00:00:00Z", account: "someone@example.org", sign_in_needed: false }] }),
	}));
	await page.goto(`${harness.base}/chat`);
	await toggleSettings(page); await page.locator('.settings-nav [data-id="credentials"]').click();
	await expect(page.getByText("Signed in", { exact: true })).toHaveAttribute("title", "someone@example.org");
	await expect(page.locator('[data-action="credential-sign-in"][data-id="google-mail"]')).toHaveText("Switch account");
	await expect(page.locator('[data-action="credential-device-code"][data-id="google-mail"]')).toHaveCount(0);
	await page.locator('[data-action="credential-open-add"]').click();
	await page.locator("#credential-kind").selectOption("sign-in");
	await page.locator("#credential-provider").selectOption("google");
	for (const selector of ["#credential-google-name", "#credential-google-origin", "#credential-google-client-id", "#credential-google-client-secret", "#credential-google-scopes"]) await expect(page.locator(selector)).toBeVisible();
	const evidence = join(repo, "logs", "evidence", "rel-1.62.191", "captures"); await mkdir(evidence, { recursive: true });
	for (const width of [1024, 1440]) {
		await page.setViewportSize({ width, height: 900 });
		await page.locator("#credential-google-scopes").scrollIntoViewIfNeeded();
		expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
		await page.screenshot({ path: join(evidence, `google-credentials-${width}.png`), fullPage: true });
	}
	await page.close();
});

test("adding an already covered directory says which parent allows it 2vj", async () => {
	const page = await harness.context.newPage();
	await page.goto(`${harness.base}/chat`);
	const token = await page.locator('meta[name="agentb-mutation-token"]').getAttribute("content");
	const parent = "C:\\fixture\\parent";
	const long = "C:\\fixture\\a-very-long-directory-name-that-must-end-in-an-ellipsis-at-the-cell-edge";
	const seeded = await page.request.post(`${harness.base}/api/config`, { headers: { "X-AgentB-Mutation-Token": token }, data: { shell: { trusted_folders: [{ path: parent, source: "settings" }, { path: long, source: "settings" }, { path: "not-a-path", source: "settings" }] } } });
	expect(seeded.ok(), await seeded.text()).toBe(true);
	await toggleSettings(page); await page.locator('.settings-nav [data-id="permissions"]').click();
	const evidence = join(repo, "logs", "evidence", "rel-1.62.127", "captures"); await mkdir(evidence, { recursive: true });
	for (const width of [1280, 1024]) {
		await page.setViewportSize({ width, height: 860 });
		expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
		const style = await page.locator(".allowed-directory-path").nth(1).evaluate((node) => { const css = getComputedStyle(node); return { ellipsis: css.textOverflow, clipped: node.scrollWidth > node.clientWidth, title: node.title, background: css.backgroundColor }; });
		expect(style).toEqual({ ellipsis: "ellipsis", clipped: true, title: long, background: "rgba(0, 0, 0, 0)" });
		await page.screenshot({ path: join(evidence, `after-${width}.png`), fullPage: true });
		await page.locator(".allowed-directory-path").evaluateAll((nodes) => nodes.forEach((node) => { const input = document.createElement("input"); input.value = node.textContent; input.id = node.id; node.replaceWith(input); }));
		await page.screenshot({ path: join(evidence, `before-${width}.png`), fullPage: true });
		await page.locator('[id^="trusted-folder-"]:not(#trusted-folder-new)').evaluateAll((nodes) => nodes.forEach((node) => { const span = document.createElement("span"); span.textContent = node.value; span.id = node.id; span.className = "allowed-directory-path"; span.contentEditable = "plaintext-only"; span.setAttribute("role", "textbox"); span.setAttribute("aria-label", "Allowed directory"); span.title = node.value; node.replaceWith(span); }));
	}
	await page.locator('[data-action="trusted-folder-add"]').click(); await page.locator("#trusted-folder-path").fill(`${parent}\\child`); await page.locator('[data-action="trusted-folder-save"]').click();
	await expect(page.locator(".settings-feedback", { hasText: `already allowed by ${parent}` })).toBeVisible();
	await expect(page.locator(".allowed-directory-path")).toHaveCount(3);
	await page.close();
});

test("Phone shows all four wire states and follows presence without a reload", async () => {
	const page = await harness.context.newPage();
	let status = { state: "not paired" };
	await page.route("**/api/broker/status", async (route) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(status) }));
	const evidence = join(repo, "candidate", "rel-1.45.0-w1-phone");
	await mkdir(evidence, { recursive: true });
	await page.goto(`${harness.base}/chat`);
	await toggleSettings(page);
	await page.locator('.settings-nav [data-id="devices"]').click();

	const cases = [[{ state: "not paired" }, "NOT PAIRED", "not-paired.png"], [{ state: "broker unreachable", paired_device: "phone", next_attempt_at: "2026-09-29T22:30:00Z", ended_reason: "network: dial refused" }, "PAIRED — BROKER UNREACHABLE", "broker-unreachable.png"], [{ state: "holding", paired_device: "phone" }, "PAIRED — HOLDING, PHONE NOT CONNECTED", "holding.png"], [{ state: "phone connected", paired_device: "phone", last_message_at: "2026-09-29T22:31:00Z" }, "PAIRED — PHONE CONNECTED", "phone-connected.png"]];
	for (const [next, label, file] of cases) {
		status = next;
		const renderedState = page.locator(".account-status").filter({ hasText: label }).first();
		await expect(renderedState).toBeVisible({ timeout: 5000 });
		await page.screenshot({ path: join(evidence, file), fullPage: true });
	}
	await expect(page.locator(".account-status").filter({ hasText: "last phone message 2026-09-29T22:31:00Z" }).first()).toBeVisible();
	let revocations = 0;
	await page.route("**/api/broker", route => {
		expect(route.request().postDataJSON()).toEqual({ action: "revoke" });
		revocations++;
		status = { state: "not paired" };
		return route.fulfill({ json: {} });
	});
	const unpair = page.getByRole("button", { name: "Unpair", exact: true });
	const confirmation = page.locator(".confirm-popover");
	await unpair.click();
	await expect(confirmation).toHaveCount(1);
	await confirmation.getByRole("button", { name: "Cancel", exact: true }).click();
	expect(revocations).toBe(0);
	await unpair.click();
	await confirmation.getByRole("button", { name: "Unpair", exact: true }).click();
	await expect(unpair).toHaveCount(0);
	expect(revocations).toBe(1);
	await page.close();
});

test("the ready screen telemetry switch is shared with About and persists both choices", async () => {
	test.setTimeout(120_000);
	const evidence = join(repo, "candidate", "rel-1.45.0-w2-telemetry");
	await mkdir(evidence, { recursive: true });
	const page = await harness.context.newPage();
	for (const enabled of [false, true]) {
		await page.goto(`${harness.base}/setup`);
		await page.getByRole("button", { name: /More options/ }).click(); await page.getByLabel("Address").fill(`http://127.0.0.1:${harness.modelPort}`); await page.getByLabel("Model").fill("journey-model"); await page.getByRole("button", { name: "Connect" }).click(); await page.getByRole("button", { name: "Next" }).click();
		await expect(page.locator("h1")).toHaveText("Agent_b is ready");
		const consent = page.getByRole("switch");
		if ((await consent.getAttribute("aria-checked")) !== String(enabled)) await consent.click();
		if (!enabled) await page.screenshot({ path: join(evidence, "setup-anonymous-data.png"), fullPage: true });
		await page.getByRole("button", { name: "Finish" }).click(); await page.waitForURL(/\/chat/);
		expect((await harness.getState()).config.telemetry.enabled).toBe(enabled);
	}
	await page.goto(`${harness.base}/chat`);
	await expect(page).toHaveURL(/\/chat/);
	await expect(page.locator("#setup")).toHaveCount(0);
	await toggleSettings(page);
	await page.locator('.settings-nav [data-id="about"]').click();
	await expect(page.getByText("anonymous diagnostics", { exact: true })).toBeVisible();
	await page.screenshot({ path: join(evidence, "settings-about-anonymous-data.png"), fullPage: true });
	await page.close();
});

test("the confirmation popover stays with its control on a scrolled sheet", async () => {
  test.setTimeout(120000);
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`);
  await toggleSettings(page);
  await page.locator('.settings-nav [data-id="models"]').click();
  // Enough rows that the sheet scrolls.
  await page.setViewportSize({ width: 1250, height: 600 });
  for (let index = 0; index < 10; index++) {
    const before = await page.locator(".model-row").count();
    await addServerFixture(page, { name: `Fixture ${index}` });
    await expect(page.locator(".model-row")).toHaveCount(before + 1);
  }
  const picker = page.locator("#settings-section-picker");
  const lastRow = page.locator(".model-row").last();
  const openConfirm = async () => {
    await lastRow.locator('[data-action="setting-menu-toggle"]').click();
    await lastRow.locator('[data-action="remove-connection"]').click();
  };
  // Scrolled by the control the operator would be reaching for, and read back in the
  // same evaluation, because a render restores this scroller's position.
  const scrolled = await page.evaluate(() => {
    const content = document.querySelector(".settings-content");
    const last = [...document.querySelectorAll('.model-row [data-action="setting-menu-toggle"]')].pop();
    last.scrollIntoView({ block: "end" });
    content.scrollTop = content.scrollHeight;
    return content.scrollTop;
  });
  expect(scrolled, "the sheet did not scroll, so this case proves nothing").toBeGreaterThan(0);

  await openConfirm();
  const popover = page.locator(".confirm-popover");
  await expect(popover).toBeVisible();
  const geometry = await page.evaluate(() => {
    const anchor = [...document.querySelectorAll('.model-row [data-action="setting-menu-toggle"]')].pop().getBoundingClientRect();
    const box = document.querySelector(".confirm-popover").getBoundingClientRect();
    return {
      anchorTop: anchor.top, boxTop: box.top, boxBottom: box.bottom,
      visible: box.top >= 0 && box.bottom <= window.innerHeight,
    };
  });
  // Anchored: within a row's height of the thing it is asking about, and on screen
  // rather than scrolled out of it.
  expect(Math.abs(geometry.boxTop - geometry.anchorTop), JSON.stringify(geometry)).toBeLessThan(120);
  expect(geometry.visible, JSON.stringify(geometry)).toBe(true);
  const blocked = await popover.evaluate((open) => [...document.querySelectorAll("#settings-page button,#settings-page input,#settings-page textarea,#settings-page select,#settings-page summary")].filter((control) => {
    const box = control.getBoundingClientRect(), menuBox = open.getBoundingClientRect(), clip = document.querySelector(".settings-content").getBoundingClientRect(), x = box.left + box.width / 2, y = box.top + box.height / 2;
    const style = getComputedStyle(control);
    return control.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }) && !control.disabled && style.display !== "none" && style.visibility !== "hidden" && box.left >= clip.left && box.top >= clip.top && box.right <= clip.right && box.bottom <= clip.bottom && !open.contains(control) && !(x >= menuBox.left && x <= menuBox.right && y >= menuBox.top && y <= menuBox.bottom) && !control.contains(document.elementFromPoint(x, y));
  }).map((control) => control.id || control.className || control.tagName));
  expect(blocked, `popover blocked outside control centres: ${blocked.join(", ")}`).toEqual([]);
  await page.locator(".settings-head").click(); await expect(popover).toHaveCount(0);
  await openConfirm(); await picker.selectOption("about");
  await expect(popover).toHaveCount(0); await expect(picker).toHaveValue("about");
  await picker.selectOption("models"); await openConfirm();
  await page.keyboard.press("Escape"); await expect(popover).toHaveCount(0);
  await openConfirm();
  await toggleSettings(page);
  await expect(popover).toHaveCount(0);
  await page.locator(".shell-session-title").click();
  await expect(page.locator(".shell-connection-menu")).toBeVisible();
  await page.keyboard.press("Escape");
  await toggleSettings(page);
  await picker.selectOption("models");
  await openConfirm();
  await page.locator('.confirm-popover [data-action="confirm-cancel"]').click();
  await expect(popover).toHaveCount(0);
});

// Item 2nn's acceptance, cases 3, 5 and 6, on screen, because every one of the three
// is about what the operator sees and none of them can be proved from a response.

// 3: "Rename only, Save: saved, row shows the new label, no Test run, no refusal."
// This is the one he reported as a refusal and W0 found was a dead button: the save
// carried the disabled attribute from the last render and no request was ever made.
test("a rename alone saves, with no Test and no refusal", async () => {
  test.setTimeout(120000);
  const page = await harness.context.newPage();
  const posts = [];
  page.on("request", (request) => { if (request.method() === "POST" || request.method() === "PATCH") posts.push(request.url()); });
  await page.goto(`${harness.base}/chat`);
  await toggleSettings(page);
  await page.locator('.settings-nav [data-id="models"]').click();
  const id = await addServerFixture(page);
  await openModelFixture(page, id);
  const editor = page.locator(".model-editor");
  posts.length = 0;

  await editor.locator(`[data-path="connections.${id}.label"]`).fill("renamed by hand");
  await editor.locator('[data-action="edit-connection-save"]').click();
  await expect(page.locator('[data-action="save-connection"]')).toHaveCount(0);
  await expect(page.locator(`.connection-row[data-id="${id}"] .connection-summary`)).toContainText("renamed by hand");
  await expect(page.locator(".connection-refusal")).toHaveCount(0);
  expect(posts.some((url) => url.includes("/api/config")), `no save request was made: ${JSON.stringify(posts)}`).toBe(true);
  expect(posts.some((url) => url.includes("/probe")), "a rename ran a test").toBe(false);
  await page.close();
});

// 5: "During Test the bar is visible in a screenshot taken 100 ms after the click,
// with a phase line; the DOM never contains the bare text 'testing'." The address is
// a TEST-NET-1 one (RFC 5737), which nothing answers, so the walk is still running
// when the screenshot is taken.
test("the bar is on screen 100 ms after Test, and the bare word is not", async () => {
  test.setTimeout(120000);
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`);
  await toggleSettings(page);
  await page.locator('.settings-nav [data-id="models"]').click();
  const id = await addServerFixture(page, { address: "192.0.2.1:8080" });
  await openModelFixture(page, id);

  await page.locator(`.connection-editor [data-action="probe"][data-id="${id}"]`).click();
  await page.waitForTimeout(100);
  // The viewport rather than the row: the list re-renders while the walk runs, and an
  // element screenshot of a node that was just replaced fails for a reason that has
  // nothing to do with what is being proved.
  const shot = await page.screenshot();
  expect(shot.length, "no screenshot was taken").toBeGreaterThan(0);
  const seen = await page.evaluate((connection) => {
    const seat = document.querySelector(`[data-probe-wait="${connection}"] .wait`);
    return {
      bar: !!seat,
      cells: seat ? seat.querySelectorAll(".wait-cell").length : 0,
      line: seat ? seat.querySelector(".wait-line").textContent.trim() : "",
      word: /(^|[^a-z])testing([^a-z]|$)/i.test(document.body.innerText),
    };
  }, id);
  expect(seen.bar, "there is no waiting element in the control that was pressed").toBe(true);
  expect(seen.cells).toBeGreaterThan(0);
  expect(seen.line, "the bar says nothing about what is being waited for").toContain("192.0.2.1:8080");
  expect(seen.word, "the bare word is still on screen").toBe(false);
  await page.close();
});

// 2qx replaces the two identity halves with the settings people change;
// the action line and collapsed Advanced section remain beneath them.
test("the saved vision verdict stays dated and Test sends one message 32t", async () => {
  test.setTimeout(120000);
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`);
  await toggleSettings(page);
  await page.locator('.settings-nav [data-id="models"]').click();
  await openModelFixture(page, "ui");
  await expect(page.locator(".connection-capabilities li").filter({ hasText: "probe: rejected" })).toHaveText(/^probe: rejected · \d{4}-\d{2}-\d{2}$/);
  await page.screenshot({ path: join(repo, "test-results", "2wb-verdict.png") });
  await page.locator('[data-action="connection-toggle"][data-id="ui"]').click();
  await expect(page.locator(".model-editor")).toHaveCount(0);
  const id = await addServerFixture(page, { address: `http://127.0.0.1:${harness.modelPort}` });
  await openModelFixture(page, id);
  const editor = page.locator(".model-editor");
  const modelsListed = page.waitForResponse((response) => response.url().endsWith(`/api/connections/${id}/models`));
  await editor.locator('[data-action="detect-connection-models"]').click();
  await modelsListed;
  let model = page.locator(`[data-path="connections.${id}.model"]`);
  if (await model.evaluate((node) => node.tagName === "SELECT")) {
    await model.selectOption("__type__");
    model = page.locator(`[data-path="connections.${id}.model"]`);
  }
  await model.fill("second-model");
  const modelSaved = page.waitForResponse((response) => response.url().endsWith("/api/config") && response.request().method() === "POST");
  await editor.locator('[data-action="edit-connection-save"]').click();
  await modelSaved;
  await openModelFixture(page, id);
  const tested = page.waitForResponse((response) => response.url().endsWith(`/api/connections/${id}/probe`));
  await page.locator(`.connection-editor [data-action="probe"][data-id="${id}"]`).click();
  await tested;
  await expect(page.locator(".connection-editor .discovery-note")).toContainText(/^Test passed in \d+ ms$/);
  await expect(page.locator(".connection-capabilities li").filter({ hasText: "probe:" }), "an unprobed connection has no verdict").toHaveCount(0);
  await page.screenshot({ path: join(repo, "test-results", "2wb-connections.png") });
  await page.close();
});

test("model controls open in place with one Sampling fold", async () => {
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat#settings/models`);
  const id = await addServerFixture(page);
  await openModelFixture(page, id);
  const editor = page.locator(".model-editor");
  for (const field of ["context.n_ctx", "reasoning.max_tokens", "attachment_handling"]) {
    await expect(editor.locator(`[data-path="connections.${id}.${field}"]`).first()).toBeVisible();
  }
  await expect(editor.locator("details > summary")).toHaveText(["Sampling"]);
  await expect(editor.locator('[data-action="probe"]')).toHaveText(["Test"]);
  await expect(editor.locator('[data-action="measure-connection"]')).toBeVisible();
  await expect(editor.locator('[data-action="settings-section"]')).toHaveCount(0);
  await page.close();
});

test("servers group their models and add one without repeating server fields 2y4", async () => {
  test.setTimeout(120000);
  // Earlier editor journeys intentionally leave connections in their shared fixture.
  const harness = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "grouped-servers"), modelIDs: ["journey-model", "second-model"] });
  try {
  const evidence = join(repo, "logs", "evidence", "rel-1.62.206", "captures"); await mkdir(evidence, { recursive: true });
  const page = await harness.context.newPage();
  const network = [];
  page.on("request", (request) => { if (/\/models$|\/probe$|\/chat\/completions$/.test(new URL(request.url()).pathname)) network.push(request.url()); });
  await page.goto(`${harness.base}/chat`);
  await page.evaluate(async () => {
    const bus = await import("/static/js/bus.js");
    await bus.api("/api/connections/ui/duplicate", { id: "ui-second", label: "Second model" });
    await bus.api("/api/config", { connections: [{ id: "ui-second", model: "second-model" }, { id: "third-server", label: "Third server", base_url: "http://192.0.2.20:8080", model: "third-model" }] });
    bus.reduce({ type: "snapshot", data: await bus.api("/api/state", undefined, "GET") });
  });
  await toggleSettings(page);
  await page.locator('.settings-nav [data-id="models"]').click();
  await expect(page.locator(".model-row")).toHaveCount(3);
  for (const [name, width, height] of [["narrow", 304, 700], ["medium", 1280, 800], ["wide", 1920, 1080]]) { await page.setViewportSize({ width, height }); expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]); await page.screenshot({ path: join(evidence, `2y4-list-${name}.png`) }); }
  await openModelFixture(page, "ui-second");
  const editor = page.locator(".model-editor");
  await expect(editor.locator('[data-path$=".base_url"], [data-path$=".api_key"], [data-path$=".protocol"], [data-path$=".request_timeout_s"]')).toHaveCount(0);
  for (const [name, width, height] of [["narrow", 304, 700], ["medium", 1280, 800], ["wide", 1920, 1080]]) { await page.setViewportSize({ width, height }); expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]); await page.screenshot({ path: join(evidence, `2y4-model-open-${name}.png`) }); }
  const server = openServerFixture(page, "ui-second");
  await expect(page.locator(".server-card")).toHaveCount(2);
  await expect(page.locator(".server-card").filter({ has: page.locator('.model-row[data-id="ui-second"]') }).locator(".model-row")).toHaveCount(2);
  expect(await server.locator("[data-server-field]").evaluateAll(fields => fields.map(field => field.dataset.serverField))).toEqual(["base_url", "max_concurrent", "credential", "api_key", "protocol", "request_timeout_s", "fallback", "start_command", "stop_command"]);
  for (const [name, width, height] of [["narrow", 304, 700], ["medium", 1280, 800], ["wide", 1920, 1080]]) { await page.setViewportSize({ width, height }); expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]); await page.screenshot({ path: join(evidence, `2y4-server-open-${name}.png`) }); }
  const address = server.locator('[data-server-field="base_url"]');
  const original = await address.inputValue();
  await address.fill("http://127.0.0.1:19090"); await server.locator('[data-action="edit-server-save"]').click();
  await expect.poll(async () => (await harness.getState()).config.connections.filter((item) => ["ui", "ui-second"].includes(item.id)).map((item) => item.base_url)).toEqual(["http://127.0.0.1:19090", "http://127.0.0.1:19090"]);
  await expect(page.locator("[data-save-status]")).toHaveText("Saved");
  await openServerFixture(page, "ui-second");
  await address.fill(original);
  await server.locator('[data-action="edit-server-save"]').click();
  await expect.poll(async () => (await harness.getState()).config.connections.find(item => item.id === "ui-second").base_url).toBe(original);
  network.length = 0;
  await page.locator('.connection-add-model[data-server-id="ui"]').click();
  await expect(page.getByLabel("Server", { exact: true })).toHaveValue("ui");
  expect((await harness.getState()).config.connections).toHaveLength(3);
  await expect(page.locator(".add-model-editor").getByLabel("Address",{exact:true})).toHaveCount(0);
  await page.getByLabel("Name", { exact: true }).fill("Fixture model");
  await page.getByLabel("Model", { exact: true }).fill("journey-model");
  await checkSetupServer(page);
  expect((await harness.getState()).config.connections).toHaveLength(3);
  await saveSetupServer(page);
  await expect(page.locator(".model-row")).toHaveCount(4);
  const addedID = (await harness.getState()).config.connections.find((item) => item.label === "Fixture model").id;
  const added = (await harness.getState()).config.connections.find((item) => item.id === addedID);
  expect(added).toMatchObject({ base_url: original, model: "journey-model" });
  expect(network.map(url => new URL(url).pathname)).toEqual(["/api/connections/ui/models", "/api/connections/ui/probe"]);
  await page.evaluate(async ({ ids, original }) => {
    const bus = await import("/static/js/bus.js");
    await bus.api("/api/config", { connections: [{ id: "ui", base_url: original }] });
    for (const id of ids) await bus.api(`/api/connections/${id}`, undefined, "DELETE");
  }, { ids: [addedID, "ui-second", "third-server"], original });
  await page.close();
  } finally { await harness.stop(); }
});

// Item 2nq (c) and (d): HIS PICK SURVIVES TEST AND SAVE, and it is VISIBLE.
//
// "i select a different model and press test it goes back to MODEL. i save and it goes
// back to MODEL." W0 reproduced it on a stub and found the pick was never lost: the
// model picker rendered the SAVED value and never the draft, so every render after a
// choice — and Test is a render — drew the old value over his. The field lied.
test("the model he picks is the one the field shows, through Test and through Save", async () => {
  test.setTimeout(120000);
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`);
  await toggleSettings(page);
  await page.locator('.settings-nav [data-id="models"]').click();
  const id = await addServerFixture(page, { address: `http://127.0.0.1:${harness.modelPort}` });
  await openModelFixture(page, id);
  const editor = page.locator(".model-editor");
	const modelsListed = page.waitForResponse((response) => response.url().endsWith(`/api/connections/${id}/models`));
	await editor.locator('[data-action="detect-connection-models"]').click();
	await modelsListed;

	let model = page.locator(`[data-path="connections.${id}.model"]`);
	if (await model.evaluate((node) => node.tagName === "SELECT")) {
		await model.selectOption("__type__");
		model = page.locator(`[data-path="connections.${id}.model"]`);
	}
	await model.fill("second-model");
  await expect(model, "the field forgot the pick as soon as it was made").toHaveValue("second-model");
  // Test again: the field still shows what he picked, not what is saved.
  const tested = page.waitForResponse((response) => response.url().endsWith(`/api/connections/${id}/probe`));
  await page.locator(`.connection-editor [data-action="probe"][data-id="${id}"]`).click({ force: true });
  await tested;
  await expect(model, "Test drew the saved model over his pick").toHaveValue("second-model");

  // Save writes the draft and reopening the form shows the new value.
  await editor.locator('[data-action="edit-connection-save"]').click();
  await expect(editor.getByRole("button", { name: "Edit settings", exact: true })).toBeVisible();
  await openModelFixture(page, id);
  await expect(page.locator('[data-action="save-connection"]')).toHaveCount(0);
  await expect(model).toHaveValue("second-model");
  const saved = await page.evaluate(async () => (await (await fetch("/api/config")).json()).connections);
  const written = saved.find((connection) => connection.id === id);
  expect(written?.model, "the saved configuration does not hold the picked model").toBe("second-model");
  await page.close();
});

test("context size stays with its model and compaction settings survive restart", async () => {
  test.setTimeout(90000);
  const options = { exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "context-persistence"),
    modelIDs: ["first-model", "second-model"], connectionModel: "first-model" };
  let fixture = await start({ ...options, configure(config) {
    const connection = config.connections[0];
    connection.models = [
      { model: "first-model", context: { n_ctx: 32768 } },
      { model: "second-model", context: { n_ctx: 48000 } },
    ];
  } });
  const modelField = '[data-path="connections.ui.model"]';
  const contextField = '[data-path="connections.ui.context.n_ctx"]';
  const summaryField = '[data-path="context.summary_pct"]';
  try {
    let page = await fixture.context.newPage();
    page.setDefaultTimeout(8000);
    await page.goto(`${fixture.base}/chat?setup=skip#settings/models`);
    await openModelFixture(page, "ui");
    await expect(page.locator(modelField)).toHaveJSProperty("tagName", "SELECT");
    await page.locator('[data-connection-advanced="ui"] > summary').click();
    await page.locator(contextField).fill("52000");
    await page.locator(modelField).selectOption("second-model");
    await expect(page.locator(contextField)).toHaveValue("48000");
    await page.locator(modelField).selectOption("first-model");
    await expect(page.locator(contextField)).toHaveValue("52000");
    await page.locator('[data-action="edit-connection-save"][data-id="ui"]').click();
    await expect.poll(async () => (await fixture.getState()).config.connections[0].models.map(model => model.context.n_ctx)).toEqual([52000, 48000]);
    await page.locator('.settings-nav [data-id="about"]').click();
    const summary = page.locator(summaryField);
    await summary.fill("83.5");
    await summary.press("Tab");
    await expect.poll(async () => (await fixture.getState()).config.context.summary_pct).toBe(.835);
    await summary.fill("0");
    await summary.press("Tab");
    await expect(page.getByText("Enter a percentage greater than 0 and at most 100", { exact: true })).toBeVisible();
    await expect(summary).toHaveValue("83.5");
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await summary.scrollIntoViewIfNeeded();
      const box = await summary.boundingBox();
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(width);
      await page.screenshot({ path: test.info().outputPath(`context-settings-${width}x${height}.png`) });
    }
    await fixture.stop();
    fixture = await start({ ...options, reuseConfig: true, reportedContext: 24000 });
    page = await fixture.context.newPage();
    page.setDefaultTimeout(8000);
    await page.goto(`${fixture.base}/chat?setup=skip#settings/advanced`);
    await expect(page.locator(summaryField)).toHaveValue("83.5");
    await page.locator('.settings-nav [data-id="models"]').click();
    await openModelFixture(page, "ui");
    await page.locator('[data-connection-advanced="ui"] > summary').click();
    await expect(page.locator(contextField)).toHaveValue("52000");
  } finally {
    await fixture.stop();
  }
});

test("a held preference save times out and restores the saved value", async () => {
  test.setTimeout(30000);
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`);
  await toggleSettings(page);
  await page.locator('.settings-nav [data-id="appearance"]').click();
  const before = (await (await page.request.get(`${harness.base}/api/state`)).json()).config.chat.typeface;
  const currentLabel = (await page.locator('[data-menu-path="chat.typeface"]').innerText()).trim();
  const draft = before === "Arial" ? "Verdana" : "Arial";
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route("**/api/config", async (route) => { await held; await route.continue().catch(() => {}); });
  await page.locator('[data-menu-path="chat.typeface"]').click();
  await page.locator(`button[data-action="config-choice"][data-path="chat.typeface"][data-value="${draft}"]`).click();
  await expect(page.locator("[data-save-status]")).toContainText("Saving changes");
  await expect(page.locator("[data-save-status]")).toContainText("no answer", { timeout: 11000 });
  await expect(page.locator('[data-menu-path="chat.typeface"]')).toContainText(currentLabel);
  expect((await (await page.request.get(`${harness.base}/api/state`)).json()).config.chat.typeface).toBe(before);
  await page.locator('.settings-nav [data-id="about"]').click();
  await expect(page.locator(".settings-build-text")).toBeVisible();
  await toggleSettings(page);
  await expect(page.locator("#chat-task")).toBeVisible();
  release();
  await page.close();
});

// (d) and (e): a refused Save keeps every draft on screen and marks only the exact
// field the server refused. Item 2po deliberately removed the old row duplicate.
test("a refused save keeps the drafts and marks only its field", async () => {
  test.setTimeout(120000);
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`);
  await toggleSettings(page);
  await page.locator('.settings-nav [data-id="models"]').click();
  const id = await addServerFixture(page);
  await openServerFixture(page, id);
  await page.locator('.server-editor [data-server-field="base_url"]').fill("127.0.0.1:9");
  await openModelFixture(page, id);
  const editor = page.locator(".model-editor");
  await editor.locator(`[data-path="connections.${id}.label"]`).fill("renamed while refused");

  // The literal placeholder is not a model, so the server refuses to write it back —
  // which is exactly what kept it alive on the operator's disk.
  await page.route("**/api/config", route => route.request().method() === "POST"
    ? route.fulfill({ status: 400, json: { error: "model is empty", field: `connections.${id}.model` } })
    : route.continue());
  await page.evaluate((connection) => {
    const node = document.querySelector(`[data-path="connections.${connection}.model"]`);
    node.value = "";
    const option = document.createElement("option");
    option.value = "model";
    option.textContent = "model";
    node.append(option);
    node.value = "model";
    // Both, the way a real pick does: the input listener records the draft and the
    // change listener is what fills the rest from the chosen model.
    node.dispatchEvent(new Event("input", { bubbles: true }));
    node.dispatchEvent(new Event("change", { bubbles: true }));
  }, id);
  await editor.locator('[data-action="edit-connection-save"]').click();
  const modelField = editor.locator(`[data-path="connections.${id}.model"]`);
  await expect(modelField.locator("xpath=ancestor::div[contains(@class,'setting-row')]")).toHaveClass(/invalid/);
  await expect(editor.locator(".field-error")).toContainText("model is empty");
  const row = page.locator(`.connection-row[data-id="${id}"]`);
  await expect(row).not.toContainText("model is empty");
  // Both editors keep their drafts when the model save is refused.
  await expect(editor.locator(`[data-path="connections.${id}.label"]`)).toHaveValue("renamed while refused");
  await openServerFixture(page, id);
  await expect(page.locator('.server-editor [data-server-field="base_url"]')).toHaveValue("127.0.0.1:9");
  await page.close();
});

test("finished turns show their own real file changes before and after restart 2vk", async () => {
	test.setTimeout(120000);
	const original = (name) => `${name}-original\n`;
	let page = await harness.context.newPage();
	let initialState = await harness.getState();
	let sessionID = Object.keys(initialState.sessions)[0];
	if (!sessionID) {
		const created = await page.request.post(`${harness.base}/api/sessions`, { data: { label: "Undo acceptance" }, headers: { "X-AgentB-Mutation-Token": harness.mutationToken } });
		expect(created.status()).toBe(201);
		await expect.poll(async () => Object.keys((await harness.getState()).sessions).length).toBe(1);
		initialState = await harness.getState();
		sessionID = Object.keys(initialState.sessions)[0];
	}
	// Item 2wp: away to another profile and back, as 2sb does earlier in this file; the
	// undo records written after that must still be held after the restart below.
	const headers = { "X-AgentB-Mutation-Token": harness.mutationToken }, active = initialState.profiles?.active;
	await page.request.post(`${harness.base}/api/profiles`, { headers, data: { action: "create", name: "Undo fixture" } });
	for (const name of ["Undo fixture", active]) expect((await page.request.post(`${harness.base}/api/profiles`, { headers, data: { action: "switch", name } })).ok()).toBe(true);
	const workspace = initialState.sessions[sessionID].workspace;
	for (const name of ["alpha", "beta", "gamma"]) for (const suffix of ["one", "two"]) await writeFile(join(workspace, `undo-${name}-${suffix}.txt`), original(`${name}-${suffix}`));
	await page.goto(`${harness.base}/chat?session=${sessionID}`);
	const run = async (name) => {
		await page.locator("#chat-task").fill(`acceptance: undo-files ${name}`);
		await page.locator("#chat-send").click();
		// The loaded full suite crossed the former 30 s response bound; the
		// controlled response completed on the same tree when run alone.
		await expect(page.locator(".chat-response").filter({ hasText: `UNDO FILES ${name} DONE` })).toBeVisible({ timeout: 60000 });
		await expect.poll(async () => (await harness.getState()).sessions[sessionID].run.status).toBe("idle");
	};
	await run("alpha");
	const alpha = page.locator(".chat-response").filter({ hasText: "UNDO FILES alpha DONE" });
	await expect(alpha.locator(".chat-work-file-count")).toHaveText("· 2 files changed");
	await alpha.locator(".chat-work-summary-toggle").click();
	for (const step of await alpha.locator(".chat-work-repeat > summary").all()) await step.click();
	for (const step of await alpha.locator("button.tool-tick").all()) await step.click();
	await expect(alpha.locator(".chat-file-change")).toHaveCount(2);
	await expect(page.getByRole("button", {name:/Undo/})).toHaveCount(0);
	for (const suffix of ["one", "two"]) expect(await readFile(join(workspace, `undo-alpha-${suffix}.txt`), "utf8")).toBe(`alpha-${suffix}-changed\n`);

	await run("beta");
	await run("gamma");
	await page.close();
	await harness.stop();
	harness = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "data"), modelIDs: ["journey-model", "second-model"], streamDelayMs: 800, reuseConfig: true });
	page = await harness.context.newPage();
	await page.goto(`${harness.base}/chat?session=${sessionID}`);
	const replay = (await harness.getState()).sessions[sessionID].chat;
	const runIDs = Object.fromEntries(["beta", "gamma"].map((name) => [name, replay.find((entry) => entry.text === `UNDO FILES ${name} DONE`)?.run_id]));
	expect(runIDs.beta).toBeTruthy();
	expect(runIDs.gamma).toBeTruthy();
	expect(runIDs.beta).not.toBe(runIDs.gamma);
	const beta = page.locator(".chat-response").filter({ hasText: "UNDO FILES beta DONE" });
	const gamma = page.locator(".chat-response").filter({ hasText: "UNDO FILES gamma DONE" });
	await expect(beta.locator(".chat-work-file-count")).toHaveText("· 2 files changed");
	await beta.locator(".chat-work-summary-toggle").click();
	for (const step of await beta.locator(".chat-work-repeat > summary").all()) await step.click();
	for (const step of await beta.locator("button.tool-tick").all()) await step.click();
	await expect(beta.locator(".chat-file-change")).toHaveCount(2);
	await expect(page.getByRole("button", {name:/Undo/})).toHaveCount(0);
	for (const suffix of ["one", "two"]) {
		expect(await readFile(join(workspace, `undo-beta-${suffix}.txt`), "utf8")).toBe(`beta-${suffix}-changed\n`);
		expect(await readFile(join(workspace, `undo-gamma-${suffix}.txt`), "utf8")).toBe(`gamma-${suffix}-changed\n`);
	}
	await expect(gamma.locator(".chat-work-file-count")).toHaveText("· 2 files changed");
	await gamma.locator(".chat-work-summary-toggle").click();
	for (const step of await gamma.locator(".chat-work-repeat > summary").all()) await step.click();
	for (const step of await gamma.locator("button.tool-tick").all()) await step.click();
	await expect(gamma.locator(".chat-file-change")).toHaveCount(2);
	await expect(page.getByRole("button", {name:/Undo/})).toHaveCount(0);
	for (const suffix of ["one", "two"]) expect(await readFile(join(workspace, `undo-gamma-${suffix}.txt`), "utf8")).toBe(`gamma-${suffix}-changed\n`);
	await page.close();
});

test("2z9 a waiting chat can be read, edited and taken back", async () => {
  test.setTimeout(120000);
  const fresh = await start({
    exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "queued-chat"),
    streamDelayMs: 25000,
    configure(config) {
      config.connections[0].max_concurrent = 1;
      config.connections[0].request_timeout_s = 90;
    },
  });
  try {
    const firstID = Object.keys(fresh.initial.sessions)[0];
    const headers = { "X-AgentB-Mutation-Token": fresh.mutationToken };
    const response = await fresh.context.request.post(fresh.base + "/api/sessions", { headers, data: { label: "Waiting fixture" } });
    expect(response.status()).toBe(201);
    const secondID = (await response.json()).session.id;
    const page = await fresh.context.newPage();
    await page.addInitScript(() => localStorage.setItem("agentb.chat-list", JSON.stringify({ hidden: true, width: 240 })));
    const open = id => page.goto(fresh.base + "/chat?setup=skip&session=" + id);
    const input = page.locator("#chat-task"), send = page.locator("#chat-send"), log = page.locator("#chat-log");
    await open(firstID);
    await input.fill("Hold the first chat");
    await send.click();
    await expect.poll(() => fresh.modelRequests.filter(request => request.stream).length).toBe(1);
    await open(secondID);
    const waiting = Array.from({length: 600}, (_, i) => "Queued fixture line " + (i + 1)).join("\n");
    await input.fill(waiting);
    await send.click();
    await expect(send).toHaveAttribute("data-mode", "stop");
    await expect(log).toContainText("Queued fixture line 600");
    const workStatus = ".chat-work-fold:not(.finished) .chat-work-summary";
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await expect.soft(page.locator(workStatus)).toContainText("waiting for UI harness");
      await log.evaluate(node => { node.scrollTop = node.scrollHeight; });
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, workStatus))).toEqual([]);
      await page.screenshot({ path: test.info().outputPath("waiting-" + width + ".png") });
    }
    await page.setViewportSize({ width: 1280, height: 860 });
    await log.evaluate(node => { node.scrollTop = node.scrollHeight; });
    await log.hover();
    await page.mouse.wheel(0, -900);
    await expect.poll(() => log.evaluate(node => node.scrollHeight - node.clientHeight - node.scrollTop)).toBeGreaterThan(0);
    await input.fill("A separate draft");
    await expect(input).toHaveValue("A separate draft");
    await send.click();
    await expect(send).toHaveAttribute("data-mode", "send");
    await expect.soft(log).not.toContainText("Queued fixture line");
    await expect.soft(input).toHaveValue(waiting + "\nA separate draft");
    await expect.soft(log).toContainText("not sent");
    expect(fresh.modelRequests.filter(request => request.stream).length).toBe(1);
    expect((await fresh.getState()).config.connections[0].max_concurrent).toBe(1);
  } finally { await fresh.stop(); }
});

// Item 30v: twelve pages in four groups; every moved control is on its one new page, no
// row carries a sentence, and one setting on each page saves from there as it did before.
test("30v Settings places each control once and saves from its owning page", async () => {
  test.setTimeout(180_000);
  const f = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "data-30v"), agents: ["Second fixture"] });
  const page = await f.context.newPage({ viewport: { width: 1280, height: 860 } });
  const config = async () => (await f.getState()).config;
  const go = async (id) => { await page.locator(`.settings-nav [data-id="${id}"]`).click(); await expect(page.locator(".settings-nav .selected")).toHaveAttribute("data-id", id); };
  const openAgentSection = async (id) => {
    await go("agents");
    const roster = page.locator('.agent-roster-row[data-agent-id="ui"]');
    if (!await roster.isVisible()) await page.getByRole("button", { name: "All agents", exact: true }).click();
    await roster.click();
    if (id === "advanced") await page.locator(".agent-advanced > summary").click();
    if (id === "skills") await page.getByRole("button", { name: "Skills & Tools", exact: true }).click();
  };
  try {
    await page.goto(`${f.base}/chat?setup=skip`); await toggleSettings(page);
    expect(await page.locator(".settings-nav > *").evaluateAll((nodes) => nodes.map((n) => n.textContent.trim()))).toEqual(["Agent", "Agents & models", "Safety", "Permissions", "Credentials", "App", "Look & voice", "Notifications", "Devices", "Storage", "System", "Activity", "About"]);
    await go("permissions");
    const control = page.locator('[data-action="untrusted-operator-toggle"]');
    for (const [width, height] of [[304, 720], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await expect(control).toBeVisible();
      await control.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
      await page.screenshot({ path: test.info().outputPath(`permissions-${width}.png`) });
      await control.locator("xpath=ancestor::*[contains(@class, 'setting-row')][1]").screenshot({ path: test.info().outputPath(`outside-confirmation-${width}.png`) });
    }
    await page.setViewportSize({ width: 1280, height: 860 });
    const placed = new Map();
    for (const id of await page.locator(".settings-nav button").evaluateAll((nodes) => nodes.map((n) => n.dataset.id))) {
      await go(id);
      const seen = await page.locator(".settings-content").evaluate((content) => ({
        keys: [...new Set([...content.querySelectorAll("button, input, select, textarea")].filter((n) => !n.closest(".setting-menu")).map((n) => n.dataset.path || n.dataset.menuPath || n.dataset.serverField || n.dataset.action || n.id || n.getAttribute("aria-label")).filter(Boolean))],
        hovers: content.querySelectorAll(".setting-row[title], .settings-subhead[title]").length,
        lines: content.querySelectorAll(".settings-group > h2 ~ p.settings-page-line").length,
      }));
      expect(seen.hovers, id).toBe(0);
      expect(seen.lines, id).toBeLessThanOrEqual(1);
      for (const key of seen.keys) placed.set(key, [...(placed.get(key) || []), id]);
    }
    const moved = { permissions: "approval.mode untrusted-operator-toggle trusted-folder-add credentials.ask_before_use", credentials: "credential-open-add", phone: "broker-pair",
      appearance: "chat.text_size chat.typeface chat.text_color background_color", storage: "delete-all-chats empty-operator-attachments operator_files.log_retention_days",
      advanced: "context.summary_pct context.accounting tools.read_file.default_limit tools.read_file.max_limit tools.list_dir.max_entries tools.grep.max_matches shell.max_output_lines_head shell.max_output_lines_tail tools.attachments.max_bytes tools.grep.max_line_chars memory.max_tokens" };
    for (const [id, keys] of Object.entries(moved)) for (const key of keys.split(" ")) expect(placed.get(key), key).toEqual([id]);
    expect([...placed].filter(([key, pages]) => pages.length > 1 && !["copy", "show-key", "settings-section"].includes(key))).toEqual([]);

    const saves = [
      ["models", async () => { await openModelFixture(page, "ui"); await page.locator('[data-path="connections.ui.label"]').fill("UI renamed"); await page.locator('[data-action="edit-connection-save"]').click(); }, async (c) => c.connections.find((x) => x.id === "ui").label === "UI renamed"],
      ["agents", async () => { await openAgentSection("advanced"); await page.locator('[data-action="thinking"]').click(); }, async (c, before) => c.agents[0].thinking === !before.agents[0].thinking],
      ["permissions", async () => { await page.locator('[data-menu-path="approval.mode"]').click(); await page.locator('[data-path="approval.mode"][data-value="mutating"]').click(); }, async (c) => c.approval.mode === "mutating"],
      ["permissions", async () => page.locator('[data-path="credentials.ask_before_use"]').click(), async (c) => c.credentials?.ask_before_use === true],
      ["appearance", async () => { await page.locator('[data-path="chat.text_size"]').fill("15"); await page.locator('[data-path="chat.text_size"]').blur(); }, async (c) => c.chat.text_size === 15],
      ["storage", async () => { await page.locator('[data-path="operator_files.log_retention_days"]').fill("31"); await page.locator('[data-path="operator_files.log_retention_days"]').blur(); }, async (c) => c.operator_files.log_retention_days === 31],
      ["advanced", async () => { await page.locator('[data-path="tools.grep.max_line_chars"]').fill("201"); await page.locator('[data-path="tools.grep.max_line_chars"]').blur(); }, async (c) => c.tools.grep.max_line_chars === 201],
      ["about", async () => page.locator('[data-path="updates.auto_check"]').click(), async (c) => c.updates.auto_check === false],
    ];
    for (const [id, act, check] of saves) { const before = await config(); await go(id); await act(); await expect.poll(async () => check(await config(), before), id).toBe(true); }
    await openAgentSection("skills");
    const skill = page.locator('[data-action="skill-toggle"]').first(), name = await skill.getAttribute("data-id"), was = await skill.getAttribute("aria-checked");
    await skill.click(); await expect(page.locator(`[data-action="skill-toggle"][data-id="${name}"]`)).not.toHaveAttribute("aria-checked", was);
    await page.reload(); await openAgentSection("skills"); await expect(page.locator(`[data-action="skill-toggle"][data-id="${name}"]`)).not.toHaveAttribute("aria-checked", was);
    const sent = [];
    await page.route("**/api/notifications", (route) => route.request().method() === "POST" ? (sent.push(route.request().postDataJSON()), route.fulfill({ json: { notifications: { configured: true } } })) : route.continue());
    await page.route("**/api/broker", (route) => route.request().method() === "POST" ? (sent.push(route.request().postDataJSON()), route.fulfill({ json: {} })) : route.continue());
    await page.route("**/api/stats/**", (route) => (sent.push(new URL(route.request().url()).pathname), route.fulfill({ json: { agent: {}, connections: {} } })));
    await go("notifications");
    for (const key of ["desktop", "desktop_needs_you", "desktop_finished", "desktop_scheduled"]) {
      const control = page.locator('[data-path="notifications.' + key + '"]');
      const before = (await config()).notifications[key];
      await control.click();
      await expect.poll(async () => (await config()).notifications[key], key).toBe(!before);
      await expect(control).toHaveAttribute("aria-checked", String(!before));
    }
    await page.locator("#discord-webhook-url").fill("https://discord.com/api/webhooks/fixture"); await page.locator("#discord-webhook-url").press("Enter");
    await go("phone"); await page.locator('[data-action="broker-pair"]').click();
    await go("activity"); await page.locator("#activity-profile").selectOption("second-fixture");
    await expect.poll(() => sent).toEqual(expect.arrayContaining([{ action: "save", url: "https://discord.com/api/webhooks/fixture" }, expect.objectContaining({ action: "pair" }), "/api/stats/second-fixture"]));
  } finally { await f.stop(); }
});

test("326 Discord changes and removes the configured webhook", async () => {
  const page = await harness.context.newPage();
  const requests = [];
  let configured = true;
  try {
    await page.route("**/api/notifications", route => {
      const response = () => ({ configured, desktop: true, phone: "not paired" });
      if (route.request().method() === "GET") return route.fulfill({ json: response() });
      const request = route.request().postDataJSON();
      requests.push(request);
      configured = request.action !== "clear";
      return route.fulfill({ json: { notifications: response() } });
    });
    await page.goto(harness.base + "/chat?setup=skip");
    await toggleSettings(page);
    await page.locator('.settings-nav [data-id="notifications"]').click();
    const change = page.getByRole("button", { name: "Change", exact: true });
    const remove = page.locator('[data-action="clear-notification"]');
    const input = page.locator("#discord-webhook-url");
    await expect(change).toBeVisible();
    await expect(input).toHaveCount(0);
    for (const [width, height] of [[304, 254], [390, 844], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await change.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
      await page.screenshot({ path: test.info().outputPath("discord-set-" + width + ".png") });
    }
    await change.click();
    await expect(input).toHaveValue("");
    const url = "https://discord.com/api/webhooks/fixture";
    await input.fill(url);
    await input.press("Enter");
    await expect.poll(() => requests).toEqual([{ action: "save", url }]);
    await expect(input).toHaveCount(0);
    const confirmation = page.locator(".confirm-popover");
    await remove.click();
    await expect(confirmation).toHaveCount(1);
    await confirmation.getByRole("button", { name: "Cancel", exact: true }).click();
    expect(requests).toHaveLength(1);
    await remove.click();
    await confirmation.getByRole("button", { name: "Remove", exact: true }).click();
    await expect.poll(() => requests.map(request => request.action)).toEqual(["save", "clear"]);
    await expect(remove).toBeDisabled();
    for (const [width, height] of [[304, 254], [390, 844], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await input.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
      await page.screenshot({ path: test.info().outputPath("notifications-" + width + ".png") });
    }
  } finally { await page.close(); }
});

test("30w preferences commit and server forms save or cancel before the write", async () => {
  test.setTimeout(90_000);
  const f = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "data-30w") });
  const page = await f.context.newPage({ viewport: { width: 1280, height: 860 } });
  const section = (id) => page.locator(`.settings-nav [data-id="${id}"]`).click();
  const button = (action) => page.locator(`#settings-page [data-action="${action}"]`);
  const connectionCount = async () => (await f.getState()).config.connections.length;
  try {
    await page.goto(`${f.base}/chat?setup=skip`);
    await toggleSettings(page);
    await section("appearance");
    const size = page.locator('[data-path="chat.text_size"]');
    const startingSize = (await f.getState()).config.chat.text_size;
    await size.fill(startingSize === 16 ? "18" : "16");
    const target = Number(await size.inputValue());
    expect((await f.getState()).config.chat.text_size).toBe(startingSize);
    await size.press("Enter");
    await expect.poll(async () => (await f.getState()).config.chat.text_size).toBe(target);
    await expect(page.locator("[data-save-status]")).toHaveText("Saved");

    await section("models");
    const total = await connectionCount();
    const draft = { name: "Fixture server", address: `http://127.0.0.1:${f.modelPort}/v1`, model: "ui-harness" };
    await enterSetupServer(page, draft);
    expect(await connectionCount()).toBe(total);
    await page.locator('[data-action="new-model-cancel"]').click();
    await expect(page).toHaveURL(/#settings\/models$/);
    expect(await connectionCount()).toBe(total);
    await enterSetupServer(page, draft);
    await checkSetupServer(page);
    expect(await connectionCount()).toBe(total);
    await saveSetupServer(page);
    await expect.poll(connectionCount).toBe(total + 1);
    const saved = (await f.getState()).config.connections.find((connection) => connection.label === "Fixture server");
    const model = page.locator(`.model-row[data-id="${saved.id}"]`);
    await model.locator('[data-action="setting-menu-toggle"]').click();
    await model.locator('[data-action="remove-connection"]').click();
    await expect(page.locator(".confirm-popover")).toHaveCount(1);
    await expect(remove).toHaveAttribute("aria-label", /^Delete ui-harness · Fixture server/);
    await button("confirm-cancel").click();
    expect(await connectionCount()).toBe(total + 1);
    await remove.click();
    await button("confirm-proceed").click();
    await expect.poll(connectionCount).toBe(total);
    await expect(page.locator(".confirm-popover")).toHaveCount(0);
    await expect(page.locator("#settings-page")).not.toContainText(/unsaved/i);
  } finally { await f.stop(); }
});

test("30w connector, credential and folder editors keep changes local until Save", async () => {
  test.setTimeout(90_000);
  const dir = join(root, "editors-30w");
  const allowed = join(dir, "allowed");
  await mkdir(allowed, { recursive: true });
  const f = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: dir });
  const page = await f.context.newPage({ viewport: { width: 1280, height: 860 } });
  const section = (id) => page.locator(`.settings-nav [data-id="${id}"]`).click();
  const action = (name) => page.locator(`#settings-page [data-action="${name}"]`);
  const state = async () => (await f.getState()).config;
  try {
    await page.goto(`${f.base}/chat?setup=skip`);
    await toggleSettings(page);
    await section("credentials");
    await action("credential-open-add").click();
    await page.locator("#credential-kind").selectOption("key");
    await page.locator("#credential-name").fill("fixture-key");
    await page.locator("#credential-origin").fill("https://api.example.test");
    await page.locator("#credential-secret").fill("fixture-key-value");
    await action("credential-cancel-add").click();
    await expect(page.locator('[data-credential-name="fixture-key"]')).toHaveCount(0);
    await action("credential-open-add").click();
    await page.locator("#credential-kind").selectOption("key");
    await page.locator("#credential-name").fill("fixture-key");
    await page.locator("#credential-origin").fill("https://api.example.test");
    await page.locator("#credential-secret").fill("fixture-key-value");
    await action("credential-add").click();
    await expect(page.locator('[data-credential-name="fixture-key"]')).toHaveCount(1);
    const metadata = await page.request.get(f.base + "/api/credentials", { headers: { "X-AgentB-Mutation-Token": f.mutationToken } });
    expect(metadata.ok()).toBe(true);
    expect(await metadata.text()).not.toContain("fixture-key-value");
    await action("credential-edit").click();
    await expect(page.locator("#credential-origin")).toHaveValue("https://api.example.test:443");
    await expect(page.locator("#credential-secret")).toHaveValue("");
    await action("credential-cancel-add").click();

    await action("connector-add").click();
    await page.locator("#connector-name").fill("fixture-service");
    await page.locator("#connector-url").fill("https://api.example.test");
    await page.locator("#connector-auth").selectOption("stored:fixture-key");
    expect((await state()).services?.["fixture-service"]).toBeUndefined();
    await action("connector-cancel").click();
    expect((await state()).services?.["fixture-service"]).toBeUndefined();
    await action("connector-add").click();
    await page.locator("#connector-name").fill("fixture-service");
    await page.locator("#connector-url").fill("https://api.example.test");
    await page.locator("#connector-auth").selectOption("stored:fixture-key");
    await action("connector-save").click();
    await expect.poll(async () => (await state()).services?.["fixture-service"]?.auth).toBe("stored:fixture-key");
    await action("connector-edit").click();
    await expect(page.locator("#connector-url")).toHaveValue("https://api.example.test");
    await expect(page.locator("#connector-auth")).toHaveValue("stored:fixture-key");
    await action("connector-cancel").click();

    await action("credential-edit").click();
    await page.locator("#credential-scheme").selectOption("basic");
    await expect(page.locator("#credential-secret")).toHaveValue("");
    await page.locator("#credential-name").fill("renamed-fixture");
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({width, height});
      await page.locator("#credential-scheme").scrollIntoViewIfNeeded();
      const layout = await page.evaluate(collectLayoutSnapshot, ".credential-form");
      expect(auditLayoutSnapshot(layout)).toEqual([]);
      await page.screenshot({path: test.info().outputPath(`credential-basic-${width}.png`)});
    }
    await page.locator("#credential-password").fill("X");
    await action("credential-add").click();
    await expect(page.locator('[data-credential-name="renamed-fixture"]')).toHaveCount(1);
    await expect.poll(async () => (await state()).services?.["fixture-service"]?.auth).toBe("stored:renamed-fixture");
    await action("credential-edit").click();
    await expect(page.locator("#credential-scheme")).toHaveValue("basic");
    await expect(page.locator("#credential-password")).toHaveValue("");
    await action("credential-cancel-add").click();

    await section("permissions");
    await action("trusted-folder-add").click();
    await page.locator("#trusted-folder-path").fill(allowed);
    await action("trusted-folder-cancel").click();
    expect((await state()).shell.trusted_folders || []).toEqual([]);
    await action("trusted-folder-add").click();
    await page.locator("#trusted-folder-path").fill(allowed);
    await action("trusted-folder-save").click();
    await expect.poll(async () => (await state()).shell.trusted_folders?.length).toBe(1);
    await action("trusted-folder-change").click();
    await expect(page.locator("#trusted-folder-path")).toHaveValue(allowed);
    await action("trusted-folder-cancel").click();
    await action("trusted-folder-delete").click();
    await expect(page.locator(".confirm-popover")).toHaveCount(1);
    await action("confirm-cancel").click();
    expect((await state()).shell.trusted_folders).toHaveLength(1);
  } finally { await f.stop(); }
});

test("30w a skill preview saves only on confirmation", async () => {
  const dir = join(root, "skill-form-30w");
  const source = join(dir, "import", "fixture-skill");
  await mkdir(source, { recursive: true });
  await writeFile(join(source, "SKILL.md"), "---\nname: fixture-skill\ndescription: A fixture skill.\n---\nTest instructions.\n");
  const f = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: dir });
  const page = await f.context.newPage();
  const action = (name) => page.locator(`#settings-page [data-action="${name}"]`);
  try {
    await page.route("**/api/folder-picker", (route) => route.fulfill({ json: { path: source } }));
    await page.goto(`${f.base}/chat?setup=skip`);
    await toggleSettings(page);
    await page.locator('.settings-nav [data-id="agents"]').click();
    await page.locator('.agent-navigation [data-id="skills"]').click();
    const row = page.locator('[data-capability-id="skill:fixture-skill"]');
    await action("skill-add-pick").click();
    await expect(page.locator(".skill-add-preview")).toContainText("fixture-skill");
    await expect(row).toHaveCount(0);
    await action("skill-add-cancel").click();
    await expect(page.locator(".skill-add-preview")).toHaveCount(0);
    await expect(row).toHaveCount(0);
    await action("skill-add-pick").click();
    await action("skill-add-confirm").click();
    await expect(row).toHaveCount(1);
    await row.getByRole("button", { name: "fixture-skill", exact: true }).click();
    await row.locator('[data-action="skill-remove"]').click();
    await expect(page.locator(".confirm-popover")).toHaveCount(1);
    await action("confirm-cancel").click();
    await expect(row).toHaveCount(1);
  } finally { await f.stop(); }
});

test("30z Storage measures on entry and Agents restores automatic limits on clear", async () => {
  const dir = join(root, "storage-30z");
  const f = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: dir });
  const page = await f.context.newPage();
  const section = (id) => page.locator(`.settings-nav [data-id="${id}"]`).click();
  const usage = [];
  page.on("request", (request) => { if (new URL(request.url()).pathname === "/api/storage-usage") usage.push(request.method()); });
  try {
    const state = await f.getState();
    const attachmentResponse = await page.request.get(`${f.base}/api/operator-files`);
    const attachmentRoot = resolve((await attachmentResponse.json()).attachments_path);
    const chatRoot = resolve(state.chat_root);
    const logRoot = join(f.dataRoot, "logs");
    for (const [label, path] of Object.entries({ attachmentRoot, chatRoot, logRoot })) {
      expect(path.toLowerCase().startsWith(resolve(f.dataRoot).toLowerCase()), label).toBe(true);
    }
    await mkdir(logRoot, { recursive: true });
    await mkdir(chatRoot, { recursive: true });
    await writeFile(join(attachmentRoot, "fixture.txt"), "abcde");
    await writeFile(join(logRoot, "fixture-storage.log"), "log proof");
    await writeFile(join(chatRoot, "fixture-storage.txt"), "chat proof");
    await page.goto(`${f.base}/chat?setup=skip`);
    await toggleSettings(page);
    await section("agents");
    const agent = page.locator(".agent-roster-row").first();
    if (await agent.isVisible()) await agent.click();
    await page.locator('.agent-navigation [data-id="skills"]').click();
    expect(usage).toEqual([]);
    const field = page.locator('[data-path="tools.grep.max_line_chars"]');
    const fieldRow = field.locator("xpath=ancestor::div[contains(@class,'setting-row')]");
    await expect(field).toHaveValue("");
    await expect(fieldRow.locator(".control-note")).toHaveText("200");
    await field.fill("201");
    await field.press("Enter");
    await expect.poll(async () => (await f.getState()).config.tools.grep.max_line_chars).toBe(201);
    await expect(fieldRow.locator(".control-note")).toHaveCount(0);
    await field.fill("");
    await field.press("Enter");
    await expect.poll(async () => (await f.getState()).config.tools.grep.max_line_chars).toBe(200);
    await expect(fieldRow.locator(".control-note")).toHaveText("200");
    await section("storage");
    const row = (label) => page.locator(".storage-table tbody tr").filter({ has: page.getByRole("rowheader", { name: label, exact: true }) });
    await expect(row("Attachments")).toContainText("5 bytes");
    await expect(row("Chats")).toContainText(/[\d,]+ bytes/);
    await expect(row("Logs")).toContainText(/[\d,]+ bytes/);
    expect(usage).toEqual(["GET"]);
    await row("Attachments").getByRole("button", { name: "Empty" }).click();
    await page.locator(".confirm-popover").getByRole("button", { name: "Empty" }).click();
    await expect(row("Attachments")).toContainText("0 bytes");
    await expect(access(join(attachmentRoot, "fixture.txt"))).rejects.toThrow();
  } finally { await f.stop(); }
});

test("33e Command limits save in minutes and govern the next command", async () => {
  const f = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "data-33e") });
  const page = await f.context.newPage();
  const evidence = join(repo, "logs/evidence/rel-1.62.329");
  try {
    await mkdir(evidence, { recursive: true });
    await page.goto(`${f.base}/chat?setup=skip`);
    await toggleSettings(page);
    const settings = page.locator(".settings-content");
    const limit = settings.locator('[data-path="shell.timeout_s"]');
    const maximum = settings.locator('[data-path="shell.max_timeout_s"]');
    const capture = async (name, control) => {
      for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
        await page.setViewportSize({ width, height });
        if (control) await control.scrollIntoViewIfNeeded();
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content")), String(width)).toEqual([]);
        await page.screenshot({ path: join(evidence, `${name}-${width}.png`) });
      }
    };
    await page.locator('.settings-nav [data-id="agents"]').click();
    const agent = page.locator(".agent-roster-row").first();
    if (await agent.isVisible()) await agent.click();
    await page.locator('.agent-navigation [data-id="skills"]').click();
    await expect(limit).toHaveCount(0);
    await expect(maximum).toHaveCount(0);
    await capture("agent-shell-limits", settings.locator('[data-path="shell.max_output_lines_head"]'));
    await page.locator('.settings-nav [data-id="permissions"]').click();
    await expect(settings.getByText("Command time limit", { exact: true })).toBeVisible();
    await expect(settings.getByText("Longest a command may ask for", { exact: true })).toBeVisible();
    const note = settings.getByText("A command that passes its limit is stopped and the chat says so.", { exact: true });
    await expect(note).toBeVisible();
    await expect(limit).toHaveValue("2");
    await expect(maximum).toHaveValue("20");
    await capture("command-limits", maximum);
    await limit.fill("0.02");
    await limit.press("Enter");
    await expect.poll(async () => (await f.getState()).config.shell.timeout_s).toBe(1);
    await expect(limit).toHaveValue("0.02");
    await toggleSettings(page);
    await page.locator("#chat-task").fill("acceptance: command time limit");
    await page.locator("#chat-task").press("Enter");
    await expect.poll(() => f.modelRequests.flatMap(r => r.messages).filter(m => m.role === "tool").map(m => m.content).join("\n")).toContain("timed out after 1s");
  } finally {
    await f.stop();
  }
});

// Item 30x: Permissions lists the stored grants of the current profile; Revoke asks once and
// removes one from the store, Revoke all empties it. The grants are written to the profile's
// store file as the prompt's "always" writes them; the Go test makes them through the prompt.
test("Always allowed lists exact target types and revoke one or all", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const f = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "data-30x") });
  const evidence = testInfo.outputPath("permission-captures"), store = join(f.dataRoot, "standing-grants.json");
  await mkdir(evidence, { recursive: true });
  const sampleFile = join(f.dataRoot, "fixture.txt");
  const sampleFolder = join(f.dataRoot, "fixture-folder");
  const pickerOnly = join(root, "picker-only"), accessOnly = join(root, "access-only"), dualUse = join(root, "dual-use");
  await Promise.all([sampleFolder, pickerOnly, accessOnly, dualUse].map((dir) => mkdir(dir, { recursive: true })));
  await writeFile(sampleFile, "fixture");
  const grants = [["connector", "tickets", "Connector"], ["folder", sampleFolder, "Folder"], ["folder", sampleFile, "File"],
    ["folder", join(f.dataRoot, "missing"), "Folder"], ["host", "api.example.com", "Host"]]
    .map(([kind, subject, display]) => ({ id: `${kind}:${subject}`, kind, subject, display }));
  // item 34w: a grant made now names the tool and kind of card it covers
  grants.push({ id: "boundary|write_file|host:files.example.com", kind: "host", subject: "files.example.com", tool: "write_file", card: "boundary", display: "Host" });
  grants.push({ id:"command:fixture", kind:"command", subject:"git status", display:"Command", since:"2026-12-19T00:00:00Z" }, { id:"key:fixture", kind:"key", subject:"fleet-key -> https://example.test", display:"Key", since:"2026-12-19T00:00:00Z" });
  await writeFile(store, JSON.stringify({ [(await f.getState()).profiles.active]: Object.fromEntries(grants.map((g) => [g.id, g])) }));
  const page = await f.context.newPage({ viewport: { width: 1280, height: 860 } });
  const rows = page.locator(".standing-grants tbody tr");
  const headers = { "X-AgentB-Mutation-Token": f.mutationToken };
  try {
    for (const path of [pickerOnly, dualUse]) expect((await page.request.post(f.base + "/api/repositories", { data: { path }, headers })).ok()).toBe(true);
    const trusted = [accessOnly, dualUse].map(path => ({ path, source: "settings" }));
    expect((await page.request.post(f.base + "/api/config", { data: { shell: { trusted_folders: trusted } }, headers })).ok()).toBe(true);
    await page.route("**/api/workspaces", route => route.fulfill({ json: [{ dir: accessOnly, memory_count: 2, last_used: "2026-11-28T12:00:00Z" }] }));
    await page.goto(`${f.base}/chat?setup=skip`); await toggleSettings(page);
    await page.locator('.settings-nav [data-id="permissions"]').click();
    await expect(page.getByText("Workspace history", { exact: true })).toHaveCount(0);
    const folders = page.locator(".allowed-directories tbody tr");
    const folderRow = path => folders.filter({ hasText: path });
    await expect(folders).toHaveCount(3);
    await expect(folderRow(pickerOnly)).toContainText("Chat picker");
    await expect(folderRow(pickerOnly).getByRole("button", { name: "Revoke folder access" })).toHaveCount(0);
    await expect(folderRow(accessOnly).getByRole("button", { name: "Remove from chat picker" })).toHaveCount(0);
    await expect(folderRow(dualUse)).toHaveCount(1);
    await expect(folderRow(dualUse)).toContainText("Chat picker · Folder access");
    await expect(rows).toHaveCount(8);
    await page.getByRole("button", {name:"Key",exact:true}).click();
    await expect(page.locator(".standing-grants tbody tr:visible")).toHaveCount(1);
    await page.getByRole("button", {name:"All",exact:true}).click();
    await expect(page.locator(".standing-grants tbody tr:visible")).toHaveCount(8);
    for (const grant of grants) await expect(rows.filter({ hasText: grant.subject }).first().locator("td").first()).toHaveText(grant.display);
    for (const [width, height] of [[1280, 860], [390, 844]]) {
      await page.setViewportSize({ width, height });
      await page.locator(".standing-grants").scrollIntoViewIfNeeded();
      await page.screenshot({ path: join(evidence, `permissions-${width}.png`) });
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
    }
    await page.setViewportSize({ width: 1280, height: 860 });
    await folderRow(dualUse).getByRole("button", { name: "Remove from chat picker" }).click();
    await expect(folderRow(dualUse)).not.toContainText("Chat picker");
    await expect(folderRow(dualUse).getByRole("button", { name: "Revoke folder access" })).toBeVisible();
    const listed = await (await page.request.get(f.base + "/api/repositories")).json();
    expect(listed.map(entry => entry.repo)).toEqual([pickerOnly]);
    await folderRow(dualUse).getByRole("button", { name: "Revoke folder access" }).click();
    await page.locator(".confirm-popover .confirm").click();
    await expect(folderRow(dualUse)).toHaveCount(0);
    expect((await f.getState()).config.shell.trusted_folders.map(entry => entry.path)).toEqual([accessOnly]);
    await page.locator(`[data-action="revoke-standing-grant"][data-id="host:api.example.com"]`).click();
    await expect(page.locator(".confirm-popover")).toContainText("Host api.example.com");
    await page.locator(".confirm-popover .confirm").click();
    await expect(rows).toHaveCount(7);
    expect(await readFile(store, "utf8")).not.toContain("api.example.com");
    await page.locator('[data-action="revoke-all-standing-grants"]').click();
    await page.locator(".confirm-popover .confirm").click();
    await expect(page.locator(".settings-content")).toContainText("Nothing always allowed");
    await expect(rows).toHaveCount(0);
    expect(Object.values(JSON.parse(await readFile(store, "utf8"))).every((profile) => !Object.keys(profile || {}).length)).toBe(true);
    await page.screenshot({ path: join(evidence, "permissions-empty-1280.png") });
    await page.locator('.settings-nav [data-id="storage"]').click();
    await expect(page.getByText("Workspace history", { exact: true })).toHaveCount(1);
    await expect(page.locator(".workspace-row")).toContainText("2 memory entries");
    await expect(page.locator(".allowed-directories")).toHaveCount(0);
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await page.screenshot({ path: join(evidence, `storage-${width}.png`) });
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
    }
  } finally { await f.stop(); }
});

test("Memory groups current facts and opens a single fact's dated history", async ({}, testInfo) => {
  const data = join(root, "data-facts"), directory = join(data, "memory");
  await mkdir(directory, { recursive: true });
  const row = (id, subject, key, note, history = []) => {
    const metadata = Buffer.from(JSON.stringify({ id, subject, key, history })).toString("base64url");
    return `- 2026-11-28 ${note}  [scope: user] <!--agentb-fact:${metadata}-->`;
  };
  await writeFile(join(directory, "user.md"), [
    row("fixture-address", "Gateway", "Address", "gateway-current.example.test", [{ date: "2026-11-27T12:00:00Z", text: "gateway-old.example.test" }]),
    row("fixture-routes", "Gateway", "Routes", "Inventory and status"),
    row("fixture-reports", "Reports", "Cadence", "Daily"),
  ].join("\n") + "\n");
  const f = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data, memoryEnabled: true });
  try {
    const page = await f.context.newPage({ viewport: { width: 1280, height: 860 } });
    await page.goto(`${f.base}/chat?setup=skip`);
    await toggleSettings(page);
    await page.locator('.settings-nav [data-id="agents"]').click();
    await page.locator('[data-action="agent-tab"][data-id="memory"]').click();
    const table = page.locator(".profile-memory-table");
    await expect(table.locator(".memory-subject")).toHaveText(["Gateway", "Reports"]);
    await expect(table).toContainText("gateway-current.example.test");
    await expect(table).not.toContainText("gateway-old.example.test");
    const history = table.getByRole("button", { name: "History (1)" });
    await history.click();
    await expect(table.locator(".memory-revisions")).toContainText("gateway-old.example.test");
    await expect(table.locator(".memory-revisions time")).toHaveAttribute("datetime", "2026-11-27T12:00:00Z");
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await table.locator(".memory-revisions").evaluate(node => node.scrollIntoView({ block: "center" }));
      await page.screenshot({ path: testInfo.outputPath(`memory-${width}.png`) });
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
    }
    await table.locator(".profile-memory-note", { hasText: "gateway-current" }).getByRole("button", { name: "Remove" }).click();
    await page.locator(".confirm-popover .confirm").click();
    await expect(table).not.toContainText("gateway-current.example.test");
    await expect(table).not.toContainText("gateway-old.example.test");
    await expect(table).toContainText("Inventory and status");
  } finally { await f.stop(); }
});

test("Models verifies the served window again and uses it without overwriting the requested window", async ({}, testInfo) => {
  let available = 8192;
  const f = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: join(root, "verified-model-window"),
    contextSize: 90000, reportedContext: 18192, runtimeWindow: () => available, modelIDs: ["ui-harness", "second-model"] });
  try {
    const page = await f.context.newPage();
    await page.goto(f.base + "/chat#settings/models");
    const models = page.getByRole("table", { name: "Assignable models" });
    await expect(models.locator(".model-row")).toHaveCount(1);
    await models.locator(".model-row").click();
    const detail = page.getByRole("region", { name: "ui-harness model detail" });
    await detail.getByRole("button", { name: "Check again" }).click();
    const facts = detail.locator(".model-context-facts").filter({hasText:"Available context"});
    await expect(facts).toContainText("8,192 tokens");
    await expect(facts).toContainText("90,000 tokens");
    await expect(detail.locator(".model-context-primary")).toContainText("Output reserve1,024 tokens");
    await expect(detail.locator(".model-context-primary")).toContainText("Usable input7,168 tokens");
    await expect(facts.locator("time")).toHaveAttribute("datetime", /^\d{4}-\d{2}-\d{2}T/);
    await expect(detail.locator("input[data-path]")).toHaveCount(0);
    await detail.getByRole("button", { name: "Edit settings" }).click();
    await expect(detail.locator('[data-path="connections.ui.context.n_ctx"]')).toHaveValue("90000");
    await detail.getByRole("button", { name: "Cancel", exact: true }).click();
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await facts.scrollIntoViewIfNeeded();
      await page.screenshot({ path: testInfo.outputPath(`verified-model-${width}.png`) });
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
    }
    available = 100000;
    await detail.getByRole("button", { name: "Check again" }).click();
    await expect(facts).toContainText("100,000 tokens");
    expect((await f.getState()).config.connections[0].context.n_ctx).toBe(90000);
    await page.getByRole("button", { name: "Add server", exact: true }).click();
    await expect(page.getByRole("heading", { name: "Add model" })).toBeVisible();
    await page.getByRole("combobox", { name: "Server" }).selectOption("ui");
    await expect(page.locator('#suggested-models option[value="second-model"]')).toHaveCount(1);
    await page.getByLabel("Model",{exact:true}).fill("second-model");
    expect((await f.getState()).config.connections).toHaveLength(1);
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(models.locator(".model-row")).toHaveCount(2);
    const configs = (await f.getState()).config.connections;
    expect(configs.map(item => [item.model, item.base_url])).toEqual([["ui-harness", configs[0].base_url], ["second-model", configs[0].base_url]]);
  } finally {
    await f.stop();
  }
});

test("agent instructions survive restart with the existing model template and selected binding", async ({}, testInfo) => {
  test.setTimeout(100_000);
  const data = join(root, "agent-instruction-persistence");
  const legacy = "Legacy template.\nWorkspace: {{workspace}}\n{{agent}}";
  const options = { exe: join(root, "Agent_b.exe"), appRoot: repo, data, modelIDs: ["ui-harness", "spare-model"] };
  let f = await start({ ...options, configure(cfg) {
    cfg.agents[0].name = "agent_b";
    cfg.connections[0].system_prompt_override = legacy;
    cfg.connections.push({ ...cfg.connections[0], id: "unused", label: "Spare", model: "spare-model", system_prompt_override: "Unused legacy template" });
  } });
  const submit = async (name, id) => {
    const page = await f.context.newPage();
    await page.goto(f.base + `/chat?session=${encodeURIComponent(id)}`);
    await page.locator("#chat-task").fill(name);
    await page.locator("#chat-send").click();
    const request = () => f.modelRequests.find(item => item.stream && item.messages?.some(message => message.content === name));
    await expect.poll(request).toBeTruthy();
    await expect(page.locator("#chat-log")).toContainText("ui harness reply");
    await page.close();
    return request();
  };
  try {
    const existing = Object.values((await f.getState()).sessions)[0];
    const baseline = await submit("Read the existing template", existing.id);
    const baseText = baseline.messages.find(message => message.role === "system").content;
    expect(baseText).toContain("Legacy template.\nWorkspace: ");
    expect(baseText).not.toContain("{{workspace}}");
    const page = await f.context.newPage();
    await page.goto(f.base + "/chat#settings/agents");
    await expect(page.locator("#panel-agent-name")).toHaveText("agent_b");
    await expect(page.getByRole("textbox", { name: "Instructions" })).toBeDisabled();
    for (const [name, content] of [["First fixture", "First opening line\nFirst additional line"], ["Second fixture", "Second opening line"]]) {
      await page.getByRole("button", { name: "All agents", exact: true }).click();
      await page.getByRole("button", { name: "Add agent", exact: true }).click();
      await page.getByRole("textbox", { name: "Agent name", exact: true }).fill(name);
      await page.getByRole("button", { name: "Save", exact: true }).click();
      await expect(page.locator("#panel-agent-name")).toHaveText(name);
      await page.getByRole("button", { name: "Change", exact: true }).click();
      await page.getByRole("combobox", { name: "Model", exact: true }).selectOption("ui");
      await expect(page.getByRole("button", { name: "ui-harness", exact: false }).first()).toBeVisible();
      const instructions = page.getByRole("textbox", { name: "Instructions" });
      await instructions.fill(content);
      await page.getByRole("button", { name: "Memory", exact: true }).click();
      await page.getByRole("button", { name: "Details", exact: true }).click();
      await expect(instructions).toHaveValue(content);
      expect((await f.getState()).config.agents.find(agent => agent.name === name).prompt || "").toBe("");
      await page.getByRole("button", { name: "Save instructions" }).click();
      await expect.poll(async () => (await f.getState()).config.agents.find(agent => agent.name === name).prompt).toBe(content);
    }
    await page.getByRole("button", { name: "All agents", exact: true }).click();
    await page.locator('.agent-roster-row[data-agent-id="agent_b"]').click();
    await page.getByTitle("Agent actions").click();
    await page.getByRole("button", { name: "Duplicate", exact: true }).click();
    await page.getByRole("textbox", { name: "Duplicate name", exact: true }).fill("Built-in copy");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.locator("#panel-agent-name")).toHaveText("Built-in copy");
    await expect(page.getByRole("textbox", { name: "Instructions" })).toBeEditable();
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await page.getByRole("textbox", { name: "Instructions" }).scrollIntoViewIfNeeded();
      await page.screenshot({ path: testInfo.outputPath(`agent-detail-${width}.png`) });
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
    }
    await f.stop();
    f = await start({ ...options, reuseConfig: true });
    const state = await f.getState();
    expect(state.config.connections.map(connection => connection.system_prompt_override)).toEqual([legacy, "Unused legacy template"]);
    const reread = await submit("Read the original after restart", existing.id);
    expect(reread.messages.find(message => message.role === "system").content).toBe(baseText);
    for (const [id, own, other] of [["first-fixture", "First opening line\nFirst additional line", "Second opening line"], ["second-fixture", "Second opening line", "First opening line"]]) {
      const response = await f.context.request.post(f.base + "/api/sessions", { headers: { "X-AgentB-Mutation-Token": f.mutationToken }, data: { label: id, agent_id: id } });
      expect(response.ok(), await response.text()).toBe(true);
      const chat = (await response.json()).session;
      const request = await submit(`Check instructions for ${id}`, chat.id);
      const text = request.messages.find(message => message.role === "system").content;
      expect(request.model).toBe("ui-harness");
      expect(text).toContain("Legacy template.");
      expect(text).toContain(own);
      expect(text).not.toContain(other);
    }
  } finally { await f.stop(); }
});

test("Models and agent-scoped Skills & Tools preserve assignments, requests and restrictions through restart", async ({}, testInfo) => {
  test.setTimeout(120_000);
  const data = join(root, "model-assignment-33m");
  const options = { exe: join(root, "Agent_b.exe"), appRoot: repo, data, modelIDs: ["fixture-model", "retained-model"], connectionModel: "fixture-model", agents: ["Review", "Compare", "Unassigned", "agent_b"], memoryEnabled: true };
  let f = await start({ ...options, configure(cfg) {
    const [first] = cfg.connections;
    cfg.connections = [{ ...first, label: "Shared label" }, { ...first, id: "same-name", label: "Shared label" }, { ...first, id: "retained", label: "Retained model", model: "retained-model" }];
    Object.assign(cfg.agents.find(agent => agent.name === "Review"), { prompt: "Review opening prompt", private: true });
    Object.assign(cfg.agents.find(agent => agent.name === "Compare"), { prompt: "Comparison prompt", model_assignment: { connection_id: "ui" } });
    for (const agent of cfg.agents.filter(item => ["Review", "Compare"].includes(item.name))) {
      agent.toolset = agent.toolset.filter(name => name !== "visualization");
      agent.toolset_customized = true;
    }
    cfg.agents.find(agent => agent.name === "Unassigned").b = "missing";
  } });
  const send = async (endpoint, data) => {
    const response = await f.context.request.post(f.base + endpoint, { headers: { "X-AgentB-Mutation-Token": f.mutationToken }, data });
    expect(response.ok(), await response.text()).toBe(true);
    return response.json();
  };
  try {
    const snapshot = await f.getState();
    const profileRoot = join(data, "profiles", snapshot.profiles.active);
    const privateRoot = join(profileRoot, "memory"), sharedRoot = join(data, "memory");
    const skill = join(profileRoot, "skills", "assignment-fixture");
    await Promise.all([mkdir(privateRoot, { recursive: true }), mkdir(sharedRoot, { recursive: true }), mkdir(skill, { recursive: true })]);
    await Promise.all([
      writeFile(join(privateRoot, "agent-review.md"), "- 2026-11-28 Review private fact [scope: user]\n"),
      writeFile(join(sharedRoot, "user.md"), "- 2026-11-28 Shared fixture fact [scope: user]\n"),
      writeFile(join(skill, "SKILL.md"), "---\nname: assignment-fixture\ndescription: A fixture skill.\n---\nAssignment instructions.\n"),
    ]);
    await send("/api/skills", { action: "rescan" });
    await send("/api/skills", { action: "enable", name: "assignment-fixture", agent_id: "review", enabled: false });
    await send("/api/skills", { action: "enable", name: "assignment-fixture", agent_id: "compare", enabled: false });
    const folder = join(root, "assignment-folder");
    await Promise.all([mkdir(join(folder, ".git"), { recursive: true }), mkdir(join(folder, ".agentb"), { recursive: true })]);
    await writeFile(join(folder, ".agentb", "NOTES.md"), "- 2026-11-28 Fixture folder fact [scope: repository]\n");
    await send("/api/repositories", { path: folder });
    const folderChat = (await send("/api/sessions", { agent_id: "review", label: "Folder fixture", repository: folder })).session;
    const page = await f.context.newPage();
    await page.goto(f.base + "/chat?session=" + folderChat.id + "#settings/models");
    const nav = id => page.locator(`.settings-nav [data-id="${id}"]`);
    const tab = id => page.locator(`.agent-navigation [data-id="${id}"]`);
    const selectAgent = async id => {
      await nav("agents").click();
      await page.locator(`.agent-roster-row[data-agent-id="${id}"]`).click();
    };
    const model = page.locator("#panel-roles select[data-role=b]");
    const used = id => page.locator(`.model-row[data-id="${id}"] .connection-agent-view`);
    const tool = page.getByRole("switch", { name: "visualization" });
    const toggleSkill = page.locator('[data-action="skill-toggle"][data-id="assignment-fixture"]');
    await expect(nav("skills")).toHaveCount(0);
    await expect(used("same-name")).toHaveText("Unused");
    await expect(used("ui").getByRole("button", { name: "Compare", exact: true })).toBeVisible();
    await used("ui").getByRole("button", { name: "Review", exact: true }).click();
    await expect(page.locator("#panel-agent-name")).toHaveText("Review");
    await page.getByRole("button", { name: "Change", exact: true }).click();
    await expect(model).toHaveValue("ui");
    await model.selectOption("same-name");
    await expect.poll(async () => (await f.getState()).config.agents.find(agent => agent.name === "Review").model_assignment.connection_id).toBe("same-name");
    await nav("models").click();
    await expect(used("ui").getByRole("button", { name: "Review", exact: true })).toHaveCount(0);
    for (const [width, height] of [[304, 254], [640, 430], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await expect(used("same-name")).toContainText("Review");
      await page.evaluate(() => document.querySelector('.model-row[data-id="same-name"]')?.scrollIntoView({ block: "center" }));
      await page.screenshot({ path: testInfo.outputPath(`models-${width}.png`) });
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
      await used("same-name").getByRole("button", { name: "Review", exact: true }).click();
      for (const id of ["detail", "skills", "memory"]) {
        if (id !== "detail") await tab(id).click();
        await expect(page.getByRole("heading", { name: "Review", exact: true })).toBeVisible();
        if (id === "detail") {
          await page.getByRole("button", { name: "Change", exact: true }).click();
          await expect(model.locator("option:checked")).toHaveText(/^fixture-model · Shared label · 127\.0\.0\.1:\d+ · same-name$/);
          await page.getByRole("button", { name: "Cancel", exact: true }).click();
          await expect(page.locator("#panel-roles textarea")).toHaveValue("Review opening prompt");
        }
        if (id === "skills") await expect(toggleSkill).toHaveAttribute("aria-checked", "false");
        if (id === "memory") {
          await expect(page.locator(".profile-memory-table")).toContainText("Review private fact");
          await expect(page.locator(".profile-memory-table")).toContainText("Shared fixture fact");
          await expect(page.locator(".profile-memory-note", { hasText: "Fixture folder fact" })).toContainText("Folder");
        }
        if (width === 304) {
          const detail = id === "detail" ? page.locator("#panel-roles textarea") : id === "skills" ? toggleSkill : page.locator(".profile-memory-note").last();
          await detail.evaluate(node => node.scrollIntoView({ block: "center" }));
        }
        await page.screenshot({ path: testInfo.outputPath(`${id}-${width}.png`) });
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
      }
      await nav("models").click();
    }

    await used("same-name").getByRole("button", { name: "Review", exact: true }).click();
    await page.getByRole("button", { name: "Skills & Tools", exact: true }).click();
    await expect(tab("skills")).toHaveAttribute("aria-current", "page");
    await expect(tool).toHaveAttribute("aria-checked", "false");
    await f.context.route("**/api/tools/visualization", route => route.fulfill({ status: 409, json: { error: "Could not save the tool" } }));
    await tool.click();
    await expect(page.locator('[data-capability-id="tool:visualization"]')).toContainText("Could not save the tool");
    await expect(tool).toHaveAttribute("aria-checked", "false");
    await f.context.unroute("**/api/tools/visualization");
    await tool.click();
    await expect(tool).toHaveAttribute("aria-checked", "true");
    await toggleSkill.focus();
    await expect(toggleSkill).toBeFocused();
    await page.keyboard.press("Space");
    await expect(toggleSkill).toHaveAttribute("aria-checked", "true");
    await selectAgent("compare");
    await tab("skills").click();
    await expect(toggleSkill).toHaveAttribute("aria-checked", "false");
    await expect(tool).toHaveAttribute("aria-checked", "false");
    await tab("memory").click();
    await expect(page.locator(".profile-memory-table")).toContainText("Shared fixture fact");
    await expect(page.locator(".profile-memory-table")).not.toContainText("Review private fact");
    await selectAgent("unassigned");
    await page.getByRole("button", { name: "Change", exact: true }).click();
    await expect(model.locator("option:checked")).toHaveText("Choose a model");
    await selectAgent("agent_b");
    await expect(page.locator("#panel-roles textarea")).toBeDisabled();
    await tab("skills").click();
    await expect(tool).toBeDisabled();
    const image = page.locator('[data-capability-id="tool:image"]');
    await image.getByRole("button", { name: "image", exact: true }).click();
    await image.getByRole("combobox", { name: "Image server" }).selectOption("retained");
    await expect.poll(async () => (await f.getState()).config.images.connection).toBe("retained");
    await expect(image.getByRole("switch", { name: "image" })).toBeEnabled();

    const kept = (await send("/api/sessions", { agent_id: "review", label: "Retained fixture", connection_id: "retained" })).session;
    const fresh = (await send("/api/sessions", { agent_id: "review", label: "Fresh fixture" })).session;
    const comparison = (await send("/api/sessions", { agent_id: "compare", label: "Comparison fixture" })).session;
    expect(kept.connection_id).toBe("retained");
    expect(fresh.connection_id).toBe("same-name");
    await f.stop();
    f = await start({ ...options, reuseConfig: true });
    const restored = await f.getState();
    expect(restored.sessions[kept.id].connection_id).toBe("retained");
    const reopened = await f.context.newPage();
    await reopened.goto(f.base + "/chat?setup=skip#settings/skills?agent=review");
    await expect(reopened.getByRole("heading", { name: "Review", exact: true })).toBeVisible();
    await expect(reopened.locator('[data-action="skill-toggle"][data-id="assignment-fixture"]')).toHaveAttribute("aria-checked", "true");
    await expect(reopened.getByRole("switch", { name: "visualization" })).toHaveAttribute("aria-checked", "true");
    expect(restored.config.images.connection).toBe("retained");
    await reopened.goto(f.base + "/chat?session=" + kept.id);
    await reopened.locator("#chat-task").fill("Check retained model");
    await reopened.locator("#chat-send").click();
    await expect(reopened.locator("#chat-log")).toContainText("ui harness reply");
    const request = f.modelRequests.find(item => item.stream && item.messages?.some(message => message.content === "Check retained model"));
    expect(request?.model).toBe("retained-model");
    expect(request?.tools?.some(tool => tool.function?.name === "visualization")).toBe(true);
    expect(request?.messages?.find(message => message.role === "system")?.content).toContain("assignment-fixture");
    await reopened.goto(f.base + "/chat?session=" + comparison.id);
    await reopened.locator("#chat-task").fill("Check scoped abilities");
    await reopened.locator("#chat-send").click();
    await expect(reopened.locator("#chat-log")).toContainText("ui harness reply");
    const compare = f.modelRequests.find(item => item.stream && item.messages?.some(message => message.content === "Check scoped abilities"));
    expect(compare?.tools?.some(tool => tool.function?.name === "visualization")).toBe(false);
    expect(compare?.messages?.find(message => message.role === "system")?.content).not.toContain("assignment-fixture");
  } finally { await f.stop(); }
});

test("38q local voice list, sample, persisted choice and missing voice",async()=>{
  const page=await harness.context.newPage();
  try {
    await page.route("**/api/speech/kokoro", route => route.fulfill({ json: { supported: false } }));
    await page.addInitScript(()=>{
      window.samples=[];
      const synth=new EventTarget();
      Object.defineProperty(window,"speechSynthesis",{value:Object.assign(synth,{
        voices:[],getVoices(){return this.voices},cancel(){},
        speak(u){samples.push(u.voice.name);u.onstart();u.onend()}
      })});
      window.SpeechSynthesisUtterance=class{};
    });
    await page.goto(harness.base+"/chat?setup=skip#settings/appearance");
    const trigger=page.locator(".voice-menu > button"), menu=page.locator(".voice-menu .setting-menu");
    await expect(trigger).toHaveText("Windows default");
    const name="Microsoft Zira - English (United States)";
    await page.evaluate(name=>{
      speechSynthesis.voices=[{name:"Online",localService:false},{name,localService:true}];
      speechSynthesis.dispatchEvent(new Event("voiceschanged"));
    },name);
    await expect(menu.locator("strong")).toHaveText(["Windows default",name]);
    await trigger.click();
    await menu.getByText(name).click();
    await expect(trigger).toHaveText(name);
    expect(await page.evaluate(()=>samples)).toEqual([name]);
    await expect.poll(async()=>(await harness.getState()).config.chat.read_aloud_voice).toBe(name);
    await page.goto(harness.base+"/chat?setup=skip&reload=1#settings/appearance");
    await expect(trigger).toHaveText(name+" · missing");
    await page.evaluate(name=>{
      speechSynthesis.voices=[{name,localService:true}];
      speechSynthesis.dispatchEvent(new Event("voiceschanged"));
    },name);
    await expect(trigger).toHaveText(name);
    await inspect38n(page,"voice",".settings-content",".voice-menu > button");
    for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
      await page.setViewportSize({width,height});
      await trigger.click();
      await expect(menu).toBeVisible();
      const box=await menu.boundingBox();
      expect(box.x>=0 && box.y>=0 && box.x+box.width<=width && box.y+box.height<=height).toBe(true);
      if(process.env.PROOF) await page.screenshot({path:join(process.env.PROOF,"choices-"+width+".png")});
      expect.soft(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,".voice-menu .setting-menu"))).toEqual([]);
      await page.keyboard.press("Escape");
    }
    await trigger.click();
    await menu.getByText("Windows default").click();
    await expect(trigger).toHaveText("Windows default");
  } finally {await page.close()}
});

test("39a Kokoro install, preview, removal and Windows fallback", async () => {
  const page = await harness.context.newPage();
  let size = 0, installing = false;
  const spoken = [];
  try {
    await page.route("**/api/speech/kokoro", route => {
      const method = route.request().method();
      if (method === "POST") installing = true;
      if (method === "GET" && installing) { size = 181000000; installing = false; }
      if (method === "DELETE") { size = 0; installing = false; }
      return route.fulfill({ json: { supported: true, size, active: installing, total: 177651574, downloaded: 5000000 } });
    });
    await page.route("**/api/speech/kokoro/speak", route => {
      spoken.push(route.request().postDataJSON());
      return route.fulfill({ contentType: "audio/wav", body: Buffer.from(
        "524946462600000057415645666d74201000000001000100c05d000080bb00000200100064617461020000000000", "hex") });
    });
    await page.goto(harness.base + "/chat?setup=skip#settings/appearance");
    const trigger = page.locator(".voice-menu > button");
    const menu = page.locator(".voice-menu .setting-menu");
    await expect(menu.getByText("Kokoro (natural, runs on this PC)")).toBeAttached();
    await expect(trigger).toHaveText("Windows default");
    await trigger.click();
    await menu.getByText("Kokoro (natural, runs on this PC)").click();
    await expect(page.locator("[data-kokoro-line]")).toHaveText("170 MiB");
    await page.getByRole("button", { name: "Download", exact: true }).click();
    await expect(page.locator("[data-kokoro-line]")).toContainText("Downloading");
    const remove = page.locator("[data-action=kokoro-remove]");
    await expect(remove).toBeVisible();
    await trigger.click();
    await menu.getByText("Kokoro \u00b7 Bella", { exact: true }).click();
    await expect.poll(() => spoken[0]?.voice).toBe("af_bella");
    await expect(trigger).toHaveText("Kokoro \u00b7 Bella");
    await inspect38n(page, "kokoro", ".settings-content", ".setting-row:has([data-kokoro-line])");
    await remove.click();
    await expect(trigger).toHaveText("Windows default");
    await expect(page.getByRole("button", { name: "Download", exact: true })).toBeVisible();
  } finally {
    await page.close();
  }
});

test("39e Advanced Settings stays in the window and scrolls through resize", async () => {
  const page = await harness.context.newPage();
  const panel = page.locator("#settings-page");
  const content = panel.locator(".settings-content");
  try {
    await page.setViewportSize({ width: 950, height: 580 });
    await page.goto(harness.base + "/chat?setup=skip#settings/advanced");
    await expect(panel.getByRole("heading", { name: "About", exact: true })).toBeVisible();
    await expect(panel.getByRole("combobox", { name: "Settings section" })).toBeVisible();
    const measure = async (width, height) => {
      const box = await panel.boundingBox();
      const close = await panel.getByRole("button", { name: "Close", exact: true }).boundingBox();
      const scroll = await content.boundingBox();
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.y).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(width + 1);
      expect(box.y + box.height).toBeLessThanOrEqual(height + 1);
      expect(close.x + close.width).toBeLessThanOrEqual(box.x + box.width);
      expect(scroll.y + scroll.height).toBeLessThanOrEqual(box.y + box.height);
      expect(await content.evaluate(node => node.scrollWidth - node.clientWidth)).toBeLessThanOrEqual(1);
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
      if (process.env.PROOF) await page.screenshot({ path: join(process.env.PROOF, "fit-" + width + ".png") });
    };
    await measure(950, 580);
    await content.evaluate(node => { node.scrollTop = 50; });
    for (const [width, height] of [[304,254],[1280,860],[1920,1080]]) {
      await page.setViewportSize({ width, height });
      await measure(width, height);
      expect(await content.evaluate(node => node.scrollTop)).toBe(await content.evaluate(node => Math.min(50, node.scrollHeight - node.clientHeight)));
    }
    const wide = await panel.boundingBox();
    expect([wide.width, wide.height]).toEqual([1280, 900]);
    await page.setViewportSize({ width: 304, height: 254 });
    const ceiling = content.locator(".setting-row").filter({ has: page.getByText("ceiling", { exact: true }) });
    await ceiling.scrollIntoViewIfNeeded();
    const stack = await ceiling.evaluate(row => {
      const label = row.querySelector("label").getBoundingClientRect();
      const field = row.querySelector("output").getBoundingClientRect();
      const note = row.querySelector(".control-note");
      note.textContent = "Component".repeat(50);
      const notes = note.getBoundingClientRect();
      return field.top >= label.bottom && notes.top >= field.bottom && note.scrollWidth <= note.clientWidth;
    });
    expect(stack).toBe(true);
    await content.evaluate(node => { node.scrollTop = node.scrollHeight; });
    expect(await content.evaluate(node => node.scrollHeight - node.clientHeight - node.scrollTop)).toBeLessThanOrEqual(1);
    await page.keyboard.press("Escape");
    await expect(panel).toBeHidden();
  } finally {
    await page.close();
  }
});


test("39f install model draft finishes one model and opens the prefilled guide otherwise", async () => {
  for (const modelIDs of [["fixture-model"], ["fixture-model", "second-model"], []]) {
    const fresh = await start({
      exe: join(root, "Agent_b.exe"), appRoot: repo, data: await mkdtemp(join(tmpdir(), "agentb-model-setup-")),
      freshSetup: true, reachable: modelIDs.length > 0, modelIDs,
    });
    try {
      const page = await fresh.context.newPage();
      const address = "http://127.0.0.1:" + fresh.modelPort;
      await page.route("**/api/config/install-model", route => route.fulfill({ json: { base_url: address, api_key: "fixture-model-key" } }));
      await page.goto(fresh.base + "/setup");
      if (modelIDs.length === 1) {
        await expect(page).toHaveURL(/\/chat\?session=/);
        await expect(page.locator(".setup-wizard")).toHaveCount(0);
        const config = (await fresh.getState()).config;
        expect(config.connections[0]).toMatchObject({ base_url: address, model: "fixture-model" });
        expect(config.agents[0].model_assignment.connection_id).toBe(config.connections[0].id);
        expect(await readFile(join(fresh.dataRoot, "harness.json"), "utf8")).not.toContain("fixture-model-key");
      } else {
        await expect(page.getByRole("heading", { name: "Set up a model" })).toBeVisible();
        await expect(page.getByLabel("Address")).toHaveValue(address);
        await expect(page.getByLabel("API key")).toHaveValue("fixture-model-key");
        expect((await fresh.getState()).config.connections).toHaveLength(0);
      }
    } finally {
      await fresh.stop();
    }
  }
});

test("395 capture flow Skills row reports a missing folder and keeps Pause", async () => {
  const dir = join(root, "capture-flow-395");
  const source = join(dir, "import", "fixture-capture");
  const folder = join(dir, "missing-scans");
  await mkdir(source, { recursive: true });
  await writeFile(join(source, "SKILL.md"), `---\nname: fixture-capture\ndescription: A fixture capture.\ncapture_flow: Fixture receipts\ncapture_kinds: [image]\ncapture_folder: ${folder}\n---\nFile the fixture.\n`);
  const f = await start({ exe: join(root, "Agent_b.exe"), appRoot: repo, data: dir });
  const page = await f.context.newPage();
  try {
    await page.route("**/api/folder-picker", route => route.fulfill({ json: { path: source } }));
    await page.goto(f.base + "/chat?setup=skip#settings/skills");
    await page.locator('[data-action="skill-add-pick"]').click();
    await page.locator('[data-action="skill-add-confirm"]').click();
    const row = page.locator('[data-capability-id="skill:fixture-capture"]');
    const pause = row.getByRole("switch", { name: "Pause fixture-capture folder watch" });
    await expect(row).toContainText("Capture flow ·");
    await expect(row).toContainText("Folder unavailable. Check the path and permissions.");
    await expect(page.locator('[data-capability-id="skill:ledger"]')).toContainText("Capture flow · phone only");
    await pause.click();
    await expect(pause).toHaveAttribute("aria-checked", "true");
    await page.goto(f.base + "/chat?setup=skip#settings/skills");
    await expect(pause).toHaveAttribute("aria-checked", "true");
    await pause.click();
    await expect(pause).toHaveAttribute("aria-checked", "false");
    for (const [width, height] of [[304, 560], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({width, height});
      await row.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, '[data-capability-id="skill:fixture-capture"]'))).toEqual([]);
      if (process.env.PROOF) await row.screenshot({path: join(process.env.PROOF, `capture-flow-${width}.png`)});
    }
  } finally { await f.stop(); }
});

test("399 Account sign-in, pending join and deletion keep the chat", async () => {
  const page = await harness.context.newPage();
  let state = {};
  const account = { device_state:"approved", email:"someone@example.org", pc:"fixture-pc", relay:{month_bytes:1200,day_bytes:70,day_limit:100}, devices:[{identity:{key_id:"fixture-pc"},name:"Fixture PC",kind:"windows",approved_at:"now"},{identity:{key_id:"fixture-phone"},name:"Fixture phone",kind:"android"}] };
  const actions = [];
  await page.route("**/api/broker/account", async route => {
    if (route.request().method() === "POST") {
      const body=route.request().postDataJSON(); actions.push(body.action);
      if (body.action === "sign-in") state = {challenge:true};
      if (body.action === "verify") state = account;
      if (body.action === "decision") account.devices[1].approved_at = "now";
      if (body.action === "remove") account.devices.pop();
      if (body.action === "delete") state = {};
    }
    await route.fulfill({json:state});
  });
  const capture = async (name, selector) => {
    for (const [width,height] of [[304,580],[1280,860],[1920,1080]]) {
      await page.setViewportSize({width,height});
      const target = page.locator(selector).first();
      await target.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,selector))).toEqual([]);
      if (process.env.PROOF) await page.screenshot({path:join(process.env.PROOF,`${name}-${width}.png`)});
    }
  };
  try {
    await page.goto(harness.base + "/chat?setup=skip#settings/account");
    await expect(page.getByRole("textbox",{name:"Email"})).toBeVisible();
    await capture("account-signed-out", "#settings-page .settings-content");
    await page.getByRole("textbox",{name:"Email"}).fill("someone@example.org");
    await page.getByRole("button",{name:"Send code"}).click();
    await page.getByRole("textbox",{name:"Code"}).fill("024680");
    await page.getByRole("button",{name:"Sign in",exact:true}).click();
    await expect(page.locator("#settings-page")).toContainText("1,200 bytes");
    await capture("account-signed-in", "#settings-page .settings-content");
    await toggleSettings(page);
    const joinCard = page.locator(".account-join");
    await expect(joinCard).toContainText("Fixture phone (android) wants to join your account");
    await capture("account-join", ".account-join");
    await joinCard.getByRole("button",{name:"Allow"}).click();
    await expect(joinCard).toBeHidden();
    await page.goto(harness.base + "/chat?setup=skip#settings/account");
    await page.getByRole("button",{name:"Remove",exact:true}).click();
    await expect(page.locator("#settings-page")).not.toContainText("Fixture phone");
    await page.getByRole("button",{name:"Delete account",exact:true}).click();
    const confirmation=page.getByRole("dialog",{name:"Confirm"});
    await expect(confirmation).toContainText("Chats and files stay on each device");
    await confirmation.getByRole("button",{name:"Delete account",exact:true}).click();
    await expect(page.getByRole("textbox",{name:"Email"})).toBeVisible();
    expect(actions).toEqual(["sign-in","verify","decision","remove","delete"]);
  } finally { await page.close(); }
});

test("3ba retired identity controls are absent and folder approvals remain", async ({}, testInfo) => {
  const page = await harness.context.newPage();
  try {
    for (const [width, height] of [[390, 720], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      for (const section of ["permissions", "advanced"]) {
        await page.goto(harness.base + "/chat?setup=skip#settings/" + section);
        const content = page.locator("#settings-page .settings-content");
        await expect(content).toBeVisible();
        await expect(content.locator('[data-action="operator-context"], [data-action="service-identity-toggle"], [data-action="setup-service-account"]')).toHaveCount(0);
        if (section === "permissions") {
          await expect(content.locator('[data-action="untrusted-operator-toggle"]')).toBeVisible();
          await expect(content.locator('[data-action="trusted-folder-add"]')).toBeVisible();
        } else {
          await expect(content.getByRole("switch", { name: "Quick check before confirmations" })).toBeVisible();
        }
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
        await page.screenshot({ path: testInfo.outputPath(section + "-" + width + ".png") });
      }
    }
  } finally { await page.close(); }
});

test("3bb folder is chosen at creation and fixed once the chat exists", async ({}, testInfo) => {
  const page = await harness.context.newPage();
  const folder = join(root, "3bb-picked-folder");
  await mkdir(folder, {recursive:true});
  const headers = {"X-AgentB-Mutation-Token": harness.mutationToken};
  try {
    await page.goto(harness.base + "/chat?setup=skip");
    const initial = await harness.getState();
    for (const item of Object.values(initial.sessions)) {
      await page.request.post(harness.base + "/api/sessions/" + item.id + "/close", {data:{},headers});
      expect((await page.request.delete(harness.base + "/api/sessions/" + item.id, {headers})).ok()).toBe(true);
    }
    await page.reload();
    const registered = await page.request.post(harness.base + "/api/repositories", {data:{path:folder},headers});
    expect(registered.ok()).toBe(true);
    const chooser = page.locator(".chat-folder-draft");
    await expect(chooser).toBeVisible();
    await chooser.click();
    await page.getByRole("button", {name:/3bb-picked-folder/}).click();
    await expect(chooser).toHaveAttribute("title", folder);
    await page.screenshot({path:testInfo.outputPath("new-chat-folder.png")});
    await page.locator("#chat-task").fill("Reply with a short greeting.");
    await page.locator("#chat-task").press("Enter");
    const label = page.locator(".chat-folder-fixed");
    await expect(label).toHaveAttribute("title", folder);
    await expect(label).toBeVisible();
    await label.click();
    await expect(page.locator(".chat-folder-menu")).toBeVisible();
    await expect(page.getByRole("button",{name:"Move chat to folder…"})).toBeVisible();
    await expect(page.getByRole("button",{name:"New chat in this folder"})).toBeVisible();
    await expect(page.getByRole("button",{name:"Open folder in Explorer"})).toBeVisible();
    await expect(page.getByRole("button",{name:"Copy folder path"})).toHaveCount(0);
    await page.screenshot({path:testInfo.outputPath("3bm-folder.png")});
    await page.keyboard.press("Escape");
    await expect(page.locator(".chat-folder-menu")).toBeHidden();
    const permissions=page.locator(".chat-permission-choice");
    await expect(permissions).toHaveText("Permissions · Ask");
    await expect(page.locator(".chat-thinking-choice")).toBeHidden(); // item 3by: a model with no thinking control shows no item
    await page.screenshot({path:testInfo.outputPath("3bm-ask.png")});
    await permissions.click();
    await expect(permissions).toHaveText("Permissions · Skip");
    await expect(label).not.toContainText("skip");
    await expect(page.locator(".shell-app-robot")).toHaveClass(/permission-skip/);
    await expect(page.locator(".chat-list-title .permission-skip")).toHaveCount(0);
    await page.screenshot({path:testInfo.outputPath("3bm-skip.png")});
    for(const width of [304,1280,1920]){
      await page.setViewportSize({width,height:width===304?254:860});
      if(width===304)await page.evaluate(()=>{document.body.classList.add("chat-list-hidden");document.body.classList.remove("chat-list-visible");document.querySelector(".chat-list-panel").hidden=true;document.querySelector(".chat-list-handle").hidden=false;});
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,".chat-folder-choices"))).toEqual([]);
      await page.screenshot({path:testInfo.outputPath(`3bm-skip-${width}.png`)});
    }
    await page.setViewportSize({width:1280,height:860});

    await permissions.click();
    await expect(permissions).toHaveText("Permissions · Ask");
    await page.screenshot({path:testInfo.outputPath("existing-chat-folder.png")});
    await expect(page.locator("#chat-log")).toContainText("ui harness reply");
    const group=await page.request.post(harness.base+"/api/chats/tree",{data:{action:"category-create",name:"3bm-moved"},headers});
    expect(group.ok()).toBe(true);
    await label.click();
    await page.getByRole("button",{name:"Move chat to folder…"}).click();
    await page.getByRole("button",{name:"3bm-moved",exact:true}).click();
    await expect.poll(async()=>{const tree=await page.request.get(harness.base+"/api/chats/tree");const value=await tree.json();const category=value.categories.find(item=>item.name==="3bm-moved");return value.chats.some(chat=>chat.categories?.includes(category?.id));}).toBe(true);
    await expect(label).toHaveAttribute("title",folder);
    const state = await harness.getState();
    const session = Object.values(state.sessions).find(s => (s.workspace_dir || s.workspace)?.toLowerCase() === folder.toLowerCase());
    expect(session).toBeTruthy();
    for (const method of ["GET","POST"]) {
      const refused = await page.request.fetch(harness.base + "/api/sessions/" + session.id + "/folder",{method,headers,...(method==="POST"?{data:{path:""}}:{})});
      expect(refused.status()).toBe(404);
    }
  } finally { await page.close(); }
});

test("3bn Contained setting saves once and the chat shows corporate permissions", async ({},testInfo)=>{
  const f=await start({exe:join(root,"Agent_b.exe"),appRoot:repo,data:join(root,"data-3bn")});
  const page=await f.context.newPage({viewport:{width:1280,height:860}});
  let enabled=false,saves=0,locked=false;
  const policy=()=>({windows:true,enabled,locked,modes:enabled?["ask","skip","contained"]:["ask","skip"],policy_contained:locked,unavailable:""});
  await page.route("**/api/config/permissions",async route=>{
    if(route.request().method()==="POST"){enabled=route.request().postDataJSON().enabled;saves++;}
    await route.fulfill({json:policy()});
  });
  try{
    await page.goto(f.base+"/chat#settings/permissions");
    const toggle=page.getByRole("switch",{name:"Contained mode"});
    // item 3bo: the page reads top to bottom in one order, in the fixed words
    await expect(toggle).toBeVisible();
    const order=["New chats start on","Contained mode","Ask about","Ask after reading web pages or files from outside","Ask before using a stored login","Folder access (includes subfolders)","Always allowed","Command limits"];
    const text=await page.locator(".settings-group").first().innerText();
    expect(order.map(label=>text.indexOf(label))).toEqual(order.map(label=>text.indexOf(label)).toSorted((a,b)=>a-b));
    expect(order.every(label=>text.includes(label))).toBe(true);
    expect(text).not.toMatch(/boundary|approval mode|remembered|operator/i);
    await page.screenshot({path:testInfo.outputPath("3bo-permissions.png"),fullPage:true});
    await expect(toggle).toHaveAttribute("aria-checked","false");
    await toggle.click();
    await expect(toggle).toHaveAttribute("aria-checked","true");
    expect(saves).toBe(0);
    await page.locator('[data-action="settings-save"]').click();
    await expect.poll(()=>saves).toBe(1);
    await expect(toggle).toHaveAttribute("aria-checked","true");
    for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
      await page.setViewportSize({width,height});
      await toggle.scrollIntoViewIfNeeded();
      await page.screenshot({path:testInfo.outputPath(`3bn-settings-${width}.png`)});
    }
    await page.setViewportSize({width:1280,height:860});
    await page.getByTitle("Close").click();
    await page.locator("#chat-task").fill("Reply with a short greeting.");
    await page.locator("#chat-task").press("Enter");
    await expect(page.locator("#chat-log")).toContainText("ui harness reply");
    await expect(page.locator(".chat-permission-choice")).toHaveText("Permissions · Ask");
    await page.screenshot({path:testInfo.outputPath("3bn-ask.png")});
    await page.locator(".chat-permission-choice").click();
    await expect(page.locator(".chat-permission-choice")).toHaveText("Permissions · Skip");
    await page.screenshot({path:testInfo.outputPath("3bn-skip.png")});
    const state=await f.getState();
    const session=Object.values(state.sessions).find(item=>!item.closed);
    expect(session).toBeTruthy();
    await page.route("**/api/state**",async route=>{
      const response=await route.fetch();
      const value=await response.json();
      for(const item of Object.values(value.sessions||{}))item.permissions="contained";
      await route.fulfill({response,json:value});
    });
    await page.goto(f.base+"/chat?session="+encodeURIComponent(session.id));
    const permission=page.locator(".chat-permission-choice");
    await expect(permission).toHaveText("Permissions · Contained");
    await expect(permission.locator(".permission-contained")).toBeVisible();
    for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
      await page.setViewportSize({width,height});
      if(width===304)await page.evaluate(()=>{document.body.classList.add("chat-list-hidden");document.body.classList.remove("chat-list-visible");document.querySelector(".chat-list-panel").hidden=true;document.querySelector(".chat-list-handle").hidden=false;});
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot,".chat-folder-choices"))).toEqual([]);
      await page.screenshot({path:testInfo.outputPath(`3bn-contained-${width}.png`)});
    }
    locked=true;
    await page.evaluate(()=>document.dispatchEvent(new CustomEvent("permissions.changed")));
    await expect(permission).toBeDisabled();
  }finally{await page.close();await f.stop();}
});
