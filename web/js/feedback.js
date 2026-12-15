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

export function visibleFeedbackText(node) {
  if (!node?.isConnected || node.hidden) return "";
  const copy = node.cloneNode(true);
  for (const part of copy.querySelectorAll("[hidden],[aria-hidden=true],a,button,details,figure,img,svg,pre,code,.file-chip,.chat-citation-marker")) part.remove();
  for (const paragraph of copy.querySelectorAll("p,li,h1,h2,h3,h4,blockquote")) paragraph.append("\n");
  return copy.textContent.trim();
}

export function openChatFeedback(sessionID, label, trigger) {
  const candidate = store.selection.session_id === sessionID
    ? document.querySelector("#chat-log .chat-response:nth-last-child(1 of .chat-response:has(.chat-finished-answer)) .chat-finished-answer .chat-response-answer") : null;
  let excerpt;
  if (candidate?.checkVisibility()) {
    const answer = candidate.getBoundingClientRect();
    const log = candidate.closest("#chat-log").getBoundingClientRect();
    if (answer.bottom > log.top && answer.top < log.bottom) excerpt = () => visibleFeedbackText(candidate);
  }
  openFeedback({ target: { session_id: sessionID }, label, excerpt }, trigger);
}

function canRetry(error) {
  return !error.status || [404, 429, 503].includes(error.status) && error.message !== "target_unavailable";
}

// item 38d: one small panel — the thumb he clicked already chosen, two optional boxes, the answer
// only when he ticks it, and one Send that sends the rating and any text together
export function openFeedback({ target, label, excerpt }, trigger, initial = "") {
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
  title.append(element("span", "Feedback"), close);
  let rating = initial, busy = false, ratingSent = false, ratingAttempt, contentAttempt;
  const thumbRow = element("div", "", "feedback-thumbs");
  thumbRow.setAttribute("role", "group");
  thumbRow.setAttribute("aria-label", "Rating");
  const thumbButtons = thumbs.map(([value, text, path]) => {
    const node = element("button", "", "feedback-thumb");
    node.type = "button";
    node.innerHTML = `<svg viewBox="0 0 14 14" aria-hidden="true"><path d="${path}"/></svg>`;
    node.append(text);
    node.onclick = () => { rating = value; draw(); };
    thumbRow.append(node);
    return [value, node];
  });
  const box = (text) => {
    const field = element("label", text, "feedback-field");
    const area = element("textarea");
    area.rows = 2;
    area.maxLength = 1000;
    area.placeholder = "optional";
    area.oninput = draw;
    field.append(area);
    return [field, area];
  };
  const [workedField, worked] = box("What worked?");
  const [didntField, didnt] = box("What didn't?");
  const include = document.createElement("input");
  include.type = "checkbox";
  include.onchange = draw;
  const includeField = element("label", "", "feedback-include");
  includeField.append(include, "Include this answer");
  const hint = element("small", "Sends the text of the answer you're rating along with your feedback.", "feedback-hint");
  includeField.hidden = hint.hidden = !excerpt;
  const status = element("output", "", "feedback-status");
  status.setAttribute("aria-live", "polite");
  const send = element("button", "Send", "feedback-send");
  send.type = "button";
  send.onclick = submit;
  const foot = element("div", "", "feedback-foot");
  foot.append(send);

  const comment = () => [["What worked", worked.value.trim()], ["What didn't", didnt.value.trim()]]
    .filter(([, text]) => text).map(([name, text]) => `${name}: ${text}`).join("\n\n");

  function draw() {
    for (const [value, node] of thumbButtons) {
      node.setAttribute("aria-pressed", String(value === rating));
      node.disabled = busy || ratingSent;
    }
    worked.disabled = didnt.disabled = include.disabled = busy;
    send.disabled = busy || !rating && !comment() && !include.checked;
    send.textContent = busy ? "Sending…" : "Send";
  }

  // the preview is the server's own secret check and redaction; it runs inside Send, and what it
  // returns is what is sent, under one request token until it is accepted or the text changes
  async function submit() {
    const text = comment(), answer = include.checked && excerpt ? excerpt() : "";
    if (busy || !rating && !text && !answer) return;
    busy = true;
    status.textContent = "";
    draw();
    try {
      let content;
      if (text || answer) {
        const draft = { comment: text, ...(answer && { excerpt: answer, excerpt_opt_in: true }) };
        const key = JSON.stringify(draft);
        if (contentAttempt?.key !== key || Date.now() - contentAttempt.started >= retryWindow) {
          const preview = await api("/api/feedback/preview", { target, body: draft }, "POST", { signal: signal.signal });
          contentAttempt = { key, started: Date.now(), body: { version: 1, request_token: requestToken(), consent: true, preview_confirmed: true,
            comment: preview.comment, ...(answer && { excerpt: preview.excerpt, excerpt_opt_in: true }) } };
        }
        content = contentAttempt.body;
      }
      if (rating && !ratingSent) {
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

  dialog.append(title, thumbRow, workedField, didntField, includeField, hint, status, foot);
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
  (rating ? worked : thumbButtons[0][1]).focus({ preventScroll: true });
}
