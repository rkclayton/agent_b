let store, approvalChoices, subhead;
function useSettingsContext(context) {
  ({ store, approvalChoices, subhead } = context);
}

function run() {
  return subhead("Asking") + approvalChoices(store.config.approval?.mode);
}


export function renderRunPage(context) {
  useSettingsContext(context);
  return run();
}
