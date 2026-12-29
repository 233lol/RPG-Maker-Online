import test from "node:test";
import assert from "node:assert/strict";
import { prefetchLazySaves } from "../src/save_prefetch.ts";
import { VirtualFS } from "../src/vfs.ts";

function response(bytes: Uint8Array, opts: { status?: number; version?: number } = {}): Response {
  const status = opts.status ?? 200;
  const body = status === 200 ? (bytes as unknown as BodyInit) : null;
  return new Response(body, {
    status,
    headers: {
      "Content-Length": String(bytes.byteLength),
      ...(opts.version ? { "X-RMO-Version": String(opts.version) } : {}),
    },
  });
}

test("prefetchLazySaves warms pending saves with bounded concurrency", async () => {
  const pending = new Set(["a.rpgsave", "b.rpgsave", "c.rpgsave"]);
  const stored = new Map<string, { bytes: Uint8Array; version: number | null }>();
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
    const bytes = new Uint8Array([name.charCodeAt(0), 1, 2]);
    return response(bytes, { version: 7 });
  }) as typeof fetch;
  const res = await prefetchLazySaves({
    apiBase: "/_rmo/api",
    names: ["a.rpgsave", "b.rpgsave", "c.rpgsave", "d.rpgsave"],
    fetchFn,
    isPending: (name) => pending.has(name),
    store: (name, bytes, version) => {
      if (!pending.has(name)) return false;
      pending.delete(name);
      stored.set(name, { bytes, version });
      return true;
    },
    concurrency: 2,
  });
  assert.equal(res.loaded, 3);
  assert.equal(res.skipped, 1);
  assert.equal(res.failed, 0);
  assert.equal(calls, 3);
  assert.ok(peak <= 2);
  assert.deepEqual(Array.from(stored.get("a.rpgsave")!.bytes), [97, 1, 2]);
  assert.equal(stored.get("b.rpgsave")!.version, 7);
});

test("prefetchLazySaves stops on 401 and respects size caps", async () => {
  let authExpired = 0;
  const res = await prefetchLazySaves({
    apiBase: "/api",
    names: ["a", "b"],
    fetchFn: (async () => response(new Uint8Array(0), { status: 401 })) as typeof fetch,
    isPending: () => true,
    store: () => true,
    concurrency: 1,
    onAuthExpired: () => authExpired++,
  });
  assert.equal(authExpired, 1);
  assert.equal(res.loaded, 0);

  const capped = await prefetchLazySaves({
    apiBase: "/api",
    names: ["big", "small"],
    fetchFn: (async (url: string) =>
      String(url).endsWith("big") ? response(new Uint8Array(100)) : response(new Uint8Array(4))) as typeof fetch,
    isPending: () => true,
    store: () => true,
    maxTotalBytes: 10,
  });
  assert.equal(capped.loaded, 1);
  assert.equal(capped.bytes, 4);
  assert.equal(capped.skipped, 1);
});

test("VirtualFS seedLazySave accepts prefetched bytes once and updates sync baseline", () => {
  const initial = [{ name: "lazy.rpgsave", version: 3 }];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const loaded: Array<{ name: string; version: number | null }> = [];
  vfs.onSaveLoaded = (name, _bytes, version) => loaded.push({ name, version });
  assert.equal(vfs.isLazySave("lazy.rpgsave"), true);
  assert.equal(vfs.seedLazySave("lazy.rpgsave", new Uint8Array([4, 5]), 9), true);
  assert.equal(vfs.isLazySave("lazy.rpgsave"), false);
  assert.equal(vfs.seedLazySave("lazy.rpgsave", new Uint8Array([6]), 10), false);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/lazy.rpgsave") || []), [4, 5]);
  assert.deepEqual(loaded, [{ name: "lazy.rpgsave", version: 9 }]);
});

test("prefetchLazySaves uses the full shared byte budget across files", async () => {
  const bytes = (n: number) => new Uint8Array(n);
  const res = await prefetchLazySaves({
    apiBase: "/api",
    names: ["a", "b"],
    fetchFn: (async () => response(bytes(5))) as typeof fetch,
    isPending: () => true,
    store: () => true,
    maxTotalBytes: 10,
    concurrency: 1,
  });
  assert.equal(res.loaded, 2);
  assert.equal(res.bytes, 10);
  assert.equal(res.skipped, 0);
});
