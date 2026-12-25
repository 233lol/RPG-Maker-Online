// Small in-memory IndexedDB implementation used by runtime unit tests.

type Handler = ((ev?: any) => void) | null;

function makeRequest(): any {
  const req: any = {
    result: undefined,
    error: null,
    readyState: "pending",
    onsuccess: null,
    onerror: null,
    onblocked: null,
    onupgradeneeded: null,
    addEventListener(type: string, fn: Function) {
      if (type === "success") req.onsuccess = fn;
      else if (type === "error") req.onerror = fn;
      else if (type === "upgradeneeded") req.onupgradeneeded = fn;
      else if (type === "blocked") req.onblocked = fn;
    },
    removeEventListener() {},
  };
  return req;
}

class FakeObjectStoreNames {
  constructor(private stores: Map<string, any>) {}
  contains(name: string) {
    return this.stores.has(name);
  }
  get length() {
    return this.stores.size;
  }
  item(i: number) {
    return Array.from(this.stores.keys())[i] ?? null;
  }
  [Symbol.iterator]() {
    return this.stores.keys();
  }
}

export class FakeObjectStore {
  name: string;
  keyPath: string | string[] | null;
  autoIncrement: boolean;
  records = new Map<any, any>();
  transaction: FakeTransaction | null = null;
  getCalls = 0;
  getAllCalls = 0;
  getAllKeysCalls = 0;
  private nextKey = 1;

  constructor(name: string, opts: { keyPath?: string | string[] | null; autoIncrement?: boolean } = {}) {
    this.name = name;
    this.keyPath = opts.keyPath === undefined ? null : opts.keyPath;
    this.autoIncrement = !!opts.autoIncrement;
  }

  private keyFor(value: any, key?: any): any {
    if (this.keyPath !== null && this.keyPath !== undefined) {
      if (key !== undefined) throw new TypeError("in-line keys required");
      if (Array.isArray(this.keyPath)) {
        const k = this.keyPath.map((p) => value?.[p]);
        if (k.some((x) => x === undefined)) throw new TypeError("missing key");
        return k;
      }
      const k = value?.[this.keyPath];
      if (k === undefined) throw new TypeError("missing key");
      return k;
    }
    if (key !== undefined) return key;
    if (this.autoIncrement) return this.nextKey++;
    throw new TypeError("no key");
  }

  put(value: any, key?: any): any {
    if (this.transaction?.mode === "readonly") throw new TypeError("readonly");
    const actualKey = this.keyFor(value, key);
    this.records.set(actualKey, value);
    const req = makeRequest();
    req.result = actualKey;
    queueMicrotask(() => {
      req.readyState = "done";
      req.onsuccess?.({ target: req });
    });
    this.transaction?._opDone();
    return req;
  }

  add(value: any, key?: any): any {
    return this.put(value, key);
  }

  delete(key: any): any {
    if (this.transaction?.mode === "readonly") throw new TypeError("readonly");
    this.records.delete(key);
    const req = makeRequest();
    queueMicrotask(() => {
      req.readyState = "done";
      req.onsuccess?.({ target: req });
    });
    this.transaction?._opDone();
    return req;
  }

  clear(): any {
    if (this.transaction?.mode === "readonly") throw new TypeError("readonly");
    this.records.clear();
    const req = makeRequest();
    queueMicrotask(() => {
      req.readyState = "done";
      req.onsuccess?.({ target: req });
    });
    this.transaction?._opDone();
    return req;
  }

  get(key: any): any {
    this.getCalls++;
    const req = makeRequest();
    queueMicrotask(() => {
      req.result = this.records.get(key);
      req.readyState = "done";
      req.onsuccess?.({ target: req });
    });
    this.transaction?._opDone();
    return req;
  }

  getAllKeys(): any {
    this.getAllKeysCalls++;
    const req = makeRequest();
    queueMicrotask(() => {
      req.result = Array.from(this.records.keys());
      req.readyState = "done";
      req.onsuccess?.({ target: req });
    });
    this.transaction?._opDone();
    return req;
  }

  getAll(): any {
    this.getAllCalls++;
    const req = makeRequest();
    queueMicrotask(() => {
      req.result = Array.from(this.records.values());
      req.readyState = "done";
      req.onsuccess?.({ target: req });
    });
    this.transaction?._opDone();
    return req;
  }

  count(): any {
    const req = makeRequest();
    queueMicrotask(() => {
      req.result = this.records.size;
      req.readyState = "done";
      req.onsuccess?.({ target: req });
    });
    this.transaction?._opDone();
    return req;
  }
}

export class FakeTransaction {
  db: FakeDatabase;
  mode: string;
  oncomplete: Handler = null;
  onerror: Handler = null;
  onabort: Handler = null;
  objectStoreNames: FakeObjectStoreNames;
  error: any = null;
  private pending = 0;
  private finished = false;
  storesUsed = new Set<FakeObjectStore>();

  constructor(db: FakeDatabase, storeNames: string[], mode: string) {
    this.db = db;
    this.mode = mode;
    this.objectStoreNames = new FakeObjectStoreNames(new Map(storeNames.map((n) => [n, true])));
  }

  _opDone() {
    this.pending++;
    queueMicrotask(() => {
      this.pending--;
      if (this.pending === 0 && !this.finished) {
        this.finished = true;
        queueMicrotask(() => {
          for (const store of this.storesUsed) if (store.transaction === this) store.transaction = null;
          this.oncomplete?.({ target: this });
        });
      }
    });
  }

  objectStore(name: string) {
    const store = this.db.stores.get(name);
    if (!store) throw new Error(`NotFoundError: ${name}`);
    store.transaction = this;
    this.storesUsed.add(store);
    return store;
  }

  abort() {
    this.error = new Error("aborted");
    this.onabort?.({ target: this });
  }
}

export class FakeDatabase {
  name: string;
  version: number;
  stores = new Map<string, FakeObjectStore>();
  objectStoreNames: FakeObjectStoreNames;
  closed = false;
  listeners = new Map<string, Function[]>();
  onversionchange: Function | null = null;
  onclose: Function | null = null;

  constructor(name: string, version = 1) {
    this.name = name;
    this.version = version;
    this.objectStoreNames = new FakeObjectStoreNames(this.stores);
  }

  createObjectStore(name: string, opts: any = {}) {
    if (this.stores.has(name)) throw new Error("ConstraintError");
    const store = new FakeObjectStore(name, opts);
    this.stores.set(name, store);
    return store;
  }

  deleteObjectStore(name: string) {
    this.stores.delete(name);
  }

  transaction(storeNames: string | string[], mode = "readonly", _options?: any) {
    if (this.closed) throw new Error("InvalidStateError");
    const names = typeof storeNames === "string" ? [storeNames] : Array.from(storeNames);
    for (const n of names) if (!this.stores.has(n)) throw new Error(`NotFoundError: ${n}`);
    return new FakeTransaction(this, names, mode);
  }

  close() {
    this.closed = true;
    const fns = this.listeners.get("close") || [];
    this.listeners.delete("close");
    for (const fn of fns) fn();
    this.onclose?.();
  }

  addEventListener(type: string, fn: Function) {
    this.listeners.set(type, [...(this.listeners.get(type) || []), fn]);
  }

  removeEventListener(type: string, fn: Function) {
    this.listeners.set(
      type,
      (this.listeners.get(type) || []).filter((f) => f !== fn)
    );
  }
}

export class FakeFactory {
  dbs = new Map<string, FakeDatabase>();
  openCalls: any[] = [];
  deleteCalls: string[] = [];
  failOpen = false;
  failOpenError = false;
  omitDatabases = false;

  open(name: string, version?: number): any {
    this.openCalls.push({ name, version });
    const req = makeRequest();
    if (this.failOpenError) throw new Error("open failed");
    queueMicrotask(() => {
      if (this.failOpen) {
        req.error = new Error("open error");
        req.onerror?.({ target: req });
        return;
      }
      let db = this.dbs.get(name);
      if (!db) {
        db = new FakeDatabase(name, version ?? 1);
        this.dbs.set(name, db);
        req.result = db;
        req.onupgradeneeded?.({ target: req, oldVersion: 0, newVersion: db.version });
      } else if (version !== undefined && version > db.version) {
        db.closed = false;
        db.version = version;
        req.result = db;
        req.onupgradeneeded?.({ target: req, oldVersion: 0, newVersion: version });
      } else {
        db.closed = false;
        req.result = db;
      }
      req.readyState = "done";
      req.onsuccess?.({ target: req });
    });
    return req;
  }

  deleteDatabase(name: string): any {
    this.deleteCalls.push(name);
    const req = makeRequest();
    queueMicrotask(() => {
      const db = this.dbs.get(name);
      if (db) {
        for (const fn of db.listeners.get("versionchange") || []) fn();
        db.close();
      }
      this.dbs.delete(name);
      req.result = undefined;
      req.readyState = "done";
      req.onsuccess?.({ target: req });
    });
    return req;
  }

  cmp(a: any, b: any): number {
    if (a === b) return 0;
    return a < b ? -1 : 1;
  }

  databases(): Promise<any[]> {
    if (this.omitDatabases) return undefined as any;
    return Promise.resolve(Array.from(this.dbs.entries()).map(([name, db]: [string, any]) => ({ name, version: db.version })));
  }
}

export function installFakeIDB() {
  const factory = new FakeFactory();
  const prev = {
    indexedDB: (globalThis as any).indexedDB,
    IDBDatabase: (globalThis as any).IDBDatabase,
    IDBTransaction: (globalThis as any).IDBTransaction,
    IDBObjectStore: (globalThis as any).IDBObjectStore,
    IDBFactory: (globalThis as any).IDBFactory,
  };
  const previousDesc = Object.getOwnPropertyDescriptor(globalThis, "indexedDB");
  Object.defineProperty(globalThis, "indexedDB", {
    value: factory,
    configurable: true,
    writable: true,
  });
  (globalThis as any).IDBDatabase = FakeDatabase;
  (globalThis as any).IDBTransaction = FakeTransaction;
  (globalThis as any).IDBObjectStore = FakeObjectStore;
  (globalThis as any).IDBFactory = FakeFactory;

  const createDB = (name: string, version = 1) => {
    const db = new FakeDatabase(name, version);
    factory.dbs.set(name, db);
    return db;
  };
  return {
    factory,
    createDB,
    database(name: string) {
      return factory.dbs.get(name)!;
    },
    uninstall() {
      if (previousDesc) Object.defineProperty(globalThis, "indexedDB", previousDesc);
      else delete (globalThis as any).indexedDB;
      for (const key of ["IDBDatabase", "IDBTransaction", "IDBObjectStore", "IDBFactory"] as const) {
        if (prev[key] === undefined) delete (globalThis as any)[key];
        else (globalThis as any)[key] = prev[key];
      }
    },
  };
}

export const microtask = () => new Promise<void>((r) => queueMicrotask(r));
