import test from "node:test";
import assert from "node:assert/strict";
import {
  DEFAULT_KEYS,
  DEFAULT_GAMEPAD_KEYS,
  PrefsStore,
  hasLegacyPrefsPoison,
  normalizePrefs,
  parsePreset,
  serializePreset,
} from "../src/prefs.ts";
import { VirtualFS } from "../src/vfs.ts";
import { KEY_INFO, KEY_OPTIONS, dispatchKey } from "../src/input.ts";
import { GAMEPAD_BUTTONS, GamepadController, claimNativeGamepads, deadzoneFor, gamepadKeyMap } from "../src/gamepad.ts";

test("normalizePrefs keeps valid fields and drops invalid key codes", () => {
  const p = normalizePrefs({
    touch: "on",
    layout: "left",
    touchScale: "large",
    touchOpacity: "low",
    touchPadMode: "joystick",
    touchVibration: false,
    pixelated: true,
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
    touchPadMode: "joystick",
    touchVibration: false,
    pixelated: true,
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
  assert.deepEqual(normalizePrefs({ touchScale: "huge", touchOpacity: "max", touchPadMode: "wheel", gamepadDeadzone: "off" }), {});
});

test("normalizePrefs rejects malformed input and restores defaults", () => {
  assert.deepEqual(normalizePrefs(null), {});
  assert.deepEqual(normalizePrefs("nope"), {});
  assert.deepEqual(normalizePrefs({ touch: "maybe", layout: "right", keys: [] }), {});
  assert.deepEqual(normalizePrefs({ autoFullscreen: false }), { autoFullscreen: false });
  assert.deepEqual(normalizePrefs({ autoFullscreen: true }), { autoFullscreen: true });
  assert.deepEqual(normalizePrefs({ autoFullscreen: "false" }), {});
  assert.equal(DEFAULT_KEYS.up, 38);
  assert.equal(DEFAULT_KEYS.a, 90);
});

test("normalizePrefs drops legacy all-Z mappings without touching valid custom keys", () => {
  const legacy = {
    keys: { up: 90, down: 90, left: 90, right: 90, a: 90, b: 88, menu: 27, fast: 16 },
    gamepadKeys: {
      a: 90,
      b: 88,
      fast: 16,
      menu: 27,
      up: 90,
      down: 90,
      left: 90,
      right: 90,
      shoulderL: 90,
      shoulderR: 90,
      triggerL: 90,
      triggerR: 90,
      back: 27,
      stickL: 90,
      stickR: 90,
    },
  };
  assert.equal(hasLegacyPrefsPoison(legacy), true);
  assert.deepEqual(normalizePrefs(legacy), {
    keys: { a: 90, b: 88, menu: 27, fast: 16 },
    gamepadKeys: { a: 90, b: 88, fast: 16, menu: 27, back: 27 },
  });
  const custom = {
    keys: { up: 87, down: 83, left: 65, right: 68, a: 67 },
    gamepadKeys: { up: 87, shoulderL: 81 },
  };
  assert.equal(hasLegacyPrefsPoison(custom), false);
  assert.deepEqual(normalizePrefs(custom), custom);
  // Only the full legacy shotgun pattern is treated as poisoned, not a user
  // who deliberately bound one or two gamepad actions to Z.
  const partial = { gamepadKeys: { up: 90, down: 90, left: 90, right: 90, shoulderL: 81 } };
  assert.equal(hasLegacyPrefsPoison(partial), false);
  assert.deepEqual(normalizePrefs(partial), partial);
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

test("PrefsStore merges game defaults, global defaults and per-game prefs", () => {
  const prevWindow = (globalThis as any).window;
  const prevLS = (globalThis as any).localStorage;
  const prevFetch = (globalThis as any).fetch;
  const mem = new Map<string, string>();
  (globalThis as any).window = { addEventListener() {} };
  (globalThis as any).localStorage = {
    getItem: (k: string) => (mem.has(k) ? mem.get(k)! : null),
    setItem: (k: string, v: string) => void mem.set(k, String(v)),
    removeItem: (k: string) => void mem.delete(k),
    clear: () => mem.clear(),
  };
  (globalThis as any).fetch = async () => ({ ok: true, status: 200, json: async () => ({ version: 1 }) });
  try {
    const saveFirst = new PrefsStore("/_rmo/api", {}, 0, { touch: "off", layout: "left" }, 2, {
      layout: "default",
      touchScale: "large",
      hideGear: true,
    });
    assert.equal(saveFirst.prefs.touch, "off");
    assert.equal(saveFirst.prefs.layout, "left");
    assert.equal(saveFirst.prefs.touchScale, "large");
    assert.equal(saveFirst.prefs.hideGear, true);

    const saved = new PrefsStore("/_rmo/api", { touch: "on" }, 3, { touch: "off" }, 2, {
      layout: "left",
      touchScale: "large",
    });
    assert.equal(saved.prefs.touch, "on");
    assert.equal(saved.prefs.layout, "left");
    assert.equal(saved.prefs.touchScale, "large");
    saved.update({ touch: "off" });
    assert.equal(saved.resetToGlobalDefaults(), true);
    assert.equal(saved.prefs.touch, "off");
    assert.equal(saved.prefs.touchScale, "large");

    const onlyGame = new PrefsStore("/_rmo/api", {}, 0, {}, 0, { hideGear: true });
    assert.equal(onlyGame.prefs.hideGear, true);
    assert.equal(onlyGame.resetToGlobalDefaults(), true);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevLS === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLS;
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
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

test("PrefsStore repairs legacy all-Z prefs on load and pushes the clean copy", async () => {
  const prevWindow = (globalThis as any).window;
  const prevFetch = (globalThis as any).fetch;
  const prevLS = (globalThis as any).localStorage;
  const mem = new Map<string, string>();
  (globalThis as any).window = { addEventListener() {} };
  (globalThis as any).localStorage = {
    getItem: (k: string) => (mem.has(k) ? mem.get(k)! : null),
    setItem: (k: string, v: string) => void mem.set(k, String(v)),
    removeItem: (k: string) => void mem.delete(k),
    clear: () => mem.clear(),
  };
  const calls: any[] = [];
  (globalThis as any).fetch = async (url: string, init?: any) => {
    calls.push({ url, body: init?.body ? JSON.parse(init.body) : null });
    return { ok: true, status: 200, json: async () => ({ version: 9 }) };
  };
  try {
    const poisoned = {
      layout: "left",
      keys: { up: 90, down: 90, left: 90, right: 90, a: 90, b: 88 },
      gamepadKeys: {
        a: 90,
        b: 88,
        up: 90,
        down: 90,
        left: 90,
        right: 90,
        shoulderL: 90,
        shoulderR: 90,
        triggerL: 90,
        triggerR: 90,
        stickL: 90,
        stickR: 90,
      },
    };
    const store = new PrefsStore("/_rmo/api", poisoned, 4, {}, 0);
    assert.equal(store.prefs.layout, "left");
    assert.deepEqual(store.prefs.keys, { a: 90, b: 88 });
    assert.deepEqual(store.prefs.gamepadKeys, { a: 90, b: 88 });
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(calls.length, 1);
    assert.deepEqual(calls[0].body.prefs.keys, { a: 90, b: 88 });
    assert.equal(calls[0].body.prefs.gamepadKeys.up, undefined);
    assert.equal(calls[0].body.prefs.gamepadKeys.shoulderL, undefined);
    assert.equal(JSON.parse(mem.get("__rmo_runtime_prefs__") || "{}").keys.up, undefined);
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

test("all default key codes have selectable options and key info", () => {
  const optionCodes = new Set(KEY_OPTIONS.map((o) => o.code));
  for (const code of [...Object.values(DEFAULT_KEYS), ...Object.values(DEFAULT_GAMEPAD_KEYS)]) {
    assert.ok(optionCodes.has(code), `missing KEY_OPTIONS entry for ${code}`);
    assert.ok(KEY_INFO[code], `missing KEY_INFO entry for ${code}`);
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

test("VirtualFS rename and rm cover lazy saves and keep destination state consistent", () => {
  const loaded: string[] = [];
  const loader = (name: string) => {
    loaded.push(name);
    if (name === "lazy.rpgsave") return { bytes: new Uint8Array([8, 9]), version: 3 };
    if (name === "sub/a.rpgsave") return { bytes: new Uint8Array([1]), version: 1 };
    if (name === "sub/b.rpgsave") return { bytes: new Uint8Array([2]), version: 2 };
    return null;
  };
  const initial = [
    { name: "lazy.rpgsave", version: 3 },
    { name: "target.rpgsave", version: 4 },
    { name: "sub/a.rpgsave", version: 1 },
    { name: "sub/b.rpgsave", version: 2 },
    { name: "gone/x.rpgsave", version: 5 },
  ];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null, undefined, loader);
  const changed: string[] = [];
  vfs.onLocalChange = (name) => changed.push(name);

  // Renaming a lazy save loads its bytes and clears any stale lazy destination.
  vfs.rename("/rpg/www/save/lazy.rpgsave", "/rpg/www/save/target.rpgsave");
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/target.rpgsave") || []), [8, 9]);
  assert.equal(vfs.exists("/rpg/www/save/lazy.rpgsave"), false);
  assert.ok(changed.includes("lazy.rpgsave"));
  assert.ok(changed.includes("target.rpgsave"));
  assert.equal(loaded.includes("target.rpgsave"), false);

  // Renaming a save subdirectory moves lazy entries and loads from original names.
  vfs.rename("/rpg/www/save/sub", "/rpg/www/save/sub2");
  assert.equal(vfs.exists("/rpg/www/save/sub/a.rpgsave"), false);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/sub2/a.rpgsave") || []), [1]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/sub2/b.rpgsave") || []), [2]);

  // Non-recursive rm detects lazy-only directories; recursive rm deletes them.
  assert.throws(() => vfs.rm("/rpg/www/save/gone"), /ENOTEMPTY/);
  vfs.rm("/rpg/www/save/gone", true);
  assert.equal(vfs.exists("/rpg/www/save/gone/x.rpgsave"), false);
  assert.ok(changed.includes("gone/x.rpgsave"));

  // Deleting a single lazy save does not need to fetch it first.
  const vfs2 = new VirtualFS(
    "/rpg",
    "/rpg/www",
    [{ name: "single.rpgsave", version: 2 }],
    () => null,
    undefined,
    () => {
      throw new Error("should not load");
    }
  );
  const removed: string[] = [];
  vfs2.onLocalChange = (name) => removed.push(name);
  vfs2.rm("/rpg/www/save/single.rpgsave");
  assert.equal(vfs2.exists("/rpg/www/save/single.rpgsave"), false);
  assert.deepEqual(removed, ["single.rpgsave"]);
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

test("VirtualFS exposes read-only game-root assets outside the webroot", () => {
	const calls: string[] = [];
	const bytes = new TextEncoder().encode("SCENARIO");
	const vfs = new VirtualFS(
		"/rpg",
		"/rpg/www",
		[],
		(rel, scope) => {
			calls.push(`${scope || "web"}:${rel}`);
			return scope === "root" && rel === "scenario/rplist.sl" ? bytes : null;
		},
		(rel, scope) => {
			if (scope !== "root") return null;
			if (rel === "") return [{ name: "scenario", dir: true }];
			if (rel === "scenario") return [{ name: "rplist.sl", dir: false }];
			return null;
		},
		undefined,
		(rel, scope) => {
			if (scope !== "root") return null;
			if (rel === "scenario") return { exists: true, dir: true, size: 0 };
			if (rel === "scenario/rplist.sl") return { exists: true, dir: false, size: bytes.length };
			return null;
		}
	);
	assert.equal(vfs.exists("/rpg/scenario"), true);
	assert.equal(vfs.isDirectory("/rpg/scenario"), true);
	assert.equal(vfs.stat("/rpg/scenario/rplist.sl").size, bytes.length);
	assert.deepEqual(vfs.readdir("/rpg/scenario"), ["rplist.sl"]);
	assert.equal(vfs.readdir("/rpg").includes("scenario"), true);
	assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/scenario/rplist.sl") || []), Array.from(bytes));
	assert.deepEqual(calls, ["root:scenario/rplist.sl"]);
	// Writes to the same virtual path stay in scratch space instead of touching the game.
	vfs.writeFileBytes("/rpg/scenario/rplist.sl", new TextEncoder().encode("LOCAL"));
	assert.equal(new TextDecoder().decode(vfs.readFileBytes("/rpg/scenario/rplist.sl") || new Uint8Array()), "LOCAL");
	assert.equal(vfs.exists("/rpg/www/scenario"), false);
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

// ---------- extended coverage ----------

function installPrefsEnv() {
  const handlers = new Map<string, Function[]>();
  const docHandlers = new Map<string, Function[]>();
  const win: any = {
    addEventListener(type: string, fn: Function) {
      handlers.set(type, [...(handlers.get(type) || []), fn]);
    },
    removeEventListener() {},
  };
  const doc: any = {
    visibilityState: "visible",
    addEventListener(type: string, fn: Function) {
      docHandlers.set(type, [...(docHandlers.get(type) || []), fn]);
    },
    removeEventListener() {},
  };
  return {
    win,
    doc,
    handlers,
    docHandlers,
    fire(type: string, ev: any = {}) {
      for (const fn of handlers.get(type) || []) fn(ev);
    },
    fireDoc(type: string, ev: any = {}) {
      for (const fn of docHandlers.get(type) || []) fn(ev);
    },
  };
}

function installPrefsStorage(opts: { invalid?: boolean; throwOnGet?: boolean; throwOnSet?: boolean } = {}) {
  const store = new Map<string, string>();
  const state = { invalid: !!opts.invalid, throwOnGet: !!opts.throwOnGet, throwOnSet: !!opts.throwOnSet };
  const raw = {
    get length() {
      return store.size;
    },
    key: (i: number) => Array.from(store.keys())[i] ?? null,
    getItem(k: string) {
      if (state.throwOnGet) throw new Error("blocked");
      return store.has(k) ? store.get(k)! : null;
    },
    setItem(k: string, v: string) {
      if (state.throwOnSet) throw new Error("quota");
      store.set(k, String(v));
    },
    removeItem: (k: string) => void store.delete(k),
    clear: () => store.clear(),
  };
  (globalThis as any).localStorage = raw;
  return { store, state };
}

test("normalizePrefs and presets handle remaining edge inputs", () => {
  const p = normalizePrefs({
    extraKeys: [119, { code: 120, label: "  Long Label Name  " }, { code: 0 }, { code: 256 }, null],
    buttonSizes: { up: "xsmall", bad: "large", down: "huge" },
    keys: { a: 90.5, b: 0, menu: 255 },
    gamepadKeys: { a: 65.5, b: 1, stickL: 255 },
    touchPadOffset: { x: "10", y: "20" },
    touchActionsOffset: { x: Infinity, y: 1 },
  });
  assert.deepEqual(p.extraKeys, [
    { code: 119, label: "K119" },
    { code: 120, label: "Long Lab" },
  ]);
  assert.deepEqual(p.buttonSizes, { up: "xsmall" });
  assert.deepEqual(p.keys, { menu: 255 });
  assert.deepEqual(p.gamepadKeys, { b: 1, stickL: 255 });
  assert.deepEqual(p.touchPadOffset, { x: 10, y: 20 });
  assert.equal(p.touchActionsOffset, undefined);
  const many = normalizePrefs({ extraKeys: Array.from({ length: 20 }, (_, i) => 65 + i) });
  assert.equal(many.extraKeys?.length, 16);
  assert.equal(parsePreset(JSON.stringify({ prefs: [] })), null);
  assert.equal(parsePreset(JSON.stringify({ prefs: null })), null);
  assert.equal(parsePreset("[1,2]"), null);
  assert.equal(parsePreset(JSON.stringify({ version: 1, prefs: { touch: "on" } }))?.touch, "on");
  assert.equal(parsePreset("   "), null);
});

test("PrefsStore adopts local prefs on first boot and tolerates storage failures", async () => {
  const prevWindow = (globalThis as any).window;
  const prevDoc = (globalThis as any).document;
  const prevFetch = (globalThis as any).fetch;
  const prevLS = (globalThis as any).localStorage;
  const env = installPrefsEnv();
  const { store, state } = installPrefsStorage();
  (globalThis as any).window = env.win;
  (globalThis as any).document = env.doc;
  const calls: any[] = [];
  (globalThis as any).fetch = async (url: string, init?: any) => {
    calls.push({ url, body: init?.body ? JSON.parse(init.body) : null });
    return { ok: true, status: 200, json: async () => ({ version: 7 }) };
  };
  try {
    store.set("__rmo_runtime_prefs__", JSON.stringify({ touch: "off", layout: "left" }));
    const adopted = new PrefsStore("/_rmo/api", { touch: "on" }, 0, { hideStatus: true }, 0);
    assert.equal(adopted.prefs.touch, "off");
    assert.equal(adopted.prefs.layout, "left");
    assert.equal(adopted.prefs.hideStatus, true);
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(calls.length, 1);
    assert.equal(calls[0].url, "/_rmo/api/prefs");
    assert.equal(calls[0].body.prefs.touch, "off");
    assert.equal(adopted.version, 7);

    // Invalid local JSON falls back to boot prefs and does not push.
    calls.length = 0;
    store.set("__rmo_runtime_prefs__", "{bad json");
    const invalid = new PrefsStore("/_rmo/api", { touch: "on" }, 0, {}, 0);
    assert.equal(invalid.prefs.touch, "on");
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(calls.length, 0);

    // Boot version > 0 merges global and game prefs without reading local storage.
    state.throwOnGet = true;
    const cloud = new PrefsStore("/_rmo/api", { layout: "left" }, 3, { touch: "off", layout: "default" }, 2);
    assert.equal(cloud.prefs.touch, "off");
    assert.equal(cloud.prefs.layout, "left");
    assert.equal(cloud.version, 3);
    assert.equal(cloud.globalVersion, 2);
    state.throwOnGet = false;

    // Local storage write failures are ignored on update and reset.
    state.throwOnSet = true;
    cloud.update({ touch: "on" });
    assert.equal(cloud.prefs.touch, "on");
    state.throwOnSet = false;

    // Non-function window/document event targets are tolerated.
    const broken = {
      addEventListener() {
        throw new Error("no");
      },
    };
    const prevWin = (globalThis as any).window;
    const prevDoc2 = (globalThis as any).document;
    (globalThis as any).window = broken;
    (globalThis as any).document = broken;
    assert.doesNotThrow(() => new PrefsStore("/_rmo/api", {}, 0));
    (globalThis as any).window = prevWin;
    (globalThis as any).document = prevDoc2;
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDoc === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDoc;
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    if (prevLS === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLS;
  }
});

test("PrefsStore coalesces saves, retries and handles global save failures", async () => {
  const prevWindow = (globalThis as any).window;
  const prevDoc = (globalThis as any).document;
  const prevFetch = (globalThis as any).fetch;
  const prevLS = (globalThis as any).localStorage;
  const env = installPrefsEnv();
  installPrefsStorage();
  (globalThis as any).window = env.win;
  (globalThis as any).document = env.doc;
  const resolvers: Array<(res: any) => void> = [];
  const calls: any[] = [];
  let mode = "deferred";
  (globalThis as any).fetch = async (url: string, init?: any) => {
    const body = init?.body ? JSON.parse(init.body) : null;
    calls.push({ url, body });
    if (mode === "deferred") {
      return await new Promise((resolve) => resolvers.push(resolve));
    }
    if (mode === "global-ok-bad-json") {
      return {
        ok: true,
        status: 200,
        json: async () => {
          throw new Error("bad");
        },
      };
    }
    if (mode === "global-fail") return { ok: false, status: 500, json: async () => ({}) };
    throw new Error("offline");
  };
  try {
    const store = new PrefsStore("/_rmo/api", {}, 0, {}, 0);
    const seen: any[] = [];
    const unsub = store.subscribe((p) => seen.push(p));
    store.update({ touch: "on" });
    store.update({ layout: "left" });
    assert.equal(resolvers.length, 1);
    assert.equal((globalThis as any).localStorage.getItem("__rmo_runtime_prefs__"), JSON.stringify(store.prefs));
    resolvers.shift()({ ok: true, status: 200, json: async () => ({ version: 5 }) });
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(resolvers.length, 1);
    assert.equal(calls[1].body.prefs.layout, "left");
    assert.equal(store.version, 5);
    resolvers.shift()({
      ok: true,
      status: 200,
      json: async () => {
        throw new Error("bad");
      },
    });
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(store.version, 5);

    // Failed request keeps dirty state; online retries.
    mode = "offline";
    const before = calls.length;
    store.update({ touch: "off" });
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(calls.length, before + 1);
    mode = "global-fail";
    env.fire("online");
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(calls.length, before + 2);
    env.doc.visibilityState = "hidden";
    env.fireDoc("visibilitychange");
    assert.equal(calls.length, before + 2);
    env.doc.visibilityState = "visible";
    env.fireDoc("visibilitychange");
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(calls.length, before + 3);

    assert.equal(await store.saveGlobal(), false);
    mode = "global-ok-bad-json";
    const globalCallsBefore = calls.length;
    assert.equal(await store.saveGlobal(), true);
    assert.equal(calls.length, globalCallsBefore + 1);
    assert.equal(calls[calls.length - 1].url, "/_rmo/api/prefs/global");
    assert.equal(store.globalPrefs.touch, "off");
    assert.equal(store.resetToGlobalDefaults(), true);
    await new Promise((r) => setTimeout(r, 0));

    // A second reset with empty global defaults is a no-op.
    const empty = new PrefsStore("/_rmo/api", {}, 0, {}, 0);
    assert.equal(empty.resetToGlobalDefaults(), false);

    // Unsubscribing stops notifications.
    const countBefore = seen.length;
    unsub();
    store.update({ touch: "on" });
    assert.equal(seen.length, countBefore);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDoc === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDoc;
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    if (prevLS === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLS;
  }
});

test("PrefsStore storage events handle clears, malformed data and throwing listeners", () => {
  const prevWindow = (globalThis as any).window;
  const handlers = new Map<string, Function[]>();
  (globalThis as any).window = {
    addEventListener(type: string, fn: Function) {
      handlers.set(type, [...(handlers.get(type) || []), fn]);
    },
  };
  const fire = (ev: any) => {
    for (const fn of handlers.get("storage") || []) fn(ev);
  };
  try {
    const store = new PrefsStore("/_rmo/api", {}, 3);
    let seen = 0;
    store.subscribe(() => {
      throw new Error("listener failed");
    });
    store.subscribe(() => seen++);
    fire({ key: "__rmo_runtime_prefs__", newValue: JSON.stringify({ touch: "off" }) });
    assert.equal(store.prefs.touch, "off");
    assert.equal(seen, 1);
    fire({ key: "other", newValue: "x" });
    assert.equal(seen, 1);
    fire({ key: null, newValue: null });
    assert.deepEqual(store.prefs, {});
    assert.equal(seen, 2);
    fire({ key: "__rmo_runtime_prefs__", newValue: "{bad" });
    assert.deepEqual(store.prefs, {});
    assert.equal(seen, 2);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

function installVfsStorage(opts: { throwSet?: boolean } = {}) {
  const map = new Map<string, string>();
  const state = { throwSet: !!opts.throwSet };
  const mock = {
    get length() {
      return map.size;
    },
    key: (i: number) => Array.from(map.keys())[i] ?? null,
    getItem: (k: string) => (map.has(k) ? map.get(k)! : null),
    setItem(k: string, v: string) {
      if (state.throwSet) {
        const e: any = new Error("quota");
        e.name = "QuotaExceededError";
        throw e;
      }
      map.set(k, String(v));
    },
    removeItem: (k: string) => void map.delete(k),
    clear: () => map.clear(),
  };
  (globalThis as any).localStorage = mock;
  return { map, state };
}

test("VirtualFS persists cheat-settings and survives storage failures", () => {
  const prevLS = (globalThis as any).localStorage;
  const { map, state } = installVfsStorage();
  try {
    map.set("__rmo_cheat_settings_v1__:settings.json", Buffer.from("hi").toString("base64"));
    map.set("__rmo_cheat_settings_v1__:%2Fbad", Buffer.from("x").toString("base64"));
    map.set("__rmo_cheat_settings_v1__:bad%2F..%2Fescape", Buffer.from("x").toString("base64"));
    map.set("__rmo_cheat_settings_v1__:empty", "");
    map.set("__rmo_cheat_settings_v1__:bad%ZZ", Buffer.from("x").toString("base64"));
    const warnings: string[] = [];
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    vfs.onWarn = (m) => warnings.push(m);
    assert.equal(vfs.readFileString("/rpg/www/cheat-settings/settings.json"), "hi");
    vfs.writeFileBytes("/rpg/www/cheat-settings/nested/a.json", new Uint8Array([1, 2, 3]));
    assert.equal(map.get("__rmo_cheat_settings_v1__:nested%2Fa.json"), Buffer.from([1, 2, 3]).toString("base64"));
    const reloaded = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    reloaded.onWarn = (m) => warnings.push(m);
    assert.deepEqual(Array.from(reloaded.readFileBytes("/rpg/www/cheat-settings/nested/a.json") || []), [1, 2, 3]);

    reloaded.mkdir("/rpg/www/cheat-settings/nested2");
    reloaded.writeFileBytes("/rpg/www/cheat-settings/nested2/b.json", new Uint8Array([4]));
    assert.throws(() => reloaded.rmdir("/rpg/www/cheat-settings/nested2"), /ENOTEMPTY/);
    reloaded.rm("/rpg/www/cheat-settings/nested2", true);
    assert.equal(map.has("__rmo_cheat_settings_v1__:nested2%2Fb.json"), false);

    reloaded.unlink("/rpg/www/cheat-settings/nested/a.json");
    assert.equal(map.has("__rmo_cheat_settings_v1__:nested%2Fa.json"), false);

    state.throwSet = true;
    reloaded.writeFileBytes("/rpg/www/cheat-settings/a.json", new Uint8Array([5]));
    reloaded.writeFileBytes("/rpg/www/cheat-settings/b.json", new Uint8Array([6]));
    assert.equal(warnings.length, 1);
    assert.match(warnings[0], /QuotaExceededError|quota/);
    assert.deepEqual(Array.from(reloaded.readFileBytes("/rpg/www/cheat-settings/a.json") || []), [5]);
  } finally {
    if (prevLS === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLS;
  }
});

test("VirtualFS symlinks, renames, metadata and error paths", () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const warned: string[] = [];
  const pathEvents: any[] = [];
  const localChanges: string[] = [];
  vfs.onWarn = (m) => warned.push(m);
  vfs.onPathChange = (p, k) => pathEvents.push([p, k]);
  vfs.onLocalChange = (n) => localChanges.push(n);

  const real = "/rpg/www/save/real.txt";
  const link = "/rpg/www/save/link.txt";
  vfs.writeFileBytes(real, new Uint8Array([1, 2]));
  vfs.symlink("real.txt", link);
  assert.equal(vfs.isSymbolicLink(link), true);
  assert.equal(vfs.readlink(link), "real.txt");
  assert.throws(() => vfs.symlink("x", link), /EEXIST/);
  assert.equal(vfs.lstat(link).isSymbolicLink(), true);
  assert.equal(vfs.stat(link).isFile(), true);
  vfs.writeFileBytes(link, new Uint8Array([3]));
  assert.deepEqual(Array.from(vfs.readFileBytes(real) || []), [3]);
  vfs.chmod(real, 0o600);
  assert.equal(vfs.stat(real).mode & 0o777, 0o600);
  assert.throws(() => vfs.chmod("/rpg/www/save/missing", 0o600), /ENOENT/);
  vfs.setMtime(real, 12345);
  assert.equal(vfs.stat(real).mtimeMs, 12345);
  vfs.setMtime(real, NaN);
  assert.equal(vfs.stat(real).mtimeMs, 12345);
  assert.throws(() => vfs.setMtime("/rpg/www/save/missing", 1), /ENOENT/);

  vfs.symlink("/rpg/www/save/loopB", "/rpg/www/save/loopA");
  vfs.symlink("/rpg/www/save/loopA", "/rpg/www/save/loopB");
  let loopErr: any = null;
  try {
    vfs.readFileBytes("/rpg/www/save/loopA");
  } catch (e) {
    loopErr = e;
  }
  assert.equal(loopErr?.code, "ELOOP");

  vfs.unlink(link);
  assert.equal(vfs.exists(link), false);
  assert.equal(vfs.exists(real), true);
  assert.throws(() => vfs.unlink(link), /ENOENT/);
  assert.throws(() => vfs.readlink(real), /EINVAL/);

  vfs.rename(real, "/rpg/www/save/moved.txt");
  assert.equal(vfs.exists(real), false);
  assert.deepEqual(localChanges.slice(-2), ["real.txt", "moved.txt"]);
  assert.throws(() => vfs.rename("/rpg/www/save/missing", "/rpg/www/save/x"), /ENOENT/);
  vfs.rename("/rpg/www/save/moved.txt", "/rpg/www/save/moved.txt");
  assert.throws(() => vfs.rename("/rpg/www/save/nope", "/rpg/www/save/nope"), /ENOENT/);

  vfs.writeFileBytes("/rpg/www/save/sub/a.rpgsave", new Uint8Array([1]));
  vfs.writeFileBytes("/rpg/www/save/sub/b.rpgsave", new Uint8Array([2]));
  localChanges.length = 0;
  vfs.rename("/rpg/www/save/sub", "/rpg/www/save/sub2");
  assert.equal(vfs.readFileBytes("/rpg/www/save/sub/a.rpgsave"), null);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/sub2/a.rpgsave") || []), [1]);
  assert.equal(localChanges.length, 4);

  // Symlink renames replace existing files and preserve the target.
  vfs.writeFileBytes("/rpg/www/save/other.txt", new Uint8Array([9]));
  vfs.symlink("sub2/a.rpgsave", "/rpg/www/save/slink");
  vfs.rename("/rpg/www/save/slink", "/rpg/www/save/other.txt");
  assert.equal(vfs.isSymbolicLink("/rpg/www/save/other.txt"), true);
  assert.equal(vfs.readlink("/rpg/www/save/other.txt"), "sub2/a.rpgsave");

  assert.throws(() => vfs.readdir("/rpg/www/save/sub2/a.rpgsave"), /ENOTDIR/);
  assert.throws(() => vfs.readdir("/rpg/www/save/none"), /ENOENT/);
  vfs.mkdir("/rpg/www/scratch/dir");
  assert.equal(vfs.isDirectory("/rpg/www/scratch/dir"), true);
  vfs.mkdir("/rpg/www/scratch/dir");
  vfs.writeFileBytes("/rpg/www/scratch/file", new Uint8Array([1]));
  assert.throws(() => vfs.mkdir("/rpg/www/scratch/file"), /EEXIST/);
  assert.throws(() => vfs.rmdir("/rpg/www/save"), /EPERM/);
  assert.throws(() => vfs.rmdir("/rpg/www/scratch/missing"), /ENOENT/);
  vfs.rmdir("/rpg/www/scratch/dir");

  assert.throws(() => vfs.rm("/rpg/www/save"), /EPERM/);
  vfs.rm("/rpg/www/missing", false, true);
  assert.throws(() => vfs.rm("/rpg/www/missing"), /ENOENT/);
  assert.throws(() => vfs.rm("/rpg/www/save/sub2"), /ENOTEMPTY/);
  vfs.rm("/rpg/www/save/sub2", true);
  assert.equal(vfs.exists("/rpg/www/save/sub2"), false);

  vfs.symlink("moved.txt", "/rpg/www/save/remlink");
  vfs.rm("/rpg/www/save/remlink");
  assert.equal(vfs.exists("/rpg/www/save/remlink"), false);

  // Renaming scratch files and directories.
  vfs.writeFileBytes("/rpg/www/scratch/f1.txt", new Uint8Array([7, 8]));
  vfs.rename("/rpg/www/scratch/f1.txt", "/rpg/www/scratch/f2.txt");
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/scratch/f2.txt") || []), [7, 8]);
  vfs.mkdir("/rpg/www/scratch/dir2");
  vfs.rename("/rpg/www/scratch/dir2", "/rpg/www/scratch/dir3");
  assert.equal(vfs.isDirectory("/rpg/www/scratch/dir3"), true);

  // Unlinking a read-only asset is blocked with a warning.
  const assetVfs = new VirtualFS("/rpg", "/rpg/www", [], (rel) => (rel === "index.html" ? new Uint8Array([1]) : null));
  assetVfs.onWarn = (m) => warned.push(m);
  assetVfs.unlink("/rpg/www/index.html");
  assert.ok(warned.some((w) => /Blocked unlink/.test(w)));
});

test("VirtualFS renames non-empty scratch directories and persists moved settings", () => {
  const prevLocal = (globalThis as any).localStorage;
  const store = new Map<string, string>();
  const fakeLocal = {
    get length() {
      return store.size;
    },
    key: (i: number) => Array.from(store.keys())[i] ?? null,
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => void store.set(k, String(v)),
    removeItem: (k: string) => void store.delete(k),
    clear: () => store.clear(),
  };
  (globalThis as any).localStorage = fakeLocal;
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    vfs.writeFileBytes("/rpg/www/scratch/src/a.txt", new Uint8Array([1, 2]));
    vfs.writeFileBytes("/rpg/www/scratch/src/sub/b.txt", new Uint8Array([3]));
    vfs.symlink("a.txt", "/rpg/www/scratch/src/link");
    vfs.rename("/rpg/www/scratch/src", "/rpg/www/scratch/dst");
    assert.equal(vfs.readFileBytes("/rpg/www/scratch/src/a.txt"), null);
    assert.equal(vfs.exists("/rpg/www/scratch/src"), false);
    assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/scratch/dst/a.txt") || []), [1, 2]);
    assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/scratch/dst/sub/b.txt") || []), [3]);
    assert.equal(vfs.readlink("/rpg/www/scratch/dst/link"), "a.txt");
    assert.deepEqual(vfs.readdir("/rpg/www/scratch/dst").sort(), ["a.txt", "link", "sub"]);
    // Renaming a directory onto a non-empty destination is rejected.
    vfs.mkdir("/rpg/www/scratch/other");
    vfs.writeFileBytes("/rpg/www/scratch/other/x.txt", new Uint8Array([9]));
    assert.throws(() => vfs.rename("/rpg/www/scratch/dst", "/rpg/www/scratch/other"), /ENOTEMPTY/);

    // Files under cheat-settings keep their persisted mirror after a move.
    vfs.writeFileBytes("/rpg/www/cheat-settings/profile/settings.json", new Uint8Array([7]));
    const beforeKeys = Array.from(store.keys());
    assert.equal(beforeKeys.length, 1);
    vfs.rename("/rpg/www/cheat-settings/profile", "/rpg/www/cheat-settings/profile2");
    assert.equal(vfs.readFileBytes("/rpg/www/cheat-settings/profile/settings.json"), null);
    assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/cheat-settings/profile2/settings.json") || []), [7]);
    const afterKeys = Array.from(store.keys());
    assert.equal(afterKeys.length, 1);
    assert.notEqual(afterKeys[0], beforeKeys[0]);
    assert.ok(afterKeys[0].includes(encodeURIComponent("profile2/settings.json")));
  } finally {
    if (prevLocal === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLocal;
  }
});

test("claimNativeGamepads hides engine polling while preserving the runtime bridge getter", () => {
  const pad = { index: 0, connected: true, id: "Xbox", buttons: [], axes: [] };
  const nav: any = {
    pads: [pad],
    getGamepads() {
      return this.pads;
    },
  };
  const native = claimNativeGamepads(nav);
  assert.ok(native);
  // Game engine / plugins see no connected pads, so RPG Maker's native
  // gamepad mapper cannot double-trigger B alongside synthetic key events.
  assert.deepEqual(nav.getGamepads(), []);
  // The runtime bridge still uses the original getter.
  assert.deepEqual(native!(), [pad]);
  assert.equal(claimNativeGamepads({}), null);
  assert.equal(claimNativeGamepads(null), null);
});

test("GamepadController polls buttons, sticks, triggers, visibility and vibration", () => {
  const prevWindow = (globalThis as any).window;
  const prevDoc = (globalThis as any).document;
  const navDesc = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  const winListeners = new Map<string, Function[]>();
  const docListeners = new Map<string, Function[]>();
  const keyEvents: any[] = [];
  const doc: any = {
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
    dispatchEvent(ev: any) {
      keyEvents.push({ type: ev.type, keyCode: (ev as any).keyCode });
      return true;
    },
  };
  let intervalFn: Function | null = null;
  let intervalCleared = false;
  let timerDelay = 0;
  const win: any = {
    setTimeout(fn: Function, delay = 0) {
      intervalFn = fn;
      timerDelay = delay;
      return 42;
    },
    clearTimeout(id: number) {
      if (id === 42) intervalCleared = true;
    },
    addEventListener(type: string, fn: Function) {
      winListeners.set(type, [...(winListeners.get(type) || []), fn]);
    },
    removeEventListener(type: string, fn: Function) {
      winListeners.set(
        type,
        (winListeners.get(type) || []).filter((f) => f !== fn)
      );
    },
  };
  (globalThis as any).window = win;
  (globalThis as any).document = doc;
  let pads: any[] = [];
  let throwPads = false;
  const fatalHandlers = new Map<string, Function[]>();
  Object.defineProperty(globalThis, "navigator", {
    value: {
      getGamepads() {
        if (throwPads) throw new Error("denied");
        return pads;
      },
    },
    configurable: true,
    writable: true,
  });
  try {
    const gamepad = new GamepadController();
    let changes: any[] = [];
    gamepad.onGamepadChange = (count, status) => changes.push({ count, status });
    gamepad.setDeadzone("high");
    gamepad.setVibration(true);
    gamepad.setKeyMap({ a: 67 }, { b: 66 });
    gamepad.setEnabled(false);
    gamepad.setEnabled(true);
    gamepad.setEnabled(true);
    assert.ok(intervalFn);
    assert.equal((winListeners.get("blur") || []).length, 1);
    assert.equal((docListeners.get("visibilitychange") || []).length, 1);
    assert.equal(gamepad.getStatus().enabled, true);

    const makePad = (overrides: any = {}) => {
      const buttons = Array.from({ length: 17 }, () => ({ pressed: false, value: 0 }));
      buttons[0].pressed = true;
      buttons[6].value = 0.9;
      const pad: any = {
        index: 0,
        id: "Pad-1",
        connected: true,
        mapping: "standard",
        buttons,
        axes: [-0.9, 0, 0, 0.9, 0.8, 0.8, 0, 0],
        battery: { level: 0.5, charging: true },
        vibrationActuator: {
          playEffect() {
            vibrations++;
            return { catch() {} };
          },
        },
        ...overrides,
      };
      return pad;
    };
    let vibrations = 0;
    pads = [makePad()];
    intervalFn!();
    const downCodes = keyEvents
      .filter((e) => e.type === "keydown")
      .map((e) => e.keyCode)
      .sort();
    assert.deepEqual(downCodes, [33, 34, 37, 40, 67]);
    assert.ok(downCodes.includes(67));
    assert.ok(downCodes.includes(37));
    assert.ok(downCodes.includes(40));
    assert.ok(downCodes.includes(33));
    assert.ok(downCodes.includes(34));
    assert.equal(vibrations, 1);
    assert.equal(changes.length, 1);
    assert.equal(changes[0].count, 1);
    assert.equal(changes[0].status[0].battery, 0.5);
    assert.equal(changes[0].status[0].charging, true);

    // Same connected device and pressed buttons do not refire events.
    const eventCount = keyEvents.length;
    intervalFn!();
    assert.equal(keyEvents.length, eventCount);
    assert.equal(changes.length, 1);
    assert.equal(vibrations, 1);

    // Change id triggers a status callback with missing battery metadata.
    pads = [makePad({ id: "Pad-2", battery: undefined })];
    changes = [];
    intervalFn!();
    assert.equal(changes.length, 1);
    assert.equal(changes[0].status[0].battery, null);
    assert.equal(changes[0].status[0].charging, null);

    // Releasing buttons fires keyup; callback errors are ignored.
    pads = [makePad({ buttons: Array.from({ length: 17 }, () => ({ pressed: false, value: 0 })), axes: [0, 0, 0, 0, 0, 0] })];
    gamepad.onGamepadChange = () => {
      throw new Error("listener");
    };
    intervalFn!();
    assert.ok(keyEvents.some((e) => e.type === "keyup" && e.keyCode === 67));
    assert.equal(vibrations, 1);

    // Changing the key map while enabled releases held keys.
    keyEvents.length = 0;
    pads = [makePad()];
    intervalFn!();
    assert.ok(keyEvents.some((e) => e.type === "keydown"));
    keyEvents.length = 0;
    gamepad.setKeyMap({ a: 90 }, {});
    assert.ok(keyEvents.some((e) => e.type === "keyup"));

    // Visibility hidden and window blur release held keys.
    keyEvents.length = 0;
    intervalFn!();
    keyEvents.length = 0;
    doc.hidden = true;
    for (const fn of docListeners.get("visibilitychange") || []) fn();
    assert.ok(keyEvents.some((e) => e.type === "keyup"));
    doc.hidden = false;
    intervalFn!();
    keyEvents.length = 0;
    for (const fn of winListeners.get("blur") || []) fn();
    assert.ok(keyEvents.some((e) => e.type === "keyup"));
    keyEvents.length = 0;
    intervalFn!();
    assert.equal(keyEvents.length, 0, "a blurred window is not polled back into pressed state");
    for (const fn of winListeners.get("focus") || []) fn();
    intervalFn!();

    // Navigator errors and disconnected pads are handled.
    throwPads = true;
    assert.doesNotThrow(() => intervalFn!());
    throwPads = false;
    pads = [null, { connected: false }];
    changes = [];
    gamepad.onGamepadChange = (count, status) => changes.push({ count, status });
    intervalFn!();
    assert.equal(changes.length, 1);
    assert.equal(changes[0].count, 0);
    assert.equal(timerDelay, 1000, "polls slowly while no gamepad is connected");

    pads = [makePad()];
    intervalFn!();
    assert.equal(timerDelay, 50, "polls quickly once a gamepad is connected");
    gamepad.setEnabled(false);
    assert.equal(intervalCleared, true);
    assert.equal(gamepad.getStatus().enabled, false);
    assert.equal((winListeners.get("blur") || []).length, 0);
    assert.equal((docListeners.get("visibilitychange") || []).length, 0);
    void fatalHandlers;
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDoc === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDoc;
    if (navDesc) Object.defineProperty(globalThis, "navigator", navDesc);
    else delete (globalThis as any).navigator;
  }
});

test("VirtualFS exists/stat use metadata without downloading asset content", () => {
  let contentLoads = 0;
  let metaCalls = 0;
  const vfs = new VirtualFS(
    "/rpg",
    "/rpg/www",
    [],
    () => {
      contentLoads++;
      return new Uint8Array([1, 2, 3]);
    },
    undefined,
    undefined,
    (rel) => {
      metaCalls++;
      if (rel === "img/hero.png") return { exists: true, dir: false, size: 12345 };
      if (rel === "data") return { exists: true, dir: true, size: 0 };
      return null;
    }
  );
  assert.equal(vfs.exists("/rpg/www/img/hero.png"), true);
  assert.equal(vfs.exists("/rpg/www/img/hero.png"), true);
  assert.equal(vfs.stat("/rpg/www/img/hero.png").size, 12345);
  assert.equal(vfs.stat("/rpg/www/img/hero.png").isFile(), true);
  assert.equal(vfs.isDirectory("/rpg/www/data"), true);
  assert.equal(vfs.exists("/rpg/www/missing.png"), false);
  assert.equal(vfs.exists("/rpg/www/missing.png"), false);
  assert.equal(contentLoads, 0, "probing assets must not download their content");
  assert.equal(metaCalls, 3, "metadata results should be cached");
  assert.equal(vfs.readFileBytes("/rpg/www/img/hero.png")?.length, 3);
  assert.equal(contentLoads, 1);
});

test("VirtualFS cross-root directory renames and symlink targets", () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const changed: string[] = [];
  vfs.onLocalChange = (name) => changed.push(name);

  vfs.writeFileBytes("/rpg/www/save/move/a.rpgsave", new Uint8Array([1, 2]));
  vfs.rename("/rpg/www/save/move", "/rpg/www/scratch/moved");
  assert.equal(vfs.exists("/rpg/www/save/move"), false);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/scratch/moved/a.rpgsave") || []), [1, 2]);
  assert.ok(changed.includes("move/a.rpgsave"));

  vfs.writeFileBytes("/rpg/www/scratch/src/b.rpgsave", new Uint8Array([3, 4]));
  vfs.rename("/rpg/www/scratch/src", "/rpg/www/save/dest");
  assert.equal(vfs.exists("/rpg/www/scratch/src"), false);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/dest/b.rpgsave") || []), [3, 4]);
  assert.ok(changed.includes("dest/b.rpgsave"));

  vfs.mkdir("/rpg/www/save/empty");
  vfs.rename("/rpg/www/save/empty", "/rpg/www/save/empty2");
  assert.equal(vfs.exists("/rpg/www/save/empty"), false);
  assert.equal(vfs.isDirectory("/rpg/www/save/empty2"), true);

  vfs.symlink("a.rpgsave", "/rpg/www/save/link");
  vfs.rename("/rpg/www/save/link", "/rpg/www/save/link2");
  assert.equal(vfs.isSymbolicLink("/rpg/www/save/link"), false);
  assert.equal(vfs.readlink("/rpg/www/save/link2"), "a.rpgsave");
});

test("PrefsStore recovers unsent local prefs and flushes keepalive on pagehide", async () => {
  const prevWindow = (globalThis as any).window;
  const prevDoc = (globalThis as any).document;
  const prevFetch = (globalThis as any).fetch;
  const prevLS = (globalThis as any).localStorage;
  const env = installPrefsEnv();
  const { store } = installPrefsStorage();
  (globalThis as any).window = env.win;
  (globalThis as any).document = env.doc;
  const calls: any[] = [];
  let mode = "offline";
  (globalThis as any).fetch = async (url: string, init?: any) => {
    const body = init?.body ? JSON.parse(init.body) : null;
    calls.push({ url, body, keepalive: !!init?.keepalive });
    if (mode === "offline") throw new Error("offline");
    return { ok: true, status: 200, json: async () => ({ version: 4 }) };
  };
  try {
    const store1 = new PrefsStore("/_rmo/api", { touch: "off" }, 2, {}, 0);
    store1.update({ touch: "on", layout: "left" });
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(store.get("__rmo_runtime_prefs_dirty__"), "1");

    // The page is closed before the failed request succeeds; pagehide sends a keepalive copy.
    env.fire("pagehide");
    assert.ok(calls.some((c) => c.keepalive && c.url === "/_rmo/api/prefs" && c.body.prefs.touch === "on"));

    // Next boot must not discard the still-pending local prefs in favor of the older cloud copy.
    mode = "ok";
    const before = calls.length;
    const recovered = new PrefsStore("/_rmo/api", { touch: "off" }, 2, {}, 0);
    assert.equal(recovered.prefs.touch, "on");
    assert.equal(recovered.prefs.layout, "left");
    await new Promise((r) => setTimeout(r, 0));
    assert.ok(calls.length > before);
    assert.equal(store.has("__rmo_runtime_prefs_dirty__"), false);
    assert.equal(recovered.version, 4);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDoc === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDoc;
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
    if (prevLS === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLS;
  }
});
