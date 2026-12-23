// Item 2o5 (e): no real client organisation's name in the public repository's
// current tree, the release notes, or the published release pages.
//
// The deny-list lives OUTSIDE the repository and is never committed; its path is
// given by AGENTB_CLIENT_TERMS. One term per line, matched case-insensitively.
// A finding is reported as file, count, line numbers and the list line that
// matched — never the matching text, which would publish what it guards.
//
// Usage: node tools/check-client-terms.mjs [--releases] [extra files...]
//        node tools/check-client-terms.mjs --self-test   (CI: no list, a planted term)

import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { execFileSync } from "node:child_process";
import { loadTerms as loadPrivacyTerms, resolveOutsideList, scanTextEntries } from "./privacy-gate.mjs";

const repo = path.resolve(import.meta.dirname, "..");

export function loadTerms(file) {
  return fs.readFileSync(file, "utf8").split(/\r?\n/)
    .map((term, index) => ({ term: term.trim().toLowerCase(), line: index + 1 }))
    .filter(({ term }) => term && !term.startsWith("#"));
}

export function scan(entries, terms) {
  const findings = [];
  for (const { name, text } of entries) {
    const hits = [];
    text.toLowerCase().split("\n").forEach((line, index) => {
      for (const { term, line: listLine } of terms) {
        for (let at = line.indexOf(term); at >= 0; at = line.indexOf(term, at + term.length)) hits.push({ line: index + 1, listLine });
      }
    });
    if (hits.length) findings.push({ name, count: hits.length, lines: [...new Set(hits.map((hit) => hit.line))], listLines: [...new Set(hits.map((hit) => hit.listLine))] });
  }
  return findings;
}

const git = (...args) => execFileSync("git", ["-C", repo, ...args], { maxBuffer: 1 << 28 }).toString();

function trackedEntries() {
  return git("ls-files", "-z").split("\0").filter(Boolean).flatMap((name) => {
    try { return [{ name, text: fs.readFileSync(path.join(repo, name), "utf8") }]; } catch { return []; }
  });
}

// The same names, notes and file names `gh release view` gives, a hundred releases a call.
export function releaseEntries() {
  const pages = JSON.parse(execFileSync("gh", ["api", "--paginate", "--slurp", "repos/{owner}/{repo}/releases?per_page=100"],
    { cwd: repo, maxBuffer: 1 << 28 }).toString());
  const releases = pages.flat();
  if (!releases.length) throw new Error("GitHub listed no releases");
  return releases.map((release) => ({ name: `release ${release.tag_name}`,
    text: [release.tag_name, release.name, release.body, ...release.assets.map((asset) => asset.name)].join("\n") }));
}

export function publicationEntry(file, root = repo) {
  const full = path.resolve(file);
  const relative = path.relative(path.resolve(root), full);
  const inside = relative && !path.isAbsolute(relative) && relative !== ".." && !relative.startsWith(`..${path.sep}`);
  return { name: (inside ? relative : path.basename(full)).replaceAll("\\", "/"), text: fs.readFileSync(full, "utf8") };
}

function selfTest() {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "client-terms-"));
  try {
    fs.writeFileSync(path.join(directory, "list.txt"), "# invented\nZyxplanted Org\n");
    fs.writeFileSync(path.join(directory, "fixture.json"), '{"label":"a"}\n{"label":"zyxplanted org, ZYXPLANTED ORG"}\n');
    const terms = loadTerms(path.join(directory, "list.txt"));
    const read = (name) => ({ name, text: fs.readFileSync(path.join(directory, name), "utf8") });
    const found = scan([read("fixture.json"), { name: "clean.json", text: "{}" }], terms);
    return found.length === 1 && found[0].name === "fixture.json" && found[0].count === 2 && found[0].lines[0] === 2 && found[0].listLines[0] === 2;
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === path.resolve(import.meta.filename)) {
  const args = process.argv.slice(2);
  if (args.includes("--self-test")) {
    const ok = selfTest();
    console.log(ok ? "CLIENT TERMS SELF-TEST: a planted term was caught" : "CLIENT TERMS SELF-TEST FAILED: a planted term was not caught");
    process.exit(ok ? 0 : 1);
  }
  let list;
  try { list = resolveOutsideList(); }
  catch { console.error("CLIENT TERMS: the outside deny-list is required on this PC"); process.exit(2); }
  const entries = [...trackedEntries(), ...args.filter((arg) => !arg.startsWith("--")).map((name) => publicationEntry(name)), ...(args.includes("--releases") ? releaseEntries() : [])];
  const findings = scanTextEntries(entries, loadPrivacyTerms(list));
  for (const finding of findings) console.error(`CLIENT TERMS: ${finding.name}:${finding.line} rule=${finding.rule}${finding.listLine ? ` list-line=${finding.listLine}` : ""}`);
  console.log(`CLIENT TERMS: ${entries.length} file(s) and page(s) scanned, ${findings.length} finding(s)`);
  process.exit(findings.length ? 1 : 0);
}
