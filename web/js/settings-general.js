let store, subhead, connectionList, row, text, number, toggle, copyRow, issue, connectionReason, html, attr, errorMarkup, errors;
function useSettingsContext(context) {
  ({ store, subhead, connectionList, row, text, number, toggle, copyRow, issue, connectionReason, html, attr, errorMarkup, errors } = context);
}

function sessions() {
  const connections = connectionList().filter((connection) => !connectionReason(connection));
  const items = Object.values(store.sessions)
    .map((item) => {
      const running = item.run.status !== "idle";
      const key = `session:${item.id}`;
      const connectionOptions = connectionList()
        .map((candidate) => {
          const problem = connectionReason(candidate);
          return `<option value="${attr(candidate.id)}" ${candidate.id === item.connection_id ? "selected" : ""} ${problem ? "disabled" : ""}>${html(candidate.label)}</option>`;
        })
        .join("");
      return `<div class="session-row">
        <input class="session-label" data-session-label="${attr(item.id)}" value="${attr(item.label)}" aria-label="${attr(item.id)} label">
        <select data-session-connection="${attr(item.id)}" aria-label="${attr(item.id)} server" ${running || store.replay ? "disabled" : ""}>${connectionOptions}</select><span class="path" title="${attr(item.workspace)}">${html(item.workspace)}</span>
        <span>${html(item.run.status)}</span>
        <button type="button" data-action="close-session" data-id="${attr(item.id)}" data-confirm="chat ${attr(item.label)}">Close</button>
      </div>${issue(`session.${item.id}`) ? errorMarkup(issue(`session.${item.id}`), `session:${item.id}`) : ""}`;
    })
    .join("");
  const defaultConnection = store.config.agents?.[0]?.b || "";
  const options = connections
    .map((p) => `<option value="${attr(p.id)}" ${p.id === defaultConnection ? "selected" : ""}>${html(p.label)}</option>`)
    .join("");
  return `${items}
    <div class="settings-subhead">New session</div>
    ${row("Label", '<input id="new-session-label" value="new session">')}
    ${row("Connection", `<select id="new-session-connection">${options}</select>`)}
    <button type="button" class="text-action" data-action="new-session" ${options ? "" : "disabled"}>New session</button>
    ${issue("new-session") ? errorMarkup(issue("new-session"), "new-session") : ""}
    `;
}

function tools(active) {
  const toolState = Object.fromEntries((active?.tools || []).map((tool) => [tool.name, tool]));
  const tokenCount = (value) => Number(value || 0).toLocaleString("en-US");
  const head = (name) => {
    const tool = toolState[name] || {};
    return `<div class="tool-setting-head"><code>${name}</code><span class="tool-cost"><span class="tool-cost-primary">${tokenCount(tool.marginal_tokens)} marginal</span><span>schema ${tokenCount(tool.schema_tokens)}</span></span></div>${errors.get(`tools.${name}`) ? errorMarkup(errors.get(`tools.${name}`), `tool:${name}`) : ""}`;
  };
  const cfg = store.config;
  const availability = active
    ? `<div class="settings-subhead">Current session</div>${active.tools.map((tool) => row(tool.name, `<span class="session-tool-control"><span class="number">${tool.calls || 0} calls</span><button class="switch ${tool.enabled ? "on" : ""}" type="button" data-action="session-tool-toggle" data-id="${attr(tool.name)}" data-enabled="${tool.enabled}" aria-label="Toggle ${attr(tool.name)}" title="Toggle ${attr(tool.name)}" aria-pressed="${tool.enabled}"></button></span>`)).join("")}`
    : '<p class="settings-note">No active session.</p>';
  const blockTokens = active?.budget?.categories?.tools;
  const block = row("Enabled tools block", `<span class="number">${blockTokens == null ? "not measured" : `${tokenCount(blockTokens)} tokens`}</span>`);
  return `${availability}<div class="settings-subhead">Configuration and request cost</div>${block}
    ${head("read_file")}
	<div class="settings-subhead">Attachment ingest</div>
    ${head("list_dir")}
    ${text("tools.list_dir.ignore", "ignore", (cfg.tools?.list_dir?.ignore || []).join(", "), "list")}
    ${head("write_file")}${head("edit_file")}
    ${head("search")}
    ${head("shell")}
    ${text("shell.deny", "deny", (cfg.shell?.deny || []).join(", "), "list")}
    ${head("remember")}${head("recall")}${head("fetch_url")}${head("web_search")}${head("run_script")}${head("call_service")}${limits(active)}`;
}

function memory(active) {
  const value = (active?.memory_content || "")
    .split(/\r?\n/)
    .slice(0, 200)
    .join("\n");
  return `${toggle("memory.enabled", "Enabled", store.config.memory?.enabled)}
    ${text("memory.dir", "directory", store.config.memory?.dir || "", "text")}
    ${copyRow("file", active?.memory_path || "")}
    <pre class="memory-content">${html(value || "No notes for this folder.")}</pre>`;
}

function limits(active, tool) {
 const connection=connectionList().find(c=>c.id===active?.connection_id);
 const window=Number(active?.budget?.n_ctx || connection?.context?.n_ctx || connection?.capabilities?.n_ctx || 0);
 const fields=[
 ["read_file","tools.read_file.default_limit","Read file · default bytes",16384,true],
 ["read_file","tools.read_file.max_limit","Read file · most bytes per call",65536,true],
 ["list_dir","tools.list_dir.max_entries","List folder · most entries",300,true],
 ["search","tools.grep.max_matches","Search · most matches",50,true],
 ["shell","shell.max_output_lines_head","Shell · first lines kept",60,true],
 ["shell","shell.max_output_lines_tail","Shell · last lines kept",40,true],
 ["attachments","tools.attachments.max_bytes","Attachments · most bytes",268435456,false],
 ["search","tools.grep.max_line_chars","Search · most characters per line",200,false],
 ["memory","memory.max_tokens","Memory · most tokens",16384,false]
 ];
 const displayed = fields.filter(([owner]) => !tool || tool === owner);
 if (!displayed.length) return "";
 return displayed.map(([,path,label,base,dynamic])=>{
 const saved=path.split('.').reduce((value,key)=>value?.[key],store.config),automatic = saved == null || Number(saved) === base;
 const computed = dynamic ? Math.floor(base * Math.max(1, window / 32768)) : base;
 return number(path,label,automatic?'':saved??base,'1',false,automatic ? computed.toLocaleString("en-US") : "", false, "automatic:"+base);
 }).join('');
}

export function renderGeneralPage(page, active, pageContext, tool) {
  useSettingsContext(pageContext);
  return ({ sessions, tools, memory, limits })[page]?.(active, tool) || "";
}
import { actionTable } from "./settings-action-table.js";

export const generalActions = actionTable([
  "setting-menu-toggle", "error-details", "close-error-details", "close",
  "settings-section", "settings-save", "config-toggle",
  "config-choice", "copy",
]);
