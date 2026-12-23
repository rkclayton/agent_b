import { patternHeader } from "./settings-pattern.js";
// split from settings.js (item 3bh): a pure move
import { api, store } from "./bus.js";
import { notePage } from "./page-health.js";
import { refreshAccount } from "./settings-account.js";
import { agentKey } from "./panel-lifetime.js";
import { chooseSettingsAgent, settingsAgentID } from "./app.js";
import { listRegisteredFolders } from "./repositories.js";
import { agentData, attr, errors, render, sectionAliases, sectionLabels, sectionLines, sheet, showAgentNetwork } from "./settings.js";
import { confirmSettingsDeparture, html, pageChanged } from "./settings-save.js";
import { errorMarkup } from "./settings-fields.js";
import { cancelConfirmation } from "./settings-actions.js";
import { refreshStorage, refreshBrokerStatus } from "./settings-refresh.js";
import { imageSkillsVisible, imageTimingVisible, refreshAbout, refreshImageReadiness, refreshImageTiming } from "./settings-images.js";
import { settingsState } from "./settings-state.js";

export function currentCodeProject() {
  const id = store.selection.session_id || store.active;
  const dir = store.sessions[id]?.workspace_dir || store.sessions[id]?.workspace || "";
  return settingsState.open && settingsState.activeSection === "agents" && !store.replay && id && dir
    ? { id, key: id + "\n" + dir } : null;
}

export function syncLanguageSetup() {
  const project = currentCodeProject();
  if (!project) {
    clearTimeout(settingsState.languageTimer);
    settingsState.languageTimer = undefined;
    settingsState.languageSetup = { key: "", rows: [], error: "" };
    settingsState.languageRequest++;
  } else if (settingsState.languageSetup.key !== project.key) {
    settingsState.languageSetup = { key: project.key, rows: [], error: "" };
    void refreshLanguageSetup(project);
  }
}

export async function refreshLanguageSetup(project) {
  clearTimeout(settingsState.languageTimer);
  const request = ++settingsState.languageRequest;
  let data;
  try {
    const result = await api(`/api/code/setup?session_id=${encodeURIComponent(project.id)}`, undefined, "GET");
    data = { key: project.key, rows: result.rows || [], error: "" };
  } catch (error) { data = { key: project.key, rows: [], error: error.message }; }
  if (request !== settingsState.languageRequest || currentCodeProject()?.key !== project.key) return;
  if (JSON.stringify(data) !== JSON.stringify(settingsState.languageSetup)) {
    settingsState.languageSetup = data;
    render();
  }
  if (data.rows.some(row => row.state === "installing" || row.state === "checking")) {
    settingsState.languageTimer = setTimeout(() => { if (currentCodeProject()?.key === project.key) void refreshLanguageSetup(project); }, 1000);
  }
}
export function controlKey(node) {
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
export const perProfileSections = new Set(["agents", "appearance", "notifications", "about"]); // about: item 3c0 merge_summaries_after is under context

// separate d connection is configured at all. It decides what the section SHOWS.
// probePhaseLine turns one discovery attempt into the phase the operator is waiting
// through, in the words: connecting, then listing, then reading. The raw
// verdict stays in the note the result renders; a bar says what is happening NOW.
export function probePhaseLine(data) {
  const address = data?.base_url || "the address";
  const result = String(data?.result || "");
  if (/model list answered/.test(result)) return `listing models at ${address}`;
  if (/wants an API key/.test(result)) return `${address} wants an API key`;
  if (/no model API/.test(result)) return `looking for the model list at ${address}`;
  return `connecting to ${address}`;
}

// from Settings > Chats. The availability rule never removes an entry (2ni (b));
// only this does.
export function navSections() { return sectionLabels; }

export function group(name, content, section = "") {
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
  if (section === "activity") return `<section class="settings-group settings-pattern-page"><header class="settings-pattern-header"><div><h2>${name}</h2></div><div data-activity-picker></div></header>${content}</section>`;
  if (section === "credentials") return `<section class="settings-group settings-pattern-page"><header class="settings-pattern-header"><div><h2>${name}</h2>${line}</div></header>${groupErrors}${content}</section>`;
  if (["permissions","appearance","notifications","devices","storage"].includes(section) || section === "agents" && !settingsState.newAgent && !settingsState.newModel) return `<section class="settings-group settings-pattern-page">${patternHeader(name, line, !pageChanged() || settingsState.settingsSaving || settingsState.pageSaving)}${scoped}${groupErrors}${content}</section>`;
  const actions = "";
  return `<section class="settings-group${section === "about" ? " about-page" : ""}"><header class="settings-section-heading"><h2>${name}</h2>${actions}${section==="agents" && !settingsState.newModel && !settingsState.newAgent ? `<button type="button" data-action="settings-discard" ${pageChanged()?"":"disabled"}>Discard</button>`:""}${section==="agents" && (settingsState.newModel || settingsState.newAgent) ? "" : `<button type="button" data-action="settings-save" ${!pageChanged() || settingsState.settingsSaving || settingsState.pageSaving ? "disabled" : ""}>Save</button>`}</header>${line}${scoped}${groupErrors}${content}</section>`;
}

export async function refreshWorkspaceState() {
	try { settingsState.workspaceState = await api("/api/workspaces", undefined, "GET"); errors.delete("workspace"); }
	catch (error) { settingsState.workspaceState = []; errors.set("workspace", error.message); }
	if (settingsState.open && settingsState.activeSection === "storage") render();
}

export async function refreshPermissionLists() {
  const request = ++settingsState.permissionsRequest;
  const profile = (store.profiles || store.config.profiles)?.active || "";
  if (settingsState.permissionProfile !== profile) {
    settingsState.permissionProfile = profile;
    settingsState.registeredFolders = [];
    settingsState.rememberedApprovals = null;
  }
  const [folders, grants, mode] = await Promise.allSettled([listRegisteredFolders(), api("/api/standing-grants", undefined, "GET"),api("/api/config/permissions", undefined,"GET")]);
  if (request !== settingsState.permissionsRequest || profile !== ((store.profiles || store.config.profiles)?.active || "")) return;
  if(mode.status==="fulfilled")store.containedPermissions=mode.value;
  if (folders.status === "fulfilled") { settingsState.registeredFolders = folders.value; errors.delete("registered_folders"); }
  else { settingsState.registeredFolders = []; errors.set("registered_folders", folders.reason.message); }
  if (grants.status === "fulfilled") { settingsState.rememberedApprovals = grants.value.standing_grants || []; errors.delete("standing_grants"); }
  else errors.set("standing_grants", grants.reason.message);
  if (settingsState.open && settingsState.activeSection === "permissions") render();
}

export function selectSettingsSection(section, agentID = "") {
  settingsState.newModel = null; settingsState.newAgent = null;
  const [path, query] = section.split("?");
  const [requested, tab] = path.split("/");
  const target = requested === "skills" ? "agents" : sectionAliases[requested] || requested;
  if (!sectionLabels.some(([id]) => id === target)) return;
  settingsState.activeSection = target;
  if (target === "agents") {
    const chosen = agentID || new URLSearchParams(query).get("agent");
    chooseSettingsAgent(chosen);
    settingsState.agentTab = requested === "skills" ? "skills" : ["skills", "memory"].includes(tab) ? tab
      : chosen || tab === "overview" || tab === "detail" ? "detail" : "auto";
  }
}

export async function showSettingsDestination(action, id, agentID) {
  const target = sectionAliases[id.split("/")[0]] || id.split("/")[0];
  if (action === "settings-section" && target !== settingsState.activeSection && !await confirmSettingsDeparture()) { render(true); return; }
  cancelConfirmation(false);
  if (action === "agent-tab") settingsState.agentTab = id;
  else {
    const previousAgent = settingsAgentID();
    selectSettingsSection(id, agentID);
    if (previousAgent !== settingsAgentID()) {
      settingsState.skillPreview = null;
      settingsState.skillPreviewPath = "";
      errors.delete("profiles");
      errors.delete("skills");
    }
  }
  if (settingsState.activeSection === "storage") void refreshStorage();
  if (settingsState.activeSection === "permissions") void refreshPermissionLists();
  if (agentMemoryVisible()) void refreshAgentMemory();
  if (settingsState.activeSection === "about") { refreshAbout(); showAgentNetwork(); }
  if (settingsState.activeSection === "devices") { void refreshAccount(renderActiveAccount); void refreshBrokerStatus().then(renderActiveAccount); }
  if (imageSkillsVisible()) void refreshImageReadiness();
  if (imageTimingVisible()) void refreshImageTiming();
  notePage(settingsState.activeSection);
  writeSettingsAddress();
  render(true);
}

export function renderActiveAccount() {
  if (settingsState.open && settingsState.activeSection === "devices") render();
}

export function visibleAgentTab() {
  if (settingsState.agentTab !== "auto") return settingsState.agentTab;
  return store.config.agents?.length === 1 ? "detail" : "roster";
}

export function loadAgentPageData() {
  const ids = (store.config.agents || []).map(agentKey);
  const key = JSON.stringify([(store.profiles || store.config.profiles)?.active || "", ids]);
  if (key === settingsState.agentDataKey || store.replay) return;
  settingsState.agentDataKey = key;
  agentData.clear();
  for (const id of ids) {
    const query = new URLSearchParams({ view: "facts", agent_id: id, session_id: store.sessions[store.active]?.agent_id === id ? store.active : "" });
    void Promise.allSettled([api(`/api/agent-memory/shared?${query}`, undefined, "GET"), api("/api/skills", { action: "owned-list", agent_id: id })]).then(([memory, skills]) => {
      if (settingsState.agentDataKey !== key) return;
      agentData.set(id, { facts: memory.value?.facts || [], notes: memory.value?.notes || [], owned: skills.value?.owned_skills || [] });
      if (settingsState.open && settingsState.activeSection === "agents") render();
    });
  }
}

function loadOwnedSkills() {
  const agentID = settingsAgentID();
  if (!agentID || store.replay || (settingsState.ownedSkillsView?.agentID === agentID && settingsState.ownedSkillsView.config === store.config)) return;
  const request = { agentID, config: store.config, rows: [] };
  settingsState.ownedSkillsView = request;
  api("/api/skills", { action: "owned-list", agent_id: agentID }).then(result => {
    if (settingsState.ownedSkillsView !== request) return;
    request.rows = result.owned_skills || [];
    render();
  }).catch(error => {
    if (settingsState.ownedSkillsView !== request) return;
    errors.set("owned-skills", error.message);
    render();
  });
}

export function writeSettingsAddress() {
  const suffix = settingsState.activeSection === "agents" && ["skills", "memory"].includes(settingsState.agentTab) ? `/${settingsState.agentTab}` : "";
  const agent = settingsState.activeSection === "agents" && visibleAgentTab() !== "roster" && settingsAgentID();
  history.replaceState(null, "", `#settings/${settingsState.activeSection}${suffix}${agent ? `?agent=${encodeURIComponent(agent)}` : ""}`);
}

export function agentMemoryVisible() {
  return settingsState.open && settingsState.activeSection === "agents" && settingsState.agentTab === "memory";
}

export function agentMemorySelection() {
  const session = store.sessions[store.active];
  const agentID = settingsAgentID();
  const sessionID = session?.agent_id === agentID ? session.id : "";
  const profile = (store.profiles || store.config.profiles)?.active || "";
  return { agentID, sessionID, key: JSON.stringify([profile, agentID, sessionID]) };
}

export async function refreshAgentMemory() {
  const request = ++settingsState.memoryRequest;
  const { agentID, sessionID, key } = agentMemorySelection();
  if (!agentID) return;
  if (key !== settingsState.memorySelectionKey) {
    settingsState.memorySelectionKey = key;
    settingsState.memoryFacts = null;
    settingsState.shareableNotes = [];
  }
  const query = new URLSearchParams({ view: "facts", agent_id: agentID, session_id: sessionID });
  try {
    const body = await api(`/api/agent-memory/shared?${query}`, undefined, "GET");
    if (request !== settingsState.memoryRequest || key !== agentMemorySelection().key) return;
    settingsState.memoryFacts = Array.isArray(body.facts) ? body.facts : null;
    settingsState.shareableNotes = body.notes || [];
    errors.delete("profiles");
  } catch (error) {
    if (request !== settingsState.memoryRequest) return;
    errors.set("profiles", error.message);
  }
  if (agentMemoryVisible()) render();
}

export async function refreshOperatorFileState() {
	const dir=store.sessions[store.active]?.workspace||store.config.workspace||"";
	try { settingsState.operatorFileState=await api(`/api/operator-files?dir=${encodeURIComponent(dir)}`,undefined,"GET") }
	catch { settingsState.operatorFileState={attachment_files:0,attachment_bytes:0,instruction_found:[]} }
	if(settingsState.open&&settingsState.activeSection==="storage")render();
}
