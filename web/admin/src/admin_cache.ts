import { api } from "./api";
import type { AdminInfo, StorageBackendView } from "./types";

// Shares in-flight admin config requests between components mounted in the
// same navigation (for example GameListSection and GameScanSection both need
// the storage backend list on the admin games page).
const inflight = new Map<string, Promise<unknown>>();

function sharedRequest<T>(key: string, load: () => Promise<T>): Promise<T> {
  const existing = inflight.get(key);
  if (existing) return existing as Promise<T>;
  const pending = load().finally(() => {
    if (inflight.get(key) === pending) inflight.delete(key);
  });
  inflight.set(key, pending);
  return pending;
}

export function loadAdminInfo(): Promise<AdminInfo> {
  return sharedRequest("admin/info", () => api<AdminInfo>("/admin/info"));
}

export function loadStorageBackends(): Promise<{
  backends: StorageBackendView[];
  primary_backend_id?: number;
  default_backend_id?: number;
}> {
  return sharedRequest("admin/storage-backends", () =>
    api<{ backends: StorageBackendView[]; primary_backend_id?: number; default_backend_id?: number }>("/admin/storage-backends")
  );
}
