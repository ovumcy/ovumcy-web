import test from "node:test";
import assert from "node:assert/strict";
import { EventEmitter } from "node:events";

import { hasExited, stopChild } from "../../../../scripts/stop-child.mjs";

// A child process as Node reports it: `exit` is emitted once, and exitCode or
// signalCode is set by then. `endsOn` are the signals it obeys.
function fakeChild({ exitCode = null, signalCode = null, endsOn = [] } = {}) {
  const child = new EventEmitter();
  Object.assign(child, { pid: 4242, exitCode, signalCode, received: [] });
  child.kill = (signal) => {
    child.received.push(signal);
    if (endsOn.includes(signal)) {
      queueMicrotask(() => {
        child.signalCode = signal;
        child.emit("exit", null, signal);
      });
    }
    return true;
  };
  return child;
}

const posix = { platform: "linux", timeoutMs: 20 };

test("a child a signal ended counts as exited, and stopping it returns at once", async () => {
  const child = fakeChild({ signalCode: "SIGKILL" });
  assert.equal(hasExited(child), true);
  await stopChild(child, posix);
  assert.deepEqual(child.received, []);
});

test("a child that returned a code counts as exited", async () => {
  const child = fakeChild({ exitCode: 0 });
  assert.equal(hasExited(child), true);
  await stopChild(child, posix);
  assert.deepEqual(child.received, []);
});

test("a running child is asked to end and waited for", async () => {
  const child = fakeChild({ endsOn: ["SIGTERM"] });
  assert.equal(hasExited(child), false);
  await stopChild(child, posix);
  assert.deepEqual(child.received, ["SIGTERM"]);
  assert.equal(hasExited(child), true);
});

test("a child that ignores the request is killed", async () => {
  const child = fakeChild({ endsOn: ["SIGKILL"] });
  await stopChild(child, posix);
  assert.deepEqual(child.received, ["SIGTERM", "SIGKILL"]);
});

test("a child that outlives SIGKILL is an error, never an endless wait", async () => {
  await assert.rejects(stopChild(fakeChild(), posix), /did not exit/);
});
