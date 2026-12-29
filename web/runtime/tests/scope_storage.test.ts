import test from "node:test";
import assert from "node:assert/strict";
import { installStorageScope, logicalIDBName } from "../src/scope_storage.ts";
import { installFakeIDB } from "./fake_idb.ts";

function fakeStorage() {
  const map = new Map<string, string>();
  return {
    map,
    get length() {
      return map.size;
    },
    key(i: number) {
      return Array.from(map.keys())[i] ?? null;
    },
    getItem(k: string) {
      return map.has(k) ? map.get(k)! : null;
    },
    setItem(k: string, v: string) {
      map.set(String(k), String(v));
    },
    removeItem(k: string) {
      map.delete(String(k));
    },
    clear() {
      map.clear();
    },
  };
}

function fakeIDB() {
  const calls: any[] = [];
  return {
    calls,
    open(name: string, version?: number) {
      calls.push(["open", name, version]);
      return {} as any;
    },
    deleteDatabase(name: string) {
      calls.push(["delete", name]);
      return {} as any;
    },
    databases() {
      return Promise.resolve([
        { name: "rmo:g:g1:plugin_db", version: 2 },
        { name: "rmo:g:g2:other", version: 1 },
        { name: "unscoped", version: 3 },
      ]);
    },
    cmp() {
      return 0;
    },
  };
}

function makeEnv(explicitIDB?: any) {
  const rawLocal = fakeStorage();
  const rawSession = fakeStorage();
  const rawIDB = explicitIDB ?? fakeIDB();
  const events: string[] = [];
  const win: any = { dispatchEvent: (ev: any) => (events.push(String(ev.type)), true) };
  const reset = () => {
    Object.defineProperty(win, "localStorage", { value: rawLocal, configurable: true });
    Object.defineProperty(win, "sessionStorage", { value: rawSession, configurable: true });
    Object.defineProperty(win, "indexedDB", { value: rawIDB, configurable: true });
  };
  reset();
  (globalThis as any).window = win;
  return { win, rawLocal, rawSession, rawIDB, events, reset };
}

test("path-mode storage scope prefixes localStorage and sessionStorage per game", () => {
  const env = makeEnv();
  installStorageScope("g1", "/play/g1");
  const local: any = env.win.localStorage;
  const session: any = env.win.sessionStorage;

  local.setItem("pluginKey", "value");
  local.other = "prop-value";
  assert.equal(local.getItem("pluginKey"), "value");
  assert.equal(local.other, "prop-value");
  assert.equal(local.length, 2);
  assert.deepEqual(Object.keys(local).sort(), ["other", "pluginKey"]);
  assert.equal(env.rawLocal.map.get("rmo:g:g1:pluginKey"), "value");
  assert.equal(env.rawLocal.map.get("rmo:g:g1:other"), "prop-value");

  // Raw keys owned by the manager are invisible to the game facade.
  env.rawLocal.map.set("managerKey", "m");
  assert.equal(local.getItem("managerKey"), null);
  assert.equal("managerKey" in local, false);

  // A second game sharing the origin has a separate namespace.
  env.reset();
  installStorageScope("g2", "/play/g2");
  const local2: any = env.win.localStorage;
  assert.equal(local2.getItem("pluginKey"), null);
  local2.setItem("pluginKey", "g2");
  assert.equal(env.rawLocal.map.get("rmo:g:g2:pluginKey"), "g2");
  assert.equal(env.rawLocal.map.get("rmo:g:g1:pluginKey"), "value");

  // Clearing one game only removes that game's keys.
  local2.clear();
  assert.equal(env.rawLocal.map.has("rmo:g:g1:pluginKey"), true);
  assert.equal(env.rawLocal.map.has("managerKey"), true);
  assert.equal(env.rawLocal.map.has("rmo:g:g2:pluginKey"), false);
  assert.ok(env.events.includes("__rmo-storage-changed"));
  assert.ok(env.events.includes("__rmo-localstorage-cleared"));

  // sessionStorage is scoped too and does not emit local storage events.
  const before = env.events.length;
  session.setItem("s", "1");
  assert.equal(env.rawSession.map.get("rmo:g:g1:s"), "1");
  assert.equal(local.getItem("s"), null);
  assert.equal(env.events.length, before);

  // IndexedDB names are prefixed and databases() hides other namespaces.
  env.reset();
  installStorageScope("g1", "/play/g1");
  const idb: any = env.win.indexedDB;
  idb.open("plugin_db");
  idb.open("plugin_db", 4);
  idb.deleteDatabase("old_db");
  assert.deepEqual(env.rawIDB.calls, [
    ["open", "rmo:g:g1:plugin_db", undefined],
    ["open", "rmo:g:g1:plugin_db", 4],
    ["delete", "rmo:g:g1:old_db"],
  ]);
  return idb.databases().then((dbs: any[]) => {
    assert.deepEqual(dbs, [{ name: "plugin_db", version: 2 }]);
    assert.equal(logicalIDBName("rmo:g:g1:plugin_db"), "plugin_db");
    assert.equal(logicalIDBName("rmo:g:g2:other"), "rmo:g:g2:other");

    // Host mode (empty base) leaves native storage untouched.
    env.reset();
    const hostLocal = env.win.localStorage;
    installStorageScope("g1", "");
    assert.equal(env.win.localStorage, hostLocal);
  });
});

test("scoped storage caches key enumeration and keeps it fresh across mutations", () => {
  const prevWindow = (globalThis as any).window;
  const map = new Map<string, string>();
  let keyScans = 0;
  const raw: any = {
    get length() {
      return map.size;
    },
    key(i: number) {
      keyScans++;
      return Array.from(map.keys())[i] ?? null;
    },
    getItem(k: string) {
      return map.has(k) ? map.get(k)! : null;
    },
    setItem(k: string, v: string) {
      map.set(k, String(v));
    },
    removeItem(k: string) {
      map.delete(k);
    },
    clear() {
      map.clear();
    },
  };
  const win: any = { dispatchEvent: () => true, localStorage: raw, sessionStorage: raw };
  (globalThis as any).window = win;
  try {
    installStorageScope("gc", "/play/gc");
    const local: any = win.localStorage;
    local.setItem("a", "1");
    local.setItem("b", "2");
    assert.equal(local.length, 2);
    const scansAfterFirst = keyScans;
    assert.ok(scansAfterFirst >= 2);
    assert.equal(local.key(0), "a");
    assert.equal(local.key(1), "b");
    assert.deepEqual(Object.keys(local), ["a", "b"]);
    assert.equal(keyScans, scansAfterFirst, "repeated enumeration reuses cache");

    // In-facade mutations update the cache without rescanning.
    local.setItem("c", "3");
    assert.equal(local.length, 3);
    local.removeItem("a");
    assert.deepEqual(Object.keys(local), ["b", "c"]);
    assert.equal(keyScans, scansAfterFirst);

    // External raw changes are picked up when native length changes.
    map.set("rmo:g:gc:external", "x");
    assert.equal(local.length, 3);
    assert.ok(keyScans > scansAfterFirst);
    map.set("managerKey", "m");
    assert.deepEqual(Object.keys(local).sort(), ["b", "c", "external"]);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("scoped storage invalidates key cache on cross-tab storage events", () => {
  const raw = fakeStorage();
  const win: any = { dispatchEvent: () => true, localStorage: raw, sessionStorage: raw };
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = win;
  try {
    installStorageScope("gc2", "/play/gc2");
    const local: any = win.localStorage;
    local.setItem("a", "1");
    assert.deepEqual(Object.keys(local), ["a"]);
    // Another tab replaces one prefixed key with another, keeping native length.
    raw.map.delete("rmo:g:gc2:a");
    raw.map.set("rmo:g:gc2:b", "2");
    win.onstorage({ key: "rmo:g:gc2:b" });
    assert.deepEqual(Object.keys(local), ["b"]);
    assert.equal(local.getItem("a"), null);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

function settledRequest(req: any): Promise<any> {
  return new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req);
    req.onerror = () => reject(new Error("request failed"));
  });
}

test("scoped IndexedDB wraps requests, connections, transactions and databases", async () => {
  const idb = installFakeIDB();
  const prevWindow = (globalThis as any).window;
  const env = makeEnv(idb.factory);
  try {
    const rawDb = idb.createDB("rmo:g:g1:plugin_db", 1);
    rawDb.createObjectStore("store", {});
    installStorageScope("g1", "/play/g1");
    const scoped: any = env.win.indexedDB;
    assert.notEqual(scoped, idb.factory);

    const req = scoped.open("plugin_db", 2);
    req.custom = 5;
    assert.equal(req.custom, 5);
    const bound = req.addEventListener;
    assert.equal(req.addEventListener, bound);
    const settled = await settledRequest(req);
    const db1 = settled.result;
    assert.equal(settled.result, db1);
    assert.equal(db1.name, "plugin_db");
    assert.equal(rawDb.name, "rmo:g:g1:plugin_db");
    assert.equal(idb.factory.openCalls[0].name, "rmo:g:g1:plugin_db");
    assert.equal(idb.factory.openCalls[0].version, 2);
    assert.equal(rawDb.version, 2);

    const callsTx: any[] = [];
    const origTx = rawDb.transaction.bind(rawDb);
    (rawDb as any).transaction = (...args: any[]) => {
      callsTx.push(args);
      return origTx(...args);
    };
    assert.equal(db1.transaction, db1.transaction);
    const tx = db1.transaction("store");
    assert.equal(tx.db, db1);
    const tx2 = db1.transaction("store", "readwrite", { durability: "relaxed" });
    assert.equal(tx2.db, db1);
    assert.deepEqual(callsTx, [["store"], ["store", "readwrite", { durability: "relaxed" }]]);
    assert.equal(tx.objectStore, tx.objectStore);
    assert.equal(tx.objectStore("store").name, "store");
    tx.custom = 7;
    assert.equal(tx.custom, 7);

    const closeFn = db1.close;
    assert.equal(db1.close, closeFn);
    db1.customProp = 9;
    assert.equal((rawDb as any).customProp, 9);

    const dreq = scoped.deleteDatabase("old_db");
    await settledRequest(dreq);
    assert.ok(idb.factory.deleteCalls.includes("rmo:g:g1:old_db"));
    const delReq = scoped.deleteDatabase("gone");
    const delSettled = await settledRequest(delReq);
    assert.equal(delSettled.result, undefined);

    idb.createDB("rmo:g:g1:other", 3);
    idb.createDB("unscoped", 1);
    assert.deepEqual(await scoped.databases(), [
      { name: "plugin_db", version: 2 },
      { name: "other", version: 3 },
    ]);
    assert.equal(scoped.cmp("a", "b"), -1);

    (idb.factory as any).customValue = 42;
    (idb.factory as any).customFn = function (this: any) {
      return this === idb.factory;
    };
    assert.equal(scoped.customValue, 42);
    assert.equal(scoped.customFn(), true);
    assert.equal(logicalIDBName("rmo:g:g1:plugin_db"), "plugin_db");
    assert.equal(logicalIDBName("rmo:g:g2:other"), "rmo:g:g2:other");
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    idb.uninstall();
  }
});

test("path-mode storage events expose logical keys and ignore other games", () => {
  const prevWindow = (globalThis as any).window;
  const listeners = new Map<string, Function[]>();
  const win: any = {
    localStorage: fakeStorage(),
    addEventListener(type: string, fn: Function) {
      listeners.set(type, [...(listeners.get(type) || []), fn]);
    },
    removeEventListener(type: string, fn: Function) {
      listeners.set(
        type,
        (listeners.get(type) || []).filter((f) => f !== fn)
      );
    },
  };
  (globalThis as any).window = win;
  try {
    installStorageScope("g1", "/play/g1");
    const seen: any[] = [];
    const listener = (ev: any) => seen.push(ev);
    win.addEventListener("storage", listener);
    const nativeListeners = listeners.get("storage") || [];
    assert.equal(nativeListeners.length, 1);
    nativeListeners[0]({ key: "rmo:g:g1:prefs", oldValue: "a", newValue: "b", url: "http://x/play/g1/" });
    nativeListeners[0]({ key: "rmo:g:g2:prefs", newValue: "other-game" });
    nativeListeners[0]({ key: "managerKey", newValue: "m" });
    assert.equal(seen.length, 1);
    assert.equal(seen[0].key, "prefs");
    assert.equal(seen[0].newValue, "b");
    assert.equal(seen[0].storageArea, win.localStorage);

    win.removeEventListener("storage", listener);
    assert.equal((listeners.get("storage") || []).length, 0);
    win.addEventListener("storage", listener, { once: true } as any);
    assert.equal((listeners.get("storage") || []).length, 1);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("installStorageScope falls back to prototype patching and property getters", async () => {
  const idb = installFakeIDB();
  const prevWindow = (globalThis as any).window;
  const prevWarn = console.warn;
  const prevDefine = Object.defineProperty;
  const warnings: string[] = [];
  console.warn = (...args: any[]) => warnings.push(args.join(" "));
  const proto = (globalThis as any).IDBFactory.prototype;
  const orig = { open: proto.open, deleteDatabase: proto.deleteDatabase, databases: proto.databases };
  const origFactory = (globalThis as any).IDBFactory;
  try {
    const backing = new Map<string, string>();
    const rawLocal = {
      get length() {
        return backing.size;
      },
      key(i: number) {
        return Array.from(backing.keys())[i] ?? null;
      },
      getItem(k: string) {
        return backing.get(k) ?? null;
      },
      setItem(k: string, v: string) {
        backing.set(k, String(v));
      },
      removeItem(k: string) {
        backing.delete(k);
      },
      clear() {
        backing.clear();
      },
    };
    const win: any = { dispatchEvent: () => true, localStorage: rawLocal };
    Object.defineProperty(win, "indexedDB", { value: idb.factory, configurable: false, writable: false });
    let failedValueDefine = false;
    Object.defineProperty = function (obj: any, prop: any, desc: any) {
      if (obj === win && prop === "localStorage" && "value" in desc && !failedValueDefine) {
        failedValueDefine = true;
        throw new Error("cannot define value");
      }
      return prevDefine.call(Object, obj, prop, desc);
    };
    (globalThis as any).window = win;
    installStorageScope("g9", "/play/g9");
    Object.defineProperty = prevDefine;
    assert.equal(failedValueDefine, true);
    const scopedLocal: any = win.localStorage;
    assert.equal(typeof scopedLocal.getItem, "function");
    scopedLocal.setItem("k", "v");
    assert.equal(scopedLocal.getItem("k"), "v");

    const req = idb.factory.open("db1");
    const settled = await settledRequest(req);
    assert.equal(settled.result.name, "db1");
    assert.equal(idb.factory.openCalls[0].name, "rmo:g:g9:db1");
    const dreq = idb.factory.deleteDatabase("db2");
    await settledRequest(dreq);
    assert.ok(idb.factory.deleteCalls.includes("rmo:g:g9:db2"));
    idb.createDB("rmo:g:g1:other", 2);
    idb.createDB("rmo:g:g9:mine", 1);
    const dbs = await idb.factory.databases();
    assert.ok(dbs.some((d: any) => d.name === "mine"));
    assert.equal(
      dbs.some((d: any) => d.name.includes("g1")),
      false
    );

    // Both property definitions blocked: warn and keep going.
    const badWin: any = { dispatchEvent: () => true, sessionStorage: {} };
    prevDefine(badWin, "localStorage", {
      get() {
        return { getItem: () => null };
      },
      configurable: false,
    });
    prevDefine(badWin, "indexedDB", { value: idb.factory, configurable: false, writable: false });
    delete (globalThis as any).IDBFactory;
    (globalThis as any).window = badWin;
    installStorageScope("gb", "/play/gb");
    assert.ok(warnings.some((w) => /failed to scope localStorage/.test(w)));
    assert.ok(warnings.some((w) => /failed to scope indexedDB/.test(w)));
  } finally {
    Object.defineProperty = prevDefine;
    proto.open = orig.open;
    proto.deleteDatabase = orig.deleteDatabase;
    proto.databases = orig.databases;
    if (origFactory === undefined) delete (globalThis as any).IDBFactory;
    else (globalThis as any).IDBFactory = origFactory;
    console.warn = prevWarn;
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    idb.uninstall();
  }
});

test("scoped storage tolerates throwing backends, dispatch errors and missing window", () => {
  const prevWindow = (globalThis as any).window;
  const map = new Map<string, string>();
  const state = { throwAll: false, throwRemove: false };
  const raw: any = {
    get length() {
      if (state.throwAll) throw new Error("blocked");
      return map.size;
    },
    key(i: number) {
      if (state.throwAll) throw new Error("blocked");
      return Array.from(map.keys())[i] ?? null;
    },
    getItem(k: string) {
      return map.get(k) ?? null;
    },
    setItem(k: string, v: string) {
      map.set(k, v);
    },
    removeItem(k: string) {
      if (state.throwRemove) throw new Error("remove failed");
      map.delete(k);
    },
    clear() {
      map.clear();
    },
  };
  const events: string[] = [];
  const win: any = {
    localStorage: raw,
    sessionStorage: raw,
    dispatchEvent(ev: any) {
      events.push(ev.type);
      throw new Error("dispatch failed");
    },
  };
  (globalThis as any).window = win;
  try {
    installStorageScope("gt", "/play/gt");
    const local: any = win.localStorage;
    {
      state.throwAll = true;
      assert.equal(local.length, 0);
      assert.equal(local.key(0), null);
      assert.doesNotThrow(() => local.clear());
      state.throwAll = false;
    }
    assert.ok(events.includes("__rmo-localstorage-cleared"));
    events.length = 0;
    assert.doesNotThrow(() => local.setItem("a", "1"));
    assert.deepEqual(events, ["__rmo-storage-changed"]);
    assert.equal(map.get("rmo:g:gt:a"), "1");
    state.throwRemove = true;
    assert.doesNotThrow(() => local.clear());
    assert.ok(events.includes("__rmo-localstorage-cleared"));
    state.throwRemove = false;
    map.set("rmo:g:gt:b", "2");
    delete local.b;
    assert.equal("b" in local, false);

    // Missing storage objects are harmless.
    const emptyWin: any = { dispatchEvent: () => true, localStorage: null, sessionStorage: null, indexedDB: null };
    (globalThis as any).window = emptyWin;
    assert.doesNotThrow(() => installStorageScope("g-empty", "/play/g-empty"));

    // Without a window object, notifications are skipped.
    win.localStorage = raw;
    win.sessionStorage = raw;
    (globalThis as any).window = win;
    installStorageScope("g-off", "/play/g-off");
    const local2: any = win.localStorage;
    delete (globalThis as any).window;
    assert.doesNotThrow(() => local2.setItem("x", "1"));
    assert.equal(map.get("rmo:g:g-off:x"), "1");
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("storage scope includes the user id so accounts sharing an origin stay isolated", () => {
  const env = makeEnv();
  try {
    installStorageScope("g1", "/play/g1", 7);
    const local: any = env.win.localStorage;
    local.setItem("pluginKey", "user7");
    assert.equal(env.rawLocal.map.get("rmo:g:g1:u:7:pluginKey"), "user7");

    env.reset();
    installStorageScope("g1", "/play/g1", 8);
    const local2: any = env.win.localStorage;
    assert.equal(local2.getItem("pluginKey"), null);
    local2.setItem("pluginKey", "user8");
    assert.equal(env.rawLocal.map.get("rmo:g:g1:u:8:pluginKey"), "user8");
    assert.equal(env.rawLocal.map.get("rmo:g:g1:u:7:pluginKey"), "user7");

    const idb: any = env.win.indexedDB;
    idb.open("prefs");
    assert.deepEqual(env.rawIDB.calls[env.rawIDB.calls.length - 1], ["open", "rmo:g:g1:u:8:prefs", undefined]);

    // Host mode is still scoped when a user id is known.
    env.reset();
    const nativeLocal = env.win.localStorage;
    installStorageScope("g1", "", 9);
    assert.notEqual(env.win.localStorage, nativeLocal);
    const hostLocal: any = env.win.localStorage;
    hostLocal.setItem("k", "v9");
    assert.equal(env.rawLocal.map.get("rmo:g:g1:u:9:k"), "v9");
  } finally {
    delete (globalThis as any).window;
  }
});

test("scoped storage filters null-key clears and bridges onstorage/object listeners", () => {
  const prevWindow = (globalThis as any).window;
  const listeners = new Map<string, Function[]>();
  const win: any = {
    localStorage: fakeStorage(),
    addEventListener(type: string, fn: Function) {
      listeners.set(type, [...(listeners.get(type) || []), fn]);
    },
    removeEventListener(type: string, fn: Function) {
      listeners.set(
        type,
        (listeners.get(type) || []).filter((f) => f !== fn)
      );
    },
  };
  (globalThis as any).window = win;
  try {
    installStorageScope("g1", "/play/g1");
    const seen: string[] = [];
    const listener = (ev: any) => seen.push(String(ev && ev.key));
    win.addEventListener("storage", listener);
    const native = listeners.get("storage") || [];
    assert.equal(native.length, 1);
    native[0]({ key: "rmo:g:g1:a" });
    native[0]({ key: null });
    native[0]({ key: "rmo:g:g2:a" });
    assert.deepEqual(seen, ["a"]);

    const objSeen: string[] = [];
    const obj = {
      handleEvent(ev: any) {
        objSeen.push(String(ev && ev.key));
      },
    };
    win.addEventListener("storage", obj);
    const native2 = listeners.get("storage") || [];
    assert.equal(native2.length, 2);
    native2[1]({ key: "rmo:g:g1:b" });
    native2[1]({ key: null });
    assert.deepEqual(objSeen, ["b"]);
    win.removeEventListener("storage", obj);
    assert.equal((listeners.get("storage") || []).length, 1);

    const onSeen: string[] = [];
    win.onstorage = (ev: any) => onSeen.push(String(ev.key));
    const wrapped = win.onstorage;
    wrapped({ key: "rmo:g:g1:c" });
    wrapped({ key: null });
    wrapped({ key: "rmo:g:g2:c" });
    assert.deepEqual(onSeen, ["c"]);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});
