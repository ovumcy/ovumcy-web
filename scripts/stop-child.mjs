import { spawn } from "node:child_process";
import process from "node:process";

// hasExited covers both ways a child ends: a child a signal ended keeps a null
// exitCode for good and names the signal in signalCode.
export function hasExited(child) {
  return child.exitCode !== null || child.signalCode !== null;
}

function exitedWithin(child, timeoutMs) {
  return new Promise((resolve) => {
    const timer = setTimeout(() => resolve(false), timeoutMs);
    child.once("exit", () => {
      clearTimeout(timer);
      resolve(true);
    });
  });
}

// stopChild ends the child and returns once it has exited. A child that is
// already gone emits no further "exit", so waiting for one would leave the
// caller's promise open, and Node ends a script with nothing left to run with
// code 0 — a failed run reported as a passed one.
export async function stopChild(child, { platform = process.platform, timeoutMs = 5_000 } = {}) {
  if (!child || hasExited(child)) {
    return;
  }

  if (platform === "win32") {
    await new Promise((resolve) => {
      const killer = spawn("taskkill", ["/pid", String(child.pid), "/t", "/f"], { stdio: "ignore" });
      killer.once("exit", () => resolve());
      killer.once("error", () => resolve());
    });
    return;
  }

  const exited = exitedWithin(child, timeoutMs);
  child.kill("SIGTERM");
  if (await exited) {
    return;
  }
  const killed = exitedWithin(child, timeoutMs);
  child.kill("SIGKILL");
  if (!(await killed)) {
    throw new Error(`process ${child.pid} did not exit after SIGKILL`);
  }
}
