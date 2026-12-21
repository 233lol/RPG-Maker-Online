import test from "node:test";
import assert from "node:assert/strict";
import { Syncer } from "../src/sync.ts";
import { VirtualFS } from "../src/vfs.ts";

function installLocalStorage() {
  const store = new Map<string, string>();
  const mock = {
    get length() {
      return store.size;
    },
    key(i: number) {
      return Array.from(store.keys())[i] ?? null;
    },
    getItem(k: string) {
      return store.has(k) ? store.get(k)! : null;
    },
    setItem(k: string, v: string) {
      store.set(k, String(v));
    },
    removeItem(k: string) {
      store.delete(k);
    },
    clear() {
      store.clear();
    },
  };
  (globalThis as any).localStorage = mock;
  return store;
}

test("discardPending removes journaled save changes", async () => {
  const store = installLocalStorage();
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  vfs.writeFileBytes("/rpg/www/save/file1.rpgsave", new Uint8Array([1, 2, 3]));
  (syncer as any).writeJournal("file1.rpgsave");
  assert.equal(store.size, 1);
  assert.ok(Array.from(store.keys())[0].startsWith("__rmo_journal_v1__:"));
  await syncer.discardPending();
  assert.equal(store.size, 0);
});
