import { agentKey, modelChoice } from "./panel-lifetime.js";
import { patternGroup } from "./settings-pattern.js";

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
    const count = Array.isArray(cardData.facts) ? cardData.facts.length + (cardData.recordCount || 0) : null;
    const notes = cardData.memoryError ? "Unavailable" : count === null ? "…" : `${count} ${count === 1 ? "note" : "notes"}`;
    const toggle = (field, label, saved) => {
      const on = !!value(field, saved);
      return `<button type="button" role="switch" aria-label="${label}" aria-checked="${on}" class="switch ${on ? "on" : ""}" data-action="agent-card-toggle" data-id="${attr(id)}" data-field="${field}" data-value="${!on}" ${store.replay || (field==="private" && builtIn) ? "disabled" : ""}></button>`;
    };
    const tools = (Array.isArray(store.tools) ? store.tools : Object.values(store.tools || {})).map(tool => tool.name).filter(Boolean);
    const names = [...new Set([...tools, ...(agent.toolset || [])])];
    const selectedTools = value("tools",agent.toolset || []);
    const toolMenu = `<button type="button" data-action="setting-menu-toggle" data-id="${attr(id)}-tools" data-agent-field="tools" data-agent-id="${attr(id)}" aria-label="Tools" aria-expanded="false">${selectedTools.length===names.length?"all ":""}${selectedTools.length} ▾</button><div class="setting-menu shell-menu agent-capability-menu" hidden>${names.map(name=>`<label><input type="checkbox" data-agent-tool="${attr(name)}" data-agent-id="${attr(id)}" ${selectedTools.includes(name)?"checked":""} ${disabled?"disabled":""}>${html(name)}</label>`).join("")}</div>`;
    const skills = Object.entries(Object.fromEntries([...(store.skills || []).map(skill=>[skill.name,skill]),...Object.entries(agent.skills || {})])).map(([name, skill]) => `<div>${html(name)} <button type="button" role="switch" aria-label="${attr(name)}" aria-checked="${context.pendingValue(`${id}:skill:${name}`,skill.enabled !== false)}" class="switch ${context.pendingValue(`${id}:skill:${name}`,skill.enabled !== false) ? "on" : ""}" data-action="skill-toggle" data-agent-id="${attr(id)}" data-id="${attr(name)}" data-value="${!context.pendingValue(`${id}:skill:${name}`,skill.enabled !== false)}"></button><button type="button" data-action="capture-pause" data-agent-id="${attr(id)}" data-id="${attr(name)}" data-value="${!context.pendingValue(`${id}:capture-pause:${name}`,!!skill.capture_paused)}">${context.pendingValue(`${id}:capture-pause:${name}`,!!skill.capture_paused)?"Resume learning":"Pause learning"}</button></div>`).join("");
    const skillCount = Object.entries(Object.fromEntries([...(store.skills || []).map(skill=>[skill.name,skill]),...Object.entries(agent.skills || {})])).filter(([name,skill])=>context.pendingValue(`${id}:skill:${name}`,skill.enabled!==false)).length;
    const skillMenu = `<button type="button" data-action="setting-menu-toggle" data-id="${attr(id)}-skills" data-agent-skills="${attr(id)}" data-agent-field="skills_disabled" data-agent-id="${attr(id)}" aria-label="Skills" aria-expanded="false">${value("skills_disabled",agent.skills_disabled)?"off":`on · ${skillCount}`} ▾</button><div class="setting-menu shell-menu agent-capability-menu" hidden><div>Disable skills ${toggle("skills_disabled","Disable skills",agent.skills_disabled)}</div>${skills}</div>`;
    const row = context.row;
    const name = builtIn ? `<strong>${html(agent.name)}</strong>` : `<input aria-label="Name" class="setting-input" ${data("name")} value="${attr(value("name",agent.name))}" ${disabled ? "disabled" : ""}>`;
    return `<section class="settings-pattern-card agent-settings-card" data-agent-card="${attr(id)}"><header class="agent-settings-header">${name}${builtIn?"":`<button type="button" data-action="agent-card-delete" data-id="${attr(id)}" aria-label="Remove ${attr(agent.name)}">Remove</button>`}</header>
      ${row("Default model",defaultModel(agent,id,value,data))}${row("Tools",toolMenu)}${row("Skills",skillMenu)}${row("Private",toggle("private","Private",agent.private))}
      ${row("Memory",`<span>${notes}</span><button type="button" data-action="agent-table-memory" data-id="${attr(id)}">View</button>`)}
      ${row("Instructions",builtIn ? `<span class="setting-value">Shipped opening instructions</span>` : `<textarea aria-label="Instructions" rows="2" class="setting-input" ${data("prompt")} ${disabled?"disabled":""}>${html(value("prompt",agent.prompt || ""))}</textarea>`)}</section>`;
  }).join("");
  const selected = context.memoryAgent;
  const cardData = context.agentData?.get(selected);
  return patternGroup("Agents",rows, '<button type="button" data-action="agent-add">Add agent</button>')+ (selected ? renderAgentMemory({...context,selectedAgent:selected,memoryFacts:cardData?.facts,shareableNotes:cardData?.notes || [],records:cardData?.records || [],memoryError:cardData?.memoryError}) : "");
}

// item 3bz: every model is listed; picking one makes it the default of the agent
function defaultModel(agent, id, value, data) {
  const connections = Array.isArray(store.connections) ? store.connections : store.config?.connections || [];
  const chosen = value("default_model", agent.model_assignment?.connection_id || "");
  const none = connections.some(connection => connection.id === chosen) ? "" : `<option value="" selected>no model</option>`;
  return `<select aria-label="Default model" class="setting-input" ${data("default_model")} ${store.replay ? "disabled" : ""}>${none}${connections.map(connection => `<option value="${attr(connection.id)}" ${connection.id === chosen ? "selected" : ""}>${html(modelChoice(connection).name || connection.id)}</option>`).join("")}</select>`;
}

function renderAgentMemory(context) {
  const facts = context.memoryFacts;
  const moveIndex = new Map((context.shareableNotes || []).map((note, index) => [note.reference, index]));
  if (errors.has("profiles")) return `<div class="alarm" role="alert">${html(errors.get("profiles"))}</div>`;
  if (context.memoryError) return `<div class="alarm" role="alert">${html(context.memoryError)}</div>`;
  if (!Array.isArray(facts)) return '<div class="settings-note" role="status">Loading memory…</div>';
  if (!facts.length && !context.records.length) return '<div class="settings-note">No memory for this agent.</div>';
  const records = context.records.length ? '<tr class="memory-subject"><th scope="rowgroup" colspan="4">Stored records</th></tr>' +
    context.records.map(record => {
      const date = record.date && !record.date.startsWith("0001-") ? new Date(record.date).toLocaleString() : "—";
      const text = record.issue || record.text || "";
      const suffix = record.more ? "…" : "";
      return `<tr class="profile-memory-note"><td>${html(date)}</td><td>Agent owned</td><td><strong>${html(record.name)}</strong> ${html(text + suffix)}</td><td>${removeMemoryButton(record.reference, context.selectedAgent)}</td></tr>`;
    }).join("") : "";
  return `<div class="profile-memory-block"><table class="profile-memory-table"><thead><tr><th>Date</th><th>Scope</th><th>Fact</th><th>Actions</th></tr></thead><tbody>${groupedFacts(facts, moveIndex, context.selectedAgent)}${records}</tbody></table></div>`;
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
