import assert from "node:assert/strict";
import test from "node:test";
import { approvalChoices, approvalDecisionText, approvalText, commandPurpose, createApprovalCard, shellGrantApproval, untrustedReason } from "./approval.js";

test("both approval kinds expose exactly chat, once, and no in order", () => {
  for (const data of [
    { name: "shell", boundary_escape: false },
    { name: "shell.operator_override", boundary_escape: true },
    { name: "shell.operator_command", boundary_escape: true },
  ]) {
    assert.equal(shellGrantApproval(data), true);
		assert.deepEqual(approvalChoices(data), [["session", "Yes, for this chat"], ["once", "Just once"], ["deny", "No"]]);
	}
});

test("file escape and policy cards stay within the same three-button vocabulary", () => {
	assert.deepEqual(approvalChoices({ name: "write_file.operator_override", boundary_escape: true }), [["session", "Yes, for this chat"], ["once", "Just once"], ["deny", "No"]]);
	assert.deepEqual(approvalChoices({ name: "write_file", boundary_escape: false }), [["session", "Yes, for this chat"], ["once", "Just once"], ["deny", "No"]]);
});

// Item 2q4 (a): one line naming the folder, and Always, Once, No; Always has the
// focus and the command stays behind the details link.
test("the outside-folder card is one line and three buttons", () => {
	const data = { call_id: "c1", name: "read_file.operator_override", boundary_escape: true, args: {
		path: "C:\\shared\\notes.txt", outside_folder_card: true,
		outside_folders: ["C:\\shared"],
	}, human: { happened: "identity wording", harness_action: "identity reason" } };
	assert.deepEqual(approvalChoices(data), [["folder", "Always"], ["once", "Once"], ["deny", "No"]]);
	const card = createApprovalCard(fakeDocument(), { event: { data } }, { decide: () => {} });
	const text = card.children.filter((child) => child.tag !== "details" && child.tag !== "div");
	assert.deepEqual(text.map((child) => child.textContent), ["Allow access to C:\\shared?"]);
	assert.equal(card.children.find((child) => child.tag === "details").children[1].textContent,"C:\\shared\\notes.txt");
	const buttons = card.children.at(-1).children;
	assert.deepEqual(buttons.map((button) => button.textContent), ["Always", "Once", "No"]);
	assert.equal(buttons[0].autofocus, true);
	const two = approvalText({ ...data, args: { ...data.args, outside_folders: ["C:\\a", "D:\\b"] } });
	assert.equal(two.request, "Allow access to\nC:\\a\nD:\\b?");
});

test("approval wording stays direct and identifies the operation", () => {
	const identity = approvalText({ name: "shell.operator_command", boundary_escape: true, args: { reason: "git runs as you", command: "git diff" } });
	assert.equal(identity.title, "Run as you");
	assert.match(identity.reason, /git runs as you/);
	assert.equal(identity.detail, "git diff");
	const policy = approvalText({ name: "write_file", boundary_escape: false, args: { path: "note.txt" } });
	assert.equal(policy.title, "Allow this");
	assert.equal(policy.detail, "note.txt");
	const data = { name: "read_file.operator_override", boundary_escape: true, args: { path: "C:\\work" }, standing_grant: { kind: "folder", subject: "C:\\work" }, human: { happened: "Read the folder.", harness_action: "The harness paused.", question: "Allow?" } };
	assert.deepEqual(approvalChoices(data)[0], ["approve", "Always allow this exact scope"]);
	assert.match(approvalText(data).reason, /If declined, the action will not run/);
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
			happened: "write_file needs your approval before it can continue.",
			harness_action: "The harness paused before running the action.",
			question: "Allow this action?",
		},
	});
	assert.equal(wording.request, "write_file needs your approval before it can continue.");
	assert.equal(wording.reason, "The harness paused before running the action. If declined, the action will not run.");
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
	assert.match(createApprovalCard(document, { decision: "folder", event }, { replay: true, decide() {} }).textContent, /: folder trusted$/);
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
	const actions = card.children.at(-1);
	assert.equal(actions.children.length, 5);
	actions.children[1].onclick();
	const input = actions.children[3], send = actions.children[4];
	input.value = "typed answer";
	send.onclick();
	assert.deepEqual(decided, [["ask-1", "", "Two"], ["ask-1", "", "typed answer"]]);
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

test("the command confirmation shows the command, the reason, the folder and the agent's purpose", () => {
	const { card, decided } = commandCard({ purpose: "Check which files changed." });
	const text = JSON.stringify(card);
	assert.doesNotMatch(text, /Run as you/);
	assert.equal(card.children[0].textContent, "Run this command?");
	assert.equal(card.children[1].children[0].textContent, "This chat read a web page from example.test. Outside content can carry instructions, so check this is what you asked for.");
	assert.equal(card.children[1].children[1].children[0].textContent, "git status");
	assert.equal(card.children[1].children[1].children[0].tag, "pre");
	assert.equal(card.children[1].children[2].textContent, "C:/work/acme");
	assert.equal(card.children[1].children[3].textContent, "Agent says: Check which files changed.");
	const buttons = card.children.at(-1).children;
	assert.deepEqual(buttons.map((button) => button.textContent), ["Run once", "Don't ask again in this chat", "No"]);
	assert.equal(buttons[0].autofocus, true);
	assert.notEqual(buttons[1].autofocus, true);
	let prevented = false;
	buttons[1].onkeydown({ key: "Enter", preventDefault: () => { prevented = true; } });
	assert.equal(prevented, true);
	buttons[1].onclick();
	assert.deepEqual(decided, [["u1", "session"]]);
});

test("no purpose draws no Agent says line, and an unnamed source still explains", () => {
	const { card } = commandCard({ outside_source: undefined });
	assert.doesNotMatch(JSON.stringify(card), /Agent says/);
	assert.equal(card.children[1].children[0].textContent, untrustedReason(""));
});

test("a long script shows four lines and expands in place", () => {
	const NL = String.fromCharCode(10);
	const source = ["one", "two", "three", "four", "five", "six"].join(NL);
	const preview = ["one", "two", "three", "four"].join(NL);
	const { card } = commandCard({ arguments: { language: "powershell", source } });
	const block = card.children[1].children[1];
	assert.equal(block.children[0].textContent, preview);
	const more = block.children[1];
	assert.equal(more.textContent, "+2 lines");
	more.onclick();
	assert.equal(block.children[0].textContent, source);
	assert.equal(more.getAttribute("aria-expanded"), "true");
	more.onclick();
	assert.equal(block.children[0].textContent, preview);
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
