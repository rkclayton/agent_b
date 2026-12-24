import { agentKey, assignedConnection, modelChoice } from "./panel-lifetime.js";
import { patternGroup } from "./settings-pattern.js";
import { scoreMarkup } from "./local-score.js";

// drawn to the sheet's weight and metrics — 13px, currentColor, no
// new colour and no new stroke width. Three of the four are icon-only, so every one
// carries an accessible label at its call site.
const connectionIcons = {
  duplicate: '<svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true" focusable="false"><path d="M3 4h6v6H3V4Zm1 1v4h4V5H4Zm1.5.8h1v1h-1v-1Zm2 0h1v1h-1v-1Z"/><path d="M7 2h6v6h-1.5V3.5H7V2Z"/></svg>',
  trash: '<svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true" focusable="false"><path d="M6 2h4v1h3v1H3V3h3V2Zm-2 3h8l-.7 9H4.7L4 5Zm2.2 1 .4 7h1V6H6.2Zm3.6 0H8.8v7h1l.4-7Z"/></svg>',
};

let expanded, advancedConnections, drafts, errors, probeMessages, typedModels, connectionList, row, subhead, text, number, numberControl, secret, toggle, choices, connectionReason, html, attr, store, errorMarkup;
function useSettingsContext(context) {
  ({ expanded, advancedConnections, drafts, errors, probeMessages, typedModels, connectionList, row, subhead, text, number, numberControl, secret, toggle, choices, connectionReason, html, attr, store, errorMarkup } = context);
}

export function connectionFailureSentence(message, address) {
  const full = String(message || "");
  let host = String(address || "").trim();
  let where = host;
  try {
    const parsed = new URL(host);
    host = parsed.hostname;
    where = parsed.host;
  } catch {
    host = host.replace(/^https?:\/\//i, "").split(/[/?#]/)[0].split(":")[0] || "the server";
    where = String(address || host).replace(/^https?:\/\//i, "").split(/[/?#]/)[0];
  }
  if (/refused (?:the )?api key|invalid api key|api key (?:was )?refused|unauthorized|\b403\b/i.test(full)) return `The server at ${where} refused the API key.`;
  if (/wants an api key|api key (?:is )?required|missing (?:an )?api key|\b401\b/i.test(full)) return `The server at ${where} wants an API key.`;
  if (/no such host|name or service not known|getaddrinfo|dns.+not found/i.test(full)) return `The name ${host} was not found.`;
  if (/timed? out|timeout|deadline exceeded/i.test(full)) return `No answer from ${where}. It may be off, asleep or out of reach of this PC.`;
  if (/connection refused|actively refused|nothing is listening/i.test(full)) return `Nothing is listening at ${where}.`;
  if (/list(?:s|ed)? no models|no models (?:listed|found|returned)|0 models/i.test(full)) return `The server at ${where} answered but lists no models.`;
  if (/web page|not (?:a )?model (?:api|server)|not model api json|invalid character ['\"]?</i.test(full)) return `Something answered at ${where}, but it is not a model server.`;
  return "The test failed.";
}

// every lamp and word comes from the server's one health state for
// the connection, never from whether a Test once passed. Grey "checking" only
// until the first answer.
export function connectionHealth(state, id) {
  const health = state?.connection_health?.[id];
  return health ? { lamp: health.lamp || "", word: health.word || "" } : { lamp: "", word: "checking" };
}
export function managedModelState(model) { return `${(Number(model.bytes || 0) / 1024 ** 3).toFixed(1)} GB · ${model.state === "failed" ? "did not start" : model.state}`; }
export function managedModelText(model) { return `${model.model} · ${managedModelState(model)}`; }
export function updateManagedModelRow(row, model) {
  row.querySelector("[data-managed-status]").textContent = managedModelState(model);
  const stop = model.state === "loading" || model.state === "running", button = row.querySelector('[data-action="model-start"],[data-action="model-stop"]');
  button.dataset.action = stop ? "model-stop" : "model-start"; button.textContent = stop ? "Stop" : "Start";
}

function failedTestLine(discovery, id) {
  if (!discovery?.detail) return "";
  return `<p class="settings-note connection-test-failure alarm" role="status">${html(discovery.message)} <button type="button" class="error-details-link" data-action="error-details" data-detail-key="connection:${attr(id)}">details</button></p>`;
}

function serverCapacity(connection) {
  const caps = connection.capabilities || {};
  const health = store.connection_health?.[connection.id];
  const saved = caps.findings?.some(value => value === "parallel capacity: measured" || value === "parallel capacity: default") ? 0 : caps.parallel_capacity;
  const reported = health?.slots_checked ? health.reported_slots : saved;
  const measured = Number(connection.measurement?.runs_at_once || 0);
  const used = connection.max_concurrent || measured || reported || 1;
  const source = connection.max_concurrent > 0 ? "typed" : measured > 0 ? "measured" : reported > 0 ? "reported" : "default";
  return `${used} · ${source}${connection.max_concurrent > 0 && measured > 0 && measured !== connection.max_concurrent ? ` · recommended ${measured}` : ""}`;
}

function servers(context) {
  const groups = new Map();
  for (const connection of connectionList()) {
    const key = connection.server_group || `${String(connection.base_url || "").trim()}\u0000${connection.credential || connection.api_key || ""}`;
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(connection);
  }
  const cards = [...groups].map(([key, connections]) => serverCard(key, connections, context)).join("");
  return cards || (store.loaded ? '<p class="settings-note inline">No models configured.</p><button type="button" data-action="run-first-setup">Run setup again</button>' : "");
}

function serverCard(key, connections, context) {
  const [first] = connections;
  const ids = connections.map(connection => connection.id).join(",");
  const fieldData = field => `data-server-key="${attr(key)}" data-server-ids="${attr(ids)}" data-server-field="${field}"`;
  const fieldValue = (connection, field) => drafts.get(`connections.${connection.id}.${field}`) ?? connection[field] ?? (field === "stop_when_idle_minutes" ? 60 : "");
  const values = field => connections.map(connection => fieldValue(connection, field));
  const varied = field => new Set(values(field)).size > 1;
  const serverValue = field => varied(field) ? "" : fieldValue(first, field);
  const option = (value, label, selected) => `<option value="${attr(value)}" ${selected === value ? "selected" : ""}>${html(label)}</option>`;
  const selectControl = (field, label, choices) => {
    const mixed = varied(field) ? '<option value="__varies__" selected disabled>Varies by model</option>' : "";
    return `<select aria-label="${html(label)}" class="setting-input" ${fieldData(field)} data-kind="text">${mixed}${choices.map(([value, word]) => option(value, word, mixed ? null : serverValue(field))).join("")}</select>`;
  };
  const select = (field, label, choices) => `<div class="setting-row"><label>${html(label)}</label>${selectControl(field, label, choices)}</div>`;
  const input = (field, label, kind, placeholder = "", note = "", minimum = "") => {
    const stored = serverValue(field);
    const sensitive = field === "start_command" || field === "stop_command";
    const displayed = (field === "max_concurrent" || field === "request_timeout_s") && stored === 0 ? "" : stored;
    return `<div class="setting-row"><label>${html(label)}</label><div><input aria-label="${html(label)}" class="setting-input ${kind === "number" ? "number" : ""}" type="${sensitive ? "password" : kind}" autocomplete="off" ${fieldData(field)} data-kind="${kind}" ${minimum} value="${sensitive ? "" : attr(displayed)}" placeholder="${attr(varied(field) ? "Varies by model" : placeholder)}">${note ? `<span class="control-note">${html(note)}</span>` : ""}</div></div>`;
  };
  const credentials = new Set((context.credentialList || []).filter(entry => entry.kind === "key").map(entry => entry.name));
  for (const value of values("credential")) if (value) credentials.add(value);
  const managed = store.model_states?.[first.id];
  const installed = first.id === "installed-local";
  const running = ["running", "loading"].includes(managed?.state);
  const health = connectionHealth(store, first.id);
  const name = installed ? "This computer" : first.label || first.base_url || "New server";
  const local = first.local_server || installed;
  const idlePath = `connections.${first.id}.stop_when_idle_minutes`;
  const idleValue = drafts.get(idlePath) ?? first.stop_when_idle_minutes ?? 60;
  const managedControls = managed ? `<button type="button" data-action="model-${running ? "stop" : "start"}" data-id="${attr(first.id)}">${running ? "Stop" : "Start"}</button>` : "";
  const installControls = installed ? `<button type="button" data-action="install-local-model">Change</button>
    <button type="button" data-action="model-remove" data-id="${attr(first.id)}" data-confirm="the downloaded model">Remove</button>` : "";
  const idle = installed ? `<div class="setting-row"><label for="model-idle-${attr(first.id)}">Stop when idle</label><div><input id="model-idle-${attr(first.id)}" class="setting-input number" type="number" step="1" min="0" data-path="${attr(idlePath)}" data-kind="number" value="${attr(idleValue)}"><span class="control-note">minutes · 0 = never</span></div></div>`
    : first.start_command_set ? input("stop_when_idle_minutes", "Stop when idle", "number", "60", "minutes · 0 = never", 'min="0" step="1"') : "";
  const commands = local && !installed ? input("start_command", "Start command", "text", first.start_command_set ? "stored" : "") +
    input("stop_command", "Stop command", "text", first.stop_command_set ? "stored" : "optional") : "";
  const fieldErrors = connections.flatMap(connection => ["base_url", "credential", "api_key", "protocol", "request_timeout_s", "max_concurrent", "start_command", "stop_command", "stop_when_idle_minutes"].map(field => errors.get(`connections.${connection.id}.${field}`))).filter(Boolean);
  const failure = errors.get(`servers.${key}`) || fieldErrors[0];
  const capacities = [...new Set(connections.map(serverCapacity))];
  const timings = capacities.length > 1 ? connections.map(connection => `${connection.model || connection.id}: ${serverCapacity(connection)}`).join(" · ") : capacities[0];
  const rows = connections.map(connection => modelRow(connection, context)).join("");
  return `<section class="server-card"${managed ? ` data-managed-model="${attr(first.id)}"` : ""}>
    <header class="settings-table-title"><h3><span class="lamp ${attr(health.lamp)}"></span> ${html(name)}</h3><span class="settings-note" data-managed-status>${html(managed ? managedModelText(managed) : health.word)}</span>
      <div class="settings-actions">${managedControls}${installControls}<button type="button" class="connection-add-model" data-action="open-setup" data-server-id="${attr(first.id)}">Add model</button></div>
    </header>
    <section class="connection-editor server-editor" aria-label="${attr(name)} server settings">
      <div class="settings-field-grid connection-server-fields">
        ${input("base_url", "Address", "text")}
        ${select("protocol", "Protocol", [["chat-completions", "Chat completions"], ["anthropic-messages", "Messages"], ["openai-responses", "Responses"]])}
        <div class="setting-row server-key-field"><label>Key</label><div>${selectControl("credential", "Stored credential", [["", "None"], ...[...credentials].map(name => [name, name])])}${secret(first, key, ids)}</div></div>
        ${input("max_concurrent", "Runs at once", "number", "auto", timings, 'min="0" step="1"')}
        ${input("request_timeout_s", "Timeout (s)", "number", "900", "", 'min="0" step="1"')}
        ${commands}${idle}
      </div>
      ${failure ? errorMarkup(failure, `server:${key}:save`) : ""}
    </section>
    <div class="connection-list models-table flat-model-list" role="table" aria-label="${attr(name)} models">
      <div class="connection-table-head" role="row">${["Model", "Status", "Used by"].map(label => `<span role="columnheader">${label}</span>`).join("")}</div>
      ${rows}
    </div>
  </section>`;
}

// item 345: where pictures are made — automatic (the chat's image model, else a
// configured one, local first), one named model, or a ComfyUI workflow — and a
// test that makes one picture the same way.
export let imageTestLine = "";
export function setImageTestLine(value) { imageTestLine = value; }
let imageTiming = null, imageTesting = false;
export let imageReadiness = null;
// item 3bp: each says whether the value changed, so an unchanged answer does not rebuild Settings
export function setImageReadiness(value) { const changed = JSON.stringify(value) !== JSON.stringify(imageReadiness); imageReadiness = value; return changed; }
export function setImageTiming(value) { const changed = JSON.stringify(value) !== JSON.stringify(imageTiming); imageTiming = value; return changed; }
export function setImageTesting(value) { imageTesting = value; }

export function imageReadinessText(state) {
  if (!state) return "Checking image route";
  const provider = state.provider || "Image provider";
  const label = {
    off: "Off",
    untested: `Untested · ${provider}`,
    ready: `Ready · ${provider}`,
    illustration: "Illustration only",
    unavailable: "Unavailable",
  }[state.state] || "Unavailable";
  const cause = {
    no_provider: "No provider configured",
    provider_not_configured: "Selected provider is incomplete",
    invalid_workflow: "Invalid workflow",
    unreachable: `${provider} unreachable`,
    timeout: `${provider} timed out`,
    denied: `${provider} denied the request`,
    unsupported: `${provider} has no generation endpoint`,
    provider_failure: `${provider} could not complete the request`,
  }[state.reason] || "";
  return cause ? `${label} · ${cause}` : label;
}

export function renderImageRouting(context) {
  useSettingsContext(context);
  const connections = connectionList();
  const images = store.config?.images || {};
  const value = (path, fallback = "") => String(drafts.has(path) ? drafts.get(path) : fallback);
  const provider = value("images.provider", images.provider || "");
  const selectedConnection = value("images.connection", images.connection || "");
  const selectedModel = value("images.model", images.model || "");
  const choice = provider === "comfyui" ? "comfyui" : selectedConnection;
  const imageConnection = connections.find((item) => item.id === selectedConnection);
  const select = (label, path, options, selected) => row(label, `<select class="setting-input" aria-label="${label}" data-path="${path}" data-kind="text">${options.map(([id, name]) => `<option value="${attr(id)}" ${selected === id ? "selected" : ""}>${html(name)}</option>`).join("")}</select>`);
  const server = select("Image server", "images.connection", [["", "automatic"], ...connections.map((item) => [item.id, item.label]), ["comfyui", "ComfyUI"]], choice);
  const model = choice && choice !== "comfyui" ? select("Image model", "images.model", [["", "server default"], ...(imageConnection?.models || []).map((item) => [item.model, item.model])], selectedModel) : "";
  const comfy = images.comfyui || {};
  const comfyRow = (key, label, placeholder) => row(label, `<input class="setting-input image-comfy-field" data-path="images.comfyui.${key}" data-kind="text" aria-label="${label}" placeholder="${placeholder}" value="${attr(value(`images.comfyui.${key}`, comfy[key] || ""))}">`);
  const comfyRows = choice === "comfyui" ? comfyRow("url", "ComfyUI address", "http://127.0.0.1:8188") + comfyRow("workflow", "Workflow file (API format)", "workflow.json") + comfyRow("prompt_node", "Prompt node", "prompt node") + comfyRow("output_node", "Output node", "output node") + comfyRow("image_node", "Image input node", "image node") : "";
  const scope = imageReadiness?.chat_override ? `${imageReadiness.agent} · chat model override` : imageReadiness?.agent;
  const operation = imageReadiness?.state === "illustration" ? "Edit offline SVG"
    : imageReadiness?.edit ? (imageReadiness.edit_state === "untested" ? "Provider edits untested"
      : imageReadiness.edit_state && imageReadiness.edit_state !== "ready" ? "Provider edits unavailable" : "Generate and edit")
      : imageReadiness?.can_test ? "Generate only" : "";
  const state = store.headless && imageReadiness?.state === "illustration" ? "Raster edits only · SVG renderer unavailable on this host" : imageReadinessText(imageReadiness);
  const status = [state, scope, imageReadiness?.model, operation].filter(Boolean).join(" · ");
  const statusRow = row("Status", `<span class="image-readiness" data-state="${attr(imageReadiness?.state || "")}" role="status">${html(status)}</span>${imageTestLine ? `<span class="settings-note inline" role="status">${html(imageTestLine)}</span>` : ""}`);
  const actions = `<button type="button" data-action="image-test" ${!imageTesting && !imageReadiness?.can_test ? "disabled" : ""}>${imageTesting ? "Stop test" : "Generate test image"}</button>${choice && imageReadiness?.state === "unavailable" ? '<button type="button" data-action="image-use-automatic">Use Automatic</button>' : ""}`;
  return patternGroup("Images", statusRow + server + model + comfyRows + imageTimeoutRow(context), actions);
}

// The time limit saves with the page's Save, like every other setting: typed, or learned from five pictures.
export function savedImageTimeout() { return !imageTiming || imageTiming.learning ? "learn" : String(imageTiming.timeout_ms / 1000); }
function imageTimeoutRow(context) {
  if (!imageTiming || drafts.has("images.provider")) return "";
  const chosen = context.pendingValue("image-timeout", savedImageTimeout());
  const learning = chosen === "learn";
  const note = learning ? `Learning ${imageTiming.learning ? imageTiming.samples : 0}/5 · no agent_b timeout`
    : imageTiming.samples === 5 && chosen === savedImageTimeout() ? `5/5 · average ${Number((imageTiming.average_ms / 1000).toFixed(3))} s · limit ${imageTiming.timeout_ms / 1000} s` : "";
  const problem = errors.get("image-timeout");
  return row("Image timeout (s)", `<input class="setting-input number image-timeout" type="number" min="0.001" max="86400" step="0.001" aria-label="Image timeout in seconds" value="${learning ? "" : attr(chosen)}"><button type="button" data-action="image-timeout-learn" ${learning ? "disabled" : ""}>Learn</button>${note ? `<span class="settings-note inline" role="status">${html(note)}</span>` : ""}`) + (problem ? errorMarkup(problem, "field:image-timeout") : "");
}


// One line on the existing findings row: each memory layer's current size
// against its budget, so the operator sees a layer filling up before the
// injection starts dropping its oldest notes. No control, no new row.
const count = (value) => new Intl.NumberFormat().format(Number(value) || 0);

// the provenance is in the file, at the end of the line, in
// brackets. Reading it back is the same parse the Go side does and it is
// deliberately forgiving: a note written before this item has no brackets and
// must still list, without claiming a scope it never had.
function parseNotes(content, layer) {
  return String(content || "")
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.startsWith("- "))
    .map((line) => {
      let rest = line.slice(2).trim();
      const marks = {};
      const bracket = rest.match(/\s*\[([^\]]*)\]$/);
      if (bracket) {
        rest = rest.slice(0, bracket.index).trim();
        for (const field of bracket[1].split(",")) {
          const [key, ...value] = field.split(":");
          marks[key.trim()] = value.join(":").trim();
        }
      }
      const date = rest.match(/^(\d{4}-\d{2}-\d{2})\s+/);
      if (date) rest = rest.slice(date[0].length);
      return {
        text: rest,
        date: date ? date[1] : "",
        scope: marks.scope || "",
        layer,
        untrusted_in_turn: marks["untrusted-in-turn"] === "yes",
      };
    });
}
function memoryFinding() {
  const session = Object.values(store?.sessions || {})[0];
  if (!session || !session.memory_max_tokens) return [];
  const budget = count(session.memory_max_tokens);
  const agent = count(session.agent_memory_tokens || 0);
  const folder = count(session.memory_tokens || 0);
  const over = [];
  if (session.agent_memory_over_budget) over.push("agent");
  if (session.memory_over_budget) over.push("folder");
  // the harness no longer trims on the way in — a write that
  // would exceed the budget is REFUSED and the model is told to replace a note
  // it names — so this line says full rather than "oldest notes omitted".
  const suffix = over.length ? ` · ${over.join(" and ")} full; the next write is refused until a note is replaced` : "";
  const lines = [`<li>memory: agent ${agent}/${budget} · folder ${folder}/${budget}${suffix}</li>`];
  // the notes themselves, with their scope, date and provenance,
  // so the operator can see what the agent believes and where each belief came
  // from. PER-NOTE DELETE IS NOT HERE: it needs a control per row, and the
  // item’s own narrowing says to list it for veto and ship without it. The
  // whole-layer clear stays where it is.
  // The snapshot already carries each layer’s raw text, so the notes are parsed
  // here rather than adding a field to it: the file format IS the interface, and
  // a second representation would be a second thing to keep in step.
  const notes = [...parseNotes(session.agent_memory_content, "agent"), ...parseNotes(session.memory_content, "folder")];
  for (const note of notes.slice(0, 40)) {
    const marks = [note.scope, note.date].filter(Boolean).join(" · ");
    const beside = note.untrusted_in_turn ? " · written beside untrusted content" : "";
    lines.push(`<li class="settings-memory-note${note.untrusted_in_turn ? " invalid" : ""}">${html(note.text || "")}<span class="settings-memory-mark"> — ${html(marks)}${html(beside)}</span></li>`);
  }
  if (notes.length > 40) lines.push(`<li>… and ${count(notes.length - 40)} more note(s)</li>`);
  return lines;
}
function usedBy(connectionID) {
  const connections = connectionList();
  const agents = (store.config?.agents || []).filter((agent) => assignedConnection(agent, connections)?.id === connectionID);
  return agents.map(agent => html(agent.name)).join(", ") || "Unused";
}

// item 3bz: a tick per agent offers it this model; the agents whose default it is are starred
// and keep their tick until their default changes
function modelUsers(connectionID, context) {
  return (store.config?.agents || []).map(agent => {
    const key = agentKey(agent);
    const preferred = context.pendingValue(`${key}:agent:default_model`, agent.model_assignment?.connection_id || "") === connectionID;
    return { agent, key, preferred, offered: preferred || context.pendingValue(`${key}:agent:models`, agent.models || []).includes(connectionID) };
  });
}

function modelUsersSummary(rows) {
  return rows.filter(row => row.offered).map(row => `${html(row.agent.name)}${row.preferred ? " ★" : ""}`).join(" · ") || "nobody";
}

function inUseBy(connectionID, context) {
  const rows = modelUsers(connectionID,context);
  const summary = modelUsersSummary(rows);
  return `<button type="button" data-action="setting-menu-toggle" data-id="${attr(connectionID)}-users" aria-label="In use by" aria-expanded="false">${summary} ▾</button><div class="setting-menu shell-menu agent-capability-menu" hidden>${rows.map(row => `<label><input type="checkbox" data-agent-offer="${attr(connectionID)}" data-agent-id="${attr(row.key)}" ${row.offered ? "checked" : ""} ${row.preferred || store.replay ? "disabled" : ""}>${html(row.agent.name)}${row.preferred ? " ★ default" : ""}</label>`).join("")}</div>`;
}

function connectionFields(connection, reason, discovery) {
  const id = connection.id;
  const p = `connections.${id}`;
  const draftModel = drafts.has(`${p}.model`) ? String(drafts.get(`${p}.model`)).trim() : null;
  const shownModel = draftModel ?? (connection.model || "").trim();
  const modelSettings = (connection.models || []).find((item) => item.model === shownModel) || discovery?.modelDefaults?.[shownModel];
  const shown = modelSettings ? { ...connection, ...modelSettings, model: shownModel }
    : shownModel === connection.model ? connection : { ...connection, sampling:{}, context: { ...connection.context, n_ctx: 0 }, model: shownModel };
  const caps = shown.capabilities || {};
  const llama = caps.server === "llama.cpp";
  const nativeSampling = ["anthropic-messages", "openai-responses"].includes(connection.protocol);
  const separateReasoningCap = connection.protocol === "anthropic-messages" ||
    (!nativeSampling && (caps.findings || []).some((value) => value.startsWith("server reasoning budget: accepted; key: ")));
  const reasoningCap = shown.reasoning?.max_tokens || "";
  const extraSampling = llama || caps.findings?.includes("sampling top_k/min_p: accepted");
  const legacyLearnedLimit = caps.observed_byte_limit > 0 && !(caps.findings || []).some((value) => String(value).startsWith("usable ceiling:"));
  const verdict = { "reads images": "read a digit", "accepts images but does not read them": "accepted, did not read", rejected: "rejected" }[caps.vision];
  const visionFinding = verdict && caps.probed_at ? `probe: ${verdict} · ${String(caps.probed_at).slice(0, 10)}` : "";
  const findings = (caps.findings || [])
    .filter((value) => !String(value).startsWith("probe detail:") && (!legacyLearnedLimit || !String(value).startsWith("size limit:")))
    .map((value) => `<li>${html(value)}</li>`)
    .concat(visionFinding ? [`<li>${html(visionFinding)}</li>`] : [])
    .concat(memoryFinding())
    .join("");
  const samplingFields = [
    ["temperature", "temperature", "0.01", nativeSampling],
    ["top_p", "top-p", "0.01", nativeSampling],
    ["top_k", "top-k", "1", nativeSampling || !extraSampling],
    ["min_p", "min-p", "0.01", nativeSampling || !extraSampling],
    ["presence_penalty", "presence penalty", "0.1", nativeSampling],
    ["repeat_penalty", "repeat penalty", "0.1", nativeSampling || !llama],
  ];
  const samplingRows = samplingFields.map(([name,label,step]) => `<div class="sampling-label">${html(label)}</div>` + ["thinking","nonthinking"].map(mode=>{
    const path=`${p}.sampling.${mode}.${name}`;
    const sample=shown.sampling?.[mode] || {};
    const value=drafts.get(path) ?? sample[name];
    const origin=value==null || value==="" ? "" : !drafts.has(path) && sample.from?.[name]==="server" ? "from server" : "set by you";
    return `<div class="sampling-value">${numberControl(path,sample[name],step,nativeSampling)}<small>${origin}</small></div>`;
  }).join("")).join("");
  const unsentSampling = samplingFields.filter(([, , , disabled]) => disabled && nativeSampling).map(([, label]) => label);
	const discoveredModels = discovery?.models || [];
	const modelName = (model) => String(model).split(/[\\/]/).pop();
	// THE MODEL IS A DROPDOWN, ALWAYS. It used to be a text box until
	// Test had listed something, which invited the operator to type a name nobody had
	// checked — and the literal placeholder `model` that a new connection carried was
	// exactly such a name, saved and then refused elsewhere. Empty now says what to do
	// instead, and a server that cannot enumerate is one explicit choice away.
	// until the server's list arrives, or when it cannot list, the field
	// takes a typed name; nothing waits on Test.
	const typedByHand = typedModels?.has(id) || (!discoveredModels.length && !String(drafts.get(`${p}.model`) ?? connection.model ?? "").trim());
	// THE FIELD SHOWS WHAT HE PICKED. This read the SAVED model
	// and never the draft, so every render after a choice — and Test is a render —
	// redrew the saved value over it. The operator watched that happen with the old
	// "model" placeholder and reported it as his pick being thrown away: "i select a
	// different model and press test it goes back to MODEL. i save and it goes back to
	// MODEL." The pick was never lost; it was invisible, and Save wrote it correctly
	// all along. A draft is his choice, so a draft wins.
	const savedModel = draftModel ?? (connection.model || "").trim();
	const options = [];
	if (!discoveredModels.length && !savedModel) {
		options.push(`<option value="" selected>no models listed</option>`);
	} else if (!discoveredModels.length && savedModel) {
		options.push(`<option value="${attr(savedModel)}" selected>${html(modelName(savedModel))}</option>`);
	}
	// The first entry is preselected when nothing is saved yet, so Test leaves a
	// usable choice rather than an empty field.
	discoveredModels.forEach((model, index) => {
		const chosen = savedModel ? model === savedModel : index === 0;
		options.push(`<option value="${attr(model)}" title="${attr(model)}" ${chosen ? "selected" : ""}>${html(modelName(model))}</option>`);
	});
	options.push(`<option value="__type__">type a name…</option>`);
	const picker = typedByHand
	  ? `<input class="setting-input" data-path="${attr(`${p}.model`)}" data-kind="text" value="${attr(draftModel ?? connection.model ?? "")}">`
	  : `<select class="setting-input" data-path="${attr(`${p}.model`)}" data-kind="text">${options.join("")}</select>`;
	// one action, not two. Test contacts the address once and fills
	// the picker and the connection settings from that single result.
	const modelPath = `${p}.model`;
	const modelProblem = errors.get(modelPath) || "";
	const modelListProblem = discovery?.modelListError || "";
	const modelControl = `${row("model", `<span class="settings-actions">${picker}</span>`, modelProblem ? "invalid" : "", false)}${modelProblem ? errorMarkup(modelProblem, `field:${modelPath}`) : ""}${modelListProblem ? `<p class="settings-note alarm">model list not read — ${html(modelListProblem)}</p>` : ""}`;
	// ONE MESSAGE, ONE PLACE. The discovery result used to be rendered
	// twice — once under base_url and once beside the Evaluation Harness button — and
	// the operator saw three copies of one sentence. It belongs under the field it is
	// about, and the row header carries the state word only.
	const measurement = shown.measurement;
	const measurementResult = measurement ? renderMeasurement(measurement) : "";
	// The one note: the result of the last Test, or what discovery found.
	const noteText = discovery?.message || (discovery?.base_url ? (discovery.found || `found ${discovery.base_url}`) : "");
	// while the walk runs, the seat below holds the ONE
	// waiting element, mounted by the controller. A second indicator is not built here,
	// and the note is replaced by it rather than sitting beside it.
	const walking = discovery?.walking;
	// the bar lives in the CONTROL that was pressed now, so the field's
	// own seat is gone rather than showing a second one — 2m4's rule is one waiting
	// element, and the one the operator is looking at is the one he just clicked.
	const discoveryNote = walking
	  ? ""
	  : discovery?.detail ? failedTestLine(discovery, id)
	    : noteText ? `<p class="settings-note discovery-note ${discovery?.alarm ? "alarm" : ""}">${html(noteText)}</p>` : "";
	const boolDraft = (path, saved) => drafts.has(path) ? drafts.get(path) === true || drafts.get(path) === "true" : !!saved;
	const switchControl = (path, selected, label) => `<button type="button" role="switch" aria-checked="${selected}" aria-label="${attr(label)}" class="switch ${selected ? "on" : ""}" data-action="config-toggle" data-path="${attr(path)}" data-value="${selected ? "false" : "true"}"></button>`;
	const imagePath = `${p}.reads_images`;
	const readsImages = boolDraft(imagePath, shown.reads_images);
	// 2wb: the probe's verdict is a dated fact beside the switch; it decides nothing.
	const imageControl = row("reads images", switchControl(imagePath, readsImages, "reads images"), "", false);
	const serverWindow = Number(store?.connection_health?.[id]?.window || caps.n_ctx || 0);
	const contextProblem = reason?.startsWith("context ") ? reason : "";
	const recommendedWindow = Number(shown.measurement?.context_window || 0);
	const typedWindow = Number(shown.context?.n_ctx || 0);
	const contextFact = serverWindow > 0 ? `blank: what the server reports (${serverWindow})${typedWindow > 0 && recommendedWindow > 0 && recommendedWindow !== typedWindow ? ` · recommended ${recommendedWindow}` : ""}` : "";
	const contextNote = contextFact || !contextProblem ? contextFact ? `<p class="settings-note">${html(contextFact)}</p>` : "" : `<p class="${contextProblem.startsWith("context unknown") ? "settings-note" : "field-error"}">${html(contextProblem)}</p>`;
	const contextPath = `${p}.context.n_ctx`;
	const contextValue = drafts.get(contextPath) ?? (shown.context?.n_ctx || "");
	const contextControl = row("context size", `<input class="setting-input number" type="number" step="1" data-path="${attr(contextPath)}" data-kind="number" value="${attr(contextValue)}">${contextNote}`, "connection-context", false);
	const probing = !!discovery?.walking;
	const primaryAction = `<button type="button" class="connection-test ${probing ? "has-wait" : ""}" data-action="probe" data-id="${attr(id)}" ${probing ? "disabled" : ""}>${probing ? `<span class="probe-wait" data-probe-wait="${attr(id)}"></span>` : "Test"}</button>`;
	const evaluationActions = `<button type="button" class="${discovery?.measureRunning ? "has-wait" : ""}" data-action="measure-connection" data-id="${attr(id)}">${discovery?.measureRunning ? `Stop<span class="probe-wait" data-harness-wait="${attr(id)}"></span>` : "Eval"}</button><button type="button" data-action="recommended-connection" data-id="${attr(id)}">Recommended</button>`;
  return `<div class="settings-field-grid connection-fields">
    ${text(`${p}.label`, "Name", connection.label, "text", false)}
    ${modelControl}${contextControl}${imageControl}
    ${text(`${p}.extract_url`, "Extraction URL", connection.extract_url || "", "text", false)}
    ${choices(`${p}.attachment_handling`, "Attachment handling", ["auto", "native", "extract"], shown.attachment_handling || "auto", false)}
    ${choices(`${p}.probe_mode`, "Probe mode", ["full", "minimal", "off"], connection.probe_mode, false)}
    ${choices(`${p}.reasoning.control`, "Reasoning control", ["auto", "chat_template_kwargs", "top_level", "server_flag", "none"], shown.reasoning?.control, false)}
    ${preserveControl(`${p}.reasoning.preserve`, shown.reasoning?.preserve, caps, shown.measurement)}
    ${number(`${p}.reasoning.max_tokens`, "Reasoning cap", reasoningCap, "1", false, separateReasoningCap ? (reasoningCap ? "" : "1,024") : "Separate cap unavailable", false, "automatic:0", false)}
    ${compactionControls(p, id, shown)}
  </div>
  <div class="settings-actions model-settings-actions">${primaryAction}<button type="button" data-action="detect-connection-models" data-id="${attr(id)}">Detect</button>${evaluationActions}</div>
  ${discoveryNote}${measurementResult}
  <section class="connection-sampling" data-connection-advanced="${attr(id)}"><h4>Sampling</h4>
    <div class="sampling-grid"><div></div><div class="sampling-column">Thinking</div><div class="sampling-column">Non-thinking</div>${samplingRows}${unsentSampling.length ? `<p class="control-note sampling-note">Not sent to this server: ${unsentSampling.join(", ")}.</p>` : ""}</div>
  </section>
  ${shown.system_prompt_override ? `<div class="legacy-model-prompt"><h4>Legacy base template</h4><pre>${html(shown.system_prompt_override)}</pre></div>` : ""}
  ${findings ? `<div class="connection-capabilities"><h4>Capabilities</h4><div class="findings"><span class="settings-note">${html(caps.probed_at || "not probed")}</span><ul>${findings}</ul></div></div>` : ""}
  ${reason && !contextProblem ? `<p class="field-error">${html(reason)}</p>` : ""}`;
}


// item 36n: where this model's chat compacts, as percents of its usable context with the tokens
// they come to. "Compact at" blank is the installation's value; the run-end line blank is off.
export function compactionLines(context = {}, installation = .9, usable = 0) {
  const hard = Number(context.compact_at_pct) > 0 ? Number(context.compact_at_pct) : installation;
  const stored = context.compact_when_done_pct;
  const soft = stored === undefined || stored === null ? .65 : Number(stored);
  const tokens = (share) => usable > 0 ? `${Math.round(share * usable).toLocaleString("en-US")} tokens` : "";
  return {
    hardValue: Number(context.compact_at_pct) > 0 ? Math.round(hard * 100) : "",
    hardNote: [Number(context.compact_at_pct) > 0 ? "" : `blank: ${Math.round(installation * 100)}%`, tokens(hard)].filter(Boolean).join(" · "),
    softValue: soft > 0 ? Math.round(Math.min(soft, hard) * 100) : "",
    softNote: soft > 0 ? tokens(Math.min(soft, hard)) : "off",
  };
}

function compactionControls(p, id, shown) {
  const health = store.connection_health?.[id];
  const effective = Number(health?.effective_window || health?.window || shown.context?.n_ctx || 0);
  const reserve = Number(health?.output_reserve || 0) || (effective > 0 ? Math.max(10240, Math.min(32768, Math.floor(effective / 8))) : 0);
  const lines = compactionLines(shown.context, Number(store.config?.context?.summary_pct || .9), Math.max(0, effective - reserve));
  // one grid cell, so the run-end line sits directly under Compact at
  return `<div class="compaction-lines">${number(`${p}.context.compact_at_pct`, "Compact at (%)", lines.hardValue, "1", false, lines.hardNote, false, "percent-blank")}
	    ${number(`${p}.context.compact_when_done_pct`, "Compact when a run ends, from (%)", lines.softValue, "1", false, lines.softNote, false, "percent-blank")}</div>`;
}

function modelDetail(connection, choice, context) {
  const id = connection.id;
  const requested = Number(connection.context?.n_ctx || 0);
  const health = store.connection_health?.[id];
  const measured = Number(health?.window || 0);
  const verified = health?.window_verified_at;
  const recent = verified && Date.now() - Date.parse(verified) < 120000;
  const available = measured ? `${count(measured)} tokens${health?.lamp === "alarm" ? " · server unavailable" : !recent || !health.window_current ? " · stale" : ""}`
    : health?.lamp === "alarm" ? "Unavailable" : "Unknown";
  const effective = measured && requested ? Math.min(measured, requested) : measured || requested;
  const defaultReserve = effective > 0 ? Math.max(10240, Math.min(32768, Math.floor(effective / 8))) : 0;
  const reserve = effective === health?.effective_window ? Number(health.output_reserve || 0)
    : measured ? Math.min(Math.max(1, Math.floor(effective / 2)), defaultReserve) : defaultReserve;
  return `<section class="connection-editor model-editor" aria-label="${attr(choice.name)} model detail">
    <dl class="model-context-facts model-context-primary">
      <dt>Usable input</dt><dd>${effective ? `${count(Math.max(0, effective - reserve))} tokens` : "Unknown"}</dd>
      <dt>Output reserve</dt><dd>${effective ? `${count(reserve)} tokens` : "Unknown"}</dd>
      <dt>Effective window</dt><dd>${effective ? `${count(effective)} tokens` : "Unknown"}</dd>
    </dl>
    <dl class="model-context-facts">
      <dt>Available context</dt><dd>${html(available)}${verified ? ` · <time datetime="${attr(verified)}">${html(new Date(verified).toLocaleString())}</time>` : ""}</dd>
      ${requested ? `<dt>Requested</dt><dd>${count(requested)} tokens</dd>` : ""}
      <dt>Model ID</dt><dd>${html(choice.fullName)}</dd>
    </dl>
    ${connectionFields(connection, connectionReason(connection), probeMessages.get(id))}
    <div class="settings-actions model-context-actions"><button type="button" data-action="check-model-window" data-id="${attr(id)}" ${context.checkingWindows.has(id) ? "disabled" : ""}>${context.checkingWindows.has(id) ? "Checking…" : "Check again"}</button></div>
    ${context.windowErrors.has(id) ? errorMarkup(context.windowErrors.get(id), `connection:${id}:window`) : ""}
  </section>`;
}

function modelRow(connection, context) {
  const { id } = connection;
  const choice = modelChoice(connection);
  const health = connectionHealth(store, id);
  const managed = store.model_states?.[id];
  const refusal = errors.get(`connections.${id}`) || "";
  const rowClass = `connection-row model-row${refusal ? " refused" : ""}`;
  const target = attr([choice.name, choice.server].filter(Boolean).join(" · "));
  const status = managed?.state === "failed" ? "did not start" : managed?.state || health.word;
  return `<div class="${rowClass}" data-id="${attr(id)}" role="row">
    <span class="connection-summary" role="presentation"><strong role="cell" class="connection-name" title="${attr(choice.fullName)}">${html(choice.name || "Choose model")}</strong><span role="cell" class="connection-state">${html(status)}</span><span role="cell" class="connection-agent-view">${usedBy(id)}</span></span>
    <div class="connection-actions" role="cell"><button type="button" data-action="duplicate-connection" data-id="${attr(id)}">${connectionIcons.duplicate} Duplicate</button><button type="button" data-action="remove-connection" data-id="${attr(id)}" data-confirm="${target}">${connectionIcons.trash} Remove</button></div>
    ${refusal ? errorMarkup(refusal, `connection:${id}:refusal`, "connection-refusal alarm") : ""}
  </div>${modelDetail(connection, choice, context)}`;
}

export function renderConnectionsPage(context) {
  useSettingsContext(context);
  if (!store.loaded && !context.connectionList().length) return "";
  const connections = context.connectionList();
  const chosen = connections.find(item => item.id === context.modelSelected) || connections[0];
  const add = '<button type="button" data-action="open-setup">Add model</button>';
  if (!chosen) return patternGroup("Models", '<p class="settings-pattern-empty">No models</p>', add);
  const tabs = ["Connection", "Thinking & input", "Context", "Sampling", "Extras"];
  const activeTab = tabs.includes(context.modelTab) ? context.modelTab : tabs[0];
  const list = connections.map(connection => {
    const status = connectionHealth(store, connection.id).word || "unknown";
    const refusal = errors.get(`connections.${connection.id}`) || "";
    return `<button type="button" class="model-list-item ${connection.id===chosen.id ? "selected" : ""}${refusal ? " refused" : ""}" data-action="model-select" data-id="${attr(connection.id)}" aria-pressed="${connection.id===chosen.id}"><strong>${html(modelChoice(connection).name || connection.model || connection.id)}</strong><small>${html(status)} · ${modelUsersSummary(modelUsers(connection.id,context))}</small></button>`;
  }).join("");
  const saved = chosen;
    const id = saved.id, p = `connections.${id}`;
    const selected = drafts.has(`${p}.model`) ? String(drafts.get(`${p}.model`)) : saved.model;
    const discovery = probeMessages.get(id);
    const modelSettings = (saved.models || []).find(model=>model.model===selected) || discovery?.modelDefaults?.[selected];
    const connection = modelSettings ? {...saved,...modelSettings,model:selected} : saved;
    const txt = (label,key, value) => context.text(`${p}.${key}`, label, value ?? "");
    const num = (key,value,step="1",kind="number") => context.numberControl(`${p}.${key}`, value ?? "",step,false,kind);
    const nr = (label,key,value,step="1",note="")=>row(label,num(key,value,step)+note);
    const sel = (label,key,value,options) => context.selectSetting(`${p}.${key}`, label, options.map(option=>Array.isArray(option)?option:[option,option]), value);
    const sw = (key,value,label) => context.toggle(`${p}.${key}`,label,value);
    const reasoning = connection.reasoning || {}, ctx=connection.context || {}, caps=connection.capabilities || {};
    const status = connectionHealth(store,id).word || "unknown";
    const failure = errors.get(p) || errors.get(`servers.${connection.base_url}\u0000`) || "";
    const testStatus = discovery?.walking ? `<span class="probe-wait" data-probe-wait="${attr(id)}"></span>` : discovery?.detail ? failedTestLine(discovery,id) : discovery?.message ? `<span class="settings-note">${html(discovery.message)}</span>` : "";
    const contextReasonText = context.connectionReason?.(connection) || "";
    const currentFindings = (caps.findings || []).filter(value=>!String(value).startsWith("probe detail:") && !String(value).startsWith("size limit:") && !(discovery?.message && String(value).startsWith("probe failed:")));
    const modelStatus = `<span class="connection-state">${html(status)}</span>` + (failure ? errorMarkup(failure,`connection:${id}:refusal`,"connection-refusal alarm"):"") + testStatus + (contextReasonText ? `<span class="settings-note">${html(contextReasonText)}</span>` : "") + (discovery?.modelListError ? `<p class="settings-note alarm">model list not read — ${html(discovery.modelListError)}</p>` : "");
    const serverContext = Number(store.connection_health?.[id]?.window || caps.n_ctx || 0);
    const usable = Number(ctx.n_ctx || serverContext || 0);
    const reserve = usable ? Math.min(32768, Math.floor(usable/8)) : 0;
    const modelPicker = (discovery?.models || []).length || discovery?.modelListError ? sel("Model","model",connection.model,[...new Set([connection.model,...(discovery.models||[])])]) : txt("Model","model",connection.model);
    const samples = [["Temperature","temperature"],["Top P","top_p"],["Top K","top_k"],["Min P","min_p"],["Presence penalty","presence_penalty"],["Repeat penalty","repeat_penalty"]].map(([label,key])=>`<div class="model-sampling-row"><label>${label}</label>${["thinking","nonthinking"].map(mode=>`<div>${num(`sampling.${mode}.${key}`,connection.sampling?.[mode]?.[key],key==="top_k"?"1":"0.01","sampling")}</div>`).join("")}</div>`).join("");
    const panels = [
      modelPicker+row("In use by",inUseBy(id,context))+txt("Address","base_url",connection.base_url)+row("Key",context.secret(connection,id,id))+sel("Protocol","protocol",connection.protocol,["chat-completions","openai-responses","anthropic-messages"])+row("Status",modelStatus+(connection.measurement?renderMeasurement(connection.measurement):"")+currentFindings.map(value=>`<small>${html(value)}</small>`).join(""))+nr("Runs at once","max_concurrent",connection.max_concurrent || "","1",`<small>${html(connection.max_concurrent ? "" : caps.parallel_capacity ? "server "+caps.parallel_capacity : "auto")}</small>`)+nr("Timeout (s)","request_timeout_s",connection.request_timeout_s),
      sw("reasoning.enabled",reasoning.enabled,"Thinking")+sw("reasoning.preserve",reasoning.preserve,"Keep thinking")+nr("Thinking budget","reasoning.max_tokens",reasoning.max_tokens || "")+sw("reads_images",connection.reads_images,"Reads images")+sel("File handling","attachment_handling",connection.attachment_handling || "auto",["auto","native","extract"]),
      nr("Usable context","context.n_ctx",ctx.n_ctx || "","1",`<small>${serverContext ? "server "+serverContext.toLocaleString():"auto"}</small>`)+row("Reply room",html(reserve ? reserve.toLocaleString()+" auto" : "auto"))+nr("Compact at","context.compact_at_pct",ctx.compact_at_pct || "",".01")+nr("Compact when done","context.compact_when_done_pct",ctx.compact_when_done_pct ?? "",".01")+nr("Answer limit (s)","context.answer_ceiling_seconds",ctx.answer_ceiling_seconds || "")+sel("Count tokens","context.accounting",ctx.accounting || "",[["","Installation default"],"auto","exact","estimated"]),
      `<div class="model-sampling-row model-sampling-head"><span></span><span>Thinking</span><span>Not thinking</span></div>${samples}`,
      txt("Model instructions","system_prompt_override",connection.system_prompt_override)+txt("Document extractor","extract_url",connection.extract_url)+txt("Start command","start_command",connection.start_command)+txt("Stop command","stop_command",connection.stop_command)+nr("Stop when idle","stop_when_idle_minutes",connection.stop_when_idle_minutes ?? 0)+sel("Check","probe_mode",connection.probe_mode || "full",["full","minimal","off"])
    ];
    const managed = store.model_states?.[id], installed = id === "installed-local";
    const running = managed?.state === "running" || managed?.state === "loading";
    const managedActions = (managed ? `<button type="button" data-action="${running ? "model-stop" : "model-start"}" data-id="${attr(id)}">${running ? "Stop" : "Start"}</button>` : "") + (installed ? '<button type="button" data-action="install-local-model">Change</button>' : "");
    const remove = installed ? `data-action="model-remove" data-id="${attr(id)}" data-confirm="the downloaded model"` : `data-action="remove-connection" data-id="${attr(id)}" data-confirm="${attr(connection.model)}"`;
    const actions = managedActions + `<button type="button" data-action="probe" data-id="${attr(id)}">Test</button><button type="button" data-action="detect-connection-models" data-id="${attr(id)}">Detect</button><button type="button" data-action="measure-connection" data-id="${attr(id)}">Eval</button><button type="button" data-action="recommended-connection" data-id="${attr(id)}">Recommended</button><button type="button" ${remove}>Remove</button>`;
    return patternGroup("Models",`<div class="model-master-detail"><div class="model-list" aria-label="Models">${list}</div><div class="model-detail ${failure ? "refused" : ""}" data-id="${attr(id)}"${managed ? ` data-managed-model="${attr(id)}"` : ""}><header class="model-detail-header"><strong>${html(modelChoice(connection).name || connection.model || id)}</strong><span${managed ? " data-managed-status" : ""}>${html(managed ? managedModelState(managed) : status)}</span><div class="model-detail-actions">${actions}</div></header><div class="model-tabs" role="tablist">${tabs.map(label=>`<button type="button" role="tab" aria-selected="${label===activeTab}" class="${label===activeTab?"selected":""}" data-action="model-tab" data-id="${attr(label)}">${html(label)}</button>`).join("")}</div>${panels.map((panel,index)=>`<div role="tabpanel" aria-label="${attr(tabs[index])}" class="settings-pattern-card model-panel" ${tabs[index]===activeTab?"":"hidden"}>${panel}</div>`).join("")}</div></div>`,add);
}

// the Evaluation Harness screen renders the per-arm table and the
// settings it wrote, and Connections shows the same table under the profile with
// the measurement's date. It is the same function, because they are the same
// table -- two renderings would drift apart within a release.
//
// the probe's n_ctx and the window the model will actually run with are in
// that table, so the operator sees the window rather than inferring it.
//
// A measurement recorded before has one arm and no decision, and
// renders as what it was: this shows the arms only when both are present.
// item 36j: keeping reasoning between turns. Where the server returned no reasoning when
// tested there is nothing to keep; elsewhere the cost is said beside the switch, and while
// it is off it is recommended, unless Eval decided reasoning stays off.
export function preserveNote(on, caps = {}, measurement = null) {
  if (caps.reasoning_emission === "none") return { available: false, note: "This server returned no reasoning when tested" };
  // the reasoning stays in the chat, so the context fills sooner
  const cost = "fills the context sooner";
  const evalOff = measurement?.decision && measurement.decision.enabled === false;
  return { available: true, note: !on && !evalOff ? `recommended: on · ${cost}` : cost };
}

function preserveControl(path, saved, caps, measurement) {
  const on = !!(drafts.has(path) ? drafts.get(path) : saved);
  const { available, note } = preserveNote(on, caps, measurement);
  if (!available) return row("preserve", `<button type="button" role="switch" aria-checked="false" aria-label="preserve" class="switch" disabled title="${attr(note)}"></button>`);
  return toggle(path, "preserve", saved, `<span class="settings-note inline">${html(note)}</span>`);
}

// item 356: the one grade; the detail is in the evaluation's log file, never on the screen
export function evaluationGrade(measurement) {
  if (measurement.grade) return String(measurement.grade);
  const passed = Number(measurement.passed || 0), total = Number(measurement.total || 10);
  if (measurement.briefs_run !== undefined && !Number(measurement.briefs_run)) return "F";
  return passed >= total ? "A" : passed * 10 >= total * 8 ? "B" : passed * 10 >= total * 5 ? "C" : "F";
}

export function renderMeasurement(measurement) {
  if (measurement.provenance?.startsWith("first-reply-capacity")) return "";
  if (measurement.score) return scoreMarkup(measurement.score);
  return `<p class="settings-note evaluation-grade" title="${attr(measurement.measured_at || "")}">grade ${html(evaluationGrade(measurement))}</p>`;
}
import { actionTable } from "./settings-action-table.js";

export const connectionActions = actionTable([
  "run-first-setup", "install-local-model", "new-model-save", "new-model-test", "new-model-detect", "new-model-address", "new-model-cancel", "detect-connection-models", "check-model-window",
  "connection-toggle", "model-select", "model-tab", "show-key", "probe", "measure-connection",
  "recommended-connection", "duplicate-connection",
  "remove-connection",
  "model-start", "model-stop", "model-remove",
]);
