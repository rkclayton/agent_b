let store, armed, workspaceState, operatorFileState, row, subhead, number, currentValue, html, attr, errors, errorMarkup, browserDataBytes, browserDataConfirm;
function useSettingsContext(context) {
  ({ store, armed, workspaceState, operatorFileState, row, subhead, number, currentValue, html, attr, errors, errorMarkup, browserDataBytes, browserDataConfirm } = context);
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
	const bytes=Number(operatorFileState.attachment_bytes||0).toLocaleString("en-US");
	const files=Number(operatorFileState.attachment_files||0);
	const emptyKey="operator-attachments:empty";
	const dir=store.sessions[store.active]?.workspace||store.config.workspace||"";
	const found=operatorFileState.instruction_found||[];
	const adoptable=!found.includes("AGENT_B.md")&&found.some((name)=>name==="AGENTS.md"||name==="CLAUDE.md");
	const adopt=adoptable?`${subhead("Adopt repository instructions")}
		<label class="settings-check warning"><input id="adopt-instruction-cleanup" type="checkbox"> Also remove AGENTS.md / CLAUDE.md</label>
		<button type="button" data-action="adopt-instructions" data-id="${attr(dir)}">Adopt</button>`:"";
	const chatCount=Object.keys(store.sessions||{}).length, deleteError=errors.get("chat_root");
	const browserData=browserDataBytes==null?"":row("browser data",`<span class="settings-actions browser-data-actions">${browserDataConfirm?'<span>Clear browser data?</span><button type="button" class="alarm" data-action="browser-data-clear">Clear</button><button type="button" data-action="browser-data-cancel">Cancel</button>':browserDataBytes===0?'<span class="account-status">empty</span>':`<span class="mono account-status">${Math.ceil(browserDataBytes/1048576)} MB</span><button type="button" data-action="browser-data-ask">Clear</button>`}</span>`);
	return `${subhead("On this PC")}${deleteError?errorMarkup(deleteError,"group:chat_root","settings-group-error field-error"):""}
		${row("chats",`<span class="account-status">${chatCount}</span><button type="button" class="delete-all-chats" data-action="delete-all-chats" ${chatCount?"":"disabled"}>Delete all chats</button>`)}
		${row("attachments",`<span class="path" title="${attr(operatorFileState.attachments_path||"")}">${files} files · ${bytes} bytes</span><button type="button" data-action="empty-operator-attachments" data-confirm="${attr(files)} attached files" ${files?"":"disabled"}>Empty</button>`)}
		${browserData}
		${number("operator_files.log_retention_days","log retention (days)",store.config.operator_files?.log_retention_days||30,"1",false,"",false,"number")}
		${adopt}`;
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
