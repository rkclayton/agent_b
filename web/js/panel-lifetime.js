import { activeRunMS } from "./run-summary.js";
// the first agent, made with the first model
export const firstAgentTools = ["read_file", "list_dir", "write_file", "edit_file", "search", "shell", "remember", "recall", "fetch_url", "web_search", "run_script", "call_service", "delegate"];
export function agentKey(agent) {
  if (agent?.id) return agent.id;
  const name = String(agent?.name || "").trim().toLowerCase();
  return name === "agent_b" ? name : name.replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");
}

export function assignedConnection(agent, connections) {
  if (!agent) return undefined;
  if (agent.model_assignment || agent.b) {
    const id = agent.model_assignment?.connection_id ?? agent.b;
    return connections.find((connection) => connection.id === id);
  }
  return connections[0];
}

export function modelChoice(connection, model = connection?.model) {
  if (!connection) return { name: "", server: "", fullName: "" };
  let host = connection.base_url || "";
  try { host = new URL(host).host; } catch {}
  const fullName = String(model || "").trim();
  const name = /^(?:[a-z]:)?[\\/]/i.test(fullName) ? fullName.split(/[\\/]/).pop() || fullName : fullName;
  const server = connection.id === "installed-local" ? "This computer" : [connection.label, host].filter(Boolean).join(" · ");
  return { name, server, fullName };
}

export function ratio(part, whole) {
  return whole > 0 ? `${(100 * part / whole).toFixed(1)}%` : "0.0%";
}

export function duration(milliseconds) {
  const ms = Number(milliseconds || 0);
  if (ms < 1000) return `${ms} ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(1)} s`;
  return `${(ms / 60000).toFixed(1)} min`;
}

export function compactionFigures(session = {}) {
  return `${Number(session.compaction_count || 0)} compactions · ${Number(session.compaction_model_calls || 0)} summaries`;
}

const whole = new Intl.NumberFormat("en-US", { maximumFractionDigits: 0 });
const compact = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });

export function activitySummary(counters = {}, tools = []) {
  const runs = Number(counters.runs || 0);
  if (!runs) return null;
  const { calls, failures } = Object.values(counters.tools || {}).reduce((counts, tool) => {
    counts.calls += Number(tool.calls || 0);
    counts.failures += Number(tool.failures || 0);
    return counts;
  }, { calls: 0, failures: 0 });
  const turns = Number(counters.turns || 0);
  const input = Number(counters.prompt_tokens || 0), output = Number(counters.completion_tokens || 0);
  const cached = Math.min(input, Number(counters.cached_tokens || 0)), fresh = input - cached;
  const wall = Number(counters.wall_ms || 0);
  // item 34x: tokens per second only over the time the model was generating,
  // and only over the runs that recorded it, with their count beside it.
  const generationRuns = Number(counters.generation_runs || 0), generationMS = Number(counters.generation_ms || 0);
  const speed = generationRuns && generationMS > 0
    ? [["speed", `${(Number(counters.generation_tokens || 0) / (generationMS / 1000)).toFixed(1)} tok/s (${whole.format(generationRuns)} of ${whole.format(runs)} runs measured)`]] : [];
  const reliability = counters.worker_reliability || {};
  const silent = reliability.silent || 0, finished = Math.max(0, (reliability.completed || 0) - silent);
  const endings = [["finished · " + ratio(finished, runs), finished], ["stopped by you", null],
    ["model failure", reliability.model_failures || 0, true], ["harness failure", reliability.harness_failures || 0, true]];
  if (silent) endings.push(["silent", silent]);
  const time = [["model", Number(counters.run_model_ms || 0)], ["tools", Number(counters.run_tool_ms || 0)],
    ["waiting on you", Number(counters.run_waiting_ms || 0)]];
  const timed = time.reduce((sum, [, ms]) => sum + ms, 0);
  const names = new Set([...tools.map((tool) => tool.name), ...Object.keys(counters.tools || {}).filter(Boolean)]);
  const toolRows = toolUseRows([...names].map((name) => ({ name })), counters.tools);
  const first = String(counters.first_use || "").slice(0, 10), last = String(counters.last_use || "").slice(0, 10);
  const today = new Date().toISOString().slice(0, 10);
  return {
    average: [
      ["time", duration(wall / runs)], ["turns", (turns / runs).toFixed(1)],
      ["new tokens in", whole.format(fresh / runs)], ["reused from cache", whole.format(cached / runs)],
      ["tokens out", whole.format(output / runs)], ...speed, ["tool calls", (calls / runs).toFixed(1)],
    ],
    overall: [
      ["chats", whole.format(counters.chats || 0)], ["runs", whole.format(runs)], ["turns", whole.format(turns)],
      ["tokens in · new / cached", `${compact.format(fresh)} / ${compact.format(cached)}`],
      ["tokens out", compact.format(output)],
      ["tool calls", whole.format(calls) + (failures ? ` · ${whole.format(failures)} failed` : "")], ["time working", workingTime(wall)],
    ],
    endings,
    time: timed ? time.map(([label, ms]) => [label, 100 * ms / timed]) : [],
    used: toolRows.filter((tool) => tool.calls > 0),
    unused: toolRows.filter((tool) => !tool.calls).map((tool) => tool.name),
    since: [first && `since ${first}`, last && `last used ${last === today ? "today" : last}`].filter(Boolean).join(" · "),
  };
}

const learnedMonth = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric" });

function learnedAt(value, now) {
  const at = new Date(value);
  if (Number.isNaN(at.valueOf())) return "—";
  const clock = `${String(at.getHours()).padStart(2, "0")}:${String(at.getMinutes()).padStart(2, "0")}`;
  return `${at.toDateString() === now.toDateString() ? "today" : learnedMonth.format(at)} ${clock}`;
}

// item 3am: what the picked agent has learned. The counts come from its notes and skills
// on disk; the list is the ledger's newest changes, latest first.
export function learningView(ledger = {}, agent = {}, sessions = {}, now = new Date()) {
  const counts = ledger.learned;
  if (!counts) return null;
  const changes = [...(ledger.learning || [])].reverse();
  return {
    role: String(agent?.prompt || "").split("\n").map((line) => line.trim()).find(Boolean) || "",
    figures: [
      ["notes it saved", whole.format(counts.notes || 0)], ["skills it wrote", whole.format(counts.skills || 0)],
      ["yours: notes · skills on", `${whole.format(counts.yours_notes || 0)} · ${whole.format(counts.yours_skills || 0)}`],
      ["last learned", changes.length ? learnedAt(changes[0].at, now) : "—"],
    ],
    rows: changes.map((change) => ({
      when: learnedAt(change.at, now), change: change.kind, what: change.name, chat: sessions[change.chat]?.label || "—",
      alarm: /^(cleared|note removed|skill removed)$/.test(change.kind),
    })),
  };
}

export function workingTime(wall) {
  return wall >= 3_600_000 ? `${(wall / 3_600_000).toFixed(1)} h` : duration(wall);
}

// item 34q: the five most-used agents under the two activity cards, by time
// working, then runs, then name. Each measure is scaled within itself; the
// figures use the cards' own formatting, and every agent's figures, shown or
// not, add up to the totals.
export function topAgents(entries = [], limit = 5) {
  const used = entries.map(({ name = "", model = "", counters = {} }) => ({
    name, model, chats: Number(counters.chats || 0), runs: Number(counters.runs || 0), wall: Number(counters.wall_ms || 0),
  })).filter((entry) => entry.runs > 0 || entry.chats > 0 || entry.wall > 0);
  used.sort((a, b) => b.wall - a.wall || b.runs - a.runs || a.name.localeCompare(b.name));
  const rows = used.slice(0, limit);
  const sum = (list, key) => list.reduce((total, entry) => total + entry[key], 0);
  const most = { chats: Math.max(0, ...rows.map((row) => row.chats)), runs: Math.max(0, ...rows.map((row) => row.runs)), wall: Math.max(0, ...rows.map((row) => row.wall)) };
  const shown = rows.map((row) => ({
    ...row,
    figures: { chats: whole.format(row.chats), runs: whole.format(row.runs), wall: workingTime(row.wall) },
    scale: { chats: most.chats ? row.chats / most.chats : 0, runs: most.runs ? row.runs / most.runs : 0, wall: most.wall ? row.wall / most.wall : 0 },
    sentence: `${row.name}${row.model ? `, ${row.model}` : ""}: ${whole.format(row.chats)} ${row.chats === 1 ? "chat" : "chats"}, ${whole.format(row.runs)} ${row.runs === 1 ? "run" : "runs"}, ${workingTime(row.wall)} working.`,
  }));
  const rest = used.slice(limit);
  return {
    rows: shown,
    rest: { agents: rest.length, chats: sum(rest, "chats"), runs: sum(rest, "runs"), wall: sum(rest, "wall") },
    total: { chats: sum(used, "chats"), runs: sum(used, "runs"), wall: sum(used, "wall") },
  };
}

export function lifetimeRows(counters = {}, percentile = () => 0) {
  const reliability = counters.worker_reliability || {};
  const briefs = Number(reliability.briefs || counters.runs || 0);
  const tokens = Number(counters.prompt_tokens || 0) + Number(counters.completion_tokens || 0);
  const responses = counters.model_response_ms || [];
  return [
    ["chats", counters.chats || 0], ["runs / briefs", counters.runs || 0], ["turns", counters.turns || 0],
    ["approvals raised / approved", `${counters.approvals_raised || 0} / ${counters.approvals_approved || 0}`],
    ["Folder access grants", counters.operator_grants || 0], ["compactions", counters.compactions || 0],
    ["prompt / completion tokens", `${counters.prompt_tokens || 0} / ${counters.completion_tokens || 0}`],
    ["cache-hit ratio", ratio(counters.cached_tokens || 0, counters.prompt_tokens || 0)],
    ["wall time", duration(counters.wall_ms)], ["model response p50 / max", `${duration(percentile(responses, .5))} / ${duration(Math.max(0, ...responses))}`],
    ["first / last use", `${counters.first_use || "—"} / ${counters.last_use || "—"}`],
    ["completion rate", ratio(reliability.completed || 0, briefs)],
    ["interventions / brief", briefs ? (Number(reliability.interventions || 0) / briefs).toFixed(2) : "0.00"],
    ["cost / brief", briefs ? `${(Number(counters.turns || 0) / briefs).toFixed(2)} turns · ${Math.round(tokens / briefs)} tokens · ${duration(Number(counters.wall_ms || 0) / briefs)} · ${ratio(counters.cached_tokens || 0, counters.prompt_tokens || 0)} cache` : "0 turns · 0 tokens · 0 ms · 0.0% cache"],
    ["failure attribution model | harness | brief", `${reliability.model_failures || 0} | ${reliability.harness_failures || 0} | ${reliability.brief_failures || 0}`],
    ["rework rate", ratio(reliability.reworked || 0, briefs)], ["silence rate", ratio(reliability.silent || 0, briefs)],
  ];
}

const lifetimeGroups = {
  Runs: new Set(["chats", "runs / briefs", "turns", "completion rate", "interventions / brief", "cost / brief", "failure attribution model | harness | brief", "rework rate", "silence rate"]),
  Approvals: new Set(["approvals raised / approved", "Folder access grants"]),
  Context: new Set(["compactions", "prompt / completion tokens", "cache-hit ratio"]),
  Time: new Set(["wall time", "model response p50 / max", "first / last use"]),
};

export function groupedLifetimeRows(counters = {}, percentile = () => 0) {
  const rows = lifetimeRows(counters, percentile);
  return Object.entries(lifetimeGroups).flatMap(([group, labels]) => rows
    .filter(([figure]) => labels.has(figure))
    .map(([figure, value]) => ({ group, figure, value })));
}

export function toolUseRows(tools = [], counters = {}) {
  const total = tools.reduce((sum, tool) => sum + Number(counters[tool.name]?.calls || 0), 0);
  return tools.map((tool) => {
    const stats = counters[tool.name] || {};
    const calls = Number(stats.calls || 0);
    return { name: tool.name, calls, failures: Number(stats.failures || 0), lastUsed: stats.last_used || "—", share: total ? 100 * calls / total : 0 };
  }).sort((a, b) => b.calls - a.calls || a.name.localeCompare(b.name));
}

// the per-connection row, lifetime beside the last twenty runs.
//
// Lifetime alone cannot show that a connection has GOT WORSE, and that is the
// question the operator asks of this table. Two columns answer it; one does not.
// Density rules are kept: text only, no bar, no pane, no chart.

function median(values) {
  const sorted = [...(values || [])].map(Number).filter(Number.isFinite).sort((a, b) => a - b);
  if (!sorted.length) return null;
  const middle = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[middle] : Math.round((sorted[middle - 1] + sorted[middle]) / 2);
}

// A share of nothing is not zero per cent, it is nothing. Every figure here can
// be absent, and absent reads "—" rather than a confident 0.0%.
function share(part, whole) {
  return whole > 0 ? String(Math.round(100 * Number(part || 0) / whole)) : "—";
}

function rate(part, whole) {
  return whole > 0 ? `${(100 * Number(part || 0) / whole).toFixed(1)}%` : "—";
}

// runProfile reduces one side of the row -- lifetime, or the recent window -- to
// the figures names.
export function runProfile(counters = {}, recent = false) {
  if (recent) {
    const runs = counters.recent_runs || [];
    const totals = runs.reduce((sum, run) => ({
      total: sum.total + Number(run.total_ms || 0),
      model: sum.model + Number(run.model_ms || 0),
      tool: sum.tool + Number(run.tool_ms || 0),
      waiting: sum.waiting + Number(run.waiting_ms || 0),
      calls: sum.calls + Number(run.tool_calls || 0),
      failures: sum.failures + Number(run.tool_failures || 0),
      empty: sum.empty + Number(run.empty_replies || 0),
      repeated: sum.repeated + Number(run.repeated_calls || 0),
    }), { total: 0, model: 0, tool: 0, waiting: 0, calls: 0, failures: 0, empty: 0, repeated: 0 });
    return {
      runs: runs.length,
      median: median(runs.map(activeRunMS)),
      wall: totals.total,
      model: totals.model, tool: totals.tool, waiting: totals.waiting,
      toolCalls: totals.calls, toolFailures: totals.failures,
      empty: totals.empty, repeated: totals.repeated,
    };
  }
  const times = counters.run_time_ms || [];
  const tools = Object.values(counters.tools || {});
  const worked = counters.run_work_ms || (counters.run_waiting_ms > 0 ? (counters.recent_runs || []).map(activeRunMS) : times);
  return {
    runs: times.length,
    median: median(worked),
    wall: times.reduce((sum, value) => sum + Number(value || 0), 0),
    model: Number(counters.run_model_ms || 0),
    tool: Number(counters.run_tool_ms || 0),
    waiting: Number(counters.run_waiting_ms || 0),
    toolCalls: tools.reduce((sum, tool) => sum + Number(tool.calls || 0), 0),
    toolFailures: tools.reduce((sum, tool) => sum + Number(tool.failures || 0), 0),
    empty: Number(counters.empty_replies || 0),
    repeated: Number(counters.repeated_calls || 0),
  };
}

// runProfileRows is [label, lifetime, recent]. It returns nothing at all when no
// run has ever reported its time, which is every ledger written before
// -- an empty column is more honest than a column of dashes.
export function runProfileRows(counters = {}) {
  const life = runProfile(counters, false);
  const recent = runProfile(counters, true);
  if (!life.runs && !recent.runs) return [];
  // the fourth element is the SEAT, in characters, sized to the
  // widest form the value can take -- not to today's sample. A measured value
  // that changes digit count must not move anything, and a mask cannot help
  // with that: a mask covers a rectangle and the text has left it.
  //
  // The widths come from the formatters above and from the run's own limits:
  //   runs        an integer count, five digits before anyone notices
  //   duration    "21600.0 s" -- six hours; a longer median pushes the column
  //   the triple  "100/100/100", three shares that each reach three digits
  //   rate        "100.0%"
  const pair = (label, read, seat) => [label, read(life), read(recent), seat];
  return [
    pair("runs measured", (p) => String(p.runs), 5),
    pair("median work", (p) => (p.median === null ? "—" : duration(p.median)), 9),
    // The per cent signs are dropped: the label says these are shares, and with
    // them the row wrapped over three lines in Activity's narrow columns.
    pair("model / tools / waiting %", (p) => `${share(p.model, p.wall)}/${share(p.tool, p.wall)}/${share(p.waiting, p.wall)}`, 11),
    pair("empty replies / run", (p) => rate(p.empty, p.runs), 6),
    pair("tool errors", (p) => rate(p.toolFailures, p.toolCalls), 6),
    pair("repeated calls / run", (p) => rate(p.repeated, p.runs), 6),
  ];
}
