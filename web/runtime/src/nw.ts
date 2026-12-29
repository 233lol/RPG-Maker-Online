import {
  NodeStringDecoder,
  SimpleEmitter,
  deepEqualValues,
  inspectValue,
  makeAssertModule,
  makeChildProcessModule,
  makeDgramModule,
  makeDiagnosticsChannel,
  makeReadlineInterface,
  makeReplModule,
  makeWasiModule,
  utilFormat,
} from "./nw_shims";
import { lazyStub, rewriteModuleTokens } from "./nw_module_rewrite";
import {
  RMO_WORKER_ERROR,
  RMO_WORKER_EXIT,
  RMO_WORKER_INIT,
  RMO_WORKER_MESSAGE,
  RMO_WORKER_ONLINE,
  RMO_WORKER_POST,
  RMO_WORKER_SAVE,
  RMO_WORKER_TERMINATE,
  RMO_WORKER_WARN,
  workerDependencySpecifiers,
  workerParallelBlocker,
} from "./worker_protocol";
import { Buffer } from "buffer";
import pathModule, { setCwd as setPathCwd } from "./path";
import { cryptoShim } from "./crypto";
import { querystringShim, urlShim } from "./url_shim";
import * as streamShim from "./stream";
import { zlibShim } from "./zlib";
import { httpShim, httpsShim, netShim, tlsShim, dnsShim } from "./net_shim";

export interface ShimHooks {
  quit: () => void;
  warn: (message: string) => void;
}

export function installShims(boot: any, fsModule: any, hooks: ShimHooks): { nw: any; process: any; require: (name: string) => any } {
  const w = window as any;
  const warn = hooks.warn;
  const virtualFilename = boot.virtual.webroot.replace(/\/+$/, "") + "/index.html";

  // ---------- nw / nw.gui ----------
  const closeHandlers: Function[] = [];
  const win: any = {
    title: boot.game?.name || "RPG Maker Game",
    x: 0,
    y: 0,
    width: window.innerWidth,
    height: window.innerHeight,
    menu: null,
    on(event: string, fn: Function) {
      if (event === "close") {
        closeHandlers.push(fn);
      } else if (event === "loaded" || event === "document-start" || event === "document-end") {
        const run = () => {
          try {
            fn.call(win);
          } catch (e) {
            console.error(e);
          }
        };
        try {
          if (event === "document-start") {
            queueMicrotask(run);
          } else if (event === "loaded") {
            if (document.readyState === "complete") queueMicrotask(run);
            else window.addEventListener("load", run, { once: true });
          } else if (document.readyState === "loading") {
            document.addEventListener("DOMContentLoaded", run, { once: true });
          } else {
            queueMicrotask(run);
          }
        } catch {
          /* ignore */
        }
      }
      return win;
    },
    once(event: string, fn: Function) {
      return win.on(event, fn);
    },
    removeListener(event: string, fn: Function) {
      if (event === "close") {
        const i = closeHandlers.indexOf(fn);
        if (i >= 0) closeHandlers.splice(i, 1);
      }
      return win;
    },
    show() {},
    hide() {},
    focus() {
      try {
        window.focus();
      } catch {
        /* ignore */
      }
    },
    blur() {},
    minimize() {},
    maximize() {},
    unmaximize() {},
    restore() {},
    resizeTo() {},
    moveTo() {},
    setAlwaysOnTop() {},
    setResizable() {},
    setVisible() {},
    setShowInTaskbar() {},
    isDevToolsOpen() {
      return false;
    },
    showDevTools() {
      warn("DevTools are not available inside the browser game runtime");
    },
    closeDevTools() {},
    reload() {
      location.reload();
    },
    reloadIgnoringCache() {
      location.reload();
    },
    enterFullscreen() {
      try {
        document.documentElement.requestFullscreen?.();
      } catch {
        /* ignore */
      }
    },
    leaveFullscreen() {
      try {
        document.exitFullscreen?.();
      } catch {
        /* ignore */
      }
    },
    toggleFullscreen() {
      if (document.fullscreenElement) win.leaveFullscreen();
      else win.enterFullscreen();
    },
    isFullscreen() {
      return !!document.fullscreenElement;
    },
    close(_force?: boolean) {
      if (closeHandlers.length) {
        const ev: any = { type: "close" };
        for (const fn of [...closeHandlers]) {
          try {
            fn.call(ev);
          } catch (e) {
            console.error(e);
          }
        }
        if (ev.close === true) return;
      }
      hooks.quit();
    },
  };
  const makeChildWindow = (child: any): any => {
    const childWin: any = {
      _window: child,
      x: 0,
      y: 0,
      width: 800,
      height: 600,
      menu: null,
      title: boot.game?.name || "RPG Maker Game",
      show() {
        try {
          child?.focus?.();
        } catch {
          /* ignore */
        }
      },
      hide() {
        try {
          child?.blur?.();
        } catch {
          /* ignore */
        }
      },
      focus() {
        try {
          child?.focus?.();
        } catch {
          /* ignore */
        }
      },
      blur() {},
      minimize() {},
      maximize() {},
      unmaximize() {},
      restore() {},
      resizeTo(w: number, h: number) {
        try {
          child?.resizeTo?.(w, h);
        } catch {
          /* ignore */
        }
      },
      moveTo(x: number, y: number) {
        try {
          child?.moveTo?.(x, y);
        } catch {
          /* ignore */
        }
      },
      setAlwaysOnTop() {},
      setResizable() {},
      setVisible() {},
      setShowInTaskbar() {},
      isDevToolsOpen() {
        return false;
      },
      showDevTools() {
        warn("DevTools are not available inside the browser game runtime");
      },
      closeDevTools() {},
      reload() {
        try {
          child?.location?.reload?.();
        } catch {
          /* ignore */
        }
      },
      reloadIgnoringCache() {
        try {
          child?.location?.reload?.();
        } catch {
          /* ignore */
        }
      },
      enterFullscreen() {
        try {
          child?.document?.documentElement?.requestFullscreen?.();
        } catch {
          /* ignore */
        }
      },
      leaveFullscreen() {
        try {
          child?.document?.exitFullscreen?.();
        } catch {
          /* ignore */
        }
      },
      toggleFullscreen() {
        if (child?.document?.fullscreenElement) childWin.leaveFullscreen();
        else childWin.enterFullscreen();
      },
      isFullscreen() {
        return !!child?.document?.fullscreenElement;
      },
      on(event: string, fn: Function) {
        if (event === "loaded" || event === "document-start" || event === "document-end") {
          const target = child || window;
          try {
            if (event === "loaded") target.addEventListener?.("load", () => fn.call(childWin), { once: true });
            else fn.call(childWin);
          } catch {
            /* ignore */
          }
        }
        return childWin;
      },
      once(event: string, fn: Function) {
        return childWin.on(event, fn);
      },
      removeListener() {
        return childWin;
      },
      close() {
        try {
          child?.close?.();
        } catch {
          /* ignore */
        }
      },
    };
    return childWin;
  };
  const WindowNS = {
    get: (id?: any) => {
      if (id && typeof id === "object") return makeChildWindow(id);
      return win;
    },
    getAll: () => [win],
    open: (url: string, options?: any, callback?: any) => {
      let opts: any = options || {};
      let cb = callback;
      if (typeof options === "function") {
        cb = options;
        opts = {};
      }
      const features: string[] = [];
      if (typeof opts.width === "number") features.push(`width=${opts.width}`);
      if (typeof opts.height === "number") features.push(`height=${opts.height}`);
      if (typeof opts.x === "number") features.push(`left=${opts.x}`);
      if (typeof opts.y === "number") features.push(`top=${opts.y}`);
      let child: any;
      try {
        child = window.open(String(url), opts.id || "_blank", features.join(","));
      } catch {
        child = null;
      }
      const childWin = makeChildWindow(child);
      if (typeof cb === "function") {
        try {
          if (child && typeof child.addEventListener === "function") {
            const onLoad = () => {
              try {
                cb.call(childWin, childWin);
              } catch (e) {
                console.error(e);
              }
            };
            child.addEventListener("load", onLoad, { once: true });
          } else {
            setTimeout(() => {
              try {
                cb.call(childWin, childWin);
              } catch (e) {
                console.error(e);
              }
            }, 0);
          }
        } catch {
          /* ignore */
        }
      }
      return childWin;
    },
  };

  // ---------- global shortcuts (nw.Shortcut / nw.App.registerGlobalHotKey) ----------
  interface ShortcutBinding {
    key: string;
    active?: Function;
    failed?: Function;
  }
  class NwShortcut {
    key = "";
    active?: Function;
    failed?: Function;
    constructor(options: any = {}) {
      if (typeof options === "string") this.key = options;
      else {
        this.key = typeof options.key === "string" ? options.key : "";
        this.active = typeof options.active === "function" ? options.active : undefined;
        this.failed = typeof options.failed === "function" ? options.failed : undefined;
      }
    }
  }
  const globalShortcuts = new Map<string, ShortcutBinding>();
  const normalizeShortcutKey = (key: string) => {
    const parts = String(key || "")
      .split("+")
      .map((p) => p.trim())
      .filter(Boolean);
    const mods = new Set<string>();
    let main = "";
    for (const part of parts) {
      const low = part.toLowerCase();
      if (low === "ctrl" || low === "control" || low === "cmdorctrl") mods.add("ctrl");
      else if (low === "alt") mods.add("alt");
      else if (low === "shift") mods.add("shift");
      else if (low === "meta" || low === "cmd" || low === "command" || low === "win" || low === "super") mods.add("meta");
      else main = part;
    }
    if (!main) return null;
    return { mods, key: main.toLowerCase() };
  };
  const onGlobalHotKey = (ev: KeyboardEvent) => {
    if (!globalShortcuts.size) return;
    const key = String((ev as any).key || "").toLowerCase();
    for (const [id, binding] of globalShortcuts) {
      const parsed = normalizeShortcutKey(binding.key);
      if (!parsed) continue;
      if (!!ev.ctrlKey !== parsed.mods.has("ctrl")) continue;
      if (!!ev.altKey !== parsed.mods.has("alt")) continue;
      if (!!ev.shiftKey !== parsed.mods.has("shift")) continue;
      if (!!ev.metaKey !== parsed.mods.has("meta")) continue;
      if (key !== parsed.key) continue;
      try {
        ev.preventDefault?.();
      } catch {
        /* ignore */
      }
      try {
        binding.active?.();
      } catch (e) {
        console.error(e);
      }
      void id;
      break;
    }
  };
  try {
    if (typeof window.addEventListener === "function") window.addEventListener("keydown", onGlobalHotKey, true);
  } catch {
    /* ignore */
  }

  const appEmitter = new SimpleEmitter();
  const AppNS: any = {
    argv: [],
    fullArgv: [],
    dataPath: boot.virtual.webroot.replace(/\/+$/, "") + "/cheat-settings",
    startPath: boot.virtual.root,
    Manifest: { name: boot.game?.name || "game", main: "index.html", window: { title: boot.game?.name || "" } },
    quit() {
      hooks.quit();
    },
    closeAllWindows() {
      hooks.quit();
    },
    crash() {},
    clearCache() {},
    getProxyForURL() {
      return "";
    },
    on(event: string, fn: Function) {
      appEmitter.on(event, fn);
      return AppNS;
    },
    once(event: string, fn: Function) {
      appEmitter.once(event, fn);
      return AppNS;
    },
    addListener(event: string, fn: Function) {
      appEmitter.on(event, fn);
      return AppNS;
    },
    removeListener(event: string, fn: Function) {
      appEmitter.removeListener(event, fn);
      return AppNS;
    },
    off(event: string, fn: Function) {
      appEmitter.removeListener(event, fn);
      return AppNS;
    },
    emit(event: string, ...args: any[]) {
      return appEmitter.emit(event, ...args);
    },
    registerGlobalHotKey(shortcut: any, callback?: Function) {
      const binding: ShortcutBinding =
        shortcut instanceof NwShortcut
          ? { key: shortcut.key, active: shortcut.active, failed: shortcut.failed }
          : {
              key: shortcut && typeof shortcut.key === "string" ? shortcut.key : "",
              active: shortcut && typeof shortcut.active === "function" ? shortcut.active : callback,
              failed: shortcut && typeof shortcut.failed === "function" ? shortcut.failed : undefined,
            };
      const parsed = normalizeShortcutKey(binding.key);
      if (!parsed) {
        try {
          binding.failed?.("Invalid shortcut key");
        } catch {
          /* ignore */
        }
        return false;
      }
      binding.key = Array.from(parsed.mods)
        .map((m): string => (m === "ctrl" ? "Ctrl" : m === "alt" ? "Alt" : m === "shift" ? "Shift" : "Meta"))
        .concat(parsed.key.length === 1 ? parsed.key.toUpperCase() : parsed.key)
        .join("+");
      globalShortcuts.set(binding.key.toLowerCase(), binding);
      return true;
    },
    unregisterGlobalHotKey(shortcut: any) {
      const key = shortcut instanceof NwShortcut ? shortcut.key : shortcut && shortcut.key;
      const parsed = normalizeShortcutKey(String(key || ""));
      if (!parsed) return;
      const norm = Array.from(parsed.mods)
        .map((m): string => (m === "ctrl" ? "Ctrl" : m === "alt" ? "Alt" : m === "shift" ? "Shift" : "Meta"))
        .concat(parsed.key.length === 1 ? parsed.key.toUpperCase() : parsed.key)
        .join("+")
        .toLowerCase();
      globalShortcuts.delete(norm);
    },
    unregisterAllGlobalHotKeys() {
      globalShortcuts.clear();
    },
  };
  const ShellNS = {
    openExternal(url: string) {
      try {
        const u = new URL(String(url), location.href);
        if (u.protocol === "http:" || u.protocol === "https:") window.open(u.href, "_blank", "noopener");
        else warn("Blocked non-http external URL: " + url);
      } catch {
        warn("Blocked invalid external URL");
      }
    },
    openItem() {},
    showItemInFolder() {},
  };
  let clipboardText = "";
  const ClipboardNS = {
    get() {
      return {
        setText(text: string) {
          clipboardText = String(text);
          try {
            void navigator.clipboard?.writeText(clipboardText);
          } catch {
            /* ignore */
          }
        },
        getText() {
          // Browsers do not allow synchronous clipboard reads; return the last
          // value written through the shim as the best-effort fallback.
          return clipboardText;
        },
        clear() {
          clipboardText = "";
        },
      };
    },
  };
  class NwMenuItem {
    label = "";
    type = "normal";
    enabled = true;
    checked = false;
    click: Function | null = null;
    submenu: any = null;
    icon = "";
    tooltip = "";
    constructor(options: any = {}) {
      Object.assign(this, options || {});
      if (typeof this.click !== "function") this.click = null;
    }
  }
  let activeMenuEl: HTMLElement | null = null;
  let activeMenuCleanup: (() => void) | null = null;
  const closeActiveMenu = () => {
    try {
      activeMenuCleanup?.();
    } catch {
      /* ignore */
    }
    activeMenuCleanup = null;
    try {
      activeMenuEl?.remove();
    } catch {
      /* ignore */
    }
    activeMenuEl = null;
  };
  class NwMenu {
    items: any[] = [];
    constructor(public options: any = {}) {}
    append(item: any) {
      this.items.push(item instanceof NwMenuItem ? item : new NwMenuItem(item));
    }
    insert(item: any) {
      this.items.push(item instanceof NwMenuItem ? item : new NwMenuItem(item));
    }
    remove(item?: any) {
      if (!item) this.items = [];
      else {
        const i = this.items.indexOf(item);
        if (i >= 0) this.items.splice(i, 1);
      }
    }
    popup(x?: number, y?: number, _callback?: Function) {
      try {
        if (typeof document === "undefined" || !document.body) return;
        closeActiveMenu();
        const root = document.createElement("div");
        const sh = root.attachShadow ? root.attachShadow({ mode: "open" }) : root;
        const style = document.createElement("style");
        style.textContent = `
          .menu { position: fixed; z-index: 2147483647; min-width: 160px; padding: 6px 4px; border-radius: 10px;
            background: rgba(24, 27, 40, .96); border: 1px solid rgba(255,255,255,.16); color: #eef1ff;
            box-shadow: 0 16px 40px rgba(0,0,0,.45); font: 13px/1.4 "Microsoft YaHei", system-ui, sans-serif; }
          .item { display: flex; align-items: center; gap: 8px; padding: 7px 10px; border-radius: 6px; cursor: pointer; white-space: nowrap; }
          .item:hover { background: rgba(140, 155, 255, .22); }
          .item.disabled { opacity: .45; pointer-events: none; }
          .item.separator { padding: 0; height: 1px; margin: 5px 8px; background: rgba(255,255,255,.12); pointer-events: none; }
          .what { width: 14px; text-align: center; opacity: .8; }
        `;
        sh.appendChild(style);
        const menuEl = document.createElement("div");
        menuEl.className = "menu";
        const posX = typeof x === "number" && x > 0 ? x : Math.max(8, (window.innerWidth || 800) / 2 - 90);
        const posY = typeof y === "number" && y > 0 ? y : Math.max(8, (window.innerHeight || 600) / 2 - 80);
        menuEl.style.left = `${posX}px`;
        menuEl.style.top = `${posY}px`;
        for (const raw of this.items) {
          const item = raw instanceof NwMenuItem ? raw : new NwMenuItem(raw);
          if (item.type === "separator") {
            const sep = document.createElement("div");
            sep.className = "item separator";
            menuEl.appendChild(sep);
            continue;
          }
          if (item.type === "checkbox") {
            const row = document.createElement("div");
            row.className = "item" + (item.enabled === false ? " disabled" : "");
            const mark = document.createElement("span");
            mark.className = "what";
            mark.textContent = item.checked ? "✓" : "";
            const label = document.createElement("span");
            label.textContent = item.label || "";
            row.append(mark, label);
            row.addEventListener("click", (e) => {
              e.preventDefault();
              e.stopPropagation();
              closeActiveMenu();
              try {
                item.click?.(item);
              } catch (err) {
                console.error(err);
              }
            });
            menuEl.appendChild(row);
            continue;
          }
          const row = document.createElement("div");
          row.className = "item" + (item.enabled === false ? " disabled" : "");
          const label = document.createElement("span");
          label.textContent = item.label || "";
          row.appendChild(label);
          if (item.submenu && Array.isArray(item.submenu.items)) {
            const arrow = document.createElement("span");
            arrow.style.marginLeft = "auto";
            arrow.textContent = "›";
            row.appendChild(arrow);
            row.addEventListener("mouseenter", () => {
              // Simple nested popup anchored to the right of this row.
              try {
                const r = row.getBoundingClientRect();
                item.submenu.popup(r.right + 2, r.top, _callback);
              } catch {
                /* ignore */
              }
            });
          } else {
            row.addEventListener("click", (e) => {
              e.preventDefault();
              e.stopPropagation();
              closeActiveMenu();
              try {
                item.click?.(item);
              } catch (err) {
                console.error(err);
              }
            });
          }
          menuEl.appendChild(row);
        }
        sh.appendChild(menuEl);
        document.body.appendChild(root);
        const onDown = (e: Event) => {
          if (e.target !== root) closeActiveMenu();
        };
        const onKey = (e: KeyboardEvent) => {
          if (e.key === "Escape") closeActiveMenu();
        };
        document.addEventListener("mousedown", onDown, true);
        document.addEventListener("keydown", onKey, true);
        activeMenuEl = root;
        activeMenuCleanup = () => {
          document.removeEventListener("mousedown", onDown, true);
          document.removeEventListener("keydown", onKey, true);
        };
      } catch {
        /* DOM unavailable */
      }
    }
    createMacBuiltin() {}
  }
  class NwTray {
    title: any;
    tooltip = "";
    menu: any = null;
    icon: any = null;
    private el: HTMLElement | null = null;

    constructor(public options: any = {}) {
      if (options && typeof options === "object") Object.assign(this, options);
      this.ensureElement();
      this.syncElement();
    }

    private ensureElement() {
      if (this.el) return;
      try {
        if (typeof document === "undefined" || !document.body) return;
        const el = document.createElement("button");
        el.type = "button";
        el.id = "rmo-nw-tray";
        el.setAttribute(
          "style",
          [
            "position:fixed",
            "left:calc(10px + env(safe-area-inset-left))",
            "bottom:calc(10px + env(safe-area-inset-bottom))",
            "z-index:2147483640",
            "width:34px",
            "height:34px",
            "padding:0",
            "border-radius:50%",
            "border:1px solid rgba(255,255,255,.2)",
            "background:rgba(20,22,34,.7)",
            "color:#eef1ff",
            "font:700 12px/1 system-ui,sans-serif",
            "cursor:pointer",
            "pointer-events:auto",
            "display:grid",
            "place-items:center",
            "box-shadow:0 4px 14px rgba(0,0,0,.25)",
          ].join(";")
        );
        el.addEventListener("click", (ev) => {
          ev.preventDefault();
          ev.stopPropagation();
          try {
            const r = el.getBoundingClientRect();
            this.menu?.popup?.(Math.round(r.left), Math.max(8, Math.round(r.top - 180)));
          } catch {
            /* ignore */
          }
        });
        document.body.appendChild(el);
        this.el = el;
      } catch {
        /* DOM unavailable */
      }
    }

    private syncElement() {
      if (!this.el) return;
      try {
        this.el.title = String(this.tooltip || this.title || "Tray");
        this.el.textContent = "";
        const icon = this.icon;
        if (typeof icon === "string" && icon) {
          const img = document.createElement("img");
          img.src = icon;
          img.alt = "";
          img.style.width = "22px";
          img.style.height = "22px";
          img.style.objectFit = "contain";
          this.el.appendChild(img);
        } else {
          this.el.textContent = "≡";
        }
        this.el.style.display = this.options && this.options.hidden ? "none" : "grid";
      } catch {
        /* ignore */
      }
    }

    show() {
      this.ensureElement();
      if (this.el) this.el.style.display = "grid";
    }

    hide() {
      if (this.el) this.el.style.display = "none";
    }

    removeAll() {
      this.menu = null;
      this.icon = null;
      try {
        this.el?.remove();
      } catch {
        /* ignore */
      }
      this.el = null;
    }

    setImage(icon: any) {
      this.icon = icon;
      this.syncElement();
    }

    setTitle(title: any) {
      this.title = title;
      this.syncElement();
    }

    setToolTip(tip: string) {
      this.tooltip = String(tip || "");
      this.syncElement();
    }
  }
  const makeScreenInfo = () => {
    const width = typeof window !== "undefined" && window.innerWidth ? window.innerWidth : 1280;
    const height = typeof window !== "undefined" && window.innerHeight ? window.innerHeight : 720;
    const bounds = { x: 0, y: 0, width, height };
    return {
      id: 0,
      bounds: { ...bounds },
      work_area: { ...bounds },
      scaleFactor: (typeof window !== "undefined" && window.devicePixelRatio) || 1,
      isBuiltIn: false,
      rotation: 0,
      touchSupport: 0,
    };
  };
  const ScreenNS: any = {
    screens: [makeScreenInfo()],
    screen: null,
    Init() {},
    on() {
      return ScreenNS;
    },
    once() {
      return ScreenNS;
    },
    addListener() {
      return ScreenNS;
    },
    removeListener() {
      return ScreenNS;
    },
    removeAllListeners() {
      return ScreenNS;
    },
    emit() {
      return false;
    },
  };
  ScreenNS.screen = ScreenNS.screens[0];
  const nw: any = {
    App: AppNS,
    Window: WindowNS,
    Shell: ShellNS,
    Clipboard: ClipboardNS,
    Menu: NwMenu,
    MenuItem: NwMenuItem,
    Tray: NwTray,
    Shortcut: NwShortcut,
    Screen: ScreenNS,
  };
  nw.gui = nw;

  // ---------- process ----------
  const makeProcessStream = (write: (text: string) => void, isTTY = false) => ({
    isTTY,
    columns: 80,
    rows: 24,
    write(chunk: any, _encoding?: any, cb?: any) {
      try {
        write(typeof chunk === "string" ? chunk : Buffer.from(chunk).toString("utf8"));
      } catch {
        /* ignore */
      }
      const callback = typeof _encoding === "function" ? _encoding : cb;
      if (typeof callback === "function") queueMicrotask(() => callback(null));
      return true;
    },
    end(chunk?: any) {
      if (chunk !== undefined) this.write(chunk);
      return this;
    },
    on() {
      return this;
    },
    once() {
      return this;
    },
    off() {
      return this;
    },
    removeListener() {
      return this;
    },
  });
  let cwdPath = String(boot?.virtual?.root || "/rpg");
  setPathCwd(cwdPath);
  const virtualHome = String(boot?.virtual?.webroot || "/rpg/www").replace(/\/+$/, "") + "/cheat-settings/home";
  const virtualEnv = {
    NODE_ENV: "production",
    HOME: virtualHome,
    USERPROFILE: virtualHome,
    APPDATA: virtualHome + "/AppData/Roaming",
    LOCALAPPDATA: virtualHome + "/AppData/Local",
    TEMP: virtualHome + "/Temp",
    TMP: virtualHome + "/Temp",
  };
  const processObj: any = {
    title: "browser",
    browser: false,
    type: "renderer",
    platform: "win32",
    arch: "x64",
    argv: [],
    argv0: "nw",
    execArgv: [],
    execPath: "rmo-browser",
    env: virtualEnv,
    pid: 1,
    ppid: 0,
    version: "v18.18.0",
    exitCode: undefined,
    stdout: makeProcessStream((text) => console.log(text.replace(/\n$/, ""))),
    stderr: makeProcessStream((text) => console.error(text.replace(/\n$/, "")), true),
    stdin: {
      isTTY: false,
      on() {
        return this;
      },
      once() {
        return this;
      },
      resume() {},
      pause() {},
      setEncoding() {
        return this;
      },
      destroy() {},
    },
    versions: { node: "18.18.0", nw: "0.0.0-rmo", chrome: "120.0.0.0", v8: "12.0.0.0" },
    release: { name: "node", sourceUrl: "" },
    mainModule: {
      id: ".",
      filename: virtualFilename,
      loaded: true,
      paths: [],
      require: (name: string) => requireFn(name),
    },
    cwd: () => cwdPath,
    chdir: (dir: any) => {
      const raw = String(dir ?? "").trim();
      if (!raw) return;
      const next = pathModule.normalize(pathModule.isAbsolute(raw) ? raw : pathModule.join(cwdPath, raw));
      const root = String(boot.virtual.root || "/rpg");
      if (!(next === root || next.startsWith(root + "/"))) {
        warn(`process.chdir blocked outside virtual root: ${raw}`);
        return;
      }
      if (!fsModule.existsSync(next)) {
        const err: any = new Error(`ENOENT: no such file or directory, chdir '${raw}'`);
        err.code = "ENOENT";
        throw err;
      }
      let isDir = false;
      try {
        const st = fsModule.statSync(next);
        isDir = !!st && typeof st.isDirectory === "function" && st.isDirectory();
      } catch {
        isDir = false;
      }
      if (!isDir) {
        const err: any = new Error(`ENOTDIR: not a directory, chdir '${raw}'`);
        err.code = "ENOTDIR";
        throw err;
      }
      cwdPath = next;
      setPathCwd(next);
    },
    nextTick: (fn: Function, ...args: any[]) => queueMicrotask(() => fn(...args)),
    exit: () => hooks.quit(),
    abort: () => hooks.quit(),
    on: () => processObj,
    once: () => processObj,
    off: () => processObj,
    addListener: () => processObj,
    removeListener: () => processObj,
    removeAllListeners: () => processObj,
    emit: () => false,
    emitWarning: (msg: any) => {
      const text = typeof msg === "string" ? msg : msg?.message || String(msg);
      warn(`Warning: ${text}`);
    },
    setUncaughtExceptionCaptureCallback: () => {},
    hasUncaughtExceptionCaptureCallback: () => false,
    umask: () => 0,
    getuid: () => 1000,
    getgid: () => 1000,
    geteuid: () => 1000,
    getegid: () => 1000,
    getgroups: () => [1000],
    setuid: () => {},
    setgid: () => {},
    kill: () => false,
    cpuUsage: () => ({ user: 0, system: 0 }),
    resourceUsage: () => ({ maxRSS: 0, userCPUTime: 0, systemCPUTime: 0 }),
    hrtime: Object.assign(
      (prev?: [number, number]) => {
        const t = performance.now() / 1000;
        const nowSec = Math.floor(t);
        const nowNs = Math.floor((t % 1) * 1e9);
        if (Array.isArray(prev)) {
          let s = nowSec - Number(prev[0] || 0);
          let ns = nowNs - Number(prev[1] || 0);
          if (ns < 0) {
            s -= 1;
            ns += 1e9;
          }
          return [s, ns];
        }
        return [nowSec, nowNs];
      },
      {
        bigint: (prev?: bigint) => {
          const now = BigInt(Math.floor(performance.now() * 1e6));
          return typeof prev === "bigint" ? now - prev : now;
        },
      }
    ),
    memoryUsage: () => ({ rss: 0, heapTotal: 0, heapUsed: 0, external: 0, arrayBuffers: 0 }),
    uptime: () => performance.now() / 1000,
  };

  // ---------- built-in modules ----------
  const os = {
    EOL: "\n",
    platform: () => "win32",
    arch: () => "x64",
    type: () => "Windows_NT",
    release: () => "10.0.0",
    version: () => "10.0.19045",
    machine: () => "x86_64",
    tmpdir: () => "/tmp",
    homedir: () => virtualHome,
    cpus: () =>
      Array.from({ length: 8 }, (_, i) => ({
        model: "Virtual CPU " + (i + 1),
        speed: 2400,
        times: { user: 0, nice: 0, sys: 0, idle: 0, irq: 0 },
      })),
    totalmem: () => 8 * 1024 ** 3,
    freemem: () => 4 * 1024 ** 3,
    hostname: () => "browser",
    endianness: () => "LE",
    loadavg: () => [0, 0, 0],
    uptime: () => performance.now() / 1000,
    availableParallelism: () => 4,
    networkInterfaces: () => ({}),
    userInfo: () => ({ username: "player", uid: 1000, gid: 1000, shell: null, homedir: virtualHome }),
    constants: { signals: { SIGHUP: 1, SIGINT: 2, SIGQUIT: 3, SIGKILL: 9, SIGTERM: 15 } },
  };
  const utilTypes = {
    isAnyArrayBuffer: (v: any) => v instanceof ArrayBuffer || (typeof SharedArrayBuffer !== "undefined" && v instanceof SharedArrayBuffer),
    isArrayBuffer: (v: any) => v instanceof ArrayBuffer,
    isArrayBufferView: (v: any) => ArrayBuffer.isView(v),
    isTypedArray: (v: any) => ArrayBuffer.isView(v) && !(v instanceof DataView),
    isUint8Array: (v: any) => v instanceof Uint8Array,
    isInt8Array: (v: any) => v instanceof Int8Array,
    isUint16Array: (v: any) => v instanceof Uint16Array,
    isInt16Array: (v: any) => v instanceof Int16Array,
    isUint32Array: (v: any) => v instanceof Uint32Array,
    isInt32Array: (v: any) => v instanceof Int32Array,
    isFloat32Array: (v: any) => v instanceof Float32Array,
    isFloat64Array: (v: any) => v instanceof Float64Array,
    isBigInt64Array: (v: any) => typeof BigInt64Array !== "undefined" && v instanceof BigInt64Array,
    isBigUint64Array: (v: any) => typeof BigUint64Array !== "undefined" && v instanceof BigUint64Array,
    isDataView: (v: any) => v instanceof DataView,
    isDate: (v: any) => v instanceof Date,
    isRegExp: (v: any) => v instanceof RegExp,
    isMap: (v: any) => v instanceof Map,
    isSet: (v: any) => v instanceof Set,
    isWeakMap: (v: any) => v instanceof WeakMap,
    isWeakSet: (v: any) => v instanceof WeakSet,
    isPromise: (v: any) => v instanceof Promise || (!!v && typeof v.then === "function"),
    isNativeError: (v: any) => v instanceof Error,
    isBoxedPrimitive: (v: any) => v instanceof Number || v instanceof String || v instanceof Boolean,
    isString: (v: any) => typeof v === "string",
    isNumber: (v: any) => typeof v === "number",
    isBigInt: (v: any) => typeof v === "bigint",
    isBoolean: (v: any) => typeof v === "boolean",
    isSymbol: (v: any) => typeof v === "symbol",
    isFunction: (v: any) => typeof v === "function",
    isObject: (v: any) => v !== null && typeof v === "object",
    isNull: (v: any) => v === null,
    isUndefined: (v: any) => v === undefined,
    isBuffer: (v: any) => Buffer.isBuffer(v),
    isUint8ClampedArray: (v: any) => v instanceof Uint8ClampedArray,
  };
  const customPromisifySymbol = Symbol.for("nodejs.util.promisify.custom");
  const promisifyFn: any = (fn: any) => {
    if (typeof fn !== "function") throw new TypeError("The original argument must be of type function");
    if (typeof (fn as any)[customPromisifySymbol] === "function") return (fn as any)[customPromisifySymbol];
    const wrapped: any = (...args: any[]) =>
      new Promise((resolve, reject) => {
        try {
          fn(...args, (e: any, r: any) => (e ? reject(e) : resolve(r)));
        } catch (e) {
          reject(e);
        }
      });
    return wrapped;
  };
  promisifyFn.custom = customPromisifySymbol;
  const util = {
    inherits(ctor: any, superCtor: any) {
      ctor.super_ = superCtor;
      Object.setPrototypeOf(ctor.prototype, superCtor.prototype);
    },
    format: utilFormat,
    formatWithOptions(_options: any, ...args: any[]) {
      return (utilFormat as any)(...args);
    },
    inspect: Object.assign((v: any) => inspectValue(v), { custom: Symbol.for("nodejs.util.inspect.custom") }),
    isDeepStrictEqual(a: any, b: any) {
      return deepEqualValues(a, b);
    },
    isArray: Array.isArray,
    isBoolean: (v: any) => typeof v === "boolean",
    isNull: (v: any) => v === null,
    isNullOrUndefined: (v: any) => v === null || v === undefined,
    isNumber: (v: any) => typeof v === "number",
    isString: (v: any) => typeof v === "string",
    isSymbol: (v: any) => typeof v === "symbol",
    isUndefined: (v: any) => v === undefined,
    isRegExp: (v: any) => v instanceof RegExp,
    isObject: (v: any) => v !== null && typeof v === "object",
    isDate: (v: any) => v instanceof Date,
    isError: (v: any) => v instanceof Error,
    isFunction: (v: any) => typeof v === "function",
    isBuffer: (v: any) => Buffer.isBuffer(v),
    isPrimitive: (v: any) => v === null || (typeof v !== "object" && typeof v !== "function"),
    deprecate(fn: any) {
      return fn;
    },
    promisify: promisifyFn,
    callbackify(fn: any) {
      return (...args: any[]) => {
        const cb = typeof args[args.length - 1] === "function" ? args.pop() : null;
        const result = Promise.resolve().then(() => fn(...args));
        if (typeof cb === "function") {
          result.then(
            (value: any) => queueMicrotask(() => cb(null, value)),
            (err: any) => queueMicrotask(() => cb(err))
          );
          return undefined;
        }
        return result;
      };
    },
    types: utilTypes,
    stripVTControlCharacters: (s: any) => String(s ?? "").replace(/\u001b\[[0-?]*[ -/]*[@-~]/g, ""),
    debuglog: () => () => {},
    TextEncoder: (globalThis as any).TextEncoder,
    TextDecoder: (globalThis as any).TextDecoder,
  };
  const assertModule = makeAssertModule();
  const stringDecoderModule = { StringDecoder: NodeStringDecoder };
  const readlineModule = { createInterface: makeReadlineInterface, Interface: function () {} };
  const replModule = makeReplModule();
  const dgramModule = makeDgramModule();
  const childProcessModule = makeChildProcessModule();
  const wasiModule = makeWasiModule();
  const ttyModule = { isatty: () => false, ReadStream: function () {}, WriteStream: function () {} };
  const diagnosticsChannelModule = makeDiagnosticsChannel();
  const perfHooksModule = {
    performance: (globalThis as any).performance,
    PerformanceObserver:
      (globalThis as any).PerformanceObserver ||
      class {
        observe() {}
        disconnect() {}
        takeRecords() {
          return [];
        }
      },
    monitorEventLoopDelay: () => ({ enable() {}, disable() {}, reset() {}, percentile: () => 0, min: 0, max: 0, mean: 0, stddev: 0 }),
    constants: {
      NODE_PERFORMANCE_GC_MAJOR: 4,
      NODE_PERFORMANCE_GC_MINOR: 1,
      NODE_PERFORMANCE_GC_INCREMENTAL: 8,
      NODE_PERFORMANCE_GC_WEAKCB: 16,
    },
  };
  const wrapTimer = (id: any, clearFn: (id: any) => void) => {
    const handle: any = {
      ref() {
        return handle;
      },
      unref() {
        return handle;
      },
      hasRef() {
        return true;
      },
      refresh: () => {
        clearFn(id);
        return handle;
      },
      [Symbol.toPrimitive]: () => id,
    };
    return handle;
  };
  const clearWrappedTimer = (handle: any, clearFn: (id: any) => void) => {
    if (!handle) return;
    const id = typeof handle === "object" && "_rmoId" in handle ? handle._rmoId : handle;
    clearFn(id);
  };
  const makeTimerHandle = (id: any, clearFn: (id: any) => void) => {
    const h = wrapTimer(id, clearFn);
    h._rmoId = id;
    return h;
  };
  const timersModule: any = {
    setTimeout(fn: any, ms?: number, ...args: any[]) {
      const id = setTimeout(fn, ms, ...args);
      return makeTimerHandle(id, (x) => clearTimeout(x));
    },
    clearTimeout(handle: any) {
      clearWrappedTimer(handle, (x) => clearTimeout(x));
    },
    setInterval(fn: any, ms?: number, ...args: any[]) {
      const id = setInterval(fn, ms, ...args);
      return makeTimerHandle(id, (x) => clearInterval(x));
    },
    clearInterval(handle: any) {
      clearWrappedTimer(handle, (x) => clearInterval(x));
    },
    setImmediate(fn: any, ...args: any[]) {
      const id = setTimeout(fn, 0, ...args);
      return makeTimerHandle(id, (x) => clearTimeout(x));
    },
    clearImmediate(handle: any) {
      clearWrappedTimer(handle, (x) => clearTimeout(x));
    },
  };
  const timersPromises = {
    setTimeout(delay = 0, value?: any, options?: { signal?: AbortSignal }) {
      return new Promise((resolve, reject) => {
        if (options?.signal?.aborted) {
          reject(new Error("The operation was aborted"));
          return;
        }
        const id = setTimeout(() => resolve(value), delay);
        options?.signal?.addEventListener(
          "abort",
          () => {
            clearTimeout(id);
            reject(new Error("The operation was aborted"));
          },
          { once: true }
        );
      });
    },
    setImmediate(value?: any, options?: { signal?: AbortSignal }) {
      return timersPromises.setTimeout(0, value, options);
    },
    async *setInterval(delay = 0, value?: any, options?: { signal?: AbortSignal }) {
      while (!options?.signal?.aborted) {
        await timersPromises.setTimeout(delay, undefined, options).catch(() => undefined);
        if (options?.signal?.aborted) break;
        yield value;
      }
    },
  };
  timersModule.promises = timersPromises;

  class AsyncLocalStorage {
    private store: any = undefined;
    getStore() {
      return this.store;
    }
    run(store: any, fn: Function, ...args: any[]) {
      const prev = this.store;
      this.store = store;
      try {
        const result = fn(...args);
        if (result && typeof result.then === "function") {
          return result.finally(() => {
            this.store = prev;
          });
        }
        this.store = prev;
        return result;
      } catch (e) {
        this.store = prev;
        throw e;
      }
    }
    enterWith(store: any) {
      this.store = store;
    }
    exit(fn: Function, ...args: any[]) {
      const prev = this.store;
      this.store = undefined;
      try {
        return fn(...args);
      } finally {
        this.store = prev;
      }
    }
    bind(fn: Function) {
      const captured = this.store;
      return (...args: any[]) => {
        const prev = this.store;
        this.store = captured;
        try {
          return fn(...args);
        } finally {
          this.store = prev;
        }
      };
    }
    snapshot() {
      const captured = this.store;
      return () => {
        this.store = captured;
      };
    }
    disable() {
      this.store = undefined;
    }
    static bind<T extends Function>(fn: T) {
      return fn;
    }
    static snapshot() {
      return () => {};
    }
  }
  class AsyncResource extends SimpleEmitter {
    type: string;
    constructor(type?: string) {
      super();
      this.type = type || "generic";
    }
    runInAsyncScope(fn: Function, thisArg?: any, ...args: any[]) {
      return fn.apply(thisArg, args);
    }
    asyncId() {
      return 1;
    }
    triggerAsyncId() {
      return 0;
    }
    emitDestroy() {
      return this;
    }
    bind(fn: Function) {
      return this.runInAsyncScope.bind(this, fn);
    }
  }
  const asyncHooksModule = {
    AsyncLocalStorage,
    AsyncResource,
    executionAsyncId: () => 1,
    triggerAsyncId: () => 0,
    executionAsyncResource: () => new AsyncResource("execution"),
    createHook: () => {
      const hook: any = {
        enable() {
          return hook;
        },
        disable() {
          return hook;
        },
        init() {},
        before() {},
        after() {},
        destroy() {},
        promiseResolve() {},
      };
      return hook;
    },
    constants: { NODE_ASYNC_ID_INDEX: 0, NODE_ASYNC_TRIGGER_ID_SYMBOL: Symbol("triggerAsyncId") },
  };
  const v8Encode = (root: any): string => {
    const seen = new Map<object, number>();
    let nextId = 0;
    const register = (obj: object): number => {
      const id = nextId++;
      seen.set(obj, id);
      return id;
    };
    const encode = (value: any): any => {
      if (value === undefined) return ["u"];
      if (value === null) return null;
      const kind = typeof value;
      if (kind === "boolean" || kind === "string") return value;
      if (kind === "number") {
        if (Number.isFinite(value) && !Object.is(value, -0)) return value;
        return ["d", Object.is(value, -0) ? "-0" : String(value)];
      }
      if (kind === "bigint") return ["g", value.toString()];
      if (kind !== "object") throw new Error(`unsupported type ${kind}`);
      const obj = value as any;
      const existing = seen.get(obj);
      if (existing !== undefined) return ["r", existing];
      if (obj instanceof Date) return ["D", register(obj), obj.getTime()];
      if (obj instanceof RegExp) return ["R", register(obj), obj.source, obj.flags];
      if (typeof Buffer !== "undefined" && typeof Buffer.isBuffer === "function" && Buffer.isBuffer(obj)) {
        const bytes = new Uint8Array(obj.buffer, obj.byteOffset, obj.byteLength);
        return ["U", register(obj), "Buffer", Buffer.from(bytes).toString("base64")];
      }
      if (obj instanceof ArrayBuffer) {
        return ["B", register(obj), Buffer.from(new Uint8Array(obj)).toString("base64")];
      }
      if (ArrayBuffer.isView(obj)) {
        const bytes = new Uint8Array(obj.buffer, obj.byteOffset, obj.byteLength);
        const b64 = Buffer.from(bytes).toString("base64");
        if (obj instanceof DataView) return ["V", register(obj), b64];
        const ctor = obj.constructor && obj.constructor.name ? String(obj.constructor.name) : "Uint8Array";
        return ["U", register(obj), ctor, b64];
      }
      if (obj instanceof Map) {
        const id = register(obj);
        const entries: any[] = [];
        obj.forEach((v: any, k: any) => entries.push([encode(k), encode(v)]));
        return ["M", id, entries];
      }
      if (obj instanceof Set) {
        const id = register(obj);
        const items: any[] = [];
        obj.forEach((v: any) => items.push(encode(v)));
        return ["S", id, items];
      }
      if (obj instanceof Error) {
        return ["E", register(obj), obj.name || "Error", obj.message || "", typeof obj.stack === "string" ? obj.stack : ""];
      }
      if (typeof URL !== "undefined" && obj instanceof URL) {
        return ["L", register(obj), obj.href];
      }
      if (Array.isArray(obj)) {
        const id = register(obj);
        const items: any[] = ["a", id];
        for (let i = 0; i < obj.length; i++) items.push(i in obj ? encode(obj[i]) : ["h"]);
        return items;
      }
      const id = register(obj);
      const entries: any[] = [];
      for (const key of Object.keys(obj)) entries.push([key, encode(obj[key])]);
      return ["o", id, entries];
    };
    return JSON.stringify(encode(root));
  };
  const v8Decode = (text: string): any => {
    const raw = JSON.parse(text);
    const refs: any[] = [];
    const decode = (node: any): any => {
      if (node === null || typeof node !== "object") return node;
      const tag = node[0];
      switch (tag) {
        case "u":
          return undefined;
        case "d":
          if (node[1] === "-0") return -0;
          if (node[1] === "NaN") return NaN;
          if (node[1] === "Infinity") return Infinity;
          if (node[1] === "-Infinity") return -Infinity;
          return Number(node[1]);
        case "g":
          return BigInt(node[1]);
        case "r":
          return refs[node[1]];
        case "D": {
          const out = new Date(node[2]);
          refs[node[1]] = out;
          return out;
        }
        case "R": {
          const out = new RegExp(node[2], node[3]);
          refs[node[1]] = out;
          return out;
        }
        case "B": {
          const src = new Uint8Array(Buffer.from(node[2], "base64"));
          const out = src.buffer.slice(src.byteOffset, src.byteOffset + src.byteLength);
          refs[node[1]] = out;
          return out;
        }
        case "U": {
          const src = new Uint8Array(Buffer.from(node[3], "base64"));
          const name = String(node[2] || "Uint8Array");
          let out: any;
          if (name === "Buffer") {
            out = Buffer.from(src);
          } else {
            const ctors: Record<string, any> = {
              Uint8Array,
              Uint8ClampedArray,
              Int8Array,
              Uint16Array,
              Int16Array,
              Uint32Array,
              Int32Array,
              Float32Array,
              Float64Array,
              BigInt64Array: (globalThis as any).BigInt64Array,
              BigUint64Array: (globalThis as any).BigUint64Array,
            };
            const Ctor = ctors[name] || Uint8Array;
            const bytesPer = Ctor.BYTES_PER_ELEMENT || 1;
            out = new Ctor(src.buffer, src.byteOffset, Math.floor(src.byteLength / bytesPer));
          }
          refs[node[1]] = out;
          return out;
        }
        case "V": {
          const src = new Uint8Array(Buffer.from(node[2], "base64"));
          const out = new DataView(src.buffer, src.byteOffset, src.byteLength);
          refs[node[1]] = out;
          return out;
        }
        case "M": {
          const out = new Map();
          refs[node[1]] = out;
          for (const pair of node[2]) out.set(decode(pair[0]), decode(pair[1]));
          return out;
        }
        case "S": {
          const out = new Set();
          refs[node[1]] = out;
          for (const item of node[2]) out.add(decode(item));
          return out;
        }
        case "E": {
          const err: any = new Error(node[3]);
          err.name = node[2];
          if (node[4]) err.stack = node[4];
          refs[node[1]] = err;
          return err;
        }
        case "L": {
          const out = new URL(node[2]);
          refs[node[1]] = out;
          return out;
        }
        case "a": {
          const out: any[] = [];
          refs[node[1]] = out;
          for (let i = 2; i < node.length; i++) {
            const item = node[i];
            if (!(Array.isArray(item) && item[0] === "h")) out[i - 2] = decode(item);
          }
          out.length = node.length - 2;
          return out;
        }
        case "o": {
          const out: any = {};
          refs[node[1]] = out;
          for (const pair of node[2]) {
            Object.defineProperty(out, String(pair[0]), {
              value: decode(pair[1]),
              enumerable: true,
              configurable: true,
              writable: true,
            });
          }
          return out;
        }
        default:
          throw new Error(`unknown serialized tag ${String(tag)}`);
      }
    };
    return decode(raw);
  };
  const v8Module = {
    serialize(value: any) {
      try {
        return Buffer.from(v8Encode(value), "utf8");
      } catch (e) {
        throw new Error(`Failed to serialize value: ${e}`);
      }
    },
    deserialize(buffer: any) {
      const bytes =
        buffer instanceof Uint8Array
          ? buffer
          : ArrayBuffer.isView(buffer)
            ? new Uint8Array(buffer.buffer, buffer.byteOffset, buffer.byteLength)
            : new Uint8Array(buffer);
      try {
        return v8Decode(Buffer.from(bytes as any).toString("utf8"));
      } catch (e) {
        throw new Error(`Failed to deserialize value: ${e}`);
      }
    },
    getHeapStatistics() {
      const mem = (globalThis as any).performance && (globalThis as any).performance.memory;
      const used = mem && typeof mem.usedJSHeapSize === "number" ? mem.usedJSHeapSize : 0;
      const total = mem && typeof mem.totalJSHeapSize === "number" ? mem.totalJSHeapSize : used;
      const limit = mem && typeof mem.jsHeapSizeLimit === "number" ? mem.jsHeapSizeLimit : 0;
      return {
        total_heap_size: total,
        total_heap_size_executable: 0,
        total_physical_size: total,
        total_available_size: Math.max(0, limit - used),
        used_heap_size: used,
        heap_size_limit: limit,
        malloced_memory: 0,
        peak_malloced_memory: 0,
        does_zap_garbage: 0,
        number_of_native_contexts: 1,
        number_of_detached_contexts: 0,
      };
    },
    getHeapSpaceStatistics: () => [],
    cachedDataVersionTag: () => 0,
    setFlagsFromString() {},
  };
  const workerTextDecoder = typeof TextDecoder !== "undefined" ? new TextDecoder("utf-8") : null;
  const canUseParallelWebWorker = () =>
    typeof document !== "undefined" && typeof (globalThis as any).Worker === "function" && typeof (globalThis as any).URL === "function";
  const warnedWorkerFallback = new Set<string>();
  const warnWorkerFallback = (reason: string) => {
    if (warnedWorkerFallback.has(reason)) return;
    warnedWorkerFallback.add(reason);
    warn(`worker_threads 回退到主线程协作执行：${reason}（重计算可能阻塞游戏主线程）`);
  };
  let nextWorkerThreadId = 1;
  const cloneWorkerMessage = (value: any) => {
    if (typeof structuredClone !== "function") return value;
    try {
      return structuredClone(value);
    } catch {
      return value;
    }
  };
  class Worker extends SimpleEmitter {
    threadId: number;
    workerData: any;
    private _terminated = false;
    private _exited = false;
    private _parentPort: any;
    private _threadsModule: any;
    private _workerCache: Record<string, any> = {};
    private _realWorker: any = null;
    constructor(filename: any, options: any = {}) {
      super();
      const opts = options && typeof options === "object" ? options : {};
      this.threadId = nextWorkerThreadId++;
      this.workerData = "workerData" in opts ? cloneWorkerMessage(opts.workerData) : null;
      this._parentPort = Object.assign(new SimpleEmitter(), {
        postMessage: (value: any) => {
          const copy = cloneWorkerMessage(value);
          queueMicrotask(() => {
            if (!this._terminated) this.emit("message", copy);
          });
        },
        close: () => {},
        ref: () => this._parentPort,
        unref: () => this._parentPort,
        start: () => {},
      });
      this._threadsModule = {
        isMainThread: false,
        threadId: this.threadId,
        workerData: this.workerData,
        parentPort: this._parentPort,
        resourceLimits: opts.resourceLimits || {},
        MessageChannel: (globalThis as any).MessageChannel,
        MessagePort: (globalThis as any).MessagePort,
        receiveMessageOnPort: () => undefined,
        Worker,
      };
      if (canUseParallelWebWorker()) {
        const real = this._startParallelWorker(filename, opts);
        if (real) {
          this._realWorker = real;
          return;
        }
      } else {
        warnWorkerFallback("当前环境不支持 Web Worker");
      }
      const begin = () => this._run(filename, opts);
      if (typeof queueMicrotask === "function") queueMicrotask(begin);
      else setTimeout(begin, 0);
    }
    postMessage(value: any) {
      if (this._realWorker) {
        if (this._terminated) return;
        this._realWorker.postMessage({ type: RMO_WORKER_POST, data: value });
        return;
      }
      const copy = cloneWorkerMessage(value);
      const port = this._parentPort;
      queueMicrotask(() => {
        if (!this._terminated) port.emit("message", copy);
      });
    }
    terminate(): Promise<number> {
      if (this._terminated) return Promise.resolve(0);
      this._terminated = true;
      if (this._realWorker) {
        try {
          this._realWorker.postMessage({ type: RMO_WORKER_TERMINATE });
        } catch {
          /* ignore */
        }
        try {
          this._realWorker.terminate();
        } catch {
          /* ignore */
        }
        if (!this._exited) {
          this._exited = true;
          queueMicrotask(() => this.emit("exit", 0));
        }
        return Promise.resolve(0);
      }
      if (!this._exited) {
        this._exited = true;
        queueMicrotask(() => this.emit("exit", 0));
      }
      return Promise.resolve(0);
    }
    private _readWorkerFileText(relPath: string): string | null {
      try {
        const raw = fsModule.readFileSync(relPath);
        if (raw == null) return null;
        if (typeof raw === "string") return raw;
        if (raw instanceof ArrayBuffer) {
          return workerTextDecoder ? workerTextDecoder.decode(new Uint8Array(raw)) : null;
        }
        if (ArrayBuffer.isView(raw)) {
          return workerTextDecoder ? workerTextDecoder.decode(new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength)) : null;
        }
        return String(raw);
      } catch {
        return null;
      }
    }
    private _normalizeWorkerPath(p: string): string {
      const parts = String(p).replace(/\\/g, "/").split("/");
      const out: string[] = [];
      for (const seg of parts) {
        if (!seg || seg === ".") continue;
        if (seg === "..") {
          out.pop();
          continue;
        }
        out.push(seg);
      }
      return "/" + out.join("/");
    }
    private _startParallelWorker(filename: any, opts: any): any {
      const files: Record<string, string> = {};
      let entry = "";
      let entrySource = "";
      if (opts && opts.eval) {
        entry = this._normalizeWorkerPath(`${boot.virtual.webroot}/__rmo_worker_eval_${this.threadId}.js`);
        entrySource = String(filename);
      } else {
        let req = filename;
        if (req && typeof req === "object" && typeof req.href === "string") req = req.href;
        req = String(req);
        if (req.startsWith("file://")) {
          try {
            req = decodeURIComponent(new URL(req).pathname);
          } catch {
            req = req.slice(7);
          }
        }
        const resolved = resolveModuleFile(req, boot.virtual.webroot);
        if (!resolved) {
          warnWorkerFallback(`找不到 Worker 入口脚本：${req}`);
          return null;
        }
        entry = this._normalizeWorkerPath(resolved);
        const raw = this._readWorkerFileText(resolved);
        if (raw == null) {
          warnWorkerFallback(`无法读取 Worker 入口脚本：${req}`);
          return null;
        }
        entrySource = raw;
      }
      files[entry] = entrySource;
      if (!entry.endsWith(".json")) {
        const visited = new Set<string>([entry]);
        const queue: Array<{ file: string; source: string }> = [{ file: entry, source: entrySource }];
        let totalBytes = entrySource.length;
        while (queue.length) {
          const current = queue.shift()!;
          const blocker = workerParallelBlocker(current.source);
          if (blocker) {
            warnWorkerFallback(`${current.file}：${blocker}`);
            return null;
          }
          for (const spec of workerDependencySpecifiers(current.source)) {
            const dir = current.file.slice(0, Math.max(0, current.file.lastIndexOf("/"))) || "/";
            const resolved = resolveModuleFile(spec, dir);
            if (!resolved) {
              warnWorkerFallback(`${current.file} 找不到本地依赖模块：${spec}`);
              return null;
            }
            const depPath = this._normalizeWorkerPath(resolved);
            if (visited.has(depPath)) continue;
            if (visited.size >= 64) {
              warnWorkerFallback("本地依赖模块数量超过并行 Worker 限制（64 个）");
              return null;
            }
            const depSource = this._readWorkerFileText(resolved);
            if (depSource == null) {
              warnWorkerFallback(`无法读取本地依赖模块：${spec}`);
              return null;
            }
            totalBytes += depSource.length;
            if (totalBytes > 4 << 20) {
              warnWorkerFallback("本地脚本总大小超过并行 Worker 限制（4 MB）");
              return null;
            }
            visited.add(depPath);
            files[depPath] = depSource;
            if (!depPath.endsWith(".json")) queue.push({ file: depPath, source: depSource });
          }
        }
      }
      const NativeWorker = (globalThis as any).Worker;
      let webWorker: any;
      try {
        const version = boot.runtimeVersion || "";
        const url = `${boot.base || ""}/_rmo/worker.js?v=${encodeURIComponent(version)}`;
        webWorker = new NativeWorker(url);
      } catch (e: any) {
        warnWorkerFallback(`无法创建 Web Worker（${e && e.message ? e.message : String(e)}）`);
        return null;
      }
      webWorker.onmessage = (ev: any) => {
        const msg = ev && ev.data;
        if (!msg || typeof msg !== "object") return;
        switch (msg.type) {
          case RMO_WORKER_ONLINE:
            if (!this._terminated) this.emit("online");
            break;
          case RMO_WORKER_MESSAGE:
            if (!this._terminated) this.emit("message", msg.data);
            break;
          case RMO_WORKER_ERROR: {
            if (this._exited || this._terminated) break;
            const info = msg.error || {};
            const err = new Error(info.message || "Worker error");
            if (info.name) err.name = String(info.name);
            if (info.stack) err.stack = String(info.stack);
            this._finish(1, err);
            break;
          }
          case RMO_WORKER_EXIT:
            if (this._exited || this._terminated) break;
            this._finish(Number(msg.code) || 0);
            break;
          case RMO_WORKER_WARN:
            if (msg.message) warn(String(msg.message));
            break;
          case RMO_WORKER_SAVE:
            if (typeof msg.name === "string" && msg.name) this._applyWorkerSave(msg.name, msg.bytes);
            break;
        }
      };
      webWorker.onerror = (ev: any) => {
        if (this._exited || this._terminated) return;
        const err = (ev && ev.error) || new Error((ev && ev.message) || "Worker error");
        this._finish(1, err);
      };
      try {
        webWorker.postMessage({
          type: RMO_WORKER_INIT,
          entry,
          files,
          workerData: this.workerData,
          threadId: this.threadId,
          eval: !!(opts && opts.eval),
          virtual: {
            root: boot.virtual.root,
            webroot: boot.virtual.webroot,
            base: boot.base || "",
            apiBase: boot.apiBase || "",
            saves: (boot.files || []).map((f: any) => {
              const save: any = { name: f.name, version: f.version };
              if (f.data) save.data = f.data;
              return save;
            }),
          },
        });
      } catch (e: any) {
        try {
          webWorker.terminate();
        } catch {
          /* ignore */
        }
        warnWorkerFallback(`无法初始化 Web Worker（${e && e.message ? e.message : String(e)}）`);
        return null;
      }
      return webWorker;
    }
    private _applyWorkerSave(name: string, bytes: any) {
      const full = `${boot.virtual.webroot}/save/${name}`;
      try {
        if (bytes == null) {
          try {
            fsModule.unlinkSync(full);
          } catch (e: any) {
            if (!e || e.code !== "ENOENT") throw e;
          }
        } else {
          const data = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
          fsModule.writeFileSync(full, data);
        }
      } catch (e: any) {
        warn(`并行 Worker 写回存档失败：${name}（${e && e.message ? e.message : String(e)}）`);
      }
    }
    ref() {
      return this;
    }
    unref() {
      return this;
    }
    private _execSource(code: string, filename: string, dir: string, ctx: any) {
      const mod: any = { id: filename, filename, exports: {}, loaded: false, paths: [] };
      const localImport = (spec: any) => Promise.resolve().then(() => requireFrom(String(spec), dir, ctx));
      const localResolve = (spec: any) => {
        const resolved = resolveModuleFile(String(spec), dir);
        return resolved ? "file://" + resolved : String(spec);
      };
      const localMeta = { url: "file://" + filename, dirname: dir, filename, resolve: localResolve, env: {} };
      const localRequire: any = (name: string) => requireFrom(name, dir, ctx);
      localRequire.resolve = Object.assign((name: string) => resolveModuleFile(String(name), dir) ?? String(name), {
        paths: () => [],
      });
      localRequire.cache = ctx.cache;
      const fn = new Function(
        "exports",
        "require",
        "module",
        "__filename",
        "__dirname",
        "global",
        "process",
        "Buffer",
        "__rmoImport",
        "__rmoResolve",
        "__rmoMeta",
        code + "\n//# sourceURL=" + filename
      );
      fn.call(mod.exports, mod.exports, localRequire, mod, filename, dir, w, processObj, Buffer, localImport, localResolve, localMeta);
      mod.loaded = true;
      return mod.exports;
    }
    private _run(filename: any, opts: any) {
      if (this._terminated || this._exited) return;
      this.emit("online");
      try {
        const ctx = { threadsModule: this._threadsModule, cache: this._workerCache };
        if (opts.eval) {
          const dir = boot.virtual.webroot;
          const label = `worker-eval-${this.threadId}.js`;
          this._execSource(String(filename), label, dir, ctx);
        } else {
          let req = filename;
          if (req && typeof req === "object" && typeof req.href === "string") req = req.href;
          req = String(req);
          if (req.startsWith("file://")) {
            try {
              req = decodeURIComponent(new URL(req).pathname);
            } catch {
              req = req.slice(7);
            }
          }
          const resolved = resolveModuleFile(req, boot.virtual.webroot);
          if (!resolved) throw new Error(`Cannot find module '${req}'`);
          loadLocalModule(resolved, ctx);
        }
        if (!this._terminated) queueMicrotask(() => this._finish(0));
      } catch (e) {
        queueMicrotask(() => this._finish(1, e));
      }
    }
    private _finish(code: number, error?: any) {
      if (this._exited) return;
      this._exited = true;
      if (error !== undefined) this.emit("error", error);
      this.emit("exit", code);
    }
  }
  const workerThreadsModule = {
    isMainThread: true,
    threadId: 0,
    workerData: null,
    parentPort: null,
    resourceLimits: {},
    Worker,
    MessageChannel: (globalThis as any).MessageChannel,
    MessagePort: (globalThis as any).MessagePort,
    receiveMessageOnPort: () => undefined,
  };
  const vmContexts = new WeakSet<object>();
  const contextify = (obj: any) => {
    if (!obj || (typeof obj !== "object" && typeof obj !== "function")) {
      throw new TypeError("The contextifiedObject argument must be an object");
    }
    vmContexts.add(obj);
    return obj;
  };
  const makeVmProxy = (sandbox: any, hidden?: Set<string>) =>
    new Proxy(sandbox, {
      has(_target, prop) {
        if (prop === Symbol.unscopables) return false;
        if (hidden && typeof prop === "string" && hidden.has(prop)) return false;
        // Keep the helper parameters (and direct eval lookup) outside `with`.
        return prop !== "__code" && prop !== "__sandbox";
      },
      get(target, prop) {
        if (prop === Symbol.unscopables) return undefined;
        if (prop in target) return (target as any)[prop];
        const g: any = globalThis;
        if (prop === "eval") return g.eval;
        if (prop in g) {
          const value = g[prop];
          return typeof value === "function" && !value.prototype ? value.bind(g) : value;
        }
        return undefined;
      },
      set(target, prop, value) {
        (target as any)[prop] = value;
        return true;
      },
      deleteProperty(target, prop) {
        try {
          delete (target as any)[prop];
        } catch {
          /* ignore */
        }
        return true;
      },
    });
  const runVmInContext = (code: any, contextifiedObject: any) => {
    const sandbox =
      contextifiedObject && (typeof contextifiedObject === "object" || typeof contextifiedObject === "function") ? contextifiedObject : {};
    const fn = new Function("__sandbox", "__code", "with (__sandbox) { return eval(__code); }");
    return fn(makeVmProxy(sandbox), String(code));
  };
  class VmScript {
    code: string;
    filename?: string;
    source: string;
    constructor(code: any, options: any = {}) {
      if (options && options.importModuleDynamically) {
        throw new Error("vm.Script importModuleDynamically is not supported in RMO");
      }
      this.code = String(code);
      this.filename = options && options.filename ? String(options.filename) : undefined;
      this.source = this.filename ? `${this.code}\n//# sourceURL=${this.filename}` : this.code;
    }
    runInContext(contextifiedObject: any) {
      return runVmInContext(this.source, contextifiedObject);
    }
    runInNewContext(contextObject?: any) {
      const sandbox = contextObject && typeof contextObject === "object" ? contextObject : {};
      vmContexts.add(sandbox);
      return runVmInContext(this.source, sandbox);
    }
    runInThisContext() {
      return (0, eval)(this.source);
    }
    createCachedData() {
      return Buffer.alloc(0);
    }
  }
  const vmModule: any = {
    Script: VmScript,
    createContext: (contextObject?: any) => contextify(contextObject && typeof contextObject === "object" ? contextObject : {}),
    isContext: (obj: any) => !!obj && (typeof obj === "object" || typeof obj === "function") && vmContexts.has(obj),
    runInContext: (code: any, contextifiedObject: any) => runVmInContext(code, contextifiedObject),
    runInNewContext: (code: any, contextObject?: any) => {
      const sandbox = contextObject && typeof contextObject === "object" ? contextObject : {};
      vmContexts.add(sandbox);
      return runVmInContext(code, sandbox);
    },
    runInThisContext: (code: any) => (0, eval)(String(code)),
    compileFunction: (code: any, params: any = [], options: any = {}) => {
      if (!Array.isArray(params)) {
        options = params && typeof params === "object" ? params : {};
        params = [];
      }
      const actualParams: string[] = params.map(String);
      const filename = options && options.filename ? String(options.filename) : undefined;
      const source = String(code) + (filename ? `\n//# sourceURL=${filename}` : "");
      const sandbox = options && options.parsingContext && typeof options.parsingContext === "object" ? options.parsingContext : null;
      if (sandbox) {
        const hidden = new Set<string>(["arguments", ...actualParams]);
        const factory = new Function("__sandbox", `return function(${actualParams.join(", ")}) { with (__sandbox) { ${source}\n } };`);
        return factory(makeVmProxy(sandbox, hidden));
      }
      return new Function(...actualParams, source);
    },
    constants: {},
  };
  const clusterEmitter = new SimpleEmitter();
  const clusterModule: any = {
    isPrimary: true,
    isMaster: true,
    isWorker: false,
    workers: {},
    worker: null,
    settings: {},
    setupPrimary() {},
    setupMaster() {},
    fork() {
      throw new Error("cluster.fork is not supported in RMO");
    },
    disconnect(callback?: Function) {
      if (typeof callback === "function") queueMicrotask(() => callback());
    },
  };
  clusterModule.on = (event: string, fn: Function) => {
    clusterEmitter.on(event, fn);
    return clusterModule;
  };
  clusterModule.once = (event: string, fn: Function) => {
    clusterEmitter.once(event, fn);
    return clusterModule;
  };
  clusterModule.addListener = clusterModule.on;
  clusterModule.off = (event: string, fn: Function) => {
    clusterEmitter.off(event, fn);
    return clusterModule;
  };
  clusterModule.removeListener = clusterModule.off;
  clusterModule.emit = (event: string, ...args: any[]) => clusterEmitter.emit(event, ...args);
  const inspectorModule = {
    Session: class InspectorSession extends SimpleEmitter {
      connect() {
        queueMicrotask(() => this.emit("connect"));
      }
      disconnect() {
        queueMicrotask(() => this.emit("disconnect"));
      }
      connectToMainThread() {}
      post(method: string, params?: any, callback?: Function) {
        const cb = typeof params === "function" ? params : callback;
        void method;
        if (typeof cb === "function") queueMicrotask(() => cb(null, {}));
      }
    },
    open(port?: any, host?: any, callback?: any) {
      const cb = typeof port === "function" ? port : typeof host === "function" ? host : callback;
      if (typeof cb === "function") queueMicrotask(() => cb());
    },
    close() {},
    url() {
      return undefined;
    },
    waitForDebugger() {},
    console: (globalThis as any).console,
  };
  const http2ChunkBytes = (chunk: any, encoding?: string): Uint8Array => {
    if (typeof chunk === "string") {
      const b = Buffer.from(chunk, (encoding || "utf8") as any);
      return new Uint8Array(b.buffer, b.byteOffset, b.byteLength).slice();
    }
    if (chunk instanceof ArrayBuffer) return new Uint8Array(chunk.slice(0));
    if (ArrayBuffer.isView(chunk)) return new Uint8Array(chunk.buffer.slice(chunk.byteOffset, chunk.byteOffset + chunk.byteLength));
    const b = Buffer.from(String(chunk), (encoding || "utf8") as any);
    return new Uint8Array(b.buffer, b.byteOffset, b.byteLength).slice();
  };
  const http2Connect = (authority: any) => {
    let base = String(authority && typeof authority === "object" && authority.href ? authority.href : authority);
    if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(base)) base = "https://" + base;
    const session: any = new SimpleEmitter();
    session.authority = base;
    session.destroyed = false;
    session.closed = false;
    session.ref = () => session;
    session.unref = () => session;
    session.setTimeout = (ms: number, cb?: any) => {
      void ms;
      if (typeof cb === "function") session.on("timeout", cb);
      return session;
    };
    session.ping = (cb?: any) => {
      if (typeof cb === "function") queueMicrotask(() => cb(null, 0));
    };
    session.close = (cb?: any) => {
      if (!session.closed) {
        session.closed = true;
        queueMicrotask(() => session.emit("close"));
      }
      if (typeof cb === "function") queueMicrotask(() => cb());
      return session;
    };
    session.destroy = (err?: any) => {
      if (err) session.emit("error", err);
      session.closed = true;
      session.destroyed = true;
      session.emit("close");
      return session;
    };
    session.request = (headers: any = {}, _options?: any) => {
      const stream: any = new SimpleEmitter();
      const chunks: Uint8Array[] = [];
      let controller: any = null;
      let ended = false;
      stream.headers = headers;
      stream.pending = true;
      stream.closed = false;
      stream.destroyed = false;
      stream.aborted = false;
      stream.encoding = "";
      stream.setEncoding = (enc: string) => {
        stream.encoding = String(enc || "utf8");
        return stream;
      };
      stream.write = (chunk: any, encoding?: any, cb?: any) => {
        const enc = typeof encoding === "string" ? encoding : undefined;
        const done = typeof encoding === "function" ? encoding : cb;
        chunks.push(http2ChunkBytes(chunk, enc));
        if (typeof done === "function") queueMicrotask(() => done());
        return true;
      };
      stream.end = (chunk?: any, encoding?: any, cb?: any) => {
        if (ended) return stream;
        if (chunk !== undefined && typeof chunk !== "function") stream.write(chunk, encoding, cb);
        else if (typeof chunk === "function") queueMicrotask(() => chunk());
        else if (typeof cb === "function") queueMicrotask(() => cb());
        ended = true;
        stream.pending = false;
        const h: any = headers || {};
        const method = String(h[":method"] || "GET").toUpperCase();
        const reqPath = String(h[":path"] || "/");
        const reqHeaders: Record<string, string> = {};
        for (const key of Object.keys(h)) {
          if (key.startsWith(":")) continue;
          reqHeaders[key] = String(h[key]);
        }
        let body: Uint8Array | undefined;
        if (chunks.length) {
          let total = 0;
          for (const c of chunks) total += c.length;
          body = new Uint8Array(total);
          let off = 0;
          for (const c of chunks) {
            body.set(c, off);
            off += c.length;
          }
        }
        controller = typeof AbortController !== "undefined" ? new AbortController() : null;
        const init: RequestInit = { method, headers: reqHeaders, signal: controller?.signal };
        if (body && method !== "GET" && method !== "HEAD") (init as any).body = body as unknown as BodyInit;
        fetch(new URL(reqPath, base).toString(), init)
          .then(async (res: any) => {
            if (stream.destroyed) return;
            const responseHeaders: Record<string, any> = { ":status": res.status };
            try {
              res.headers.forEach((v: string, k: string) => {
                responseHeaders[k] = v;
              });
            } catch {
              /* ignore */
            }
            stream.emit("response", responseHeaders);
            const raw =
              method === "HEAD" || res.status === 204 || res.status === 304 ? new Uint8Array(0) : new Uint8Array(await res.arrayBuffer());
            if (stream.destroyed) return;
            if (raw.length) {
              if (stream.encoding) stream.emit("data", Buffer.from(raw).toString(stream.encoding as any));
              else stream.emit("data", Buffer.from(raw));
            }
            stream.emit("end");
            stream.closed = true;
            stream.emit("close");
          })
          .catch((e: any) => {
            if (stream.destroyed) return;
            const err = e instanceof Error ? e : new Error(String(e));
            stream.emit("error", err);
            stream.closed = true;
            stream.emit("close");
          });
        return stream;
      };
      stream.close = (cb?: any) => {
        stream.destroyed = true;
        stream.aborted = true;
        try {
          controller?.abort();
        } catch {
          /* ignore */
        }
        stream.closed = true;
        stream.emit("close");
        if (typeof cb === "function") queueMicrotask(() => cb());
      };
      stream.destroy = (err?: any) => {
        if (err) stream.emit("error", err);
        stream.close();
      };
      return stream;
    };
    queueMicrotask(() => {
      if (!session.closed) session.emit("connect");
    });
    return session;
  };
  const http2Module = {
    connect: http2Connect,
    constants: {
      HTTP2_HEADER_STATUS: ":status",
      HTTP2_HEADER_METHOD: ":method",
      HTTP2_HEADER_PATH: ":path",
      HTTP2_HEADER_SCHEME: ":scheme",
      HTTP2_HEADER_AUTHORITY: ":authority",
    },
    createServer: (_options?: any, listener?: any) => {
      const server: any = new SimpleEmitter();
      server.on("request", () => {});
      if (typeof listener === "function") server.on("request", listener);
      server.listen = () => server;
      server.close = (cb?: any) => {
        if (typeof cb === "function") queueMicrotask(() => cb());
        return server;
      };
      server.address = () => ({ address: "127.0.0.1", port: 0 });
      return server;
    },
  };
  const constantsModule = {
    F_OK: 0,
    R_OK: 4,
    W_OK: 2,
    X_OK: 1,
    S_IFMT: 0o170000,
    S_IFREG: 0o100000,
    S_IFDIR: 0o040000,
    S_IFLNK: 0o120000,
    S_IFIFO: 0o010000,
    S_IFSOCK: 0o140000,
    O_RDONLY: 0,
    O_WRONLY: 1,
    O_RDWR: 2,
    O_CREAT: 64,
    O_EXCL: 128,
    O_TRUNC: 512,
    O_APPEND: 1024,
    COPYFILE_EXCL: 1,
    COPYFILE_FICLONE: 2,
    COPYFILE_FICLONE_FORCE: 4,
    SIGINT: 2,
    SIGKILL: 9,
    SIGTERM: 15,
  };
  try {
    if (fsModule.constants) Object.assign(fsModule.constants, constantsModule);
    else fsModule.constants = constantsModule;
  } catch {
    /* ignore */
  }
  const bufferModule = {
    Buffer,
    SlowBuffer: Buffer,
    INSPECT_MAX_BYTES: 50,
    kMaxLength: 0x7fffffff,
    kStringMaxLength: 0x1fffffff,
    constants: { MAX_LENGTH: 0x7fffffff, MAX_STRING_LENGTH: 0x1fffffff },
    Blob: (globalThis as any).Blob,
    File: (globalThis as any).File,
    atob: (globalThis as any).atob,
    btoa: (globalThis as any).btoa,
  };
  const builtinModules = [
    "assert",
    "assert/strict",
    "async_hooks",
    "buffer",
    "child_process",
    "cluster",
    "constants",
    "crypto",
    "dgram",
    "diagnostics_channel",
    "dns",
    "dns/promises",
    "events",
    "fs",
    "fs/promises",
    "http",
    "http2",
    "https",
    "inspector",
    "module",
    "net",
    "os",
    "path",
    "path/posix",
    "path/win32",
    "perf_hooks",
    "process",
    "querystring",
    "readline",
    "repl",
    "stream",
    "stream/consumers",
    "stream/promises",
    "stream/web",
    "string_decoder",
    "timers",
    "timers/promises",
    "tls",
    "tty",
    "url",
    "util",
    "util/types",
    "v8",
    "vm",
    "wasi",
    "worker_threads",
    "zlib",
  ];
  const builtinSet = new Set(builtinModules);
  const moduleShim: any = {
    builtinModules: [...builtinModules],
    createRequire: () => requireFn,
    isBuiltin(name: string) {
      const key = String(name || "").replace(/^node:/, "");
      return builtinSet.has(key);
    },
    syncBuiltinESMExports() {},
    wrapper: ["", "exports", "require", "module", "__filename", "__dirname"],
  };
  const streamWebModule = {
    ReadableStream: (globalThis as any).ReadableStream,
    WritableStream: (globalThis as any).WritableStream,
    TransformStream: (globalThis as any).TransformStream,
    ByteLengthQueuingStrategy: (globalThis as any).ByteLengthQueuingStrategy,
    CountQueuingStrategy: (globalThis as any).CountQueuingStrategy,
    TextEncoderStream: (globalThis as any).TextEncoderStream,
    TextDecoderStream: (globalThis as any).TextDecoderStream,
    CompressionStream: (globalThis as any).CompressionStream,
    DecompressionStream: (globalThis as any).DecompressionStream,
  };
  const streamConsumersModule = {
    async buffer(stream: any) {
      const chunks: Buffer[] = [];
      for await (const chunk of stream as any) {
        chunks.push(typeof chunk === "string" ? Buffer.from(chunk) : Buffer.from(chunk));
      }
      return Buffer.concat(chunks);
    },
    async text(stream: any) {
      return (await streamConsumersModule.buffer(stream)).toString("utf8");
    },
    async json(stream: any) {
      return JSON.parse(await streamConsumersModule.text(stream));
    },
    async arrayBuffer(stream: any) {
      const buf = await streamConsumersModule.buffer(stream);
      return buf.buffer.slice(buf.byteOffset, buf.byteOffset + buf.byteLength);
    },
    async bytes(stream: any) {
      const buf = await streamConsumersModule.buffer(stream);
      return new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength).slice();
    },
  };

  const directModules: Record<string, any> = {
    fs: fsModule,
    "fs/promises": fsModule.promises,
    "original-fs": fsModule,
    path: pathModule,
    "path/posix": pathModule,
    "path/win32": pathModule,
    buffer: bufferModule,
    "nw.gui": nw,
    nw: nw,
    os,
    util,
    "util/types": utilTypes,
    events: {
      EventEmitter: SimpleEmitter,
      once(emitter: any, name: string) {
        return new Promise((resolve) => emitter.once(name, (...args: any[]) => resolve(args)));
      },
    },
    crypto: cryptoShim,
    url: urlShim,
    querystring: querystringShim,
    stream: streamShim,
    "stream/promises": streamShim.promises,
    zlib: zlibShim,
    http: httpShim,
    https: httpsShim,
    net: netShim,
    tls: tlsShim,
    dns: dnsShim,
    "dns/promises": dnsShim.promises,
    "stream/web": streamWebModule,
    "stream/consumers": streamConsumersModule,
    process: processObj,
    assert: assertModule,
    "assert/strict": assertModule,
    constants: constantsModule,
    string_decoder: stringDecoderModule,
    readline: readlineModule,
    tty: ttyModule,
    diagnostics_channel: diagnosticsChannelModule,
    perf_hooks: perfHooksModule,
    timers: timersModule,
    "timers/promises": timersPromises,
    async_hooks: asyncHooksModule,
    v8: v8Module,
    vm: vmModule,
    cluster: clusterModule,
    child_process: childProcessModule,
    dgram: dgramModule,
    repl: replModule,
    wasi: wasiModule,
    worker_threads: workerThreadsModule,
    http2: http2Module,
    inspector: inspectorModule,
    module: moduleShim,
  };

  // ---------- local CommonJS module loader ----------
  const moduleCache: Record<string, any> = {};
  const resolveModuleFile = (request: string, baseDir?: string): string | null => {
    let req = String(request || "");
    if (!req) return null;
    const driveMatch = /^([A-Za-z]):[\\/](.*)$/.exec(req);
    const driveTail = driveMatch ? "/" + driveMatch[2].replace(/\\/g, "/") : "";
    if (driveMatch) req = driveTail;
    const tryFile = (candidate: string): string | null => {
      const norm = pathModule.normalize(candidate);
      try {
        if (fsModule.existsSync(norm) && !fsModule.statSync(norm).isDirectory()) return norm;
      } catch {
        /* ignore */
      }
      return null;
    };
    const pickExportTarget = (value: any): string | null => {
      if (typeof value === "string") return value;
      if (value && typeof value === "object") {
        for (const key of ["require", "node", "default", "import"]) {
          if (key in value) {
            const picked = pickExportTarget(value[key]);
            if (picked) return picked;
          }
        }
      }
      return null;
    };
    const tryDir = (dir: string): string | null => {
      const pkgFile = tryFile(pathModule.join(dir, "package.json"));
      if (pkgFile) {
        try {
          const pkg = JSON.parse(String(fsModule.readFileSync(pkgFile, "utf8")));
          let entry = "";
          if (pkg && pkg.exports !== undefined) {
            if (typeof pkg.exports === "string") entry = pkg.exports;
            else if (pkg.exports && typeof pkg.exports === "object") {
              if (pkg.exports["."] !== undefined) entry = pickExportTarget(pkg.exports["."]) || "";
              else if (!Object.keys(pkg.exports).some((k) => k.startsWith("."))) entry = pickExportTarget(pkg.exports) || "";
            }
          }
          if (!entry && pkg && typeof pkg.main === "string") entry = pkg.main.trim();
          if (entry && entry !== "." && entry !== "./") {
            const resolvedEntry = tryFileOrDir(pathModule.join(dir, entry));
            if (resolvedEntry) return resolvedEntry;
          }
        } catch {
          /* invalid package.json */
        }
      }
      return (
        tryFile(pathModule.join(dir, "index.js")) ??
        tryFile(pathModule.join(dir, "index.cjs")) ??
        tryFile(pathModule.join(dir, "index.mjs")) ??
        tryFile(pathModule.join(dir, "index.json"))
      );
    };
    const tryFileOrDir = (candidate: string): string | null => {
      const norm = pathModule.normalize(candidate);
      const exact = tryFile(norm);
      if (exact) return exact;
      for (const ext of [".js", ".cjs", ".mjs", ".json"]) {
        const f = tryFile(norm + ext);
        if (f) return f;
      }
      // Game asset directories are not materialized in the virtual FS, so
      // probe package.json / index files directly instead of stat()ing dirs.
      return tryDir(norm);
    };
    const absolute = pathModule.isAbsolute(req);
    const bases = absolute
      ? [""]
      : baseDir
        ? [baseDir, boot.virtual.webroot, boot.virtual.root]
        : [boot.virtual.webroot, boot.virtual.root];
    const candidates: string[] = [];
    for (const base of bases) {
      const candidate = base ? pathModule.join(base, req) : pathModule.normalize(req);
      candidates.push(candidate);
    }
    if (driveMatch) {
      for (const base of [boot.virtual.webroot, boot.virtual.root]) {
        const lower = req.toLowerCase();
        for (const marker of ["/www/", "/rpg/", "/game/"]) {
          const idx = lower.lastIndexOf(marker);
          if (idx >= 0) candidates.push(pathModule.join(base, req.slice(idx + marker.length)));
        }
      }
    }
    for (const candidate of candidates) {
      const resolved = tryFileOrDir(candidate);
      if (resolved) return resolved;
    }
    if (!absolute && !req.startsWith(".")) {
      // Walk up node_modules directories for bare package requests.
      let dir = baseDir || boot.virtual.webroot;
      for (let guard = 0; guard < 16; guard++) {
        if (!dir || dir === ".") break;
        const resolved = tryFileOrDir(pathModule.join(dir, "node_modules", req));
        if (resolved) return resolved;
        const parent = pathModule.dirname(dir);
        if (parent === dir) break;
        dir = parent;
      }
    }
    return null;
  };
  type ModuleLoadContext = { threadsModule?: any; cache?: Record<string, any> };
  const loadLocalModule = (filename: string, ctx?: ModuleLoadContext): any => {
    const cache = (ctx && ctx.cache) || moduleCache;
    if (Object.prototype.hasOwnProperty.call(cache, filename)) return cache[filename].exports;
    const mod: any = { id: filename, filename, exports: {}, loaded: false, paths: [] };
    cache[filename] = mod;
    try {
      if (/\.json$/i.test(filename)) {
        mod.exports = JSON.parse(String(fsModule.readFileSync(filename, "utf8")));
      } else {
        let code = String(fsModule.readFileSync(filename, "utf8"));
        const dir = pathModule.dirname(filename);
        const parseExportList = (names: string) => {
          const out: { local: string; remote: string }[] = [];
          const cleaned = names.replace(/\/\*[\s\S]*?\*\//g, " ").replace(/\/\/[^\n]*/g, " ");
          for (const part of cleaned.split(",")) {
            const p = part.trim();
            if (!p) continue;
            const m = /^([A-Za-z_$][\w$]*)\s+as\s+([A-Za-z_$][\w$]*)$/.exec(p);
            if (m) out.push({ local: m[1], remote: m[2] });
            else if (/^[A-Za-z_$][\w$]*$/.test(p)) out.push({ local: p, remote: p });
          }
          return out;
        };
        // Minimal ESM-to-CommonJS rewrite for simple local modules.
        if (/^\s*(?:import|export)\s/m.test(code) || /\bimport\s*\(/.test(code) || /\bimport\.meta\b/.test(code)) {
          const exportedNames: string[] = [];
          let reexportSeq = 0;
          code = rewriteModuleTokens(code);
          code = code.replace(/^\s*import\s+([\s\S]*?)\s+from\s+["']([^"']+)["'];?/gm, (_m, clause: string, spec: string) => {
            const c = clause.trim();
            if (c.startsWith("* as ")) return `const ${c.slice(5).trim()} = require(${JSON.stringify(spec)});`;
            if (c.startsWith("{")) {
              const inner = c.slice(1, -1).replace(/\s+as\s+/g, ": ");
              return `const { ${inner} } = require(${JSON.stringify(spec)});`;
            }
            const parts = c
              .split(",")
              .map((x) => x.trim())
              .filter(Boolean);
            const def = parts[0];
            const rest = parts.slice(1);
            const tmp = `__rmo_esm_${Math.random().toString(36).slice(2)}`;
            let out = `const ${tmp} = require(${JSON.stringify(spec)}); const ${def} = ${tmp} && ${tmp}.default !== undefined ? ${tmp}.default : ${tmp};`;
            for (const p of rest) {
              if (p.startsWith("{")) {
                const inner = p.slice(1, -1).replace(/\s+as\s+/g, ": ");
                out += ` const { ${inner} } = ${tmp};`;
              } else if (p.startsWith("* as ")) {
                out += ` const ${p.slice(5).trim()} = ${tmp};`;
              }
            }
            return out;
          });
          code = code.replace(/^\s*import\s+["']([^"']+)["'];?/gm, (_m, spec: string) => `require(${JSON.stringify(spec)});`);
          code = code.replace(
            /^(\s*)export\s+\*\s+as\s+([A-Za-z_$][\w$]*)\s+from\s+["']([^"']+)["'];?/gm,
            (_m, _indent: string, ns: string, spec: string) => `exports[${JSON.stringify(ns)}] = require(${JSON.stringify(spec)});`
          );
          code = code.replace(
            /^(\s*)export\s*\{([^}]*)\}\s*from\s*["']([^"']+)["'];?/gm,
            (_m, _indent: string, names: string, spec: string) => {
              const tmp = `__rmo_reexport_${++reexportSeq}`;
              const lines = [`const ${tmp} = require(${JSON.stringify(spec)});`];
              for (const p of parseExportList(names)) {
                lines.push(`exports[${JSON.stringify(p.remote)}] = ${tmp}[${JSON.stringify(p.local)}];`);
              }
              return lines.join(" ");
            }
          );
          code = code.replace(/^\s*export\s+default\s+/gm, "module.exports.default = ");
          code = code.replace(/^\s*export\s*\{([^}]*)\};?/gm, (_m, names: string) => {
            for (const p of parseExportList(names)) exportedNames.push(`${p.remote}:${p.local}`);
            return "";
          });
          code = code.replace(
            /^(\s*)export\s+(async\s+function|function|class|const|let|var)\s+([A-Za-z_$][\w$]*)/gm,
            (_m, indent: string, kind: string, name: string) => {
              exportedNames.push(`${name}:${name}`);
              return `${indent}${kind} ${name}`;
            }
          );
          code = code.replace(
            /^(\s*)export\s+\*\s+from\s+["']([^"']+)["'];?/gm,
            (_m, _indent: string, spec: string) => `Object.assign(exports, require(${JSON.stringify(spec)}));`
          );
          if (exportedNames.length) {
            code +=
              "\n" +
              exportedNames
                .map((e) => {
                  const sep = e.indexOf(":");
                  const remote = sep >= 0 ? e.slice(0, sep) : e;
                  const local = sep >= 0 ? e.slice(sep + 1) : e;
                  return remote === local ? `exports.${local} = ${local};` : `exports[${JSON.stringify(remote)}] = ${local};`;
                })
                .join("\n");
          }
        }
        const localImport = (spec: any) => Promise.resolve().then(() => requireFrom(String(spec), dir, ctx));
        const localResolve = (spec: any) => {
          const resolved = resolveModuleFile(String(spec), dir);
          return resolved ? "file://" + resolved : String(spec);
        };
        const localMeta = {
          url: "file://" + filename,
          dirname: dir,
          filename,
          resolve: localResolve,
          env: {},
        };
        const localRequire: any = (name: string) => requireFrom(name, dir, ctx);
        localRequire.resolve = Object.assign((name: string) => resolveModuleFile(String(name), dir) ?? String(name), { paths: () => [] });
        localRequire.cache = cache;
        const fn = new Function(
          "exports",
          "require",
          "module",
          "__filename",
          "__dirname",
          "global",
          "process",
          "Buffer",
          "__rmoImport",
          "__rmoResolve",
          "__rmoMeta",
          code + "\n//# sourceURL=" + filename
        );
        fn.call(mod.exports, mod.exports, localRequire, mod, filename, dir, w, processObj, Buffer, localImport, localResolve, localMeta);
      }
      mod.loaded = true;
      return mod.exports;
    } catch (e) {
      delete cache[filename];
      throw e;
    }
  };

  const warnedModules = new Set<string>();
  // Modules that only offer limited/placeholder behavior in the browser still
  // surface a compatibility diagnostic the first time they are required.
  const partialNodeModules = new Set(["child_process", "dgram", "wasi"]);
  const requireFrom = (name: string, baseDir?: string, ctx?: ModuleLoadContext): any => {
    const original = String(name);
    const key = original.replace(/^node:/, "");
    if (key === "worker_threads" && ctx && ctx.threadsModule) return ctx.threadsModule;
    if (key in directModules) {
      if (partialNodeModules.has(key) && !warnedModules.has(key)) {
        warnedModules.add(key);
        warn(`不支持的 Node 模块：${original}（仅提供兼容占位实现）`);
      }
      return directModules[key];
    }
    const resolved = resolveModuleFile(key, baseDir);
    if (resolved) {
      try {
        return loadLocalModule(resolved, ctx);
      } catch (e: any) {
        const message = e && e.message ? String(e.message) : String(e);
        if (!warnedModules.has("local:" + original)) {
          warnedModules.add("local:" + original);
          warn(`无法加载本地模块：${original}（${message}）`);
        }
        return lazyStub(original);
      }
    }
    if (!warnedModules.has(key)) {
      warnedModules.add(key);
      warn(`不支持的 Node 模块：${original}（已使用空实现兜底）`);
    }
    return lazyStub(key);
  };
  const requireFn: any = (name: string) => requireFrom(name);
  requireFn.resolve = Object.assign((name: string) => resolveModuleFile(String(name)) ?? String(name), { paths: () => [] });
  requireFn.cache = moduleCache;

  w.require = requireFn;
  w.process = processObj;
  w.nw = nw;
  w.global = window;
  w.Buffer = Buffer;
  try {
    w.chrome = w.chrome || {};
    w.chrome.runtime = Object.assign(w.chrome.runtime || {}, { reload: () => location.reload(), id: "rmo-browser-runtime" });
  } catch {
    try {
      Object.defineProperty(w, "chrome", { value: { runtime: { reload: () => location.reload() } }, configurable: true });
    } catch {
      /* ignore */
    }
  }
  try {
    if (typeof w.__dirname === "undefined") w.__dirname = boot.virtual.webroot;
    if (typeof w.__filename === "undefined") w.__filename = virtualFilename;
  } catch {
    /* ignore */
  }

  return { nw, process: processObj, require: requireFn };
}
