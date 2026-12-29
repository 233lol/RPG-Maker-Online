package webassets

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
)

// gameServiceWorkerJS is the per-game service worker served at /_rmo/sw.js.
// It caches static game assets in Cache Storage with cache-first semantics
// while leaving runtime APIs, saves, JSON/map data, HTML navigation and ranged
// requests untouched. The cache name is scoped by origin + game base path +
// game update timestamp so content updates invalidate old caches instead of
// revalidating every asset on each request.
const gameServiceWorkerJS = `/* RMO game asset cache service worker */
const LOC = new URL(self.location.href);
const BASE_PATH = LOC.pathname.replace(/\/_rmo\/sw\.js$/, "");
const VERSION = LOC.searchParams.get("u") || "0";
const RUNTIME = LOC.searchParams.get("v") || "";
const CACHE_NAME = "rmo-game-assets:" + BASE_PATH + ":" + VERSION + ":" + RUNTIME;
const CACHE_PREFIX = "rmo-game-assets:";
const MAX_CACHE_ENTRIES = 400;
const MAX_CACHE_ENTRY_BYTES = 8 * 1024 * 1024;
const TRIM_EVERY_PUTS = 8;

let cachePromise = null;
let putsSinceTrim = 0;

function openAssetCache() {
  if (!cachePromise) {
    cachePromise = caches.open(CACHE_NAME).catch((e) => {
      cachePromise = null;
      throw e;
    });
  }
  return cachePromise;
}

function inScope(url) {
  if (url.origin !== LOC.origin) return false;
  if (BASE_PATH === "") return url.pathname.startsWith("/");
  return url.pathname === BASE_PATH || url.pathname.startsWith(BASE_PATH + "/");
}

function isCacheable(request) {
  if (request.method !== "GET") return false;
  if (request.headers.has("range")) return false;
  if (request.mode === "navigate" || request.destination === "document") return false;
  let url;
  try {
    url = new URL(request.url);
  } catch (e) {
    return false;
  }
  if (!inScope(url)) return false;
  const rel = url.pathname.slice(BASE_PATH.length);
  if (rel === "/" || rel === "/index.html") return false;
  if (rel === "/_rmo" || rel.startsWith("/_rmo/")) return false;
  if (rel === "/save" || rel.startsWith("/save/")) return false;
  if (rel.startsWith("/api/") || rel === "/launch" || rel.startsWith("/launch/")) return false;
  if (/(^|\/)\./.test(rel)) return false;
  const lower = rel.toLowerCase();
  // JSON/map data and HTML are left to the browser HTTP cache; intercepting
  // them adds per-request Cache Storage overhead without caching the body.
  if (lower.endsWith(".json") || lower.endsWith(".html") || lower.endsWith(".htm")) return false;
  return true;
}

function isStorableResponse(response) {
  if (!response || !response.ok || response.type !== "basic" || response.status !== 200) return false;
  const cc = (response.headers.get("Cache-Control") || "").toLowerCase();
  if (cc.includes("no-store")) return false;
  const ct = (response.headers.get("Content-Type") || "").toLowerCase();
  if (ct.includes("text/html") || ct.includes("application/json")) return false;
  const len = Number(response.headers.get("Content-Length") || 0);
  if (len > MAX_CACHE_ENTRY_BYTES) return false;
  return true;
}

async function trimCache(cache) {
  try {
    const keys = await cache.keys();
    const excess = keys.length - MAX_CACHE_ENTRIES;
    for (let i = 0; i < excess; i++) {
      await cache.delete(keys[i]);
    }
  } catch (e) {
    /* ignore */
  }
}

async function cacheResponse(cache, request, response) {
  try {
    await cache.put(request, response);
  } catch (e) {
    /* quota exceeded or uncacheable response */
    return;
  }
  putsSinceTrim++;
  if (putsSinceTrim >= TRIM_EVERY_PUTS) {
    putsSinceTrim = 0;
    await trimCache(cache);
  }
}

self.addEventListener("install", () => {
  self.skipWaiting();
});

self.addEventListener("activate", (event) => {
  event.waitUntil((async () => {
    cachePromise = null;
    putsSinceTrim = 0;
    try {
      const keys = await caches.keys();
      await Promise.all(
        keys.filter((k) => k.startsWith(CACHE_PREFIX) && k !== CACHE_NAME).map((k) => caches.delete(k))
      );
    } catch (e) {
      /* ignore */
    }
    try {
      await self.clients.claim();
    } catch (e) {
      /* ignore */
    }
  })());
});

self.addEventListener("message", (event) => {
  const data = event.data || {};
  if (data.type !== "rmo-clear-assets") return;
  event.waitUntil((async () => {
    let ok = true;
    cachePromise = null;
    putsSinceTrim = 0;
    try {
      const keys = await caches.keys();
      await Promise.all(keys.filter((k) => k.startsWith(CACHE_PREFIX)).map((k) => caches.delete(k)));
    } catch (e) {
      ok = false;
    }
    const port = event.ports && event.ports[0];
    if (port) port.postMessage({ ok });
  })());
});

self.addEventListener("fetch", (event) => {
  const request = event.request;
  if (!isCacheable(request)) return;
  event.respondWith((async () => {
    let cache = null;
    try {
      cache = await openAssetCache();
    } catch (e) {
      cache = null;
    }
    if (cache) {
      try {
        const cached = await cache.match(request);
        if (cached) return cached;
      } catch (e) {
        /* cache lookup failed; fall back to the network */
      }
    }
    const response = await fetch(request);
    if (cache && isStorableResponse(response)) {
      event.waitUntil(cacheResponse(cache, request, response.clone()));
    }
    return response;
  })());
});
`

var swAssetOnce sync.Once
var swAssetBytes []byte
var swAssetHash string

func ServiceWorkerAsset() ([]byte, string) {
	swAssetOnce.Do(func() {
		swAssetBytes = []byte(gameServiceWorkerJS)
		sum := sha256.Sum256(swAssetBytes)
		swAssetHash = hex.EncodeToString(sum[:8])
	})
	return swAssetBytes, swAssetHash
}
