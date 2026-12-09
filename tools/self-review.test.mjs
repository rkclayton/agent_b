import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, readdirSync, statSync } from "node:fs";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { startStandIn } from "./self-review-standin.mjs";
import {
  assessRun, calibration, changedSources, chooseFiles, compareBaseline, previousMinor, recordText, repository, review, scoreCalibration, shouldReview,
} from "./self-review.mjs";

// Item 369. The runs against the released build need one; hosted CI has none and skips them.
const app = (() => {
  const folder = join(repository, "candidates");
  if (process.platform !== "win32" || !existsSync(folder)) return "";
  const built = readdirSync(folder).filter((name) => existsSync(join(folder, name, "Agent_b.exe"))).sort((a, b) => statSync(join(folder, b)).mtimeMs - statSync(join(folder, a)).mtimeMs);
  return built[0] ? join(folder, built[0]) : "";
})();
const withBuild = { skip: app ? false : "no packaged build on this machine" };
const hasTag = spawnSync("git", ["cat-file", "-e", calibration.tag], { cwd: repository }).status === 0;
const sizes = { "a.go": 300, "b.go": 200 };
const content = { "a.go": "x".repeat(299) + "\n", "b.go": "y".repeat(199) + "\n" };
const call = (id, path, extra = {}) => ({ type: "tool.call", data: { call_id: id, name: "read_file", args: { path, offset: 1, limit: 65536, ...extra } } });
const result = (id, extra = {}) => ({ type: "tool.result", data: { call_id: id, name: "read_file", ok: true, ...extra } });

function selfReviewTemps() {
  return readdirSync(tmpdir()).filter((name) => name.startsWith("Agent_b-self-review-"));
}

test("a PATCH release runs no review; MINOR and MAJOR do, from the previous MINOR or MAJOR release 369", () => {
  assert.equal(shouldReview("PATCH"), false);
  assert.equal(shouldReview("MINOR"), true);
  assert.equal(shouldReview("MAJOR"), true);
  const tags = ["v1.59.0", "v1.59.4", "v1.60.0", "v1.60.158", "v1.60.160", "v1.61.0", "v2.0.0"];
  assert.equal(previousMinor("v1.61.0", tags), "v1.60.0");
  assert.equal(previousMinor("v2.0.0", tags), "v1.61.0");
  assert.equal(previousMinor("v1.61.3", tags), "v1.61.0");
  const { given, left } = chooseFiles([{ path: "big.go", changed: 90 }, { path: "small.go", changed: 2 }, { path: "mid.go", changed: 10 }], { "big.go": 4000, "small.go": 400, "mid.go": 4000 }, 1200);
  assert.deepEqual(given, ["big.go", "small.go"]);
  assert.deepEqual(left, ["mid.go"]);
});

test("a release's changed source is its non-test files, largest change first 369", { skip: hasTag ? false : "tags not fetched" }, () => {
  const files = changedSources("v1.60.159", "v1.60.160");
  assert.equal(files[0].path, "internal/tools/service_batch.go");
  assert.ok(files.every((file) => !/_test\.go$|\.test\.mjs$|^tests\//.test(file.path)));
});

test("a run that read everything whole and ended normally with nothing found says 0 findings 369", () => {
  const assessed = assessRun({ files: ["a.go", "b.go"], sizes, contents: content, answer: "NONE: a.go\nNONE: b.go\nEND OF REVIEW",
    events: [call("1", "a.go"), result("1"), call("2", "b.go"), result("2"), { type: "run.stopped", data: { reason: "done" } }] });
  assert.equal(assessed.complete, true);
  const text = recordText({ release: "v9.9.0", files: ["a.go", "b.go"], sizes, assessed, seconds: 3 });
  assert.match(text, /^self-review: 0 findings\n/);
  assert.match(text, /\n0 findings\n/);
  assert.match(text, /a\.go \(300 bytes\): whole/);
  assert.match(text, /## Faults of the reviewer\n\n- none seen/);
});

for (const [name, events, answer, stoppedEarly, why, fault] of [
  ["one file cut on read", [call("1", "a.go"), result("1", { result_too_large: true }), call("2", "b.go"), result("2"), { type: "run.stopped", data: { reason: "done" } }], "NONE: a.go\nNONE: b.go\nEND OF REVIEW", "", /a\.go cut on read/, /tool result cut/],
  ["one file read only in part", [call("1", "a.go", { limit: 100 }), result("1"), call("2", "b.go"), result("2"), { type: "run.stopped", data: { reason: "done" } }], "NONE: b.go\nEND OF REVIEW", "", /a\.go partly read/, /none seen|./],
  ["one file dropped by a compaction", [call("1", "a.go"), result("1"), { type: "compaction.summary", data: {} }, call("2", "b.go"), result("2"), { type: "run.stopped", data: { reason: "done" } }], "NONE: b.go\nEND OF REVIEW", "", /a\.go dropped by a compaction/, /compaction/],
  ["the run stopped early", [call("1", "a.go"), result("1")], "", "past its allowance", /run past its allowance|b\.go not read/, /stopped: past its allowance/],
  ["a failed read", [call("1", "a.go"), { type: "tool.result", data: { call_id: "1", name: "read_file", ok: false, class: "not_found" } }, call("2", "b.go"), result("2"), { type: "run.stopped", data: { reason: "done" } }], "END OF REVIEW", "", /a\.go not read/, /tool failed: not_found/],
]) {
  test(`${name} is recorded incomplete, with the reason and the reviewer's fault 369`, () => {
    const assessed = assessRun({ files: ["a.go", "b.go"], sizes, contents: content, events, answer, stoppedEarly });
    assert.equal(assessed.complete, false);
    const text = recordText({ release: "v9.9.0", files: ["a.go", "b.go"], sizes, assessed, seconds: 3 });
    assert.match(text.split("\n")[0], /^self-review: incomplete \(/);
    assert.match(text.split("\n")[0], why);
    assert.doesNotMatch(text, /^0 findings$/m);
    assert.match(text.split("## Faults of the reviewer")[1], fault);
  });
}

test("the calibration score, and a run below the baseline or not read whole 369", () => {
  const score = scoreCalibration(["FINDING: service_batch.go:505 | an omitted body still counts complete | x", "FINDING: service_batch.go:458 | dispatcher writes a slot a worker owns: a race | y", "FINDING: x.go:1 | something else | z"]);
  assert.equal(score.found, 2);
  assert.equal(score.others.length, 1);
  const baseline = [{ found: 3, read_whole: true }, { found: 4, read_whole: true }, { found: 1, read_whole: false }, { found: 0, read_whole: true, faults: ["stopped 1"] }];
  assert.deepEqual(compareBaseline({ found: 2, read_whole: true }, baseline), { compared: true, lower: true, words: "calibration: 2 of 5 (baseline 3 to 4) — lower than baseline" });
  assert.equal(compareBaseline({ found: 4, read_whole: true }, baseline).lower, false);
  assert.deepEqual(compareBaseline({ found: 0, read_whole: false }, baseline), { compared: false, words: "not compared: the files were not read whole" });
});

test("a PATCH release ends in one line and exit 0 369", () => {
  const run = spawnSync(process.execPath, [join(repository, "tools", "self-review.mjs"), "--tag", "v1.60.160", "--kind", "PATCH"], { encoding: "utf8" });
  assert.equal(run.status, 0);
  assert.equal(run.stdout.trim(), "self-review: not run for a PATCH release");
});

test("an unreachable model ends in one line, exit 0 and a record that did not run 369", { skip: hasTag ? false : "tags not fetched" }, async () => {
  const out = await mkdtemp(join(tmpdir(), "self-review-out-"));
  try {
    const run = spawnSync(process.execPath, [join(repository, "tools", "self-review.mjs"), "--calibrate", "--app", app || repository, "--model-url", "http://127.0.0.1:9", "--out", out], { encoding: "utf8" });
    assert.equal(run.status, 0);
    assert.equal(run.stdout.trim().split("\n").length, 1);
    assert.match(run.stdout, /^self-review: did not run: the model did not answer/);
    assert.match(await readFile(join(out, `calibration-${(app || repository).split(/[\\/]/).at(-1)}.md`), "utf8"), /^self-review: did not run/);
  } finally {
    await rm(out, { recursive: true, force: true });
  }
});

async function standInReview(scenario, options = {}) {
  const stand = await startStandIn(scenario);
  const out = await mkdtemp(join(tmpdir(), "self-review-out-"));
  const operatorConfig = join(process.env.LOCALAPPDATA || "", "Agent_b", "harness.json");
  const before = existsSync(operatorConfig) ? statSync(operatorConfig).mtimeMs : 0;
  const temps = selfReviewTemps();
  try {
    const outcome = await review({ release: `stand-in-${scenario}`, tag: calibration.tag, files: calibration.files, model: { url: stand.url, model: "stub", nCtx: options.nCtx || 32768 }, app, out, allowance: options.allowance || 120 });
    const text = await readFile(outcome.record, "utf8");
    assert.deepEqual(selfReviewTemps().filter((name) => !temps.includes(name)), [], "the review's profile was left in the temp folder");
    if (before) assert.equal(statSync(operatorConfig).mtimeMs, before, "the operator's own settings were touched");
    return { outcome, text, stand };
  } finally {
    await stand.close();
    await rm(out, { recursive: true, force: true });
  }
}

test("the script runs one review on the released build, writes its record and leaves nothing behind 369", { ...withBuild, skip: withBuild.skip || (hasTag ? false : "tags not fetched") }, async () => {
  const { outcome, text } = await standInReview("findings");
  assert.match(outcome.line, /^self-review: 2 findings in plan\/review\/stand-in-findings\.md$/);
  assert.match(text, /^self-review: 2 findings\n/);
  assert.match(text, /service_batch\.go \(\d+ bytes\): whole/);
  assert.doesNotMatch(text, /127\.0\.0\.1|http:|stub\b/);
});

test("an empty answer from the model is incomplete and exits in one line 369", { ...withBuild, skip: withBuild.skip || (hasTag ? false : "tags not fetched") }, async () => {
  const { outcome, text } = await standInReview("empty");
  assert.match(outcome.line, /^self-review: incomplete/);
  assert.match(text.split("## Faults of the reviewer")[1], /empty answer|did not end normally/);
});

test("a stand-in read cut short is recorded incomplete with the file and why 369", { ...withBuild, skip: withBuild.skip || (hasTag ? false : "tags not fetched") }, async () => {
  const { text } = await standInReview("cut");
  assert.match(text.split("\n")[0], /incomplete \(internal\/tools\/service_batch\.go partly read/);
  assert.doesNotMatch(text, /^0 findings$/m);
});

test("a review past its allowance is stopped, recorded incomplete, and exits in one line 369", { ...withBuild, skip: withBuild.skip || (hasTag ? false : "tags not fetched") }, async () => {
  const { outcome, text } = await standInReview("slow", { allowance: 8 });
  assert.match(outcome.line, /^self-review: incomplete/);
  assert.match(text.split("## Faults of the reviewer")[1], /stopped: past its allowance/);
});

test("the release steps end with the review only for a MINOR or MAJOR release 369", async () => {
  const deploy = (await readFile(join(repository, "tools", "deploy-release.ps1"), "utf8")).replaceAll("\r\n", "\n");
  assert.match(deploy, /\[ValidateSet\('PATCH', 'MINOR', 'MAJOR'\)\]\[string\]\$ReleaseKind = 'PATCH'/);
  const tail = deploy.slice(deploy.indexOf('Write-Host "DEPLOY COMPLETE'));
  assert.match(tail, /if \(\$ReleaseKind -ne 'PATCH'\) \{\n\s+& node \(Join-Path \$repository 'tools\\self-review\.mjs'\) --tag \$Tag --kind \$ReleaseKind/);
  assert.match(tail, /\}\nexit 0\s*$/);
});

test("a finding that quotes the review's folder or the home folder is written without it 369", async () => {
  const { scrubPaths } = await import("./self-review.mjs");
  const text = scrubPaths("FINDING: C:\\Users\\someone\\AppData\\Local\\Temp\\Agent_b-self-review-x\\data\\c\\a.go:3 | y | z; see C:/Users/someone/notes", ["C:\\Users\\someone\\AppData\\Local\\Temp\\Agent_b-self-review-x\\data\\c", "C:\\Users\\someone\\AppData\\Local\\Temp\\Agent_b-self-review-x", "C:\\Users\\someone"]);
  assert.equal(text, "FINDING: .\\a.go:3 | y | z; see ~/notes");
});
