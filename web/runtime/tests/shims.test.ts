import test from "node:test";
import assert from "node:assert/strict";
import nodeCrypto from "node:crypto";
import { cryptoShim } from "../src/crypto.ts";
import { querystringShim, urlShim } from "../src/url_shim.ts";

test("crypto createHash/createHmac match Node crypto", () => {
  for (const alg of ["md5", "sha1", "sha256"]) {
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
  assert.deepEqual(u.query, { x: "1", y: "2" });
  assert.equal(u.href, "https://user:pw@example.com:8080/a/b?x=1&y=2#h");
  const rel = urlShim.parse("/foo/bar?q=hi");
  assert.equal(rel.pathname, "/foo/bar");
  assert.equal(rel.query, "q=hi");
  assert.equal(urlShim.resolve("http://example.com/a/b", "../c d"), "http://example.com/c%20d");
  assert.deepEqual(querystringShim.parse("a=1&a=2&b=hello+world&c=%E4%BD%A0"), {
    a: ["1", "2"],
    b: "hello world",
    c: "你",
  });
  assert.equal(querystringShim.stringify({ a: [1, 2], b: "x y" }), "a=1&a=2&b=x%20y");
});
