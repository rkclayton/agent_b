import { api } from "./bus.js";
import { actionTable } from "./settings-action-table.js";

export const effectivePromptActions = actionTable(["effective-prompt"]);

const make = (tag, value, className) => {
  const node = document.createElement(tag);
  if (value != null) node.textContent = String(value);
  if (className) node.className = className;
  return node;
};

export function renderEffectivePromptEntry() {
  return '<button type="button" class="btn" data-action="effective-prompt">View effective prompt</button>';
}

export function openEffectivePrompt(trigger, sessionID) {
  const dialog = make("dialog", null, "effective-prompt-dialog");
  dialog.setAttribute("aria-label", "Effective prompt");
  const heading = make("header");
  const title = make("strong", "Effective prompt");
  const close = make("button", "×");
  close.type = "button";
  close.setAttribute("aria-label", "Back to Advanced");
  heading.append(title, close);
  const controls = make("div", null, "effective-prompt-controls");
  const agentLabel = make("label", "Agent");
  const agent = make("select");
  agent.setAttribute("aria-label", "Inspect agent");
  const current = make("option", sessionID ? "Selected chat’s agent" : "Default agent");
  current.value = "";
  agent.append(current);
  agentLabel.append(agent);
  const last = make("label", "Last assembled");
  const lastToggle = make("input");
  lastToggle.type = "checkbox";
  last.prepend(lastToggle);
  controls.append(agentLabel, last);
  const state = make("p", "Loading…");
  state.setAttribute("role", "status");
  const body = make("div", null, "effective-prompt-body");
  dialog.append(heading, controls, state, body);
  document.body.append(dialog);
  let request = 0;
  close.onclick = () => dialog.close();
  dialog.addEventListener("keydown", event => {
    if (event.key !== "Escape") return;
    event.preventDefault();
    event.stopPropagation();
    dialog.close();
  });
  dialog.addEventListener("close", () => {
    request++;
    dialog.remove();
    const back = trigger.isConnected ? trigger : document.querySelector('[data-action="effective-prompt"]');
    back?.focus({ preventScroll: true });
  });
  const load = async () => {
    const serial = ++request;
    lastToggle.disabled = Boolean(agent.value) || !sessionID;
    const query = new URLSearchParams({
      session: sessionID || "", agent: agent.value, view: lastToggle.checked && !lastToggle.disabled ? "last" : "preview",
    });
    state.textContent = "Loading…";
    body.replaceChildren();
    try {
      const data = await api("/api/prompt-inspection?" + query, undefined, "GET");
      if (serial !== request || !dialog.open) return;
      if (agent.options.length === 1) {
        for (const profile of data.agents || []) {
          const option = make("option", profile.name);
          option.value = profile.id;
          agent.append(option);
        }
      }
      const view = data.prompt;
      state.textContent = view.kind === "preview" ? "Regenerated preview" : "Last assembled request";
      const summary = make("dl", null, "effective-prompt-facts");
      const fact = (name, value) => {
        if (value) summary.append(make("dt", name), make("dd", value));
      };
      fact("Agent", view.agent);
      fact("Model", view.model);
      fact("Provider", view.provider);
      fact("Scope", view.scope);
      fact("Role", view.role);
      fact("Tool identity", view.identity);
      fact("Approval mode", view.approval);
      if (view.kind === "last_assembled") fact("Assembled", new Date(view.assembled).toLocaleString());
      fact("Estimated tokens", view.estimated_tokens?.toLocaleString());
      if (view.measured_tokens > 0) fact("Measured tokens", view.measured_tokens.toLocaleString());
      body.append(summary);
      const instructions = make("details");
      instructions.open = true;
      instructions.append(make("summary", "Rendered instructions"));
      instructions.append(make("pre", view.instructions));
      const sections = make("dl", null, "effective-prompt-facts");
      for (const section of view.sections || []) {
        sections.append(make("dt", section.name), make("dd", section.source + " · ~" + section.estimated_tokens + " tokens"));
      }
      instructions.append(sections);
      body.append(instructions);
      const skills = make("details");
      skills.append(make("summary", "Skill index · " + view.skills_state));
      if (view.skills) skills.append(make("pre", view.skills));
      body.append(skills);
      const tools = make("section");
      tools.append(make("h3", "Offered tools"));
      for (const tool of view.tools || []) {
        const detail = make("details");
        detail.append(make("summary", tool.name + " · ~" + tool.estimated_tokens + " tokens"),
          make("p", tool.description), make("pre", tool.schema));
        tools.append(detail);
      }
      body.append(tools);
    } catch (error) {
      if (serial === request && dialog.open) state.textContent = error.message;
    }
  };
  agent.onchange = () => {
    lastToggle.checked = false;
    void load();
  };
  lastToggle.onchange = () => void load();
  dialog.showModal();
  close.focus();
  void load();
}
