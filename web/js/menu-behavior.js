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
  const open = () => {
    for (const other of menus) if (other !== entry) close(other);
    menu.hidden = false;
    if (align && !entry.stopPositioning) {
      const view = root.defaultView, viewport = view.visualViewport;
      const place = () => placePopup(menu, anchor, align);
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
  return { open, close: () => close(entry), toggle: () => menu.hidden ? open() : close(entry) };
}

let activeQuestion = null;

function questionBox({ message, anchor, className = "", input = null, confirmLabel = "Confirm", cancelLabel = "Cancel", danger = false }) {
  activeQuestion?.cancel();
  const box = document.createElement("div");
  box.className = `confirm-popover ${className}`.trim();
  box.setAttribute("role", "dialog"); box.setAttribute("aria-modal", "false"); box.setAttribute("aria-label", input ? input.label : "Confirm");
  const words = document.createElement("p"); words.textContent = message; box.append(words);
  let field = null;
  if (input) { field = document.createElement("input"); field.value = input.value || ""; field.setAttribute("aria-label", input.label); box.append(field); }
  const actions = document.createElement("div"); actions.className = "confirm-actions";
  const cancel = document.createElement("button"); cancel.type = "button"; cancel.textContent = cancelLabel;
  const proceed = document.createElement("button"); proceed.type = "button"; proceed.textContent = confirmLabel; if (danger) proceed.className = "confirm alarm";
  actions.append(cancel, proceed); box.append(actions);
  box.hidden = true;
  document.body.append(box);
  return { box, field, cancel, proceed };
}

function ask(options) {
  return new Promise((resolve) => {
    const view = questionBox(options); let settled = false;
    const anchor = options.anchor || document.activeElement;
    const finish = (value) => { if (settled) return; settled = true; activeQuestion = null; controller.close(); view.box.remove(); resolve(value); };
    const controller = registerMenu(view.box, { anchor, align: "start", escapeFocus: () => anchor, onClose: () => finish(options.input ? null : false) });
    activeQuestion = { cancel: () => finish(options.input ? null : false) };
    view.cancel.onclick = () => finish(options.input ? null : false);
    view.proceed.onclick = () => finish(options.input ? view.field.value.trim() || null : true);
    view.field?.addEventListener("keydown", (event) => { if (event.key === "Enter") { event.preventDefault(); view.proceed.click(); } });
    controller.open(); (view.field || view.cancel).focus(); if (view.field) view.field.select();
  });
}

export const requestConfirmation = (message, options = {}) => ask({ ...options, message });
export const requestText = (label, value = "", options = {}) => ask({ ...options, message: label, input: { label, value }, confirmLabel: options.confirmLabel || "Save" });
