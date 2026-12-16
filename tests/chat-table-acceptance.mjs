// Item 36e: a table in the chat is drawn as the approved page — as wide as its content in a
// recessed well, a header that reads as one, hairlines between rows, numbers set right, a corner
// copy button, the chat owns scrolling. The real app with the stand-in model.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/chat-table-acceptance.mjs
// AGENTB_TABLE_OUT=<folder> keeps the captures and measurements there.
import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "./layout-gate.mjs";
import { start } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const out = process.env.AGENTB_TABLE_OUT ? resolve(process.env.AGENTB_TABLE_OUT) : "";
const evidence = {};
let harness, page;

before(async () => {
  const temp = await mkdtemp(join(tmpdir(), "agentb-36e-"));
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data: join(temp, "data"), viewport: { width: 1280, height: 860 } });
  await harness.context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: harness.base });
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-task").waitFor();
});

after(async () => {
  if (out) {
    await mkdir(out, { recursive: true });
    await writeFile(join(out, "36e-table.json"), JSON.stringify(evidence, null, 2));
  }
  await harness?.stop();
});

const idle = async () => {
  for (let tries = 0; tries < 100; tries++) {
    const state = await harness.getState();
    if (Object.values(state.sessions || {}).every((session) => session?.run?.status !== "running")) return;
    await new Promise((done) => setTimeout(done, 100));
  }
};

// asks for one kind of table and returns its row (well and buttons) in the newest answer
async function ask(kind) {
  const before = await page.locator("#chat-log .chat-markdown-table-wrap").count();
  await page.locator("#chat-task").fill(`table fixture ${kind}`);
  await page.locator("#chat-task").press("Enter");
  await page.waitForFunction((count) => document.querySelectorAll("#chat-log .chat-markdown-table-wrap").length > count, before, { timeout: 15000 });
  await idle();
  const wrap = page.locator("#chat-log .chat-markdown-table-wrap").last();
  await wrap.scrollIntoViewIfNeeded();
  await page.waitForTimeout(150);
  return wrap;
}

const measure = (wrap) => wrap.evaluate((root) => {
  const well = root.querySelector(".chat-markdown-table-scroll"), table = well.querySelector("table");
  const column = root.closest(".chat-response-answer") || root.parentElement;
  const box = (node) => { const r = node.getBoundingClientRect(); return { left: r.left, right: r.right, top: r.top, bottom: r.bottom, width: r.width, height: r.height }; };
  const probe = document.createElement("span");
  probe.textContent = "0".repeat(46);
  probe.style.cssText = "position:absolute;visibility:hidden;white-space:nowrap";
  table.querySelector("td").append(probe);
  const ch46 = probe.getBoundingClientRect().width;
  probe.remove();
  const contentWidth = (cell) => { const range = document.createRange(); range.selectNodeContents(cell); return range.getBoundingClientRect().width; };
  const lineHeight = Number.parseFloat(getComputedStyle(table.querySelector("td")).lineHeight);
  const cells = Array.from(table.rows, (row) => Array.from(row.cells, (cell) => {
    const style = getComputedStyle(cell);
    const padding = Number.parseFloat(style.paddingLeft) + Number.parseFloat(style.paddingRight);
    const range = document.createRange(); range.selectNodeContents(cell);
    const lines = new Set(Array.from(range.getClientRects(), (rect) => Math.round(rect.top))).size;
    return { text: cell.textContent, width: cell.getBoundingClientRect().width, inner: cell.getBoundingClientRect().width - padding, content: contentWidth(cell), lines, align: style.textAlign, digits: style.fontVariantNumeric, className: cell.className };
  }));
  return { well: box(well), table: box(table), column: box(column), wrap: box(root), ch46, lineHeight, cells,
    buttons: Array.from(root.querySelectorAll(".chat-table-controls button"), (button) => ({ title: button.title, hidden: button.hidden, text: button.textContent, ...box(button) })),
    scroll: { width: well.scrollWidth, client: well.clientWidth, height: well.scrollHeight, clientHeight: well.clientHeight },
    log: { left:document.getElementById("chat-log").getBoundingClientRect().left, width: document.getElementById("chat-log").scrollWidth, client: document.getElementById("chat-log").clientWidth, page: document.scrollingElement.scrollWidth, view: document.scrollingElement.clientWidth } };
});

const shoot = (name) => out ? page.screenshot({ path: join(out, `36e-${name}.png`) }) : null;

test("a small table is narrower than the chat column and each column fits its content 36e", async () => {
  const wrap = await ask("small");
  const seen = evidence.small = await measure(wrap);
  await shoot("small-1280x860");
  assert.ok(seen.well.width < seen.column.width - 100, `well ${seen.well.width} of column ${seen.column.width}`);
  for (let column = 0; column < seen.cells[0].length; column++) {
    const widest = Math.max(...seen.cells.map((row) => row[column].content));
    const inner = seen.cells[0][column].inner;
    assert.ok(Math.abs(inner - widest) <= 2, `column ${column} is ${inner} for content ${widest}`);
    assert.ok(seen.cells.slice(1).every((row) => row[column].lines === 1), `column ${column} wrapped`);
  }
});

test("a 200-character cell wraps near 46 characters and the table stays inside the column 36e", async () => {
  const wrap = await ask("long");
  const seen = evidence.long = await measure(wrap);
  await shoot("long-1280x860");
  const cell = seen.cells[1][1];
  assert.ok(cell.text.length >= 190, `the cell holds ${cell.text.length} characters`);
  assert.ok(cell.lines >= 4, `the long cell is ${cell.lines} lines`);
  assert.ok(cell.inner <= seen.ch46 * 1.25 && cell.inner >= seen.ch46 * 0.6, `the long cell is ${cell.inner}px wide; 46 characters are ${seen.ch46}px`);
  assert.ok(seen.wrap.right <= seen.column.right + 0.5 && seen.well.left >= seen.column.left - 0.5, JSON.stringify({ wrap: seen.wrap, column: seen.column }));
  assert.equal(seen.cells[1][0].lines, 1, "the first column does not wrap");
});

test("the header differs from a body row by the named values and stays in view as a 60-row table scrolls 36e", async () => {
  const wrap = await ask("tall");
  const styles = await wrap.evaluate((root) => {
    const pick = (node) => { const s = getComputedStyle(node); return { color: s.color, background: s.backgroundColor, transform: s.textTransform, weight: s.fontWeight, size: s.fontSize, spacing: s.letterSpacing, under: `${s.borderBottomWidth} ${s.borderBottomStyle} ${s.borderBottomColor}`, top: `${s.borderTopWidth} ${s.borderTopStyle} ${s.borderTopColor}`, position: s.position }; };
    const named = getComputedStyle(document.documentElement);
    const color = (value) => { const probe = document.createElement("i"); probe.style.color = value; document.body.append(probe); const c = getComputedStyle(probe).color; probe.remove(); return c; };
    return { th: pick(root.querySelector("th")), td: pick(root.querySelector("tbody tr:nth-child(2) td")), firstTd: pick(root.querySelector("tbody tr:first-child td")), vertical: getComputedStyle(root.querySelector("td")).borderRightWidth,
      named: { mute: color(named.getPropertyValue("--mute")), deep: color(named.getPropertyValue("--raised-fill-deep")), edge: color(named.getPropertyValue("--raised-edge")), hairline: color(named.getPropertyValue("--hairline")), ink: color(named.getPropertyValue("--ink")) } };
  });
  const well = wrap.locator(".chat-markdown-table-scroll");
  const sizes = await well.evaluate((node) => ({ height: node.scrollHeight, client: node.clientHeight }));
  await well.evaluate(node=>node.scrollIntoView({block:"start"}));
  const log=page.locator("#chat-log"), start=await log.evaluate(node=>node.scrollTop);
  await well.locator("td").first().hover();
  await page.mouse.wheel(0,200);
  await page.waitForFunction(start=>document.querySelector("#chat-log").scrollTop>start,start);
  await page.waitForTimeout(100);
  const held = await wrap.evaluate((root) => {
    const well = root.querySelector(".chat-markdown-table-scroll").getBoundingClientRect(), th = root.querySelector("th").getBoundingClientRect();
    const last = root.querySelector("tbody tr:last-child td").getBoundingClientRect();
    return { wellTop: well.top, thTop: th.top, thBottom: th.bottom, lastBottom: last.bottom, wellBottom: well.bottom };
  });
  evidence.tall = { styles, sizes, held, ...(await measure(wrap)) };
  await shoot("tall-1280x860");
  await well.evaluate((node) => { node.scrollTop = 0; });
  const { th, td, firstTd, named } = styles;
  assert.equal(th.color, named.mute);
  assert.equal(th.background, named.deep);
  assert.equal(th.transform, "uppercase");
  assert.equal(th.under, `1px solid ${named.edge}`);
  assert.equal(th.position, "sticky");
  assert.notEqual(td.color, th.color);
  assert.notEqual(td.transform, "uppercase");
  assert.ok(Number.parseFloat(th.size) < Number.parseFloat(td.size), `header ${th.size}, body ${td.size}`);
  // rule 4: one hairline between rows, none above the first, no vertical lines
  assert.equal(td.top, `1px solid ${named.hairline}`);
  assert.match(firstTd.top, /^0px/);
  assert.equal(styles.vertical, "0px");
  assert.ok(sizes.height <= sizes.client + 1, `the tall table fits its well: ${JSON.stringify(sizes)}`);
  assert.ok(held.thTop > held.wellTop + 10, `the header is held at the chat's top: ${JSON.stringify(held)}`);
  assert.ok(held.lastBottom <= held.wellBottom + 1, `the last row is reached: ${JSON.stringify(held)}`);
});

test("an all-numbers column is right-aligned with its header; a mixed column and a marked column are not 36e", async () => {
  const wrap = await ask("numbers");
  const seen = evidence.numbers = await measure(wrap);
  await shoot("numbers-1280x860");
  const column = (index) => seen.cells.map((row) => row[index]);
  for (const [index, name] of [[1, "Waits on"], [2, "Size"]]) {
    assert.ok(column(index).every((cell) => cell.align === "right"), `${name}: ${JSON.stringify(column(index).map((cell) => cell.align))}`);
    assert.ok(column(index).every((cell) => cell.digits.includes("tabular-nums")), `${name} digits`);
  }
  assert.ok(column(0).every((cell) => cell.align === "left"), "words stay left");
  assert.ok(column(3).every((cell) => cell.align === "left"), "a mixed column stays left");
  assert.ok(column(4).every((cell) => cell.align === "left"), "an explicit left mark wins over numbers");
});

test("no element reads Copy table; the corner button copies the same text; Expand shows only when cut off 36e", async () => {
  const small = page.locator("#chat-log .chat-markdown-table-wrap").first();
  await small.scrollIntoViewIfNeeded();
  assert.equal(await page.getByText("Copy table", { exact: true }).count(), 0);
  assert.equal(await page.getByText("Expand", { exact: true }).count(), 0);
  assert.ok(await small.evaluate(node=>{
    const answer=node.closest(".chat-finished-answer"), bar=answer.querySelector(".answer-downloads");
    const download=bar.getBoundingClientRect(), corner=node.querySelector(".chat-table-controls").getBoundingClientRect();
    return !bar.querySelector('[aria-label="CSV"]').hidden && download.bottom<=corner.top+1;
  }), "PDF and CSV leave the table controls clear");
  const seen = await measure(small);
  const [copy, expand] = seen.buttons;
  assert.equal(copy.title, "Copy table");
  assert.ok(copy.left >= seen.well.right && copy.left - seen.well.right <= 8 && Math.abs(copy.top - seen.well.top) <= 1, `the copy glyph sits at the well's upper right: ${JSON.stringify({ copy, well: seen.well })}`);
  assert.equal(expand.hidden, true, "a small table has no Expand");
  await small.getByRole("button", { name: "Copy table" }).click();
  const copied = await page.evaluate(() => navigator.clipboard.readText());
  evidence.copied = copied;
  assert.equal(copied, "Order\tState\r\nO60\tWaiting\r\nO61\tGated\r\nO64\tDone\r\n");
  const tall = await measure(page.locator("#chat-log .chat-markdown-table-wrap").nth(2));
  assert.equal(tall.buttons[1].hidden, false, "a table taller than its well offers Expand");
  assert.equal(tall.buttons[1].title, "Expand table");
  // Expand opens the same table by the same rules, its copy glyph beside it
  await page.locator("#chat-log .chat-markdown-table-wrap").nth(2).getByRole("button", { name: "Expand table" }).click();
  const dialog = page.locator(".chat-artifact-dialog[open]");
  await dialog.waitFor();
  const inDialog = await dialog.evaluate((node) => ({ fits: node.querySelector(".chat-markdown-table-scroll").getBoundingClientRect().width <= node.querySelector("table").getBoundingClientRect().width + 2 + 12, header: getComputedStyle(node.querySelector("th")).textTransform, well: getComputedStyle(node.querySelector(".chat-markdown-table-scroll")).borderTopColor, copy: node.querySelector(".artifact-dialog-actions .chat-table-button")?.title, words: [...node.querySelectorAll("button")].some((button) => button.textContent.trim() === "Copy table") }));
  evidence.dialog = inDialog;
  if (out) await page.screenshot({ path: join(out, "36e-expanded-1280x860.png") });
  await page.keyboard.press("Escape");
  assert.equal(inDialog.header, "uppercase");
  assert.ok(inDialog.fits, "in the dialog the well is as wide as its table");
  assert.equal(inDialog.copy, "Copy table");
  assert.equal(inDialog.words, false);
});

test("a 14-column table wraps within the chat and the page's width does not change at 1280, 900 and 640 36e", async () => {
  const wrap = await ask("wide");
  evidence.wide = {};
  for (const width of [1920, 1280, 900, 640]) {
    await page.setViewportSize({ width, height: 860 });
    await page.waitForTimeout(250);
    await wrap.scrollIntoViewIfNeeded();
    const seen = await measure(wrap);
    await wrap.locator(".chat-markdown-table-scroll").evaluate((node) => { node.scrollLeft = 200; });
    const moved = await wrap.locator(".chat-markdown-table-scroll").evaluate((node) => node.scrollLeft);
    evidence.wide[width] = { well: seen.well, column: seen.column, scroll: seen.scroll, log: seen.log, moved, expand: seen.buttons[1].hidden === false };
    await shoot(`wide-${width}x860`);
    await wrap.locator(".chat-markdown-table-scroll").evaluate((node) => { node.scrollLeft = 0; });
    assert.ok(seen.scroll.width <= seen.scroll.client + 1, `at ${width} the table is wider than its well`);
    assert.ok(moved === 0, `at ${width} the well scrolls sideways`);
    assert.ok(seen.log.width <= seen.log.client + 1 && seen.log.page <= seen.log.view, `at ${width} the chat scrolls sideways: ${JSON.stringify(seen.log)}`);
    assert.ok(seen.wrap.left >= seen.log.left && seen.wrap.right <= width && seen.wrap.width <= seen.log.client + 1 && (width !== 1920 || seen.wrap.width > seen.column.width), `at ${width} the table row leaves its column`);
    assert.ok(evidence.wide[width].expand, `at ${width} a wide table offers Expand`);
  }
  await page.setViewportSize({ width: 1280, height: 860 });
});

test("the chat page with all four tables passes the layout measurement at 1280, 900 and 640 36e", async () => {
  evidence.layout = {};
  const kinds = ["small", "long", "tall", "numbers", "wide"];
  for (const width of [1280, 900, 640]) {
    await page.setViewportSize({ width, height: 860 });
    await page.waitForTimeout(250);
    const wraps = page.locator("#chat-log .chat-markdown-table-wrap");
    const failures = [];
    for (let index = 0; index < await wraps.count(); index++) {
      await wraps.nth(index).scrollIntoViewIfNeeded();
      await page.waitForTimeout(80);
      const found = auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#chat-log"));
      failures.push(...found.map((failure) => ({ table: kinds[index], ...failure })));
      if (out) await wraps.nth(index).screenshot({ path: join(out, `36e-${kinds[index]}-table-${width}.png`) });
    }
    evidence.layout[width] = failures;
    assert.deepEqual(failures, [], `layout at ${width}: ${JSON.stringify(failures)}`);
  }
  await page.setViewportSize({ width: 1280, height: 860 });
});
