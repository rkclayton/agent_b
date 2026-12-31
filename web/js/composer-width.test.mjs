import assert from "node:assert/strict";
import path from "node:path";
import test from "node:test";
import { chat, measurePage } from "../../tests/page-fixture.mjs";

const model = { id: "one", model: "Fixture model", reasoning: { control: "effort", enabled: true, valid_efforts: ["medium"] } };
const active = chat("a", { workspace: "C:/work/Example project folder", permissions: "ask" });

function measure() {
  const wrap = document.querySelector("#chat-composer");
  const nodes = [...wrap.querySelectorAll("#chat-task, #chat-send, .chat-folder-choices > button")];
  const bounds = node => {
    const { left, top, right, bottom, width, height } = node.getBoundingClientRect();
    return { left, top, right, bottom, width, height };
  };
  return {
    viewport: innerWidth,
    composer: bounds(wrap),
    controls: nodes.filter(node => node.checkVisibility()).map(node => ({
      name: node.id || node.className,
      ...bounds(node),
    })),
    labels: nodes.filter(node => node.checkVisibility() && node.matches(".chat-folder-fixed, #chat-agent-choice"))
      .map(node => ({ name: node.id || node.className, width: node.clientWidth, scroll: node.scrollWidth })),
  };
}

for (const width of [320, 390, 480, 640, 1280]) {
  test(`message box controls fit at ${width}px`, async () => {
    const capture = process.env.AGENTB_COMPOSER_CAPTURES;
    const { value } = await measurePage({
      viewport: true, width, timeout: 30000,
      screenshot: capture && [390, 1280].includes(width) ? path.join(capture, `composer-${width}.png`) : undefined,
      storage: { "agentb.chat-list": { hidden: width < 640 } },
      api: { "/api/repositories": [{ repo: active.workspace }] },
      selected: active.id,
      state: {
        sessions: { a: active }, connections: [model],
        config: { agents: [{ name: "Fixture agent", id: "agent_b", b: "one" }], connections: [model] },
      },
      tree: { folders: [], chats: [active] }, measure,
    });
    assert.equal(value.viewport, width);
    const names = value.controls.map(control => control.name);
    for (const name of ["chat-task", "chat-send", "chat-folder-fixed", "chat-permission-choice", "chat-mic", "chat-thinking-choice", "chat-agent-choice"]) {
      assert.ok(names.includes(name), JSON.stringify(value));
    }
    for (const [index, control] of value.controls.entries()) {
      assert.ok(control.width > 0 && control.height > 0, JSON.stringify(control));
      assert.ok(control.left >= value.composer.left && control.right <= Math.min(width, value.composer.right) + .5, JSON.stringify(control));
      assert.ok(control.top >= value.composer.top && control.bottom <= value.composer.bottom + .5, JSON.stringify(control));
      for (const other of value.controls.slice(index + 1)) {
        const overlap = Math.min(control.right, other.right) - Math.max(control.left, other.left) > .5 &&
          Math.min(control.bottom, other.bottom) - Math.max(control.top, other.top) > .5;
        assert.ok(!overlap, `${control.name} overlaps ${other.name} at ${width}px`);
      }
    }
    for (const label of value.labels) assert.ok(label.scroll <= label.width + 1, JSON.stringify(label));
  });
}
