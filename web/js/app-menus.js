// Item 36g (34b checks 1 and 2): File, Edit and Help in the top bar, after the robot
// head. Each is a menu on the shared menu behaviour; every entry runs an action the app
// already has.
import { registerMenu } from "./menu-behavior.js";
import { openCard } from "./card.js";
import { transcriptCopyRecord } from "./transcript-copy.js";

const editable = (node) => !!node && (node.matches?.("textarea, input:not([type=checkbox]):not([type=radio]):not([type=button]):not([type=submit])") || node.isContentEditable) && !node.disabled && !node.readOnly;

export const SHORTCUTS = [
  ["Enter", "Send"],
  ["Shift+Enter", "New line"],
  ["/", "Focus the message box"],
  ["Ctrl+.", "Stop the run"],
  ["Ctrl+K", "Search chats"],
  ["Escape", "Close a menu or dialog"],
];

// lastResponse is the newest agent reply's copy record, or its text.
export function lastResponseText(log) {
  const rows = [...(log?.querySelectorAll(".chat-entry.chat-agent") || [])];
  for (const row of rows.reverse()) {
    const text = transcriptCopyRecord(row) || row.innerText?.trim() || "";
    if (text) return text;
  }
  return "";
}

export function createAppMenus(doc, actions) {
  const nav = doc.createElement("nav");
  nav.className = "app-menubar";
  nav.setAttribute("aria-label", "Application menu");
  let target = null;
  const remember = () => { const active = doc.activeElement; target = editable(active) ? active : null; };
  const menus = [];
  const item = (label, run, enabled = () => true) => ({ label, run, enabled });
  const definitions = [
    ["File", [
      item("New chat", () => actions.newChat()),
      item("View all chats", () => actions.viewAll()),
      item("New category", () => actions.newCategory()),
      item("Settings…", () => actions.settings()),
    ]],
    ["Edit", [
      item("Undo", () => { target.focus(); doc.execCommand("undo"); }, () => !!target),
      item("Redo", () => { target.focus(); doc.execCommand("redo"); }, () => !!target),
      item("Cut", () => { target.focus(); doc.execCommand("cut"); }, () => !!target && hasSelection(doc, target)),
      item("Copy", () => { target?.focus(); doc.execCommand("copy"); }, () => hasSelection(doc, target)),
      item("Paste", async () => {
        const field = target;
        try {
          const text = await navigator.clipboard.readText();
          field.focus();
          doc.execCommand("insertText", false, text);
        } catch {
          field.focus();
          actions.notice?.("Paste was refused by the clipboard. Use Ctrl+V.");
        }
      }, () => !!target),
      item("Select all", () => {
        if (target) { target.focus(); target.select ? target.select() : doc.execCommand("selectAll"); return; }
        const log = doc.getElementById("chat-log"); if (!log) return;
        const range = doc.createRange(); range.selectNodeContents(log);
        const selection = doc.getSelection(); selection.removeAllRanges(); selection.addRange(range);
      }),
      item("Copy last response", async () => {
        try { await navigator.clipboard.writeText(lastResponseText(doc.getElementById("chat-log"))); }
        catch { actions.notice?.("Copy was refused by the clipboard."); }
      }, () => !!lastResponseText(doc.getElementById("chat-log"))),
    ]],
    ["Help", [
      item("Keyboard shortcuts", () => showShortcuts(doc)),
      item("Help articles ↗", () => doc.defaultView.open("https://agentb.app/help", "_blank", "noopener")),
      item("Release notes ↗", () => doc.defaultView.open("/api/release-history", "_blank", "noopener")),
      item("Diagnostics", () => actions.settings("about")),
      item("About agent_b", () => actions.settings("about")),
    ]],
  ];
  for (const [title, entries] of definitions) {
    const trigger = doc.createElement("button");
    trigger.type = "button";
    trigger.className = "app-menu-trigger";
    trigger.textContent = title;
    trigger.setAttribute("aria-haspopup", "menu");
    trigger.setAttribute("aria-expanded", "false");
    const menu = doc.createElement("div");
    menu.className = "shell-menu app-menu";
    menu.setAttribute("role", "menu");
    menu.setAttribute("aria-label", title);
    menu.hidden = true;
    const controller = registerMenu(menu, { anchor: trigger, align: "start", escapeFocus: () => trigger, onClose: () => trigger.setAttribute("aria-expanded", "false") });
    const render = () => {
      menu.replaceChildren(...entries.map((entry) => {
        const choice = doc.createElement("button");
        choice.type = "button";
        choice.className = "chat-list-menu-action app-menu-action";
        choice.setAttribute("role", "menuitem");
        choice.textContent = entry.label;
        choice.disabled = !entry.enabled();
        choice.onclick = () => { if (!choice.disabled) void entry.run(); };
        return choice;
      }));
    };
    trigger.addEventListener("pointerdown", remember);
    trigger.addEventListener("keydown", (event) => { if (event.key === "Enter" || event.key === " " || event.key === "ArrowDown") remember(); });
    // a menu the pointer switched to stays open through the click that follows
    let hovered = false;
    trigger.onclick = () => {
      if (hovered) { hovered = false; return; }
      if (!menu.hidden) return controller.close();
      render();
      controller.open();
      trigger.setAttribute("aria-expanded", "true");
    };
    // with one menu open, the pointer moving onto another word switches to it
    trigger.addEventListener("pointerenter", () => {
      if (!menus.some((other) => other.trigger !== trigger && !other.menu.hidden)) return;
      render(); controller.open(); trigger.setAttribute("aria-expanded", "true"); hovered = true;
    });
    trigger.addEventListener("pointerleave", () => { hovered = false; });
    menus.push({ trigger, menu });
    nav.append(trigger);
    doc.body.append(menu);
  }
  return nav;
}

function hasSelection(doc, field) {
  if (field && typeof field.selectionStart === "number") return field.selectionEnd > field.selectionStart;
  return !!doc.getSelection()?.toString();
}

function showShortcuts(doc) {
  const table = doc.createElement("dl");
  table.className = "app-shortcuts";
  for (const [keys, does] of SHORTCUTS) {
    const key = doc.createElement("dt"); key.textContent = keys;
    const what = doc.createElement("dd"); what.textContent = does;
    table.append(key, what);
  }
  openCard(doc, { who: "Help", say: "Keyboard shortcuts", content: [table] });
}
