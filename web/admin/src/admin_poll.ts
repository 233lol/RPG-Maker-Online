// Shared helpers for admin views that poll background jobs. Polling should
// pause while the tab is hidden and slow down for long-running jobs instead
// of keeping a fixed interval alive forever.

export function documentHidden(): boolean {
  return typeof document !== "undefined" && document.visibilityState === "hidden";
}

export function waitForVisiblePollDelay(delayMs: number): Promise<void> {
  const delay = Math.max(0, Math.round(delayMs));
  return new Promise<void>((resolve) => {
    let timer: ReturnType<typeof setTimeout> | null = null;
    const cleanup = () => {
      if (timer !== null) clearTimeout(timer);
      timer = null;
      if (typeof document !== "undefined") document.removeEventListener("visibilitychange", onVisibility);
    };
    const finish = () => {
      cleanup();
      resolve();
    };
    const schedule = () => {
      if (documentHidden()) return;
      timer = setTimeout(finish, delay);
    };
    const onVisibility = () => {
      if (documentHidden()) {
        if (timer !== null) clearTimeout(timer);
        timer = null;
        return;
      }
      if (timer === null) schedule();
    };
    if (typeof document !== "undefined") document.addEventListener("visibilitychange", onVisibility);
    schedule();
  });
}

export function backoffPollDelay(attempt: number, baseMs: number, maxMs: number): number {
  return Math.min(maxMs, Math.round(baseMs * (1 + Math.min(attempt, 8) * 0.25)));
}
