// The 4px top edge between the transcript and composer is the resize handle.
// Dragging it up makes the message box taller and the transcript shorter, smoothly,
// and the height is remembered for this surface so it is set once rather than every
// time. What is typed is untouched, the transcript is never scrolled, and neither
// area can be dragged away: the composer stops between COMPOSER_MIN and the space
// the window can spare above TRANSCRIPT_MIN. The handle is outside that height,
// so a zero-height composer is still reversible from the same edge.
//
// It lives in its own module because a drag is only proven by dragging it, and the
// gate needs to load this behaviour without loading the whole chat surface.
// zero is now a remembered position. The strip does not collapse with
// the input row, so the operator can drag it open again without another control.
export const COMPOSER_MIN = 0;
const TRANSCRIPT_MIN = 120;
const HEIGHT_KEY = "agentb.composer-height";
const COMPOSER_COLUMN_MIN = 90;
const COMPOSER_ACTIONS_MIN = 36;

export function composerLayoutForHeight(height) {
  if (height < COMPOSER_ACTIONS_MIN) return "shut";
  return height < COMPOSER_COLUMN_MIN ? "row" : "column";
}

function clampComposerHeight(height, { current, transcript }) {
  const ceiling = Math.max(COMPOSER_MIN, transcript + current - TRANSCRIPT_MIN);
  return Math.round(Math.min(Math.max(height, COMPOSER_MIN), ceiling));
}

export function installComposerResize({ handle, strip = handle, composer, input, log, store = globalThis.localStorage } = {}) {
  if (!strip || !composer || !input) return;

  const currentHeight = () => {
    const raw = Number.parseFloat(composer.style.getPropertyValue("--composer-height"));
    return Number.isFinite(raw) ? raw : input.getBoundingClientRect().height;
  };
  const applyLayout = (height) => {
    composer.dataset.composerLayout = composerLayoutForHeight(height);
  };
  const apply = (height) => {
    const value = clampComposerHeight(height, { current: currentHeight(), transcript: log?.clientHeight || 0 });
    composer.style.setProperty("--composer-height", `${value}px`);
    applyLayout(value);
    return value;
  };

  // item 343 check 6: before a chat's first accepted message the composer uses
  // its standard height, ignores any saved drag height and has no handle; after
  // it, the saved height returns, and a saved zero gives the standard height.
  let start = false;
  const remembered = () => {
    try { return Number.parseFloat(store?.getItem(HEIGHT_KEY) ?? ""); } catch { return Number.NaN; }
  };
  const restore = () => {
    const saved = remembered();
    if (Number.isFinite(saved) && saved > COMPOSER_MIN) composer.style.setProperty("--composer-height", `${saved}px`);
    else composer.style.removeProperty("--composer-height");
  };
  restore();
  applyLayout(currentHeight());
  const measuredBox = input.closest?.(".chat-input-wrap") || input;
  new ResizeObserver(() => applyLayout(currentHeight())).observe(measuredBox);

  strip.addEventListener("pointerdown", (event) => {
    if (event.button !== 0 || start) return;
    const startY = event.clientY;
    const startHeight = currentHeight();
    event.preventDefault();
    strip.classList.add("dragging");
    strip.setPointerCapture?.(event.pointerId);
    const move = (moveEvent) => apply(startHeight + (startY - moveEvent.clientY));
    const finish = () => {
      strip.removeEventListener("pointermove", move);
      strip.removeEventListener("pointerup", finish);
      strip.removeEventListener("pointercancel", finish);
      strip.classList.remove("dragging");
      try { store?.setItem(HEIGHT_KEY, String(Math.round(currentHeight()))); } catch { /* it lasts this session */ }
    };
    strip.addEventListener("pointermove", move);
    strip.addEventListener("pointerup", finish);
    strip.addEventListener("pointercancel", finish);
  });
  const setStart = (next) => {
      next = Boolean(next);
      if (next === start) return;
      start = next;
      strip.hidden = start;
      if (start) composer.style.removeProperty("--composer-height");
      else restore();
      applyLayout(currentHeight());
  };
  return { setStart };
}
