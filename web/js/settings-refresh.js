// split from settings.js (item 3bh): a pure move
import { api, reduce, store } from "./bus.js";
import { setWaitProgress } from "./wait.js";
import { errors, probeMessages, render, sheet } from "./settings.js";
import { refreshOperatorFileState, refreshWorkspaceState } from "./settings-navigation.js";
import { settingsState } from "./settings-state.js";

export async function refreshMeasurement(id) {
  for (let attempt = 0; attempt < 400; attempt += 1) {
    await new Promise((resolve) => setTimeout(resolve, 750));
    const state = await api(`/api/eval/measure?connection_id=${encodeURIComponent(id)}`, undefined, "GET").catch(() => null);
    if (state?.running) {
      // The bar follows the run: its line is the brief and the arm the server is
      // on, and the fraction is real because the brief count is fixed.
      const seat = sheet.querySelector(`[data-harness-wait="${CSS.escape(id)}"] .wait`);
      const walking = { line: state.text || "running the briefs", processed: Number(state.processed) || 0, total: Number(state.total) || 0 };
      probeMessages.set(id, { ...(probeMessages.get(id) || {}), harnessWalking: walking });
      if (seat) { seat.querySelector(".wait-line").textContent = walking.line; setWaitProgress(seat, walking); }
      else if (settingsState.open && settingsState.activeSection === "agents") render();
      continue;
    }
    if (!state) continue;
    probeMessages.set(id, { ...(probeMessages.get(id) || {}), measureRunning: false, harnessWalking: null, message: state.error || "", alarm: !!state.error }); // item 356: the grade is shown once, by renderMeasurement
    reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
    if (settingsState.open && settingsState.activeSection === "agents") render();
    return;
  }
}

// pairing and phone presence both change independently of a press.
// Keep watching for the whole time Settings is open so an absent phone becomes present,
// or a live phone becomes absent, without a reload.

let hiddenFor = null;
export function hidePairingCode() {
  const status = settingsState.brokerStatus;
  if (!status?.offer?.code || status.offer.hidden) return;
  status.offer.hidden = true;
  if (!status.offer.pairing_id) {
    hiddenFor = status.paired_device || "";
    delete status.offer;
    status.codeHidden = true;
  }
  if (settingsState.open && settingsState.activeSection === "devices") render();
  void api("/api/broker", { action: "hide" }, "POST", { keepalive: true }).catch(error => {
    settingsState.brokerMessage = error.message;
    settingsState.brokerAlarm = true;
  });
}

function hideIfBackground() {
  if (document.hidden || !document.hasFocus()) hidePairingCode();
}

export function watchBrokerPairing() {
	if (settingsState.brokerWatch) return;
  window.addEventListener("blur", hidePairingCode);
  window.addEventListener("pagehide", hidePairingCode);
  document.addEventListener("visibilitychange", hideIfBackground);
	settingsState.brokerWatch = setInterval(async () => {
		await refreshBrokerStatus();
		if (settingsState.open && settingsState.activeSection === "devices") render();
	}, 1500);
}

export function showCredentialInputError(error) {
  settingsState.credentialMessage = error.message;
  settingsState.credentialAlarm = true;
  settingsState.credentialErrorField = ["name", "origin", "secret", "header", "tenant", "client_id", "scopes"].includes(error.field) ? error.field : "";
  settingsState.revealCredentialError = !!settingsState.credentialErrorField;
}

export async function refreshCredentials() {
	try {
		const listing = await api("/api/credentials", undefined, "GET");
		settingsState.credentialList = listing.credentials || [];
	} catch (error) {
		settingsState.credentialList = [];
		settingsState.credentialMessage = error.message;
		settingsState.credentialAlarm = true;
	}
}

export async function refreshStorage() {
  await Promise.all([refreshStorageUsage(), refreshBrowserData(), refreshOperatorFileState(), refreshWorkspaceState()]);
}

export async function refreshStorageUsage() {
  try {
    settingsState.storageUsage = await api("/api/storage-usage", undefined, "GET");
    errors.delete("storage");
  } catch (error) {
    settingsState.storageUsage = null;
    errors.set("storage", error.message);
  }
  if (settingsState.open && settingsState.activeSection === "storage") render();
}

async function refreshBrowserData() {
  try {
    settingsState.browserDataBytes = (await api("/api/browser-data", undefined, "GET")).bytes;
    errors.delete("browser-data");
  } catch (error) {
    settingsState.browserDataBytes = null;
    errors.set("browser-data", error.message);
  }
  if (settingsState.open && settingsState.activeSection === "storage") render();
}

export async function watchCredentialSignIn(name) {
	for (let attempt = 0; attempt < 300; attempt += 1) {
		await new Promise((resolve) => setTimeout(resolve, 1000));
		await refreshCredentials();
		const entry = settingsState.credentialList.find((item) => item.name === name);
		if (entry?.account) {
			settingsState.credentialDevice = {};
			settingsState.credentialMessage = `signed in as ${entry.account}`;
			settingsState.credentialAlarm = false;
			if (settingsState.open) render();
			return;
		}
	}
}

export async function refreshBrokerStatus(openNetwork = false) {
	try { settingsState.brokerStatus = await api("/api/broker/status", undefined, "GET", openNetwork ? { headers: { "X-AgentB-Network": "open" } } : {}); }
	catch { settingsState.brokerStatus = { state: "unknown" }; }
	if (settingsState.brokerStatus.offer) {
    hiddenFor = null;
    if (!settingsState.open || settingsState.activeSection !== "devices") hidePairingCode();
    else { watchBrokerPairing(); if (!settingsState.brokerStatus.offer.pairing_id) hideIfBackground(); }
  }
  if (hiddenFor !== (settingsState.brokerStatus.paired_device || "")) hiddenFor = null;
  settingsState.brokerStatus.codeHidden = hiddenFor !== null;
	if (settingsState.activeSection === "devices") await refreshPhoneAccess();
}

export async function refreshPhoneAccess() {
	settingsState.phoneAccessError = "";
	if (!settingsState.brokerStatus.paired_device) { settingsState.phoneAccess = null; return; }
	try { settingsState.phoneAccess = await api("/api/phone-access", undefined, "GET"); }
	catch (error) { settingsState.phoneAccess = null; settingsState.phoneAccessError = error.message; }
}

export async function refreshSignInStart() {
	try { settingsState.signInStart = { loaded: true, busy: false, error: "", ...await api("/api/sign-in-start", undefined, "GET") }; }
	catch (error) { settingsState.signInStart = { ...settingsState.signInStart, loaded: true, busy: false, error: error.message }; }
	if (settingsState.open && settingsState.activeSection === "about") render();
}

export async function refreshNotificationStatus() {
	try {
		settingsState.notificationStatus = await api("/api/notifications", undefined, "GET");
	} catch (error) {
		settingsState.notificationStatus = { configured: false, host: "" };
		settingsState.notificationMessage = error.message;
		settingsState.notificationAlarm = true;
	}
	if (settingsState.open && settingsState.activeSection === "notifications") render();
}

export async function notificationAction(action, way = "", url = "") {
	const input = sheet.querySelector("#discord-webhook-url");
	settingsState.notificationBusy = true;
	settingsState.notificationAlarm = false;
	settingsState.notificationMessage = action === "test" ? "Sending test…" : "Saving…";
	if (input) input.value = "";
	render();
	try {
		const result = await api("/api/notifications", action === "save" ? { action, url } : { action, way });
		settingsState.notificationStatus = result.notifications || settingsState.notificationStatus;
		if (action !== "test") settingsState.notificationEditing = false;
		settingsState.notificationMessage = action === "test" ? Object.entries(result.answers || {}).map(([way, answer]) => `${way} · ${answer}`).join(" · ") : action === "clear" ? "Discord notifications disabled." : "Discord webhook saved.";
	} catch (error) {
		settingsState.notificationMessage = error.message;
		settingsState.notificationAlarm = true;
	} finally {
		settingsState.notificationBusy = false;
		if (settingsState.open) render();
	}
}

export async function installUpdate() {
	store.update = { ...(store.update || {}), installing: true, error: "" };
	render();
	try {
		const result = await api("/api/update", { action: "install", session_id: store.selection?.session_id || "" });
		store.update = result.update || store.update;
	} catch (error) {
		// item 36r: a run in session — the page asks (app-close.js); the status line says it waits.
		store.update = { ...(store.update || {}), installing: false, error: error.status === 409 && error.field === "run" ? "" : error.message };
	}
	if (settingsState.open) render();
}

export async function checkUpdate() {
	store.update = { ...(store.update || {}), checking: true, error: "" };
	render();
	try {
		store.update = await api("/api/update", { action: "check" });
	} catch (error) {
		store.update = { ...(store.update || {}), checking: false, error: error.message };
	}
	if (settingsState.open) render();
}
