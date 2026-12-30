import test from "node:test";
import assert from "node:assert/strict";
import { Syncer } from "../src/sync.ts";
import { VirtualFS } from "../src/vfs.ts";
import nodeZlib from "node:zlib";
import { installFakeIndexedDB, tick } from "./sync_helpers.ts";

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

function fakeResponse(status: number, body: any = {}, headers: Record<string, string> = {}) {
  return {
    status,
    ok: status >= 200 && status < 300,
    headers: { get: (name: string) => headers[name] ?? headers[name.toLowerCase()] ?? null },
    json: async () => body,
    arrayBuffer: async () => {
      if (body instanceof Uint8Array) return body.slice().buffer;
      return new ArrayBuffer(0);
    },
  };
}

test("permanent 4xx sync errors stop retrying and surface the server message", async () => {
  const calls: string[] = [];
  (globalThis as any).fetch = async (url: string) => {
    calls.push(url);
    return fakeResponse(413, { error: "quota exceeded" });
  };
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  vfs.writeFileBytes("/rpg/www/save/file1.rpgsave", new Uint8Array([1]));
  await (syncer as any).run();
  const snap = syncer.snapshot();
  assert.equal(snap.state, "error");
  assert.match(snap.message, /quota exceeded/);
  assert.equal(calls.length, 1);
  assert.equal((syncer as any).timer, null);
});

test("a conflict on one file does not block syncing other saves", async () => {
  const calls: string[] = [];
  let conflictOnce = true;
  (globalThis as any).fetch = async (url: string) => {
    calls.push(url);
    if (url.endsWith("/a.rpgsave") && conflictOnce) {
      conflictOnce = false;
      return fakeResponse(409, { version: 2, deleted: false });
    }
    return fakeResponse(200, { version: 1 });
  };
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  vfs.writeFileBytes("/rpg/www/save/a.rpgsave", new Uint8Array([1]));
  vfs.writeFileBytes("/rpg/www/save/b.rpgsave", new Uint8Array([2]));
  await (syncer as any).run();
  let snap = syncer.snapshot();
  assert.equal(calls.length, 2);
  assert.equal(snap.state, "conflict");
  assert.equal(snap.conflict?.name, "a.rpgsave");
  assert.equal(snap.conflictCount, 1);
  assert.equal(snap.pending, 0);
  syncer.resolveOverwrite();
  await syncer.waitIdle(1000);
  snap = syncer.snapshot();
  assert.equal(snap.state, "synced");
  assert.equal(snap.conflict, null);
  assert.equal(calls.length, 3);
});

test("sync requests time out instead of hanging forever", async () => {
  (globalThis as any).fetch = async (_url: string, init: any) =>
    await new Promise((_resolve, reject) => {
      init?.signal?.addEventListener("abort", () => reject(new Error("aborted")));
    });
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  (syncer as any).requestTimeoutMs = 20;
  vfs.writeFileBytes("/rpg/www/save/file1.rpgsave", new Uint8Array([1]));
  await (syncer as any).run();
  const snap = syncer.snapshot();
  assert.equal(snap.state, "error");
  assert.match(snap.message, /timed out|超时/);
  if ((syncer as any).timer !== null) clearTimeout((syncer as any).timer);
});

test("syncNow triggers an immediate sync pass", async () => {
  let calls = 0;
  (globalThis as any).fetch = async () => {
    calls++;
    return fakeResponse(200, { version: 1 });
  };
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  vfs.writeFileBytes("/rpg/www/save/file1.rpgsave", new Uint8Array([1, 2, 3]));
  assert.equal(syncer.snapshot().pendingBytes, 3);
  assert.deepEqual(syncer.snapshot().pendingNames, ["file1.rpgsave"]);
  syncer.syncNow();
  assert.equal(await syncer.waitIdle(1000), true);
  assert.equal(calls, 1);
  assert.equal(syncer.snapshot().state, "synced");
  assert.equal(syncer.snapshot().pendingBytes, 0);
  assert.ok(syncer.snapshot().lastSyncedAt > 0);
});

test("pullRemote updates unchanged files from the cloud and skips local edits", async () => {
  const calls: string[] = [];
  (globalThis as any).fetch = async (url: string, init: any) => {
    calls.push(`${init?.method || "GET"} ${url}`);
    if (url.endsWith("/files")) {
      return fakeResponse(200, {
        files: [
          { name: "a.rpgsave", version: 2, deleted: false },
          { name: "b.rpgsave", version: 2, deleted: false },
          { name: "c.rpgsave", version: 2, deleted: false },
          { name: "new.rpgsave", version: 1, deleted: false },
        ],
      });
    }
    if (url.endsWith("/a.rpgsave")) return fakeResponse(200, new Uint8Array([2]), { "X-RMO-Version": "2" });
    if (url.endsWith("/c.rpgsave")) return fakeResponse(200, new Uint8Array([5]), { "X-RMO-Version": "2" });
    if (url.endsWith("/new.rpgsave")) return fakeResponse(200, new Uint8Array([3]), { "X-RMO-Version": "1" });
    return fakeResponse(404, {});
  };
  const initial = [
    { name: "a.rpgsave", version: 1, bytes: new Uint8Array([1]) },
    { name: "b.rpgsave", version: 1, bytes: new Uint8Array([1]) },
    { name: "c.rpgsave", version: 1, bytes: new Uint8Array([1]) },
  ];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  const remoteChanged: string[][] = [];
  syncer.onRemoteFilesChanged = (names) => remoteChanged.push(names);
  // b has a pending local edit and must not be overwritten by the pull.
  vfs.writeFileBytes("/rpg/www/save/b.rpgsave", new Uint8Array([9]));
  await syncer.pullRemote();
  assert.deepEqual(remoteChanged, [["a.rpgsave", "c.rpgsave", "new.rpgsave"]]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/a.rpgsave") || []), [2]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/b.rpgsave") || []), [9]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/c.rpgsave") || []), [5]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/new.rpgsave") || []), [3]);
  assert.equal(syncer.snapshot().pending, 1);
  assert.equal(calls.filter((c) => /^(PUT|DELETE)/.test(c)).length, 0);
});

test("pullRemote removes files deleted remotely", async () => {
  (globalThis as any).fetch = async (url: string) => {
    if (url.endsWith("/files")) {
      return fakeResponse(200, { files: [{ name: "a.rpgsave", version: 2, deleted: true }] });
    }
    return fakeResponse(404, {});
  };
  const initial = [{ name: "a.rpgsave", version: 1, bytes: new Uint8Array([1]) }];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  await syncer.pullRemote();
  assert.equal(vfs.readFileBytes("/rpg/www/save/a.rpgsave"), null);
  assert.equal(syncer.snapshot().pending, 0);
});

test("BroadcastChannel peers pull saves uploaded by another tab", async () => {
  const instances: any[] = [];
  class FakeBroadcastChannel {
    onmessage: ((ev: any) => void) | null = null;
    constructor(public name: string) {
      instances.push(this);
    }
    postMessage(data: any) {
      for (const inst of instances) {
        if (inst !== this) queueMicrotask(() => inst.onmessage?.({ data }));
      }
    }
  }
  const prevBC = (globalThis as any).BroadcastChannel;
  (globalThis as any).BroadcastChannel = FakeBroadcastChannel;
  try {
    (globalThis as any).fetch = async (url: string, init: any) => {
      const method = init?.method || "GET";
      if (method === "PUT") return fakeResponse(200, { version: 2 });
      if (url.endsWith("/files")) {
        return fakeResponse(200, { files: [{ name: "a.rpgsave", version: 2, deleted: false }] });
      }
      if (url.endsWith("/a.rpgsave")) return fakeResponse(200, new Uint8Array([7]), { "X-RMO-Version": "2" });
      return fakeResponse(404, {});
    };
    const boot = { apiBase: "/_rmo/api", game: { key: "game1" }, user: { id: 1 } };
    const vfsA = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const vfsB = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncerA = new Syncer(boot, vfsA, [], []);
    const syncerB = new Syncer(boot, vfsB, [], []);
    vfsA.writeFileBytes("/rpg/www/save/a.rpgsave", new Uint8Array([7]));
    syncerA.syncNow();
    assert.equal(await syncerA.waitIdle(1000), true);
    await new Promise((r) => setTimeout(r, 30));
    assert.deepEqual(Array.from(vfsB.readFileBytes("/rpg/www/save/a.rpgsave") || []), [7]);
    assert.equal(syncerB.snapshot().pending, 0);
  } finally {
    if (prevBC === undefined) delete (globalThis as any).BroadcastChannel;
    else (globalThis as any).BroadcastChannel = prevBC;
  }
});

test("lazy boot save files stay clean until loaded and then sync edits", async () => {
  const calls: string[] = [];
  (globalThis as any).fetch = async (url: string, init: any) => {
    calls.push(`${init?.method || "GET"} ${url}`);
    return fakeResponse(200, { version: 3 });
  };
  const initial = [{ name: "lazy.rpgsave", version: 2 }];
  const loadedVersion = 2;
  const vfs = new VirtualFS(
    "/rpg",
    "/rpg/www",
    initial,
    () => null,
    undefined,
    (name) => {
      if (name !== "lazy.rpgsave") return null;
      return { bytes: new Uint8Array([1, 2]), version: loadedVersion };
    }
  );
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  vfs.onLocalChange = (name) => syncer.markDirty(name);
  vfs.onSaveLoaded = (name, bytes, version) => syncer.setLoadedFromServer(name, bytes, version);
  assert.equal(vfs.exists("/rpg/www/save/lazy.rpgsave"), true);
  assert.deepEqual(vfs.readdir("/rpg/www/save"), ["lazy.rpgsave"]);
  assert.equal(syncer.snapshot().pending, 0);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/lazy.rpgsave") || []), [1, 2]);
  assert.equal(syncer.snapshot().pending, 0);
  vfs.writeFileBytes("/rpg/www/save/lazy.rpgsave", new Uint8Array([9]));
  assert.equal(syncer.snapshot().pending, 1);
  await (syncer as any).run();
  assert.equal(calls.length, 1);
  assert.match(calls[0], /^PUT /);
  assert.equal(loadedVersion, 2);
});

test("lazy boot inline base64 saves decode on first read", async () => {
  const initial = [{ name: "inline.rpgsave", version: 5, data: Buffer.from([7, 8, 9]).toString("base64") }];
  let loaderCalls = 0;
  const vfs = new VirtualFS(
    "/rpg",
    "/rpg/www",
    initial,
    () => null,
    undefined,
    () => {
      loaderCalls++;
      return null;
    }
  );
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  vfs.onLocalChange = (name) => syncer.markDirty(name);
  vfs.onSaveLoaded = (name, bytes, version) => syncer.setLoadedFromServer(name, bytes, version);
  assert.equal(vfs.memoryStats().saves, 0);
  assert.equal(vfs.memoryStats().lazySaves, 1);
  assert.equal(vfs.exists("/rpg/www/save/inline.rpgsave"), true);
  assert.equal(syncer.snapshot().pending, 0);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/inline.rpgsave") || []), [7, 8, 9]);
  assert.equal(loaderCalls, 0);
  assert.equal(vfs.memoryStats().saves, 1);
  assert.equal(vfs.memoryStats().lazySaves, 0);
  assert.equal(syncer.snapshot().pending, 0);
  vfs.writeFileBytes("/rpg/www/save/inline.rpgsave", new Uint8Array([1]));
  assert.equal(syncer.snapshot().pending, 1);
  const calls: any[] = [];
  (globalThis as any).fetch = async (url: string, init: any) => {
    calls.push({ url, headers: init?.headers || {} });
    return fakeResponse(200, { version: 6 });
  };
  await (syncer as any).run();
  assert.equal(calls.length, 1);
  assert.equal(calls[0].headers["X-RMO-Base-Version"], "5");
});

test("large save files upload in resumable chunks", async () => {
  const calls: any[] = [];
  let startCount = 0;
  (globalThis as any).fetch = async (url: string, init: any) => {
    calls.push({ url, method: init?.method, headers: init?.headers, size: init?.body?.length ?? 0 });
    if (url.endsWith("/uploads") && init?.method === "POST") {
      startCount++;
      calls[calls.length - 1].bodyText = typeof init?.body === "string" ? init.body : "";
      const received = startCount === 1 ? 512 * 1024 : 0;
      return fakeResponse(200, { id: "upload_1234567890abcdef", received });
    }
    if (url.includes("/uploads/upload_1234567890abcdef")) {
      const offset = Number(init.headers["X-RMO-Chunk-Offset"]);
      const next = offset + Number(init.body?.length || 0);
      const total = 1200 * 1024;
      if (next >= total) return fakeResponse(200, { received: next, completed: true, version: 5 });
      return fakeResponse(200, { received: next, completed: false });
    }
    return fakeResponse(404, {});
  };
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  // Pseudo-random (incompressible) payload so the raw chunk path is exercised.
  const payload = new Uint8Array(1200 * 1024);
  let seed = 123456789;
  for (let i = 0; i < payload.length; i++) {
    seed = (seed * 1664525 + 1013904223) >>> 0;
    payload[i] = seed >>> 24;
  }
  vfs.writeFileBytes("/rpg/www/save/big.rpgsave", payload);
  await (syncer as any).run();
  const snap = syncer.snapshot();
  assert.equal(snap.state, "synced");
  assert.equal(snap.pending, 0);
  assert.equal(calls[0].url, "/_rmo/api/uploads");
  assert.equal(calls.length, 3); // start + 2 remaining chunks after resume
  assert.equal(calls[1].headers["X-RMO-Chunk-Offset"], String(512 * 1024));
  assert.equal(JSON.parse(calls[0].bodyText).encoding, "");
});

test("large compressible saves are gzipped before chunked upload", async () => {
  const calls: any[] = [];
  let totalSize = 0;
  (globalThis as any).fetch = async (url: string, init: any) => {
    const bodyText = typeof init?.body === "string" ? init.body : "";
    calls.push({ url, method: init?.method, bodyText, size: init?.body?.length ?? 0 });
    if (url.endsWith("/uploads") && init?.method === "POST") {
      totalSize = JSON.parse(bodyText).total_size;
      return fakeResponse(200, { id: "upload_abcdef1234567890", received: 0 });
    }
    if (url.includes("/uploads/upload_abcdef1234567890")) {
      const offset = Number(init.headers["X-RMO-Chunk-Offset"]);
      const next = offset + Number(init.body?.length || 0);
      if (next >= totalSize) return fakeResponse(200, { received: next, completed: true, version: 4 });
      return fakeResponse(200, { received: next, completed: false });
    }
    return fakeResponse(404, {});
  };
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  vfs.writeFileBytes("/rpg/www/save/repeat.rpgsave", new Uint8Array(600 * 1024).fill(7));
  await (syncer as any).run();
  assert.equal(syncer.snapshot().state, "synced");
  assert.equal(JSON.parse(calls[0].bodyText).encoding, "gzip");
  assert.ok(totalSize < 10000, `expected gzip compressed size, got ${totalSize}`);
});

test("cancelPending reverts a queued local change", async () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  vfs.writeFileBytes("/rpg/www/save/new.rpgsave", new Uint8Array([1, 2, 3]));
  assert.equal(syncer.snapshot().pending, 1);
  assert.equal(syncer.cancelPending("new.rpgsave"), true);
  assert.equal(syncer.snapshot().pending, 0);
  assert.equal(vfs.readFileBytes("/rpg/www/save/new.rpgsave"), null);
  assert.equal(syncer.cancelPending("missing.rpgsave"), false);
});

test("non-overlapping line changes auto-merge on conflict", async () => {
  const calls: string[] = [];
  let putCount = 0;
  (globalThis as any).fetch = async (url: string, init: any) => {
    const method = init?.method || "GET";
    calls.push(`${method} ${url}`);
    if (method === "PUT") {
      putCount++;
      if (putCount === 1) return fakeResponse(409, { version: 2, deleted: false });
      return fakeResponse(200, { version: 3 });
    }
    if (method === "GET" && url.endsWith("/merge.rpgsave")) {
      return fakeResponse(200, new TextEncoder().encode("a\nb\nc-server\n"), { "X-RMO-Version": "2" });
    }
    return fakeResponse(404, {});
  };
  const initial = [{ name: "merge.rpgsave", version: 1, bytes: new TextEncoder().encode("a\nb\nc\n") }];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  const merged: string[] = [];
  syncer.onAutoMerged = (n) => merged.push(n);
  vfs.writeFileBytes("/rpg/www/save/merge.rpgsave", new TextEncoder().encode("a-local\nb\nc\n"));
  await (syncer as any).run();
  assert.equal(syncer.snapshot().state, "synced");
  assert.equal(syncer.snapshot().conflict, null);
  assert.deepEqual(merged, ["merge.rpgsave"]);
  assert.equal(new TextDecoder().decode(vfs.readFileBytes("/rpg/www/save/merge.rpgsave")!), "a-local\nb\nc-server\n");
  assert.deepEqual(calls, ["PUT /_rmo/api/files/merge.rpgsave", "GET /_rmo/api/files/merge.rpgsave", "PUT /_rmo/api/files/merge.rpgsave"]);
});

test("overlapping conflict still requires user action", async () => {
  (globalThis as any).fetch = async (url: string, init: any) => {
    const method = init?.method || "GET";
    if (method === "PUT") return fakeResponse(409, { version: 2, deleted: false });
    if (method === "GET" && url.endsWith("/merge2.rpgsave")) {
      return fakeResponse(200, new TextEncoder().encode("a-server\nb\nc\n"), { "X-RMO-Version": "2" });
    }
    return fakeResponse(404, {});
  };
  const initial = [{ name: "merge2.rpgsave", version: 1, bytes: new TextEncoder().encode("a\nb\nc\n") }];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  vfs.writeFileBytes("/rpg/www/save/merge2.rpgsave", new TextEncoder().encode("a-local\nb\nc\n"));
  await (syncer as any).run();
  assert.equal(syncer.snapshot().state, "conflict");
  assert.equal(syncer.snapshot().conflict?.name, "merge2.rpgsave");
});

test("pausing sync postpones uploads until resumed", async () => {
  let calls = 0;
  (globalThis as any).fetch = async () => {
    calls++;
    return fakeResponse(200, { version: 1 });
  };
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  vfs.writeFileBytes("/rpg/www/save/file1.rpgsave", new Uint8Array([1]));
  syncer.setPaused(true);
  assert.equal(syncer.snapshot().state, "paused");
  assert.equal(await syncer.waitIdle(50), false);
  await (syncer as any).run();
  assert.equal(calls, 0);
  syncer.setPaused(false);
  assert.equal(await syncer.waitIdle(1000), true);
  assert.equal(calls, 1);
  assert.equal(syncer.snapshot().state, "synced");
});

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

test("synchronous save mutation bursts coalesce into one journal write", async () => {
  const store = installLocalStorage();
  const initial = [{ name: "slot.rmmzsave", version: 1, bytes: new Uint8Array([1]) }];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  syncer.setPaused(true);
  vfs.onLocalChange = (name) => syncer.markDirty(name);
  // Mimic MZ StorageManager.saveToLocalFile in one synchronous turn.
  vfs.rename("/rpg/www/save/slot.rmmzsave", "/rpg/www/save/slot.rmmzsave_");
  vfs.writeFileBytes("/rpg/www/save/slot.rmmzsave", new Uint8Array([2]));
  vfs.unlink("/rpg/www/save/slot.rmmzsave_");
  // No synchronous journal write while the burst is still in progress.
  assert.equal(Array.from(store.keys()).filter((k) => k.startsWith("__rmo_journal_v1__:")).length, 0);
  await tick(0);
  const journalKeys = Array.from(store.keys()).filter((k) => k.startsWith("__rmo_journal_v1__:"));
  assert.deepEqual(journalKeys, ["__rmo_journal_v1__:slot.rmmzsave"]);
  const journal = JSON.parse(store.get(journalKeys[0])!);
  assert.equal(journal.name, "slot.rmmzsave");
  assert.deepEqual(Array.from(Buffer.from(journal.data, "base64")), [2]);
});

test("transient MZ backup save sequences leave no journal entries after sync", async () => {
  const store = installLocalStorage();
  (globalThis as any).fetch = async () => fakeResponse(200, { version: 2 });
  const initial = [{ name: "slot.rmmzsave", version: 1, bytes: new Uint8Array([1]) }];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  vfs.onLocalChange = (name) => syncer.markDirty(name);
  // Mimic StorageManager.saveToLocalFile: rename main -> `.rmmzsave_`, write
  // the new save, then unlink the transient backup.
  vfs.rename("/rpg/www/save/slot.rmmzsave", "/rpg/www/save/slot.rmmzsave_");
  vfs.writeFileBytes("/rpg/www/save/slot.rmmzsave", new Uint8Array([2]));
  vfs.unlink("/rpg/www/save/slot.rmmzsave_");
  await (syncer as any).run();
  assert.equal(syncer.snapshot().state, "synced");
  assert.deepEqual(
    Array.from(store.keys()).filter((k) => k.includes("journal")),
    []
  );
  assert.equal(vfs.readFileBytes("/rpg/www/save/slot.rmmzsave_"), null);
});

test("snapshot subscriptions and pause/retry state transitions", async () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  const states: string[] = [];
  const unsubscribe = syncer.subscribe((s) => states.push(s.state));
  assert.deepEqual(states, ["synced"]);
  unsubscribe();
  let calls = 0;
  (globalThis as any).fetch = async () => {
    calls++;
    return fakeResponse(413, { error: "quota exceeded" });
  };
  vfs.writeFileBytes("/rpg/www/save/a.rpgsave", new Uint8Array([1]));
  syncer.markDirty("a.rpgsave");
  await (syncer as any).run();
  assert.equal(syncer.snapshot().state, "error");
  syncer.paused = false;
  syncer.retryNow();
  assert.equal(await syncer.waitIdle(1000), false);

  // Auth state blocks pause toggles and dirty scheduling.
  (syncer as any).setState("auth", "expired");
  syncer.setPaused(true);
  assert.equal(syncer.isPaused(), false);
  assert.equal(syncer.snapshot().state, "auth");
  syncer.markDirty("a.rpgsave");
  syncer.syncNow();
  assert.equal(syncer.snapshot().state, "auth");
  (syncer as any).setState("syncing");
  syncer.markDirty("a.rpgsave");
  assert.equal(syncer.snapshot().pending, 1);
  // Clear pending timer so the test process exits cleanly.
  if ((syncer as any).timer !== null) clearTimeout((syncer as any).timer);
  assert.ok(calls >= 1);
});

test("fetchServerCopy handles 200, 404, 401 and server errors", async () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  (globalThis as any).fetch = async () => fakeResponse(200, new Uint8Array([1, 2]), { "X-RMO-Version": "4" });
  assert.deepEqual(Array.from((await syncer.fetchServerCopy("a.rpgsave")) || []), [1, 2]);

  (globalThis as any).fetch = async () => fakeResponse(404, {});
  assert.equal(await syncer.fetchServerCopy("missing.rpgsave"), null);

  (globalThis as any).fetch = async () => fakeResponse(401, {});
  assert.equal(await syncer.fetchServerCopy("private.rpgsave"), null);
  assert.equal(syncer.snapshot().state, "auth");

  const syncer2 = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  (globalThis as any).fetch = async () => fakeResponse(500, {});
  await assert.rejects(syncer2.fetchServerCopy("boom.rpgsave"));
});

test("start recovers local journal entries and keeps stale ones as conflicts", async () => {
  const store = installLocalStorage();
  const encode = (name: string, rec: any) => store.set("__rmo_journal_v1__:" + name, JSON.stringify(rec));
  // Valid recreation of a file modified since boot.
  encode("kept.rpgsave", { name: "kept.rpgsave", deleted: false, baseVersion: 1, data: Buffer.from([9, 8]).toString("base64") });
  // Stale base version must be preserved as a conflict instead of being dropped.
  encode("stale.rpgsave", { name: "stale.rpgsave", deleted: false, baseVersion: 99, data: Buffer.from([1]).toString("base64") });
  // Deleting a server file that is no longer at that version stays as a conflict.
  encode("del.rpgsave", { name: "del.rpgsave", deleted: true, baseVersion: 1 });
  // Invalid JSON and missing names are removed.
  store.set("__rmo_journal_v1__:bad.rpgsave", "{not-json");
  encode("noname.rpgsave", { deleted: false, baseVersion: 0, data: "" });
  // New file created offline with baseVersion 0 is restored.
  encode("new.rpgsave", { name: "new.rpgsave", deleted: false, baseVersion: 0, data: Buffer.from([7]).toString("base64") });

  const initial = [
    { name: "kept.rpgsave", version: 1, bytes: new Uint8Array([1]) },
    { name: "stale.rpgsave", version: 2, bytes: new Uint8Array([2]) },
    { name: "del.rpgsave", version: 2, bytes: new Uint8Array([3]) },
  ];
  (globalThis as any).fetch = async () => fakeResponse(200, { version: 2 });
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  syncer.start();
  syncer.start();
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/kept.rpgsave") || []), [9, 8]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/new.rpgsave") || []), [7]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/stale.rpgsave") || []), [1]);
  assert.equal(vfs.readFileBytes("/rpg/www/save/del.rpgsave"), null);
  assert.equal(store.has("__rmo_journal_v1__:bad.rpgsave"), false);
  assert.equal(store.has("__rmo_journal_v1__:stale.rpgsave"), true);
  assert.equal(store.has("__rmo_journal_v1__:del.rpgsave"), true);
  await tick(20);
  const snap = syncer.snapshot();
  assert.equal(snap.state, "conflict");
  assert.equal(snap.conflictCount, 2);
  assert.equal(snap.conflict?.name, "stale.rpgsave");
  assert.equal(snap.conflict?.serverVersion, 2);
  assert.equal(await syncer.waitIdle(1000), false);
});

test("pullRemote records previously unseen tombstones for future creates", async () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  (globalThis as any).fetch = async () => fakeResponse(200, { files: [{ name: "ghost.rpgsave", version: 3, deleted: true }] });
  await syncer.pullRemote();
  let baseHeader: string | null = null;
  (globalThis as any).fetch = async (_url: string, init?: any) => {
    baseHeader = init?.headers?.["X-RMO-Base-Version"] ?? null;
    return fakeResponse(200, { version: 4 });
  };
  vfs.writeFileBytes("/rpg/www/save/ghost.rpgsave", new Uint8Array([1, 2]));
  syncer.markDirty("ghost.rpgsave");
  await (syncer as any).run();
  assert.equal(baseHeader, "3");
});

test("pullRemote ignores invalid responses and transitions to auth on 401", async () => {
  const initial = [{ name: "a.rpgsave", version: 1, bytes: new Uint8Array([1]) }];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  (globalThis as any).fetch = async () =>
    fakeResponse(200, { files: [null, { name: 5 }, { name: "b.rpgsave", version: 1, deleted: true }] });
  await syncer.pullRemote();
  assert.equal(syncer.snapshot().state, "synced");

  (globalThis as any).fetch = async () => fakeResponse(200, { files: [{ name: "a.rpgsave", version: 2, deleted: true }] });
  await syncer.pullRemote();
  assert.equal(vfs.readFileBytes("/rpg/www/save/a.rpgsave"), null);

  (globalThis as any).fetch = async () => fakeResponse(500, {});
  await syncer.pullRemote();
  (globalThis as any).fetch = async () => fakeResponse(401, {});
  await syncer.pullRemote();
  assert.equal(syncer.snapshot().state, "auth");
});

test("cancelPending restores synced data and clears conflicts", async () => {
  (globalThis as any).fetch = async () => fakeResponse(409, { version: 2, deleted: false });
  const initial = [{ name: "c.rpgsave", version: 1, bytes: new Uint8Array([1]) }];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  vfs.writeFileBytes("/rpg/www/save/c.rpgsave", new Uint8Array([5]));
  await (syncer as any).run();
  assert.equal(syncer.snapshot().state, "conflict");
  assert.equal(syncer.cancelPending("c.rpgsave"), true);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/c.rpgsave") || []), [1]);
  assert.equal(syncer.snapshot().conflict, null);
  assert.equal(syncer.snapshot().state, "synced");
  syncer.resolveOverwrite();
  assert.equal(syncer.snapshot().state, "synced");
});

// ---------- extended coverage ----------

test("large journal entries use IndexedDB and recover on boot", async () => {
  const idb = installFakeIndexedDB();
  const store = installLocalStorage();
  const prevFetch = (globalThis as any).fetch;
  try {
    (globalThis as any).fetch = async (url: string) => {
      if (url.endsWith("/uploads")) return fakeResponse(200, { id: "u1", received: 0 });
      if (url.includes("/uploads/")) return fakeResponse(200, { completed: true, version: 2 });
      return fakeResponse(200, { version: 2 });
    };
    const big = new Uint8Array(1_000_001);
    big[0] = 42;
    big[big.length - 1] = 7;
    const initial = [{ name: "big.rpgsave", version: 1, bytes: new Uint8Array([1]) }];
    const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
    vfs.writeFileBytes("/rpg/www/save/big.rpgsave", big);
    (syncer as any).writeJournal("big.rpgsave");
    await tick();

    assert.equal(store.size, 0);
    const entries = idb.entries();
    assert.equal(entries.size, 1);
    const rec: any = entries.get("big.rpgsave");
    assert.equal(rec.deleted, false);
    assert.equal(rec.data, undefined);
    assert.ok(rec.bytes instanceof ArrayBuffer);
    assert.equal(rec.bytes.byteLength, big.length);

    const vfs2 = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer2 = new Syncer({ apiBase: "/_rmo/api" }, vfs2, initial, []);
    syncer2.start();
    syncer2.start();
    await tick(20);
    const recovered = vfs2.readFileBytes("/rpg/www/save/big.rpgsave")!;
    assert.equal(recovered.length, big.length);
    assert.equal(recovered[0], 42);
    assert.equal(recovered[recovered.length - 1], 7);
    assert.equal(await syncer2.waitIdle(1000), true);

    // Writing a small local journal entry supersedes the IndexedDB copy.
    vfs.writeFileBytes("/rpg/www/save/big.rpgsave", new Uint8Array([5]));
    (syncer as any).writeJournal("big.rpgsave");
    await tick();
    assert.equal(store.has("__rmo_journal_v1__:big.rpgsave"), true);
    assert.equal(entries.has("big.rpgsave"), false);
  } finally {
    await tick();
    idb.uninstall();
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("large local journal writes fall back to IndexedDB on quota errors", async () => {
  const idb = installFakeIndexedDB();
  const prevLS = (globalThis as any).localStorage;
  const mem = new Map<string, string>();
  (globalThis as any).localStorage = {
    get length() {
      return mem.size;
    },
    key: (i: number) => Array.from(mem.keys())[i] ?? null,
    getItem: (k: string) => mem.get(k) ?? null,
    setItem: () => {
      throw new Error("QuotaExceededError");
    },
    removeItem: (k: string) => void mem.delete(k),
    clear: () => mem.clear(),
  };
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
    vfs.writeFileBytes("/rpg/www/save/small.rpgsave", new Uint8Array([1, 2]));
    (syncer as any).writeJournal("small.rpgsave");
    await tick();
    const entries = idb.entries();
    assert.equal(entries.has("small.rpgsave"), true);
    const rec: any = entries.get("small.rpgsave");
    assert.equal(rec.bytes.byteLength, 2);
    assert.equal(mem.size, 0);
  } finally {
    await tick();
    idb.uninstall();
    if (prevLS === undefined) delete (globalThis as any).localStorage;
    else (globalThis as any).localStorage = prevLS;
  }
});

test("failed large journal write preserves the previous local record and warns", async () => {
  const prevIDB = (globalThis as any).indexedDB;
  const store = installLocalStorage();
  const idb = installFakeIndexedDB();
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
    vfs.writeFileBytes("/rpg/www/save/big.rpgsave", new Uint8Array([1]));
    await (syncer as any).writeJournal("big.rpgsave");
    await tick();
    const key = "__rmo_journal_v1__:big.rpgsave";
    const original = store.get(key);
    assert.ok(original);

    idb.uninstall();
    (globalThis as any).indexedDB = {
      open() {
        throw new Error("blocked");
      },
    };
    const warnings: string[] = [];
    syncer.onWarn = (message) => warnings.push(message);
    vfs.writeFileBytes("/rpg/www/save/big.rpgsave", new Uint8Array(1_100_000));
    await (syncer as any).writeJournal("big.rpgsave");
    await tick();
    assert.equal(store.get(key), original);
    assert.equal(warnings.length, 1);
    assert.match(warnings[0], /本地日志/);
  } finally {
    await tick();
    idb.uninstall();
    if (prevIDB === undefined) delete (globalThis as any).indexedDB;
    else (globalThis as any).indexedDB = prevIDB;
  }
});

test("discardPending clears localStorage and IndexedDB journal records", async () => {
  const idb = installFakeIndexedDB();
  const store = installLocalStorage();
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
    vfs.writeFileBytes("/rpg/www/save/small.rpgsave", new Uint8Array([1]));
    vfs.writeFileBytes("/rpg/www/save/big.rpgsave", new Uint8Array(1_100_000));
    (syncer as any).writeJournal("small.rpgsave");
    (syncer as any).writeJournal("big.rpgsave");
    await tick();
    assert.equal(idb.entries().size, 1);
    store.set("unrelated", "keep");
    await syncer.discardPending();
    const keys = [...store.keys()].filter((k) => k.startsWith("__rmo_journal_v1__:"));
    assert.deepEqual(keys, []);
    assert.equal(store.get("unrelated"), "keep");
    assert.equal(idb.entries().size, 0);
  } finally {
    await tick();
    idb.uninstall();
  }
});

test("journal recovery validates versions, tombstones and deletions", async () => {
  const store = installLocalStorage();
  const prefix = "__rmo_journal_v1__:";
  const b64 = (arr: number[]) => Buffer.from(arr).toString("base64");
  const rec = (name: string, obj: any) => store.set(prefix + name, JSON.stringify(obj));
  const initial = [
    { name: "active.rpgsave", version: 2, bytes: new Uint8Array([1]) },
    { name: "same.rpgsave", version: 1, bytes: new Uint8Array([5]) },
    { name: "delok.rpgsave", version: 2, bytes: new Uint8Array([3]) },
    { name: "delstale.rpgsave", version: 2, bytes: new Uint8Array([3]) },
  ];
  const tombstones = [
    { name: "tomb.rpgsave", version: 3 },
    { name: "tombstale.rpgsave", version: 4 },
  ];
  const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, tombstones);
  rec("active.rpgsave", { name: "active.rpgsave", deleted: false, baseVersion: 2, data: b64([9]) });
  rec("same.rpgsave", { name: "same.rpgsave", deleted: false, baseVersion: 1, data: b64([5]) });
  rec("tomb.rpgsave", { name: "tomb.rpgsave", deleted: false, baseVersion: 3, data: b64([7]) });
  rec("tombstale.rpgsave", { name: "tombstale.rpgsave", deleted: false, baseVersion: 2, data: b64([8]) });
  rec("delok.rpgsave", { name: "delok.rpgsave", deleted: true, baseVersion: 2 });
  rec("delstale.rpgsave", { name: "delstale.rpgsave", deleted: true, baseVersion: 1 });
  rec("ghost.rpgsave", { name: "ghost.rpgsave", deleted: true, baseVersion: 0 });
  rec("newstale.rpgsave", { name: "newstale.rpgsave", deleted: false, baseVersion: 2, data: b64([1]) });
  store.set(prefix + "badb64.rpgsave", JSON.stringify({ name: "badb64.rpgsave", deleted: false, baseVersion: 0, data: "!!!" }));
  store.set(prefix + "nullrec.rpgsave", "null");

  (syncer as any).recoverLocalJournal();
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/active.rpgsave") || []), [9]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/same.rpgsave") || []), [5]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/tomb.rpgsave") || []), [7]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/tombstale.rpgsave") || []), [8]);
  assert.equal(vfs.readFileBytes("/rpg/www/save/delok.rpgsave"), null);
  assert.equal(vfs.readFileBytes("/rpg/www/save/delstale.rpgsave"), null);
  assert.equal(vfs.exists("/rpg/www/save/ghost.rpgsave"), false);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/newstale.rpgsave") || []), [1]);
  const snap = syncer.snapshot();
  assert.equal(snap.state, "conflict");
  assert.equal(snap.conflictCount, 3);
  const remaining = [...store.keys()].filter((k) => k.startsWith(prefix)).sort();
  assert.deepEqual(
    remaining,
    [
      prefix + "active.rpgsave",
      prefix + "delok.rpgsave",
      prefix + "tomb.rpgsave",
      prefix + "tombstale.rpgsave",
      prefix + "delstale.rpgsave",
      prefix + "newstale.rpgsave",
    ].sort()
  );
});

test("journal recovery via IndexedDB skips local names and keeps stale records as conflicts", async () => {
  const idb = installFakeIndexedDB();
  const store = installLocalStorage();
  try {
    const initial = [{ name: "keep.rpgsave", version: 1, bytes: new Uint8Array([1]) }];
    const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
    vfs.writeFileBytes("/rpg/www/save/seed.rpgsave", new Uint8Array([2]));
    (syncer as any).writeJournal("seed.rpgsave");
    await tick();
    const entries = idb.entries();
    entries.clear();
    entries.set("bad", { deleted: false });
    entries.set("stale.rpgsave", { name: "stale.rpgsave", deleted: false, baseVersion: 5, bytes: new Uint8Array([4]).buffer });
    entries.set("keep.rpgsave", { name: "keep.rpgsave", deleted: false, baseVersion: 1, bytes: new Uint8Array([9]).buffer });
    entries.set("gone.rpgsave", { name: "gone.rpgsave", deleted: true, baseVersion: 0 });
    // A local journal entry takes precedence over the IndexedDB record.
    store.set("__rmo_journal_v1__:keep.rpgsave", JSON.stringify({ name: "keep.rpgsave", deleted: false, baseVersion: 1, data: "" }));
    const vfs2 = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer2 = new Syncer({ apiBase: "/_rmo/api" }, vfs2, initial, []);
    await (syncer2 as any).recoverIDBJournal();
    assert.deepEqual(Array.from(vfs2.readFileBytes("/rpg/www/save/keep.rpgsave") || []), [1]);
    assert.deepEqual(Array.from(vfs2.readFileBytes("/rpg/www/save/stale.rpgsave") || []), [4]);
    assert.equal(entries.has("stale.rpgsave"), true);
    assert.equal(entries.has("gone.rpgsave"), false);
    assert.equal(entries.has("bad"), true);
    assert.equal(syncer2.snapshot().conflictCount, 1);
    assert.equal(syncer2.snapshot().conflict?.name, "stale.rpgsave");

    // A record without local bytes still applies through the deleted path.
    entries.set("tomb.rpgsave", { name: "tomb.rpgsave", deleted: true, baseVersion: 0 });
    await (syncer2 as any).recoverIDBJournal();
    assert.equal(entries.has("tomb.rpgsave"), false);
  } finally {
    await tick();
    idb.uninstall();
  }
});

test("IndexedDB journal recovery does not overwrite saves modified after start", async () => {
  const idb = installFakeIndexedDB();
  const store = installLocalStorage();
  try {
    const initial = [{ name: "race.rpgsave", version: 1, bytes: new Uint8Array([1]) }];
    const seedVfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const seedSyncer = new Syncer({ apiBase: "/_rmo/api" }, seedVfs, initial, []);
    seedVfs.writeFileBytes("/rpg/www/save/seed.rpgsave", new Uint8Array([1]));
    await (seedSyncer as any).writeJournal("seed.rpgsave");
    await tick();
    const entries = idb.entries();
    entries.clear();
    store.clear();
    entries.set("race.rpgsave", {
      name: "race.rpgsave",
      deleted: false,
      baseVersion: 1,
      bytes: new Uint8Array([9, 9]).buffer,
    });
    const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
    syncer.setPaused(true);
    syncer.start();
    // The game writes a newer save before asynchronous IDB recovery finishes.
    vfs.writeFileBytes("/rpg/www/save/race.rpgsave", new Uint8Array([7, 7, 7]));
    syncer.markDirty("race.rpgsave");
    await syncer.whenRecovered();
    await tick(10);
    assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/race.rpgsave") || []), [7, 7, 7]);
    const journal = JSON.parse(store.get("__rmo_journal_v1__:race.rpgsave") || "null");
    assert.equal(journal && journal.name, "race.rpgsave");
    assert.deepEqual(Array.from(Buffer.from(journal.data, "base64")), [7, 7, 7]);
    assert.equal(entries.has("race.rpgsave"), false);
    assert.equal(syncer.snapshot().conflictCount, 0);
  } finally {
    await tick();
    idb.uninstall();
  }
});

test("pending IDB recovery does not overwrite saves modified during recovery", async () => {
  const idb = installFakeIndexedDB();
  const store = installLocalStorage();
  const prefix = "__rmo_journal_v1__:";
  const pending = "__rmo_journal_pending_idb__:";
  const b64 = (arr: number[]) => Buffer.from(arr).toString("base64");
  try {
    const initial = [{ name: "race.rpgsave", version: 1, bytes: new Uint8Array([1]) }];
    const seedVfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const seedSyncer = new Syncer({ apiBase: "/_rmo/api" }, seedVfs, initial, []);
    seedVfs.writeFileBytes("/rpg/www/save/seed.rpgsave", new Uint8Array([1]));
    await (seedSyncer as any).writeJournal("seed.rpgsave");
    await tick();
    const entries = idb.entries();
    entries.clear();
    store.clear();
    // Newer pending LS fallback and an older IDB record would overwrite a fresh
    // game save if recovery ignored touched-since-start.
    store.set(
      prefix + "race.rpgsave",
      JSON.stringify({ name: "race.rpgsave", deleted: false, baseVersion: 1, data: b64([5]), savedAt: 30 })
    );
    store.set(pending + "race.rpgsave", "30");
    entries.set("race.rpgsave", {
      name: "race.rpgsave",
      deleted: false,
      baseVersion: 1,
      bytes: new Uint8Array([9]).buffer,
      savedAt: 20,
    });
    const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
    syncer.setPaused(true);
    syncer.start();
    vfs.writeFileBytes("/rpg/www/save/race.rpgsave", new Uint8Array([7, 7, 7]));
    syncer.markDirty("race.rpgsave");
    await syncer.whenRecovered();
    await tick(10);
    assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/race.rpgsave") || []), [7, 7, 7]);
    const journal = JSON.parse(store.get(prefix + "race.rpgsave") || "null");
    assert.deepEqual(Array.from(Buffer.from(journal.data, "base64")), [7, 7, 7]);
    assert.equal(entries.has("race.rpgsave"), false);
  } finally {
    await tick();
    idb.uninstall();
  }
});

test("pending IDB markers prefer the newer journal over a stale local fallback", async () => {
  const idb = installFakeIndexedDB();
  const store = installLocalStorage();
  const prefix = "__rmo_journal_v1__:";
  const pending = "__rmo_journal_pending_idb__:";
  const b64 = (arr: number[]) => Buffer.from(arr).toString("base64");
  try {
    const initial = [{ name: "newer.rpgsave", version: 1, bytes: new Uint8Array([1]) }];
    // Open the journal DB via a real write so the fake store can be seeded.
    const seedVfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const seedSyncer = new Syncer({ apiBase: "/_rmo/api" }, seedVfs, initial, []);
    seedVfs.writeFileBytes("/rpg/www/save/seed.rpgsave", new Uint8Array([1]));
    await (seedSyncer as any).writeJournal("seed.rpgsave");
    await tick();
    const entries = idb.entries();
    entries.clear();
    store.clear();

    // Simulates a crash after the newer IDB record was written but before the
    // older localStorage fallback was removed.
    store.set(
      prefix + "newer.rpgsave",
      JSON.stringify({ name: "newer.rpgsave", deleted: false, baseVersion: 1, data: b64([5]), savedAt: 10 })
    );
    store.set(pending + "newer.rpgsave", "20");
    entries.set("newer.rpgsave", {
      name: "newer.rpgsave",
      deleted: false,
      baseVersion: 1,
      bytes: new Uint8Array([9]).buffer,
      savedAt: 20,
    });
    // No IDB record exists for fallback.rpgsave, so the local copy is used.
    store.set(
      prefix + "fallback.rpgsave",
      JSON.stringify({ name: "fallback.rpgsave", deleted: false, baseVersion: 0, data: b64([4]), savedAt: 11 })
    );
    store.set(pending + "fallback.rpgsave", "11");

    const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
    syncer.setPaused(true);
    (syncer as any).recoverLocalJournal();
    assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/newer.rpgsave") || []), [1]);
    await (syncer as any).recoverIDBJournal();
    assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/newer.rpgsave") || []), [9]);
    assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/fallback.rpgsave") || []), [4]);
    assert.equal(store.has(prefix + "newer.rpgsave"), false);
    assert.equal(store.has(pending + "newer.rpgsave"), false);
    assert.equal(store.has(prefix + "fallback.rpgsave"), true);
    assert.equal(store.has(pending + "fallback.rpgsave"), false);
    assert.equal(entries.has("newer.rpgsave"), true);
  } finally {
    await tick();
    idb.uninstall();
  }
});

test("sync uses navigator.locks when available and tolerates failures", async () => {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  const prevBC = (globalThis as any).BroadcastChannel;
  (globalThis as any).BroadcastChannel = undefined;
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  try {
    const requests: any[] = [];
    const locks = {
      request(name: string, opts: any, cb: Function) {
        requests.push({ name, opts });
        const inner = cb();
        return Promise.resolve(inner).then(() => undefined);
      },
    };
    Object.defineProperty(globalThis, "navigator", { value: { locks }, configurable: true, writable: true });
    const syncer = new Syncer({ apiBase: "/_rmo/api", game: { key: "gameX" }, user: { id: 5 } }, vfs, [], []);
    const release = await (syncer as any).acquireSyncLock();
    assert.equal(requests.length, 1);
    assert.equal(requests[0].name, "rmo-sync:5:gameX");
    assert.deepEqual(requests[0].opts, { mode: "exclusive" });
    assert.equal(typeof release, "function");
    release();
    release();

    // Rejected lock request falls back to a no-op release.
    const failing = {
      request() {
        return Promise.reject(new Error("denied"));
      },
    };
    Object.defineProperty(globalThis, "navigator", { value: { locks: failing }, configurable: true, writable: true });
    const syncer2 = new Syncer({ apiBase: "/_rmo/api", game: { key: "g" } }, vfs, [], []);
    const fallback = await (syncer2 as any).acquireSyncLock();
    assert.equal(typeof fallback, "function");
    fallback();

    // Without navigator.locks, a no-op release is returned.
    Object.defineProperty(globalThis, "navigator", { value: {}, configurable: true, writable: true });
    const syncer3 = new Syncer({ apiBase: "/_rmo/api", game: { key: "g" } }, vfs, [], []);
    const noop = await (syncer3 as any).acquireSyncLock();
    assert.equal(typeof noop, "function");
    noop();
  } finally {
    if (descriptor) Object.defineProperty(globalThis, "navigator", descriptor);
    else delete (globalThis as any).navigator;
    if (prevBC === undefined) delete (globalThis as any).BroadcastChannel;
    else (globalThis as any).BroadcastChannel = prevBC;
  }
});

test("pullRemote covers tombstones, identical content, auth and local edits", async () => {
  const prevFetch = (globalThis as any).fetch;
  try {
    const initial = [
      { name: "same.rpgsave", version: 1, bytes: new Uint8Array([1]) },
      { name: "changed.rpgsave", version: 1, bytes: new Uint8Array([1]) },
      { name: "edit.rpgsave", version: 1, bytes: new Uint8Array([1]) },
    ];
    const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, [{ name: "gone.rpgsave", version: 1 }]);
    const calls: string[] = [];
    (globalThis as any).fetch = async (url: string) => {
      calls.push(url);
      if (url.endsWith("/files")) {
        return fakeResponse(200, {
          files: [
            { name: "same.rpgsave", version: 1 },
            { name: "changed.rpgsave", version: 2 },
            { name: "edit.rpgsave", version: 2 },
            { name: "gone.rpgsave", version: 2, deleted: true },
            { name: "ghost.rpgsave", version: 1, deleted: true },
          ],
        });
      }
      if (url.endsWith("/changed.rpgsave")) return fakeResponse(200, new Uint8Array([1]), { "X-RMO-Version": "2" });
      if (url.endsWith("/edit.rpgsave")) {
        vfs.writeFileBytes("/rpg/www/save/edit.rpgsave", new Uint8Array([50]));
        return fakeResponse(200, new Uint8Array([2]), { "X-RMO-Version": "2" });
      }
      return fakeResponse(404, {});
    };
    const changedNames: string[][] = [];
    syncer.onRemoteFilesChanged = (names) => changedNames.push(names);
    let emits = 0;
    syncer.subscribe(() => emits++);
    await syncer.pullRemote();
    assert.equal(calls.filter((u) => u.endsWith("/same.rpgsave")).length, 0);
    assert.equal(calls.filter((u) => u.endsWith("/changed.rpgsave")).length, 1);
    assert.deepEqual(changedNames, []);
    assert.ok(emits > 1);
    assert.equal((syncer as any).synced.get("changed.rpgsave").version, 2);
    assert.equal((syncer as any).synced.get("gone.rpgsave").version, 2);
    assert.equal((syncer as any).synced.get("gone.rpgsave").deleted, true);
    assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/edit.rpgsave") || []), [50]);
    assert.equal(syncer.snapshot().pending, 1);

    // A second pull does not refetch the file whose version was updated.
    const before = calls.length;
    (globalThis as any).fetch = async (url: string) => {
      calls.push(url);
      if (url.endsWith("/files")) {
        return fakeResponse(200, {
          files: [
            { name: "changed.rpgsave", version: 2 },
            { name: "edit.rpgsave", version: 2 },
          ],
        });
      }
      return fakeResponse(404, {});
    };
    await syncer.pullRemote();
    assert.equal(calls.length, before + 1);

    // 401 while fetching a listed file transitions to auth and stops the loop.
    const authInitial = [
      { name: "a.rpgsave", version: 1, bytes: new Uint8Array([1]) },
      { name: "b.rpgsave", version: 1, bytes: new Uint8Array([1]) },
    ];
    const vfsAuth = new VirtualFS("/rpg", "/rpg/www", authInitial, () => null);
    const syncerAuth = new Syncer({ apiBase: "/_rmo/api" }, vfsAuth, authInitial, []);
    const authCalls: string[] = [];
    (globalThis as any).fetch = async (url: string) => {
      authCalls.push(url);
      if (url.endsWith("/files")) {
        return fakeResponse(200, {
          files: [
            { name: "a.rpgsave", version: 2 },
            { name: "b.rpgsave", version: 2 },
          ],
        });
      }
      return fakeResponse(401, {});
    };
    await syncerAuth.pullRemote();
    assert.equal(syncerAuth.snapshot().state, "auth");
    assert.equal(authCalls.length, 2);

    // A fetch error is best-effort and 404 entries are skipped.
    const vfs404 = new VirtualFS("/rpg", "/rpg/www", authInitial, () => null);
    const syncer404 = new Syncer({ apiBase: "/_rmo/api" }, vfs404, authInitial, []);
    (globalThis as any).fetch = async (url: string) => {
      if (url.endsWith("/files")) {
        return fakeResponse(200, {
          files: [
            { name: "a.rpgsave", version: 2 },
            { name: "b.rpgsave", version: 2 },
          ],
        });
      }
      if (url.endsWith("/a.rpgsave")) return fakeResponse(404, {});
      throw new Error("offline");
    };
    await syncer404.pullRemote();
    assert.equal((syncer404 as any).pulling, false);
    assert.equal(syncer404.snapshot().state, "synced");

    // Early exits while paused.
    syncer.setPaused(true);
    const beforePaused = calls.length;
    await syncer.pullRemote();
    assert.equal(calls.length, beforePaused);

    // Timeout aborts a hanging pull request and still clears the pulling flag.
    const timeoutSyncer = new Syncer({ apiBase: "/_rmo/api" }, new VirtualFS("/rpg", "/rpg/www", [], () => null), [], []);
    (timeoutSyncer as any).requestTimeoutMs = 15;
    (globalThis as any).fetch = async (_url: string, init: any) =>
      await new Promise((_resolve, reject) => {
        init?.signal?.addEventListener("abort", () => reject(new Error("aborted")));
      });
    await timeoutSyncer.pullRemote();
    assert.equal((timeoutSyncer as any).pulling, false);
    assert.equal(timeoutSyncer.snapshot().state, "synced");
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("gzip upload falls back to the JS encoder when CompressionStream is unavailable", async () => {
  const prevFetch = (globalThis as any).fetch;
  const prevCS = (globalThis as any).CompressionStream;
  try {
    delete (globalThis as any).CompressionStream;
    const puts: any[] = [];
    (globalThis as any).fetch = async (url: string, init: any) => {
      if ((init?.method || "PUT") === "PUT") puts.push({ url, headers: init.headers, body: init.body });
      return fakeResponse(200, { version: 1 });
    };
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
    const text = new TextEncoder().encode("fallback save data ".repeat(800));
    vfs.writeFileBytes("/rpg/www/save/fallback.rpgsave", text);
    await (syncer as any).run();
    const put = puts.find((p) => p.url.endsWith("/fallback.rpgsave"));
    assert.equal(put.headers["X-RMO-Encoding"], "gzip");
    assert.deepEqual(Array.from(nodeZlib.gunzipSync(Buffer.from(put.body))), Array.from(text));
  } finally {
    (globalThis as any).CompressionStream = prevCS;
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("sync uploads apply gzip policy, fallback versions and delete acknowledgements", async () => {
  const prevFetch = (globalThis as any).fetch;
  try {
    const calls: any[] = [];
    let compressibleVersion = 0;
    (globalThis as any).fetch = async (url: string, init: any) => {
      const method = init?.method || "GET";
      calls.push({ url, method, headers: init?.headers || {}, body: init?.body });
      const base = Number((init?.headers || {})["X-RMO-Base-Version"] || 0);
      if (method === "DELETE") return fakeResponse(200, { version: 8 });
      if (url.endsWith("/tiny.rpgsave")) {
        return {
          ...fakeResponse(200),
          json: async () => {
            throw new Error("bad json");
          },
        };
      }
      if (url.endsWith("/compress.rpgsave")) {
        compressibleVersion++;
        return fakeResponse(200, { version: compressibleVersion + 1 });
      }
      if (url.endsWith("/random.rpgsave")) return fakeResponse(200, { version: 3 });
      return fakeResponse(200, { version: base + 1 });
    };
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
    vfs.writeFileBytes("/rpg/www/save/tiny.rpgsave", new Uint8Array([1, 2]));
    const text = new TextEncoder().encode("RPG Maker save data ".repeat(1000));
    vfs.writeFileBytes("/rpg/www/save/compress.rpgsave", text);
    const random = new Uint8Array(9000);
    let seed = 987654321;
    for (let i = 0; i < random.length; i++) {
      seed = (seed * 1664525 + 1013904223) >>> 0;
      random[i] = seed >>> 24;
    }
    vfs.writeFileBytes("/rpg/www/save/random.rpgsave", random);
    await (syncer as any).run();
    assert.equal(syncer.snapshot().state, "synced");

    const tinyPut = calls.find((c) => c.url.endsWith("/tiny.rpgsave"));
    assert.equal(tinyPut.headers["X-RMO-Encoding"], undefined);
    const compPut = calls.find((c) => c.url.endsWith("/compress.rpgsave"));
    assert.equal(compPut.headers["X-RMO-Encoding"], "gzip");
    assert.deepEqual(Array.from(nodeZlib.gunzipSync(Buffer.from(compPut.body))), Array.from(text));
    const randomPut = calls.find((c) => c.url.endsWith("/random.rpgsave"));
    assert.equal(randomPut.headers["X-RMO-Encoding"], undefined);
    assert.equal(randomPut.body.length, random.length);

    // Invalid JSON ack falls back to base+1, and a later edit builds on it.
    vfs.writeFileBytes("/rpg/www/save/tiny.rpgsave", new Uint8Array([3]));
    (syncer as any).invalidateOps();
    await (syncer as any).run();
    const tinyPuts = calls.filter((c) => c.url.endsWith("/tiny.rpgsave"));
    assert.equal(tinyPuts.length, 2);
    assert.equal(tinyPuts[0].headers["X-RMO-Base-Version"], "0");
    assert.equal(tinyPuts[1].headers["X-RMO-Base-Version"], "1");
    assert.equal(syncer.snapshot().state, "synced");

    // Deleting a synced file sends DELETE with the known base version.
    const initial = [{ name: "del.rpgsave", version: 3, bytes: new Uint8Array([1]) }];
    const vfsDel = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncerDel = new Syncer({ apiBase: "/_rmo/api" }, vfsDel, initial, []);
    vfsDel.unlink("/rpg/www/save/del.rpgsave");
    calls.length = 0;
    await (syncerDel as any).run();
    assert.equal(calls.length, 1);
    assert.equal(calls[0].method, "DELETE");
    assert.equal(calls[0].headers["X-RMO-Base-Version"], "3");
    assert.equal((syncerDel as any).synced.get("del.rpgsave").version, 8);
    assert.equal((syncerDel as any).synced.get("del.rpgsave").deleted, true);
    assert.equal(syncerDel.snapshot().pending, 0);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("sync execute handles auth, permanent errors, server errors and deleted conflicts", async () => {
  const prevFetch = (globalThis as any).fetch;
  const makeSyncer = () => {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
    vfs.writeFileBytes("/rpg/www/save/a.rpgsave", new Uint8Array([1]));
    return syncer;
  };
  try {
    let syncer = makeSyncer();
    (globalThis as any).fetch = async () => fakeResponse(401, {});
    await (syncer as any).run();
    assert.equal(syncer.snapshot().state, "auth");

    syncer = makeSyncer();
    (globalThis as any).fetch = async () => ({
      ...fakeResponse(400),
      json: async () => {
        throw new Error("bad json");
      },
    });
    await (syncer as any).run();
    assert.equal(syncer.snapshot().state, "error");
    assert.match(syncer.snapshot().message, /HTTP 400/);

    syncer = makeSyncer();
    (globalThis as any).fetch = async () => fakeResponse(500, { error: "boom" });
    await (syncer as any).run();
    assert.equal(syncer.snapshot().state, "error");
    assert.match(syncer.snapshot().message, /boom/);
    assert.notEqual((syncer as any).timer, null);
    assert.equal((syncer as any).retryDelay, 2000);
    clearTimeout((syncer as any).timer);
    (syncer as any).timer = null;

    syncer = makeSyncer();
    (globalThis as any).fetch = async () => ({
      ...fakeResponse(500),
      json: async () => {
        throw new Error("bad json");
      },
    });
    await (syncer as any).run();
    assert.match(syncer.snapshot().message, /HTTP 500/);
    clearTimeout((syncer as any).timer);
    (syncer as any).timer = null;

    syncer = makeSyncer();
    (globalThis as any).fetch = async () => ({
      ...fakeResponse(409),
      json: async () => {
        throw new Error("bad json");
      },
    });
    await (syncer as any).run();
    const snap = syncer.snapshot();
    assert.equal(snap.state, "conflict");
    assert.equal(snap.conflict?.serverDeleted, true);
    assert.equal(snap.conflict?.serverVersion, 0);
    assert.deepEqual(Array.from(snap.conflict?.local || []), [1]);
    assert.match(snap.message, /a\.rpgsave/);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("auto merge rejects incompatible inputs and merges CRLF and one-sided edits", async () => {
  const prevFetch = (globalThis as any).fetch;
  const enc = (s: string) => new TextEncoder().encode(s);
  const base = async (baseBytes: Uint8Array, localBytes: Uint8Array, response: () => any) => {
    const initial = [{ name: "m.rpgsave", version: 1, bytes: baseBytes }];
    const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
    vfs.writeFileBytes("/rpg/www/save/m.rpgsave", localBytes);
    (globalThis as any).fetch = async () => response();
    return await (syncer as any).tryAutoMergeWithServer("m.rpgsave", 0);
  };
  try {
    assert.equal(await base(enc("abc"), enc("Abc"), () => fakeResponse(200, enc("abC"), { "X-RMO-Version": "2" })), null);
    const binaryBase = new Uint8Array([0, 1, 2, 3, 4, 5, 6, 7, 8, 9]);
    const binaryLocal = new Uint8Array([0, 1, 2, 3, 4, 5, 6, 7, 8, 10]);
    const binaryServer = new Uint8Array([0, 1, 2, 3, 4, 5, 6, 7, 8, 11]);
    assert.equal(await base(binaryBase, binaryLocal, () => fakeResponse(200, binaryServer, { "X-RMO-Version": "2" })), null);
    assert.equal(await base(enc("a\nb\n"), enc("A\nb\n"), () => fakeResponse(404, {})), null);
    assert.equal(await base(enc("a\nb\n"), enc("A\nb\n"), () => fakeResponse(200, new Uint8Array(0), { "X-RMO-Version": "2" })), null);
    assert.equal(await base(enc("a\nb\n"), enc("A\nb\n"), () => fakeResponse(200, enc("a\nB\n"))), null);
    assert.equal(
      await base(enc("a\nb\n"), enc("A\nb\n"), () => {
        throw new Error("offline");
      }),
      null
    );
    const many = "x\n".repeat(5001);
    assert.equal(await base(enc(many), enc(many + "L\n"), () => fakeResponse(200, enc(many + "S\n"), { "X-RMO-Version": "2" })), null);

    const onlyLocal = await base(enc("a\nb\nc\n"), enc("A\nb\nc\n"), () => fakeResponse(200, enc("a\nb\nc\n"), { "X-RMO-Version": "2" }));
    assert.equal(new TextDecoder().decode(onlyLocal.mergedBytes), "A\nb\nc\n");
    const onlyServer = await base(enc("a\nb\nc\n"), enc("a\nb\nc\n"), () => fakeResponse(200, enc("a\nb\nC\n"), { "X-RMO-Version": "2" }));
    assert.equal(new TextDecoder().decode(onlyServer.mergedBytes), "a\nb\nC\n");
    assert.equal(await base(enc("a\nb\nc\n"), enc("a\nb\nc\n"), () => fakeResponse(200, enc("a\nb\nc\n"), { "X-RMO-Version": "2" })), null);

    const crlf = await base(enc("a\r\nb\r\nc\r\n"), enc("A\r\nb\r\nc\r\n"), () =>
      fakeResponse(200, enc("a\r\nb\r\nC\r\n"), { "X-RMO-Version": "2" })
    );
    assert.equal(new TextDecoder().decode(crlf.mergedBytes), "A\r\nb\r\nC\r\n");

    const insertBoth = await base(enc("a\nb\nc\n"), enc("a\nX\nb\nc\n"), () =>
      fakeResponse(200, enc("a\nY\nb\nc\n"), { "X-RMO-Version": "2" })
    );
    assert.equal(insertBoth, null);
    const insertInReplace = await base(enc("a\nb\nc\nd\n"), enc("a\nb\nX\nc\nd\n"), () =>
      fakeResponse(200, enc("a\nB\nC\nd\n"), { "X-RMO-Version": "2" })
    );
    assert.equal(insertInReplace, null);

    // Boundary insertions sharing the start of a replaced/deleted block must be
    // preserved when splice applies the block change first.
    const insertAtReplaceStart = await base(enc("a\nb\nc\n"), enc("X\na\nb\nc\n"), () =>
      fakeResponse(200, enc("C2\nb\nc\n"), { "X-RMO-Version": "2" })
    );
    assert.equal(new TextDecoder().decode(insertAtReplaceStart.mergedBytes), "X\nC2\nb\nc\n");
    const replaceAtInsertStart = await base(enc("a\nb\nc\n"), enc("L\nb\nc\n"), () =>
      fakeResponse(200, enc("S\na\nb\nc\n"), { "X-RMO-Version": "2" })
    );
    assert.equal(new TextDecoder().decode(replaceAtInsertStart.mergedBytes), "S\nL\nb\nc\n");
    const insertAtDeleteStart = await base(enc("a\nb\nc\n"), enc("X\na\nb\nc\n"), () =>
      fakeResponse(200, enc("b\nc\n"), { "X-RMO-Version": "2" })
    );
    assert.equal(new TextDecoder().decode(insertAtDeleteStart.mergedBytes), "X\nb\nc\n");

    // Non-conflicting edge cases: missing local/base inputs.
    const onlyBaseSyncer = new Syncer({ apiBase: "/_rmo/api" }, new VirtualFS("/rpg", "/rpg/www", [], () => null), [], []);
    assert.equal(await (onlyBaseSyncer as any).tryAutoMergeWithServer("none.rpgsave", 1), null);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("chunked upload resumes on 409, reports progress and honors save.version", async () => {
  const prevFetch = (globalThis as any).fetch;
  try {
    const payload = new Uint8Array(600 * 1024);
    let seed = 123456789;
    for (let i = 0; i < payload.length; i++) {
      seed = (seed * 1664525 + 1013904223) >>> 0;
      payload[i] = seed >>> 24;
    }
    const chunkOffsets: number[] = [];
    let startBody: any = null;
    let resumeOnce = true;
    (globalThis as any).fetch = async (url: string, init: any) => {
      if (url.endsWith("/uploads") && init?.method === "POST") {
        startBody = JSON.parse(init.body);
        return fakeResponse(200, { id: "up1", received: 0 });
      }
      if (url.endsWith("/uploads/up1")) {
        const offset = Number(init.headers["X-RMO-Chunk-Offset"]);
        chunkOffsets.push(offset);
        if (resumeOnce) {
          resumeOnce = false;
          return fakeResponse(409, { received: 512 * 1024 });
        }
        return fakeResponse(200, { completed: true, save: { version: 7 } });
      }
      return fakeResponse(404, {});
    };
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
    const progressSeen: any[] = [];
    syncer.subscribe((s) => {
      if (s.progress) progressSeen.push({ ...s.progress });
    });
    vfs.writeFileBytes("/rpg/www/save/big.rpgsave", payload);
    (syncer as any).invalidateOps();
    await (syncer as any).run();
    assert.equal(syncer.snapshot().state, "synced");
    assert.equal(startBody.encoding, "");
    assert.equal(startBody.total_size, payload.length);
    assert.deepEqual(chunkOffsets, [0, 512 * 1024]);
    assert.ok(progressSeen.some((p) => p.sent === 0 && p.name === "big.rpgsave"));
    assert.equal(progressSeen[progressSeen.length - 1].total, payload.length);
    assert.equal(syncer.snapshot().progress, null);
    assert.equal((syncer as any).synced.get("big.rpgsave").version, 7);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("chunked upload failures surface invalid sessions, stalls and conflicts", async () => {
  const prevFetch = (globalThis as any).fetch;
  const bigPayload = () => {
    const payload = new Uint8Array(520 * 1024);
    let seed = 555;
    for (let i = 0; i < payload.length; i++) {
      seed = (seed * 1664525 + 1013904223) >>> 0;
      payload[i] = seed >>> 24;
    }
    return payload;
  };
  const runWith = async (fetchImpl: any) => {
    (globalThis as any).fetch = fetchImpl;
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
    (syncer as any).requestTimeoutMs = 50;
    vfs.writeFileBytes("/rpg/www/save/big.rpgsave", bigPayload());
    await (syncer as any).run();
    if ((syncer as any).timer !== null) {
      clearTimeout((syncer as any).timer);
      (syncer as any).timer = null;
    }
    return syncer;
  };
  try {
    let syncer = await runWith(async (url: string) => {
      if (url.endsWith("/uploads")) return { ...fakeResponse(200, { id: "" }), json: async () => ({}) };
      return fakeResponse(404, {});
    });
    assert.equal(syncer.snapshot().state, "error");
    assert.match(syncer.snapshot().message, /invalid upload session/i);

    syncer = await runWith(async (url: string) => {
      if (url.endsWith("/uploads")) return fakeResponse(200, { id: "up2", received: 0 });
      return fakeResponse(200, { received: 0, completed: false });
    });
    assert.equal(syncer.snapshot().state, "error");
    assert.match(syncer.snapshot().message, /stalled/i);

    syncer = await runWith(async (url: string) => {
      if (url.endsWith("/uploads")) return fakeResponse(200, { id: "up3", received: 0 });
      return fakeResponse(200, { completed: false });
    });
    assert.equal(syncer.snapshot().state, "error");
    assert.match(syncer.snapshot().message, /did not complete/i);

    syncer = await runWith(async (url: string) => {
      if (url.endsWith("/uploads")) return fakeResponse(200, { id: "up4", received: 0 });
      return fakeResponse(409, { received: -1 });
    });
    assert.equal(syncer.snapshot().state, "conflict");

    syncer = await runWith(async (url: string) => {
      if (url.endsWith("/uploads")) return fakeResponse(200, { id: "up5", received: 0 });
      return fakeResponse(500, { error: "disk full" });
    });
    assert.equal(syncer.snapshot().state, "error");
    assert.match(syncer.snapshot().message, /disk full/);

    syncer = await runWith(async (url: string) => {
      if (url.endsWith("/uploads")) {
        return {
          ...fakeResponse(200),
          json: async () => {
            throw new Error("bad");
          },
        };
      }
      return fakeResponse(404, {});
    });
    assert.match(syncer.snapshot().message, /invalid upload session/i);

    // Timeout on upload start reports a timed out request.
    syncer = await runWith(async (url: string, init: any) => {
      if (url.endsWith("/uploads")) {
        return await new Promise((_resolve, reject) => {
          init?.signal?.addEventListener("abort", () => reject(new Error("aborted")));
        });
      }
      return fakeResponse(404, {});
    });
    if ((syncer as any).timer !== null) {
      clearTimeout((syncer as any).timer);
      (syncer as any).timer = null;
    }
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("auth failure during conflict auto-merge keeps auth state", async () => {
  const prevFetch = (globalThis as any).fetch;
  try {
    (globalThis as any).fetch = async (_url: string, init: any = {}) => {
      if (init.method === "PUT") return fakeResponse(409, { version: 2, deleted: false });
      if (init.method === "GET") return fakeResponse(401, {});
      return fakeResponse(404, {});
    };
    const enc = (s: string) => new TextEncoder().encode(s);
    const initial = [{ name: "a.rpgsave", version: 1, bytes: enc("a\nb\nc\n") }];
    const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
    vfs.writeFileBytes("/rpg/www/save/a.rpgsave", enc("a\nb\nc\nL\n"));
    await (syncer as any).run();
    const snap = syncer.snapshot();
    assert.equal(snap.state, "auth");
    assert.equal(snap.conflictCount, 0);
    if ((syncer as any).timer !== null) clearTimeout((syncer as any).timer);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("conflict snapshot tracks local saves and async merge does not clobber them", async () => {
  const prevFetch = (globalThis as any).fetch;
  try {
    const enc = (s: string) => new TextEncoder().encode(s);
    const initial = [{ name: "a.rpgsave", version: 1, bytes: enc("a\nb\nc\n") }];
    const vfs = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
    (globalThis as any).fetch = async (_url: string, init: any = {}) => {
      if (init.method === "PUT") return fakeResponse(409, { version: 2, deleted: false });
      return fakeResponse(404, {});
    };
    vfs.writeFileBytes("/rpg/www/save/a.rpgsave", enc("a\nb\nc\nL\n"));
    await (syncer as any).run();
    assert.equal(syncer.snapshot().state, "conflict");
    assert.equal(new TextDecoder().decode(syncer.snapshot().conflict!.local!), "a\nb\nc\nL\n");

    // Game saves again while the conflict modal is open.
    vfs.writeFileBytes("/rpg/www/save/a.rpgsave", enc("a\nb\nc\nNEW\n"));
    syncer.markDirty("a.rpgsave");
    assert.equal(new TextDecoder().decode(syncer.snapshot().conflict!.local!), "a\nb\nc\nNEW\n");
    if ((syncer as any).timer !== null) {
      clearTimeout((syncer as any).timer);
      (syncer as any).timer = null;
    }

    let releaseGet: ((res: any) => void) | null = null;
    (globalThis as any).fetch = async (_url: string, init: any = {}) => {
      if (init.method === "GET" || !init.method) {
        return await new Promise((resolve) => {
          releaseGet = resolve;
        });
      }
      return fakeResponse(404, {});
    };
    const pending = syncer.resolveMergedConflict();
    await tick(0);
    assert.ok(releaseGet);
    // Save once more while the cloud copy is being downloaded for merging.
    vfs.writeFileBytes("/rpg/www/save/a.rpgsave", enc("a\nb\nc\nLATEST\n"));
    syncer.markDirty("a.rpgsave");
    releaseGet!(fakeResponse(200, enc("S\na\nb\nc\n"), { "X-RMO-Version": "3" }));
    assert.equal(await pending, false);
    assert.equal(new TextDecoder().decode(vfs.readFileBytes("/rpg/www/save/a.rpgsave")!), "a\nb\nc\nLATEST\n");
    if ((syncer as any).timer !== null) clearTimeout((syncer as any).timer);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("chunk upload 409 without offset progress stops instead of looping", async () => {
  const prevFetch = (globalThis as any).fetch;
  try {
    let chunks = 0;
    (globalThis as any).fetch = async (url: string) => {
      if (url.endsWith("/uploads")) return fakeResponse(200, { id: "up", received: 0 });
      if (url.includes("/uploads/")) {
        chunks++;
        return fakeResponse(409, { received: 0 });
      }
      return fakeResponse(404, {});
    };
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
    vfs.writeFileBytes("/rpg/www/save/big.rpgsave", new Uint8Array(520 * 1024));
    await (syncer as any).run();
    assert.equal(chunks, 1);
    assert.equal(syncer.snapshot().state, "conflict");
    if ((syncer as any).timer !== null) clearTimeout((syncer as any).timer);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("markAuthExpired transitions to auth state", () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  syncer.markAuthExpired();
  assert.equal(syncer.snapshot().state, "auth");
});

test("pause, cancelPending and retry transitions handle conflicts and lazy saves", async () => {
  const initial = [{ name: "lazy.rpgsave", version: 2 }];
  const loaderCalls: string[] = [];
  const vfs = new VirtualFS(
    "/rpg",
    "/rpg/www",
    initial,
    () => null,
    undefined,
    (name) => {
      loaderCalls.push(name);
      return { bytes: new Uint8Array([8]), version: 2 };
    }
  );
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, initial, []);
  vfs.onLocalChange = (name) => syncer.markDirty(name);
  vfs.onSaveLoaded = (name, bytes, version) => syncer.setLoadedFromServer(name, bytes, version);

  assert.equal((syncer as any).hasLocalChange("lazy.rpgsave"), false);
  assert.equal(syncer.cancelPending("lazy.rpgsave"), false);

  vfs.writeFileBytes("/rpg/www/save/lazy.rpgsave", new Uint8Array([9]));
  assert.equal(syncer.snapshot().pending, 1);
  assert.equal(syncer.cancelPending("lazy.rpgsave"), true);
  assert.equal(vfs.isLazySave("lazy.rpgsave"), true);
  assert.equal(syncer.snapshot().pending, 0);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/lazy.rpgsave") || []), [8]);
  assert.deepEqual(loaderCalls, ["lazy.rpgsave"]);
  assert.equal(syncer.snapshot().pending, 0);

  // Cancelling a recreated tombstoned file removes the local copy.
  const tombVfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const tombSyncer = new Syncer({ apiBase: "/_rmo/api" }, tombVfs, [], [{ name: "gone.rpgsave", version: 1 }]);
  tombVfs.writeFileBytes("/rpg/www/save/gone.rpgsave", new Uint8Array([2]));
  assert.equal(tombSyncer.snapshot().pending, 1);
  assert.equal(tombSyncer.cancelPending("gone.rpgsave"), true);
  assert.equal(tombVfs.readFileBytes("/rpg/www/save/gone.rpgsave"), null);
  assert.equal(tombSyncer.snapshot().pending, 0);

  const prevFetch = (globalThis as any).fetch;
  (globalThis as any).fetch = async () => fakeResponse(200, { version: 1 });
  try {
    tombSyncer.setPaused(true);
    tombVfs.writeFileBytes("/rpg/www/save/paused.rpgsave", new Uint8Array([1]));
    tombSyncer.markDirty("paused.rpgsave");
    assert.equal(tombSyncer.snapshot().state, "paused");
    assert.equal((tombSyncer as any).timer, null);
    tombSyncer.setPaused(false);
    assert.equal(tombSyncer.snapshot().state, "syncing");
    assert.equal(await tombSyncer.waitIdle(1000), true);

    // Two conflicts: cancelling one leaves the conflict state for the other.
    const conflictVfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const conflictSyncer = new Syncer({ apiBase: "/_rmo/api" }, conflictVfs, [], []);
    (globalThis as any).fetch = async () => fakeResponse(409, { version: 2, deleted: false });
    conflictVfs.writeFileBytes("/rpg/www/save/a.rpgsave", new Uint8Array([1]));
    conflictVfs.writeFileBytes("/rpg/www/save/b.rpgsave", new Uint8Array([2]));
    await (conflictSyncer as any).run();
    assert.equal(conflictSyncer.snapshot().conflictCount, 2);
    assert.equal(conflictSyncer.snapshot().state, "conflict");
    assert.equal(conflictSyncer.cancelPending("a.rpgsave"), true);
    assert.equal(conflictSyncer.snapshot().conflictCount, 1);
    assert.equal(conflictSyncer.snapshot().conflict?.name, "b.rpgsave");
    assert.equal(conflictSyncer.snapshot().state, "conflict");
    if ((conflictSyncer as any).timer !== null) {
      clearTimeout((conflictSyncer as any).timer);
      (conflictSyncer as any).timer = null;
    }
    conflictSyncer.setPaused(true);
    assert.equal(conflictSyncer.snapshot().state, "paused");
    conflictSyncer.setPaused(false);
    assert.equal(conflictSyncer.snapshot().state, "conflict");
    if ((conflictSyncer as any).timer !== null) {
      clearTimeout((conflictSyncer as any).timer);
      (conflictSyncer as any).timer = null;
    }

    assert.equal(await conflictSyncer.waitIdle(20), false);
    conflictSyncer.setPaused(true);
    assert.equal(await conflictSyncer.waitIdle(20), false);
    conflictSyncer.setPaused(false);
    (conflictSyncer as any).conflicts = [];
    (conflictSyncer as any).conflicted.clear();
    (conflictSyncer as any).setState("syncing");
    if ((conflictSyncer as any).timer !== null) {
      clearTimeout((conflictSyncer as any).timer);
      (conflictSyncer as any).timer = null;
    }
    assert.equal(await conflictSyncer.waitIdle(60), false);

    let retried = 0;
    const retrySyncer = new Syncer({ apiBase: "/_rmo/api" }, new VirtualFS("/rpg", "/rpg/www", [], () => null), [], []);
    const origSyncNow = retrySyncer.syncNow.bind(retrySyncer);
    retrySyncer.syncNow = () => {
      retried++;
      origSyncNow();
    };
    retrySyncer.retryNow();
    assert.equal(retried, 0);
    (retrySyncer as any).setState("error", "failed");
    retrySyncer.retryNow();
    assert.equal(retried, 1);
    if ((retrySyncer as any).timer !== null) clearTimeout((retrySyncer as any).timer);

    const pausedSyncer = new Syncer({ apiBase: "/_rmo/api" }, new VirtualFS("/rpg", "/rpg/www", [], () => null), [], []);
    pausedSyncer.setPaused(true);
    pausedSyncer.syncNow();
    assert.equal(pausedSyncer.isPaused(), false);
    assert.equal(pausedSyncer.snapshot().state, "syncing");
    if ((pausedSyncer as any).timer !== null) clearTimeout((pausedSyncer as any).timer);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("BroadcastChannel peer messages and journal ack refresh handle edge cases", async () => {
  const prevBC = (globalThis as any).BroadcastChannel;
  const prevFetch = (globalThis as any).fetch;
  const store = installLocalStorage();
  try {
    const instances: any[] = [];
    class FakeBC {
      onmessage: ((ev: any) => void) | null = null;
      posted: any[] = [];
      fail = false;
      constructor(public name: string) {
        instances.push(this);
      }
      postMessage(data: any) {
        if (this.fail) throw new Error("closed");
        this.posted.push(data);
      }
    }
    (globalThis as any).BroadcastChannel = FakeBC;
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const syncer = new Syncer({ apiBase: "/_rmo/api", game: { key: "g" }, user: { id: 2 } }, vfs, [], []);
    const channel = instances[0];
    assert.equal(channel.name, "rmo-sync:2:g");

    let pulls = 0;
    (globalThis as any).fetch = async (url: string) => {
      if (url.endsWith("/files")) {
        pulls++;
        return fakeResponse(200, { files: [] });
      }
      return fakeResponse(404, {});
    };
    channel.onmessage({ data: { type: "other", tab: "x" } });
    channel.onmessage({ data: { type: "files", tab: (syncer as any).tabId } });
    assert.equal(pulls, 0);
    channel.onmessage({ data: { type: "files", tab: "peer" } });
    await tick(10);
    assert.equal(pulls, 1);

    (syncer as any).setState("syncing");
    channel.onmessage({ data: { type: "files", tab: "peer" } });
    assert.equal((syncer as any).peerChanged, true);
    (globalThis as any).fetch = async (url: string, init: any) => {
      if (url.endsWith("/files")) {
        pulls++;
        return fakeResponse(200, { files: [] });
      }
      if (init?.method === "PUT") return fakeResponse(200, { version: 2 });
      return fakeResponse(404, {});
    };
    vfs.writeFileBytes("/rpg/www/save/a.rpgsave", new Uint8Array([7, 8]));
    (syncer as any).invalidateOps();
    await (syncer as any).run();
    await tick(10);
    assert.equal(pulls, 2);
    // Matches the acknowledged upload, so no journal entry remains.
    assert.equal(store.has("__rmo_journal_v1__:a.rpgsave"), false);
    // A local change after the acknowledged bytes rewrites the journal.
    const ackOp = { name: "a.rpgsave", kind: "put", data: new Uint8Array([7, 8]), base: 0 };
    vfs.setLocalFile("a.rpgsave", new Uint8Array([9, 9, 9]));
    (syncer as any).refreshJournalAfterAck(ackOp);
    assert.equal(store.has("__rmo_journal_v1__:a.rpgsave"), true);
    const journal = JSON.parse(store.get("__rmo_journal_v1__:a.rpgsave")!);
    assert.equal(journal.name, "a.rpgsave");
    // A still-matching delete acknowledgement removes the journal.
    vfs.deleteLocalFile("a.rpgsave");
    (syncer as any).refreshJournalAfterAck({ name: "a.rpgsave", kind: "delete", base: 1 });
    assert.equal(store.has("__rmo_journal_v1__:a.rpgsave"), false);

    const postedBefore = channel.posted.length;
    (syncer as any).notifyPeers("a.rpgsave");
    assert.equal(channel.posted.length, postedBefore + 1);
    const lastPost = channel.posted[channel.posted.length - 1];
    assert.equal(lastPost.type, "files");
    assert.equal(lastPost.name, "a.rpgsave");
    channel.fail = true;
    assert.doesNotThrow(() => (syncer as any).notifyPeers());

    (globalThis as any).BroadcastChannel = function ThrowingBC() {
      throw new Error("unsupported");
    };
    const fallback = new Syncer({ apiBase: "/_rmo/api", game: { key: "g" } }, vfs, [], []);
    assert.equal((fallback as any).channel, null);
    assert.doesNotThrow(() => (fallback as any).notifyPeers());

    // Unavailable/blocked IndexedDB is handled gracefully.
    (globalThis as any).indexedDB = {
      open() {
        throw new Error("blocked");
      },
    };
    const blockedVfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const blocked = new Syncer({ apiBase: "/_rmo/api" }, blockedVfs, [], []);
    blockedVfs.writeFileBytes("/rpg/www/save/b.rpgsave", new Uint8Array(1_100_000));
    assert.doesNotThrow(() => (blocked as any).writeJournal("b.rpgsave"));
    await tick(5);
    delete (globalThis as any).indexedDB;
  } finally {
    if (prevBC === undefined) delete (globalThis as any).BroadcastChannel;
    else (globalThis as any).BroadcastChannel = prevBC;
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("batch conflict resolution adopts cloud versions for all queued conflicts", async () => {
  const posts: string[] = [];
  (globalThis as any).fetch = async (url: string, init: any = {}) => {
    if (init.method === "POST" || init.method === "PUT") {
      posts.push(String(url));
      return fakeResponse(409, { version: 2, deleted: false });
    }
    if (init.method === "GET" || !init.method) {
      return fakeResponse(200, new Uint8Array([9]), { "X-RMO-Version": "3" });
    }
    return fakeResponse(200, { version: 1 });
  };
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  vfs.writeFileBytes("/rpg/www/save/a.rpgsave", new Uint8Array([1]));
  vfs.writeFileBytes("/rpg/www/save/b.rpgsave", new Uint8Array([2]));
  await (syncer as any).run();
  assert.equal(syncer.snapshot().conflictCount, 2);
  const ok = await syncer.resolveUseServerAll();
  assert.equal(ok, true);
  const snap = syncer.snapshot();
  assert.equal(snap.conflictCount, 0);
  assert.equal(snap.conflict, null);
  assert.equal(snap.state, "synced");
  assert.deepEqual(Array.from(vfs.files.get("a.rpgsave") || []), [9]);
  assert.deepEqual(Array.from(vfs.files.get("b.rpgsave") || []), [9]);
  assert.ok(posts.length >= 2);
});

test("batch conflict resolution overwrites the cloud with all local versions", async () => {
  const posts: string[] = [];
  (globalThis as any).fetch = async (url: string, init: any = {}) => {
    if (init.method === "POST" || init.method === "PUT") {
      posts.push(String(url));
      if (posts.length <= 2) return fakeResponse(409, { version: 2, deleted: false });
      return fakeResponse(200, { version: 3 });
    }
    return fakeResponse(200, { files: [] });
  };
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  vfs.writeFileBytes("/rpg/www/save/a.rpgsave", new Uint8Array([1]));
  vfs.writeFileBytes("/rpg/www/save/b.rpgsave", new Uint8Array([2]));
  await (syncer as any).run();
  assert.equal(syncer.snapshot().conflictCount, 2);
  syncer.resolveOverwriteAll();
  await syncer.waitIdle(1000);
  const snap = syncer.snapshot();
  assert.equal(snap.conflictCount, 0);
  assert.equal(snap.state, "synced");
  assert.equal(posts.length, 4);
});

test("local writes keep error backoff and partial remote pulls still notify", async () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  (syncer as any).state = "error";
  const guardTimer = setTimeout(() => {}, 1000);
  (syncer as any).timer = guardTimer;
  vfs.writeFileBytes("/rpg/www/save/a.rpgsave", new Uint8Array([1]));
  syncer.markDirty("a.rpgsave");
  assert.equal((syncer as any).timer, guardTimer);
  clearTimeout(guardTimer);
  (syncer as any).timer = null;

  const initial = [
    { name: "a.rpgsave", version: 1, bytes: new Uint8Array([1]) },
    { name: "b.rpgsave", version: 1, bytes: new Uint8Array([2]) },
  ];
  const vfs2 = new VirtualFS("/rpg", "/rpg/www", initial, () => null);
  const syncer2 = new Syncer({ apiBase: "/_rmo/api" }, vfs2, initial, []);
  const notified: string[][] = [];
  syncer2.onRemoteFilesChanged = (names) => notified.push(names);
  (globalThis as any).fetch = async (url: string) => {
    if (url.endsWith("/files")) {
      return fakeResponse(200, {
        files: [
          { name: "a.rpgsave", version: 2 },
          { name: "b.rpgsave", version: 2 },
        ],
      });
    }
    if (url.endsWith("/a.rpgsave")) return fakeResponse(200, new Uint8Array([9]), { "X-RMO-Version": "2" });
    throw new Error("network down");
  };
  await syncer2.pullRemote();
  assert.deepEqual(notified, [["a.rpgsave"]]);
  assert.deepEqual(Array.from(vfs2.readFileBytes("/rpg/www/save/a.rpgsave")!), [9]);
  assert.deepEqual(Array.from(vfs2.readFileBytes("/rpg/www/save/b.rpgsave")!), [2]);
});

test("sync run reschedules pending work after the guard limit", async () => {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const syncer = new Syncer({ apiBase: "/_rmo/api" }, vfs, [], []);
  vfs.writeFileBytes("/rpg/www/save/a.rpgsave", new Uint8Array([1]));
  (syncer as any).execute = async () => true;
  await (syncer as any).run();
  assert.equal(syncer.snapshot().state, "syncing");
  assert.notEqual((syncer as any).timer, null);
  clearTimeout((syncer as any).timer);
  (syncer as any).timer = null;
});
