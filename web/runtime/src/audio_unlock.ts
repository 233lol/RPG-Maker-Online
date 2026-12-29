// Unlock browser audio after a real user activation.
//
// Android Chrome follows the HTML user-activation rules strictly: for touch
// input only `pointerup`/`touchend` (not `pointerdown`/`touchstart`) grants
// activation. RPG Maker creates/suspends its AudioContext during boot, and the
// runtime's shadow-host controls stop propagation before the engine's own
// bubble-phase `touchend` handler on document, so the runtime must listen in
// the capture phase and keep retrying instead of unlocking only once.

export interface AudioHintTarget {
  showAudioHint(): void;
  hideAudioHint(): void;
}

export interface AudioUnlockHandle {
  /** Attempts to resume suspended AudioContexts and replay blocked media. */
  unlock(): void;
  /** True while autoplay is still blocking some audio. */
  isLocked(): boolean;
  contexts: any[];
  pendingMedia: any[];
}

function isNotAllowedError(err: any): boolean {
  return !!err && (err.name === "NotAllowedError" || /user gesture|interact/i.test(String(err.message || "")));
}

export function installAudioUnlock(win: any, doc: any, getHint: () => AudioHintTarget | null): AudioUnlockHandle {
  const contexts: any[] = [];
  const pendingMedia: any[] = [];
  let gestureSeen = false;

  const pruneContexts = () => {
    for (let i = contexts.length - 1; i >= 0; i--) {
      const ctx = contexts[i];
      if (!ctx || ctx.state !== "closed") continue;
      try {
        if (typeof ctx.removeEventListener === "function") ctx.removeEventListener("statechange", pruneContexts);
      } catch {
        /* ignore */
      }
      contexts.splice(i, 1);
    }
  };

  const swallow = (p: any) => {
    if (p && typeof p.then === "function") {
      try {
        p.then(
          () => {},
          () => {}
        );
      } catch {
        /* ignore */
      }
    }
  };

  const tryResume = (ctx: any) => {
    try {
      if (!ctx || ctx.state === "running" || ctx.state === "closed" || typeof ctx.resume !== "function") return;
      swallow(ctx.resume());
    } catch {
      /* ignore */
    }
  };

  const kicked = typeof win.WeakSet === "function" ? new win.WeakSet() : null;
  const kick = (ctx: any) => {
    try {
      if (!ctx || ctx.state === "closed") return;
      if (kicked && kicked.has(ctx)) return;
      if (typeof ctx.createBuffer !== "function" || typeof ctx.createBufferSource !== "function") return;
      if (kicked) kicked.add(ctx);
      const buffer = ctx.createBuffer(1, 1, 22050);
      const source = ctx.createBufferSource();
      source.buffer = buffer;
      if (typeof source.connect === "function" && ctx.destination) source.connect(ctx.destination);
      if (typeof source.start === "function") source.start(0);
    } catch {
      /* ignore */
    }
  };

  const tryPlay = (el: any) => {
    try {
      swallow(el?.play?.());
    } catch {
      /* ignore */
    }
  };

  const forgetMedia = (el: any) => {
    try {
      const idx = pendingMedia.indexOf(el);
      if (idx >= 0) pendingMedia.splice(idx, 1);
    } catch {
      /* ignore */
    }
  };
  try {
    const mediaProto: any = win.HTMLMediaElement ? win.HTMLMediaElement.prototype : null;
    if (mediaProto && typeof mediaProto.play === "function" && !mediaProto.__rmoWrapped) {
      const originalPlay = mediaProto.play;
      mediaProto.play = function (this: any, ...args: any[]) {
        const result = originalPlay.apply(this, args);
        if (result && typeof result.then === "function") {
          result.then(
            () => forgetMedia(this),
            (err: any) => {
              if (isNotAllowedError(err)) {
                try {
                  if (!pendingMedia.includes(this)) pendingMedia.push(this);
                } catch {
                  /* ignore */
                }
              }
            }
          );
        }
        return result;
      };
      if (typeof mediaProto.pause === "function") {
        const originalPause = mediaProto.pause;
        mediaProto.pause = function (this: any, ...args: any[]) {
          forgetMedia(this);
          return originalPause.apply(this, args);
        };
      }
      mediaProto.__rmoWrapped = true;
    }
  } catch {
    /* ignore */
  }

  try {
    const OrigAudioContext: any = win.AudioContext || win.webkitAudioContext;
    if (typeof OrigAudioContext === "function") {
      const WrappedAudioContext: any = function (this: any, ...args: any[]) {
        const ctx = new OrigAudioContext(...args);
        try {
          pruneContexts();
          contexts.push(ctx);
          try {
            if (typeof ctx.addEventListener === "function") ctx.addEventListener("statechange", pruneContexts);
          } catch {
            /* ignore */
          }
          // If activation already happened, lazily-created contexts should not
          // stay suspended forever waiting for another gesture.
          if (gestureSeen) tryResume(ctx);
        } catch {
          /* ignore */
        }
        return ctx;
      };
      WrappedAudioContext.prototype = OrigAudioContext.prototype;
      try {
        Object.setPrototypeOf(WrappedAudioContext, OrigAudioContext);
      } catch {
        /* ignore */
      }
      win.AudioContext = WrappedAudioContext;
      if (win.webkitAudioContext) win.webkitAudioContext = WrappedAudioContext;
    }
  } catch {
    /* ignore */
  }

  const isLocked = () => {
    pruneContexts();
    return pendingMedia.length > 0 || contexts.some((ctx) => !!ctx && ctx.state !== "running" && ctx.state !== "closed");
  };

  let hintTimer: any = null;
  let hintInterval: any = null;
  let hideTimer: any = null;
  let hintVisible = false;
  const stopHintPolling = () => {
    if (hintInterval !== null) {
      try {
        if (typeof win.clearInterval === "function") win.clearInterval(hintInterval);
      } catch {
        /* ignore */
      }
      hintInterval = null;
    }
    if (hintTimer !== null) {
      try {
        if (typeof win.clearTimeout === "function") win.clearTimeout(hintTimer);
      } catch {
        /* ignore */
      }
      hintTimer = null;
    }
    if (hideTimer !== null) {
      try {
        if (typeof win.clearTimeout === "function") win.clearTimeout(hideTimer);
      } catch {
        /* ignore */
      }
      hideTimer = null;
    }
  };

  const hideIfRunning = () => {
    if (!isLocked()) {
      hintVisible = false;
      try {
        getHint()?.hideAudioHint();
      } catch {
        /* ignore */
      }
      // Once a real gesture unlocked audio there is nothing left to poll for;
      // later contexts created after activation are resumed in the wrapper.
      if (gestureSeen) stopHintPolling();
    }
  };

  const scheduleHideCheck = () => {
    if (hideTimer !== null || typeof win.setTimeout !== "function") return;
    try {
      hideTimer = win.setTimeout(() => {
        hideTimer = null;
        hideIfRunning();
      }, 400);
    } catch {
      hideTimer = null;
    }
  };

  const unlock = () => {
    gestureSeen = true;
    const locked = isLocked();
    if (locked || hintVisible) {
      if (locked) {
        for (const ctx of contexts) {
          tryResume(ctx);
          kick(ctx);
        }
        for (const el of pendingMedia.splice(0)) tryPlay(el);
      }
      // resume()/play() settle asynchronously; re-check shortly after so the
      // hint hides, without scheduling a timer on every later gesture.
      scheduleHideCheck();
    }
  };

  const onGesture = (e?: any) => {
    if (e && e.isTrusted === false) return;
    // Activation for mouse happens on pointerdown, but touch/pen activation
    // only happens on pointerup/touchend. Don't consume the gesture early.
    if (e && e.type === "pointerdown" && e.pointerType && e.pointerType !== "mouse") return;
    unlock();
  };

  for (const type of ["pointerdown", "pointerup", "mousedown", "touchend", "click", "keydown"]) {
    try {
      doc.addEventListener(type, onGesture, { capture: true, passive: true });
    } catch {
      try {
        doc.addEventListener(type, onGesture, true);
      } catch {
        /* ignore */
      }
    }
  }

  const checkAudioHint = () => {
    hintTimer = null;
    try {
      const hint = getHint();
      if (!hint) return;
      if (isLocked()) {
        if (!hintVisible) {
          hintVisible = true;
          hint.showAudioHint();
        }
      } else {
        if (hintVisible) {
          hintVisible = false;
          hint.hideAudioHint();
        }
        if (gestureSeen) stopHintPolling();
      }
    } catch {
      /* ignore */
    }
  };
  try {
    if (typeof win.setTimeout === "function") {
      hintTimer = win.setTimeout(checkAudioHint, 600);
    }
    if (typeof win.setInterval === "function") {
      hintInterval = win.setInterval(checkAudioHint, 1200);
    }
  } catch {
    /* ignore */
  }

  return { unlock, isLocked, contexts, pendingMedia };
}
