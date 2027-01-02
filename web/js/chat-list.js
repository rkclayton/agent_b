import { DEFAULT_FOLDER, folderLabel, folderParts } from "./folder-path.js";

const activityTime = (value) => Date.parse(value || "") || 0;
export const recentFirst = (left, right) =>
  (activityTime(right.last_activity) - activityTime(left.last_activity)) || String(left.id).localeCompare(String(right.id));
const needsAttention = (chat) => !!(chat.pending_approval || ["running", "queued", "stopping", "paused"].includes(chat.run?.status));

export const hasChatActivity = chat => !!(chat.last_activity || chat.history_total || chat.chat?.length || chat.messages?.length || chat.run?.last_run_id || needsAttention(chat));

export function positionByActivity(rows, chat) {
  let start = 0, end = rows.length;
  while (start < end) {
    const middle = Math.floor((start + end) / 2);
    if (recentFirst(rows[middle], chat) < 0) start = middle + 1;
    else end = middle;
  }
  return start;
}

// A chat's working folder is the one shown below the composer; a chat in its
// own folder keeps its scratch path private (item 346).
export function chatFolder(chat = {}, meta = {}) {
  if (chat.scratch) return { key: "", path: "", name: "" };
  const path = chat.workspace_dir || chat.workspace || "";
  if (!path) return { key: "", path: "", name: "" };
  return { key: meta.workspace_key || path.replace(/\\/g, "/").toLowerCase(), path, ...folderParts(path) };
}

// Folder groups rank by their newest chat. An empty own folder stays available.
export function folderGroups(chats, metadata = new Map(), includeBase = false) {
  const base = { kind: "folder", base: true, key: "default", path: "", name: DEFAULT_FOLDER, label: DEFAULT_FOLDER, chats: [] };
  const groups = new Map();
  for (const chat of [...chats].sort(recentFirst)) {
    const folder = chatFolder(chat, metadata.get(chat.id));
    if (!folder.key) {
      if (!groups.has(base.key)) groups.set(base.key, base);
      base.chats.push(chat);
      continue;
    }
    if (!groups.has(folder.key)) groups.set(folder.key, { kind: "folder", ...folder, chats: [] });
    groups.get(folder.key).chats.push(chat);
  }
  if (includeBase && !groups.has(base.key)) groups.set(base.key, base);
  const items = [...groups.values()];
  const names = new Map();
  for (const item of items) names.set(item.name.toLowerCase(), (names.get(item.name.toLowerCase()) || 0) + 1);
  for (const item of items) item.label = folderLabel(item.path, names.get(item.name.toLowerCase()) > 1);
  return items;
}

// The sidebar shows folders by turn activity, then Pinned while it holds chats.
// Pinning a chat keeps it in its folder.
export function arrangeChats(sessions = {}, tree = {}, newRecentChatID = "") {
  const metadata = new Map((tree.chats || []).map((chat) => [chat.id, chat]));
  const chats = Object.values(sessions).filter((chat) => chat && chat.role === "b" && !metadata.get(chat.id)?.archived).sort(recentFirst);
  const recent = chats.filter(hasChatActivity);
  const newChat = newRecentChatID && chats.find(chat => chat.id === newRecentChatID);
  if (newChat && !hasChatActivity(newChat)) recent.push(newChat);
  const categories = (tree.categories || []).filter(category => category.id === "pinned").map((category) => {
    const members = chats.filter((chat) => !chat.agent_job && (metadata.get(chat.id)?.categories || []).includes(category.id));
    return { ...category, chats: members };
  }).filter(category => category.chats.length);
  let recentGroups = folderGroups(recent.filter(chat => !chat.agent_job), metadata, true);
  if (Array.isArray(tree.workspace_headings)) {
    const standing = new Map(tree.workspace_headings.map(folder => [folder.key, folder]));
    const shown = new Map(recentGroups.map(folder => [folder.key, folder]));
    recentGroups = [shown.get("default"), ...recentGroups.filter(folder => standing.has(folder.key))];
    for (const [key, folder] of standing) {
      const present = shown.get(key);
      if (present) { present.issue = folder.issue; continue; }
      recentGroups.push({ kind: "folder", ...chatFolder({ workspace: folder.path }, { workspace_key: key }),
        issue: folder.issue, chats: [] });
    }
    const names = new Map();
    for (const folder of recentGroups) names.set(folder.name.toLowerCase(), (names.get(folder.name.toLowerCase()) || 0) + 1);
    for (const folder of recentGroups) folder.label = folderLabel(folder.path, names.get(folder.name.toLowerCase()) > 1);
  }
  const jobs = recent.filter(chat => chat.agent_job);
  if (jobs.length) recentGroups.push({ kind:"folder", network:true, key:"agent-network", path:"", label:"Agent network", name:"Agent network", chats:jobs });
  return { recent, recentGroups, categories };
}

// A row's menu can pin or unpin a chat from either location.
export const menuLabels = (pinned = false) => [
  "Rename", pinned ? "Unpin" : "Pin",
  "Open file location", "Archive", "Delete",
];

export function panelDrag(state, delta, available) {
  if (state.hidden) return delta > 0 ? { width: Math.min(delta, Math.max(0, available - 128)), hidden: false } : state;
  const next = Math.max(0, Math.min(state.width + delta, Math.max(0, available - 128)));
  return { width: next <= 4 ? 0 : next, hidden: next <= 4 };
}

export function locationAction(id, openFolder, close, instructions, reposition) {
  const button = openAction("Open file location", () => openFolder(id), close);
  if (instructions) void instructions(id, "path").then(({path}) => {
    if (!path || !button.isConnected || button.parentElement.hidden) return;
    const file = openAction("Open " + path.split(/[\\/]/).pop(), () => instructions(id, "open"), close);
    file.title = path;
    button.after(file);
    reposition?.();
  }).catch(error => { button.title = "Instructions unavailable. " + error.message; });
  return button;
}

function openAction(label, open, close) {
  const button = document.createElement("button");
  button.type = "button"; button.className = "chat-list-menu-action chat-location";
  button.dataset.menuReveal = "";
  button.textContent = label;
  button.onclick = async () => {
    button.disabled = true;
    try { await open(); if (button.isConnected) close(); }
    catch (error) {
      button.textContent = button.title = error.message;
      button.classList.add("alarm");
    } finally { button.disabled = false; }
  };
  return button;
}
