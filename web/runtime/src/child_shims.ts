import { installStorageScope } from "./scope_storage";
import { installPathModeAssetRewrite } from "./url_base";

// Finds a same-origin host window that already has the runtime API, checking
// window.opener (popups) and window.parent (iframes) before falling back to
// route inference from the injected script URL.
export function findRuntimeParentWindow(win: any): any | null {
  const candidates: any[] = [];
  try {
    if (win.opener) candidates.push(win.opener);
  } catch {
    /* cross-origin opener */
  }
  try {
    if (win.parent && win.parent !== win) candidates.push(win.parent);
  } catch {
    /* cross-origin parent */
  }
  for (const candidate of candidates) {
    try {
      if (candidate && candidate.__RMO__) return candidate;
    } catch {
      /* cross-origin candidate */
    }
  }
  return null;
}

export function installShimsFromParentWindow(win: any, source: any): boolean {
  try {
    const parent = source && source.__RMO__;
    if (!parent) return false;
    installStorageScope(parent.boot?.game?.key, parent.boot?.base, parent.boot?.user?.id);
    installPathModeAssetRewrite((parent.boot?.base || "").replace(/\/+$/, ""));
    for (const key of ["require", "process", "nw", "Buffer"]) {
      try {
        win[key] = source[key];
      } catch {
        /* ignore */
      }
    }
    try {
      if (typeof win.__dirname === "undefined") win.__dirname = source.__dirname;
      if (typeof win.__filename === "undefined") win.__filename = source.__filename;
    } catch {
      /* ignore */
    }
    try {
      win.global = win;
    } catch {
      /* ignore */
    }
    win.__RMO__ = parent;
    return true;
  } catch {
    return false;
  }
}
