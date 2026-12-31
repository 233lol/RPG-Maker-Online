import { VirtualFS } from "./vfs";
import { base64ToBytes, bytesEqual, bytesToBase64, runtimeAcceptLanguage, utf8Decode, utf8Encode } from "./util";
import { t } from "./i18n";
import { gzipSync } from "./zlib";
import { mergeSaveThreeWay } from "./save_merge";

export type SyncState = "synced" | "syncing" | "error" | "conflict" | "auth" | "paused";

export interface ConflictInfo {
  name: string;
  local: Uint8Array | null;
  serverVersion: number;
  serverDeleted: boolean;
  base?: Uint8Array | null;
}

export interface SyncSnapshot {
  state: SyncState;
  pending: number;
  pendingBytes: number;
  pendingNames: string[];
  progress: { name: string; sent: number; total: number } | null;
  conflictCount: number;
  lastSyncedAt: number;
  message: string;
  conflict: ConflictInfo | null;
}

interface BootLike {
  apiBase: string;
  game?: { key?: string };
  user?: { id?: number };
}

interface SyncedEntry {
  version: number;
  bytes?: Uint8Array;
  deleted: boolean;
}

interface Op {
  name: string;
  kind: "put" | "delete";
  data?: Uint8Array;
  base: number;
}

interface JournalRecord {
  name: string;
  deleted: boolean;
  baseVersion: number;
  data?: string;
  bytes?: ArrayBuffer;
  /** Monotonic write stamp used to pick the newer of a local and IDB copy. */
  savedAt?: number;
}

const LS_PREFIX = "__rmo_journal_v1__:";
const LS_PENDING_IDB_PREFIX = "__rmo_journal_pending_idb__:";
const IDB_NAME = "rmo-journal";
const IDB_STORE = "entries";
const LOCAL_JOURNAL_LIMIT = 1_000_000; // characters; larger payloads go to IndexedDB

let lastJournalStamp = 0;
function nextJournalStamp(): number {
  const base = Date.now() * 1000;
  lastJournalStamp = base > lastJournalStamp ? base : lastJournalStamp + 1;
  return lastJournalStamp;
}

// Prefer the browser's native gzip (off-main-thread, better ratio) and only
// fall back to the synchronous pure-JS encoder when unavailable.
async function compressGzip(data: Uint8Array): Promise<Uint8Array> {
  try {
    if (typeof CompressionStream !== "undefined" && typeof Blob !== "undefined" && typeof Response !== "undefined") {
      const stream = new Blob([data as unknown as BlobPart]).stream().pipeThrough(new CompressionStream("gzip"));
      const out = new Uint8Array(await new Response(stream).arrayBuffer());
      if (out.length) return out;
    }
  } catch {
    /* fall back to the JS implementation */
  }
  return gzipSync(data);
}

function openJournalDB(): Promise<IDBDatabase | null> {
  return new Promise((resolve) => {
    try {
      if (typeof indexedDB === "undefined") return resolve(null);
      const req = indexedDB.open(IDB_NAME, 1);
      req.onupgradeneeded = () => {
        const db = req.result;
        if (!db.objectStoreNames.contains(IDB_STORE)) db.createObjectStore(IDB_STORE, { keyPath: "name" });
      };
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => resolve(null);
      req.onblocked = () => resolve(null);
    } catch {
      resolve(null);
    }
  });
}

// Reuse one IndexedDB connection for journal reads/writes instead of opening
// and closing the database on every save mutation / acknowledgement.
let journalDBPromise: Promise<IDBDatabase | null> | null = null;

function journalDB(): Promise<IDBDatabase | null> {
  if (!journalDBPromise) {
    journalDBPromise = openJournalDB().then((db) => {
      if (!db) {
        journalDBPromise = null;
        return null;
      }
      const reset = () => {
        journalDBPromise = null;
      };
      try {
        db.addEventListener("versionchange", () => {
          try {
            db.close();
          } catch {
            /* ignore */
          }
          reset();
        });
        db.addEventListener("close", reset);
      } catch {
        /* ignore */
      }
      return db;
    });
  }
  return journalDBPromise;
}

async function idbPut(rec: JournalRecord): Promise<boolean> {
  const db = await journalDB();
  if (!db) return false;
  return await new Promise<boolean>((resolve) => {
    try {
      const tx = db.transaction(IDB_STORE, "readwrite");
      tx.objectStore(IDB_STORE).put(rec);
      tx.oncomplete = () => resolve(true);
      tx.onerror = () => resolve(false);
      tx.onabort = () => resolve(false);
    } catch {
      journalDBPromise = null;
      resolve(false);
    }
  });
}

async function idbDelete(name: string): Promise<void> {
  const db = await journalDB();
  if (!db) return;
  await new Promise<void>((resolve) => {
    try {
      const tx = db.transaction(IDB_STORE, "readwrite");
      tx.objectStore(IDB_STORE).delete(name);
      tx.oncomplete = () => resolve();
      tx.onerror = () => resolve();
      tx.onabort = () => resolve();
    } catch {
      journalDBPromise = null;
      resolve();
    }
  });
}

async function idbAll(): Promise<JournalRecord[] | null> {
  const db = await journalDB();
  if (!db) return null;
  return await new Promise<JournalRecord[] | null>((resolve) => {
    try {
      const tx = db.transaction(IDB_STORE, "readonly");
      const req = tx.objectStore(IDB_STORE).getAll();
      req.onsuccess = () => resolve((req.result as JournalRecord[]) || []);
      req.onerror = () => resolve(null);
    } catch {
      journalDBPromise = null;
      resolve(null);
    }
  });
}

export class Syncer {
  private vfs: VirtualFS;
  private apiBase: string;
  private synced = new Map<string, SyncedEntry>();
  private initial = new Map<string, { version: number; bytes?: Uint8Array; deleted: boolean }>();
  private forceOps = new Map<string, number>();
  private state: SyncState = "synced";
  private message = "";
  private timer: any = null;
  private running = false;
  private pulling = false;
  private retryDelay = 1000;
  private conflicts: ConflictInfo[] = [];
  private conflicted = new Set<string>();
  private dirtyJournal = new Set<string>();
  private dirtyJournalScheduled = false;
  private syncSoonScheduled = false;
  private lazyNames = new Set<string>();
  private requestTimeoutMs = 30000;
  private listeners = new Set<(s: SyncSnapshot) => void>();
  private started = false;
  private cachedOps: Op[] | null = null;
  // Pending ops indexed by name once built, so per-file local writes only
  // recompute that file instead of rescanning every save and comparing bytes.
  private pendingByName: Map<string, Op> | null = null;
  private lastSyncedAt = Date.now();
  private channel: BroadcastChannel | null = null;
  private tabId = Math.random().toString(36).slice(2);
  private peerChanged = false;
  private paused = false;
  private discarding = false;
  private progress: { name: string; sent: number; total: number } | null = null;
  private lockName = "";
  private touchedSinceStart = new Set<string>();
  private recoveryDone = false;
  private recoveryReady: Promise<void> | null = null;
  private resolveRecovery: (() => void) | null = null;
  private deferredLocalJournal = new Map<string, { rec: JournalRecord; bytes: Uint8Array | null }>();
  onRemoteFilesChanged?: (names: string[]) => void;
  onAutoMerged?: (name: string) => void;
  onWarn?: (message: string) => void;

  constructor(
    boot: BootLike,
    vfs: VirtualFS,
    initial: { name: string; version: number; bytes?: Uint8Array }[],
    tombstones: { name: string; version: number }[] = []
  ) {
    this.vfs = vfs;
    this.apiBase = boot.apiBase;
    for (const f of initial) {
      this.synced.set(f.name, { version: f.version, bytes: f.bytes, deleted: false });
      this.initial.set(f.name, { version: f.version, bytes: f.bytes, deleted: false });
      if (!f.bytes) this.lazyNames.add(f.name);
    }
    for (const t of tombstones) {
      this.synced.set(t.name, { version: t.version, deleted: true });
      this.initial.set(t.name, { version: t.version, deleted: true });
    }
    try {
      const gameKey = boot.game && boot.game.key;
      if (gameKey) this.lockName = `rmo-sync:${boot.user?.id ?? 0}:${gameKey}`;
      if (gameKey && typeof BroadcastChannel !== "undefined") {
        this.channel = new BroadcastChannel(`rmo-sync:${boot.user?.id ?? 0}:${gameKey}`);
        this.channel.onmessage = (ev) => this.onPeerMessage(ev);
      }
    } catch {
      this.channel = null;
    }
  }

  private async acquireSyncLock(): Promise<() => void> {
    const locks = typeof navigator !== "undefined" ? (navigator as any).locks : null;
    if (!locks || !this.lockName || typeof locks.request !== "function") return () => {};
    try {
      let release: () => void = () => {};
      await new Promise<void>((resolve, reject) => {
        const request = locks.request(this.lockName, { mode: "exclusive" }, () => {
          resolve();
          return new Promise<void>((done) => {
            release = done;
          });
        });
        if (request && typeof request.catch === "function") request.catch(reject);
      });
      return release;
    } catch {
      return () => {};
    }
  }

  private onPeerMessage(ev: MessageEvent) {
    const data = ev && ev.data;
    if (!data || data.type !== "files" || data.tab === this.tabId) return;
    if (this.state === "synced" && !this.pulling && !this.running) {
      void this.pullRemote();
    } else {
      this.peerChanged = true;
    }
  }

  private notifyPeers(name?: string) {
    if (!this.channel) return;
    try {
      this.channel.postMessage({ type: "files", tab: this.tabId, name: name || "" });
    } catch {
      /* channel closed or unsupported */
    }
  }

  subscribe(fn: (s: SyncSnapshot) => void): () => void {
    this.listeners.add(fn);
    fn(this.snapshot());
    return () => this.listeners.delete(fn);
  }

  snapshot(): SyncSnapshot {
    const ops = this.pendingOps();
    let pendingBytes = 0;
    for (const op of ops) if (op.kind === "put" && op.data) pendingBytes += op.data.length;
    return {
      state: this.state,
      pending: ops.length,
      pendingBytes,
      pendingNames: ops.map((op) => op.name),
      progress: this.progress ? { ...this.progress } : null,
      conflictCount: this.conflicts.length,
      lastSyncedAt: this.lastSyncedAt,
      message: this.message,
      conflict: this.conflicts[0] ?? null,
    };
  }

  private conflictMessage(c: ConflictInfo): string {
    return t("Save ") + c.name + t(" was modified in the cloud by another page or device");
  }

  private syncConflictState() {
    if (this.state === "auth") return;
    const c = this.conflicts[0];
    if (c) this.setState("conflict", this.conflictMessage(c));
  }

  /** Must be called whenever local files, synced state or forceOps change. */
  private invalidateOps(name?: string) {
    this.cachedOps = null;
    if (!name || !this.pendingByName) {
      if (!name) this.pendingByName = null;
      return;
    }
    const op = this.computePendingOp(name);
    if (op) this.pendingByName.set(name, op);
    else this.pendingByName.delete(name);
  }

  private emit() {
    const snap = this.snapshot();
    for (const fn of this.listeners) fn(snap);
  }

  private setState(state: SyncState, message = "") {
    if (this.state === state && this.message === message) return;
    this.state = state;
    this.message = message;
    if (state === "synced") this.lastSyncedAt = Date.now();
    this.emit();
  }

  /** Marks the runtime session as expired (e.g. a lazy save fetch returned 401). */
  markAuthExpired() {
    this.setState("auth", t("Runtime session expired; restart the game from the manager"));
  }

  /** Starts journal recovery (synchronous localStorage part runs before game scripts). */
  start() {
    if (this.started) return;
    this.started = true;
    this.touchedSinceStart.clear();
    this.recoverLocalJournal();
    this.invalidateOps();
    // Recover large IndexedDB journal entries before the first network sync pass.
    void this.recoverIDBJournal().finally(() => {
      this.invalidateOps();
      this.finishRecovery();
      if (this.pendingOps().length > 0) {
        this.setState("syncing");
        this.schedule(0);
      }
    });
  }

  private finishRecovery() {
    if (this.recoveryDone) return;
    this.recoveryDone = true;
    try {
      this.resolveRecovery?.();
    } catch {
      /* ignore */
    }
  }

  /** Resolves once asynchronous IndexedDB journal recovery has completed. */
  whenRecovered(timeoutMs = 5000): Promise<void> {
    if (this.recoveryDone) return Promise.resolve();
    if (!this.recoveryReady) {
      this.recoveryReady = new Promise<void>((resolve) => {
        this.resolveRecovery = resolve;
      });
    }
    if (timeoutMs <= 0) return this.recoveryReady;
    return Promise.race([
      this.recoveryReady,
      new Promise<void>((resolve) => {
        setTimeout(resolve, timeoutMs);
      }),
    ]);
  }

  /** Called by VirtualFS after a lazily loaded save file arrives from the server. */
  setLoadedFromServer(name: string, bytes: Uint8Array, version: number | null) {
    this.lazyNames.delete(name);
    const prev = this.synced.get(name);
    const v = version && version > 0 ? version : (prev?.version ?? 0);
    this.synced.set(name, { version: v, bytes, deleted: false });
    this.invalidateOps(name);
  }

  isPaused(): boolean {
    return this.paused;
  }

  setPaused(paused: boolean) {
    if (this.state === "auth") return;
    this.paused = !!paused;
    if (this.paused) {
      if (this.timer !== null) {
        clearTimeout(this.timer);
        this.timer = null;
      }
      this.setState("paused", t("Sync paused"));
    } else {
      this.retryDelay = 1000;
      if (this.conflicts.length) this.syncConflictState();
      else this.setState("syncing");
      this.schedule(0);
    }
  }

  /** Cancels one queued local save change and restores the last synced state. */
  cancelPending(name: string): boolean {
    if (!this.hasLocalChange(name) && !this.forceOps.has(name)) return false;
    this.dirtyJournal.delete(name);
    this.removeJournal(name);
    this.forceOps.delete(name);
    const idx = this.conflicts.findIndex((c) => c.name === name);
    if (idx >= 0) {
      this.conflicts.splice(idx, 1);
      this.conflicted.delete(name);
    }
    const s = this.synced.get(name);
    if (s && !s.deleted && s.bytes) {
      this.lazyNames.delete(name);
      this.vfs.setLocalFile(name, s.bytes);
    } else if (s && !s.deleted) {
      this.vfs.restoreLazySave(name, s.version);
      this.lazyNames.add(name);
    } else {
      this.lazyNames.delete(name);
      this.vfs.deleteLocalFile(name);
    }
    this.invalidateOps(name);
    if (this.conflicts.length) this.syncConflictState();
    else if (this.state === "conflict") {
      this.setState(this.pendingOps().length ? "syncing" : "synced");
      if (this.pendingOps().length) this.schedule(0);
    } else if (this.state === "syncing" && this.pendingOps().length === 0) {
      this.setState("synced");
    } else {
      this.emit();
    }
    return true;
  }

  /** Called by VirtualFS for each save-directory mutation. */
  markDirty(name: string) {
    if (this.discarding) return;
    this.touchedSinceStart.add(name);
    if (!this.vfs.isLazySave(name)) this.lazyNames.delete(name);
    const conflict = this.conflicts.find((c) => c.name === name);
    if (conflict) conflict.local = this.vfs.files.get(name) ?? null;
    this.invalidateOps(name);
    this.queueJournal(name);
    if (this.state === "auth") {
      this.emit();
      return;
    }
    if (this.paused) {
      this.emit();
      return;
    }
    if (this.state === "error") {
      this.emit();
      return;
    }
    if (this.state !== "syncing" && this.state !== "conflict") this.setState("syncing");
    this.scheduleSoon();
  }

  retryNow() {
    if (this.state === "error") this.syncNow();
  }

  /** Triggers an immediate sync pass (also clears a previous permanent error). */
  syncNow() {
    if (this.state === "auth") return;
    this.paused = false;
    this.retryDelay = 1000;
    if (this.state === "error" || this.state === "paused") {
      if (this.conflicts.length) this.syncConflictState();
      else this.setState("syncing");
    }
    this.schedule(0);
  }

  /** Resolve a conflict by overwriting the server with the local version. */
  resolveOverwrite() {
    if (this.state === "auth") return;
    const c = this.conflicts.shift();
    if (!c) return;
    this.conflicted.delete(c.name);
    this.forceOps.set(c.name, c.serverVersion);
    this.invalidateOps(c.name);
    this.retryDelay = 1000;
    if (this.conflicts.length) this.syncConflictState();
    else this.setState("syncing");
    this.schedule(0);
  }

  /** Resolve every queued conflict by overwriting the cloud with local copies. */
  resolveOverwriteAll() {
    if (this.state === "auth") return;
    const list = this.conflicts.splice(0, this.conflicts.length);
    if (!list.length) return;
    for (const c of list) {
      this.conflicted.delete(c.name);
      this.forceOps.set(c.name, c.serverVersion);
      this.invalidateOps(c.name);
    }
    this.retryDelay = 1000;
    this.setState("syncing");
    this.schedule(0);
  }

  /**
   * Resolve every queued conflict by adopting the current cloud versions.
   * Fetches all remote copies first so a network failure leaves the conflict
   * list untouched instead of applying a partial resolution.
   */
  async resolveUseServerAll(): Promise<boolean> {
    if (!this.conflicts.length) return true;
    const pending = this.conflicts.slice();
    const resolved: { c: ConflictInfo; localBefore: Uint8Array | null; bytes: Uint8Array | null; version: number }[] = [];
    let blocked = false;
    for (const c of pending) {
      const localBefore = this.vfs.files.get(c.name) ?? null;
      if (c.serverDeleted) {
        resolved.push({ c, localBefore, bytes: null, version: c.serverVersion });
        continue;
      }
      let fetched: { bytes: Uint8Array; version: number | null } | null;
      try {
        fetched = await this.fetchRemoteFileWithTimeout(c.name);
      } catch {
        if ((this.state as SyncState) === "auth") return false;
        return false;
      }
      if ((this.state as SyncState) === "auth") return false;
      if (!this.sameLocal(c.name, localBefore)) {
        blocked = true;
        continue;
      }
      if (!fetched) {
        // The cloud file was deleted after the conflict was recorded.
        resolved.push({ c, localBefore, bytes: null, version: c.serverVersion });
        continue;
      }
      resolved.push({
        c,
        localBefore,
        bytes: fetched.bytes,
        version: Number(fetched.version ?? c.serverVersion) || c.serverVersion,
      });
    }
    for (const r of resolved) {
      if (!this.conflicts.includes(r.c)) continue;
      if (!this.sameLocal(r.c.name, r.localBefore)) {
        blocked = true;
        continue;
      }
      const idx = this.conflicts.indexOf(r.c);
      if (idx >= 0) this.conflicts.splice(idx, 1);
      this.conflicted.delete(r.c.name);
      this.forceOps.delete(r.c.name);
      this.removeJournal(r.c.name);
      if (r.bytes) {
        this.lazyNames.delete(r.c.name);
        this.vfs.setLocalFile(r.c.name, r.bytes);
        this.synced.set(r.c.name, { version: r.version, bytes: r.bytes, deleted: false });
      } else {
        this.lazyNames.delete(r.c.name);
        this.vfs.deleteLocalFile(r.c.name);
        this.synced.set(r.c.name, { version: r.version, deleted: true });
      }
      this.invalidateOps(r.c.name);
    }
    this.retryDelay = 1000;
    if (this.conflicts.length) this.syncConflictState();
    else if (this.pendingOps().length) this.setState("syncing");
    else this.setState("synced");
    this.emit();
    if (this.pendingOps().length) this.schedule(0);
    return !blocked;
  }

  private sameLocal(name: string, before: Uint8Array | null): boolean {
    const current = this.vfs.files.get(name) ?? null;
    if (before === null || current === null) return before === current;
    return bytesEqual(current, before);
  }

  /**
   * Drops all locally journaled changes without uploading them. Used by the
   * "discard local changes and reload" conflict action so the startup journal
   * recovery cannot re-apply the discarded writes after the reload.
   */
  async discardPending(): Promise<void> {
    this.discarding = true;
    this.dirtyJournal.clear();
    await this.enqueueJournal(async () => {
      try {
        const keys: string[] = [];
        for (let i = 0; i < localStorage.length; i++) {
          const k = localStorage.key(i);
          if (k && (k.startsWith(LS_PREFIX) || k.startsWith(LS_PENDING_IDB_PREFIX))) keys.push(k);
        }
        for (const k of keys) localStorage.removeItem(k);
      } catch {
        /* localStorage unavailable */
      }
      try {
        const db = await journalDB();
        if (db) {
          await new Promise<void>((resolve) => {
            try {
              const tx = db.transaction(IDB_STORE, "readwrite");
              tx.objectStore(IDB_STORE).clear();
              tx.oncomplete = () => resolve();
              tx.onerror = () => resolve();
              tx.onabort = () => resolve();
            } catch {
              resolve();
            }
          });
        }
      } catch {
        /* IndexedDB unavailable */
      }
    });
  }

  private hasLocalChange(name: string): boolean {
    if (this.lazyNames.has(name) && !this.vfs.files.has(name)) return false;
    const l = this.vfs.files.get(name);
    const s = this.synced.get(name);
    if (l) {
      if (!s || s.deleted) return true;
      return !s.bytes || !bytesEqual(l, s.bytes);
    }
    return !!s && !s.deleted;
  }

  private async fetchRemoteFileWithTimeout(name: string): Promise<{ bytes: Uint8Array; version: number | null } | null> {
    const controller = typeof AbortController !== "undefined" ? new AbortController() : null;
    const timeout =
      controller && this.requestTimeoutMs > 0
        ? setTimeout(() => {
            try {
              controller.abort();
            } catch {
              /* ignore */
            }
          }, this.requestTimeoutMs)
        : null;
    try {
      const res = await fetch(`${this.apiBase}/files/${encodeURIComponent(name)}`, {
        method: "GET",
        credentials: "same-origin",
        cache: "no-store",
        headers: { "Accept-Language": runtimeAcceptLanguage() },
        signal: controller?.signal,
      });
      if (res.status === 404) return null;
      if (res.status === 401) {
        this.setState("auth", t("Runtime session expired; restart the game from the manager"));
        return null;
      }
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const bytes = new Uint8Array(await res.arrayBuffer());
      const v = Number(res.headers?.get?.("X-RMO-Version"));
      return { bytes, version: Number.isFinite(v) && v > 0 ? v : null };
    } finally {
      if (timeout !== null) clearTimeout(timeout);
    }
  }

  /** Fetches the current cloud copy of a save file (used to inspect/rescue conflicts). */
  async fetchServerCopy(name: string): Promise<Uint8Array | null> {
    const file = await this.fetchRemoteFileWithTimeout(name);
    return file ? file.bytes : null;
  }

  /**
   * Pulls save files changed in the cloud since this page opened (best-effort).
   * Only files without pending local modifications are updated; local edits
   * still go through the normal upload/conflict path.
   */
  async pullRemote(): Promise<void> {
    if (this.pulling || this.running || this.paused || this.state === "auth") return;
    if (this.state === "conflict" || this.state === "error" || this.state === "syncing") return;
    this.pulling = true;
    const releaseLock = await this.acquireSyncLock();
    const controller = typeof AbortController !== "undefined" ? new AbortController() : null;
    const timeout =
      controller && this.requestTimeoutMs > 0
        ? setTimeout(() => {
            try {
              controller.abort();
            } catch {
              /* ignore */
            }
          }, this.requestTimeoutMs)
        : null;
    let changed = false;
    const changedNames: string[] = [];
    try {
      const res = await fetch(`${this.apiBase}/files`, {
        method: "GET",
        credentials: "same-origin",
        cache: "no-store",
        headers: { "Accept-Language": runtimeAcceptLanguage() },
        signal: controller?.signal,
      });
      if (timeout !== null) clearTimeout(timeout);
      if (res.status === 401) {
        this.setState("auth", t("Runtime session expired; restart the game from the manager"));
        return;
      }
      if (!res.ok) return;
      const data = (await res.json().catch(() => ({}))) as { files?: { name?: string; version?: number; deleted?: boolean }[] };
      const remote = new Map<string, { version: number; deleted: boolean }>();
      for (const m of data.files || []) {
        if (!m || typeof m.name !== "string") continue;
        remote.set(m.name, { version: Number(m.version) || 0, deleted: !!m.deleted });
      }
      const names = new Set<string>([...this.synced.keys(), ...remote.keys()]);
      for (const name of names) {
        if ((this.state as SyncState) === "auth" || (this.state as SyncState) === "conflict") break;
        if (this.hasLocalChange(name)) {
          // Local edits may arrive while earlier files in this pull were
          // fetched; keep the pending-op cache in sync for them.
          this.invalidateOps(name);
          continue;
        }
        const meta = remote.get(name);
        if (!meta) continue;
        const s = this.synced.get(name);
        if (meta.deleted) {
          if (!s) {
            // Remember tombstones we have never seen so a later local create
            // uses the tombstone version as its base instead of 0.
            this.synced.set(name, { version: meta.version, deleted: true });
            this.invalidateOps(name);
            changed = true;
          } else if (s.deleted) {
            if (s.version !== meta.version) {
              this.synced.set(name, { version: meta.version, deleted: true });
              this.invalidateOps(name);
              changed = true;
            }
          } else if (s.version !== meta.version) {
            this.lazyNames.delete(name);
            this.vfs.deleteLocalFile(name);
            this.synced.set(name, { version: meta.version, deleted: true });
            this.invalidateOps(name);
            changed = true;
            changedNames.push(name);
          }
          continue;
        }
        if (s && !s.deleted && s.version === meta.version) continue;
        const fetched = await this.fetchRemoteFileWithTimeout(name);
        if (!fetched) {
          if ((this.state as SyncState) === "auth") break;
          continue;
        }
        if (this.hasLocalChange(name)) {
          this.invalidateOps(name);
          continue;
        }
        const version = fetched.version ?? meta.version;
        this.lazyNames.delete(name);
        if (s && !s.deleted && s.bytes && bytesEqual(fetched.bytes, s.bytes)) {
          this.synced.set(name, { version, bytes: s.bytes, deleted: false });
          this.invalidateOps(name);
        } else {
          this.vfs.setLocalFile(name, fetched.bytes);
          this.synced.set(name, { version, bytes: fetched.bytes, deleted: false });
          this.invalidateOps(name);
          changedNames.push(name);
        }
        changed = true;
      }
    } catch {
      /* best-effort; focus/online events will retry */
    } finally {
      if (changed) {
        this.emit();
        if (changedNames.length) {
          try {
            this.onRemoteFilesChanged?.(changedNames);
          } catch {
            /* ignore listener errors */
          }
        }
      }
      if (timeout !== null) clearTimeout(timeout);
      releaseLock();
      this.pulling = false;
    }
  }

  async waitIdle(timeoutMs: number): Promise<boolean> {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      if (this.paused) return false;
      if (!this.running && this.state === "synced" && this.pendingOps().length === 0) return true;
      if (this.state === "conflict" || this.state === "auth" || this.state === "error") return false;
      await new Promise((r) => setTimeout(r, 40));
    }
    return false;
  }

  // ---------- journal ----------

  private journalQueue: Promise<void> = Promise.resolve();

  private enqueueJournal(task: () => Promise<void>): Promise<void> {
    const run = this.journalQueue.then(task, task).catch(() => {});
    this.journalQueue = run;
    return run;
  }

  private warnJournal(message: string) {
    try {
      this.onWarn?.(message);
    } catch {
      /* ignore listener errors */
    }
  }

  private writeJournal(name: string): Promise<void> {
    if (this.discarding) return Promise.resolve();
    const local = this.vfs.files.get(name);
    const synced = this.synced.get(name);
    // A file created and removed before it was ever synced (e.g. MZ's
    // transient `.rmmzsave_` backup while saving) has nothing to sync or
    // recover; drop any journal state instead of poisoning the next boot.
    if (!local && !synced) {
      void this.removeJournal(name);
      return Promise.resolve();
    }
    if (!local && synced?.deleted) {
      void this.removeJournal(name);
      return Promise.resolve();
    }
    const baseVersion = synced?.version ?? 0;
    const rec: JournalRecord = { name, deleted: !local, baseVersion, savedAt: nextJournalStamp() };
    if (local && local.length <= LOCAL_JOURNAL_LIMIT) {
      rec.data = bytesToBase64(local);
      try {
        localStorage.setItem(LS_PREFIX + name, JSON.stringify(rec));
        try {
          localStorage.removeItem(LS_PENDING_IDB_PREFIX + name);
        } catch {
          /* ignore */
        }
        return this.enqueueJournal(async () => {
          await idbDelete(name);
        });
      } catch {
        // Quota exceeded or storage blocked: fall through to IndexedDB and
        // keep any previous localStorage record until IndexedDB succeeds.
        delete rec.data;
      }
    }
    if (local) rec.bytes = local.buffer.slice(local.byteOffset, local.byteOffset + local.byteLength) as ArrayBuffer;
    if (!local) {
      // A deletion supersedes any older localStorage fallback copy.
      try {
        localStorage.removeItem(LS_PREFIX + name);
      } catch {
        /* ignore */
      }
    }
    const stamp = String(rec.savedAt);
    try {
      localStorage.setItem(LS_PENDING_IDB_PREFIX + name, stamp);
    } catch {
      // If even the tiny marker cannot be stored, drop the older local record
      // so it cannot shadow the IndexedDB copy after a reload.
      try {
        localStorage.removeItem(LS_PREFIX + name);
        localStorage.setItem(LS_PENDING_IDB_PREFIX + name, stamp);
      } catch {
        /* ignore */
      }
    }
    return this.enqueueJournal(async () => {
      const ok = await idbPut(rec);
      try {
        // Only clear the local fallback/marker belonging to this write; a
        // newer journal write may already have replaced them.
        if (localStorage.getItem(LS_PENDING_IDB_PREFIX + name) === stamp) {
          if (ok) localStorage.removeItem(LS_PREFIX + name);
          localStorage.removeItem(LS_PENDING_IDB_PREFIX + name);
        }
      } catch {
        /* ignore */
      }
      if (!ok) {
        this.warnJournal("无法将待同步存档写入浏览器本地日志，请保持页面打开直到同步完成");
      }
    });
  }

  private removeJournal(name: string): Promise<void> {
    this.dirtyJournal.delete(name);
    try {
      localStorage.removeItem(LS_PREFIX + name);
      localStorage.removeItem(LS_PENDING_IDB_PREFIX + name);
    } catch {
      /* ignore */
    }
    return this.enqueueJournal(async () => {
      await idbDelete(name);
    });
  }

  private addRecoveredConflict(name: string, local: Uint8Array | null, serverVersion: number, serverDeleted: boolean) {
    this.lazyNames.delete(name);
    if (local) this.vfs.setLocalFile(name, local);
    else this.vfs.deleteLocalFile(name);
    this.conflicted.add(name);
    if (!this.conflicts.some((c) => c.name === name)) {
      this.conflicts.push({ name, local, serverVersion, serverDeleted });
    }
    this.invalidateOps(name);
    this.syncConflictState();
  }

  private applyRecovered(rec: JournalRecord, bytes: Uint8Array | null): boolean {
    const name = rec.name;
    const server = this.initial.get(name);
    if (rec.deleted) {
      // Only an active server file with the same version can be deleted by recovery.
      if (server && !server.deleted && server.version === rec.baseVersion) {
        this.lazyNames.delete(name);
        this.vfs.deleteLocalFile(name);
        return true;
      }
      if (server && !server.deleted) {
        // Keep the pending deletion journal and let the user resolve the conflict.
        this.addRecoveredConflict(name, null, server.version, false);
        return true;
      }
      this.removeJournal(name);
      return false;
    }
    if (!bytes) {
      this.removeJournal(name);
      return false;
    }
    // A matching tombstone version means the file was recreated after a delete.
    if (server && server.deleted) {
      if (server.version === rec.baseVersion) {
        this.lazyNames.delete(name);
        this.vfs.setLocalFile(name, bytes);
        return true;
      }
      this.addRecoveredConflict(name, bytes, server.version, true);
      return true;
    }
    if (!server) {
      if (rec.baseVersion === 0) {
        this.lazyNames.delete(name);
        this.vfs.setLocalFile(name, bytes);
        return true;
      }
      this.addRecoveredConflict(name, bytes, 0, true);
      return true;
    }
    if (server.version === rec.baseVersion) {
      if (!bytesEqual(server.bytes, bytes)) {
        this.lazyNames.delete(name);
        this.vfs.setLocalFile(name, bytes);
        return true;
      }
      this.removeJournal(name);
      return false;
    }
    if (server.bytes && bytesEqual(server.bytes, bytes)) {
      this.removeJournal(name);
      return false;
    }
    this.addRecoveredConflict(name, bytes, server.version, false);
    return true;
  }

  private recoverLocalJournal() {
    this.deferredLocalJournal.clear();
    try {
      const keys: string[] = [];
      for (let i = 0; i < localStorage.length; i++) {
        const k = localStorage.key(i);
        if (k && k.startsWith(LS_PREFIX)) keys.push(k);
      }
      for (const k of keys) {
        try {
          const rec = JSON.parse(localStorage.getItem(k) || "null") as JournalRecord | null;
          if (!rec || typeof rec.name !== "string") {
            localStorage.removeItem(k);
            continue;
          }
          const bytes = rec.deleted ? null : base64ToBytes(rec.data || "");
          // A pending-IDB marker means a newer IndexedDB record may supersede
          // this local fallback; resolve both after IDB recovery completes.
          if (localStorage.getItem(LS_PENDING_IDB_PREFIX + rec.name) !== null) {
            this.deferredLocalJournal.set(rec.name, { rec, bytes });
            continue;
          }
          this.applyRecovered(rec, bytes);
        } catch {
          localStorage.removeItem(k);
        }
      }
    } catch {
      /* localStorage unavailable */
    }
  }

  private clearPendingMarker(name: string) {
    try {
      localStorage.removeItem(LS_PENDING_IDB_PREFIX + name);
    } catch {
      /* ignore */
    }
  }

  private async recoverIDBJournal() {
    const localNames = new Set<string>();
    const pendingNames = new Set<string>();
    try {
      for (let i = 0; i < localStorage.length; i++) {
        const k = localStorage.key(i);
        if (!k) continue;
        if (k.startsWith(LS_PREFIX)) localNames.add(k.slice(LS_PREFIX.length));
        else if (k.startsWith(LS_PENDING_IDB_PREFIX)) pendingNames.add(k.slice(LS_PENDING_IDB_PREFIX.length));
      }
    } catch {
      /* ignore */
    }
    const recs = await idbAll();
    const handledPending = new Set<string>();
    if (recs) {
      for (const rec of recs) {
        if (!rec || typeof rec.name !== "string") continue;
        if (this.touchedSinceStart.has(rec.name)) {
          // A newer write occurred while IndexedDB was opening; its journal
          // write is authoritative and must not be replaced or cleaned up by
          // the older recovered snapshot.
          continue;
        }
        const pendingLocal = this.deferredLocalJournal.get(rec.name);
        if (pendingLocal || pendingNames.has(rec.name)) {
          handledPending.add(rec.name);
          const localStamp = pendingLocal?.rec.savedAt ?? 0;
          const idbStamp = rec.savedAt ?? 0;
          if (pendingLocal && localStamp >= idbStamp) {
            this.clearPendingMarker(rec.name);
            this.applyRecovered(pendingLocal.rec, pendingLocal.bytes);
            void this.enqueueJournal(async () => {
              await idbDelete(rec.name);
            });
          } else {
            try {
              localStorage.removeItem(LS_PREFIX + rec.name);
            } catch {
              /* ignore */
            }
            this.clearPendingMarker(rec.name);
            const bytes = rec.deleted ? null : new Uint8Array(rec.bytes || new ArrayBuffer(0));
            this.applyRecovered(rec, bytes);
          }
          continue;
        }
        if (localNames.has(rec.name)) continue;
        // Never overwrite a save the game modified after startup began; the newer
        // writeJournal call is already queued and will persist the current bytes.
        const bytes = rec.deleted ? null : new Uint8Array(rec.bytes || new ArrayBuffer(0));
        this.applyRecovered(rec, bytes);
      }
      // Pending markers with no IndexedDB record: fall back to the local copy.
      for (const name of pendingNames) {
        if (handledPending.has(name) || this.touchedSinceStart.has(name)) continue;
        const local = this.deferredLocalJournal.get(name);
        this.clearPendingMarker(name);
        if (local) this.applyRecovered(local.rec, local.bytes);
      }
    } else {
      // IndexedDB unavailable: recover the local fallback without discarding
      // the marker so a later boot can still compare against the IDB copy.
      for (const [name, local] of this.deferredLocalJournal) {
        if (!this.touchedSinceStart.has(name)) this.applyRecovered(local.rec, local.bytes);
      }
    }
    await this.journalQueue;
  }

  // ---------- sync loop ----------

  private schedule(delay: number) {
    if (this.state === "auth" || this.paused) return;
    if (this.timer !== null) clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      this.timer = null;
      void this.run();
    }, delay);
  }

  // scheduleSoon starts the sync in a microtask after the current save
  // mutation stack (and the queued journal write) instead of waiting for a
  // timer task, which can be delayed by a slow game frame under heavy scenes.
  private scheduleSoon() {
    if (this.state === "auth" || this.paused) return;
    if (this.syncSoonScheduled) return;
    this.syncSoonScheduled = true;
    const start = () => {
      this.syncSoonScheduled = false;
      if (this.state === "auth" || this.paused || this.running) return;
      if (this.timer !== null) {
        clearTimeout(this.timer);
        this.timer = null;
      }
      void this.run();
    };
    try {
      if (typeof queueMicrotask === "function") queueMicrotask(start);
      else Promise.resolve().then(start);
    } catch {
      start();
    }
  }

  /**
   * Coalesces synchronous save-directory mutation bursts (notably MZ's
   * rename/write/unlink backup dance) into one journal flush next microtask.
   * Intermediate/transient names that are gone before the flush never reach
   * localStorage or the sync queue.
   */
  private queueJournal(name: string) {
    this.dirtyJournal.add(name);
    if (this.dirtyJournalScheduled) return;
    this.dirtyJournalScheduled = true;
    const flush = () => {
      this.dirtyJournalScheduled = false;
      const names = Array.from(this.dirtyJournal);
      this.dirtyJournal.clear();
      for (const dirty of names) void this.writeJournal(dirty);
    };
    try {
      if (typeof queueMicrotask === "function") queueMicrotask(flush);
      else Promise.resolve().then(flush);
    } catch {
      flush();
    }
  }

  private computePendingOp(name: string): Op | null {
    const l = this.vfs.files.get(name);
    const s = this.synced.get(name);
    const forced = this.forceOps.get(name);
    if (forced !== undefined) {
      return l ? { name, kind: "put", data: l, base: forced } : { name, kind: "delete", base: forced };
    }
    if (this.conflicted.has(name)) return null;
    if (this.lazyNames.has(name) && !l) return null;
    if (l) {
      if (!s) return { name, kind: "put", data: l, base: 0 };
      if (s.deleted) return { name, kind: "put", data: l, base: s.version };
      if (!s.bytes || !bytesEqual(l, s.bytes)) return { name, kind: "put", data: l, base: s.version };
      return null;
    }
    if (s && !s.deleted) return { name, kind: "delete", base: s.version };
    return null;
  }

  private pendingOps(): Op[] {
    if (this.cachedOps) return this.cachedOps;
    if (this.pendingByName) {
      const ops = Array.from(this.pendingByName.values());
      this.cachedOps = ops;
      return ops;
    }
    const names = new Set<string>();
    for (const n of this.vfs.files.keys()) names.add(n);
    for (const n of this.synced.keys()) names.add(n);
    for (const n of this.forceOps.keys()) names.add(n);
    const ops: Op[] = [];
    const byName = new Map<string, Op>();
    for (const name of names) {
      const op = this.computePendingOp(name);
      if (op) {
        ops.push(op);
        byName.set(name, op);
      }
    }
    this.pendingByName = byName;
    this.cachedOps = ops;
    return ops;
  }

  private async run() {
    if (this.running || this.paused || this.state === "auth") return;
    this.running = true;
    const releaseLock = await this.acquireSyncLock();
    let failed = false;
    try {
      for (let guard = 0; guard < 1000; guard++) {
        const ops = this.pendingOps();
        if (ops.length === 0) {
          if ((this.state as SyncState) !== "auth") {
            this.retryDelay = 1000;
            if (this.conflicts.length) this.syncConflictState();
            else this.setState("synced");
          }
          break;
        }
        if (this.state !== "syncing" && this.state !== "conflict") this.setState("syncing");
        let stop = false;
        for (const op of ops) {
          const ok = await this.execute(op);
          if (!ok) {
            stop = true;
            break;
          }
        }
        if (stop) break;
      }
    } catch (err: any) {
      failed = true;
      this.setState("error", networkMessage(err));
      this.schedule(this.retryDelay);
      this.retryDelay = Math.min(this.retryDelay * 2, 10000);
    } finally {
      releaseLock();
      this.running = false;
      if (!failed && this.state === "syncing" && !this.timer && this.pendingOps().length === 0) {
        this.setState(this.conflicts.length ? "conflict" : "synced", this.conflicts.length ? this.conflictMessage(this.conflicts[0]) : "");
      }
      this.emit();
      if (!failed && this.state === "syncing" && this.pendingOps().length > 0 && !this.timer) {
        this.schedule(0);
      }
      if (this.peerChanged) {
        this.peerChanged = false;
        if (this.state === "synced" && !this.pulling && !this.running) void this.pullRemote();
      }
    }
  }

  private async execute(op: Op): Promise<boolean> {
    const url = `${this.apiBase}/files/${encodeURIComponent(op.name)}`;
    const headers: Record<string, string> = {
      "X-RMO-Base-Version": String(op.base),
      "Accept-Language": runtimeAcceptLanguage(),
    };
    const controller = typeof AbortController !== "undefined" ? new AbortController() : null;
    const timeout =
      controller && this.requestTimeoutMs > 0
        ? setTimeout(() => {
            try {
              controller.abort();
            } catch {
              /* ignore */
            }
          }, this.requestTimeoutMs)
        : null;
    let res: Response;
    try {
      if (op.kind === "put" && op.data && op.data.length > 512 * 1024) {
        res = (await this.uploadChunked(op)) as any;
      } else if (op.kind === "put") {
        headers["Content-Type"] = "application/octet-stream";
        let requestBody: any = op.data;
        if (op.data && op.data.length > 8192) {
          try {
            const gz = await compressGzip(op.data);
            if (gz.length + 32 < op.data.length) {
              requestBody = gz;
              headers["X-RMO-Encoding"] = "gzip";
            }
          } catch {
            /* fall back to plain upload */
          }
        }
        res = await fetch(url, {
          method: "PUT",
          credentials: "same-origin",
          headers,
          body: requestBody as BodyInit,
          signal: controller?.signal,
        });
      } else {
        res = await fetch(url, { method: "DELETE", credentials: "same-origin", headers, signal: controller?.signal });
      }
    } catch (err: any) {
      if (controller?.signal.aborted) throw new Error(t("Request timed out"));
      throw err;
    } finally {
      if (timeout !== null) clearTimeout(timeout);
    }
    if (res.status === 409) {
      const info = (await res.json().catch(() => ({}))) as { version?: number; deleted?: boolean };
      this.forceOps.delete(op.name);
      if (op.kind === "put" && !info.deleted) {
        const merged = await this.tryAutoMergeWithServer(op.name, info.version || 0);
        if ((this.state as SyncState) === "auth") return false;
        if (merged) {
          this.synced.set(op.name, { version: merged.serverVersion, bytes: merged.serverBytes, deleted: false });
          this.vfs.setLocalFile(op.name, merged.mergedBytes);
          this.writeJournal(op.name);
          this.invalidateOps(op.name);
          try {
            this.onAutoMerged?.(op.name);
          } catch {
            /* ignore listener errors */
          }
          return true;
        }
      }
      this.conflicted.add(op.name);
      const conflict: ConflictInfo = {
        name: op.name,
        local: this.vfs.files.get(op.name) ?? null,
        serverVersion: info.version ?? 0,
        serverDeleted: info.deleted !== false,
        base: this.synced.get(op.name)?.bytes ?? null,
      };
      this.conflicts.push(conflict);
      this.invalidateOps(op.name);
      // Keep syncing unrelated files; only this file waits for user action.
      this.syncConflictState();
      return true;
    }
    if (res.status === 401) {
      this.forceOps.delete(op.name);
      this.invalidateOps(op.name);
      this.setState("auth", t("Runtime session expired; restart the game from the manager"));
      return false;
    }
    if (res.status >= 400 && res.status < 500 && res.status !== 408 && res.status !== 429) {
      let msg = `HTTP ${res.status}`;
      try {
        const j = await res.json();
        if (j && j.error) msg = j.error;
      } catch {
        /* ignore */
      }
      this.forceOps.delete(op.name);
      this.invalidateOps(op.name);
      this.setState("error", t("Sync failed: ") + msg);
      return false;
    }
    if (!res.ok) {
      let msg = `HTTP ${res.status}`;
      try {
        const j = await res.json();
        if (j && j.error) msg = j.error;
      } catch {
        /* ignore */
      }
      throw new Error(msg);
    }
    let meta: { version?: number } = {};
    try {
      meta = await res.json();
    } catch {
      /* ignore */
    }
    if (op.kind === "put") {
      const versions = Number(meta.version ?? op.base + 1);
      this.synced.set(op.name, { version: versions, bytes: op.data, deleted: false });
      this.forceOps.delete(op.name);
    } else {
      const versions = Number(meta.version ?? op.base + 1);
      this.synced.set(op.name, { version: versions, deleted: true });
      this.forceOps.delete(op.name);
    }
    this.invalidateOps(op.name);
    // The server acknowledgement is durable; clearing the local journal
    // (IndexedDB delete) must not delay reporting the synced state.
    void this.refreshJournalAfterAck(op);
    this.notifyPeers(op.name);
    return true;
  }

  private async timedFetch(url: string, init: RequestInit): Promise<Response> {
    const controller = typeof AbortController !== "undefined" ? new AbortController() : null;
    const timeout =
      controller && this.requestTimeoutMs > 0
        ? setTimeout(() => {
            try {
              controller.abort();
            } catch {
              /* ignore */
            }
          }, this.requestTimeoutMs)
        : null;
    try {
      return await fetch(url, { ...init, signal: controller?.signal });
    } catch (err: any) {
      if (controller?.signal.aborted) throw new Error(t("Request timed out"));
      throw err;
    } finally {
      if (timeout !== null) clearTimeout(timeout);
    }
  }

  private async uploadChunked(op: Op): Promise<{ status: number; ok: boolean; json: () => Promise<any> }> {
    const raw = op.data!;
    let data = raw;
    let encoding = "";
    try {
      const gz = await compressGzip(raw);
      if (gz.length + 32 < raw.length) {
        data = gz;
        encoding = "gzip";
      }
    } catch {
      /* upload raw */
    }
    const chunkSize = 512 * 1024;
    this.progress = { name: op.name, sent: 0, total: data.length };
    this.emit();
    try {
      return await this.uploadChunkedInner(op, data, chunkSize, encoding);
    } finally {
      this.progress = null;
      this.emit();
    }
  }

  private async uploadChunkedInner(
    op: Op,
    data: Uint8Array,
    chunkSize: number,
    encoding = ""
  ): Promise<{ status: number; ok: boolean; json: () => Promise<any> }> {
    const startRes = await this.timedFetch(`${this.apiBase}/uploads`, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json", "Accept-Language": runtimeAcceptLanguage() },
      body: JSON.stringify({
        name: op.name,
        base_version: op.base,
        total_size: data.length,
        reason: "game",
        encoding,
      }),
    });
    if (!startRes.ok) return startRes as any;
    const start = (await startRes.json().catch(() => ({}))) as { id?: string; received?: number };
    if (!start.id) throw new Error("invalid upload session response");
    let offset = Math.max(0, Math.min(Number(start.received) || 0, data.length));
    if (this.progress) {
      this.progress.sent = offset;
      this.emit();
    }
    while (offset < data.length) {
      const end = Math.min(data.length, offset + chunkSize);
      const chunkRes = await this.timedFetch(`${this.apiBase}/uploads/${encodeURIComponent(start.id)}`, {
        method: "PUT",
        credentials: "same-origin",
        headers: {
          "Content-Type": "application/octet-stream",
          "X-RMO-Chunk-Offset": String(offset),
          "Accept-Language": runtimeAcceptLanguage(),
        },
        body: data.subarray(offset, end) as unknown as BodyInit,
      });
      if (chunkRes.status === 409) {
        const j = (await chunkRes.json().catch(() => ({}))) as { received?: number; code?: string };
        if (typeof j.received === "number" && j.received > offset && j.received <= data.length) {
          offset = j.received;
          continue;
        }
        return { status: 409, ok: false, json: async () => j };
      }
      if (!chunkRes.ok) return chunkRes as any;
      const j = (await chunkRes.json().catch(() => ({}))) as {
        received?: number;
        completed?: boolean;
        version?: number;
        save?: { version?: number };
      };
      if (j.completed) {
        const version = typeof j.version === "number" ? j.version : j.save?.version;
        return { status: 200, ok: true, json: async () => ({ version }) };
      }
      const next = typeof j.received === "number" ? j.received : end;
      if (next <= offset) throw new Error("upload stalled");
      offset = next;
      if (this.progress) {
        this.progress.sent = offset;
        this.emit();
      }
    }
    throw new Error("upload did not complete");
  }

  private async tryAutoMergeWithServer(
    name: string,
    serverVersionHint: number
  ): Promise<{ mergedBytes: Uint8Array; serverBytes: Uint8Array; serverVersion: number } | null> {
    const base = this.synced.get(name);
    const localBytes = this.vfs.files.get(name);
    if (!base || base.deleted || !base.bytes || !localBytes || !base.bytes.length) return null;
    let fetched: { bytes: Uint8Array; version: number | null } | null;
    try {
      fetched = await this.fetchRemoteFileWithTimeout(name);
    } catch {
      return null;
    }
    if ((this.state as SyncState) === "auth") return null;
    if (!fetched || !fetched.bytes.length) return null;
    // The game may have saved again while the server copy was being fetched.
    if (!this.sameLocal(name, localBytes)) return null;
    const serverBytes = fetched.bytes;
    const serverVersion = fetched.version ?? serverVersionHint;
    if (!serverVersion) return null;
    if (bytesEqual(base.bytes, localBytes) && bytesEqual(base.bytes, serverBytes)) return null;
    const mergedBytes = mergeSaveThreeWay(base.bytes, localBytes, serverBytes);
    if (!mergedBytes) return null;
    return { mergedBytes, serverBytes, serverVersion };
  }

  /**
   * Attempts a three-way merge for the first pending conflict using the common
   * base snapshot. Returns true when the merged result was scheduled for upload.
   */
  async resolveMergedConflict(): Promise<boolean> {
    const c = this.conflicts[0];
    if (!c || c.serverDeleted || this.state === "auth") return false;
    const localBytes = this.vfs.files.get(c.name) ?? null;
    if (!localBytes) return false;
    const base = c.base || this.synced.get(c.name)?.bytes || null;
    if (!base || !base.length) return false;
    let fetched: { bytes: Uint8Array; version: number | null } | null;
    try {
      fetched = await this.fetchRemoteFileWithTimeout(c.name);
    } catch {
      return false;
    }
    if ((this.state as SyncState) === "auth") return false;
    if (!fetched || !fetched.bytes.length) return false;
    if (this.conflicts[0] !== c || !this.conflicted.has(c.name)) return false;
    if (!this.sameLocal(c.name, localBytes)) {
      c.local = this.vfs.files.get(c.name) ?? null;
      this.emit();
      return false;
    }
    const serverVersion = Number(fetched.version ?? c.serverVersion) || 0;
    const merged = mergeSaveThreeWay(base, localBytes, fetched.bytes);
    if (!merged) return false;
    this.synced.set(c.name, { version: serverVersion, bytes: fetched.bytes, deleted: false });
    this.vfs.setLocalFile(c.name, merged);
    const idx = this.conflicts.indexOf(c);
    if (idx >= 0) this.conflicts.splice(idx, 1);
    this.conflicted.delete(c.name);
    this.forceOps.set(c.name, serverVersion);
    this.writeJournal(c.name);
    this.invalidateOps(c.name);
    if (this.conflicts.length) this.syncConflictState();
    else this.setState("syncing");
    this.emit();
    void this.run();
    return true;
  }

  /** Removes the journal only if the local state still matches what was acknowledged. */
  private async refreshJournalAfterAck(op: Op) {
    const local = this.vfs.files.get(op.name);
    const stillMatches = op.kind === "put" ? !!local && !!op.data && bytesEqual(local, op.data) : !local;
    if (stillMatches) await this.removeJournal(op.name);
    else this.writeJournal(op.name);
  }
}

function networkMessage(err: any): string {
  const m = err && err.message ? String(err.message) : t("Network error");
  return t("Sync failed: ") + m;
}
