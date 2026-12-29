import * as pathModule from "./path";

// Minimal Node.js "url" and "querystring" shims for plugins.

function qsDecode(s: string): string {
  try {
    return decodeURIComponent(String(s).replace(/\+/g, " "));
  } catch {
    return String(s);
  }
}

export const querystringShim = {
  parse(str: string, sep = "&", eq = "=") {
    const out: Record<string, any> = Object.create(null);
    if (typeof str !== "string" || !str) return out;
    for (const part of str.split(sep)) {
      if (!part) continue;
      const idx = part.indexOf(eq);
      const key = qsDecode(idx >= 0 ? part.slice(0, idx) : part);
      const val = qsDecode(idx >= 0 ? part.slice(idx + eq.length) : "");
      if (Object.prototype.hasOwnProperty.call(out, key)) {
        if (Array.isArray(out[key])) out[key].push(val);
        else out[key] = [out[key], val];
      } else {
        out[key] = val;
      }
    }
    return out;
  },
  stringify(obj: any, sep = "&", eq = "=") {
    if (!obj || typeof obj !== "object") return "";
    const parts: string[] = [];
    const add = (k: string, v: any) => {
      if (v === undefined) return;
      const val = v === null ? "" : String(v);
      parts.push(encodeURIComponent(k) + eq + encodeURIComponent(val));
    };
    for (const key of Object.keys(obj)) {
      const value = (obj as any)[key];
      if (Array.isArray(value)) for (const item of value) add(key, item);
      else add(key, value);
    }
    return parts.join(sep);
  },
  escape(str: any) {
    return encodeURIComponent(String(str));
  },
  unescape(str: any) {
    try {
      return decodeURIComponent(String(str));
    } catch {
      return String(str);
    }
  },
};

const URL_RE = /^(?:([a-zA-Z][a-zA-Z0-9+.-]*):)?(?:\/\/([^/?#]*))?([^?#]*)(\?[^#]*)?(#.*)?$/;

function parse(input: string, parseQueryString = false): any {
  const s = String(input ?? "");
  const m = URL_RE.exec(s) || [];
  const protocol = m[1] ? m[1].toLowerCase() + ":" : null;
  const hostPart = m[2];
  const slashes = hostPart !== undefined;
  let hostname: string | null = null;
  let port: string | null = null;
  let host: string | null = null;
  let auth: string | null = null;
  if (hostPart !== undefined) {
    let rest = hostPart;
    const at = rest.lastIndexOf("@");
    if (at >= 0) {
      auth = rest.slice(0, at);
      rest = rest.slice(at + 1);
    }
    if (rest.startsWith("[")) {
      const end = rest.indexOf("]");
      if (end >= 0) {
        hostname = rest.slice(1, end);
        if (rest[end + 1] === ":") port = rest.slice(end + 2) || null;
      } else {
        hostname = rest;
      }
    } else {
      const colon = rest.lastIndexOf(":");
      if (colon >= 0 && /^\d*$/.test(rest.slice(colon + 1))) {
        hostname = rest.slice(0, colon) || null;
        port = rest.slice(colon + 1) || null;
      } else {
        hostname = rest || null;
      }
    }
    if (hostname !== null) {
      hostname = hostname.toLowerCase();
      const hostForDisplay =
        hostname.includes(":") && !hostname.startsWith("[") ? `[${hostname}]` : hostname;
      host = hostForDisplay + (port ? ":" + port : "");
    }
  }
  const pathname = m[3] || (slashes ? "/" : "");
  const search = m[4] || null;
  const hash = m[5] || null;
  const queryRaw = search && search.length > 1 ? search.slice(1) : search ? "" : null;
  const query = queryRaw === null ? null : parseQueryString ? querystringShim.parse(queryRaw) : queryRaw;
  const result: any = {
    protocol,
    slashes,
    auth,
    host,
    port,
    hostname,
    hash,
    search,
    query,
    pathname,
    path: (pathname || "") + (search || ""),
    href: "",
  };
  result.href = format(result);
  return result;
}

function format(obj: any): string {
  if (!obj || typeof obj !== "object") return String(obj ?? "");
  let href = "";
  let protocol = obj.protocol ? String(obj.protocol) : "";
  if (protocol && !protocol.endsWith(":")) protocol += ":";
  href += protocol;
  const rawHostname = obj.hostname ? String(obj.hostname) : "";
  const formattedHostname =
    rawHostname && rawHostname.includes(":") && !rawHostname.startsWith("[") ? `[${rawHostname}]` : rawHostname;
  const host = obj.host || (formattedHostname ? formattedHostname + (obj.port ? ":" + obj.port : "") : "");
  if (obj.slashes || (host && /^(?:https?|ftp|ws|wss|file):$/i.test(protocol))) {
    href += "//";
  } else if (host && obj.slashes !== false && /^\/\//.test(host)) {
    href += "//";
  }
  if (obj.auth) href += obj.auth + "@";
  if (host) href += host;
  let pathname = obj.pathname || "";
  if (!pathname && obj.path) {
    const s = String(obj.path);
    pathname = s.split("?")[0];
  }
  href += pathname;
  let search = obj.search || "";
  if (!search && obj.query !== undefined && obj.query !== null && typeof obj.query === "object") {
    const qs = querystringShim.stringify(obj.query);
    if (qs) search = "?" + qs;
  }
  if (search && !search.startsWith("?")) search = "?" + search;
  href += search;
  let hash = obj.hash || "";
  if (hash && !hash.startsWith("#")) hash = "#" + hash;
  href += hash;
  return href;
}

export const urlShim = {
  parse(input: string, parseQueryString = false) {
    return parse(input, !!parseQueryString);
  },
  format,
  resolve(from: string, to: string): string {
    const toStr = String(to ?? "");
    const fromStr = String(from ?? "");
    const hasScheme = (s: string) => /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(s);
    try {
      if (hasScheme(toStr)) return new URL(toStr).toString();
      const fromAbsolute = hasScheme(fromStr);
      const fromProtocolRelative = fromStr.startsWith("//");
      if (fromAbsolute || fromProtocolRelative) {
        const base = new URL(fromProtocolRelative ? "http:" + fromStr : fromStr, "http://rmo.local/");
        const res = new URL(toStr, base);
        if (fromProtocolRelative && !toStr.startsWith("//") && res.protocol === "http:") {
          return "//" + res.host + res.pathname + res.search + res.hash;
        }
        return res.toString();
      }
      const fromRooted = fromStr.startsWith("/");
      const base = new URL(fromRooted ? fromStr || "/" : "/" + fromStr, "http://rmo.local/");
      const res = new URL(toStr, base);
      if (toStr.startsWith("//")) return "//" + res.host + res.pathname + res.search + res.hash;
      if (toStr.startsWith("/")) return res.pathname + res.search + res.hash;
      const pathname = fromRooted ? res.pathname : res.pathname.replace(/^\//, "");
      return pathname + res.search + res.hash;
    } catch {
      return toStr;
    }
  },
  URL: (globalThis as any).URL,
  URLSearchParams: (globalThis as any).URLSearchParams,
  fileURLToPath(url: any) {
    const s = String(url && url.href ? url.href : url);
    let parsed: URL;
    try {
      parsed = new URL(s);
    } catch {
      throw new Error("The URL must be of scheme file");
    }
    if (parsed.protocol !== "file:") throw new Error("The URL must be of scheme file");
    if (parsed.hostname && parsed.hostname !== "localhost") {
      throw new Error("File URL host must be localhost or empty");
    }
    return decodeURIComponent(parsed.pathname);
  },
  pathToFileURL(p: string) {
    const raw = String(p ?? "");
    const abs = pathModule.isAbsolute(raw) ? pathModule.normalize(raw) : pathModule.resolve(raw);
    const encoded = abs
      .split("/")
      .map((part, i) => (i === 0 && /^[A-Za-z]:$/.test(part) ? part : encodeURIComponent(part)))
      .join("/");
    return new URL("file://" + (encoded.startsWith("/") ? "" : "/") + encoded);
  },
};
