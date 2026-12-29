import { decodeValue, encodeValue, encodeValueAsync, utf8ByteLength } from "./storage_codec";
export { decodeValue, encodeValue, encodeValueAsync, utf8ByteLength } from "./storage_codec";
import { runtimeAcceptLanguage } from "./util";
import { logicalIDBName } from "./scope_storage";

// Cloud sync for plugin persistence data:
// - localStorage keys not owned by RMO itself are synced as "ls:<key>".
// - IndexedDB records (used by localforage and similar plugins) are synced
//   generically as "idb:<db>/<store>/<encoded key>" plus "idbmeta:..." entries
//   describing object stores so a fresh browser can recreate them.
// Versions are per key; boot data is applied before game scripts run so
// localStorage-based plugins see cloud data immediately.

export interface StorageBootEntry {
  key: string;
  value: string;
  version: number;
}

interface StorageLimitsBoot {
  maxEntries?: number;
  maxTotalBytes?: number;
  maxValueBytes?: number;
}

interface BootStorage {
  apiBase: string;
  storage?: StorageBootEntry[];
  storageLimits?: StorageLimitsBoot;
  game?: { key?: string };
  user?: { id?: number };
}

interface ServerEntry {
  value: string;
  version: number;
  bytes?: number;
}

function containsBlobValue(v: any, seen: Set<any> = new Set()): boolean {
  if (typeof Blob !== "undefined" && v instanceof Blob) return true;
  if (
    v === null ||
    typeof v !== "object" ||
    v instanceof Date ||
    v instanceof RegExp ||
    v instanceof ArrayBuffer ||
    ArrayBuffer.isView(v)
  ) {
    return false;
  }
  if (seen.has(v)) return false;
  seen.add(v);
  try {
    if (v instanceof Map) {
      for (const [k, val] of v) if (containsBlobValue(k, seen) || containsBlobValue(val, seen)) return true;
      return false;
    }
    if (v instanceof Set) {
      for (const val of v) if (containsBlobValue(val, seen)) return true;
      return false;
    }
    if (Array.isArray(v)) return v.some((item) => containsBlobValue(item, seen));
    for (const k of Object.keys(v)) if (containsBlobValue((v as any)[k], seen)) return true;
    return false;
  } finally {
    seen.delete(v);
  }
}

async function encodeScannedValue(v: any): Promise<any> {
  return containsBlobValue(v) ? await encodeValueAsync(v) : encodeValue(v);
}

interface Change {
  key: string;
  value: string | null;
  base_version: number;
}

interface StorageEntry {
  key: string;
  value: string;
  version: number;
  deleted?: boolean;
}

interface IDBStoreMeta {
  keyPath?: string | string[] | null;
  autoIncrement?: boolean;
}

const META_KEY = "__rmo_storage_versions_v1__";
const DIRTY_KEY = "__rmo_storage_dirty_v1__";
const LS_PREFIX = "ls:";
const IDB_PREFIX = "idb:";
const IDB_META_PREFIX = "idbmeta:";
// The server validates storage keys as UTF-8 bytes (512), not UTF-16 codes.
const MAX_KEY_BYTES = 512;
// Server limit is 256 KiB of UTF-8 per value; JS string length (UTF-16 code
// units) underestimates non-ASCII payloads, so always measure encoded bytes.
const MAX_VALUE_BYTES = 256 * 1024;
const MAX_CHANGES_PER_PUSH = 100;

function validStorageKey(key: string): boolean {
  return key.length > 0 && utf8ByteLength(key) <= MAX_KEY_BYTES;
}

function idbStorageKey(db: string, store: string, rawKey: any): string | null {
  try {
    const json = JSON.stringify(rawKey);
    if (json === undefined) return null;
    return `${IDB_PREFIX}${enc(db)}/${enc(store)}/${encodeURIComponent(json)}`;
  } catch {
    return null;
  }
}

function orderChanges(changes: Change[]): Change[] {
  return [...changes.filter((c) => c.value === null), ...changes.filter((c) => c.value !== null)];
}
const LS_POLL_MIN = 2000;
const LS_POLL_MAX = 10000;
const LS_IDLE_FULL_SCAN_MS = 60000;
const IDB_POLL_MIN = 8000;
const IDB_POLL_MAX = 30000;
const IDB_IDLE_FULL_SCAN_MS = 60000;

let suppressIDBHook = false;
function suppressHook<T>(fn: () => T): T {
  const prev = suppressIDBHook;
  suppressIDBHook = true;
  try {
    return fn();
  } finally {
    suppressIDBHook = prev;
  }
}

function isInternalKey(key: string): boolean {
  return key.startsWith("__rmo_");
}

function enc(s: string): string {
  return encodeURIComponent(s);
}

function readLocalUserStorage(): { available: boolean; values: Map<string, string> } {
  const out = new Map<string, string>();
  try {
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (!key || isInternalKey(key)) continue;
      const value = localStorage.getItem(key);
      if (value !== null) out.set(key, value);
    }
    return { available: true, values: out };
  } catch {
    return { available: false, values: out };
  }
}

function reqAll<T>(req: IDBRequest): Promise<T> {
  return new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req.result as T);
    req.onerror = () => reject(req.error || new Error("IndexedDB request failed"));
  });
}

async function openExistingDB(name: string): Promise<IDBDatabase | null> {
  if (typeof indexedDB === "undefined") return null;
  // Avoid indexedDB.open() creating a brand-new database just to probe it.
  try {
    const anyIDB: any = indexedDB;
    if (typeof anyIDB.databases === "function") {
      const list = await anyIDB.databases();
      if (Array.isArray(list) && !list.some((d: any) => d && d.name === name)) return null;
    }
  } catch {
    /* fall through to open */
  }
  return await new Promise((resolve) => {
    let settled = false;
    let probeCreated = false;
    const finish = (db: IDBDatabase | null) => {
      if (settled) {
        if (db) {
          try {
            db.close();
          } catch {
            /* ignore */
          }
        }
        return;
      }
      settled = true;
      if (db) {
        try {
          db.addEventListener("versionchange", () => {
            try {
              db.close();
            } catch {
              /* ignore */
            }
          });
        } catch {
          /* ignore */
        }
      }
      resolve(db);
    };
    try {
      const req = indexedDB.open(name);
      req.onupgradeneeded = () => {
        probeCreated = true;
        // Opening without a version must not create a missing database.
        try {
          const tx = (req as any).transaction;
          if (tx && typeof tx.abort === "function") {
            tx.abort();
            return;
          }
        } catch {
          /* fall through to delete below */
        }
      };
      req.onsuccess = () => {
        if (probeCreated) {
          try {
            req.result.close();
          } catch {
            /* ignore */
          }
          try {
            if (typeof (indexedDB as any).deleteDatabase === "function") (indexedDB as any).deleteDatabase(name);
          } catch {
            /* ignore */
          }
          finish(null);
          return;
        }
        finish(req.result);
      };
      req.onerror = () => finish(null);
      req.onblocked = () => finish(null);
    } catch {
      finish(null);
    }
  });
}

async function ensureStore(dbName: string, storeName: string, meta: IDBStoreMeta | null): Promise<IDBDatabase | null> {
  const db = await openExistingDB(dbName);
  if (db && db.objectStoreNames.contains(storeName)) return db;
  const version = db ? db.version + 1 : 1;
  if (db) {
    try {
      db.close();
    } catch {
      /* ignore */
    }
  }
  return await new Promise((resolve) => {
    let settled = false;
    const finish = (result: IDBDatabase | null) => {
      if (settled) {
        if (result) {
          try {
            result.close();
          } catch {
            /* ignore */
          }
        }
        return;
      }
      settled = true;
      resolve(result);
    };
    try {
      const req = indexedDB.open(dbName, version);
      req.onupgradeneeded = () => {
        const d = req.result;
        if (!d.objectStoreNames.contains(storeName)) {
          const opts: any = {};
          if (meta && meta.keyPath !== null && meta.keyPath !== undefined) opts.keyPath = meta.keyPath;
          if (meta && meta.autoIncrement) opts.autoIncrement = true;
          try {
            d.createObjectStore(storeName, opts);
          } catch {
            try {
              d.createObjectStore(storeName);
            } catch {
              /* ignore */
            }
          }
        }
      };
      req.onsuccess = () => finish(req.result);
      req.onerror = () => finish(null);
      req.onblocked = () => finish(null);
    } catch {
      finish(null);
    }
  });
}

export function storeTokenOfKey(key: string): string | null {
  if (key.startsWith(IDB_META_PREFIX)) return key.slice(IDB_META_PREFIX.length) || null;
  if (key.startsWith(IDB_PREFIX)) {
    const rest = key.slice(IDB_PREFIX.length);
    const i = rest.indexOf("/");
    if (i < 0) return null;
    const j = rest.indexOf("/", i + 1);
    if (j < 0) return rest;
    return rest.slice(0, j);
  }
  return null;
}

function parseStorageKey(key: string): { db: string; store: string; pk?: any; meta: boolean } | null {
  try {
    if (key.startsWith(IDB_META_PREFIX)) {
      const rest = key.slice(IDB_META_PREFIX.length);
      const i = rest.indexOf("/");
      if (i < 0) return null;
      return { db: decodeURIComponent(rest.slice(0, i)), store: decodeURIComponent(rest.slice(i + 1)), meta: true };
    }
    if (key.startsWith(IDB_PREFIX)) {
      const rest = key.slice(IDB_PREFIX.length);
      const i = rest.indexOf("/");
      if (i < 0) return null;
      const j = rest.indexOf("/", i + 1);
      if (j < 0) return null;
      const db = decodeURIComponent(rest.slice(0, i));
      const store = decodeURIComponent(rest.slice(i + 1, j));
      const pk: any = JSON.parse(decodeURIComponent(rest.slice(j + 1)));
      return { db, store, pk, meta: false };
    }
  } catch {
    return null;
  }
  return null;
}

async function applyIDBEntry(entry: StorageEntry, server: Map<string, ServerEntry>): Promise<boolean> {
  if (typeof indexedDB === "undefined") return false;
  const parsed = parseStorageKey(entry.key);
  if (!parsed) return false;
  if (parsed.meta) {
    if (entry.deleted) return true;
    let meta: IDBStoreMeta | null;
    try {
      meta = JSON.parse(entry.value);
    } catch {
      meta = null;
    }
    const db = await ensureStore(parsed.db, parsed.store, meta);
    try {
      db?.close();
    } catch {
      /* ignore */
    }
    return !!db;
  }
  if (entry.deleted) {
    const db = await openExistingDB(parsed.db);
    if (!db) return true;
    try {
      if (db.objectStoreNames.contains(parsed.store)) {
        return await new Promise<boolean>((resolve) => {
          try {
            const tx = db.transaction(parsed.store, "readwrite");
            suppressHook(() => tx.objectStore(parsed.store).delete(parsed.pk));
            tx.oncomplete = () => resolve(true);
            tx.onerror = () => resolve(false);
            tx.onabort = () => resolve(false);
          } catch {
            resolve(false);
          }
        });
      }
      return true;
    } finally {
      try {
        db.close();
      } catch {
        /* ignore */
      }
    }
  }
  let meta: IDBStoreMeta | null = null;
  const metaEntry = server.get(`${IDB_META_PREFIX}${enc(parsed.db)}/${enc(parsed.store)}`);
  if (metaEntry) {
    try {
      meta = JSON.parse(metaEntry.value);
    } catch {
      meta = null;
    }
  }
  const db = await ensureStore(parsed.db, parsed.store, meta);
  if (!db) return false;
  try {
    let decoded: any;
    try {
      decoded = decodeValue(JSON.parse(entry.value));
    } catch {
      return false;
    }
    return await new Promise<boolean>((resolve) => {
      try {
        const tx = db.transaction(parsed.store, "readwrite");
        const store = tx.objectStore(parsed.store);
        let wrote = false;
        try {
          if (store.keyPath !== null && store.keyPath !== undefined) suppressHook(() => store.put(decoded));
          else suppressHook(() => store.put(decoded, parsed.pk));
          wrote = true;
        } catch {
          try {
            suppressHook(() => store.put(decoded, parsed.pk));
            wrote = true;
          } catch {
            /* ignore incompatible value */
          }
        }
        if (!wrote) {
          resolve(false);
          return;
        }
        tx.oncomplete = () => resolve(true);
        tx.onerror = () => resolve(false);
        tx.onabort = () => resolve(false);
      } catch {
        resolve(false);
      }
    });
  } finally {
    try {
      db.close();
    } catch {
      /* ignore */
    }
  }
}

interface IDBScanResult {
  values: Map<string, string>;
  present: Set<string>;
  complete: boolean;
  oversized: string[];
}

function createMissingStores(db: IDBDatabase, stores: Map<string, IDBStoreMeta | null>) {
  for (const [storeName, meta] of stores) {
    if (db.objectStoreNames.contains(storeName)) continue;
    const opts: any = {};
    if (meta && meta.keyPath !== null && meta.keyPath !== undefined) opts.keyPath = meta.keyPath;
    if (meta && meta.autoIncrement) opts.autoIncrement = true;
    try {
      db.createObjectStore(storeName, opts);
    } catch {
      try {
        db.createObjectStore(storeName);
      } catch {
        /* ignore */
      }
    }
  }
}

// ensureStores opens a database once and creates every required object store
// in a single upgrade transaction instead of opening/upgrading per entry.
async function ensureStoresForBatch(dbName: string, stores: Map<string, IDBStoreMeta | null>): Promise<IDBDatabase | null> {
  const existing = await openExistingDB(dbName);
  if (stores.size === 0) return existing;
  let missing = true;
  if (existing) {
    missing = false;
    for (const storeName of stores.keys()) {
      if (!existing.objectStoreNames.contains(storeName)) {
        missing = true;
        break;
      }
    }
    if (!missing) return existing;
  }
  const version = existing ? existing.version + 1 : 1;
  if (existing) {
    try {
      existing.close();
    } catch {
      /* ignore */
    }
  }
  return await new Promise((resolve) => {
    let settled = false;
    const finish = (result: IDBDatabase | null) => {
      if (settled) {
        if (result) {
          try {
            result.close();
          } catch {
            /* ignore */
          }
        }
        return;
      }
      settled = true;
      resolve(result);
    };
    try {
      const req = indexedDB.open(dbName, version);
      req.onupgradeneeded = () => createMissingStores(req.result, stores);
      req.onsuccess = () => finish(req.result);
      req.onerror = () => finish(null);
      req.onblocked = () => finish(null);
    } catch {
      finish(null);
    }
  });
}

type IDBBatchStatus = "ok" | "fail" | "skipped";

interface IDBBatchOp {
  index: number;
  key: string;
  kind: "meta" | "delete" | "put";
  db: string;
  store: string;
  meta: IDBStoreMeta | null;
  pk?: any;
  decoded?: any;
}

// applyIDBBatch applies a set of restored IDB entries grouped by database and
// object store: each database is opened once and each store gets one
// readwrite transaction containing all its puts/deletes.
async function applyIDBBatch(
  entries: StorageEntry[],
  server: Map<string, ServerEntry>,
  isProtected?: (key: string) => boolean
): Promise<IDBBatchStatus[]> {
  const results: IDBBatchStatus[] = new Array(entries.length).fill("ok");
  if (typeof indexedDB === "undefined") return entries.map(() => "fail");
  interface DBPlan {
    stores: Map<string, IDBStoreMeta | null>;
    ops: IDBBatchOp[];
  }
  const plans = new Map<string, DBPlan>();
  const planFor = (db: string): DBPlan => {
    let plan = plans.get(db);
    if (!plan) {
      plan = { stores: new Map(), ops: [] };
      plans.set(db, plan);
    }
    return plan;
  };
  const requireStore = (plan: DBPlan, store: string, meta: IDBStoreMeta | null) => {
    if (!plan.stores.has(store) || (meta && plan.stores.get(store) == null)) plan.stores.set(store, meta);
  };

  entries.forEach((entry, index) => {
    const parsed = parseStorageKey(entry.key);
    if (!parsed) {
      results[index] = "fail";
      return;
    }
    const plan = planFor(parsed.db);
    if (parsed.meta) {
      if (entry.deleted) return;
      let meta: IDBStoreMeta | null = null;
      try {
        meta = JSON.parse(entry.value);
      } catch {
        meta = null;
      }
      requireStore(plan, parsed.store, meta);
      plan.ops.push({ index, key: entry.key, kind: "meta", db: parsed.db, store: parsed.store, meta });
      return;
    }
    if (entry.deleted) {
      plan.ops.push({ index, key: entry.key, kind: "delete", db: parsed.db, store: parsed.store, meta: null, pk: parsed.pk });
      return;
    }
    let decoded: any;
    try {
      decoded = decodeValue(JSON.parse(entry.value));
    } catch {
      results[index] = "fail";
      return;
    }
    let meta: IDBStoreMeta | null = null;
    const metaEntry = server.get(`${IDB_META_PREFIX}${enc(parsed.db)}/${enc(parsed.store)}`);
    if (metaEntry) {
      try {
        meta = JSON.parse(metaEntry.value);
      } catch {
        meta = null;
      }
    }
    requireStore(plan, parsed.store, meta);
    plan.ops.push({ index, key: entry.key, kind: "put", db: parsed.db, store: parsed.store, meta, pk: parsed.pk, decoded });
  });

  for (const [dbName, plan] of plans) {
    const db = await ensureStoresForBatch(dbName, plan.stores);
    if (!db) {
      for (const op of plan.ops) if (op.kind !== "delete") results[op.index] = "fail";
      continue;
    }
    try {
      const byStore = new Map<string, IDBBatchOp[]>();
      for (const op of plan.ops) {
        if (isProtected?.(op.key)) {
          results[op.index] = "skipped";
          continue;
        }
        const list = byStore.get(op.store);
        if (list) list.push(op);
        else byStore.set(op.store, [op]);
      }
      for (const [storeName, ops] of byStore) {
        if (!db.objectStoreNames.contains(storeName)) {
          // A delete on a missing store is a no-op success; other operations fail.
          for (const op of ops) results[op.index] = op.kind === "delete" ? "ok" : "fail";
          continue;
        }
        const writeOps = ops.filter((op) => op.kind !== "meta");
        for (const op of ops) if (op.kind === "meta") results[op.index] = "ok";
        if (!writeOps.length) continue;
        const ok = await new Promise<boolean>((resolve) => {
          try {
            const tx = db.transaction(storeName, "readwrite");
            const store = tx.objectStore(storeName);
            const pending: IDBBatchOp[] = [];
            for (const op of writeOps) {
              if (op.kind === "delete") {
                try {
                  suppressHook(() => store.delete(op.pk));
                  pending.push(op);
                } catch {
                  results[op.index] = "fail";
                }
                continue;
              }
              let wrote = false;
              try {
                if (store.keyPath !== null && store.keyPath !== undefined) suppressHook(() => store.put(op.decoded));
                else suppressHook(() => store.put(op.decoded, op.pk));
                wrote = true;
              } catch {
                try {
                  suppressHook(() => store.put(op.decoded, op.pk));
                  wrote = true;
                } catch {
                  /* ignore incompatible value */
                }
              }
              if (wrote) pending.push(op);
              else results[op.index] = "fail";
            }
            if (!pending.length) {
              resolve(true);
              return;
            }
            tx.oncomplete = () => {
              for (const op of pending) results[op.index] = "ok";
              resolve(true);
            };
            tx.onerror = () => {
              for (const op of pending) results[op.index] = "fail";
              resolve(false);
            };
            tx.onabort = () => {
              for (const op of pending) results[op.index] = "fail";
              resolve(false);
            };
          } catch {
            resolve(false);
          }
        });
        void ok;
      }
    } finally {
      try {
        db.close();
      } catch {
        /* ignore */
      }
    }
  }
  return results;
}

async function scanLocalIDB(
  onlyStores?: Set<string>,
  maxValueBytes: number = MAX_VALUE_BYTES,
  skipValues?: (storageKey: string) => boolean
): Promise<IDBScanResult> {
  const effectiveValueLimit = maxValueBytes > 0 ? maxValueBytes : MAX_VALUE_BYTES;
  const values = new Map<string, string>();
  const present = new Set<string>();
  const oversized: string[] = [];
  if (typeof indexedDB === "undefined") return { values, present, complete: false, oversized };
  let names: string[];
  try {
    const anyIDB: any = indexedDB;
    if (typeof anyIDB.databases === "function") {
      const dbs = await anyIDB.databases();
      names = (dbs || []).map((d: any) => d && d.name).filter((n: any) => typeof n === "string" && n.length > 0);
    } else {
      names = ["localforage"];
    }
  } catch {
    return { values, present, complete: false, oversized };
  }
  let complete = true;
  const seenStores = new Set<string>();
  for (const dbName of names) {
    if (dbName === "rmo-journal" || dbName.startsWith("__rmo")) continue;
    const db = await openExistingDB(dbName);
    if (!db) {
      complete = false;
      continue;
    }
    try {
      const stores: string[] = Array.from(db.objectStoreNames);
      for (const storeName of stores) {
        const token = `${enc(dbName)}/${enc(storeName)}`;
        if (onlyStores && !onlyStores.has(token)) continue;
        seenStores.add(token);
        try {
          const tx = db.transaction(storeName, "readonly");
          const store = tx.objectStore(storeName);
          const metaKey = `${IDB_META_PREFIX}${enc(dbName)}/${enc(storeName)}`;
          if (validStorageKey(metaKey)) {
            const meta = JSON.stringify({ keyPath: store.keyPath ?? null, autoIncrement: !!store.autoIncrement });
            values.set(metaKey, meta);
            present.add(metaKey);
          }
          const valuesInStore = new Map<string, any>();
          if (skipValues) {
            const keys = await reqAll<any[]>(store.getAllKeys());
            const needed: Array<{ skey: string; rawKey: any }> = [];
            for (let i = 0; i < keys.length; i++) {
              let keyJson: string;
              try {
                keyJson = JSON.stringify(keys[i]);
              } catch {
                complete = false;
                continue;
              }
              if (keyJson === undefined) continue;
              const skey = `${IDB_PREFIX}${enc(dbName)}/${enc(storeName)}/${encodeURIComponent(keyJson)}`;
              if (!validStorageKey(skey)) continue;
              present.add(skey);
              if (!skipValues(skey)) needed.push({ skey, rawKey: keys[i] });
            }
            if (needed.length) {
              const readTx = db.transaction(storeName, "readonly");
              const readStore = readTx.objectStore(storeName);
              const fetched = await Promise.all(
                needed.map(async (item) => {
                  try {
                    return { skey: item.skey, value: await reqAll<any>(readStore.get(item.rawKey)), ok: true };
                  } catch {
                    return { skey: item.skey, value: undefined, ok: false };
                  }
                })
              );
              for (const item of fetched) {
                if (!item.ok) {
                  complete = false;
                  continue;
                }
                if (item.value !== undefined) valuesInStore.set(item.skey, item.value);
              }
            }
          } else {
            // Issue both requests in the same task so older Safari versions do
            // not deactivate the transaction before getAll() is queued.
            const keysReq = store.getAllKeys();
            const valsReq = store.getAll();
            const [keys, vals] = await Promise.all([reqAll<any[]>(keysReq), reqAll<any[]>(valsReq)]);
            for (let i = 0; i < keys.length; i++) {
              let keyJson: string;
              try {
                keyJson = JSON.stringify(keys[i]);
              } catch {
                complete = false;
                continue;
              }
              if (keyJson === undefined) continue;
              const skey = `${IDB_PREFIX}${enc(dbName)}/${enc(storeName)}/${encodeURIComponent(keyJson)}`;
              if (!validStorageKey(skey)) continue;
              present.add(skey);
              valuesInStore.set(skey, vals[i]);
            }
          }
          for (const [skey, rawValue] of valuesInStore) {
            let serialized: string | undefined;
            try {
              serialized = JSON.stringify(await encodeScannedValue(rawValue));
            } catch {
              serialized = undefined;
            }
            if (serialized !== undefined && utf8ByteLength(serialized) <= effectiveValueLimit) {
              values.set(skey, serialized);
            } else {
              complete = false;
              if (serialized !== undefined) oversized.push(skey);
            }
          }
        } catch {
          complete = false;
        }
      }
    } finally {
      try {
        db.close();
      } catch {
        /* ignore */
      }
    }
  }
  if (onlyStores) {
    for (const token of onlyStores) if (!seenStores.has(token)) complete = false;
  }
  return { values, present, complete, oversized };
}

// Fetch only the modified IndexedDB records reported by the write hook (and
// their store metadata) instead of reading and serializing every record in the
// database. `checked` limits deletion inference to the keys actually inspected.
async function scanLocalIDBKeys(
  keysByStore: Map<string, Map<string, any>>,
  maxValueBytes: number = MAX_VALUE_BYTES
): Promise<IDBScanResult & { checked: Set<string> }> {
  const effectiveValueLimit = maxValueBytes > 0 ? maxValueBytes : MAX_VALUE_BYTES;
  const values = new Map<string, string>();
  const present = new Set<string>();
  const checked = new Set<string>();
  const oversized: string[] = [];
  if (typeof indexedDB === "undefined") return { values, present, complete: false, oversized, checked };

  const byDb = new Map<string, Array<{ token: string; storeName: string; keys: Map<string, any> }>>();
  let complete = true;
  for (const [token, keys] of keysByStore) {
    const slash = token.indexOf("/");
    if (slash < 0) {
      complete = false;
      continue;
    }
    let dbName: string;
    let storeName: string;
    try {
      dbName = decodeURIComponent(token.slice(0, slash));
      storeName = decodeURIComponent(token.slice(slash + 1));
    } catch {
      complete = false;
      continue;
    }
    if (dbName === "rmo-journal" || dbName.startsWith("__rmo")) continue;
    let group = byDb.get(dbName);
    if (!group) {
      group = [];
      byDb.set(dbName, group);
    }
    group.push({ token, storeName, keys });
  }

  for (const [dbName, groups] of byDb) {
    const db = await openExistingDB(dbName);
    if (!db) {
      complete = false;
      continue;
    }
    try {
      for (const { token, storeName, keys } of groups) {
        let hasStore = false;
        try {
          hasStore = !!db.objectStoreNames && db.objectStoreNames.contains(storeName);
        } catch {
          hasStore = false;
        }
        if (!hasStore) {
          complete = false;
          continue;
        }
        try {
          const tx = db.transaction(storeName, "readonly");
          const store = tx.objectStore(storeName);
          const metaKey = `${IDB_META_PREFIX}${token}`;
          if (validStorageKey(metaKey)) {
            const meta = JSON.stringify({ keyPath: store.keyPath ?? null, autoIncrement: !!store.autoIncrement });
            values.set(metaKey, meta);
            present.add(metaKey);
            checked.add(metaKey);
          }
          const entries: Array<{ skey: string; req: IDBRequest }> = [];
          for (const [signature, rawKey] of keys) {
            const skey = `${IDB_PREFIX}${token}/${encodeURIComponent(signature)}`;
            if (!validStorageKey(skey)) continue;
            checked.add(skey);
            try {
              entries.push({ skey, req: store.get(rawKey) });
            } catch {
              complete = false;
            }
          }
          const results = await Promise.all(
            entries.map(async (entry) => {
              try {
                return { skey: entry.skey, value: await reqAll<any>(entry.req), ok: true };
              } catch {
                return { skey: entry.skey, value: undefined, ok: false };
              }
            })
          );
          for (const { skey, value, ok } of results) {
            if (!ok) {
              complete = false;
              continue;
            }
            if (value === undefined) continue;
            present.add(skey);
            let serialized: string | undefined;
            try {
              serialized = JSON.stringify(await encodeScannedValue(value));
            } catch {
              serialized = undefined;
            }
            if (serialized !== undefined && utf8ByteLength(serialized) <= effectiveValueLimit) {
              values.set(skey, serialized);
            } else {
              complete = false;
              if (serialized !== undefined) oversized.push(skey);
            }
          }
        } catch {
          complete = false;
        }
      }
    } finally {
      try {
        db.close();
      } catch {
        /* ignore */
      }
    }
  }
  return { values, present, complete, oversized, checked };
}

export class StorageSyncer {
  private boot: BootStorage;
  private server = new Map<string, ServerEntry>();
  private serverBytes = 0;
  private maxValueBytes = MAX_VALUE_BYTES;
  private maxTotalBytes = 4 << 20;
  private maxEntries = 500;
  private meta: Record<string, number> = {};
  private priorMeta: Record<string, number> = {};
  // Pending local edits (sync key -> base version they were made against).
  // Persisted so a boot-time cloud restore cannot silently overwrite unsynced
  // localStorage/IndexedDB changes after a failed or interrupted push.
  private dirty: Record<string, number> = {};
  // Local mutation tracking so in-flight push acknowledgements do not clear
  // dirty state or overwrite values changed while the request was pending.
  private mutationCounter = 0;
  private keyMutation = new Map<string, number>();
  private tokenMutation = new Map<string, number>();
  private globalMutation = 0;
  private applyingRemote = false;
  // Cloud entries whose initial restore into localStorage/IndexedDB failed.
  // Never treat their absence locally as a deletion until they are restored.
  private unrestoredLS = new Set<string>();
  private unrestoredIDB = new Set<string>();
  private pushing = false;
  private idbScanning = false;
  private idbReady = false;
  private warnedMessages = new Set<string>();
  private sawClear = false;
  private sawIDBClear = false;
  private dirtyIDBStores = new Set<string>();
  // Store token -> (JSON key signature -> raw IndexedDB key) for keyed writes.
  private dirtyIDBKeys = new Map<string, Map<string, any>>();
  private restoringIDB = false;
  private restoreIDBProtectedAll = false;
  private idbFullScanNeeded = false;
  private idbInitialReconcileNeeded = false;
  private persistBatchDepth = 0;
  private metaPersistPending = false;
  private dirtyPersistPending = false;
  private idbHookInstalled = false;
  private lastIDBFullScanAt = 0;
  private started = false;
  private channel: BroadcastChannel | null = null;
  private tabId = Math.random().toString(36).slice(2);
  private notifyTimer: number | null = null;
  private lastSyncedAt = 0;
  private lastError = "";
  onWarn?: (message: string) => void;
  onConflict?: (conflict: { key: string; local: string | null; server: StorageEntry }) => boolean | Promise<boolean>;

  status() {
    return {
      lastSyncedAt: this.lastSyncedAt,
      lastError: this.lastError,
      lastWarning: Array.from(this.warnedMessages).slice(-1)[0] || "",
      entries: this.server.size,
      bytes: this.serverBytes,
      maxEntries: this.maxEntries,
      maxTotalBytes: this.maxTotalBytes,
      maxValueBytes: this.maxValueBytes,
    };
  }
  private lsTimer: number | null = null;
  private idbTimer: number | null = null;
  private lsDelay = LS_POLL_MIN;
  private idbDelay = IDB_POLL_MIN;
  private lsHookInstalled = false;
  private lsScanRequested = false;
  private pendingLSKeys = new Set<string>();
  private lsFullScanRequested = false;
  private onVisibilityChange = () => {
    if (!this.started) return;
    if (this.isHidden()) {
      void this.flush(1500);
      return;
    }
    this.lsDelay = LS_POLL_MIN;
    this.idbDelay = IDB_POLL_MIN;
    this.lsScanRequested = true;
    this.lsFullScanRequested = true;
    this.scheduleLocalStorage(100);
    if (this.idbReady) {
      // Changes made in another tab while hidden must be picked up when visible.
      this.idbFullScanNeeded = true;
      this.scheduleIDBPoll(150);
    }
  };
  private onPageHide = () => {
    if (!this.started) return;
    void this.flush(1200);
  };
  private requestLocalStorageScan(key?: string | null) {
    if (typeof key === "string" && key) {
      if (isInternalKey(key)) return;
      this.pendingLSKeys.add(key);
    } else {
      this.lsFullScanRequested = true;
    }
    this.lsDelay = LS_POLL_MIN;
    this.lsScanRequested = true;
    this.scheduleLocalStorage(120);
  }
  private onLocalStorageEvent = (ev?: Event) => {
    if (!this.started || this.isHidden()) return;
    const rawKey = ev && typeof (ev as StorageEvent).key === "string" ? (ev as StorageEvent).key : null;
    if (rawKey === null) this.bumpMutation();
    else if (!isInternalKey(rawKey)) {
      const skey = LS_PREFIX + rawKey;
      this.markLocalDirty(skey);
      this.bumpMutation(skey);
    }
    this.requestLocalStorageScan(rawKey);
  };
  private onLocalChanged = (ev?: Event) => {
    if (this.applyingRemote) return;
    const detail = ev && (ev as CustomEvent).detail;
    const key = detail && typeof detail.key === "string" && detail.key ? detail.key : null;
    if (key && isInternalKey(key)) return;
    if (key) {
      const skey = LS_PREFIX + key;
      this.markLocalDirty(skey);
      this.bumpMutation(skey);
    } else this.bumpMutation();
    if (this.started && !this.isHidden()) this.requestLocalStorageScan(key);
    this.notifyPeers("ls");
  };
  private onIDBChanged = (ev?: Event) => {
    const detail = ev && (ev as CustomEvent).detail;
    if (detail && detail.db && detail.store) {
      const token = `${enc(String(detail.db))}/${enc(String(detail.store))}`;
      if (!detail.clear && Array.isArray(detail.keys) && detail.keys.length) {
        for (const key of detail.keys) {
          const skey = idbStorageKey(String(detail.db), String(detail.store), key);
          if (skey) {
            this.markLocalDirty(skey);
            this.bumpMutation(skey);
          } else {
            this.markIDBTokenDirty(token);
            this.bumpMutation(undefined, token);
          }
        }
      } else {
        this.markIDBTokenDirty(token);
        this.bumpMutation(undefined, token);
      }
    } else {
      this.markAllIDBDirty();
      this.bumpMutation();
    }
    if (this.restoringIDB && !detail) {
      // An unknown store changed while cloud restore was applying entries; be
      // conservative and leave all IDB records alone for the rest of the restore.
      this.restoreIDBProtectedAll = true;
    }
    if (detail && detail.db && detail.store) {
      const token = `${enc(String(detail.db))}/${enc(String(detail.store))}`;
      if (!detail.clear && Array.isArray(detail.keys) && detail.keys.length) {
        let keys = this.dirtyIDBKeys.get(token);
        if (!keys) {
          keys = new Map();
          this.dirtyIDBKeys.set(token, keys);
        }
        for (const key of detail.keys) {
          try {
            const signature = JSON.stringify(key);
            if (typeof signature !== "string") {
              this.dirtyIDBStores.add(token);
              continue;
            }
            if (!keys.has(signature)) keys.set(signature, key);
          } catch {
            this.dirtyIDBStores.add(token);
          }
        }
      } else {
        this.dirtyIDBStores.add(token);
      }
    } else {
      this.idbFullScanNeeded = true;
    }
    this.onIDBEvent();
    this.notifyPeers("idb");
  };
  private notifyPeers(kind?: "ls" | "idb") {
    if (!this.channel) return;
    if (this.notifyTimer !== null) window.clearTimeout(this.notifyTimer);
    this.notifyTimer = window.setTimeout(() => {
      this.notifyTimer = null;
      try {
        this.channel?.postMessage({ type: "changed", tab: this.tabId, kind });
      } catch {
        /* ignore */
      }
    }, 250);
  }
  private onOnline = () => {
    if (!this.started) return;
    this.lsDelay = LS_POLL_MIN;
    this.idbDelay = IDB_POLL_MIN;
    this.lsScanRequested = true;
    this.lsFullScanRequested = true;
    this.scheduleLocalStorage(100);
    if (this.idbReady) {
      this.idbFullScanNeeded = true;
      this.scheduleIDBPoll(150);
    }
  };
  private onIDBEvent = () => {
    if (!this.started || !this.idbReady || this.isHidden()) return;
    this.idbDelay = IDB_POLL_MIN;
    this.scheduleIDBPoll(250);
  };

  constructor(boot: BootStorage) {
    this.boot = boot;
    const limits = boot.storageLimits || {};
    if (typeof limits.maxValueBytes === "number" && limits.maxValueBytes > 0) this.maxValueBytes = Math.floor(limits.maxValueBytes);
    if (typeof limits.maxTotalBytes === "number" && limits.maxTotalBytes > 0) this.maxTotalBytes = Math.floor(limits.maxTotalBytes);
    if (typeof limits.maxEntries === "number" && limits.maxEntries > 0) this.maxEntries = Math.floor(limits.maxEntries);
    for (const e of boot.storage || []) {
      this.server.set(e.key, { value: e.value, version: e.version, bytes: utf8ByteLength(e.value) });
      this.serverBytes += this.server.get(e.key)!.bytes!;
    }
    this.meta = this.readMeta();
    this.priorMeta = { ...this.meta };
    this.dirty = this.readDirty();
    try {
      const gameKey = boot.game && boot.game.key;
      if (gameKey && typeof BroadcastChannel !== "undefined") {
        this.channel = new BroadcastChannel(`rmo-storage:${boot.user?.id ?? 0}:${gameKey}`);
        this.channel.onmessage = (ev) => {
          const data = ev && ev.data;
          if (!data || data.type !== "changed" || data.tab === this.tabId) return;
          if (!this.started || this.isHidden()) return;
          if (data.kind !== "idb") {
            this.lsDelay = LS_POLL_MIN;
            this.lsScanRequested = true;
            this.lsFullScanRequested = true;
            this.scheduleLocalStorage(120);
          }
          if (data.kind !== "ls" && this.idbReady) {
            // Another tab changed IndexedDB (or an older peer did not say
            // which storage changed); force a full scan on the next poll.
            this.idbFullScanNeeded = true;
            this.idbDelay = IDB_POLL_MIN;
            this.scheduleIDBPoll(200);
          }
        };
      }
    } catch {
      this.channel = null;
    }
  }

  private readMeta(): Record<string, number> {
    try {
      const raw = localStorage.getItem(META_KEY);
      const obj = raw ? JSON.parse(raw) : {};
      return obj && typeof obj === "object" ? obj : {};
    } catch {
      return {};
    }
  }

  private writeMetaNow() {
    try {
      localStorage.setItem(META_KEY, JSON.stringify(this.meta));
    } catch {
      /* ignore */
    }
  }

  private writeDirtyNow() {
    try {
      if (Object.keys(this.dirty).length) localStorage.setItem(DIRTY_KEY, JSON.stringify(this.dirty));
      else localStorage.removeItem(DIRTY_KEY);
    } catch {
      /* ignore */
    }
  }

  private persistMeta() {
    if (this.persistBatchDepth > 0) {
      this.metaPersistPending = true;
      return;
    }
    this.writeMetaNow();
  }

  private persistDirty() {
    if (this.persistBatchDepth > 0) {
      this.dirtyPersistPending = true;
      return;
    }
    this.writeDirtyNow();
  }

  private beginPersistBatch() {
    this.persistBatchDepth++;
  }

  private endPersistBatch() {
    if (this.persistBatchDepth > 0) this.persistBatchDepth--;
    if (this.persistBatchDepth > 0) return;
    if (this.metaPersistPending) {
      this.metaPersistPending = false;
      this.writeMetaNow();
    }
    if (this.dirtyPersistPending) {
      this.dirtyPersistPending = false;
      this.writeDirtyNow();
    }
  }

  private readDirty(): Record<string, number> {
    try {
      const raw = localStorage.getItem(DIRTY_KEY);
      const obj = raw ? JSON.parse(raw) : {};
      const out: Record<string, number> = {};
      if (obj && typeof obj === "object" && !Array.isArray(obj)) {
        for (const [key, value] of Object.entries(obj)) {
          if (typeof key === "string" && typeof value === "number" && Number.isFinite(value) && value >= 0) {
            out[key] = Math.floor(value);
          }
        }
      }
      return out;
    } catch {
      return {};
    }
  }

  private bumpMutation(key?: string, token?: string) {
    const stamp = ++this.mutationCounter;
    if (key) this.keyMutation.set(key, stamp);
    else if (token) this.tokenMutation.set(token, stamp);
    else this.globalMutation = stamp;
    if (this.keyMutation.size > 4000) {
      const oldest = this.keyMutation.keys().next().value as string | undefined;
      if (oldest !== undefined) this.keyMutation.delete(oldest);
    }
    if (this.tokenMutation.size > 1000) {
      const oldest = this.tokenMutation.keys().next().value as string | undefined;
      if (oldest !== undefined) this.tokenMutation.delete(oldest);
    }
  }

  private mutationStamp(key: string): number {
    let stamp = this.globalMutation;
    if (key.startsWith(IDB_PREFIX) || key.startsWith(IDB_META_PREFIX)) {
      const token = storeTokenOfKey(key);
      if (token) stamp = Math.max(stamp, this.tokenMutation.get(token) ?? 0);
    }
    return Math.max(stamp, this.keyMutation.get(key) ?? 0);
  }

  private localChangedSince(change: Change, stampAtSend: number): boolean {
    if (this.mutationStamp(change.key) !== stampAtSend) return true;
    if (this.lsHookInstalled && change.key.startsWith(LS_PREFIX)) {
      try {
        const current = localStorage.getItem(change.key.slice(LS_PREFIX.length));
        if (current !== change.value) return true;
      } catch {
        return true;
      }
    }
    return false;
  }

  private markDirty(key: string, baseVersion: number) {
    const base = Math.max(0, Math.floor(baseVersion));
    if (this.dirty[key] === base) return;
    this.dirty[key] = base;
    this.persistDirty();
  }

  private markLocalDirty(key: string) {
    if (key in this.dirty) return;
    const server = this.server.get(key);
    this.markDirty(key, server ? server.version : 0);
  }

  private markIDBTokenDirty(token: string) {
    for (const key of this.server.keys()) {
      if (!key.startsWith(IDB_PREFIX) && !key.startsWith(IDB_META_PREFIX)) continue;
      if (storeTokenOfKey(key) !== token) continue;
      this.markLocalDirty(key);
    }
  }

  private markAllIDBDirty() {
    for (const key of this.server.keys()) {
      if (key.startsWith(IDB_PREFIX) || key.startsWith(IDB_META_PREFIX)) this.markLocalDirty(key);
    }
  }

  private writeLocalQuietly(fn: () => void) {
    const prev = this.applyingRemote;
    this.applyingRemote = true;
    try {
      fn();
    } finally {
      this.applyingRemote = prev;
    }
  }

  private clearDirty(key: string) {
    if (!(key in this.dirty)) return;
    delete this.dirty[key];
    this.persistDirty();
  }

  private dirtyBase(key: string, fallback: number): number {
    const base = this.dirty[key];
    return typeof base === "number" ? base : fallback;
  }

  // Applies cloud localStorage entries synchronously before game scripts run.
  private applyBootLocalStorage() {
    try {
      for (const key of Object.keys(this.priorMeta)) {
        if (key.startsWith(LS_PREFIX) && !this.server.has(key)) {
          if (key in this.dirty) continue;
          localStorage.removeItem(key.slice(LS_PREFIX.length));
        }
      }
    } catch {
      /* ignore */
    }
    const nextMeta: Record<string, number> = {};
    this.beginPersistBatch();
    try {
      for (const [key, val] of this.server) {
        nextMeta[key] = val.version;
        if (!key.startsWith(LS_PREFIX)) continue;
        const lk = key.slice(LS_PREFIX.length);
        if (key in this.dirty) {
          // A pending local edit or deletion exists. Preserve local state and
          // let the next poll push it with the recorded base version so the
          // server can detect a real conflict instead of losing local changes.
          let readable = false;
          let localVal: string | null = null;
          try {
            localVal = localStorage.getItem(lk);
            readable = true;
          } catch {
            /* storage blocked */
          }
          if (!readable) {
            this.unrestoredLS.add(key);
            continue;
          }
          if (localVal === val.value) {
            this.unrestoredLS.delete(key);
            this.clearDirty(key);
          } else {
            this.unrestoredLS.delete(key);
            continue;
          }
        }
        let restored = false;
        if ((val.bytes ?? utf8ByteLength(val.value)) <= this.maxValueBytes) {
          try {
            if (localStorage.getItem(lk) !== val.value) localStorage.setItem(lk, val.value);
            restored = localStorage.getItem(lk) === val.value;
          } catch {
            /* quota or unavailable */
          }
        }
        if (restored) this.unrestoredLS.delete(key);
        else this.unrestoredLS.add(key);
      }
    } finally {
      this.meta = nextMeta;
      this.persistMeta();
      this.endPersistBatch();
    }
  }

  start() {
    if (this.started) return;
    this.started = true;
    this.applyBootLocalStorage();
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", this.onVisibilityChange);
    }
    if (typeof window !== "undefined") {
      window.addEventListener("storage", this.onLocalStorageEvent);
      window.addEventListener("pagehide", this.onPageHide);
      window.addEventListener("online", this.onOnline);
      window.addEventListener("__rmo-storage-changed", this.onLocalChanged);
      window.addEventListener("__rmo-idb-changed", this.onIDBChanged);
      window.addEventListener("__rmo-localstorage-cleared", () => {
        this.sawClear = true;
        this.bumpMutation();
      });
      window.addEventListener("__rmo-idb-cleared", () => {
        this.sawIDBClear = true;
        this.idbFullScanNeeded = true;
        this.bumpMutation();
      });
      this.installLocalStorageHook();
      this.installIDBHook();
    }
    this.scheduleLocalStorage(400);
    void this.initIDB();
  }

  private idleWaiters: Array<() => void> = [];
  private wakeIdleWaiters() {
    if (!this.idleWaiters.length) return;
    const waiters = this.idleWaiters.splice(0);
    for (const wake of waiters) {
      try {
        wake();
      } catch {
        /* ignore */
      }
    }
  }
  private async waitIdleFlags(deadline: number, includeIDB: boolean): Promise<void> {
    const busy = () => this.pushing || (includeIDB && this.idbScanning);
    while (busy() && Date.now() < deadline) {
      await new Promise<void>((resolve) => {
        let settled = false;
        let timer: any = null;
        const done = () => {
          if (settled) return;
          settled = true;
          if (timer !== null) clearTimeout(timer);
          const idx = this.idleWaiters.indexOf(done);
          if (idx >= 0) this.idleWaiters.splice(idx, 1);
          resolve();
        };
        timer = setTimeout(done, Math.max(1, deadline - Date.now()));
        this.idleWaiters.push(done);
        if (!busy()) done();
      });
    }
  }

  async flush(timeoutMs = 2000): Promise<void> {
    if (!this.started) return;
    const deadline = Date.now() + Math.max(0, timeoutMs);
    const waitIdle = () => this.waitIdleFlags(deadline, true);
    await waitIdle();
    try {
      await this.pollLocalStorage();
    } catch {
      /* best effort during hide/unload */
    }
    await waitIdle();
    if (this.idbReady && Date.now() < deadline) {
      try {
        await this.pollIDB();
      } catch {
        /* best effort during hide/unload */
      }
      await waitIdle();
    }
  }

  private installIDBHook() {
    try {
      if (typeof IDBObjectStore === "undefined") return;
      const proto = (IDBObjectStore as any).prototype;
      if (!proto) return;
      if (proto.__rmoHooked) {
        this.idbHookInstalled = true;
        return;
      }
      const notify = () => {
        try {
          if (typeof window !== "undefined") window.dispatchEvent(new Event("__rmo-idb-changed"));
        } catch {
          /* ignore */
        }
      };
      for (const method of ["put", "add", "delete", "clear"]) {
        const original = proto[method];
        if (typeof original !== "function") continue;
        proto[method] = function (this: any, ...args: any[]) {
          const result = original.apply(this, args);
          if (suppressIDBHook) return result;
          if (method === "clear") {
            try {
              if (typeof window !== "undefined") window.dispatchEvent(new Event("__rmo-idb-cleared"));
            } catch {
              /* ignore */
            }
          }
          try {
            let dbName = "";
            let storeName = "";
            try {
              dbName = logicalIDBName(String(this.transaction?.db?.name || ""));
              storeName = String(this.name || "");
            } catch {
              /* ignore */
            }
            if (typeof window !== "undefined") {
              if (dbName && storeName) {
                const detail: { db: string; store: string; clear: boolean; keys?: any[] } = {
                  db: dbName,
                  store: storeName,
                  clear: method === "clear",
                };
                if (method !== "clear") {
                  let key: any;
                  let hasKey = false;
                  try {
                    if (method === "delete") {
                      key = args[0];
                      hasKey = args.length > 0 && key !== undefined;
                    } else if (args.length > 1 && args[1] !== undefined) {
                      key = args[1];
                      hasKey = true;
                    } else {
                      const value = args[0];
                      const keyPath = this.keyPath;
                      if (typeof keyPath === "string" && value && typeof value === "object") {
                        key = value[keyPath];
                        hasKey = key !== undefined;
                      } else if (Array.isArray(keyPath) && value && typeof value === "object") {
                        const parts = keyPath.map((part: any) => value[part]);
                        if (parts.every((part: any) => part !== undefined)) {
                          key = parts;
                          hasKey = true;
                        }
                      }
                    }
                  } catch {
                    hasKey = false;
                  }
                  if (hasKey) detail.keys = [key];
                }
                window.dispatchEvent(new CustomEvent("__rmo-idb-changed", { detail }));
              } else {
                notify();
              }
            }
          } catch {
            notify();
          }
          return result;
        };
      }
      if (typeof IDBCursor !== "undefined") {
        const cursorProto: any = (IDBCursor as any).prototype;
        if (cursorProto && !cursorProto.__rmoHooked) {
          for (const method of ["update", "delete"]) {
            const cursorOriginal = cursorProto[method];
            if (typeof cursorOriginal !== "function") continue;
            cursorProto[method] = function (this: any, ...args: any[]) {
              const result = cursorOriginal.apply(this, args);
              if (suppressIDBHook) return result;
              try {
                let dbName = "";
                let storeName = "";
                try {
                  const source: any = this.source;
                  dbName = logicalIDBName(String(this.transaction?.db?.name || ""));
                  storeName = String(source?.name || source?.objectStore?.name || "");
                } catch {
                  /* ignore */
                }
                if (dbName && storeName && typeof window !== "undefined") {
                  const detail: { db: string; store: string; clear: boolean; keys?: any[] } = {
                    db: dbName,
                    store: storeName,
                    clear: false,
                  };
                  if (this.key !== undefined) detail.keys = [this.key];
                  window.dispatchEvent(new CustomEvent("__rmo-idb-changed", { detail }));
                } else {
                  notify();
                }
              } catch {
                notify();
              }
              return result;
            };
          }
          cursorProto.__rmoHooked = true;
        }
      }
      proto.__rmoHooked = true;
      this.idbHookInstalled = true;
    } catch {
      /* patching IndexedDB is best-effort; polling still works */
    }
  }

  private warn(msg: string) {
    if (this.warnedMessages.has(msg)) return;
    this.warnedMessages.add(msg);
    try {
      if (this.onWarn) this.onWarn(msg);
      else console.warn("[RMO] " + msg);
    } catch {
      /* ignore */
    }
  }

  private installLocalStorageHook() {
    try {
      if (typeof Storage === "undefined" || typeof localStorage === "undefined") return;
      const proto = (Storage as any).prototype;
      if (!proto || proto.__rmoHooked) {
        this.lsHookInstalled = true;
        return;
      }
      const notify = (key?: string) => {
        try {
          if (typeof key === "string" && key) {
            window.dispatchEvent(
              typeof CustomEvent === "function"
                ? new CustomEvent("__rmo-storage-changed", { detail: { key } })
                : new Event("__rmo-storage-changed")
            );
          } else {
            window.dispatchEvent(new Event("__rmo-storage-changed"));
          }
        } catch {
          /* ignore */
        }
      };
      for (const method of ["setItem", "removeItem", "clear"]) {
        const original = proto[method];
        if (typeof original !== "function") continue;
        proto[method] = function (this: Storage, ...args: any[]) {
          const result = original.apply(this, args);
          try {
            if (this === localStorage) {
              if (method === "clear") {
                // Notify the active syncer instance so cloud plugin data can be
                // restored instead of being treated as a mass deletion.
                try {
                  window.dispatchEvent(new CustomEvent("__rmo-localstorage-cleared"));
                } catch {
                  /* ignore */
                }
                notify();
              } else {
                notify(typeof args[0] === "string" ? args[0] : undefined);
              }
            }
          } catch {
            /* ignore */
          }
          return result;
        };
      }
      proto.__rmoHooked = true;
      this.lsHookInstalled = true;
    } catch {
      /* patching Storage is best-effort; polling still works */
    }
  }

  private isHidden(): boolean {
    return typeof document !== "undefined" && document.visibilityState === "hidden";
  }

  private scheduleLocalStorage(delay: number) {
    if (!this.started) return;
    if (this.lsTimer !== null) window.clearTimeout(this.lsTimer);
    this.lsTimer = window.setTimeout(() => {
      this.lsTimer = null;
      if (this.isHidden()) return;
      this.lsScanRequested = false;
      const fullScan = this.lsFullScanRequested || this.sawClear || this.pendingLSKeys.size === 0;
      const keys = fullScan ? null : Array.from(this.pendingLSKeys);
      this.pendingLSKeys.clear();
      this.lsFullScanRequested = false;
      void (keys ? this.pollLocalStorageKeys(keys) : this.pollLocalStorage())
        .then((active) => {
          this.lsDelay = active ? LS_POLL_MIN : Math.min(this.lsDelay * 2, LS_POLL_MAX);
          // With the Storage prototype hook installed, same-window writes and
          // cross-tab storage events trigger an immediate scan; keep only a
          // slow idle safety net for writers that bypass both.
          let next = this.lsDelay;
          if (this.lsScanRequested) next = 120;
          else if (this.lsHookInstalled) next = Math.max(this.lsDelay, LS_IDLE_FULL_SCAN_MS);
          if (!this.isHidden()) this.scheduleLocalStorage(next);
        })
        .catch(() => {
          this.lsDelay = LS_POLL_MIN;
          if (!this.isHidden()) this.scheduleLocalStorage(this.lsDelay);
        });
    }, delay);
  }

  private scheduleIDBPoll(delay: number) {
    if (!this.started || !this.idbReady) return;
    if (this.idbTimer !== null) window.clearTimeout(this.idbTimer);
    this.idbTimer = window.setTimeout(() => {
      this.idbTimer = null;
      if (this.isHidden()) return;
      void this.pollIDB(true)
        .then((active) => {
          this.idbDelay = active ? IDB_POLL_MIN : Math.min(this.idbDelay * 2, IDB_POLL_MAX);
          if (!this.isHidden()) this.scheduleIDBPoll(this.idbDelay);
        })
        .catch(() => {
          this.idbDelay = IDB_POLL_MIN;
          if (!this.isHidden()) this.scheduleIDBPoll(this.idbDelay);
        });
    }, delay);
  }

  private async initIDB() {
    await this.restoreIDB();
    this.idbReady = true;
    // Reconcile local-only records cheaply (keys first, fetch values only for
    // records that are not already restored from the boot snapshot). Keep a
    // slow idle full scan for writers that bypass the IndexedDB hook.
    this.idbInitialReconcileNeeded = true;
    this.scheduleIDBPoll(800);
  }

  private isIDBProtectedDuringRestore(key: string): boolean {
    if (key in this.dirty) return true;
    if (this.restoreIDBProtectedAll) return true;
    const token = storeTokenOfKey(key);
    if (!token) return false;
    if (this.dirtyIDBStores.has(token)) return true;
    const keys = this.dirtyIDBKeys.get(token);
    if (!keys || keys.size === 0) return false;
    const parsed = parseStorageKey(key);
    if (!parsed) return true;
    if (parsed.meta) return true;
    try {
      return keys.has(JSON.stringify(parsed.pk));
    } catch {
      return true;
    }
  }

  private async restoreIDB() {
    this.restoringIDB = true;
    this.restoreIDBProtectedAll = false;
    try {
      const pending: StorageEntry[] = [];
      for (const [key, val] of this.server) {
        if (key.startsWith(IDB_META_PREFIX) || key.startsWith(IDB_PREFIX)) {
          pending.push({ key, value: val.value, version: val.version });
        }
      }
      const cleanup: StorageEntry[] = [];
      for (const key of Object.keys(this.priorMeta)) {
        if (key.startsWith(IDB_PREFIX) && !this.server.has(key) && !this.isIDBProtectedDuringRestore(key)) {
          cleanup.push({ key, value: "", version: 0, deleted: true });
        }
      }
      const all = [...pending, ...cleanup];
      const results = await applyIDBBatch(all, this.server, (key) => this.isIDBProtectedDuringRestore(key));
      for (let i = 0; i < pending.length; i++) {
        const e = pending[i];
        const status = results[i];
        if (status === "skipped") {
          // Preserve unsynced local IndexedDB data (or writes made during the
          // asynchronous restore); pollIDB will push it with its recorded base
          // version for conflict detection.
          this.unrestoredIDB.delete(e.key);
          continue;
        }
        if (e.deleted) this.unrestoredIDB.delete(e.key);
        else if (status === "ok") this.unrestoredIDB.delete(e.key);
        else this.unrestoredIDB.add(e.key);
      }
    } finally {
      this.restoringIDB = false;
      this.restoreIDBProtectedAll = false;
    }
  }

  private limitKB(bytes: number): number {
    return Math.max(1, Math.round(bytes / 1024));
  }

  private limitMB(bytes: number): string {
    if (bytes >= 1 << 20) {
      const mb = bytes / (1 << 20);
      return (Number.isInteger(mb) ? mb.toFixed(0) : mb.toFixed(1)) + " MB";
    }
    return this.limitKB(bytes) + " KB";
  }

  private warnOversized(source: string, keys: string[]): void {
    const unique = Array.from(new Set(keys));
    if (!unique.length) return;
    const sample = unique
      .slice(0, 3)
      .map((k) => (k.length > 48 ? k.slice(0, 45) + "…" : k))
      .join(", ");
    const extra = unique.length > 3 ? ` 等 ${unique.length} 条` : "";
    this.warn(`部分 ${source} 插件数据超过单条 ${this.limitKB(this.maxValueBytes)} KB 上限，未同步到云端：${sample}${extra}`);
  }

  // Targeted diff for hook/storage events that identify the changed key.
  // Falls back to the full poll when local storage is unavailable or a clear
  // happened, mirroring pollLocalStorage semantics for just those keys.
  private async pollLocalStorageKeys(keys: string[]): Promise<boolean> {
    if (this.sawClear) {
      for (const k of keys) this.pendingLSKeys.add(k);
      this.lsScanRequested = true;
      this.lsFullScanRequested = true;
      return await this.pollLocalStorage();
    }
    if (this.pushing) {
      for (const k of keys) this.pendingLSKeys.add(k);
      this.lsScanRequested = true;
      return true;
    }
    const changes: Change[] = [];
    const oversized: string[] = [];
    let available = true;
    try {
      for (const key of keys) {
        if (isInternalKey(key)) continue;
        const skey = LS_PREFIX + key;
        if (!validStorageKey(skey)) continue;
        let value: string | null;
        try {
          value = localStorage.getItem(key);
        } catch {
          available = false;
          break;
        }
        const sv = this.server.get(skey);
        if (value === null) {
          if (!sv) continue;
          if (this.unrestoredLS.has(skey)) continue;
          changes.push({ key: skey, value: null, base_version: this.dirtyBase(skey, sv.version) });
          continue;
        }
        this.unrestoredLS.delete(skey);
        if (sv && sv.value === value) {
          this.clearDirty(skey);
          continue;
        }
        if (utf8ByteLength(value) > this.maxValueBytes) {
          oversized.push(key);
          continue;
        }
        changes.push({ key: skey, value, base_version: this.dirtyBase(skey, sv ? sv.version : 0) });
      }
    } catch {
      available = false;
    }
    if (!available) return false;
    if (oversized.length) this.warnOversized("localStorage", oversized);
    const hadChanges = changes.length > 0;
    await this.push(changes);
    return hadChanges;
  }

  private async pollLocalStorage(): Promise<boolean> {
    if (this.pushing) return true;
    const { available, values } = readLocalUserStorage();
    let local = values;
    if (!available) return false;
    if (this.sawClear) {
      this.sawClear = false;
      let missingCloud = 0;
      for (const [key, val] of this.server) {
        if (!key.startsWith(LS_PREFIX)) continue;
        missingCloud++;
        const lk = key.slice(LS_PREFIX.length);
        let ok: boolean;
        try {
          if (localStorage.getItem(lk) !== val.value) {
            localStorage.setItem(lk, val.value);
          }
          ok = localStorage.getItem(lk) === val.value;
        } catch {
          ok = false;
        }
        if (ok) this.clearDirty(key);
        else this.unrestoredLS.add(key);
      }
      if (missingCloud > 0) {
        this.warn("检测到本地浏览器存储被清空，已恢复云端插件数据并暂停删除以避免误删");
        local = readLocalUserStorage().values;
      }
    }
    const present = new Set<string>();
    const changes: Change[] = [];
    const oversized: string[] = [];
    for (const [key, value] of local) {
      const skey = LS_PREFIX + key;
      if (!validStorageKey(skey)) continue;
      present.add(skey);
      this.unrestoredLS.delete(skey);
      const sv = this.server.get(skey);
      if (sv && sv.value === value) {
        this.clearDirty(skey);
        continue;
      }
      if (!sv || sv.value !== value) {
        if (utf8ByteLength(value) > this.maxValueBytes) {
          oversized.push(key);
          continue;
        }
        changes.push({ key: skey, value, base_version: this.dirtyBase(skey, sv ? sv.version : 0) });
      }
    }
    if (oversized.length) this.warnOversized("localStorage", oversized);
    for (const [key, sv] of Array.from(this.server)) {
      if (key.startsWith(LS_PREFIX) && !present.has(key)) {
        if (this.unrestoredLS.has(key)) continue;
        changes.push({ key, value: null, base_version: this.dirtyBase(key, sv.version) });
      }
    }
    const hadChanges = changes.length > 0;
    await this.push(changes);
    return hadChanges;
  }

  private async pollIDB(scheduled = false): Promise<boolean> {
    if (!this.idbReady || this.idbScanning || this.pushing) return true;
    this.idbScanning = true;
    try {
      let onlyStores: Set<string> | undefined;
      let checkedKeys: Set<string> | undefined;
      let scan: IDBScanResult;
      if (this.sawIDBClear) {
        this.sawIDBClear = false;
        this.idbFullScanNeeded = false;
        this.dirtyIDBStores.clear();
        this.dirtyIDBKeys.clear();
        const hadCloud = Array.from(this.server.keys()).some((k) => k.startsWith(IDB_PREFIX) || k.startsWith(IDB_META_PREFIX));
        if (hadCloud) {
          for (const key of Object.keys(this.dirty)) {
            if (key.startsWith(IDB_PREFIX) || key.startsWith(IDB_META_PREFIX)) delete this.dirty[key];
          }
          this.persistDirty();
          await this.restoreIDB();
          this.warn("检测到 IndexedDB 插件数据被清空，已恢复云端数据并暂停删除以避免误删");
        }
        scan = await scanLocalIDB(undefined, this.maxValueBytes);
        this.lastIDBFullScanAt = Date.now();
      } else if (this.idbInitialReconcileNeeded) {
        this.idbInitialReconcileNeeded = false;
        this.idbFullScanNeeded = false;
        this.dirtyIDBStores.clear();
        this.dirtyIDBKeys.clear();
        scan = await scanLocalIDB(undefined, this.maxValueBytes, (skey) => {
          const sv = this.server.get(skey);
          return !!sv && !(skey in this.dirty);
        });
        this.lastIDBFullScanAt = Date.now();
      } else if (this.idbFullScanNeeded) {
        this.idbFullScanNeeded = false;
        this.dirtyIDBStores.clear();
        this.dirtyIDBKeys.clear();
        scan = await scanLocalIDB(undefined, this.maxValueBytes);
        this.lastIDBFullScanAt = Date.now();
      } else if (this.dirtyIDBStores.size || this.dirtyIDBKeys.size) {
        onlyStores = this.dirtyIDBStores.size ? new Set(this.dirtyIDBStores) : undefined;
        const keyGroups = new Map(this.dirtyIDBKeys);
        this.dirtyIDBStores.clear();
        this.dirtyIDBKeys.clear();
        const storeScan = onlyStores ? await scanLocalIDB(onlyStores, this.maxValueBytes) : null;
        const keyScan = keyGroups.size ? await scanLocalIDBKeys(keyGroups, this.maxValueBytes) : null;
        scan = {
          values: new Map([...(storeScan?.values || []), ...(keyScan?.values || [])]),
          present: new Set([...(storeScan?.present || []), ...(keyScan?.present || [])]),
          complete: (storeScan?.complete ?? true) && (keyScan?.complete ?? true),
          oversized: [...(storeScan?.oversized || []), ...(keyScan?.oversized || [])],
        };
        checkedKeys = keyScan?.checked;
      } else if (
        scheduled &&
        this.idbHookInstalled &&
        this.lastIDBFullScanAt > 0 &&
        Date.now() - this.lastIDBFullScanAt < IDB_IDLE_FULL_SCAN_MS
      ) {
        // Same-window writes are captured by the hook and synced per key.
        // Avoid re-reading and serializing every IndexedDB record on each
        // scheduled poll; keep a slow idle safety scan for unhooked writers.
        return false;
      } else {
        scan = await scanLocalIDB(undefined, this.maxValueBytes);
        this.lastIDBFullScanAt = Date.now();
      }
      const { values, present, complete, oversized } = scan;
      if (oversized.length) this.warnOversized("IndexedDB", oversized);
      const changes: Change[] = [];
      for (const [key, value] of values) {
        this.unrestoredIDB.delete(key);
        const sv = this.server.get(key);
        if (sv && sv.value === value) {
          this.clearDirty(key);
          continue;
        }
        if (!sv || sv.value !== value) {
          changes.push({ key, value, base_version: this.dirtyBase(key, sv ? sv.version : 0) });
        }
      }
      // Never infer deletions from an incomplete local scan; a missing store/DB
      // or failed initial restore must not erase cloud data.
      for (const [key, sv] of Array.from(this.server)) {
        if ((key.startsWith(IDB_PREFIX) || key.startsWith(IDB_META_PREFIX)) && !present.has(key)) {
          if (this.unrestoredIDB.has(key)) continue;
          if (!complete) continue;
          if (onlyStores || checkedKeys) {
            const token = storeTokenOfKey(key);
            const storeScanned = !!token && !!onlyStores && onlyStores.has(token);
            const keyScanned = !!checkedKeys && checkedKeys.has(key);
            if (!storeScanned && !keyScanned) continue;
          }
          changes.push({ key, value: null, base_version: this.dirtyBase(key, sv.version) });
        }
      }
      const hadChanges = changes.length > 0;
      await this.push(changes);
      return hadChanges;
    } finally {
      this.idbScanning = false;
      this.wakeIdleWaiters();
    }
  }

  private recordServerState(e: StorageEntry) {
    this.unrestoredLS.delete(e.key);
    this.unrestoredIDB.delete(e.key);
    const prev = this.server.get(e.key);
    if (prev) this.serverBytes -= prev.bytes ?? utf8ByteLength(prev.value);
    if (e.deleted) {
      this.server.delete(e.key);
      delete this.meta[e.key];
    } else {
      const bytes = utf8ByteLength(e.value);
      this.server.set(e.key, { value: e.value, version: e.version, bytes });
      this.serverBytes += bytes;
      this.meta[e.key] = e.version;
    }
    if (this.serverBytes < 0) this.serverBytes = 0;
    this.persistMeta();
  }

  private applyServerState(e: StorageEntry) {
    this.recordServerState(e);
    this.clearDirty(e.key);
  }

  private requestRescanFor(keys: string[]) {
    let needLSCheck = false;
    let needIDBCheck = false;
    for (const key of keys) {
      if (key.startsWith(LS_PREFIX)) {
        this.pendingLSKeys.add(key.slice(LS_PREFIX.length));
        needLSCheck = true;
      } else if (key.startsWith(IDB_PREFIX) || key.startsWith(IDB_META_PREFIX)) {
        this.idbFullScanNeeded = true;
        needIDBCheck = true;
      }
    }
    if (needLSCheck) {
      this.lsScanRequested = true;
      if (this.started && !this.isHidden()) this.scheduleLocalStorage(120);
    }
    if (needIDBCheck && this.started && this.idbReady && !this.isHidden()) {
      this.scheduleIDBPoll(250);
    }
  }

  private async push(changes: Change[]) {
    if (!changes.length || this.pushing) return;
    const ordered = orderChanges(changes);
    const stamps = new Map<string, number>();
    for (const change of ordered) stamps.set(change.key, this.mutationStamp(change.key));
    this.beginPersistBatch();
    for (const change of ordered) this.markDirty(change.key, change.base_version);
    this.endPersistBatch();
    this.pushing = true;
    try {
      const retryChanges: Change[] = [];
      const pending = ordered;
      for (let offset = 0; offset < pending.length; offset += MAX_CHANGES_PER_PUSH) {
        const batch = pending.slice(offset, offset + MAX_CHANGES_PER_PUSH);
        const result = await this.pushBatch(batch, stamps);
        if (result.retries.length) retryChanges.push(...result.retries);
        if (!result.ok) break;
      }
      if (retryChanges.length) {
        const retry = retryChanges;
        setTimeout(() => void this.push(retry), 0);
      }
    } finally {
      this.pushing = false;
      this.wakeIdleWaiters();
    }
  }

  private async pushBatch(batch: Change[], stamps: Map<string, number>): Promise<{ ok: boolean; retries: Change[] }> {
    const retries: Change[] = [];
    try {
      const body = JSON.stringify({ changes: batch });
      const init: RequestInit = {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json", "Accept-Language": runtimeAcceptLanguage() },
        body,
      };
      if (this.isHidden() && body.length < 60000) (init as any).keepalive = true;
      const res = await fetch(this.boot.apiBase + "/storage", init);
      if (!res.ok) {
        this.lastError = `HTTP ${res.status}`;
        if (res.status === 413) {
          this.warn(
            `插件存储超出容量限制，部分数据未能同步到云端（最多 ${this.maxEntries} 条 / ${this.limitMB(
              this.maxTotalBytes
            )}，单条 ${this.limitKB(this.maxValueBytes)} KB）`
          );
        } else if (res.status === 401) {
          this.warn("运行会话已过期，插件存储无法同步；请返回管理器重新启动游戏");
        } else if (res.status >= 400) {
          this.warn(`插件存储同步失败（HTTP ${res.status}），将在稍后重试`);
        }
        return { ok: false, retries };
      }
      this.lastError = "";
      this.lastSyncedAt = Date.now();
      const data = (await res.json()) as { applied?: StorageEntry[]; conflicts?: StorageEntry[] };
      this.beginPersistBatch();
      try {
        const batchByKey = new Map(batch.map((c) => [c.key, c]));
        const changedSince = (localChange: Change | undefined): boolean => {
          if (!localChange) return false;
          const stamp = stamps.get(localChange.key) ?? 0;
          return this.localChangedSince(localChange, stamp);
        };
        for (const e of data.applied || []) {
          const localChange = batchByKey.get(e.key);
          if (localChange && changedSince(localChange)) {
            // The server accepted the old copy while the game kept writing.
            // Keep the newer local value and push it on top of the new version.
            this.recordServerState(e);
            this.markDirty(e.key, e.version);
            this.requestRescanFor([e.key]);
            continue;
          }
          this.applyServerState(e);
        }
        let conflictCount = 0;
        let overrideCount = 0;
        for (const e of data.conflicts || []) {
          conflictCount++;
          const localChange = batchByKey.get(e.key);
          if (localChange && changedSince(localChange)) {
            // Local value changed again after this conflict snapshot; keep the
            // original base so the next push re-surfaces the conflict with the
            // latest local value instead of overwriting it.
            this.recordServerState(e);
            this.requestRescanFor([e.key]);
            continue;
          }
          let override = false;
          if (this.onConflict && localChange) {
            try {
              const answer = this.onConflict({
                key: e.key,
                local: localChange.value === null ? null : localChange.value,
                server: e,
              });
              override = answer && typeof (answer as any).then === "function" ? !!(await answer) : !!answer;
            } catch {
              override = false;
            }
          }
          if (localChange && changedSince(localChange)) {
            this.recordServerState(e);
            this.requestRescanFor([e.key]);
            continue;
          }
          if (override && localChange) {
            overrideCount++;
            retries.push({ key: e.key, value: localChange.value, base_version: e.version });
            this.markDirty(e.key, e.version);
            continue;
          }
          this.applyServerState(e);
          if (e.key.startsWith(LS_PREFIX)) {
            const lk = e.key.slice(LS_PREFIX.length);
            this.writeLocalQuietly(() => {
              try {
                if (e.deleted) localStorage.removeItem(lk);
                else if (localStorage.getItem(lk) !== e.value) localStorage.setItem(lk, e.value);
              } catch {
                /* ignore */
              }
            });
          } else if (e.key.startsWith(IDB_PREFIX) || e.key.startsWith(IDB_META_PREFIX)) {
            await applyIDBEntry(e, this.server);
          }
        }
        if (conflictCount > 0) {
          if (overrideCount > 0) {
            this.warn(`插件存储有 ${conflictCount} 个键与云端冲突，其中 ${overrideCount} 个将用本地版本覆盖`);
          }
          if (overrideCount < conflictCount) {
            this.warn(`插件存储有 ${conflictCount} 个键与云端冲突，已采用云端版本`);
          }
        }
        return { ok: true, retries };
      } finally {
        this.endPersistBatch();
      }
    } catch {
      this.lastError = "network";
      /* retry on next poll */
      return { ok: false, retries };
    }
  }

  async clearAll(): Promise<void> {
    const waitPush = () => this.waitIdleFlags(Date.now() + 2000, false);
    const local = readLocalUserStorage();
    if (local.available) {
      for (const key of local.values.keys()) {
        try {
          localStorage.removeItem(key);
        } catch {
          /* ignore */
        }
      }
    }
    try {
      const scan = await scanLocalIDB();
      for (const key of scan.present) {
        if (!key.startsWith(IDB_PREFIX)) continue;
        await applyIDBEntry({ key, value: "", version: 0, deleted: true }, this.server);
      }
    } catch {
      /* ignore IndexedDB cleanup errors */
    }
    const changes: Change[] = [];
    for (const [key, val] of Array.from(this.server)) {
      if (key.startsWith(LS_PREFIX) || key.startsWith(IDB_PREFIX) || key.startsWith(IDB_META_PREFIX)) {
        changes.push({ key, value: null, base_version: val.version });
      }
    }
    this.dirtyIDBStores.clear();
    this.dirtyIDBKeys.clear();
    this.idbFullScanNeeded = true;
    for (let i = 0; i < changes.length; i += MAX_CHANGES_PER_PUSH) {
      await waitPush();
      await this.push(changes.slice(i, i + MAX_CHANGES_PER_PUSH));
    }
    await waitPush();
    this.dirty = {};
    this.persistDirty();
  }
}
