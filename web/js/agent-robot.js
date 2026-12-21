const drawing = '<svg viewBox="0 0 20 20" aria-hidden="true"><path class="agent-robot-press" d="M4.5 .75h11"/><path class="agent-robot-line" d="M6.25 18.5h7.5M10 15.75v2.5"/><g class="agent-robot-head"><path class="agent-robot-line" d="M10 4.25V3M1.75 8.25v3.5M18.25 8.25v3.5"/><circle class="agent-robot-lamp" cx="10" cy="1.85" r="1.15"/><rect class="agent-robot-shell" x="3.5" y="4.5" width="13" height="11" rx="2.6"/><clipPath id="agent-robot-lens"><path d="M4.9 7.1h4.5l-.35 2.35a1.3 1.3 0 0 1-1.3 1.1H6.55a1.3 1.3 0 0 1-1.3-1.1zM10.6 7.1h4.5l-.35 2.35a1.3 1.3 0 0 1-1.3 1.1h-1.2a1.3 1.3 0 0 1-1.3-1.1z"/></clipPath><path class="agent-robot-shades agent-robot-lenses" d="M4.9 7.1h4.5l-.35 2.35a1.3 1.3 0 0 1-1.3 1.1H6.55a1.3 1.3 0 0 1-1.3-1.1zM10.6 7.1h4.5l-.35 2.35a1.3 1.3 0 0 1-1.3 1.1h-1.2a1.3 1.3 0 0 1-1.3-1.1z"/><g class="agent-robot-eye-window"><g class="agent-robot-eyes"><rect class="agent-robot-eye" x="6" y="7.5" width="2.6" height="2.6" rx=".7"/><rect class="agent-robot-eye" x="11.4" y="7.5" width="2.6" height="2.6" rx=".7"/></g></g><path class="agent-robot-mouth" d="M7.6 12.6h4.8"/><g class="agent-robot-shades"><path class="agent-robot-shades-bar" d="M4.6 7.15h10.8"/><path class="agent-robot-shades-rim" d="M4.9 7.1h4.5l-.35 2.35a1.3 1.3 0 0 1-1.3 1.1H6.55a1.3 1.3 0 0 1-1.3-1.1zM10.6 7.1h4.5l-.35 2.35a1.3 1.3 0 0 1-1.3 1.1h-1.2a1.3 1.3 0 0 1-1.3-1.1z"/><path class="agent-robot-shades-bridge" d="M9.4 7.55q.6-.45 1.2 0"/><path class="agent-robot-shades-glint" d="M5.8 7.9l.9-.45M11.5 7.9l.9-.45"/></g></g><g class="agent-robot-corporate"><path class="agent-robot-tie" d="M10 13l1.5 1.5-1.5 4-1.5-4z"/><rect class="agent-robot-badge" x="13" y="14" width="4.5" height="4" rx=".6"/><circle class="agent-robot-badge-light" cx="14.3" cy="15.2" r=".5"/></g></svg>';

const idleMark = '<g class="shell-idle-mark"><path fill="currentColor" fill-rule="evenodd" d="M6 4h7l4 2.5v2.7l-1.8 1.3 1.8 1.5v2.5L13.5 17H6zm2.5 2.5v3h4l2-1.2v-.6l-2-1.2zm0 5.5v2.5h4.5l1.5-1v-.5l-1.5-1z"/><path fill="var(--signal)" d="M3.5 15h5v2H3.5z"/></g>';

let lensClips = 0;
export function createAgentRobot(document, { place = "chat" } = {}) {
  const robot = document.createElement("span");
  robot.dataset.robotPlace = place;
  // item 3c7: each robot clips its eyes to its own lenses, so no eye draws outside them
  const lens = `agent-robot-lens-${++lensClips}`;
  robot.innerHTML = drawing.replace('id="agent-robot-lens"', `id="${lens}"`);
  robot.style.setProperty("--agent-robot-lens", `url(#${lens})`);
  if (place === "shell") robot.firstElementChild.insertAdjacentHTML("beforeend", idleMark);
  if (place === "chat" || place === "well") robot.setAttribute("aria-hidden", "true");
  else robot.setAttribute("role", "img");
  updateAgentRobot(robot, { state: "idle" });
  return robot;
}

export function updateAgentRobot(robot, { state = "idle", doing = "", label, skip = false, contained = false } = {}) {
  const place = robot.dataset.robotPlace === "shell" ? "shell" : robot.dataset.robotPlace === "well" ? "well" : "chat";
  const className = `agent-robot ${place === "shell" ? "shell-app-robot" : place === "well" ? "well-robot" : "chat-live-robot"} ${state}${skip ? " permission-skip" : ""}${contained ? " permission-contained" : ""}`;
  if (robot.className !== className) robot.className = className;
  if (doing) { if (robot.dataset.doing !== doing) robot.dataset.doing = doing; }
  else if ("doing" in robot.dataset) delete robot.dataset.doing;
  if (label !== undefined) {
    if (robot.title !== label) robot.title = label;
    if (robot.getAttribute("aria-label") !== label) robot.setAttribute("aria-label", label);
  }
}

// Keep each head mounted while its helper works so the animation keeps its rhythm.
export function syncHelperRobots(container, helpers) {
  const existing = new Map([...container.children].map(robot => [robot.dataset.helper, robot]));
  for (const [index, helper] of helpers.entries()) {
    const key = helper.id || helper.ref || String(index);
    let robot = existing.get(key);
    if (!robot) {
      robot = createAgentRobot(container.ownerDocument, { place: "helper" });
      robot.dataset.helper = key;
      container.append(robot);
    }
    existing.delete(key);
    const task = (helper.task || helper.ref || "Helper").trim();
    const short = task.split(/\s+/).slice(0, 7).join(" ").slice(0, 80);
    updateAgentRobot(robot, {state:"running",label:short + (short.length < task.length ? "…" : "")});
  }
  for (const robot of existing.values()) robot.remove();
  container.hidden = !helpers.length;
}
