import { Buffer } from "buffer";

// Pure-JS AES block cipher with CBC/ECB/CTR modes and PKCS#7 padding for
// crypto.createCipheriv/createDecipheriv compatibility.

function rotl8(x: number, n: number): number {
  return ((x << n) | (x >>> (8 - n))) & 0xff;
}

function gfMul(a: number, b: number): number {
  let p = 0;
  for (let i = 0; i < 8; i++) {
    if (b & 1) p ^= a;
    const hi = a & 0x80;
    a = (a << 1) & 0xff;
    if (hi) a ^= 0x1b;
    b >>>= 1;
  }
  return p & 0xff;
}

function gfInv(a: number): number {
  if (a === 0) return 0;
  let r = 1;
  let base = a;
  let e = 254;
  while (e > 0) {
    if (e & 1) r = gfMul(r, base);
    base = gfMul(base, base);
    e >>= 1;
  }
  return r;
}

const SBOX = new Uint8Array(256);
for (let x = 0; x < 256; x++) {
  const inv = gfInv(x);
  SBOX[x] = inv ^ rotl8(inv, 1) ^ rotl8(inv, 2) ^ rotl8(inv, 3) ^ rotl8(inv, 4) ^ 0x63;
}
const INV_SBOX = new Uint8Array(256);
for (let x = 0; x < 256; x++) INV_SBOX[SBOX[x]] = x;

function xtime(x: number): number {
  return ((x << 1) ^ (x & 0x80 ? 0x1b : 0)) & 0xff;
}

function expandKey(key: Uint8Array): Uint32Array {
  const nk = key.length / 4;
  const nr = nk + 6;
  const words = new Uint32Array(4 * (nr + 1));
  for (let i = 0; i < nk; i++) {
    words[i] = ((key[i * 4] << 24) | (key[i * 4 + 1] << 16) | (key[i * 4 + 2] << 8) | key[i * 4 + 3]) >>> 0;
  }
  let rcon = 1;
  for (let i = nk; i < words.length; i++) {
    let temp = words[i - 1];
    if (i % nk === 0) {
      temp = ((temp << 8) | (temp >>> 24)) >>> 0;
      temp =
        ((SBOX[(temp >>> 24) & 0xff] << 24) |
          (SBOX[(temp >>> 16) & 0xff] << 16) |
          (SBOX[(temp >>> 8) & 0xff] << 8) |
          SBOX[temp & 0xff]) >>>
        0;
      temp ^= rcon << 24;
      rcon = gfMul(rcon, 2);
    } else if (nk > 6 && i % nk === 4) {
      temp =
        ((SBOX[(temp >>> 24) & 0xff] << 24) |
          (SBOX[(temp >>> 16) & 0xff] << 16) |
          (SBOX[(temp >>> 8) & 0xff] << 8) |
          SBOX[temp & 0xff]) >>>
        0;
    }
    words[i] = (words[i - nk] ^ temp) >>> 0;
  }
  return words;
}

function addRoundKey(state: Uint8Array, words: Uint32Array, round: number) {
  for (let c = 0; c < 4; c++) {
    const w = words[round * 4 + c];
    state[c * 4] ^= (w >>> 24) & 0xff;
    state[c * 4 + 1] ^= (w >>> 16) & 0xff;
    state[c * 4 + 2] ^= (w >>> 8) & 0xff;
    state[c * 4 + 3] ^= w & 0xff;
  }
}

function encryptBlock(words: Uint32Array, block: Uint8Array): Uint8Array {
  const state = new Uint8Array(block);
  const nr = words.length / 4 - 1;
  addRoundKey(state, words, 0);
  for (let round = 1; round <= nr; round++) {
    for (let i = 0; i < 16; i++) state[i] = SBOX[state[i]];
    for (let r = 1; r < 4; r++) {
      const row = [state[r], state[r + 4], state[r + 8], state[r + 12]];
      for (let c = 0; c < 4; c++) state[r + c * 4] = row[(c + r) % 4];
    }
    if (round !== nr) {
      for (let c = 0; c < 4; c++) {
        const i = c * 4;
        const a0 = state[i];
        const a1 = state[i + 1];
        const a2 = state[i + 2];
        const a3 = state[i + 3];
        const t = a0 ^ a1 ^ a2 ^ a3;
        state[i] = a0 ^ t ^ xtime(a0 ^ a1);
        state[i + 1] = a1 ^ t ^ xtime(a1 ^ a2);
        state[i + 2] = a2 ^ t ^ xtime(a2 ^ a3);
        state[i + 3] = a3 ^ t ^ xtime(a3 ^ a0);
      }
    }
    addRoundKey(state, words, round);
  }
  return state;
}

function decryptBlock(words: Uint32Array, block: Uint8Array): Uint8Array {
  const state = new Uint8Array(block);
  const nr = words.length / 4 - 1;
  addRoundKey(state, words, nr);
  for (let round = nr - 1; round >= 0; round--) {
    for (let r = 1; r < 4; r++) {
      const row = [state[r], state[r + 4], state[r + 8], state[r + 12]];
      for (let c = 0; c < 4; c++) state[r + ((c + r) % 4) * 4] = row[c];
    }
    for (let i = 0; i < 16; i++) state[i] = INV_SBOX[state[i]];
    addRoundKey(state, words, round);
    if (round !== 0) {
      for (let c = 0; c < 4; c++) {
        const i = c * 4;
        const a0 = state[i];
        const a1 = state[i + 1];
        const a2 = state[i + 2];
        const a3 = state[i + 3];
        state[i] = gfMul(a0, 14) ^ gfMul(a1, 11) ^ gfMul(a2, 13) ^ gfMul(a3, 9);
        state[i + 1] = gfMul(a0, 9) ^ gfMul(a1, 14) ^ gfMul(a2, 11) ^ gfMul(a3, 13);
        state[i + 2] = gfMul(a0, 13) ^ gfMul(a1, 9) ^ gfMul(a2, 14) ^ gfMul(a3, 11);
        state[i + 3] = gfMul(a0, 11) ^ gfMul(a1, 13) ^ gfMul(a2, 9) ^ gfMul(a3, 14);
      }
    }
  }
  return state;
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

function concat(a: Uint8Array, b: Uint8Array): Uint8Array {
  if (!a.length) return new Uint8Array(b);
  if (!b.length) return new Uint8Array(a);
  const out = new Uint8Array(a.length + b.length);
  out.set(a, 0);
  out.set(b, a.length);
  return out;
}

function outputBytes(bytes: Uint8Array, encoding?: string): any {
  const buf = Buffer.from(bytes);
  return encoding ? buf.toString(encoding as any) : buf;
}

export interface AesCipherOptions {
  autoPadding?: boolean;
}

export class AesCipher {
  private encrypt: boolean;
  private mode: "ecb" | "cbc" | "ctr";
  private words: Uint32Array;
  private iv: Uint8Array;
  private prev: Uint8Array;
  private counter: Uint8Array;
  private buffer: Uint8Array = new Uint8Array(0);
  private autoPadding: boolean;

  constructor(algorithm: string, keyInput: any, ivInput: any, encrypt: boolean, options?: AesCipherOptions) {
    const m = /^aes-(128|192|256)-(ecb|cbc|ctr)$/i.exec(String(algorithm || ""));
    if (!m) throw new Error(`Cipher method not supported: ${algorithm}`);
    const keyBytesLength = Number(m[1]) / 8;
    const key = toBytes(keyInput);
    if (key.length !== keyBytesLength) {
      throw new Error(`Invalid key length for ${algorithm}: expected ${keyBytesLength} bytes`);
    }
    this.mode = m[2].toLowerCase() as "ecb" | "cbc" | "ctr";
    this.encrypt = encrypt;
    this.words = expandKey(key);
    this.autoPadding = options && options.autoPadding === false ? false : true;
    let iv: Uint8Array = new Uint8Array(16);
    if (this.mode !== "ecb") {
      if (ivInput === undefined || ivInput === null) throw new Error("Missing IV for cipher");
      iv = toBytes(ivInput);
      if (iv.length !== 16) throw new Error("Invalid IV length");
    }
    this.iv = iv;
    this.prev = new Uint8Array(iv);
    this.counter = new Uint8Array(iv);
  }

  setAutoPadding(enabled = true) {
    this.autoPadding = !!enabled;
    return this;
  }

  update(data: any, inputEncoding?: any, outputEncoding?: any): any {
    if (typeof inputEncoding === "function") inputEncoding = undefined;
    const inBytes = toBytes(data, typeof inputEncoding === "string" ? inputEncoding : undefined);
    const outEnc = typeof outputEncoding === "string" ? outputEncoding : undefined;
    if (this.mode === "ctr") {
      const out = new Uint8Array(inBytes.length);
      let offset = 0;
      while (offset < inBytes.length) {
        const ks = encryptBlock(this.words, this.counter);
        const n = Math.min(16, inBytes.length - offset);
        for (let i = 0; i < n; i++) out[offset + i] = inBytes[offset + i] ^ ks[i];
        offset += n;
        // Increment 128-bit big-endian counter.
        for (let i = 15; i >= 0; i--) {
          this.counter[i] = (this.counter[i] + 1) & 0xff;
          if (this.counter[i] !== 0) break;
        }
      }
      return outputBytes(out, outEnc);
    }
    this.buffer = concat(this.buffer, inBytes);
    const outBlocks: Uint8Array[] = [];
    const blockSize = 16;
    // For decrypt with padding, hold back the final full block until final().
    let usable = this.buffer.length;
    if (!this.encrypt && this.autoPadding && usable > 0 && usable % blockSize === 0) usable -= blockSize;
    usable -= usable % blockSize;
    let offset = 0;
    while (offset < usable) {
      const block = this.buffer.subarray(offset, offset + blockSize);
      if (this.encrypt) {
        const xored = new Uint8Array(blockSize);
        for (let i = 0; i < blockSize; i++) xored[i] = block[i] ^ this.prev[i];
        const enc = encryptBlock(this.words, xored);
        outBlocks.push(enc);
        this.prev = enc;
        if (this.mode === "ecb") this.prev = new Uint8Array(blockSize);
      } else {
        const dec = decryptBlock(this.words, block);
        const prev = this.prev;
        for (let i = 0; i < blockSize; i++) dec[i] ^= prev[i];
        outBlocks.push(dec);
        this.prev = new Uint8Array(block);
        if (this.mode === "ecb") this.prev = new Uint8Array(blockSize);
      }
      offset += blockSize;
    }
    this.buffer = new Uint8Array(this.buffer.subarray(offset));
    let out: Uint8Array = new Uint8Array(0);
    for (const b of outBlocks) out = concat(out, b);
    return outputBytes(out, outEnc);
  }

  final(outputEncoding?: any): any {
    const outEnc = typeof outputEncoding === "string" ? outputEncoding : undefined;
    let out: Uint8Array = new Uint8Array(0);
    if (this.mode === "ctr") return outputBytes(out, outEnc);
    const blockSize = 16;
    if (this.encrypt) {
      let data = this.buffer;
      if (this.autoPadding) {
        const pad = blockSize - (data.length % blockSize);
        const padded = new Uint8Array(data.length + pad);
        padded.set(data);
        padded.fill(pad, data.length);
        data = padded;
      } else if (data.length % blockSize !== 0) {
        throw new Error("data not multiple of block length");
      }
      const blocks: Uint8Array[] = [];
      for (let off = 0; off < data.length; off += blockSize) {
        const block = data.subarray(off, off + blockSize);
        if (this.mode === "cbc") {
          const xored = new Uint8Array(blockSize);
          for (let i = 0; i < blockSize; i++) xored[i] = block[i] ^ this.prev[i];
          const enc = encryptBlock(this.words, xored);
          blocks.push(enc);
          this.prev = enc;
        } else {
          blocks.push(encryptBlock(this.words, block));
        }
      }
      for (const b of blocks) out = concat(out, b);
      this.buffer = new Uint8Array(0);
      return outputBytes(out, outEnc);
    }
    // Decrypt remaining buffered blocks.
    if (this.buffer.length > 0) {
      if (this.buffer.length % blockSize !== 0) throw new Error("data not multiple of block length");
      let decoded: Uint8Array = new Uint8Array(0);
      for (let off = 0; off < this.buffer.length; off += blockSize) {
        const block = this.buffer.subarray(off, off + blockSize);
        const dec = decryptBlock(this.words, block);
        if (this.mode === "cbc") {
          for (let i = 0; i < blockSize; i++) dec[i] ^= this.prev[i];
          this.prev = new Uint8Array(block);
        }
        decoded = concat(decoded, dec);
      }
      this.buffer = new Uint8Array(0);
      if (this.autoPadding) {
        if (decoded.length === 0) throw new Error("bad decrypt");
        const pad = decoded[decoded.length - 1];
        if (pad < 1 || pad > blockSize || pad > decoded.length) throw new Error("bad decrypt");
        for (let i = decoded.length - pad; i < decoded.length; i++) {
          if (decoded[i] !== pad) throw new Error("bad decrypt");
        }
        decoded = decoded.subarray(0, decoded.length - pad);
      }
      out = decoded;
    } else if (this.autoPadding && this.encrypt === false) {
      // If all blocks were already emitted (autoPadding false) nothing to do.
    }
    return outputBytes(out, outEnc);
  }
}

export function createAesCipheriv(algorithm: string, key: any, iv: any, options?: AesCipherOptions) {
  return new AesCipher(algorithm, key, iv, true, options);
}

export function createAesDecipheriv(algorithm: string, key: any, iv: any, options?: AesCipherOptions) {
  return new AesCipher(algorithm, key, iv, false, options);
}
