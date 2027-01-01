// item 3bh: settings.js and chat.js are shells over modules. A check that reads what one
// of them says reads the shell and its modules as one text, so a pure move keeps it passing;
// a variable more than one module writes lives on one shared object and is read by its own name.
import { readFileSync } from "node:fs";

const web = new URL("../web/js/", import.meta.url);
const shared = /\b(?:settingsState|chatState)\./g;
export const splitParts = {
  "settings.js": ["settings.js", "settings-state.js", "settings-images.js", "settings-save.js", "settings-navigation.js", "settings-fields.js", "settings-new-model.js", "settings-actions.js", "settings-refresh.js", "settings-change.js"],
  "chat.js": ["chat.js", "chat-state.js", "chat-transcript.js", "chat-response.js", "stop-reason.js", "chat-work.js", "chat-notices.js", "chat-composer.js"],
};
export function splitSource(name) {
  return (splitParts[name] || [name]).map((part) => readFileSync(new URL(part, web), "utf8")).join("\n").replace(shared, "");
}
