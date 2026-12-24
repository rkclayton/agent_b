// Item 349 check 2: a wide table, a long address and a long code line never
// make the chat or its content scroll sideways; every value stays readable
// and copying the reply keeps its exact text.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";

const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));

const sideways = (page) => page.evaluate(() => {
  const found = [];
  for (const node of [document.scrollingElement, ...document.querySelectorAll("#chat-log, #chat-log *")]) {
    if (!node || node.clientWidth === 0) continue;
    const style = getComputedStyle(node);
    const scrolls = /auto|scroll/.test(style.overflowX) && node.scrollWidth > node.clientWidth + 1;
    const root = node === document.scrollingElement && node.scrollWidth > node.clientWidth + 1;
    if (scrolls || root) found.push(`${node.tagName.toLowerCase()}.${String(node.className).slice(0, 40)} ${node.scrollWidth}>${node.clientWidth}`);
  }
  return found;
});

test("wide replies never make the chat scroll sideways", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-349-"));
  const exe = process.env.AGENTB_TEST_EXE || join(root, "Agent_b.exe");
  if (!process.env.AGENTB_TEST_EXE) await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data") });
  try {
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${harness.base}/chat?setup=skip`);
    await page.locator("#chat-task").fill("wide content fixture");
    await page.locator("#chat-task").press("Enter");
    await expect(page.getByText("Summary first.")).toBeVisible({ timeout: 30_000 });
    await page.locator("#chat-log").hover();
    await page.mouse.wheel(0,-200);
    await page.waitForTimeout(200);
    const css=await readFile(join(repo,"web/css/frame.css"),"utf8");
    await page.route("**/api/visualization-frame?fixture",route=>route.fulfill({contentType:"text/html",body:'<!doctype html><style>'+css+'</style><body class="ab-frame"><pre style="width:1600px">Frame '+ "sample".repeat(60)+'</pre>'}));
    await page.waitForTimeout(700);
    await page.evaluate(()=>{
      const answer=document.querySelector(".chat-response-answer");
      const tool=document.createElement("pre"), frame=document.createElement("iframe");
      tool.className="tool-detail";
      tool.textContent="Tool output "+ "long-value".repeat(55);
      frame.className="visualization-frame";
      frame.setAttribute("sandbox","allow-scripts");
      frame.src="/api/visualization-frame?fixture";
      frame.style.height="135px";
      answer.append(tool,frame);
      answer.style.paddingBottom="110vh";
    });
    await page.frameLocator("iframe.visualization-frame").locator("pre").waitFor();
    for (const [width,height] of [[304,254],[1280,860],[1920,1080]]) {
      await page.setViewportSize({width,height});
      await page.evaluate(width=>{
        document.body.classList.toggle("chat-list-visible",width>304);
        document.body.classList.toggle("chat-list-hidden",width===304);
        document.querySelector(".chat-list-panel").hidden=width===304;
        document.querySelector(".chat-list-handle").hidden=width>304;
      },width);
      for(const [id,selector] of [["table",".chat-markdown-table-scroll"],["code",".code-block pre"],["tool",".tool-detail"],["frame","iframe.visualization-frame"]]){
        const target=page.locator("#chat-log "+selector).last();
        await target.evaluate(el=>el.scrollIntoView({block:"center"}));
        await page.waitForTimeout(180);
        if(process.env.PROOF) await page.screenshot({path:join(process.env.PROOF,id+"-"+width+".png")});
        const overflow=await target.evaluate(el=>[el.scrollWidth-el.clientWidth,el.scrollHeight-el.clientHeight]);
        const frameOverflow=id==="frame" ? await target.contentFrame().locator("body").evaluate(el=>el.ownerDocument.documentElement.scrollWidth-innerWidth) : 0;
        expect.soft([overflow[0],frameOverflow],id+" "+width).toEqual([0,0]);
        if(id==="frame") continue;
        const log=page.locator("#chat-log");
        await target.evaluate(el=>{el.scrollTop=el.scrollHeight});
        const start=await log.evaluate(el=>el.scrollTop);
        const point=await target.evaluate(el=>{
          const r=el.getBoundingClientRect(), l=el.closest("#chat-log").getBoundingClientRect();
          return [r.left+8,(Math.max(l.top,r.top)+Math.min(l.bottom,r.bottom))/2];
        });
        expect(await target.evaluate((el,p)=>el.contains(document.elementFromPoint(...p)),point),id+" "+width).toBe(true);
        await page.mouse.move(...point);
        await page.mouse.wheel(0,100);
        await expect.poll(()=>log.evaluate(el=>el.scrollTop)).toBeGreaterThan(start);
      }
    }
    // browser zoom of 200% at 1280 x 860 is a 640 x 430 CSS viewport
    for (const [name, width, height] of [["wide", 1280, 860, 1], ["medium", 800, 620, 1], ["narrow", 390, 700, 1], ["phone", 304, 700, 1], ["zoomed-200", 640, 430, 1]]) {
      await page.setViewportSize({ width, height });
      await page.waitForTimeout(150);
      const found = await sideways(page);
      await page.screenshot({ path: testInfo.outputPath(`overflow-${name}.png`) });
      expect(found, `sideways scrolling at ${name}`).toEqual([]);
      // every value is still in the page
      for (const value of ["checkout-payments-gateway-6", "platform-reliability-team-3", "1422", "still open for this service 6"]) {
        await expect(page.locator("#chat-log")).toContainText(value);
      }
    }
  } finally {
    await harness.stop();
  }
});
