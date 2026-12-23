import { agentKey } from "./panel-lifetime.js";
import { imageReadiness, imageReadinessText, renderImageRouting } from "./settings-connections.js";

let html, attr, store, expanded;

const toolLabels = {
  agent_skill: ["Manage own skills", "Write and remove this agent's skills or propose instructions"],
  read_file: ["Read files", "Read text and file contents"],
  list_dir: ["List folders", "See files and folders"],
  write_file: ["Write files", "Save new content to a file"],
  edit_file: ["Edit files", "Change a specific part of a file"],
  search: ["Search files", "Find named files or matching text"],
  shell: ["Run commands", "Run a command in the chat folder"],
  remember: ["Remember", "Save a note for later"],
  recall: ["Recall", "Read saved notes"],
  fetch_url: ["Open a web page", "Read a page or download a resource"],
  web_search: ["Search the web", "Find sources online"],
  run_script: ["Run scripts", "Run a script in the chat folder"],
  call_service: ["Call a service", "Use a configured service"],
  delegate: ["Delegate", "Ask a helper to take a task"],
  cronjob: ["Schedule work", "Run a task at a set time"],
  image: ["Image", "Generate or edit images"],
  todo: ["Task list", "Track work within the chat"],
  ask: ["Ask", "Ask you for a decision"],
  process: ["Background process", "Start or observe a background command"],
  code: ["Navigate code", "Find definitions and references"],
  visualization: ["Visualize", "Turn results into a chart"],
};

function capabilityRow(context, { kind, name, purpose, detail, enabled, locked, selected, actions = "", status = "", flow = "" }) {
  const id = `${kind}:${name}`;
  const writeKey = `${selected}:${id}`;
  enabled = context.pendingValue?.(writeKey, enabled) ?? enabled;
  const busy = context.capabilityWrites?.has(writeKey);
  const label = (kind === "tool" ? toolLabels[name]?.[0] : name) || name || "Invalid skill";
  const error = context.errors?.get(writeKey);
  const title = `<strong>${html(label)}</strong>`;
  return `<div class="agent-capability-row" data-capability-id="${attr(id)}"><div class="capability-main"><div class="capability-title">${title}${status}</div><span class="capability-purpose">${html(purpose)}</span>${locked ? `<span class="capability-restriction">${html(locked)}</span>` : ""}</div>
    <button type="button" role="switch" class="switch ${enabled ? "on" : ""}" aria-label="${attr(label)}" aria-checked="${Boolean(enabled)}" data-action="${kind}-toggle" data-id="${attr(name)}" data-agent-id="${attr(selected)}" data-value="${!enabled}" ${locked || busy ? "disabled" : ""} ${locked ? `title="${attr(locked)}"` : ""}></button>
    ${flow}${detail ? `<div class="capability-detail">${detail}${actions}</div>` : ""}${error ? context.errorMarkup(error, writeKey) : ""}</div>`;
}

export function renderSkillsPage(context) {
  ({ html, attr, store, expanded = new Set() } = context);
  const agents = store.config?.agents || [];
  const selected = context.selectedAgent || agentKey(agents[0]);
  const agent = agents.find((item) => agentKey(item) === selected) || agents[0] || {};
  const settings = agent.skills || {};
  const masterKey = `${selected}:skills-master`;
  const enabled = context.pendingValue?.(masterKey, !agent.skills_disabled) ?? !agent.skills_disabled;
  const masterError = context.errors?.get(masterKey);
  const master = `<button type="button" role="switch" class="switch ${enabled ? "on" : ""}" aria-label="Skills" aria-checked="${enabled}" data-action="skills-master" data-id="master" data-agent-id="${attr(selected)}" data-value="${!enabled}" ${!selected || store.replay || context.capabilityWrites?.has(masterKey) ? "disabled" : ""}></button>`;
  const rows = (store.skills || []).map(skill => {
    const description = skill.description || skill.reason || "";
    const prefix = description.slice(0, 116).replace(/\s+\S*$/, "");
    const purpose = description.length > 120 ? `${prefix}…` : description;
    const metadata = [`${skill.source || "unknown"} · ${skill.index_tokens || 0} tokens`, `last read ${skill.last_read || "never"}`, ...(skill.warnings || [])].join(" · ");
    const detail = `${description !== purpose ? `<p>${html(description)}</p>` : ""}${html(metadata)}`;
    const paused = context.pendingValue?.(`${selected}:capture-pause:${skill.name}`, Boolean(settings[skill.name]?.capture_paused)) ?? Boolean(settings[skill.name]?.capture_paused);
    const pauseKey = `${selected}:capture-pause:${skill.name}`;
    const folder = skill.capture_folder;
    const pause = folder ? ` <label>Pause <button type="button" role="switch" class="switch ${paused ? "on" : ""}" aria-label="Pause ${attr(skill.name)} folder watch" aria-checked="${paused}" data-action="capture-pause" data-id="${attr(skill.name)}" data-agent-id="${attr(selected)}" data-value="${!paused}" ${store.replay || context.capabilityWrites?.has(pauseKey) ? "disabled" : ""}></button></label>` : "";
    const flow = skill.capture ? `<div class="capability-detail capture-flow-setting">Capture flow · ${html(folder || "phone only")}${pause}${skill.capture_error ? `<p role="status">${html(skill.capture_error)}</p>` : ""}${context.errors?.has(pauseKey) ? context.errorMarkup(context.errors.get(pauseKey), pauseKey) : ""}</div>` : "";
    return capabilityRow(context, {
      kind: "skill", name: skill.name, selected, purpose,
      detail, flow, enabled: skill.valid && (settings[skill.name]?.enabled ?? skill.enabled),
      locked: !skill.valid ? "Unavailable" : store.replay ? "Read-only" : !enabled ? "Skills off" : "",
      actions: skill.included || store.replay ? "" : `<button type="button" data-action="skill-remove" data-id="${attr(skill.name)}" data-agent-id="${attr(selected)}" data-confirm="skill ${attr(skill.name)}">Remove</button>`,
    });
  }).join("");
  const enabledTools = new Set(agent.toolset || []);
  const tools = (store.tools || []).map(tool => {
    const fixed = tool.name === "web_search" || tool.name === "delegate";
    const label = tool.name;
    const locked = store.replay ? "Read-only" : selected === "agent_b" && label !== "image" ? "Built-in agent" : fixed ? "Always enabled" : "";
    const imageState = enabledTools.has(label) ? imageReadiness : { state: "off" };
    const imageLabel = store.headless && imageState?.state === "illustration" ? "Raster edits only · SVG renderer unavailable on this host" : imageReadinessText(imageState);
    const status = label === "image" ? `<span class="image-readiness" data-state="${attr(imageState?.state || "")}" role="status"><span aria-hidden="true">${imageState?.state === "ready" ? "●" : imageState?.state === "unavailable" ? "!" : "○"}</span> ${html(imageLabel)}</span>` : "";
    const controls = label === "image" && context.globalControls ? renderImageRouting(context) : label === "code" && context.globalControls ? renderLanguageSetup(context) : "";
    const limits = context.limits?.(label) || "";
    return capabilityRow(context, {
      kind: "tool", name: label, selected, purpose: toolLabels[label]?.[1] || "", locked, status, flow: limits,
      enabled: fixed || enabledTools.has(label), detail: `<p><code>${html(label)}</code> ${html(tool.description || "")}</p>${controls}`,
    });
  }).join("");
  const preview = context.skillPreview;
  const previewItems = preview?.rows || [];
  const previewRows = previewItems.map((item) => `<tr class="${item.valid ? "" : "invalid"}"><td>${item.valid ? `<input type="checkbox" data-skill-preview-id="${attr(item.id)}" ${item.included !== false ? "checked" : ""} ${item.shipped ? "disabled" : ""}>` : "—"}</td><td><span class="skill-badge">${html(item.name)}</span></td><td>${html(item.description || item.reason || "invalid")}${item.files ? ` · ${item.files} files` : ""}${item.shipped ? " · included; cannot replace" : item.existing ? " · Replace" : ""}</td></tr>`).join("");
  const eligible = previewItems.filter((item) => item.valid && !item.shipped);
  const previewBlock = preview ? `<table class="skill-add-preview"><tbody>${previewRows}</tbody></table>${eligible.length ? `<button type="button" data-action="skill-add-confirm">Save</button>` : ""}<button type="button" data-action="skill-add-cancel">Cancel</button>` : "";
	const owned = (context.ownedSkills || []).map(skill => `<div class="agent-owned-skill"><span>${html(skill.name)}</span><button type="button" data-action="owned-share" data-agent-id="${attr(selected)}" data-id="${attr(skill.name)}">Move to shared</button><button type="button" data-action="owned-delete" data-agent-id="${attr(selected)}" data-id="${attr(skill.name)}" data-confirm="skill ${attr(skill.name)}">Delete</button></div>`).join("");
	const ownedError = context.errors?.get("owned-skills");
	return `<section class="agent-capabilities" aria-label="Skills"><div class="settings-table-title">${context.subhead("Skills")}${master}<div class="settings-actions"><button type="button" data-action="skill-add-pick" ${store.replay ? "disabled" : ""}>Add skill folder</button></div></div>${masterError ? context.errorMarkup(masterError, masterKey) : ""}${rows}${previewBlock}${owned ? context.subhead("Own skills") + owned : ""}${ownedError ? context.errorMarkup(ownedError, "owned-skills") : ""}</section><section class="agent-capabilities" aria-label="Tools">${context.subhead("Tools")}${tools}${context.limits?.("attachments") || ""}</section>`;
}

function renderLanguageSetup(context) {
  if (store.replay) return "Read-only";
  const setup = context.languageSetup || {};
  if (setup.error) return `<p role="status">${html(setup.error)}</p>`;
  if (!setup.rows?.length) return "<p>Open a folder with supported source files.</p>";
  const labels = { go: "Go", python: "Python", typescript: "TypeScript / JavaScript", rust: "Rust", csharp: "C#" };
  const states = { found: "Found", missing: "Missing", missing_prerequisite: "Needs setup", installing: "Installing", checking: "Checking", ready: "Ready", install_failed: "Install failed", verification_failed: "Verification failed" };
  return setup.rows.map(row => {
    const language = attr(row.language);
    const busy = row.state === "installing" || row.state === "checking";
    const editing = expanded.has("code-server:" + row.language);
    const install = row.can_install && ["missing", "install_failed", "missing_prerequisite"].includes(row.state);
    const title = [row.project, row.identity, row.detail].filter(Boolean).join(" · ");
    const buttons = busy ? '<progress aria-label="Language server setup"></progress>' :
      `<button type="button" data-action="${install ? "code-install" : "code-verify"}" data-id="${language}" ${row.state === "missing_prerequisite" ? "disabled" : ""}>${install ? row.state === "install_failed" ? "Retry" : "Install" : "Recheck"}</button>`;
    return `<div class="code-server-row">
      <div class="code-server-state" title="${attr(title)}"><strong>${html(labels[row.language] || row.language)}</strong><span role="status">${html(states[row.state] || row.state)}</span>${buttons}<button type="button" data-action="code-override" data-id="${language}" aria-expanded="${editing}">Edit</button></div>
      ${row.detail ? `<p>${html(row.detail)}</p>` : ""}
      ${editing ? `<div class="code-server-command">
      <label for="code-executable-${language}">Executable</label><input id="code-executable-${language}" value="${attr(row.command?.[0] || "")}">
      <label for="code-arguments-${language}">Arguments</label><input id="code-arguments-${language}" value="${attr(JSON.stringify(row.command?.slice(1) || []))}">
      <button type="button" data-action="code-server-save" data-id="${language}">Save</button>
      </div>` : ""}
      ${context.errors?.get("language_server_" + row.language) ? context.errorMarkup(context.errors.get("language_server_" + row.language), "language_server_" + row.language) : ""}
      </div>`;
  }).join("");
}
import { actionTable } from "./settings-action-table.js";

export const skillActions = actionTable([
  "skills-master", "skill-toggle", "capture-pause", "skill-row-toggle", "skill-add-pick", "skill-add-confirm", "skill-add-cancel",
  "skill-remove", "skill-import", "skill-rescan", "owned-delete", "owned-share", "tool-toggle", "tool-row-toggle",
  "code-install", "code-verify", "code-override", "code-server-save",
  "images-save", "image-test", "image-timeout-save", "image-timeout-learn", "image-use-automatic",
]);
