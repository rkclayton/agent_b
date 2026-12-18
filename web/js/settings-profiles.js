import { agentKey, assignedConnection, modelChoice } from "./panel-lifetime.js";

let html, attr, store, errors;

export function renderProfilesPage(context) {
  ({ html, attr, store, errors } = context);
  const agents = store.config?.agents || [];
  const connections = context.connectionList?.() || store.connections || store.config?.connections || [];
  return agents.map(agent => {
    const id = agentKey(agent), builtIn = id === "agent_b", disabled = store.replay || builtIn;
    const connection = assignedConnection(agent, connections);
    const value = (field, fallback) => context.pendingValue(`${id}:agent:${field}`, fallback);
    const data = field => `data-agent-id="${attr(id)}" data-agent-field="${field}"`;
    const toggle = (field, label, saved) => { const on = !!value(field, saved); return context.row(label, `<button type="button" role="switch" aria-label="${attr(label)}" aria-checked="${on}" class="switch ${on ? "on" : ""}" data-action="agent-card-toggle" data-id="${attr(id)}" data-field="${field}" data-value="${!on}" ${store.replay ? "disabled" : ""}></button>`); };
    const model = value("b", connection?.id || "");
    const modelOptions = connections.map(c => `<option value="${attr(c.id)}" ${c.id === model ? "selected" : ""}>${html(modelChoice(c).name)} · ${html(modelChoice(c).server)}</option>`).join("");
    const efforts = ["", ...["low", "medium", "high"].filter(item => (connection?.reasoning?.valid_efforts || connection?.capabilities?.valid_efforts || []).includes(item))];
    const effort = value("effort", agent.effort || "");
    const errorsForAgent = ["name","b","prompt","thinking","effort","private"].map(field => errors.get(`${id}:agent:${field}`)).filter(Boolean).map(message => `<p class="field-error">${html(message)}</p>`).join("");
    const cardData = context.agentData?.get(id) || {};
    return `<section class="server-card agent-settings-card" data-agent-card="${attr(id)}"><header class="settings-table-title"><h3>${html(agent.name)}</h3><button type="button" data-action="agent-card-duplicate" data-id="${attr(id)}" ${store.replay ? "disabled" : ""}>Duplicate</button>${builtIn ? "" : `<button type="button" data-action="agent-card-delete" data-id="${attr(id)}" ${store.replay ? "disabled" : ""}>Delete</button>`}</header>
      <div class="settings-field-grid">
      ${context.row("Name", `<input class="setting-input" ${data("name")} value="${attr(value("name",agent.name))}" ${disabled ? "disabled" : ""}>`)}
      ${context.row("Model", `<select class="setting-input" ${data("b")} ${store.replay ? "disabled" : ""}><option value="" disabled ${model ? "" : "selected"}>Choose model</option>${modelOptions}</select>`)}
      ${toggle("thinking", "Thinking", agent.thinking)}
      ${context.row("Effort", `<span class="choice-row">${efforts.map(item => `<button type="button" class="${item === effort ? "selected" : ""}" data-action="agent-card-choice" data-id="${attr(id)}" data-field="effort" data-value="${item}" ${store.replay ? "disabled" : ""}>${item || "Model default"}</button>`).join("")}</span>`)}
      </div>${context.row("Opening instructions", `<textarea class="setting-input" rows="5" ${data("prompt")} ${disabled ? "disabled" : ""}>${html(builtIn ? "Shipped opening instructions" : value("prompt", agent.prompt || ""))}</textarea>`)}
      ${builtIn ? "" : toggle("private", "Write only to agent memory", agent.private)}${errorsForAgent}
      ${context.renderSkills(id, cardData.owned)}${context.subhead("Notes")}${renderAgentMemory({ ...context, selectedAgent: id, memoryFacts: cardData.facts, shareableNotes: cardData.notes || [] })}</section>`;
  }).join("") || (store.loaded ? "No configured agents" : "");
}

function renderAgentMemory(context) {
  const facts = context.memoryFacts;
  const moveIndex = new Map((context.shareableNotes || []).map((note, index) => [note.reference, index]));
  if (errors.has("profiles")) return `<div class="alarm" role="alert">${html(errors.get("profiles"))}</div>`;
  if (!Array.isArray(facts)) return '<div class="settings-note" role="status">Loading memory…</div>';
  if (!facts.length) return '<div class="settings-note">No memory for this agent.</div>';
  return `<div class="profile-memory-block"><table class="profile-memory-table"><thead><tr><th>Date</th><th>Scope</th><th>Fact</th><th>Actions</th></tr></thead><tbody>${groupedFacts(facts, moveIndex, context.selectedAgent)}</tbody></table></div>`;
}

function moveMemoryButton(index, agent) {
  return index === undefined ? "" : `<button type="button" data-action="move-agent-memory" data-agent-id="${attr(agent)}" data-id="${index}">Move to shared</button>`;
}

function removeMemoryButton(id, agent) {
  return `<button type="button" data-action="remove-agent-memory" data-agent-id="${attr(agent)}" data-id="${attr(id)}" data-reference="true" data-confirm="this memory note">Remove</button>`;
}

function groupedFacts(facts, moveIndex, agent) {
  const groups = new Map();
  const labels = { shared: "Shared", profile: "Profile shared", private: "Agent private", folder: "Folder" };
  for (const fact of facts) {
    const subject = fact.subject || "Ungrouped notes";
    const key = subject.trim().replace(/\s+/g, " ").toLocaleLowerCase();
    if (!groups.has(key)) groups.set(key, { subject, entries: [] });
    groups.get(key).entries.push(fact);
  }
  const rows = [];
  for (const { subject, entries } of groups.values()) {
    rows.push(`<tr class="memory-subject"><th scope="rowgroup" colspan="4">${html(subject)}</th></tr>`);
    for (const fact of entries) {
      const reference = fact.reference || "";
      const history = fact.history || [];
      const remove = reference ? removeMemoryButton(reference, agent) : "";
      const move = reference ? moveMemoryButton(moveIndex.get(reference), agent) : "";
      const name = fact.key ? `<strong>${html(fact.key)}</strong> ` : "";
      const scope = [labels[fact.layer], fact.scope].filter(Boolean).join(" · ");
      rows.push(`<tr class="profile-memory-note"><td>${html(fact.date || "—")}</td><td>${html(scope)}</td><td>${name}${html(fact.text)}</td><td>${move}${remove}</td></tr>`);
      if (history.length) {
        const versions = [...history].reverse().map(revision => `<li><time datetime="${attr(revision.date)}">${html(new Date(revision.date).toLocaleString())}</time> ${html(revision.text)}</li>`).join("");
        rows.push(`<tr class="memory-revisions"><td colspan="4"><ul>${versions}</ul></td></tr>`);
      }
    }
  }
  return rows.join("");
}
import { actionTable } from "./settings-action-table.js";

export const profileActions = actionTable([
  "agent-tab", "agent-add", "agent-card-duplicate", "agent-card-delete", "agent-card-toggle", "agent-card-choice", "profile-memory-note-toggle", "create-profile",
  "switch-profile", "rename-profile", "remove-agent-memory", "move-agent-memory",
]);
