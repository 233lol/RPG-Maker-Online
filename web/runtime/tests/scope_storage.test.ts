import test from "node:test";
import assert from "node:assert/strict";
import { installStorageScope, logicalIDBName } from "../src/scope_storage.ts";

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

function makeEnv() {
  const rawLocal = fakeStorage();
  const rawSession = fakeStorage();
  const rawIDB = fakeIDB();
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
