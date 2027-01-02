// Sample the original curves together. A zero playback rate keeps CSS in
// charge of pauses, cancellation and reduced motion without a compositor
// ticking independently for every tiny moving part.
const moving = new Set();
let timer = 0, frame = 0, last = 0, pending = null;
const interval = 1000 / 15;

function wake() {
  if (timer || frame) return;
  timer = setTimeout(() => {
    timer = 0;
    frame = requestAnimationFrame(paint);
  }, Math.max(0, last + interval - performance.now()));
}

function paint(now) {
  frame = 0;
  const elapsed = now - last;
  last = now;
  const render = pending;
  pending = null;
  for (const animation of moving) {
    if (animation.playState !== "running" || !animation.effect.target?.isConnected) {
      moving.delete(animation);
      continue;
    }
    animation.currentTime += elapsed;
  }
  if (render) render();
  if (moving.size) wake();
}

export function scheduleChatPaint(render) {
  pending = render;
  if (render) wake();
}

export function installChatMotion() {
  function watch(animation) {
    if (!/^(etch-current|scan-[123]|agent-robot-.*|runner-tie|chat-line-sweep|context-sweep|queue-dot|caret)$/.test(animation.animationName)) return;
    if (animation.playState !== "running" || !animation.effect.getTiming().duration) return;
    if (!moving.size && !timer && !frame) last = performance.now();
    animation.playbackRate = 0;
    moving.add(animation);
    wake();
  }
  document.addEventListener("animationstart", event => {
    for (const animation of event.target.getAnimations()) watch(animation);
  });
  function sync() {
    moving.clear();
    const root = document.documentElement;
    if (root.hasAttribute("data-host-hidden") || root.hasAttribute("data-page-hidden")) return;
    for (const animation of document.getAnimations()) watch(animation);
  }
  new MutationObserver(sync).observe(document.documentElement, {
    attributes: true, attributeFilter: ["data-host-hidden", "data-page-hidden"],
  });
  sync();
}
