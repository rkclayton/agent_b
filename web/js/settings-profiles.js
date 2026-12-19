import { agentKey } from "./panel-lifetime.js";

let html, attr, store, errors;

export function renderProfilesPage(context) {
  ({ html, attr, store, errors } = context);
  const agents = store.config?.agents || [];
  if (!agents.length) return store.loaded ? "No configured agents" : "";
  const rows = agents.map(agent => {
    const id = agentKey(agent), builtIn = id === "agent_b", disabled = store.replay || builtIn;
    const value = (field, fallback) => context.pendingValue(`${id}:agent:${field}`, fallback);
    const data = field => `data-agent-id="${attr(id)}" data-agent-field="${field}"`;
    const cardData = context.agentData?.get(id) || {};
    const toggle = (field, label, saved) => {
      const on = !!value(field, saved);
      return `<button type="button" role="switch" aria-label="${label}" aria-checked="${on}" class="switch ${on ? "on" : ""}" data-action="agent-card-toggle" data-id="${attr(id)}" data-field="${field}" data-value="${!on}" ${disabled ? "disabled" : ""}></button>`;
    };
    const tools = (Array.isArray(store.tools) ? store.tools : Object.values(store.tools || {})).map(tool => tool.name).filter(Boolean);
    const names = [...new Set([...tools, ...(agent.toolset || [])])];
    const toolMenu = `<select multiple aria-label="Tools" class="setting-input agent-table-tools" ${data("tools")} ${disabled ? "disabled" : ""}>${names.map(name => `<option value="${attr(name)}" ${(value("tools",agent.toolset || [])).includes(name) ? "selected" : ""}>${html(name)}</option>`).join("")}</select>`;
    const skills = Object.entries(Object.fromEntries([...(store.skills || []).map(skill=>[skill.name,skill]),...Object.entries(agent.skills || {})])).map(([name, skill]) => `<div>${html(name)} <button type="button" role="switch" aria-label="${attr(name)}" aria-checked="${context.pendingValue(`${id}:skill:${name}`,skill.enabled !== false)}" class="switch ${context.pendingValue(`${id}:skill:${name}`,skill.enabled !== false) ? "on" : ""}" data-action="skill-toggle" data-agent-id="${attr(id)}" data-id="${attr(name)}" data-value="${!context.pendingValue(`${id}:skill:${name}`,skill.enabled !== false)}"></button><button type="button" data-action="capture-pause" data-agent-id="${attr(id)}" data-id="${attr(name)}" data-value="${!context.pendingValue(`${id}:capture-pause:${name}`,!!skill.capture_paused)}">${context.pendingValue(`${id}:capture-pause:${name}`,!!skill.capture_paused)?"Resume learning":"Pause learning"}</button></div>`).join("");
    return `<tr data-agent-card="${attr(id)}"><td><input aria-label="Name" class="setting-input" ${data("name")} value="${attr(value("name",agent.name))}" ${disabled ? "disabled" : ""}></td>
      <td><select aria-label="Effort" class="setting-input" ${data("effort")}>${["","low","medium","high"].map(item=>`<option value="${item}" ${item===value("effort",agent.effort||"")?"selected":""}>${item||"Model default"}</option>`).join("")}</select></td>
      <td>${toolMenu}</td><td><div class="agent-table-skills" aria-label="Skills">${toggle("skills_disabled","Disable skills",agent.skills_disabled)}${skills}</div></td>
      <td>${toggle("private","Private",agent.private)}</td>
      <td><span>${Array.isArray(cardData.facts)?cardData.facts.length:"…"} notes</span><button type="button" data-action="agent-table-memory" data-id="${attr(id)}">View</button></td>
      <td><textarea aria-label="Instructions" rows="2" class="setting-input" ${data("prompt")} ${disabled?"disabled":""}>${html(builtIn?"Shipped opening instructions":value("prompt",agent.prompt || ""))}</textarea></td>
      <td>${builtIn?"":`<button type="button" data-action="agent-card-delete" data-id="${attr(id)}" aria-label="Remove ${attr(agent.name)}">×</button>`}</td></tr>`;
  }).join("");
  const selected = context.memoryAgent;
  const cardData = context.agentData?.get(selected);
  return `<header class="settings-table-title"><h3>Agents</h3><button type="button" data-action="agent-add">Add agent</button></header><div class="agent-model-table-wrap"><table class="agent-model-table"><thead><tr>${["Agent","Effort","Tools","Skills","Private","Memory","Instructions",""].map(label=>`<th>${label}</th>`).join("")}</tr></thead><tbody>${rows}</tbody></table></div>${selected ? renderAgentMemory({...context,selectedAgent:selected,memoryFacts:cardData?.facts,shareableNotes:cardData?.notes || []}) : ""}`;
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
  "settings-discard", "agent-tab", "agent-add", "agent-add-cancel", "agent-add-confirm", "agent-table-memory", "agent-card-duplicate", "agent-card-delete", "agent-card-toggle", "agent-card-choice", "profile-memory-note-toggle", "create-profile",
  "switch-profile", "rename-profile", "remove-agent-memory", "move-agent-memory",
]);
