import { agentKey, assignedConnection, modelChoice } from "./panel-lifetime.js";

let html, attr, store, errors, expanded;

export function renderProfilesPage(context) {
  ({ html, attr, store, errors, expanded = new Set() } = context);
  const agents = store.config?.agents || [];
  const agent = agents.find(item => agentKey(item) === context.selectedAgent);
  const connections = context.connectionList?.() || store.connections || store.config?.connections || [];
  const tab = context.agentTab;
  if (!agent || tab === "roster") {
    const rows = agents.map(item => {
      const connection = assignedConnection(item, connections);
      const choice = modelChoice(connection, item.model_assignment?.model || item.model || connection?.model);
      const health = store.connection_health?.[connection?.id];
      const status = !choice.name || choice.name === "model" ? "Choose a model" : health?.word || "Checking";
      return `<button type="button" class="agent-roster-row" data-action="settings-section" data-id="agents" data-agent-id="${attr(agentKey(item))}"><strong>${html(item.name)}</strong><span>${html(choice.name)}</span><span title="${attr(choice.server)}">${html(choice.server)}</span><span class="agent-availability">${html(status)}</span></button>`;
    }).join("");
    const empty = store.loaded ? "No configured agents" : "";
    const headings = rows ? '<div class="agent-roster-head" aria-hidden="true"><span>Agent</span><span>Model</span><span>Server</span><span>Status</span></div>' : "";
    return `<div class="agent-roster">${headings}${rows || empty}</div>`;
  }
  const health = store.connection_health?.[assignedConnection(agent, connections)?.id];
  const heading = `<div class="agent-profile-heading"><button type="button" data-action="agent-tab" data-id="roster">All agents</button><h3 id="panel-agent-name">${html(agent.name)}</h3>${health?.word ? `<span class="agent-availability" role="status">${html(health.word)}</span>` : ""}</div>`;
  const nav = `<nav class="agent-navigation" aria-label="Agent sections">${[["detail", "Details"], ["skills", "Skills &amp; Tools"], ["memory", "Memory"]].map(([id, label]) => `<button type="button" data-action="agent-tab" data-id="${id}" aria-current="${tab === id ? "page" : "false"}">${label}</button>`).join("")}</nav>`;
  const panel = `<div data-adopt="agents-panel"></div>`;
  const content = tab === "skills" ? context.renderSkills() : tab === "memory" ? panel + (context.renderMemoryLimit?.() || "") + renderAgentMemory(context) : panel;
  return heading + nav + content;
}

function renderAgentMemory(context) {
  const facts = context.memoryFacts;
  const moveIndex = new Map((context.shareableNotes || []).map((note, index) => [note.reference, index]));
  if (errors.has("profiles")) return `<div class="alarm" role="alert">${html(errors.get("profiles"))}</div>`;
  if (!Array.isArray(facts)) return '<div class="settings-note" role="status">Loading memory…</div>';
  if (!facts.length) return '<div class="settings-note">No memory for this agent.</div>';
  return `<div class="profile-memory-block"><table class="profile-memory-table"><thead><tr><th>Date</th><th>Scope</th><th>Fact</th><th>Actions</th></tr></thead><tbody>${groupedFacts(facts, moveIndex)}</tbody></table></div>`;
}

function moveMemoryButton(index) {
  return index === undefined ? "" : `<button type="button" data-action="move-agent-memory" data-id="${index}">Move to shared</button>`;
}

function removeMemoryButton(id) {
  return `<button type="button" data-action="remove-agent-memory" data-id="${attr(id)}" data-reference="true" data-confirm="this memory note">Remove</button>`;
}

function groupedFacts(facts, moveIndex) {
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
      const opened = expanded.has("profile-memory-note:" + reference);
      const historyButton = reference && history.length ? `<button type="button" data-action="profile-memory-note-toggle" data-id="${attr(reference)}" aria-expanded="${opened}">History (${history.length})</button>` : "";
      const remove = reference ? removeMemoryButton(reference) : "";
      const move = reference ? moveMemoryButton(moveIndex.get(reference)) : "";
      const name = fact.key ? `<strong>${html(fact.key)}</strong> ` : "";
      const scope = [labels[fact.layer], fact.scope].filter(Boolean).join(" · ");
      rows.push(`<tr class="profile-memory-note"><td>${html(fact.date || "—")}</td><td>${html(scope)}</td><td>${name}${html(fact.text)} ${historyButton}</td><td>${move}${remove}</td></tr>`);
      if (opened && history.length) {
        const versions = [...history].reverse().map(revision => `<li><time datetime="${attr(revision.date)}">${html(new Date(revision.date).toLocaleString())}</time> ${html(revision.text)}</li>`).join("");
        rows.push(`<tr class="memory-revisions"><td colspan="4"><ul>${versions}</ul></td></tr>`);
      }
    }
  }
  return rows.join("");
}
import { actionTable } from "./settings-action-table.js";

export const profileActions = actionTable([
  "agent-tab", "agent-add", "profile-memory-note-toggle", "create-profile",
  "switch-profile", "rename-profile", "remove-agent-memory", "move-agent-memory",
]);
