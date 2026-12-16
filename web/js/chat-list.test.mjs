import test from "node:test";
import assert from "node:assert/strict";
import { arrangeChats, folderGroups, menuLabels, panelDrag, OWN_FOLDER } from "./chat-list.js";

const chat = (id, at, extra = {}) => ({ id, role: "b", last_activity: at, ...extra });

test("Recent is every chat by turn, categorized ones included, and workers absent 346", () => {
  const sessions = {
    a: chat("a", "2026-12-01T04:00:00Z", { workspace_dir: "C:/work/app" }),
    b: chat("b", "2026-12-01T05:00:00Z", { workspace_dir: "C:/work/app" }),
    c: chat("c", "2026-12-01T03:00:00Z", { scratch: true, workspace: "C:/data/scratch/c" }),
    worker: chat("worker", "2026-12-01T06:00:00Z", { role: "c" }),
  };
  const tree = { categories: [{ id: "pinned", name: "Pinned" }, { id: "t1", name: "Clients" }], chats: [{ id: "a", categories: ["pinned"] }, { id: "b" }, { id: "c", categories: ["t1"] }] };
  const list = arrangeChats(sessions, tree);
  assert.deepEqual(list.recent.map(({ id }) => id), ["b", "a", "c"]);
  assert.deepEqual(list.recentGroups.map((item) => item.kind === "chat" ? item.chat.id : item.name), ["chats", "app"]);
  assert.deepEqual(list.recentGroups[1].chats.map(({ id }) => id), ["b", "a"]);
  assert.deepEqual(list.categories.map(({ id }) => id), ["pinned", "t1"]);
  assert.deepEqual(list.categories[0].chats.map(({ id }) => id), ["a"]);
  assert.equal(list.recentGroups.some((item) => item.kind === "folder" && /scratch/.test(item.path)), false, "a scratch path is never a group");
});

test("Pinned shows only while it holds chats; an empty user category stays 346", () => {
  const sessions = { a: chat("a", "2026-12-01T00:00:00Z") };
  const list = arrangeChats(sessions, { categories: [{ id: "pinned", name: "Pinned" }, { id: "t1", name: "Empty" }], chats: [{ id: "a" }] });
  assert.deepEqual(list.categories.map(({ id }) => id), ["t1"]);
});

test("folder groups rank by newest chat, tell same-named folders apart, ties stable 346", () => {
  const chats = [
    chat("x1", "2026-12-01T01:00:00Z", { workspace_dir: "C:/one/site" }),
    chat("x2", "2026-12-01T03:00:00Z", { workspace_dir: "D:/two/site" }),
    chat("x3", "2026-12-01T02:00:00Z", { workspace_dir: "C:/one/site" }),
    chat("n1", "2026-12-01T02:00:00Z", { workspace_dir: "C:/one/site/nested" }),
  ];
  const groups = folderGroups(chats);
  assert.deepEqual(groups.map((group) => group.path), ["D:/two/site", "C:/one/site/nested", "C:/one/site"], "newest first; a tie (02:00) falls back to the newest chats' ids");
  assert.equal(groups[0].label, "site · two");
  assert.equal(groups.find((group) => group.path === "C:/one/site").label, "site · one");
  assert.deepEqual(groups.find((group) => group.path === "C:/one/site").chats.map(({ id }) => id), ["x3", "x1"]);
  assert.ok(groups.some((group) => group.label === "nested"), "a nested workspace stays its own group");
  assert.equal(OWN_FOLDER, "This chat's own folder");
});

test("archived chats are omitted everywhere 2xt", () => {
  const sessions = { archived: chat("archived", "2026-11-10T00:00:00Z"), kept: chat("kept", "2026-11-09T00:00:00Z") };
  const arranged = arrangeChats(sessions, { categories: [{ id: "pinned", name: "Pinned" }], chats: [{ id: "archived", categories: ["pinned"], archived: true }, { id: "kept" }] });
  assert.deepEqual(arranged.categories, []); assert.deepEqual(arranged.recent.map(({ id }) => id), ["kept"]);
});

test("Recent keeps twenty newest plus an older active chat 2xs", () => {
  const sessions = {};
  for (let index = 0; index < 30; index++) {
    const id = `root-${index}`;
    sessions[id] = chat(id, `2026-11-${String(30 - index).padStart(2, "0")}T00:00:00Z`, { run: { status: index === 24 ? "running" : "idle" } });
  }
  const arranged = arrangeChats(sessions, { chats: [] });
  assert.equal(arranged.recent.length, 21);
  assert.deepEqual(arranged.recent.slice(0, 3).map(({ id }) => id), ["root-0", "root-1", "root-2"]);
  assert.equal(arranged.recent.at(-1).id, "root-24");
});

test("row menu: Add to category from Recent; Move or Remove inside one 346", () => {
  assert.deepEqual(menuLabels(false), ["Add to category…", "Rename", "Open file location", "Give feedback", "Archive", "Delete"]);
  assert.deepEqual(menuLabels(true), ["Move to category…", "Remove from category", "Rename", "Open file location", "Give feedback", "Archive", "Delete"]);
});

test("panel drag resizes, hides at the edge, and reopens 2qz", () => {
  assert.deepEqual(panelDrag({ width: 240, hidden: false }, 50, 1000), { width: 290, hidden: false });
  for (let width = 240; width > 0; width -= 8) assert.deepEqual(panelDrag({ width: 240, hidden: false }, width - 240, 1000), { width, hidden: false });
  assert.deepEqual(panelDrag({ width: 240, hidden: false }, -240, 1000), { width: 0, hidden: true });
  assert.deepEqual(panelDrag({ width: 240, hidden: true }, 80, 1000), { width: 80, hidden: false });
});

test("a scheduled turn moves its chat in Recent like any other 346", () => {
  const job = chat("job", "2026-11-10T08:00:00Z", { origin: "scheduled" });
  const ordinary = chat("chat", "2026-11-10T09:00:00Z");
  const sessions = { job, chat: ordinary };
  const tree = { chats: [{ id: "job" }, { id: "chat" }] };
  assert.deepEqual(arrangeChats(sessions, tree).recent.map(({ id }) => id), ["chat", "job"]);
  job.last_activity = "2026-11-10T10:00:00Z";
  assert.deepEqual(arrangeChats(sessions, tree).recent.map(({ id }) => id), ["job", "chat"]);
});
