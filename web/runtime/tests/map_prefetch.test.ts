import test from "node:test";
import assert from "node:assert/strict";
import { installMapPrefetch, mapDataPath, mapDependencyPaths } from "../src/map_prefetch.ts";
import { installImageCache } from "../src/image_cache.ts";

test("mapDataPath pads three digits and rejects invalid ids", () => {
  assert.equal(mapDataPath(1), "data/Map001.json");
  assert.equal(mapDataPath(42), "data/Map042.json");
  assert.equal(mapDataPath(1234), "data/Map1234.json");
  assert.equal(mapDataPath(0), null);
  assert.equal(mapDataPath(-1), null);
  assert.equal(mapDataPath(Number.NaN), null);
});

test("mapDependencyPaths collects tileset, parallax and bgm paths without duplicates", () => {
  const tilesets = {
    7: { tilesetNames: ["A1", "A2", "", "A4", "A5", "B", "C", "D", "E"] },
  };
  const plan = mapDependencyPaths(
    {
      tilesetId: 7,
      parallaxName: "Clouds",
      bgm: { name: "Field", pan: 0, pitch: 100, volume: 80 },
    },
    tilesets,
    ".ogg"
  );
  assert.deepEqual(plan.images, [
    "img/tilesets/A1.png",
    "img/tilesets/A2.png",
    "img/tilesets/A4.png",
    "img/tilesets/A5.png",
    "img/tilesets/B.png",
    "img/tilesets/C.png",
    "img/tilesets/D.png",
    "img/tilesets/E.png",
    "img/parallaxes/Clouds.png",
  ]);
  assert.deepEqual(plan.audio, ["audio/bgm/Field.ogg"]);

  const noAudio = mapDependencyPaths({ tilesetId: 7, bgm: { name: "Field" } }, tilesets, "");
  assert.deepEqual(noAudio.audio, []);
  const empty = mapDependencyPaths({ tilesetId: 999 }, tilesets, ".m4a");
  assert.deepEqual(empty, { images: [], audio: [] });
});

test("installMapPrefetch warms the reserved target map during transfer", async () => {
  const fetched: string[] = [];
  const images: string[] = [];
  const audio: string[] = [];
  let originalCall: any = null;

  class FakeImage {
    decoding = "";
    set src(value: string) {
      images.push(value);
    }
  }
  class FakeAudio {
    preload = "";
    src = "";
    load() {
      audio.push(this.src);
    }
  }
  function FakeGamePlayer() {}
  FakeGamePlayer.prototype.reserveTransfer = function (this: any, mapId: number, x: number, y: number, d: number, fade: number) {
    originalCall = { self: this, mapId, x, y, d, fade };
    return "reserved";
  };

  const win: any = {
    Game_Player: FakeGamePlayer,
    $dataTilesets: { 2: { tilesetNames: ["A1", "", "", "", "", "B", "", "", ""] } },
    AudioManager: { audioFileExt: () => ".ogg" },
    Image: FakeImage,
    Audio: FakeAudio,
    fetch: (url: string) => {
      fetched.push(url);
      return Promise.resolve({
        ok: true,
        json: () =>
          Promise.resolve({
            tilesetId: 2,
            parallaxName: "Sky",
            bgm: { name: "Town" },
          }),
      });
    },
  };

  installMapPrefetch(win);
  const player = new FakeGamePlayer();
  const result = (player as any).reserveTransfer(12, 3, 4, 2, 0);
  assert.equal(result, "reserved");
  assert.deepEqual(originalCall, { self: player, mapId: 12, x: 3, y: 4, d: 2, fade: 0 });

  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(fetched, ["data/Map012.json"]);
  assert.deepEqual(images, ["img/tilesets/A1.png", "img/tilesets/B.png", "img/parallaxes/Sky.png"]);
  assert.deepEqual(audio, ["audio/bgm/Town.ogg"]);

  // A repeated reserve for the same map within the recent window does not
  // issue another prefetch, but the original game method still runs.
  originalCall = null;
  (player as any).reserveTransfer(12, 5, 6, 0, 2);
  assert.equal(originalCall.mapId, 12);
  assert.equal(fetched.length, 1);
});

test("installMapPrefetch pre-warms the start map once Scene_Title is ready", async () => {
  const fetched: string[] = [];
  const images: string[] = [];
  class FakeImage {
    decoding = "";
    set src(value: string) {
      images.push(value);
    }
  }
  function FakeGamePlayer() {}
  FakeGamePlayer.prototype.reserveTransfer = function (this: any, mapId: number) {
    return mapId;
  };
  class Scene_Title {
    isStarted() {
      return true;
    }
  }
  const win: any = {
    document: {},
    SceneManager: { _scene: new Scene_Title() },
    $dataSystem: { startMapId: 5 },
    $dataTilesets: { 2: { tilesetNames: ["A1"] } },
    AudioManager: { audioFileExt: () => ".ogg" },
    Game_Player: FakeGamePlayer,
    Image: FakeImage,
    fetch: (url: string) => {
      fetched.push(url);
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ tilesetId: 2 }) });
    },
    setTimeout: (fn: () => void) => {
      fn();
      return 1;
    },
  };
  installMapPrefetch(win);
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(fetched, ["data/Map005.json"]);
  assert.deepEqual(images, ["img/tilesets/A1.png"]);
});

test("installMapPrefetch skips plain image/audio prefetch for encrypted games", async () => {
  const fetched: string[] = [];
  const images: string[] = [];
  const audio: string[] = [];
  class FakeImage {
    set src(value: string) {
      images.push(value);
    }
  }
  class FakeAudio {
    src = "";
    load() {
      audio.push(this.src);
    }
  }
  function FakeGamePlayer() {}
  FakeGamePlayer.prototype.reserveTransfer = function (this: any, mapId: number) {
    return mapId;
  };
  const win: any = {
    Game_Player: FakeGamePlayer,
    $dataTilesets: { 2: { tilesetNames: ["A1"] } },
    Utils: { hasEncryptedImages: () => true, hasEncryptedAudio: () => true },
    AudioManager: { audioFileExt: () => ".ogg" },
    Image: FakeImage,
    Audio: FakeAudio,
    fetch: (url: string) => {
      fetched.push(url);
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ tilesetId: 2, bgm: { name: "Town" } }) });
    },
  };
  installMapPrefetch(win);
  (new FakeGamePlayer() as any).reserveTransfer(7, 0, 0, 0, 0);
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(fetched, ["data/Map007.json"]);
  assert.deepEqual(images, []);
  assert.deepEqual(audio, []);
});

test("mapDependencyPaths includes event character sheets from map pages", () => {
  const plan = mapDependencyPaths(
    {
      tilesetId: 1,
      events: [
        null,
        { pages: [{ image: { characterName: "Hero" } }, { image: { characterName: "Hero" } }] },
        { pages: [{ image: { characterName: "" } }, { image: { characterName: "!Door" } }] },
      ],
    },
    { 1: { tilesetNames: ["A1"] } },
    ".ogg"
  );
  assert.deepEqual(plan.images, ["img/tilesets/A1.png", "img/characters/Hero.png", "img/characters/!Door.png"]);
});

test("installMapPrefetch uses managed ImageManager prefetch when available", async () => {
  const loaded: string[] = [];
  const images: string[] = [];
  class FakeImage {
    set src(value: string) {
      images.push(value);
    }
  }
  function FakeGamePlayer() {}
  FakeGamePlayer.prototype.reserveTransfer = function (mapId: number) {
    return mapId;
  };
  function FakeImageManager() {}
  FakeImageManager.prototype.loadBitmapFromUrl = function (url: string) {
    loaded.push(url);
    return {};
  };
  FakeImageManager.prototype.clear = function () {};
  FakeImageManager.prototype.isReady = function () {
    return true;
  };
  const ImageManager = new FakeImageManager() as any;
  ImageManager._cache = {};
  ImageManager._system = {};
  const win: any = {
    Game_Player: FakeGamePlayer,
    $dataTilesets: { 2: { tilesetNames: ["A1"] } },
    Utils: { hasEncryptedImages: () => true, hasEncryptedAudio: () => true },
    ImageManager,
    Image: FakeImage,
    fetch: () =>
      Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ tilesetId: 2, events: [{ pages: [{ image: { characterName: "Hero" } }] }] }),
      }),
  };
  installImageCache(win);
  installMapPrefetch(win);
  (new FakeGamePlayer() as any).reserveTransfer(8, 0, 0, 0, 0);
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(loaded, ["img/tilesets/A1.png", "img/characters/Hero.png"]);
  assert.deepEqual(images, []);
});

test("installMapPrefetch refreshes a recent map when its managed bitmaps were evicted", async () => {
  const loaded: string[] = [];
  let fetches = 0;
  function FakeGamePlayer() {}
  FakeGamePlayer.prototype.reserveTransfer = function (mapId: number) {
    return mapId;
  };
  function FakeImageManager(this: any) {
    this._cache = {};
    this._system = {};
  }
  FakeImageManager.prototype.loadBitmapFromUrl = function (this: any, url: string) {
    loaded.push(url);
    if (!this._cache[url]) this._cache[url] = { width: 1, height: 1, isError: () => false, isReady: () => true, destroy() {} };
    return this._cache[url];
  };
  FakeImageManager.prototype.clear = function (this: any) {
    this._cache = {};
  };
  FakeImageManager.prototype.isReady = function () {
    return true;
  };
  const ImageManager = new (FakeImageManager as any)();
  const win: any = {
    Game_Player: FakeGamePlayer,
    $dataTilesets: { 2: { tilesetNames: ["A1"] } },
    ImageManager,
    fetch: () => {
      fetches++;
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ tilesetId: 2 }) });
    },
  };
  installImageCache(win);
  installMapPrefetch(win);
  (new FakeGamePlayer() as any).reserveTransfer(12, 0, 0, 0, 0);
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(fetches, 1);
  assert.deepEqual(loaded, ["img/tilesets/A1.png"]);

  // The same map is still recent, but its bitmap is gone (evicted by another
  // map), so the prefetch runs again and warms ImageManager.
  delete ImageManager._cache["img/tilesets/A1.png"];
  (new FakeGamePlayer() as any).reserveTransfer(12, 0, 0, 0, 0);
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(fetches, 2);
  assert.deepEqual(loaded, ["img/tilesets/A1.png", "img/tilesets/A1.png"]);
  assert.ok(ImageManager._cache["img/tilesets/A1.png"]);
});

test("mapDependencyPaths honors autoplay flags and includes BGS", () => {
  const tilesets = { 1: { tilesetNames: ["A1"] } };
  const plan = mapDependencyPaths(
    {
      tilesetId: 1,
      autoplayBgm: false,
      bgm: { name: "Ignored" },
      autoplayBgs: true,
      bgs: { name: "Rain" },
    },
    tilesets,
    ".ogg"
  );
  assert.deepEqual(plan.audio, ["audio/bgs/Rain.ogg"]);
});
