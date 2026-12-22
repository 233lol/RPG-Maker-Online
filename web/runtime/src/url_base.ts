// Path-mode games live under a base like "/play/<key>/". Relative URLs resolve
// correctly, but plugins that hardcode root-absolute asset paths ("/img/...",
// "/audio/...", "/data/...") would otherwise hit the manager origin root.
// These helpers rewrite such paths into the game's base while leaving manager
// APIs, runtime endpoints and already-prefixed URLs untouched.

const RESERVED_PREFIXES = ["/api/", "/launch/", "/_rmo/", "/play/", "/assets/"];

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

// Rewrites root-absolute url(...) and @import references inside CSS text.
// Relative, data:, fragment, reserved manager/runtime, external and already
// prefixed URLs are left untouched (rewritePathModeAssetUrl returns them as-is).
export function rewritePathModeCss(css: string, base: string): string {
  const root = String(base || "").replace(/\/+$/, "");
  if (!root || !css) return css;
  let out = css.replace(/url\(\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^)]*?)\s*\)/gi, (m, token: string) => {
    const inner = token.trim();
    if (!inner) return m;
    const quote = inner[0] === '"' || inner[0] === "'" ? inner[0] : "";
    const value = quote ? inner.slice(1, -1) : inner;
    if (!value || value.startsWith("#") || value.startsWith("data:")) return m;
    const rewritten = rewritePathModeAssetUrl(value, root);
    if (rewritten === value) return m;
    return `url(${quote ? quote + rewritten + quote : rewritten})`;
  });
  out = out.replace(/(@import\s+)(["'])([^"']+)\2/gi, (m, prefix: string, quote: string, value: string) => {
    const rewritten = rewritePathModeAssetUrl(value, root);
    return rewritten === value ? m : `${prefix}${quote}${rewritten}${quote}`;
  });
  return out;
}

// Installs runtime-side URL rewriting for path mode. Covers XMLHttpRequest
// (used by RPG Maker's ResourceHandler and most plugins), fetch, DOM src
// properties and dynamically inserted CSS (<style>, CSSOM insertRule/replace).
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

  // Dynamic stylesheets/CSSOM may add root-absolute asset URLs after load.
  try {
    const proto: any = (window as any).CSSStyleSheet && (window as any).CSSStyleSheet.prototype;
    if (proto) {
      const wrapCssMethod = (name: string) => {
        const orig = proto[name];
        if (typeof orig !== "function" || orig.__rmoPathBaseCssWrapped) return;
        const wrapped = function (this: any, cssText: any, ...rest: any[]) {
          const next = typeof cssText === "string" ? rewritePathModeCss(cssText, root) : cssText;
          return orig.call(this, next, ...rest);
        };
        (wrapped as any).__rmoPathBaseCssWrapped = true;
        proto[name] = wrapped;
      };
      wrapCssMethod("insertRule");
      wrapCssMethod("replaceSync");
      wrapCssMethod("replace");
    }
  } catch {
    /* ignore */
  }
  try {
    const doc: any = typeof document !== "undefined" ? document : null;
    const MO: any = (window as any).MutationObserver || (typeof MutationObserver !== "undefined" ? MutationObserver : null);
    if (doc && MO && !(window as any).__rmoPathBaseStyleObserver) {
      const observeOptions = { childList: true, subtree: true, characterData: true, attributes: true };
      const rewriteStyleEl = (el: any) => {
        if (!el || el.nodeType !== 1 || String(el.tagName || "").toUpperCase() !== "STYLE") return;
        if (el.__rmoPathBaseRewriting) return;
        const text = el.textContent || "";
        const next = rewritePathModeCss(text, root);
        if (next !== text) {
          el.__rmoPathBaseRewriting = true;
          try {
            el.textContent = next;
          } finally {
            el.__rmoPathBaseRewriting = false;
          }
        }
      };
      const scanNode = (node: any) => {
        if (!node) return;
        if (node.nodeType === 1) {
          rewriteStyleEl(node);
          if (typeof node.querySelectorAll === "function") node.querySelectorAll("style").forEach(rewriteStyleEl);
        } else if (node.nodeType === 3 && node.parentElement) {
          rewriteStyleEl(node.parentElement);
        }
      };
      const observer = new MO((records: any[]) => {
        for (const record of records) {
          if (record.type === "childList") {
            if (record.addedNodes) record.addedNodes.forEach(scanNode);
          } else if (record.type === "characterData") {
            scanNode(record.target);
          } else if (record.type === "attributes") {
            rewriteStyleEl(record.target);
          }
        }
      });
      const observeRoot = (shadowOrDoc: any) => {
        try {
          if (shadowOrDoc && typeof observer.observe === "function") {
            observer.observe(shadowOrDoc, observeOptions);
            if (typeof shadowOrDoc.querySelectorAll === "function") shadowOrDoc.querySelectorAll("style").forEach(rewriteStyleEl);
          }
        } catch {
          /* ignore cross-origin or unsupported roots */
        }
      };
      const target = doc.documentElement || doc;
      if (target && typeof observer.observe === "function") {
        observer.observe(target, observeOptions);
        (window as any).__rmoPathBaseStyleObserver = observer;
        if (typeof doc.querySelectorAll === "function") doc.querySelectorAll("style").forEach(rewriteStyleEl);
        // Also watch open shadow roots that already exist (e.g. component/plugin UI).
        try {
          doc.querySelectorAll("*").forEach((el: any) => {
            if (el && el.shadowRoot) {
              observeRoot(el.shadowRoot);
            }
          });
        } catch {
          /* ignore */
        }
        // Newly attached shadow roots are invisible to the document observer;
        // hook Element.attachShadow to observe their style elements as well.
        try {
          const ElementCtor: any = (window as any).Element || (typeof Element !== "undefined" ? Element : null);
          const proto = ElementCtor && ElementCtor.prototype;
          if (proto && typeof proto.attachShadow === "function" && !proto.attachShadow.__rmoPathBaseWrapped) {
            const origAttachShadow = proto.attachShadow;
            const wrappedAttachShadow = function (this: any, init: any) {
              const shadowRoot = origAttachShadow.call(this, init);
              observeRoot(shadowRoot);
              return shadowRoot;
            };
            (wrappedAttachShadow as any).__rmoPathBaseWrapped = true;
            proto.attachShadow = wrappedAttachShadow;
          }
        } catch {
          /* ignore */
        }
      }
    }
  } catch {
    /* ignore */
  }
}
