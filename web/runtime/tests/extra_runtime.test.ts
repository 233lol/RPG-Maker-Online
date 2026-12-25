import test from "node:test";
import assert from "node:assert/strict";
import { Buffer } from "buffer";
import { createFS } from "../src/fs.ts";
import { VirtualFS } from "../src/vfs.ts";
import { decodeValue, encodeValue, encodeValueAsync, utf8ByteLength } from "../src/storage_sync.ts";
import { installStorageScope } from "../src/scope_storage.ts";

function makeFS() {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const warnings: string[] = [];
  const fs = createFS(vfs, (m) => warnings.push(m));
  return { vfs, fs, warnings };
}

test("fs sync errors and descriptors cover boundary cases", () => {
  const { fs } = makeFS();
  assert.equal(fs.existsSync("/rpg/www/nope"), false);
  assert.throws(() => fs.accessSync("/rpg/www/nope"), /ENOENT/);
  assert.throws(() => fs.openSync("/rpg/www/nope", "r"), /ENOENT/);
  const dir = "/rpg/www/save/dir";
  fs.mkdirSync(dir, { recursive: true });
  assert.throws(() => fs.openSync(dir, "w"), /EISDIR/);
  fs.writeFileSync("/rpg/www/save/a.txt", "hello");
  assert.throws(() => fs.openSync("/rpg/www/save/a.txt", "wx"), /EEXIST/);
  assert.throws(() => fs.closeSync(9999), /EBADF/);
  assert.throws(() => fs.fsyncSync(9999), /EBADF/);
  assert.throws(() => fs.fdatasyncSync(9999), /EBADF/);

  const fd = fs.openSync("/rpg/www/save/a.txt", "r+");
  const buf = Buffer.alloc(4);
  assert.throws(() => fs.readSync(fd, buf, -1, 2, null), /out of range/);
  assert.throws(() => fs.readSync(fd, buf, 0, 2, -1), /out of range/);
  assert.equal(fs.readSync(fd, buf, 0, 2, 2), 2);
  assert.equal(buf.subarray(0, 2).toString(), "ll");
  assert.equal(fs.readSync(fd, buf, 0, 2, 100), 0);
  assert.equal(fs.writeSync(fd, Buffer.from("XY"), 0, 2, 1), 2);
  assert.equal(fs.readFileSync("/rpg/www/save/a.txt", "utf8"), "hXYlo");
  fs.fsyncSync(fd);
  fs.fdatasyncSync(fd);
  fs.closeSync(fd);

  const afd = fs.openSync("/rpg/www/save/append.txt", "a");
  assert.equal(fs.writeSync(afd, "one"), 3);
  assert.equal(fs.writeSync(afd, Buffer.from("two"), 0, 3, null), 3);
  fs.closeSync(afd);
  assert.equal(fs.readFileSync("/rpg/www/save/append.txt", "utf8"), "onetwo");
  assert.equal(fs.readFileSync("/rpg/www/save/append.txt", { encoding: "utf8" }), "onetwo");
  assert.deepEqual(Array.from(fs.readFileSync("/rpg/www/save/append.txt") as Uint8Array), [111, 110, 101, 116, 119, 111]);
  fs.symlinkSync("a.txt", "/rpg/www/save/alink.txt");
  assert.equal(fs.readlinkSync("/rpg/www/save/alink.txt"), "a.txt");
  assert.throws(() => fs.readlinkSync("/rpg/www/save/a.txt"), /EINVAL/);
  assert.equal(fs.realpathSync("/rpg/www/save/a.txt"), "/rpg/www/save/a.txt");
  assert.equal(fs.realpathSync.native("/rpg/www/save/a.txt"), "/rpg/www/save/a.txt");
  const snap = fs.statSync("/rpg/www/save/a.txt", { bigint: true });
  assert.equal(snap.isFile(), true);
  assert.equal(JSON.parse(JSON.stringify(fs.statSync("/rpg/www/save/a.txt"))).size, 5);
});

test("fs callback API and promise API success and error paths", async () => {
  const { fs } = makeFS();
  const cb = <T>(fn: (resolve: (v: T) => void, reject: (e: any) => void) => void) =>
    new Promise<T>((resolve, reject) => fn(resolve, reject));
  await cb<void>((resolve, reject) => fs.writeFile("/rpg/www/save/cb.txt", "hello", (err: any) => (err ? reject(err) : resolve())));
  const content = await cb<string>((resolve, reject) =>
    fs.readFile("/rpg/www/save/cb.txt", "utf8", (err: any, data: string) => (err ? reject(err) : resolve(data)))
  );
  assert.equal(content, "hello");
  await new Promise<void>((resolve) =>
    fs.appendFile("/rpg/www/save/cb.txt", "!", (err: any) => {
      assert.equal(err, null);
      resolve();
    })
  );
  await new Promise<void>((resolve) =>
    fs.exists("/rpg/www/save/cb.txt", (exists: boolean) => {
      assert.equal(exists, true);
      resolve();
    })
  );
  await cb<void>((resolve) => fs.access("/rpg/www/save/cb.txt", 0, () => resolve()));
  await assert.rejects(cb<void>((_resolve, reject) => fs.access("/rpg/www/missing", 0, (err: any) => reject(err))));
  await assert.rejects(cb<void>((_resolve, reject) => fs.readFile("/rpg/www/missing", (err: any) => reject(err))));

  const fd = fs.openSync("/rpg/www/save/cb.txt", "r+");
  const buf = Buffer.alloc(2);
  const read = await cb<number>((resolve, reject) =>
    fs.read(fd, buf, { offset: 0, length: 2, position: 1 }, (err: any, n: number) => (err ? reject(err) : resolve(n)))
  );
  assert.equal(read, 2);
  assert.equal(buf.toString(), "el");
  assert.throws(() => fs.read(fd, buf, -1, 1, null));
  assert.equal(await cb<number>((resolve, reject) => fs.write(fd, "Z", 0, (err: any, n: number) => (err ? reject(err) : resolve(n)))), 1);
  fs.closeSync(fd);

  const stats = await fs.promises.stat("/rpg/www/save/cb.txt");
  assert.equal(stats.isFile(), true);
  await fs.promises.writeFile("/rpg/www/save/promise.txt", "promise");
  assert.equal(await fs.promises.readFile("/rpg/www/save/promise.txt", "utf8"), "promise");
  await fs.promises.mkdir("/rpg/www/save/pdir", { recursive: true });
  await fs.promises.copyFile("/rpg/www/save/promise.txt", "/rpg/www/save/pdir/copy.txt");
  await fs.promises.rename("/rpg/www/save/pdir/copy.txt", "/rpg/www/save/pdir/moved.txt");
  assert.equal((await fs.promises.readdir("/rpg/www/save/pdir")).join(","), "moved.txt");
  await assert.rejects(fs.promises.readFile("/rpg/www/save/missing"));
  await fs.promises.rm("/rpg/www/save/promise.txt");
  await fs.promises.rm("/rpg/www/save/pdir", { recursive: true });
});

test("fs streams cover errors, pipe, pause/resume, destroy and append modes", async () => {
  const { fs, vfs } = makeFS();
  fs.mkdirSync("/rpg/www/save", { recursive: true });
  fs.writeFileSync("/rpg/www/save/in.txt", "abcdef");

  // Missing source emits an error.
  const missingErr = await new Promise<Error>((resolve) => {
    const rs = fs.createReadStream("/rpg/www/save/missing.txt");
    rs.on("error", (err: Error) => resolve(err));
  });
  assert.match(missingErr.message, /ENOENT/);

  // Pause/resume and pipe to a write stream.
  const data: any[] = [];
  const outPath = "/rpg/www/save/out.txt";
  const ws = fs.createWriteStream(outPath, { flags: "a", encoding: "utf8" });
  ws.write("abcd");
  await new Promise<void>((resolve) => ws.on("open", () => resolve()));
  const rs = fs.createReadStream("/rpg/www/save/in.txt", { start: 1, end: 4, highWaterMark: 2 });
  rs.on("data", (c: any) => data.push(c));
  rs.on("open", () => rs.pause());
  rs.on("end", () => {
    assert.ok(data.length > 0);
    rs.destroy();
    rs.destroy();
    ws.end(() => resolve());
  });
  await new Promise<void>((resolve) => setTimeout(resolve, 60));
  assert.equal(vfs.readFileBytes(outPath)!.length, 4);
  assert.equal(new TextDecoder().decode(vfs.readFileBytes(outPath)!), "abcd");

  // Pipe helper.
  const dest = {
    chunks: [] as string[],
    write(c: any) {
      this.chunks.push(String(c));
    },
    endCalled: false,
    end() {
      this.endCalled = true;
    },
  };
  const source = fs.createReadStream("/rpg/www/save/in.txt", "utf8");
  source.pipe(dest);
  await new Promise((resolve) => setTimeout(resolve, 60));
  assert.equal(dest.chunks.join(""), "abcdef");
  assert.equal(dest.endCalled, true);

  // Write stream error paths.
  const existingErr = await new Promise<Error>((resolve) => {
    const w = fs.createWriteStream("/rpg/www/save/in.txt", { flags: "wx" });
    w.on("error", (err: Error) => resolve(err));
  });
  assert.match(existingErr.message, /EEXIST/);

  const w2 = fs.createWriteStream("/rpg/www/save/w2.txt");
  await new Promise<void>((resolve) => w2.on("open", () => resolve()));
  w2.cork();
  w2.uncork();
  w2.setTimeout(1);
  w2.write("a", "utf8", () => {});
  w2.end(() => {});
  w2.write("late", (err: Error) => assert.match(err.message, /write after end/));
  await new Promise((resolve) => setTimeout(resolve, 20));
  w2.destroy();
  w2.destroy();

  const w3 = fs.createWriteStream("/rpg/www/save/w3.txt");
  w3.destroy(new Error("boom"));
});

test("fs watch async iterator receives events and abort closes it", async () => {
  const { fs } = makeFS();
  fs.mkdirSync("/rpg/www/save", { recursive: true });
  fs.writeFileSync("/rpg/www/save/w.txt", "a");
  const controller = new AbortController();
  const events: any[] = [];
  const iterator = fs.promises.watch("/rpg/www/save/w.txt", { signal: controller.signal });
  const consumer = (async () => {
    for await (const ev of iterator) {
      events.push(ev);
      if (events.length === 1) controller.abort();
    }
  })();
  await new Promise((r) => setTimeout(r, 5));
  fs.writeFileSync("/rpg/www/save/w.txt", "b");
  await consumer;
  assert.equal(events.length, 1);
  assert.equal(events[0].filename, "w.txt");

  const aborted = new AbortController();
  aborted.abort();
  const iter2 = fs.promises.watch("/rpg/www/save/w.txt", { signal: aborted.signal });
  const res = await iter2.next();
  assert.equal(res.done, true);

  const watch = fs.watch("/rpg/www/save", { recursive: true }, () => {});
  watch.ref?.();
  watch.unref?.();
  watch.close();
  fs.watchFile("/rpg/www/save/w.txt", () => {});
  fs.unwatchFile("/rpg/www/save/w.txt");
});

test("storage codec handles failure and fallback branches", async () => {
  assert.equal(utf8ByteLength("aé中😀"), 1 + 2 + 3 + 4);
  // Unpaired surrogates count as 3-byte replacements.
  assert.equal(utf8ByteLength("\ud800x"), 4);
  assert.equal(utf8ByteLength("a\udc00"), 4);

  const objWithThrowingGetter = {};
  Object.defineProperty(objWithThrowingGetter, "bad", {
    enumerable: true,
    get() {
      throw new Error("nope");
    },
  });
  const encodedThrowing = JSON.parse(JSON.stringify(encodeValue(objWithThrowingGetter)));
  assert.deepEqual(decodeValue(encodedThrowing), { bad: undefined });
  assert.equal(encodeValue(() => 1).$rmo, "undef");
  assert.equal(encodeValue(Symbol("s")).$rmo, "undef");

  const encodedArray = encodeValue([1, undefined, new Date(0)]);
  assert.equal(encodedArray.$rmo, "arr");
  assert.deepEqual(Array.from(encodedArray.v.map((x: any) => x.$rmo ?? x)), [1, "undef", "date"]);

  assert.equal(decodeValue({ $rmo: "bigint", v: "not-a-number" }), 0);
  assert.equal(decodeValue({ $rmo: "re", v: ["[", ""] }).source, "(?:)");
  assert.deepEqual(decodeValue({ $rmo: "arr", v: "nope" }), []);
  assert.deepEqual(decodeValue({ $rmo: "obj", v: { a: 1, b: { $rmo: "undef" } } }), { a: 1, b: undefined });
  const map = decodeValue({ $rmo: "map", v: [[1, 2], "bad"] });
  assert.equal(map.get(1), 2);
  const set = decodeValue({ $rmo: "set", v: [1, { $rmo: "undef" }] });
  assert.equal(set.has(1), true);
  assert.equal(set.size, 2);
  const ab = decodeValue({ $rmo: "ab", v: encodeValue(new ArrayBuffer(3)).v });
  assert.equal(ab.byteLength, 3);
  const badTA = decodeValue({ $rmo: "ta", c: "MissingCtor", v: "" });
  assert.equal(badTA.byteLength, 0);
  const ta = decodeValue({ $rmo: "ta", c: "Uint16Array", v: encodeValue(new Uint16Array([258])).v });
  assert.equal(ta[0], 258);
  assert.equal(decodeValue({ $rmo: "unknown", v: 1 }).$rmo, "unknown");
  assert.equal(decodeValue(null), null);

  const asyncEncoded = await encodeValueAsync({
    map: new Map([[{ k: 1 }, new Set([1, { nested: true }])]]),
    arr: [1, undefined, new Date(5)],
    blob: new Blob(["xy"], { type: "text/plain" }),
  });
  const decoded = decodeValue(JSON.parse(JSON.stringify(asyncEncoded)));
  assert.ok(decoded.map instanceof Map);
  assert.ok(decoded.blob instanceof Blob);
  assert.deepEqual(Array.from(new Uint8Array(await decoded.blob.arrayBuffer())), [120, 121]);
  const cyclic: any = { a: 1 };
  cyclic.self = cyclic;
  const asyncCyclic = await encodeValueAsync(cyclic);
  assert.equal(asyncCyclic.v.self.$rmo, "undef");
  const asyncObj = await encodeValueAsync(objWithThrowingGetter);
  assert.equal(asyncObj.v.bad.$rmo, "undef");

  const previousFile = (globalThis as any).File;
  const previousBlob = (globalThis as any).Blob;
  try {
    (globalThis as any).File = function FakeFile(parts: any[], name: string, opts: any) {
      return { fakeFile: true, name, opts, size: parts[0].length };
    };
    const decodedFile = decodeValue({ $rmo: "blob", f: "x.txt", t: "text/plain", v: "eA==" });
    assert.equal(decodedFile.fakeFile, true);
    (globalThis as any).File = undefined;
    (globalThis as any).Blob = undefined;
    assert.deepEqual(Array.from(decodeValue({ $rmo: "blob", v: "eA==" }) as Uint8Array), [120]);
  } finally {
    if (previousFile === undefined) delete (globalThis as any).File;
    else (globalThis as any).File = previousFile;
    if (previousBlob === undefined) delete (globalThis as any).Blob;
    else (globalThis as any).Blob = previousBlob;
  }
});

test("scoped storage handles property access, deletion and key edge cases", () => {
  const map = new Map<string, string>();
  const raw = {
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
      map.set(k, v);
    },
    removeItem(k: string) {
      map.delete(k);
    },
    clear() {
      map.clear();
    },
  };
  const win: any = {
    dispatchEvent: () => true,
    localStorage: raw,
    sessionStorage: raw,
  };
  (globalThis as any).window = win;
  installStorageScope("g1", "/play/g1");
  const local: any = win.localStorage;
  local.foo = "bar";
  assert.equal(local.foo, "bar");
  assert.equal("foo" in local, true);
  assert.equal("missing" in local, false);
  local.key(-1);
  local.key(99);
  local.key(0.9);
  assert.equal(local.key(NaN), null);
  assert.equal(local.key(0), "foo");
  delete local.foo;
  assert.equal(local.foo, null);
  assert.equal("foo" in local, false);
  local.setItem("x", 123 as any);
  assert.equal(local.getItem("x"), "123");
  assert.equal(Object.getOwnPropertyDescriptor(local, "missing"), undefined);
  assert.equal(Object.getOwnPropertyDescriptor(local, "x")?.value, "123");
  delete local.notThere;
  assert.equal(Object.getOwnPropertyDescriptor(local, "x")?.enumerable, true);
  assert.deepEqual(Object.keys(local), ["x"]);
  local.clear();

  // Host mode and missing storage APIs are harmless no-ops.
  installStorageScope("g1", "");
  const broken: any = { dispatchEvent: () => true };
  Object.defineProperty(broken, "localStorage", {
    get() {
      throw new Error("blocked");
    },
  });
  Object.defineProperty(broken, "sessionStorage", {
    get() {
      throw new Error("blocked");
    },
  });
  Object.defineProperty(broken, "indexedDB", {
    get() {
      throw new Error("blocked");
    },
  });
  (globalThis as any).window = broken;
  assert.doesNotThrow(() => installStorageScope("g2", "/play/g2"));
  delete (globalThis as any).window;
});

test("fs.openSync honors numeric Node flags and file access modes", () => {
  const O_WRONLY = 1;
  const O_RDWR = 2;
  const O_CREAT = 64;
  const O_EXCL = 128;
  const O_TRUNC = 512;
  const O_APPEND = 1024;
  const { fs } = makeFS();
  const p = "/rpg/www/save/flags.txt";
  fs.writeFileSync(p, "hello");
  // O_WRONLY without O_TRUNC must not clear the file.
  const wfd = fs.openSync(p, O_WRONLY);
  assert.throws(() => fs.readSync(wfd, Buffer.alloc(1), 0, 1, 0), /EBADF/);
  fs.closeSync(wfd);
  assert.equal(fs.readFileSync(p, "utf8"), "hello");
  // O_RDWR on a missing file fails; O_CREAT creates it.
  const missing = "/rpg/www/save/created.txt";
  assert.throws(() => fs.openSync(missing, O_RDWR), /ENOENT/);
  const cfd = fs.openSync(missing, O_RDWR | O_CREAT | O_EXCL);
  fs.writeSync(cfd, "hi", 0);
  fs.closeSync(cfd);
  assert.equal(fs.readFileSync(missing, "utf8"), "hi");
  assert.throws(() => fs.openSync(missing, O_WRONLY | O_CREAT | O_EXCL), /EEXIST/);
  // O_APPEND appends at EOF and O_TRUNC clears only when write+truncate.
  const afd = fs.openSync(missing, O_WRONLY | O_APPEND);
  fs.writeSync(afd, "!");
  fs.closeSync(afd);
  assert.equal(fs.readFileSync(missing, "utf8"), "hi!");
  const rfd = fs.openSync(missing, 0);
  assert.throws(() => fs.writeSync(rfd, "x"), /EBADF/);
  fs.closeSync(rfd);
  const tfd = fs.openSync(missing, O_WRONLY | O_TRUNC);
  fs.closeSync(tfd);
  assert.equal(fs.readFileSync(missing, "utf8"), "");
});
