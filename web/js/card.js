// item 3de, docs/CARDS.md: the one builder. Everything that asks, warns, confirms or opens over
// the app is drawn here, and nowhere else: cards.test.mjs fails on a second one.
import { closeMenus } from "./menu-behavior.js";

// one row each in docs/CARDS.md
export const cardKinds = Object.freeze(["permission", "question", "advice", "stop", "confirm", "dialog"]);
export const COMMAND_PREVIEW_LINES = 3;

function element(document, tag, className = "", text = "") {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text) node.textContent = text;
  return node;
}

function bindChoicePress(button, run) {
  let press = null;
  button.onpointerdown = (event) => { press = { x: event.clientX, y: event.clientY }; };
  button.onpointerup = (event) => {
    if (press) press.moved = press.x !== event.clientX || press.y !== event.clientY;
  };
  button.onpointercancel = () => { press = null; };
  button.onclick = (event) => {
    const started = press;
    press = null;
    if (started?.moved && event?.detail) {
      const selection = button.ownerDocument.getSelection();
      if (selection?.rangeCount && !selection.isCollapsed && selection.getRangeAt(0).intersectsNode(button)) return;
    }
    run();
  };
}

export function cardChoice(document, label, run) {
  const button = element(document, "button", "card-option", label);
  button.type = "button";
  bindChoicePress(button, run);
  return button;
}

// tone: "go" the main choice, "danger" a main choice that removes something, "quiet" any other,
// "no" the refusal. deliberate: Enter never picks it, only a click or Space.
function actionButton(document, { label, tone = "quiet", run, disabled = false, focus = false, deliberate = false }, status) {
  const button = element(document, "button", tone === "go" ? "default go" : tone, label);
  button.type = "button";
  if (disabled) button.disabled = true;
  if (focus) button.autofocus = true;
  if (deliberate) button.onkeydown = (event) => { if (event.key === "Enter") event.preventDefault(); };
  bindChoicePress(button, () => {
    const working = run(button);
    if (!working?.then) return;
    button.disabled = true; status.textContent = "";
    working.then(null, (error) => { status.textContent = error.message; }).finally(() => { button.disabled = false; });
  });
  return button;
}

// box: a string, or { text, rows: [[label, value]], note, more: [lines behind Details] }
function detailBox(document, box, headline) {
  const { text = "", rows = [], note = "", more = [] } = typeof box === "string" ? { text: box } : box;
  const node = element(document, "div", headline ? "approval-command bare" : "approval-command");
  const lines = text.split(/\r?\n/), clipped = lines.length > COMMAND_PREVIEW_LINES;
  const preview = lines.slice(0, COMMAND_PREVIEW_LINES).join("\n");
  if (text) {
    const pre = element(document, "pre", "", clipped ? preview : text);
    (headline || node).append(pre);
    if (clipped || more.length) {
      const toggle = element(document, "button", "approval-command-more", "▸ Details"), rest = element(document, "div", "command-rest");
      toggle.type = "button";
      toggle.setAttribute("aria-expanded", "false");
      rest.hidden = true;
      if (more.length) rest.append(element(document, "pre", "command-where", more.join("\n")));
      toggle.onclick = () => {
        const open = toggle.getAttribute("aria-expanded") !== "true";
        pre.textContent = open || !clipped ? text : preview;
        rest.hidden = !open;
        toggle.textContent = `${open ? "▾" : "▸"} Details`;
        toggle.setAttribute("aria-expanded", String(open));
      };
      node.append(toggle, rest);
    }
  }
  if (rows.length) {
    const list = element(document, "dl", "card-rows");
    for (const [name, value] of rows) list.append(element(document, "dt", "", name), element(document, "dd", "", String(value)));
    node.append(list);
  }
  if (note) node.append(element(document, "p", "card-note", note));
  return node;
}

// Top to bottom, always: who, the sentence, the box, why, its own content, the choices.
// With no sentence the box's text is the headline. close: what the ✕ does, where closing
// without an answer is allowed.
export function createCard(document, { kind, who, say = "", explanation = null, box = null, why = "", content = [], actions = [], close = null, className = "", tag = "section" }) {
  if (!cardKinds.includes(kind)) throw new Error(`no card kind ${kind} in docs/CARDS.md`);
  const card = element(document, tag, `command-card ${className}`.trim());
  card.setAttribute("data-card", kind);
  const headline = element(document, "strong", say ? "command-say" : "command-say command-as-headline");
  if (say) headline.textContent = say;
  card.append(element(document, "span", "command-who", who), headline);
  if (close) {
    const mark = element(document, "button", "card-close", "✕");
    mark.type = "button"; mark.title = "Close"; mark.setAttribute("aria-label", "Close");
    mark.onclick = close;
    card.append(mark);
  }
  if (explanation?.state === "ready") {
    const plain = detailBox(document, {
    rows: [["Does", explanation.does], ["Changes", explanation.changes], ["Why", explanation.why]],
    note: "Written by the model. It can be wrong. What runs is the line below.",
    });
    plain.classList.add("card-explanation");
    card.append(plain);
  }
  if (explanation?.state === "failed") card.append(element(document, "span", "command-why", "Couldn't simplify this. Nothing has run."));
  if (box) { const node = detailBox(document, box, say ? null : headline); if (node.children.length) card.append(node); }
  if (why) card.append(element(document, "span", "command-why", why));
  if (content.length) { const holder = element(document, "div", "card-content"); holder.append(...content); card.append(holder); }
  if (actions.length) {
    const status = element(document, "output", "card-status"), row = element(document, "div", "approval-actions command-actions");
    row.append(...actions.map((action) => action.label ? actionButton(document, action, status) : action));
    if (kind !== "permission") card.append(status);
    card.append(row);
  }
  return card;
}

// A card over the app. outside: a press beside it closes it, as it does a menu.
export function openCard(document, { trigger = document.activeElement, onClose = null, outside = false, label = "", close = true, ...spec }) {
  closeMenus();
  const card = createCard(document, { kind: "dialog", ...spec, tag: "dialog", close: close ? () => card.close() : null });
  card.setAttribute("aria-label", label || spec.say || spec.who);
  // the page underneath hears no key while a card is over it
  card.addEventListener("keydown", (event) => event.stopPropagation());
  if (outside) card.addEventListener("pointerdown", (event) => {
    const box = card.getBoundingClientRect();
    if (event.clientX < box.left || event.clientX > box.right || event.clientY < box.top || event.clientY > box.bottom) card.close();
  });
  card.addEventListener("close", () => {
    card.remove();
    if (trigger?.isConnected) trigger.focus({ preventScroll: true });
    onClose?.();
  }, { once: true });
  document.body.append(card);
  card.showModal();
  return card;
}

let asked = null;
function ask({ say, detail = "", input = null, select = null, checkLabel = "", confirmLabel = "Confirm", also = "", cancelLabel = "Cancel", danger = false, dismissed, cancelled = dismissed, anchor = document.activeElement, className = "", answer }) {
  asked?.close();
  return new Promise((resolve) => {
    let value = dismissed;
    const content = [];
    const field = input && document.createElement("input"), check = checkLabel && document.createElement("input");
    if (field) { field.value = input.value; field.setAttribute("aria-label", input.label); content.push(field); }
    if (select) { const label = element(document, "label", "", select.label); label.append(select.node); content.push(label); }
    if (check) { const label = document.createElement("label"); check.type = "checkbox"; label.append(check, checkLabel); content.push(label); }
    const choose = (pick) => () => { value = pick(); card.close(); };
    const state = () => ({ text: field?.value.trim() || null, choice: select?.node.value || "", checked: Boolean(check?.checked) });
    const card = openCard(document, {
      kind: "confirm", who: "You asked to", say, box: detail, content, className, trigger: anchor, outside: true, close: false,
      onClose: () => { if (asked === card) asked = null; resolve(value); },
      actions: [
        { label: confirmLabel, tone: danger ? "danger" : "go", run: choose(() => answer(state(), true)) },
        ...(also ? [{ label: also, run: choose(() => answer(state(), false)) }] : []),
        { label: cancelLabel, run: choose(() => cancelled) },
      ],
    });
    asked = card;
    field?.addEventListener("keydown", (event) => { if (event.key === "Enter") { event.preventDefault(); card.querySelector(".go").click(); } });
    (field || card.querySelector(".command-actions button:last-child")).focus();
    field?.select();
  });
}

// true, or false when cancelled. With also (a second way to do it), select or checkLabel the
// answer is { main, choice, checked } instead of true.
export const requestConfirmation = (say, { dismissResult = false, ...options } = {}) => ask({ ...options, say, dismissed: dismissResult, cancelled: false,
  answer: ({ choice, checked }, main) => options.also || options.select ? { main, choice, checked } : true });
export const requestText = (say, label, value = "", options = {}) => ask({ confirmLabel: "Save", ...options, say, input: { label, value }, dismissed: null, answer: ({ text }) => text });
