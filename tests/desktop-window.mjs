import assert from "node:assert/strict";
import { join } from "node:path";
import { start } from "./ui-harness.mjs";

// The account and cross-OS link are stand-ins. Both chat engines, stores,
// model requests and the UI are real. Never feed either browser the other
// installation's cookie or bootstrap token.
export async function checkDesktopWindow(exe, fixture, output) {
  const local = { id: "1".repeat(32), name: process.platform === "win32" ? "Studio PC" : "Studio Linux", online: true };
  const remote = { id: "2".repeat(32), name: process.platform === "win32" ? "Linux host" : "Windows host", online: true };
  const options = { exe, appRoot: ".", nativeDesktop: true, readyTimeout: 60000, viewport: { width: 1280, height: 860 },
    configure(config) { config.agent_network = { enabled: true }; } };
  const opener = await start({ ...options, data: join(fixture, "opener") });
  try {
    const host = await start({ ...options, data: join(fixture, "host") });
    try {
      const handle = "3".repeat(32);
      const page = await opener.context.newPage();
      page.on("pageerror", error => console.error(error.message));
      const strip = page.locator("#chat-agent-choice");
      const capture = async name => {
        const box = await strip.boundingBox();
        assert.ok(box && box.x >= 0 && box.x + box.width <= 1280 && box.y + box.height <= 860);
        await page.screenshot({ path: join(output, name + ".png"), animations: "disabled" });
      };
      let open = false;
      await page.route("**/api/broker/desktop**", async route => {
        const req = route.request();
        if (req.url().endsWith("/open")) {
          assert.equal(req.postDataJSON().id, remote.id);
          open = true;
          return route.fulfill({ json: { ...remote, handle } });
        }
        if (req.url().endsWith("/close")) {
          assert.equal(req.postDataJSON().handle, handle);
          open = false;
          return route.fulfill({ json: {} });
        }
        return route.fulfill({ json: { state: "ready", current: local.id, machines: [local, remote,
          { id: "4".repeat(32), name: "Offline Mac", online: false }], route: open ? "direct" : "" } });
      });
      await page.route("**/api/broker/desktop/window/**", async route => {
        const req = route.request();
        const path = req.url().slice((opener.base + "/api/broker/desktop/window/" + handle).length);
        assert.ok(path.startsWith("/api/"));
        if (path.startsWith("/api/events")) {
          // Playwright fulfills whole responses. Each reconnect gets a fresh
          // snapshot of the second engine, including its model's actual reply.
          const data = await host.getState();
          return route.fulfill({ contentType: "text/event-stream", body: "retry: 500\nevent: snapshot\ndata: " + JSON.stringify({ type: "snapshot", data }) + "\n\n" });
        }
        const response = await host.context.request.fetch(host.base + path, {
          method: req.method(), data: req.postDataBuffer() || undefined,
          headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": host.mutationToken },
        });
        return route.fulfill({ status: response.status(), contentType: "application/json", body: await response.body() });
      });
      await page.goto(opener.base + "/chat?setup=skip");
      await strip.getByText(local.name, { exact: false }).waitFor();
      await capture("machine-strip");
      await strip.click();
      const sheet = page.locator(".shell-connection-menu");
      assert.ok(await sheet.getByText("Offline Mac").locator("..").isDisabled());
      await capture("machine-sheet");
      await sheet.getByText(remote.name).click();
      await strip.getByText(remote.name, { exact: false }).waitFor();
      const message = "Check remote chat";
      await page.locator("#chat-task").fill(message);
      await page.locator("#chat-send").click();
      await page.locator("#chat-log").getByText("ui harness reply", { exact: false }).waitFor();
      assert.ok(JSON.stringify(host.modelRequests).includes(message));
      assert.ok(!JSON.stringify(opener.modelRequests).includes(message));
      await capture("machine-remote");
      await page.getByText("← This machine", { exact: true }).click();
      await strip.getByText(local.name, { exact: false }).waitFor();
      assert.ok(!(await page.locator("#chat-log").innerText()).includes(message));
      await page.close();
    } finally { await host.stop(); }
  } finally { await opener.stop(); }
}
