const activityTime = (value) => Date.parse(value || "") || 0;
export const recentFirst = (left, right) =>
  (activityTime(right.last_activity) - activityTime(left.last_activity)) || String(left.id).localeCompare(String(right.id));
const needsAttention = (chat) => !!(chat.pending_approval || ["running", "queued", "stopping", "paused"].includes(chat.run?.status));

export const OWN_FOLDER = "This chat's own folder";
export const RECENT_LIMIT = 20;

// A chat's working folder is the one shown below the composer; a chat in its
// own folder keeps its scratch path private (item 346).
export function chatFolder(chat = {}, meta = {}) {
  if (chat.scratch) return { key: "", path: "", name: "" };
  const path = chat.workspace_dir || chat.workspace || "";
  if (!path) return { key: "", path: "", name: "" };
  const parts = path.replace(/[\\/]+$/, "").split(/[\\/]/);
  return { key: meta.workspace_key || path.replace(/\\/g, "/").toLowerCase(), path, name: parts.at(-1) || path, parent: parts.at(-2) || "" };
}

// Folder groups rank by their newest chat. An empty own folder stays available.
export function folderGroups(chats, metadata = new Map(), includeBase = false) {
  const base = { kind: "folder", base: true, key: "default", path: "", name: "Own folder", label: "Own folder", chats: [] };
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
  for (const item of items) item.label = names.get(item.name.toLowerCase()) > 1 && item.parent ? `${item.name} · ${item.parent}` : item.name;
  return items;
}

// The sidebar: Recent (automatic, by turn activity), then each category —
// Pinned only while it holds chats. Category membership never removes a chat
// from Recent.
export function arrangeChats(sessions = {}, tree = {}, newRecentChatID = "") {
  const metadata = new Map((tree.chats || []).map((chat) => [chat.id, chat]));
  const chats = Object.values(sessions).filter((chat) => chat && chat.role === "b" && !metadata.get(chat.id)?.archived).sort(recentFirst);
  const withTurns = chats.filter(chat => chat.last_activity || chat.history_total || chat.chat?.length || chat.messages?.length || chat.run?.last_run_id || needsAttention(chat));
  const recent = withTurns.filter((chat, index) => index < RECENT_LIMIT || needsAttention(chat));
  const newChat = newRecentChatID && chats.find(chat => chat.id === newRecentChatID);
  if (newChat && !withTurns.includes(newChat)) recent.push(newChat);
  const categories = (tree.categories || []).map((category) => {
    const members = chats.filter((chat) => (metadata.get(chat.id)?.categories || []).includes(category.id));
    return { ...category, pinned: category.id === "pinned", chats: members, groups: folderGroups(members, metadata) };
  }).filter((category) => !category.pinned || category.chats.length);
  categories.sort((left, right) => (right.pinned - left.pinned) || left.name.localeCompare(right.name));
  return { recent, recentGroups: folderGroups(recent, metadata, true), categories };
}

// A row's menu: from Recent a chat is added to a category; inside one it is
// moved or removed. Rename, Archive and Delete stay.
export const menuLabels = (inCategory, pinned = false) => [
  "Rename", pinned ? "Unpin" : "Pin",
  ...(inCategory ? ["Move to category…", "Remove from category"] : ["Add to category…"]),
  "Open file location", "Archive", "Delete",
];

export function panelDrag(state, delta, available) {
  if (state.hidden) return delta > 0 ? { width: Math.min(delta, Math.max(0, available - 128)), hidden: false } : state;
  const next = Math.max(0, Math.min(state.width + delta, Math.max(0, available - 128)));
  return { width: next <= 4 ? 0 : next, hidden: next <= 4 };
}

export function locationAction(id, openFolder, close) {
  const button = document.createElement("button");
  button.type = "button"; button.className = "chat-list-menu-action chat-location";
  button.dataset.menuReveal = "";
  button.textContent = "Open file location";
  button.onclick = async () => {
    button.disabled = true;
    try { await openFolder(id); if (button.isConnected) close(); }
    catch (error) {
      button.textContent = button.title = error.message;
      button.classList.add("alarm");
    } finally { button.disabled = false; }
  };
  return button;
}
