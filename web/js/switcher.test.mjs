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
test("agent and model menus are separate 3au", () => {
  const menu = shell.slice(shell.indexOf("function renderConnectionMenu"),shell.indexOf("function connectionsList"));
  assert.match(menu,/for \(const agent of store\.config\.agents/);
  assert.doesNotMatch(menu,/model_assignment|modelChoice/);
  assert.match(shell,/modelHeading\.onclick/);
  assert.match(shell,/model:connection\.id/);
});

test("a path is shown by its basename, with the whole string on hover", () => {
  const model = "C:/fixture/example.gguf";
  assert.deepEqual(modelChoice({model,label:"Fixture"}),{name:"example.gguf",server:"Fixture",fullName:model});
  assert.match(shell,/button\(name, choice\.fullName/);
});

test("an untested connection says so rather than naming a model that does not exist", () => {
  assert.match(shell,/choice\.name !== "model"/);
  assert.match(shell,/Choose a model/);
});

test("the agent name is largest and the model is not ellipsised", () => {
  assert.match(tokens, /\.shell-connection-choice span\.shell-connection-model\{[^}]*text-overflow:clip/);
  assert.match(tokens, /\.shell-connection-choice \.shell-agent-name\{[^}]*font:13px\/18px/);
  assert.match(tokens, /\.shell-agent-route\{[^}]*font:11px\/16px|\.shell-connection-choice\{[^}]*font:11px\/16px/);
});
