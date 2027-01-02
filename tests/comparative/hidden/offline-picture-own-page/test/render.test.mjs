import test from "node:test";
import assert from "node:assert/strict";
import { drawOffline } from "../src/render.mjs";

const page = (name) => ({
  name,
  pages: 0,
  opened: [],
  drawn: [],
  open(url) { this.opened.push(url); },
  draw(spec) { this.drawn.push(spec); this.pages += 1; this.last = spec; },
  picture(index) { return `${this.name}#${index}`; },
});

test("an offline picture is drawn in our own page", () => {
  const own = page("own");
  const result = drawOffline({ shape: "circle" }, { own });
  assert.equal(result.opened, "own");
  assert.deepEqual(own.drawn, [{ shape: "circle" }]);
});

test("a browser page lying around is not used", () => {
  const own = page("own");
  const browser = page("browser");
  const result = drawOffline({ shape: "circle" }, { own, browser });
  assert.equal(result.opened, "own");
  assert.equal(browser.drawn.length, 0);
  assert.equal(browser.opened.length, 0);
  assert.equal(result.picture, "own#0");
});

test("the picture comes from the page it was drawn in", () => {
  const own = page("own");
  own.pages = 4;
  assert.equal(drawOffline({ shape: "bar" }, { own }).picture, "own#4");
});
