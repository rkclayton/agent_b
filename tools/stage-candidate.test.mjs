import { checkIcon, iconFiles } from "./build-icon.mjs";
import assert from "node:assert/strict";
import fs from "node:fs";
import { createRequire } from "node:module";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { requireProductIcon, stagedToRemove, windowsPowerShellEnvironment, workerScratch, workerScratchRoot } from "./stage-candidate.mjs";

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

function iconSizes(bytes) {
  assert.equal(bytes.readUInt16LE(0), 0);
  assert.equal(bytes.readUInt16LE(2), 1);
  const count = bytes.readUInt16LE(4), sizes = [];
  for (let index = 0; index < count; index++) {
    const at = 6 + index * 16;
    sizes.push(bytes[at] || 256);
  }
  return sizes;
}

const browserInstalled = (() => { try { createRequire(import.meta.url).resolve("@playwright/test"); return true; } catch { return false; } })();
test("both icon files are the B tile drawing at every size 38h", { skip: (process.platform !== "win32" || !browserInstalled) && "the drawing is rendered by Edge through Playwright" }, async () => {
  for (const file of iconFiles) assert.deepEqual(await checkIcon(file), [], file);
});

test("the approved icon is copied whole and carries every Windows size 2u5", () => {
  const shipped = fs.readFileSync(path.join(repository, "web", "assets", "Agent_b.ico"));
  assert.deepEqual(iconSizes(shipped), [16, 20, 24, 32, 40, 48, 64, 128, 256]);
  assert.deepEqual(fs.readFileSync(path.join(repository, "cmd", "harness", "Agent_b.ico")), shipped);
  const mark = fs.readFileSync(path.join(repository, "web", "assets", "mark.svg"), "utf8");
  assert.match(mark, /^<svg[\s\S]*<\/svg>\s*$/);
  const installer = fs.readFileSync(path.join(repository, "scripts", "install-Agent_b.ps1"), "utf8");
  assert.equal((installer.match(/ShellIconRefresh\]::SHChangeNotify/g) || []).length, 1);
  assert.match(installer, /SHChangeNotify\(0x08000000, 0,/);
});

test("every platform build takes its icon from the one mark drawing and names it whole", () => {
  const mark = "web/assets/mark.svg";
  const builds = {
    mac: fs.readFileSync(path.join(repository, "tools", "build-macos-desktop.mjs"), "utf8"),
    linux: fs.readFileSync(path.join(repository, "tools", "build-linux-desktop.mjs"), "utf8"),
    windows: fs.readFileSync(path.join(repository, "tools", "build-icon.mjs"), "utf8"),
  };
  // A committed second copy of the drawing beside a build script is the drift this refuses.
  assert.doesNotMatch(builds.mac, /base64[^\n]*icon|icon[^\n]*base64/, "the Mac bundle carries no embedded copy of the drawing");
  for (const [platform, source] of Object.entries(builds))
    assert.match(source, /mark\.svg/, platform + " must draw its icon from the one drawing at " + mark);
  // The manifest and the file written must agree, or macOS substitutes its generic app sheet.
  const named = builds.mac.match(/<key>CFBundleIconFile<\/key><string>([\w.]+)<\/string>/)?.[1];
  assert.equal(named, "Agent_b.icns");
  const written = [...builds.mac.matchAll(/path\.join\(resources, "([\w.]+)"\)/g)].map((m) => m[1]);
  assert.deepEqual(written, [named], "the icon written must carry exactly the name the manifest gives");
  const workflow = fs.readFileSync(path.join(repository, ".github", "workflows", "macos-desktop.yml"), "utf8");
  assert.match(workflow, new RegExp("test -s [^\\n]*" + named.replace(".", "\\.")), "the hosted check must prove the named icon is in the bundle");
});


test("only the three newest staged versions are kept, by version and not by name", () => {
  const names = ["v0.69.0", "v0.70.0", "v0.69.1", "v0.9.0", "v0.10.0", "notes", "v1.0"];
  assert.deepEqual(stagedToRemove(names), ["v0.10.0", "v0.9.0"]);
  assert.deepEqual(stagedToRemove(["v0.69.0"]), []);
});

test("worker scratch is one folder per order under %TEMP%\\agentb-worker", () => {
  const temp = path.resolve("scratch-temp");
  assert.equal(workerScratch("v0.69.0", temp), path.join(temp, "agentb-worker", "v0.69.0"));
  assert.equal(workerScratchRoot(temp), path.join(temp, "agentb-worker"));
  for (const bad of ["", "..", "../x", "a/b", "a\\b"]) assert.throws(() => workerScratch(bad, temp));
});

test("Windows PowerShell staging receives only native module roots", () => {
  const environment = windowsPowerShellEnvironment({
    SystemRoot: "C:\\Windows",
    ProgramFiles: "C:\\Program Files",
    USERPROFILE: "C:\\Users\\Operator",
    PSModulePath: "C:\\Program Files\\PowerShell\\Modules",
  });
  assert.equal(environment.PSModulePath, [
    "C:\\Users\\Operator\\Documents\\WindowsPowerShell\\Modules",
    "C:\\Program Files\\WindowsPowerShell\\Modules",
    "C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\Modules",
  ].join(path.win32.delimiter));
});

test("staging refuses a candidate without the product icon", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "agentb-icon-test-"));
  try {
    assert.throws(() => requireProductIcon(root), /staged product icon is missing/);
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});
