const activityTime = (value) => Date.parse(value) || -Infinity;
export const recentFirst = (left, right) =>
  (activityTime(right.last_activity) - activityTime(left.last_activity)) || String(left.id).localeCompare(String(right.id));
const needsAttention = (chat) => !!(chat.pending_approval || ["running", "queued", "stopping", "paused"].includes(chat.run?.status));

export function arrangeChats(sessions = {}, tree = {}) {
  const metadata = new Map((tree.chats || []).map((chat) => [chat.id, chat]));
  const chats = Object.values(sessions).filter((chat) => chat && chat.role === "b" && !metadata.get(chat.id)?.archived);
  const pinned = chats.filter((chat) => metadata.get(chat.id)?.pinned).sort(recentFirst);
  const unpinned = chats.filter((chat) => !metadata.get(chat.id)?.pinned);
  const folderFor = (chat) => {
    const path = metadata.get(chat.id)?.folder;
    return chat.origin === "scheduled" && path === "Scheduled" ? "" : path;
  };
  const groupedFolders = tree.folders || [];
  const hasScheduledChats = chats.some((chat) => chat.origin === "scheduled");
  const showScheduledFolder = !hasScheduledChats || unpinned.some((chat) => folderFor(chat) === "Scheduled") ||
    groupedFolders.some((folder) => folder.startsWith("Scheduled/"));
  const folders = [...groupedFolders].sort().filter((path) => path !== "Scheduled" || showScheduledFolder).map((path) => ({
    path,
    chats: unpinned.filter((chat) => folderFor(chat) === path).sort(recentFirst),
  }));
  const root = unpinned.filter((chat) => !folderFor(chat)).sort(recentFirst);
  const recent = root.filter((chat, index) => index < 20 || needsAttention(chat));
  return { pinned, folders, root, recent };
}

export const menuLabels = (pinned) => [pinned ? "Unpin" : "Pin", "Rename", "Move to folder", "Archive", "Delete"];

export function panelDrag(state, delta, available) {
  if (state.hidden) return delta > 0 ? { width: Math.min(delta, Math.max(0, available - 128)), hidden: false } : state;
  const next = Math.max(0, Math.min(state.width + delta, Math.max(0, available - 128)));
  return { width: next <= 4 ? 0 : next, hidden: next <= 4 };
}
