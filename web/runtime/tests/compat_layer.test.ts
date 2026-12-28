import test from "node:test";
import assert from "node:assert/strict";
import { installShims } from "../src/nw.ts";
import { createFS } from "../src/fs.ts";
import { VirtualFS } from "../src/vfs.ts";
import { buildAssetCacheRegistration, installGameAssetCache } from "../src/asset_cache.ts";

test("partial compat shims expose shaped fallbacks and diagnostics", async () => {
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const fs = createFS(vfs, () => {});
    const warnings: string[] = [];
    const { require } = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, {
      quit() {},
      warn: (m) => warnings.push(m),
    });

    const mod = require("module");
    assert.equal(mod.isBuiltin("child_process"), true);
    assert.equal(mod.isBuiltin("node:fs/promises"), true);
    assert.equal(mod.isBuiltin("path/posix"), true);
    assert.ok(mod.builtinModules.includes("fs/promises"));
    const cp = require("child_process");
    assert.ok(warnings.some((w) => w.includes("child_process")));
    const err = await new Promise<any>((resolve) => {
      const child = cp.spawn("echo", ["hi"]);
      child.on("error", (e: any) => resolve(e));
    });
    assert.equal(err.code, "ERR_RMO_UNSUPPORTED");
    assert.match(err.message, /browser runtime/);
    const execResult = await new Promise<any[]>((resolve) => {
      cp.exec("echo hi", (callbackErr: any, stdout: string, stderr: string) => resolve([callbackErr, stdout, stderr]));
    });
    assert.equal(execResult[0].code, "ERR_RMO_UNSUPPORTED");
    assert.equal(execResult[1], "");
    assert.throws(() => cp.execSync("echo hi"), /not supported in the browser runtime/);
    const dgram = require("dgram");
    assert.ok(warnings.some((w) => w.includes("dgram")));
    const socket = dgram.createSocket("udp4");
    const listening = new Promise<void>((resolve) => socket.on("listening", resolve));
    socket.bind(0, "127.0.0.1");
    await listening;
    assert.equal(socket.address().port, 0);
    const sendErr = await new Promise<any>((resolve) => socket.send(Buffer.from("x"), 1234, "127.0.0.1", resolve));
    assert.equal(sendErr.code, "ERR_RMO_UNSUPPORTED");
    const closed = new Promise<void>((resolve) => socket.on("close", resolve));
    socket.close();
    await closed;
    const repl = require("repl");
    const rl = repl.start({ prompt: ">", input: process.stdin, output: { write() {} } });
    const lines: string[] = [];
    rl.on("line", (line: string) => lines.push(line));
    rl.write("1+1\n");
    assert.deepEqual(lines, ["1+1"]);
    rl.close();
    const wasi = require("wasi");
    assert.ok(warnings.some((w) => w.includes("wasi")));
    const instance = new wasi.WASI();
    assert.equal(typeof instance.wasiInstance, "undefined");
    assert.throws(() => instance.start({}), /not supported in the browser runtime/);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("asset cache registration builds host/path-mode URLs and clears via worker message", async () => {
  const host = buildAssetCacheRegistration({
    base: "",
    runtimeVersion: "abc",
    gameUpdatedAt: 123,
    locationObject: { origin: "https://g1.example.test" },
  });
  assert.equal(host.url, "https://g1.example.test/_rmo/sw.js?u=123&v=abc");
  assert.equal(host.scope, "https://g1.example.test/");
  const pathMode = buildAssetCacheRegistration({
    base: "/play/g1",
    runtimeVersion: "abc",
    gameUpdatedAt: 123,
    locationObject: { origin: "https://rmo.example.test" },
  });
  assert.equal(pathMode.url, "https://rmo.example.test/play/g1/_rmo/sw.js?u=123&v=abc");
  assert.equal(pathMode.scope, "https://rmo.example.test/play/g1/");

  const registered: any[] = [];
  let cleared = 0;
  const worker = {
    postMessage(msg: any, ports?: any[]) {
      if (msg.type === "rmo-clear-assets") {
        cleared++;
        ports?.[0]?.postMessage({ ok: true });
      }
    },
  };
  const fakeNavigator = {
    serviceWorker: {
      register: async (url: string, opts: any) => {
        registered.push({ url, opts });
        return { active: worker };
      },
      getRegistration: async () => ({ active: worker }),
    },
  };
  const cache = installGameAssetCache({
    base: "/play/g1",
    runtimeVersion: "abc",
    gameUpdatedAt: 123,
    navigatorObject: fakeNavigator,
    locationObject: { origin: "https://rmo.example.test" },
  });
  assert.equal(cache.supported, true);
  await cache.registrationPromise;
  assert.equal(registered.length, 1);
  assert.equal(registered[0].opts.scope, "https://rmo.example.test/play/g1/");
  assert.equal(await cache.clear(), true);
  assert.equal(cleared, 1);
  const unsupported = installGameAssetCache({ navigatorObject: {} });
  assert.equal(unsupported.supported, false);
  assert.equal(await unsupported.clear(), false);
});
