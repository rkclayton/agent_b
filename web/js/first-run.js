// Item 3cx: what the window shows while no model is set up, and the short way
// from there to a first chat. plan design: first-run.html. Settings' own Add
// model page is separate and unchanged.
import { api, reduce, setSelection, store, subscribe } from "./bus.js";
import { largestFitting } from "./local-recommendations.js";
import { agentKey, assignedConnection, firstAgentTools } from "./panel-lifetime.js";
import { html, scoreView } from "./score-view.js";
import { openSettings } from "./settings.js";

const root = document.getElementById("first-run");
const connectionID = "setup-model";
const suggestedContext = 8192;
const gigabytes = (bytes) => (Number(bytes || 0) / 2 ** 30).toFixed(bytes > 100 * 2 ** 30 ? 0 : 1).replace(/\.0$/, "");

// The ways to connect are a list, so another one is one entry here.
const connectWays = [
  { screen: "pc", title: "Use this PC", note: () => hardwareLine() },
  { screen: "remote", title: "Remote or API", note: () => "another machine, or a provider", way: "remote" },
];
const pcWays = [
  { screen: "models", title: "I have a model already", note: () => foundLine(), way: "this_pc_detect" },
  { screen: "where", title: "Tell me where it is", note: () => "address, or a model file", way: "this_pc_enter" },
  { screen: "install", title: "Install a model", note: () => "picks one that fits this PC", way: "this_pc_install" },
];
const backTo = { connect: "ask", pc: "connect", remote: "connect", models: "pc", where: "pc", install: "pc" };

let screen = "ask", way = "", busy = false, problem = null, since = Date.now(), run = 0;
let hardware = null, looking = null, catalog = [], install = null, confirmation = "", picked = 0;
let address = "", key = "", found = null, needsKey = false, model = "", measured = null, assumed = false, progress = "";
let openedOnce = false, seenChat = "";

const failures = {
  unreachable: ["Nothing answered there.", "The server may be off, or the address or port is different."],
  timeout: ["The server took too long to answer.", "It may be busy or still starting."],
  tls: ["The secure connection failed.", "This PC does not trust the server's certificate."],
  auth: ["The server refused that key.", "Check the key, or make a new one with the provider."],
  http_4xx: ["Something answered, but it is not a model server.", "The port or the path may be different."],
  http_5xx: ["The server reported an error of its own.", "It may need a restart."],
  no_model: ["The server answered, but no model is loaded.", "Load a model there first."],
  model_missing: ["The server no longer lists that model.", "Pick another one."],
  other: ["That did not work.", "The details say what the server answered."],
};

function hardwareLine() {
  if (!hardware) return "checking what it has…";
  const gpu = bestGPU(), ram = hardware.system_memory_bytes;
  return [gpu?.name?.replace(/^(NVIDIA GeForce|NVIDIA|AMD Radeon|AMD) /, ""), gpu?.vram_bytes ? `${gigabytes(gpu.vram_bytes)} GB` : "", ram ? `${gigabytes(ram)} GB memory` : ""].filter(Boolean).join(" · ") || "its hardware could not be read";
}
function bestGPU() {
  const gpus = hardware?.gpus || [];
  return hardware?.accelerators?.cuda && gpus.find((gpu) => gpu.vendor === "NVIDIA") || [...gpus].sort((a, b) => (b.vram_bytes || 0) - (a.vram_bytes || 0))[0];
}
const backend = () => hardware?.accelerators?.cuda ? "cuda" : hardware?.accelerators?.vulkan ? "vulkan" : "cpu";
const local = () => hardware?.installed_models || [];
const servers = () => new Set(local().map((item) => item.base_url)).size;
function foundLine() {
  if (!hardware) return "looking…";
  const names = local().slice(0, 2).map((item) => item.name);
  return names.length ? `found ${local().length} · ${names.join(" · ")}` : "none is running now";
}

// step: every step reports how it was left and how long it took; nothing typed leaves
function step(name, outcome = "done", extra = {}) {
  const now = Date.now(), body = { step: name, outcome, ms: Math.min(now - since, 86400000), ...(way ? { way } : {}), ...extra };
  since = now;
  return fetch("/api/first-run/step", { method: "POST", keepalive: true, headers: { "Content-Type": "application/json", "X-AgentB-Mutation-Token": store.mutation_token }, body: JSON.stringify(body) }).catch(() => {});
}
const stepOf = { connect: "way_chosen", pc: "way_chosen", models: "model_chosen", where: "address", remote: "address", install: "download", testing: "test", score: "score_shown" };

function go(next) {
  screen = next; problem = null; busy = false;
  render(true);
}

async function look() {
  looking ||= (async () => {
    const [facts, installs] = await Promise.all([api("/api/local-detection?models=1", undefined, "GET").catch(() => ({})), api("/api/model-install", undefined, "GET").catch(() => ({}))]);
    hardware = facts || {};
    catalog = installs.catalog?.models || [];
    if (installs.state?.running) install = installs.state;
  })().finally(() => { looking = null; if (screen !== "ask") render(); });
  return looking;
}

function offered() {
  const bytes = backend() !== "cpu" && bestGPU()?.vram_bytes || hardware?.system_memory_bytes || 0;
  const best = largestFitting(catalog, bytes / 2 ** 30) || catalog[0];
  const smaller = catalog[catalog.indexOf(best) - 1];
  return [best, smaller].filter(Boolean);
}

function fail(kind, detail = "", lines = failures[kind] || failures.other, extra = {}) {
  problem = { kind, line: lines[0], cause: lines[1], detail, ...extra };
  busy = false;
  render(true);
}

async function find() {
  if (busy) return;
  const typed = address.trim();
  if (!typed) return root.querySelector("[data-field=address]")?.focus();
  if (way === "this_pc_enter" && /\.gguf\x22?$/i.test(typed)) return startFile(typed);
  busy = true; problem = null; found = null; render();
  const mine = ++run, hadKey = !!key;
  try {
    const result = await api("/api/first-run/find", { address: typed, api_key: key });
    if (mine !== run) return;
    busy = false;
    if (result.needs_key && !hadKey) {
      void step("address", "done", { address_fixed: result.fixed });
      needsKey = true; found = { base_url: result.base_url, models: [] };
      return render(true);
    }
    if (result.failure_class) {
      void step(hadKey && result.needs_key ? "key" : "address", "failed", { failure_class: result.failure_class, address_fixed: result.fixed });
      needsKey ||= result.needs_key;
      return fail(result.failure_class, result.tried?.length ? `Tried ${result.tried.join(", ")}` : "");
    }
    void step(hadKey ? "key" : "address", "done", { address_fixed: result.fixed });
    void step("models_listed", "done", { key_needed: needsKey });
    found = result;
    render(true);
  } catch (error) { if (mine === run) fail("other", error.message); }
}

const failureOf = (text) => /HTTP 40[13]|refused.*key/i.test(text) ? "auth" : /did not answer in|timed? ?out/i.test(text) ? "timeout" : /HTTP 5/.test(text) ? "http_5xx" : /not.*(listed|served)|no models?/i.test(text) ? "model_missing" : /HTTP 4/.test(text) ? "http_4xx" : "other";

// connect tests one listed model with one short message, saves it, and measures it if it is on this PC.
async function connect(base, name, savedID = "") {
  if (busy) return;
  model = name;
  void step("model_chosen");
  go("testing");
  busy = true; progress = "asking it to answer…"; render();
  const mine = ++run;
  let id = savedID, stage = "test";
  try {
    if (!id) {
      const listed = await api(`/api/connections/${connectionID}/models`, { base_url: base, api_key: key, check_window: true, selected_model: name });
      const defaults = listed.model_defaults?.[name] || {};
      const answer = await api(`/api/connections/${connectionID}/probe`, { base_url: base, model: name, api_key: key, request_timeout_s: 30, setup: true, setup_kind: listed.server_kind, sampling: defaults.sampling });
      if (mine !== run) return;
      if (answer.status !== "passed") throw new Error(answer.message || "the model answered with nothing");
      const context = Number(defaults.context?.n_ctx || 0);
      assumed = !context;
      id = connectionID;
      for (let n = 2; store.connections.some((item) => item.id === id); n++) id = `${connectionID}-${n}`;
      stage = "connected";
      const next = { id, label: labelFor(base), base_url: base, model: name, context: { n_ctx: context || suggestedContext } };
      if (listed.protocol) next.protocol = listed.protocol;
      if (defaults.sampling) next.sampling = defaults.sampling;
      if (key) next.api_key = key;
      // a fresh data folder has no agent yet: the first model brings the first one
      const agents = store.config.agents?.length ? {} : { agents: [{ name: "Agent_b", toolset: firstAgentTools, model_assignment: { connection_id: id } }] };
      await api("/api/config", { connections: [next], ...agents });
    }
    if (mine !== run) return;
    await giveAgentsTheModel(id);
    key = "";
    void step("connected");
    if (isLocal(base)) await measure(id, mine);
    else if (assumed) go("ready");
    else await startChat(id);
  } catch (error) {
    if (mine !== run) return;
    const kind = stage === "test" ? failureOf(error.message) : "other";
    void step(stage, "failed", { failure_class: kind });
    fail(kind, error.message, stage === "test" ? ["The model did not answer the test.", kind === "timeout" ? "It may still be loading. A large model can take a minute." : failures[kind][1]] : ["The model could not be saved.", "The settings file may be read-only."], { retry: () => { go("testing"); void connect(base, name, savedID); } });
  }
}

const isLocal = (base) => { try { const host = new URL(base).hostname; return host === "localhost" || host === "[::1]" || host.startsWith("127."); } catch { return false; } };
const labelFor = (base) => { try { return isLocal(base) ? "This PC" : new URL(base).hostname; } catch { return "My model"; } };

async function giveAgentsTheModel(id) {
  await refresh();
  const agents = store.config.agents || [];
  if (agents.length && !agents.some((agent) => assignedConnection(agent, store.connections) && (agent.model_assignment || agent.b))) {
    await api("/api/config", { agents: agents.map((agent, index) => index ? agent : { ...agent, b: undefined, model_assignment: { connection_id: id } }) });
    await refresh();
  }
}
const refresh = async () => reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });

async function measure(id, mine) {
  progress = "measuring it on this PC…"; render();
  measured = { id };
  try {
    await api("/api/eval/measure", { connection_id: id });
    for (;;) {
      await new Promise((resolve) => setTimeout(resolve, 500));
      const state = await api(`/api/eval/measure?connection_id=${encodeURIComponent(id)}`, undefined, "GET");
      if (mine !== run) return;
      if (!state.running) { measured = { id, result: state.result, error: state.error }; break; }
      const words = /^brief +(\d+)/.exec(state.text);
      const next = words ? `tool use · ${words[1]} of ${state.total}` : state.text === "speed" ? "speed and first answer" : "how much it can do at once";
      if (next !== progress) { progress = next; render(); }
    }
  } catch (error) { measured = { id, error: error.message }; }
  void step("test", measured.result?.scored ? "done" : "failed", measured.result?.scored ? {} : { failure_class: /too slow/.test(measured.error || "") ? "timeout" : "other" });
  go("score");
}

async function startChat(id = measured?.id) {
  const agent = store.config.agents?.[0], agentID = agentKey(agent) || "agent_b";
  if (screen === "score") void step("score_shown");
  try {
    const made = await api("/api/sessions", { agent_id: agentID, connection_id: id || store.connections[0]?.id });
    await refresh();
    setSelection(agentID, made.session?.id || made.id);
  } catch (error) { return fail("other", error.message, ["The chat could not be opened.", "The model is set up. New chat, at the top left, opens one."]); }
  reset();
  document.getElementById("chat-task")?.focus();
}

function reset() {
  run++;
  screen = "ask"; way = ""; problem = measured = found = install = null; busy = needsKey = assumed = false; address = key = model = confirmation = ""; picked = 0;
  render();
}

async function installModel(token = "") {
  const choice = offered()[picked];
  if (!choice || busy) return;
  await runInstall(token ? { action: "dependency-install", confirmation: token } : { model_id: choice.id, backend: choice.ollama ? "cpu" : backend() });
}
const startFile = (path) => runInstall({ action: "model-file", model_path: path, backend: backend() });

async function runInstall(body) {
  busy = true; problem = null; confirmation = ""; install = { running: true };
  render();
  const mine = ++run;
  try {
    if (!hardware) await look();
    await api("/api/model-install", body);
    for (;;) {
      await new Promise((resolve) => setTimeout(resolve, 400));
      install = (await api("/api/model-install", undefined, "GET")).state;
      if (mine !== run) return;
      if (!install.running) break;
      render();
    }
    busy = false;
    if (install.phase === "cancelled") { install = null; return render(true); }
    if (install.phase === "dependency_missing") return render(true);
    if (install.error) throw new Error(install.error);
    void step(body.action === "model-file" ? "address" : "download");
    const ready = install;
    install = null;
    // our own server is saved by the installer; an Ollama model is not
    await connect(ready.base_url, ready.model, ready.connection_id || "");
  } catch (error) {
    if (mine !== run) return;
    install = null;
    const text = error.message, [line, cause] = text.match(/^(.+?[.)])\s+(.+)$/s)?.slice(1) || [text, ""];
    const kind = /disk/.test(text) ? "disk_full" : /memory/i.test(text) ? "low_memory" : /network|http/i.test(text) ? "network" : /permission|folder access/i.test(text) ? "access" : "other";
    void step(body.action === "model-file" ? "address" : "download", "failed", { failure_class: kind });
    fail(kind, "Full log: logs\\model-install.log in the app's data folder", [line, cause], { retry: () => void runInstall(body), ollama: /Open Ollama/.test(text) });
  }
}

const option = (index, title, note, mark = "›", tone = "") => `<button type="button" class="first-run-option" data-pick="${index}"><span><b>${html(title)}</b>${note ? `<small class="${tone}">${html(note)}</small>` : ""}</span><i aria-hidden="true">${mark}</i></button>`;
const options = (items) => `<div class="first-run-options">${items.join("")}</div>`;
const field = (name, label, value, placeholder, type = "text") => `<input class="first-run-field" data-field="${name}" type="${type}" aria-label="${html(label)}" placeholder="${html(placeholder)}" value="${html(value)}" autocomplete="off" spellcheck="false">`;

const robot = `<svg class="first-run-robot" viewBox="0 0 24 24" aria-hidden="true"><g class="first-run-head"><path class="line" d="M12 2.2V5"/><circle class="on" cx="12" cy="1.9" r="1"/><rect class="face" x="4.5" y="5" width="15" height="12.5" rx="3"/><circle class="on eye" cx="9" cy="10.4" r="1.25"/><circle class="on eye" cx="15" cy="9.6" r="1.6"/><path class="line" d="M9.3 14.3q2.7-.9 5.4.2"/></g><text x="20.2" y="6" font-size="5">?</text><path class="line" d="M6.2 20.5h11.6"/></svg>`;

function problemView() {
  if (!problem) return "";
  return `<div class="first-run-problem" role="alert"><b>${html(problem.line)}</b>${problem.cause ? `<span>${html(problem.cause)}</span>` : ""}<div class="first-run-acts"><button type="button" class="first-run-main" data-do="retry">Try again</button>${problem.ollama ? `<a href="https://ollama.com/download" target="_blank" rel="noopener noreferrer">Get Ollama</a>` : ""}${problem.detail ? `<details><summary>details</summary><span>${html(problem.detail)}</span></details>` : ""}</div></div>`;
}

const views = {
  ask: () => `${robot}<h1>Which model should I think with?</h1><p><button type="button" class="first-run-link" data-do="start">Help me start</button> or configure one yourself in <button type="button" class="first-run-plain" data-do="settings">Settings</button></p>`,
  connect: () => `<h1>How do you want to connect?</h1>${options(connectWays.map((item, i) => option(i, item.title, item.note())))}<p class="first-run-note">Anonymous diagnostics are ${store.config.telemetry?.enabled === false ? "off" : "on"} · change in <button type="button" class="first-run-plain" data-do="about">Settings</button></p>`,
  pc: () => `<h1>Use this PC</h1>${options(pcWays.map((item, i) => option(i, item.title, item.note(), "›", i === 0 && local().length ? "good" : "")))}`,
  models: () => `<h1>${local().length ? "Pick a model" : "No model server is running"}</h1>${local().length ? options(local().map((item, i) => option(i, item.name, new URL(item.base_url).host))) : `<p>${hardware ? "Start Ollama, LM Studio or llama.cpp, then look again." : "looking…"}</p><button type="button" class="first-run-main" data-do="look" ${hardware ? "" : "disabled"}>Look again</button>`}`,
  where: () => `<h1>Where is it?</h1>${addressForm("127.0.0.1:8080, or C:\\Models\\model.gguf")}`,
  remote: () => `<h1>Where is it?</h1>${addressForm("studio-pc:8080, or https://api.example.com")}`,
  install: installView,
  testing: () => `<h1>${html(shortName(model))}</h1>${problem ? "" : `<p class="first-run-wait" role="status">${html(progress)}</p>`}${problemView()}`,
  ready: () => `<h1>Connected</h1><p>${html(shortName(model))}</p><p class="first-run-warn">The server does not say how much it can hold, so 8k tokens is assumed. Change it in Settings.</p><button type="button" class="first-run-main" data-do="chat">Start chatting</button>`,
  score: () => `${scoreView(measured?.result, measured?.error)}${problemView()}<div class="first-run-acts"><button type="button" class="first-run-main" data-do="chat">Start chatting</button><button type="button" class="first-run-plain" data-do="again">Try another model</button></div>`,
};
const shortName = (name) => String(name || "").split(/[\\/]/).pop();
const stepNumber = { connect: 1, pc: 2, models: 2, where: 2, remote: 2, install: 2, testing: 3, ready: 3, score: 3 };

function addressForm(placeholder) {
  const base = found?.base_url && found.base_url !== address.trim() ? `<p class="first-run-note">→ ${html(found.base_url)}</p>` : "";
  const keyField = needsKey ? `${field("key", "API key", key, "API key", "password")}${problem ? "" : `<p class="first-run-warn">This server asks for a key.</p>`}` : "";
  const list = found?.models?.length ? `<p class="first-run-good" role="status">connected · ${found.models.length} ${found.models.length === 1 ? "model" : "models"} found</p>${options(found.models.map((name, i) => option(i, shortName(name), "")))}` : "";
  const waiting = install?.running ? `<p class="first-run-wait" role="status">${html(install.text || "starting the model…")}</p>` : busy ? `<p class="first-run-wait" role="status">trying the address…</p>` : "";
  return `<form class="first-run-form">${field("address", "Address", address, placeholder)}${base}${keyField}${list || problem || busy ? "" : `<button type="submit" class="first-run-main">Connect</button>`}</form>${dependencyView() || waiting}${problemView()}${list}`;
}

function dependencyView() {
  if (install?.phase !== "dependency_missing") return "";
  return `<div class="first-run-problem" role="alert"><b>A Microsoft part this needs is missing.</b><span>${confirmation ? "Windows will ask for permission." : "The Visual C++ runtime, from Microsoft."}</span><div class="first-run-acts"><button type="button" class="first-run-main" data-do="${confirmation ? "dependency" : "dependency-ask"}">${confirmation ? "Install it now" : "Install it"}</button></div></div>`;
}

function installView() {
  const items = offered();
  if (!hardware || !items.length) return `<h1>Install a model</h1><p class="first-run-wait" role="status">${hardware ? "No model fits this PC." : "checking what this PC has…"}</p>`;
  const notes = ["recommended", "smaller, faster"];
  const total = Number(install?.total_bytes || 0), done = Number(install?.downloaded_bytes || 0);
  const bar = install?.running ? `<progress class="first-run-progress" max="${total || 1}" value="${done}"></progress><p class="first-run-wait" role="status">${total && done < total ? `downloading ${gigabytes(done)} of ${gigabytes(total)} GB · then a quick test` : html(install.text || "starting…")}</p><button type="button" class="first-run-plain" data-do="cancel">Cancel</button>` : "";
  return `<h1>This one fits your PC</h1>${options(items.map((item, i) => option(i, item.label.replace(/ Q\d.*$/, ""), `${gigabytes(item.artifact.bytes)} GB · ${notes[i]}`, install?.running && i === picked ? "✓" : "›")))}${dependencyView() || bar}${problemView()}`;
}

let drawn = "";
function render(focus = false) {
  if (!root) return;
  const show = visible();
  document.body.classList.toggle("first-run-open", show);
  root.hidden = !show;
  if (!show) { root.replaceChildren(); drawn = ""; return; }
  if (!openedOnce && screen === "ask") { openedOnce = true; since = Date.now(); void takeInstallerModel(); }
  const number = stepNumber[screen], back = backTo[screen] && screen !== "ask" && !install?.running;
  const next = `<div class="first-run-head-row">${back ? `<button type="button" class="first-run-back" data-do="back">‹ back</button>` : "<span></span>"}${screen === "ask" ? "" : `<button type="button" class="first-run-close" data-do="close" aria-label="Close" title="Close">×</button>`}</div><div class="first-run-body" data-screen="${screen}">${number ? `<div class="first-run-steps">${number} / 3</div>` : ""}${views[screen]()}</div>`;
  if (next === drawn) return;
  const active = document.activeElement, name = root.contains(active) ? active.dataset.field : "", at = name ? active.selectionStart : 0;
  drawn = next;
  root.innerHTML = next;
  root.querySelectorAll("[data-pick]").forEach((node) => { node.disabled = busy; });
  const again = name && root.querySelector(`[data-field="${name}"]`);
  if (again) { again.focus(); try { again.setSelectionRange(at, at); } catch {} }
  else if (focus) (root.querySelector("[data-field=key]") || root.querySelector("[data-field], .first-run-problem button, [data-pick], .first-run-main"))?.focus({ preventScroll: true });
}

// The screen stands in for the chat whenever no model is set up. A chat with
// something in it that he opens from the list is still his to read.
function visible() {
  if (!store.loaded || store.replay) return false;
  if (screen === "testing" || screen === "score" || screen === "ready") return true;
  if (store.connections.length) return false;
  const chat = store.sessions[store.selection.session_id];
  const id = chat && (chat.history_total || chat.chat?.length) ? chat.id : "";
  if (screen === "ask" && !openedOnce) seenChat = id;
  return !id || id === seenChat;
}

// an address handed to the installer (--model) is tried at once, as it was before
async function takeInstallerModel() {
  const given = await api("/api/config/install-model", {}).catch(() => null);
  if (!given?.base_url) return;
  way = "remote"; address = given.base_url; key = given.api_key || ""; needsKey = !!key;
  go("remote");
  await find();
  if (found?.models?.length === 1) await connect(found.base_url, found.models[0]);
}

function leave() {
  const name = stepOf[screen];
  if (name && name !== "score_shown" && !problem) void step(name, "left");
}

function pick(index) {
  if (screen === "connect" || screen === "pc") {
    const chosen = (screen === "connect" ? connectWays : pcWays)[index];
    way = chosen.way || "";
    problem = found = null; needsKey = false; address = key = "";
    if (way) void step("way_chosen");
    if (way === "this_pc_detect") void Promise.resolve(hardware || look()).then(() => step("detect", local().length ? "done" : "failed", { found: servers(), ...(local().length ? {} : { failure_class: "no_model" }) }));
    return go(chosen.screen);
  }
  if (screen === "models") return void connect(local()[index].base_url, local()[index].name);
  if (screen === "install") { picked = index; return void installModel(); }
  if (found?.models?.[index]) void connect(found.base_url, found.models[index]);
}

root?.addEventListener("submit", (event) => { event.preventDefault(); void find(); });
root?.addEventListener("input", (event) => {
  const name = event.target.dataset.field;
  if (name === "key") key = event.target.value.trim();
  if (name !== "address") return;
  address = event.target.value;
  // another address starts over: the old list and key are not its own
  if (found || problem || needsKey) { found = problem = null; needsKey = false; key = ""; render(); }
});
root?.addEventListener("click", async (event) => {
  const choice = event.target.closest("[data-pick]");
  if (choice) return pick(Number(choice.dataset.pick));
  switch (event.target.closest("[data-do]")?.dataset.do) {
    case "start": void step("opened"); void look(); return go("connect");
    case "settings": return openSettings("agents");
    case "about": return openSettings("about");
    case "back": leave(); run++; found = problem = null; needsKey = false; if (screen !== "models" && screen !== "where" && screen !== "install") way = ""; go(backTo[screen]); return;
    case "close": leave(); if (install?.running) await api("/api/model-install", undefined, "DELETE").catch(() => {}); return store.connections.length ? void startChat(measured?.id) : reset();
    case "retry": { const again = problem?.retry; problem = null; return again ? again() : void find(); }
    case "look": hardware = null; render(); await look(); return;
    case "cancel": leave(); await api("/api/model-install", undefined, "DELETE").catch(() => {}); return;
    case "dependency-ask": if (event.isTrusted) { try { confirmation = (await api("/api/model-install", { action: "dependency-confirm" })).confirmation; render(true); } catch (error) { fail("other", error.message); } } return;
    case "dependency": if (event.isTrusted) await runInstall({ action: "dependency-install", confirmation }); return;
    case "again": void step("score_shown"); way = ""; measured = null; void look(); return go("connect");
    case "chat": return void startChat();
  }
});
root?.addEventListener("keydown", (event) => {
  // two fields and no button on screen would leave Enter doing nothing
  if (event.key === "Enter" && event.target.dataset.field) { event.preventDefault(); void find(); }
  if (event.key === "Escape" && screen !== "ask") root.querySelector("[data-do=back], [data-do=close]")?.click();
});
addEventListener("pagehide", () => { if (root && !root.hidden && screen !== "ask") leave(); });
if (root) subscribe(() => render());
