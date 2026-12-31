// Item 36g: the window's upper left. The real app with the stand-in model, headless.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/upper-left-acceptance.mjs
import assert from "node:assert/strict";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "./layout-gate.mjs";
import { start, sleep } from "./ui-harness.mjs";
import { decodePNG } from "./png.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const SIZES = [{ name: "304x254", width: 304, height: 254, scale: 1 }, { name: "1280x860", width: 1280, height: 860, scale: 1 }, { name: "1920x1080", width: 1920, height: 1080, scale: 1 }, { name: "1280x860 at 175%", width: 1280, height: 860, scale: 1.75 }];
let harness;
before(async () => {
  const data = join(await mkdtemp(join(tmpdir(), "agentb-36g-")), "data");
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data, viewport: { width: 1280, height: 860 } });
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-task").fill("hello");
  await page.locator("#chat-task").press("Enter");
  await page.locator(".chat-entry.chat-agent").first().waitFor({ timeout: 15000 });
  await page.close();
});
after(async () => { await harness?.stop(); });

const openAt = async (size, panel = { width: 240, hidden: false }) => {
  const context = await harness.browser.newContext({ storageState: await harness.context.storageState(), viewport: { width: size.width, height: size.height }, deviceScaleFactor: size.scale });
  const page = await context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.evaluate((value) => localStorage.setItem("agentb.chat-list", JSON.stringify(value)), panel);
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  if (!panel.hidden) await page.locator(".chat-list-row .chat-list-name").first().click().catch(() => {});
  await page.mouse.move(size.width - 5, size.height - 5);
  await sleep(600);
  return { page, close: () => context.close() };
};
const box = (page, selector) => page.locator(selector).first().evaluate((node) => { const b = node.getBoundingClientRect(); return { left: b.left, top: b.top, right: b.right, bottom: b.bottom, width: b.width, height: b.height }; });

test("his placements stay where he put them: the robot head, the menu that leads to Settings, New chat (36g check 4)", async () => {
  for (const size of SIZES) {
    const { page, close } = await openAt(size);
    const header = await box(page, ".app-shell");
    const robot = await box(page, ".shell-app-robot");
    assert.ok(robot.left <= 8 && robot.top >= header.top && robot.bottom <= header.bottom, `${size.name}: the robot head is first in the top bar's upper left`);
    const plus = await box(page, ".chat-list-new");
    const list = await box(page, ".chat-list-panel");
    const search = await box(page, ".chat-list-search");
    assert.ok(plus.left <= list.left + 8 && plus.top >= list.top && plus.bottom <= list.top + 32);
    assert.ok(search.left >= plus.right - 1 && plus.top === search.top);
    await page.getByRole("button", {name:"File",exact:true}).click();
    await page.getByRole("menuitem", {name:"Settings…",exact:true}).waitFor();
    await page.getByRole("menuitem", {name:"View all chats",exact:true}).waitFor();
    if (await page.getByRole("menuitem", {name:"New category",exact:true}).count()) throw new Error("The File menu still offers named categories");
    await page.keyboard.press("Escape");
    await close();
  }
});

// Items 382 and 3cf: the mark's ink -- what is drawn, not its box -- is centred between the window's
// edge and File, 1px above the bar's middle, at 100% and 150%, idle and running, list open or hidden.
test("the mark in the upper left is centred in its slot and level with the menu words (3cf)", async () => {
  for (const scale of [1, 1.5]) for (const hidden of [false, true]) for (const state of ["idle", "running"]) {
    const { page, close } = await openAt({ width: 1280, height: 860, scale }, { width: 240, hidden });
    await page.emulateMedia({ reducedMotion: "reduce" });
    if (state === "running") await page.locator(".shell-app-robot").evaluate((node) => node.classList.replace("idle", "running"));
    const bar = await box(page, ".app-shell"), robot = await box(page, ".shell-app-robot"), file = await box(page, ".app-menu-trigger");
    const png = decodePNG(await page.screenshot({ clip: { x: 0, y: bar.top, width: robot.right + 8, height: bar.height } }));
    const at = (x, y) => png.data.subarray((y * png.width + x) * 4, (y * png.width + x) * 4 + 3);
    const [left, right] = [Math.floor(robot.left * scale) - 1, Math.ceil(robot.right * scale) + 1];
    const ink = { left: Infinity, top: Infinity, right: -1, bottom: -1 };
    for (let y = Math.floor((robot.top - bar.top) * scale) - 3; y < Math.ceil((robot.bottom - bar.top) * scale) + 3; y++) {
      const ground = at(right + 1, y);
      for (let x = left; x < right; x++) if (at(x, y).reduce((sum, value, index) => sum + Math.abs(value - ground[index]), 0) > 24) Object.assign(ink, { left: Math.min(ink.left, x), right: Math.max(ink.right, x + 1), top: Math.min(ink.top, y), bottom: Math.max(ink.bottom, y + 1) });
    }
    const where = `${scale * 100}%, list ${hidden ? "hidden" : "open"}, ${state}`;
    assert.ok(Math.abs((ink.top + ink.bottom) / 2 - (bar.height / 2 - 1) * scale) <= 1, `${where}: the mark's ink ${JSON.stringify(ink)} is level with the menu words in the ${bar.height * scale}px bar`);
    assert.ok(Math.abs((ink.left + ink.right) / 2 - file.left / 2 * scale) <= 1, `${where}: the mark's ink ${JSON.stringify(ink)} is centred before File at ${file.left / 2 * scale}`);
    await close();
  }
});

// The area's elements: every one is on item 353's list or in item 34b.
const AREA = ["robot head", "File", "Edit", "Help", "chat title", "New chat", "Choose folder", "Search chats", "Scheduled chats", "Archived chats", "Captures", "Chats folder", "chat row", "View all", "list edge", "Pinned"];
test("the upper left holds only what item 353's list and item 34b name (36g check 5)", async () => {
  const { page, close } = await openAt(SIZES[1]);
  const found = await page.evaluate(() => {
    const named = [];
    const nameOf = (node) => node.matches(".shell-app-robot") ? "robot head" : node.matches(".app-menu-trigger") ? node.textContent.trim()
      : node.matches(".shell-chat-title") ? "chat title" : node.matches(".chat-list-new") ? "New chat"
      : node.matches(".chat-list-folder-picker") ? "Choose folder" : node.matches(".chat-list-primary-action") ? node.getAttribute("aria-label")
      : node.matches('.chat-list-folder[data-folder="default"] > summary') ? "Chats folder" : node.matches("[data-category=pinned] > summary") ? "Pinned"
      : node.matches(".chat-list-name") ? "chat row" : node.matches(".chat-list-more") ? "row menu" : node.matches(".chat-list-view-all") ? "View all" : node.matches(".chat-list-resize") ? "list edge" : `unlisted ${node.tagName.toLowerCase()}.${node.className}`;
    const bottom = Math.max(120, document.querySelector(".chat-list-view-all").getBoundingClientRect().bottom);
    for (const node of document.querySelectorAll(".app-shell .shell-left *, .chat-list-panel *")) {
      const b = node.getBoundingClientRect();
      if (!b.width || !b.height || b.left >= 420 || b.top >= bottom || !node.checkVisibility({ visibilityProperty: true })) continue;
      if (!node.matches("button, summary, [role=separator], .shell-app-robot, .shell-chat-title")) continue;
      named.push(nameOf(node));
    }
    return [...new Set(named)];
  });
  assert.deepEqual(found.filter((name) => !AREA.includes(name)), [], `unlisted: ${found.join(", ")}`);
  for (const name of ["robot head", "File", "Edit", "Help", "New chat", "Search chats", "Chats folder", "chat row", "View all"]) assert.ok(found.includes(name), `${name} is there`);
  await close();
});

test("the upper left passes the layout measurement in every state at every size, nothing under 24px (36g check 2)", async () => {
  const states = [
    ["list open", { width: 240, hidden: false }, null],
    ["list hidden", { width: 240, hidden: true }, null],
    ["File open", { width: 240, hidden: false }, async (page) => { await page.locator(".app-menu-trigger", { hasText: "File" }).click(); await sleep(200); }],
  ];
  for (const size of SIZES) for (const [state, panel, act] of states) {
    const { page, close } = await openAt(size, panel);
    if (act) await act(page);
    for (const root of [".app-shell", ".chat-list-panel"]) {
      if (!await page.locator(root).first().isVisible()) continue;
      const failures = auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, root));
      assert.deepEqual(failures, [], `${size.name}, ${state}, ${root}`);
    }
    const small = await page.evaluate(() => [...document.querySelectorAll(".app-shell button, .chat-list-panel button, .chat-list-panel summary, .app-menu button")]
      .filter((node) => node.checkVisibility() && node.getBoundingClientRect().width > 0)
      .map((node) => { const b = node.getBoundingClientRect(); return { name: node.getAttribute("aria-label") || node.textContent.trim().slice(0, 30) || node.className, width: b.width, height: b.height, top: b.top, left: b.left }; })
      .filter((item) => item.top < innerHeight / 2 && item.left < innerWidth / 2 && (item.width < 23.5 || item.height < 23.5)));
    assert.deepEqual(small, [], `${size.name}, ${state}: controls under 24px`);
    await close();
  }
});

test("File, Edit and Help: Settings opens, paste never sends, the last reply copies, one menu at a time (36g, 34b checks 2 and 4)", async () => {
  await harness.context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: harness.base });
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator(".chat-list-row .chat-list-name").first().click();
  await page.locator(".chat-entry.chat-agent").first().waitFor();
  const file = page.locator(".app-menu-trigger", { hasText: "File" }), edit = page.locator(".app-menu-trigger", { hasText: "Edit" }), help = page.locator(".app-menu-trigger", { hasText: "Help" });
  await file.click();
  assert.equal(await page.locator(".app-menu:not([hidden])").count(), 1);
  await edit.click();
  assert.equal(await page.locator(".app-menu:not([hidden])").count(), 1, "one menu open at a time");
  assert.equal(await page.locator(".app-menu[aria-label=Edit]:not([hidden])").count(), 1);
  await page.keyboard.press("Escape");
  assert.equal(await page.locator(".app-menu:not([hidden])").count(), 0, "Escape closes it");
  // Copy last response
  await edit.click();
  await page.locator(".app-menu[aria-label=Edit]").getByRole("menuitem", { name: "Copy last response" }).click();
  assert.match(await page.evaluate(() => navigator.clipboard.readText()), /ui harness reply/);
  // Paste puts text in the message box and does not send it
  await page.evaluate(() => navigator.clipboard.writeText("pasted words"));
  const sent = await page.locator(".chat-entry.chat-user").count();
  await page.locator("#chat-task").focus();
  await edit.click();
  await page.locator(".app-menu[aria-label=Edit]").getByRole("menuitem", { name: "Paste" }).click();
  await sleep(300);
  assert.equal(await page.locator("#chat-task").inputValue(), "pasted words");
  assert.equal(await page.locator(".chat-entry.chat-user").count(), sent, "paste never sends");
  // the arrow keys move through a menu
  await help.click();
  await page.keyboard.press("ArrowDown");
  assert.equal(await page.evaluate(() => document.activeElement?.textContent), "Keyboard shortcuts");
  await page.keyboard.press("Enter");
  await page.locator("dialog.command-card", { hasText: "Keyboard shortcuts" }).waitFor();
  await page.keyboard.press("Escape");
  await page.locator("dialog.command-card").waitFor({ state: "detached" });
  // Settings from File
  await file.click();
  await page.locator(".app-menu[aria-label=File]").getByRole("menuitem", { name: "Settings…" }).click();
  await page.locator("#settings-page").waitFor({ state: "visible" });
  await page.close();
});

test("deleting a chat asks one centred question, Cancel first (36g, 34b check 6)", async () => {
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator(".chat-list-row").first().hover();
  await page.locator(".chat-list-more").first().click();
  await page.locator(".chat-list-row-menu").getByRole("button", { name: "Delete", exact: true }).click();
  const dialog = page.locator("dialog.command-card");
  await dialog.waitFor();
  assert.equal(await dialog.locator(".command-say").textContent(), "Delete this chat permanently?");
  assert.equal(await dialog.locator(".approval-command").textContent(), "Memory notes from this chat are kept.");
  assert.equal(await page.evaluate(() => document.activeElement?.textContent), "Cancel");
  const b = await box(page, "dialog.command-card"), view = page.viewportSize();
  assert.ok(Math.abs(b.left + b.width / 2 - view.width / 2) <= 1 && Math.abs(b.top + b.height / 2 - view.height / 2) <= 1, "centred in the window");
  await page.mouse.click(4, 200);
  await dialog.waitFor({ state: "detached" });
  assert.equal(await page.locator("dialog.command-card").count(), 0, "a click outside cancels");
  assert.equal(await page.locator(".chat-list-row").count() > 0, true, "nothing was deleted");
  await page.close();
});

test("an empty chat shows the mark and its saying above the message box, kept across a visit away, gone once it starts (36g, 34b check 3)", async () => {
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator(".chat-list-new").click();
  const welcome = page.locator(".chat-composer > .chat-welcome");
  await welcome.waitFor();
  const saying = await welcome.locator(".chat-welcome-line").textContent();
  assert.ok(saying.length > 0);
  const mark = await box(page, ".chat-welcome"), input = await box(page, ".chat-input-wrap");
  assert.ok(mark.bottom <= input.top + 0.5, "it sits above the message box");
  // item 38h: the mark is "agent_B", five lowercase letters then the B, its underscore on the B's foot
  const word = await box(page, ".chat-welcome-mark"), letters = await page.locator(".chat-welcome-letter").count();
  assert.deepEqual([Math.round(word.width), Math.round(word.height), letters], [224, 68, 6], "agent_B at the B's size");
  const [b, bar] = await Promise.all([".chat-welcome-letter >> nth=5", ".chat-welcome-signal"].map((selector) => box(page, selector)));
  assert.ok(bar.left < b.left && bar.right > b.left && bar.top < b.bottom && bar.bottom > b.top + b.height * 0.8, "the underscore covers the foot of the B");
  const fresh = page.url();
  await page.locator(".chat-list-row .chat-list-name", { hasText: "ui harness reply" }).first().click().catch(() => {});
  await sleep(500);
  await page.goto(fresh, { waitUntil: "domcontentloaded" }); await sleep(800);
  if (await welcome.count()) assert.equal(await welcome.locator(".chat-welcome-line").textContent(), saying, "the same saying when he comes back");
  await page.locator("#chat-task").fill("hello");
  await page.locator("#chat-task").press("Enter");
  await page.locator(".chat-entry.chat-user").first().waitFor();
  assert.equal(await page.locator(".chat-welcome").count(), 0, "gone once the chat starts");
  await page.close();
});

test("394 chat file location by id in both menus", async () => {
  const page=await harness.context.newPage();
  page.setDefaultTimeout(4500);
  let posted;
  await page.route("**/api/open-folder/chat",route=>{
    posted=route.request().postDataJSON();
    return route.fulfill({status:404,json:{error:"Folder not found: Sample"}});
  });
  await page.goto(harness.base+"/chat?setup=skip");
  for(const {width,height} of SIZES.slice(0,3)){
    await page.setViewportSize({width,height});
    for(const window of [false,true]){
      if(window) await page.locator(".chat-list-view-all").click();
      const row=page.locator(window?".chats-window-row":".chat-list-row").first();
      await row.hover();
      await row.locator(window?".chats-window-more":".chat-list-more").click();
      const menu=row.locator(".chat-list-row-menu");
      const labels=await menu.locator(":scope > button").allTextContents();
      assert.equal(labels[labels.indexOf("Rename")+1],"Open file location");
      const box=await menu.boundingBox();
      assert.ok(box.x>=0 && box.y>=0 && box.x+box.width<=width+1 && box.y+box.height<=height+1,JSON.stringify(box));
      if(process.env.PROOF)await page.screenshot({path:join(process.env.PROOF,(window?"chats":"row")+"-"+width+".png")});
      await menu.getByText("Open file location").click();
      await menu.getByText("Folder not found: Sample").waitFor();
      assert.deepEqual(posted,{session_id:await row.getAttribute("data-session")});
      await page.keyboard.press("Escape");
      if(window)await page.getByLabel("Close Chats").click();
    }
  }
  const row=page.locator(".chat-list-row").first();
  await row.hover();
  await row.locator(".chat-list-more").click();
  await row.getByRole("button",{name:"Archive",exact:true}).click();
  await row.waitFor({state:"hidden"});
  await page.locator(".chat-list-view-all").click();
  await page.getByRole("button",{name:"Archived 1"}).click();
  const archived=page.locator(".chats-window-row").first();
  await archived.hover();
  await archived.locator(".chats-window-more").click();
  assert.deepEqual(await archived.locator(".chat-list-row-menu button").allTextContents(),["Restore","Open file location","Delete"]);
  await page.close();
});
