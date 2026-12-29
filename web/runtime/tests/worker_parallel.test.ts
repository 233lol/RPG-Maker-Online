import test from "node:test";
import assert from "node:assert/strict";
import {
  WORKER_PURE_MODULE_SET,
  workerDependencySpecifiers,
  workerModuleSpecifiers,
  workerParallelBlocker,
  workerSourceParallelSafe,
} from "../src/worker_protocol.ts";

test("parallel worker compatibility classifier accepts pure compute and virtual-fs scripts", () => {
  assert.ok(WORKER_PURE_MODULE_SET.has("crypto"));
  assert.ok(WORKER_PURE_MODULE_SET.has("fs"));
  assert.ok(WORKER_PURE_MODULE_SET.has("fs/promises"));
  assert.ok(WORKER_PURE_MODULE_SET.has("util"));
  assert.ok(!WORKER_PURE_MODULE_SET.has("child_process"));
  assert.equal(
    workerSourceParallelSafe(
      `const { parentPort, workerData } = require("worker_threads"); const crypto = require("node:crypto"); parentPort.postMessage(crypto.createHash("sha256").update(String(workerData.n)).digest("hex"));`
    ),
    true
  );
  assert.equal(
    workerSourceParallelSafe(
      `const fs = require("fs"); const path = require("path"); const data = fs.readFileSync(path.join(__dirname, "data.json"), "utf8"); parentPort.postMessage(data);`
    ),
    true
  );
  assert.equal(workerSourceParallelSafe(`const fs = require("node:fs/promises"); fs.readFile("x");`), true);
  assert.equal(
    workerSourceParallelSafe(`const p = require("path"); const n = require("./math.js"); parentPort.postMessage(n.add(1, 2));`),
    true
  );
  assert.equal(workerSourceParallelSafe(`const fs = require("fs"); fs.readFileSync("x");`), true);
  assert.equal(workerSourceParallelSafe(`import { x } from "./mod.js"; parentPort.postMessage(x);`), true);
  assert.equal(workerSourceParallelSafe(`import fs from "node:fs"; import { join } from "path"; export const out = join("a", "b");`), true);
  assert.equal(workerSourceParallelSafe(`const mod = await import("./mod.js"); parentPort.postMessage(mod.x);`), true);
  assert.equal(workerSourceParallelSafe(`import cp from "node:child_process";`), false);
  assert.equal(workerSourceParallelSafe(`import(name);`), false);
  assert.equal(workerSourceParallelSafe(`const name = Math.random() > 2 ? "fs" : "crypto"; require(name);`), false);
  assert.equal(workerSourceParallelSafe(`window.document.title = "x";`), false);
  assert.equal(workerSourceParallelSafe(`const cp = require("child_process");`), false);
  assert.equal(workerSourceParallelSafe(`const { Worker } = require("worker_threads"); new Worker(__filename);`), false);
  assert.deepEqual(workerDependencySpecifiers(`require("./a"); require("crypto"); require("../b.js"); require("/abs/c.js");`), [
    "./a",
    "../b.js",
    "/abs/c.js",
  ]);
  assert.deepEqual(
    workerDependencySpecifiers(
      `import x from "./esm-a.js"; export { y } from "./esm-b.js"; import "./side.js"; const z = await import("./dyn.js");`
    ).sort(),
    ["./dyn.js", "./esm-a.js", "./esm-b.js", "./side.js"]
  );
  assert.ok(workerModuleSpecifiers(`import crypto from "node:crypto";`).includes("node:crypto"));
});

test("parallel worker blocker explains why a script falls back to the main thread", () => {
  assert.equal(workerParallelBlocker(`const fs = require("fs");`), null);
  assert.equal(workerParallelBlocker(`import x from "./x.js";`), null);
  assert.match(String(workerParallelBlocker(`import cp from "node:child_process";`)), /child_process/);
  assert.match(String(workerParallelBlocker(`import(name);`)), /动态 import/);
  assert.match(String(workerParallelBlocker(`document.title = "x";`)), /window\/document\/nw/);
  assert.match(String(workerParallelBlocker(`require(name);`)), /动态 require/);
  assert.match(String(workerParallelBlocker(`require("child_process");`)), /child_process/);
  assert.match(String(workerParallelBlocker(`new Worker("x.js");`)), /嵌套 Worker/);
});
