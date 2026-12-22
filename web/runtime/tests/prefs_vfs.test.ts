import test from "node:test";
import assert from "node:assert/strict";
import { DEFAULT_KEYS, PrefsStore, normalizePrefs, parsePreset, serializePreset } from "../src/prefs.ts";
import { VirtualFS } from "../src/vfs.ts";
import { KEY_INFO, dispatchKey } from "../src/input.ts";
import { GAMEPAD_BUTTONS, deadzoneFor, gamepadKeyMap } from "../src/gamepad.ts";

test("normalizePrefs keeps valid fields and drops invalid key codes", () => {
  const p = normalizePrefs({
    touch: "on",
    layout: "left",
    touchScale: "large",
    touchOpacity: "low",
    hideStatus: true,
    hideGear: true,
    showDebugKeys: true,
    touchPadOffset: { x: 20, y: -10 },
    touchActionsOffset: { x: 5000, y: 4.6 },
    buttonSizes: { a: "large", b: "normal" },
    extraKeys: [{ code: 117, label: "F6" }, { code: 300, label: "bad" }, { code: 118 }],
    gamepad: false,
    gamepadDeadzone: "high",
    gamepadVibration: false,
    keys: { a: 67, b: "bad", menu: -1, extra: 90 },
    gamepadKeys: { a: 65, shoulderL: 81, bad: 90 },
    unknown: true,
  });
  assert.deepEqual(p, {
    touch: "on",
    layout: "left",
    touchScale: "large",
    touchOpacity: "low",
    hideStatus: true,
    hideGear: true,
    showDebugKeys: true,
    touchPadOffset: { x: 20, y: -10 },
    touchActionsOffset: { x: 3000, y: 5 },
    buttonSizes: { a: "large", b: "normal" },
    extraKeys: [
      { code: 117, label: "F6" },
      { code: 118, label: "K118" },
    ],
    gamepad: false,
    gamepadDeadzone: "high",
    gamepadVibration: false,
    keys: { a: 67 },
    gamepadKeys: { a: 65, shoulderL: 81 },
  });
  assert.deepEqual(normalizePrefs({ touchScale: "huge", touchOpacity: "max", gamepadDeadzone: "off" }), {});
});

test("normalizePrefs rejects malformed input and restores defaults", () => {
  assert.deepEqual(normalizePrefs(null), {});
  assert.deepEqual(normalizePrefs("nope"), {});
  assert.deepEqual(normalizePrefs({ touch: "maybe", layout: "right", keys: [] }), {});
  assert.equal(DEFAULT_KEYS.up, 38);
  assert.equal(DEFAULT_KEYS.a, 90);
});

test("runtime control presets serialize and parse safely", () => {
  const source = {
    layout: "left" as const,
    touchScale: "large" as const,
    showDebugKeys: true,
    keys: { a: 67, b: 86 },
    gamepadKeys: { a: 65 },
    extraKeys: [{ code: 117, label: "F6" }],
    hideStatus: true,
  };
  const text = serializePreset(source);
  const parsed = parsePreset(text);
  assert.deepEqual(parsed, normalizePrefs(source));
  // Plain RuntimePrefs objects are accepted too, with invalid fields dropped.
  assert.deepEqual(parsePreset(JSON.stringify({ layout: "left", touch: "bogus", keys: { a: 67, bad: 1 } })), {
    layout: "left",
    keys: { a: 67 },
  });
  assert.equal(parsePreset("not json"), null);
  assert.equal(parsePreset("{}"), null);
  assert.equal(parsePreset(JSON.stringify({ version: 99, prefs: { layout: "left" } })), null);
  assert.equal(parsePreset(JSON.stringify({ prefs: { layout: "nope" } })), null);
});

test("PrefsStore merges global defaults and can save or reset them", async () => {
  const prevWindow = (globalThis as any).window;
  const prevFetch = (globalThis as any).fetch;
  const prevLS = (globalThis as any).localStorage;
  const mem = new Map<string, string>();
  const mockLS = {
    getItem: (k: string) => (mem.has(k) ? mem.get(k)! : null),
    setItem: (k: string, v: string) => void mem.set(k, String(v)),
    removeItem: (k: string) => void mem.delete(k),
    clear: () => mem.clear(),
    key: (i: number) => Array.from(mem.keys())[i] ?? null,
    get length() {
      return mem.size;
    },
  };
  (globalThis as any).window = { addEventListener() {} };
  (globalThis as any).localStorage = mockLS;
  const calls: any[] = [];
  (globalThis as any).fetch = async (url: string, init?: any) => {
    calls.push({ url, body: init?.body ? JSON.parse(init.body) : null });
    return { ok: true, status: 200, json: async () => ({ version: calls.length }) };
  };
  try {
    const store = new PrefsStore("/_rmo/api", { touch: "off" }, 2, { layout: "left", keys: { a: 67 }, touch: "on", hideStatus: true }, 5);
    assert.equal(store.prefs.touch, "off");
    assert.equal(store.prefs.layout, "left");
    assert.equal(store.prefs.keys?.a, 67);
    assert.equal(store.prefs.hideStatus, true);
    store.update({ touch: "on", showDebugKeys: true });
    assert.equal(await store.saveGlobal(), true);
    const globalCall = calls.find((c) => c.url === "/_rmo/api/prefs/global");
    assert.ok(globalCall);
    assert.equal(globalCall.body.prefs.touch, "on");
    assert.equal(globalCall.body.prefs.showDebugKeys, true);
    assert.ok(store.globalVersion > 0);

    store.update({ layout: "default", hideStatus: false });
    assert.equal(store.resetToGlobalDefaults(), true);
    assert.equal(store.prefs.layout, "left");
    assert.equal(store.prefs.hideStatus, true);
    assert.equal(store.prefs.touch, "on");

    // Without saved global defaults the reset action reports false.
    const empty = new PrefsStore("/_rmo/api", {}, 0, {}, 0);
    assert.equal(empty.resetToGlobalDefaults(), false);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    if (prevLS === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLS;
  }
});

test("PrefsStore applies prefs changes from other tabs via storage events", () => {
  const prevWindow = (globalThis as any).window;
  const handlers = new Map<string, Function[]>();
  (globalThis as any).window = {
    addEventListener(type: string, fn: Function) {
      handlers.set(type, [...(handlers.get(type) || []), fn]);
    },
  };
  try {
    const store = new PrefsStore("/_rmo/api", {}, 3);
    const seen: any[] = [];
    store.subscribe((p) => seen.push(p));
    for (const fn of handlers.get("storage") || []) {
      fn({ key: "__rmo_runtime_prefs__", newValue: JSON.stringify({ touch: "off", touchScale: "large" }) });
    }
    assert.equal(store.prefs.touch, "off");
    assert.equal(store.prefs.touchScale, "large");
    assert.equal(seen.length, 1);
    for (const fn of handlers.get("storage") || []) fn({ key: "other", newValue: "x" });
    assert.equal(seen.length, 1);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("gamepad key map honors custom prefs and falls back to defaults", () => {
  assert.equal(GAMEPAD_BUTTONS[0], "a");
  const custom = gamepadKeyMap({ a: 67, menu: 13, up: "bad" as any }, { a: 65, shoulderL: 81 });
  assert.equal(custom.a, 65);
  assert.equal(custom.menu, 13);
  assert.equal(custom.up, DEFAULT_KEYS.up);
  assert.equal(custom.b, DEFAULT_KEYS.b);
  assert.equal(custom.shoulderL, 81);
  assert.equal(custom.triggerL, 33);
  assert.equal(deadzoneFor("low"), 0.25);
  assert.equal(deadzoneFor("high"), 0.65);
  assert.equal(deadzoneFor(undefined), 0.45);
});

test("VirtualFS persists save writes and triggers local change hooks", () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const changed: string[] = [];
  vfs.onLocalChange = (name) => changed.push(name);
  vfs.writeFileBytes("/rpg/www/save/file1.rpgsave", new Uint8Array([1, 2, 3]));
  assert.deepEqual(changed, ["file1.rpgsave"]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/file1.rpgsave") || []), [1, 2, 3]);
  assert.equal(vfs.saveNameOf("/rpg/www/save/file1.rpgsave"), "file1.rpgsave");
  // Game assets are read-only and come from the loader cache.
  vfs.writeFileBytes("/rpg/www/js/plugins.js", new Uint8Array([9]));
  assert.equal(vfs.saveNameOf("/rpg/www/js/plugins.js"), null);
  assert.equal(changed.length, 1);
  vfs.unlink("/rpg/www/save/file1.rpgsave");
  assert.deepEqual(changed, ["file1.rpgsave", "file1.rpgsave"]);
  assert.equal(vfs.readFileBytes("/rpg/www/save/file1.rpgsave"), null);
});

test("VirtualFS supports nested save paths and directories", () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const changed: string[] = [];
  vfs.onLocalChange = (name) => changed.push(name);
  vfs.writeFileBytes("/rpg/www/save/sub/file1.rpgsave", new Uint8Array([4, 5]));
  vfs.writeFileBytes("/rpg/www/save/sub/file1.rpgsave", new Uint8Array([6]));
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/sub/file1.rpgsave") || []), [6]);
  assert.deepEqual(changed, ["sub/file1.rpgsave", "sub/file1.rpgsave"]);
  assert.equal(vfs.isDirectory("/rpg/www/save/sub"), true);
  assert.deepEqual(vfs.readdir("/rpg/www/save"), ["sub"]);
  assert.deepEqual(vfs.readdir("/rpg/www/save/sub"), ["file1.rpgsave"]);
  vfs.rename("/rpg/www/save/sub", "/rpg/www/save/sub2");
  assert.equal(vfs.readFileBytes("/rpg/www/save/sub/file1.rpgsave"), null);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/sub2/file1.rpgsave") || []), [6]);
});

test("VirtualFS lists and detects real asset directories through dirLoader", () => {
  const dirCalls: string[] = [];
  const vfs = new VirtualFS(
    "/rpg",
    "/rpg/www",
    [],
    (rel) => (rel === "data/System.json" ? new Uint8Array([1]) : null),
    (rel) => {
      dirCalls.push(rel);
      if (rel === "")
        return [
          { name: "data", dir: true },
          { name: "index.html", dir: false },
        ];
      if (rel === "data")
        return [
          { name: "System.json", dir: false },
          { name: "maps", dir: true },
        ];
      return null;
    }
  );
  assert.equal(vfs.isDirectory("/rpg/www/data"), true);
  assert.equal(vfs.isDirectory("/rpg/www/data/maps"), true);
  assert.equal(vfs.stat("/rpg/www/data").isDirectory(), true);
  assert.deepEqual(vfs.readdir("/rpg/www").sort(), ["cheat-settings", "data", "index.html", "save"]);
  assert.deepEqual(vfs.readdir("/rpg/www/data").sort(), ["System.json", "maps"]);
  assert.equal(vfs.readFileBytes("/rpg/www/data/System.json")?.length, 1);
  assert.ok(dirCalls.filter((d) => d === "").length <= 1);

  const prefetched = new VirtualFS(
    "/rpg",
    "/rpg/www",
    [],
    () => null,
    () => {
      throw new Error("sync dirLoader should not be called after seed");
    }
  );
  prefetched.seedAssetDir("", [{ name: "data", dir: true }]);
  prefetched.seedAssetDir("/data/", [{ name: "System.json", dir: false }]);
  assert.equal(prefetched.isDirectory("/rpg/www/data"), true);
  assert.deepEqual(prefetched.readdir("/rpg/www/data"), ["System.json"]);
});

test("VirtualFS caches asset loads and remembers missing assets", () => {
  const calls: string[] = [];
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], (rel) => {
    calls.push(rel);
    return rel === "data/Map001.json" ? new Uint8Array([1, 2]) : null;
  });
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/data/Map001.json") || []), [1, 2]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/data/Map001.json") || []), [1, 2]);
  assert.equal(vfs.readFileBytes("/rpg/www/data/missing.json"), null);
  assert.equal(vfs.readFileBytes("/rpg/www/data/missing.json"), null);
  assert.deepEqual(calls, ["data/Map001.json", "data/missing.json"]);
});

test("dispatchKey sends synthetic key events with engine-compatible fields", () => {
  const events: any[] = [];
  (globalThis as any).document = {
    dispatchEvent(ev: any) {
      events.push(ev);
      return true;
    },
  };
  dispatchKey("keydown", 90);
  dispatchKey("keyup", 37);
  assert.equal(events.length, 2);
  assert.equal(events[0].type, "keydown");
  assert.equal(events[0].keyCode, 90);
  assert.equal(events[0].key, KEY_INFO[90].key);
  assert.equal(events[0].which, 90);
  assert.equal(events[1].type, "keyup");
  assert.equal(events[1].code, "ArrowLeft");
});
