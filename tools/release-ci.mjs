import { execFileSync } from "node:child_process";
import { resolve } from "node:path";

// Check one workflow attempt. Combining green jobs from different attempts or commits
// can hide a missing suite.
export const requiredJobs = [
  "preflight", "windows", "ubuntu", "install-cycle", "windows-arm",
  "race-packages (ubuntu-latest)", "race-packages (windows-latest)",
  "race-web (ubuntu-latest)", "race-web (windows-latest)", "release-verdict",
];

export function verifiedRun(run, sha) {
  if (run?.headSha !== sha || run.status !== "completed" || run.conclusion !== "success") return false;
  return requiredJobs.every(name => run.jobs?.some(job =>
    job.name === name && job.status === "completed" && job.conclusion === "success"));
}

export const greenRuns = rows => rows.filter(row => !/^v\d+\.\d+\.\d+$/.test(row.headBranch) && row.status === "completed" && row.conclusion === "success");

export function checkReleaseCI(sha, branch) {
  if (!/^[0-9a-f]{40}$/.test(sha)) throw new Error("expected a full commit SHA");
  const gh = args => JSON.parse(execFileSync("gh", args, { encoding: "utf8" }));
  const fields = "headSha,status,conclusion";
  const args = ["run", "list", "--workflow", "ci.yml", "--event", "push", "--commit", sha,
    "--json", "databaseId,headBranch," + fields, "--limit", "50"];
  if (branch) args.push("--branch", branch);
  // One complete green run on this commit is enough, whichever branch it was pushed to.
  for (const run of greenRuns(gh(args))) {
    if (verifiedRun(gh(["run", "view", String(run.databaseId), "--json", fields + ",jobs"]), sha)) return run.databaseId;
  }
  throw new Error("no completed green branch run with every required job on " + sha);
}

if (process.argv[1] && resolve(process.argv[1]) === import.meta.filename) {
  try { console.log("Hosted CI passed in run " + checkReleaseCI(process.argv[2], process.argv[3])); }
  catch (error) { console.error(error.message); process.exitCode = 1; }
}
