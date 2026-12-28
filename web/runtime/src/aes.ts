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

// Tables are built on first cipher use so booting the runtime does not pay
// for AES unless a game/plugin actually requires crypto.
let SBOX = new Uint8Array(0);
let INV_SBOX = new Uint8Array(0);
function ensureAesTables(): void {
  if (SBOX.length) return;
  const sbox = new Uint8Array(256);
  for (let x = 0; x < 256; x++) {
    const inv = gfInv(x);
    sbox[x] = inv ^ rotl8(inv, 1) ^ rotl8(inv, 2) ^ rotl8(inv, 3) ^ rotl8(inv, 4) ^ 0x63;
  }
  const invSbox = new Uint8Array(256);
  for (let x = 0; x < 256; x++) invSbox[sbox[x]] = x;
  SBOX = sbox;
  INV_SBOX = invSbox;
}

function xtime(x: number): number {
  return ((x << 1) ^ (x & 0x80 ? 0x1b : 0)) & 0xff;
}

function expandKey(key: Uint8Array): Uint32Array {
  ensureAesTables();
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
        ((SBOX[(temp >>> 24) & 0xff] << 24) | (SBOX[(temp >>> 16) & 0xff] << 16) | (SBOX[(temp >>> 8) & 0xff] << 8) | SBOX[temp & 0xff]) >>>
        0;
      temp ^= rcon << 24;
      rcon = gfMul(rcon, 2);
    } else if (nk > 6 && i % nk === 4) {
      temp =
        ((SBOX[(temp >>> 24) & 0xff] << 24) | (SBOX[(temp >>> 16) & 0xff] << 16) | (SBOX[(temp >>> 8) & 0xff] << 8) | SBOX[temp & 0xff]) >>>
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
  ensureAesTables();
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
  ensureAesTables();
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
  private mode: "ecb" | "cbc" | "ctr" | "cfb" | "cfb8" | "ofb";
  private words: Uint32Array;
  private iv: Uint8Array;
  private prev: Uint8Array;
  private counter: Uint8Array;
  private streamKs: Uint8Array = new Uint8Array(16);
  private streamPos = 16;
  private streamFeedback: Uint8Array;
  private cfbBlock: Uint8Array = new Uint8Array(16);
  private buffer: Uint8Array = new Uint8Array(0);
  private autoPadding: boolean;

  constructor(algorithm: string, keyInput: any, ivInput: any, encrypt: boolean, options?: AesCipherOptions) {
    const m = /^aes-(128|192|256)-(ecb|cbc|ctr|cfb8|cfb|ofb)$/i.exec(String(algorithm || ""));
    if (!m) throw new Error(`Cipher method not supported: ${algorithm}`);
    const keyBytesLength = Number(m[1]) / 8;
    const key = toBytes(keyInput);
    if (key.length !== keyBytesLength) {
      throw new Error(`Invalid key length for ${algorithm}: expected ${keyBytesLength} bytes`);
    }
    this.mode = m[2].toLowerCase() as "ecb" | "cbc" | "ctr" | "cfb" | "cfb8" | "ofb";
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
    this.streamFeedback = new Uint8Array(iv);
  }

  setAutoPadding(enabled = true) {
    this.autoPadding = !!enabled;
    return this;
  }

  update(data: any, inputEncoding?: any, outputEncoding?: any): any {
    if (typeof inputEncoding === "function") inputEncoding = undefined;
    const inBytes = toBytes(data, typeof inputEncoding === "string" ? inputEncoding : undefined);
    const outEnc = typeof outputEncoding === "string" ? outputEncoding : undefined;
    if (this.mode === "cfb8") {
      const out = new Uint8Array(inBytes.length);
      for (let p = 0; p < inBytes.length; p++) {
        const ks = encryptBlock(this.words, this.streamFeedback);
        const b = inBytes[p] ^ ks[0];
        out[p] = b;
        const fb = this.encrypt ? b : inBytes[p];
        this.streamFeedback.copyWithin(0, 1);
        this.streamFeedback[15] = fb;
      }
      return outputBytes(out, outEnc);
    }
    if (this.mode === "cfb" || this.mode === "ofb") {
      const out = new Uint8Array(inBytes.length);
      for (let p = 0; p < inBytes.length; p++) {
        if (this.streamPos >= 16) {
          this.streamKs = encryptBlock(this.words, this.streamFeedback);
          this.streamPos = 0;
          if (this.mode === "ofb") this.streamFeedback = new Uint8Array(this.streamKs);
        }
        const b = inBytes[p] ^ this.streamKs[this.streamPos];
        out[p] = b;
        if (this.mode === "cfb") {
          this.cfbBlock[this.streamPos] = this.encrypt ? b : inBytes[p];
        }
        this.streamPos++;
        if (this.mode === "cfb" && this.streamPos >= 16) {
          this.streamFeedback = new Uint8Array(this.cfbBlock);
        }
      }
      return outputBytes(out, outEnc);
    }
    if (this.mode === "ctr") {
      const out = new Uint8Array(inBytes.length);
      for (let p = 0; p < inBytes.length; p++) {
        if (this.streamPos >= 16) {
          this.streamKs = encryptBlock(this.words, this.counter);
          this.streamPos = 0;
          // Increment 128-bit big-endian counter once per generated block.
          for (let i = 15; i >= 0; i--) {
            this.counter[i] = (this.counter[i] + 1) & 0xff;
            if (this.counter[i] !== 0) break;
          }
        }
        out[p] = inBytes[p] ^ this.streamKs[this.streamPos];
        this.streamPos++;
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
    if (this.mode === "ctr" || this.mode === "cfb" || this.mode === "cfb8" || this.mode === "ofb") {
      return outputBytes(out, outEnc);
    }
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

const MASK128 = (1n << 128n) - 1n;
const GHASH_R = 0xe1000000000000000000000000000000n;

function gf128Mul(x: bigint, y: bigint): bigint {
  let z = 0n;
  let v = y;
  for (let i = 0; i < 128; i++) {
    if ((x >> BigInt(127 - i)) & 1n) z ^= v;
    const lsb = v & 1n;
    v >>= 1n;
    if (lsb) v ^= GHASH_R;
  }
  return z & MASK128;
}

function bytesToBigIntBE(bytes: Uint8Array, offset = 0, length = bytes.length - offset): bigint {
  let v = 0n;
  for (let i = 0; i < length; i++) v = (v << 8n) | BigInt(bytes[offset + i] || 0);
  return v;
}

function bigIntToBytesBE(v: bigint, length = 16): Uint8Array {
  const out = new Uint8Array(length);
  let x = v;
  for (let i = length - 1; i >= 0; i--) {
    out[i] = Number(x & 0xffn);
    x >>= 8n;
  }
  return out;
}

function inc32(counter: Uint8Array) {
  for (let i = 15; i >= 12; i--) {
    counter[i] = (counter[i] + 1) & 0xff;
    if (counter[i] !== 0) break;
  }
}

export class AesGcmCipher {
  private encrypt: boolean;
  private words: Uint32Array;
  private h: bigint;
  private j0: Uint8Array;
  private counter: Uint8Array;
  private ks: Uint8Array = new Uint8Array(16);
  private ksPos = 16;
  private aadBuffer: Uint8Array = new Uint8Array(0);
  private aadFlushed = false;
  private ctBuffer: Uint8Array = new Uint8Array(16);
  private ctBufferLen = 0;
  private ctTotal = 0n;
  private ghashX = 0n;
  private authTag: Uint8Array | null = null;
  private expectedTag: Uint8Array | null = null;

  constructor(algorithm: string, keyInput: any, ivInput: any, encrypt: boolean) {
    const m = /^aes-(128|192|256)-gcm$/i.exec(String(algorithm || ""));
    if (!m) throw new Error(`Cipher method not supported: ${algorithm}`);
    const key = toBytes(keyInput);
    if (key.length !== Number(m[1]) / 8) throw new Error(`Invalid key length for ${algorithm}`);
    if (ivInput === undefined || ivInput === null) throw new Error("Missing IV for cipher");
    const iv = toBytes(ivInput);
    this.encrypt = encrypt;
    this.words = expandKey(key);
    this.h = bytesToBigIntBE(encryptBlock(this.words, new Uint8Array(16)));
    if (iv.length === 12) {
      this.j0 = new Uint8Array(16);
      this.j0.set(iv, 0);
      this.j0[15] = 1;
    } else {
      // GHASH(IV || padding || length block) with zero initial state.
      const ivPadded = concat16(iv);
      let x = 0n;
      for (let off = 0; off < ivPadded.length; off += 16) {
        x = gf128Mul(x ^ bytesToBigIntBE(ivPadded, off, 16), this.h);
      }
      const lenBlock = new Uint8Array(16);
      const ivBits = BigInt(iv.length) * 8n;
      for (let i = 0; i < 8; i++) lenBlock[15 - i] = Number((ivBits >> BigInt(i * 8)) & 0xffn);
      x = gf128Mul(x ^ bytesToBigIntBE(lenBlock), this.h);
      this.j0 = bigIntToBytesBE(x, 16);
    }
    this.counter = new Uint8Array(this.j0);
    inc32(this.counter);
  }

  setAAD(data: any) {
    const bytes = toBytes(data);
    if (this.aadFlushed) {
      // Rare: feed extra AAD as an additional padded block.
      const padded = concat16(bytes);
      for (let off = 0; off < padded.length; off += 16) {
        this.ghashX = gf128Mul(this.ghashX ^ bytesToBigIntBE(padded, off, 16), this.h);
      }
      return this;
    }
    const merged = new Uint8Array(this.aadBuffer.length + bytes.length);
    merged.set(this.aadBuffer, 0);
    merged.set(bytes, this.aadBuffer.length);
    this.aadBuffer = merged;
    return this;
  }

  setAuthTag(tag: any) {
    this.expectedTag = toBytes(tag);
    return this;
  }

  getAuthTag(): Buffer {
    return Buffer.from(this.authTag || new Uint8Array(16));
  }

  setAutoPadding(_enabled = true) {
    return this;
  }

  private flushAad() {
    if (this.aadFlushed) return;
    this.aadFlushed = true;
    if (this.aadBuffer.length > 0) {
      const padded = concat16(this.aadBuffer);
      for (let off = 0; off < padded.length; off += 16) {
        this.ghashX = gf128Mul(this.ghashX ^ bytesToBigIntBE(padded, off, 16), this.h);
      }
    }
  }

  private feedCipherByte(b: number) {
    this.flushAad();
    this.ctBuffer[this.ctBufferLen++] = b;
    this.ctTotal++;
    if (this.ctBufferLen === 16) {
      this.ghashX = gf128Mul(this.ghashX ^ bytesToBigIntBE(this.ctBuffer, 0, 16), this.h);
      this.ctBufferLen = 0;
    }
  }

  private finishGhash(): bigint {
    this.flushAad();
    if (this.ctBufferLen > 0) {
      const padded = new Uint8Array(16);
      padded.set(this.ctBuffer.subarray(0, this.ctBufferLen));
      this.ghashX = gf128Mul(this.ghashX ^ bytesToBigIntBE(padded, 0, 16), this.h);
      this.ctBufferLen = 0;
    }
    const lenBlock = new Uint8Array(16);
    const aBits = BigInt(this.aadBuffer.length) * 8n;
    for (let i = 0; i < 8; i++) {
      lenBlock[7 - i] = Number((aBits >> BigInt(i * 8)) & 0xffn);
      lenBlock[15 - i] = Number(((this.ctTotal * 8n) >> BigInt(i * 8)) & 0xffn);
    }
    this.ghashX = gf128Mul(this.ghashX ^ bytesToBigIntBE(lenBlock), this.h);
    return this.ghashX;
  }

  update(data: any, inputEncoding?: any, outputEncoding?: any): any {
    const inBytes = toBytes(data, typeof inputEncoding === "string" ? inputEncoding : undefined);
    const outEnc = typeof outputEncoding === "string" ? outputEncoding : undefined;
    const out = new Uint8Array(inBytes.length);
    for (let i = 0; i < inBytes.length; i++) {
      if (this.ksPos >= 16) {
        this.ks = encryptBlock(this.words, this.counter);
        inc32(this.counter);
        this.ksPos = 0;
      }
      const b = inBytes[i] ^ this.ks[this.ksPos++];
      out[i] = b;
      this.feedCipherByte(this.encrypt ? b : inBytes[i]);
    }
    return outputBytes(out, outEnc);
  }

  final(outputEncoding?: any): any {
    if (outputEncoding !== undefined) {
      // GCM final emits no bytes; encoding ignored.
    }
    const ghash = this.finishGhash();
    const eJ0 = bytesToBigIntBE(encryptBlock(this.words, this.j0));
    const tag = bigIntToBytesBE(ghash ^ eJ0, 16);
    if (this.encrypt) {
      this.authTag = tag;
      return Buffer.alloc(0);
    }
    if (!this.expectedTag) throw new Error("Unsupported state or unable to authenticate data");
    let diff = 0;
    const len = Math.min(16, this.expectedTag.length);
    if (len !== 16) throw new Error("Unsupported state or unable to authenticate data");
    for (let i = 0; i < 16; i++) diff |= tag[i] ^ this.expectedTag[i];
    if (diff !== 0) throw new Error("Unsupported state or unable to authenticate data");
    return Buffer.alloc(0);
  }
}

function concat16(bytes: Uint8Array): Uint8Array {
  const len = Math.ceil(bytes.length / 16) * 16;
  const out = new Uint8Array(len);
  out.set(bytes, 0);
  return out;
}

export function createAesCipheriv(algorithm: string, key: any, iv: any, options?: AesCipherOptions) {
  if (/^aes-(128|192|256)-gcm$/i.test(String(algorithm || ""))) {
    return new AesGcmCipher(algorithm, key, iv, true);
  }
  return new AesCipher(algorithm, key, iv, true, options);
}

export function createAesDecipheriv(algorithm: string, key: any, iv: any, options?: AesCipherOptions) {
  if (/^aes-(128|192|256)-gcm$/i.test(String(algorithm || ""))) {
    return new AesGcmCipher(algorithm, key, iv, false);
  }
  return new AesCipher(algorithm, key, iv, false, options);
}
