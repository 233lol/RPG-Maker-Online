// Warms the next map's data, tileset/parallax/character images and BGM while
// the transfer fade is still playing. Everything here is best-effort: it never
// mutates game state and all errors are swallowed so a failed prefetch cannot
// break map transitions.

import { hasManagedImageCache, isManagedImageCached, prefetchManagedImage } from "./image_cache";

const RECENT_PREFETCH_MS = 30_000;
const MAX_RECENT = 16;
const MAX_PREFETCH_IMAGES = 72;
const MAX_KEPT_IMAGES = 18;
const MAX_KEPT_AUDIO = 4;

export interface MapDependencyPaths {
  images: string[];
  audio: string[];
}

export function mapDataPath(mapId: number): string | null {
  const id = Math.floor(Number(mapId));
  if (!Number.isFinite(id) || id <= 0) return null;
  return "data/Map" + String(id).padStart(3, "0") + ".json";
}

export function mapDependencyPaths(mapData: any, tilesets: any, audioExt: string): MapDependencyPaths {
  const images = new Set<string>();
  const audio = new Set<string>();
  if (!mapData || typeof mapData !== "object") return { images: [], audio: [] };

  const tilesetId = Number(mapData.tilesetId);
  if (tilesetId > 0 && tilesets && typeof tilesets === "object") {
    const tileset = tilesets[tilesetId];
    const names = tileset && Array.isArray(tileset.tilesetNames) ? tileset.tilesetNames : [];
    for (const name of names) {
      if (typeof name === "string" && name) images.add("img/tilesets/" + name + ".png");
    }
  }

  if (typeof mapData.parallaxName === "string" && mapData.parallaxName) {
    images.add("img/parallaxes/" + mapData.parallaxName + ".png");
  }

  // Event character sheets are loaded synchronously with the new map. Map
  // pages may reference unused/missing files, so managed prefetches discard
  // failed images unless the game actually requests them.
  if (Array.isArray(mapData.events)) {
    for (const event of mapData.events) {
      if (!event || !Array.isArray(event.pages)) continue;
      for (const page of event.pages) {
        const name = page && page.image && page.image.characterName;
        if (typeof name === "string" && name) images.add("img/characters/" + name + ".png");
      }
    }
  }

  const bgmName = mapData.bgm && typeof mapData.bgm === "object" ? mapData.bgm.name : "";
  if (typeof bgmName === "string" && bgmName && audioExt && mapData.autoplayBgm !== false) {
    const ext = audioExt.startsWith(".") ? audioExt : "." + audioExt;
    audio.add("audio/bgm/" + bgmName + ext);
  }
  const bgsName = mapData.bgs && typeof mapData.bgs === "object" ? mapData.bgs.name : "";
  if (typeof bgsName === "string" && bgsName && audioExt && mapData.autoplayBgs !== false) {
    const ext = audioExt.startsWith(".") ? audioExt : "." + audioExt;
    audio.add("audio/bgs/" + bgsName + ext);
  }

  return { images: [...images], audio: [...audio] };
}

function resolveAudioExt(win: any): string {
  try {
    const am = win && win.AudioManager;
    if (am && typeof am.audioFileExt === "function") {
      const ext = am.audioFileExt();
      if (typeof ext === "string" && ext) return ext.startsWith(".") ? ext : "." + ext;
    }
  } catch {
    /* ignore */
  }
  return "";
}

export class MapPrefetcher {
  private readonly win: any;
  private recent = new Map<number, number>();
  private recentImages = new Map<number, string[]>();
  private inFlight = new Set<number>();
  private generation = 0;
  private keepImages: any[] = [];
  private keepAudio: any[] = [];

  constructor(win: any) {
    this.win = win;
  }

  reserve(rawMapId: number): void {
    const mapId = Math.floor(Number(rawMapId));
    const path = mapDataPath(mapId);
    if (!path) return;
    const now = Date.now();
    const seen = this.recent.get(mapId);
    if (seen !== undefined && now - seen < RECENT_PREFETCH_MS) {
      const cachedImages = this.recentImages.get(mapId) || [];
      const stale =
        cachedImages.length > 0 && hasManagedImageCache(this.win) && cachedImages.some((url) => !isManagedImageCached(this.win, url));
      if (!stale) return;
    }
    if (this.inFlight.has(mapId)) return;
    const fetchFn = this.win && this.win.fetch;
    if (typeof fetchFn !== "function") return;

    this.inFlight.add(mapId);
    const generation = ++this.generation;
    let pending: any;
    try {
      pending = fetchFn.call(this.win, path, { credentials: "same-origin" });
    } catch {
      this.inFlight.delete(mapId);
      return;
    }
    Promise.resolve(pending)
      .then((res: any) => {
        if (!res || !res.ok) throw new Error("map prefetch failed");
        return res.json();
      })
      .then((data: any) => {
        this.inFlight.delete(mapId);
        if (generation !== this.generation) return;
        const plan = mapDependencyPaths(data, this.win && this.win.$dataTilesets, resolveAudioExt(this.win));
        const images = plan.images.slice(0, MAX_PREFETCH_IMAGES);
        this.remember(mapId, Date.now(), images);
        const encryptedImages = this.assetsEncrypted("images");
        for (const url of images) {
          // Prefer the engine's ImageManager so encrypted MZ images go through
          // the real decryptor and decoded bitmaps can be reused after the
          // transfer clear. Plain HTMLImageElement prefetch is only a fallback
          // for unencrypted games (it would 404 on MV/MZ encrypted files).
          if (prefetchManagedImage(this.win, url)) continue;
          if (!encryptedImages) this.preloadImage(url);
        }
        // Encrypted audio is fetched through the engine's decrypter (an XHR
        // to "<name>_" or ".rpgmvo"); plain HTMLAudioElement prefetch URLs
        // would miss the encrypted file name and produce noisy 404s.
        if (!this.assetsEncrypted("audio")) {
          for (const url of plan.audio) this.preloadAudio(url);
        }
      })
      .catch(() => {
        this.inFlight.delete(mapId);
      });
  }

  private assetsEncrypted(kind: "images" | "audio"): boolean {
    try {
      const utils = this.win && this.win.Utils;
      if (utils) {
        if (kind === "images" && typeof utils.hasEncryptedImages === "function" && utils.hasEncryptedImages()) return true;
        if (kind === "audio" && typeof utils.hasEncryptedAudio === "function" && utils.hasEncryptedAudio()) return true;
      }
      const sys = this.win && this.win.$dataSystem;
      if (kind === "images" && sys && sys.hasEncryptedImages) return true;
      if (kind === "audio" && sys && sys.hasEncryptedAudio) return true;
    } catch {
      /* ignore */
    }
    return false;
  }

  private remember(mapId: number, now: number, images: string[]): void {
    this.recent.delete(mapId);
    this.recent.set(mapId, now);
    this.recentImages.delete(mapId);
    this.recentImages.set(mapId, images);
    while (this.recent.size > MAX_RECENT) {
      const oldest = this.recent.keys().next().value as number | undefined;
      if (oldest === undefined) break;
      this.recent.delete(oldest);
      this.recentImages.delete(oldest);
    }
  }

  private preloadImage(url: string): void {
    try {
      const Ctor = this.win && this.win.Image;
      if (typeof Ctor !== "function") return;
      const img = new Ctor();
      try {
        img.decoding = "async";
      } catch {
        /* ignore */
      }
      img.src = url;
      this.keepImages.push(img);
      if (this.keepImages.length > MAX_KEPT_IMAGES) {
        const old: any = this.keepImages.shift();
        try {
          old.src = "";
        } catch {
          /* ignore */
        }
      }
    } catch {
      /* ignore */
    }
  }

  private preloadAudio(url: string): void {
    try {
      const Ctor = this.win && this.win.Audio;
      if (typeof Ctor !== "function") return;
      const audio = new Ctor();
      audio.preload = "auto";
      audio.src = url;
      if (typeof audio.load === "function") audio.load();
      this.keepAudio.push(audio);
      if (this.keepAudio.length > MAX_KEPT_AUDIO) {
        const old: any = this.keepAudio.shift();
        try {
          old.pause?.();
          old.removeAttribute?.("src");
          old.src = "";
          old.load?.();
        } catch {
          /* ignore */
        }
      }
    } catch {
      /* ignore */
    }
  }
}

export function installMapPrefetch(win: any = typeof window !== "undefined" ? window : null): boolean {
  if (!win || win.__rmoMapPrefetchHooked) return false;
  win.__rmoMapPrefetchHooked = true;
  let prefetcher: MapPrefetcher | null = null;

  const scheduleStartMapPrefetch = (active: MapPrefetcher | null) => {
    if (!active || !win.document || typeof win.setTimeout !== "function") return;
    let attempts = 0;
    const tryPrefetch = (): boolean => {
      try {
        const sm = win.SceneManager;
        const scene = sm && sm._scene;
        if (!scene || scene.constructor?.name !== "Scene_Title") return false;
        const started =
          typeof scene.isStarted === "function" ? scene.isStarted() : !!(sm.isCurrentSceneStarted && sm.isCurrentSceneStarted());
        if (!started) return false;
        const startMapId = Number(win.$dataSystem && win.$dataSystem.startMapId);
        if (Number.isFinite(startMapId) && startMapId > 0) {
          const run = () => {
            try {
              const current = sm && sm._scene;
              if (!current || current.constructor?.name !== "Scene_Title") return;
              active.reserve(startMapId);
            } catch {
              /* ignore */
            }
          };
          if (typeof win.requestIdleCallback === "function") {
            win.requestIdleCallback(run, { timeout: 2500 });
          } else {
            win.setTimeout(run, 1500);
          }
        }
        return true;
      } catch {
        return false;
      }
    };
    const tick = () => {
      if (tryPrefetch()) return;
      if (attempts++ >= 60) return;
      try {
        win.setTimeout(tick, 500);
      } catch {
        /* ignore */
      }
    };
    try {
      win.setTimeout(tick, 150);
    } catch {
      /* ignore */
    }
  };

  const patch = (): boolean => {
    try {
      const GamePlayer = win.Game_Player;
      const proto = GamePlayer && GamePlayer.prototype;
      if (!proto || typeof proto.reserveTransfer !== "function") return false;
      if (proto.reserveTransfer.__rmoMapPrefetchWrapped) return true;
      prefetcher = new MapPrefetcher(win);
      const original = proto.reserveTransfer;
      const wrapped = function (this: any, mapId: any, ...rest: any[]) {
        try {
          prefetcher?.reserve(mapId);
        } catch {
          /* prefetch must never affect the game */
        }
        return original.call(this, mapId, ...rest);
      };
      wrapped.__rmoMapPrefetchWrapped = true;
      proto.reserveTransfer = wrapped;
      return true;
    } catch {
      return false;
    }
  };

  if (patch()) {
    scheduleStartMapPrefetch(prefetcher);
    return true;
  }
  let retries = 0;
  const retry = () => {
    if (patch()) {
      scheduleStartMapPrefetch(prefetcher);
      return;
    }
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
      // Game scripts are normally ready before load; this also covers pages
      // loaded from the back/forward cache or dynamically injected scripts.
      (win.setTimeout ? win.setTimeout.bind(win) : setTimeout)(retry, 1500);
    } else retry();
  } catch {
    /* ignore */
  }
  return false;
}
