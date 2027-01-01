import { test, expect } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

const version = "v1.104.1", available = { available: true, version };
const checked_at = "2026-12-31T17:24:57Z";
const reason = "File check failed. " + "A".repeat(90);
const cases = [
  ["current", { checked_at }, "Up to date"],
  ["available", available, version + " available"],
  ["waiting", available, version + ", waits for the run to end"],
  ["download", { ...available, installing: true, step: "downloading", processed: 42, total: 100 }, "Downloading 42%"],
  ["verify", { ...available, installing: true, step: "verifying" }, "Checking the file"],
  ["install", { ...available, installing: true, step: "installing" }, "Installing"],
  ["restart", { ...available, installing: true, step: "restarting" }, "Restarting"],
  ["done", { outcome: { ok: true, version, application_root: "private-folder", warnings: ["migration-note"] } }, "Updated to " + version],
  ["failed", { ...available, error: reason }, "Update failed", reason],
  ["old", { outcome: { ok: true, version, running: "v1.103.0" } }, "Restart agent_b to finish", "v1.103.0"],
  ["off", { enabled: false }, "Checks are off"],
  ["never", {}, "Not checked yet"],
  ["check-failed", { error: reason }, "Check failed", reason],
];
test("About keeps updates on one line and complete reasons below", async ({ browser }, info) => {
  test.setTimeout(90000);
  const fixture = await servePage({ selected: "demo", state: { active: "demo", sessions: { demo: chat("demo") }, config: { chat: { text_size: 32 } } } });
  const page = await browser.newPage();
  try {
    await page.goto(fixture.url + "?setup=skip#settings/about");
    await page.locator('[data-action="check-update"]').waitFor({ timeout: 8000 });
    await page.evaluate(() => document.fonts.ready);
    await expect(page.locator("html")).toHaveCSS("--chat-size", "32px");
    for (const width of [390, 900, 1920]) {
      await page.setViewportSize({ width, height: 900 });
      for (const [name, state, status, detail] of cases) {
        await page.evaluate(async ({ name, state }) => {
          const { store } = await import("/static/js/bus.js");
          const { render } = await import("/static/js/settings.js");
          store.sessions.demo.run = { status: name === "waiting" ? "running" : "idle" };
          store.update = { ...state, notes: "Z".repeat(600), releases_behind: 77 };
          render(true);
        }, { name, state });
        const group = page.locator(".settings-pattern-group").filter({ has: page.locator('[data-action="check-update"]') });
        await group.scrollIntoViewIfNeeded();
        await group.screenshot({ path: info.outputPath(width + "-" + name + ".png") });
        expect(await group.innerText()).toContain(status);
        expect(await group.innerText()).not.toMatch(/ZZZ|migration-note|private-folder|releases behind|:57/);
        await expect(group.locator('[data-action="install-update"]')).toHaveCount(state.available ? 1 : 0);
        if (name === "failed") await expect(group.locator('[data-action="install-update"]')).toHaveAccessibleDescription(version + " available · update failed · " + reason);
        const problems = await group.evaluate(group => {
          const errors = [];
          for (const row of [...group.querySelectorAll(".setting-row")].slice(-2)) {
            if (!row.querySelector(".update-value")) errors.push("missing value");
            const parts = [row.querySelector("label"), row.querySelector(".update-value"), row.querySelector("button")].filter(Boolean);
            const box = row.getBoundingClientRect();
            let right = box.left;
            for (const part of parts) {
              const r = part.getBoundingClientRect();
              if (r.left < right - 1 || r.right > box.right + 1 || part.scrollWidth > part.clientWidth + 1 || Math.abs(r.top + r.height/2 - parts[0].getBoundingClientRect().top - parts[0].offsetHeight/2) > 2) errors.push([part.textContent, r.left, right, r.right, box.right, r.top, r.height]);
              right = r.right;
            }
            const note = row.querySelector(".update-reason");
            if (note && (note.getBoundingClientRect().top < parts[0].getBoundingClientRect().bottom || note.scrollWidth > note.clientWidth + 1 || note.scrollHeight > note.clientHeight + 1)) errors.push("reason");
          }
          return errors;
        });
        expect(problems, width + " " + name).toEqual([]);
        if (detail) await expect(group.locator(".update-reason")).toHaveText(detail);
      }
    }
  } finally { await page.close(); await fixture.close(); }
});
