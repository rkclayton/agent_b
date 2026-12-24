import { actionTable } from "./settings-action-table.js";
import { agentKey } from "./panel-lifetime.js";
import { patternGroup, patternListRow } from "./settings-pattern.js";

export const skillActions = actionTable([
  "skill-toggle", "capture-pause", "skill-add-pick", "skill-add-confirm", "skill-add-cancel", "skill-remove", "owned-delete", "owned-share",
  "code-install", "code-verify", "image-test", "image-timeout-learn", "image-use-automatic",
]);

// Skills a person added, the skills an agent wrote for itself, and adding a folder of them.
// Shipped skills are switched on and off in each agent's Skills menu and cannot be removed.
export function renderSkillsGroup({ html, attr, store, errors, errorMarkup, agentData, skillPreview }) {
  const off = store.replay ? "disabled" : "";
  const added = (store.skills || []).filter(skill => !skill.included || !skill.valid).map(skill => {
    const flow = skill.capture ? `Capture flow · ${skill.capture_folder || "phone only"}` : "";
    const detail = [skill.description || skill.reason, flow, skill.capture_error, ...(skill.warnings || [])].filter(Boolean).map(html).join(" · ");
    return patternListRow(html(skill.name || "Invalid skill"), detail, skill.included ? "" : `<button type="button" data-action="skill-remove" data-id="${attr(skill.name)}" data-confirm="skill ${attr(skill.name)}" ${off}>Remove</button>`, `data-skill="${attr(skill.name)}"`);
  }).join("");
  const owned = (store.config?.agents || []).flatMap(agent => (agentData?.get(agentKey(agent))?.owned || []).map(skill => {
    const data = `data-agent-id="${attr(agentKey(agent))}" data-id="${attr(skill.name)}" ${off}`;
    return patternListRow(html(skill.name), `Written by ${html(agent.name)}`, `<button type="button" data-action="owned-share" ${data}>Move to shared</button><button type="button" data-action="owned-delete" data-confirm="skill ${attr(skill.name)}" ${data}>Delete</button>`, `data-owned-skill="${attr(skill.name)}"`);
  })).join("");
  const problems = ["skills", "owned-skills"].filter(key => errors.has(key)).map(key => errorMarkup(errors.get(key), key)).join("");
  const body = problems + (skillPreview ? preview(skillPreview.rows || [], html, attr) : "") + added + owned;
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
