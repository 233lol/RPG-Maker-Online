import test from "node:test";
import assert from "node:assert/strict";
import { WORKER_PURE_MODULE_SET, workerDependencySpecifiers, workerSourceParallelSafe } from "../src/worker_protocol.ts";

test("parallel worker compatibility classifier accepts pure compute scripts and rejects runtime-dependent ones", () => {
  assert.ok(WORKER_PURE_MODULE_SET.has("crypto"));
  assert.ok(!WORKER_PURE_MODULE_SET.has("fs"));
  assert.equal(
    workerSourceParallelSafe(
      `const { parentPort, workerData } = require("worker_threads"); const crypto = require("node:crypto"); parentPort.postMessage(crypto.createHash("sha256").update(String(workerData.n)).digest("hex"));`
    ),
    true
  );
  assert.equal(workerSourceParallelSafe(`const fs = require("fs"); fs.readFileSync("x");`), false);
  assert.equal(
    workerSourceParallelSafe(`const p = require("path"); const n = require("./math.js"); parentPort.postMessage(n.add(1, 2));`),
    true
  );
  assert.equal(workerSourceParallelSafe(`import { x } from "./mod.js"; parentPort.postMessage(x);`), false);
  assert.equal(workerSourceParallelSafe(`const name = Math.random() > 2 ? "fs" : "crypto"; require(name);`), false);
  assert.equal(workerSourceParallelSafe(`window.document.title = "x";`), false);
  assert.deepEqual(workerDependencySpecifiers(`require("./a"); require("crypto"); require("../b.js"); require("/abs/c.js");`), [
    "./a",
    "../b.js",
    "/abs/c.js",
  ]);
});
