import { windowKey, windowPath, remoteWindow } from "./desktop-window.js";
import { requestFamily } from "./request-family.js";
import { compareWithServer } from "./build-check.js";
import { chatPicked } from "./page-health.js";
import { navigationEventSourceConstructed, navigationEventSourceOpened, navigationSnapshotStarted, navigationStateFetchEnded, navigationStateFetchStarted } from "./navigation-telemetry.js";
import { acquireBrowserSessionToken } from "./browser-session.js";
import { speech } from "./response-actions.js";
import { applyBackground } from "./settings-chats.js";

const browserMutationToken = await acquireBrowserSessionToken();

export const store = {
  sessions: {}, active: "", selection: readSelection(), connections: [], config: {}, flow: { stages: [], edges: [] }, tools: [], serving_facts: {},
  agent_connection_changes: {}, profiles: { active: "", names: [] },
  build: { tag: "", commit: "unknown", dirty: false, known: false, source: "unknown", display: "unknown" }, signature: {},
  update: { enabled: false, checking: false, available: false, installing: false },
  mutation_token: browserMutationToken,
  replay: false,
  // false until the first full snapshot is applied. Empty-state text
  // (no agent, an empty transcript, no activity) waits for it, so a reload or a
  // slow server never shows "nothing here" when there is something.
  loaded: false,
};
const listeners = new Set();
const beforePatchListeners = new Set();
const chatIndexes = new WeakMap();
const historyLoads = new Map();
const historyReplacements = new Map();
const projectionLoads = new Map();
let sessionPages;
export const historyWindowEntries = 350;
function indexChat(session) {
  const index = new Map((session?.chat || []).map((entry, at) => [entry.key || entry.id || entry.name, at]));
  if (session) chatIndexes.set(session, index);
  return index;
}
export function subscribe(fn) { listeners.add(fn); fn(store, { type: "init" }); return () => listeners.delete(fn); }
export function subscribeBeforePatch(fn) { beforePatchListeners.add(fn); return () => beforePatchListeners.delete(fn); }
function notify(event) { for (const fn of listeners) fn(store, event); }

// Session state is server-authored. This client applies versioned projection
// operations; it does not fold raw domain events into session fields.
export function reduce(event) {
  const data = event.data || {};
  if (event.type === "snapshot") {
    // every snapshot, including the one after the event stream
    // reconnects to a restarted server, names the server's build.
    if (!remoteWindow && typeof document !== "undefined" && data.build?.executable_sha256) { try { compareWithServer(data.build.executable_sha256); } catch {} }
    const active = store.active;
    const selection = store.selection;
    // a resync's snapshot is fetched while patches keep
    // arriving on the event stream. A session this page already advanced past
    // the snapshot's cursor (same generation, later offset) keeps its newer
    // state: replacing it moved the page backwards, the patches it lost were
    // gap, so its approval card was never drawn.
    if (data.sessions && store.sessions) {
      for (const [id, current] of Object.entries(store.sessions)) {
        const incoming = data.sessions[id];
        if (!incoming || !current) continue;
        const sameGeneration = current.cursor?.generation === incoming.cursor?.generation;
        const currentOffset = Number(current.cursor?.offset || 0);
        const incomingOffset = Number(incoming.cursor?.offset || 0);
        if (sameGeneration && currentOffset > incomingOffset) {
          data.sessions[id] = current;
          continue;
        }
        if (sameGeneration && currentOffset === incomingOffset && Array.isArray(current.chat) && !Array.isArray(incoming.chat)) {
          Object.assign(incoming, {
            chat: current.chat, messages: current.messages, timeline: current.timeline,
            history_start: current.history_start, history_end: current.history_end, history_total: current.history_total,
          });
        }
        if (current.last_activity && (!incoming.last_activity || Date.parse(current.last_activity) > Date.parse(incoming.last_activity))) {
          incoming.last_activity = current.last_activity;
        }
      }
    }
    if (data.incremental && store.loaded && data.sessions) data.sessions = { ...store.sessions, ...data.sessions };
    Object.assign(store, data);
    for (const session of Object.values(store.sessions || {})) indexChat(session);
    store.loaded = true;
    store.selection = selection;
    const selected = selection.session_id || active;
    const chosen = store.sessions[selected];
    const mine = chosen && roleAgentID(chosen) === selection.agent_id;
    store.active = mine && !chosen.closed ? selected : firstOpenSessionID(selection.agent_id, { freshOnly: true });
    // a CLOSED chat may stay selected. This line used to assign
    // store.active — always an open chat — over the selection on every
    // snapshot, so a closed chat could never be the selected one and asking
    // for one by name silently landed the operator on another chat. That is
    // the cause the report could not find: it is here, not in chat.js.
    // `active` still means the active OPEN chat, so nothing that runs work
    // gains a closed session; only what the operator is LOOKING at changes.
    store.selection.session_id = mine && chosen.closed ? selected : store.active;
    persistSelection();
    speech.configureKokoro(
      (body, signal) => api("/api/speech/kokoro/speak", body, "POST", { signal, audio: "stream" }),
      () => { void api("/api/speech/kokoro?action=warm").catch(() => {}); },
      true,
    );
    speech.selectVoice(store.config.chat?.read_aloud_voice, store.config.chat?.read_aloud_speed);
    applyBackground(store.config.background_color);
    notify(event);
    loadSelectedHistory(store.sessions[store.selection.session_id]);
    loadSessionPages(data.sessions_next, data.incremental);
    return;
  }
  if (event.type === "projection.patch") {
    applyProjectionPatch(data);
    if ((data.operations || []).length) notify(event);
    return;
  }
  switch (event.type) {
    case "touch.changed":
      if (store.phone_watching && typeof window !== "undefined") window.dispatchEvent(new CustomEvent("agentb-touch", { detail: data }));
      return;
    case "watch.changed": store.phone_watching = Boolean(data.active); break;
    case "lan.changed": break;
    case "connection.probed": {
      const connection = store.connections.find((value) => value.id === data.connection_id);
      if (connection) {
        connection.capabilities = data.capabilities;
        connection.reasoning.valid_efforts = data.capabilities?.valid_efforts || [];
        if (!connection.context.n_ctx && data.capabilities?.n_ctx) connection.context.n_ctx = data.capabilities.n_ctx;
        connection._probing = false;
      }
      const configured = store.config.connections?.find((value) => value.id === data.connection_id);
      if (configured) {
        configured.capabilities = data.capabilities;
        configured.reasoning.valid_efforts = data.capabilities?.valid_efforts || [];
        if (!configured.context.n_ctx && data.capabilities?.n_ctx) configured.context.n_ctx = data.capabilities.n_ctx;
      }
      break;
    }
    case "config.changed":
      store.config = data.config;
      store.connections = data.config.connections || store.connections;
      for (const id of Object.keys(store.model_states || {})) {
        if (!store.connections.some(connection => connection.id === id && (id === "installed-local" || connection.start_command_set))) delete store.model_states[id];
      }
      store.profiles = data.profiles || data.config.profiles || store.profiles;
      break;
    // the one state every connection lamp reads.
    case "connection.health": store.connection_health = { ...(store.connection_health || {}), [data.connection_id]: data.health }; break;
    case "model.state": (store.model_states ||= {})[data.connection_id] = data; break;
    case "agent.connection_change":
      store.agent_connection_changes ||= {};
      if (data.status === "pending" && data.change?.agent_id) store.agent_connection_changes[data.change.agent_id] = data.change;
      else if (data.agent_id) delete store.agent_connection_changes[data.agent_id];
      break;
    case "update.changed": store.update = data; break;
    // item 36r: a close or an update asked while a run is in session; app-close.js asks him.
    case "app.close_asked": if (!store.replay && typeof window !== "undefined") window.dispatchEvent(new CustomEvent("agentb-app-close-asked", { detail: data })); break;
    case "attachment.ocr_progress": break;
    case "capture.review.changed":
      if (typeof window !== "undefined") window.dispatchEvent(new CustomEvent("agentb-capture-review", { detail: data }));
      return;
    // The persistent desktop chat list rereads its filesystem metadata only
    // when a structural chat-list operation says that view changed.
    case "chat.list.patch":
      if (data.operation === "activity" && data.last_activity && store.sessions[data.session_id]) {
        store.sessions[data.session_id].last_activity = data.last_activity;
      }
      break;
    case "scheduled.jobs_changed":
      break;
    case "error":
      store.error = data;
      break;
    case "ui.error":
    // A relayed UI error is evidence about the current render. Notifying view
      // subscribers here would schedule the render that produced it again.
      store.error = data;
      return;
    default: return;
  }
  if (event.type === "config.changed") {
    speech.selectVoice(store.config.chat?.read_aloud_voice, store.config.chat?.read_aloud_speed);
    applyBackground(store.config.background_color);
  }
  notify(event);
}

// Older list rows arrive after the opening view. Existing rows may have
// received live patches or a history page while this request was in flight.
async function loadSessionPages(next, incremental) {
  if (!next) {
    if (!incremental) sessionPages?.abort();
    return;
  }
  sessionPages?.abort();
  const controller = new AbortController();
  sessionPages = controller;
  try {
    let added = false;
    while (next && !controller.signal.aborted) {
      const cursor = next;
      const page = await api(`/api/sessions?before=${encodeURIComponent(cursor)}`, undefined, "GET", { signal: controller.signal });
      if (controller.signal.aborted) return;
      for (const [id, row] of Object.entries(page.sessions || {})) {
        if (store.sessions[id]) continue;
        store.sessions[id] = row;
        added = true;
      }
      next = page.next === cursor ? "" : page.next;
    }
    if (added && !controller.signal.aborted) notify({ type: "chat.list.loaded" });
  } catch (error) {
    if (!controller.signal.aborted) {
      notify({ type: "chat.list.loaded" });
      console.error("Could not load the rest of the chat list.", error);
    }
  }
}

function applyProjectionPatch(patch) {
  if (patch.schema_version !== 1) { void resync(); return; }
  let target = store.sessions[patch.session_id];
  const previous = patch.previous_cursor || { generation: "", offset: 0 };
  // A snapshot may already include records whose patches are still on their way.
  // A patch at or behind what this session holds is already applied; only a gap
  // (or a new generation) needs a fresh snapshot.
  if (!patch.transient && target && target.cursor && (target.cursor.generation || "") === (patch.cursor?.generation || "") && Number(patch.cursor?.offset || 0) <= Number(target.cursor.offset || 0)) return;
  if (target && !sameCursor(target.cursor, previous)) { void resync(); return; }
  if (patch.transient && !target) return;
  if (!target) { target = store.sessions[patch.session_id] = { id: patch.session_id, cursor: previous }; indexChat(target); }
  for (const fn of beforePatchListeners) fn(store, { type: "projection.patch", data: patch });
  const historyTotal = target.history_total;
  if (!applySessionOperations(target, patch)) { void resync(); return; }
  const load = projectionLoads.get(patch.session_id);
  if (load && !patch.transient && load.patches.length < 128) load.patches.push(structuredClone(patch));
  if (target.chat === null && target.history_total !== historyTotal &&
    !store.replay && store.selection.session_id === patch.session_id) requestSessionProjection(patch.session_id);
  if (target.closed && store.active === patch.session_id) {
    store.active = firstOpenSessionID(store.selection.agent_id);
    store.selection.session_id = store.active;
    persistSelection();
  } else if (!store.active && !store.selection.session_id && !target.closed &&
    roleAgentID(target) === store.selection.agent_id && !target.history_total && !(target.messages || []).length) {
    store.active = patch.session_id;
    store.selection.session_id = patch.session_id;
    persistSelection();
  }
}

function applySessionOperations(target, patch) {
  const metadataOnly = target.chat === null && target.messages === null;
  const boundedHistory = Number.isInteger(target.history_total);
	const wasAtLatest = boundedHistory && Number(target.history_end || target.history_total) >= Number(target.history_total);
	let appendedChat = 0;
  for (const operation of patch.operations || []) {
    if (metadataOnly && /^\/(?:chat|messages|timeline)(?:\/|$)/.test(operation.path)) {
      if (operation.path === "/chat" && operation.op === "append") appendedChat++;
      continue;
    }
    if (boundedHistory && !wasAtLatest && operation.path.startsWith("/chat")) {
      if (operation.path === "/chat" && operation.op === "append") { appendedChat++; continue; }
      const [, root, encodedKey] = operation.path.split("/");
      if (root === "chat" && encodedKey !== undefined &&
          !chatIndexes.get(target)?.has(encodedKey.replaceAll("~1", "/").replaceAll("~0", "~"))) continue;
    }
    if (!applyOperation(target, operation)) return false;
		if (operation.op === "append" && operation.path === "/chat") appendedChat++;
  }
  if (metadataOnly && appendedChat) {
    target.history_total = Number(target.history_total || 0) + appendedChat;
    target.history_start = target.history_end = target.history_total;
  } else if (boundedHistory && appendedChat) {
		target.history_total += appendedChat;
		if (wasAtLatest) target.history_end = Number(target.history_end || target.history_total - appendedChat) + appendedChat;
	}
	if (boundedHistory && Array.isArray(target.chat) && target.chat.length > historyWindowEntries) {
		const excess = target.chat.length - historyWindowEntries;
		if (Number(target.history_end || target.history_total || 0) >= Number(target.history_total || 0)) {
			target.chat.splice(0, excess);
			target.history_start = Number(target.history_start || 0) + excess;
		} else {
			target.chat.splice(target.chat.length - excess, excess);
			target.history_end = Number(target.history_end || 0) - excess;
		}
		indexChat(target);
	}
  if (!patch.transient) target.cursor = patch.cursor;
  return true;
}
function applyOperation(target, operation) {
  const parts = String(operation.path || "").split("/").slice(1).map((value) => value.replaceAll("~1", "/").replaceAll("~0", "~"));
  if (!parts.length || !parts[0]) return false;
  if (parts.length === 1) {
    const key = parts[0];
    if (operation.op === "replace") { target[key] = operation.value; if (key === "chat") indexChat(target); }
    else if (operation.op === "append") {
      if (Array.isArray(target[key])) { target[key].push(operation.value); if (key === "chat") chatIndexes.get(target)?.set(operation.value?.key || operation.value?.id || operation.value?.name, target[key].length - 1); }
      else if (typeof target[key] === "string") target[key] += String(operation.value || "");
      else return false;
    } else if (operation.op === "delete") delete target[key];
    else return false;
    return true;
  }
  if (parts.length === 2) {
    const parent = target[parts[0]];
    const key = parts[1];
    if (operation.op === "upsert" && Array.isArray(parent)) {
      const position = parts[0] === "chat" ? chatIndexes.get(target)?.get(key) : parent.findIndex((value) => value.key === key || value.id === key || value.name === key);
      if (parts[0] === "chat" && position === undefined && operation.value?.result?.task_list_replaced) return true;
      if (position !== undefined && position >= 0) parent[position] = operation.value; else parent.push(operation.value);
      if (parts[0] === "chat") chatIndexes.get(target)?.set(key, position !== undefined && position >= 0 ? position : parent.length - 1);
      return true;
    }
    if (!parent || typeof parent !== "object") return false;
    if (operation.op === "replace") parent[key] = operation.value;
    else if (operation.op === "append" && (typeof parent[key] === "string" || parent[key] === undefined))
      parent[key] = String(parent[key] || "") + String(operation.value || "");
    else return false;
    return true;
  }
  let parent = target[parts[0]];
  if (Array.isArray(parent)) parent = parts[0] === "chat" ? parent[chatIndexes.get(target)?.get(parts[1])] : parent.find((value) => value.key === parts[1] || value.id === parts[1] || value.name === parts[1]);
  else parent = parent?.[parts[1]];
  const key = parts[2];
  if (!parent || !key) return false;
  if (operation.op === "replace") parent[key] = operation.value;
  else if (operation.op === "append" && (typeof parent[key] === "string" || parent[key] === undefined))
    parent[key] = String(parent[key] || "") + String(operation.value || "");
  else return false;
  return true;
}
function sameCursor(left = {}, right = {}) {
  return (left.generation || "") === (right.generation || "") && Number(left.offset || 0) === Number(right.offset || 0);
}
let resyncing = false;
let resyncAgain = false;
// A resync asked for while one is in flight is not dropped: the snapshot already
// on its way may predate the patch that asked, and a paused session sends no
// later patch to trigger another.
async function resync() {
  if (resyncing) { resyncAgain = true; return; }
  resyncing = true;
  try {
    do {
      resyncAgain = false;
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
    } while (resyncAgain);
  } finally { resyncing = false; }
}

function roleAgentID(session) { return "agent_b"; }
// with nothing selected, a chat that already holds messages (a
// retained chat restored at startup) is never picked for the operator — they
// select its tab. Only an empty chat may become the target on its own.
function firstOpenSessionID(agentID = "agent_b", { freshOnly = false } = {}) {
  return Object.values(store.sessions).find((session) => !session.closed && roleAgentID(session) === agentID &&
    (!freshOnly || !session.history_total && !(session.messages || []).length))?.id || "";
}
export function setActive(id) { setSelection(store.selection.agent_id || "agent_b", id); }
export function setSelection(agentID, sessionID = "", { deferHistory = false } = {}) {
  const nextAgent = agentID || "agent_b";
  // a closed chat may be selected — the operator asked for it by
  // name. This refused a closed id outright and left the selection empty,
  // which is why every attempt to open one of his retained chats landed
  // somewhere else. `active` still means the active OPEN chat, so nothing
  // that runs work is handed a closed session.
  const target = sessionID && store.sessions[sessionID] && roleAgentID(store.sessions[sessionID]) === nextAgent ? sessionID : "";
  const nextSession = target;
  // SELECTION IS A SURFACE REFERENCE. It was a session id, which is
  // why no tab could point at anything that was not a chat. The session id is
  // still here and still means what it meant — it is what the CHAT KIND carries,
  // rather than what every tab must have.
  if (nextSession !== store.selection.session_id) chatPicked(store.sessions[nextSession]);
  store.selection = { agent_id: nextAgent, session_id: nextSession, surface: { kind: "chat", key: nextSession } };
	store.active = target && !store.sessions[target].closed ? target : "";
	persistSelection();
	notify({ type: "selection.changed", data: { ...store.selection } });
  if (!deferHistory) loadSelectedHistory(store.sessions[target]);
}

function loadSelectedHistory(session) {
  if (!session || store.replay) return;
  if (session.chat === null && session.messages === null) {
    if (session.history_total) {
      requestSessionProjection(session.id);
    } else {
      // A list snapshot omits bodies even for a new chat. Its first user and
      // assistant rows can be applied directly when there is no earlier page.
      session.chat = [];
      session.messages = [];
      session.timeline = [];
      session.history_total = 0;
      indexChat(session);
    }
  } else if (session.history_total && !Array.isArray(session.messages)) {
    requestSessionProjection(session.id);
  } else if (session.history_total && !(session.chat || []).length) {
    void loadSessionHistory(session.id);
  }
}

function requestSessionProjection(id) {
  void loadSessionProjection(id).catch((error) => reduce({ type: "error", data: { where: "session_projection", message: error.message } }));
}

async function loadSessionProjection(id) {
  if (!id) return false;
  if (projectionLoads.has(id)) return projectionLoads.get(id).promise;
  const load = { patches: [], promise: null };
  projectionLoads.set(id, load);
  load.promise = (async () => {
    for (let attempt = 0; attempt < 3; attempt++) {
      load.patches = [];
      const snapshot = await api(`/api/state?session=${encodeURIComponent(id)}`, undefined, "GET");
      if (store.selection.session_id !== id) return false;
      const incoming = snapshot.sessions?.[id];
      const current = store.sessions[id];
      if (incoming?.cursor && current?.cursor && Array.isArray(incoming.chat) &&
        incoming.cursor.generation === current.cursor.generation && incoming.cursor.offset < current.cursor.offset) {
        // Apply the durable tail that arrived while this page was in flight.
        // A missing cursor or a filled buffer leaves the next request to catch up.
        indexChat(incoming);
        for (const patch of load.patches) {
          if (patch.cursor.offset <= incoming.cursor.offset) continue;
          if (!sameCursor(incoming.cursor, patch.previous_cursor) || !applySessionOperations(incoming, patch)) break;
        }
        if (!sameCursor(incoming.cursor, current.cursor)) continue;
        incoming.activity = current.activity;
      }
      reduce({ type: "snapshot", data: snapshot });
      if (Array.isArray(store.sessions[id]?.chat)) return true;
      if (!Array.isArray(snapshot.sessions?.[id]?.chat)) return false;
    }
    return false;
  })().finally(() => projectionLoads.delete(id));
  return load.promise;
}

export async function loadHistoryEntry(id, entryKey, signal) {
	const session = store.sessions[id];
	if (!session || signal.aborted) return false;
	if (!store.replay && !Array.isArray(session.messages)) await loadSessionProjection(id);
	if (signal.aborted || store.selection.session_id !== id) return false;
	if (chatIndexes.get(store.sessions[id])?.has(entryKey)) return true;
	return (await loadSessionHistory(id, false, { entryKey, signal })) > 0;
}

export async function loadSessionHistory(id, earlier = false, { entryKey = "", signal, newer = false } = {}) {
	const session = store.sessions[id];
	if (!session) return 0;
	const end = Number(session.history_end || 0);
	const before = earlier ? Number(session.history_start || 0) : newer ? Math.min(end + 50, session.history_total) : Number(session.history_total || 0);
	if (earlier && before <= 0 || newer && before <= end) return 0;
	const query = entryKey ? `?entry_key=${encodeURIComponent(entryKey)}` : earlier || newer ? `?before=${before}` : "";
	const key = `${id}:${query}`;
	if (!entryKey && historyLoads.has(key)) return historyLoads.get(key);
	const replacement = earlier || newer ? historyReplacements.get(id) : {};
	if (!earlier && !newer) historyReplacements.set(id, replacement);
	const pending = api(`/api/sessions/${encodeURIComponent(id)}/history${query}`, undefined, "GET", { signal }).then((page) => {
		const target = store.sessions[id];
		if (!target || signal?.aborted || historyReplacements.get(id) !== replacement ||
			(earlier && Number(target.history_start || 0) !== before) ||
			(newer && Number(target.history_end || 0) !== end)) return 0;
		const rows = Array.isArray(page.chat) ? page.chat : [];
		if (entryKey && !rows.some(row => row.key === entryKey)) return 0;
		target.chat = earlier ? [...rows, ...(target.chat || [])] : newer ? [...(target.chat || []), ...rows.slice(Math.max(0, end - Number(page.start || 0)))] : rows;
		if (!newer) target.history_start = Number(page.start || 0);
		target.history_total = Math.max(Number(target.history_total || 0), Number(page.total || target.chat.length));
		target.history_end = earlier ? Number(target.history_end || target.history_total) : Number(page.before || target.history_total);
		if (target.chat.length > historyWindowEntries) {
			const excess = target.chat.length - historyWindowEntries;
			if (newer) {
				target.chat.splice(0, excess);
				target.history_start += excess;
			} else {
				target.chat.splice(target.chat.length - excess, excess);
				target.history_end -= excess;
			}
		}
		indexChat(target);
		notify({ type: "history.loaded", session_id: id, data: { count: rows.length, start: target.history_start, earlier } });
		return rows.length;
	}).catch(error => {
		if (earlier && error.status === 400 && error.field === "before" && !signal?.aborted &&
			store.sessions[id] === session && session.history_start === before) {
			return loadSessionProjection(id).then(() => 0);
		}
		throw error;
	}).finally(() => {
		if (historyLoads.get(key) === pending) historyLoads.delete(key);
		if (!earlier && !newer && historyReplacements.get(id) === replacement) historyReplacements.delete(id);
	});
	historyLoads.set(key, pending);
	return pending;
}
// selecting a surface that is not a chat. The chat selection is
// left exactly as it was, because the user's chat is still his chat while he
export function setSurface(surface) {
  store.selection = { ...store.selection, surface: surface ? { kind: surface.kind, key: surface.key } : null };
  persistSelection();
  notify({ type: "selection.changed", data: { ...store.selection } });
}
function readSelection() {
  try {
    const value = JSON.parse(globalThis.sessionStorage?.getItem(windowKey("agentb.selection")) || "null");
    if (value && typeof value.agent_id === "string" && typeof value.session_id === "string") {
      const surface = value.surface && typeof value.surface.kind === "string" && typeof value.surface.key === "string" ? value.surface : { kind: "chat", key: value.session_id };
      return { ...value, surface };
    }
  } catch {}
  return { agent_id: "agent_b", session_id: "", surface: { kind: "chat", key: "" } };
}
function persistSelection() {
  try { globalThis.sessionStorage?.setItem(windowKey("agentb.selection"), JSON.stringify(store.selection)); } catch {}
	if (globalThis.chrome?.webview && !store.replay && store.mutation_token) void api("/api/notifications", { action: "viewing", session: store.selection.session_id || "" }).catch(() => {});
}
// item 35e: a refusal the page expects and has nothing to show for — a decision on an approval
// card the run no longer holds (404) — settles quietly; any other failure still rejects, and an
// uncaught one reaches the page-health record with its request family and status
export function ignoreStatus(...statuses) {
  return (error) => { if (!statuses.includes(error?.status)) throw error; };
}
export async function api(path, body, method = "POST", requestOptions = {}) {
	if (method === "GET" && path === "/api/state" && store.selection.session_id) path += `?session=${encodeURIComponent(store.selection.session_id)}`;
  const { audio, onProgress, ...fetchOptions } = requestOptions;
  const options = { ...fetchOptions, method, headers: { ...(requestOptions.headers || {}) } };
  if (method === "POST" && path === "/api/message" && !options.headers["Idempotency-Key"]) {
    options.headers["Idempotency-Key"] = globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(16).slice(2)}`;
  }
  if ((method !== "GET" && method !== "HEAD") || ["/api/credentials", "/api/browser-data", "/api/phone-access"].includes(path)) options.headers["X-AgentB-Mutation-Token"] = store.mutation_token;
  if (body !== undefined) { options.headers["Content-Type"] = "application/json"; options.body = JSON.stringify(body); }
  const sample = navigationStateFetchStarted(path);
  let response;
  try { response = await fetch(windowPath(path), options); }
  finally { navigationStateFetchEnded(sample); }
  if (audio === "stream" && response.ok && response.headers.get("Content-Type")?.startsWith("application/x-ndjson")) return response.body;
  if (audio && response.ok) return response.arrayBuffer();
  if (audio) {
    const error = new Error((await response.text()).trim());
    error.status = response.status;
    throw error;
  }
  if (onProgress && response.ok && response.headers.get("Content-Type")?.startsWith("application/x-ndjson")) {
    const reader = response.body.pipeThrough(new globalThis.TextDecoderStream()).getReader();
    let pending = "", result;
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        pending += value;
        const lines = pending.split("\n");
        pending = lines.pop();
        for (const line of lines) {
          if (!line) continue;
          const item = JSON.parse(line);
          if (item.error) throw new Error(item.error);
          if (item.authorization_url) onProgress(item);
          else result = item;
        }
      }
      if (!result) throw new Error("Sign-in did not complete.");
      return result;
    } finally { await reader.cancel(); }
  }
  const data = await response.json().catch(() => ({}));
  // item 35e: a failed request names its path family and status, so a page error says which request failed
  if (!response.ok) { const error = new Error(data.error || `HTTP ${response.status}`); error.field = data.field || ""; error.status = response.status; error.family = requestFamily(path); error.data = data; throw error; }
  return data;
}

let reconnected = false;
const eventSearch = typeof location === "undefined" ? "" : location.search;
const eventQuery = new URLSearchParams();
if (new URLSearchParams(eventSearch).get("instant") === "1") eventQuery.set("instant", "1");
if (store.selection.session_id) eventQuery.set("session", store.selection.session_id);
const eventURL = eventQuery.size ? `/api/events?${eventQuery}` : "/api/events";
navigationEventSourceConstructed();
const source = new EventSource(windowPath(eventURL));
source.onopen = () => {
  navigationEventSourceOpened();
  const connection = document.getElementById("connection");
  if (reconnected && connection) { connection.textContent = "reconnected"; connection.className = ""; setTimeout(() => { connection.textContent = ""; }, 3000); }
  reconnected = true;
};
source.onerror = () => { const connection = document.getElementById("connection"); if (connection) { connection.textContent = "connection lost — retrying"; connection.className = "alarm"; } };
function applyServerEvent(event) {
  try {
    const parsed = JSON.parse(event.data);
    if (parsed.type === "snapshot") navigationSnapshotStarted();
    reduce(parsed);
    return true;
  } catch (error) {
    const eventType = event?.type || "message";
    const message = `invalid ${eventType} event payload; refreshing state`;
    reduce({ type: "error", data: { where: "event_stream", event_type: eventType, message, detail: error?.message || String(error) } });
    console.error(`${message}: ${error?.message || error}`);
    void resync().catch((recoveryError) => {
      const recoveryMessage = `event stream recovery failed after invalid ${eventType} payload`;
      reduce({ type: "error", data: { where: "event_stream", event_type: eventType, message: recoveryMessage, detail: recoveryError?.message || String(recoveryError) } });
      console.error(`${recoveryMessage}: ${recoveryError?.message || recoveryError}`);
    });
    return false;
  }
}
source.onmessage = applyServerEvent;
for (const type of ["snapshot", "projection.patch", "connection.probed", "connection.health", "config.changed", "agent.connection_change", "chat.list.patch", "scheduled.jobs_changed", "capture.review.changed", "update.changed", "app.close_asked", "lan.changed", "watch.changed", "touch.changed"])
  source.addEventListener(type, applyServerEvent);
