// Node-compatible V8 value serialization (value-serializer format version 15).
// Supports the structured values plugins commonly pass through v8.serialize /
// deserialize, and is wire-compatible with Node's built-in `v8` module for
// those types (including object references/cycles and sparse arrays).
import { Buffer } from "buffer";

const VERSION = 15;

const TAG = {
  version: 0xff,
  padding: 0x00,
  undefined: 0x5f,
  null: 0x30,
  true: 0x54,
  false: 0x46,
  int32: 0x49,
  uint32: 0x55,
  double: 0x4e,
  bigint: 0x5a,
  utf8String: 0x53,
  oneByteString: 0x22,
  twoByteString: 0x63,
  reference: 0x5e,
  objectBegin: 0x6f,
  objectEnd: 0x7b,
  denseArrayBegin: 0x41,
  denseArrayEnd: 0x24,
  sparseArrayBegin: 0x61,
  sparseArrayEnd: 0x40,
  mapBegin: 0x3b,
  mapEnd: 0x3a,
  setBegin: 0x27,
  setEnd: 0x2c,
  arrayBuffer: 0x42,
  typedArray: 0x5c,
  date: 0x44,
  regexp: 0x52,
  error: 0x72,
};

const TYPED_ARRAY_IDS = new Map<Function, number>([
  [Int8Array, 0],
  [Uint8Array, 1],
  [Uint8ClampedArray, 2],
  [Int16Array, 3],
  [Uint16Array, 4],
  [Int32Array, 5],
  [Uint32Array, 6],
  [Float32Array, 7],
  [Float64Array, 8],
  [DataView, 9],
]);
if (typeof BigInt64Array !== "undefined") TYPED_ARRAY_IDS.set(BigInt64Array, 11);
if (typeof BigUint64Array !== "undefined") TYPED_ARRAY_IDS.set(BigUint64Array, 12);

const TYPED_ARRAY_CTORS: Record<number, any> = {
  0: Int8Array,
  1: Uint8Array,
  2: Uint8ClampedArray,
  3: Int16Array,
  4: Uint16Array,
  5: Int32Array,
  6: Uint32Array,
  7: Float32Array,
  8: Float64Array,
  9: DataView,
};
if (typeof BigInt64Array !== "undefined") TYPED_ARRAY_CTORS[11] = BigInt64Array;
if (typeof BigUint64Array !== "undefined") TYPED_ARRAY_CTORS[12] = BigUint64Array;

const REGEXP_FLAG_BITS: Array<[string, number]> = [
  ["g", 1],
  ["i", 2],
  ["m", 4],
  ["y", 8],
  ["u", 16],
  ["s", 32],
  ["d", 128],
];

const ERROR_TYPE_CHARS: Record<string, string> = {
  TypeError: "T",
  RangeError: "R",
  SyntaxError: "S",
  ReferenceError: "F",
  URIError: "U",
  EvalError: "E",
};
const ERROR_CHAR_NAMES: Record<string, string> = {
  T: "TypeError",
  R: "RangeError",
  S: "SyntaxError",
  F: "ReferenceError",
  U: "URIError",
  E: "EvalError",
};

class Writer {
  bytes: number[] = [];
  private view = new DataView(new ArrayBuffer(8));

  byte(b: number) {
    this.bytes.push(b & 0xff);
  }

  uint32(n: number) {
    let v = Number(n) >>> 0;
    while (v >= 0x80) {
      this.byte((v & 0x7f) | 0x80);
      v = Math.floor(v / 128);
    }
    this.byte(v);
  }

  int32(v: number) {
    const zz = ((v << 1) ^ (v >> 31)) >>> 0;
    this.uint32(zz);
  }

  double(v: number) {
    this.view.setFloat64(0, v, true);
    for (let i = 0; i < 8; i++) this.byte(this.view.getUint8(i));
  }

  string(s: string) {
    let latin1 = true;
    for (let i = 0; i < s.length; i++) {
      if (s.charCodeAt(i) > 0xff) {
        latin1 = false;
        break;
      }
    }
    if (latin1) {
      this.byte(TAG.oneByteString);
      this.uint32(s.length);
      for (let i = 0; i < s.length; i++) this.byte(s.charCodeAt(i));
      return;
    }
    this.byte(TAG.twoByteString);
    this.uint32(s.length * 2);
    for (let i = 0; i < s.length; i++) {
      const code = s.charCodeAt(i);
      this.byte(code & 0xff);
      this.byte(code >>> 8);
    }
  }

  raw(bytes: Uint8Array) {
    for (let i = 0; i < bytes.length; i++) this.bytes.push(bytes[i]);
  }
}

function bigintBytes(value: bigint): { negative: boolean; bytes: number[] } {
  const negative = value < 0n;
  let magnitude = negative ? -value : value;
  const out: number[] = [];
  while (magnitude > 0n) {
    out.push(Number(magnitude & 0xffn));
    magnitude >>= 8n;
  }
  while (out.length % 8 !== 0) out.push(0);
  return { negative, bytes: out };
}

function encodeValue(w: Writer, value: any, refs: Map<object, number>, nextId: { value: number }) {
  if (value === undefined) {
    w.byte(TAG.undefined);
    return;
  }
  if (value === null) {
    w.byte(TAG.null);
    return;
  }
  const kind = typeof value;
  if (kind === "boolean") {
    w.byte(value ? TAG.true : TAG.false);
    return;
  }
  if (kind === "string") {
    w.string(String(value));
    return;
  }
  if (kind === "number") {
    if (Number.isInteger(value) && !Object.is(value, -0) && value >= -2147483648 && value <= 2147483647) {
      w.byte(TAG.int32);
      w.int32(value);
    } else {
      w.byte(TAG.double);
      w.double(value);
    }
    return;
  }
  if (kind === "bigint") {
    const { negative, bytes } = bigintBytes(value as bigint);
    w.byte(TAG.bigint);
    w.uint32(bytes.length * 2 + (negative ? 1 : 0));
    for (const b of bytes) w.byte(b);
    return;
  }
  if (kind !== "object") throw new Error(`unsupported type ${kind}`);
  const obj = value as object;
  const existing = refs.get(obj);
  if (existing !== undefined) {
    w.byte(TAG.reference);
    w.uint32(existing);
    return;
  }
  const id = nextId.value++;
  refs.set(obj, id);

  if (typeof Buffer !== "undefined" && Buffer.isBuffer(obj)) {
    const bytes = new Uint8Array((obj as any).buffer, (obj as any).byteOffset, (obj as any).byteLength);
    w.byte(TAG.typedArray);
    w.uint32(10);
    w.uint32(bytes.byteLength);
    w.raw(bytes);
    return;
  }
  if (obj instanceof Date) {
    w.byte(TAG.date);
    w.double(obj.getTime());
    return;
  }
  if (obj instanceof RegExp) {
    w.byte(TAG.regexp);
    w.string(obj.source);
    let flags = 0;
    for (const [name, bit] of REGEXP_FLAG_BITS) {
      if (obj.flags.includes(name)) flags |= bit;
    }
    w.uint32(flags);
    return;
  }
  if (obj instanceof ArrayBuffer) {
    const bytes = new Uint8Array(obj);
    w.byte(TAG.arrayBuffer);
    w.uint32(bytes.byteLength);
    w.raw(bytes);
    return;
  }
  if (ArrayBuffer.isView(obj)) {
    if (obj instanceof DataView) {
      const bytes = new Uint8Array(obj.buffer, obj.byteOffset, obj.byteLength);
      w.byte(TAG.typedArray);
      w.uint32(TYPED_ARRAY_IDS.get(DataView)!);
      w.uint32(bytes.byteLength);
      w.raw(bytes);
      return;
    }
    let typeId: number | undefined;
    for (const [ctor, idValue] of TYPED_ARRAY_IDS) {
      if (ctor !== DataView && obj instanceof ctor) {
        typeId = idValue;
        break;
      }
    }
    if (typeId === undefined) throw new Error("unsupported typed array");
    const bytes = new Uint8Array((obj as any).buffer, (obj as any).byteOffset, (obj as any).byteLength);
    w.byte(TAG.typedArray);
    w.uint32(typeId);
    w.uint32(bytes.byteLength);
    w.raw(bytes);
    return;
  }
  if (obj instanceof Map) {
    w.byte(TAG.mapBegin);
    obj.forEach((v, k) => {
      encodeValue(w, k, refs, nextId);
      encodeValue(w, v, refs, nextId);
    });
    w.byte(TAG.mapEnd);
    w.uint32(obj.size * 2);
    return;
  }
  if (obj instanceof Set) {
    w.byte(TAG.setBegin);
    obj.forEach((v) => encodeValue(w, v, refs, nextId));
    w.byte(TAG.setEnd);
    w.uint32(obj.size);
    return;
  }
  if (obj instanceof Error) {
    w.byte(TAG.error);
    const typeChar = ERROR_TYPE_CHARS[obj.name];
    if (typeChar) w.byte(typeChar.charCodeAt(0));
    w.byte(0x6d); // 'm'
    w.string(String(obj.message ?? ""));
    w.byte(0x73); // 's'
    w.string(typeof obj.stack === "string" ? obj.stack : "");
    w.byte(0x2e); // '.'
    return;
  }
  if (Array.isArray(obj)) {
    const indexKeys: number[] = [];
    const extraKeys: string[] = [];
    for (const key of Object.keys(obj)) {
      if (/^(?:0|[1-9]\d*)$/.test(key) && Number(key) < 4294967295) indexKeys.push(Number(key));
      else extraKeys.push(key);
    }
    indexKeys.sort((a, b) => a - b);
    const dense = indexKeys.length === obj.length && indexKeys.every((k, i) => k === i);
    if (dense) {
      w.byte(TAG.denseArrayBegin);
      w.uint32(obj.length);
      for (let i = 0; i < obj.length; i++) encodeValue(w, obj[i], refs, nextId);
      for (const key of extraKeys) {
        w.string(key);
        encodeValue(w, (obj as any)[key], refs, nextId);
      }
      w.byte(TAG.denseArrayEnd);
      w.uint32(extraKeys.length);
      w.uint32(obj.length);
    } else {
      w.byte(TAG.sparseArrayBegin);
      w.uint32(obj.length);
      for (const index of indexKeys) {
        w.byte(TAG.int32);
        w.int32(index);
        encodeValue(w, obj[index], refs, nextId);
      }
      for (const key of extraKeys) {
        w.string(key);
        encodeValue(w, (obj as any)[key], refs, nextId);
      }
      w.byte(TAG.sparseArrayEnd);
      w.uint32(indexKeys.length + extraKeys.length);
      w.uint32(obj.length);
    }
    return;
  }
  const keys = Object.keys(obj);
  w.byte(TAG.objectBegin);
  for (const key of keys) {
    w.string(key);
    encodeValue(w, (obj as any)[key], refs, nextId);
  }
  w.byte(TAG.objectEnd);
  w.uint32(keys.length);
}

export function serializeV8(value: any): Uint8Array {
  const w = new Writer();
  w.byte(TAG.version);
  w.uint32(VERSION);
  encodeValue(w, value, new Map(), { value: 0 });
  return Uint8Array.from(w.bytes);
}

class Reader {
  pos = 0;
  refs: any[] = [];
  constructor(private data: Uint8Array) {}

  private view = new DataView(new ArrayBuffer(8));

  peekTag(): number {
    while (this.pos < this.data.length && this.data[this.pos] === TAG.padding) this.pos++;
    if (this.pos >= this.data.length) throw new Error("unexpected end of input");
    return this.data[this.pos];
  }

  nextTag(): number {
    const tag = this.peekTag();
    this.pos++;
    return tag;
  }

  byte(): number {
    if (this.pos >= this.data.length) throw new Error("unexpected end of input");
    return this.data[this.pos++];
  }

  uint32(): number {
    let value = 0;
    let shift = 1;
    for (let i = 0; i < 8; i++) {
      const b = this.byte();
      value += (b & 0x7f) * shift;
      if ((b & 0x80) === 0) return value;
      shift *= 128;
      if (value > Number.MAX_SAFE_INTEGER) throw new Error("integer overflow");
    }
    throw new Error("invalid varint");
  }

  double(): number {
    for (let i = 0; i < 8; i++) this.view.setUint8(i, this.byte());
    return this.view.getFloat64(0, true);
  }

  raw(length: number): Uint8Array {
    if (length < 0 || this.pos + length > this.data.length) throw new Error("unexpected end of input");
    const bytes = this.data.slice(this.pos, this.pos + length);
    this.pos += length;
    return bytes;
  }

  string(): string {
    const tag = this.nextTag();
    const length = this.uint32();
    if (tag === TAG.oneByteString) {
      const bytes = this.raw(length);
      let out = "";
      for (let i = 0; i < bytes.length; i += 4096) {
        out += String.fromCharCode(...bytes.subarray(i, Math.min(bytes.length, i + 4096)));
      }
      return out;
    }
    if (tag === TAG.twoByteString) {
      if (length % 2 !== 0) throw new Error("invalid two-byte string");
      const bytes = this.raw(length);
      const units: number[] = [];
      let out = "";
      for (let i = 0; i < bytes.length; i += 2) {
        units.push(bytes[i] | (bytes[i + 1] << 8));
        if (units.length >= 4096) {
          out += String.fromCharCode(...units);
          units.length = 0;
        }
      }
      if (units.length) out += String.fromCharCode(...units);
      return out;
    }
    if (tag === TAG.utf8String) {
      const bytes = this.raw(length);
      if (typeof TextDecoder !== "undefined") return new TextDecoder("utf-8").decode(bytes);
      return Buffer.from(bytes).toString("utf8");
    }
    throw new Error(`invalid string tag 0x${tag.toString(16)}`);
  }

  private define(obj: any, key: string, value: any) {
    Object.defineProperty(obj, key, { value, enumerable: true, configurable: true, writable: true });
  }

  value(): any {
    const tag = this.nextTag();
    switch (tag) {
      case TAG.undefined:
        return undefined;
      case TAG.null:
        return null;
      case TAG.true:
        return true;
      case TAG.false:
        return false;
      case TAG.int32: {
        const zz = this.uint32();
        return (zz >>> 1) ^ -(zz & 1);
      }
      case TAG.uint32:
        return this.uint32();
      case TAG.double:
        return this.double();
      case TAG.bigint: {
        const header = this.uint32();
        const negative = (header & 1) !== 0;
        const bytes = this.raw(header >>> 1);
        let hex = "";
        for (let i = bytes.length - 1; i >= 0; i--) hex += bytes[i].toString(16).padStart(2, "0");
        let value = hex ? BigInt("0x" + hex) : 0n;
        if (negative) value = -value;
        return value;
      }
      case TAG.oneByteString:
      case TAG.twoByteString:
      case TAG.utf8String:
        this.pos--;
        return this.string();
      case TAG.reference: {
        const id = this.uint32();
        if (id >= this.refs.length) throw new Error("invalid object reference");
        return this.refs[id];
      }
      case TAG.date: {
        const d = new Date(this.double());
        this.refs.push(d);
        return d;
      }
      case TAG.regexp: {
        const source = this.string();
        const bits = this.uint32();
        let flags = "";
        for (const [name, bit] of REGEXP_FLAG_BITS) if (bits & bit) flags += name;
        const re = new RegExp(source, flags);
        this.refs.push(re);
        return re;
      }
      case TAG.arrayBuffer: {
        const length = this.uint32();
        const bytes = this.raw(length);
        const out = new ArrayBuffer(bytes.byteLength);
        new Uint8Array(out).set(bytes);
        this.refs.push(out);
        return out;
      }
      case TAG.typedArray: {
        const typeId = this.uint32();
        const length = this.uint32();
        const bytes = this.raw(length);
        let out: any;
        if (typeId === 10) {
          out = Buffer.from(bytes);
        } else if (typeId === 9) {
          const buf = new ArrayBuffer(bytes.byteLength);
          new Uint8Array(buf).set(bytes);
          out = new DataView(buf);
        } else {
          const Ctor = TYPED_ARRAY_CTORS[typeId];
          if (!Ctor) throw new Error("unsupported typed array");
          const size = Ctor.BYTES_PER_ELEMENT || 1;
          const buf = new ArrayBuffer(bytes.byteLength);
          new Uint8Array(buf).set(bytes);
          out = Ctor === DataView ? new DataView(buf) : new Ctor(buf, 0, Math.floor(bytes.byteLength / size));
        }
        this.refs.push(out);
        return out;
      }
      case TAG.mapBegin: {
        const map = new Map();
        this.refs.push(map);
        while (this.peekTag() !== TAG.mapEnd) {
          const key = this.value();
          const val = this.value();
          map.set(key, val);
        }
        this.nextTag();
        this.uint32();
        return map;
      }
      case TAG.setBegin: {
        const set = new Set();
        this.refs.push(set);
        while (this.peekTag() !== TAG.setEnd) set.add(this.value());
        this.nextTag();
        this.uint32();
        return set;
      }
      case TAG.objectBegin: {
        const obj: any = {};
        this.refs.push(obj);
        while (this.peekTag() !== TAG.objectEnd) {
          const key = this.value();
          const val = this.value();
          this.define(obj, String(key), val);
        }
        this.nextTag();
        this.uint32();
        return obj;
      }
      case TAG.denseArrayBegin: {
        const arr: any[] = [];
        this.refs.push(arr);
        const length = this.uint32();
        for (let i = 0; i < length; i++) arr.push(this.value());
        while (this.peekTag() !== TAG.denseArrayEnd) {
          const key = this.value();
          const val = this.value();
          this.define(arr, String(key), val);
        }
        this.nextTag();
        this.uint32();
        const finalLength = this.uint32();
        if (finalLength !== length) arr.length = finalLength;
        return arr;
      }
      case TAG.sparseArrayBegin: {
        const arr: any[] = [];
        this.refs.push(arr);
        this.uint32(); // declared length
        while (this.peekTag() !== TAG.sparseArrayEnd) {
          const key = this.value();
          const val = this.value();
          if (typeof key === "number" && Number.isInteger(key) && key >= 0) arr[key] = val;
          else this.define(arr, String(key), val);
        }
        this.nextTag();
        this.uint32();
        const finalLength = this.uint32();
        arr.length = finalLength;
        return arr;
      }
      case TAG.error: {
        const err: any = new Error("");
        this.refs.push(err);
        let name = "Error";
        const next = this.peekTag();
        if (next !== 0x6d && next !== 0x73 && next !== 0x2e) {
          const typeChar = String.fromCharCode(this.nextTag());
          if (ERROR_CHAR_NAMES[typeChar]) name = ERROR_CHAR_NAMES[typeChar];
        }
        let message = "";
        let stack: string | undefined;
        for (;;) {
          const field = this.peekTag();
          if (field === 0x2e) {
            this.nextTag();
            break;
          }
          const key = this.nextTag();
          if (key === 0x6d) message = this.string();
          else if (key === 0x73) stack = this.string();
          else throw new Error(`invalid error field 0x${key.toString(16)}`);
        }
        err.name = name;
        err.message = message;
        if (stack !== undefined) err.stack = stack;
        return err;
      }
      default:
        throw new Error(`unsupported value tag 0x${tag.toString(16)}`);
    }
  }
}

export function deserializeV8(bytes: Uint8Array): any {
  if (!bytes || bytes.length < 2 || bytes[0] !== TAG.version) {
    throw new Error("invalid serialized value header");
  }
  const reader = new Reader(bytes);
  reader.pos = 1;
  const version = reader.uint32();
  if (version !== VERSION) throw new Error(`unsupported serialization version ${version}`);
  return reader.value();
}
