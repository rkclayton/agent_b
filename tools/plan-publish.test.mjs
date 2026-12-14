import assert from "node:assert/strict";
import { releaseFindings } from "./plan-lint.mjs";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import process from "node:process";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { preparePublication, publishNext, publishPublication, recordShipped, takeFirstBlock, workerStopped } from "./plan-publish.mjs";
import { removeTreeWithinAllowedRoots } from "./removal-guard.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const linter = path.join(here, "plan-lint.mjs");
const publisher = path.join(here, "plan-publish.mjs");
const linterHash = crypto.createHash("sha256").update(fs.readFileSync(linter)).digest("hex");
const roots = [];
process.on("exit", () => {
  for (const root of roots) if (path.basename(root).startsWith("agentb-plan-publish-")) removeTreeWithinAllowedRoots(root, [os.tmpdir()], "plan-publish test cleanup");
});

function item(id, { state = "live", authorization = "operator", acceptance = "Fixture behavior is verified." } = {}) {
  return [
    `state: ${state}`,
    "milestone: 0.2",
    "kind: feature",
    "surfaces: plan, tests",
    `authorization: ${authorization}`,
    "evidence: Operator-authorized publication fixture.",
    ...(acceptance === null ? [] : [`acceptance: ${acceptance}`]),
    ...(state === "shipped" ? ["shipped: v0.1.0 abcdef0"] : []),
    "",
    `# ${id} — fixture item`,
    "",
    "## Contract", "", "@budget net LOC ≤ +10, new files 0, new deps 0, new config keys 0", "", "Fixture body.",
    "",
    "## Unresolved",
    "",
    "(none)",
    "",
  ].join("\n");
}

function plan(order, inFlight = "TEST/W0 completed 12:00") {
  return [
    "# Plan fixture", "", "## Current work order — TEST", "", "Order ID: `TEST`", "", order, "",
    "## In flight", "", inFlight, "", "## Index", "", "placeholder", "",
  ].join("\n");
}

function makeRoot() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "agentb-plan-publish-root-"));
  roots.push(root);
  fs.mkdirSync(path.join(root, "plan", "items"), { recursive: true });
  fs.mkdirSync(path.join(root, "plan", "archive"), { recursive: true });
  fs.writeFileSync(path.join(root, "plan", "_reference.md"), "# References\n");
  fs.writeFileSync(path.join(root, "plan", "_history.md"), "# History\n");
  fs.writeFileSync(path.join(root, "plan", "items", "2a.md"), item("2a"));
  fs.writeFileSync(path.join(root, "PLAN.md"), plan("- W1 **2a existing work.**"));
  const prepared = spawnSync(process.execPath, [linter, "--root", root, "--write-index", "--structural"], { encoding: "utf8" });
  assert.equal(prepared.status, 0, prepared.stdout + prepared.stderr);
  return root;
}

function makeCandidate(root, order, entries = []) {
  const candidate = fs.mkdtempSync(path.join(os.tmpdir(), "agentb-plan-publish-candidate-"));
  roots.push(candidate);
  fs.writeFileSync(path.join(candidate, "PLAN.md"), plan(order));
  for (const { where = "items", id, text } of entries) {
    fs.mkdirSync(path.join(candidate, "plan", where), { recursive: true });
    fs.writeFileSync(path.join(candidate, "plan", where, `${id}.md`), text);
  }
  return candidate;
}

function activeBytes(root) {
  const files = [path.join(root, "PLAN.md"), ...["items", "archive"].flatMap((label) => fs.readdirSync(path.join(root, "plan", label)).map((name) => path.join(root, "plan", label, name)))];
  return Object.fromEntries(files.sort().map((full) => [path.relative(root, full), fs.readFileSync(full, "utf8")]));
}

function expectPrepareFailure(root, candidate, pattern) {
  const before = activeBytes(root);
  assert.throws(() => preparePublication({ root, candidate }), pattern);
  assert.deepEqual(activeBytes(root), before, "failed preparation must leave active state byte-unchanged");
}

// Item 383: a planner-file format finding is one warning line each, and publication goes on.
// An item with no @budget, an unknown surface, a non-empty Unresolved and a missing metadata
// field, beside a note file under plan/archive, publishes.
{
  const root = makeRoot();
  const loose = item("2b", { acceptance: null }).replace(/^@budget.*\n/m, "").replace("surfaces: plan, tests", "surfaces: plan, somewhere").replace("(none)", "Which cache is it?");
  fs.writeFileSync(path.join(root, "plan", "items", "2b.md"), loose);
  fs.writeFileSync(path.join(root, "plan", "archive", "planner-note.md"), "# A note the planner kept\n\nNot an item.\n");
  const inbox = path.join(root, "INBOX.md");
  fs.writeFileSync(inbox, ["# PUBLISH THEN EXECUTE", "", "## Current work order — loose", "", "Order ID: `LOOSE`", "", "- W1 **2b loose work.**", ""].join("\n"));
  const result = publishNext({ root, inbox });
  assert.equal(result.order_id, "LOOSE");
  const findings = (pattern) => result.warnings.filter((line) => pattern.test(line));
  assert.equal(findings(/2b\.md: invalid surfaces/).length, 1, result.warnings.join("\n"));
  assert.equal(findings(/2b\.md: missing required metadata acceptance/).length, 1);
  assert.equal(findings(/item 2b has non-empty ## Unresolved/).length, 1);
  assert.equal(findings(/archive\/planner-note\.md: not an item; ignored/).length, 1);
  assert.equal(findings(/budget/i).length, 0, "@budget is no longer read");
  assert.match(fs.readFileSync(path.join(root, "PLAN.md"), "utf8"), /^Order ID: `LOOSE`$/m);
}

// Item 383: an ordered item file that does not exist still stops publication.
{
  const root = makeRoot();
  expectPrepareFailure(root, makeCandidate(root, "- W1 **2q absent work.**"), /ORDER GATE: executable item 2q does not exist/);
}

{
  const root = makeRoot();
  const candidate = makeCandidate(root, "- W1 **2a existing work.**\n- W2 **2b added work.**", [{ id: "2b", text: item("2b") }]);
  const prepared = preparePublication({ root, candidate });
  assert.match(prepared.manifest.proposal_id, /^sha256:[0-9a-f]{64}$/);
  assert.match(fs.readFileSync(path.join(candidate, "PLAN.md"), "utf8"), /\[2b\]\(plan\/items\/2b\.md\)/, "preparation must generate the candidate index");
  const published = publishPublication({ root, candidate });
  assert.deepEqual(published.files.sort(), ["PLAN.md", "plan/items/2b.md"]);
  assert.equal(fs.readFileSync(path.join(root, "PLAN.md"), "utf8"), fs.readFileSync(path.join(candidate, "PLAN.md"), "utf8"), "published PLAN must be the exact validated bytes");
  assert.equal(fs.readFileSync(path.join(root, "plan", "items", "2b.md"), "utf8"), fs.readFileSync(path.join(candidate, "plan", "items", "2b.md"), "utf8"), "published item must be the exact validated bytes");
  const ordinary = spawnSync(process.execPath, [linter, "--root", root], { encoding: "utf8" });
  assert.equal(ordinary.status, 0, ordinary.stdout + ordinary.stderr);
}

{
  const root = makeRoot();
  assert.match(preparePublication({ root, candidate: makeCandidate(root, "- W1 **2b invalid authorization.**", [{ id: "2b", text: item("2b", { authorization: "planner" }) }]) }).warnings.join("\n"), /invalid authorization/);
}

{
  const root = makeRoot();
  assert.match(preparePublication({ root, candidate: makeCandidate(root, "- W1 **2b missing acceptance.**", [{ id: "2b", text: item("2b", { acceptance: null }) }]) }).warnings.join("\n"), /missing required metadata acceptance/);
}

{
  const root = makeRoot();
  const candidate = makeCandidate(root, "- W1 **2b duplicate order body.**", [{ id: "2b", text: item("2b") }]);
  fs.appendFileSync(path.join(candidate, "PLAN.md"), "\n## Current work order — duplicate\n\nOrder ID: `OTHER`\n");
  expectPrepareFailure(root, candidate, /found 2 Current work order bodies/);
}

{
  const root = makeRoot();
  const candidate = makeCandidate(root, "- W1 **2a existing work.**");
  preparePublication({ root, candidate });
  fs.writeFileSync(path.join(root, "PLAN.md"), fs.readFileSync(path.join(root, "PLAN.md"), "utf8").replace("TEST/W0 completed 12:00", "TEST/W1 started 12:01"));
  const before = activeBytes(root);
  assert.throws(() => publishPublication({ root, candidate }), (error) => {
    assert.match(error.message, /worker is active in W1/);
    assert.match(error.message, /"TEST\/W1 started 12:01"/);
    assert.match(error.message, /TEST\/W1 completed/);
    assert.match(error.message, /TEST\/W1 stopped/);
    return true;
  });
  assert.deepEqual(activeBytes(root), before, "running-worker refusal must leave active state byte-unchanged");
}

{
  const root = makeRoot(); fs.writeFileSync(path.join(root, "PLAN.md"), fs.readFileSync(path.join(root, "PLAN.md"), "utf8").replace("TEST/W0 completed 12:00", "TEST/W1 started 12:01\nTEST/W1 completed 12:02"));
  const candidate = makeCandidate(root, "- W1 **2a existing work.**");
  preparePublication({ root, candidate });
  assert.doesNotThrow(() => publishPublication({ root, candidate }));
}

{
  const root = makeRoot();
  const candidate = makeCandidate(root, "- W1 **2a existing work.**");
  preparePublication({ root, candidate });
  fs.appendFileSync(path.join(root, "PLAN.md"), "\n");
  const before = activeBytes(root);
  assert.throws(() => publishPublication({ root, candidate }), /active plan state changed after preparation/);
  assert.deepEqual(activeBytes(root), before, "changed-base refusal must leave active state byte-unchanged");
}

{
  const root = makeRoot();
  fs.writeFileSync(path.join(root, "plan", "archive", "2z.md"), item("2z", { state: "shipped" }));
  const candidate = makeCandidate(root, "- W1 **2z stale archived work.**");
  assert.match(preparePublication({ root, candidate }).warnings.join("\n"), /RECONCILE: archived shipped item 2z is missing completed implementation marker\(s\): W1/);
}

assert.equal(workerStopped(plan("- W1 **2a work.**", "TEST/W1 started 12:00")).stopped, false);
assert.equal(workerStopped(plan("- W1 **2a work.**", "TEST/W1 started 12:00\nTEST/W1 completed 12:01")).stopped, true);
// v0.65.0/W0: CLAUDE.md closes a step with `stopped` as well as `completed`.
assert.equal(workerStopped(plan("- W1 **2a work.**", "TEST/W1 started 12:00\nTEST/W1 stopped 12:01 — unmet condition")).stopped, true);
assert.equal(crypto.createHash("sha256").update(fs.readFileSync(linter)).digest("hex"), linterHash, "plan-lint.mjs must remain byte-unchanged");
assert.equal(fs.existsSync(publisher), true);


// Item 383: an @budget line of any form, or none, publishes.
{
  const root = makeRoot();
  const uncapped = item("2b").replace(/^@budget.*$/m, "@budget  none — a documentation sweep has no honest cap in advance");
  const candidate = makeCandidate(root, "- W1 **2b uncapped work.**", [{ id: "2b", text: uncapped }]);
  const prepared = preparePublication({ root, candidate });
  assert.ok(String(prepared.manifest.proposal_id).startsWith("sha256:"), "an explicitly uncapped item must publish");
}

{
  const root = makeRoot();
  const bare = item("2b").replace(/^@budget.*$/m, "@budget  none");
  assert.doesNotThrow(() => preparePublication({ root, candidate: makeCandidate(root, "- W1 **2b bare none.**", [{ id: "2b", text: bare }]) }));
}
// rel-1.62.154: a two-block INBOX whose first block carries a ruling before its
// order heading publishes that first block, with one order heading.
{
  const root = makeRoot();
  const inbox = path.join(root, "INBOX.md");
  fs.writeFileSync(inbox, [
    "# PUBLISH THEN EXECUTE", "", "RULING — the order below is next.", "",
    "## Current work order — first", "", "Order ID: `FIRST`", "", "- W1 **2a existing work.**", "",
    "==== NEXT ORDER ====", "",
    "# PUBLISH THEN EXECUTE", "", "## Current work order — second", "", "Order ID: `SECOND`", "", "- W1 **2a existing work.**", "",
  ].join("\n"));
  const result = publishNext({ root, inbox });
  assert.equal(result.order_id, "FIRST");
  const published = fs.readFileSync(path.join(root, "PLAN.md"), "utf8");
  assert.equal([...published.matchAll(/^## Current work order\b/gm)].length, 1);
  assert.match(published, /^## Current work order — first\n\nRULING/m);
  assert.doesNotMatch(published, /SECOND/);
  assert.equal(publishNext({ root, inbox }).already_published, true);
}
// Planner ruling, 2026-10-23 18:15: next accepts a block that opens directly with its order heading.
{
  const root = makeRoot();
  const inbox = path.join(root, "INBOX.md");
  fs.writeFileSync(inbox, ["## Current work order — bare", "", "Order ID: `BARE`", "", "- W1 **2a existing work.**", ""].join("\n"));
  assert.equal(publishNext({ root, inbox }).order_id, "BARE");
  assert.match(fs.readFileSync(path.join(root, "PLAN.md"), "utf8"), /^## Current work order — bare\n\nOrder ID: `BARE`/m);
  fs.writeFileSync(inbox, "Order ID: `NONE`\n");
  assert.throws(() => publishNext({ root, inbox }), /opens with neither # PUBLISH THEN EXECUTE nor ## Current work order/);
}
// Taking the first block keeps the heading as the file's first line while a block remains.
{
  const two = ["# PUBLISH THEN EXECUTE", "", "## Current work order — first", "", "==== NEXT ORDER ====", "", "## Current work order — second", "", "Order ID: `SECOND`", ""].join("\r\n");
  assert.equal(takeFirstBlock(two), ["# PUBLISH THEN EXECUTE", "", "## Current work order — second", "", "Order ID: `SECOND`", ""].join("\r\n"));
  assert.equal(takeFirstBlock(["# PUBLISH THEN EXECUTE", "", "## a", "", "==== NEXT ORDER ====", "", "# PUBLISH THEN EXECUTE", "", "## b", ""].join("\n")), "# PUBLISH THEN EXECUTE\n\n## b\n");
  assert.equal(takeFirstBlock("# PUBLISH THEN EXECUTE\n\n## only\n"), "");
}
// Item 2x1 (c): record ships the item of a block that ran unpublished, from its NOTES.md report.
{
  const root = makeRoot();
  fs.writeFileSync(path.join(root, "plan", "items", "2b.md"), item("2b"));
  assert.equal(spawnSync(process.execPath, [linter, "--root", root, "--write-index", "--structural"], { encoding: "utf8" }).status, 0);
  const git = (...args) => spawnSync("git", ["-C", root, "-c", "user.name=someone", "-c", "user.email=someone@example.org", ...args], { encoding: "utf8" }).stdout.trim();
  git("init", "-q"); git("commit", "-q", "--allow-empty", "-m", "fixture"); git("tag", "v0.2.0");
  const sha = git("rev-parse", "--short=7", "HEAD");
  const notes = path.join(root, "NOTES.md");
  fs.writeFileSync(notes, ["## ORD — stopped at publish", "", "nothing ran", "", "## ORD", "", `v0.2.0 released; tag \`v0.2.0\` at \`${sha}\`.`, "", "## LATER", "", "v9.9.9 released", ""].join("\n"));
  assert.throws(() => recordShipped({ root, order: "ORD", item: "2c", notes }), /no live item plan\/items\/2c\.md/);
  fs.writeFileSync(notes, ["## ORD", "", "v0.2.0 released at 0000000.", ""].join("\n"));
  assert.throws(() => recordShipped({ root, order: "ORD", item: "2b", notes }), /does not name v0\.2\.0's commit/);
  fs.writeFileSync(notes, ["## ORD", "", `v0.2.0 released; tag \`v0.2.0\` at \`${sha}\`.`, ""].join("\n"));
  const result = recordShipped({ root, order: "ORD", item: "2b", notes });
  assert.equal(result.shipped, `ORD v0.2.0 ${sha}`);
  assert.equal(fs.existsSync(path.join(root, "plan", "items", "2b.md")), false);
  assert.match(fs.readFileSync(path.join(root, "plan", "archive", "2b.md"), "utf8"), new RegExp(`^state: shipped\\nmilestone: 0\\.2\\nshipped: ORD v0\\.2\\.0 ${sha}\\n`));
  const published = fs.readFileSync(path.join(root, "PLAN.md"), "utf8");
  assert.match(published, /^\| shipped \| feature \| 0\.2 \| \[2b\]\(plan\/archive\/2b\.md\)/m);
  assert.match(published, /^Order ID: `TEST`$/m, "the published order is unchanged");
}
process.stdout.write("plan publication fixtures passed\n");

// Item 2lp (a), (b) and (e). rel-1.17.0/W0 swept the closed orders with the old
// anchored matcher and found it read SEVEN OF NINE as having no declaration at
// all: every release from v1.13.0 to v1.15.0 shipped with the
// version-follows-the-tag check silently doing nothing, because those orders
// wrote `RELEASE:` mid-paragraph and bolded. A gate that cannot match its own
// documented input is a defect in the gate.
{
  const readable = (text, tags) => releaseFindings(text, tags).errors;

  // Item 2x1 (c) replaced 2lp's mid-paragraph reading: the declaration is the line that begins with
  // RELEASE: before the first ### heading. One written mid-paragraph is now refused, never silent.
  assert.match(readable("This order authorizes **2li**. RELEASE: **v1.15.0** (MINOR).", ["v1.14.0"])[0] ?? "",
    /no declaration could be read/, "a mid-paragraph declaration is refused, not read");
  assert.deepEqual(readable("**RELEASE:** **v1.15.0** (MINOR, milestone: 1.8).", ["v1.14.0"]), [], "a bolded line declaration is read");

  // Block 231: a RESUME NOTE quoting the keyword was read as the block's own declaration.
  const resumed = ["Order ID: `rel-1.62.174`", "", "RESUME NOTE: the planner fixed the `RELEASE:` line; it now reads RELEASE: v1.60.91 (blocks 213–230).", "",
    "RELEASE: v1.60.92 (PATCH) — blocks 213–231.", "", "### W1", "", "RELEASE: v9.0.0 (blocks 1–2) quoted in the work."].join("\n");
  assert.deepEqual(readable(resumed, ["v1.60.91"]), [], "only the header's column-1 line is the declaration");
  assert.match(readable(resumed.replace("RELEASE: v1.60.92 (PATCH) — blocks 213–231.", "Nothing declared here."), ["v1.60.91"])[0] ?? "",
    /no declaration could be read/, "a block with no header declaration is refused as before");

  // The documented form still works.
  assert.deepEqual(readable("RELEASE: v1.17.0 (MINOR, milestone: 1.8).", ["v1.16.0"]), []);

  // And now that it is read, the check it was always meant to make actually fires.
  assert.match(readable("RELEASE: **v1.19.0** (MINOR).", ["v1.14.0"])[0] ?? "",
    /does not follow v1\.14\.0/, "the successor check must fire on a declaration it can now read");

  // (b): silence is a failure. This is the whole defect, as an assertion.
  assert.match(readable("This order ships v1.18.0 with no declaration anywhere.", ["v1.17.0"])[0] ?? "",
    /no declaration could be read/, "an order naming a release with no declaration must fail");

  // A discovery order that names no release is still fine, and `none` is still none.
  assert.deepEqual(readable("A discovery order that builds nothing.", ["v1.17.0"]), []);
  assert.deepEqual(readable("RELEASE: none", ["v1.17.0"]), []);
}
