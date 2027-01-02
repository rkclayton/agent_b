import { canEnrollDesktop, desktopMachineView } from "./desktop-machines.js";
import { remoteWindow } from "./desktop-window.js";
import { renderAgentNetwork } from "./settings-agent-network.js";
import { agentNetwork as network } from "./agent-network.js";
import { accountState } from "./settings-account.js";
import { patternGroup, patternListRow } from "./settings-pattern.js";
import { store } from "./bus.js";

// The Network page (JOB 2, design network.html): Machines, Remote and Agents.
// The machines list left Account & devices; the Agent network left About. A
// machine is on one named network: the network name and the choice of another
// show only when the account carries more than one.
export function renderNetworkPage(context) {
  const { html, attr, currentValue } = context;
  const saved = store.config.agent_network || {};
  const { account, error } = accountState();
  const directory = desktopMachineView();
  const networks = Array.isArray(directory.networks) ? directory.networks : null;
  const many = !!networks && networks.length > 1;
  const newNetwork = directory.state === "ready" && Array.isArray(directory.networks) && directory.networks.length > 0
    ? '<button type="button" data-action="account-machine-new-network">New network</button>' : "";
  const machines = patternGroup(many && directory.network ? `Machines in ${html(directory.network)}` : "Machines", machinesBody({ html, attr, directory, account, error, many }), newNetwork);
  const remote = patternGroup("Remote", remoteSwitch({ saved, currentValue }));
  return `<section class="settings-network">${machines}${remote}${renderAgentNetwork(context)}</section>`;
}

function machinesBody({ html, attr, directory, account, error, many }) {
  const button = (action, label, id = "") => `<button type="button" data-action="account-${action}" data-id="${attr(id)}">${label}</button>`;
  const problem = error ? `<p class="field-error" role="status">${html(error)}</p>` : "";
  // A machine check the account lost is said once here, in one line; a new
  // check is one press.
  const gone = directory.join_gone ? `<p class="field-error" role="status">${html(directory.join_gone)}</p>` : "";
  if (remoteWindow || !canEnrollDesktop(account)) {
    return (account.device_state
      ? '<p class="settings-pattern-empty">Turn on Remote to set up your machines</p>'
      : patternListRow("Not signed in", "", '<button type="button" data-action="settings-section" data-id="devices">Account &amp; devices</button>')) + problem;
  }
  if (directory.state === "create") return button("machine-create", "Set up machine list") + problem + gone;
  if (directory.state === "join") return (directory.joining ? button("machine-check", "Check number") : button("machine-join", "Join machine list")) + problem + gone;
  if (directory.state !== "ready") return "";
  const dot = (online) => `<span class="network-dot${online ? " on" : ""}" aria-hidden="true"></span>`;
  const rows = (directory.machines || []).map(m => {
    const self = m.id === directory.current;
    const value = self ? "This machine" : m.online ? "Online" : "Offline";
    return patternListRow(dot(self || m.online) + html(m.name), "", `<span class="pattern-row-value">${html(value)}</span>` + (self && many ? button("machine-move", "Move") : ""));
  });
  const requests = (directory.joins || []).map(j => patternListRow(html(j.name), "Join request", button("machine-check", "Check number", j.id)));
  return requests.concat(rows).join("") + problem + gone;
}

function remoteSwitch({ saved, currentValue }) {
  const locked = network.pro ? "" : "disabled";
  const on = !!currentValue("agent_network.desktop_enabled", saved.desktop_enabled) && !locked;
  return patternListRow("Open my other machines", "Use another machine's agent_b in this window", `<button type="button" role="switch" aria-checked="${on}" aria-label="Open my other machines" class="switch ${on ? "on" : ""}" data-action="config-toggle" data-path="agent_network.desktop_enabled" data-value="${!on}" ${locked}><span></span></button>`);
}