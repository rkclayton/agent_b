// item 3bz: an agent has one default model and can be ticked onto others. Settings sets the
// default and the ticks; a chat starts on its agent's default; the bottom bar's one agent item
// shows the agent with its model, and its menu picks either; a model picked in a chat stays
// with that chat; removing a default model moves its agents or leaves them with no model.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));

test("3bz an agent has a default model and is offered on others", async ({}, testInfo) => {
  test.setTimeout(420_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-3bz-"));
  const exe = join(root, "Agent_b.exe");
  await promisify(execFile)(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const options = { exe, appRoot: repo, data: join(root, "data"), modelIDs: ["ui-harness", "second-model", "third-model"] };
  // an old config: Reviewer is bound to the second model the way agents were before
  let f = await start({ ...options, configure(config) {
    const first = config.connections[0];
    config.connections.push({ ...structuredClone(first), id: "second", label: "Second", model: "second-model" }, { ...structuredClone(first), id: "third", label: "Third", model: "third-model" });
    config.agents.push({ ...structuredClone(config.agents[0]), name: "Reviewer", b: "second" });
  } });
  try {
    let state = await f.getState();
    const first = state.config.connections[0].id;
    const agentNamed = (name, value = state) => value.config.agents.find(agent => agent.name === name);
    expect(agentNamed("Reviewer").model_assignment?.connection_id).toBe("second");
    expect(agentNamed("Reviewer").models).toEqual(["second"]);
    expect(agentNamed("Reviewer").b || "").toBe("");

    let page = await f.context.newPage();
    await page.addInitScript(() => localStorage.setItem("agentb.chat-list", JSON.stringify({ hidden: true, width: 240 })));
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${f.base}/chat?setup=skip`);
    const openSettings = async () => {
      await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "agents" } })));
      await expect(page.getByRole("button", { name: "Add agent", exact: true })).toBeVisible();
    };
    const closeSettings = async () => { await page.keyboard.press("Escape"); await expect(page.locator("#chat-task")).toBeVisible(); };
    const settle = async (check) => expect.poll(async () => { state = await f.getState(); return check(state); }, { timeout: 15_000 }).toBe(true);

    // Add agent asks for a name and a default model, nothing else
    await openSettings();
    await page.getByRole("button", { name: "Add agent", exact: true }).click();
    const form = page.locator("[data-add-agent]");
    await expect(form.locator("label")).toHaveCount(2);
    await form.locator("[name=name]").fill("Writer");
    await form.locator("[name=default_model]").selectOption("third");
    await page.getByRole("button", { name: "Confirm", exact: true }).click();
    await settle(value => agentNamed("Writer", value)?.model_assignment?.connection_id === "third");
    expect(agentNamed("Writer").models).toEqual(["third"]);
    const agents = page.locator(".agent-settings-card");
    await expect(agents.first().getByLabel("Default model")).toBeVisible();
    await expect(agents.first()).not.toContainText("Effort");

    // tick Writer onto the first model in its "In use by"; the defaults are starred and fixed
    await page.locator(`[data-action=model-select][data-id="${first}"]`).click();
    await page.getByRole("tab", {name:"Connection",exact:true}).click();
    const modelRow = page.locator(`.model-detail[data-id="${first}"]`);
    await modelRow.getByRole("button", { name: "In use by" }).click();
    const ticks = modelRow.locator(".setting-menu");
    await expect(ticks).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("3bz-in-use-by.png") });
    await ticks.locator(`input[data-agent-id="${agentNamed("Writer").id}"]`).check();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await settle(value => JSON.stringify(agentNamed("Writer", value)?.models) === JSON.stringify(["third", first]));
    await expect(page.locator(`[data-action=model-select][data-id="third"]`)).toContainText("Writer ★");
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await page.screenshot({ path: testInfo.outputPath(`3bz-settings-${width}.png`) });
    }
    await page.setViewportSize({ width: 1280, height: 860 });
    await closeSettings();

    // picking Writer in the chat puts the chat on Writer and its default
    const bar = page.locator("#chat-agent-choice"), menu = page.locator(".shell-connection-menu");
    const open = async () => { if (!(await menu.isVisible())) await bar.click(); await expect(menu).toBeVisible(); };
    await open();
    await menu.locator(".shell-connection-choice", { hasText: "Writer" }).click();
    await expect(bar).toContainText("Writer");
    await expect(bar.locator(".chat-agent-model")).toHaveText("third-model");
    const send = async (text) => {
      await page.locator("#chat-task").fill(text);
      await page.locator("#chat-task").press("Enter");
      await expect.poll(() => f.modelRequests.find(request => JSON.stringify(request.messages || []).includes(text))?.model, { timeout: 20_000 }).toBeTruthy();
      await expect.poll(async () => Object.values((await f.getState()).sessions).every(chat => !/running|queued|stopping/.test(chat.run?.status || "")), { timeout: 20_000 }).toBe(true);
      return f.modelRequests.find(request => JSON.stringify(request.messages || []).includes(text)).model;
    };
    expect(await send("writer on its default")).toBe("third-model");
    state = await f.getState();
    const chat = Object.values(state.sessions).find(value => !value.closed && value.agent_name === "Writer");

    // its one menu: the agents, then exactly the two models it is ticked on, default starred
    await open();
    await expect(menu.locator(".shell-menu-empty")).toHaveText(["Agent", "Model for this chat"]);
    await expect(menu.locator(".shell-connection-choice:not([data-model]) .shell-agent-name")).toHaveText(["UI", "Reviewer", "Writer"]);
    const models = menu.locator(".shell-connection-choice[data-model]");
    await expect(models).toHaveCount(2);
    await expect(models.nth(0)).toContainText("third-model");
    await expect(models.nth(0)).toContainText("★");
    await expect(models.nth(0)).toContainText("✓");
    await expect(models.nth(1)).toContainText("ui-harness");
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".shell-connection-menu"))).toEqual([]);
    await page.screenshot({ path: testInfo.outputPath("3bz-menu.png") });

    // a model picked here is this chat's only
    await models.nth(1).click();
    await settle(value => value.sessions[chat.id]?.connection_id === first && value.sessions[chat.id]?.model_override === true);
    await expect(bar.locator(".chat-agent-model")).toHaveText("ui-harness");
    expect(await send("writer on the chat's own model")).toBe("ui-harness");
    expect(agentNamed("Writer", await f.getState()).model_assignment.connection_id).toBe("third");
    // a new chat with the same agent starts on the default
    await page.locator(".chat-list-new").evaluate(node => node.click());
    await settle(value => Object.values(value.sessions).filter(item => !item.closed && item.agent_name === "Writer").length === 2);
    const second = Object.values(state.sessions).find(value => !value.closed && value.agent_name === "Writer" && value.id !== chat.id);
    expect(second.connection_id).toBe("third");
    expect(state.sessions[chat.id].connection_id).toBe(first);

    // the bar at three sizes: one item, agent and model, last in the bar
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await page.goto(`${f.base}/chat?session=${encodeURIComponent(chat.id)}`);
      await expect(bar).toContainText("Writer");
      await expect(page.locator("#chat-model-choice")).toHaveCount(0);
      expect(await page.locator(".chat-folder-choices > :not([hidden])").evaluateAll(nodes => nodes.filter(node => node.getBoundingClientRect().width > 0).at(-1)?.id)).toBe("chat-agent-choice");
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".chat-folder-choices"))).toEqual([]);
      await page.screenshot({ path: testInfo.outputPath(`3bz-bar-${width}.png`) });
    }

    // reopen the app: the chat kept its pair
    await f.stop();
    f = await start({ ...options, reuseConfig: true });
    page = await f.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${f.base}/chat?session=${encodeURIComponent(chat.id)}`);
    await expect(page.locator("#chat-agent-choice")).toContainText("Writer");
    await expect(page.locator("#chat-agent-choice .chat-agent-model")).toHaveText("ui-harness");
    state = await f.getState();
    expect([state.sessions[chat.id].agent_name, state.sessions[chat.id].connection_id]).toEqual(["Writer", first]);

    // removing a default model: once moving its agents, once with Remove anyway
    await page.evaluate(async (id) => { const { api } = await import("/static/js/bus.js"); await api(`/api/sessions/${encodeURIComponent(id)}?force=1`, undefined, "DELETE"); }, second.id);
    await openSettings();
    await page.locator('[data-action="remove-connection"][data-id="third"]').click();
    const popover = page.locator(".confirm-popover");
    await expect(popover).toContainText("It is the default model of Writer.");
    await popover.locator("[data-remove-replacement]").selectOption("second");
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".confirm-popover"))).toEqual([]);
    await page.screenshot({ path: testInfo.outputPath("3bz-remove-warning.png") });
    await popover.getByRole("button", { name: /and move them/ }).click();
    await settle(value => !value.config.connections.some(item => item.id === "third") && agentNamed("Writer", value)?.model_assignment?.connection_id === "second");
    await page.locator('[data-action="remove-connection"][data-id="second"]').click();
    await expect(popover).toContainText(/default model of (Reviewer, Writer|Writer, Reviewer)/);
    await popover.getByRole("button", { name: "Remove anyway", exact: true }).click();
    await settle(value => !value.config.connections.some(item => item.id === "second") && ["Writer", "Reviewer"].every(name => agentNamed(name, value)?.model_assignment?.connection_id === ""));
    const writerRow = page.locator(`tr[data-agent-card="${agentNamed("Writer").id}"]`);
    await expect(writerRow.getByRole("combobox", { name: "Default model" })).toHaveValue("");
    await expect(writerRow.getByRole("combobox", { name: "Default model" }).locator("option:checked")).toHaveText("no model");
    await closeSettings();

    // a new chat with an agent that has no model asks for one, then starts on the one picked
    const before = Object.keys(state.sessions).length;
    await page.locator(".chat-list-new").evaluate(node => node.click());
    const menuNow = page.locator(".shell-connection-menu");
    await expect(menuNow).toBeVisible();
    await expect(menuNow.locator(".shell-menu-empty")).toHaveText(["Agent", "Model for this chat"]);
    await expect(menuNow.locator(".shell-connection-choice", { hasText: "Writer" })).toContainText("no model");
    expect(Object.keys((await f.getState()).sessions).length).toBe(before);
    await menuNow.locator(".shell-connection-choice[data-model]", { hasText: "ui-harness" }).click();
    await settle(value => Object.values(value.sessions).some(item => !item.closed && item.agent_name === "Writer" && item.id !== chat.id && item.connection_id === first));
  } finally {
    await f.stop();
  }
});
