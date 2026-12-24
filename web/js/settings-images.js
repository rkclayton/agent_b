// split from settings.js (item 3bh): a pure move
import { api, store } from "./bus.js";
import { setImageReadiness, setImageTestLine, setImageTiming } from "./settings-connections.js";
import { settingsAgentID } from "./app.js";
import { connectionList, render } from "./settings.js";
import { settingsState } from "./settings-state.js";

// item 3bp: Settings shows the window, reply room and tool tokens of the active chat; a budget
// patch from another chat, or one that changes none of them, does not rebuild the sheet
let shownBudget = "";
export function budgetShownChanged(sessionID) {
  if (sessionID !== store.active) return false;
  const budget = store.sessions[sessionID]?.budget || {};
  const view = [budget.ceiling, budget.reserve, budget.n_ctx, budget.categories?.tools].join();
  if (view === shownBudget) return false;
  shownBudget = view;
  return true;
}

let aboutRefresh;
export function refreshAbout() {
  if (aboutRefresh) return;
  aboutRefresh = api("/api/state?about=1", undefined, "GET").then(({ signature, update }) => {
    if (signature) store.signature = signature;
    if (update) store.update = update;
    if (settingsState.open && settingsState.activeSection === "about") render();
  }).catch(() => {}).finally(() => { aboutRefresh = null; });
}

export function imageSkillsVisible() {
  return settingsState.open && settingsState.activeSection === "agents";
}

export function imageTimingVisible() {
  return imageSkillsVisible();
}

export function imageScopeQuery() {
  const query = new URLSearchParams();
  const agent = settingsAgentID();
  if (agent) query.set("agent", agent);
  if (store.selection?.session_id) query.set("session", store.selection.session_id);
  return query.size ? "?" + query : "";
}

export function imageRoutingStamp() {
  const { provider, connection, model, comfyui } = store.config?.images || {};
  const chat = store.sessions[store.selection?.session_id];
  const configured = connectionList().map(item => [item.id, item.base_url, item.model]);
  return JSON.stringify([imageScopeQuery(), chat?.connection_id, provider, connection, model, comfyui, configured]);
}

export async function refreshImageReadiness() {
  if (store.replay) return;
  const request = ++settingsState.imageReadinessRequest;
  let readiness = null;
  try { readiness = await api("/api/images/readiness" + imageScopeQuery(), undefined, "GET"); } catch {}
  if (request !== settingsState.imageReadinessRequest) return;
  if (settingsState.imageTestScope && settingsState.imageTestScope !== imageRoutingStamp()) {
    setImageTestLine("");
    settingsState.imageTestScope = "";
  }
  if (setImageReadiness(readiness) && imageSkillsVisible()) render();
}

export async function refreshImageTiming() {
  if (store.replay) return;
  const request = ++settingsState.imageTimingRequest;
  let timing = null;
  try { timing = await api("/api/images/timing" + imageScopeQuery(), undefined, "GET"); } catch {}
  if (request !== settingsState.imageTimingRequest) return;
  if (setImageTiming(timing) && imageTimingVisible()) render();
}

// "learn", or the seconds typed
export async function saveImageTimeout(value) {
  const seconds = Number(value);
  if (value !== "learn" && !(seconds >= 0.001 && seconds <= 86400)) throw new Error("Enter 0.001 to 86400 seconds");
  ++settingsState.imageTimingRequest;
  setImageTiming(await api("/api/images/timing" + imageScopeQuery(), value === "learn" ? { action: "learn" } : { action: "manual", timeout_ms: Math.round(seconds * 1000) }));
}
