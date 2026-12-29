import { Buffer } from "buffer";

// Pure helpers used by the NW.js compatibility shims (EventEmitter subset,
// assert/util/readline/string_decoder/diagnostics_channel implementations).
export class SimpleEmitter {
  private _listeners = new Map<string, Function[]>();
  on(event: string, fn: Function) {
    const arr = this._listeners.get(event) || [];
    arr.push(fn);
    this._listeners.set(event, arr);
    return this;
  }
  once(event: string, fn: Function) {
    const wrap = (...args: any[]) => {
      this.removeListener(event, wrap);
      fn(...args);
    };
    return this.on(event, wrap);
  }
  addListener(event: string, fn: Function) {
    return this.on(event, fn);
  }
  prependListener(event: string, fn: Function) {
    const arr = this._listeners.get(event) || [];
    arr.unshift(fn);
    this._listeners.set(event, arr);
    return this;
  }
  prependOnceListener(event: string, fn: Function) {
    const wrap = (...args: any[]) => {
      this.removeListener(event, wrap);
      fn(...args);
    };
    return this.prependListener(event, wrap);
  }
  removeListener(event: string, fn: Function) {
    const arr = this._listeners.get(event) || [];
    this._listeners.set(
      event,
      arr.filter((f) => f !== fn)
    );
    return this;
  }
  off(event: string, fn: Function) {
    return this.removeListener(event, fn);
  }
  listenerCount(event: string) {
    return (this._listeners.get(event) || []).length;
  }
  listeners(event: string) {
    return (this._listeners.get(event) || []).slice();
  }
  rawListeners(event: string) {
    return this.listeners(event);
  }
  eventNames() {
    return Array.from(this._listeners.keys());
  }
  setMaxListeners() {
    return this;
  }
  getMaxListeners() {
    return 0;
  }
  emit(event: string, ...args: any[]) {
    for (const fn of [...(this._listeners.get(event) || [])]) {
      try {
        fn(...args);
      } catch (e) {
        console.error(e);
      }
    }
    return true;
  }
  removeAllListeners(event?: string) {
    if (event) this._listeners.delete(event);
    else this._listeners.clear();
    return this;
  }
}

const hasOwn = (obj: any, key: string) => Object.prototype.hasOwnProperty.call(obj, key);

export function deepEqualValues(a: any, b: any, seen: WeakMap<object, object> = new WeakMap()): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== "object" || typeof b !== "object" || a === null || b === null) return false;
  if (seen.get(a) === b) return true;
  seen.set(a, b);
  if (a instanceof Date || b instanceof Date) {
    return a instanceof Date && b instanceof Date && a.getTime() === b.getTime();
  }
  if (a instanceof RegExp || b instanceof RegExp) {
    return a instanceof RegExp && b instanceof RegExp && String(a) === String(b);
  }
  if (ArrayBuffer.isView(a) || ArrayBuffer.isView(b)) {
    if (!ArrayBuffer.isView(a) || !ArrayBuffer.isView(b)) return false;
    const av = new Uint8Array(a.buffer, a.byteOffset, a.byteLength);
    const bv = new Uint8Array(b.buffer, b.byteOffset, b.byteLength);
    if (av.length !== bv.length) return false;
    for (let i = 0; i < av.length; i++) if (av[i] !== bv[i]) return false;
    return true;
  }
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) if (!deepEqualValues(a[i], b[i], seen)) return false;
    return true;
  }
  if (a instanceof Map || b instanceof Map) {
    if (!(a instanceof Map) || !(b instanceof Map) || a.size !== b.size) return false;
    const bKeys = Array.from(b.keys());
    for (const [k, v] of a) {
      let matchedKey: any = k;
      if (!b.has(matchedKey)) {
        matchedKey = bKeys.find((bk) => deepEqualValues(k, bk, seen));
        if (matchedKey === undefined && !b.has(undefined as any)) return false;
      }
      if (!deepEqualValues(v, b.get(matchedKey), seen)) return false;
    }
    return true;
  }
  if (a instanceof Set || b instanceof Set) {
    if (!(a instanceof Set) || !(b instanceof Set) || a.size !== b.size) return false;
    for (const v of a) {
      if (b.has(v)) continue;
      if (!Array.from(b).some((bv) => deepEqualValues(v, bv, seen))) return false;
    }
    return true;
  }
  if (a instanceof Error || b instanceof Error) {
    return a instanceof Error && b instanceof Error && a.name === b.name && a.message === b.message;
  }
  const ka = Object.keys(a);
  const kb = Object.keys(b);
  if (ka.length !== kb.length) return false;
  for (const k of ka) {
    if (!hasOwn(b, k)) return false;
    if (!deepEqualValues(a[k], b[k], seen)) return false;
  }
  return true;
}

export function inspectValue(v: any, depth = 0, seen: WeakSet<object> = new WeakSet()): string {
  if (v === null) return "null";
  const t = typeof v;
  if (t === "string") return depth === 0 ? v : JSON.stringify(v);
  if (t === "number" || t === "boolean" || t === "undefined" || t === "bigint") return String(v);
  if (t === "symbol") return String(v);
  if (t === "function") return `[Function${v.name ? ": " + v.name : ""}]`;
  if (v instanceof Date) return v.toISOString();
  if (v instanceof RegExp) return String(v);
  if (v instanceof Error) return v.stack || `${v.name}: ${v.message}`;
  if (v instanceof Buffer || v instanceof Uint8Array) {
    return `<Buffer ${Buffer.from(v as any)
      .toString("hex")
      .slice(0, 64)}>`;
  }
  if (seen.has(v)) return "[Circular]";
  seen.add(v);
  if (depth > 4) return Array.isArray(v) ? "[Array]" : "[Object]";
  if (Array.isArray(v)) return "[" + v.map((x) => inspectValue(x, depth + 1, seen)).join(", ") + "]";
  if (v instanceof Map) {
    return `Map(${v.size}) { ${Array.from(v.entries())
      .map(([k, val]) => `${inspectValue(k, depth + 1, seen)} => ${inspectValue(val, depth + 1, seen)}`)
      .join(", ")} }`;
  }
  if (v instanceof Set) {
    return `Set(${v.size}) { ${Array.from(v)
      .map((x) => inspectValue(x, depth + 1, seen))
      .join(", ")} }`;
  }
  const keys = Object.keys(v).slice(0, 50);
  return `{ ${keys.map((k) => `${k}: ${inspectValue(v[k], depth + 1, seen)}`).join(", ")} }`;
}

export function utilFormat(template: any, ...args: any[]): string {
  if (typeof template !== "string") {
    const all = [template, ...args];
    return all.map((v) => (typeof v === "string" ? v : inspectValue(v))).join(" ");
  }
  let index = 0;
  let out = template.replace(/%([sdifjoO%])/g, (match, spec: string) => {
    if (spec === "%") return "%";
    if (index >= args.length) return match;
    const arg = args[index++];
    switch (spec) {
      case "s":
        return typeof arg === "string" ? arg : inspectValue(arg);
      case "d":
      case "i":
        return typeof arg === "bigint" ? arg.toString() : String(Math.trunc(Number(arg)));
      case "f":
        return String(Number(arg));
      case "j":
        try {
          return JSON.stringify(arg);
        } catch {
          return "[Circular]";
        }
      default:
        return inspectValue(arg);
    }
  });
  while (index < args.length) {
    const arg = args[index++];
    out += " " + (typeof arg === "string" ? arg : inspectValue(arg));
  }
  return out;
}

export class NodeAssertionError extends Error {
  code = "ERR_ASSERTION";
  actual: any;
  expected: any;
  operator: string;
  generatedMessage: boolean;
  constructor(opts: any = {}) {
    super(opts.message || "Assertion failed");
    this.name = "AssertionError";
    this.actual = opts.actual;
    this.expected = opts.expected;
    this.operator = opts.operator || "==";
    this.generatedMessage = !!opts.generatedMessage;
  }
}

export function makeAssertModule() {
  const fail = (message?: any, actual?: any, expected?: any, operator = "==") => {
    throw new NodeAssertionError({ message: typeof message === "string" ? message : "Assertion failed", actual, expected, operator });
  };
  const ok: any = (value: any, message?: any) => {
    if (!value) fail(message || `The expression evaluated to a falsy value: ${inspectValue(value)}`, value, true, "==");
  };
  ok.ok = ok;
  ok.equal = (actual: any, expected: any, message?: any) => {
    if (actual != expected) fail(message || `${inspectValue(actual)} == ${inspectValue(expected)}`, actual, expected, "==");
  };
  ok.notEqual = (actual: any, expected: any, message?: any) => {
    if (actual == expected) fail(message || `${inspectValue(actual)} != ${inspectValue(expected)}`, actual, expected, "!=");
  };
  ok.strictEqual = (actual: any, expected: any, message?: any) => {
    if (!Object.is(actual, expected))
      fail(message || `${inspectValue(actual)} === ${inspectValue(expected)}`, actual, expected, "strictEqual");
  };
  ok.notStrictEqual = (actual: any, expected: any, message?: any) => {
    if (Object.is(actual, expected))
      fail(message || `${inspectValue(actual)} !== ${inspectValue(expected)}`, actual, expected, "notStrictEqual");
  };
  ok.deepEqual = (actual: any, expected: any, message?: any) => {
    if (!deepEqualValues(actual, expected)) fail(message || `Expected values to be deeply equal`, actual, expected, "deepEqual");
  };
  ok.deepStrictEqual = ok.deepEqual;
  ok.notDeepEqual = (actual: any, expected: any, message?: any) => {
    if (deepEqualValues(actual, expected)) fail(message || "Expected values not to be deeply equal", actual, expected, "notDeepEqual");
  };
  ok.notDeepStrictEqual = ok.notDeepEqual;
  ok.fail = fail;
  ok.ifError = (err: any) => {
    if (err)
      throw err instanceof Error ? err : new NodeAssertionError({ message: String(err), actual: err, expected: null, operator: "ifError" });
  };
  ok.throws = (fn: Function, expected?: any, message?: any) => {
    let thrown: any;
    let didThrow = false;
    try {
      fn();
    } catch (e) {
      didThrow = true;
      thrown = e;
    }
    if (!didThrow) fail(message || "Missing expected exception", undefined, expected, "throws");
    if (expected instanceof RegExp) {
      if (!expected.test(String(thrown?.message ?? thrown)))
        fail(message || `Missing expected exception matching ${expected}`, thrown, expected, "throws");
    } else if (typeof expected === "function" && !(thrown instanceof expected)) {
      fail(message || `Missing expected exception of type ${expected.name || "Error"}`, thrown, expected, "throws");
    }
    return thrown;
  };
  ok.doesNotThrow = (fn: Function, message?: any) => {
    try {
      fn();
    } catch (e: any) {
      fail(message || `Got unwanted exception: ${e?.message ?? e}`, e, undefined, "doesNotThrow");
    }
  };
  ok.match = (str: any, re: RegExp, message?: any) => {
    if (!(re instanceof RegExp) || !re.test(String(str))) fail(message || `The input did not match ${re}`, str, re, "match");
  };
  ok.doesNotMatch = (str: any, re: RegExp, message?: any) => {
    if (re instanceof RegExp && re.test(String(str))) fail(message || `The input was expected not to match ${re}`, str, re, "doesNotMatch");
  };
  ok.rejects = async (fnOrPromise: any, expected?: any, message?: any) => {
    let thrown: any;
    let didReject = false;
    try {
      const value = typeof fnOrPromise === "function" ? await fnOrPromise() : await fnOrPromise;
      if (value && typeof value.then === "function") await value;
    } catch (e) {
      didReject = true;
      thrown = e;
    }
    if (!didReject) fail(typeof message === "string" ? message : "Missing expected rejection", undefined, expected, "rejects");
    if (expected instanceof RegExp && !expected.test(String(thrown?.message ?? thrown))) {
      fail(typeof message === "string" ? message : `Missing expected rejection matching ${expected}`, thrown, expected, "rejects");
    }
    return undefined;
  };
  ok.AssertionError = NodeAssertionError;
  return ok;
}

export class NodeStringDecoder {
  private kind: "latin1" | "ascii" | "text";
  private decoder: TextDecoder | null = null;
  constructor(encoding = "utf8") {
    let label = String(encoding || "utf8").toLowerCase();
    if (label === "ucs2" || label === "ucs-2" || label === "utf16le" || label === "utf-16le") label = "utf-16le";
    else if (label === "binary") label = "latin1";
    else if (label === "utf8" || label === "utf-8") label = "utf-8";
    if (label === "latin1") {
      this.kind = "latin1";
    } else if (label === "ascii") {
      this.kind = "ascii";
    } else {
      this.kind = "text";
      try {
        this.decoder = new TextDecoder(label, { ignoreBOM: true });
      } catch {
        this.decoder = new TextDecoder("utf-8", { ignoreBOM: true });
      }
    }
  }
  private bytesOf(input: any): Uint8Array {
    if (typeof input === "string") return new Uint8Array(Buffer.from(input));
    if (input instanceof ArrayBuffer) return new Uint8Array(input);
    if (ArrayBuffer.isView(input)) return new Uint8Array(input.buffer, input.byteOffset, input.byteLength);
    return new Uint8Array(0);
  }
  write(input: any): string {
    const bytes = this.bytesOf(input);
    if (this.kind === "latin1") {
      let out = "";
      for (let i = 0; i < bytes.length; i++) out += String.fromCharCode(bytes[i]);
      return out;
    }
    if (this.kind === "ascii") {
      let out = "";
      for (let i = 0; i < bytes.length; i++) out += String.fromCharCode(bytes[i] & 0x7f);
      return out;
    }
    return this.decoder!.decode(bytes, { stream: true });
  }
  end(input?: any): string {
    if (this.kind === "latin1" || this.kind === "ascii") {
      return input === undefined ? "" : this.write(input);
    }
    const tail = input === undefined ? "" : this.decoder!.decode(this.bytesOf(input), { stream: true });
    return tail + this.decoder!.decode();
  }
}

export function makeReadlineInterface(input: any, output?: any) {
  const rl: any = new SimpleEmitter();
  const opts = input && typeof input === "object" && !(typeof input.on === "function") ? input : { input, output };
  rl.input = opts.input;
  rl.output = opts.output;
  rl._prompt = "";
  rl.setPrompt = (text: string) => {
    rl._prompt = String(text ?? "");
  };
  rl.prompt = () => {
    try {
      rl.output?.write?.(rl._prompt);
    } catch {
      /* ignore */
    }
  };
  rl.question = (query: string, callback: Function) => {
    try {
      rl.output?.write?.(query);
    } catch {
      /* ignore */
    }
    callback("");
  };
  rl.write = (data: any) => {
    const text = String(data ?? "");
    try {
      rl.output?.write?.(text);
    } catch {
      /* ignore */
    }
    for (const line of text.split(/\r?\n/)) {
      if (line) rl.emit("line", line);
    }
    return true;
  };
  rl.pause = () => rl;
  rl.resume = () => rl;
  rl.close = () => {
    if (!rl._closed) {
      rl._closed = true;
      rl.emit("close");
    }
  };
  return rl;
}

export function makeDiagnosticsChannel() {
  const channels = new Map<string, any>();
  const channel = (name: string) => {
    let c = channels.get(name);
    if (!c) {
      c = new SimpleEmitter();
      c.name = name;
      c.hasSubscribers = false;
      c.subscribe = (fn: Function) => {
        c.hasSubscribers = true;
        c.on("message", fn);
      };
      c.unsubscribe = (fn: Function) => {
        c.removeListener("message", fn);
        c.hasSubscribers = c.listenerCount("message") > 0;
      };
      c.publish = (message: any) => {
        if (c.hasSubscribers) c.emit("message", message);
      };
      channels.set(name, c);
    }
    return c;
  };
  return {
    channel,
    hasSubscribers: (name: string) => !!channel(name).hasSubscribers,
    subscribe: (name: string, fn: Function) => channel(name).subscribe(fn),
    unsubscribe: (name: string, fn: Function) => channel(name).unsubscribe(fn),
    tracingChannel: (name: string) => ({
      name,
      start: channel(name + ":start"),
      end: channel(name + ":end"),
      asyncStart: channel(name + ":asyncStart"),
      asyncEnd: channel(name + ":asyncEnd"),
      error: channel(name + ":error"),
      subscribe: () => {},
      unsubscribe: () => {},
      traceSync: (_ctx: any, fn: Function, ...args: any[]) => fn(...args),
      tracePromise: (_ctx: any, fn: Function, ...args: any[]) => Promise.resolve(fn(...args)),
    }),
  };
}

export const RMO_UNSUPPORTED_CODE = "ERR_RMO_UNSUPPORTED";

export function unsupportedNodeFeatureError(feature: string): Error & { code: string } {
  const err = new Error(`${feature} is not supported in the browser runtime`) as Error & { code: string };
  err.code = RMO_UNSUPPORTED_CODE;
  return err;
}

class NullChildStream extends SimpleEmitter {
  readable = true;
  writable = true;
  writableEnded = false;
  destroyed = false;
  setEncoding() {
    return this;
  }
  write(_chunk?: any, _encoding?: any, cb?: any) {
    const callback = typeof _encoding === "function" ? _encoding : cb;
    if (typeof callback === "function") queueMicrotask(() => callback());
    return false;
  }
  end(_chunk?: any, _encoding?: any, cb?: any) {
    this.writableEnded = true;
    const callback = typeof _chunk === "function" ? _chunk : typeof _encoding === "function" ? _encoding : cb;
    if (typeof callback === "function") queueMicrotask(() => callback());
    return this;
  }
  pipe(dest: any) {
    return dest;
  }
  unpipe() {
    return this;
  }
  pause() {
    return this;
  }
  resume() {
    return this;
  }
  destroy(err?: any) {
    this.destroyed = true;
    if (err) queueMicrotask(() => this.emit("error", err));
    queueMicrotask(() => this.emit("close"));
    return this;
  }
  ref() {
    return this;
  }
  unref() {
    return this;
  }
}

// child_process cannot spawn native processes in the browser. Methods return a
// Node-shaped ChildProcess that asynchronously emits an explicit
// ERR_RMO_UNSUPPORTED error (and invokes exec callbacks) instead of failing
// silently on a proxy stub.
export function makeChildProcessModule() {
  class ChildProcess extends SimpleEmitter {
    pid = 0;
    exitCode: number | null = null;
    signalCode: string | null = null;
    killed = false;
    connected = false;
    stdin: any = new NullChildStream();
    stdout: any = new NullChildStream();
    stderr: any = new NullChildStream();
    kill(): boolean {
      this.killed = true;
      return false;
    }
    disconnect() {}
    send(_message: any, _handle?: any, _options?: any, cb?: any) {
      const callback = typeof _handle === "function" ? _handle : typeof _options === "function" ? _options : cb;
      const err = unsupportedNodeFeatureError("child_process.send");
      queueMicrotask(() => {
        if (typeof callback === "function") callback(err);
        this.emit("error", err);
      });
      return false;
    }
    ref() {
      return this;
    }
    unref() {
      return this;
    }
  }
  const failChild = (method: string, callback?: any) => {
    const cp = new ChildProcess();
    queueMicrotask(() => {
      const err = unsupportedNodeFeatureError(`child_process.${method}`);
      if (typeof callback === "function") callback(err, "", "");
      cp.emit("error", err);
      cp.emit("exit", null, null);
      cp.emit("close", null, null);
    });
    return cp;
  };
  return {
    ChildProcess,
    spawn(_file: string, _args?: any, _options?: any) {
      return failChild("spawn");
    },
    fork(_modulePath: string, _args?: any, _options?: any) {
      return failChild("fork");
    },
    exec(command: string, options?: any, callback?: any) {
      if (typeof options === "function") {
        callback = options;
      }
      void command;
      return failChild("exec", callback);
    },
    execFile(file: string, args?: any, options?: any, callback?: any) {
      void file;
      if (typeof args === "function") {
        callback = args;
      } else if (typeof options === "function") {
        callback = options;
      }
      return failChild("execFile", callback);
    },
    spawnSync(_command: string, _args?: any, _options?: any) {
      throw unsupportedNodeFeatureError("child_process.spawnSync");
    },
    execSync(_command: string, _options?: any) {
      throw unsupportedNodeFeatureError("child_process.execSync");
    },
    execFileSync(_file: string, _args?: any, _options?: any) {
      throw unsupportedNodeFeatureError("child_process.execFileSync");
    },
  };
}

// UDP sockets are unavailable in browsers. This shim keeps the Node dgram
// surface usable for feature detection and bind/close lifecycle, while send()
// reports ERR_RMO_UNSUPPORTED to the callback (or an error listener).
export function makeDgramModule() {
  class Socket extends SimpleEmitter {
    type: string;
    private bound = false;
    private closed = false;
    private boundAddress: any = null;
    constructor(type = "udp4") {
      super();
      this.type = type;
    }
    bind(portOrCb?: any, address?: any, cb?: any) {
      let port = 0;
      let addr = "0.0.0.0";
      let callback: any;
      if (typeof portOrCb === "function") {
        callback = portOrCb;
      } else if (typeof portOrCb === "number") {
        port = portOrCb;
        if (typeof address === "function") callback = address;
        else {
          if (typeof address === "string") addr = address;
          if (typeof cb === "function") callback = cb;
        }
      } else if (portOrCb && typeof portOrCb === "object") {
        port = Number(portOrCb.port) || 0;
        if (typeof portOrCb.address === "string") addr = portOrCb.address;
        if (typeof address === "function") callback = address;
      }
      queueMicrotask(() => {
        if (this.closed) return;
        this.bound = true;
        this.boundAddress = { address: addr, family: this.type === "udp6" ? "IPv6" : "IPv4", port };
        this.emit("listening");
        if (typeof callback === "function") callback();
      });
      return this;
    }
    address() {
      if (!this.bound || !this.boundAddress) {
        const err: any = new Error("Socket is not bound");
        err.code = "ERR_SOCKET_DGRAM_NOT_RUNNING";
        throw err;
      }
      return { ...this.boundAddress };
    }
    send(_msg: any, ...args: any[]) {
      const callback = [...args].reverse().find((a) => typeof a === "function");
      queueMicrotask(() => {
        const err = unsupportedNodeFeatureError("dgram.send");
        if (typeof callback === "function") callback(err);
        else if (this.listenerCount("error") > 0) this.emit("error", err);
      });
      return this;
    }
    close(callback?: any) {
      if (this.closed) return this;
      this.closed = true;
      this.bound = false;
      queueMicrotask(() => {
        this.emit("close");
        if (typeof callback === "function") callback();
      });
      return this;
    }
    addMembership() {
      return this;
    }
    dropMembership() {
      return this;
    }
    addSourceSpecificMembership() {
      return this;
    }
    dropSourceSpecificMembership() {
      return this;
    }
    setBroadcast() {
      return this;
    }
    setTTL() {
      return this;
    }
    setMulticastTTL() {
      return this;
    }
    setMulticastLoopback() {
      return this;
    }
    setMulticastInterface() {
      return this;
    }
    ref() {
      return this;
    }
    unref() {
      return this;
    }
  }
  return {
    Socket,
    createSocket(type?: any, callback?: any) {
      const socket = new Socket(typeof type === "string" ? type : "udp4");
      if (typeof callback === "function") socket.on("message", callback);
      return socket;
    },
  };
}

export function makeReplModule() {
  return {
    start(options?: any) {
      const rl: any = makeReadlineInterface({ input: options?.input, output: options?.output, prompt: options?.prompt });
      rl.context = options?.useGlobal ? globalThis : options?.context || {};
      rl.eval = (_code: string, _context: any, _filename: string, callback: (err: any, result: any) => void) => {
        callback(null, undefined);
      };
      return rl;
    },
    REPLServer: function REPLServer() {},
  };
}

export function makeWasiModule() {
  class WASI {
    wasiImport: Record<string, any> = {};
    constructor() {}
    start() {
      throw unsupportedNodeFeatureError("wasi.start");
    }
    initialize() {
      throw unsupportedNodeFeatureError("wasi.initialize");
    }
  }
  return { WASI, wasiImport: {} };
}
