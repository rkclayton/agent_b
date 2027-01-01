import { test, expect } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

for (const size of [12,14,24]) {
  test(`running glow ends before the name background at ${size}px`, async ({page}, info) => {
    const run = {status:"running",run_id:"demo"};
    const sessions = {
      selected:chat("selected",{label:"Lake weekend",run}),
      hovered:chat("hovered",{label:"Book list",run}),
      plain:chat("plain",{label:"January receipts",run}),
      wrapped:chat("wrapped",{label:"Studio checklist for the January meeting",run}),
      contained:chat("contained",{label:"Garden plans",permissions:"contained",run}),
    };
    const tree = {categories:[{id:"pinned",name:"Pinned"}], chats:Object.keys(sessions).map(id=>({id,categories:["pinned"]}))};
    const fixture = await servePage({selected:"selected",state:{sessions},tree});
    try {
      await page.setViewportSize({width:1280,height:1000});
      await page.goto(fixture.url+"?setup=skip");
      const panel = page.locator(".chat-list-panel");
      await expect(panel.locator(".chat-list-working")).toHaveCount(10);
      await page.evaluate(async px => {
        await document.fonts.ready;
        document.documentElement.dataset.chatListWrap="true";
        document.body.style.setProperty("--ct",px+"px");
      },size);
      const folder=panel.locator(".chat-list-folder").first();
      await folder.locator('[data-session="hovered"]').hover();
      await panel.screenshot({path:info.outputPath("states.png")});
      const measures=await panel.locator(".chat-list-row:has(.chat-list-working)").evaluateAll(rows=>rows.map(row=>{
        const pulse=row.querySelector(".chat-list-working");
        const last=pulse.lastElementChild;
        const left=row.getBoundingClientRect().left;
        const glow=last.getBoundingClientRect().right-left+parseFloat(getComputedStyle(last,"::after").width)/2-last.getBoundingClientRect().width/2;
        const background=parseFloat(getComputedStyle(row,"::before").left);
        const title=row.querySelector(".chat-list-name");
        const range=document.createRange();
        range.selectNodeContents(title);
        const text=range.getBoundingClientRect().left-left;
        const icon=row.querySelector(".agent-robot")?.getBoundingClientRect();
        const wrapped=range.getClientRects().length;
        pulse.style.display="none";
        const idle=range.getBoundingClientRect().left-left;
        pulse.style.removeProperty("display");
        return {id:row.dataset.session,glow,background,text,idle,wrapped,icon:icon && icon.left-left,
          size:parseFloat(getComputedStyle(title).fontSize),selected:row.classList.contains("selected"),hover:row.matches(":hover")};
      }));
      console.log(JSON.stringify(measures));
      expect(measures.some(m=>m.selected)).toBe(true);
      expect(measures.some(m=>m.hover)).toBe(true);
      expect(measures.some(m=>m.id==="wrapped"&&m.wrapped>=2)).toBe(true);
      for (const m of measures) {
        expect.soft(m.size).toBe(size);
        expect.soft(m.glow).toBeLessThan(m.background);
        expect.soft(m.glow).toBeLessThan(m.text);
        expect.soft(m.text).toEqual(m.idle);
        if(m.id==="contained") expect.soft(m.glow).toBeLessThan(m.icon);
      }
      const row=folder.locator('[data-session="hovered"]');
      await row.locator(".chat-list-more").click();
      await row.getByText(/Rename/, {exact:false}).first().click({timeout:3000});
      await expect(row.locator(".agent-chat-rename-input")).toBeVisible();
      await expect(row.locator(".chat-list-working")).toHaveCount(0);
      await panel.screenshot({path:info.outputPath("rename.png")});
    } finally {
      await page.close();
      await fixture.close();
    }
  });
}
