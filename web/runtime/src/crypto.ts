import { Buffer } from "buffer";
import { createAesCipheriv, createAesDecipheriv } from "./aes";
// SHA-3 / scrypt helpers live in this module to keep the crypto shim self-contained.

// Small synchronous hash/HMAC/random shim for plugins that require("crypto").
// Supports md5, sha1 and sha256 for createHash/createHmac.

function rotl(x: number, n: number): number {
  return ((x << n) | (x >>> (32 - n))) >>> 0;
}

function rotr(x: number, n: number): number {
  return ((x >>> n) | (x << (32 - n))) >>> 0;
}

function concatBytes(chunks: Uint8Array[]): Uint8Array {
  let total = 0;
  for (const c of chunks) total += c.length;
  const out = new Uint8Array(total);
  let offset = 0;
  for (const c of chunks) {
    out.set(c, offset);
    offset += c.length;
  }
  return out;
}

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

function paddedBlock(data: Uint8Array, littleEndian: boolean): { msg: Uint8Array; blocks: number } {
  const len = data.length;
  const blocks = Math.floor((len + 8) / 64) + 1;
  const total = blocks * 64;
  const msg = new Uint8Array(total);
  msg.set(data);
  msg[len] = 0x80;
  const hi = Math.floor(len / 0x20000000) >>> 0;
  const lo = (len << 3) >>> 0;
  if (littleEndian) {
    msg[total - 8] = lo & 0xff;
    msg[total - 7] = (lo >>> 8) & 0xff;
    msg[total - 6] = (lo >>> 16) & 0xff;
    msg[total - 5] = (lo >>> 24) & 0xff;
    msg[total - 4] = hi & 0xff;
    msg[total - 3] = (hi >>> 8) & 0xff;
    msg[total - 2] = (hi >>> 16) & 0xff;
    msg[total - 1] = (hi >>> 24) & 0xff;
  } else {
    msg[total - 8] = (hi >>> 24) & 0xff;
    msg[total - 7] = (hi >>> 16) & 0xff;
    msg[total - 6] = (hi >>> 8) & 0xff;
    msg[total - 5] = hi & 0xff;
    msg[total - 4] = (lo >>> 24) & 0xff;
    msg[total - 3] = (lo >>> 16) & 0xff;
    msg[total - 2] = (lo >>> 8) & 0xff;
    msg[total - 1] = lo & 0xff;
  }
  return { msg, blocks };
}

const MD5_S = [
  7, 12, 17, 22, 7, 12, 17, 22, 7, 12, 17, 22, 7, 12, 17, 22, 5, 9, 14, 20, 5, 9, 14, 20, 5, 9, 14, 20, 5, 9, 14, 20, 4, 11, 16, 23, 4, 11,
  16, 23, 4, 11, 16, 23, 4, 11, 16, 23, 6, 10, 15, 21, 6, 10, 15, 21, 6, 10, 15, 21, 6, 10, 15, 21,
];
const MD5_K = new Uint32Array(64);
for (let i = 0; i < 64; i++) MD5_K[i] = Math.floor(Math.abs(Math.sin(i + 1)) * 4294967296) >>> 0;

function md5(data: Uint8Array): Uint8Array {
  const { msg, blocks } = paddedBlock(data, true);
  let a0 = 0x67452301;
  let b0 = 0xefcdab89;
  let c0 = 0x98badcfe;
  let d0 = 0x10325476;
  const m = new Uint32Array(16);
  for (let blk = 0; blk < blocks; blk++) {
    const off = blk * 64;
    for (let j = 0; j < 16; j++) {
      m[j] = (msg[off + j * 4] | (msg[off + j * 4 + 1] << 8) | (msg[off + j * 4 + 2] << 16) | (msg[off + j * 4 + 3] << 24)) >>> 0;
    }
    let a = a0;
    let b = b0;
    let c = c0;
    let d = d0;
    for (let i = 0; i < 64; i++) {
      let f: number;
      let g: number;
      if (i < 16) {
        f = (b & c) | (~b & d);
        g = i;
      } else if (i < 32) {
        f = (d & b) | (~d & c);
        g = (5 * i + 1) % 16;
      } else if (i < 48) {
        f = b ^ c ^ d;
        g = (3 * i + 5) % 16;
      } else {
        f = c ^ (b | ~d);
        g = (7 * i) % 16;
      }
      const tmp = d;
      d = c;
      c = b;
      const sum = (a + f + MD5_K[i] + m[g]) >>> 0;
      b = (b + rotl(sum, MD5_S[i])) >>> 0;
      a = tmp;
    }
    a0 = (a0 + a) >>> 0;
    b0 = (b0 + b) >>> 0;
    c0 = (c0 + c) >>> 0;
    d0 = (d0 + d) >>> 0;
  }
  const out = new Uint8Array(16);
  const vals = [a0, b0, c0, d0];
  for (let i = 0; i < 4; i++) {
    out[i * 4] = vals[i] & 0xff;
    out[i * 4 + 1] = (vals[i] >>> 8) & 0xff;
    out[i * 4 + 2] = (vals[i] >>> 16) & 0xff;
    out[i * 4 + 3] = (vals[i] >>> 24) & 0xff;
  }
  return out;
}

function sha1(data: Uint8Array): Uint8Array {
  const { msg, blocks } = paddedBlock(data, false);
  let h0 = 0x67452301;
  let h1 = 0xefcdab89;
  let h2 = 0x98badcfe;
  let h3 = 0x10325476;
  let h4 = 0xc3d2e1f0;
  const w = new Uint32Array(80);
  for (let blk = 0; blk < blocks; blk++) {
    const off = blk * 64;
    for (let i = 0; i < 16; i++) {
      w[i] = ((msg[off + i * 4] << 24) | (msg[off + i * 4 + 1] << 16) | (msg[off + i * 4 + 2] << 8) | msg[off + i * 4 + 3]) >>> 0;
    }
    for (let i = 16; i < 80; i++) w[i] = rotl(w[i - 3] ^ w[i - 8] ^ w[i - 14] ^ w[i - 16], 1);
    let a = h0;
    let b = h1;
    let c = h2;
    let d = h3;
    let e = h4;
    for (let i = 0; i < 80; i++) {
      let f: number;
      let k: number;
      if (i < 20) {
        f = (b & c) | (~b & d);
        k = 0x5a827999;
      } else if (i < 40) {
        f = b ^ c ^ d;
        k = 0x6ed9eba1;
      } else if (i < 60) {
        f = (b & c) | (b & d) | (c & d);
        k = 0x8f1bbcdc;
      } else {
        f = b ^ c ^ d;
        k = 0xca62c1d6;
      }
      const tmp = (rotl(a, 5) + f + e + k + w[i]) >>> 0;
      e = d;
      d = c;
      c = rotl(b, 30);
      b = a;
      a = tmp;
    }
    h0 = (h0 + a) >>> 0;
    h1 = (h1 + b) >>> 0;
    h2 = (h2 + c) >>> 0;
    h3 = (h3 + d) >>> 0;
    h4 = (h4 + e) >>> 0;
  }
  const out = new Uint8Array(20);
  const vals = [h0, h1, h2, h3, h4];
  for (let i = 0; i < 5; i++) {
    out[i * 4] = (vals[i] >>> 24) & 0xff;
    out[i * 4 + 1] = (vals[i] >>> 16) & 0xff;
    out[i * 4 + 2] = (vals[i] >>> 8) & 0xff;
    out[i * 4 + 3] = vals[i] & 0xff;
  }
  return out;
}

const SHA256_K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5, 0xd807aa98, 0x12835b01, 0x243185be,
  0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174, 0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa,
  0x5cb0a9dc, 0x76f988da, 0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967, 0x27b70a85,
  0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85, 0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3,
  0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070, 0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f,
  0x682e6ff3, 0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

function sha256(data: Uint8Array): Uint8Array {
  const { msg, blocks } = paddedBlock(data, false);
  let h0 = 0x6a09e667;
  let h1 = 0xbb67ae85;
  let h2 = 0x3c6ef372;
  let h3 = 0xa54ff53a;
  let h4 = 0x510e527f;
  let h5 = 0x9b05688c;
  let h6 = 0x1f83d9ab;
  let h7 = 0x5be0cd19;
  const w = new Uint32Array(64);
  for (let blk = 0; blk < blocks; blk++) {
    const off = blk * 64;
    for (let i = 0; i < 16; i++) {
      w[i] = ((msg[off + i * 4] << 24) | (msg[off + i * 4 + 1] << 16) | (msg[off + i * 4 + 2] << 8) | msg[off + i * 4 + 3]) >>> 0;
    }
    for (let i = 16; i < 64; i++) {
      const s0 = rotr(w[i - 15], 7) ^ rotr(w[i - 15], 18) ^ (w[i - 15] >>> 3);
      const s1 = rotr(w[i - 2], 17) ^ rotr(w[i - 2], 19) ^ (w[i - 2] >>> 10);
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
    }
    let a = h0;
    let b = h1;
    let c = h2;
    let d = h3;
    let e = h4;
    let f = h5;
    let g = h6;
    let h = h7;
    for (let i = 0; i < 64; i++) {
      const S1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25);
      const ch = (e & f) ^ (~e & g);
      const temp1 = (h + S1 + ch + SHA256_K[i] + w[i]) >>> 0;
      const S0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22);
      const maj = (a & b) ^ (a & c) ^ (b & c);
      const temp2 = (S0 + maj) >>> 0;
      h = g;
      g = f;
      f = e;
      e = (d + temp1) >>> 0;
      d = c;
      c = b;
      b = a;
      a = (temp1 + temp2) >>> 0;
    }
    h0 = (h0 + a) >>> 0;
    h1 = (h1 + b) >>> 0;
    h2 = (h2 + c) >>> 0;
    h3 = (h3 + d) >>> 0;
    h4 = (h4 + e) >>> 0;
    h5 = (h5 + f) >>> 0;
    h6 = (h6 + g) >>> 0;
    h7 = (h7 + h) >>> 0;
  }
  const out = new Uint8Array(32);
  const vals = [h0, h1, h2, h3, h4, h5, h6, h7];
  for (let i = 0; i < 8; i++) {
    out[i * 4] = (vals[i] >>> 24) & 0xff;
    out[i * 4 + 1] = (vals[i] >>> 16) & 0xff;
    out[i * 4 + 2] = (vals[i] >>> 8) & 0xff;
    out[i * 4 + 3] = vals[i] & 0xff;
  }
  return out;
}

const MASK64 = (1n << 64n) - 1n;

function firstPrimes(count: number): number[] {
  const out: number[] = [];
  for (let x = 2; out.length < count; x++) {
    let prime = true;
    for (const p of out) {
      if (p * p > x) break;
      if (x % p === 0) {
        prime = false;
        break;
      }
    }
    if (prime) out.push(x);
  }
  return out;
}

function isqrt(n: bigint): bigint {
  if (n < 2n) return n;
  let x = 1n << BigInt((n.toString(2).length + 1) >> 1);
  while (true) {
    const y = (x + n / x) >> 1n;
    if (y >= x) return x;
    x = y;
  }
}

function icbrt(n: bigint): bigint {
  if (n < 2n) return n;
  let x = 1n << BigInt(Math.ceil(n.toString(2).length / 3));
  while (true) {
    const y = (2n * x + n / (x * x)) / 3n;
    if (y >= x) {
      while ((x + 1n) ** 3n <= n) x++;
      while (x ** 3n > n) x--;
      return x;
    }
    x = y;
  }
}

let sha512Tables: { k: bigint[]; h: bigint[]; h384: bigint[] } | null = null;
function getSha512Tables() {
  if (sha512Tables) return sha512Tables;
  const primes = firstPrimes(80);
  const k = primes.map((p) => icbrt(BigInt(p) << 192n) & MASK64);
  const h = primes.slice(0, 8).map((p) => isqrt(BigInt(p) << 128n) & MASK64);
  const h384 = primes.slice(8, 16).map((p) => isqrt(BigInt(p) << 128n) & MASK64);
  sha512Tables = { k, h, h384 };
  return sha512Tables;
}

function rotr64(x: bigint, n: number): bigint {
  const s = BigInt(n);
  return ((x >> s) | (x << (64n - s))) & MASK64;
}

function sha512Core(data: Uint8Array, h: bigint[], outLen: number): Uint8Array {
  const { k } = getSha512Tables();
  const len = data.length;
  const blocks = Math.floor((len + 16) / 128) + 1;
  const total = blocks * 128;
  const msg = new Uint8Array(total);
  msg.set(data);
  msg[len] = 0x80;
  let bits = BigInt(len) * 8n;
  for (let i = 15; i >= 0 && bits > 0n; i--) {
    msg[total - 16 + i] = Number(bits & 0xffn);
    bits >>= 8n;
  }
  let h0 = h[0];
  let h1 = h[1];
  let h2 = h[2];
  let h3 = h[3];
  let h4 = h[4];
  let h5 = h[5];
  let h6 = h[6];
  let h7 = h[7];
  const w = new Array<bigint>(80).fill(0n);
  for (let blk = 0; blk < blocks; blk++) {
    const off = blk * 128;
    for (let i = 0; i < 16; i++) {
      let v = 0n;
      for (let j = 0; j < 8; j++) v = (v << 8n) | BigInt(msg[off + i * 8 + j]);
      w[i] = v;
    }
    for (let i = 16; i < 80; i++) {
      const s0 = rotr64(w[i - 15], 1) ^ rotr64(w[i - 15], 8) ^ (w[i - 15] >> 7n);
      const s1 = rotr64(w[i - 2], 19) ^ rotr64(w[i - 2], 61) ^ (w[i - 2] >> 6n);
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) & MASK64;
    }
    let a = h0;
    let b = h1;
    let c = h2;
    let d = h3;
    let e = h4;
    let f = h5;
    let g = h6;
    let hh = h7;
    for (let i = 0; i < 80; i++) {
      const S1 = rotr64(e, 14) ^ rotr64(e, 18) ^ rotr64(e, 41);
      const ch = (e & f) ^ (~e & g);
      const temp1 = (hh + S1 + ch + k[i] + w[i]) & MASK64;
      const S0 = rotr64(a, 28) ^ rotr64(a, 34) ^ rotr64(a, 39);
      const maj = (a & b) ^ (a & c) ^ (b & c);
      const temp2 = (S0 + maj) & MASK64;
      hh = g;
      g = f;
      f = e;
      e = (d + temp1) & MASK64;
      d = c;
      c = b;
      b = a;
      a = (temp1 + temp2) & MASK64;
    }
    h0 = (h0 + a) & MASK64;
    h1 = (h1 + b) & MASK64;
    h2 = (h2 + c) & MASK64;
    h3 = (h3 + d) & MASK64;
    h4 = (h4 + e) & MASK64;
    h5 = (h5 + f) & MASK64;
    h6 = (h6 + g) & MASK64;
    h7 = (h7 + hh) & MASK64;
  }
  const out = new Uint8Array(outLen);
  const vals = [h0, h1, h2, h3, h4, h5, h6, h7];
  for (let i = 0; i < Math.min(8, Math.ceil(outLen / 8)); i++) {
    let v = vals[i];
    const base = i * 8;
    for (let j = 7; j >= 0; j--) {
      if (base + j < outLen) out[base + j] = Number(v & 0xffn);
      v >>= 8n;
    }
  }
  return out;
}

function sha512(data: Uint8Array): Uint8Array {
  return sha512Core(data, getSha512Tables().h, 64);
}

function sha384(data: Uint8Array): Uint8Array {
  return sha512Core(data, getSha512Tables().h384, 48);
}

const U64 = 0xffffffffffffffffn;
const SHA3_RC = [
  0x0000000000000001n,
  0x0000000000008082n,
  0x800000000000808an,
  0x8000000080008000n,
  0x000000000000808bn,
  0x0000000080000001n,
  0x8000000080008081n,
  0x8000000000008009n,
  0x000000000000008an,
  0x0000000000000088n,
  0x0000000080008009n,
  0x000000008000000an,
  0x000000008000808bn,
  0x800000000000008bn,
  0x8000000000008089n,
  0x8000000000008003n,
  0x8000000000008002n,
  0x8000000000000080n,
  0x000000000000800an,
  0x800000008000000an,
  0x8000000080008081n,
  0x8000000000008080n,
  0x0000000080000001n,
  0x8000000080008008n,
];
const SHA3_ROT = [0, 1, 62, 28, 27, 36, 44, 6, 55, 20, 3, 10, 43, 25, 39, 41, 45, 15, 21, 8, 18, 2, 61, 56, 14];

function rotl64(x: bigint, n: number): bigint {
  if (n === 0) return x & U64;
  const s = BigInt(n);
  return ((x << s) | (x >> BigInt(64 - n))) & U64;
}

function keccakF(state: bigint[]) {
  const C = new Array<bigint>(5);
  const D = new Array<bigint>(5);
  const B = new Array<bigint>(25);
  for (let round = 0; round < 24; round++) {
    for (let x = 0; x < 5; x++) C[x] = state[x] ^ state[x + 5] ^ state[x + 10] ^ state[x + 15] ^ state[x + 20];
    for (let x = 0; x < 5; x++) D[x] = C[(x + 4) % 5] ^ rotl64(C[(x + 1) % 5], 1);
    for (let y = 0; y < 5; y++) for (let x = 0; x < 5; x++) state[x + 5 * y] ^= D[x];
    for (let y = 0; y < 5; y++) {
      for (let x = 0; x < 5; x++) {
        B[y + 5 * ((2 * x + 3 * y) % 5)] = rotl64(state[x + 5 * y], SHA3_ROT[x + 5 * y]);
      }
    }
    for (let y = 0; y < 5; y++) {
      for (let x = 0; x < 5; x++) {
        state[x + 5 * y] = B[x + 5 * y] ^ (~B[((x + 1) % 5) + 5 * y] & U64 & B[((x + 2) % 5) + 5 * y]);
      }
    }
    state[0] ^= SHA3_RC[round];
  }
}

function sha3(data: Uint8Array, rateBytes: number, outLen: number): Uint8Array {
  const state = new Array<bigint>(25).fill(0n);
  const lanes = rateBytes / 8;
  const absorb = (block: Uint8Array) => {
    for (let i = 0; i < lanes; i++) {
      let v = 0n;
      for (let j = 0; j < 8; j++) v |= BigInt(block[i * 8 + j]) << BigInt(8 * j);
      state[i] ^= v;
    }
    keccakF(state);
  };
  let off = 0;
  while (data.length - off >= rateBytes) {
    absorb(data.subarray(off, off + rateBytes));
    off += rateBytes;
  }
  const finalBlock = new Uint8Array(rateBytes);
  const rem = data.length - off;
  finalBlock.set(data.subarray(off), 0);
  finalBlock[rem] ^= 0x06;
  finalBlock[rateBytes - 1] ^= 0x80;
  absorb(finalBlock);
  const out = new Uint8Array(outLen);
  for (let i = 0; i < outLen; i++) {
    out[i] = Number((state[Math.floor(i / 8)] >> BigInt(8 * (i % 8))) & 0xffn);
  }
  return out;
}

function sha3_224(data: Uint8Array) {
  return sha3(data, 144, 28);
}
function sha3_256(data: Uint8Array) {
  return sha3(data, 136, 32);
}
function sha3_384(data: Uint8Array) {
  return sha3(data, 104, 48);
}
function sha3_512(data: Uint8Array) {
  return sha3(data, 72, 64);
}

function salsa20_8(input: Uint32Array): Uint32Array {
  const x = new Uint32Array(input);
  const R = (a: number, b: number) => ((a << b) | (a >>> (32 - b))) >>> 0;
  for (let i = 0; i < 8; i += 2) {
    x[4] ^= R((x[0] + x[12]) >>> 0, 7);
    x[8] ^= R((x[4] + x[0]) >>> 0, 9);
    x[12] ^= R((x[8] + x[4]) >>> 0, 13);
    x[0] ^= R((x[12] + x[8]) >>> 0, 18);
    x[9] ^= R((x[5] + x[1]) >>> 0, 7);
    x[13] ^= R((x[9] + x[5]) >>> 0, 9);
    x[1] ^= R((x[13] + x[9]) >>> 0, 13);
    x[5] ^= R((x[1] + x[13]) >>> 0, 18);
    x[14] ^= R((x[10] + x[6]) >>> 0, 7);
    x[2] ^= R((x[14] + x[10]) >>> 0, 9);
    x[6] ^= R((x[2] + x[14]) >>> 0, 13);
    x[10] ^= R((x[6] + x[2]) >>> 0, 18);
    x[3] ^= R((x[15] + x[11]) >>> 0, 7);
    x[7] ^= R((x[3] + x[15]) >>> 0, 9);
    x[11] ^= R((x[7] + x[3]) >>> 0, 13);
    x[15] ^= R((x[11] + x[7]) >>> 0, 18);
    x[1] ^= R((x[0] + x[3]) >>> 0, 7);
    x[2] ^= R((x[1] + x[0]) >>> 0, 9);
    x[3] ^= R((x[2] + x[1]) >>> 0, 13);
    x[0] ^= R((x[3] + x[2]) >>> 0, 18);
    x[6] ^= R((x[5] + x[4]) >>> 0, 7);
    x[7] ^= R((x[6] + x[5]) >>> 0, 9);
    x[4] ^= R((x[7] + x[6]) >>> 0, 13);
    x[5] ^= R((x[4] + x[7]) >>> 0, 18);
    x[11] ^= R((x[10] + x[9]) >>> 0, 7);
    x[8] ^= R((x[11] + x[10]) >>> 0, 9);
    x[9] ^= R((x[8] + x[11]) >>> 0, 13);
    x[10] ^= R((x[9] + x[8]) >>> 0, 18);
    x[12] ^= R((x[15] + x[14]) >>> 0, 7);
    x[13] ^= R((x[12] + x[15]) >>> 0, 9);
    x[14] ^= R((x[13] + x[12]) >>> 0, 13);
    x[15] ^= R((x[14] + x[13]) >>> 0, 18);
  }
  for (let i = 0; i < 16; i++) x[i] = (x[i] + input[i]) >>> 0;
  return x;
}

function blockMix(input: Uint32Array, r: number): Uint32Array {
  const blocks = 2 * r;
  let x: Uint32Array = new Uint32Array(input.subarray((blocks - 1) * 16, blocks * 16));
  const y: Uint32Array = new Uint32Array(blocks * 16);
  for (let i = 0; i < blocks; i++) {
    for (let j = 0; j < 16; j++) x[j] ^= input[i * 16 + j];
    x = salsa20_8(x);
    const outBlock = i % 2 === 0 ? i / 2 : r + (i - 1) / 2;
    y.set(x, outBlock * 16);
  }
  return y;
}

function romix(input: Uint32Array, N: number, r: number): Uint32Array {
  const blockWords = 32 * r;
  let X: Uint32Array = new Uint32Array(input);
  const V: Uint32Array = new Uint32Array(N * blockWords);
  for (let i = 0; i < N; i++) {
    V.set(X, i * blockWords);
    X = blockMix(X, r);
  }
  const mask = N - 1;
  for (let i = 0; i < N; i++) {
    const j = X[(2 * r - 1) * 16] & mask;
    const vj = V.subarray(j * blockWords, (j + 1) * blockWords);
    for (let k = 0; k < blockWords; k++) X[k] ^= vj[k];
    X = blockMix(X, r);
  }
  return X;
}

function bytesToWordsLE(bytes: Uint8Array): Uint32Array {
  const out = new Uint32Array(bytes.length / 4);
  for (let i = 0; i < out.length; i++) {
    out[i] = (bytes[i * 4] | (bytes[i * 4 + 1] << 8) | (bytes[i * 4 + 2] << 16) | (bytes[i * 4 + 3] << 24)) >>> 0;
  }
  return out;
}

function wordsToBytesLE(words: Uint32Array): Uint8Array {
  const out = new Uint8Array(words.length * 4);
  for (let i = 0; i < words.length; i++) {
    const w = words[i];
    out[i * 4] = w & 0xff;
    out[i * 4 + 1] = (w >>> 8) & 0xff;
    out[i * 4 + 2] = (w >>> 16) & 0xff;
    out[i * 4 + 3] = (w >>> 24) & 0xff;
  }
  return out;
}

export function scryptSync(password: any, salt: any, keylen: number, options?: any): Buffer {
  const opts = options || {};
  const N = Math.trunc(Number(opts.N) || 16384);
  const r = Math.trunc(Number(opts.r) || 8);
  const p = Math.trunc(Number(opts.p) || 1);
  const maxmem = Number(opts.maxmem) || 32 * 1024 * 1024;
  if (N < 2 || (N & (N - 1)) !== 0) throw new RangeError("Invalid scrypt N parameter");
  if (r <= 0 || p <= 0) throw new RangeError("Invalid scrypt r/p parameter");
  if (128 * r * N > maxmem + 128 * r * p) throw new RangeError("scrypt memory limit exceeded");
  const length = Math.trunc(Number(keylen));
  if (!Number.isFinite(length) || length < 0) throw new RangeError("Invalid keylen");
  const pwd = toBytes(password);
  const saltBytes = toBytes(salt);
  const blockSize = 128 * r;
  const B = pbkdf2Sync(pwd, saltBytes, 1, p * blockSize, "sha256");
  const result = new Uint8Array(p * blockSize);
  for (let i = 0; i < p; i++) {
    const words = bytesToWordsLE(new Uint8Array(B.subarray(i * blockSize, (i + 1) * blockSize)));
    const mixed = romix(words, N, r);
    result.set(wordsToBytesLE(mixed), i * blockSize);
  }
  return pbkdf2Sync(pwd, result, 1, length, "sha256");
}

type HashFn = (data: Uint8Array) => Uint8Array;

function normalizeAlgorithm(algorithm: string): string {
  return String(algorithm || "")
    .toLowerCase()
    .replace(/[-_]/g, "");
}

function hashFnFor(algorithm: string): HashFn {
  const name = normalizeAlgorithm(algorithm);
  if (name === "md5") return md5;
  if (name === "sha1") return sha1;
  if (name === "sha256") return sha256;
  if (name === "sha384") return sha384;
  if (name === "sha512") return sha512;
  if (name === "sha3224") return sha3_224;
  if (name === "sha3256") return sha3_256;
  if (name === "sha3384") return sha3_384;
  if (name === "sha3512") return sha3_512;
  throw new Error(`Digest method not supported: ${algorithm}`);
}

function blockSizeFor(algorithm: string): number {
  const name = normalizeAlgorithm(algorithm);
  if (name === "sha512" || name === "sha384") return 128;
  if (name === "sha3224") return 144;
  if (name === "sha3256") return 136;
  if (name === "sha3384") return 104;
  if (name === "sha3512") return 72;
  return 64;
}

class Hash {
  private chunks: Uint8Array[] = [];
  private finalized = false;
  constructor(private algorithm: string) {}
  update(data: any, encoding?: string) {
    if (this.finalized) throw new Error("Digest already called");
    this.chunks.push(toBytes(data, encoding));
    return this;
  }
  digest(encoding?: string) {
    if (this.finalized) throw new Error("Digest already called");
    this.finalized = true;
    const fn = hashFnFor(this.algorithm);
    const out = fn(concatBytes(this.chunks));
    const buf = Buffer.from(out);
    return encoding ? buf.toString(encoding as any) : buf;
  }
  copy() {
    const c = new Hash(this.algorithm);
    c.chunks = this.chunks.slice();
    return c;
  }
}

class Hmac {
  private chunks: Uint8Array[] = [];
  private finalized = false;
  private key: Uint8Array;
  private fn: HashFn;
  private blockSize: number;
  constructor(algorithm: string, key: any) {
    this.fn = hashFnFor(algorithm);
    this.blockSize = blockSizeFor(algorithm);
    let k = toBytes(key);
    if (k.length > this.blockSize) k = this.fn(k);
    const block = new Uint8Array(this.blockSize);
    block.set(k);
    this.key = block;
  }
  update(data: any, encoding?: string) {
    if (this.finalized) throw new Error("Digest already called");
    this.chunks.push(toBytes(data, encoding));
    return this;
  }
  digest(encoding?: string) {
    if (this.finalized) throw new Error("Digest already called");
    this.finalized = true;
    const ipad = new Uint8Array(this.blockSize);
    const opad = new Uint8Array(this.blockSize);
    for (let i = 0; i < this.blockSize; i++) {
      ipad[i] = this.key[i] ^ 0x36;
      opad[i] = this.key[i] ^ 0x5c;
    }
    const inner = this.fn(concatBytes([ipad, concatBytes(this.chunks)]));
    const out = this.fn(concatBytes([opad, inner]));
    const buf = Buffer.from(out);
    return encoding ? buf.toString(encoding as any) : buf;
  }
}

function fillRandom(bytes: Uint8Array) {
  let filled = 0;
  const g: any = globalThis as any;
  try {
    if (g.crypto && typeof g.crypto.getRandomValues === "function") {
      while (filled < bytes.length) {
        const chunk = bytes.subarray(filled, Math.min(filled + 65536, bytes.length));
        g.crypto.getRandomValues(chunk);
        filled += chunk.length;
      }
      return;
    }
  } catch {
    /* fall back to Math.random */
  }
  for (let i = filled; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
}

function randomBytes(size: number, cb?: (err: Error | null, buf: Buffer) => void): Buffer {
  const n = Math.max(0, Math.trunc(Number(size)) || 0);
  const bytes = new Uint8Array(n);
  fillRandom(bytes);
  const buf = Buffer.from(bytes);
  if (typeof cb === "function") queueMicrotask(() => cb(null, buf));
  return buf;
}

function hmacBytes(algorithm: string, key: Uint8Array, data: Uint8Array): Uint8Array {
  const out = new Hmac(algorithm, key).update(data).digest() as Buffer;
  return new Uint8Array(out.buffer.slice(out.byteOffset, out.byteOffset + out.byteLength));
}

export function pbkdf2Sync(password: any, salt: any, iterations: number, keylen: number, digest = "sha1"): Buffer {
  const iter = Math.trunc(Number(iterations));
  if (!Number.isFinite(iter) || iter <= 0) throw new RangeError("iterations must be a positive integer");
  const length = Math.trunc(Number(keylen));
  if (!Number.isFinite(length) || length < 0) throw new RangeError("keylen must be a non-negative integer");
  const algo = String(digest || "sha1");
  const pw = toBytes(password);
  const saltBytes = toBytes(salt);
  const hashLen = (new Hmac(algo, pw).digest() as Buffer).length;
  const blocks = Math.ceil(length / hashLen);
  const parts: Uint8Array[] = [];
  for (let block = 1; block <= blocks; block++) {
    const input = new Uint8Array(saltBytes.length + 4);
    input.set(saltBytes, 0);
    input[saltBytes.length] = (block >>> 24) & 0xff;
    input[saltBytes.length + 1] = (block >>> 16) & 0xff;
    input[saltBytes.length + 2] = (block >>> 8) & 0xff;
    input[saltBytes.length + 3] = block & 0xff;
    let u = hmacBytes(algo, pw, input);
    const t = new Uint8Array(u);
    for (let i = 1; i < iter; i++) {
      u = hmacBytes(algo, pw, u);
      for (let j = 0; j < t.length; j++) t[j] ^= u[j];
    }
    parts.push(t);
  }
  const total = new Uint8Array(parts.length * hashLen);
  let offset = 0;
  for (const p of parts) {
    total.set(p, offset);
    offset += p.length;
  }
  return Buffer.from(total.subarray(0, length));
}

export const cryptoShim = {
  createHash(algorithm: string) {
    return new Hash(algorithm);
  },
  // (platform note: createCipheriv/pbkdf2 are appended further below)
  createHmac(algorithm: string, key: any) {
    return new Hmac(algorithm, key);
  },
  createCipheriv(algorithm: string, key: any, iv: any, options?: any) {
    return createAesCipheriv(algorithm, key, iv, options);
  },
  createDecipheriv(algorithm: string, key: any, iv: any, options?: any) {
    return createAesDecipheriv(algorithm, key, iv, options);
  },
  pbkdf2Sync,
  pbkdf2(password: any, salt: any, iterations: number, keylen: number, digest: any, callback?: any) {
    let algo = digest;
    let cb = callback;
    if (typeof algo === "function") {
      cb = algo;
      algo = "sha1";
    }
    try {
      const out = pbkdf2Sync(password, salt, iterations, keylen, algo);
      if (typeof cb === "function") queueMicrotask(() => cb(null, out));
      return out;
    } catch (e) {
      if (typeof cb === "function") {
        queueMicrotask(() => cb(e));
        return;
      }
      throw e;
    }
  },
  getCiphers() {
    const out: string[] = [];
    for (const bits of ["128", "192", "256"]) {
      for (const mode of ["cbc", "ecb", "ctr", "cfb", "cfb8", "ofb", "gcm"]) out.push(`aes-${bits}-${mode}`);
    }
    return out;
  },
  scryptSync,
  scrypt(password: any, salt: any, keylen: number, options: any, callback?: any) {
    let opts = options;
    let cb = callback;
    if (typeof opts === "function") {
      cb = opts;
      opts = {};
    }
    try {
      const out = scryptSync(password, salt, keylen, opts);
      if (typeof cb === "function") queueMicrotask(() => cb(null, out));
      return out;
    } catch (e) {
      if (typeof cb === "function") {
        queueMicrotask(() => cb(e));
        return;
      }
      throw e;
    }
  },
  randomBytes,
  randomUUID() {
    const g: any = globalThis as any;
    if (g.crypto && typeof g.crypto.randomUUID === "function") return g.crypto.randomUUID();
    const b = randomBytes(16);
    b[6] = (b[6] & 0x0f) | 0x40;
    b[8] = (b[8] & 0x3f) | 0x80;
    const hex = b.toString("hex");
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
  },
  randomFill(buffer: any, offset: any = 0, size?: any, callback?: any) {
    let off = offset;
    let len = size;
    let cb = callback;
    if (typeof off === "function") {
      cb = off;
      off = 0;
      len = undefined;
    } else if (typeof len === "function") {
      cb = len;
      len = undefined;
    }
    const out = cryptoShim.randomFillSync(buffer, Number(off) || 0, len);
    if (typeof cb === "function") queueMicrotask(() => cb(null, out));
    return out;
  },
  randomFillSync(buffer: any, offset = 0, size?: number) {
    const view =
      buffer instanceof ArrayBuffer ? new Uint8Array(buffer) : new Uint8Array(buffer.buffer, buffer.byteOffset, buffer.byteLength);
    const start = Number(offset) || 0;
    const len = size === undefined ? view.length - start : Number(size);
    fillRandom(view.subarray(start, start + len));
    return buffer;
  },
  randomInt(min: any, max?: any, cb?: (err: Error | null, n: number) => void) {
    let lo: number;
    let hi: number;
    let callback: ((err: Error | null, n: number) => void) | undefined;
    if (typeof max === "function") {
      callback = max as (err: Error | null, n: number) => void;
      lo = 0;
      hi = Number(min);
    } else if (typeof min === "function") {
      callback = min as (err: Error | null, n: number) => void;
      lo = 0;
      hi = NaN;
    } else {
      callback = typeof cb === "function" ? cb : undefined;
      if (max === undefined) {
        lo = 0;
        hi = Number(min);
      } else {
        lo = Number(min);
        hi = Number(max);
      }
    }
    const low = Math.trunc(lo);
    const high = Math.trunc(hi);
    if (!Number.isFinite(low) || !Number.isFinite(high) || high <= low) {
      const err = new RangeError('The value of "max" must be greater than "min"');
      if (callback) {
        queueMicrotask(() => callback!(err, 0));
        return undefined;
      }
      throw err;
    }
    const range = high - low;
    const bytes = randomBytes(4);
    const val = bytes.readUInt32BE(0) % range;
    const out = low + val;
    if (callback) {
      queueMicrotask(() => callback!(null, out));
      return undefined;
    }
    return out;
  },
  timingSafeEqual(a: any, b: any) {
    const x = toBytes(a);
    const y = toBytes(b);
    if (x.length !== y.length) throw new Error("Input buffers must have the same byte length");
    let diff = 0;
    for (let i = 0; i < x.length; i++) diff |= x[i] ^ y[i];
    return diff === 0;
  },
  getHashes() {
    return ["md5", "sha1", "sha256", "sha384", "sha512", "sha3-224", "sha3-256", "sha3-384", "sha3-512"];
  },
  hash(algorithm: string, data: any, outputEncoding?: any) {
    const h = cryptoShim.createHash(algorithm).update(data);
    return outputEncoding ? h.digest(outputEncoding) : h.digest();
  },
  webcrypto: (globalThis as any).crypto,
};
