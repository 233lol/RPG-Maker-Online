import test from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { computeBuildVersion, injectServiceWorkerVersion, SW_VERSION_PLACEHOLDER } from "../scripts/sw-version.mjs";

function makeDist() {
  const dir = mkdtempSync(join(tmpdir(), "rmo-sw-"));
  mkdirSync(join(dir, "assets"));
  writeFileSync(join(dir, "index.html"), "<!doctype html><script src=/assets/app.js></script>");
  writeFileSync(join(dir, "assets", "app.js"), "console.log('shell v1')");
  writeFileSync(join(dir, "sw.js"), `const VERSION = "${SW_VERSION_PLACEHOLDER}";\n`);
  writeFileSync(join(dir, "placeholder.txt"), "keep\n");
  return dir;
}

test("injectServiceWorkerVersion injects a content hash and is stable", () => {
  const dir = makeDist();
  try {
    assert.equal(computeBuildVersion(dir).startsWith("rmo-shell-"), true);
    const first = injectServiceWorkerVersion(dir);
    assert.match(first, /^rmo-shell-[0-9a-f]{12}$/);
    const sw = readFileSync(join(dir, "sw.js"), "utf8");
    assert.equal(sw, `const VERSION = "${first}";\n`);
    assert.equal(sw.includes(SW_VERSION_PLACEHOLDER), false);
    // Recomputing after injection yields the same version because sw.js is excluded.
    assert.equal(computeBuildVersion(dir), first);
    // The placeholder can only be consumed once.
    assert.throws(() => injectServiceWorkerVersion(dir), /placeholder/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("injectServiceWorkerVersion changes when shell content changes", () => {
  const dir = makeDist();
  try {
    const before = injectServiceWorkerVersion(dir);
    writeFileSync(join(dir, "assets", "app.js"), "console.log('shell v2')");
    writeFileSync(join(dir, "sw.js"), `const VERSION = "${SW_VERSION_PLACEHOLDER}";\n`);
    const after = injectServiceWorkerVersion(dir);
    assert.notEqual(after, before);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
