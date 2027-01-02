import { installChatMotion } from "./chat-motion.js";
import { createFinishedFiles } from "./finished-files.js";
import { api, reduce, setSelection, setSurface, store, subscribe } from "./bus.js";
import { appRobotActivity, appRobotStatus, chatName, chatRowText, chatWaitKind, isRunning, isUnstartedChat, sessionTitle } from "./chat-lifecycle.js";
import { addAttentionBadge, attentionKind } from "./chat-attention.js";
import { installUIErrorRelay } from "./ui-error-relay.js";
import { installPageHealth } from "./page-health.js";
import { requestNavigation } from "./navigation-guard.js";
import { surfaceForPage } from "./surfaces.js";
import { connectionHealth } from "./settings-connections.js";
import { beginNavigation } from "./navigation-telemetry.js";
import { arrangeChats, chatFolder, hasChatActivity, locationAction, menuLabels, panelDrag, positionByActivity, recentFirst } from "./chat-list.js";
import { createFolderIcon, createListIcon, setFolderIconOpen } from "./folder-icon.js";
import { DEFAULT_FOLDER, folderKey, folderLabel } from "./folder-path.js";
import { registerMenu } from "./menu-behavior.js";
import { openCard, requestConfirmation } from "./card.js";
import { createAppMenus } from "./app-menus.js";
import "./app-close.js";
import { createAgentRobot, updateAgentRobot } from "./agent-robot.js";
import { createChatsWindow, DELETE_CHAT_QUESTION } from "./chats-window.js";
import { createCaptureReview } from "./captures.js";
import { connectSchedules, createTimerIcon, patchScheduleRobot, finishedDeleteMessage, scheduleDeleteMessage, scheduleSummary, watchSchedules } from "./chat-schedules.js";
import { agentKey, assignedConnection, modelChoice } from "./panel-lifetime.js";
import { mountAccountJoin } from "./settings-account.js";
import { agentNetworkUnseen, onAgentNetwork, refreshAgentNetworkBadge } from "./agent-network.js";
import { remoteWindow, selectWindow } from "./desktop-window.js";
import { desktopEnabled, desktopMachineView, refreshDesktopMachines } from "./desktop-machines.js";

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
  let resolution, appliedScale;
  const sync = () => {
    if (resolution?.matches && appliedScale === window.devicePixelRatio) return;
    resolution?.removeEventListener("change",sync);
    const scale = window.devicePixelRatio || 1;
    appliedScale = scale;
    document.documentElement.style.setProperty("--header-scale",String(initialScale/scale));
    document.documentElement.style.setProperty("--device-scale", String(scale));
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
  const patchRobotBadge = addAttentionBadge(appRobot);
  const watchEye = node("span", "phone-watch-eye");
  watchEye.title = "A phone is watching this screen";
  watchEye.hidden = true;
  watchEye.innerHTML = '<svg viewBox="0 0 18 18" aria-hidden="true"><path d="M1 9Q9 -2 17 9Q9 20 1 9Z" fill="none" stroke="currentColor" stroke-width="1.8"/><circle cx="9" cy="9" r="3" fill="currentColor"/></svg>';
  appRobot.append(watchEye);
  const hand = node("span", "phone-watch-eye phone-touch-hand");
  hand.title = "Your phone is controlling this PC";
  hand.hidden = true;
  hand.innerHTML = '<svg viewBox="0 0 20 20" aria-hidden="true"><path fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" d="M7 11V4.3a1.3 1.3 0 0 1 2.6 0V9m0-.3a1.25 1.25 0 0 1 2.5 0v.9m0-.3a1.2 1.2 0 0 1 2.4 0v.9a1.15 1.15 0 0 1 2.3 0v3.1c0 2.7-1.8 4.7-4.6 4.7-2.3 0-3.5-.9-4.6-2.7L4.3 12a1.25 1.25 0 0 1 2-1.4L7 11.5"/></svg>';
  appRobot.append(hand);
  const touchNotice = node("span", "phone-touch-notice");
  touchNotice.setAttribute("role", "status");
  touchNotice.hidden = true;
  touchNotice.textContent = hand.title;
  let eyeTimer, noticeTimer;
  window.addEventListener("agentb-touch", ({ detail }) => {
    if (!store.phone_watching) return;
    hand.hidden = false;
    watchEye.hidden = true;
    clearTimeout(eyeTimer);
    eyeTimer = setTimeout(() => { hand.hidden = true; watchEye.hidden = !store.phone_watching; }, 1800);
    if (detail.first) {
      touchNotice.hidden = false;
      clearTimeout(noticeTimer);
      noticeTimer = setTimeout(() => { touchNotice.hidden = true; }, 4200);
    }
  });
  const windowTitle = node("span", "shell-window-title");
  // item 36g: the robot head stays first (his ruling, 2026-10-07); File, Edit and Help
  // follow it (34b check 1) where the product name was, then the chat's title
  const chatTitle = node("span", "shell-chat-title");
  const jobLink = node("button", "job-parent");
  jobLink.hidden = true;
  windowTitle.append(chatTitle,jobLink);
  const mobileJob = node("div", "mobile-job-title");
  const mobileName = node("strong",""), mobileLink = node("button","job-parent");
  mobileJob.append(mobileName,mobileLink);
  mobileJob.hidden = true;
  document.getElementById("chat-log")?.before(mobileJob);
  const menubar = createAppMenus(document, {
    newChat: () => void createChat("agent_b"),
    viewAll: () => chatsWindow.open(),
    notice: (message) => report(message),
    settings: (section) => {
      beginNavigation({ kind: "settings", from: page, to: "settings", fullDocument: false, chatID: store.active, mutationToken: store.mutation_token });
      document.dispatchEvent(new CustomEvent("settings.open", { detail: section ? { section } : undefined }));
    },
  });
  left.append(appRobot, menubar, windowTitle);
  const listAction = (kind, title, extraClass = "") => {
    const control = button("", title, "chat-list-primary-action");
    if (extraClass) control.classList.add(extraClass);
    control.setAttribute("aria-label", title);
    control.append(createListIcon(kind));
    return control;
  };
  const newChatButton = listAction("new", "New chat", "chat-list-new");
  const searchChatsButton = listAction("search", "Search chats", "chat-list-search");
  const scheduledChats = listAction("scheduled", "Scheduled chats");
  const archivedChats = listAction("archived", "Archived chats");
  const captureButton = listAction("workflows", "Workflows", "chat-list-captures");
  captureButton.hidden = true;
  if (page === "chat" && !store.replay) {
    const captures = createCaptureReview(captureButton);
    subscribe((_state, event) => {
      if (event.type === "snapshot" || event.type === "config.changed") captures.refreshBadge();
    });
    window.addEventListener("agentb-capture-review", (event) => {
      captures.refreshBadge();
      void captures.changed(event.detail);
    });
  }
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
  const listActions = node("div", "chat-list-top-actions");
  listActions.append(newChatButton, searchChatsButton, scheduledChats, archivedChats);
  if (page === "chat") listActions.append(captureButton);
  const menuControllers = new WeakMap();
  const newInFolder = path => { finished?.close(); void createChat("agent_b", null, path); };
  newChatButton.onclick = () => newInFolder("");
  let chatTree = { folders: [], chats: [] };
  let chatTreeLoaded = false;
  let chatTreeReady = false;
  let chatTreeRefresh = null;
  let nativeWindowTitle = "";
  let renameState = null;
  let listError = null;
  let listNotice = "";
  let newRecentChatID = "";
  let listTop = null;
  const optimisticNames = new Map();
  const displayedName = (session) => optimisticNames.get(session.id) || chatName(session);
  const chatInstructions = remoteWindow ? null : (session_id, instructions) => api("/api/open-folder/chat", {session_id, instructions});
  const openChatFolder = session_id => api("/api/open-folder/chat", {session_id});
  const chatsWindow = createChatsWindow({
    openChatFolder, chatInstructions,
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
    const box = document.querySelector(".chat-input-wrap");
    const composer = document.getElementById("chat-composer");
    const updateEtching = () => {
      const rect = box?.getBoundingClientRect();
      let cut = "none";
      if (rect?.height && box.checkVisibility({ visibilityProperty: true })) {
        const { left, right, top, bottom } = rect;
        const r = Math.min(parseFloat(getComputedStyle(box).borderTopLeftRadius) || 0, rect.height / 2, rect.width / 2);
        cut = `path(evenodd, "M0 0H${innerWidth}V${innerHeight}H0Z M${left+r} ${top}H${right-r}Q${right} ${top} ${right} ${top+r}V${bottom-r}Q${right} ${bottom} ${right-r} ${bottom}H${left+r}Q${left} ${bottom} ${left} ${bottom-r}V${top+r}Q${left} ${top} ${left+r} ${top}Z")`;
      }
      document.body.style.setProperty("--etch-cut", cut);
    };
    new ResizeObserver(() => {
      chatPanel.classList.toggle("has-scrollbar", chatList.offsetWidth > chatList.clientWidth);
    }).observe(chatList);
    const observer = new ResizeObserver(updateEtching);
    for (const target of [box, composer, chatPanel, document.body]) if (target) observer.observe(target);
    new MutationObserver(updateEtching).observe(document.body, { attributes: true, attributeFilter: ["class"] });
  }

  const panelKey = "agentb.chat-list";
  let panel = { width: 240, hidden: false, closedGroups: [] };
  try { panel = { ...panel, ...JSON.parse(localStorage.getItem(panelKey) || "{}") }; } catch {}
  if (!Array.isArray(panel.closedGroups)) panel.closedGroups = [];
  const savePanel = () => { try { localStorage.setItem(panelKey, JSON.stringify(panel)); } catch {} };
  if (panel.closedGroups.includes("recent")) {
    panel.closedGroups = panel.closedGroups.filter(key => key !== "recent");
    savePanel();
  }
  const applyPanel = () => {
    document.documentElement.style.setProperty("--chat-list-width", `${panel.width}px`);
    document.body.classList.toggle("chat-list-hidden", panel.hidden);
    document.body.classList.toggle("chat-list-visible", !panel.hidden && page === "chat");
    chatPanel.hidden = panel.hidden || page !== "chat";
    panelHandle.hidden = !panel.hidden || page !== "chat";
    if (panel.hidden && page === "chat") menubar.after(listActions);
    else if (listTop?.isConnected && listActions.parentNode !== listTop) listTop.prepend(listActions);
  };
  let restorePanel = false;
  const finished = page === "chat" && !store.replay ? createFinishedFiles(api, chatList, open => {
    if (open && innerWidth < 680 && !panel.hidden) { restorePanel = true; panel.hidden = true; applyPanel(); }
    if (!open && restorePanel) { restorePanel = false; panel.hidden = false; applyPanel(); }
  }) : null;
  const resizePanel = (handle) => handle.addEventListener("pointerdown", (event) => {
    if (event.button !== 0) return;
    event.preventDefault();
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
  const syncPageMotion = () => document.documentElement.toggleAttribute("data-page-hidden", document.hidden);
  syncPageMotion();
  installChatMotion();
  document.addEventListener("visibilitychange", syncPageMotion);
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
      if (!store.replay && (remoteWindow || desktopEnabled())) {
        void refreshDesktopMachines().then(() => {
          render(false);
          if (!connectionMenu.hidden) renderConnectionMenu();
        }).catch(error => report(error.message));
      }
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
  if (remoteWindow) {
    // Always reachable, even before the host's first snapshot or after removal.
    const back = button("← This machine", "Return to this machine", "shell-session-title");
    back.onclick = () => switchMachine(null);
    right.append(back);
  }
  right.append(windowControls);
  document.body.append(connectionMenu);
  root.append(left, right);
  document.body.append(touchNotice);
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

  let switching = false;
  async function switchMachine(machine) {
    if (switching) return;
    switching = true;
    try {
      const next = machine ? await api("/api/broker/desktop/open", { id: machine.id }) : null;
      selectWindow(next);
      if (!requestNavigation({ kind: "flip", from: page, to: "chat", fullDocument: true, chatID: "", mutationToken: store.mutation_token }, "/chat?setup=skip")) {
        selectWindow(remoteWindow);
        return;
      }
      if (remoteWindow) void api("/api/broker/desktop/close", { handle: remoteWindow.handle }, "POST", { keepalive: true }).catch(() => {});
    } catch (error) {
      selectWindow(remoteWindow);
      report(error.message);
    } finally { switching = false; }
  }
  function shownMachine() {
    const directory = desktopMachineView();
    return remoteWindow || (desktopEnabled() && directory.machines?.find(m => m.id === directory.current));
  }
  subscribe((_state, event) => {
    if (store.replay || !["snapshot", "config.changed"].includes(event.type)) return;
    if (!connectionMenu.hidden) {
      renderConnectionMenu();
      revealMenu(connectionMenu, sessionHeading);
    }
    if (remoteWindow || desktopEnabled()) void refreshDesktopMachines().then(() => render(false)).catch(() => {});
  });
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
    const directory = desktopMachineView();
    const machines = remoteWindow || desktopEnabled() ? directory : {};
    if (machines.state === "ready") {
      heading("Your machines");
      for (const machine of machines.machines || []) {
        const own = machine.id === machines.current;
        const selected = machine.id === (remoteWindow?.id || machines.current);
        const detail = own ? "This machine" : selected && machines.route || (machine.online ? "Online" : "Offline");
        const item = row(machine.name, detail, machine.name, selected);
        item.disabled = selected || !own && !machine.online;
        item.onclick = () => switchMachine(own ? null : machine);
      }
    }
    const currentID = session?.agent_id || store.selection.agent_id;
    const shown = shownMachine();
    if (shown) heading("Agent on " + shown.name);
    else heading("Agent");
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
      const value = row(name, "", choice.fullName || "Choose a model", id === using);
      const marks = value.querySelector(".shell-connection-model");
      const mark = (symbol, label, column) => {
        const icon = node("span", "shell-model-mark");
        icon.textContent = symbol;
        icon.title = label;
        icon.setAttribute("role", "img");
        icon.setAttribute("aria-label", label);
        icon.style.gridColumn = column;
        marks.append(icon);
      };
      if (id === preferred) mark("★", "This agent's usual model", "1");
      if (id === using) mark("✓", "In use", "2");
      value.dataset.model = id;
      value.onclick = async () => {
        try {
          const current = store.sessions[store.selection.session_id];
          if (newChatAsk) {
            const ask = newChatAsk;
            chosenModel = id;
            menuControllers.get(connectionMenu).close();
            return void createChat(ask.agentID, ask.configured, ask.folder, ask.onFolderIssue);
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
  let openListMenu = null;
  let updateListChat = () => {};
  let draggedChat = "";
  let dropHeading = null;
  let folderMoveOpen = false;
  function highlightFolder(heading) {
    dropHeading?.classList.remove("chat-list-drop-target");
    dropHeading = heading;
    dropHeading?.classList.add("chat-list-drop-target");
  }
  async function moveChatWorkspace(session, folder, anchor, bindDraft = false, inlineError = null) {
    if (!session || folderMoveOpen || store.replay) return;
    if (folderKey(chatFolder(session).path) === folderKey(folder.path)) {
      if (inlineError) {
        if (isUnstartedChat(session)) newRecentChatID = session.id;
        expandChatFolder(folder.path);
        await rememberWorkspace(session, inlineError);
        renderChatPanel();
      }
      return;
    }
    folderMoveOpen = true;
    const body = { id: session.id, workspace: folder.base ? "" : folder.key };
    function showIssue(issue, locations = []) {
      if (inlineError) {
        inlineError(issue);
        if (!locations.length) { folderMoveOpen = false; return; }
      }
      const card = openCard(document, {
        trigger: anchor, who: "agent_b noticed", say: issue,
        box: locations.length ? { text: locations.join("\n") } : null,
        actions: [{ label: "Close", run: () => card.close() }],
        onClose: () => { folderMoveOpen = false; },
      });
    }
    try {
      if (folder.issue && inlineError) { showIssue(folder.issue); return; }
      if (bindDraft && isUnstartedChat(session)) {
        const result = await api("/api/chats/tree", { ...body, action: "workspace-bind" });
        if (result.issue) return showIssue(result.issue);
        if (store.selection.session_id === session.id) newRecentChatID = session.id;
        expandChatFolder(folder.path);
        reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
        await refreshChatTree();
        if (inlineError) await rememberWorkspace(store.sessions[session.id], inlineError);
        folderMoveOpen = false;
        return;
      }
      const preview = await api("/api/chats/tree", { ...body, action: "workspace-move-preview" });
      if (preview.same) { folderMoveOpen = false; return; }
      if (preview.issue) return showIssue(preview.issue);
      const files = (preview.preview || []).map((entry) => entry.from);
      const renames = new Map((preview.renames || []).map((entry) => [entry.from, entry.to]));
      const lines = [...files.filter((name) => !renames.has(name)), ...Array.from(renames, ([from, to]) => `${from} → ${to}`)];
      const detail = {
        rows: [["From", preview.from_default ? DEFAULT_FOLDER : folderLabel(preview.from)], ["To", preview.to_default ? DEFAULT_FOLDER : folder.label], ["Files", preview.count], ["Size", `${preview.bytes.toLocaleString()} bytes`]],
        text: lines.join("\n"),
        note: preview.from_default ? "" : "Files stay in the original project folder.",
      };
      if (!await requestConfirmation(`Move ${preview.name || displayedName(session)}?`, { detail, confirmLabel: "Move", anchor })) {
        folderMoveOpen = false;
        return;
      }
      const result = await api("/api/chats/tree", { ...body, action: "workspace-move", token: preview.token });
      if (result.issue) return showIssue(result.issue, result.locations);
      expandChatFolder(folder.path);
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
      await refreshChatTree();
      if (inlineError) await rememberWorkspace(store.sessions[session.id], inlineError);
      folderMoveOpen = false;
    } catch (error) {
      showIssue(error.message);
    }
  }
  const listMenuClosed = (menu) => {
    if (openListMenu === menu) openListMenu = null;
    if (deferredListRender) { deferredListRender = false; queueMicrotask(() => renderChatPanel()); }
  };
  function renderChatPanel() {
    if (page !== "chat") return;
    if (openListMenu && !openListMenu.hidden) { deferredListRender = true; return; }
    setAttr(newChatButton, "title", "New chat");
    setAttr(newChatButton, "aria-label", newChatButton.title);
    setProperty(newChatButton, "disabled", store.replay || !(store.config.agents || []).length);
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
    const oldRows = new Map([...chatList.querySelectorAll(".chat-list-row[data-session]")].map((row) => [`${row.dataset.place}|${row.dataset.session}`, row]));
    const scrollTop = chatList.scrollTop;
    const listSelection = store.selection.session_id;
    const closedGroups = new Set(panel.closedGroups || []);
    const metadata = new Map((chatTree.chats || []).map(chat => [chat.id, chat]));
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
    const bindGroupToggle = (details, heading, icon, onOpen) => {
      const update = () => {
        setAttr(heading, "aria-expanded", String(details.open));
        if (icon) setFolderIconOpen(icon, details.open);
      };
      update();
      details.addEventListener("toggle", () => {
        if (!details.isConnected) return;
        update();
        if (details.open) onOpen?.();
        const values = new Set(panel.closedGroups);
        const key = details.dataset.group;
        if (values.has(key) === !details.open) return;
        if (details.open) values.delete(key); else values.add(key);
        panel.closedGroups = [...values];
        savePanel();
      });
    };
    const sectionMenu = (anchorLabel, fill) => {
      const more = button("⋮", anchorLabel, "chat-list-more chat-list-group-more"); more.setAttribute("aria-label", anchorLabel); more.removeAttribute("title");
      const menu = node("div", "shell-menu chat-list-row-menu"); menu.hidden = true; menu._anchor = more;
      menuControllers.set(menu, registerMenu(menu, { anchor: more, onClose: () => { menu.replaceChildren(); listMenuClosed(menu); } }));
      more.onclick = (event) => {
        event.preventDefault(); event.stopPropagation();
        if (openListMenu !== menu) menuControllers.get(openListMenu)?.close();
        if (!menu.hidden) return void menuControllers.get(menu)?.close();
        menu.replaceChildren(); fill(menu); openListMenu = menu; revealMenu(menu, more);
      };
      return [more, menu];
    };
    const pinnedSection = (category, onOpen) => {
      const key = `category:${category.id}`;
      const details = document.createElement("details"); details.className = "chat-list-group category";
      details.dataset.group = key; details.dataset.category = category.id; details.open = !closedGroups.has(key);
      const heading = document.createElement("summary"); heading.className = "chat-list-group-name";
      const label = node("span", "chat-list-folder-name"); label.textContent = category.name;
      const arrow = shapeIcon("chevron"); arrow.classList.add("chat-list-group-arrow");
      const anchor = node("span", "chat-attention-anchor");
      anchor.append(shapeIcon("pin"));
      heading.append(anchor, label, arrow);
      bindGroupToggle(details, heading, null, onOpen);
      details.append(heading); chatList.append(details); return details;
    };
    const folderRow = (item, place, parent, onOpen) => {
      const key = `${place}:${item.key}`;
      const details = document.createElement("details"); details.className = "chat-list-folder"; details.dataset.folder = item.key; details.dataset.group = key; details.open = !closedGroups.has(key);
      const heading = document.createElement("summary"); heading.title = item.path;
      const dragTarget = () => {
        const session = store.sessions[draggedChat];
        if (!session || store.replay || item.network || session.agent_job) return null;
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
      if (item.network) {
        const pair = node("span","chat-attention-anchor job-pair");
        pair.append(createAgentRobot(document),"→",createAgentRobot(document));
        heading.append(pair,label);
        bindGroupToggle(details,heading,null,onOpen);
        details.append(heading);
        parent.append(details);
        return details;
      }
      const icon = createFolderIcon(details.open);
      const anchor = node("span", "chat-attention-anchor");
      anchor.append(icon);
      bindGroupToggle(details, heading, icon, onOpen);
      const addLabel = `New chat in ${item.label}`;
      const addChat = button("", addLabel, "chat-list-folder-action chat-list-folder-new");
      addChat.setAttribute("aria-label", addLabel);
      addChat.append(shapeIcon("plus"));
      addChat.disabled = newChatButton.disabled;
      if (item.issue) {
        heading.title = item.issue;
        details.classList.add("folder-unavailable");
      }
      addChat.onclick = (event) => {
        event.preventDefault(); event.stopPropagation();
        if (!item.issue) return void newInFolder(item.path);
        listError = { kind: "folder", path: item.key, message: item.issue };
        renderChatPanel();
      };
      if (item.base) {
        heading.append(anchor, label, addChat);
        details.append(heading);
        parent.append(details);
        return details;
      }
      const [more, menu] = sectionMenu(`${item.label} folder menu`, (menu) => {
        const close = () => menuControllers.get(menu)?.close();
        const target = { kind: "folder", path: item.key };
        const explorer = button("Open in Explorer", "Open in Explorer", "chat-list-menu-action");
        explorer.prepend(createFolderIcon(true));
        explorer.onclick = async () => {
          close();
          try { await api("/api/open-folder/heading", { workspace: item.key }); }
          catch (error) { listError = { ...target, message: error.message }; renderChatPanel(); }
        };
        const remove = button("Remove from list", "Remove from list", "chat-list-menu-action");
        remove.onclick = () => { close(); void act({ action: "workspace-heading-remove", workspace: item.key }, false, target); };
        menu.append(explorer, remove);
      });
      heading.append(anchor, label, more, addChat, menu);
      details.append(heading); parent.append(details); return details;
    };
    const renderRow = (session, parent, place, standalone = false, before = null, current = null) => {
      const meta = metadata.get(session.id) || {};
      const status = chatState(session);
      const renaming = !!renameState && renameState.id === session.id && (renameState.place || "recent") === place;
      const signature = JSON.stringify([session.id, !!session.agent_job, place, standalone, chatRowText(session), displayedName(session), status, session.permissions, session.id === store.selection.session_id, (meta.categories || []).join(","), renaming]);
      const openRun = run => {
        const entry = store.sessions[session.id]?.chat?.find(item => item.run_id === run);
        void openIndexedChat(session.id, entry?.key || "");
      };
      const existing = current || oldRows.get(`${place}|${session.id}`);
      const existingRename = !!existing?.querySelector(".agent-chat-rename-form");
      if (existing && existing.dataset.renderSignature === signature && existingRename === renaming) {
        existing._session = session; existing._meta = meta; oldRows.delete(`${place}|${session.id}`);
        if (existing.parentNode !== parent || existing.nextSibling !== before) {
          if (existing.parentNode === parent && parent.moveBefore) parent.moveBefore(existing, before);
          else parent.insertBefore(existing, before);
        }
        const title = existing.querySelector(".chat-list-title");
        if (title) patchScheduleRobot(title, session.id, openRun);
        const menu = existing.querySelector(".chat-list-row-menu"), more = existing.querySelector(".chat-list-more");
        if (menu && more && !current) menuControllers.set(menu, registerMenu(menu, { anchor: more, onClose: () => { existing.classList.remove("menu-open"); listMenuClosed(menu); } }));
        return existing;
      }
      const row = node("div", `chat-list-row ${session.id === store.selection.session_id ? "selected" : ""}${standalone ? " standalone" : ""}`); row.dataset.session = session.id; row.dataset.place = place;
      row.dataset.renderSignature = signature; row._session = session; row._meta = meta;
      row.draggable = !session.agent_job && !renaming && !store.replay;
      let dragFromLeft = true;
      row.onpointerdown = event => {
        const box = row.getBoundingClientRect();
        dragFromLeft = event.clientX - box.left < Math.max(64, box.width / 3);
      };
      row.ondragstart = (event) => {
        if (!row.draggable || !dragFromLeft) return event.preventDefault();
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
      menuControllers.set(menu, registerMenu(menu, { anchor: more, onClose: () => { row.classList.remove("menu-open"); updateNameTitle(); listMenuClosed(menu); } }));
      more.onclick = (event) => {
        const session = row._session;
        event.stopPropagation();
        if (openListMenu !== menu) menuControllers.get(openListMenu)?.close();
        menu.replaceChildren();
        const pinned = (row._meta.categories || []).includes("pinned");
        const [renameLabel, pinLabel] = menuLabels(pinned);
         const rename = button(renameLabel, renameLabel, "chat-list-menu-action"); rename.onclick = () => { menuControllers.get(menu)?.close(); beginRename(row, session); };
        const pin = button(pinLabel, pinLabel, "chat-list-menu-action");
        pin.prepend(shapeIcon("pin")); pin.onclick = () => {
          menuControllers.get(menu)?.close();
          void act({ action: "category-assign", id: session.id, ...(pinned ? { from: "pinned" } : { to: "pinned" }) }, false, { kind: "chat", id: session.id });
        };
        const archiveLabel = row._meta.archived ? "Unarchive" : "Archive";
        const archive = button(archiveLabel, archiveLabel, "chat-list-menu-action"); archive.onclick = () => { menuControllers.get(menu)?.close(); void act({ action:row._meta.archived ? "restore" : "archive", id:session.id }, false, { kind:"chat", id:session.id }); };
        const remove = button("Delete", "Delete", "chat-list-menu-action alarm"); remove.onclick = async () => { menuControllers.get(menu)?.close(); if (await requestConfirmation(DELETE_CHAT_QUESTION.say, { ...DELETE_CHAT_QUESTION, detail: await finishedDeleteMessage([session.id],scheduleDeleteMessage(session.id, DELETE_CHAT_QUESTION.message)), anchor: more })) void deleteChat(session); };
        menu.append(rename, ...(session.agent_job ? [] : [pin]), locationAction(session.id, openChatFolder, () => menuControllers.get(menu)?.close(),
          store.replay || session.owner === "phone" ? null : chatInstructions, () => revealMenu(menu, more)), node("hr")); if (!chatWorking(session) && !session.pending_approval) menu.append(archive); menu.append(remove); row.classList.add("menu-open"); name.removeAttribute("title"); openListMenu = menu; revealMenu(menu, more);
      };
      if (renaming) {
        row.append(renameEditor(session));
      } else {
        const title = node("div", "chat-list-title");
        if(session.permissions==="contained"){const icon=createAgentRobot(document,{place:"chat"});updateAgentRobot(icon,{state:"running",contained:true});title.append(icon);}
        if (status === "running") {
          const pulse = node("span", "chat-list-working");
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
      if (current) {
        const error = current.querySelector(".chat-list-row-error");
        if (error) row.append(error);
        current.remove();
      }
      parent.insertBefore(row, before); oldRows.delete(`${place}|${session.id}`); return row;
    };
    const entriesByChat = new Map();
    const folders = new Map();
    const liveFolders = new Map();
    const folderOrder = [];
    const standing = Array.isArray(chatTree.workspace_headings);
    let pinnedGroup = null;
    const running = chat => chat.run?.status === "running" || chat.run?.status === "stopping";
    const setFolderRunning = (path, delta) => {
      while (path) {
        const count = (liveFolders.get(path) || 0) + delta;
        if (count) liveFolders.set(path, count); else liveFolders.delete(path);
        folders.get(path)?.element.classList.toggle("working", count > 0);
        const slash = path.lastIndexOf("/");
        path = slash < 0 ? "" : path.slice(0, slash);
      }
    };
    const mountRows = (view) => {
      if (view.mounted) return;
      view.mounted = true;
      for (const entry of view.rows) {
        const session = store.sessions[entry.id];
        if (session) entry.node = renderRow(session, view.element, view.place, view.pinned);
      }
    };
    const addGroup = (item, pinned = false) => {
      const view = { item, pinned, place: pinned ? item.id : "recent", rows: [], mounted: false, waiting: { permission: 0, question: 0 } };
      view.element = pinned ? pinnedSection(item, () => mountRows(view)) : folderRow(item, view.place, chatList, () => mountRows(view));
      if (!pinned && !item.network) finished?.attach(view.element, item);
      const heading = view.element.firstElementChild;
      const badge = addAttentionBadge(heading.firstElementChild, heading);
      view.patchWait = () => badge(pinned && view.element.open ? "" : attentionKind(view.waiting));
      if (pinned) view.element.addEventListener("toggle", view.patchWait);
      if (pinned) pinnedGroup = view.element;
      else {
        heading.addEventListener("click", event => {
          if (event.defaultPrevented || event.target.closest("button,input,textarea,form,.shell-menu")) return;
          // Native summary activation also covers Enter and Space. Let it collapse
          // the folder in view, or expand an empty folder without creating a chat.
          const here = entriesByChat.get(store.selection.session_id)?.some(entry => entry.view === view);
          if (here && view.element.open) return;
          event.preventDefault();
          view.element.open = true;
          if (!view.rows.length) return;
          // The selection redraws the groups before the native toggle event.
          if (!item.network) expandChatFolder(item.path);
          const pick = view.rows.find(row => row.wait) || view.rows.find(row => row.live) || view.rows[0];
          void openIndexedChat(pick.id, "", error => {
            listError = { kind: "chat", id: pick.id, message: error.message };
            renderChatPanel();
          });
        });
        view.path = item.network ? item.key : item.base ? "default" : folderKey(item.path);
        folders.set(view.path, view);
        folderOrder.push(view);
        view.element.classList.toggle("working", liveFolders.has(view.path));
      }
      for (const chat of item.chats) {
        const wait = chatWaitKind(chat);
        const entry = { id: chat.id, last_activity: chat.last_activity, live: running(chat), wait, view, node: null };
        if (wait) view.waiting[wait]++;
        view.rows.push(entry);
        if (!entriesByChat.has(entry.id)) entriesByChat.set(entry.id, []);
        entriesByChat.get(entry.id).push(entry);
        if (!pinned && entry.live) setFolderRunning(view.path, 1);
      }
      view.patchWait();
      if (view.element.open) mountRows(view);
      if (!view.rows.length) { const empty = node("div", "chat-list-empty-folder"); empty.textContent = "No chats yet"; view.element.append(empty); }
    };
    const repositionFolder = view => {
      if (view.pinned || view.item.network || standing && view.item.base) return;
      const index = folderOrder.indexOf(view);
      folderOrder.splice(index, 1);
      let target = folderOrder.findIndex(other => other.item.network || !(standing && other.item.base) &&
        (!other.rows.length || recentFirst(view.rows[0], other.rows[0]) < 0));
      if (target < 0) target = folderOrder.length;
      const before = folderOrder[target]?.element || pinnedGroup;
      folderOrder.splice(target, 0, view);
      if (view.element.nextSibling === before) return;
      if (chatList.moveBefore) chatList.moveBefore(view.element, before);
      else chatList.insertBefore(view.element, before);
    };
    if (listMode) {
      const archived = new Set((chatTree.chats || []).filter(chat => chat.archived).map(chat => chat.id));
      for (const chat of Object.values(store.sessions).sort(recentFirst)) {
        if (chat.role !== "b") continue;
        if (listMode === "archived" ? archived.has(chat.id) :
          !archived.has(chat.id) && (chat.origin === "scheduled" || scheduleSummary(chat.id).count)) renderRow(chat, chatList, "recent", true);
      }
    } else {
      for (const item of arranged.recentGroups) addGroup(item);
    }
    for (const category of listMode ? [] : arranged.categories) {
      addGroup(category, true);
    }
    oldRows.clear();
    updateListChat = (id) => {
      if (page !== "chat") return;
      const session = store.sessions[id], entries = entriesByChat.get(id);
      const wait = chatWaitKind(session);
      for (const entry of entries || []) {
        if (entry.wait === wait) continue;
        if (entry.wait) entry.view.waiting[entry.wait]--;
        if (wait) entry.view.waiting[wait]++;
        entry.wait = wait;
        entry.view.patchWait();
      }
      if (openListMenu && !openListMenu.hidden) { deferredListRender = true; return; }
      if (listMode || store.selection.session_id !== listSelection) { renderChatPanel(); return; }
      if (!session) return;
      if (!entries?.some(entry => !entry.view.pinned)) {
        const meta = metadata.get(id);
        const folder = chatFolder(session, meta);
        if (session.role === "b" && !meta?.archived && hasChatActivity(session) &&
          (!standing || !folder.key || folders.has(folderKey(folder.path)))) { renderChatPanel(); return; }
        if (!entries?.length) return;
      }
      const top = chatList.scrollTop;
      for (const entry of entries) {
        const { view } = entry;
        let before = entry.node?.nextSibling || null;
        if (entry.live !== running(session)) {
          entry.live = !entry.live;
          if (!view.pinned) setFolderRunning(view.path, entry.live ? 1 : -1);
        }
        if (entry.last_activity !== session.last_activity) {
          const previous = positionByActivity(view.rows, entry);
          view.rows.splice(previous, 1);
          entry.last_activity = session.last_activity;
          const next = positionByActivity(view.rows, entry);
          before = view.rows[next]?.node || null;
          view.rows.splice(next, 0, entry);
          if (previous === 0 || next === 0) repositionFolder(view);
        }
        if (view.mounted) entry.node = renderRow(session, view.element, view.place, view.pinned, before, entry.node);
      }
      if (chatList.scrollTop !== top) chatList.scrollTop = top;
      chatsWindow.refresh();
    };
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

  async function rememberWorkspace(session, onFolderIssue) {
    const { key, path } = chatFolder(session);
    if (!key || !path || store.replay) return;
    if (!chatTreeReady) await refreshChatTree();
    if (!Array.isArray(chatTree.workspace_headings) || chatTree.workspace_headings.some(folder => folder.key === key)) return;
    try {
      chatTree = await api("/api/chats/tree", { action: "workspace-heading-remember", id: session.id });
    } catch (error) {
      if (onFolderIssue) onFolderIssue(error.message, session.id);
      else listNotice = error.message;
    }
    renderChatPanel();
  }

  let chatOpenRequest = 0;
  async function openIndexedChat(id, entryKey, reportFailure) {
    finished?.close();
    const session = store.sessions[id];
    if (!session) return;
    const request = ++chatOpenRequest;
    const from = store.selection;
    const isCurrent = () => request === chatOpenRequest && from === store.selection;
    const showChat = () => {
      if (!isCurrent()) return;
      void rememberWorkspace(session);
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
  function createChat(agentID = "agent_b", configured = null, folder, onFolderIssue) {
    // a folder chosen while another chat is being made gets its own chat after it
    if (creatingChat && folder !== undefined && folderKey(folder) !== creatingFolder) return creatingChat.then(() => createChat(agentID, configured, folder, onFolderIssue));
    if (!creatingChat) {
      creatingFolder = folder ? folderKey(folder) : "";
      creatingChat = choosingAgent.then(() => openNewChat(agentID, configured, folder, onFolderIssue)).finally(() => { creatingChat = null; });
    }
    return creatingChat;
  }

  function expandChatFolder(folder) {
    const key = `recent:${folder ? folderKey(folder) : "default"}`;
    if (!panel.closedGroups.includes(key)) return;
    panel.closedGroups = panel.closedGroups.filter(group => group !== key);
    savePanel();
  }

  async function openNewChat(agentID, configured, folder, onFolderIssue) {
    const source = store.sessions[store.selection.session_id] || null;
    if (!configured && !startupAgentID && source?.role === "b" && isUnstartedChat(source) && (folder === undefined || folderKey(chatFolder(source).path) === folderKey(folder))) return source;
    try {
      const configuredID = configured ? agentKey(configured) : startupAgentID || pendingSessionAgents.get(source?.id) || agentKey(configuredAgent(source));
      const agentRecord = configured || (store.config.agents || []).find(value => agentKey(value) === (configuredID || agentID));
      // item 3bz: a new chat starts on the default of its agent; an agent with no model asks for one
      const connectionID = chosenModel || agentModels(agentRecord).preferred;
      if (!connectionID) {
        newChatAsk = { agent: agentRecord, agentID, configured, folder, onFolderIssue };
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
      if (result.folder_notice && !onFolderIssue) listNotice = result.folder_notice;
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
      startupAgentID = "";
      chosenModel = "";
      newRecentChatID = result.session.id;
      expandChatFolder(folder);
      setSelection(agentID, result.session.id);
      render();
      const session = store.sessions[result.session.id] || result.session;
      if (onFolderIssue) {
        if (result.folder_notice) onFolderIssue(result.folder_notice, session.id);
        await rememberWorkspace(session, onFolderIssue);
      } else void rememberWorkspace(session);
      return session;
    } catch (error) {
      if (onFolderIssue) onFolderIssue(error.message);
      else if (page === "chat") { listNotice = error.message; renderChatPanel(); }
      else report(error.message);
    }
    return null;
  }

  const robotActivity = new Map();
  const robotTotals = { waiting: 0, running: 0, permission: 0, question: 0 };
  const updateRobotActivity = (id) => {
    const previous = robotActivity.get(id);
    const session = store.sessions[id];
    const activity = appRobotActivity(session);
    activity.wait = chatWaitKind(session);
    if (previous?.wait) robotTotals[previous.wait]--;
    if (activity.wait) robotTotals[activity.wait]++;
    robotTotals.waiting += activity.waiting - (previous?.waiting || 0);
    robotTotals.running += activity.running - (previous?.running || 0);
    if (activity.waiting || activity.running) robotActivity.set(id, activity);
    else robotActivity.delete(id);
  };
  const refreshRobotActivity = () => {
    robotActivity.clear();
    robotTotals.waiting = robotTotals.running = robotTotals.permission = robotTotals.question = 0;
    for (const id of Object.keys(store.sessions)) updateRobotActivity(id);
  };
  refreshRobotActivity();

  function render(renderPanel = true) {
    windowControls.hidden = !!store.headless;
    const session = store.sessions[store.selection.session_id];
    const pendingAgent = pendingSessionAgents.get(session?.id);
    if (pendingAgent && session?.agent_id === pendingAgent) pendingSessionAgents.delete(session.id);
    const robot = appRobotStatus(store.sessions, store.selection.session_id, robotTotals);
    if (!store.phone_watching) hand.hidden = touchNotice.hidden = true;
    watchEye.hidden = !store.phone_watching || !hand.hidden;
    const waitLabel = patchRobotBadge(attentionKind(robotTotals));
    updateAgentRobot(appRobot, { state: robot.state, label: waitLabel ? `${robot.label} · ${waitLabel}` : robot.label });
    // the window's own title. The overlay could not be made
    // to activate - measured on Edge 153 under --app= and with no unattended
    // way to install the app - so the system strip stays, and the least it can
    // do is say which chat is in the window instead of naming the connection,
    // which the header beside the tab strip already says.
    const title = session ? `agent_b - ${displayedName(session)}` : "agent_b";
    document.title = title;
    const name = session ? displayedName(session) : "";
    if (chatTitle.textContent !== name) chatTitle.textContent = name;
    const job = session?.agent_job;
    if (mobileJob.hidden !== !job) mobileJob.hidden = jobLink.hidden = !job;
    windowTitle.classList.toggle("job-title",!!job);
    if (job) {
      const parent = store.sessions[job.from_chat];
      jobLink.disabled = !parent;
      const label = (session.agent_name || "Another agent") + ", for " + (parent ? displayedName(parent) : "a deleted chat");
      if (jobLink.textContent !== label) jobLink.textContent = label;
      mobileLink.onclick = jobLink.onclick = () => void openIndexedChat(job.from_chat, "");
      mobileLink.disabled = !parent;
      if (mobileName.textContent !== name) mobileName.textContent = name;
      if (mobileLink.textContent !== label) mobileLink.textContent = label;
    }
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
	const reason = state === "not_runnable" ? headerReasonCode(session, nextConnection) : "none";
	const telemetry = `${state}:${reason}`;
	if (telemetry !== headerTelemetry) {
		headerTelemetry = telemetry;
		void api("/api/header-state", { state, reason_code: reason }).catch(() => {});
	}
    const machine = shownMachine();
    const route = remoteWindow && desktopMachineView().route;
    const status = machine ? [heading, machine.name, route].filter(Boolean).join(" · ") : heading;
    setProperty(agentLabel, "textContent", status);
    showRan();
    const modelText = chatModel(session, agentModels(session ? configuredAgent(session) : nextAgent).preferred).text;
    setProperty(modelLabel, "textContent", modelText);
    setAttr(sessionHeading, "aria-label", `Agent · ${status} · ${modelText}`);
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
    if (event.type === "files.delivered" || event.type === "config.changed") finished?.changed();
    if (event.type === "selection.changed" && store.selection.session_id && store.selection.session_id !== newRecentChatID) {
      newRecentChatID = "";
    }
    if (event.type === "chat.list.patch") {
      if (event.data?.operation === "activity") updateListChat(event.data.session_id);
      else void refreshChatTree();
      return;
    }
    if (event.type === "history.loaded") updateListChat(event.session_id);
    // Only patches to a row's own visible fields redraw it.
    if (event.type === "projection.patch") {
      const operations = event.data?.operations || [];
      if (operations.some(operation => /^\/(closed|pending_approval|run(?:\/status)?)$/.test(operation.path))) updateRobotActivity(event.data.session_id);
      if (operations.some(op => op.path === "/run/status" && op.value !== "running")) finished?.changed();
      const moved = operations.some(operation => /^\/(agent_job|workspace|workspace_dir|scratch)$/.test(operation.path));
      if (moved) {
        renderChatPanel();
        void refreshChatTree();
      } else if (operations.some(operation => /^\/(label|closed|last_activity|model_unreachable|pending_approval|permissions|run(?:\/status)?)$/.test(operation.path))) {
        updateListChat(event.data.session_id);
      }
      render(false);
      return;
    }
    if (event.type === "snapshot" || event.type === "chat.list.loaded") refreshRobotActivity();
    render(["snapshot", "chat.list.loaded", "selection.changed", "config.changed"].includes(event.type));
  });
  async function chooseChatWorkspace(session, folder, anchor, showIssue, picked) {
    if (creatingChat) {
      const created = await creatingChat;
      if (created?.id && created.id === store.selection.session_id) session = created;
    }
    if (!session) return createChat("agent_b", null, folder.path, showIssue);
    if (session.id !== store.selection.session_id) return;
    const reportIssue = reason => showIssue(reason, session.id);
    if (picked) {
      try {
        const registered = await api("/api/repositories", { path: folder.path });
        const path = registered.repo || folder.path;
        folder = { path, key: folderKey(path), label: folderLabel(path) };
      } catch (error) { reportIssue(error.message); return; }
    }
    if (session.id === store.selection.session_id) await moveChatWorkspace(session, folder, anchor, true, reportIssue);
  }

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
    pendingNewChat: () => creatingChat || (startupAgentID ? createChat("agent_b") : null),
    newChat(folder) {
      if (!store.replay) return createChat("agent_b", null, folder);
      return Promise.resolve(null);
    },
    refreshChats: refreshChatTree,
    workspaceFolders: () => arrangeChats(store.sessions, chatTree, newRecentChatID).recentGroups.filter(group => !group.network),
    chooseChatWorkspace,
  };
}

function headerReasonCode(session, connection) {
  if (session.workspace_missing) return session.workspace ? "workspace_unavailable" : "missing_workspace";
  if (!session.connection_id) return "no_connection";
  if (!connection || session.connection_id !== connection.id) return "missing_connection";
  if (!connection.base_url) return "missing_endpoint";
  if (!connection.model) return "missing_model";
  return session.not_runnable_reason ? "other" : "missing_reason";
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
// Item 346: the chat list's line icons on the shell's 24-unit grid, one stroke
// weight; the folder is the same silhouette as the one below the composer.
const iconPaths = {
  plus: ["M12 5v14M5 12h14"],
  pin: ["M9 3.5h6M10 3.5v6l-3 3.5h10l-3-3.5v-6", "M12 13v7.5"],
  chevron: ["M7 10l5 5 5-5"],
  tag: ["M3.5 4h8.5l8.5 8.5-8 8-9-9z", "M8 7.5h.01"],
  "tag-plus": ["M3.5 4h7l8 8-7 7-8-8z", "M7.5 7.5h.01", "M19 2.5v5M16.5 5h5"],
  folder: ["M3.5 6.5h6l2 2h9v10h-17z"],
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
