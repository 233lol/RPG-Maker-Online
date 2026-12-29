import test from "node:test";
import assert from "node:assert/strict";
import { mergeSaveThreeWay } from "../src/save_merge.ts";
import { Syncer } from "../src/sync.ts";
import { VirtualFS } from "../src/vfs.ts";

const enc = (s: string) => new TextEncoder().encode(s);
const dec = (b: Uint8Array | null) => (b ? new TextDecoder().decode(b) : null);

test("three-way merge combines multiple non-overlapping line hunks", () => {
  const base = enc("a\nb\nc\nd\ne\n");
  const local = enc("A\nb\nc\nd\nE\n");
  const server = enc("a\nb\nC\nd\ne\n");
  assert.equal(dec(mergeSaveThreeWay(base, local, server)), "A\nb\nC\nd\nE\n");
  // Identical changes on both sides are kept once.
  assert.equal(dec(mergeSaveThreeWay(base, local, local)), "A\nb\nc\nd\nE\n");
});

test("three-way merge detects overlapping line edits and merges JSON objects", () => {
  const base = enc("a\nb\nc\n");
  const local = enc("a\nLOCAL\nc\n");
  const server = enc("a\nSERVER\nc\n");
  assert.equal(mergeSaveThreeWay(base, local, server), null);

  const jb = enc('{"a":1,"b":2,"nested":{"x":1,"y":2}}');
  const jl = enc('{"a":9,"b":2,"nested":{"x":1,"y":2}}');
  const js = enc('{"a":1,"b":3,"nested":{"x":5,"y":2}}');
  const merged = JSON.parse(dec(mergeSaveThreeWay(jb, jl, js))!);
  assert.deepEqual(merged, { a: 9, b: 3, nested: { x: 5, y: 2 } });
  const jc = enc('{"a":5,"b":2,"nested":{"x":1,"y":2}}');
  assert.equal(mergeSaveThreeWay(jb, jl, jc), null);
});

test("syncer auto-merges multi-hunk conflicts without user action", async () => {
  let puts = 0;
  (globalThis as any).fetch = async (url: string, init: any) => {
    const method = init?.method || "GET";
    if (method === "PUT") {
      puts++;
      if (puts === 1) {
        return { ok: false, status: 409, json: async () => ({ version: 2, deleted: false }) } as any;
      }
      return { ok: true, status: 200, json: async () => ({ version: 3 }) } as any;
    }
    if (method === "GET" && url.endsWith("/multi.rpgsave")) {
      const body = enc("A\nb\nC\nd\ne\n");
      return {
        ok: true,
        status: 200,
        headers: { get: (k: string) => (k.toLowerCase() === "x-rmo-version" ? "2" : null) },
        arrayBuffer: async () => body.buffer,
      } as any;
    }
    return { ok: false, status: 404, json: async () => ({}) } as any;
  };
  const initial = [{ name: "multi.rpgsave", version: 1, bytes: enc("a\nb\nc\nd\ne\n") }];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  vfs.writeFileBytes("/rpg/www/save/multi.rpgsave", enc("A\nb\nc\nd\nE\n"));
  const merged: string[] = [];
  syncer.onAutoMerged = (n) => merged.push(n);
  await (syncer as any).run();
  assert.equal(syncer.snapshot().conflict, null);
  assert.deepEqual(merged, ["multi.rpgsave"]);
  assert.equal(dec(vfs.readFileBytes("/rpg/www/save/multi.rpgsave")), "A\nb\nC\nd\nE\n");
  assert.equal(puts, 2);
});

test("three-way merge rejects binary payloads and unsafe JSON numbers", () => {
  const bin = new Uint8Array([...enc("a\nb\n"), 0x80, 0xff]);
  const local = new Uint8Array([...enc("A\nb\n"), 0x80, 0xff]);
  const server = new Uint8Array([...enc("a\nb\nC\n"), 0x80, 0xff]);
  assert.equal(mergeSaveThreeWay(bin, local, server), null);

  const base = enc('{"id":1,"x":1}');
  const localNum = enc('{"id":9007199254740993,"x":1}');
  const serverNum = enc('{"id":1,"x":2}');
  assert.equal(mergeSaveThreeWay(base, localNum, serverNum), null);
});

test("JSON merge preserves own prototype-like keys and rejects scalar-to-object hybrids", () => {
  const base = enc('{"a":1,"__proto__":{"safe":true}}');
  const local = enc('{"a":1,"__proto__":{"safe":true},"constructor":{"v":1}}');
  const server = enc('{"a":1,"__proto__":{"safe":true},"toString":{"v":2}}');
  const out = mergeSaveThreeWay(base, local, server);
  assert.ok(out);
  const parsed = JSON.parse(dec(out)!);
  assert.equal(Object.getPrototypeOf(parsed), Object.prototype);
  assert.deepEqual(parsed.constructor, { v: 1 });
  assert.deepEqual(parsed.toString, { v: 2 });
  assert.equal(Object.getOwnPropertyDescriptor(parsed, "__proto__")?.value?.safe, true);

  const scalarBase = enc('{"v":1}');
  const objLocal = enc('{"v":{"a":1}}');
  const objServer = enc('{"v":{"b":2}}');
  assert.equal(mergeSaveThreeWay(scalarBase, objLocal, objServer), null);
});
