import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { loadTerms, reportFindings, resolveOutsideList, scanBinary } from "./privacy-gate.mjs";
import { removeTreeWithinAllowedRoots } from "./removal-guard.mjs";

const root = path.resolve(import.meta.dirname, "..");
const output = path.resolve(process.argv[2]);
const scan = process.argv.includes("--privacy");
const release = process.argv.includes("--release");
const windowsGo = [path.join(root, ".tools", "go", "bin", "go.exe"), "C:\\Go\\bin\\go.exe"].find(candidate => fs.existsSync(candidate));
const binaryBuilder = process.platform === "win32" && windowsGo ? windowsGo : "go";
const updateKey = process.env.AGENTB_PORTABLE_RELEASE_PUBLIC_KEY || "";
if (updateKey && !/^[a-f0-9]{64}$/i.test(updateKey)) throw new Error("invalid portable release public key");
const ldflags = ["-s", "-w"];
if (release) ldflags.push("-X", "harness/internal/buildinfo.PortableHeadlessRelease=1");
if (updateKey) ldflags.push("-X", `harness/internal/buildinfo.PortableReleaseKey=${updateKey}`);
const staging = fs.mkdtempSync(path.join(os.tmpdir(), "agentb-linux-release-"));
const terms = scan ? loadTerms(resolveOutsideList()) : [];
try {
  fs.mkdirSync(output, { recursive: true });
  fs.copyFileSync(path.join(root, "docs", "INSTALL-LINUX.md"), path.join(staging, "README.md"));
  const sums = [];
  for (const [architecture, machine] of [["amd64", 62], ["arm64", 183]]) {
    const binary = path.join(staging, "agentb");
    execFileSync(binaryBuilder, ["build", "-trimpath", `-ldflags=${ldflags.join(" ")}`, "-o", binary, "./cmd/harness"], {
      cwd: root, windowsHide: true, stdio: "inherit",
      env: { ...process.env, GOOS: "linux", GOARCH: architecture, CGO_ENABLED: "0" },
    });
    const bytes = fs.readFileSync(binary);
    if (bytes.subarray(0, 4).toString("hex") !== "7f454c46" || bytes.readUInt16LE(18) !== machine) {
      throw new Error(`The ${architecture} build is not the expected Linux executable.`);
    }
    const findings = scanBinary([binary], terms);
    if (findings.length) {
      reportFindings(findings);
      throw new Error(`The ${architecture} Linux executable failed the privacy scan.`);
    }
    const name = `agentb-linux-${architecture}.tar.gz`;
    const archive = path.join(output, name);
    execFileSync("tar", ["-czf", archive, "-C", staging, "agentb", "README.md"], { windowsHide: true, stdio: "inherit" });
    const checksum = createHash("sha256").update(fs.readFileSync(archive)).digest("hex");
    sums.push(`${checksum}  ${name}`);
    console.log(`${architecture}: ${bytes.length} bytes, ${checksum}`);
  }
  fs.writeFileSync(path.join(output, "agentb-linux-SHA256SUMS"), `${sums.join("\n")}\n`);
} finally {
  removeTreeWithinAllowedRoots(staging, [os.tmpdir()], "Linux release staging cleanup");
}
