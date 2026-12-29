import test from "node:test";
import assert from "node:assert/strict";
import nodeCrypto from "node:crypto";
import nodeZlib from "node:zlib";
import { cryptoShim } from "../src/crypto.ts";
import { querystringShim, urlShim } from "../src/url_shim.ts";
import { PassThrough, Readable, Transform, Writable, pipeline } from "../src/stream.ts";
import { zlibShim } from "../src/zlib.ts";
import { httpShim, httpsShim, netShim, dnsShim } from "../src/net_shim.ts";

test("crypto createHash/createHmac match Node crypto", () => {
  for (const alg of ["md5", "sha1", "sha256", "sha384", "sha512", "sha3-224", "sha3-256", "sha3-384", "sha3-512"]) {
    for (const input of ["", "abc", "你好 RPG Maker", "x".repeat(200)]) {
      const expected = nodeCrypto.createHash(alg).update(input).digest("hex");
      assert.equal(cryptoShim.createHash(alg).update(input).digest("hex"), expected);
      const partial = cryptoShim.createHash(alg).update(input.slice(0, 2)).update(input.slice(2));
      assert.equal(partial.digest("base64"), nodeCrypto.createHash(alg).update(input).digest("base64"));
    }
    const expectedHmac = nodeCrypto.createHmac(alg, "secret").update("payload").digest("hex");
    assert.equal(cryptoShim.createHmac(alg, "secret").update("payload").digest("hex"), expectedHmac);
  }
  assert.equal(cryptoShim.timingSafeEqual(Buffer.from("abc"), Buffer.from("abc")), true);
  assert.equal(cryptoShim.timingSafeEqual(Buffer.from("abc"), Buffer.from("abd")), false);
  const rb = cryptoShim.randomBytes(8);
  assert.equal(rb.length, 8);
  const fill = Buffer.alloc(4);
  assert.equal(cryptoShim.randomFillSync(fill), fill);
  assert.match(cryptoShim.randomUUID(), /^[0-9a-f-]{36}$/);
});

test("stream shim supports PassThrough, Transform, Readable.from and pipeline", async () => {
  const chunks: string[] = [];
  await new Promise<void>((resolve, reject) => {
    const pt = new PassThrough();
    pt.on("data", (c: any) => chunks.push(String(c)));
    pt.on("error", reject);
    pt.on("end", () => resolve());
    pt.write("a");
    pt.end("b");
  });
  assert.deepEqual(chunks, ["a", "b"]);

  const upper = await new Promise<string>((resolve, reject) => {
    const tr = new Transform({
      transform(chunk: any, _enc: string, cb: (err?: Error | null, data?: any) => void) {
        cb(null, String(chunk).toUpperCase());
      },
    });
    let out = "";
    tr.on("data", (c: any) => (out += String(c)));
    tr.on("end", () => resolve(out));
    tr.on("error", reject);
    tr.write("hi");
    tr.end("!");
  });
  assert.equal(upper, "HI!");

  const fromChunks: any[] = [];
  for await (const item of Readable.from(["x", "y"]) as any) fromChunks.push(item);
  assert.deepEqual(fromChunks, ["x", "y"]);

  const collected: string[] = [];
  const sink = new Writable({
    write(chunk: any, _enc: string, cb: (err?: Error | null) => void) {
      collected.push(String(chunk));
      cb();
    },
  });
  const psrc = new PassThrough();
  const pipedPromise = pipeline(psrc, sink) as Promise<void>;
  psrc.end("piped");
  await pipedPromise;
  assert.deepEqual(collected, ["piped"]);

  const src = new Readable();
  const dest = new PassThrough();
  const piped: string[] = [];
  dest.on("data", (c: any) => piped.push(String(c)));
  src.pipe(dest);
  src.push("z");
  src.push(null);
  assert.deepEqual(piped, ["z"]);
});

test("crypto AES cipher and pbkdf2 match Node crypto", () => {
  for (const alg of [
    "aes-128-cbc",
    "aes-192-cbc",
    "aes-256-cbc",
    "aes-128-ecb",
    "aes-256-ctr",
    "aes-128-cfb",
    "aes-256-cfb8",
    "aes-192-ofb",
  ]) {
    const bits = Number(/aes-(\d+)/.exec(alg)![1]);
    const key = nodeCrypto.randomBytes(bits / 8);
    const iv = alg.endsWith("ecb") ? null : nodeCrypto.randomBytes(16);
    const plain = Buffer.from("hello AES 你好 ".repeat(5));
    const nc = nodeCrypto.createCipheriv(alg, key, iv);
    const nodeOut = Buffer.concat([nc.update(plain), nc.final()]);
    const oc = cryptoShim.createCipheriv(alg, key, iv);
    const ourOut = Buffer.concat([oc.update(plain), oc.final()]);
    assert.equal(ourOut.toString("hex"), nodeOut.toString("hex"), alg);
    const od = cryptoShim.createDecipheriv(alg, key, iv);
    const dec = Buffer.concat([od.update(nodeOut), od.final()]);
    assert.equal(dec.toString("utf8"), plain.toString("utf8"), alg);
    // Stream-style cipher modes must preserve keystream position across updates.
    if (alg.endsWith("-ctr") || alg.endsWith("-cfb") || alg.endsWith("-cfb8") || alg.endsWith("-ofb")) {
      const chunks = [plain.subarray(0, 5), plain.subarray(5, 19), plain.subarray(19)];
      const chunked = cryptoShim.createCipheriv(alg, key, iv);
      const chunkedOut = Buffer.concat([...chunks.map((chunk) => chunked.update(chunk)), chunked.final()]);
      assert.equal(chunkedOut.toString("hex"), nodeOut.toString("hex"), alg + " chunked");
      const dec2 = cryptoShim.createDecipheriv(alg, key, iv);
      const offsets = [0, 5, 19, nodeOut.length];
      const decChunks = [];
      for (let i = 0; i < offsets.length - 1; i++) decChunks.push(dec2.update(nodeOut.subarray(offsets[i], offsets[i + 1])));
      decChunks.push(dec2.final());
      assert.equal(Buffer.concat(decChunks).toString("hex"), plain.toString("hex"), alg + " chunked decrypt");
    }
  }
  for (const digest of ["sha1", "sha256", "sha512"]) {
    assert.equal(
      cryptoShim.pbkdf2Sync("password", "salt", 25, 40, digest).toString("hex"),
      nodeCrypto.pbkdf2Sync("password", "salt", 25, 40, digest).toString("hex")
    );
  }
  for (const alg of ["aes-128-gcm", "aes-256-gcm"]) {
    const bits = Number(/aes-(\d+)/.exec(alg)![1]);
    const key = nodeCrypto.randomBytes(bits / 8);
    const iv = nodeCrypto.randomBytes(12);
    const plain = Buffer.from("hello GCM 你好 ".repeat(4));
    const aad = Buffer.from("header");
    const nc = nodeCrypto.createCipheriv(alg, key, iv);
    nc.setAAD(aad);
    const nodeOut = Buffer.concat([nc.update(plain), nc.final()]);
    const nodeTag = nc.getAuthTag();
    const oc = cryptoShim.createCipheriv(alg, key, iv) as any;
    oc.setAAD(aad);
    const ourOut = Buffer.concat([oc.update(plain), oc.final()]);
    assert.equal(ourOut.toString("hex"), nodeOut.toString("hex"), alg);
    assert.equal(oc.getAuthTag().toString("hex"), nodeTag.toString("hex"), alg + " tag");
    const od = cryptoShim.createDecipheriv(alg, key, iv) as any;
    od.setAAD(aad);
    od.setAuthTag(nodeTag);
    const dec = Buffer.concat([od.update(nodeOut), od.final()]);
    assert.equal(dec.toString("utf8"), plain.toString("utf8"), alg + " decrypt");
    const bad = cryptoShim.createDecipheriv(alg, key, iv) as any;
    bad.setAAD(aad);
    const wrong = Buffer.from(nodeTag);
    wrong[0] ^= 1;
    bad.setAuthTag(wrong);
    assert.throws(() => Buffer.concat([bad.update(nodeOut), bad.final()]));
  }
  assert.equal(
    cryptoShim.scryptSync("password", "salt", 32, { N: 64, r: 8, p: 1 }).toString("hex"),
    nodeCrypto.scryptSync("password", "salt", 32, { N: 64, r: 8, p: 1 }).toString("hex")
  );
});

test("zlib shim interoperates with Node zlib for deflate/gzip inflate", () => {
  const samples = [
    new Uint8Array(0),
    new TextEncoder().encode("hello RPG Maker 你好"),
    new Uint8Array(100000).map((_, i) => (i * 37 + (i >> 3)) & 0xff),
  ];
  for (const raw of samples) {
    const nodeDeflate = nodeZlib.deflateSync(raw);
    const nodeGzip = nodeZlib.gzipSync(raw);
    const nodeRaw = nodeZlib.deflateRawSync(raw);
    const arr = (x: any) => Array.from(new Uint8Array(x.buffer, x.byteOffset, x.byteLength));
    assert.deepEqual(arr(zlibShim.inflateSync(nodeDeflate)), arr(raw));
    assert.deepEqual(arr(zlibShim.inflateRawSync(nodeRaw)), arr(raw));
    assert.deepEqual(arr(zlibShim.gunzipSync(nodeGzip)), arr(raw));
    assert.deepEqual(arr(zlibShim.unzipSync(nodeGzip)), arr(raw));
    assert.deepEqual(arr(zlibShim.unzipSync(nodeDeflate)), arr(raw));
    assert.deepEqual(arr(nodeZlib.inflateSync(zlibShim.deflateSync(raw))), arr(raw));
    assert.deepEqual(arr(nodeZlib.inflateRawSync(zlibShim.deflateRawSync(raw))), arr(raw));
    assert.deepEqual(arr(nodeZlib.gunzipSync(zlibShim.gzipSync(raw))), arr(raw));
  }
  const repeat = new TextEncoder().encode("RPG Maker save data ".repeat(500));
  const compressed = zlibShim.deflateSync(repeat);
  assert.ok(compressed.length < repeat.length / 4, `expected compression, got ${compressed.length}/${repeat.length}`);
  assert.deepEqual(Array.from(new Uint8Array(nodeZlib.inflateSync(compressed))), Array.from(repeat));
  assert.ok(zlibShim.gzipSync(repeat).length < repeat.length / 4);
  assert.equal(zlibShim.crc32(new TextEncoder().encode("123456789")), 0xcbf43926);
  let called = false;
  zlibShim.gzip("abc", (err: any, buf: any) => {
    assert.equal(err, null);
    assert.deepEqual(Array.from(zlibShim.gunzipSync(buf)), Array.from(new TextEncoder().encode("abc")));
    called = true;
  });
  assert.equal(called, false);
});

test("http/https/net/dns shims use fetch and validate addresses", async () => {
  const prevFetch = (globalThis as any).fetch;
  const seen: any[] = [];
  (globalThis as any).fetch = async (url: string, init: any) => {
    const body = init?.body ? Buffer.from(init.body).toString() : "";
    seen.push({ url, method: init?.method, body });
    const bytes = new TextEncoder().encode(`ok:${init?.method}:${body}`).buffer;
    return {
      status: 200,
      statusText: "OK",
      headers: { forEach: (fn: any) => fn("text/plain", "content-type") },
      arrayBuffer: async () => bytes,
    };
  };
  try {
    const getData = await new Promise<string>((resolve, reject) => {
      httpShim
        .get("http://example.com/a?x=1", (res: any) => {
          let out = "";
          res.setEncoding("utf8");
          res.on("error", reject);
          res.on("data", (c: any) => (out += c));
          res.on("end", () => resolve(out));
        })
        .on("error", reject);
    });
    assert.equal(getData, "ok:GET:");
    assert.equal(seen[0].url, "http://example.com/a?x=1");
    const postData = await new Promise<string>((resolve, reject) => {
      const req = httpsShim.request("https://example.com/p", { method: "POST", headers: { "X-Test": "1" } }, (res: any) => {
        let out = "";
        res.setEncoding("utf8");
        res.on("data", (c: any) => (out += c));
        res.on("end", () => resolve(out));
      });
      req.on("error", reject);
      req.write("hello");
      req.end();
    });
    assert.equal(postData, "ok:POST:hello");
    assert.equal(seen[1].method, "POST");
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
  assert.equal(netShim.isIP("127.0.0.1"), 4);
  assert.equal(netShim.isIP("::1"), 6);
  assert.equal(netShim.isIP("example.com"), 0);
  await new Promise<void>((resolve) => {
    dnsShim.lookup("example.com", (err: any, addr: string, family: number) => {
      assert.equal(err, null);
      assert.equal(addr, "127.0.0.1");
      assert.equal(family, 4);
      resolve();
    });
  });
});

test("url and querystring shims parse/format common inputs", () => {
  const u = urlShim.parse("https://user:pw@example.com:8080/a/b?x=1&y=2#h", true);
  assert.equal(u.protocol, "https:");
  assert.equal(u.host, "example.com:8080");
  assert.equal(u.hostname, "example.com");
  assert.equal(u.port, "8080");
  assert.equal(u.auth, "user:pw");
  assert.equal(u.pathname, "/a/b");
  assert.equal(u.search, "?x=1&y=2");
  assert.equal(u.hash, "#h");
  assert.deepEqual({ ...u.query }, { x: "1", y: "2" });
  assert.equal(u.href, "https://user:pw@example.com:8080/a/b?x=1&y=2#h");
  const rel = urlShim.parse("/foo/bar?q=hi");
  assert.equal(rel.pathname, "/foo/bar");
  assert.equal(rel.query, "q=hi");
  assert.equal(urlShim.resolve("http://example.com/a/b", "../c d"), "http://example.com/c%20d");
  assert.deepEqual(
    { ...querystringShim.parse("a=1&a=2&b=hello+world&c=%E4%BD%A0") },
    {
      a: ["1", "2"],
      b: "hello world",
      c: "你",
    }
  );
  assert.equal(querystringShim.stringify({ a: [1, 2], b: "x y" }), "a=1&a=2&b=x%20y");
});

test("crypto.randomInt supports callback signatures", async () => {
  const syncVal = cryptoShim.randomInt(10);
  assert.equal(Number.isInteger(syncVal) && syncVal >= 0 && syncVal < 10, true);
  const viaCallback = await new Promise<number>((resolve, reject) => {
    const ret = cryptoShim.randomInt(10, (err: any, n: number) => (err ? reject(err) : resolve(n)));
    assert.equal(ret, undefined);
  });
  assert.equal(Number.isInteger(viaCallback) && viaCallback >= 0 && viaCallback < 10, true);
  const ranged = await new Promise<number>((resolve, reject) => {
    cryptoShim.randomInt(5, 10, (err: any, n: number) => (err ? reject(err) : resolve(n)));
  });
  assert.equal(ranged >= 5 && ranged < 10, true);
  await assert.rejects(
    () =>
      new Promise<void>((resolve, reject) => {
        cryptoShim.randomInt(0, (err: any, _n: number) => (err ? reject(err) : resolve()));
      }),
    /RangeError/
  );
});

test("stream shim propagates pipeline errors and decodes split UTF-8", async () => {
  const a = new PassThrough();
  const b = new PassThrough();
  const p = pipeline(a, b);
  a.destroy(new Error("stream boom"));
  await assert.rejects(p, /stream boom/);

  const r = new Readable();
  r.setEncoding("utf8");
  const chars: string[] = [];
  r.on("data", (c: any) => chars.push(String(c)));
  const bytes = Buffer.from("你好世界");
  r.push(bytes.subarray(0, 2));
  r.push(bytes.subarray(2, 5));
  r.push(bytes.subarray(5));
  r.push(null);
  assert.equal(chars.join(""), "你好世界");
});

test("ClientRequest abort before end skips fetch and timeout does not abort", async () => {
  const prevFetch = (globalThis as any).fetch;
  let calls = 0;
  (globalThis as any).fetch = async () => {
    calls++;
    return { ok: true, status: 200, statusText: "OK", headers: { forEach() {} }, arrayBuffer: async () => new ArrayBuffer(0) };
  };
  try {
    const req = httpShim.request("http://example.com/abort", { method: "GET" });
    req.on("error", () => {});
    req.abort();
    req.end();
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(calls, 0);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }

  let captured: any;
  (globalThis as any).fetch = async (_url: string, init: any) => {
    captured = init;
    return await new Promise((_resolve, reject) => {
      init?.signal?.addEventListener("abort", () => reject(new Error("Aborted")));
    });
  };
  try {
    const req = httpShim.request("http://example.com/slow", { method: "GET" });
    let errors = 0;
    req.on("error", () => errors++);
    const timedOut = new Promise<void>((resolve) => req.setTimeout(10, resolve));
    req.end();
    await timedOut;
    assert.equal(captured?.signal?.aborted, false);
    req.abort();
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(errors, 0);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("zlib supports concatenated gzip members and streaming flush", async () => {
  const multi = Buffer.concat([nodeZlib.gzipSync(Buffer.from("one")), nodeZlib.gzipSync(Buffer.from("two"))]);
  assert.equal(Buffer.from(zlibShim.gunzipSync(multi)).toString("utf8"), "onetwo");

  const gz = zlibShim.createGzip();
  const chunks: Buffer[] = [];
  gz.on("data", (c: any) => chunks.push(Buffer.from(c)));
  await new Promise<void>((resolve, reject) => {
    gz.write("abc", () => {
      const ret: any = gz.flush((err: any) => (err ? reject(err) : resolve()));
      void ret;
    });
  });
  assert.ok(chunks.length > 0, "flush should emit compressed data before end");
  assert.equal(nodeZlib.gunzipSync(Buffer.concat(chunks)).toString("utf8"), "abc");
  gz.end();
});

test("querystring and url.resolve match Node semantics for prototype keys and relative bases", async () => {
  const parsed = querystringShim.parse("toString=1&__proto__=x&a=1&a=2");
  assert.equal(Object.getPrototypeOf(parsed), null);
  assert.equal(parsed.toString, "1");
  assert.equal(parsed.__proto__, "x");
  assert.deepEqual(parsed.a, ["1", "2"]);

  assert.equal(urlShim.resolve("data/Map.json", "Map001.json"), "data/Map001.json");
  assert.equal(urlShim.resolve("a/b", "../c"), "c");
  assert.equal(urlShim.resolve("/a/b", "c"), "/a/c");
  assert.equal(urlShim.resolve("data/a", "/x"), "/x");
  assert.equal(urlShim.resolve("a", "b"), "b");
  assert.equal(urlShim.resolve("a/b", "//example.com/b"), "//example.com/b");
  assert.equal(urlShim.resolve("//example.com/a/b", "c"), "//example.com/a/c");
  assert.equal(urlShim.resolve("http://x/a/b", "//y/z"), "http://y/z");

  const path = await import("../src/path.ts");
  assert.equal(path.dirname("/foo/bar/"), "/foo");
  assert.equal(path.dirname("a/"), ".");
  assert.equal(path.basename("/foo/bar/"), "bar");
  assert.equal(path.basename(""), "");
  assert.equal(path.extname("a.js/"), ".js");
  assert.equal(path.format({ root: "/", base: "foo" }), "/foo");
  assert.equal(path.format({ root: "/", name: "foo", ext: ".js" }), "/foo.js");
  path.setCwd("/rpg");
  assert.equal(path.resolve(), "/rpg");
  assert.equal(path.resolve("/foo/bar/"), "/foo/bar");
});

test("stream shim serializes async writes, emits paused read end and propagates iterator errors", async () => {
  const order: string[] = [];
  let active = 0;
  let maxActive = 0;
  const w = new Writable({
    write(chunk: any, _enc: string, cb: (err?: Error | null) => void) {
      active++;
      maxActive = Math.max(maxActive, active);
      const delay = String(chunk) === "a" ? 10 : 1;
      setTimeout(() => {
        active--;
        order.push(String(chunk));
        cb();
      }, delay);
    },
  });
  await new Promise<void>((resolve, reject) => {
    w.on("error", reject);
    w.write("a");
    w.write("b");
    w.end(() => resolve());
  });
  assert.deepEqual(order, ["a", "b"]);
  assert.equal(maxActive, 1);

  const r = new Readable();
  r.push("x");
  r.push(null);
  let ended = 0;
  let closed = 0;
  r.on("end", () => ended++);
  r.on("close", () => closed++);
  assert.equal(r.read(), "x");
  assert.equal(r.read(), null);
  assert.equal(ended, 1);
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(closed, 1);

  const errReadable = new Readable();
  const it = errReadable[Symbol.asyncIterator]();
  errReadable.destroy(new Error("iterator boom"));
  await assert.rejects(it.next(), /iterator boom/);

  const endErr = new Writable({
    write(_chunk: any, _enc: string, cb: (err?: Error | null) => void) {
      setTimeout(() => cb(new Error("write boom")), 1);
    },
  });
  const errors: Error[] = [];
  endErr.on("error", (err: Error) => errors.push(err));
  const cbErr = await new Promise<any>((resolve) => {
    endErr.write("x");
    endErr.end((err: any) => resolve(err));
  });
  assert.match(String(cbErr), /write boom/);
  assert.equal(errors.length, 1);
});

test("zlib sync APIs return Buffers and reject truncated checksums", () => {
  const payload = new TextEncoder().encode("hello zlib");
  const compressed = zlibShim.deflateSync(payload);
  const gz = zlibShim.gzipSync(payload);
  assert.ok(Buffer.isBuffer(compressed));
  assert.ok(Buffer.isBuffer(gz));
  assert.ok(Buffer.isBuffer(zlibShim.inflateSync(compressed)));
  assert.ok(Buffer.isBuffer(zlibShim.gunzipSync(gz)));
  assert.ok(Buffer.isBuffer(zlibShim.deflateRawSync(payload)));
  assert.ok(Buffer.isBuffer(zlibShim.inflateRawSync(zlibShim.deflateRawSync(payload))));
  const truncated = new Uint8Array(compressed.subarray(0, compressed.length - 2));
  assert.throws(() => zlibShim.inflateSync(truncated), /unexpected end|incorrect data check/);
});

test("crypto.randomInt uses rejection sampling, supports large ranges and fails on missing CSPRNG", () => {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, "crypto");
  const sequence: number[][] = [[15], [3], [1, 0, 0, 0, 0]];
  Object.defineProperty(globalThis, "crypto", {
    configurable: true,
    writable: true,
    value: {
      getRandomValues(view: Uint8Array) {
        const next = sequence.shift() || [0];
        for (let i = 0; i < view.length; i++) view[i] = next[i] ?? 0;
        return view;
      },
    },
  });
  try {
    assert.equal(cryptoShim.randomInt(0, 10), 3);
    assert.equal(cryptoShim.randomInt(0, 2 ** 40), 2 ** 32);
    assert.throws(() => cryptoShim.randomInt(0, 2 ** 48), /out of range/);
    assert.throws(() => cryptoShim.randomInt(0, 1.5), /RangeError/);
    assert.equal(typeof cryptoShim.randomInt(0, 2 ** 32 + 5), "number");
  } finally {
    if (descriptor) Object.defineProperty(globalThis, "crypto", descriptor);
  }
  const failDesc = Object.getOwnPropertyDescriptor(globalThis, "crypto");
  Object.defineProperty(globalThis, "crypto", {
    configurable: true,
    writable: true,
    value: {
      getRandomValues() {
        throw new Error("rng failed");
      },
    },
  });
  try {
    assert.throws(() => cryptoShim.randomBytes(4), /rng failed/);
    assert.throws(() => cryptoShim.randomInt(10), /rng failed/);
    assert.throws(() => cryptoShim.randomBytes(-1), /out of range/);
  } finally {
    if (failDesc) Object.defineProperty(globalThis, "crypto", failDesc);
  }
});

test("net shim streams responses, honors pause and read without duplicate data", async () => {
  const prevFetch = (globalThis as any).fetch;
  const body = new ReadableStream({
    start(controller) {
      controller.enqueue(new TextEncoder().encode("hello"));
      controller.close();
    },
  });
  (globalThis as any).fetch = async () => ({
    status: 200,
    statusText: "OK",
    headers: { forEach() {} },
    body,
  });
  try {
    let endedEarly = false;
    let ended = false;
    const paused = await new Promise<string>((resolve, reject) => {
      let out = "";
      let pausedOnce = false;
      const req = httpShim.request("http://example.com/pause", (res: any) => {
        res.on("error", reject);
        res.on("data", (chunk: any) => {
          out += String(chunk);
          if (!pausedOnce) {
            pausedOnce = true;
            res.pause();
            setTimeout(() => {
              if (ended) endedEarly = true;
              res.resume();
            }, 10);
          }
        });
        res.on("end", () => {
          ended = true;
          resolve(out);
        });
      });
      req.on("error", reject);
      req.end();
    });
    assert.equal(paused, "hello");
    assert.equal(endedEarly, false);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }

  let requestClosed = 0;
  (globalThis as any).fetch = async () => ({
    status: 200,
    statusText: "OK",
    headers: { forEach() {} },
    arrayBuffer: async () => new TextEncoder().encode("hello").buffer,
  });
  try {
    const dataEvents: string[] = [];
    await new Promise<void>((resolve, reject) => {
      const req = httpShim.request("http://example.com/read", (res: any) => {
        res.on("error", reject);
        res.once("readable", () => {
          const first = res.read();
          assert.equal(Buffer.from(first).toString(), "hello");
          res.on("data", (chunk: any) => dataEvents.push(String(chunk)));
          res.on("end", () => resolve());
        });
      });
      req.on("error", reject);
      req.on("close", () => requestClosed++);
      req.end();
    });
    assert.deepEqual(dataEvents, []);
    assert.equal(requestClosed, 1);
  } finally {
    if (prevFetch === undefined) delete (globalThis as any).fetch;
    else (globalThis as any).fetch = prevFetch;
  }
});

test("url shim formats IPv6/file URLs and resolves relative file paths", async () => {
  const parsed = urlShim.parse("http://[::1]:8080/a");
  assert.equal(parsed.hostname, "::1");
  assert.equal(parsed.host, "[::1]:8080");
  assert.equal(urlShim.format({ protocol: "mailto:", hostname: "x" }), "mailto:x");
  assert.equal(urlShim.format({ protocol: "http:", hostname: "::1", port: "8080", pathname: "/a" }), "http://[::1]:8080/a");
  const u = urlShim.pathToFileURL("/tmp/a#b?c");
  assert.equal(u.href, "file:///tmp/a%23b%3Fc");
  assert.equal(urlShim.fileURLToPath(u), "/tmp/a#b?c");
  assert.throws(() => urlShim.fileURLToPath("file://remote/x"), /host/i);
  const path = await import("../src/path.ts");
  path.setCwd("/rpg");
  assert.equal(urlShim.pathToFileURL("foo").href, "file:///rpg/foo");
});
