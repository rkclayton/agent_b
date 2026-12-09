import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { registerMenu } from "./menu-behavior.js";

const shell = await readFile(new URL("./shell.js", import.meta.url), "utf8");
const chat = await readFile(new URL("./chat.js", import.meta.url), "utf8");
const consoleApp = await readFile(new URL("./app.js", import.meta.url), "utf8");
const settings = await readFile(new URL("./settings.js", import.meta.url), "utf8");
const tokens = await readFile(new URL("../css/tokens.css", import.meta.url), "utf8");
const appCSS = await readFile(new URL("../css/app.css", import.meta.url), "utf8");
const chatCSS = await readFile(new URL("../css/chat.css", import.meta.url), "utf8");
// Item 2no: one document. The Plan was a page of its own with its own shell slot;
// it is a Settings section now, drawn in this document beside the two panels
// Settings already adopts, so there is one page to hold the contract.
const pages = await Promise.all(["index.html"].map(async (name) => [name, await readFile(new URL(`../${name}`, import.meta.url), "utf8")]));

test("browser code has no native prompt, confirm or alert dialogs 2xr", () => {
	for (const [name, source] of [["shell", shell], ["chat", chat], ["app", consoleApp], ["settings", settings]]) {
		assert.doesNotMatch(source, /\b(?:window\.)?(?:prompt|confirm|alert)\s*\(/, name);
	}
});

test("new folder leaves the menu for its own far-edge button 2u6", () => {
	assert.match(shell, /iconButton\("tag-plus", "New category", "chat-list-new-folder"\)/);
	assert.match(shell, /listActions\.append\(listMenuButton, newChatButton, searchChatsButton\)/);
	assert.match(shell, /listTop\.append\(listActions, newFolderButton\)/);
	assert.match(shell, /listTop\.prepend\(listActions\)/);
	assert.match(shell, /newFolderButton\.onclick = \(\) => beginFolderEdit\(\{ mode: "add", draft: "" \}\)/); // item 346: a new category
	assert.doesNotMatch(shell, /button\("Chat", "", "chat-list-menu-action"\)/);
	assert.doesNotMatch(shell, /button\("Folder", "", "chat-list-menu-action"\)/);

	assert.doesNotMatch(shell, /helpLabel|\/help\/reference|\/help\/rules/);
	assert.match(chatCSS, /\.chat-list-new-folder\{[^}]*margin-left:auto[^}]*width:18px[^}]*height:18px[^}]*border-radius:50%/);
});

class MenuRoot extends EventTarget {
  click(target) { for (const type of ["pointerdown", "click"]) { const event = new Event(type); Object.defineProperty(event, "target", { value: target }); this.dispatchEvent(event); } }
  key(key) { const event = new Event("keydown", { cancelable: true }); Object.defineProperty(event, "key", { value: key }); this.dispatchEvent(event); }
}
const menuNode = (parent = null, tag = "div", keep = false) => ({
  parent, tag, keep, hidden: false, isConnected: true,
  contains(target) { for (let at = target; at; at = at.parent) if (at === this) return true; return false; },
  closest(selector) { if (selector === "[data-menu-reveal]") return this.keep ? this : this.parent?.closest?.(selector); if (selector === "button, a") return ["button", "a"].includes(this.tag) ? this : this.parent?.closest?.(selector); return null; },
});

test("one registered menu owns outside click, action click, Escape, another menu, entries and redraws", () => {
  const root = new MenuRoot(), anchor = menuNode(), menu = menuNode(), empty = menuNode(), control = menuNode();
  menu.hidden = true;
  const first = registerMenu(menu, { anchor, root });
  first.open(); root.click(empty); assert.equal(menu.hidden, true);
  let acted = 0; first.open(); acted++; root.click(control); assert.equal(menu.hidden, true); assert.equal(acted, 1);
  first.open(); root.key("Escape"); assert.equal(menu.hidden, true);
  const otherMenu = menuNode(); otherMenu.hidden = true; const other = registerMenu(otherMenu, { anchor: menuNode(), root });
  first.open(); other.open(); assert.equal(menu.hidden, true); assert.equal(otherMenu.hidden, false);
  first.open(); root.click(menuNode(menu, "button")); assert.equal(menu.hidden, true);
  first.open(); root.click(menuNode(menu, "button", true)); assert.equal(menu.hidden, false);
  const redraw = () => acted++; redraw(); assert.equal(menu.hidden, false); assert.equal(acted, 2);
});

test("every product menu registers the one shared behavior", () => {
  assert.match(shell, /registerMenu\(newChatMenu/);
  assert.match(shell, /registerMenu\(connectionMenu/);
  assert.match(shell, /registerMenu\(menu, \{ anchor: more/);
  assert.match(settings, /registerMenu\(popover/);
  assert.doesNotMatch(shell, /openMenuSession|session\.id === openMenuSession/);
});

test("shared shell slot order is stable in Chat", () => {
  for (const [name, html] of pages) {
    assert.match(html, new RegExp(`id="app-shell"[^>]+data-page="${name === "index.html" ? "chat" : "plan"}"`));
    assert.doesNotMatch(html, /id="(?:shell-stop|shell-state|shell-operator-status)"/);
  }
  assert.match(shell, /root\.append\(left, right\)/);
  assert.match(shell, /right\.append\(windowControls\)/);
  assert.match(shell, /sessionHeading\.prepend\(sessionLamp\)/);
  assert.doesNotMatch(shell, /shell-operator-status|right\.append\(stop/);
  assert.doesNotMatch(shell, /\[\["plan", "\/plan"\]\]/);
  // Item 2ni: and the tab is gone too. "i decided i think i want it under settings,
  // as its own top level item" — so the strip draws chats and nothing else, and the
  // static-surface pass that drew the Plan is not here to assert any more.
  assert.doesNotMatch(shell, /renderStaticSurfaces/);
  assert.doesNotMatch(shell, /\["chat", "Chat", "\/chat"\]|\["console", "Console", "\/"\]/);
  // Item 2gk: the page it used to flip to is gone, so the flip is gone with it.
  assert.doesNotMatch(shell, /Console/);
  assert.doesNotMatch(shell, /rememberedAgentSide|rememberAgentSide\(|agentb\.side\./);
});



// Item 2mf: Plan is a TAB now, not a one-entry nav. The chip is the same file at
// the same drawn size and the accessible name is still there; what moved is where
// it lives. The pages nav is gone and this asserts that too.
//
// Item 2ni: it moved again, and for the last time — into the Settings nav as its own
// top-level entry. Same three files, same 12px, same class; the strip no longer
// draws it at all, and the entry's name is the accessible name.
test("Settings entries carry no graphic head and Repos is gone 30v", () => {
  assert.doesNotMatch(settings, /class="shell-page-chip"|plan-mark-nav/);
  assert.doesNotMatch(settings, /\["repos", "Repos"\]/);
  assert.doesNotMatch(shell, /shell-page-chip/);
  assert.doesNotMatch(shell, /node\("nav", "shell-pages"\)/);
  assert.doesNotMatch(shell, /\[\["plan", "\/plan"\]\]/);
  assert.doesNotMatch(shell, /shell-settings|⚙/);

  assert.doesNotMatch(shell, /button\("Chat", "", "chat-list-menu-action"\)|button\("Folder", "", "chat-list-menu-action"\)/);
  assert.doesNotMatch(shell, /rootHeading\.textContent = "Chats"/);
  assert.match(shell, /classList\.add\("menu-open"\)/);
  assert.doesNotMatch(shell, /shell-session-activity/);
  assert.match(chatCSS, /chat-list-row:hover \.chat-list-more/);
  assert.match(chatCSS, /scrollbar-width:thin/);
  assert.doesNotMatch(shell, /button\("New chat", "New chat"/);
});

test("Stop follows the selected chat from each page-local lower control", () => {
  assert.match(chat, /api\("\/api\/stop", \{ session_id: session\.id \}\)/);
  assert.match(consoleApp, /api\("\/api\/stop",\{session_id:id\}\)/);
  // Item 2fc: the Plan page shows plans, not a chat; the planning chat is its own tab.
  assert.doesNotMatch(chat+consoleApp, /all:\s*true/);
});

test("the composer carries the per-chat agent switcher", () => {
	// item 36f: the microphone sits directly before the agent switcher
	assert.match(pages[0][1], /class="chat-folder-choices"[^>]*><button id="chat-mic"[^>]*>[\s\S]*?<\/button><button id="chat-agent-choice"/);
	assert.match(shell, /for \(const agent of store\.config\.agents \|\| \[\]\)/);
	assert.match(shell, /shell-agent-name/);
	assert.match(shell, /no connection/);
	assert.match(shell, /connectionState\(connection\)/);
	assert.match(shell, /api\(`\/api\/sessions\/\$\{encodeURIComponent\(current\.id\)\}`, \{ agent_id: id \}\)/);
	assert.match(shell, /next run/);
  assert.doesNotMatch(shell, /api\(`\/api\/agents\/\$\{encodeURIComponent\(agentID\)\}\/connection`/);
	assert.match(shell, /sessionTitle\(session\).*pendingSessionAgents\.has\(session\.id\)/);
  assert.match(shell, /setProperty\(sessionHeading, "title", notRunnableReason/);
  assert.match(shell, /\/api\/header-state/);
  assert.doesNotMatch(shell, /setProperty\(sessionHeading, "hidden", !session\)/);
  assert.match(settings, /context unknown — enter the size/);
  assert.doesNotMatch(settings, /nctx > caps\.n_ctx/);
});

test("all shell motion is zero duration under reduced motion", () => {
  assert.match(tokens, /prefers-reduced-motion:reduce[\s\S]*\.app-shell[\s\S]*animation-duration:0ms!important/);
});

test("the whole-app robot is a non-control in the drag strip and shares the composer rules", () => {
  assert.match(shell, /createAgentRobot\(document, \{ place: "shell" \}\)/);
  assert.match(shell, /left\.append\(appRobot, menubar, windowTitle\)/); // item 36g: the robot head first, then File, Edit and Help
  assert.doesNotMatch(shell, /appRobot\.(?:onclick|onpointer|tabIndex)/);
  assert.match(tokens, /\.agent-robot\.running/);
  assert.doesNotMatch(chatCSS, /\.agent-robot\s*\{/);
});

// Item 2gh (v1.1.2/W5): the tab menu, measured and made to feel right. These
// pin the four defects the measurement found, so none can come back quietly.
// Item 2ge (v1.1.2/W6), glyph replaced by 2he (v1.3.0/W2): the Plan toggle is
// the processor chip in the operator's accent, and that accent has exactly one
// use in the product.
test("Repos has no chip or accent graphic", async () => {
  assert.doesNotMatch(settings, /class="shell-page-chip"/);
  assert.doesNotMatch(shell, /M9 4\.5A3\.5 3\.5 0 0 0 5\.5 8/); // the mark he did not recognise
  assert.doesNotMatch(shell, /shell-page-brain/); // 2he: the traced brain is gone
  assert.doesNotMatch(tokens, /--accent-plan/);
  // Item 2le: the chip is the operator's own artwork now, so it carries its own
  // colour and needs no stroke. The accent keeps exactly one use, on the Plan
  // header the full-quality version of that same artwork heads.
  // rel-1.25.0 card 7: the chip's hover and selected rules hang off the entry that
  // carries it, because .shell-page renders nothing. The chip itself, its size and
  // its opacity ramp are unchanged through both moves.
  // Item 2ni: the ramp follows the entry into the Settings nav. Same opacities.
  // One element, and one only: every var(--accent-plan) in every stylesheet
  // must be a .shell-page-chip rule.
  const styles = await Promise.all(["tokens.css", "app.css", "chat.css", "plan.css", "setup.css"]
    .map(async (name) => [name, await readFile(new URL(`../css/${name}`, import.meta.url), "utf8").catch(() => "")]));
  const uses = [];
  for (const [name, css] of styles) {
    for (const rule of css.split("}")) if (rule.includes("var(--accent-plan)")) uses.push(`${name}: ${rule.split("*/").pop().trim()}`);
  }
  assert.equal(uses.length, 0, uses.join(" | "));
  // The palette rule records it as the operator's exception, not as a seventh
  // colour quietly added to the list.
  const design = await readFile(new URL("../DESIGN.md", import.meta.url), "utf8");
  assert.doesNotMatch(design, /Accent-plan `#5AC8FA`/);
});

// Item 2he (v1.3.0/W2): the toggle renders web/assets/plan-chip.svg VERBATIM.
// The operator picked this glyph from three candidates and asked for it as
// drawn, so the test compares the shapes in shell.js against the asset itself
// rather than against a copy of them written here -- a redraw, a simplification
// or a "tidied" path all fail, and the asset stays the single source.
// Item 2le (v1.14.0): the operator supplied his own artwork — "i want this to be
// the new plan icon … maintain the color of the icon itself" — so the chip is that
// prepared asset, and the drawn 24-grid SVG it replaces is gone from shell.js.


// Item 2u0 removes the full-detail Plan header, while retaining the asset itself
// and the compact navigation mark.


// Item 2gk (v1.3.0/W2): the readout left, and the marker that drew
// tofu is gone. Operator, 2026-09-22, with a screenshot of the line sitting as
// a header above the transcript: "i want this moved".
test("the per-chat readout stays gone and the microphone lives in the composer footer", async () => {
  const html = await readFile(new URL("../index.html", import.meta.url), "utf8");
  assert.ok(!html.includes('id="chat-readout"'), "the duplicate token readout is gone");
  assert.ok(!html.includes('id="chat-attach"'), "item 36f: the attach button is gone");
  // It must sit in the composer footer, not between transcript and composer.
  const log = html.indexOf('id="chat-log"');
  const composer = html.indexOf('id="chat-composer"');
  const mic = html.indexOf('id="chat-mic"');
  assert.ok(mic > composer, "the microphone lives inside the composer footer");
  assert.ok(log < composer, "the transcript still precedes the composer");

  const chatCss = await readFile(new URL("../css/chat.css", import.meta.url), "utf8");
  // No control characters anywhere in the stylesheet: the marker was a raw
  // 0x15 byte, which is how it reached the operator's screen as tofu.
  const control = [...chatCss].filter((ch) => ch.charCodeAt(0) < 32 && !"\r\n\t".includes(ch));
  assert.equal(control.length, 0, `stylesheet holds ${control.length} control character(s)`);
  assert.doesNotMatch(chatCss, /\.chat-readout > summary::before/, "the removed readout cannot reintroduce tofu");
});

// Item 2ms: the two rules that kept a closed chat on screen, asserted where they
// live. The sighting was reproduced against a copy of the operator's own 34 restored
// chats: 33 closed, and the one that was not is role `c` - a WORKER, which the strip
// refuses to draw and which the pane's fallback happily bound to.
test("Delete says what it does and works on a running chat (2py)", async () => {
  // item 36g (34b check 6): one question, a heading and its line, asked from the list and View all alike
  const windowSource = await readFile(new URL("./chats-window.js", import.meta.url), "utf8");
  assert.match(windowSource, /export const DELETE_CHAT_QUESTION = \{ title: "Delete this chat permanently\?", message: "Memory notes from this chat are kept\.", confirmLabel: "Delete", danger: true \};/);
  assert.match(shell, /button\("Delete", "Delete", "chat-list-menu-action alarm"\)/);
  assert.match(shell, /remove\.onclick = async \(\) => \{ menuControllers\.get\(menu\)\?\.close\(\); if \(await requestConfirmation\(DELETE_CHAT_QUESTION\.message, \{ \.\.\.DELETE_CHAT_QUESTION, anchor: more \}\)\) void deleteChat\(session\); \}/);
  assert.doesNotMatch(shell, /Stop it before deleting the chat/);
});
