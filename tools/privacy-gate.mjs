#!/usr/bin/env node
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { execFileSync } from "node:child_process";
import { deflateSync, inflateSync } from "node:zlib";

const repo = path.resolve(import.meta.dirname, "..");
const git = (...args) => execFileSync("git", ["-C", repo, ...args], { encoding: "utf8", maxBuffer: 1 << 28, stdio: ["ignore", "pipe", "pipe"] });
const standInUsers = new Set(["someone", "someone-else"]);
const standInAddresses = new Set(["192.168.1.0", "192.168.1.10", "100.64.0.10"]);

export function resolveOutsideList({ required = true } = {}) {
  const configured = process.env.AGENTB_CLIENT_TERMS || (() => {
    try { return git("config", "--get", "agentb.clientTermsPath").trim(); } catch { return ""; }
  })();
  const base = process.env.AGENTB_HOME || path.join(process.env.USERPROFILE || os.homedir(), ".agentb");
  const file = configured || path.join(base, "client-terms.txt");
  if (!fs.existsSync(file)) {
    if (required) throw new Error("outside list missing");
    return null;
  }
  return file;
}

export function loadTerms(file) {
  return fs.readFileSync(file, "utf8").split(/\r?\n/)
    .map((term, index) => ({ term: term.trim().toLowerCase(), listLine: index + 1 }))
    .filter(({ term }) => term && !term.startsWith("#"));
}

function repositoryIdentity() {
  try {
    const origin = git("remote", "get-url", "origin").trim();
    const match = origin.match(/github\.com[/:]([^/]+)\/([^/]+?)(?:\.git)?$/i);
    if (match) return { owner: match[1], repository: match[2] };
  } catch { /* A clean git archive has no remote; use its one guarded source constant below. */ }
  try {
    const source = fs.readFileSync(path.join(repo, "internal", "updater", "manager.go"), "utf8");
    const match = source.match(/^const LatestReleaseURL = "https:\/\/api\.github\.com\/repos\/([^/"\r\n]+)\/([^/"\r\n]+)\/releases\/latest"$/m);
    return match ? { owner: match[1], repository: match[2] } : null;
  } catch { return null; }
}

function repositoryReleaseAddress() {
  const identity = repositoryIdentity();
  return identity ? `https://api.github.com/repos/${identity.owner}/${identity.repository}/releases/latest` : "";
}

function insideRepositoryReleaseAddress(text, start, length) {
  const address = repositoryReleaseAddress().toLowerCase();
  if (!address) return false;
  for (let at = text.toLowerCase().indexOf(address); at >= 0; at = text.toLowerCase().indexOf(address, at + address.length)) {
    if (start >= at && start + length <= at + address.length) return true;
  }
  return false;
}

function publicOccurrence(name, line, start, length) {
  if (/^(?:LICENSE|NOTICE)$/.test(name)) return true;
  if (name === "internal/updater/manager.go") {
    const address = repositoryReleaseAddress();
    const exact = `const LatestReleaseURL = ${JSON.stringify(address)}`;
    const at = line.indexOf(address);
    if (line.trim() === exact && at >= 0 && start >= at && start + length <= at + address.length) return true;
  }
  const thumbprints = /\b[0-9a-f]{40}\b/ig;
  for (const match of line.matchAll(thumbprints)) if (start >= match.index && start + length <= match.index + match[0].length) return true;
  return false;
}

function termOccursAt(line, term, at) {
  const word = /[a-z0-9]/i;
  const left = at === 0 ? "" : line[at - 1];
  const right = at + term.length >= line.length ? "" : line[at + term.length];
  if (word.test(term[0]) && word.test(left)) return false;
  if (word.test(term[term.length - 1]) && word.test(right)) return false;
  return true;
}

function generalFindings(name, line, lineNumber) {
  const out = [];
  const add = (rule, index = 0) => out.push({ name, line: lineNumber, rule, index });
  for (const match of line.matchAll(/[A-Za-z]:\\Users\\([^\\\s"'`,;(){}\[\]]+)/gi)) {
    if (!standInUsers.has(match[1].toLowerCase())) add("windows-home-path", match.index);
  }
  for (const match of line.matchAll(/\/(?:home|Users)\/([^/\s"'`,;(){}\[\]]+)/g)) {
    if (!standInUsers.has(match[1].toLowerCase())) add("posix-home-path", match.index);
  }
  for (const match of line.matchAll(/[a-z0-9._%+-]{2,}@([a-z0-9-]{2,}(?:\.[a-z0-9-]+)*\.[a-z]{2,})/gi)) {
    if (/^@\d+x\.png$/i.test(match[0].slice(match[0].indexOf("@")))) continue;
    if (!/(?:^|\.)example\.(?:org|com|net)$/i.test(match[1])) add("email", match.index);
  }
  for (const match of line.matchAll(/\b((?:\d{1,3}\.){3}\d{1,3})(?:\/(\d{1,2}))?/g)) {
    const parts = match[1].split(".").map(Number);
    if (parts.some((part) => part > 255) || standInAddresses.has(match[1])) continue;
    const privateAddress = parts[0] === 10 || (parts[0] === 172 && parts[1] >= 16 && parts[1] <= 31) || (parts[0] === 192 && parts[1] === 168) || (parts[0] === 100 && parts[1] >= 64 && parts[1] <= 127);
    if (privateAddress) add("private-or-shared-address", match.index);
  }
  for (const match of line.matchAll(/\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.ts\.net\b/gi)) add("tailnet-host", match.index);
  return out;
}

export function scanTextEntries(entries, terms = []) {
  const findings = [];
  const scan = (reportedName, sourceName, text) => {
    String(text).split(/\r?\n/).forEach((line, index) => {
      const lower = line.toLowerCase();
      for (const { term, listLine } of terms) {
        for (let at = lower.indexOf(term); at >= 0; at = lower.indexOf(term, at + Math.max(1, term.length))) {
          if (termOccursAt(lower, term, at) && !publicOccurrence(sourceName, line, at, term.length)) findings.push({ name: reportedName, line: index + 1, rule: "outside-list", listLine });
        }
      }
      findings.push(...generalFindings(reportedName, line, index + 1));
    });
  };
  for (const { name, text } of entries) {
    scan("path-name", name, name);
    scan(name, name, text);
  }
  return findings;
}

export function annotationMessage(tagObject) {
  const text = String(tagObject);
  const boundary = text.indexOf("\n\n");
  return boundary < 0 ? "" : text.slice(boundary + 2);
}

// worktreeEntries holds one file at a time.
export function* worktreeEntries() {
  for (const name of git("ls-files", "-z").split("\0").filter(Boolean)) {
    let text;
    try { text = fs.readFileSync(path.join(repo, name), "utf8"); } catch { continue; }
    yield { name, text };
  }
}

// treeEntries reads every file of a commit through one git process. A process per
// file made a push or a release wait many minutes. A file that cannot be read
// stops the scan; it is never left out of it.
export function treeEntries(ref, root = repo) {
  const run = (args, options) => execFileSync("git", ["-C", root, ...args], { maxBuffer: 2 ** 31 - 1, stdio: ["pipe", "pipe", "pipe"], ...options });
  const files = run(["ls-tree", "-r", "-z", ref]).toString("utf8").split("\0").filter(Boolean).flatMap((row) => {
    const tab = row.indexOf("\t"), [, type, id] = row.slice(0, tab).split(" ");
    return type === "blob" ? [{ name: row.slice(tab + 1), id }] : [];
  });
  if (!files.length) return [];
  const output = run(["cat-file", "--batch"], { input: files.map(({ id }) => `${id}\n`).join("") });
  let at = 0;
  return files.map(({ name, id }) => {
    const end = output.indexOf(10, at), [found, type, size] = output.subarray(at, end).toString("latin1").split(" ");
    if (found !== id || type !== "blob" || !/^\d+$/.test(size)) throw new Error(`PRIVACY REFUSED: ${name} could not be read from ${ref}`);
    const start = end + 1; at = start + Number(size) + 1;
    return { name, text: output.toString("utf8", start, start + Number(size)) };
  });
}

export function reportFindings(findings) {
  for (const finding of findings) {
    const list = finding.listLine ? ` list-line=${finding.listLine}` : "";
    process.stderr.write(`PRIVACY: ${finding.name}:${finding.line} rule=${finding.rule}${list}\n`);
  }
  process.stdout.write(`PRIVACY: scanned; findings=${findings.length}\n`);
  return findings.length ? 1 : 0;
}

function decodedSection(name, data) {
  return name.startsWith(".zdebug_") && data.subarray(0, 4).toString() === "ZLIB" ? inflateSync(data.subarray(12)) : data;
}

export function scanBinary(files, terms) {
  const findings = [];
  for (const file of files) {
    const bytes = fs.readFileSync(file);
    let payloads = [bytes];
    if (bytes.subarray(0, 2).toString() === "MZ") {
      const pe = bytes.readUInt32LE(0x3c), count = bytes.readUInt16LE(pe + 6), symbols = bytes.readUInt32LE(pe + 12), symbolCount = bytes.readUInt32LE(pe + 16), optional = bytes.readUInt16LE(pe + 20), table = pe + 24 + optional, strings = symbols + symbolCount * 18;
      payloads = Array.from({ length: count }, (_, index) => {
        const at = table + index * 40, raw = bytes.subarray(at, at + 8).toString("ascii").replace(/\0.*$/, ""), offset = bytes.readUInt32LE(at + 20), size = bytes.readUInt32LE(at + 16);
        let name = raw;
        if (/^\/\d+$/.test(raw)) { const start = strings + Number(raw.slice(1)), end = bytes.indexOf(0, start); name = bytes.subarray(start, end).toString("ascii"); }
        const data = bytes.subarray(offset, offset + size);
        return decodedSection(name, data);
      });
    }
    const forms = payloads.flatMap((payload) => [payload.toString("latin1").toLowerCase(), payload.toString("utf16le").toLowerCase()]);
    for (const { term, listLine } of terms) {
      if (forms.some((text) => {
        for (let at = text.indexOf(term); at >= 0; at = text.indexOf(term, at + Math.max(1, term.length))) {
          if (termOccursAt(text, term, at) && !insideRepositoryReleaseAddress(text, at, term.length)) return true;
        }
        return false;
      })) findings.push({ name: path.basename(file), line: 0, rule: "outside-list-bytes", listLine });
    }
    for (const [index, text] of forms.entries()) {
      const withoutDensityAssets = text.replace(/[a-z0-9._-]+@\d+x\.png/gi, "");
      findings.push(...generalFindings(path.basename(file), withoutDensityAssets, 0).map((finding) => ({ ...finding, rule: `${finding.rule}-bytes-${index % 2 + 1}` })));
    }
  }
  return findings;
}

function selfTest() {
  const privateWord = ["zyx", "private", "word"].join("-");
  const terms = [{ term: privateWord, listLine: 1 }];
  const entries = [
    { name: "source.go", text: [["C:", "Users", "NotAStandIn", "x"].join("\\"), ["someone", "invalid.test"].join("@"), [100, 65, 2, 3].join("."), privateWord].join("\n") },
    { name: "clean.go", text: "C:\\Users\\someone\\x\nsomeone@example.org\n100.64.0.10\n" },
  ];
  const packed = Buffer.concat([Buffer.from("ZLIB"), Buffer.alloc(8), deflateSync(Buffer.from(privateWord))]);
  return scanTextEntries(entries, terms).length === 4 && decodedSection(".zdebug_info", packed).toString() === privateWord;
}

if (process.argv[1] && path.resolve(process.argv[1]) === path.resolve(import.meta.filename)) {
  const args = process.argv.slice(2);
  if (args.includes("--self-test")) process.exit(selfTest() ? 0 : 1);
  const generalOnly = args.includes("--general-only");
  let terms = [];
  try { terms = generalOnly ? [] : loadTerms(resolveOutsideList()); }
  catch { process.stderr.write("PRIVACY REFUSED: outside list missing\n"); process.exit(2); }
  if (args.includes("--version-resource-company")) {
    const company = fs.readFileSync(0, "utf8").trim();
    if (scanTextEntries([{ name: "version-resource-company", text: company }], terms).length) {
      console.log("VERSION RESOURCE: publisher omitted by privacy policy");
      process.exit(3);
    }
    process.exit(0);
  }
  if (args.includes("--binary")) {
    const at = args.indexOf("--binary");
    process.exit(reportFindings(scanBinary(args.slice(at + 1), terms)));
  }
  if (args.includes("--pre-push")) {
    const lines = fs.readFileSync(0, "utf8").split(/\r?\n/).filter(Boolean);
    const refs = [...new Set(lines.map((line) => line.trim().split(/\s+/)[1]).filter((sha) => sha && !/^0+$/.test(sha)))];
    const entries = refs.flatMap((ref) => treeEntries(ref));
    for (const line of lines) {
      const [localRef, localSha, , remoteSha] = line.trim().split(/\s+/);
      if (!localSha || /^0+$/.test(localSha)) continue;
      if (localRef?.startsWith("refs/tags/")) {
        try {
          if (git("cat-file", "-t", localSha).trim() === "tag") entries.push({ name: `tag-message:${localRef.slice(10)}`, text: annotationMessage(git("cat-file", "-p", localSha)) });
        } catch { /* the tree/ref checks below will report an unusable object */ }
      }
      const range = remoteSha && !/^0+$/.test(remoteSha) ? `${remoteSha}..${localSha}` : localSha;
      entries.push({ name: `commit-messages:${localSha.slice(0, 12)}`, text: git("log", "--format=%B", range) });
    }
    process.exit(reportFindings(scanTextEntries(entries, terms)));
  }
  process.exit(reportFindings(scanTextEntries(worktreeEntries(), terms)));
}
