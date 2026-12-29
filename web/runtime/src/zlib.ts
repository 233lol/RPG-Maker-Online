import { Buffer } from "buffer";
import { Transform } from "./stream";

// Pure-JS zlib shim: real inflate/gunzip (stored/fixed/dynamic Huffman),
// stored-block deflate/gzip output, and sync/async/stream entry points.

function toBytes(data: any, encoding?: string): Uint8Array {
  if (typeof data === "string") {
    const b = Buffer.from(data, (encoding || "utf8") as any);
    return new Uint8Array(b.buffer, b.byteOffset, b.byteLength).slice();
  }
  if (data instanceof ArrayBuffer) return new Uint8Array(data.slice(0));
  if (ArrayBuffer.isView(data)) {
    return new Uint8Array(data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength));
  }
  const b = Buffer.from(String(data), (encoding || "utf8") as any);
  return new Uint8Array(b.buffer, b.byteOffset, b.byteLength).slice();
}

function concat(chunks: Uint8Array[]): Uint8Array {
  let total = 0;
  for (const c of chunks) total += c.length;
  const out = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    out.set(c, off);
    off += c.length;
  }
  return out;
}

// Lazily built so runtime boot (which usually uploads with native
// CompressionStream) does not pay for CRC/Huffman tables unless zlib is used.
let CRC_TABLE = new Uint32Array(0);
function ensureCrcTable(): void {
  if (CRC_TABLE.length) return;
  const table = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    table[n] = c >>> 0;
  }
  CRC_TABLE = table;
}

export function crc32(bytes: Uint8Array, prev = 0): number {
  ensureCrcTable();
  let c = (prev ^ 0xffffffff) >>> 0;
  for (let i = 0; i < bytes.length; i++) c = CRC_TABLE[(c ^ bytes[i]) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function adler32(bytes: Uint8Array): number {
  let a = 1;
  let b = 0;
  for (let i = 0; i < bytes.length; i++) {
    a = (a + bytes[i]) % 65521;
    b = (b + a) % 65521;
  }
  return ((b << 16) | a) >>> 0;
}

function rawDeflateStored(data: Uint8Array): Uint8Array {
  const blocks: Uint8Array[] = [];
  let off = 0;
  do {
    const len = Math.min(65535, data.length - off);
    const finalBlock = off + len >= data.length;
    const block = new Uint8Array(5 + len);
    block[0] = finalBlock ? 1 : 0;
    block[1] = len & 0xff;
    block[2] = (len >>> 8) & 0xff;
    const nlen = ~len & 0xffff;
    block[3] = nlen & 0xff;
    block[4] = (nlen >>> 8) & 0xff;
    block.set(data.subarray(off, off + len), 5);
    blocks.push(block);
    off += len;
  } while (off < data.length);
  return concat(blocks);
}

class BitWriter {
  private bytes: number[] = [];
  private cur = 0;
  private bits = 0;
  writeBit(bit: number) {
    this.cur |= (bit & 1) << this.bits;
    this.bits++;
    if (this.bits === 8) {
      this.bytes.push(this.cur);
      this.cur = 0;
      this.bits = 0;
    }
  }
  writeBitsLSB(value: number, count: number) {
    for (let i = 0; i < count; i++) this.writeBit((value >>> i) & 1);
  }
  writeBitsMSB(code: number, count: number) {
    for (let i = count - 1; i >= 0; i--) this.writeBit((code >>> i) & 1);
  }
  finish(): Uint8Array {
    if (this.bits > 0) {
      this.bytes.push(this.cur);
      this.cur = 0;
      this.bits = 0;
    }
    return Uint8Array.from(this.bytes);
  }
}

function writeFixedLiteral(bw: BitWriter, sym: number) {
  if (sym <= 143) bw.writeBitsMSB(0x30 + sym, 8);
  else if (sym <= 255) bw.writeBitsMSB(0x190 + (sym - 144), 9);
  else if (sym <= 279) bw.writeBitsMSB(sym - 256, 7);
  else bw.writeBitsMSB(0xc0 + (sym - 280), 8);
}

function rawDeflateFixed(data: Uint8Array): Uint8Array {
  const bw = new BitWriter();
  bw.writeBit(1); // BFINAL
  bw.writeBitsLSB(1, 2); // BTYPE=01 fixed Huffman
  const HASH_SIZE = 1 << 15;
  const head = new Int32Array(HASH_SIZE);
  head.fill(-1);
  const prev = new Int32Array(32768);
  prev.fill(-1);
  const hashAt = (pos: number): number => {
    const h = ((data[pos] << 10) ^ (data[pos + 1] << 5) ^ data[pos + 2]) & (HASH_SIZE - 1);
    return h;
  };
  const insert = (pos: number) => {
    if (pos + 2 >= data.length) return;
    const h = hashAt(pos);
    prev[pos & 32767] = head[h];
    head[h] = pos;
  };
  let i = 0;
  while (i < data.length) {
    let bestLen = 0;
    let bestDist = 0;
    if (i + 2 < data.length) {
      const h = hashAt(i);
      let cand = head[h];
      let chain = 0;
      const maxLen = Math.min(258, data.length - i);
      while (cand >= 0 && i - cand <= 32768 && chain < 64) {
        chain++;
        if (data[cand] === data[i] && data[cand + 1] === data[i + 1] && data[cand + 2] === data[i + 2]) {
          let len = 3;
          while (len < maxLen && data[cand + len] === data[i + len]) len++;
          if (len > bestLen) {
            bestLen = len;
            bestDist = i - cand;
            if (len === maxLen) break;
          }
        }
        cand = prev[cand & 32767];
      }
    }
    if (bestLen >= 3) {
      let li = 28;
      while (li > 0 && bestLen < LENGTH_BASE[li]) li--;
      writeFixedLiteral(bw, 257 + li);
      if (LENGTH_EXTRA[li]) bw.writeBitsLSB(bestLen - LENGTH_BASE[li], LENGTH_EXTRA[li]);
      let di = 29;
      while (di > 0 && bestDist < DIST_BASE[di]) di--;
      bw.writeBitsMSB(di, 5);
      if (DIST_EXTRA[di]) bw.writeBitsLSB(bestDist - DIST_BASE[di], DIST_EXTRA[di]);
      for (let k = 0; k < bestLen; k++) insert(i + k);
      i += bestLen;
    } else {
      writeFixedLiteral(bw, data[i]);
      insert(i);
      i++;
    }
  }
  writeFixedLiteral(bw, 256);
  return bw.finish();
}

function rawDeflate(data: Uint8Array): Uint8Array {
  const stored = rawDeflateStored(data);
  if (data.length < 32) return stored;
  try {
    const compressed = rawDeflateFixed(data);
    return compressed.length < stored.length ? compressed : stored;
  } catch {
    return stored;
  }
}

class BitReader {
  private pos = 0;
  private bitBuf = 0;
  private bitLen = 0;
  constructor(
    private data: Uint8Array,
    private start = 0,
    private end = data.length
  ) {
    this.pos = start;
  }
  readBit(): number {
    if (this.bitLen === 0) {
      if (this.pos >= this.end) throw new Error("unexpected end of deflate stream");
      this.bitBuf = this.data[this.pos++];
      this.bitLen = 8;
    }
    const bit = this.bitBuf & 1;
    this.bitBuf >>= 1;
    this.bitLen--;
    return bit;
  }
  readBits(n: number): number {
    let v = 0;
    for (let i = 0; i < n; i++) v |= this.readBit() << i;
    return v;
  }
  alignByte() {
    this.bitBuf = 0;
    this.bitLen = 0;
  }
  readByteAligned(): number {
    this.alignByte();
    if (this.pos >= this.end) throw new Error("unexpected end of deflate stream");
    return this.data[this.pos++];
  }
  get position(): number {
    return this.pos;
  }
}

class Huffman {
  private counts = new Uint16Array(16);
  private firstCode = new Uint16Array(16);
  private offsets = new Uint16Array(16);
  private symbols: Uint16Array;
  constructor(lengths: Uint8Array) {
    for (let i = 0; i < lengths.length; i++) {
      const len = lengths[i];
      if (len < 0 || len > 15) throw new Error("invalid Huffman code length");
      if (len) this.counts[len]++;
    }
    let code = 0;
    let idx = 0;
    for (let bits = 1; bits <= 15; bits++) {
      code = (code + this.counts[bits - 1]) << 1;
      this.firstCode[bits] = code;
      this.offsets[bits] = idx;
      idx += this.counts[bits];
    }
    this.symbols = new Uint16Array(idx);
    const next = this.offsets.slice();
    for (let sym = 0; sym < lengths.length; sym++) {
      const len = lengths[sym];
      if (len) this.symbols[next[len]++] = sym;
    }
  }
  decode(br: BitReader): number {
    let code = 0;
    for (let bits = 1; bits <= 15; bits++) {
      code = (code << 1) | br.readBit();
      const count = this.counts[bits];
      if (count) {
        const first = this.firstCode[bits];
        if (code >= first && code - first < count) {
          return this.symbols[this.offsets[bits] + (code - first)];
        }
      }
    }
    throw new Error("invalid Huffman code");
  }
}

function fixedLiteralHuffman(): Huffman {
  const lengths = new Uint8Array(288);
  for (let i = 0; i <= 143; i++) lengths[i] = 8;
  for (let i = 144; i <= 255; i++) lengths[i] = 9;
  for (let i = 256; i <= 279; i++) lengths[i] = 7;
  for (let i = 280; i <= 287; i++) lengths[i] = 8;
  return new Huffman(lengths);
}

function fixedDistanceHuffman(): Huffman {
  const lengths = new Uint8Array(32);
  lengths.fill(5);
  return new Huffman(lengths);
}

let FIXED_LIT: Huffman | null = null;
let FIXED_DIST: Huffman | null = null;
function ensureFixedHuffman(): void {
  if (FIXED_LIT && FIXED_DIST) return;
  FIXED_LIT = fixedLiteralHuffman();
  FIXED_DIST = fixedDistanceHuffman();
}
const LENGTH_BASE = [3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31, 35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 258];
const LENGTH_EXTRA = [0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0];
const DIST_BASE = [
  1, 2, 3, 4, 5, 7, 9, 13, 17, 25, 33, 49, 65, 97, 129, 193, 257, 385, 513, 769, 1025, 1537, 2049, 3073, 4097, 6145, 8193, 12289, 16385,
  24577,
];
const DIST_EXTRA = [0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13];
const CODE_LEN_ORDER = [16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15];

class OutputBuffer {
  private buf = new Uint8Array(1024);
  length = 0;
  private ensure(extra: number) {
    if (this.length + extra <= this.buf.length) return;
    let size = this.buf.length;
    while (size < this.length + extra) size *= 2;
    const next = new Uint8Array(size);
    next.set(this.buf.subarray(0, this.length));
    this.buf = next;
  }
  push(b: number) {
    this.ensure(1);
    this.buf[this.length++] = b;
  }
  append(data: Uint8Array, start: number, len: number) {
    this.ensure(len);
    this.buf.set(data.subarray(start, start + len), this.length);
    this.length += len;
  }
  copyMatch(dist: number, len: number) {
    if (dist <= 0 || dist > this.length) throw new Error("invalid distance in deflate stream");
    this.ensure(len);
    for (let i = 0; i < len; i++) {
      this.buf[this.length] = this.buf[this.length - dist];
      this.length++;
    }
  }
  toBytes(): Uint8Array {
    return this.buf.slice(0, this.length);
  }
}

function inflateRawWithEnd(data: Uint8Array, start = 0, end = data.length): { out: Uint8Array; next: number } {
  const br = new BitReader(data, start, end);
  const out = new OutputBuffer();
  let finalBlock = 0;
  while (!finalBlock) {
    finalBlock = br.readBits(1);
    const type = br.readBits(2);
    if (type === 0) {
      br.alignByte();
      const len = br.readByteAligned() | (br.readByteAligned() << 8);
      const nlen = br.readByteAligned() | (br.readByteAligned() << 8);
      if ((~len & 0xffff) !== nlen) throw new Error("invalid stored block lengths");
      for (let i = 0; i < len; i++) out.push(br.readByteAligned());
    } else if (type === 1 || type === 2) {
      let litTable: Huffman;
      let distTable: Huffman;
      if (type === 2) {
        const hlit = br.readBits(5) + 257;
        const hdist = br.readBits(5) + 1;
        const hclen = br.readBits(4) + 4;
        const codeLengths = new Uint8Array(19);
        for (let i = 0; i < hclen; i++) codeLengths[CODE_LEN_ORDER[i]] = br.readBits(3);
        const codeTable = new Huffman(codeLengths);
        const lengths = new Uint8Array(hlit + hdist);
        let i = 0;
        while (i < lengths.length) {
          const sym = codeTable.decode(br);
          if (sym < 16) lengths[i++] = sym;
          else if (sym === 16) {
            if (i === 0) throw new Error("invalid repeat in code lengths");
            const prev = lengths[i - 1];
            const repeat = 3 + br.readBits(2);
            for (let r = 0; r < repeat; r++) lengths[i++] = prev;
          } else if (sym === 17) {
            const repeat = 3 + br.readBits(3);
            i += repeat;
          } else if (sym === 18) {
            const repeat = 11 + br.readBits(7);
            i += repeat;
          } else {
            throw new Error("invalid code length symbol");
          }
          if (i > lengths.length) throw new Error("code lengths exceed header");
        }
        litTable = new Huffman(lengths.subarray(0, hlit));
        distTable = new Huffman(lengths.subarray(hlit));
      } else {
        ensureFixedHuffman();
        litTable = FIXED_LIT!;
        distTable = FIXED_DIST!;
      }
      for (;;) {
        const sym = litTable.decode(br);
        if (sym < 256) out.push(sym);
        else if (sym === 256) break;
        else if (sym <= 285) {
          const li = sym - 257;
          const length = LENGTH_BASE[li] + br.readBits(LENGTH_EXTRA[li]);
          const dsym = distTable.decode(br);
          if (dsym > 29) throw new Error("invalid distance symbol");
          const dist = DIST_BASE[dsym] + br.readBits(DIST_EXTRA[dsym]);
          out.copyMatch(dist, length);
        } else {
          throw new Error("invalid literal/length symbol");
        }
      }
    } else {
      throw new Error("invalid deflate block type");
    }
  }
  return { out: out.toBytes(), next: br.position };
}

function inflateRaw(data: Uint8Array, start = 0, end = data.length): Uint8Array {
  return inflateRawWithEnd(data, start, end).out;
}

function u32be(bytes: Uint8Array, off: number): number {
  return ((bytes[off] << 24) | (bytes[off + 1] << 16) | (bytes[off + 2] << 8) | bytes[off + 3]) >>> 0;
}

export function deflateRawSync(data: any): Uint8Array {
  return Buffer.from(rawDeflate(toBytes(data)));
}

export function deflateSync(data: any): Uint8Array {
  const raw = toBytes(data);
  const body = rawDeflate(raw);
  const out = new Uint8Array(2 + body.length + 4);
  out[0] = 0x78;
  out[1] = 0x01;
  out.set(body, 2);
  const adler = adler32(raw);
  out[out.length - 4] = (adler >>> 24) & 0xff;
  out[out.length - 3] = (adler >>> 16) & 0xff;
  out[out.length - 2] = (adler >>> 8) & 0xff;
  out[out.length - 1] = adler & 0xff;
  return Buffer.from(out);
}

export function gzipSync(data: any): Uint8Array {
  const raw = toBytes(data);
  const body = rawDeflate(raw);
  const out = new Uint8Array(10 + body.length + 8);
  out[0] = 0x1f;
  out[1] = 0x8b;
  out[2] = 0x08;
  out[3] = 0;
  // mtime zero, xfl/os
  out[8] = 0;
  out[9] = 0x03;
  out.set(body, 10);
  const crc = crc32(raw);
  const off = 10 + body.length;
  out[off] = crc & 0xff;
  out[off + 1] = (crc >>> 8) & 0xff;
  out[off + 2] = (crc >>> 16) & 0xff;
  out[off + 3] = (crc >>> 24) & 0xff;
  const size = raw.length >>> 0;
  out[off + 4] = size & 0xff;
  out[off + 5] = (size >>> 8) & 0xff;
  out[off + 6] = (size >>> 16) & 0xff;
  out[off + 7] = (size >>> 24) & 0xff;
  return Buffer.from(out);
}

export function inflateRawSync(data: any): Uint8Array {
  const bytes = toBytes(data);
  return Buffer.from(inflateRaw(bytes));
}

export function inflateSync(data: any): Uint8Array {
  const bytes = toBytes(data);
  if (bytes.length < 6) throw new Error("incorrect header check");
  const cmf = bytes[0];
  const flg = bytes[1];
  if ((cmf & 0x0f) !== 8 || ((cmf << 8) | flg) % 31 !== 0) throw new Error("incorrect header check");
  let start = 2;
  if (flg & 0x20) start += 4;
  const { out, next } = inflateRawWithEnd(bytes, start);
  if (next + 4 > bytes.length) throw new Error("unexpected end of file");
  const expected = u32be(bytes, next);
  if (expected !== adler32(out)) throw new Error("incorrect data check");
  return Buffer.from(out);
}

export function gunzipSync(data: any): Uint8Array {
  const bytes = toBytes(data);
  if (bytes.length < 18) throw new Error("incorrect header check");
  const outputs: Uint8Array[] = [];
  let pos = 0;
  while (pos < bytes.length) {
    if (bytes.length - pos < 18 || bytes[pos] !== 0x1f || bytes[pos + 1] !== 0x8b || bytes[pos + 2] !== 0x08) {
      throw new Error("incorrect header check");
    }
    const flags = bytes[pos + 3];
    let off = pos + 10;
    if (flags & 0x04) {
      if (off + 2 > bytes.length) throw new Error("unexpected end of gzip header");
      const xlen = bytes[off] | (bytes[off + 1] << 8);
      off += 2 + xlen;
    }
    if (flags & 0x08) {
      while (off < bytes.length && bytes[off] !== 0) off++;
      off++;
    }
    if (flags & 0x10) {
      while (off < bytes.length && bytes[off] !== 0) off++;
      off++;
    }
    if (flags & 0x02) off += 2;
    if (off >= bytes.length) throw new Error("unexpected end of gzip header");
    const { out, next } = inflateRawWithEnd(bytes, off);
    if (next + 8 > bytes.length) throw new Error("unexpected end of file");
    const expectedCrc = (bytes[next] | (bytes[next + 1] << 8) | (bytes[next + 2] << 16) | (bytes[next + 3] << 24)) >>> 0;
    const expectedSize = (bytes[next + 4] | (bytes[next + 5] << 8) | (bytes[next + 6] << 16) | (bytes[next + 7] << 24)) >>> 0;
    if (expectedCrc !== crc32(out) || expectedSize !== out.length >>> 0) {
      throw new Error("incorrect data check");
    }
    outputs.push(out);
    pos = next + 8;
  }
  if (outputs.length === 1) return Buffer.from(outputs[0]);
  return Buffer.from(concat(outputs));
}

export function unzipSync(data: any): Uint8Array {
  const bytes = toBytes(data);
  if (bytes.length >= 2 && bytes[0] === 0x1f && bytes[1] === 0x8b) return gunzipSync(bytes);
  if (bytes.length >= 2 && (bytes[0] & 0x0f) === 8 && ((bytes[0] << 8) | bytes[1]) % 31 === 0) {
    return inflateSync(bytes);
  }
  return inflateRawSync(bytes);
}

function asyncOp(fn: (data: any) => Uint8Array) {
  return (data: any, optionsOrCb?: any, maybeCb?: any) => {
    const cb = typeof optionsOrCb === "function" ? optionsOrCb : maybeCb;
    try {
      const out = fn(data);
      const buf = Buffer.from(out);
      if (typeof cb === "function") {
        queueMicrotask(() => cb(null, buf));
        return undefined;
      }
      return out;
    } catch (e) {
      if (typeof cb === "function") {
        queueMicrotask(() => cb(e));
        return undefined;
      }
      throw e;
    }
  };
}

class ZlibTransform extends Transform {
  private chunks: Uint8Array[] = [];
  constructor(private fn: (data: any) => Uint8Array) {
    super();
  }
  _transform(chunk: any, encoding: string, callback: (err?: Error | null, data?: any) => void) {
    try {
      this.chunks.push(toBytes(chunk, encoding));
      callback(null);
    } catch (e) {
      callback(e as Error);
    }
  }
  _flush(callback: (err?: Error | null, data?: any) => void) {
    try {
      callback(null, Buffer.from(this.fn(concat(this.chunks))));
    } catch (e) {
      callback(e as Error);
    }
  }
  flush(kindOrCb?: any, maybeCb?: any) {
    const cb = typeof kindOrCb === "function" ? kindOrCb : typeof maybeCb === "function" ? maybeCb : undefined;
    try {
      if (this.chunks.length) {
        const data = concat(this.chunks);
        this.chunks = [];
        const out = this.fn(data);
        if (out.length) this.push(Buffer.from(out));
      }
      if (cb) queueMicrotask(() => cb(null));
    } catch (e) {
      if (cb) queueMicrotask(() => cb(e));
      else this.emit("error", e as Error);
    }
  }
}

export const zlibShim = {
  deflateSync,
  inflateSync,
  deflateRawSync,
  inflateRawSync,
  gzipSync,
  gunzipSync,
  unzipSync,
  deflate: asyncOp(deflateSync),
  inflate: asyncOp(inflateSync),
  deflateRaw: asyncOp(deflateRawSync),
  inflateRaw: asyncOp(inflateRawSync),
  gzip: asyncOp(gzipSync),
  gunzip: asyncOp(gunzipSync),
  unzip: asyncOp(unzipSync),
  createDeflate: () => new ZlibTransform(deflateSync),
  createInflate: () => new ZlibTransform(inflateSync),
  createDeflateRaw: () => new ZlibTransform(deflateRawSync),
  createInflateRaw: () => new ZlibTransform(inflateRawSync),
  createGzip: () => new ZlibTransform(gzipSync),
  createGunzip: () => new ZlibTransform(gunzipSync),
  createUnzip: () => new ZlibTransform(unzipSync),
  crc32(data: any, value?: number) {
    return crc32(toBytes(data), value);
  },
  constants: {
    Z_NO_COMPRESSION: 0,
    Z_BEST_SPEED: 1,
    Z_BEST_COMPRESSION: 9,
    Z_DEFAULT_COMPRESSION: -1,
    Z_FILTERED: 1,
    Z_HUFFMAN_ONLY: 2,
    Z_RLE: 3,
    Z_FIXED: 4,
    Z_DEFAULT_STRATEGY: 0,
    Z_OK: 0,
    Z_STREAM_END: 1,
    Z_NO_FLUSH: 0,
    Z_SYNC_FLUSH: 2,
    Z_FULL_FLUSH: 3,
    Z_FINISH: 4,
  },
};
