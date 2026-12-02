import { api, reduce, store } from "./bus.js";
import { registerMenu } from "./menu-behavior.js";
import { agentKey } from "./panel-lifetime.js";

const folders = async () => {
  const values = await api("/api/repositories", undefined, "GET");
  return Array.isArray(values) ? values : [];
};
const element = (tag, text) => {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  if (tag === "button") node.type = "button";
  return node;
};
const folderKey = path => path.replaceAll("\\", "/").replace(/\/$/, "").toLowerCase();

export function mountRepositories(panel) {
  if (!panel || panel.dataset.mounted) return;
  panel.dataset.mounted = "true";
  const list = panel.querySelector("tbody"), status = panel.querySelector("[role=status]");
  const load = async () => {
    const values = await folders();
    list.replaceChildren(...values.map(folder => {
      const row = element("tr"), path = row.insertCell(), action = row.insertCell();
      path.textContent = folder.repo;
      const remove = element("button", "Remove");
      remove.disabled = store.replay;
      remove.onclick = async () => {
        remove.disabled = true;
        status.textContent = "";
        try {
          await api("/api/repositories", { path: folder.repo }, "DELETE");
          document.dispatchEvent(new CustomEvent("folders.changed"));
          await load();
        } catch (error) { status.textContent = error.message; remove.disabled = false; }
      };
      action.append(remove);
      return row;
    }));
    panel.querySelector("[data-repository-empty]").hidden = values.length > 0;
  };
  void load().catch(error => { status.textContent = error.message; });
}

export function mountFolderChoices(composer) {
  const choices = element("div"), fixedFolder = element("span"), folder = element("button"), agent = element("button");
  const status = element("span"), menu = element("div");
  let current, mountedKey, controller, active, pending;
  choices.className = "chat-folder-choices";
  status.className = "chat-folder-status";
  status.setAttribute("role", "status");
  menu.className = "shell-menu chat-folder-menu";
  menu.hidden = true;
  choices.append(folder, fixedFolder, agent, status, menu);
  composer.append(choices);
  const displayFolder = (session, node) => {
    const path = session?.workspace_dir || session?.workspace || "";
    const name = path.split(/[\\/]/).filter(Boolean).pop();
    const detail = path && !session?.scratch ? element("span", path) : null;
    node.replaceChildren("Folder · ", element("b", detail ? name : "this chat's own"));
    if (detail) node.append(detail);
    node.title = detail ? path : "";
  };
  const notifyAccess = async (session) => {
    const path = session?.workspace_dir || session?.workspace;
    if (!path || session.scratch) return;
    const values = await folders().catch(() => null);
    if (current?.id !== session.id || (current.workspace_dir || current.workspace) !== path || !values) return;
    if (!values.some(value => folderKey(value.repo) === folderKey(path))) status.textContent = "Access to this folder was removed.";
    else if (status.textContent === "Access to this folder was removed.") status.textContent = "";
  };
  document.addEventListener("folders.changed", () => { void notifyAccess(current); });

  const open = (anchor) => {
    if (active === anchor && !menu.hidden) { controller.close(); return false; }
    controller?.close();
    menu.replaceChildren();
    controller = registerMenu(menu, { anchor, onClose: () => anchor.setAttribute("aria-expanded", "false") });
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
  const apply = (session, suffix, body) => {
    controller.close();
    status.textContent = "";
    pending = Promise.resolve(pending).then(() => api(`/api/sessions/${encodeURIComponent(session.id)}${suffix}`, body)).then(result => {
      if (result.session && store.sessions[session.id]) reduce({ type: "snapshot", data: { sessions: { ...store.sessions, [session.id]: { ...store.sessions[session.id], ...result.session } } } });
    }).catch(error => {
      if (current?.id === session.id) status.textContent = error.message;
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
    if (!open(folder)) return;
    option("This chat's own folder", "", () => void apply(session, "/folder", { path: "" }));
    option("Choose folder…", "", async () => {
      controller.close();
      try {
        const { path } = await api("/api/folder-picker", {});
        if (path && current?.id === session.id) await apply(session, "/folder", { path });
      } catch (error) { if (current?.id === session.id) status.textContent = error.message; }
    });
    place(folder);
    try {
      const values = await folders();
      if (current?.id !== session.id || active !== folder || menu.hidden) return;
      const choose = menu.lastElementChild;
      for (const entry of values) {
        const row = option(entry.name, entry.repo, () => void apply(session, "/folder", { path: entry.repo }));
        menu.insertBefore(row, choose);
      }
      place(folder);
    } catch (error) { if (current?.id === session.id) status.textContent = error.message; }
  };
  agent.onclick = () => {
    const session = current;
    if (!open(agent)) return;
    const connections = store.connections?.length ? store.connections : store.config.connections || [];
    for (const candidate of store.config.agents || []) {
      const connection = connections.find(value => value.id === candidate.b);
      option(candidate.name, connection?.model || "model not tested", () => void apply(session, "", { agent_id: agentKey(candidate) })).disabled = !connection;
    }
    place(agent);
  };
  const render = (session, newChat) => {
    current = session;
    const canChoose = newChat && session?.owner !== "phone" && session?.origin !== "scheduled" && !store.replay;
    const key = JSON.stringify([session?.id, session?.workspace_dir, session?.workspace, session?.scratch, session?.agent_name, session?.agent_id, canChoose]);
    if (mountedKey === key) return;
    mountedKey = key;
    controller?.close();
    choices.hidden = !session;
    folder.hidden = !canChoose;
    fixedFolder.hidden = canChoose;
    agent.disabled = !!store.replay || session?.owner === "phone";
    displayFolder(session, canChoose ? folder : fixedFolder);
    const name = session?.agent_name || store.config.agents?.find(candidate => agentKey(candidate) === session?.agent_id)?.name || "";
    agent.replaceChildren("Agent · ", element("b", name));
    status.textContent = "";
    void notifyAccess(session);
  };
  return { render, pending: () => pending };
}
