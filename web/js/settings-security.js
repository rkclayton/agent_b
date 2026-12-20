import { operatorExpiryText } from "./operator-status.js";
import { folderKey } from "./folder-path.js";

let serviceAccountLog = "";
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
let store, drafts, errors, shellCredentialMessage, shellCredentialAlarm, serviceAccountStatus, serviceAccountBusy, serviceAccountMessage, serviceAccountAlarm, serviceAccountSteps, hardeningStatus, hardeningBusy, hardeningMessage, hardeningAlarm, standingGrants, grantKindFilter, connectionList, row, subhead, text, toggle, copyRow, connectionReason, html, attr, selectedHardeningConnectionID, operatorStatusView;
function useSettingsContext(context) {
  serviceAccountLog = context.serviceAccountLog || "";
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
  ({ store, drafts, errors, shellCredentialMessage, shellCredentialAlarm, serviceAccountStatus, serviceAccountBusy, serviceAccountMessage, serviceAccountAlarm, serviceAccountSteps = [], hardeningStatus, hardeningBusy, hardeningMessage, hardeningAlarm, standingGrants = [], grantKindFilter = "all", connectionList, row, subhead, text, toggle, copyRow, connectionReason, html, attr, selectedHardeningConnectionID, operatorStatusView } = context);
}

function shell(page, context) {
	const service = store.config.shell?.service_account || {};
	const credential = store.shell_credential || {};
	const stored = credential.stored
		? `stored ${credential.stored_at || "(time unavailable)"}`
		: "not stored";
	const accountState = !serviceAccountStatus.loaded
		? "checking local account…"
		: !serviceAccountStatus.supported
			? "local account setup is available only on Windows"
			: serviceAccountStatus.state === "ready"
				? "agentb-svc · account and credential ready"
				: serviceAccountStatus.state === "locked_out"
					? "agentb-svc · account locked out · wait, then Repair"
				: serviceAccountStatus.state === "missing_credential"
					? "agentb-svc · account exists · credential missing"
					: serviceAccountStatus.state === "invalid_credential"
						? "agentb-svc · account exists · credential rejected"
						: serviceAccountStatus.state === "credential_check_failed"
							? "agentb-svc · credential check temporarily unavailable"
						: serviceAccountStatus.state === "administrator"
							? "agentb-svc · ADMINISTRATOR — refused"
						: serviceAccountStatus.state === "disabled"
							// the account EXISTS and the identity is off by
							// choice. This state fell through to "account not created" —
							// the operator read that beside a working account and pressed
							// Repair, which is what the words told him to do.
							? "agentb-svc · account exists · identity off"
						: serviceAccountStatus.state === "missing"
							? "agentb-svc · account not created"
							: `agentb-svc · ${serviceAccountStatus.state || "state unknown"}`;
	const setupLabel = serviceAccountBusy
		? "Waiting for Windows UAC…"
		: serviceAccountStatus.state === "locked_out"
			? "Repair unavailable — account locked out"
		: serviceAccountStatus.action || (serviceAccountStatus.exists ? "Repair" : "Set up");
	const connection = connectionList().find((item) => item.id === selectedHardeningConnectionID());
	const setupDisabled = serviceAccountBusy || !serviceAccountStatus.loaded || !serviceAccountStatus.supported || serviceAccountStatus.administrator || serviceAccountStatus.state === "locked_out" || !connection;
	const protectionReady = hardeningStatus.acl?.applied && hardeningStatus.firewall?.applied;
	const elevationState = !hardeningStatus.loaded
		? "checking process elevation…"
		: hardeningStatus.harness_elevated
			? "already elevated · Windows will not show UAC"
			: "standard user token · Windows may request UAC";
	const protectionState = !hardeningStatus.loaded
		? "checking host protections…"
		: !hardeningStatus.supported
			? "available only on Windows"
			: protectionReady
				? "ACL + outbound policy verified"
				: `${hardeningStatus.acl?.summary || "ACL not applied"} · ${hardeningStatus.firewall?.summary || "firewall not applied"}`;
	const driftLines = [...(hardeningStatus.acl?.items || []), ...(hardeningStatus.firewall?.items || [])]
		.map((item) => `<li>${html(item.path || item.rule || "policy")} · expected ${html(item.expected || "applied")} · found ${html(item.found || "missing")}</li>`).join("");
	const applyBlocker = drafts.size
		? "Save pending settings before applying host protections."
		: serviceAccountBusy
			? "Wait for the service-account operation to finish."
			: !service.enabled
				? "Enable the service identity and save first."
				: !credential.stored
					? "Store the service-account credential first."
					: !serviceAccountStatus.exists
						? "Create the service account first."
						: serviceAccountStatus.administrator
							? "The service account is an Administrator and cannot be used."
							: !connection
								? "Test and select a runnable model connection first."
								: "";
	const canApply = !hardeningBusy && !applyBlocker;
	const canInspect = !hardeningBusy && hardeningStatus.loaded && hardeningStatus.supported && serviceAccountStatus.exists;
	const canTestIdentity = !serviceAccountBusy && credential.stored && protectionReady;
	const protectionFeedback = applyBlocker
		? `Apply unavailable: ${applyBlocker}${hardeningMessage ? ` Last result: ${hardeningMessage}` : ""}`
		: hardeningMessage;
	const operatorIdentity = {
		...(store.shell_identity || {}),
		operator_context: store.shell_identity?.operator_context ?? store.config.shell?.operator_context,
	};
	const operatorView = operatorStatusView(operatorIdentity);
	const operatorExpiry = operatorExpiryText(operatorIdentity);
	const askUntrustedOperator = context.currentValue("shell.ask_untrusted_operator", store.config.shell?.ask_untrusted_operator !== false);
	const untrustedOperatorLabel = "Ask before running as me after reading untrusted content.";
	const lanEnabled = !!store.config.shell?.allow_local_network;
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
	const confirmedSubnets = new Set(store.config.shell?.confirmed_local_subnets || []);
	const detectedSubnets = hardeningStatus.detected_local_subnets || [];
	const subnetChoices = detectedSubnets.length
		? detectedSubnets.map((subnet) => `<label class="settings-chip"><input type="checkbox" data-local-subnet value="${attr(subnet)}" ${confirmedSubnets.has(subnet) ? "checked" : ""} ${lanEnabled ? "" : "disabled"}> ${html(subnet)}</label>`).join("")
		: '<span class="settings-chip-empty">none detected</span>';
	// OFF IS NOT AN ERROR. The panel opened whenever the state was not
	// ready, which includes the identity being off by choice — so a deliberate setting
	// looked like a fault with a repair panel hanging open under it. It opens when
	// something is actually wrong with an identity that is on, or being turned on.
	const identityOn = context.pendingValue("service-identity", !!service.enabled);
	const setupOpen = (identityOn || serviceAccountBusy) && serviceAccountStatus.state !== "ready";
	const identityAlarm = (identityOn || serviceAccountBusy) && serviceAccountStatus.loaded && serviceAccountStatus.state !== "ready";
	const serviceLogHref = serviceAccountLog ? encodeURI(`file:///${serviceAccountLog.replaceAll("\\", "/")}`) : "";
	const serviceStepLines = serviceAccountSteps.map((line) => `<p class="account-status">${html(line)}</p>`).join("");
  // item 34g: experimental, off unless he turns it on
  const quickCheck = context.currentValue("shell.quick_check_untrusted", !!store.config.shell?.quick_check_untrusted);
  const quickCheckTip = "Makes one extra model call before each approval prompt that follows untrusted content, to check the command against what you asked for. Fewer prompts while on; more load on the model.";
  const parts = {
	permissions: () => `${store.headless ? row("Tool isolation", "Commands run as the account that started Agent_b.") : row("run as me", `<button type="button" class="settings-operator-status" data-action="operator-context" aria-pressed="${operatorView.active}" aria-label="${attr(operatorView.label)}"><img src="${operatorView.src}" srcset="${operatorView.srcset}" width="24" height="24" alt=""><span>${operatorView.active ? "Stop running everything as me" : "Run everything as me for 20 minutes"}</span></button><div class="settings-run-as-you-caption">${operatorExpiry ? html(operatorExpiry) : "Runs the command as you, outside the service account's limits."}</div>`, "settings-run-as-you")}
	${row(untrustedOperatorLabel, `<button type="button" role="switch" aria-label="${attr(untrustedOperatorLabel)}" aria-checked="${askUntrustedOperator}" class="switch ${askUntrustedOperator ? "on" : ""}" data-action="untrusted-operator-toggle"></button>`)}
	${errors.get("shell.ask_untrusted_operator") ? `<p role="status" class="settings-feedback alarm">${html(errors.get("shell.ask_untrusted_operator"))}</p>` : ""}
	<div class="settings-table-title">${subhead("Folder access (includes subfolders)")}<button type="button" data-action="trusted-folder-add" ${context.trustedFolderEditor != null ? "disabled" : ""}>Add folder</button></div>
	<table class="allowed-directories"><thead><tr><th>Folder</th><th>Use</th><th>Added</th><th></th></tr></thead><tbody>${accessRows}${newFolder}</tbody></table>
	${!accessRows && !newFolder ? '<p class="settings-chip-empty">No folders</p>' : ""}
	${errors.get("registered_folders") ? `<p role="status" class="settings-feedback alarm">${html(errors.get("registered_folders"))}</p>` : ""}
	${errors.get("shell.trusted_folders") ? `<p class="settings-feedback alarm">${html(errors.get("shell.trusted_folders"))}</p>` : ""}
	${standingGrantRows()}`,
	phone: () => brokerRows() + phoneAccessRows(context),
	credentials: () => credentialRows(context.credentialQuery || "") + sshHostRows(context.sshHosts || []) + connectors(context),
	advanced: () => `${subhead("Experimental")}
	${row("quick check", `<button type="button" role="switch" aria-checked="${quickCheck}" aria-label="Quick check before confirmations" aria-describedby="quick-check-tip" class="switch ${quickCheck ? "on" : ""}" data-action="config-toggle" data-path="shell.quick_check_untrusted" data-value="${!quickCheck}"><span></span></button><span class="setting-tip" tabindex="0" role="note" id="quick-check-tip" aria-label="${attr(quickCheckTip)}" data-tip="${attr(quickCheckTip)}">ⓘ</span>`)}
	${row("service identity", `<button type="button" role="switch" aria-checked="${identityOn}" aria-label="Service identity" class="switch ${identityOn ? "on" : ""}" data-action="service-identity-toggle" ${serviceAccountBusy ? "disabled" : ""}></button><span class="account-status">${serviceAccountBusy ? "Turning on — Windows will ask once" : identityOn ? "on" : "off"}</span>`)}
	${feedback(serviceAccountMessage, serviceAccountAlarm)}
	${serviceAccountStatus.execution_policy_message ? `<p class="settings-feedback alarm" role="status">${html(serviceAccountStatus.execution_policy_message)}</p>` : ""}
	${serviceStepLines}
	${serviceAccountMessage && serviceAccountLog ? `<p class="account-status"><a href="${attr(serviceLogHref)}">open log</a> · ${html(serviceAccountLog)}</p>` : ""}
	<details class="settings-advanced"${setupOpen ? " open" : ""}>
	  <summary>Set up service identity</summary>
	  ${store.shell_identity?.notice ? `<p class="settings-feedback alarm" role="status">${html(store.shell_identity.notice)}</p>` : ""}
	  ${row("account", `<span class="account-status"><span class="lamp ${serviceAccountStatus.state === "ready" ? "live" : identityAlarm ? "alarm" : ""}"></span>${html(accountState)}</span>`)}
	  ${row("credential", `<span class="account-status">${html(stored)}</span>`)}
	  <div class="settings-minor-head">Host protections</div>
	  ${row("protections", `<span class="account-status"><span class="lamp ${protectionReady ? "live" : hardeningStatus.loaded ? "alarm" : ""}"></span>${html(protectionState)}</span>`)}
	  ${driftLines ? `<ul class="settings-drift">${driftLines}</ul>` : ""}
	  ${row("model route", `<select id="hardening-connection" aria-label="Model route for host protections">${hardeningConnections()}</select>`)}
	  ${row("Allow my local network", `<button type="button" role="switch" aria-checked="${lanEnabled}" aria-label="Allow my local network" class="switch ${lanEnabled ? "on" : ""}" data-action="local-network-toggle"></button><span class="settings-subnets" data-local-subnets>${subnetChoices}</span>`)}
	  ${row("actions", `<div class="settings-actions"><button type="button" data-action="setup-service-account" ${setupDisabled ? "disabled" : ""}>${setupLabel}</button></div>`)}
	${feedback(hardeningMessage, hardeningAlarm)}
	</details>`,
  };
  return parts[page]?.() || "";
}

// TRUSTED MANAGEMENT, in the one place the operator already trusts. A
// credential is typed here and nowhere else: not in a chat, not by the model, not from
// the phone. What is listed is the name, where it may go, how it is sent and when it was
// stored — never the value, which this page cannot read back either.
function credentialRows(query) {
  const entries = Array.isArray(credentialList) ? credentialList : [];
  const term = query.trim().toLowerCase();
  const matches = term ? entries.filter(entry => entry.name.toLowerCase().includes(term)) : entries;
  const listed = matches.length ? `<table class="credential-table"><thead><tr><th>Name</th><th>Use</th><th>Destination</th><th>State</th><th>Actions</th></tr></thead><tbody>${matches.map((entry) => {
    const signIn = entry.kind === "entra" || entry.kind === "google";
    const kind = signIn ? "Sign-in" : entry.kind === "login" ? "SSH password" : "Web API key";
    const provider = entry.kind === "google" ? "Google" : "Microsoft";
    const origins = entry.microsoft ? "Graph · Azure · Exchange Online" : (entry.origins || [entry.origin]).join(" · ");
    const state = signIn ? entry.account ? "Signed in" : "Sign-in needed" : "Stored";
    const action = (verb, label) => `<button type="button" data-action="credential-${verb}" data-id="${attr(entry.name)}">${label}</button>`;
    const device = entry.kind === "entra" && credentialDevice.name === entry.name && credentialDevice.user_code
      ? `<a href="${attr(credentialDevice.verification_url)}" target="_blank" rel="noreferrer">${html(credentialDevice.user_code)}</a>` : "";
    return `<tr data-credential-name="${attr(entry.name)}"><td>${html(entry.name)}</td><td>${html(kind)}${signIn ? ` · ${provider}` : ""}</td><td>${html(origins)}</td><td title="${attr(entry.account || "")}">${state}</td><td><span class="settings-actions">${signIn ? action("sign-in", entry.account ? "Switch account" : "Sign in with browser") : ""}${entry.kind === "entra" ? action("device-code", "Use a device code") : ""}${entry.account ? action("sign-out", "Sign out") : ""}${credentialKind ? "" : action("edit", "Edit")}${action("remove", "Remove")}${device}</span></td></tr>`;
  }).join("")}</tbody></table>` : "";
  return `<section id="credential-settings">${subhead("Credentials")}
  ${toggle("credentials.ask_before_use", "ask before use", !!store.config.credentials?.ask_before_use)}
  ${store.config.credentials?.ask_before_use ? row("ask again after idle", `<input class="setting-input number" type="number" min="0" step="1" data-path="credentials.idle_hours" data-kind="number" value="${attr(store.config.credentials?.idle_hours ?? 4)}"><span class="control-note">hours · 0 = never</span>`) : ""}
  ${entries.length ? `<form data-credential-search><label>Find by name <input id="credential-search" type="search" maxlength="128" value="${attr(query)}"></label><button type="submit">Search</button></form>` : ""}
  ${listed || (term ? '<p role="status">No matching credentials.</p>' : "")}
  ${credentialKind ? credentialForm() : '<button type="button" data-action="credential-open-add">Add credential</button>'}
  ${credentialErrorField ? "" : feedback(credentialMessage, credentialAlarm)}
  </section>`;
}

function sshHostRows(hosts) {
  const rows = hosts.map(host => row(host.name, `<span class="ssh-host-details"><span>${html(host.port === 22 ? host.address : `${host.address}:${host.port}`)}</span>${host.user ? `<span>${html(host.user)}</span>` : ""}${host.key_file ? `<code>${html(host.key_file)}</code>` : ""}</span>`));
  return `${subhead("SSH hosts (from your SSH config)")}${rows.join("") || '<p class="settings-chip-empty">No SSH hosts configured</p>'}`;
}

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
  const rows = Object.entries(services).sort(([left], [right]) => left.localeCompare(right)).map(([name, item]) => `<tr>
    <td>${html(name)}</td><td>${html(item.kind || "http")}</td><td><span class="connection-url">${html(item.base_url)}</span></td>
    <td>${html(authLabel(item.auth))}</td>
    <td><span class="settings-actions"><button type="button" data-action="connector-edit" data-id="${attr(name)}" ${editorOpen}>Edit</button><button type="button" data-action="connector-remove" data-id="${attr(name)}" data-confirm="connector ${attr(name)}" ${editorOpen}>Remove</button></span></td>
  </tr>`).join("");
  const table = rows ? `<table class="credential-table"><thead><tr><th>Name</th><th>Kind</th><th>Address</th><th>Credential</th><th></th></tr></thead><tbody>${rows}</tbody></table>`
    : '<p class="settings-note inline">No connectors configured.</p>';
  const list = subhead("Connectors") + table;
  if (!form) return list + `<button type="button" data-action="connector-add" ${disabled}>Add</button>${feedback(errors.get("services"), true)}`;
  const field = (key, label, value, readonly = false) => `<label>${label}<input id="connector-${key}" value="${attr(value)}" ${readonly ? "readonly" : ""}></label>`;
  let selectedAuth = service.auth || "none";
  const authOptions = new Map([["none", "None"]]);
  for (const entry of credentialList) {
    if (entry.kind === "login") continue;
    const kind = entry.kind === "key" ? "stored" : entry.kind;
    authOptions.set(`${kind}:${entry.name}`, entry.name);
  }
  if (!authOptions.has(selectedAuth)) {
    selectedAuth = "current";
    authOptions.set(selectedAuth, "Current credential");
  }
  const option = (value, label, selected) => `<option value="${attr(value)}" ${value === selected ? "selected" : ""}>${html(label)}</option>`;
  return list + `<div class="credential-form">
    ${field("name", "Name", form.name, !!form.name)}
    <label>Kind<select id="connector-kind">${["mcp", "http"].map((kind) => option(kind, kind, selectedKind)).join("")}</select></label>
    ${field("url", "Address", service.base_url || "")}
    <label>Credential<select id="connector-auth">${[...authOptions].map(([value, label]) => option(value, label, selectedAuth)).join("")}</select></label>
    ${selectedKind === "http" ? field("methods", "HTTP methods", (service.allowed_methods || []).join(", ")) + field("headers", "Extra request headers", (service.allowed_headers || []).join(", ")) : ""}
    <div class="settings-actions"><button type="button" data-action="connector-save" ${disabled}>Save</button><button type="button" data-action="connector-cancel" ${disabled}>Cancel</button></div>
    ${feedback(form.error, true)}
  </div>`;
}

function credentialForm() {
  const invalid = (field) => credentialErrorField === field ? ' aria-invalid="true" aria-describedby="credential-input-error"' : "";
  const error = (field) => credentialErrorField === field ? `<span class="alarm credential-field-note" role="alert" id="credential-input-error">${html(credentialMessage)}</span>` : "";
  const input = (id, label, field, type = "text", value = "", last = false) => `<label>${label}<input id="${id}" type="${type}" autocomplete="${type === "password" ? "new-password" : "off"}" spellcheck="false" value="${attr(value)}"${field === "name" && credentialEditName && credentialKind !== "key" ? " readonly" : ""}${invalid(field)}${last ? " data-credential-last" : ""}>${error(field)}</label>`;
  const addresses = (id, placeholder) => `<label>Addresses<textarea rows="2" id="${id}" placeholder="${placeholder}" spellcheck="false"${invalid("origin")}></textarea>${error("origin")}</label>`;
  const save = (action, words = "Save") => `<div class="settings-actions"><button type="button" data-action="${action}">${words}</button><button type="button" data-action="credential-cancel-add">Cancel</button></div>`;
  const advance = (content) => `<details class="settings-advanced" data-settings-advanced="credential" ${["header", "tenant", "client_id", "scopes"].includes(credentialErrorField) || credentialAdvanced ? "open" : ""}><summary>Microsoft application details</summary>${content}</details>`;
  const option = (value, label) => `<option value="${value}"${credentialKind === value ? " selected" : ""}>${label}</option>`;
  let fields = "";
  if (credentialKind === "key") {
    const schemes = [["bearer", "Bearer"], ["basic", "HTTP Basic"], ["header", "Custom header"]];
    const select = `<label>Scheme<select id="credential-scheme">${schemes.map(([value, label]) => `<option value="${value}"${value === credentialScheme ? " selected" : ""}>${label}</option>`).join("")}</select></label>`;
    fields = input("credential-name", "Name", "name") + addresses("credential-origin", "https://api.example.test") + select +
      (credentialScheme === "basic"
        ? input("credential-secret", "Username", "secret", "password") + input("credential-password", "Password", "password", "password", "", true)
        : input("credential-secret", "Key", "secret", "password", "", true)) +
      (credentialScheme === "header" ? input("credential-header", "Header", "header") : "") + save("credential-add");
  } else if (credentialKind === "login") {
    fields = input("credential-login-name", "Name", "name") + addresses("credential-login-origins", "user@host:22") + input("credential-login-password", "Password", "secret", "password", "", true) + save("credential-login-add");
  } else if (credentialKind === "sign-in") {
    const provider = `<label>Provider<select id="credential-provider" ${credentialEditName ? "disabled" : ""}><option value="entra"${credentialProvider === "entra" ? " selected" : ""}>Microsoft</option><option value="google"${credentialProvider === "google" ? " selected" : ""}>Google</option></select></label>`;
    fields = credentialProvider === "entra" ? provider +
      input("credential-entra-name", "Name", "name", "text", "microsoft") + input("credential-entra-origin", "Address", "origin", "text", "https://graph.microsoft.com", true) +
      save("credential-entra-add", "Sign in with browser") + advance(input("credential-tenant", "Tenant", "tenant") + input("credential-client-id", "Client ID", "client_id") + input("credential-scopes", "Scopes", "scopes"))
      : provider + input("credential-google-name", "Name", "name") + input("credential-google-origin", "Address", "origin") +
      input("credential-google-client-id", "Client ID", "client_id") + input("credential-google-client-secret", "Client secret", "secret", "password") + input("credential-google-scopes", "Scopes", "scopes", "text", "", true) + save("credential-google-add");
  }
  return `<div class="credential-form"><label>Use<select id="credential-kind" ${credentialEditName ? "disabled" : ""}>${option("choose", "Choose…")}${option("sign-in", "Account sign-in")}${option("key", "Web API key")}${option("login", "SSH password")}</select></label>${fields || '<button type="button" data-action="credential-cancel-add">Cancel</button>'}</div>`;
}

// PAIRING AND STATUS WHERE THE OPERATOR LOOKS. Away from home the
// phone reaches this AgentB through the broker, and everything he needs for that is
// here: the address, the code to type into the phone, the fingerprint to compare on the
// two screens, the paired device, Revoke, and what the connection is doing right now.
//
// The broker carries ciphertext and cannot read any of it. The fingerprint is the whole
// of the user's part in that: if the two screens differ, the pairing is not his.
function brokerRows() {
	// the address is built into the build and is not in this page — no
	// field, no label, no read-out. The section is the pairing, the paired device and
	// Revoke; "off" is now a build without a broker, which the status says for itself.
	const status = brokerStatus || {};
	const offer = status.offer || {};
	const state = {
		"not paired": "Not paired",
		"broker unreachable": "PAIRED — BROKER UNREACHABLE",
		"holding": "PAIRED — HOLDING, PHONE NOT CONNECTED",
		"phone connected": "PAIRED — PHONE CONNECTED",
	}[status.state] || String(status.state || "Not paired");
	const lamp = status.state === "phone connected" ? "live" : status.state === "broker unreachable" ? "alarm" : "";
	// item 352: the linked phone's route as this PC pinned it — `direct` or `relay`, nothing else
	const route = status.state === "phone connected" && (status.route === "direct" || status.route === "relay") ? status.route : "";
	const connectionEvidence = [
		status.relay_allowance ? html(status.relay_allowance) : status.last_error ? html(status.last_error) : "",
		status.next_attempt_at ? `next try ${html(status.next_attempt_at)}` : "",
		status.last_message_at ? `last phone message ${html(status.last_message_at)}` : "",
		status.ended_reason ? `ended: ${html(status.ended_reason)}` : "",
	].filter(Boolean).join(" · ");
	const pairingLogHref = status.log_path ? encodeURI(`file:///${status.log_path.replaceAll("\\", "/")}`) : "";
	const paired = status.paired_device
		? `${html(status.paired_device)}<button type="button" data-action="broker-revoke" data-confirm="the paired phone">Unpair</button>`
		: "none paired";
	return `${subhead("Paired phone")}
	${row("connection", `<span class="account-status"><span class="lamp ${lamp}"></span>${html(state)}${route ? ` · ${html(route)}` : ""}${status.broker_build ? ` · build ${html(status.broker_build)}` : ""}${connectionEvidence ? `<small>${connectionEvidence}</small>` : ""}</span>`)}
	${row("pairing", offer.code
		// THE QR IS THE PAIRING DISPLAY. "this code is waaay too long its
		// insane" — the code is unchanged, because its length is its margin and three
		// repositories agree on it; what changed is that he never types it. The code
		// stays beneath in small plain text for a phone with no camera.
		// the square stays until the phone pairs or he presses Cancel, and
		// a code the broker expires is replaced under it without a blank moment. Cancel
		// is this row's own button, reading differently while a pairing is under way.
		? `<span class="pairing-offer"><span>AgentB for <a href="https://play.google.com/apps/testing/app.agentb.android" target="_blank" rel="noopener noreferrer">Android</a> or iPhone</span>${offer.qr ? `<img class="pairing-qr" src="${attr(offer.qr)}" width="220" height="220" alt="Pairing QR code">` : ""}<span class="account-status mono pairing-code">${html(offer.code)}</span><button type="button" data-action="broker-cancel">Cancel</button></span>`
		: `<span class="account-status">${status.paired_device ? "paired" : "not paired"}</span><button type="button" data-action="broker-pair">Pair a phone</button>`,
		)}
	${offer.fingerprint ? row("fingerprint", `<span class="account-status mono">${html(offer.fingerprint)}</span><button type="button" data-action="broker-confirm">They match</button>`) : ""}
	${row("device", `<span class="account-status">${paired}</span>`)}
	${status.log_path ? `<details class="account-status pairing-log"><summary>Pairing log</summary><a href="${attr(pairingLogHref)}">Open pairing log</a> · ${html(status.log_path)}</details>` : ""}
	${feedback(brokerMessage, brokerAlarm)}`;
}

function phoneAccessRows({ phoneAccessOpen, phoneAccess, phoneAccessError, actionDrafts }) {
  if (!brokerStatus.paired_device) return "";
  const button = `<button type="button" data-action="phone-access-open" aria-expanded="${!!phoneAccessOpen}">Phone access</button>`;
  if (!phoneAccessOpen) return button;
  const error = feedback(phoneAccessError, true);
  if (!phoneAccess?.paired) return button + error;
  const approved = new Set(phoneAccess.approved || []);
  const settings = phoneAccess.settings || [], folders = phoneAccess.folders || [];
  const revoke = (id, kind) => `<button type="button" data-action="phone-revoke-${kind}" data-id="${attr(id)}">Revoke</button>`;
  const grantRow = (label, item, kind) => row(label, `<span class="settings-actions"><span>${item.writable ? "Read and write" : "Read"}</span>${revoke(item.id, kind)}</span>`);
  const selected = actionDrafts?.get("phone-access-setting");
  const write = actionDrafts?.get("phone-access-mode") === "write";
  const options = settings.map((item) => `<option value="${attr(item.id)}"${item.id === selected ? " selected" : ""}>${html(item.label)}</option>`).join("");
  return button + `<div class="phone-access-settings">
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

function hardeningConnections() {
	const selected = selectedHardeningConnectionID();
	const options = connectionList()
		.filter((connection) => !connectionReason(connection))
		.map((connection) => `<option value="${attr(connection.id)}" ${connection.id === selected ? "selected" : ""}>${html(connection.label)} · ${html(connection.base_url)}</option>`)
		.join("");
	return options || '<option value="">No ready connection</option>';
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
    return row("Stored credentials", "Unavailable on Linux because this vault uses Windows DPAPI.") + connectors(context);
  }
  if (store.headless && page === "advanced") {
    return row("Service identity", "Unavailable on Linux because it uses a Windows service account.");
  }
  return page === "session" ? sessionControls(active) : shell(page, context);
}
import { actionTable } from "./settings-action-table.js";

export const securityActions = actionTable([
  "browser-data-clear", "connector-add", "connector-edit", "connector-save", "connector-cancel", "connector-remove",
  "revoke-standing-grant", "revoke-all-standing-grants", "trusted-folder-add", "trusted-folder-change",
  "trusted-folder-delete", "trusted-folder-save", "trusted-folder-cancel", "registered-folder-remove", "operator-context", "untrusted-operator-toggle", "local-network-toggle",
  "open-setup", "session-tool-toggle", "store-shell-credential",
  "test-shell-credential", "clear-shell-credential", "setup-service-account",
  "service-identity-toggle", "disable-service-account", "refresh-service-account",
  "broker-pair", "broker-confirm", "broker-revoke", "broker-cancel",
  "phone-access-open", "phone-grant-setting", "phone-revoke-setting", "phone-grant-folder", "phone-revoke-folder", "phone-add-route", "phone-remove-route",
  "credential-open-add", "credential-edit", "credential-cancel-add", "credential-add", "credential-login-add", "credential-entra-add", "credential-google-add", "credential-sign-in",
  "credential-device-code", "credential-sign-out", "credential-remove",
  "apply-hardening", "verify-hardening", "refresh-hardening", "remove-hardening",
]);

// Item 30x: every "Always allow this exact scope" of the current profile, each revocable.
function standingGrantRows() {
    const kinds = { command:"Command", folder:"Folder", host:"Host", repo:"Repo", key:"Key", connector:"Connector" };
    const rows = standingGrants.map(grant => {
        const kind = grant.path_type === "file" ? "File" : kinds[grant.kind] || grant.kind;
        const since = grant.since ? new Date(grant.since).toLocaleDateString() : "—";
        const scope = grant.tool ? `${grant.tool}${grant.card === "boundary" ? " as you" : ""}` : "";
        return `<tr data-grant-kind="${attr(grant.kind)}"${grantKindFilter !== "all" && grantKindFilter !== grant.kind ? " hidden" : ""}><td>${html(kind)}</td><td title="${attr(scope)}">${html(grant.subject)}${scope ? ` <span class="standing-grant-scope">· ${html(scope)}</span>` : ""}</td><td>${html(since)}</td><td><button type="button" data-action="revoke-standing-grant" data-id="${attr(grant.id)}" data-confirm="${attr(`${kind} ${grant.subject}`)}" aria-label="Revoke ${attr(kind)}">×</button></td></tr>`;
    }).join("");
    const filters = [["all","All"], ...Object.entries(kinds)].map(([key,label]) => `<button type="button" data-action="grant-kind-filter" data-id="${key}" aria-pressed="${key === grantKindFilter}">${label}</button>`).join("");
    return `<div class="settings-subhead standing-grants-head">Remembered approvals${rows ? `<button type="button" data-action="revoke-all-standing-grants" data-confirm="everything always allowed">Revoke all</button>` : ""}</div>${errors.get("standing_grants") ? `<p role="status" class="settings-feedback alarm">${html(errors.get("standing_grants"))}</p>` : ""}${rows ? `<div class="standing-grant-filters">${filters}</div><table class="standing-grants"><thead><tr><th>Kind</th><th>Target</th><th>Since</th><th></th></tr></thead><tbody>${rows}</tbody></table>` : '<p class="settings-chip-empty">No remembered approvals</p>'}`;
}
