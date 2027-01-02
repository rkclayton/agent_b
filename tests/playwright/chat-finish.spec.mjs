import { test, expect } from "@playwright/test";
import { decodePNG } from "../png.mjs";
import { chat, servePage } from "../page-fixture.mjs";

async function withChat(browser, info, run, width = 240, scale = 1) {
  const sessions = Object.fromEntries(["Studio checklist", "Garden plans", "January receipts", "Lake weekend", "Book list"].map((label, i) => {
    const id = "demo-" + i;
    return [id, chat(id, { label, workspace: i < 3 ? "C:/work/Studio" : "C:/work/Lake", run: { status: "running", run_id: id } })];
  }));
  const fixture = await servePage({ selected: "demo-0", state: { sessions, active: "demo-0", config: { agents: [{ name: "agent_b", b: "one" }], connections: [] } },
    api: { "/api/repositories": [{ repo: "C:/work/Studio" }, { repo: "C:/work/Lake" }] },
    tree: { chats: Object.keys(sessions).map(id => ({ id })) }, storage: { "agentb.chat-list": { width } } });
  const page = await browser.newPage({ viewport: { width: 1100, height: 720 }, deviceScaleFactor: scale });
  try {
    await page.goto(fixture.url + "?setup=skip");
    await page.locator(".chat-list-working").first().waitFor();
    // The sidebar can arrive before the selected chat and its composer.
    await page.locator("body.run-active").waitFor();
    await page.evaluate(() => document.fonts.ready);
    const panel = page.locator(".chat-list-panel");
    const folder = panel.locator('.chat-list-folder:has([data-session="demo-0"])');
    const row = folder.locator('[data-session="demo-0"]');
    const capture = (name, part = page) => part.screenshot({ path: info.outputPath(name + "-" + scale + ".png") });
    await run({ page, panel, folder, row, capture });
  } finally { await page.close(); await fixture.close(); }
}

test("a folder menu works closed and open", async ({ browser }, info) => {
  await withChat(browser, info, async ({ page, folder, capture }) => {
    const heading = folder.locator("summary").first();
    const more = heading.locator(".chat-list-group-more");
    for (const [open, remove] of [[false, false], [true, false], [false, true]]) {
      await heading.locator(".chat-list-folder-name").click();
      await heading.hover();
      await more.click();
      const menu = page.locator(".chat-list-row-menu:not([hidden])");
      await expect(menu).toBeVisible({ timeout: 1000 });
      await expect(heading).toHaveAttribute("aria-expanded", String(open));
      await capture("folder-" + open);
      if (open) { await page.keyboard.press("Escape"); continue; }
      const request = page.waitForRequest(req => req.method() === "POST" && req.url().endsWith(remove ? "/api/chats/tree" : "/api/open-folder/heading"));
      await menu.getByText(remove ? "Remove from list" : "Open in Explorer").click();
      const body = (await request).postDataJSON();
      expect(body.workspace.toLowerCase()).toContain("studio");
      if (remove) expect(body.action).toBe("workspace-heading-remove");
    }
  });
});

for (const width of [128, 240, 400]) test("move and resize use separate zones at " + width, async ({ browser }, info) => {
  await withChat(browser, info, async ({ page, panel, row }) => {
    const bounds = await row.boundingBox();
    const x = (await panel.boundingBox()).width;
    await page.evaluate(() => {
      window.starts = 0;
      document.addEventListener("dragstart", e => { if (!e.defaultPrevented) window.starts++; });
    });
    for (const offset of [bounds.width * .6, bounds.width - 7, 30]) {
      await page.mouse.move(bounds.x + offset, bounds.y + 8);
      await page.mouse.down();
      await page.mouse.move(x + 60, bounds.y + 25, { steps: 8 });
      await page.mouse.up();
      expect.soft(await page.evaluate(() => window.starts)).toBe(offset === 30 ? 1 : 0);
      await page.evaluate(() => { window.starts = 0; });
    }
    for (const delta of [-2, 2]) {
      const start = (await panel.boundingBox()).width;
      await page.mouse.move(start + delta, bounds.y + 8);
      await page.mouse.down();
      await page.mouse.move(start + 32, bounds.y + 8, { steps: 4 });
      await page.mouse.up();
      expect.soft((await panel.boundingBox()).width).toBeGreaterThan(start + 20);
    }
  }, width);
});

for (const scale of [1, 1.25, 1.5, 2]) test("chat list paint at " + scale, async ({ browser }, info) => {
  await withChat(browser, info, async ({ page, panel, row, capture }) => {
    await capture("rest", panel);
    await row.hover();
    await capture("hover", panel);
    const scheduled = panel.getByRole("button", { name: "Scheduled chats" });
    await scheduled.hover();
    await capture("toolbar", panel);
    expect.soft(await panel.locator(".chat-list-action-icon .folder-icon-back").count()).toBe(0);
    expect.soft(await row.evaluate(n => getComputedStyle(n).backgroundImage)).toBe("none");
    expect.soft(await panel.locator(".chat-list-top-row").evaluate(n => getComputedStyle(n).backgroundColor)).toBe(await page.locator("body").evaluate(n => getComputedStyle(n).backgroundColor));
    const sweep = await row.locator(".chat-list-working").evaluate(n => {
      const dots = [...n.children];
      return [0, .25, .5, .75, 1].map(part => {
        for (const dot of dots) for (const animation of dot.getAnimations()) { animation.pause(); animation.currentTime = part * 1800; }
        const values = dots.map(d => Number(getComputedStyle(d).opacity));
        return values.indexOf(Math.max(...values)) + 1;
      });
    });
    expect.soft(sweep).toEqual([1,2,3,2,1]);
    await scheduled.click();
    await capture("selected", panel);
  }, 240, scale);
});

test("focus and transcript spacing", async ({ browser }, info) => {
  await withChat(browser, info, async ({ page, capture }) => {
    const input = page.locator("#chat-task");
    await input.click();
    await capture("typing");
    expect.soft(await input.evaluate(n => getComputedStyle(n).outlineStyle)).toBe("none");
    await page.keyboard.press("Tab");
    expect.soft(await page.evaluate(() => getComputedStyle(document.activeElement).outlineStyle)).toBe("solid");
    await page.keyboard.press("Shift+Tab");
    await expect(input).toBeFocused();
    await input.fill("One\nTwo\nThree");
    expect(await input.evaluate(n => getComputedStyle(n).outlineStyle)).toBe("none");
    for (const size of [12, 18, 32]) {
      const measured = await page.evaluate(size => {
        // The live chat can refresh between captures. Lay out and measure
        // the same ten turns in one task for each font size.
        document.body.classList.remove("chat-start");
        document.body.style.setProperty("--ct", size + "px");
        const log = document.querySelector("#chat-log");
        log.hidden = false;
        log.innerHTML = ('<div class="chat-entry chat-user">Question</div><div class="chat-entry chat-agent chat-response"><div class="chat-response-content"><div class="chat-response-rows"><div class="chat-response-answer">First sentence</div><div class="chat-response-notice">Read instructions</div><div class="chat-response-notice">Ran a command</div><div class="chat-response-answer">Answer</div><div class="chat-response-answer">Next sentence</div></div><div class="chat-turn-end"><button>Copy</button></div></div></div><div class="chat-entry chat-notice-row">Stopped</div>').repeat(10);
        log.scrollTop = log.scrollHeight;
        const nodes = [...log.querySelectorAll(".chat-user,.chat-response-rows > *, .chat-notice-row")];
        const boxes = nodes.map(n => n.getBoundingClientRect());
        const edge = document.querySelector(".chat-input-wrap").getBoundingClientRect().top;
        return [edge - log.getBoundingClientRect().bottom, edge - boxes.at(-1).bottom, ...boxes.slice(1,8).map((box,i) => box.top - boxes[i].bottom)];
      }, size);
      const expected = [0, 12, size, size/3, size/3, size, size, size, 2*size];
      expect.soft(measured.map((x,i) => Math.abs(x - expected[i]) <= 1)).toEqual(expected.map(() => true));
      await capture("bottom-" + size);
      await page.locator("#chat-log").evaluate(n => { n.scrollTop -= 90; });
      await capture("above-" + size);
    }
  });
});

test("the pattern covers the list and chat, leaving the composer clear", async ({ browser }, info) => {
  await withChat(browser, info, async ({ page, capture }) => {
    const box = page.locator(".chat-input-wrap");
    const sample = async (clip) => decodePNG(await page.screenshot({ clip })).data;
    const greens = data => {
      const values = new Uint32Array(256);
      for (let i = 1; i < data.length; i += 4) values[data[i]]++;
      const used = [...values.keys()].filter(i => values[i]);
      let count = 0;
      const median = used.find(i => (count += values[i]) >= data.length / 8);
      return { median, range: used.at(-1) - used[0], tones: used.length };
    };
    const inside = async () => {
      const { x, y, width, height } = await box.boundingBox();
      return greens(await sample({ x: x + 20, y: y + height - 28, width: width - 90, height: 16 }));
    };
    await page.evaluate(() => {
      document.querySelector(".etch-current").getAnimations().forEach(a => { a.pause(); a.currentTime = 1500; });
    });
    expect.soft((await inside()).tones).toBe(1);
    const pane = { x: 300, y: 130, width: 740, height: 300 };
    const on = await sample(pane);
    await page.evaluate(() => document.body.classList.remove("run-active"));
    const off = await sample(pane);
    const delta = (a, b) => {
      let peak = 0;
      for (let i = 1; i < a.length; i += 4) peak = Math.max(peak, a[i] - b[i]);
      return peak;
    };
    console.log("pattern", greens(off), "glow", delta(on, off));
    expect.soft(delta(on, off)).toBeGreaterThanOrEqual(5);
    // Count distinct 8-bit green levels. Six successive levels span five intervals.
    expect.soft(greens(off).tones).toBeGreaterThanOrEqual(6);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.evaluate(() => document.body.classList.add("run-active"));
    expect.soft(delta(await sample(pane), off)).toBe(0);
    for (const state of ["tall", "attachment", "empty"]) {
      await page.evaluate(state => {
        if (state === "tall") document.querySelector("#chat-composer").style.setProperty("--composer-height", "190px");
        if (state === "attachment") document.querySelector("#chat-attachments").innerHTML = '<span class="file-chip">Notes.txt</span>';
        if (state === "empty") document.body.classList.add("chat-start");
      }, state);
      await capture(state);
      expect.soft((await inside()).tones, state).toBe(1);
    }
    await page.evaluate(() => document.body.classList.remove("chat-start"));
    const colors = await page.evaluate(async () => (await import("/static/js/settings-chats.js")).BACKGROUND_COLORS);
    for (const long of [false,true]) {
      if (long) await page.locator(".chat-list").evaluate(list => {
        const folder = list.querySelector(".chat-list-folder");
        for (let i = 0; i < 25; i++) list.append(folder.cloneNode(true));
        list.scrollTop = 245;
      });
      for (const [key] of colors) {
        await page.evaluate(async key => (await import("/static/js/settings-chats.js")).applyBackground(key), key);
        const background = greens(await sample(pane));
        if (!long) {
          const contrast = await page.evaluate(() => {
            const luminance = channels => channels.map(c => c / 255).map(v => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4)
              .reduce((sum, v, i) => sum + v * [.2126,.7152,.0722][i], 0);
            const body = getComputedStyle(document.body);
            const bg = body.backgroundColor.match(/\d+/g).map(Number);
            const muted = body.getPropertyValue("--mute").trim().slice(1).match(/../g).map(hex => parseInt(hex,16));
            return [.102, .16].map(fade => {
              const alpha = 30 * fade / 255;
              const dark = muted.map(v => v * (1 - alpha));
              const light = bg.map(v => v + (255 - v) * alpha);
              return ((luminance(dark) + .05) / (luminance(light) + .05)).toFixed(2);
            });
          });
          console.log(key, contrast.join(" -> "));
        }
        for (const y of [107, 500]) {
          const list = greens(await sample({ x: 155, y, width: 64, height: 34 }));
          expect.soft(list.median, key + " " + y).toBe(background.median);
        }
        if (key === "graphite") await capture(long ? "long" : "short");
      }
    }
  });
});
