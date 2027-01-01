import assert from "node:assert/strict";
import test from "node:test";
import { chat, measurePage } from "../../tests/page-fixture.mjs";

const measure = async () => {
  document.querySelector("#chat-agent-choice").click();
  await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  const menu = document.querySelector(".shell-connection-menu");
  return {
    height: menu.offsetHeight,
    rows: [...menu.querySelectorAll("[data-model]")].map(row => {
      const name = row.querySelector(".shell-agent-name");
      const mark = row.querySelector("[role=img]");
      return {
        height: row.offsetHeight, nameHeight: name.offsetHeight, overflow: getComputedStyle(name).textOverflow,
        mark: mark?.title, label: mark?.getAttribute("aria-label"),
        right: mark && row.getBoundingClientRect().right - mark.getBoundingClientRect().right,
        aligned: mark && Math.abs(mark.getBoundingClientRect().top - name.getBoundingClientRect().top) <= 2,
      };
    }),
  };
};

for (const width of [900, 390]) test("Model marks share a line at " + width, async t => {
  const connections = [{id:"one",model:"Studio"}, {id:"two",model:"Extended-" + "edition-".repeat(11)}];
  const agents = [{id:"agent_b",name:"agent_b",b:"one",models:["one","two"]}, {id:"review",name:"Review",b:"one"}];
  const a = chat("a",{ connection_id:"two",model_override:"two" });
  const {value} = await measurePage({
    width, height:640, viewport:true, selected:"a", state:{sessions:{a},connections,config:{agents,connections}},
    tree:{folders:[],chats:[a]},measure,
    screenshot: process.env.AGENTB_MENU_CAPTURE && process.env.AGENTB_MENU_CAPTURE + "-" + width + ".png",
  });
  t.diagnostic(JSON.stringify(value));
  const [usual,active] = value.rows;
  assert.equal(value.rows.length,2);
  assert.equal(usual.height,active.height);
  assert.equal(active.nameHeight,18);
  assert.equal(active.overflow,"ellipsis");
  assert.ok(usual.aligned && active.aligned && usual.right > active.right);
  assert.deepEqual([usual.mark,active.mark],["This agent's usual model","In use"]);
  assert.deepEqual([usual.label,active.label],[usual.mark,active.mark]);
});
