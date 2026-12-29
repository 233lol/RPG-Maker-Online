import { base64ToBytes, bytesToBase64 } from "./util";

// Value codec for plugin storage sync: JSON-safe encoding of Map/Set/RegExp/
// Date/TypedArray/ArrayBuffer/BigInt/Blob/File values plus UTF-8 byte sizing.
export function utf8ByteLength(s: string): number {
  let bytes = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 0x80) bytes += 1;
    else if (c < 0x800) bytes += 2;
    else if (c >= 0xd800 && c <= 0xdbff && i + 1 < s.length) {
      const d = s.charCodeAt(i + 1);
      if (d >= 0xdc00 && d <= 0xdfff) {
        bytes += 4;
        i++;
      } else {
        bytes += 3;
      }
    } else {
      bytes += 3;
    }
  }
  return bytes;
}
function setOwnProperty(obj: Record<string, any>, key: string, value: any) {
  Object.defineProperty(obj, key, { value, enumerable: true, writable: true, configurable: true });
}

export function encodeValue(v: any, seen: WeakSet<object> = new WeakSet()): any {
  if (v === null || typeof v === "string" || typeof v === "number" || typeof v === "boolean") return v;
  if (v === undefined) return { $rmo: "undef" };
  if (typeof v === "bigint") return { $rmo: "bigint", v: v.toString() };
  if (typeof v === "function" || typeof v === "symbol") return { $rmo: "undef" };
  if (v instanceof Date) return { $rmo: "date", v: v.getTime() };
  if (v instanceof RegExp) return { $rmo: "re", v: [v.source, v.flags] };
  if (v instanceof ArrayBuffer) return { $rmo: "ab", v: bytesToBase64(new Uint8Array(v)) };
  if (ArrayBuffer.isView(v)) {
    const view = v as any;
    return {
      $rmo: "ta",
      c: view.constructor?.name || "Uint8Array",
      v: bytesToBase64(new Uint8Array(v.buffer, v.byteOffset, v.byteLength)),
    };
  }
  if (typeof v === "object") {
    if (seen.has(v)) return { $rmo: "undef" };
    seen.add(v);
    try {
      if (v instanceof Map) {
        const entries: any[] = [];
        for (const [k, val] of v) entries.push([encodeValue(k, seen), encodeValue(val, seen)]);
        return { $rmo: "map", v: entries };
      }
      if (v instanceof Set) {
        const items: any[] = [];
        for (const val of v) items.push(encodeValue(val, seen));
        return { $rmo: "set", v: items };
      }
      if (Array.isArray(v)) return { $rmo: "arr", v: v.map((item) => encodeValue(item, seen)) };
      const out: Record<string, any> = {};
      for (const k of Object.keys(v)) {
        try {
          setOwnProperty(out, k, encodeValue((v as any)[k], seen));
        } catch {
          setOwnProperty(out, k, { $rmo: "undef" });
        }
      }
      return { $rmo: "obj", v: out };
    } finally {
      seen.delete(v);
    }
  }
  return { $rmo: "undef" };
}

export async function encodeValueAsync(v: any, seen: WeakSet<object> = new WeakSet()): Promise<any> {
  if (typeof Blob !== "undefined" && v instanceof Blob) {
    const bytes = new Uint8Array(await v.arrayBuffer());
    const out: any = { $rmo: "blob", t: typeof v.type === "string" ? v.type : "", v: bytesToBase64(bytes) };
    const name = (v as any).name;
    if (typeof name === "string" && name) out.f = name;
    return out;
  }
  if (
    v === null ||
    typeof v !== "object" ||
    v instanceof Date ||
    v instanceof RegExp ||
    v instanceof ArrayBuffer ||
    ArrayBuffer.isView(v)
  ) {
    return encodeValue(v, seen);
  }
  if (seen.has(v)) return { $rmo: "undef" };
  seen.add(v);
  try {
    if (v instanceof Map) {
      const entries: any[] = [];
      for (const [k, val] of v) entries.push([await encodeValueAsync(k, seen), await encodeValueAsync(val, seen)]);
      return { $rmo: "map", v: entries };
    }
    if (v instanceof Set) {
      const items: any[] = [];
      for (const val of v) items.push(await encodeValueAsync(val, seen));
      return { $rmo: "set", v: items };
    }
    if (Array.isArray(v)) {
      const items: any[] = [];
      for (const item of v) items.push(await encodeValueAsync(item, seen));
      return { $rmo: "arr", v: items };
    }
    const out: Record<string, any> = {};
    for (const k of Object.keys(v)) {
      try {
        setOwnProperty(out, k, await encodeValueAsync((v as any)[k], seen));
      } catch {
        setOwnProperty(out, k, { $rmo: "undef" });
      }
    }
    return { $rmo: "obj", v: out };
  } finally {
    seen.delete(v);
  }
}

export function decodeValue(v: any): any {
  if (v && typeof v === "object" && typeof v.$rmo === "string") {
    switch (v.$rmo) {
      case "undef":
        return undefined;
      case "blob": {
        const bytes = base64ToBytes(v.v || "");
        const type = typeof v.t === "string" ? v.t : "";
        try {
          if (typeof v.f === "string" && v.f && typeof (globalThis as any).File === "function") {
            return new (globalThis as any).File([bytes as unknown as BlobPart], v.f, { type });
          }
          if (typeof Blob === "function") return new Blob([bytes as unknown as BlobPart], { type });
        } catch {
          /* fall through to bytes */
        }
        return bytes;
      }
      case "bigint": {
        try {
          return BigInt(v.v);
        } catch {
          return 0;
        }
      }
      case "date":
        return new Date(v.v);
      case "re": {
        try {
          return new RegExp(v.v?.[0] ?? "", v.v?.[1] ?? "");
        } catch {
          return /(?:)/;
        }
      }
      case "map": {
        const out = new Map<any, any>();
        if (Array.isArray(v.v)) {
          for (const pair of v.v) {
            if (Array.isArray(pair)) out.set(decodeValue(pair[0]), decodeValue(pair[1]));
          }
        }
        return out;
      }
      case "set": {
        const out = new Set<any>();
        if (Array.isArray(v.v)) for (const item of v.v) out.add(decodeValue(item));
        return out;
      }
      case "ab": {
        const bytes = base64ToBytes(v.v || "");
        return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
      }
      case "ta": {
        const bytes = base64ToBytes(v.v || "");
        const allowed = new Set([
          "Int8Array",
          "Uint8Array",
          "Uint8ClampedArray",
          "Int16Array",
          "Uint16Array",
          "Int32Array",
          "Uint32Array",
          "Float32Array",
          "Float64Array",
          "BigInt64Array",
          "BigUint64Array",
          "DataView",
        ]);
        if (allowed.has(v.c)) {
          try {
            const Ctor = (globalThis as any)[v.c];
            if (typeof Ctor === "function") {
              return new Ctor(bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength));
            }
          } catch {
            /* fall through */
          }
        }
        return bytes;
      }
      case "arr":
        return Array.isArray(v.v) ? v.v.map(decodeValue) : [];
      case "obj": {
        const out: Record<string, any> = {};
        for (const k of Object.keys(v.v || {})) setOwnProperty(out, k, decodeValue(v.v[k]));
        return out;
      }
    }
  }
  return v;
}
