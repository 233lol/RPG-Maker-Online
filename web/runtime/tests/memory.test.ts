import test from "node:test";
import assert from "node:assert/strict";
import { VirtualFS } from "../src/vfs.ts";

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
