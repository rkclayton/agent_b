// Item 345 check 4: the image routing offers ComfyUI beside automatic and the
// configured models; its fields are saved, and Test makes one picture through
// the workflow and says where it was made.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp, readFile, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { imagePixels, start } from "../ui-harness.mjs";

const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==", "base64");

function comfyStandIn() {
  const jobs = new Map();
  const pictures = new Map();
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
        const files = jobs.get(id)?.["6"].inputs.text === "portrait and landscape" ? ["portrait.png", "landscape.png"] : [`${id}.png`];
        return response.end(JSON.stringify({ [id]: { outputs: { 9: { images: files.map(filename => ({ filename, subfolder: "", type: "output" })) } }, status: { status_str: "success", completed: true } } }));
      }
      if (url.pathname === "/view") { response.writeHead(200, { "Content-Type": "image/png" }); return response.end(pictures.get(url.searchParams.get("filename")) || png); }
      response.writeHead(404); response.end();
    });
  });
  return new Promise((done) => server.listen(0, "127.0.0.1", () => done({ server, jobs, pictures, url: `http://127.0.0.1:${server.address().port}` })));
}


test("the image routing takes a ComfyUI workflow and its Test makes a picture", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-345-img-"));
  const exe = process.env.AGENTB_IMAGE_TEST_EXE || join(root, "Agent_b.exe");
  if (!process.env.AGENTB_IMAGE_TEST_EXE) {
    await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  }
  const comfy = await comfyStandIn();
  const workflow = join(root, "workflow.json");
  await writeFile(workflow, JSON.stringify({ 3: { class_type: "KSampler", inputs: { seed: 1, steps: 4 } }, 6: { class_type: "CLIPTextEncode", inputs: { text: "x" } }, 9: { class_type: "SaveImage", inputs: {} } }));
  const harness = await start({ exe, appRoot: repo, data: join(root, "data"), configure: cfg => { cfg.agents[0].toolset.push("image"); } });
  try {
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${harness.base}/chat?setup=skip#settings/agents`);
    const image = page.locator(".settings-pattern-group", { has: page.getByRole("heading", { name: "Images", exact: true }) });
    const save = () => page.locator('[data-action="settings-save"]').click();
    const server = image.getByRole("combobox", { name: "Image server" });
    await expect(server.locator("option:checked")).toHaveText("automatic");
    await server.selectOption("comfyui");
    await image.getByRole("textbox", { name: "ComfyUI address" }).fill(comfy.url);
    await image.getByRole("textbox", { name: "Workflow file (API format)" }).fill(workflow);
    await image.getByRole("textbox", { name: "Prompt node" }).fill("6");
    await image.getByRole("textbox", { name: "Output node" }).fill("9");
    await save();
    await expect.poll(async () => (await harness.getState()).config.images.provider).toBe("comfyui");
    expect((await harness.getState()).config.images.comfyui.prompt_node).toBe("6");
    await expect(image.locator(".image-readiness")).toContainText("Untested · ComfyUI");
    const timeout = image.getByRole("spinbutton", { name: "Image timeout in seconds" });
    await expect(timeout).toHaveValue("300");
    await timeout.fill("30");
    await save();
    await expect.poll(async () => (await harness.getState()).config.images.timings?.[0]?.manual_ms).toBe(30_000);
    await image.getByRole("button", { name: "Generate test image", exact: true }).click();
    await expect(image.getByText(/Made a picture with comfyui/)).toBeVisible({ timeout: 20_000 });
    await expect(image.getByText(/makes pictures only/)).toBeVisible();
    await expect(image.locator(".image-readiness")).toContainText("Ready · ComfyUI");
    expect(comfy.jobs.get("job-1")[6].inputs.text).toContain("blue circle");
    await image.getByRole("button", { name: "Learn", exact: true }).click();
    await expect(image.getByText("Learning 0/5 · no agent_b timeout")).toBeVisible();
    expect((await harness.getState()).config.images.timings[0].manual_ms).toBe(30_000);
    await save();
    await expect.poll(async () => (await harness.getState()).config.images.timings[0].manual_ms || 0).toBe(0);
    for (let sample = 1; sample <= 5; sample++) {
      await image.getByRole("button", { name: "Generate test image", exact: true }).click();
      await expect(image.getByText(sample < 5 ? new RegExp(`Learning ${sample}/5`) : /5\/5 · average/)).toBeVisible();
    }
    const series = (await harness.getState()).config.images.timings[0];
    const sum = series.samples_ns.reduce((a, b) => a + b, 0);
    const deadlineMS = Math.ceil(11 * sum / 50_000_000);
    await expect(timeout).toHaveValue(String(deadlineMS / 1000));
    await testInfo.attach("calibration", { body: JSON.stringify({ samples_ms: series.samples_ns.map(ns => ns / 1_000_000), deadline_ms: deadlineMS }), contentType: "application/json" });
    for (const [width, height] of [[304, 254], [304, 430], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      const route = image.locator(".settings-pattern-card");
      await route.scrollIntoViewIfNeeded();
      const visible = await route.evaluate(node => [...node.querySelectorAll("button,input,select")].every(control => {
        const rect = control.getBoundingClientRect();
        const bounds = node.getBoundingClientRect();
        return rect.width >= 24 && rect.left >= bounds.left - 1 && rect.right <= Math.min(bounds.right, innerWidth) + 1;
      }));
      expect(visible).toBe(true);
      await page.screenshot({ path: testInfo.outputPath(`image-routing-${width}x${height}.png`) });
    }
    await timeout.fill("30");
    await save();
    await expect.poll(async () => (await harness.getState()).config.images.timings[0].manual_ms).toBe(30_000);
    for (const [name, width, height] of [["portrait", 600, 900], ["landscape", 1200, 600]]) {
      const data = await page.evaluate(({ name, width, height }) => {
        const canvas = document.createElement("canvas");
        canvas.width = width; canvas.height = height;
        const context = canvas.getContext("2d"), fill = context.createLinearGradient(0, 0, width, height);
        fill.addColorStop(0, "#42636b"); fill.addColorStop(1, name === "portrait" ? "#b3d7a766" : "#b3d7a7");
        context.fillStyle = fill; context.fillRect(0, 0, width, height);
        return canvas.toDataURL(name === "portrait" ? "image/png" : "image/jpeg").split(",")[1];
      }, { name, width, height });
      comfy.pictures.set(`${name}.png`, Buffer.from(data, "base64"));
    }
    await page.goto(`${harness.base}/chat?setup=skip`);
    await page.setViewportSize({ width: 1280, height: 430 });
    const task = page.locator("#chat-task");
    const earlierText = "Earlier image notes";
    await task.fill([earlierText, ...Array.from({ length: 14 }, (_, index) => `Fixture line ${index + 1}`)].join("\n"));
    await task.press("Enter");
    await expect(page.locator(".chat-response-answer").getByText("ui harness reply")).toBeVisible();
    let releaseImages;
    const imagesHeld = new Promise(resolve => { releaseImages = resolve; });
    await page.route("**/*raster=1", async route => { await imagesHeld; await route.continue(); });
    await task.fill("acceptance: generate portrait and landscape");
    await task.press("Enter");
    const previews = page.locator(".chat-image-preview");
    await expect(previews).toHaveCount(2, { timeout: 15_000 });
    const earlier = page.locator(".chat-user").getByText(earlierText);
    const transcript = page.locator("#chat-log");
    await transcript.hover();
    await page.mouse.wheel(0, -1000);
    await expect(earlier).toBeInViewport();
    const earlierTop = await earlier.evaluate(message => message.getBoundingClientRect().top);
    releaseImages();
    await expect.poll(() => previews.first().evaluate(node => node.naturalWidth)).toBe(600);
    expect(await earlier.evaluate(message => message.getBoundingClientRect().top)).toBeCloseTo(earlierTop, 0);
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.locator("#chat-task").focus();
    await page.mouse.move(5, 5);
    const setTexture = enabled => page.evaluate(visible => {
      document.documentElement.style.setProperty("--etch-fade", visible ? "" : "0");
      document.querySelector(".etch-current").style.opacity = visible ? "" : "0";
    }, enabled);
    for (const running of [false, true]) {
      await page.evaluate(active => {
        document.body.classList.toggle("run-active", active);
        for (const animation of document.querySelector(".etch-current").getAnimations()) {
          animation.pause();
          animation.currentTime = 3000;
        }
      }, running);
      for (const preview of await previews.all()) {
        const withTexture = await imagePixels(page, preview);
        await setTexture(false);
        expect(await imagePixels(page, preview)).toEqual(withTexture);
        await setTexture(true);
      }
    }
    await page.evaluate(() => document.body.classList.remove("run-active"));
    for (const [width, height] of [[304, 430], [304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      if (height === 430) await page.getByRole("separator", { name: "Collapse chats" }).press("Enter");
      if (width === 1280) await page.getByRole("separator", { name: "Show chats" }).press("Enter");
      for (const [index, [naturalWidth, naturalHeight]] of [[600, 900], [1200, 600]].entries()) {
        const preview = previews.nth(index);
        await preview.scrollIntoViewIfNeeded();
        const sizes = await preview.evaluate(async node => {
          await node.decode();
          const rect = node.getBoundingClientRect();
          return { naturalWidth: node.naturalWidth, naturalHeight: node.naturalHeight, width: rect.width, height: rect.height, right: rect.right, innerWidth, innerHeight };
        });
        expect([sizes.naturalWidth, sizes.naturalHeight]).toEqual([naturalWidth, naturalHeight]);
        expect(sizes.width).toBeGreaterThan(height === 254 ? 24 : 100);
        expect(sizes.width).toBeLessThanOrEqual(naturalWidth);
        expect(sizes.height).toBeLessThanOrEqual(sizes.innerHeight * .65 + 1);
        expect(sizes.right).toBeLessThanOrEqual(sizes.innerWidth + 1);
        expect(sizes.width / sizes.height).toBeCloseTo(naturalWidth / naturalHeight, 2);
        await page.screenshot({ path: testInfo.outputPath(`image-${index}-${width}x${height}.png`) });
      }
    }
    await page.reload();
    await expect(previews).toHaveCount(2);
    await expect(page.locator(".chat-delivered-image").getByRole("link", { name: "Download" })).toHaveCount(2);
    const first = page.locator(".chat-delivered-image").first();
    const actions = first.locator(".chat-delivered-actions");
    await page.mouse.move(5, 5);
    await expect(actions).toHaveCSS("opacity", "0");
    await first.getByRole("link", { name: "Download" }).focus();
    await expect(actions).toHaveCSS("opacity", "1");
    await page.screenshot({ path: testInfo.outputPath("image-controls-keyboard.png") });
    await first.getByRole("button", { name: "View full size" }).click();
    await expect(page.locator(".artifact-dialog-image")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.locator(".artifact-dialog-image")).toHaveCount(0);
    const downloadPromise = page.waitForEvent("download");
    await first.getByRole("link", { name: "Download" }).click();
    const download = await downloadPromise;
    expect(await readFile(await download.path())).toEqual(comfy.pictures.get("portrait.png"));
    const solidPNG = Buffer.from(await page.evaluate(() => {
      const canvas = document.createElement("canvas");
      canvas.width = 360;
      canvas.height = 280;
      const context = canvas.getContext("2d");
      context.fillStyle = "#527496";
      context.fillRect(0, 0, canvas.width, canvas.height);
      return canvas.toDataURL("image/png").split(",")[1];
    }), "base64");
    const [chat] = Object.values((await harness.getState()).sessions);
    await writeFile(join(chat.workspace_dir, "weather-seed.png"), solidPNG);
    await task.fill("acceptance: verify weather image location");
    await task.press("Enter");
    await expect(page.locator(".chat-response-answer").getByText("weather.png is in this chat's folder.")).toBeVisible();
    const weather = page.locator(".chat-delivered-image").filter({ hasText: "weather.png" });
    await expect(weather.locator(".chat-delivered-detail")).toHaveText(/Chat folder/);
    expect(await readFile(join(chat.workspace_dir, "weather.png"))).toEqual(solidPNG);
    const weatherImage = weather.locator(".chat-image-preview");
    await expect.poll(() => weatherImage.evaluate(image => image.naturalWidth)).toBe(360);
    await page.mouse.move(5, 5);
    const weatherPixels = await imagePixels(page, weatherImage);
    await setTexture(false);
    expect(await imagePixels(page, weatherImage)).toEqual(weatherPixels);
    await setTexture(true);
    let folderRequest;
    await page.route("**/api/open-folder", async route => {
      folderRequest = route.request().postDataJSON();
      await route.fulfill({ json: { path: "weather.png" } });
    });
    const showFolder = weather.getByRole("button", { name: "Show in folder" });
    await showFolder.focus();
    await showFolder.click();
    expect(folderRequest).toMatchObject({ path: "weather.png", scope: "recorded", call_id: "verified-weather" });
    await page.screenshot({ path: testInfo.outputPath("verified-weather-location.png") });
    await page.reload();
    await expect(weather.locator(".chat-delivered-detail")).toHaveText(/Chat folder/);
    const touch = await harness.browser.newContext({
      storageState: await harness.context.storageState(), hasTouch: true, viewport: { width: 390, height: 740 },
    });
    try {
      const handheld = await touch.newPage();
      await handheld.goto(page.url());
      const touchActions = handheld.locator(".chat-delivered-image").filter({ hasText: "weather.png" }).locator(".chat-delivered-actions");
      await expect(touchActions).toHaveCSS("opacity", "1");
      await expect(touchActions).toHaveCSS("position", "static");
      await touchActions.scrollIntoViewIfNeeded();
      await handheld.screenshot({ path: testInfo.outputPath("image-controls-touch.png") });
    } finally {
      await touch.close();
    }
  } finally {
    await harness.stop();
    comfy.server.close();
  }
});
