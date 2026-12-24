// Test helpers shared by sync coverage tests (no node:test calls here).

export function installFakeIndexedDB(opts: { failOpen?: boolean; throwOpen?: boolean } = {}) {
  class FakeDB {
    name: string;
    version: number;
    stores = new Map<string, Map<any, any>>();
    objectStoreNames: any;
    listeners = new Map<string, Function[]>();
    constructor(name: string, version: number) {
      this.name = name;
      this.version = version;
      const stores = this.stores;
      this.objectStoreNames = {
        contains: (n: string) => stores.has(n),
        get length() {
          return stores.size;
        },
        [Symbol.iterator]: function* () {
          yield* stores.keys();
        },
      };
    }
    createObjectStore(name: string) {
      if (this.stores.has(name)) throw new Error("exists");
      this.stores.set(name, new Map());
      return {};
    }
    addEventListener(type: string, fn: Function) {
      this.listeners.set(type, [...(this.listeners.get(type) || []), fn]);
    }
    close() {
      const fns = this.listeners.get("close") || [];
      this.listeners.delete("close");
      for (const fn of fns) fn();
    }
    transaction(storeName: string, _mode: string) {
      const store = this.stores.get(storeName);
      if (!store) throw new Error("missing store");
      const tx: any = { oncomplete: null, onerror: null, onabort: null };
      const schedule = () => queueMicrotask(() => tx.oncomplete?.());
      tx.objectStore = (name: string) => {
        if (name !== storeName) throw new Error("missing store");
        return {
          put(rec: any, key?: any) {
            if (key !== undefined) store.set(key, rec);
            else store.set(rec && rec.name !== undefined ? rec.name : key, rec);
            schedule();
            return {};
          },
          delete(key: any) {
            store.delete(key);
            schedule();
            return {};
          },
          clear() {
            store.clear();
            schedule();
            return {};
          },
          getAll() {
            const req: any = {};
            queueMicrotask(() => {
              req.result = [...store.values()];
              req.onsuccess?.();
            });
            return req;
          },
        };
      };
      return tx;
    }
  }
  const databases = new Map<string, FakeDB>();
  const api = {
    open(name: string, version?: number) {
      if (opts.throwOpen) throw new Error("security");
      const req: any = {};
      queueMicrotask(() => {
        if (opts.failOpen) {
          req.onerror?.();
          return;
        }
        let db = databases.get(name);
        const needsUpgrade = !db || (version !== undefined && version > db.version);
        if (needsUpgrade) {
          db = new FakeDB(name, version ?? db?.version ?? 1);
          databases.set(name, db);
          req.result = db;
          req.onupgradeneeded?.();
        } else {
          req.result = db;
        }
        req.onsuccess?.();
      });
      return req;
    },
  };
  const previous = (globalThis as any).indexedDB;
  (globalThis as any).indexedDB = api;
  return {
    databases,
    database(name: string) {
      return databases.get(name)!;
    },
    entries(name = "rmo-journal") {
      return databases.get(name)?.stores.get("entries") || new Map<any, any>();
    },
    resetJournalCache() {
      for (const db of databases.values()) {
        for (const fn of db.listeners.get("versionchange") || []) fn();
      }
      databases.clear();
    },
    uninstall() {
      this.resetJournalCache();
      if (previous === undefined) delete (globalThis as any).indexedDB;
      else (globalThis as any).indexedDB = previous;
    },
  };
}

export const tick = (ms = 0) => new Promise((r) => setTimeout(r, ms));
