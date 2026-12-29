// Path-mode games live under a base like "/play/<key>/". Relative URLs resolve
// correctly, but plugins that hardcode root-absolute asset paths ("/img/...",
// "/audio/...", "/data/...") would otherwise hit the manager origin root.
// These helpers rewrite such paths into the game's base while leaving manager
// APIs, runtime endpoints and already-prefixed URLs untouched.

const RESERVED_PREFIXES = ["/api/", "/launch/", "/_rmo/"];

interface RewriteContext {
  root: string;
  rootSlash: string;
  routePrefix: string;
  routeSlash: string;
  version: string;
}

// The configured game route prefix is the parent segment of the game base
// ("/games/key" -> "/games", "/my/play/key" -> "/my/play"). Paths under it
// belong to the manager/game router rather than the game's own assets.
function routePrefixForBase(root: string): string {
  if (!root) return "";
  const i = root.lastIndexOf("/");
  return i > 0 ? root.slice(0, i) : "";
}

function makeRewriteContext(base: string, version = ""): RewriteContext | null {
  const root = String(base || "").replace(/\/+$/, "");
  const ver = String(version || "");
  if (!root && !ver) return null;
  const routePrefix = routePrefixForBase(root);
  return { root, rootSlash: root ? root + "/" : "", routePrefix, routeSlash: routePrefix ? routePrefix + "/" : "", version: ver };
}

function isReservedRuntimeSuffix(rest: string): boolean {
  for (const prefix of RESERVED_PREFIXES) {
    if (rest === prefix.slice(0, -1) || rest.startsWith(prefix)) return true;
  }
  return false;
}

function normalizeUrlPath(path: string): string {
  if (!path || path === "/" || path.startsWith("//")) return path;
  const absolute = path.startsWith("/");
  const trailing = path.length > 1 && path.endsWith("/");
  const parts = path.split("/");
  const out: string[] = [];
  for (let i = 0; i < parts.length; i++) {
    const seg = parts[i];
    if (i === 0 && absolute) continue;
    if (!seg) continue;
    const dots = seg.replace(/%2e/gi, ".");
    if (dots === ".") continue;
    if (dots === "..") {
      if (out.length && out[out.length - 1] !== "..") out.pop();
      else if (!absolute) out.push("..");
      continue;
    }
    out.push(seg);
  }
  let res = (absolute ? "/" : "") + out.join("/");
  if (!res) res = absolute ? "/" : "";
  if (trailing && !res.endsWith("/")) res += "/";
  return res;
}

function isReservedPath(path: string, ctx: RewriteContext): boolean {
  for (const prefix of RESERVED_PREFIXES) {
    if (path === prefix.slice(0, -1) || path.startsWith(prefix)) return true;
  }
  if (ctx.routePrefix && (path === ctx.routePrefix || path.startsWith(ctx.routeSlash))) return true;
  return false;
}

function withAssetVersion(suffix: string, version: string): string {
  if (!version) return suffix;
  let rest = suffix || "";
  let hash = "";
  const hi = rest.indexOf("#");
  if (hi >= 0) {
    hash = rest.slice(hi);
    rest = rest.slice(0, hi);
  }
  const query = rest.startsWith("?") ? rest.slice(1) : "";
  const parts = query ? query.split("&").filter((part) => part && !/^rmo_v(?:=|$)/.test(part)) : [];
  parts.push("rmo_v=" + encodeURIComponent(version));
  return "?" + parts.join("&") + hash;
}

export function stripAssetVersion(raw: string): string {
  if (!raw || !raw.includes("rmo_v=")) return raw;
  const hi = raw.indexOf("#");
  const hash = hi >= 0 ? raw.slice(hi) : "";
  const beforeHash = hi >= 0 ? raw.slice(0, hi) : raw;
  const qi = beforeHash.indexOf("?");
  if (qi < 0) return raw;
  const base = beforeHash.slice(0, qi);
  const parts = beforeHash.slice(qi + 1).split("&");
  const kept = parts.filter((part) => part && !/^rmo_v(?:=|$)/.test(part));
  if (kept.length === parts.length) return raw;
  return base + (kept.length ? "?" + kept.join("&") : "") + hash;
}

function rewriteAsset(raw: string, ctx: RewriteContext): string {
  if (!raw) return raw;
  const input = raw.replace(/^[\s\u0000-\u001f]+|[\s\u0000-\u001f]+$/g, "");
  if (!input) return raw;
  if (input[0] === "#" || input[0] === "?") return raw;
  let url = input;
  let originPrefix = "";
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(url) || url.startsWith("//")) {
    if (!/^https?:/i.test(url)) {
      if (!url.startsWith("//")) return raw;
    }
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
  if (!url) return raw;
  const cut = url.search(/[?#]/);
  let path = cut >= 0 ? url.slice(0, cut) : url;
  let suffix = cut >= 0 ? url.slice(cut) : "";
  if (!path) return raw;
  if (path.startsWith("/") && !path.startsWith("//")) {
    if (path === "/") return raw;
    path = normalizeUrlPath(path);
    if (ctx.root) {
      const underRoot = path === ctx.root || path.startsWith(ctx.rootSlash);
      if (!underRoot) {
        if (isReservedPath(path, ctx)) return raw;
        path = ctx.root + path;
      }
    } else if (isReservedPath(path, ctx)) {
      return raw;
    }
  } else if (!path.startsWith("//")) {
    path = normalizeUrlPath(path);
  }
  const underReservedRuntime = !!ctx.root && path.startsWith(ctx.rootSlash) && isReservedRuntimeSuffix(path.slice(ctx.root.length));
  if (ctx.version && !path.endsWith("/") && !underReservedRuntime) suffix = withAssetVersion(suffix, ctx.version);
  return originPrefix + path + suffix;
}

export function rewritePathModeAssetUrl(raw: string, base: string): string {
  if (typeof raw !== "string" || !raw) return raw;
  const ctx = makeRewriteContext(base);
  return ctx ? rewriteAsset(raw, ctx) : raw;
}

export function rewritePathModeRequestUrl(raw: string, base: string): string {
  return rewritePathModeAssetUrl(raw, base);
}

// Rewrites root-absolute url(...) and @import references inside CSS text.
// Relative, data:, fragment, reserved manager/runtime, external and already
// prefixed URLs are left untouched (rewriteAsset returns them as-is).
function rewriteCssText(css: string, ctx: RewriteContext): string {
  if (!css) return css;
  if (!/url\(/i.test(css) && !/@import\b/i.test(css)) return css;
  let out = css.replace(/url\(\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^)]*?)\s*\)/gi, (m, token: string) => {
    const inner = token.trim();
    if (!inner) return m;
    const quote = inner[0] === '"' || inner[0] === "'" ? inner[0] : "";
    const value = quote ? inner.slice(1, -1) : inner;
    if (!value || value.startsWith("#") || value.startsWith("data:")) return m;
    const rewritten = rewriteAsset(value, ctx);
    if (rewritten === value) return m;
    return `url(${quote ? quote + rewritten + quote : rewritten})`;
  });
  out = out.replace(/(@import\s+)(["'])([^"']+)\2/gi, (m, prefix: string, quote: string, value: string) => {
    const rewritten = rewriteAsset(value, ctx);
    return rewritten === value ? m : `${prefix}${quote}${rewritten}${quote}`;
  });
  return out;
}

export function rewritePathModeCss(css: string, base: string): string {
  if (!css) return css;
  const ctx = makeRewriteContext(base);
  return ctx ? rewriteCssText(css, ctx) : css;
}

interface SrcsetCandidate {
  url: string;
  descriptors: string;
}

function parseSrcsetCandidates(value: string): SrcsetCandidate[] {
  const out: SrcsetCandidate[] = [];
  const ws = /[ \t\r\n\f]/;
  let i = 0;
  const n = value.length;
  while (i < n) {
    while (i < n && (ws.test(value[i]) || value[i] === ",")) i++;
    if (i >= n) break;
    const urlStart = i;
    while (i < n && !ws.test(value[i])) i++;
    let url = value.slice(urlStart, i);
    let trailingComma = false;
    while (url.endsWith(",")) {
      url = url.slice(0, -1);
      trailingComma = true;
    }
    if (!url) {
      if (!trailingComma && i >= n) break;
      continue;
    }
    const descriptors: string[] = [];
    if (!trailingComma) {
      while (i < n) {
        while (i < n && ws.test(value[i])) i++;
        if (i >= n) break;
        if (value[i] === ",") {
          i++;
          break;
        }
        const start = i;
        while (i < n && !ws.test(value[i]) && value[i] !== ",") i++;
        descriptors.push(value.slice(start, i));
      }
    }
    out.push({ url, descriptors: descriptors.join(" ") });
  }
  return out;
}

function rewriteSrcsetValue(value: string, ctx: RewriteContext): string {
  if (!value) return value;
  if (!ctx.version && !/(?:^|,)\s*\//.test(value) && !/^\s*\//.test(value)) return value;
  const candidates = parseSrcsetCandidates(value);
  if (!candidates.length) return value;
  return candidates
    .map((c) => {
      const url = rewriteAsset(c.url, ctx);
      return c.descriptors ? `${url} ${c.descriptors}` : url;
    })
    .join(", ");
}

export function rewritePathModeSrcset(value: string, base: string): string {
  if (!value) return value;
  const ctx = makeRewriteContext(base);
  return ctx ? rewriteSrcsetValue(value, ctx) : value;
}

function rewriteHtmlAttr(tagName: string, attr: string, value: string, ctx: RewriteContext): string {
  if (attr === "src" || attr === "poster") return rewriteAsset(value, ctx);
  if (attr === "href" && tagName === "link") return rewriteAsset(value, ctx);
  if (attr === "srcset") return rewriteSrcsetValue(value, ctx);
  if (attr === "style") return rewriteCssText(value, ctx);
  return value;
}

function rewriteHtmlTag(tag: string, ctx: RewriteContext): string {
  const nameMatch = /^<\s*([a-zA-Z][^\s/>]*)/.exec(tag);
  const tagName = nameMatch ? nameMatch[1].toLowerCase() : "";
  const n = tag.length;
  let out = "";
  let i = 0;
  if (tag[0] === "<") {
    out += "<";
    i = 1;
  }
  if (tag[i] === "/") {
    out += "/";
    i++;
  }
  while (i < n && /\s/.test(tag[i])) out += tag[i++];
  while (i < n && !/[\s/>]/.test(tag[i])) out += tag[i++];
  while (i < n) {
    const ch = tag[i];
    if (/\s/.test(ch)) {
      out += ch;
      i++;
      continue;
    }
    if (ch === ">" || ch === "/") {
      out += tag.slice(i);
      break;
    }
    // Attribute name.
    const nameStart = i;
    while (i < n && !/[\s=/>]/.test(tag[i])) i++;
    const rawName = tag.slice(nameStart, i);
    out += rawName;
    const lower = rawName.toLowerCase();
    while (i < n && /\s/.test(tag[i])) out += tag[i++];
    if (tag[i] !== "=") continue;
    out += "=";
    i++;
    while (i < n && /\s/.test(tag[i])) out += tag[i++];
    if (i >= n) break;
    const quote = tag[i] === '"' || tag[i] === "'" ? tag[i] : "";
    if (quote) {
      i++;
      const valStart = i;
      while (i < n && tag[i] !== quote) i++;
      const value = tag.slice(valStart, i);
      out += quote + rewriteHtmlAttr(tagName, lower, value, ctx) + quote;
      if (i < n) i++;
    } else {
      const valStart = i;
      while (i < n && !/[\s>]/.test(tag[i])) i++;
      const value = tag.slice(valStart, i);
      out += rewriteHtmlAttr(tagName, lower, value, ctx);
    }
  }
  return out;
}

function rewriteHtmlText(html: string, ctx: RewriteContext): string {
  if (!html) return html;
  let out = "";
  let i = 0;
  const n = html.length;
  while (i < n) {
    const lt = html.indexOf("<", i);
    if (lt < 0) {
      out += html.slice(i);
      break;
    }
    out += html.slice(i, lt);
    if (html.startsWith("<!--", lt)) {
      const close = html.indexOf("-->", lt + 4);
      if (close < 0) {
        out += html.slice(lt);
        break;
      }
      out += html.slice(lt, close + 3);
      i = close + 3;
      continue;
    }
    const next = html[lt + 1] || "";
    if (!(next === "/" || next === "!" || /[a-zA-Z]/.test(next))) {
      out += "<";
      i = lt + 1;
      continue;
    }
    let j = lt + 1;
    let quote = "";
    while (j < n) {
      const c = html[j];
      if (quote) {
        if (c === quote) quote = "";
      } else if (c === '"' || c === "'") {
        quote = c;
      } else if (c === ">") {
        break;
      }
      j++;
    }
    if (j >= n) {
      out += html.slice(lt);
      break;
    }
    const tag = html.slice(lt, j + 1);
    out += rewriteHtmlTag(tag, ctx);
    i = j + 1;
    const nameMatch = /^<\s*([a-zA-Z][^\s/>]*)/.exec(tag);
    const tagName = nameMatch ? nameMatch[1].toLowerCase() : "";
    if (tagName === "script" || tagName === "style") {
      const closeRe = new RegExp(`</${tagName}\\s*>`, "ig");
      closeRe.lastIndex = i;
      const match = closeRe.exec(html);
      const closeAt = match ? match.index : n;
      const body = html.slice(i, closeAt);
      out += tagName === "style" ? rewriteCssText(body, ctx) : body;
      i = closeAt;
    }
  }
  return out;
}

// Rewrites root-absolute asset attributes inside an HTML fragment. Used for
// server-side HTML responses and for dynamic markup inserted via innerHTML,
// insertAdjacentHTML or document.write in path mode.
export function rewritePathModeHtml(html: string, base: string): string {
  if (!html) return html;
  const ctx = makeRewriteContext(base);
  return ctx ? rewriteHtmlText(html, ctx) : html;
}

function rewritePathModeCssValue(value: any, ctx: RewriteContext): any {
  if (typeof value !== "string" || !value) return value;
  if (!/url\(/i.test(value)) return value;
  return rewriteCssText(value, ctx);
}

// Installs runtime-side URL rewriting for path mode. Covers XMLHttpRequest
// (used by RPG Maker's ResourceHandler and most plugins), fetch, DOM src
// properties and dynamically inserted CSS (<style>, CSSOM insertRule/replace).
export interface AssetUrlRewriteOptions {
  base?: string;
  version?: string;
}

export function rewriteGameAssetHtml(html: string, base: string, version = ""): string {
  if (!html) return html;
  const ctx = makeRewriteContext(base, version);
  return ctx ? rewriteHtmlText(html, ctx) : html;
}

export function rewriteGameAssetCss(css: string, base: string, version = ""): string {
  if (!css) return css;
  const ctx = makeRewriteContext(base, version);
  return ctx ? rewriteCssText(css, ctx) : css;
}

export function installAssetUrlRewrite(options: AssetUrlRewriteOptions = {}): void {
  const ctx = makeRewriteContext(options.base || "", options.version || "");
  if (!ctx || typeof window === "undefined") return;
  const rewriteUrl = (raw: string) => rewriteAsset(raw, ctx);
  const rewriteHtml = (raw: string) => rewriteHtmlText(raw, ctx);
  const rewriteCss = (raw: string) => rewriteCssText(raw, ctx);
  const rewriteSrcset = (raw: string) => rewriteSrcsetValue(raw, ctx);
  const rewriteCssValue = (value: any) => {
    if (typeof value !== "string" || !value) return value;
    if (!/url\(/i.test(value)) return value;
    return rewriteCssText(value, ctx);
  };
  try {
    const proto: any = typeof XMLHttpRequest !== "undefined" ? XMLHttpRequest.prototype : null;
    if (proto && typeof proto.open === "function" && !proto.__rmoPathBaseWrapped) {
      const origOpen = proto.open;
      proto.open = function (this: any, method: string, url: any, ...rest: any[]) {
        let next = url;
        try {
          if (typeof url === "string") next = rewriteUrl(url);
          else if (url && typeof url.href === "string") {
            const rewritten = rewriteUrl(url.href);
            if (rewritten !== url.href) next = rewritten;
          } else if (url !== undefined && url !== null) {
            next = rewriteUrl(String(url));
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
            const rewritten = rewriteUrl(input);
            if (rewritten !== input) input = rewritten;
          } else if (typeof URL !== "undefined" && input instanceof URL) {
            const rewritten = rewriteUrl(input.href);
            if (rewritten !== input.href) input = new URL(rewritten);
          } else if (input && typeof input.url === "string" && typeof Request !== "undefined") {
            const rewritten = rewriteUrl(input.url);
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
  const wrapSrcProperty = (
    globalName: string,
    protoName: string,
    prop: string,
    transform?: (v: string) => string,
    readTransform?: (v: string) => string
  ) => {
    try {
      const Ctor: any = (window as any)[globalName];
      const proto: any = Ctor && Ctor.prototype ? Ctor.prototype : (window as any)[protoName]?.prototype;
      if (!proto) return;
      const desc = Object.getOwnPropertyDescriptor(proto, prop);
      if (!desc || typeof desc.set !== "function" || typeof desc.get !== "function" || desc.configurable === false) return;
      if ((desc.set as any).__rmoPathBaseWrapped) return;
      const origGet = desc.get;
      const wrappedGet = readTransform
        ? function (this: any) {
            const value = origGet.call(this);
            return typeof value === "string" ? readTransform(value) : value;
          }
        : origGet;
      const wrappedSet = function (this: any, value: any) {
        let next = value;
        try {
          let raw: string | null = null;
          if (typeof value === "string") raw = value;
          else if (typeof URL !== "undefined" && value instanceof URL) raw = value.href;
          else if (value && typeof value === "object" && typeof value.href === "string" && String(value) === value.href) raw = value.href;
          if (raw !== null) next = transform ? transform(raw) : rewriteUrl(raw);
        } catch {
          /* keep original value */
        }
        return desc.set!.call(this, next);
      };
      (wrappedSet as any).__rmoPathBaseWrapped = true;
      Object.defineProperty(proto, prop, {
        configurable: desc.configurable,
        enumerable: desc.enumerable,
        get: wrappedGet,
        set: wrappedSet,
      });
    } catch {
      /* ignore */
    }
  };
  wrapSrcProperty("HTMLImageElement", "HTMLImageElement", "src");
  wrapSrcProperty("HTMLMediaElement", "HTMLMediaElement", "src");
  wrapSrcProperty("HTMLScriptElement", "HTMLScriptElement", "src", undefined, stripAssetVersion);
  wrapSrcProperty("HTMLSourceElement", "HTMLSourceElement", "src");
  wrapSrcProperty("HTMLIFrameElement", "HTMLIFrameElement", "src");
  wrapSrcProperty("HTMLInputElement", "HTMLInputElement", "src");
  wrapSrcProperty("HTMLTrackElement", "HTMLTrackElement", "src");
  wrapSrcProperty("HTMLEmbedElement", "HTMLEmbedElement", "src");
  wrapSrcProperty("HTMLVideoElement", "HTMLVideoElement", "poster");
  wrapSrcProperty("HTMLLinkElement", "HTMLLinkElement", "href");
  wrapSrcProperty("HTMLImageElement", "HTMLImageElement", "srcset", (v: string) => rewriteSrcset(v));
  wrapSrcProperty("HTMLSourceElement", "HTMLSourceElement", "srcset", (v: string) => rewriteSrcset(v));

  // Wrap URL-taking constructors such as new Audio("/audio/bgm.ogg") and
  // new Image() with a rewritten source argument.
  const wrapUrlConstructor = (name: string) => {
    try {
      const Ctor: any = (window as any)[name] || (globalThis as any)[name];
      if (typeof Ctor !== "function" || Ctor.__rmoPathBaseWrapped) return;
      const Wrapped: any = function (this: any, ...args: any[]) {
        if (args.length > 0) {
          try {
            const src = args[0];
            let raw: string | null = null;
            if (typeof src === "string") raw = src;
            else if (typeof URL !== "undefined" && src instanceof URL) raw = src.href;
            else if (src && typeof src === "object" && typeof src.href === "string" && String(src) === src.href) raw = src.href;
            if (raw !== null) args[0] = rewriteUrl(raw);
          } catch {
            /* keep original argument */
          }
        }
        return new Ctor(...args);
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
          return origSetProperty.call(this, property, rewriteCssValue(value), priority);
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
          return origSet.call(this, rewriteCssValue(value));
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
            if (attr === "src" || attr === "poster") next = rewriteUrl(value);
            else if (attr === "href" && String(this.tagName || "").toUpperCase() === "LINK") {
              next = rewriteUrl(value);
            } else if (attr === "srcset") next = rewriteSrcset(value);
            else if (attr === "style") next = rewriteCss(value);
          }
        } catch {
          /* keep original value */
        }
        return origSetAttribute.call(this, name, next);
      };
      (wrappedSetAttribute as any).__rmoPathBaseWrapped = true;
      proto.setAttribute = wrappedSetAttribute;
    }
    if (proto && typeof proto.getAttribute === "function" && !proto.getAttribute.__rmoPathBaseWrapped) {
      const origGetAttribute = proto.getAttribute;
      const wrappedGetAttribute = function (this: any, name: any) {
        const value = origGetAttribute.call(this, name);
        try {
          if (
            typeof value === "string" &&
            String(name || "").toLowerCase() === "src" &&
            String(this.tagName || "").toUpperCase() === "SCRIPT"
          ) {
            return stripAssetVersion(value);
          }
        } catch {
          /* keep original value */
        }
        return value;
      };
      (wrappedGetAttribute as any).__rmoPathBaseWrapped = true;
      proto.getAttribute = wrappedGetAttribute;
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
          const next = typeof value === "string" ? rewriteHtml(value) : value;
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
        if (typeof args[argIndex] === "string") args[argIndex] = rewriteHtml(args[argIndex]);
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
        const next = args.map((a) => (typeof a === "string" ? rewriteHtml(a) : a));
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
          const next = typeof cssText === "string" ? rewriteCss(cssText) : cssText;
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
        const next = rewriteCss(text);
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

export function installPathModeAssetRewrite(base: string): void {
  installAssetUrlRewrite({ base });
}
