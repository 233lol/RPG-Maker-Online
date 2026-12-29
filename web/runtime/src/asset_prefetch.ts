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

export async function prefetchAssetCache(opts: AssetPrefetchOptions): Promise<AssetPrefetchResult> {
  const result: AssetPrefetchResult = { loaded: 0, failed: 0, skipped: 0, bytes: 0 };
  const paths = opts.paths.filter((p) => typeof p === "string" && p.length > 0);
  if (!paths.length || typeof opts.fetchFn !== "function") return result;
  const maxTotal = opts.maxTotalBytes && opts.maxTotalBytes > 0 ? opts.maxTotalBytes : 12 * 1024 * 1024;
  const maxFile = opts.maxFileBytes && opts.maxFileBytes > 0 ? opts.maxFileBytes : 4 * 1024 * 1024;
  const concurrency = Math.max(1, Math.min(6, Math.floor(opts.concurrency || 4)));
  let next = 0;
  let reserved = 0;

  const worker = async () => {
    for (;;) {
      const rel = paths[next++];
      if (!rel) return;
      if (reserved >= maxTotal) {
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
      if (declared > maxFile || reserved + declared > maxTotal) {
        result.skipped++;
        // Cancel unread bodies so large skipped files do not keep downloading.
        try {
          await res.body?.cancel?.();
        } catch {
          /* ignore */
        }
        continue;
      }
      let bytes: Uint8Array;
      try {
        bytes = new Uint8Array(await res.arrayBuffer());
      } catch {
        result.failed++;
        continue;
      }
      if (bytes.byteLength > maxFile || reserved + bytes.byteLength > maxTotal) {
        result.skipped++;
        continue;
      }
      reserved += bytes.byteLength;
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
