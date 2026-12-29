import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

test("Allow keeps the phone's relay route visible and identifies a Public Windows profile", async ({ browser }, info) => {
  const capture = process.env.AGENTB_PAIRING_CAPTURE;
  const offer = capture ? JSON.parse(await readFile(join(capture, "offer.json"), "utf8")) : undefined;
  const connections = [{ id: "demo", label: "Local model", model: "Local model" }];
  const sessions = Object.fromEntries(["Lake weekend", "Studio checklist", "January receipts", "Garden plans", "Book list"]
    .map((label, i) => [`demo-${i}`, chat(`demo-${i}`, { label, workspace: "", scratch: true })]));
  const fixture = await servePage({
    selected: "demo-0",
    tree: { folders: [], chats: Object.values(sessions).map(item => ({ id: item.id, name: item.label })) },
    state: {
      sessions, active: "demo-0", connections, profiles: { active: "Alex", names: ["Alex"] },
      config: { agents: [{ name: "agent_b", b: "demo", toolset: [] }], connections },
    },
    api: { "/api/broker/account/methods": { providers: ["google"] } },
  });
  try {
    const desktop = await browser.newContext({ viewport: { width: 1280, height: 860 }, colorScheme: "dark" });
    try {
      let lan = "blocked";
      const page = await desktop.newPage();
      await page.route("**/api/broker/status", route => route.fulfill({ json: {
        state: "phone connected", route: "relay", pc_name: "Studio-PC", paired_device: "Alex’s phone", lan,
      } }));
      await page.route("**/api/broker", route => {
        expect(route.request().postDataJSON()).toEqual({ action: "lan-allow" });
        lan = "public_network";
        return route.fulfill({ json: {} });
      });
      await page.goto(fixture.url + "?setup=skip#settings/devices");
      const content = page.locator("#settings-page .settings-content");
      await content.getByRole("button", { name: "Allow", exact: true }).click();
      const blocked = content.getByText("Blocked: this Wi-Fi is set to Public in Windows");
      await expect(blocked).toBeVisible();
      await expect(content.getByText("Phone connected · relay")).toBeVisible();
      await expect(content.getByRole("button", { name: "Allow", exact: true })).toHaveCount(0);
      await blocked.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#settings-page .settings-content"))).toEqual([]);
      await page.screenshot({ path: info.outputPath("public-network-1280.png") });
      lan = "on";
      await expect(content.getByText("On", { exact: true })).toBeVisible();
    } finally { await desktop.close(); }
    if (capture) {
      const website = await browser.newContext({ viewport: { width: 1920, height: 1200 }, deviceScaleFactor: 2, colorScheme: "dark" });
      try {
        const page = await website.newPage();
        await page.route("**/api/broker/status", route => route.fulfill({ json: {
          state: "holding", pc_name: "Studio-PC", paired_device: "Alex’s phone", lan: "on", offer,
        } }));
        await page.goto(fixture.url + "?setup=skip#settings/devices");
        await expect(page.getByRole("img", { name: "Pairing QR code" })).toBeVisible();
        await page.evaluate(() => document.fonts.ready);
        await page.screenshot({ path: join(capture, "help-pair-pc-1920-2x.png") });
      } finally { await website.close(); }
    }
  } finally { await fixture.close(); }
});
