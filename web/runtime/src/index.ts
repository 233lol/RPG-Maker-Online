import { Buffer } from "buffer";
import { createFS } from "./fs";
import { installShims } from "./nw";
import { Syncer, SyncSnapshot } from "./sync";
import { StorageSyncer, StorageBootEntry } from "./storage_sync";
import { RuntimeUI } from "./ui";
import { GamepadController, claimNativeGamepads } from "./gamepad";
import { PrefsStore, type RuntimePrefs } from "./prefs";
import { PrefsPanel, createPrefsLauncher, type PrefsLauncher } from "./prefs_panel";
import { runtimeAcceptLanguage, utf8Decode, utf8Encode } from "./util";
import { syncXhrRequest } from "./sync_xhr";
import { t } from "./i18n";
import { DiagnosticsReporter, FpsMeter, formatRuntimeDiagnostics, installConsoleCapture } from "./diagnostics";
import { VirtualFS, type AssetMeta, type AssetScope } from "./vfs";
import { installStorageScope } from "./scope_storage";
import { installAssetUrlRewrite } from "./url_base";
import {
  cheatDiagnostics,
  installCheatInputGuard,
  isCheatMenuOpen,
  isCheatMenuReady,
  openCheatMenu,
  toggleCheatMenu,
} from "./cheat_control";
import { installAudioUnlock } from "./audio_unlock";
import { installAndroidAudioExtensionFix } from "./audio_compat";
import { findRuntimeParentWindow, installShimsFromParentWindow } from "./child_shims";
import { assetCacheVersion, installGameAssetCache } from "./asset_cache";
import { installMapPrefetch } from "./map_prefetch";
import { installImageCache } from "./image_cache";
import { applyPixelatedRendering } from "./display_opts";
import { FullscreenController } from "./fullscreen";
import { prefetchLazySaves } from "./save_prefetch";
import { planAssetPrefetch, prefetchAssetCache, type AssetDirEntry } from "./asset_prefetch";

interface Boot {
  game: { id: number; key: string; name: string; engine: string };
  user: { id: number; username: string };
  virtual: { root: string; webroot: string };
  base?: string;
  cheat?: boolean;
  apiBase: string;
  files: { name: string; version: number; data?: string }[];
  tombstones?: { name: string; version: number }[];
  storage?: StorageBootEntry[];
  storageLimits?: { maxEntries?: number; maxTotalBytes?: number; maxValueBytes?: number };
  storageUsage?: { count?: number; bytes?: number };
  prefs?: Record<string, any>;
  prefsVersion?: number;
  globalPrefs?: Record<string, any>;
  globalPrefsVersion?: number;
  gamePrefs?: Record<string, any>;
  availability?: { from?: number; until?: number };
  managerUrl: string;
  maxSaveBytes: number;
  savesDisabled?: boolean;
  runtimeVersion?: string;
  gameUpdatedAt?: number;
}

export interface RmoRuntimeMetrics {
  version: string;
  bootMs: number;
  pageLoadMs: number | null;
  fps: number;
  saveFiles: number;
  syncState: SyncSnapshot["state"];
  pendingFiles: number;
  pendingBytes: number;
  pendingNames: string[];
  conflictCount: number;
  lastSyncedAt: number;
  diagnosticsPending: number;
  heapUsed: number | null;
  vfs: ReturnType<VirtualFS["memoryStats"]>;
}

export interface RmoRuntimeApi {
  version: string;
  boot: Boot;
  vfs: VirtualFS;
  fs: any;
  syncer: Syncer;
  storageSyncer: StorageSyncer;
  prefs: PrefsStore;
  diagnostics: DiagnosticsReporter;
  Buffer: typeof Buffer;
  quit: () => void;
  flush: (ms?: number) => Promise<boolean>;
  status: () => SyncSnapshot;
  metrics: () => RmoRuntimeMetrics;
  utf8Decode: (b: Uint8Array) => string;
  utf8Encode: (s: string) => Uint8Array;
  clearAssetCache: () => Promise<boolean>;
}

declare global {
  interface Window {
    __RMO_BOOT__: Boot;
    __RMO__?: RmoRuntimeApi;
    __rmoDiscarding?: boolean;
    require: any;
    process: any;
    nw: any;
  }
}

function installRecoveryStartGate(ready: Promise<void>) {
  if (typeof window === "undefined" || typeof document === "undefined") return;
  let recovered = false;
  const queue: Array<() => void> = [];
  const run = (fn: () => void) => {
    try {
      fn();
    } catch (err) {
      // Surface listener errors asynchronously like normal event dispatch would.
      setTimeout(() => {
        throw err;
      }, 0);
    }
  };
  const defer = (fn: () => void) => {
    if (recovered) run(fn);
    else queue.push(fn);
  };
  const flush = () => {
    if (recovered) return;
    recovered = true;
    for (const fn of queue.splice(0)) run(fn);
  };
  ready.then(flush, flush);

  const wrapAddEventListener = (target: any, types: string[]) => {
    try {
      const orig = target && target.addEventListener;
      if (typeof orig !== "function") return;
      const watched = new Set(types);
      const wrapped = function (this: any, type: string, listener: any, options?: any) {
        if (!recovered && watched.has(type) && typeof listener === "function") {
          const proxy = function (this: any, ev?: Event) {
            defer(() => listener.call(this, ev));
          };
          return orig.call(target, type, proxy, options);
        }
        return orig.call(target, type, listener, options);
      };
      target.addEventListener = wrapped;
    } catch {
      /* ignore */
    }
  };
  wrapAddEventListener(window, ["load", "pageshow"]);
  wrapAddEventListener(document, ["DOMContentLoaded", "readystatechange"]);

  try {
    const proto = Object.getPrototypeOf(window);
    const desc =
      Object.getOwnPropertyDescriptor(window, "onload") ||
      (proto && Object.getOwnPropertyDescriptor(proto, "onload")) ||
      (typeof Window !== "undefined" && Object.getOwnPropertyDescriptor(Window.prototype, "onload"));
    if (desc && typeof desc.set === "function") {
      let pending: any = null;
      Object.defineProperty(window, "onload", {
        configurable: true,
        enumerable: true,
        get() {
          return pending;
        },
        set(fn: any) {
          pending = fn;
          if (typeof fn !== "function") {
            desc.set!.call(window, fn);
            return;
          }
          if (recovered) {
            desc.set!.call(window, fn);
            return;
          }
          desc.set!.call(window, function (this: any, ev?: Event) {
            defer(() => fn.call(this, ev));
          });
        },
      });
    }
  } catch {
    /* ignore */
  }
}

(function bootstrap() {
  if (window.__RMO__) return;
  const startedAt = typeof performance !== "undefined" ? performance.now() : Date.now();
  const inferRouteFromScript = (): { key: string; base: string } | null => {
    try {
      const current = document.currentScript as HTMLScriptElement | null;
      const raw = current && current.src;
      if (!raw) return null;
      const pathname = new URL(raw, location.href).pathname;
      const suffix = "/_rmo/runtime.js";
      if (!pathname.endsWith(suffix)) return null;
      const base = pathname.slice(0, -suffix.length);
      if (!base || base === "/") return null;
      const key = base.slice(base.lastIndexOf("/") + 1);
      if (!key || !base.endsWith("/" + key)) return null;
      return { key, base };
    } catch {
      return null;
    }
  };
  const boot = window.__RMO_BOOT__;
  if (!boot || !boot.game || !boot.virtual) {
    // Child windows (cheat popout / map windows, FOSSIL frames, ...) only get
    // runtime.js injected into their static HTML. Share the NW.js compatibility
    // shims of the game window so fs/nw/process point at the same virtual FS.
    // Check both window.opener (popups) and window.parent (same-origin iframes).
    const source = findRuntimeParentWindow(window as any);
    const shared = source ? installShimsFromParentWindow(window as any, source) : false;
    if (!shared && typeof (window as any).__RMO__ === "undefined") {
      const inferred = inferRouteFromScript();
      if (inferred) {
        installStorageScope(inferred.key, inferred.base);
        installAssetUrlRewrite({ base: inferred.base });
      }
    }
    return;
  }

  installStorageScope(boot.game.key, boot.base, boot.user?.id);
  const assetBase = (boot.base || "").replace(/\/+$/, "");
  const assetVersion = assetCacheVersion(boot.gameUpdatedAt);
  installAssetUrlRewrite({ base: assetBase, version: assetVersion });
  installImageCache(window);
  installMapPrefetch(window);
  const assetCache = installGameAssetCache({
    base: assetBase,
    runtimeVersion: boot.runtimeVersion || "",
    gameUpdatedAt: boot.gameUpdatedAt || 0,
  });

  if (boot.savesDisabled) {
    const showBanner = () => {
      if (!document.body || document.getElementById("rmo-saves-disabled-banner")) return;
      const banner = document.createElement("div");
      banner.id = "rmo-saves-disabled-banner";
      banner.setAttribute("role", "status");
      const zh = (navigator.language || "").toLowerCase().startsWith("zh");
      banner.textContent = zh ? "存档已被管理员禁用" : "Saving is disabled by the administrator";
      Object.assign(banner.style, {
        position: "fixed",
        top: "8px",
        left: "50%",
        transform: "translateX(-50%)",
        zIndex: "2147483646",
        pointerEvents: "none",
        padding: "4px 10px",
        borderRadius: "6px",
        background: "rgba(127, 29, 29, 0.92)",
        color: "#fff",
        fontSize: "12px",
        fontFamily: "system-ui, sans-serif",
      } as CSSStyleDeclaration);
      document.body.appendChild(banner);
    };
    if (document.body) showBanner();
    else document.addEventListener("DOMContentLoaded", showBanner, { once: true });
  }

  // ---------- initial files from the server snapshot ----------
  // Keep inline save payloads as base64 and let VirtualFS decode them on first
  // read, so boot does not synchronously decode every save file up front.
  const initial = (boot.files || []).map((f) => ({
    name: f.name,
    version: f.version,
    data: typeof f.data === "string" && f.data ? f.data : undefined,
  }));

  // ---------- read-only access to original game assets for fake fs ----------
  const assetLoader = (rel: string, scope?: AssetScope): Uint8Array | null => {
    try {
      const encoded = rel.split("/").map(encodeURIComponent).join("/");
      const url =
        scope === "root"
          ? boot.apiBase + "/assets?root=1&raw=1&path=" + encodeURIComponent(rel)
          : assetBase + "/" + encoded;
      const res = syncXhrRequest(url, { binary: true });
      if (res.status >= 200 && res.status < 300 && res.bytes) return res.bytes;
    } catch {
      /* missing asset or blocked sync XHR */
    }
    return null;
  };

  const assetDirLoader = (rel: string, scope?: AssetScope) => {
    try {
      const url =
        boot.apiBase +
        "/assets?dir=" +
        encodeURIComponent(rel) +
        (scope === "root" ? "&root=1" : "");
      const xhr = new XMLHttpRequest();
      xhr.open("GET", url, false);
      xhr.send();
      if (xhr.status >= 200 && xhr.status < 300 && xhr.responseText) {
        const data = JSON.parse(xhr.responseText);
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

  const assetMetaLoader = (rel: string, scope?: AssetScope): AssetMeta | null => {
    try {
      const url =
        boot.apiBase +
        "/assets?path=" +
        encodeURIComponent(rel) +
        (scope === "root" ? "&root=1" : "");
      const xhr = new XMLHttpRequest();
      xhr.open("GET", url, false);
      xhr.send();
      if (xhr.status >= 200 && xhr.status < 300 && xhr.responseText) {
        const data = JSON.parse(xhr.responseText);
        if (data && data.exists) {
          return { exists: true, dir: !!data.dir, size: Number(data.size) || 0 };
        }
      }
    } catch {
      /* metadata lookup unavailable */
    }
    return null;
  };

  let syncerRef: Syncer | null = null;
  const failedSaveLoads = new Set<string>();
  const saveLoader = (name: string) => {
    if (failedSaveLoads.has(name)) return null;
    try {
      const res = syncXhrRequest(boot.apiBase + "/files/" + encodeURIComponent(name), { binary: true });
      if (res.status >= 200 && res.status < 300 && res.bytes) {
        const v = Number(res.versionHeader);
        return { bytes: res.bytes, version: Number.isFinite(v) && v > 0 ? v : null };
      }
      if (res.status === 401) {
        failedSaveLoads.add(name);
        syncerRef?.markAuthExpired();
      } else if (res.status >= 400 && res.status < 500 && res.status !== 408 && res.status !== 429) {
        // Permanent missing/denied saves should not block the game on every read.
        failedSaveLoads.add(name);
      }
    } catch {
      /* missing or blocked */
    }
    return null;
  };
  const vfs = new VirtualFS(boot.virtual.root, boot.virtual.webroot, initial, assetLoader, assetDirLoader, saveLoader, assetMetaLoader);
  // Warm common asset directory listings asynchronously so later fs.readdir /
  // stat calls do not need a blocking synchronous XHR. Wait for the load event
  // and browser idle time so warming does not compete with first-screen assets.
  const warmAssets = () => {
    try {
      const wantedDirs = ["", "data", "js", "js/plugins", "img", "img/system", "audio"];
      const listings: Record<string, AssetDirEntry[]> = {};
      const dirJobs = wantedDirs.map((dir) =>
        fetch(boot.apiBase + "/assets?dir=" + encodeURIComponent(dir), {
          credentials: "same-origin",
        })
          .then((res) => (res.status === 204 || res.status === 404 ? null : res.ok ? res.json() : null))
          .then((data) => {
            if (data && Array.isArray(data.entries)) {
              const entries = data.entries
                .filter((e: any) => e && typeof e.name === "string")
                .map((e: any) => ({ name: e.name, dir: !!e.dir }));
              vfs.seedAssetDir(dir, entries);
              listings[dir] = entries;
            }
          })
          .catch(() => {})
      );
      void Promise.all(dirJobs).then(() => {
        const paths = planAssetPrefetch(listings, 80);
        if (!paths.length) return;
        void prefetchAssetCache({
          base: assetBase,
          paths,
          fetchFn: fetch,
          seed: (rel, bytes) => {
            // Asset cache is keyed relative to the game webroot.
            vfs.seedAsset(rel, bytes);
          },
          concurrency: 4,
          maxTotalBytes: 12 * 1024 * 1024,
          maxFileBytes: 4 * 1024 * 1024,
        }).catch(() => {});
      });
    } catch {
      /* ignore */
    }
  };
  try {
    const scheduleWarm = () => {
      const titleStarted = () => {
        try {
          const sm: any = (window as any).SceneManager;
          const scene = sm && sm._scene;
          if (!scene || scene.constructor?.name !== "Scene_Title") return false;
          if (typeof scene.isStarted === "function") return !!scene.isStarted();
          return !!(sm.isCurrentSceneStarted && sm.isCurrentSceneStarted());
        } catch {
          return false;
        }
      };
      const startIdleWarm = () => {
        try {
          const ric = (window as any).requestIdleCallback;
          if (typeof ric === "function") ric(() => warmAssets(), { timeout: 2000 });
          else window.setTimeout(warmAssets, 300);
        } catch {
          window.setTimeout(warmAssets, 300);
        }
      };
      // Wait until the title scene has actually started before warming extra
      // files so the prefetch does not compete with first-screen/resource loads.
      let attempts = 0;
      const waitTitle = () => {
        if (titleStarted() || attempts++ >= 30) {
          startIdleWarm();
          return;
        }
        window.setTimeout(waitTitle, 500);
      };
      try {
        waitTitle();
      } catch {
        startIdleWarm();
      }
    };
    if (document.readyState === "complete") scheduleWarm();
    else window.addEventListener("load", scheduleWarm, { once: true });
  } catch {
    /* ignore */
  }
  const syncer = new Syncer(boot, vfs, initial, boot.tombstones || []);
  syncerRef = syncer;
  const storageSyncer = new StorageSyncer(boot);
  vfs.onLocalChange = (name) => syncer.markDirty(name);
  vfs.onSaveLoaded = (name, bytes, version) => syncer.setLoadedFromServer(name, bytes, version);

  // ---------- diagnostics ----------
  const diagnostics = new DiagnosticsReporter(boot.apiBase);
  const reportEvent = (level: "error" | "warn" | "info", message: string) => {
    diagnostics.report(level, message);
  };
  const warn = (message: string) => {
    console.warn("[RMO] " + message);
    reportEvent("warn", message);
  };
  vfs.onWarn = (message) => warn(message);
  syncer.onWarn = warn;
  const fpsMeter = new FpsMeter();
  let fpsSampling = false;
  let fpsSampledAt = 0;
  const sampleFpsOnDemand = () => {
    if (fpsSampling) return;
    const now = typeof performance !== "undefined" ? performance.now() : Date.now();
    if (now - fpsSampledAt < 5000) return;
    try {
      if (document.hidden) return;
      const raf = (window as any).requestAnimationFrame;
      if (typeof raf !== "function") return;
      fpsSampling = true;
      fpsMeter.reset();
      const started = now;
      let safety = 0;
      const loop = () => {
        const t = typeof performance !== "undefined" ? performance.now() : Date.now();
        if (document.hidden || t - started >= 1100) {
          fpsMeter.tick(t);
          fpsSampling = false;
          fpsSampledAt = t;
          if (safety) window.clearTimeout(safety);
          return;
        }
        fpsMeter.tick(t);
        raf(loop);
      };
      // rAF stops while a tab is hidden; make sure sampling can restart later.
      safety = window.setTimeout(() => {
        fpsSampling = false;
        fpsSampledAt = typeof performance !== "undefined" ? performance.now() : Date.now();
      }, 2000);
      raf(loop);
    } catch {
      fpsSampling = false;
    }
  };
  let pageLoadMs: number | null = null;
  try {
    window.addEventListener("load", () => {
      try {
        pageLoadMs =
          typeof performance !== "undefined" ? Math.round(performance.now() * 10) / 10 : Math.round((Date.now() - startedAt) * 10) / 10;
      } catch {
        /* ignore */
      }
    });
    window.addEventListener("pagehide", () => diagnostics.flushBeacon());
  } catch {
    /* ignore */
  }
  try {
    installConsoleCapture(diagnostics, console);
  } catch {
    /* ignore */
  }

  const fsModule = createFS(vfs, warn);

  // ---------- NW.js / Node compatibility layer ----------
  let ui: RuntimeUI | null = null;
  let fullscreen: FullscreenController | null = null;
  const nativeClose = window.close ? window.close.bind(window) : null;
  let quitting = false;
  const quit = () => {
    if (quitting) return;
    quitting = true;
    fullscreen?.markLeaving();
    void (async () => {
      // Give pending saves and plugin storage a short window to reach the
      // server; the journal keeps anything that still has not been acknowledged.
      await Promise.all([syncer.waitIdle(2000), storageSyncer.flush(1800)]);
      vfs.clearScratch();
      try {
        nativeClose?.();
      } catch {
        /* ignore */
      }
      setTimeout(() => {
        try {
          window.location.href = boot.managerUrl || "/";
        } catch {
          /* ignore */
        }
      }, 450);
    })();
  };

  installShims(boot, fsModule, { quit, warn });

  try {
    window.close = quit as any;
  } catch {
    /* ignore */
  }

  // ---------- sync status UI ----------
  ui = new RuntimeUI(syncer, boot.managerUrl || "/");
  syncer.subscribe((snap: SyncSnapshot) => ui?.update(snap));
  installAudioUnlock(window, document, () => ui);
  installAndroidAudioExtensionFix(window, document);

  // ---------- plugin localStorage / IndexedDB cloud sync ----------
  storageSyncer.onWarn = (message) => {
    warn(message);
    ui?.notify(message);
  };
  storageSyncer.onConflict = ({ key, local, server }) => {
    const label = key.startsWith("ls:") ? key.slice(3) : key;
    const short = (v: string | null) => (v === null ? t("<deleted>") : v.length > 120 ? v.slice(0, 120) + "…" : v);
    if (!ui) return Promise.resolve(false);
    return ui.confirmChoice(
      t("Plugin storage conflict"),
      t('Plugin storage key "{label}" changed in the cloud.\n\nLocal: {local}\nCloud: {cloud}', {
        label,
        local: short(local),
        cloud: short(server.deleted ? null : server.value),
      }),
      t("Overwrite cloud with local"),
      t("Use cloud version"),
      true
    );
  };

  // ---------- per-game cloud runtime preferences ----------
  const prefsStore = new PrefsStore(
    boot.apiBase,
    boot.prefs,
    boot.prefsVersion || 0,
    boot.globalPrefs,
    boot.globalPrefsVersion || 0,
    boot.gamePrefs
  );
  const fsCtl = new FullscreenController({
    doc: document,
    win: window,
    ignoreEvent: (ev) => ui.isFullscreenControlEvent(ev),
  });
  fullscreen = fsCtl;
  ui.onFullscreenToggle = () => {
    void fsCtl.toggle();
  };
  fsCtl.onStateChange = (full, available) => ui?.setFullscreenState(full, available);
  fsCtl.onWantChange = (want) => prefsStore.update({ autoFullscreen: want });
  const nativeGamepads = claimNativeGamepads(typeof navigator !== "undefined" ? navigator : null);
  const gamepad = new GamepadController(nativeGamepads);
  let prefsPanel: PrefsPanel | null = null;
  let prefsLauncher: PrefsLauncher | null = null;
  let requestCheatLoad = () => {};
  let openCheatFromPanel = () => {};
  let lastGamepadCount = 0;
  gamepad.onGamepadChange = (count) => {
    if (count > lastGamepadCount) ui?.notify(t("Gamepad connected"));
    else if (count < lastGamepadCount) ui?.notify(t("Gamepad disconnected"));
    lastGamepadCount = count;
  };
  const applyPrefs = (prefs: RuntimePrefs) => {
    try {
      ui?.touch.applyLayout(prefs.layout === "left" ? "left" : "default");
      ui?.touch.applyScale(prefs.touchScale || "medium");
      ui?.touch.applyOpacity(prefs.touchOpacity || "normal");
      ui?.touch.applyPadMode(prefs.touchPadMode === "joystick" ? "joystick" : "buttons");
      ui?.touch.applyFastMode(prefs.touchFastMode === "hold" ? "hold" : "toggle");
      ui?.touch.applyJoystickDeadzone(prefs.touchJoystickDeadzone);
      ui?.touch.applyJoystickSensitivity(prefs.touchJoystickSensitivity);
      ui?.touch.applyJoystickCenter(prefs.touchJoystickCenter);
      ui?.touch.applyDpadDiagonal(!!prefs.touchDpadDiagonal);
      applyPixelatedRendering(document, !!prefs.pixelated);
      ui?.touch.applyVibration(prefs.touchVibration !== false);
      ui?.touch.applyButtonSizes(prefs.buttonSizes);
      ui?.touch.applyExtraKeys(prefs.extraKeys || []);
      ui?.touch.applyShowDebug(!!prefs.showDebugKeys);
      ui?.touch.applyOffsets(prefs.touchPadOffset, prefs.touchActionsOffset);
      ui?.setStatusVisible(!prefs.hideStatus);
      ui?.touch.applyKeyMap(prefs.keys);
      ui?.touch.applyPreference(prefs.touch || "auto");
    } catch {
      /* touch pad unavailable */
    }
    fsCtl.setWanted(prefs.autoFullscreen !== false);
    const showGear = !prefs.hideGear;
    prefsPanel?.setGearVisible(showGear);
    if (prefsLauncher) {
      prefsLauncher.gear.classList.toggle("hidden-gear", !showGear);
      prefsLauncher.gear.tabIndex = showGear ? 0 : -1;
      prefsLauncher.gear.setAttribute("aria-hidden", showGear ? "false" : "true");
    }
    gamepad.setKeyMap(prefs.keys, prefs.gamepadKeys);
    gamepad.setDeadzone(prefs.gamepadDeadzone || "medium");
    gamepad.setVibration(prefs.gamepadVibration !== false);
    gamepad.setEnabled(prefs.gamepad !== false);
    prefsPanel?.setTouchVisible(!!ui?.touch.isShown);
  };
  const formatStorageSize = (bytes: number): string => {
    const n = Number(bytes) || 0;
    if (n >= 1 << 20) {
      const mb = n / (1 << 20);
      return (Number.isInteger(mb) ? mb.toFixed(0) : mb.toFixed(1)) + " MB";
    }
    if (n >= 1024) return Math.max(1, Math.round(n / 1024)) + " KB";
    return n + " B";
  };
  const formatStateText = (state: string): string => {
    if (state === "synced") return t("Synced");
    if (state === "syncing") return t("Syncing");
    if (state === "error") return t("Sync error");
    if (state === "conflict") return t("Conflict");
    if (state === "auth") return t("Session expired");
    if (state === "paused") return t("Paused");
    return state;
  };
  const initPrefsPanel = (openImmediately = false) => {
    // Opening/initializing the settings panel is also the point where the
    // bundled cheat FAB may be needed; load the cheat bundle on demand.
    if (boot.cheat) requestCheatLoad();
    if (prefsLauncher) {
      const launcher = prefsLauncher;
      prefsLauncher = null;
      launcher.remove();
    }
    if (prefsPanel) {
      if (openImmediately) prefsPanel.openPanel();
      return;
    }
    prefsPanel = new PrefsPanel(
      prefsStore,
      applyPrefs,
      {
        onSyncNow: () => syncer.syncNow(),
        confirm: (title, message, confirmLabel, cancelLabel, danger) =>
          ui ? ui.confirmChoice(title, message, confirmLabel, cancelLabel, danger) : Promise.resolve(window.confirm(message)),
        notify: (message) => ui?.notify(message),
        onOpenCheat: () => openCheatFromPanel(),
        onToggleFullscreen: () => fsCtl.toggle(),
        onReturnToManager: () => quit(),
        onEditTouchLayout: () => {
          ui?.touch.beginEdit();
          ui?.notify(t("Drag the D-pad/action groups to reposition, then tap Done"));
        },
        onClearPluginStorage: () => {
          void storageSyncer.clearAll().then(
            () => ui?.notify(t("Plugin storage cleared")),
            () => ui?.notify(t("Failed to clear plugin storage"))
          );
        },
        onClearAssetCache: () => {
          void assetCache.clear().then(
            (ok) => ui?.notify(ok ? t("Browser asset cache cleared") : t("Failed to clear browser asset cache")),
            () => ui?.notify(t("Failed to clear browser asset cache"))
          );
        },
        onToggleSyncPause: () => {
          syncer.setPaused(!syncer.isPaused());
        },
        isSyncPaused: () => syncer.isPaused(),
        onCancelPendingFile: (name) => {
          syncer.cancelPending(name);
        },
        getDiagnostics: () => {
          const api = window.__RMO__;
          const metrics = api ? api.metrics() : {};
          const nav: any = typeof navigator !== "undefined" ? navigator : null;
          const scr = typeof screen !== "undefined" ? screen : null;
          return formatRuntimeDiagnostics(metrics, {
            userAgent: nav && nav.userAgent,
            language: nav && (nav.language || (nav.languages && nav.languages[0])),
            deviceMemory: nav && typeof nav.deviceMemory === "number" ? nav.deviceMemory : null,
            hardwareConcurrency: nav && typeof nav.hardwareConcurrency === "number" ? nav.hardwareConcurrency : null,
            screen: scr ? `${scr.width}x${scr.height}` : null,
          } as any);
        },
        getStatus: () => {
          const snap = syncer.snapshot();
          let syncText = formatStateText(snap.state);
          if (snap.pending > 0) {
            const names = snap.pendingNames.slice(0, 5).join(", ");
            const more = snap.pendingNames.length > 5 ? ` +${snap.pendingNames.length - 5}` : "";
            syncText += ` · ${snap.pending} (${names}${more})`;
          }
          if (snap.state === "synced" && snap.lastSyncedAt > 0) {
            try {
              syncText += ` · ${new Date(snap.lastSyncedAt).toLocaleTimeString()}`;
            } catch {
              /* ignore */
            }
          }
          if (snap.state === "error" && snap.message) syncText += ` · ${snap.message}`;
          const st = storageSyncer.status();
          let storageText = st.lastError
            ? t("Sync error") + ` (${st.lastError})`
            : st.lastSyncedAt > 0
              ? t("Synced") + ` · ${new Date(st.lastSyncedAt).toLocaleTimeString()}`
              : t("No changes yet");
          storageText += ` · ${st.entries}/${st.maxEntries} ${t("entries")} · ${formatStorageSize(st.bytes)} / ${formatStorageSize(st.maxTotalBytes)}`;
          if (st.lastWarning) storageText += ` · ${st.lastWarning}`;
          const gp = gamepad.getStatus();
          const gpText = !gp.enabled
            ? t("Disabled")
            : gp.connected.length
              ? gp.connected
                  .map(
                    (p) => `${p.id || "Gamepad"}${p.battery !== null ? ` · ${Math.round(p.battery * 100)}%${p.charging ? "⚡" : ""}` : ""}`
                  )
                  .join("; ")
              : t("None");
          return { sync: syncText, storage: storageText, gamepads: gpText, pendingFiles: snap.pendingNames.slice(0, 20) };
        },
      },
      ui.root
    );
    applyPrefs(prefsStore.prefs);
    if (openImmediately) prefsPanel.openPanel();
  };
  // Build the full settings panel (modal DOM, cheat button, status polling)
  // only when the player opens it, or once the cheat UI needs its FAB. Until
  // then only the lightweight gear launcher is present.
  prefsLauncher = createPrefsLauncher(ui.root, () => initPrefsPanel(true));
  prefsLauncher.gear.classList.toggle("hidden-gear", !!prefsStore.prefs.hideGear);
  prefsLauncher.gear.tabIndex = prefsStore.prefs.hideGear ? -1 : 0;
  prefsLauncher.gear.setAttribute("aria-hidden", prefsStore.prefs.hideGear ? "true" : "false");
  ui.touch.onToggle = (visible) => {
    prefsStore.update({ touch: visible ? "on" : "off" });
    prefsPanel?.setTouchVisible(visible);
  };
  ui.touch.onOffsetsChange = (pad, actions) => {
    prefsStore.update({ touchPadOffset: pad, touchActionsOffset: actions });
    // Only apply the dragged offsets; re-running full applyPrefs would
    // re-evaluate the touch visibility preference and hide the edit toolbar.
    ui?.touch.applyOffsets(pad, actions);
  };
  applyPrefs(prefsStore.prefs);
  prefsStore.subscribe((prefs) => applyPrefs(prefs));

  // ---------- start recovery + sync ----------
  syncer.start();
  // Warm deferred cloud saves asynchronously while the title screen is idle so
  // the first in-game load menu does not hit a blocking synchronous XHR.
  const scheduleSaveWarm = () => {
    const names = (boot.files || []).filter((f) => !f.data).map((f) => f.name);
    if (!names.length || typeof fetch !== "function") return;
    const run = () => {
      void syncer
        .whenRecovered(3000)
        .then(() =>
          prefetchLazySaves({
            apiBase: boot.apiBase,
            names,
            fetchFn: fetch,
            language: runtimeAcceptLanguage(),
            isPending: (name) => vfs.isLazySave(name),
            store: (name, bytes, version) => vfs.seedLazySave(name, bytes, version),
            onAuthExpired: () => syncer.markAuthExpired(),
            concurrency: 2,
            maxFiles: 20,
            maxTotalBytes: 16 * 1024 * 1024,
          })
        )
        .catch(() => {});
    };
    try {
      window.setTimeout(() => {
        const ric = (window as any).requestIdleCallback;
        if (typeof ric === "function") ric(() => run(), { timeout: 4000 });
        else run();
      }, 1500);
    } catch {
      /* ignore */
    }
  };
  try {
    if (document.readyState === "complete") scheduleSaveWarm();
    else window.addEventListener("load", scheduleSaveWarm, { once: true });
  } catch {
    /* ignore */
  }
  // MV/MZ start on window.onload / DOMContentLoaded. Delay those handlers until
  // the IndexedDB save journal has been recovered so the game never observes a
  // stale cloud save before pending local changes are applied.
  installRecoveryStartGate(syncer.whenRecovered(3000));
  syncer.onAutoMerged = (name) => {
    ui?.notify(t("Auto-merged cloud and local changes: ") + name);
  };
  syncer.onRemoteFilesChanged = (names) => {
    try {
      const dm: any = (window as any).DataManager;
      if (dm && typeof dm.loadGlobalInfo === "function") dm.loadGlobalInfo();
    } catch {
      /* ignore */
    }
    try {
      const sm: any = (window as any).SceneManager;
      const scene = sm && typeof sm.scene === "function" ? sm.scene() : null;
      const sceneName = scene && scene.constructor ? String(scene.constructor.name || "") : "";
      if (sceneName === "Scene_Load" || sceneName === "Scene_Save") {
        if (typeof scene.refresh === "function") scene.refresh();
      }
    } catch {
      /* ignore */
    }
    try {
      window.dispatchEvent(new CustomEvent("rmo:remote-files-changed", { detail: { names } }));
    } catch {
      /* ignore */
    }
    const shown = names.slice(0, 3).join(", ") + (names.length > 3 ? ` +${names.length - 3}` : "");
    ui?.notify(t("Cloud saves updated: ") + shown);
  };

  // Pull save changes made on other devices/pages when the game regains focus.
  let lastRemotePull = 0;
  const pullRemote = () => {
    const now = Date.now();
    if (now - lastRemotePull < 10000) return;
    lastRemotePull = now;
    void syncer.pullRemote();
  };
  window.addEventListener("focus", pullRemote);
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") pullRemote();
  });

  try {
    storageSyncer.start();
  } catch {
    /* plugin storage sync is best-effort */
  }

  // ---------- playtime heartbeat (active visible time only) ----------
  let hiddenSince = 0;
  let pendingHiddenSeconds = 0;
  let lastActivityAt = Date.now();
  let idleSince = 0;
  const idleThresholdMs = 120000;
  const availability = boot.availability;
  let gameClosedShown = false;
  const showGameClosed = (windowText?: string) => {
    if (gameClosedShown) return;
    gameClosedShown = true;
    const fmt = (ts: number) => new Date(ts * 1000).toLocaleString();
    let range = windowText || "";
    if (!range) {
      const from = Number(availability?.from) || 0;
      const until = Number(availability?.until) || 0;
      if (from && until) range = t("Available: {from} – {to}", { from: fmt(from), to: fmt(until) });
      else if (from) range = t("Available from: {time}", { time: fmt(from) });
      else if (until) range = t("Available until: {time}", { time: fmt(until) });
    }
    ui?.showGameClosed(range, boot.managerUrl || "/");
  };
  if (availability?.until) {
    const ms = Number(availability.until) * 1000 - Date.now();
    if (ms <= 0) showGameClosed();
    else setTimeout(() => showGameClosed(), Math.min(2147483647, ms + 500));
  }

  const heartbeat = () => {
    try {
      if (document.visibilityState === "hidden") return;
      if (Date.now() - lastActivityAt > idleThresholdMs) {
        if (idleSince === 0) {
          idleSince = Date.now();
          heartbeatBeacon();
        }
        return;
      }
      if (idleSince > 0) {
        pendingHiddenSeconds += Math.max(0, Math.round((Date.now() - idleSince) / 1000));
        idleSince = 0;
      }
      const gap = Math.max(0, Math.round(pendingHiddenSeconds));
      pendingHiddenSeconds = 0;
      void fetch(boot.apiBase + "/heartbeat", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(gap > 0 ? { hidden_seconds: gap } : {}),
        keepalive: true,
      })
        .then(async (res) => {
          if (res.status === 403) {
            try {
              const data = await res.json();
              if (data?.code === "game_closed") showGameClosed(data.window_text);
            } catch {
              /* ignore */
            }
          }
          if (!res.ok && gap > 0) pendingHiddenSeconds += gap;
        })
        .catch(() => {
          if (gap > 0) pendingHiddenSeconds += gap;
        });
    } catch {
      /* ignore */
    }
  };
  const heartbeatBeacon = () => {
    try {
      if (typeof navigator.sendBeacon !== "function") return;
      const blob = new Blob(["{}"], { type: "application/json" });
      navigator.sendBeacon(boot.apiBase + "/heartbeat", blob);
    } catch {
      /* ignore */
    }
  };
  let lastActivityStamp = -Infinity;
  const onUserActivity = (ev?: Event) => {
    // pointermove can fire well over 60Hz; skip timestamp work for events
    // within the same second (event timestamps share a monotonic clock).
    const stamp = ev && typeof ev.timeStamp === "number" && ev.timeStamp > 0 ? ev.timeStamp : 0;
    if (stamp > 0 && stamp - lastActivityStamp < 1000) return;
    if (stamp > 0) lastActivityStamp = stamp;
    const now = Date.now();
    lastActivityAt = now;
    if (idleSince > 0 && document.visibilityState !== "hidden") {
      pendingHiddenSeconds += Math.max(0, Math.round((now - idleSince) / 1000));
      idleSince = 0;
      heartbeat();
    }
  };
  try {
    window.addEventListener("pointerdown", onUserActivity, { capture: true, passive: true } as any);
    window.addEventListener("pointermove", onUserActivity, { capture: true, passive: true } as any);
    window.addEventListener("keydown", onUserActivity, true);
    window.addEventListener("touchstart", onUserActivity, { capture: true, passive: true } as any);
    window.addEventListener("wheel", onUserActivity, { capture: true, passive: true } as any);
  } catch {
    /* ignore */
  }
  heartbeat();
  window.setInterval(heartbeat, 30000);
  window.addEventListener("pagehide", () => {
    if (document.visibilityState !== "hidden") heartbeatBeacon();
  });
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") {
      if (hiddenSince > 0) {
        pendingHiddenSeconds += Math.max(0, Math.round((Date.now() - hiddenSince) / 1000));
        hiddenSince = 0;
      }
      heartbeat();
    } else {
      hiddenSince = Date.now();
      heartbeatBeacon();
    }
  });

  // ---------- Load bundled cheat UI on demand ----------
  let cheatLoadRequested = false;
  let startCheatWatcher: (() => void) | null = null;
  const loadCheat = () => {
    if (!boot.cheat || cheatLoadRequested) return;
    if ((window as any).__CHEAT_APPLIED__ || (window as any).__RPG_CHEAT_UI_PATCH_LOADING__) return;
    cheatLoadRequested = true;
    // Attach the input-propagation guard as soon as the plugin creates #app,
    // before its async setup module mounts the menu.
    try {
      installCheatInputGuard(document.getElementById("app"));
      if (!document.getElementById("app") && typeof MutationObserver !== "undefined") {
        const guardObserver = new MutationObserver(() => {
          if (installCheatInputGuard(document.getElementById("app"))) guardObserver.disconnect();
        });
        guardObserver.observe(document.documentElement || document, { childList: true, subtree: true });
      }
    } catch {
      /* ignore */
    }
    try {
      const s = document.createElement("script");
      s.type = "text/javascript";
      s.src = assetBase + "/cheat/init/import.js";
      s.async = false;
      s.onerror = () => {
        reportEvent("error", "Failed to load cheat UI entry: " + cheatDiagnostics(window));
        cheatLoadRequested = false;
      };
      (document.body || document.head || document.documentElement).appendChild(s);
      startCheatWatcher?.();
      window.setTimeout(() => {
        if (!(window as any).__CHEAT_APPLIED__) {
          reportEvent("warn", "cheat loader did not apply: " + cheatDiagnostics(window));
          cheatLoadRequested = false;
        }
      }, 2000);
    } catch (e: any) {
      cheatLoadRequested = false;
      reportEvent("error", "Failed to start cheat UI: " + (e && e.message ? e.message : String(e)));
    }
  };
  requestCheatLoad = loadCheat;

  const openCheatWhenReady = (attempt = 0) => {
    loadCheat();
    if (isCheatMenuReady(window as any)) {
      const ok = openCheatMenu(window as any);
      if (!ok) {
        reportEvent("warn", "cheat open failed: " + cheatDiagnostics(window));
        ui?.notify(t("Built-in cheat menu is unavailable; it may be disabled for this game."));
        return;
      }
      window.setTimeout(() => {
        if (!isCheatMenuOpen(window as any)) {
          reportEvent("warn", "cheat open requested but modal not visible: " + cheatDiagnostics(window));
        }
      }, 500);
      return;
    }
    if (attempt < 200) {
      window.setTimeout(() => openCheatWhenReady(attempt + 1), 100);
      return;
    }
    const diag = cheatDiagnostics(window);
    reportEvent("warn", "cheat open timed out waiting for cheat UI: " + diag);
    ui?.notify(t("Built-in cheat menu is unavailable; it may be disabled for this game."));
  };
  openCheatFromPanel = () => openCheatWhenReady(0);

  if (boot.cheat) {
    // ---------- Cheat UI shortcuts while an off-screen input keeps focus ----------
    // Handle Ctrl+C directly through the mounted cheat controller so it works
    // even when the game keeps focus elsewhere or the plugin shortcut config was
    // customized; skip editable fields so normal copy still works.
    let pendingCheatShortcut: number | null = null;
    const completeCheatShortcut = (attempt: number) => {
      if (!isCheatMenuReady(window as any)) {
        if (attempt < 200) {
          pendingCheatShortcut = window.setTimeout(() => {
            pendingCheatShortcut = null;
            completeCheatShortcut(attempt + 1);
          }, 100);
        } else {
          reportEvent("warn", "cheat shortcut timed out waiting for cheat UI: " + cheatDiagnostics(window));
        }
        return;
      }
      const ok = toggleCheatMenu(window as any);
      if (!ok) {
        reportEvent("warn", "cheat shortcut failed: " + cheatDiagnostics(window));
      } else {
        window.setTimeout(() => {
          if (!isCheatMenuOpen(window as any)) {
            reportEvent("warn", "cheat shortcut requested but modal not visible: " + cheatDiagnostics(window));
          }
        }, 500);
      }
    };
    window.addEventListener(
      "keydown",
      (ev) => {
        if (ev.repeat || !ev.ctrlKey || ev.altKey || ev.metaKey || ev.shiftKey) return;
        if (String(ev.key || "").toLowerCase() !== "c" && ev.keyCode !== 67) return;
        const t = ev.target as HTMLElement | null;
        if (t && (t.tagName === "INPUT" || t.tagName === "TEXTAREA" || t.tagName === "SELECT" || t.isContentEditable)) return;
        ev.preventDefault();
        ev.stopImmediatePropagation();
        // Load the bundle on first use; the loader sets __CHEAT_APPLIED__ before
        // its Vue app/controller has mounted, so queue the shortcut briefly.
        loadCheat();
        if (isCheatMenuReady(window as any)) {
          if (pendingCheatShortcut !== null) {
            window.clearTimeout(pendingCheatShortcut);
            pendingCheatShortcut = null;
          }
          completeCheatShortcut(50);
        } else if (pendingCheatShortcut === null) {
          completeCheatShortcut(0);
        }
      },
      true
    );
    // Some games / name-entry plugins keep focus on a visually hidden <input>.
    // The Cheat UI intentionally ignores shortcuts inside editable elements, so
    // modifier shortcuts would never reach it. Retarget those events to window
    // only when the focused field is effectively invisible.
    window.addEventListener("keydown", (ev) => {
      if (ev.target === window) return;
      if (!(window as any).__CHEAT_APPLIED__) return;
      if (!(ev.ctrlKey || ev.altKey || ev.metaKey || ev.keyCode === 123)) return;
      const t = ev.target as HTMLElement | null;
      if (!t || !t.tagName) return;
      const tag = t.tagName;
      if (tag !== "INPUT" && tag !== "TEXTAREA" && tag !== "SELECT" && !t.isContentEditable) return;
      const r = t.getBoundingClientRect();
      const cs = window.getComputedStyle(t);
      const hidden =
        cs.display === "none" ||
        cs.visibility === "hidden" ||
        Number(cs.opacity) === 0 ||
        r.width <= 2 ||
        r.height <= 2 ||
        r.right <= 0 ||
        r.bottom <= 0 ||
        r.left >= window.innerWidth ||
        r.top >= window.innerHeight;
      if (!hidden) return;
      try {
        const copy = new KeyboardEvent(ev.type, {
          key: ev.key,
          code: ev.code,
          location: ev.location,
          ctrlKey: ev.ctrlKey,
          altKey: ev.altKey,
          shiftKey: ev.shiftKey,
          metaKey: ev.metaKey,
          repeat: ev.repeat,
          bubbles: true,
          cancelable: true,
        });
        if (copy.keyCode !== ev.keyCode) Object.defineProperty(copy, "keyCode", { get: () => ev.keyCode });
        if (copy.which !== ev.which) Object.defineProperty(copy, "which", { get: () => ev.which });
        window.dispatchEvent(copy);
      } catch {
        /* ignore */
      }
    });

    // ---------- Keep game mouse/touch input working while Cheat UI is closed ----------
    // The cheat plugin mounts a full-screen #app layer (max z-index). While its
    // window is closed that layer would swallow clicks aimed at the canvas, so
    // mark it idle (pointer-events: none) until a cheat modal/overlay is open.
    const cheatIdleStyle = document.createElement("style");
    cheatIdleStyle.id = "rmo-cheat-idle-style";
    cheatIdleStyle.textContent = `#app[data-rmo-cheat-idle="1"]{pointer-events:none !important;}`;
    (document.head || document.documentElement).appendChild(cheatIdleStyle);
    const CHEAT_OPEN_SELECTOR = "#cheat-modal, .cheat-window, .v-overlay--active, .v-menu__content, .v-dialog, .v-snackbar--active";
    let cheatReadySynced = false;
    let cheatVisibleApplied = false;
    let observerStarted = false;
    let pendingSync = false;
    const syncCheatIdle = (fromPoll: boolean) => {
      pendingSync = false;
      if (!(window as any).__CHEAT_APPLIED__) return;
      const app = document.getElementById("app");
      if (app) {
        installCheatInputGuard(app);
        const open = !!app.querySelector(CHEAT_OPEN_SELECTOR);
        if (open) {
          if (app.hasAttribute("data-rmo-cheat-idle")) app.removeAttribute("data-rmo-cheat-idle");
        } else if (app.getAttribute("data-rmo-cheat-idle") !== "1") {
          app.setAttribute("data-rmo-cheat-idle", "1");
        }
      }
      if (!fromPoll) return;
      // The Vue controller walk is too costly for DOM mutation bursts; only
      // probe it from the low-frequency poll until it becomes ready once.
      if (!cheatReadySynced && isCheatMenuReady(window as any)) cheatReadySynced = true;
      if (cheatReadySynced) {
        // The cheat FAB lives in the settings panel; build it only once the
        // cheat UI is actually ready instead of at boot.
        if (!prefsPanel) initPrefsPanel();
        if (!cheatVisibleApplied && prefsPanel) {
          cheatVisibleApplied = true;
          prefsPanel.setCheatVisible(true);
        }
      }
    };
    const scheduleCheatIdleSync = () => {
      if (pendingSync) return;
      pendingSync = true;
      try {
        const raf = (window as any).requestAnimationFrame;
        if (typeof raf === "function") raf(() => syncCheatIdle(false));
        else window.setTimeout(() => syncCheatIdle(false), 0);
      } catch {
        pendingSync = false;
      }
    };
    let cheatPollTimer: number | null = null;
    let cheatPollAttempts = 0;
    const queueCheatIdlePoll = (delay: number) => {
      if (cheatPollTimer !== null) window.clearTimeout(cheatPollTimer);
      cheatPollTimer = window.setTimeout(() => {
        cheatPollTimer = null;
        cheatIdlePoll();
      }, delay);
    };
    const cheatIdlePoll = () => {
      if (document.hidden) {
        queueCheatIdlePoll(3000);
        return;
      }
      syncCheatIdle(true);
      // Only watch the document once the cheat UI has actually applied; games
      // without the plugin (or with injection disabled) pay nothing.
      if ((window as any).__CHEAT_APPLIED__ && !observerStarted) {
        observerStarted = true;
        try {
          new MutationObserver(() => scheduleCheatIdleSync()).observe(document.documentElement, {
            childList: true,
            subtree: true,
          });
        } catch {
          /* ignore */
        }
      }
      if (!(window as any).__CHEAT_APPLIED__) {
        cheatPollAttempts++;
        // Probe quickly while the dynamic cheat bundle is loading, then back
        // off so a disabled/broken plugin does not keep a hot timer forever.
        queueCheatIdlePoll(cheatPollAttempts < 20 ? 500 : 5000);
      } else {
        cheatPollAttempts = 0;
        // Child mutations are handled by the observer; this slower timer only
        // catches attribute-only modal changes and hidden/visible transitions.
        queueCheatIdlePoll(1500);
      }
    };
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden && cheatPollTimer !== null) {
        window.clearTimeout(cheatPollTimer);
        cheatPollTimer = null;
        cheatIdlePoll();
      }
    });
    startCheatWatcher = () => cheatIdlePoll();
  }

  // ---------- error reporting ----------
  window.addEventListener("error", (ev) => {
    const msg = ev.message || "Script error";
    if (/ResizeObserver loop/i.test(msg)) return;
    const where = ev.filename ? ` @ ${ev.filename}:${ev.lineno || 0}` : "";
    reportEvent("error", msg + where);
  });
  window.addEventListener("unhandledrejection", (ev) => {
    const r: any = (ev as PromiseRejectionEvent).reason;
    reportEvent("error", "Unhandled rejection: " + (r && (r.stack || r.message) ? r.stack || r.message : String(r)));
  });

  // ---------- unload protection ----------
  window.addEventListener("beforeunload", (e) => {
    if (window.__rmoDiscarding) return;
    const snap = syncer.snapshot();
    if (snap.state !== "synced" && (snap.pending > 0 || snap.state === "syncing" || snap.state === "conflict")) {
      e.preventDefault();
      e.returnValue = "";
    }
  });
  window.addEventListener("online", () => {
    syncer.retryNow();
    pullRemote();
  });

  // ---------- expose API for debugging and tests ----------
  const runtimeVersion = boot.runtimeVersion || "1.0.0";
  const bootMs = (typeof performance !== "undefined" ? performance.now() : Date.now()) - startedAt;
  window.__RMO__ = {
    version: runtimeVersion,
    boot,
    vfs,
    fs: fsModule,
    syncer,
    storageSyncer,
    prefs: prefsStore,
    diagnostics,
    Buffer,
    quit,
    flush: (ms = 5000) => syncer.waitIdle(ms),
    status: () => syncer.snapshot(),
    metrics: () => {
      sampleFpsOnDemand();
      const snap = syncer.snapshot();
      const mem = (performance as any)?.memory;
      return {
        version: runtimeVersion,
        bootMs: Math.round(bootMs * 10) / 10,
        pageLoadMs,
        fps: fpsMeter.value,
        saveFiles: vfs.files.size,
        syncState: snap.state,
        pendingFiles: snap.pending,
        pendingBytes: snap.pendingBytes,
        pendingNames: snap.pendingNames,
        conflictCount: snap.conflictCount,
        lastSyncedAt: snap.lastSyncedAt,
        diagnosticsPending: diagnostics.pendingCount(),
        heapUsed: mem && typeof mem.usedJSHeapSize === "number" ? mem.usedJSHeapSize : null,
        vfs: vfs.memoryStats(),
      };
    },
    utf8Decode,
    utf8Encode,
    clearAssetCache: () => assetCache.clear(),
  };
})();
