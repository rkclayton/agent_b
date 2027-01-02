import { skillDocument } from "./settings-skill-view.js";
import { actionTable } from "./settings-action-table.js";
import { agentKey } from "./panel-lifetime.js";
import { capabilityRow, capabilitySwitch, patternGroup, patternListRow } from "./settings-pattern.js";

export const skillActions = actionTable([
  "document-open", "document-edit", "document-cancel", "document-back", "document-file", "document-folder", "document-reset", "document-version", "document-restore",
  "skill-toggle", "skill-agents", "capture-pause", "skill-add-pick", "skill-add-confirm", "skill-add-cancel", "skill-remove", "owned-delete", "owned-share",
  "code-install", "code-verify", "image-test", "image-timeout-learn", "image-use-automatic",
]);

const ownedPrefix = "owned/";

function originHeading(label, html) {
  return `<h4 class="setting-origin">${html(label)}</h4>`;
}

function captureDestination(skill) {
  const kind = skill.capture_kind;
  if (kind?.destination?.kind === "api") {
    return `Sends to ${kind.destination.service}${skill.capture_service_host ? ` (${skill.capture_service_host})` : ""}`;
  }
  return kind?.destination ? `Sends to ${kind.destination.folder || `Captures/${kind.destination.name}`}` : "";
}

function savedSkill(skill, agent, store) {
  const setting = (agent.skills ?? store.config?.skills)?.[skill.key];
  if (setting) return !!setting.enabled;
  if (skill.owned) return true;
  if (agent === store.config?.agents?.[0] && skill.enabled != null) return skill.enabled;
  return skill.valid !== false && !skill.capture_kind;
}

function skillEnabled(skill, agent, context) {
  const saved = savedSkill(skill, agent, context.store);
  return context.pendingValue?.(`${agentKey(agent)}:skill:${skill.key}`, saved) ?? saved;
}

function renderSkillRow(skill, agent, context, actions = "", attributes = "") {
  const { attr, store } = context;
  const id = agentKey(agent);
  const on = skillEnabled(skill, agent, context);
  const setting = agent.skills?.[skill.key];
  const paused = context.pendingValue(`${id}:capture-pause:${skill.key}`, !!(setting?.capture_paused ?? skill.capture_paused));
  const data = `data-agent-id="${attr(id)}" data-id="${attr(skill.key)}"`;
  const unavailable = store.replay || skill.valid === false || context.pendingValue(`${id}:agent:skills_disabled`, agent.skills_disabled);
  const watch = !skill.owned && skill.capture && skill.capture_folder;
  const pause = watch ? `<button type="button" data-action="capture-pause" ${data} data-value="${!paused}" title="${attr(skill.capture_folder)}" ${unavailable ? "disabled" : ""}>${paused ? "Resume watching" : "Pause watching"}</button>` : "";
  const description = [captureDestination(skill), skill.description, skill.capture_error, skill.valid === false && skill.reason, ...(skill.warnings || [])].filter(Boolean).join(" · ");
  const name = skill.name || "Invalid skill";
  const control = capabilitySwitch(name, on, `data-action="skill-toggle" ${data} data-value="${!on}" data-saved="${savedSkill(skill, agent, store)}" ${skill.owned ? 'data-owned="true"' : ""}`, attr, unavailable);
  return capabilityRow({ name, description, control, actions: pause + actions, attributes }, context);
}

export function renderAgentSkillMenu({ id, agent, cardData, context, master, html, attr }) {
  const catalog = new Map((context.store.skills || []).map(skill => [skill.name, skill]));
  for (const [name, setting] of Object.entries(agent.skills || {})) {
    if (!name.startsWith(ownedPrefix)) catalog.set(name, { ...catalog.get(name), ...setting, name });
  }
  const own = (cardData.owned || []).map(skill => ({ ...skill, key: ownedPrefix + skill.name, owned: true }));
  const user = [], included = [];
  for (const skill of catalog.values()) (skill.included ? included : user).push({ ...skill, key: skill.name });
  const group = (label, items) => items.length ? originHeading(label, html) + items.map(skill => renderSkillRow(skill, agent, context)).join("") : "";
  const issue = cardData.ownedError ? `<p class="alarm" role="alert">${html(cardData.ownedError)}</p>` : "";
  const contents = group(`Written by ${agent.name}`, own) + issue + group("Added by you", user) + group("Included", included);
  const total = [...own, ...user, ...included].filter(skill => skillEnabled(skill, agent, context)).length;
  const off = context.pendingValue(`${id}:agent:skills_disabled`, agent.skills_disabled);
  return `<button type="button" data-action="setting-menu-toggle" data-id="${attr(id)}-skills" data-agent-skills="${attr(id)}" data-agent-field="skills_disabled" data-agent-id="${attr(id)}" aria-label="Skills" aria-expanded="false">${off ? "off" : `on · ${total}`} ▾</button><div class="setting-menu shell-menu agent-capability-menu agent-skill-menu" hidden>${capabilityRow({ name: "Disable skills", control: master }, context)}${contents}</div>`;
}

function skillAssignments(skill, agents, context) {
  const { attr, html, store } = context;
  const names = [];
  const choices = agents.map(agent => {
    const id = agentKey(agent);
    const enabled = skillEnabled(skill, agent, context);
    const checked = enabled && !agent.skills_disabled && skill.valid !== false;
    if (checked) names.push(agent.name);
    const data = `data-agent-id="${attr(id)}" data-id="${attr(skill.key)}"`;
    const disabled = store.replay || agent.skills_disabled || skill.valid === false;
    const paused = context.pendingValue?.(`${id}:capture-pause:${skill.key}`, !!(agent.skills?.[skill.key]?.capture_paused ?? skill.capture_paused));
    const pause = !skill.owned && skill.capture && skill.capture_folder ? `<button type="button" data-action="capture-pause" ${data} data-value="${!paused}" ${disabled ? "disabled" : ""}>${paused ? "Resume watching" : "Pause watching"}</button>` : "";
    return `<label><input type="checkbox" data-action="skill-toggle" ${data} data-value="${!enabled}" data-saved="${savedSkill(skill, agent, store)}" ${checked ? "checked" : ""} ${disabled ? "disabled" : ""}>${html(agent.name)}${agent.skills_disabled ? " · Skills off" : ""}</label>${pause}`;
  }).join("");
  const summary = names.length ? names.join(", ") : "None";
  const id = skill.owned ? `${agentKey(agents[0])}:${skill.key}` : skill.key;
  return `<div class="skill-assignments"><button type="button" data-action="skill-agents" data-id="skill:${attr(id)}" aria-label="On for · ${attr(skill.name)}" title="${attr(summary)}" aria-expanded="false" ${!choices ? "disabled" : ""}><span>${html(summary)}</span> ▾</button><div class="setting-menu shell-menu agent-capability-menu" hidden>${choices}</div></div>`;
}

export function renderSkillsGroup(context) {
  const { html, attr, store, errors, errorMarkup, agentData, skillPreview } = context;
  const off = store.replay ? "disabled" : "";
  const agents = store.config?.agents || [];
  const view = context.skillDocument;
  if (view) {
    const owner = agents.find(agent => agentKey(agent) === view.owner);
    const list = owner ? agentData?.get(view.owner)?.owned : store.skills;
    const skill = list?.find(item => (item.folder || item.name) === view.name);
    const on = skill && (owner ? [owner] : agents).filter(agent => !agent.skills_disabled && skill.valid !== false && skillEnabled({ ...skill, owned: !!owner, key: (owner ? ownedPrefix : "") + skill.name }, agent, context)).map(agent => agent.name).join(", ");
    return skillDocument(view, context, skill, owner, on);
  }
  const row = (skill, owner) => {
    const name = skill.name || "Invalid skill";
    const key = owner ? ownedPrefix + name : name;
    const data = `data-id="${attr(name)}"`;
    const owned = owner ? `data-agent-id="${attr(agentKey(owner))}" ${data} ${off}` : "";
    const actions = owner ? `<button type="button" data-action="owned-share" ${owned}>Move to shared</button><button type="button" data-action="owned-delete" data-confirm="skill ${attr(name)}" ${owned}>Delete</button>`
      : skill.included ? "" : `<button type="button" data-action="skill-remove" ${data} data-confirm="skill ${attr(name)}" ${off}>Remove</button>`;
    const flow = skill.capture ? `Workflow · ${skill.capture_folder || "phone only"}` : "";
    const description = [captureDestination({ ...skill, capture_service_host: '' }), skill.description, flow, skill.capture_error, skill.valid === false && skill.reason, ...(skill.warnings || [])].filter(Boolean).join(" · ");
    const control = skillAssignments({ ...skill, key, owned: !!owner }, owner ? [owner] : agents, context);
    return `<div class="settings-capability-row" role="row" data-${owner ? "owned-" : ""}skill="${attr(name)}"><div role="cell" class="skill-title"><button type="button" data-action="document-open" data-id="${attr(skill.folder || name)}" data-agent-id="${owner ? attr(agentKey(owner)) : ""}" ${off}>${html(name)}</button></div><div role="cell" class="skill-description" title="${attr(description)}">${html(description)}</div><div role="cell" class="skill-actions">${actions}</div><div role="cell" class="skill-target">${control}</div></div>`;
  };
  const owned = agents.map(agent => {
    const saved = agentData?.get(agentKey(agent));
    if (saved?.ownedError) return errorMarkup(saved.ownedError, "owned-skills");
    return saved?.owned?.length ? originHeading(`Written by ${agent.name}`, html) + saved.owned.map(skill => row(skill, agent)).join("") : "";
  }).join("");
  const loading = !store.replay && agents.some(agent => agentData && !agentData.has(agentKey(agent)));
  const shared = store.skills || [];
  const added = shared.filter(skill => !skill.included).map(skill => row(skill)).join("");
  const included = shared.filter(skill => skill.included).map(skill => row(skill)).join("");
  const problems = ["skills", "owned-skills"].filter(key => errors.has(key)).map(key => errorMarkup(errors.get(key), key)).join("");
  const table = `<div class="skill-directory" role="table" aria-label="Skills">
    <div class="skill-columns" role="row"><span role="columnheader">Name</span><span role="columnheader">Description</span><span role="columnheader">Actions</span><span role="columnheader">On for</span></div>
    ${owned || originHeading("Written by an agent", html) + `<p class="settings-pattern-empty">${loading ? "Loading…" : "No agent has written a skill yet."}</p>`}
    ${originHeading("Added by you", html)}${added || '<p class="settings-pattern-empty">No added skills</p>'}
    ${originHeading("Included with agent_b", html)}${included}</div>`;
  return patternGroup("Skills", problems + (skillPreview ? preview(skillPreview.rows || [], html, attr) : "") + table, `<button type="button" data-action="skill-add-pick" ${off}>Add skill folder</button>`);
}

function preview(items, html, attr) {
  const rows = items.map(item => {
    const outcome = item.shipped ? "included; cannot replace" : item.existing ? "Replace" : "";
    const detail = [item.description || item.reason || "invalid", item.files ? `${item.files} ${item.files === 1 ? "file" : "files"}` : "", outcome].filter(Boolean).map(html).join(" · ");
    const pick = item.valid ? `<input type="checkbox" aria-label="Add ${attr(item.name)}" data-skill-preview-id="${attr(item.id)}" ${item.included !== false && !item.shipped ? "checked" : ""} ${item.shipped ? "disabled" : ""}>` : "";
    return patternListRow(html(item.name), detail, pick);
  }).join("");
  const confirm = items.some(item => item.valid && !item.shipped) ? '<button type="button" data-action="skill-add-confirm">Add selected</button>' : "";
  return `<div class="skill-add-preview">${rows}<div class="settings-actions">${confirm}<button type="button" data-action="skill-add-cancel">Cancel</button></div></div>`;
}

const languages = { go: "Go", python: "Python", typescript: "TypeScript / JavaScript", rust: "Rust", csharp: "C#" };
const states = { found: "Found", missing: "Missing", missing_prerequisite: "Needs setup", installing: "Installing", checking: "Checking", ready: "Ready", install_failed: "Install failed", verification_failed: "Verification failed" };

export const savedServerCommand = row => ({ path: row.command?.[0] || "", args: JSON.stringify(row.command?.slice(1) || []) });

export function readServerCommand({ path, args }) {
  let list;
  try { list = JSON.parse(args.trim() || "[]"); } catch { /* answered below */ }
  if (!path.trim() || !Array.isArray(list) || list.some(value => typeof value !== "string")) throw new Error('Enter a program, and its arguments as a list: ["--stdio"]');
  return [path.trim(), ...list];
}

export function renderLanguageServers({ html, attr, store, errors, errorMarkup, pendingValue, languageSetup = {} }) {
  const rows = (languageSetup.rows || []).map(row => {
    const id = attr(row.language), name = html(languages[row.language] || row.language), field = `language_server_${row.language}`;
    const busy = row.state === "installing" || row.state === "checking";
    const install = row.can_install && ["missing", "install_failed", "missing_prerequisite"].includes(row.state);
    const button = busy ? '<progress aria-label="Language server setup"></progress>'
      : `<button type="button" data-action="${install ? "code-install" : "code-verify"}" data-id="${id}" ${store.replay || row.state === "missing_prerequisite" ? "disabled" : ""}>${!install ? "Recheck" : row.state === "install_failed" ? "Retry" : "Install"}</button>`;
    const command = pendingValue(field, savedServerCommand(row));
    const input = (part, label) => `<label>${label} <input class="setting-input" data-language-server="${id}" data-part="${part}" aria-label="${name} ${label.toLowerCase()}" value="${attr(command[part])}" ${store.replay ? "disabled" : ""}></label>`;
    return `<div class="code-server" title="${attr([row.project, row.identity].filter(Boolean).join(" · "))}">${patternListRow(name, html([states[row.state] || row.state, row.detail].filter(Boolean).join(" · ")), button)}
      <div class="code-server-command">${input("path", "Program")}${input("args", "Arguments")}</div>${errors.has(field) ? errorMarkup(errors.get(field), field) : ""}</div>`;
  }).join("");
  const empty = languageSetup.error || "Open a chat in a folder with source code";
  return patternGroup("Language servers", rows || `<p class="settings-pattern-empty" ${languageSetup.error ? 'role="alert"' : ""}>${html(empty)}</p>`);
}
