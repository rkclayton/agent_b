// The signed update manifests for macOS and Linux (docs/portable-updates.md), and the macOS
// headless executable. The private key stays in the operator's AGENTB_HOME; the public key is
// pinned in internal/buildinfo and every manifest is checked against it before it is published.
//
// Usage: node tools/portable-release.mjs <output> <tag> <commit> <linux archives> <linux desktop packages> [--privacy]
import { execFileSync } from "node:child_process";
import { createHash, createPrivateKey, createPublicKey, sign, verify } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { loadTerms, reportFindings, resolveOutsideList, scanBinary } from "./privacy-gate.mjs";

const root = path.resolve(import.meta.dirname, "..");
export const macHeadless = "agentb-macos-headless-arm64";
export const linuxTargets = ["amd64", "arm64"].flatMap(arch => [
  { platform: "linux", arch, kind: "headless", file: `agentb-linux-${arch}.tar.gz` },
  { platform: "linux", arch, kind: "desktop", file: `agentb-desktop-${arch}.deb` },
]);

export const pinnedKey = (source = fs.readFileSync(path.join(root, "internal", "buildinfo", "buildinfo.go"), "utf8")) =>
  source.match(/\bPortableReleaseKey\s*=\s*"([0-9a-f]{64})"/)?.[1] ?? "";

const publicHex = key => createPublicKey(key).export({ format: "der", type: "spki" }).subarray(-32).toString("hex");

export function writeManifest(output, asset, target, { tag, commit, key, pinned }) {
  if (key.asymmetricKeyType !== "ed25519" || publicHex(key) !== pinned) throw new Error("the portable release key is not the one pinned in internal/buildinfo");
  const bytes = fs.readFileSync(asset);
  const manifest = { version: tag, commit, ...target, bytes: bytes.length, sha256: createHash("sha256").update(bytes).digest("hex") };
  const body = Buffer.from(JSON.stringify(manifest) + "\n");
  const signature = sign(null, body, key);
  if (signature.length !== 64 || !verify(null, body, createPublicKey(key), signature)) throw new Error("the manifest signature does not verify");
  const file = path.join(output, `release-${target.platform}-${target.arch}-${target.kind}.json`);
  fs.writeFileSync(file, body);
  fs.writeFileSync(file + ".sig", signature);
  return [file, file + ".sig"];
}

function buildMac(output, commit, privacy) {
  const go = [path.join(root, ".tools", "go", "bin", "go.exe"), "C:\\Go\\bin\\go.exe"].find(item => fs.existsSync(item)) || "go";
  const binary = path.join(output, macHeadless);
  execFileSync(go, ["build", "-trimpath", "-ldflags=-s -w -X harness/internal/buildinfo.PortableHeadlessRelease=1", "-o", binary, "./cmd/harness"], {
    cwd: root, windowsHide: true, stdio: "inherit", env: { ...process.env, GOOS: "darwin", GOARCH: "arm64", CGO_ENABLED: "0" },
  });
  const bytes = fs.readFileSync(binary);
  if (bytes.readUInt32LE(0) !== 0xfeedfacf || bytes.readUInt32LE(4) !== 0x0100000c) throw new Error("the macOS build is not an arm64 executable");
  const built = execFileSync(go, ["version", "-m", binary], { encoding: "utf8", windowsHide: true });
  if (!built.includes(`vcs.revision=${commit}`) || !built.includes("vcs.modified=false")) throw new Error("the macOS build is not from the clean release commit");
  const findings = scanBinary([binary], privacy ? loadTerms(resolveOutsideList()) : []);
  if (findings.length) { reportFindings(findings); throw new Error("the macOS executable failed the privacy scan"); }
  return binary;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  const [output, tag, commit, archives, packages] = process.argv.slice(2).filter(item => !item.startsWith("--"));
  if (!/^v\d+\.\d+\.\d+$/.test(tag) || !/^[0-9a-f]{40}$/.test(commit) || !packages) throw new Error("usage: portable-release.mjs <output> <tag> <commit> <linux archives> <linux desktop packages>");
  const home = process.env.AGENTB_HOME;
  if (!home) throw new Error("AGENTB_HOME is not set");
  const signing = { tag, commit, key: createPrivateKey(fs.readFileSync(path.join(home, "portable-release-key.pem"))), pinned: pinnedKey() };
  fs.mkdirSync(output, { recursive: true });
  const mac = buildMac(path.resolve(output), commit, process.argv.includes("--privacy"));
  const files = [mac, ...writeManifest(output, mac, { platform: "macos", arch: "arm64", kind: "headless", file: macHeadless }, signing)];
  for (const target of linuxTargets) files.push(...writeManifest(output, path.join(target.kind === "desktop" ? packages : archives, target.file), target, signing));
  for (const file of files) console.log(`${path.basename(file)}: ${fs.statSync(file).size} bytes`);
}
