import fs from "node:fs";
import path from "node:path";
import { execFileSync } from "node:child_process";
import { removeTreeWithinAllowedRoots } from "./removal-guard.mjs";

// Item 38c: logs\evidence, .tmp and candidates keep the last 10 releases' evidence, the newest
// candidate and the one being built, anything a live item, INBOX.md or plan/_inflight.md names,
// and anything changed in the last day; the rest is deleted. Run once by hand and at every release.
export const folders = ["logs/evidence", ".tmp", "candidates"];
const day = 24 * 60 * 60 * 1000;
const parts = (match) => match ? match.slice(1, 4).map(Number) : null;
const compare = (a, b) => a[0] - b[0] || a[1] - b[1] || a[2] - b[2];
export const versionIn = (name) => parts(name.match(/(?:^|[^\w.])v(\d+)\.(\d+)\.(\d+)/));
export const orderIn = (name) => parts(name.match(/rel-(\d+)\.(\d+)\.(\d+)/));

// cutoff: { version: [x,y,z], order: [x,y,z] | null, time: ms } of the 10th newest release.
export function planPrune(root, { cutoff, keepText = [], building = "", now = Date.now() }) {
  const keep = [], remove = [];
  for (const folder of folders) {
    const dir = path.join(root, folder);
    let names = [];
    try { names = fs.readdirSync(dir); } catch { continue; }
    const newest = folder === "candidates" ? names.filter(versionIn).sort((a, b) => compare(versionIn(b), versionIn(a)))[0] : "";
    for (const name of names) {
      const full = path.join(dir, name);
      const mtime = fs.lstatSync(full).mtimeMs;
      const asPath = new RegExp(`[\\\\/]${name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(?![\\w.-])`, "i"); // a path segment, not a substring
      const named = keepText.find((source) => asPath.test(source.text));
      const version = versionIn(name), order = orderIn(name);
      let reason = "";
      if (named) reason = "named in " + named.name;
      else if (folder === "candidates") reason = name === newest ? "newest candidate" : name === building ? "being built" : "";
      else if (now - mtime < day) reason = "changed in the last day";
      else if (order && cutoff.order) reason = compare(order, cutoff.order) >= 0 ? "order of the last 10 releases" : "";
      else if (version) reason = compare(version, cutoff.version) >= 0 ? "one of the last 10 releases" : "";
      else reason = mtime >= cutoff.time ? "written since the 10th release" : "";
      (reason ? keep : remove).push({ path: full, folder, reason });
    }
  }
  return { keep, remove };
}

export function bytesIn(target) {
  const stat = fs.lstatSync(target, { throwIfNoEntry: false });
  if (!stat || stat.isSymbolicLink()) return 0;
  if (!stat.isDirectory()) return stat.size;
  let bytes = 0;
  for (const name of fs.readdirSync(target)) bytes += bytesIn(path.join(target, name));
  return bytes;
}

export function applyPrune(root, plan) {
  const allowed = folders.map((folder) => path.join(root, folder));
  let removed = 0, failed = 0;
  for (const entry of plan.remove) {
    try { removeTreeWithinAllowedRoots(entry.path, allowed, "evidence prune"); removed++; } catch { failed++; }
  }
  return { removed, failed };
}

function repositoryCutoff(root) {
  const git = (...args) => execFileSync("git", ["-C", root, ...args], { encoding: "utf8" }).trim();
  const tags = git("tag", "-l", "v*", "--sort=-v:refname").split(/\r?\n/).filter((tag) => versionIn(tag));
  const tenth = tags[Math.min(9, tags.length - 1)];
  const markers = ["plan/_history.md", "plan/_inflight.md"].map((file) => { try { return fs.readFileSync(path.join(root, file), "utf8"); } catch { return ""; } }).join("\n");
  const shipped = markers.match(new RegExp(`(rel-\\d+\\.\\d+\\.\\d+) SHIPPED ${tenth.replaceAll(".", "\\.")}\\b`));
  return { version: versionIn(tenth), order: shipped ? orderIn(shipped[1]) : null, time: Number(git("log", "-1", "--format=%ct", tenth)) * 1000, tag: tenth };
}

function repositoryKeepText(root) {
  const sources = ["INBOX.md", "plan/_inflight.md"].map((name) => ({ name, text: read(path.join(root, name)) }));
  const items = path.join(root, "plan", "items");
  for (const name of fs.existsSync(items) ? fs.readdirSync(items) : []) {
    const text = read(path.join(items, name));
    if (/^state:\s*live\b/m.test(text)) sources.push({ name: "plan/items/" + name, text });
  }
  return sources;
}
const read = (file) => { try { return fs.readFileSync(file, "utf8"); } catch { return ""; } };

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  const args = process.argv.slice(2);
  const root = path.resolve(import.meta.dirname, "..");
  const building = args[args.indexOf("--building") + 1] && args.includes("--building") ? args[args.indexOf("--building") + 1] : "";
  const cutoff = repositoryCutoff(root);
  const plan = planPrune(root, { cutoff, keepText: repositoryKeepText(root), building });
  for (const folder of folders) {
    const kept = plan.keep.filter((entry) => entry.folder === folder), gone = plan.remove.filter((entry) => entry.folder === folder);
    const goneBytes = gone.reduce((sum, entry) => sum + bytesIn(entry.path), 0), allBytes = goneBytes + kept.reduce((sum, entry) => sum + bytesIn(entry.path), 0);
    console.log(`PRUNE ${folder}: ${(allBytes / 2 ** 20).toFixed(1)} MiB; keep ${kept.length}, delete ${gone.length} (${(goneBytes / 2 ** 20).toFixed(1)} MiB)`);
  }
  if (args.includes("--list")) for (const entry of plan.keep) console.log(`KEEP ${path.relative(root, entry.path)}: ${entry.reason}`);
  console.log(`PRUNE cutoff: ${cutoff.tag}${cutoff.order ? " (" + cutoff.order.join(".") + ")" : ""}`);
  if (!args.includes("--dry-run")) {
    const { removed, failed } = applyPrune(root, plan);
    console.log(`PRUNED ${removed}, could not remove ${failed}`);
  }
}
