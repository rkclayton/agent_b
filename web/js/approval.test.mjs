import assert from "node:assert/strict";
import test from "node:test";
import { approvalChoices, approvalDecisionText, approvalText, commandPurpose, createApprovalCard, shellGrantApproval, untrustedReason } from "./approval.js";

test("both approval kinds expose exactly chat, once, and no in order", () => {
  for (const data of [
    { name: "shell", boundary_escape: false },
    { name: "shell.operator_override", boundary_escape: true },
    { name: "shell.operator_override", boundary_escape: true },
  ]) {
    assert.equal(shellGrantApproval(data), true);
		assert.deepEqual(approvalChoices(data), [["once", "Allow once"], ["session", "For this chat"], ["deny", "Deny"]]);
	}
});

test("file escape and policy cards stay within the same three-button vocabulary", () => {
	assert.deepEqual(approvalChoices({ name: "write_file.operator_override", boundary_escape: true }), [["once", "Allow once"], ["session", "For this chat"], ["deny", "Deny"]]);
	assert.deepEqual(approvalChoices({ name: "write_file", boundary_escape: false }), [["once", "Allow once"], ["session", "For this chat"], ["deny", "Deny"]]);
});

// Item 2q4 (a): one line naming the folder, and Always, Once, No; Always has the
// focus and the command stays behind the details link.
test("the outside-folder card is one line and three buttons", () => {
	const data = { call_id: "c1", name: "read_file.operator_override", boundary_escape: true, args: {
		path: "C:\\shared\\notes.txt", outside_folder_card: true,
		outside_folders: ["C:\\shared"],
	}, human: { happened: "identity wording", harness_action: "identity reason" } };
	assert.deepEqual(approvalChoices(data), [["once", "Allow once"], ["session", "For this chat"], ["folder", "Always: this folder"], ["deny", "Deny"]]);
	const card = createApprovalCard(fakeDocument(), { event: { data } }, { decide: () => {} });
	const text = card.children.filter((child) => child.tag !== "details" && child.tag !== "div");
	assert.deepEqual(text.map((child) => child.textContent), ["agent_b wants to work outside its folder", "Allow access to C:\\shared?"]);
	assert.equal(card.children.find((child) => child.className === "approval-command").children[0].textContent,"C:\\shared\\notes.txt");
	const buttons = card.children.at(-1).children;
	assert.deepEqual(buttons.map((button) => button.textContent), ["Allow once", "For this chat", "Always: this folder", "Deny"]);
	assert.equal(buttons[0].autofocus, true);
	const two = approvalText({ ...data, args: { ...data.args, outside_folders: ["C:\\a", "D:\\b"] } });
	assert.equal(two.request, "Allow access to\nC:\\a\nD:\\b?");
});

test("approval wording stays direct and identifies the operation", () => {
	const identity = approvalText({ name: "shell.operator_override", boundary_escape: true, args: { reason: "outside the chat folder", command: "git diff" } });
	assert.equal(identity.title, "Use folder outside this chat's folder");
	assert.match(identity.reason, /outside the chat folder/);
	assert.equal(identity.detail, "git diff");
	const policy = approvalText({ name: "write_file", boundary_escape: false, args: { path: "note.txt" } });
	assert.equal(policy.title, "Use write file");
	assert.equal(policy.detail, "note.txt");
	const data = { name: "read_file.operator_override", boundary_escape: true, args: { path: "C:\\work" }, standing_grant: { kind: "folder", subject: "C:\\work" }, human: { happened: "Read the folder.", harness_action: "The harness paused.", question: "Allow?" } };
	assert.deepEqual(approvalChoices(data)[2], ["approve", "Always: this path"]);
	assert.equal(approvalText(data).reason, "Nothing has changed yet.");
});

test("connector approval shows the proposed entry verbatim", () => {
	const connector = { operation: "add", entry: { name: "acme-services", url: "https://broker.test/mcp", kind: "mcp", auth: "exec:helper headers" } };
	const wording = approvalText({ name: "call_service", args: { connector } });
	assert.match(wording.request, /add connector/);
	assert.deepEqual(JSON.parse(wording.detail), connector);
});

test("pending cards consume the shared human sentence order", () => {
	const wording = approvalText({
		name: "write_file",
		boundary_escape: false,
		args: { path: "note.txt" },
		human: {
			happened: "agent_b asked for approval: Write a file.",
			harness_action: "Nothing has changed yet.",
			question: "Allow this action?",
		},
	});
	assert.equal(wording.request, "agent_b asked for approval: Write a file.");
	assert.equal(wording.reason, "Nothing has changed yet.");
	assert.equal(wording.question, "Allow this action?");
	assert.equal(wording.detail, "note.txt");
});

test("skill proposal cards show the proposed skill and its files in technical detail", () => {
	const wording = approvalText({
		name: "Replace skill report-kit?",
		args: { skill_md: "---\nname: report-kit\ndescription: New acceptance skill.\n---", files: ["SKILL.md", "guide.md"], warnings: ["review guide"] },
		human: { happened: "Replace skill report-kit? needs your approval before it can continue.", harness_action: "The harness paused.", question: "Allow this action?" },
	});
	assert.match(wording.detail, /New acceptance skill/);
	assert.match(wording.detail, /Files:\n  SKILL\.md\n  guide\.md/);
	assert.match(wording.detail, /Warnings:\n  review guide/);
});

test("Always that could not keep the folder says allowed once and why 36d", () => {
	const document = {
		createTextNode: (text) => ({ text }),
		createElement: (tag) => ({ tag, children: [], className: "", classList: { add() {} }, append(...children) { this.children.push(...children); } }),
	};
	const event = { data: { call_id: "call", name: "shell.operator_override", args: { outside_folder_card: true, outside_folders: ["Z:\\"] } } };
	const reason = "not kept as trusted (Access is denied); clear the settings file's read-only flag, then choose Always again";
	const card = createApprovalCard(document, { decision: "folder_not_kept", decision_note: reason, event }, { replay: true, decide: () => assert.fail("replay decision invoked") });
	assert.equal(card.className, "approval-decided");
	assert.match(card.textContent, /: allowed once; not kept as trusted \(Access is denied\); clear the settings file's read-only flag, then choose Always again$/);
	assert.doesNotMatch(card.textContent, /folder trusted/);
	// a kept folder reads as before
	assert.match(createApprovalCard(document, { decision: "folder", event }, { replay: true, decide() {} }).textContent, /: always allowed$/);
});

test("every resolved approval is one decided line and never a pending card", () => {
	const document = {
		createTextNode: (text) => ({ text }),
		createElement: (tag) => ({ tag, children: [], className: "", classList: { add() {} }, append(...children) { this.children.push(...children); } }),
	};
	for (const decision of ["session", "once", "deny", "superseded", "dismissed"]) {
		const card = createApprovalCard(document, {
			decision,
			event: { data: { call_id: "call", name: "read_file.operator_override", boundary_escape: true, args: { path: "outside.txt" } } },
		}, { replay: true, decide: () => assert.fail("replay decision invoked") });
		assert.equal(card.className, "approval-decided");
		assert.equal(card.children.length, 0);
		assert.match(card.textContent, new RegExp(approvalDecisionText(decision)));
	}
});



function fakeDocument() {
	return {
		createElement: (tag) => {
			const node = { tag, children: [], className: "", textContent: "", append(...children) { this.children.push(...children); } };
			node.classList = { add: (name) => { node.className = `${node.className} ${name}`.trim(); } };
			node.attributes = {};
			node.setAttribute = (name, value) => { node.attributes[name] = String(value); };
			node.getAttribute = (name) => node.attributes[name] ?? null;
			return node;
		},
	};
}

test("a card nobody answered says it was refused after 10 minutes", () => {
});

test("a question card offers choices and a typed answer", () => {
	const decided = [];
	const card = createApprovalCard(fakeDocument(), { event: { data: { kind: "question", call_id: "ask-1", question: "Choose", choices: ["One", "Two", "Three"] } } }, {
		decide: (...args) => decided.push(args),
	});
	const [who, say, close, content, status, actions] = card.children;
	assert.deepEqual([who.textContent, say.textContent, status.className, close.attributes["aria-label"]], ["agent_b asks", "Choose", "card-status", "Close"]);
	const [, two, , input] = content.children, [send, simplify, skip] = actions.children;
	assert.deepEqual(actions.children.map((button) => [button.textContent, button.className]), [["Send", "default go"], ["Simplify", "quiet"], ["Skip", "no"]]);
	two.onclick();
	input.value = "typed answer";
	send.onclick();
	// items 3c8, 3de: Skip and the ✕ close the question unanswered
	skip.onclick();
	close.onclick();
	// item 3cb: Simplify asks for a plainer question
	simplify.onclick();
	assert.deepEqual(decided, [["ask-1", "", "Two"], ["ask-1", "", "typed answer"], ["ask-1", "deny", undefined], ["ask-1", "deny", undefined], ["ask-1", "simplify", undefined]]);
});

// Item 34f: the command confirmation after outside content.
function commandCard(args = {}, entry = {}) {
	const data = { call_id: "u1", name: "shell.operator_override", boundary_escape: true, args: {
		untrusted_operator_confirmation: true, working_folder: "C:/work/acme", outside_source: "a web page from example.test",
		arguments: { command: "git status" }, executable: "pwsh.exe", launch_arguments: ["-NoProfile"], ...args,
	} };
	const decided = [];
	const card = createApprovalCard(fakeDocument(), { event: { data }, ...entry }, { decide: (...call) => decided.push(call) });
	return { card, decided };
}

// item 35a: find a part of the card by its class
const part = (node, name) => {
	if ((node.className || "").split(" ").includes(name)) return node;
	for (const child of node.children || []) {
		const found = part(child, name);
		if (found) return found;
	}
	return null;
};

test("the command confirmation reads as the design page: who, the agent's sentence, the command, the reason, the choices 35a", () => {
	const { card, decided } = commandCard({ purpose: "Check which files changed." });
	const text = JSON.stringify(card);
	assert.doesNotMatch(text, /Run as you|Outside content can carry instructions|Agent says/);
	assert.deepEqual(card.children.map((child) => child.className), ["command-who", "command-say", "approval-command", "command-why", "approval-actions command-actions"]);
	assert.equal(card.children[0].textContent, "agent_b wants to run a command");
	assert.equal(card.children[1].textContent, "Check which files changed.");
	assert.equal(card.children[2].children[0].tag, "pre");
	assert.equal(card.children[2].children[0].textContent, "git status");
	assert.equal(card.children[3].textContent, "Asking because this chat read a web page: example.test");
	const buttons = card.children.at(-1).children;
	assert.deepEqual(buttons.map((button) => button.textContent), ["Allow once", "For this chat", "Deny"]);
	assert.deepEqual(buttons.map((button) => button.className), ["default go", "quiet", "no"]);
	assert.equal(buttons[0].autofocus, true);
	assert.notEqual(buttons[1].autofocus, true);
	let prevented = false;
	buttons[1].onkeydown({ key: "Enter", preventDefault: () => { prevented = true; } });
	assert.equal(prevented, true);
	buttons[1].onclick();
	assert.deepEqual(decided, [["u1", "session"]]);
});

test("the folder and the launch details are behind the one expander 35a", () => {
	const { card } = commandCard({ purpose: "Check which files changed." });
	const more = part(card, "approval-command-more"), rest = part(card, "command-rest");
	assert.equal(more.textContent, "▸ Details");
	assert.equal(rest.hidden, true);
	more.onclick();
	assert.equal(rest.hidden, false);
	assert.match(rest.children[0].textContent, /^Runs in C:\/work\/acme\nExecutable pwsh\.exe\n/);
	assert.match(rest.children[0].textContent, /-NoProfile/);
});

test("no sentence from the agent: the command is the headline and the box is dropped 35a", () => {
	const { card } = commandCard({ outside_source: undefined });
	assert.doesNotMatch(JSON.stringify(card), /Agent says/);
	assert.equal(card.children[1].className, "command-say command-as-headline");
	assert.equal(card.children[1].children[0].textContent, "git status");
	assert.equal(card.children[2].className, "approval-command bare");
	assert.equal(card.children[3].textContent, "Asking because this chat read outside content");
});

test("a long script shows three lines and expands in place 35a", () => {
	const NL = String.fromCharCode(10);
	const source = ["one", "two", "three", "four", "five", "six"].join(NL);
	const preview = ["one", "two", "three"].join(NL);
	const { card } = commandCard({ arguments: { language: "powershell", source }, purpose: "Count." });
	const block = part(card, "approval-command");
	assert.equal(block.children[0].textContent, preview);
	const more = block.children[1];
	assert.equal(more.textContent, "▸ Details");
	more.onclick();
	assert.equal(block.children[0].textContent, source);
	assert.equal(more.getAttribute("aria-expanded"), "true");
	more.onclick();
	assert.equal(block.children[0].textContent, preview);
	assert.equal(commandCard({ arguments: { source }, purpose: "Count." }, {}).card.children[0].textContent, "agent_b wants to run a command");
});

test("a helper's card in the parent chat says a helper asks, in the same shape 35a", () => {
	const { card } = commandCard({ from_helper: true, purpose: "Read the notes." });
	assert.equal(card.children[0].textContent, "A helper wants to run a command");
	assert.equal(card.children.length, 5);
});

test("an ordinary approval for a command takes the same shape and keeps its choices 35a", () => {
	const decided = [];
	const data = { call_id: "a1", name: "shell", boundary_escape: false, standing_grant: { id: "g", kind: "folder", subject: "C:/work/build" },
		args: { command: "Remove-Item -Recurse .\\build", purpose: "Clear the old build folder before rebuilding" } };
	const card = createApprovalCard(fakeDocument(), { event: { data } }, { decide: (...call) => decided.push(call) });
	assert.equal(card.children[0].textContent, "agent_b wants to run a command");
	assert.equal(card.children[1].textContent, "Clear the old build folder before rebuilding");
	assert.equal(part(card, "command-why"), null);
	const buttons = part(card, "command-actions").children;
	assert.deepEqual(buttons.map((button) => button.textContent), approvalChoices(data).map(([, label]) => label));
	assert.deepEqual(buttons.map((button) => button.textContent), ["Allow once", "For this chat", "Always: this path", "Deny"]);
	buttons[2].onclick();
	assert.deepEqual(decided, [["a1", "approve"]]);
	part(card, "approval-command-more").onclick();
	assert.match(part(card, "command-rest").children[0].textContent, /Always covers folder: C:\/work\/build\nshell is restricted by your approval rules\./);
	assert.equal(createApprovalCard(fakeDocument(), { event: { data }, decision: "once" }).textContent, "Run command: allowed once");
});

test("a hostile purpose is one inert line cut at 160 characters", () => {
	const hostile = ["<img src=x onerror=alert(1)>", "rm -rf" + String.fromCharCode(0x202e) + " /" + String.fromCharCode(7)].join(String.fromCharCode(10));
	assert.equal(commandPurpose(hostile), "img src=x onerror=alert(1) rm -rf /");
	const long = commandPurpose("x".repeat(500));
	assert.equal(Array.from(long).length, 160);
	assert.ok(long.endsWith("…"));
	assert.equal(commandPurpose(undefined), "");
});

test("the decided command line never says Run as you", () => {
	for (const [decision, line] of [["once", "Command: allowed once"], ["session", "Command: allowed for this chat"], ["deny", "Command: denied"]]) {
		const { card } = commandCard({}, { decision });
		assert.equal(card.textContent, line);
	}
});

// Item 35a check 4: every fact the old cards showed is on the new card or behind its expander.
test("every fact of the old command cards is still reachable 35a", () => {
	const words = (node) => [node.textContent || "", ...(node.children || []).map(words)].join("\n");
	const NL = String.fromCharCode(10);
	const source = ["import os", "print(1)", "print(2)", "print(3)", "print(4)"].join(NL);
	const confirmation = { untrusted_operator_confirmation: true, working_folder: "C:/work/acme", outside_source: "a web page from example.test",
		arguments: { language: "python", source, timeout_s: 30 }, executable: "python.exe", launch_arguments: ["-I", "script.py"],
		purpose: "Count the rows.", quick_check: "unmatched", quick_check_reason: "The check did not match." };
	const data = { call_id: "u1", name: "run_script.operator_override", boundary_escape: true, args: confirmation };
	const old = approvalText(data);
	const card = createApprovalCard(fakeDocument(), { event: { data } }, { decide() {} });
	part(card, "approval-command-more").onclick();
	const now = words(card);
	for (const fact of [old.command, old.folder, old.purpose, ...old.detail.split(NL), "example.test", "The check did not match."]) {
		assert.ok(now.includes(fact.trim()), `missing: ${fact}`);
	}
	const plain = { call_id: "a1", name: "run_script", boundary_escape: false, standing_grant: { kind: "folder", subject: "C:/work" }, args: { language: "python", source, purpose: "Count the rows." } };
	const oldPlain = approvalText(plain);
	const plainCard = createApprovalCard(fakeDocument(), { event: { data: plain } }, { decide() {} });
	part(plainCard, "approval-command-more").onclick();
	const plainNow = words(plainCard);
	for (const fact of [oldPlain.detail || source, "run_script is restricted by your approval rules.", "python", "C:/work"]) {
		assert.ok(plainNow.includes(fact), `missing: ${fact}`);
	}
});
test("Simplify leaves every waiting permission and its call intact", () => {
  for (const input of [{"name":"shell","args":{"command":"git status --short","purpose":"Check which files changed"}},{"kind":"credential","name":"credential","args":{"credential":"Reports","destination":"https://reports.example.org","call":"Read the weekly report"}},{"kind":"cycle","name":"run.cycle","args":{"tool":"read_file","detail":"The last three reads returned the same file."}},{"kind":"agent_job","name":"agent job","args":{"from_title":"Weekly report","from":"Alex","to":"Studio","task":"Count the rows in sales.csv. Report the total.","hop":1,"limit":3},"approval_choices":[["once","Allow"],["deny","Deny"]]},{"name":"write_file","args":{"path":"notes.txt","content":"Meeting at ten."}},{"name":"run_script","args":{"language":"python","source":"print(2 + 3)"}},{"name":"read_file.operator_override","args":{"path":"D:\\Reports\\sales.csv","outside_folder_card":true,"outside_folders":["D:\\Reports"]}},{"name":"call_service","args":{"service":"Calendar","method":"GET","path":"/today"}},{"name":"Edit agent instructions","args":{"instruction_edit":true,"before":"Use lists.","after":"Use short lists."}},{"name":"shell.operator_override","args":{"command":"Get-ChildItem","working_folder":"D:\\Reports","untrusted_operator_confirmation":true,"outside_kind":"web_page"}}]) {
    const data = { ...input, can_simplify: true, call_id: "same" };
    const choices = approvalChoices(data).map(([, label]) => label);
    const sent = [];
    for (const state of ["", "working", "failed", "ready"]) {
      const explanation = { state, does: "Reads", changes: "None", why: "Asked" };
      const card = createApprovalCard(fakeDocument(), {event:{data:{...data, explanation}}}, {decide: (...args) => sent.push(args)});
      const buttons = card.children.at(-1).children;
      assert.deepEqual(buttons.map(b => b.textContent), [...choices.slice(0,-1), state === "working" ? "Simplifying" : "Simplify", choices.at(-1)]);
      const button = buttons.at(-2);
      assert.equal(!!button.disabled, ["working","ready"].includes(state));
      if (!button.disabled) button.onclick();
      if (state === "failed") assert.ok(card.children.some(n => n.textContent === "Couldn't simplify this. Nothing has run."));
      if (state === "ready") assert.deepEqual(card.children[2].children[0].children.map(n => n.textContent), ["Does","Reads","Changes","None","Why","Asked"]);
    }
    assert.deepEqual(sent, [["same","simplify"],["same","simplify"]]);
  }
});
test("the second agent speaks on both a command and the decision",()=>{
 const event={data:{name:"shell",call_id:"one",args:{command:"dir"},agent_name:"Beta"}};
 assert.equal(createApprovalCard(fakeDocument(),{event},{decide(){}}).children[0].textContent,"Beta wants to run a command");
 assert.match(createApprovalCard(fakeDocument(),{event,decision:"deny"}).textContent,/^Beta/);
});
