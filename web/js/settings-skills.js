import { actionTable } from "./settings-action-table.js";
import { agentKey } from "./panel-lifetime.js";
import { patternGroup, patternListRow } from "./settings-pattern.js";

export const skillActions = actionTable([
  "skill-toggle", "capture-pause", "skill-add-pick", "skill-add-confirm", "skill-add-cancel", "skill-remove", "owned-delete", "owned-share",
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

export function renderAgentSkillMenu({ id, agent, cardData, context, master, html, attr }) {
  const catalog = new Map((context.store.skills || []).map(skill => [skill.name, skill]));
  for (const [name, setting] of Object.entries(agent.skills || {})) {
    if (!name.startsWith(ownedPrefix)) catalog.set(name, { ...catalog.get(name), ...setting, name });
  }
  const own = (cardData.owned || []).map(skill => ({ ...skill, key: ownedPrefix + skill.name, owned: true }));
  const user = [], included = [];
  for (const skill of catalog.values()) (skill.included ? included : user).push({ ...skill, key: skill.name });
  const selected = skill => context.pendingValue(`${id}:skill:${skill.key}`, agent.skills?.[skill.key]?.enabled ?? skill.enabled !== false);
  const rows = group => group.map(skill => {
    const on = selected(skill);
    const paused = context.pendingValue(`${id}:capture-pause:${skill.key}`, !!skill.capture_paused);
    const data = `data-agent-id="${attr(id)}" data-id="${attr(skill.key)}"`;
    const pause = skill.owned || skill.capture_kind ? "" : `<button type="button" data-action="capture-pause" ${data} data-value="${!paused}">${paused ? "Resume learning" : "Pause learning"}</button>`;
    const detail = [captureDestination(skill), skill.capture_error, skill.valid === false && skill.reason].filter(Boolean).join(" · ");
    return `<div class="setting-origin-skill"><span>${html(skill.name)}${detail ? `<small class="setting-skill-detail">${html(detail)}</small>` : ""}</span><button type="button" role="switch" aria-label="${attr(skill.name)}" aria-checked="${on}" class="switch ${on ? "on" : ""}" data-action="skill-toggle" ${data} data-value="${!on}" ${skill.owned ? 'data-owned="true"' : ""} ${context.store.replay || skill.valid === false ? "disabled" : ""}></button>${pause}</div>`;
  }).join("");
  const group = (label, items) => items.length ? originHeading(label, html) + rows(items) : "";
  const issue = cardData.ownedError ? `<p class="alarm" role="alert">${html(cardData.ownedError)}</p>` : "";
  const contents = group(`Written by ${agent.name}`, own) + issue + group("Added by you", user) + group("Included", included);
  const total = [...own, ...user, ...included].filter(selected).length;
  const off = context.pendingValue(`${id}:agent:skills_disabled`, agent.skills_disabled);
  return `<button type="button" data-action="setting-menu-toggle" data-id="${attr(id)}-skills" data-agent-skills="${attr(id)}" data-agent-field="skills_disabled" data-agent-id="${attr(id)}" aria-label="Skills" aria-expanded="false">${off ? "off" : `on · ${total}`} ▾</button><div class="setting-menu shell-menu agent-capability-menu agent-skill-menu" hidden><div>Disable skills ${master}</div>${contents}</div>`;
}

// Skills a person added, the skills an agent wrote for itself, and adding a folder of them.
// Shipped skills are switched on and off in each agent's Skills menu and cannot be removed.
export function renderSkillsGroup({ html, attr, store, errors, errorMarkup, agentData, skillPreview }) {
  const off = store.replay ? "disabled" : "";
  const added = (store.skills || []).filter(skill => !skill.included).map(skill => {
    const flow = skill.capture ? `Capture flow · ${skill.capture_folder || "phone only"}` : "";
    const detail = [skill.description || skill.reason, flow, captureDestination(skill), skill.capture_error, ...(skill.warnings || [])].filter(Boolean).map(html).join(" · ");
    return patternListRow(html(skill.name || "Invalid skill"), detail, skill.included ? "" : `<button type="button" data-action="skill-remove" data-id="${attr(skill.name)}" data-confirm="skill ${attr(skill.name)}" ${off}>Remove</button>`, `data-skill="${attr(skill.name)}"`);
  }).join("");
  const owned = (store.config?.agents || []).map(agent => {
    const id = agentKey(agent), saved = agentData?.get(id);
    const rows = (saved?.owned || []).map(skill => {
      const data = `data-agent-id="${attr(id)}" data-id="${attr(skill.name)}" ${off}`;
      return patternListRow(html(skill.name), html(skill.description || ""), `<button type="button" data-action="owned-share" ${data}>Move to shared</button><button type="button" data-action="owned-delete" data-confirm="skill ${attr(skill.name)}" ${data}>Delete</button>`, `data-owned-skill="${attr(skill.name)}"`);
    }).join("");
    const issue = saved?.ownedError ? errorMarkup(saved.ownedError, "owned-skills") : "";
    return (rows ? originHeading(`Written by ${agent.name}`, html) + rows : "") + issue;
  }).join("");
  const included = (store.skills || []).filter(skill => skill.included);
  const includedLine = included.length ? `<div class="setting-origin setting-origin-included"><span>Included with agent_b</span><span>${included.length}</span></div>` : "";
  const includedIssues = included.filter(skill => skill.valid === false).map(skill => errorMarkup(skill.reason || "An included skill could not be read.", "skills")).join("");
  const problems = ["skills", "owned-skills"].filter(key => errors.has(key)).map(key => errorMarkup(errors.get(key), key)).join("");
  const body = problems + (skillPreview ? preview(skillPreview.rows || [], html, attr) : "") +
    owned + (added ? originHeading("Added by you", html) + added : "") + includedLine + includedIssues;
  return patternGroup("Skills", body || '<p class="settings-pattern-empty">No added skills</p>', `<button type="button" data-action="skill-add-pick" ${off}>Add skill folder</button>`);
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
