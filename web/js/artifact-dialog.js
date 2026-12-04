export function openArtifactDialog(document, trigger, title) {
  const dialog = document.createElement("dialog");
  dialog.className = "chat-artifact-dialog";
  dialog.setAttribute("aria-label", title);
  const header = document.createElement("header");
  const caption = document.createElement("strong");
  caption.textContent = title;
  const actions = document.createElement("div");
  actions.className = "artifact-dialog-actions";
  const close = document.createElement("button");
  close.type = "button";
  close.textContent = "Close";
  close.onclick = () => dialog.close();
  header.append(caption, actions, close);
  const body = document.createElement("div");
  body.className = "artifact-dialog-body";
  const controller = new AbortController();
  dialog.addEventListener("close", () => {
    controller.abort();
    dialog.remove();
    trigger.focus({ preventScroll: true });
  }, { once: true });
  dialog.append(header, body);
  document.body.append(dialog);
  dialog.showModal();
  return { dialog, actions, body, signal: controller.signal };
}
