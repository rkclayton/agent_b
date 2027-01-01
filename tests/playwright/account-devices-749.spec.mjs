import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

test("Account is first in Account & devices and a failed launch keeps the code link", async ({ browser }, info) => {
  const connections = [{ id: "local", label: "Local model", model: "Local model" }];
  const sessions = Object.fromEntries(["Lake weekend", "Studio checklist", "January receipts", "Garden plans", "Book list"]
    .map((label, i) => [`demo-${i}`, chat(`demo-${i}`, { label, history_total: 3, workspace: "", scratch: true })]));
  const address = "https://accounts.example.test/authorize?state=a%2Bb&scope=openid";
  const pairPhoto = process.env.AGENTB_PAIRING_CAPTURE;
  const offer = pairPhoto ? JSON.parse(await readFile(join(pairPhoto, "offer.json"), "utf8")) : undefined;
  const fixture = await servePage({
    selected: "demo-0",
    tree: { folders: [], chats: Object.values(sessions).map(item => ({ id: item.id, name: item.label })) },
    state: {
      sessions, active: "demo-0", connections, profiles: { active: "Alex", names: ["Alex"] },
      config: { agents: [{ name: "agent_b", b: "local", toolset: [] }], connections },
    },
    api: {
      "/api/broker/account/methods": { providers: ["google"] },
      "/api/broker/status": { state: "not paired", pc_name: "Studio-PC", paired_device: "Alex’s phone", pocket:{peer:"fixture"}, pocket_look:true, pocket_clipboard:true, offer },
    },
  });
  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 860 }, colorScheme: "dark" });
    await context.addInitScript(() => {
      window.chrome.webview = new EventTarget();
      window.opened = [];
      window.open = (...args) => { window.opened.push(args); };
    });
    await context.route("**/api/broker/account", route => route.fulfill({ json: route.request().method() === "POST"
      ? { challenge: true, provider: "google", authorize_url: address } : {signed_out:"Signed out. Your session expired. Sign in again."} }));
    const page = await context.newPage();
    try {
      await page.goto(fixture.url + "?setup=skip#settings/account");
      const content = page.locator("#settings-page .settings-content");
      const navigation = page.locator('.settings-nav [data-id="devices"]');
      await expect(navigation).toHaveText("Account & devices");
      await expect(content.getByRole("heading", { level: 2 })).toHaveText("Account & devices");
      await expect(content.getByRole("heading", { level: 3 }).first()).toHaveText("Account");
      await expect(content.getByRole("heading", { name: "Paired phone" })).toBeVisible();
      await expect(content.getByRole("switch", {name:/^(Look|Clipboard)$/})).toHaveCount(0);
      const reason = content.getByText("Signed out. Your session expired. Sign in again.", { exact:true });
      await expect(reason).toBeVisible();
      await expect(content.getByRole("button", {name:"Sign in with Google"})).toBeVisible();
      await page.setViewportSize({width: 900,height: 700});
      await expect(reason).toBeInViewport({ratio:1});
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#settings-page .settings-content"))).toEqual([]);
      await page.screenshot({path:info.outputPath("session-expired-900.png")});
      await page.setViewportSize({width:1280,height:860});
      await page.evaluate(() => document.fonts.ready);
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "#settings-page .settings-content"))).toEqual([]);
      await page.screenshot({ path: info.outputPath("account-devices-1280.png") });
      await page.goto(fixture.url + "?setup=skip#settings/sign-in");
      await expect(navigation).toHaveClass(/selected/);
      await page.getByRole("button", { name: "Sign in with Google" }).click();
      await expect(reason).toHaveCount(0);
      expect(await page.evaluate(() => window.opened)).toEqual([[address, "_blank", "noopener"]]);
      await page.evaluate(url => window.chrome.webview.dispatchEvent(new MessageEvent("message", {
        data: { desktopBrowserFailed: url },
      })), address);
      await expect(content.getByText("Could not open the default browser.")).toBeVisible();
      await expect(content.getByRole("link", { name: "Open Google" })).toHaveAttribute("href", address);

      await page.goto(fixture.url + "?setup=skip#settings/about");
      const releasePage = context.waitForEvent("page");
      await content.getByRole("link", { name: "GitHub Releases" }).click();
      const popup = await releasePage;
      try { await expect(popup).toHaveURL(/\/api\/release-history$/); }
      finally { await popup.close(); }
      expect(fixture.asked).not.toContain("POST /api/release-history");
    } finally { await context.close(); }
    if (pairPhoto) {
      const site = await browser.newContext({ viewport: { width: 1920, height: 1200 }, colorScheme: "dark", deviceScaleFactor: 2 });
      try {
        const page = await site.newPage();
        await page.goto(fixture.url + "?setup=skip#settings/devices");
        await expect(page.getByRole("heading", { name: "Account & devices" })).toBeVisible();
        await expect(page.getByRole("img", { name: "Pairing QR code" })).toBeVisible();
        await page.evaluate(() => document.fonts.ready);
        await page.screenshot({ path: join(pairPhoto, "help-pair-pc-1920-2x.png") });
      } finally { await site.close(); }
    }
  } finally { await fixture.close(); }
});
