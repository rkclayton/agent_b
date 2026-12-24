import assert from "node:assert/strict";
import test from "node:test";
import { chat, measurePage } from "../../tests/page-fixture.mjs";

// Item 3cg: an agent offered on one model, its chat moved to another.
const connections = [{ id: "one", model: "stand-in-default" }, { id: "two", model: "stand-in-other" }];
const agents = [{ name: "agent_b", id: "agent_b", b: "one", models: ["one"] }, { name: "Second", id: "second", b: "two", models: ["two"] }];
const measure = async (steps) => {
  const { reduce } = await import("/static/js/bus.js");
  const wait = (ms) => new Promise((done) => setTimeout(done, ms));
  const found = {};
  for (const [name, session] of steps) {
    reduce({ type: "snapshot", data: { sessions: { a: session } } });
    await wait(150);
    const bar = document.querySelector('button[aria-label^="Agent · "]');
    bar.click(); await wait(150);
    const menu = document.querySelector(".shell-connection-menu");
    const rows = [...menu.querySelectorAll(".shell-connection-choice")].map((row) => ({ name: row.querySelector(".shell-agent-name").textContent, detail: row.querySelector(".shell-connection-model").textContent, model: row.dataset.model || "", selected: row.classList.contains("selected") }));
    found[name] = { bar: bar.getAttribute("aria-label"), agents: rows.filter((row) => !row.model), models: rows.filter((row) => row.model) };
    if (name === "moved") { menu.querySelector('[data-model="one"]')?.click(); await wait(200); }
    if (!menu.hidden) { bar.click(); await wait(50); }
  }
  return found;
};
const at = (offset, extra) => chat("a", { cursor: { generation: 1, offset }, ...extra });
const page = measurePage({
  state: { sessions: { a: at(1) }, connections, config: { agents, connections } }, tree: { folders: [], chats: [at(1)] }, selected: "a", measure,
  argument: [["default", at(2)], ["moved", at(3, { connection_id: "two", model_override: "two" })], ["returning", at(4, { connection_id: "two", model_override: "two", pending_model: "agent-default" })]],
});

test("the bar and the selected agent's row name the model the chat runs on 3cg", async () => {
  const { value } = await page;
  assert.equal(value.moved.bar, "Agent · agent_b · stand-in-other");
  assert.deepEqual(value.moved.agents.map(({ name, detail, selected }) => [name, detail, selected]), [["agent_b", "stand-in-other", true], ["Second", "stand-in-other", false]]);
  assert.equal(value.default.agents[0].detail, "stand-in-default");
});

test("the chat's model is always listed and the agent's default can be picked back 3cg", async () => {
  const { value, calls } = await page;
  assert.deepEqual(value.moved.models.map(({ model, selected }) => [model, selected]), [["one", false], ["two", true]]);
  assert.deepEqual(value.default.models, [], "an agent on its one model needs no choice");
  assert.deepEqual(calls.filter(({ path }) => path === "/api/sessions/a").map(({ body }) => body), [{ model: "agent-default" }]);
});

test("a change waiting for the run to end reads the same in the bar and the row 3cg", async () => {
  const { value } = await page;
  assert.equal(value.returning.bar, "Agent · agent_b · stand-in-other → stand-in-default");
  assert.equal(value.returning.agents[0].detail, "stand-in-other → stand-in-default");
  assert.deepEqual(value.returning.models.map(({ model, selected }) => [model, selected]), [["one", true], ["two", false]]);
});
