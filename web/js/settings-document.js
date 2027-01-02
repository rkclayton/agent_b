import { api, store, reduce } from "./bus.js";
import { requestConfirmation } from "./card.js";
import { settingsState } from "./settings-state.js";
import { errors, pendingActions, render } from "./settings.js";
import { confirmSettingsDeparture, stageAction } from "./settings-save.js";

const key = "skill-document";
function request(view, action, extra = {}) {
  return api("/api/skills/editor", { action, name: view.name, agent_id: view.owner, revision: view.current?.Revision, ...extra });
}
export function cancelDocument() {
  const view = settingsState.document;
  if (!view) return;
  view.editing = false;
  view.draft.clear();
  view.error = "";
  pendingActions.delete(key);
  errors.delete(key);
  settingsState.settingsSaveMessage = "";
  settingsState.settingsSaveAlarm = false;
}
function accept(view, doc) {
  if (settingsState.document !== view) return;
  cancelDocument();
  Object.assign(view, { current: doc, doc, version: "", file: "" });
  settingsState.agentDataKey = "";
}
export function editDocument(box) {
  const view = settingsState.document;
  if (!view?.editing) return;
  const field = box.dataset.skillText;
  view.draft.set(field, box.value);
  stageAction(key, false, true, async () => {
    const files = Object.fromEntries(view.draft);
    const description = files[""];
    delete files[""];
    try { accept(view, await request(view, "save", { files, description })); }
    catch (error) { view.error = error.message; throw error; }
  });
}

export async function documentAction(action, button, id) {
  let view = settingsState.document;
  try {
    if (action === "document-open") {
      view = settingsState.document = { name: id, owner: button.dataset.agentId || "", draft: new Map() };
      render();
      view.current = view.doc = await request(view, "open");
    } else if (!view) return;
    else if (action === "document-back") {
      if (view.version) Object.assign(view, { doc: view.current, version: "", file: "", error: "" });
      else {
        if (view.editing && view.draft.size && !await confirmSettingsDeparture()) return;
        cancelDocument();
        settingsState.document = null;
      }
    } else if (action === "document-edit") view.editing = true;
    else if (action === "document-cancel") cancelDocument();
    else if (action === "document-file") view.file = view.file === id ? "" : id;
    else if (action === "document-folder") await request(view, "folder");
    else if (action === "document-version") {
      const doc = await request(view, "version", { version: id });
      Object.assign(view, { doc, version: id, file: "", error: "" });
    } else if (action === "document-reset" || action === "document-restore") {
      const reset = action === "document-reset";
      if (reset && !await requestConfirmation("Go back to the included one?", { detail: `Remove your copy of ${view.name}?`, confirmLabel: "Remove my copy" })) return;
      if (settingsState.document !== view || store.replay) return;
      accept(view, await request(view, reset ? "reset" : "restore", { version: view.version }));
      reduce({ type: "snapshot", data: await api("/api/state", undefined, "GET") });
    }
  } catch (error) { view.error = error.message; }
  render();
}
