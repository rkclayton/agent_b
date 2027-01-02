// The configuration an unattended comparative run needs, made from the shipped
// defaults rather than a copy kept in the test. Anything the run has to change from
// what ships is listed, with why, and that list is written beside the results.
import path from "node:path";
import { fullToolset, shippedConfig } from "./support.mjs";

function set(config, pointer, value, why, deviations) {
  const from = pointer.reduce((node, key) => (node === undefined ? undefined : node[key]), config);
  let node = config;
  for (const key of pointer.slice(0, -1)) node = node[key] ??= {};
  const last = pointer.at(-1);
  if (JSON.stringify(from) === JSON.stringify(value)) return;
  node[last] = value;
  deviations.push({ setting: pointer.join("."), from: from === undefined ? "(absent)" : from, to: value, why });
}

export function runConfig({ root, port, connection, disposableRoot, name }) {
  const { file: templateFile, config } = shippedConfig(root);
  const deviations = [];
  const dataRoot = path.join(disposableRoot, "data", "Agent_b");

  set(config, ["listen"], `127.0.0.1:${port}`, "a fixed port would collide with the installed app", deviations);
  set(config, ["workspace"], path.join(dataRoot, "scratch"), "a throwaway workspace, never the operator's", deviations);
  set(config, ["log_dir"], path.join(dataRoot, "logs"), "the run's tapes stay in the disposable root", deviations);
  set(config, ["connections"], [connection], "the one connection under test, keyed by its own credential file", deviations);
  set(config, ["agents"], [{ name: "Eval", b: connection.id }], "one agent, its default tools, its memory and its own prompt", deviations);
  set(config, ["deliver"], { mode: "chips", exchange_folder: path.join(disposableRoot, "exchange") }, "nothing is written to the operator's exchange folder", deviations);
  set(config, ["notifications", "discord_credential"], "", "a run must not post to anyone's webhook", deviations);
  set(config, ["updates", "auto_check"], false, "a run must not reach the update source", deviations);
  set(config, ["telemetry", "enabled"], false, "a run must not land in the real telemetry digest", deviations);
  set(config, ["run", "max_concurrent"], 1, "trials run one at a time so a result is not mixed with another", deviations);
  set(config, ["signing", "thumbprint"], "", "nothing is signed by a comparative run", deviations);
  set(config, ["shell", "operator_context"], false, "an unattended run never takes the operator's context", deviations);

  // What is deliberately left alone: the shipped prompt (no system_prompt_override),
  // memory, approval mode, context limits. The tools are the shipped ones, named:
  // an agent that names no toolset gets no tools at all (registry.go starts every
  // switch off), so leaving the key out is not "as shipped", it is a run with nothing
  // to offer. The names come from the build in this tree, not from a list kept here.
  const agent = config.agents[0];
  agent.toolset = fullToolset(root);
  delete connection.system_prompt_override;
  // A server that reports no window is refused by the build before a turn starts, so
  // a run measuring nothing would report nothing. Only a connection with no window
  // anywhere is given one, and that is written down. The size is not free: at 8192 the
  // build stopped its own trial with "fixed prompt is 10493 tokens and does not fit
  // the 7168-token window" - the shipped prompt with the shipped 23 tool schemas is
  // larger than the smallest window people run. 32768 is what llama.cpp serves by
  // default, and the smallest window this suite can measure agent_b in at all.
  const reportsWindow = (connection.context?.n_ctx || 0) > 0
    || (connection.models || []).some((model) => (model.context?.n_ctx || 0) > 0);
  if (!reportsWindow) {
    connection.models = [{ model: connection.model, context: { n_ctx: 32768 } }];
    deviations.push({ setting: "connections.0.models", from: "(absent)", to: connection.models, why: "the server reported no context window and the build starts no turn without one; 32768 is llama.cpp's default, because at 8192 the build refused to run the shipped prompt plus its 23 tool schemas (10493 tokens against a 7168-token window)" });
  }

  const notes = [
    `configuration derived from ${path.relative(root, templateFile).replaceAll("\\", "/")} at config_version ${config.config_version}`,
    `connection ${connection.label || connection.id} (${connection.id}), model ${connection.model}`,
    `agent ${agent.name} runs as shipped: its own prompt, the ${agent.toolset.length} tools the build offers, memory as shipped (${config.memory?.enabled === false ? "off" : "on"}), approval mode ${config.approval?.mode}`,
    `named by the run as ${name}`,
  ];
  return { config, deviations, notes };
}
