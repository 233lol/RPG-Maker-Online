import { computed, onUnmounted, ref } from "vue";
import type { ComputedRef } from "vue";
import { ElMessage } from "element-plus";
import { api } from "../api";
import { documentHidden } from "../admin_poll";
import type { ArchiveUploadJob, ArchiveUploadSession } from "../types";
import { locale, t } from "../i18n";
import { sha256Blob } from "../sha256";

export function useGameArchiveUpload(options: { maxBytes: ComputedRef<number>; onCreated: () => Promise<void> | void }) {
  const { maxBytes, onCreated } = options;
  interface ArchiveUploadState {
    filename: string;
    phase: "hashing" | "uploading" | "converting" | "done" | "failed";
    uploadPercent: number;
    job: ArchiveUploadJob | null;
    sessionId?: string;
    error?: string;
  }

  const archiveInput = ref<HTMLInputElement | null>(null);
  const archiveUpload = ref<ArchiveUploadState | null>(null);
  let archiveGeneration = 0;
  let archiveUploadXhr: XMLHttpRequest | null = null;
  let archivePollSeq = 0;
  let archivePollInFlight = false;
  let archiveUnmounted = false;
  const archiveBusy = computed(() => {
    const p = archiveUpload.value?.phase;
    return p === "hashing" || p === "uploading" || p === "converting";
  });
  const archivePercent = computed(() => {
    const s = archiveUpload.value;
    if (!s) return 0;
    if (s.phase === "uploading") return s.uploadPercent;
    return s.phase === "converting" || s.phase === "hashing" ? 0 : 100;
  });
  const archiveProgressStatus = computed<"success" | "exception" | undefined>(() => {
    if (archiveUpload.value?.phase === "done") return "success";
    if (archiveUpload.value?.phase === "failed") return "exception";
    return undefined;
  });
  let archivePollTimer: number | undefined;

  function archivePhaseLabel(phase: string): string {
    switch (phase) {
      case "hashing":
        return t("校验中");
      case "uploading":
        return t("上传中");
      case "converting":
        return t("转换中");
      case "done":
        return t("已完成");
      case "failed":
        return t("失败");
      default:
        return phase;
    }
  }

  function stopArchivePolling() {
    archivePollSeq++;
    archivePollInFlight = false;
    if (archivePollTimer !== undefined) {
      window.clearInterval(archivePollTimer);
      archivePollTimer = undefined;
    }
  }

  function startArchivePolling(id: string, generation = archiveGeneration) {
    stopArchivePolling();
    const seq = archivePollSeq;
    archivePollTimer = window.setInterval(() => {
      if (documentHidden() || archivePollInFlight || archiveUnmounted || generation !== archiveGeneration) return;
      archivePollInFlight = true;
      void pollArchiveJob(id, seq, generation).finally(() => {
        if (seq === archivePollSeq) archivePollInFlight = false;
      });
    }, 1000);
  }

  function pickGameArchive() {
    if (archiveBusy.value) return;
    archiveInput.value?.click();
  }

  interface SavedArchiveUpload {
    id: string;
    filename: string;
    size: number;
    lastModified: number;
  }

  const ARCHIVE_UPLOAD_STORAGE_KEY = "rmo_archive_upload_session";
  const ARCHIVE_UPLOAD_CHUNK_SIZE = 4 << 20;

  function saveArchiveUploadSession(file: File, id: string) {
    try {
      const saved: SavedArchiveUpload = { id, filename: file.name, size: file.size, lastModified: file.lastModified };
      localStorage.setItem(ARCHIVE_UPLOAD_STORAGE_KEY, JSON.stringify(saved));
    } catch {
      /* ignore storage failures */
    }
  }

  function clearArchiveUploadSession() {
    try {
      localStorage.removeItem(ARCHIVE_UPLOAD_STORAGE_KEY);
    } catch {
      /* ignore storage failures */
    }
  }

  function loadArchiveUploadSession(file: File): SavedArchiveUpload | null {
    try {
      const raw = localStorage.getItem(ARCHIVE_UPLOAD_STORAGE_KEY);
      if (!raw) return null;
      const saved = JSON.parse(raw) as Partial<SavedArchiveUpload>;
      if (saved.id && saved.filename === file.name && saved.size === file.size && saved.lastModified === file.lastModified) {
        return saved as SavedArchiveUpload;
      }
    } catch {
      /* ignore malformed state */
    }
    return null;
  }

  function xhrRequest<T>(
    method: string,
    url: string,
    body?: any,
    headers?: Record<string, string>,
    onUploadProgress?: (loaded: number, total: number) => void
  ): Promise<{ status: number; data: T | null }> {
    return new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      archiveUploadXhr = xhr;
      const clear = () => {
        if (archiveUploadXhr === xhr) archiveUploadXhr = null;
      };
      xhr.open(method, url);
      xhr.setRequestHeader("Accept-Language", locale.value === "en" ? "en" : locale.value === "zh-TW" ? "zh-TW" : "zh-CN");
      if (headers) {
        for (const [key, value] of Object.entries(headers)) xhr.setRequestHeader(key, value);
      }
      if (onUploadProgress) {
        xhr.upload.onprogress = (ev) => {
          if (ev.lengthComputable && ev.total > 0) onUploadProgress(ev.loaded, ev.total);
        };
      }
      xhr.onerror = () => {
        clear();
        reject(new Error(t("无法连接服务器，请检查网络或服务是否运行")));
      };
      xhr.onabort = () => {
        clear();
        reject(new Error(t("已取消上传")));
      };
      xhr.onload = () => {
        clear();
        let data: T | null;
        try {
          data = xhr.responseText ? (JSON.parse(xhr.responseText) as T) : null;
        } catch {
          data = null;
        }
        resolve({ status: xhr.status, data });
      };
      xhr.send(body ?? null);
    });
  }

  function xhrErrorMessage(data: any, status: number): string {
    return (data && typeof data.error === "string" && data.error) || t("请求失败 ({status})", { status });
  }

  // Uploads the archive in resumable chunks: progress is stored on the server
  // (offset via X-RMO-Offset) and the session ID is kept in localStorage so a
  // transient network failure or page reload can continue from the last chunk.
  async function uploadArchiveResumable(
    file: File,
    expectedSha256: string,
    generation: number,
    onProgress: (percent: number) => void,
    onSession: (id: string) => void
  ): Promise<{ job: ArchiveUploadJob }> {
    const cancelled = () => generation !== archiveGeneration;
    let session: ArchiveUploadSession | null = null;
    const saved = loadArchiveUploadSession(file);
    if (saved) {
      const res = await xhrRequest<{ upload: ArchiveUploadSession }>(
        "GET",
        `/api/v1/admin/games/upload/sessions/${encodeURIComponent(saved.id)}`
      );
      if (res.status === 200 && res.data?.upload && res.data.upload.size === file.size) {
        session = res.data.upload;
      } else if (res.status === 404) {
        clearArchiveUploadSession();
      }
    }
    if (!session) {
      const res = await xhrRequest<{ upload: ArchiveUploadSession }>(
        "POST",
        "/api/v1/admin/games/upload/init",
        JSON.stringify({ filename: file.name, size: file.size, sha256: expectedSha256 }),
        { "Content-Type": "application/json" }
      );
      if (res.status < 200 || res.status >= 300 || !res.data?.upload) {
        throw new Error(xhrErrorMessage(res.data, res.status));
      }
      session = res.data.upload;
      saveArchiveUploadSession(file, session.id);
    }
    onSession(session.id);
    const report = (received: number) => onProgress(Math.min(100, Math.round((received / file.size) * 100)));
    let offset = session.received || 0;
    report(offset);
    let failures = 0;
    while (offset < file.size) {
      if (cancelled()) throw new Error(t("已取消上传"));
      const end = Math.min(file.size, offset + ARCHIVE_UPLOAD_CHUNK_SIZE);
      const chunk = file.slice(offset, end);
      try {
        const res = await xhrRequest<{ upload: ArchiveUploadSession }>(
          "PUT",
          `/api/v1/admin/games/upload/sessions/${encodeURIComponent(session.id)}`,
          chunk,
          { "X-RMO-Offset": String(offset) },
          (loaded) => report(offset + loaded)
        );
        if (res.status === 409) {
          const latest = await xhrRequest<{ upload: ArchiveUploadSession }>(
            "GET",
            `/api/v1/admin/games/upload/sessions/${encodeURIComponent(session.id)}`
          );
          if (latest.status !== 200 || !latest.data?.upload) {
            throw new Error(xhrErrorMessage(latest.data, latest.status));
          }
          offset = latest.data.upload.received;
          failures = 0;
          continue;
        }
        if (res.status < 200 || res.status >= 300 || !res.data?.upload) {
          if (res.status === 404) clearArchiveUploadSession();
          throw new Error(xhrErrorMessage(res.data, res.status));
        }
        offset = res.data.upload.received;
        failures = 0;
        report(offset);
      } catch (e) {
        if (cancelled()) throw new Error(t("已取消上传"));
        failures++;
        if (failures > 3) throw e;
        await new Promise((resolve) => window.setTimeout(resolve, 1000 * failures));
        if (cancelled()) throw new Error(t("已取消上传"));
        try {
          const latest = await xhrRequest<{ upload: ArchiveUploadSession }>(
            "GET",
            `/api/v1/admin/games/upload/sessions/${encodeURIComponent(session.id)}`
          );
          if (latest.status === 200 && latest.data?.upload) {
            offset = latest.data.upload.received;
            report(offset);
          } else if (latest.status === 404) {
            clearArchiveUploadSession();
            throw e;
          }
        } catch (statusErr) {
          if (statusErr === e) throw e;
        }
      }
    }
    if (cancelled()) throw new Error(t("已取消上传"));
    const complete = await xhrRequest<{ job: ArchiveUploadJob }>(
      "POST",
      `/api/v1/admin/games/upload/sessions/${encodeURIComponent(session.id)}/complete`
    );
    if (complete.status < 200 || complete.status >= 300 || !complete.data?.job) {
      if (complete.status >= 400 && complete.status < 500) clearArchiveUploadSession();
      throw new Error(xhrErrorMessage(complete.data, complete.status));
    }
    clearArchiveUploadSession();
    return complete.data;
  }

  async function pollArchiveJob(id: string, seq = archivePollSeq, generation = archiveGeneration) {
    if (seq !== archivePollSeq || generation !== archiveGeneration || archiveUnmounted) return;
    let res: { job: ArchiveUploadJob | null };
    try {
      res = await api<{ job: ArchiveUploadJob | null }>(`/admin/games/upload/${encodeURIComponent(id)}`);
    } catch (e: any) {
      // Transient poll failures keep the interval alive; eventual 4xx responses
      // are surfaced once the job can no longer be queried.
      if (seq !== archivePollSeq || generation !== archiveGeneration || archiveUnmounted) return;
      if (typeof e?.status === "number" && e.status >= 400 && e.status < 500 && e.status !== 408 && e.status !== 429) {
        stopArchivePolling();
        const current = archiveUpload.value;
        if (current) archiveUpload.value = { ...current, phase: "failed", error: e?.message || t("上传压缩包失败") };
        ElMessage.error(e?.message || t("上传压缩包失败"));
      }
      return;
    }
    if (seq !== archivePollSeq || generation !== archiveGeneration || archiveUnmounted) return;
    const job = res.job;
    const current = archiveUpload.value;
    if (!job || !current) {
      stopArchivePolling();
      return;
    }
    if (job.status === "converting") {
      archiveUpload.value = { ...current, filename: job.filename, phase: "converting", job };
      return;
    }
    stopArchivePolling();
    const phase = job.status === "done" ? "done" : "failed";
    archiveUpload.value = { ...current, filename: job.filename, phase, job, error: job.error };
    if (phase === "done") {
      ElMessage.success(t("已上传并创建游戏：{name}", { name: job.game_name || job.filename }));
      await onCreated();
    } else {
      ElMessage.error(job.error || t("上传压缩包失败"));
    }
  }

  async function onGameArchiveSelected(ev: Event) {
    const input = ev.target as HTMLInputElement;
    const file = input.files?.[0];
    input.value = "";
    if (!file) return;
    const generation = ++archiveGeneration;
    archiveUploadXhr?.abort();
    archiveUploadXhr = null;
    stopArchivePolling();
    if (file.size > maxBytes.value) {
      const msg = t("上传文件过大");
      archiveUpload.value = { filename: file.name, phase: "failed", uploadPercent: 0, job: null, error: msg };
      ElMessage.error(msg);
      return;
    }
    archiveUpload.value = { filename: file.name, phase: "hashing", uploadPercent: 0, job: null };
    try {
      const checksum = await sha256Blob(file);
      if (generation !== archiveGeneration) {
        archiveUpload.value = null;
        return;
      }
      archiveUpload.value = { filename: file.name, phase: "uploading", uploadPercent: 0, job: null };
      const res = await uploadArchiveResumable(
        file,
        checksum,
        generation,
        (pct) => {
          if (generation !== archiveGeneration) return;
          const cur = archiveUpload.value;
          if (cur && cur.phase === "uploading") archiveUpload.value = { ...cur, uploadPercent: pct };
        },
        (id) => {
          if (generation !== archiveGeneration) return;
          const cur = archiveUpload.value;
          if (cur && cur.phase === "uploading") archiveUpload.value = { ...cur, sessionId: id };
        }
      );
      if (generation !== archiveGeneration) return;
      archiveUpload.value = { filename: res.job.filename, phase: "converting", uploadPercent: 100, job: res.job };
      startArchivePolling(res.job.id, generation);
      void pollArchiveJob(res.job.id, archivePollSeq, generation);
    } catch (e: any) {
      if (generation !== archiveGeneration) return;
      const msg = e?.message || t("上传压缩包失败");
      archiveUpload.value = { filename: file.name, phase: "failed", uploadPercent: 0, job: null, error: msg };
      ElMessage.error(msg);
    }
  }

  async function cancelArchiveUpload() {
    const cur = archiveUpload.value;
    if (!cur || (cur.phase !== "uploading" && cur.phase !== "hashing")) return;
    archiveGeneration++;
    archiveUploadXhr?.abort();
    archiveUploadXhr = null;
    clearArchiveUploadSession();
    archiveUpload.value = null;
    if (cur.sessionId) {
      try {
        await xhrRequest("DELETE", `/api/v1/admin/games/upload/sessions/${encodeURIComponent(cur.sessionId)}`);
      } catch {
        /* the session also expires automatically */
      }
    }
  }

  onUnmounted(() => {
    archiveUnmounted = true;
    archiveGeneration++;
    archiveUploadXhr?.abort();
    archiveUploadXhr = null;
    stopArchivePolling();
  });

  return {
    archiveInput,
    archiveUpload,
    archiveBusy,
    archivePercent,
    archiveProgressStatus,
    archivePhaseLabel,
    pickGameArchive,
    cancelArchiveUpload,
    onGameArchiveSelected,
  };
}
