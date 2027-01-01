import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { loadTerms, reportFindings, resolveOutsideList, scanBinary } from "./privacy-gate.mjs";

if (process.platform !== "darwin" || process.arch !== "arm64") throw new Error("build the macOS desktop on an arm64 Mac");
const root = path.resolve(import.meta.dirname, "..");
const output = path.resolve(process.argv[2]);
const version = fs.readFileSync(path.join(root, "internal/buildinfo/buildinfo.go"), "utf8").match(/\bTag\s*=\s*"v(\d+\.\d+\.\d+)"/)[1];
const app = path.join(output, "Agent_b.app");
const contents = path.join(app, "Contents");
const binary = path.join(contents, "MacOS", "agentb");
const updateKey = process.env.AGENTB_PORTABLE_RELEASE_PUBLIC_KEY || "";
if (updateKey && !/^[a-f0-9]{64}$/i.test(updateKey)) throw new Error("invalid portable release public key");
const ldflags = ["-s", "-w"];
if (updateKey) ldflags.push("-X", `harness/internal/buildinfo.PortableReleaseKey=${updateKey}`);
fs.mkdirSync(path.dirname(binary), { recursive: true });
execFileSync("go", ["build", "-tags=macdesktop", "-trimpath", `-ldflags=${ldflags.join(" ")}`, "-o", binary, "./cmd/harness"], {
  cwd: root, stdio: "inherit", env: { ...process.env, GOOS: "darwin", GOARCH: "arm64", CGO_ENABLED: "1" },
});
const bytes = fs.readFileSync(binary);
if (bytes.readUInt32LE(0) !== 0xfeedfacf || bytes.readUInt32LE(4) !== 0x0100000c) throw new Error("incorrect macOS executable architecture");
const findings = scanBinary([binary], process.argv.includes("--privacy") ? loadTerms(resolveOutsideList()) : []);
if (findings.length) { reportFindings(findings); throw new Error("macOS desktop binary failed privacy scan"); }
fs.writeFileSync(path.join(contents, "Info.plist"), `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>app.agentb.desktop</string>
<key>CFBundleExecutable</key><string>agentb</string>
<key>CFBundleIconFile</key><string>Agent_b.icns</string>
<key>CFBundleName</key><string>agent_b</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>${version}</string>
<key>CFBundleVersion</key><string>${version}</string>
<key>LSMinimumSystemVersion</key><string>14.0</string>
<key>NSHighResolutionCapable</key><true/>
<key>NSMicrophoneUsageDescription</key><string>Record your voice when you choose Dictate.</string>
<key>NSSpeechRecognitionUsageDescription</key><string>Turn your dictation into text.</string>
</dict></plist>\n`);
execFileSync("plutil", ["-lint", path.join(contents, "Info.plist")], { stdio: "inherit" });
// The app icon is the B tile in web/assets/mark.svg, rendered at build time into the bundle; no
// copy is committed, so it cannot drift from the drawing (block 777's rule for every mark).
const resources = path.join(contents, "Resources");
fs.mkdirSync(resources, { recursive: true });
const iconset = path.join(output, "Agent_b.iconset");
fs.mkdirSync(iconset);
try {
  for (const [name, size] of [["icon_16x16", 16], ["icon_16x16@2x", 32], ["icon_32x32", 32], ["icon_32x32@2x", 64], ["icon_128x128", 128], ["icon_128x128@2x", 256], ["icon_256x256", 256], ["icon_256x256@2x", 512], ["icon_512x512", 512], ["icon_512x512@2x", 1024]])
    execFileSync("sips", ["-s", "format", "png", "-z", String(size), String(size), path.join(root, "web", "assets", "mark.svg"), "--out", path.join(iconset, `${name}.png`)], { stdio: "ignore" });
  execFileSync("iconutil", ["-c", "icns", iconset, "-o", path.join(resources, "Agent_b.icns")], { stdio: "inherit" });
} finally {
  fs.rmSync(iconset, { recursive: true, force: true });
}
const name = "agentb-macos-desktop-arm64-unsigned.zip";
const archive = path.join(output, name);
execFileSync("ditto", ["-c", "-k", "--keepParent", app, archive], { stdio: "inherit" });
const hash = createHash("sha256").update(fs.readFileSync(archive)).digest("hex");
fs.writeFileSync(path.join(output, "agentb-macos-desktop-SHA256SUMS"), `${hash}  ${name}\n`);
console.log(`arm64: ${hash}`);
