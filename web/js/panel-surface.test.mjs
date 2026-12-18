import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";

const index = fs.readFileSync(new URL("../index.html", import.meta.url), "utf8");
const script = fs.readFileSync(new URL("app.js", import.meta.url), "utf8");
const styles = fs.readFileSync(new URL("../css/app.css", import.meta.url), "utf8");
const shell = fs.readFileSync(new URL("shell.js", import.meta.url), "utf8");
const settings = ["settings.js", "settings-chats.js", "settings-connections.js", "settings-general.js", "settings-context.js", "settings-run.js", "settings-about.js", "settings-workspace.js", "settings-security.js"]
  .map((name) => fs.readFileSync(new URL(name, import.meta.url), "utf8"))
  .join("\n");
const timeline = fs.readFileSync(new URL("timeline.js", import.meta.url), "utf8");

test("Console uses the shared shell without retaining a task composer", () => {
  assert.match(index, /id="app-shell"[^>]+data-page="chat"/);
  assert.doesNotMatch(index, /id="(?:composer|task)"/);
  assert.doesNotMatch(script, /getElementById\("(?:composer|task)"\)/);
  assert.doesNotMatch(shell, /\["chat", "Chat", "\/chat"\]|\["console", "Console", "\/"\]/);
  // Item 2mf (c): the one-entry pages nav is gone. Item 2ni: and so is the tab that
  // replaced it — the Plan is a top-level entry in the Settings nav now, so the shell
  // names no static surface at all and the strip is chats only.
  assert.doesNotMatch(shell, /\[\["plan", "\/plan"\]\]/);
  assert.doesNotMatch(shell, /visibleStaticSurfaces/);
  assert.doesNotMatch(settings, /\["repos", "Repos"\]/);
  // The flip is deliberate now: it comes from the tab menu, not a second click.
  assert.match(shell, /options\.switchView\(next, navigation\)/);
  assert.doesNotMatch(shell, /tab\.onclick[\s\S]{0,200}switchView/);
});

test("Activity uses the full panel height after composer removal", () => {
  const flowRules = [...styles.matchAll(/\.flow-well\s*\{([^}]+)\}/g)].map((match) => match[1]);
  assert.ok(flowRules.length >= 2);
  for (const rule of flowRules) assert.doesNotMatch(rule, /grid-template-rows:[^;]*1fr[^;]*\d+px/);
  assert.doesNotMatch(styles, /\.composer(?:\s|\{|\.)/);
});

test("Console header omits build identity and Settings owns About", () => {
  assert.doesNotMatch(index, /build-id|signature-state/);
  assert.doesNotMatch(script, /renderBuildHeader/);
  assert.match(settings, /\["about", "About"\]/);
  assert.match(settings, /function about\(\)/);
});

test("Settings navigation remains install-global while agent controls live on Agents", () => {
  assert.doesNotMatch(settings, /\["sessions", "Sessions"\]|\["tools", "Tools"\]|\["memory", "Memory"\]|\["session", "Current session"\]/);
  const profiles = fs.readFileSync(new URL("settings-profiles.js", import.meta.url), "utf8");
  assert.match(profiles, /data-agent-field="\$\{field\}"/);
  assert.doesNotMatch(index, /id="panel-agent"/);
  // Item 2iq (a): the single connection row became one table, a row per role,
  // built from state rather than sitting in the markup. What the markup must
  // still carry is the agent picker and the table its rows go into.
  assert.match(index, /id="panel-roles"/);
  assert.doesNotMatch(index, /id="panel-agent-connection"/, "the single-connection row survived the role table");
  // Item 2iq (a): the state reads lowercase beside its own picker now, in the row
  // for the role it belongs to, rather than as one page-level readout.
  assert.match(script, /data\.field|dataset\.field/);
  assert.match(settings, /renderSkillsPage\(\{ \.\.\.context, selectedAgent: id/);
  assert.doesNotMatch(index, /id="panel-tools"/);
  assert.match(index, /id="flush-memory"/);
});

test("thinking is an agent-profile switch under Reasoning", () => {
  assert.match(script, /field\("Thinking", thinkingControl/);
  assert.match(script, /advanced\.append\(summary, field\("Thinking"/);
  assert.match(script, /setAttribute\("role", "switch"\)/);
  assert.match(script, /action === "thinking"[\s\S]{0,160}thinking: !agent\.thinking/);
  assert.match(script, /profile-effort/);
  assert.doesNotMatch(settings, /reasoning\.enabled/);
  assert.match(settings, /reasoning\.control/);
  assert.match(settings, /reasoning\.max_tokens/);
  assert.doesNotMatch(settings, /row\("effort"/);
});

test("Agent profile controls gain wrapped height before narrow layouts can clip them", () => {
  // Item 2l7: the narrow layout gives these rows a FLOOR, not a fixed height, so a
  // row is as tall as what it holds and nothing inside it has to scroll.
  assert.match(styles, /@media \(max-width: 820px\)[\s\S]*\.panel-agent-group \{ min-height:56px; grid-template-rows:auto auto; \}/);
  assert.match(styles, /@media \(max-width: 520px\)[\s\S]*\.panel-agent-group \{ min-height:88px; grid-template-rows:auto auto; \}/);
});

test("Console pins the current approval and shows waiting for you in state colour", () => {
	assert.match(index, /id="panel-pending-approval" class="pending-approval" hidden/);
	assert.match(script, /renderPendingApproval\(session\)/);
	assert.match(styles, /\.pending-approval\[hidden\]\s*\{\s*display:\s*none/);
	const flow = fs.readFileSync(new URL("flow.js", import.meta.url), "utf8");
	assert.match(flow, /session\.pending_approval \? "waiting for you"/);
	assert.match(flow, /classList\.toggle\("alarm"/);
});

test("Console live state uses the same named stage and tool readout as Chat", () => {
	assert.match(script, /import \{ liveActivityText \} from "\.\/chat-activity\.js"/);
	assert.match(script, /liveActivityText\(session\) \|\| session\.run\?\.status \|\| "idle"/);
});

test("Console tool rows show an execution target carried by tool.result", () => {
  assert.match(timeline, /result\.target \? `\$\{result\.target\} · `/);
});

test("Console adds only the completed-run stop line and optional three-way label", () => {
  assert.match(index, /id="panel-run-result"[^>]+hidden/);
  assert.match(index, /id="panel-run-stop"/);
  assert.match(index, /id="panel-run-label"[^>]+aria-label="Label this run"/);
  assert.match(script, /Ended: \$\{run\.last_stop_reason\}/);
  assert.match(script, /\["productive", "stuck", "mixed"\]/);
  assert.match(script, /\/result-label/);
});

test("Drop last message is relocated beside the latest History turn and Clear is absent", () => {
  assert.match(index, /id="drop-last-message"/);
  assert.match(script, /target\.append\(dropLastMessage\)/);
  assert.doesNotMatch(index + script, /clear-conversation|Clear conversation|createSessionResetController/);
});
