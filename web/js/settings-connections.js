import { agentKey, assignedConnection, modelChoice } from "./panel-lifetime.js";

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
export function managedModelText(model) { return `${model.model} · ${(Number(model.bytes || 0) / 1024 ** 3).toFixed(1)} GB · ${model.state === "failed" ? "did not start" : model.state}`; }
export function updateManagedModelRow(row, model) {
  if (row.classList.contains("server-row")) {
    row.querySelector(".connection-state").textContent = model.state === "failed" ? "did not start" : model.state;
  } else {
  row.querySelector(".connection-url").textContent = managedModelText(model);
  }
  row.querySelector(".lamp").className = `lamp ${model.state === "running" ? "ready" : model.state === "loading" ? "amber" : model.state === "failed" ? "alarm" : ""}`;
  const stop = model.state === "loading" || model.state === "running", button = row.querySelector('[data-action="model-start"],[data-action="model-stop"]');
  button.dataset.action = stop ? "model-stop" : "model-start"; button.textContent = stop ? "Stop" : "Start";
}

function failedTestLine(discovery, id) {
  if (!discovery?.detail) return "";
  return `<p class="settings-note connection-test-failure alarm" role="status">${html(discovery.message)} <button type="button" class="error-details-link" data-action="error-details" data-detail-key="connection:${attr(id)}">details</button></p>`;
}

function connectionFormActions(kind, id) {
  return `<div class="settings-actions"><button type="button" data-action="edit-${kind}-save" data-id="${attr(id)}">Save</button><button type="button" data-action="edit-${kind}-cancel" data-id="${attr(id)}">Cancel</button></div>`;
}

function servers(context) {
  const connections = connectionList();
  const groups = [];
  for (const connection of connections) {
    const key = connection.server_group || `${String(connection.base_url || "").trim()}\u0000${connection.credential || connection.api_key || ""}`;
    let group = groups.find((candidate) => candidate.key === key);
    if (!group) { group = { key, connections: [] }; groups.push(group); }
    group.connections.push(connection);
  }
  const editorLabel = () => `<span class="connection-edit-label" aria-hidden="true">Edit</span>`;
  const value = (text, className = "") => `<span role="cell" class="${className}">${html(text)}</span>`;
  const rows = groups.map((group) => {
    const serverOpen = expanded.has(`server:${group.key}`);
    const first = group.connections[0];
    const managed = first.id === "installed-local" || first.start_command_set ? store.model_states?.[first.id] : null;
    if (managed && first.id === "installed-local") {
      const path = `connections.${first.id}.stop_when_idle_minutes`;
      const idle = drafts.has(path) ? drafts.get(path) : first.stop_when_idle_minutes ?? 60;
      const stop = managed.state === "running" || managed.state === "loading";
      const size = `${(Number(managed.bytes || 0) / 1024 ** 3).toFixed(1)} GB`;
      const failure = errors.get(`connections.${first.id}`) || errors.get(path);
      return `<section class="managed-model" data-managed-model="${attr(first.id)}"><div class="managed-model-line"><span class="lamp ${managed.state === "running" ? "ready" : managed.state === "loading" ? "amber" : managed.state === "failed" ? "alarm" : ""}"></span><strong>This computer</strong><span class="connection-url">${html(managedModelText(managed))}</span><span class="managed-model-actions"><button type="button" data-action="model-${stop ? "stop" : "start"}" data-id="${attr(first.id)}">${stop ? "Stop" : "Start"}</button><button type="button" data-action="install-local-model">Change</button><button type="button" data-action="model-remove" data-id="${attr(first.id)}" data-confirm="the downloaded model and free ${size} GB">Remove</button></span></div><div class="setting-row managed-model-idle"><label for="model-idle-${attr(first.id)}">stop when idle</label><input id="model-idle-${attr(first.id)}" class="setting-input number" type="number" step="1" min="0" data-path="${attr(path)}" data-kind="number" value="${attr(idle)}"><span>minutes · 0 = never</span></div>${failure ? errorMarkup(failure,`connection:${first.id}:refusal`,"connection-refusal alarm") : ""}</section>`;
    }
    const states = group.connections.map((connection) => connectionHealth(store, connection.id));
    const health = states.find((state) => state.word !== "ready") || states[0] || { lamp: "", word: "checking" };
    const serverRefusal = errors.get(`servers.${group.key}`) || "";
    const address = String(first.base_url || "").replace(/^https?:\/\//, "").replace(/\/$/, "") || "new server";
    const ids = group.connections.map((connection) => connection.id).join(",");
    const serverValue = (field) => {
      for (const connection of group.connections) {
        const path = `connections.${connection.id}.${field}`;
        if (drafts.has(path)) return drafts.get(path);
      }
      return first[field] ?? "";
    };
    const serverProtocol = String(serverValue("protocol"));
    const selectedCredential = String(serverValue("credential"));
    const credentials = new Set((context.credentialList || []).filter(entry => entry.kind === "key").map(entry => entry.name));
    if (selectedCredential) credentials.add(selectedCredential);
    const credentialOptions = ["", ...credentials].map(name => `<option value="${attr(name)}" ${name === selectedCredential ? "selected" : ""}>${html(name || "None")}</option>`).join("");
    const fieldErrors = group.connections.flatMap((connection) => ["base_url", "credential", "api_key", "protocol", "request_timeout_s", "start_command", "stop_command", "stop_when_idle_minutes"].map((field) => errors.get(`connections.${connection.id}.${field}`))).filter(Boolean);
    const serverError = errors.get(`servers.${group.key}`) || fieldErrors[0];
    const commandFields = first.local_server ? ["start_command", "stop_command"].map(field => {
      const label = field === "start_command" ? "start command" : "stop command";
      const hint = first[`${field}_set`] ? "stored" : field === "stop_command" ? "optional" : "";
      return `<div class="setting-row"><label>${label}</label><input aria-label="${label}" class="setting-input" type="password" autocomplete="off" data-server-key="${attr(group.key)}" data-server-ids="${attr(ids)}" data-server-field="${field}" data-kind="text" value="" placeholder="${hint}"></div>`;
    }).join("") + (first.start_command_set ? `<div class="setting-row"><label>stop when idle</label><input aria-label="Stop when idle" class="setting-input number" type="number" min="0" step="1" data-server-key="${attr(group.key)}" data-server-ids="${attr(ids)}" data-server-field="stop_when_idle_minutes" data-kind="number" value="${attr(serverValue("stop_when_idle_minutes") === "" ? 60 : serverValue("stop_when_idle_minutes"))}"><span>minutes · 0 = never</span></div>` : "") : "";
    const serverEditor = serverOpen ? `<section class="connection-editor server-editor" aria-label="${attr(address)} server settings"><div class="connection-fields connection-server-fields">
      <div class="setting-row"><label>address</label><input aria-label="Address" class="setting-input" data-server-key="${attr(group.key)}" data-server-ids="${attr(ids)}" data-server-field="base_url" data-kind="text" value="${attr(serverValue("base_url"))}"></div>
      <div class="setting-row"><label>credential</label><select class="setting-input" aria-label="Stored credential" data-server-key="${attr(group.key)}" data-server-ids="${attr(ids)}" data-server-field="credential" data-kind="text">${credentialOptions}</select></div>
      <div class="setting-row"><label>key</label>${secret(first, group.key, ids)}</div>
      <div class="setting-row"><label>protocol</label><select aria-label="Protocol" class="setting-input" data-server-key="${attr(group.key)}" data-server-ids="${attr(ids)}" data-server-field="protocol" data-kind="text">${["chat-completions", "anthropic-messages", "openai-responses"].map((value) => `<option value="${value}" ${serverProtocol === value ? "selected" : ""}>${value}</option>`).join("")}</select></div>
      <details class="server-defaults" data-connection-advanced="${attr(`server:${group.key}`)}" ${advancedConnections.has(`server:${group.key}`) ? "open" : ""}><summary>Advanced</summary>
      <div class="setting-row"><label>timeout</label><input aria-label="Timeout" class="setting-input number" type="number" step="1" data-server-key="${attr(group.key)}" data-server-ids="${attr(ids)}" data-server-field="request_timeout_s" data-kind="number" value="${attr(serverValue("request_timeout_s"))}"></div>
      ${commandFields}</details>
      ${serverError ? errorMarkup(serverError, `server:${group.key}:save`) : ""}
      ${connectionFormActions("server", group.key)}
    </div></section>` : "";
    const managedAction = managed ? `<button type="button" data-action="model-${["running","loading"].includes(managed.state) ? "stop" : "start"}" data-id="${attr(first.id)}">${["running","loading"].includes(managed.state) ? "Stop" : "Start"}</button>` : "";
    const name = first.label || address;
    return `<div class="connection-row server-row ${serverOpen ? "selected" : ""} ${serverRefusal ? "refused" : ""}" ${managed ? `data-managed-model="${attr(first.id)}"` : ""} data-action="server-toggle" data-id="${attr(group.key)}" role="row" tabindex="0" aria-expanded="${serverOpen}"><span class="connection-summary" role="presentation"><span role="cell" class="connection-name"><span class="lamp ${managed ? managed.state === "running" ? "ready" : managed.state === "loading" ? "amber" : managed.state === "failed" ? "alarm" : "" : health.lamp}"></span><strong>${html(name)}</strong></span><span role="cell" class="connection-url" title="${attr(first.base_url)}">${html(address)}</span>${value(managed ? managed.state === "failed" ? "did not start" : managed.state : health.word, "connection-state")}<span role="cell">${group.connections.length} model${group.connections.length === 1 ? "" : "s"} · ${editorLabel()}</span></span>${managedAction}${serverRefusal ? errorMarkup(serverRefusal, `server:${group.key}:refusal`, "connection-refusal alarm") : ""}</div>${serverEditor}<button type="button" class="connection-add-model" data-action="open-setup" data-server-id="${attr(first.id)}">Add model</button>`;
  }).join("");
  return `<div class="settings-table-title"><div class="settings-actions settings-connections-actions"><button type="button" data-action="model-list">Back to Models</button><button type="button" data-action="open-setup">Add server</button></div></div>
    <div class="connection-list models-table flat-model-list" role="table" aria-label="Servers">
      ${rows || '<p class="settings-note inline">No servers configured.</p>'}
    </div>`;
}

// item 345: where pictures are made — automatic (the chat's image model, else a
// configured one, local first), one named model, or a ComfyUI workflow — and a
// test that makes one picture the same way.
export let imageTestLine = "";
export function setImageTestLine(value) { imageTestLine = value; }
let imageTiming = null, imageTimeoutDraft = "", imageTesting = false;
export let imageReadiness = null;
export function setImageReadiness(value) { imageReadiness = value; }
export function setImageTiming(value) { imageTiming = value; }
export function setImageTimeoutDraft(value) { imageTimeoutDraft = value; }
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
  const value = (path, fallback = "") => String(drafts.has(path) ? drafts.get(path) : fallback);
  const provider = value("images.provider", store.config?.images?.provider || "");
  const selectedConnection = value("images.connection", store.config?.images?.connection || "");
  const selectedModel = value("images.model", store.config?.images?.model || "");
  const choice = provider === "comfyui" ? "comfyui" : selectedConnection;
  const imageConnection = connections.find((item) => item.id === selectedConnection);
  const options = [`<option value="" ${choice ? "" : "selected"}>automatic</option>`]
    .concat(connections.map((item) => `<option value="${attr(item.id)}" ${choice === item.id ? "selected" : ""}>${html(item.label)}</option>`))
    .concat([`<option value="comfyui" ${choice === "comfyui" ? "selected" : ""}>ComfyUI</option>`]);
  const modelOptions = [`<option value="" ${selectedModel ? "" : "selected"}>server default</option>`]
    .concat((imageConnection?.models || []).map((item) => `<option value="${attr(item.model)}" ${selectedModel === item.model ? "selected" : ""}>${html(item.model)}</option>`));
  const comfy = store.config?.images?.comfyui || {};
  const field = (key, label, placeholder) => `<label class="image-comfy-label">${html(label.replace(" (API format)", ""))} <input class="setting-input image-comfy-field" data-path="images.comfyui.${key}" data-kind="text" aria-label="${attr(label)}" placeholder="${attr(placeholder)}" value="${attr(value(`images.comfyui.${key}`, comfy[key] || ""))}"></label>`;
  const comfyFields = choice === "comfyui"
    ? `<span class="choice-row image-comfy-row">${field("url", "ComfyUI address", "http://127.0.0.1:8188")}${field("workflow", "Workflow file (API format)", "workflow.json")}${field("prompt_node", "Prompt node", "prompt node")}${field("output_node", "Output node", "output node")}${field("image_node", "Image input node", "image node (optional)")}<button type="button" data-action="images-save">Save</button></span>`
    : "";
  const test = `<button type="button" data-action="image-test" ${!imageTesting && !imageReadiness?.can_test ? "disabled" : ""}>${imageTesting ? "Stop test" : "Generate test image"}</button>${imageTestLine ? `<span class="settings-note inline" role="status">${html(imageTestLine)}</span>` : ""}`;
  const automatic = choice && imageReadiness?.state === "unavailable" ? '<button type="button" data-action="image-use-automatic">Use Automatic</button>' : "";
  const scope = imageReadiness?.chat_override
    ? `${imageReadiness.agent} · chat model override` : imageReadiness?.agent;
  const operation = imageReadiness?.state === "illustration" ? "Edit offline SVG"
    : imageReadiness?.edit ? (imageReadiness.edit_state === "untested" ? "Provider edits untested"
      : imageReadiness.edit_state && imageReadiness.edit_state !== "ready" ? "Provider edits unavailable" : "Generate and edit")
      : imageReadiness?.can_test ? "Generate only" : "";
  const contextLine = [scope, imageReadiness?.model, operation].filter(Boolean).join(" · ");
  const runLimit = Number(store.config?.run?.max_wall_clock_seconds) || 21600;
  const runLimitNote = imageTiming && (imageTiming.learning || imageTiming.timeout_ms / 1000 > runLimit)
    ? `<span class="settings-note">The chat run can end after ${runLimit.toLocaleString()} s.</span>` : "";
  const timing = imageTiming && !drafts.has("images.provider") ? `<span class="choice-row image-timing-row">
    <label>Timeout <input class="setting-input image-timeout" type="number" min="0.001" max="86400" step="0.001" aria-label="Image timeout in seconds" value="${attr(imageTimeoutDraft || (imageTiming.learning ? "" : imageTiming.timeout_ms / 1000))}"> s</label>
    <button type="button" data-action="image-timeout-save">Save timeout</button>
    <button type="button" data-action="image-timeout-learn">Learn</button>
    ${imageTiming.learning ? `<span role="status">Learning ${imageTiming.samples}/5 · no Agent_b timeout</span>` :
      imageTiming.samples === 5 ? `<span role="status">5/5 · average ${Number((imageTiming.average_ms / 1000).toFixed(3))} s · limit ${imageTiming.timeout_ms / 1000} s</span>` : ""}
  </span>` : "";
  return row("Image routing · all agents", `<span class="choice-row image-route-options"><select class="setting-input" aria-label="Image server" data-path="images.connection" data-kind="text">${options.join("")}</select>${choice && choice !== "comfyui" ? `<select class="setting-input" aria-label="Image model" data-path="images.model" data-kind="text">${modelOptions.join("")}</select>` : ""}${test}${automatic}</span>${contextLine ? `<span class="settings-note">${html(contextLine)}</span>` : ""}${comfyFields}${timing}${runLimitNote}`, "image-routing-row");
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
  return agents.map((agent) => `<button type="button" class="model-agent-link" data-action="settings-section" data-id="agents" data-agent-id="${attr(agentKey(agent))}">${html(agent.name)}</button>`).join("") || "Unused";
}

function connectionFields(connection, reason, discovery) {
  const id = connection.id;
  const p = `connections.${id}`;
	const fallbackPath = `${p}.fallback`;
	const selectedFallback = String(drafts.has(fallbackPath) ? drafts.get(fallbackPath) : connection.fallback || "");
	const fallbackOptions = [`<option value="" ${selectedFallback ? "" : "selected"}>none</option>`]
	  .concat(connectionList().filter((item) => item.id !== id).map((item) => `<option value="${attr(item.id)}" ${selectedFallback === item.id ? "selected" : ""}>${html(item.label)}</option>`));
	const fallbackControl = row("fallback", `<select class="setting-input" data-path="${attr(`connections.${id}.fallback`)}" data-kind="text">${fallbackOptions.join("")}</select>`, "", false);
	const usage = row("Used by", `<span class="connection-agent-view">${usedBy(id)}</span>`, "", false);
  const draftModel = drafts.has(`${p}.model`) ? String(drafts.get(`${p}.model`)).trim() : null;
  const shownModel = draftModel ?? (connection.model || "").trim();
  const modelSettings = (connection.models || []).find((item) => item.model === shownModel) || discovery?.modelDefaults?.[shownModel];
  const shown = modelSettings ? { ...connection, ...modelSettings, model: shownModel }
    : shownModel === connection.model ? connection : { ...connection, sampling:{}, context: { ...connection.context, n_ctx: 0 }, model: shownModel };
  const caps = shown.capabilities || {};
  const health = store.connection_health?.[id];
  const savedSlots = caps.findings?.some(value => value === "parallel capacity: measured" || value === "parallel capacity: default") ? 0 : caps.parallel_capacity;
  const reportedSlots = health?.slots_checked ? health.reported_slots : savedSlots;
  // item 356: Evaluate's measured number is used when none is typed, and recommended beside a typed one
  const measuredSlots = Number(connection.measurement?.runs_at_once || 0);
  const capacityOrigin = connection.max_concurrent > 0 ? "typed" : measuredSlots > 0 ? "measured" : reportedSlots > 0 ? "reported" : "default";
  const capacityInUse = connection.max_concurrent || measuredSlots || reportedSlots || 1;
  const capacityNote = `${capacityInUse} · ${capacityOrigin}${connection.max_concurrent > 0 && measuredSlots > 0 && measuredSlots !== connection.max_concurrent ? ` · recommended ${measuredSlots}` : ""}`;
  const llama = caps.server === "llama.cpp";
  const nativeSampling = ["anthropic-messages", "openai-responses"].includes(connection.protocol);
  const separateReasoningCap = connection.protocol === "anthropic-messages" ||
    (!nativeSampling && (caps.findings || []).some((value) => value.startsWith("server reasoning budget: accepted; key: ")));
  const reasoningCap = shown.reasoning.max_tokens || "";
  const extraSampling = llama || caps.findings?.includes("sampling top_k/min_p: accepted");
  const legacyLearnedLimit = caps.observed_byte_limit > 0 && !(caps.findings || []).some((value) => String(value).startsWith("usable ceiling:"));
  const verdict = { "reads images": "read a digit", "accepts images but does not read them": "accepted, did not read", rejected: "rejected" }[caps.vision];
  const visionFinding = verdict && caps.probed_at ? `probe: ${verdict} · ${String(caps.probed_at).slice(0, 10)}` : "";
  const findings = (caps.findings || [])
    .filter((value) => !legacyLearnedLimit || !String(value).startsWith("size limit:"))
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
	const feedback = "";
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
	const typedWindow = Number(shown.context.n_ctx || 0);
	const contextFact = serverWindow > 0 ? `blank: what the server reports (${serverWindow})${typedWindow > 0 && recommendedWindow > 0 && recommendedWindow !== typedWindow ? ` · recommended ${recommendedWindow}` : ""}` : "";
	const contextNote = contextFact || !contextProblem ? contextFact ? `<p class="settings-note">${html(contextFact)}</p>` : "" : `<p class="${contextProblem.startsWith("context unknown") ? "settings-note" : "field-error"}">${html(contextProblem)}</p>`;
	const contextPath = `${p}.context.n_ctx`;
	const contextValue = drafts.get(contextPath) ?? (shown.context.n_ctx || "");
	const contextControl = row("context size", `<input class="setting-input number" type="number" step="1" data-path="${attr(contextPath)}" data-kind="number" value="${attr(contextValue)}">${contextNote}`, "connection-context", false);
	const probing = !!discovery?.walking;
	const primaryActions = `<div class="connection-primary-actions settings-actions"><button type="button" class="connection-test ${probing ? "has-wait" : ""}" data-action="probe" data-id="${attr(id)}" ${probing ? "disabled" : ""}>${probing ? `<span class="probe-wait" data-probe-wait="${attr(id)}"></span>` : "Test"}</button></div>`;
	const advancedActions = `<div class="settings-actions"><button type="button" class="${discovery?.measureRunning ? "has-wait" : ""}" data-action="measure-connection" data-id="${attr(id)}">${discovery?.measureRunning ? `Stop<span class="probe-wait" data-harness-wait="${attr(id)}"></span>` : "Eval"}</button><button type="button" data-action="recommended-connection" data-id="${attr(id)}">Recommended</button></div>`;
	return `<div class="connection-fieldset connection-primary">${text(`${p}.label`, "name", connection.label, "text", false)}
    ${usage}
	${modelControl}${serverWindow > 0 ? "" : contextControl}
	${row("", primaryActions, "connection-primary-row", false)}${discoveryNote}</div>
	${feedback}${measurementResult}
	    <details class="connection-defaults" data-connection-advanced="${attr(id)}" ${advancedConnections.has(id) ? "open" : ""}><summary>Advanced</summary>
	    <div class="connection-fieldset connection-identity"><h4>Connection</h4>
	${serverWindow > 0 ? contextControl : ""}${imageControl}${advancedActions}
	${text(`${p}.extract_url`, "extract_url", connection.extract_url || "", "text", false)}
	${choices(`${p}.attachment_handling`, "attachment handling", ["auto", "native", "extract"], shown.attachment_handling || "auto", false)}
	${number(`${p}.max_concurrent`, "runs at once", connection.max_concurrent || "", "1", false, capacityNote, false, "number", false)}
    ${choices(`${p}.probe_mode`, "probe mode", ["full", "minimal", "off"], connection.probe_mode, false)}
	${fallbackControl}</div>
	    <div class="connection-fieldset connection-reasoning"><h4>Reasoning &amp; context</h4>
	    ${choices(`${p}.reasoning.control`, "control", ["auto", "chat_template_kwargs", "top_level", "server_flag", "none"], shown.reasoning.control, false)}
	    ${preserveControl(`${p}.reasoning.preserve`, shown.reasoning.preserve, caps, shown.measurement)}
	    ${number(`${p}.reasoning.max_tokens`, "reasoning cap", reasoningCap, "1", false, separateReasoningCap ? (reasoningCap ? "" : "1,024") : "Separate cap unavailable", false, "automatic:0", false)}
	    ${compactionControls(p, id, shown)}
	    </div>
    <div class="connection-fieldset connection-sampling"><h4>Sampling</h4><div class="sampling-grid"><div></div><div class="sampling-column">Thinking</div><div class="sampling-column">Non-thinking</div>${samplingRows}${unsentSampling.length ? `<p class="control-note sampling-note">Not sent to this server: ${unsentSampling.join(", ")}.</p>` : ""}</div></div>
    ${shown.system_prompt_override ? `<details class="connection-fieldset legacy-model-prompt"><summary>Legacy base template</summary><pre>${html(shown.system_prompt_override)}</pre></details>` : ""}
    <div class="connection-fieldset connection-capabilities"><h4>Capabilities</h4>
    <div class="findings"><span class="settings-note">${html(caps.probed_at || "not probed")}</span><ul>${findings || "<li>no findings</li>"}</ul></div>
	    ${reason && !contextProblem ? `<p class="field-error">${html(reason)}</p>` : ""}
	    </div></details>`;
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
  const compaction = Number(connection.context?.compact_at_pct) > 0 ? Number(connection.context.compact_at_pct) : Number(store.config?.context?.summary_pct || .9);
  const editing = context.modelEdits.has(id);
  return `<section class="connection-editor model-editor" aria-label="${attr(choice.name)} model detail">
    <dl class="model-context-facts model-context-primary">
      <dt>Usable input</dt><dd>${effective ? `${count(Math.max(0, effective - reserve))} tokens` : "Unknown"}</dd>
      <dt>Output reserve</dt><dd>${effective ? `${count(reserve)} tokens` : "Unknown"}</dd>
      <dt>Effective window</dt><dd>${effective ? `${count(effective)} tokens` : "Unknown"}</dd>
    </dl>
    <dl class="model-context-facts">
      <dt>Available context</dt><dd>${html(available)}${verified ? ` · <time datetime="${attr(verified)}">${html(new Date(verified).toLocaleString())}</time>` : ""}</dd>
      ${requested ? `<dt>Requested</dt><dd>${count(requested)} tokens</dd>` : ""}
      <dt>Compaction</dt><dd>${count(compaction * 100)}% <button type="button" data-action="settings-section" data-id="advanced">Advanced</button></dd>
    </dl>
    <details class="settings-advanced"><summary>Model and server details</summary><dl class="model-context-facts"><dt>Model ID</dt><dd>${html(choice.fullName)}</dd><dt>Server address</dt><dd>${html(connection.base_url)}</dd></dl></details>
    <div class="settings-actions model-context-actions"><button type="button" data-action="check-model-window" data-id="${attr(id)}" ${context.checkingWindows.has(id) ? "disabled" : ""}>${context.checkingWindows.has(id) ? "Checking…" : "Check again"}</button>${editing ? "" : `<button type="button" data-action="edit-model" data-id="${attr(id)}">Edit settings</button>`}</div>
    ${context.windowErrors.has(id) ? errorMarkup(context.windowErrors.get(id), `connection:${id}:window`) : ""}
    ${editing ? `<div class="connection-fields">${connectionFields(connection, connectionReason(connection), probeMessages.get(id))}${connectionFormActions("connection", id)}</div>` : ""}
  </section>`;
}

function models(context) {
  const choices = connectionList().map(connection => ({ connection, choice: modelChoice(connection) }));
  const counts = new Map();
  for (const { choice } of choices) {
    const key = `${choice.name}\u0000${choice.server}`;
    counts.set(key, (counts.get(key) || 0) + 1);
  }
  const rows = choices.map(({ connection, choice }) => {
    const { id } = connection;
    if (!choice.name || choice.name === "model") return "";
    if (counts.get(`${choice.name}\u0000${choice.server}`) > 1) choice.server = `${choice.server} · ${id}`;
    const opened = expanded.has(id);
    const health = connectionHealth(store, id);
    const managed = store.model_states?.[id];
    const refusal = errors.get(`connections.${id}`) || "";
    const rowClass = `connection-row model-row${opened ? " selected" : ""}${refusal ? " refused" : ""}`;
    const label = attr(choice.fullName);
    const target = attr([choice.name, choice.server].filter(Boolean).join(" · "));
    const status = managed?.state === "failed" ? "did not start" : managed?.state || health.word;
    const serverName = connection.id === "installed-local" ? "This computer" : connection.label || choice.server;
    return `<div class="${rowClass}" data-action="connection-toggle" data-id="${attr(id)}" role="row" tabindex="0" aria-expanded="${opened}">
      <span class="connection-summary" role="presentation"><strong role="cell" class="connection-name" title="${label}">${html(choice.name)}</strong><span role="cell" class="connection-state">${html(status)}</span><span role="cell" class="connection-url" title="${attr(choice.server)}">${html(serverName)}</span><span role="cell" class="connection-agent-view">${usedBy(id)}</span></span>
      <div class="connection-actions" role="cell"><button type="button" class="row-action" data-action="setting-menu-toggle" data-id="${attr(id)}" aria-label="Actions for ${target}" aria-haspopup="true" aria-expanded="false">⋯</button><div class="setting-menu model-action-menu raised" hidden><button type="button" data-action="duplicate-connection" data-id="${attr(id)}">${connectionIcons.duplicate} Duplicate</button><button type="button" data-action="remove-connection" data-id="${attr(id)}" data-confirm="${target}">${connectionIcons.trash} Delete</button></div></div>
      ${refusal ? errorMarkup(refusal, `connection:${id}:refusal`, "connection-refusal alarm") : ""}${!opened ? failedTestLine(probeMessages.get(id), id) : ""}
    </div>${opened ? modelDetail(connection, choice, context) : ""}`;
  }).join("");
  return `<div class="settings-table-title"><div class="settings-actions settings-connections-actions"><button type="button" data-action="open-setup">Add model</button><button type="button" data-action="manage-servers">Manage servers</button></div></div>
    <div class="connection-list models-table flat-model-list" role="table" aria-label="Assignable models">
      <div class="connection-table-head" role="row">${["Model", "Status", "Server", "Used by"].map(label => `<span role="columnheader">${label}</span>`).join("")}</div>
      ${rows || '<p class="settings-note inline">No models configured.</p><button type="button" data-action="run-first-setup">Run setup again</button>'}
    </div>`;
}

export function renderConnectionsPage(context) {
  useSettingsContext(context);
  return context.manageServers ? servers(context) : models(context);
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
  return `<p class="settings-note evaluation-grade" title="${attr(measurement.measured_at || "")}">grade ${html(evaluationGrade(measurement))}</p>`;
}
import { actionTable } from "./settings-action-table.js";

export const connectionActions = actionTable([
  "run-first-setup", "install-local-model", "new-model-save", "new-model-test", "new-model-detect", "new-model-cancel", "manage-servers", "model-list", "edit-model", "check-model-window",
  "connection-toggle", "server-toggle", "edit-connection-save", "edit-connection-cancel", "edit-server-save", "edit-server-cancel", "show-key", "probe", "measure-connection",
  "recommended-connection", "duplicate-connection",
  "remove-connection",
  "model-start", "model-stop", "model-remove",
]);
