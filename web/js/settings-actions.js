// split from settings.js (item 3bh): a pure move
import { api, reduce, store } from "./bus.js";
import { connectionActions, connectionFailureSentence, setImageReadiness, setImageTestLine, setImageTiming, setImageTimeoutDraft, setImageTesting } from "./settings-connections.js";
import { aboutActions } from "./settings-about.js";
import { accountActions, runAccountAction } from "./settings-account.js";
import { agentNetworkActions } from "./agent-network.js";
import { runAgentNetworkAction } from "./settings-agent-network.js";
import { speech } from "./response-actions.js";
import { chatActions } from "./settings-chats.js";
import { generalActions } from "./settings-general.js";
import { effectivePromptActions, openEffectivePrompt } from "./settings-effective-prompt.js";
import { notificationActions } from "./settings-notifications.js";
import { profileActions } from "./settings-profiles.js";
import { skillActions } from "./settings-skills.js";
import { securityActions } from "./settings-security.js";
import { workspaceActions, setChildFolder } from "./settings-workspace.js";
import { agentKey, modelChoice } from "./panel-lifetime.js";
import { editAgent, settingsAgentID } from "./app.js";
import { advancedConnections, agentData, attr, capabilityWrites, checkingWindows, connectionList, contextDrafts, detailTexts, draftKinds, drafts, errors, expanded, leaveSettingsForChat, pendingActions, probeMessages, refreshFonts, render, revealTimers, revealedKeys, settingMenus, settingsPageContext, sheet, shownKeys, syncKokoro, windowErrors } from "./settings.js";
import { html, pendingValue, savePage, stageAction, stageAgentField } from "./settings-save.js";
import { currentCodeProject, refreshLanguageSetup, refreshOperatorFileState, refreshPermissionLists, refreshWorkspaceState, renderActiveAccount, selectSettingsSection, showSettingsDestination, writeSettingsAddress } from "./settings-navigation.js";
import { imageRoutingStamp, imageScopeQuery, imageTimingVisible, refreshImageReadiness, refreshImageTiming } from "./settings-images.js";
import { actionDrafts, applyRecommendedValues, applySetting, current, discardConnectionDrafts, proposedFields } from "./settings-fields.js";
import { checkUpdate, installUpdate, notificationAction, refreshBrokerStatus, refreshMeasurement, refreshStorageUsage, showCredentialInputError, watchBrokerPairing, watchCredentialSignIn } from "./settings-refresh.js";
import { chooseNewServer, listConnectionModels, submitNewModel, suggestModels } from "./settings-new-model.js";
import { clearConnectorEditor, closeSession, duplicateConnection, newSession, removeConnection, resetSession, uniqueID } from "./settings-change.js";
import { settingsState } from "./settings-state.js";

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
  "close-session": "Close",
  "reset-session": "Reset",
};

async function credentialSignIn(verb, id) {
	settingsState.credentialMessage = verb === "sign_in" ? "Finish sign-in in the browser…" : verb === "device_code" ? "Requesting a device code…" : "Signing out…";
	settingsState.credentialAlarm = false;
	render();
	try {
		const result = await api("/api/credentials", { action: verb, name: id }, "POST", credentialSignInProgress(id));
		if (verb === "device_code") {
			settingsState.credentialDevice = { name: id, ...result };
			settingsState.credentialMessage = result.message || "Use the code shown above";
			void watchCredentialSignIn(id);
		} else {
			settingsState.credentialList = result.credentials || [];
			settingsState.credentialDevice = {};
			settingsState.credentialMessage = verb === "sign_out" ? "signed out" : "signed in";
		}
	} catch (error) {
		settingsState.credentialDevice = {};
		settingsState.credentialMessage = error.message;
		settingsState.credentialAlarm = true;
	}
	return render();
}
export async function click(event) {
  const button = event.target.closest("[data-action]");
  if (!button) return;
  settingsState.pressedControl = null;
  if (settingsState.deferredSettingsRender) requestAnimationFrame(() => { if (settingsState.open && settingsState.deferredSettingsRender) render(); });
  const action = button.dataset.action;
  const id = button.dataset.id;
  if (action === "grant-kind-filter") { settingsState.grantKindFilter = id; render(); return; }
  if (action === "kokoro-download") return syncKokoro("POST");
  if (action === "kokoro-cancel" || action === "kokoro-remove") return syncKokoro("DELETE", action === "kokoro-cancel");
  if (action === "confirm-cancel") return void cancelConfirmation();
  if (action === "confirm-proceed" || action === "confirm-remove-anyway") {
    // item 3bz: the agents whose default this model was move to the model he picked, or to none
    settingsState.removeReplacement = action === "confirm-remove-anyway" ? "" : sheet.querySelector(".confirm-popover [data-remove-replacement]")?.value || "";
    return void proceedWithConfirmation();
  }
  if (settingsState.confirmPending) {
    const same = settingsState.confirmPending.action === action && settingsState.confirmPending.id === (id || "");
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
  const defaults = action === "remove-connection" ? (store.config.agents || []).filter(agent => agent.model_assignment?.connection_id === id).map(agent => agent.name) : [];
  settingsState.confirmPending = { action, id: id || "", label, question: defaults.length ? `${question} It is the default model of ${defaults.join(", ")}.` : question, defaults };
  render();
}

// removalQuestion says what will be removed, in the words the control already uses.
function removalQuestion(button) {
  const label = button.dataset.confirm || button.getAttribute("aria-label") || button.title || button.textContent || "";
  return String(label).replace(/^(Confirm|Delete|Remove|Clear|Empty|Revoke|Unpair|Sign out|Disable|Close|Reset)\s*/i, "").trim() || "this";
}

export function cancelConfirmation(redraw = true) {
  if (!settingsState.confirmPending) return;
  settingsState.confirmPending = null;
  if (redraw) render();
}

function proceedWithConfirmation() {
  const pending = settingsState.confirmPending;
  if (!pending) return;
  const selector = `[data-action="${pending.action}"]${pending.id ? `[data-id="${CSS.escape(pending.id)}"]` : ""}`;
  const button = sheet.querySelector(selector);
  settingsState.confirmPending = null;
  sheet.querySelector(".confirm-popover")?.remove();
  if (button) void dispatchAction(null, button, pending.action, pending.id);
}

// The popover: what will be removed, confirm, cancel. Nothing else, no dimmed
// page, no dialog that takes over the view.
export function confirmPopover() {
  if (!settingsState.confirmPending) return "";
  const { question, label, defaults = [], id } = settingsState.confirmPending;
  const others = defaults.length ? connectionList().filter(connection => connection.id !== id) : [];
  const move = others.length ? `<label>Move them to <select class="setting-input" data-remove-replacement aria-label="Move them to">${others.map(connection => `<option value="${attr(connection.id)}">${html(modelChoice(connection).name || connection.id)}</option>`).join("")}</select></label>` : "";
  return `<div class="confirm-popover" role="dialog" aria-modal="false" aria-label="Confirm">
      <p>${html(question)}</p>${move}
      <div class="confirm-actions"><button type="button" data-action="confirm-cancel">Cancel</button>${defaults.length ? `<button type="button" data-action="confirm-remove-anyway">Remove anyway</button>` : ""}<button type="button" class="confirm" data-action="confirm-proceed">${html(defaults.length && others.length ? `${label} and move them` : label)}</button></div>
    </div>`;
}

export function errorPanelMarkup() {
  if (!settingsState.errorPanel) return "";
  const detail = detailTexts.get(settingsState.errorPanel);
  if (!detail) { settingsState.errorPanel = ""; return ""; }
  return `<aside class="settings-error-panel" role="dialog" aria-modal="false" aria-label="Error details"><header><strong>Details</strong><button type="button" data-action="close-error-details" aria-label="Close details">×</button></header><pre>${html(detail)}</pre></aside>`;
}

async function dispatchAction(event, button, action, id) {
	const handler = settingsActions[action];
	if (handler) return handler({ run: (name) => runAction(event, button, name, id) });
}

const settingsActions = {
	...accountActions,
	...agentNetworkActions,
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
export async function runAction(event, button, action, id) {
  if(action==="contained-toggle"){
    const saved=!!store.containedPermissions?.enabled;
    const enabled=!pendingValue("contained-mode",saved);
    stageAction("contained-mode",saved,enabled,async()=>{
      store.containedPermissions=await api("/api/config/permissions",{enabled});
      document.dispatchEvent(new CustomEvent("permissions.changed"));
    });
    render();
    return;
  }
	if (Object.hasOwn(agentNetworkActions, action)) return runAgentNetworkAction(action, button, render);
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
	if (action === "error-details") { settingsState.errorPanel = button.dataset.detailKey || ""; return render(); }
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
      ++settingsState.imageTimingRequest;
      setImageTiming(await api("/api/images/timing" + imageScopeQuery(), learn ? { action: "learn" } : { action: "manual", timeout_ms: Math.round(input.valueAsNumber * 1000) }));
      setImageTimeoutDraft("");
      setImageTestLine("");
    } catch (error) { setImageTestLine(error.message); }
    return render();
  }
	if (action === "image-test") {
    if (settingsState.imageTestController) {
      settingsState.imageTestController.abort();
      return;
    }
    const controller = settingsState.imageTestController = new AbortController();
    const stamp = settingsState.imageTestScope = imageRoutingStamp();
		setImageTesting(true); setImageTestLine("Testing…"); render();
		try {
			const result = await api("/api/images/test" + imageScopeQuery(), {}, "POST", { signal: controller.signal });
			const size = result.bytes < 1024 ? `${result.bytes} B` : `${Math.round(result.bytes / 1024)} KB`;
			if (stamp === imageRoutingStamp()) setImageTestLine(`Made a picture with ${result.where} (${size}, ${(result.ms / 1000).toFixed(1)} s)${result.edit ? "" : " · makes pictures only"}`);
		} catch (error) { if (stamp === imageRoutingStamp()) setImageTestLine(controller.signal.aborted ? "Image test stopped" : error.message); }
    finally { settingsState.imageTestController = null; setImageTesting(false); }
    void refreshImageReadiness();
    void refreshImageTiming();
		return render();
	}
	if (action === "close-error-details") { settingsState.errorPanel = ""; return render(); }
	if (action === "close") return void leaveSettingsForChat();
  if (action === "settings-save") return void savePage();
  if(action==="settings-discard"){
    discardConnectionDrafts([...drafts.keys()]);contextDrafts.clear();pendingActions.clear();settingsState.webhookDraft="";
    settingsState.settingsSaveMessage="";settingsState.settingsSaveAlarm=false;return render();
  }
	if (action === "effective-prompt") return void openEffectivePrompt(button, store.selection.session_id || store.active);
	if (action === "delete-all-chats") {
    settingsState.storageDeleteResult = "";
    errors.delete("chat_root");
		try {
      const result = await api("/api/chats/delete-all", { confirm: true });
      settingsState.storageDeleteResult = result.message || "";
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
      await refreshStorageUsage();
    }
		catch (error) { errors.set("chat_root", error.message); render(); }
		return;
	}
  if (action === "browser-data-clear") {
    try { settingsState.browserDataBytes = (await api("/api/browser-data", {})).bytes; errors.delete("browser-data"); }
    catch (error) { errors.set("browser-data", error.message); }
    render(); return;
  }
  if (action === "agent-add") { settingsState.newAgent = {name:"",default_model:connectionList()[0]?.id || ""}; settingsState.newAgentBaseline=JSON.stringify(settingsState.newAgent); return render(); }
  if (action === "agent-add-cancel") { settingsState.newAgent = null; return render(); }
  if (action === "agent-add-confirm") {
    const form = sheet.querySelector("[data-add-agent]");
    const name = form.querySelector("[name=name]").value.trim();
    if (!name) return;
    try {
      await api("/api/agents", {action:"add", name, default_model:form.querySelector("[name=default_model]").value});
      settingsState.newAgent = null; settingsState.agentDataKey = "";
      reduce({type:"snapshot",data:await api("/api/state",undefined,"GET")});
    } catch(error) { errors.set("profiles",error.message); }
    return render();
  }
  if (action === "agent-table-memory") { settingsState.memoryAgent = settingsState.memoryAgent === id ? "" : id; return render(); }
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
    const note = (agentData.get(button.dataset.agentId)?.notes || settingsState.shareableNotes)[Number(id)];
    if (!note) return;
    try { await api("/api/agent-memory/shared", note); settingsState.agentDataKey = ""; }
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
				if (settingsState.open) render();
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
        const row = settingsState.languageSetup.rows.find(value => value.language === id);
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
		try { const picked=await api("/api/folder-picker",{initial:""}); settingsState.skillPreviewPath=picked.path; const result=await api("/api/skills",{action:"preview-folder",path:picked.path,agent_id:settingsAgentID()}); settingsState.skillPreview=result.preview; }
		catch(error){errors.set("skills",error.message)} return render();
	}
	if (action === "skill-add-cancel") {
		settingsState.skillPreview = null;
		settingsState.skillPreviewPath = "";
		return render();
	}
	if (action === "skill-add-confirm") {
		try { const include=[...sheet.querySelectorAll("[data-skill-preview-id]:checked")].map((item)=>item.dataset.skillPreviewId); await api("/api/skills",{action:"import-many",path:settingsState.skillPreviewPath,include,agent_id:settingsAgentID()}); settingsState.skillPreview=null; settingsState.skillPreviewPath=""; reduce({type:"snapshot",data:await api("/api/state",undefined,"GET")}); }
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
			settingsState.ownedSkillsView = null;
			settingsState.agentDataKey = "";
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
		try { await api("/api/agent-memory/remove", { agent_id: agentID, ...target, confirm: true }); settingsState.agentDataKey = ""; }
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
      if (settingsState.trustedFolderEditor !== null) return;
      settingsState.trustedFolderEditor = action === "trusted-folder-add" ? "" : id;
      errors.delete("shell.trusted_folders");
      render();
      sheet.querySelector("#trusted-folder-path")?.focus();
      return;
    }
    if (action === "trusted-folder-cancel") {
      settingsState.trustedFolderEditor = null;
      actionDrafts.delete("trusted-folder-path");
      errors.delete("shell.trusted_folders");
      return render();
    }
    if (action === "trusted-folder-delete") {
      const index = folders.findIndex((entry) => entry.path === id);
      if (index < 0) return;
      folders.splice(index, 1);
    } else {
      if (settingsState.trustedFolderEditor === null) return;
      const path = sheet.querySelector("#trusted-folder-path")?.value?.trim();
      if (!path) return;
      const entry = { path, added_at: new Date().toISOString(), source: "settings" };
      if (settingsState.trustedFolderEditor === "") folders.push(entry);
      else {
        const index = folders.findIndex((saved) => saved.path === settingsState.trustedFolderEditor);
        if (index < 0) {
          settingsState.trustedFolderEditor = null;
          actionDrafts.delete("trusted-folder-path");
          errors.set("shell.trusted_folders", "The folder was removed");
          return render();
        }
        folders[index] = entry;
      }
    }
    try {
      const config = await api("/api/config", { shell: { trusted_folders: folders } });
      settingsState.trustedFolderEditor = null;
      actionDrafts.delete("trusted-folder-path");
      errors.delete("shell.trusted_folders");
      reduce({ type: "config.changed", data: { config } });
    } catch (error) { errors.set("shell.trusted_folders", error.message); }
    return render();
  }
  if (action === "untrusted-operator-toggle") {
    drafts.set("shell.ask_untrusted_operator", button.getAttribute("aria-checked") !== "true");
    draftKinds.set("shell.ask_untrusted_operator", "boolean");
    return render();
  }

  if(action==="run-first-setup"){location.href="/setup";return}
  if(action==="install-local-model"){ location.href="/setup?from=settings";return }
  if (action === "open-setup") {
    if(settingsState.activeSection!=="models" && settingsState.activeSection!=="agents") selectSettingsSection("models");
    settingsState.newModel={id:uniqueID("new-model"),agent:button.dataset.agentId,serverOnly:button.dataset.serverOnly === "1",revision:0,test:0};
    chooseNewServer(settingsState.newModel,button.dataset.serverId||"");
    writeSettingsAddress();
    sheet.querySelector(".settings-content")?.scrollTo(0,0);
    return;
  }
  if(settingsState.newModel && action==="new-model-address") return chooseNewServer(settingsState.newModel,id,true);
  if(action==="new-model-cancel"){settingsState.newModel=null;return render()}
  if(settingsState.newModel && action==="new-model-detect") { if(await suggestModels(settingsState.newModel,true) && settingsState.newModel.detected?.length) {settingsState.newModel.review=true; render();} return; }
  if(settingsState.newModel && (action==="new-model-test"||action==="new-model-save")) return submitNewModel(settingsState.newModel,action==="new-model-test");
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
      settingsState.kokoroRequested = true;
      render();
      return;
    }
    if (path === "chat.read_aloud_voice") speech.speak("voice-preview", "This is how I will read your answers.", value);
    proposedFields.delete(path);
    drafts.set(path, value);
    draftKinds.set(path, action === "config-toggle" ? "boolean" : "text");
    settingsState.settingsSaveAlarm = false;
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
	// pairing a phone is three presses — Pair, compare, They match — and
	// each one is an action rather than a setting, because none of them is a value.
	if (action === "pocket-switch") {
		const saved = settingsState.brokerStatus.pocket;
		if (!saved?.peer || !["clipboard", "look"].includes(id)) return;
		const key = `pocket:${id}`, enabled = !pendingValue(key, !!saved[id]);
		stageAction(key, !!saved[id], enabled, async () => { settingsState.brokerStatus.pocket = await api("/api/broker", { action: "pocket-switch", peer: saved.peer, part: id, enabled }); });
		render(); return;
	}
	if (action === "broker-pair" || action === "broker-confirm" || action === "broker-revoke" || action === "broker-cancel" || action === "broker-lan-allow") {
		const verb = { "broker-pair": "pair", "broker-confirm": "confirm", "broker-revoke": "revoke", "broker-cancel": "cancel", "broker-lan-allow": "lan-allow" }[action];
		settingsState.brokerMessage = verb === "pair" ? "asking the broker for a pairing code…" : "";
		settingsState.brokerAlarm = false;
		render();
		try {
			await api("/api/broker", { action: verb });
			settingsState.brokerMessage = verb === "pair" ? "scan the square with the phone, then compare the fingerprint"
				: verb === "confirm" ? "paired"
				: verb === "cancel" ? "pairing cancelled"
				: verb === "lan-allow" ? "the phone can connect on the local network"
				: "the pairing is revoked";
		} catch (error) {
			settingsState.brokerMessage = error.message;
			settingsState.brokerAlarm = true;
		}
		await refreshBrokerStatus();
		if (verb === "pair" || verb === "confirm") watchBrokerPairing();
		if (verb === "revoke") { settingsState.phoneAccess = null; settingsState.phoneAccessOpen = false; }
		return render();
	}
  if (action === "phone-access-open") {
    settingsState.phoneAccessOpen = !settingsState.phoneAccessOpen;
    settingsState.phoneAccessError = "";
    if (settingsState.phoneAccessOpen) {
      try { settingsState.phoneAccess = await api("/api/phone-access", undefined, "GET"); }
      catch (error) { settingsState.phoneAccess = null; settingsState.phoneAccessError = error.message; }
    }
    return render();
  }
  if (["phone-grant-setting", "phone-revoke-setting", "phone-grant-folder", "phone-revoke-folder", "phone-add-route", "phone-remove-route"].includes(action)) {
    const write = sheet.querySelector("#phone-access-mode")?.value === "write";
    const body = { action: action.slice(6).replace("-", "_"), id, write };
    settingsState.phoneAccessError = "";
    try {
      if (action === "phone-grant-setting") body.id = sheet.querySelector("#phone-access-setting")?.value || "";
      if (action === "phone-grant-folder" || action === "phone-add-route") {
        const picked = await api("/api/folder-picker", {});
        if (!picked.path) return;
        body.path = picked.path;
      }
      // item 379: a capture route is a name, a folder and the formats the phone may send
      if (action === "phone-add-route") Object.assign(body, { name: sheet.querySelector("#phone-route-name")?.value || "", formats: (sheet.querySelector("#phone-route-formats")?.value || "csv").split(",") });
      settingsState.phoneAccess = await api("/api/phone-access", body);
    } catch (error) { settingsState.phoneAccessError = error.message; }
    return render();
  }
  if (action === "connector-add" || action === "connector-edit") {
    if (settingsState.connectorEditor || settingsState.connectorBusy) return;
    settingsState.connectorEditor = { name: id || "", error: "" };
    render();
    sheet.querySelector(id ? "#connector-url" : "#connector-name")?.focus();
    return;
  }
  if (action === "connector-cancel") {
    if (!settingsState.connectorBusy) clearConnectorEditor();
    return render();
  }
  if (action === "connector-save" || action === "connector-remove") {
    if (settingsState.connectorBusy) return;
    const removal = action === "connector-remove";
    const form = settingsState.connectorEditor;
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
    settingsState.connectorBusy = true;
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
      settingsState.connectorBusy = false;
      if (settingsState.open) render();
    }
    return;
  }
	if (action === "credential-open-add" || action === "credential-cancel-add" || action === "credential-edit") {
		for (const key of actionDrafts.keys()) if (key.startsWith("credential-")) actionDrafts.delete(key);
		advancedConnections.delete("credential");
		settingsState.credentialMessage = "";
		settingsState.credentialAlarm = false;
		settingsState.credentialErrorField = "";
		const entry = action === "credential-edit" ? settingsState.credentialList.find((value) => value.name === id) : null;
		if (action === "credential-edit" && !entry) return;
		settingsState.credentialEditName = entry?.name || "";
		settingsState.credentialKind = action === "credential-cancel-add" ? "" : entry?.kind === "key" ? entry.kind : entry ? "sign-in" : "choose";
		if (entry) {
			settingsState.credentialProvider = entry.kind === "google" ? "google" : "entra";
			const prefix = settingsState.credentialKind === "key" ? "credential" : `credential-${settingsState.credentialProvider}`;
			const origins = entry.origins?.length ? entry.origins.join("\n") : entry.origin || "";
			actionDrafts.set(`${prefix}-name`, entry.name);
			actionDrafts.set(`${prefix}-origin`, origins);
			if (settingsState.credentialKind === "key") actionDrafts.set("credential-scheme", entry.scheme || (entry.header ? "header" : "bearer"));
            if (settingsState.credentialKind === "key" && entry.header) actionDrafts.set("credential-header", entry.header);
		}
		return render();
	}
	if (action === "credential-add") {
		const field = (id) => sheet.querySelector(id)?.value || "";
		const secret = field("#credential-secret");
		settingsState.credentialMessage = "";
		settingsState.credentialAlarm = false;
		try {
			settingsState.credentialList = (await api("/api/credentials", {
				action: "save_key", previous: settingsState.credentialEditName, scheme: field("#credential-scheme"), password: field("#credential-password"), name: field("#credential-name").trim(), origins: field("#credential-origin").trim().split(/\s+/).filter(Boolean),
				header: field("#credential-header").trim(), secret,
			})).credentials || [];
			for (const id of ["#credential-name", "#credential-origin", "#credential-header", "#credential-secret", "#credential-password", "#credential-scheme"]) {
				const input = sheet.querySelector(id);
				if (input) input.value = "";
				actionDrafts.delete(id.slice(1));
			}
			settingsState.credentialMessage = "stored";
			settingsState.credentialKind = "";
			settingsState.credentialEditName = "";
			settingsState.credentialErrorField = "";
		} catch (error) {
			showCredentialInputError(error);
		}
		return render();
	}
	if (action === "credential-entra-add") {
		const field = (selector) => sheet.querySelector(selector)?.value?.trim() || "";
		settingsState.credentialMessage = "";
		settingsState.credentialAlarm = false;
		try {
			const origin = field("#credential-entra-origin"), name = field("#credential-entra-name");
			const microsoft = /^https:\/\/(graph\.microsoft\.com|management\.azure\.com|outlook\.office365\.com)(:443)?\/?$/i.test(origin);
			settingsState.credentialList = (await api("/api/credentials", {
				action: microsoft ? "sign_in" : "add_entra", name, origin,
				tenant: field("#credential-tenant"), client_id: field("#credential-client-id"), scopes: field("#credential-scopes"),
			}, "POST", credentialSignInProgress(name))).credentials || [];
			for (const selector of ["#credential-entra-name", "#credential-entra-origin", "#credential-tenant", "#credential-client-id", "#credential-scopes"]) {
				const input = sheet.querySelector(selector);
				if (input) input.value = "";
				actionDrafts.delete(selector.slice(1));
			}
			settingsState.credentialDevice = {};
			settingsState.credentialMessage = microsoft ? "Signed in" : "Entra credential added — sign in when ready";
			settingsState.credentialKind = "";
			settingsState.credentialEditName = "";
			settingsState.credentialErrorField = "";
		} catch (error) {
			showCredentialInputError(error);
		}
		return render();
	}
	if (action === "credential-google-add") {
		const field = (selector) => sheet.querySelector(selector)?.value?.trim() || "";
		const name = field("#credential-google-name"), services = {};
		for (const service of ["gmail", "calendar", "drive"]) if (field(`#credential-google-${service}`)) services[service] = field(`#credential-google-${service}`);
		settingsState.credentialMessage = ""; settingsState.credentialAlarm = false;
		try {
			settingsState.credentialList = (await api("/api/credentials", {
				action: "add_google", name, services,
				client_id: field("#credential-google-client-id"), client_secret: field("#credential-google-client-secret"), scopes: field("#credential-google-scopes"),
			})).credentials || [];
			for (const selector of ["#credential-google-name", "#credential-google-client-id", "#credential-google-client-secret", "#credential-google-scopes", "#credential-google-gmail", "#credential-google-calendar", "#credential-google-drive"]) {
				const input = sheet.querySelector(selector); if (input) input.value = ""; actionDrafts.delete(selector.slice(1));
			}
			settingsState.credentialKind = "";
			settingsState.credentialEditName = "";
			settingsState.credentialErrorField = "";
		} catch (error) { showCredentialInputError(error); return render(); }
		return credentialSignIn("sign_in", name);
	}
	if (action === "credential-sign-in" || action === "credential-device-code" || action === "credential-sign-out") {
		const verb = { "credential-sign-in": "sign_in", "credential-device-code": "device_code", "credential-sign-out": "sign_out" }[action];
		return credentialSignIn(verb, id);
	}
	if (action === "credential-remove") {
		try {
			settingsState.credentialList = (await api("/api/credentials", { action: "remove", name: id })).credentials || [];
			settingsState.credentialMessage = "removed";
			settingsState.credentialAlarm = false;
		} catch (error) {
			settingsState.credentialMessage = error.message;
			settingsState.credentialAlarm = true;
		}
		return render();
	}
	if (action === "save-notification") return notificationAction("save");
	if (action === "change-notification") {
		settingsState.notificationEditing = !settingsState.notificationEditing;
		render();
		if (settingsState.notificationEditing) sheet.querySelector("#discord-webhook-url")?.focus();
		return;
	}
	if (action === "test-notification") return notificationAction("test", id);
	if (action === "clear-notification") return notificationAction("clear");
	if (action === "install-update") return installUpdate();
	if (action === "check-update") return checkUpdate();
	if (action === "sign-in-start") {
		const enabled = !pendingValue("sign-in-start", !!settingsState.signInStart.enabled);
		stageAction("sign-in-start", !!settingsState.signInStart.enabled, enabled, async () => { settingsState.signInStart = { loaded: true, busy: false, error: "", ...await api("/api/sign-in-start", { enabled }) }; });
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
			settingsState.settingsSaveMessage = `Export failed: ${error.message}`;
			settingsState.settingsSaveAlarm = true;
			render();
		}
		return;
	}

  if (action === "copy") {
    if (button.dataset.value) await navigator.clipboard?.writeText(button.dataset.value);
  }
}

function credentialSignInProgress(name) {
  return { onProgress: (progress) => {
    settingsState.credentialDevice = { name, ...progress };
    settingsState.credentialMessage = progress.callback_port ? `Open sign-in. If connected over SSH, forward localhost port ${progress.callback_port} to the same port on the host.` : "Open sign-in in your browser.";
    settingsState.credentialAlarm = false;
    render();
  } };
}
