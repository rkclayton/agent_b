import { agentKey } from "./panel-lifetime.js";

let html, attr, store, errors, expanded;

export function renderProfilesPage(context) {
  ({ html, attr, store, errors, expanded = new Set() } = context);
  const tabs = `<nav class="agent-tabs" aria-label="Agent sections">${[["overview", "Overview"], ["skills", "Skills & Tools"], ["memory", "Memory"]].map(([id, title]) => `<button type="button" data-action="agent-tab" data-id="${id}" aria-current="${id === context.agentTab ? "page" : "false"}" class="${id === context.agentTab ? "selected" : ""}">${title}</button>`).join("")}</nav>`;
  const panel = `<div data-adopt="agents-panel"></div>`;
  if (context.agentTab === "skills") return tabs + panel + context.renderSkills();
  if (context.agentTab === "memory") return tabs + panel + renderAgentMemory(context);
  const agentID = context.selectedAgent;
  const agent = (store.config?.agents || []).find((item) => agentKey(item) === agentID);
  if (!agent) return tabs + panel;
  const enabled = agent.skills || {};
  const skillsOn = (store.skills || []).filter((skill) => skill.valid && (enabled[skill.name]?.enabled ?? skill.enabled)).length;
  const skills = `<div class="setting-row profile-skills-row"><label>skills</label><div><span>${skillsOn} on</span><button type="button" data-action="settings-section" data-id="skills" data-skill-profile="${attr(agentID)}">Open Skills</button></div></div>`;
  return tabs + panel + skills;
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
  "agent-tab", "profile-memory-note-toggle", "create-profile",
  "switch-profile", "rename-profile", "remove-agent-memory", "move-agent-memory",
]);
