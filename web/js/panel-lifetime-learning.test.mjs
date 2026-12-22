import assert from "node:assert/strict";
import test from "node:test";

import { learningView } from "./panel-lifetime.js";

const now = new Date(2026, 0, 15, 18, 0);
const at = (day, hour, minute) => new Date(2026, 0, day, hour, minute).toISOString();

test("Learning shows the counts on disk and the newest change first 3am", () => {
  const view = learningView({
    learned: { notes: 14, skills: 3, yours_notes: 5, yours_skills: 2 },
    learning: [
      { at: at(14, 9, 12), kind: "cleared", name: "all its notes, by you in Settings" },
      { at: at(15, 14, 32), kind: "skill added", name: "seed-order", chat: "s1" },
    ],
  }, { prompt: "\n  Plans the beds.\nKeep it short." }, { s1: { label: "Spring beds" } }, now);
  assert.equal(view.role, "Plans the beds.");
  assert.deepEqual(view.figures, [["notes it saved", "14"], ["skills it wrote", "3"], ["yours: notes · skills on", "5 · 2"], ["last learned", "today 14:32"]]);
  assert.deepEqual(view.rows, [
    { when: "today 14:32", change: "skill added", what: "seed-order", chat: "Spring beds", alarm: false },
    { when: "Jan 14 09:12", change: "cleared", what: "all its notes, by you in Settings", chat: "—", alarm: true },
  ]);
});

test("an agent that has learned nothing shows zeros and no list 3am", () => {
  const view = learningView({ learned: { notes: 0, skills: 0, yours_notes: 0, yours_skills: 0 } }, {}, {}, now);
  assert.equal(view.rows.length, 0);
  assert.deepEqual(view.figures.at(-1), ["last learned", "—"]);
  assert.equal(learningView({}, {}, {}, now), null);
});
