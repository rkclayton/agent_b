import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { splitSource } from "../../tests/split-sources.mjs";

const about = readFileSync(new URL("./settings-about.js", import.meta.url), "utf8");

test("About shows one anonymous diagnostics toggle without the destination 32u", () => {
  assert.match(about, /toggle\("telemetry\.enabled", "Anonymous diagnostics"/);
  assert.doesNotMatch(about, /telemetry\??\.endpoint|class="control-note"/);
  assert.doesNotMatch(about, /class="settings-subhead-note"/);
  for (const gone of ["what was sent", "telemetry_sent", "settings-telemetry-batch", "settings-telemetry-list", "settings-telemetry-empty", "no receiver configured"]) {
    assert.doesNotMatch(about, new RegExp(gone.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")), `Settings still shows ${gone}`);
  }
});

test("nothing in the page reads sent batches", () => {
  const modules = ["settings.js", "settings-about.js", "settings-security.js", "settings-general.js", "bus.js", "shell.js"];
  for (const name of modules) {
    const source = splitSource(name);
    assert.doesNotMatch(source, /telemetry_sent/, `${name} still reads telemetry_sent`);
  }
});

test("About reads the persisted diagnostics preference in both states", async () => {
  const { renderAboutPage } = await import("./settings-about.js");
  const toggles = [];
  const context = {
    store: { config: { telemetry: {} }, build: {}, signature: {} },
    row: (_label, value) => value,
    toggle: (...args) => { toggles.push(args); return "toggle"; },
    html: String,
    signInStart: {},
  };
  assert.match(renderAboutPage(context), /Export diagnostics/);
  assert.deepEqual(toggles.find(([key]) => key === "telemetry.enabled"), ["telemetry.enabled", "Anonymous diagnostics", true]);
  toggles.length = 0;
  context.store.config.telemetry = { enabled: false, endpoint: "https://collector.example.test:8443/intake" };
  assert.doesNotMatch(renderAboutPage(context), /collector\.example\.test/);
  assert.deepEqual(toggles.find(([key]) => key === "telemetry.enabled"), ["telemetry.enabled", "Anonymous diagnostics", false]);
  context.store.headless = true;
  for (const enabled of [true, false]) {
    toggles.length = 0;
    context.store.config.telemetry.enabled = enabled;
    renderAboutPage(context);
    assert.deepEqual(toggles.filter(([key]) => key === "telemetry.enabled"), [["telemetry.enabled", "Anonymous diagnostics", enabled]]);
  }
});

test("the unused telemetry styles go with the rows", () => {
  const css = readFileSync(new URL("../css/app.css", import.meta.url), "utf8");
  for (const rule of ["settings-telemetry-list", "settings-telemetry-batch", "settings-telemetry-empty"]) {
    assert.doesNotMatch(css, new RegExp(rule), `app.css still styles .${rule}`);
  }
});
