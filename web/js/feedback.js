import { api, store, subscribe } from "./bus.js";

const retryWindow = 24 * 60 * 60 * 1000;
const thumbs = [
  ["positive", "Good", "M4 6.5v6H2v-6zM4 6.5 6.5 1.5c1 0 1.6.7 1.4 1.7L7.5 5.5h4c.8 0 1.3.7 1.1 1.4l-1.2 4.6c-.2.6-.7 1-1.3 1H4"],
  ["negative", "Bad", "M4 7.5v-6H2v6zM4 7.5l2.5 5c1 0 1.6-.7 1.4-1.7L7.5 8.5h4c.8 0 1.3-.7 1.1-1.4L11.4 2.5c-.2-.6-.7-1-1.3-1H4"],
];
const refusals = {
  endpoint_unavailable: "Feedback is unavailable at the server. Send again later.",
  rate_limited: "Too many sent. Wait a moment, then send again.",
  unavailable: "Could not reach the feedback service. Send again.",
  too_large: "This is too long. Shorten it, then send again.",
  secret_detected: "Take out passwords or keys, then send again.",
  target_unavailable: "This chat or answer is gone. Reopen it to give feedback.",
  token_conflict: "The server has a different submission for this retry.",
};
let activeDialog;

function element(tag, text = "", className = "") {
  const node = document.createElement(tag);
  node.textContent = text;
  if (className) node.className = className;
  return node;
}

function requestToken() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), value => value.toString(16).padStart(2, "0")).join("");
}

export function openChatFeedback(sessionID, label, trigger) {
  openFeedback({ target: { session_id: sessionID }, label }, trigger);
}

function canRetry(error) {
  return !error.status || [404, 429, 503].includes(error.status) && error.message !== "target_unavailable";
}

export function openFeedback({ target, label }, trigger, initial = "") {
  activeDialog?.close();
  const scope = target.entry_key ? "response" : "chat";
  const selection = store.selection.session_id;
  const signal = new AbortController();
  const dialog = element("dialog", "", "confirm-popover confirm-dialog feedback-dialog");
  dialog.setAttribute("aria-label", label ? `Feedback · ${label}` : "Feedback");
  const close = element("button", "✕", "feedback-close");
  close.type = "button";
  close.setAttribute("aria-label", "Close");
  close.onclick = () => dialog.close();
  const title = element("div", "", "feedback-title");
  const rating = initial;
  let busy = false, ratingSent = false, ratingAttempt, contentAttempt;
  const question = rating === "negative" ? "What can we improve?" : "What would you like to tell us?";
  if (rating) {
    const mark = element("span", "", "feedback-thumb " + rating);
    mark.innerHTML = '<svg viewBox="0 0 14 14" aria-hidden="true"><path d="' + thumbs.find(([value])=>value===rating)[2] + '"/></svg>';
    title.append(mark);
  }
  title.append(element("span", question), close);
  const area = element("textarea", "", "feedback-field");
  area.setAttribute("aria-label", question);
  area.rows = 7;
  area.maxLength = 1000;
  area.placeholder = "Anything to add? (optional)";
  area.oninput = draw;
  const include = document.createElement("input");
  include.type = "checkbox";
  include.onchange = draw;
  const includeField = element("label", "", "feedback-include");
  const words = element("span", "Send additional diagnostics ");
  words.append(element("em", "(may contain chat data)"));
  includeField.append(include, words);
  const consent = element("div", "", "feedback-consent");
  consent.hidden = !rating;
  consent.append(includeField, element("small", "We never share this outside of troubleshooting purposes.", "feedback-hint"));
  const status = element("output", "", "feedback-status");
  status.setAttribute("aria-live", "polite");
  const send = element("button", "Send", "feedback-send");
  send.type = "button";
  send.onclick = submit;
  const foot = element("div", "", "feedback-foot");
  foot.append(consent, send);
  const comment = () => area.value.trim();

  function draw() {
    area.disabled = include.disabled = busy;
    send.disabled = busy || !rating && !comment() && !include.checked;
    send.textContent = busy ? "Sending…" : "Send";
  }

  // the preview is the server's own secret check and redaction; it runs inside Send, and what it
  // returns is what is sent, under one request token until it is accepted or the text changes
  async function submit() {
    const text = comment(), diagnostics = include.checked && rating;
    if (busy || !rating && !text && !diagnostics) return;
    busy = true;
    status.textContent = "";
    draw();
    try {
      let content;
      if (text || diagnostics) {
        const draft = { comment: text, ...(diagnostics && { diagnostics_opt_in: true, rating }) };
        const key = JSON.stringify(draft);
        if (contentAttempt?.key !== key || Date.now() - contentAttempt.started >= retryWindow) {
          const preview = await api("/api/feedback/preview", { target, body: draft }, "POST", { signal: signal.signal });
          contentAttempt = { key, started: Date.now(), body: { version: 1, request_token: requestToken(), consent: true, preview_confirmed: true,
            comment: preview.comment, ...(diagnostics && { diagnostics_opt_in: true, rating }) } };
        }
        content = contentAttempt.body;
      }
      if (rating && !diagnostics && !ratingSent) {
        if (ratingAttempt?.rating !== rating || Date.now() - ratingAttempt.started >= retryWindow) {
          ratingAttempt = { rating, started: Date.now(), body: { version: 1, request_token: requestToken(), consent: true, scope, rating } };
        }
        await api("/api/feedback/rating", { target, body: ratingAttempt.body }, "POST", { signal: signal.signal });
        ratingSent = true;
      }
      if (content) await api("/api/feedback/content", { target, body: content }, "POST", { signal: signal.signal });
      const row = trigger?.closest?.(".chat-response-actions");
      if (rating && row) for (const node of row.querySelectorAll(".chat-response-action.positive, .chat-response-action.negative")) node.setAttribute("aria-pressed", String(node.classList.contains(rating)));
      dialog.close();
    } catch (error) {
      if (!signal.signal.aborted) status.textContent = refusals[error.message] || (error.status ? "The service refused this. Change it, then send again." : "Could not send. Send again.");
      if (!canRetry(error)) ratingAttempt = contentAttempt = null;
    } finally {
      busy = false;
      if (dialog.open) draw();
    }
  }

  dialog.append(title, area, status, foot);
  const unsubscribe = subscribe(state => { if (state.selection.session_id !== selection && dialog.open) dialog.close(); });
  dialog.addEventListener("close", () => {
    signal.abort();
    unsubscribe();
    if (activeDialog === dialog) activeDialog = null;
    dialog.remove();
    trigger?.focus({ preventScroll: true });
  }, { once: true });
  activeDialog = dialog;
  document.body.append(dialog);
  draw();
  dialog.showModal();
  area.focus({ preventScroll: true });
}
