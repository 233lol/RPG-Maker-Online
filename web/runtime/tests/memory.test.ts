import test from "node:test";
import assert from "node:assert/strict";
import { VirtualFS, defaultAssetCacheLimits } from "../src/vfs.ts";

test("VirtualFS asset caches are bounded and report memory stats", () => {
  const assets: Record<string, Uint8Array> = {
    "img/a.png": new Uint8Array(16).fill(1),
    "img/b.png": new Uint8Array(16).fill(2),
    "img/c.png": new Uint8Array(16).fill(3),
  };
  let loads = 0;
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], (rel) => {
    loads++;
    return assets[rel] ?? null;
  });
  (vfs as any).assetCacheMaxEntries = 2;
  (vfs as any).assetCacheMaxBytes = 64;

  const a = vfs.readFileBytes("/rpg/www/img/a.png");
  assert.ok(a);
  assert.ok(vfs.readFileBytes("/rpg/www/img/a.png"));
  assert.equal(loads, 1, "second read should hit the asset cache");

  vfs.readFileBytes("/rpg/www/img/b.png");
  vfs.readFileBytes("/rpg/www/img/c.png");
  let stats = vfs.memoryStats();
  assert.equal(stats.assetEntries, 2);
  assert.equal(stats.assetBytes, 32);
  // a was least recently used and should have been evicted.
  vfs.readFileBytes("/rpg/www/img/a.png");
  assert.equal(loads, 4, "evicted asset should be fetched again");

  const missing = vfs.readFileBytes("/rpg/www/img/missing.png");
  assert.equal(missing, null);
  stats = vfs.memoryStats();
  assert.equal(stats.missingAssets, 1);
  assert.equal(typeof stats.scratchEntries, "number");
});

test("VirtualFS symlinks, modes, mtimes and lstat", () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const events: string[] = [];
  vfs.onPathChange = (p, kind) => events.push(`${kind}:${p}`);
  vfs.writeFileBytes("/rpg/www/save/a.txt", new Uint8Array([1, 2]));
  vfs.symlink("a.txt", "/rpg/www/save/link");
  assert.equal(vfs.isSymbolicLink("/rpg/www/save/link"), true);
  assert.equal(vfs.isSymbolicLink("/rpg/www/save/a.txt"), false);
  assert.equal(vfs.readlink("/rpg/www/save/link"), "a.txt");
  assert.throws(() => vfs.readlink("/rpg/www/save/a.txt"), /EINVAL/);
  assert.equal(vfs.lstat("/rpg/www/save/link").isSymbolicLink(), true);
  assert.equal(vfs.lstat("/rpg/www/save/a.txt").isFile(), true);
  assert.equal(vfs.lstat("/rpg/www/save/link").size, "a.txt".length);
  assert.equal(vfs.stat("/rpg/www/save/link").size, 2);
  // Existing targets are rejected.
  assert.throws(() => vfs.symlink("b", "/rpg/www/save/a.txt"), /EEXIST/);
  vfs.symlink("a.txt", "/rpg/www/save/link2");
  assert.throws(() => vfs.symlink("b", "/rpg/www/save/link2"), /EEXIST/);
  // Symlink loops are detected.
  vfs.symlink("/rpg/www/save/loopB", "/rpg/www/save/loopA");
  vfs.symlink("/rpg/www/save/loopA", "/rpg/www/save/loopB");
  assert.throws(() => vfs.stat("/rpg/www/save/loopA"), /ELOOP/);

  vfs.chmod("/rpg/www/save/a.txt", 0o751);
  assert.equal(vfs.stat("/rpg/www/save/a.txt").mode & 0o7777, 0o751);
  assert.throws(() => vfs.chmod("/rpg/www/save/missing", 0o600), /ENOENT/);
  vfs.setMtime("/rpg/www/save/a.txt", 123456);
  assert.equal(vfs.stat("/rpg/www/save/a.txt").mtimeMs, 123456);
  vfs.setMtime("/rpg/www/save/a.txt", Number.NaN);
  assert.equal(vfs.stat("/rpg/www/save/a.txt").mtimeMs, 123456);
  assert.throws(() => vfs.setMtime("/rpg/www/save/missing", 1), /ENOENT/);
  assert.ok(events.includes("rename:/rpg/www/save/link"));
});

test("VirtualFS save mutations, lazy saves, renames and unlink warnings", () => {
  const warnings: string[] = [];
  const loaded: string[] = [];
  const changes: string[] = [];
  const initial = [
    { name: "lazy.rpgsave", version: 2 },
    { name: "loaded.rpgsave", version: 1, bytes: new Uint8Array([1]) },
  ];
  let failLoader = false;
  const vfs = new VirtualFS(
    "/rpg",
    "/rpg/www",
    initial as any,
    (rel) => (rel === "img/a.png" ? new Uint8Array([9, 9]) : null),
    undefined,
    (name) => {
      if (failLoader) throw new Error("loader fail");
      if (name !== "lazy.rpgsave") return null;
      return { bytes: new Uint8Array([4, 5]), version: 2 };
    }
  );
  vfs.onWarn = (m) => warnings.push(m);
  vfs.onSaveLoaded = (name) => loaded.push(name);
  vfs.onLocalChange = (name) => changes.push(name);
  assert.equal(vfs.isLazySave("lazy.rpgsave"), true);
  assert.equal(vfs.readFileBytes("/rpg/www/save/lazy.rpgsave")![0], 4);
  assert.deepEqual(loaded, ["lazy.rpgsave"]);
  assert.equal(vfs.isLazySave("lazy.rpgsave"), false);
  // Missing lazy file returns null when loader fails or returns nothing.
  vfs.restoreLazySave("lazy2.rpgsave", 1);
  failLoader = true;
  assert.equal(vfs.readFileBytes("/rpg/www/save/lazy2.rpgsave"), null);
  failLoader = false;
  vfs.restoreLazySave("loaded.rpgsave", 1);
  assert.equal(vfs.isLazySave("loaded.rpgsave"), true);
  vfs.writeFileBytes("/rpg/www/save/loaded.rpgsave", new Uint8Array([3]));
  assert.equal(vfs.isLazySave("loaded.rpgsave"), false);

  // Nested save paths are stored as synced file names.
  vfs.writeFileBytes("/rpg/www/save/sub/nested.rpgsave", new Uint8Array([7]));
  vfs.writeFileBytes("/rpg/www/save/sub/nested.rpgsave", new Uint8Array([8]));
  assert.equal(vfs.isDirectory("/rpg/www/save/sub"), true);
  assert.equal(vfs.readdir("/rpg/www/save/sub")[0], "nested.rpgsave");
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/sub/nested.rpgsave")!), [8]);

  // appendFileBytes handles existing and missing files.
  vfs.appendFileBytes("/rpg/www/save/app.rpgsave", new Uint8Array([1]));
  vfs.appendFileBytes("/rpg/www/save/app.rpgsave", new Uint8Array([2]));
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/app.rpgsave")!), [1, 2]);

  // setLocalFile/deleteLocalFile bypass onLocalChange.
  vfs.setLocalFile("remote.rpgsave", new Uint8Array([5]));
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/remote.rpgsave")!), [5]);
  vfs.deleteLocalFile("remote.rpgsave");
  assert.equal(vfs.readFileBytes("/rpg/www/save/remote.rpgsave"), null);

  // Save file rename and directory rename.
  vfs.writeFileBytes("/rpg/www/save/old.rpgsave", new Uint8Array([1]));
  vfs.rename("/rpg/www/save/old.rpgsave", "/rpg/www/save/new.rpgsave");
  assert.equal(vfs.readFileBytes("/rpg/www/save/old.rpgsave"), null);
  assert.equal(vfs.readFileBytes("/rpg/www/save/new.rpgsave")![0], 1);
  vfs.writeFileBytes("/rpg/www/save/dir/a.rpgsave", new Uint8Array([1]));
  vfs.rename("/rpg/www/save/dir", "/rpg/www/save/dir2");
  assert.equal(vfs.readFileBytes("/rpg/www/save/dir2/a.rpgsave")![0], 1);
  assert.equal(vfs.readFileBytes("/rpg/www/save/dir/a.rpgsave"), null);

  // Rename same path, missing file, symlink rename and overwrite.
  vfs.rename("/rpg/www/save/new.rpgsave", "/rpg/www/save/new.rpgsave");
  assert.throws(() => vfs.rename("/rpg/www/save/nope.rpgsave", "/rpg/www/save/other.rpgsave"), /ENOENT/);
  assert.throws(() => vfs.rename("/rpg/www/save/nope.rpgsave", "/rpg/www/save/nope.rpgsave"), /ENOENT/);
  vfs.symlink("new.rpgsave", "/rpg/www/save/sl");
  vfs.writeFileBytes("/rpg/www/save/target2.rpgsave", new Uint8Array([2]));
  vfs.rename("/rpg/www/save/sl", "/rpg/www/save/target2.rpgsave");
  assert.equal(vfs.isSymbolicLink("/rpg/www/save/target2.rpgsave"), true);

  // Read-only asset unlink is blocked; missing unlink errors.
  vfs.unlink("/rpg/www/img/a.png");
  assert.ok(warnings.some((w) => w.includes("Blocked unlink")));
  assert.equal(vfs.readFileBytes("/rpg/www/img/a.png")![0], 9);
  assert.throws(() => vfs.unlink("/rpg/www/save/missing.rpgsave"), /ENOENT/);
  // Symlink unlink removes only the link.
  vfs.symlink("new.rpgsave", "/rpg/www/save/sl2");
  vfs.unlink("/rpg/www/save/sl2");
  assert.equal(vfs.isSymbolicLink("/rpg/www/save/sl2"), false);

  // Copy file and failure.
  vfs.copyFile("/rpg/www/save/new.rpgsave", "/rpg/www/save/copy.rpgsave");
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/copy.rpgsave")!), [1]);
  assert.throws(() => vfs.copyFile("/rpg/www/save/missing.rpgsave", "/rpg/www/save/x.rpgsave"), /ENOENT/);
});

test("VirtualFS directories, rm, errors and scratch cleanup", () => {
  const vfs = new VirtualFS(
    "/rpg",
    "/rpg/www",
    [],
    (rel) => (rel === "img/a.png" ? new Uint8Array([1]) : null),
    (rel) => {
      if (rel === "")
        return [
          { name: "img", dir: true },
          { name: "data", dir: false },
        ];
      if (rel === "img") return [{ name: "a.png", dir: false }];
      if (rel === "bad") throw new Error("dir fail");
      return null;
    }
  );
  words: {
    void 0;
    break words;
  }
  vfs.onPathChange = () => {};
  assert.equal(vfs.exists("/"), true);
  assert.equal(vfs.exists("/rpg"), true);
  assert.equal(vfs.exists("/rpg/www/img"), true);
  assert.equal(vfs.exists("/rpg/www/missing"), false);
  assert.equal(vfs.isDirectory("/rpg/www/img"), true);
  assert.equal(vfs.isDirectory("/rpg/www/img/a.png"), false);
  assert.throws(() => vfs.stat("/rpg/www/missing"), /ENOENT/);
  assert.throws(() => vfs.readdir("/rpg/www/missing"), /ENOENT/);
  assert.throws(() => vfs.readdir("/rpg/www/img/a.png"), /ENOTDIR/);
  const rootEntries = vfs.readdir("/rpg/www");
  assert.ok(rootEntries.includes("img") && rootEntries.includes("data"));
  const seeded = new VirtualFS(
    "/rpg",
    "/rpg/www",
    [],
    () => null,
    (rel) => (rel === "" ? [{ name: "seeded", dir: true }] : null)
  );
  seeded.seedAssetDir("seeded", [{ name: "x", dir: false }]);
  seeded.seedAssetDir("seeded", [{ name: "y", dir: false }]);
  assert.deepEqual(seeded.readdir("/rpg/www/seeded"), ["x"]);

  vfs.mkdir("/rpg/www/scratch");
  vfs.mkdir("/rpg/www/scratch/sub");
  vfs.mkdir("/rpg/www/scratch/sub");
  assert.equal(vfs.isDirectory("/rpg/www/scratch"), true);
  assert.equal(vfs.isDirectory("/rpg/www/scratch/sub"), true);
  vfs.writeFileBytes("/rpg/www/scratch/file.txt", new Uint8Array([1]));
  assert.throws(() => vfs.mkdir("/rpg/www/scratch/file.txt"), /EEXIST/);
  assert.throws(() => vfs.rmdir("/rpg"), /EPERM/);
  assert.throws(() => vfs.rm("/rpg/www/save"), /EPERM/);
  assert.throws(() => vfs.rm("/rpg/www/scratch", false), /ENOTEMPTY/);
  vfs.rm("/rpg/www/scratch", true);
  assert.equal(vfs.exists("/rpg/www/scratch"), false);
  vfs.mkdir("/rpg/www/rmdir");
  vfs.rmdir("/rpg/www/rmdir");
  assert.equal(vfs.exists("/rpg/www/rmdir"), false);
  assert.throws(() => vfs.rmdir("/rpg/www/rmdir"), /ENOENT/);
  vfs.rm("/rpg/www/missing", false, true);
  assert.throws(() => vfs.rm("/rpg/www/missing"), /ENOENT/);
  // rm symlink and save root files.
  vfs.symlink("x", "/rpg/www/save/sl");
  vfs.rm("/rpg/www/save/sl");
  assert.equal(vfs.isSymbolicLink("/rpg/www/save/sl"), false);
  vfs.writeFileBytes("/rpg/www/save/tree/a.rpgsave", new Uint8Array([1]));
  vfs.rm("/rpg/www/save/tree", true);
  assert.equal(vfs.exists("/rpg/www/save/tree/a.rpgsave"), false);

  // stat/dir edge: rename directory into new path.
  vfs.mkdir("/rpg/www/fromdir");
  vfs.rename("/rpg/www/fromdir", "/rpg/www/todir");
  assert.equal(vfs.isDirectory("/rpg/www/todir"), true);
  // Scratch file rename and unlink.
  vfs.writeFileBytes("/rpg/www/scratch2/x.txt", new Uint8Array([2]));
  vfs.rename("/rpg/www/scratch2/x.txt", "/rpg/www/scratch2/y.txt");
  assert.equal(vfs.readFileBytes("/rpg/www/scratch2/y.txt")![0], 2);
  vfs.unlink("/rpg/www/scratch2/y.txt");
  assert.equal(vfs.exists("/rpg/www/scratch2/y.txt"), false);
  assert.equal(vfs.isSaveDir("/rpg/www/save"), true);
  assert.equal(vfs.isSaveDir("/rpg/www"), false);
  assert.equal(vfs.saveNameOf("/rpg/www/save/"), null);
  assert.equal(vfs.saveNameOf("/rpg/www/save/a"), "a");
  vfs.clearScratch();
  assert.equal(vfs.exists("/rpg/www/scratch2/x.txt"), false);
  const stats = vfs.memoryStats();
  assert.equal(typeof stats.assetDirEntries, "number");
  assert.equal(typeof stats.missingDirs, "number");
  assert.equal(typeof stats.lazySaves, "number");
});

test("VirtualFS persists cheat-settings and survives storage failures", () => {
  const prevLocal = (globalThis as any).localStorage;
  const map = new Map<string, string>();
  let failSet = false;
  const mock = {
    get length() {
      return map.size;
    },
    key(i: number) {
      return Array.from(map.keys())[i] ?? null;
    },
    getItem(k: string) {
      return map.get(k) ?? null;
    },
    setItem(k: string, v: string) {
      if (failSet) {
        const err: any = new Error("quota");
        err.name = "QuotaExceededError";
        throw err;
      }
      map.set(k, String(v));
    },
    removeItem(k: string) {
      map.delete(k);
    },
    clear() {
      map.clear();
    },
  };
  (globalThis as any).localStorage = mock;
  try {
    map.set("__rmo_cheat_settings_v1__:bad%2F..", "AQ==");
    map.set("__rmo_cheat_settings_v1__:saved.json", Buffer.from("hello").toString("base64"));
    map.set("__rmo_cheat_settings_v1__:nocontent.json", "");
    const warnings: string[] = [];
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    vfs.onWarn = (m) => warnings.push(m);
    assert.equal(vfs.readFileString("/rpg/www/cheat-settings/saved.json"), "hello");
    assert.equal(vfs.readFileBytes("/rpg/www/cheat-settings/nocontent.json"), null);
    vfs.writeFileBytes("/rpg/www/cheat-settings/new.json", new Uint8Array([1, 2]));
    assert.ok(map.has("__rmo_cheat_settings_v1__:new.json"));
    assert.throws(() => vfs.rmdir("/rpg/www/cheat-settings"), /ENOTEMPTY/);
    vfs.rm("/rpg/www/cheat-settings", true);
    assert.equal(map.has("__rmo_cheat_settings_v1__:saved.json"), false);
    failSet = true;
    vfs.writeFileBytes("/rpg/www/cheat-settings/fail.json", new Uint8Array([3]));
    vfs.writeFileBytes("/rpg/www/cheat-settings/fail2.json", new Uint8Array([4]));
    assert.equal(warnings.filter((w) => w.includes("cheat-settings")).length, 1);
    // Malformed percent-encoded keys are ignored during tree removal.
    vfs.mkdir("/rpg/www/cheat-settings");
    map.set("__rmo_cheat_settings_v1__:%E0%A4%A", "AQ==");
    vfs.rm("/rpg/www/cheat-settings", true);
    assert.equal(map.has("__rmo_cheat_settings_v1__:%E0%A4%A"), true);
  } finally {
    if (prevLocal === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLocal;
  }
  // Loading with a throwing localStorage should not throw.
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    get() {
      throw new Error("blocked");
    },
  });
  try {
    assert.doesNotThrow(() => new VirtualFS("/rpg", "/rpg/www", [], () => null));
  } finally {
    delete (globalThis as any).localStorage;
  }
});

test("VirtualFS cache limits and directory loader failures", () => {
  let dirCalls = 0;
  let assetCalls = 0;
  const vfs = new VirtualFS(
    "/rpg",
    "/rpg/www",
    [],
    (rel) => {
      assetCalls++;
      return rel.startsWith("img/") ? new Uint8Array(8).fill(assetCalls) : null;
    },
    (rel) => {
      dirCalls++;
      if (rel === "")
        return [
          { name: "dir", dir: true },
          { name: "err", dir: true },
        ];
      if (rel === "err") throw new Error("boom");
      if (rel === "dir") return [{ name: "x.png", dir: false }];
      return null;
    }
  );
  (vfs as any).assetCacheMaxEntries = 1;
  (vfs as any).assetDirMaxEntries = 2;
  vfs.readFileBytes("/rpg/www/img/a.png");
  vfs.readFileBytes("/rpg/www/img/b.png");
  assert.equal(vfs.memoryStats().assetEntries, 1);
  vfs.readFileBytes("/rpg/www/img/a.png");
  assert.equal(assetCalls, 3);
  // Oversized assets are not cached.
  (vfs as any).assetCacheMaxBytes = 4;
  assert.ok(vfs.readFileBytes("/rpg/www/img/c.png"));
  assert.equal(vfs.memoryStats().assetEntries, 1);
  // Missing assets and directories are remembered.
  vfs.readdir("/rpg/www/dir");
  const dirCallsAfterFirst = dirCalls;
  vfs.readdir("/rpg/www/dir");
  assert.equal(dirCalls, dirCallsAfterFirst);
  assert.deepEqual(vfs.readdir("/rpg/www/err"), []);
  assert.equal(vfs.isDirectory("/rpg/www/missing-dir"), false);
  // Missing cache caps clear themselves.
  (vfs as any).missingMaxEntries = 2;
  vfs.readFileBytes("/rpg/www/missing/a");
  vfs.readFileBytes("/rpg/www/missing/b");
  vfs.readFileBytes("/rpg/www/missing/c");
  assert.ok(vfs.memoryStats().missingAssets <= 2);
  // Asset loader exceptions become misses.
  const errVfs = new VirtualFS("/rpg", "/rpg/www", [], () => {
    throw new Error("loader");
  });
  assert.equal(errVfs.readFileBytes("/rpg/www/x.png"), null);
  assert.equal(errVfs.memoryStats().missingAssets, 1);
  // Empty webroot relative path handling.
  assert.equal(vfs.readFileBytes("/rpg/www"), null);
  assert.equal(vfs.isDirectory("/rpg/www"), true);
});

test("asset cache limits adapt to low-memory devices and data-saver mode", () => {
  assert.deepEqual(defaultAssetCacheLimits(undefined, false), { maxBytes: 32 * 1024 * 1024, maxEntries: 1024 });
  assert.deepEqual(defaultAssetCacheLimits(8, false), { maxBytes: 32 * 1024 * 1024, maxEntries: 1024 });
  assert.deepEqual(defaultAssetCacheLimits(4, false), { maxBytes: 16 * 1024 * 1024, maxEntries: 512 });
  assert.deepEqual(defaultAssetCacheLimits(2, false), { maxBytes: 8 * 1024 * 1024, maxEntries: 256 });
  assert.deepEqual(defaultAssetCacheLimits(2, true), { maxBytes: 4 * 1024 * 1024, maxEntries: 128 });
  assert.deepEqual(defaultAssetCacheLimits(undefined, true), { maxBytes: 16 * 1024 * 1024, maxEntries: 512 });
});
