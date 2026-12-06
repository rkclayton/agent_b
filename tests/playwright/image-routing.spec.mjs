// Item 345 check 4: the image routing offers ComfyUI beside automatic and the
// configured models; its fields are saved, and Test makes one picture through
// the workflow and says where it was made.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";

const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==", "base64");

function comfyStandIn() {
  const jobs = new Map();
  const server = createServer((request, response) => {
    const url = new URL(request.url, "http://comfy");
    let body = "";
    request.on("data", (part) => { body += part; });
    request.on("end", () => {
      if (url.pathname === "/prompt") {
        const prompt = JSON.parse(body).prompt;
        const id = `job-${jobs.size + 1}`;
        jobs.set(id, prompt);
        response.writeHead(200, { "Content-Type": "application/json" });
        return response.end(JSON.stringify({ prompt_id: id }));
      }
      if (url.pathname.startsWith("/history/")) {
        const id = url.pathname.slice(9);
        response.writeHead(200, { "Content-Type": "application/json" });
        return response.end(JSON.stringify({ [id]: { outputs: { 9: { images: [{ filename: `${id}.png`, subfolder: "", type: "output" }] } }, status: { status_str: "success", completed: true } } }));
      }
      if (url.pathname === "/view") { response.writeHead(200, { "Content-Type": "image/png" }); return response.end(png); }
      response.writeHead(404); response.end();
    });
  });
  return new Promise((done) => server.listen(0, "127.0.0.1", () => done({ server, jobs, url: `http://127.0.0.1:${server.address().port}` })));
}

test("the image routing takes a ComfyUI workflow and its Test makes a picture", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-345-img-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const comfy = await comfyStandIn();
  const workflow = join(root, "workflow.json");
  await writeFile(workflow, JSON.stringify({ 3: { class_type: "KSampler", inputs: { seed: 1, steps: 4 } }, 6: { class_type: "CLIPTextEncode", inputs: { text: "x" } }, 9: { class_type: "SaveImage", inputs: {} } }));
  const harness = await start({ exe, appRoot: repo, data: join(root, "data") });
  try {
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${harness.base}/chat?setup=skip#settings/skills?agent=agent_b`);
    const image = page.locator('[data-capability-id="tool:image"]');
    await image.getByRole("button", { name: "image", exact: true }).click();
    const server = image.getByRole("combobox", { name: "Image server" });
    await expect(server.locator("option:checked")).toHaveText("automatic");
    await server.selectOption("comfyui");
    await image.getByRole("textbox", { name: "ComfyUI address" }).fill(comfy.url);
    await image.getByRole("textbox", { name: "Workflow file (API format)" }).fill(workflow);
    await image.getByRole("textbox", { name: "Prompt node" }).fill("6");
    await image.getByRole("textbox", { name: "Output node" }).fill("9");
    await image.getByRole("button", { name: "Save", exact: true }).click();
    await expect.poll(async () => (await harness.getState()).config.images.provider).toBe("comfyui");
    expect((await harness.getState()).config.images.comfyui.prompt_node).toBe("6");
    await image.getByRole("button", { name: "Test", exact: true }).click();
    await expect(image.getByRole("status")).toContainText("Made a picture with comfyui", { timeout: 20_000 });
    await expect(image.getByRole("status")).toContainText("makes pictures only");
    expect(comfy.jobs.get("job-1")[6].inputs.text).toContain("blue circle");
    await image.scrollIntoViewIfNeeded();
    await page.screenshot({ path: testInfo.outputPath("image-routing-1280.png") });
  } finally {
    await harness.stop();
    comfy.server.close();
  }
});
