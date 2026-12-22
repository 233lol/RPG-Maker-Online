// Small Node-only helpers shared by the self-contained fixture scripts. Kept
// separate from common.mjs so API-only regressions do not require Playwright.
export async function waitForServer(base, child, { timeoutMs = 15000, pathname = "/api/v1/status" } = {}) {
  const deadline = Date.now() + timeoutMs;
  let exited = null;
  if (child.exitCode !== null) exited = child.exitCode;
  else child.once("exit", (code) => (exited = code));
  while (Date.now() < deadline) {
    if (exited !== null) throw new Error(`server exited early with code ${exited}`);
    try {
      const res = await fetch(base + pathname);
      if (res.ok) return;
    } catch {
      /* not listening yet */
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw new Error("server did not become ready");
}
