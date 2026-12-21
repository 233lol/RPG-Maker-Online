import test from "node:test";
import assert from "node:assert/strict";
import { StorageSyncer } from "../src/storage_sync.ts";

function installLocalStorage(opts: { failKey?: string } = {}) {
  const store = new Map<string, string>();
  const state = { failKey: opts.failKey, unavailable: false };
  const mock = {
    get length() {
      if (state.unavailable) throw new Error("storage blocked");
      return store.size;
    },
    key(i: number) {
      if (state.unavailable) throw new Error("storage blocked");
      return Array.from(store.keys())[i] ?? null;
    },
    getItem(k: string) {
      if (state.unavailable) throw new Error("storage blocked");
      return store.has(k) ? store.get(k)! : null;
    },
    setItem(k: string, v: string) {
      if (state.unavailable) throw new Error("storage blocked");
      if (state.failKey === k) throw new Error("QuotaExceededError");
      store.set(k, String(v));
    },
    removeItem(k: string) {
      if (state.unavailable) throw new Error("storage blocked");
      store.delete(k);
    },
    clear() {
      store.clear();
    },
  };
  (globalThis as any).localStorage = mock;
  return { store, state };
}

function installFetchSpy() {
  const calls: any[] = [];
  (globalThis as any).fetch = async (url: string, init?: any) => {
    calls.push({ url, init });
    return {
      ok: true,
      json: async () => ({ applied: [], conflicts: [] }),
    };
  };
  return calls;
}

test("storage sync does not delete cloud entries whose local restore failed", async () => {
  const { state } = installLocalStorage({ failKey: "settings" });
  const calls = installFetchSpy();
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [{ key: "ls:settings", value: "abc", version: 1 }],
  });
  (syncer as any).applyBootLocalStorage();
  assert.equal(await (syncer as any).pollLocalStorage(), false);
  assert.equal(calls.length, 0);
  // Once local storage works again, the entry can be restored normally.
  state.failKey = undefined;
  (syncer as any).unrestoredLS.clear();
  (globalThis as any).localStorage.setItem("settings", "abc");
  assert.equal(await (syncer as any).pollLocalStorage(), false);
  assert.equal(calls.length, 0);
});

test("storage sync skips deletion when localStorage is unavailable", async () => {
  const { state } = installLocalStorage();
  const calls = installFetchSpy();
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [{ key: "ls:settings", value: "abc", version: 1 }],
  });
  state.unavailable = true;
  assert.equal(await (syncer as any).pollLocalStorage(), false);
  assert.equal(calls.length, 0);
});

test("storage sync does not delete IndexedDB entries when restore/support is unavailable", async () => {
  installLocalStorage();
  const calls = installFetchSpy();
  const prevIDB = (globalThis as any).indexedDB;
  (globalThis as any).indexedDB = undefined;
  try {
    const syncer = new StorageSyncer({
      apiBase: "/_rmo/api",
      storage: [{ key: "idb:mydb/store/%22k%22", value: "1", version: 2 }],
    });
    await (syncer as any).restoreIDB();
    (syncer as any).idbReady = true;
    assert.equal(await (syncer as any).pollIDB(), false);
    assert.equal(calls.length, 0);
  } finally {
    if (prevIDB === undefined) delete (globalThis as any).indexedDB;
    else (globalThis as any).indexedDB = prevIDB;
  }
});
