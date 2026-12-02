let store, workspaceState, operatorFileState, subhead, html, attr, errors, errorMarkup, browserDataBytes, storageUsage, storageDeleteResult, drafts;
function useSettingsContext(context) {
  ({ store, workspaceState, operatorFileState, subhead, html, attr, errors, errorMarkup, browserDataBytes, storageUsage, storageDeleteResult, drafts } = context);
}

function folders() {
	const directories = workspaceState.length ? workspaceState.map((item) => {
		const policyKey=`policy:${item.dir}`; const policy=item.policy;
		return `<div class="session-row workspace-row"><span class="path" title="${attr(item.dir)}">${html(item.dir)}</span><span>${item.memory_count} memory ${item.memory_count===1?"entry":"entries"}</span><span>${html(relativeDate(item.last_used))}</span></div>
		${policy ? `<div class="session-row workspace-policy-row"><span class="path" title="${attr(policy.path)}">${html(policy.path)}</span><code title="${attr(policy.hash)}">${html((policy.hash||"").slice(0,12))}</code><span>${html(policy.approved_at||"not approved")}</span><button type="button" data-action="revoke-workspace-policy" data-id="${attr(item.dir)}" data-confirm="the approval for ${attr(policy.path)}" ${policy.approved?"":"disabled"}>Revoke</button></div>`:""}`;
	}).join("") : '<p class="settings-note">No folders yet</p>';
	return `${subhead("Known folders")}${errors.get("workspace") ? errorMarkup(errors.get("workspace"), "group:workspace") : ""}${directories}`;
}

function operatorFilesFolder() {
  const bytes = (value) => Number.isSafeInteger(value) ? `${value.toLocaleString("en-US")} bytes` : "—";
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
  return `${subhead("On this PC")}${errorsShown}${storageDeleteResult ? `<p role="status">${html(storageDeleteResult)}</p>` : ""}
    <table class="storage-table">
      <thead><tr><th>What</th><th>Size</th><th>Keep</th><th></th></tr></thead>
      <tbody>
        <tr><th scope="row">Chats</th><td>${chatCount} · ${bytes(storageUsage?.chat_bytes)}</td><td></td><td><button type="button" class="delete-all-chats" data-action="delete-all-chats" data-confirm="all chats" ${chatCount ? "" : "disabled"}>Delete all</button></td></tr>
        <tr><th scope="row">Attachments</th><td>${bytes(operatorFileState.attachment_bytes)}</td><td></td><td><button type="button" data-action="empty-operator-attachments" data-confirm="${files} attached files" ${files ? "" : "disabled"}>Empty</button></td></tr>
        <tr><th scope="row">Browser data</th><td>${browserDataBytes === 0 ? "empty" : bytes(browserDataBytes)}${browserError}</td><td></td><td>${browserAction}</td></tr>
        <tr><th scope="row">Logs</th><td>${bytes(storageUsage?.log_bytes)}</td><td><input class="setting-input number" type="number" step="1" data-path="${retentionPath}" data-kind="number" value="${attr(retention)}" aria-label="Log retention in days"> days${errors.get(retentionPath) ? errorMarkup(errors.get(retentionPath), "storage:retention") : ""}</td><td></td></tr>
      </tbody>
    </table>${adopt}`;
}

function relativeDate(value) { if(!value)return "never"; const date=new Date(value); return Number.isNaN(date.valueOf())?value:date.toLocaleString(); }


export function renderWorkspacePage(page, context) {
  useSettingsContext(context);
  return page === "storage" ? operatorFilesFolder() : folders();
}
import { actionTable } from "./settings-action-table.js";

export const workspaceActions = actionTable([
  "revoke-workspace-policy", "empty-operator-attachments", "adopt-instructions",
]);
