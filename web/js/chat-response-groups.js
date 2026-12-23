import { groupAdjacentRuns } from "./timeline-groups.js";
import { runTimeSentence } from "./run-summary.js";
import { changedFiles } from "./file-changes.js";

export const thinThoughtTokenLimit = 64;

export function commandActivity(args) {
  if (typeof args?.command === "string" && args.command) return args.command;
  if (typeof args?.executable !== "string" || !args.executable) return "";
  const argv = Array.isArray(args.arguments) ? args.arguments : [];
  return JSON.stringify([args.executable, ...argv]);
}

export function hasVisibleChatContent(item) {
  if (!item || typeof item !== "object") return true;
  // A run that finished had nothing to say, so its notice was hidden.
  // (b) gives it something to say — where the time went — so it is hidden only
  // when there is no time to report, which is every run journalled before that.
  if (item.type === "notice" && item.event?.type === "run.stopped" && item.event?.data?.reason === "done") {
    return Boolean(runTimeSentence(item.event?.data).text);
  }
  if (item.type === "notice" && item.event?.type === "files.delivered") {
    const items = item.event.data?.items;
    return !Array.isArray(items) || items.length > 0;
  }
  if (item.type === "notice" && item.event?.type === "project.instructions_loaded") {
    return Array.isArray(item.event.data?.files) && item.event.data.files.length > 0;
  }
  if (item.type !== "agent") return true;
  return !!item.text || !!item.reasoning || item.done !== true;
}

export function thoughtTokens(item) {
  if (Number.isFinite(Number(item?.reasoningTokens)) && Number(item.reasoningTokens) > 0) return Number(item.reasoningTokens);
  return Math.ceil(Array.from(item?.reasoning || "").length / 3.6);
}

export function isThinThought(item) {
  const tokens = thoughtTokens(item);
  return item?.type === "agent" && !item.text && tokens > 0 && tokens <= thinThoughtTokenLimit;
}

export function groupResponseRows(items = []) {
  return groupAdjacentRuns(
    items,
    (item) => item?.type === "tool" && item.name ? { key: item.name, id: item.key } : null,
    isThinThought,
  ).map((item) => item?.kind !== "adjacent-group" ? item : ({
    kind: "tool-group",
    key: `tool-group:${item.members[0].id}`,
    tool: item.groupKey,
    items: item.items,
    calls: item.members.length,
    thoughts: item.items.filter((entry) => isThinThought(entry)).length,
    failed: uniqueFailures(item.items),
    duration: item.items.reduce((total, entry) => total + itemDuration(entry), 0),
  }));
}

export function responseBlocks(items = [], { keepWorkBoundaries = false } = {}) {
  const blocks = [];
  let block = null;
  const finish = () => {
    if (block && (block.prose || block.steps.length)) blocks.push(block);
    block = null;
  };
  const ensureLeading = (item, index) => {
    if (!block) block = { key: `response-block:leading:${item?.key || index}`, prose: null, steps: [] };
    return block;
  };
  for (const [index, item] of items.entries()) {
    if (item?.type === "work-boundary" && !keepWorkBoundaries) continue;
    if (item?.type === "agent" && item.text) {
      finish();
      block = { key: `response-block:${item.key || index}`, prose: item, steps: [] };
      if (item.reasoning) block.steps.push({ ...item, key: `thought:${item.key || index}`, text: "", done: true });
      continue;
    }
    // ONE KEY FROM THE FIRST DELTA TO THE LAST.
    //
    // A streaming agent item with reasoning and no text yet used to come through
    // here under its OWN key, and the instant it gained a text delta the branch
    // above split its thought out under a `thought:` prefix. reasoning.js keys
    // both its views and the operator's `expanded` set by that key and drops any
    // view whose key went unused in a pass — so the fold he had just opened was
    // looked up under a key that no longer existed, rendered shut, and its view
    // was thrown away. That is the flash he has been reporting.
    //
    // A thought carries the same prefixed key whichever branch renders it, so the
    // open state survives the whole stream. `done` is NOT forced here: while the
    // model is still thinking the line is live, which is what (b) and (d) need.
    if (item?.type === "agent" && item.reasoning) {
      ensureLeading(item, index).steps.push({ ...item, key: `thought:${item.key || index}` });
      continue;
    }
    ensureLeading(item, index).steps.push(item);
  }
  finish();
  return blocks;
}

export function classifyResponseBlocks(blocks = []) {
  const lastTurn = blocks.findLastIndex((block) => block.prose);
  return blocks.map((block, index) => ({
    ...block,
    interstitial: !!block.prose && (index < lastTurn || block.steps.some((item) => item?.type === "tool" || item?.type === "streaming-tool")),
    lastTurn: index === lastTurn,
  }));
}

export function responseHasOnlyThoughts(items = []) {
  return items.length > 0 && items.every((item) => item?.type === "agent");
}

export function responseSummary(items = []) {
  const tools = items.filter((item) => item?.type === "tool").length;
  const thoughts = items.filter((item) => item?.type === "agent" && item.done && thoughtTokens(item) > 0).length;
  const answers = items.filter((item) => item?.type === "agent" && item.text).length;
  const failed = uniqueFailures(items);
  const duration = items.reduce((total, item) => total + itemDuration(item), 0);
  const actions = [];
  const byKind = new Map();
  const add = (kind, count = 1) => {
    if (!kind || !count) return;
    let action = byKind.get(kind);
    if (!action) {
      action = { kind, count: 0 };
      byKind.set(kind, action);
      actions.push(action);
    }
    action.count += count;
  };
  // item 36k (d): a turn's head counts the files it changed, each file once, whichever step
  // changed it — a file tool or a command; a record without a path counts as before
  const changedPaths = new Set();
  const processes = new Set();
  const countFiles = (changes) => {
    for (const change of changes) {
      if (changedPaths.has(change.path)) continue;
      changedPaths.add(change.path);
      add(String(change.diff || "").startsWith("--- /dev/null\n") ? "created_file" : "changed_file");
    }
  };
  for (const item of items) {
    const changed = item?.type === "tool" && item.result?.ok !== false ? changedFiles(item.result?.file_changes).filter((change) => change?.path) : [];
    if (item?.type === "agent" && item.done && thoughtTokens(item) > 0) add("thought");
    else if (item?.type === "tool") {
      const kind = toolActionKind(item);
      if ((kind === "changed_file" || kind === "created_file") && changed.length) countFiles(changed);
      else {
        const key = processIdentity(item);
        if (!key || !processes.has(key)) add(kind);
        if (key) processes.add(key);
        if (kind === "ran_command" || kind === "ran_script") countFiles(changed);
      }
    }
    else if (item?.type === "notice" && item.event?.type === "model.retry" && item.event?.data?.reason === "announced_action") add("continued_once");
    else if (item?.type === "notice" && item.event?.type === "files.delivered") add("files.delivered", Array.isArray(item.event.data?.items) ? item.event.data.items.length : 0);
  }
  return { tools, thoughts, answers, failed, duration, actions };
}

function toolActionKind(item) {
  const name = String(item?.name || "tool");
  if (name === "todo" && item.result?.ok === false) return "task_failed";
  if (name === "todo" && item.args?.action === "read") return "task_read";
  if (name === "list_dir" || name === "search" || name === "process" && item.args?.action === "list") return "looked_around";
  if (name === "write_file" || name === "edit_file") {
    if (item.result?.ok === false) return "file_failed";
    if (Array.isArray(item.result?.file_changes)) {
      const [change] = item.result.file_changes;
      if (!change) return "";
      if (change.diff?.startsWith("--- /dev/null\n")) return "created_file";
      return name === "edit_file" || change.diff ? "changed_file" : "used:write_file";
    }
  }
  if (name === "write_file") return item.result?.file?.existed === true ? "changed_file" : "created_file";
  if (name === "edit_file") return "changed_file";
  if (name === "run_script") return "ran_script";
  if (name === "shell" || name === "process") return "ran_command";
  if (name === "call_service" && item.args?.aggregate?.mode === "compute") return "computed_result";
  if (name === "call_service" && item.args?.aggregate?.mode === "inspect") return "inspected_result";
  const known = new Set(["read_file", "fetch_url", "web_search", "call_service", "code", "image", "cronjob", "remember", "recall", "chat_history", "todo", "ask", "delegate"]);
  return known.has(name) ? name : `used:${name}`;
}

function actionClause({ kind, count }) {
  const one = count === 1;
  switch (kind) {
  case "continued_once": return "continued once";
  case "thought": return one ? "thought for a moment" : `thought ${count} times`;
  case "read_file": return one ? "read a file" : `read ${count} files`;
  case "looked_around": return one ? "looked around" : `looked around ${count} times`;
  case "created_file": return one ? "created a file" : `created ${count} files`;
  case "changed_file": return one ? "changed a file" : `changed ${count} files`;
  case "file_failed": return one ? "1 file change failed" : `${count} file changes failed`;
  case "ran_command": return one ? "ran a command" : `ran ${count} commands`;
  case "ran_script": return one ? "ran a script" : `ran ${count} scripts`;
  case "web_search": return one ? "searched the web" : `searched the web ${count} times`;
  case "fetch_url": return one ? "fetched a page" : `fetched ${count} pages`;
  case "call_service": return one ? "called a service" : `called ${count} services`;
  case "computed_result": return one ? "calculated from saved data" : `ran ${count} calculations`;
  case "inspected_result": return one ? "inspected saved data" : `inspected ${count} saved results`;
  case "code": return one ? "navigated code" : `navigated code ${count} times`;
  case "image": return one ? "read a picture" : `read ${count} pictures`;
  case "cronjob": return one ? "scheduled a job" : `scheduled ${count} jobs`;
  case "remember": return one ? "remembered" : `remembered ${count} things`;
  case "recall": return one ? "recalled" : `recalled ${count} things`;
  case "chat_history": return one ? "looked back" : `looked back ${count} times`;
  case "todo": return one ? "listed tasks" : `listed tasks ${count} times`;
  case "task_read": return one ? "read tasks" : `read tasks ${count} times`;
  case "task_failed": return one ? "1 task action failed" : `${count} task actions failed`;
  case "ask": return one ? "asked you" : `asked you ${count} times`;
  case "ask_photo": return one ? "asked for a photo" : `asked for photos ${count} times`;
  case "ask_network": return one ? "asked for a network reading" : `asked for network readings ${count} times`;
  case "delegate": return one ? "delegated a task" : `delegated ${count} tasks`;
  case "files.delivered": return one ? "shared a file" : `shared ${count} files`;
  default: {
    const name = kind.startsWith("used:") ? kind.slice(5) : kind;
    return one ? `used ${name}` : `used ${name} ${count} times`;
  }
  }
}

export function responseSummarySentence(summary, explicitKinds = 4, includeRemainder = true, rowCount = 0) {
  const actions = summary?.actions || [];
  if (!actions.length) return rowCount ? `${rowCount} ${rowCount === 1 ? "row" : "rows"}` : "";
  let visible = actions;
  let remainder = 0;
  if (actions.length > explicitKinds) {
    const kept = Math.max(1, explicitKinds - 1);
    visible = actions.slice(0, kept);
    remainder = actions.slice(kept).reduce((total, action) => total + action.count, 0);
  }
  const clauses = visible.map(actionClause);
  if (remainder && includeRemainder) clauses.push(`${remainder} more steps`);
  let sentence = clauses.length === 1 ? clauses[0]
    : clauses.length === 2 ? `${clauses[0]} and ${clauses[1]}`
      : `${clauses.slice(0, -1).join(", ")}, and ${clauses.at(-1)}`;
  sentence = sentence.charAt(0).toUpperCase() + sentence.slice(1);
  return sentence;
}

export function finishedWorkSentence(summary, { compact = false, narrow = false, includeFileActions = true } = {}) {
  const actions = summary.actions.filter(({ kind }) => kind !== "thought" &&
    (includeFileActions || (kind !== "created_file" && kind !== "changed_file")));
  const thought = summary.actions.find((action) => action.kind === "thought");
  if (thought && (!compact || actions.length < 2)) actions.push(thought);
  return actions.map((action) => {
    if (action.kind === "ask") return `${narrow ? "" : "asked you "}${action.count} ${action.count === 1 ? "question" : "questions"}`;
    if (narrow && action.kind === "fetch_url") return `${action.count} ${action.count === 1 ? "page" : "pages"}`;
    return actionClause(action);
  }).join(", ");
}

export function finishedWorkKey(item) {
  if (item?.type === "agent" && item.done && thoughtTokens(item)) return "thought";
  if (item?.type !== "tool") return "";
  const args = item.args || {};
  const target = item.name === "fetch_url" ? shortToolTarget(item.name, args)
    : args.service ? `${args.service}\n${args.method || ""}\n${args.path || ""}`
      : (commandActivity(args) || (args.path ?? args.file ?? args.filename ?? args.script ?? args.query ?? args.question ?? args.task ?? args.name ?? args.scope ?? ""));
  return `${item.name}\n${toolActionKind(item)}\n${target}`;
}

export function isIdenticalSingleStepFold(items = [], blocks = []) {
  if (blocks.length !== 1 || blocks[0].prose || blocks[0].steps.length !== items.length) return false;
  return blocks[0].steps.every((item, index) => item === items[index] || item?.key === items[index]?.key);
}

export function isHeaderlessSteps(steps = []) {
  const summary = responseSummary(steps);
  return steps.length > 0 && steps.length <= 2 && summary.tools <= 1 && summary.thoughts <= 1 && steps.every((item) => item?.type === "tool" || item?.type === "agent");
}

export function itemFailed(item) {
  if (item?.type !== "tool") return false;
  if (item.result?.ok === false) return true;
  const outcome = item.result?.command_outcome;
  return !!outcome && outcome.purpose !== "inspection" &&
    (outcome.steps?.first_failed > 0 || outcome.state === "exited" && outcome.exit !== 0 || ["launch_failed", "timed_out", "unknown"].includes(outcome.state));
}

function processIdentity(item) {
  if (item?.type !== "tool" || item.name !== "process") return "";
  const outcome = item.result?.command_outcome;
  const id = outcome?.id || processID(item);
  return id ? JSON.stringify([outcome?.run || item.run_id, id]) : "";
}

function uniqueFailures(items) {
  const processes = new Set();
  let failures = 0;
  for (const item of items) {
    if (!itemFailed(item)) continue;
    const key = processIdentity(item);
    if (key && processes.has(key)) continue;
    if (key) processes.add(key);
    failures++;
  }
  return failures;
}

export function commandOutcomeLabel(outcome) {
  if (!outcome) return "";
  if (outcome.verification_status === "skipped") return "Verification skipped";
  if (outcome.wait_timed_out) return "Wait timed out · process running";
  switch (outcome.state) {
    case "exited": {
      const step = outcome.steps?.first_failed;
      if (step) return `Step ${step} failed · Exit ${outcome.exit}`;
      if (outcome.steps?.status === "unknown") return `Steps unverified · Exit ${outcome.exit}`;
      return `Exit ${outcome.exit}`;
    }
    case "launch_failed": return "Launch failed";
    case "timed_out": return "Process timed out";
    case "cancelled": return "Process cancelled";
    case "interrupted": return "Process interrupted";
    case "unknown": return "Process outcome unknown";
    default: return "";
  }
}

export function responseStepOutcome(items = [], { movedPast = false } = {}) {
  const openChecks = new Set();
  for (const item of items) {
    const outcome = item?.result?.command_outcome;
    const failed = itemFailed(item);
    if (outcome?.purpose === "verification" && outcome.operation) {
      if (failed || outcome.verification_status === "skipped" || outcome.steps?.status === "unknown") openChecks.add(outcome.operation);
      else if (outcome.state === "exited" && outcome.exit === 0) openChecks.delete(outcome.operation);
    }
  }
  const failures = uniqueFailures(items);
  const lastTool = [...items].reverse().find((item) => item?.type === "tool");
  const alarm = openChecks.size > 0 || failures > 0 && !movedPast && itemFailed(lastTool);
  return { alarm, retried: alarm ? 0 : failures };
}

function literalPowerShellScript(command) {
  // Paths mentioned inside -Command may be data. Require a literal script invocation.
  const match = /^(?:powershell|pwsh)(?:\.exe)?\s+(?:(?:-noprofile|-nologo|-noninteractive|-executionpolicy\s+\w+)\s+)*-file\s+(?:[\x22]([^\x22$\x60]+\.ps1)\x22|[\x27]([^\x27]+\.ps1)\x27|([^\s\x22\x27;&|$\x60]+\.ps1))(?=\s|$)/i.exec(command);
  return match && (match[1] || match[2] || match[3]);
}

export function repeatedWorkRows(items) {
  return groupAdjacentRuns(items, repeatKey);
}

function repeatKey(item) {
  {
    if (item?.type !== "tool" || !item.key || item.result?.ok !== true) return null;
    const args = item.args;
    if (!args || typeof args !== "object" || Array.isArray(args)) return null;
    let target;
    switch (item.name) {
    case "read_file":
    case "edit_file":
    case "write_file": target = args.path || args.file || args.filename; break;
    case "fetch_url": target = args.url || args.uri; break;
    case "shell": target = args.command; break;
    }
    if (typeof target !== "string" || !target.trim()) return null;
    return { key: JSON.stringify([item.run_id, item.name, toolActionKind(item), item.result.file?.existed, target]), id: item.key };
  }
}

// Item 36q. A step list's rows: a thought that is followed by a call rides on that call's row
// (a); the calls on one background command are one row (b); consecutive repeats merge, live or
// finished (c). Every thought, call and time stays reachable by opening its row (e).
//   { kind: "step", item, thought? } · { kind: "command", units, key } · { kind: "repeat", units, key }
// A unit is { item, thought? }; a thought that no call follows is a step of its own.
export function isThoughtStep(item) {
  return item?.type === "agent" && !item.text && String(item.key || "").startsWith("thought:");
}

export function processID(item) {
  if (item?.type !== "tool" || item.name !== "process" || !item.args || typeof item.args !== "object") return "";
  if (typeof item.args.id === "string" && item.args.id) return item.args.id;
  const content = String(item.content || "");
  if (item.args.action === "start" && content.startsWith("started ")) return content.slice(8).split(/\s/)[0];
  return "";
}

export function workRows(steps = []) {
  const units = [];
  for (let index = 0; index < steps.length; index++) {
    const item = steps[index], next = steps[index + 1];
    if (isThoughtStep(item) && (next?.type === "tool" || next?.type === "streaming-tool")) {
      units.push({ item: next, thought: item });
      index++;
    } else units.push({ item });
  }
  const classify = (unit) => {
    if (!unit) return null;
    if (changedFiles(unit.item?.result?.file_changes).length) return null;
    const id = processID(unit.item);
    if (id) return { key: "process\0" + JSON.stringify([unit.item.run_id, id]), command: true };
    const repeat = repeatKey(unit.item);
    return repeat && { key: "repeat\0" + repeat.key };
  };
  return groupAdjacentRuns(units, classify).map((unit) => unit.kind === "adjacent-group"
    ? { kind: unit.members[0].command ? "command" : "repeat", units: unit.items, key: unit.items[0].item.key }
    : { kind: "step", ...unit, key: unit.item?.key });
}

// (d) a long list shows its newest rows and one row for the rest
export const newestStepRows = 5;
export function newestRows(rows, open = false, limit = newestStepRows) {
  if (open || rows.length <= limit) return { earlier: 0, rows };
  return { earlier: rows.length - limit, rows: rows.slice(-limit) };
}

// a command row: named by what was started, its whole time from the start to its last call
export function commandRowLabel(units, workspace, live = false) {
  const start = units.find((unit) => unit.item.args?.action === "start")?.item;
  const target = start ? shortToolTarget("shell", start.args, workspace) : processID(units[0].item);
  const outcome = units.findLast(unit => unit.item.result?.command_outcome)?.item.result.command_outcome;
  const status = commandOutcomeLabel(outcome);
  return (status ? `${status} · ` : "") + (live ? "Running " : "Ran ") + (target || "a command");
}

export function commandRowTime(units) {
  const outcome = units.findLast(unit => unit.item.result?.command_outcome)?.item.result.command_outcome;
  if (outcome && Number.isFinite(outcome.elapsed_ms)) return outcome.elapsed_ms;
  return units.reduce((total, unit, index) => total + Number(unit.item.result?.ms || 0) + Number(unit.item.argumentMS || 0) +
    (index > 0 ? Number(unit.thought?.thinkingMS || 0) : 0), 0);
}

export function commandRowLive(units) {
  const last = units.at(-1).item;
  const state = last.result?.command_outcome?.state;
  if (state) return state === "launched" || state === "running";
  return !last.result || last.args?.action !== "kill";
}

// Summaries describe simple literal invocations. Other source stays in the expanded step.
function simpleCommand(command, workspace, fallback) {
  const navigation = /^(set-location|cd)\s+(?:(?:-literalpath|-path)\s+)?(?:[\x27]([^\x27\r\n]+)\x27|[\x22]([^\x22$\x60\r\n]+)\x22|([^\s;&|\x22\x27$\x60\(\){}]+))[ \t]*(?:([;\r\n]+)\s*([\s\S]+)|$)/i.exec(command);
  let destination = "";
  if (navigation) {
    const path = navigation[2] || navigation[3] || navigation[4];
    const normalize = value => String(value || "").replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
    const leaf = path.split(/[\\/]/).filter(Boolean).at(-1);
    if (!leaf || /[\x00-\x1f]/.test(leaf)) return fallback;
    if (!navigation[6]) return navigation[1] + " " + leaf;
    if (path !== "." && normalize(path) !== normalize(workspace)) destination = " in " + leaf;
    command = navigation[6].trim();
  }
  const script = literalPowerShellScript(command);
  if (/[;&|\r\n\x60]/.test(command)) return fallback;
  if (script) return script.split(/[\\/]/).at(-1) + destination;
  if (/^(?:powershell|pwsh)(?:\.exe)?(?:\s|$)/i.test(command)) return "PowerShell command" + destination;
  const file = /^(Get-Content)\s+(?:(?:-LiteralPath|-Path)\s+)?(?:[\x27]([^\x27]+)\x27|[\x22]([^\x22$]+)\x22|([\w./\\:-]+))$/i.exec(command);
  if (file) return "Get-Content " + (file[2] || file[3] || file[4]).split(/[\\/]/).at(-1) + destination;
  const words = command.split(/\s+/);
  if (!/^[a-zA-Z][\w.-]*$/.test(words[0])) return fallback;
  const program = words[0].toLowerCase();
  if (program === "git" && /^(status|diff|log|show|switch|checkout|add|commit|push|pull|fetch|merge|branch|rebase|restore|reset|stash|rev-parse|ls-files)$/i.test(words[1])) {
    const action = words.slice(0, 2);
    if (words[1] === "stash" && /^(pop|list|push|apply|drop|show)$/.test(words[2])) action.push(words[2]);
    return action.join(" ") + destination;
  }
  if ((program === "gradlew" || program === "gradlew.bat") && /^[a-zA-Z][\w:.-]*$/.test(words[1])) {
    return words.slice(0, words[2] === "--info" ? 3 : 2).join(" ") + destination;
  }
  return fallback === "PowerShell script" ? fallback : words[0] + destination;
}


export function shortToolTarget(name, args, workspace) {
  if (!args || typeof args !== "object" || Array.isArray(args)) return "";
  if (name === "call_service" && (args.aggregate?.mode === "compute" || args.aggregate?.mode === "inspect")) return "";
  if (name === "shell" || (name === "process" && args.action === "start")) {
    if (!args.command && typeof args.executable === "string") {
      return args.executable.split(/[\\/]/).filter(Boolean).at(-1) || "a command";
    }
    return simpleCommand(String(args.command || "").trim(), workspace, "a command");
  }
  if (name === "run_script") {
    if (args.language === "powershell" && typeof args.source === "string") return simpleCommand(args.source.trim(), workspace, "PowerShell script");
    const language = { powershell: "PowerShell", node: "Node", python: "Python" }[args.language];
    return typeof language === "string" ? language + " script" : "";
  }
  const rawURL = args.url || args.uri;
  if (rawURL) {
    try { return new URL(String(rawURL)).host; } catch { return String(rawURL).slice(0, 48); }
  }
  const path = args.path || args.file || args.filename;
  if (path) return String(path).split(/[\\/]/).filter(Boolean).at(-1) || "";
  if (args.task) return String(args.task).trim().split(/\s+/).slice(0, 5).join(" ");
  const first = Object.values(args)[0];
  return first === undefined ? "" : String(first).trim().split(/\s+/).slice(0, 5).join(" ");
}

export function concreteToolLabel(entry, workspace) {
  if (entry.name === "todo") {
    return entry.args?.action === "read" ? "Read tasks" : "Update tasks";
  }
  const verb = { read_file: "Read", edit_file: "Edited", write_file: entry.result?.file?.existed === false ? "Created" : entry.result?.file?.existed === true ? "Updated" : "Wrote",
    shell: "Ran", run_script: "Ran", process: entry.args?.action === "start" ? "Ran" : null, fetch_url: "Fetched" }[entry.name];
  if (typeof verb !== "string") return "";
  const target = shortToolTarget(entry.name, entry.args, workspace);
  return target ? verb + " " + target : "";
}

export function lastActivityLabel(items, workspace) {
  const entry = items.findLast(item => item.type === "tool" && item.result);
  if (!entry) return "";
  const label = concreteToolLabel(entry, workspace) || responseSummarySentence(responseSummary([entry]));
  if (!label) return "";
  return "last " + label[0].toLowerCase() + label.slice(1) + (entry.result.ok === false ? " (failed)" : "");
}

function itemDuration(item) {
  if (item?.type === "tool") return Number(item.result?.ms || 0);
  if (item?.type === "agent") return Number(item.thinkingMS || 0);
  return 0;
}
