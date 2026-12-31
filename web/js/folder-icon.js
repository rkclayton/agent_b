const svgNamespace = "http://www.w3.org/2000/svg";
const back = "M3 6.5C3 5.1 4.1 4 5.5 4h5.2l2.4 2.6h9.4C23.9 6.6 25 7.7 25 9.1v9.4c0 1.4-1.1 2.5-2.5 2.5h-17C4.1 21 3 19.9 3 18.5z";
const closedFront = "M3 11.2c0-1.2 1-2.2 2.2-2.2h17.6c1.2 0 2.2 1 2.2 2.2v7.3c0 1.4-1.1 2.5-2.5 2.5h-17C4.1 21 3 19.9 3 18.5z";
const openFront = "M6.2 12.5c.3-1 1.3-1.7 2.4-1.7h15c1.3 0 2.2 1.2 1.9 2.4l-1.6 6c-.3 1.1-1.3 1.8-2.4 1.8h-17c-1 0-1.7-1-1.4-1.9z";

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

export function setFolderIconOpen(icon, open) {
  const value = String(open);
  if (icon.dataset.open === value) return;
  icon.dataset.open = value;
  icon.lastElementChild.setAttribute("d", open ? openFront : closedFront);
}
