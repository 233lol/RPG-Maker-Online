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
  "fs",
  "fs/promises",
  "original-fs",
  "util",
  "util/types",
  "assert",
  "assert/strict",
  "string_decoder",
  "constants",
  "punycode",
  "_process",
] as const;

export const WORKER_PURE_MODULE_SET: ReadonlySet<string> = new Set(WORKER_PURE_MODULES);

export const RMO_WORKER_INIT = "rmo-worker-init";
export const RMO_WORKER_POST = "rmo-worker-post";
export const RMO_WORKER_MESSAGE = "rmo-worker-message";
export const RMO_WORKER_ONLINE = "rmo-worker-online";
export const RMO_WORKER_ERROR = "rmo-worker-error";
export const RMO_WORKER_EXIT = "rmo-worker-exit";
export const RMO_WORKER_TERMINATE = "rmo-worker-terminate";
export const RMO_WORKER_WARN = "rmo-worker-warn";
export const RMO_WORKER_SAVE = "rmo-worker-save";

// Extracts every module specifier referenced by CommonJS require() calls and
// ESM static import/export declarations (plus literal dynamic import()).
export function workerModuleSpecifiers(source: string): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  const push = (spec: string) => {
    if (!spec || seen.has(spec)) return;
    seen.add(spec);
    out.push(spec);
  };
  for (const match of source.matchAll(/\brequire\s*\(\s*['"`]([^'"`]+)['"`]\s*\)/g)) push(match[1]);
  for (const match of source.matchAll(/\bimport\s*\(\s*['"`]([^'"`]+)['"`]\s*\)/g)) push(match[1]);
  for (const match of source.matchAll(/\bimport\s+([^;'"]*?)\s+from\s*["']([^"']+)["']/g)) push(match[2]);
  for (const match of source.matchAll(/\bimport\s*["']([^"']+)["']/g)) push(match[1]);
  for (const match of source.matchAll(/\bexport\s+([^;'"]*?)\s+from\s*["']([^"']+)["']/g)) push(match[2]);
  return out;
}

// Returns the reason a worker script cannot run in the parallel Web Worker
// runtime, or null when it can. Parallel workers provide a virtual fs replica
// (assets via same-origin sync XHR, save mutations forwarded to the main
// thread) and transform ESM to CommonJS, so fs and ESM scripts no longer need
// the main-thread fallback.
export function workerParallelBlocker(source: string): string | null {
  if (/\b(?:window|document|nw)\s*[.[]/.test(source)) return "脚本访问 window/document/nw";
  if (/\bnew\s+Worker\s*\(/.test(source)) return "脚本创建嵌套 Worker";
  // Dynamic require/import specifiers cannot be statically bundled.
  if (/\brequire\s*\(\s*(?!['"`])/.test(source)) return "脚本使用动态 require()";
  if (/\bimport\s*\(\s*(?!['"`])/.test(source)) return "脚本使用动态 import()";
  for (const spec of workerModuleSpecifiers(source)) {
    if (spec.startsWith(".") || spec.startsWith("/")) continue;
    const key = spec.replace(/^node:/, "");
    if (!WORKER_PURE_MODULE_SET.has(key)) return `不支持的 Node 模块：${spec}`;
  }
  return null;
}

export function workerSourceParallelSafe(source: string): boolean {
  return workerParallelBlocker(source) === null;
}

export function workerDependencySpecifiers(source: string): string[] {
  return workerModuleSpecifiers(source).filter((spec) => spec.startsWith(".") || spec.startsWith("/"));
}
