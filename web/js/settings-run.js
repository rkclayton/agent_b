let store, approvalChoices, subhead, number;
function useSettingsContext(context) {
  ({ store, approvalChoices, subhead, number } = context);
}

function run() {
  const limits = [
    ["timeout_s", "Command time limit", 120],
    ["max_timeout_s", "Longest a command may ask for", 1200],
  ].map(([key, label, fallback]) => {
    const seconds = store.config.shell?.[key] ?? fallback;
    const minutes = Number((seconds / 60).toFixed(2));
    return number(`shell.${key}`, label, minutes, "any", false, "minutes", false, `minutes:${fallback}`);
  }).join("");
  return subhead("Asking") + approvalChoices(store.config.approval?.mode)
    + subhead("Command limits") + limits
    + '<p class="settings-note">A command that passes its limit is stopped and the chat says so.</p>';
}


export function renderRunPage(context) {
  useSettingsContext(context);
  return run();
}
