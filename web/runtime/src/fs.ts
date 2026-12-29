import { Buffer } from "buffer";
import * as pathModule from "./path";
import { utf8Decode } from "./util";
import { NodeStringDecoder } from "./nw_shims";
import { VirtualFS } from "./vfs";

type Encoding = "utf8" | "utf16le" | "ucs2" | "latin1" | "binary" | "base64" | "base64url" | "hex" | "ascii" | string;
type Options = string | { encoding?: Encoding | null; flag?: string; withFileTypes?: boolean } | null | undefined;

function fsError(code: string, message: string): Error & { code?: string } {
  const e = new Error(message) as Error & { code?: string };
  e.code = code;
  return e;
}

function encOf(options: Options): Encoding | null {
  if (typeof options === "string") return options as Encoding;
  if (options && typeof options === "object" && options.encoding) return options.encoding as Encoding;
  return null;
}

function toBytes(data: any, options?: Options): Uint8Array {
  if (typeof data === "string") {
    const enc = encOf(options) || "utf8";
    const b = Buffer.from(data, enc as any);
    return new Uint8Array(b.buffer, b.byteOffset, b.byteLength).slice();
  }
  if (data instanceof ArrayBuffer) return new Uint8Array(data.slice(0));
  if (ArrayBuffer.isView(data)) {
    return new Uint8Array(data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength));
  }
  const b = Buffer.from(String(data), "utf8");
  return new Uint8Array(b.buffer, b.byteOffset, b.byteLength).slice();
}

function asBytesView(data: any): Uint8Array {
  if (data instanceof ArrayBuffer) return new Uint8Array(data);
  if (ArrayBuffer.isView(data)) return new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
  throw fsError("ERR_INVALID_ARG_TYPE", 'The "buffer" argument must be of type Buffer or Uint8Array');
}

function resolveInput(p: any): string {
  const raw = String(p);
  const norm = pathModule.isAbsolute(raw) ? pathModule.normalize(raw) : pathModule.resolve(raw);
  return norm.length > 1 && norm.endsWith("/") && !/^[A-Za-z]:[/\\]$/.test(norm) ? norm.slice(0, -1) : norm;
}

function toTimeMs(value: any): number {
  if (value instanceof Date) return value.getTime();
  const n = Number(value);
  if (!Number.isFinite(n)) return NaN;
  // Node.js accepts seconds since epoch for utimes.
  return Math.abs(n) < 1e12 ? n * 1000 : n;
}

function makeStats(vfs: VirtualFS, p: string, opts?: { lstat?: boolean; bigint?: boolean }) {
  const s = opts?.lstat ? vfs.lstat(p) : vfs.stat(p);
  const d = new Date(s.mtimeMs);
  const big = !!opts?.bigint;
  const num = (v: number) => (big ? BigInt(Math.trunc(v)) : v);
  const ns = (v: number) => (big ? BigInt(Math.trunc(v * 1e6)) : undefined);
  const stats: any = {
    dev: num(0),
    ino: num(0),
    mode: num(s.mode),
    nlink: num(1),
    uid: num(0),
    gid: num(0),
    rdev: num(0),
    blksize: num(4096),
    blocks: num(0),
    size: num(s.size),
    atimeMs: num(s.mtimeMs),
    mtimeMs: num(s.mtimeMs),
    ctimeMs: num(s.mtimeMs),
    birthtimeMs: num(s.mtimeMs),
    atime: d,
    mtime: d,
    ctime: d,
    birthtime: d,
    isFile: () => s.isFile(),
    isDirectory: () => s.isDirectory(),
    isSymbolicLink: () => s.isSymbolicLink(),
    isBlockDevice: () => false,
    isCharacterDevice: () => false,
    isFIFO: () => false,
    isSocket: () => false,
    toJSON() {
      return this;
    },
  };
  if (big) {
    const nsVal = ns(s.mtimeMs);
    stats.atimeNs = nsVal;
    stats.mtimeNs = nsVal;
    stats.ctimeNs = nsVal;
    stats.birthtimeNs = nsVal;
  }
  return stats;
}

export function createFS(vfs: VirtualFS, _warn: (msg: string) => void) {
  let nextFd = 100;
  interface OpenFile {
    path: string;
    append: boolean;
    pos: number;
    read: boolean;
    write: boolean;
  }
  interface OpenFlags {
    read: boolean;
    write: boolean;
    append: boolean;
    create: boolean;
    truncate: boolean;
    exclusive: boolean;
  }
  // Node fs.constants values (Linux layout, also used by nw.ts constants).
  const O_ACCMODE = 3;
  const O_WRONLY = 1;
  const O_RDWR = 2;
  const O_CREAT = 64;
  const O_EXCL = 128;
  const O_TRUNC = 512;
  const O_APPEND = 1024;
  function parseOpenFlags(flags: any): OpenFlags {
    if (typeof flags === "number") {
      const access = flags & O_ACCMODE;
      if (access === 3) throw fsError("EINVAL", `EINVAL: invalid flags '${flags}'`);
      const read = access === 0 || access === O_RDWR;
      const write = access === O_WRONLY || access === O_RDWR;
      return {
        read,
        write,
        append: (flags & O_APPEND) !== 0,
        create: (flags & O_CREAT) !== 0,
        truncate: (flags & O_TRUNC) !== 0,
        exclusive: (flags & O_EXCL) !== 0,
      };
    }
    const flag = String(flags === undefined || flags === null || flags === "" ? "r" : flags);
    const plus = flag.includes("+");
    const exclusive = flag.includes("x");
    if (flag.startsWith("r")) {
      return { read: true, write: plus, append: false, create: false, truncate: false, exclusive };
    }
    if (flag.startsWith("w")) {
      return { read: plus, write: true, append: false, create: true, truncate: true, exclusive };
    }
    if (flag.startsWith("a")) {
      return { read: plus, write: true, append: true, create: true, truncate: false, exclusive };
    }
    throw fsError("EINVAL", `EINVAL: invalid flags '${flag}'`);
  }
  const openFiles = new Map<number, OpenFile>();

  function writeEntryBytes(entry: OpenFile, bytes: Uint8Array, position: number | null): number {
    const current = vfs.readFileBytes(entry.path);
    const curLen = current ? current.length : 0;
    const start = entry.append ? curLen : position !== null ? position : entry.pos;
    if (start < 0) throw fsError("ERR_OUT_OF_RANGE", 'The value of "position" is out of range');
    let out: Uint8Array;
    if (start === 0 && bytes.length >= curLen) {
      out = bytes.slice();
    } else {
      out = new Uint8Array(Math.max(curLen, start + bytes.length));
      if (current) out.set(current, 0);
      out.set(bytes, start);
    }
    vfs.writeFileBytes(entry.path, out);
    if (position === null) entry.pos = start + bytes.length;
    return bytes.length;
  }

  interface WatchEntry {
    path: string;
    isDir: boolean;
    recursive: boolean;
    listener: ((eventType: string, filename: string | null) => void) | null;
    eventListeners: { change: Function[]; error: Function[] };
    closed: boolean;
    on?: (event: string, fn: Function) => any;
    once?: (event: string, fn: Function) => any;
    off?: (event: string, fn: Function) => any;
    close?: () => void;
    ref?: () => any;
    unref?: () => any;
  }
  const vfsWatchers = new Set<WatchEntry>();
  interface WatchFileEntry {
    listener: (curr: any, prev: any) => void;
    prev: any;
    closed: boolean;
  }
  const fileWatchers = new Map<string, Set<WatchFileEntry>>();

  function safeStats(n: string): any {
    try {
      if (vfs.exists(n)) return makeStats(vfs, n);
    } catch {
      /* ignore */
    }
    return {
      size: 0,
      mtimeMs: 0,
      atimeMs: 0,
      ctimeMs: 0,
      birthtimeMs: 0,
      mtime: new Date(0),
      atime: new Date(0),
      ctime: new Date(0),
      birthtime: new Date(0),
      isFile: () => false,
      isDirectory: () => false,
      isSymbolicLink: () => false,
    };
  }

  vfs.onPathChange = (changedPath: string, kind: "change" | "rename") => {
    const changed = pathModule.normalize(changedPath);
    for (const w of Array.from(vfsWatchers)) {
      if (w.closed) continue;
      let filename: string | null = null;
      if (w.isDir) {
        if (w.recursive) {
          const prefix = w.path.endsWith("/") ? w.path : w.path + "/";
          if (changed !== w.path && !changed.startsWith(prefix)) continue;
          filename = w.path === "/" ? changed.slice(1) : changed.slice(prefix.length);
        } else {
          if (pathModule.dirname(changed) !== w.path) continue;
          filename = pathModule.basename(changed);
        }
      } else {
        if (changed !== w.path) continue;
        filename = pathModule.basename(changed);
      }
      const eventType = kind === "rename" ? "rename" : "change";
      queueMicrotask(() => {
        if (w.closed) return;
        try {
          w.listener?.(eventType, filename);
          for (const fn of [...(w.eventListeners.change || [])]) fn(eventType, filename);
        } catch (e) {
          console.error(e);
        }
      });
    }
    const entries = fileWatchers.get(changed);
    if (entries && entries.size) {
      const curr = safeStats(changed);
      for (const entry of Array.from(entries)) {
        if (entry.closed) continue;
        const prev = entry.prev;
        entry.prev = curr;
        queueMicrotask(() => {
          if (entry.closed) return;
          try {
            entry.listener(curr, prev);
          } catch (e) {
            console.error(e);
          }
        });
      }
    }
  };

  function entryOf(p: any): OpenFile {
    const fd = Number(p);
    const entry = openFiles.get(fd);
    if (!entry) throw fsError("EBADF", `EBADF: bad file descriptor, '${p}'`);
    return entry;
  }

  function pathOf(p: any): string {
    if (typeof p === "number") return entryOf(p).path;
    return String(p);
  }

  class StreamEmitter {
    private listeners = new Map<string, Function[]>();
    on(event: string, fn: Function) {
      const arr = this.listeners.get(event) || [];
      arr.push(fn);
      this.listeners.set(event, arr);
      return this;
    }
    once(event: string, fn: Function) {
      const wrap = (...args: any[]) => {
        this.off(event, wrap);
        fn(...args);
      };
      return this.on(event, wrap);
    }
    addListener(event: string, fn: Function) {
      return this.on(event, fn);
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
      return this;
    }
  }

  class MemoryReadStream extends StreamEmitter {
    path: string;
    bytesRead = 0;
    readable = true;
    readableEnded = false;
    destroyed = false;
    closed = false;
    autoClose = true;
    private encoding: Encoding | null = null;
    private start = 0;
    private end: number | null = null;
    private chunkSize = 65536;
    private data: Uint8Array | null = null;
    private offset = 0;
    private paused = false;
    private flowing = false;
    private timer: any = null;
    private decoder: NodeStringDecoder | null = null;

    constructor(p: string, options?: any) {
      super();
      this.path = resolveInput(p);
      const opts = typeof options === "string" ? { encoding: options } : options || {};
      if (opts.encoding) {
        this.encoding = opts.encoding;
        this.decoder = new NodeStringDecoder(String(opts.encoding));
      }
      if (typeof opts.start === "number" && opts.start > 0) this.start = opts.start;
      if (typeof opts.end === "number") this.end = opts.end;
      if (typeof opts.highWaterMark === "number" && opts.highWaterMark > 0) this.chunkSize = opts.highWaterMark;
      if (opts.autoClose === false) this.autoClose = false;
      setTimeout(() => this.open(), 0);
    }

    on(event: string, fn: Function) {
      super.on(event, fn);
      if (event === "data") {
        this.flowing = true;
        queueMicrotask(() => this.pump());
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

    setEncoding(enc: Encoding) {
      this.encoding = enc;
      return this;
    }

    pipe<T extends any>(dest: T): T {
      this.on("data", (chunk: any) => {
        try {
          (dest as any).write?.(chunk);
        } catch {
          /* ignore downstream write errors */
        }
      });
      this.on("end", () => {
        try {
          (dest as any).end?.();
        } catch {
          /* ignore */
        }
      });
      return dest;
    }

    destroy(err?: Error) {
      if (this.destroyed) return this;
      this.destroyed = true;
      this.readable = false;
      if (this.timer !== null) {
        clearTimeout(this.timer);
        this.timer = null;
      }
      if (err) this.emit("error", err);
      if (!this.closed) {
        this.closed = true;
        queueMicrotask(() => this.emit("close"));
      }
      return this;
    }

    private open() {
      if (this.destroyed) return;
      const data = vfs.readFileBytes(this.path);
      if (data === null) {
        this.destroy(fsError("ENOENT", `ENOENT: no such file or directory, open '${this.path}'`));
        return;
      }
      const start = Math.min(this.start, data.length);
      let end = this.end !== null ? Math.min(this.end + 1, data.length) : data.length;
      if (end < start) end = start;
      this.data = data.subarray(start, end);
      this.offset = 0;
      this.emit("open", 1);
      this.emit("ready");
      this.pump();
    }

    private pump() {
      if (this.destroyed || !this.flowing || this.paused || !this.data) return;
      if (this.offset >= this.data.length) {
        if (!this.readableEnded) {
          const tail = this.decoder ? this.decoder.end() : "";
          if (tail) this.emit("data", tail);
          if (this.destroyed || this.paused) return;
          this.readableEnded = true;
          this.readable = false;
          this.emit("end");
          if (this.autoClose) this.destroy();
        }
        return;
      }
      const next = this.data.subarray(this.offset, Math.min(this.offset + this.chunkSize, this.data.length));
      this.offset += next.length;
      this.bytesRead += next.length;
      const chunk = this.encoding
        ? this.decoder
          ? this.decoder.write(next)
          : Buffer.from(next).toString(this.encoding as any)
        : Buffer.from(next);
      if (chunk) this.emit("data", chunk);
      if (this.offset >= this.data.length) {
        this.pump();
      } else if (!this.paused && !this.destroyed) {
        this.timer = setTimeout(() => {
          this.timer = null;
          this.pump();
        }, 0);
      }
    }
  }

  class MemoryWriteStream extends StreamEmitter {
    path: string;
    bytesWritten = 0;
    writable = true;
    writableEnded = false;
    writableFinished = false;
    destroyed = false;
    closed = false;
    private encoding: Encoding;
    private failed: Error | null = null;
    private append = false;
    private position = 0;

    constructor(p: string, options?: any) {
      super();
      this.path = resolveInput(p);
      const opts = typeof options === "string" ? { encoding: options } : options || {};
      this.encoding = (opts.encoding as Encoding) || "utf8";
      try {
        const spec = parseOpenFlags(opts.flags === undefined ? "w" : opts.flags);
        if (spec.exclusive && vfs.exists(this.path)) {
          throw fsError("EEXIST", `EEXIST: file already exists, open '${this.path}'`);
        }
        if (spec.truncate) vfs.writeFileBytes(this.path, new Uint8Array(0));
        else if (!spec.create && !vfs.exists(this.path)) {
          throw fsError("ENOENT", `ENOENT: no such file or directory, open '${this.path}'`);
        } else if (spec.create && !vfs.exists(this.path)) {
          vfs.writeFileBytes(this.path, new Uint8Array(0));
        }
        this.append = spec.append;
        if (typeof opts.start === "number" && opts.start >= 0) this.position = opts.start;
        else if (spec.append) this.position = vfs.readFileBytes(this.path)?.length ?? 0;
      } catch (e: any) {
        this.failed = e instanceof Error ? e : new Error(String(e));
        this.destroyed = true;
        this.writable = false;
      }
      setTimeout(() => {
        if (this.failed) this.emit("error", this.failed);
        else if (!this.destroyed) this.emit("open", 1);
      }, 0);
    }

    write(chunk: any, encodingOrCb?: any, cb?: any): boolean {
      const callback = typeof encodingOrCb === "function" ? encodingOrCb : cb;
      const encoding = typeof encodingOrCb === "string" ? (encodingOrCb as Encoding) : this.encoding;
      if (this.failed) {
        if (callback) queueMicrotask(() => callback(this.failed));
        return false;
      }
      if (this.destroyed || this.writableEnded) {
        const err = fsError("ERR_STREAM_WRITE_AFTER_END", "write after end");
        if (callback) queueMicrotask(() => callback(err));
        else this.emit("error", err);
        return false;
      }
      try {
        const bytes = toBytes(chunk, encoding);
        const current = vfs.readFileBytes(this.path) ?? new Uint8Array(0);
        const start = this.append ? current.length : this.position;
        const out = new Uint8Array(Math.max(current.length, start + bytes.length));
        out.set(current, 0);
        out.set(bytes, start);
        vfs.writeFileBytes(this.path, out);
        this.position = start + bytes.length;
        this.bytesWritten += bytes.length;
        if (callback) queueMicrotask(() => callback(null));
        return true;
      } catch (e: any) {
        const err = e instanceof Error ? e : new Error(String(e));
        if (callback) queueMicrotask(() => callback(err));
        else this.emit("error", err);
        return false;
      }
    }

    end(chunk?: any, encodingOrCb?: any, cb?: any) {
      let encoding = this.encoding;
      let callback = cb;
      if (typeof chunk === "function") {
        callback = chunk;
        chunk = undefined;
      } else if (typeof encodingOrCb === "function") {
        callback = encodingOrCb;
      } else if (typeof encodingOrCb === "string") {
        encoding = encodingOrCb as Encoding;
      }
      if (chunk !== undefined && chunk !== null) this.write(chunk, encoding);
      if (this.writableEnded) return this;
      this.writableEnded = true;
      this.writableFinished = true;
      this.writable = false;
      queueMicrotask(() => {
        if (this.failed) return;
        if (callback) callback(null);
        this.emit("finish");
        if (!this.closed) {
          this.closed = true;
          this.destroyed = true;
          this.emit("close");
        }
      });
      return this;
    }

    destroy(err?: Error) {
      if (this.destroyed) return this;
      this.destroyed = true;
      this.writable = false;
      if (err) this.emit("error", err);
      if (!this.closed) {
        this.closed = true;
        queueMicrotask(() => this.emit("close"));
      }
      return this;
    }

    cork() {}
    uncork() {}
    setTimeout(_ms: number, cb?: Function) {
      if (cb) queueMicrotask(() => cb());
      return this;
    }
  }

  const sync = {
    existsSync(p: any): boolean {
      return vfs.exists(String(p));
    },
    accessSync(p: any): void {
      if (!vfs.exists(String(p))) throw fsError("ENOENT", `ENOENT: no such file or directory, access '${p}'`);
    },
    openSync(p: any, flags: any = "r", _mode?: any): number {
      const filePath = resolveInput(p);
      const spec = parseOpenFlags(flags);
      const exists = vfs.exists(filePath);
      const isDir = exists && vfs.isDirectory(filePath);
      if (spec.exclusive && exists) {
        throw fsError("EEXIST", `EEXIST: file already exists, open '${filePath}'`);
      }
      if (!exists && !spec.create) {
        throw fsError("ENOENT", `ENOENT: no such file or directory, open '${filePath}'`);
      }
      if (isDir && (spec.write || spec.truncate)) {
        throw fsError("EISDIR", `EISDIR: illegal operation on a directory, open '${filePath}'`);
      }
      if (!exists) {
        vfs.writeFileBytes(filePath, new Uint8Array(0));
      } else if (!isDir && spec.truncate && spec.write) {
        vfs.writeFileBytes(filePath, new Uint8Array(0));
      }
      const fd = nextFd++;
      openFiles.set(fd, { path: filePath, append: spec.append, pos: 0, read: spec.read, write: spec.write });
      return fd;
    },
    closeSync(fd: any): void {
      const key = Number(fd);
      if (!openFiles.has(key)) throw fsError("EBADF", `EBADF: bad file descriptor, close '${fd}'`);
      openFiles.delete(key);
    },
    fsyncSync(fd: any): void {
      entryOf(fd);
    },
    fdatasyncSync(fd: any): void {
      entryOf(fd);
    },
    readSync(fd: any, buffer: any, offset = 0, length?: number, position: number | null = null): number {
      const entry = entryOf(fd);
      if (!entry.read) throw fsError("EBADF", `EBADF: bad file descriptor, read '${entry.path}'`);
      const view = asBytesView(buffer);
      const off = Number(offset) || 0;
      const len = length === undefined ? view.byteLength - off : Number(length);
      if (off < 0 || len < 0 || off + len > view.byteLength) {
        throw fsError("ERR_OUT_OF_RANGE", 'The value of "offset"/"length" is out of range');
      }
      const data = vfs.readFileBytes(entry.path) ?? new Uint8Array(0);
      const start = typeof position === "number" ? position : entry.pos;
      if (start < 0) throw fsError("ERR_OUT_OF_RANGE", 'The value of "position" is out of range');
      const readLen = Math.max(0, Math.min(len, data.length - start));
      if (readLen > 0) view.set(data.subarray(start, start + readLen), off);
      if (typeof position !== "number") entry.pos = start + readLen;
      return readLen;
    },
    writeSync(fd: any, data: any, ...args: any[]): number {
      const entry = entryOf(fd);
      if (!entry.write) throw fsError("EBADF", `EBADF: bad file descriptor, write '${entry.path}'`);
      let bytes: Uint8Array;
      let position: number | null = null;
      if (typeof data === "string") {
        if (typeof args[0] === "number") position = args[0];
        const enc = typeof args[0] === "string" ? args[0] : typeof args[1] === "string" ? args[1] : undefined;
        bytes = toBytes(data, enc as any);
      } else {
        const view = asBytesView(data);
        const offset = typeof args[0] === "number" ? args[0] : 0;
        const length = typeof args[1] === "number" ? args[1] : view.byteLength - offset;
        if (offset < 0 || length < 0 || offset + length > view.byteLength) {
          throw fsError("ERR_OUT_OF_RANGE", 'The value of "offset"/"length" is out of range');
        }
        position = typeof args[2] === "number" ? args[2] : null;
        bytes = view.subarray(offset, offset + length);
      }
      return writeEntryBytes(entry, bytes, position);
    },
    fstatSync(fd: any, options?: any): any {
      return makeStats(vfs, pathOf(fd), { bigint: !!(options && typeof options === "object" && options.bigint) });
    },
    ftruncateSync(fd: any, len = 0): void {
      const entry = entryOf(fd);
      const data = vfs.readFileBytes(entry.path);
      if (!data) throw fsError("ENOENT", `ENOENT: no such file or directory, ftruncate '${entry.path}'`);
      const out = new Uint8Array(Math.max(0, Number(len) || 0));
      out.set(data.subarray(0, Math.min(out.length, data.length)));
      vfs.writeFileBytes(entry.path, out);
    },
    readFileSync(p: any, options?: Options): any {
      const enc = encOf(options);
      const format = (data: Uint8Array) => {
        if (enc === "utf8" || enc === "utf-8") return utf8Decode(data);
        const buf = Buffer.from(data);
        if (enc) return buf.toString(enc as any);
        return buf;
      };
      if (typeof p === "number") {
        const entry = entryOf(p);
        if (!entry.read) throw fsError("EBADF", `EBADF: bad file descriptor, read '${entry.path}'`);
        const data = vfs.readFileBytes(entry.path);
        if (data === null) {
          if (vfs.isDirectory(entry.path)) throw fsError("EISDIR", `EISDIR: illegal operation on a directory, read '${entry.path}'`);
          throw fsError("ENOENT", `ENOENT: no such file or directory, read '${entry.path}'`);
        }
        const start = Math.max(0, Math.min(entry.pos, data.length));
        entry.pos = data.length;
        return format(data.subarray(start));
      }
      const filePath = resolveInput(p);
      if (vfs.isDirectory(filePath)) {
        throw fsError("EISDIR", `EISDIR: illegal operation on a directory, read '${filePath}'`);
      }
      const data = vfs.readFileBytes(filePath);
      if (!data) throw fsError("ENOENT", `ENOENT: no such file or directory, open '${filePath}'`);
      return format(data);
    },
    writeFileSync(p: any, data: any, options?: Options): void {
      if (typeof p === "number") {
        const entry = entryOf(p);
        if (!entry.write) throw fsError("EBADF", `EBADF: bad file descriptor, write '${entry.path}'`);
        const bytes = toBytes(data, options);
        writeEntryBytes(entry, bytes, null);
        return;
      }
      const target = resolveInput(p);
      const flag = options && typeof options === "object" && typeof options.flag === "string" ? options.flag : "w";
      const spec = parseOpenFlags(flag);
      if (!spec.write) throw fsError("EBADF", `EBADF: bad file descriptor, writeFile '${target}'`);
      if (spec.exclusive && vfs.exists(target)) {
        throw fsError("EEXIST", `EEXIST: file already exists, writeFile '${target}'`);
      }
      if (vfs.isDirectory(target)) {
        throw fsError("EISDIR", `EISDIR: illegal operation on a directory, writeFile '${target}'`);
      }
      if (!spec.create && !vfs.exists(target)) {
        throw fsError("ENOENT", `ENOENT: no such file or directory, writeFile '${target}'`);
      }
      const bytes = toBytes(data, options);
      if (spec.append) {
        vfs.appendFileBytes(target, bytes);
      } else if (spec.truncate) {
        vfs.writeFileBytes(target, bytes);
      } else {
        const existing = vfs.readFileBytes(target) ?? new Uint8Array(0);
        const out = new Uint8Array(Math.max(existing.length, bytes.length));
        out.set(existing, 0);
        out.set(bytes, 0);
        vfs.writeFileBytes(target, out);
      }
    },
    appendFileSync(p: any, data: any, options?: Options): void {
      const bytes = toBytes(data, options);
      if (typeof p === "number") {
        const entry = entryOf(p);
        if (!entry.write) throw fsError("EBADF", `EBADF: bad file descriptor, write '${entry.path}'`);
        writeEntryBytes(entry, bytes, null);
        return;
      }
      const target = resolveInput(p);
      const flag = options && typeof options === "object" && typeof options.flag === "string" ? options.flag : "a";
      const spec = parseOpenFlags(flag);
      if (!spec.write) throw fsError("EBADF", `EBADF: bad file descriptor, writeFile '${target}'`);
      if (spec.exclusive && vfs.exists(target)) {
        throw fsError("EEXIST", `EEXIST: file already exists, writeFile '${target}'`);
      }
      if (vfs.isDirectory(target)) {
        throw fsError("EISDIR", `EISDIR: illegal operation on a directory, writeFile '${target}'`);
      }
      if (!spec.create && !vfs.exists(target)) {
        throw fsError("ENOENT", `ENOENT: no such file or directory, writeFile '${target}'`);
      }
      if (spec.append) {
        vfs.appendFileBytes(target, bytes);
      } else if (spec.truncate) {
        vfs.writeFileBytes(target, bytes);
      } else {
        const existing = vfs.readFileBytes(target) ?? new Uint8Array(0);
        const out = new Uint8Array(Math.max(existing.length, bytes.length));
        out.set(existing, 0);
        out.set(bytes, 0);
        vfs.writeFileBytes(target, out);
      }
    },
    copyFileSync(src: any, dest: any, mode?: number): void {
      if ((Number(mode) || 0) & 1 && vfs.exists(String(dest))) {
        throw fsError("EEXIST", `EEXIST: file already exists, copyfile '${src}' -> '${dest}'`);
      }
      vfs.copyFile(String(src), String(dest));
    },
    symlinkSync(target: any, path: any, _type?: any): void {
      vfs.symlink(String(target), String(path));
    },
    readlinkSync(p: any, _options?: any): string {
      return vfs.readlink(pathOf(p));
    },
    linkSync(existingPath: any, newPath: any): void {
      vfs.copyFile(String(existingPath), String(newPath));
    },
    cpSync(src: any, dest: any, options?: any): void {
      const a = resolveInput(src);
      const b = resolveInput(dest);
      const recursive = !!(options && typeof options === "object" && options.recursive);
      if (!vfs.exists(a) && !vfs.isSymbolicLink(a)) throw fsError("ENOENT", `ENOENT: no such file or directory, cp '${src}'`);
      if (vfs.isSymbolicLink(a)) {
        vfs.symlink(vfs.readlink(a), b);
        return;
      }
      if (vfs.isDirectory(a)) {
        if (!recursive) throw fsError("ERR_FS_EISDIR", `ERR_FS_EISDIR: path is a directory, cp '${src}'`);
        vfs.mkdir(b);
        for (const name of vfs.readdir(a)) {
          const childSrc = pathModule.join(a, name);
          const childDst = pathModule.join(b, name);
          const child = (sync as any).cpSync;
          child(childSrc, childDst, options);
        }
        return;
      }
      vfs.copyFile(a, b);
    },
    opendirSync(p: any): any {
      const dirPath = resolveInput(p);
      if (!vfs.exists(dirPath)) throw fsError("ENOENT", `ENOENT: no such file or directory, scandir '${p}'`);
      if (!vfs.isDirectory(dirPath)) throw fsError("ENOTDIR", `ENOTDIR: not a directory, scandir '${p}'`);
      const entries = vfs.readdir(dirPath).map((name) => {
        const full = pathModule.join(dirPath, name);
        return {
          name,
          path: dirPath,
          isFile: () => vfs.exists(full) && !vfs.isDirectory(full),
          isDirectory: () => vfs.isDirectory(full),
          isSymbolicLink: () => false,
        };
      });
      let index = 0;
      const dir: any = {
        path: dirPath,
        closed: false,
        readSync() {
          if (this.closed) throw fsError("ERR_DIR_CLOSED", "Directory handle was closed");
          return index < entries.length ? entries[index++] : null;
        },
        closeSync() {
          this.closed = true;
        },
        close(cb?: Function) {
          this.closed = true;
          if (cb) queueMicrotask(() => cb(null));
        },
        [Symbol.asyncIterator]() {
          return {
            next: async () => {
              if (dir.closed) return { value: undefined, done: true };
              const value = index < entries.length ? entries[index++] : null;
              return value ? { value, done: false } : { value: undefined, done: true };
            },
            return: async () => {
              dir.closed = true;
              return { value: undefined, done: true };
            },
          };
        },
      };
      return dir;
    },
    mkdtempSync(prefix: any): string {
      const base = resolveInput(prefix);
      for (let i = 0; i < 20; i++) {
        let suffix = "";
        for (let j = 0; j < 6; j++) suffix += "abcdefghijklmnopqrstuvwxyz0123456789"[Math.floor(Math.random() * 36)];
        const candidate = base + suffix;
        if (!vfs.exists(candidate)) {
          vfs.mkdir(candidate);
          return candidate;
        }
      }
      throw fsError("EEXIST", `EEXIST: could not create temporary directory under '${prefix}'`);
    },
    watch(p: any, optionsOrListener?: any, maybeListener?: any): any {
      const watchPath = resolveInput(p);
      let options: any = {};
      let listener: any;
      if (typeof optionsOrListener === "function") listener = optionsOrListener;
      else {
        options = optionsOrListener || {};
        listener = maybeListener || null;
      }
      if (!vfs.exists(watchPath)) throw fsError("ENOENT", `ENOENT: no such file or directory, watch '${p}'`);
      const entry: WatchEntry = {
        path: watchPath,
        isDir: vfs.isDirectory(watchPath),
        recursive: !!options.recursive,
        listener: typeof listener === "function" ? listener : null,
        eventListeners: { change: [], error: [] },
        closed: false,
      };
      const watcher: any = {
        close() {
          entry.closed = true;
          vfsWatchers.delete(entry);
        },
        ref() {
          return watcher;
        },
        unref() {
          return watcher;
        },
        on(event: string, fn: Function) {
          if (event === "change") entry.eventListeners.change.push(fn);
          else if (event === "error") entry.eventListeners.error.push(fn);
          return watcher;
        },
        once(event: string, fn: Function) {
          const wrap = (...args: any[]) => {
            watcher.off(event, wrap);
            fn(...args);
          };
          return watcher.on(event, wrap);
        },
        off(event: string, fn: Function) {
          if (event === "change") entry.eventListeners.change = entry.eventListeners.change.filter((f) => f !== fn);
          else if (event === "error") entry.eventListeners.error = entry.eventListeners.error.filter((f) => f !== fn);
          return watcher;
        },
        removeListener(event: string, fn: Function) {
          return watcher.off(event, fn);
        },
        addListener(event: string, fn: Function) {
          return watcher.on(event, fn);
        },
        emit() {
          return false;
        },
      };
      vfsWatchers.add(entry);
      try {
        const signal = options && options.signal;
        if (signal) {
          if (signal.aborted) watcher.close();
          else if (typeof signal.addEventListener === "function") {
            signal.addEventListener("abort", () => watcher.close(), { once: true });
          }
        }
      } catch {
        /* ignore */
      }
      return watcher;
    },
    watchFile(p: any, optionsOrListener?: any, maybeListener?: any): any {
      const watchPath = resolveInput(p);
      const listener = typeof optionsOrListener === "function" ? optionsOrListener : maybeListener;
      if (typeof listener !== "function") throw fsError("ERR_INVALID_ARG_TYPE", "watchFile listener must be a function");
      const entry: WatchFileEntry = { listener, prev: safeStats(watchPath), closed: false };
      let set = fileWatchers.get(watchPath);
      if (!set) {
        set = new Set();
        fileWatchers.set(watchPath, set);
      }
      set.add(entry);
      const watcher: any = {
        close() {
          entry.closed = true;
          const current = fileWatchers.get(watchPath);
          if (current) {
            current.delete(entry);
            if (!current.size) fileWatchers.delete(watchPath);
          }
        },
        ref() {
          return watcher;
        },
        unref() {
          return watcher;
        },
        on() {
          return watcher;
        },
        off() {
          return watcher;
        },
      };
      return watcher;
    },
    unwatchFile(p: any, listener?: Function): void {
      const watchPath = resolveInput(p);
      const set = fileWatchers.get(watchPath);
      if (!set) return;
      for (const entry of Array.from(set)) {
        if (listener && entry.listener !== listener) continue;
        entry.closed = true;
        set.delete(entry);
      }
      if (!set.size) fileWatchers.delete(watchPath);
    },
    renameSync(oldP: any, newP: any): void {
      vfs.rename(String(oldP), String(newP));
    },
    unlinkSync(p: any): void {
      vfs.unlink(String(p));
    },
    rmdirSync(p: any, options?: any): void {
      const recursive = !!(options && typeof options === "object" && options.recursive);
      if (recursive) vfs.rm(resolveInput(p), true, true);
      else vfs.rmdir(resolveInput(p));
    },
    mkdirSync(p: any, options?: any): string | undefined {
      const target = resolveInput(p);
      const recursive = !!(options && typeof options === "object" && options.recursive);
      if (vfs.exists(target)) {
        if (!vfs.isDirectory(target)) throw fsError("EEXIST", `EEXIST: file already exists, mkdir '${target}'`);
        if (!recursive) throw fsError("EEXIST", `EEXIST: file already exists, mkdir '${target}'`);
        return undefined;
      }
      let firstCreated: string | undefined;
      if (!recursive) {
        const parent = pathModule.dirname(target);
        if (parent !== target && parent !== "/" && !vfs.exists(parent)) {
          throw fsError("ENOENT", `ENOENT: no such file or directory, mkdir '${target}'`);
        }
        if (parent !== target && parent !== "/" && !vfs.isDirectory(parent)) {
          throw fsError("ENOTDIR", `ENOTDIR: not a directory, mkdir '${target}'`);
        }
      } else {
        const chain: string[] = [];
        let cur = target;
        while (cur && cur !== "/" && !vfs.exists(cur)) {
          chain.unshift(cur);
          const parent = pathModule.dirname(cur);
          if (parent === cur) break;
          cur = parent;
        }
        if (cur && cur !== "/" && cur !== "." && !vfs.isDirectory(cur)) {
          throw fsError("ENOTDIR", `ENOTDIR: not a directory, mkdir '${target}'`);
        }
        firstCreated = chain[0];
      }
      vfs.mkdir(target);
      return recursive ? firstCreated : undefined;
    },
    readdirSync(p: any, options?: Options): any {
      const base = resolveInput(p);
      const recursive = !!(options && typeof options === "object" && (options as any).recursive);
      const withFileTypes = !!(options && typeof options === "object" && (options as any).withFileTypes);
      const out: any[] = [];
      const makeDirent = (name: string, full: string, parentPath: string) => ({
        name,
        parentPath,
        path: parentPath,
        isFile: () => vfs.exists(full) && !vfs.isDirectory(full),
        isDirectory: () => vfs.isDirectory(full),
        isSymbolicLink: () => false,
      });
      const walk = (dir: string, prefix: string) => {
        for (const name of vfs.readdir(dir)) {
          const full = pathModule.join(dir, name);
          const rel = prefix ? prefix + "/" + name : name;
          if (withFileTypes) out.push(makeDirent(rel, full, base));
          else out.push(rel);
          if (recursive && vfs.isDirectory(full) && !vfs.isSymbolicLink(full)) walk(full, rel);
        }
      };
      walk(base, "");
      return out;
    },
    rmSync(p: any, options?: any): void {
      const recursive = !!(options && typeof options === "object" && options.recursive);
      const force = !!(options && typeof options === "object" && options.force);
      vfs.rm(String(p), recursive, force);
    },
    statSync(p: any, options?: any): any {
      return makeStats(vfs, pathOf(p), { bigint: !!(options && typeof options === "object" && options.bigint) });
    },
    lstatSync(p: any, options?: any): any {
      return makeStats(vfs, pathOf(p), {
        lstat: true,
        bigint: !!(options && typeof options === "object" && options.bigint),
      });
    },
    realpathSync(p: any): string {
      return vfs.realpath(pathOf(p));
    },
    chmodSync(p: any, mode: any): void {
      vfs.chmod(pathOf(p), Number(mode) || 0);
    },
    utimesSync(p: any, _atime: any, mtime: any): void {
      const ms = toTimeMs(mtime);
      if (!Number.isFinite(ms)) throw fsError("ERR_INVALID_ARG_VALUE", "Invalid mtime for utimes");
      vfs.setMtime(pathOf(p), ms);
    },
    truncateSync(p: any, len = 0): void {
      const data = vfs.readFileBytes(String(p));
      if (!data) throw fsError("ENOENT", `ENOENT: no such file or directory, truncate '${p}'`);
      const out = new Uint8Array(Math.max(0, Number(len) || 0));
      out.set(data.subarray(0, Math.min(out.length, data.length)));
      vfs.writeFileBytes(String(p), out);
    },
    createReadStream(p: any, options?: any): any {
      const target = typeof p === "number" ? pathOf(p) : String(p);
      return new MemoryReadStream(target, options);
    },
    createWriteStream(p: any, options?: any): any {
      const target = typeof p === "number" ? pathOf(p) : String(p);
      return new MemoryWriteStream(target, options);
    },
  };

  function callbackify<A extends any[], R>(fn: (...args: A) => R): any {
    return (...args: any[]) => {
      const cb = typeof args[args.length - 1] === "function" ? args.pop() : null;
      if (!cb) return fn(...(args as A));
      try {
        const res = fn(...(args as A));
        queueMicrotask(() => cb(null, res));
      } catch (e) {
        queueMicrotask(() => cb(e));
      }
    };
  }

  class FileHandle {
    closed = false;
    constructor(
      public fd: number,
      public filePath: string
    ) {}
    private check() {
      if (this.closed) throw fsError("EBADF", `EBADF: bad file descriptor, '${this.fd}'`);
    }
    async read(buffer: any, offsetOrOptions?: any, length?: number, position: number | null = null) {
      this.check();
      let offset: number;
      let len: number | undefined;
      let pos: number | null = position;
      if (offsetOrOptions && typeof offsetOrOptions === "object") {
        offset = Number((offsetOrOptions as any).offset) || 0;
        len = (offsetOrOptions as any).length;
        pos = typeof (offsetOrOptions as any).position === "number" ? (offsetOrOptions as any).position : null;
      } else {
        offset = Number(offsetOrOptions) || 0;
        len = length;
      }
      const bytesRead = sync.readSync(this.fd, buffer, offset, len, pos);
      return { bytesRead, buffer };
    }
    async readFile(options?: Options) {
      this.check();
      return sync.readFileSync(this.fd, options);
    }
    async write(data: any, ...args: any[]) {
      this.check();
      const bytesWritten = (sync.writeSync as any)(this.fd, data, ...args);
      return { bytesWritten, buffer: data };
    }
    async writeFile(data: any, options?: Options) {
      this.check();
      sync.writeFileSync(this.fd, data, options);
    }
    async appendFile(data: any, options?: Options) {
      this.check();
      sync.appendFileSync(this.fd, data, options);
    }
    async stat() {
      this.check();
      return sync.fstatSync(this.fd);
    }
    async truncate(len = 0) {
      this.check();
      sync.ftruncateSync(this.fd, len);
    }
    async sync() {
      this.check();
      sync.fsyncSync(this.fd);
    }
    async datasync() {
      this.check();
      sync.fdatasyncSync(this.fd);
    }
    async close() {
      if (this.closed) return;
      this.closed = true;
      sync.closeSync(this.fd);
    }
    createReadStream(options?: any) {
      const target = this.filePath || pathOf(this.fd);
      return new MemoryReadStream(target, options);
    }
    createWriteStream(options?: any) {
      const target = this.filePath || pathOf(this.fd);
      const entry = openFiles.get(this.fd);
      const opts = typeof options === "string" ? { encoding: options } : { ...(options || {}) };
      return new MemoryWriteStream(target, {
        ...opts,
        flags: opts.flags || (entry && entry.append ? "a" : "r+"),
      });
    }
  }

  const promises: Record<string, any> = {};
  for (const key of Object.keys(sync)) {
    if (!key.endsWith("Sync")) continue;
    const fn = (sync as any)[key];
    promises[key.replace(/Sync$/, "")] = (...args: any[]) =>
      new Promise((resolve, reject) => {
        queueMicrotask(() => {
          try {
            resolve(fn(...args));
          } catch (e) {
            reject(e);
          }
        });
      });
  }
  promises.open = async (p: any, flags: any = "r", mode?: any) => new FileHandle(sync.openSync(p, flags, mode), String(p));
  promises.watch = async function* (p: any, options?: any) {
    const watcher = sync.watch(p, options, undefined) as any;
    const signal = options && options.signal;
    const queue: { eventType: string; filename: string | null }[] = [];
    let notify: (() => void) | null = null;
    let closed = false;
    const finish = () => {
      if (closed) return;
      closed = true;
      try {
        watcher.close();
      } catch {
        /* ignore */
      }
      try {
        signal?.removeEventListener?.("abort", finish);
      } catch {
        /* ignore */
      }
      notify?.();
    };
    watcher.on("change", (eventType: string, filename: string | null) => {
      queue.push({ eventType, filename });
      notify?.();
    });
    if (signal) {
      if (signal.aborted) finish();
      else signal.addEventListener?.("abort", finish);
    }
    try {
      while (!closed) {
        if (queue.length) {
          const next = queue.shift()!;
          yield { eventType: next.eventType, filename: next.filename ?? "" };
          continue;
        }
        await new Promise<void>((resolve) => {
          notify = () => {
            notify = null;
            resolve();
          };
          if (closed) {
            notify = null;
            resolve();
          }
        });
      }
    } finally {
      finish();
    }
  };

  function readCallback(p: any, buffer: any, ...rest: any[]) {
    const cb = typeof rest[rest.length - 1] === "function" ? rest.pop() : null;
    try {
      let bytesRead: number;
      if (rest.length === 1 && rest[0] && typeof rest[0] === "object") {
        const o = rest[0];
        const offset = Number(o.offset) || 0;
        const length = o.length === undefined ? asBytesView(buffer).byteLength - offset : o.length;
        bytesRead = sync.readSync(p, buffer, offset, length, typeof o.position === "number" ? o.position : null);
      } else {
        bytesRead = sync.readSync(p, buffer, rest[0], rest[1], typeof rest[2] === "number" ? rest[2] : null);
      }
      if (cb) queueMicrotask(() => cb(null, bytesRead, buffer));
      return bytesRead;
    } catch (e) {
      if (cb) queueMicrotask(() => cb(e));
      else throw e;
    }
  }

  function writeCallback(p: any, data: any, ...rest: any[]) {
    const cb = typeof rest[rest.length - 1] === "function" ? rest.pop() : null;
    try {
      const bytesWritten = (sync.writeSync as any)(p, data, ...rest.filter((a) => a !== undefined));
      if (cb) queueMicrotask(() => cb(null, bytesWritten, data));
      return bytesWritten;
    } catch (e) {
      if (cb) queueMicrotask(() => cb(e));
      else throw e;
    }
  }

  const fs: Record<string, any> = {
    ...sync,
    promises,
    constants: { F_OK: 0, R_OK: 4, W_OK: 2, X_OK: 1, COPYFILE_EXCL: 1 },
    readFile: callbackify(sync.readFileSync),
    writeFile: callbackify(sync.writeFileSync),
    appendFile: callbackify(sync.appendFileSync),
    copyFile: callbackify(sync.copyFileSync),
    cp: callbackify(sync.cpSync),
    opendir: callbackify(sync.opendirSync),
    mkdtemp: callbackify(sync.mkdtempSync),
    symlink: callbackify(sync.symlinkSync),
    readlink: callbackify(sync.readlinkSync),
    link: callbackify(sync.linkSync),
    chmod: callbackify(sync.chmodSync),
    rename: callbackify(sync.renameSync),
    unlink: callbackify(sync.unlinkSync),
    rmdir: callbackify(sync.rmdirSync),
    rm: callbackify(sync.rmSync),
    mkdir: callbackify(sync.mkdirSync),
    readdir: callbackify(sync.readdirSync),
    stat: callbackify(sync.statSync),
    lstat: callbackify(sync.lstatSync),
    fstat: callbackify(sync.fstatSync),
    realpath: callbackify(sync.realpathSync),
    open: callbackify(sync.openSync),
    close: callbackify(sync.closeSync),
    fsync: callbackify(sync.fsyncSync),
    fdatasync: callbackify(sync.fdatasyncSync),
    read: readCallback,
    write: writeCallback,
    truncate: callbackify(sync.truncateSync),
    ftruncate: callbackify(sync.ftruncateSync),
    utimes: callbackify(sync.utimesSync),
    access(p: any, mode?: any, cb?: any) {
      const callback = typeof mode === "function" ? mode : cb;
      try {
        sync.accessSync(p);
        if (callback) queueMicrotask(() => callback(null));
      } catch (e) {
        if (callback) queueMicrotask(() => callback(e));
      }
    },
    exists(p: any, cb: (exists: boolean) => void) {
      queueMicrotask(() => cb(sync.existsSync(p)));
    },
  };
  fs.realpathSync.native = sync.realpathSync;
  fs.realpath.native = callbackify(sync.realpathSync);
  return fs;
}
