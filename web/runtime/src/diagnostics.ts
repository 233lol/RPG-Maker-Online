// Batched runtime diagnostics reporting, console capture and lightweight FPS meter.

export type DiagLevel = "error" | "warn" | "info";

export interface DiagEvent {
  level: DiagLevel;
  message: string;
}

export interface DiagnosticsOptions {
  maxUnique?: number;
  batchSize?: number;
  flushMs?: number;
  maxQueue?: number;
  fetchImpl?: typeof fetch;
  beacon?: (url: string, data: any) => boolean;
}

export class DiagnosticsReporter {
  private seen = new Set<string>();
  private queue: DiagEvent[] = [];
  private timer: any = null;
  private retryDelay = 0;
  private flushing = false;

  constructor(
    private apiBase: string,
    private options: DiagnosticsOptions = {}
  ) {}

  report(level: DiagLevel, message: string) {
    const msg = String(message || "").slice(0, 1500);
    if (!msg) return;
    const key = level + ":" + msg;
    const maxUnique = this.options.maxUnique ?? 120;
    if (this.seen.has(key) || this.seen.size >= maxUnique) return;
    this.seen.add(key);
    this.queue.push({ level, message: msg });
    const maxQueue = this.options.maxQueue ?? 200;
    if (this.queue.length > maxQueue) this.queue.shift();
    if (this.queue.length >= (this.options.batchSize ?? 12)) {
      void this.flush();
    } else {
      this.schedule(this.options.flushMs ?? 2000);
    }
  }

  pendingCount() {
    return this.queue.length;
  }

  private schedule(delay: number) {
    if (this.timer !== null) return;
    this.timer = setTimeout(() => {
      this.timer = null;
      void this.flush();
    }, delay);
  }

  async flush(): Promise<void> {
    if (this.timer !== null) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    if (!this.queue.length || this.flushing) return;
    this.flushing = true;
    try {
      while (this.queue.length) {
        const batch = this.queue.splice(0, this.queue.length);
        const fetchImpl = this.options.fetchImpl || (typeof fetch !== "undefined" ? (fetch as any).bind(globalThis) : null);
        if (!fetchImpl) {
          this.queue.unshift(...batch);
          return;
        }
        try {
          const payload = JSON.stringify({ events: batch });
          const init: RequestInit = {
            method: "POST",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json" },
            body: payload,
          };
          if (payload.length < 60 * 1024) (init as any).keepalive = true;
          const res = await fetchImpl(this.apiBase + "/events", init);
          if (res && res.ok === false) throw new Error(`HTTP ${res.status}`);
          this.retryDelay = 0;
        } catch {
          const maxQueue = this.options.maxQueue ?? 200;
          const remaining = this.queue.splice(0, this.queue.length);
          this.queue = [];
          for (const ev of [...batch, ...remaining]) {
            if (this.queue.length >= maxQueue) break;
            this.queue.push(ev);
          }
          this.retryDelay = Math.min(Math.max(1000, this.retryDelay * 2), 15000);
          this.schedule(this.retryDelay);
          return;
        }
      }
    } finally {
      this.flushing = false;
    }
  }

  flushBeacon(): boolean {
    if (this.timer !== null) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    if (!this.queue.length) return false;
    const events = this.queue.splice(0, this.queue.length);
    const payload = JSON.stringify({ events });
    let delivered = false;
    try {
      if (this.options.beacon) delivered = !!this.options.beacon(this.apiBase + "/events", payload);
      else {
        const nav: any = typeof navigator !== "undefined" ? navigator : null;
        if (nav && typeof nav.sendBeacon === "function") {
          const blob = typeof Blob !== "undefined" ? new Blob([payload], { type: "application/json" }) : payload;
          delivered = !!nav.sendBeacon(this.apiBase + "/events", blob);
        }
      }
    } catch {
      delivered = false;
    }
    if (!delivered) {
      const maxQueue = this.options.maxQueue ?? 200;
      const restored = [...events, ...this.queue].slice(0, maxQueue);
      this.queue = restored;
    }
    return delivered;
  }

  reset() {
    if (this.timer !== null) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    this.queue = [];
    this.seen.clear();
    this.retryDelay = 0;
  }
}

export function formatConsoleArgs(args: any[]): string {
  return args
    .map((a) => {
      if (typeof a === "string") return a;
      if (a instanceof Error) return a.stack || a.message || String(a);
      try {
        const json = JSON.stringify(a);
        return json === undefined ? String(a) : json;
      } catch {
        return String(a);
      }
    })
    .join(" ");
}

export function installConsoleCapture(
  reporter: DiagnosticsReporter,
  target: any = typeof console !== "undefined" ? console : null
): () => void {
  if (!target) return () => {};
  const originalError = typeof target.error === "function" ? target.error.bind(target) : null;
  const originalWarn = typeof target.warn === "function" ? target.warn.bind(target) : null;
  const makeCachedFormatter = () => {
    let cachedArgs: any[] | null = null;
    let cachedText = "";
    return (args: any[]): string => {
      if (cachedArgs && cachedArgs.length === args.length && args.every((a, i) => a === cachedArgs![i])) {
        return cachedText;
      }
      const text = formatConsoleArgs(args);
      cachedArgs = args.slice();
      cachedText = text;
      return text;
    };
  };
  const formatError = makeCachedFormatter();
  const formatWarn = makeCachedFormatter();
  if (originalError) {
    target.error = (...args: any[]) => {
      try {
        originalError(...args);
      } catch {
        /* ignore */
      }
      try {
        reporter.report("error", "console.error: " + formatError(args));
      } catch {
        /* ignore */
      }
    };
  }
  if (originalWarn) {
    target.warn = (...args: any[]) => {
      try {
        originalWarn(...args);
      } catch {
        /* ignore */
      }
      try {
        const msg = formatWarn(args);
        if (!msg.startsWith("[RMO]")) reporter.report("warn", "console.warn: " + msg);
      } catch {
        /* ignore */
      }
    };
  }
  return () => {
    if (originalError) target.error = originalError;
    if (originalWarn) target.warn = originalWarn;
  };
}

export class FpsMeter {
  private frames = 0;
  private windowStart: number | null = null;
  private fps = 0;

  tick(now: number = typeof performance !== "undefined" ? performance.now() : Date.now()) {
    if (this.windowStart === null) {
      this.windowStart = now;
      return;
    }
    this.frames++;
    const elapsed = now - this.windowStart;
    if (elapsed >= 1000) {
      this.fps = Math.round((this.frames * 1000) / elapsed);
      this.frames = 0;
      this.windowStart = now;
    }
  }

  get value(): number {
    return this.fps;
  }

  reset() {
    this.frames = 0;
    this.windowStart = null;
    this.fps = 0;
  }
}

export interface RuntimeDiagnosticsEnvironment {
  userAgent?: string;
  language?: string;
  deviceMemory?: number | null;
  hardwareConcurrency?: number | null;
  screen?: string;
}

export function formatRuntimeDiagnostics(metrics: any, env: RuntimeDiagnosticsEnvironment = {}): string {
  const report: Record<string, any> = {
    runtimeVersion: (env as any).runtimeVersion ?? metrics?.version,
    ...metrics,
    environment: {
      userAgent: env.userAgent ?? null,
      language: env.language ?? null,
      deviceMemory: env.deviceMemory ?? null,
      hardwareConcurrency: env.hardwareConcurrency ?? null,
      screen: env.screen ?? null,
    },
  };
  try {
    return JSON.stringify(report, null, 2);
  } catch {
    return String(report);
  }
}
