// item 3de: the contract in docs/CARDS.md, enforced. A card, popover or dialog drawn outside
// card.js fails here, and so does a kind the page does not list.
import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import { cardKinds } from "./card.js";

const here = new URL("./", import.meta.url);
const files = fs.readdirSync(here).filter((name) => name.endsWith(".js") && name !== "card.js").map((name) => [name, fs.readFileSync(new URL(name, here), "utf8")]);
for (const page of ["index.html", "setup.html"]) files.push([page, fs.readFileSync(new URL(`../${page}`, here), "utf8")]);

const secondBuilders = [
  [/createElement\(\s*["'`]dialog["'`]|\b(?:make|node|element)\(\s*["'`]dialog["'`]/, "makes its own <dialog>"],
  [/<dialog\b/, "writes its own <dialog>"],
  [/\.showModal\(/, "opens its own window"],
  [/aria-modal/, "says it is a window over the app"],
  [/["'\s=](?:role=)?["']alertdialog["']/, "is an alert box"],
  [/\b(?:window|globalThis)\.(?:confirm|alert|prompt)\(/, "uses the browser's own box"],
  [/["'`\s](?:command-card|command-actions|command-say|approval-actions|card-close)["'`\s](?![^\n]*querySelector)[^\n]*(?:className|class=)|(?:className\s*=|class=)[^\n]*\b(?:command-card|command-actions|command-say|approval-actions|card-close|confirm-popover|confirm-dialog)\b/, "wears the card's styles without the builder"],
];
export function drawnOutside(source) {
  return secondBuilders.filter(([pattern]) => pattern.test(source)).map(([, says]) => says);
}
// The schedule list is a menu with a form in it: the one role="dialog" that is not a card.
const menus = { "chat-schedules.js": 1 };

test("only card.js draws a card, a popover or a dialog 3de", () => {
  for (const [name, source] of files) {
    assert.deepEqual(drawnOutside(source), [], `${name}: draw it with createCard or openCard; see docs/CARDS.md`);
    const roles = (source.match(/role["']?\s*[,=]\s*["']dialog["']/g) || []).length;
    assert.equal(roles, menus[name] || 0, `${name}: a role="dialog" outside card.js; see docs/CARDS.md`);
  }
});

test("the check catches a card somebody draws by hand 3de", () => {
  for (const wrong of ['const box = document.createElement("dialog");', "box.showModal();", 'card.className = "command-card mine";', 'return `<div class="confirm-popover">`;', 'if (window.confirm("Sure?")) go();'])
    assert.notDeepEqual(drawnOutside(wrong), [], wrong);
});

test("docs/CARDS.md lists every kind that is drawn, and no other 3de", () => {
  const page = fs.readFileSync(new URL("../../docs/CARDS.md", here), "utf8");
  assert.deepEqual([...page.matchAll(/^\| `([a-z]+)` \|/gm)].map((row) => row[1]).sort(), [...cardKinds].sort());
  for (const [name, source] of files)
    for (const [, kind] of source.matchAll(/(?:createCard|openCard)\([^;]*?kind: "([a-z]+)"/g)) assert.ok(cardKinds.includes(kind), `${name} draws ${kind}`);
});
