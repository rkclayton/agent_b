import { api, reduce, setSelection, setSurface, store, subscribe } from "./bus.js";
import { appRobotStatus, chatName, chatRowText, isRunning, isUnstartedChat, sessionTitle } from "./chat-lifecycle.js";
import { installUIErrorRelay } from "./ui-error-relay.js";
import { installPageHealth } from "./page-health.js";
import { requestNavigation } from "./navigation-guard.js";
import { surfaceForPage } from "./surfaces.js";
import { connectionHealth } from "./settings-connections.js";
import { beginNavigation } from "./navigation-telemetry.js";
import { arrangeChats, chatFolder, locationAction, menuLabels, panelDrag, recentFirst } from "./chat-list.js";
import { registerMenu } from "./menu-behavior.js";
import { openCard, requestConfirmation } from "./card.js";
import { createAppMenus } from "./app-menus.js";
import "./app-close.js";
import { createAgentRobot, updateAgentRobot } from "./agent-robot.js";
import { createChatsWindow, DELETE_CHAT_QUESTION } from "./chats-window.js";
import { connectSchedules, createTimerIcon, patchScheduleRobot, scheduleDeleteMessage, scheduleSummary, watchSchedules } from "./chat-schedules.js";
import { agentKey, assignedConnection, modelChoice } from "./panel-lifetime.js";
import { mountAccountJoin } from "./settings-account.js";
import { agentNetworkUnseen, onAgentNetwork, refreshAgentNetworkBadge } from "./agent-network.js";

const activeRunStates = new Set(["running", "queued", "stopping"]);
// a chat had two sides and the shell remembered which one
// you were last on. There is one side now, so there is nothing to remember and
// nothing to flip to.

export function initShell(options = {}) {
  return wireKeyboard(wireTopBar(wireTabStrip(wireFolders(wireChatMenu(wireChatList(createShell(options)))))));
}

function wireChatList(shell) { return shell; }
function wireChatMenu(shell) { return shell; }
function wireFolders(shell) { return shell; }
function wireTabStrip(shell) { return shell; }
function wireTopBar(shell) {
  const initialScale = window.devicePixelRatio || 1;
  let resolution;
  const sync = () => {
    resolution?.removeEventListener("change",sync);
    const scale = window.devicePixelRatio || 1;
    document.documentElement.style.setProperty("--header-scale",String(initialScale/scale));
    resolution=matchMedia(`(resolution: ${scale}dppx)`);
    resolution.addEventListener("change",sync,{once:true});
  };
  sync();
  window.addEventListener("resize",sync);
  return shell;
}
function wireKeyboard(shell) { return shell; }

function createShell(options = {}) {
	installUIErrorRelay({ token: () => store.mutation_token, sessionID: () => store.active });
	installPageHealth({ token: () => store.mutation_token });
  const root = document.getElementById("app-shell");
  if (!root) return null;
  let page = options.page || root.dataset.page || "chat";
  root.replaceChildren();
  // the document loaded ON a surface, so the selection says which
  // one. A chat page leaves the chat selection alone; a static surface records
  // itself, which is how its tab knows it is the selected one after a reload.
  const loaded = surfaceForPage(page, store.selection.session_id);
  if (loaded && loaded.kind !== "chat") setSurface(loaded);

  const left = node("div", "shell-left");
  const appRobot = createAgentRobot(document, { place: "shell" });
  const windowTitle = node("span", "shell-window-title");
  // item 36g: the robot head stays first (his ruling, 2026-10-07); File, Edit and Help
  // follow it (34b check 1) where the product name was, then the chat's title
  const chatTitle = node("span", "shell-chat-title");
  windowTitle.append(chatTitle);
  const menubar = createAppMenus(document, {
    newChat: () => void createChat("agent_b"),
    viewAll: () => chatsWindow.open(),
    newCategory: () => {
      if (panel.hidden) { panel.hidden = false; savePanel(); applyPanel(); }
      beginFolderEdit({ mode: "add", draft: "" });
    },
    notice: (message) => report(message),
    settings: (section) => {
      beginNavigation({ kind: "settings", from: page, to: "settings", fullDocument: false, chatID: store.active, mutationToken: store.mutation_token });
      document.dispatchEvent(new CustomEvent("settings.open", { detail: section ? { section } : undefined }));
    },
  });
  left.append(appRobot, menubar, windowTitle);
  const newChatButton = iconButton("plus", "New chat", "chat-list-primary-action chat-list-new");
  const newFolderButton = iconButton("chevron", "New chat folder", "chat-list-primary-action chat-list-folder-picker");
  const newFolderMenu = node("div", "shell-menu chat-list-main-menu chat-new-folder-menu");
  newFolderMenu.hidden = true;
  root.after(newFolderMenu);
  const searchChatsButton = iconButton("search", "Search chats", "chat-list-primary-action chat-list-search");
  const scheduledChats = iconButton("clock", "Scheduled chats", "chat-list-primary-action");
  const archivedChats = iconButton("archive", "Archived chats", "chat-list-primary-action");
  let listMode = "";
  const setListMode = (mode) => {
    listMode = listMode === mode ? "" : mode;
    scheduledChats.setAttribute("aria-pressed", String(listMode === "scheduled"));
    archivedChats.setAttribute("aria-pressed", String(listMode === "archived"));
    renderChatPanel();
  };
  for (const [toggle, mode] of [[scheduledChats, "scheduled"], [archivedChats, "archived"]]) {
    toggle.setAttribute("aria-pressed", "false");
    toggle.onclick = () => setListMode(mode);
  }
  const viewAll = button("View all", "View all", "chat-list-view-all");
  const listActions = node("div", "chat-list-top-actions"); listActions.append(newChatButton, newFolderButton, searchChatsButton, scheduledChats, archivedChats);
  const menuControllers = new WeakMap();
  const newFolderController = registerMenu(newFolderMenu, { anchor: newFolderButton });
  menuControllers.set(newFolderMenu, newFolderController);
  const folderKey = path => path.replace(/\\/g, "/").replace(/\/$/, "").toLowerCase();
  const newInFolder = path => void createChat("agent_b", null, path);
  newChatButton.onclick = () => newInFolder("");
  newFolderButton.onclick = () => {
    if (!newFolderMenu.hidden) return void newFolderController.close();
    const choose = button("Choose folder…", "Choose folder…", "chat-list-menu-action");
    choose.onclick = async () => {
      newFolderController.close();
      if (listNotice) { listNotice = ""; renderChatPanel(); }
      try {
        const { path } = await api("/api/folder-picker", { initial: chatFolder(store.sessions[store.selection.session_id]).path });
        if (path) newInFolder(path);
      } catch (error) { listNotice = error.message; renderChatPanel(); }
    };
    newFolderMenu.replaceChildren(choose);
    revealMenu(newFolderMenu, newFolderButton);
  };
  let chatTree = { folders: [], chats: [] };
  let chatTreeLoaded = false;
  let chatTreeReady = false;
  let chatTreeRefresh = null;
  let nativeWindowTitle = "";
  let renameState = null;
  let folderEditState = null;
  let listError = null;
  let listNotice = "";
  let newRecentChatID = "";
  let listTop = null;
  const optimisticNames = new Map();
  const displayedName = (session) => optimisticNames.get(session.id) || chatName(session);
  const openChatFolder = session_id => api("/api/open-folder/chat", {session_id});
  const chatsWindow = createChatsWindow({
    openChatFolder,
    getTree: () => chatTree,
    getSession: (id) => store.sessions[id],
    getSessions: () => store.sessions,
    onTreeAction: async (body) => { chatTree = await api("/api/chats/tree", body); chatTreeReady = true; renderChatPanel(); return chatTree; },
    onDelete: deleteIndexedChat,
    onRename: async (id, label) => { await api(`/api/sessions/${encodeURIComponent(id)}`, { label }); reduce({ type:"snapshot", data:await api("/api/state", undefined, "GET") }); renderChatPanel(); },
    onOpen: openIndexedChat,
		onSearch: (query) => api(`/api/chats/search?q=${encodeURIComponent(query)}`, undefined, "GET"),
  });
  searchChatsButton.onclick = () => chatsWindow.open({ filter: listMode });
  viewAll.onclick = () => chatsWindow.open();
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && listMode && !event.defaultPrevented) setListMode("");
  });

  const chatPanel = node("aside", "chat-list-panel");
  chatPanel.setAttribute("aria-label", "Chats");
  const chatList = node("div", "chat-list");
  let scrollTimer;
  const showScrollbar = () => { chatList.classList.add("scrolling"); clearTimeout(scrollTimer); scrollTimer = setTimeout(() => chatList.classList.remove("scrolling"), 1200); };
  for (const event of ["scroll", "wheel", "keydown"]) chatList.addEventListener(event, showScrollbar, { passive: event !== "keydown" });
  const panelEdge = node("div", "chat-list-resize");
  panelEdge.setAttribute("role", "separator");
  panelEdge.setAttribute("aria-orientation", "vertical");
  const panelHandle = node("div", "chat-list-handle");
  panelHandle.setAttribute("role", "separator");
  panelHandle.setAttribute("aria-label", "Show chats");
  chatPanel.append(chatList, panelEdge);
  if (page === "chat") {
    root.after(chatPanel); document.body.append(panelHandle); mountAccountJoin(chatPanel);
    const updateEtching = new ResizeObserver(() => {
      const { bottom, right } = chatList.getBoundingClientRect();
      document.body.style.setProperty("--chat-list-bottom", `${bottom}px`);
      document.body.style.setProperty("--chat-list-edge", `${right}px`);
    });
    updateEtching.observe(chatList);
    updateEtching.observe(chatPanel);
  }

  const panelKey = "agentb.chat-list";
  let panel = { width: 240, hidden: false, closedGroups: [] };
  try { panel = { ...panel, ...JSON.parse(localStorage.getItem(panelKey) || "{}") }; } catch {}
  if (!Array.isArray(panel.closedGroups)) panel.closedGroups = [];
  const savePanel = () => { try { localStorage.setItem(panelKey, JSON.stringify(panel)); } catch {} };
  const applyPanel = () => {
    document.documentElement.style.setProperty("--chat-list-width", `${panel.width}px`);
    document.body.classList.toggle("chat-list-hidden", panel.hidden);
    document.body.classList.toggle("chat-list-visible", !panel.hidden && page === "chat");
    chatPanel.hidden = panel.hidden || page !== "chat";
    panelHandle.hidden = !panel.hidden || page !== "chat";
    if (panel.hidden && page === "chat") menubar.after(listActions);
    else if (listTop?.isConnected) listTop.prepend(listActions);
  };
  const resizePanel = (handle) => handle.addEventListener("pointerdown", (event) => {
    if (event.button !== 0) return;
    const start = { ...panel }, x = event.clientX;
    chatPanel.classList.add("resizing");
    handle.setPointerCapture?.(event.pointerId);
    const move = (next) => { panel = { ...panel, ...panelDrag(start, next.clientX - x, innerWidth) }; applyPanel(); };
    const finish = () => {
      chatPanel.classList.remove("resizing");
      handle.removeEventListener("pointermove", move); handle.removeEventListener("pointerup", finish); handle.removeEventListener("pointercancel", finish);
      savePanel();
    };
    handle.addEventListener("pointermove", move); handle.addEventListener("pointerup", finish); handle.addEventListener("pointercancel", finish);
  });
  resizePanel(panelEdge); resizePanel(panelHandle);
  for (const handle of [panelEdge, panelHandle]) {
    handle.tabIndex = 0;
    handle.setAttribute("aria-label", handle === panelEdge ? "Collapse chats" : "Show chats");
    handle.addEventListener("keydown", event => {
      if (event.key !== "Enter" && event.key !== " ") return;
      event.preventDefault();
      panel.hidden = !panel.hidden;
      if (!panel.hidden && panel.width < 8) panel.width = 240;
      applyPanel();
      savePanel();
      (panel.hidden ? panelHandle : panelEdge).focus();
    });
  }

  const right = node("div", "shell-right");
  const sessionHeading = document.getElementById("chat-agent-choice") || button("", "Switch agent", "shell-session-title");
  const agentLabel = node("b", "chat-agent-choice-name");
  // item 3bz: one item, the agent with its model beside it; its one menu picks either
  const modelLabel = node("span", "chat-agent-model");
  const ranBadge = node("span", "agent-ran-badge");
  ranBadge.hidden = true;
  sessionHeading.append(agentLabel, modelLabel, ranBadge, " ▾");
  // item 3cj: what this chat's agent did with no answer, until the list is opened
  const showRan = () => {
    const count = agentNetworkUnseen(agentKey(configuredAgent(store.sessions[store.selection.session_id])));
    setProperty(ranBadge, "hidden", !count);
    setProperty(ranBadge, "textContent", count ? String(count) : "");
    setProperty(ranBadge, "title", count ? `${count} ran without your answer` : "");
  };
  onAgentNetwork(showRan);
  let ranTimer;
  subscribe((_state, event) => {
    if (event.type !== "snapshot" && event.type !== "run.stopped") return;
    clearTimeout(ranTimer); // runs that end together ask once
    ranTimer = setTimeout(() => void refreshAgentNetworkBadge(), 500);
  });
  let chosenModel = "";
  // set while the menu asks which model a new chat of an agent with no model starts on
  let newChatAsk = null;
	let headerTelemetry = "";
  const connectionMenu = node("div", "shell-menu shell-connection-menu");
  connectionMenu.hidden = true;
  sessionHeading.setAttribute("aria-haspopup", "menu");
  sessionHeading.setAttribute("aria-expanded", "false");
  menuControllers.set(connectionMenu, registerMenu(connectionMenu, { anchor: sessionHeading, onClose: () => {
    newChatAsk = null;
    sessionHeading.setAttribute("aria-expanded", "false");
    if (connectionMenu.contains(document.activeElement)) sessionHeading.focus({ preventScroll: true });
  } }));
  let lampConnection = "";
  let availabilityTimer;
  let lampGeneration = 0;
  const availabilityRequests = new Map();
  function requestAvailability(id) {
    if (!availabilityRequests.has(id)) {
      const request = api(`/api/connections/${encodeURIComponent(id)}/availability`, {})
        .finally(() => availabilityRequests.delete(id));
      availabilityRequests.set(id, request);
    }
    return availabilityRequests.get(id);
  }
  function scheduleLamp() {
    const generation = ++lampGeneration;
    clearTimeout(availabilityTimer);
    if (document.hidden || !lampConnection || store.replay) return;
    const check = async () => {
      if (document.hidden || generation !== lampGeneration) return;
      let delay = 60000;
      try {
        const result = await requestAvailability(lampConnection);
        delay = Math.max(50, result.next_ms || 50);
      } catch {}
      if (generation === lampGeneration && !document.hidden) availabilityTimer = setTimeout(check, delay);
    };
    void check();
  }
  document.addEventListener("visibilitychange", scheduleLamp);
  sessionHeading.onclick = () => {
    if (connectionMenu.hidden) {
      renderConnectionMenu();
      revealMenu(connectionMenu, sessionHeading);
      if (!document.hidden && !store.replay) {
        const ids = new Set([...connectionMenu.querySelectorAll("[data-health-connection]")].map(row => row.dataset.healthConnection));
        for (const id of ids) void requestAvailability(id).catch(() => {});
      }
      sessionHeading.setAttribute("aria-expanded", "true");
    } else menuControllers.get(connectionMenu).close();
  };
  const windowControls = node("div", "shell-window-controls");
  windowControls.setAttribute("aria-hidden", "true");
  for (const kind of ["minimize", "maximize", "close"]) {
    const control = node("span", `shell-window-control ${kind}`);
    control.dataset.action = kind;
    control.addEventListener("click", () => { void api("/api/host-window", { action: kind }).catch((error) => report(error.message)); });
    const glyph = node("span", "shell-window-control-glyph");
    control.append(glyph);
    windowControls.append(control);
  }
  // the chat's connection lamp, from the one health state.
  const sessionLamp = node("span", "shell-session-lamp");
  sessionHeading.prepend(sessionLamp);
  right.append(windowControls);
  document.body.append(connectionMenu);
  root.append(left, right);
  applyPanel();
  const fitWindowTitle = () => {
    const bar = root.getBoundingClientRect();
    const padding = Math.max((panel.hidden ? listActions : menubar).getBoundingClientRect().right - bar.left, bar.right - right.getBoundingClientRect().left);
    windowTitle.style.maxWidth = `${Math.max(0, bar.width - 2 * (padding + 8))}px`;
  };
  let fittedTitle = "", titleFrame = 0;
  const fitTitleOnce = (key) => {
    if (key === fittedTitle || titleFrame) return;
    fittedTitle = key;
    titleFrame = requestAnimationFrame(() => { titleFrame = 0; fitWindowTitle(); });
  };
  const titleObserver = new ResizeObserver(fitWindowTitle);
  for (const part of [root, menubar, right]) titleObserver.observe(part);
  // Escape dismisses the open menu and the arrow keys move through
  // its entries. Measured before the change, Escape did nothing and no key
  // reached the entries, although each one was already a focusable button.
  // Focus is not taken when the menu opens — that would move the operator's
  // focus for a menu he may only be reading — it is taken on the first arrow.
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && folderEditState) { void finishFolderEdit(false); event.preventDefault(); return; }
    if (event.key === "Escape" && page !== "chat") { event.preventDefault(); returnToChat(); return; }
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp" || event.defaultPrevented) return;
    const menu = [...document.querySelectorAll(".shell-menu")].find((value) => !value.hidden);
    if (!menu) return;
    const rows = [...menu.querySelectorAll("button, a")].filter((row) => !row.disabled);
    if (!rows.length) return;
    const index = rows.indexOf(document.activeElement);
    const next = event.key === "ArrowDown"
      ? (index < 0 ? 0 : Math.min(rows.length - 1, index + 1))
      : (index < 0 ? rows.length - 1 : Math.max(0, index - 1));
    rows[next].focus();
    event.preventDefault();
  });

  function report(message) {
    if (options.reportError) options.reportError(message);
    else {
      root.dataset.error = message;
    }
  }

  function agentConnection(agent) {
    const connections = store.connections?.length ? store.connections : store.config.connections || [];
    return assignedConnection(agent, connections);
  }

  const pendingSessionAgents = new Map();
  let startupAgentID = "";
  let choosingAgent = Promise.resolve();
  let creatingChat = null;
  let creatingFolder = "";
  // the default model of the agent, and the models it is offered on, default first (item 3bz)
  function agentModels(agent) {
    const ids = new Set(connectionsList().map(connection => connection.id));
    const preferred = agentConnection(agent)?.id || "";
    const offered = [preferred, ...(agent?.models || [])].filter((id, index, all) => id && ids.has(id) && all.indexOf(id) === index);
    return { preferred, offered };
  }

  // item 3cg: the one answer to which model a chat runs on, for the bar and its menu alike
  function chatModel(session, preferred) {
    const pending = session?.pending_model === "agent-default" ? preferred : session?.pending_model || "";
    const running = session ? session.connection_id : chosenModel || preferred;
    const name = (id) => modelChoice(connectionsList().find((connection) => connection.id === id)).name;
    return { running, using: pending || running, text: `${name(running) || "no model"}${pending && pending !== running ? ` → ${name(pending)}` : ""}` };
  }

  function renderConnectionMenu() {
    const session = store.sessions[store.selection.session_id];
    connectionMenu.replaceChildren();
    const heading = (label) => { const value = node("span", "shell-menu-empty"); value.textContent = label; connectionMenu.append(value); };
    const row = (name, detail, title, selected) => {
      const value = button("", title, `shell-connection-choice${selected ? " selected" : ""}`);
      const label = node("span", "shell-agent-name"); label.textContent = name;
      const model = node("span", "shell-connection-model"); model.textContent = detail;
      value.append(label, model);
      value.setAttribute("aria-pressed", String(selected));
      value.disabled = store.replay || session?.owner === "phone" || session?.read_only_history;
      connectionMenu.append(value);
      return value;
    };
    const currentID = session?.agent_id || store.selection.agent_id;
    heading("Agent");
    for (const agent of store.config.agents || []) {
      const id = agentKey(agent);
      const runs = currentID === id && !newChatAsk ? chatModel(session, agentModels(agent).preferred).text : modelChoice(agentConnection(agent)).name || "no model";
      const value = row(agent.name, runs, `Use ${agent.name}`, currentID === id);
      if (pendingSessionAgents.get(session?.id) === id) value.classList.add("pending");
      value.onclick = () => {
        choosingAgent = choosingAgent.then(async () => {
          const current = store.sessions[store.selection.session_id];
          if (current) {
            const result = await api(`/api/sessions/${encodeURIComponent(current.id)}`, { agent_id: id });
            if (result.status === "pending") {
              pendingSessionAgents.set(current.id, id);
              render();
            } else if (result.session && store.sessions[current.id]) {
              const updated = { ...store.sessions[current.id], ...result.session };
              reduce({ type: "snapshot", data: { sessions: { ...store.sessions, [current.id]: updated } } });
            }
          } else {
            if (!store.loaded) startupAgentID = id;
            chosenModel = "";
            setSelection(id, "");
          }
          menuControllers.get(connectionMenu).close();
        }).catch((error) => report(error.message));
      };
    }
    const agent = newChatAsk?.agent || configuredAgent(session);
    const { preferred, offered } = agentModels(agent);
    // an agent with no model is offered every model, so a chat can still be given one
    const models = preferred ? [...offered] : connectionsList().map(connection => connection.id);
    const { running, using } = newChatAsk ? {} : chatModel(session, preferred);
    for (const id of [running, using]) if (id && !models.includes(id) && connectionsList().some(connection => connection.id === id)) models.push(id);
    const ran = agentNetworkUnseen(agentKey(configuredAgent(session)));
    if (ran) {
      const value = row("Ran without your answer", String(ran), "Open the list", false);
      value.disabled = false;
      value.onclick = () => { menuControllers.get(connectionMenu).close(); document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "about" } })); };
    }
    if (models.length < 2 && preferred) return;
    heading("Model for this chat");
    for (const id of models) {
      const choice = modelChoice(connectionsList().find(value => value.id === id));
      const name = choice.name && choice.name !== "model" ? choice.name : "Choose a model";
      const value = row(name, `${id === preferred ? "★" : ""}${id === using ? " ✓" : ""}`.trim(), choice.fullName || "Choose a model", id === using);
      value.dataset.model = id;
      value.onclick = async () => {
        try {
          const current = store.sessions[store.selection.session_id];
          if (newChatAsk) {
            const ask = newChatAsk;
            chosenModel = id;
            menuControllers.get(connectionMenu).close();
            return void createChat(ask.agentID, ask.configured, ask.folder);
          }
          if (current) {
            const choice = id === preferred ? "agent-default" : id;
            const result = await api(`/api/sessions/${encodeURIComponent(current.id)}`, { model: choice });
            if (result.session) reduce({ type: "snapshot", data: { sessions: { ...store.sessions, [current.id]: { ...current, ...result.session } } } });
            else if (result.status === "pending") reduce({ type: "snapshot", data: { sessions: { ...store.sessions, [current.id]: { ...current, pending_model: id } } } });
          } else chosenModel = id;
          menuControllers.get(connectionMenu).close();
          render();
        } catch (error) { report(error.message); }
      };
    }
  }

  function connectionsList() {
    return store.connections?.length ? store.connections : store.config.connections || [];
  }

  function chatState(session) {
    if (session?.model_unreachable) return "offline";
    if (session?.pending_approval || session?.run?.status === "paused") return "waiting";
    if (activeRunStates.has(session?.run?.status)) return "running";
    return "idle";
  }

  function chatWorking(session) {
    if (session?.model_unreachable || session?.pending_approval) return false;
    return session?.run?.status === "running" || session?.run?.status === "stopping";
  }

  // failing and with no chat selected yet, so it never reads anything that a
  // failed fetch could have left empty: with no chat at all it goes to /chat,
  // which is the empty launch well.
  function returnToChat() {
    const selected = store.sessions?.[store.selection?.session_id];
    const open = Object.values(store.sessions || {}).filter((session) => !session.closed);
    const session = (selected && !selected.closed) ? selected : open[0];
    if (!session) return void requestNavigation({ kind: "flip", from: page, to: "chat", fullDocument: true, chatID: "", mutationToken: store.mutation_token }, "/chat");
    openSide("agent_b", session.id, "chat");
  }

  function openSide(agentID, sessionID, next) {
    const navigation = { kind: "flip", from: page, to: next, fullDocument: !options.switchView, chatID: sessionID, mutationToken: store.mutation_token };
    setSelection(agentID, sessionID);
    const suffix = sessionID ? `?session=${encodeURIComponent(sessionID)}` : "";
    if (options.switchView) options.switchView(next, navigation);
    else requestNavigation(navigation, next === "chat" ? `/chat${suffix}` : `/${suffix}`);
  }

  function configuredAgent(session) {
    return (store.config.agents || []).find((agent) => agentKey(agent) === (session?.agent_id || store.selection.agent_id)) || store.config.agents?.[0];
  }

  let deferredListRender = false;
  let draggedChat = "";
  let dropHeading = null;
  let folderMoveOpen = false;
  function highlightFolder(heading) {
    dropHeading?.classList.remove("chat-list-drop-target");
    dropHeading = heading;
    dropHeading?.classList.add("chat-list-drop-target");
  }
  async function moveChatWorkspace(session, folder, anchor) {
    if (!session || folderMoveOpen || store.replay) return;
    folderMoveOpen = true;
    const body = { id: session.id, workspace: folder.base ? "" : folder.key };
    function showIssue(issue, locations = []) {
      const card = openCard(document, {
        trigger: anchor, who: "agent_b noticed", say: issue,
        box: locations.length ? { text: locations.join("\n") } : null,
        actions: [{ label: "Close", run: () => card.close() }],
        onClose: () => { folderMoveOpen = false; },
      });
    }
    try {
      const preview = await api("/api/chats/tree", { ...body, action: "workspace-move-preview" });
      if (preview.issue) return showIssue(preview.issue);
      const ownFolder = "Own folder";
      const basename = (path) => path === ownFolder ? path : path.split(/[\\/]/).filter(Boolean).at(-1) || path;
      const files = (preview.preview || []).map((entry) => entry.from);
      const renames = new Map((preview.renames || []).map((entry) => [entry.from, entry.to]));
      const lines = [...files.filter((name) => !renames.has(name)), ...Array.from(renames, ([from, to]) => `${from} → ${to}`)];
      const detail = {
        rows: [["From", basename(preview.from)], ["To", folder.label], ["Files", preview.count], ["Size", `${preview.bytes.toLocaleString()} bytes`]],
        text: lines.join("\n"),
        note: preview.from !== ownFolder ? "Files stay in the original project folder." : "",
      };
      if (!await requestConfirmation(`Move ${preview.name || displayedName(session)}?`, { detail, confirmLabel: "Move", anchor })) {
        folderMoveOpen = false;
        return;
      }
      const result = await api("/api/chats/tree", { ...body, action: "workspace-move", token: preview.token });
      if (result.issue) return showIssue(result.issue, result.locations);
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
      await refreshChatTree();
      folderMoveOpen = false;
    } catch (error) {
      showIssue(error.message);
    }
  }
  const listMenuClosed = () => { if (deferredListRender) { deferredListRender = false; queueMicrotask(() => renderChatPanel()); } };
  function renderChatPanel() {
    if (page !== "chat") return;
    if (chatList.querySelector(".chat-list-row-menu:not([hidden])")) { deferredListRender = true; return; }
    setAttr(newChatButton, "title", "New chat");
    setAttr(newChatButton, "aria-label", newChatButton.title);
    setProperty(newChatButton, "disabled", store.replay || !(store.config.agents || []).length);
    setProperty(newFolderButton, "disabled", newChatButton.disabled);
    if (renameState) {
      const live = chatList.querySelector(`.chat-list-row[data-session="${CSS.escape(renameState.id)}"] .agent-chat-rename-input`);
      if (live) {
        renameState.draft = live.value;
        if (document.activeElement === live) {
          renameState.start = live.selectionStart;
          renameState.end = live.selectionEnd;
        }
      }
    }
    if (folderEditState) { const live = chatList.querySelector(".chat-list-folder-editor input"); if (live) folderEditState.draft = live.value; }
    const oldRows = new Map([...chatList.querySelectorAll(".chat-list-row[data-session]")].map((row) => [`${row.dataset.place}|${row.dataset.session}`, row]));
    const scrollTop = chatList.scrollTop;
    const closedGroups = new Set(panel.closedGroups || []);
    const arranged = arrangeChats(store.sessions, chatTree, newRecentChatID);
    // The keyed row nodes persist, but their groups are detached briefly while order is reconciled.
    // Keep a working row on the wall-clock phase through that detach (2wn).
    chatList.replaceChildren();
    listTop = node("div", "chat-list-top-row"); listTop.append(listActions); chatList.append(listTop);
    const clearListError = () => { listError = null; for (const error of chatList.querySelectorAll(".chat-list-row-error")) error.remove(); };
    const act = async (body, state = false, target = null) => {
      clearListError();
      try {
        chatTree = await api("/api/chats/tree", body); chatTreeReady = true;
        if (state) reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
        renderChatPanel();
      } catch (error) { listError = { ...target, message: error.message }; renderChatPanel(); }
    };
    const folderEditor = () => {
      const form = node("form", "agent-chat-rename-form chat-list-folder-editor"); const input = document.createElement("input");
      input.className = "agent-chat-rename-input"; input.value = folderEditState.draft || ""; input.setAttribute("aria-label", "Category name");
      input.addEventListener("input", () => { if (folderEditState) folderEditState.draft = input.value; });
      input.addEventListener("keydown", (event) => { if (event.key === "Escape") { event.preventDefault(); void finishFolderEdit(false); } });
      form.onsubmit = (event) => { event.preventDefault(); void finishFolderEdit(true); }; form.append(input);
      queueMicrotask(() => { if (!input.isConnected) return; input.focus(); input.select(); }); return form;
    };
    if (folderEditState?.mode === "add") chatList.append(folderEditor());
    // Item 346: categories are organization only. A picker offers every other
    // category and New category…; creating and assigning are one action, and
    // Escape or a click away changes nothing.
    const bindGroupToggle = (details, heading, tile) => {
      const update = () => {
        setAttr(heading, "aria-expanded", String(details.open));
        if (!tile) return;
        const kind = details.open ? "folder-open" : "folder";
        if (!tile.firstElementChild?.classList.contains("icon-" + kind)) tile.replaceChildren(shapeIcon(kind));
      };
      update();
      details.addEventListener("toggle", () => {
        if (!details.isConnected) return;
        update();
        const values = new Set(panel.closedGroups);
        const key = details.dataset.group;
        if (values.has(key) === !details.open) return;
        if (details.open) values.delete(key); else values.add(key);
        panel.closedGroups = [...values];
        savePanel();
      });
    };
    const picker = (menu, exclude, apply) => {
      let choices = menu.querySelector(".chat-list-move-choices");
      if (choices) return void choices.remove();
      choices = node("div", "chat-list-move-choices");
      const close = () => menuControllers.get(menu)?.close();
      for (const category of chatTree.categories || []) { // live: a reused row outlives the render that made it
        if (category.id === exclude) continue;
        const choice = button(category.name, category.name, "chat-list-menu-action"); choice.prepend(shapeIcon(category.id === "pinned" ? "pin" : "tag"));
        choice.onclick = () => { close(); void apply({ to: category.id }); }; choices.append(choice);
      }
      const fresh = button("New category…", "New category…", "chat-list-menu-action");
      fresh.onclick = () => {
        const form = node("form", "chat-list-category-editor"); const input = document.createElement("input");
        input.className = "agent-chat-rename-input"; input.setAttribute("aria-label", "New category name"); form.append(input);
        form.onsubmit = (event) => { event.preventDefault(); const name = input.value.trim(); close(); if (name) void apply({ name }); };
        input.addEventListener("keydown", (event) => { if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); close(); } });
        fresh.replaceWith(form); input.focus();
      };
      choices.append(fresh); menu.append(choices); revealMenu(menu, menu._anchor);
    };
    const assign = (subject, from) => ({ to = "", name = "" }) => act({ action: "category-assign", ...subject, from, to, name }, false, subject.id ? { kind: "chat", id: subject.id } : null);
    const sectionMenu = (anchorLabel, fill) => {
      const more = button("⋮", anchorLabel, "chat-list-more chat-list-group-more"); more.setAttribute("aria-label", anchorLabel); more.removeAttribute("title");
      const menu = node("div", "shell-menu chat-list-row-menu"); menu.hidden = true; menu._anchor = more;
      menuControllers.set(menu, registerMenu(menu, { anchor: more, onClose: listMenuClosed }));
      more.onclick = (event) => {
        event.preventDefault(); event.stopPropagation();
        for (const open of chatList.querySelectorAll(".chat-list-row-menu")) if (open !== menu) menuControllers.get(open)?.close();
        if (!menu.hidden) return void menuControllers.get(menu)?.close();
        menu.replaceChildren(); fill(menu); revealMenu(menu, more);
      };
      return [more, menu];
    };
    const section = (key, name, icon, place, extra = []) => {
      const details = document.createElement("details"); details.className = `chat-list-group ${place === "recent" ? "root recent" : "category"}`; details.dataset.group = key; details.open = !closedGroups.has(key);
      if (place !== "recent") details.dataset.category = place;
      const heading = document.createElement("summary"); heading.className = "chat-list-group-name";
      const label = node("span", "chat-list-folder-name"); label.textContent = name;
      const glyph = shapeIcon(icon);
      const tile = place === "recent" ? node("span", "chat-list-icon-tile") : null;
      if (tile) tile.append(glyph);
      heading.append(tile || glyph, folderEditState?.mode === "rename" && folderEditState.id === place ? folderEditor() : label, ...extra.filter((item) => !item.classList.contains("shell-menu")));
      bindGroupToggle(details, heading);
      details.append(heading, ...extra.filter((item) => item.classList.contains("shell-menu"))); chatList.append(details); return details;
    };
    const folderRow = (item, place, parent) => {
      const key = `${place}:${item.key}`;
      const details = document.createElement("details"); details.className = "chat-list-folder"; details.dataset.folder = item.key; details.dataset.group = key; details.open = !closedGroups.has(key);
      const heading = document.createElement("summary"); heading.title = item.path;
      const dragTarget = () => {
        const session = store.sessions[draggedChat];
        if (!session || store.replay) return null;
        return (chatFolder(session).path || "").toLowerCase() === (item.path || "").toLowerCase() ? null : session;
      };
      heading.ondragover = (event) => {
        if (!dragTarget()) return;
        event.preventDefault();
        event.dataTransfer.dropEffect = "move";
        highlightFolder(heading);
      };
      heading.ondragleave = (event) => {
        if (!heading.contains(event.relatedTarget) && dropHeading === heading) highlightFolder(null);
      };
      heading.ondrop = (event) => {
        const session = dragTarget();
        if (!session) return;
        event.preventDefault();
        highlightFolder(null);
        draggedChat = "";
        void moveChatWorkspace(session, item, heading);
      };
      const label = node("span", "chat-list-folder-name"); label.textContent = item.label;
      const tile = node("span", "chat-list-icon-tile");
      bindGroupToggle(details, heading, tile);
      const addChat = iconButton("plus", `New chat in ${item.label}`, "chat-list-folder-action chat-list-folder-new");
      addChat.disabled = newChatButton.disabled;
      addChat.onclick = (event) => { event.preventDefault(); event.stopPropagation(); newInFolder(item.path); };
      if (item.base) {
        heading.append(tile, label, addChat);
        details.append(heading);
        parent.append(details);
        return details;
      }
      const subject = { workspace: item.key };
      const [more, menu] = sectionMenu(`${item.label} folder menu`, (menu) => {
        const close = () => menuControllers.get(menu)?.close();
        const fresh = button("New chat here", "New chat here", "chat-list-menu-action");
        fresh.prepend(shapeIcon("plus")); fresh.onclick = () => { close(); newInFolder(item.path); };
        const explorer = button("Open in Explorer", "Open in Explorer", "chat-list-menu-action");
        explorer.prepend(shapeIcon("folder-open")); explorer.onclick = async () => {
          try { await openChatFolder(item.chats[0].id); close(); } catch (error) { report(error.message); }
        };
        menu.append(fresh, explorer);
        if (place === "recent") { const add = button("Add to category…", "Add this folder's chats to a category", "chat-list-menu-action"); add.dataset.menuReveal = ""; add.onclick = () => picker(menu, "", assign(subject, "")); menu.append(add); return; }
        const move = button("Move to category…", "Move this folder to another category", "chat-list-menu-action"); move.dataset.menuReveal = ""; move.onclick = () => picker(menu, place, assign(subject, place));
        const removal = button("Remove from category", "Remove this folder from the category", "chat-list-menu-action"); removal.onclick = () => { menuControllers.get(menu)?.close(); void assign(subject, place)({}); };
        menu.append(move, removal);
      });
      heading.append(tile, label, more, addChat);
      details.append(heading, menu); parent.append(details); return details;
    };
    const renderRow = (session, parent, place, standalone = false) => {
      const meta = (chatTree.chats || []).find((chat) => chat.id === session.id) || {};
      const status = chatState(session);
      const renaming = !!renameState && renameState.id === session.id && (renameState.place || "recent") === place;
      const signature = JSON.stringify([session.id, place, standalone, chatRowText(session), displayedName(session), status, session.permissions, session.id === store.selection.session_id, (meta.categories || []).join(","), renaming]);
      const openRun = run => {
        const entry = store.sessions[session.id]?.chat?.find(item => item.run_id === run);
        void openIndexedChat(session.id, entry?.key || "");
      };
      const existing = oldRows.get(`${place}|${session.id}`);
      const existingRename = !!existing?.querySelector(".agent-chat-rename-form");
      if (existing && existing.dataset.renderSignature === signature && existingRename === renaming) {
        existing._session = session; existing._meta = meta; oldRows.delete(`${place}|${session.id}`); parent.append(existing);
        const title = existing.querySelector(".chat-list-title");
        if (title) patchScheduleRobot(title, session.id, openRun);
        const menu = existing.querySelector(".chat-list-row-menu"), more = existing.querySelector(".chat-list-more");
        if (menu && more) menuControllers.set(menu, registerMenu(menu, { anchor: more, onClose: () => { existing.classList.remove("menu-open"); listMenuClosed(); } }));
        return existing;
      }
      const row = node("div", `chat-list-row ${session.id === store.selection.session_id ? "selected" : ""}${standalone ? " standalone" : ""}`); row.dataset.session = session.id; row.dataset.place = place;
      row.dataset.renderSignature = signature; row._session = session; row._meta = meta;
      row.draggable = !renaming && !store.replay;
      row.ondragstart = (event) => {
        if (!row.draggable) return;
        draggedChat = row._session.id;
        event.dataTransfer.effectAllowed = "move";
        event.dataTransfer.setData("application/x-agentb-chat", draggedChat);
      };
      row.ondragend = () => { draggedChat = ""; highlightFolder(null); };
      const name = button(optimisticNames.has(session.id) ? displayedName(session) : chatRowText(session), displayedName(session), "chat-list-name");

      if (status === "offline") { name.classList.add("offline"); name.setAttribute("aria-description", "Model unreachable"); }
      if (status === "running") name.setAttribute("aria-description", "Agent working");
      name.removeAttribute("title");
      const updateNameTitle = () => {
        const cut = name.scrollWidth > name.clientWidth;
        setAttr(name, "title", !row.classList.contains("menu-open") && cut ? displayedName(session) : "");
      };
      name.addEventListener("pointerenter", updateNameTitle);
      name.addEventListener("focus", updateNameTitle);
      const openRow = () => openIndexedChat(row._session.id, "", (error) => {
        listError = { kind: "chat", id: row._session.id, message: error.message };
        renderChatPanel();
      });
      name.onclick = openRow;
      row.onclick = event => { if(!event.target.closest("button,input,textarea,form,.shell-menu")) openRow(); };
      const more = button("⋮", `${displayedName(session)} menu`, "chat-list-more");
      more.removeAttribute("title");
      more.setAttribute("aria-label", `${displayedName(session)} menu`);
      const menu = node("div", "shell-menu chat-list-row-menu"); menu.hidden = true; menu._anchor = more;
      menuControllers.set(menu, registerMenu(menu, { anchor: more, onClose: () => { row.classList.remove("menu-open"); updateNameTitle(); listMenuClosed(); } }));
      more.onclick = (event) => {
        const session = row._session;
        event.stopPropagation();
        for (const open of chatList.querySelectorAll(".chat-list-row-menu")) if (open !== menu) menuControllers.get(open)?.close();
        menu.replaceChildren();
        const inCategory = place !== "recent";
        const pinned = (row._meta.categories || []).includes("pinned");
        const [renameLabel, pinLabel, moveLabel, removeLabel] = menuLabels(inCategory, pinned);
        const subject = { id: session.id };
        const actions = [];
        const folderMove = button("Move to folder…", "Move to folder…", "chat-list-menu-action");
        folderMove.dataset.menuReveal = "";
        folderMove.onclick = () => {
          const previous = menu.querySelector(".chat-list-workspace-choices");
          if (previous) return void previous.remove();
          const choices = node("div", "chat-list-move-choices chat-list-workspace-choices");
          const folders = new Map();
          const latest = arrangeChats(store.sessions, chatTree);
          for (const folder of [...latest.recentGroups, ...latest.categories.flatMap((category) => category.groups)]) {
            folders.set(folder.key, folder);
          }
          const source = (chatFolder(row._session).path || "").toLowerCase();
          for (const folder of folders.values()) {
            if ((folder.path || "").toLowerCase() === source) continue;
            const choice = button(folder.label, folder.label, "chat-list-menu-action");
            choice.onclick = () => { menuControllers.get(menu)?.close(); void moveChatWorkspace(row._session, folder, more); };
            choices.append(choice);
          }
          folderMove.after(choices);
          choices.querySelector("button")?.focus();
        };
        if (!store.replay) actions.push(folderMove);
        if (inCategory) {
          const move = button(moveLabel, moveLabel, "chat-list-menu-action"); move.dataset.menuReveal = ""; move.onclick = () => picker(menu, place, assign(subject, place));
          const removal = button(removeLabel, removeLabel, "chat-list-menu-action"); removal.onclick = () => { menuControllers.get(menu)?.close(); void assign(subject, place)({}); };
          actions.push(move, removal);
        } else {
          const add = button(moveLabel, moveLabel, "chat-list-menu-action"); add.dataset.menuReveal = ""; add.onclick = () => picker(menu, "", assign(subject, ""));
          actions.push(add);
        }
        const rename = button(renameLabel, renameLabel, "chat-list-menu-action"); rename.onclick = () => { menuControllers.get(menu)?.close(); beginRename(row, session); };
        const pin = button(pinLabel, pinLabel, "chat-list-menu-action");
        pin.prepend(shapeIcon("pin")); pin.onclick = () => { menuControllers.get(menu)?.close(); void assign(subject, pinned ? "pinned" : "")({ to: pinned ? "" : "pinned" }); };
        const archiveLabel = row._meta.archived ? "Unarchive" : "Archive";
        const archive = button(archiveLabel, archiveLabel, "chat-list-menu-action"); archive.onclick = () => { menuControllers.get(menu)?.close(); void act({ action:row._meta.archived ? "restore" : "archive", id:session.id }, false, { kind:"chat", id:session.id }); };
        const remove = button("Delete", "Delete", "chat-list-menu-action alarm"); remove.onclick = async () => { menuControllers.get(menu)?.close(); if (await requestConfirmation(DELETE_CHAT_QUESTION.say, { ...DELETE_CHAT_QUESTION, detail: scheduleDeleteMessage(session.id, DELETE_CHAT_QUESTION.message), anchor: more })) void deleteChat(session); };
        menu.append(rename, pin, ...actions, locationAction(session.id, openChatFolder, () => menuControllers.get(menu)?.close()), node("hr")); if (!chatWorking(session) && !session.pending_approval) menu.append(archive); menu.append(remove); row.classList.add("menu-open"); name.removeAttribute("title"); revealMenu(menu, more);
      };
      if (renaming) {
        row.append(renameEditor(session));
      } else {
        const title = node("div", "chat-list-title");
        if(session.permissions==="contained"){const icon=createAgentRobot(document,{place:"chat"});updateAgentRobot(icon,{state:"running",contained:true});title.append(icon);}
        if (status === "running") {
          const pulse = node("span", "chat-list-working chat-queued-state");
          pulse.setAttribute("aria-hidden", "true");
          pulse.append(node("i"), node("i"), node("i"));
          title.append(pulse);
        }
        title.append(name);
        patchScheduleRobot(title, session.id, openRun);
        row.append(title);
        if (status === "waiting") {
          const hint = node("span", "chat-list-needs");
          hint.textContent = "needs you";
          row.append(hint);
        }
        row.append(more, menu);
      }
      parent.append(row); oldRows.delete(`${place}|${session.id}`); return row;
    };
    const fill = (target, groups, place) => {
      const runningPaths = new Set();
      const folderPath = path => path.replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
      const running = item => item.chats?.some(chat => ["running", "stopping"].includes(chat.run?.status));
      for (const item of groups) {
        if (!item.path || !running(item)) continue;
        let path = folderPath(item.path);
        while (path) {
          runningPaths.add(path);
          const slash = path.lastIndexOf("/");
          path = slash < 0 ? "" : path.slice(0, slash);
        }
      }
      for (const item of groups) {
        if (item.kind === "chat") { renderRow(item.chat, target, place, true); continue; }
        const folder = folderRow(item, place, target);
        folder.classList.toggle("working", item.base ? !!running(item) : runningPaths.has(folderPath(item.path)));
        for (const chat of item.chats) renderRow(chat, folder, place);
      }
    };
    if (listMode) {
      const archived = new Set((chatTree.chats || []).filter(chat => chat.archived).map(chat => chat.id));
      for (const chat of Object.values(store.sessions).sort(recentFirst)) {
        if (chat.role !== "b") continue;
        if (listMode === "archived" ? archived.has(chat.id) :
          !archived.has(chat.id) && (chat.origin === "scheduled" || scheduleSummary(chat.id).count)) renderRow(chat, chatList, "recent", true);
      }
    } else {
      const recent = section("recent", "Recent", "clock", "recent");
      fill(recent, arranged.recentGroups, "recent");
    }
    for (const category of listMode ? [] : arranged.categories) {
      const extra = [];
      if (!category.pinned) {
        const [more, menu] = sectionMenu(`${category.name} category menu`, (menu) => {
          const rename = button("Rename category", "Rename category", "chat-list-menu-action"); rename.onclick = () => { menuControllers.get(menu)?.close(); beginFolderEdit({ mode: "rename", id: category.id, draft: category.name }); };
          const remove = button("Delete category", "Delete category; its chats stay", "chat-list-menu-action alarm"); remove.onclick = () => { menuControllers.get(menu)?.close(); void act({ action: "category-delete", category: category.id }); };
          menu.append(rename, remove);
        });
        extra.push(more, menu);
      }
      const group = section(`category:${category.id}`, category.name, category.pinned ? "pin" : "tag", category.id, extra);
      fill(group, category.groups, category.id);
    }
    chatList.append(viewAll);
    for (const error of chatList.querySelectorAll(".chat-list-row-error")) error.remove();
    if (listError) {
      const target = listError.kind === "chat" ? chatList.querySelector(`.chat-list-row[data-session="${CSS.escape(listError.id)}"]`) : chatList.querySelector(`.chat-list-folder[data-folder="${CSS.escape(listError.path)}"]`);
      if (target) { const error = node("div", "chat-list-row-error"); error.textContent = listError.message; if (listError.kind === "folder") target.querySelector(":scope > summary")?.append(error); else target.append(error); }
    }
    if (listNotice) {
      const status = node("div", "chat-list-delete-result");
      status.setAttribute("role", "status");
      status.textContent = listNotice;
      chatList.prepend(status);
    }
    chatList.scrollTop = scrollTop;
    applyPanel();
    chatsWindow.refresh();
    if (!chatTreeLoaded) void refreshChatTree();
  }

  function refreshChatTree() {
    if (chatTreeRefresh) return chatTreeRefresh;
    chatTreeLoaded = true;
    chatTreeRefresh = api("/api/chats/tree", undefined, "GET")
      .then((value) => { chatTree = value; chatTreeReady = true; renderChatPanel(); })
      .catch(() => { chatTreeLoaded = false; })
      .finally(() => { chatTreeRefresh = null; });
    return chatTreeRefresh;
  }

  let chatOpenRequest = 0;
  async function openIndexedChat(id, entryKey, reportFailure) {
    const session = store.sessions[id];
    if (!session) return;
    const request = ++chatOpenRequest;
    const from = store.selection;
    const isCurrent = () => request === chatOpenRequest && from === store.selection;
    const showChat = () => {
      if (!isCurrent()) return;
      if (page !== "chat") return openSide("agent_b", id, "chat");
      setSelection("agent_b", id, { deferHistory: Boolean(entryKey && options.openMessage) });
      if (entryKey) void options.openMessage?.(id, entryKey);
      render();
    };
    const show = () => {
      if (document.body.classList.contains("settings-open")) {
        document.dispatchEvent(new CustomEvent("settings.close", { detail: { surface: "chat", after: showChat } }));
      } else showChat();
    };
    try {
      if (session.closed) {
        await api(`/api/sessions/${encodeURIComponent(id)}/reopen`, {});
        // Reopening belongs to the clicked chat even if selection has moved.
        if (store.sessions[id]) store.sessions[id] = { ...store.sessions[id], closed: false };
        if (!isCurrent()) { render(); return; }
        const snapshot = await api(`/api/state?session=${encodeURIComponent(id)}`, undefined, "GET");
        if (!isCurrent()) return;
        reduce({ type: "snapshot", data: snapshot });
      }
      if (isCurrent()) show();
    } catch (error) {
      if (!isCurrent()) return;
      if (reportFailure) reportFailure(error);
      else report(error.message);
    }
  }

  async function deleteIndexedChat(id) {
    const result = await api(`/api/sessions/${encodeURIComponent(id)}`, undefined, "DELETE");
    const warning = deletionWarning(result);
    if (warning) listNotice = warning;
    reduce({ type:"snapshot", data:await api("/api/state", undefined, "GET") });
    chatTree = await api("/api/chats/tree", undefined, "GET"); chatTreeReady = true;
    if (store.selection.session_id === id) { const next = Object.values(store.sessions).filter((chat) => chat.id !== id).sort((a,b) => Date.parse(b.last_activity || b.created_at || 0)-Date.parse(a.last_activity || a.created_at || 0))[0]; setSelection("agent_b", next?.id || ""); }
    renderChatPanel();
  }

  function beginRename(row, session) {
    const value = displayedName(session);
    renameState = { id: session.id, place: row.dataset.place || "recent", old: value, draft: value, start: 0, end: value.length, focused: true };
    const state = row.querySelector(".chat-list-state");
    row.replaceChildren(...[state, renameEditor(session)].filter(Boolean));
    const input = row.querySelector(".agent-chat-rename-input");
    input?.focus();
    input?.setSelectionRange(0, value.length);
  }

  function beginFolderEdit(next) {
    folderEditState = next;
    renderChatPanel();
  }

  async function finishFolderEdit(save) {
    const state = folderEditState; if (!state) return; const name = state.draft.trim(); folderEditState = null;
    if (!save || !name) return void renderChatPanel();
    if (state.mode === "rename") await actFolder({ action: "category-rename", category: state.id, name }, null);
    else await actFolder({ action: "category-create", name }, null);
  }

  async function actFolder(body, target) {
    listError = null;
    try { chatTree = await api("/api/chats/tree", body); chatTreeReady = true; renderChatPanel(); }
    catch (error) { listError = { ...target, message: error.message }; renderChatPanel(); }
  }

  function renameEditor(session) {
    const editor = node("form", "agent-chat-rename-form");
    const input = document.createElement("input");
    input.className = "agent-chat-rename-input";
    input.value = renameState.draft;
    input.setAttribute("aria-label", "Chat name");
    input.addEventListener("input", () => { if (renameState?.id === session.id) renameState.draft = input.value; });
    input.addEventListener("keydown", (event) => {
      if (event.key !== "Escape") return;
      event.preventDefault(); event.stopPropagation(); void finishRename(false);
    });
    editor.append(input);
    editor.onsubmit = async (event) => {
      event.preventDefault();
      await finishRename(true);
    };
    requestAnimationFrame(() => {
      if (renameState?.id !== session.id || !input.isConnected) return;
      input.focus();
      input.setSelectionRange(renameState.start, renameState.end);
    });
    return editor;
  }

  async function finishRename(save) {
    const state = renameState;
    if (!state) return;
    const label = state.draft.trim();
    renameState = null;
    if (!save || !label) return void renderChatPanel();
    optimisticNames.set(state.id, label);
    render();
    try {
      await api(`/api/sessions/${encodeURIComponent(state.id)}`, { label });
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
      optimisticNames.delete(state.id);
      render();
    } catch (error) {
      optimisticNames.delete(state.id);
      render();
      listError = { kind: "chat", id: state.id, message: error.message };
      renderChatPanel();
    }
  }

  document.addEventListener("pointerdown", (event) => {
    if (folderEditState && !event.target.closest(".chat-list-folder-editor")) void finishFolderEdit(true);
    if (!renameState || event.target.closest(`.chat-list-row[data-session="${CSS.escape(renameState.id)}"] .agent-chat-rename-form`)) return;
    void finishRename(true);
  }, true);

  function deletionWarning(result) {
    const message = result.message || "";
    return /^Deleted \d+ chats?$/.test(message) ? "" : message;
  }

  async function deleteChat(session) {
    listError = null;
    listNotice = "";
    const wasSelected = store.selection.session_id === session.id;
    try {
      const result = await api(`/api/sessions/${encodeURIComponent(session.id)}`, undefined, "DELETE");
      listNotice = deletionWarning(result);
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
      if (wasSelected) {
        const next = Object.values(store.sessions).filter((chat) => chat.id !== session.id).sort((a, b) => Date.parse(b.last_activity || b.created_at || 0) - Date.parse(a.last_activity || a.created_at || 0))[0];
        setSelection("agent_b", next?.id || "");
      }
      renderChatPanel();
    } catch (error) { listError = { kind: "chat", id: session.id, message: error.message }; renderChatPanel(); }
  }

  // the menu opens AT THE POINTER when there is one, and at the
  // anchor otherwise (the `+` menu has no pointer of its own). Measured before
  // the change, a right-click 41 px into the tab put the menu's left edge 41 px
  // to the left of the pointer, because it was placed at the tab. It is still
  // clamped into the window, which the edge measurement confirms.
  function revealMenu(menu, anchor, point = null) {
    menuControllers.get(menu)?.open();
    const anchorRect = anchor.getBoundingClientRect();
    const menuRect = menu.getBoundingClientRect();
    const left = point ? point.x : anchorRect.left;
    const top = point ? point.y : menu === connectionMenu && anchorRect.bottom + menuRect.height > innerHeight - 8
      ? anchorRect.top - menuRect.height : anchorRect.bottom;
    menu.style.left = `${Math.max(8, Math.min(left, innerWidth - menuRect.width - 8))}px`;
    menu.style.right = "auto";
    menu.style.top = `${Math.max(8, Math.min(top, innerHeight - menuRect.height - 8))}px`;
  }

  // item 34b check 5: an open chat with no turn yet is the new chat; asking for
  // another does nothing — no new session, no focus move, no redraw.
  function createChat(agentID = "agent_b", configured = null, folder) {
    // a folder chosen while another chat is being made gets its own chat after it
    if (creatingChat && folder !== undefined && folderKey(folder) !== creatingFolder) return creatingChat.then(() => createChat(agentID, configured, folder));
    if (!creatingChat) {
      creatingFolder = folder ? folderKey(folder) : "";
      creatingChat = choosingAgent.then(() => openNewChat(agentID, configured, folder)).finally(() => { creatingChat = null; });
    }
    return creatingChat;
  }

  async function openNewChat(agentID, configured, folder) {
    const source = store.sessions[store.selection.session_id] || null;
    if (!configured && !startupAgentID && source?.role === "b" && isUnstartedChat(source) && (folder === undefined || folderKey(chatFolder(source).path) === folderKey(folder))) return source;
    try {
      const configuredID = configured ? agentKey(configured) : startupAgentID || pendingSessionAgents.get(source?.id) || agentKey(configuredAgent(source));
      const agentRecord = configured || (store.config.agents || []).find(value => agentKey(value) === (configuredID || agentID));
      // item 3bz: a new chat starts on the default of its agent; an agent with no model asks for one
      const connectionID = chosenModel || agentModels(agentRecord).preferred;
      if (!connectionID) {
        newChatAsk = { agent: agentRecord, agentID, configured, folder };
        renderConnectionMenu();
        revealMenu(connectionMenu, sessionHeading);
        sessionHeading.setAttribute("aria-expanded", "true");
        return null;
      }
      const body = { agent_id: configuredID || agentID };
      if (chosenModel || configured || startupAgentID) body.connection_id = connectionID;
      if (folder) body.folder = folder;
      listNotice = "";
      const result = await api("/api/sessions", body);
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
      startupAgentID = "";
      chosenModel = "";
      newRecentChatID = result.session.id;
      setSelection(agentID, result.session.id);
      render();
      return store.sessions[result.session.id] || result.session;
    } catch (error) {
      if (page === "chat") { listNotice = error.message; renderChatPanel(); }
      else report(error.message);
    }
    return null;
  }

  function render(renderPanel = true) {
    windowControls.hidden = !!store.headless;
    const session = store.sessions[store.selection.session_id];
    const pendingAgent = pendingSessionAgents.get(session?.id);
    if (pendingAgent && session?.agent_id === pendingAgent) pendingSessionAgents.delete(session.id);
    const robot = appRobotStatus(store.sessions, store.selection.session_id);
    updateAgentRobot(appRobot, { state: robot.state, label: robot.label });
    // the window's own title. The overlay could not be made
    // to activate - measured on Edge 153 under --app= and with no unattended
    // way to install the app - so the system strip stays, and the least it can
    // do is say which chat is in the window instead of naming the connection,
    // which the header beside the tab strip already says.
    const title = session ? `agent_b - ${displayedName(session)}` : "agent_b";
    document.title = title;
    const name = session ? displayedName(session) : "";
    if (chatTitle.textContent !== name) chatTitle.textContent = name;
    if (title !== nativeWindowTitle && globalThis.chrome?.webview) {
      nativeWindowTitle = title;
      void api("/api/host-window", { action: "title", title }).catch(() => {});
    }
    fitTitleOnce(`${title}\n${panel.hidden}`);
    const nextAgent = !session ? configuredAgent(null) : null;
    const nextConnection = nextAgent ? connectionsList().find(connection=>connection.id===(chosenModel || agentModels(nextAgent).preferred)) : null;
    const visibleConnection = session?.connection_id || nextConnection?.id || "";
    if (visibleConnection !== lampConnection) { lampConnection = visibleConnection; scheduleLamp(); }
    const health = connectionHealth(store, visibleConnection);
    // Kept in the layout whether shown or not, so the shell measures the same on
    // every surface (the chat and Settings over it).
    setProperty(sessionLamp.style, "visibility", session || nextConnection ? "" : "hidden");
    if (sessionLamp.dataset.state !== health.lamp) sessionLamp.dataset.state = health.lamp;
    setProperty(sessionLamp, "title", health.word);
	const notRunnableReason = String(session?.not_runnable_reason || "").trim();
    const nextModel = String(nextConnection?.model || "").trim().split(/[\\/]/).pop() || "not tested";
    const heading = session ? `${sessionTitle(session)}${pendingSessionAgents.has(session.id) ? " · next run" : ""}` : nextAgent?.name || "Choose agent";
	const state = session ? (session.runnable === false ? "not_runnable" : "named") : "no_chat";
	const reason = state === "not_runnable" ? headerReasonCode(notRunnableReason) : "none";
	const telemetry = `${state}:${reason}`;
	if (telemetry !== headerTelemetry) {
		headerTelemetry = telemetry;
		void api("/api/header-state", { state, reason_code: reason }).catch(() => {});
	}
    setProperty(agentLabel, "textContent", heading);
    showRan();
    const modelText = chatModel(session, agentModels(session ? configuredAgent(session) : nextAgent).preferred).text;
    setProperty(modelLabel, "textContent", modelText);
    setAttr(sessionHeading, "aria-label", `Agent · ${heading} · ${modelText}`);
    setProperty(sessionHeading, "title", notRunnableReason || (nextConnection ? `${heading} · ${nextModel}` : heading));
    setProperty(sessionHeading, "disabled", !!store.replay || session?.owner === "phone" || !!session?.read_only_history);
    if (renderPanel) renderChatPanel();
    options.syncLocation?.(page);
  }

  if (!store.loaded) {
    void api("/api/agents", undefined, "GET").then(({ agents }) => {
      if (store.loaded || !Array.isArray(agents)) return;
      store.config.agents = agents;
      if (!connectionMenu.hidden) renderConnectionMenu();
      render(false);
    }).catch(() => {}); // The normal startup snapshot also carries the list.
  }
  watchSchedules(renderChatPanel);
  connectSchedules(api, subscribe);
  subscribe((_state, event) => {
    if (event.type === "selection.changed" && store.selection.session_id && store.selection.session_id !== newRecentChatID) {
      newRecentChatID = "";
    }
    if (event.type === "chat.list.patch") {
      if (event.data?.operation === "activity") renderChatPanel();
      else void refreshChatTree();
      return;
    }
    // Stream text and reasoning patches redraw the transcript, never the
    // bounded chat list. A row redraw is needed only when one of its own
    // visible fields can have changed.
    if (event.type === "projection.patch") {
      const operations = event.data?.operations || [];
      // item 346: a changed working folder regroups the chat wherever it shows
      if (operations.some((operation) => /^\/(workspace|workspace_dir|scratch)$/.test(operation.path))) void refreshChatTree();
      const panelChanged = operations.some((operation) => /^\/(label|closed|last_activity|model_unreachable|pending_approval|workspace_dir|scratch|run(?:\/status)?)$/.test(operation.path));
      render(panelChanged);
      return;
    }
    render();
  });
  return {
    render,
    report,
    setPage(next) {
      page = next;
      root.dataset.page = next;
      applyPanel();
      // an in-page surface change moves the selection with it.
      const surface = surfaceForPage(next, store.selection.session_id);
      if (surface && surface.kind !== "chat") setSurface(surface);
      render();
    },
    pendingNewChat: folder => creatingChat || (startupAgentID ? createChat("agent_b", null, folder) : null),
    newChat(folder) {
      if (!store.replay) return createChat("agent_b", null, folder);
      return Promise.resolve(null);
    },
    refreshChats: refreshChatTree,
  };
}

function headerReasonCode(reason = "") {
	if (!reason) return "missing_reason";
	if (reason.includes("no connection")) return "no_connection";
	if (reason.includes("no longer exists")) return "missing_connection";
	if (reason.includes("folder is missing")) return "missing_workspace";
	if (reason.includes("folder is unavailable")) return "workspace_unavailable";
	if (reason.includes("base_url")) return "missing_endpoint";
	if (reason.includes("model")) return "missing_model";
	return "other";
}

function node(tag, className) {
  const value = document.createElement(tag);
  value.className = className;
  return value;
}
function button(text, title, className) {
  const value = node("button", className);
  value.type = "button";
  value.textContent = text;
  // item 363: a tooltip that repeats the button's own words is no tooltip
  if (title && title !== text) value.title = title;
  return value;
}
function iconButton(kind, title, className) {
  const value = button("", title, className);
  value.setAttribute("aria-label", title);
  if (kind === "clock") { value.append(createTimerIcon()); return value; }
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const paths = iconPaths[kind] || (kind === "folder-plus"
    ? ["M3.5 6.5h6l2 2h9v10h-17z", "M12 11v5M9.5 13.5h5"]
	: kind === "page-plus" ? ["M5 3.5h9l5 5v12H5zM14 3.5v5h5", "M12 11v6M9 14h6"]
	: kind === "menu" ? ["M4 6h16M4 12h16M4 18h16"]
	: kind === "plus" ? ["M12 5v14M5 12h14"]
    : kind === "chevron" ? ["M7 10l5 5 5-5"]
    : kind === "search" ? ["M17 17l3 3", "M15.5 15.5a6 6 0 1 1 0-9 6 6 0 0 1 0 9"]
    : ["M5 19l3.5-.8L19 6.7 16.3 4 5.8 15.5z", "M14.8 5.5l2.7 2.7"]);
  for (const shape of paths) {
    const path = document.createElementNS("http://www.w3.org/2000/svg", "path");
    path.setAttribute("d", shape);
    svg.append(path);
  }
  value.append(svg);
  return value;
}
// Item 346: the chat list's line icons on the shell's 24-unit grid, one stroke
// weight; the folder is the same silhouette as the one below the composer.
const iconPaths = {
  plus: ["M12 5v14M5 12h14"],
  archive: ["M4 5h16v4H4zM6 9v10h12V9M10 13h4"],
  pin: ["M9 3.5h6M10 3.5v6l-3 3.5h10l-3-3.5v-6", "M12 13v7.5"],
  tag: ["M3.5 4h8.5l8.5 8.5-8 8-9-9z", "M8 7.5h.01"],
  "tag-plus": ["M3.5 4h7l8 8-7 7-8-8z", "M7.5 7.5h.01", "M19 2.5v5M16.5 5h5"],
  folder: ["M3.5 6.5h6l2 2h9v10h-17z"],
  "folder-open": ["M3.5 18.5v-12h6l2 2h7v2.5", "M3.5 18.5l2.5-8h15l-2.5 8z"],
  bubble: ["M4.5 5.5h15v10h-9l-4 3.5v-3.5h-2z"],
};
function shapeIcon(kind) {
  const svg = kind === "clock" ? createTimerIcon() : document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24"); svg.setAttribute("aria-hidden", "true"); svg.setAttribute("class", `chat-list-icon icon-${kind}`);
  for (const shape of iconPaths[kind] || []) { const path = document.createElementNS("http://www.w3.org/2000/svg", "path"); path.setAttribute("d", shape); svg.append(path); }
  return svg;
}
function setAttr(node, name, value) {
  if (node.getAttribute(name) !== value) node.setAttribute(name, value);
}
function setOptionalAttr(node, name, value) {
  if (value) setAttr(node, name, value);
  else if (node.hasAttribute(name)) node.removeAttribute(name);
}
function setProperty(node, name, value) {
  if (node[name] !== value) node[name] = value;
}
function reconcileNodes(parent, nodes) {
  const wanted = new Set(nodes);
  for (const child of [...parent.children]) if (!wanted.has(child)) child.remove();
  let cursor = parent.firstElementChild;
  for (const node of nodes) {
    if (node === cursor) cursor = cursor.nextElementSibling;
    else parent.insertBefore(node, cursor);
  }
}
function escapeHTML(value) {
  return String(value).replace(/[&<>"']/g, (character) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[character]);
}
