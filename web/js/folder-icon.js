const svgNamespace = "http://www.w3.org/2000/svg";
const back = "M3 6.5C3 5.1 4.1 4 5.5 4h5.2l2.4 2.6h9.4C23.9 6.6 25 7.7 25 9.1v9.4c0 1.4-1.1 2.5-2.5 2.5h-17C4.1 21 3 19.9 3 18.5z";
const closedFront = "M3 11.2c0-1.2 1-2.2 2.2-2.2h17.6c1.2 0 2.2 1 2.2 2.2v7.3c0 1.4-1.1 2.5-2.5 2.5h-17C4.1 21 3 19.9 3 18.5z";
const openFront = "M6.2 12.5c.3-1 1.3-1.7 2.4-1.7h15c1.3 0 2.2 1.2 1.9 2.4l-1.6 6c-.3 1.1-1.3 1.8-2.4 1.8h-17c-1 0-1.7-1-1.4-1.9z";

const listShapes = {
  new: [
    ["back", "path", { d: "M8 2.5h11A2.5 2.5 0 0 1 21.5 5v8a2.5 2.5 0 0 1-2.5 2.5H8z" }],
    ["front", "path", { d: "M5 6h11a2.5 2.5 0 0 1 2.5 2.5v7A2.5 2.5 0 0 1 16 18H9.5L6 21.2V18H5a2.5 2.5 0 0 1-2.5-2.5v-7A2.5 2.5 0 0 1 5 6z" }],
    ["line", "path", { d: "M10.5 9v6M7.5 12h6" }],
  ],
  search: [
    ["back", "circle", { cx: "12.5", cy: "8.8", r: "6.8" }],
    ["front", "circle", { cx: "10", cy: "10.8", r: "6.8" }],
    ["line", "path", { d: "M15.2 16l5 5" }],
  ],
  scheduled: [
    ["back", "circle", { cx: "14", cy: "9.8", r: "8" }],
    ["front", "circle", { cx: "11", cy: "12.8", r: "8.3" }],
    ["line", "path", { d: "M11 8.3v4.7l3 1.9" }],
  ],
  archived: [
    ["back", "path", { d: "M4.5 3h15A1.5 1.5 0 0 1 21 4.5V12H3V4.5A1.5 1.5 0 0 1 4.5 3z" }],
    ["front", "path", { d: "M2.5 8.5h19v9.7a2.3 2.3 0 0 1-2.3 2.3H4.8a2.3 2.3 0 0 1-2.3-2.3z" }],
    ["line", "path", { d: "M9.5 13h5" }],
  ],
  workflows: [
    ["line", "path", { d: "M10 12h3M15 6h-.5A1.5 1.5 0 0 0 13 7.5v9a1.5 1.5 0 0 0 1.5 1.5h.5" }],
    ["back", "rect", { x: "4", y: "5.5", width: "8", height: "10", rx: "2.2" }],
    ["front", "rect", { x: "1.5", y: "7.5", width: "8.5", height: "9", rx: "2.2" }],
    ["front", "rect", { x: "15", y: "2.5", width: "7.5", height: "7", rx: "2" }],
    ["front", "rect", { x: "15", y: "14.5", width: "7.5", height: "7", rx: "2" }],
  ],
};

function svgNode(name, attributes) {
  const node = document.createElementNS(svgNamespace, name);
  for (const [key, value] of Object.entries(attributes)) node.setAttribute(key, value);
  return node;
}

function ensureFolderGradients() {
  if (document.getElementById("folder-icon-gradients")) return;
  const svg = svgNode("svg", { id: "folder-icon-gradients", class: "folder-icon-definitions", "aria-hidden": "true" });
  const defs = svgNode("defs", {});
  for (const [kind, top, bottom] of [["idle", ".34", ".08"], ["running", ".5", ".12"]]) {
    const gradient = svgNode("linearGradient", { id: `folder-icon-${kind}`, class: `folder-gradient-${kind}`, x1: "0", y1: "0", x2: "0", y2: "1" });
    gradient.append(svgNode("stop", { offset: "0", "stop-opacity": top }), svgNode("stop", { offset: "1", "stop-opacity": bottom }));
    defs.append(gradient);
  }
  svg.append(defs);
  document.body.append(svg);
}

export function createFolderIcon(open = false) {
  ensureFolderGradients();
  const icon = svgNode("svg", { viewBox: "0 0 28 26", class: "folder-icon", "aria-hidden": "true" });
  icon.append(svgNode("path", { class: "folder-icon-back", d: back }), svgNode("path", { class: "folder-icon-front" }));
  setFolderIconOpen(icon, open);
  return icon;
}

export function createListIcon(kind) {
  ensureFolderGradients();
  const icon = svgNode("svg", { viewBox: "0 0 24 24", class: "folder-icon chat-list-action-icon", "aria-hidden": "true" });
  for (const [layer, element, attributes] of listShapes[kind]) {
    icon.append(svgNode(element, { ...attributes, class: "folder-icon-" + layer }));
  }
  return icon;
}

export function setFolderIconOpen(icon, open) {
  const value = String(open);
  if (icon.dataset.open === value) return;
  icon.dataset.open = value;
  icon.lastElementChild.setAttribute("d", open ? openFront : closedFront);
}
