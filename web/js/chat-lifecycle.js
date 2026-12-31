const activeStates = new Set(["running", "queued", "paused", "stopping"]);

export function openSessions(sessions = {}) {
  return Object.values(sessions).filter((session) => !session.closed);
}

function firstUserLine(session) {
  const text = (session?.chat || []).find((entry) => entry.type === "user")?.text || "New chat";
  return text.split(/\r?\n/, 1)[0].trim() || "New chat";
}

export function sessionTitle(session) {
  if (!session) return "";
  return session.agent_name || session.agent_id || "agent";
}

export function agentAuthor() { return "agent_b"; }

// a chat shows its NAME. Before the operator has said
// anything there is nothing to name it after, so it reads "new chat" - never
// the role, which the robot glyph and its hover already carry.
export function chatName(session, fallback) {
  for (const value of [session?.label, fallback]) {
    const label = String(value ?? "").trim();
    if (label && label.toLowerCase() !== "null") return label;
  }
  return firstUserLine(session);
}

export function chatRowText(session) {
  return chatName(session);
}

export function chatWaitKind(session) {
  if (!session || session.closed) return "";
  const pending = session.pending_approval;
  if (!pending) return session.run?.status === "paused" ? "question" : "";
  const kind = pending.event?.data?.kind;
  if (["question", "photo", "network", "cycle"].includes(kind)) return "question";
  return "permission";
}

export function appRobotActivity(session) {
  return {
    waiting: Number(!!session && !session.closed && (!!session.pending_approval || session.run?.status === "paused")),
    running: Number(!!session && !session.closed && session.run?.status !== "paused" && activeStates.has(session.run?.status)),
  };
}

export function appRobotStatus(sessions = {}, selectedID = "", totals) {
  const { waiting, running } = totals || Object.values(sessions).reduce((counts, session) => {
    const activity = appRobotActivity(session);
    counts.waiting += activity.waiting;
    counts.running += activity.running;
    return counts;
  }, { waiting: 0, running: 0 });
  const offline = !!sessions[selectedID]?.model_unreachable;
  const detail = [waiting && `${waiting} waiting for you`, running && `${running} running`, offline && "model unreachable"].filter(Boolean);
  return { state: waiting ? "waiting" : running ? "running" : offline ? "offline" : "idle", label: detail.join(" · ") || "idle" };
}

export function isRunning(session) {
  return activeStates.has(session?.run?.status);
}

export function isUnstartedChat(session) {
  if (!session || session.closed || session.read_only_history || session.run?.last_run_id || session.pending_approval || session.queued_messages || isRunning(session)) return false;
  const chat = session.chat || [];
  return !session.history_start && Number(session.history_total || chat.length) === chat.length &&
    !session.messages?.some(message => message.role === "user") &&
    chat.every(entry => entry?.type === "notice" && entry.event?.type === "project.instructions_loaded");
}
