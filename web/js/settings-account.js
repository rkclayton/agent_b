import { api, store } from "./bus.js";
import { requestConfirmation } from "./menu-behavior.js";
import { actionTable } from "./settings-action-table.js";
import { patternGroup, patternListRow } from "./settings-pattern.js";

let account = {};
let error = "";
let inFlight;
let timer;
let redraw;
let joinCard;

export const accountActions = actionTable(["account-sign-in", "account-verify", "account-cancel-code", "account-sign-out", "account-delete", "account-remove", "account-pair", "account-allow", "account-deny"]);

function setAccount(value) {
  account = value || {};
  renderJoin();
  clearTimeout(timer);
  if (account.device_state) timer = setTimeout(() => void refreshAccount(redraw), 15000);
}

export function refreshAccount(onChange) {
  if (onChange) redraw = onChange;
  if (inFlight || store.replay) return inFlight;
  inFlight = api("/api/broker/account", undefined, "GET").then(value => {
    error = "";
    setAccount(value);
  }).catch(problem => {
    error = problem.message;
    if (account.device_state) timer = setTimeout(() => void refreshAccount(redraw), 15000);
  }).finally(() => { inFlight = null; redraw?.(); });
  return inFlight;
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
  catch (problem) { error = problem.message; }
  redraw?.();
}

export async function runAccountAction(action, button, sheet, onChange) {
  redraw = onChange;
  const name = action.slice("account-".length);
  const body = {action:name, device:button.dataset.id || ""};
  if (name === "sign-in") body.email = sheet.querySelector("#account-email")?.value.trim() || "";
  if (name === "verify") body.code = sheet.querySelector("#account-code")?.value.trim() || "";
  if (name === "allow" || name === "deny") Object.assign(body, {action:"decision", approve:name === "allow"});
  if (name === "delete" && !await requestConfirmation("Delete account, device links and relay usage? Chats and files stay on each device.", { anchor:button, danger:true, confirmLabel:"Delete account" })) return;
  button.disabled = true;
  try { await changeAccount(body); } finally { button.disabled = false; }
}

export function renderAccountPage({html,attr,row}) {
  const problem = error ? `<p class="field-error" role="status">${html(error)}</p>` : "";
  const button = (action,label,id = "") => `<button type="button" data-action="account-${action}" data-id="${attr(id)}" ${action === "delete" ? 'class="alarm"' : ""}>${label}</button>`;
  if (!account.device_state) {
    const email = row("Email", `<span class="account-controls"><input id="account-email" type="email" class="setting-input" aria-label="Email" autocomplete="email">${button("sign-in","Send code")}</span>`);
    const code = row("Code", `<span class="account-controls"><input id="account-code" class="setting-input" aria-label="Code" inputmode="numeric" maxlength="6" autocomplete="one-time-code">${button("verify","Sign in")}${button("cancel-code","Back")}</span>`);
    return patternGroup("Account",`${account.challenge ? code : email}${problem}`);
  }
  if (account.device_state !== "approved") return patternGroup("Account",row("Status","Waiting for approval on an existing device")+button("sign-out","Sign out")+problem);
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
  return patternGroup("Account",row("Email",html(account.email || ""))+usage+allowance+problem)+patternGroup("Devices on this account",devices || '<p class="settings-pattern-empty">No devices</p>')+`<div class="account-actions settings-pattern-account-actions">${button("sign-out","Sign out")}${button("delete","Delete account")}</div>`;
}
