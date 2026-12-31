import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { loadTerms, reportFindings, resolveOutsideList, scanBinary } from "./privacy-gate.mjs";
import { removeTreeWithinAllowedRoots } from "./removal-guard.mjs";

const root = path.resolve(import.meta.dirname, "..");
const output = path.resolve(process.argv[2]);
if (process.platform !== "linux") throw new Error("build Linux desktop packages on a Linux build host");
const architecture = process.argv.find(arg => arg.startsWith("--arch="))?.split("=")[1];
const architectures = architecture ? [architecture] : ["amd64", "arm64"];
const version = fs.readFileSync(path.join(root, "internal/buildinfo/buildinfo.go"), "utf8").match(/\bTag\s*=\s*"v(\d+\.\d+\.\d+)"/)[1];
const terms = process.argv.includes("--privacy") ? loadTerms(resolveOutsideList()) : [];
const updateKey = process.env.AGENTB_PORTABLE_RELEASE_PUBLIC_KEY || "";
if (updateKey && !/^[a-f0-9]{64}$/i.test(updateKey)) throw new Error("invalid portable release public key");
const ldflags = ["-s", "-w"];
if (updateKey) ldflags.push("-X", `harness/internal/buildinfo.PortableReleaseKey=${updateKey}`);
const sums = [];
fs.mkdirSync(output, { recursive: true });
for (const arch of architectures) {
  if (!["amd64", "arm64"].includes(arch)) throw new Error(`unsupported architecture ${arch}`);
  const native = (process.arch === "x64" ? "amd64" : process.arch) === arch;
  const cc = native ? process.env.CC || "gcc" : arch === "arm64" ? "aarch64-linux-gnu-gcc" : "x86_64-linux-gnu-gcc";
  const staging = fs.mkdtempSync(path.join(os.tmpdir(), "agentb-desktop-"));
  try {
    const binDir = path.join(staging, "usr/bin"), desktopDir = path.join(staging, "usr/share/applications");
    const iconDir = path.join(staging, "usr/share/icons/hicolor/scalable/apps");
    const controlDir = path.join(staging, "DEBIAN");
    for (const dir of [binDir, desktopDir, iconDir, controlDir]) fs.mkdirSync(dir, { recursive: true });
    const binary = path.join(binDir, "agentb-desktop");
    execFileSync("go", ["build", "-tags=linuxdesktop", "-trimpath", `-ldflags=${ldflags.join(" ")}`, "-o", binary, "./cmd/harness"], {
      cwd: root, stdio: "inherit", windowsHide: true,
      env: { ...process.env, GOOS: "linux", GOARCH: arch, CGO_ENABLED: "1", CC: cc },
    });
    const bytes = fs.readFileSync(binary);
    if (bytes.subarray(0, 4).toString("hex") !== "7f454c46" || bytes.readUInt16LE(18) !== (arch === "amd64" ? 62 : 183)) throw new Error(`incorrect ${arch} desktop executable`);
    const findings = scanBinary([binary], terms);
    if (findings.length) { reportFindings(findings); throw new Error("Linux desktop binary failed privacy scan"); }
    fs.chmodSync(binary, 0o755);
    fs.copyFileSync(path.join(root, "web/assets/mark.svg"), path.join(iconDir, "agentb.svg"));
    fs.writeFileSync(path.join(desktopDir, "agentb.desktop"), `[Desktop Entry]\nType=Application\nName=agent_b\nComment=agent_b desktop\nExec=/usr/bin/agentb-desktop --window\nIcon=agentb\nTerminal=false\nCategories=Utility;\nStartupNotify=true\n`);
    fs.writeFileSync(path.join(controlDir, "control"), `Package: agentb-desktop\nVersion: ${version}\nArchitecture: ${arch}\nMaintainer: agent_b\nDepends: libc6 (>= 2.39), libgtk-3-0t64 | libgtk-3-0, libwebkit2gtk-4.1-0, libnotify-bin, libgomp1, librsvg2-bin, pkexec\nSection: utils\nPriority: optional\nDescription: agent_b desktop application\n The agent_b application with a native WebKitGTK window.\n`);
    const name = `agentb-desktop-${arch}.deb`;
    const artifact = path.join(output, name);
    execFileSync("dpkg-deb", ["--root-owner-group", "-Zgzip", "--build", staging, artifact], { stdio: "inherit" });
    const hash = createHash("sha256").update(fs.readFileSync(artifact)).digest("hex");
    sums.push(`${hash}  ${name}`);
    console.log(`${arch}: ${hash}`);
  } finally { removeTreeWithinAllowedRoots(staging, [os.tmpdir()]); }
}
fs.writeFileSync(path.join(output, "agentb-desktop-SHA256SUMS"), sums.join("\n") + "\n");
