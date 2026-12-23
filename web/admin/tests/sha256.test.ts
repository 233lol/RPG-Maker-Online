import test from "node:test";
import assert from "node:assert/strict";
import { Sha256, sha256Blob, sha256Bytes } from "../src/sha256.ts";

test("SHA-256 known vectors", async () => {
  assert.equal(sha256Bytes(new Uint8Array()), "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
  assert.equal(sha256Bytes(new TextEncoder().encode("abc")), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
  const long = new TextEncoder().encode("a".repeat(1000));
  assert.equal(sha256Bytes(long), "41edece42d63e8d9bf515a9ba6932e1c20cbc9f5a5d134645adb5db1b9737ea3");
  assert.equal(await sha256Blob(new Blob(["abc"]), 1), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
});

test("SHA-256 incremental update matches one-shot digest", () => {
  const data = new Uint8Array(200);
  for (let i = 0; i < data.length; i++) data[i] = (i * 37) & 0xff;
  const hash = new Sha256();
  for (let offset = 0; offset < data.length; offset += 7) {
    hash.update(data.subarray(offset, Math.min(data.length, offset + 7)));
  }
  assert.equal(hash.digest(), sha256Bytes(data));
});
