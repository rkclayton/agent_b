import { registerMenu } from "./menu-behavior.js";
import { requestConfirmation } from "./card.js";

let byChat = new Map(), legacy = [], checks = [], refreshPending, refreshAgain;
let api;
export function createTimerIcon() {
  const icon = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  icon.setAttribute("viewBox", "0 0 24 24");
  icon.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(icon.namespaceURI, "path");
  path.setAttribute("d", "M12 3.5a8.5 8.5 0 1 1 0 17 8.5 8.5 0 0 1 0-17zM12 7.5V12l3 2");
  icon.append(path);
  return icon;
}
const listeners = new Set();
const local = (date) => date ? new Date(date).toLocaleString(undefined, { dateStyle: "short", timeStyle: "short" }) : "";
const node = (tag, text, className) => {
  const value = document.createElement(tag);
  if (text) value.textContent = text;
  if (className) value.className = className;
  return value;
};

const option = (text, value) => {
  const choice = node("option", text);
  choice.value = value;
  return choice;
};
const CHECKED = { ran: "Ran", nothing: "Checked, nothing pending", check_failed: "Check failed" };

function update({jobs, checks: offered}) {
  checks = offered || [];
  byChat = new Map();
  legacy = [];
  for (const job of jobs || []) {
    if (!job.owner) legacy.push(job);
    else {
      if (!byChat.has(job.owner)) byChat.set(job.owner, []);
      byChat.get(job.owner).push(job);
    }
  }
  for (const listener of listeners) listener();
}

function refresh() {
  if (refreshPending) { refreshAgain = true; return; }
  refreshPending = api("/api/schedules", undefined, "GET").then(update).catch(() => {}).finally(() => {
    refreshPending = null;
    if (refreshAgain) { refreshAgain = false; refresh(); }
  });
}

export function connectSchedules(request, subscribe) {
  if (api) return;
  api = request;
  subscribe((_state, event) => { if (["scheduled.jobs_changed", "profile.changed"].includes(event.type)) refresh(); });
  refresh();
}

export function watchSchedules(listener) {
  listeners.add(listener);
}

export function scheduleSummary(id) {
  const jobs = byChat.get(id) || [];
  const running = jobs.some(job => job.executing);
  const paused = jobs.length > 0 && jobs.every(job => job.paused);
  const next = jobs.filter(job => !job.paused && job.next_run).map(job => job.next_run).sort()[0];
  return { count: jobs.length, status: running ? "running" : paused ? "paused" : "scheduled", next };
}

export async function finishedDeleteMessage(ids,message){
  if(!api) return message;
  try {
    let total=0;
    for(let i=0;i<ids.length;i+=40){
      const query=new URLSearchParams();
      for(const id of ids.slice(i,i+40))query.append("count",id);
      const result=await api("/api/exchange-files?"+query,undefined,"GET");
      if(!Number.isSafeInteger(result.count))throw new Error("count unavailable");
      total+=result.count;
    }
    return total ? message+" "+total+" finished "+(total===1?"file":"files")+" will be deleted." : message;
  } catch { return message+" Finished files will be deleted. Count unavailable."; }
}

export function scheduleDeleteMessage(id, message) {
  const { count } = scheduleSummary(id);
  return count ? `${message} ${count} ${count === 1 ? "schedule will" : "schedules will"} be deleted.` : message;
}

export function scheduleDeleteCount(ids) {
  return ids.reduce((count, id) => count + (byChat.get(id)?.length || 0), 0);
}

function openSchedules(anchor, jobs, { openRun, title = "Schedules" } = {}) {
  if (anchor._scheduleMenu) { anchor._scheduleMenu.close(); return; }
  const menu = node("div", "", "shell-menu chat-schedule-menu");
  menu.hidden = true;
  menu.setAttribute("role", "dialog");
  menu.setAttribute("aria-label", title);
  const status = node("p", "", "chat-schedule-status");
  status.setAttribute("role", "status");
  const start = () => { menu.replaceChildren(node("strong", title)); };
  const action = (label, perform) => {
    const button = node("button", label, "chat-list-menu-action");
    button.type = "button";
    button.dataset.menuReveal = "";
    button.onclick = perform;
    return button;
  };
  const save = async (job, actionName, schedule, check) => {
    try {
      const result = await api("/api/schedules", { action: actionName, id: job.id, schedule, check });
      controller.close();
      update(result);
      anchor.focus({ preventScroll: true });
    } catch (error) { status.textContent = error.message; }
  };
  function edit(job) {
    start();
    const label = node("label", "Local time and recurrence");
    const input = node("input");
    input.value = job.schedule;
    input.placeholder = "daily at 09:00";
    label.append(input);
    const only = checkRow(job);
    status.textContent = "";
    menu.append(node("strong", job.name), label, only.row, action("Preview next run", async () => {
      try {
        const {next_run} = await api("/api/schedules", { action: "preview", schedule: input.value });
        status.textContent = `Next ${local(next_run)}`;
      } catch (error) { status.textContent = error.message; }
    }), action("Save", () => save(job, "update", input.value === job.schedule ? "" : input.value, only.value())), action("Cancel", render), status);
    controller.reposition();
    input.focus({ preventScroll: true });
  }
  // item 3dd: what is read, with no model, before each run
  function checkRow(job) {
    const row = node("div", "", "chat-schedule-check");
    const service = node("select"), read = node("select"), path = node("input");
    service.setAttribute("aria-label", "Only run when: service");
    read.setAttribute("aria-label", "Only run when: what to read");
    path.setAttribute("aria-label", "Only run when: path to read");
    path.placeholder = "agent/pending";
    const names = checks.map(({service: name}) => name);
    if (job.check && !names.includes(job.check.service)) names.push(job.check.service);
    service.append(option("Always", ""), ...names.map(name => option(name, name)));
    service.value = job.check?.service || "";
    const words = node("span", "returns something");
    const show = () => {
      const offered = checks.find(({service: name}) => name === service.value);
      const saved = job.check?.service === service.value ? job.check.operation : "";
      const typed = !offered || Boolean(offered.path);
      read.replaceChildren(...(offered?.operations || []).map(name => option(name, name)));
      if (saved && !typed) read.value = saved;
      path.value = typed ? saved : "";
      read.hidden = !service.value || typed;
      path.hidden = !service.value || !typed;
      words.hidden = !service.value;
      controller.reposition();
    };
    service.addEventListener("change", show);
    row.append(node("span", "Only run when"), service, read, path, words);
    show();
    return { row, value: () => ({ service: service.value, operation: read.hidden ? path.value : read.value }) };
  }
  async function showState(job, operation = "state") {
    try {
      const {state} = await api("/api/schedules", {action: operation, id: job.id});
      if (!menu.isConnected) return;
      start();
      status.textContent = "";
      const content = state.history?.length || Object.keys(state.values || {}).length
        ? JSON.stringify(state, null, 2) : "No saved state";
      const back = action("Back", render);
      menu.append(node("strong", job.name), back, action("Reset state", async () => {
        if (await requestConfirmation(`Clear saved values and history for ${job.name}?`, {anchor, confirmLabel: "Reset state", danger: true})) {
          await showState(job, "reset_state");
        }
      }), node("pre", content, "chat-schedule-state"), status);
      controller.reposition();
      back.focus({preventScroll: true});
    } catch (error) { status.textContent = error.message; }
  }
  function render() {
    start();
    status.textContent = "";
    for (const job of jobs) {
      const group = node("section", "", "chat-schedule-job");
      group.append(node("strong", job.name));
      const next = local(job.next_run);
      const state = !job.owner ? "Needs an owner" : job.executing ? "Running" : job.paused ? "Paused" : job.retry_at ? "Retry pending" : "Scheduled";
      group.append(node("span", [state, !job.paused && next ? `Next ${next}` : ""].filter(Boolean).join(" · ")));
      const last = local(job.last_run);
      group.append(node("span", last ? `Last ${last} · ${Math.round(job.last_duration_ms / 1000) || 0}s · ${(job.last_outcome || "").replaceAll("_", " ")}` : "Never run"));
      if (job.retry_at) group.append(node("span", `Retry ${local(job.retry_at)}`));
      if (job.last_failure) group.append(node("span", job.last_failure));
      if (job.check) {
        group.append(node("span", `Only run when ${job.check.service} · ${job.check.operation} returns something`));
        const recent = node("ul", "", "chat-schedule-recent");
        for (const due of job.recent || []) {
          const line = node("li");
          line.append(node("time", local(due.at)), node("span", [CHECKED[due.outcome], due.reason].filter(Boolean).join(" · "), due.outcome === "check_failed" ? "alarm" : ""));
          recent.append(line);
        }
        if (recent.children.length) group.append(node("span", "Recent"), recent);
      }
      if (job.last_run_id && openRun) group.append(action("Open last run", () => { controller.close(); openRun(job.last_run_id); }));
      if (job.owner) {
        group.append(action("Edit schedule", () => edit(job)), action("Run now", () => save(job, "run")), action(job.paused ? "Resume" : "Pause", () => save(job, job.paused ? "resume" : "pause")));
        group.append(action("Saved state", () => showState(job)));
      } else if (job.attach) group.append(action("Attach to retained chat", () => save(job, "attach")));
      group.append(action("Delete schedule", async () => {
        if (await requestConfirmation(`Delete ${job.name}?`, { anchor, confirmLabel: "Delete schedule", danger: true })) await save(job, "remove");
      }));
      menu.append(group);
    }
    menu.append(status);
    controller.reposition();
  }
  const controller = registerMenu(menu, { anchor, align: "start", escapeFocus: () => anchor, onClose: () => {
    anchor.setAttribute("aria-expanded", "false");
    menu.remove();
    anchor._scheduleMenu = null;
  }});
  anchor._scheduleMenu = controller;
  document.body.append(menu);
  render();
  controller.open();
  anchor.setAttribute("aria-expanded", "true");
  menu.querySelector("button")?.focus({ preventScroll: true });
}

export function patchScheduleRobot(host, id, openRun) {
  const summary = scheduleSummary(id);
  let button = host.querySelector(".chat-schedule-robot");
  if (!summary.count) {
    button?._scheduleMenu?.close();
    button?.remove();
    return;
  }
  if (!button) {
    button = node("button", "", "chat-schedule-robot");
    button.type = "button";
    button.setAttribute("aria-haspopup", "dialog");
    button.setAttribute("aria-expanded", "false");
    button.append(createTimerIcon());
    host.append(button);
    const open = (event) => { event.preventDefault(); event.stopPropagation(); openSchedules(button, byChat.get(id) || [], {openRun}); };
    button.addEventListener("click", open);
    button.addEventListener("contextmenu", open);
    button.addEventListener("keydown", (event) => { if (event.key === "ContextMenu" || event.shiftKey && event.key === "F10") open(event); });
  }
  const label = [`${summary.count} ${summary.count === 1 ? "schedule" : "schedules"}`, summary.status, summary.next ? `next ${local(summary.next)}` : ""].filter(Boolean).join(", ");
  button.title = label;
  button.setAttribute("aria-label", label);
  button.classList.toggle("working", summary.status === "running");
  button.classList.toggle("paused", summary.status === "paused");
}

export function legacySchedulesButton() {
  const button = node("button", "Review schedules", "chats-window-schedules");
  button.type = "button";
  button.hidden = !legacy.length;
  button.refresh = () => { button.hidden = !legacy.length; };
  button.onclick = () => openSchedules(button, legacy, {title: "Schedules without an owner"});
  return button;
}
