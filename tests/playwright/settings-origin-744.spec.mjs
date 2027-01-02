import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

test("skill and memory origins are shown once, above their entries", async ({ browser }, info) => {
  const lead = { name: "agent_b", b: "fixture", toolset: [], model_assignment: { connection_id: "fixture" } };
  const reviewer = { name: "Review", b: "fixture", toolset: [] };
  const connection = { id: "fixture", label: "Local model", model: "Local model" };
  const entries = ["Lake weekend", "Studio checklist", "January receipts", "Garden plans", "Book list"];
  const sessions = Object.fromEntries(entries.map((label, index) => {
    const item = chat(`demo-${index}`, { label });
    return [item.id, item];
  }));
  const fixture = await servePage({
    state: {
      sessions, active: "demo-0",
      skills: [
        { name: "invoice-check", description: "Match a supplier invoice to its order", valid: true, enabled: true,
          capture_kind: { name: "Supplier invoice", destination: { kind: "api", service: "Stockroom" } },
          capture_service_host: "stockroom.example",
        },
        { name: "debug", description: "Check a calculation", valid: true, enabled: true, included: true },
        ...["Invoice", "Receipt", "Label", "Vehicle"].map(name => ({
          name: `capture-${name.toLowerCase()}`, description: `File the ${name.toLowerCase()} from a photo`, valid: true, enabled: false, included: true,
          capture_kind: { name, destination: { name } },
        })),
      ],
      connections: [connection],
      config: { agents: [lead, reviewer], connections: [connection] },
      profiles: { active: "Alex", names: ["Alex"] },
    },
    selected: "demo-0",
    api: { "/api/devices": { pc_name: "Studio-PC", devices: [{ name: "Alex’s phone" }] } },
  });
  const date = "2026-12-28T12:00:00Z";
  const records = [
    { name: "Server deploy steps", date, text: "Archive the tag, copy it over, run the gate, then swap.", reference: "record.fixture.workflow" },
    { name: "Report length", date, text: "Keep reports under one page.", user_requested: true, reference: "record.fixture.length" },
  ];
  const facts = [
    { subject: "Build tools", key: "Go toolchain path", date: "2026-12-28", text: "Call the toolchain by its full path.", saved_by: "agent_b" },
    { subject: "Reports", key: "Date format", date: "2026-12-28", text: "Use ISO dates in status reports.", user_requested: true },
  ];
  try {
    const sizes = [[1280, 860, 1], [304, 254, 1]];
    if (process.env.AGENTB_ORIGIN_SITE_CAPTURE) sizes.push([1920, 1200, 2], [390, 844, 2]);
    for (const [width, height, deviceScaleFactor] of sizes) {
      const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor, colorScheme: "dark" });
      try {
        let written = true;
        await context.route("**/api/skills", route => {
          if (route.request().method() !== "POST") return route.fallback();
          const { action, agent_id: id } = route.request().postDataJSON();
          if (action !== "owned-list") return route.fallback();
          return route.fulfill({ json: { owned_skills: written && id === "agent_b" ? [{ name: "server-deploy", description: "Build from a tag, run the gate, swap, verify", enabled: true }] : [] } });
        });
        await context.route("**/api/agent-memory/shared?*", route => {
          const query = new URL(route.request().url()).searchParams;
          const main = query.get("agent_id") === "agent_b";
          return route.fulfill({ json: {
            facts: main ? facts : [], record_count: main ? records.length : 0,
            records: main && query.get("records") === "body" ? records : [],
          } });
        });
        const page = await context.newPage();
        await page.goto(fixture.url + "#settings/agents");
        const card = page.locator("[data-agent-card=agent_b]");
        await expect(card).toContainText("4 notes");
        const group = page.locator(".settings-pattern-group:has([data-action='skill-add-pick'])");
        const origins = ["Written by agent_b", "Added by you", "Included with agent_b"];
        const section = async id => {
          const picker = page.locator("#settings-section-picker");
          if (await picker.isVisible()) await picker.selectOption(id);
          else await page.locator(`.settings-nav [data-id="${id}"]`).click();
        };
        await expect(group).toHaveCount(0);
        if (deviceScaleFactor === 2) await page.screenshot({ path: `${process.env.AGENTB_ORIGIN_SITE_CAPTURE}/settings-models-${width}-2x.png` });
        await section("skills");
        await expect(group.locator(".setting-origin")).toHaveText(origins);
        await expect(group.locator("[data-owned-skill]")).toHaveText(/Build from a tag, run the gate, swap, verify/);
        await expect(group.locator("[data-owned-skill]")).not.toContainText("Written by");
        await expect(group.getByText("Written by Review", { exact: true })).toHaveCount(0);
        for (const name of ["debug", "capture-invoice", "capture-receipt", "capture-label", "capture-vehicle"]) {
          const included = group.locator(`[data-skill="${name}"]`);
          await expect(included.locator(".skill-title")).toHaveText(name);
          await expect(included.locator(".skill-actions button")).toHaveCount(0);
        }
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
        await page.screenshot({path: deviceScaleFactor === 2 ? `${process.env.AGENTB_ORIGIN_SITE_CAPTURE}/settings-skills-${width}-2x.png` : info.outputPath(`skills-page-${width}.png`)});
        await section("agents");
        const skills = card.getByRole("button", { name: "Skills" });
        await skills.click();
        const menu = card.locator(".agent-capability-menu").filter({ hasText: "Written by agent_b" });
        await expect(menu).toBeVisible();
        await expect(menu.locator(".setting-origin")).toHaveText([...origins.slice(0, 2), "Included"]);
        for (const label of ["server-deploy", "invoice-check", "debug"]) {
          await expect(menu.getByRole("switch", { name: label })).toHaveCount(1);
        }
        await expect(menu.getByText("Sends to Captures/Invoice · File the invoice from a photo", { exact: true })).toHaveCount(1);
        await expect(menu.getByText("Sends to Stockroom (stockroom.example) · Match a supplier invoice to its order", { exact: true })).toHaveCount(1);
        const box = await menu.boundingBox();
        expect(box.x).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width).toBeLessThanOrEqual(width + 1);
        if (deviceScaleFactor === 1 || width === 1920) {
          const name = deviceScaleFactor === 1 ? info.outputPath(`skills-menu-${width}.png`) : `${process.env.AGENTB_ORIGIN_SITE_CAPTURE}/help-skills-1920-2x.png`;
          await page.screenshot({ path: name });
        }
        if (width === 304) {
          await menu.evaluate(node => { node.scrollTop = node.scrollHeight; });
          await page.screenshot({ path: info.outputPath("skills-menu-304-included.png") });
        }
        await page.keyboard.press("Escape");
        await expect(menu).toBeHidden();
        const review = page.locator("[data-agent-card=review]");
        await review.getByRole("button", { name: "Skills" }).click();
        await expect(review.locator(".setting-origin")).toHaveText(["Added by you", "Included"]);
        await page.keyboard.press("Escape");
        await card.getByRole("button", { name: "View" }).click();
        const table = page.locator(".profile-memory-table");
        await expect(table.locator(".memory-origin")).toHaveText(["Saved by agent_b", "You asked for"]);
        await expect(table.locator("tbody").filter({ hasText: "Saved by agent_b" })).toContainText("Server deploy steps");
        await expect(table.locator("tbody").filter({ hasText: "You asked for" })).toContainText("Report length");
        await expect(table.locator("tbody").filter({ hasText: "You asked for" })).toContainText("Date format");
        await (width === 304 ? table.locator(".memory-origin").first() : table).scrollIntoViewIfNeeded();
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
        if (deviceScaleFactor === 1 || width === 1920) {
          const name = deviceScaleFactor === 1 ? info.outputPath(`memory-origins-${width}.png`) : `${process.env.AGENTB_ORIGIN_SITE_CAPTURE}/help-memory-1920-2x.png`;
          await page.screenshot({ path: name });
        }
        if (width === 304) {
          await table.locator(".memory-origin").last().scrollIntoViewIfNeeded();
          await page.screenshot({ path: info.outputPath("memory-requested-304.png") });
        }
        await review.getByRole("button", { name: "View", exact: true }).click();
        await expect(table).toHaveCount(0);
        await expect(page.getByText("No memory for this agent.")).toBeVisible();
        written = false;
        await page.reload();
        await section("skills");
        await expect(group.getByText("No agent has written a skill yet.")).toBeVisible();
        await expect(group.locator("[data-skill]")).toHaveCount(6);
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
        await page.screenshot({path:info.outputPath(`skills-empty-${width}.png`)});
      } finally {
        await context.close();
      }
    }
  } finally {
    await fixture.close();
  }
});
