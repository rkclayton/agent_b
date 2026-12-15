// item 38k: the agent's HTML answer, drawn as a sealed frame the server finished. The frame
// is its own document with its own policy (no scripts, nothing from outside the app, no
// forms); this page only sizes it to its content.
const make = (document, tag, text) => {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  return node;
};

export function frameAddress(source) {
  const query = new URLSearchParams({ session: source.sessionID || "", entry_key: source.entryKey || "" });
  return `/api/visualization-frame?${query}`;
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
  const frame = make(document, "iframe");
  frame.className = "visualization-frame";
  frame.title = "Visualization";
  frame.setAttribute("sandbox", "allow-same-origin allow-popups allow-popups-to-escape-sandbox");
  frame.setAttribute("referrerpolicy", "no-referrer");
  frame.src = frameAddress(source);
  let observer;
  const fit = () => {
    const body = frame.contentDocument?.body;
    if (!body) return;
    const height = Math.ceil(body.getBoundingClientRect().height);
    if (height > 0 && frame.style.height !== `${height}px`) frame.style.height = `${height}px`;
  };
  frame.addEventListener("load", () => {
    observer?.disconnect();
    const view = frame.contentWindow;
    if (!view || !frame.contentDocument?.body) return;
    fit();
    observer = new view.ResizeObserver(fit);
    observer.observe(frame.contentDocument.body);
  });
  root.append(frame);
  return root;
}
