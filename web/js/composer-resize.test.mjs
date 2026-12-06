import assert from "node:assert/strict";
import test from "node:test";

import { installComposerResize } from "./composer-resize.js";

globalThis.ResizeObserver ??= class { observe() {} };

function fixture(saved) {
  const listeners = {};
  const properties = new Map();
  const strip = { hidden: false, classList: { add() {}, remove() {} }, addEventListener: (type, fn) => { listeners[type] = fn; }, removeEventListener() {}, setPointerCapture() {} };
  const composer = {
    dataset: {},
    style: {
      setProperty: (name, value) => properties.set(name, value),
      removeProperty: (name) => properties.delete(name),
      getPropertyValue: (name) => properties.get(name) ?? "",
    },
  };
  const input = { getBoundingClientRect: () => ({ height: 60 }), closest: () => null };
  const values = new Map(saved === undefined ? [] : [["agentb.composer-height", String(saved)]]);
  const store = { getItem: (key) => values.get(key) ?? null, setItem: (key, value) => values.set(key, value) };
  const controller = installComposerResize({ handle: strip, composer, input, log: { clientHeight: 600 }, store });
  return { controller, strip, height: () => properties.get("--composer-height"), drag: () => listeners.pointerdown?.({ button: 0, clientY: 300, preventDefault() {}, pointerId: 1 }), values };
}

// Item 343 check 6: a new chat's composer is visible and fixed; the first send
// brings back the saved height, and a saved zero gives the standard height.
test("an empty chat uses the standard composer height with no handle", () => {
  for (const saved of [0, 117]) {
    const view = fixture(saved);
    view.controller.setStart(true);
    assert.equal(view.height(), undefined, `saved ${saved}: no saved height while empty`);
    assert.equal(view.strip.hidden, true, "the resize handle is hidden");
    view.drag();
    assert.equal(view.values.get("agentb.composer-height"), String(saved), "a drag does nothing while empty");
    view.controller.setStart(false);
    assert.equal(view.height(), saved > 0 ? `${saved}px` : undefined, `saved ${saved}: usable height after the first send`);
    assert.equal(view.strip.hidden, false, "the handle returns");
  }
});

test("an existing chat keeps a custom saved height and never restores zero", () => {
  assert.equal(fixture(117).height(), "117px");
  assert.equal(fixture(0).height(), undefined);
  assert.equal(fixture(undefined).height(), undefined);
});
