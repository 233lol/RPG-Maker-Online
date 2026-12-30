// RPG Maker MZ clears ImageManager's entire bitmap cache on every map transfer,
// so shared tilesets/characters are fetched, decrypted and decoded again even
// when the browser HTTP cache already has the bytes. Keep a bounded LRU of
// recent bitmaps across ImageManager.clear() calls instead, while still
// allowing prefetched map images to survive the transfer clear.

const DEFAULT_PIXEL_LIMIT = 16_000_000;
const DEFAULT_ENTRY_LIMIT = 384;
const PENDING_BITMAP_PIXELS = 512 * 512;

export interface ImageCacheLimits {
  maxPixels: number;
  maxEntries: number;
}

interface ImageCacheState {
  maxPixels: number;
  maxEntries: number;
  clock: number;
  lastUsed: WeakMap<object, number>;
  wanted: WeakSet<object>;
  originalLoad: (this: any, url: string) => any;
}

const states = new WeakMap<object, ImageCacheState>();

export function defaultImageCacheLimits(deviceMemory?: number, saveData?: boolean): ImageCacheLimits {
  const mem = Number(deviceMemory);
  let maxPixels = DEFAULT_PIXEL_LIMIT;
  let maxEntries = DEFAULT_ENTRY_LIMIT;
  if (Number.isFinite(mem) && mem > 0) {
    if (mem <= 2) {
      maxPixels = 5_000_000;
      maxEntries = 128;
    } else if (mem <= 4) {
      maxPixels = 10_000_000;
      maxEntries = 256;
    } else if (mem >= 8) {
      // Large MZ titles (1920x1080) reuse dozens of shared tilesets/characters
      // across transfer clears; keep more of them before evicting.
      maxPixels = 24_000_000;
      maxEntries = 512;
    }
  }
  if (saveData) {
    maxPixels = Math.max(2_000_000, Math.round(maxPixels / 2));
    maxEntries = Math.max(64, Math.round(maxEntries / 2));
  }
  return { maxPixels, maxEntries };
}

function bitmapPixels(bitmap: any): number {
  if (!bitmap) return 0;
  const w = Number(bitmap.width) || 0;
  const h = Number(bitmap.height) || 0;
  if (w > 0 && h > 0) return w * h;
  const img = bitmap._image;
  const nw = Number(img && img.naturalWidth) || 0;
  const nh = Number(img && img.naturalHeight) || 0;
  if (nw > 0 && nh > 0) return nw * nh;
  return PENDING_BITMAP_PIXELS;
}

function safeDestroy(bitmap: any): void {
  try {
    if (bitmap && typeof bitmap.destroy === "function") bitmap.destroy();
  } catch {
    /* ignore bitmap destroy errors */
  }
}

function touch(state: ImageCacheState, bitmap: any): void {
  if (!bitmap || (typeof bitmap !== "object" && typeof bitmap !== "function")) return;
  state.clock++;
  state.lastUsed.set(bitmap, state.clock);
}

function pruneCache(imageManager: any, state: ImageCacheState): void {
  const cache = imageManager && imageManager._cache;
  if (!cache || typeof cache !== "object") return;
  const keys = Object.keys(cache);
  if (!keys.length) return;
  const entries = keys.map((key, index) => {
    const bitmap = cache[key];
    const used = bitmap && state.lastUsed.get(bitmap);
    return { key, bitmap, used: used !== undefined ? used : -index };
  });
  entries.sort((a, b) => b.used - a.used);
  const kept: Record<string, any> = {};
  let pixels = 0;
  let count = 0;
  for (const entry of entries) {
    const bitmap = entry.bitmap;
    let errored: boolean;
    try {
      errored = !!(bitmap && typeof bitmap.isError === "function" && bitmap.isError());
    } catch {
      errored = true;
    }
    if (!bitmap || errored) {
      safeDestroy(bitmap);
      continue;
    }
    const cost = bitmapPixels(bitmap);
    if (count >= state.maxEntries || (pixels + cost > state.maxPixels && count > 0)) {
      safeDestroy(bitmap);
      continue;
    }
    kept[entry.key] = bitmap;
    pixels += cost;
    count++;
  }
  imageManager._cache = kept;
}

function dropUnusedErrorPrefetch(imageManager: any, state: ImageCacheState): void {
  const cache = imageManager && imageManager._cache;
  if (!cache || typeof cache !== "object") return;
  for (const key of Object.keys(cache)) {
    const bitmap = cache[key];
    if (!bitmap || state.wanted.has(bitmap)) continue;
    try {
      if (typeof bitmap.isError === "function" && bitmap.isError()) {
        delete cache[key];
        safeDestroy(bitmap);
      }
    } catch {
      /* ignore */
    }
  }
}

export function hasManagedImageCache(win: any): boolean {
  return !!(win && states.has(win) && win.ImageManager && typeof win.ImageManager.loadBitmapFromUrl === "function");
}

export function isManagedImageCached(win: any, url: string): boolean {
  if (!hasManagedImageCache(win)) return false;
  const state = states.get(win);
  const im = win.ImageManager;
  if (!state || !im || typeof url !== "string" || !url) return false;
  try {
    const cache = url.includes("/system/") ? im._system : im._cache;
    return !!(cache && typeof cache === "object" && cache[url]);
  } catch {
    return false;
  }
}

// Starts loading an image through the patched cache without marking it as
// requested by the game. Failed prefetches are discarded instead of poisoning
// ImageManager.isReady() for maps that never actually use those images.
export function prefetchManagedImage(win: any, url: string): boolean {
  if (!win || typeof url !== "string" || !url) return false;
  const state = states.get(win);
  const im = win.ImageManager;
  if (!state || !im || typeof state.originalLoad !== "function") return false;
  try {
    const isSystem = url.includes("/system/");
    const cache = isSystem ? im._system : im._cache;
    if (!cache || typeof cache !== "object") return false;
    let bitmap = cache[url];
    if (!bitmap) {
      bitmap = state.originalLoad.call(im, url);
      if (!bitmap) return false;
    }
    touch(state, bitmap);
    return true;
  } catch {
    return false;
  }
}

export function installImageCache(win: any = typeof window !== "undefined" ? window : null, limits?: Partial<ImageCacheLimits>): boolean {
  if (!win || win.__rmoImageCacheHooked) return false;
  win.__rmoImageCacheHooked = true;

  const patch = (): boolean => {
    try {
      const im = win.ImageManager;
      if (!im || typeof im.clear !== "function" || typeof im.loadBitmapFromUrl !== "function") return false;
      if (im.__rmoImageCachePatched) return true;
      let resolved: ImageCacheLimits;
      if (limits) {
        const fallback = defaultImageCacheLimits();
        resolved = {
          maxPixels: Math.max(1, Math.floor(Number(limits.maxPixels) || fallback.maxPixels)),
          maxEntries: Math.max(1, Math.floor(Number(limits.maxEntries) || fallback.maxEntries)),
        };
      } else {
        let deviceMemory: any;
        let saveData = false;
        try {
          const nav: any = win.navigator || (typeof navigator !== "undefined" ? navigator : null);
          deviceMemory = nav && nav.deviceMemory;
          saveData = !!(nav && nav.connection && nav.connection.saveData);
        } catch {
          /* use defaults */
        }
        resolved = defaultImageCacheLimits(deviceMemory, saveData);
      }
      const state: ImageCacheState = {
        maxPixels: resolved.maxPixels,
        maxEntries: resolved.maxEntries,
        clock: 0,
        lastUsed: new WeakMap(),
        wanted: new WeakSet(),
        originalLoad: im.loadBitmapFromUrl,
      };
      states.set(win, state);

      const originalLoad = im.loadBitmapFromUrl;
      im.loadBitmapFromUrl = function (this: any, url: string) {
        let cache: any = null;
        try {
          cache = typeof url === "string" && url.includes("/system/") ? this._system : this._cache;
        } catch {
          /* fall through to original */
        }
        const existing = cache && typeof cache === "object" ? cache[url] : undefined;
        const bitmap = existing || originalLoad.call(this, url);
        if (bitmap && (typeof bitmap === "object" || typeof bitmap === "function")) {
          state.wanted.add(bitmap);
          touch(state, bitmap);
        }
        return bitmap;
      };
      (im.loadBitmapFromUrl as any).__rmoImageCacheWrapped = true;

      const originalClear = im.clear;
      im.clear = function (this: any) {
        try {
          if (this && this._cache && typeof this._cache === "object") {
            pruneCache(this, state);
            return;
          }
        } catch {
          /* fall back to the engine clear */
        }
        return originalClear.call(this);
      };
      (im.clear as any).__rmoImageCacheWrapped = true;

      const originalIsReady = im.isReady;
      if (typeof originalIsReady === "function") {
        im.isReady = function (this: any) {
          try {
            dropUnusedErrorPrefetch(this, state);
          } catch {
            /* ignore prefetch cleanup errors */
          }
          return originalIsReady.call(this);
        };
        (im.isReady as any).__rmoImageCacheWrapped = true;
      }
      im.__rmoImageCachePatched = true;
      return true;
    } catch {
      return false;
    }
  };

  if (patch()) return true;
  let retries = 0;
  const retry = () => {
    if (patch()) return;
    if (retries++ >= 20) return;
    try {
      (win.setTimeout ? win.setTimeout.bind(win) : setTimeout)(retry, 250);
    } catch {
      /* ignore */
    }
  };
  try {
    if (win.document && win.document.readyState === "complete") retry();
    else if (typeof win.addEventListener === "function") {
      win.addEventListener("load", retry, { once: true });
      (win.setTimeout ? win.setTimeout.bind(win) : setTimeout)(retry, 1500);
    } else retry();
  } catch {
    /* ignore */
  }
  return false;
}
