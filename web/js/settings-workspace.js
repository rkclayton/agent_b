let store, workspaceState, operatorFileState, subhead, html, attr, errors, errorMarkup, browserDataBytes, storageUsage, storageDeleteResult, drafts;
function useSettingsContext(context) {
  ({ store, workspaceState, operatorFileState, subhead, html, attr, errors, errorMarkup, browserDataBytes, storageUsage, storageDeleteResult, drafts } = context);
}

let childFolder = null;
export function setChildFolder(value) { childFolder = value; }
function folders() {
	const directories = workspaceState.length ? workspaceState.map((item) => {
		return `<div class="session-row workspace-row"><span class="path" title="${attr(item.dir)}">${html(item.dir)}</span><span>${item.memory_count} memory ${item.memory_count===1?"entry":"entries"}</span><span>${html(relativeDate(item.last_used))}</span></div>`;
	}).join("") : '<p class="settings-note">No folders yet</p>';
	const active = store.selection?.session_id || "";
  const children = childFolder?.id === active && childFolder.children?.length
    ? `<details><summary>Child folders</summary><ul>${childFolder.children.map(name => `<li>${html(name)}</li>`).join("")}</ul>${childFolder.more ? "<span>First 100 folders</span>" : ""}</details>` : "";
  const form = childFolder && childFolder.id === active ? childFolder.path
    ? `<p role="status">Created ${html(childFolder.path)}</p>`
    : `<div class="workspace-child-form"><label>Parent <span class="path">${html(childFolder.parent)}</span></label>
       <label>Name <input id="workspace-child-name" autocomplete="off" maxlength="255"></label>
       <button type="button" data-action="create-child-folder">Create</button><button type="button" data-action="cancel-child-folder">Cancel</button></div>` : "";
  return `${subhead("Workspace history")}<button type="button" data-action="add-child-folder">Add folder</button>${form}${children}${errors.get("workspace") ? errorMarkup(errors.get("workspace"), "storage:folder") : ""}${directories}`;
}

function operatorFilesFolder() {
  const bytes = value => {
    if (!Number.isSafeInteger(value)) return "—";
    if (value === 0) return "0 KB";
    const unit = value >= 1073741824 ? [1073741824, "GB"] : value >= 1048576 ? [1048576, "MB"] : [1024, "KB"];
    return `${Math.max(.1, value / unit[0]).toLocaleString("en-US", { maximumFractionDigits: 1 })} ${unit[1]}`;
  };
  const files = Number(operatorFileState.attachment_files || 0);
  const dir = store.sessions[store.active]?.workspace || store.config.workspace || "";
  const found = operatorFileState.instruction_found || [];
  const adoptable = !found.includes("AGENT_B.md") && found.some((name) => name === "AGENTS.md" || name === "CLAUDE.md");
  const adopt = adoptable ? `${subhead("Adopt repository instructions")}
    <label class="settings-check warning"><input id="adopt-instruction-cleanup" type="checkbox"> Also remove AGENTS.md / CLAUDE.md</label>
    <button type="button" data-action="adopt-instructions" data-id="${attr(dir)}">Adopt</button>` : "";
  const chatCount = Object.keys(store.sessions || {}).length;
  const retentionPath = "operator_files.log_retention_days";
  const retention = drafts?.get(retentionPath) ?? store.config.operator_files?.log_retention_days ?? 30;
  const errorsShown = ["chat_root", "storage", "workspace"]
    .map((key) => errors.get(key) ? errorMarkup(errors.get(key), `storage:${key}`) : "").join("");
  const browserMessage = errors.get("browser-data");
  const browserError = browserMessage ? errorMarkup(browserMessage, "storage:browser-data") : "";
  const browserAction = browserDataBytes > 0 ? '<button type="button" data-action="browser-data-clear" data-confirm="browser data">Clear</button>' : "";
  const retained = Number.isSafeInteger(storageUsage?.retained_install_limit_bytes) ? `
        <tr class="retained-row"><th scope="row">Retained results</th><td>${bytes(storageUsage.retained_result_bytes)} / ${bytes(storageUsage.retained_install_limit_bytes)}<details><summary>Limits</summary><div>Per result · ${bytes(storageUsage.retained_result_limit_bytes)}</div><div>Per chat · ${bytes(storageUsage.retained_chat_limit_bytes)}</div><div>Keep · ${storageUsage.retained_result_days} days</div></details></td><td></td><td></td></tr>` : "";
  return `${subhead("On this PC")}${errorsShown}${storageDeleteResult ? `<p role="status">${html(storageDeleteResult)}</p>` : ""}
    <table class="storage-table">
      <thead><tr><th>What</th><th>Size</th><th>Keep</th><th></th></tr></thead>
      <tbody>
        <tr><th scope="row">Chats</th><td>${chatCount} · ${bytes(storageUsage?.chat_bytes)}</td><td></td><td><button type="button" class="delete-all-chats" data-action="delete-all-chats" data-confirm="all chats" ${chatCount ? "" : "disabled"}>Delete all</button></td></tr>
        ${retained}
        <tr><th scope="row">Attachments</th><td>${bytes(operatorFileState.attachment_bytes)}</td><td></td><td><button type="button" data-action="empty-operator-attachments" data-confirm="${files} attached files" ${files ? "" : "disabled"}>Empty</button></td></tr>
        <tr><th scope="row">Browser data</th><td>${browserDataBytes === 0 ? "empty" : bytes(browserDataBytes)}${browserError}</td><td></td><td>${browserAction}</td></tr>
        <tr><th scope="row">Logs</th><td>${bytes(storageUsage?.log_bytes)}</td><td><input class="setting-input number" type="number" step="1" data-path="${retentionPath}" data-kind="number" value="${attr(retention)}" aria-label="Log retention in days"> days${errors.get(retentionPath) ? errorMarkup(errors.get(retentionPath), "storage:retention") : ""}</td><td></td></tr>
      </tbody>
    </table>${adopt}`;
}

function relativeDate(value) { if(!value)return "never"; const date=new Date(value); return Number.isNaN(date.valueOf())?value:date.toLocaleString(); }


export function renderWorkspacePage(context) {
  useSettingsContext(context);
  return operatorFilesFolder() + folders();
}
import { actionTable } from "./settings-action-table.js";

export const workspaceActions = actionTable([
  "empty-operator-attachments", "adopt-instructions", "add-child-folder", "cancel-child-folder", "create-child-folder",
]);
