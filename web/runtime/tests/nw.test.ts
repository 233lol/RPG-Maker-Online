import test from "node:test";
import assert from "node:assert/strict";
import { installShims } from "../src/nw.ts";
import { createFS } from "../src/fs.ts";
import { VirtualFS } from "../src/vfs.ts";

test("nw require loads local CommonJS modules from game assets", () => {
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const files: Record<string, Uint8Array> = {
      "js/util.js": new TextEncoder().encode(
        "exports.add = (a, b) => a + b;\nexports.dir = __dirname;\n"
      ),
      "js/main.js": new TextEncoder().encode(
        "const util = require('./util');\nconst data = require('../config.json');\nconst pkg = require('./pkg');\nconst dep = require('helper');\nconst ex = require('expkg');\nconst esmMod = require('./esm.mjs');\nconst drv = require('C:/Games/Fixture/www/js/util.js');\nmodule.exports = { sum: util.add(2, 3), value: data.value, dir: util.dir, pkg: pkg.name, dep: dep.name, ex: ex.name, esm: esmMod.default.value, named: esmMod.double(4), drv: drv.add(1, 1) };\n"
      ),
      "js/pkg/package.json": new TextEncoder().encode(JSON.stringify({ main: "lib/entry.js" })),
      "js/pkg/lib/entry.js": new TextEncoder().encode("module.exports = { name: 'pkg-main' };\n"),
      "js/esm.mjs": new TextEncoder().encode(
        "export default ({ value: 7 });\nexport const double = (n) => n * 2;\n"
      ),
      "node_modules/helper/package.json": new TextEncoder().encode(JSON.stringify({ main: "index.js" })),
      "node_modules/helper/index.js": new TextEncoder().encode("module.exports = { name: 'node-modules-helper' };\n"),
      "node_modules/expkg/package.json": new TextEncoder().encode(JSON.stringify({ exports: { ".": { require: "./cjs.js", import: "./esm.js" } } })),
      "node_modules/expkg/cjs.js": new TextEncoder().encode("module.exports = { name: 'exports-require' };\n"),
      "config.json": new TextEncoder().encode(JSON.stringify({ value: 42 })),
    };
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], (rel) => files[rel] ?? null);
    const fs = createFS(vfs, () => {});
    const warnings: string[] = [];
    const { require } = installShims(
      { game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } },
      fs,
      { quit() {}, warn: (m) => warnings.push(m) }
    );
    const mod = require("/rpg/www/js/main.js");
    assert.equal(mod.sum, 5);
    assert.equal(mod.value, 42);
    assert.equal(mod.dir, "/rpg/www/js");
    assert.equal(mod.pkg, "pkg-main");
    assert.equal(mod.dep, "node-modules-helper");
    assert.equal(mod.ex, "exports-require");
    assert.equal(mod.esm, 7);
    assert.equal(mod.named, 8);
    assert.equal(mod.drv, 2);
    assert.equal(require("./js/main.js").sum, 5);
    assert.deepEqual(warnings, []);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("node shims cover string_decoder, util, assert, os, process and helper modules", async () => {
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const fs = createFS(vfs, () => {});
    const warnings: string[] = [];
    const { process, require } = installShims(
      { game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } },
      fs,
      { quit() {}, warn: (m) => warnings.push(m) }
    );

    const { StringDecoder } = require("string_decoder");
    const dec = new StringDecoder("utf8");
    const bytes = new TextEncoder().encode("你好a");
    const decoded = dec.write(bytes.slice(0, 2)) + dec.write(bytes.slice(2)) + dec.end();
    assert.equal(decoded, "你好a");

    const util = require("util");
    assert.equal(util.format("%s=%d %j", "x", 42, { a: 1 }), 'x=42 {"a":1}');
    assert.equal(util.format("100%"), "100%");
    assert.equal(util.isDeepStrictEqual({ a: [1, { b: new Set([2]) }] }, { a: [1, { b: new Set([2]) }] }), true);
    assert.equal(util.isDeepStrictEqual(new Uint8Array([1]), new Uint8Array([2])), false);
    assert.equal(util.types.isUint8Array(new Uint8Array(1)), true);
    assert.equal(util.types.isPromise(Promise.resolve()), true);
    assert.equal(require("util/types").isMap(new Map()), true);
    assert.equal(util.stripVTControlCharacters("\u001b[31mred\u001b[0m"), "red");
    const promisified = util.promisify((a: number, b: number, cb: any) => cb(null, a + b));
    assert.equal(await promisified(2, 3), 5);

    const assertMod = require("assert");
    assertMod.strictEqual(1, 1);
    assert.equal(assertMod.deepStrictEqual(new Uint8Array([1, 2]), new Uint8Array([1, 2])), undefined);
    assert.throws(() => assertMod.strictEqual(1, 2), /Expected|===/);
    await assertMod.rejects(Promise.reject(new Error("bad")), /bad/);

    assert.equal(require("fs").constants.O_RDONLY, 0);
    assert.equal(require("constants").S_IFDIR, 0o040000);
    assert.equal(require("tty").isatty(1), false);
    const os = require("os");
    assert.ok(os.availableParallelism() >= 1);
    assert.equal(typeof os.userInfo().username, "string");
    assert.equal(typeof os.networkInterfaces(), "object");

    assert.equal(process.version, "v18.18.0");
    process.chdir("js");
    assert.equal(process.cwd(), "/rpg/js");
    process.chdir("/etc");
    assert.equal(process.cwd(), "/rpg/js");
    assert.ok(warnings.some((w) => /chdir/.test(w)));

    const lines: string[] = [];
    const rl = require("readline").createInterface({ input: process.stdin, output: { write() {} } });
    rl.on("line", (line: string) => lines.push(line));
    rl.write("hello\nworld\n");
    assert.deepEqual(lines, ["hello", "world"]);
    rl.close();

    const dc = require("diagnostics_channel");
    let seen: any = null;
    const channel = dc.channel("test-channel");
    const sub = (msg: any) => {
      seen = msg;
    };
    channel.subscribe(sub);
    assert.equal(dc.hasSubscribers("test-channel"), true);
    channel.publish({ ok: 1 });
    assert.deepEqual(seen, { ok: 1 });
    channel.unsubscribe(sub);
    assert.equal(dc.hasSubscribers("test-channel"), false);

    assert.equal(require("v8").deserialize(require("v8").serialize({ a: [1, "二"] })).a[1], "二");
    assert.equal(require("worker_threads").isMainThread, true);
    assert.equal(typeof require("timers").setTimeout, "function");
    assert.equal(await require("timers/promises").setTimeout(1, "tick"), "tick");
    const timerHandle = require("timers").setTimeout(() => {}, 1000);
    assert.equal(typeof timerHandle.unref, "function");
    require("timers").clearTimeout(timerHandle);
    const als = new (require("async_hooks").AsyncLocalStorage)();
    assert.equal(als.run("outer", () => als.getStore()), "outer");
    assert.equal(als.run("inner", () => als.getStore()), "inner");
    assert.equal(als.getStore(), undefined);
    const bound = als.run("ctx", () => als.bind(() => als.getStore()));
    assert.equal(bound(), "ctx");

    const mod = require("module");
    assert.equal(typeof mod.createRequire("x"), "function");
    assert.ok(mod.builtinModules.includes("string_decoder"));
    assert.ok(mod.builtinModules.includes("timers"));
    assert.ok(mod.builtinModules.includes("async_hooks"));
    assert.equal(typeof require("perf_hooks").performance.now(), "number");
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("nw.Shortcut registers global hotkeys against window keydown", () => {
  const prevWindow = (globalThis as any).window;
  const listeners: Function[] = [];
  (globalThis as any).window = {
    innerWidth: 640,
    innerHeight: 480,
    addEventListener(type: string, fn: Function) {
      if (type === "keydown") listeners.push(fn);
    },
  };
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const fs = createFS(vfs, () => {});
    const { nw } = installShims(
      { game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } },
      fs,
      { quit() {}, warn() {} }
    );
    let fired = 0;
    const sc = new nw.Shortcut({ key: "Ctrl+Shift+K", active: () => fired++ });
    assert.equal(nw.App.registerGlobalHotKey(sc), true);
    const ev: any = { ctrlKey: true, shiftKey: true, altKey: false, metaKey: false, key: "K", preventDefault() {} };
    for (const fn of listeners) fn(ev);
    assert.equal(fired, 1);
    nw.App.unregisterGlobalHotKey(sc);
    for (const fn of listeners) fn(ev);
    assert.equal(fired, 1);
    assert.equal(nw.App.registerGlobalHotKey({ key: "" }), false);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("nw shims provide clipboard text, process stdio and EventEmitter helpers", () => {
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const fs = createFS(vfs, () => {});
    const { nw, process, require } = installShims(
      { game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } },
      fs,
      { quit() {}, warn() {} }
    );
    const clip = nw.Clipboard.get();
    clip.setText("hello");
    assert.equal(clip.getText(), "hello");
    clip.clear();
    assert.equal(clip.getText(), "");

    const logs: string[] = [];
    const oldLog = console.log;
    console.log = ((msg: any) => logs.push(String(msg))) as any;
    try {
      process.stdout.write("line\n");
    } finally {
      console.log = oldLog;
    }
    assert.deepEqual(logs, ["line"]);

    const EE = require("events").EventEmitter;
    const ee = new EE();
    const order: string[] = [];
    ee.on("x", () => order.push("last"));
    ee.prependListener("x", () => order.push("first"));
    assert.equal(ee.listenerCount("x"), 2);
    ee.emit("x");
    assert.deepEqual(order, ["first", "last"]);

    assert.equal(nw.App.dataPath, "/rpg/www/cheat-settings");
    assert.equal(fs.statSync(nw.App.dataPath).isDirectory(), true);
    const item = new nw.MenuItem({ label: "Open", click: () => {} });
    const menu = new nw.Menu();
    menu.append(item);
    assert.equal(menu.items.length, 1);
    const tray = new nw.Tray({ title: "T", tooltip: "tip" });
    tray.setToolTip("new");
    assert.equal(tray.tooltip, "new");
    tray.removeAll();
    assert.equal(tray.menu, null);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});
