import test from "node:test";
import assert from "node:assert/strict";
import { defaultImageCacheLimits, installImageCache, prefetchManagedImage } from "../src/image_cache.ts";

class FakeBitmap {
  width: number;
  height = 1;
  error = false;
  ready = true;
  destroyed = false;
  constructor(width: number) {
    this.width = width;
  }
  isError() {
    return this.error;
  }
  isReady() {
    return this.ready;
  }
  destroy() {
    this.destroyed = true;
  }
}

function fakeManager(sizeByUrl: Record<string, number>) {
  function FakeImageManager(this: any) {
    this._cache = {};
    this._system = {};
    this.clearCalls = 0;
  }
  FakeImageManager.prototype.loadBitmapFromUrl = function (this: any, url: string) {
    const cache = url.includes("/system/") ? this._system : this._cache;
    if (!cache[url]) {
      cache[url] = new FakeBitmap(sizeByUrl[url] || 1);
    }
    return cache[url];
  };
  FakeImageManager.prototype.clear = function (this: any) {
    this.clearCalls++;
    const cache = this._cache;
    for (const key of Object.keys(cache)) cache[key].destroy();
    this._cache = {};
  };
  FakeImageManager.prototype.isReady = function (this: any) {
    for (const cache of [this._cache, this._system]) {
      for (const key of Object.keys(cache)) {
        const bitmap = cache[key];
        if (bitmap.isError()) throw new Error("load error");
        if (!bitmap.isReady()) return false;
      }
    }
    return true;
  };
  return { ImageManager: new (FakeImageManager as any)(), FakeImageManager };
}

test("defaultImageCacheLimits scales with device memory and data saver", () => {
  const desktop = defaultImageCacheLimits(8, false);
  const mid = defaultImageCacheLimits(4, false);
  const low = defaultImageCacheLimits(2, false);
  assert.ok(desktop.maxPixels > mid.maxPixels && mid.maxPixels > low.maxPixels);
  assert.ok(desktop.maxEntries > mid.maxEntries && mid.maxEntries > low.maxEntries);
  assert.ok(defaultImageCacheLimits(8, true).maxPixels < desktop.maxPixels);
});

test("clear retains recent ready bitmaps within the pixel budget and destroys evicted ones", () => {
  const { ImageManager } = fakeManager({ a: 1, b: 2, c: 2, "system/x": 5 });
  const win: any = { ImageManager, navigator: { deviceMemory: 8 } };
  installImageCache(win, { maxPixels: 4, maxEntries: 10 });

  const a = ImageManager.loadBitmapFromUrl("a");
  const b = ImageManager.loadBitmapFromUrl("b");
  const c = ImageManager.loadBitmapFromUrl("c");
  const system = ImageManager.loadBitmapFromUrl("img/system/x");

  ImageManager.clear();
  assert.equal(a.destroyed, true);
  assert.equal(b.destroyed, false);
  assert.equal(c.destroyed, false);
  assert.equal(system.destroyed, false);
  assert.deepEqual(Object.keys(ImageManager._cache).sort(), ["b", "c"]);
  assert.equal(ImageManager._system["img/system/x"], system);

  // Re-touching b makes c the least-recently-used entry once `a` returns.
  assert.equal(ImageManager.loadBitmapFromUrl("b"), b);
  const a2 = ImageManager.loadBitmapFromUrl("a");
  assert.notEqual(a2, a);
  ImageManager.clear();
  assert.equal(b.destroyed, false);
  assert.equal(a2.destroyed, false);
  assert.equal(c.destroyed, true);
  assert.deepEqual(Object.keys(ImageManager._cache).sort(), ["a", "b"]);
});

test("clear honors maxEntries and discards errored bitmaps", () => {
  const { ImageManager } = fakeManager({ a: 1, b: 1, bad: 1 });
  const win: any = { ImageManager };
  installImageCache(win, { maxPixels: 100, maxEntries: 2 });
  ImageManager.loadBitmapFromUrl("bad").error = true;
  ImageManager.loadBitmapFromUrl("a");
  ImageManager.loadBitmapFromUrl("b");
  ImageManager.clear();
  assert.deepEqual(Object.keys(ImageManager._cache).sort(), ["a", "b"]);
});

test("prefetched bitmaps survive clear, are reused, and failed prefetches do not poison isReady", () => {
  const { ImageManager } = fakeManager({ tile: 1, missing: 1 });
  const win: any = { ImageManager };
  installImageCache(win, { maxPixels: 100, maxEntries: 10 });

  assert.equal(prefetchManagedImage(win, "tile"), true);
  const prefetched = ImageManager._cache.tile;
  assert.ok(prefetched instanceof FakeBitmap);
  assert.equal(ImageManager.isReady(), true);
  ImageManager.clear();
  assert.equal(ImageManager._cache.tile, prefetched);
  assert.equal(prefetched.destroyed, false);
  // The game reuses the prefetched bitmap and marks it as wanted.
  assert.equal(ImageManager.loadBitmapFromUrl("tile"), prefetched);

  assert.equal(prefetchManagedImage(win, "missing"), true);
  const missing = ImageManager._cache.missing;
  missing.error = true;
  // Unused failed prefetch is dropped instead of making isReady() throw.
  assert.equal(ImageManager.isReady(), true);
  assert.equal(ImageManager._cache.missing, undefined);
  assert.equal(missing.destroyed, true);

  // Once the game actually requests the image, load errors surface normally.
  const wanted = ImageManager.loadBitmapFromUrl("missing");
  wanted.error = true;
  assert.throws(() => ImageManager.isReady(), /load error/);
});
