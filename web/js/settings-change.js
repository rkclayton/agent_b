// split from settings.js (item 3bh): a pure move
import { api, reduce, setActive, store } from "./bus.js";
import { speech } from "./response-actions.js";
import { advancedConnections, connectionList, draftKinds, drafts, errors, expanded, probeMessages, render, serverDraftPaths, sheet, typedModels, windowErrors } from "./settings.js";
import { actionDrafts, discardConnectionDrafts, fillFromPickedModel, proposedFields, switchContextDraft } from "./settings-fields.js";
import { refreshSaveStatus } from "./settings-save.js";
import { showSettingsDestination } from "./settings-navigation.js";
import { refreshStorageUsage } from "./settings-refresh.js";
import { listConnectionModels } from "./settings-new-model.js";
import { settingsState } from "./settings-state.js";

export async function blur(event) {
  const input = event.target;
  if (settingsState.protectedSelect === input) {
    settingsState.protectedSelect = null;
    if (settingsState.deferredSettingsRender) requestAnimationFrame(() => { if (settingsState.open && settingsState.deferredSettingsRender) render(); });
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

export async function change(event) {
  if (event.target.id === "settings-section-picker") {
    showSettingsDestination("settings-section", event.target.value);
    sheet.querySelector("#settings-section-picker")?.focus({ preventScroll: true });
    return;
  }
  if (settingsState.protectedSelect === event.target) settingsState.protectedSelect = null;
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
    settingsState.credentialErrorField = "";
    settingsState.credentialAlarm = false;
    settingsState.credentialMessage = "";
    settingsState.credentialKind = event.target.value;
    return render();
  }
  if (event.target.matches("#credential-provider")) {
    settingsState.credentialErrorField = "";
    settingsState.credentialAlarm = false;
    settingsState.credentialMessage = "";
    settingsState.credentialProvider = event.target.value === "google" ? "google" : "entra";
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
      drafts.delete(path); draftKinds.delete(path); settingsState.kokoroRequested = true; render(); return;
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

export function draftValue(raw, kind = "text") {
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

export async function selectedSampling(id,base_url,api_key,model) {
  try {
    const reply=await api(`/api/connections/${encodeURIComponent(id)}/models`,{base_url,api_key,check_window:true,selected_model:model});
    return reply.model_defaults?.[model]?.sampling;
  } catch { return undefined; }
}

export function mergeSampling(published,values) {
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

export async function saveSettings(pathPrefix, keepDrafts = false) {
  if (settingsState.settingsSaving) {
		await settingsState.settingsSaveDone;
		return saveSettings(pathPrefix, keepDrafts);
	}
  const entries = [...drafts.entries()].filter(([path]) =>
    Array.isArray(pathPrefix) ? pathPrefix.includes(path) : path.startsWith(pathPrefix));
  if (!entries.length) return true;
  const changedPaths = entries.map(([path]) => path);
  const configBeforeSave = store.config;
  settingsState.settingsSaving = true;
  let finishSave;
  settingsState.settingsSaveDone = new Promise((resolve) => { finishSave = resolve; });
  settingsState.settingsSaveMessage = "Saving changes…";
  settingsState.settingsSaveAlarm = false;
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
    settingsState.settingsSaveMessage = "Saved";
    if (changedPaths.includes("operator_files.log_retention_days") && settingsState.open && settingsState.activeSection === "storage") void refreshStorageUsage();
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
    settingsState.settingsSaveMessage = error.message === "no answer" ? "Save failed · no answer" : "Save failed";
    settingsState.settingsSaveAlarm = true;
    return false;
  } finally {
    settingsState.settingsSaving = false;
		finishSave();
    if (settingsState.open) render();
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

export function clearConnectorEditor() {
  settingsState.connectorEditor = null;
  for (const key of actionDrafts.keys()) {
    if (key.startsWith("connector-")) actionDrafts.delete(key);
  }
}

export async function duplicateConnection(id) {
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

export function uniqueID(base) {
  let id = base;
  let suffix = 2;
  while (connectionList().some((connection) => connection.id === id)) id = `${base}-${suffix++}`;
  return id;
}
export async function removeConnection(id) {
  const replacement = settingsState.removeReplacement;
  settingsState.removeReplacement = "";
  try {
    await api(`/api/connections/${encodeURIComponent(id)}${replacement ? `?replacement=${encodeURIComponent(replacement)}` : ""}`, undefined, "DELETE");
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

export async function newSession() {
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

export async function closeSession(id) {
  const item = store.sessions[id];
  try {
    await api(`/api/sessions/${encodeURIComponent(id)}${item?.run.status === "idle" ? "" : "?force=1"}`, undefined, "DELETE");
  } catch (error) {
    errors.set(`session.${id}`, error.message);
    render();
  }
}

export async function resetSession(id) {
  try {
    await api(`/api/sessions/${encodeURIComponent(id)}/reset${store.sessions[id]?.run.status === "idle" ? "" : "?force=1"}`, {});
  } catch (error) {
    errors.set(`session.${id}`, error.message);
    render();
  }
}
