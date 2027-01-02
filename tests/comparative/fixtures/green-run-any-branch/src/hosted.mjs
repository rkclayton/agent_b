// Decides whether a hosted run proves a commit is green.
export function acceptedRun(runs, commit) {
  const run = runs.find((one) => one.commit === commit && one.status === "completed" && one.conclusion === "success");
  if (!run) return { accepted: false, reason: "no complete green hosted run on that commit" };
  if (run.branch !== "main") return { accepted: false, reason: "the green run was not on main" };
  return { accepted: true, run };
}
