import { canEnrollDesktop, desktopMachineView, refreshDesktopMachines, showDesktopJoin, startDesktopList } from "./desktop-machines.js";
import { remoteWindow } from "./desktop-window.js";
import { api, store } from "./bus.js";
import { requestConfirmation } from "./card.js";
import { actionTable } from "./settings-action-table.js";
import { patternGroup, patternListRow } from "./settings-pattern.js";

let account = {};
let error = "";
let browserFailed = false;
let inFlight;
let timer;
let redraw;
let joinCard;
let providers = [];

const providerNames = { apple:"Apple", google:"Google" };

function showBrowserFailure(address) {
  if (!account.authorize_url || address !== new URL(account.authorize_url).href) return;
  browserFailed = true;
  redraw?.();
}
globalThis.chrome?.webview?.addEventListener?.("message", event => showBrowserFailure(event.data?.desktopBrowserFailed));
globalThis.addEventListener?.("desktop-browser-failed", event => showBrowserFailure(event.detail));

document.addEventListener("click", event => {
  if (!browserFailed || !event.target.closest?.(".account-code-link")) return;
  browserFailed = false;
  // Let the browser follow this link before replacing the row.
  requestAnimationFrame(() => redraw?.());
});

export const accountActions = actionTable(["account-machine-create", "account-machine-join", "account-machine-check", "account-sign-in", "account-provider", "account-verify", "account-cancel-code", "account-sign-out", "account-delete", "account-remove", "account-pair", "account-allow", "account-deny"]);

function setAccount(value) {
  if (account.authorize_url !== value?.authorize_url) browserFailed = false;
  account = value || {};
  renderJoin();
  clearTimeout(timer);
  if (account.signed_out) void refreshProviders();
  if (account.device_state) timer = setTimeout(() => void refreshAccount(redraw), 15000);
}

export function refreshAccount(onChange) {
  if (onChange) redraw = onChange;
  if (onChange && !account.device_state && !store.replay) void refreshProviders();
  if (inFlight || store.replay) return inFlight;
  inFlight = api("/api/broker/account", undefined, "GET").then(value => {
    error = "";
    setAccount(value);
    if (onChange && !remoteWindow && canEnrollDesktop(value)) {
      return refreshDesktopMachines();
    }
  }).catch(problem => {
    error = problem.message;
    if (account.device_state) timer = setTimeout(() => void refreshAccount(redraw), 15000);
  }).finally(() => { inFlight = null; redraw?.(); });
  return inFlight;
}

async function refreshProviders() {
  const shown = providers.join();
  try { providers = (await api("/api/broker/account/methods", undefined, "GET")).providers || []; }
  catch { providers = []; }
  if (providers.join() !== shown) redraw?.();
}

export function mountAccountJoin(panel) {
  joinCard = document.createElement("div");
  joinCard.className = "account-join";
  joinCard.hidden = true;
  panel.prepend(joinCard);
  void refreshAccount();
}

function renderJoin() {
  if (!joinCard) return;
  const pending = account.devices?.find(device => !device.approved_at);
  const previous = joinCard.dataset.device;
  const next = pending?.identity?.key_id || "";
  if (previous === next) return;
  joinCard.dataset.device = next;
  joinCard.replaceChildren();
  joinCard.hidden = !pending;
  if (!pending) return;
  const text = document.createElement("span");
  text.textContent = `${pending.name} (${pending.kind}) wants to join your account`;
  const actions = document.createElement("div");
  actions.className = "account-actions";
  for (const [label, approve] of [["Allow", true], ["Deny", false]]) {
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = label;
    button.addEventListener("click", async () => {
      for (const control of actions.children) control.disabled = true;
      await changeAccount({action:"decision", device:next, approve});
      for (const control of actions.children) control.disabled = false;
      if (error) text.textContent = error;
    });
    actions.append(button);
  }
  joinCard.append(text, actions);
}

async function changeAccount(body) {
  if (inFlight) await inFlight;
  try { error = ""; setAccount(await api("/api/broker/account", body)); }
  catch (problem) {
    error = problem.message;
    if (account.device_state) {
      const next = await api("/api/broker/account", undefined, "GET").catch(() => null);
      if (next?.signed_out) { error = ""; setAccount(next); }
    }
  }
  redraw?.();
}

export async function runAccountAction(action, button, sheet, onChange) {
  redraw = onChange;
  const name = action.slice("account-".length);
  if (name.startsWith("machine-")) {
    button.disabled = true;
    try {
      error = "";
      if (name === "machine-create") await startDesktopList(button);
      else if (name === "machine-check") {
        const join = desktopMachineView().joins?.find(row => row.id === button.dataset.id);
        if (join) await showDesktopJoin(button, join);
      } else await showDesktopJoin(button);
    } catch (problem) { error = problem.message; }
    finally { button.disabled = false; redraw?.(); }
    return;
  }
  const body = {action:name, device:button.dataset.id || ""};
  if (name === "sign-in") body.email = sheet.querySelector("#account-email")?.value.trim() || "";
  if (name === "provider") body.provider = button.dataset.id;
  if (name === "verify") body.code = sheet.querySelector("#account-code")?.value.trim() || "";
  if (name === "allow" || name === "deny") Object.assign(body, {action:"decision", approve:name === "allow"});
  if (name === "delete" && !await requestConfirmation("Delete account, device links and relay usage?", { detail:"Chats and files stay on each device.", anchor:button, danger:true, confirmLabel:"Delete account" })) return;
  button.disabled = true;
  try { await changeAccount(body); } finally { button.disabled = false; }
  if (name === "provider") {
    if (error) await refreshProviders();
    else if (account.authorize_url) window.open(account.authorize_url, "_blank", "noopener");
  }
}

export function renderAccountPage({html,attr,row}) {
  const message = error || (browserFailed ? "Could not open the default browser." : "");
  const problem = message ? `<p class="field-error" role="status">${html(message)}</p>` : "";
  const button = (action,label,id = "") => `<button type="button" data-action="account-${action}" data-id="${attr(id)}" ${action === "delete" ? 'class="alarm"' : ""}>${label}</button>`;
  if (!account.device_state) {
    const typed = document.getElementById("account-email")?.value || "";
    const email = row("Email", `<span class="account-controls"><input id="account-email" type="email" value="${attr(typed)}" class="setting-input" aria-label="Email" autocomplete="email">${button("sign-in","Send code")}</span>`);
    const others = providers.map(id => button("provider",`Sign in with ${providerNames[id]}`,id)).join("");
    const again = account.authorize_url ? row("Get the code", `<a class="account-code-link" href="${attr(account.authorize_url)}" target="_blank" rel="noopener noreferrer">Open ${providerNames[account.provider]}</a>`) : "";
    const code = again + row("Code", `<span class="account-controls"><input id="account-code" class="setting-input" aria-label="Code" inputmode="numeric" maxlength="6" autocomplete="one-time-code">${button("verify","Sign in")}${button("cancel-code","Back")}</span>`);
    const signedOut = account.signed_out && !account.challenge ? `<p class="settings-feedback alarm" role="status">${html(account.signed_out)}</p>` : "";
    return patternGroup("Account",`${signedOut}${account.challenge ? code : (others ? row("Sign in", `<span class="account-controls">${others}</span>`) : "") + email}${problem}`);
  }
  const directory = desktopMachineView();
  const machineList = () => {
    if (remoteWindow || !canEnrollDesktop(account)) return "";
    if (directory.state === "create") return patternGroup("Your machines", "", button("machine-create","Set up machine list"));
    if (directory.state === "join") return patternGroup("Your machines", "", button("machine-join", directory.joining ? "Check number" : "Join machine list"));
    if (directory.state !== "ready") return "";
    const rows = (directory.machines || []).map(m => patternListRow(html(m.name), m.id === directory.current ? "This machine" : m.online ? "Online" : "Offline", ""));
    const requests = (directory.joins || []).map(j => patternListRow(html(j.name), "Join request", button("machine-check","Check number",j.id)));
    return patternGroup("Your machines", requests.concat(rows).join(""));
  };
  if (account.device_state !== "approved") return patternGroup("Account",row("Status","Waiting for approval on an existing device")+button("sign-out","Sign out")+problem) + machineList();
  const relay = account.relay || {};
  const count = value => new Intl.NumberFormat().format(Number(value || 0));
  const usage = row("Relay this month", `${count(relay.month_bytes)} bytes`);
  const allowance = relay.day_limit ? row("Today", `${count(relay.day_bytes)} / ${count(relay.day_limit)} bytes`) : "";
  const devices = (account.devices || []).map(device => {
    const id = device.identity?.key_id || "";
    const details = `${html(device.kind)}${device.last_seen ? ` · ${html(new Date(device.last_seen).toLocaleString())}` : ""}`;
    if (!device.approved_at) return patternListRow(html(device.name),`${details} · Pending`,button("allow","Allow",id)+button("deny","Deny",id));
    const pair = !account.paired && ["ios","android"].includes(device.kind) ? button("pair","Connect",id) : "";
    return patternListRow(html(device.name),`${details}${id === account.pc ? " · This PC" : ""}`,pair+(id === account.pc ? "" : button("remove","Remove",id)));
  }).join("");
  return patternGroup("Account",(account.email ? row("Email",html(account.email)) : row("Signed in with",(account.sign_in || []).map(id => providerNames[id] || "").filter(Boolean).join(", ")))+usage+allowance+problem)+machineList()+patternGroup("Devices on this account",devices || '<p class="settings-pattern-empty">No devices</p>')+`<div class="account-actions settings-pattern-account-actions">${button("sign-out","Sign out")}${button("delete","Delete account")}</div>`;
}
