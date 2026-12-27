import { defineConfig } from "@playwright/test";
import { bindTestProcesses, windowsTestBrowserArgs } from "./tools/test-process-job.mjs";

await bindTestProcesses();

export default defineConfig({
  testDir: "./tests/playwright",
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: "line",
  use: {
    browserName: "chromium",
    channel: "msedge",
    headless: true,
    launchOptions: { args: windowsTestBrowserArgs },
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
});
