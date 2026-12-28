package app

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
)

// gameServiceWorkerJS is the per-game service worker served at /_rmo/sw.js.
// It caches static game assets in Cache Storage with stale-while-revalidate
// semantics while leaving runtime APIs, saves, HTML navigation and ranged
// requests untouched. The cache name is scoped by origin + game base path +
// game update timestamp so content updates invalidate old caches.
const gameServiceWorkerJS = `/* RMO game asset cache service worker */
const LOC = new URL(self.location.href);
const BASE_PATH = LOC.pathname.replace(/\/_rmo\/sw\.js$/, "");
const VERSION = LOC.searchParams.get("u") || "0";
const RUNTIME = LOC.searchParams.get("v") || "";
const CACHE_NAME = "rmo-game-assets:" + BASE_PATH + ":" + VERSION + ":" + RUNTIME;
const CACHE_PREFIX = "rmo-game-assets:";
const MAX_CACHE_ENTRIES = 400;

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
  return true;
}

async function trimCache(cache) {
  const keys = await cache.keys();
  const excess = keys.length - MAX_CACHE_ENTRIES;
  for (let i = 0; i < excess; i++) {
    await cache.delete(keys[i]);
  }
}

async function putIfUseful(cache, request, response) {
  if (!response || !response.ok || response.type !== "basic" || response.status !== 200) return;
  const ct = (response.headers.get("Content-Type") || "").toLowerCase();
  if (ct.includes("text/html") || ct.includes("application/json")) return;
  try {
    await cache.put(request, response.clone());
    await trimCache(cache);
  } catch (e) {
    /* quota exceeded or uncacheable response */
  }
}

self.addEventListener("install", () => {
  self.skipWaiting();
});

self.addEventListener("activate", (event) => {
  event.waitUntil((async () => {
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
    let cache;
    try {
      cache = await caches.open(CACHE_NAME);
    } catch (e) {
      return fetch(request);
    }
    const cached = await cache.match(request);
    if (cached) {
      event.waitUntil(
        fetch(request)
          .then(async (fresh) => {
            await putIfUseful(cache, request, fresh);
          })
          .catch(() => {})
      );
      return cached;
    }
    const response = await fetch(request);
    event.waitUntil(putIfUseful(cache, request, response));
    return response;
  })());
});
`

var swAssetOnce sync.Once
var swAssetBytes []byte
var swAssetHash string

func gameServiceWorkerAsset() ([]byte, string) {
	swAssetOnce.Do(func() {
		swAssetBytes = []byte(gameServiceWorkerJS)
		sum := sha256.Sum256(swAssetBytes)
		swAssetHash = hex.EncodeToString(sum[:8])
	})
	return swAssetBytes, swAssetHash
}
