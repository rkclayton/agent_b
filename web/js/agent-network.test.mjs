import assert from "node:assert/strict";
import test from "node:test";
import { chat, measurePage } from "../../tests/page-fixture.mjs";

// Item 3cj: what the page shows of the Agent network, on and paid, and with no plan.
const line = "Message from Alpha not sent: it was passed on more than 4 times, the hop limit in Settings.";
const agents = [{ name: "Alpha", id: "alpha", b: "one" }, { name: "Beta", id: "beta", b: "one" }];
const session = chat("a", {
  agent_id: "beta",
  chat: [
    { type: "user", key: "m1", text: "Summarize notes.md", agent_mail: { from: "Alpha", from_title: "Weekly report", hop: 1, limit: 4 } },
    { type: "assistant", key: "m2", text: "Done." },
    { type: "notice", key: "agent-network:9", text: line },
  ],
});
const measure = async (paid) => {
  const wait = (ms) => new Promise((done) => setTimeout(done, ms));
  const text = (selector) => [...document.querySelectorAll(selector)].map((node) => node.textContent.trim());
  if (paid) while (!text(".agent-ran-badge:not([hidden])").includes("1")) await wait(20);
  const found = { mail: text(".chat-agent-mail strong"), route: text(".chat-agent-mail > span:not(.agent-robot)"), chat: document.body.innerText, badge: text(".agent-ran-badge:not([hidden])") };
  const details = document.querySelector(".chat-agent-mail details");
  found.closed = !details.open;
  details.querySelector("summary").click();
  found.hops = details.innerText.trim().split(/\s+/).join(" ");
  found.robot = !!document.querySelector(".chat-agent-mail .agent-robot");
  document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "network" } }));
  while (!document.querySelector(paid ? ".agent-network-list" : ".agent-network button.switch:disabled")) await wait(20);
  const section = document.querySelector(".agent-network");
  found.section = section.innerText;
  found.disabled = [...section.querySelectorAll("button.switch, select")].map((node) => node.disabled);
  found.inside = section.scrollWidth <= section.clientWidth;
  return found;
};
const open = (network, enabled) => measurePage({
  state: { sessions: { a: session }, connections: [{ id: "one", model: "stand-in" }], config: { agents, connections: [{ id: "one", model: "stand-in" }], agent_network: { enabled } } },
  selected: "a", measure, argument: network.pro, api: { "/api/agent-network": network },
});

test("a job, its hop line, the badge and the list are shown while the network is on 3cj", async () => {
  const entries = [{ id: "1", at: "2026-12-22T14:31:00Z", kind: "job", agent: "Beta", from: "Alpha", title: "weekly report", why: "no answer in 5 min", files: 3, commands: 1, outcome: "done", chat: "a" }];
  const { value, calls } = await open({ pro: true, signed_in: true, on: true, entries, unseen: { beta: 1 } }, true);
  assert.deepEqual(value.mail, ["Alpha"]);
  assert.deepEqual(value.route, ["from “Weekly report”"]);
  assert.ok(value.robot && value.closed);
  assert.equal(value.hops, "Details Hop 1 of 4");
  assert.ok(value.chat.includes(line));
  assert.deepEqual(value.badge, ["1"]);
  assert.match(value.section, /Beta ran "weekly report" from Alpha · no answer in 5 min · 3 files written, 1 command/);
  assert.ok(value.disabled.every((state) => !state) && value.inside);
  assert.deepEqual(calls.filter((call) => call.path === "/api/agent-network").map((call) => call.body.action), ["seen"]);
});

test("with no paid plan the section shows the Pro line and nothing can be switched 3cj", async () => {
  const { value } = await open({ pro: false, signed_in: false, on: false, entries: [], unseen: {} }, true);
  assert.match(value.section, /Agent network is part of agent_b Pro/);
  assert.match(value.section, /Sign in/);
  assert.ok(value.disabled.length && value.disabled.every(Boolean));
  assert.deepEqual(value.badge, []);
  assert.ok(!value.section.includes("Ran without your answer"));
});
