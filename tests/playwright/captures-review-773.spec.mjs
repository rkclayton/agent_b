import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

const stamp = "2026-12-29T16:30:00Z";
const picture = (name) => `data:image/jpeg;base64,${readFileSync(new URL(`../../internal/capturing/testdata/router/images/${name}.jpg`, import.meta.url)).toString("base64")}`;
const kinds = [
  { name: "Invoice", destination: "Invoices" }, { name: "Receipt", destination: "Expenses" },
  { name: "Label", destination: "Stockroom" }, { name: "Vehicle", destination: "Fleet" },
];
const schema = [{ name: "vendor", type: "text" }, { name: "total", type: "number" }];
const seed = [
  { id: "reading", name: "January paperwork", status: "received", at: "2026-12-29T16:40:00Z", photo: "invoice-02" },
  { id: "check", name: "Birchline Supply 03", kind: "Invoice", destination: "Invoices", status: "inbox", at: "2026-12-29T16:35:00Z", photo: "invoice-03", can_send: true, can_correct: true, can_move: true, reasons: [{ detail: "Could not find total in the photo text." }] },
  { id: "offline", name: "Spruce Café", kind: "Receipt", destination: "Expenses", status: "waiting", at: stamp, photo: "receipt-03", reasons: [{ detail: "Waiting for the Expenses share." }] },
  { id: "filed", name: "Birchline Supply 01", kind: "Invoice", destination: "Invoices", status: "delivered", at: "2026-12-29T15:58:00Z", photo: "invoice-01", can_correct: true, can_move: true, can_take_back: true },
  { id: "api", name: "Sundial Lamp", kind: "Label", destination: "Stockroom", status: "delivered", at: "2026-12-29T15:45:00Z", photo: "label-01", why: "This destination can’t be taken back from here." },
  { id: "pdf", name: "Parking statement", status: "waiting", at: "2026-12-29T15:30:00Z", original: { name: "parking-december.pdf", media_type: "application/pdf" } },
].map((item) => ({ ...item, revision: 0 }));

test("Workflows shows the designed states and follows paired changes", async ({ browser }, info) => {
  const entries = ["Lake weekend", "Studio checklist", "January receipts", "Garden plans", "Book list"];
  const sessions = Object.fromEntries(entries.map((name, i) => [`demo-${i}`, chat(`demo-${i}`, { label: name })]));
  const connection = { id: "fixture", label: "Local model", model: "Local model" };
  const fixture = await servePage({ selected: "demo-0", state: {
    sessions, active: "demo-0", connections: [connection], profiles: { active: "Alex", names: ["Alex"] },
    config: { agents: [{ name: "agent_b", b: "fixture", toolset: [] }], connections: [connection] },
  }, api: { "/api/devices": { pc_name: "Studio-PC", devices: [{ name: "Alex’s phone" }] } } });
  const output = process.env.AGENTB_CAPTURES_SITE_CAPTURE;
  const context = await browser.newContext({ viewport: output ? { width: 1920, height: 1200 } : { width: 1280, height: 860 }, deviceScaleFactor: output ? 2 : 1, colorScheme: "dark" });
  const captures = new Map(seed.map((item) => [item.id, { ...item }]));
  const corrected = new Map();
  const fullPreviews = [];
  const history = new Map([["filed", [{ at: stamp, step: "delivered", destination: "Invoices", who: "router" }]]]);
  const needs = () => [...captures.values()].filter((item) => ["inbox", "taken_back"].includes(item.status)).length;
  const record = (id, step, more = {}) => history.set(id, [...history.get(id) || [], { at: stamp, step, who: "Alex’s phone", ...more }]);
  const on = { value: false };
  await context.route("**/api/files/captures/review", async (route) => {
    const request = route.request().postDataJSON();
    const { action, id, filter } = request;
    const item = captures.get(id);
    if (action === "capabilities") return route.fulfill({ json: { kinds_on: on.value, kinds, needs_review: on.value ? needs() : 0 } });
    if (action === "list") {
      const items = [...captures.values()].filter((row) => (!filter.kind || row.kind === filter.kind) &&
        (!filter.status || (filter.status === "inbox" ? ["inbox", "taken_back"].includes(row.status) : row.status === filter.status)) &&
        (!filter.search || row.name.toLowerCase().includes(filter.search.toLowerCase())));
      return route.fulfill({ json: { items, needs_review: needs(), kinds_on: true } });
    }
    if (action === "take_back_batch" || action === "put_back_batch") {
      expect(request.items.map((item) => item.id)).toEqual(["filed"]);
      const row = captures.get("filed");
      expect(request.items[0].revision).toBe(row.revision);
      const undo = action === "take_back_batch";
      Object.assign(row, { status: undo ? "taken_back" : "delivered", can_take_back: !undo, can_put_back: undo });
      row.revision++;
      return route.fulfill({ json: { done: 1, done_ids: [row.id], failures: [] } });
    }
    if (!item) return route.fulfill({ status: 404, json: { error: "This capture is unavailable" } });
    if (action === "photo") {
      if (!request.small) fullPreviews.push(id);
      return item.photo ? route.fulfill({ json: { image: picture(item.photo) } }) : route.fulfill({ status: 404, json: { error: "No picture" } });
    }
    if (action === "get") return route.fulfill({ json: {
      capture: item, preview: item.original || { name: item.photo + ".jpg", media_type: "image/jpeg" },
      schema: item.kind ? schema : [], fields: { values: { vendor: corrected.get(id) || item.name, total: item.id === "check" ? "" : "111.00" } }, history: history.get(id) || [],
    } });
    if (action === "correct") {
      corrected.set(id, request.value);
      record(id, "corrected", { field: request.field, before: item.name, after: request.value });
    }
    if (action === "move") {
      record(id, "moved", { from: item.kind, to: request.kind });
      item.kind = request.kind;
      item.destination = kinds.find((kind) => kind.name === request.kind).destination;
    }
    if (action === "take_back") {
      Object.assign(item, { status: "taken_back", can_take_back: false, can_correct: false, can_move: false, can_put_back: true });
      record(id, "taken_back");
    }
    if (action === "put_back") {
      Object.assign(item, { status: "delivered", can_take_back: true, can_correct: true, can_move: true, can_put_back: false });
      record(id, "put_back", { destination: item.destination });
    }
    if (action === "remove") captures.delete(id);
    item.revision++;
    return route.fulfill({ json: { ok: true } });
  });
  try {
    const page = await context.newPage();
    await page.goto(fixture.url);
    await fixture.answer;
    const trigger = page.getByRole("button", { name: /^Workflows/ });
    await expect(trigger).toHaveCount(0);
    on.value = true;
    fixture.emit({ type: "config.changed", data: { config: { agents: [{ name: "agent_b", b: "fixture", toolset: [] }], connections: [connection] } } });
    await expect(trigger).toHaveAccessibleName("Workflows, 1 needs review");
    await page.getByRole("button", { name: "Archived chats" }).focus();
    await page.keyboard.press("Tab");
    await expect(trigger).toBeFocused();
    await page.keyboard.press("Enter");
    const dialog = page.getByRole("dialog", { name: "Workflows" });
    const list = dialog.getByRole("region", { name: "Recent items" });
    const details = dialog.getByRole("region", { name: "Item details" });
    const search = dialog.getByRole("searchbox", { name: "Search items" });
    await expect(dialog.getByRole("combobox", { name: "Filter by workflow" }).getByRole("option", { name: "All workflows" })).toHaveCount(1);
    await expect(search).toBeFocused();
    await expect(list.getByRole("button", { name: "Birchline Supply 03, Needs you" })).toBeVisible();
    const tree = await dialog.ariaSnapshot();
    for (const label of ["Reading", "Needs you", "Waiting to send", "Invoice to Invoices", "Label to Stockroom"]) expect(tree).toContain(label);
    const shot = async (name) => {
      await expect(details.locator("img")).toHaveAttribute("src", /^data:image\/jpeg/);
      await page.screenshot({ path: output ? `${output}/captures-${name}-1920-2x.png` : info.outputPath(`captures-${name}.png`) });
      await dialog.screenshot({ path: info.outputPath(`capture-detail-${name}.png`) });
    };
    await shot("reading");
    await list.getByRole("button", { name: /^Birchline Supply 03/ }).click();
    await expect(details.getByRole("button", { name: "Send to Invoices" })).toBeVisible();
    await expect(details.getByRole("textbox", { name: "Total" })).toHaveAttribute("aria-invalid", "true");
    await expect(details.getByRole("textbox", { name: "Vendor" })).toHaveValue("Birchline Supply 03");
    await shot("review");
    await list.getByRole("button", { name: /^Spruce Café/ }).click();
    await expect(details.getByText("Waiting for the Expenses share.")).toBeVisible();
    await expect(details.getByRole("button", { name: "Undo", exact: true })).toHaveCount(0);
    await shot("waiting");
    await list.getByRole("button", { name: /^Sundial Lamp/ }).click();
    await expect(details.getByText("This destination can’t be taken back from here.")).toBeVisible();
    await expect(details.getByRole("textbox", { name: "Vendor" })).toHaveAttribute("readonly", "");
    await shot("irreversible");
    const undoDay = list.getByRole("button", { name: "Undo 1" });
    await undoDay.focus();
    await expect(undoDay).toHaveCSS("opacity", "1");
    await search.fill("Birchline Supply 01");
    await expect(list.getByRole("button", { name: /^Birchline Supply 03/ })).toHaveCount(0);
    await expect(details.getByRole("heading", { name: "Birchline Supply 01" })).toBeVisible();
    await shot("history");
    const filed = captures.get("filed");
    filed.kind = "Receipt";
    filed.destination = "Expenses";
    filed.revision++;
    record("filed", "moved", { from: "Invoice", to: "Receipt" });
    fixture.emit({ type: "capture.review.changed", data: { id: "filed", revision: filed.revision } });
    await expect(list.getByRole("button", { name: "Birchline Supply 01, Receipt to Expenses" })).toBeVisible();
    await expect(details.getByText("Alex’s phone moved it from Invoice to Receipt")).toBeVisible();
    await details.getByRole("textbox", { name: "Vendor" }).fill("Birchline Co.");
    expect(corrected.size).toBe(0);
    await details.getByRole("button", { name: "Save" }).press("Enter");
    await expect(details.getByText(/changed Vendor.*Birchline Co\./)).toBeVisible();
    await details.getByRole("button", { name: "Undo", exact: true }).press("Enter");
    await expect(details.getByRole("button", { name: "Put back in Expenses" })).toBeVisible();
    await shot("taken-back");
    await details.getByRole("button", { name: "Put back in Expenses" }).press("Enter");
    await expect(details.getByText("Sent to Expenses")).toBeVisible();
    await list.getByRole("button", { name: "Undo 1" }).press("Enter");
    await expect(list.getByRole("button", { name: "Birchline Supply 01, Needs you" })).toBeVisible();
    await list.getByRole("button", { name: "Put back 1" }).press("Enter");
    await expect(list.getByRole("button", { name: "Birchline Supply 01, Receipt to Expenses" })).toBeVisible();
    await search.fill("");
    await list.getByRole("button", { name: /^Birchline Supply 03/ }).click();
    await details.getByRole("button", { name: "Delete", exact: true }).press("Enter");
    const confirm = page.getByRole("dialog", { name: "Delete this photo permanently?" });
    await expect(confirm.getByRole("button", { name: "Cancel" })).toBeFocused();
    await page.screenshot({ path: output ? `${output}/captures-delete-1920-2x.png` : info.outputPath("captures-delete.png") });
    await confirm.screenshot({ path: info.outputPath("capture-detail-delete.png") });
    await page.keyboard.press("Enter");
    await expect(confirm).toHaveCount(0);
    expect(captures.has("check")).toBe(true);
    const pdf = captures.get("pdf");
    pdf.status = "inbox";
    fixture.emit({ type: "capture.review.changed", data: { id: pdf.id, revision: ++pdf.revision } });
    await list.getByRole("button", { name: "Parking statement, Needs you" }).click();
    const preview = details.locator("figure");
    await expect(preview.getByText("parking-december.pdf")).toBeVisible();
    await expect(preview.getByText("application/pdf")).toBeVisible();
    await expect(preview.getByText("Picture unavailable")).toHaveCount(0);
    expect(fullPreviews).not.toContain("pdf");
    await details.getByRole("button", { name: "Delete", exact: true }).click();
    await expect(page.getByRole("dialog", { name: "Delete this item permanently?" })).toBeVisible();
    await page.keyboard.press("Escape");
    for (const width of [680, 390, 304]) {
      await page.setViewportSize({ width, height: 844 });
      const result = await dialog.evaluate((node) => ({ width: node.clientWidth, content: node.scrollWidth }));
      expect(result.content).toBeLessThanOrEqual(result.width + 1);
    }
    await page.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
  } finally {
    await context.close();
    await fixture.close();
  }
});
