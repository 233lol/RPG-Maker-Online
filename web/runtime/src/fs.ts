import { Buffer } from "buffer";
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

function makeStats(vfs: VirtualFS, p: string) {
  const s = vfs.stat(p);
  const now = new Date();
  const d = new Date(s.mtimeMs);
  return {
    dev: 0, ino: 0, mode: s.mode, nlink: 1, uid: 0, gid: 0, rdev: 0, blksize: 4096, blocks: 0,
    size: s.size, atimeMs: s.mtimeMs, mtimeMs: s.mtimeMs, ctimeMs: s.mtimeMs, birthtimeMs: s.mtimeMs,
    atime: d, mtime: d, ctime: d, birthtime: d,
    isFile: () => s.isFile(), isDirectory: () => s.isDirectory(), isSymbolicLink: () => false,
    isBlockDevice: () => false, isCharacterDevice: () => false, isFIFO: () => false, isSocket: () => false,
    toJSON() { return this; },
  };
}

export function createFS(vfs: VirtualFS, warn: (msg: string) => void) {
  const sync = {
    existsSync(p: any): boolean {
      return vfs.exists(String(p));
    },
    accessSync(p: any): void {
      if (!vfs.exists(String(p))) throw fsError("ENOENT", `ENOENT: no such file or directory, access '${p}'`);
    },
    readFileSync(p: any, options?: Options): any {
      const data = vfs.readFileBytes(String(p));
      if (!data) throw fsError("ENOENT", `ENOENT: no such file or directory, open '${p}'`);
      const enc = encOf(options);
      const buf = Buffer.from(data);
      if (enc) return buf.toString(enc as any);
      return buf;
    },
    writeFileSync(p: any, data: any, options?: Options): void {
      vfs.writeFileBytes(String(p), toBytes(data, options));
    },
    appendFileSync(p: any, data: any, options?: Options): void {
      vfs.appendFileBytes(String(p), toBytes(data, options));
    },
    copyFileSync(src: any, dest: any): void {
      vfs.copyFile(String(src), String(dest));
    },
    renameSync(oldP: any, newP: any): void {
      vfs.rename(String(oldP), String(newP));
    },
    unlinkSync(p: any): void {
      vfs.unlink(String(p));
    },
    rmdirSync(p: any): void {
      vfs.rmdir(String(p));
    },
    mkdirSync(p: any, options?: any): string | undefined {
      vfs.mkdir(String(p));
      return options && options.recursive ? String(p) : undefined;
    },
    readdirSync(p: any, options?: Options): any {
      const names = vfs.readdir(String(p));
      if (options && typeof options === "object" && (options as any).withFileTypes) {
        return names.map((name) => {
          const full = String(p).replace(/[\\/]+$/, "") + "/" + name;
          return {
            name,
            isFile: () => vfs.exists(full) && !vfs.isDirectory(full),
            isDirectory: () => vfs.isDirectory(full),
            isSymbolicLink: () => false,
          };
        });
      }
      return names;
    },
    statSync(p: any): any {
      return makeStats(vfs, String(p));
    },
    lstatSync(p: any): any {
      return makeStats(vfs, String(p));
    },
    realpathSync(p: any): string {
      const s = String(p);
      if (s.startsWith("/")) return s;
      return vfs.root + "/" + s;
    },
    chmodSync(): void {
      /* no-op */
    },
    utimesSync(): void {
      /* no-op */
    },
    truncateSync(p: any, len = 0): void {
      const data = vfs.readFileBytes(String(p));
      if (!data) throw fsError("ENOENT", `ENOENT: no such file or directory, truncate '${p}'`);
      const out = new Uint8Array(Math.max(0, Number(len) || 0));
      out.set(data.subarray(0, Math.min(out.length, data.length)));
      vfs.writeFileBytes(String(p), out);
    },
    createReadStream(p: any): any {
      warn(`fs.createReadStream is not supported in browser runtime: ${p}`);
      throw fsError("ENOSYS", "createReadStream is not supported");
    },
    createWriteStream(p: any): any {
      warn(`fs.createWriteStream is not supported in browser runtime: ${p}`);
      throw fsError("ENOSYS", "createWriteStream is not supported");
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

  const promises: Record<string, any> = {};
  for (const key of Object.keys(sync)) {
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

  const fs: Record<string, any> = {
    ...sync,
    promises,
    constants: { F_OK: 0, R_OK: 4, W_OK: 2, X_OK: 1, COPYFILE_EXCL: 1 },
    readFile: callbackify(sync.readFileSync),
    writeFile: callbackify(sync.writeFileSync),
    appendFile: callbackify(sync.appendFileSync),
    copyFile: callbackify(sync.copyFileSync),
    rename: callbackify(sync.renameSync),
    unlink: callbackify(sync.unlinkSync),
    rmdir: callbackify(sync.rmdirSync),
    mkdir: callbackify(sync.mkdirSync),
    readdir: callbackify(sync.readdirSync),
    stat: callbackify(sync.statSync),
    lstat: callbackify(sync.lstatSync),
    realpath: callbackify(sync.realpathSync),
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
