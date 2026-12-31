import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

const tools = ["read_file", "web_search", "call_service", "shell"].map(name => ({ name }));
const skills = [
  { name: "scan-invoices", description: "File invoices from the shared scanner folder.", capture: { name: "Invoices" }, capture_folder: "C:/Studio/Scanner", enabled: true, valid: true },
  { name: "phone-invoices", description: "File invoices from a phone.", capture: { name: "Phone invoices" }, enabled: true, valid: true },
  { name: "invoice", description: "Find the vendor and total.", capture_kind: { destination: { kind: "folder", name: "Invoices" } }, enabled: true, valid: true },
  { name: "debug", description: "Find the cause before making a change.", included: true, enabled: true, valid: true },
];

const agent = { id: "review", name: "Review", b: "one", toolset: ["read_file", "web_search"] };

async function openCapabilities(browser, viewport, deviceScaleFactor = 1, catalog = skills) {
  const fixture = await servePage({ selected: "demo-0", state: {
    sessions: { "demo-0": chat("demo-0", { label: "Studio checklist", agent_id: "review" }) },
    connections: [{ id: "one", label: "Local model", model: "Local model" }],
    profiles: { active: "Alex", names: ["Alex"] },
    tools, skills: catalog,
    config: { agents: [agent, { name: "Studio assistant", b: "one" }], connections: [{ id: "one", label: "Local model", model: "Local model" }] },
  } });
  const page = await browser.newPage({ viewport, deviceScaleFactor, colorScheme: "dark" });
  await page.goto(fixture.url + "?setup=skip#settings/agents");
  await expect(page.locator("#settings-page")).toBeVisible();
  return { page, fixture, card: page.locator("[data-agent-card=review]") };
}

async function checkColumn(menu, expected) {
  await expect(menu.getByRole("switch")).toHaveCount(expected, { timeout: 1500 });
  expect(await menu.locator("input[type=checkbox]").count()).toBe(0);
  const layout = await menu.evaluate(node => {
    const switches = [...node.querySelectorAll('[role="switch"]')].map(control => {
      const box = control.getBoundingClientRect();
      return { x: box.x, width: box.width, height: box.height, rowHeight: control.closest(".settings-capability-row").getBoundingClientRect().height };
    });
    const span = key => Math.max(...switches.map(row => row[key])) - Math.min(...switches.map(row => row[key]));
    return { sizes: [span("width"), span("height")], column: span("x"), rows: span("rowHeight"), first: [switches[0].width, switches[0].height, switches[0].rowHeight] };
  });
  for (const delta of [...layout.sizes, layout.column, layout.rows]) expect(delta).toBeLessThanOrEqual(1);
  return layout.first;
}

for (const scale of [1, 2]) {
  test(`Tools and Skills align switches at ${scale * 100}%`, async ({ browser }, info) => {
    const { page, fixture, card } = await openCapabilities(browser, { width: 1440 / scale, height: 960 / scale }, scale);
    try {
      await card.getByRole("button", { name: "Tools", exact: true }).click();
      const toolsMenu = card.locator(".agent-capability-menu:visible");
      const size = await checkColumn(toolsMenu, tools.length);
      await toolsMenu.screenshot({ path: info.outputPath(`tools-${scale}.png`) });
      await page.keyboard.press("Escape");
      await card.getByRole("button", { name: "Skills", exact: true }).click();
      const skillsMenu = card.locator(".agent-capability-menu:visible");
      expect(await checkColumn(skillsMenu, skills.length + 1)).toEqual(size);
      for (const skill of skills) {
        const row = skillsMenu.locator(".settings-capability-row").filter({ has: page.getByRole("switch", { name: skill.name, exact: true }) });
        await expect(row.locator(".setting-skill-detail")).toContainText(skill.description);
        await expect(row.locator(".setting-skill-detail")).toHaveAttribute("title", new RegExp(skill.description));
      }
      await expect(skillsMenu.getByText(/^Sends to Captures\/Invoices · Find the vendor/)).toBeVisible();
      await expect(skillsMenu.getByRole("button", { name: "Pause watching" })).toHaveCount(1);
      await expect(skillsMenu.getByRole("button", { name: "Pause watching" })).toHaveAttribute("title", /C:\/Studio\/Scanner/);
      await skillsMenu.screenshot({ path: info.outputPath(`skills-${scale}.png`) });
    } finally { await page.close(); await fixture.close(); }
  });
}

test("tool changes and a watched-folder pause and resume use the page Save", async ({ browser }) => {
  const { page, fixture, card } = await openCapabilities(browser, { width: 700, height: 600 });
  try {
    const posts = (action) => fixture.asked.filter(call => call === `POST /api/${action}`).length;
    const save = page.getByRole("button", { name: "Save", exact: true });
    await card.getByRole("button", { name: "Tools", exact: true }).click();
    const tool = card.getByRole("switch", { name: "call_service", exact: true });
    await tool.click();
    await expect(tool).toHaveAttribute("aria-checked", "true");
    expect(posts("agents")).toBe(0);
    await page.keyboard.press("Escape");
    await card.getByRole("button", { name: "Skills", exact: true }).click();
    await card.getByRole("button", { name: "Pause watching" }).click();
    await expect(card.getByRole("button", { name: "Resume watching" })).toBeVisible();
    expect(posts("skills")).toBe(2); // the owned skills list is loaded when Settings opens
    await page.keyboard.press("Escape");
    const [change, update] = await Promise.all([
      page.waitForRequest(request => request.url().endsWith("/api/skills") && request.method() === "POST" && request.postDataJSON().action === "capture-pause"),
      page.waitForRequest(request => request.url().endsWith("/api/agents") && request.method() === "POST"),
      save.click(),
    ]);
    expect(change.postDataJSON()).toEqual({ action: "capture-pause", name: "scan-invoices", agent_id: "review", enabled: true });
    expect(update.postDataJSON()).toMatchObject({ action: "update", id: "review", tools: ["read_file", "web_search", "call_service"] });
  } finally { await page.close(); await fixture.close(); }
});

test("every included skill shows its description", async ({ browser }) => {
  const fs = await import("node:fs");
  const root = "internal/skills/included";
  const catalog = fs.readdirSync(root, { withFileTypes: true }).filter(item => item.isDirectory()).map(item => {
    const header = fs.readFileSync(`${root}/${item.name}/SKILL.md`, "utf8").split("---")[1];
    const description = header.match(/^description: (.+)$/m)?.[1].trim();
    expect(description, item.name).toBeTruthy();
    return { name: item.name, description, included: true, valid: true, enabled: true };
  });
  expect(catalog.length).toBeGreaterThan(0);
  const { page, fixture, card } = await openCapabilities(browser, { width: 1100, height: 760 }, 1, catalog);
  try {
    await card.getByRole("button", { name: "Skills", exact: true }).click();
    for (const skill of catalog) {
      const row = card.locator(".agent-skill-menu .settings-capability-row").filter({ has: page.getByRole("switch", { name: skill.name, exact: true }) });
      await expect(row.locator("small")).toHaveText(skill.description);
    }
  } finally { await page.close(); await fixture.close(); }
});

test("Settings menus keep like controls aligned", async ({ browser }, info) => {
  const { page, fixture } = await openCapabilities(browser, { width: 1280, height: 900 });
  try {
    const nav = page.locator(".settings-nav button");
    const sections = await nav.evaluateAll(nodes => nodes.map(node => node.dataset.id));
    expect(sections.length).toBeGreaterThan(5);
    const seen = new Set();
    for (const id of sections) {
      await page.locator(`.settings-nav [data-id="${id}"]`).click();
      const controls = page.locator('.settings-content :is([data-action="setting-menu-toggle"], select):visible');
      for (const [i, control] of (await controls.all()).entries()) {
        const name = await control.evaluate(el => el.getAttribute("aria-label") || el.dataset.path || el.id || el.name);
        const path = info.outputPath(`${id}-${i}-${name.replace(/[^a-z0-9_-]/gi, "-")}.png`);
        if (await control.evaluate(el => el.tagName === "SELECT")) {
          if (await control.isEnabled()) {
            await control.click();
            await page.keyboard.press("Escape");
          }
          // Native popups are outside page screenshots. Show the same options as a listbox.
          const list = await control.evaluateHandle(el => {
            const copy = el.cloneNode(true);
            copy.removeAttribute("id");
            copy.size = Math.max(2, copy.options.length);
            copy.style.cssText = "position:fixed;inset:8px auto auto 8px;z-index:9999;width:max-content;height:auto;color-scheme:dark;background:#16191d;opacity:1";
            copy.disabled = false;
            document.body.append(copy);
            return copy;
          });
          try {
            await list.asElement().screenshot({ path });
            const boxes = await list.evaluate(el => [...el.options].map(option => {
              const { x, width, height } = option.getBoundingClientRect();
              return [x, width, height];
            }));
            for (const box of boxes) box.forEach((v, j) => expect(Math.abs(v - boxes[0][j])).toBeLessThanOrEqual(1));
          } finally { await list.evaluate(el => el.remove()); }
        } else {
          await control.click();
          seen.add(name);
          const menu = page.locator(".setting-menu:visible");
          await menu.screenshot({ path });
          for (const selector of ['[role="switch"]', 'input[type="checkbox"]']) {
            const boxes = await menu.locator(selector).evaluateAll(items => items.map(item => {
              const { x, width, height } = item.getBoundingClientRect();
              return [x, width, height];
            }));
            for (const box of boxes) box.forEach((v, j) => expect(Math.abs(v - boxes[0][j])).toBeLessThanOrEqual(1));
          }
          await page.keyboard.press("Escape");
        }
      }
    }
    expect([...seen]).toEqual(expect.arrayContaining(["Tools", "Skills", "In use by"]));
  } finally { await page.close(); await fixture.close(); }
});
