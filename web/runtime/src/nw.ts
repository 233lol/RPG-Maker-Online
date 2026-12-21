import { Buffer } from "buffer";
import pathModule from "./path";
import { cryptoShim } from "./crypto";
import { querystringShim, urlShim } from "./url_shim";
import * as streamShim from "./stream";
import { zlibShim } from "./zlib";
import { httpShim, httpsShim, netShim, tlsShim, dnsShim } from "./net_shim";

export interface ShimHooks {
  quit: () => void;
  warn: (message: string) => void;
}

function lazyStub(moduleName: string): any {
  const fn: any = function () {
    return lazyStub(moduleName);
  };
  return new Proxy(fn, {
    get(target, prop) {
      if (prop === "then") return undefined;
      if (prop === Symbol.toPrimitive) return () => 0;
      if (prop === Symbol.iterator) return undefined;
      if (prop === "toJSON") return () => ({});
      if (prop === "prototype") return target.prototype;
      return lazyStub(moduleName);
    },
    apply() {
      return lazyStub(moduleName);
    },
    construct() {
      return {};
    },
  });
}

class SimpleEmitter {
  private listeners = new Map<string, Function[]>();
  on(event: string, fn: Function) {
    const arr = this.listeners.get(event) || [];
    arr.push(fn);
    this.listeners.set(event, arr);
    return this;
  }
  once(event: string, fn: Function) {
    const wrap = (...args: any[]) => {
      this.removeListener(event, wrap);
      fn(...args);
    };
    return this.on(event, wrap);
  }
  addListener(event: string, fn: Function) {
    return this.on(event, fn);
  }
  prependListener(event: string, fn: Function) {
    const arr = this.listeners.get(event) || [];
    arr.unshift(fn);
    this.listeners.set(event, arr);
    return this;
  }
  prependOnceListener(event: string, fn: Function) {
    const wrap = (...args: any[]) => {
      this.removeListener(event, wrap);
      fn(...args);
    };
    return this.prependListener(event, wrap);
  }
  removeListener(event: string, fn: Function) {
    const arr = this.listeners.get(event) || [];
    this.listeners.set(event, arr.filter((f) => f !== fn));
    return this;
  }
  off(event: string, fn: Function) {
    return this.removeListener(event, fn);
  }
  listenerCount(event: string) {
    return (this.listeners.get(event) || []).length;
  }
  eventNames() {
    return Array.from(this.listeners.keys());
  }
  setMaxListeners() {
    return this;
  }
  getMaxListeners() {
    return 0;
  }
  emit(event: string, ...args: any[]) {
    for (const fn of [...(this.listeners.get(event) || [])]) {
      try {
        fn(...args);
      } catch (e) {
        console.error(e);
      }
    }
    return true;
  }
  removeAllListeners(event?: string) {
    if (event) this.listeners.delete(event);
    else this.listeners.clear();
    return this;
  }
}

export function installShims(
  boot: any,
  fsModule: any,
  hooks: ShimHooks
): { nw: any; process: any; require: (name: string) => any } {
  const w = window as any;
  const warn = hooks.warn;
  const virtualFilename = boot.virtual.webroot.replace(/\/+$/, "") + "/index.html";

  // ---------- nw / nw.gui ----------
  const closeHandlers: Function[] = [];
  const win: any = {
    title: boot.game?.name || "RPG Maker Game",
    x: 0, y: 0, width: window.innerWidth, height: window.innerHeight,
    menu: null,
    on(event: string, fn: Function) {
      if (event === "close") closeHandlers.push(fn);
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
    show() {}, hide() {}, focus() { try { window.focus(); } catch { /* ignore */ } }, blur() {},
    minimize() {}, maximize() {}, unmaximize() {}, restore() {}, resizeTo() {}, moveTo() {},
    setAlwaysOnTop() {}, setResizable() {}, setVisible() {}, setShowInTaskbar() {},
    isDevToolsOpen() { return false; },
    showDevTools() { warn("DevTools are not available inside the browser game runtime"); },
    closeDevTools() {},
    reload() { location.reload(); },
    reloadIgnoringCache() { location.reload(); },
    enterFullscreen() { try { document.documentElement.requestFullscreen?.(); } catch { /* ignore */ } },
    leaveFullscreen() { try { document.exitFullscreen?.(); } catch { /* ignore */ } },
    toggleFullscreen() {
      if (document.fullscreenElement) win.leaveFullscreen();
      else win.enterFullscreen();
    },
    isFullscreen() { return !!document.fullscreenElement; },
    close(force?: boolean) {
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
      let child: any = null;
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

  const AppNS: any = {
    argv: [],
    fullArgv: [],
    dataPath: boot.virtual.webroot.replace(/\/+$/, "") + "/cheat-settings",
    startPath: boot.virtual.root,
    Manifest: { name: boot.game?.name || "game", main: "index.html", window: { title: boot.game?.name || "" } },
    quit() { hooks.quit(); },
    closeAllWindows() { hooks.quit(); },
    crash() {},
    clearCache() {},
    getProxyForURL() { return ""; },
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
          try { void navigator.clipboard?.writeText(clipboardText); } catch { /* ignore */ }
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
  const nw: any = {
    App: AppNS, Window: WindowNS, Shell: ShellNS, Clipboard: ClipboardNS,
    Menu: NwMenu, MenuItem: NwMenuItem, Tray: NwTray, Shortcut: NwShortcut,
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
  const processObj: any = {
    title: "browser",
    browser: false,
    type: "renderer",
    platform: "win32",
    arch: "x64",
    argv: [],
    execArgv: [],
    env: {},
    pid: 1,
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
    cwd: () => "/rpg",
    chdir: () => {},
    nextTick: (fn: Function, ...args: any[]) => queueMicrotask(() => fn(...args)),
    exit: () => hooks.quit(),
    abort: () => hooks.quit(),
    on: () => processObj,
    once: () => processObj,
    off: () => processObj,
    removeListener: () => processObj,
    emit: () => false,
    hrtime: Object.assign((prev?: [number, number]) => {
      const t = performance.now() / 1000;
      return [Math.floor(t), Math.floor((t % 1) * 1e9)];
    }, { bigint: () => BigInt(Math.floor(performance.now() * 1e6)) }),
    memoryUsage: () => ({ rss: 0, heapTotal: 0, heapUsed: 0, external: 0 }),
    uptime: () => performance.now() / 1000,
  };

  // ---------- built-in modules ----------
  const os = {
    EOL: "\n", platform: () => "win32", arch: () => "x64", type: () => "Windows_NT", release: () => "10.0.0",
    tmpdir: () => "/tmp", homedir: () => "/home/player", cpus: () => [], totalmem: () => 8 * 1024 ** 3,
    freemem: () => 4 * 1024 ** 3, hostname: () => "browser", endianness: () => "LE",
  };
  const util = {
    inherits(ctor: any, superCtor: any) {
      ctor.super_ = superCtor;
      Object.setPrototypeOf(ctor.prototype, superCtor.prototype);
    },
    format(...args: any[]) {
      return args.map((a) => (typeof a === "string" ? a : (() => { try { return JSON.stringify(a); } catch { return String(a); } })())).join(" ");
    },
    inspect(v: any) {
      try { return JSON.stringify(v); } catch { return String(v); }
    },
    deprecate(fn: any) { return fn; },
    promisify(fn: any) {
      return (...args: any[]) => new Promise((resolve, reject) => fn(...args, (e: any, r: any) => (e ? reject(e) : resolve(r))));
    },
    types: {},
  };
  const bufferModule = { Buffer, SlowBuffer: Buffer, INSPECT_MAX_BYTES: 50, kMaxLength: 0x7fffffff };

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
    events: { EventEmitter: SimpleEmitter },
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
    process: processObj,
    assert: Object.assign((v: any, msg?: string) => { if (!v) throw new Error(msg || "Assertion failed"); }, { ok(v: any, msg?: string) { if (!v) throw new Error(msg || "Assertion failed"); }, equal(a: any, b: any) { if (a != b) throw new Error("Assertion failed"); }, strictEqual(a: any, b: any) { if (a !== b) throw new Error("Assertion failed"); } }),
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
  const loadLocalModule = (filename: string): any => {
    if (Object.prototype.hasOwnProperty.call(moduleCache, filename)) return moduleCache[filename].exports;
    const mod: any = { id: filename, filename, exports: {}, loaded: false, paths: [] };
    moduleCache[filename] = mod;
    try {
      if (/\.json$/i.test(filename)) {
        mod.exports = JSON.parse(String(fsModule.readFileSync(filename, "utf8")));
      } else {
        let code = String(fsModule.readFileSync(filename, "utf8"));
        // Minimal ESM-to-CommonJS rewrite for simple local modules.
        if (/^\s*(?:import|export)\s/m.test(code)) {
          const exportedNames: string[] = [];
          code = code.replace(/import\.meta\.url/g, JSON.stringify("file://" + filename));
          code = code.replace(
            /^\s*import\s+([\s\S]*?)\s+from\s+["']([^"']+)["'];?/gm,
            (_m, clause: string, spec: string) => {
              const c = clause.trim();
              if (c.startsWith("* as ")) return `const ${c.slice(5).trim()} = require(${JSON.stringify(spec)});`;
              if (c.startsWith("{")) {
                const inner = c.slice(1, -1).replace(/\s+as\s+/g, ": ");
                return `const { ${inner} } = require(${JSON.stringify(spec)});`;
              }
              const parts = c.split(",").map((x) => x.trim()).filter(Boolean);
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
            }
          );
          code = code.replace(/^\s*import\s+["']([^"']+)["'];?/gm, (_m, spec: string) => `require(${JSON.stringify(spec)});`);
          code = code.replace(/^\s*export\s+default\s+/gm, "module.exports.default = ");
          code = code.replace(/^\s*export\s+\{([^}]*)\};?/gm, (_m, names: string) => {
            for (const part of names.split(",")) {
              const p = part.trim();
              if (!p) continue;
              const m2 = /^(\S+)\s+as\s+(\S+)$/.exec(p);
              const local = m2 ? m2[1] : p;
              const remote = m2 ? m2[2] : p;
              exportedNames.push(`${remote}:${local}`);
            }
            return "";
          });
          code = code.replace(
            /^(\s*)export\s+(async\s+function|function|class|const|let|var)\s+([A-Za-z_$][\w$]*)/gm,
            (_m, indent: string, kind: string, name: string) => {
              exportedNames.push(`${name}:${name}`);
              return `${indent}${kind} ${name}`;
            }
          );
          code = code.replace(/^(\s*)export\s+\*\s+from\s+["']([^"']+)["'];?/gm, (_m, _indent: string, spec: string) => `Object.assign(exports, require(${JSON.stringify(spec)}));`);
          if (exportedNames.length) {
            code += "\n" + exportedNames.map((e) => {
              const [remote, local] = e.split(":");
              return remote === local ? `exports.${local} = ${local};` : `exports[${JSON.stringify(remote)}] = ${local};`;
            }).join("\n");
          }
        }
        const dir = pathModule.dirname(filename);
        const localRequire: any = (name: string) => requireFrom(name, dir);
        localRequire.resolve = (name: string) => resolveModuleFile(String(name), dir) ?? String(name);
        localRequire.cache = moduleCache;
        const fn = new Function(
          "exports",
          "require",
          "module",
          "__filename",
          "__dirname",
          "global",
          "process",
          "Buffer",
          code + "\n//# sourceURL=" + filename
        );
        fn.call(mod.exports, mod.exports, localRequire, mod, filename, dir, w, processObj, Buffer);
      }
      mod.loaded = true;
      return mod.exports;
    } catch (e) {
      delete moduleCache[filename];
      throw e;
    }
  };

  const warnedModules = new Set<string>();
  const requireFrom = (name: string, baseDir?: string): any => {
    const original = String(name);
    const key = original.replace(/^node:/, "");
    if (key in directModules) return directModules[key];
    const resolved = resolveModuleFile(key, baseDir);
    if (resolved) {
      try {
        return loadLocalModule(resolved);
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
  requireFn.resolve = (name: string) => resolveModuleFile(String(name)) ?? String(name);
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
    } catch { /* ignore */ }
  }
  try {
    if (typeof w.__dirname === "undefined") w.__dirname = boot.virtual.webroot;
    if (typeof w.__filename === "undefined") w.__filename = virtualFilename;
  } catch { /* ignore */ }

  return { nw, process: processObj, require: requireFn };
}
