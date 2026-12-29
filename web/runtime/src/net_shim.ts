// Minimal Node.js "http"/"https"/"net"/"tls"/"dns" shims built on fetch.

import { Buffer } from "buffer";

class MiniEmitter {
  private listeners = new Map<string, Function[]>();
  on(event: string, fn: Function) {
    const arr = this.listeners.get(event) || [];
    arr.push(fn);
    this.listeners.set(event, arr);
    return this;
  }
  addListener(event: string, fn: Function) {
    return this.on(event, fn);
  }
  once(event: string, fn: Function) {
    const wrap = (...args: any[]) => {
      this.off(event, wrap);
      fn(...args);
    };
    return this.on(event, wrap);
  }
  prependListener(event: string, fn: Function) {
    const arr = this.listeners.get(event) || [];
    arr.unshift(fn);
    this.listeners.set(event, arr);
    return this;
  }
  off(event: string, fn: Function) {
    const arr = this.listeners.get(event) || [];
    this.listeners.set(
      event,
      arr.filter((f) => f !== fn)
    );
    return this;
  }
  removeListener(event: string, fn: Function) {
    return this.off(event, fn);
  }
  removeAllListeners(event?: string) {
    if (event) this.listeners.delete(event);
    else this.listeners.clear();
    return this;
  }
  listenerCount(event: string) {
    return (this.listeners.get(event) || []).length;
  }
  emit(event: string, ...args: any[]) {
    for (const fn of [...(this.listeners.get(event) || [])]) {
      try {
        fn(...args);
      } catch (e) {
        console.error(e);
      }
    }
    return (this.listeners.get(event) || []).length > 0;
  }
}

class IncomingMessage extends MiniEmitter {
  statusCode = 200;
  statusMessage = "";
  headers: Record<string, any> = {};
  rawHeaders: string[] = [];
  httpVersion = "1.1";
  complete = true;
  aborted = false;
  readableEnded = false;
  private chunks: Uint8Array[] = [];
  private pendingBytes = 0;
  private consumed = 0;
  private encoding: string | null = null;
  private paused = false;
  private flowing = false;
  private inputEnded = false;

  constructor(private init: { status: number; statusText?: string; headers?: any; body?: Uint8Array }) {
    super();
    this.statusCode = init.status;
    this.statusMessage = init.statusText || "";
    this.complete = false;
    if (init.body && init.body.length) {
      this.chunks.push(init.body);
      this.pendingBytes = init.body.length;
    }
    if (init.body !== undefined) this.inputEnded = true;
    const hdrs: any = init.headers;
    if (hdrs && typeof hdrs.forEach === "function") {
      hdrs.forEach((value: string, key: string) => {
        this.headers[key.toLowerCase()] = value;
      });
    } else if (hdrs && typeof hdrs === "object") {
      for (const k of Object.keys(hdrs)) this.headers[k.toLowerCase()] = (hdrs as any)[k];
    }
    for (const k of Object.keys(this.headers)) {
      this.rawHeaders.push(k, String(this.headers[k]));
    }
  }

  get headersDistinct() {
    const out: Record<string, string[]> = {};
    for (const k of Object.keys(this.headers)) out[k] = [String(this.headers[k])];
    return out;
  }

  _pushBody(chunk: Uint8Array) {
    if (!chunk || !chunk.length || this.inputEnded) return;
    this.chunks.push(chunk);
    this.pendingBytes += chunk.length;
    if (this.flowing && !this.paused && !this.aborted) this.pump();
    else if (!this.flowing && this.listenerCount("readable") > 0) this.emit("readable");
  }

  _endBody() {
    if (this.inputEnded) return;
    this.inputEnded = true;
    this.complete = true;
    if (this.flowing && !this.aborted) this.pump();
    else if (!this.flowing && this.pendingBytes === 0 && this.listenerCount("end") > 0) {
      this.readableEnded = true;
      this.emit("end");
      this.emit("close");
    }
  }

  setEncoding(enc: string) {
    this.encoding = enc;
    return this;
  }
  on(event: string, fn: Function) {
    super.on(event, fn);
    if (event === "data") {
      this.flowing = true;
      queueMicrotask(() => this.pump());
    } else if (event === "readable") {
      queueMicrotask(() => {
        if (this.pendingBytes > 0) this.emit("readable");
      });
    }
    return this;
  }
  pause() {
    this.paused = true;
    return this;
  }
  resume() {
    this.paused = false;
    this.flowing = true;
    this.pump();
    return this;
  }
  isPaused() {
    return this.paused;
  }
  private take(size?: number): Uint8Array {
    const want = size === undefined || size < 0 ? this.pendingBytes : Math.min(Math.floor(size), this.pendingBytes);
    if (want <= 0) return new Uint8Array(0);
    const out = new Uint8Array(want);
    let filled = 0;
    while (filled < want && this.chunks.length) {
      const head = this.chunks[0];
      const n = Math.min(want - filled, head.length);
      out.set(head.subarray(0, n), filled);
      filled += n;
      if (n === head.length) this.chunks.shift();
      else this.chunks[0] = head.subarray(n);
    }
    this.pendingBytes -= filled;
    this.consumed += filled;
    return filled === want ? out : out.subarray(0, filled);
  }
  read(size?: number) {
    const bytes = this.take(size);
    if (!bytes.length) return null;
    return this.encoding ? Buffer.from(bytes).toString(this.encoding as any) : Buffer.from(bytes);
  }
  pipe<T extends any>(dest: T): T {
    this.on("data", (chunk: any) => {
      const ok = (dest as any).write?.(chunk);
      if (ok === false) this.pause();
    });
    this.on("end", () => (dest as any).end?.());
    this.on("error", (err: Error) => {
      if (typeof (dest as any).destroy === "function") (dest as any).destroy(err);
      else (dest as any).emit?.("error", err);
    });
    if (dest && typeof (dest as any).on === "function") {
      (dest as any).on("drain", () => this.resume());
      (dest as any).on("error", (err: Error) => this.destroy(err));
    }
    return dest;
  }
  destroy(err?: Error) {
    if (this.aborted) return this;
    this.aborted = true;
    if (err) this.emit("error", err);
    this.emit("close");
    return this;
  }
  private pump() {
    if (!this.flowing || this.paused || this.aborted) return;
    if (this.pendingBytes > 0) {
      const bytes = this.take();
      const chunk = this.encoding ? Buffer.from(bytes).toString(this.encoding as any) : Buffer.from(bytes);
      this.emit("data", chunk);
      if (!this.flowing || this.paused || this.aborted) return;
    }
    if (this.inputEnded && this.pendingBytes === 0 && !this.readableEnded) {
      this.readableEnded = true;
      this.emit("end");
      this.emit("close");
    }
  }
}

export interface ClientRequestLike extends MiniEmitter {
  method: string;
  path: string;
  headers: Record<string, any>;
  aborted?: boolean;
  write(chunk: any, encoding?: any): boolean;
  end(chunk?: any, encoding?: any, cb?: any): void;
  destroy(err?: Error): void;
  abort(): void;
  setTimeout(ms: number, cb?: Function): any;
  setHeader(name: string, value: any): void;
  getHeader(name: string): any;
  removeHeader(name: string): void;
}

function parseRequestArgs(defaultProtocol: string, args: any[]) {
  const urlArg = args[0];
  let options: any = {};
  let callback: Function | undefined;
  for (let i = 1; i < args.length; i++) {
    const a = args[i];
    if (typeof a === "function") callback = a;
    else if (a && typeof a === "object") options = { ...options, ...a };
  }
  if (typeof urlArg === "string" || urlArg instanceof URL) {
    const raw = String(urlArg);
    let parsed: URL;
    try {
      parsed = raw.startsWith("//") ? new URL(defaultProtocol + raw) : new URL(raw);
    } catch {
      parsed = new URL(raw, defaultProtocol + "//localhost");
    }
    options = {
      ...options,
      protocol: options.protocol || parsed.protocol,
      hostname: options.hostname || parsed.hostname,
      port: options.port || parsed.port,
      path: options.path || parsed.pathname + parsed.search,
      auth: options.auth || (parsed.username ? parsed.username + (parsed.password ? ":" + parsed.password : "") : undefined),
    };
  } else if (urlArg && typeof urlArg === "object") {
    options = { ...urlArg, ...options };
  }
  const protocol = String(options.protocol || defaultProtocol).replace(/^([a-z]+):?$/i, "$1:");
  let hostname = options.hostname || options.host || "localhost";
  if (typeof hostname === "string") {
    if (hostname.startsWith("[")) {
      const end = hostname.indexOf("]");
      if (end >= 0) {
        const rest = hostname.slice(end + 1);
        if (!options.port && rest.startsWith(":")) options.port = rest.slice(1);
        hostname = hostname.slice(1, end);
      }
    } else if (hostname.includes(":")) {
      const firstColon = hostname.indexOf(":");
      const lastColon = hostname.lastIndexOf(":");
      if (firstColon === lastColon && /^\d+$/.test(hostname.slice(lastColon + 1))) {
        if (!options.port) options.port = hostname.slice(lastColon + 1);
        hostname = hostname.slice(0, lastColon);
      }
    }
  }
  const port = options.port ? String(options.port) : "";
  const path = options.path || "/";
  const method = String(options.method || "GET").toUpperCase();
  const headers: Record<string, any> = {};
  const rawHeaders = options.headers;
  if (rawHeaders && !Array.isArray(rawHeaders)) {
    for (const k of Object.keys(rawHeaders)) headers[k.toLowerCase()] = rawHeaders[k];
  }
  if (options.auth && !headers.authorization) {
    const token = Buffer.from(String(options.auth)).toString("base64");
    headers.authorization = "Basic " + token;
  }
  const hostForUrl = hostname.includes(":") && !hostname.startsWith("[") ? `[${hostname}]` : hostname;
  const url = `${protocol}//${hostForUrl}${port ? ":" + port : ""}${path}`;
  return { url, method, headers, path, protocol, hostname, port, callback, timeout: options.timeout };
}

class ClientRequest extends MiniEmitter implements ClientRequestLike {
  method: string;
  path: string;
  headers: Record<string, any>;
  aborted = false;
  protected chunks: Uint8Array[] = [];
  protected ended = false;
  protected controller: AbortController | null = null;
  protected timeoutMs = 0;
  protected timer: any = null;
  protected responseDone = false;
  protected closeEmitted = false;

  constructor(protected parsed: ReturnType<typeof parseRequestArgs>) {
    super();
    this.method = parsed.method;
    this.path = parsed.path;
    this.headers = parsed.headers;
    if (parsed.timeout) {
      const t = Number(parsed.timeout);
      if (Number.isFinite(t) && t > 0) this.timeoutMs = t;
    }
    if (parsed.callback) this.once("response", parsed.callback as any);
  }
  private emitClose() {
    if (this.closeEmitted) return;
    this.closeEmitted = true;
    this.emit("close");
  }
  private armTimeout() {
    if (this.timer !== null) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    if (this.timeoutMs > 0 && !this.aborted && !this.responseDone) {
      this.timer = setTimeout(() => {
        this.timer = null;
        if (!this.aborted && !this.responseDone) this.emit("timeout");
      }, this.timeoutMs);
    }
  }
  private clearTimer() {
    if (this.timer !== null) {
      clearTimeout(this.timer);
      this.timer = null;
    }
  }
  setHeader(name: string, value: any) {
    this.headers[String(name).toLowerCase()] = value;
  }
  getHeader(name: string) {
    return this.headers[String(name).toLowerCase()];
  }
  getHeaders() {
    return { ...this.headers };
  }
  removeHeader(name: string) {
    delete this.headers[String(name).toLowerCase()];
  }
  setTimeout(ms: number, cb?: Function) {
    this.timeoutMs = Number(ms) || 0;
    if (cb) this.once("timeout", cb as any);
    if (this.ended && !this.responseDone) this.armTimeout();
    return this;
  }
  write(chunk: any, encoding?: any, cb?: any) {
    if (typeof encoding === "function") {
      cb = encoding;
      encoding = undefined;
    }
    if (this.ended) throw new Error("write after end");
    this.chunks.push(toBytes(chunk, encoding));
    if (typeof cb === "function") queueMicrotask(() => cb(null));
    return true;
  }
  end(chunk?: any, encoding?: any, cb?: any) {
    if (typeof chunk === "function") {
      cb = chunk;
      chunk = undefined;
    } else if (typeof encoding === "function") {
      cb = encoding;
      encoding = undefined;
    }
    if (chunk !== undefined && chunk !== null) this.write(chunk, encoding);
    if (cb) this.once("finish", cb as any);
    if (this.ended) return;
    this.ended = true;
    this.emit("finish");
    if (this.aborted) return;
    void this.send();
  }
  abort() {
    if (this.aborted) return;
    this.aborted = true;
    this.clearTimer();
    try {
      this.controller?.abort();
    } catch {
      /* ignore */
    }
    this.emit("abort");
    this.emitClose();
  }
  destroy(err?: Error) {
    if (err) this.emit("error", err);
    this.abort();
    return this;
  }
  private async send() {
    if (this.aborted) return;
    this.controller = typeof AbortController !== "undefined" ? new AbortController() : null;
    this.armTimeout();
    try {
      const method = this.method;
      const body = this.chunks.length ? concatBytes(this.chunks) : undefined;
      const init: RequestInit = {
        method,
        headers: this.headers,
        signal: this.controller?.signal,
      };
      if (body && method !== "GET" && method !== "HEAD") {
        (init as any).body = body as unknown as BodyInit;
      } else if (method !== "GET" && method !== "HEAD") {
        (init as any).body = "";
      }
      const res = await fetch(this.parsed.url, init);
      if (this.aborted) return;
      const headerObj: Record<string, string> = {};
      try {
        res.headers.forEach((v, k) => (headerObj[k] = v));
      } catch {
        /* ignore */
      }
      const noBody = method === "HEAD" || res.status === 204 || res.status === 304;
      const incoming = new IncomingMessage({ status: res.status, statusText: res.statusText, headers: headerObj });
      this.emit("response", incoming);
      try {
        const stream: any = (res as any).body;
        if (noBody) {
          incoming._endBody();
        } else if (stream && typeof stream.getReader === "function") {
          const reader = stream.getReader();
          try {
            for (;;) {
              const { done, value } = await reader.read();
              if (done) break;
              if (this.aborted) {
                try {
                  await reader.cancel();
                } catch {
                  /* ignore */
                }
                return;
              }
              if (value) incoming._pushBody(value instanceof Uint8Array ? value : new Uint8Array(value));
            }
          } finally {
            try {
              reader.releaseLock?.();
            } catch {
              /* ignore */
            }
          }
          if (this.aborted) return;
          incoming._endBody();
        } else {
          const buf = new Uint8Array(await res.arrayBuffer());
          if (this.aborted) return;
          if (buf.length) incoming._pushBody(buf);
          incoming._endBody();
        }
        this.responseDone = true;
        this.clearTimer();
        this.emitClose();
      } catch (bodyErr: any) {
        if (this.aborted) return;
        const err = bodyErr instanceof Error ? bodyErr : new Error(String(bodyErr));
        try {
          incoming.destroy(err);
        } catch {
          /* ignore */
        }
        this.emit("error", err);
        this.responseDone = true;
        this.clearTimer();
        this.emitClose();
      }
    } catch (e: any) {
      this.clearTimer();
      if (this.aborted) return;
      const err = e instanceof Error ? e : new Error(String(e));
      this.emit("error", err);
      this.responseDone = true;
      this.emitClose();
    }
  }
}

function toBytes(data: any, encoding?: string): Uint8Array {
  if (typeof data === "string") {
    const b = Buffer.from(data, (encoding || "utf8") as any);
    return new Uint8Array(b.buffer, b.byteOffset, b.byteLength).slice();
  }
  if (data instanceof ArrayBuffer) return new Uint8Array(data.slice(0));
  if (ArrayBuffer.isView(data)) {
    return new Uint8Array(data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength));
  }
  const b = Buffer.from(String(data), (encoding || "utf8") as any);
  return new Uint8Array(b.buffer, b.byteOffset, b.byteLength).slice();
}

function concatBytes(chunks: Uint8Array[]): Uint8Array {
  let total = 0;
  for (const c of chunks) total += c.length;
  const out = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    out.set(c, off);
    off += c.length;
  }
  return out;
}

const STATUS_CODES: Record<number, string> = {
  200: "OK",
  201: "Created",
  204: "No Content",
  301: "Moved Permanently",
  302: "Found",
  304: "Not Modified",
  400: "Bad Request",
  401: "Unauthorized",
  403: "Forbidden",
  404: "Not Found",
  405: "Method Not Allowed",
  409: "Conflict",
  413: "Payload Too Large",
  429: "Too Many Requests",
  500: "Internal Server Error",
  502: "Bad Gateway",
  503: "Service Unavailable",
};

const METHODS = ["GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "TRACE", "CONNECT"];

class Agent extends MiniEmitter {
  maxSockets = 1;
  maxFreeSockets = 1;
  destroy() {}
}

function makeHttpModule(defaultProtocol: string) {
  const globalAgent = new Agent();
  const request = (...args: any[]) => {
    const parsed = parseRequestArgs(defaultProtocol, args);
    return new ClientRequest(parsed);
  };
  const get = (...args: any[]) => {
    const req = request(...args);
    req.end();
    return req;
  };
  return {
    request,
    get,
    Agent,
    globalAgent,
    STATUS_CODES,
    METHODS,
    IncomingMessage,
    ClientRequest,
    createServer: (_options?: any, _listener?: any) => {
      const server = new MiniEmitter() as any;
      server.listen = (..._a: any[]) => server;
      server.close = (cb?: Function) => {
        if (cb) queueMicrotask(() => cb());
        return server;
      };
      server.address = () => ({ address: "127.0.0.1", port: 0 });
      return server;
    },
  };
}

export const httpShim = makeHttpModule("http:");
export const httpsShim = makeHttpModule("https:");

class Socket extends MiniEmitter {
  connecting = false;
  destroyed = false;
  remoteAddress = "127.0.0.1";
  remotePort = 0;
  localAddress = "127.0.0.1";
  localPort = 0;
  setEncoding() {
    return this;
  }
  setNoDelay() {
    return this;
  }
  setKeepAlive() {
    return this;
  }
  write(_chunk: any, _encoding?: any, cb?: any) {
    if (cb) queueMicrotask(() => cb(null));
    return true;
  }
  end(chunk?: any, encoding?: any, cb?: any) {
    if (typeof chunk === "function") cb = chunk;
    else if (typeof encoding === "function") cb = encoding;
    if (cb) queueMicrotask(() => cb(null));
    this.destroy();
    return this;
  }
  destroy(err?: Error) {
    if (this.destroyed) return this;
    this.destroyed = true;
    if (err) this.emit("error", err);
    queueMicrotask(() => this.emit("close"));
    return this;
  }
  connect() {
    this.connecting = false;
    queueMicrotask(() => {
      if (this.destroyed) return;
      this.emit("connect");
      this.emit("ready");
    });
    return this;
  }
  setTimeout() {
    return this;
  }
  ref() {
    return this;
  }
  unref() {
    return this;
  }
}

export const netShim = {
  Socket,
  Stream: Socket,
  isIP(host: any): number {
    const s = String(host || "").trim();
    if (/^(25[0-5]|2[0-4]\d|1?\d?\d)(\.(25[0-5]|2[0-4]\d|1?\d?\d)){3}$/.test(s)) return 4;
    if (s.includes(":") && /^[0-9a-fA-F:]+$/.test(s)) return 6;
    return 0;
  },
  isIPv4(host: any): boolean {
    return netShim.isIP(host) === 4;
  },
  isIPv6(host: any): boolean {
    return netShim.isIP(host) === 6;
  },
  connect(...args: any[]) {
    const socket = new Socket();
    const cb = args.find((a) => typeof a === "function");
    if (cb) socket.once("connect", () => cb());
    return socket.connect();
  },
  createConnection(...args: any[]) {
    return netShim.connect(...args);
  },
  createServer(_options?: any, _listener?: any) {
    const server = new MiniEmitter() as any;
    server.listen = (..._a: any[]) => server;
    server.close = (cb?: Function) => {
      if (cb) queueMicrotask(() => cb());
      return server;
    };
    server.address = () => ({ address: "127.0.0.1", port: 0 });
    server.maxConnections = 0;
    return server;
  },
};

export const tlsShim = {
  ...netShim,
  connect(...args: any[]) {
    return netShim.connect(...args);
  },
  createSecureContext: (options?: any) => options || {},
  DEFAULT_MIN_VERSION: "TLSv1.2",
  DEFAULT_MAX_VERSION: "TLSv1.3",
};

function dnsError(host: string) {
  const e: any = new Error(`getaddrinfo ENOTFOUND ${host}`);
  e.code = "ENOTFOUND";
  e.syscall = "getaddrinfo";
  e.hostname = host;
  return e;
}

function dnsLookup(host: string, optionsOrCb: any, maybeCb?: any) {
  let options: any = {};
  let cb = maybeCb;
  if (typeof optionsOrCb === "function") cb = optionsOrCb;
  else options = optionsOrCb || {};
  const family = options && options.family ? Number(options.family) : 4;
  const isIP = netShim.isIP(host);
  const answer = isIP ? host : "127.0.0.1";
  if (options && options.all) {
    if (cb) queueMicrotask(() => cb(null, [{ address: answer, family: isIP === 6 ? 6 : family }]));
    return;
  }
  if (cb) {
    queueMicrotask(() => cb(null, answer, isIP === 6 ? 6 : family));
    return;
  }
}

export const dnsShim = {
  lookup: dnsLookup,
  resolve(host: string, _rr?: any, cb?: any) {
    const callback = typeof _rr === "function" ? _rr : cb;
    if (callback) queueMicrotask(() => callback(dnsError(host)));
  },
  resolve4(host: string, _opts?: any, cb?: any) {
    const callback = typeof _opts === "function" ? _opts : cb;
    if (callback) queueMicrotask(() => callback(dnsError(host)));
  },
  resolve6(host: string, _opts?: any, cb?: any) {
    const callback = typeof _opts === "function" ? _opts : cb;
    if (callback) queueMicrotask(() => callback(dnsError(host)));
  },
  promises: {
    async lookup(host: string, options?: any) {
      const address = netShim.isIP(host) ? host : "127.0.0.1";
      if (options && options.all) return [{ address, family: netShim.isIP(host) || 4 }];
      return { address, family: netShim.isIP(host) || 4 };
    },
    async resolve(host: string) {
      throw dnsError(host);
    },
    async resolve4(host: string) {
      throw dnsError(host);
    },
    async resolve6(host: string) {
      throw dnsError(host);
    },
  },
  setDefaultResultOrder() {},
  getDefaultResultOrder() {
    return "verbatim";
  },
};
