import { api, store, subscribe } from "./bus.js";
import { navigationSurfaceReady, recordViewMount } from "./navigation-telemetry.js";
import { notePage } from "./page-health.js";
import { connectionFailureSentence, renderConnectionsPage, updateManagedModelRow, setImageTimeoutDraft } from "./settings-connections.js";
import { renderAboutPage } from "./settings-about.js";
import { refreshAccount, renderAccountPage } from "./settings-account.js";
import { speech } from "./response-actions.js";
import { renderChatsPage, voiceSetting } from "./settings-chats.js";
import { renderGeneralPage } from "./settings-general.js";
import { renderContextPage } from "./settings-context.js";
import { renderEffectivePromptEntry } from "./settings-effective-prompt.js";
import { renderRunPage } from "./settings-run.js";
import { renderNotificationsPage } from "./settings-notifications.js";
import { renderProfilesPage } from "./settings-profiles.js";
import { renderSkillsPage } from "./settings-skills.js";
import { renderSecurityPage } from "./settings-security.js";
import { renderWorkspacePage } from "./settings-workspace.js";
import { setWaitProgress, waitElement } from "./wait.js";
import { agentKey } from "./panel-lifetime.js";
import { chooseSettingsAgent, mountPanels, settingsAgentID, unmountPanels } from "./app.js";
import { registerMenu } from "./menu-behavior.js";
import { renderMergeSummariesRow } from "./settings-experimental.js";
import { refreshAgentNetwork, renderAgentNetwork } from "./settings-agent-network.js";
import { confirmSettingsDeparture, html, layOutSettings, pageChanged, pendingValue, refreshSaveStatus, stageAgentField } from "./settings-save.js";
import { actionDrafts, appliedSettings, approvalChoices, choices, connectionReason, copyRow, currentValue, discardConnectionDrafts, errorMarkup, field, issue, menuSetting, number, numberControl, placeSettingTip, proposedFields, row, secret, selectSetting, subhead, switchContextDraft, text, textarea, toggle } from "./settings-fields.js";
import { agentMemorySelection, agentMemoryVisible, controlKey, group, loadAgentPageData, navSections, probePhaseLine, refreshAgentMemory, refreshPermissionLists, renderActiveAccount, selectSettingsSection, showSettingsDestination, syncLanguageSetup, visibleAgentTab, writeSettingsAddress } from "./settings-navigation.js";
import { cancelConfirmation, click, confirmPopover, errorPanelMarkup } from "./settings-actions.js";
import { blur, change, clearConnectorEditor } from "./settings-change.js";
import { addAgentForm, addModelForm, chooseNewServer, listConnectionModels, newModelStatus, samplingLimits, suggestModels, updateNewModelControl, updateNewSampling } from "./settings-new-model.js";
import { budgetShownChanged, imageSkillsVisible, imageTimingVisible, refreshAbout, refreshImageReadiness, refreshImageTiming } from "./settings-images.js";
import { refreshBrokerStatus, refreshCredentials, refreshNotificationStatus, refreshSignInStart, refreshStorage, watchBrokerPairing } from "./settings-refresh.js";
import { settingsState } from "./settings-state.js";
export { perProfileSections } from "./settings-navigation.js";

export const sheet = document.getElementById("settings-page");
let kokoro, kokoroTimer, kokoroLoading = false;

export async function syncKokoro(method = "GET", cancel = false) {
  if (kokoroLoading) {
    if (method !== "GET") setTimeout(() => syncKokoro(method, cancel), 100);
    return;
  }
  clearTimeout(kokoroTimer);
  kokoroTimer = undefined;
  kokoroLoading = true;
  try {
    const previous = kokoro;
    kokoro = await api("/api/speech/kokoro" + (cancel ? "?action=cancel" : ""), undefined, method);
    if (method === "DELETE" && !cancel && previous?.size && store.config.chat?.read_aloud_voice?.startsWith("kokoro:")) {
      speech.stop();
      drafts.set("chat.read_aloud_voice", "");
      draftKinds.set("chat.read_aloud_voice", "text");
      refreshSaveStatus();
    }
    if (settingsState.open && settingsState.activeSection === "appearance") {
      if (!previous || method !== "GET" || previous.active !== kokoro.active || previous.size !== kokoro.size || previous.failure !== kokoro.failure) render();
      else if (kokoro.active) {
        const line = sheet.querySelector("[data-kokoro-line]");
        if (line) line.textContent = "Downloading " + Math.ceil(kokoro.downloaded / 1048576) + " MiB / " + Math.ceil(kokoro.total / 1048576) + " MiB";
      }
    }
  } catch (error) {
    if (kokoro && method !== "GET") {
      kokoro = { ...kokoro, failure: error.message };
      render();
    }
    if (!kokoro) kokoro = { supported: false };
  } finally {
    kokoroLoading = false;
    if (kokoro?.active && settingsState.open && settingsState.activeSection === "appearance") kokoroTimer = setTimeout(syncKokoro, 700);
  }
}
const backdrop = document.getElementById("settings-backdrop");
export const expanded = new Set();
export const advancedConnections = new Set();
export const drafts = new Map();
export const draftKinds = new Map();
export const contextDrafts = new Map();
export const serverDraftPaths = new Set();
export const errors = new Map();
export const agentData = new Map();
export const detailTexts = new Map();
// the connections whose model the operator chose to type by hand. Not a
// draft, because a draft is a configuration path and this is a choice about the
// control rather than a value to save.
export const typedModels = new Set();
export const probeMessages = new Map();
export const fieldNotes = new Map();
export const shownKeys = new Set();
export const revealedKeys = new Map();
export const revealTimers = new Map();
let pendingSettings = null;
const panelStyles = document.getElementById("panel-styles");
function openWhenReady() {
  if (pendingSettings === null || !store.loaded || !panelStyles?.sheet) return;
  const section = pendingSettings;
  pendingSettings = null;
  openSettings(section);
}
panelStyles?.addEventListener("load", openWhenReady);
export const fieldBaselines = new Map();
export const pendingActions = new Map();
let lastFocus = null;
// the log path is SECONDARY TEXT under the one sentence, not a second
// message and not a paragraph of its own.
// the broker's own state, refreshed while the sheet is open.

// the credential listing. It carries names, origins and dates and never a
// value, because the endpoint that answers it has none to give.

let credentialQuery = "";
export function attr(value) {
  return html(value);
}
export const checkingWindows = new Set(), windowErrors = new Map();
export const capabilityWrites = new Set();
let restoringSettingsFocus = false;
let fontFamilies = ["IBM Plex Sans", "Atkinson Hyperlegible", "OpenDyslexic"];
let fontsLoaded = false;
export const settingMenus = new WeakMap();
// The view another document was on when it sent us here; "" when the sheet was
// opened from inside this one, where it closes onto the chat beneath it.
let openedFrom = "";
let renderedSettingsView = "";
const settingsScroll = new Map();
export const connectionList = () => Array.isArray(store.connections) ? store.connections : [];

// Settings sections in navigation order. Product help reads this same table.
export const sectionLabels = [
  ["agents", "Agents & models", "Agent"],
  ["permissions", "Permissions", "Safety"], ["credentials", "Keys and sign-ins"],
  ["appearance", "Look & voice", "App"], ["notifications", "Notifications"], ["devices", "Devices"], ["storage", "Storage"],
  ["activity", "Activity", "System"], ["about", "About"]
];

// The one line a page carries under its title, where the design gives one.
export const sectionLines = {
  permissions: "What the agent may do without asking.",
  credentials: "Saved on this PC only. Agents use them without seeing them.",
};
// Addresses and callers that still name a page by its earlier id.
export const sectionAliases = { connections: "agents", models: "agents", profiles: "agents", users: "agents", chats: "appearance", shell: "permissions", security: "permissions", repos: "storage", phone: "devices", account: "devices", advanced: "about" };

// `entry` is what the address asked for, read once by
// workspace.js before the shell rewrote it. `entry.from` is the view another
// document was on when it opened Settings, and closing returns there.
export function initSettings(entry = {}) {
  openedFrom = entry.from || "";
  window.addEventListener("beforeunload", event => { if (settingsState.open && pageChanged()) { event.preventDefault(); event.returnValue = ""; } });
  backdrop.addEventListener("click", () => { if (settingsState.open) void leaveSettingsForChat(); });
  document.addEventListener("settings.open", (event) => {
    const needed = event.detail?.credential;
    if (!needed) return openSettings(event.detail?.section);
    settingsState.credentialEditName = "";
    settingsState.credentialKind = needed.kind === "key" ? "key" : "sign-in";
    settingsState.credentialProvider = needed.kind === "google" ? "google" : "entra";
    const prefix = settingsState.credentialKind === "key" ? "credential" : `credential-${settingsState.credentialProvider}`;
    if (needed.name) actionDrafts.set(`${prefix}-name`, needed.name);
    actionDrafts.set(`${prefix}-origin`, needed.origin || "");
    if (needed.kind === "google" && /^https:\/\/gmail\./.test(needed.origin || "")) actionDrafts.set("credential-google-gmail", "read");
    openSettings("credentials");
    requestAnimationFrame(() => sheet.querySelector("#credential-settings")?.scrollIntoView({ block: "start" }));
  });
  // Choosing a chat from the left list while Settings is open shows that chat.
  document.addEventListener("settings.close", (event) => {
		if (settingsState.open) void leaveSettingsForChat().finally(() => event.detail?.after?.());
        else if (pendingSettings !== null) { pendingSettings = null; event.detail?.after?.(); }
	});
  document.addEventListener("agent-detail-changed", (event) => {
    if (!settingsState.open || settingsState.activeSection !== "agents") return;
    if (event.detail.action === "delete") settingsState.agentTab = "roster";
    else if (event.detail.id) { chooseSettingsAgent(event.detail.id); settingsState.agentTab = "detail"; }
    writeSettingsAddress();
    render();
  });
  document.addEventListener("release-history.error", () => {
    if (!settingsState.open) return;
    settingsState.settingsSaveMessage = "Could not open GitHub Releases.";
    settingsState.settingsSaveAlarm = true;
    render();
  });
  document.addEventListener("keydown", (event) => {
		if (document.querySelector(".effective-prompt-dialog[open]")) return;
		if (settingsState.open && event.key === "Enter" && !event.shiftKey && sheet.contains(event.target) && event.target.matches('input.setting-input[data-path], textarea.setting-input[data-path], input[data-field], #discord-webhook-url') && !event.target.closest(".connection-editor")) {
			event.preventDefault();
			event.target.blur();
			return;
		}
		if (settingsState.open && (event.key === "Enter" || event.key === " ") && event.target.matches('.connection-row[data-action="connection-toggle"]')) {
			event.preventDefault();
			event.target.click();
			return;
		}
		// Escape answers the popover first, and cancels it.
		if (event.key === "Escape" && settingsState.open && settingsState.errorPanel) { settingsState.errorPanel = ""; render(); return; }
		if (event.key === "Escape" && settingsState.open && settingsState.confirmPending) { cancelConfirmation(); return; }
		if (event.key === "Escape" && settingsState.open) void leaveSettingsForChat();
    if (event.key === "Tab" && settingsState.open) {
      const controls = [...sheet.querySelectorAll('button:not([disabled]), input:not([disabled]), textarea:not([disabled]), select:not([disabled]), [tabindex="0"]')]
        .filter((control) => control.checkVisibility());
      if (!controls.length) return;
      const first = controls[0], last = controls[controls.length - 1];
      if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus(); }
      else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus(); }
    }
  });
  sheet.addEventListener("click", click);
  sheet.addEventListener("submit", event => {
    if (!event.target.matches("[data-credential-search]")) return;
    event.preventDefault();
    credentialQuery = event.target.querySelector("input").value;
    render();
  });
  sheet.addEventListener("focusin", (event) => {
    if (event.target.matches(".settings-content select")) settingsState.protectedSelect = event.target;
    if (!restoringSettingsFocus && event.target.matches("[data-credential-last]")) {
      const row = event.target.closest("label");
      const actions = row.nextElementSibling;
      if (actions?.matches(".settings-actions")) actions.scrollIntoView({ block: "nearest" });
    }
  });
  sheet.addEventListener("focusout", blur);
  sheet.addEventListener("change", change);
  sheet.addEventListener("pointerdown", (event) => {
    settingsState.pressedControl = event.target.closest("button[data-action]");
		if (event.target.matches(".settings-content select")) settingsState.protectedSelect = event.target;
		if (!event.target.matches('.setting-input[data-path$=".model"]')) return;
		void listConnectionModels(event.target.dataset.path.split(".")[1]);
	});
  for (const name of ["pointerup", "pointercancel"]) {
    document.addEventListener(name, () => {
      const pressed = settingsState.pressedControl;
      if (!pressed) return;
      requestAnimationFrame(() => {
        if (settingsState.pressedControl !== pressed) return;
        settingsState.pressedControl = null;
        if (settingsState.open && settingsState.deferredSettingsRender) render();
      });
    }, true);
  }
  sheet.addEventListener("toggle", (event) => {
    if (!event.target.matches("details[data-connection-advanced], details[data-settings-advanced]")) return;
    const key = event.target.dataset.connectionAdvanced || event.target.dataset.settingsAdvanced;
    event.target.open ? advancedConnections.add(key) : advancedConnections.delete(key);
  }, true);
  sheet.addEventListener("toggle",event=>{if(settingsState.newModel && event.target.matches("[data-new-sampling]")) settingsState.newModel.advanced=event.target.open},true);
  sheet.addEventListener("change",event=>{
    const key=event.target.dataset.newField;
    if(!settingsState.newModel||!key)return;
    if(key==="source") void chooseNewServer(settingsState.newModel,event.target.value,true);
    if(key==="base_url"||key==="api_key") settingsState.newModel.pending=suggestModels(settingsState.newModel);
    if(key==="model" && event.target.matches("select") && !event.target.value) {
      settingsState.newModel.detected=null;
      updateNewModelControl(settingsState.newModel);
      sheet.querySelector('[data-new-field="model"]')?.focus();
    }
  });
  sheet.addEventListener("input", (event) => {
    if (event.target.dataset.agentTool) {
      const menu=event.target.closest(".agent-capability-menu");
      const boxes=[...menu.querySelectorAll("[data-agent-tool]")], selected=boxes.filter(box=>box.checked).map(box=>box.dataset.agentTool);
      stageAgentField(event.target.dataset.agentId,"tools",selected);
      menu.previousElementSibling.textContent=`${selected.length===boxes.length?"all ":""}${selected.length} ▾`;
      return;
    }
    if(settingsState.newAgent && event.target.closest("[data-add-agent]") && event.target.name) {
      settingsState.newAgent[event.target.name] = event.target.multiple ? [...event.target.selectedOptions].map(option=>option.value) : ["private","skills"].includes(event.target.name) ? event.target.value==="true" : event.target.value; return;
    }
    if (event.target.dataset.agentOffer) {
      // item 3bz: a tick in "In use by" of a model offers that agent the model
      const agent = (store.config.agents || []).find(item => agentKey(item) === event.target.dataset.agentId);
      const offered = pendingValue(`${event.target.dataset.agentId}:agent:models`, agent?.models || []).filter(id => id !== event.target.dataset.agentOffer);
      stageAgentField(event.target.dataset.agentId, "models", event.target.checked ? [...offered, event.target.dataset.agentOffer] : offered);
      return;
    }
    if (event.target.dataset.agentField) { stageAgentField(event.target.dataset.agentId, event.target.dataset.agentField, event.target.multiple ? [...event.target.selectedOptions].map(option=>option.value) : event.target.value); return; }
    if (event.target.id === "discord-webhook-url") { settingsState.webhookDraft = event.target.value; refreshSaveStatus(); return; }
    const key=event.target.dataset.newField;
    if(settingsState.newModel && key && key!=="source"){
      settingsState.newModel[key]=event.target.value;
      (settingsState.newModel.edits ||= new Set()).add(key);
      if(key==="model" || key in samplingLimits) updateNewSampling(settingsState.newModel);
      settingsState.newModel.test++;
      if(key==="model") settingsState.newModel.error=settingsState.newModel.listError||"";
      newModelStatus(settingsState.newModel,"");
      if(key==="base_url"||key==="api_key"){settingsState.newModel.source="";settingsState.newModel.credential="";settingsState.newModel.defaults=null;settingsState.newModel.detected=null;updateNewModelControl(settingsState.newModel);updateNewSampling(settingsState.newModel);settingsState.newModel.pending=null;settingsState.newModel.revision++;settingsState.newModel.listError=settingsState.newModel.error=""}
      refreshSaveStatus();
      return;
    }
    if (event.target.id && event.target.matches('input:not([type="password"]):not(.setting-input[data-path]), textarea:not(.setting-input[data-path]), select[id^="connector-"], select[id^="credential-google-"], select[id^="phone-route-"]')) {
      actionDrafts.set(event.target.id, event.target.value);
    }
    if (event.target.matches(".setting-input[data-path]")) {
      const path = event.target.dataset.path;
      const model = /^connections\.([^.]+)\.model$/.exec(path);
      if (model && event.target.value === "__type__") return;
      if (model) switchContextDraft(model[1], event.target.value);
      drafts.set(path, event.target.value);
      if(event.target.dataset.kind==="sampling"){const source=event.target.closest(".sampling-value")?.querySelector("small");if(source)source.textContent=event.target.value?"set by you":"";}
      draftKinds.set(path, event.target.dataset.kind || "text");
      appliedSettings.delete(path);
      proposedFields.delete(path);
      settingsState.settingsSaveMessage = "";
      settingsState.settingsSaveAlarm = false;
      refreshSaveStatus();
    }
    if (event.target.matches(".setting-input[data-server-field]")) {
      const field = event.target.dataset.serverField;
      for (const id of String(event.target.dataset.serverIds || "").split(",").filter(Boolean)) {
        const path = `connections.${id}.${field}`;
        drafts.set(path, event.target.value);
        draftKinds.set(path, event.target.dataset.kind || "text");
        serverDraftPaths.add(path);
      }
      settingsState.settingsSaveMessage = "";
      settingsState.settingsSaveAlarm = false;
      refreshSaveStatus();
    }
  });
  subscribe((_state, event) => {
    openWhenReady();
    if (imageSkillsVisible() && (["config.changed", "selection.changed", "snapshot", "agent.tools"].includes(event.type) ||
      (event.type === "projection.patch" && (event.data?.operations || []).some(({ value }) =>
        value?.name === "image" && (value.result || typeof value.ok === "boolean"))))) {
      void refreshImageReadiness();
      if (imageTimingVisible()) void refreshImageTiming();
    }
    if (agentMemoryVisible() &&
        ["snapshot", "active.changed", "selection.changed", "config.changed"].includes(event.type) &&
        agentMemorySelection().key !== settingsState.memorySelectionKey) void refreshAgentMemory();
	if (settingsState.open && settingsState.activeSection === "permissions" && ["snapshot", "config.changed"].includes(event.type)) {
	  const profile = (store.profiles || store.config.profiles)?.active || "";
	  if (profile !== settingsState.permissionProfile) void refreshPermissionLists();
	}
	if (event.type === "model.state") {
	  const row = sheet.querySelector(`[data-managed-model="${CSS.escape(event.data.connection_id)}"]`);
	  if (row) updateManagedModelRow(row,event.data); else if (settingsState.open) render();
	  return;
	}
	if (event.type === "notification.changed") settingsState.notificationStatus = event.data || settingsState.notificationStatus;
    // the walk reports each address as it lands, and the sheet
    // shows it in the one waiting element, determinate: addresses tried of the total,
    // with the line naming the address in hand and what it found.
    if (event.type === "connection.discovering") {
      const connectionID = event.data?.connection_id || "";
      probeMessages.set(connectionID, {
        ...(probeMessages.get(connectionID) || {}),
        // the line names the PHASE, not the raw verdict. One step per
        // address when no port was typed, counted, so the bar is determinate.
        walking: {
          line: probePhaseLine(event.data),
          processed: Number(event.data?.tried) || 0,
          total: Number(event.data?.total) || 0,
        },
      });
      // The bar is moved in place rather than by a render: "connection.discovering"
      // is not in the render list below, and a full render of the sheet mid-walk
      // would take the focus out of the field he was typing in.
      const moved = probeMessages.get(connectionID).walking;
      for (const bar of sheet.querySelectorAll(`[data-probe-wait="${CSS.escape(connectionID)}"] .wait`)) {
        bar.querySelector(".wait-line").textContent = moved.line;
        setWaitProgress(bar, moved);
      }
    }
    if (event.type === "connection.probed") {
      const connectionID = event.data?.connection_id || "";
      const findings = event.data?.capabilities?.findings || event.data?.findings || [];
      const failed = findings.find((value) => String(value).startsWith("probe failed:"));
      const full = failed ? String(failed).slice(13).trim() : "";
      const address = connectionList().find((connection) => connection.id === connectionID)?.base_url || "";
      probeMessages.set(connectionID, { ...(probeMessages.get(connectionID) || {}), walking: null, message: failed ? connectionFailureSentence(full, address) : "Test passed", detail: full, alarm: !!failed });
    }
    if (
      settingsState.open && (
      [
        "init",
        "snapshot",
        "active.changed",
        "config.changed",
		"notification.changed",
		"update.changed",
        "connection.probed",
        "connection.health",
      ].includes(event.type) || (event.type === "projection.patch" && (event.data?.operations || []).some((operation) =>
        operation.path === "/budget" ? budgetShownChanged(event.session_id || event.data?.session_id) :
        ["/label", "/agent_id", "/connection_id", "/agent_name", "/b_connection", "/role", "/runnable", "/not_runnable_reason", "/tools", "/memory_path", "/memory_content", "/agent_memory_path", "/agent_memory_content", "/closed"].includes(operation.path))))
    )
      render();
    if (settingsState.open && event.type === "snapshot") {
	  refreshNotificationStatus();
    }
  });
}

sheet.addEventListener("input", (event) => {
  if (event.target.matches(".image-timeout")) setImageTimeoutDraft(event.target.value);
});

export function openSettings(section = "") {
  if (!settingsState.open && (!store.loaded || !panelStyles?.sheet)) { pendingSettings = section; return; }
  if (settingsState.open && section && section.split("/")[0] !== settingsState.activeSection) { void showSettingsDestination("settings-section", section); return; }
  const started = performance.now();
  if (!settingsState.open) {
    errors.clear();
    probeMessages.clear();
    settingsState.errorPanel = "";
    settingsState.registeredFolders = [];
    settingsState.rememberedApprovals = null;
  }
  if (section) selectSettingsSection(section);
  notePage(settingsState.activeSection);
  settingsState.open = true;
  lastFocus = document.activeElement;
  // app.css dresses this sheet and the two panels it adopts, and
  // nothing else on screen, so it is switched on with the sheet.
  setSheetStyles(true);
  document.body.classList.add("settings-open");
  backdrop.hidden = false;
  sheet.hidden = false;
  sheet.setAttribute("aria-hidden", "false");
  writeSettingsAddress();
  render(true);
  setChatInert(true);
	refreshNotificationStatus(); refreshSignInStart();
  if (settingsState.activeSection === "permissions") void refreshPermissionLists();
  if (agentMemoryVisible()) void refreshAgentMemory();
  void refreshBrokerStatus().then(() => { if (settingsState.open && settingsState.activeSection === "devices") render(); });
  watchBrokerPairing();
  void refreshCredentials().then(() => { if (settingsState.open && ["agents", "credentials"].includes(settingsState.activeSection)) render(); });
  if (settingsState.activeSection === "storage") void refreshStorage();
  if (settingsState.activeSection === "about") { refreshAbout(); showAgentNetwork(); }
  if (settingsState.activeSection === "devices") void refreshAccount(renderActiveAccount);
  if (imageSkillsVisible()) void refreshImageReadiness();
  if (imageTimingVisible()) void refreshImageTiming();
  requestAnimationFrame(() => {
    const rail = sheet.querySelector(".settings-nav");
    const selected = rail?.offsetWidth ? rail.querySelector("button.selected") : sheet.querySelector("#settings-section-picker");
    selected?.focus({ preventScroll: true });
  });
  recordViewMount("settings", performance.now() - started);
}

export function closeSettings(surface = "chat") {
  pendingSettings = null;
  settingsState.newModel = null;
  if (!settingsState.open) return;
  discardConnectionDrafts([...drafts.keys()].filter((path) => path.startsWith("connections.") && (serverDraftPaths.has(path) || !path.endsWith(".stop_when_idle_minutes"))));
  const returnFocus = lastFocus;
  settingsState.open = false;
  renderedSettingsView = "";
  settingsScroll.clear();
  cancelConfirmation(false);
  settingsState.pressedControl = null;
  windowErrors.clear();
  for (const timer of revealTimers.values()) clearTimeout(timer);
  revealTimers.clear();
  revealedKeys.clear();
  shownKeys.clear();
  if (!settingsState.connectorBusy) clearConnectorEditor();
  settingsState.trustedFolderEditor = null;
  actionDrafts.delete("trusted-folder-path");
  if (settingsState.brokerWatch) {
    clearInterval(settingsState.brokerWatch);
    settingsState.brokerWatch = null;
  }
  // The panels go home before the sheet is hidden, so they are never left
  // inside a hidden surface where the next render would wipe them.
  returnAdoptedPanels();
  unmountPanels();
  setSheetStyles(false);
  sheet.hidden = true;
  sheet.setAttribute("aria-hidden", "true");
  backdrop.hidden = true;
  setChatInert(false);
  document.body.classList.remove("settings-open");
  history.replaceState(null, "", `${location.pathname}${location.search}`);
  returnFocus?.focus();
  requestAnimationFrame(() => returnFocus?.focus());
  navigationSurfaceReady(surface, store);
  // Settings closes to the view it opened from. From inside this
  // another document, so closing goes back rather than leaving the operator
  // somewhere he never asked for.
  // beneath like every other section.
  openedFrom = "";
}

function setChatInert(value) {
  for (const node of document.querySelectorAll("#chat-budget, #chat-log, #chat-composer, #panel-surface, .chat-list-panel, .chat-list-handle")) {
    if (sheet.contains(node)) continue;
    node.inert = value;
  }
}

export async function leaveSettingsForChat() {
  if (!await confirmSettingsDeparture()) return;
  if (sheet.contains(document.activeElement)) document.activeElement.blur();
  openedFrom = "";
  closeSettings("chat");
}

export function render(force = false) {
  if (!force && (sheet.contains(settingsState.pressedControl) || (settingsState.protectedSelect === document.activeElement && sheet.contains(settingsState.protectedSelect)))) {
    settingsState.deferredSettingsRender = true;
    return;
  }
  settingsState.deferredSettingsRender = false;
  const active = store.sessions[store.active];
  const priorView = renderedSettingsView;
  const tableScrolls = [...sheet.querySelectorAll(".agent-model-table-wrap")].map(node=>[node.scrollLeft,node.scrollTop]);
  const openCapabilityAnchor = sheet.querySelector(".agent-capability-menu:not([hidden])")?.previousElementSibling;
  const openCapability = openCapabilityAnchor?.dataset.id;
  if (priorView) settingsScroll.set(priorView, sheet.querySelector(".settings-content")?.scrollTop || 0);
  renderedSettingsView = settingsState.activeSection === "agents"
    ? `agents/${visibleAgentTab()}/${visibleAgentTab() === "roster" ? "" : settingsAgentID()}`
    : settingsState.activeSection;
  if (settingsState.activeSection === "agents") loadAgentPageData();
  else settingsState.ownedSkillsView = null;
  const focusedInput = document.activeElement?.matches("input.setting-input, textarea.setting-input") ? document.activeElement : null;
  const focusKey = controlKey(document.activeElement);
  const secretValues = new Map(
    [...sheet.querySelectorAll('input[type="password"]')]
      .map((input) => [controlKey(input), input.value])
      .filter(([key, value]) => key && value),
  );
  detailTexts.clear();
  for (const [id, result] of probeMessages) if (result?.detail) detailTexts.set(`connection:${id}`, result.detail);
  const content = {
    // The two adopted panels are drawn by app.js, not here: this leaves the
    // seat and the nodes are moved into it below.
    activity: () => '<div data-adopt="activity-panel"></div>',
    // there and this body is only what is shown when it cannot. The availability rule
    // that used to decide whether the tab existed decides that and nothing else: the
    // entry is always here.
    agents: () => {
      if (settingsState.newModel) return addModelForm(settingsState.newModel);
      if (settingsState.newAgent) return addAgentForm();
      const context = settingsPageContext(active);
      const limits = (tool) => renderGeneralPage("limits", active, context, tool);
      context.ownedSkills = settingsState.ownedSkillsView?.rows || [];
      return renderProfilesPage({
        ...context, agentData, memoryAgent: settingsState.memoryAgent, agentTab: visibleAgentTab(), renderSkills: (id, owned) => renderSkillsPage({ ...context, selectedAgent: id, globalControls: id === agentKey(store.config.agents?.[0]), limits: id === agentKey(store.config.agents?.[0]) ? limits : undefined, ownedSkills: owned || [] }),
        renderMemoryLimit: () => limits("memory"),
      }) + renderConnectionsPage(context) + renderContextPage(active, context);
    },
    sessions: () => renderGeneralPage("sessions", active, settingsPageContext(active)),
    tools: () => renderGeneralPage("tools", active, settingsPageContext(active)),
    memory: () => renderGeneralPage("memory", active, settingsPageContext(active)),
    permissions: () => renderSecurityPage("permissions", active, settingsPageContext(active)) + renderRunPage(settingsPageContext(active)),
    credentials: () => renderSecurityPage("credentials", active, settingsPageContext(active)),
    appearance: () => renderChatsPage({ ...settingsPageContext(active), kokoro, kokoroRequested: settingsState.kokoroRequested }),
    notifications: () => renderNotificationsPage(settingsPageContext(active)),
    devices: () => {
      const context = settingsPageContext(active);
      return renderSecurityPage("phone", active, context) + subhead("Account") + renderAccountPage(context);
    },
    storage: () => renderWorkspacePage(settingsPageContext(active)),
    about: () => {
      const context = settingsPageContext(active);
      return renderAboutPage(context) + renderEffectivePromptEntry() + renderSecurityPage("advanced", active, context) + renderMergeSummariesRow(context) + renderAgentNetwork(context);
    },
    session: () => renderSecurityPage("session", active, settingsPageContext(active)),
  };
  const label = sectionLabels.find(([id]) => id === settingsState.activeSection)?.[1] || "Settings";
  // an adopted panel is put back in its source holder before the
  // sheet is rewritten. Assigning innerHTML destroys whatever is inside, and
  // the panels are the only nodes here that cannot be rebuilt from a string.
  returnAdoptedPanels();
  if(openCapabilityAnchor) settingMenus.get(openCapabilityAnchor)?.close();
  sheet.innerHTML = `
    <header class="settings-head">
      <div><strong>Settings</strong><span data-save-status role="status" class="${settingsState.settingsSaveAlarm ? "alarm" : ""}">${html(settingsState.settingsSaveMessage)}</span></div>
      <div class="settings-head-actions"><button type="button" data-action="close" aria-label="Close" title="Close">×</button></div>
    </header>
    <div class="settings-layout">
      <nav class="settings-nav" aria-label="Settings sections">
        ${navSections().map(([id, name, heading]) => `${heading ? `<span class="settings-nav-group">${heading}</span>` : ""}<button type="button" class="${id === settingsState.activeSection ? "selected" : ""}" data-action="settings-section" data-id="${id}" aria-current="${id === settingsState.activeSection ? "page" : "false"}">${name}</button>`).join("")}
      </nav>
      <label class="settings-compact-nav" for="settings-section-picker"><span class="sr-only">Settings section</span><select id="settings-section-picker" class="settings-section-picker setting-input">${navSections().map(([id, name]) => `<option value="${id}" ${id === settingsState.activeSection ? "selected" : ""}>${name}</option>`).join("")}</select></label>
      <div class="settings-content" tabindex="-1">${group(label, content[settingsState.activeSection](), settingsState.activeSection)}${confirmPopover()}${errorPanelMarkup()}</div>
    </div>`;
  adoptPanels();
  layOutSettings();
  const contentNode = sheet.querySelector(".settings-content");
  contentNode.scrollTop = settingsScroll.get(renderedSettingsView) || 0;
  for (const input of sheet.querySelectorAll('input[type="password"]')) {
    const value = input.id === "discord-webhook-url" ? settingsState.webhookDraft : input.dataset.newField ? settingsState.newModel?.api_key : secretValues.get(controlKey(input));
    if (value) input.value = value;
  }
  [...sheet.querySelectorAll(".agent-model-table-wrap")].forEach((node,index)=>{ if(tableScrolls[index]) node.scrollTo(...tableScrolls[index]); });
  for (const [id, value] of actionDrafts) {
    const input = sheet.querySelector(`#${CSS.escape(id)}`);
    if (input) input.value = value;
  }
  for (const node of sheet.querySelectorAll("[data-setting-face]")) node.style.fontFamily = `"${node.dataset.settingFace}", sans-serif`;
  for (const node of sheet.querySelectorAll("[data-setting-colour]")) node.style.color = node.dataset.settingColour;
  let focusNode = [...sheet.querySelectorAll("button, input, textarea, select, summary")]
    .find((node) => focusKey && controlKey(node) === focusKey);
  if (!focusNode && focusKey && priorView !== renderedSettingsView && settingsState.activeSection === "agents") {
    focusNode = sheet.querySelector(visibleAgentTab() === "roster" ? `.agent-roster-row[data-agent-id="${CSS.escape(settingsAgentID())}"]` : '.agent-navigation [aria-current="page"]');
  }
  // Retain the input itself: number fields do not expose selectionStart, and
  // rebuilding one between Select All and Delete loses its selection.
  if (focusedInput && focusNode && focusedInput.value === focusNode.value) {
    focusedInput.disabled = focusNode.disabled;
    focusNode.replaceWith(focusedInput);
    focusNode = focusedInput;
  }
  if (focusNode?.matches(".settings-nav button:not(.selected)") && priorView !== renderedSettingsView) focusNode = sheet.querySelector(".settings-nav button.selected");
  restoringSettingsFocus = true;
  focusNode?.focus({ preventScroll: true });
  restoringSettingsFocus = false;
  refreshSaveStatus();
  if (settingsState.revealCredentialError) {
    settingsState.revealCredentialError = false;
    contentNode.querySelector('.credential-form [aria-invalid="true"]')?.focus();
  }
  for (const menu of sheet.querySelectorAll(".setting-menu")) {
    const anchor = menu.previousElementSibling;
    const aligned = menu.classList.contains("agent-capability-menu") || menu.classList.contains("model-action-menu") || menu.parentElement.classList.contains("voice-menu");
    settingMenus.set(anchor, registerMenu(menu, { anchor, align: aligned ? "end" : null, escapeFocus: () => anchor, onClose: () => anchor.setAttribute("aria-expanded", "false") }));
    if(openCapability && anchor.dataset.id===openCapability){settingMenus.get(anchor).open();anchor.setAttribute("aria-expanded","true");}
  }
  if (settingsState.activeSection === "appearance" && (!kokoro || kokoro.active && !kokoroLoading && !kokoroTimer)) void syncKokoro();
  if (settingsState.activeSection === "appearance" && !fontsLoaded) void refreshFonts(false);
  syncLanguageSetup();
  // THE BAR, NOT THE WORD. Test showed the bare text "testing" on the
  // control and, unless the walk happened to emit events, nothing else — "there are
  // still no loading bars. i hit test and it just says testing and goes back to that
  // port". The element goes INSIDE the control that was pressed, with the phase line,
  // and is gone when the result renders.
  for (const seat of sheet.querySelectorAll("[data-probe-wait]")) {
    const walking = probeMessages.get(seat.dataset.probeWait)?.walking;
    if (!walking) continue;
    seat.replaceChildren(waitElement(document, { line: walking.line, processed: walking.processed, total: walking.total }));
  }
  // The Evaluation Harness runs a known ten briefs per arm, so its bar is
  // determinate and its line is the count with the arm named — the mode
  // @consequence-if-false allows for is not needed, because the server counts.
  for (const seat of sheet.querySelectorAll("[data-harness-wait]")) {
    const walking = probeMessages.get(seat.dataset.harnessWait)?.harnessWalking;
    if (!walking) continue;
    seat.replaceChildren(waitElement(document, { line: walking.line, processed: walking.processed, total: walking.total }));
  }
  // the same element in the About page's update row, determinate while
  // the download is the stage in hand — the release manifest names the size, so the
  // bytes are real — and indeterminate for every stage that reports no fraction.
  for (const seat of sheet.querySelectorAll("[data-update-wait]")) {
    const total = Number(seat.dataset.updateTotal || 0);
    const processed = Number(seat.dataset.updateProcessed || 0);
    seat.replaceChildren(waitElement(document, {
      line: seat.dataset.updateLine || "starting the update",
      processed: total > 0 ? processed : null,
      total: total > 0 ? total : null,
    }));
  }
  // a Save control is only ever as live as the drafts, and the
  // markup is written before this render knows them, so the same refresh that
  // typing calls runs here too.
  refreshSaveStatus();
  placeConfirmPopover();
  navigationSurfaceReady("settings", store);
}

// WebView can populate its voices after the sheet opens. Keep the menu and its anchor mounted.
globalThis.speechSynthesis?.addEventListener?.("voiceschanged", () => {
  if (!settingsState.open || settingsState.activeSection !== "appearance") return;
  const control = sheet.querySelector(".voice-menu");
  if (!control) return;
  const template = document.createElement("template");
  template.innerHTML = voiceSetting({store, menuSetting, kokoro});
  const updated = template.content.querySelector(".voice-menu");
  control.firstElementChild.firstElementChild.textContent = updated.firstElementChild.textContent;
  control.lastElementChild.replaceChildren(...updated.lastElementChild.children);
  settingMenus.get(control.firstElementChild)?.reposition();
});

export async function refreshFonts(refresh) {
  const reopen = refresh && sheet.querySelector('[data-menu-path="chat.typeface"]')?.getAttribute("aria-expanded") === "true";
  try {
    const answer = await api(`/api/fonts${refresh ? "?refresh=1" : ""}`, undefined, "GET");
    if (Array.isArray(answer?.families) && answer.families.length) fontFamilies = answer.families;
    fontsLoaded = true;
    if (settingsState.open && settingsState.activeSection === "appearance") {
      render();
      if (reopen) {
        const anchor = sheet.querySelector('[data-menu-path="chat.typeface"]');
        settingMenus.get(anchor)?.open();
        anchor?.setAttribute("aria-expanded", "true");
      }
    }
  } catch { fontsLoaded = true; }
}

// corrected at by the journey walking it: the rect
// was captured AT THE CLICK and the render that follows moves the page — the armed
// row grows, a refusal appears — so on a scrolled sheet the question opened 400px
// below the control it belonged to and off the bottom of the screen. Measured:
// control at 462, popover at 870, not visible.
//
// The position is taken AFTER the render, from the control's own live rectangle, in
// the scroller's coordinates. Nothing is captured that a layout can invalidate.
function placeConfirmPopover() {
  const popover = sheet.querySelector(".confirm-popover");
  if (!popover || !settingsState.confirmPending) return;
  const selector = `[data-action="${settingsState.confirmPending.action}"]${settingsState.confirmPending.id ? `[data-id="${CSS.escape(settingsState.confirmPending.id)}"]` : ""}`;
  const action = sheet.querySelector(selector);
  const control = action?.closest(".model-action-menu")?.previousElementSibling || action;
  if (!control) return;
  registerMenu(popover, { anchor: control, align: control.closest(".model-name-cell") ? "start" : "end", escapeFocus: () => control, onClose: () => { cancelConfirmation(false); popover.remove(); } });
}

// the two panels are MOVED between their source holder and the open
// sheet. Moving rather than copying is the whole point — the nodes carry
// the listeners app.js set, and the renderers write into them by id, so a rebuilt
// copy would be a second, dead set of controls.
function setSheetStyles(on) {
  // sheet beside app.css rather than linked by a document of its own.
  if (panelStyles) panelStyles.media = on ? "all" : "not all";
}

function returnAdoptedPanels() {
  const sources = document.getElementById("panel-sources");
  if (!sources) return;
  const activity = sheet.querySelector("#activity-panel"), picker = sheet.querySelector(".activity-profile-picker");
  if (activity && picker) activity.prepend(picker);
  for (const panel of sheet.querySelectorAll("#agents-panel, #activity-panel")) sources.append(panel);
}

function adoptPanels() {
  let adopted = false;
  for (const slot of sheet.querySelectorAll("[data-adopt]")) {
    const panel = document.getElementById(slot.dataset.adopt);
    if (!panel) continue;
    panel.inert = false;
    slot.append(panel);
    if (panel.id === "activity-panel") sheet.querySelector("[data-activity-picker]")?.append(panel.querySelector(".activity-profile-picker"));
    adopted = true;
  }
  // The renderers run only while a panel is on screen; off it they would draw
  // into nodes nobody can see, once per event.
  if (sheet.querySelector("#agents-panel, #activity-panel")) mountPanels();
  else unmountPanels();
  const agentPanel = sheet.querySelector("#agents-panel");
  if (agentPanel) {
    const tab = visibleAgentTab();
    agentPanel.querySelector(".panel-agent-group").hidden = tab !== "detail";
    agentPanel.querySelector("#panel-agent-memory").hidden = tab !== "memory";
  }
  void adopted;
}

export function showAgentNetwork() {
  void refreshAgentNetwork(() => { if (settingsState.open && settingsState.activeSection === "about") render(); });
}

export function settingsPageContext(active) {
  const currentProfile = (store.profiles || store.config.profiles)?.active || "";
  const currentPermissions = settingsState.permissionProfile === currentProfile;
  return {
    active, store, selectedAgent: settingsAgentID(), expanded, advancedConnections, drafts, errors, probeMessages, typedModels, checkingWindows, windowErrors, capabilityWrites, trustedFolderEditor: settingsState.trustedFolderEditor, connectorEditor: settingsState.connectorEditor, connectorBusy: settingsState.connectorBusy, workspaceState: settingsState.workspaceState, registeredFolders: currentPermissions ? settingsState.registeredFolders : [], operatorFileState: settingsState.operatorFileState, standingGrants: (currentPermissions && settingsState.rememberedApprovals) || store.standing_grants || [], grantKindFilter: settingsState.grantKindFilter, actionDrafts, skillPreview: settingsState.skillPreview, shareableNotes: settingsState.shareableNotes, languageSetup: settingsState.languageSetup,
    memoryFacts: settingsState.memorySelectionKey === agentMemorySelection().key ? settingsState.memoryFacts : null,
    brokerStatus: settingsState.brokerStatus, brokerMessage: settingsState.brokerMessage, brokerAlarm: settingsState.brokerAlarm, phoneAccess: settingsState.phoneAccess, phoneAccessOpen: settingsState.phoneAccessOpen, phoneAccessError: settingsState.phoneAccessError,
    credentialList: settingsState.credentialList, credentialQuery, credentialMessage: settingsState.credentialMessage, credentialAlarm: settingsState.credentialAlarm, credentialErrorField: settingsState.credentialErrorField, credentialDevice: settingsState.credentialDevice, credentialProvider: settingsState.credentialProvider, credentialKind: settingsState.credentialKind, credentialEditName: settingsState.credentialEditName, browserDataBytes: settingsState.browserDataBytes, storageUsage: settingsState.storageUsage, storageDeleteResult: settingsState.storageDeleteResult,
    connectionList,
    modelSelected: settingsState.modelSelected, modelTab: settingsState.modelTab,
    notificationStatus: settingsState.notificationStatus, notificationBusy: settingsState.notificationBusy, notificationEditing: settingsState.notificationEditing, notificationMessage: settingsState.notificationMessage, notificationAlarm: settingsState.notificationAlarm, signInStart: settingsState.signInStart,
    row, subhead, field, text, number, numberControl, textarea, secret, toggle, choices, selectSetting, approvalChoices, menuSetting, pendingValue,
    fontFamilies: () => fontFamilies,
    copyRow, currentValue, issue, connectionReason, html, attr, errorMarkup,
  };
}
document.addEventListener("focusin", placeSettingTip);
document.addEventListener("pointerover", placeSettingTip);
