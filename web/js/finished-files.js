import { createFolderIcon } from "./folder-icon.js";

const endpoint = "/api/exchange-files/finished";
const date = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", year: "numeric" });
const bytes = n => n < 1024 ? n + " B" : n < 1048576 ? Math.ceil(n / 1024) + " KB" : (n / 1048576).toFixed(1) + " MB";
function el(tag, cls, text) {
  const node = document.createElement(tag);
  node.className = cls;
  if (text != null) node.textContent = text;
  return node;
}

export function createFinishedFiles(api, list, narrow) {
  const page = el("main", "finished-page");
  page.hidden = true;
  const head = el("header", "finished-head");
  const title = el("h1", "finished-title");
  title.tabIndex = -1;
  const total = el("span", "finished-number");
  const explorer = el("button", "finished-explorer", "Open in Explorer");
  const error = el("div", "finished-error");
  error.setAttribute("role", "alert");
  head.append(title, total, explorer);
  page.append(head, error);
  document.body.append(page);
  let current, revision, observer, timer, request = 0, counts = {}, countRequest = 0;
  const closed = new Set();
  const update = button => {
    const key = button.parentElement.dataset.folder;
    const n = counts[key] || 0;
    button.hidden = !n;
    button.lastChild.textContent = String(n);
    if (current?.key === key) button.setAttribute("aria-current", "page");
    else button.removeAttribute("aria-current");
  };
  const paint = () => list.querySelectorAll(".finished-link").forEach(update);
  async function loadCounts(reconcile = false) {
    const seq = ++countRequest;
    try {
      const data = await api(endpoint + (reconcile ? "?counts&focus" : "?counts"), undefined, "GET");
      if (seq !== countRequest) return;
      if (current && revision) data[current.key] = counts[current.key];
      counts = data;
      paint();
    } catch (e) { if (current) error.textContent = e.message; else console.warn("Files count unavailable", e.status); }
  }
  async function action(body) {
    error.textContent = "";
    try { await api(endpoint, body); }
    catch (e) { error.textContent = e.message; }
  }
  explorer.onclick = () => action({ action: "folder", folder: current.key });

  function row(file) {
    const line = el("div", "finished-row");
    const open = el("button", "finished-open");
    open.title = file.open ? file.name : "Show in folder";
    const ext = file.name.includes(".") ? file.name.split(".").pop().toUpperCase() : "";
    const icon = el("span", "finished-icon", file.open && ext === "HTML" ? "PAGE" : ext.slice(0, 5));
    icon.setAttribute("aria-hidden", "true");
    if (["PNG","JPG","JPEG","GIF","WEBP"].includes(ext)) {
      const img = el("img", "finished-preview");
      img.alt = "";
      img.loading = "lazy";
      img.onerror = () => { icon.textContent = ext; };
      icon.replaceChildren(img);
      img.src = endpoint + "?thumb=" + encodeURIComponent(file.id);
    }
    const name = el("span", "finished-name", file.name);
    const when = el("time", "finished-time", date.format(new Date(file.modified)));
    when.dateTime = file.modified;
    open.append(icon, name, el("span", "finished-size", bytes(file.bytes)), when);
    if (!file.open) open.setAttribute("aria-label", "Show in folder — " + file.name + ", " + bytes(file.bytes) + ", " + when.textContent);
    open.onclick = () => action({ action: "open", id: file.id });
    const show = el("button", "finished-show");
    show.title = "Show in folder";
    show.setAttribute("aria-label", "Show in folder — " + file.name);
    show.append(createFolderIcon(true));
    show.onclick = () => action({ action: "show", id: file.id });
    line.append(open, show);
    return line;
  }

  function draw(result) {
    observer?.disconnect();
    total.textContent = result.total + (result.total === 1 ? " file" : " files");
    counts[current.key] = result.total;
    explorer.disabled = !result.total;
    paint();
    const groups = new Map();
    for (const file of result.items) {
      if (!groups.has(file.chat)) groups.set(file.chat, []);
      groups.get(file.chat).push(file);
    }
    const fragment = document.createDocumentFragment();
    observer = new globalThis.IntersectionObserver(entries => {
      for (const entry of entries) if (entry.isIntersecting) entry.target.more();
    }, {root: page, rootMargin: "400px"});
    for (const [chat, files] of groups) {
      const group = el("details", "finished-group");
      group.open = !closed.has(chat);
      const heading = el("summary", "finished-heading");
      heading.append(el("span", "finished-label", files[0].label || "Chat"));
      if (files[0].archived) heading.append(el("span", "finished-archived", "archived"));
      heading.append(el("span", "finished-number", files.length));
      group.append(heading);
      group.ontoggle = () => { if (group.isConnected) group.open ? closed.delete(chat) : closed.add(chat); };
      let index = 0;
      const more = el("button", "finished-more", "More files");
      group.append(more);
      more.more = more.onclick = () => {
        observer.unobserve(more);
        const end = Math.min(files.length, index + 50);
        for (; index < end; index++) more.before(row(files[index]));
        if (index === files.length) more.remove();
        else observer.observe(more);
      };
      if (fragment.childElementCount < 4 && group.open) more.more();
      else observer.observe(more);
      fragment.append(group);
    }
    for (const key of closed) if (!groups.has(key)) closed.delete(key);
    const scroll = page.scrollTop;
    page.replaceChildren(head, error, fragment);
    page.scrollTop = scroll;
  }

  async function refresh(force = true) {
    if (!current) return;
    clearTimeout(timer);
    const seq = ++request;
    const params = new URLSearchParams({ folder: current.key });
    if (!force && revision) params.set("revision", revision);
    try {
      const data = await api(endpoint + "?" + params, undefined, "GET");
      if (seq !== request) return;
      if (force || revision !== data.revision) {
        revision = data.revision;
        error.textContent = "";
        draw(data);
      }
    } catch (e) {
      if (seq === request) { error.textContent = e.message; revision = ""; }
    } finally {
      if (seq === request) timer = setTimeout(() => refresh(false), 2500);
    }
  }
  function close(restore = false) {
    if (!current) return;
    const active = list.querySelector(".finished-link[aria-current]");
    current = null;
    request++;
    clearTimeout(timer);
    observer?.disconnect();
    observer = null;
    closed.clear();
    page.hidden = true;
    page.replaceChildren(head, error);
    document.body.classList.remove("showing-files");
    narrow(false);
    paint();
    if (restore) (active && !active.hidden ? active : document.getElementById("chat-task"))?.focus();
  }
  document.addEventListener("keydown", e => {
    if (current && e.key === "Escape" && !e.defaultPrevented && !document.querySelector("dialog[open]")) {
      e.preventDefault();
      close(true);
    }
  });
  window.addEventListener("focus", () => { if (current) void refresh(); else void loadCounts(true); });
  setTimeout(loadCounts, 0);
  return {
    close,
    changed: () => { void loadCounts(); void refresh(); },
    attach: (details, item) => {
      const button = el("button", "finished-link", "Files");
      button.append(el("span", "finished-number"));
      details.firstElementChild.after(button);
      update(button);
      button.onclick = () => {
        close();
        current = {key: item.key, label: item.label || item.name};
        title.textContent = current.label;
        total.textContent = "";
        error.textContent = "";
        revision = "";
        narrow(true);
        document.body.classList.add("showing-files");
        page.hidden = false;
        title.focus();
        paint();
        void refresh();
      };
    }
  };
}
