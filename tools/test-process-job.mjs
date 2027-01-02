import { spawn, execFile } from "node:child_process";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

let binding;

export const windowsTestBrowserArgs = process.platform === "win32" ? [
  "--edge-skip-compat-layer-relaunch",
  "--do-not-de-elevate",
] : [];

// Bind the test process before it can start any browser or fixture child.
// The watcher owns the job handle and stays outside the job it watches.
export function bindTestProcesses() {
  if (process.platform !== "win32" || process.env.AGENTB_TEST_JOB === "1") return Promise.resolve();
  binding ??= new Promise((resolve, reject) => {
    const watcher = spawn(join(process.env.SystemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
      ["-NoLogo", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-File",
        fileURLToPath(new URL("./test-process-job.ps1", import.meta.url)), "-Owner", String(process.pid)],
      { windowsHide: true, stdio: ["ignore", "pipe", "pipe"] });
    let output = "", error = "";
    watcher.stderr.on("data", chunk => { error += chunk; });
    watcher.once("error", reject);
    watcher.once("close", code => reject(new Error(`Test process job failed (${code}): ${error.trim()}`)));
    watcher.stdout.on("data", chunk => {
      output += chunk;
      if (!/^ready\r?\n/.test(output)) return;
      watcher.stdout.destroy();
      watcher.stderr.destroy();
      watcher.unref();
      process.env.AGENTB_TEST_JOB = "1";
      resolve();
    });
  });
  return binding;
}

export async function stopTestBrowser(child) {
  if (!child.pid || child.exitCode !== null || child.signalCode !== null) return;
  if (process.platform !== "win32") {
    child.kill();
    return;
  }
  try {
    await promisify(execFile)(join(process.env.SystemRoot, "System32", "taskkill.exe"),
      ["/PID", String(child.pid), "/T", "/F"], { windowsHide: true });
  } catch (error) {
    // A renderer can exit while taskkill walks the tree. Its parent may
    // already be gone while Node is still dispatching the exit event.
    if (child.exitCode === null && child.signalCode === null) {
      await new Promise(resolve => {
        const finish = () => { clearTimeout(timer); child.off("exit", finish); resolve(); };
        const timer = setTimeout(finish, 1000);
        child.once("exit", finish);
      });
    }
    if (child.exitCode === null && child.signalCode === null) throw error;
    process.stderr.write(`Browser exited during cleanup: ${error.message}\n`);
  }
}
