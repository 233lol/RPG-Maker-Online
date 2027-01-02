import * as path from "./path";
import { base64ToBytes, bytesToBase64, utf8Decode } from "./util";

export interface InitialFile {
  name: string;
  bytes?: Uint8Array;
  /** Base64 save payload (boot snapshot); decoded on first read instead of at boot. */
  data?: string;
  version: number;
}

export type AssetScope = "web" | "root";
export type AssetLoader = (relUrlPath: string, scope?: AssetScope) => Uint8Array | null;
export interface AssetDirEntry {
  name: string;
  dir: boolean;
}
export type AssetDirLoader = (relUrlPath: string, scope?: AssetScope) => AssetDirEntry[] | null;
export interface AssetMeta {
  exists: boolean;
  dir: boolean;
  size: number;
}
export type AssetMetaLoader = (relUrlPath: string, scope?: AssetScope) => AssetMeta | null;
export interface LoadedSaveFile {
  bytes: Uint8Array;
  version: number | null;
}
export type SaveFileLoader = (name: string) => LoadedSaveFile | null;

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

const ROOT_ASSET_KEY_PREFIX = "\u0000root:";

function assetKey(rel: string, scope: AssetScope): string {
  return scope === "root" ? ROOT_ASSET_KEY_PREFIX + rel : rel;
}

function normalizeVirtualPath(p: string): string {
  let normalized = path.normalize(p);
  // Virtual paths identify the same file or directory with or without a
  // trailing slash. RPG Maker's StorageManager calls existsSync() and
  // mkdirSync() on the save directory constructed with path.join(..., "save/"),
  // so keeping the slash would make existsSync() miss existing directories.
  if (normalized.length > 1 && normalized.endsWith("/") && !/^[A-Za-z]:\/$/.test(normalized)) {
    normalized = normalized.slice(0, -1);
  }
  return normalized;
}

function statFile(size: number, mtimeMs: number, mode = 0o100644): StatInfo {
  return {
    isDirectory: () => false,
    isFile: () => true,
    isSymbolicLink: () => false,
    size,
    mtimeMs,
    mode,
  };
}

function statDir(mtimeMs: number, mode = 0o040755): StatInfo {
  return {
    isDirectory: () => true,
    isFile: () => false,
    isSymbolicLink: () => false,
    size: 0,
    mtimeMs,
    mode,
  };
}

function statLink(size: number, mtimeMs: number): StatInfo {
  return {
    isDirectory: () => false,
    isFile: () => false,
    isSymbolicLink: () => true,
    size,
    mtimeMs,
    mode: 0o120777,
  };
}

/**
 * VirtualFS keeps all writes under <webroot>/save in memory (and later in the
 * server database). Everything else is scratch space or read-only game assets.
 */
// Cheat UI plugin (and similar in-game tools) store their own settings next
// to the game data instead of in save/. Those writes are not cloud-synced,
// but they must survive a page reload. They live under <webroot>/cheat-settings
// and are mirrored to localStorage of the per-game origin (one subdomain per
// game, so keys cannot leak between games).
const PERSISTED_SETTINGS_PREFIX = "__rmo_cheat_settings_v1__:";

export function defaultAssetCacheLimits(deviceMemory?: number, saveData?: boolean): { maxBytes: number; maxEntries: number } {
  const mem = Number(deviceMemory);
  let maxBytes = 32 * 1024 * 1024;
  let maxEntries = 1024;
  if (Number.isFinite(mem) && mem > 0) {
    if (mem <= 2) {
      maxBytes = 8 * 1024 * 1024;
      maxEntries = 256;
    } else if (mem <= 4) {
      maxBytes = 16 * 1024 * 1024;
      maxEntries = 512;
    }
  }
  if (saveData) {
    maxBytes = Math.max(4 * 1024 * 1024, Math.round(maxBytes / 2));
    maxEntries = Math.max(128, Math.round(maxEntries / 2));
  }
  return { maxBytes, maxEntries };
}

export class VirtualFS {
  readonly root: string;
  readonly webroot: string;
  readonly saveDir: string;
  readonly settingsDir: string;
  readonly files = new Map<string, Uint8Array>();
  private lazySaves = new Map<string, number>();
  private lazyBase64 = new Map<string, string>();
  private scratch = new Map<string, Uint8Array>();
  private scratchDirs = new Set<string>();
  private assetCache = new Map<string, Uint8Array>();
  private assetCacheBytes = 0;
  private assetCacheMaxBytes = 32 * 1024 * 1024;
  private assetCacheMaxEntries = 1024;
  private missingAssets = new Set<string>();
  private assetDirs = new Map<string, AssetDirEntry[]>();
  private assetDirMaxEntries = 512;
  private missingDirs = new Set<string>();
  private assetMeta = new Map<string, AssetMeta>();
  private missingMeta = new Set<string>();
  private missingMaxEntries = 4096;
  private symlinks = new Map<string, string>();
  private saveSubdirCounts = new Map<string, number>();
  private normCache = new Map<string, string>();
  private modes = new Map<string, number>();
  private mtimes = new Map<string, number>();
  private loader: AssetLoader;
  private dirLoader?: AssetDirLoader;
  private metaLoader?: AssetMetaLoader;
  private saveLoader?: SaveFileLoader;
  private storageWarned = false;
  private warnedNestedSave = new Set<string>();

  // Called for every persisted save-directory mutation (name relative to saveDir).
  onLocalChange: (name: string) => void = () => {};
  // Called for any virtual file/directory mutation (used by fs.watch/watchFile).
  onPathChange: (path: string, kind: "change" | "rename") => void = () => {};
  // Called after a lazily boot-loaded save file is fetched from the server.
  onSaveLoaded: (name: string, bytes: Uint8Array, version: number | null) => void = () => {};
  onWarn: (message: string) => void = () => {};

  constructor(
    root: string,
    webroot: string,
    initial: InitialFile[],
    loader: AssetLoader,
    dirLoader?: AssetDirLoader,
    saveLoader?: SaveFileLoader,
    metaLoader?: AssetMetaLoader
  ) {
    this.root = normalizeVirtualPath(root);
    this.webroot = normalizeVirtualPath(webroot);
    try {
      const nav: any = typeof navigator !== "undefined" ? navigator : null;
      if (nav) {
        const limits = defaultAssetCacheLimits(nav.deviceMemory, !!(nav.connection && nav.connection.saveData));
        this.assetCacheMaxBytes = limits.maxBytes;
        this.assetCacheMaxEntries = limits.maxEntries;
      }
    } catch {
      /* keep default limits */
    }
    this.saveDir = path.join(this.webroot, "save");
    this.settingsDir = path.join(this.webroot, "cheat-settings");
    this.loader = loader;
    this.dirLoader = dirLoader;
    this.metaLoader = metaLoader;
    this.saveLoader = saveLoader;
    const now = Date.now();
    for (const f of initial) {
      if (f.bytes) this.files.set(f.name, f.bytes);
      else {
        this.lazySaves.set(f.name, f.version);
        if (typeof f.data === "string" && f.data) this.lazyBase64.set(f.name, f.data);
      }
      this.indexSaveName(f.name);
      this.mtimes.set(this.saveDir + "/" + f.name, now);
    }
    this.scratchDirs.add("/");
    this.scratchDirs.add(this.root);
    this.scratchDirs.add(this.webroot);
    this.scratchDirs.add(this.saveDir);
    this.scratchDirs.add(this.settingsDir);
    this.loadPersistedSettings();
  }

  private normalizeCached(p: string): string {
    const raw = String(p ?? "");
    const key = raw && !path.isAbsolute(raw) ? path.resolve(raw) : raw;
    let normalized = this.normCache.get(key);
    if (normalized !== undefined) return normalized;
    normalized = normalizeVirtualPath(key);
    if (this.normCache.size >= 2048) {
      let drop = 512;
      for (const k of this.normCache.keys()) {
        if (drop-- <= 0) break;
        this.normCache.delete(k);
      }
    }
    this.normCache.set(key, normalized);
    return normalized;
  }

  private indexSaveName(name: string): void {
    let dir = name;
    for (;;) {
      const slash = dir.lastIndexOf("/");
      dir = slash >= 0 ? dir.slice(0, slash) : "";
      this.saveSubdirCounts.set(dir, (this.saveSubdirCounts.get(dir) ?? 0) + 1);
      if (dir === "") break;
    }
  }

  private unindexSaveName(name: string): void {
    let dir = name;
    for (;;) {
      const slash = dir.lastIndexOf("/");
      dir = slash >= 0 ? dir.slice(0, slash) : "";
      const next = (this.saveSubdirCounts.get(dir) ?? 0) - 1;
      if (next > 0) this.saveSubdirCounts.set(dir, next);
      else this.saveSubdirCounts.delete(dir);
      if (dir === "") break;
    }
  }

  private resolvePath(p: string, followFinal = true): string {
    const start = this.normalizeCached(p);
    if (this.symlinks.size === 0) return start;
    let guard = 0;
    const resolve = (abs: string, follow: boolean): string => {
      const segs = abs.split("/").filter(Boolean);
      let cur = abs.startsWith("/") ? "/" : "";
      for (let i = 0; i < segs.length; i++) {
        const next = cur === "/" ? "/" + segs[i] : cur ? cur + "/" + segs[i] : segs[i];
        const isLast = i === segs.length - 1;
        const target = this.symlinks.get(next);
        if (target !== undefined && (!isLast || follow)) {
          if (++guard > 16) throw fsError("ELOOP", `ELOOP: too many symbolic links encountered, '${p}'`);
          const dir = path.dirname(next);
          const targetAbs = target.startsWith("/") ? path.normalize(target) : path.join(dir === "." ? "" : dir, target);
          const rest = segs.slice(i + 1).join("/");
          const combined = rest ? path.join(targetAbs, rest) : targetAbs;
          return resolve(path.normalize(combined), follow);
        }
        cur = next;
      }
      return cur || (abs.startsWith("/") ? "/" : ".");
    };
    return resolve(start, followFinal);
  }

  private modeOf(n: string, base: number): number {
    const custom = this.modes.get(n);
    return custom !== undefined ? (base & ~0o7777) | (custom & 0o7777) : base;
  }

  symlink(target: string, linkPath: string): void {
    const n = this.resolvePath(linkPath, false);
    if (this.existsRaw(n) || this.symlinks.has(n)) {
      throw fsError("EEXIST", `EEXIST: file already exists, symlink '${linkPath}'`);
    }
    const t = String(target).replace(/\\/g, "/");
    this.symlinks.set(n, t);
    const now = Date.now();
    this.mtimes.set(n, now);
    this.ensureScratchParent(n);
    this.onPathChange(n, "rename");
  }

  readlink(p: string): string {
    const n = this.resolvePath(p, false);
    const target = this.symlinks.get(n);
    if (target === undefined) throw fsError("EINVAL", `EINVAL: invalid argument, readlink '${p}'`);
    return target;
  }

  isSymbolicLink(p: string): boolean {
    const n = this.resolvePath(p, false);
    return this.symlinks.has(n);
  }

  lstat(p: string): StatInfo {
    const n = this.resolvePath(p, false);
    const target = this.symlinks.get(n);
    if (target !== undefined) return statLink(target.length, this.mtimeOf(n));
    return this.stat(n);
  }

  chmod(p: string, mode: number): void {
    const n = this.resolvePath(p, true);
    if (!this.existsRaw(n)) throw fsError("ENOENT", `ENOENT: no such file or directory, chmod '${p}'`);
    this.modes.set(n, Number(mode) & 0o7777);
    this.onPathChange(n, "change");
  }

  private existsRaw(n: string): boolean {
    if (this.scratch.has(n)) return true;
    if (this.scratchDirs.has(n)) return true;
    if (this.isDirectoryRaw(n)) return true;
    const name = this.saveNameOf(n);
    if (name) return this.files.has(name) || this.lazySaves.has(name) || this.saveSubdirExists(name);
    if (this.settingsRelOf(n) !== null) return false;
    const asset = this.assetRelOf(n);
    if (!asset) return false;
    return this.assetMetadata(asset.rel, asset.scope) !== null;
  }

  isLazySave(name: string): boolean {
    return this.lazySaves.has(name);
  }

  /** Names of save files whose bytes are still deferred. */
  lazySaveNames(): string[] {
    return Array.from(this.lazySaves.keys());
  }

  /** Accepts asynchronously prefetched bytes for a still-lazy save. */
  seedLazySave(name: string, bytes: Uint8Array, version: number | null): boolean {
    if (!this.lazySaves.has(name) || this.files.has(name)) return false;
    this.lazySaves.delete(name);
    this.lazyBase64.delete(name);
    this.files.set(name, bytes);
    this.mtimes.set(this.saveDir + "/" + name, Date.now());
    try {
      this.onSaveLoaded(name, bytes, version);
    } catch {
      /* ignore listener errors */
    }
    return true;
  }

  private loadLazySave(name: string): Uint8Array | null {
    if (!this.lazySaves.has(name)) return null;
    const version = this.lazySaves.get(name) ?? 0;
    let loaded: LoadedSaveFile | null = null;
    const inline = this.lazyBase64.get(name);
    if (inline !== undefined) {
      this.lazyBase64.delete(name);
      try {
        loaded = { bytes: base64ToBytes(inline), version };
      } catch {
        loaded = null;
      }
    }
    if (!loaded) {
      try {
        loaded = this.saveLoader ? this.saveLoader(name) : null;
      } catch {
        loaded = null;
      }
    }
    if (!loaded) return null;
    this.lazySaves.delete(name);
    this.lazyBase64.delete(name);
    this.files.set(name, loaded.bytes);
    const full = this.saveDir + "/" + name;
    this.mtimes.set(full, Date.now());
    try {
      this.onSaveLoaded(name, loaded.bytes, loaded.version);
    } catch {
      /* ignore listener errors */
    }
    return loaded.bytes;
  }

  private readFileBytesRaw(n: string): Uint8Array | null {
    const name = this.saveNameOf(n);
    if (name) {
      if (this.files.has(name)) return this.files.get(name)!;
      if (this.lazySaves.has(name)) return this.loadLazySave(name);
      return null;
    }
    const data = this.scratch.get(n);
    if (data) return data;
    if (this.scratchDirs.has(n)) return null;
    // Settings live only in scratch / localStorage; never probe the game host.
    if (this.settingsRelOf(n) !== null) return null;
    return this.loadAsset(n);
  }

  private isDirectoryRaw(n: string): boolean {
    if (this.scratch.has(n)) return false;
    if (this.scratchDirs.has(n)) return true;
    const saveName = this.saveNameOf(n);
    if (saveName) {
      if (this.files.has(saveName) || this.lazySaves.has(saveName)) return false;
      return this.saveSubdirExists(saveName);
    }
    if (this.files.has(n)) return false;
    // Ancestors of the virtual hierarchy are directories.
    for (const known of [this.root, this.webroot, this.saveDir]) {
      if (known === n || known.startsWith(n.endsWith("/") ? n : n + "/")) return true;
    }
    if (n === "/") return true;
    return this.assetIsDirectory(n);
  }

  private mtimeOf(n: string): number {
    const known = this.mtimes.get(n);
    if (known !== undefined) return known;
    const t = Date.now();
    this.mtimes.set(n, t);
    return t;
  }

  /** Updates the virtual mtime (milliseconds since epoch). */
  setMtime(p: string, mtimeMs: number): void {
    const n = this.resolvePath(p, true);
    if (!this.existsRaw(n)) throw fsError("ENOENT", `ENOENT: no such file or directory, utime '${p}'`);
    if (Number.isFinite(mtimeMs)) this.mtimes.set(n, mtimeMs);
  }

  // Returns the path relative to settingsDir when p lies inside it, else null.
  private settingsRelOf(p: string): string | null {
    const n = this.normalizeCached(p);
    if (n === this.settingsDir) return "";
    if (n.startsWith(this.settingsDir + "/")) return n.slice(this.settingsDir.length + 1);
    return null;
  }

  private storageKey(rel: string): string {
    return PERSISTED_SETTINGS_PREFIX + encodeURIComponent(rel);
  }

  private loadPersistedSettings(): void {
    let storage: Storage | null;
    try {
      storage = typeof localStorage !== "undefined" ? localStorage : null;
    } catch {
      storage = null;
    }
    if (!storage) return;
    try {
      const keys: string[] = [];
      for (let i = 0; i < storage.length; i++) {
        const key = storage.key(i);
        if (key && key.startsWith(PERSISTED_SETTINGS_PREFIX)) keys.push(key);
      }
      for (const key of keys) {
        try {
          const rel = decodeURIComponent(key.slice(PERSISTED_SETTINGS_PREFIX.length));
          if (!rel || rel.startsWith("/") || rel.split("/").includes("..")) continue;
          const b64 = storage.getItem(key);
          if (!b64) continue;
          const full = this.settingsDir + "/" + rel;
          this.scratch.set(full, base64ToBytes(b64));
          this.ensureScratchParent(full);
        } catch {
          /* ignore malformed entry */
        }
      }
    } catch {
      /* localStorage unavailable */
    }
  }

  private persistSetting(p: string, bytes: Uint8Array): void {
    const rel = this.settingsRelOf(p);
    if (rel === null || rel === "") return;
    try {
      localStorage.setItem(this.storageKey(rel), bytesToBase64(bytes));
    } catch (e: any) {
      if (!this.storageWarned) {
        this.storageWarned = true;
        const name = e && e.name ? String(e.name) : "Error";
        this.onWarn(`cheat-settings 无法写入浏览器本地存储（${name}），当前会话内仍可使用`);
      }
    }
  }

  private removeSetting(p: string): void {
    const rel = this.settingsRelOf(p);
    if (rel === null || rel === "") return;
    try {
      localStorage.removeItem(this.storageKey(rel));
    } catch {
      /* ignore */
    }
  }

  private removeSettingTree(dirRel: string): void {
    try {
      const prefix = PERSISTED_SETTINGS_PREFIX;
      const keys: string[] = [];
      for (let i = 0; i < localStorage.length; i++) {
        const key = localStorage.key(i);
        if (key && key.startsWith(prefix)) keys.push(key);
      }
      const marker = dirRel ? dirRel + "/" : "";
      for (const key of keys) {
        let rel = "";
        try {
          rel = decodeURIComponent(key.slice(prefix.length));
        } catch {
          continue;
        }
        if (!dirRel || rel === dirRel || rel.startsWith(marker)) {
          localStorage.removeItem(key);
        }
      }
    } catch {
      /* ignore */
    }
  }

  /** Returns the relative save file name (may contain subdirectories). */
  saveNameOf(p: string): string | null {
    const n = this.normalizeCached(p);
    if (!n.startsWith(this.saveDir + "/")) return null;
    const rel = n.slice(this.saveDir.length + 1);
    if (!rel || rel.endsWith("/")) return null;
    return rel;
  }

  private saveSubdirExists(rel: string): boolean {
    return (this.saveSubdirCounts.get(rel) ?? 0) > 0;
  }

  isSaveDir(p: string): boolean {
    return this.normalizeCached(p) === this.saveDir;
  }

  // Game-root assets live outside the webroot (for example TyranoScript's
  // sibling `scenario/` folder in an MV wrapper). Keep them read-only and
  // addressable from the virtual game root (/rpg/...).
  private assetRelOf(p: string): { rel: string; scope: AssetScope } | null {
    const n = this.normalizeCached(p);
    if (n === this.webroot) return { rel: "", scope: "web" };
    if (n.startsWith(this.webroot + "/")) return { rel: n.slice(this.webroot.length + 1), scope: "web" };
    if (this.root !== this.webroot) {
      if (n === this.root) return { rel: "", scope: "root" };
      if (n.startsWith(this.root + "/")) return { rel: n.slice(this.root.length + 1), scope: "root" };
    }
    return null;
  }

  private storeAssetCache(rel: string, data: Uint8Array): void {
    if (data.byteLength > this.assetCacheMaxBytes) return;
    const prev = this.assetCache.get(rel);
    if (prev) {
      this.assetCache.delete(rel);
      this.assetCacheBytes -= prev.byteLength;
    }
    this.assetCache.set(rel, data);
    this.assetCacheBytes += data.byteLength;
    while (this.assetCache.size > this.assetCacheMaxEntries || this.assetCacheBytes > this.assetCacheMaxBytes) {
      const oldest = this.assetCache.keys().next().value as string | undefined;
      if (oldest === undefined) break;
      const old = this.assetCache.get(oldest);
      this.assetCache.delete(oldest);
      if (old) this.assetCacheBytes -= old.byteLength;
    }
  }

  private touchAssetCache(rel: string, data: Uint8Array): void {
    this.assetCache.delete(rel);
    this.assetCache.set(rel, data);
  }

  private touchAssetDir(rel: string, entries: AssetDirEntry[]): void {
    if (this.assetDirs.has(rel)) this.assetDirs.delete(rel);
    this.assetDirs.set(rel, entries);
    while (this.assetDirs.size > this.assetDirMaxEntries) {
      const oldest = this.assetDirs.keys().next().value as string | undefined;
      if (oldest === undefined) break;
      this.assetDirs.delete(oldest);
    }
  }

  private rememberMissing(set: Set<string>, rel: string): void {
    set.add(rel);
    if (set.size > this.missingMaxEntries) {
      set.clear();
      set.add(rel);
    }
  }

  private loadAsset(p: string): Uint8Array | null {
    const asset = this.assetRelOf(p);
    if (!asset || asset.rel === "") return null;
    const rel = asset.rel;
    const scope = asset.scope;
    const key = assetKey(rel, scope);
    const cached = this.assetCache.get(key);
    if (cached) {
      this.touchAssetCache(key, cached);
      return cached;
    }
    if (this.missingAssets.has(key)) return null;
    let data: Uint8Array | null;
    try {
      data = this.loader(rel, scope);
    } catch {
      data = null;
    }
    if (data) this.storeAssetCache(key, data);
    else this.rememberMissing(this.missingAssets, key);
    return data;
  }

  private loadAssetDir(rel: string, scope: AssetScope = "web"): AssetDirEntry[] | null {
    if (!this.dirLoader) return null;
    const key = assetKey(rel, scope);
    const cached = this.assetDirs.get(key);
    if (cached) {
      this.touchAssetDir(key, cached);
      return cached;
    }
    if (this.missingDirs.has(key)) return null;
    let data: AssetDirEntry[] | null;
    try {
      data = this.dirLoader(rel, scope);
    } catch {
      data = null;
    }
    if (data) this.touchAssetDir(key, data);
    else this.rememberMissing(this.missingDirs, key);
    return data;
  }

  /** Seeds the asset cache from an async prefetch (no synchronous XHR). */
  seedAsset(rel: string, bytes: Uint8Array): boolean {
    const clean = String(rel || "").replace(/^\/+|\/+$/g, "");
    if (!clean || !bytes || bytes.byteLength === 0) return false;
    this.missingAssets.delete(clean);
    this.storeAssetCache(clean, bytes);
    return true;
  }

  /** Warms the directory cache from an async prefetch (no synchronous XHR). */
  seedAssetDir(rel: string, entries: AssetDirEntry[]): void {
    const key = String(rel || "").replace(/^\/+|\/+$/g, "");
    if (!this.assetDirs.has(key)) this.touchAssetDir(key, entries);
    this.missingDirs.delete(key);
  }

  /** Bounded in-memory state snapshot for diagnostics. */
  memoryStats(): {
    saves: number;
    lazySaves: number;
    scratchEntries: number;
    scratchBytes: number;
    assetEntries: number;
    assetBytes: number;
    assetDirEntries: number;
    missingAssets: number;
    missingDirs: number;
  } {
    let scratchBytes = 0;
    for (const buf of this.scratch.values()) scratchBytes += buf.byteLength;
    return {
      saves: this.files.size,
      lazySaves: this.lazySaves.size,
      scratchEntries: this.scratch.size,
      scratchBytes,
      assetEntries: this.assetCache.size,
      assetBytes: this.assetCacheBytes,
      assetDirEntries: this.assetDirs.size,
      missingAssets: this.missingAssets.size,
      missingDirs: this.missingDirs.size,
    };
  }

  private assetMetadata(rel: string, scope: AssetScope = "web"): AssetMeta | null {
    const key = assetKey(rel, scope);
    if (rel === "") return { exists: true, dir: true, size: 0 };
    const cachedBytes = this.assetCache.get(key);
    if (cachedBytes) return { exists: true, dir: false, size: cachedBytes.length };
    const cached = this.assetMeta.get(key);
    if (cached) return cached;
    if (this.missingMeta.has(key)) return null;
    let meta: AssetMeta | null = null;
    if (this.metaLoader) {
      try {
        meta = this.metaLoader(rel, scope);
      } catch {
        meta = null;
      }
    } else if (this.dirLoader) {
      const slash = rel.lastIndexOf("/");
      const parentRel = slash >= 0 ? rel.slice(0, slash) : "";
      const name = slash >= 0 ? rel.slice(slash + 1) : rel;
      const list = this.loadAssetDir(parentRel, scope);
      const entry = list?.find((e) => e.name === name);
      if (entry) {
        meta = { exists: true, dir: entry.dir, size: typeof (entry as any).size === "number" ? (entry as any).size : 0 };
      }
    } else {
      // Legacy loader-only VirtualFS instances (tests/embedders without the
      // directory or metadata backend) keep the old probe behavior.
      const base = scope === "root" ? this.root : this.webroot;
      const data = this.loadAsset(base + "/" + rel);
      if (data) meta = { exists: true, dir: false, size: data.length };
    }
    if (meta) {
      if (this.assetMeta.size >= 4096) {
        const oldest = this.assetMeta.keys().next().value as string | undefined;
        if (oldest !== undefined) this.assetMeta.delete(oldest);
      }
      this.assetMeta.set(key, meta);
      this.missingMeta.delete(key);
      return meta;
    }
    this.rememberMissing(this.missingMeta, key);
    return null;
  }

  private assetIsDirectory(n: string): boolean {
    if (this.settingsRelOf(n) !== null) return false;
    const asset = this.assetRelOf(n);
    if (!asset) return false;
    if (asset.rel === "") return true;
    const meta = this.assetMetadata(asset.rel, asset.scope);
    return !!meta && meta.dir;
  }

  readFileBytes(p: string): Uint8Array | null {
    return this.readFileBytesRaw(this.resolvePath(p, true));
  }

  readFileString(p: string): string | null {
    const data = this.readFileBytes(p);
    if (!data) return null;
    return utf8Decode(data);
  }

  writeFileBytes(p: string, bytes: Uint8Array): void {
    const n = this.resolvePath(p, true);
    if (this.isDirectoryRaw(n)) {
      throw fsError("EISDIR", `EISDIR: illegal operation on a directory, open '${p}'`);
    }
    const name = this.saveNameOf(n);
    if (name) {
      const existed = this.files.has(name) || this.lazySaves.has(name);
      this.lazySaves.delete(name);
      this.lazyBase64.delete(name);
      this.files.set(name, bytes);
      if (!existed) this.indexSaveName(name);
      this.mtimes.set(n, Date.now());
      this.onLocalChange(name);
      this.onPathChange(n, "change");
      return;
    }
    if (n.startsWith(this.saveDir + "/") && !this.warnedNestedSave.has(n)) {
      this.warnedNestedSave.add(n);
      this.onWarn(`存档子目录不受云端同步支持，写入仅保留在当前会话：${n.slice(this.saveDir.length + 1)}`);
    }
    // Writing into game/webroot outside save is never written to disk.
    this.scratch.set(n, bytes);
    this.mtimes.set(n, Date.now());
    this.ensureScratchParent(n);
    this.persistSetting(n, bytes);
    this.onPathChange(n, "change");
  }

  appendFileBytes(p: string, extra: Uint8Array): void {
    const old = this.readFileBytes(p);
    if (!old || old.length === 0) {
      this.writeFileBytes(p, extra.slice());
      return;
    }
    const merged = new Uint8Array(old.length + extra.length);
    merged.set(old, 0);
    merged.set(extra, old.length);
    this.writeFileBytes(p, merged);
  }

  /** Used by journal recovery / remote pull; does not fire sync change notifications. */
  setLocalFile(name: string, bytes: Uint8Array): void {
    const existed = this.files.has(name) || this.lazySaves.has(name);
    this.lazySaves.delete(name);
    this.lazyBase64.delete(name);
    this.files.set(name, bytes);
    if (!existed) this.indexSaveName(name);
    const full = this.saveDir + "/" + name;
    this.mtimes.set(full, Date.now());
    this.onPathChange(full, "change");
  }

  deleteLocalFile(name: string): void {
    const existed = this.files.has(name) || this.lazySaves.has(name);
    this.lazySaves.delete(name);
    this.lazyBase64.delete(name);
    this.files.delete(name);
    if (existed) this.unindexSaveName(name);
    const full = this.saveDir + "/" + name;
    this.mtimes.delete(full);
    this.onPathChange(full, "rename");
  }

  /** Restores a lazy-boot placeholder for a save file without loading its data. */
  restoreLazySave(name: string, version: number): void {
    const existed = this.files.has(name) || this.lazySaves.has(name);
    this.files.delete(name);
    this.lazyBase64.delete(name);
    this.lazySaves.set(name, version);
    if (!existed) this.indexSaveName(name);
    const full = this.saveDir + "/" + name;
    this.mtimes.set(full, Date.now());
    this.onPathChange(full, "change");
  }

  unlink(p: string): void {
    const n = this.resolvePath(p, false);
    const linkTarget = this.symlinks.get(n);
    if (linkTarget !== undefined) {
      this.symlinks.delete(n);
      this.mtimes.delete(n);
      this.onPathChange(n, "rename");
      return;
    }
    const name = this.saveNameOf(n);
    if (name) {
      if (!this.files.has(name) && !this.lazySaves.has(name)) {
        throw fsError("ENOENT", `ENOENT: no such file, unlink '${p}'`);
      }
      this.lazySaves.delete(name);
      this.lazyBase64.delete(name);
      this.files.delete(name);
      this.unindexSaveName(name);
      this.mtimes.delete(n);
      this.onLocalChange(name);
      this.onPathChange(n, "rename");
      return;
    }
    if (this.scratch.has(n)) {
      this.scratch.delete(n);
      this.mtimes.delete(n);
      this.removeSetting(n);
      this.onPathChange(n, "rename");
      return;
    }
    if (this.existsRaw(n)) {
      // Read-only asset: unlinking should never touch the real game directory.
      this.onWarn(`Blocked unlink of read-only game file: ${n}`);
      return;
    }
    throw fsError("ENOENT", `ENOENT: no such file, unlink '${p}'`);
  }

  rename(oldP: string, newP: string): void {
    const a = this.resolvePath(oldP, false);
    const b = this.resolvePath(newP, false);
    if (a === b) {
      if (!this.existsRaw(a) && this.symlinks.get(a) === undefined) throw fsError("ENOENT", `ENOENT: no such file, rename '${oldP}'`);
      return;
    }
    if (this.isDirectory(a) && b.startsWith(a + "/")) {
      throw fsError("EINVAL", `EINVAL: cannot move directory into itself, rename '${oldP}'`);
    }
    const linkA = this.symlinks.get(a);
    if (linkA !== undefined) {
      if (this.existsRaw(b) || this.symlinks.has(b)) {
        if (this.isDirectoryRaw(b)) {
          throw fsError("EISDIR", `EISDIR: illegal operation on a directory, rename '${oldP}' -> '${newP}'`);
        }
        this.unlink(b);
      }
      this.symlinks.delete(a);
      this.symlinks.set(b, linkA);
      const mtime = this.mtimeOf(a);
      this.mtimes.delete(a);
      this.mtimes.set(b, mtime);
      this.onPathChange(a, "rename");
      this.onPathChange(b, "rename");
      return;
    }
    const nameA = this.saveNameOf(a);
    const nameB = this.saveNameOf(b);
    if (nameA && nameB) {
      if (this.isDirectoryRaw(a)) {
        this.renameDirectory(a, b, oldP, newP);
        return;
      }
      let data = this.files.get(nameA);
      if (!data && this.lazySaves.has(nameA)) {
        data = this.loadLazySave(nameA) ?? undefined;
      }
      if (!data) throw fsError("ENOENT", `ENOENT: no such file, rename '${oldP}'`);
      if (this.isDirectoryRaw(b)) {
        throw fsError("EISDIR", `EISDIR: illegal operation on a directory, rename '${oldP}' -> '${newP}'`);
      }
      const mtime = this.mtimeOf(a);
      if (this.files.has(nameB) || this.lazySaves.has(nameB)) {
        this.files.delete(nameB);
        this.lazySaves.delete(nameB);
        this.lazyBase64.delete(nameB);
        this.unindexSaveName(nameB);
      }
      this.lazySaves.delete(nameA);
      this.lazyBase64.delete(nameA);
      this.files.set(nameB, data);
      this.files.delete(nameA);
      this.unindexSaveName(nameA);
      this.indexSaveName(nameB);
      this.mtimes.delete(a);
      this.mtimes.set(b, mtime);
      this.onLocalChange(nameA);
      this.onLocalChange(nameB);
      this.onPathChange(a, "rename");
      this.onPathChange(b, "rename");
      return;
    }
    const data = this.readFileBytes(a);
    if (data === null) {
      if (this.isDirectory(a)) {
        this.renameDirectory(a, b, oldP, newP);
        return;
      }
      throw fsError("ENOENT", `ENOENT: no such file, rename '${oldP}'`);
    }
    this.writeFileBytes(b, data);
    this.unlink(a);
  }

  private renameDirectory(a: string, b: string, oldP: string, newP: string): void {
    if (a === "/" || a === this.root || a === this.webroot || a === this.saveDir || a === this.settingsDir) {
      throw fsError("EPERM", `EPERM: cannot rename protected directory '${oldP}'`);
    }
    if (b === "/" || b === this.root || b === this.webroot || b === this.saveDir || b === this.settingsDir) {
      throw fsError("EPERM", `EPERM: cannot replace protected directory '${newP}'`);
    }
    if (this.existsRaw(b) || this.symlinks.has(b)) {
      const replaceableEmpty = this.isDirectoryRaw(b) && !this.scratchDirHasEntries(b);
      if (!replaceableEmpty) {
        throw fsError("ENOTEMPTY", `ENOTEMPTY: directory not empty, rename '${oldP}' -> '${newP}'`);
      }
      this.scratchDirs.delete(b);
      this.mtimes.delete(b);
      this.modes.delete(b);
    }
    const aPrefix = a + "/";
    const aIsSave = a.startsWith(this.saveDir + "/");
    const bIsSave = b.startsWith(this.saveDir + "/");
    const nameA = aIsSave ? this.saveNameOf(a) : null;
    const nameB = bIsSave ? this.saveNameOf(b) : null;

    if (aIsSave && nameA) {
      const relPrefix = nameA + "/";
      // Materialize lazy saves first so their bytes move with the directory and
      // are not later fetched under the old server-side path.
      for (const key of Array.from(this.lazySaves.keys())) {
        if (key.startsWith(relPrefix)) this.loadLazySave(key);
      }
      if (!bIsSave) {
        const remainingLazy = Array.from(this.lazySaves.keys()).some((key) => key.startsWith(relPrefix));
        if (remainingLazy) {
          throw fsError("EIO", `EIO: cannot move unloaded lazy saves out of '${oldP}'`);
        }
      }
      const movedFiles = new Map<string, Uint8Array>();
      for (const [key, val] of Array.from(this.files)) {
        if (!key.startsWith(relPrefix)) continue;
        movedFiles.set(key, val);
        this.files.delete(key);
        this.unindexSaveName(key);
      }
      for (const [fromRel, val] of movedFiles) {
        const rest = fromRel.slice(relPrefix.length);
        const oldFull = this.saveDir + "/" + fromRel;
        const mtime = this.mtimes.get(oldFull);
        const mode = this.modes.get(oldFull);
        this.mtimes.delete(oldFull);
        this.modes.delete(oldFull);
        if (bIsSave && nameB) {
          const toRel = nameB + "/" + rest;
          if (this.files.has(toRel)) {
            this.files.delete(toRel);
            this.unindexSaveName(toRel);
          }
          this.lazySaves.delete(toRel);
          this.lazyBase64.delete(toRel);
          this.files.set(toRel, val);
          this.indexSaveName(toRel);
          const newFull = this.saveDir + "/" + toRel;
          this.mtimes.set(newFull, mtime ?? Date.now());
          if (mode !== undefined) this.modes.set(newFull, mode);
          this.onLocalChange(fromRel);
          this.onLocalChange(toRel);
          this.onPathChange(oldFull, "rename");
          this.onPathChange(newFull, "rename");
        } else {
          const newFull = b + oldFull.slice(a.length);
          this.scratch.set(newFull, val);
          this.mtimes.set(newFull, mtime ?? Date.now());
          if (mode !== undefined) this.modes.set(newFull, mode);
          this.removeSetting(oldFull);
          this.persistSetting(newFull, val);
          this.onLocalChange(fromRel);
          this.onPathChange(oldFull, "rename");
          this.onPathChange(newFull, "rename");
        }
      }
      if (bIsSave && nameB) {
        const movedLazy: [string, string, number, string | undefined][] = [];
        for (const [key, version] of Array.from(this.lazySaves)) {
          if (!key.startsWith(relPrefix)) continue;
          const toRel = nameB + "/" + key.slice(relPrefix.length);
          movedLazy.push([key, toRel, version, this.lazyBase64.get(key)]);
        }
        for (const [fromRel, toRel, version, inline] of movedLazy) {
          this.lazySaves.delete(fromRel);
          this.lazyBase64.delete(fromRel);
          this.unindexSaveName(fromRel);
          this.files.delete(toRel);
          this.lazySaves.set(toRel, version);
          this.indexSaveName(toRel);
          if (inline !== undefined) this.lazyBase64.set(toRel, inline);
          else this.lazyBase64.delete(toRel);
          this.onLocalChange(fromRel);
          this.onLocalChange(toRel);
        }
      }
    }

    const movedScratch = Array.from(this.scratch.entries()).filter(([key]) => key.startsWith(aPrefix));
    for (const [oldPath, bytes] of movedScratch) {
      const rest = oldPath.slice(a.length);
      const newPath = b + rest;
      const mtime = this.mtimes.get(oldPath);
      const mode = this.modes.get(oldPath);
      this.scratch.delete(oldPath);
      this.mtimes.delete(oldPath);
      this.modes.delete(oldPath);
      this.removeSetting(oldPath);
      if (bIsSave && nameB) {
        const rel = nameB + rest;
        if (this.files.has(rel)) {
          this.files.delete(rel);
          this.unindexSaveName(rel);
        }
        this.lazySaves.delete(rel);
        this.lazyBase64.delete(rel);
        this.files.set(rel, bytes);
        this.indexSaveName(rel);
        const newFull = this.saveDir + "/" + rel;
        this.mtimes.set(newFull, mtime ?? Date.now());
        if (mode !== undefined) this.modes.set(newFull, mode);
        this.onLocalChange(rel);
        this.onPathChange(oldPath, "rename");
        this.onPathChange(newFull, "rename");
      } else {
        this.scratch.set(newPath, bytes);
        this.mtimes.set(newPath, mtime ?? Date.now());
        if (mode !== undefined) this.modes.set(newPath, mode);
        this.persistSetting(newPath, bytes);
        this.onPathChange(oldPath, "rename");
        this.onPathChange(newPath, "rename");
      }
    }

    const movedLinks = Array.from(this.symlinks.keys()).filter((key) => key.startsWith(aPrefix));
    for (const oldPath of movedLinks) {
      const target = this.symlinks.get(oldPath)!;
      const newPath = b + oldPath.slice(a.length);
      const mtime = this.mtimes.get(oldPath);
      const mode = this.modes.get(oldPath);
      this.symlinks.delete(oldPath);
      this.mtimes.delete(oldPath);
      this.modes.delete(oldPath);
      this.symlinks.set(newPath, target);
      this.mtimes.set(newPath, mtime ?? Date.now());
      if (mode !== undefined) this.modes.set(newPath, mode);
      this.onPathChange(oldPath, "rename");
      this.onPathChange(newPath, "rename");
    }

    const oldDirs = Array.from(this.scratchDirs).filter((dir) => dir === a || dir.startsWith(aPrefix));
    for (const dir of oldDirs) this.scratchDirs.delete(dir);
    this.scratchDirs.add(b);
    for (const dir of oldDirs) {
      if (dir !== a) this.scratchDirs.add(b + dir.slice(a.length));
    }
    this.ensureScratchParent(b + "/x");
    const dirMtime = this.mtimes.get(a);
    const dirMode = this.modes.get(a);
    this.mtimes.delete(a);
    this.modes.delete(a);
    this.mtimes.set(b, dirMtime ?? Date.now());
    if (dirMode !== undefined) this.modes.set(b, dirMode);
    this.onPathChange(a, "rename");
    this.onPathChange(b, "rename");
  }

  private scratchDirHasEntries(dir: string): boolean {
    const prefix = dir.endsWith("/") ? dir : dir + "/";
    for (const key of this.scratch.keys()) if (key.startsWith(prefix)) return true;
    for (const key of this.symlinks.keys()) if (key.startsWith(prefix)) return true;
    for (const d of this.scratchDirs) if (d !== dir && d.startsWith(prefix)) return true;
    for (const key of this.files.keys()) {
      if ((this.saveDir + "/" + key).startsWith(prefix)) return true;
    }
    for (const key of this.lazySaves.keys()) {
      if ((this.saveDir + "/" + key).startsWith(prefix)) return true;
    }
    return false;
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
    return this.isDirectoryRaw(this.resolvePath(p, true));
  }

  exists(p: string): boolean {
    const n = this.resolvePath(p, true);
    return this.existsRaw(n);
  }

  stat(p: string): StatInfo {
    const n = this.resolvePath(p, true);
    if (this.isDirectoryRaw(n)) return statDir(this.mtimeOf(n), this.modeOf(n, 0o040755));
    const saveName = this.saveNameOf(n);
    if (saveName) {
      const data = this.readFileBytesRaw(n);
      if (data !== null) return statFile(data.length, this.mtimeOf(n), this.modeOf(n, 0o100644));
      throw fsError("ENOENT", `ENOENT: no such file or directory, stat '${p}'`);
    }
    const scratch = this.scratch.get(n);
    if (scratch) return statFile(scratch.length, this.mtimeOf(n), this.modeOf(n, 0o100644));
    if (this.settingsRelOf(n) === null) {
      const asset = this.assetRelOf(n);
      if (asset) {
        const meta = this.assetMetadata(asset.rel, asset.scope);
        if (meta) {
          if (meta.dir) return statDir(this.mtimeOf(n), this.modeOf(n, 0o040755));
          return statFile(meta.size, this.mtimeOf(n), this.modeOf(n, 0o100644));
        }
      }
    }
    throw fsError("ENOENT", `ENOENT: no such file or directory, stat '${p}'`);
  }

  realpath(p: string): string {
    const n = this.resolvePath(p, true);
    if (!this.existsRaw(n) && !this.symlinks.has(n)) {
      throw fsError("ENOENT", `ENOENT: no such file or directory, realpath '${p}'`);
    }
    return n;
  }

  readdir(p: string): string[] {
    const n = this.resolvePath(p, true);
    if (!this.existsRaw(n)) throw fsError("ENOENT", `ENOENT: no such file or directory, scandir '${p}'`);
    if (!this.isDirectoryRaw(n)) throw fsError("ENOTDIR", `ENOTDIR: not a directory, scandir '${p}'`);
    const names = new Set<string>();
    const base = n === "/" ? "/" : n + "/";
    const add = (full: string) => {
      if (!full.startsWith(base)) return;
      const rest = full.slice(base.length);
      if (!rest) return;
      const slash = rest.indexOf("/");
      names.add(slash >= 0 ? rest.slice(0, slash) : rest);
    };
    const inSave = n === this.saveDir || n.startsWith(this.saveDir + "/");
    if (inSave) {
      for (const k of this.files.keys()) add(this.saveDir + "/" + k);
      for (const k of this.lazySaves.keys()) add(this.saveDir + "/" + k);
    }
    for (const k of this.scratch.keys()) add(k);
    for (const k of this.symlinks.keys()) add(k);
    for (const k of this.scratchDirs) add(k);
    const asset = this.assetRelOf(n);
    if (asset && this.dirLoader) {
      const list = this.loadAssetDir(asset.rel, asset.scope);
      if (list) for (const e of list) names.add(e.name);
    }
    return Array.from(names);
  }

  mkdir(p: string): void {
    const n = this.resolvePath(p, false);
    if (this.symlinks.has(n)) {
      throw fsError("EEXIST", `EEXIST: file already exists, mkdir '${p}'`);
    }
    if (this.existsRaw(n)) {
      if (this.isDirectoryRaw(n)) return;
      throw fsError("EEXIST", `EEXIST: file already exists, mkdir '${p}'`);
    }
    if (n === this.saveDir || n.startsWith(this.saveDir + "/")) {
      // Save subdirectories are implicit in the file paths; mark them as
      // directories in scratch space for stat()/exists().
      this.ensureScratchParent(n);
      this.scratchDirs.add(n);
      this.onPathChange(n, "rename");
      return;
    }
    this.ensureScratchParent(n);
    this.scratchDirs.add(n);
    this.onPathChange(n, "rename");
  }

  rmdir(p: string): void {
    const n = this.resolvePath(p, false);
    if (n === this.saveDir || n === this.webroot || n === this.root) {
      throw fsError("EPERM", `EPERM: cannot remove virtual root '${p}'`);
    }
    if (this.symlinks.has(n)) {
      throw fsError("ENOTDIR", `ENOTDIR: not a directory, rmdir '${p}'`);
    }
    if (!this.isDirectoryRaw(n)) {
      if (this.existsRaw(n)) throw fsError("ENOTDIR", `ENOTDIR: not a directory, rmdir '${p}'`);
      throw fsError("ENOENT", `ENOENT: no such directory, rmdir '${p}'`);
    }
    if (this.scratchDirHasEntries(n)) {
      throw fsError("ENOTEMPTY", `ENOTEMPTY: directory not empty, rmdir '${p}'`);
    }
    this.scratchDirs.delete(n);
    this.mtimes.delete(n);
    this.modes.delete(n);
    const rel = this.settingsRelOf(n);
    if (rel !== null) this.removeSettingTree(rel);
    this.onPathChange(n, "rename");
  }

  /** rmSync(p, { recursive, force }) */
  rm(p: string, recursive = false, force = false): void {
    const n = this.resolvePath(p, false);
    if (n === this.saveDir) {
      throw fsError("EPERM", `EPERM: cannot remove virtual save root '${p}'`);
    }
    if (this.symlinks.has(n)) {
      this.unlink(n);
      return;
    }
    const lazyName = this.saveNameOf(n);
    if (lazyName && !this.files.has(lazyName) && this.lazySaves.has(lazyName)) {
      this.unlink(n);
      return;
    }
    let isFile = false;
    if (lazyName) {
      isFile = this.files.has(lazyName);
    } else if (this.scratch.has(n)) {
      isFile = true;
    } else if (this.settingsRelOf(n) === null) {
      const asset = this.assetRelOf(n);
      if (asset) {
        const meta = this.assetMetadata(asset.rel, asset.scope);
        isFile = !!meta && !meta.dir;
      }
    }
    if (isFile) {
      this.unlink(n);
      return;
    }
    if (this.isDirectoryRaw(n)) {
      const prefix = n.endsWith("/") ? n : n + "/";
      const files = [...this.scratch.keys()].filter((key) => key.startsWith(prefix));
      const dirs = [...this.scratchDirs].filter((key) => key === n || key.startsWith(prefix));
      const saveRel = this.saveNameOf(n);
      const saveFilesSet = new Set<string>();
      if (saveRel) {
        for (const key of this.files.keys()) {
          if (key === saveRel || key.startsWith(saveRel + "/")) saveFilesSet.add(key);
        }
        for (const key of this.lazySaves.keys()) {
          if (key === saveRel || key.startsWith(saveRel + "/")) saveFilesSet.add(key);
        }
      }
      const saveFiles = [...saveFilesSet];
      if (!recursive && (files.length > 0 || saveFiles.length > 0 || dirs.some((key) => key !== n))) {
        throw fsError("ENOTEMPTY", `ENOTEMPTY: directory not empty, rm '${p}'`);
      }
      for (const file of files) {
        this.scratch.delete(file);
        this.removeSetting(file);
        this.onPathChange(file, "rename");
      }
      for (const file of saveFiles) {
        this.files.delete(file);
        this.lazySaves.delete(file);
        this.lazyBase64.delete(file);
        this.unindexSaveName(file);
        this.mtimes.delete(this.saveDir + "/" + file);
        this.onLocalChange(file);
        this.onPathChange(this.saveDir + "/" + file, "rename");
      }
      for (const dir of dirs) this.scratchDirs.delete(dir);
      const rel = this.settingsRelOf(n);
      if (rel !== null) this.removeSettingTree(rel);
      this.onPathChange(n, "rename");
      return;
    }
    if (force) return;
    throw fsError("ENOENT", `ENOENT: no such file or directory, rm '${p}'`);
  }

  /** Removes all scratch files (called on unload, never touches real disk). */
  clearScratch(): void {
    this.scratch.clear();
    this.symlinks.clear();
    this.modes.clear();
    this.mtimes.clear();
    this.scratchDirs.clear();
    this.scratchDirs.add("/");
    this.scratchDirs.add(this.root);
    this.scratchDirs.add(this.webroot);
    this.scratchDirs.add(this.saveDir);
    this.scratchDirs.add(this.settingsDir);
  }
}
