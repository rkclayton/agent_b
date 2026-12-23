import assert from "node:assert/strict";
import test from "node:test";
import { chat, measurePage } from "../../tests/page-fixture.mjs";

// Item 3df: he was reading further up when he sent from his phone. His message brings the PC back
// to the newest row, as one typed at the PC does; what anything else sends moves nothing.
const one = chat("one", { chat: Array.from({ length: 60 }, (_, at) => ({ type: "user", key: `m${at}`, text: `Fixture note ${at}` })), cursor: { generation: "g", offset: 1 } });
const measure = async () => {
  const { reduce } = await import("/static/js/bus.js"), log = document.querySelector("#chat-log");
  const wait = () => new Promise((done) => setTimeout(done, 400)), found = [];
  let offset = 1;
  for (const value of [{ request_id: "from-the-phone" }, {}, { agent_mail: { from: "Writer", hop: 1, limit: 3 } }]) {
    log.dispatchEvent(new WheelEvent("wheel", { deltaY: -200 })); log.scrollTop = 0; await wait();
    const away = log.scrollHeight - log.clientHeight - log.scrollTop > 100, key = `sent${offset}`;
    reduce({ type: "projection.patch", data: { schema_version: 1, session_id: "one", previous_cursor: { generation: "g", offset }, cursor: { generation: "g", offset: ++offset }, operations: [{ op: "append", path: "/chat", value: { type: "user", key, text: "Sent now", ...value } }] } });
    await wait();
    const row = log.querySelector(`[data-entry-key="${key}"]`)?.getBoundingClientRect(), box = log.getBoundingClientRect();
    found.push({ away, shown: !!row && row.top < box.bottom && row.bottom > box.top });
  }
  return found;
};

test("a message from the phone brings the page to it, and another sender's does not 3df", async () => {
  const { value } = await measurePage({ state: { sessions: { one }, config: { agents: [], connections: [] } }, selected: "one", measure, timeout: 30000 });
  assert.deepEqual(value, [{ away: true, shown: true }, { away: true, shown: false }, { away: true, shown: false }]);
});
