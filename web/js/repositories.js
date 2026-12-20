import { api, store } from "./bus.js";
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
  let current, mountedKey, controller, active, selectionSerial = 0, draftPath = "";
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
  const apply = path => { controller.close(); if (current) return; draftPath = path; render(null); };
  const option = (label, detail, choose) => {
    const row = element("button", label);
    if (detail) row.append(element("span", detail));
    row.onclick = choose;
    menu.append(row);
    return row;
  };
  folder.onclick = async () => {
    if (current) return;
    const selection = selectionSerial;
    if (!open(folder)) return;
    option("This chat's own folder", "", () => apply(""));
    option("Choose folder…", "", async () => {
      controller.close();
      try {
        const { path } = await api("/api/folder-picker", {});
        if (path && selection === selectionSerial) apply(path);
      } catch (error) { if (selection === selectionSerial) status.textContent = error.message; }
    });
    place(folder);
    try {
      const values = await listRegisteredFolders();
      if (selection !== selectionSerial || active !== folder || menu.hidden) return;
      const choose = menu.lastElementChild;
      for (const entry of values) {
        const row = option(entry.name, entry.repo, () => apply(entry.repo));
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
    const canChoose = !store.replay && !session && store.loaded && Boolean(store.config.agents?.length);
    const key = JSON.stringify([session?.id, session?.workspace_dir, session?.workspace, session?.scratch, draftPath, canChoose]);
    if (mountedKey === key) return;
    mountedKey = key;
    controller?.close();
    choices.hidden = false;
    folder.hidden = !canChoose;
    fixedFolder.hidden = canChoose;
    displayFolder(session || { workspace: draftPath }, canChoose ? folder : fixedFolder);
    status.textContent = "";
    void notifyAccess(session);
  };
  return { render, draftFolder: () => draftPath };
}
