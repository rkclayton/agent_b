export function shellGrantApproval(data = {}) {
  const boundary = typeof data.boundary_escape === "boolean"
    ? data.boundary_escape
    : data.name?.endsWith(".operator_override");
  return (!boundary && data.name === "shell")
    || data.name === "shell.operator_override"
    || data.name === "shell.operator_command";
}

export function approvalChoices(data = {}) {
    if (Array.isArray(data.approval_choices)) return data.approval_choices;
    if (data.args?.instruction_edit) return [["once", "Apply"], ["deny", "Dismiss"]];
    if (data.kind === "cycle" || data.name === "run.cycle") return [["continue", "Continue"], ["stop", "Stop"]];
    const choices = [["once", "Allow once"], ["session", "For this chat"]];
    if (!data.args?.untrusted_operator_confirmation) {
        if (data.args?.outside_folders?.length) choices.push(["folder", "Always: this folder"]);
        else if (data.standing_grant) {
            const thing = { command: "this command", folder: "this path", host: "this host", repo: "this repo", connector: "this connector", key: "this key here" }[data.standing_grant.kind] || "this target";
            choices.push(["approve", `Always: ${thing}`]);
        }
    }
    return [...choices, ["deny", "Deny"]];
}

// item 3bo: a card's title says what is asked, in the same words everywhere
export function cardTitle(data = {}) {
	if (data.kind === "cycle" || data.name === "run.cycle") return "Loop check";
	const tool = String(data.name || "").split(".")[0];
	if (data.boundary_escape || data.args?.outside_folder_card) return "Use folder outside this chat's folder";
	if (data.kind === "credential" || data.args?.credential) return "Use stored login";
	if (data.name === "delegate connection") return "Use another model";
	if (tool === "shell" || tool === "run_script" || tool === "process") return "Run command";
	if (tool === "call_service" && data.args?.connector) return "Change connector";
	return `Use ${tool.replaceAll("_", " ") || "tool"}`;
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
			"After approval, complete sign-in in Settings › Keys and sign-ins.",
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
		"agent_b sends the connector's own credential, never the document's.",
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
	if (data.args?.contained_run_as_user) {
		const command=data.args.command||data.args.source||data.args.path||data.name;
		return {title:"Run as you",request:"Run as you: "+command,reason:"",detail:""};
	}
	if (data.args?.instruction_edit) return { title: "Agent instructions", request: "Apply these instructions?", reason: "", detail: `Before\n${data.args.before || "—"}\n\nAfter\n${data.args.after}` };
	if (data.kind === "agent_job") return { title: `Job from ${data.args?.from || "another agent"}`, request: data.args?.task || "", reason: "", detail: "" };
	if (data.kind === "credential") return { title: "", request: "Use stored login?", reason: "", detail: "" };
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
	if (data.kind === "question") return { title: "Question", request: data.question || "agent_b asked a question.", reason: "Waiting for your answer.", detail: "" };
	if (data.name === "delegate connection") return { title: cardTitle(data), request: `Let this helper use ${data.args?.connection || "another connection"}?`, reason: "Approval holds for this connection for the rest of this chat.", detail: "" };
	if (data.args?.outside_folder_card) {
		const value = data.args?.path ?? data.args?.command ?? data.args?.source ?? "", folders = data.args.outside_folders || [];
		const named = folders.length > 1 ? `\n${folders.join("\n")}` : ` ${folders[0] || value}`;
		return { title: "", request: `Allow access to${named}?`, reason: "", detail: value };
	}
	if (human?.happened && human?.harness_action) return {
		title: cardTitle(data),
		request: human.happened.replace(/\bThe harness\b/gi,"agent_b"),
		reason: /harness/i.test(human.harness_action) ? "Nothing has changed yet." : human.harness_action,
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
			title: cardTitle(data),
			request: `${data.args.connector.operation || "change"} connector configuration?`,
			reason: data.args.validation_error || "agent_b will validate, save, and hot-reload this entry.",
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
		title: cardTitle({ ...data, boundary_escape: true }),
		request: `${data.name || "This operation"} needs access outside its folder.`,
		reason: data.args?.reason || "The path is outside the chat folder.",
		detail: value,
	};
	return {
		title: cardTitle(data),
		request: `${String(data.name || "This request").replaceAll("_"," ")} needs your approval.`,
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
	return `${fromHelper ? "A helper" : "agent_b"} wants to run ${tool === "run_script" ? "a script" : "a command"}`;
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
		const label = "Details";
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
			const primary = decision === "once" || decision === "continue";
            button.className = primary ? "default go" : ["deny", "stop"].includes(decision) ? "no" : "quiet";
            if (primary) button.autofocus = true;
			// Enter never chooses to stop asking: only a deliberate click or Space does.
			if (["session", "approve", "always", "folder"].includes(decision)) button.onkeydown = (event) => { if (event.key === "Enter") event.preventDefault(); };
			button.onclick = () => options.decide(data.call_id, decision);
			actions.append(button);
		}
		content.append(actions);
	}
	return content;
}

// item 3cj: a job another agent sent, who from and to, what it asks, and when it runs unanswered
function createJobCard(document, data, options) {
	const args = data.args || {};
	const facts = [args.files ? `${args.files} file${args.files === 1 ? "" : "s"} attached` : "", `hop ${args.hop} of ${args.limit}`, args.from_title ? `from the chat "${args.from_title}"` : ""].filter(Boolean).join(" · ");
	const card = createCommandCard(document, data, { who: `From ${args.from} to ${args.to}`, purpose: args.task, command: facts, where: [], why: args.outside ? askingBecause(args.outside).replace("this chat", `${args.from}'s chat`) : "" }, options);
	const ends = Date.parse(data.runs_at || "");
	if (!ends || options.replay) return card;
	const timer = document.createElement("span");
	timer.className = "job-timer";
	const tick = () => {
		const left = Math.max(0, Math.ceil((ends - Date.now()) / 1000));
		timer.textContent = `runs in ${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}`;
		// a card that has left the page takes its clock with it
		if (left && (timer.isConnected || !timer.shown)) setTimeout(tick, 1000);
		timer.shown ||= timer.isConnected;
	};
	tick();
	(card.querySelector(".approval-actions") || card).append(timer);
	return card;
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
	const shown = Object.fromEntries(Object.entries(rest).filter(([key]) => key !== "working_folder" && key !== "command_scope"));
	if (Object.keys(shown).length) where.push(JSON.stringify(shown, null, 2));
	if (data.standing_grant) where.push(`Always covers ${data.standing_grant.kind}: ${data.standing_grant.subject}`);
	where.push(`${data.name} is restricted by your approval rules.`);
	return { confirmation: false, who: commandWho(data.name, args.from_helper), purpose: commandPurpose(purpose), command: String(command ?? source ?? ""), where, why: data.outside_source ? askingBecause(data.outside_source) : "" };
}

function permissionParts(data, wording) {
    const args = data.args || {};
    let who = "agent_b wants your approval";
    let detail = wording.detail || wording.command || "";
    if (data.kind === "credential") {
        who = "agent_b wants to use a saved credential";
        detail = `${args.credential || ""} -> ${args.destination || ""}`;
    } else if (args.outside_folder_card) who = "agent_b wants to work outside its folder";
    else if (data.name === "call_service") {
        who = "agent_b wants to call a service";
        if (!args.connector) detail = [args.method, args.approval_host || args.url || args.service, args.path].filter(Boolean).join(" ");
    } else if (data.name === "worktree.change") who = "agent_b wants to change a worktree";
    else if (args.instruction_edit) {
        who = "agent_b suggests an instruction edit";
        detail = `After\n${args.after || ""}\n\nBefore\n${args.before || "—"}`;
    } else if (data.kind === "cycle" || data.name === "run.cycle") {
        who = "agent_b has been working for a while";
        detail = args.detail || wording.detail;
    }
    const where = [wording.reason, wording.question, wording.folder, data.kind === "credential" && args.call].filter(Boolean);
    if (data.name === "call_service" && !args.connector) where.push(JSON.stringify(args, null, 2));
    if (args.outside_folders?.length) where.push(args.outside_folders.join("\n"));
    if (data.standing_grant) where.push(`Always covers ${data.standing_grant.kind}: ${data.standing_grant.subject}`);
    return { who, purpose: commandPurpose(args.purpose) || wording.request, command: String(detail), where, why: data.outside_source || args.outside_source ? askingBecause(data.outside_source || args.outside_source) : "" };
}

export function approvalDecisionText(decision) {
	return ({
		session: "allowed for this chat",
		once: "allowed once",
		approve: "always allowed",
		run: "allowed for this run",
		folder: "always allowed",
		folder_not_kept: "allowed once",
		operator_mode: "Folder access enabled",
		deny: "denied",
		superseded: "superseded",
		dismissed: "dismissed",
		timeout: "ran without your answer",
		continue: "continued",
		stop: "stopped",
	})[decision] || String(decision || "decided").replaceAll("_", " ");
}

export function createApprovalCard(document, entry = {}, options = {}) {
	const event = entry.event || entry;
	const data = event.data || {};
	if (data.kind === "photo" || data.kind === "network") {
		const network = data.kind === "network";
		const row = document.createElement("div");
		row.className = "approval-decided approval-photo";
		row.dataset.layoutItem = "";
		const question = document.createElement("span");
		question.textContent = data.question || (network ? "Network reading requested" : "Photo requested");
		const status = document.createElement("span");
		status.className = "approval-photo-status";
		status.textContent = ({
			answered: "Photo attached",
			sent: "Network reading sent",
			expired: "No answer",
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
		const subject = data.args?.untrusted_operator_confirmation ? "Command" : (wording.title || cardTitle(data));
		// item 36d: when Always could not keep the folder, the line says why and what to do
		const note = entry.decision === "folder_not_kept" && entry.decision_note ? `; ${entry.decision_note}` : "";
		decided.textContent = `${subject}: ${approvalDecisionText(entry.decision)}${note}`;
		return decided;
	}
	if (data.args?.untrusted_operator_confirmation) return createCommandCard(document, data, confirmationParts(data, wording), options);
	if (commandApproval(data)) return createCommandCard(document, data, approvalParts(data), options);
	if (data.kind === "agent_job") return createJobCard(document, data, options);
	if (data.kind !== "question") return createCommandCard(document, data, permissionParts(data, wording), options);
	const content = document.createElement("section");
	content.className = "approval-card chat-approval command-card question";
	if (data.boundary_escape) content.classList.add("alarm");
	const title = document.createElement("span");
	title.className = "command-who";
    title.textContent = "agent_b asks a question";
	const request = document.createElement("strong");
	request.className = "command-say";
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
	if (!options.replay && options.decide) {
		const actions = document.createElement("div");
		actions.className = "approval-actions command-actions";
		{
			for (const choice of data.choices || []) {
				const button = document.createElement("button"); button.type = "button"; button.textContent = choice;
				button.onclick = () => options.decide(data.call_id, "", choice); actions.append(button);
			}
			// item 3c4: a field on its own line that grows with a pasted answer and keeps its lines
			const answer = document.createElement("textarea"); answer.rows = 1; answer.maxLength = 4000; answer.placeholder = "Your answer"; answer.className = "approval-answer";
			const send = document.createElement("button"); send.type = "button"; send.textContent = "Send"; send.className = "default go";
			send.onclick = () => { if (answer.value.trim()) options.decide(data.call_id, "", answer.value.trim()); };
			answer.onkeydown = (event) => { if (event.key === "Enter" && !event.shiftKey && !event.isComposing) { event.preventDefault(); send.click(); } };
			// item 3c8: the x closes the question unanswered and the agent goes on
			const skip = document.createElement("button"); skip.type = "button"; skip.className = "approval-skip"; skip.textContent = "×"; skip.title = "Skip this question"; skip.setAttribute("aria-label", "Skip this question");
			skip.onclick = () => options.decide(data.call_id, "deny");
			// item 3cb: Simplify closes it too, and the agent asks again in plain words
			const simplify = document.createElement("button"); simplify.type = "button"; simplify.className = "approval-simplify"; simplify.textContent = "Simplify";
			simplify.onclick = () => options.decide(data.call_id, "simplify");
			actions.append(answer, simplify, send); content.append(skip, actions); return content;
		}

	}
	return content;
}
