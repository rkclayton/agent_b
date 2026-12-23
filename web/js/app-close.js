// Item 36r: closing the app, or updating it, while a run is in session asks first. The question
// is in the page, never a Windows dialog: "Keep working" is the default and what Escape does.
import { api } from "./bus.js";
import { requestConfirmation } from "./card.js";
import { closeQuestion } from "./app-close-words.js";

function promptAnchor() {
  const close = document.querySelector(".shell-window-control.close");
  if (close && close.getBoundingClientRect().width > 0) return close;
  return document.querySelector(".app-shell") || document.body;
}

let asking = false;
export async function askAppClose(asked) {
  if (asking || !asked?.runs?.length) return false;
  asking = true;
  try {
    const { question, message, confirmLabel } = closeQuestion(asked);
    const end = await requestConfirmation(question, { detail: message, anchor: promptAnchor(), className: "app-close-prompt", cancelLabel: "Keep working", confirmLabel, danger: true });
    if (!end) return false;
    if (asked.source === "update") await api("/api/update", { action: "install", end_runs: true });
    else await api("/api/app-close", { action: "end" });
    return true;
  } finally {
    asking = false;
  }
}

if (typeof window !== "undefined") window.addEventListener("agentb-app-close-asked", (event) => { void askAppClose(event.detail).catch(() => {}); });
