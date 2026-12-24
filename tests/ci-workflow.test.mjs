import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";

const workflow = fs.readFileSync(new URL("../.github/workflows/ci.yml", import.meta.url), "utf8");

test("CI references no secret and never installs, signs, or contacts operator services", () => {
  assert.doesNotMatch(workflow, /secrets\s*\.|install-Agent_b|deploy-release|sign-release|acme/i);
  assert.match(workflow, /windows-latest/);
  assert.match(workflow, /ubuntu-latest/);
  assert.match(workflow, /go test -race \.\/internal\/events/);
  assert.match(workflow, /node tests\/run-node-tests\.mjs/);
  assert.equal((workflow.match(/privacy-gate\.mjs --general-only/g) ?? []).length, 2);
});

test("one completed branch run must cover every required job on the release commit", async () => {
  const { greenRuns, verifiedRun, requiredJobs } = await import("../tools/release-ci.mjs");
  const sha = "a".repeat(40);
  const jobs = requiredJobs.map(name => ({ name, status: "completed", conclusion: "success" }));
  const run = { headSha: sha, status: "completed", conclusion: "success", jobs };
  assert.ok(verifiedRun(run, sha));
  const rows = [["main", "in_progress", ""], ["main", "completed", "failure"], ["topic", "completed", "success"], ["v1.2.3", "completed", "success"]].map(([headBranch, status, conclusion]) => ({ headBranch, status, conclusion }));
  assert.deepEqual(greenRuns(rows).map(row => row.headBranch), ["topic"]);
  assert.equal(verifiedRun(run, "b".repeat(40)), false);
  for (const job of jobs) {
    const remaining = jobs.filter(other => other !== job);
    assert.equal(verifiedRun({ ...run, jobs: remaining }, sha), false);
    for (const conclusion of [null, "cancelled", "skipped", "failure"]) {
      const status = conclusion ? "completed" : "in_progress";
      assert.equal(verifiedRun({ ...run, jobs: [...remaining, { ...job, status, conclusion }] }, sha), false);
    }
  }
});
