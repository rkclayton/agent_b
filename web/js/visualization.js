import { windowPath } from "./desktop-window.js";
// item 38k: the agent's HTML answer, drawn as a sealed frame the server finished. The frame
// is its own document with no origin: the agent's scripts run in it (operator 2026-12-15),
// with nothing from outside, no forms, and no reach into this page. It tells this page its
// height and asks it to open a link he clicked; this page opens only web and mail links, and
// only while his click is still live.
const make = (document, tag, text) => {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  return node;
};

export function frameAddress(source) {
  const query = new URLSearchParams({ session: source.sessionID || "", entry_key: source.entryKey || "" });
  return windowPath(`/api/visualization-frame?${query}`);
}

const heightLimit = 16000;
const listening = new WeakSet();

export function openableLink(address) {
  try {
    const url = new URL(String(address));
    return ["http:", "https:", "mailto:"].includes(url.protocol) ? url.href : "";
  } catch {
    return "";
  }
}

function listen(view) {
  if (listening.has(view)) return;
  listening.add(view);
  view.addEventListener("message", (event) => {
    const message = event.data;
    if (!message || message.abFrame !== 1) return;
    const frame = [...view.document.querySelectorAll("iframe.visualization-frame")].find((node) => node.contentWindow === event.source);
    if (!frame) return;
    if (typeof message.csv==="boolean") {
      frame.dataset.csv=String(message.csv);
      frame.dataset.filled=String(message.filled===true);
      frame.dataset.title=typeof message.title==="string" ? message.title.slice(0,100) : "";
      frame.dispatchEvent(new CustomEvent("export-ready"));
    }
    if (Number.isFinite(message.height) && message.height > 0) {
      const height = `${Math.min(Math.ceil(message.height), heightLimit)}px`;
      if (frame.style.height !== height) frame.style.height = height;
      let note = frame.parentElement.querySelector(".frame-limit");
      if (message.height > heightLimit && !note) {
        note = make(view.document, "p", "Visualization cut off at 16,000 pixels.");
        note.className = "frame-limit";
        frame.after(note);
      } else if (message.height <= heightLimit) note?.remove();
    }
    const link = typeof message.open === "string" ? openableLink(message.open) : "";
    if (link && view.navigator.userActivation?.isActive !== false) {
      view.open(link, "_blank", "noopener,noreferrer");
    }
  });
}

export function createVisualization(document, data, _scroller, _onExplore, source = {}) {
  const root = make(document, "section");
  root.className = "chat-visualization";
  root.setAttribute("aria-label", "Visualization");
  if (typeof data?.html !== "string" || !source.sessionID || !source.entryKey) {
    const text = make(document, "p", data?.text || "");
    text.className = "visualization-text";
    root.append(text);
    return root;
  }
  if (document.defaultView) listen(document.defaultView);
  const frame = make(document, "iframe");
  frame.className = "visualization-frame";
  frame.title = "Visualization";
  frame.setAttribute("sandbox", "allow-scripts");
  frame.setAttribute("referrerpolicy", "no-referrer");
  const palette = document.defaultView?.getComputedStyle?.(document.documentElement);
  const colors = ["ink","soft","mute","signal","trace","alarm","blue","well","bezel","hair"].map(key => {
    const value = palette?.getPropertyValue("--" + key).trim();
    return /^#[0-9a-f]{6}$/i.test(value) ? value.slice(1) : "";
  });
  frame.src = frameAddress(source) + (colors.some(Boolean) ? "&palette=" + colors.join(",") : "");
  root.append(frame);
  return root;
}
