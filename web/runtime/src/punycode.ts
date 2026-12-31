// Lightweight RFC 3492 Punycode implementation compatible with Node's
// deprecated "punycode" built-in module. Mirrors the public API plugins use:
// encode/decode, toASCII/toUnicode and the ucs2 helpers.

const maxInt = 2147483647;
const base = 36;
const tMin = 1;
const tMax = 26;
const skew = 38;
const damp = 700;
const initialBias = 72;
const initialN = 128;
const delimiter = "-";

function ucs2decode(input: string): number[] {
  const output: number[] = [];
  let counter = 0;
  const length = input.length;
  while (counter < length) {
    const value = input.charCodeAt(counter++);
    if (value >= 0xd800 && value <= 0xdbff && counter < length) {
      const extra = input.charCodeAt(counter++);
      if ((extra & 0xfc00) === 0xdc00) {
        output.push(((value & 0x3ff) << 10) + (extra & 0x3ff) + 0x10000);
      } else {
        output.push(value, extra);
      }
    } else {
      output.push(value);
    }
  }
  return output;
}

function ucs2encode(input: number[]): string {
  let output = "";
  for (const value of input) output += String.fromCodePoint(value);
  return output;
}

function adapt(delta: number, numPoints: number, firstTime: boolean): number {
  let k = 0;
  delta = firstTime ? Math.floor(delta / damp) : delta >> 1;
  delta += Math.floor(delta / numPoints);
  for (; delta > ((base - tMin) * tMax) >> 1; k += base) {
    delta = Math.floor(delta / (base - tMin));
  }
  return Math.floor(k + ((base - tMin + 1) * delta) / (delta + skew));
}

function digitToBasic(digit: number): number {
  return digit + 22 + 75 * (digit < 26 ? 1 : 0);
}

function basicToDigit(codePoint: number): number {
  if (codePoint >= 48 && codePoint < 58) return codePoint - 22;
  if (codePoint >= 65 && codePoint < 91) return codePoint - 65;
  if (codePoint >= 97 && codePoint < 123) return codePoint - 97;
  return base;
}

function decode(input: string): string {
  const text = String(input);
  const output: number[] = [];
  const inputLength = text.length;
  let i = 0;
  let n = initialN;
  let bias = initialBias;
  let basic = text.lastIndexOf(delimiter);
  if (basic < 0) basic = 0;
  for (let j = 0; j < basic; j++) {
    if (text.charCodeAt(j) >= 0x80) throw new RangeError("Illegal input");
    output.push(text.charCodeAt(j));
  }
  for (let index = basic > 0 ? basic + 1 : 0; index < inputLength;) {
    const oldi = i;
    let w = 1;
    for (let k = base; ; k += base) {
      if (index >= inputLength) throw new RangeError("Invalid input");
      const digit = basicToDigit(text.charCodeAt(index++));
      if (digit >= base) throw new RangeError("Invalid input");
      if (digit > Math.floor((maxInt - i) / w)) throw new RangeError("Overflow");
      i += digit * w;
      const t = k <= bias ? tMin : k >= bias + tMax ? tMax : k - bias;
      if (digit < t) break;
      if (w > Math.floor(maxInt / (base - t))) throw new RangeError("Overflow");
      w *= base - t;
    }
    const out = output.length + 1;
    bias = adapt(i - oldi, out, oldi === 0);
    if (Math.floor(i / out) > maxInt - n) throw new RangeError("Overflow");
    n += Math.floor(i / out);
    i %= out;
    output.splice(i++, 0, n);
  }
  return ucs2encode(output);
}

function encode(input: string): string {
  const inputArray = ucs2decode(String(input));
  const output: string[] = [];
  let n = initialN;
  let delta = 0;
  let bias = initialBias;
  for (const cp of inputArray) {
    if (cp < 0x80) output.push(String.fromCharCode(cp));
  }
  const basicLength = output.length;
  let handledCPCount = basicLength;
  if (basicLength) output.push(delimiter);
  for (; handledCPCount < inputArray.length;) {
    let m = maxInt;
    for (const cp of inputArray) {
      if (cp >= n && cp < m) m = cp;
    }
    if (m - n > Math.floor((maxInt - delta) / (handledCPCount + 1))) throw new RangeError("Overflow");
    delta += (m - n) * (handledCPCount + 1);
    n = m;
    for (const cp of inputArray) {
      if (cp < n) {
        delta++;
        if (delta > maxInt) throw new RangeError("Overflow");
      }
      if (cp === n) {
        let q = delta;
        for (let k = base; ; k += base) {
          const t = k <= bias ? tMin : k >= bias + tMax ? tMax : k - bias;
          if (q < t) break;
          const qMinusT = q - t;
          const baseMinusT = base - t;
          output.push(String.fromCharCode(digitToBasic(t + (qMinusT % baseMinusT))));
          q = Math.floor(qMinusT / baseMinusT);
        }
        output.push(String.fromCharCode(digitToBasic(q)));
        bias = adapt(delta, handledCPCount + 1, handledCPCount === basicLength);
        delta = 0;
        handledCPCount++;
      }
    }
    delta++;
    n++;
  }
  return output.join("");
}

function mapDomain(domain: string, callback: (label: string) => string): string {
  return String(domain)
    .split(".")
    .map((label) => callback(label))
    .join(".");
}

function toASCII(input: string): string {
  return mapDomain(input, (label) => {
    if (!/[^\0-\x7f]/.test(label)) return label;
    return "xn--" + encode(label);
  });
}

function toUnicode(input: string): string {
  return mapDomain(input, (label) => {
    if (!/^xn--/i.test(label)) return label;
    try {
      return decode(label.slice(4));
    } catch {
      return label;
    }
  });
}

export const punycodeModule: {
  version: string;
  ucs2: { decode: (input: string) => number[]; encode: (input: number[]) => string };
  decode: (input: string) => string;
  encode: (input: string) => string;
  toASCII: (input: string) => string;
  toUnicode: (input: string) => string;
} = {
  version: "2.3.1",
  ucs2: { decode: ucs2decode, encode: ucs2encode },
  decode,
  encode,
  toASCII,
  toUnicode,
};
