import { openCard } from "./card.js";

export function openArtifactDialog(document, trigger, title) {
  const body = document.createElement("div"), actions = document.createElement("div"), controller = new AbortController();
  body.className = "artifact-dialog-body";
  actions.className = "artifact-dialog-actions";
  const dialog = openCard(document, { who: "File", say: title, trigger, className: "card-widest", content: [body], actions: [actions], onClose: () => controller.abort() });
  return { dialog, actions, body, signal: controller.signal };
}
