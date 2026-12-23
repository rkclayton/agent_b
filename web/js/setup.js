import { acquireBrowserSessionToken } from "./browser-session.js";
import { localModelIndex } from "./local-recommendations.js";
import { applyBackground } from "./settings-chats.js";
import { agentKey, modelChoice } from "./panel-lifetime.js";
import { scoreMarkup } from "./local-score.js";

const root = document.getElementById("setup");
const connectionStatus = document.getElementById("connection");
const fullTools = ["read_file", "list_dir", "write_file", "edit_file", "search", "shell", "remember", "recall", "fetch_url", "web_search", "run_script", "call_service", "delegate"];
const suggestedContext = 8192;
let snapshot, detection, catalog, installState, remoteSetup = false;
let installError = "";
let installedIndex = "";
let automaticSetup = false;
let dependencyConfirm = "";
let screen = 1, connectionID = "";
let way = "", localChoice = false, installChoice = "", scoreResult = null, scoring = false;
let modelFile = "";
let stepAt = performance.now(), keyNeeded = false;
let serverSource = "", returnAgent = "", saving = false;
let addingFromSettings = false, more = false, installing = false, checking = false, contextNeedsInput = false;
let draft = { label: "My model", base_url: "http://127.0.0.1:8080", api_key: "", model: "", context: 0 };
let lookupSampling = false;
let checkRows = emptyRows(), models = [], modelDefaults = {}, failure = null, telemetryChoice = true;
const mutationToken = await acquireBrowserSessionToken();

root.addEventListener("click", click);
root.addEventListener("change", change);
root.addEventListener("input", input);
root.addEventListener("submit", (event) => {
  if (!event.target.matches("[data-key-retry]")) return;
  event.preventDefault();
  if (failure?.kind !== "key" || checking) return;
  draft.api_key = field("api-key");
  void runChecks(0);
});
document.querySelector(".shell-window-controls")?.addEventListener("click", (event) => {
  const action = event.target.closest(".shell-window-control")?.dataset.action;
  if (action) void request("/api/host-window", { action }).catch(showHeaderError);
});
void load();

function setupStep(step, failure = "none") {
  if (addingFromSettings || !telemetryChoice) return Promise.resolve();
  return request("/api/diagnostics/setup-step", { step, kind: draft.kind || draft.protocol || "unknown", failure }).catch(() => {});
}

function firstRunStep(step, outcome = "done", fields = {}) {
  if (addingFromSettings || !telemetryChoice || (!way && step !== "opened" && !(step === "way_chosen" && outcome === "left"))) return;
  const data = { step, outcome, ms: Math.min(86400000, Math.round(performance.now()-stepAt)), ...fields };
  stepAt = performance.now();
  if (step !== "opened" && way) data.way = way;
  void request("/api/diagnostics/first-run-step",data).catch(() => {});
}

function emptyRows() {
  return ["Server", "Model", "Context size", "Test message"].map((label) => ({ label, state: "wait", value: "" }));
}

async function load() {
  try {
    snapshot = await request("/api/state", undefined, "GET");
    if (snapshot.headless) {
      const windowControls = document.querySelector(".shell-window-controls");
      if (windowControls) windowControls.hidden = true;
    }
    applyBackground(snapshot.config?.background_color);
    const query = new URLSearchParams(location.search);
    addingFromSettings = query.get("from") === "settings";
    returnAgent = addingFromSettings ? query.get("agent") || "" : "";
    if (addingFromSettings) selectServer(query.get("server") || "");
    telemetryChoice = snapshot.config?.telemetry?.enabled !== false;
    void setupStep("opened");
    firstRunStep("opened");
    if (!addingFromSettings) {
      const agent = snapshot.config?.agents?.[0];
      const current = snapshot.connections?.find((item) => item.id === (agent?.model_assignment?.connection_id || agent?.b)) || snapshot.connections?.[0];
      if (current) {
        connectionID = current.id;
        draft = { label: current.label || "My model", base_url: current.base_url || draft.base_url, api_key: "", model: current.model || "", context: Number(current.context?.n_ctx || 0) };
      }
      const incoming = await request("/api/config/install-model", {}).catch(() => null);
      if (incoming?.base_url) {
        connectionID = "";
        draft = { label: "My model", base_url: withScheme(incoming.base_url), api_key: incoming.api_key || "", model: "", context: 0 };
        more = !!draft.api_key;
        automaticSetup = true;
        try {
          await startChecks(true);
          if (!failure && checkRows[3].state === "ok" && await finish()) return;
        } finally {
          automaticSetup = false;
        }
        way = "remote";
        screen = 2;
      }
    }
    render();
    void readInstallChoice();
  } catch (error) { showHeaderError(error); }
}

function render() {
  if (!snapshot || automaticSetup) return;
  root.innerHTML = `<section class="setup-wizard raised"><div class="setup-head"><span class="setup-step">${screen === 1 && localChoice ? 2 : screen} OF 3</span><button type="button" class="setup-x" data-action="close" title="Close setup" aria-label="Close setup">×</button></div>${screen === 1 ? chooseScreen() : screen === 2 ? checkingScreen() : readyScreen()}</section>`;
  if (screen === 2 && failure?.kind === "key") root.querySelector('[data-key-retry] input')?.focus();
  if (!remoteSetup && screen === 2 && failure?.index === 3 && /HTTP \d{3}/.test(failure.detail)) root.querySelector("details").open = true;
}

function chooseScreen() {
  const chosen = recommendedModel();
  const size = chosen?.ollama ? `${chosen.artifact.bytes / 1e9} GB` : chosen?.artifact?.bytes ? bytes(chosen.artifact.bytes) : chosen?.min_gib ? `${chosen.min_gib} GiB` : "";
  const installFact = chosen ? `${html(chosen.label)}${size ? ` · ${html(size)}` : ""}` + (!localRecommendationBytes(detection) ? " · Memory unknown, offering the smallest model." : "") : detection ? "No install model available." : "Checking this computer…";
  const dependency = installState?.phase === "dependency_missing" && installError;
  const dependencyRunning = installing && installState?.phase === "dependency_install";
  const progress = dependencyRunning ? "" : dependency
    ? dependencyConfirm ? `<div class="setup-dependency-confirm"><span>Download and install it from Microsoft? Windows will ask for permission.</span><div class="setup-line"><button type="button" data-action="dependency-install">Install</button><button type="button" data-action="dependency-cancel">Cancel</button></div></div>` : `<button type="button" data-action="dependency-confirm">Install it</button>`
    : installing
    ? `<div class="setup-progress"><progress max="${Number(installState?.total_bytes || 1)}" value="${Number(installState?.downloaded_bytes || 0)}"></progress><span class="setup-fact">${html(progressText())}</span><button type="button" data-action="cancel-install">Cancel</button></div>`
    : `<button type="button" class="setup-primary" data-action="install" ${chosen ? "" : "disabled"}>${installState?.phase?.startsWith("dependency_") && installError ? "Retry" : "Install"}</button>`;
  const dependencyStatus = dependencyRunning ? installState.text : installError;
  const found = detection?.installed_models || [];
  const best = localModelIndex(found, chosen?.id, localRecommendationBytes(detection));
  const selected = installedIndex === "" ? best : Number(installedIndex);
  const existing = found.length ? `<div class="setup-option"><strong>Use an installed model</strong><div class="setup-line"><select data-field="installed-model" aria-label="Installed model">${found.map((model, index) => `<option value="${index}" ${index === selected ? "selected" : ""}>${html(model.name)}</option>`).join("")}</select><button type="button" class="setup-primary" data-action="use-installed" ${installing ? "disabled" : ""}>Use</button></div></div>` : "";
  const updateOllama = installState?.phase === "ollama_update" ? ` <a href="https://ollama.com/download/windows" target="_blank" rel="noopener noreferrer">Get Ollama</a>` : "";
  const servers = new Map();
  for (const connection of snapshot.connections || []) {
    const key = connection.server_group || connection.id;
    if (connection.base_url && (!servers.has(key) || connection.id === serverSource)) servers.set(key, connection);
  }
  const serverOptions = [...servers.values()].map(connection => `<option value="${attr(connection.id)}" ${connection.id === serverSource ? "selected" : ""}>${html(modelChoice(connection).server)}</option>`).join("");
  const serverPicker = addingFromSettings && serverOptions ? `<label>Server <select data-field="server" aria-label="Server"><option value="">Add a server</option>${serverOptions}</select></label>` : "";
  const address = serverSource ? "" : `<input data-field="address" aria-label="Address" value="${attr(draft.base_url)}">`;
  const key = serverSource ? "" : `<label>API key</label><input data-field="api-key" aria-label="API key" type="password" autocomplete="off" value="${attr(draft.api_key)}">`;
  const fields = `<div class="setup-grid"><label>Name</label><input data-field="name" aria-label="Name" value="${attr(draft.label)}">${key}<label>Model</label><input data-field="model" aria-label="Model" value="${attr(draft.model)}"><label>Context size</label><input data-field="context" aria-label="Context size" type="number" value="${draft.context > 0 ? draft.context : ""}"></div>`;
  const install = detection?.supported === false ? '<span class="setup-fact">Local installation is unavailable on this host. Connect to a server.</span>' : `<span class="setup-fact">${installFact}</span>${progress}${dependencyStatus ? `<div class="setup-install-error" role="${dependencyRunning ? "status" : "alert"}">${html(dependencyStatus)}${updateOllama}</div>` : ""}`;
  if (!addingFromSettings) {
    const hardware = detection ? [detection.gpus?.[0]?.name || detection.hardware, detection.system_memory_bytes ? `${bytes(detection.system_memory_bytes)} memory` : "Memory unavailable"].filter(Boolean).join(" · ") : "Checking this computer…";
    const option = (action, title, detail) => `<button type="button" class="setup-way" data-action="${action}"><span>${html(title)}<small>${html(detail)}</small></span><span aria-hidden="true">›</span></button>`;
    const back = '<button type="button" class="setup-quiet" data-action="way-back">‹ Back</button>';
    if (!localChoice && !way) return `<h1>How do you want to connect?</h1>${option("way-local", "Use this PC", hardware)}${option("way-remote", "Remote or API", "Another computer or provider")}`;
    if (localChoice && !way) return `<h1>Use this PC</h1>${option("way-detect", "I have a model already", detection ? `${found.length} models found` : "Checking…")}${option("way-enter", "Tell me where it is", "Address or model file")}${option("way-install", "Install a model", "Choose one that fits this computer")}${back}`;
    if (way === "this_pc_detect") return `<h1>Choose a detected model</h1>${existing || '<p class="setup-fact">No models found. Start your model server, or enter its address.</p>'}${option("way-enter", "Tell me where it is", "Enter the address")}${back}`;
    if (way === "this_pc_install") {
      const fitting = fittingModels();
      const alternatives = fitting.slice(-2).reverse();
      return `<h1>This one fits your PC</h1><span class="setup-fact">${html(hardware)}</span>${alternatives.map((item,index) => `<label class="setup-option"><span><input type="radio" name="install-choice" data-field="install-choice" value="${attr(item.id)}" ${chosen?.id === item.id ? "checked" : ""}> ${html(item.label)}${index ? " · Smaller alternative" : ""}</span><small>${bytes(item.artifact?.bytes)} download</small></label>`).join("") || '<p>No compatible model is available. Choose another way.</p>'}<div class="setup-option">${install}</div>${back}`;
    }
    const file = way === "this_pc_enter" ? `<div class="setup-option"><label for="setup-model-file">GGUF model file</label><div class="setup-line"><input id="setup-model-file" data-field="model-file" value="${attr(modelFile)}" placeholder="Full path to model file"><button type="button" data-action="install-file" ${installing ? "disabled" : ""}>Use file</button></div>${installing ? progress : ""}${installError ? `<div role="alert" class="setup-install-error">${html(installError)}</div>` : ""}</div>` : "";
    return `<h1>${way === "remote" ? "Remote or API" : "Tell me where it is"}</h1><div class="setup-option"><label>Server address</label><div class="setup-line">${address}<button type="button" data-action="connect">Connect</button></div></div>${file}${back}`;
  }
  return `<h1>${addingFromSettings ? "Add model" : "Set up a model"}</h1>${existing}<div class="setup-option"><strong>Install on this computer</strong>${install}</div><div class="setup-option"><strong>Connect to a server</strong>${serverPicker}<div class="setup-line">${address}<button type="button" data-action="connect">Connect</button></div><button type="button" class="setup-more" data-action="more">More options ${more ? "⌄" : "›"}</button>${more ? fields : ""}</div>`;
}

function checkingScreen() {
  return `<h1>Checking your model</h1><div class="setup-checks">${checkRows.map((row, index) => checkRow(row, index)).join("")}</div><div class="setup-foot"><button type="button" class="setup-quiet setup-back" data-action="back">Back</button>${failure && failure.kind !== "key" ? `<button type="button" data-action="retry">Try again</button>` : ""}${!checking && failure?.kind !== "key" && (remoteSetup || !failure && checkRows[3].state === "ok") ? `<button type="button" class="setup-primary" data-action="next" ${checksReady() ? "" : "disabled"}>Next</button>` : ""}</div>`;
}

function checkRow(row, index) {
  const mark = row.state === "ok" ? "✓" : row.state === "bad" ? "×" : "·";
  let value = html(row.value);
  if (index === 1 && row.state === "pick") value = `<select data-field="model-pick" aria-label="Model"><option value=""></option>${models.map((model) => `<option value="${attr(model)}">${html(model)}</option>`).join("")}</select>`;
  if (index === 2 && contextNeedsInput) value = `<span class="setup-line"><input data-field="context-pick" aria-label="Context size" type="number" value="${draft.context || suggestedContext}"><span class="setup-fact">suggested</span></span>`;
  if (row.state === "bad") value = `<span class="setup-failure-line">${html(row.value)}</span>${failure?.detail && failure.detail !== row.value ? `<details><summary>details</summary><span>${html(failure.detail)}</span></details>` : ""}`;
  if (row.state === "bad" && failure?.kind === "key") value += `<form class="setup-line" data-key-retry><input data-field="api-key" aria-label="API key" type="password" autocomplete="off" value="${attr(draft.api_key)}" required><button type="submit">Continue</button></form>`;
  if (remoteSetup && failure?.index < 2 && index === 1) value += `<input data-field="manual-model" aria-label="Model" placeholder="Model name" value="${attr(draft.model)}">`;
  return `<div class="setup-check ${row.state}"><span class="setup-mark">${mark}</span><span>${html(row.label)}</span><span class="setup-check-value">${value}</span></div>`;
}

function readyScreen() {
  const diagnostics = addingFromSettings ? "" : `<button type="button" class="setup-switch ${telemetryChoice ? "on" : ""}" role="switch" aria-checked="${telemetryChoice}" data-action="telemetry"></button><span>Send anonymous diagnostics</span>`;
  return `<h1>${addingFromSettings ? "Save model" : "Agent_b is ready"}</h1>${scoring ? '<p role="status">Measuring this model…</p>' : scoreResult ? scoreMarkup(scoreResult) : ""}<div class="setup-check ok"><span class="setup-mark">✓</span><span>${draft.model ? "Model" : "Server"}</span><span class="setup-check-value">${html(draft.model || draft.base_url)} · ${Number(draft.context).toLocaleString()} context</span></div>${diagnostics ? `<div class="setup-line">${diagnostics}</div>` : ""}<div class="setup-foot"><button type="button" class="setup-quiet setup-back" data-action="back" ${saving || scoring ? "disabled" : ""}>Back</button><button type="button" class="setup-primary" data-action="finish" ${saving || scoring ? "disabled" : ""}>${addingFromSettings ? "Save" : "Start chatting"}</button></div>`;
}

async function measureLocal() {
  scoring = true; scoreResult = null; render();
  try {
    await saveCheckedConnection();
    await request("/api/eval/measure", { connection_id: connectionID });
    while (scoring) {
      await delay(500);
      const state = await request(`/api/eval/measure?connection_id=${encodeURIComponent(connectionID)}`, undefined, "GET");
      if (!state.running) { scoreResult = state.result?.score || { error: state.error || "The five measurements were unavailable." }; firstRunStep("score_shown",scoreResult.error ? "failed" : "done",scoreResult.error ? {failure_class:"other"} : {}); break; }
    }
  } catch (error) { scoreResult = { error: error.message }; }
  finally { scoring = false; render(); }
}


async function click(event) {
  const action = event.target.closest("[data-action]")?.dataset.action;
  if (!action) return;
  if (action === "close") return closeSetup();
  if (action === "way-local") { localChoice = true; way = ""; return render(); }
  if (action === "way-back") { firstRunStep("way_chosen","left"); if (way) way = ""; else localChoice = false; return render(); }
  if (action.startsWith("way-")) { way = {"way-remote":"remote", "way-detect":"this_pc_detect", "way-enter":"this_pc_enter", "way-install":"this_pc_install"}[action]; firstRunStep("way_chosen"); if (way === "this_pc_detect") firstRunStep("detect","done",{found: Math.min(50,new Set((detection?.installed_models || []).map(item=>item.base_url)).size)}); return render(); }
  if (action === "more") { captureDraft(); more = !more; return render(); }
  if (action === "connect") { captureDraft(); if (draft.base_url) return startChecks(true); return root.querySelector('[data-field="address"]')?.focus(); }
  if (action === "install") return installModel();
  if (action === "install-file") { modelFile = field("model-file"); if (modelFile) return installModel("",modelFile); }
  if (action === "use-installed") {
    const picked = detection?.installed_models?.[Number(field("installed-model"))];
    if (!picked) return;
    serverSource = ""; connectionID = "";
    draft = { label: picked.name, model: picked.name, base_url: picked.base_url, api_key: "", context: 0 };
    return startChecks();
  }
  if (action.startsWith("dependency-") && !event.isTrusted) return;
  if (action === "dependency-confirm") { try { dependencyConfirm = (await request("/api/model-install", { action })).confirmation; render(); } catch (error) { showHeaderError(error); } return; }
  if (action === "dependency-cancel") { dependencyConfirm = ""; await request("/api/model-install", undefined, "DELETE"); return render(); }
  if (action === "dependency-install" && dependencyConfirm) return installModel(dependencyConfirm);
  if (action === "cancel-install") return cancelInstall();
  if (action === "back") { screen = Math.max(1, screen - 1); failure = null; return render(); }
  if (action === "retry") return runChecks(failure?.index || 0);
  if (action === "next" && checksReady()) {
    if (!(draft.context > 0)) draft.context = suggestedContext;
    screen = 3; render();
    if (!addingFromSettings && way !== "remote") return measureLocal();
    return;
  }
  if (action === "telemetry") { telemetryChoice = !telemetryChoice; return render(); }
  if (action === "finish") return finish();
}

function change(event) {
  if (event.target.matches('[data-field="install-choice"]')) { installChoice = event.target.value; return render(); }
  if (event.target.matches('[data-field="installed-model"]')) installedIndex = event.target.value;
  if (event.target.matches('[data-field="server"]')) {
    selectServer(event.target.value);
    render();
    return;
  }
  if (event.target.matches('[data-field="model-pick"]')) {
    draft.model = event.target.value;
    if (draft.model) { checking = true; void continueAfterModel().finally(() => { checking = false; render(); }); }
  }
}

function selectServer(id) {
  const source = snapshot.connections?.find(connection => connection.id === id);
  serverSource = source?.id || "";
  if (!id && !addingFromSettings) return;
  draft = { label: source?.label || "My model", base_url: source?.base_url || "http://127.0.0.1:8080", api_key: "", model: "", context: 0 };
}

function input(event) {
  if (event.target.matches('[data-field="manual-model"]')) draft.model = event.target.value.trim();
  if (!event.target.matches('[data-field="context-pick"]')) return;
  draft.context = Number(event.target.value || 0);
  checkRows[2] = { label: "Context size", state: draft.context > 0 ? "ok" : "wait", value: draft.context > 0 ? draft.context.toLocaleString() : "" };
  const next = root.querySelector('[data-action="next"]');
  if (next) next.disabled = !checksReady();
}

function captureDraft() {
  if (!serverSource && root.querySelector('[data-field="address"]')) draft.base_url = withScheme(field("address"));
  draft.label = field("name") || draft.label;
  if (more && !serverSource) draft.api_key = field("api-key");
  if (more) draft.model = field("model");
  const context = Number(field("context") || draft.context || 0);
  if (context > 0) draft.context = context;
}

async function readInstallChoice() {
  try {
    const [local, install] = await Promise.all([request("/api/local-detection?models=1", undefined, "GET").catch(() => ({})), request("/api/model-install", undefined, "GET")]);
    detection = local; catalog = install.catalog; installState = install.state;
  } catch { detection = {}; catalog = { models: [] }; }
  if (screen === 1) {
    captureDraft();
    render();
  }
}

function recommendedModel() {
  const fitting = fittingModels();
  return fitting.find(item => item.id === installChoice) || fitting.at(-1) || null;
}

function fittingModels() {
  if (!catalog?.models?.length) return [];
  const available = Math.floor(Number(localRecommendationBytes(detection)) / 2 ** 30);
  return catalog.models.filter(item => available ? available >= item.min_gib : item.min_gib === 0);
}

async function installModel(confirmation = "", file = "") {
  const model = recommendedModel();
  if (!model && !file) return;
  installing = true;
  installError = "";
  dependencyConfirm = "";
  installState = { running: true, phase:confirmation ? "dependency_install" : "queued", text:confirmation ? "Installing the Visual C++ runtime…" : "", total_bytes: model?.artifact?.bytes || 1, downloaded_bytes: 0 };
  render();
  try {
    await request("/api/model-install", confirmation ? { action:"dependency-install", confirmation } : file ? { model_file:file, backend:localBackend(detection).backend } : { model_id: model.id, backend: localBackend(detection).backend });
    while (installing) {
      await delay(300);
      installState = (await request("/api/model-install", undefined, "GET")).state;
      if (!installState.running) break;
      render();
    }
    if (!installing || installState.phase === "cancelled") return;
    if (installState.error) throw new Error(installState.error);
    firstRunStep("download");
    snapshot = await request("/api/state", undefined, "GET");
    serverSource = "";
    connectionID = installState.connection_id;
    const saved = snapshot.connections?.find((item) => item.id === connectionID);
    draft = { label: saved?.label || "My model", base_url: saved?.base_url || installState.base_url, api_key: "", model: saved?.model || installState.model, context: Number(saved?.context?.n_ctx || installState.context?.n_ctx || 0) };
    installing = false;
    await startChecks();
  } catch (error) { installing = false; installError = error.message || String(error); firstRunStep("download","failed",{failure_class:"other"}); render(); }
}

async function cancelInstall() {
  try { installState = await request("/api/model-install", undefined, "DELETE"); } catch (error) { showHeaderError(error); }
  installing = false;
  render();
}

async function closeSetup() {
  firstRunStep(screen === 2 ? "test" : screen === 3 ? "score_shown" : "way_chosen","left");
  if (scoring && connectionID) { scoring = false; await request(`/api/eval/measure?connection_id=${encodeURIComponent(connectionID)}`, undefined, "DELETE").catch(()=>{}); }
  if (installing) await cancelInstall();
  location.href = addingFromSettings ? settingsReturn() : "/chat?setup=skip&from=setup";
}

function settingsReturn() {
  return `/chat?setup=skip#settings/${returnAgent ? `agents?agent=${encodeURIComponent(returnAgent)}` : "models"}`;
}

async function startChecks(connect = false) {
  remoteSetup = !addingFromSettings && (way === "remote" || automaticSetup && connect);
  screen = 2; checking = true; failure = null; checkRows = emptyRows(); models = []; modelDefaults = {}; lookupSampling = false; contextNeedsInput = false; render();
  await runChecks(0);
}

async function runChecks(from) {
  checking = true; failure = null;
  for (let index = from; index < checkRows.length; index++) checkRows[index] = { ...checkRows[index], state: "wait", value: "" };
  render();
  try {
    if (from <= 1) {
      void setupStep("address_entered");
      const result = await listModels();
      firstRunStep("models_listed","done",{key_needed:keyNeeded});
      checkRows[0] = { label: "Server", state: "ok", value: "answered" };
      models = result.models || [];
      modelDefaults = result.model_defaults || {};
      lookupSampling = result.sampling_lookup;
      draft.protocol = result.protocol;
      draft.kind = result.server_kind;
      if (!models.length) return failRow(1, "No model is loaded on that server.", result.message || "The server listed no models.");
      if (!draft.model && models.length > 1) { checkRows[1] = { label: "Model", state: "pick", value: "" }; checking = false; return render(); }
      if (!draft.model) draft.model = models[0];
      if (!models.includes(draft.model)) {
        void setupStep("model_chosen", "model_missing");
        return failRow(1, "No model is loaded on that server.", `The server did not list ${draft.model}.`);
      }
      checkRows[1] = { label: "Model", state: "ok", value: draft.model };
      const published = Number(modelDefaults?.[draft.model]?.context?.n_ctx || 0);
      if (draft.context <= 0) draft.context = published || suggestedContext;
      contextNeedsInput = published <= 0;
      checkRows[2] = { label: "Context size", state: draft.context > 0 ? "ok" : "wait", value: contextNeedsInput ? "" : draft.context.toLocaleString() };
      render();
    }
    await runTestMessage();
  } catch (error) {
    const detail = error.message || String(error);
    if (error.status === 401 || error.status === 403 || /refused (?:the )?(?:api )?key|(?:401|403)/i.test(detail)) return keyFailure(detail);
    return failRow(0, remoteSetup && error.status ? "Could not list models." : "Nothing answered at that address.", detail);
  } finally { checking = false; render(); }
}

async function listModels() {
  const entered = draft.base_url;
  const candidates = [entered];
  if (!addingFromSettings && !draft.api_key) {
    const url = new URL(entered);
    if (url.pathname.endsWith("/v1/models")) { url.pathname = url.pathname.slice(0,-7); candidates.unshift(url.toString()); }
    if (!url.port && url.protocol === "http:") {
      for (const port of [8080,11434,1234]) { const variant = new URL(url); variant.port = port; candidates.push(variant.toString()); }
      const secure = new URL(url); secure.protocol = "https:"; candidates.push(secure.toString());
    }
  }
  const tried = [];
  let last;
  for (const base of new Set(candidates)) {
    tried.push(base);
    try {
      const result = await request(`/api/connections/${encodeURIComponent(serverSource || connectionID || "setup-model")}/models`, { base_url: base, api_key: draft.api_key, check_window: true, setup: !addingFromSettings && telemetryChoice });
      draft.base_url = base;
      firstRunStep("address","done",{address_fixed:base!==entered});
      return result;
    } catch (error) {
      last = error;
      if (error.status === 401 || error.status === 403 || /(?:401|403)/.test(error.message)) { draft.base_url = base; keyNeeded = true; firstRunStep("key","failed",{failure_class:"auth"}); throw error; }
    }
  }
  if (tried.length > 1) last.message += ` Tried: ${tried.join(", ")}.`;
  firstRunStep("address","failed",{address_fixed:tried.length>1,failure_class:"unreachable"});
  throw last;
}

async function continueAfterModel() {
  checkRows[1] = { label: "Model", state: "ok", value: draft.model };
  const published = Number(modelDefaults?.[draft.model]?.context?.n_ctx || 0);
  if (draft.context <= 0) draft.context = published || suggestedContext;
  contextNeedsInput = published <= 0;
  checkRows[2] = { label: "Context size", state: "ok", value: contextNeedsInput ? "" : draft.context.toLocaleString() };
  render();
  await runTestMessage();
}

function setupSampling() {
  if (!remoteSetup) return undefined;
  const saved = snapshot.connections?.find(c => c.id===connectionID && c.base_url===draft.base_url && c.model===draft.model);
  return saved?.sampling || modelDefaults[draft.model]?.sampling;
}

async function runTestMessage() {
  void setupStep("model_chosen");
  firstRunStep("model_chosen");
  if (lookupSampling) {
    try {
      const selected = await request(`/api/connections/${encodeURIComponent(serverSource || connectionID || "setup-model")}/models`, { base_url:draft.base_url, api_key:draft.api_key, check_window:true, selected_model:draft.model });
      modelDefaults = selected.model_defaults || modelDefaults;
    } catch { /* Metadata is optional. */ }
  }
  try {
    const answer = await request(`/api/connections/${encodeURIComponent(serverSource || connectionID || "setup-model")}/probe`, { base_url: draft.base_url, model: draft.model, api_key: draft.api_key, request_timeout_s: 30, setup: true, setup_kind: draft.kind, sampling: setupSampling() });
    if (answer.status !== "passed") throw new Error(answer.message || "The model returned no text.");
    checkRows[3] = { label: "Test message", state: "ok", value: "answered" };
    firstRunStep("test");
    render();
  } catch (error) {
    const detail = error.message || String(error);
    firstRunStep("test", "failed", {failure_class: error.status === 401 || error.status === 403 ? "auth" : "other"});
    if (error.status === 401 || error.status === 403 || /refused (?:the )?(?:api )?key|(?:401|403)/i.test(detail)) return keyFailure(detail);
    if (remoteSetup) return failRow(3, detail.split(/\r?\n/)[0], detail);
    if (/no models|model.*not.*served|choose a listed model/i.test(detail)) return failRow(1, "No model is loaded on that server.", detail);
    return failRow(3, "The model did not answer.", detail);
  }
}

async function saveCheckedConnection() {
  if (!(draft.context > 0)) return;
  if (serverSource) {
    const id = uniqueID("setup-model");
    snapshot.config = await request(`/api/connections/${encodeURIComponent(serverSource)}/duplicate`, { id, label: draft.label || draft.model, model: draft.model, context_size: draft.context });
    connectionID = id;
    serverSource = "";
    return;
  }
  if (!connectionID || !snapshot.config?.connections?.some(item => item.id === connectionID && item.base_url === draft.base_url)) {
    connectionID = uniqueID("setup-model");
  }
  const current = snapshot.config?.connections?.find((item) => item.id === connectionID) || {};
  const next = { ...current, id: connectionID, label: draft.label || "My model", base_url: draft.base_url, model: draft.model, context: { ...(current.context || {}), n_ctx: draft.context } };
  if (setupSampling()) next.sampling = setupSampling();
  if (draft.protocol) next.protocol = draft.protocol;
  if (String(next.api_key || "").includes("••••")) delete next.api_key;
  if (draft.api_key) next.api_key = draft.api_key;
  const patch = { connections: [next] };
  if (!snapshot.config?.agents?.length) patch.agents = savedConnectionAgents("");
  snapshot.config = await request("/api/config", patch);
  snapshot = await request("/api/state", undefined, "GET");
}

function keyFailure(detail) {
  more = true;
  return failRow(0, draft.api_key ? "The server refused the key." : "The server asks for an API key.", detail, "key");
}

function failRow(index, line, detail, kind = "") {
  checkRows[index] = { label: checkRows[index].label, state: "bad", value: line };
  for (let next = index + 1; next < checkRows.length; next++) checkRows[next] = { ...checkRows[next], state: "wait", value: "" };
  failure = { index, detail, kind }; checking = false; render();
}

function checksReady() { return !checking && !failure && draft.context > 0 && checkRows.every((row) => row.state === "ok"); }

async function finish() {
  if (saving || !checksReady()) return;
  saving = true;
  render();
  try {
    try { await saveCheckedConnection(); } catch (error) { void setupStep("connection_saved", "other"); throw error; }
    if (addingFromSettings) {

      location.href = settingsReturn();
      return;
    }
    const patch = { agents: savedConnectionAgents(), telemetry: { ...(snapshot.config?.telemetry || {}), enabled: telemetryChoice } };
    snapshot.config = await request("/api/config", patch);
    await setupStep("connection_saved");
    firstRunStep("connected");
    snapshot = await request("/api/state", undefined, "GET");
    if (remoteSetup && !draft.model) return await closeSetup();
    const agent = snapshot.config?.agents?.[0];
    if (!Object.keys(snapshot.sessions || {}).length && agent) {
      const agentID = agentKey(agent);
      const created = await request("/api/sessions", { label: "main", agent_id: agentID, connection_id: connectionID });
      firstRunStep("first_chat");
      location.href = `/chat?session=${encodeURIComponent(created.id || created.session?.id || "main")}`;
      return true;
    }
    location.href = "/chat";
    return true;
  } catch (error) { showHeaderError(error); }
  finally { saving = false; render(); }
}

function savedConnectionAgents() {
  const [current, ...others] = snapshot.config?.agents || [];
  const agent = current || { name: "Agent_b", toolset: fullTools };
  return [agent, ...others];
}

function progressText() { const done = Number(installState?.downloaded_bytes || 0), total = Number(installState?.total_bytes || 0); return total > 0 ? `${bytes(done)} of ${bytes(total)}` : ""; }
// item 38m: an address typed as host:port, as a server prints it, is completed with http://
function withScheme(value) { return value && !/^[a-z][a-z0-9+.-]*:\/\//i.test(value) ? `http://${value}` : value; }
function field(name) { return root.querySelector(`[data-field="${name}"]`)?.value?.trim() || ""; }
function uniqueID(base) { let id = base, n = 2; while (snapshot.config?.connections?.some((item) => item.id === id)) id = `${base}-${n++}`; return id; }
function localBackend(report = {}) { const gpus = report.gpus || []; if (report.accelerators?.cuda) return { backend: "cuda", gpu: gpus.find((item) => item.vendor === "NVIDIA") || gpus[0] }; if (report.accelerators?.vulkan) return { backend: "vulkan", gpu: gpus[0] }; return { backend: "cpu", gpu: null }; }
function localRecommendationBytes(report = {}) { return localBackend(report).gpu?.vram_bytes || report.system_memory_bytes || 0; }
function bytes(value) { const gib = Number(value || 0) / 2 ** 30; return `${gib >= 1 ? gib.toFixed(1) : (Number(value || 0) / 2 ** 20).toFixed(0)} ${gib >= 1 ? "GiB" : "MiB"}`; }
function delay(ms) { return new Promise((resolve) => setTimeout(resolve, ms)); }
function showHeaderError(error) { connectionStatus.textContent = error.message || String(error); connectionStatus.className = "alarm"; }
function html(value) { return String(value ?? "").replace(/[&<>"']/g, (character) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[character]); }
function attr(value) { return html(value); }

async function request(path, body, method = "POST") {
  const options = { method, headers: {}, keepalive: path === "/api/diagnostics/first-run-step" };
  if (method !== "GET" && method !== "HEAD") options.headers["X-AgentB-Mutation-Token"] = mutationToken;
  if (body !== undefined) { options.headers["Content-Type"] = "application/json"; options.body = JSON.stringify(body); }
  const response = await fetch(path, options);
  const value = await response.json().catch(() => ({}));
  if (!response.ok) { const error = new Error(value.error || `HTTP ${response.status}`); error.status = response.status; throw error; }
  return value;
}
