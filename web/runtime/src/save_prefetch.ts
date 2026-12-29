// Background prefetch of lazy-loaded cloud saves. When the boot snapshot omits
// large save payloads, the engine's first read would otherwise perform a
// blocking synchronous XHR. Fetching the newest few saves asynchronously while
// the player is on the title screen keeps the load menu responsive.

export interface SavePrefetchOptions {
  apiBase: string;
  names: string[];
  fetchFn: typeof fetch;
  language?: string;
  /** Returns true while the save is still a lazy placeholder (not modified locally). */
  isPending: (name: string) => boolean;
  /** Stores the fetched bytes; returns true when they were accepted. */
  store: (name: string, bytes: Uint8Array, version: number | null) => boolean;
  concurrency?: number;
  maxFiles?: number;
  maxTotalBytes?: number;
  onAuthExpired?: () => void;
}

export interface SavePrefetchResult {
  loaded: number;
  skipped: number;
  failed: number;
  bytes: number;
}

export async function prefetchLazySaves(opts: SavePrefetchOptions): Promise<SavePrefetchResult> {
  const result: SavePrefetchResult = { loaded: 0, skipped: 0, failed: 0, bytes: 0 };
  const names = opts.names.filter((n) => typeof n === "string" && n.length > 0);
  if (!names.length || typeof opts.fetchFn !== "function") return result;
  const maxFiles = opts.maxFiles && opts.maxFiles > 0 ? opts.maxFiles : 20;
  const maxTotalBytes = opts.maxTotalBytes && opts.maxTotalBytes > 0 ? opts.maxTotalBytes : 16 * 1024 * 1024;
  const concurrency = Math.max(1, Math.min(4, Math.floor(opts.concurrency || 2)));
  let next = 0;
  let started = 0;
  let stopped = false;
  let committedBytes = 0;
  let reservedBytes = 0;

  const worker = async () => {
    for (;;) {
      if (stopped) return;
      const name = names[next++];
      if (!name) return;
      if (started >= maxFiles) {
        result.skipped++;
        continue;
      }
      if (!opts.isPending(name)) {
        result.skipped++;
        continue;
      }
      if (stopped) return;
      started++;
      let res: Response;
      const controller = typeof AbortController !== "undefined" ? new AbortController() : null;
      const timeout =
        controller && typeof setTimeout === "function"
          ? setTimeout(() => {
              try {
                controller.abort();
              } catch {
                /* ignore */
              }
            }, 30000)
          : null;
      try {
        const headers: Record<string, string> = {};
        if (opts.language) headers["Accept-Language"] = opts.language;
        res = await opts.fetchFn(`${opts.apiBase}/files/${encodeURIComponent(name)}`, {
          credentials: "same-origin",
          headers,
          signal: controller?.signal,
        });
      } catch {
        result.failed++;
        continue;
      } finally {
        if (timeout !== null) clearTimeout(timeout);
      }
      if (res.status === 401) {
        stopped = true;
        opts.onAuthExpired?.();
        return;
      }
      if (!res.ok) {
        result.failed++;
        continue;
      }
      const declared = Number(res.headers?.get?.("Content-Length") || 0);
      if (declared > maxTotalBytes || declared > 0 && committedBytes + reservedBytes + declared > maxTotalBytes) {
        result.skipped++;
        try {
          await res.body?.cancel?.();
        } catch {
          /* ignore */
        }
        continue;
      }
      if (declared > 0) reservedBytes += declared;
      const body: any = (res as any).body;
      let bytes: Uint8Array;
      let tooLarge = false;
      try {
        if (body && typeof body.getReader === "function") {
          const reader = body.getReader();
          const chunks: Uint8Array[] = [];
          let total = 0;
          try {
            for (;;) {
              const { done, value } = await reader.read();
              if (done) break;
              if (!value) continue;
              const chunk = value instanceof Uint8Array ? value : new Uint8Array(value);
              total += chunk.byteLength;
              const extra = Math.max(0, total - Math.max(declared, 0));
              if (
                total > maxTotalBytes ||
                committedBytes + reservedBytes + extra > maxTotalBytes
              ) {
                tooLarge = true;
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
          if (tooLarge) {
            bytes = new Uint8Array(0);
          } else if (chunks.length === 1) {
            bytes = chunks[0];
          } else {
            const out = new Uint8Array(total);
            let off = 0;
            for (const chunk of chunks) {
              out.set(chunk, off);
              off += chunk.byteLength;
            }
            bytes = out;
          }
        } else {
          bytes = new Uint8Array(await res.arrayBuffer());
        }
      } catch {
        if (declared > 0) reservedBytes = Math.max(0, reservedBytes - declared);
        result.failed++;
        continue;
      }
      if (declared > 0) reservedBytes = Math.max(0, reservedBytes - declared);
      if (
        tooLarge ||
        bytes.byteLength === 0 ||
        committedBytes + reservedBytes + bytes.byteLength > maxTotalBytes
      ) {
        result.skipped++;
        continue;
      }
      if (stopped || !opts.isPending(name)) {
        result.skipped++;
        continue;
      }
      const rawVersion = Number(res.headers?.get?.("X-RMO-Version") || 0);
      const version = Number.isFinite(rawVersion) && rawVersion > 0 ? rawVersion : null;
      reservedBytes += bytes.byteLength;
      try {
        if (opts.store(name, bytes, version)) {
          result.loaded++;
          result.bytes += bytes.byteLength;
          committedBytes += bytes.byteLength;
        } else {
          result.skipped++;
        }
      } catch {
        result.failed++;
      } finally {
        reservedBytes = Math.max(0, reservedBytes - bytes.byteLength);
      }
    }
  };

  await Promise.all(Array.from({ length: concurrency }, () => worker()));
  return result;
}
