import test from "node:test";
import assert from "node:assert/strict";
import { planAssetPrefetch, prefetchAssetCache } from "../src/asset_prefetch.ts";
import { VirtualFS } from "../src/vfs.ts";

test("planAssetPrefetch selects common data/scripts and skips map json", () => {
  const paths = planAssetPrefetch({
    data: [
      { name: "System.json", dir: false },
      { name: "Map001.json", dir: false },
      { name: "MapInfos.json", dir: false },
      { name: "Quest.json", dir: false },
      { name: "note.txt", dir: false },
    ],
    js: [{ name: "plugins.js", dir: false }],
    "js/plugins": [{ name: "MyPlugin.js", dir: false }],
    "img/system": [{ name: "Window.png", dir: false }],
  });
  assert.ok(paths.includes("data/System.json"));
  assert.ok(paths.includes("data/Quest.json"));
  assert.ok(paths.includes("data/MapInfos.json"));
  assert.ok(!paths.includes("data/Map001.json"));
  assert.ok(paths.includes("js/plugins.js"));
  assert.ok(paths.includes("js/plugins/MyPlugin.js"));
  assert.ok(paths.includes("img/system/Window.png"));
  assert.ok(!paths.includes("data/note.txt"));
});

test("prefetchAssetCache fetches with bounded concurrency, budget and seeds VFS", async () => {
  let inFlight = 0;
  let peak = 0;
  let calls = 0;
  const fetchFn = (async (url: string) => {
    calls++;
    inFlight++;
    peak = Math.max(peak, inFlight);
    await new Promise((r) => setTimeout(r, 5));
    inFlight--;
    const name = decodeURIComponent(String(url).split("/").pop() || "");
    const body = name === "big.json" ? new Uint8Array(100) : new TextEncoder().encode(name);
    return new Response(body, { status: 200, headers: { "Content-Length": String(body.byteLength) } });
  }) as typeof fetch;
  const seeded: Record<string, number> = {};
  const res = await prefetchAssetCache({
    base: "/game",
    paths: ["a.json", "b.json", "big.json", "c.json", "d.json"],
    fetchFn,
    seed: (rel, bytes) => {
      seeded[rel] = bytes.byteLength;
    },
    concurrency: 2,
    maxTotalBytes: 60,
  });
  assert.ok(peak <= 2);
  assert.equal(res.failed, 0);
  assert.ok(res.loaded >= 2);
  assert.ok(res.bytes <= 60);
  assert.ok(calls >= 2);
  assert.ok(seeded["a.json"] > 0);

  // seedAsset lets the synchronous fs shim hit cache without XHR.
  let loaderCalls = 0;
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => {
    loaderCalls++;
    return null;
  });
  assert.equal(vfs.seedAsset("data/Quest.json", new TextEncoder().encode('{"a":1}')), true);
  const read = vfs.readFileBytes("/rpg/www/data/Quest.json");
  assert.ok(read && new TextDecoder().decode(read) === '{"a":1}');
  assert.equal(loaderCalls, 0);
});

test("prefetchAssetCache rejects traversal, deduplicates and enforces streaming limits", async () => {
  let calls = 0;
  const seeded = new Map<string, number>();
  const fetchFn = (async (url: string) => {
    calls++;
    const name = String(url).split("/").pop();
    if (name === "huge.json") {
      // No Content-Length: streaming limit must cancel before buffering it all.
      return new Response(new Uint8Array(100), { status: 200 });
    }
    return new Response(new TextEncoder().encode(name || "x"), { status: 200 });
  }) as typeof fetch;
  const res = await prefetchAssetCache({
    base: "/game",
    paths: ["a.json", "a.json", "../escape.json", "sub/../x.json", "huge.json"],
    fetchFn,
    seed: (rel, bytes) => seeded.set(rel, bytes.byteLength),
    maxFileBytes: 50,
    maxTotalBytes: 100,
  });
  assert.equal(calls, 2);
  assert.equal(res.loaded, 1);
  assert.equal(res.skipped, 3);
  assert.deepEqual([...seeded.keys()], ["a.json"]);
});
