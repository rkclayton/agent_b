import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

test("Windows advice stays actionable after cancellation and closes on Allow or Not now", async ({ browser }, info) => {
  const sessions = Object.fromEntries(["Lake weekend", "Studio checklist", "January receipts", "Garden plans", "Book list"]
    .map((label, i) => [`demo-${i}`, chat(`demo-${i}`, { label, workspace: "", scratch: true })]));
  const connections = [{ id: "one", label: "Local model", model: "Local model" }];
  const fixture = await servePage({
    selected: "demo-0",
    state: { sessions, active: "demo-0", connections, profiles: { active: "Alex", names: ["Alex"] },
      config: { agents: [{ name: "agent_b", b: "one", toolset: [] }], connections } },
    tree: { folders: [], chats: Object.values(sessions).map(item => ({ id: item.id, name: item.label })) },
    api: { "/api/broker/status": { state: "phone connected", route: "local", pc_name: "Studio-PC", paired_device: "Alex’s phone", lan: "unreachable" } },
  });
  try {
    for (const [advice, width, height] of [["existing", 1280, 860], ["new", 390, 844]]) {
      const page = await browser.newPage({ viewport: { width, height }, colorScheme: "dark" });
      try {
        let claims = 0, grants = 0;
        await page.route("**/api/broker", (route) => {
          const { action } = route.request().postDataJSON();
          if (action === "lan-advice") return route.fulfill({ json: { advice: ++claims === 1 ? advice : "" } });
          expect(action).toBe("lan-allow");
          if (++grants === 1) return route.fulfill({ status: 502, json: { error: "Windows permission was not given" } });
          return route.fulfill({ json: { ok: true } });
        });
        await page.goto(fixture.url + "?setup=skip");
        await page.waitForSelector(".chat-welcome", { state: "attached" });
        await page.evaluate(() => document.fonts.ready);
        await page.evaluate(async () => {
          const { updateLANAdvice } = await import("/static/js/lan-advice.js");
          await updateLANAdvice(document, () => { throw Error("remote claimed"); }, true, {});
        });
        fixture.emit({ type: "lan.changed", data: { available: true } });
        const card = page.getByRole("dialog", { name: advice === "new" ? "Let your phone connect over your own network?" : "Windows is blocking your phone on this network" });
        await expect(card).toBeVisible();
        await expect(card.getByText("agent_b noticed")).toBeVisible();
        await expect(card.getByText("Faster, and it stays in your home or office. Windows will ask you once.")).toBeVisible();
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "dialog[open]"))).toEqual([]);
        await page.screenshot({ path: info.outputPath("advice-" + width + ".png") });
        if (advice === "existing") {
          const allow = card.getByRole("button", { name: "Allow" });
          await allow.click();
          await expect(card.getByText("Windows permission was not given")).toBeVisible();
          await expect(allow).toBeEnabled();
          await allow.click();
        } else {
          await card.getByRole("button", { name: "Not now" }).click();
        }
        await expect(card).toHaveCount(0);
        expect(grants).toBe(advice === "existing" ? 2 : 0);
        expect(claims).toBe(1);
        await page.goto(fixture.url + "?setup=skip#settings/devices");
        const content = page.locator("#settings-page .settings-content");
        await expect(content.getByText("Phone connected · local")).toBeVisible();
        const reason = content.getByText("Your phone is on this network but can't reach this PC. Another firewall or the Wi-Fi's guest setting may be blocking it.");
        await expect(reason).toBeVisible();
        await expect(content.getByRole("button", { name: "Allow", exact: true })).toHaveCount(0);
        await reason.scrollIntoViewIfNeeded();
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#settings-page .settings-content"))).toEqual([]);
        await page.screenshot({ path: info.outputPath("unreachable-" + width + ".png") });
      } finally { await page.close(); }
    }
  } finally { await fixture.close(); }
});
