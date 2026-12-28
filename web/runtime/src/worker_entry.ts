import { Buffer } from "buffer";
import pathModule from "./path";
import { cryptoShim } from "./crypto";
import { zlibShim } from "./zlib";
import { querystringShim, urlShim } from "./url_shim";
import * as streamShim from "./stream";
import { SimpleEmitter } from "./nw_shims";
import {
  RMO_WORKER_ERROR,
  RMO_WORKER_EXIT,
  RMO_WORKER_INIT,
  RMO_WORKER_MESSAGE,
  RMO_WORKER_ONLINE,
  RMO_WORKER_POST,
  RMO_WORKER_TERMINATE,
} from "./worker_protocol";

const selfCtx: any = self as any;
const NativeMessageChannel = (selfCtx as any).MessageChannel;
const NativeMessagePort = (selfCtx as any).MessagePort;

let activeTimers = new Set<any>();
let closed = false;

const nativeSetTimeout = selfCtx.setTimeout.bind(selfCtx);
const nativeClearTimeout = selfCtx.clearTimeout.bind(selfCtx);
const nativeSetInterval = selfCtx.setInterval.bind(selfCtx);
const nativeClearInterval = selfCtx.clearInterval.bind(selfCtx);

function postExit(code: number) {
  if (closed) return;
  closed = true;
  try {
    selfCtx.postMessage({ type: RMO_WORKER_EXIT, code });
  } catch {
    /* ignore */
  }
  try {
    selfCtx.close();
  } catch {
    /* ignore */
  }
}

function maybeFinish() {
  if (closed) return;
  if (parentPort.listenerCount("message") > 0) return;
  if (activeTimers.size > 0) return;
  queueMicrotask(() => {
    if (closed) return;
    if (parentPort.listenerCount("message") > 0 || activeTimers.size > 0) return;
    postExit(0);
  });
}

const wrappedSetTimeout: any = (fn: any, ms?: number, ...args: any[]) => {
  const id = nativeSetTimeout(() => {
    activeTimers.delete(id);
    try {
      fn(...args);
    } finally {
      maybeFinish();
    }
  }, ms, ...args);
  activeTimers.add(id);
  return id;
};
const wrappedClearTimeout: any = (id: any) => {
  activeTimers.delete(id);
  return nativeClearTimeout(id);
};
const wrappedSetInterval: any = (fn: any, ms?: number, ...args: any[]) => {
  const id = nativeSetInterval(() => fn(...args), ms, ...args);
  activeTimers.add(id);
  return id;
};
const wrappedClearInterval: any = (id: any) => {
  activeTimers.delete(id);
  return nativeClearInterval(id);
};

selfCtx.setTimeout = wrappedSetTimeout;
selfCtx.clearTimeout = wrappedClearTimeout;
selfCtx.setInterval = wrappedSetInterval;
selfCtx.clearInterval = wrappedClearInterval;

class WorkerParentPort extends SimpleEmitter {
  postMessage(data: any) {
    selfCtx.postMessage({ type: RMO_WORKER_MESSAGE, data });
  }
  close() {
    maybeFinish();
  }
  ref() {
    return this;
  }
  unref() {
    return this;
  }
  start() {}
}

const parentPort = new WorkerParentPort();
let workerData: any = null;
let threadId = 1;
let currentDir = "/";

const processShim: any = {
  env: { NODE_ENV: "production" },
  version: "v18.18.0",
  versions: { node: "18.18.0" },
  platform: "browser",
  arch: "wasm32",
  argv: ["node", "worker.js"],
  execArgv: [],
  pid: 1,
  ppid: 0,
  stdout: { write: () => true },
  stderr: { write: () => true },
  nextTick: (fn: any, ...args: any[]) => {
    queueMicrotask(() => fn(...args));
  },
  cwd: () => currentDir,
  exit(code = 0) {
    postExit(code);
  },
  hrtime: Object.assign(() => [0, 0], { bigint: () => 0n }),
  memoryUsage: () => ({ rss: 0, heapTotal: 0, heapUsed: 0, external: 0, arrayBuffers: 0 }),
  emitWarning() {},
};

const workerThreadsModule = {
  isMainThread: false,
  threadId: 1,
  workerData: null as any,
  parentPort,
  resourceLimits: {},
  MessageChannel: NativeMessageChannel,
  MessagePort: NativeMessagePort,
  receiveMessageOnPort: () => undefined,
};

function withTimersModule() {
  const promises = {
    setTimeout(ms: number, value?: any, options?: any) {
      return new Promise((resolve, reject) => {
        const signal: AbortSignal | undefined = options && options.signal;
        if (signal && signal.aborted) {
          const err: any = new Error("The operation was aborted");
          err.name = "AbortError";
          reject(err);
          return;
        }
        let id: any;
        const onAbort = () => {
          wrappedClearTimeout(id);
          const err: any = new Error("The operation was aborted");
          err.name = "AbortError";
          reject(err);
        };
        if (signal) signal.addEventListener("abort", onAbort, { once: true });
        id = wrappedSetTimeout(() => {
          if (signal) signal.removeEventListener("abort", onAbort);
          resolve(value);
        }, ms);
      });
    },
    setImmediate(value?: any) {
      return promises.setTimeout(0, value);
    },
  };
  return {
    setTimeout: wrappedSetTimeout,
    clearTimeout: wrappedClearTimeout,
    setInterval: wrappedSetInterval,
    clearInterval: wrappedClearInterval,
    setImmediate: (fn: any, ...args: any[]) => wrappedSetTimeout(fn, 0, ...args),
    clearImmediate: wrappedClearTimeout,
    promises,
  };
}

const timersModule = withTimersModule();

const osModule = {
  EOL: "\n",
  platform: () => "browser",
  type: () => "Browser",
  arch: () => "wasm32",
  release: () => "0.0.0",
  version: () => "",
  hostname: () => "localhost",
  homedir: () => "/home",
  tmpdir: () => "/tmp",
  cpus: () => [{ model: "browser", speed: 0, times: { user: 0, nice: 0, sys: 0, idle: 0, irq: 0 } }],
  totalmem: () => 0,
  freemem: () => 0,
  availableParallelism: () => 1,
  loadavg: () => [0, 0, 0],
  uptime: () => 0,
  userInfo: () => ({ username: "player", homedir: "/home", shell: null, uid: 0, gid: 0 }),
  networkInterfaces: () => ({}),
  constants: {},
  endianness: () => "LE",
};

function makePathAliases() {
  const p: any = pathModule;
  return {
    ...p,
    posix: p.posix || p,
    win32: p.win32 || p,
  };
}

function createBuiltins() {
  const pathAlias = makePathAliases();
  const streamWeb = {
    ReadableStream: (globalThis as any).ReadableStream,
    WritableStream: (globalThis as any).WritableStream,
    TransformStream: (globalThis as any).TransformStream,
    ByteLengthQueuingStrategy: (globalThis as any).ByteLengthQueuingStrategy,
    CountQueuingStrategy: (globalThis as any).CountQueuingStrategy,
    TextEncoderStream: (globalThis as any).TextEncoderStream,
    TextDecoderStream: (globalThis as any).TextDecoderStream,
    CompressionStream: (globalThis as any).CompressionStream,
    DecompressionStream: (globalThis as any).DecompressionStream,
  };
  const streamConsumers = {
    async buffer(stream: any) {
      const chunks: any[] = [];
      for await (const chunk of stream) chunks.push(typeof chunk === "string" ? Buffer.from(chunk) : Buffer.from(chunk));
      return Buffer.concat(chunks);
    },
    async text(stream: any) {
      return (await streamConsumers.buffer(stream)).toString("utf8");
    },
    async json(stream: any) {
      return JSON.parse(await streamConsumers.text(stream));
    },
    async arrayBuffer(stream: any) {
      const buf = await streamConsumers.buffer(stream);
      return buf.buffer.slice(buf.byteOffset, buf.byteOffset + buf.byteLength);
    },
    async bytes(stream: any) {
      const buf = await streamConsumers.buffer(stream);
      return new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength).slice();
    },
  };
  const builtins: Record<string, any> = {
    buffer: {
      Buffer,
      SlowBuffer: Buffer,
      INSPECT_MAX_BYTES: 50,
      kMaxLength: 0x7fffffff,
      Blob: (globalThis as any).Blob,
      File: (globalThis as any).File,
      atob: (globalThis as any).atob,
      btoa: (globalThis as any).btoa,
    },
    path: pathAlias,
    "path/posix": pathAlias,
    "path/win32": pathAlias,
    events: {
      EventEmitter: SimpleEmitter,
      once(emitter: any, name: string) {
        return new Promise((resolve) => emitter.once(name, (...args: any[]) => resolve(args)));
      },
    },
    crypto: cryptoShim,
    zlib: zlibShim,
    stream: streamShim,
    "stream/promises": (streamShim as any).promises,
    "stream/web": streamWeb,
    "stream/consumers": streamConsumers,
    url: urlShim,
    querystring: querystringShim,
    worker_threads: workerThreadsModule,
    timers: timersModule,
    "timers/promises": timersModule.promises,
    perf_hooks: {
      performance: (globalThis as any).performance,
      PerformanceObserver:
        (globalThis as any).PerformanceObserver ||
        class {
          observe() {}
          disconnect() {}
        },
    },
    os: osModule,
  };
  return builtins;
}

function normalizePath(p: string): string {
  const parts = String(p).replace(/\\/g, "/").split("/");
  const out: string[] = [];
  for (const seg of parts) {
    if (!seg || seg === ".") continue;
    if (seg === "..") {
      out.pop();
      continue;
    }
    out.push(seg);
  }
  return "/" + out.join("/");
}

function dirnameOf(p: string): string {
  const norm = normalizePath(p);
  const idx = norm.lastIndexOf("/");
  return idx <= 0 ? "/" : norm.slice(0, idx);
}

function joinPath(a: string, b: string): string {
  if (b.startsWith("/")) return normalizePath(b);
  return normalizePath(a + "/" + b);
}

function startWorker(msg: any) {
  workerData = msg.workerData !== undefined ? msg.workerData : null;
  threadId = Number(msg.threadId) || 1;
  workerThreadsModule.workerData = workerData;
  workerThreadsModule.threadId = threadId;
  const files: Record<string, string> = msg.files || {};
  const entry = normalizePath(String(msg.entry || "/worker.js"));
  const builtins = createBuiltins();
  const cache: Record<string, any> = {};
  const decoder = new TextDecoder("utf-8");

  const readFileSyncText = (filename: string): string => {
    const key = normalizePath(filename);
    if (Object.prototype.hasOwnProperty.call(files, key)) return files[key];
    throw new Error(`Cannot find module '${key}'`);
  };

  const resolveLocal = (request: string, fromDir: string): string | null => {
    const base = request.startsWith("/") ? normalizePath(request) : joinPath(fromDir, request);
    const candidates = [
      base,
      base + ".js",
      base + ".cjs",
      base + ".json",
      base + "/index.js",
      base + "/index.json",
    ];
    // package.json main support inside bundled files.
    if (Object.prototype.hasOwnProperty.call(files, base + "/package.json")) {
      try {
        const pkg = JSON.parse(files[base + "/package.json"]);
        if (pkg && typeof pkg.main === "string" && pkg.main) {
          const main = normalizePath(base + "/" + pkg.main);
          candidates.unshift(main, main + ".js", main + ".json", main + "/index.js");
        }
      } catch {
        /* ignore invalid package.json */
      }
    }
    for (const cand of candidates) {
      if (Object.prototype.hasOwnProperty.call(files, cand)) return cand;
    }
    return null;
  };

  const requireFrom = (request: string, fromDir: string): any => {
    const spec = String(request || "");
    const key = spec.replace(/^node:/, "");
    if (Object.prototype.hasOwnProperty.call(builtins, key)) return builtins[key];
    if (spec.startsWith(".") || spec.startsWith("/")) {
      const resolved = resolveLocal(spec, fromDir);
      if (!resolved) throw new Error(`Cannot find module '${spec}'`);
      return loadModule(resolved);
    }
    throw new Error(`Module '${spec}' is not available in the parallel worker runtime`);
  };

  const loadModule = (filename: string): any => {
    const key = normalizePath(filename);
    if (Object.prototype.hasOwnProperty.call(cache, key)) return cache[key].exports;
    const mod: any = { id: key, filename: key, exports: {}, loaded: false };
    cache[key] = mod;
    const code = readFileSyncText(key);
    if (key.endsWith(".json")) {
      try {
        mod.exports = JSON.parse(code);
      } catch (e) {
        delete cache[key];
        throw e;
      }
      mod.loaded = true;
      return mod.exports;
    }
    const dir = dirnameOf(key);
    const localRequire: any = (name: string) => requireFrom(name, dir);
    localRequire.resolve = (name: string) => {
      const spec = String(name || "");
      if (spec.startsWith(".") || spec.startsWith("/")) {
        const resolved = resolveLocal(spec, dir);
        if (resolved) return resolved;
      }
      return spec;
    };
    localRequire.cache = cache;
    currentDir = dir;
    const fn = new Function(
      "exports",
      "require",
      "module",
      "__filename",
      "__dirname",
      "process",
      "Buffer",
      "global",
      "setTimeout",
      "clearTimeout",
      "setInterval",
      "clearInterval",
      "setImmediate",
      "clearImmediate",
      code + "\n//# sourceURL=" + key
    );
    try {
      fn.call(
        mod.exports,
        mod.exports,
        localRequire,
        mod,
        key,
        dir,
        processShim,
        Buffer,
        selfCtx,
        wrappedSetTimeout,
        wrappedClearTimeout,
        wrappedSetInterval,
        wrappedClearInterval,
        timersModule.setImmediate,
        timersModule.clearImmediate
      );
    } catch (e) {
      delete cache[key];
      throw e;
    }
    mod.loaded = true;
    return mod.exports;
  };

  void decoder;
  try {
    loadModule(entry);
    selfCtx.postMessage({ type: RMO_WORKER_ONLINE });
    queueMicrotask(() => maybeFinish());
  } catch (e: any) {
    selfCtx.postMessage({
      type: RMO_WORKER_ERROR,
      error: {
        name: e && e.name ? String(e.name) : "Error",
        message: e && e.message ? String(e.message) : String(e),
        stack: e && e.stack ? String(e.stack) : "",
      },
    });
    postExit(1);
  }
}

selfCtx.onmessage = (ev: any) => {
  const msg = ev && ev.data;
  if (!msg || typeof msg !== "object") return;
  switch (msg.type) {
    case RMO_WORKER_INIT:
      startWorker(msg);
      break;
    case RMO_WORKER_POST:
      parentPort.emit("message", msg.data);
      break;
    case RMO_WORKER_TERMINATE:
      postExit(0);
      break;
  }
};
