import { lstat, mkdir, mkdtemp, readdir, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { removeTreeWithinAllowedRoots } from "./removal-guard.mjs";

const scratchAge = 48 * 60 * 60 * 1000;
const scratchBytes = 128 * 1024 * 1024;
const scratchPrefix = /^run-[A-Za-z0-9]{6}$/;
const leaseName = "writer.json";
const leaseVersion = 1;

function alive(pid) {
  if (!Number.isSafeInteger(pid) || pid < 1) return false;
  try { process.kill(pid, 0); return true; } catch (error) { return error.code !== "ESRCH"; }
}

async function bytesIn(directory) {
  let bytes = 0;
  for (const entry of await readdir(directory, { withFileTypes: true })) {
    const path = join(directory, entry.name);
    if (entry.isDirectory()) bytes += await bytesIn(path);
    if (entry.isFile()) bytes += (await lstat(path)).size;
  }
  return bytes;
}

export async function pruneTestScratch(root, { now = Date.now(), age = scratchAge, limit = scratchBytes, writerAlive = alive } = {}) {
  let bytes = 0;
  const closed = [];
  for (const entry of await readdir(root, { withFileTypes: true })) {
    if (!entry.isDirectory() || !scratchPrefix.test(entry.name)) continue;
    const path = join(root, entry.name);
    try {
      const info = await lstat(path);
      let lease;
      try {
        const owner = join(path, leaseName);
        const marker = await lstat(owner);
        if (!marker.isFile() || marker.size > 256) continue;
        lease = JSON.parse(await readFile(owner, "utf8"));
      }
      catch (error) {
        if (error.code !== "ENOENT" && !(error instanceof SyntaxError)) throw error;
        continue;
      }
      if (lease?.version !== leaseVersion || writerAlive(lease.parent) || writerAlive(lease.child)) continue;
      const size = await bytesIn(path);
      bytes += size;
      closed.push({ path, size, last: info.mtimeMs });
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
  }
  closed.sort((left, right) => left.last - right.last);
  for (const item of closed) {
    if (now - item.last < age && bytes <= limit) break;
    try {
      removeTreeWithinAllowedRoots(item.path, [root], "test scratch retention");
      bytes -= item.size;
    } catch (error) {
      if (error.code !== "ENOENT" && error.code !== "EPERM" && error.code !== "EBUSY" && error.code !== "EACCES") throw error;
    }
  }
  return bytes;
}

export async function openTestScratch() {
  const root = join(tmpdir(), "agentb-test-scratch");
  await mkdir(root, { recursive: true, mode: 0o700 });
  const info = await lstat(root);
  if (!info.isDirectory() || info.isSymbolicLink()) throw new Error("Test scratch root is not a plain directory");
  await pruneTestScratch(root);
  const path = await mkdtemp(join(root, "run-"));
  const lease = { version: leaseVersion, parent: process.pid };
  const setWriter = async (child) => {
    lease.child = child;
    await writeFile(join(path, leaseName), JSON.stringify(lease), { mode: 0o600 });
  };
  await setWriter();
  return {
    path,
    setWriter,
    async close() {
      if (alive(lease.child)) return;
      try { removeTreeWithinAllowedRoots(path, [root], "test scratch cleanup"); }
      catch (error) {
        if (!["EPERM", "EBUSY", "EACCES"].includes(error.code)) throw error;
        lease.parent = 0;
        await setWriter();
        process.stderr.write("Test scratch cleanup deferred because a file is still locked.\n");
      }
    },
  };
}
