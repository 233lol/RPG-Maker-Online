// Path-mode games live under a base like "/play/<key>/". Relative URLs resolve
// correctly, but plugins that hardcode root-absolute asset paths ("/img/...",
// "/audio/...", "/data/...") would otherwise hit the manager origin root.
// These helpers rewrite such paths into the game's base while leaving manager
// APIs, runtime endpoints and already-prefixed URLs untouched.

const RESERVED_PREFIXES = ["/api/", "/launch/", "/_rmo/"];

// The configured game route prefix is the parent segment of the game base
// ("/games/key" -> "/games", "/my/play/key" -> "/my/play"). Paths under it
// belong to the manager/game router rather than the game's own assets.
function routePrefixForBase(root: string): string {
  if (!root) return "";
  const i = root.lastIndexOf("/");
  return i > 0 ? root.slice(0, i) : "";
}

function isReservedPath(path: string, base: string): boolean {
  for (const prefix of RESERVED_PREFIXES) {
    if (path === prefix.slice(0, -1) || path.startsWith(prefix)) return true;
  }
  const routePrefix = routePrefixForBase(String(base || "").replace(/\/+$/, ""));
  if (routePrefix && (path === routePrefix || path.startsWith(routePrefix + "/"))) return true;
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
  if (isReservedPath(path, root)) return raw;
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

export function rewritePathModeSrcset(value: string, base: string): string {
  const root = String(base || "").replace(/\/+$/, "");
  if (!root || !value) return value;
  return value
    .split(",")
    .map((part) => {
      const trimmed = part.trim();
      if (!trimmed) return part;
      const fields = trimmed.split(/\s+/);
      if (fields.length === 0) return part;
      fields[0] = rewritePathModeAssetUrl(fields[0], root);
      return fields.join(" ");
    })
    .join(", ");
}

const htmlAssetAttrRe = /(\b(?:src|poster)\s*=\s*)(["'])(\/[^"']*)/gi;
const htmlLinkHrefRe = /(<link\b[^>]*?\bhref\s*=\s*)(["'])(\/[^"']*)/gi;
const htmlSrcsetAttrRe = /(\bsrcset\s*=\s*)(["'])([^"']*)/gi;

// Rewrites root-absolute asset attributes inside an HTML fragment. Used for
// server-side HTML responses and for dynamic markup inserted via innerHTML,
// insertAdjacentHTML or document.write in path mode.
export function rewritePathModeHtml(html: string, base: string): string {
  const root = String(base || "").replace(/\/+$/, "");
  if (!root || !html) return html;
  if (!/(?:=\s*["']\/|url\(\s*["']?\/)/i.test(html)) return html;
  let out = html.replace(htmlAssetAttrRe, (m: string, prefix: string, quote: string, value: string) => {
    const next = rewritePathModeAssetUrl(value, root);
    return next === value ? m : prefix + quote + next;
  });
  out = out.replace(htmlLinkHrefRe, (m: string, prefix: string, quote: string, value: string) => {
    const next = rewritePathModeAssetUrl(value, root);
    return next === value ? m : prefix + quote + next;
  });
  out = out.replace(htmlSrcsetAttrRe, (m: string, prefix: string, quote: string, value: string) => {
    const next = rewritePathModeSrcset(value, root);
    return next === value ? m : prefix + quote + next;
  });
  return rewritePathModeCss(out, root);
}

function rewritePathModeCssValue(value: any, base: string): any {
  if (typeof value !== "string" || !value) return value;
  if (!/url\(/i.test(value)) return value;
  return rewritePathModeCss(value, base);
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
  const wrapSrcProperty = (globalName: string, protoName: string, prop: string, transform?: (v: string) => string) => {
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
          if (typeof value === "string") {
            next = transform ? transform(value) : rewritePathModeRequestUrl(value, root);
          }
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
  wrapSrcProperty("HTMLIFrameElement", "HTMLIFrameElement", "src");
  wrapSrcProperty("HTMLInputElement", "HTMLInputElement", "src");
  wrapSrcProperty("HTMLTrackElement", "HTMLTrackElement", "src");
  wrapSrcProperty("HTMLEmbedElement", "HTMLEmbedElement", "src");
  wrapSrcProperty("HTMLVideoElement", "HTMLVideoElement", "poster");
  wrapSrcProperty("HTMLLinkElement", "HTMLLinkElement", "href");
  wrapSrcProperty("HTMLImageElement", "HTMLImageElement", "srcset", (v: string) => rewritePathModeSrcset(v, root));
  wrapSrcProperty("HTMLSourceElement", "HTMLSourceElement", "srcset", (v: string) => rewritePathModeSrcset(v, root));

  // Wrap URL-taking constructors such as new Audio("/audio/bgm.ogg") and
  // new Image() with a rewritten source argument.
  const wrapUrlConstructor = (name: string) => {
    try {
      const Ctor: any = (window as any)[name] || (globalThis as any)[name];
      if (typeof Ctor !== "function" || Ctor.__rmoPathBaseWrapped) return;
      const Wrapped: any = function (this: any, src?: any) {
        let next = src;
        try {
          if (typeof src === "string") next = rewritePathModeAssetUrl(src, root);
        } catch {
          /* keep original argument */
        }
        return new Ctor(next);
      };
      Wrapped.prototype = Ctor.prototype;
      try {
        Object.setPrototypeOf(Wrapped, Ctor);
      } catch {
        /* ignore */
      }
      Wrapped.__rmoPathBaseWrapped = true;
      (window as any)[name] = Wrapped;
    } catch {
      /* ignore */
    }
  };
  wrapUrlConstructor("Audio");
  wrapUrlConstructor("Image");

  // Inline style property assignments (el.style.backgroundImage = ...).
  try {
    const StyleDecl: any = (window as any).CSSStyleDeclaration;
    const proto: any = StyleDecl && StyleDecl.prototype;
    if (proto) {
      if (typeof proto.setProperty === "function" && !proto.setProperty.__rmoPathBaseWrapped) {
        const origSetProperty = proto.setProperty;
        const wrappedSetProperty = function (this: any, property: string, value: any, priority?: string) {
          return origSetProperty.call(this, property, rewritePathModeCssValue(value, root), priority);
        };
        (wrappedSetProperty as any).__rmoPathBaseWrapped = true;
        proto.setProperty = wrappedSetProperty;
      }
      const urlProps = new Set([
        "background",
        "backgroundImage",
        "borderImage",
        "borderImageSource",
        "webkitBorderImage",
        "webkitBorderImageSource",
        "listStyle",
        "listStyleImage",
        "content",
        "cursor",
        "mask",
        "maskImage",
        "webkitMask",
        "webkitMaskImage",
        "shapeOutside",
      ]);
      for (const prop of Object.getOwnPropertyNames(proto)) {
        if (!urlProps.has(prop)) continue;
        const desc = Object.getOwnPropertyDescriptor(proto, prop);
        if (!desc || typeof desc.set !== "function" || typeof desc.get !== "function" || desc.configurable === false) continue;
        if ((desc.set as any).__rmoPathBaseWrapped) continue;
        const origSet = desc.set;
        const wrappedSet = function (this: any, value: any) {
          return origSet.call(this, rewritePathModeCssValue(value, root));
        };
        (wrappedSet as any).__rmoPathBaseWrapped = true;
        Object.defineProperty(proto, prop, {
          configurable: desc.configurable,
          enumerable: desc.enumerable,
          get: desc.get,
          set: wrappedSet,
        });
      }
    }
  } catch {
    /* ignore */
  }

  // setAttribute("src"/"style"/...) bypasses DOM property setters.
  try {
    const ElementCtor: any = (window as any).Element || (globalThis as any).Element;
    const proto: any = ElementCtor && ElementCtor.prototype;
    if (proto && typeof proto.setAttribute === "function" && !proto.setAttribute.__rmoPathBaseWrapped) {
      const origSetAttribute = proto.setAttribute;
      const wrappedSetAttribute = function (this: any, name: any, value: any) {
        let next = value;
        try {
          if (typeof value === "string") {
            const attr = String(name || "").toLowerCase();
            if (attr === "src" || attr === "poster") next = rewritePathModeAssetUrl(value, root);
            else if (attr === "href" && String(this.tagName || "").toUpperCase() === "LINK") {
              next = rewritePathModeAssetUrl(value, root);
            } else if (attr === "srcset") next = rewritePathModeSrcset(value, root);
            else if (attr === "style") next = rewritePathModeCss(value, root);
          }
        } catch {
          /* keep original value */
        }
        return origSetAttribute.call(this, name, next);
      };
      (wrappedSetAttribute as any).__rmoPathBaseWrapped = true;
      proto.setAttribute = wrappedSetAttribute;
    }
  } catch {
    /* ignore */
  }

  // Dynamic HTML fragments (innerHTML / insertAdjacentHTML / document.write).
  const wrapHtmlStringMethod = (proto: any, name: string, argIndex: number, prop = false) => {
    if (!proto) return;
    try {
      const desc = prop ? Object.getOwnPropertyDescriptor(proto, name) : null;
      if (prop) {
        if (!desc || typeof desc.set !== "function" || typeof desc.get !== "function" || desc.configurable === false) return;
        if ((desc.set as any).__rmoPathBaseWrapped) return;
        const origSet = desc.set;
        const wrappedSet = function (this: any, value: any) {
          const next = typeof value === "string" ? rewritePathModeHtml(value, root) : value;
          return origSet.call(this, next);
        };
        (wrappedSet as any).__rmoPathBaseWrapped = true;
        Object.defineProperty(proto, name, {
          configurable: desc.configurable,
          enumerable: desc.enumerable,
          get: desc.get,
          set: wrappedSet,
        });
        return;
      }
      const orig = proto[name];
      if (typeof orig !== "function" || orig.__rmoPathBaseWrapped) return;
      const wrapped = function (this: any, ...args: any[]) {
        if (typeof args[argIndex] === "string") args[argIndex] = rewritePathModeHtml(args[argIndex], root);
        return orig.apply(this, args);
      };
      (wrapped as any).__rmoPathBaseWrapped = true;
      proto[name] = wrapped;
    } catch {
      /* ignore */
    }
  };
  const elemCtor: any = (window as any).Element || (globalThis as any).Element;
  wrapHtmlStringMethod(elemCtor && elemCtor.prototype, "innerHTML", 0, true);
  wrapHtmlStringMethod(elemCtor && elemCtor.prototype, "outerHTML", 0, true);
  wrapHtmlStringMethod(elemCtor && elemCtor.prototype, "insertAdjacentHTML", 1);
  const shadowCtor: any = (window as any).ShadowRoot || (globalThis as any).ShadowRoot;
  wrapHtmlStringMethod(shadowCtor && shadowCtor.prototype, "innerHTML", 0, true);
  try {
    const doc: any = (window as any).document || (globalThis as any).document;
    for (const name of ["write", "writeln"]) {
      const orig = doc && doc[name];
      if (typeof orig !== "function" || orig.__rmoPathBaseWrapped) continue;
      doc[name] = function (this: any, ...args: any[]) {
        const next = args.map((a) => (typeof a === "string" ? rewritePathModeHtml(a, root) : a));
        return orig.apply(this, next);
      };
      doc[name].__rmoPathBaseWrapped = true;
    }
  } catch {
    /* ignore */
  }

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
      // Style content changes arrive as childList/characterData; observing
      // attributes on the whole document would fire for every game style
      // tweak and CSS animation, so keep the observer content-only.
      const observeOptions = { childList: true, subtree: true, characterData: true };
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
