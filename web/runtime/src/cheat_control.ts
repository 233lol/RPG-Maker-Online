// The bundled cheat plugin exposes its controller through the mounted Vue
// component, so the runtime settings panel can open it directly without
// depending on keyboard shortcut configuration or focus handling.
export function isCheatMenuAvailable(win: any = typeof window !== "undefined" ? window : null): boolean {
  return !!win && win.__CHEAT_APPLIED__ === true;
}

function findCheatController(win: any): any {
  try {
    const root = win.document && typeof win.document.getElementById === "function" ? win.document.getElementById("app") : null;
    const app = root && root.__vue_app__;
    const vnode = app && app._container ? app._container._vnode : null;
    if (!vnode) return null;
    const seen = new Set<any>();
    const walk = (v: any, depth: number): any => {
      if (!v || typeof v !== "object" || seen.has(v) || depth > 24) return null;
      seen.add(v);
      const inst = v.component;
      if (inst) {
        const proxy = inst.proxy;
        if (proxy && typeof proxy.openCheatModal === "function") return proxy;
        if (proxy && typeof proxy.toggleCheatModal === "function") return proxy;
        const sub = walk(inst.subTree, depth + 1);
        if (sub) return sub;
      }
      if (Array.isArray(v.children)) {
        for (const child of v.children) {
          const found = walk(child, depth + 1);
          if (found) return found;
        }
      }
      return null;
    };
    return walk(vnode, 0);
  } catch {
    return null;
  }
}

export function cheatDiagnostics(win: any = typeof window !== "undefined" ? window : null): string {
  try {
    const doc = win && win.document;
    const app = doc && typeof doc.getElementById === "function" ? doc.getElementById("app") : null;
    const scripts = doc
      ? Array.from(doc.scripts || [])
          .map((s: any) => String((s && s.src) || ""))
          .filter((src) => src.includes("/cheat/"))
          .slice(0, 6)
      : [];
    return JSON.stringify({
      applied: !!(win && win.__CHEAT_APPLIED__),
      loading: !!(win && win.__RPG_CHEAT_UI_PATCH_LOADING__),
      bootCheat: !!(win && win.__RMO_BOOT__ && win.__RMO_BOOT__.cheat),
      controller: !!findCheatController(win),
      open: isCheatMenuOpen(win),
      app: !!app,
      appStyle: app ? String(app.getAttribute("style") || "").slice(0, 120) : "",
      vapp: !!(doc && typeof doc.querySelector === "function" && doc.querySelector("#app .v-application")),
      ready: doc ? doc.readyState : "",
      scripts,
    });
  } catch (e: any) {
    return JSON.stringify({ error: String((e && e.message) || e) });
  }
}

export function isCheatMenuReady(win: any = typeof window !== "undefined" ? window : null): boolean {
  if (!isCheatMenuAvailable(win)) return false;
  if (!win.document) return true;
  return !!findCheatController(win);
}

function makeShortcutEvent(win: any, type: "keydown" | "keyup"): any {
  const Ctor = win.KeyboardEvent || (typeof KeyboardEvent !== "undefined" ? KeyboardEvent : null);
  let ev: any;
  if (Ctor) {
    try {
      ev = new Ctor(type, { key: "c", code: "KeyC", keyCode: 67, which: 67, ctrlKey: true, bubbles: true, cancelable: true });
    } catch {
      ev = new Ctor(type, { key: "c", code: "KeyC", ctrlKey: true, bubbles: true, cancelable: true });
    }
  } else {
    ev = {
      type,
      key: "c",
      code: "KeyC",
      keyCode: 67,
      which: 67,
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
      preventDefault() {},
      stopPropagation() {},
    };
  }
  if (ev.keyCode !== 67) {
    try {
      Object.defineProperty(ev, "keyCode", { value: 67, configurable: true });
    } catch {
      /* ignore */
    }
  }
  if (ev.which !== 67) {
    try {
      Object.defineProperty(ev, "which", { value: 67, configurable: true });
    } catch {
      /* ignore */
    }
  }
  return ev;
}

export function isCheatMenuOpen(win: any = typeof window !== "undefined" ? window : null): boolean {
  try {
    return (
      !!win &&
      !!win.document &&
      typeof win.document.querySelector === "function" &&
      !!win.document.querySelector("#app .cheat-window, .cheat-window")
    );
  } catch {
    return false;
  }
}

export function toggleCheatMenu(win: any = typeof window !== "undefined" ? window : null): boolean {
  if (!isCheatMenuAvailable(win)) return false;
  const controller = findCheatController(win);
  if (controller) {
    try {
      if (isCheatMenuOpen(win)) {
        if (typeof controller.closeCheatModal === "function") {
          controller.closeCheatModal();
          return true;
        }
      } else if (typeof controller.openCheatModal === "function") {
        controller.openCheatModal();
        return true;
      }
      if (typeof controller.toggleCheatModal === "function") {
        controller.toggleCheatModal();
        return true;
      }
    } catch {
      /* fall through to keyboard shortcut */
    }
  }
  return openCheatMenu(win);
}

export function openCheatMenu(win: any = typeof window !== "undefined" ? window : null): boolean {
  if (!isCheatMenuAvailable(win)) return false;
  const controller = findCheatController(win);
  if (controller) {
    try {
      if (typeof controller.openCheatModal === "function") {
        controller.openCheatModal();
      } else {
        controller.toggleCheatModal();
      }
      return true;
    } catch {
      /* fall back to the keyboard shortcut */
    }
  }
  try {
    const target = win.document && win.document.body ? win.document.body : win;
    target.dispatchEvent(makeShortcutEvent(win, "keydown"));
    target.dispatchEvent(makeShortcutEvent(win, "keyup"));
    return true;
  } catch {
    return false;
  }
}

// The RPG Maker engine binds its document input handlers before the cheat UI
// loads, and those bound handlers call preventDefault() for touches whose
// coordinates lie inside the game canvas. Because the cheat overlay covers
// that canvas, mobile browsers suppress click synthesis and touch scrolling on
// cheat controls. Stop these events at the cheat root so they never reach the
// game's document/window listeners (target handlers inside #app still run
// first, so buttons, sliders, drag and native scrolling keep working).
const CHEAT_INPUT_GUARD_EVENTS = ["touchstart", "pointerdown", "mousedown", "click", "dblclick", "wheel"] as const;
const CHEAT_KEYBOARD_GUARD_EVENTS = ["keydown", "keyup", "keypress"] as const;

export function installCheatInputGuard(app: any): boolean {
  if (!app || typeof app.addEventListener !== "function") return false;
  if (app.__rmoInputGuardInstalled) return true;
  app.__rmoInputGuardInstalled = true;
  const stop = (ev: Event) => {
    try {
      ev.stopPropagation();
    } catch {
      /* ignore */
    }
  };
  for (const type of CHEAT_INPUT_GUARD_EVENTS) {
    app.addEventListener(type, stop, false);
  }
  const stopEditableKey = (ev: Event) => {
    try {
      const target: any = ev.target;
      if (!target || !target.tagName) return;
      const tag = String(target.tagName).toUpperCase();
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || target.isContentEditable) {
        ev.stopPropagation();
      }
    } catch {
      /* ignore */
    }
  };
  for (const type of CHEAT_KEYBOARD_GUARD_EVENTS) {
    app.addEventListener(type, stopEditableKey, false);
  }
  return true;
}
