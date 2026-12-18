const menus = new Set();
const roots = new WeakSet();

// Keep the popup inside its owning control's DOM while escaping scroll clips.
function placePopup(menu, anchor, align) {
  const view = menu.ownerDocument.defaultView;
  const viewport = view.visualViewport;
  const gutter = 8, gap = 4;
  const left = (viewport?.offsetLeft || 0) + gutter;
  const top = (viewport?.offsetTop || 0) + gutter;
  const right = left + (viewport?.width || view.innerWidth) - 2 * gutter;
  const bottom = top + (viewport?.height || view.innerHeight) - 2 * gutter;
  const rect = anchor?.getBoundingClientRect() || { left, right: left, top, bottom: top };
  menu.style.maxWidth = `${Math.max(0, right - left)}px`;
  menu.style.maxHeight = `${Math.max(0, bottom - top)}px`;
  const width = menu.offsetWidth, height = menu.offsetHeight;
  const x = align === "end" ? rect.right - width : rect.left;
  const below = bottom - rect.bottom - gap, above = rect.top - top - gap;
  const y = height > below && above > below ? rect.top - gap - height : rect.bottom + gap;
  menu.style.left = `${Math.max(left, Math.min(x, right - width))}px`;
  menu.style.top = `${Math.max(top, Math.min(y, bottom - height))}px`;
}

const live = (entry) => entry.menu.isConnected !== false && !entry.menu.hidden;
const close = (entry) => {
  if (!live(entry)) return;
  entry.stopPositioning?.();
  entry.menu.hidden = true;
  entry.onClose?.();
};

function install(root) {
  if (roots.has(root)) return;
  roots.add(root);
  root.addEventListener("pointerdown", (event) => {
    for (const entry of menus) {
      if (!live(entry)) continue;
      if (!entry.menu.contains(event.target) && !entry.anchor?.contains(event.target)) close(entry);
    }
  }, true);
  root.addEventListener("click", (event) => {
    for (const entry of menus) if (live(entry) && entry.menu.contains(event.target) && event.target.closest?.("button, a") && !event.target.closest?.("[data-menu-reveal]")) close(entry);
  });
  root.addEventListener("keydown", (event) => {
    // item 36g (34b check 2): the arrow keys move through the open menu's choices
    if (["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) {
      if (event.defaultPrevented) return;
      const top = [...menus].filter(live).filter((entry) => !entry.menu.classList.contains("confirm-popover")).at(-1);
      if (!top || !(top.menu.contains(event.target) || top.anchor?.contains(event.target))) return;
      const choices = [...top.menu.querySelectorAll("button:not(:disabled), a[href], [role=menuitem]:not([aria-disabled=true])")].filter((node) => node.offsetParent !== null || node.getClientRects().length);
      if (!choices.length) return;
      const at = choices.indexOf(event.target.ownerDocument.activeElement);
      const next = event.key === "Home" ? 0 : event.key === "End" ? choices.length - 1
        : event.key === "ArrowDown" ? (at + 1) % choices.length : (at <= 0 ? choices.length - 1 : at - 1);
      choices[next].focus({ preventScroll: true });
      event.preventDefault();
      return;
    }
    if (event.key !== "Escape") return;
    const open = [...menus].filter(live);
    if (!open.length) return;
    const top = open.at(-1);
    open.forEach(close);
    top.escapeFocus?.()?.focus({ preventScroll: true });
    event.preventDefault();
    event.stopImmediatePropagation?.();
  });
  root.defaultView?.addEventListener("blur", () => {
    for (const entry of menus) close(entry);
  });
}

export function registerMenu(menu, { anchor = null, align = null, onClose = null, escapeFocus = null, root = document } = {}) {
  for (const old of menus) if (old.menu.isConnected === false) menus.delete(old);
  const entry = { menu, anchor, onClose, escapeFocus };
  menus.add(entry);
  install(root);
  const place = () => { if (align && live(entry)) placePopup(menu, anchor, align); };
  const open = () => {
    for (const other of menus) if (other !== entry) close(other);
    menu.hidden = false;
    if (align && !entry.stopPositioning) {
      const view = root.defaultView, viewport = view.visualViewport;
      menu.setAttribute("popover", "manual");
      Object.assign(menu.style, { position: "fixed", inset: "auto", margin: "0", overflow: "auto" });
      menu.showPopover();
      place();
      root.addEventListener("scroll", place, true);
      view.addEventListener("resize", place);
      viewport?.addEventListener("scroll", place);
      viewport?.addEventListener("resize", place);
      entry.stopPositioning = () => {
        root.removeEventListener("scroll", place, true);
        view.removeEventListener("resize", place);
        viewport?.removeEventListener("scroll", place);
        viewport?.removeEventListener("resize", place);
        menu.hidePopover();
        entry.stopPositioning = null;
      };
    }
  };
  if (!menu.hidden) open();
  return { open, reposition: place, close: () => close(entry), toggle: () => menu.hidden ? open() : close(entry) };
}

let activeQuestion = null;

// Item 36g (34b check 6): one popup style. A confirmation or an input dialog is
// centred in the window over a backdrop: a heading, the supporting line under it,
// then the action row. Menus stay anchored beside their trigger.
function dialogFrame({ title = "", className = "", label = "" }) {
  const backdrop = document.createElement("div");
  backdrop.className = "confirm-backdrop";
  const box = document.createElement("div");
  box.className = `confirm-popover confirm-dialog ${className}`.trim();
  box.setAttribute("role", "dialog"); box.setAttribute("aria-modal", "true"); box.setAttribute("aria-label", title || label || "Confirm");
  if (title) { const heading = document.createElement("h2"); heading.className = "confirm-title"; heading.textContent = title; box.append(heading); }
  // focus stays inside the dialog
  box.addEventListener("keydown", (event) => {
    if (event.key !== "Tab") return;
    const stops = [...box.querySelectorAll("button:not(:disabled), input, a[href], [tabindex]:not([tabindex='-1'])")];
    if (!stops.length) return;
    const first = stops[0], last = stops.at(-1);
    if (event.shiftKey && document.activeElement === first) { last.focus(); event.preventDefault(); }
    else if (!event.shiftKey && document.activeElement === last) { first.focus(); event.preventDefault(); }
  });
  return { backdrop, box };
}

function questionBox({ message, title = "", className = "", input = null, confirmLabel = "Confirm", cancelLabel = "Cancel", danger = false }) {
  activeQuestion?.cancel();
  const { backdrop, box } = dialogFrame({ title, className, label: input ? input.label : "" });
  if (message) { const words = document.createElement("p"); words.textContent = message; box.append(words); }
  let field = null;
  if (input) { field = document.createElement("input"); field.value = input.value || ""; field.setAttribute("aria-label", input.label); box.append(field); }
  const actions = document.createElement("div"); actions.className = "confirm-actions";
  const cancel = document.createElement("button"); cancel.type = "button"; cancel.textContent = cancelLabel;
  const proceed = document.createElement("button"); proceed.type = "button"; proceed.textContent = confirmLabel; if (danger) proceed.className = "confirm alarm";
  actions.append(cancel, proceed); box.append(actions);
  box.hidden = true;
  document.body.append(backdrop, box);
  return { backdrop, box, field, cancel, proceed };
}

function ask(options) {
  return new Promise((resolve) => {
    const view = questionBox(options); let settled = false;
    const anchor = options.anchor || document.activeElement;
    const finish = (value) => { if (settled) return; settled = true; activeQuestion = null; controller.close(); view.box.remove(); view.backdrop.remove(); resolve(value); if (anchor?.isConnected) anchor.focus({ preventScroll: true }); };
    let shared = null;
    if (options.extraChoice) {
      if (options.checkLabel) {
        const label = document.createElement("label");
        shared = document.createElement("input"); shared.type = "checkbox";
        label.append(shared, document.createTextNode(options.checkLabel));
        view.box.insertBefore(label, view.cancel.parentElement);
      }
      const keep = document.createElement("button"); keep.type = "button"; keep.textContent = options.extraChoice;
      keep.onclick = () => finish({ removeData: false, shared: false });
      view.proceed.before(keep);
    }
    const dismissed = Object.hasOwn(options, "dismissResult") ? options.dismissResult : options.input ? null : false;
    const controller = registerMenu(view.box, { anchor: null, escapeFocus: () => anchor, onClose: () => finish(dismissed) });
    activeQuestion = { cancel: () => finish(dismissed) };
    view.cancel.onclick = () => finish(options.input ? null : false);
    view.proceed.onclick = () => finish(options.extraChoice ? { removeData: true, shared: !!shared?.checked } : options.input ? view.field.value.trim() || null : true);
    view.field?.addEventListener("keydown", (event) => { if (event.key === "Enter") { event.preventDefault(); view.proceed.click(); } });
    controller.open(); (view.field || view.cancel).focus(); if (view.field) view.field.select();
  });
}

export const requestConfirmation = (message, options = {}) => ask({ ...options, message });
export const requestText = (label, value = "", options = {}) => ask({ ...options, message: label, input: { label, value }, confirmLabel: options.confirmLabel || "Save" });

// showDialog is an information dialog in the same frame: a heading, its body and Close.
export function showDialog({ title, body, className = "" }) {
  activeQuestion?.cancel();
  const anchor = document.activeElement;
  const { backdrop, box } = dialogFrame({ title, className });
  const actions = document.createElement("div"); actions.className = "confirm-actions";
  const done = document.createElement("button"); done.type = "button"; done.textContent = "Close";
  actions.append(done); box.append(body, actions); box.hidden = true;
  document.body.append(backdrop, box);
  let closed = false;
  const finish = () => { if (closed) return; closed = true; activeQuestion = null; controller.close(); box.remove(); backdrop.remove(); if (anchor?.isConnected) anchor.focus({ preventScroll: true }); };
  const controller = registerMenu(box, { escapeFocus: () => anchor, onClose: finish });
  activeQuestion = { cancel: finish };
  done.onclick = finish;
  controller.open(); done.focus();
  return finish;
}
