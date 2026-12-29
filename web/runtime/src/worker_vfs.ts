// Virtual filesystem replica for the parallel worker_threads Web Worker entry.
// Reads game assets and saves through same-origin synchronous XHR (allowed in
// dedicated workers); save mutations are forwarded to the main thread so the
// real VirtualFS + sync engine persist them.

import { createFS } from "./fs";
import { VirtualFS } from "./vfs";
import { RMO_WORKER_SAVE } from "./worker_protocol";

export interface WorkerVirtualFSConfig {
  root?: string;
  webroot?: string;
  base?: string;
  apiBase?: string;
  saves?: Array<{ name: string; version?: number; data?: string }>;
}

export interface WorkerVirtualFSIO {
  postMessage: (msg: any) => void;
  xhr?: any;
  postWarn: (message: string) => void;
}

interface XhrResult {
  status: number;
  response: any;
  text: string;
  versionHeader: string | null;
}

function syncXhrRequest(xhrCtor: any, url: string, responseType: string): XhrResult {
  try {
    if (!xhrCtor) return { status: 0, response: null, text: "", versionHeader: null };
    const xhr = new xhrCtor();
    xhr.open("GET", url, false);
    if (responseType) xhr.responseType = responseType;
    xhr.send();
    const text = responseType ? "" : typeof xhr.responseText === "string" ? xhr.responseText : "";
    let versionHeader: string | null = null;
    try {
      versionHeader = xhr.getResponseHeader("X-RMO-Version");
    } catch {
      /* ignore */
    }
    return { status: xhr.status, response: xhr.response, text, versionHeader };
  } catch {
    return { status: 0, response: null, text: "", versionHeader: null };
  }
}

export function createWorkerVirtualFS(cfg: WorkerVirtualFSConfig | undefined, io: WorkerVirtualFSIO): { vfs: VirtualFS; fs: any } {
  const root = String((cfg && cfg.root) || "/rpg");
  const webroot = String((cfg && cfg.webroot) || "/rpg/www");
  const base = String((cfg && cfg.base) || "").replace(/\/+$/, "");
  const apiBase = String((cfg && cfg.apiBase) || "");
  const xhrCtor = io.xhr ?? (typeof XMLHttpRequest !== "undefined" ? XMLHttpRequest : undefined);
  const initial =
    cfg && Array.isArray(cfg.saves)
      ? cfg.saves
          .filter((f) => f && typeof f.name === "string")
          .map((f) => ({
            name: f.name,
            version: Number(f.version) || 0,
            data: typeof f.data === "string" && f.data ? f.data : undefined,
          }))
      : [];
  const failedSaveLoads = new Set<string>();
  const assetLoader = (rel: string): Uint8Array | null => {
    try {
      const url = base + "/" + rel.split("/").map(encodeURIComponent).join("/");
      const res = syncXhrRequest(xhrCtor, url, "arraybuffer");
      if (res.status >= 200 && res.status < 300 && res.response) {
        return new Uint8Array(res.response as ArrayBuffer);
      }
    } catch {
      /* missing asset or blocked sync XHR */
    }
    return null;
  };
  const assetDirLoader = (rel: string) => {
    try {
      const res = syncXhrRequest(xhrCtor, apiBase + "/assets?dir=" + encodeURIComponent(rel), "");
      if (res.status >= 200 && res.status < 300 && res.text) {
        const data = JSON.parse(res.text);
        if (data && Array.isArray(data.entries)) {
          return data.entries.filter((e: any) => e && typeof e.name === "string").map((e: any) => ({ name: e.name, dir: !!e.dir }));
        }
        return [];
      }
    } catch {
      /* directory listing unavailable */
    }
    return null;
  };
  const assetMetaLoader = (rel: string) => {
    try {
      const res = syncXhrRequest(xhrCtor, apiBase + "/assets?path=" + encodeURIComponent(rel), "");
      if (res.status >= 200 && res.status < 300 && res.text) {
        const data = JSON.parse(res.text);
        if (data && data.exists) {
          return { exists: true, dir: !!data.dir, size: Number(data.size) || 0 };
        }
      }
    } catch {
      /* metadata lookup unavailable */
    }
    return null;
  };
  const saveLoader = (name: string) => {
    if (failedSaveLoads.has(name)) return null;
    try {
      const res = syncXhrRequest(xhrCtor, apiBase + "/files/" + encodeURIComponent(name), "arraybuffer");
      if (res.status >= 200 && res.status < 300 && res.response) {
        const bytes = new Uint8Array(res.response as ArrayBuffer);
        const v = Number(res.versionHeader);
        return { bytes, version: Number.isFinite(v) && v > 0 ? v : null };
      }
      if (res.status === 401 || (res.status >= 400 && res.status < 500 && res.status !== 408 && res.status !== 429)) {
        failedSaveLoads.add(name);
      }
    } catch {
      /* missing or blocked */
    }
    return null;
  };
  const vfs = new VirtualFS(root, webroot, initial, assetLoader, assetDirLoader, saveLoader, assetMetaLoader);
  vfs.onWarn = (message) => io.postWarn(message);
  // Writes under the save directory in a parallel worker live in the worker's
  // own VirtualFS copy; forward each mutation to the main thread so the sync
  // engine can persist it exactly as if the script ran there.
  vfs.onLocalChange = (name) => {
    let bytes: Uint8Array | null = null;
    try {
      const full = vfs.saveDir + "/" + name;
      bytes = vfs.exists(full) ? vfs.readFileBytes(full) : null;
    } catch {
      bytes = null;
    }
    try {
      io.postMessage({ type: RMO_WORKER_SAVE, name, bytes });
    } catch {
      /* ignore */
    }
  };
  const fs = createFS(vfs, io.postWarn);
  return { vfs, fs };
}
