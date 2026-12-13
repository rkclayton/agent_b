const tags = new Set([
  "section", "article", "div", "header", "footer", "figure", "figcaption",
  "h2", "h3", "h4", "p", "ul", "ol", "li", "strong", "em", "span", "br",
]);
const layouts = new Set(["stack", "row", "columns"]);
const spaces = new Set(["compact", "normal", "wide"]);
const spans = new Set(["2", "3", "4"]);
const statuses = {
  checked: "Checked against source",
  partial: "Partial source",
  user: "User figures",
  illustrative: "Illustrative figures",
  interpretation: "Agent interpretation",
  missing: "Missing or unverified",
};

const make = (document, tag, text, css) => {
  const element = document.createElement(tag);
  if (text) element.textContent = text;
  if (css) element.className = css;
  return element;
};

export function hasVisualizationComposition(data) {
  return data.composition?.version === 1 && Array.isArray(data.composition.layout) &&
    typeof data.composition.slots === "object" && data.composition.slots !== null;
}

export function visualizationCompositionContent(document, data, renderView) {
  const { composition } = data;
  const content = make(document, "section", "", "visualization-composition");
  content.append(make(document, "div", "Agent layout and commentary", "visualization-composition-label"));
  const frame = make(document, "div", "", "visualization-composition-layout");
  function resize(node, element) {
    if (layouts.has(node.layout)) element.dataset.visualLayout = node.layout;
    if (spaces.has(node.space)) element.dataset.visualSpace = node.space;
    if (spans.has(node.span)) element.dataset.visualSpan = node.span;
    return element;
  }
  function renderSlot(kind, ref) {
    const slot = Object.hasOwn(composition.slots, ref) && composition.slots[ref];
    if (!slot || slot.kind !== kind) return make(document, "span", "Slot unavailable", "visualization-composition-warning");
    const inline = kind === "value" || kind === "source" || kind === "caption";
    const element = make(document, inline ? "span" : "div", "", "visualization-composition-slot");
    if (kind === "value" && slot.value) {
      const value = slot.value.kind === "boolean" ? slot.value.text === "true" ? "Yes" : "No" : slot.value.text;
      element.append(make(document, "strong", value + (slot.unit ? " " + slot.unit : ""), "visualization-composition-value"));
      if (slot.proposed) {
        element.append(make(document, "span", "Agent proposal " + slot.proposed.text, "visualization-composition-warning"));
      }
    } else if (kind === "caption" && slot.text) {
      element.append(make(document, "span", slot.text));
    } else if (kind === "source") {
      const id = slot.inputs?.[0];
      const source = id && Object.hasOwn(composition.snapshots || {}, id) && composition.snapshots[id];
      if (source) element.append(make(document, "span", source.label || source.result_id));
    } else if (slot.view && ["chart", "table", "timeline"].includes(kind)) {
      if (slot.view.title) element.append(make(document, "strong", slot.view.title));
      element.append(renderView(slot.view));
    }
    const status = Object.hasOwn(statuses, slot.status) ? statuses[slot.status] : statuses.missing;
    element.append(make(document, "span", status, slot.status === "missing" || slot.status === "partial"
      ? "visualization-composition-warning" : "visualization-composition-label"));
    return element;
  }
  let remaining = 96;
  function append(parent, nodes, depth) {
    if (!Array.isArray(nodes) || depth > 10) return;
    for (const node of nodes) {
      if (--remaining < 0) return;
      if (typeof node?.text === "string") {
        parent.append(document.createTextNode(node.text));
        continue;
      }
      if (typeof node?.tag !== "string") continue;
      if (node.tag.startsWith("ab-") && typeof node.ref === "string") {
        parent.append(resize(node, renderSlot(node.tag.slice(3), node.ref)));
      } else if (tags.has(node.tag)) {
        const element = resize(node, make(document, node.tag));
        append(element, node.children, depth + 1);
        parent.append(element);
      }
    }
  }
  append(frame, composition.layout, 0);
  content.append(frame);
  return content;
}

export function visualizationCompositionSources(document, composition) {
  const details = make(document, "details", "", "visualization-composition-sources");
  details.append(make(document, "summary", "Source inputs"));
  const sources = make(document, "dl");
  for (const source of Object.values(composition.snapshots || {})) {
    sources.append(make(document, "dt", source.label || source.result_id));
    sources.append(make(document, "dd", source.result_id + " · " + (source.complete ? "Complete" : "Partial")));
    sources.append(make(document, "dd", "SHA-256 " + source.sha256));
    if (source.input_id) sources.append(make(document, "dd", "Calculated from " + source.input_id));
    if (source.calculation) {
      const calculation = make(document, "dd");
      const plan = source.calculation_json || JSON.stringify(source.calculation, null, 2);
      calculation.append(make(document, "pre", plan), make(document, "pre", JSON.stringify(source.coverage, null, 2)));
      sources.append(calculation);
    }
  }
  for (const [name, slot] of Object.entries(composition.slots)) {
    if (!slot.field && !slot.mappings && !slot.hint) continue;
    sources.append(make(document, "dt", name));
    const mapping = slot.mappings || { field: slot.field, rows: slot.rows_path, row: slot.row, observed: slot.observed_rows, unit: slot.unit_field, type: slot.type };
    const row = make(document, "dd");
    row.append(make(document, "pre", JSON.stringify(mapping, null, 2)));
    if (slot.hint) row.append(make(document, "p", slot.hint));
    sources.append(row);
  }
  details.append(sources);
  return details;
}

export function visualizationCompositionViews(composition) {
  const views = new Map();
  const visit = nodes => {
    for (const node of nodes) {
      if (node.ref && Object.hasOwn(composition.slots, node.ref)) {
        const view = composition.slots[node.ref].view;
        if (view) views.set(node.ref, view);
      }
      if (node.children) visit(node.children);
    }
  };
  visit(composition.layout);
  return views;
}
