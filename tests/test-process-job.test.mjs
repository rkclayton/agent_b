import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { createInterface } from "node:readline";
import { setTimeout as delay } from "node:timers/promises";
import test from "node:test";
import { stopTestBrowser } from "../tools/test-process-job.mjs";

const grandchild = "setInterval(() => {}, 1000)";
const child = `
const { spawn } = require("node:child_process");
const descendant = spawn(process.execPath, ["-e", ${JSON.stringify(grandchild)}], { windowsHide: true, stdio: "ignore" });
console.log(descendant.pid);
setInterval(() => {}, 1000);
`;

const fixture = `
import { spawn } from "node:child_process";
import { bindTestProcesses } from ${JSON.stringify(new URL("../tools/test-process-job.mjs", import.meta.url).href)};
if (process.argv[1] === "bound") await bindTestProcesses();
const child = spawn(process.execPath, ["-e", ${JSON.stringify(child)}], {
  detached: true, windowsHide: true, stdio: ["ignore", "pipe", "inherit"],
});
console.log(child.pid);
child.stdout.pipe(process.stdout);
setInterval(() => {}, 1000);
`;

function running(pid) {
  try {
    return process.kill(pid, 0);
  } catch (error) {
    if (error.code !== "ESRCH") throw error;
    return false;
  }
}

test("a Windows job ends the child and grandchild when the test runner dies", { skip: process.platform !== "win32", timeout: 30000 }, async () => {
  for (const mode of ["unbound", "bound"]) {
    const owner = spawn(process.execPath, ["--input-type=module", "-e", fixture, mode], {
      windowsHide: true, stdio: ["ignore", "pipe", "inherit"],
      env: { ...process.env, AGENTB_TEST_JOB: "" },
    });
    const output = createInterface({ input: owner.stdout });
    const pids = [];
    try {
      const lines = output[Symbol.asyncIterator]();
      for (let i = 0; i < 2; i++) {
        const pid = Number((await lines.next()).value);
        assert.ok(pid > 0 && running(pid), "the fixture process was alive before the runner died");
        pids.push(pid);
      }
      const ended = once(owner, "exit");
      owner.kill();
      await ended;
      if (mode === "unbound") {
        assert.ok(pids.every(running), "the old launch leaves both descendants alive");
      } else {
        const deadline = Date.now() + 5000;
        while (pids.some(running) && Date.now() < deadline) await delay(50);
        assert.ok(pids.every(pid => !running(pid)), "the job terminates every descendant");
      }
    } finally {
      output.close();
      if (owner.exitCode === null && owner.signalCode === null) {
        const ended = once(owner, "exit");
        owner.kill();
        await ended;
      }
      for (const pid of pids) {
        if (running(pid)) await stopTestBrowser({ pid, exitCode: null, signalCode: null });
      }
    }
  }
});
