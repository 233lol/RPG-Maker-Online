// Path-mode games live under a base like "/play/<key>/". Relative URLs resolve
// correctly, but plugins that hardcode root-absolute asset paths ("/img/...",
// "/audio/...", "/data/...") would otherwise hit the manager origin root.
// These helpers rewrite such paths into the game's base while leaving manager
// APIs, runtime endpoints and already-prefixed URLs untouched.

const RESERVED_PREFIXES = ["/api/", "/launch/", "/_rmo/", "/play/", "/cheat/", "/assets/"];

function isReservedPath(path: string): boolean {
  for (const prefix of RESERVED_PREFIXES) {
    if (path === prefix.slice(0, -1) || path.startsWith(prefix)) return true;
  }
  return false;
}

export function rewritePathModeAssetUrl(raw: string, base: string): string {
  const root = String(base || "").replace(/\/+$/, "");
  if (!root || typeof raw !== "string" || !raw) return raw;
  let url = raw;
  let originPrefix = "";
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(url) || url.startsWith("//")) {
    try {
      const hereHref = typeof location !== "undefined" && location && location.href ? location.href : "";
      if (!hereHref) return raw;
      const here = new URL(hereHref);
      const u = new URL(url, here.href);
      if (u.origin !== here.origin) return raw;
      originPrefix = u.origin;
      url = u.pathname + u.search + u.hash;
    } catch {
      return raw;
    }
  }
  if (!url.startsWith("/") || url.startsWith("//")) return raw;
  const cut = url.search(/[?#]/);
  const path = cut >= 0 ? url.slice(0, cut) : url;
  const suffix = cut >= 0 ? url.slice(cut) : "";
  if (path === root || path.startsWith(root + "/")) return raw;
  if (isReservedPath(path)) return raw;
  return originPrefix + root + path + suffix;
}

export function rewritePathModeRequestUrl(raw: string, base: string): string {
  return rewritePathModeAssetUrl(raw, base);
}

// Installs runtime-side URL rewriting for path mode. Covers XMLHttpRequest
// (used by RPG Maker's ResourceHandler and most plugins), fetch, and DOM
// src properties. CSS url(/...) references are not intercepted.
export function installPathModeAssetRewrite(base: string): void {
  const root = String(base || "").replace(/\/+$/, "");
  if (!root || typeof window === "undefined") return;
  try {
    const proto: any = typeof XMLHttpRequest !== "undefined" ? XMLHttpRequest.prototype : null;
    if (proto && typeof proto.open === "function" && !proto.__rmoPathBaseWrapped) {
      const origOpen = proto.open;
      proto.open = function (this: any, method: string, url: any, ...rest: any[]) {
        let next = url;
        try {
          if (typeof url === "string") next = rewritePathModeRequestUrl(url, root);
          else if (url && typeof url.href === "string") {
            const rewritten = rewritePathModeRequestUrl(url.href, root);
            if (rewritten !== url.href) next = rewritten;
          } else if (url !== undefined && url !== null) {
            next = rewritePathModeRequestUrl(String(url), root);
          }
        } catch {
          /* keep original URL */
        }
        return origOpen.call(this, method, next, ...rest);
      };
      proto.__rmoPathBaseWrapped = true;
    }
  } catch {
    /* ignore */
  }
  try {
    const w = window as any;
    const origFetch = w.fetch;
    if (typeof origFetch === "function" && !w.__rmoPathBaseFetchWrapped) {
      w.fetch = function (input: any, init?: any) {
        try {
          if (typeof input === "string") {
            const rewritten = rewritePathModeRequestUrl(input, root);
            if (rewritten !== input) input = rewritten;
          } else if (typeof URL !== "undefined" && input instanceof URL) {
            const rewritten = rewritePathModeRequestUrl(input.href, root);
            if (rewritten !== input.href) input = new URL(rewritten);
          } else if (input && typeof input.url === "string" && typeof Request !== "undefined") {
            const rewritten = rewritePathModeRequestUrl(input.url, root);
            if (rewritten !== input.url) input = new Request(rewritten, input);
          }
        } catch {
          /* keep original input */
        }
        return origFetch.call(window, input, init);
      };
      w.__rmoPathBaseFetchWrapped = true;
    }
  } catch {
    /* ignore */
  }
  const wrapSrcProperty = (globalName: string, protoName: string, prop: string) => {
    try {
      const Ctor: any = (window as any)[globalName];
      const proto: any = Ctor && Ctor.prototype ? Ctor.prototype : (window as any)[protoName]?.prototype;
      if (!proto) return;
      const desc = Object.getOwnPropertyDescriptor(proto, prop);
      if (!desc || typeof desc.set !== "function" || typeof desc.get !== "function" || desc.configurable === false) return;
      if ((desc.set as any).__rmoPathBaseWrapped) return;
      const wrappedSet = function (this: any, value: any) {
        let next = value;
        try {
          if (typeof value === "string") next = rewritePathModeRequestUrl(value, root);
        } catch {
          /* keep original value */
        }
        return desc.set!.call(this, next);
      };
      (wrappedSet as any).__rmoPathBaseWrapped = true;
      Object.defineProperty(proto, prop, {
        configurable: desc.configurable,
        enumerable: desc.enumerable,
        get: desc.get,
        set: wrappedSet,
      });
    } catch {
      /* ignore */
    }
  };
  wrapSrcProperty("HTMLImageElement", "HTMLImageElement", "src");
  wrapSrcProperty("HTMLMediaElement", "HTMLMediaElement", "src");
  wrapSrcProperty("HTMLScriptElement", "HTMLScriptElement", "src");
  wrapSrcProperty("HTMLSourceElement", "HTMLSourceElement", "src");
}
