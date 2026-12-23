import test from "node:test";
import assert from "node:assert/strict";
import { StorageSyncer, decodeValue, encodeValue, encodeValueAsync, storeTokenOfKey, utf8ByteLength } from "../src/storage_sync.ts";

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

test("storage value codec handles Map, Set, RegExp, cycles and typed arrays", () => {
  const cyclic: any = { a: 1 };
  cyclic.self = cyclic;
  const original = {
    map: new Map<any, any>([
      ["k", { nested: new Set([1, 2]) }],
      [3, new Date(1234)],
    ]),
    re: /ab+c/gi,
    big: 99n,
    bytes: new Uint16Array([1, 65000]),
    cyclic,
  };
  const encoded = JSON.parse(JSON.stringify(encodeValue(original)));
  const decoded = decodeValue(encoded);
  assert.ok(decoded.map instanceof Map);
  assert.ok(decoded.map.get("k").nested instanceof Set);
  assert.deepEqual(Array.from(decoded.map.get("k").nested), [1, 2]);
  assert.equal(decoded.map.get(3).getTime(), 1234);
  assert.equal(decoded.re.source, "ab+c");
  assert.equal(decoded.re.flags, "gi");
  assert.equal(decoded.big, 99n);
  assert.ok(decoded.bytes instanceof Uint16Array);
  assert.deepEqual(Array.from(decoded.bytes), [1, 65000]);
  assert.equal(decoded.cyclic.a, 1);
  assert.equal(decoded.cyclic.self, undefined);
});

test("IndexedDB hook notifies the storage syncer on writes", () => {
  const prevWindow = (globalThis as any).window;
  const prevStore = (globalThis as any).IDBObjectStore;
  const events: string[] = [];
  class FakeStore {
    put() {
      return 1;
    }
    add() {
      return 1;
    }
    delete() {
      return 1;
    }
    clear() {
      return 1;
    }
  }
  (globalThis as any).window = {
    dispatchEvent(ev: any) {
      events.push(ev.type);
      return true;
    },
  };
  (globalThis as any).IDBObjectStore = FakeStore;
  try {
    const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    (syncer as any).installIDBHook();
    const store = new FakeStore();
    store.put();
    store.delete();
    assert.deepEqual(events, ["__rmo-idb-changed", "__rmo-idb-changed"]);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevStore === undefined) delete (globalThis as any).IDBObjectStore;
    else (globalThis as any).IDBObjectStore = prevStore;
  }
});

test("storage value codec round-trips Blob values asynchronously", async () => {
  const blob = new Blob([new Uint8Array([1, 2, 3])], { type: "application/x-test" });
  const encoded = JSON.parse(JSON.stringify(await encodeValueAsync({ blob, list: [blob] })));
  const decoded = decodeValue(encoded);
  assert.ok(decoded.blob instanceof Blob);
  assert.equal(decoded.blob.type, "application/x-test");
  assert.deepEqual(Array.from(new Uint8Array(await decoded.blob.arrayBuffer())), [1, 2, 3]);
  assert.deepEqual(Array.from(new Uint8Array(await decoded.list[0].arrayBuffer())), [1, 2, 3]);
});

test("storeTokenOfKey maps storage keys to their IDB store", () => {
  assert.equal(storeTokenOfKey("idbmeta:mydb/mystore"), "mydb/mystore");
  assert.equal(storeTokenOfKey("idb:mydb/mystore/%22k%22"), "mydb/mystore");
  assert.equal(storeTokenOfKey("ls:x"), null);
});

test("storage sync reports conflicts and clears all plugin storage", async () => {
  const { store } = installLocalStorage();
  store.set("local", "1");
  const calls: any[] = [];
  (globalThis as any).fetch = async (url: string, init: any) => {
    calls.push({ url, body: init?.body ? JSON.parse(init.body) : null });
    return {
      ok: true,
      status: 200,
      json: async () => ({
        applied: [],
        conflicts: [{ key: "ls:remote", value: "cloud", version: 2 }],
      }),
    };
  };
  const warnings: string[] = [];
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [
      { key: "ls:remote", value: "local", version: 1 },
      { key: "ls:other", value: "x", version: 3 },
    ],
  });
  syncer.onWarn = (m) => warnings.push(m);
  await (syncer as any).push([{ key: "ls:remote", value: "local", base_version: 1 }]);
  assert.ok(warnings.some((w) => /冲突/.test(w)));
  await syncer.clearAll();
  assert.equal(store.has("local"), false);
  const lastBody = calls[calls.length - 1].body;
  assert.ok(Array.isArray(lastBody.changes));
  assert.ok(lastBody.changes.every((c: any) => c.value === null));
  assert.ok(lastBody.changes.some((c: any) => c.key === "ls:other"));
});

test("storage conflict callback can choose to override cloud with local", async () => {
  installLocalStorage();
  const bodies: any[] = [];
  let first = true;
  (globalThis as any).fetch = async (_url: string, init: any) => {
    bodies.push(JSON.parse(init.body));
    if (first) {
      first = false;
      return {
        ok: true,
        status: 200,
        json: async () => ({
          applied: [],
          conflicts: [{ key: "ls:remote", value: "cloud", version: 2 }],
        }),
      };
    }
    return { ok: true, status: 200, json: async () => ({ applied: [{ key: "ls:remote", value: "local", version: 3 }], conflicts: [] }) };
  };
  const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [{ key: "ls:remote", value: "cloud", version: 2 }] });
  const seen: any[] = [];
  syncer.onConflict = (c) => {
    seen.push(c);
    return true;
  };
  await (syncer as any).push([{ key: "ls:remote", value: "local", base_version: 1 }]);
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(seen.length, 1);
  assert.equal(seen[0].local, "local");
  assert.equal(seen[0].server.value, "cloud");
  assert.equal(bodies.length, 2);
  assert.deepEqual(bodies[1].changes, [{ key: "ls:remote", value: "local", base_version: 2 }]);
  assert.equal(syncer.status().entries, 1);
});

test("storage sync broadcasts change notifications to other tabs", async () => {
  const prevBC = (globalThis as any).BroadcastChannel;
  const prevWindow = (globalThis as any).window;
  const posted: any[] = [];
  class FakeBC {
    onmessage: ((ev: any) => void) | null = null;
    constructor(public name: string) {}
    postMessage(data: any) {
      posted.push(data);
    }
  }
  (globalThis as any).BroadcastChannel = FakeBC;
  (globalThis as any).window = { setTimeout, clearTimeout };
  try {
    installLocalStorage();
    const syncer = new StorageSyncer({
      apiBase: "/_rmo/api",
      storage: [],
      game: { key: "g1" },
      user: { id: 7 },
    });
    (syncer as any).notifyPeers();
    await new Promise((r) => setTimeout(r, 300));
    assert.equal(posted.length, 1);
    assert.equal(posted[0].type, "changed");
    assert.notEqual(posted[0].tab, "");
  } finally {
    if (prevBC === undefined) delete (globalThis as any).BroadcastChannel;
    else (globalThis as any).BroadcastChannel = prevBC;
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("utf8ByteLength matches UTF-8 byte counts and storage sync skips oversized values", async () => {
  assert.equal(utf8ByteLength("abc"), 3);
  assert.equal(utf8ByteLength("中文"), 6);
  assert.equal(utf8ByteLength("😀"), 4);
  const { store } = installLocalStorage();
  const calls = installFetchSpy();
  const big = "中".repeat(90000); // 90k UTF-16 units but 270k UTF-8 bytes (> 256 KiB)
  assert.ok(big.length < 256 * 1024);
  store.set("big", big);
  store.set("small", "ok");
  const warnings: string[] = [];
  const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
  syncer.onWarn = (m) => warnings.push(m);
  await (syncer as any).pollLocalStorage();
  assert.equal(calls.length, 1);
  const body = JSON.parse(calls[0].init.body);
  assert.deepEqual(
    body.changes.map((c: any) => c.key),
    ["ls:small"]
  );
  assert.ok(warnings.some((w) => /256 KB/.test(w) && /big/.test(w)));
});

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

test("localStorage clear is restored from cloud instead of deleting cloud data", async () => {
  const { store } = installLocalStorage();
  const calls = installFetchSpy();
  const warnings: string[] = [];
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [
      { key: "ls:a", value: "1", version: 1 },
      { key: "ls:b", value: "2", version: 1 },
    ],
  });
  syncer.onWarn = (m) => warnings.push(m);
  (syncer as any).applyBootLocalStorage();
  store.clear();
  (syncer as any).sawClear = true;
  assert.equal(await (syncer as any).pollLocalStorage(), false);
  assert.equal(store.get("a"), "1");
  assert.equal(store.get("b"), "2");
  assert.equal(calls.length, 0);
  assert.equal(warnings.length, 1);
  assert.match(warnings[0], /恢复/);
});

test("storage sync reports usage and honors boot storage limits", async () => {
  const { store } = installLocalStorage();
  const calls = installFetchSpy();
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [{ key: "ls:a", value: "1234", version: 1 }],
    storageLimits: { maxEntries: 20, maxTotalBytes: 4096, maxValueBytes: 1024 },
  });
  let st = syncer.status();
  assert.equal(st.entries, 1);
  assert.equal(st.bytes, 4);
  assert.equal(st.maxEntries, 20);
  assert.equal(st.maxTotalBytes, 4096);
  assert.equal(st.maxValueBytes, 1024);

  const warnings: string[] = [];
  syncer.onWarn = (m) => warnings.push(m);
  store.set("a", "1234");
  store.set("big", "x".repeat(1100));
  assert.equal(await (syncer as any).pollLocalStorage(), false);
  assert.equal(calls.length, 0);
  assert.ok(warnings.some((w) => /1 KB/.test(w) && /big/.test(w)));

  (globalThis as any).fetch = async () => ({
    ok: true,
    status: 200,
    json: async () => ({ applied: [{ key: "ls:b", value: "123456", version: 1 }], conflicts: [] }),
  });
  await (syncer as any).push([{ key: "ls:b", value: "123456", base_version: 0 }]);
  st = syncer.status();
  assert.equal(st.entries, 2);
  assert.equal(st.bytes, 10);
});

test("storage sync reports server limit errors once", async () => {
  installLocalStorage();
  let calls = 0;
  (globalThis as any).fetch = async () => {
    calls++;
    return { ok: false, status: 413, json: async () => ({ error: "too large" }) };
  };
  const warnings: string[] = [];
  const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
  syncer.onWarn = (m) => warnings.push(m);
  await (syncer as any).push([{ key: "ls:x", value: "1", base_version: 0 }]);
  await (syncer as any).push([{ key: "ls:x", value: "1", base_version: 0 }]);
  assert.equal(calls, 2);
  assert.equal(warnings.length, 1);
  assert.match(warnings[0], /容量限制/);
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

test("storage sync push applies server updates and handles server errors", async () => {
  const { store } = installLocalStorage();
  const warnings: string[] = [];
  let response: any = {
    ok: true,
    status: 200,
    json: async () => ({
      applied: [
        { key: "ls:created", value: "cloud", version: 1 },
        { key: "ls:removed", version: 2, deleted: true },
      ],
      conflicts: [
        { key: "ls:conflict", value: "server-value", version: 4 },
        { key: "ls:conflict2", value: "server-two", version: 5 },
      ],
    }),
  };
  (globalThis as any).fetch = async () => response;
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [
      { key: "ls:removed", value: "gone", version: 1 },
      { key: "ls:conflict", value: "old", version: 3 },
    ],
  });
  syncer.onWarn = (m) => warnings.push(m);
  syncer.onConflict = (c) => c.key === "ls:conflict2";
  store.set("removed", "gone");
  store.set("conflict", "old");
  store.set("conflict2", "local-two");
  await (syncer as any).push([
    { key: "ls:conflict", value: "old", base_version: 3 },
    { key: "ls:conflict2", value: "local-two", base_version: 4 },
  ]);
  assert.equal(store.get("conflict"), "server-value");
  assert.equal(store.get("conflict2"), "local-two");
  const st = syncer.status();
  assert.equal(st.entries, 2);
  assert.ok(st.bytes > 0);
  assert.match(warnings.join("\n"), /冲突/);
  // The overriding conflict is retried automatically; reply with the applied result.
  response = {
    ok: true,
    status: 200,
    json: async () => ({ applied: [{ key: "ls:conflict2", value: "local-two", version: 5 }], conflicts: [] }),
  };
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(syncer.status().entries, 3);

  for (const [status, pattern] of [
    [401, /重新启动/],
    [500, /同步失败/],
    [413, /容量限制/],
  ] as const) {
    response = { ok: false, status, json: async () => ({}) };
    warnings.length = 0;
    const fresh = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    fresh.onWarn = (m) => warnings.push(m);
    await (fresh as any).push([{ key: "ls:x", value: "1", base_version: 0 }]);
    assert.equal(fresh.status().lastError, `HTTP ${status}`);
    assert.match(warnings.join("\n"), pattern);
  }
  response = null;
  (globalThis as any).fetch = async () => {
    throw new Error("offline");
  };
  await (syncer as any).push([{ key: "ls:retry", value: "1", base_version: 0 }]);
  assert.equal(syncer.status().lastError, "network");
});

test("storage sync applies state changes, deletions, sizes and warnings", () => {
  installLocalStorage();
  const warnings: string[] = [];
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [{ key: "ls:a", value: "12345", version: 1 }],
    storageLimits: { maxTotalBytes: 2 << 20 },
  });
  syncer.onWarn = (m) => warnings.push(m);
  assert.equal(syncer.status().entries, 1);
  assert.equal(syncer.status().bytes, 5);
  (syncer as any).applyServerState({ key: "ls:a", value: "12", version: 2 });
  assert.equal(syncer.status().bytes, 2);
  (syncer as any).applyServerState({ key: "ls:b", value: "abc", version: 1 });
  assert.equal(syncer.status().entries, 2);
  assert.equal(syncer.status().bytes, 5);
  (syncer as any).applyServerState({ key: "ls:b", version: 2, deleted: true });
  assert.equal(syncer.status().entries, 1);
  assert.equal(syncer.status().bytes, 2);
  (syncer as any).applyServerState({ key: "ls:missing", version: 1, deleted: true });
  assert.equal(syncer.status().entries, 1);

  const longKeys = ["a".repeat(60), "b".repeat(60), "c".repeat(60), "d", "e", "d"];
  (syncer as any).warnOversized("localStorage", longKeys);
  (syncer as any).warnOversized("localStorage", []);
  assert.equal(warnings.length, 1);
  assert.match(warnings[0], /5 条/);
  assert.match(warnings[0], /…/);
  // Repeating the same warning is deduplicated.
  (syncer as any).warnOversized("localStorage", longKeys);
  assert.equal(warnings.length, 1);
  assert.equal((syncer as any).limitKB(1), 1);
  assert.equal((syncer as any).limitKB(2500), 2);
  assert.equal((syncer as any).limitMB(2 << 20), "2 MB");
  assert.equal((syncer as any).limitMB(1536 * 1024), "1.5 MB");
  assert.equal((syncer as any).limitMB(3000), "3 KB");
});

test("pollLocalStorage deletes remote keys removed locally and ignores oversized entries", async () => {
  const { store } = installLocalStorage();
  const calls: any[] = [];
  (globalThis as any).fetch = async (url: string, init: any) => {
    const body = JSON.parse(init.body);
    calls.push({ url, body });
    return {
      ok: true,
      status: 200,
      json: async () => ({
        applied: body.changes.map((c: any) => ({
          key: c.key,
          value: c.value ?? "",
          version: (c.base_version || 0) + 1,
          deleted: c.value === null,
        })),
        conflicts: [],
      }),
    };
  };
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [
      { key: "ls:keep", value: "same", version: 1 },
      { key: "ls:gone", value: "bye", version: 1 },
    ],
  });
  (syncer as any).applyBootLocalStorage();
  store.set("keep", "same");
  store.delete("gone");
  assert.equal(await (syncer as any).pollLocalStorage(), true);
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].body.changes, [{ key: "ls:gone", value: null, base_version: 1 }]);
  assert.equal(await (syncer as any).pollLocalStorage(), false);
  assert.equal(calls.length, 1);
});

test("installLocalStorageHook dispatches storage events once", () => {
  const prevWindow = (globalThis as any).window;
  const prevLocal = (globalThis as any).localStorage;
  const prevStorage = (globalThis as any).Storage;
  const events: string[] = [];
  class FakeStorage {
    map = new Map<string, string>();
    get length() {
      return this.map.size;
    }
    key(i: number) {
      return Array.from(this.map.keys())[i] ?? null;
    }
    getItem(k: string) {
      return this.map.get(k) ?? null;
    }
    setItem(k: string, v: string) {
      this.map.set(k, String(v));
    }
    removeItem(k: string) {
      this.map.delete(k);
    }
    clear() {
      this.map.clear();
    }
  }
  const fakeLocal = new FakeStorage();
  (globalThis as any).Storage = FakeStorage;
  (globalThis as any).localStorage = fakeLocal;
  (globalThis as any).window = {
    dispatchEvent(ev: any) {
      events.push(ev.type);
      return true;
    },
    setTimeout,
    clearTimeout,
  };
  try {
    const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    (syncer as any).installLocalStorageHook();
    (syncer as any).installLocalStorageHook();
    fakeLocal.setItem("a", "1");
    fakeLocal.removeItem("a");
    fakeLocal.clear();
    assert.deepEqual(events, ["__rmo-storage-changed", "__rmo-storage-changed", "__rmo-localstorage-cleared", "__rmo-storage-changed"]);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevLocal === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLocal;
    if (prevStorage === undefined) delete (globalThis as any).Storage;
    else (globalThis as any).Storage = prevStorage;
  }
});
