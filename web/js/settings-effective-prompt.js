import { api } from "./bus.js";
import { openCard } from "./card.js";
import { actionTable } from "./settings-action-table.js";

export const effectivePromptActions = actionTable(["effective-prompt"]);

const make = (tag, value, className) => {
  const node = document.createElement(tag);
  if (value != null) node.textContent = String(value);
  if (className) node.className = className;
  return node;
};

export function renderEffectivePromptEntry() {
  return '<button type="button" class="btn" data-action="effective-prompt">View opening prompt</button>';
}

export function openEffectivePrompt(trigger) {
  const state = make("p", "Loading…");
  state.setAttribute("role", "status");
  const body = make("div", null, "effective-prompt-body");
  let request = 0;
  const dialog = openCard(document, { who: "Prompt view", say: "Opening prompt", className: "card-wide", content: [state, body],
    trigger: null, onClose: () => {
      request++;
      (trigger.isConnected ? trigger : document.querySelector('[data-action="effective-prompt"]'))?.focus({ preventScroll: true });
    } });
  const load = async () => {
    const serial = ++request;
    try {
      const {prompt: view} = await api("/api/prompt-inspection?view=opening", undefined, "GET");
      if (serial !== request || !dialog.open) return;
      state.textContent = "~" + view.estimated_tokens.toLocaleString() + " tokens";
      const instructions = make("section");
      instructions.append(make("pre", view.instructions));
      const sections = make("dl", null, "effective-prompt-facts");
      for (const section of view.sections || []) {
        sections.append(make("dt", section.name), make("dd", section.source + " · ~" + section.estimated_tokens + " tokens"));
      }
      instructions.append(sections);
      body.append(instructions);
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
  void load();
}
