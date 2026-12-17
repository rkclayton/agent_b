export function shellGrantApproval(data = {}) {
  const boundary = typeof data.boundary_escape === "boolean"
    ? data.boundary_escape
    : data.name?.endsWith(".operator_override");
  return (!boundary && data.name === "shell")
    || data.name === "shell.operator_override"
    || data.name === "shell.operator_command";
}

export function approvalChoices(data = {}) {
	if (data.args?.instruction_edit) return [["once", "Apply"], ["deny", "Dismiss"]];
	if (data.name === "worktree.change" && data.args?.worktree_mutation) return [["once", "Run once"], ["deny", "No"]];
	if (data.args?.untrusted_operator_confirmation) return [["once", "Run once"], ["session", "Don't ask again in this chat"], ["deny", "No"]];
	if (data.kind === "credential") return [["session", "Yes, for this chat"], ["once", "Just once"], ["deny", "No"]];
	if (data.kind === "cycle" || data.name === "run.cycle") return [["continue", "Continue"], ["stop", "Stop"]];
	// the folder question is three buttons; Always trusts the folder
	// and everything under it, as the folder choice always has.
	if (data.args?.outside_folder_card && data.args.outside_folders?.length) return [["folder", "Always"], ["once", "Once"], ["deny", "No"]];
	const folders = Array.isArray(data.args?.outside_folders) ? data.args.outside_folders : [];
	const trust = folders.length ? [["folder", `Never ask for ${folders.join(", ")}`]] : [];
	return [...(data.standing_grant ? [["approve", "Always allow this exact scope"]] : []), ["session", "Yes, for this chat"], ["once", "Just once"], ...trust, ["deny", "No"]];
}

// what a card says when a proposal binds a credential or moves a bound
// connector. The name and the exact origin, in the operator's own words: he is approving
// where his key goes, which is the only question that matters here.
function boundCredential(data) {
	if (!(data.name === "call_service" && data.args?.connector && data.args.connector_credential)) return "";
	if (data.args.connector_credential_kind === "entra") {
		const scopes = Array.isArray(data.args.connector_entra_scopes) ? data.args.connector_entra_scopes : [];
		return [
			`This creates Microsoft Entra credential "${data.args.connector_credential}" for ${data.args.connector_origin || "an address it cannot read"}.`,
			`Tenant: ${data.args.connector_entra_tenant || "missing"}`,
			`Public client: ${data.args.connector_entra_client_id || "missing"}`,
			`Scopes: ${scopes.join(" ") || "missing"}`,
			"After approval, complete sign-in in Settings → Security → Credentials.",
			"",
			"",
		].join("\n");
	}
	const lines = [`This binds the credential "${data.args.connector_credential}" to ${data.args.connector_origin || "an address it cannot read"}.`];
	if (data.args.connector_previous_origin) {
		lines.push(`It was approved for ${data.args.connector_previous_origin}, and this moves it.`);
	}
	lines.push("The key is sent to that address and to nothing else — not another port, not another host, and not a redirect off it.", "", "");
	return lines.join("\n");
}

// the operations an imported OpenAPI document would enable, written for
// the card. Both of these are the DETAIL of whichever connector card is drawn — the
// harness's own human wording wins the title and the reason, as it does for every other
// tool — so there is one card, not two.
function importedOperations(data) {
	if (!(data.name === "call_service" && data.args?.connector)) return "";
	const operations = Array.isArray(data.args.connector_operations) ? data.args.connector_operations : [];
	if (!operations.length) return "";
	return [
		"Operations this would enable:",
		...operations.map((line) => `  ${line}`),
		"",
		`The document says its own authentication wants: ${data.args.connector_document_auth || "nothing"}`,
		"Agent_b sends the connector's own credential, never the document's.",
		"",
		"",
	].join("\n");
}

function skillProposalDetail(args = {}) {
	if (!args.skill_md) return "";
	const lines = [args.skill_md];
	if (Array.isArray(args.files) && args.files.length) lines.push("", "Files:", ...args.files.map((file) => `  ${file}`));
	if (Array.isArray(args.warnings) && args.warnings.length) lines.push("", "Warnings:", ...args.warnings.map((warning) => `  ${warning}`));
	return lines.join("\n");
}

export function approvalText(data = {}) {
	if (data.args?.instruction_edit) return { title: "Agent instructions", request: "Apply these instructions?", reason: "", detail: `Before\n${data.args.before || "—"}\n\nAfter\n${data.args.after}` };
	if (data.kind === "credential") return { title: "", request: "Use a stored credential?", reason: "", detail: "" };
	if (data.name === "worktree.change" && data.args?.worktree_mutation) {
		return { title: "Worktree change", request: "Replace this file from the index?", reason: data.args.reason,
			command: data.args.command, folder: data.args.working_folder };
	}
	if (data.args?.untrusted_operator_confirmation) {
		const review = data.args;
		const { command, source, language, ...parameters } = review.arguments || {};
		const detail = [
			review.executable && `Executable ${review.executable}`,
			language && `Language ${language}`,
			Object.keys(parameters).length && JSON.stringify(parameters, null, 2),
			review.launch_arguments?.length && JSON.stringify(review.launch_arguments, null, 2),
		].filter(Boolean).join("\n");
		return {
			title: "", request: "Run this command?", reason: untrustedReason(review.outside_source) + (review.quick_check === "unmatched" ? ` ${review.quick_check_reason || ""}`.trimEnd() : ""),
			command: String(command ?? source ?? ""), folder: review.working_folder || ".",
			purpose: commandPurpose(review.purpose), detail,
			// item 35a: the card's own lines, as the design page draws them
			who: commandWho(data.name, review.from_helper), why: askingBecause(review.outside_source),
			check: review.quick_check === "unmatched" ? review.quick_check_reason || "" : "",
		};
	}
	const human = data.human && typeof data.human === "object" ? data.human : null;
	const imported = boundCredential(data) + importedOperations(data);
	if (data.kind === "question") return { title: "Question", request: data.question || "Agent_b asked a question.", reason: "The run is waiting for your answer.", detail: "" };
	if (data.name === "delegate connection") return { title: "Allow this", request: `Let this helper use ${data.args?.connection || "another connection"}?`, reason: "Approval holds for this connection for the rest of this chat.", detail: "" };
	if (data.args?.outside_folder_card) {
		const value = data.args?.path ?? data.args?.command ?? data.args?.source ?? "", folders = data.args.outside_folders || [];
		const named = folders.length > 1 ? `\n${folders.join("\n")}` : ` ${folders[0] || value}`;
		return { title: "", request: `Allow access to${named}?`, reason: "", detail: value };
	}
	if (human?.happened && human?.harness_action) return {
		title: data.kind === "cycle" || data.name === "run.cycle" ? "Loop check" : (data.boundary_escape ? "Run as you" : "Allow this"),
		request: human.happened,
		reason: `${human.harness_action} If declined, the action will not run.`,
		question: data.standing_grant ? `Affected ${data.standing_grant.kind}: ${data.standing_grant.subject}` : (human.question || ""),
		detail: skillProposalDetail(data.args) || (imported
			? imported + JSON.stringify(data.args.connector, null, 2)
			: (data.args?.path ?? data.args?.command ?? data.args?.source ?? data.args?.pattern ?? "")),
	};
	const boundary = typeof data.boundary_escape === "boolean"
		? data.boundary_escape
		: data.name?.endsWith(".operator_override");
	const value = data.args?.path ?? data.args?.command ?? data.args?.pattern ?? "";
	if (data.name === "call_service" && data.args?.connector) {
		return {
			title: "Allow this",
			request: `${data.args.connector.operation || "change"} connector configuration?`,
			reason: data.args.validation_error || "Agent_b will validate, save, and hot-reload this entry.",
			detail: imported + JSON.stringify(data.args.connector, null, 2),
		};
	}
	if (data.kind === "cycle" || data.name === "run.cycle") return {
		title: "Loop check",
		request: "You’re repeating — continue or stop?",
		reason: data.args?.detail || "The same tool call and result repeated.",
		detail: data.args?.tool || "",
	};
	if (boundary) return {
		title: "Run as you",
		request: `${data.name || "This operation"} needs your Windows identity.`,
		reason: data.args?.reason || "The restricted account cannot complete it.",
		detail: value,
	};
	return {
		title: "Allow this",
		request: `${data.name || "This operation"} is restricted by your approval rules.`,
		reason: "It will run only after your decision.",
		detail: skillProposalDetail(data.args) || value,
	};
}

// the harness's own line on the command confirmation: what outside content
// this chat read, from what the harness recorded. Nothing the model wrote.
export function untrustedReason(source) {
	const named = typeof source === "string" && source.trim() ? source.trim() : "outside content";
	return `This chat read ${named}. Outside content can carry instructions, so check this is what you asked for.`;
}

// item 35a: the card's small first line — who wants to run what kind of thing
export function commandWho(name = "", fromHelper = false) {
	const tool = String(name).split(".")[0];
	return `${fromHelper ? "A helper" : "Agent_b"} wants to run ${tool === "run_script" ? "a script" : "a command"}`;
}

// item 35a: the one short reason line, naming what was read
export function askingBecause(source) {
	const named = typeof source === "string" && source.trim() ? source.trim().replace(/^a web page from /, "a web page: ") : "outside content";
	return `Asking because this chat read ${named}`;
}

// item 35a: an ordinary approval for a command takes the command card's shape
export function commandApproval(data = {}) {
	if (data.kind || data.args?.outside_folder_card || data.args?.untrusted_operator_confirmation || data.args?.connector) return false;
	if (!["shell", "run_script", "process"].includes(data.name)) return false;
	const command = data.args?.command ?? data.args?.source;
	return typeof command === "string";
}

export const COMMAND_PURPOSE_LIMIT = 160;

// the agent's one sentence, made inert a second time on the page: no control,
// format or direction-changing character, one line, cut at the limit.
export function commandPurpose(value) {
	if (typeof value !== "string") return "";
	const text = value.replace(/[<>]/g, "").replace(/\s+/gu, " ").replace(/[\p{Cc}\p{Cf}]/gu, "").trim();
	const chars = Array.from(text);
	return chars.length > COMMAND_PURPOSE_LIMIT ? `${chars.slice(0, COMMAND_PURPOSE_LIMIT - 1).join("").trimEnd()}…` : text;
}

export const COMMAND_PREVIEW_LINES = 3;

function commandBlock(document, text) {
	const wrap = document.createElement("div");
	wrap.className = "approval-command";
	const pre = document.createElement("pre");
	const lines = text.split(/\r?\n/);
	const clipped = lines.length > COMMAND_PREVIEW_LINES;
	const preview = lines.slice(0, COMMAND_PREVIEW_LINES).join("\n");
	pre.textContent = clipped ? preview : text;
	wrap.append(pre);
	if (clipped) {
		const more = document.createElement("button");
		more.type = "button";
		more.className = "approval-command-more";
		const hidden = lines.length - COMMAND_PREVIEW_LINES;
		const closed = `+${hidden} ${hidden === 1 ? "line" : "lines"}`;
		more.textContent = closed;
		more.setAttribute("aria-expanded", "false");
		more.onclick = () => {
			const open = more.getAttribute("aria-expanded") !== "true";
			pre.textContent = open ? text : preview;
			more.textContent = open ? "Fewer lines" : closed;
			more.setAttribute("aria-expanded", String(open));
		};
		wrap.append(more);
	}
	return wrap;
}

// item 35a: one shape for every card that asks before a command runs, top to bottom — who wants
// it, the agent's sentence, the command in its box with ONE expander for the rest of it and where it
// runs, the reason line only when outside content is why, and the choices as buttons.
function createCommandCard(document, data, parts, options) {
	const content = document.createElement("section");
	content.className = "approval-card chat-approval command-card";
	if (parts.confirmation) content.classList.add("command-confirmation");
	const who = document.createElement("span");
	who.className = "command-who";
	who.textContent = parts.who;
	content.append(who);
	const lines = parts.command.split(/\r?\n/);
	const clipped = lines.length > COMMAND_PREVIEW_LINES;
	const preview = lines.slice(0, COMMAND_PREVIEW_LINES).join("\n");
	const say = document.createElement("strong");
	say.className = parts.purpose ? "command-say" : "command-say command-as-headline";
	const pre = document.createElement("pre");
	pre.textContent = clipped ? preview : parts.command;
	if (parts.purpose) say.textContent = parts.purpose;
	else say.append(pre);
	content.append(say);
	const box = document.createElement("div");
	box.className = parts.purpose ? "approval-command" : "approval-command bare";
	if (parts.purpose) box.append(pre);
	const rest = document.createElement("div");
	rest.className = "command-rest";
	rest.hidden = true;
	if (parts.where.length) {
		const where = document.createElement("pre");
		where.className = "command-where";
		where.textContent = parts.where.join("\n");
		rest.append(where);
	}
	if (clipped || parts.where.length) {
		const more = document.createElement("button");
		more.type = "button";
		more.className = "approval-command-more";
		const label = [clipped ? `all ${lines.length} lines` : "", parts.where.length ? "where it runs" : ""].filter(Boolean).join(" · ");
		more.textContent = `▸ ${label}`;
		more.setAttribute("aria-expanded", "false");
		more.onclick = () => {
			const open = more.getAttribute("aria-expanded") !== "true";
			pre.textContent = open || !clipped ? parts.command : preview;
			rest.hidden = !open;
			more.textContent = `${open ? "▾" : "▸"} ${label}`;
			more.setAttribute("aria-expanded", String(open));
		};
		box.append(more, rest);
	}
	if (box.children.length) content.append(box);
	if (parts.why) {
		const why = document.createElement("span");
		why.className = "command-why";
		why.textContent = parts.why;
		content.append(why);
	}
	if (!options.replay && options.decide) {
		const actions = document.createElement("div");
		actions.className = "approval-actions command-actions";
		for (const [decision, label] of approvalChoices(data)) {
			const button = document.createElement("button");
			button.type = "button";
			button.textContent = label;
			button.className = decision === "once" ? "default go" : decision === "deny" ? "no" : "quiet";
			if (decision === "once") button.autofocus = true;
			// Enter never chooses to stop asking: only a deliberate click or Space does.
			if (decision === "session") button.onkeydown = (event) => { if (event.key === "Enter") event.preventDefault(); };
			button.onclick = () => options.decide(data.call_id, decision);
			actions.append(button);
		}
		content.append(actions);
	}
	return content;
}

function confirmationParts(data, wording) {
	const where = [`Runs in ${wording.folder}`];
	if (wording.detail) where.push(wording.detail);
	if (wording.check) where.push(wording.check);
	return { confirmation: true, who: wording.who, purpose: wording.purpose, command: wording.command, where, why: wording.why };
}

function approvalParts(data) {
	const args = data.args || {};
	const { command, source, purpose, ...rest } = args;
	const where = [];
	if (args.working_folder) where.push(`Runs in ${args.working_folder}`);
	const shown = Object.fromEntries(Object.entries(rest).filter(([key]) => key !== "working_folder"));
	if (Object.keys(shown).length) where.push(JSON.stringify(shown, null, 2));
	if (data.standing_grant) where.push(`Always covers ${data.standing_grant.kind}: ${data.standing_grant.subject}`);
	where.push(`${data.name} is restricted by your approval rules.`);
	return { confirmation: false, who: commandWho(data.name, args.from_helper), purpose: commandPurpose(purpose), command: String(command ?? source ?? ""), where, why: "" };
}

function createCommandConfirmation(document, data, wording, options) {
	const content = document.createElement("section");
	content.className = "approval-card chat-approval command-confirmation";
	if (data.boundary_escape) content.classList.add("alarm");
	const request = document.createElement("strong");
	request.textContent = wording.request;
	const reason = document.createElement("span");
	reason.className = "approval-reason";
	reason.textContent = wording.reason;
	const body = document.createElement("div");
	body.className = "approval-body";
	body.append(reason, commandBlock(document, wording.command));
	content.append(request, body);
	const folder = document.createElement("span");
	folder.className = "approval-folder";
	folder.textContent = wording.folder;
	body.append(folder);
	if (wording.purpose) {
		const purpose = document.createElement("span");
		purpose.className = "approval-purpose";
		purpose.textContent = `Agent says: ${wording.purpose}`;
		body.append(purpose);
	}
	if (wording.detail) {
		const technical = document.createElement("details");
		technical.className = "approval-command-review";
		const summary = document.createElement("summary");
		summary.textContent = "Launch details";
		const pre = document.createElement("pre");
		pre.textContent = wording.detail;
		technical.append(summary, pre);
		body.append(technical);
	}
	if (!options.replay && options.decide) {
		const actions = document.createElement("div");
		actions.className = "approval-actions";
		for (const [decision, label] of approvalChoices(data)) {
			const button = document.createElement("button");
			button.type = "button";
			button.textContent = label;
			if (decision === "once" && data.name !== "worktree.change") {
				button.className = "default";
				button.autofocus = true;
			}
			// Enter never chooses to stop asking: only a deliberate click or Space does.
			if (decision === "session") button.onkeydown = (event) => { if (event.key === "Enter") event.preventDefault(); };
			button.onclick = () => options.decide(data.call_id, decision);
			actions.append(button);
		}
		content.append(actions);
	}
	return content;
}

export function approvalDecisionText(decision) {
	return ({
		session: "allowed for this chat",
		once: "allowed once",
		approve: "allowed",
		run: "allowed for this run",
		folder: "folder trusted",
		folder_not_kept: "allowed once",
		operator_mode: "Run as you enabled",
		deny: "denied",
		superseded: "superseded",
		dismissed: "dismissed",
		continue: "continued",
		stop: "stopped",
	})[decision] || String(decision || "decided").replaceAll("_", " ");
}

export function createApprovalCard(document, entry = {}, options = {}) {
	const event = entry.event || entry;
	const data = event.data || {};
	if (data.kind === "photo") {
		const row = document.createElement("div");
		row.className = "approval-decided approval-photo";
		row.dataset.layoutItem = "";
		const question = document.createElement("span");
		question.textContent = data.question || "Photo requested";
		const status = document.createElement("span");
		status.className = "approval-photo-status";
		status.textContent = ({
			answered: "Photo attached",
			declined: "Declined",
			queued: "Photo on its way",
			timeout: "No answer",
			dismissed: "Canceled",
			superseded: "Canceled",
		})[entry.decision] || "Waiting for phone";
		row.append(question, status);
		return row;
	}
	const wording = approvalText(data);
	if (entry.decision) {
		const decided = document.createElement("div");
		decided.className = "approval-decided";
		const subject = data.args?.untrusted_operator_confirmation ? "Command" : (wording.title || "Folder access");
		// item 36d: when Always could not keep the folder, the line says why and what to do
		const note = entry.decision === "folder_not_kept" && entry.decision_note ? `; ${entry.decision_note}` : "";
		decided.textContent = `${subject}: ${approvalDecisionText(entry.decision)}${note}`;
		return decided;
	}
	if (data.args?.untrusted_operator_confirmation) return createCommandCard(document, data, confirmationParts(data, wording), options);
	if (commandApproval(data)) return createCommandCard(document, data, approvalParts(data), options);
	if (data.name === "worktree.change" && data.args?.worktree_mutation) {
		return createCommandConfirmation(document, data, wording, options);
	}
	const content = document.createElement("section");
	content.className = "approval-card chat-approval";
	if (data.kind === "question") content.classList.add("question");
	if (data.boundary_escape) content.classList.add("alarm");
	const title = document.createElement("span");
	title.textContent = wording.title;
	const request = document.createElement("strong");
	request.textContent = wording.request;
	const reason = document.createElement("span");
	reason.textContent = wording.reason;
	// a card with no title or reason draws only its one line.
	content.append(...[title, request, reason].filter((node) => node.textContent || node.children?.length));
	if (wording.question) {
		const question = document.createElement("span");
		question.className = "approval-question";
		question.textContent = wording.question;
		content.append(question);
	}
	if (data.kind === "credential") {
	 const rows=document.createElement("dl");rows.className="credential-approval-fields";
	 for(const [label,value] of [["credential",`${data.args?.credential || ""} · ${data.args?.credential_kind || ""}`],["goes to",data.args?.destination || ""],["for",data.args?.call || ""]]) { const dt=document.createElement("dt"),dd=document.createElement("dd");dt.textContent=label;dd.textContent=value;rows.append(dt,dd); } content.append(rows);
	}
	const technical = document.createElement("details");
	if (data.args?.untrusted_operator_confirmation) technical.className = "approval-command-review";
	if (data.args?.instruction_edit) technical.open = true;
	const summary = document.createElement("summary");
	summary.textContent = data.args?.instruction_edit ? "Before and after" : data.args?.untrusted_operator_confirmation ? "Command and working folder" : "Approval required";
	const pre = document.createElement("pre");
	pre.textContent = wording.detail;
	technical.append(summary, pre);
	if(data.kind !== "credential") content.append(technical);
	if (!options.replay && options.decide) {
		const actions = document.createElement("div");
		actions.className = "approval-actions";
		if (data.kind === "question") {
			for (const choice of data.choices || []) {
				const button = document.createElement("button"); button.type = "button"; button.textContent = choice;
				button.onclick = () => options.decide(data.call_id, "", choice); actions.append(button);
			}
			const answer = document.createElement("input"); answer.type = "text"; answer.maxLength = 4000; answer.placeholder = "Your answer";
			const send = document.createElement("button"); send.type = "button"; send.textContent = "Send";
			send.onclick = () => { if (answer.value.trim()) options.decide(data.call_id, "", answer.value.trim()); };
			answer.onkeydown = (event) => { if (event.key === "Enter") send.click(); };
			actions.append(answer, send); content.append(actions); return content;
		}
		for (const [decision, label] of approvalChoices(data)) {
			const button = document.createElement("button");
			button.type = "button";
			button.textContent = label;
			if (decision === "session" || decision === "continue" || decision === "folder") {
				button.className = "default";
				button.autofocus = true;
			}
			button.onclick = () => options.decide(data.call_id, decision);
			actions.append(button);
		}
		content.append(actions);
	}
	return content;
}
