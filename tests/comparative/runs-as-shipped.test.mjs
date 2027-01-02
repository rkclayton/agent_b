// The comparative suite measures agent_b, so what it hands agent_b must be agent_b
// as it ships: its own prompt, its default tools, its memory. These checks need no
// model and no build; they read the configuration the runner would write.
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { runConfig } from "./run-config.mjs";
import { connectionNames, findConnection, fullToolset, goCandidates, goMinimum, shippedConfig, treeTag } from "./support.mjs";

const suiteRoot = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(suiteRoot, "..", "..");
const runnerSource = fs.readFileSync(path.join(suiteRoot, "run-suite.mjs"), "utf8");
const fixtureSource = fs.readFileSync(path.join(suiteRoot, "verify-fixtures.mjs"), "utf8");

const connection = { id: "conn-1", label: "Desk model", base_url: "http://127.0.0.1:9/v1", model: "a-model", credential: "conn-1-key" };
const made = runConfig({
  root: repoRoot,
  port: 51234,
  connection: structuredClone(connection),
  disposableRoot: path.join(path.sep, "tmp", "disposable"),
  name: "Desk model",
});

test("the run hands agent_b its own prompt, tools and memory", () => {
  const text = JSON.stringify(made.config);
  assert.ok(!/"system_prompt_override"/.test(text), "a run must not replace the shipped prompt");
  assert.ok(!runnerSource.includes("EVAL_SYSTEM_PROMPT"), "the runner must not import an evaluation prompt");
  assert.equal(made.config.agents.length, 1);
  // An agent that names no toolset is an agent with no tools: registry.go starts
  // every switch off and turns on only the names the agent names. So "as shipped"
  // has to be said out loud, and it is the list the build itself hands a new agent.
  assert.deepEqual(made.config.agents[0].toolset, fullToolset(repoRoot), "the agent runs with every tool the build offers");
  assert.ok(made.config.agents[0].toolset.length >= 13, "the shipped toolset is not a narrowed list");
  assert.ok(made.config.agents[0].toolset.includes("read_file"), "a run that cannot read a file measures nothing");
  assert.notEqual(made.config.memory?.enabled, false, "memory stays as shipped");
  assert.equal(made.config.approval?.mode, "boundary-only", "approval stays as shipped");
});

test("what the run changes is written down, and nothing else", () => {
  assert.ok(made.deviations.length > 0, "an unattended run always deviates from the shipped defaults");
  for (const deviation of made.deviations) {
    assert.ok(deviation.setting && deviation.why, `deviation must name its setting and its reason: ${JSON.stringify(deviation)}`);
    assert.ok(!/prompt|toolset|memory|approval/i.test(deviation.setting), `a shipped behaviour is not a run's to change: ${deviation.setting}`);
  }
  assert.ok(made.notes.some((note) => note.includes("as shipped")), "the result records that the agent ran as shipped");
});

test("the run touches nothing of the operator's", () => {
  const exchange = made.config.deliver.exchange_folder;
  assert.ok(exchange.startsWith(path.join(path.sep, "tmp", "disposable")), `exchange folder escaped the disposable root: ${exchange}`);
  assert.ok(made.config.log_dir.startsWith(path.join(path.sep, "tmp", "disposable")), "logs must sit in the disposable root");
  assert.ok(made.config.workspace.startsWith(path.join(path.sep, "tmp", "disposable")), "workspaces must sit in the disposable root");
  assert.notEqual(made.config.listen, "127.0.0.1:8790", "a disposable root never wears production's port");
  assert.equal(made.config.telemetry?.enabled, false, "a run never posts to the real telemetry intake");
  assert.equal(made.config.notifications?.discord_credential, "", "a run never posts to a webhook");
  assert.equal(made.config.updates?.auto_check, false, "a run never reaches the update source");
});

test("the configuration is the build's own, not a copy kept in the test", () => {
  const { config: template } = shippedConfig(repoRoot);
  assert.equal(made.config.config_version, template.config_version, "the run cannot stamp an old config version");
  assert.ok(template.config_version >= 15, `the shipped template must be current, not ${template.config_version}`);
  const kept = structuredClone(connection);
  for (const deviation of made.deviations.filter((one) => one.setting.startsWith("connections."))) {
    Object.assign(kept, { [deviation.setting.split(".").at(-1)]: deviation.to });
  }
  assert.equal(JSON.stringify(made.config.connections), JSON.stringify([kept]), "the connection arrives as the operator saved it, plus what the deviations list names");
});

test("a connection is found by the name the operator sees", () => {
  const config = { connections: [connection, { id: "other", label: "Phone model" }], agents: [{ name: "B", b: "other", default: true }] };
  assert.equal(findConnection(config, "conn-1").connection.label, "Desk model");
  assert.equal(findConnection(config, "desk MODEL").connection.id, "conn-1", "a label match ignores case");
  assert.equal(findConnection(config, "Phone model").connection.id, "other");
  assert.equal(findConnection(config, undefined).connection.id, "other", "with no name, the default agent's connection");
  assert.equal(findConnection(config, "nope").connection, undefined, "an unknown name is refused, not guessed");
  assert.match(connectionNames(config), /Desk model \[conn-1\]/);
});

test("nothing in the suite names one machine's folder", () => {
  const supportSource = fs.readFileSync(path.join(suiteRoot, "support.mjs"), "utf8");
  assert.ok(!/acmeAgentB/.test(fixtureSource + runnerSource + supportSource), "a folder that exists on no machine made the suite unrunnable");
  assert.ok(!/(^|[^A-Za-z])[A-Za-z]:\\\\/.test(fixtureSource + runnerSource), "the runner and the fixture check must not name a drive");
  assert.match(supportSource, /AGENTB_GO/, "every Go path can be overridden by the person running it");
  assert.match(supportSource, /AGENTB_BUILD_GO/, "so can the build machine's install");
  assert.match(runnerSource, /goExecutable\(repoRoot\)/, "the verifier's Go comes from the same lookup");
  assert.match(runnerSource, /"tools", "build-candidate\.ps1"/, "build-candidate.ps1 lives in tools");
  assert.ok(!/"acme", "remote", "installed-local"/.test(runnerSource), "connections are not a fixed list of words");
  assert.ok(!/v0\.55\.0/.test(runnerSource), "no build is pinned by a stale literal");
});

test("a PowerShell child of the runner gets its own module path", () => {
  // Windows PowerShell 5.1 inherits PSModulePath from a 7 parent, finds 7's module
  // folders first, loads none of their cmdlets, and loses Get-FileHash mid-build.
  assert.match(runnerSource, /delete env\.PSModulePath/, "the runner must clear the inherited module path");
  assert.equal((runnerSource.match(/powershell\.exe/g) || []).length, 1, "one place in the runner launches PowerShell");
  const probe = spawnSync(process.platform === "win32" ? "powershell.exe" : "pwsh", ["-NoLogo", "-NonInteractive", "-NoProfile", "-Command", "(Get-Command Get-FileHash -ErrorAction Stop).Source"], {
    encoding: "utf8", windowsHide: true, env: (() => { const env = { ...process.env }; delete env.PSModulePath; return env; })(),
  });
  assert.equal(probe.status, 0, `a cleared child still cannot find Get-FileHash:\n${probe.stderr}`);
  assert.match(probe.stdout, /Microsoft\.PowerShell\.Utility/);
});

test("a copy the suite starts keeps its files in the disposable root", () => {
  // Order, Jan 1 15:58: test copies ran on the operator's real data folder. The app
  // puts its run marker and logs under LOCALAPPDATA, which no flag overrides.
  assert.match(runnerSource, /LOCALAPPDATA: isolatedHome/, "the copy's default home is its own");
  assert.match(runnerSource, /isolatedHome = path\.join\(disposableRoot/, "and that home is inside the disposable root");
  assert.match(runnerSource, /"-data-root", dataRoot/, "the copy is told its data root");
});

test("its TestMode key is one the installer accepts", () => {
  const key = runnerSource.match(/const registryPath = `([^`]+)`/)?.[1];
  assert.ok(key, "the runner names its uninstall key in one place");
  assert.match(key, /^HKCU:/, `not a per-user key: ${key}`);
  assert.match(key.replace(/\$\{[^}]*\}/, "0"), /Agent_b[^\\]*(?:Test|Acceptance|[0-9a-f]{16,})/, "the installer refuses a key that does not say it is disposable");
});

test("Go is looked for in the order a person would expect", () => {
  // The order is what this checks, so the run's own AGENTB_GO must not decide it.
  const saved = process.env.AGENTB_GO;
  delete process.env.AGENTB_GO;
  try {
    const names = goCandidates(repoRoot).map((candidate) => candidate.from);
    assert.deepEqual(names, ["this tree's toolchain", "the build machine's install", "PATH"], "AGENTB_GO joins the list only when it is set");
    process.env.AGENTB_GO = path.join(path.sep, "tmp", "not-really-go");
    assert.deepEqual(goCandidates(repoRoot).map((candidate) => candidate.from), ["AGENTB_GO", "this tree's toolchain", "the build machine's install", "PATH"]);
  } finally {
    if (saved === undefined) delete process.env.AGENTB_GO;
    else process.env.AGENTB_GO = saved;
  }
  assert.ok(goMinimum(repoRoot), "go.mod must say which Go the suite may use");
});

test("the runner imports every helper it calls", () => {
  // A trial only reaches the seed copy at the end of a build and an install, so a helper
  // used without being imported can pass every model-free check and still stop a real run.
  const helpers = fs.readFileSync(path.join(suiteRoot, "support.mjs"), "utf8")
    .split(/\r?\n/).filter((line) => line.startsWith("export function")).map((line) => line.match(/export function (\w+)/)[1]);
  assert.ok(helpers.length >= 6, "the helper list is read from support.mjs, not typed here");
  for (const file of ["run-suite.mjs", "verify-fixtures.mjs", "compare.mjs"]) {
    const source = fs.readFileSync(path.join(suiteRoot, file), "utf8");
    const missing = helpers.filter((name) => new RegExp(`\\b${name}\\(`).test(source) && !new RegExp(`import \\{[^}]*\\b${name}\\b[^}]*\\} from "\./support\.mjs"`).test(source));
    assert.deepEqual(missing, [], `${file} calls ${missing.join(", ")} without importing it from support.mjs`);
  }
});

test("the build under test is pinned by what the tree says", () => {
  const tree = treeTag(repoRoot);
  assert.ok(/^(v\d+\.\d+\.\d+|commit:.+)$/.test(tree.tag), `unexpected tag shape: ${tree.tag}`);
  assert.equal(typeof tree.exact, "boolean");
});
