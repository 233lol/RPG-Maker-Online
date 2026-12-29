// Game assets are versioned per game revision in their URLs, which lets the
// browser HTTP cache serve them for a long time without a service worker in the
// request hot path. This module only cleans up the legacy Cache Storage/service
// worker from older runtime versions and exposes the settings-panel clear hook.

export interface GameAssetCacheOptions {
  base?: string;
  runtimeVersion?: string;
  gameUpdatedAt?: number;
  navigatorObject?: any;
  locationObject?: any;
}

export interface AssetCacheRegistration {
  url: string;
  scope: string;
}

export interface GameAssetCacheHandle {
  supported: boolean;
  registrationPromise: Promise<any>;
  clear: () => Promise<boolean>;
}

const LEGACY_CACHE_PREFIX = "rmo-game-assets:";
const ASSET_CACHE_EPOCH_KEY = "__rmo_asset_cache_epoch__";
const ASSET_CACHE_CLEANUP_KEY = "__rmo_asset_cache_cleanup_v1__";

function readCleanupDone(): boolean {
  try {
    return typeof localStorage !== "undefined" && localStorage.getItem(ASSET_CACHE_CLEANUP_KEY) === "1";
  } catch {
    return false;
  }
}

function markCleanupDone(): void {
  try {
    if (typeof localStorage !== "undefined") localStorage.setItem(ASSET_CACHE_CLEANUP_KEY, "1");
  } catch {
    /* ignore */
  }
}

function readCacheEpoch(): number {
  try {
    const n = Number(localStorage.getItem(ASSET_CACHE_EPOCH_KEY) || 0);
    return Number.isFinite(n) && n > 0 ? Math.floor(n) : 0;
  } catch {
    return 0;
  }
}

// The game revision keeps versioned asset URLs stable across reloads. A local
// epoch appended after a manual cache clear changes every URL once so the
// browser fetches fresh bodies without waiting for a game update.
export function assetCacheVersion(gameUpdatedAt: number | string | undefined): string {
  const base = String(gameUpdatedAt || "");
  if (!base) return "";
  const epoch = readCacheEpoch();
  return epoch > 0 ? `${base}.${epoch}` : base;
}

export function buildAssetCacheRegistration(options: {
  base?: string;
  runtimeVersion?: string;
  gameUpdatedAt?: number;
  locationObject?: any;
}): AssetCacheRegistration {
  const loc = options.locationObject || (typeof location !== "undefined" ? location : null);
  const origin = loc && loc.origin && loc.origin !== "null" ? loc.origin : "";
  const base = (options.base || "").replace(/\/+$/, "");
  const params = new URLSearchParams();
  params.set("u", String(options.gameUpdatedAt || 0));
  params.set("v", String(options.runtimeVersion || ""));
  const qs = params.toString();
  return {
    url: `${origin}${base}/_rmo/sw.js?${qs}`,
    scope: `${origin}${base}/`,
  };
}

export function installGameAssetCache(options: GameAssetCacheOptions = {}): GameAssetCacheHandle {
  const nav = options.navigatorObject || (typeof navigator !== "undefined" ? navigator : null);
  const loc = options.locationObject || (typeof location !== "undefined" ? location : null);
  const origin = loc && loc.origin && loc.origin !== "null" ? loc.origin : "";
  const base = (options.base || "").replace(/\/+$/, "");
  const scope = `${origin}${base}/`;
  const container = nav && nav.serviceWorker ? nav.serviceWorker : null;
  const cacheStorage = (globalThis as any).caches || (nav && nav.caches) || null;

  const cleanup = async (): Promise<{ ok: boolean; acted: boolean }> => {
    let ok = true;
    let acted = false;
    if (container) {
      try {
        let regs: any[] = [];
        if (typeof container.getRegistrations === "function") {
          regs = (await container.getRegistrations()) || [];
        } else if (typeof container.getRegistration === "function") {
          const one = await container.getRegistration(scope);
          if (one) regs = [one];
        }
        for (const reg of regs) {
          if (!reg || typeof reg.unregister !== "function") continue;
          const script = String(
            (reg.active && reg.active.scriptURL) ||
              (reg.waiting && reg.waiting.scriptURL) ||
              (reg.installing && reg.installing.scriptURL) ||
              ""
          );
          // Only remove the game asset worker; the manager PWA worker uses
          // /sw.js and can legitimately share the origin in path mode.
          if (reg.scope === scope && script.includes("/_rmo/sw.js")) {
            await reg.unregister();
            acted = true;
          }
        }
      } catch {
        ok = false;
      }
    }
    if (cacheStorage && typeof cacheStorage.keys === "function") {
      try {
        const keys = await cacheStorage.keys();
        for (const key of keys) {
          if (typeof key === "string" && key.startsWith(LEGACY_CACHE_PREFIX)) {
            await cacheStorage.delete(key);
            acted = true;
          }
        }
      } catch {
        ok = false;
      }
    }
    return { ok, acted };
  };

  // Legacy service workers can remain active for the current document even
  // after unregister(); versioned asset URLs still avoid their old cache, and
  // the registration disappears on the next navigation.
  let startupCleanup: Promise<boolean> = Promise.resolve(false);
  if ((container || cacheStorage) && !readCleanupDone()) {
    startupCleanup = cleanup().then(
      (r) => {
        if (r.ok) markCleanupDone();
        return r.ok;
      },
      () => false
    );
  }

  const clear = async (): Promise<boolean> => {
    if (!container && !cacheStorage) return false;
    const r = await cleanup().catch(() => ({ ok: false, acted: false }));
    if (r.ok) markCleanupDone();
    try {
      if (r.ok) localStorage.setItem(ASSET_CACHE_EPOCH_KEY, String(readCacheEpoch() + 1));
    } catch {
      /* localStorage unavailable */
    }
    return r.ok;
  };

  return {
    supported: !!(container || cacheStorage),
    registrationPromise: startupCleanup.then(() => null),
    clear,
  };
}
