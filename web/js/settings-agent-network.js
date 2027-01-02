import { patternGroup, patternListRow } from "./settings-pattern.js";
import { agentNetwork as network, askAgentNetwork } from "./agent-network.js";
import { setSelection, store } from "./bus.js";

// Item 3cj, experimental: the Agent network section and "Ran without your answer". Whether
// it may run is the account's plan, as the account service answered; the page only shows it.
// Opening the page is opening the list: its entries stay, the badges go.
export async function refreshAgentNetwork(redraw) {
  await askAgentNetwork();
  redraw();
  if (network.on && Object.keys(network.unseen || {}).length) await askAgentNetwork({ action: "seen", agent: "" });
}

export async function runAgentNetworkAction(action, button, redraw) {
  if (action === "agent-network-account") return void document.querySelector('.settings-nav [data-id="devices"]')?.click();
  if (action === "agent-network-chat") {
    const session = store.sessions[button.dataset.id];
    if (!session) { network.problem = "That chat was deleted."; return redraw(); }
    document.dispatchEvent(new CustomEvent("settings.close", { detail: { surface: "chat", after: () => setSelection(session.agent_id, session.id) } }));
    return;
  }
  await askAgentNetwork({ action: "undo", id: button.dataset.id });
  redraw();
}

const jobModes = [["ask_then_run", "Ask, then run after 5 min"], ["ask", "Ask, wait for me"], ["run", "Run"], ["off", "Off"]];

export function renderAgentNetwork(context) {
  const { row, html, attr, subhead, currentValue } = context;
  const saved = store.config.agent_network || {};
  const locked = network.pro ? "" : "disabled";
  // The design's rows: the label with its one short line on the left, the
  // control on the right. The control keeps the attributes the save flow reads.
  const line = (label, small, control) => patternListRow(label, small, control);
  const toggle = (path, label, value, small = "") => {
    const on = !!currentValue(path, value) && !locked;
    return line(label, small, `<button type="button" role="switch" aria-checked="${on}" aria-label="${attr(label)}" class="switch ${on ? "on" : ""}" data-action="config-toggle" data-path="${attr(path)}" data-value="${!on}" ${locked}><span></span></button>`);
  };
  const select = (path, label, options, value, kind = "text") => {
    const chosen = String(currentValue(path, value));
    return line(label, "", `<select aria-label="${attr(label)}" class="setting-input" data-path="${attr(path)}" data-kind="${kind}" ${locked}>${options.map(([id, name]) => `<option value="${attr(id)}" ${String(id) === chosen ? "selected" : ""}>${html(name)}</option>`).join("")}</select>`);
  };
  const later = (label) => row(label, '<span class="control-note">Later version</span>');
  const plan = network.pro ? "" : row("Plan", `<span class="setting-value">Agent network is part of agent_b Pro</span>${network.signed_in ? '<a href="https://agentb.app" target="_blank" rel="noopener noreferrer">Upgrade</a>' : '<button type="button" data-action="agent-network-account">Sign in</button>'}`);
  const agents = store.config.agents || [];
  return `<section class="agent-network">${patternGroup("Agents",`${plan}
  ${toggle("agent_network.enabled", "Agents talk to each other", !!saved.enabled, "They can send messages and jobs on this network")}
  ${later("Name of this install")}
  ${select("agent_network.incoming", "Incoming jobs", jobModes, saved.incoming || "ask_then_run")}
  ${agents.length > 1 ? agents.map((agent) => select(`agent_network.by_agent.${agent.id}`, `Jobs for ${agent.name}`, [["", "Same as Incoming jobs"], ...jobModes], saved.by_agent?.[agent.id] || "")).join("") : ""}
  ${later("Agents use this install's tools")}
  ${later("Share this install's models")}
  ${toggle("agent_network.skill_changes", "Agents change skills", saved.skill_changes !== false, "Every change is shown and can be undone")}
  ${select("agent_network.hop_limit", "Hop limit", [[2, "2"], [4, "4"], [8, "8"]].concat([2, 4, 8, 0, undefined].includes(saved.hop_limit) ? [] : [[saved.hop_limit, String(saved.hop_limit)]]), saved.hop_limit || 4, "number")}
  ${network.problem ? `<p role="alert" class="settings-feedback alarm">${html(network.problem)}</p>` : ""}
  ${network.on ? subhead("Ran without your answer") + ranList(html, attr) : ""}`)}</section>`;
}

function marked(text, mark) {
  return text ? text.split("\n").map((line) => `${mark} ${line}`).join("\n") : "";
}

function ranList(html, attr) {
  if (!network.entries.length) return '<p class="settings-chip-empty">Nothing</p>';
  const count = (value, word) => value ? `${value} ${word}${value === 1 ? "" : "s"}` : "";
  const when = (at) => {
    const time = new Date(at), today = time.toDateString() === new Date().toDateString();
    return time.toLocaleString([], today ? { hour: "2-digit", minute: "2-digit" } : { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
  };
  return `<ul class="agent-network-list">${network.entries.map((entry) => {
    if (entry.kind === "skill") {
      const did = !entry.before ? "added" : !entry.after ? "changed or removed" : "edited";
      return `<li><time>${html(when(entry.at))}</time><div><span class="agent-network-skill">Skill changed</span> <b>${html(entry.agent)}</b> ${did} "${html(entry.skill)}"${entry.owner_name !== entry.agent ? ` of ${html(entry.owner_name)}` : ""}${entry.why ? ` · ${html(entry.why)}` : ""}
      <pre>${html([marked(entry.before, "−"), marked(entry.after, "+")].filter(Boolean).join("\n"))}</pre></div>
      ${entry.undone ? "<span>Undone</span>" : `<button type="button" data-action="agent-network-undo" data-id="${attr(entry.id)}">Undo</button>`}</li>`;
    }
    const did = [count(entry.files, "file") && `${count(entry.files, "file")} written`, count(entry.commands, "command")].filter(Boolean).join(", ") || "no files or commands";
    return `<li><time>${html(when(entry.at))}</time><div><b>${html(entry.agent)}</b> ran "${html(entry.title)}" from ${html(entry.from)} · ${html(entry.why)} · ${did}${entry.outcome === "done" ? "" : " · did not finish"}</div>
    <button type="button" data-action="agent-network-chat" data-id="${attr(entry.chat)}">Open</button></li>`;
  }).join("")}</ul>`;
}
