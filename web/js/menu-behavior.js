const menus = new Set();
const roots = new WeakSet();

// Keep the popup inside its owning control's DOM while escaping scroll clips.
function placePopup(menu, anchor, align) {
  const view = menu.ownerDocument.defaultView;
  const viewport = view.visualViewport;
  const gutter = 8, gap = 4;
  const left = (viewport?.offsetLeft || 0) + gutter;
  const viewTop = (viewport?.offsetTop || 0) + gutter;
  const right = left + (viewport?.width || view.innerWidth) - 2 * gutter;
  const bottom = viewTop + (viewport?.height || view.innerHeight) - 2 * gutter;
  // Keep the page Save button reachable while editing a long list.
  const header = menu.classList?.contains("agent-capability-menu") && anchor?.closest?.(".settings-pattern-page")?.querySelector(".settings-pattern-header");
  const top = header ? Math.max(viewTop, Math.min(bottom - 88, header.getBoundingClientRect().bottom + gap)) : viewTop;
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
      const top = [...menus].filter(live).at(-1);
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

export function closeMenus() {
  for (const entry of menus) close(entry);
}
