import test from "node:test";
import assert from "node:assert/strict";
import { punycodeModule } from "../src/punycode.ts";

test("punycode encode/decode matches RFC 3492 vectors", () => {
  const vectors: [string, string][] = [
    ["mañana", "maana-pta"],
    ["bücher", "bcher-kva"],
    ["例え", "r8jz45g"],
    ["☃-⌘", "--dqo34k"],
    ["日本語", "wgv71a119e"],
    ["😀", "e28h"],
    ["abc", "abc-"],
    ["-", "--"],
  ];
  for (const [unicode, encoded] of vectors) {
    assert.equal(punycodeModule.encode(unicode), encoded);
    assert.equal(punycodeModule.decode(encoded), unicode);
  }
  assert.equal(punycodeModule.encode(""), "");
  assert.equal(punycodeModule.decode(""), "");
});

test("punycode toASCII/toUnicode and ucs2 helpers cover edge cases", () => {
  assert.equal(punycodeModule.toASCII("mañana.com"), "xn--maana-pta.com");
  assert.equal(punycodeModule.toUnicode("xn--maana-pta.com"), "mañana.com");
  assert.equal(punycodeModule.toASCII("example.com"), "example.com");
  assert.equal(punycodeModule.toUnicode("example.com"), "example.com");
  assert.equal(punycodeModule.toUnicode("bad.xn--!!!"), "bad.xn--!!!");
  assert.equal(punycodeModule.toUnicode("xn--"), "");
  assert.deepEqual(punycodeModule.ucs2.decode("😀"), [0x1f600]);
  assert.equal(punycodeModule.ucs2.encode([0x1f600]), "😀");
  assert.deepEqual(punycodeModule.ucs2.decode("a\uD800b"), [97, 0xd800, 98]);
  assert.deepEqual(punycodeModule.ucs2.decode("\uD83D\uDE00"), [0x1f600]);
  assert.equal(punycodeModule.toASCII("пример.испытание"), "xn--e1afmkfd.xn--80akhbyknj4f");
  assert.equal(punycodeModule.toUnicode("xn--e1afmkfd.xn--80akhbyknj4f"), "пример.испытание");
});

test("punycode decode rejects malformed input", () => {
  assert.throws(() => punycodeModule.decode("!a"), RangeError);
  assert.throws(() => punycodeModule.decode("99999999999999"), RangeError);
  assert.throws(() => punycodeModule.decode("abc-!"), RangeError);
  assert.equal(punycodeModule.decode("abc-"), "abc");
  assert.equal(punycodeModule.decode("a-----"), "a----");
  assert.equal(punycodeModule.version, "2.3.1");
});
