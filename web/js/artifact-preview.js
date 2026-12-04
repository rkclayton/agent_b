import { openArtifactDialog } from "./artifact-dialog.js";

const previewTypes = new Set(["csv", "tsv", "xlsx", "pdf", "json"]);
let observer;
const requests = new WeakMap();

export function canPreviewArtifact(path) {
  return previewTypes.has(path.split(".").at(-1).toLowerCase());
}

async function getPreview(url, signal, parameters = {}) {
  const endpoint = new URL(url, document.baseURI);
  endpoint.searchParams.set("preview", "1");
  for (const [key, value] of Object.entries(parameters)) endpoint.searchParams.set(key, value);
  const response = await fetch(endpoint, { signal });
  if (!response.ok) throw new Error("preview unavailable");
  return response.json();
}

export function attachArtifactPreview(document, root, name, url, expand, repaint) {
  const preview = document.createElement("div");
  preview.className = "chat-artifact-preview";
  preview.dataset.kind = name.split(".").at(-1).toLowerCase();
  preview.setAttribute("aria-live", "polite");
  preview.textContent = "Loading preview…";
  root.append(preview);
  const controller = new AbortController();
  expand.onclick = () => showArtifact(document, expand, name, url);
  const load = async () => {
    try {
      const data = await getPreview(url, controller.signal);
      if (!controller.signal.aborted) preview.replaceChildren(previewContent(document, data, true));
    } catch {
      if (!controller.signal.aborted) preview.textContent = "Preview unavailable";
    }
    if (!controller.signal.aborted) repaint?.();
  };
  const view = document.defaultView;
  requests.set(preview, load);
  view.requestAnimationFrame(() => {
    if (!preview.isConnected || controller.signal.aborted) return;
    observer ||= new view.IntersectionObserver(entries => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        observer.unobserve(entry.target);
        void requests.get(entry.target)?.();
      }
    }, { rootMargin: "80px" });
    observer.observe(preview);
  });
  return () => {
    observer?.unobserve(preview);
    requests.delete(preview);
    controller.abort();
  };
}

function previewContent(document, data, compact = false) {
  if (data.kind === "sheet") {
    const scroll = document.createElement("div"), table = document.createElement("table");
    scroll.className = "artifact-sheet-scroll";
    scroll.tabIndex = 0;
    const head = document.createElement("thead"), body = document.createElement("tbody");
    const width = Math.max(data.headers.length, ...data.rows.map(row => row.length));
    const cells = (items, tag) => {
      const row = document.createElement("tr");
      for (let column = 0; column < width; column++) {
        const cell = document.createElement(tag);
        if (tag === "th") cell.scope = "col";
        cell.textContent = items[column] || (tag === "th" ? `Column ${(data.column || 0) + column + 1}` : "");
        row.append(cell);
      }
      return row;
    };
    if (width) head.append(cells(data.headers, "th"));
    for (const row of compact ? data.rows.slice(0, 4) : data.rows) body.append(cells(row, "td"));
    table.append(head, body);
    scroll.append(table);
    if (!width) scroll.textContent = "Empty sheet";
    if (!compact && data.truncated) {
      const notice = document.createElement("p");
      notice.textContent = "Preview shortened. Download for the complete file.";
      scroll.append(notice);
    }
    return scroll;
  }
  if (data.kind === "pdf" && typeof data.image === "string") {
    const figure = document.createElement("figure"), image = document.createElement("img"), label = document.createElement("figcaption");
    figure.className = "artifact-pdf-page";
    image.src = `data:image/png;base64,${data.image}`;
    image.alt = `Page ${data.page} of ${data.pages}`;
    label.textContent = image.alt;
    figure.append(image, label);
    return figure;
  }
  if (data.kind === "json") return jsonNode(document, "", data.value, !compact);
  if (data.kind === "json-summary") return document.createTextNode("JSON document");
  throw new Error("preview unavailable");
}

function jsonNode(document, name, value, expanded = false) {
  const prefix = name ? `${name}: ` : "";
  if (value === null || typeof value !== "object") {
    const leaf = document.createElement("div");
    leaf.textContent = prefix + JSON.stringify(value);
    return leaf;
  }
  const tree = document.createElement("details"), summary = document.createElement("summary");
  const array = Array.isArray(value), keys = array ? null : Object.keys(value);
  const length = array ? value.length : keys.length;
  summary.textContent = `${prefix}${array ? "Array" : "Object"} (${length})`;
  tree.append(summary);
  const branch = document.createElement("div");
  branch.className = "artifact-json-branch";
  const more = document.createElement("button");
  more.type = "button";
  more.textContent = "More";
  let position = 0;
  const add = () => {
    const end = Math.min(length, position + 80);
    for (; position < end; position++) {
      const key = array ? String(position) : keys[position];
      branch.append(jsonNode(document, key, value[key]));
    }
    more.hidden = position >= length;
  };
  more.onclick = add;
  tree.append(branch, more);
  more.hidden = true;
  tree.addEventListener("toggle", () => { if (tree.open && position === 0) add(); });
  tree.open = expanded;
  return tree;
}

function showArtifact(document, trigger, name, url) {
  const view = openArtifactDialog(document, trigger, name);
  const download = document.createElement("a");
  download.href = url;
  download.download = name;
  download.textContent = "Download";
  view.actions.append(download);
  let request = 0, state = { expanded: 1, offset: 0, column: 0, sheet: 0, page: 1 };
  const button = (label, action, enabled) => {
    const control = document.createElement("button");
    control.type = "button";
    control.textContent = label;
    control.disabled = !enabled;
    control.onclick = action;
    return control;
  };
  const load = async () => {
    const serial = ++request;
    view.body.textContent = "Loading preview…";
    try {
      const data = await getPreview(url, view.signal, state);
      if (serial !== request || view.signal.aborted) return;
      const controls = [download];
      if (data.sheets?.length > 1) {
        const select = document.createElement("select");
        select.setAttribute("aria-label", "Worksheet");
        data.sheets.forEach((title, index) => {
          const option = document.createElement("option");
          option.value = index;
          option.textContent = title;
          select.append(option);
        });
        select.value = state.sheet;
        select.onchange = () => { state = { ...state, sheet: Number(select.value), offset: 0, column: 0 }; void load(); };
        controls.push(select);
      }
      if (data.kind === "sheet" && (state.offset || data.next)) {
        controls.push(button("Previous rows", () => { state.offset = Math.max(0, state.offset - 80); void load(); }, state.offset > 0),
          button("Next rows", () => { state.offset = data.next; void load(); }, data.next > 0));
      }
      if (data.kind === "pdf" && data.pages > 1) {
        controls.push(button("Previous page", () => { state.page--; void load(); }, state.page > 1),
          button("Next page", () => { state.page++; void load(); }, state.page < data.pages));
      }
      if (data.kind === "sheet" && (state.column || data.next_column)) {
        controls.push(button("Previous columns", () => { state.column = Math.max(0, state.column - 80); void load(); }, state.column > 0),
          button("Next columns", () => { state.column = data.next_column; void load(); }, data.next_column > 0));
      }
      view.actions.replaceChildren(...controls);
      view.body.replaceChildren(previewContent(document, { ...data, column: state.column }));
    } catch {
      if (serial === request && !view.signal.aborted) view.body.textContent = "Preview unavailable";
    }
  };
  void load();
}
