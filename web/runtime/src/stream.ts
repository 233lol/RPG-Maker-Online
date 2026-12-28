// Minimal Node.js "stream" shim for plugins that require("stream").
import { NodeStringDecoder } from "./nw_shims";

type Listener = (...args: any[]) => void;

class Emitter {
  private listeners = new Map<string, Listener[]>();
  on(event: string, fn: Listener) {
    const arr = this.listeners.get(event) || [];
    arr.push(fn);
    this.listeners.set(event, arr);
    return this;
  }
  addListener(event: string, fn: Listener) {
    return this.on(event, fn);
  }
  once(event: string, fn: Listener) {
    const wrap = (...args: any[]) => {
      this.off(event, wrap);
      fn(...args);
    };
    return this.on(event, wrap);
  }
  prependListener(event: string, fn: Listener) {
    const arr = this.listeners.get(event) || [];
    arr.unshift(fn);
    this.listeners.set(event, arr);
    return this;
  }
  off(event: string, fn: Listener) {
    const arr = this.listeners.get(event) || [];
    this.listeners.set(
      event,
      arr.filter((f) => f !== fn)
    );
    return this;
  }
  removeListener(event: string, fn: Listener) {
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
  eventNames() {
    return Array.from(this.listeners.keys());
  }
  setMaxListeners() {
    return this;
  }
  getMaxListeners() {
    return 0;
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

function toChunk(chunk: any, _encoding?: string): any {
  if (chunk === null || chunk === undefined) return null;
  if (typeof chunk === "string") return chunk;
  return chunk;
}

export class Stream extends Emitter {
  readable = false;
  writable = false;
  destroyed = false;
  pipe<T extends any>(dest: T, _options?: any): T {
    const d: any = dest;
    this.on("data", (chunk: any) => d.write?.(chunk));
    this.on("end", () => d.end?.());
    if (d && typeof d.on === "function") {
      d.on("error", (err: Error) => this.destroy(err));
    }
    return dest;
  }
  destroy(err?: Error) {
    if (this.destroyed) return this;
    this.destroyed = true;
    if (err) this.emit("error", err);
    queueMicrotask(() => this.emit("close"));
    return this;
  }
}

export class Readable extends Stream {
  readable = true;
  readableEnded = false;
  private buffer: any[] = [];
  private flowing = false;
  private paused = false;
  private ended = false;
  private encoding: string | null = null;
  private decoder: NodeStringDecoder | null = null;
  private needRead = false;

  constructor(options?: any) {
    super();
    if (typeof options === "function") this._read = options;
    else if (options && typeof options.read === "function") this._read = options.read;
  }

  _read(_size?: number) {}

  setEncoding(enc: string) {
    this.encoding = enc;
    this.decoder = new NodeStringDecoder(enc);
    return this;
  }

  on(event: string, fn: Listener) {
    super.on(event, fn);
    if (event === "data") {
      this.flowing = true;
      queueMicrotask(() => this.pump());
    }
    return this;
  }

  push(chunk: any): boolean {
    if (this.destroyed) return false;
    if (chunk === null) {
      if (this.decoder) {
        const tail = this.decoder.end();
        if (tail) this.buffer.push(tail);
      }
      this.ended = true;
      this.pump();
      return false;
    }
    let data = chunk;
    if (this.encoding && chunk instanceof Uint8Array) {
      if (this.decoder) data = this.decoder.write(chunk);
      else {
        const { Buffer } = requireBuffer();
        data = Buffer.from(chunk).toString(this.encoding as any);
      }
    }
    this.buffer.push(data);
    if (this.flowing) this.pump();
    return true;
  }

  unshift(chunk: any) {
    this.buffer.unshift(chunk);
    if (this.flowing) this.pump();
    return true;
  }

  read(): any {
    if (this.buffer.length === 0 && !this.ended) {
      if (!this.needRead) {
        this.needRead = true;
        try {
          this._read();
        } finally {
          this.needRead = false;
        }
      }
    }
    return this.buffer.length ? this.buffer.shift() : null;
  }

  pause() {
    this.paused = true;
    this.flowing = false;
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

  private pump() {
    if (this.paused || this.destroyed) return;
    if (this.buffer.length === 0 && !this.ended && this.flowing) {
      if (!this.needRead) {
        this.needRead = true;
        try {
          const ret: any = (this._read as any)();
          if (ret && typeof ret.then === "function") ret.finally(() => (this.needRead = false));
          else this.needRead = false;
        } catch (e) {
          this.needRead = false;
          this.destroy(e as Error);
          return;
        }
      }
    }
    while (this.flowing && !this.paused && this.buffer.length > 0) {
      const chunk = this.buffer.shift();
      this.emit("data", chunk);
    }
    if (this.ended && this.buffer.length === 0 && !this.readableEnded) {
      this.readableEnded = true;
      this.emit("end");
      this.emit("close");
    }
  }

  [Symbol.asyncIterator]() {
    const queue: any[] = [];
    const waiters: ((v: IteratorResult<any>) => void)[] = [];
    let done = this.readableEnded;
    const finish = () => {
      done = true;
      while (waiters.length) waiters.shift()!({ value: undefined, done: true });
    };
    this.on("end", finish);
    this.on("error", finish);
    this.on("data", (chunk: any) => {
      const w = waiters.shift();
      if (w) w({ value: chunk, done: false });
      else queue.push(chunk);
    });
    return {
      next: () =>
        new Promise<IteratorResult<any>>((resolve) => {
          if (queue.length) resolve({ value: queue.shift(), done: false });
          else if (done) resolve({ value: undefined, done: true });
          else waiters.push(resolve);
        }),
      return: async () => {
        this.destroy();
        return { value: undefined, done: true };
      },
    };
  }

  static from(source: any, options?: any) {
    const r = new Readable(options);
    const pushNext = (it: Iterator<any> | AsyncIterator<any>) => {
      const step = (it as any).next();
      if (step && typeof step.then === "function") {
        step.then(
          (res: IteratorResult<any>) => {
            if (res.done) r.push(null);
            else {
              r.push(res.value);
              pushNext(it);
            }
          },
          (err: any) => r.destroy(err instanceof Error ? err : new Error(String(err)))
        );
      } else {
        if (step.done) r.push(null);
        else {
          r.push(step.value);
          pushNext(it);
        }
      }
    };
    if (source && typeof source[Symbol.asyncIterator] === "function") pushNext(source[Symbol.asyncIterator]());
    else if (source && typeof source[Symbol.iterator] === "function") pushNext(source[Symbol.iterator]());
    else if (source && typeof source === "object") {
      const it = Object.keys(source)[Symbol.iterator]?.();
      if (it) pushNext(it);
    }
    return r;
  }
}

function requireBuffer(): { Buffer: any } {
  const g: any = globalThis as any;
  return { Buffer: g.Buffer };
}

export class Writable extends Stream {
  writable = true;
  writableEnded = false;
  writableFinished = false;
  private pending = 0;
  private corked = false;
  private corkQueue: (() => void)[] = [];

  constructor(options?: any) {
    super();
    if (typeof options === "function") this._write = options;
    else if (options && typeof options.write === "function") this._write = options.write;
  }

  _write(chunk: any, _encoding: string, callback: (err?: Error | null) => void) {
    callback(null);
  }

  _final(callback: (err?: Error | null) => void) {
    callback(null);
  }

  cork() {
    this.corked = true;
  }

  uncork() {
    this.corked = false;
    const q = this.corkQueue.splice(0);
    for (const fn of q) fn();
  }

  write(chunk: any, encodingOrCb?: any, cb?: any): boolean {
    const callback = typeof encodingOrCb === "function" ? encodingOrCb : cb;
    const encoding = typeof encodingOrCb === "string" ? encodingOrCb : "utf8";
    if (this.writableEnded || this.destroyed) {
      const err = new Error("write after end");
      if (callback) queueMicrotask(() => callback(err));
      else this.emit("error", err);
      return false;
    }
    const data = toChunk(chunk, encoding);
    if (data === null) {
      if (callback) queueMicrotask(() => callback(null));
      return true;
    }
    this.pending++;
    const done = (err?: Error | null) => {
      this.pending--;
      if (callback) callback(err ?? null);
      if (err) this.destroy(err);
      else this.emit("drain");
      this.maybeFinish();
    };
    const run = () => {
      try {
        this._write(data, encoding, done);
      } catch (e) {
        done(e as Error);
      }
    };
    if (this.corked) this.corkQueue.push(run);
    else run();
    return true;
  }

  end(chunk?: any, encodingOrCb?: any, cb?: any) {
    let encoding = "utf8";
    let callback = cb;
    if (typeof chunk === "function") {
      callback = chunk;
      chunk = undefined;
    } else if (typeof encodingOrCb === "function") {
      callback = encodingOrCb;
    } else if (typeof encodingOrCb === "string") {
      encoding = encodingOrCb;
    }
    if (chunk !== undefined && chunk !== null) this.write(chunk, encoding);
    if (this.writableEnded) return this;
    this.writableEnded = true;
    if (callback) queueMicrotask(() => callback(null));
    this.uncorkIfNeeded();
    this.maybeFinish();
    return this;
  }

  private uncorkIfNeeded() {
    if (this.corked) this.uncork();
  }

  private maybeFinish() {
    if (!this.writableEnded || this.writableFinished || this.pending > 0) return;
    this._final((err) => {
      if (err) {
        this.destroy(err);
        return;
      }
      this.writableFinished = true;
      this.emit("finish");
      this.emit("close");
    });
  }
}

export class Duplex extends Readable {
  writable = true;
  writableEnded = false;
  writableFinished = false;
  private pending = 0;
  private corked = false;
  private corkQueue: (() => void)[] = [];

  constructor(options?: any) {
    super(options);
    if (options && typeof options.write === "function") this._write = options.write;
    if (options && typeof options.final === "function") this._final = options.final;
  }

  _write(_chunk: any, _encoding: string, callback: (err?: Error | null) => void) {
    callback(null);
  }

  _final(callback: (err?: Error | null) => void) {
    callback(null);
  }

  cork() {
    this.corked = true;
  }

  uncork() {
    this.corked = false;
    for (const fn of this.corkQueue.splice(0)) fn();
  }

  write(chunk: any, encodingOrCb?: any, cb?: any): boolean {
    const callback = typeof encodingOrCb === "function" ? encodingOrCb : cb;
    const encoding = typeof encodingOrCb === "string" ? encodingOrCb : "utf8";
    if (this.writableEnded || this.destroyed) {
      const err = new Error("write after end");
      if (callback) queueMicrotask(() => callback(err));
      else this.emit("error", err);
      return false;
    }
    const data = toChunk(chunk, encoding);
    if (data === null) {
      if (callback) queueMicrotask(() => callback(null));
      return true;
    }
    this.pending++;
    const done = (err?: Error | null) => {
      this.pending--;
      if (callback) callback(err ?? null);
      if (err) this.destroy(err);
      else this.emit("drain");
      this.maybeFinish();
    };
    const run = () => {
      try {
        this._write(data, encoding, done);
      } catch (e) {
        done(e as Error);
      }
    };
    if (this.corked) this.corkQueue.push(run);
    else run();
    return true;
  }

  end(chunk?: any, encodingOrCb?: any, cb?: any) {
    let encoding = "utf8";
    let callback = cb;
    if (typeof chunk === "function") {
      callback = chunk;
      chunk = undefined;
    } else if (typeof encodingOrCb === "function") {
      callback = encodingOrCb;
    } else if (typeof encodingOrCb === "string") {
      encoding = encodingOrCb;
    }
    if (chunk !== undefined && chunk !== null) this.write(chunk, encoding);
    if (this.writableEnded) return this;
    this.writableEnded = true;
    if (callback) queueMicrotask(() => callback(null));
    if (this.corked) this.uncork();
    this.maybeFinish();
    return this;
  }

  private maybeFinish() {
    if (!this.writableEnded || this.writableFinished || this.pending > 0) return;
    this._final((err) => {
      if (err) {
        this.destroy(err);
        return;
      }
      this.writableFinished = true;
      this.emit("finish");
      this.emit("close");
    });
  }
}

export class Transform extends Duplex {
  constructor(options?: any) {
    super(options);
    if (options && typeof options.transform === "function") this._transform = options.transform;
    if (options && typeof options.flush === "function") this._flush = options.flush;
  }

  _transform(chunk: any, _encoding: string, callback: (err?: Error | null, data?: any) => void) {
    callback(null, chunk);
  }

  _flush(callback: (err?: Error | null, data?: any) => void) {
    callback(null);
  }

  _write(chunk: any, encoding: string, callback: (err?: Error | null) => void) {
    try {
      this._transform(chunk, encoding, (err, data) => {
        if (err) {
          callback(err);
          return;
        }
        if (data !== undefined && data !== null) this.push(data);
        callback(null);
      });
    } catch (e) {
      callback(e as Error);
    }
  }

  _final(callback: (err?: Error | null) => void) {
    try {
      this._flush((err, data) => {
        if (err) {
          callback(err);
          return;
        }
        if (data !== undefined && data !== null) this.push(data);
        this.push(null);
        callback(null);
      });
    } catch (e) {
      callback(e as Error);
    }
  }
}

export class PassThrough extends Transform {}

export function finished(stream: any, callback: (err?: Error | null) => void) {
  let done = false;
  let ended = false;
  const finish = (err?: Error | null) => {
    if (done) return;
    done = true;
    callback(err ?? null);
  };
  if (!stream || typeof stream.on !== "function") {
    queueMicrotask(() => finish(null));
    return () => {};
  }
  const onEnd = () => {
    ended = true;
    finish(null);
  };
  stream.on("error", (err: Error) => finish(err));
  stream.on("finish", onEnd);
  stream.on("end", onEnd);
  stream.on("close", () => {
    if (ended) finish(null);
    else {
      const err = new Error("Premature close") as Error & { code?: string };
      err.code = "ERR_STREAM_PREMATURE_CLOSE";
      finish(err);
    }
  });
  return () => {
    done = true;
  };
}

export function pipeline(...args: any[]) {
  const callback = typeof args[args.length - 1] === "function" ? args.pop() : null;
  const streams = args.filter(Boolean);
  const promise = new Promise<void>((resolve, reject) => {
    let settled = false;
    const cleanups: Array<() => void> = [];
    const finish = (err?: Error | null) => {
      if (settled) return;
      settled = true;
      for (const cleanup of cleanups.splice(0)) {
        try {
          cleanup();
        } catch {
          /* ignore */
        }
      }
      if (err) {
        for (const s of streams) {
          if (s && typeof s.destroy === "function" && !s.destroyed) {
            try {
              s.destroy(err);
            } catch {
              /* ignore */
            }
          }
        }
      }
      if (callback) callback(err ?? null);
      if (!callback) {
        if (err) reject(err);
        else resolve();
      } else resolve();
    };
    if (!streams.length) {
      queueMicrotask(() => finish(null));
      return;
    }
    for (const s of streams) {
      if (!s || typeof s.on !== "function") continue;
      const onErr = (err: Error) => finish(err);
      s.on("error", onErr);
      cleanups.push(() => {
        if (typeof s.off === "function") s.off("error", onErr);
        else if (typeof s.removeListener === "function") s.removeListener("error", onErr);
      });
    }
    for (let i = 0; i < streams.length - 1; i++) {
      const src = streams[i];
      const dest = streams[i + 1];
      if (src && typeof src.pipe === "function") src.pipe(dest);
    }
    const last = streams[streams.length - 1];
    cleanups.push(
      finished(last, (err) => {
        finish(err);
      })
    );
  });
  return callback ? undefined : promise;
}

export const promises = { finished, pipeline };
