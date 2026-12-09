import assert from "node:assert/strict";
import test from "node:test";
import { thoughtTooltip, toolTooltip, tooltipText, unlessRepeated } from "./step-tooltip.js";

// Item 363 checks 2–4: each kind's tooltip is the start of its contents, never the row's phrase.

test("a thought's tooltip is its first lines 363", () => {
  const tip = thoughtTooltip({ done: true, reasoning: "First I check the receipt.\nThen the count.\nThen the limit." });
  assert.equal(tip, "First I check the receipt.\nThen the count.\nThen the limit.");
  assert.notEqual(tip, "Thought");
  assert.equal(thoughtTooltip({ done: false, reasoning: "streaming" }), "");
});

test("a script's tooltip is its purpose line and its source 363", () => {
  const tip = toolTooltip({ name: "run_script", args: { language: "powershell", purpose: "Count the open alerts", source: "Get-Alerts | Measure-Object" }, result: { ok: true, ms: 900 }, content: "42" });
  assert.equal(tip, "Count the open alerts\nGet-Alerts | Measure-Object");
  assert.notEqual(tip, "Ran PowerShell script");
  assert.equal(toolTooltip({ name: "shell", args: { command: "git status --short" }, result: { ok: true } }), "git status --short");
});

test("a service call's tooltip is its method, path, status and first line of the reply 363", () => {
  const tip = toolTooltip({ name: "call_service", args: { service: "alerts", method: "get", path: "v1/alerts" }, result: { ok: true, status: 200 }, content: JSON.stringify({ status: 200, body: { items: [{ id: 1 }] } }) });
  assert.equal(tip, "GET alerts v1/alerts\nHTTP 200\n{\"items\":[{\"id\":1}]}");
  assert.notEqual(tip, "Called a service · alerts");
});

test("a file tool's tooltip is its path and its result line 363", () => {
  const tip = toolTooltip({ name: "read_file", args: { path: "notes/plan.md" }, result: { ok: true }, content: "[read_file bytes 1-20 of 20 more=false]\n1: # Plan\n2: one" });
  assert.equal(tip, "notes/plan.md\n1: # Plan");
});

test("a helper's tooltip is its task's first line and its state 363", () => {
  assert.equal(toolTooltip({ name: "delegate", args: { task: "Count the alerts by severity\nfor the last day" }, result: { ok: true, delegate: { outcome: "done" } } }), "Count the alerts by severity\nstate: done");
  assert.equal(toolTooltip({ name: "delegate", args: { task: "Count" } }), "Count\nstate: running");
});

test("a failed step's tooltip leads with its error line 363", () => {
  const tip = toolTooltip({ name: "call_service", args: { service: "alerts", method: "GET", path: "v1/alerts" }, result: { ok: false, status: 503 }, content: "error: HTTP 503 from alerts\nretry later" });
  assert.equal(tip.split("\n")[0], "error: HTTP 503 from alerts");
});

test("a long step's tooltip holds at most six lines and 400 characters 363", () => {
  const long = toolTooltip({ name: "run_script", args: { purpose: "x", source: "y".repeat(5000) }, result: { ok: true } });
  assert.ok(long.length <= 400, long.length);
  assert.ok(long.endsWith("…"));
  const many = tooltipText(Array.from({ length: 40 }, (_, index) => `line ${index}`).join("\n"));
  assert.equal(many.split("\n").length, 6);
  assert.ok(many.endsWith("…"));
});

test("what the contents redact, the tooltip redacts 363", () => {
  const tip = toolTooltip({ name: "call_service", args: { service: "alerts", method: "GET", path: "v1/alerts", headers: "[redacted]" }, result: { ok: true, status: 200 }, content: JSON.stringify({ status: 200, body: "token [redacted]" }) });
  assert.match(tip, /\[redacted\]/);
  assert.doesNotMatch(tip, /secret/);
});

test("markup and a link in a reply are carried as text, never interpreted 363", () => {
  const reply = '<a href="https://example.com/x">click</a> <b>bold</b> [docs](https://example.com)';
  const tip = toolTooltip({ name: "fetch_url", args: { url: "https://example.com/" }, result: { ok: true }, content: reply });
  assert.ok(tip.includes(reply), tip);
  assert.equal(typeof tip, "string");
});

test("a tooltip that only repeats the row is dropped 363", () => {
  assert.equal(unlessRepeated("Command: allowed once", "Command:  allowed once"), "");
  assert.equal(unlessRepeated("full detail", "Command: allowed once"), "full detail");
});
