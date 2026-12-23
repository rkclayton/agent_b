import fs from "node:fs";
import path from "node:path";
import os from "node:os";
import { createHash } from "node:crypto";
import { gunzipSync } from "node:zlib";
import { loadTerms, reportFindings, resolveOutsideList, scanBinary } from "./privacy-gate.mjs";
import { removeTreeWithinAllowedRoots } from "./removal-guard.mjs";

function arMember(archive, name) {
  if (archive.subarray(0, 8).toString() !== "!<arch>\n") throw new Error("invalid Debian archive");
  for (let offset = 8; offset + 60 <= archive.length;) {
    const member = archive.subarray(offset, offset + 16).toString().trim().replace(/\/$/, "");
    const size = Number.parseInt(archive.subarray(offset + 48, offset + 58).toString().trim(), 10);
    if (!Number.isSafeInteger(size) || size < 0 || offset + 60 + size > archive.length) throw new Error("invalid Debian archive member");
    if (member === name) return archive.subarray(offset + 60, offset + 60 + size);
    offset += 60 + size + size % 2;
  }
  throw new Error(`missing ${name}`);
}
function tarMember(tar, name) {
  for (let offset = 0; offset + 512 <= tar.length;) {
    const rawName = tar.subarray(offset, offset + 100).toString().split("\0")[0];
    if (!rawName) break;
    const member = rawName.replace(/^\.\//, "");
    const size = Number.parseInt(tar.subarray(offset + 124, offset + 136).toString().replace(/\0/g, "").trim(), 8);
    if (!Number.isSafeInteger(size) || size < 0 || offset + 512 + size > tar.length) throw new Error("invalid package data member");
    if (member === name) return tar.subarray(offset + 512, offset + 512 + size);
    offset += 512 + Math.ceil(size / 512) * 512;
  }
  throw new Error(`missing ${name}`);
}
const directory = path.resolve(process.argv[2]);
const expected = process.argv[3]?.replace(/^v/, "");
const terms = loadTerms(resolveOutsideList());
const sums = fs.readFileSync(path.join(directory, "agentb-desktop-SHA256SUMS"), "utf8");
const staging = fs.mkdtempSync(path.join(os.tmpdir(), "agentb-desktop-verify-"));
try {
  for (const [arch, machine] of [["amd64", 62], ["arm64", 183]]) {
    const name = `agentb-desktop-${arch}.deb`, archive = fs.readFileSync(path.join(directory, name));
    const hash = createHash("sha256").update(archive).digest("hex");
    if (!sums.split(/\r?\n/).includes(`${hash}  ${name}`)) throw new Error(`checksum mismatch for ${name}`);
    const control = tarMember(gunzipSync(arMember(archive, "control.tar.gz")), "control").toString();
    if (!control.includes(`Architecture: ${arch}\n`) || !control.includes(`Version: ${expected}\n`)) throw new Error(`incorrect package identity ${name}`);
    const data = gunzipSync(arMember(archive, "data.tar.gz"));
    const binary = tarMember(data, "usr/bin/agentb-desktop");
    if (binary.subarray(0, 4).toString("hex") !== "7f454c46" || binary.readUInt16LE(18) !== machine) throw new Error(`incorrect executable ${name}`);
    const launcher = tarMember(data, "usr/share/applications/agentb.desktop").toString();
    if (!launcher.includes("Exec=/usr/bin/agentb-desktop --window\n") || !launcher.includes("Icon=agentb\n")) throw new Error(`incorrect launcher ${name}`);
    tarMember(data, "usr/share/icons/hicolor/scalable/apps/agentb.svg");
    const executable = path.join(staging, `agentb-desktop-${arch}`);
    fs.writeFileSync(executable, binary);
    const findings = scanBinary([executable], terms);
    if (findings.length) { reportFindings(findings); throw new Error(`desktop privacy scan failed ${name}`); }
    console.log(`${name} verified ${hash}`);
  }
} finally { removeTreeWithinAllowedRoots(staging, [os.tmpdir()]); }
