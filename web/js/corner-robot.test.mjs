import assert from "node:assert/strict";
import test from "node:test";
import { chat, measurePage } from "../../tests/page-fixture.mjs";

// Item 3cf: the operator reported both of these twice, so the regular web gate holds them.
// One page walks every mode, so the check costs one browser.
const measure = async (steps) => {
  const { reduce } = await import("/static/js/bus.js");
  const box = (node) => { const { left, top, right, bottom } = node.getBoundingClientRect(); return { left, top, right, bottom }; };
  const found = {};
  for (const [name, session] of steps) {
    reduce({ type: "snapshot", data: { sessions: { a: session } } });
    await new Promise((done) => setTimeout(done, 200));
    const robot = document.querySelector(".shell-app-robot"), file = document.querySelector(".app-menu-trigger"), words = document.createRange();
    words.selectNodeContents(file);
    const length = (selector) => Number(robot.querySelector(selector).getAttribute("d").match(/^M[\d. ]+h([\d.]+)/)[1]);
    found[name] = {
      robot: box(robot), bar: box(document.querySelector(".app-shell")), file: box(file), words: box(words),
      press: length(".agent-robot-press"), base: length(".agent-robot-line"),
      parts: [...robot.querySelectorAll("path, rect, circle")].filter((part) => part.getBoundingClientRect().width).map((part) => `${part.getAttribute("class") || "mark"} ${getComputedStyle(part).fill}`),
      moving: robot.getAnimations({ subtree: true }).map((animation) => animation.animationName).sort(),
    };
  }
  return found;
};
const modes = ["ask", "skip", "contained"], statuses = ["idle", "running"];
const steps = statuses.flatMap((status, round) => modes.map((mode, at) => [`${mode} ${status}`, chat("a", { permissions: mode === "ask" ? "" : mode, run: { status }, cursor: { generation: 1, offset: 2 + round * modes.length + at } })]));
const open = (width, reducedMotion = "no-preference") => measurePage({
  state: { sessions: { a: chat("a") }, config: { agents: [{ name: "agent_b", id: "agent_b", b: "one" }], connections: [] }, connections: [{ id: "one", model: "stand-in" }] },
  api: { "/api/connections/one/availability": { next_ms: 60000, health: { lamp: "ready", word: "ready" } } },
  tree: { folders: [], chats: [chat("a")] }, selected: "a", width, reducedMotion, measure, argument: steps,
}).then(({ value }) => value);
const pages = open(1280).then(async desktop => [desktop, await open(520)]);

test("the press bar is as long as the base line 3cf", async () => {
  const [{ "ask idle": got }] = await pages;
  assert.equal(got.press, got.base);
});

test("the app-corner robot is centred in its slot and level with the menu words 3cf", async () => {
  for (const page of await pages) for (const [name, got] of Object.entries(page)) {
    const middle = (from, to) => (from + to) / 2;
    const across = middle(got.robot.left, got.robot.right) - middle(got.bar.left, got.file.left);
    assert.ok(Math.abs(across) <= 1, `${name}: ${across}px off the middle of its slot`);
    const down = middle(got.robot.top, got.robot.bottom) - middle(got.words.top, got.words.bottom);
    assert.ok(Math.abs(down) <= 1, `${name}: ${down}px off the middle of the menu words`);
  }
});

test("the app-corner robot is the same drawing, moving the same way, in every chat mode 3cf", async () => {
  const [page] = await pages;
  for (const status of statuses) for (const mode of ["skip", "contained"]) {
    assert.deepEqual(page[`${mode} ${status}`].parts, page[`ask ${status}`].parts, `${mode}, ${status}: the parts drawn`);
    assert.deepEqual(page[`${mode} ${status}`].moving, page[`ask ${status}`].moving, `${mode}, ${status}: what moves`);
  }
  assert.ok(page["ask running"].moving.length, "it moves while a chat runs");
});

test("the app-corner robot respects the reduced-motion preference", async () => {
  const page = await open(1280, "reduce");
  for (const [name, got] of Object.entries(page)) assert.deepEqual(got.moving, [], name);
});
