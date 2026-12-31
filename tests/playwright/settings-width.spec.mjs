import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

const connection = { id: "one", label: "Local model", model: "Local model", base_url: "http://127.0.0.1:1234" };
const names = ["Lake weekend", "Studio checklist", "January receipts", "Garden plans", "Book list"];

async function withSettings(browser, width, height, section, check) {
  const sessions = Object.fromEntries(names.map((label, i) => [`demo-${i}`, chat(`demo-${i}`, { label })]));
  const fixture = await servePage({ selected: "demo-0", state: {
    sessions, active: "demo-0", connections: [connection], profiles: { active: "Alex", names: ["Alex"] },
    config: { agents: [{ name: "agent_b", b: "one", skills: {}, toolset: [] }], connections: [connection] },
  }, api: { "/api/broker/status": { state: "phone connected", pc_name: "Studio-PC", paired_device: "Alex’s phone" } } });
  const page = await browser.newPage({ viewport: { width, height }, colorScheme: "dark" });
  try {
    await page.goto(fixture.url + "?setup=skip");
    await fixture.answer;
    await page.evaluate(section => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section } })), section);
    await page.locator("#settings-page").waitFor();
    await check(page);
  } finally {
    await page.close();
    await fixture.close();
  }
}

for (const [width, height, sideMenu] of [[1100, 650, true], [700, 900, true], [600, 900, false], [640, 900, false], [641, 900, true]]) {
  test(`Settings uses width for navigation at ${width} × ${height}`, async ({ browser }) => {
    await withSettings(browser, width, height, "agents", async (page) => {
      const nav = page.locator(".settings-nav");
      const picker = page.locator("#settings-section-picker");
      if (sideMenu) {
        await expect(nav).toBeVisible({ timeout: 1200 });
        await expect(picker).toBeHidden();
      } else {
        await expect(picker).toBeVisible({ timeout: 1200 });
        await expect(nav).toBeHidden();
      }
    });
  });
}

test("a short Settings sidebar scrolls independently and opens at its selected last page", async ({ browser }) => {
  await withSettings(browser, 1100, 400, "about", async (page) => {
    const nav = page.locator(".settings-nav");
    const selected = nav.getByRole("button", { name: "About", exact: true });
    await expect(nav).toBeVisible({ timeout: 1200 });
    await expect(selected).toBeFocused();
    await expect(selected).toBeInViewport({ ratio: 1 });
    const scroll = await nav.evaluate(node => ({ position: node.scrollTop, overflow: getComputedStyle(node).overflowY, height: node.scrollHeight }));
    expect(scroll.position).toBeGreaterThan(0);
    expect(scroll.overflow).toBe("auto");
    expect(scroll.height).toBeGreaterThan(400);
  });
});

for (const [width, height] of [[1100, 650], [700, 900], [641, 900], [800, 900]]) {
  test(`every Settings section fits beside the menu at ${width} × ${height}`, async ({ browser }, info) => {
    await withSettings(browser, width, height, "agents", async (page) => {
      const nav = page.locator(".settings-nav");
      const pane = page.locator(".settings-content");
      const ids = await nav.locator("button").evaluateAll(buttons => buttons.map(button => button.dataset.id));
      expect(ids.length).toBeGreaterThan(5);
      for (const id of ids) {
        await nav.locator(`[data-id="${id}"]`).click();
        await expect(nav.locator('[aria-current="page"]')).toHaveAttribute("data-id", id);
        const layout = await pane.evaluate(node => {
          const outer = node.getBoundingClientRect();
          const overflow = [...node.querySelectorAll("button, input, select, h2, h3, [role=switch]")].flatMap(control => {
            if (!control.checkVisibility() || control.closest("[hidden], table")) return [];
            const bounds = control.getBoundingClientRect();
            return bounds.left < outer.left - 1 || bounds.right > outer.right + 1 ? [control.getAttribute("aria-label") || control.textContent.trim() || control.outerHTML.slice(0, 130)] : [];
          });
          return { extra: node.scrollWidth - node.clientWidth, overflow };
        });
        expect.soft(layout.extra, id + " content width").toBeLessThanOrEqual(1);
        expect.soft(layout.overflow, id + " visible controls").toEqual([]);
        if (width === 1100 || width === 700) await page.screenshot({ path: info.outputPath(`settings-${width}-${id}.png`) });
      }
    });
  });
}
