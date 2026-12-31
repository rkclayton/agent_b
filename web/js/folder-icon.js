const svgNamespace = "http://www.w3.org/2000/svg";
const back = "M3 6.5C3 5.1 4.1 4 5.5 4h5.2l2.4 2.6h9.4C23.9 6.6 25 7.7 25 9.1v9.4c0 1.4-1.1 2.5-2.5 2.5h-17C4.1 21 3 19.9 3 18.5z";
const closedFront = "M3 11.2c0-1.2 1-2.2 2.2-2.2h17.6c1.2 0 2.2 1 2.2 2.2v7.3c0 1.4-1.1 2.5-2.5 2.5h-17C4.1 21 3 19.9 3 18.5z";
const openFront = "M6.2 12.5c.3-1 1.3-1.7 2.4-1.7h15c1.3 0 2.2 1.2 1.9 2.4l-1.6 6c-.3 1.1-1.3 1.8-2.4 1.8h-17c-1 0-1.7-1-1.4-1.9z";

const listShapes = {
  new: [
    ["front", "path", { d: "M5 3.5h10a2.5 2.5 0 0 1 2.5 2.5v6a2.5 2.5 0 0 1-2.5 2.5H9.5L6 17.5V14.5H5A2.5 2.5 0 0 1 2.5 12V6A2.5 2.5 0 0 1 5 3.5z" }],
    ["line", "path", { d: "M10 6.5v5M7.5 9h5" }],
  ],
  search: [
    ["front", "circle", { cx: "8.5", cy: "8.5", r: "6" }],
    ["line", "path", { d: "M13 13l4 4" }],
  ],
  scheduled: [
    ["front", "circle", { cx: "10", cy: "10", r: "7.5" }],
    ["line", "path", { d: "M10 5.75V10l2.75 1.75" }],
  ],
  archived: [
    ["front", "path", { d: "M3.5 7.5h13v7a2 2 0 0 1-2 2h-9a2 2 0 0 1-2-2z" }],
    ["front", "rect", { x: "2.5", y: "3.5", width: "15", height: "4", rx: "1.2" }],
    ["line", "path", { d: "M8 11h4" }],
  ],
  workflows: [
    ["line", "path", { d: "M8 10h2.5M12.5 5.5H12A1.5 1.5 0 0 0 10.5 7v6a1.5 1.5 0 0 0 1.5 1.5h.5" }],
    ...[[2.5, 7.5], [12.5, 3.5], [12.5, 11.5]].map(([x,y]) => ["front", "rect", { x, y, width:5, height:5, rx:1.5 }]),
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
  const icon = svgNode("svg", { viewBox: "0 0 20 20", class: "folder-icon chat-list-action-icon", "aria-hidden": "true" });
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
