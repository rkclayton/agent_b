import { api, reduce, store } from "./bus.js";
import { folderKey } from "./folder-path.js";
import { registerMenu } from "./menu-behavior.js";

export const listRegisteredFolders = async () => {
  const values = await api("/api/repositories", undefined, "GET");
  return Array.isArray(values) ? values : [];
};
const element = (tag, text) => {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  if (tag === "button") node.type = "button";
  return node;
};
const folderName = path => path?.split(/[\\/]/).filter(Boolean).at(-1) || "this chat's own";

function folderIcon() {
  const namespace = "http://www.w3.org/2000/svg";
  const icon = document.createElementNS(namespace, "svg");
  icon.setAttribute("viewBox", "0 0 24 24");
  icon.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(namespace, "path");
  path.setAttribute("d", "M3.5 6.5h6l2 2h9v10h-17z");
  icon.append(path);
  return icon;
}

export function mountFolderChoices(composer) {
  const choices = composer.querySelector(".chat-folder-choices"), fixedFolder = element("span"), folder = element("button");
  const status = element("span"), menu = element("div");
  let current, mountedKey, changeKey, controller, active, pending, changeSerial = 0, selectionSerial = 0, draftPath = "";
  choices.className = "chat-folder-choices";
  status.className = "chat-folder-status";
  status.setAttribute("role", "status");
  menu.className = "shell-menu chat-folder-menu";
  menu.hidden = true;
  choices.prepend(folder, fixedFolder);
  choices.append(status, menu);
  const displayFolder = (session, node) => {
    const path = session?.workspace_dir || session?.workspace || "";
    const name = folderName(session?.scratch ? "" : path);
    node.replaceChildren(folderIcon(), element("b", name));
    node.setAttribute("aria-label", `Folder: ${name}`);
    node.title = path || name;
  };
  const showChange = (change = {}) => {
    const queued = typeof change.next_path === "string";
    status.toggleAttribute("data-pending", queued);
    status.title = queued ? change.next_path : "";
    status.textContent = change.problem || (queued ? `Next run · ${folderName(change.next_path)}` : "");
  };
  const folderRoute = id => `/api/sessions/${encodeURIComponent(id)}/folder`;
  const refreshChange = async id => {
    const serial = ++changeSerial;
    const change = await api(folderRoute(id), undefined, "GET").catch(() => null);
    if (change && current?.id === id && changeSerial === serial) showChange(change);
  };
  const notifyAccess = async (session) => {
    const path = session?.workspace_dir || session?.workspace;
    if (!path || session?.scratch) return;
    const values = await listRegisteredFolders().catch(() => null);
    if (current?.id !== session.id || (current.workspace_dir || current.workspace) !== path || !values) return;
    if (!values.some(value => folderKey(value.repo) === folderKey(path))) status.textContent = "Access to this folder was removed.";
    else if (status.textContent === "Access to this folder was removed.") status.textContent = "";
  };
  document.addEventListener("folders.changed", () => { void notifyAccess(current); });

  const open = (anchor) => {
    if (active === anchor && !menu.hidden) { controller.close(); return false; }
    controller?.close();
    menu.replaceChildren();
    controller = registerMenu(menu, { anchor, escapeFocus: () => anchor, onClose: () => anchor.setAttribute("aria-expanded", "false") });
    active = anchor;
    anchor.setAttribute("aria-expanded", "true");
    controller.open();
    return true;
  };
  const place = (anchor) => {
    const rect = anchor.getBoundingClientRect(), box = menu.getBoundingClientRect();
    menu.style.left = `${Math.max(8, Math.min(rect.left, innerWidth - box.width - 8))}px`;
    menu.style.top = `${Math.max(8, rect.bottom + box.height <= innerHeight - 8 ? rect.bottom : rect.top - box.height)}px`;
  };
  const apply = (session, body) => {
    controller.close();
    if (!session) {
      draftPath = body.path;
      render(null);
      return;
    }
    if (current?.id === session.id) {
      changeSerial++;
      showChange();
    }
    pending = Promise.resolve(pending).then(() => api(folderRoute(session.id), body)).then(result => {
      if (current?.id === session.id) {
        changeSerial++;
        showChange(result);
      }
      if (typeof result.next_path !== "string" && result.session && store.sessions[session.id]) {
        const { workspace, workspace_dir, workspace_missing, scratch } = result.session;
        const sessions = { ...store.sessions, [session.id]: { ...store.sessions[session.id], workspace, workspace_dir, workspace_missing, scratch } };
        reduce({ type: "snapshot", data: { sessions } });
      }
    }).catch(error => {
      if (current?.id === session.id) showChange({ problem: error.message });
    });
    return pending;
  };
  const option = (label, detail, choose) => {
    const row = element("button", label);
    if (detail) row.append(element("span", detail));
    row.onclick = choose;
    menu.append(row);
    return row;
  };
  folder.onclick = async () => {
    const session = current;
    const selection = selectionSerial;
    if (!open(folder)) return;
    option("This chat's own folder", "", () => void apply(session, { path: "" }));
    option("Choose folder…", "", async () => {
      controller.close();
      try {
        const { path } = await api("/api/folder-picker", {});
        if (path && selection === selectionSerial) await apply(session, { path });
      } catch (error) { if (selection === selectionSerial) status.textContent = error.message; }
    });
    place(folder);
    try {
      const values = await listRegisteredFolders();
      if (selection !== selectionSerial || active !== folder || menu.hidden) return;
      const choose = menu.lastElementChild;
      for (const entry of values) {
        const row = option(entry.name, entry.repo, () => void apply(session, { path: entry.repo }));
        menu.insertBefore(row, choose);
      }
      place(folder);
    } catch (error) { if (selection === selectionSerial) status.textContent = error.message; }
  };
  const render = (session) => {
    if (current?.id !== session?.id) {
      selectionSerial++;
      draftPath = "";
    }
    current = session;
    const canChoose = !store.replay && Boolean(session ? !session.closed && !session.read_only_history && session.owner !== "phone" && session.origin !== "scheduled" : store.loaded && store.config.agents?.length);
    const key = JSON.stringify([session?.id, session?.workspace_dir, session?.workspace, session?.scratch, draftPath, canChoose]);
    const nextChangeKey = JSON.stringify([key, session?.run?.status, session?.run?.last_run_id]);
    if (nextChangeKey !== changeKey) {
      changeKey = nextChangeKey;
      if (canChoose && session) void refreshChange(session.id);
    }
    if (mountedKey === key) return;
    mountedKey = key;
    controller?.close();
    choices.hidden = false;
    folder.hidden = !canChoose;
    fixedFolder.hidden = canChoose;
    displayFolder(session || { workspace: draftPath }, canChoose ? folder : fixedFolder);
    showChange();
    void notifyAccess(session);
  };
  return { render, pending: () => pending, draftFolder: () => draftPath };
}
