// Fullscreen helpers shared by the runtime quick button, settings panel and
// per-game auto-fullscreen controller. Handles the standard and WebKit APIs.

export function isDisplayFullscreen(win?: any): boolean {
  try {
    const w = win || (typeof window !== "undefined" ? window : null);
    return !!(w && typeof w.matchMedia === "function" && w.matchMedia("(display-mode: fullscreen)").matches);
  } catch {
    return false;
  }
}

export function fullscreenElement(doc?: any): any {
  const d = doc || (typeof document !== "undefined" ? document : null);
  if (!d) return null;
  return d.fullscreenElement || d.webkitFullscreenElement || null;
}

export function isFullscreen(doc?: any): boolean {
  return !!fullscreenElement(doc);
}

export function fullscreenSupported(doc?: any): boolean {
  const d = doc || (typeof document !== "undefined" ? document : null);
  if (!d) return false;
  const el = d.documentElement;
  return !!(
    (el && (typeof el.requestFullscreen === "function" || typeof el.webkitRequestFullscreen === "function")) ||
    typeof d.exitFullscreen === "function" ||
    typeof d.webkitExitFullscreen === "function"
  );
}

export async function enterFullscreen(doc?: any): Promise<boolean> {
  const d = doc || (typeof document !== "undefined" ? document : null);
  if (!d) return false;
  if (isFullscreen(d)) return true;
  const el = d.documentElement;
  try {
    if (el && typeof el.requestFullscreen === "function") {
      await el.requestFullscreen();
      return true;
    }
    if (el && typeof el.webkitRequestFullscreen === "function") {
      el.webkitRequestFullscreen();
      return true;
    }
  } catch {
    return false;
  }
  return false;
}

export async function exitFullscreen(doc?: any): Promise<boolean> {
  const d = doc || (typeof document !== "undefined" ? document : null);
  if (!d) return false;
  if (!isFullscreen(d)) return true;
  try {
    if (typeof d.exitFullscreen === "function") {
      await d.exitFullscreen();
      return true;
    }
    if (typeof d.webkitExitFullscreen === "function") {
      d.webkitExitFullscreen();
      return true;
    }
  } catch {
    return false;
  }
  return false;
}

export interface FullscreenControllerOptions {
  doc?: any;
  win?: any;
  isDisplayFullscreen?: () => boolean;
  /** Return true for events that should not trigger the pending auto-fullscreen retry. */
  ignoreEvent?: (event: any) => boolean;
  onStateChange?: (fullscreen: boolean, available: boolean) => void;
  onWantChange?: (wantFullscreen: boolean) => void;
}

export class FullscreenController {
  private doc: any;
  private win: any;
  private displayModeCheck: () => boolean;
  private ignoreEvent?: (event: any) => boolean;
  private wanted = false;
  private requesting = false;
  private leaving = false;
  private wasFullscreen = false;
  private retryArmed = false;
  private retryTimer: any = null;
  onStateChange?: (fullscreen: boolean, available: boolean) => void;
  onWantChange?: (wantFullscreen: boolean) => void;

  constructor(opts: FullscreenControllerOptions = {}) {
    this.doc = opts.doc || (typeof document !== "undefined" ? document : null);
    this.win = opts.win || (typeof window !== "undefined" ? window : null);
    this.displayModeCheck = opts.isDisplayFullscreen || (() => isDisplayFullscreen(this.win));
    this.ignoreEvent = opts.ignoreEvent;
    this.onStateChange = opts.onStateChange;
    this.onWantChange = opts.onWantChange;
    this.wasFullscreen = this.isFullscreen();
    try {
      this.doc?.addEventListener?.("fullscreenchange", this.onFullscreenChange);
      this.doc?.addEventListener?.("webkitfullscreenchange", this.onFullscreenChange);
      this.win?.addEventListener?.("pagehide", this.onLeaving);
      this.win?.addEventListener?.("beforeunload", this.onLeaving);
    } catch {
      /* non-browser or restricted environment */
    }
  }

  isFullscreen(): boolean {
    return isFullscreen(this.doc);
  }

  available(): boolean {
    if (this.displayModeCheck()) return false;
    return fullscreenSupported(this.doc);
  }

  wantsFullscreen(): boolean {
    return this.wanted;
  }

  /** Apply the persisted per-game preference. Only false -> true attempts to enter. */
  setWanted(want: boolean): void {
    const prev = this.wanted;
    this.wanted = !!want;
    if (!this.wanted) this.cancelRetry();
    this.emitState();
    if (this.wanted && !prev) {
      if (!this.leaving && this.available() && !this.isFullscreen()) void this.tryEnter(true);
    }
  }

  markLeaving(): void {
    this.leaving = true;
    this.cancelRetry();
  }

  async toggle(): Promise<boolean> {
    if (!this.available()) return false;
    if (this.isFullscreen()) {
      const prev = this.wanted;
      this.wanted = false;
      this.cancelRetry();
      this.emitState();
      if (prev) this.notifyWant(false);
      await exitFullscreen(this.doc);
      this.emitState();
      return !this.isFullscreen();
    }
    const prev = this.wanted;
    this.wanted = true;
    this.cancelRetry();
    this.emitState();
    if (!prev) this.notifyWant(true);
    const ok = await this.tryEnter(false);
    this.emitState();
    return ok;
  }

  private notifyWant(want: boolean) {
    try {
      this.onWantChange?.(want);
    } catch {
      /* ignore listener errors */
    }
  }

  private emitState() {
    try {
      this.onStateChange?.(this.isFullscreen(), this.available());
    } catch {
      /* ignore listener errors */
    }
  }

  private async tryEnter(armOnFail: boolean): Promise<boolean> {
    if (!this.available() || this.isFullscreen()) return this.isFullscreen();
    if (this.requesting) return false;
    this.requesting = true;
    const ok = await enterFullscreen(this.doc).catch(() => false);
    this.requesting = false;
    this.emitState();
    if (!ok && armOnFail && this.wanted && !this.leaving) this.armGestureRetry();
    return ok;
  }

  private armGestureRetry() {
    if (this.retryArmed || !this.wanted || this.leaving || !this.available() || this.isFullscreen()) return;
    if (!this.win || typeof this.win.addEventListener !== "function") return;
    this.retryArmed = true;
    try {
      const opts: any = { capture: true, passive: true };
      this.win.addEventListener("pointerup", this.onGesture, opts);
      this.win.addEventListener("touchend", this.onGesture, opts);
      this.win.addEventListener("keydown", this.onGesture, opts);
    } catch {
      this.retryArmed = false;
    }
  }

  private detachGestureRetry() {
    if (!this.retryArmed) return;
    this.retryArmed = false;
    try {
      this.win?.removeEventListener?.("pointerup", this.onGesture, true);
      this.win?.removeEventListener?.("touchend", this.onGesture, true);
      this.win?.removeEventListener?.("keydown", this.onGesture, true);
    } catch {
      /* ignore */
    }
  }

  private cancelRetry() {
    this.detachGestureRetry();
    if (this.retryTimer !== null) {
      try {
        clearTimeout(this.retryTimer);
      } catch {
        /* ignore */
      }
      this.retryTimer = null;
    }
  }

  private onGesture = (ev?: any) => {
    if (this.retryTimer !== null) return;
    if (!this.wanted || this.leaving || this.isFullscreen() || !this.available()) {
      this.cancelRetry();
      return;
    }
    // Synthetic key events from the touch pad/gamepad bridge must not count
    // as the user gesture that enters fullscreen (and must not disturb held
    // controller keys by triggering a focus/fullscreen transition).
    if (ev && ev.isTrusted === false) return;
    if (this.ignoreEvent) {
      try {
        if (this.ignoreEvent(ev)) return;
      } catch {
        /* ignore predicate errors */
      }
    }
    // Defer so click handlers have finished before the auto request runs.
    try {
      this.retryTimer = setTimeout(() => {
        this.retryTimer = null;
        this.detachGestureRetry();
        if (!this.wanted || this.leaving || this.isFullscreen() || !this.available() || this.requesting) return;
        void this.tryEnter(false);
      }, 0);
    } catch {
      /* ignore */
    }
  };

  private onFullscreenChange = () => {
    const full = this.isFullscreen();
    const prev = this.wasFullscreen;
    this.wasFullscreen = full;
    if (full) {
      this.cancelRetry();
    } else if (prev && !this.leaving && this.wanted) {
      // The user left fullscreen with Esc/browser UI: remember the choice for
      // this game so the next launch stays windowed until re-enabled.
      this.wanted = false;
      this.cancelRetry();
      this.notifyWant(false);
    }
    this.emitState();
  };

  private onLeaving = () => {
    this.markLeaving();
  };

  destroy() {
    this.cancelRetry();
    try {
      this.doc?.removeEventListener?.("fullscreenchange", this.onFullscreenChange);
      this.doc?.removeEventListener?.("webkitfullscreenchange", this.onFullscreenChange);
      this.win?.removeEventListener?.("pagehide", this.onLeaving);
      this.win?.removeEventListener?.("beforeunload", this.onLeaving);
    } catch {
      /* ignore */
    }
  }
}
