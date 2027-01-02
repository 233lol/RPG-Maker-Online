import test from "node:test";
import assert from "node:assert/strict";
import { installShims } from "../src/nw.ts";
import { createFS } from "../src/fs.ts";
import { VirtualFS } from "../src/vfs.ts";
import { RMO_WORKER_INIT, RMO_WORKER_SAVE, RMO_WORKER_WARN } from "../src/worker_protocol.ts";

test("nw require loads local CommonJS modules from game assets", () => {
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const files: Record<string, Uint8Array> = {
      "js/util.js": new TextEncoder().encode("exports.add = (a, b) => a + b;\nexports.dir = __dirname;\n"),
      "js/main.js": new TextEncoder().encode(
        "const util = require('./util');\nconst data = require('../config.json');\nconst pkg = require('./pkg');\nconst dep = require('helper');\nconst ex = require('expkg');\nconst esmMod = require('./esm.mjs');\nconst drv = require('C:/Games/Fixture/www/js/util.js');\nmodule.exports = { sum: util.add(2, 3), value: data.value, dir: util.dir, pkg: pkg.name, dep: dep.name, ex: ex.name, esm: esmMod.default.value, named: esmMod.double(4), drv: drv.add(1, 1) };\n"
      ),
      "js/pkg/package.json": new TextEncoder().encode(JSON.stringify({ main: "lib/entry.js" })),
      "js/pkg/lib/entry.js": new TextEncoder().encode("module.exports = { name: 'pkg-main' };\n"),
      "js/esm.mjs": new TextEncoder().encode("export default ({ value: 7 });\nexport const double = (n) => n * 2;\n"),
      "node_modules/helper/package.json": new TextEncoder().encode(JSON.stringify({ main: "index.js" })),
      "node_modules/helper/index.js": new TextEncoder().encode("module.exports = { name: 'node-modules-helper' };\n"),
      "node_modules/expkg/package.json": new TextEncoder().encode(
        JSON.stringify({ exports: { ".": { require: "./cjs.js", import: "./esm.js" } } })
      ),
      "node_modules/expkg/cjs.js": new TextEncoder().encode("module.exports = { name: 'exports-require' };\n"),
      "config.json": new TextEncoder().encode(JSON.stringify({ value: 42 })),
    };
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], (rel) => files[rel] ?? null);
    const fs = createFS(vfs, () => {});
    const warnings: string[] = [];
    const { require } = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, {
      quit() {},
      warn: (m) => warnings.push(m),
    });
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
    fs.mkdirSync("/rpg/js", { recursive: true });
    const warnings: string[] = [];
    const { process, require } = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, {
      quit() {},
      warn: (m) => warnings.push(m),
    });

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
    assert.equal(require("path").resolve("data/Map001.json"), "/rpg/js/data/Map001.json");
    require("fs").writeFileSync("relative.txt", "ok");
    assert.equal(vfs.readFileBytes("/rpg/js/relative.txt")![0], 111);
    assert.throws(() => process.chdir("/rpg/missing"), /ENOENT/);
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

    const v8 = require("v8");
    assert.equal(v8.deserialize(v8.serialize({ a: [1, "二"] })).a[1], "二");
    const sparse: any[] = [1];
    sparse.length = 3;
    sparse[2] = 3;
    const complex: any = {
      date: new Date(1700000000000),
      re: /a+b/gi,
      map: new Map<any, any>([
        ["k", 1],
        [{ nested: true }, new Set([1, "2"])],
      ]),
      buf: Buffer.from([1, 2, 255]),
      u16: new Uint16Array([7, 8, 9]),
      view: new DataView(new Uint8Array([4, 5, 6]).buffer),
      big: 12345678901234567890n,
      undef: undefined,
      num: [NaN, Infinity, -Infinity, -0],
      sparse,
    };
    complex.self = complex;
    complex.map.set("shared", complex.buf);
    const restored = v8.deserialize(v8.serialize(complex));
    assert.equal(restored.date.getTime(), 1700000000000);
    assert.equal(restored.re.source, "a+b");
    assert.equal(restored.re.flags, "gi");
    assert.equal(restored.map.get("k"), 1);
    assert.equal(restored.map.get("shared"), restored.buf);
    assert.ok(Buffer.isBuffer(restored.buf));
    assert.deepEqual(Array.from(restored.buf as any), [1, 2, 255]);
    assert.equal(restored.u16 instanceof Uint16Array, true);
    assert.deepEqual(Array.from(restored.u16 as any), [7, 8, 9]);
    assert.equal(restored.view instanceof DataView, true);
    assert.deepEqual(Array.from(new Uint8Array(restored.view.buffer)), [4, 5, 6]);
    assert.equal(restored.big, 12345678901234567890n);
    assert.equal("undef" in restored, true);
    assert.equal(restored.undef, undefined);
    assert.equal(Number.isNaN(restored.num[0]), true);
    assert.equal(restored.num[1], Infinity);
    assert.equal(restored.num[2], -Infinity);
    assert.equal(Object.is(restored.num[3], -0), true);
    assert.equal(0 in restored.sparse, true);
    assert.equal(1 in restored.sparse, false);
    assert.equal(restored.sparse.length, 3);
    assert.equal(restored.self, restored);
    assert.throws(() => v8.serialize(() => {}), /Failed to serialize/);
    assert.equal(require("worker_threads").isMainThread, true);
    assert.equal(typeof require("timers").setTimeout, "function");
    assert.equal(await require("timers/promises").setTimeout(1, "tick"), "tick");
    const timerHandle = require("timers").setTimeout(() => {}, 1000);
    assert.equal(typeof timerHandle.unref, "function");
    require("timers").clearTimeout(timerHandle);
    const als = new (require("async_hooks").AsyncLocalStorage)();
    assert.equal(
      als.run("outer", () => als.getStore()),
      "outer"
    );
    assert.equal(
      als.run("inner", () => als.getStore()),
      "inner"
    );
    assert.equal(als.getStore(), undefined);
    const bound = als.run("ctx", () => als.bind(() => als.getStore()));
    assert.equal(bound(), "ctx");

    const mod = require("module");
    assert.equal(typeof mod.createRequire("x"), "function");
    assert.ok(mod.builtinModules.includes("string_decoder"));
    assert.ok(mod.builtinModules.includes("timers"));
    assert.ok(mod.builtinModules.includes("async_hooks"));
    assert.ok(mod.builtinModules.includes("stream/web"));
    assert.equal(mod.isBuiltin("node:fs"), true);
    assert.equal(mod.isBuiltin("node:http2"), true);
    assert.equal(mod.isBuiltin("node:wasi"), true);
    assert.equal(mod.isBuiltin("not-a-real-module"), false);
    assert.deepEqual(require.resolve.paths("x"), []);
    assert.equal(typeof require("perf_hooks").performance.now(), "number");

    assert.equal(require("buffer").Blob, (globalThis as any).Blob);
    assert.equal(typeof require("stream/web").ReadableStream, "function");
    const { Readable } = require("stream");
    const collected = await require("stream/consumers").text(Readable.from([Buffer.from("hi "), Buffer.from("there")]));
    assert.equal(collected, "hi there");
    assert.deepEqual(await require("stream/consumers").json(Readable.from([Buffer.from('{"a":7}')])), { a: 7 });
    assert.equal(require("crypto").hash("sha256", "abc", "hex"), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
    assert.ok(require("crypto").hash("sha1", Buffer.from("abc")) instanceof Uint8Array);
    const vm = require("vm");
    const sandbox: any = { x: 2 };
    assert.equal(vm.isContext(sandbox), false);
    vm.createContext(sandbox);
    assert.equal(vm.isContext(sandbox), true);
    assert.equal(vm.runInContext("x + 3", sandbox), 5);
    assert.equal(vm.runInContext("x = 7; x * 2", sandbox), 14);
    assert.equal(sandbox.x, 7);
    assert.equal(vm.runInNewContext("a + b", { a: 2, b: 4 }), 6);
    assert.equal(new vm.Script("x + 1").runInContext(sandbox), 8);
    assert.equal(vm.compileFunction("return x * 3", ["x"])(4), 12);
    const cluster = require("cluster");
    assert.equal(cluster.isPrimary, true);
    assert.throws(() => cluster.fork(), /not supported/);
    assert.equal((await require("dns/promises").lookup("127.0.0.1")).address, "127.0.0.1");
    assert.equal(typeof require("util").inspect.custom, "symbol");
    assert.equal(typeof require("util").formatWithOptions, "function");
    assert.equal(require("util").isNullOrUndefined(null), true);
    assert.equal(process.env.NODE_ENV, "production");
    assert.equal(typeof process.getuid(), "number");
    const rb = Buffer.alloc(4);
    const filled = await new Promise((resolve) => require("crypto").randomFill(rb, (err: any, out: any) => resolve(err ? null : out)));
    assert.equal(filled, rb);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("nw require supports ESM re-exports, dynamic import and import.meta", async () => {
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const files: Record<string, Uint8Array> = {
      "js/base.mjs": new TextEncoder().encode("export const answer = 42;\nexport default { kind: 'base' };\n"),
      "js/reexports.mjs": new TextEncoder().encode(
        "export { answer as value, default as def } from './base.mjs';\nexport * as ns from './base.mjs';\n"
      ),
      "js/meta.mjs": new TextEncoder().encode(
        "export const info = { url: import.meta.url, dirname: import.meta.dirname, filename: import.meta.filename, resolved: import.meta.resolve('./base.mjs') };\nexport async function load() { const mod = await import('./base.mjs'); return mod.answer + (mod.default ? 1 : 0); }\n"
      ),
      "js/strings.mjs": new TextEncoder().encode(
        "export const literal = \"import.meta.url import('./base.mjs')\";\nexport const comment = 1; // import.meta.url\nexport async function getValue() { const dynamic = await import('./base.mjs'); return dynamic.answer; }\n"
      ),
    };
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], (rel) => files[rel] ?? null);
    const fs = createFS(vfs, () => {});
    const warnings: string[] = [];
    const { require } = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, {
      quit() {},
      warn: (m) => warnings.push(m),
    });
    const reexports = require("/rpg/www/js/reexports.mjs");
    assert.equal(reexports.value, 42);
    assert.deepEqual(reexports.def, { kind: "base" });
    assert.equal(reexports.ns.answer, 42);
    const meta = require("/rpg/www/js/meta.mjs");
    assert.equal(meta.info.url, "file:///rpg/www/js/meta.mjs");
    assert.equal(meta.info.dirname, "/rpg/www/js");
    assert.equal(meta.info.filename, "/rpg/www/js/meta.mjs");
    assert.equal(meta.info.resolved, "file:///rpg/www/js/base.mjs");
    assert.equal(await meta.load(), 43);
    const strings = require("/rpg/www/js/strings.mjs");
    assert.equal(strings.literal, "import.meta.url import('./base.mjs')");
    assert.equal(await strings.getValue(), 42);
    assert.deepEqual(warnings, []);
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
    const { nw } = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, { quit() {}, warn() {} });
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
    const { nw, process, require } = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, {
      quit() {},
      warn() {},
    });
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
    let appEvent = 0;
    nw.App.on("open", () => appEvent++);
    nw.App.emit("open", "file.txt");
    assert.equal(appEvent, 1);
    assert.equal(nw.Window.getAll().length, 1);
    assert.equal(nw.Screen.screens.length, 1);
    assert.equal(typeof nw.Screen.screens[0].bounds.width, "number");
    nw.Screen.Init();
    assert.equal(
      nw.Screen.on("displayAdded", () => {}),
      nw.Screen
    );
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

test("http2 client shim bridges requests through fetch and inspector shim is a no-op", async () => {
  const prevWindow = (globalThis as any).window;
  const prevFetch = (globalThis as any).fetch;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const fs = createFS(vfs, () => {});
    const { require } = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, {
      quit() {},
      warn: () => {},
    });
    const calls: any[] = [];
    (globalThis as any).fetch = async (url: any, init: any) => {
      calls.push({ url: String(url), init });
      const body = new TextEncoder().encode("pong");
      return {
        status: 200,
        headers: new Map([["content-type", "text/plain"]]),
        arrayBuffer: async () => body.buffer,
      } as any;
    };
    const inspector = require("inspector");
    assert.equal(inspector.url(), undefined);
    const session = new inspector.Session();
    let connected = 0;
    session.on("connect", () => connected++);
    session.connect();
    const posted: any = await new Promise((resolve) =>
      session.post("Runtime.evaluate", { expression: "1" }, (err: any, res: any) => resolve([err, res]))
    );
    assert.equal(posted[0], null);
    assert.deepEqual(posted[1], {});

    const http2 = require("http2");
    const client = http2.connect("https://example.test");
    assert.equal(client.authority, "https://example.test");
    const req = client.request({ ":method": "POST", ":path": "/echo", "x-test": "1" });
    req.setEncoding("utf8");
    let responseHeaders: any = null;
    const chunks: string[] = [];
    req.on("response", (h: any) => {
      responseHeaders = h;
    });
    req.on("data", (chunk: string) => chunks.push(chunk));
    const ended = new Promise((resolve) => req.on("end", resolve));
    req.end("hello");
    await ended;
    assert.equal(calls[0].url, "https://example.test/echo");
    assert.equal(calls[0].init.method, "POST");
    assert.equal(calls[0].init.headers["x-test"], "1");
    assert.equal(responseHeaders[":status"], 200);
    assert.equal(chunks.join(""), "pong");
    await new Promise((resolve) => setTimeout(resolve, 0));
    assert.equal(connected, 1);
    client.close();

    const vm = require("vm");
    const ctx = vm.createContext({ base: 10 });
    const fn = vm.compileFunction("return base + x;", ["x"], { parsingContext: ctx, filename: "ctx.js" });
    assert.equal(fn(5), 15);
  } finally {
    (globalThis as any).fetch = prevFetch;
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("worker_threads.Worker runs worker modules with workerData and messages", async () => {
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const files: Record<string, Uint8Array> = {
      "js/worker.js": new TextEncoder().encode(`
        const { Worker, isMainThread, parentPort, workerData, threadId } = require("worker_threads");
        if (isMainThread) {
          module.exports = { worker: new Worker(__filename, { workerData: { n: 21 } }) };
        } else {
          parentPort.on("message", (msg) => parentPort.postMessage({ echoed: msg, data: workerData }));
          parentPort.postMessage({ doubled: workerData.n * 2, threadId, isMain: isMainThread });
        }
      `),
    };
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], (rel) => files[rel] ?? null);
    const fs = createFS(vfs, () => {});
    const { require } = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, {
      quit() {},
      warn: () => {},
    });
    const mod = require("/rpg/www/js/worker.js");
    const messages: any[] = [];
    const exits: any[] = [];
    mod.worker.on("message", (m: any) => messages.push(m));
    mod.worker.on("exit", (code: number) => exits.push(code));
    mod.worker.postMessage("ping");
    const wts = require("worker_threads");
    const evalWorker = new wts.Worker(
      `const { parentPort, workerData, isMainThread } = require("worker_threads"); parentPort.postMessage({ x: workerData.x, main: isMainThread });`,
      { eval: true, workerData: { x: 7 } }
    );
    const evalMessages: any[] = [];
    const evalExits: number[] = [];
    evalWorker.on("message", (m: any) => evalMessages.push(m));
    evalWorker.on("exit", (code: number) => evalExits.push(code));
    await new Promise((resolve) => setTimeout(resolve, 20));
    assert.deepEqual(messages[0], { doubled: 42, threadId: 1, isMain: false });
    assert.deepEqual(messages[1], { echoed: "ping", data: { n: 21 } });
    assert.deepEqual(exits, [0]);
    assert.deepEqual(evalMessages, [{ x: 7, main: false }]);
    assert.deepEqual(evalExits, [0]);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("nw process env, os.cpus and hrtime expose virtualized values", () => {
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const fs = createFS(vfs, () => {});
    const { process, require } = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, {
      quit() {},
      warn() {},
    });
    assert.match(String(process.env.APPDATA), /\/rpg\/www\/cheat-settings\//);
    assert.match(String(process.env.LOCALAPPDATA), /\/rpg\/www\/cheat-settings\//);
    // Legacy bundled cheat UIs compare process.versions["node-webkit"] directly.
    assert.equal(process.versions["node-webkit"], process.versions.nw);
    assert.ok(process.versions["node-webkit"].localeCompare("0.44.0", undefined, { numeric: true }) >= 0);
    const os = require("os");
    assert.ok(os.cpus().length >= 1);
    const t0 = process.hrtime();
    const delta = process.hrtime(t0);
    assert.equal(delta[0] >= 0, true);
    assert.equal(delta[1] >= 0, true);
    const b0 = process.hrtime.bigint();
    assert.ok(process.hrtime.bigint(b0) >= 0n);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("worker_threads starts a parallel worker for fs scripts and forwards save mutations and warnings", () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  const prevWorker = (globalThis as any).Worker;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  (globalThis as any).document = {};
  class FakeWorker {
    static created: FakeWorker[] = [];
    onmessage: any = null;
    onerror: any = null;
    posted: any[] = [];
    terminated = false;
    constructor(public url: string) {
      FakeWorker.created.push(this);
    }
    postMessage(msg: any) {
      this.posted.push(msg);
    }
    terminate() {
      this.terminated = true;
    }
  }
  (globalThis as any).Worker = FakeWorker;
  try {
    const files: Record<string, Uint8Array> = {
      "js/fs-worker.js": new TextEncoder().encode(
        `const fs = require("fs"); const { parentPort, workerData } = require("worker_threads"); parentPort.postMessage(fs.readFileSync("/rpg/www/data/hello.txt", "utf8"));`
      ),
      "data/hello.txt": new TextEncoder().encode("hi"),
    };
    const vfs = new VirtualFS("/rpg", "/rpg/www", [{ name: "old.rpgsave", version: 5, data: "" }], (rel) => files[rel] ?? null);
    const fs = createFS(vfs, () => {});
    const warnings: string[] = [];
    const { require } = installShims(
      {
        game: { name: "G" },
        virtual: { root: "/rpg", webroot: "/rpg/www" },
        base: "/play/k",
        apiBase: "/play/k/_rmo/api",
        files: [{ name: "old.rpgsave", version: 5 }],
      },
      fs,
      { quit() {}, warn: (m) => warnings.push(m) }
    );
    const { Worker } = require("worker_threads");
    const worker = new Worker("/rpg/www/js/fs-worker.js", { workerData: { n: 1 } });
    assert.equal(FakeWorker.created.length, 1);
    const fake = FakeWorker.created[0];
    assert.equal(fake.url.includes("/_rmo/worker.js?v="), true);
    const init = fake.posted[0];
    assert.equal(init.type, RMO_WORKER_INIT);
    assert.ok(init.files["/rpg/www/js/fs-worker.js"].includes("readFileSync"));
    assert.deepEqual(init.virtual, {
      root: "/rpg",
      webroot: "/rpg/www",
      base: "/play/k",
      apiBase: "/play/k/_rmo/api",
      saves: [{ name: "old.rpgsave", version: 5 }],
    });

    const messages: any[] = [];
    worker.on("message", (m: any) => messages.push(m));
    fake.onmessage({ data: { type: "rmo-worker-message", data: { ok: true } } });
    fake.onmessage({ data: { type: RMO_WORKER_WARN, message: "worker warning" } });
    fake.onmessage({ data: { type: RMO_WORKER_SAVE, name: "slot1.rpgsave", bytes: new Uint8Array([1, 2, 3]) } });
    assert.deepEqual(messages, [{ ok: true }]);
    assert.deepEqual(Array.from(fs.readFileSync("/rpg/www/save/slot1.rpgsave") as Uint8Array), [1, 2, 3]);
    assert.ok(warnings.some((m) => m.includes("worker warning")));

    fake.onmessage({ data: { type: RMO_WORKER_SAVE, name: "slot1.rpgsave", bytes: null } });
    assert.equal(fs.existsSync("/rpg/www/save/slot1.rpgsave"), false);
    fake.onmessage({ data: { type: "rmo-worker-exit", code: 0 } });
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
    if (prevWorker === undefined) delete (globalThis as any).Worker;
    else (globalThis as any).Worker = prevWorker;
  }
});

test("worker_threads records a compatibility warning when falling back to the main thread", async () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  const prevWorker = (globalThis as any).Worker;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  (globalThis as any).document = {};
  class FakeWorker {
    static created: FakeWorker[] = [];
    onmessage: any = null;
    onerror: any = null;
    constructor(public url: string) {
      FakeWorker.created.push(this);
    }
    postMessage() {}
    terminate() {}
  }
  (globalThis as any).Worker = FakeWorker;
  try {
    const files: Record<string, Uint8Array> = {
      "js/child-worker.js": new TextEncoder().encode(`const cp = require("child_process");`),
    };
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], (rel) => files[rel] ?? null);
    const fs = createFS(vfs, () => {});
    const warnings: string[] = [];
    const { require } = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, {
      quit() {},
      warn: (m) => warnings.push(m),
    });
    const { Worker } = require("worker_threads");
    const worker = new Worker("/rpg/www/js/child-worker.js");
    await new Promise((resolve) => setTimeout(resolve, 10));
    assert.equal(FakeWorker.created.length, 0);
    assert.ok(warnings.some((m) => m.includes("worker_threads 回退到主线程协作执行") && m.includes("child_process")));
    void worker;
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
    if (prevWorker === undefined) delete (globalThis as any).Worker;
    else (globalThis as any).Worker = prevWorker;
  }
});
