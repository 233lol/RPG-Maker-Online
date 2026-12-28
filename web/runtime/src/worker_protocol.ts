// Shared protocol/allowlist between the main-thread worker_threads shim and
// the bundled parallel Web Worker entry.

export const WORKER_PURE_MODULES = [
  "buffer",
  "path",
  "path/posix",
  "path/win32",
  "events",
  "crypto",
  "zlib",
  "stream",
  "stream/promises",
  "stream/web",
  "stream/consumers",
  "url",
  "querystring",
  "worker_threads",
  "timers",
  "timers/promises",
  "perf_hooks",
  "os",
] as const;

export const WORKER_PURE_MODULE_SET: ReadonlySet<string> = new Set(WORKER_PURE_MODULES);

export const RMO_WORKER_INIT = "rmo-worker-init";
export const RMO_WORKER_POST = "rmo-worker-post";
export const RMO_WORKER_MESSAGE = "rmo-worker-message";
export const RMO_WORKER_ONLINE = "rmo-worker-online";
export const RMO_WORKER_ERROR = "rmo-worker-error";
export const RMO_WORKER_EXIT = "rmo-worker-exit";
export const RMO_WORKER_TERMINATE = "rmo-worker-terminate";

// Returns false when the worker script needs the simulated main-thread runtime
// (virtual fs, NW.js APIs, ESM rewriting, builtins only available there, etc.).
export function workerSourceParallelSafe(source: string): boolean {
  if (/\b(?:import|export)\s/.test(source) || /\bimport\s*\(/.test(source)) return false;
  if (/\b(?:window|document|nw)\s*[\.\[]/.test(source)) return false;
  // Dynamic require/import specifiers cannot be statically bundled.
  if (/\brequire\s*\(\s*(?!['"`])/.test(source)) return false;
  for (const match of source.matchAll(/\brequire\s*\(\s*['"`]([^'"`]+)['"`]\s*\)/g)) {
    const spec = match[1];
    if (spec.startsWith(".") || spec.startsWith("/")) continue;
    const key = spec.replace(/^node:/, "");
    if (!WORKER_PURE_MODULE_SET.has(key)) return false;
  }
  return true;
}

export function workerDependencySpecifiers(source: string): string[] {
  const out: string[] = [];
  for (const match of source.matchAll(/\brequire\s*\(\s*['"`]([^'"`]+)['"`]\s*\)/g)) {
    const spec = match[1];
    if (spec.startsWith(".") || spec.startsWith("/")) out.push(spec);
  }
  return out;
}
