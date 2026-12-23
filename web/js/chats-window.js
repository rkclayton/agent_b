import { locationAction, chatFolder, OWN_FOLDER, recentFirst } from "./chat-list.js";
import { chatName } from "./chat-lifecycle.js";
import { registerMenu } from "./menu-behavior.js";
import { requestConfirmation, requestText } from "./card.js";
import { legacySchedulesButton, patchScheduleRobot, scheduleDeleteCount, scheduleDeleteMessage, scheduleSummary, watchSchedules } from "./chat-schedules.js";

// item 36g (34b check 6): the one question deleting a chat asks, from the list and from View all
export const DELETE_CHAT_QUESTION = { say: "Delete this chat permanently?", message: "Memory notes from this chat are kept.", confirmLabel: "Delete", danger: true };

export const filterChats = (rows, query) => {
  const needle = String(query || "").trim().toLocaleLowerCase();
  // item 346: a chat is found by its name, its working folder or a category it is in
  return needle ? rows.filter((row) => [row.name, row.folder_path, ...(row.category_names || [])].some((value) => String(value || "").toLocaleLowerCase().includes(needle))) : rows;
};

const rowHeight = 28;

export function virtualRange(scrollTop, viewport, total, height = rowHeight, margin = 6) {
  const visible = Math.ceil(viewport / height);
  const first = Math.min(Math.floor(scrollTop / height), Math.max(0, total - visible));
  return { start: Math.max(0, first - margin), end: Math.min(total, first + visible + margin) };
}

const element = (tag, className = "", text = "") => { const value = document.createElement(tag); value.className = className; value.textContent = text; return value; };
function activityLabel(value) {
  const at = Date.parse(value), elapsed = Date.now() - at;
  if (!Number.isFinite(at)) return "";
  if (elapsed < 60 * 60 * 1000) return `${Math.max(1, Math.floor(elapsed / 60000))} min ago`;
  if (elapsed < 24 * 60 * 60 * 1000) return `${Math.floor(elapsed / 3600000)} h ago`;
  if (elapsed < 7 * 24 * 60 * 60 * 1000) return elapsed < 2 * 24 * 60 * 60 * 1000 ? "yesterday" : `${Math.floor(elapsed / 86400000)} days ago`;
  return new Date(at).toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

export function createChatsWindow({ openChatFolder, getTree, getSession, getSessions, onTreeAction, onDelete, onRename, onOpen, onSearch }) {
  const backdrop = element("div", "chats-window-backdrop"); backdrop.hidden = true;
  const sheet = element("section", "chats-window"); sheet.hidden = true; sheet.setAttribute("aria-label", "Chats"); sheet.setAttribute("aria-hidden", "true");
  const head = element("header", "chats-window-head"); const title = element("strong", "", "Chats"); const close = element("button", "chats-window-close", "×"); close.type = "button"; close.title = "Dismiss Chats"; close.setAttribute("aria-label","Close Chats"); head.append(title, close);
  const reviewSchedules = legacySchedulesButton();
  head.insertBefore(reviewSchedules, close);
  const searchWrap = element("label", "chats-window-search"); const search = document.createElement("input"); search.type = "search"; search.placeholder = "Search"; search.setAttribute("aria-label", "Search chats"); searchWrap.append(search);
  const tabs = element("div", "chats-window-tabs"); const chatsTab = element("button", "selected"), archivedTab = element("button"); for (const tab of [chatsTab,archivedTab]) tab.type = "button"; tabs.append(chatsTab,archivedTab);
  const header = element("div", "chats-window-table-head"); header.innerHTML = '<span></span><span>Name</span><span>Folder</span><span>Last activity</span><span></span>';
  const list = element("div", "chats-window-list"); const rowsHost = element("div", "chats-window-rows"), messageHeading = element("div", "chats-window-message-heading", "In messages"), messageRows = element("div", "chats-window-message-rows"); messageHeading.hidden = true; list.append(rowsHost, messageHeading, messageRows);
  rowsHost.style.setProperty("--chats-row-height", `${rowHeight}px`);
  const empty = element("div", "chats-window-empty", "No chats match"); empty.hidden = true;
  const bar = element("footer", "chats-window-bar"); bar.hidden = true; const count = element("span", "chats-window-selected"); const archive = element("button"), move = element("button", "", "Add to category…"), remove = element("button", "alarm", "Delete"); for (const button of [archive, move, remove]) button.type = "button"; bar.append(count, archive, move, remove);
  const errorLine = element("div", "chats-window-error"); errorLine.setAttribute("role", "status");
  sheet.append(head, searchWrap, tabs, header, list, empty, errorLine, bar); document.body.append(backdrop, sheet);
  const firstSpacer = element("div", "chats-window-spacer");
  const lastSpacer = element("div", "chats-window-spacer");
  rowsHost.append(firstSpacer, lastSpacer);
  const rowViews = new Map();
  let all = [], filtered = [], positions = new Map(), messageMatches = [], selected = new Set(), anchorID = "", errors = new Map();
  let open = false, lastFocus = null, folderMenu = null, activeRowMenu = null, archived = false, searchSerial = 0, searchTimer = 0;
  let scope = "";
  const isScheduled = id => getSession(id)?.origin === "scheduled" || scheduleSummary(id).count > 0;

  const read = () => {
    let source = getTree()?.chats || [];
    if (scope === "scheduled") {
      const indexed = new Map(source.map(row => [row.id, row]));
      source = Object.values(getSessions()).filter(chat => chat.role === "b" && isScheduled(chat.id)).map(chat => indexed.get(chat.id) || { id: chat.id });
    }
    return source.filter((row) => !!row.archived === archived).map((row) => {
    const session = getSession(row.id);
    const folder = chatFolder(session || {}, row), names = new Map((getTree()?.categories || []).map((category) => [category.id, category.name]));
    return { ...row, folder: folder.key ? folder.name : OWN_FOLDER, folder_path: folder.path, category_names: (row.categories || []).map((id) => names.get(id)).filter(Boolean),
      name: chatName(session, row.name), last_activity: session?.last_activity || row.last_activity };
    }).sort(recentFirst);
  };
  const updateBar = () => { count.textContent = `${selected.size} selected`; bar.hidden = selected.size === 0; errorLine.textContent = errors.values().next().value || ""; sheet.classList.toggle("picking", selected.size > 0); };
  const visibleMessageMatches = () => {
    const names = new Set(filtered.map((row) => row.id));
    const allowed = new Set(all.map((row) => row.id));
    return messageMatches.filter((row) => !names.has(row.id) && (!scope || allowed.has(row.id)));
  };
  const refresh = () => {
    const tree = getTree()?.chats || [];
    all = read();
    filtered = filterChats(all, search.value);
    positions = new Map(filtered.map((row, index) => [row.id, index]));
    const existing = new Set(all.map(row => row.id));
    selected = new Set([...selected].filter(id => existing.has(id)));
    if (!positions.has(anchorID)) anchorID = "";
    const activeCount = tree.filter(row => !row.archived).length;
    chatsTab.textContent = `Chats ${activeCount}`;
    if (scope === "scheduled") chatsTab.textContent = `Scheduled ${all.length}`;
    archivedTab.textContent = `Archived ${tree.length - activeCount}`;
    archivedTab.hidden = scope === "scheduled";
    chatsTab.classList.toggle("selected", !archived);
    archivedTab.classList.toggle("selected", archived);
    archive.textContent = archived ? "Restore" : "Archive";
    move.hidden = archived;
    const messages = visibleMessageMatches();
    sheet.classList.remove("no-folders");
    empty.hidden = filtered.length !== 0 || messages.length !== 0;
    list.hidden = !empty.hidden;
    updateBar();
    renderRows();
    renderMessageRows(messages);
  };
  const runTree = async (body) => { try { errors.delete(body.id); await onTreeAction(body); refresh(); return true; } catch (error) { errors.set(body.id, error.message); refresh(); return false; } };
  // item 346: categories are organization only; New category… creates and
  // assigns in one action, and cancelling it changes nothing.
  const chooseFolder = (ids, anchor, returnFocus = anchor, rowID = "", from = "") => {
    folderMenu?.controller.close();
    const menu = element("div", "shell-menu chats-window-folder-menu");
    menu.hidden = true;
    const apply = async (choice) => {
      const results = await Promise.allSettled(ids.map(id => onTreeAction({ action: "category-assign", id, from, ...choice })));
      results.forEach((result, index) => {
        const id = ids[index];
        if (result.status === "fulfilled") { errors.delete(id); selected.delete(id); }
        else errors.set(id, result.reason?.message || String(result.reason));
      });
      refresh();
    };
    for (const category of getTree()?.categories || []) {
      if (category.id === from) continue;
      const choice = element("button", "chat-list-menu-action", category.name);
      choice.type = "button";
      choice.onclick = () => { controller.close(); void apply({ to: category.id }); };
      menu.append(choice);
    }
    const fresh = element("button", "chat-list-menu-action", "New category…"); fresh.type = "button";
    fresh.onclick = async () => { controller.close(); const name = await requestText("Add a category", "New category", "", { anchor: returnFocus, confirmLabel: "Add" }); if (name?.trim()) void apply({ name: name.trim() }); };
    menu.append(fresh);
    sheet.append(menu);
    const controller = registerMenu(menu, { anchor: returnFocus, align: "end", escapeFocus: () => returnFocus, onClose: () => {
      menu.remove();
      folderMenu = null;
    } });
    folderMenu = { rowID, menu, controller };
    controller.open();
    if (anchor !== returnFocus) menu.firstElementChild?.focus({ preventScroll: true });
  };
  const rowMenu = (row, anchor, host) => {
    if (activeRowMenu?.id === row.id) { activeRowMenu.controller.close(); return; }
    if (folderMenu?.rowID === row.id) { folderMenu.controller.close(); return; }
    const menu = element("div", "shell-menu chat-list-row-menu"); menu.hidden = true; const meta = row, session = getSession(row.id) || {};
    const openMenu = () => {
      host.append(menu);
      const controller = registerMenu(menu, { anchor, align: "end", escapeFocus: () => anchor, onClose: () => {
        menu.remove();
        anchor.setAttribute("aria-expanded", "false");
        if (activeRowMenu?.menu === menu) activeRowMenu = null;
      } });
      controller.open();
      anchor.setAttribute("aria-expanded", "true");
      activeRowMenu = { id: row.id, menu, controller };
    };
    const location = locationAction(row.id, openChatFolder, () => { if (activeRowMenu?.menu === menu) activeRowMenu.controller.close(); });
    if (row.archived) { const restore=element("button","chat-list-menu-action","Unarchive"), del=element("button","chat-list-menu-action alarm","Delete"); restore.type=del.type="button"; restore.onclick=()=>void runTree({action:"restore",id:row.id}); del.onclick=async()=>{if(await requestConfirmation(DELETE_CHAT_QUESTION.say, { ...DELETE_CHAT_QUESTION, detail: scheduleDeleteMessage(row.id, DELETE_CHAT_QUESTION.message), anchor }))try{await onDelete(row.id);refresh();}catch(error){errors.set(row.id,error.message);refresh();}}; menu.append(restore,location,del); openMenu(); return; }
    const [renameLabel, moveLabel, archiveLabel, deleteLabel] = ["Rename", "Add to category…", "Archive", "Delete"];
    const names = new Map((getTree()?.categories || []).map((category) => [category.id, category.name]));
    const pinned = (meta.categories || []).includes("pinned");
    const pin = element("button", "chat-list-menu-action", pinned ? "Unpin" : "Pin");
    pin.onclick = () => void runTree({ action: "category-assign", id: row.id, ...(pinned ? { from: "pinned" } : { to: "pinned" }) });
    const removals = (meta.categories || []).filter((id) => id !== "pinned" && names.has(id)).map((id) => { const out = element("button", "chat-list-menu-action", `Remove from ${names.get(id)}`); out.onclick = () => void runTree({ action: "category-assign", id: row.id, from: id }); return out; });
    const rename = element("button", "chat-list-menu-action", renameLabel); rename.onclick = async () => { const name = await requestText("Rename this chat", "Chat name", rowViews.get(row.id)?.row.name || row.name, { anchor, confirmLabel:"Save" }); if (name) { try { await onRename(row.id, name); refresh(); } catch (error) { errors.set(row.id, error.message); refresh(); } } };
    const moveOne = element("button", "chat-list-menu-action", moveLabel); moveOne.dataset.menuReveal = ""; moveOne.onclick = () => chooseFolder([row.id], moveOne, anchor, row.id);
    const archiveOne=element("button","chat-list-menu-action",archiveLabel); archiveOne.onclick=()=>void runTree({action:"archive",id:row.id});
    const del = element("button", "chat-list-menu-action alarm", deleteLabel); del.onclick = async () => { if (!await requestConfirmation(DELETE_CHAT_QUESTION.say, { ...DELETE_CHAT_QUESTION, detail: scheduleDeleteMessage(row.id, DELETE_CHAT_QUESTION.message), anchor })) return; try { await onDelete(row.id); refresh(); } catch (error) { errors.set(row.id, error.message); refresh(); } };
    for (const button of [rename, pin, moveOne, archiveOne, del, ...removals]) button.type = "button";
    menu.append(rename, pin, moveOne, ...removals, location, element("hr"));
    if (!["running","queued","stopping","paused"].includes(session.run?.status) && !session.pending_approval) menu.append(archiveOne);
    menu.append(del);
    openMenu();
  };

  function createRow(id) {
    const line = element("div", "chats-window-row");
    line.dataset.session = id;
    line.setAttribute("role", "row");
    const check = document.createElement("input");
    check.type = "checkbox";
    check.onclick = (event) => {
      const index = positions.get(id);
      const anchor = event.shiftKey ? positions.get(anchorID) ?? index : index;
      for (let at = Math.min(anchor, index); at <= Math.max(anchor, index); at++) {
        const picked = filtered[at].id;
        if (check.checked) selected.add(picked);
        else selected.delete(picked);
      }
      anchorID = id;
      updateBar();
      renderRows();
    };
    const name = element("button", "chats-window-name");
    name.type = "button";
    name.onclick = () => { closeWindow(); onOpen(id); };
    const folder = element("span", "chats-window-folder");
    const activity = element("span", "chats-window-activity");
    const more = element("button", "chats-window-more", "⋮");
    more.type = "button";
    more.setAttribute("aria-expanded", "false");
    more.onclick = () => rowMenu(view.row, more, line);
    const title = element("div", "chat-list-title");
    title.append(name);
    const view = { line, check, name, title, folder, activity, more, row: null };
    line.append(check, title, folder, activity, more);
    return view;
  }

  function closeOffscreenMenus() {
    const top = list.scrollTop, bottom = top + list.clientHeight;
    for (const [id, entry] of [[activeRowMenu?.id, activeRowMenu], [folderMenu?.rowID, folderMenu]]) {
      if (!id) continue;
      const index = positions.get(id);
      if (index !== undefined && (index + 1) * rowHeight > top && index * rowHeight < bottom) continue;
      const view = rowViews.get(id);
      const hadFocus = entry.menu.contains(document.activeElement) || view?.more === document.activeElement;
      entry.controller.close();
      if (hadFocus) search.focus({ preventScroll: true });
    }
  }

  function renderRows() {
    if (!open) return;
    closeOffscreenMenus();
    const { start, end } = virtualRange(list.scrollTop, list.clientHeight || 360, filtered.length);
    const rows = filtered.slice(start, end);
    const wanted = new Set(rows.map(row => row.id));
    for (const [id, view] of rowViews) {
      if (wanted.has(id)) continue;
      if (view.line.contains(document.activeElement)) search.focus({ preventScroll: true });
      view.line.remove();
      rowViews.delete(id);
    }
    firstSpacer.style.height = `${start * rowHeight}px`;
    lastSpacer.style.height = `${(filtered.length - end) * rowHeight}px`;
    let cursor = firstSpacer.nextElementSibling;
    for (const row of rows) {
      const view = rowViews.get(row.id) || createRow(row.id);
      rowViews.set(row.id, view);
      view.row = row;
      const { line, check, name, folder, activity, more } = view;
      check.checked = selected.has(row.id);
      check.setAttribute("aria-label", `Select ${row.name}`);
      if (name.textContent !== row.name) name.textContent = row.name;
      name.title = row.name;
      patchScheduleRobot(view.title, row.id, run => {
        const entry = getSession(row.id)?.chat?.find(item => item.run_id === run);
        closeWindow();
        onOpen(row.id, entry?.key || "");
      });
      folder.textContent = row.folder || ""; folder.title = row.folder_path || "";
      activity.textContent = activityLabel(row.last_activity);
      more.setAttribute("aria-label", `${row.name} menu`);
      line.title = errors.get(row.id) || "";
      if (line.title) more.setAttribute("aria-description", line.title);
      else more.removeAttribute("aria-description");
      line.classList.toggle("alarm", !!line.title);
      if (line === cursor) cursor = cursor.nextElementSibling;
      else if (line.isConnected && rowsHost.moveBefore) rowsHost.moveBefore(line, cursor);
      else {
        const focus = line.contains(document.activeElement) ? document.activeElement : null;
        rowsHost.insertBefore(line, cursor);
        focus?.focus({ preventScroll: true });
      }
    }
  }
  function renderMessageRows(messages) {
    messageHeading.hidden = messages.length === 0;
    const tree = new Map((getTree()?.chats || []).map((row) => [row.id, row]));
    messageRows.replaceChildren(...messages.map((match) => {
      const meta = tree.get(match.id) || {}, line = element("div", "chats-window-message-row"); line.dataset.session = match.id;
      const blank = element("span"), name = element("button", "chats-window-message-name"); name.type = "button"; name.textContent = `${chatName(getSession(match.id), meta.name || match.name)}${match.archived ? " · archived" : ""}`; name.onclick = () => { closeWindow(); onOpen(match.id, match.entry_key); };
      const snippet = element("span", "chats-window-message-snippet"), text = String(match.line || ""), query = String(match._query || ""), at = text.toLocaleLowerCase().indexOf(query.toLocaleLowerCase());
      if (query && at >= 0) { snippet.append(text.slice(0, at), element("span", "chats-window-message-match", text.slice(at, at + query.length)), text.slice(at + query.length)); } else snippet.textContent = text;
      name.append(snippet); line.append(blank, name, element("span", "chats-window-folder", meta.folder || ""), element("span", "chats-window-activity", activityLabel(meta.last_activity)), element("span")); return line;
    }));
  }
  const closeWindow = () => {
    if (!open) return;
    open = false;
    clearTimeout(searchTimer);
    searchSerial++;
    activeRowMenu?.controller.close();
    folderMenu?.controller.close();
    sheet.hidden = backdrop.hidden = true;
    sheet.setAttribute("aria-hidden", "true");
    document.body.classList.remove("chats-window-open");
    lastFocus?.focus({ preventScroll: true });
    lastFocus = null;
  };
  const openWindow = ({ filter = "" } = {}) => {
    if (!open) {
      lastFocus = document.activeElement;
      open = true;
      scope = filter;
      archived = filter === "archived";
      selected.clear();
      anchorID = "";
      errors.clear();
      messageMatches = [];
      search.value = "";
      sheet.hidden = backdrop.hidden = false;
      sheet.setAttribute("aria-hidden", "false");
      document.body.classList.add("chats-window-open");
      list.scrollTop = 0;
      refresh();
    }
    search.focus({ preventScroll: true });
  };
  const selectTab=(value)=>{archived=value;if(scope==="archived")scope=value?"archived":"";selected.clear();anchorID="";list.scrollTop=0;refresh();}; chatsTab.onclick=()=>selectTab(false); archivedTab.onclick=()=>selectTab(true);
  search.oninput=()=>{list.scrollTop=0;selected.clear();anchorID="";messageMatches=[];refresh();clearTimeout(searchTimer);const query=search.value,serial=++searchSerial;if([...query.trim()].length<2)return;searchTimer=setTimeout(async()=>{try{const answer=await onSearch(query);if(serial!==searchSerial||!open)return;messageMatches=(answer?.matches||[]).map((row)=>({...row,_query:query}));refresh();}catch{if(serial===searchSerial&&open){messageMatches=[];refresh();}}},200);}; list.onscroll=renderRows; close.onclick=closeWindow; backdrop.onclick=closeWindow;
  new ResizeObserver(renderRows).observe(list);
  watchSchedules(() => { reviewSchedules.refresh(); if (open) refresh(); });
  archive.onclick=async()=>{const action=archived?"restore":"archive",ids=[...selected],results=await Promise.allSettled(ids.map((id)=>onTreeAction({action,id})));results.forEach((result,index)=>{const id=ids[index];if(result.status==="fulfilled")selected.delete(id);else errors.set(id,result.reason?.message||String(result.reason));});refresh();}; move.onclick=()=>chooseFolder([...selected],move); remove.onclick=async()=>{ const ids=[...selected]; const jobs=scheduleDeleteCount(ids); const schedules=jobs ? ` ${jobs} ${jobs === 1 ? "schedule will" : "schedules will"} be deleted.` : ""; if(!await requestConfirmation(`Delete ${ids.length} chats?`,{detail:`Memory notes and files stay.${schedules}`,anchor:remove,confirmLabel:"Delete",danger:true}))return; const results=await Promise.allSettled(ids.map((id)=>onDelete(id))); results.forEach((result,index)=>{const id=ids[index];if(result.status==="fulfilled")selected.delete(id);else errors.set(id,result.reason?.message||String(result.reason));}); refresh(); };
  document.addEventListener("keydown", (event) => {
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "k") {
      event.preventDefault();
      openWindow();
    } else if (open && event.key === "Escape") {
      event.preventDefault();
      event.stopImmediatePropagation();
      closeWindow();
    } else if (open && event.key === "Tab" && !event.target.closest?.(".chat-schedule-menu")) {
      const controls = [...sheet.querySelectorAll("button, input")].filter(control => !control.disabled && control.checkVisibility());
      const edge = event.shiftKey ? controls.at(0) : controls.at(-1);
      if (document.activeElement !== edge && sheet.contains(document.activeElement)) return;
      event.preventDefault();
      (event.shiftKey ? controls.at(-1) : controls.at(0))?.focus();
    }
  });
  return { open:openWindow, close:closeWindow, refresh: () => { if (open) refresh(); } };
}
