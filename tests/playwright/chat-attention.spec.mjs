import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

test("two windows show and clear permission and question marks on a closed folder, Pinned, and the robot", async ({ browser }) => {
  const workspace = "C:/work/Studio";
  const sessions = Object.fromEntries(Array.from({ length: 30 }, (_, i) => {
    const id = `demo-${i}`;
    return [id, chat(id, { workspace, run: { status: i === 0 ? "running" : "idle" } })];
  }));
  const tree = {
    chats: Object.keys(sessions).map(id => ({ id, categories: id === "demo-1" || id === "demo-2" ? ["pinned"] : [] })),
    categories: [{ id: "pinned", name: "Pinned" }],
  };
  const fixture = await servePage({ selected: "demo-0", tree, state: { sessions, config: { agents: [{ name: "agent_b", b: "one" }] } },
    storage: { "agentb.chat-list": { width: 240, closedGroups: ["recent:c:/work/studio", "category:pinned"] } } });
  const pages = [];
  const offsets = new Map();
  const patch = (id, kind) => {
    const offset = offsets.get(id) || 1;
    offsets.set(id, offset + 1);
    fixture.emit({ type: "projection.patch", data: {
      session_id: id, schema_version: 1, previous_cursor: { generation: 1, offset },
      cursor: { generation: 1, offset: offset + 1 },
      operations: [
        { op: "replace", path: "/run/status", value: kind ? "paused" : "idle" },
        { op: "replace", path: "/pending_approval", value: kind ? { event: { data: { kind } } } : null },
      ],
    } });
  };
  const folder = page => page.locator('[data-folder="c:/work/studio"]');
  const pinned = page => page.locator('[data-category="pinned"]');
  const robot = page => page.locator(".shell-app-robot");
  const mark = root => root.locator(".chat-attention-badge");
  const check = async (kind, label) => {
    for (const page of pages) {
      for (const root of [folder(page), pinned(page), robot(page)]) {
        if (kind) {
          await expect(mark(root)).toBeVisible();
          await expect(mark(root)).toHaveAttribute("data-wait-kind", kind);
          await expect(mark(root)).toHaveAttribute("title", label);
        } else await expect(mark(root)).toBeHidden();
      }
      if (kind) {
        await expect(folder(page).locator("summary")).toHaveAccessibleDescription(label);
        await expect(robot(page)).toHaveAccessibleName(new RegExp(label));
      }
    }
  };
  try {
    for (const reducedMotion of ["no-preference", "reduce"]) {
      const page = await browser.newPage({ viewport: { width: 1280, height: 760 }, reducedMotion });
      pages.push(page);
      await page.goto(fixture.url + "?setup=skip");
      await expect(folder(page)).toBeVisible();
      await expect(folder(page)).not.toHaveAttribute("open");
      await expect(folder(page)).toHaveClass(/working/);
      await expect(folder(page).locator(".chat-list-row")).toHaveCount(0);
      await expect(pinned(page)).not.toHaveAttribute("open");
    }
    await check("");
    patch("demo-1", "question");
    await check("question", "Asked you a question");
    patch("demo-2", "shell");
    await check("permission", "Waiting for your permission");
    await expect(mark(robot(pages[0]))).toHaveCSS("animation-duration", "1.6s");
    await expect(mark(robot(pages[1]))).toHaveCSS("animation-name", "none");
    await pinned(pages[0]).locator("summary").click();
    await expect(mark(pinned(pages[0]))).toBeHidden();
    await pinned(pages[0]).locator("summary").click();
    await check("permission", "Waiting for your permission");
    await folder(pages[0]).locator("summary").click({ position: { x: 36, y: 12 } });
    await expect(folder(pages[0]).locator(".chat-list-row")).toHaveCount(30);
    await expect(folder(pages[0]).locator("[data-session=demo-2] .chat-list-needs")).toBeVisible();
    await check("permission", "Waiting for your permission");
    patch("demo-2", "");
    await check("question", "Asked you a question");
    patch("demo-1", "");
    await check("");
    await expect(folder(pages[0])).toHaveClass(/working/);
  } finally {
    for (const page of pages) await page.close();
    await fixture.close();
  }
});
