import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import { modelChoice } from "./panel-lifetime.js";

// Item 2mh: what the switcher shows. Read from source, the convention the other
// shell contract tests follow — shell.js reaches for the DOM at import time.
const shell = fs.readFileSync(new URL("./shell.js", import.meta.url), "utf8");
const tokens = fs.readFileSync(new URL("../css/tokens.css", import.meta.url), "utf8");

// Item 358: one list of agents; a row is the agent's name, its model and its state, and
// never its server or address; no model section and no Agent settings button.
test("each agent row names its model and state, never its server 358", () => {
  const menu = shell.slice(shell.indexOf("function renderConnectionMenu"), shell.indexOf("function connectionsList"));
  const row = shell.slice(shell.indexOf("function renderConnectionMenu"), shell.indexOf("row.onclick"));
  assert.match(row, /for \(const agent of store\.config\.agents/);
  assert.match(row, /shell-agent-name/);
  assert.match(row, /shell-connection-model/);
  assert.match(row, /agent\.model_assignment\?\.model/);
  assert.match(row, /connectionState\(shown\)/);
  assert.doesNotMatch(row, /choice\.server/);
  assert.doesNotMatch(menu, /Agent settings|Model for this chat|Agent default|chatModelRows/);
  assert.doesNotMatch(shell, /function chatModelRows/);
});

test("a path is shown by its basename, with the whole string on hover", () => {
  const model = "C:/fixture/example.gguf";
  assert.deepEqual(modelChoice({ model, label: "Fixture" }), { name: "example.gguf", server: "Fixture", fullName: model });
  const row = shell.slice(shell.indexOf("function renderConnectionMenu"), shell.indexOf("row.onclick"));
  assert.match(row, /title="\$\{escapeHTML\(choice\.fullName\)/);
});

test("an untested connection says so rather than naming a model that does not exist", () => {
  // (e): "model" is not a model.
  const row = shell.slice(shell.indexOf("function renderConnectionMenu"), shell.indexOf("row.onclick"));
  assert.match(row, /choice\.name !== "model"/);
  assert.match(row, /Choose a model/);
});

test("the agent name is largest and the model is not ellipsised", () => {
  assert.match(tokens, /\.shell-connection-choice span\.shell-connection-model\{[^}]*text-overflow:clip/);
  assert.match(tokens, /\.shell-connection-choice \.shell-agent-name\{[^}]*font:13px\/18px/);
  assert.match(tokens, /\.shell-agent-route\{[^}]*font:11px\/16px|\.shell-connection-choice\{[^}]*font:11px\/16px/);
});
