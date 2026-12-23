import { api, store } from "./bus.js";
import { actionTable } from "./settings-action-table.js";

// Item 3cj: what the Agent network answered last, for the badge in the header and the page in
// Settings. It imports no page of Settings, so the shell can load it at start.
export const agentNetwork = { pro: false, signed_in: false, on: false, entries: [], unseen: {}, problem: "" };
export const agentNetworkActions = actionTable(["agent-network-undo", "agent-network-chat", "agent-network-account"]);
const listeners = new Set();

export const agentNetworkUnseen = (agentID) => agentNetwork.on ? agentNetwork.unseen?.[agentID] || 0 : 0;
export const onAgentNetwork = (listener) => listeners.add(listener);

export async function askAgentNetwork(body, query = "") {
  try {
    const answer = await api(`/api/agent-network${query}`, body, body ? "POST" : "GET");
    if (query) delete answer.entries;
    Object.assign(agentNetwork, answer, { problem: "" });
  } catch (error) { agentNetwork.problem = error.message; }
  for (const listener of listeners) listener();
}

// The badge asks for counts only, and only while the network is switched on.
export async function refreshAgentNetworkBadge() {
  if (store.config.agent_network?.enabled && !store.replay) await askAgentNetwork(undefined, "?badge=1");
}
