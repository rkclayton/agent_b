import assert from "node:assert/strict";
import test from "node:test";
import { chat, measurePage } from "../../tests/page-fixture.mjs";

// Item 3ch: every name in the left list runs to the panel's edge. It was mended once (1d7e2ee) and
// lost again a few hours later (2a52901) because nothing measured it; this does.
const long = (kind) => `${kind} with a name far longer than any width the panel is ever dragged to, so it always has more to show`;
const sessions = Object.fromEntries([
  chat("plain", { label: long("Chat"), workspace: "" }),
  chat("foldered", { label: long("Chat in a folder"), workspace: `C:/work/${long("folder").replaceAll(",", "")}` }),
  chat("waiting", { label: long("Waiting chat"), workspace: "", pending_approval: { id: "p" } }),
  chat("archived", { label: long("Archived chat") }),
  chat("tagged", { label: long("Pinned chat"), workspace: `C:/work/${long("second folder").replaceAll(",", "")}` }),
].map((session) => [session.id, session]));
const tree = { categories: [{ id: "pinned", name: "Pinned" }, { id: "cat", name: long("Category") }], chats: Object.keys(sessions).map((id) => ({ id, archived: id === "archived", categories: id === "tagged" ? ["pinned", "cat"] : [] })) };
const measure = async (widths) => {
  const panel = document.querySelector(".chat-list-panel"), found = {};
  for (const width of widths) {
    panel.style.width = `${width}px`; document.body.style.setProperty("--chat-list-width", `${width}px`);
    await new Promise((done) => setTimeout(done, 100));
    const edge = panel.getBoundingClientRect().right;
    const read = () => [...panel.querySelectorAll(".chat-list-name, .chat-list-folder-name")].map((name) => {
      const kind = name.matches(".chat-list-name")
        ? name.closest('.chat-list-group[data-category="pinned"]') ? "pinned chat" : name.closest(".chat-list-folder") ? "chat in a folder" : "chat"
        : name.closest(".chat-list-folder > summary") ? "folder" : "section";
      return { kind, name: name.textContent.slice(0, 24), gap: Math.round((edge - name.getBoundingClientRect().right) * 10) / 10, cut: name.scrollWidth > name.clientWidth };
    });
    const rows = read(), archived = document.querySelector('[aria-label="Archived chats"]');
    archived.click(); rows.push(...read()); archived.click();
    found[width] = { panel: panel.getBoundingClientRect().width, rows, legacyCategory: !!panel.querySelector('[data-category="cat"]') };
  }
  return found;
};
const page = measurePage({ state: { sessions, config: { agents: [], connections: [] } }, tree, measure, argument: [200, 300, 450] });

test("a long name of every row kind ends at the panel's edge at 200, 300 and 450 px 3ch", async () => {
  const { value } = await page;
  for (const [width, { panel, rows, legacyCategory }] of Object.entries(value)) {
    assert.equal(Math.round(panel), Number(width), "the panel took the width");
    assert.equal(legacyCategory, false, "the saved legacy category has no heading");
    for (const kind of ["chat", "chat in a folder", "folder", "pinned chat"]) assert.ok(rows.some((row) => row.kind === kind && row.cut), `a long ${kind} name is drawn at ${width}px: ${JSON.stringify(rows)}`);
    assert.deepEqual(rows.filter((row) => row.cut && (row.gap > 8 || row.gap < 0)).map(({ kind, gap }) => `${kind} ${gap}px`), [], `at ${width}px`);
  }
});
