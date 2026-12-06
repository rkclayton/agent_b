import test from "node:test";
import assert from "node:assert/strict";
import { activitySummary, topAgents } from "./panel-lifetime.js";

const agent = (name, chats, runs, wall, model = "") => ({ name, model, counters: { chats, runs, wall_ms: wall } });

// item 34q check 4: seven agents; the five rows plus every agent not shown add
// up to the totals, and the row of the agent whose cards are open shows exactly
// its overall card's chats, runs and time working.
test("the top five agents agree with the cards and the totals 34q", () => {
  const entries = [
    agent("agent_b", 12, 40, 7_200_000, "model-a"), agent("Writer", 3, 9, 600_000, "model-b"), agent("Reviewer", 5, 9, 600_000, "model-c"),
    agent("Coder", 8, 20, 3_000_000), agent("Planner", 2, 2, 90_000), agent("Quiet", 1, 1, 30_000), agent("Unused", 0, 0, 0),
  ];
  const usage = topAgents(entries);
  assert.deepEqual(usage.rows.map((row) => row.name), ["agent_b", "Coder", "Reviewer", "Writer", "Planner"], "time, then runs, then name");
  assert.equal(usage.rest.agents, 1);
  for (const key of ["chats", "runs", "wall"]) {
    const shown = usage.rows.reduce((sum, row) => sum + row[key], 0);
    const all = entries.reduce((sum, entry) => sum + Number({ chats: entry.counters.chats, runs: entry.counters.runs, wall: entry.counters.wall_ms }[key]), 0);
    assert.equal(shown + usage.rest[key], usage.total[key]);
    assert.equal(usage.total[key], all);
  }
  for (const entry of entries.filter((item) => item.counters.runs)) {
    const row = usage.rows.find((item) => item.name === entry.name);
    if (!row) continue;
    const card = Object.fromEntries(activitySummary(entry.counters).overall);
    assert.equal(row.figures.chats, card.chats);
    assert.equal(row.figures.runs, card.runs);
    assert.equal(row.figures.wall, card["time working"]);
  }
  assert.equal(usage.rows[0].scale.wall, 1);
  assert.equal(usage.rows[0].sentence, "agent_b, model-a: 12 chats, 40 runs, 2.0 h working.");
});

test("fewer agents with use show only those; none shows no chart 34q", () => {
  assert.equal(topAgents([agent("A", 1, 1, 1000), agent("B", 0, 0, 0)]).rows.length, 1);
  assert.equal(topAgents([agent("B", 0, 0, 0)]).rows.length, 0);
});
