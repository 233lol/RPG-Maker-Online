import * as path from "./path";

export interface InitialFile {
  name: string;
  bytes: Uint8Array;
  version: number;
}

export type AssetLoader = (relUrlPath: string) => Uint8Array | null;

interface StatInfo {
  isDirectory(): boolean;
  isFile(): boolean;
  isSymbolicLink(): boolean;
  size: number;
  mtimeMs: number;
  mode: number;
}

function fsError(code: string, message: string): Error {
  const e = new Error(message) as Error & { code?: string };
  e.code = code;
  return e;
}

function statFile(size: number): StatInfo {
  const t = Date.now();
  return {
    isDirectory: () => false,
    isFile: () => true,
    isSymbolicLink: () => false,
    size,
    mtimeMs: t,
    mode: 0o100644,
  };
}

function statDir(): StatInfo {
  return {
    isDirectory: () => true,
    isFile: () => false,
    isSymbolicLink: () => false,
    size: 0,
    mtimeMs: Date.now(),
    mode: 0o040755,
  };
}

/**
 * VirtualFS keeps all writes under <webroot>/save in memory (and later in the
 * server database). Everything else is scratch space or read-only game assets.
 */
export class VirtualFS {
  readonly root: string;
  readonly webroot: string;
  readonly saveDir: string;
  readonly files = new Map<string, Uint8Array>();
  private scratch = new Map<string, Uint8Array>();
  private scratchDirs = new Set<string>();
  private assetCache = new Map<string, Uint8Array>();
  private loader: AssetLoader;

  // Called for every persisted save-directory mutation (name relative to saveDir).
  onLocalChange: (name: string) => void = () => {};
  onWarn: (message: string) => void = () => {};

  constructor(root: string, webroot: string, initial: InitialFile[], loader: AssetLoader) {
    this.root = path.normalize(root);
    this.webroot = path.normalize(webroot);
    this.saveDir = path.join(this.webroot, "save");
    this.loader = loader;
    for (const f of initial) {
      this.files.set(f.name, f.bytes);
    }
    this.scratchDirs.add("/");
    this.scratchDirs.add(this.root);
    this.scratchDirs.add(this.webroot);
    this.scratchDirs.add(this.saveDir);
  }

  /** Returns the flat save file name if p points directly inside the save directory. */
  saveNameOf(p: string): string | null {
    const n = path.normalize(p);
    if (!n.startsWith(this.saveDir + "/")) return null;
    const rel = n.slice(this.saveDir.length + 1);
    if (!rel || rel.includes("/")) return null;
    return rel;
  }

  isSaveDir(p: string): boolean {
    return path.normalize(p) === this.saveDir;
  }

  private webRelOf(p: string): string | null {
    const n = path.normalize(p);
    if (n === this.webroot) return "";
    if (n.startsWith(this.webroot + "/")) return n.slice(this.webroot.length + 1);
    return null;
  }

  private loadAsset(p: string): Uint8Array | null {
    const rel = this.webRelOf(p);
    if (rel === null || rel === "") return null;
    if (this.assetCache.has(rel)) return this.assetCache.get(rel)!;
    let data: Uint8Array | null = null;
    try {
      data = this.loader(rel);
    } catch {
      data = null;
    }
    if (data) this.assetCache.set(rel, data);
    return data;
  }

  readFileBytes(p: string): Uint8Array | null {
    const n = path.normalize(p);
    const name = this.saveNameOf(n);
    if (name) return this.files.get(name) ?? null;
    if (this.scratch.has(n)) return this.scratch.get(n)!;
    return this.loadAsset(n);
  }

  readFileString(p: string): string | null {
    const n = path.normalize(p);
    const name = this.saveNameOf(n);
    let data: Uint8Array | undefined;
    if (name) data = this.files.get(name);
    else if (this.scratch.has(n)) data = this.scratch.get(n);
    else data = this.loadAsset(n) ?? undefined;
    if (!data) return null;
    return new TextDecoder("utf-8").decode(data);
  }

  writeFileBytes(p: string, bytes: Uint8Array): void {
    const n = path.normalize(p);
    const name = this.saveNameOf(n);
    if (name) {
      this.files.set(name, bytes);
      this.onLocalChange(name);
      return;
    }
    const rel = this.webRelOf(n);
    if (rel !== null) {
      // Writing into game/webroot outside save is never written to disk.
      this.scratch.set(n, bytes);
      this.scratchDirs.add(path.dirname(n));
      return;
    }
    this.scratch.set(n, bytes);
    this.ensureScratchParent(n);
  }

  appendFileBytes(p: string, extra: Uint8Array): void {
    const old = this.readFileBytes(p) ?? new Uint8Array(0);
    const merged = new Uint8Array(old.length + extra.length);
    merged.set(old, 0);
    merged.set(extra, old.length);
    this.writeFileBytes(p, merged);
  }

  /** Used by journal recovery; does not fire change notifications. */
  setLocalFile(name: string, bytes: Uint8Array): void {
    this.files.set(name, bytes);
  }

  deleteLocalFile(name: string): void {
    this.files.delete(name);
  }

  unlink(p: string): void {
    const n = path.normalize(p);
    const name = this.saveNameOf(n);
    if (name) {
      if (!this.files.has(name)) throw fsError("ENOENT", `ENOENT: no such file, unlink '${p}'`);
      this.files.delete(name);
      this.onLocalChange(name);
      return;
    }
    if (this.scratch.has(n)) {
      this.scratch.delete(n);
      return;
    }
    if (this.exists(n)) {
      // Read-only asset: unlinking should never touch the real game directory.
      this.onWarn(`Blocked unlink of read-only game file: ${n}`);
      return;
    }
    throw fsError("ENOENT", `ENOENT: no such file, unlink '${p}'`);
  }

  rename(oldP: string, newP: string): void {
    const a = path.normalize(oldP);
    const b = path.normalize(newP);
    if (a === b) {
      if (!this.exists(a)) throw fsError("ENOENT", `ENOENT: no such file, rename '${oldP}'`);
      return;
    }
    const nameA = this.saveNameOf(a);
    const nameB = this.saveNameOf(b);
    if (nameA && nameB) {
      const data = this.files.get(nameA);
      if (!data) throw fsError("ENOENT", `ENOENT: no such file, rename '${oldP}'`);
      this.files.set(nameB, data);
      this.files.delete(nameA);
      this.onLocalChange(nameA);
      this.onLocalChange(nameB);
      return;
    }
    const data = this.readFileBytes(a);
    if (data === null) {
      if (this.isDirectory(a)) {
        this.scratchDirs.add(b);
        return;
      }
      throw fsError("ENOENT", `ENOENT: no such file, rename '${oldP}'`);
    }
    this.writeFileBytes(b, data);
    this.unlink(a);
  }

  copyFile(src: string, dst: string): void {
    const data = this.readFileBytes(src);
    if (data === null) throw fsError("ENOENT", `ENOENT: no such file, copy '${src}'`);
    this.writeFileBytes(dst, data);
  }

  private ensureScratchParent(n: string): void {
    let d = path.dirname(n);
    while (d && d !== "/" && !this.scratchDirs.has(d)) {
      this.scratchDirs.add(d);
      d = path.dirname(d);
    }
  }

  isDirectory(p: string): boolean {
    const n = path.normalize(p);
    if (this.scratch.has(n)) return false;
    if (this.scratchDirs.has(n)) return true;
    if (this.saveNameOf(n)) return false;
    if (this.files.has(n)) return false;
    // Ancestors of the virtual hierarchy are directories.
    for (const known of [this.root, this.webroot, this.saveDir]) {
      if (known === n || known.startsWith(n.endsWith("/") ? n : n + "/")) return true;
    }
    if (n === "/") return true;
    return false;
  }

  exists(p: string): boolean {
    return this.readFileBytes(p) !== null || this.isDirectory(p);
  }

  stat(p: string): StatInfo {
    const n = path.normalize(p);
    if (this.isDirectory(n)) return statDir();
    const data = this.readFileBytes(n);
    if (data !== null) return statFile(data.length);
    throw fsError("ENOENT", `ENOENT: no such file or directory, stat '${p}'`);
  }

  readdir(p: string): string[] {
    const n = path.normalize(p);
    if (!this.isDirectory(n)) throw fsError("ENOTDIR", `ENOTDIR: not a directory, scandir '${p}'`);
    const names = new Set<string>();
    const add = (full: string) => {
      if (!full.startsWith(n === "/" ? "/" : n + "/")) return;
      const rest = full.slice(n === "/" ? 1 : n.length + 1);
      if (!rest) return;
      names.add(rest.split("/")[0]);
    };
    if (n === this.saveDir) {
      for (const k of this.files.keys()) names.add(k);
    }
    for (const k of this.scratch.keys()) add(k);
    for (const k of this.scratchDirs) add(k);
    return Array.from(names);
  }

  mkdir(p: string): void {
    const n = path.normalize(p);
    if (this.exists(n)) {
      if (this.isDirectory(n)) return;
      throw fsError("EEXIST", `EEXIST: file already exists, mkdir '${p}'`);
    }
    this.scratchDirs.add(n);
    this.ensureScratchParent(n + "/x");
  }

  rmdir(p: string): void {
    const n = path.normalize(p);
    if (n === this.saveDir || n === this.webroot || n === this.root) {
      throw fsError("EPERM", `EPERM: cannot remove virtual root '${p}'`);
    }
    if (!this.scratchDirs.has(n)) throw fsError("ENOENT", `ENOENT: no such directory, rmdir '${p}'`);
    this.scratchDirs.delete(n);
  }

  /** Removes all scratch files (called on unload, never touches real disk). */
  clearScratch(): void {
    this.scratch.clear();
    this.scratchDirs.clear();
    this.scratchDirs.add("/");
    this.scratchDirs.add(this.root);
    this.scratchDirs.add(this.webroot);
    this.scratchDirs.add(this.saveDir);
  }
}
