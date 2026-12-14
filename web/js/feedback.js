import { api, store, subscribe } from "./bus.js";

const reasons = [
  ["incorrect", "Incorrect"], ["missed_instructions", "Missed instructions"],
  ["slow", "Slow"], ["tool_or_connection", "Tool or connection"],
  ["presentation", "Presentation"], ["other", "Other"],
];
const ratingLabels = { positive: "Thumbs up", negative: "Thumbs down" };
const retryWindow = 24 * 60 * 60 * 1000;
let activeDialog;

function element(tag, text = "", className = "") {
  const node = document.createElement(tag);
  node.textContent = text;
  if (className) node.className = className;
  return node;
}

function button(text, action) {
  const node = element("button", text);
  node.type = "button";
  node.onclick = action;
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

function fail(status, error) {
  const message = {
    endpoint_unavailable: "Feedback is unavailable at the server. You can retry here.",
    rate_limited: "Too many submissions. Wait a moment and retry.",
    unavailable: "Could not reach the feedback service. You can retry here.",
    too_large: "This is too long. Shorten the text and review it again.",
    secret_detected: "Remove private keys, passwords or tokens and review again.",
    excerpt_required: "Add a visible excerpt or clear sharing.",
    preview_required: "Review the exact text before sending.",
    target_unavailable: "This chat or response is unavailable. Reopen it to give feedback.",
    token_conflict: "The server has a different submission for this retry.",
  }[error.message];
  status.textContent = message || (error.status ? "The service refused this submission." : "Could not send. You can retry here.");
}

function canRetry(error) {
  return !error.status || [404, 429, 503].includes(error.status) && error.message !== "target_unavailable";
}

export function openFeedback({ target, label, excerpt }, trigger, initial = "") {
  activeDialog?.close();
  const scope = target.entry_key ? "response" : "chat";
  const selection = store.selection.session_id;
  const signal = new AbortController();
  const dialog = element("dialog", "", "confirm-popover confirm-dialog feedback-dialog");
  const title = scope === "response" ? "Response feedback" : "Chat feedback";
  dialog.setAttribute("aria-label", title);
  const heading = element("h2", title, "confirm-title");
  const selectedChat = element("p", label || "", "feedback-target");
  selectedChat.hidden = !label;
  const ratingGroup = element("div", "", "feedback-choices");
  ratingGroup.setAttribute("role", "group");
  ratingGroup.setAttribute("aria-label", "Rating");
  const reasonGroup = element("div", "", "feedback-choices");
  reasonGroup.setAttribute("role", "group");
  reasonGroup.setAttribute("aria-label", "Reason (optional)");
  const optionalReason = element("details", "", "feedback-reason");
  optionalReason.append(element("summary", "Reason (optional)"), reasonGroup);
  const previewRating = element("p", "", "feedback-rating-summary");
  const ratingStatus = element("output", "", "feedback-status");
  ratingStatus.setAttribute("aria-live", "polite");
  const ratingActions = element("div", "", "confirm-actions");
  let rating = initial, reason = "", ratingAttempt, ratingSent = false, ratingBusy = false;
  const ratings = Object.entries(ratingLabels).map(([value, text]) => [value, button(text, () => { rating = value; drawRating(); })]);
  const chips = reasons.map(([value, text]) => [value, button(text, () => { reason = reason === value ? "" : value; drawRating(); })]);
  ratingGroup.append(...ratings.map(([, control]) => control));
  reasonGroup.append(...chips.map(([, control]) => control));
  const cancel = button("Cancel", () => dialog.close());
  const sendRating = button("Send rating", sendScore);
  ratingActions.append(cancel, sendRating);

  function drawRating() {
    for (const [value, control] of [...ratings, ...chips]) {
      control.setAttribute("aria-pressed", String(value === rating || value === reason));
      control.disabled = ratingBusy || !!ratingAttempt || ratingSent;
    }
    const summary = [ratingLabels[rating], reasons.find(([value]) => value === reason)?.[1]].filter(Boolean).join(" · ");
    previewRating.textContent = summary ? `Shared rating: ${scope === "response" ? "response" : "chat"} · ${summary}` : "";
    sendRating.disabled = !rating || ratingBusy || ratingSent;
    sendRating.textContent = ratingBusy ? "Sending…" : ratingAttempt ? "Retry rating" : "Send rating";
  }

  async function sendScore() {
    if (ratingBusy || ratingSent || !rating) return;
    if (ratingAttempt && Date.now() - ratingAttempt.started >= retryWindow) {
      ratingAttempt = null;
      ratingStatus.textContent = "The retry window ended. Select Send rating again to submit a new rating.";
      drawRating();
      return;
    }
    ratingAttempt ||= { started: Date.now(), body: { version: 1, request_token: requestToken(), consent: true, scope, rating, ...(reason && { reason }) } };
    ratingBusy = true;
    ratingStatus.textContent = "";
    drawRating();
    try {
      await api("/api/feedback/rating", { target, body: ratingAttempt.body }, "POST", { signal: signal.signal });
      ratingSent = true;
      ratingAttempt = null;
      ratingStatus.textContent = "Rating accepted.";
    } catch (error) {
      if (!signal.signal.aborted) fail(ratingStatus, error);
      if (!canRetry(error)) ratingAttempt = null;
    } finally {
      ratingBusy = false;
      drawRating();
    }
  }

  const written = element("details", "", "feedback-written");
  const comment = element("textarea");
  comment.rows = 3;
  comment.maxLength = 2048;
  comment.setAttribute("aria-label", "Written explanation");
  const share = document.createElement("input");
  share.type = "checkbox";
  const optIn = element("label", "", "feedback-opt-in");
  optIn.append(share, document.createTextNode("Share a visible chat excerpt"));
  const excerptFields = element("div", "", "feedback-excerpt");
  const sharedText = element("textarea");
  sharedText.rows = 3;
  sharedText.maxLength = 8192;
  sharedText.setAttribute("aria-label", "Shared chat excerpt");
  if (excerpt) excerptFields.append(button("Add visible answer", () => {
    sharedText.value = excerpt();
    changedContent();
  }));
  excerptFields.append(sharedText);
  const contentStatus = element("output", "", "feedback-status");
  contentStatus.setAttribute("aria-live", "polite");
  const receipt = element("p", "", "feedback-receipt");
  receipt.hidden = true;
  const contentActions = element("div", "", "confirm-actions");
  const review = button("Review written feedback", reviewContent);
  const sendContent = button("Send written feedback", sendWritten);
  contentActions.append(review, sendContent);
  written.append(element("summary", "Written feedback (optional)"), comment, optIn, excerptFields,
    element("p", "Private to authorized maintainers · deleted after 30 days."), contentActions, contentStatus, receipt);
  let reviewed = false, contentBusy = false, contentSent = false, contentAttempt;

  function drawWritten() {
    excerptFields.hidden = !share.checked;
    const locked = contentBusy || !!contentAttempt || contentSent;
    comment.disabled = sharedText.disabled = locked;
    share.disabled = contentBusy || contentSent;
    for (const add of excerptFields.querySelectorAll("button")) add.disabled = locked;
    review.hidden = reviewed || contentSent;
    review.disabled = contentBusy || (!comment.value.trim() && !sharedText.value.trim());
    sendContent.hidden = !reviewed || contentSent;
    sendContent.disabled = contentBusy;
    sendContent.textContent = contentBusy ? "Sending…" : contentAttempt ? "Retry written feedback" : "Send written feedback";
  }

  function changedContent() {
    if (!share.checked) sharedText.value = "";
    contentAttempt = null;
    reviewed = false;
    contentStatus.textContent = "";
    drawWritten();
  }
  share.onchange = comment.oninput = sharedText.oninput = changedContent;

  function draft() {
    return { comment: comment.value, ...(share.checked && { excerpt: sharedText.value, excerpt_opt_in: true }) };
  }

  async function reviewContent() {
    if (share.checked && !sharedText.value.trim()) {
      fail(contentStatus, { message: "excerpt_required" });
      return;
    }
    contentBusy = true;
    contentStatus.textContent = "";
    drawWritten();
    try {
      const preview = await api("/api/feedback/preview", { target, body: draft() }, "POST", { signal: signal.signal });
      comment.value = preview.comment;
      sharedText.value = preview.excerpt;
      reviewed = true;
      contentStatus.textContent = "Review the text above, then send. You can edit or remove it.";
    } catch (error) {
      if (!signal.signal.aborted) fail(contentStatus, error);
    } finally {
      contentBusy = false;
      drawWritten();
    }
  }

  async function sendWritten() {
    if (!reviewed || contentBusy || contentSent) return;
    if (contentAttempt && Date.now() - contentAttempt.started >= retryWindow) {
      changedContent();
      contentStatus.textContent = "The retry window ended. Review the text again before sending.";
      return;
    }
    contentAttempt ||= { started: Date.now(), body: { version: 1, request_token: requestToken(), consent: true, preview_confirmed: true, ...draft() } };
    contentBusy = true;
    drawWritten();
    try {
      const ack = await api("/api/feedback/content", { target, body: contentAttempt.body }, "POST", { signal: signal.signal });
      contentSent = true;
      contentAttempt = null;
      comment.value = sharedText.value = "";
      share.checked = false;
      contentStatus.textContent = "Written feedback accepted.";
      receipt.textContent = `Receipt ${ack.receipt} · expires ${new Date(ack.expires_at).toLocaleString()}`;
      receipt.hidden = false;
    } catch (error) {
      if (!canRetry(error)) changedContent();
      if (!signal.signal.aborted) fail(contentStatus, error);
    } finally {
      contentBusy = false;
      drawWritten();
    }
  }

  dialog.append(heading, selectedChat, ratingGroup, optionalReason, previewRating, ratingActions, ratingStatus, written);
  const unsubscribe = subscribe(state => { if (state.selection.session_id !== selection && dialog.open) dialog.close(); });
  dialog.addEventListener("close", () => {
    signal.abort();
    unsubscribe();
    ratingAttempt = contentAttempt = null;
    comment.value = sharedText.value = "";
    if (activeDialog === dialog) activeDialog = null;
    dialog.remove();
    trigger?.focus({ preventScroll: true });
  }, { once: true });
  activeDialog = dialog;
  document.body.append(dialog);
  drawRating();
  drawWritten();
  dialog.showModal();
  (initial ? sendRating : ratings[0][1]).focus({ preventScroll: true });
}
