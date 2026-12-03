let html, attr, store, errors, subhead, expanded;

function profileAgentID(agent) {
  const name = String(agent?.name || agent || "").trim().toLowerCase();
  return name === "agent_b" ? name : name.replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");
}

export function renderProfilesPage(context) {
  ({ html, attr, store, errors, subhead, expanded = new Set() } = context);
  const activeSession = store.sessions?.[store.active];
  const notes = String(activeSession?.agent_memory_content || "").split(/\r?\n/).map((line) => line.trim()).filter((line) => line.startsWith("- ")).map((line) => line.slice(2));
  const legacyRows = notes.map((raw, index) => {
    const date = /^\d{4}-\d{2}-\d{2}/.exec(raw)?.[0] || "—";
    const tail = /\[([^\]]+)\]\s*$/.exec(raw)?.[1] || "";
    const kind = /scope:\s*([^,]+)/.exec(tail)?.[1]?.trim() || "note";
    const note = raw.replace(/^\d{4}-\d{2}-\d{2}\s*/, "").replace(/\s*\[[^\]]+\]\s*$/, "");
    const open = expanded.has(`profile-memory-note:${index}`);
    return `<tr class="profile-memory-note ${open ? "open" : ""}"><td>${html(date)}</td><td>${html(kind)}</td><td><button type="button" class="memory-note-text" data-action="profile-memory-note-toggle" data-id="${index}" title="${attr(note)}">${html(note)}</button></td><td>${removeMemoryButton(raw)}</td></tr>`;
  }).join("");
  const facts = context.memoryFacts;
  const shareable = context.shareableNotes || [];
  const moveIndex = new Map(shareable.map((note, index) => [note.reference, index]));
  const memoryRows = Array.isArray(facts) ? groupedFacts(facts, moveIndex) : legacyRows;
  const moveRows = Array.isArray(facts) ? "" : shareable.map(({ agent_id, line }, index) => {
    const date = /^- (\d{4}-\d{2}-\d{2})/.exec(line)?.[1] || "—";
    const note = line.replace(/^- (?:\d{4}-\d{2}-\d{2}\s+)?/, "").replace(/\s*\[[^\]]+\]\s*$/, "");
    const name = agent_id ? store.config?.agents?.find((item) => profileAgentID(item) === agent_id)?.name || agent_id : store.profiles?.active || "Current profile";
    return `<tr class="profile-memory-move"><td>${html(date)}</td><td>${html(name)}</td><td>${html(note)}</td><td>${moveMemoryButton(index)}</td></tr>`;
  }).join("");
  const memoryOpen = expanded.has("profile-memory");
  const memory = `<div class="profile-memory-block"><div class="setting-row profile-memory-row"><label>memory</label><div><span>${facts?.length ?? notes.length}</span><button type="button" data-action="profile-memory-toggle" aria-expanded="${memoryOpen}">${memoryOpen ? "Close" : "Open"}</button></div></div><table class="profile-memory-table" ${memoryOpen ? "" : "hidden"}><thead><tr><th>Date</th><th>Scope</th><th>Fact</th><th>${moveRows ? "Action" : "Remove"}</th></tr></thead><tbody>${memoryRows}${moveRows}</tbody></table></div>`;
  const agentID = context.selectedAgent || activeSession?.agent_id || profileAgentID(store.config?.agents?.[0]);
  const agent = (store.config?.agents || []).find((item) => profileAgentID(item) === agentID) || {};
  const enabled = agent.skills || {};
  const skillsOn = (store.skills || []).filter((skill) => skill.valid && (enabled[skill.name]?.enabled ?? skill.enabled)).length;
  const skills = `<div class="setting-row profile-skills-row"><label>skills</label><div><span>${skillsOn} on</span><button type="button" data-action="settings-section" data-id="skills" data-skill-profile="${attr(agentID)}">Open Skills</button></div></div>`;
  return `${subhead("Agent profiles")}<div data-adopt="agents-panel"></div>${skills}${memory}`;
}

function moveMemoryButton(index) {
  return index === undefined ? "" : `<button type="button" data-action="move-agent-memory" data-id="${index}">Move to shared</button>`;
}

function removeMemoryButton(id, reference = false) {
  return `<button type="button" data-action="remove-agent-memory" data-id="${attr(id)}" ${reference ? 'data-reference="true"' : ""} data-confirm="this memory note">Remove</button>`;
}

function groupedFacts(facts, moveIndex) {
  const groups = new Map();
  const labels = { shared: "Shared", profile: "Profile", private: "Private", folder: "Folder" };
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
      const remove = reference ? removeMemoryButton(reference, true) : "";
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
  "profile-memory-toggle", "profile-memory-note-toggle", "create-profile",
  "switch-profile", "rename-profile", "remove-agent-memory", "move-agent-memory",
]);
