import test from "node:test";
import assert from "node:assert/strict";
import { StorageSyncer, decodeValue, encodeValue, encodeValueAsync, storeTokenOfKey, utf8ByteLength } from "../src/storage_sync.ts";
import { installFakeIDB, microtask } from "./fake_idb.ts";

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

test("storage value codec preserves own __proto__ keys safely", async () => {
  const input = JSON.parse('{"__proto__":{"polluted":true},"normal":1}');
  const encoded = JSON.parse(JSON.stringify(encodeValue(input)));
  const decoded = decodeValue(encoded);
  assert.equal(Object.getPrototypeOf(decoded), Object.prototype);
  assert.equal((decoded as any).polluted, undefined);
  const own = Object.getOwnPropertyDescriptor(decoded, "__proto__");
  assert.ok(own && own.value && own.value.polluted === true);
  assert.equal(decoded.normal, 1);
  const encodedAsync = JSON.parse(JSON.stringify(await encodeValueAsync(input)));
  const decodedAsync = decodeValue(encodedAsync);
  assert.equal(Object.getPrototypeOf(decodedAsync), Object.prototype);
  assert.equal(Object.getOwnPropertyDescriptor(decodedAsync, "__proto__")?.value?.polluted, true);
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

test("IndexedDB hook reports the concrete changed keys for targeted sync", () => {
  const prevWindow = (globalThis as any).window;
  const prevStore = (globalThis as any).IDBObjectStore;
  const changed: any[] = [];
  const cleared: string[] = [];
  class FakeStore {
    name = "items";
    keyPath: string | null = "id";
    transaction = { db: { name: "app" } };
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
      if (ev.type === "__rmo-idb-cleared") cleared.push(ev.type);
      if (ev.type === "__rmo-idb-changed") changed.push(ev.detail);
      return true;
    },
  };
  (globalThis as any).IDBObjectStore = FakeStore;
  try {
    const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    (syncer as any).installIDBHook();
    const inline = new FakeStore();
    inline.put({ id: "a" }, undefined);
    inline.delete("gone");
    const outOfLine = new FakeStore();
    outOfLine.name = "kv";
    outOfLine.keyPath = null;
    outOfLine.put("value", "explicit");
    inline.clear();
    assert.deepEqual(
      changed.map((d) => ({ store: d.store, keys: d.keys, clear: d.clear })),
      [
        { store: "items", keys: ["a"], clear: false },
        { store: "items", keys: ["gone"], clear: false },
        { store: "kv", keys: ["explicit"], clear: false },
        { store: "items", keys: undefined, clear: true },
      ]
    );
    assert.equal(cleared.length, 1);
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
  const details: any[] = [];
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
      details.push(ev.detail && ev.detail.key);
      return true;
    },
    setTimeout,
    clearTimeout,
  };
  try {
    const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    (syncer as any).installLocalStorageHook();
    (syncer as any).installLocalStorageHook();
    assert.equal((syncer as any).lsHookInstalled, true);
    fakeLocal.setItem("a", "1");
    fakeLocal.removeItem("a");
    fakeLocal.clear();
    assert.deepEqual(events, ["__rmo-storage-changed", "__rmo-storage-changed", "__rmo-localstorage-cleared", "__rmo-storage-changed"]);
    assert.deepEqual(details, ["a", "a", null, undefined]);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevLocal === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLocal;
    if (prevStorage === undefined) delete (globalThis as any).Storage;
    else (globalThis as any).Storage = prevStorage;
  }
});

test("dirty local changes survive boot restore and push with recorded base version", async () => {
  const { store } = installLocalStorage();
  const bodies: any[] = [];
  let applied: any[] = [];
  (globalThis as any).fetch = async (_url: string, init: any) => {
    bodies.push(JSON.parse(init.body));
    return { ok: true, status: 200, json: async () => ({ applied, conflicts: [] }) };
  };
  store.set("__rmo_storage_dirty_v1__", JSON.stringify({ "ls:settings": 1, "ls:gone": 1 }));
  store.set("settings", "local-edit");
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [
      { key: "ls:settings", value: "cloud", version: 2 },
      { key: "ls:gone", value: "cloud-gone", version: 1 },
    ],
  });
  (syncer as any).applyBootLocalStorage();
  assert.equal(store.get("settings"), "local-edit");
  assert.equal(store.has("gone"), false);
  assert.deepEqual(JSON.parse(store.get("__rmo_storage_versions_v1__")!), {
    "ls:settings": 2,
    "ls:gone": 1,
  });

  applied = [
    { key: "ls:settings", value: "local-edit", version: 3 },
    { key: "ls:gone", value: "", version: 2, deleted: true },
  ];
  assert.equal(await (syncer as any).pollLocalStorage(), true);
  const changes = bodies[0].changes;
  assert.ok(changes.some((c: any) => c.key === "ls:settings" && c.value === "local-edit" && c.base_version === 1));
  assert.ok(changes.some((c: any) => c.key === "ls:gone" && c.value === null && c.base_version === 1));
  assert.equal(store.has("__rmo_storage_dirty_v1__"), false);
});

test("dirty IndexedDB changes are preserved on boot and pushed with recorded base version", async () => {
  const idb = installFakeIDB();
  const { store } = installLocalStorage();
  const prevFetch = (globalThis as any).fetch;
  try {
    const db = idb.createDB("app", 1);
    const st = db.createObjectStore("kv", {});
    st.put("local", "k");
    const dataKey = "idb:app/kv/%22k%22";
    store.set("__rmo_storage_dirty_v1__", JSON.stringify({ [dataKey]: 1 }));
    const bodies: any[] = [];
    (globalThis as any).fetch = async (_url: string, init: any) => {
      const body = JSON.parse(init.body);
      bodies.push(body);
      return {
        ok: true,
        status: 200,
        json: async () => ({
          applied: body.changes.map((c: any) => ({
            key: c.key,
            value: c.value ?? "",
            version: c.base_version + 1,
            deleted: c.value === null,
          })),
          conflicts: [],
        }),
      };
    };
    const syncer = new StorageSyncer({
      apiBase: "/_rmo/api",
      storage: [
        { key: "idbmeta:app/kv", value: JSON.stringify({ keyPath: null, autoIncrement: false }), version: 1 },
        { key: dataKey, value: JSON.stringify(encodeValue("cloud")), version: 2 },
      ],
    });
    await (syncer as any).restoreIDB();
    assert.equal(st.records.get("k"), "local");
    (syncer as any).idbReady = true;
    assert.equal(await (syncer as any).pollIDB(), true);
    const change = bodies[0].changes.find((c: any) => c.key === dataKey);
    assert.ok(change);
    assert.equal(change.value, JSON.stringify(encodeValue("local")));
    assert.equal(change.base_version, 1);
    assert.equal(store.has("__rmo_storage_dirty_v1__"), false);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    idb.uninstall();
  }
});

test("flush pushes pending localStorage changes when the page hides", async () => {
  const idb = installFakeIDB();
  const { store } = installLocalStorage();
  const env = installFakeEnv();
  const prevWindow = (globalThis as any).window;
  const prevDoc = (globalThis as any).document;
  const prevFetch = (globalThis as any).fetch;
  try {
    (globalThis as any).window = env.win;
    (globalThis as any).document = env.doc;
    const calls: any[] = [];
    (globalThis as any).fetch = async (_url: string, init: any) => {
      const body = JSON.parse(init.body);
      calls.push({ body, keepalive: !!init.keepalive });
      return {
        ok: true,
        status: 200,
        json: async () => ({
          applied: body.changes.map((c: any) => ({
            key: c.key,
            value: c.value ?? "",
            version: c.base_version + 1,
            deleted: c.value === null,
          })),
          conflicts: [],
        }),
      };
    };
    const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    syncer.start();
    store.set("x", "1");
    env.doc.visibilityState = "hidden";
    env.doc.hidden = true;
    env.fireDoc("visibilitychange");
    await new Promise((resolve) => setTimeout(resolve, 30));
    const hiddenCall = calls.find((c) => c.body.changes.some((ch: any) => ch.key === "ls:x" && ch.value === "1"));
    assert.ok(hiddenCall);
    assert.equal(hiddenCall.keepalive, true);

    env.doc.visibilityState = "visible";
    env.doc.hidden = false;
    store.set("y", "2");
    env.doc.visibilityState = "hidden";
    env.doc.hidden = true;
    env.fire("pagehide");
    await new Promise((resolve) => setTimeout(resolve, 30));
    assert.ok(calls.some((c) => c.body.changes.some((ch: any) => ch.key === "ls:y" && ch.value === "2")));
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDoc === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDoc;
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    idb.uninstall();
  }
});

// ---------- extended coverage ----------

function installFakeEnv() {
  const listeners = new Map<string, Function[]>();
  const docListeners = new Map<string, Function[]>();
  const timers = new Map<number, { fn: Function; ms: number }>();
  let nextId = 1;
  const win: any = {
    addEventListener(type: string, fn: Function) {
      listeners.set(type, [...(listeners.get(type) || []), fn]);
    },
    removeEventListener(type: string, fn: Function) {
      listeners.set(
        type,
        (listeners.get(type) || []).filter((f) => f !== fn)
      );
    },
    dispatchEvent(ev: any) {
      for (const fn of listeners.get(ev.type) || []) fn(ev);
      return true;
    },
    setTimeout(fn: Function, ms: number) {
      const id = nextId++;
      timers.set(id, { fn, ms });
      return id;
    },
    clearTimeout(id: number) {
      timers.delete(id);
    },
  };
  const doc: any = {
    visibilityState: "visible",
    hidden: false,
    addEventListener(type: string, fn: Function) {
      docListeners.set(type, [...(docListeners.get(type) || []), fn]);
    },
    removeEventListener(type: string, fn: Function) {
      docListeners.set(
        type,
        (docListeners.get(type) || []).filter((f) => f !== fn)
      );
    },
  };
  return {
    win,
    doc,
    listeners,
    docListeners,
    timers,
    fire(type: string, ev: any = { type }) {
      for (const fn of listeners.get(type) || []) fn(ev);
    },
    fireDoc(type: string, ev: any = { type }) {
      for (const fn of docListeners.get(type) || []) fn(ev);
    },
  };
}

test("async storage codec preserves named blobs and complex containers", async () => {
  const blob = new Blob([new Uint8Array([9, 8])], { type: "application/octet-stream" });
  (blob as any).name = "save.dat";
  const encoded = JSON.parse(
    JSON.stringify(
      await encodeValueAsync({
        blob,
        map: new Map<any, any>([[1, new Set<any>(["a", { b: [9n] }])]]),
        arr: [new Date(7), /x/g, new Uint8Array([1, 2])],
      })
    )
  );
  assert.equal(encoded.v.blob.$rmo, "blob");
  assert.equal(encoded.v.blob.f, "save.dat");
  assert.equal(encoded.v.blob.t, "application/octet-stream");
  assert.equal(encoded.v.map.$rmo, "map");
  const decoded = decodeValue(encoded);
  assert.ok(decoded.map instanceof Map);
  assert.ok(decoded.map.get(1) instanceof Set);
  assert.equal(decoded.arr[0].getTime(), 7);
  assert.equal(decoded.arr[1].flags, "g");
  assert.deepEqual(Array.from(decoded.arr[2]), [1, 2]);

  assert.equal(storeTokenOfKey("idbmeta:"), null);
  assert.equal(storeTokenOfKey("idbmeta:a/b/c"), "a/b/c");
  assert.equal(storeTokenOfKey("idb:noslash"), null);
  assert.equal(storeTokenOfKey("idb:dbonly"), null);
  assert.equal(storeTokenOfKey("idb:a/b"), "a/b");
});

test("pollIDB scans stores, pushes changes incrementally and suppresses incomplete deletions", async () => {
  const idb = installFakeIDB();
  installLocalStorage();
  const calls: any[] = [];
  const prevFetch = (globalThis as any).fetch;
  try {
    const db = idb.createDB("localforage", 1);
    const st = db.createObjectStore("keyvalue", {});
    st.put({ n: 1, d: new Date(10), map: new Map([["a", 1]]) }, "k1");
    st.put("hello", "k2");
    const skipDb = idb.createDB("rmo-journal", 1);
    skipDb.createObjectStore("entries", { keyPath: "name" });
    const skip2 = idb.createDB("__rmo_internal", 1);
    skip2.createObjectStore("x", {});
    (globalThis as any).fetch = async (_url: string, init: any) => {
      const body = JSON.parse(init.body);
      calls.push({ body });
      return {
        ok: true,
        status: 200,
        json: async () => ({
          applied: body.changes.map((c: any) => ({
            key: c.key,
            value: c.value ?? "",
            version: c.base_version + 1,
            deleted: c.value === null,
          })),
          conflicts: [],
        }),
      };
    };
    const warnings: string[] = [];
    const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    syncer.onWarn = (m) => warnings.push(m);
    await (syncer as any).restoreIDB();
    (syncer as any).idbReady = true;

    assert.equal(await (syncer as any).pollIDB(), true);
    assert.equal(calls.length, 1);
    const keys1 = calls[0].body.changes.map((c: any) => c.key);
    assert.ok(keys1.includes("idbmeta:localforage/keyvalue"));
    assert.ok(keys1.includes("idb:localforage/keyvalue/%22k1%22"));
    assert.ok(keys1.includes("idb:localforage/keyvalue/%22k2%22"));
    assert.equal(
      keys1.some((k: string) => k.includes("rmo-journal")),
      false
    );
    assert.equal(syncer.status().entries, 3);
    assert.ok(syncer.status().lastSyncedAt > 0);
    assert.equal(await (syncer as any).pollIDB(), false);

    st.put("v2", "k3");
    (syncer as any).onIDBChanged({ detail: { db: "localforage", store: "keyvalue" } });
    assert.equal((syncer as any).dirtyIDBStores.has("localforage/keyvalue"), true);
    assert.equal(await (syncer as any).pollIDB(), true);
    assert.deepEqual(
      calls[1].body.changes.map((c: any) => c.key),
      ["idb:localforage/keyvalue/%22k3%22"]
    );

    st.delete("k2");
    (syncer as any).idbFullScanNeeded = true;
    assert.equal(await (syncer as any).pollIDB(), true);
    const delChange = calls[2].body.changes.find((c: any) => c.key === "idb:localforage/keyvalue/%22k2%22");
    assert.equal(delChange.value, null);
    assert.equal(delChange.base_version, 1);
    assert.equal(syncer.status().entries, 3);

    st.put("x".repeat(200), "k4");
    (syncer as any).maxValueBytes = 50;
    (syncer as any).idbFullScanNeeded = true;
    const callsBefore = calls.length;
    await (syncer as any).pollIDB();
    assert.equal(calls.length, callsBefore);
    assert.ok(warnings.some((w) => /IndexedDB/.test(w) && /k4/.test(w)));
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    idb.uninstall();
  }
});

test("pollIDB syncs dirty keys individually without reading whole stores", async () => {
  const idb = installFakeIDB();
  installLocalStorage();
  const calls: any[] = [];
  const prevFetch = (globalThis as any).fetch;
  try {
    const db = idb.createDB("localforage", 1);
    const st = db.createObjectStore("keyvalue", {});
    st.put("one", "k1");
    st.put("two", "k2");
    st.put("three", "k3");
    (globalThis as any).fetch = async (_url: string, init: any) => {
      const body = JSON.parse(init.body);
      calls.push({ body });
      return {
        ok: true,
        status: 200,
        json: async () => ({
          applied: body.changes.map((c: any) => ({
            key: c.key,
            value: c.value ?? "",
            version: c.base_version + 1,
            deleted: c.value === null,
          })),
          conflicts: [],
        }),
      };
    };
    const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    await (syncer as any).restoreIDB();
    (syncer as any).idbReady = true;
    assert.equal(await (syncer as any).pollIDB(), true);
    assert.equal(calls.length, 1);

    st.getCalls = 0;
    st.getAllCalls = 0;
    st.getAllKeysCalls = 0;
    st.put("two-updated", "k2");
    syncer.onIDBChanged({ detail: { db: "localforage", store: "keyvalue", keys: ["k2"] } } as any);
    assert.equal((syncer as any).dirtyIDBKeys.get("localforage/keyvalue").has('"k2"'), true);
    assert.equal((syncer as any).dirtyIDBStores.size, 0);
    assert.equal(await (syncer as any).pollIDB(), true);
    assert.deepEqual(
      calls[1].body.changes.map((c: any) => c.key),
      ["idb:localforage/keyvalue/%22k2%22"]
    );
    assert.equal(JSON.parse(calls[1].body.changes[0].value), "two-updated");
    assert.equal(st.getCalls, 1);
    assert.equal(st.getAllCalls, 0);
    assert.equal(st.getAllKeysCalls, 0);

    // Deleting a tracked key reports only that deletion.
    st.delete("k1");
    st.getCalls = 0;
    syncer.onIDBChanged({ detail: { db: "localforage", store: "keyvalue", keys: ["k1"] } } as any);
    assert.equal(await (syncer as any).pollIDB(), true);
    const deletion = calls[2].body.changes.find((c: any) => c.key === "idb:localforage/keyvalue/%22k1%22");
    assert.equal(deletion.value, null);
    assert.equal(st.getCalls, 1);
    assert.equal(st.getAllCalls, 0);

    // A new store still syncs its metadata alongside the targeted key.
    const db2 = idb.createDB("newdb", 1);
    const st2 = db2.createObjectStore("s", {});
    st2.put("v", "k");
    syncer.onIDBChanged({ detail: { db: "newdb", store: "s", keys: ["k"] } } as any);
    assert.equal(await (syncer as any).pollIDB(), true);
    assert.deepEqual(calls[3].body.changes.map((c: any) => c.key).sort(), ["idb:newdb/s/%22k%22", "idbmeta:newdb/s"]);
    assert.equal(st2.getCalls, 1);
    assert.equal(st2.getAllCalls, 0);
    assert.equal(st2.getAllKeysCalls, 0);

    // Scheduled polls skip full-store serialization while the hook is active
    // and fall back only after the idle safety interval.
    const callsBefore = calls.length;
    (syncer as any).idbHookInstalled = true;
    (syncer as any).lastIDBFullScanAt = Date.now();
    st.getAllCalls = 0;
    st.getAllKeysCalls = 0;
    assert.equal(await (syncer as any).pollIDB(true), false);
    assert.equal(st.getAllCalls, 0);
    assert.equal(st.getAllKeysCalls, 0);
    assert.equal(calls.length, callsBefore);
    (syncer as any).lastIDBFullScanAt = Date.now() - 120000;
    assert.equal(await (syncer as any).pollIDB(true), false);
    assert.equal(st.getAllCalls, 1);
    assert.equal(st.getAllKeysCalls, 1);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    idb.uninstall();
  }
});

test("restoreIDB recreates stores, applies metadata and honors deletions", async () => {
  const idb = installFakeIDB();
  const { store } = installLocalStorage();
  const prevFetch = (globalThis as any).fetch;
  try {
    const existing = idb.createDB("app", 1);
    const existingStore = existing.createObjectStore("items", { keyPath: "id" });
    existingStore.put({ id: "old" });
    store.set("__rmo_storage_versions_v1__", JSON.stringify({ "idb:app/items/%22old%22": 1 }));
    const goodValue = JSON.stringify(encodeValue({ id: "k1", when: new Date(5) }));
    const badKey = "idb:app/items/%22bad%22";
    const missingKey = "idb:app/missing/%22x%22";
    const syncer = new StorageSyncer({
      apiBase: "/_rmo/api",
      storage: [
        { key: "idbmeta:app/items", value: JSON.stringify({ keyPath: "id", autoIncrement: false }), version: 1 },
        { key: "idb:app/items/%22k1%22", value: goodValue, version: 1 },
        { key: badKey, value: "not-json", version: 1 },
        { key: missingKey, value: JSON.stringify(encodeValue({ a: 1 })), version: 1 },
      ],
    });
    await (syncer as any).restoreIDB();
    const app = idb.database("app");
    assert.equal(app.version, 2);
    const items = app.stores.get("items")!;
    assert.equal(items.records.has("old"), false);
    assert.equal(items.records.get("k1").when instanceof Date, true);
    assert.equal(items.records.get("k1").when.getTime(), 5);
    assert.equal(items.records.has("bad"), false);
    const missing = app.stores.get("missing")!;
    assert.equal(missing.keyPath, null);
    assert.deepEqual(missing.records.get("x"), { a: 1 });
    assert.equal((syncer as any).unrestoredIDB.has(badKey), true);
    assert.equal((syncer as any).unrestoredIDB.has(missingKey), false);

    const calls: any[] = [];
    (globalThis as any).fetch = async (url: string, init?: any) => {
      const body = JSON.parse(init.body);
      calls.push({ url, body });
      return {
        ok: true,
        status: 200,
        json: async () => ({
          applied: body.changes.map((c: any) => ({
            key: c.key,
            value: c.value ?? "",
            version: c.base_version + 1,
            deleted: c.value === null,
          })),
          conflicts: [],
        }),
      };
    };
    (syncer as any).idbReady = true;
    assert.equal(await (syncer as any).pollIDB(), true);
    assert.equal(calls.length, 1);
    assert.equal(
      calls[0].body.changes.some((c: any) => c.key === badKey && c.value === null),
      false
    );
    assert.equal(await (syncer as any).pollIDB(), false);
    assert.equal(calls.length, 1);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    idb.uninstall();
  }
});

test("storage push handles conflict fallbacks, async overrides and malformed responses", async () => {
  const { store } = installLocalStorage();
  const idb = installFakeIDB();
  const prevFetch = (globalThis as any).fetch;
  try {
    const db = idb.createDB("app", 1);
    const st = db.createObjectStore("kv", {});
    st.put("remote", "r1");
    const calls: any[] = [];
    let mode = "conflicts";
    (globalThis as any).fetch = async (_url: string, init: any) => {
      const body = JSON.parse(init.body);
      calls.push({ body });
      if (mode === "conflicts") {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            applied: [{ key: "ls:gone", version: 2, deleted: true }],
            conflicts: [
              { key: "ls:a", value: "server", version: 2, deleted: false },
              { key: "ls:unrelated", value: "cloud", version: 4, deleted: false },
              { key: "idb:app/kv/%22r1%22", version: 2, deleted: true },
            ],
          }),
        };
      }
      if (mode === "async") {
        if (body.changes.some((c: any) => c.key === "ls:b" && c.base_version === 2)) {
          return {
            ok: true,
            status: 200,
            json: async () => ({ applied: [{ key: "ls:b", value: "localb", version: 3 }], conflicts: [] }),
          };
        }
        return {
          ok: true,
          status: 200,
          json: async () => ({
            applied: [],
            conflicts: [
              { key: "ls:del", value: "serverdel", version: 3, deleted: false },
              { key: "ls:removed", version: 4, deleted: true },
              { key: "ls:b", value: "srv", version: 2, deleted: false },
            ],
          }),
        };
      }
      if (mode === "badjson") {
        return {
          ok: true,
          status: 200,
          json: async () => {
            throw new Error("bad");
          },
        };
      }
      return { ok: false, status: 429, json: async () => ({}) };
    };
    const warnings: string[] = [];
    const seen: any[] = [];
    const syncer = new StorageSyncer({
      apiBase: "/_rmo/api",
      storage: [
        { key: "ls:gone", value: "bye", version: 1 },
        { key: "ls:a", value: "old", version: 1 },
        { key: "idb:app/kv/%22r1%22", value: JSON.stringify(encodeValue("remote")), version: 1 },
      ],
    });
    syncer.onWarn = (m) => warnings.push(m);
    syncer.onConflict = (c) => {
      seen.push(c);
      throw new Error("no");
    };
    store.set("gone", "bye");
    store.set("a", "local");
    store.set("unrelated", "mine");
    await (syncer as any).push([{ key: "ls:a", value: "local", base_version: 1 }]);
    assert.equal(store.get("a"), "server");
    assert.equal(store.get("unrelated"), "cloud");
    assert.equal(seen.length, 1);
    assert.equal(st.records.has("r1"), false);
    assert.match(warnings.join("\n"), /3 个键与云端冲突/);
    assert.equal(syncer.status().entries, 2);

    mode = "async";
    const asyncSyncer = new StorageSyncer({
      apiBase: "/_rmo/api",
      storage: [{ key: "ls:b", value: "old", version: 1 }],
    });
    asyncSyncer.onConflict = async (c) => c.key === "ls:b";
    store.set("removed", "here");
    store.set("b", "localb");
    await (asyncSyncer as any).push([
      { key: "ls:del", value: null, base_version: 2 },
      { key: "ls:b", value: "localb", base_version: 1 },
    ]);
    await new Promise((r) => setTimeout(r, 25));
    assert.equal(store.get("del"), "serverdel");
    assert.equal(store.has("removed"), false);
    assert.equal(store.get("b"), "localb");
    const retryBody = calls.find((c) => c.body.changes.some((x: any) => x.key === "ls:b" && x.base_version === 2));
    assert.ok(retryBody);
    assert.equal(asyncSyncer.status().entries, 2);

    mode = "badjson";
    const badSyncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    await (badSyncer as any).push([{ key: "ls:x", value: "1", base_version: 0 }]);
    assert.equal(badSyncer.status().lastError, "network");

    mode = "429";
    const rateWarnings: string[] = [];
    const rateSyncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    rateSyncer.onWarn = (m) => rateWarnings.push(m);
    await (rateSyncer as any).push([{ key: "ls:x", value: "1", base_version: 0 }]);
    assert.match(rateWarnings[0], /HTTP 429/);

    const beforeCalls = calls.length;
    await badSyncer.push([]);
    (badSyncer as any).pushing = true;
    await badSyncer.push([{ key: "ls:x", value: "1", base_version: 0 }]);
    (badSyncer as any).pushing = false;
    assert.equal(calls.length, beforeCalls);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    idb.uninstall();
  }
});

test("storage boot restore removes stale keys and sync start registers event handlers", async () => {
  const idb = installFakeIDB();
  const { store } = installLocalStorage();
  const prevWindow = (globalThis as any).window;
  const prevDoc = (globalThis as any).document;
  const prevStorage = (globalThis as any).Storage;
  const prevBC = (globalThis as any).BroadcastChannel;
  const env = installFakeEnv();
  try {
    (globalThis as any).window = env.win;
    (globalThis as any).document = env.doc;
    delete (globalThis as any).Storage;
    (globalThis as any).BroadcastChannel = undefined;
    store.set("stale", "old");
    store.set("__rmo_storage_versions_v1__", JSON.stringify({ "ls:stale": 1 }));
    store.set("keep", "old");
    const syncer = new StorageSyncer({
      apiBase: "/_rmo/api",
      storage: [
        { key: "ls:keep", value: "new", version: 2 },
        { key: "ls:oversized", value: "x".repeat(20), version: 1 },
      ],
      storageLimits: { maxValueBytes: 10 },
    });
    assert.equal(syncer.status().maxValueBytes, 10);
    syncer.start();
    assert.equal(store.has("stale"), false);
    assert.equal(store.get("keep"), "new");
    assert.equal(store.has("oversized"), false);
    assert.equal((syncer as any).unrestoredLS.has("ls:oversized"), true);
    const meta = JSON.parse(store.get("__rmo_storage_versions_v1__")!);
    assert.equal(meta["ls:keep"], 2);
    assert.equal(meta["ls:oversized"], 1);
    assert.equal(meta["ls:stale"], undefined);
    for (const name of [
      "storage",
      "online",
      "__rmo-storage-changed",
      "__rmo-idb-changed",
      "__rmo-localstorage-cleared",
      "__rmo-idb-cleared",
    ]) {
      assert.ok((env.listeners.get(name) || []).length >= 1, name);
    }
    assert.ok((env.docListeners.get("visibilitychange") || []).length >= 1);
    await microtask();
    await microtask();
    assert.ok([...env.timers.values()].some((t) => t.ms === 400));
    assert.ok([...env.timers.values()].some((t) => t.ms === 800));

    env.fire("__rmo-localstorage-cleared");
    assert.equal((syncer as any).sawClear, true);
    env.fire("__rmo-idb-cleared");
    assert.equal((syncer as any).sawIDBClear, true);
    assert.equal((syncer as any).idbFullScanNeeded, true);

    env.timers.clear();
    env.fire("storage");
    assert.ok([...env.timers.values()].some((t) => t.ms === 120));

    env.timers.clear();
    (syncer as any).lsTimer = null;
    env.doc.visibilityState = "hidden";
    env.doc.hidden = true;
    env.fire("storage");
    assert.equal((syncer as any).lsTimer, null);
    env.fireDoc("visibilitychange");
    assert.equal((syncer as any).lsTimer, null);

    env.doc.visibilityState = "visible";
    env.doc.hidden = false;
    (syncer as any).lsDelay = 9000;
    (syncer as any).idbDelay = 9000;
    env.timers.clear();
    env.fireDoc("visibilitychange");
    assert.equal((syncer as any).lsDelay, 2000);
    assert.equal((syncer as any).idbDelay, 8000);
    assert.ok([...env.timers.values()].some((t) => t.ms === 100));
    assert.ok([...env.timers.values()].some((t) => t.ms === 150));

    env.timers.clear();
    env.fire("online");
    assert.ok([...env.timers.values()].some((t) => t.ms === 100));

    env.timers.clear();
    env.fire("__rmo-idb-changed", { detail: { db: "d", store: "s" } });
    assert.equal((syncer as any).dirtyIDBStores.has("d/s"), true);
    assert.ok([...env.timers.values()].some((t) => t.ms === 250));

    env.doc.visibilityState = "hidden";
    env.timers.clear();
    env.fire("__rmo-idb-changed");
    assert.equal(env.timers.size, 0);
    env.doc.visibilityState = "visible";
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDoc === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDoc;
    if (prevStorage === undefined) delete (globalThis as any).Storage;
    else (globalThis as any).Storage = prevStorage;
    if (prevBC === undefined) delete (globalThis as any).BroadcastChannel;
    else (globalThis as any).BroadcastChannel = prevBC;
    idb.uninstall();
  }
});

test("restoreIDB preserves local IDB writes made during startup restore", async () => {
  const idb = installFakeIDB();
  const { store } = installLocalStorage();
  try {
    const db = idb.createDB("app", 1);
    const items = db.createObjectStore("items", { keyPath: "id" });
    items.records.set("k1", { id: "k1", v: "local" });
    items.records.set("new", { id: "new", v: "localnew" });
    store.set("__rmo_storage_versions_v1__", JSON.stringify({ "idb:app/items/%22new%22": 1 }));
    const syncer = new StorageSyncer({
      apiBase: "/_rmo/api",
      storage: [
        { key: "idbmeta:app/items", value: JSON.stringify({ keyPath: "id", autoIncrement: false }), version: 1 },
        { key: "idb:app/items/%22k1%22", value: JSON.stringify(encodeValue({ id: "k1", v: "cloud" })), version: 1 },
      ],
    });
    const pending = (syncer as any).restoreIDB();
    // A fast plugin writes while restore is awaiting IDB/open.
    (syncer as any).onIDBChanged({ detail: { db: "app", store: "items", keys: ["k1"] } });
    (syncer as any).onIDBChanged({ detail: { db: "app", store: "items", keys: ["new"] } });
    await pending;
    assert.equal(items.records.get("k1").v, "local");
    assert.equal(items.records.get("new").v, "localnew");
    assert.equal((syncer as any).restoringIDB, false);
  } finally {
    idb.uninstall();
  }
});

test("storage pollIDB recovers cleared IndexedDB and clearAll batches deletions", async () => {
  const idb = installFakeIDB();
  const { store } = installLocalStorage();
  const prevFetch = (globalThis as any).fetch;
  try {
    const db = idb.createDB("localforage", 1);
    const st = db.createObjectStore("kv", {});
    const cloudVal = JSON.stringify(encodeValue("cloud"));
    const dataKey = "idb:localforage/kv/%22k1%22";
    const metaKey = "idbmeta:localforage/kv";
    const syncer = new StorageSyncer({
      apiBase: "/_rmo/api",
      storage: [
        { key: metaKey, value: JSON.stringify({ keyPath: null, autoIncrement: false }), version: 1 },
        { key: dataKey, value: cloudVal, version: 1 },
      ],
    });
    const warnings: string[] = [];
    syncer.onWarn = (m) => warnings.push(m);
    await (syncer as any).restoreIDB();
    assert.equal(st.records.get("k1"), "cloud");
    (syncer as any).idbReady = true;
    st.clear();
    (syncer as any).sawIDBClear = true;
    const calls: any[] = [];
    (globalThis as any).fetch = async (url: string, init?: any) => {
      calls.push({ url, init });
      return { ok: true, status: 200, json: async () => ({ applied: [], conflicts: [] }) };
    };
    assert.equal(await (syncer as any).pollIDB(), false);
    assert.equal(calls.length, 0);
    assert.equal(st.records.get("k1"), "cloud");
    assert.match(warnings.join("\n"), /恢复/);

    store.set("a", "x");
    store.set("b", "y");
    store.set("__rmo_internal", "keep");
    const bigStorage: any[] = [];
    for (let i = 0; i < 105; i++) bigStorage.push({ key: "ls:k" + i, value: "v" + i, version: 1 });
    bigStorage.push(
      { key: metaKey, value: JSON.stringify({ keyPath: null, autoIncrement: false }), version: 1 },
      { key: dataKey, value: cloudVal, version: 1 }
    );
    const fetchCalls: any[] = [];
    (globalThis as any).fetch = async (_url: string, init: any) => {
      const body = JSON.parse(init.body);
      fetchCalls.push(body);
      return { ok: true, status: 200, json: async () => ({ applied: [], conflicts: [] }) };
    };
    const clearSyncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: bigStorage });
    await clearSyncer.clearAll();
    assert.equal(store.has("a"), false);
    assert.equal(store.has("b"), false);
    assert.equal(store.has("__rmo_internal"), true);
    assert.equal(st.records.has("k1"), false);
    assert.deepEqual(
      fetchCalls.map((b) => b.changes.length),
      [100, 7]
    );
    assert.equal(
      fetchCalls.flatMap((b) => b.changes).every((c: any) => c.value === null),
      true
    );
    assert.equal((clearSyncer as any).idbFullScanNeeded, true);
    assert.equal((clearSyncer as any).dirtyIDBStores.size, 0);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    idb.uninstall();
  }
});

test("targeted localStorage scan pushes only the changed key", async () => {
  const { store } = installLocalStorage();
  const calls = installFetchSpy();
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [
      { key: "ls:a", value: "1", version: 1 },
      { key: "ls:b", value: "2", version: 1 },
    ],
  });
  (syncer as any).applyBootLocalStorage();
  const mock = (globalThis as any).localStorage;
  const realGet = mock.getItem.bind(mock);
  let reads: string[] = [];
  mock.getItem = (k: string) => {
    reads.push(k);
    return realGet(k);
  };
  store.set("b", "changed");
  assert.equal(await (syncer as any).pollLocalStorageKeys(["b"]), true);
  assert.deepEqual(reads, ["b"]);
  assert.equal(calls.length, 1);
  assert.deepEqual(JSON.parse(calls[0].init.body).changes, [{ key: "ls:b", value: "changed", base_version: 1 }]);

  // Unchanged values clear dirty state without pushing.
  reads = [];
  calls.length = 0;
  store.set("a", "1");
  assert.equal(await (syncer as any).pollLocalStorageKeys(["a"]), false);
  assert.deepEqual(reads, ["a"]);
  assert.equal(calls.length, 0);

  // Deleting a key sends a tombstone using the known base version.
  reads = [];
  calls.length = 0;
  store.delete("a");
  assert.equal(await (syncer as any).pollLocalStorageKeys(["a"]), true);
  assert.deepEqual(JSON.parse(calls[0].init.body).changes, [{ key: "ls:a", value: null, base_version: 1 }]);
});

test("storage sync with Storage hook uses idle safety scans instead of 2s polls", async () => {
  installLocalStorage();
  const env = installFakeEnv();
  const prevWindow = (globalThis as any).window;
  const prevDoc = (globalThis as any).document;
  try {
    (globalThis as any).window = env.win;
    (globalThis as any).document = env.doc;
    const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    (syncer as any).started = true;
    (syncer as any).lsHookInstalled = true;
    (syncer as any).lsDelay = 2000;
    let polls = 0;
    (syncer as any).pollLocalStorage = async () => {
      polls++;
      return false;
    };
    const keyScans: string[][] = [];
    (syncer as any).pollLocalStorageKeys = async (keys: string[]) => {
      keyScans.push(keys);
      return false;
    };
    env.timers.clear();
    (syncer as any).scheduleLocalStorage(5);
    const timer = [...env.timers.values()].find((t) => t.ms === 5)!;
    timer.fn();
    await microtask();
    await microtask();
    assert.equal(polls, 1);
    assert.ok(
      [...env.timers.values()].some((t) => t.ms === 60000),
      "idle scans every 60s with the hook installed"
    );

    // Hook events with a key detail scan only that key.
    env.timers.clear();
    (syncer as any).lsTimer = null;
    (syncer as any).onLocalChanged({ detail: { key: "zeta" } } as any);
    const keyTimer = [...env.timers.values()].find((t) => t.ms === 120);
    assert.ok(keyTimer, "keyed hook event schedules prompt scan");
    env.timers.clear();
    keyTimer.fn();
    await microtask();
    await microtask();
    assert.deepEqual(keyScans, [["zeta"]]);
    assert.equal(polls, 1);
    assert.ok([...env.timers.values()].some((t) => t.ms === 60000));

    // Internal RMO writes are ignored without notifying peers or rescanning.
    env.timers.clear();
    (syncer as any).lsTimer = null;
    (syncer as any).onLocalChanged({ detail: { key: "__rmo_storage_versions_v1__" } } as any);
    assert.equal((syncer as any).lsTimer, null);

    // A storage event still schedules an immediate full scan.
    env.timers.clear();
    (syncer as any).lsTimer = null;
    (syncer as any).onLocalStorageEvent({ key: null } as any);
    const eventTimer = [...env.timers.values()].find((t) => t.ms === 120);
    assert.ok(eventTimer, "storage event scans promptly");
    eventTimer.fn();
    await microtask();
    await microtask();
    assert.equal(polls, 2);
    assert.ok([...env.timers.values()].some((t) => t.ms === 60000));
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDoc === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDoc;
  }
});

test("storage sync scheduling backs off and reacts to broadcasts", async () => {
  const idb = installFakeIDB();
  installLocalStorage();
  const prevWindow = (globalThis as any).window;
  const prevDoc = (globalThis as any).document;
  const prevBC = (globalThis as any).BroadcastChannel;
  const env = installFakeEnv();
  class FakeBC {
    static last: FakeBC | null = null;
    onmessage: ((ev: any) => void) | null = null;
    constructor(public name: string) {
      FakeBC.last = this;
    }
    postMessage() {}
  }
  try {
    (globalThis as any).window = env.win;
    (globalThis as any).document = env.doc;
    (globalThis as any).BroadcastChannel = FakeBC;
    const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [], game: { key: "g" }, user: { id: 3 } });
    const bc = FakeBC.last!;
    assert.equal(bc.name, "rmo-storage:3:g");
    bc.onmessage({ data: { type: "changed", tab: "peer" } });
    assert.equal((syncer as any).lsTimer, null);
    (syncer as any).started = true;
    env.doc.visibilityState = "hidden";
    env.doc.hidden = true;
    bc.onmessage({ data: { type: "changed", tab: "peer" } });
    assert.equal((syncer as any).lsTimer, null);
    env.doc.visibilityState = "visible";
    env.doc.hidden = false;
    env.timers.clear();
    bc.onmessage({ data: { type: "changed", tab: (syncer as any).tabId } });
    bc.onmessage({ data: { type: "other", tab: "peer" } });
    assert.equal(env.timers.size, 0);
    (syncer as any).idbReady = true;
    bc.onmessage({ data: { type: "changed", tab: "peer" } });
    assert.ok([...env.timers.values()].some((t) => t.ms === 120));
    assert.ok([...env.timers.values()].some((t) => t.ms === 200));

    env.timers.clear();
    (syncer as any).lsTimer = null;
    (syncer as any).idbTimer = null;
    (syncer as any).lsDelay = 2000;
    (syncer as any).pollLocalStorage = async () => false;
    (syncer as any).scheduleLocalStorage(5);
    let timer = [...env.timers.values()].find((t) => t.ms === 5)!;
    timer.fn();
    await microtask();
    await microtask();
    assert.equal((syncer as any).lsDelay, 4000);
    assert.ok([...env.timers.values()].some((t) => t.ms === 4000));

    env.timers.clear();
    (syncer as any).lsTimer = null;
    (syncer as any).pollLocalStorage = async () => {
      throw new Error("fail");
    };
    (syncer as any).scheduleLocalStorage(5);
    timer = [...env.timers.values()].find((t) => t.ms === 5)!;
    timer.fn();
    await microtask();
    await microtask();
    assert.equal((syncer as any).lsDelay, 2000);

    env.timers.clear();
    (syncer as any).lsTimer = null;
    env.doc.visibilityState = "hidden";
    env.doc.hidden = true;
    (syncer as any).scheduleLocalStorage(5);
    const hiddenLsTimer = [...env.timers.values()].find((t) => t.ms === 5)!;
    env.timers.clear();
    hiddenLsTimer.fn();
    await microtask();
    assert.equal((syncer as any).lsTimer, null);
    env.doc.visibilityState = "visible";
    env.doc.hidden = false;

    env.timers.clear();
    (syncer as any).idbDelay = 8000;
    (syncer as any).idbTimer = null;
    (syncer as any).pollIDB = async () => true;
    (syncer as any).scheduleIDBPoll(7);
    const idbTimer = [...env.timers.values()].find((t) => t.ms === 7)!;
    idbTimer.fn();
    await microtask();
    await microtask();
    assert.equal((syncer as any).idbDelay, 8000);

    env.timers.clear();
    (syncer as any).idbTimer = null;
    (syncer as any).idbReady = false;
    (syncer as any).scheduleIDBPoll(7);
    assert.equal((syncer as any).idbTimer, null);

    (syncer as any).idbReady = true;
    env.timers.clear();
    env.doc.visibilityState = "hidden";
    (syncer as any).scheduleIDBPoll(3);
    const hiddenIdbTimer = [...env.timers.values()].find((t) => t.ms === 3)!;
    env.timers.clear();
    hiddenIdbTimer.fn();
    await microtask();
    assert.equal((syncer as any).idbTimer, null);
    env.doc.visibilityState = "visible";

    const warnings: string[] = [];
    const prevWarn = console.warn;
    console.warn = (...args: any[]) => warnings.push(args.join(" "));
    try {
      const s2 = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
      (s2 as any).warn("hello");
      (s2 as any).warn("hello");
    } finally {
      console.warn = prevWarn;
    }
    assert.deepEqual(warnings, ["[RMO] hello"]);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDoc === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDoc;
    if (prevBC === undefined) delete (globalThis as any).BroadcastChannel;
    else (globalThis as any).BroadcastChannel = prevBC;
    idb.uninstall();
  }
});

test("storage push sends all changes in batches and orders deletes before puts", async () => {
  installLocalStorage();
  const bodies: any[] = [];
  (globalThis as any).fetch = async (_url: string, init: any) => {
    const body = JSON.parse(init.body);
    bodies.push(body);
    return {
      ok: true,
      json: async () => ({
        applied: body.changes.map((c: any) => ({
          key: c.key,
          value: c.value ?? "",
          version: c.base_version + 1,
          deleted: c.value === null,
        })),
        conflicts: [],
      }),
    };
  };
  const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
  const changes = [
    { key: "ls:delete-me", value: null, base_version: 1 },
    ...Array.from({ length: 104 }, (_, i) => ({ key: `ls:k${i}`, value: `v${i}`, base_version: 0 })),
  ];
  await (syncer as any).push(changes);
  assert.deepEqual(
    bodies.map((b) => b.changes.length),
    [100, 5]
  );
  assert.equal(bodies[0].changes[0].key, "ls:delete-me");
  assert.equal(syncer.status().entries, 104);
});

test("local writes during an in-flight push stay dirty and are not overwritten", async () => {
  const { store } = installLocalStorage();
  store.set("a", "v1");
  let release: (() => void) | null = null;
  (globalThis as any).fetch = async () =>
    await new Promise((resolve) => {
      release = () =>
        resolve({
          ok: true,
          json: async () => ({
            applied: [{ key: "ls:a", value: "v1", version: 2 }],
            conflicts: [],
          }),
        });
    });
  const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
  const pending = (syncer as any).push([{ key: "ls:a", value: "v1", base_version: 1 }]);
  await microtask();
  store.set("a", "v2");
  (syncer as any).onLocalChanged({ detail: { key: "a" } });
  release!();
  await pending;
  assert.equal(store.get("a"), "v2");
  assert.equal((syncer as any).dirty["ls:a"], 2);
  assert.equal((syncer as any).server.get("ls:a").version, 2);
});

test("IDB probes do not create missing databases and fresh stores start at version 1", async () => {
  const idb = installFakeIDB();
  installLocalStorage();
  try {
    const syncer = new StorageSyncer({
      apiBase: "/_rmo/api",
      storage: [
        {
          key: "idbmeta:newdb/kv",
          value: JSON.stringify({ keyPath: null, autoIncrement: false }),
          version: 1,
        },
      ],
    });
    (syncer as any).priorMeta = { "idb:ghost/kv/%22k1%22": 1 };
    await (syncer as any).restoreIDB();
    assert.equal(idb.factory.dbs.has("ghost"), false);
    const db = idb.factory.dbs.get("newdb");
    assert.ok(db);
    assert.equal(db.version, 1);
    assert.ok(db.objectStoreNames.contains("kv"));
  } finally {
    idb.uninstall();
  }
});

test("non-ASCII localStorage keys over the UTF-8 byte limit are skipped", async () => {
  const { store } = installLocalStorage();
  store.set("中".repeat(200), "value");
  const calls: any[] = [];
  (globalThis as any).fetch = async (url: string) => {
    calls.push(url);
    return { ok: true, json: async () => ({ applied: [], conflicts: [] }) };
  };
  const syncer = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
  await (syncer as any).pollLocalStorage();
  assert.equal(calls.length, 0);
});

test("local change hooks persist dirty immediately and observe cursor writes", () => {
  const { store } = installLocalStorage();
  const syncer = new StorageSyncer({
    apiBase: "/_rmo/api",
    storage: [
      { key: "ls:a", value: "1", version: 3 },
      { key: "idb:db/st/%22k%22", value: JSON.stringify(encodeValue("v")), version: 2 },
    ],
  });
  (syncer as any).onLocalChanged({ detail: { key: "a" } });
  let dirty = JSON.parse(store.get("__rmo_storage_dirty_v1__") || "{}");
  assert.equal(dirty["ls:a"], 3);
  (syncer as any).onIDBChanged({ detail: { db: "db", store: "st", keys: ["k"] } });
  dirty = JSON.parse(store.get("__rmo_storage_dirty_v1__") || "{}");
  assert.equal(dirty["idb:db/st/%22k%22"], 2);

  const prevWindow = (globalThis as any).window;
  const prevStore = (globalThis as any).IDBObjectStore;
  const prevCursor = (globalThis as any).IDBCursor;
  const events: any[] = [];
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
  class FakeCursor {
    source = { name: "st" };
    transaction = { db: { name: "db" } };
    key = "k2";
    update(v: any) {
      return v;
    }
    delete() {
      return 1;
    }
  }
  (globalThis as any).window = {
    dispatchEvent(ev: any) {
      if (ev.type === "__rmo-idb-changed") events.push(ev.detail);
      return true;
    },
  };
  (globalThis as any).IDBObjectStore = FakeStore;
  (globalThis as any).IDBCursor = FakeCursor;
  try {
    const hooked = new StorageSyncer({ apiBase: "/_rmo/api", storage: [] });
    (hooked as any).installIDBHook();
    const cursor = new FakeCursor();
    cursor.update({});
    cursor.delete();
    assert.deepEqual(
      events.map((e) => ({ db: e.db, store: e.store, keys: e.keys })),
      [
        { db: "db", store: "st", keys: ["k2"] },
        { db: "db", store: "st", keys: ["k2"] },
      ]
    );
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevStore === undefined) delete (globalThis as any).IDBObjectStore;
    else (globalThis as any).IDBObjectStore = prevStore;
    if (prevCursor === undefined) delete (globalThis as any).IDBCursor;
    else (globalThis as any).IDBCursor = prevCursor;
  }
});

test("storage codec rejects non-typed-array constructor names", () => {
  const payload = JSON.stringify({ $rmo: "ta", c: "Function", v: Buffer.from("return 1").toString("base64") });
  const decoded = decodeValue(JSON.parse(payload));
  assert.ok(decoded instanceof Uint8Array);
  assert.equal(typeof decoded, "object");
});
