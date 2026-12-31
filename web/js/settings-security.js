import { folderKey } from "./folder-path.js";
import { patternGroup, patternListRow } from "./settings-pattern.js";

let brokerStatus = {};
let brokerMessage = "";
let brokerAlarm = false;
let credentialList = [];
let credentialMessage = "";
let credentialAlarm = false;
let credentialErrorField = "";
let credentialAdvanced = false;
let credentialDevice = {};
let credentialProvider = "entra";
let credentialKind = "";
let credentialEditName = "";
let credentialScheme = "bearer";
let store, drafts, errors, standingGrants, grantKindFilter, connectionList, row, subhead, text, toggle, copyRow, connectionReason, html, attr, approvalChoices;
function useSettingsContext(context) {
  brokerStatus = context.brokerStatus || {};
  brokerMessage = context.brokerMessage || "";
  brokerAlarm = !!context.brokerAlarm;
  credentialList = context.credentialList || [];
  credentialMessage = context.credentialMessage || "";
  credentialAlarm = !!context.credentialAlarm;
  credentialErrorField = context.credentialErrorField || "";
  credentialAdvanced = context.advancedConnections?.has("credential") || false;
  credentialDevice = context.credentialDevice || {};
  credentialProvider = context.credentialProvider === "google" ? "google" : "entra";
  credentialKind = context.credentialKind || "";
  credentialEditName = context.credentialEditName || "";
  credentialScheme = context.actionDrafts?.get("credential-scheme") || "bearer";
  ({store, drafts, errors, standingGrants = [], grantKindFilter = "all", connectionList, row, subhead, text, toggle, copyRow, connectionReason, html, attr, approvalChoices} = context);
}

function shell(page, context) {
	const askUntrustedOperator = context.currentValue("shell.ask_untrusted_operator", store.config.shell?.ask_untrusted_operator !== false);
	const untrustedOperatorLabel = "Ask after reading web pages or files from outside";
	const trustedFolders = Array.isArray(store.config.shell?.trusted_folders) ? store.config.shell.trusted_folders : [];
  const folderEditor = (path, uses, added) => `<tr><td><input id="trusted-folder-path" aria-label="Allowed directory" value="${attr(path)}"></td><td>${uses}</td><td>${added}</td><td><button type="button" data-action="trusted-folder-save">Save</button><button type="button" data-action="trusted-folder-cancel">Cancel</button></td></tr>`;
  const folderRows = new Map((context.registeredFolders || []).map((entry) => [folderKey(entry.repo), { registered: entry }]));
  for (const trusted of trustedFolders) {
    const key = folderKey(trusted.path);
    folderRows.set(key, { ...folderRows.get(key), trusted });
  }
  const accessRows = [...folderRows.values()].map(({ registered, trusted }, index) => {
    const path = registered?.repo || trusted.path;
    const exactMapping = trusted?.mapped_path && trusted.mapped_target === path;
    const label = exactMapping ? trusted.mapped_path : path;
    const mapping = trusted?.mapped_path ? ` <span class="allowed-directory-mapping">${exactMapping ? "" : html(trusted.mapped_path) + " "}${html(trusted.mapped_target)}</span>` : "";
    const uses = [registered && (registered.missing ? "Chat picker (unavailable)" : "Chat picker"), trusted && "Folder access"].filter(Boolean).join(" · ");
    const added = trusted ? `${html((trusted.added_at || "").slice(0, 10))} · ${trusted.source === "card" ? "card" : "Settings"}` : "—";
    if (trusted && context.trustedFolderEditor === trusted.path) return folderEditor(trusted.path, uses, added);
    const valid = /^(?:[a-z]:[\\/]|\\\\|\/)/i.test(path);
    const editAccess = trusted ? `<button type="button" data-action="trusted-folder-change" data-id="${attr(trusted.path)}">Edit folder access</button><button type="button" data-action="trusted-folder-delete" data-id="${attr(trusted.path)}" data-confirm="folder access">Revoke folder access</button>` : "";
    const removeRegistration = registered ? `<button type="button" data-action="registered-folder-remove" data-id="${attr(path)}" ${store.replay ? "disabled" : ""}>Remove from chat picker</button>` : "";
    return `<tr><td><span id="trusted-folder-${index}" class="allowed-directory-path" title="${attr(path)}">${html(label)}${mapping}</span>${valid ? "" : '<span class="allowed-directory-invalid">not a path</span>'}</td><td>${uses}</td><td>${added}</td><td class="folder-access-actions">${editAccess}${removeRegistration}</td></tr>`;
  }).join("");
  const newFolder = context.trustedFolderEditor === "" ? folderEditor("", "Folder access", "—") : "";
  // item 34g: experimental, off unless he turns it on
  const quickCheck = context.currentValue("shell.quick_check_untrusted", !!store.config.shell?.quick_check_untrusted);
  const quickCheckTip = "Makes one extra model call before each approval prompt that follows untrusted content, to check the command against what you asked for. Fewer prompts while on; more load on the model.";
  const contained=store.containedPermissions||{};
  const containedSelected=context.pendingValue("contained-mode",!!contained.enabled);
  const start = contained.start || "ask";
  const lock = (locked) => locked ? "🔒 " : "";
  const askLogin = !!store.config.credentials?.ask_before_use;
  const parts = {
	permissions: () => patternGroup("Asking", `
	${row("New chats start on", `<span class="setting-value">${lock(contained.policy_start || contained.locked)}${html(start[0].toUpperCase() + start.slice(1))}</span>`)}
    ${contained.windows ? row(`${lock(contained.policy_contained)}Contained mode`, `<button type="button" role="switch" aria-label="Contained mode" aria-checked="${containedSelected}" class="switch ${containedSelected?"on":""}" data-action="contained-toggle" ${contained.policy_contained?"disabled":""}></button>${contained.unavailable?`<span class="control-note">${html(contained.unavailable)}</span>`:""}`) : ""}
	${approvalChoices(store.config.approval?.mode)}
	${toggle("approval.confirm_on_phone", "Confirm on my phone with fingerprint", !!store.config.approval?.confirm_on_phone)}
	${row(untrustedOperatorLabel, `<button type="button" role="switch" aria-label="${attr(untrustedOperatorLabel)}" aria-checked="${askUntrustedOperator}" class="switch ${askUntrustedOperator ? "on" : ""}" data-action="untrusted-operator-toggle"></button>`)}
	${errors.get("shell.ask_untrusted_operator") ? `<p role="status" class="settings-feedback alarm">${html(errors.get("shell.ask_untrusted_operator"))}</p>` : ""}
	${toggle("credentials.ask_before_use", "Ask before using a stored login", askLogin)}
	${askLogin ? row("Ask again after", `<input class="setting-input number" type="number" min="0" step="1" aria-label="Ask again after hours" data-path="credentials.idle_hours" data-kind="number" value="${attr(store.config.credentials?.idle_hours ?? 4)}"><span class="control-note">hours · 0 = never</span>`, "ask-again") : ""}
	`) + patternGroup("Folder access (includes subfolders)", `
	${accessRows || newFolder ? `<table class="allowed-directories"><thead><tr><th>Folder</th><th>Use</th><th>Added</th><th></th></tr></thead><tbody>${accessRows}${newFolder}</tbody></table>` : ""}
	${!accessRows && !newFolder ? '<p class="settings-pattern-empty">No folders</p>' : ""}
	${errors.get("registered_folders") ? `<p role="status" class="settings-feedback alarm">${html(errors.get("registered_folders"))}</p>` : ""}
	${errors.get("shell.trusted_folders") ? `<p class="settings-feedback alarm">${html(errors.get("shell.trusted_folders"))}</p>` : ""}
	`, `<button type="button" data-action="trusted-folder-add" ${context.trustedFolderEditor != null ? "disabled" : ""}>Add folder</button>`) + standingGrantRows(),
  phone: () => brokerRows(context),
	credentials: () => credentialRows(context.credentialQuery || "") + connectors(context),
	advanced: () => patternGroup("Experimental",`
	${row("Quick check", `<button type="button" role="switch" aria-checked="${quickCheck}" aria-label="Quick check before confirmations" aria-describedby="quick-check-tip" class="switch ${quickCheck ? "on" : ""}" data-action="config-toggle" data-path="shell.quick_check_untrusted" data-value="${!quickCheck}"><span></span></button><span class="setting-tip" tabindex="0" role="note" id="quick-check-tip" aria-label="${attr(quickCheckTip)}" data-tip="${attr(quickCheckTip)}">ⓘ</span>`)}
	${mergeSummariesRow(context)}`),
  };
  return parts[page]?.() || "";
}

function mergeSummariesRow(context) {
  const path = "context.merge_summaries_after";
  const enabled = Number(context.currentValue(path, context.store.config.context?.merge_summaries_after ?? 0)) > 0;
  return context.row("Merge old summaries", `<button type="button" role="switch" aria-checked="${enabled}" aria-label="Merge old summaries" aria-describedby="merge-summaries-note" class="switch ${enabled ? "on" : ""}" data-action="config-toggle" data-path="${path}" data-kind="number" data-value="${enabled ? 0 : 10}"></button><span id="merge-summaries-note" class="control-note">When a long chat has ten summaries, the six oldest become one.</span>`);
}

// TRUSTED MANAGEMENT, in the one place the operator already trusts. A
// credential is typed here and nowhere else: not in a chat, not by the model, not from
// the phone. What is listed is the name, where it may go, how it is sent and when it was
// stored — never the value, which this page cannot read back either.
function credentialRows(query) {
  const entries = Array.isArray(credentialList) ? credentialList : [];
  const term = query.trim().toLowerCase();
  const matches = term ? entries.filter(entry => entry.name.toLowerCase().includes(term)) : entries;
  const listed = matches.map((entry) => {
    const signIn = entry.kind === "entra" || entry.kind === "google";
    const kind = signIn ? "Sign-in" : "Key";
    const usedBy = Object.entries(store.config?.services || {}).filter(([, item]) => item.auth === `${entry.kind === "key" ? "stored" : entry.kind}:${entry.name}`).map(([name]) => name).sort();
    const provider = entry.kind === "google" ? "Google" : "Microsoft";
    const origins = entry.microsoft ? "Graph · Azure · Exchange Online" : (entry.origins || [entry.origin]).join(" · ");
    const state = signIn ? entry.account ? "Signed in" : "Sign-in needed" : "Saved";
    const action = (verb, label) => `<button type="button" data-action="credential-${verb}" data-id="${attr(entry.name)}">${label}</button>`;
    const device = entry.kind === "entra" && credentialDevice.name === entry.name && credentialDevice.user_code
      ? `<a href="${attr(credentialDevice.verification_url)}" target="_blank" rel="noreferrer">${html(credentialDevice.user_code)}</a>` : "";
    const detail = [kind, signIn ? provider : "", origins, usedBy.length ? `Used by: ${usedBy.join(", ")}` : ""].filter(Boolean).map(html).join(" · ");
    const actions = `<span class="settings-pattern-chip ${signIn && !entry.account ? "warning" : ""}" title="${attr(entry.account || "")}">${state}</span>${signIn ? action("sign-in", entry.account ? "Switch account" : "Sign in with browser") : ""}${entry.kind === "entra" ? action("device-code", "Use a device code") : ""}${entry.account ? action("sign-out", "Sign out") : ""}${credentialKind ? "" : action("edit", "Edit")}${action("remove", "Remove")}${device}`;
    return patternListRow(html(entry.name),detail,actions,`data-credential-name="${attr(entry.name)}"`);
  }).join("");
  const header = `<div class="settings-pattern-list-actions">${entries.length ? `<form data-credential-search><input id="credential-search" aria-label="Find by name" placeholder="Find by name" type="search" maxlength="128" value="${attr(query)}"><button type="submit">Search</button></form>` : ""}${credentialKind ? "" : '<button type="button" data-action="credential-open-add">Add a key or sign-in</button>'}</div>`;
  return `<div id="credential-settings">${patternGroup("Keys and sign-ins",`${listed || (term ? '<p class="settings-pattern-empty" role="status">No matching keys or sign-ins.</p>' : '<p class="settings-pattern-empty">No keys or sign-ins</p>')}
  ${credentialKind ? credentialForm() : ""}
  ${credentialDevice.authorization_url ? `<a href="${attr(credentialDevice.authorization_url)}" target="_blank" rel="noopener noreferrer">Open sign-in</a>` : ""}
  ${credentialErrorField ? "" : feedback(credentialMessage, credentialAlarm)}`,header)}</div>`;
}

const connectorKinds = { mcp: "Connector (MCP)", http: "Web API" };
function connectors({ connectorEditor, connectorBusy, actionDrafts }) {
  const services = store.config?.services || {};
  const form = connectorEditor;
  const service = services[form?.name] || {};
  const selectedKind = actionDrafts?.get("connector-kind") || service.kind || (form?.name ? "http" : "mcp");
  const disabled = connectorBusy ? "disabled" : "";
  const editorOpen = form ? "disabled" : disabled;
  const authLabel = (auth) => {
    const named = /^(?:stored|entra|google):(.+)$/.exec(auth || "");
    return named ? named[1] : auth && auth !== "none" ? "Configured" : "None";
  };
  const rows = Object.entries(services).sort(([left], [right]) => left.localeCompare(right)).map(([name, item]) => patternListRow(html(name),`${connectorKinds[item.kind || "http"] || html(item.kind)} · <span class="connection-url">${html(item.base_url)}</span> · ${html(authLabel(item.auth))}`,`<button type="button" data-action="connector-edit" data-id="${attr(name)}" ${editorOpen}>Edit</button><button type="button" data-action="connector-remove" data-id="${attr(name)}" data-confirm="connector ${attr(name)}" ${editorOpen}>Remove</button>`)).join("");
  const list = rows || '<p class="settings-pattern-empty">No connectors configured.</p>';
  const add = `<button type="button" data-action="connector-add" ${editorOpen}>Add</button>`;
  if (!form) return patternGroup("Connectors",list+feedback(errors.get("services"),true),add);
  const field = (key, label, value, readonly = false) => `<label>${label}<input id="connector-${key}" value="${attr(value)}" ${readonly ? "readonly" : ""}></label>`;
  let selectedAuth = service.auth || "none";
  const authOptions = new Map([["none", "None"]]);
  for (const entry of credentialList) {
    const kind = entry.kind === "key" ? "stored" : entry.kind;
    authOptions.set(`${kind}:${entry.name}`, entry.name);
  }
  if (!authOptions.has(selectedAuth)) {
    selectedAuth = "current";
    authOptions.set(selectedAuth, "(keep current)");
  }
  const option = (value, label, selected) => `<option value="${attr(value)}" ${value === selected ? "selected" : ""}>${html(label)}</option>`;
  return patternGroup("Connectors",list + `<div class="credential-form">
    ${field("name", "Name", form.name, !!form.name)}
    <label>Kind<select id="connector-kind">${["mcp", "http"].map((kind) => option(kind, connectorKinds[kind], selectedKind)).join("")}</select></label>
    ${field("url", "Address", service.base_url || "")}
    <label>Signs in with<select id="connector-auth">${[...authOptions].map(([value, label]) => option(value, label, selectedAuth)).join("")}</select></label>
    ${selectedKind === "http" ? `<h4>Advanced</h4>` + field("methods", "HTTP methods", (service.allowed_methods || []).join(", ")) + field("headers", "Extra request headers", (service.allowed_headers || []).join(", ")) : ""}
    <div class="settings-actions"><button type="button" data-action="connector-save" ${disabled}>Save</button><button type="button" data-action="connector-cancel" ${disabled}>Cancel</button></div>
    ${feedback(form.error, true)}
  </div>`,add);
}

function credentialForm() {
  const invalid = (field) => credentialErrorField === field ? ' aria-invalid="true" aria-describedby="credential-input-error"' : "";
  const error = (field) => credentialErrorField === field ? `<span class="alarm credential-field-note" role="alert" id="credential-input-error">${html(credentialMessage)}</span>` : "";
  const input = (id, label, field, type = "text", value = "", last = false) => `<label>${label}<input id="${id}" type="${type}" autocomplete="${type === "password" ? "new-password" : "off"}" spellcheck="false" value="${attr(value)}"${field === "name" && credentialEditName && credentialKind !== "key" ? " readonly" : ""}${invalid(field)}${last ? " data-credential-last" : ""}>${error(field)}</label>`;
  const addresses = (id, placeholder) => `<label>Websites it works on<textarea rows="2" id="${id}" placeholder="${placeholder}" spellcheck="false"${invalid("origin")}></textarea>${error("origin")}</label>`;
  const save = (action, words = "Save") => `<div class="settings-actions"><button type="button" data-action="${action}">${words}</button><button type="button" data-action="credential-cancel-add">Cancel</button></div>`;
  const advance = (content) => `<details class="settings-advanced" data-settings-advanced="credential" ${["header", "tenant", "client_id", "scopes"].includes(credentialErrorField) || credentialAdvanced ? "open" : ""}><summary>Microsoft application details</summary>${content}</details>`;
  const option = (value, label) => `<option value="${value}"${credentialKind === value ? " selected" : ""}>${label}</option>`;
  let fields = "";
  if (credentialKind === "key") {
    const schemes = [["bearer", "Standard (Bearer)"], ["basic", "Username and password"], ["header", "Custom header"]];
    const select = `<label>How the site expects it<select id="credential-scheme">${schemes.map(([value, label]) => `<option value="${value}"${value === credentialScheme ? " selected" : ""}>${label}</option>`).join("")}</select></label>`;
    fields = input("credential-name", "Name", "name") + addresses("credential-origin", "https://api.github.com") +
      (credentialScheme === "basic"
        ? input("credential-secret", "Username", "secret", "password") + input("credential-password", "Password", "password", "password", "", true)
        : input("credential-secret", "Key", "secret", "password", "", true)) +
      `<h4>Advanced</h4>` + select +
      (credentialScheme === "header" ? input("credential-header", "Header", "header") : "") + save("credential-add");
  } else if (credentialKind === "sign-in") {
    const provider = `<label>Provider<select id="credential-provider" ${credentialEditName ? "disabled" : ""}><option value="entra"${credentialProvider === "entra" ? " selected" : ""}>Microsoft</option><option value="google"${credentialProvider === "google" ? " selected" : ""}>Google</option></select></label>`;
    fields = credentialProvider === "entra" ? provider +
      input("credential-entra-name", "Name", "name", "text", "microsoft") + input("credential-entra-origin", "Address", "origin", "text", "https://graph.microsoft.com", true) +
      save("credential-entra-add", "Sign in with browser") + advance(input("credential-tenant", "Tenant", "tenant") + input("credential-client-id", "Client ID", "client_id") + input("credential-scopes", "Scopes", "scopes"))
      : provider + input("credential-google-name", "Name", "name") +
      input("credential-google-client-id", "Client ID", "client_id") + input("credential-google-client-secret", "Client secret", "secret", "password") +
      ["Gmail", "Calendar", "Drive"].map((name) => `<label>${name}<select id="credential-google-${name.toLowerCase()}"><option value="">Off</option><option value="read">Read only</option><option value="full">Full</option></select></label>`).join("") +
      error("services") + error("origin") + save("credential-google-add", "Sign in with browser") +
      `<h4>Advanced</h4>` + input("credential-google-scopes", "Scopes", "scopes", "text", "", true);
  }
  return `<div class="credential-form"><label>Type<select id="credential-kind" ${credentialEditName ? "disabled" : ""}>${option("choose", "Choose…")}${option("sign-in", "Sign in with an account (Microsoft, Google)")}${option("key", "Paste a key from a website")}</select></label>${fields || '<button type="button" data-action="credential-cancel-add">Cancel</button>'}</div>`;
}

// PAIRING AND STATUS WHERE THE OPERATOR LOOKS. Away from home the
// phone reaches this agent_b through the broker, and everything he needs for that is
// here: the address, the code to type into the phone, the fingerprint to compare on the
// two screens, the paired device, Revoke, and what the connection is doing right now.
//
// The broker carries ciphertext and cannot read any of it. The fingerprint is the whole
// of the user's part in that: if the two screens differ, the pairing is not his.
function brokerRows(context) {
	// the address is built into the build and is not in this page — no
	// field, no label, no read-out. The section is the pairing, the paired device and
	// Revoke; "off" is now a build without a broker, which the status says for itself.
	const status = brokerStatus || {};
	const offer = status.offer || {};
	const state = {
		"not paired": "Not paired",
		"broker unreachable": "Paired · broker unreachable",
		"holding": "Paired · phone not connected",
		"connecting": "Paired · connecting",
		"phone connected": "Phone connected",
		"paused": "Paired · paused",
	}[status.state === "phone connected" && status.route_settling ? "connecting" : status.state] || String(status.state || "Not paired");
	const lamp = status.state === "phone connected" && !status.route_settling ? "live" : status.state === "broker unreachable" || status.state === "paused" ? "alarm" : "";
	// items 352, 3ct: the linked phone's route as this PC pinned it, nothing else
	const route = status.state === "phone connected" && !status.route_settling && ["lan", "direct", "relay"].includes(status.route) ? status.route : "";
	const connectionEvidence = [
		status.relay_allowance ? html(status.relay_allowance) : "",
  offer.code || status.pairing_ended ? "" : status.last_error ? html(status.last_error) : "",
		status.next_attempt_at ? `next try ${html(status.next_attempt_at)}` : "",
		status.last_message_at ? `last phone message ${html(status.last_message_at)}` : "",
		status.ended_reason ? `ended: ${html(status.ended_reason)}` : "",
	].filter(Boolean).join(" · ");
	const pairingLogHref = status.log_path ? encodeURI(`file:///${status.log_path.replaceAll("\\", "/")}`) : "";
	const paired = status.paired_device
		? `${html(status.paired_device)}<button type="button" data-action="broker-revoke" data-confirm="the paired phone">Unpair</button>`
		: "none paired";
	const lanLabel = {
		on: "On",
		blocked: "Blocked by Windows",
		public_network: "Blocked: this Wi-Fi is set to Public in Windows",
		port_unavailable: "Local network port unavailable",
	}[status.lan];
	return patternGroup("Paired phone",`
	${row("Connection", `<span class="account-status"><span class="lamp ${lamp}"></span>${html(state)}${route ? ` · ${html(route)}` : ""}${status.broker_build ? ` · build ${html(status.broker_build)}` : ""}${connectionEvidence ? `<small>${connectionEvidence}</small>` : ""}</span>`)}
	${offer.code ? row("Pairing",
		// THE QR IS THE PAIRING DISPLAY. "this code is waaay too long its
		// insane" — the code is unchanged, because its length is its margin and three
		// repositories agree on it; what changed is that he never types it. The code
		// stays beneath in small plain text for a phone with no camera.
		// the square stays until the phone pairs or he presses Cancel, and
		// a code the broker expires is replaced under it without a blank moment. Cancel
		// is this row's own button, reading differently while a pairing is under way.
		`<span class="pairing-offer"><span>agent_b for <a href="https://play.google.com/apps/testing/app.agentb.android" target="_blank" rel="noopener noreferrer">Android</a> or iPhone</span>${status.replaces ? "<span>Free plan: pairing a new phone replaces the paired one.</span>" : ""}${offer.qr ? `<img class="pairing-qr" src="${attr(offer.qr)}" width="220" height="220" alt="Pairing QR code">` : ""}<span class="account-status mono pairing-code">${html(offer.code)}</span><button type="button" data-action="broker-cancel">Cancel</button></span>`) : ""}
	${status.pairing_ended ? row("Last try", `<span class="account-status">${html(status.pairing_ended)}</span>`) : ""}
	${offer.fingerprint ? row("Fingerprint", `<span class="account-status mono">${html(offer.fingerprint)}</span>${offer.confirmed ? '<span class="account-status">Waiting for the phone</span>' : `<button type="button" data-action="broker-confirm" data-id="${attr(offer.pairing_id)}">They match</button>`}`) : ""}
	${row("Device", `<span class="account-status">${paired}</span>`)}
	${lanLabel ? row("Local network", `<span class="account-status">${lanLabel}</span>${status.lan === "blocked" ? '<button type="button" data-action="broker-lan-allow">Allow</button>' : ""}`) : ""}
	${status.log_path ? `<details class="account-status pairing-log"><summary>Pairing log</summary><a href="${attr(pairingLogHref)}">Open pairing log</a> · ${html(status.log_path)}</details>` : ""}
	${pocketRows(context)}${phoneAccessRows(context)}${feedback(brokerMessage, brokerAlarm)}`, offer.code ? "" : '<button type="button" data-action="broker-pair">Pair a phone</button>');
}

function pocketRows(context) {
  const status = brokerStatus || {};
  if (!status.pocket?.peer) return "";
  const rows = [["clipboard", "Clipboard"], ["look", "Look"]].filter(([part]) => status[`pocket_${part}`]).map(([part, label]) => {
    const on = context.pendingValue(`pocket:${part}`, !!status.pocket[part]);
    return row(label, `<button type="button" role="switch" aria-label="${label}" aria-checked="${on}" class="switch ${on ? "on" : ""}" data-action="pocket-switch" data-id="${part}"></button>`);
  }).join("");
  return rows;
}

function phoneAccessRows({ phoneAccess, phoneAccessError, actionDrafts }) {
  if (!brokerStatus.paired_device) return "";
  const button = row("Phone access", '<button type="button" data-action="phone-access-open">Refresh</button>');
  const error = feedback(phoneAccessError, true);
  if (!phoneAccess?.paired) return button + error;
  const approved = new Set(phoneAccess.approved || []);
  const settings = phoneAccess.settings || [], folders = phoneAccess.folders || [];
  const revoke = (id, kind) => `<button type="button" data-action="phone-revoke-${kind}" data-id="${attr(id)}">Revoke</button>`;
  const grantRow = (label, item, kind) => row(label, `<span class="settings-actions"><span>${item.writable ? "Read and write" : "Read"}</span>${revoke(item.id, kind)}</span>`);
  const selected = actionDrafts?.get("phone-access-setting");
  const write = actionDrafts?.get("phone-access-mode") === "write";
  const options = settings.map((item) => `<option value="${attr(item.id)}"${item.id === selected ? " selected" : ""}>${html(item.label)}</option>`).join("");
  return button + `<div class="phone-access-settings settings-pattern-card">
    ${row("Access for one hour", `<select id="phone-access-mode" aria-label="Phone access mode"><option value="read">Read</option><option value="write"${write ? " selected" : ""}>Read and write</option></select>`)}
    ${row("Setting", `<span class="settings-actions"><select id="phone-access-setting" aria-label="Phone setting">${options}</select><button type="button" data-action="phone-grant-setting">Grant</button></span>`)}
    ${settings.filter((item) => approved.has(item.id)).map((item) => grantRow(item.label, item, "setting")).join("")}
    ${row("Folder", '<button type="button" data-action="phone-grant-folder">Choose folder…</button>')}
    ${folders.map((item) => grantRow(item.path, item, "folder")).join("")}
    ${row("Capture route", `<span class="settings-actions"><input id="phone-route-name" aria-label="Capture route name" maxlength="48" value="${attr(actionDrafts?.get("phone-route-name") || "")}"><select id="phone-route-formats" aria-label="Capture route formats">${[["csv", "CSV"], ["json", "JSON"], ["csv,json", "CSV and JSON"]].map(([value, label]) => `<option value="${value}"${actionDrafts?.get("phone-route-formats") === value ? " selected" : ""}>${label}</option>`).join("")}</select><button type="button" data-action="phone-add-route">Choose folder…</button></span>`)}
    ${(phoneAccess.routes || []).map((item) => row(item.name, `<span class="settings-actions"><span>${html(item.folder)} · ${html(item.formats.join(", ").toUpperCase())}</span><button type="button" data-action="phone-remove-route" data-id="${attr(item.id)}">Remove</button></span>`)).join("")}</div>` + error;
}

function feedback(message, alarm, fallback) {
	const value = message || fallback || "";
	if (!value) return "";
	return `<p class="settings-feedback ${alarm ? "alarm" : ""}" role="status" title="${attr(value)}">${html(value)}</p>`;
}

function sessionControls(active) {
  if (!active) return '<p class="settings-note">No active session.</p>';
  const resetKey = `reset:${active.id}`;
  return `<div class="settings-actions vertical">
      <button type="button" data-action="reset-session" data-id="${attr(active.id)}" data-confirm="this conversation">Clear conversation</button>
    </div>

    ${copyRow("JSONL", active.log_path || "")}`;
}


export function renderSecurityPage(page, active, context) {
  useSettingsContext(context);
  if (store.headless && page === "credentials") {
    return row("Protection", "Account-only file permissions") + shell(page, context);
  }
  return page === "session" ? sessionControls(active) : shell(page, context);
}
import { actionTable } from "./settings-action-table.js";

export const securityActions = actionTable([
  "browser-data-clear", "connector-add", "connector-edit", "connector-save", "connector-cancel", "connector-remove",
  "revoke-standing-grant", "revoke-all-standing-grants", "trusted-folder-add", "trusted-folder-change",
  "trusted-folder-delete", "trusted-folder-save", "trusted-folder-cancel", "registered-folder-remove", "untrusted-operator-toggle", "contained-toggle",
  "open-setup", "session-tool-toggle",
  "broker-pair", "broker-confirm", "broker-revoke", "broker-cancel", "broker-lan-allow",
  "pocket-switch",
  "phone-access-open", "phone-grant-setting", "phone-revoke-setting", "phone-grant-folder", "phone-revoke-folder", "phone-add-route", "phone-remove-route",
  "credential-open-add", "credential-edit", "credential-cancel-add", "credential-add", "credential-entra-add", "credential-google-add", "credential-sign-in",
  "credential-device-code", "credential-sign-out", "credential-remove",
]);

// Item 30x: every "Always allow this exact scope" of the current profile, each revocable.
function standingGrantRows() {
    const kinds = { command:"Command", folder:"Folder", host:"Host", repo:"Repo", key:"Key", connector:"Connector" };
    const rows = standingGrants.map(grant => {
        const kind = grant.path_type === "file" ? "File" : kinds[grant.kind] || grant.kind;
        const since = grant.since ? new Date(grant.since).toLocaleDateString() : "—";
        const scope = grant.tool ? `${grant.tool}${grant.card === "boundary" ? " · outside folder" : ""}` : "";
        return `<tr data-grant-kind="${attr(grant.kind)}"${grantKindFilter !== "all" && grantKindFilter !== grant.kind ? " hidden" : ""}><td>${html(kind)}</td><td title="${attr(scope)}">${html(grant.subject)}${scope ? ` <span class="standing-grant-scope">· ${html(scope)}</span>` : ""}</td><td>${html(since)}</td><td><button type="button" data-action="revoke-standing-grant" data-id="${attr(grant.id)}" data-confirm="${attr(`${kind} ${grant.subject}`)}" aria-label="Revoke ${attr(kind)}">×</button></td></tr>`;
    }).join("");
    const filters = [["all","All"], ...Object.entries(kinds)].map(([key,label]) => `<button type="button" data-action="grant-kind-filter" data-id="${key}" aria-pressed="${key === grantKindFilter}">${label}</button>`).join("");
    return patternGroup("Always allowed", `${errors.get("standing_grants") ? `<p role="status" class="settings-feedback alarm">${html(errors.get("standing_grants"))}</p>` : ""}${rows ? `<div class="standing-grant-filters">${filters}</div><table class="standing-grants"><thead><tr><th>Kind</th><th>Target</th><th>Since</th><th></th></tr></thead><tbody>${rows}</tbody></table>` : '<p class="settings-pattern-empty">Nothing always allowed</p>'}`, rows ? `<button type="button" data-action="revoke-all-standing-grants" data-confirm="everything always allowed">Revoke all</button>` : "");
}
