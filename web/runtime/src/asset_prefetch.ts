// Background asset prefetch for the read-only game directory. RPG Maker
// plugins often read JSON/JS via the synchronous fs shim; prefetching the
// common non-map data files asynchronously seeds the in-memory VirtualFS cache
// (and the browser HTTP cache) so those reads avoid blocking sync XHRs.

export interface AssetDirEntry {
  name: string;
  dir: boolean;
}

const CORE_DATA_FILES = [
  "System.json",
  "MapInfos.json",
  "Actors.json",
  "Classes.json",
  "Skills.json",
  "Items.json",
  "Weapons.json",
  "Armors.json",
  "Enemies.json",
  "States.json",
  "Tilesets.json",
  "CommonEvents.json",
  "Animations.json",
  "Troops.json",
];

export function planAssetPrefetch(dirs: Record<string, AssetDirEntry[]>, maxFiles = 80): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  const add = (rel: string) => {
    const clean = rel.replace(/^\/+|\/+$/g, "");
    if (!clean || seen.has(clean) || out.length >= maxFiles) return;
    seen.add(clean);
    out.push(clean);
  };
  // Core data files first.
  for (const name of CORE_DATA_FILES) add("data/" + name);
  const data = [[...(dirs["data"] || [])].sort((a, b) => a.name.localeCompare(b.name))];
  for (const list of data) {
    for (const e of list) {
      if (e.dir) continue;
      const low = e.name.toLowerCase();
      if (!low.endsWith(".json")) continue;
      // MapXXX.json is prefetched on demand around transfers.
      if (/^map\d+\.json$/.test(low) && low !== "mapinfos.json") continue;
      add("data/" + e.name);
    }
  }
  for (const dir of ["js", "js/plugins"]) {
    for (const e of [...(dirs[dir] || [])].sort((a, b) => a.name.localeCompare(b.name))) {
      if (e.dir) continue;
      const low = e.name.toLowerCase();
      if (!low.endsWith(".js") && !low.endsWith(".json")) continue;
      add(dir + "/" + e.name);
    }
  }
  for (const e of [...(dirs["img/system"] || [])].sort((a, b) => a.name.localeCompare(b.name))) {
    if (e.dir) continue;
    if (/\.(png|webp|jpg|jpeg)$/i.test(e.name)) add("img/system/" + e.name);
  }
  add("package.json");
  return out.slice(0, maxFiles);
}

export interface AssetPrefetchOptions {
  base: string;
  paths: string[];
  fetchFn: typeof fetch;
  /** Stores parsed bytes in the VFS asset cache; may be omitted. */
  seed?: (rel: string, bytes: Uint8Array) => void;
  concurrency?: number;
  maxTotalBytes?: number;
  maxFileBytes?: number;
}

export interface AssetPrefetchResult {
  loaded: number;
  failed: number;
  skipped: number;
  bytes: number;
}

function assetUrl(base: string, rel: string): string {
  return (
    (base || "").replace(/\/+$/, "") +
    "/" +
    rel
      .split("/")
      .map((part) => encodeURIComponent(part))
      .join("/")
  );
}

function safeRelativeAsset(rel: string): string | null {
  const clean = rel.replace(/^\/+|\/+$/g, "");
  if (!clean) return null;
  const parts = clean.split(/[\\/]/);
  for (const part of parts) {
    if (!part || part === "." || part === "..") return null;
  }
  return parts.join("/");
}

function concatChunks(chunks: Uint8Array[], total: number): Uint8Array {
  if (chunks.length === 1) return chunks[0];
  const out = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return out;
}

export async function prefetchAssetCache(opts: AssetPrefetchOptions): Promise<AssetPrefetchResult> {
  const result: AssetPrefetchResult = { loaded: 0, failed: 0, skipped: 0, bytes: 0 };
  const seen = new Set<string>();
  const paths: string[] = [];
  for (const p of opts.paths) {
    if (typeof p !== "string" || !p.length) continue;
    const safe = safeRelativeAsset(p);
    if (!safe) {
      result.skipped++;
      continue;
    }
    if (seen.has(safe)) continue;
    seen.add(safe);
    paths.push(safe);
  }
  if (!paths.length || typeof opts.fetchFn !== "function") return result;
  const maxTotal = opts.maxTotalBytes && opts.maxTotalBytes > 0 ? opts.maxTotalBytes : 12 * 1024 * 1024;
  const maxFile = opts.maxFileBytes && opts.maxFileBytes > 0 ? opts.maxFileBytes : 4 * 1024 * 1024;
  const concurrency = Math.max(1, Math.min(6, Math.floor(opts.concurrency || 4)));
  let next = 0;
  let committed = 0;
  let reserved = 0;

  const tryReserve = (amount: number): boolean => {
    if (amount <= 0) return true;
    if (committed + reserved + amount > maxTotal) return false;
    reserved += amount;
    return true;
  };
  const release = (amount: number) => {
    if (amount > 0) reserved = Math.max(0, reserved - amount);
  };

  const readBody = async (res: Response, initialReserved: number): Promise<Uint8Array | null> => {
    let reservedHere = initialReserved;
    const reserveMore = (amount: number): boolean => {
      if (amount <= 0) return true;
      if (!tryReserve(amount)) return false;
      reservedHere += amount;
      return true;
    };
    const cleanup = () => {
      if (reservedHere > 0) {
        release(reservedHere);
        reservedHere = 0;
      }
    };
    try {
      const body: any = (res as any).body;
      let bytes: Uint8Array;
      if (body && typeof body.getReader === "function") {
        const reader = body.getReader();
        const chunks: Uint8Array[] = [];
        let total = 0;
        let tooBig = false;
        try {
          for (;;) {
            const { done, value } = await reader.read();
            if (done) break;
            if (!value) continue;
            const chunk = value instanceof Uint8Array ? value : new Uint8Array(value);
            total += chunk.byteLength;
            if (total > maxFile || !reserveMore(total - reservedHere)) {
              tooBig = true;
              try {
                await reader.cancel();
              } catch {
                /* ignore */
              }
              break;
            }
            chunks.push(chunk);
          }
        } finally {
          try {
            reader.releaseLock?.();
          } catch {
            /* ignore */
          }
        }
        if (tooBig) {
          cleanup();
          return null;
        }
        bytes = concatChunks(chunks, total);
      } else {
        bytes = new Uint8Array(await res.arrayBuffer());
        if (bytes.byteLength > maxFile || !reserveMore(bytes.byteLength - reservedHere)) {
          cleanup();
          return null;
        }
      }
      cleanup();
      committed += bytes.byteLength;
      return bytes;
    } catch (err) {
      cleanup();
      throw err;
    }
  };

  const worker = async () => {
    for (;;) {
      const rel = paths[next++];
      if (!rel) return;
      if (committed + reserved >= maxTotal) {
        result.skipped++;
        continue;
      }
      let res: Response;
      try {
        res = await opts.fetchFn(assetUrl(opts.base, rel), { credentials: "same-origin" });
      } catch {
        result.failed++;
        continue;
      }
      if (!res.ok) {
        result.failed++;
        continue;
      }
      const declared = Number(res.headers?.get?.("Content-Length") || 0);
      if (declared > maxFile || declared > maxTotal) {
        result.skipped++;
        try {
          await res.body?.cancel?.();
        } catch {
          /* ignore */
        }
        continue;
      }
      let initialReserved = 0;
      if (declared > 0) {
        if (!tryReserve(declared)) {
          result.skipped++;
          try {
            await res.body?.cancel?.();
          } catch {
            /* ignore */
          }
          continue;
        }
        initialReserved = declared;
      }
      let bytes: Uint8Array | null;
      try {
        bytes = await readBody(res, initialReserved);
      } catch {
        result.failed++;
        continue;
      }
      if (!bytes) {
        result.skipped++;
        continue;
      }
      result.bytes += bytes.byteLength;
      result.loaded++;
      try {
        opts.seed?.(rel, bytes);
      } catch {
        /* seeding is best-effort */
      }
    }
  };
  await Promise.all(Array.from({ length: concurrency }, () => worker()));
  return result;
}
