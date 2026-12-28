import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

test("Settings counts saved records and removes one after confirmation", async ({ browser }, info) => {
  const date = "2026-12-28T12:00:00Z";
  const agent = { name: "agent_b", b: "fixture", toolset: [] };
  const connection = { id: "fixture", label: "Local model", model: "Local model" };
  const entries = ["Lake weekend", "Studio checklist", "January receipts", "Garden plans", "Book list"];
  const sessions = Object.fromEntries(entries.map((label, index) => {
    const item = chat(`demo-${index}`, { label });
    return [item.id, item];
  }));
  const fixture = await servePage({
    state: {
      sessions,
      active: "demo-0",
      connections: [connection],
      config: { agents: [agent], connections: [connection] },
      profiles: { active: "Alex", names: ["Alex"] },
    },
    selected: "demo-0",
    api: { "/api/devices": { pc_name: "Studio-PC", devices: [{ name: "Alex’s phone" }] } },
  });
  const records = [
    { name: "Fixture handoff", date, text: "Keep the handoff checklist beside the draft.", reference: "record.fixture.handoff" },
    { name: "Review checklist", date, text: "Verify the totals before sending the summary.", reference: "record.fixture.review" },
  ];
  const context = await browser.newContext({ viewport: { width: 1280, height: 860 }, colorScheme: "dark" });
  try {
    await context.route("**/api/agent-memory/shared?*", route => {
      const query = new URL(route.request().url()).searchParams;
      return route.fulfill({ json: {
        facts: [], notes: [], record_count: records.length, records: query.get("records") === "body" ? records : [],
      } });
    });
    await context.route("**/api/agent-memory/remove", route => {
      const body = route.request().postDataJSON();
      expect(body).toMatchObject({ agent_id: "agent_b", reference: records[0].reference, confirm: true });
      records.shift();
      return route.fulfill({ json: { removed: true } });
    });
    const page = await context.newPage();
    await page.goto(fixture.url + "#settings/agents");
    const card = page.locator("[data-agent-card=agent_b]");
    await expect(card).toContainText("2 notes");
    const view = card.getByRole("button", { name: "View" });
    const table = page.locator(".profile-memory-table");
    await view.click();
    await expect(table).toContainText("Keep the handoff checklist beside the draft.");
    await expect(table).toContainText("Review checklist");
    await table.scrollIntoViewIfNeeded();
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
    await page.screenshot({ path: info.outputPath("memory-records-1280.png") });
    if (process.env.AGENTB_MEMORY_SITE_CAPTURE) {
      for (const size of [1920, 390]) {
        const shot = await browser.newContext({ viewport: { width: size, height: size === 1920 ? 1200 : 844 }, deviceScaleFactor: 2, colorScheme: "dark" });
        try {
          await shot.route("**/api/agent-memory/shared?*", route => route.fulfill({ json: {
            facts: [], notes: [], record_count: records.length,
            records: new URL(route.request().url()).searchParams.get("records") === "body" ? records : [],
          } }));
          const capture = await shot.newPage();
          await capture.goto(fixture.url + "#settings/agents");
          await expect(capture.locator("[data-agent-card=agent_b]")).toContainText("2 notes");
          await capture.screenshot({ path: `${process.env.AGENTB_MEMORY_SITE_CAPTURE}/settings-models-${size}-2x.png` });
          if (size === 1920) {
            await capture.locator("[data-agent-card=agent_b]").getByRole("button", { name: "View" }).click();
            await expect(capture.locator(".profile-memory-table")).toContainText("Review checklist");
            await capture.locator(".profile-memory-table").scrollIntoViewIfNeeded();
            await capture.screenshot({ path: `${process.env.AGENTB_MEMORY_SITE_CAPTURE}/help-memory-1920-2x.png` });
          }
        } finally {
          await shot.close();
        }
      }
    }
    await table.getByRole("row", { name: /Fixture handoff/ }).getByRole("button", { name: "Remove" }).click();
    await expect(table).toContainText("Fixture handoff");
    await page.locator("[data-card=confirm] .danger").click();
    await expect(card).toContainText("1 note");
    await expect(table).not.toContainText("Fixture handoff");
    await expect(table).toContainText("Review checklist");
  } finally {
    await context.close();
    await fixture.close();
  }
});
