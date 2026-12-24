// Every action Settings can perform has a control on a page a person can reach.
// 747daeac replaced the pages and left whole renderers uncalled: the buttons for a
// downloaded model, image routing and the tool limits were gone while their actions still worked.
import assert from "node:assert/strict";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import test from "node:test";
import { fileURLToPath } from "node:url";

const bundle = fileURLToPath(new URL("../../node_modules/playwright/lib/transform/babelBundle.js", import.meta.url));
const skip = !existsSync(bundle) && "the page source is read with the parser Playwright brings; hosted CI installs it for this test";
const babelParse = skip ? null : createRequire(import.meta.url)(bundle).babelParse;
const here = new URL("./", import.meta.url);
const files = readdirSync(here).filter((name) => /^settings.*\.js$/.test(name) || name === "app.js");

function* walk(node) {
  if (!node || typeof node.type !== "string") return;
  yield node;
  for (const key of Object.keys(node)) {
    if (key === "loc" || /Comments$/.test(key)) continue;
    for (const child of [node[key]].flat()) if (child && typeof child === "object") yield* walk(child);
  }
}

// One unit per top-level declaration, and one per function handed over under a name
// ({ renderX: () => ... }): handing a renderer over does not draw it, calling it does.
export function units(sources) {
  const found = [];
  for (const [file, source] of Object.entries(sources)) {
    const tree = babelParse(source, file, true);
    for (const statement of (tree.program || tree).body) {
      const node = statement.declaration || statement;
      const declared = node.type === "VariableDeclaration" ? node.declarations.map((item) => [item.id.name, item.init]) : [[node.id?.name, node]];
      for (const [name, body] of declared) {
        if (!body || node.type === "ImportDeclaration") continue;
        const handed = [...walk(body)].filter((item) => item.type === "ObjectProperty" && /^render[A-Z]/.test(item.key.name || "") && /Function/.test(item.value.type));
        const inside = (item, outer) => outer.some((other) => item.start >= other.start && item.end <= other.end);
        found.push(unit(file, name, [...walk(body)].filter((item) => !inside(item, handed)), name));
        for (const item of handed) found.push(unit(file, item.key.name, [...walk(item.value)], item.key.name));
      }
    }
  }
  return found;
}

function unit(file, name, nodes) {
  return {
    file, name,
    names: new Set(nodes.filter((item) => item.type === "Identifier" && item.name !== name).map((item) => item.name)),
    text: nodes.filter((item) => item.type === "StringLiteral" || item.type === "TemplateElement").map((item) => item.value?.cooked ?? item.value).join("\u0000"),
    templates: nodes.filter((item) => item.type === "TemplateLiteral"),
  };
}

export function drawnActions(all, roots) {
  const byName = Map.groupBy(all.filter((item) => item.name), (item) => item.name);
  const reached = new Set(roots), queue = [...roots], text = [];
  while (queue.length) for (const item of byName.get(queue.pop()) || []) {
    text.push(item);
    for (const name of item.names) if (byName.has(name) && !reached.has(name)) { reached.add(name); queue.push(name); }
  }
  return text;
}

const isTable = (item) => /Actions$/.test(item.name || "") && item.names.has("actionTable");
const sources = Object.fromEntries(files.map((name) => [name, readFileSync(new URL(name, here), "utf8")]));

export function undrawn(input) {
  const all = units(input);
  const actions = all.filter(isTable).flatMap((item) => item.text.split("\u0000")).filter((name) => /^[a-z][a-z-]+$/.test(name));
  // settings-actions.js performs actions; it draws none
  const drawing = all.filter((item) => !isTable(item) && item.file !== "settings-actions.js");
  const text = drawnActions(drawing, ["render"]).map((item) => item.text).join("\u0000");
  const page = readFileSync(new URL("../index.html", here), "utf8");
  return [...new Set(actions)].filter((name) => {
    if (page.includes(`data-action="${name}"`)) return false;
    if (text.includes(`data-action="${name}"`) || text.split("\u0000").includes(name)) return false;
    // a name put together from its parts: data-action="model-${running ? "stop" : "start"}"
    const parts = text.split("\u0000");
    return !parts.some((part) => { const open = /data-action="([a-z-]+-)$/.exec(part)?.[1]; return open && name.startsWith(open) && parts.includes(name.slice(open.length)); });
  });
}

// Actions with no control today, each with who decides. A new one is a failure; one that is drawn
// again leaves this list.
const waiting = {
  "the planner: adding, removing and sharing skills, lost with 747daeac": ["skills-master", "skill-row-toggle", "skill-add-pick", "skill-add-confirm", "skill-add-cancel", "skill-remove", "skill-import", "skill-rescan", "owned-delete", "owned-share"],
  "the planner: language server setup, lost with 747daeac": ["code-install", "code-verify", "code-override", "code-server-save"],
  "leftover names of controls that were replaced": ["surface-visible", "run-first-setup", "new-model-test", "connection-toggle", "close-error-details", "agent-card-duplicate", "agent-card-choice", "profile-memory-note-toggle", "create-profile", "switch-profile", "rename-profile", "tool-toggle", "tool-row-toggle"],
};

test("every Settings action has a control on a page a person can reach", { skip }, () => {
  assert.deepEqual(undrawn(sources).sort(), Object.values(waiting).flat().sort());
});

test("a renderer nobody calls does not count as a control", { skip }, () => {
  const cut = { ...sources, "settings.js": sources["settings.js"].replace("renderImageRouting(context)", '""') };
  assert.ok(undrawn(cut).includes("image-test"));
});
