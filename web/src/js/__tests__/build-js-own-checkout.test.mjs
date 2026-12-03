import test from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const repoRoot = fileURLToPath(new URL("../../../../", import.meta.url));

const SENTINEL = "ovumcy_theme_copied_checkout_sentinel";

// A copy of the checkout, holding only what the JS build reads, so the build
// under test writes into the copy and never into the tree running the suite.
// It lives under the suite's node_modules/.cache so the copied script still
// resolves `esbuild` by walking up to the suite's node_modules.
function copyCheckoutForBuild(root) {
  for (const path of [
    "scripts/build-js.mjs",
    "package-lock.json",
    "web/src/js/app",
    "web/src/js/settings-export",
    "web/src/js/settings-import",
    "web/src/js/htmx-setup.js",
    "web/src/js/theme-bootstrap.js",
    "web/src/js/timezone-bootstrap.js"
  ]) {
    cpSync(join(repoRoot, path), join(root, path), { recursive: true });
  }
  for (const path of ["package.json", "dist/htmx.min.js", "dist/ext/htmx-2-compat.min.js"]) {
    cpSync(join(repoRoot, "node_modules/htmx.org", path), join(root, "node_modules/htmx.org", path));
  }
  mkdirSync(join(root, "web/static/js"), { recursive: true });

  const core = join(root, "web/src/js/app/00-core.js");
  const source = readFileSync(core, "utf8");
  assert.ok(source.includes('"ovumcy_theme"'), "the sentinel anchor is still in 00-core.js");
  writeFileSync(core, source.replace('"ovumcy_theme"', `"${SENTINEL}"`));
}

test("build-js builds its own checkout when started from another directory", (t) => {
  const cache = join(repoRoot, "node_modules/.cache");
  mkdirSync(cache, { recursive: true });
  const scratch = mkdtempSync(join(cache, "build-js-own-checkout-"));
  const elsewhere = mkdtempSync(join(tmpdir(), "build-js-elsewhere-"));
  t.after(() => {
    rmSync(scratch, { recursive: true, force: true });
    rmSync(elsewhere, { recursive: true, force: true });
  });
  const checkout = join(scratch, "checkout");
  copyCheckoutForBuild(checkout);

  const result = spawnSync(process.execPath, [join(checkout, "scripts/build-js.mjs")], {
    cwd: elsewhere,
    encoding: "utf8"
  });

  assert.equal(result.status, 0, result.stderr);
  const bundle = readFileSync(join(checkout, "web/static/js/app.js"), "utf8");
  assert.ok(bundle.includes(SENTINEL), "the bundle is built from, and written into, the script's own checkout");
  assert.equal(existsSync(join(elsewhere, "web")), false, "nothing is read from or written into the starting directory");
});
