import { api, reduce, setActive, store, subscribe } from "./bus.js";
import { operatorStatusView } from "./operator-status.js";
import { navigationSurfaceReady, recordViewMount } from "./navigation-telemetry.js";
import { notePage } from "./page-health.js";
import { connectionActions, connectionFailureSentence, renderConnectionsPage, updateManagedModelRow, setImageReadiness, setImageTestLine, setImageTiming, setImageTimeoutDraft, setImageTesting } from "./settings-connections.js";
import { aboutActions, renderAboutPage } from "./settings-about.js";
import { accountActions, refreshAccount, renderAccountPage, runAccountAction } from "./settings-account.js";
import { speech } from "./response-actions.js";
import { chatActions, renderChatsPage, voiceSetting } from "./settings-chats.js";
import { generalActions, renderGeneralPage } from "./settings-general.js";
import { renderContextPage } from "./settings-context.js";
import { effectivePromptActions, openEffectivePrompt, renderEffectivePromptEntry } from "./settings-effective-prompt.js";
import { renderRunPage } from "./settings-run.js";
import { notificationActions, renderNotificationsPage } from "./settings-notifications.js";
import { profileActions, renderProfilesPage } from "./settings-profiles.js";
import { renderSkillsPage, skillActions } from "./settings-skills.js";
import { renderSecurityPage, securityActions } from "./settings-security.js";
import { renderWorkspacePage, workspaceActions, setChildFolder } from "./settings-workspace.js";
import { setWaitProgress, waitElement } from "./wait.js";
import { agentKey, assignedConnection } from "./panel-lifetime.js";
import { chooseSettingsAgent, editAgent, mountPanels, settingsAgentID, unmountPanels } from "./app.js";
import { listRegisteredFolders } from "./repositories.js";
import { registerMenu, requestConfirmation } from "./menu-behavior.js";

const sheet = document.getElementById("settings-page");
let kokoro, kokoroRequested = false, kokoroTimer, kokoroLoading = false;

async function syncKokoro(method = "GET", cancel = false) {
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
    if (open && activeSection === "appearance") {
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
    if (kokoro?.active && open && activeSection === "appearance") kokoroTimer = setTimeout(syncKokoro, 700);
  }
}
const backdrop = document.getElementById("settings-backdrop");
const expanded = new Set();
const advancedConnections = new Set();
const drafts = new Map();
const draftKinds = new Map();
const contextDrafts = new Map();
const serverDraftPaths = new Set();
const errors = new Map();
let shareableNotes = [];
let memoryFacts = null;
let memoryRequest = 0;
let memorySelectionKey = "";
let ownedSkillsView;
const agentData = new Map();
let agentDataKey = "";
let memoryAgent = "";
let newAgent = null;
let newAgentBaseline = "";
let languageSetup = { key: "", rows: [], error: "" }, languageRequest = 0, languageTimer;
const detailTexts = new Map();
let errorPanel = "";
// the connections whose model the operator chose to type by hand. Not a
// draft, because a draft is a configuration path and this is a choice about the
// control rather than a value to save.
const typedModels = new Set();
const probeMessages = new Map();
const fieldNotes = new Map();
const shownKeys = new Set();
const revealedKeys = new Map();
const revealTimers = new Map();
let open = false;
let pendingSettings = null;
const panelStyles = document.getElementById("panel-styles");
function openWhenReady() {
  if (pendingSettings === null || !store.loaded || !panelStyles?.sheet) return;
  const section = pendingSettings;
  pendingSettings = null;
  openSettings(section);
}
panelStyles?.addEventListener("load", openWhenReady);
let webhookDraft = "";
const fieldBaselines = new Map();
const pendingActions = new Map();
let pageSaving = false;
let lastFocus = null;
let shellCredentialMessage = "";
let shellCredentialAlarm = false;
let serviceAccountStatus = { loaded: false, supported: true, exists: false, administrator: false };
let serviceAccountBusy = false;
let serviceAccountMessage = "";
let serviceAccountSteps = [];
// the log path is SECONDARY TEXT under the one sentence, not a second
// message and not a paragraph of its own.
let serviceAccountLog = "";
// the broker's own state, refreshed while the sheet is open.
let brokerStatus = {};
let phoneAccess = null;
let phoneAccessOpen = false;
let phoneAccessError = "";
// the credential listing. It carries names, origins and dates and never a
// value, because the endpoint that answers it has none to give.
let credentialList = [];
let sshHosts = [];
let credentialQuery = "";
let browserDataBytes = null;
let storageUsage = null;
let storageDeleteResult = "";
function attr(value) {
  return html(value);
}

let newModel = null;
const checkingWindows = new Set(), windowErrors = new Map();
const capabilityWrites = new Set();
let trustedFolderEditor = null;
let connectorEditor = null, connectorBusy = false;
let credentialMessage = "";
let credentialAlarm = false;
let credentialErrorField = "";
let revealCredentialError = false;
let credentialDevice = {};
let credentialProvider = "entra";
let credentialKind = "";
let credentialEditName = "";
let brokerMessage = "";
let brokerAlarm = false;
let serviceAccountAlarm = false;
let hardeningStatus = { loaded: false, supported: true, applied: false };
let hardeningBusy = false;
let hardeningMessage = "";
let hardeningAlarm = false;
let notificationStatus = { configured: false, host: "" };
let notificationBusy = false;
let notificationEditing = false;
let notificationMessage = "";
let notificationAlarm = false, signInStart = { loaded: false, enabled: false, busy: false, error: "" };
let settingsSaving = false;
let settingsSaveDone = Promise.resolve();
let settingsSaveMessage = "";
let settingsSaveAlarm = false;
let activeSection = "agents";
let imageTimingRequest = 0, imageReadinessRequest = 0, imageTestController = null, imageTestScope = "";
let protectedSelect = null;
let deferredSettingsRender = false;
let pressedControl = null;
let restoringSettingsFocus = false;
let fontFamilies = ["IBM Plex Sans", "Atkinson Hyperlegible", "OpenDyslexic"];
let fontsLoaded = false;
const settingMenus = new WeakMap();
// The view another document was on when it sent us here; "" when the sheet was
// opened from inside this one, where it closes onto the chat beneath it.
let openedFrom = "";
let hardeningConnectionID = "";
let agentTab = "auto";
let renderedSettingsView = "";
const settingsScroll = new Map();
let skillPreview = null;
let skillPreviewPath = "";
let workspaceState = [];
let registeredFolders = [];
let rememberedApprovals = null;
let grantKindFilter = "all";
let permissionProfile = "";
let permissionsRequest = 0;
let operatorFileState = { attachment_files: 0, attachment_bytes: 0, instruction_found: [] };
const connectionList = () => Array.isArray(store.connections) ? store.connections : [];

// Settings sections in navigation order. Product help reads this same table.
const sectionLabels = [
  ["agents", "Agents & models", "Agent"],
  ["permissions", "Permissions", "Safety"], ["credentials", "Credentials"],
  ["appearance", "Look & voice", "App"], ["notifications", "Notifications"], ["devices", "Devices"], ["storage", "Storage"],
  ["activity", "Activity", "System"], ["about", "About"]
];

// The one line a page carries under its title, where the design gives one.
const sectionLines = {
  permissions: "What the agent may do without asking.",
  credentials: "The agent uses these by name and never sees the secret.",
};
// Addresses and callers that still name a page by its earlier id.
const sectionAliases = { connections: "agents", models: "agents", profiles: "agents", users: "agents", chats: "appearance", shell: "permissions", security: "permissions", repos: "storage", phone: "devices", account: "devices", advanced: "about" };

// `entry` is what the address asked for, read once by
// workspace.js before the shell rewrote it. `entry.from` is the view another
// document was on when it opened Settings, and closing returns there.
export function initSettings(entry = {}) {
  openedFrom = entry.from || "";
  window.addEventListener("beforeunload", event => { if (open && pageChanged()) { event.preventDefault(); event.returnValue = ""; } });
  backdrop.addEventListener("click", () => { if (open) void leaveSettingsForChat(); });
  document.addEventListener("settings.open", (event) => {
    const needed = event.detail?.credential;
    if (!needed) return openSettings(event.detail?.section);
    credentialEditName = "";
    credentialKind = ["key", "login"].includes(needed.kind) ? needed.kind : "sign-in";
    credentialProvider = needed.kind === "google" ? "google" : "entra";
    const prefix = credentialKind === "key" ? "credential" : credentialKind === "login" ? "credential-login" : `credential-${credentialProvider}`;
    if (needed.name) actionDrafts.set(`${prefix}-name`, needed.name);
    actionDrafts.set(`${prefix}-${credentialKind === "login" ? "origins" : "origin"}`, needed.origin || "");
    openSettings("credentials");
    requestAnimationFrame(() => sheet.querySelector("#credential-settings")?.scrollIntoView({ block: "start" }));
  });
  // Choosing a chat from the left list while Settings is open shows that chat.
  document.addEventListener("settings.close", (event) => {
		if (open) void leaveSettingsForChat().finally(() => event.detail?.after?.());
        else if (pendingSettings !== null) { pendingSettings = null; event.detail?.after?.(); }
	});
  document.addEventListener("agent-detail-changed", (event) => {
    if (!open || activeSection !== "agents") return;
    if (event.detail.action === "delete") agentTab = "roster";
    else if (event.detail.id) { chooseSettingsAgent(event.detail.id); agentTab = "detail"; }
    writeSettingsAddress();
    render();
  });
  document.addEventListener("release-history.error", () => {
    if (!open) return;
    settingsSaveMessage = "Could not open GitHub Releases.";
    settingsSaveAlarm = true;
    render();
  });
  document.addEventListener("keydown", (event) => {
		if (document.querySelector(".effective-prompt-dialog[open]")) return;
		if (open && event.key === "Enter" && !event.shiftKey && sheet.contains(event.target) && event.target.matches('input.setting-input[data-path], textarea.setting-input[data-path], input[data-field], #discord-webhook-url') && !event.target.closest(".connection-editor")) {
			event.preventDefault();
			event.target.blur();
			return;
		}
		if (open && (event.key === "Enter" || event.key === " ") && event.target.matches('.connection-row[data-action="connection-toggle"]')) {
			event.preventDefault();
			event.target.click();
			return;
		}
		// Escape answers the popover first, and cancels it.
		if (event.key === "Escape" && open && errorPanel) { errorPanel = ""; render(); return; }
		if (event.key === "Escape" && open && confirmPending) { cancelConfirmation(); return; }
		if (event.key === "Escape" && open) void leaveSettingsForChat();
    if (event.key === "Tab" && open) {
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
    if (event.target.matches(".settings-content select")) protectedSelect = event.target;
    if (!restoringSettingsFocus && event.target.matches("[data-credential-last]")) {
      const row = event.target.closest("label");
      const actions = row.nextElementSibling;
      if (actions?.matches(".settings-actions")) actions.scrollIntoView({ block: "nearest" });
    }
  });
  sheet.addEventListener("focusout", blur);
  sheet.addEventListener("change", change);
  sheet.addEventListener("pointerdown", (event) => {
    pressedControl = event.target.closest("button[data-action]");
		if (event.target.matches(".settings-content select")) protectedSelect = event.target;
		if (!event.target.matches('.setting-input[data-path$=".model"]')) return;
		void listConnectionModels(event.target.dataset.path.split(".")[1]);
	});
  for (const name of ["pointerup", "pointercancel"]) {
    document.addEventListener(name, () => {
      const pressed = pressedControl;
      if (!pressed) return;
      requestAnimationFrame(() => {
        if (pressedControl !== pressed) return;
        pressedControl = null;
        if (open && deferredSettingsRender) render();
      });
    }, true);
  }
  sheet.addEventListener("toggle", (event) => {
    if (!event.target.matches("details[data-connection-advanced], details[data-settings-advanced]")) return;
    const key = event.target.dataset.connectionAdvanced || event.target.dataset.settingsAdvanced;
    event.target.open ? advancedConnections.add(key) : advancedConnections.delete(key);
  }, true);
  sheet.addEventListener("toggle",event=>{if(newModel && event.target.matches("[data-new-sampling]")) newModel.advanced=event.target.open},true);
  sheet.addEventListener("change",event=>{
    const key=event.target.dataset.newField;
    if(!newModel||!key)return;
    if(key==="source") chooseNewServer(newModel,event.target.value);
    if(key==="base_url"||key==="api_key") newModel.pending=suggestModels(newModel);
    if(key==="model" && event.target.matches("select") && !event.target.value) {
      newModel.detected=null;
      updateNewModelControl(newModel);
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
    if(newAgent && event.target.closest("[data-add-agent]") && event.target.name) {
      newAgent[event.target.name] = event.target.multiple ? [...event.target.selectedOptions].map(option=>option.value) : ["private","skills"].includes(event.target.name) ? event.target.value==="true" : event.target.value; return;
    }
    if (event.target.dataset.agentField) { stageAgentField(event.target.dataset.agentId, event.target.dataset.agentField, event.target.multiple ? [...event.target.selectedOptions].map(option=>option.value) : event.target.value); return; }
    if (event.target.id === "discord-webhook-url") { webhookDraft = event.target.value; refreshSaveStatus(); return; }
    const key=event.target.dataset.newField;
    if(newModel && key && key!=="source"){
      newModel[key]=event.target.value;
      (newModel.edits ||= new Set()).add(key);
      if(key==="model" || key in samplingLimits) updateNewSampling(newModel);
      newModel.test++;
      if(key==="model") newModel.error=newModel.listError||"";
      newModelStatus(newModel,"");
      if(key==="base_url"||key==="api_key"){newModel.defaults=null;newModel.detected=null;updateNewModelControl(newModel);updateNewSampling(newModel);newModel.pending=null;newModel.revision++;newModel.listError=newModel.error=""}
      refreshSaveStatus();
      return;
    }
    if (event.target.id && event.target.matches('input:not([type="password"]):not(.setting-input[data-path]), textarea:not(.setting-input[data-path]), select[id^="connector-"], select[id^="phone-route-"]')) {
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
      settingsSaveMessage = "";
      settingsSaveAlarm = false;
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
      settingsSaveMessage = "";
      settingsSaveAlarm = false;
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
        agentMemorySelection().key !== memorySelectionKey) void refreshAgentMemory();
	if (open && activeSection === "permissions" && ["snapshot", "config.changed"].includes(event.type)) {
	  const profile = (store.profiles || store.config.profiles)?.active || "";
	  if (profile !== permissionProfile) void refreshPermissionLists();
	}
	if (event.type === "model.state") {
	  const row = sheet.querySelector(`[data-managed-model="${CSS.escape(event.data.connection_id)}"]`);
	  if (row) updateManagedModelRow(row,event.data); else if (open) render();
	  return;
	}
	if (event.type === "notification.changed") notificationStatus = event.data || notificationStatus;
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
      open && (
      [
        "init",
        "snapshot",
        "active.changed",
        "config.changed",
		"notification.changed",
		"update.changed",
		"shell.identity",
		"operator.context",
		"shell.credential",
        "connection.probed",
        "connection.health",
      ].includes(event.type) || (event.type === "projection.patch" && (event.data?.operations || []).some((operation) =>
        ["/label", "/agent_id", "/connection_id", "/agent_name", "/b_connection", "/role", "/runnable", "/not_runnable_reason", "/tools", "/memory_path", "/memory_content", "/agent_memory_path", "/agent_memory_content", "/budget", "/closed"].includes(operation.path))))
    )
      render();
    if (open && event.type === "snapshot") {
      refreshServiceAccountStatus();
      refreshHardeningStatus();
	  refreshNotificationStatus();
    }
  });
}

let aboutRefresh;
function refreshAbout() {
  if (aboutRefresh) return;
  aboutRefresh = api("/api/state?about=1", undefined, "GET").then(({ signature, update }) => {
    if (signature) store.signature = signature;
    if (update) store.update = update;
    if (open && activeSection === "about") render();
  }).catch(() => {}).finally(() => { aboutRefresh = null; });
}

function imageSkillsVisible() {
  return open && activeSection === "agents";
}

function imageTimingVisible() {
  return imageSkillsVisible();
}

function imageScopeQuery() {
  const query = new URLSearchParams();
  const agent = settingsAgentID();
  if (agent) query.set("agent", agent);
  if (store.selection?.session_id) query.set("session", store.selection.session_id);
  return query.size ? "?" + query : "";
}

function imageRoutingStamp() {
  const { provider, connection, model, comfyui } = store.config?.images || {};
  const chat = store.sessions[store.selection?.session_id];
  const configured = connectionList().map(item => [item.id, item.base_url, item.model]);
  return JSON.stringify([imageScopeQuery(), chat?.connection_id, provider, connection, model, comfyui, configured]);
}

async function refreshImageReadiness() {
  if (store.replay) return;
  const request = ++imageReadinessRequest;
  let readiness = null;
  try { readiness = await api("/api/images/readiness" + imageScopeQuery(), undefined, "GET"); } catch {}
  if (request !== imageReadinessRequest) return;
  if (imageTestScope && imageTestScope !== imageRoutingStamp()) {
    setImageTestLine("");
    imageTestScope = "";
  }
  setImageReadiness(readiness);
  if (imageSkillsVisible()) render();
}

async function refreshImageTiming() {
  if (store.replay) return;
  const request = ++imageTimingRequest;
  let timing = null;
  try { timing = await api("/api/images/timing" + imageScopeQuery(), undefined, "GET"); } catch {}
  if (request !== imageTimingRequest) return;
  setImageTiming(timing);
  if (imageTimingVisible()) render();
}

sheet.addEventListener("input", (event) => {
  if (event.target.matches(".image-timeout")) setImageTimeoutDraft(event.target.value);
});

export function openSettings(section = "") {
  if (!open && (!store.loaded || !panelStyles?.sheet)) { pendingSettings = section; return; }
  if (open && section && section.split("/")[0] !== activeSection) { void showSettingsDestination("settings-section", section); return; }
  const started = performance.now();
  if (!open) {
    errors.clear();
    probeMessages.clear();
    errorPanel = "";
    registeredFolders = [];
    rememberedApprovals = null;
  }
  if (section) selectSettingsSection(section);
  notePage(activeSection);
  open = true;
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
  refreshServiceAccountStatus();
	refreshHardeningStatus();
	refreshNotificationStatus(); refreshSignInStart();
  if (activeSection === "permissions") void refreshPermissionLists();
  if (agentMemoryVisible()) void refreshAgentMemory();
  void refreshBrokerStatus().then(() => { if (open) render(); });
  watchBrokerPairing();
  void refreshCredentials().then(() => { if (open) render(); });
  if (activeSection === "storage") void refreshStorage();
  if (activeSection === "about") refreshAbout();
  if (activeSection === "devices") void refreshAccount(renderActiveAccount);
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
  newModel = null;
  if (!open) return;
  discardConnectionDrafts([...drafts.keys()].filter((path) => path.startsWith("connections.") && (serverDraftPaths.has(path) || !path.endsWith(".stop_when_idle_minutes"))));
  const returnFocus = lastFocus;
  open = false;
  renderedSettingsView = "";
  settingsScroll.clear();
  cancelConfirmation(false);
  pressedControl = null;
  windowErrors.clear();
  for (const timer of revealTimers.values()) clearTimeout(timer);
  revealTimers.clear();
  revealedKeys.clear();
  shownKeys.clear();
  if (!connectorBusy) clearConnectorEditor();
  trustedFolderEditor = null;
  actionDrafts.delete("trusted-folder-path");
  if (brokerWatch) {
    clearInterval(brokerWatch);
    brokerWatch = null;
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

async function leaveSettingsForChat() {
  if (!await confirmSettingsDeparture()) return;
  if (sheet.contains(document.activeElement)) document.activeElement.blur();
  openedFrom = "";
  closeSettings("chat");
}

function render(force = false) {
  if (!force && (sheet.contains(pressedControl) || (protectedSelect === document.activeElement && sheet.contains(protectedSelect)))) {
    deferredSettingsRender = true;
    return;
  }
  deferredSettingsRender = false;
  const active = store.sessions[store.active];
  const priorView = renderedSettingsView;
  const tableScrolls = [...sheet.querySelectorAll(".agent-model-table-wrap")].map(node=>[node.scrollLeft,node.scrollTop]);
  const openCapabilityAnchor = sheet.querySelector(".agent-capability-menu:not([hidden])")?.previousElementSibling;
  const openCapability = openCapabilityAnchor?.dataset.id;
  if (priorView) settingsScroll.set(priorView, sheet.querySelector(".settings-content")?.scrollTop || 0);
  renderedSettingsView = activeSection === "agents"
    ? `agents/${visibleAgentTab()}/${visibleAgentTab() === "roster" ? "" : settingsAgentID()}`
    : activeSection;
  if (activeSection === "agents") loadAgentPageData();
  else ownedSkillsView = null;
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
      if (newModel) return addModelForm(newModel);
      if (newAgent) return addAgentForm();
      const context = settingsPageContext(active);
      const limits = (tool) => renderGeneralPage("limits", active, context, tool);
      context.ownedSkills = ownedSkillsView?.rows || [];
      return renderProfilesPage({
        ...context, agentData, memoryAgent, agentTab: visibleAgentTab(), renderSkills: (id, owned) => renderSkillsPage({ ...context, selectedAgent: id, globalControls: id === agentKey(store.config.agents?.[0]), limits: id === agentKey(store.config.agents?.[0]) ? limits : undefined, ownedSkills: owned || [] }),
        renderMemoryLimit: () => limits("memory"),
      }) + renderConnectionsPage(context) + renderContextPage(active, context);
    },
    sessions: () => renderGeneralPage("sessions", active, settingsPageContext(active)),
    tools: () => renderGeneralPage("tools", active, settingsPageContext(active)),
    memory: () => renderGeneralPage("memory", active, settingsPageContext(active)),
    permissions: () => renderRunPage(settingsPageContext(active)) + renderSecurityPage("permissions", active, settingsPageContext(active)),
    credentials: () => renderSecurityPage("credentials", active, settingsPageContext(active)),
    appearance: () => renderChatsPage({ ...settingsPageContext(active), kokoro, kokoroRequested }),
    notifications: () => renderNotificationsPage(settingsPageContext(active)),
    devices: () => {
      const context = settingsPageContext(active);
      return renderSecurityPage("phone", active, context) + subhead("Account") + renderAccountPage(context);
    },
    storage: () => renderWorkspacePage(settingsPageContext(active)),
    about: () => {
      const context = settingsPageContext(active);
      return renderAboutPage(context) + renderEffectivePromptEntry() + renderSecurityPage("advanced", active, context);
    },
    session: () => renderSecurityPage("session", active, settingsPageContext(active)),
  };
  const label = sectionLabels.find(([id]) => id === activeSection)?.[1] || "Settings";
  // an adopted panel is put back in its source holder before the
  // sheet is rewritten. Assigning innerHTML destroys whatever is inside, and
  // the panels are the only nodes here that cannot be rebuilt from a string.
  returnAdoptedPanels();
  if(openCapabilityAnchor) settingMenus.get(openCapabilityAnchor)?.close();
  sheet.innerHTML = `
    <header class="settings-head">
      <div><strong>Settings</strong><span data-save-status role="status" class="${settingsSaveAlarm ? "alarm" : ""}">${html(settingsSaveMessage)}</span></div>
      <div class="settings-head-actions"><button type="button" data-action="close" aria-label="Close" title="Close">×</button></div>
    </header>
    <div class="settings-layout">
      <nav class="settings-nav" aria-label="Settings sections">
        ${navSections().map(([id, name, heading]) => `${heading ? `<span class="settings-nav-group">${heading}</span>` : ""}<button type="button" class="${id === activeSection ? "selected" : ""}" data-action="settings-section" data-id="${id}" aria-current="${id === activeSection ? "page" : "false"}">${name}</button>`).join("")}
      </nav>
      <label class="settings-compact-nav" for="settings-section-picker"><span class="sr-only">Settings section</span><select id="settings-section-picker" class="settings-section-picker setting-input">${navSections().map(([id, name]) => `<option value="${id}" ${id === activeSection ? "selected" : ""}>${name}</option>`).join("")}</select></label>
      <div class="settings-content" tabindex="-1">${group(label, content[activeSection](), activeSection)}${confirmPopover()}${errorPanelMarkup()}</div>
    </div>`;
  adoptPanels();
  layOutSettings();
  const contentNode = sheet.querySelector(".settings-content");
  contentNode.scrollTop = settingsScroll.get(renderedSettingsView) || 0;
  for (const input of sheet.querySelectorAll('input[type="password"]')) {
    const value = input.id === "discord-webhook-url" ? webhookDraft : input.dataset.newField ? newModel?.api_key : secretValues.get(controlKey(input));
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
  if (!focusNode && focusKey && priorView !== renderedSettingsView && activeSection === "agents") {
    focusNode = sheet.querySelector(visibleAgentTab() === "roster" ? `.agent-roster-row[data-agent-id="${CSS.escape(settingsAgentID())}"]` : '.agent-navigation [aria-current="page"]');
  }
  // Retain the input itself: number fields do not expose selectionStart, and
  // rebuilding one between Select All and Delete loses its selection.
  if (focusedInput && focusNode && focusedInput.value === focusNode.value) {
    focusedInput.disabled = focusNode.disabled;
    focusNode.replaceWith(focusedInput);
    focusNode = focusedInput;
  }
  restoringSettingsFocus = true;
  focusNode?.focus({ preventScroll: true });
  restoringSettingsFocus = false;
  refreshSaveStatus();
  if (revealCredentialError) {
    revealCredentialError = false;
    contentNode.querySelector('.credential-form [aria-invalid="true"]')?.focus();
  }
  for (const menu of sheet.querySelectorAll(".setting-menu")) {
    const anchor = menu.previousElementSibling;
    const aligned = menu.classList.contains("agent-capability-menu") || menu.classList.contains("model-action-menu") || menu.parentElement.classList.contains("voice-menu");
    settingMenus.set(anchor, registerMenu(menu, { anchor, align: aligned ? "end" : null, escapeFocus: () => anchor, onClose: () => anchor.setAttribute("aria-expanded", "false") }));
    if(openCapability && anchor.dataset.id===openCapability){settingMenus.get(anchor).open();anchor.setAttribute("aria-expanded","true");}
  }
  if (activeSection === "appearance" && (!kokoro || kokoro.active && !kokoroLoading && !kokoroTimer)) void syncKokoro();
  if (activeSection === "appearance" && !fontsLoaded) void refreshFonts(false);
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
  if (!open || activeSection !== "appearance") return;
  const control = sheet.querySelector(".voice-menu");
  if (!control) return;
  const template = document.createElement("template");
  template.innerHTML = voiceSetting({store, menuSetting, kokoro});
  const updated = template.content.querySelector(".voice-menu");
  control.firstElementChild.firstElementChild.textContent = updated.firstElementChild.textContent;
  control.lastElementChild.replaceChildren(...updated.lastElementChild.children);
  settingMenus.get(control.firstElementChild)?.reposition();
});

async function refreshFonts(refresh) {
  const reopen = refresh && sheet.querySelector('[data-menu-path="chat.typeface"]')?.getAttribute("aria-expanded") === "true";
  try {
    const answer = await api(`/api/fonts${refresh ? "?refresh=1" : ""}`, undefined, "GET");
    if (Array.isArray(answer?.families) && answer.families.length) fontFamilies = answer.families;
    fontsLoaded = true;
    if (open && activeSection === "appearance") {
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
  if (!popover || !confirmPending) return;
  const selector = `[data-action="${confirmPending.action}"]${confirmPending.id ? `[data-id="${CSS.escape(confirmPending.id)}"]` : ""}`;
  const action = sheet.querySelector(selector);
  const control = action?.closest(".model-action-menu")?.previousElementSibling || action;
  if (!control) return;
  registerMenu(popover, { anchor: control, align: "end", escapeFocus: () => control, onClose: () => { cancelConfirmation(false); popover.remove(); } });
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
  for (const panel of sheet.querySelectorAll("#agents-panel, #activity-panel")) sources.append(panel);
}

function adoptPanels() {
  let adopted = false;
  for (const slot of sheet.querySelectorAll("[data-adopt]")) {
    const panel = document.getElementById(slot.dataset.adopt);
    if (!panel) continue;
    panel.inert = false;
    slot.append(panel);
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

function settingsPageContext(active) {
  const currentProfile = (store.profiles || store.config.profiles)?.active || "";
  const currentPermissions = permissionProfile === currentProfile;
  return {
    active, store, selectedAgent: settingsAgentID(), expanded, advancedConnections, drafts, errors, probeMessages, typedModels, checkingWindows, windowErrors, capabilityWrites, trustedFolderEditor, connectorEditor, connectorBusy, workspaceState, registeredFolders: currentPermissions ? registeredFolders : [], operatorFileState, standingGrants: (currentPermissions && rememberedApprovals) || store.standing_grants || [], grantKindFilter, actionDrafts, skillPreview, shareableNotes, languageSetup,
    memoryFacts: memorySelectionKey === agentMemorySelection().key ? memoryFacts : null, shellCredentialMessage, shellCredentialAlarm, serviceAccountStatus, serviceAccountBusy, serviceAccountLog, serviceAccountSteps,
    brokerStatus, brokerMessage, brokerAlarm, phoneAccess, phoneAccessOpen, phoneAccessError,
    credentialList, sshHosts, credentialQuery, credentialMessage, credentialAlarm, credentialErrorField, credentialDevice, credentialProvider, credentialKind, credentialEditName, browserDataBytes, storageUsage, storageDeleteResult,
    serviceAccountMessage, serviceAccountAlarm, hardeningStatus, hardeningBusy, hardeningMessage,
    hardeningAlarm, connectionList,
    notificationStatus, notificationBusy, notificationEditing, notificationMessage, notificationAlarm, signInStart,
    row, subhead, field, text, number, numberControl, textarea, secret, toggle, choices, selectSetting, approvalChoices, menuSetting, pendingValue,
    fontFamilies: () => fontFamilies,
    copyRow, currentValue, issue, connectionReason, html, attr, selectedHardeningConnectionID, operatorStatusView, errorMarkup,
  };
}

function refreshSaveStatus() {
  const status = sheet.querySelector("[data-save-status]");
  if (status) {
    status.textContent = settingsSaveMessage;
    status.classList.toggle("alarm", settingsSaveAlarm);
  }
  const save = sheet.querySelector('[data-action="settings-save"]');
  if (save) save.disabled = pageSaving || settingsSaving || !pageChanged();
  const discard = sheet.querySelector("[data-action=settings-discard]");
  if(discard) discard.disabled = pageSaving || settingsSaving || !pageChanged();
  const changed = new Set(dirtyPaths());
  for (const input of sheet.querySelectorAll(".agent-model-table input:not([type=password]),.agent-model-table textarea,.agent-model-table select")) {
    if(input.dataset.kind!=="secret") input.title=input.value;
  }
  for (const cell of sheet.querySelectorAll(".agent-model-table td")) {
    const fields = [...cell.querySelectorAll("[data-path],[data-agent-field]")];
    const skills=cell.querySelector("[data-agent-skills]");
    cell.classList.toggle("changed",fields.some(field=>changed.has(field.dataset.path) || pendingActions.has(`${field.dataset.agentId}:agent:${field.dataset.agentField}`)) || !!skills && [...pendingActions.keys()].some(key=>key.startsWith(`${skills.dataset.agentSkills}:skill:`) || key.startsWith(`${skills.dataset.agentSkills}:capture-pause:`)));
  }
}

function layOutSettings() {
  const group = sheet.querySelector(".settings-group");
  if (!group) return;
  for (const details of group.querySelectorAll("details")) {
    const section = document.createElement("section");
    for (const attribute of details.attributes) if (attribute.name !== "open") section.setAttribute(attribute.name, attribute.value);
    const summary = details.querySelector(":scope > summary");
    if (summary) { const heading = document.createElement("h4"); heading.append(...summary.childNodes); summary.replaceWith(heading); }
    section.append(...details.childNodes); details.replaceWith(section);
  }
  for (const container of [group, ...group.querySelectorAll("section")]) {
    if (container.matches(".settings-field-grid, .connection-editor, .server-card, .agent-capabilities")) continue;
    let grid;
    for (const child of [...container.children]) {
      if (!child.classList.contains("setting-row")) { grid = null; continue; }
      if (!grid) { grid = document.createElement("div"); grid.className = "settings-field-grid"; child.before(grid); }
      grid.append(child);
    }
  }
}

function dirtyPaths() {
  return [...drafts].filter(([path, raw]) => {
    if (errors.has(path)) return true;
    const [root, id, ...rest] = path.split(".");
    const parts = root === "connections" ? rest : path.split(".");
    const saved = parts.reduce((value, key) => value?.[key], root === "connections" ? connectionList().find(c => c.id === id) : store.config);
    const kind = draftKinds.get(path);
    if (kind === "secret") return !!raw;
    const baseline = fieldBaselines.has(path) ? draftValue(fieldBaselines.get(path), kind) : saved ?? draftValue("", kind);
    return JSON.stringify(draftValue(raw, kind)) !== JSON.stringify(baseline);
  }).map(([path]) => path);
}
function pendingValue(key, saved) { return pendingActions.get(key)?.value ?? saved; }
function stageAction(key, saved, value, run) {
  if (JSON.stringify(saved) === JSON.stringify(value)) pendingActions.delete(key);
  else pendingActions.set(key, { value, run });
  refreshSaveStatus();
}
function stageAgentField(id, field, value) {
  const agent = (store.config.agents || []).find(item => agentKey(item) === id);
  if (!agent) return;
  const saved = field === "tools" ? agent.toolset || [] : agent[field] ?? (typeof value === "boolean" ? false : "");
  const run = () => field === "b" ? api(`/api/agents/${encodeURIComponent(id)}/connection`, { action: "set", role: "b", connection_id: value }) : api("/api/agents", { action: "update", id, [field]: value });
  stageAction(`${id}:agent:${field}`, saved, value, run);
}
function pageChanged() { return !!(dirtyPaths().length || pendingActions.size || webhookDraft || newAgent && JSON.stringify(newAgent)!==newAgentBaseline || newModel?.model || newModel?.base_url && !newModel.source); }
async function savePage() {
  if (pageSaving) return false;
  pageSaving = true;
  refreshSaveStatus();
  try { return await savePageChanges(); }
  finally { pageSaving = false; refreshSaveStatus(); }
}
async function savePageChanges() {
  if (newAgent && JSON.stringify(newAgent)!==newAgentBaseline) {
    const confirm=sheet.querySelector("[data-action=agent-add-confirm]");
    if(confirm) await runAction(null,confirm,"agent-add-confirm","");
    if(newAgent) return false;
  }
  if (newModel && (newModel.model || newModel.base_url && !newModel.source)) {
    await submitNewModel(newModel, false);
    if (newModel) return false;
  }
  const paths = dirtyPaths();
  for (const path of paths.filter(path => path.endsWith(".stop_when_idle_minutes"))) {
    const raw = String(drafts.get(path));
    if (!raw.trim() || !Number.isInteger(Number(raw)) || Number(raw) < 0) {
      errors.set(path, "Enter a whole number of minutes, 0 or more");
      render(); return false;
    }
  }
  const submitted = paths.map(path => [path, drafts.get(path), draftKinds.get(path)]);
  if (!await saveSettings(paths, true)) return false;
  for (const [key, action] of [...pendingActions].sort(([a], [b]) => Number(a.endsWith(":agent:name")) - Number(b.endsWith(":agent:name")))) {
    try { await action.run(); pendingActions.delete(key); errors.delete(key); }
    catch (error) { errors.set(key, error.message); settingsSaveMessage = error.message; settingsSaveAlarm = true; render(); return false; }
  }
  if (webhookDraft) {
    await notificationAction("save", "", webhookDraft);
    if (notificationAlarm) { refreshSaveStatus(); return false; }
    webhookDraft = "";
  }
  discardConnectionDrafts([...drafts.keys()]);
  contextDrafts.clear();
  {
    try { reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") }); }
    catch (error) {
      for (const [path, value, kind] of submitted) { drafts.set(path, value); draftKinds.set(path, kind); errors.set(path, error.message); }
      settingsSaveMessage = `Could not refresh saved settings: ${error.message}`; settingsSaveAlarm = true; render(); return false;
    }
  }
  settingsSaveMessage = "Saved";
  settingsSaveAlarm = false;
  if (open) render();
  return true;
}
async function confirmSettingsDeparture() {
  if (!pageChanged()) { discardConnectionDrafts([...drafts.keys()]); return true; }
  const label = sectionLabels.find(([id]) => id === activeSection)?.[1] || "Settings";
  const save = await requestConfirmation(`Your changes on ${label} won't be saved.`, { confirmLabel: "Save", cancelLabel: "Leave without saving", dismissResult: null });
  if (save === null) return false;
  if (save) return savePage();
  discardConnectionDrafts([...drafts.keys()]); contextDrafts.clear(); pendingActions.clear(); webhookDraft = "";
  newModel = null; newAgent = null;
  return true;
}

function currentCodeProject() {
  const id = store.selection.session_id || store.active;
  const dir = store.sessions[id]?.workspace_dir || store.sessions[id]?.workspace || "";
  return open && activeSection === "agents" && !store.replay && id && dir
    ? { id, key: id + "\n" + dir } : null;
}

function syncLanguageSetup() {
  const project = currentCodeProject();
  if (!project) {
    clearTimeout(languageTimer);
    languageTimer = undefined;
    languageSetup = { key: "", rows: [], error: "" };
    languageRequest++;
  } else if (languageSetup.key !== project.key) {
    languageSetup = { key: project.key, rows: [], error: "" };
    void refreshLanguageSetup(project);
  }
}

async function refreshLanguageSetup(project) {
  clearTimeout(languageTimer);
  const request = ++languageRequest;
  let data;
  try {
    const result = await api(`/api/code/setup?session_id=${encodeURIComponent(project.id)}`, undefined, "GET");
    data = { key: project.key, rows: result.rows || [], error: "" };
  } catch (error) { data = { key: project.key, rows: [], error: error.message }; }
  if (request !== languageRequest || currentCodeProject()?.key !== project.key) return;
  if (JSON.stringify(data) !== JSON.stringify(languageSetup)) {
    languageSetup = data;
    render();
  }
  if (data.rows.some(row => row.state === "installing" || row.state === "checking")) {
    languageTimer = setTimeout(() => { if (currentCodeProject()?.key === project.key) void refreshLanguageSetup(project); }, 1000);
  }
}
function controlKey(node) {
  if (!node || !sheet.contains(node)) return "";
  return node.id || node.dataset?.newField || node.dataset?.path || (node.dataset?.agentField ? `${node.dataset.agentId}:${node.dataset.agentField}` : "") || [node.dataset?.action, node.dataset?.id || node.dataset?.setupAction].filter(Boolean).join(":") || node.getAttribute?.("aria-label") || "";
}

// the surface says WHICH SCOPE it is, once per group rather than
// once per row — an operator must never have to guess whether a change follows
// them to another profile. A machine-wide page is NOT marked: the absence is the
// statement, and marking both would be noise on every row of every page.
//
// The classification itself lives in Go (internal/config/scopes.go) and this is
// the list of NAV SECTIONS whose page edits one of those keys. A section that
// moves scope moves in both places, and settings-scope.test.mjs derives the
// second list from the first and fails when they disagree.
//
// These three, and why: Chats carries chat, run and context (it
// composes the Run and Context pages into itself); Agents carries agents;
// Notifications carries notifications. The first list shipped named
// "sessions" and "memory" instead -- two entries of the content map that are NOT
// in sectionLabels and so cannot be the active section at all -- and left Agents
// and Notifications, which an operator reaches from the nav, saying nothing. The
// test was written second and found it.
export const perProfileSections = new Set(["agents", "appearance", "notifications"]);

// separate d connection is configured at all. It decides what the section SHOWS.
// probePhaseLine turns one discovery attempt into the phase the operator is waiting
// through, in the words: connecting, then listing, then reading. The raw
// verdict stays in the note the result renders; a bar says what is happening NOW.
function probePhaseLine(data) {
  const address = data?.base_url || "the address";
  const result = String(data?.result || "");
  if (/model list answered/.test(result)) return `listing models at ${address}`;
  if (/wants an API key/.test(result)) return `${address} wants an API key`;
  if (/no model API/.test(result)) return `looking for the model list at ${address}`;
  return `connecting to ${address}`;
}

// from Settings > Chats. The availability rule never removes an entry (2ni (b));
// only this does.
function navSections() { return sectionLabels; }

function group(name, content, section = "") {
  const profiles = store.profiles || store.config.profiles || { active: "", names: [] };
  const scoped = perProfileSections.has(section) && (profiles.names || []).length > 1
    ? `<div class="setting-row settings-profile-row"><label>profile</label><div><select class="setting-input" data-profile-select>${profiles.names.map((name) => `<option value="${attr(name)}" ${name === profiles.active ? "selected" : ""}>${html(name)}</option>`).join("")}</select></div></div>`
    : "";
  const groupKeys = section === "models" ? ["connections"]
    : section === "agents" ? ["profiles"]
      : perProfileSections.has(section) ? ["config", "profiles"]
      : section === "permissions" ? "shell shell.trusted_folders".split(" ")
        : ["config"];
  const groupErrors = groupKeys.map((key) => errorMarkup(errors.get(key), `group:${key}`, "settings-group-error field-error")).join("");
  const line = sectionLines[section] ? `<p class="settings-page-line">${sectionLines[section]}</p>` : "";
  const actions = "";
  return `<section class="settings-group"><header class="settings-section-heading"><h2>${name}</h2>${actions}${section==="agents" && !newModel && !newAgent ? `<button type="button" data-action="settings-discard" ${pageChanged()?"":"disabled"}>Discard</button>`:""}${section==="agents" && (newModel || newAgent) ? "" : `<button type="button" data-action="settings-save" ${!pageChanged() || settingsSaving || pageSaving ? "disabled" : ""}>Save</button>`}</header>${line}${scoped}${groupErrors}${content}</section>`;
}

async function refreshWorkspaceState() {
	try { workspaceState = await api("/api/workspaces", undefined, "GET"); errors.delete("workspace"); }
	catch (error) { workspaceState = []; errors.set("workspace", error.message); }
	if (open && activeSection === "storage") render();
}

async function refreshPermissionLists() {
  const request = ++permissionsRequest;
  const profile = (store.profiles || store.config.profiles)?.active || "";
  if (permissionProfile !== profile) {
    permissionProfile = profile;
    registeredFolders = [];
    rememberedApprovals = null;
  }
  const [folders, grants] = await Promise.allSettled([listRegisteredFolders(), api("/api/standing-grants", undefined, "GET")]);
  if (request !== permissionsRequest || profile !== ((store.profiles || store.config.profiles)?.active || "")) return;
  if (folders.status === "fulfilled") { registeredFolders = folders.value; errors.delete("registered_folders"); }
  else { registeredFolders = []; errors.set("registered_folders", folders.reason.message); }
  if (grants.status === "fulfilled") { rememberedApprovals = grants.value.standing_grants || []; errors.delete("standing_grants"); }
  else errors.set("standing_grants", grants.reason.message);
  if (open && activeSection === "permissions") render();
}

function selectSettingsSection(section, agentID = "") {
  newModel = null; newAgent = null;
  const [path, query] = section.split("?");
  const [requested, tab] = path.split("/");
  const target = requested === "skills" ? "agents" : sectionAliases[requested] || requested;
  if (!sectionLabels.some(([id]) => id === target)) return;
  activeSection = target;
  if (target === "agents") {
    const chosen = agentID || new URLSearchParams(query).get("agent");
    chooseSettingsAgent(chosen);
    agentTab = requested === "skills" ? "skills" : ["skills", "memory"].includes(tab) ? tab
      : chosen || tab === "overview" || tab === "detail" ? "detail" : "auto";
  }
}

async function showSettingsDestination(action, id, agentID) {
  const target = sectionAliases[id.split("/")[0]] || id.split("/")[0];
  if (action === "settings-section" && target !== activeSection && !await confirmSettingsDeparture()) { render(true); return; }
  cancelConfirmation(false);
  if (action === "agent-tab") agentTab = id;
  else {
    const previousAgent = settingsAgentID();
    selectSettingsSection(id, agentID);
    if (previousAgent !== settingsAgentID()) {
      skillPreview = null;
      skillPreviewPath = "";
      errors.delete("profiles");
      errors.delete("skills");
    }
  }
  if (activeSection === "storage") void refreshStorage();
  if (activeSection === "permissions") void refreshPermissionLists();
  if (agentMemoryVisible()) void refreshAgentMemory();
  if (activeSection === "about") refreshAbout();
  if (activeSection === "devices") void refreshAccount(renderActiveAccount);
  if (imageSkillsVisible()) void refreshImageReadiness();
  if (imageTimingVisible()) void refreshImageTiming();
  notePage(activeSection);
  writeSettingsAddress();
  render(true);
}

function renderActiveAccount() {
  if (open && activeSection === "devices") render();
}

function visibleAgentTab() {
  if (agentTab !== "auto") return agentTab;
  return store.config.agents?.length === 1 ? "detail" : "roster";
}

function loadAgentPageData() {
  const ids = (store.config.agents || []).map(agentKey);
  const key = JSON.stringify([(store.profiles || store.config.profiles)?.active || "", ids]);
  if (key === agentDataKey || store.replay) return;
  agentDataKey = key;
  agentData.clear();
  for (const id of ids) {
    const query = new URLSearchParams({ view: "facts", agent_id: id, session_id: store.sessions[store.active]?.agent_id === id ? store.active : "" });
    void Promise.allSettled([api(`/api/agent-memory/shared?${query}`, undefined, "GET"), api("/api/skills", { action: "owned-list", agent_id: id })]).then(([memory, skills]) => {
      if (agentDataKey !== key) return;
      agentData.set(id, { facts: memory.value?.facts || [], notes: memory.value?.notes || [], owned: skills.value?.owned_skills || [] });
      if (open && activeSection === "agents") render();
    });
  }
}

function loadOwnedSkills() {
  const agentID = settingsAgentID();
  if (!agentID || store.replay || (ownedSkillsView?.agentID === agentID && ownedSkillsView.config === store.config)) return;
  const request = { agentID, config: store.config, rows: [] };
  ownedSkillsView = request;
  api("/api/skills", { action: "owned-list", agent_id: agentID }).then(result => {
    if (ownedSkillsView !== request) return;
    request.rows = result.owned_skills || [];
    render();
  }).catch(error => {
    if (ownedSkillsView !== request) return;
    errors.set("owned-skills", error.message);
    render();
  });
}

function writeSettingsAddress() {
  const suffix = activeSection === "agents" && ["skills", "memory"].includes(agentTab) ? `/${agentTab}` : "";
  const agent = activeSection === "agents" && visibleAgentTab() !== "roster" && settingsAgentID();
  history.replaceState(null, "", `#settings/${activeSection}${suffix}${agent ? `?agent=${encodeURIComponent(agent)}` : ""}`);
}

function agentMemoryVisible() {
  return open && activeSection === "agents" && agentTab === "memory";
}

function agentMemorySelection() {
  const session = store.sessions[store.active];
  const agentID = settingsAgentID();
  const sessionID = session?.agent_id === agentID ? session.id : "";
  const profile = (store.profiles || store.config.profiles)?.active || "";
  return { agentID, sessionID, key: JSON.stringify([profile, agentID, sessionID]) };
}

async function refreshAgentMemory() {
  const request = ++memoryRequest;
  const { agentID, sessionID, key } = agentMemorySelection();
  if (!agentID) return;
  if (key !== memorySelectionKey) {
    memorySelectionKey = key;
    memoryFacts = null;
    shareableNotes = [];
  }
  const query = new URLSearchParams({ view: "facts", agent_id: agentID, session_id: sessionID });
  try {
    const body = await api(`/api/agent-memory/shared?${query}`, undefined, "GET");
    if (request !== memoryRequest || key !== agentMemorySelection().key) return;
    memoryFacts = Array.isArray(body.facts) ? body.facts : null;
    shareableNotes = body.notes || [];
    errors.delete("profiles");
  } catch (error) {
    if (request !== memoryRequest) return;
    errors.set("profiles", error.message);
  }
  if (agentMemoryVisible()) render();
}

async function refreshOperatorFileState() {
	const dir=store.sessions[store.active]?.workspace||store.config.workspace||"";
	try { operatorFileState=await api(`/api/operator-files?dir=${encodeURIComponent(dir)}`,undefined,"GET") }
	catch { operatorFileState={attachment_files:0,attachment_bytes:0,instruction_found:[]} }
	if(open&&activeSection==="storage")render();
}

// No sentence rides on a row or a heading, not even on hover (item 30v).
function row(label, control, extra = "") {
  return `<div class="setting-row ${extra}"><label>${html(label)}</label><div>${control}</div></div>`;
}

function subhead(label) {
  return `<div class="settings-subhead">${html(label)}</div>`;
}

// the one action proposes what it learned as SOFT values
// in the fields — context size, reasoning cap, effort and whether
// thinking is supported — and proposes into a field the operator has NOT changed,
// so pressing it again is safe and nothing typed is overwritten. (a3): a server
// offering exactly one model has it selected. Nothing here saves.
// the label follows the model when the operator has not named the
// connection himself the rule), and the values Test learned are
// re-proposed for the model now chosen.
function fillFromPickedModel(id, model) {
  const connection = connectionList().find((x) => x.id === id);
  if (!connection) return;
  const prefix = `connections.${id}.`;
  const displayName = String(model).split(/[\\/]/).pop();
  // Untouched means: never edited in this session, and still the name the Add button
  // generated. A label the operator chose is never overwritten.
  const untouched = !drafts.has(prefix + "label") && (!connection.label || connection.label === connection.id);
  if (untouched && displayName) {
    drafts.set(prefix + "label", displayName);
    draftKinds.set(prefix + "label", "text");
  }
  const discovered = probeMessages.get(id) || {};
  const known = (connection.models || []).some((item) => item.model === model);
  const modelDefaults = discovered.modelDefaults?.[model];
  if (!known && modelDefaults && discovered.samplingLookup) {
    modelDefaults.pending=selectedSampling(id,current(prefix+"base_url",connection.base_url),current(prefix+"api_key",""),model).then(pair=>{
      if(pair) modelDefaults.sampling=pair;
      if(open && drafts.get(prefix+"model")===model) render();
    });
  }
  if (!known && modelDefaults && !drafts.has(prefix + "context.n_ctx")) {
    drafts.set(prefix + "context.n_ctx", String(modelDefaults.context.n_ctx));
    draftKinds.set(prefix + "context.n_ctx", "number");
  }
  render();
}

function switchContextDraft(id, next) {
  const prefix = `connections.${id}.`;
  const previous = drafts.get(prefix + "model") ?? connectionList().find(connection => connection.id === id)?.model ?? "";
  if (previous.trim() === next.trim()) return;
  const path = prefix + "context.n_ctx";
  const key = JSON.stringify([id, previous.trim()]);
  if (drafts.has(path) && !proposedFields.has(path)) {
    contextDrafts.set(key, drafts.get(path));
    if (contextDrafts.size > 64) contextDrafts.delete(contextDrafts.keys().next().value);
  }
  discardConnectionDrafts([path]);
  const restored = JSON.stringify([id, next.trim()]);
  if (contextDrafts.has(restored)) {
    drafts.set(path, contextDrafts.get(restored));
    draftKinds.set(path, "number");
    contextDrafts.delete(restored);
  }
}

function applyProposedValues(id, discovered) {
  const proposed = discovered?.proposed;
  if (!proposed) return;
  const prefix = `connections.${id}.`;
  const connection = connectionList().find((item) => item.id === id) || {};
  const propose = (path, value, kind, saved) => {
    if (value === undefined || value === null || value === "") return;
    if (drafts.has(prefix + path)) return;                       // the operator typed it
    if (saved !== undefined && saved !== null && saved !== "" && saved !== 0) return; // he saved it
    drafts.set(prefix + path, String(value));
    draftKinds.set(prefix + path, kind);
    proposedFields.add(prefix + path);
  };
  // the previously selected model STAYS selected when it is still offered —
  // a saved, working model is never replaced by the server listing, which would
  // silently rewrite a display name to a path and undo a tested connection. Only
  // an empty field is filled, and only when the server offers exactly one model.
  const models = Array.isArray(discovered.models) ? discovered.models : [];
  const saved = (connection.model || "").trim();
  const keeps = saved !== "" && (models.length === 0 || models.includes(saved));
  if (!keeps && !drafts.has(prefix + "model") && proposed.model_selected) {
    drafts.set(prefix + "model", proposed.model_selected);
    draftKinds.set(prefix + "model", "text");
  }
  if (proposed.context_source === "published" || proposed.context_source === "probed") {
    propose("context.n_ctx", proposed.n_ctx, "number", connection.context?.n_ctx);
    propose("reasoning.max_tokens", proposed.reasoning_max_tokens, "number", connection.reasoning?.max_tokens);
  }
  if (Array.isArray(proposed.valid_efforts) && proposed.effort) propose("reasoning.effort", proposed.effort, "text", "");
  // and the NAME, when the user has not given one. "server-2"
  // identifies nothing; the model it serves does. The same untouched rule as
  // fillFromPickedModel — never typed here, and still the id the Add button
  // generated — so pressing Test again never overwrites a name he chose.
  const labelUntouched = !drafts.has(prefix + "label") && (!connection.label || connection.label === connection.id);
  if (labelUntouched && proposed.label) {
    drafts.set(prefix + "label", proposed.label);
    draftKinds.set(prefix + "label", "text");
    proposedFields.add(prefix + "label");
  }
  if (proposedFields.size) settingsSaveMessage = "Review proposed values";
}

function applyRecommendedValues(id, answer) {
  const prefix = `connections.${id}.`;
  const labels = {
		"context.n_ctx": "context size",
		"reasoning.max_tokens": "reasoning cap",
		"reasoning.effort": "reasoning effort",
		reads_images: "reads images",
		"reasoning.preserve": "preserve",
	};
  const changed = [];
  for (const [path, value] of Object.entries(answer?.values || {})) {
    drafts.set(prefix + path, value);
    draftKinds.set(prefix + path, typeof value === "boolean" ? "boolean" : typeof value === "number" ? "number" : "text");
    fieldNotes.set(prefix + path, `Recommended: ${answer.sources?.[path] || "source unavailable"}`);
		changed.push(labels[path] || path.replaceAll("_", " "));
  }
  return changed;
}

const proposedFields = new Set();
// which rows have just taken effect, so the row can say so.
const appliedSettings = new Map();
const actionDrafts = new Map();
// one anchored confirmation for every remove control. The operator:
// "the delete function the confirm is goofy dont change buttons like that in the
// same place, little pop up is fine very minimalistic."
let confirmPending = null;
function current(path, fallback) {
  fieldBaselines.set(path, fallback);
  return drafts.has(path) ? drafts.get(path) : fallback ?? "";
}

function currentValue(path, fallback) {
  fieldBaselines.set(path, fallback);
  if (!drafts.has(path)) return fallback;
  return draftValue(drafts.get(path), draftKinds.get(path));
}

function issue(path) {
  return errors.get(path) || "";
}

function firstSentence(message) {
  const value = String(message || "").trim();
  const sentence = value.match(/^.*?[.!?](?:\s|$)/s);
  return (sentence ? sentence[0] : value.slice(0, 160)).trim();
}

function errorMarkup(message, key, className = "field-error") {
  const full = String(message || "").trim();
  if (!full) return "";
  if (full.length <= 160) return `<p class="${attr(className)}">${html(full)}</p>`;
  detailTexts.set(key, full);
  return `<p class="${attr(className)}">${html(firstSentence(full))} <button type="button" class="error-details-link" data-action="error-details" data-detail-key="${attr(key)}">details</button></p>`;
}

// Detection fills the model picker from the address as typed. If the server
// cannot list, the operator can still type a model identifier.
async function listConnectionModels(id) {
  const prefix = `connections.${id}.`;
  const connection = connectionList().find((item) => item.id === id);
  const base_url = String(current(`${prefix}base_url`, connection?.base_url || "")).trim();
  if (!base_url) return;
  try {
    const listed = await api(`/api/connections/${encodeURIComponent(id)}/models`, { base_url, api_key: current(`${prefix}api_key`, ""), check_window:true });
    probeMessages.set(id, { ...(probeMessages.get(id) || {}), models: listed.models || [], modelDefaults: listed.model_defaults || {}, samplingLookup:listed.sampling_lookup, modelListError: "" });
    if (open) render();
  } catch (error) {
	probeMessages.set(id, { ...(probeMessages.get(id) || {}), models: [], modelListError: String(error.message || error) });
	if (open) render();
	}
}

const samplingLimits = {
  temperature:[0,Infinity], top_p:[0,1], top_k:[0,Infinity], min_p:[0,1], presence_penalty:[-2,2], repeat_penalty:[0,Infinity]
};

function addAgentForm() {
  const tools = store.config.agents?.[0]?.toolset || [];
  return `<section class="agent-add-review" data-add-agent><header class="settings-table-title"><h3>Add agent</h3><button type="button" data-action="agent-add-cancel">Cancel</button><button type="button" data-action="agent-add-confirm">Confirm</button></header>
    <label>Name <input name="name" class="setting-input" value="${attr(newAgent.name)}"></label>
    <label>Effort <select name="effort" class="setting-input">${["","low","medium","high"].map(value=>`<option value="${value}" ${newAgent.effort===value?"selected":""}>${value||"Model default"}</option>`).join("")}</select></label>
    <label>Private <select name="private" class="setting-input"><option value="false" ${!newAgent.private?"selected":""}>No</option><option value="true" ${newAgent.private?"selected":""}>Yes</option></select></label>
    <label>Tools <select name="tools" multiple class="setting-input">${tools.map(name=>`<option ${newAgent.tools.includes(name)?"selected":""}>${html(name)}</option>`).join("")}</select></label>
    <label>Skills <select name="skills" class="setting-input"><option value="true" ${newAgent.skills?"selected":""}>On</option><option value="false" ${!newAgent.skills?"selected":""}>Off</option></select></label>
    <label>Instructions <textarea name="prompt" rows="4" class="setting-input">${html(newAgent.prompt)}</textarea></label></section>`;
}
function addModelForm(d) {
  const field=(label,key,defaultValue="",type="text",source="default")=>`<label>${label}<input aria-label="${label}" class="setting-input" data-new-field="${key}" type="${type}" value="${type==="password"?"":attr(d[key] ?? defaultValue)}"><small>${html(d.edits?.has(key)?"set by you":source)}</small></label>`;
  const select=(label,key,value,options,source="default")=>`<label>${label}<select aria-label="${label}" class="setting-input" data-new-field="${key}">${options.map(option=>`<option ${String(d[key]??value)===option?"selected":""}>${attr(option)}</option>`).join("")}</select><small>${html(d.edits?.has(key)?"set by you":source)}</small></label>`;
  const modelDefaults=d.defaults?.[d.model] || {};
  const extra = d.review ? `<label>Model <span data-new-model-choice>${newModelControl(d)}</span><small>detected</small></label>
    ${select("Protocol","protocol","chat-completions",["chat-completions","openai-responses","anthropic-messages"],"detected")}${field("Runs at once","max_concurrent",1,"number")}${field("Timeout (s)","request_timeout_s",900,"number")}
    ${select("Thinking","thinking","true",["true","false"])}${select("Keep thinking","preserve","true",["true","false"])}${field("Thinking budget","max_tokens",0,"number")}${select("Reads images","reads_images",String(modelDefaults.reads_images || false),["true","false"],"detected")}${select("File handling","attachment_handling","auto",["auto","native","extract"])}
    ${field("Usable context","context",modelDefaults.context?.n_ctx || "", "number","server")}${field("Compact at","compact_at_pct",.9,"number")}${field("Compact when done","compact_when_done_pct",.65,"number")}${field("Answer limit","answer_ceiling_seconds",0,"number")}${select("Count tokens","accounting","auto",["auto","exact","estimated"])}
    ${Object.keys(samplingLimits).map(key=>field(key.replaceAll("_"," ")+" · thinking",key,modelDefaults.sampling?.thinking?.[key] ?? "","number","server")+field(key.replaceAll("_"," ")+" · plain","plain_"+key,modelDefaults.sampling?.nonthinking?.[key] ?? "","number","server")).join("")}
    ${field("Model instructions","system_prompt_override")}${field("Document extractor","extract_url")}${field("Start command","start_command")}${field("Stop command","stop_command")}${field("Stop when idle","stop_when_idle_minutes",0,"number")}${select("Check","probe_mode","full",["full","minimal","off"])}` : "";
  return `<section class="agent-add-review add-model-editor"><header class="settings-table-title"><h3>Add model — ${d.review?"review":"address"}</h3><button type="button" data-action="new-model-cancel">Cancel</button><button type="button" data-action="${d.review?"new-model-save":"new-model-detect"}">${d.review?"Confirm":"Detect"}</button></header>
    ${field("Address","base_url")}${field("Key","api_key","","password")}${extra}
    <div role="status" class="settings-note" data-new-status>${html(d.status||"")}</div></section>`;
}

function newModelControl(d) {
  const field = 'class="setting-input" aria-label="Model" data-new-field="model"';
  if (d.detected?.length) return `<select ${field}>${d.detected.map(name=>`<option value="${attr(name)}" ${d.model===name?"selected":""}>${html(name)}</option>`).join("")}<option value="">Type a model name</option></select>`;
  return `<input ${field} value="${attr(d.model || "")}" list="suggested-models" autocomplete="off"><datalist id="suggested-models">${d.options || ""}</datalist>`;
}

function updateNewModelControl(d) {
  const node=sheet.querySelector("[data-new-model-choice]");
  if(newModel===d && node) node.innerHTML=newModelControl(d);
}

function newModelStatus(d,text) {
  d.status=text;
  const node=sheet.querySelector("[data-new-status]");
  if (node && newModel===d) node.textContent=text;
}

function updateNewSampling(d) {
  if(newModel!==d) return;
  const contextInput=sheet.querySelector('[data-new-field="context"]');
  if(contextInput) contextInput.placeholder=d.defaults?.[d.model]?.context?.n_ctx || "server default";
  const values=d.defaults?.[d.model]?.sampling?.thinking;
  for(const key of Object.keys(samplingLimits)){
    const input=sheet.querySelector(`[data-new-field="${key}"]`);
    if(!input) continue;
    if(!Object.hasOwn(d,key))input.value=values?.[key]??"";
    const origin=input.nextElementSibling || input.parentElement.appendChild(document.createElement("small"));
    origin.textContent=input.value ? Object.hasOwn(d,key) ? "set by you" : "from server" : "";
  }
}

async function suggestModels(d, detect=false) {
  const revision=++d.revision;
  d.options="";
  d.listError=d.error="";
  const list=sheet.querySelector("#suggested-models");
  if(list) list.replaceChildren();
  if(!d.base_url?.trim()) { if(detect) newModelStatus(d,"Enter an address."); return false; }
  if(detect) newModelStatus(d,"Detecting…");
  try {
    const reply=await api(`/api/connections/${encodeURIComponent(d.source||d.id)}/models`,{base_url:d.base_url,api_key:d.api_key,check_window:true});
    if(revision!==d.revision || newModel!==d && !d.saved) return false;
    const names=(reply.models||[]).slice(0,500);
    d.options=names.map(name=>`<option value="${attr(name)}"></option>`).join("");
    const current=sheet.querySelector("#suggested-models");
    if(newModel===d && current) current.innerHTML=d.options;
    d.defaults=Object.fromEntries(names.map(name=>[name,reply.model_defaults?.[name]]));
    d.samplingLookup=reply.sampling_lookup;
    if(detect) {
      d.detected=names;
      d.protocol=reply.protocol || d.protocol || "chat-completions";
      if(names.length) d.model=names[0];
      updateNewModelControl(d);
      newModelStatus(d,names.length?"":"No models listed.");
    }
    updateNewSampling(d);
    return true;
  } catch(error) {
    if(revision!==d.revision) return false;
    d.listError=d.error=error.message;
    if(detect) { d.detected=null; updateNewModelControl(d); newModelStatus(d,d.error); }
    if(d.saved && open && connectionList().some(c=>c.id===d.id)){errors.set("connections."+d.id,d.error);render()}
    return false;
  }
}

function chooseNewServer(d,source) {
  d.test++;
  const saved=connectionList().find(c=>c.id===source);
  Object.assign(d,{source,base_url:saved?.base_url||"",api_key:"",defaults:null,status:"",options:"",detected:null});
  render();
  d.pending=suggestModels(d);
}

async function submitNewModel(d,test) {
  if(d.saving) return;
  if(!d.base_url?.trim()) return newModelStatus(d,"Enter an address.");
  if(test && !d.model?.trim() && !await suggestModels(d,true)) return;
  const model=(d.model||"").trim(), base_url=(d.base_url||"").trim(), context=Number(d.context||0);
  if(!model) return newModelStatus(d,"Enter a model.");
  if(d.context && (!Number.isSafeInteger(context)||context<1)) return newModelStatus(d,"Enter a positive whole context size.");
  const values={};
  for(const [key,[min,max]] of Object.entries(samplingLimits)){
    if(!d[key]) {if(Object.hasOwn(d,key))values[key]=null; continue;}
    const value=Number(d[key]);
    if(!Number.isFinite(value)||value<min||value>max||(key==="top_p"&&value===0)||(key==="top_k"&&!Number.isInteger(value))) return newModelStatus(d,"Check "+key.replaceAll("_"," ")+".");
    values[key]=value;
  }
  const version=++d.test;
  if(!test) d.saving=true;
  try {
    if(d.pending) await Promise.race([d.pending,new Promise(resolve=>setTimeout(resolve,1200))]);
    if(version!==d.test || newModel!==d) return;
    const defaults=Object.hasOwn(d.defaults||{},model)?d.defaults[model]:null;
    let published=defaults?.sampling;
    if(d.samplingLookup && defaults) published=await selectedSampling(d.source||d.id,base_url,d.api_key,model);
    if(version!==d.test || newModel!==d) return;
    const sampling=mergeSampling(published,values);
    for (const [key,[min,max]] of Object.entries(samplingLimits)) {
      const plainKey="plain_"+key;
      if (!Object.hasOwn(d,plainKey)) continue;
      const value=d[plainKey]===""?null:Number(d[plainKey]);
      if (value!==null && (!Number.isFinite(value)||value<min||value>max||key==="top_p"&&value===0||key==="top_k"&&!Number.isInteger(value))) return newModelStatus(d,"Check plain "+key.replaceAll("_"," ")+".");
      sampling.nonthinking ||= {};
      sampling.nonthinking[key]=value;
      if(sampling.nonthinking.from) delete sampling.nonthinking.from[key];
    }
    const id=d.id, label=d.label?.trim()||model;
    const data={base_url,model,api_key:d.api_key||undefined,sampling,
      protocol:d.protocol || "chat-completions",max_concurrent:Number(d.max_concurrent||0),request_timeout_s:Number(d.request_timeout_s||900),
      reasoning:{enabled:d.thinking!=="false",preserve:d.preserve!=="false",max_tokens:Number(d.max_tokens||0)},
      reads_images:d.reads_images===undefined ? !!defaults?.reads_images : d.reads_images==="true",
      attachment_handling:d.attachment_handling || "auto",system_prompt_override:d.system_prompt_override||"",
      extract_url:d.extract_url||"",start_command:d.start_command||"",stop_command:d.stop_command||"",
      stop_when_idle_minutes:Number(d.stop_when_idle_minutes||0),probe_mode:d.probe_mode||"full"};
    const path="/api/connections/"+encodeURIComponent(d.source||id);
    if(test) {
      newModelStatus(d,"Testing…");
      const result=await api(path+"/probe",{...data,setup:true});
      if(version===d.test){d.error=result.status==="passed"?"":result.message;newModelStatus(d,result.message)}
      return;
    }
    const size=context||defaults?.context?.n_ctx||0;
    const config=d.source ? await api(path+"/duplicate",{id,label,model,context_size:size,sampling})
      : await api("/api/config",{connections:[{id,label,...data,context:{n_ctx:size,compact_at_pct:Number(d.compact_at_pct||0),compact_when_done_pct:d.compact_when_done_pct==null?undefined:Number(d.compact_when_done_pct),answer_ceiling_seconds:Number(d.answer_ceiling_seconds||0),accounting:d.accounting||"auto"}}]});
    d.saved=true;
    reduce({type:"config.changed",data:{config}});
    if(newModel===d){
      newModel=null;
      if(d.error) errors.set("connections."+id,d.error);
      writeSettingsAddress();
      render();
    }
    if(d.agent) await api("/api/agents/"+encodeURIComponent(d.agent)+"/connection",{action:"set",role:"b",connection_id:id});
  } catch(error){
    if(d.saved){errors.set("connections."+id,error.message);render()}
    else if(!test || version===d.test) newModelStatus(d,error.message);
  } finally {if(!test) d.saving=false}
}

function discardConnectionDrafts(paths) {
  for (const path of paths) {
    serverDraftPaths.delete(path);
    drafts.delete(path);
    draftKinds.delete(path);
    proposedFields.delete(path);
    errors.delete(path);
  }
}

function applySetting(path) {
  if (drafts.has(path) && open) render();
}

function field(path, label, control, alarm = false) {
  const problem = issue(path);
  const state = !problem && appliedSettings.has(path)
    ? '<span class="setting-applied" aria-live="polite">applied</span>' : "";
  const note = fieldNotes.get(path) ? `<p class="settings-note">${html(fieldNotes.get(path))}</p>` : "";
  return `${row(label, control + state, alarm || problem ? "invalid" : "")}${problem ? errorMarkup(problem, `field:${path}`) : note}`;
}

function text(path, label, value, kind = "text") {
  return field(path, label, `<input class="setting-input" data-path="${attr(path)}" data-kind="${kind}" value="${attr(current(path, value))}">`);
}

function number(path, label, value, step = "1", disabled = false, note = "", alarm = false, kind = "number") {
  const control = note ? `<span class="setting-number-shell">${numberControl(path, value, step, disabled, kind)}<span class="control-note">${html(note)}</span></span>` : numberControl(path, value, step, disabled, kind);
  return field(path, label, control, alarm);
}

function numberControl(path, value, step = "1", disabled = false, kind = "number") {
  if (path.includes(".sampling.")) kind = "sampling";
  return `<input class="setting-input number" type="number" ${kind === "sampling" ? 'placeholder="server default"' : ""} step="${step}" data-path="${attr(path)}" data-kind="${kind}" value="${attr(current(path, value) ?? "")}" ${disabled ? "disabled" : ""}>`;
}

function textarea(path, label, value) {
  return field(path, label, `<textarea class="setting-input" rows="8" data-path="${attr(path)}" data-kind="text">${html(current(path, value))}</textarea>`);
}

function secret(connection, group, ids) {
  const id = connection.id;
  const path = `connections.${id}.api_key`;
  const shown = shownKeys.has(id);
  const value = drafts.get(path) ?? (shown ? revealedKeys.get(id) || "" : "");
  const stored = String(connection.api_key || "").includes("••••");
  return `<span class="secret-control"><input aria-label="API key" class="setting-input" type="${shown ? "text" : "password"}"
    autocomplete="off" data-server-key="${attr(group)}" data-server-ids="${attr(ids)}" data-server-field="api_key"
    data-kind="secret" value="${attr(value)}" placeholder="${stored ? "stored" : ""}"><button type="button" data-action="show-key"
    data-id="${attr(id)}">${shown ? "Hide" : "Show"}</button></span>`;
}

function toggle(path, label, value, beside = "") {
  const selected = !!currentValue(path, value);
  return field(path, label, `<button type="button" role="switch" aria-checked="${selected}" aria-label="${attr(label)}" class="switch ${selected ? "on" : ""}" data-action="config-toggle" data-path="${attr(path)}" data-value="${selected ? "false" : "true"}"></button>${beside || ""}`);
}

function choices(path, label, values, selected, beside = "") {
  if (values.length > 4) return selectSetting(path, label, values.map(value => [value, value]), selected);
  selected = currentValue(path, selected);
  return field(path, label, `<span class="choice-row">${values.map((value) => `<button type="button" class="${value === selected ? "selected" : ""}" data-action="config-choice" data-path="${attr(path)}" data-value="${attr(value)}">${html(value)}</button>`).join("")}</span>${beside || ""}`);
}

function menuSetting(path, label, options, selected, extra = "") {
  selected = currentValue(path, selected);
  const appearance = (option) => `${option.face ? ` data-setting-face="${attr(option.face)}"` : ""}${option.color ? ` data-setting-colour="${attr(option.color)}"` : ""}`;
  if (!options.some(option => option.value === selected)) options = [...options, { value: selected, label: selected }];
  return field(path, label, `<select aria-label="${attr(label)}" class="setting-input ${extra}" data-path="${attr(path)}" data-kind="text">${options.map(option => `<option value="${attr(option.value)}" ${option.value === selected ? "selected" : ""}${appearance(option)}>${html(option.label)}${option.missing ? " · missing" : ""}</option>`).join("")}</select>`);
}

function selectSetting(path, label, options, selected) {
	selected = currentValue(path, selected);
	return field(path, label, `<select class="setting-input" data-path="${attr(path)}" data-kind="text">${options.map(([value, text]) => `<option value="${attr(value)}" ${value === selected ? "selected" : ""}>${html(text)}</option>`).join("")}</select>`);
}

function approvalChoices(selected) {
  selected = currentValue("approval.mode", selected);
  const displayed = selected === "off" ? "boundary-only" : selected;
  const modes = [
    ["boundary-only", "Tools run without generic confirmation; Windows still gates anything outside your permissions."],
    ["mutating", "Confirm every file write, edit, and shell command."],
    ["all", "Confirm every tool call."],
  ];
  const labels = { "boundary-only": "Outside folder", mutating: "File changes / commands", all: "Every tool" };
  return field("approval.mode", "Approval mode", `<span class="choice-row">${modes.map(([value]) => `<button type="button" class="${value === displayed ? "selected" : ""}" data-action="config-choice" data-path="approval.mode" data-value="${value}">${labels[value]}</button>`).join("")}</span>`);
}

function copyRow(label, value) {
  return row(label, `<span class="copy-value"><code title="${attr(value)}">${html(value || "—")}</code><button type="button" data-action="copy" data-value="${attr(value)}">copy</button></span>`);
}

const removalActions = {
  "delete-all-chats": "Delete",
  "browser-data-clear": "Clear",
  "model-remove": "Remove",
  "trusted-folder-delete": "Revoke folder access",
  "credential-sign-out": "Sign out",
  "clear-notification": "Remove",
  "remove-connection": "Delete",
  "skill-remove": "Remove",
  "remove-agent-memory": "Remove",
  "revoke-standing-grant": "Revoke",
  "revoke-all-standing-grants": "Revoke",
  "empty-operator-attachments": "Empty",
  "broker-revoke": "Unpair",
  "credential-remove": "Remove",
  "connector-remove": "Remove",
  "remove-hardening": "Remove",
  "close-session": "Close",
  "reset-session": "Reset",
};

async function click(event) {
  const button = event.target.closest("[data-action]");
  if (!button) return;
  pressedControl = null;
  if (deferredSettingsRender) requestAnimationFrame(() => { if (open && deferredSettingsRender) render(); });
  const action = button.dataset.action;
  const id = button.dataset.id;
  if (action === "grant-kind-filter") { grantKindFilter = id; render(); return; }
  if (action === "kokoro-download") return syncKokoro("POST");
  if (action === "kokoro-cancel" || action === "kokoro-remove") return syncKokoro("DELETE", action === "kokoro-cancel");
  if (action === "confirm-cancel") return void cancelConfirmation();
  if (action === "confirm-proceed") return void proceedWithConfirmation();
  if (confirmPending) {
    const same = confirmPending.action === action && confirmPending.id === (id || "");
    cancelConfirmation(false);
    sheet.querySelector(".confirm-popover")?.remove();
    if (same) return;
  }
  if (!Object.hasOwn(removalActions, action)) return dispatchAction(event, button, action, id);
  const label = removalActions[action];
  const chatCount = action === "delete-all-chats" ? Object.keys(store.sessions || {}).length : 0;
  const question = action === "delete-all-chats"
    ? `Delete all ${chatCount} chat${chatCount === 1 ? "" : "s"}? Project files and memory notes stay.`
    : `${label} ${removalQuestion(button)}?`;
  confirmPending = { action, id: id || "", label, question };
  render();
}

// removalQuestion says what will be removed, in the words the control already uses.
function removalQuestion(button) {
  const label = button.dataset.confirm || button.getAttribute("aria-label") || button.title || button.textContent || "";
  return String(label).replace(/^(Confirm|Delete|Remove|Clear|Empty|Revoke|Unpair|Sign out|Disable|Close|Reset)\s*/i, "").trim() || "this";
}

function cancelConfirmation(redraw = true) {
  if (!confirmPending) return;
  confirmPending = null;
  if (redraw) render();
}

function proceedWithConfirmation() {
  const pending = confirmPending;
  if (!pending) return;
  const selector = `[data-action="${pending.action}"]${pending.id ? `[data-id="${CSS.escape(pending.id)}"]` : ""}`;
  const button = sheet.querySelector(selector);
  confirmPending = null;
  sheet.querySelector(".confirm-popover")?.remove();
  if (button) void dispatchAction(null, button, pending.action, pending.id);
}

// The popover: what will be removed, confirm, cancel. Nothing else, no dimmed
// page, no dialog that takes over the view.
function confirmPopover() {
  if (!confirmPending) return "";
  const { question, label } = confirmPending;
  return `<div class="confirm-popover" role="dialog" aria-modal="false" aria-label="Confirm">
      <p>${html(question)}</p>
      <div class="confirm-actions"><button type="button" data-action="confirm-cancel">Cancel</button><button type="button" class="confirm" data-action="confirm-proceed">${html(label)}</button></div>
    </div>`;
}

function errorPanelMarkup() {
  if (!errorPanel) return "";
  const detail = detailTexts.get(errorPanel);
  if (!detail) { errorPanel = ""; return ""; }
  return `<aside class="settings-error-panel" role="dialog" aria-modal="false" aria-label="Error details"><header><strong>Details</strong><button type="button" data-action="close-error-details" aria-label="Close details">×</button></header><pre>${html(detail)}</pre></aside>`;
}

async function dispatchAction(event, button, action, id) {
	const handler = settingsActions[action];
	if (handler) return handler({ run: (name) => runAction(event, button, name, id) });
}

const settingsActions = {
	...accountActions,
	...generalActions,
	...connectionActions,
	...profileActions,
	...skillActions,
	...chatActions,
	...notificationActions,
	...securityActions,
	...workspaceActions,
	...aboutActions,
	...effectivePromptActions,
};

// The section tables select the original action body without changing it.
async function runAction(event, button, action, id) {
	if (Object.hasOwn(accountActions, action)) return runAccountAction(action, button, sheet, renderActiveAccount);
	if (action === "add-child-folder" || action === "cancel-child-folder" || action === "create-child-folder") {
		const id = store.selection?.session_id || "";
		const url = "/api/workspaces/child-folder?session=" + encodeURIComponent(id);
		try {
			if (action === "cancel-child-folder") setChildFolder(null);
			else if (action === "add-child-folder") setChildFolder({ id, ...await api(url, undefined, "GET") });
			else {
				const name = sheet.querySelector("#workspace-child-name")?.value || "";
				const parent = sheet.querySelector(".workspace-child-form .path")?.textContent;
				const result = await api(url, { name, parent });
				setChildFolder({ id, ...await api(url, undefined, "GET"), path: result.path });
			}
			errors.delete("workspace");
		} catch (error) { errors.set("workspace", error.message); }
		render();
		if (action === "add-child-folder") sheet.querySelector("#workspace-child-name")?.focus();
		return;
	}
	if (action === "setting-menu-toggle") {
		const controller = settingMenus.get(button);
		controller?.toggle();
		button.setAttribute("aria-expanded", String(button.nextElementSibling?.hidden === false));
		if (button.hasAttribute("data-refresh-fonts")) void refreshFonts(true);
		return;
	}
	if (action === "error-details") { errorPanel = button.dataset.detailKey || ""; return render(); }
	if (action === "images-save") {
		// the ComfyUI fields are saved with the provider they belong to
		for (const [path, next] of [["images.provider", "comfyui"], ["images.connection", ""], ["images.model", ""]]) { drafts.set(path, next); draftKinds.set(path, "text"); }
		render();
		return;
	}
  if (action === "image-use-automatic") {
    for (const path of ["images.provider", "images.connection", "images.model"]) {
      drafts.set(path, ""); draftKinds.set(path, "text");
    }
    setImageReadiness(null); setImageTestLine("");
    render();
    return;
  }
  if (action === "image-timeout-save" || action === "image-timeout-learn") {
    const input = sheet.querySelector(".image-timeout");
    const learn = action === "image-timeout-learn";
    if (!learn && (!input?.reportValidity() || !input.value)) return;
    try {
      ++imageTimingRequest;
      setImageTiming(await api("/api/images/timing" + imageScopeQuery(), learn ? { action: "learn" } : { action: "manual", timeout_ms: Math.round(input.valueAsNumber * 1000) }));
      setImageTimeoutDraft("");
      setImageTestLine("");
    } catch (error) { setImageTestLine(error.message); }
    return render();
  }
	if (action === "image-test") {
    if (imageTestController) {
      imageTestController.abort();
      return;
    }
    const controller = imageTestController = new AbortController();
    const stamp = imageTestScope = imageRoutingStamp();
		setImageTesting(true); setImageTestLine("Testing…"); render();
		try {
			const result = await api("/api/images/test" + imageScopeQuery(), {}, "POST", { signal: controller.signal });
			const size = result.bytes < 1024 ? `${result.bytes} B` : `${Math.round(result.bytes / 1024)} KB`;
			if (stamp === imageRoutingStamp()) setImageTestLine(`Made a picture with ${result.where} (${size}, ${(result.ms / 1000).toFixed(1)} s)${result.edit ? "" : " · makes pictures only"}`);
		} catch (error) { if (stamp === imageRoutingStamp()) setImageTestLine(controller.signal.aborted ? "Image test stopped" : error.message); }
    finally { imageTestController = null; setImageTesting(false); }
    void refreshImageReadiness();
    void refreshImageTiming();
		return render();
	}
	if (action === "close-error-details") { errorPanel = ""; return render(); }
	if (action === "close") return void leaveSettingsForChat();
  if (action === "settings-save") return void savePage();
  if(action==="settings-discard"){
    discardConnectionDrafts([...drafts.keys()]);contextDrafts.clear();pendingActions.clear();webhookDraft="";
    settingsSaveMessage="";settingsSaveAlarm=false;return render();
  }
	if (action === "effective-prompt") return void openEffectivePrompt(button, store.selection.session_id || store.active);
	if (action === "delete-all-chats") {
    storageDeleteResult = "";
    errors.delete("chat_root");
		try {
      const result = await api("/api/chats/delete-all", { confirm: true });
      storageDeleteResult = result.message || "";
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
      await refreshStorageUsage();
    }
		catch (error) { errors.set("chat_root", error.message); render(); }
		return;
	}
  if (action === "browser-data-clear") {
    try { browserDataBytes = (await api("/api/browser-data", {})).bytes; errors.delete("browser-data"); }
    catch (error) { errors.set("browser-data", error.message); }
    render(); return;
  }
  if (action === "agent-add") { newAgent = {name:"",effort:"",private:false,tools:store.config.agents?.[0]?.toolset || [],skills:true,prompt:""}; newAgentBaseline=JSON.stringify(newAgent); return render(); }
  if (action === "agent-add-cancel") { newAgent = null; return render(); }
  if (action === "agent-add-confirm") {
    const form = sheet.querySelector("[data-add-agent]");
    const name = form.querySelector("[name=name]").value.trim();
    if (!name) return;
    try {
      await api("/api/agents", {action:"add", name, effort:form.querySelector("[name=effort]").value, private:form.querySelector("[name=private]").value==="true", prompt:form.querySelector("[name=prompt]").value, tools:[...form.querySelector("[name=tools]").selectedOptions].map(option=>option.value), skills_disabled:form.querySelector("[name=skills]").value!=="true"});
      newAgent = null; agentDataKey = "";
      reduce({type:"snapshot",data:await api("/api/state",undefined,"GET")});
    } catch(error) { errors.set("profiles",error.message); }
    return render();
  }
  if (action === "agent-table-memory") { memoryAgent = memoryAgent === id ? "" : id; return render(); }
  if (action === "model-table-jump") {
    const cell = [...sheet.querySelectorAll("[data-model-group]")].find(cell=>cell.dataset.modelGroup===id);
    if(cell) {
      const wrapper=cell.closest(".agent-model-table-wrap");
      const frozen=cell.parentElement.firstElementChild.getBoundingClientRect().width;
      wrapper.scrollLeft += cell.getBoundingClientRect().left-wrapper.getBoundingClientRect().left-frozen;
    }
    return;
  }
  if (action === "agent-card-duplicate" || action === "agent-card-delete") return editAgent(action.endsWith("duplicate") ? "duplicate" : "delete", "", id);
  if (action === "agent-card-toggle" || action === "agent-card-choice") {
    stageAgentField(id, button.dataset.field, action === "agent-card-toggle" ? button.dataset.value === "true" : button.dataset.value);
    return render();
  }
  if (action === "settings-section" || action === "agent-tab") {
    return showSettingsDestination(action, id, button.dataset.agentId || button.dataset.skillProfile);
  }
  if (action === "connection-toggle") {
    if (!expanded.delete(id)) expanded.add(id);
    return render();
  }
  if (action === "detect-connection-models") return void listConnectionModels(id);
  if (action === "check-model-window") {
    if (checkingWindows.has(id)) return;
    checkingWindows.add(id);
    windowErrors.delete(id);
    render();
    try {
      const health = await api(`/api/connections/${encodeURIComponent(id)}/check-window`, {});
      reduce({ type: "connection.health", data: { connection_id: id, health } });
    } catch (error) { windowErrors.set(id, error.message); }
    finally { checkingWindows.delete(id); }
    return render();
  }
  if (action === "move-agent-memory") {
    const note = (agentData.get(button.dataset.agentId)?.notes || shareableNotes)[Number(id)];
    if (!note) return;
    try { await api("/api/agent-memory/shared", note); agentDataKey = ""; }
    catch (error) { errors.set("profiles", error.message); }
    return render();
  }
  if (action === "profile-memory-note-toggle") {
    const key = `profile-memory-note:${id}`;
    if (expanded.has(key)) expanded.delete(key); else expanded.add(key);
    return render();
  }
  if (action === "show-key") {
		if (shownKeys.has(id)) {
			shownKeys.delete(id);
			revealedKeys.delete(id);
			clearTimeout(revealTimers.get(id));
			revealTimers.delete(id);
			return render();
		}
		const connection = connectionList().find((item) => item.id === id);
		const path = `connections.${id}.api_key`;
		if (drafts.has(path) || !String(connection?.api_key || "").includes("••••")) {
			shownKeys.add(id);
			return render();
		}
		try {
			const answer = await api(`/api/connections/${encodeURIComponent(id)}/key`, {});
			revealedKeys.set(id, answer.secret || "");
			shownKeys.add(id);
			clearTimeout(revealTimers.get(id));
			revealTimers.set(id, setTimeout(() => {
				revealedKeys.delete(id);
				shownKeys.delete(id);
				revealTimers.delete(id);
				if (open) render();
			}, 30000));
		} catch (error) {
			errors.set(path, error.message);
		}
		return render();
  }
  if (action === "create-profile") {
    const name = sheet.querySelector("#new-profile-name")?.value || "";
    try { await api("/api/profiles", { action: "create", name }); actionDrafts.delete("new-profile-name"); reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") }); }
    catch (error) { errors.set("profiles", error.message); }
    return render();
  }
  if (action === "switch-profile") {
    try { await api("/api/profiles", { action: "switch", name: id }); reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") }); }
    catch (error) { errors.set("profiles", error.message); }
    return render();
  }
  if (action === "rename-profile") {
    const name = sheet.querySelector(`#rename-profile-${CSS.escape(id)}`)?.value || "";
    try { await api("/api/profiles", { action: "rename", name: id, new_name: name }); actionDrafts.delete(`rename-profile-${id}`); reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") }); }
    catch (error) { errors.set("profiles", error.message); }
    return render();
  }
	if (action === "skills-master" || action === "skill-toggle" || action === "tool-toggle" || action === "capture-pause") {
    const skill = action !== "tool-toggle";
    const master = action === "skills-master";
    const agent_id = button.dataset.agentId || settingsAgentID();
    const key = master ? `${agent_id}:skills-master` : `${agent_id}:${action === "capture-pause" ? action : skill ? "skill" : "tool"}:${id}`;
    if (button.disabled || capabilityWrites.has(key)) return;
    errors.delete(key);
    const enabled = button.dataset.value === "true";
    const agent = (store.config.agents || []).find(item => agentKey(item) === agent_id);
    const saved = master ? !agent?.skills_disabled : action === "capture-pause" ? !!agent?.skills?.[id]?.capture_paused : skill ? !!(agent?.skills?.[id]?.enabled ?? store.skills?.find(item => item.name === id)?.enabled) : !!agent?.toolset?.includes(id);
    stageAction(key, saved, enabled, () => skill ? api("/api/skills", { action: master ? "master" : action === "capture-pause" ? action : "enable", name: id, agent_id, enabled }) : api(`/api/tools/${encodeURIComponent(id)}`, { agent_id, enabled }));
    return render();
	}
	if (action === "skill-row-toggle" || action === "tool-row-toggle") {
    const key = `${action === "skill-row-toggle" ? "skill" : "tool"}:${id}`;
    if (!expanded.delete(key)) expanded.add(key);
    if (key === "tool:image" && imageTimingVisible()) void refreshImageTiming();
    return render();
  }
  if (action === "code-override") {
    const key = "code-server:" + id;
    if (!expanded.delete(key)) expanded.add(key);
    return render();
  }
  if (action === "code-install" || action === "code-verify" || action === "code-server-save") {
    const project = currentCodeProject();
    if (!project) return;
    const field = "language_server_" + id;
    errors.delete(field);
    try {
      if (action === "code-server-save") {
        const row = languageSetup.rows.find(value => value.language === id);
        if (!row) return;
        const path = sheet.querySelector("#code-executable-" + CSS.escape(id)).value.trim();
        const raw = sheet.querySelector("#code-arguments-" + CSS.escape(id)).value.trim() || "[]";
        let args;
        try { args = JSON.parse(raw); } catch { throw new Error("Enter arguments as a JSON array of strings"); }
        if (!path || !Array.isArray(args) || args.some(value => typeof value !== "string")) throw new Error("Enter an executable and a JSON array of arguments");
        const config = await api("/api/config", { tools: { diagnostics: { [row.extension]: [path, ...args] } } });
        actionDrafts.delete("code-executable-" + id);
        actionDrafts.delete("code-arguments-" + id);
        reduce({ type: "config.changed", data: { config } });
      } else {
        button.disabled = true;
        await api("/api/code/setup", { session_id: project.id, language: id, action: action === "code-install" ? "install" : "verify" });
      }
      await refreshLanguageSetup(project);
    } catch (error) { errors.set(field, error.message); }
    return render();
  }
	if (action === "skill-add-pick") {
		try { const picked=await api("/api/folder-picker",{initial:""}); skillPreviewPath=picked.path; const result=await api("/api/skills",{action:"preview-folder",path:picked.path,agent_id:settingsAgentID()}); skillPreview=result.preview; }
		catch(error){errors.set("skills",error.message)} return render();
	}
	if (action === "skill-add-cancel") {
		skillPreview = null;
		skillPreviewPath = "";
		return render();
	}
	if (action === "skill-add-confirm") {
		try { const include=[...sheet.querySelectorAll("[data-skill-preview-id]:checked")].map((item)=>item.dataset.skillPreviewId); await api("/api/skills",{action:"import-many",path:skillPreviewPath,include,agent_id:settingsAgentID()}); skillPreview=null; skillPreviewPath=""; reduce({type:"snapshot",data:await api("/api/state",undefined,"GET")}); }
		catch(error){errors.set("skills",error.message)} return render();
	}
	if (action === "skill-remove") {
		try { await api("/api/skills",{action:"remove",name:id,agent_id:button.dataset.agentId || settingsAgentID()}); reduce({type:"snapshot",data:await api("/api/state",undefined,"GET")}); }
		catch(error){errors.set("skills",error.message)} return render();
	}
	if (action === "owned-delete" || action === "owned-share") {
		try {
			await api("/api/skills", { action, name: id, agent_id: button.dataset.agentId || settingsAgentID() });
			errors.delete("owned-skills");
			ownedSkillsView = null;
			agentDataKey = "";
			if (action === "owned-share") reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
		} catch (error) { errors.set("owned-skills", error.message); }
		return render();
	}
	if (action === "skill-import" || action === "skill-rescan") {
		try { await api("/api/skills", action === "skill-import" ? {action:"import", path:sheet.querySelector("#skill-import-path")?.value || ""} : {action:"rescan"}); if(action==="skill-import")actionDrafts.delete("skill-import-path"); reduce({type:"snapshot",data:await api("/api/state",undefined,"GET")}); }
		catch(error) { errors.set("profiles",error.message); }
		return render();
	}
	if (action === "remove-agent-memory") {
		const agentID = button.dataset.agentId || settingsAgentID();
		const sessionID = store.sessions[store.active]?.agent_id === agentID ? store.active : "";
		const target = button.dataset.reference ? { reference: id, session_id: sessionID } : { note: id };
		try { await api("/api/agent-memory/remove", { agent_id: agentID, ...target, confirm: true }); agentDataKey = ""; }
		catch (error) { errors.set("profiles", error.message); }
		return render();
	}
	if (action === "revoke-standing-grant" || action === "revoke-all-standing-grants") {
		const ids = id ? [id] : settingsPageContext(null).standingGrants.map((grant) => grant.id);
		try { for (const grant of ids) await api("/api/standing-grants",{id:grant}); await refreshPermissionLists(); } catch(error) { errors.set("standing_grants",error.message); render(); }
		return;
	}
  if (action === "registered-folder-remove") {
    button.disabled = true;
    try {
      await api("/api/repositories", { path: id }, "DELETE");
      document.dispatchEvent(new CustomEvent("folders.changed"));
      await refreshPermissionLists();
    } catch (error) {
      errors.set("registered_folders", error.message);
      render();
    }
    return;
  }
  if (action.startsWith("trusted-folder-")) {
    const folders = [...(store.config.shell?.trusted_folders || [])];
    if (action === "trusted-folder-add" || action === "trusted-folder-change") {
      if (trustedFolderEditor !== null) return;
      trustedFolderEditor = action === "trusted-folder-add" ? "" : id;
      errors.delete("shell.trusted_folders");
      render();
      sheet.querySelector("#trusted-folder-path")?.focus();
      return;
    }
    if (action === "trusted-folder-cancel") {
      trustedFolderEditor = null;
      actionDrafts.delete("trusted-folder-path");
      errors.delete("shell.trusted_folders");
      return render();
    }
    if (action === "trusted-folder-delete") {
      const index = folders.findIndex((entry) => entry.path === id);
      if (index < 0) return;
      folders.splice(index, 1);
    } else {
      if (trustedFolderEditor === null) return;
      const path = sheet.querySelector("#trusted-folder-path")?.value?.trim();
      if (!path) return;
      const entry = { path, added_at: new Date().toISOString(), source: "settings" };
      if (trustedFolderEditor === "") folders.push(entry);
      else {
        const index = folders.findIndex((saved) => saved.path === trustedFolderEditor);
        if (index < 0) {
          trustedFolderEditor = null;
          actionDrafts.delete("trusted-folder-path");
          errors.set("shell.trusted_folders", "The folder was removed");
          return render();
        }
        folders[index] = entry;
      }
    }
    try {
      const config = await api("/api/config", { shell: { trusted_folders: folders } });
      trustedFolderEditor = null;
      actionDrafts.delete("trusted-folder-path");
      errors.delete("shell.trusted_folders");
      reduce({ type: "config.changed", data: { config } });
    } catch (error) { errors.set("shell.trusted_folders", error.message); }
    return render();
  }
  if (action === "operator-context") {
    const enabled = !(store.config.shell?.operator_context ?? store.shell_identity?.operator_context);
    try {
      await api("/api/config", {shell:{operator_context:enabled}});
      store.config.shell = { ...(store.config.shell || {}), operator_context: enabled };
      store.shell_identity = { ...(store.shell_identity || {}), operator_context: enabled };
      // The authoritative event can redraw the sheet before this request
      // resolves, leaving `button` detached. Render from the observed store so
      // the live control always reflects the successful request as well.
      render();
    }
    catch (error) { errors.set("shell", error.message); render(); }
    return;
  }
  if (action === "untrusted-operator-toggle") {
    drafts.set("shell.ask_untrusted_operator", button.getAttribute("aria-checked") !== "true");
    draftKinds.set("shell.ask_untrusted_operator", "boolean");
    return render();
  }
	if (action === "local-network-toggle") {
		const enabled = button.getAttribute("aria-checked") !== "true";
		button.setAttribute("aria-checked", String(enabled));
		button.classList.toggle("on", enabled);
		for (const input of sheet.querySelectorAll("[data-local-subnet]")) input.disabled = !enabled;
		return;
	}
  if(action==="run-first-setup"){location.href="/setup";return}
  if(action==="install-local-model"){ location.href="/setup?from=settings";return }
  if (action === "open-setup") {
    if(activeSection!=="models" && activeSection!=="agents") selectSettingsSection("models");
    newModel={id:uniqueID("new-model"),agent:button.dataset.agentId,serverOnly:button.dataset.serverOnly === "1",revision:0,test:0};
    chooseNewServer(newModel,button.dataset.serverId||"");
    writeSettingsAddress();
    sheet.querySelector(".settings-content")?.scrollTo(0,0);
    return;
  }
  if(action==="new-model-cancel"){newModel=null;return render()}
  if(newModel && action==="new-model-detect") { if(await suggestModels(newModel,true) && newModel.detected?.length) {newModel.review=true; render();} return; }
  if(newModel && (action==="new-model-test"||action==="new-model-save")) return submitNewModel(newModel,action==="new-model-test");
  if (action === "model-start" || action === "model-stop" || action === "model-remove") {
    try {
      if (action === "model-remove") {
        await api(`/api/model-install?remove=${encodeURIComponent(id)}`, undefined, "DELETE");
        delete store.model_states[id];
      } else {
        const data = await api(`/api/model/${action === "model-start" ? "start" : "stop"}`, {connection_id:id});
        reduce({type:"model.state",data});
      }
      errors.delete(`connections.${id}`);
    } catch(error) { errors.set(`connections.${id}`, error.message); }
    render(); return;
  }
  if (action === "config-toggle" || action === "config-choice") {
    const path = button.dataset.path;
    const value = action === "config-toggle" ? button.dataset.value === "true" : button.dataset.value;
    if (path === "chat.read_aloud_voice" && value === "kokoro:download") {
      kokoroRequested = true;
      render();
      return;
    }
    if (path === "chat.read_aloud_voice") speech.speak("voice-preview", "This is how I will read your answers.", value);
    proposedFields.delete(path);
    drafts.set(path, value);
    draftKinds.set(path, action === "config-toggle" ? "boolean" : "text");
    settingsSaveAlarm = false;
    if (button.closest(".connection-editor")) return render();
    return void applySetting(path);
  }
  if (action === "probe") {
    const pendingPrefix = `connections.${id}.`;
    const connection = connectionList().find((x) => x.id === id);
    if (connection) connection._probing = true;
    // visible within the same frame as the click. The line names the address it
    // is connecting to before any request has answered, and the walk's own events
    // replace it as they land.
    const typedAddress = current(`connections.${id}.base_url`, connection?.base_url || "") || "the address";
    probeMessages.set(id, { ...(probeMessages.get(id) || {}), message: "", alarm: false, walking: { line: `connecting to ${typedAddress}`, processed: 0, total: 0 } });
    render();
    try {
      const discovered = await api(`/api/connections/${encodeURIComponent(id)}/probe`, {
        base_url: current(`${pendingPrefix}base_url`, connection?.base_url || ""),
        model: current(`${pendingPrefix}model`, connection?.model || ""),
        api_key: current(`${pendingPrefix}api_key`, ""),
        request_timeout_s: Number(current(`${pendingPrefix}request_timeout_s`, connection?.request_timeout_s || 0)) || 0,
      });
      // THE ADDRESS FIELD IS HIS. A host typed with no port comes back
      // as "port_required" with what each port answered, and NOTHING is written into
      // the field — the note names the ports and he adds the one he wants. The only
      // value Test still proposes into base_url is a PATH on the port he typed
      // himself -(h) keeps), never another
      // port: that is what put :11434 in his field after he typed the bare address.
      // The walk is finished the moment Test answers, however it answered.
      probeMessages.set(id, { ...(probeMessages.get(id) || {}), walking: null });
      probeMessages.set(id, {
		...(probeMessages.get(id) || {}),
        ...discovered,
        message: discovered.message || "Test failed — no result",
        alarm: discovered.status !== "passed",
      });
      if (connection) connection._probing = false;
      render();
    } catch (error) {
      if (connection) connection._probing = false;
      errors.delete(`connections.${id}`);
      const full = String(error.message || "");
      probeMessages.set(id, { message: connectionFailureSentence(full, typedAddress), detail: full, alarm: true });
      render();
    }
    return;
  }
  if (action === "measure-connection") {
    const currentState = await api(`/api/eval/measure?connection_id=${encodeURIComponent(id)}`, undefined, "GET").catch(() => ({ running: false }));
    try {
      if (currentState.running) await api(`/api/eval/measure?connection_id=${encodeURIComponent(id)}`, undefined, "DELETE");
      else await api("/api/eval/measure", { connection_id: id });
      probeMessages.set(id, {
        ...(probeMessages.get(id) || {}),
        measureRunning: !currentState.running,
        message: currentState.running ? "Evaluation Harness stopping" : "",
        alarm: false,
		harnessWalking: currentState.running ? null : { line: "brief 0 of 10", processed: 0, total: 10 },
      });
      if (!currentState.running) void refreshMeasurement(id);
    } catch (error) { probeMessages.set(id, { ...(probeMessages.get(id) || {}), message: error.message, alarm: true }); }
    return render();
  }
  if (action === "recommended-connection") {
    try {
      const answer = await api(`/api/connections/${encodeURIComponent(id)}/recommended`, {});
			const changed = applyRecommendedValues(id, answer);
			probeMessages.set(id, { ...(probeMessages.get(id) || {}), message: `Proposed: ${changed.join(", ")}`, alarm: false });
    } catch (error) { probeMessages.set(id, { ...(probeMessages.get(id) || {}), message: error.message, alarm: true }); }
    return render();
  }
  if (action === "duplicate-connection") return duplicateConnection(id);
  if (action === "remove-connection") return removeConnection(id);
  if (action === "new-session") return newSession();
  if (action === "close-session") return closeSession(id);
  if (action === "reset-session") return resetSession(id);
  if (action === "empty-operator-attachments") {
	try{await api("/api/operator-files",{action:"empty_attachments",confirm:true});await refreshOperatorFileState()}
	catch(error){errors.set("workspace",error.message);render()}
	return;
  }
  if (action === "adopt-instructions") {
	const cleanup=sheet.querySelector("#adopt-instruction-cleanup")?.checked===true;
	try{await api("/api/operator-files",{action:"adopt_instructions",dir:id,cleanup,confirm_cleanup:cleanup});await refreshOperatorFileState();await refreshWorkspaceState()}
	catch(error){errors.set("workspace",error.message);render()}
	return;
  }
  if (action === "session-tool-toggle") {
    const active = store.sessions[store.active];
    if (!active) return;
    try {
      const result = await api(`/api/tools/${encodeURIComponent(id)}`, {
        session_id: active.id,
        enabled: button.dataset.enabled !== "true",
      });
      if (result.deferred) errors.set(`tools.${id}`, "Saved for new chats. This chat keeps its current tools.");
      else errors.delete(`tools.${id}`);
      render();
    } catch (error) {
      errors.set(`tools.${id}`, error.message);
      render();
    }
    return;
  }
	if (action === "store-shell-credential") return storeShellCredential();
	if (action === "test-shell-credential") return shellCredentialAction("test");
	if (action === "clear-shell-credential") return shellCredentialAction("clear");
	if (action === "setup-service-account") return setupServiceAccount();
	if (action === "service-identity-toggle") {
    const saved = !!store.config.shell?.service_account?.enabled;
    const enabled = !pendingValue("service-identity", saved);
    stageAction("service-identity", saved, enabled, async () => {
      if (enabled) {
        await setupServiceAccount();
        if (serviceAccountAlarm) throw new Error(serviceAccountMessage);
      } else {
        const result = await api("/api/config", { shell: { service_account: { enabled: false } } });
        reduce({ type: "config.changed", data: { config: result } });
        await refreshServiceAccountStatus(true);
      }
    });
    return render();
  }
	if (action === "disable-service-account") {
		try {
			const result = await api("/api/config", {shell:{service_account:{enabled:false}}});
			reduce({ type: "config.changed", data: { config: result } });
			serviceAccountMessage = "service identity turned off";
			serviceAccountAlarm = false;
		} catch (error) {
			serviceAccountMessage = error.message;
			serviceAccountAlarm = true;
		}
		return render();
	}
	if (action === "refresh-service-account") return refreshServiceAccountStatus();
	// pairing a phone is three presses — Pair, compare, They match — and
	// each one is an action rather than a setting, because none of them is a value.
	if (action === "broker-pair" || action === "broker-confirm" || action === "broker-revoke" || action === "broker-cancel") {
		const verb = { "broker-pair": "pair", "broker-confirm": "confirm", "broker-revoke": "revoke", "broker-cancel": "cancel" }[action];
		brokerMessage = verb === "pair" ? "asking the broker for a pairing code…" : "";
		brokerAlarm = false;
		render();
		try {
			await api("/api/broker", { action: verb });
			brokerMessage = verb === "pair" ? "scan the square with the phone, then compare the fingerprint"
				: verb === "confirm" ? "paired"
				: verb === "cancel" ? "pairing cancelled"
				: "the pairing is revoked";
		} catch (error) {
			brokerMessage = error.message;
			brokerAlarm = true;
		}
		await refreshBrokerStatus();
		if (verb === "pair" || verb === "confirm") watchBrokerPairing();
		if (verb === "revoke") { phoneAccess = null; phoneAccessOpen = false; }
		return render();
	}
  if (action === "phone-access-open") {
    phoneAccessOpen = !phoneAccessOpen;
    phoneAccessError = "";
    if (phoneAccessOpen) {
      try { phoneAccess = await api("/api/phone-access", undefined, "GET"); }
      catch (error) { phoneAccess = null; phoneAccessError = error.message; }
    }
    return render();
  }
  if (["phone-grant-setting", "phone-revoke-setting", "phone-grant-folder", "phone-revoke-folder", "phone-add-route", "phone-remove-route"].includes(action)) {
    const write = sheet.querySelector("#phone-access-mode")?.value === "write";
    const body = { action: action.slice(6).replace("-", "_"), id, write };
    phoneAccessError = "";
    try {
      if (action === "phone-grant-setting") body.id = sheet.querySelector("#phone-access-setting")?.value || "";
      if (action === "phone-grant-folder" || action === "phone-add-route") {
        const picked = await api("/api/folder-picker", {});
        if (!picked.path) return;
        body.path = picked.path;
      }
      // item 379: a capture route is a name, a folder and the formats the phone may send
      if (action === "phone-add-route") Object.assign(body, { name: sheet.querySelector("#phone-route-name")?.value || "", formats: (sheet.querySelector("#phone-route-formats")?.value || "csv").split(",") });
      phoneAccess = await api("/api/phone-access", body);
    } catch (error) { phoneAccessError = error.message; }
    return render();
  }
  if (action === "connector-add" || action === "connector-edit") {
    if (connectorEditor || connectorBusy) return;
    connectorEditor = { name: id || "", error: "" };
    render();
    sheet.querySelector(id ? "#connector-url" : "#connector-name")?.focus();
    return;
  }
  if (action === "connector-cancel") {
    if (!connectorBusy) clearConnectorEditor();
    return render();
  }
  if (action === "connector-save" || action === "connector-remove") {
    if (connectorBusy) return;
    const removal = action === "connector-remove";
    const form = connectorEditor;
    if (removal ? !!form : !form) return;
    const value = (field) => sheet.querySelector("#connector-" + field)?.value || "";
    const entry = removal ? { name: id } : {
      name: form.name || value("name").trim(),
      kind: value("kind"),
      url: value("url").trim(),
      auth: value("auth"),
      allowed_methods: value("methods").split(/[,\s]+/).filter(Boolean),
      allowed_headers: value("headers").split(/[,\s]+/).filter(Boolean),
    };
    connectorBusy = true;
    try {
      const operation = removal ? "remove" : form.name ? "edit" : "add";
      const config = await api("/api/connectors", { operation, entry });
      clearConnectorEditor();
      errors.delete("services");
      reduce({ type: "config.changed", data: { config } });
    } catch (error) {
      if (form) form.error = error.message;
      else errors.set("services", error.message);
    } finally {
      connectorBusy = false;
      if (open) render();
    }
    return;
  }
	if (action === "credential-open-add" || action === "credential-cancel-add" || action === "credential-edit") {
		for (const key of actionDrafts.keys()) if (key.startsWith("credential-")) actionDrafts.delete(key);
		advancedConnections.delete("credential");
		credentialMessage = "";
		credentialAlarm = false;
		credentialErrorField = "";
		const entry = action === "credential-edit" ? credentialList.find((value) => value.name === id) : null;
		if (action === "credential-edit" && !entry) return;
		credentialEditName = entry?.name || "";
		credentialKind = action === "credential-cancel-add" ? "" : entry?.kind === "key" || entry?.kind === "login" ? entry.kind : entry ? "sign-in" : "choose";
		if (entry) {
			credentialProvider = entry.kind === "google" ? "google" : "entra";
			const prefix = credentialKind === "key" ? "credential" : credentialKind === "login" ? "credential-login" : `credential-${credentialProvider}`;
			const origins = entry.origins?.length ? entry.origins.join("\n") : entry.origin || "";
			actionDrafts.set(`${prefix}-name`, entry.name);
			actionDrafts.set(`${prefix}-${credentialKind === "login" ? "origins" : "origin"}`, origins);
			if (credentialKind === "key") actionDrafts.set("credential-scheme", entry.scheme || (entry.header ? "header" : "bearer"));
            if (credentialKind === "key" && entry.header) actionDrafts.set("credential-header", entry.header);
		}
		return render();
	}
	if (action === "credential-add") {
		const field = (id) => sheet.querySelector(id)?.value || "";
		const secret = field("#credential-secret");
		credentialMessage = "";
		credentialAlarm = false;
		try {
			credentialList = (await api("/api/credentials", {
				action: "save_key", previous: credentialEditName, scheme: field("#credential-scheme"), password: field("#credential-password"), name: field("#credential-name").trim(), origins: field("#credential-origin").trim().split(/\s+/).filter(Boolean),
				header: field("#credential-header").trim(), secret,
			})).credentials || [];
			for (const id of ["#credential-name", "#credential-origin", "#credential-header", "#credential-secret", "#credential-password", "#credential-scheme"]) {
				const input = sheet.querySelector(id);
				if (input) input.value = "";
				actionDrafts.delete(id.slice(1));
			}
			credentialMessage = "stored";
			credentialKind = "";
			credentialEditName = "";
			credentialErrorField = "";
		} catch (error) {
			showCredentialInputError(error);
		}
		return render();
	}
	if (action === "credential-login-add") {
		const field = id => sheet.querySelector(`#credential-login-${id}`)?.value || "";
		credentialMessage = ""; credentialAlarm = false;
		try {
			credentialList = (await api("/api/credentials", {action:"add_login",name:field("name").trim(),origins:field("origins").trim().split(/\s+/).filter(Boolean),secret:field("password")})).credentials || [];
			for (const id of ["name","origins","password"]) {const input=sheet.querySelector(`#credential-login-${id}`);if(input) input.value="";actionDrafts.delete(`credential-login-${id}`);}
			credentialMessage="stored";
			credentialKind="";
			credentialEditName = "";
			credentialErrorField = "";
		} catch(error) {showCredentialInputError(error);}
		return render();
	}
	if (action === "credential-entra-add") {
		const field = (selector) => sheet.querySelector(selector)?.value?.trim() || "";
		credentialMessage = "";
		credentialAlarm = false;
		try {
			const origin = field("#credential-entra-origin"), name = field("#credential-entra-name");
			const microsoft = /^https:\/\/(graph\.microsoft\.com|management\.azure\.com|outlook\.office365\.com)(:443)?\/?$/i.test(origin);
			credentialList = (await api("/api/credentials", {
				action: microsoft ? "sign_in" : "add_entra", name, origin,
				tenant: field("#credential-tenant"), client_id: field("#credential-client-id"), scopes: field("#credential-scopes"),
			})).credentials || [];
			for (const selector of ["#credential-entra-name", "#credential-entra-origin", "#credential-tenant", "#credential-client-id", "#credential-scopes"]) {
				const input = sheet.querySelector(selector);
				if (input) input.value = "";
				actionDrafts.delete(selector.slice(1));
			}
			credentialMessage = microsoft ? "Signed in" : "Entra credential added — sign in when ready";
			credentialKind = "";
			credentialEditName = "";
			credentialErrorField = "";
		} catch (error) {
			showCredentialInputError(error);
		}
		return render();
	}
	if (action === "credential-google-add") {
		const field = (selector) => sheet.querySelector(selector)?.value?.trim() || "";
		credentialMessage = ""; credentialAlarm = false;
		try {
			credentialList = (await api("/api/credentials", {
				action: "add_google", name: field("#credential-google-name"), origin: field("#credential-google-origin"),
				client_id: field("#credential-google-client-id"), client_secret: field("#credential-google-client-secret"), scopes: field("#credential-google-scopes"),
			})).credentials || [];
			for (const selector of ["#credential-google-name", "#credential-google-origin", "#credential-google-client-id", "#credential-google-client-secret", "#credential-google-scopes"]) {
				const input = sheet.querySelector(selector); if (input) input.value = ""; actionDrafts.delete(selector.slice(1));
			}
			credentialMessage = "Google credential added — sign in when ready";
			credentialKind = "";
			credentialEditName = "";
			credentialErrorField = "";
		} catch (error) { showCredentialInputError(error); }
		return render();
	}
	if (action === "credential-sign-in" || action === "credential-device-code" || action === "credential-sign-out") {
		const verb = { "credential-sign-in": "sign_in", "credential-device-code": "device_code", "credential-sign-out": "sign_out" }[action];
		credentialMessage = verb === "sign_in" ? "Finish sign-in in the browser…" : verb === "device_code" ? "Requesting a device code…" : "Signing out…";
		credentialAlarm = false;
		render();
		try {
			const result = await api("/api/credentials", { action: verb, name: id });
			if (verb === "device_code") {
				credentialDevice = { name: id, ...result };
				credentialMessage = result.message || "Use the code shown above";
				void watchCredentialSignIn(id);
			} else {
				credentialList = result.credentials || [];
				credentialDevice = {};
				credentialMessage = verb === "sign_out" ? "signed out" : "signed in";
			}
		} catch (error) {
			credentialMessage = error.message;
			credentialAlarm = true;
		}
		return render();
	}
	if (action === "credential-remove") {
		try {
			credentialList = (await api("/api/credentials", { action: "remove", name: id })).credentials || [];
			credentialMessage = "removed";
			credentialAlarm = false;
		} catch (error) {
			credentialMessage = error.message;
			credentialAlarm = true;
		}
		return render();
	}
	if (action === "apply-hardening") return hardeningAction("apply");
	if (action === "verify-hardening") return hardeningAction("verify");
	if (action === "refresh-hardening") return refreshHardeningStatus();
	if (action === "save-notification") return notificationAction("save");
	if (action === "change-notification") {
		notificationEditing = !notificationEditing;
		render();
		if (notificationEditing) sheet.querySelector("#discord-webhook-url")?.focus();
		return;
	}
	if (action === "test-notification") return notificationAction("test", id);
	if (action === "clear-notification") return notificationAction("clear");
	if (action === "install-update") return installUpdate();
	if (action === "check-update") return checkUpdate();
	if (action === "sign-in-start") {
		const enabled = !pendingValue("sign-in-start", !!signInStart.enabled);
		stageAction("sign-in-start", !!signInStart.enabled, enabled, async () => { signInStart = { loaded: true, busy: false, error: "", ...await api("/api/sign-in-start", { enabled }) }; });
		return render();
	}
	// the export is a plain read, saved through the browser. No new probe,
	// no elevation, and the file is already redacted by the time it arrives here.
	if (action === "export-diagnostics") {
		try {
			const body = await api("/api/diagnostics", undefined, "GET");
			const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
			const blob = new Blob([JSON.stringify(body, null, 2)], { type: "application/json" });
			const link = document.createElement("a");
			link.href = URL.createObjectURL(blob);
			link.download = `agent_b-diagnostics-${stamp}.json`;
			link.click();
			URL.revokeObjectURL(link.href);
		} catch (error) {
			settingsSaveMessage = `Export failed: ${error.message}`;
			settingsSaveAlarm = true;
			render();
		}
		return;
	}
	if (action === "remove-hardening") {
		return hardeningAction("remove");
	}
  if (action === "copy") {
    if (button.dataset.value) await navigator.clipboard?.writeText(button.dataset.value);
  }
}

async function refreshMeasurement(id) {
  for (let attempt = 0; attempt < 400; attempt += 1) {
    await new Promise((resolve) => setTimeout(resolve, 750));
    const state = await api(`/api/eval/measure?connection_id=${encodeURIComponent(id)}`, undefined, "GET").catch(() => null);
    if (state?.running) {
      // The bar follows the run: its line is the brief and the arm the server is
      // on, and the fraction is real because the brief count is fixed.
      const seat = sheet.querySelector(`[data-harness-wait="${CSS.escape(id)}"] .wait`);
      const walking = { line: state.text || "running the briefs", processed: Number(state.processed) || 0, total: Number(state.total) || 0 };
      probeMessages.set(id, { ...(probeMessages.get(id) || {}), harnessWalking: walking });
      if (seat) { seat.querySelector(".wait-line").textContent = walking.line; setWaitProgress(seat, walking); }
      else if (open && activeSection === "agents") render();
      continue;
    }
    if (!state) continue;
    probeMessages.set(id, { ...(probeMessages.get(id) || {}), measureRunning: false, harnessWalking: null, message: state.error || "", alarm: !!state.error }); // item 356: the grade is shown once, by renderMeasurement
    reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
    if (open && activeSection === "agents") render();
    return;
  }
}

// pairing and phone presence both change independently of a press.
// Keep watching for the whole time Settings is open so an absent phone becomes present,
// or a live phone becomes absent, without a reload.
let brokerWatch = null;
function watchBrokerPairing() {
	if (brokerWatch) return;
	brokerWatch = setInterval(async () => {
		await refreshBrokerStatus();
		if (open && activeSection === "devices") render();
	}, 1500);
}

function showCredentialInputError(error) {
  credentialMessage = error.message;
  credentialAlarm = true;
  credentialErrorField = ["name", "origin", "secret", "header", "tenant", "client_id", "scopes"].includes(error.field) ? error.field : "";
  revealCredentialError = !!credentialErrorField;
}

async function refreshCredentials() {
	try {
		const listing = await api("/api/credentials", undefined, "GET");
		credentialList = listing.credentials || [];
		sshHosts = listing.ssh_hosts || [];
	} catch (error) {
		credentialList = [];
		sshHosts = [];
		credentialMessage = error.message;
		credentialAlarm = true;
	}
}

async function refreshStorage() {
  await Promise.all([refreshStorageUsage(), refreshBrowserData(), refreshOperatorFileState(), refreshWorkspaceState()]);
}

async function refreshStorageUsage() {
  try {
    storageUsage = await api("/api/storage-usage", undefined, "GET");
    errors.delete("storage");
  } catch (error) {
    storageUsage = null;
    errors.set("storage", error.message);
  }
  if (open && activeSection === "storage") render();
}

async function refreshBrowserData() {
  try {
    browserDataBytes = (await api("/api/browser-data", undefined, "GET")).bytes;
    errors.delete("browser-data");
  } catch (error) {
    browserDataBytes = null;
    errors.set("browser-data", error.message);
  }
  if (open && activeSection === "storage") render();
}

async function watchCredentialSignIn(name) {
	for (let attempt = 0; attempt < 300; attempt += 1) {
		await new Promise((resolve) => setTimeout(resolve, 1000));
		await refreshCredentials();
		const entry = credentialList.find((item) => item.name === name);
		if (entry?.account) {
			credentialDevice = {};
			credentialMessage = `signed in as ${entry.account}`;
			credentialAlarm = false;
			if (open) render();
			return;
		}
	}
}

async function refreshBrokerStatus() {
	try { brokerStatus = await api("/api/broker/status", undefined, "GET"); }
	catch { brokerStatus = { state: "unknown" }; }
}

async function refreshServiceAccountStatus(preserveMessage = false) {
	try {
		const status = await api("/api/service-account", undefined, "GET");
		serviceAccountStatus = { ...status, loaded: true };
		if (!preserveMessage) {
			serviceAccountMessage = "";
			serviceAccountAlarm = false;
		}
	} catch (error) {
		serviceAccountStatus = { loaded: true, supported: false, exists: false, administrator: false };
		serviceAccountMessage = error.message;
		serviceAccountAlarm = true;
	}
	if (open) render();
}

async function refreshSignInStart() {
	try { signInStart = { loaded: true, busy: false, error: "", ...await api("/api/sign-in-start", undefined, "GET") }; }
	catch (error) { signInStart = { ...signInStart, loaded: true, busy: false, error: error.message }; }
	if (open && activeSection === "about") render();
}

function selectedHardeningConnectionID() {
	const ready = connectionList().filter((connection) => !connectionReason(connection));
	if (ready.some((connection) => connection.id === hardeningConnectionID)) return hardeningConnectionID;
	const activeID = store.sessions[store.active]?.connection_id;
	hardeningConnectionID = ready.some((connection) => connection.id === activeID) ? activeID : ready[0]?.id || "";
	return hardeningConnectionID;
}

async function refreshHardeningStatus(preserveMessage = false) {
	const connectionID = selectedHardeningConnectionID();
	if (!connectionID) {
		hardeningStatus = { loaded: true, supported: true, applied: false };
		hardeningMessage = "select a model connection before applying host protections";
		hardeningAlarm = true;
		if (open) render();
		return;
	}
	try {
		const status = await api(`/api/hardening?connection_id=${encodeURIComponent(connectionID)}`, undefined, "GET");
		hardeningStatus = { ...status, loaded: true };
		const operation = status.operation || {};
		hardeningBusy = operation.state === "running";
		if (operation.message && (!preserveMessage || operation.state === "running")) {
			hardeningMessage = operation.message;
			hardeningAlarm = operation.state === "failed";
		} else if (!preserveMessage) {
			hardeningMessage = "";
			hardeningAlarm = false;
		}
	} catch (error) {
		hardeningStatus = { loaded: true, supported: true, applied: false };
		hardeningMessage = error.message;
		hardeningAlarm = true;
	}
	if (open) render();
}

async function hardeningAction(action) {
	const connectionID = selectedHardeningConnectionID();
	if (!connectionID) {
		hardeningMessage = "Test and select a runnable model connection before changing host protections.";
		hardeningAlarm = true;
		return render();
	}
	hardeningBusy = true;
	hardeningAlarm = false;
	hardeningMessage = action === "verify"
		? "Verifying ACL and outbound policy…"
		: hardeningStatus.harness_elevated
			? "Agent_b is already elevated; applying directly without a UAC prompt."
			: "Windows elevation requested. Respond if a UAC prompt appears.";
	render();
	try {
		const lanSwitch = sheet.querySelector('[data-action="local-network-toggle"]');
		const allowLocalNetwork = action === "apply" ? lanSwitch?.getAttribute("aria-checked") === "true" : !!store.config.shell?.allow_local_network;
		const localSubnets = action === "apply" && allowLocalNetwork
			? [...sheet.querySelectorAll("[data-local-subnet]:checked")].map((input) => input.value)
			: store.config.shell?.confirmed_local_subnets || [];
		const result = await api("/api/hardening", { action, connection_id: connectionID, allow_local_network: allowLocalNetwork, local_subnets: localSubnets });
		hardeningStatus = { ...(result.status || hardeningStatus), loaded: true };
		if (action === "apply" && result.ok !== false) {
			store.config.shell.allow_local_network = allowLocalNetwork;
			store.config.shell.confirmed_local_subnets = allowLocalNetwork ? localSubnets : [];
		}
		if (result.operation) hardeningStatus.operation = result.operation;
		hardeningMessage = result.operation?.message || result.message;
		hardeningAlarm = result.ok === false || result.operation?.state === "failed" || (action === "apply" && !hardeningStatus.applied);
	} catch (error) {
		hardeningMessage = error.message;
		hardeningAlarm = true;
		await refreshHardeningStatus(true);
	} finally {
		hardeningBusy = hardeningStatus.operation?.state === "running";
		if (open) render();
	}
}

async function refreshNotificationStatus() {
	try {
		notificationStatus = await api("/api/notifications", undefined, "GET");
	} catch (error) {
		notificationStatus = { configured: false, host: "" };
		notificationMessage = error.message;
		notificationAlarm = true;
	}
	if (open && activeSection === "notifications") render();
}

async function notificationAction(action, way = "", url = "") {
	const input = sheet.querySelector("#discord-webhook-url");
	notificationBusy = true;
	notificationAlarm = false;
	notificationMessage = action === "test" ? "Sending test…" : "Saving…";
	if (input) input.value = "";
	render();
	try {
		const result = await api("/api/notifications", action === "save" ? { action, url } : { action, way });
		notificationStatus = result.notifications || notificationStatus;
		if (action !== "test") notificationEditing = false;
		notificationMessage = action === "test" ? Object.entries(result.answers || {}).map(([way, answer]) => `${way} · ${answer}`).join(" · ") : action === "clear" ? "Discord notifications disabled." : "Discord webhook saved.";
	} catch (error) {
		notificationMessage = error.message;
		notificationAlarm = true;
	} finally {
		notificationBusy = false;
		if (open) render();
	}
}

async function installUpdate() {
	store.update = { ...(store.update || {}), installing: true, error: "" };
	render();
	try {
		const result = await api("/api/update", { action: "install", session_id: store.selection?.session_id || "" });
		store.update = result.update || store.update;
	} catch (error) {
		// item 36r: a run in session — the page asks (app-close.js); the status line says it waits.
		store.update = { ...(store.update || {}), installing: false, error: error.status === 409 && error.field === "run" ? "" : error.message };
	}
	if (open) render();
}

async function checkUpdate() {
	store.update = { ...(store.update || {}), checking: true, error: "" };
	render();
	try {
		store.update = await api("/api/update", { action: "check" });
	} catch (error) {
		store.update = { ...(store.update || {}), checking: false, error: error.message };
	}
	if (open) render();
}

async function setupServiceAccount() {
	const connectionID = selectedHardeningConnectionID();
	if (!connectionID) {
		serviceAccountMessage = "Test and select a runnable model connection first.";
		serviceAccountAlarm = true;
		return render();
	}
	serviceAccountBusy = true;
	serviceAccountAlarm = false;
	serviceAccountSteps = [];
	serviceAccountMessage = "Agent_b sets up its service identity now; Windows will ask once";
	render();
	try {
		const lanSwitch = sheet.querySelector('[data-action="local-network-toggle"]');
		const allowLocalNetwork = lanSwitch?.getAttribute("aria-checked") === "true";
		const localSubnets = allowLocalNetwork ? [...sheet.querySelectorAll("[data-local-subnet]:checked")].map((input) => input.value) : [];
		const result = await api("/api/service-account", { action: "provision", connection_id: connectionID, allow_local_network: allowLocalNetwork, local_subnets: localSubnets });
		serviceAccountStatus = { ...(result.account || serviceAccountStatus), loaded: true };
		store.shell_credential = result.credential || store.shell_credential;
		store.shell_identity = result.identity || store.shell_identity;
		if (result.config) reduce({ type: "config.changed", data: { config: result.config } });
		serviceAccountMessage = result.message;
		serviceAccountLog = result.log || "";
		serviceAccountSteps = result.steps || [];
		serviceAccountAlarm = !result.ok;
		await refreshHardeningStatus();
	} catch (error) {
		if (error.data?.credential) store.shell_credential = error.data.credential;
		serviceAccountLog = error.data?.log || "";
		serviceAccountSteps = error.data?.steps || [];
		serviceAccountMessage = error.message;
		serviceAccountAlarm = true;
		await refreshServiceAccountStatus(true);
	} finally {
		serviceAccountBusy = false;
		if (open) render();
	}
}

async function storeShellCredential() {
	const input = sheet.querySelector("#shell-service-password");
	const password = input?.value || "";
	if (input) input.value = "";
	try {
		const status = await api("/api/shell-credential", { action: "store", password });
		store.shell_credential = status;
		shellCredentialMessage = "credential stored";
		shellCredentialAlarm = false;
	} catch (error) {
		shellCredentialMessage = error.message;
		shellCredentialAlarm = true;
	}
	render();
}

async function shellCredentialAction(action) {
	try {
		const result = await api("/api/shell-credential", { action });
		if (action === "clear") {
			store.shell_credential = result;
			shellCredentialMessage = "credential removed";
		} else {
			store.shell_credential = result.credential || store.shell_credential;
			store.shell_identity = result.identity || store.shell_identity;
			serviceAccountMessage = result.message;
			serviceAccountAlarm = false;
		}
		shellCredentialAlarm = false;
	} catch (error) {
		if (action === "test") {
			serviceAccountMessage = error.message;
			serviceAccountAlarm = true;
		} else {
			shellCredentialMessage = error.message;
			shellCredentialAlarm = true;
		}
	}
	render();
}

async function blur(event) {
  const input = event.target;
  if (protectedSelect === input) {
    protectedSelect = null;
    if (deferredSettingsRender) requestAnimationFrame(() => { if (open && deferredSettingsRender) render(); });
  }
  if (input.matches(".setting-input[data-path]")) {
    const path = input.dataset.path;
    if (input.dataset.kind === "secret" && input.value === "•••• set") return;
    if (!drafts.has(path)) return;
	if (path.endsWith(".stop_when_idle_minutes") && (!input.value.trim() || !Number.isInteger(Number(input.value)) || Number(input.value) < 0)) {
	  errors.set(path,"Enter a whole number of minutes, 0 or more"); render(); return;
	}
    if (input.matches("select") || input.closest(".connection-editor") || proposedFields.has(path)) return;
    refreshSaveStatus();
  }
  if (input.matches("[data-session-label]")) {
    try {
      await api(`/api/sessions/${encodeURIComponent(input.dataset.sessionLabel)}`, { label: input.value });
    } catch (error) {
      errors.set(`session.${input.dataset.sessionLabel}`, error.message);
      render();
    }
  }
}

async function change(event) {
  if (event.target.id === "settings-section-picker") {
    showSettingsDestination("settings-section", event.target.value);
    sheet.querySelector("#settings-section-picker")?.focus({ preventScroll: true });
    return;
  }
  if (protectedSelect === event.target) protectedSelect = null;
  if (event.target.matches("#phone-access-mode, #phone-access-setting")) {
    actionDrafts.set(event.target.id, event.target.value);
    return;
  }
  if (event.target.matches("#connector-kind")) {
    actionDrafts.set("connector-kind", event.target.value);
    return render();
  }
  if (event.target.matches("#credential-scheme")) {
    actionDrafts.set("credential-scheme", event.target.value);
    return render();
  }
  if (event.target.matches("#credential-kind")) {
    credentialErrorField = "";
    credentialAlarm = false;
    credentialMessage = "";
    credentialKind = event.target.value;
    return render();
  }
  if (event.target.matches("#credential-provider")) {
    credentialErrorField = "";
    credentialAlarm = false;
    credentialMessage = "";
    credentialProvider = event.target.value === "google" ? "google" : "entra";
    render();
    return;
  }
	if (event.target.matches('.setting-input[data-path="images.connection"]')) {
		// item 345: "comfyui" chooses the ComfyUI provider; anything else a model or automatic
		const comfy = event.target.value === "comfyui";
		for (const [path, next] of [["images.provider", comfy ? "comfyui" : ""], ["images.connection", comfy ? "" : event.target.value], ["images.model", ""]]) {
			drafts.set(path, next);
			draftKinds.set(path, "text");
		}
		if (comfy) return render(); // its fields are filled, then saved with Save
		render();
		return;
	}
	if (event.target.matches(".image-comfy-field")) {
		drafts.set(event.target.dataset.path, event.target.value);
		draftKinds.set(event.target.dataset.path, "text");
		return;
	}
	if (event.target.matches('.setting-input[data-path="images.model"]')) {
		drafts.set("images.model", event.target.value);
		draftKinds.set("images.model", "text");
		render();
		return;
	}
  if (event.target.matches("[data-profile-select]")) {
    try {
      await api("/api/profiles", { action: "switch", name: event.target.value });
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
    } catch (error) {
      errors.set("profiles", error.message);
      render();
    }
    return;
  }
  // the one explicit way out of the dropdown, for a server that cannot
  // enumerate its models. Choosing it turns the control into a field and saves
  // nothing by itself.
  if (event.target.matches('.setting-input[data-path^="connections."][data-path$=".model"]') && event.target.value === "__type__") {
    const id = event.target.dataset.path.split(".")[1];
    typedModels.add(id);
    render();
    return;
  }
  if (event.target.matches("#hardening-connection")) {
    hardeningConnectionID = event.target.value;
    hardeningStatus = { loaded: false, supported: true, applied: false };
    hardeningMessage = "";
    render();
    await refreshHardeningStatus();
    return;
  }
  // PICKING A MODEL FILLS THE REST. Until now Test filled the fields and
  // picking a different model from the list left them describing the one Test happened
  // to try. Nothing here is typed by the operator and nothing here saves.
  if (event.target.matches('.setting-input[data-path^="connections."][data-path$=".model"]') && event.target.value && event.target.value !== "__type__") {
		const path = event.target.dataset.path;
		const id = path.split(".")[1];
		switchContextDraft(id, event.target.value);
		drafts.set(path, event.target.value);
		draftKinds.set(path, "text");
    fillFromPickedModel(id, event.target.value);
    render();
    return;
  }
  if (event.target.matches("select.setting-input[data-path]")) {
    const { path, kind } = event.target.dataset;
    if (path === "chat.read_aloud_voice" && event.target.value === "kokoro:download") {
      drafts.delete(path); draftKinds.delete(path); kokoroRequested = true; render(); return;
    }
    if (path === "chat.read_aloud_voice") speech.speak("voice-preview", "This is how I will read your answers.", event.target.value);
    drafts.set(path, event.target.value);
    draftKinds.set(path, kind || "text");
    proposedFields.delete(path);
    render();
    return;
  }
  if (event.target.matches("select.setting-input[data-server-field]")) {
    const { serverIds, serverField, kind } = event.target.dataset;
    for (const connectionID of serverIds.split(",")) {
      const path = `connections.${connectionID}.${serverField}`;
      drafts.set(path, event.target.value);
      draftKinds.set(path, kind || "text");
      serverDraftPaths.add(path);
    }
    refreshSaveStatus();
    return;
  }
  const select = event.target.closest("[data-session-connection]");
  if (!select) return;
  const id = select.dataset.sessionConnection; // item 345: the attribute the select carries
  try {
    await api(`/api/sessions/${encodeURIComponent(id)}`, { connection_id: select.value });
    errors.delete(`session.${id}`);
    reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
    setActive(id);
  } catch (error) {
    errors.set(`session.${id}`, error.message);
    render();
  }
}

function draftValue(raw, kind = "text") {
  if (kind === "boolean") return raw === true || raw === "true";
  if (kind.startsWith("automatic:")) return String(raw).trim() === "" ? Number(kind.slice(10)) : Number(raw);
  if (kind.startsWith("minutes:")) return String(raw).trim() === "" ? Number(kind.slice(8)) : Math.round(Number(raw) * 60);
  if (kind === "sampling") return String(raw).trim() === "" ? null : Number(raw);
  if (kind === "number") return Number(raw);
  if (kind === "percent") return Number(raw) / 100;
  if (kind === "percent-blank") return String(raw).trim() === "" ? 0 : Number(raw) / 100; // item 36n: blank is the default or off
  if (kind === "automatic-summary") return String(raw).trim() === "" ? .90 : Number(raw) / 100;
  if (kind === "list") return String(raw).split(",").map((value) => value.trim()).filter(Boolean);
  if (kind === "command") return String(raw).trim().split(/\s+/).filter(Boolean);
  return raw;
}

async function selectedSampling(id,base_url,api_key,model) {
  try {
    const reply=await api(`/api/connections/${encodeURIComponent(id)}/models`,{base_url,api_key,check_window:true,selected_model:model});
    return reply.model_defaults?.[model]?.sampling;
  } catch { return undefined; }
}

function mergeSampling(published,values) {
  const pair={};
  for(const mode of ["thinking","nonthinking"]){
    const from={...published?.[mode]?.from};
    for(const key of Object.keys(values)) from[key]="user";
    pair[mode]={...published?.[mode],...values,from};
  }
  return pair;
}

function combinedPatch(entries) {
  const result = {};
  const connections = new Map();
  for (const [path, raw] of entries) {
    const parts = path.split(".");
    const value = draftValue(raw, draftKinds.get(path));
    if (parts[0] === "connections") {
      const item = connections.get(parts[1]) || { id: parts[1] };
      if(parts[2]==="model"){
        const connection=connectionList().find(c=>c.id===item.id);
        const published=probeMessages.get(item.id)?.modelDefaults?.[value]?.sampling;
        if(connection && connection.model!==value && !connection.models?.some(m=>m.model===value) && published) item.sampling=structuredClone(published);
      }
      assign(item, parts.slice(2), value);
      if(parts[2]==="sampling") assign(item,["sampling",parts[3],"from",parts[4]],value==null?"":"user");
      connections.set(parts[1], item);
    } else assign(result, parts, value);
  }
  if (connections.size) result.connections = [...connections.values()];
  return result;
}

async function saveSettings(pathPrefix, keepDrafts = false) {
  if (settingsSaving) {
		await settingsSaveDone;
		return saveSettings(pathPrefix, keepDrafts);
	}
  const entries = [...drafts.entries()].filter(([path]) =>
    Array.isArray(pathPrefix) ? pathPrefix.includes(path) : path.startsWith(pathPrefix));
  if (!entries.length) return true;
  const changedPaths = entries.map(([path]) => path);
  const configBeforeSave = store.config;
  settingsSaving = true;
  let finishSave;
  settingsSaveDone = new Promise((resolve) => { finishSave = resolve; });
  settingsSaveMessage = "Saving changes…";
  settingsSaveAlarm = false;
  refreshSaveStatus();
  try {
    for(const [path,value] of entries) if(path.endsWith(".model")) await probeMessages.get(path.split(".")[1])?.modelDefaults?.[value]?.pending;
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 10000);
    let result;
    try { result = await api("/api/config", combinedPatch(entries), "POST", { signal: controller.signal }); }
    catch (error) { if (controller.signal.aborted) { const timeout = new Error("no answer"); timeout.field = "config"; throw timeout; } throw error; }
    finally { clearTimeout(timer); }
    for (const [path, saved] of entries) {
      if (!Object.is(drafts.get(path), saved)) continue;
      proposedFields.delete(path);
      serverDraftPaths.delete(path);
      drafts.delete(path);
      draftKinds.delete(path);
      errors.delete(path);
    }
    // The event stream can apply a newer config while this response is in flight.
    // Apply the response only when no authoritative config update has arrived.
    if (store.config === configBeforeSave) reduce({ type: "config.changed", data: { config: result } });
    settingsSaveMessage = "Saved";
    if (changedPaths.includes("operator_files.log_retention_days") && open && activeSection === "storage") void refreshStorageUsage();
    if (changedPaths.some((path) => path === "shell.service_account.account" || path === "shell.service_account.domain"))
      await refreshServiceAccountStatus();
  } catch (error) {
    // an exact field refusal belongs only under that field. The row is
    // expanded so the field is visible; group failures have their own section seat.
    if (!keepDrafts) {
      discardConnectionDrafts(entries.filter(([path, refused]) => Object.is(drafts.get(path), refused)).map(([path]) => path));
    }
    const field = changedPaths.includes(error.field) ? error.field : changedPaths[0];
    errors.set(field, error.message);
    const connection = /^connections\.([A-Za-z0-9-]+)\./.exec(error.field || "")?.[1];
    if (connection) {
      expanded.add(connection);
    }
    settingsSaveMessage = error.message === "no answer" ? "Save failed · no answer" : "Save failed";
    settingsSaveAlarm = true;
    return false;
  } finally {
    settingsSaving = false;
		finishSave();
    if (open) render();
  }
  return true;
}

function assign(target, parts, value) {
  let node = target;
  parts.forEach((part, index) => {
    if (index === parts.length - 1) node[part] = value;
    else node = node[part] ||= {};
  });
}

function clearConnectorEditor() {
  connectorEditor = null;
  for (const key of actionDrafts.keys()) {
    if (key.startsWith("connector-")) actionDrafts.delete(key);
  }
}

async function duplicateConnection(id) {
  const source = connectionList().find((x) => x.id === id);
  if (!source) return;
  const copyID = uniqueID(`${id}-2`);
	try {
		const result = await api(`/api/connections/${encodeURIComponent(id)}/duplicate`, { id: copyID, label: `${source.label} copy` });
		for (const key of expanded) if (!String(key).startsWith("server:")) expanded.delete(key);
		expanded.add(copyID);
		reduce({ type: "config.changed", data: { config: result } });
		void listConnectionModels(copyID);
	} catch (error) {
		errors.set(`connections.${id}`, error.message);
		render();
	}
}

function uniqueID(base) {
  let id = base;
  let suffix = 2;
  while (connectionList().some((connection) => connection.id === id)) id = `${base}-${suffix++}`;
  return id;
}

async function removeConnection(id) {
  try {
    await api(`/api/connections/${encodeURIComponent(id)}`, undefined, "DELETE");
    expanded.delete(id);
    advancedConnections.delete(id);
    windowErrors.delete(id);
    errors.delete(`connections.${id}`);
    discardConnectionDrafts([...drafts.keys()].filter((path) => path.startsWith(`connections.${id}.`)));
  } catch (error) {
    // USE THE FIELD THE SERVER SENT. It is what lets the refusal
    // land on the row that was clicked; a handler that discards it is how the
    // message went missing. The per-row key stays as the fallback, so a refusal
    // from an older build still lands where the operator is looking.
    // the row is EXPANDED when a refusal lands, so the reason and the
    // fields it is about are on screen together. (d): after Remove there are exactly
    // two outcomes, and both are visible in this render — the row gone, or the refusal
    // on it. An unchanged screen is not one of them.
    errors.set(error.field || `connections.${id}`, error.message);
    expanded.add(id);
    render();
  }
}

async function newSession() {
  const body = {
    label: sheet.querySelector("#new-session-label").value,
    connection_id: sheet.querySelector("#new-session-connection").value,
  };
  try {
    const result = await api("/api/sessions", body);
    actionDrafts.delete("new-session-label");
    reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
    setActive(result.session.id);
  } catch (error) {
    errors.set("new-session", error.message);
    render();
  }
}

async function closeSession(id) {
  const item = store.sessions[id];
  try {
    await api(`/api/sessions/${encodeURIComponent(id)}${item?.run.status === "idle" ? "" : "?force=1"}`, undefined, "DELETE");
  } catch (error) {
    errors.set(`session.${id}`, error.message);
    render();
  }
}

async function resetSession(id) {
  try {
    await api(`/api/sessions/${encodeURIComponent(id)}/reset${store.sessions[id]?.run.status === "idle" ? "" : "?force=1"}`, {});
  } catch (error) {
    errors.set(`session.${id}`, error.message);
    render();
  }
}

function connectionReason(connection) {
  const caps = connection.capabilities || {};
  const nctx = connection.context?.n_ctx || connection.capabilities?.n_ctx || store.connection_health?.[connection.id]?.window;
  if (!nctx) return "context unknown — enter the size";
  if (!caps.tool_calls) return "tool calling unavailable";
  if (caps.overflow_behavior === "truncate") return "server truncates context";
  if (!caps.streaming) return "streaming unavailable";
  if (store.config.context?.accounting === "exact" && !caps.tokenize)
    return "exact accounting requested but this server has no /tokenize";
  return "";
}

function html(value) {
  return String(value ?? "").replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch]);
}

// item 34g: an info mark's tooltip is placed inside the window, at most 280px
// wide, before it opens on hover or keyboard focus.
// The nearest ancestor that makes a fixed element relative to itself (a
// transform, filter or containment), or the window.
function fixedFrame(node) {
	for (let element = node.parentElement; element; element = element.parentElement) {
		const style = getComputedStyle(element);
		if (style.transform !== "none" || style.filter !== "none" || /paint|layout|strict|content/.test(style.contain) || /transform|filter/.test(style.willChange)) {
			return element.getBoundingClientRect();
		}
	}
	return { left: 0, top: 0, right: innerWidth, bottom: innerHeight, width: innerWidth, height: innerHeight };
}

function placeSettingTip(event) {
	const mark = event.target?.closest?.(".setting-tip");
	if (!mark) return;
	const place = () => {
		const rect = mark.getBoundingClientRect(), frame = fixedFrame(mark);
		const lo = { x: Math.max(0, frame.left) + 8, y: Math.max(0, frame.top) + 4 };
		const hi = { x: Math.min(innerWidth, frame.right) - 8, y: Math.min(innerHeight, frame.bottom) - 4 };
		const width = Math.min(280, hi.x - lo.x);
		const height = parseFloat(getComputedStyle(mark, "::after").height) || 96;
		const x = Math.max(lo.x, Math.min(rect.right - width, hi.x - width));
		// below the mark when it fits, otherwise above, always inside the frame
		const below = rect.bottom + 4, above = rect.top - 4 - height;
		const y = below + height <= hi.y || above < lo.y ? Math.max(lo.y, Math.min(below, hi.y - height)) : above;
		mark.style.setProperty("--tip-width", `${width}px`);
		mark.style.setProperty("--tip-x", `${x - frame.left}px`);
		mark.style.setProperty("--tip-y", `${y - frame.top}px`);
		mark.dataset.tipLeft = String(Math.round(x));
		mark.dataset.tipTop = String(Math.round(y));
	};
	place();
	requestAnimationFrame(place); // again once the tip is open and its height is known
}
document.addEventListener("focusin", placeSettingTip);
document.addEventListener("pointerover", placeSettingTip);
