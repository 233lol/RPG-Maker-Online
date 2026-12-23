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

test("start recovers local journal entries and drops stale or invalid ones", async () => {
  const store = installLocalStorage();
  const encode = (name: string, rec: any) => store.set("__rmo_journal_v1__:" + name, JSON.stringify(rec));
  // Valid recreation of a file modified since boot.
  encode("kept.rpgsave", { name: "kept.rpgsave", deleted: false, baseVersion: 1, data: Buffer.from([9, 8]).toString("base64") });
  // Stale base version is discarded.
  encode("stale.rpgsave", { name: "stale.rpgsave", deleted: false, baseVersion: 99, data: Buffer.from([1]).toString("base64") });
  // Deleting a server file that is no longer at that version is discarded.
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
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/stale.rpgsave") || []), [2]);
  assert.deepEqual(Array.from(vfs.readFileBytes("/rpg/www/save/del.rpgsave") || []), [3]);
  assert.equal(store.has("__rmo_journal_v1__:bad.rpgsave"), false);
  assert.equal(store.has("__rmo_journal_v1__:stale.rpgsave"), false);
  assert.equal(await syncer.waitIdle(1000), true);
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
