// Path-mode games share their origin with the manager UI and with other
// games, and multiple accounts may launch the same game on one origin. Local
// storage namespaces must therefore be scoped per game and user. The runtime
// installs scoped facades in the game window before any game script runs:
// - storage keys are prefixed with "rmo:g:<game-key>:u:<user-id>:" when a user
//   id is known (or legacy "rmo:g:<game-key>:" for callers without one)
// - IndexedDB database names are prefixed the same way
// This isolates plugin localStorage, save journals and caches between accounts.
// Host-mode games without a known user id keep native storage untouched.

let activePrefix: string | null = null;

export function logicalIDBName(name: string): string {
  if (activePrefix && name.startsWith(activePrefix)) return name.slice(activePrefix.length);
  return name;
}

function notifyLocalStorage(cleared: boolean, key?: string): void {
  try {
    if (typeof window === "undefined") return;
    if (cleared) {
      window.dispatchEvent(new CustomEvent("__rmo-localstorage-cleared"));
    }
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
}

function createScopedStorage(native: Storage, prefix: string, isLocal: boolean): Storage {
  let cachedKeys: string[] | null = null;
  let cachedNativeLength = -1;
  const prefixedKeys = (): string[] => {
    let len: number;
    try {
      len = native.length;
    } catch {
      return [];
    }
    if (cachedKeys !== null && len === cachedNativeLength) return cachedKeys;
    const out: string[] = [];
    try {
      for (let i = 0; i < len; i++) {
        const k = native.key(i);
        if (k !== null && k.startsWith(prefix)) out.push(k.slice(prefix.length));
      }
    } catch {
      return out;
    }
    cachedKeys = out;
    cachedNativeLength = len;
    return out;
  };
  const syncCacheLength = () => {
    if (cachedKeys === null) return;
    try {
      cachedNativeLength = native.length;
    } catch {
      cachedKeys = null;
    }
  };
  const noteKeyChange = (key: string, present: boolean) => {
    if (cachedKeys === null) return;
    const idx = cachedKeys.indexOf(key);
    if (present) {
      if (idx < 0) cachedKeys.push(key);
    } else if (idx >= 0) {
      cachedKeys.splice(idx, 1);
    }
    syncCacheLength();
  };

  const api = {
    get length(): number {
      return prefixedKeys().length;
    },
    key(index: number): string | null {
      const keys = prefixedKeys();
      const i = Number(index);
      if (!Number.isFinite(i) || i < 0 || i >= keys.length) return null;
      return keys[Math.trunc(i)];
    },
    getItem(key: string): string | null {
      return native.getItem(prefix + String(key));
    },
    setItem(key: string, value: string): void {
      const logical = String(key);
      native.setItem(prefix + logical, String(value));
      noteKeyChange(logical, true);
      if (isLocal) notifyLocalStorage(false, logical);
    },
    removeItem(key: string): void {
      const logical = String(key);
      native.removeItem(prefix + logical);
      noteKeyChange(logical, false);
      if (isLocal) notifyLocalStorage(false, logical);
    },
    clear(): void {
      for (const k of prefixedKeys()) {
        try {
          native.removeItem(prefix + k);
        } catch {
          /* ignore */
        }
      }
      // Some removals may have failed; rescan next time instead of assuming
      // the namespace is empty.
      cachedKeys = null;
      cachedNativeLength = -1;
      if (isLocal) notifyLocalStorage(true);
    },
  };

  const target = api as unknown as Record<PropertyKey, any>;
  try {
    if (typeof Storage !== "undefined") Object.setPrototypeOf(target, Storage.prototype);
  } catch {
    /* ignore */
  }
  if (isLocal) {
    try {
      if (typeof window !== "undefined") {
        const win: any = window;
        const invalidate = () => {
          cachedKeys = null;
          cachedNativeLength = -1;
        };
        let storedOnStorage: any = null;
        try {
          storedOnStorage = win.onstorage;
        } catch {
          /* ignore */
        }
        const wrappedOnStorage = function (this: any, ev: any) {
          invalidate();
          if (typeof storedOnStorage !== "function") return undefined;
          const rewritten = scopedStorageEvent(ev, prefix);
          if (!rewritten) return undefined;
          return storedOnStorage.call(this, rewritten);
        };
        try {
          Object.defineProperty(win, "onstorage", {
            configurable: true,
            get() {
              return wrappedOnStorage;
            },
            set(fn: any) {
              storedOnStorage = typeof fn === "function" ? fn : null;
            },
          });
        } catch {
          if (!win.onstorage) win.onstorage = wrappedOnStorage;
        }
      }
    } catch {
      /* storage event bridge unavailable */
    }
  }
  const proxy = new Proxy(target, {
    get(t, prop) {
      if (typeof prop === "string" && !(prop in t)) {
        return api.getItem(prop);
      }
      const val = Reflect.get(t, prop, t);
      return typeof val === "function" ? val.bind(api) : val;
    },
    set(t, prop, value) {
      if (typeof prop === "string" && !(prop in t)) {
        api.setItem(prop, String(value));
        return true;
      }
      return Reflect.set(t, prop, value, t);
    },
    deleteProperty(t, prop) {
      if (typeof prop === "string" && !(prop in t)) {
        api.removeItem(prop);
        return true;
      }
      return Reflect.deleteProperty(t, prop);
    },
    has(t, prop) {
      if (typeof prop === "string" && !(prop in t)) return api.getItem(prop) !== null;
      return Reflect.has(t, prop);
    },
    ownKeys(_t) {
      // Proxy invariants require every non-configurable own key to be listed;
      // all helper methods on api are configurable.
      return prefixedKeys() as unknown as ArrayLike<string | symbol>;
    },
    getOwnPropertyDescriptor(t, prop) {
      if (typeof prop === "string" && !(prop in t)) {
        const value = api.getItem(prop);
        if (value === null) return undefined;
        return { value, writable: true, enumerable: true, configurable: true };
      }
      return Reflect.getOwnPropertyDescriptor(t, prop);
    },
  });
  return proxy as unknown as Storage;
}

function wrapOpenRequest<T extends IDBRequest>(req: T, logicalName: string): T {
  const dbProxies = new WeakMap<object, IDBDatabase>();
  const wrapResult = (result: any): any => {
    if (result && typeof IDBDatabase !== "undefined" && result instanceof IDBDatabase) {
      let proxy = dbProxies.get(result);
      if (!proxy) {
        proxy = wrapDB(result, logicalName, wrapTX);
        dbProxies.set(result, proxy);
      }
      return proxy;
    }
    return result;
  };
  const bound = new Map<PropertyKey, any>();
  return new Proxy(req, {
    get(target, prop) {
      if (prop === "result") return wrapResult(Reflect.get(target, "result", target));
      const val = Reflect.get(target, prop, target);
      if (typeof val === "function") {
        let f = bound.get(prop);
        if (!f) {
          f = val.bind(target);
          bound.set(prop, f);
        }
        return f;
      }
      return val;
    },
    set(target, prop, value) {
      return Reflect.set(target, prop, value, target);
    },
  }) as T;
}

function wrapTX(tx: IDBTransaction, dbProxy: IDBDatabase): IDBTransaction {
  const bound = new Map<PropertyKey, any>();
  return new Proxy(tx, {
    get(target, prop) {
      if (prop === "db") return dbProxy;
      const val = Reflect.get(target, prop, target);
      if (typeof val === "function") {
        let f = bound.get(prop);
        if (!f) {
          f = val.bind(target);
          bound.set(prop, f);
        }
        return f;
      }
      return val;
    },
    set(target, prop, value) {
      return Reflect.set(target, prop, value, target);
    },
  }) as IDBTransaction;
}

function wrapDB(
  db: IDBDatabase,
  logicalName: string,
  wrapTransaction: (tx: IDBTransaction, dbProxy: IDBDatabase) => IDBTransaction
): IDBDatabase {
  const bound = new Map<PropertyKey, any>();
  // Assigned below and read lazily by the proxy closure after initialization.
  // eslint-disable-next-line prefer-const
  let self: IDBDatabase;
  const proxy = new Proxy(db, {
    get(target, prop) {
      if (prop === "name") return logicalName;
      if (prop === "transaction") {
        let f = bound.get(prop);
        if (!f) {
          f = (storeNames: string | string[], mode?: IDBTransactionMode, options?: IDBTransactionOptions) => {
            const tx = mode === undefined ? target.transaction(storeNames as any) : target.transaction(storeNames as any, mode, options);
            return wrapTransaction(tx, self);
          };
          bound.set(prop, f);
        }
        return f;
      }
      const val = Reflect.get(target, prop, target);
      if (typeof val === "function") {
        let f = bound.get(prop);
        if (!f) {
          f = val.bind(target);
          bound.set(prop, f);
        }
        return f;
      }
      return val;
    },
    set(target, prop, value) {
      return Reflect.set(target, prop, value, target);
    },
  }) as IDBDatabase;
  self = proxy;
  return proxy;
}

function createScopedIDB(native: IDBFactory, prefix: string): IDBFactory {
  const scopedDBName = (name: string) => prefix + String(name);
  const open = (name: string, version?: number): IDBOpenDBRequest => {
    const logical = String(name);
    const physical = scopedDBName(logical);
    const req = version === undefined ? native.open(physical) : native.open(physical, version);
    return wrapOpenRequest(req, logical);
  };
  const del = (name: string): IDBOpenDBRequest => {
    const logical = String(name);
    return wrapOpenRequest(native.deleteDatabase(scopedDBName(logical)), logical);
  };
  const databases = (): Promise<IDBDatabaseInfo[]> => {
    const anyNative = native as any;
    if (typeof anyNative.databases !== "function") return Promise.resolve([]);
    return Promise.resolve(anyNative.databases()).then((list: any[]) =>
      (list || [])
        .filter((d) => d && typeof d.name === "string" && d.name.startsWith(prefix))
        .map((d) => ({ name: d.name.slice(prefix.length), version: d.version }))
    );
  };
  const api = {
    open,
    deleteDatabase: del,
    databases,
    cmp(first: any, second: any): number {
      return native.cmp(first, second);
    },
  };
  return new Proxy(api as unknown as IDBFactory, {
    get(target, prop) {
      if (prop in target) {
        const val = (target as any)[prop];
        return typeof val === "function" ? val.bind(target) : val;
      }
      const val = Reflect.get(native as any, prop, native);
      return typeof val === "function" ? val.bind(native) : val;
    },
  });
}

function scopedStorageEvent(ev: any, prefix: string): any | null {
  let key: any;
  try {
    key = ev && ev.key;
  } catch {
    return ev;
  }
  if (key === null) return null;
  if (key === undefined) return ev;
  if (typeof key !== "string" || !prefix || !key.startsWith(prefix)) return null;
  const logicalKey = key.slice(prefix.length);
  try {
    const Ctor = typeof StorageEvent !== "undefined" ? StorageEvent : (globalThis as any).StorageEvent;
    if (typeof Ctor === "function") {
      return new Ctor("storage", {
        key: logicalKey,
        oldValue: ev.oldValue,
        newValue: ev.newValue,
        url: ev.url,
        storageArea: (window as any).localStorage,
      });
    }
  } catch {
    /* fall through to a proxy event */
  }
  try {
    const proxy = Object.create(ev);
    Object.defineProperty(proxy, "key", { value: logicalKey, enumerable: true, configurable: true });
    try {
      Object.defineProperty(proxy, "storageArea", { value: (window as any).localStorage, enumerable: true, configurable: true });
    } catch {
      /* ignore */
    }
    return proxy;
  } catch {
    return null;
  }
}

function installScopedStorageEventBridge(win: any): void {
  if (!win || win.__rmoStorageEventBridgeInstalled) return;
  if (typeof win.addEventListener !== "function" || typeof win.removeEventListener !== "function") return;
  const origAdd = win.addEventListener.bind(win);
  const origRemove = win.removeEventListener.bind(win);
  const storageWrappers = new Map<any, Array<{ wrapped: Function; capture: boolean }>>();
  const isStorageListener = (listener: any) =>
    typeof listener === "function" || (listener && typeof listener.handleEvent === "function");
  const captureOf = (options: any) => (typeof options === "object" && options ? !!options.capture : !!options);
  win.addEventListener = function (type: string, listener: any, options?: any) {
    if (type === "storage" && isStorageListener(listener)) {
      const capture = captureOf(options);
      let entries = storageWrappers.get(listener);
      if (!entries) {
        entries = [];
        storageWrappers.set(listener, entries);
      }
      let existing = entries.find((e) => e.capture === capture);
      if (!existing) {
        const wrapped = function (this: any, ev: any) {
          const rewritten = scopedStorageEvent(ev, activePrefix || "");
          if (!rewritten) return undefined;
          if (typeof listener === "function") return listener.call(this, rewritten);
          return listener.handleEvent(rewritten);
        };
        existing = { wrapped, capture };
        entries.push(existing);
      }
      return origAdd(type, existing.wrapped, options);
    }
    return origAdd(type, listener, options);
  };
  win.removeEventListener = function (type: string, listener: any, options?: any) {
    if (type === "storage" && isStorageListener(listener)) {
      const capture = captureOf(options);
      const entries = storageWrappers.get(listener);
      const entry = entries?.find((e) => e.capture === capture);
      if (entry) {
        entries!.splice(entries!.indexOf(entry), 1);
        if (!entries!.length) storageWrappers.delete(listener);
        return origRemove(type, entry.wrapped, options);
      }
    }
    return origRemove(type, listener, options);
  };
  try {
    win.__rmoStorageEventBridgeInstalled = true;
  } catch {
    /* ignore */
  }
}

function installWindowProperty(name: string, value: unknown): boolean {
  try {
    Object.defineProperty(window, name, { value, configurable: true });
    return true;
  } catch {
    try {
      Object.defineProperty(window, name, { get: () => value, configurable: true });
      return true;
    } catch {
      return false;
    }
  }
}

export function installStorageScope(gameKey: string, base?: string, userId?: number | string | null): void {
  if (!gameKey) return;
  const hasUser = userId !== undefined && userId !== null && String(userId) !== "";
  // Host-mode games without a user id have their own origin, so native
  // storage is already isolated per game and no prefix is needed. Once a user
  // id is known, scope even host mode so accounts sharing an origin cannot
  // read each other's journals or plugin storage.
  if (!base && !hasUser) return;
  const prefix = hasUser ? `rmo:g:${gameKey}:u:${userId}:` : "rmo:g:" + gameKey + ":";
  activePrefix = prefix;
  try {
    installScopedStorageEventBridge(window as any);
  } catch {
    /* storage event bridge is best-effort */
  }

  try {
    const nativeLocal = window.localStorage;
    if (nativeLocal) {
      const scoped = createScopedStorage(nativeLocal, prefix, true);
      if (!installWindowProperty("localStorage", scoped)) console.warn("[RMO] failed to scope localStorage");
    }
  } catch {
    /* storage unavailable */
  }
  try {
    const nativeSession = window.sessionStorage;
    if (nativeSession) {
      const scoped = createScopedStorage(nativeSession, prefix, false);
      if (!installWindowProperty("sessionStorage", scoped)) console.warn("[RMO] failed to scope sessionStorage");
    }
  } catch {
    /* storage unavailable */
  }
  try {
    const nativeIDB = window.indexedDB;
    if (nativeIDB) {
      const scoped = createScopedIDB(nativeIDB, prefix);
      if (!installWindowProperty("indexedDB", scoped)) {
        // Fallback: patch IDBFactory.prototype for this window realm.
        const proto: any = typeof IDBFactory !== "undefined" ? IDBFactory.prototype : null;
        if (proto) {
          const origOpen = proto.open;
          const origDelete = proto.deleteDatabase;
          const origDatabases = proto.databases;
          proto.open = function (this: IDBFactory, name: string, version?: number) {
            const logical = String(name);
            const physical = prefix + logical;
            const req = version === undefined ? origOpen.call(this, physical) : origOpen.call(this, physical, version);
            return wrapOpenRequest(req, logical);
          };
          proto.deleteDatabase = function (this: IDBFactory, name: string) {
            const logical = String(name);
            return wrapOpenRequest(origDelete.call(this, prefix + logical), logical);
          };
          if (typeof origDatabases === "function") {
            proto.databases = function (this: IDBFactory) {
              return Promise.resolve(origDatabases.call(this)).then((list: any[]) =>
                (list || [])
                  .filter((d) => d && typeof d.name === "string" && d.name.startsWith(prefix))
                  .map((d) => ({ name: d.name.slice(prefix.length), version: d.version }))
              );
            };
          }
        } else {
          console.warn("[RMO] failed to scope indexedDB");
        }
      }
    }
  } catch {
    /* indexedDB unavailable */
  }
}
