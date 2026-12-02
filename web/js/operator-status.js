const assets = {
  off: {
    src: "/static/assets/operator-off-24.png",
    srcset: "/static/assets/operator-off-48.png 2x",
  },
  on: {
    src: "/static/assets/operator-on-24.png",
    srcset: "/static/assets/operator-on-48.png 2x",
  },
};

export function operatorStatusView(identity) {
  const active = !!identity?.operator_context;
  return {
    active,
    label: active ? "Run as you active" : "Run as you off",
    ...assets[active ? "on" : "off"],
  };
}

export function operatorExpiryText(identity) {
  const expiry = new Date(identity?.operator_context_expires_at || "");
  if (!identity?.operator_context || !Number.isFinite(expiry.getTime())) return "";
  return `Turns off at ${expiry.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}, or when Agent_b restarts`;
}

export function renderOperatorStatus(button, identity) {
  const view = operatorStatusView(identity);
  const image = button.querySelector("img");
  button.setAttribute("aria-label", view.label);
  button.setAttribute("aria-pressed", String(view.active));
  button.title = view.label;
  button.dataset.active = String(view.active);
  image.src = view.src;
  image.srcset = view.srcset;
}

export function isOperatorStateEvent(event) {
  return event.type === "snapshot" || event.type === "shell.identity" || event.type === "operator.context";
}

export function createOperatorStatusController(button, options) {
  let pending = false;
  let pendingTarget = false;

  function render() {
    const identity = options.identity();
    renderOperatorStatus(button, identity);
    const interactive = options.interactive ? options.interactive() : true;
    button.disabled = pending || !interactive;
    button.dataset.pending = String(pending);
    button.setAttribute("aria-busy", String(pending));
    if (pending) {
      const label = pendingTarget ? "Turning on Run as you" : "Turning off Run as you";
      button.setAttribute("aria-label", label);
      button.title = label;
    }
  }

  async function toggle() {
    if (pending || (options.interactive && !options.interactive())) return;
    const enable = !options.identity()?.operator_context;
    pending = true;
    pendingTarget = enable;
    render();
    try {
      await options.setOperatorContext(enable);
    } catch (error) {
      options.reportError(error instanceof Error ? error.message : String(error));
    } finally {
      pending = false;
      render();
    }
  }

  button.addEventListener("click", toggle);
  render();
  return { render, toggle };
}
