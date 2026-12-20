import { expect, test } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const css = ["tokens.css", "chat.css"].map(name => join(repo, "web", "css", name));
const robotSource = await readFile(join(repo, "web/js/agent-robot.js"), "utf8");

for (const [width,height] of [[1280,860],[304,254]]) {
  test(`3bk helper heads fit one working row at ${width}x${height}`,async({browser},testInfo)=>{
    const page=await browser.newPage({viewport:{width,height}});
    await page.setContent('<body class="chat-page"><div class="chat-work-fold"><div class="chat-work-summary"><button class="chat-work-summary-toggle"><span class="disclosure-caret"></span><span class="chat-helper-heads"></span><span class="chat-work-status">compacting — fitting context to the model window</span><span class="chat-work-live-totals">32 steps · 55m</span></button></div></div></body>');
    for(const path of css) await page.addStyleTag({path});
    await page.evaluate(async source=>{
      const robot=await import("data:text/javascript,"+encodeURIComponent(source));
      const heads=document.querySelector(".chat-helper-heads");
      const main=robot.createAgentRobot(document,{place:"chat"});
      robot.updateAgentRobot(main,{state:"running",doing:"compacting"});
      heads.before(main);
      globalThis.renderHelpers=count=>robot.syncHelperRobots(heads,Array.from({length:count},(_,i)=>({id:String(i),task:"Read the journal "+i})));
    },robotSource);
    for(const count of [0,1,2,4,2,0]) {
      await page.evaluate(count=>globalThis.renderHelpers(count),count);
      await expect(page.locator(".chat-helper-heads .agent-robot")).toHaveCount(count);
      const status=page.locator(".chat-work-status");
      await expect(status).toHaveCSS("white-space","nowrap");
      await expect(status).toHaveCSS("text-overflow","ellipsis");
      expect(await page.locator(".chat-work-summary-toggle").evaluate(toggle=>{
        const total=toggle.querySelector(".chat-work-live-totals").getBoundingClientRect();
        const text=toggle.querySelector(".chat-work-status").getBoundingClientRect();
        return total.right<=innerWidth+1 && text.right<=total.left+1 && Math.abs(total.top-text.top)<2;
      })).toBe(true);
      await page.screenshot({path:testInfo.outputPath(`helpers-${count}.png`)});
    }
    await page.close();
  });
}
