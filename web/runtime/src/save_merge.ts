// Three-way merge helpers for save-file conflicts: compares both the local and
// cloud versions against the common base (the last synced snapshot) and merges
// non-overlapping edits. Supports generic UTF-8 line text and JSON values.

function decodeText(bytes: Uint8Array): string | null {
  let bad = 0;
  const sample = Math.min(bytes.length, 4096);
  for (let i = 0; i < sample; i++) {
    const b = bytes[i];
    if (b < 9 || (b > 13 && b < 32)) bad++;
  }
  if (sample > 0 && bad > sample * 0.02) return null;
  try {
    return new TextDecoder("utf-8", { fatal: false }).decode(bytes);
  } catch {
    return null;
  }
}

function encodeText(text: string): Uint8Array {
  return new TextEncoder().encode(text);
}

interface LineHunk {
  start: number;
  end: number;
  lines: string[];
}

function diffLineHunks(base: string[], other: string[]): LineHunk[] | null {
  const n = base.length;
  const m = other.length;
  if (n * m > 4_000_000) return null;
  const cols = m + 1;
  const dp = new Uint32Array((n + 1) * cols);
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      if (base[i] === other[j]) dp[i * cols + j] = dp[(i + 1) * cols + j + 1] + 1;
      else dp[i * cols + j] = Math.max(dp[(i + 1) * cols + j], dp[i * cols + j + 1]);
    }
  }
  const matches: Array<[number, number]> = [];
  let i = 0;
  let j = 0;
  while (i < n && j < m) {
    if (base[i] === other[j]) {
      matches.push([i, j]);
      i++;
      j++;
    } else if (dp[(i + 1) * cols + j] >= dp[i * cols + j + 1]) {
      i++;
    } else {
      j++;
    }
  }
  const hunks: LineHunk[] = [];
  let basePos = 0;
  let otherPos = 0;
  for (const [bi, oi] of matches) {
    if (bi > basePos || oi > otherPos) {
      hunks.push({ start: basePos, end: bi, lines: other.slice(otherPos, oi) });
    }
    basePos = bi + 1;
    otherPos = oi + 1;
  }
  if (basePos < n || otherPos < m) {
    hunks.push({ start: basePos, end: n, lines: other.slice(otherPos, m) });
  }
  return hunks;
}

function sameStringLines(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) if (a[i] !== b[i]) return false;
  return true;
}

function sameHunk(a: LineHunk, b: LineHunk): boolean {
  return a.start === b.start && a.end === b.end && sameStringLines(a.lines, b.lines);
}

function hunksConflict(a: LineHunk, b: LineHunk): boolean {
  const aIns = a.start === a.end;
  const bIns = b.start === b.end;
  if (aIns && bIns) return a.start === b.start;
  // Insertions at the exact boundary of a replaced range are applied safely
  // by the bottom-up splice ordering; only insertions strictly inside conflict.
  if (aIns) return a.start > b.start && a.start < b.end;
  if (bIns) return b.start > a.start && b.start < a.end;
  return a.start < b.end && b.start < a.end;
}

function mergeLineHunks(baseLines: string[], localHunks: LineHunk[], serverHunks: LineHunk[]): string[] | null {
  const combined: LineHunk[] = [];
  for (const h of [...localHunks, ...serverHunks]) {
    const duplicate = combined.find((c) => sameHunk(c, h));
    if (duplicate) continue;
    for (const c of combined) {
      if (hunksConflict(c, h)) return null;
    }
    combined.push(h);
  }
  combined.sort((a, b) => b.start - a.start || b.end - a.end);
  const merged = baseLines.slice();
  for (const h of combined) {
    // Insertions and replacements at the same start are applied bottom-up;
    // replacements first avoids ambiguous ordering with adjacent insertions.
    merged.splice(h.start, h.end - h.start, ...h.lines);
  }
  return merged;
}

function mergeText(baseText: string, localText: string, serverText: string): string | null {
  if (!baseText.includes("\n")) return null;
  const newline = baseText.includes("\r\n") ? "\r\n" : "\n";
  const split = (text: string) => text.split(/\r?\n/);
  const baseLines = split(baseText);
  const localLines = split(localText);
  const serverLines = split(serverText);
  if (baseLines.length > 4000 || localLines.length > 4000 || serverLines.length > 4000) return null;
  const localHunks = diffLineHunks(baseLines, localLines);
  const serverHunks = diffLineHunks(baseLines, serverLines);
  if (!localHunks || !serverHunks) return null;
  const merged = mergeLineHunks(baseLines, localHunks, serverHunks);
  if (!merged) return null;
  return merged.join(newline);
}

function isPlainObject(v: any): boolean {
  return v !== null && typeof v === "object" && !Array.isArray(v);
}

function deepEqualJson(a: any, b: any): boolean {
  if (Object.is(a, b)) return true;
  if (Array.isArray(a) && Array.isArray(b)) {
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) if (!deepEqualJson(a[i], b[i])) return false;
    return true;
  }
  if (isPlainObject(a) && isPlainObject(b)) {
    const ak = Object.keys(a);
    const bk = Object.keys(b);
    if (ak.length !== bk.length) return false;
    for (const k of ak) {
      if (!Object.prototype.hasOwnProperty.call(b, k) || !deepEqualJson(a[k], b[k])) return false;
    }
    return true;
  }
  return false;
}

const MISSING = Symbol("missing");
type MergeVal = any | typeof MISSING;

function mergeJsonValue(base: MergeVal, local: MergeVal, server: MergeVal): { ok: boolean; value?: MergeVal } {
  if (deepEqualJson(local, server)) return { ok: true, value: local };
  if (deepEqualJson(local, base)) return { ok: true, value: server };
  if (deepEqualJson(server, base)) return { ok: true, value: local };
  if (isPlainObject(local) && isPlainObject(server)) {
    const baseObj = isPlainObject(base) ? base : {};
    const merged: Record<string, any> = {};
    const keys = new Set([...Object.keys(baseObj), ...Object.keys(local), ...Object.keys(server)]);
    for (const key of keys) {
      const b = key in baseObj ? baseObj[key] : MISSING;
      const l = key in local ? local[key] : MISSING;
      const s = key in server ? server[key] : MISSING;
      const res = mergeJsonValue(b, l, s);
      if (!res.ok) return { ok: false };
      if (res.value !== MISSING) merged[key] = res.value;
    }
    return { ok: true, value: merged };
  }
  return { ok: false };
}

function mergeJson(baseText: string, localText: string, serverText: string): string | null {
  const trimAll = [baseText, localText, serverText].map((t) => t.trim());
  if (!trimAll.some((t) => t.startsWith("{") || t.startsWith("["))) return null;
  let b: any, l: any, s: any;
  try {
    b = JSON.parse(baseText);
    l = JSON.parse(localText);
    s = JSON.parse(serverText);
  } catch {
    return null;
  }
  const res = mergeJsonValue(b, l, s);
  if (!res.ok || res.value === MISSING) return null;
  const trailingNewline = baseText.endsWith("\n") || localText.endsWith("\n") || serverText.endsWith("\n");
  const pretty = baseText.includes("\n") || localText.includes("\n") || serverText.includes("\n");
  let out = pretty ? JSON.stringify(res.value, null, 2) : JSON.stringify(res.value);
  if (trailingNewline) out += "\n";
  return out;
}

/** Merges base/local/server saves with JSON-aware and multi-hunk line merging. */
export function mergeSaveThreeWay(base: Uint8Array, local: Uint8Array, server: Uint8Array): Uint8Array | null {
  if (!base.length || !local.length || !server.length) return null;
  const baseText = decodeText(base);
  const localText = decodeText(local);
  const serverText = decodeText(server);
  if (baseText === null || localText === null || serverText === null) return null;
  if (baseText === localText) return server;
  if (baseText === serverText) return local;
  if (localText === serverText) return local;
  const jsonMerged = mergeJson(baseText, localText, serverText);
  if (jsonMerged !== null) return encodeText(jsonMerged);
  const textMerged = mergeText(baseText, localText, serverText);
  if (textMerged !== null) return encodeText(textMerged);
  return null;
}
