// split from settings.js (item 3bh): a pure move
import { api, reduce, store } from "./bus.js";
import { agentKey } from "./panel-lifetime.js";
import { requestConfirmation } from "./card.js";
import { connectionList, contextDrafts, draftKinds, drafts, errors, fieldBaselines, pendingActions, render, sectionLabels, sheet } from "./settings.js";
import { draftValue, saveSettings } from "./settings-change.js";
import { runAction } from "./settings-actions.js";
import { submitNewModel } from "./settings-new-model.js";
import { notificationAction } from "./settings-refresh.js";
import { discardConnectionDrafts } from "./settings-fields.js";
import { settingsState } from "./settings-state.js";

export function refreshSaveStatus() {
  const status = sheet.querySelector("[data-save-status]");
  if (status) {
    status.textContent = settingsState.settingsSaveMessage;
    status.classList.toggle("alarm", settingsState.settingsSaveAlarm);
  }
  const save = sheet.querySelector('[data-action="settings-save"]');
  if (save) save.disabled = settingsState.pageSaving || settingsState.settingsSaving || !pageChanged();
  const discard = sheet.querySelector("[data-action=settings-discard]");
  if(discard) discard.disabled = settingsState.pageSaving || settingsState.settingsSaving || !pageChanged();
  const changed = new Set(dirtyPaths());
  const count = sheet.querySelector("[data-settings-change-count]");
  if (count) { const total = changed.size + pendingActions.size; count.textContent = total ? `${total} ${total === 1 ? "change" : "changes"}` : ""; }
  for (const input of sheet.querySelectorAll(".agent-settings-card input:not([type=password]),.agent-settings-card textarea,.agent-settings-card select,.model-detail input:not([type=password]),.model-detail select")) {
    if(input.dataset.kind!=="secret") input.title=input.value;
  }
  for (const cell of sheet.querySelectorAll(".agent-settings-card .setting-row,.model-detail .setting-row,.model-sampling-row")) {
    const fields = [...cell.querySelectorAll("[data-path],[data-agent-field]")];
    const skills=cell.querySelector("[data-agent-skills]");
    cell.classList.toggle("changed",fields.some(field=>changed.has(field.dataset.path) || pendingActions.has(`${field.dataset.agentId}:agent:${field.dataset.agentField}`)) || !!skills && [...pendingActions.keys()].some(key=>key.startsWith(`${skills.dataset.agentSkills}:skill:`) || key.startsWith(`${skills.dataset.agentSkills}:capture-pause:`)));
  }
}

export function layOutSettings() {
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
    if (container.matches(".settings-field-grid, .connection-editor, .server-card, .agent-capabilities, .settings-pattern-card")) continue;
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
export function pendingValue(key, saved) { return pendingActions.get(key)?.value ?? saved; }
export function stageAction(key, saved, value, run) {
  if (JSON.stringify(saved) === JSON.stringify(value)) pendingActions.delete(key);
  else pendingActions.set(key, { value, run });
  refreshSaveStatus();
}
export function stageAgentField(id, field, value) {
  const agent = (store.config.agents || []).find(item => agentKey(item) === id);
  if (!agent) return;
  const saved = field === "tools" ? agent.toolset || [] : field === "models" ? agent.models || [] : field === "default_model" ? agent.model_assignment?.connection_id || "" : agent[field] ?? (typeof value === "boolean" ? false : "");
  const run = () => field === "b" ? api(`/api/agents/${encodeURIComponent(id)}/connection`, { action: "set", role: "b", connection_id: value }) : api("/api/agents", { action: "update", id, [field]: value });
  stageAction(`${id}:agent:${field}`, saved, value, run);
}
export function pageChanged() { return !!(dirtyPaths().length || pendingActions.size || settingsState.webhookDraft || settingsState.newAgent && JSON.stringify(settingsState.newAgent)!==settingsState.newAgentBaseline || settingsState.newModel?.model || settingsState.newModel?.base_url && !settingsState.newModel.source); }
export async function savePage() {
  if (settingsState.pageSaving) return false;
  settingsState.pageSaving = true;
  refreshSaveStatus();
  try { return await savePageChanges(); }
  finally { settingsState.pageSaving = false; refreshSaveStatus(); }
}
async function savePageChanges() {
  if (settingsState.newAgent && JSON.stringify(settingsState.newAgent)!==settingsState.newAgentBaseline) {
    const confirm=sheet.querySelector("[data-action=agent-add-confirm]");
    if(confirm) await runAction(null,confirm,"agent-add-confirm","");
    if(settingsState.newAgent) return false;
  }
  if (settingsState.newModel && (settingsState.newModel.model || settingsState.newModel.base_url && !settingsState.newModel.source)) {
    await submitNewModel(settingsState.newModel, false);
    if (settingsState.newModel) return false;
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
    catch (error) { errors.set(key, error.message); settingsState.settingsSaveMessage = error.message; settingsState.settingsSaveAlarm = true; render(); return false; }
  }
  if (settingsState.webhookDraft) {
    await notificationAction("save", "", settingsState.webhookDraft);
    if (settingsState.notificationAlarm) { refreshSaveStatus(); return false; }
    settingsState.webhookDraft = "";
  }
  discardConnectionDrafts([...drafts.keys()]);
  contextDrafts.clear();
  {
    try { reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") }); }
    catch (error) {
      for (const [path, value, kind] of submitted) { drafts.set(path, value); draftKinds.set(path, kind); errors.set(path, error.message); }
      settingsState.settingsSaveMessage = `Could not refresh saved settings: ${error.message}`; settingsState.settingsSaveAlarm = true; render(); return false;
    }
  }
  settingsState.settingsSaveMessage = "Saved";
  settingsState.settingsSaveAlarm = false;
  if (settingsState.open) render();
  return true;
}
export async function confirmSettingsDeparture() {
  if (!pageChanged()) { discardConnectionDrafts([...drafts.keys()]); return true; }
  const label = sectionLabels.find(([id]) => id === settingsState.activeSection)?.[1] || "Settings";
  const save = await requestConfirmation("Leave with unsaved changes?", { detail: `Your changes on ${label} won't be saved.`, confirmLabel: "Save", cancelLabel: "Leave without saving", dismissResult: null });
  if (save === null) return false;
  if (save) return savePage();
  discardConnectionDrafts([...drafts.keys()]); contextDrafts.clear(); pendingActions.clear(); settingsState.webhookDraft = "";
  settingsState.newModel = null; settingsState.newAgent = null;
  return true;
}

export function html(value) {
  return String(value ?? "").replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch]);
}
