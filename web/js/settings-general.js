let store, subhead, armed, connectionList, row, text, number, toggle, copyRow, issue, connectionReason, html, attr, errorMarkup, errors;
function useSettingsContext(context) {
  ({ store, subhead, armed, connectionList, row, text, number, toggle, copyRow, issue, connectionReason, html, attr, errorMarkup, errors } = context);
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
    ${row("label", '<input id="new-session-label" value="new session">')}
    ${row("connection", `<select id="new-session-connection">${options}</select>`)}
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
  const block = row("enabled tools block", `<span class="number">${blockTokens == null ? "not measured" : `${tokenCount(blockTokens)} tokens`}</span>`);
  return `${availability}<div class="settings-subhead">Configuration and request cost</div>${block}
    ${head("read_file")}
	<div class="settings-subhead">Attachment ingest</div>
    ${head("list_dir")}
    ${text("tools.list_dir.ignore", "ignore", (cfg.tools?.list_dir?.ignore || []).join(", "), "list")}
    ${head("write_file")}${head("edit_file")}
    ${head("search")}
    ${head("shell")}
	${text("tools.shell.operator_commands", "Run as you commands", (cfg.tools?.shell?.operator_commands || []).join(", "), "list")}
    ${text("shell.deny", "deny", (cfg.shell?.deny || []).join(", "), "list")}
    ${head("remember")}${head("recall")}${head("fetch_url")}${head("web_search")}${head("run_script")}${head("call_service")}${limits(active)}`;
}

function memory(active) {
  const value = (active?.memory_content || "")
    .split(/\r?\n/)
    .slice(0, 200)
    .join("\n");
  return `${toggle("memory.enabled", "enabled", store.config.memory?.enabled)}
    ${text("memory.dir", "directory", store.config.memory?.dir || "", "text")}
    ${copyRow("file", active?.memory_path || "")}
    <pre class="memory-content">${html(value || "No notes for this folder.")}</pre>`;
}

function limits(active) {
 const connection=connectionList().find(c=>c.id===active?.connection_id);
 const window=Number(active?.budget?.n_ctx || connection?.context?.n_ctx || connection?.capabilities?.n_ctx || 0);
 const fields=[
 ["tools.read_file.default_limit","default bytes",16384,true],
 ["tools.read_file.max_limit","max bytes per call",65536,true],
 ["tools.list_dir.max_entries","max entries",300,true],
 ["tools.grep.max_matches","max matches",50,true],
 ["shell.max_output_lines_head","head lines",60,true],
 ["shell.max_output_lines_tail","tail lines",40,true],
 ["tools.attachments.max_bytes","max upload bytes",268435456,false],
 ["tools.grep.max_line_chars","max line chars",200,false],
 ["shell.timeout_s","timeout",60,false],
 ["shell.max_timeout_s","max timeout",600,false],
 ["memory.max_tokens","max tokens",16384,false]
 ];
 return `${subhead("Tool limits")}<div data-general-advanced>`+fields.map(([path,label,base,dynamic])=>{
 const saved=path.split('.').reduce((value,key)=>value?.[key],store.config),automatic=dynamic&&(!saved||Number(saved)===base);
 const computed=Math.floor(base*Math.max(1,window/32768));
 return number(path,label,automatic?'':saved??base,'1',false,dynamic?'blank: automatic ('+computed+' at this context)':'',false,dynamic?'automatic:'+base:'number');
 }).join('')+'</div>';
}

export function renderGeneralPage(page, active, pageContext) {
  useSettingsContext(pageContext);
  return ({ sessions, tools, memory, limits })[page]?.(active) || "";
}
import { actionTable } from "./settings-action-table.js";

export const generalActions = actionTable([
  "setting-menu-toggle", "error-details", "close-error-details", "close",
  "save-setting", "settings-section", "save-settings", "config-toggle",
  "config-choice", "copy",
]);
