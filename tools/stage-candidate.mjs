// stage-candidate.mjs is the release's staging step (v0.69.0/W0): the tagged
// commit's clean archive is extracted to candidates\<tag>\ at the repository
// root, the candidate's own build-candidate.ps1 builds it, and only the three
// newest staged versions are kept. The report's install path is
// candidates\<tag>\install-Agent_b.cmd, read from the staged folder.
//
//   node tools/stage-candidate.mjs --tag v0.69.0
//
// The worker's scratch for an order lives under %TEMP%\agentb-worker\<order>\:
//
//   node tools/stage-candidate.mjs --scratch v0.69.0          (create, print)
//   node tools/stage-candidate.mjs --purge-scratch v0.69.0    (remove it)
import { spawnSync } from "node:child_process";
import { loadTerms, reportFindings, resolveOutsideList, scanBinary, scanTextEntries } from "./privacy-gate.mjs";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { removeTreeWithinAllowedRoots } from "./removal-guard.mjs";

export const keepStaged = 3;
const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

function versionKey(name) {
  const match = /^v(\d+)\.(\d+)\.(\d+)$/.exec(name);
  return match ? match.slice(1).map(Number) : null;
}

// stagedToRemove names the staged version folders beyond the newest `keep`,
// by version order; anything not named like a version is never touched.
export function stagedToRemove(names, keep = keepStaged) {
  const versions = names.filter((name) => versionKey(name)).sort((left, right) => {
    const a = versionKey(left), b = versionKey(right);
    for (let index = 0; index < 3; index++) if (a[index] !== b[index]) return b[index] - a[index];
    return 0;
  });
  return versions.slice(keep);
}

const orderName = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;

export function workerScratchRoot(temp = os.tmpdir()) {
  return path.join(temp, "agentb-worker");
}

export function workerScratch(order, temp = os.tmpdir()) {
  if (!orderName.test(order || "")) throw new Error(`invalid order id for scratch: ${order}`);
  return path.join(workerScratchRoot(temp), order);
}

export function windowsPowerShellEnvironment(environment = process.env) {
  const systemRoot = environment.SystemRoot || environment.SYSTEMROOT || "C:\\Windows";
  const programFiles = environment.ProgramFiles || "C:\\Program Files";
  const userProfile = environment.USERPROFILE || "";
  const paths = [
    userProfile && path.win32.join(userProfile, "Documents", "WindowsPowerShell", "Modules"),
    path.win32.join(programFiles, "WindowsPowerShell", "Modules"),
    path.win32.join(systemRoot, "System32", "WindowsPowerShell", "v1.0", "Modules"),
  ].filter(Boolean);
  return { ...environment, PSModulePath: paths.join(path.win32.delimiter) };
}

export function requireProductIcon(root) {
  const icon = path.join(root, "web", "assets", "Agent_b.ico");
  if (!fs.existsSync(icon) || !fs.statSync(icon).isFile()) throw new Error(`staged product icon is missing: ${icon}`);
  return icon;
}

function run(command, args, options = {}) {
  const result = spawnSync(command, args, { stdio: "inherit", ...options });
  if (result.status !== 0) throw new Error(`${command} ${args.join(" ")} exited ${result.status}`);
  return result;
}

function stage(tag) {
  if (!versionKey(tag)) throw new Error(`--tag must look like vX.Y.Z: ${tag}`);
  const commit = spawnSync("git", ["-C", repoRoot, "rev-parse", `${tag}^{commit}`], { encoding: "utf8" });
  if (commit.status !== 0) throw new Error(`tag ${tag} does not resolve to a commit`);
  const sha = commit.stdout.trim();
  const terms = loadTerms(resolveOutsideList());
  const names = spawnSync("git", ["-C", repoRoot, "ls-tree", "-r", "--name-only", "-z", tag], { encoding: "utf8" }).stdout.split("\0").filter(Boolean);
  const entries = names.flatMap((name) => { const shown = spawnSync("git", ["-C", repoRoot, "show", `${tag}:${name}`], { encoding: "utf8", maxBuffer: 1 << 28 }); return shown.status === 0 ? [{ name, text: shown.stdout }] : []; });
  const findings = scanTextEntries(entries, terms);
  if (findings.length) { reportFindings(findings); throw new Error("privacy gate refused the staged tree"); }
  const candidates = path.join(repoRoot, "candidates");
  const target = path.join(candidates, tag);
  if (fs.existsSync(target)) throw new Error(`refusing to restage over ${target}`);
  fs.mkdirSync(target, { recursive: true });
  const tar = path.join(os.tmpdir(), `agentb-stage-${tag}-${process.pid}.tar`);
  try {
    run("git", ["-C", repoRoot, "archive", "--format=tar", "-o", tar, tag]);
    // Windows' own tar reads drive-letter paths; Git's GNU tar would not.
    const tarExe = process.platform === "win32" ? path.join(process.env.SystemRoot || "C:\\Windows", "System32", "tar.exe") : "tar";
    run(tarExe, ["-xf", tar, "-C", target]);
  } finally {
    fs.rmSync(tar, { force: true });
  }
  requireProductIcon(target);
  for (const name of stagedToRemove(fs.readdirSync(candidates))) {
    removeTreeWithinAllowedRoots(path.join(candidates, name), [candidates], "staged candidate rotation");
    console.log(`ROTATED: removed ${path.join(candidates, name)}`);
  }
  console.log(`STAGED SOURCE: ${target}`);
}

function build(tag, thumbprint) {
  if (!versionKey(tag)) throw new Error(`--build value must look like vX.Y.Z: ${tag}`);
  // Item 3cr: the arm64 tree sits inside its release's candidate, so rotation takes both.
  const arm64 = process.argv.includes("--arm64");
  const target = path.join(repoRoot, "candidates", tag, ...(arm64 ? ["arm64"] : [])); if (!fs.existsSync(target)) throw new Error(`staged source is missing: ${target}`);
  requireProductIcon(target);
  const commit = spawnSync("git", ["-C", repoRoot, "rev-parse", `${tag}^{commit}`], { encoding: "utf8" });
  if (commit.status !== 0) throw new Error(`tag ${tag} does not resolve to a commit`);
  const sha = commit.stdout.trim();
  const powershell = path.join(process.env.SystemRoot || "C:\\Windows", "System32", "WindowsPowerShell", "v1.0", "powershell.exe");
  run(powershell, ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", path.join(target, "tools", "build-candidate.ps1"),
    // Item 2lt: the thumbprint reaches the build so agentb.exe can be signed
    // before the install bundle captures it.
    "-SourceDirectory", target, "-Commit", sha, "-Dirty", "false", "-ExpectedTag", tag, ...(arm64 ? ["-Architecture", "arm64"] : []),
    ...(process.argv.includes("--artifact") ? ["-Artifact"] : thumbprint ? ["-SigningThumbprint", thumbprint] : [])], { env: windowsPowerShellEnvironment({ ...process.env, AGENTB_RELEASE_TAG_ROOT: repoRoot }) });
  // Item 2gl (v1.2.0/W2): the candidate carries a setup executable. It is a
  // COPY of the build that was just verified against the manifest — the same
  // bytes under the name the operator double-clicks — so there is nothing
  // extra to build and nothing that can differ from what was checked.
  const built = path.join(target, "Agent_b.exe");
  const setup = path.join(target, "Agent_b-setup.exe");
  fs.copyFileSync(built, setup);
  const findings = scanBinary([built, setup], loadTerms(resolveOutsideList()));
  if (findings.length) { reportFindings(findings); throw new Error("privacy gate refused candidate executable bytes"); }
  const identical = fs.readFileSync(built).equals(fs.readFileSync(setup));
  if (!identical) throw new Error("Agent_b-setup.exe is not the verified build");
  const manifestPath = path.join(target, "candidate-final.json");
  const manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
  manifest.setup_sha256 = manifest.exe_sha256;
  manifest.setup_bytes = fs.statSync(setup).size;
  fs.writeFileSync(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`);
  // rel-1.25.0 card 4: SAY THAT IT IS UNSIGNED. `--build` copies the executable
  // it just built; the SETUP is signed by deploy-release's SECOND signing pass,
  // not here. rel-1.25.0 gated a hand-staged candidate and the updater refused it
  // with "status is NotSigned", which cost a run to work out.
  console.log(`SETUP: ${setup} (a copy of the verified Agent_b.exe; NOT YET SIGNED — deploy-release signs the setup in its second pass, so a candidate staged with --build alone will be refused by the updater)`);

  console.log(`STAGED: ${path.join(target, "install-Agent_b.cmd")}`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [flag, value] = process.argv.slice(2);
  // Item 2lt: --thumbprint reaches build-candidate so agentb.exe is signed
  // before the install bundle captures it.
  const thumbprintIndex = process.argv.indexOf("--thumbprint");
  const thumbprint = thumbprintIndex > 0 ? process.argv[thumbprintIndex + 1] : "";
  try {
    if (flag === "--tag") stage(value);
    else if (flag === "--build") build(value, thumbprint);
    else if (flag === "--scratch") {
      const dir = workerScratch(value);
      fs.mkdirSync(dir, { recursive: true });
      console.log(dir);
    } else if (flag === "--purge-scratch") {
      const dir = workerScratch(value);
      if (fs.existsSync(dir)) removeTreeWithinAllowedRoots(dir, [workerScratchRoot()], "worker scratch purge");
      console.log(`PURGED: ${dir}`);
    } else throw new Error("usage: --tag vX.Y.Z | --build vX.Y.Z [--thumbprint T] | --scratch <order> | --purge-scratch <order>");
  } catch (error) {
    console.error(error.message);
    process.exit(1);
  }
}
