import { updateLANAdvice } from "./lan-advice.js";
import { api, reduce, setActive, store, subscribe } from "./bus.js";
import { renderRail } from "./rail.js";
import { renderFlow } from "./flow.js";
import { renderRack } from "./rack.js";
import { renderState } from "./state.js";
import { renderTimeline } from "./timeline.js";
import { createMessageDropController } from "./message-drop.js";
import { createApprovalCard } from "./approval.js";
import { activitySummary, agentKey, assignedConnection, compactionFigures, learningView, modelChoice, topAgents } from "./panel-lifetime.js";
import { renderStopState } from "./stop-state.js";
import { navigationSurfaceReady } from "./navigation-telemetry.js";
import { liveActivityText } from "./chat-activity.js";
import { registerMenu } from "./menu-behavior.js";
import { requestConfirmation, requestText, openCard } from "./card.js";

const requestedSession = new URLSearchParams(location.search).get("session");
let initialSession = requestedSession;
let selectedAgent = "";
let settingsAgent = "";
let activity = null;
let usage = null, drawnUsage = null; // item 34q: the most-used agents, from the counters that exist
let ledgerRequest = 0;
let ledgerAgent = "";
let ledgerAsked = false;
let activityConfirmation = "";
let activityClearing = false;
let activityError = "";
const agentErrors = new Map();
const instructionDrafts = new Map();
let modelPickerAgent = "";
let agentMenuControl = null;
let drawnAgent;
let renderFrame = 0;
let mounted = false;
const liveContent = document.getElementById("panel-live-content");
const liveEmpty = document.getElementById("panel-live-empty");
const liveIdle = document.getElementById("panel-live-idle");
const dropLastMessage = document.getElementById("drop-last-message");
const activityProfile = document.getElementById("activity-profile");
const activityFeedback = document.getElementById("activity-feedback");
const clearButton = document.getElementById("clear-stats");
const confirmClearButton = document.getElementById("activity-clear-confirm");
const cancelClearButton = document.getElementById("activity-clear-cancel");
const clearQuestion = document.getElementById("activity-clear-question");
const roleTable = document.getElementById("panel-roles");
const feedback = document.getElementById("panel-feedback");
const panelStop = document.getElementById("panel-stop");
const panelLiveCompactions = document.getElementById("panel-live-compactions");
const panelRunResult = document.getElementById("panel-run-result");
const panelRunStop = document.getElementById("panel-run-stop");
const panelRunLabel = document.getElementById("panel-run-label");

const dropControl = createMessageDropController(dropLastMessage, {
  session: () => store.sessions[store.active], interactive: () => !store.replay && !store.sessions[store.active]?.read_only_history,
  confirmDrop: (message) => requestConfirmation(message, { confirmLabel: "Drop", danger: true }),
  drop: (id) => api(`/api/sessions/${encodeURIComponent(id)}/messages/drop-last`, {}), reportError: showError,
});

export function settingsAgentID() {
  const agents = store.config.agents || [];
  return agents.some((agent) => agentKey(agent) === settingsAgent) ? settingsAgent :
    agents.some((agent) => agentKey(agent) === selectedAgent) ? selectedAgent : agentKey(agents[0]);
}

export function chooseSettingsAgent(id) {
  if (!id) return;
  if (id !== settingsAgent) agentErrors.clear();
  settingsAgent = id;
  if (roleTable.closest("#settings-page")) selectedAgent = settingsAgentID();
}
activityProfile.addEventListener("change", () => {
  selectedAgent = activityProfile.value;
  activityConfirmation = "";
  agentErrors.clear();
  void refreshLedger();
});
// b's row and the strip's switcher write the same setting, so
// the table delegates rather than binding a listener per render.
roleTable.addEventListener("change", (event) => {
  if (event.target instanceof HTMLSelectElement && event.target.dataset.role) void changeAgentConnection(event.target.value, event.target.dataset.role);
});
roleTable.addEventListener("input", (event) => {
  if (event.target.dataset?.field !== "prompt") return;
  instructionDrafts.set(selectedAgent, event.target.value);
  const saved = (store.config.agents || []).find((agent) => agentKey(agent) === selectedAgent)?.prompt || "";
  const feedback = roleTable.querySelector(".agent-prompt-state");
  if (feedback) feedback.textContent = event.target.value === saved ? "" : "Unsaved changes";
});
roleTable.addEventListener("keydown", (event) => {
  if (event.target.dataset?.field !== "prompt" || !event.ctrlKey || event.key.toLowerCase() !== "s") return;
  event.preventDefault(); event.stopPropagation();
  void editAgent("prompt");
});
roleTable.parentElement.addEventListener("click", (event) => {
  const action = event.target instanceof HTMLElement ? event.target.dataset.action : "";
  if (action) void editAgent(action, event.target.dataset.value || "");
});
document.getElementById("panel-agent-memory").addEventListener("click", (event) => {
  if (event.target.closest('[data-action="private"]')) void editAgent("private");
});
clearButton.addEventListener("click", () => { activityConfirmation = selectedAgent; renderLifetime(); confirmClearButton.focus(); });
cancelClearButton.addEventListener("click", () => { activityConfirmation = ""; renderLifetime(); clearButton.focus(); });
confirmClearButton.addEventListener("click", () => void clearStats());
document.getElementById("flush-memory").addEventListener("click", () => void flushMemory());
panelStop.addEventListener("click", () => { const id=store.selection.session_id; if(id&&!store.replay) void api("/api/stop",{session_id:id}); });
panelRunLabel.addEventListener("click", (event) => {
  const button = event.target.closest("button[data-label]");
  const id = store.selection.session_id;
  const runID = store.sessions[id]?.run?.last_run_id;
  if (button && id && runID && !store.replay) void api(`/api/sessions/${encodeURIComponent(id)}/result-label`, { label: button.dataset.label, run_id: runID }).catch((error) => showError(error.message));
});

subscribe((_state, event) => {
  if (event.type === "lan.changed" || (event.type === "snapshot" && event.data?.lan_advice)) {
    void updateLANAdvice(document, api, event.type === "snapshot" || event.data?.available).catch((error) => console.error("Local network advice", error.message));
  }
  if (event.type === "snapshot" && initialSession && store.sessions[initialSession]) {
    const id = initialSession; initialSession = ""; setActive(id);
    // on a direct load this is the first snapshot; the ledger is asked
    // for here too, or lifetime and the tool counts stay empty until a redraw.
    if (mounted) { selectedAgent = store.sessions[id]?.agent_id || agentKey(store.config.agents?.[0]); void refreshLedger(false); }
    return;
  }
  if (!selectedAgent || (["selection.changed", "active.changed"].includes(event.type) && !roleTable.closest("#settings-page"))) selectedAgent = store.sessions[store.active]?.agent_id || agentKey(store.config.agents?.[0]);
  if (event.type === "projection.patch" && (event.data?.operations || []).some((operation) => operation.path === "/run/partial" || /^\/chat\/[^/]+\/(reasoning|text)$/.test(operation.path))) {
    if (!liveContent.hidden) scheduleFlowRender();
    return;
  }
  if (mounted && (["snapshot", "config.changed"].includes(event.type) || (event.type === "projection.patch" && patchEndedRun(event.data)))) void refreshLedger(false);
  scheduleRender();
});

function scheduleRender() {
  if (!mounted) return;
  if (!renderFrame) renderFrame = requestAnimationFrame(renderPanels);
}
let flowFrame = 0;
function scheduleFlowRender() {
  if (!mounted) return;
  if (flowFrame) return;
  flowFrame = requestAnimationFrame(() => { flowFrame = 0; renderFlow(); });
}
setInterval(() => {
  if (!mounted) return;
  const session = store.sessions[store.active];
  if (!liveContent.hidden && session?.run?.status === "running" && session.activity?.stage === "call_model") scheduleFlowRender();
}, 1000);

async function refreshLedger(render = true) {
  const sequence = ++ledgerRequest;
  const askedFor = selectedAgent;
  if (ledgerAgent !== askedFor || store.replay) {
    ledgerAgent = askedFor;
    activity = null;
    learningLedger = null;
    activityError = "";
    ledgerAsked = false;
  }
  if (!askedFor || store.replay) { ledgerAsked = store.loaded; if (render) scheduleRender(); return; }
  if (render) scheduleRender();
  try {
    const ledger = await api(`/api/stats/${encodeURIComponent(askedFor)}`, undefined, "GET");
    if (sequence !== ledgerRequest || askedFor !== selectedAgent) return;
    activity = activitySummary(ledger.agent, store.tools);
    learningLedger = ledger;
    activityError = "";
    ledgerAsked = true;
    void refreshUsage();
  } catch (error) {
    if (sequence !== ledgerRequest || askedFor !== selectedAgent) return;
    activityError = error.message;
  }
  scheduleRender();
}

function renderPanels() {
  renderFrame = 0;
  if (!mounted) return;
  const agents = store.config.agents || [];
  if (roleTable.closest("#settings-page")) selectedAgent = settingsAgentID();
  if (!agents.some((agent) => agentKey(agent) === selectedAgent)) selectedAgent = agentKey(agents[0]);
  for (const id of instructionDrafts.keys()) if (!agents.some(agent => agentKey(agent) === id)) instructionDrafts.delete(id);
  activityProfile.replaceChildren(...agents.map((agent) => option(agentKey(agent), agent.name, agentKey(agent) === selectedAgent)));
  const agent = agents.find((candidate) => agentKey(candidate) === selectedAgent);
  renderAgentConnection(agent);
  renderLifetime();
  const session = store.sessions[store.active];
  const hasSelectedChat = !!session && session.agent_id === selectedAgent;
  // the page shows a live run's apparatus only while one is live.
  // Idle, it is one line -- what ended, when, and what it cost -- and the
  // apparatus is folded away rather than removed. The operator can open it, and
  // a run starting opens it for them.
  const live = isLiveRun(session);
  if (live) liveOpenedByOperator = false;
  const showApparatus = hasSelectedChat && (live || liveOpenedByOperator);
  liveContent.hidden = !showApparatus;
  liveIdle.hidden = !hasSelectedChat || showApparatus;
  if (!liveIdle.hidden) liveIdle.replaceChildren(...idleSummary(session));
  liveEmpty.hidden = hasSelectedChat || !store.loaded;
  renderStopState(panelStop, hasSelectedChat ? session : null, store.replay);
  panelLiveCompactions.textContent = hasSelectedChat ? compactionFigures(session) : "";
  panelLiveCompactions.hidden = !hasSelectedChat;
  document.getElementById("panel-live-state").textContent = !store.loaded ? "" : !hasSelectedChat ? "no open chat" : session.pending_approval ? "waiting for you" : liveActivityText(session) || session.run?.status || "idle";
  renderRunResult(hasSelectedChat ? session : null);
  if (hasSelectedChat && showApparatus) {
    renderRail(); renderFlow(); renderRack(); renderState(); renderTimeline(); placeDropLastMessage(); dropControl.render(); renderPendingApproval(session);
  }
  navigationSurfaceReady("panels", store);
}

// "live" is a run that is doing something, not a chat that exists.
function isLiveRun(session) {
  return ["running", "queued", "stopping"].includes(session?.run?.status || "");
}

// Opened by hand, and only until the next run starts.
let liveOpenedByOperator = false;

// The one line: what ended, when, and what it cost. Every figure here is already
// on the page while a run is live; nothing new is computed for it.
function idleSummary(session) {
  const run = session?.run;
  const when = run?.ended_at ? new Date(run.ended_at).toLocaleTimeString() : "";
  const used = session?.context?.used_tokens;
  const window = session?.context?.window_tokens;
  const parts = ["idle"];
  if (when) parts.push(`last run ended ${when}`);
  if (Number.isFinite(used) && Number.isFinite(window) && window > 0) parts.push(`${used.toLocaleString()} / ${window.toLocaleString()}`);
  const text = node("span", "panel-live-idle-text");
  text.textContent = parts.join(" · ");
  const open = node("button", "panel-live-open");
  open.type = "button";
  open.textContent = "Show the run detail";
  open.addEventListener("click", () => { liveOpenedByOperator = true; scheduleRender(); });
  return [text, open];
}

function renderRunResult(session) {
  const run = session?.run;
  const ended = !!run?.last_stop_reason && !["running", "queued", "stopping"].includes(run.status);
  panelRunResult.hidden = !ended;
  if (!ended) { panelRunStop.textContent = ""; panelRunLabel.replaceChildren(); return; }
  panelRunStop.textContent = `Ended: ${run.last_stop_reason}${run.last_stop_detail ? ` — ${run.last_stop_detail}` : ""}`;
  if (session.read_only_history) { panelRunLabel.replaceChildren(); return; }
  panelRunLabel.replaceChildren(...["productive", "stuck", "mixed"].map((label) => {
    const button = node("button", run.result_label === label ? "selected" : "");
    button.type = "button"; button.dataset.label = label; button.textContent = label; button.disabled = store.replay;
    return button;
  }));
}

export function mountPanels() {
  mounted = true;
  void refreshLedger(false);
  scheduleRender();
}

export function unmountPanels() {
  mounted = false;
  if (renderFrame) cancelAnimationFrame(renderFrame);
  if (flowFrame) cancelAnimationFrame(flowFrame);
  renderFrame = 0;
  flowFrame = 0;
}

function renderAgentConnection(agent) {
  // The live projection can briefly lag config after a connection is saved. The
  // picker must still offer every configured connection so the operator can
  // move a role away from one that is about to be removed.
  const connections = store.config.connections?.length ? store.config.connections : store.connections || [];
  const state = [agent, connections, selectedAgent, store.replay, modelPickerAgent, store.agent_connection_changes?.[selectedAgent], ...agentErrors.values()];
  if (drawnAgent?.length === state.length && drawnAgent.every((value, index) => value === state[index])) return;
  drawnAgent = state;
  const actions = document.getElementById("panel-agent-actions");
  const memory = document.getElementById("panel-agent-memory");
  agentMenuControl?.close();
  agentMenuControl = null;
  if (!agent) { roleTable.replaceChildren(); actions.replaceChildren(); memory.replaceChildren(); return; }
  const builtIn = selectedAgent === "agent_b";
  const field = (label, control, errorKey = "") => {
    const row = node("div", "panel-role-row"); row.append(text(label, "panel-role-name"), control);
    const message = agentErrors.get(errorKey);
    if (message) { const error = text(message, "field-error panel-role-error"); error.dataset.agentError = errorKey; row.append(error); }
    return row;
  };
  const currentPrompt = roleTable.querySelector('[data-field="prompt"]');
  const prompt = currentPrompt?.dataset.agent === selectedAgent ? currentPrompt : document.createElement("textarea");
  const editingPrompt = prompt === document.activeElement;
  if (!editingPrompt) prompt.value = builtIn ? "Shipped opening instructions" : (instructionDrafts.get(selectedAgent) ?? agent.prompt ?? "");
  prompt.dataset.field = "prompt"; prompt.dataset.agent = selectedAgent; prompt.disabled = builtIn || store.replay; prompt.rows = 5;
  prompt.setAttribute("aria-label", "Instructions");
  const thinking = button("", "thinking"); thinking.type = "button"; thinking.dataset.action = "thinking"; thinking.setAttribute("role", "switch"); thinking.setAttribute("aria-checked", String(!!agent.thinking)); thinking.className = `switch ${agent.thinking ? "on" : ""}`;
  const effortOrder = ["low", "medium", "high"];
  const assigned = assignedConnection(agent, connections);
  const offeredEfforts = new Set(assigned?.reasoning?.valid_efforts || assigned?.capabilities?.valid_efforts || []);
  const effort = node("span", "choice-row profile-effort");
  for (const value of ["", ...effortOrder.filter((value) => offeredEfforts.has(value))]) {
    const choice = button(value || "model default", value || "model default"); choice.dataset.action = "effort"; choice.dataset.value = value;
    if ((agent.effort || "") === value) choice.classList.add("selected");
    effort.append(choice);
  }
  const thinkingControl = node("span", "profile-thinking-control"); thinkingControl.append(thinking); if (agent.thinking) thinkingControl.append(effort);
  // item 36j: an agent that does not think, on a server that can, is offered it; nothing is changed
  else if (assigned?.capabilities?.reasoning_emission !== "none") thinkingControl.append(text("recommended: on", "settings-note inline"));
  const model = document.createElement("select");
  const modelName = agent.model_assignment?.model || agent.model || assigned?.model;
  const runnable = connections.filter((connection) => connection.model && connection.model !== "model");
  model.dataset.role = "b";
  model.disabled = store.replay || !runnable.length;
  const hasModel = !!(assigned && modelName && modelName !== "model");
  const placeholder = option("", "Choose a model", !hasModel);
  placeholder.disabled = true;
  const optionLabel = (connection, name) => {
    const choice = modelChoice(connection, name);
    return [choice.name, choice.server].filter(Boolean).join(" · ");
  };
  const candidates = runnable.map(connection => ({ id: connection.id, label: optionLabel(connection, connection.id === assigned?.id ? modelName : connection.model) }));
  if (hasModel && !runnable.some((connection) => connection.id === assigned.id)) {
    candidates.push({ id: assigned.id, label: optionLabel(assigned, modelName) });
  }
  const counts = new Map();
  for (const { label } of candidates) counts.set(label, (counts.get(label) || 0) + 1);
  model.append(placeholder, ...candidates.map(({ id, label }) =>
    option(id, counts.get(label) > 1 ? `${label} · ${id}` : label, hasModel && id === assigned?.id)));
  model.title = model.selectedOptions[0]?.textContent || "";
  model.setAttribute("aria-label", "Model");
  const modelControl = node("span", "agent-model-control");
  const showingPicker = modelPickerAgent === selectedAgent;
  const choose = button(showingPicker ? "Cancel" : "Change", showingPicker ? "Cancel model change" : "Change model");
  choose.type = "button";
  choose.disabled = store.replay;
  choose.setAttribute("aria-expanded", String(showingPicker));
  choose.onclick = () => {
    modelPickerAgent = showingPicker ? "" : selectedAgent;
    renderAgentConnection(agent);
    roleTable.querySelector(showingPicker ? "[aria-expanded]" : "select:not(:disabled), [data-action=open-setup]")?.focus();
  };
  const currentLabel = model.selectedOptions[0]?.textContent || "";
  const current = text(hasModel ? currentLabel : "No model assigned", "agent-current-model");
  modelControl.append(current, choose);
  if (showingPicker) {
    const connect = button("Connect a model", "Connect a model");
    connect.dataset.action = "open-setup";
    connect.dataset.agentId = selectedAgent;
    modelControl.append(model, connect);
  }
  const pending = store.agent_connection_changes?.[selectedAgent];
  if (pending) {
    const target = connections.find((connection) => connection.id === pending.to);
    const cancel = button("Cancel", "Cancel pending model change");
    cancel.addEventListener("click", () => void cancelAgentConnectionChange());
    modelControl.append(text(`Pending · ${target?.label || pending.to}`), cancel);
  }
  const modelRow = field("model", modelControl, "b");
  modelRow.classList.add("agent-model-row");
  const instructions = node("div", "agent-instructions");
  instructions.append(prompt);
  prompt.id = "agent-opening-instructions";
  const instructionsRow = field("Opening instructions", instructions, "prompt");
  const instructionsLabel = document.createElement("label");
  instructionsLabel.htmlFor = prompt.id;
  instructionsLabel.textContent = instructionsRow.firstChild.textContent;
  instructionsRow.firstChild.replaceWith(instructionsLabel);
  instructionsRow.classList.add("agent-instructions-row");
  const rows = [modelRow, instructionsRow];
  if (!builtIn) {
    const save = button("Save instructions", "Save instructions");
    save.dataset.action = "prompt"; save.disabled = store.replay;
    const label = text(prompt.value === (agent.prompt || "") ? "" : "Unsaved changes", "agent-prompt-state");
    label.setAttribute("role", "status");
    const controls = node("div", "settings-actions agent-prompt-actions");
    controls.append(save, label);
    rows.push(controls);
  }
  const advanced = document.createElement("details");
  advanced.open = roleTable.querySelector(".agent-advanced")?.open === true;
  advanced.className = "agent-advanced";
  const summary = document.createElement("summary"); summary.textContent = "Reasoning";
  advanced.append(summary, field("Thinking", thinkingControl, "thinking"));
  rows.push(advanced);
  if (!builtIn) {
    const privateToggle = button("", "Write only to agent memory");
    privateToggle.className = `switch ${agent.private ? "on" : ""}`;
    privateToggle.setAttribute("role", "switch"); privateToggle.setAttribute("aria-checked", String(!!agent.private));
    privateToggle.dataset.action = "private"; privateToggle.disabled = store.replay;
    memory.replaceChildren(field("Write only to agent memory", privateToggle, "private"), text("Shared memory stays readable.", "settings-note"));
  } else memory.replaceChildren();
  const rename = button("Rename", "Rename agent"); rename.dataset.action = "name"; rename.disabled = store.replay;
  const menuButton = button("⋯", "Agent actions"); menuButton.setAttribute("aria-expanded", "false"); menuButton.disabled = store.replay;
  const menu = node("div", "agent-action-menu raised"); menu.hidden = true;
  const duplicate = button("Duplicate", "Duplicate"); duplicate.dataset.action = "duplicate"; menu.append(duplicate);
  if (!builtIn) { const remove = button("Delete", "Delete"); remove.dataset.action = "delete"; menu.prepend(rename); menu.append(remove); }
  actions.replaceChildren(menuButton, menu);
  for (const key of ["name", "duplicate", "delete"]) {
    if (!agentErrors.has(key)) continue;
    const error = text(agentErrors.get(key), "field-error");
    error.dataset.agentError = key;
    error.setAttribute("role", "alert");
    actions.append(error);
  }
  agentMenuControl = registerMenu(menu, { anchor: menuButton, align: "end", onClose: () => menuButton.setAttribute("aria-expanded", "false"), escapeFocus: () => menuButton });
  menuButton.onclick = () => { agentMenuControl.toggle(); menuButton.setAttribute("aria-expanded", String(!menu.hidden)); };
  roleTable.replaceChildren(...rows);
  if (editingPrompt && !prompt.disabled) prompt.focus({ preventScroll: true });
}

export async function editAgent(action, value = "", agentID = "") {
  if (agentID) selectedAgent = agentID;
  const agent = (store.config.agents || []).find((value) => agentKey(value) === selectedAgent);
  if (!agent && action !== "add") return;
  const read = (field) => roleTable.querySelector(`[data-field="${field}"]`);
  let body;
  const errorKey = action === "effort" ? "thinking" : action;
  agentErrors.delete(errorKey);
  if (action === "thinking") {
    body = { action: "update", id: selectedAgent, thinking: !agent.thinking };
  } else if (action === "effort") {
    body = { action: "update", id: selectedAgent, effort: value };
  } else if (action === "name") {
    const name = await requestText("Rename this agent", "Agent name", agent.name);
    if (!name || name === agent.name) return;
    body = { action: "update", id: selectedAgent, name };
  } else if (action === "prompt") {
    const prompt = read("prompt")?.value;
    if (prompt === undefined || prompt === (agent.prompt || "")) return;
    body = { action: "update", id: selectedAgent, prompt };
  } else if (action === "private") {
    body = { action: "update", id: selectedAgent, private: !agent.private };
  } else if (action === "add") {
    const name = await requestText("Add an agent", "Agent name"); if (!name) return;
    body = { action: "add", name };
  } else if (action === "duplicate") {
    const name = await requestText("Duplicate this agent", "Duplicate name"); if (!name) return;
    body = { action: "duplicate", source_id: selectedAgent, name };
  } else if (action === "delete") {
    try {
      const id = agentKey(agent);
      const inventory = await api("/api/agents", { action: "delete-preview", id });
      const kept = (inventory.chats || []).filter(chat => chat.kept).map(chat => `${chat.title || chat.id} stays (${chat.kept}).`);
      const summary = `${inventory.notes} notes, ${inventory.records} stored records, ${inventory.own} agent-only chats, ${inventory.shared} shared chats. ${inventory.skills} skill settings, ${inventory.stats ? 1 : 0} statistics files. Scheduled jobs stay.`;
      const running = inventory.running?.length ? [`Delete will stop ${inventory.running.length} running chat(s).`] : [];
      const decision = await requestConfirmation(`Delete ${agent.name}?`, {
        detail: [...running, summary, "Delete agent keeps these notes, records and chats.", ...(inventory.dependencies || []), ...kept].join("\n"), also: "Delete agent", confirmLabel: "Delete agent and its data", danger: true,
        checkLabel: inventory.shared ? `Also delete ${inventory.shared} chats shared with other agents` : "",
      });
      if (!decision) return;
      body = { action: "delete", id, remove_data: decision.main, shared_chats: decision.main && decision.checked, preview: inventory.token };
    } catch (error) { showError(error.message); return; }
  } else return;
  try {
    const result = await api("/api/agents", body);
    if (action === "delete" && result.message) {
      if (result.partial) openCard(document, { who: "Agents", say: "Agent removal", content: [text(result.message)] });
      else showFeedback(result.message);
    }
    if (action === "prompt" && instructionDrafts.get(body.id) === body.prompt) instructionDrafts.delete(body.id);
    if (action === "name" && result.agent_id && instructionDrafts.has(body.id)) {
      instructionDrafts.set(result.agent_id, instructionDrafts.get(body.id));
      instructionDrafts.delete(body.id);
    }
    if (result.agent_id) {
      selectedAgent = result.agent_id;
      settingsAgent = result.agent_id;
    }
    reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
    if (["add", "duplicate", "name", "delete"].includes(action)) document.dispatchEvent(new CustomEvent("agent-detail-changed", { detail: { id: result.agent_id, action } }));
  } catch (error) { agentErrors.set(errorKey, error.message); scheduleRender(); }
}

async function changeAgentConnection(connectionID, role = "b") {
  if (!selectedAgent || store.replay) return;
  try {
    const result = await api(`/api/agents/${encodeURIComponent(selectedAgent)}/connection`, { action: "set", role, connection_id: connectionID });
    modelPickerAgent = "";
    showFeedback(result.status === "pending" ? `Server change queued for ${selectedAgent}.` : `Server changed for ${selectedAgent}.`);
    await refreshState();
  } catch (error) { agentErrors.set("b", error.message); scheduleRender(); }
}

async function cancelAgentConnectionChange() {
  if (!selectedAgent || store.replay) return;
  try {
    await api(`/api/agents/${encodeURIComponent(selectedAgent)}/connection`, { action: "cancel" });
    showFeedback(`Pending connection change cancelled for ${selectedAgent}.`);
    await refreshState();
  } catch (error) { showError(error.message); }
}

let drawnActivity, usageRequest = 0;
// Every agent's existing counters, read from the same local route the cards use.
async function refreshUsage() {
  const sequence = ++usageRequest;
  const agents = store.config.agents || [];
  const connections = store.config.connections || [];
  const entries = await Promise.all(agents.map(async (agent) => {
    try {
      const ledger = await api(`/api/stats/${encodeURIComponent(agentKey(agent))}`, undefined, "GET");
      return { name: agent.name, model: modelChoice(assignedConnection(agent, connections)).name, counters: ledger.agent || {} };
    } catch { return null; }
  }));
  if (sequence !== usageRequest) return;
  usage = topAgents(entries.filter(Boolean));
  scheduleRender();
}

function renderUsage() {
  const root = document.getElementById("activity-top");
  if (!root || drawnUsage === usage) return;
  drawnUsage = usage;
  root.hidden = (usage?.rows.length || 0) < 2;
  document.getElementById("activity-top-rows").replaceChildren(...(usage?.rows || []).map((row) => {
    const line = node("div", "activity-top-row");
    line.setAttribute("role", "listitem");
    line.setAttribute("aria-label", row.sentence);
    const who = node("span", "activity-top-name");
    const name = node("span"); name.textContent = row.name;
    const model = node("span", "activity-top-model"); model.textContent = row.model;
    who.append(name, model);
    who.setAttribute("aria-hidden", "true");
    line.append(who, ...["chats", "runs", "wall"].map((measure) => {
      const cell = node("span", `activity-top-bar ${measure}`);
      cell.setAttribute("aria-hidden", "true");
      const bar = node("span", "activity-top-fill");
      bar.style.setProperty("--share", String(row.scale[measure]));
      const figure = node("span", "activity-top-figure"); figure.textContent = row.figures[measure];
      cell.append(bar, figure);
      return cell;
    }));
    return line;
  }));
}

let learningLedger = null, drawnLearning;

function renderLearning() {
  const agent = (store.config.agents || []).find((candidate) => agentKey(candidate) === selectedAgent);
  const view = learningLedger && learningView(learningLedger, agent, store.sessions);
  document.getElementById("activity-learning").hidden = !view;
  const role = document.getElementById("activity-role");
  role.hidden = !view?.role;
  role.lastElementChild.textContent = view?.role || "";
  document.getElementById("activity-learned").replaceChildren(...(view?.figures || []).map(([label, count]) => {
    const item = node("div"), term = node("dt"), value = node("dd");
    term.textContent = label;
    value.textContent = count;
    item.append(term, value);
    return item;
  }));
  const rows = document.getElementById("activity-learning-rows");
  rows.closest("table").hidden = !view?.rows.length;
  rows.replaceChildren(...(view?.rows || []).map((change) => {
    const row = node("tr");
    row.append(...["when", "change", "what", "chat"].map((field) => {
      const cell = node("td", field === "change" && change.alarm ? "alarm" : "");
      cell.textContent = change[field];
      return cell;
    }));
    return row;
  }));
}

const activityDate = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });

function renderActivityDetails(current) {
  const endings = document.getElementById("activity-ends");
  endings.replaceChildren(...(current?.endings || []).map(([label, count, alarm]) => {
    const item = node("div"), term = node("dt"), value = node("dd", alarm && count ? "alarm" : "");
    term.textContent = label;
    value.textContent = count?.toLocaleString() ?? "—";
    if (count === null) value.title = "The activity ledger does not record a separate count for this outcome.";
    item.append(term, value);
    return item;
  }));
  const time = current?.time || [];
  document.getElementById("activity-time").hidden = !time.length;
  document.getElementById("activity-time-bar").replaceChildren(...time.map(([, percent]) => {
    const segment = node("span");
    segment.style.flexBasis = percent + "%";
    return segment;
  }));
  document.getElementById("activity-time-labels").replaceChildren(...time.map(([label, percent]) => {
    const item = node("div"), term = node("dt"), value = node("dd");
    term.textContent = label;
    value.textContent = Number(percent.toFixed(1)) + "%";
    item.append(term, value);
    return item;
  }));
  const used = current?.used || [];
  document.getElementById("activity-tools").replaceChildren(...used.map((tool) => {
    const row = node("tr"), name = node("th"), calls = node("td"), failed = node("td"), bar = node("td"), last = node("td");
    name.scope = "row";
    name.textContent = tool.name;
    calls.textContent = tool.calls.toLocaleString();
    failed.textContent = tool.failures ? tool.failures.toLocaleString() + " · " + Math.round(100 * tool.failures / tool.calls) + "%" : "0";
    failed.classList.toggle("alarm", tool.failures > 0);
    const fill = node("span");
    fill.style.width = 100 * tool.calls / used[0].calls + "%";
    bar.append(fill);
    const date = new Date(tool.lastUsed);
    last.textContent = Number.isFinite(date.valueOf()) ? activityDate.format(date) : "—";
    if (Number.isFinite(date.valueOf())) last.title = tool.lastUsed;
    row.append(name, calls, failed, bar, last);
    return row;
  }));
  const unused = document.getElementById("activity-unused");
  unused.hidden = !current?.unused.length;
  unused.firstElementChild.textContent = current?.unused.join(" · ") || "";
}

function renderLifetime() {
  renderUsage();
  const learned = ledgerAgent === selectedAgent ? learningLedger : null;
  if (drawnLearning !== learned) { drawnLearning = learned; renderLearning(); }
  const root = document.getElementById("panel-stats");
  const current = ledgerAgent === selectedAgent ? activity : null;
  root.hidden = !current;
  document.getElementById("activity-footer").hidden = !current;
  document.getElementById("activity-empty").hidden = !store.loaded || !!current || !ledgerAsked || !!activityError;
  activityFeedback.textContent = activityError;
  if (drawnActivity !== current) {
    for (const kind of ["average", "overall"]) {
      document.getElementById(`activity-${kind}`).replaceChildren(...(current?.[kind] || []).map(([label, value]) => {
        const row = node("tr"), name = node("th"), result = node("td");
        name.scope = "row";
        name.textContent = label;
        if (label === "speed") {
          const separator = value.indexOf(" (");
          const measured = node("small");
          measured.textContent = value.slice(separator + 1);
          result.append(value.slice(0, separator + 1), measured);
        } else result.textContent = value;
        row.append(name, result);
        return row;
      }));
    }
    renderActivityDetails(current);
    document.getElementById("activity-since").textContent = current?.since || "";
    drawnActivity = current;
  }
  const confirming = activityConfirmation === selectedAgent && !!selectedAgent;
  clearButton.hidden = confirming || store.replay;
  clearQuestion.hidden = confirmClearButton.hidden = cancelClearButton.hidden = !confirming;
  clearQuestion.textContent = confirming ? `Clear all stats for ${activityProfile.selectedOptions[0]?.textContent || selectedAgent}?` : "";
  confirmClearButton.disabled = cancelClearButton.disabled = activityClearing;
}

async function clearStats() {
  const agent = selectedAgent;
  if (!agent || store.replay || activityClearing || activityConfirmation !== agent) return;
  activityClearing = true;
  renderLifetime();
  try {
    const ledger = await api(`/api/stats/${encodeURIComponent(agent)}/clear`, { confirm: true });
    if (agent === selectedAgent) {
      ledgerRequest++;
      activity = activitySummary(ledger.agent, store.tools);
      learningLedger = ledger;
      ledgerAsked = true;
      activityError = "";
      activityConfirmation = "";
      void refreshUsage();
    }
  } catch (error) {
    if (agent === selectedAgent) activityError = error.message;
  } finally {
    activityClearing = false;
    renderLifetime();
  }
}

async function flushMemory() {
  const session = Object.values(store.sessions).find((item) => item.agent_id === selectedAgent && !item.closed) || store.sessions[store.active];
  if (!session || store.replay) return showError("An open chat is required to identify the folder.");
  try {
    const preview = await api(`/api/agents/${encodeURIComponent(selectedAgent)}/memory/flush`, { workspace: session.workspace, confirm: false });
    if (!await requestConfirmation(`Flush memory for ${selectedAgent} and ${preview.workspace}?`, { detail: `${preview.agent_entries} agent entries and ${preview.workspace_entries} folder entries will be removed.`, confirmLabel: "Flush", danger: true })) return;
    await api(`/api/agents/${encodeURIComponent(selectedAgent)}/memory/flush`, { workspace: session.workspace, confirm: true });
    showFeedback(`Memory flushed for ${selectedAgent} and ${preview.workspace}.`); await refreshState();
  } catch (error) { showError(error.message); }
}

async function refreshState() { reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") }); await refreshLedger(); }
function placeDropLastMessage() { const heads = document.querySelectorAll(".timeline-model > .timeline-head"); const target = heads[heads.length - 1]; dropLastMessage.hidden = !target; if (target) target.append(dropLastMessage); }
function renderPendingApproval(session) { const root = document.getElementById("panel-pending-approval"); root.hidden = !session?.pending_approval; root.replaceChildren(...(session?.pending_approval ? [createApprovalCard(document, session.pending_approval, { replay: store.replay, decide: (callID, decision, answer) => api("/api/approve", { session_id: session.id, call_id: callID, decision, answer }) })] : [])); }
function patchEndedRun(patch = {}) { return (patch.operations || []).some((operation) => operation.path === "/run" && operation.value?.status === "idle"); }
// lifetime and the last twenty, side by side in ONE value cell.
//
// My first version gave the row a third grid column. Activity flows its lines
// into narrow columns, and three cells did not fit: the screenshot showed
// "lifetime" and "last 20" printed on top of "runs measured". The panel has two
// columns everywhere else for a reason, so this keeps two and separates the
// figures the way the rest of the panel already separates a pair.
function runProfileSection(rows) {
  if (!rows.length) return [];
  // each figure sits in a seat the width of its widest form, so a
  // value that gains a digit changes nothing about where the other column, or
  // the column beside this panel, ends up.
  return [line("per run", "lifetime · last 20"), ...rows.map(([label, life, recent, seat]) => {
    const row = node("div", "panel-line");
    row.append(text(label));
    const value = node("span", "panel-figures");
    value.append(seated(life, seat), text(" · "), seated(recent, seat));
    row.append(value);
    return row;
  })];
}

// seated wraps one measured value in a fixed-width, right-aligned, tabular-figure
// box. Tabular figures alone are not enough: they make every DIGIT the same
// width, and the defect is a changing NUMBER of digits.
function seated(value, characters) {
  const span = node("span", "seat");
  span.style.setProperty("--seat", `${characters}ch`);
  span.append(text(String(value)));
  return span;
}

function line(label, value) { const row = node("div", "panel-line"); row.append(text(label), text(String(value))); return row; }
function node(tag, className = "") { const value = document.createElement(tag); value.className = className; return value; }
function text(value, className = "") { const result = node("span", className); result.textContent = String(value); return result; }
function button(value, title) { const result = node("button"); result.type = "button"; result.textContent = value; result.title = title; return result; }
function option(value, label, selected) { const result = document.createElement("option"); result.value = value; result.textContent = label; result.selected = selected; return result; }
function showFeedback(message) { feedback.textContent = message; feedback.className = ""; }
function showError(message) { feedback.textContent = message; feedback.className = "alarm"; const connection = document.getElementById("connection"); if (connection) { connection.textContent = message; connection.className = "alarm"; } }
