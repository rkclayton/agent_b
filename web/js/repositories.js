import { api, store } from "./bus.js";
import { folderKey } from "./folder-path.js";
import { createAgentRobot, updateAgentRobot } from "./agent-robot.js";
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
// item 3by: the levels a chat's model offers, the same rule as the server's ThinkingLevels
const LEVELS = ["off", "low", "medium", "high"];
export function thinkingLevels(connection) {
  const reasoning = connection?.reasoning || {}, capabilities = connection?.capabilities || {};
  const control = reasoning.control === "auto" ? capabilities.reasoning_control : reasoning.control;
  if (!control || control === "none") return [];
  const efforts = [...(reasoning.valid_efforts || []), ...(capabilities.valid_efforts || [])];
  const budget = (capabilities.findings || []).some(finding => String(finding).startsWith("server reasoning budget: accepted"));
  return LEVELS.filter((level, index) => !index || budget || efforts.includes(level));
}
// the agent's own setting: the model's thinking switch and the agent's effort
export function agentThinkingLevel(session, connection, levels) {
  if (!connection?.reasoning?.enabled) return "off";
  const agent = (store.config?.agents || []).find(value => value.owner_id && value.owner_id === session?.owner_id);
  const effort = agent?.effort || connection.reasoning.effort;
  return levels.includes(effort) ? effort : levels.at(-1);
}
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

export function mountFolderChoices(composer, actions = {}) {
  const choices = composer.querySelector(".chat-folder-choices"), fixedFolder = element("button"), permissions=element("button"), thinking = element("button");
  const status = element("span"), menu = element("div");
  let current, mountedKey, controller, active, selectionSerial = 0, draftPath = "";
  choices.className = "chat-folder-choices";
  fixedFolder.className="chat-folder-fixed";
  status.className = "chat-folder-status";
  status.setAttribute("role", "status");
  menu.className = "shell-menu chat-folder-menu";
  menu.hidden = true;
  choices.prepend(fixedFolder,permissions);
  permissions.className="chat-permission-choice";
  thinking.className = "chat-thinking-choice";
  choices.insertBefore(thinking, choices.querySelector("#chat-agent-choice"));
  choices.append(status, menu);
  const displayFolder = (session, node) => {
    const path = session?.workspace_dir || session?.workspace || "";
    const name = folderName(session?.scratch ? "" : path);
    node.replaceChildren(folderIcon(),element("b",name),element("span"," ▾"));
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
    menu.classList.toggle("chat-folder-actions",anchor===fixedFolder || anchor===thinking);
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
  const option = (label, detail, choose) => {
    const row = element("button", label);
    if (detail) row.append(element("span", detail));
    row.onclick = choose;
    menu.append(row);
    return row;
  };
  const renderPermissions=session=>{
    const mode=session?.permissions||"ask";
    const policy=store.containedPermissions||{};
    const key=mode+"|"+!!policy.locked+"|"+(policy.unavailable||"");
    permissions.disabled=!!policy.locked;
    permissions.title=mode==="contained"?(policy.unavailable||"Contained service identity"):"";
    permissions.hidden=!session || !!store.replay;
    if(permissions.dataset.mode===mode)return;
    permissions.dataset.mode=mode;
    permissions.classList.toggle("chat-access-skip",mode==="skip");
    permissions.classList.toggle("chat-access-contained",mode==="contained");
    const word=mode[0].toUpperCase()+mode.slice(1);
    const robot=createAgentRobot(document,{place:"chat"});
    updateAgentRobot(robot,{state:mode==="ask"?"idle":"running",skip:mode==="skip",contained:mode==="contained"});
    const label=element("span","Permissions · "),name=element("b",word);
    label.className="chat-permission-word";
    name.prepend(policy.locked?"🔒 ":"",label);
    permissions.replaceChildren(robot,name);
    permissions.title||="Permissions · "+word;
    permissions.setAttribute("aria-label","Permissions · "+word);
  };
  const thinkingState = session => {
    const connection = (store.connections || []).find(value => value.id === session?.connection_id);
    const levels = thinkingLevels(connection), base = agentThinkingLevel(session, connection, levels);
    return { levels, base, level: levels.includes(session?.thinking) ? session.thinking : base };
  };
  const renderThinking = session => {
    const { levels, level } = thinkingState(session);
    thinking.hidden = !session || !!store.replay || !levels.length;
    if (thinking.hidden || thinking.dataset.level === level) return;
    thinking.dataset.level = level;
    const bars = element("span");
    bars.className = "chat-thinking-bars";
    for (let bar = 1; bar <= 3; bar++) { const mark = element("i"); if (bar <= LEVELS.indexOf(level)) mark.className = "on"; bars.append(mark); }
    const word = element("span", "Thinking · ");
    word.className = "chat-thinking-word";
    const name = element("b", level);
    name.prepend(word);
    thinking.replaceChildren(bars, name, element("span", " ▾"));
    thinking.setAttribute("aria-label", `Thinking · ${level}`);
    thinking.title = `Thinking · ${level}`;
  };
  thinking.onclick = () => {
    const session = current;
    if (!session || store.replay || !open(thinking)) return;
    const { levels, base, level: shown } = thinkingState(session);
    menu.append(element("span", "Thinking for this chat"));
    for (const level of levels) {
      const row = option(level[0].toUpperCase() + level.slice(1), [level === base ? "agent's setting" : "", level === shown ? "✓" : ""].filter(Boolean).join(" "), async () => {
        controller.close();
        try { await api(`/api/sessions/${encodeURIComponent(session.id)}/thinking`, { level: level === base ? "" : level }); }
        catch (error) { status.textContent = error.message; }
      });
      if (level === shown) row.setAttribute("aria-current", "true");
    }
    place(thinking);
  };
  permissions.onclick=async()=>{
    if(!current || permissions.disabled)return;
    const session=current, modes=store.containedPermissions?.modes||["ask","skip"];
    if(!modes.length)return;
    const mode=modes[(modes.indexOf(session.permissions||"ask")+1)%modes.length];
    permissions.disabled=true;
    try {await api(`/api/sessions/${encodeURIComponent(session.id)}/permissions`,{permissions:mode});}
    catch(error){status.textContent=error.message;}
    finally{permissions.disabled=!!store.containedPermissions?.locked;}
  };
  fixedFolder.onclick = () => {
    if (fixedFolder.disabled || !open(fixedFolder)) return;
    status.textContent = "";
    const session = current;
    const selected = selectionSerial;
    const showIssue = (reason) => { if (selected === selectionSerial) status.textContent = reason; };
    const pick = async (folder) => {
      if (selected !== selectionSerial) return;
      if (!session) { draftPath = folder.path; render(null); return; }
      await actions.moveChatWorkspace?.(session, folder, fixedFolder, true, showIssue);
    };
    menu.append(element("span", "Work in"));
    for (const folder of actions.workspaceFolders?.() || []) {
      const label = folder.base ? "This chat's own folder" : folder.label;
      const row = option(label, folder.path, () => { controller.close(); void pick(folder); });
      if (folder.issue) row.title = folder.issue;
      const path = session ? (session.scratch ? "" : session.workspace_dir || session.workspace || "") : draftPath;
      if (folderKey(folder.path) === folderKey(path)) row.setAttribute("aria-current", "true");
    }
    option("Choose folder…", "", async () => {
      controller.close();
      try {
        const { path } = await api("/api/folder-picker", { initial: session?.scratch ? "" : session?.workspace_dir || draftPath });
        if (!path || selected !== selectionSerial) return;
        if (!session) { await pick({ path }); return; }
        const registered = await api("/api/repositories", { path });
        const canonical = registered.repo || path;
        await pick({ path: canonical, key: folderKey(canonical), label: folderName(canonical) });
      } catch (error) { showIssue(error.message); }
    });
    place(fixedFolder);
  };
   const refreshPermissions=async()=>{try{store.containedPermissions=await api("/api/config/permissions",undefined,"GET");renderPermissions(current);}catch{}};
  document.addEventListener("permissions.changed",()=>{void refreshPermissions();});
  void refreshPermissions();
  const render = (session) => {
    if (current?.id !== session?.id) {
      selectionSerial++;
      draftPath = "";
    }
    current = session;
    const canChoose = !store.replay && !session && store.loaded && Boolean(store.config.agents?.length);
    const path = session ? (session.scratch ? "" : session.workspace_dir || session.workspace || "") : draftPath;
    const key = JSON.stringify([session?.id, path, canChoose, !!store.replay]);
    renderPermissions(session);
    renderThinking(session);
    if (mountedKey === key) return;
    mountedKey = key;
    controller?.close();
    choices.hidden = false;
    fixedFolder.disabled = (!session && !canChoose) || !!store.replay;
    displayFolder(session || { workspace: draftPath }, fixedFolder);
    status.textContent = "";
    void notifyAccess(session);
  };
  return { render, draftFolder: () => draftPath };
}
