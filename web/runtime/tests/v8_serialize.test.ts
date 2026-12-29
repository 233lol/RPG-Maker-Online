import test from "node:test";
import assert from "node:assert/strict";
import { serialize as nodeSerialize, deserialize as nodeDeserialize } from "node:v8";
import { Buffer } from "buffer";
import { serializeV8, deserializeV8 } from "../src/v8_serialize.ts";

function makeComplex() {
  const sparse: any[] = [1];
  sparse.length = 3;
  sparse[2] = 3;
  const shared = Buffer.from([1, 2, 255]);
  const value: any = {
    primitives: [undefined, null, true, false, 0, 1, -1, 2147483647, -2147483648, 4000000000, 1.5, NaN, Infinity, -Infinity, -0],
    strings: ["", "ascii", "caf\u00e9", "日本語", "😀", "a\u0000b"],
    bigints: [0n, 1n, -1n, 255n, 256n, (1n << 64n) - 1n, -(1n << 64n), 123456789012345678901234567890n],
    date: new Date(1700000000000),
    regexps: [/a+b/gi, /あ/gu, /x/d],
    buf: shared,
    u8: new Uint8Array([1, 2, 3]),
    i8: new Int8Array([-1, 2]),
    clamped: new Uint8ClampedArray([1, 255]),
    u16: new Uint16Array([7, 8, 9]),
    i16: new Int16Array([-7, 8]),
    u32: new Uint32Array([1, 4000000000]),
    i32: new Int32Array([-1, 2]),
    f32: new Float32Array([1.5, -2]),
    f64: new Float64Array([1.5, -2]),
    view: new DataView(new Uint8Array([4, 5, 6]).buffer),
    ab: new Uint8Array([9, 8, 7]).buffer,
    map: new Map<any, any>([
      ["k", 1],
      [{ nested: true }, new Set([1, "2"])],
      ["shared", shared],
    ]),
    set: new Set([1, "two", { three: 3 }]),
    sparse,
    undef: undefined,
  };
  value.self = value;
  value.duplicate = [shared, { nested: true }];
  return value;
}

function assertComplexRestored(value: any) {
  assert.equal(value.primitives[0], undefined);
  assert.equal(value.primitives[1], null);
  assert.equal(value.primitives[2], true);
  assert.equal(value.primitives[4], 0);
  assert.equal(value.primitives[5], 1);
  assert.equal(value.primitives[9], 4000000000);
  assert.ok(Number.isNaN(value.primitives[11]));
  assert.equal(value.primitives[12], Infinity);
  assert.equal(value.primitives[13], -Infinity);
  assert.equal(Object.is(value.primitives[14], -0), true);
  assert.equal(value.strings[2], "caf\u00e9");
  assert.equal(value.strings[3], "日本語");
  assert.equal(value.strings[4], "😀");
  assert.equal(value.strings[5], "a\u0000b");
  assert.equal(value.bigints[0], 0n);
  assert.equal(value.bigints[2], -1n);
  assert.equal(value.bigints[6], -(1n << 64n));
  assert.equal(value.bigints[7], 123456789012345678901234567890n);
  assert.equal(value.date.getTime(), 1700000000000);
  assert.equal(value.regexps[0].source, "a+b");
  assert.equal(value.regexps[0].flags, "gi");
  assert.equal(value.regexps[1].source, "あ");
  assert.equal(value.regexps[1].flags, "gu");
  assert.equal(value.regexps[2].flags, "d");
  assert.equal(Buffer.isBuffer(value.buf), true);
  assert.deepEqual(Array.from(value.buf), [1, 2, 255]);
  assert.equal(value.u8 instanceof Uint8Array, true);
  assert.deepEqual(Array.from(value.u8), [1, 2, 3]);
  assert.deepEqual(Array.from(value.u16), [7, 8, 9]);
  assert.deepEqual(Array.from(value.i16), [-7, 8]);
  assert.equal(value.u32 instanceof Uint32Array, true);
  assert.equal(value.u32[1], 4000000000);
  assert.equal(value.f32 instanceof Float32Array, true);
  assert.equal(value.f64[0], 1.5);
  assert.equal(value.view instanceof DataView, true);
  assert.deepEqual(Array.from(new Uint8Array(value.view.buffer, value.view.byteOffset, value.view.byteLength)), [4, 5, 6]);
  assert.deepEqual(Array.from(new Uint8Array(value.ab)), [9, 8, 7]);
  assert.equal(value.map.get("k"), 1);
  assert.equal(value.map.get("shared"), value.buf);
  assert.equal(value.map.get("shared"), value.duplicate[0]);
  assert.equal(value.set.has("two"), true);
  assert.equal(0 in value.sparse, true);
  assert.equal(1 in value.sparse, false);
  assert.equal(value.sparse[2], 3);
  assert.equal(value.sparse.length, 3);
  assert.equal("undef" in value, true);
  assert.equal(value.self, value);
}

test("v8 serialize output is readable by Node's built-in v8.deserialize", () => {
  const restored = nodeDeserialize(Buffer.from(serializeV8(makeComplex())));
  assertComplexRestored(restored);
});

test("deserializeV8 reads Node's built-in v8.serialize output including padding/errors", () => {
  const restored = deserializeV8(new Uint8Array(nodeSerialize(makeComplex())));
  assertComplexRestored(restored);
  const errIn: any = new TypeError("bad request");
  errIn.stack = "TypeError: bad request\n    at test";
  const errOut = deserializeV8(new Uint8Array(nodeSerialize(errIn)));
  assert.equal(errOut instanceof Error, true);
  assert.equal(errOut.name, "TypeError");
  assert.equal(errOut.message, "bad request");
  assert.equal(errOut.stack, errIn.stack);

  const nodeErr = nodeDeserialize(Buffer.from(serializeV8(errIn)));
  assert.equal(nodeErr instanceof TypeError, true);
  assert.equal(nodeErr.message, "bad request");
  assert.equal(nodeErr.stack, errIn.stack);
});

test("v8 serialize handles extra array properties, null-prototype-like keys and rejects functions", () => {
  const arr: any = [1, 2];
  arr.extra = "x";
  const arrOut = deserializeV8(new Uint8Array(nodeSerialize(arr)));
  assert.deepEqual(Array.from(arrOut), [1, 2]);
  assert.equal(arrOut.extra, "x");
  const obj = JSON.parse('{"__proto__":{"polluted":true},"ok":1}');
  const protoOut = deserializeV8(serializeV8(obj));
  assert.equal(Object.prototype.hasOwnProperty.call(protoOut, "__proto__"), true);
  assert.equal(({} as any).polluted, undefined);
  assert.equal(protoOut.ok, 1);
  assert.throws(() => serializeV8({ fn: () => {} }), /unsupported type function/);
  assert.throws(() => deserializeV8(new Uint8Array([0])), /invalid serialized value header/);
});
