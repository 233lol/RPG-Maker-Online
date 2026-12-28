// Registers a per-game service worker that caches static game assets in the
// browser's Cache Storage. Requests for runtime APIs, saves, HTML navigation,
// range requests and cross-origin URLs bypass the cache and hit the network.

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

export function installGameAssetCache(options: GameAssetCacheOptions = {}) {
  const nav = options.navigatorObject || (typeof navigator !== "undefined" ? navigator : null);
  const supported = !!(nav && nav.serviceWorker && typeof nav.serviceWorker.register === "function");
  let registrationPromise: Promise<any> | null = null;
  if (supported) {
    try {
      const reg = buildAssetCacheRegistration(options);
      registrationPromise = Promise.resolve(nav.serviceWorker.register(reg.url, { scope: reg.scope })).catch(() => null);
    } catch {
      registrationPromise = Promise.resolve(null);
    }
  }
  const clear = async (): Promise<boolean> => {
    if (!supported) return false;
    try {
      const container = nav.serviceWorker;
      let target: any = null;
      if (typeof container.getRegistration === "function") {
        target = await container.getRegistration();
      }
      if (!target && registrationPromise) target = await registrationPromise;
      if (!target) {
        if (typeof container.getRegistrations === "function") {
          const regs = await container.getRegistrations();
          target = regs && regs.length ? regs[0] : null;
        }
      }
      const worker = target && (target.active || target.waiting || target.installing);
      if (!worker || typeof worker.postMessage !== "function") return false;
      worker.postMessage({ type: "rmo-clear-assets" });
      return true;
    } catch {
      return false;
    }
  };
  return { supported, registrationPromise, clear };
}
