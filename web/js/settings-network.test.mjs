import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import { splitSource } from "../../tests/split-sources.mjs";

// JOB 2 (c): the Network page carries the machines and the Agent network, and
// nothing of them is left under About or Account & devices. The two switches
// keep their keys and values where they moved to. Read out of the sources, the
// convention settings-scope.test.mjs follows: these modules reach for the DOM at
// import time.
const read = (relative) => fs.readFileSync(new URL(relative, import.meta.url), "utf8");
const settingsSource = splitSource("settings.js");
const accountSource = read("./settings-account.js");
const networkSource = read("./settings-network.js");
const agentNetworkSource = read("./settings-agent-network.js");
const machinesSource = read("./desktop-machines.js");

function contentLine(section) {
  const line = new RegExp(`^    ${section}: \\(\\) =>([\\s\\S]*?)(?=^    (?:\\w+: \\(\\) =>|},)|^  };)`, "m").exec(settingsSource)?.[1] ?? "";
  assert.ok(line, `the content map has no "${section}" entry`);
  return line;
}

function functionBody(source, name) {
  const body = new RegExp(`export function ${name}\\([\\s\\S]*?\\n\\}`).exec(source)?.[0] ?? "";
  assert.ok(body, `no exported function ${name}`);
  return body;
}

test("the Network section renders the Network page and sits between Account & devices and Storage", () => {
  const labels = /const sectionLabels = \[([\s\S]*?)\];/.exec(settingsSource)[1];
  const order = [...labels.matchAll(/\["([a-z_]+)",/g)].map((match) => match[1]);
  assert.ok(order.indexOf("network") > order.indexOf("devices") && order.indexOf("network") < order.indexOf("storage"), "Network is not between Account & devices and Storage");
  assert.match(contentLine("network"), /renderNetworkPage\(/);
});

test("nothing of the machines or the Agent network is left under About or Account & devices", () => {
  assert.doesNotMatch(contentLine("about"), /renderAgentNetwork/);
  assert.doesNotMatch(contentLine("devices"), /machineList|desktopMachineView|Your machines/);
  assert.doesNotMatch(accountSource, /Your machines/);
  const accountPage = functionBody(accountSource, "renderAccountPage");
  assert.doesNotMatch(accountPage, /account-machine-/, "the Account & devices page still draws a machine control");
});

test("the Network page carries both switches with their keys", () => {
  assert.match(networkSource, /"agent_network\.desktop_enabled"/);
  assert.match(agentNetworkSource, /"agent_network\.enabled"/);
  // The Agents group is drawn inside the Network page, and its switch keeps its key.
  assert.match(contentLine("network"), /renderNetworkPage/);
  assert.match(networkSource, /renderAgentNetwork\(context\)/);
});

test("the join cards are drawn as the design words them", () => {
  assert.match(machinesSource, /who: "Network"/);
  assert.match(machinesSource, /Numbers match/);
  assert.match(machinesSource, /Not now/);
  assert.doesNotMatch(machinesSource, /label: "Cancel"/);
  assert.match(machinesSource, /Add this machine to/);
  assert.match(machinesSource, /wants to join/);
});

test("a machine check the account lost is said once on both screens, in one line", () => {
  // JOB 10: the Network page carries the account's one plain line and offers
  // one press for a new check; the join card says the same line and nothing
  // on it can still be done.
  assert.match(networkSource, /directory\.join_gone/);
  const body = /function machinesBody\([\s\S]*?\n\}/.exec(networkSource)?.[0] ?? "";
  assert.ok(body, "no machinesBody");
  assert.match(body, /field-error/);
  // The line passes through html() like every other value the page draws.
  assert.match(body, /html\(directory\.join_gone\)/);
  assert.match(machinesSource, /view\.join_gone && !active/);
});