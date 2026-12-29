// Minimal POSIX-style path module used by the NW.js compatibility layer.
// Synthetic paths always use forward slashes regardless of host OS.

export function normalize(p: string): string {
  const raw = String(p ?? "");
  if (raw === "") return ".";
  // Fast path for the overwhelmingly common case: already-normalized absolute
  // POSIX paths without backslashes, duplicate slashes, trailing slashes or
  // "."/".." segments.
  if (raw.charCodeAt(0) === 47) {
    let simple = raw.length === 1;
    if (!simple && raw.charCodeAt(raw.length - 1) !== 47) {
      simple = true;
      let segStart = 1;
      for (let i = 1; i <= raw.length; i++) {
        const c = i < raw.length ? raw.charCodeAt(i) : 47;
        if (c === 92) {
          simple = false;
          break;
        }
        if (c === 47) {
          const len = i - segStart;
          if (
            len === 0 ||
            (len === 1 && raw.charCodeAt(segStart) === 46) ||
            (len === 2 && raw.charCodeAt(segStart) === 46 && raw.charCodeAt(segStart + 1) === 46)
          ) {
            simple = false;
            break;
          }
          segStart = i + 1;
        }
      }
    }
    if (simple) return raw;
  }
  p = raw.replace(/\\/g, "/");
  if (p === "") return ".";
  const absolute = p.startsWith("/");
  const trailing = p.length > 1 && p.endsWith("/");
  const out: string[] = [];
  for (const seg of p.split("/")) {
    if (seg === "" || seg === ".") continue;
    if (seg === "..") {
      if (out.length && out[out.length - 1] !== "..") out.pop();
      else if (!absolute) out.push("..");
      continue;
    }
    out.push(seg);
  }
  let res = (absolute ? "/" : "") + out.join("/");
  if (!res) res = absolute ? "/" : ".";
  if (trailing && !res.endsWith("/")) res += "/";
  return res;
}

export function join(...parts: string[]): string {
  const filtered = parts.filter((x) => x !== undefined && x !== null && String(x) !== "");
  if (!filtered.length) return ".";
  return normalize(filtered.join("/"));
}

function stripTrailingSlashes(p: string): string {
  let end = p.length;
  while (end > 1 && p.charCodeAt(end - 1) === 47) end--;
  return p.slice(0, end);
}

export function resolve(...parts: string[]): string {
  let resolved = "";
  let absolute = false;
  for (let i = parts.length - 1; i >= 0; i--) {
    const seg = String(parts[i] ?? "");
    if (!seg) continue;
    resolved = seg + (resolved ? "/" + resolved : "");
    if (isAbsolute(seg)) {
      absolute = true;
      break;
    }
  }
  if (!resolved) return normalize(cwd || "/");
  if (!absolute) resolved = (cwd || "/") + "/" + resolved;
  const out = normalize(resolved);
  if (out.length > 1 && out.endsWith("/") && !/^[A-Za-z]:[/\\]$/.test(out)) return out.slice(0, -1);
  return out;
}

export function dirname(p: string): string {
  p = stripTrailingSlashes(normalize(String(p ?? "")));
  if (p === "/") return "/";
  const idx = p.lastIndexOf("/");
  if (idx < 0) return ".";
  if (idx === 0) return "/";
  return stripTrailingSlashes(p.slice(0, idx)) || "/";
}

export function basename(p: string, ext?: string): string {
  const raw = String(p ?? "");
  if (raw === "") return "";
  p = stripTrailingSlashes(normalize(raw));
  if (p === "/") return "";
  let b = p.slice(p.lastIndexOf("/") + 1);
  if (ext && b.endsWith(ext) && b !== ext) b = b.slice(0, -ext.length);
  return b;
}

export function extname(p: string): string {
  const b = basename(p);
  const idx = b.lastIndexOf(".");
  if (idx <= 0) return "";
  return b.slice(idx);
}

export function isAbsolute(p: string): boolean {
  const s = String(p ?? "");
  return s.startsWith("/") || s.startsWith("\\") || /^[A-Za-z]:[\\/]/.test(s);
}

export function relative(from: string, to: string): string {
  const a = normalize(resolve(from)).split("/").filter(Boolean);
  const b = normalize(resolve(to)).split("/").filter(Boolean);
  let i = 0;
  while (i < a.length && i < b.length && a[i] === b[i]) i++;
  const up = a.slice(i).map(() => "..");
  return up.concat(b.slice(i)).join("/") || "";
}

export function parse(p: string) {
  const root = isAbsolute(p) ? "/" : "";
  const dir = dirname(p);
  const base = basename(p);
  const ext = extname(p);
  return { root, dir: dir === "." && !root ? "" : dir, base, ext, name: ext ? base.slice(0, -ext.length) : base };
}

export function format(obj: { root?: string; dir?: string; base?: string; name?: string; ext?: string }): string {
  const base = obj.base || (obj.name ? obj.name + (obj.ext || "") : "");
  const dir = obj.dir || "";
  const root = obj.root || "";
  if (dir && base) return normalize(dir + "/" + base);
  if (base) {
    if (root === "/") return normalize("/" + base);
    if (/^[A-Za-z]:[\\/]$/.test(root)) return normalize(root + base);
    if (root && root !== "/") return normalize(root + "/" + base);
    return normalize(base);
  }
  return normalize(dir || root || ".");
}

export let cwd = "/rpg";

export function setCwd(value: string) {
  cwd = normalize(value);
}

const pathModule = {
  sep: "/",
  delimiter: ":",
  normalize,
  join,
  resolve,
  dirname,
  basename,
  extname,
  isAbsolute,
  relative,
  parse,
  format,
  posix: null as any,
  win32: null as any,
};
pathModule.posix = pathModule;
pathModule.win32 = pathModule;

export default pathModule;
